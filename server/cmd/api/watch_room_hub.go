package main

import (
	"encoding/json"
	"slices"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

const (
	watchRoomPositionDriftFloor = 0.0
	// A room left this close to the film's stored length has ended: a file is
	// often a little shorter than that.
	watchRoomFilmEndSec = 1.0
)

type watchRoomPlaybackState struct {
	Paused      bool      `json:"paused"`
	PositionSec float64   `json:"position_sec"`
	UpdatedAt   time.Time `json:"updated_at"`
	// When the last command was applied; nil until the session's first one. A
	// client that reconnects sees by it whether the room changed meanwhile.
	ChangedAt *time.Time `json:"changed_at,omitempty"`
	// A playing room's clock stops there. 0 when it is unknown.
	movieDurationSec float64
}

func (state watchRoomPlaybackState) currentPosition(now time.Time) float64 {
	position := state.PositionSec
	if !state.Paused {
		position += now.Sub(state.UpdatedAt).Seconds()
	}
	if state.movieDurationSec > 0 {
		position = min(position, state.movieDurationSec)
	}
	return max(position, watchRoomPositionDriftFloor)
}

func (state watchRoomPlaybackState) snapshot(now time.Time) watchRoomPlaybackState {
	state.PositionSec = state.currentPosition(now)
	state.UpdatedAt = now.UTC()
	return state
}

type watchRoomSession struct {
	clients      map[*watchRoomClient]bool
	connectedIDs map[int64]bool
	state        watchRoomPlaybackState
}

// Events are queued while holding mu: enqueue never blocks, and queueing under
// the lock keeps each client's events in hub order.
type WatchRoomHub struct {
	mu       sync.Mutex
	sessions map[int64]*watchRoomSession
	// Where the rooms were left: a viewer who comes to an empty one finds it paused
	// there. From the row when a client first asks, then newer than it.
	places map[int64]float64
	// The HLS rooms' windows. Kept while a room is empty: its stream runs on for a
	// viewer who comes back.
	streams    map[int64]watchRoomStream
	lastNumber int64
	// The window that clients which name none play, by room: the room's own from
	// when that started at 0, or one of theirs.
	wholeFilm map[int64]int64
	// What the rooms play, as their rows say, from when a client first asked.
	settings map[int64]watchRoomEventSettings
	// The newest of the room's own windows that was started, by room. The older
	// ones are over for the clients that name them, also while one is kept for
	// those that do not.
	started map[int64]int64
	// The rooms that are over, while their rows are deleted.
	ending map[int64]bool
	// Set by Shutdown; a socket finishing its upgrade after it is refused so the
	// shutdown wait cannot hang.
	closed bool
}

func NewWatchRoomHub() *WatchRoomHub {
	return &WatchRoomHub{
		sessions:  make(map[int64]*watchRoomSession),
		places:    make(map[int64]float64),
		streams:   make(map[int64]watchRoomStream),
		wholeFilm: make(map[int64]int64),
		settings:  make(map[int64]watchRoomEventSettings),
		started:   make(map[int64]int64),
		ending:    make(map[int64]bool),
	}
}

func (hub *WatchRoomHub) getOrCreateSession(roomID int64) *watchRoomSession {
	session, ok := hub.sessions[roomID]
	if ok {
		return session
	}

	now := time.Now().UTC()
	session = &watchRoomSession{
		clients:      make(map[*watchRoomClient]bool),
		connectedIDs: make(map[int64]bool),
		state:        watchRoomPlaybackState{Paused: true, PositionSec: hub.places[roomID], UpdatedAt: now},
	}
	hub.sessions[roomID] = session
	return session
}

// Skips closed clients, whose queue writePump still flushes, so what they were
// last told (room_access_revoked) stays last. Caller holds hub.mu.
func broadcastLocked(session *watchRoomSession, sender *watchRoomClient, payload watchRoomServerEvent) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	for client := range session.clients {
		if client == sender || client.closed() {
			continue
		}
		client.enqueue(data)
	}
}

// Registers, queues the snapshot and announces, in one lock hold, so no playback
// change reaches the client ahead of its snapshot. False once the hub has shut down.
func (hub *WatchRoomHub) connect(roomID int64, client *watchRoomClient) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	if hub.closed {
		return false
	}

	session := hub.getOrCreateSession(roomID)
	_, alreadyConnected := session.connectedIDs[client.user.ID]
	session.clients[client] = true
	session.connectedIDs[client.user.ID] = true

	now := time.Now().UTC()
	if client.movieDurationSec > 0 {
		session.state.movieDurationSec = client.movieDurationSec
	}
	client.enqueueEvent(hub.buildSnapshotLocked(roomID, session, now))
	if !alreadyConnected {
		member := client.user
		broadcastLocked(session, client, watchRoomServerEvent{
			Type:             "member_joined",
			RoomID:           roomID,
			Member:           &member,
			ConnectedUserIDs: connectedUserIDs(session.connectedIDs),
		})
	}
	return true
}

// Whether that left the room empty at another place, which is to be saved.
func (hub *WatchRoomHub) disconnect(client *watchRoomClient) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	session, ok := hub.sessions[client.roomID]
	if !ok {
		return false
	}

	_, registered := session.clients[client]
	if !registered {
		return false
	}
	delete(session.clients, client)
	for existing := range session.clients {
		if existing.user.ID == client.user.ID {
			return false
		}
	}
	delete(session.connectedIDs, client.user.ID)

	if len(session.clients) == 0 {
		delete(hub.sessions, client.roomID)
		return hub.keepPlaceLocked(client.roomID, session.state)
	}

	member := client.user
	broadcastLocked(session, nil, watchRoomServerEvent{
		Type:             "member_left",
		RoomID:           client.roomID,
		Member:           &member,
		ConnectedUserIDs: connectedUserIDs(session.connectedIDs),
	})
	return false
}

// False when nobody moved the room since it was last empty. After the film's end it
// starts over, and so does a stream that lacks the start. Requires hub.mu.
func (hub *WatchRoomHub) keepPlaceLocked(roomID int64, state watchRoomPlaybackState) bool {
	if state.ChangedAt == nil {
		return false
	}
	position := state.currentPosition(time.Now().UTC())
	ended := state.movieDurationSec > 0 && position >= state.movieDurationSec-watchRoomFilmEndSec
	if ended {
		position = 0
		if hub.streams[roomID].StartSec > 0 {
			hub.startStreamLocked(roomID, position)
		}
	}
	hub.places[roomID] = position
	return true
}

func (hub *WatchRoomHub) place(roomID int64) float64 {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.places[roomID]
}

// A sender already closed or out of the room changes nothing: its read loop can
// still deliver a command read after revokeMembers closed it, and the check shares
// revocation's lock. Only the sender gets its commandID back. A place that span,
// what the room's stream can play, does not hold gets a new stream window in the
// same event.
func (hub *WatchRoomHub) applyPlaybackEvent(sender *watchRoomClient, eventType string, positionSec float64, commandID *int64, span watchRoomStreamSpan) (*watchRoomServerEvent, bool) {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	roomID := sender.roomID
	session, ok := hub.sessions[roomID]
	if !ok {
		return nil, false
	}
	if _, registered := session.clients[sender]; !registered || sender.closed() {
		return nil, false
	}
	// Reconnecting tells the client what became of the room, and it sends its
	// command again if the room stayed.
	if hub.ending[roomID] {
		sender.close()
		return nil, false
	}

	now := time.Now().UTC()
	paused := session.state.Paused
	switch eventType {
	case "play":
		paused = false
	case "pause":
		paused = true
	case "seek":
	default:
		return nil, false
	}

	if positionSec < 0 {
		positionSec = session.state.currentPosition(now)
	}
	session.state = watchRoomPlaybackState{
		Paused:           paused,
		PositionSec:      positionSec,
		UpdatedAt:        now,
		ChangedAt:        &now,
		movieDurationSec: session.state.movieDurationSec,
	}

	snapshot := session.state.snapshot(now)
	event := &watchRoomServerEvent{
		Type:     "playback_changed",
		RoomID:   roomID,
		Playback: &snapshot,
		Command:  eventType,
	}
	stream, streams := hub.streams[roomID]
	if streams {
		if span.window != stream.Window {
			span = stream.emptySpan()
		}
		if !span.holds(snapshot.PositionSec) {
			stream = hub.startStreamLocked(roomID, snapshot.PositionSec)
		}
		event.Stream = &stream
	}
	broadcastLocked(session, sender, *event)
	answer := *event
	answer.CommandID = commandID
	sender.enqueueEvent(answer)
	return event, true
}

func (hub *WatchRoomHub) membersChanged(roomID int64, members []userSummary) {
	if hub == nil {
		return
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()

	session, ok := hub.sessions[roomID]
	if !ok {
		return
	}
	broadcastLocked(session, nil, watchRoomServerEvent{
		Type:    "members_changed",
		RoomID:  roomID,
		Members: members,
	})
}

func watchRoomEventSettingsOf(row database.UpdateWatchRoomSettingsParams) watchRoomEventSettings {
	return watchRoomEventSettings{
		PlaybackMode:  row.PlaybackMode,
		AudioTrack:    row.AudioTrack,
		SubtitleTrack: helpers.Int64PtrFromNull(row.SubtitleTrack),
	}
}

// A room that has none yet gets one, so a restart gives it a larger one. The hub
// learns the room's place here too.
func (hub *WatchRoomHub) settingsOf(room database.WatchRoom) watchRoomEventSettings {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	settings, ok := hub.settings[room.ID]
	if !ok {
		settings = watchRoomEventSettingsOf(watchRoomSettingsOf(room))
		settings.Version = hub.nextNumberLocked()
		// Not that of a request read before the room was closed for another file.
		settings.sourceVersion = settings.Version
		hub.settings[room.ID] = settings
	}
	// The row can be older than what the hub knows.
	_, known := hub.places[room.ID]
	if !known {
		hub.places[room.ID] = room.PositionSec
	}
	return settings
}

// The room's clock and play state go on. An outdated stream gives way to a new one
// at the room's position, or to the file. Returns the version, which is above the
// windows of before and below the new one.
func (hub *WatchRoomHub) settingsChanged(row database.UpdateWatchRoomSettingsParams, streamOutdated bool) int64 {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	roomID := row.ID
	settings := watchRoomEventSettingsOf(row)
	settings.Version = hub.nextNumberLocked()
	settings.sourceVersion = hub.settings[roomID].sourceVersion
	if streamOutdated {
		settings.sourceVersion = settings.Version
	}
	hub.settings[roomID] = settings

	playback := hub.playbackLocked(roomID, time.Now().UTC())
	if settings.PlaybackMode == watchRoomPlaybackModeDirect {
		delete(hub.streams, roomID)
	} else if streamOutdated {
		hub.startStreamLocked(roomID, playback.PositionSec)
	}
	if streamOutdated {
		delete(hub.wholeFilm, roomID)
	}

	event := watchRoomServerEvent{
		Type:     "settings_changed",
		RoomID:   roomID,
		Playback: &playback,
		Settings: &settings,
	}
	stream, streams := hub.streams[roomID]
	if streams {
		event.Stream = &stream
	}
	session, connected := hub.sessions[roomID]
	if connected {
		broadcastLocked(session, nil, event)
	}
	return settings.Version
}

// Each socket's read loop then removes it, telling the rest the user left.
func (hub *WatchRoomHub) revokeMembers(roomID int64, userIDs []int64) {
	if hub == nil || len(userIDs) == 0 {
		return
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()

	session, ok := hub.sessions[roomID]
	if !ok {
		return
	}
	data, err := json.Marshal(watchRoomServerEvent{Type: "room_access_revoked", RoomID: roomID})
	if err != nil {
		return
	}
	for client := range session.clients {
		if slices.Contains(userIDs, client.user.ID) {
			client.enqueue(data)
			client.close()
		}
	}
}

// The credential is gone, so the reconnect is refused with a 401 and the client
// signs out.
func (hub *WatchRoomHub) disconnectMatching(match func(*watchRoomClient) bool) {
	if hub == nil {
		return
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()

	for _, session := range hub.sessions {
		for client := range session.clients {
			if match(client) {
				client.close()
			}
		}
	}
}

func (hub *WatchRoomHub) disconnectDevice(deviceID int64) {
	hub.disconnectMatching(func(client *watchRoomClient) bool {
		return client.auth.deviceID == deviceID
	})
}

func (hub *WatchRoomHub) disconnectUserDevices(userID int64) {
	hub.disconnectMatching(func(client *watchRoomClient) bool {
		return client.auth.deviceID != 0 && client.user.ID == userID
	})
}

// Same rule IsAuth applies.
func (hub *WatchRoomHub) disconnectStaleCookieSessions(userID, current int64) {
	hub.disconnectMatching(func(client *watchRoomClient) bool {
		return client.auth.deviceID == 0 && client.user.ID == userID &&
			client.auth.sessionVersion != current
	})
}

func (hub *WatchRoomHub) disconnectSessionToken(token string) {
	if token == "" {
		return
	}
	hub.disconnectMatching(func(client *watchRoomClient) bool {
		return client.auth.deviceID == 0 && client.auth.sessionToken == token
	})
}

func (hub *WatchRoomHub) snapshotAndClearClients(roomID int64) []*watchRoomClient {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	delete(hub.streams, roomID)
	delete(hub.wholeFilm, roomID)
	delete(hub.settings, roomID)
	delete(hub.started, roomID)
	delete(hub.ending, roomID)
	// Not deleted: a request that read the row before would bring the old one back.
	hub.places[roomID] = 0
	session, ok := hub.sessions[roomID]
	if !ok {
		return nil
	}

	clients := make([]*watchRoomClient, 0, len(session.clients))
	for client := range session.clients {
		clients = append(clients, client)
	}
	delete(hub.sessions, roomID)
	return clients
}

func (hub *WatchRoomHub) deleteRoom(roomID int64) {
	hub.closeRoom(roomID, "room_deleted")
	hub.mu.Lock()
	defer hub.mu.Unlock()
	delete(hub.places, roomID)
}

// Forgets the room's place and stream, and disconnects its members with the
// event that says why. A room that still exists starts over for the next one.
func (hub *WatchRoomHub) closeRoom(roomID int64, eventType string) {
	clients := hub.snapshotAndClearClients(roomID)
	if len(clients) == 0 {
		return
	}

	data, err := json.Marshal(watchRoomServerEvent{Type: eventType, RoomID: roomID})

	for _, client := range clients {
		if err == nil {
			client.enqueue(data)
		}
		client.close()
	}
}

// Each socket's read loop then removes it, and the last of a room saves its place.
func (hub *WatchRoomHub) Shutdown() {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	hub.closed = true
	for _, session := range hub.sessions {
		for client := range session.clients {
			client.close()
		}
	}
}

func (hub *WatchRoomHub) buildSnapshotLocked(roomID int64, session *watchRoomSession, now time.Time) watchRoomServerEvent {
	playback := session.state.snapshot(now)
	event := watchRoomServerEvent{
		Type:             "room_snapshot",
		RoomID:           roomID,
		Playback:         &playback,
		ConnectedUserIDs: connectedUserIDs(session.connectedIDs),
	}
	stream, streams := hub.streams[roomID]
	if streams {
		event.Stream = &stream
	}
	settings, known := hub.settings[roomID]
	if known {
		event.Settings = &settings
	}
	return event
}

// Built and queued in one lock hold so no playback change reaches the client ahead
// of the snapshot.
func (hub *WatchRoomHub) sendSnapshot(client *watchRoomClient) {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	session, ok := hub.sessions[client.roomID]
	if !ok {
		return
	}
	client.enqueueEvent(hub.buildSnapshotLocked(client.roomID, session, time.Now().UTC()))
}

func connectedUserIDs(ids map[int64]bool) []int64 {
	userIDs := make([]int64, 0, len(ids))
	for id := range ids {
		userIDs = append(userIDs, id)
	}
	slices.Sort(userIDs)
	return userIDs
}
