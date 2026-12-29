package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	applogger "igloo/cmd/internal/logger"

	"github.com/patrickmn/go-cache"
	"golang.org/x/sync/singleflight"
)

// Owns every published HLS session and the rules for publishing, finding and
// tearing one down. Deciding and starting a session stay outside: the
// getOrCreate methods take them as functions. Lock order: personalMu before
// roomMu. Teardown (cleanupHLSSession waits seconds for FFmpeg) always runs
// after the lock is released.
type hlsSessionRegistry struct {
	// Values are always *HLSSession; every Set goes through this file.
	sessions *cache.Cache
	flights  singleflight.Group

	personalMu         sync.Mutex
	reservations       map[int64]int
	maxPersonalPerUser int
	// In-flight reservations whose start will retire the owner's cached
	// windows; those windows keep serving but are not counted against the cap,
	// since the reservation stands in for them.
	replacing map[hlsPlaybackWindow][]*hlsPersonalSessionReservation
	// The newest reservation per window that got past its plan. An older one
	// may no longer retire or publish: the newest request for a window wins.
	claimed         map[hlsPlaybackWindow]uint64
	nextReservation uint64

	roomMu     sync.Mutex
	tombstones *cache.Cache
	// A *sync.RWMutex per room, held while one of its sessions starts; exclusively
	// by a start that was refused for capacity. Taken before roomMu.
	roomStarts sync.Map

	cpuLimiter *hlsTranscodeLimiter
	hwLimiter  *hlsTranscodeLimiter

	// Cancelled when shutdown begins: no HLS session starts or is published
	// after, and a start parked for a transcode permit gives up.
	shutdownCtx   context.Context
	beginShutdown context.CancelFunc
	// Held while shutdown begins and by addWorkUnlessShuttingDown, so work
	// admitted there is counted in wait before shutdown begins, or refused.
	admissionMu sync.Mutex

	logger        applogger.LoggerInterface
	wait          *sync.WaitGroup
	transcodeRoot func() string
	// Pauses FFmpeg that runs far ahead of its clients (hls_throttle.go).
	throttleEnabled bool
}

type hlsRegistryConfig struct {
	Logger applogger.LoggerInterface
	// Tracks background teardowns, so shutdown drains FFmpeg kills.
	Wait *sync.WaitGroup
	// Read when retiring sessions, to keep deletion in line on a full disk.
	TranscodeRoot              func() string
	MaxCPUTranscodes           int
	MaxHWTranscodes            int
	MaxPersonalSessionsPerUser int
	Throttle                   bool
}

func newHLSSessionRegistry(config hlsRegistryConfig) *hlsSessionRegistry {
	r := &hlsSessionRegistry{
		reservations:       make(map[int64]int),
		replacing:          make(map[hlsPlaybackWindow][]*hlsPersonalSessionReservation),
		claimed:            make(map[hlsPlaybackWindow]uint64),
		maxPersonalPerUser: config.MaxPersonalSessionsPerUser,
		tombstones:         cache.New(hlsRoomSessionTTL, hlsSessionCacheSweep),
		cpuLimiter:         newHLSTranscodeLimiter(hlsTranscodePoolCPU, config.MaxCPUTranscodes),
		hwLimiter:          newHLSTranscodeLimiter(hlsTranscodePoolHardware, config.MaxHWTranscodes),
		logger:             config.Logger,
		wait:               config.Wait,
		transcodeRoot:      config.TranscodeRoot,
		throttleEnabled:    config.Throttle,
	}
	r.shutdownCtx, r.beginShutdown = context.WithCancel(context.Background())

	// Eviction tears a session down off the sweep goroutine; CleanupOnce
	// dedupes with explicit removals. Every Set picks its own TTL. The hook
	// holds the wait group, not the registry, so the cache's janitor cannot
	// keep the registry alive.
	wait := config.Wait
	r.sessions = cache.New(hlsRoomSessionTTL, hlsSessionCacheSweep)
	r.sessions.OnEvicted(func(_ string, val interface{}) {
		session, ok := val.(*HLSSession)
		if ok {
			wait.Go(func() {
				cleanupHLSSession(session)
			})
		}
	})
	return r
}

// The flight runs on the starting request's context, so when that client goes
// away every joined request gets context.Canceled. A joined request whose own
// context is live reruns the creation under it instead of answering nothing.
func (r *hlsSessionRegistry) flight(ctx context.Context, key string, create func() (*HLSSession, error)) (*HLSSession, error) {
	run := func() (any, error) { return create() }
	var value any
	var err error
	for attempt := 0; attempt < hlsSessionFlightAttempts; attempt++ {
		var shared bool
		value, err, shared = r.flights.Do(key, run)
		inheritedCancellation := shared && errors.Is(err, context.Canceled) && ctx.Err() == nil
		if !inheritedCancellation {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	session, _ := value.(*HLSSession)
	if session == nil {
		return nil, fmt.Errorf("HLS session flight for %q returned no session", key)
	}
	return session, nil
}

const hlsSessionFlightAttempts = 3

// Starts one planned session, parking up to acquireWait for a transcode permit.
// ctx ends when the client leaves or a newer request for the window claims it.
type hlsSessionStart func(ctx context.Context, acquireWait time.Duration) (*HLSSession, error)

// plan runs once the owner holds a reservation; the windows it supersedes end
// only after it succeeds, so a failed replacement never stops them.
func (r *hlsSessionRegistry) getOrCreatePersonal(
	ctx context.Context,
	key string,
	window hlsPlaybackWindow,
	plan func() (hlsSessionStart, error),
) (*HLSSession, error) {
	return r.flight(ctx, key, func() (*HLSSession, error) {
		existing, cacheErr := r.cachedPersonal(key, window.media, window.ownerUserID)
		if cacheErr != nil || existing != nil {
			return existing, cacheErr
		}

		reservation, reserveErr := r.reservePersonal(ctx, key, window)
		if reserveErr != nil {
			return nil, reserveErr
		}
		defer reservation.release()

		start, planErr := plan()
		if planErr != nil {
			return nil, reservation.supersededOr(planErr)
		}

		// Only now that the replacement has a plan does it end what it
		// supersedes: the window's cached sessions, whose FFmpeg is stopped
		// before the new one starts, handing back the permit and the CPU it
		// needs, and any older start for the window still in flight.
		claimErr := reservation.claim(key)
		if claimErr != nil {
			return nil, reservation.supersededOr(claimErr)
		}

		startCtx := reservation.ctx
		// Retiring the displaced sessions waits for their FFmpeg to stop, and a
		// newer claim or the client leaving may land meanwhile.
		if startCtx.Err() != nil {
			return nil, reservation.supersededOr(context.Cause(startCtx))
		}
		session, createErr := start(startCtx, 0)
		if createErr != nil {
			// On a full transcode pool an abandoned client may hold a permit:
			// reclaim the owner's LRU idle session in that pool, then start
			// again with a wait budget (parking covers permits held by
			// genuinely playing streams). Past the budget: 503 + Retry-After.
			// A request that ended meanwhile reclaims nothing and answers its
			// cancellation, so a live joined request reruns the start.
			capErr, atCapacity := errors.AsType[*hlsTranscodeCapacityError](createErr)
			if atCapacity && startCtx.Err() != nil {
				createErr = context.Cause(startCtx)
			} else if atCapacity {
				reclaimed := r.reclaimIdlePersonal(window.ownerUserID, capErr.Pool)
				if !reclaimed {
					r.logger.Info("hls limiter reclaim found no idle session",
						"media", window.media.String(),
						"owner_user_id", window.ownerUserID,
						"pool", capErr.Pool.String(),
					)
				}
				// The reclaim waits for teardown; the request may end meanwhile.
				if startCtx.Err() != nil {
					createErr = context.Cause(startCtx)
				} else {
					session, createErr = start(startCtx, hlsTranscodeAcquireWait)
				}
			}
		}
		if createErr != nil {
			return nil, reservation.supersededOr(createErr)
		}
		session.OwnerUserID = window.ownerUserID

		commitErr := reservation.commit(key, session)
		if commitErr != nil {
			return nil, commitErr
		}
		return session, nil
	})
}

// A failed session is dropped: retries would refresh its TTL and keep getting
// the same failure while holding a per-user slot. Only manifests come through
// here, so segments keep serving what was written.
func (r *hlsSessionRegistry) cachedPersonal(key string, media mediaRef, ownerUserID int64) (*HLSSession, error) {
	session := r.get(key)
	if session == nil {
		return nil, nil
	}
	if !canAccessPersonalHLSSession(session, media, ownerUserID) {
		return nil, errHLSSessionNotFound
	}
	if session.failed() {
		r.evictFailedPersonal(key, session)
		return nil, nil
	}
	refreshed := r.refresh(key, session)
	if !refreshed {
		return nil, nil
	}
	return session, nil
}

// For segments: no failure check, so a failed session keeps serving what it
// wrote.
func (r *hlsSessionRegistry) personalAsset(key string, media mediaRef, ownerUserID int64) *HLSSession {
	session := r.get(key)
	available := canAccessPersonalHLSSession(session, media, ownerUserID) && r.refresh(key, session)
	if !available {
		return nil
	}
	return session
}

func (r *hlsSessionRegistry) get(key string) *HLSSession {
	raw, ok := r.sessions.Get(key)
	if !ok {
		return nil
	}
	session, _ := raw.(*HLSSession)
	return session
}

// For personal sessions; roomAsset refreshes rooms. Only while still the cached
// one, so a window retired meanwhile is not brought back.
func (r *hlsSessionRegistry) refresh(key string, session *HLSSession) bool {
	r.personalMu.Lock()
	defer r.personalMu.Unlock()

	current := r.get(key)
	if current == nil || current != session {
		return false
	}
	r.sessions.Set(key, session, hlsPersonalSessionTTL)
	return true
}

// Requires the lock that publishes key's kind of session.
func (r *hlsSessionRegistry) deleteLocked(key string) *HLSSession {
	session := r.get(key)
	r.sessions.Delete(key)
	return session
}

// Only if still the cached one, so a concurrent replacement is left alone.
func (r *hlsSessionRegistry) evictFailedPersonal(key string, session *HLSSession) {
	r.personalMu.Lock()
	evicted := r.get(key) == session
	if evicted {
		r.deleteLocked(key)
	}
	r.personalMu.Unlock()

	if !evicted {
		return
	}
	cleanupHLSSession(session)
	r.logger.Info("failed hls session replaced",
		"media", session.Media.String(),
		"owner_user_id", session.OwnerUserID,
		"session_dir", filepath.Base(session.TempDir),
	)
}

// Ends this client's windows of the title (the stop endpoint).
func (r *hlsSessionRegistry) stopPlayback(window hlsPlaybackWindow) {
	r.personalMu.Lock()
	sessions := r.windowSessionsLocked(window, "")
	r.personalMu.Unlock()

	cleanupHLSSessions(sessions)
}

// Requires personalMu. Removes only this client's windows (same media and
// playback_session UUID); the owner's other clients (e.g. a TV) are never
// touched.
func (r *hlsSessionRegistry) windowSessionsLocked(window hlsPlaybackWindow, keepKey string) []*HLSSession {
	var removed []*HLSSession
	for key, item := range r.sessions.Items() {
		if key == keepKey {
			continue
		}
		session, _ := item.Object.(*HLSSession)
		if session == nil || !window.names(session) {
			continue
		}
		removed = append(removed, r.deleteLocked(key))
	}
	return removed
}

func cleanupHLSSessions(sessions []*HLSSession) {
	for _, session := range sessions {
		cleanupHLSSession(session)
	}
}

// FFmpeg stops in line to free the permit and CPU; output deletion runs in the
// background (gigabytes, up to a second). On a nearly full disk it stays in
// line so the next free-space check sees the space.
func (r *hlsSessionRegistry) retireDisplaced(sessions []*HLSSession) {
	if len(sessions) == 0 {
		return
	}

	freeBytes, err := freeDiskBytes(r.transcodeRoot())
	lowOnSpace := err == nil && freeBytes < hlsMinFreeTranscodeBytes
	if lowOnSpace {
		cleanupHLSSessions(sessions)
		return
	}

	for _, session := range sessions {
		if session == nil {
			continue
		}
		stopHLSSession(session)
		r.wait.Go(func() {
			cleanupHLSSession(session)
		})
	}
}

// Teardown runs in the background because the scanner calls this holding
// ScannerDBMu. Addressed by kind and FileID because a combined TV file backs
// several episode refs. No room tombstone: the room still exists and
// re-validates its track pins on the next manifest.
func (r *hlsSessionRegistry) invalidateFile(kind mediaKind, fileID int64) {
	backedBy := func(session *HLSSession, isRoom bool) bool {
		return session.IsRoom == isRoom && session.Media.Kind == kind && session.FileID == fileID
	}

	r.personalMu.Lock()
	removed := r.deleteMatchingLocked(func(session *HLSSession) bool { return backedBy(session, false) })
	r.personalMu.Unlock()

	r.roomMu.Lock()
	removed = append(removed, r.deleteMatchingLocked(func(session *HLSSession) bool { return backedBy(session, true) })...)
	r.roomMu.Unlock()

	for _, session := range removed {
		r.wait.Go(func() {
			cleanupHLSSession(session)
		})
	}
}

// Requires the lock that publishes the matched kind of session.
func (r *hlsSessionRegistry) deleteMatchingLocked(match func(*HLSSession) bool) []*HLSSession {
	var removed []*HLSSession
	for key, item := range r.sessions.Items() {
		session, _ := item.Object.(*HLSSession)
		if session == nil || !match(session) {
			continue
		}
		removed = append(removed, r.deleteLocked(key))
	}
	return removed
}

// Nothing of theirs can refresh these, so each would keep encoding and holding
// its permit until the TTL ran out.
func (r *hlsSessionRegistry) stopOwner(ownerUserID int64) {
	r.personalMu.Lock()
	var removed []*HLSSession
	for _, entry := range r.ownerSessionsLocked(ownerUserID) {
		removed = append(removed, r.deleteLocked(entry.key))
	}
	r.personalMu.Unlock()

	cleanupHLSSessions(removed)
}

// Every access resets the full TTL, so ascending Expiration is LRU order.
// Requires personalMu.
func (r *hlsSessionRegistry) ownerSessionsLocked(ownerUserID int64) []hlsOwnedSessionEntry {
	var entries []hlsOwnedSessionEntry
	for key, item := range r.sessions.Items() {
		session, _ := item.Object.(*HLSSession)
		if session == nil || session.IsRoom || session.OwnerUserID != ownerUserID {
			continue
		}
		entries = append(entries, hlsOwnedSessionEntry{key: key, session: session, expiration: item.Expiration})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].expiration != entries[j].expiration {
			return entries[i].expiration < entries[j].expiration
		}
		return entries[i].key < entries[j].key
	})
	return entries
}

type hlsOwnedSessionEntry struct {
	key        string
	session    *HLSSession
	expiration int64
}

// One client's playback of one title: a seek replaces the window's session.
type hlsPlaybackWindow struct {
	ownerUserID     int64
	media           mediaRef
	playbackSession string
}

func (window hlsPlaybackWindow) names(session *HLSSession) bool {
	return session.PlaybackSession == window.playbackSession &&
		canAccessPersonalHLSSession(session, window.media, window.ownerUserID)
}

func canAccessPersonalHLSSession(session *HLSSession, media mediaRef, ownerUserID int64) bool {
	return session != nil &&
		!session.IsRoom &&
		session.Media == media &&
		session.OwnerUserID == ownerUserID
}

// A newer request for the same window replaced this one before it published.
// It reads as a lost session: the client already moved on.
var errHLSWindowSuperseded = fmt.Errorf("a newer request for this playback replaced it: %w", errHLSSessionNotFound)

type hlsPersonalSessionReservation struct {
	registry *hlsSessionRegistry
	key      string
	window   hlsPlaybackWindow
	// Set, under personalMu, once a newer claim overtakes this reservation.
	overtaken bool
	// Orders the window's requests by arrival.
	seq uint64
	// Derived from the request's context; a newer claim on the window cancels
	// it with errHLSWindowSuperseded.
	ctx    context.Context
	cancel context.CancelCauseFunc
	once   sync.Once
}

// Fails when the request was canceled, a newer claim on the window included;
// otherwise retires the window's cached sessions (except key) and cancels the
// window's older starts still in flight.
func (reservation *hlsPersonalSessionReservation) claim(key string) error {
	r := reservation.registry
	window := reservation.window
	r.personalMu.Lock()
	if reservation.ctx.Err() != nil {
		r.personalMu.Unlock()
		return context.Cause(reservation.ctx)
	}
	r.claimed[window] = reservation.seq
	for _, other := range r.replacing[window] {
		if other.seq < reservation.seq && !other.overtaken {
			other.overtaken = true
			other.cancel(errHLSWindowSuperseded)
			// A request for that key arriving from now on is newer than this
			// claim: it starts its own flight instead of joining the doomed one.
			// Only once: by a later claim the key's flight may be a newer one.
			r.flights.Forget(other.key)
		}
	}
	removed := r.windowSessionsLocked(window, key)
	r.personalMu.Unlock()

	r.retireDisplaced(removed)
	return nil
}

// A start canceled by a newer claim fails with whatever its wait returned
// (context.Canceled, a limiter error); report it as superseded instead, so a
// joined request does not rerun the creation and cancel the newer one.
// The overtaken flag decides, not the context cause: a reservation whose
// client left first keeps context.Canceled as its cause, and answering that
// would let a joined request rerun the start over the newer session.
func (reservation *hlsPersonalSessionReservation) supersededOr(err error) error {
	r := reservation.registry
	r.personalMu.Lock()
	overtaken := reservation.overtaken
	r.personalMu.Unlock()
	if overtaken {
		return errHLSWindowSuperseded
	}
	return err
}

func (reservation *hlsPersonalSessionReservation) release() {
	reservation.once.Do(func() {
		r := reservation.registry
		r.personalMu.Lock()
		reservation.endLocked()
		r.personalMu.Unlock()
	})
}

// Requires personalMu.
func (reservation *hlsPersonalSessionReservation) endLocked() {
	r := reservation.registry
	ownerUserID := reservation.window.ownerUserID
	remaining := r.reservations[ownerUserID] - 1
	if remaining > 0 {
		r.reservations[ownerUserID] = remaining
	} else {
		delete(r.reservations, ownerUserID)
	}

	window := reservation.window
	replacing := slices.DeleteFunc(r.replacing[window], func(other *hlsPersonalSessionReservation) bool {
		return other == reservation
	})
	if len(replacing) > 0 {
		r.replacing[window] = replacing
	} else {
		delete(r.replacing, window)
		delete(r.claimed, window)
	}
	reservation.cancel(nil)
}

// Refuses and stops the session once shutdown has begun (the shutdown teardown
// already emptied the cache, so a published session would outlive the server)
// or once a newer request claimed the window (it would retire the newer one).
func (reservation *hlsPersonalSessionReservation) commit(key string, session *HLSSession) error {
	var commitErr error
	reservation.once.Do(func() {
		r := reservation.registry
		r.personalMu.Lock()
		var removed []*HLSSession
		shuttingDown := r.shuttingDown()
		superseded := r.claimed[reservation.window] > reservation.seq
		switch {
		case shuttingDown:
			commitErr = errHLSShuttingDown
		case superseded:
			commitErr = errHLSWindowSuperseded
		default:
			removed = r.windowSessionsLocked(reservation.window, key)
			r.sessions.Set(key, session, hlsPersonalSessionTTL)
		}

		reservation.endLocked()
		r.personalMu.Unlock()

		// The new session was never cached, so nothing else tears it down.
		if commitErr != nil {
			cleanupHLSSession(session)
			return
		}
		r.retireDisplaced(removed)
	})
	return commitErr
}

// Windows this start supersedes (and those other in-flight starts supersede) do
// not count against the cap: the start retires them only once its plan
// succeeds, so a failed replacement never ends them.
func (r *hlsSessionRegistry) reservePersonal(ctx context.Context, key string, window hlsPlaybackWindow) (*hlsPersonalSessionReservation, error) {
	r.personalMu.Lock()

	r.sessions.DeleteExpired()
	var removed []*HLSSession

	ownerUserID := window.ownerUserID
	limit := r.maxPersonalPerUser
	entries := slices.DeleteFunc(
		r.ownerSessionsLocked(ownerUserID),
		func(entry hlsOwnedSessionEntry) bool {
			return r.windowReplacedLocked(window, entry.session)
		},
	)
	reserved := r.reservations[ownerUserID]
	// Evicting cached sessions only makes room when the in-flight reservations
	// leave some; otherwise it would kill them all and still refuse.
	for reserved < limit && len(entries)+reserved >= limit && len(entries) > 0 {
		victim := entries[0]
		entries = entries[1:]
		removed = append(removed, r.deleteLocked(victim.key))
		r.logger.Info(
			"hls session evicted by per-user cap",
			"owner_user_id", ownerUserID,
			"victim_key", victim.key,
			"limit", limit,
		)
	}

	if len(entries)+reserved >= limit {
		r.personalMu.Unlock()
		r.retireDisplaced(removed)
		return nil, &hlsPersonalSessionCapacityError{MaxActive: limit}
	}

	r.reservations[ownerUserID] = reserved + 1
	r.nextReservation++
	reservation := &hlsPersonalSessionReservation{registry: r, key: key, window: window, seq: r.nextReservation}
	reservation.ctx, reservation.cancel = context.WithCancelCause(ctx)
	r.replacing[window] = append(r.replacing[window], reservation)
	r.personalMu.Unlock()

	r.retireDisplaced(removed)
	return reservation, nil
}

// Requires personalMu.
func (r *hlsSessionRegistry) windowReplacedLocked(current hlsPlaybackWindow, session *HLSSession) bool {
	if current.names(session) {
		return true
	}
	for window := range r.replacing {
		if window.names(session) {
			return true
		}
	}
	return false
}

// Only the requested pool is searched: evicting a hardware encode frees nothing
// for a CPU waiter. Active clients refresh the TTL on every segment, so a
// playing device is never reclaimed.
func (r *hlsSessionRegistry) reclaimIdlePersonal(ownerUserID int64, pool hlsTranscodePool) bool {
	r.personalMu.Lock()

	maxExpiration := time.Now().Add(hlsPersonalSessionTTL - hlsIdlePermitReclaimThreshold).UnixNano()
	for _, entry := range r.ownerSessionsLocked(ownerUserID) {
		if entry.session.TranscodePool != pool {
			continue
		}
		if entry.expiration > maxExpiration {
			continue
		}

		exited, _ := entry.session.exitStatus()
		if exited {
			continue
		}

		session := r.deleteLocked(entry.key)
		r.personalMu.Unlock()
		cleanupHLSSession(session)
		r.logger.Info("idle hls session reclaimed for transcode capacity",
			"owner_user_id", ownerUserID,
			"pool", pool.String(),
			"victim_key", entry.key,
		)
		return true
	}
	r.personalMu.Unlock()
	return false
}

var errWatchRoomDeleted = errors.New("watch room was deleted")

// The room: prefix never collides with a personal key.
func roomHLSSessionKey(roomID, window int64) string {
	return fmt.Sprintf("room:%d:%d", roomID, window)
}

func roomTombstoneKey(roomID int64) string {
	return strconv.FormatInt(roomID, 10)
}

// Requires roomMu.
func (r *hlsSessionRegistry) takeRoomLocked(roomID int64, match func(window int64) bool) []*HLSSession {
	var taken []*HLSSession
	for key := range r.sessions.Items() {
		var keyRoomID, window int64
		_, err := fmt.Sscanf(key, "room:%d:%d", &keyRoomID, &window)
		if err != nil || keyRoomID != roomID || !match(window) {
			continue
		}
		taken = append(taken, r.deleteLocked(key))
	}
	return taken
}

func (r *hlsSessionRegistry) dropRoomWindow(roomID, window int64) {
	r.roomMu.Lock()
	session := r.deleteLocked(roomHLSSessionKey(roomID, window))
	r.roomMu.Unlock()

	cleanupHLSSession(session)
}

func (r *hlsSessionRegistry) stopRoomWindows(roomID int64, match func(window int64) bool) {
	r.roomMu.Lock()
	sessions := r.takeRoomLocked(roomID, match)
	r.roomMu.Unlock()

	r.retireDisplaced(sessions)
}

// What the room's members play, by window.
type roomWindows struct {
	// The room, or a client of it, still plays a window.
	plays func(window int64) bool
	// A window's session is over once the wanted one starts.
	replaced func(window int64) bool
	// A window's session ends when the server has no capacity for the wanted one.
	givesWay func(window int64) bool
}

func (r *hlsSessionRegistry) getOrCreateRoom(ctx context.Context, roomID, window int64, windows roomWindows, create func() (*HLSSession, error)) (*HLSSession, error) {
	session, ok, err := r.liveRoom(roomID, window)
	if err != nil {
		return nil, err
	}
	if ok {
		return session, nil
	}
	return r.flight(ctx, roomHLSSessionKey(roomID, window), func() (*HLSSession, error) {
		existing, found, getErr := r.liveRoom(roomID, window)
		if getErr != nil {
			return nil, getErr
		}
		if found {
			return existing, nil
		}

		lock, _ := r.roomStarts.LoadOrStore(roomID, &sync.RWMutex{})
		starts := lock.(*sync.RWMutex)
		starts.RLock()
		created, createErr := r.startRoom(roomID, window, windows, create)
		starts.RUnlock()
		if !isHLSCapacityError(createErr) {
			return created, createErr
		}

		// A start under way holds its permit before its session can be found, and a
		// new one could take what is freed here.
		startsAlone := starts.TryLock()
		if !startsAlone {
			starts.Lock()
		}
		defer starts.Unlock()
		r.roomMu.Lock()
		// Last whether this start is still wanted: the locks before it can take a while.
		yielding := r.takeRoomLocked(roomID, func(other int64) bool {
			session := r.get(roomHLSSessionKey(roomID, other))
			expired := session == nil
			return !expired && session.holdsCapacity(createErr) && ctx.Err() == nil && windows.givesWay(other)
		})
		r.roomMu.Unlock()
		r.retireDisplaced(yielding)
		// So that a live request that joined this one runs it again.
		ctxErr := ctx.Err()
		if ctxErr != nil {
			return nil, ctxErr
		}
		if startsAlone && len(yielding) == 0 {
			return nil, createErr
		}
		return r.startRoom(roomID, window, windows, create)
	})
}

// Whether ending the session helps a start that failed with capacityErr. On a full
// pool, output that is complete holds nothing.
func (session *HLSSession) holdsCapacity(capacityErr error) bool {
	poolFull, isPoolFull := errors.AsType[*hlsTranscodeCapacityError](capacityErr)
	if !isPoolFull {
		return true
	}
	exited, _ := session.exitStatus()
	return session.TranscodePool == poolFull.Pool && !exited
}

// Requires the room's lock in roomStarts.
func (r *hlsSessionRegistry) startRoom(roomID, window int64, windows roomWindows, create func() (*HLSSession, error)) (*HLSSession, error) {
	// liveRoom may have waited on a failed session's teardown, and a
	// deletion meanwhile must not start FFmpeg.
	r.roomMu.Lock()
	deleted := r.roomDeletedLocked(roomID)
	var left []*HLSSession
	if !deleted {
		left = r.takeRoomLocked(roomID, windows.replaced)
	}
	r.roomMu.Unlock()
	if deleted {
		return nil, fmt.Errorf("watch room %d: %w", roomID, errWatchRoomDeleted)
	}

	// First: the new FFmpeg needs their permit and the CPU.
	r.retireDisplaced(left)
	created, createErr := create()
	// The room is elsewhere, and its next window can be why this one failed.
	movedOn := createErr != nil && !windows.plays(window)
	if movedOn {
		return nil, errHLSSessionNotFound
	}
	if createErr != nil {
		return nil, createErr
	}

	storeErr := r.storeRoom(roomID, window, created)
	if storeErr != nil {
		return nil, storeErr
	}
	// Once stored, since the next window's start only stops what is. The
	// request that started this one can be gone.
	if !windows.plays(window) {
		r.dropRoomWindow(roomID, window)
		return nil, errHLSSessionNotFound
	}
	return created, nil
}

// Requires roomMu.
func (r *hlsSessionRegistry) roomDeletedLocked(roomID int64) bool {
	_, deleted := r.tombstones.Get(roomTombstoneKey(roomID))
	return deleted
}

// A late fill for a deleted room is refused, even when the room had no cached
// session.
func (r *hlsSessionRegistry) markRoomsDeleted(roomIDs []int64) {
	r.roomMu.Lock()
	defer r.roomMu.Unlock()

	for _, roomID := range roomIDs {
		r.tombstones.SetDefault(roomTombstoneKey(roomID), struct{}{})
	}
}

func (r *hlsSessionRegistry) storeRoom(roomID, window int64, session *HLSSession) error {
	r.roomMu.Lock()
	// See hlsPersonalSessionReservation.commit for why shutdown refuses here.
	shuttingDown := r.shuttingDown()
	if shuttingDown {
		r.roomMu.Unlock()
		cleanupHLSSession(session)
		return errHLSShuttingDown
	}
	deleted := r.roomDeletedLocked(roomID)
	if !deleted {
		// Set does not fire OnEvicted, so overwriting an expired but unswept
		// key would leak its FFmpeg and temp dir. Sweep first, as
		// reservePersonal does.
		r.sessions.DeleteExpired()
		r.sessions.Set(roomHLSSessionKey(roomID, window), session, hlsRoomSessionTTL)
	}
	r.roomMu.Unlock()

	if deleted {
		cleanupHLSSession(session)
		return fmt.Errorf("watch room %d: %w during hls session creation", roomID, errWatchRoomDeleted)
	}
	return nil
}

// For segments: no failure check, so a failed session keeps serving what it
// wrote.
func (r *hlsSessionRegistry) roomAsset(roomID, window int64) (*HLSSession, bool, error) {
	r.roomMu.Lock()
	defer r.roomMu.Unlock()

	if r.roomDeletedLocked(roomID) {
		return nil, false, fmt.Errorf("watch room %d: %w", roomID, errWatchRoomDeleted)
	}

	key := roomHLSSessionKey(roomID, window)
	session := r.get(key)
	if session == nil {
		return nil, false, nil
	}

	r.sessions.Set(key, session, hlsRoomSessionTTL)
	return session, true, nil
}

// Without refreshing it. Nil for a failed session too: the next manifest request
// starts another one.
func (r *hlsSessionRegistry) runningRoom(roomID, window int64) *HLSSession {
	session := r.get(roomHLSSessionKey(roomID, window))
	if session == nil || session.failed() {
		return nil
	}
	return session
}

// A failed room session is dropped so the caller starts a new one; member
// requests refresh its TTL, so it would never expire.
func (r *hlsSessionRegistry) liveRoom(roomID, window int64) (*HLSSession, bool, error) {
	session, found, err := r.roomAsset(roomID, window)
	if err != nil || !found || !session.failed() {
		return session, found, err
	}

	key := roomHLSSessionKey(roomID, window)
	r.roomMu.Lock()
	evicted := r.get(key) == session
	if evicted {
		r.deleteLocked(key)
	}
	r.roomMu.Unlock()

	if evicted {
		cleanupHLSSession(session)
		r.logger.Info("failed watch room hls session replaced",
			"room_id", roomID,
			"session_dir", filepath.Base(session.TempDir),
		)
	}
	return nil, false, nil
}

// Tombstones the room, so a start already under way is refused too.
func (r *hlsSessionRegistry) stopRoom(roomID int64) {
	r.roomMu.Lock()
	r.tombstones.SetDefault(roomTombstoneKey(roomID), struct{}{})
	sessions := r.takeRoomLocked(roomID, func(int64) bool { return true })
	r.roomMu.Unlock()
	r.roomStarts.Delete(roomID)

	cleanupHLSSessions(sessions)
}

func (r *hlsSessionRegistry) transcodeLimiter(pool hlsTranscodePool) *hlsTranscodeLimiter {
	if pool == hlsTranscodePoolHardware {
		return r.hwLimiter
	}
	return r.cpuLimiter
}

func (r *hlsSessionRegistry) acquireTranscodeSlot(ctx context.Context, pool hlsTranscodePool, wait time.Duration) (func(), error) {
	limiter := r.transcodeLimiter(pool)

	// A start parked for a permit gives up when shutdown begins: the permit
	// would go to a session about to be stopped, and the park would hold
	// graceful shutdown for its full length.
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	stopOnShutdown := context.AfterFunc(r.shutdownCtx, cancelWait)
	defer stopOnShutdown()

	release, err := limiter.acquire(waitCtx, wait)
	if err == nil {
		return release, nil
	}

	if ctx.Err() != nil {
		return nil, err
	}
	shuttingDown := r.shuttingDown()
	if shuttingDown {
		return nil, errHLSShuttingDown
	}

	active, capacity := limiter.occupancy()
	r.logger.Warn("hls transcode limiter rejected",
		"pool", pool.String(),
		"active", active,
		"max", capacity,
		"waited_ms", wait.Milliseconds(),
	)
	return nil, err
}

func (r *hlsSessionRegistry) shuttingDown() bool {
	return r.shutdownCtx.Err() != nil
}

// Counts one unit of work in wait unless shutdown has begun. The caller must
// call wait.Done when the work ends.
func (r *hlsSessionRegistry) addWorkUnlessShuttingDown() bool {
	r.admissionMu.Lock()
	defer r.admissionMu.Unlock()
	if r.shuttingDown() {
		return false
	}
	r.wait.Add(1)
	return true
}

// Done once shutdown begins; other media work stops with HLS.
func (r *hlsSessionRegistry) shutdownContext() context.Context {
	return r.shutdownCtx
}

// Must run before the FFmpeg binary is cleaned up and before the HTTP graceful
// shutdown: segment and manifest requests long-poll (up to 2 min / 45 s) and
// only a stopped session answers them. The cache is emptied under both
// publisher locks, so a creation racing shutdown is either in this snapshot or
// refused. Returns once every FFmpeg is gone, or was given up on after four
// seconds: how many sessions it stopped, and a channel that closes once their
// output is removed, which can be gigabytes and holds nothing up.
func (r *hlsSessionRegistry) shutdown() (int, <-chan struct{}) {
	r.admissionMu.Lock()
	r.beginShutdown()
	r.admissionMu.Unlock()

	r.personalMu.Lock()
	r.roomMu.Lock()
	// Snapshot live entries before the sweep: one can expire while an
	// eviction callback runs, and Flush never calls OnEvicted.
	var sessions []*HLSSession
	for _, item := range r.sessions.Items() {
		session, ok := item.Object.(*HLSSession)
		if ok {
			sessions = append(sessions, session)
		}
	}
	// Items omitted already expired sessions. CleanupOnce covers any
	// snapshot entry also picked up by this sweep.
	r.sessions.DeleteExpired()
	r.sessions.Flush()
	r.roomMu.Unlock()
	r.personalMu.Unlock()

	var stops, removals sync.WaitGroup
	for _, session := range sessions {
		stops.Go(func() { stopHLSSession(session) })
	}
	stops.Wait()

	for _, session := range sessions {
		removals.Go(func() { cleanupHLSSession(session) })
	}
	removed := make(chan struct{})
	go func() {
		defer close(removed)
		removals.Wait()
	}()
	return len(sessions), removed
}
