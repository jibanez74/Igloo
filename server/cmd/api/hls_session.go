package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	applogger "igloo/cmd/internal/logger"
)

const (
	hlsRemuxPrevalidateTimeout = 30 * time.Second
	// Every segment fetch and keepalive refresh a personal session, so a short
	// TTL reclaims transcode capacity after a browser closes without a stop.
	hlsPersonalSessionTTL = 5 * time.Minute
	// Rooms have no keepalive and always warm from 0; evicting an idle room
	// would restart playback for everyone.
	hlsRoomSessionTTL     = 30 * time.Minute
	hlsSessionCacheSweep  = 1 * time.Minute
	hlsStartClampTailSec  = 5
	hdrTransferPQ         = "smpte2084"
	hdrTransferHLG        = "arib-std-b67"
	hlsUnknownActualStart = -1.0
	// A floor so a home server does not fill its disk mid-film, not an estimate
	// of any session's output.
	hlsMinFreeTranscodeBytes = 2 << 30
	// Active clients refresh the TTL on every segment, so a session this idle
	// is abandoned.
	hlsIdlePermitReclaimThreshold = 30 * time.Second
	// A seek waits on the window it supersedes, whose FFmpeg dies within
	// milliseconds, so the exit check runs at that scale.
	hlsSessionExitPoll = 5 * time.Millisecond
)

// Fields with no guard noted are set before the session is published and
// read-only after.
type HLSSession struct {
	// Media is the client-facing identity (keys, access checks, stops); FileID
	// is the physical file a rescan invalidates by.
	Media           mediaRef
	FileID          int64
	OwnerUserID     int64
	PlaybackSession string
	TempDir         string
	Cmd             *exec.Cmd
	Cancel          context.CancelFunc
	StopOnce        sync.Once
	CleanupOnce     sync.Once
	// A nil Logger (bare test sessions) suppresses reporting, never cleanup.
	Logger        applogger.LoggerInterface
	DurationSec   float64
	StartSec      float64
	Exited        bool
	ExitErr       error
	ExpectedStop  bool
	FinalPlaylist string
	// ExitMu guards Exited, ExitErr, ExpectedStop, FinalPlaylist and
	// ActualStartSec.
	ExitMu    sync.Mutex
	IsRoom    bool
	CopyVideo bool // true when FFmpeg uses -c:v copy for the effective session profile
	// TranscodePool is the limiter holding the video permit (none when copied);
	// source of truth for permit ownership and idle reclaim.
	TranscodePool       hlsTranscodePool
	IndependentSegments bool
	// Differs from the requested profile when the remux safety gate forced a
	// transcode.
	EffectiveProfile      string
	RequestedAudioProfile *helpers.HLSAudioProfileRequest
	EffectiveAudioProfile *helpers.HLSResolvedAudioProfile
	// Reported offset: StartSec, or for a positive copy-video start the measured
	// landing capped at it. Negative means unknown. Guarded by ExitMu.
	ActualStartSec float64
	// Closes when a copy-video start measurement finishes; nil when the start
	// was known at creation.
	actualStartReady chan struct{}
	// The playlist-sizing rate (hlsPlaylistFrameRate), not the nominal rate
	// HLSParams gets; zero means unknown.
	SourceFrameRate float64
	StartedAt       time.Time
	FirstServeOnce  sync.Once
}

func (s *HLSSession) setActualStartSec(startSec float64) {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()

	s.ActualStartSec = startSec
}

func (s *HLSSession) actualStartSec() float64 {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()

	return s.ActualStartSec
}

func (s *HLSSession) awaitActualStart(ctx context.Context, maxWait time.Duration) {
	if s.actualStartReady == nil {
		return
	}

	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case <-s.actualStartReady:
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (s *HLSSession) currentFinalPlaylist() string {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()

	return s.FinalPlaylist
}

func (s *HLSSession) exitStatus() (bool, error) {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()

	return s.Exited, s.ExitErr
}

// ExpectedStop tells an Igloo-requested stop (which also exits with an error)
// from a real failure.
func (s *HLSSession) failed() bool {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()

	return s.Exited && s.ExitErr != nil && !s.ExpectedStop
}

// cleanupHLSSession sets ExpectedStop before canceling FFmpeg or removing the
// temp dir, so a request that finds its file missing sees the stop.
func (s *HLSSession) stopped() bool {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()

	return s.ExpectedStop
}

// Maps to HTTP 422: a media-profile problem, not a malformed query.
type hlsAudioMetadataError struct {
	Media      mediaRef
	AudioTrack int
}

func (e *hlsAudioMetadataError) Error() string {
	return fmt.Sprintf(
		"audio track %d of %s has no stored channel metadata; cannot resolve the requested audio profile",
		e.AudioTrack, e.Media,
	)
}

// Maps to HTTP 500: a non-retryable install problem.
type hlsAudioEncoderUnavailableError struct {
	Encoder string
}

func (e *hlsAudioEncoderUnavailableError) Error() string {
	return fmt.Sprintf("this server's ffmpeg build does not provide the %q audio encoder", e.Encoder)
}

// PublicMessage is safe for clients; Error keeps media context for logs.
type hlsInvalidAudioSelectionError struct {
	Media         mediaRef
	PublicMessage string
}

func (e *hlsInvalidAudioSelectionError) Error() string {
	return fmt.Sprintf("%s: %s", e.Media, e.PublicMessage)
}

// A rescan may repair these rows; changing the request cannot.
type hlsMediaMetadataError struct {
	Media  mediaRef
	Reason string
}

func (e *hlsMediaMetadataError) Error() string {
	return fmt.Sprintf("%s has unusable stored media metadata: %s", e.Media, e.Reason)
}

type hlsSessionStartParams struct {
	Source           playbackSource
	PrimaryVideo     *database.VideoStream
	SelectedAudio    *database.AudioStream
	RequestedProfile string
	EffectiveProfile string
	AudioTrack       *int
	// The remux-safety fallback copies these params and keeps both profiles.
	RequestedAudioProfile *helpers.HLSAudioProfileRequest
	ResolvedAudioProfile  *helpers.HLSResolvedAudioProfile
	PlaybackSession       string
	StartSec              int
	IsRoom                bool
	// Resolved once at plan time so the height cap and the encoder agree even
	// if a capacity retry reruns the plan after the stored device changed.
	Device ffmpeg.HLSDeviceDecision

	// AcquireWait rides on the params so the remux-safety fallback inherits the
	// same budget.
	AcquireWait time.Duration
}

func isHDRStream(stream *database.VideoStream) bool {
	ct := strings.ToLower(strings.TrimSpace(stream.ColorTransfer.String))
	return ct == hdrTransferPQ || ct == hdrTransferHLG
}

// Unknown or NULL field_order counts as progressive: ffprobe omits it for many
// streams, and that must not cost a remux or add a deinterlace pass.
func isInterlacedStream(stream *database.VideoStream) bool {
	switch strings.ToLower(strings.TrimSpace(stream.FieldOrder.String)) {
	case "tt", "bb", "tb", "bt":
		return true
	}
	return false
}

// Untagged SD (narrower than 1280, at most 576 tall) is BT.601, as players read
// it. The transcode tags output BT.709, so the matrix is converted, not
// relabelled.
func isBT601Stream(stream *database.VideoStream) bool {
	switch strings.ToLower(strings.TrimSpace(stream.ColorSpace.String)) {
	case "smpte170m", "bt470bg":
		return true
	case "", "unknown":
		return stream.Width < 1280 && stream.Height <= 576
	}
	return false
}

// Separates real VFR from rounding noise (23.976 vs 24000/1001).
const hlsVFRRelativeTolerance = 0.005

// Only feeds the session log; no filter acts on it.
func isVFRStream(stream *database.VideoStream) bool {
	if !stream.AvgFrameRate.Valid || stream.FrameRate <= 0 {
		return false
	}
	avg := helpers.ParseFrameRate(stream.AvgFrameRate.String)
	if avg <= 0 {
		return false
	}
	return math.Abs(avg-stream.FrameRate)/stream.FrameRate > hlsVFRRelativeTolerance
}

// The lower of nominal and average rates: Matroska muxers inflate r_frame_rate
// (1000/1), and an overestimate re-advertises the phantom final segment
// HLSSegmentCount removes. Zero means unknown.
func hlsPlaylistFrameRate(stream *database.VideoStream) float64 {
	nominal := stream.FrameRate
	avg := 0.0
	if stream.AvgFrameRate.Valid {
		avg = helpers.ParseFrameRate(stream.AvgFrameRate.String)
	}

	switch {
	case nominal > 0 && avg > 0:
		return math.Min(nominal, avg)
	case nominal > 0:
		return nominal
	default:
		return avg
	}
}

// HE-AAC in fMP4 HLS is spotty and an unknown profile proves nothing. Channel
// count is not gated: browsers downmix AAC-LC themselves.
func isCopySafeAACStream(stream *database.AudioStream) bool {
	return strings.EqualFold(strings.TrimSpace(stream.Codec), "aac") &&
		strings.EqualFold(strings.TrimSpace(stream.CodecProfile.String), "LC")
}

// Diagnostics only (headers, logs); never feeds FFmpeg arguments.
func legacyEffectiveHLSAudio(stream *database.AudioStream, copyAudio bool) *helpers.HLSResolvedAudioProfile {
	if copyAudio {
		bitrate := ""
		if stream.BitRate > 0 {
			bitrate = strconv.FormatInt(stream.BitRate, 10)
		}
		return &helpers.HLSResolvedAudioProfile{
			Codec:         helpers.HLSAudioCodecAAC,
			Channels:      int(stream.Channels),
			ChannelLayout: strings.TrimSpace(stream.ChannelLayout.String),
			Bitrate:       bitrate,
			SampleRate:    int(stream.SampleRate.Int64),
		}
	}

	return &helpers.HLSResolvedAudioProfile{
		Codec:         helpers.HLSAudioCodecAAC,
		Encoder:       helpers.HLS_LEGACY_AUDIO_ENCODER,
		Channels:      helpers.HLS_LEGACY_AUDIO_CHANNELS,
		ChannelLayout: helpers.HLSDefaultChannelLayoutName(helpers.HLS_LEGACY_AUDIO_CHANNELS),
		Bitrate:       helpers.HLS_LEGACY_AUDIO_BITRATE,
	}
}

func isBrowserSafeH264RemuxCandidate(stream *database.VideoStream) (bool, string) {
	if !helpers.IsBrowserCompatibleH264(stream.Codec) {
		return false, fmt.Sprintf("requested remux is not supported for codec %q", stream.Codec)
	}

	if stream.BitDepth.Valid && stream.BitDepth.Int64 > 8 {
		return false, fmt.Sprintf("requested remux is not supported for %d-bit H.264", stream.BitDepth.Int64)
	}

	if stream.PixelFormat.Valid && isNonBrowserH264PixelFormat(stream.PixelFormat.String) {
		return false, fmt.Sprintf("requested remux is not supported for pixel format %q", stream.PixelFormat.String)
	}

	if stream.CodecProfile.Valid && isNonBrowserH264Profile(stream.CodecProfile.String) {
		return false, fmt.Sprintf("requested remux is not supported for H.264 profile %q", stream.CodecProfile.String)
	}

	// Browsers do not deinterlace, so a copied interlaced stream displays
	// combed; only the transcode path can apply yadif.
	if isInterlacedStream(stream) {
		return false, fmt.Sprintf("requested remux is not supported for interlaced content (field_order %q)", stream.FieldOrder.String)
	}

	return true, ""
}

func isRemuxCandidate(stream *database.VideoStream, videoCodecs helpers.HLSVideoCodecs) (bool, string) {
	isHEVC := helpers.IsHEVC(stream.Codec)
	if isHEVC && videoCodecs.HEVC {
		return isHEVCRemuxCandidate(stream)
	}
	return isBrowserSafeH264RemuxCandidate(stream)
}

// 4:2:0 at 8 or 10 bits; Rext and multilayer profiles are left to a transcode.
var remuxHEVCProfiles = map[string]bool{
	"main":    true,
	"main 10": true,
}

var remuxHEVCPixelFormats = map[string]bool{
	"yuv420p":     true,
	"yuv420p10le": true,
}

// Base-layer ids a copy plays as plain HEVC: HDR10 (1, 6), SDR (2), HLG (4). Id
// 0 (profile 5) has none; its colors need Dolby Vision reshaping.
var remuxDolbyVisionBaseLayers = map[int64]bool{
	1: true,
	2: true,
	4: true,
	6: true,
}

func isHEVCRemuxCandidate(stream *database.VideoStream) (bool, string) {
	if stream.BitDepth.Valid && stream.BitDepth.Int64 > 10 {
		return false, fmt.Sprintf("requested remux is not supported for %d-bit HEVC", stream.BitDepth.Int64)
	}

	pixelFormat := strings.ToLower(strings.TrimSpace(stream.PixelFormat.String))
	unsupportedPixelFormat := pixelFormat != "" && !remuxHEVCPixelFormats[pixelFormat]
	if unsupportedPixelFormat {
		return false, fmt.Sprintf("requested remux is not supported for pixel format %q", stream.PixelFormat.String)
	}

	profile := strings.ToLower(strings.TrimSpace(stream.CodecProfile.String))
	unsupportedProfile := profile != "" && !remuxHEVCProfiles[profile]
	if unsupportedProfile {
		return false, fmt.Sprintf("requested remux is not supported for HEVC profile %q", stream.CodecProfile.String)
	}

	if isInterlacedStream(stream) {
		return false, fmt.Sprintf("requested remux is not supported for interlaced content (field_order %q)", stream.FieldOrder.String)
	}

	unplayableBaseLayer := stream.DvBlSignalCompatibilityID.Valid && !remuxDolbyVisionBaseLayers[stream.DvBlSignalCompatibilityID.Int64]
	if unplayableBaseLayer {
		return false, fmt.Sprintf("requested remux is not supported for Dolby Vision profile %d without a compatible base layer", stream.DvProfile.Int64)
	}

	return true, ""
}

func isNonBrowserH264Profile(profile string) bool {
	profile = strings.ToLower(strings.TrimSpace(profile))
	unsupportedMarkers := []string{
		"10",
		"4:2:2",
		"422",
		"4:4:4",
		"444",
	}
	for _, marker := range unsupportedMarkers {
		if strings.Contains(profile, marker) {
			return true
		}
	}
	return false
}

// An allowlist: substring matching misreads 8-bit names (nv12 contains 12,
// yuv410p contains 10). Keep in sync with web/src/lib/playback.ts.
var browserSafeH264PixelFormats = map[string]bool{
	"yuv420p":  true,
	"yuvj420p": true,
	"nv12":     true,
	"nv21":     true,
}

func isNonBrowserH264PixelFormat(pixelFormat string) bool {
	pixelFormat = strings.ToLower(strings.TrimSpace(pixelFormat))
	if pixelFormat == "" {
		return false
	}

	return !browserSafeH264PixelFormats[pixelFormat]
}

func audioTrackCacheKey(audioTrack *int) string {
	if audioTrack == nil {
		return "audio:none"
	}
	return fmt.Sprintf("audio:%d", *audioTrack)
}

// The effective channel count is not part of the key; it resolves
// deterministically from the movie and audio row.
func hlsAudioModeKey(audioProfile *helpers.HLSAudioProfileRequest) string {
	if audioProfile == nil {
		return "legacy"
	}
	return fmt.Sprintf("explicit:%s:%d", audioProfile.Codec, audioProfile.MaxChannels)
}

// Reload is not part of it. The media ref carries its kind, so a movie and an
// episode with the same id never share a session.
func HLSSessionKey(p hlsRequestParams, ownerUserID int64) string {
	return fmt.Sprintf("user:%d:%s:%s:%s:%s:%s:session:%s:start:%d", ownerUserID, p.Media, p.Profile, audioTrackCacheKey(p.AudioTrack), hlsAudioModeKey(p.AudioProfile), p.VideoCodecs.SessionKey(), p.PlaybackSession, p.StartSec)
}

// The room: prefix never collides with a personal key.
func RoomHLSSessionKey(roomID int64) string {
	return fmt.Sprintf("room:%d", roomID)
}

func (app *Application) RefreshHLSSessionTTL(key string, session *HLSSession) bool {
	if session != nil && session.IsRoom {
		app.HLSSessionCache.Set(key, session, hlsRoomSessionTTL)
		return true
	}

	app.PersonalHLSMu.Lock()
	defer app.PersonalHLSMu.Unlock()

	raw, ok := app.HLSSessionCache.Get(key)
	if !ok || raw != session {
		return false
	}
	app.HLSSessionCache.Set(key, session, hlsPersonalSessionTTL)
	return true
}

// Personal callers clean up the returned session after releasing PersonalHLSMu.
func (app *Application) deleteHLSSession(key string) *HLSSession {
	raw, ok := app.HLSSessionCache.Get(key)
	app.HLSSessionCache.Delete(key)
	if !ok {
		return nil
	}
	session, ok := raw.(*HLSSession)
	if !ok {
		return nil
	}
	return session
}

func (app *Application) removePersonalHLSSession(key string) {
	app.PersonalHLSMu.Lock()
	session := app.deleteHLSSession(key)
	app.PersonalHLSMu.Unlock()

	cleanupHLSSession(session)
}

// A failed session is dropped: retries would refresh its TTL and keep getting
// the same failure while holding a per-user slot. Only manifests come through
// here, so segments keep serving what was written.
func (app *Application) cachedPersonalHLSSession(key string, media mediaRef, ownerUserID int64) (*HLSSession, error) {
	raw, ok := app.HLSSessionCache.Get(key)
	if !ok {
		return nil, nil
	}

	session, typeOK := raw.(*HLSSession)
	if !typeOK || session == nil {
		app.removePersonalHLSSession(key)
		return nil, nil
	}
	if !canAccessPersonalHLSSession(session, media, ownerUserID) {
		return nil, errHLSSessionNotFound
	}
	if session.failed() {
		app.evictFailedPersonalHLSSession(key, session)
		return nil, nil
	}
	if !app.RefreshHLSSessionTTL(key, session) {
		return nil, nil
	}
	return session, nil
}

// Only if still the cached one, so a concurrent replacement is left alone.
func (app *Application) evictFailedPersonalHLSSession(key string, session *HLSSession) {
	app.PersonalHLSMu.Lock()
	raw, ok := app.HLSSessionCache.Get(key)
	evicted := ok && raw == session
	if evicted {
		app.deleteHLSSession(key)
	}
	app.PersonalHLSMu.Unlock()

	if !evicted {
		return
	}
	cleanupHLSSession(session)
	app.Logger.Info("failed hls session replaced",
		"media", session.Media.String(),
		"owner_user_id", session.OwnerUserID,
		"session_dir", filepath.Base(session.TempDir),
	)
}

func (app *Application) cleanupPersonalHLSSessionsForOwner(media mediaRef, ownerUserID int64, playbackSession string, keepKey string) int {
	app.PersonalHLSMu.Lock()
	sessions := app.cleanupPersonalHLSSessionsForOwnerLocked(media, ownerUserID, playbackSession, keepKey)
	app.PersonalHLSMu.Unlock()

	cleanupRemovedHLSSessions(sessions)
	return len(sessions)
}

func (app *Application) retireSupersededPersonalHLSSessions(media mediaRef, ownerUserID int64, playbackSession string, keepKey string) {
	app.PersonalHLSMu.Lock()
	removed := app.cleanupPersonalHLSSessionsForOwnerLocked(media, ownerUserID, playbackSession, keepKey)
	app.PersonalHLSMu.Unlock()

	app.retireDisplacedHLSSessions(removed)
}

// Requires PersonalHLSMu. Removes only this client's superseded windows (same
// media and playback_session UUID); the owner's other clients (e.g. a TV) are
// never touched.
func (app *Application) cleanupPersonalHLSSessionsForOwnerLocked(media mediaRef, ownerUserID int64, playbackSession string, keepKey string) []*HLSSession {
	var removed []*HLSSession
	for key, item := range app.HLSSessionCache.Items() {
		if key == keepKey {
			continue
		}
		session, ok := item.Object.(*HLSSession)
		if !ok || session == nil || !canAccessPersonalHLSSession(session, media, ownerUserID) {
			continue
		}
		if session.PlaybackSession == playbackSession {
			removed = append(removed, app.deleteHLSSession(key))
		}
	}
	return removed
}

func cleanupRemovedHLSSessions(sessions []*HLSSession) {
	for _, session := range sessions {
		cleanupHLSSession(session)
	}
}

// FFmpeg stops in line to free the permit and CPU; output deletion runs in the
// background (gigabytes, up to a second). On a nearly full disk it stays in
// line so the next free-space check sees the space.
func (app *Application) retireDisplacedHLSSessions(sessions []*HLSSession) {
	if len(sessions) == 0 {
		return
	}

	freeBytes, err := freeDiskBytes(app.hlsTranscodeRoot())
	lowOnSpace := err == nil && freeBytes < hlsMinFreeTranscodeBytes
	if lowOnSpace {
		cleanupRemovedHLSSessions(sessions)
		return
	}

	for _, session := range sessions {
		if session == nil {
			continue
		}
		stopHLSSession(session)
		app.Wait.Go(func() {
			cleanupHLSSession(session)
		})
	}
}

// Teardown runs in app.Wait-tracked goroutines because the scanner calls this
// holding ScannerDBMu and cleanupHLSSession can block for seconds. Addressed by
// kind and FileID because a combined TV file backs several episode refs. No
// room tombstone: the room still exists and re-validates its track pins on the
// next manifest.
func (app *Application) invalidateHLSSessionsForFile(kind mediaKind, fileID int64) {
	var removed []*HLSSession

	app.PersonalHLSMu.Lock()
	for key, item := range app.HLSSessionCache.Items() {
		session, ok := item.Object.(*HLSSession)
		if !ok || session == nil || session.IsRoom || session.Media.Kind != kind || session.FileID != fileID {
			continue
		}
		deleted := app.deleteHLSSession(key)
		if deleted != nil {
			removed = append(removed, deleted)
		}
	}
	app.PersonalHLSMu.Unlock()

	app.RoomHLSMu.Lock()
	for key, item := range app.HLSSessionCache.Items() {
		session, ok := item.Object.(*HLSSession)
		if !ok || session == nil || !session.IsRoom || session.Media.Kind != kind || session.FileID != fileID {
			continue
		}
		deleted := app.deleteHLSSession(key)
		if deleted != nil {
			removed = append(removed, deleted)
		}
	}
	app.RoomHLSMu.Unlock()

	for _, session := range removed {
		app.Wait.Add(1)
		go func(target *HLSSession) {
			defer app.Wait.Done()
			cleanupHLSSession(target)
		}(session)
	}
}

// Nothing of theirs can refresh these, so each would keep encoding and holding
// its permit until the TTL ran out.
func (app *Application) stopPersonalHLSSessionsForOwner(ownerUserID int64) {
	app.PersonalHLSMu.Lock()
	var removed []*HLSSession
	for _, entry := range app.personalHLSSessionsForOwnerLocked(ownerUserID) {
		removed = append(removed, app.deleteHLSSession(entry.key))
	}
	app.PersonalHLSMu.Unlock()

	cleanupRemovedHLSSessions(removed)
}

// Every access resets the full TTL, so ascending Expiration is LRU order.
// Requires PersonalHLSMu.
func (app *Application) personalHLSSessionsForOwnerLocked(ownerUserID int64) []hlsOwnedSessionEntry {
	var entries []hlsOwnedSessionEntry
	for key, item := range app.HLSSessionCache.Items() {
		session, ok := item.Object.(*HLSSession)
		if !ok || session == nil || session.IsRoom || session.OwnerUserID != ownerUserID {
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

type hlsPlaybackWindow struct {
	ownerUserID     int64
	media           mediaRef
	playbackSession string
}

func (window hlsPlaybackWindow) names(session *HLSSession) bool {
	return session.PlaybackSession == window.playbackSession &&
		canAccessPersonalHLSSession(session, window.media, window.ownerUserID)
}

type hlsPersonalSessionReservation struct {
	app         *Application
	ownerUserID int64
	replaces    *hlsPlaybackWindow
	once        sync.Once
}

func (reservation *hlsPersonalSessionReservation) release() {
	reservation.once.Do(func() {
		app := reservation.app
		app.PersonalHLSMu.Lock()
		reservation.endLocked()
		app.PersonalHLSMu.Unlock()
	})
}

// Requires PersonalHLSMu.
func (reservation *hlsPersonalSessionReservation) endLocked() {
	app := reservation.app
	remaining := app.PersonalHLSReservations[reservation.ownerUserID] - 1
	if remaining > 0 {
		app.PersonalHLSReservations[reservation.ownerUserID] = remaining
	} else {
		delete(app.PersonalHLSReservations, reservation.ownerUserID)
	}

	if reservation.replaces == nil {
		return
	}
	window := *reservation.replaces
	replacing := app.PersonalHLSReplacing[window] - 1
	if replacing > 0 {
		app.PersonalHLSReplacing[window] = replacing
	} else {
		delete(app.PersonalHLSReplacing, window)
	}
}

// Refuses and stops the session once shutdown has begun: the shutdown teardown
// already emptied the cache, so a published session would outlive the server.
func (reservation *hlsPersonalSessionReservation) commit(
	media mediaRef,
	key string,
	session *HLSSession,
) error {
	var commitErr error
	reservation.once.Do(func() {
		app := reservation.app
		app.PersonalHLSMu.Lock()
		var removed []*HLSSession
		shuttingDown := app.hlsShuttingDown()
		if shuttingDown {
			commitErr = errHLSShuttingDown
		} else {
			removed = app.cleanupPersonalHLSSessionsForOwnerLocked(
				media,
				reservation.ownerUserID,
				session.PlaybackSession,
				key,
			)
			app.HLSSessionCache.Set(key, session, hlsPersonalSessionTTL)
		}

		reservation.endLocked()
		app.PersonalHLSMu.Unlock()

		// The new session was never cached, so nothing else tears it down.
		if shuttingDown {
			cleanupHLSSession(session)
			return
		}
		app.retireDisplacedHLSSessions(removed)
	})
	return commitErr
}

// Windows this start supersedes (and those other in-flight starts supersede) do
// not count against the cap: the start retires them only once its plan
// succeeds, so a failed replacement never ends them.
func (app *Application) reservePersonalHLSSession(
	media mediaRef,
	ownerUserID int64,
	playbackSession string,
) (*hlsPersonalSessionReservation, error) {
	app.PersonalHLSMu.Lock()

	app.HLSSessionCache.DeleteExpired()
	var removed []*HLSSession

	window := hlsPlaybackWindow{ownerUserID: ownerUserID, media: media, playbackSession: playbackSession}
	limit := app.hlsMaxPersonalSessionsPerUser()
	entries := slices.DeleteFunc(
		app.personalHLSSessionsForOwnerLocked(ownerUserID),
		func(entry hlsOwnedSessionEntry) bool {
			return app.personalHLSWindowReplacedLocked(window, entry.session)
		},
	)
	reserved := app.PersonalHLSReservations[ownerUserID]
	// Evicting cached sessions only makes room when the in-flight reservations
	// leave some; otherwise it would kill them all and still refuse.
	for reserved < limit && len(entries)+reserved >= limit && len(entries) > 0 {
		victim := entries[0]
		entries = entries[1:]
		removed = append(removed, app.deleteHLSSession(victim.key))
		app.Logger.Info(
			"hls session evicted by per-user cap",
			"owner_user_id", ownerUserID,
			"victim_key", victim.key,
			"limit", limit,
		)
	}

	if len(entries)+reserved >= limit {
		app.PersonalHLSMu.Unlock()
		app.retireDisplacedHLSSessions(removed)
		return nil, &hlsPersonalSessionCapacityError{MaxActive: limit}
	}

	app.PersonalHLSReservations[ownerUserID] = reserved + 1
	app.PersonalHLSReplacing[window]++
	reservation := &hlsPersonalSessionReservation{
		app:         app,
		ownerUserID: ownerUserID,
		replaces:    &window,
	}
	app.PersonalHLSMu.Unlock()

	app.retireDisplacedHLSSessions(removed)
	return reservation, nil
}

// Requires PersonalHLSMu.
func (app *Application) personalHLSWindowReplacedLocked(current hlsPlaybackWindow, session *HLSSession) bool {
	if current.names(session) {
		return true
	}
	for window := range app.PersonalHLSReplacing {
		if window.names(session) {
			return true
		}
	}
	return false
}

// Only the requested pool is searched: evicting a hardware encode frees nothing
// for a CPU waiter. Active clients refresh the TTL on every segment, so a
// playing device is never reclaimed.
func (app *Application) reclaimIdlePersonalHLSSessionForOwner(ownerUserID int64, pool hlsTranscodePool) bool {
	app.PersonalHLSMu.Lock()

	maxExpiration := time.Now().Add(hlsPersonalSessionTTL - hlsIdlePermitReclaimThreshold).UnixNano()
	for _, entry := range app.personalHLSSessionsForOwnerLocked(ownerUserID) {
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

		session := app.deleteHLSSession(entry.key)
		app.PersonalHLSMu.Unlock()
		cleanupHLSSession(session)
		app.Logger.Info("idle hls session reclaimed for transcode capacity",
			"owner_user_id", ownerUserID,
			"pool", pool.String(),
			"victim_key", entry.key,
		)
		return true
	}
	app.PersonalHLSMu.Unlock()
	return false
}

func (app *Application) hlsMaxPersonalSessionsPerUser() int {
	if app.HLSMaxPersonalSessionsPerUser > 0 {
		return app.HLSMaxPersonalSessionsPerUser
	}
	return hlsMaxPersonalSessionsPerUserDefault
}

func canAccessPersonalHLSSession(session *HLSSession, media mediaRef, ownerUserID int64) bool {
	return session != nil &&
		!session.IsRoom &&
		session.Media == media &&
		session.OwnerUserID == ownerUserID
}

var errWatchRoomDeleted = errors.New("watch room was deleted")

func (app *Application) markRoomHLSSessionDeleted(roomID int64) {
	app.RoomHLSTombstone.SetDefault(RoomHLSSessionKey(roomID), struct{}{})
}

func (app *Application) isRoomHLSSessionDeleted(roomID int64) bool {
	_, deleted := app.RoomHLSTombstone.Get(RoomHLSSessionKey(roomID))
	return deleted
}

func (app *Application) storeRoomHLSSessionIfActive(roomID int64, key string, session *HLSSession) error {
	app.RoomHLSMu.Lock()
	// See hlsPersonalSessionReservation.commit for why shutdown refuses here.
	shuttingDown := app.hlsShuttingDown()
	if shuttingDown {
		app.RoomHLSMu.Unlock()
		cleanupHLSSession(session)
		return errHLSShuttingDown
	}
	deleted := app.isRoomHLSSessionDeleted(roomID)
	if !deleted {
		// Set does not fire OnEvicted, so overwriting an expired but unswept
		// key would leak its FFmpeg and temp dir. Sweep first, as
		// reservePersonalHLSSession does.
		app.HLSSessionCache.DeleteExpired()
		app.HLSSessionCache.Set(key, session, hlsRoomSessionTTL)
	}
	app.RoomHLSMu.Unlock()

	if deleted {
		cleanupHLSSession(session)
		return fmt.Errorf("watch room %d: %w during hls session creation", roomID, errWatchRoomDeleted)
	}

	return nil
}

func (app *Application) getActiveRoomHLSSession(roomID int64, key string) (*HLSSession, bool, error) {
	app.RoomHLSMu.Lock()
	defer app.RoomHLSMu.Unlock()

	if app.isRoomHLSSessionDeleted(roomID) {
		return nil, false, fmt.Errorf("watch room %d: %w", roomID, errWatchRoomDeleted)
	}

	raw, ok := app.HLSSessionCache.Get(key)
	if !ok {
		return nil, false, nil
	}
	session, typeOK := raw.(*HLSSession)
	if !typeOK {
		return nil, false, fmt.Errorf("cached HLS session %q has unexpected type %T", key, raw)
	}

	app.RefreshHLSSessionTTL(key, session)
	return session, true, nil
}

// A failed room session is dropped so the caller starts a new one; member
// requests refresh its TTL, so it would never expire. Segments use
// getActiveRoomHLSSession.
func (app *Application) liveRoomHLSSession(roomID int64, key string) (*HLSSession, bool, error) {
	session, found, err := app.getActiveRoomHLSSession(roomID, key)
	if err != nil || !found || !session.failed() {
		return session, found, err
	}

	app.RoomHLSMu.Lock()
	raw, ok := app.HLSSessionCache.Get(key)
	evicted := ok && raw == session
	if evicted {
		app.deleteHLSSession(key)
	}
	app.RoomHLSMu.Unlock()

	if evicted {
		cleanupHLSSession(session)
		app.Logger.Info("failed watch room hls session replaced",
			"room_id", roomID,
			"session_dir", filepath.Base(session.TempDir),
		)
	}
	return nil, false, nil
}

func cleanupHLSSession(session *HLSSession) {
	if session == nil {
		return
	}

	session.CleanupOnce.Do(func() {
		stopHLSSession(session)

		if session.TempDir != "" {
			removeErr := os.RemoveAll(session.TempDir)
			if removeErr != nil && session.Logger != nil {
				// A leaked dir survives until the next boot sweep, so at least
				// leave a trace of it.
				session.Logger.Warn("failed to remove hls session temp dir",
					"media", session.Media.String(),
					"temp_dir", session.TempDir,
					"error", removeErr,
				)
			}
		}
	})
}

func stopHLSSession(session *HLSSession) {
	session.StopOnce.Do(func() {
		session.ExitMu.Lock()
		session.ExpectedStop = true
		exited := session.Exited
		cancel := session.Cancel
		session.ExitMu.Unlock()

		if cancel != nil {
			cancel()
		}

		if session.Cmd != nil && session.Cmd.Process != nil && !exited {
			exited = waitForHLSSessionExit(session, 2*time.Second)
			if !exited {
				_ = session.Cmd.Process.Kill()
				_ = waitForHLSSessionExit(session, 2*time.Second)
			}
		}
	})
}

func (app *Application) hlsTranscodeRoot() string {
	return app.transcodeRootOf(app.CurrentSettings())
}

func (app *Application) transcodeRootOf(settings *database.Setting) string {
	if strings.TrimSpace(settings.TranscodeDir) != "" {
		return settings.TranscodeDir
	}
	return app.Config.TranscodeDir
}

func waitForHLSSessionExit(session *HLSSession, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		exited, _ := session.exitStatus()
		if exited {
			return true
		}
		time.Sleep(hlsSessionExitPoll)
	}

	exited, _ := session.exitStatus()
	return exited
}

func normalizedHLSStartSec(startSec int, durationSec float64) int {
	if float64(startSec) < durationSec {
		return startSec
	}

	return max(0, int(durationSec)-hlsStartClampTailSec)
}

// An unreadable statfs must not take playback down, so a measuring failure is
// not a refusal.
func (app *Application) checkHLSTranscodeSpace(transcodeRoot string) error {
	freeBytes, err := freeDiskBytes(transcodeRoot)
	if err != nil {
		app.Logger.Warn("could not measure transcode directory free space",
			"path", transcodeRoot,
			"error", err.Error(),
		)
		return nil
	}

	if freeBytes >= hlsMinFreeTranscodeBytes {
		return nil
	}

	app.Logger.Error("refusing hls session: transcode directory is nearly full",
		"path", transcodeRoot,
		"free_bytes", freeBytes,
		"required_bytes", uint64(hlsMinFreeTranscodeBytes),
	)

	return &hlsStorageCapacityError{
		FreeBytes:     freeBytes,
		RequiredBytes: hlsMinFreeTranscodeBytes,
	}
}

func (app *Application) hlsShuttingDown() bool {
	return app.HLSShutdown != nil && app.HLSShutdown.Err() != nil
}

func (app *Application) startHLSSession(ctx context.Context, params *hlsSessionStartParams) (*HLSSession, error) {
	shuttingDown := app.hlsShuttingDown()
	if shuttingDown {
		return nil, errHLSShuttingDown
	}
	startedAt := time.Now()
	videoCodec := strings.ToLower(params.PrimaryVideo.Codec)
	audioCodec := ""
	audioCodecProfile := ""
	copyAudio := false
	audioStreamIndex := -1
	explicitAudio := params.ResolvedAudioProfile != nil
	var effectiveAudio *helpers.HLSResolvedAudioProfile
	if params.SelectedAudio != nil {
		audioCodec = strings.ToLower(params.SelectedAudio.Codec)
		audioCodecProfile = params.SelectedAudio.CodecProfile.String
		// Explicit requests always encode with the resolved profile; the legacy
		// AAC copy decision must not leak into explicit mode.
		copyAudio = !explicitAudio && isCopySafeAACStream(params.SelectedAudio)
		// ffmpeg's -map 0:N addresses the container's global stream numbering,
		// so hand it the absolute ffprobe index rather than the ordinal.
		audioStreamIndex = int(params.SelectedAudio.StreamIndex)

		if explicitAudio {
			effectiveAudio = params.ResolvedAudioProfile
		} else {
			effectiveAudio = legacyEffectiveHLSAudio(params.SelectedAudio, copyAudio)
		}
	}
	sourceIsHDR := isHDRStream(params.PrimaryVideo)
	copyVideo := params.EffectiveProfile == helpers.HLS_PROFILE_REMUX
	tonemapHDR := sourceIsHDR && params.EffectiveProfile != helpers.HLS_PROFILE_REMUX
	deinterlace := !copyVideo && isInterlacedStream(params.PrimaryVideo)
	convertBT601 := !copyVideo && !tonemapHDR && isBT601Stream(params.PrimaryVideo)
	vfrDetected := isVFRStream(params.PrimaryVideo)

	ffmpegCaps := app.FFmpeg.Capabilities()
	deviceDecision := params.Device
	pool := hlsTranscodePoolFor(copyVideo, deviceDecision.Effective)

	transcodeRoot := app.hlsTranscodeRoot()

	_, mkdirErr := helpers.GetOrCreateDir(transcodeRoot)
	if mkdirErr != nil {
		return nil, fmt.Errorf("failed to create transcode directory %s: %w", transcodeRoot, mkdirErr)
	}

	// A session writes the whole remaining movie, so refuse up front on a
	// nearly full disk rather than truncate mid-stream.
	spaceErr := app.checkHLSTranscodeSpace(transcodeRoot)
	if spaceErr != nil {
		return nil, spaceErr
	}

	tempDir, err := os.MkdirTemp(transcodeRoot, "igloo-hls-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}

	releaseTranscode := func() {}
	if pool != hlsTranscodePoolNone {
		releaseTranscode, err = app.acquireHLSTranscodeSlot(ctx, pool, params.AcquireWait)
		if err != nil {
			removeErr := os.RemoveAll(tempDir)
			if removeErr != nil {
				app.Logger.Warn("failed to remove hls temp dir after transcode limiter rejection",
					"media", params.Source.Ref.String(),
					"temp_dir", tempDir,
					"error", removeErr,
				)
			}
			return nil, err
		}
	}

	startSec := float64(params.StartSec)
	startSegment := int64(startSec / float64(helpers.HLS_SEGMENT_TIME_SEC))
	videoStreamIndex := int(params.PrimaryVideo.StreamIndex)

	hlsRunParams := ffmpeg.HLSParams{
		SourcePath:       params.Source.FilePath,
		OutDir:           tempDir,
		Profile:          params.EffectiveProfile,
		VideoStreamIndex: videoStreamIndex,
		AudioStreamIndex: audioStreamIndex,
		HWDevice:         deviceDecision.Effective,
		CopyVideo:        copyVideo,
		CopyVideoTag:     helpers.HLSCopyVideoTag(params.PrimaryVideo.Codec),
		CopyAudio:        copyAudio,
		AudioProfile:     params.ResolvedAudioProfile, // nil keeps legacy sessions on CopyAudio/AAC stereo
		StartSec:         startSec,
		TonemapHDR:       tonemapHDR,
		Deinterlace:      deinterlace,
		SourceFrameRate:  params.PrimaryVideo.FrameRate,
		Capabilities:     ffmpegCaps,
		ConvertBT601:     convertBT601,
	}

	runCtx, cancel := context.WithCancel(context.Background())
	session := &HLSSession{
		Media:                 params.Source.Ref,
		FileID:                params.Source.FileID,
		PlaybackSession:       params.PlaybackSession,
		TempDir:               tempDir,
		Cancel:                cancel,
		Logger:                app.Logger,
		DurationSec:           params.Source.Duration.Float64,
		StartSec:              startSec,
		IsRoom:                params.IsRoom,
		CopyVideo:             copyVideo,
		TranscodePool:         pool,
		IndependentSegments:   ffmpeg.HLSSegmentsAreIndependent(hlsRunParams),
		EffectiveProfile:      params.EffectiveProfile,
		RequestedAudioProfile: params.RequestedAudioProfile,
		EffectiveAudioProfile: effectiveAudio,
		SourceFrameRate:       hlsPlaylistFrameRate(params.PrimaryVideo),
		// Re-encoding seeks accurately, so a transcode starts exactly where it
		// was asked to. Copy-video cannot and is measured below.
		ActualStartSec: startSec,
		StartedAt:      startedAt,
	}

	audioTrackLogValue := "none"
	if params.AudioTrack != nil {
		audioTrackLogValue = strconv.Itoa(*params.AudioTrack)
	}

	rotationLogValue := "none"
	if params.PrimaryVideo.Rotation.Valid {
		rotationLogValue = strconv.FormatInt(params.PrimaryVideo.Rotation.Int64, 10)
	}

	requestedAudioMode := "legacy"
	if params.RequestedAudioProfile != nil {
		requestedAudioMode = "explicit"
	}

	startLogAttrs := []any{
		"session_dir", filepath.Base(tempDir),
		"playback_session", params.PlaybackSession,
		"media", params.Source.Ref.String(),
		"requested_profile", params.RequestedProfile,
		"effective_profile", params.EffectiveProfile,
		"audio_track", audioTrackLogValue,
		"start_sec", startSec,
		"start_segment", startSegment,
		"video_stream_index", videoStreamIndex,
		"audio_stream_index", audioStreamIndex,
		"video_codec", videoCodec,
		"audio_codec", audioCodec,
		"audio_codec_profile", audioCodecProfile,
		"copy_video", copyVideo,
		"copy_audio", copyAudio,
		"requested_audio_mode", requestedAudioMode,
		"source_is_hdr", sourceIsHDR,
		"tonemap_hdr", tonemapHDR,
		"deinterlace", deinterlace,
		"field_order", params.PrimaryVideo.FieldOrder.String,
		"color_space", params.PrimaryVideo.ColorSpace.String,
		"convert_bt601", convertBT601,
		"rotation", rotationLogValue,
		"vfr_detected", vfrDetected,
		"configured_hw_device", deviceDecision.Configured,
		"effective_hw_device", deviceDecision.Effective,
		"hw_fallback_reason", deviceDecision.Reason,
	}
	if params.RequestedAudioProfile != nil {
		startLogAttrs = append(startLogAttrs,
			"requested_audio_codec", string(params.RequestedAudioProfile.Codec),
			"requested_audio_max_channels", params.RequestedAudioProfile.MaxChannels,
		)
	}
	if params.SelectedAudio != nil {
		startLogAttrs = append(startLogAttrs,
			"source_audio_channels", params.SelectedAudio.Channels,
			"source_audio_channel_layout", params.SelectedAudio.ChannelLayout.String,
		)
	}
	if effectiveAudio != nil {
		audioDownmix := params.SelectedAudio != nil &&
			int64(effectiveAudio.Channels) < params.SelectedAudio.Channels
		startLogAttrs = append(startLogAttrs,
			"effective_audio_codec", string(effectiveAudio.Codec),
			"effective_audio_channels", effectiveAudio.Channels,
			"effective_audio_channel_layout", effectiveAudio.ChannelLayout,
			"effective_audio_bitrate", effectiveAudio.Bitrate,
			"effective_audio_sample_rate", effectiveAudio.SampleRate,
			"audio_downmix", audioDownmix,
		)
	}
	app.Logger.Info("hls session starting", startLogAttrs...)

	exitAudioCodec := ""
	exitAudioChannels := 0
	if effectiveAudio != nil {
		exitAudioCodec = string(effectiveAudio.Codec)
		exitAudioChannels = effectiveAudio.Channels
	}

	onExit := func(exitErr error, stderrTail []string) {
		// Published for failed exits too: terminating what FFmpeg wrote with
		// ENDLIST lets the client play to the failure instead of reloading an
		// EVENT playlist forever.
		raw, readErr := os.ReadFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME))
		if readErr == nil {
			session.ExitMu.Lock()
			session.FinalPlaylist = finalizeEventPlaylist(string(raw))
			session.ExitMu.Unlock()
		}

		// The permit goes back before Exited is published: cleanupHLSSession
		// returns as soon as it sees Exited, and the reclaim path acquires
		// right after, so releasing later would let the next start race the
		// victim's own permit.
		releaseTranscode()

		session.ExitMu.Lock()
		expectedStop := session.ExpectedStop
		session.Exited = true
		session.ExitErr = exitErr
		session.ExitMu.Unlock()

		elapsed := time.Since(startedAt).Round(time.Millisecond)

		exitLogAttrs := []any{
			"session_dir", filepath.Base(tempDir),
			"media", params.Source.Ref.String(),
			"requested_profile", params.RequestedProfile,
			"effective_profile", params.EffectiveProfile,
			"effective_audio_codec", exitAudioCodec,
			"effective_audio_channels", exitAudioChannels,
			"elapsed", elapsed.String(),
		}
		switch {
		case exitErr == nil:
			app.Logger.Info("hls session finished", exitLogAttrs...)
		case expectedStop:
			app.Logger.Info("hls session stopped", exitLogAttrs...)
		default:
			app.Logger.Error("hls session failed", append(exitLogAttrs,
				"error", exitErr.Error(),
				"ffmpeg_tail", strings.Join(stderrTail, "\n"),
			)...)
		}
	}

	cmd, err := app.FFmpeg.RunHLS(runCtx, hlsRunParams, onExit)
	if err != nil {
		releaseTranscode()
		cleanupHLSSession(session)
		return nil, fmt.Errorf("failed to start ffmpeg: %w", err)
	}

	// Stream copy starts on the keyframe FFmpeg's input seek lands on, possibly
	// a GOP before the requested start; measured alongside the session.
	measureStart := copyVideo && startSec > 0
	if measureStart {
		session.setActualStartSec(hlsUnknownActualStart)
		session.actualStartReady = make(chan struct{})
		app.Wait.Go(func() {
			app.measureHLSActualStart(runCtx, session, params.Source.FilePath, videoStreamIndex)
		})
	}

	app.Logger.Info("hls ffmpeg spawned",
		"session_dir", filepath.Base(tempDir),
		"media", params.Source.Ref.String(),
		"copy_video", copyVideo,
		"transcode_pool", pool.String(),
		"spawn_ms", time.Since(startedAt).Milliseconds(),
	)

	session.Cmd = cmd
	return session, nil
}

type personalHLSSessionTarget struct {
	key               string
	source            playbackSource
	effectiveStartSec int
}

func (app *Application) lookupPersonalHLSSession(ctx context.Context, params hlsRequestParams, ownerUserID int64) (*HLSSession, personalHLSSessionTarget, error) {
	requestedKey := HLSSessionKey(params, ownerUserID)
	target := personalHLSSessionTarget{key: requestedKey}

	// Warm path before touching the database: the stored key uses the
	// normalized start, which equals the raw start unless clamped to the
	// duration tail (every keepalive and live-playlist re-fetch). A clamped
	// start misses and takes the load path.
	cached, err := app.cachedPersonalHLSSession(requestedKey, params.Media, ownerUserID)
	if err != nil || cached != nil {
		return cached, target, err
	}

	source, effectiveStartSec, err := app.loadHLSSourceForSession(ctx, params.Media, params.StartSec)
	if err != nil {
		return nil, target, err
	}
	normalized := params
	normalized.StartSec = effectiveStartSec
	target.key = HLSSessionKey(normalized, ownerUserID)
	target.source = source
	target.effectiveStartSec = effectiveStartSec

	if target.key != requestedKey {
		cached, err = app.cachedPersonalHLSSession(target.key, params.Media, ownerUserID)
		if err != nil || cached != nil {
			return cached, target, err
		}
	}

	return nil, target, nil
}

// Serves the client keepalive and never creates: a manifest request would
// recreate an evicted session at the window start, possibly far behind the
// playhead, whereas a miss tells the client to rebase.
func (app *Application) RefreshHLSSession(ctx context.Context, params hlsRequestParams, ownerUserID int64) (*HLSSession, string, error) {
	cached, target, err := app.lookupPersonalHLSSession(ctx, params, ownerUserID)
	if err != nil {
		return nil, target.key, err
	}
	if cached == nil {
		return nil, target.key, errHLSSessionNotFound
	}
	return cached, target.key, nil
}

func (app *Application) GetOrCreateHLSSession(ctx context.Context, params hlsRequestParams, ownerUserID int64) (*HLSSession, string, error) {
	cached, target, err := app.lookupPersonalHLSSession(ctx, params, ownerUserID)
	if err != nil || cached != nil {
		return cached, target.key, err
	}
	key := target.key
	source := target.source
	effectiveStartSec := target.effectiveStartSec

	session, err := app.doHLSSessionFlight(ctx, key, func() (*HLSSession, error) {
		existing, cacheErr := app.cachedPersonalHLSSession(key, params.Media, ownerUserID)
		if cacheErr != nil || existing != nil {
			return existing, cacheErr
		}

		reservation, reserveErr := app.reservePersonalHLSSession(
			params.Media,
			ownerUserID,
			params.PlaybackSession,
		)
		if reserveErr != nil {
			return nil, reserveErr
		}
		defer reservation.release()

		plan, planErr := app.planHLSSession(
			ctx,
			&source,
			params.Profile,
			params.AudioTrack,
			params.AudioProfile,
			params.VideoCodecs,
			nil,
			params.PlaybackSession,
			effectiveStartSec,
			false,
		)
		if planErr != nil {
			return nil, planErr
		}

		// Only now that the replacement has a plan does it end the windows it
		// supersedes: their FFmpeg is stopped before the new one starts,
		// handing back the permit and the CPU it needs. A request canceled
		// meanwhile could not start a replacement, so it leaves them playing.
		ctxErr := ctx.Err()
		if ctxErr != nil {
			return nil, ctxErr
		}
		app.retireSupersededPersonalHLSSessions(params.Media, ownerUserID, params.PlaybackSession, key)

		session, createErr := app.runHLSSessionPlan(ctx, plan, 0)
		if createErr != nil {
			// On a full transcode pool an abandoned client may hold a permit:
			// reclaim the owner's LRU idle session in that pool, then rerun the
			// same plan with a wait budget (parking covers permits held by
			// genuinely playing streams). Rerunning the plan avoids repaying
			// the remux preflight. Past the budget: 503 + Retry-After.
			capErr, atCapacity := errors.AsType[*hlsTranscodeCapacityError](createErr)
			if atCapacity {
				if !app.reclaimIdlePersonalHLSSessionForOwner(ownerUserID, capErr.Pool) {
					app.Logger.Info("hls limiter reclaim found no idle session",
						"media", params.Media.String(),
						"owner_user_id", ownerUserID,
						"pool", capErr.Pool.String(),
					)
				}
				session, createErr = app.runHLSSessionPlan(ctx, plan, hlsTranscodeAcquireWait)
			}
		}
		if createErr != nil {
			return nil, createErr
		}
		session.OwnerUserID = ownerUserID

		commitErr := reservation.commit(params.Media, key, session)
		if commitErr != nil {
			return nil, commitErr
		}
		return session, nil
	})
	return session, key, err
}

const hlsSessionFlightAttempts = 3

// The flight runs on the starting request's context, so when that client goes
// away every joined request gets context.Canceled. A joined request whose own
// context is live reruns the creation under it instead of answering nothing.
func (app *Application) doHLSSessionFlight(ctx context.Context, key string, create func() (*HLSSession, error)) (*HLSSession, error) {
	run := func() (any, error) { return create() }
	var value any
	var err error
	for attempt := 0; attempt < hlsSessionFlightAttempts; attempt++ {
		var shared bool
		value, err, shared = app.HLSSessionGroup.Do(key, run)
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

func (app *Application) GetOrCreateRoomHLSSession(
	ctx context.Context,
	roomID int64,
	movieID int64,
	profile string,
	audioTrack int,
	preloaded *database.Movie,
	preloadedAudio []database.AudioStream,
) (*HLSSession, error) {
	key := RoomHLSSessionKey(roomID)

	session, ok, err := app.liveRoomHLSSession(roomID, key)
	if err != nil {
		return nil, err
	}
	if ok {
		return session, nil
	}

	session, err = app.doHLSSessionFlight(ctx, key, func() (*HLSSession, error) {
		existing, found, getErr := app.liveRoomHLSSession(roomID, key)
		if getErr != nil {
			return nil, getErr
		}
		if found {
			return existing, nil
		}

		if app.isRoomHLSSessionDeleted(roomID) {
			return nil, fmt.Errorf("watch room %d: %w", roomID, errWatchRoomDeleted)
		}

		var source playbackSource
		if preloaded != nil {
			source = playbackSourceFromMovie(*preloaded)
			validateErr := validateHLSSourceDuration(source)
			if validateErr != nil {
				return nil, validateErr
			}
		} else {
			var loadErr error
			source, _, loadErr = app.loadHLSSourceForSession(ctx, movieRef(movieID), 0)
			if loadErr != nil {
				return nil, loadErr
			}
		}

		audioTrackCopy := audioTrack
		// Watch rooms always use legacy audio mode: room audio output is a
		// room-level persisted setting concern, not a query-parameter one.
		session, createErr := app.createHLSSession(ctx, &source, profile, &audioTrackCopy, nil, helpers.HLSVideoCodecs{}, preloadedAudio, "", 0, true, 0)
		if createErr != nil {
			return nil, createErr
		}

		storeErr := app.storeRoomHLSSessionIfActive(roomID, key, session)
		if storeErr != nil {
			return nil, storeErr
		}
		return session, nil
	})
	return session, err
}

// Teardown runs after RoomHLSMu is released: cleanupHLSSession waits seconds
// for FFmpeg and would stall every room request.
func (app *Application) CleanupRoomHLSSession(roomID int64) {
	key := RoomHLSSessionKey(roomID)

	app.RoomHLSMu.Lock()
	app.markRoomHLSSessionDeleted(roomID)
	session := app.deleteHLSSession(key)
	app.RoomHLSMu.Unlock()

	cleanupHLSSession(session)
}

func validateHLSSourceDuration(source playbackSource) error {
	if !source.Duration.Valid || source.Duration.Float64 <= 0 {
		return &hlsMediaMetadataError{Media: source.Ref, Reason: "no valid duration is stored"}
	}
	return nil
}

func (app *Application) loadHLSSourceForSession(
	ctx context.Context,
	media mediaRef,
	startSec int,
) (playbackSource, int, error) {
	source, err := app.loadPlaybackSource(ctx, media)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return playbackSource{}, 0, &hlsMediaNotFoundError{Media: media}
		}
		return playbackSource{}, 0, fmt.Errorf("load %s for HLS: %w", media, err)
	}
	err = validateHLSSourceDuration(source)
	if err != nil {
		return playbackSource{}, 0, err
	}
	if startSec < 0 {
		return playbackSource{}, 0, fmt.Errorf("start %d is outside media duration %.3f", startSec, source.Duration.Float64)
	}

	effectiveStartSec := normalizedHLSStartSec(startSec, source.Duration.Float64)
	if effectiveStartSec != startSec {
		app.Logger.Warn("hls start clamped to duration tail",
			"media", media.String(),
			"requested_start", startSec,
			"clamped_start", effectiveStartSec,
			"duration", source.Duration.Float64,
		)
	}
	return source, effectiveStartSec, nil
}

// Planning is separate from running so a capacity retry reuses the decision
// instead of reloading streams and repaying the remux preflight.
type hlsSessionPlan struct {
	params          hlsSessionStartParams
	fallbackProfile string
	fingerprint     string
	// needsRemuxPreflight is true until a preflight has run for this plan. A
	// fallback the preflight decides is written into params, so rerunning the
	// plan starts the fallback straight away.
	needsRemuxPreflight bool
}

// FFmpeg runs on context.Background() so it outlives the request; the session
// cache owns its lifecycle.
func (app *Application) createHLSSession(
	ctx context.Context,
	source *playbackSource,
	profile string,
	audioTrack *int,
	audioProfile *helpers.HLSAudioProfileRequest,
	videoCodecs helpers.HLSVideoCodecs,
	preloadedAudio []database.AudioStream,
	playbackSession string,
	startSec int,
	isRoom bool,
	acquireWait time.Duration,
) (*HLSSession, error) {
	plan, err := app.planHLSSession(ctx, source, profile, audioTrack, audioProfile, videoCodecs, preloadedAudio, playbackSession, startSec, isRoom)
	if err != nil {
		return nil, err
	}
	return app.runHLSSessionPlan(ctx, plan, acquireWait)
}

// Mirrors HEADROOM_FACTOR in the web playback recommendation so server fallback
// and client pick agree.
const hlsBandwidthHeadroomFactor = 0.8

// The transcode a refused remux falls back to, lowered to what the device can
// encode in real time and the upload can carry: a 4K source on a 5 Mbps link
// must not get 16 Mbps. TV clients ask for remux without knowing either.
func (app *Application) constrainedHLSFallbackProfile(media mediaRef, primaryVideo *database.VideoStream, source playbackSource, maxHeight int, serverUpload sql.NullFloat64) string {
	bestFit := helpers.BestFitHLSFallbackProfile(primaryVideo.Height, sourceVideoBitRate(source, primaryVideo))

	uploadCapMbps := 0.0
	if serverUpload.Valid {
		uploadCapMbps = serverUpload.Float64 * hlsBandwidthHeadroomFactor
	}

	constrained := helpers.ConstrainHLSProfile(bestFit, maxHeight, uploadCapMbps)
	if constrained != bestFit {
		app.Logger.Info("hls fallback profile constrained",
			"media", media.String(),
			"best_fit_profile", bestFit,
			"fallback_profile", constrained,
			"max_transcode_height", maxHeight,
			"server_upload_cap_mbps", uploadCapMbps,
		)
	}

	return constrained
}

func (app *Application) planHLSSession(
	ctx context.Context,
	source *playbackSource,
	profile string,
	audioTrack *int,
	audioProfile *helpers.HLSAudioProfileRequest,
	videoCodecs helpers.HLSVideoCodecs,
	preloadedAudio []database.AudioStream,
	playbackSession string,
	startSec int,
	isRoom bool,
) (*hlsSessionPlan, error) {
	media := source.Ref

	videoStreams, err := loadPlaybackVideoStreams(ctx, app.Queries, *source)
	if err != nil {
		return nil, fmt.Errorf("failed to load video streams: %w", err)
	}
	primaryVideo := primaryVideoStream(videoStreams)
	if primaryVideo == nil {
		return nil, &hlsMediaMetadataError{Media: media, Reason: "no playable video track is stored"}
	}

	// nil means "not preloaded", not "no audio": sqlc returns a nil slice for
	// zero rows, so a silent movie's preloaded slice degrades to a re-fetch.
	audioStreams := preloadedAudio
	if audioStreams == nil {
		audioStreams, err = loadPlaybackAudioStreams(ctx, app.Queries, *source)
		if err != nil {
			return nil, fmt.Errorf("failed to load audio streams: %w", err)
		}
	}
	// A room always passes its stored audio_track, and 0 is the only value
	// room creation accepts for a movie without audio, so for a room it names
	// no track and the session is video-only like a personal one.
	if isRoom && len(audioStreams) == 0 {
		audioTrack = nil
	}
	var selectedAudio *database.AudioStream
	if len(audioStreams) == 0 {
		if audioProfile != nil {
			return nil, &hlsInvalidAudioSelectionError{
				Media:         media,
				PublicMessage: "audio profiles are not valid for video-only media",
			}
		}
		if audioTrack != nil {
			return nil, &hlsInvalidAudioSelectionError{
				Media:         media,
				PublicMessage: "audio_track is not valid for video-only media",
			}
		}
	} else {
		if audioTrack == nil {
			return nil, &hlsInvalidAudioSelectionError{
				Media:         media,
				PublicMessage: "audio_track is required for media with audio",
			}
		}
		if *audioTrack < 0 || *audioTrack >= len(audioStreams) {
			return nil, &hlsInvalidAudioSelectionError{
				Media:         media,
				PublicMessage: "audio_track is out of range",
			}
		}
		// audioTrack is an ordinal into the stream_index-ordered audio rows,
		// the same ordering the client's audio picker renders, not an ffprobe
		// index.
		selectedAudio = &audioStreams[*audioTrack]
	}

	// Explicit audio requests are resolved and gated on encoder availability
	// here, before startHLSSession creates a temp dir or takes a permit.
	var resolvedAudio *helpers.HLSResolvedAudioProfile
	if audioProfile != nil && selectedAudio != nil {
		if selectedAudio.Channels <= 0 {
			return nil, &hlsAudioMetadataError{Media: media, AudioTrack: *audioTrack}
		}

		resolved := helpers.ResolveHLSAudioProfile(
			*audioProfile,
			int(selectedAudio.Channels),
			selectedAudio.ChannelLayout.String,
		)
		resolvedAudio = &resolved

		// AAC is required for legacy playback, but a swapped external FFmpeg
		// build may lack the Dolby encoders without preventing startup.
		// Unprobed capabilities (only possible in tests) are trusted, matching
		// ResolveHLSDevice.
		caps := app.FFmpeg.Capabilities()
		encoderSupported := !caps.Probed || caps.SupportsEncoder(resolved.Encoder)
		if !encoderSupported {
			return nil, &hlsAudioEncoderUnavailableError{Encoder: resolved.Encoder}
		}
	}

	settings := app.CurrentSettings()
	device := ffmpeg.ResolveHLSDevice(settings.HardwareAccelerationDevice.String, app.FFmpeg.Capabilities())
	maxTranscodeHeight := helpers.HLSMaxTranscodeHeight(device.Effective)
	requestedProfile := profile
	effectiveProfile := profile
	fallbackProfile := ""
	fingerprint := remuxSafetyFingerprint(*source, primaryVideo, app.FFmpeg.Capabilities().Version)
	needsRemuxPreflight := false

	if requestedProfile == helpers.HLS_PROFILE_REMUX {
		fallbackProfile = app.constrainedHLSFallbackProfile(media, primaryVideo, *source, maxTranscodeHeight, settings.ServerUploadMbps)

		remuxable, fallbackReason := isRemuxCandidate(primaryVideo, videoCodecs)
		if !remuxable {
			// No verdict is persisted here: the static gate is deterministic
			// from stored stream rows and must stay ahead of the verdict
			// lookup below, which never sees statically-unsafe streams.
			effectiveProfile = fallbackProfile
			app.Logger.Warn("remux safety fallback engaged",
				"media", media.String(),
				"requested_profile", requestedProfile,
				"effective_profile", effectiveProfile,
				"validation_result", "unsafe",
				"fallback_reason", fallbackReason,
			)
		} else {
			verdict, ok := app.getRemuxSafetyVerdict(ctx, *source, primaryVideo.StreamIndex, fingerprint)
			if ok {
				if verdict.Safe {
					app.Logger.Info("remux safety verdict hit",
						"media", media.String(),
						"requested_profile", requestedProfile,
						"effective_profile", requestedProfile,
						"validation_result", "safe",
					)
				} else {
					effectiveProfile = fallbackProfile
					fallbackReason := verdict.Reason
					if fallbackReason == "" {
						fallbackReason = "cached unsafe remux"
					}
					app.Logger.Warn("remux safety fallback engaged",
						"media", media.String(),
						"requested_profile", requestedProfile,
						"effective_profile", effectiveProfile,
						"validation_result", "unsafe",
						"fallback_reason", fallbackReason,
					)
				}
			} else {
				needsRemuxPreflight = true
			}
		}
	} else {
		// An explicit transcode request is the viewer's choice of bitrate, so
		// only the device's height cap applies to it; the bandwidth cap is for
		// the fallback the server picks on the viewer's behalf.
		effectiveProfile = helpers.ConstrainHLSProfile(profile, maxTranscodeHeight, 0)
		if effectiveProfile != requestedProfile {
			app.Logger.Warn("hls transcode profile capped by the effective device",
				"media", media.String(),
				"requested_profile", requestedProfile,
				"effective_profile", effectiveProfile,
				"max_transcode_height", maxTranscodeHeight,
			)
		}
	}

	return &hlsSessionPlan{
		params: hlsSessionStartParams{
			Source:                *source,
			PrimaryVideo:          primaryVideo,
			SelectedAudio:         selectedAudio,
			RequestedProfile:      requestedProfile,
			EffectiveProfile:      effectiveProfile,
			AudioTrack:            audioTrack,
			RequestedAudioProfile: audioProfile,
			ResolvedAudioProfile:  resolvedAudio,
			PlaybackSession:       playbackSession,
			StartSec:              startSec,
			IsRoom:                isRoom,
			Device:                device,
		},
		fallbackProfile:     fallbackProfile,
		fingerprint:         fingerprint,
		needsRemuxPreflight: needsRemuxPreflight,
	}, nil
}

// A preflight that rules remux out rewrites the plan to its fallback first, so
// a capacity refusal leaves a plan the caller can rerun without another
// preflight.
func (app *Application) runHLSSessionPlan(ctx context.Context, plan *hlsSessionPlan, acquireWait time.Duration) (*HLSSession, error) {
	plan.params.AcquireWait = acquireWait
	media := plan.params.Source.Ref
	requestedProfile := plan.params.RequestedProfile
	streamIndex := plan.params.PrimaryVideo.StreamIndex

	session, err := app.startHLSSession(ctx, &plan.params)
	if err != nil {
		return nil, err
	}

	if !plan.needsRemuxPreflight {
		return session, nil
	}

	startFallback := func() (*HLSSession, error) {
		cleanupHLSSession(session)
		plan.params.EffectiveProfile = plan.fallbackProfile
		plan.needsRemuxPreflight = false
		return app.startHLSSession(ctx, &plan.params)
	}

	checked, waitErr := waitForRemuxPreflight(
		session,
		helpers.HLS_REMUX_PREVALIDATE_SEGMENTS,
		hlsRemuxPrevalidateTimeout,
	)
	if waitErr != nil {
		// Preflight wait failures can be transient (timeout, early exit,
		// partial output), so fall back without persisting an unsafe remux
		// verdict.
		app.Logger.Warn("remux safety fallback engaged",
			"media", media.String(),
			"requested_profile", requestedProfile,
			"effective_profile", plan.fallbackProfile,
			"validation_result", "preflight_failed",
			"fallback_reason", waitErr.Error(),
		)
		return startFallback()
	}

	validationSummary, err := ffmpeg.ValidateRemuxSafety(session.TempDir, checked)
	if err != nil {
		fallbackReason := err.Error()
		app.setRemuxSafetyVerdict(plan.params.Source, streamIndex, plan.fingerprint, false, fallbackReason)
		app.Logger.Warn("remux safety fallback engaged",
			"media", media.String(),
			"requested_profile", requestedProfile,
			"effective_profile", plan.fallbackProfile,
			"validation_result", "unsafe",
			"checked_segments", validationSummary.CheckedSegments,
			"checked_sync_samples", validationSummary.CheckedSyncSamples,
			"fallback_reason", fallbackReason,
		)
		return startFallback()
	}

	// A short sample (a clean exit before the full preflight count) clears
	// this session but is not persisted: the next play from the head of the
	// file should still earn the file-wide verdict from the full count.
	fullSample := checked == helpers.HLS_REMUX_PREVALIDATE_SEGMENTS
	validationResult := "safe_partial"
	if fullSample {
		app.setRemuxSafetyVerdict(plan.params.Source, streamIndex, plan.fingerprint, true, "validated safe remux")
		validationResult = "safe"
	}
	app.Logger.Info("remux safety validated",
		"media", media.String(),
		"requested_profile", requestedProfile,
		"effective_profile", requestedProfile,
		"validation_result", validationResult,
		"checked_segments", validationSummary.CheckedSegments,
		"checked_sync_samples", validationSummary.CheckedSyncSamples,
	)

	return session, nil
}
