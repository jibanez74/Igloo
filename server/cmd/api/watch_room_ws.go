package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"

	"github.com/gorilla/websocket"
)

const watchRoomPositionDriftFloor = 0.0

const (
	watchRoomWriteTimeout = 5 * time.Second
	// Deep enough for broadcast bursts without evicting a healthy but momentarily
	// slow writer; a stalled consumer still overflows it.
	watchRoomSendBufferSize = 256
)

var (
	watchRoomReadTimeout = 60 * time.Second
	// Must be shorter than watchRoomReadTimeout so pongs survive throttled
	// client timers.
	watchRoomPingInterval = 40 * time.Second
)

type watchRoomPlaybackState struct {
	Paused      bool      `json:"paused"`
	PositionSec float64   `json:"position_sec"`
	UpdatedAt   time.Time `json:"updated_at"`
	// When the last command was applied; nil until the session's first one. A
	// client that reconnects sees by it whether the room changed meanwhile.
	ChangedAt *time.Time `json:"changed_at,omitempty"`
	// The film's length, 0 if unknown: a playing room's clock stops there.
	maxPositionSec float64
}

type watchRoomClientEvent struct {
	Type        string   `json:"type"`
	PositionSec *float64 `json:"position_sec,omitempty"`
	CommandID   *int64   `json:"command_id,omitempty"`
}

type watchRoomServerEvent struct {
	Type             string                  `json:"type"`
	RoomID           int64                   `json:"room_id"`
	Playback         *watchRoomPlaybackState `json:"playback,omitempty"`
	Member           *userSummary            `json:"member,omitempty"`
	Members          []userSummary           `json:"members,omitempty"`
	ConnectedUserIDs []int64                 `json:"connected_user_ids,omitempty"`
	Command          string                  `json:"command,omitempty"`
	CommandID        *int64                  `json:"command_id,omitempty"`
}

// Lets revoking the credential (logout, device revocation, password change) close
// the socket, which outlives its request and is never re-checked otherwise.
type watchRoomClientAuth struct {
	deviceID       int64
	sessionToken   string
	sessionVersion int64
}

type watchRoomClient struct {
	conn      *websocket.Conn
	roomID    int64
	user      userSummary
	auth      watchRoomClientAuth
	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func newWatchRoomClient(conn *websocket.Conn, roomID int64, user userSummary) *watchRoomClient {
	return &watchRoomClient{
		conn:   conn,
		roomID: roomID,
		user:   user,
		send:   make(chan []byte, watchRoomSendBufferSize),
		done:   make(chan struct{}),
	}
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
	// Set by Shutdown; a socket finishing its upgrade after it is refused so the
	// shutdown wait cannot hang.
	closed bool
}

func NewWatchRoomHub() *WatchRoomHub {
	return &WatchRoomHub{sessions: make(map[int64]*watchRoomSession)}
}

func (state watchRoomPlaybackState) currentPosition(now time.Time) float64 {
	position := state.PositionSec
	if !state.Paused {
		position += now.Sub(state.UpdatedAt).Seconds()
	}
	if state.maxPositionSec > 0 {
		position = min(position, state.maxPositionSec)
	}
	return max(position, watchRoomPositionDriftFloor)
}

func (state watchRoomPlaybackState) snapshot(now time.Time) watchRoomPlaybackState {
	return watchRoomPlaybackState{
		Paused:      state.Paused,
		PositionSec: state.currentPosition(now),
		UpdatedAt:   now.UTC(),
		ChangedAt:   state.ChangedAt,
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
		state:        watchRoomPlaybackState{Paused: true, UpdatedAt: now},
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

	client.enqueueEvent(hub.buildSnapshotLocked(roomID, session, time.Now().UTC()))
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

func (hub *WatchRoomHub) disconnect(client *watchRoomClient) {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	session, ok := hub.sessions[client.roomID]
	if !ok {
		return
	}

	_, registered := session.clients[client]
	if !registered {
		return
	}
	delete(session.clients, client)
	for existing := range session.clients {
		if existing.user.ID == client.user.ID {
			return
		}
	}
	delete(session.connectedIDs, client.user.ID)

	if len(session.clients) == 0 {
		delete(hub.sessions, client.roomID)
		return
	}

	member := client.user
	broadcastLocked(session, nil, watchRoomServerEvent{
		Type:             "member_left",
		RoomID:           client.roomID,
		Member:           &member,
		ConnectedUserIDs: connectedUserIDs(session.connectedIDs),
	})
}

// maxPositionSec 0 means unknown. A sender already closed or out of the room
// changes nothing: its read loop can still deliver a command read after
// revokeMembers closed it, and the check shares revocation's lock. Only the sender
// gets its commandID back.
func (hub *WatchRoomHub) applyPlaybackEvent(sender *watchRoomClient, eventType string, positionSec, maxPositionSec float64, commandID *int64) (*watchRoomServerEvent, bool) {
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
		Paused:         paused,
		PositionSec:    positionSec,
		UpdatedAt:      now,
		ChangedAt:      &now,
		maxPositionSec: maxPositionSec,
	}

	snapshot := session.state.snapshot(now)
	event := &watchRoomServerEvent{
		Type:     "playback_changed",
		RoomID:   roomID,
		Playback: &snapshot,
		Command:  eventType,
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
	clients := hub.snapshotAndClearClients(roomID)
	if len(clients) == 0 {
		return
	}

	data, err := json.Marshal(watchRoomServerEvent{Type: "room_deleted", RoomID: roomID})

	for _, client := range clients {
		if err == nil {
			client.enqueue(data)
		}
		client.close()
	}
}

func (hub *WatchRoomHub) Shutdown() {
	hub.mu.Lock()
	hub.closed = true
	clients := make([]*watchRoomClient, 0)
	for _, session := range hub.sessions {
		for client := range session.clients {
			clients = append(clients, client)
		}
	}
	hub.sessions = make(map[int64]*watchRoomSession)
	hub.mu.Unlock()

	for _, client := range clients {
		client.close()
	}
}

func (client *watchRoomClient) close() {
	client.closeOnce.Do(func() {
		close(client.done)
	})
}

func (client *watchRoomClient) closed() bool {
	select {
	case <-client.done:
		return true
	default:
		return false
	}
}

// A full outbox means a stalled peer: evict it rather than delay the room.
func (client *watchRoomClient) enqueue(payload []byte) {
	select {
	case client.send <- payload:
	default:
		client.close()
	}
}

func (client *watchRoomClient) enqueueEvent(payload watchRoomServerEvent) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	client.enqueue(data)
}

func (client *watchRoomClient) write(messageType int, payload []byte) bool {
	_ = client.conn.SetWriteDeadline(time.Now().Add(watchRoomWriteTimeout))
	return client.conn.WriteMessage(messageType, payload) == nil
}

// Sole writer. On shutdown flushes queued payloads (e.g. room_deleted) before
// closing, which unblocks the read loop.
func (client *watchRoomClient) writePump() {
	ticker := time.NewTicker(watchRoomPingInterval)
	defer func() {
		ticker.Stop()
		client.close()
		_ = client.conn.Close()
	}()

	for {
		select {
		case payload := <-client.send:
			if !client.write(websocket.TextMessage, payload) {
				return
			}
		case <-ticker.C:
			if !client.write(websocket.PingMessage, nil) {
				return
			}
		case <-client.done:
			for {
				select {
				case payload := <-client.send:
					if !client.write(websocket.TextMessage, payload) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

func (hub *WatchRoomHub) buildSnapshotLocked(roomID int64, session *watchRoomSession, now time.Time) watchRoomServerEvent {
	playback := session.state.snapshot(now)
	return watchRoomServerEvent{
		Type:             "room_snapshot",
		RoomID:           roomID,
		Playback:         &playback,
		ConnectedUserIDs: connectedUserIDs(session.connectedIDs),
	}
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

// A browser leaves its scheme's default port out of Origin, while a proxy may
// spell it out in the host it sends.
func sameWatchRoomOrigin(originURL *url.URL, expectedScheme string, expectedHost string) bool {
	defaultPort := ""
	switch expectedScheme {
	case "http":
		defaultPort = "80"
	case "https":
		defaultPort = "443"
	}
	return strings.EqualFold(originURL.Scheme, expectedScheme) &&
		strings.EqualFold(trimPort(originURL.Host, defaultPort), trimPort(expectedHost, defaultPort))
}

// A host that is not a valid host:port, such as "h:8443:443", stays as it is.
func trimPort(host string, port string) string {
	_, _, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	return strings.TrimSuffix(host, ":"+port)
}

func isLocalWatchRoomDevHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

func isAllowedWatchRoomDevOrigin(originURL *url.URL) bool {
	viteURL := viteDevServerURL()
	if viteURL == "" {
		return false
	}

	viteOrigin, err := url.Parse(viteURL)
	if err != nil {
		return false
	}

	if viteOrigin.Scheme == "" || viteOrigin.Host == "" {
		return false
	}
	return sameWatchRoomOrigin(originURL, viteOrigin.Scheme, viteOrigin.Host)
}

func isAllowedWatchRoomLocalDevOrigin(originURL *url.URL, requestHost string) bool {
	if viteDevServerURL() == "" {
		return false
	}

	if originURL.Scheme != "http" {
		return false
	}

	if originURL.Port() != "3000" {
		return false
	}

	requestHostName := requestHost
	parsedHost, _, err := net.SplitHostPort(requestHost)
	switch {
	case err == nil:
		requestHostName = parsedHost
	case requestHost == "[::1]":
		requestHostName = "::1"
	}
	return isLocalWatchRoomDevHost(originURL.Hostname()) &&
		isLocalWatchRoomDevHost(requestHostName) &&
		strings.EqualFold(originURL.Hostname(), requestHostName)
}

func isAllowedWatchRoomOrigin(r *http.Request, trustedProxies []netip.Prefix) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}

	originURL, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Behind a TLS-terminating proxy the page is https while this hop is http, so
	// match the page's own host, not r.TLS; a cross-site page cannot put this host in
	// its Origin.
	isWebOrigin := originURL.Scheme == "http" || originURL.Scheme == "https"
	matchesHost := isWebOrigin && strings.EqualFold(originURL.Host, r.Host)
	if matchesHost {
		return true
	}

	pageHost := r.Host
	// A trusted proxy that rewrites Host sends the page's in X-Forwarded-Host, and
	// later proxies may append theirs. A page cannot: browsers add no headers of
	// its choosing to a WebSocket handshake. The port the proxy put in Host may then
	// be its own, so Host counts only as written, above.
	forwardedHost, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
	forwardedHost = strings.TrimSpace(forwardedHost)
	if forwardedHost != "" && fromTrustedProxy(r, trustedProxies) {
		pageHost = forwardedHost
	}
	return sameWatchRoomOrigin(originURL, "https", pageHost) ||
		sameWatchRoomOrigin(originURL, "http", pageHost) ||
		isAllowedWatchRoomDevOrigin(originURL) ||
		isAllowedWatchRoomLocalDevOrigin(originURL, r.Host)
}

// The largest valid client event is a few dozen bytes.
const watchRoomReadLimit = 4 << 10

// Only room members may upgrade; ErrNoRows means no room or no access, as on the
// HTTP media paths.
func (app *Application) WatchRoomWebSocket(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	roomID, ok := parseIDParam(w, r, "id", "invalid room id")
	if !ok {
		return
	}

	row, err := app.Queries.GetWatchRoomForMemberWithSummary(r.Context(), database.GetWatchRoomForMemberWithSummaryParams{
		ID:     roomID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(accessDeniedMessage), http.StatusForbidden)
			return
		}
		app.serverError(w, err, "failed to authorize watch room websocket", internalServerErrorMessage,
			"room_id", roomID, "user_id", userID)
		return
	}

	member := userSummary{
		ID:     userID,
		Name:   row.MemberName,
		Avatar: helpers.StringPtrFromNull(row.MemberAvatar),
	}
	maxPositionSec := 0.0
	if row.MovieDuration.Valid && row.MovieDuration.Float64 > 0 {
		maxPositionSec = row.MovieDuration.Float64
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		return isAllowedWatchRoomOrigin(r, app.Config.TrustedProxies)
	}}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		app.Logger.Error("failed to upgrade watch room websocket", "error", err, "room_id", row.ID, "user_id", userID)
		return
	}
	conn.SetReadLimit(watchRoomReadLimit)

	// A hijacked connection is not part of the HTTP server's shutdown, which
	// may already be waiting on app.Wait, so the socket is counted only before
	// shutdown begins; after that it closes, as the hub would close it.
	admitted := app.HLS.addWorkUnlessShuttingDown()
	if !admitted {
		_ = conn.Close()
		return
	}
	defer app.Wait.Done()

	client := newWatchRoomClient(conn, row.ID, member)
	client.auth = app.watchRoomClientAuth(r)
	go client.writePump()

	defer func() {
		app.WatchRoomHub.disconnect(client)
		client.close()
	}()

	if !app.WatchRoomHub.connect(row.ID, client) {
		return
	}

	// The room, membership or credential may have gone since the check above; the
	// sweep that ended them ran before this socket was in the hub.
	if !app.watchRoomSocketStillAllowed(r, client) {
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(watchRoomReadTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(watchRoomReadTimeout))
	})

	for {
		_, rawMessage, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(watchRoomReadTimeout))

		var event watchRoomClientEvent
		err = json.Unmarshal(rawMessage, &event)
		if err != nil {
			continue
		}

		switch event.Type {
		case "join":
			app.WatchRoomHub.sendSnapshot(client)
		case "ping":
			client.enqueueEvent(watchRoomServerEvent{Type: "pong", RoomID: row.ID})
		case "play", "pause", "seek":
			positionSec := -1.0
			if event.PositionSec != nil {
				positionSec = *event.PositionSec
			}
			app.WatchRoomHub.applyPlaybackEvent(client, event.Type, positionSec, maxPositionSec, event.CommandID)
		}
	}
}

func (app *Application) watchRoomClientAuth(r *http.Request) watchRoomClientAuth {
	device := deviceAuthFrom(r.Context())
	if device != nil {
		return watchRoomClientAuth{deviceID: device.DeviceID}
	}
	return watchRoomClientAuth{
		sessionToken:   app.SessionManager.Token(r.Context()),
		sessionVersion: app.SessionManager.GetInt64(r.Context(), cookieSessionVersion),
	}
}

// A gone room gets room_deleted, a removed member room_access_revoked, a revoked
// credential nothing; each closes the socket and reports false.
func (app *Application) watchRoomSocketStillAllowed(r *http.Request, client *watchRoomClient) bool {
	ctx := r.Context()

	isMember, err := app.Queries.IsWatchRoomMember(ctx, database.IsWatchRoomMemberParams{
		RoomID: client.roomID,
		UserID: client.user.ID,
	})
	roomGone := errors.Is(err, sql.ErrNoRows)
	if err != nil && !roomGone {
		app.Logger.Error("failed to re-check watch room membership", "error", err,
			"room_id", client.roomID, "user_id", client.user.ID)
		client.close()
		return false
	}
	if !isMember {
		eventType := "room_access_revoked"
		if roomGone {
			eventType = "room_deleted"
		}
		client.enqueueEvent(watchRoomServerEvent{Type: eventType, RoomID: client.roomID})
		client.close()
		return false
	}

	if !app.watchRoomCredentialCurrent(r, client.user.ID, client.auth) {
		client.close()
		return false
	}
	return true
}

// A logout destroys the cookie session without changing the version, so check both.
func (app *Application) watchRoomCredentialCurrent(r *http.Request, userID int64, auth watchRoomClientAuth) bool {
	if auth.deviceID != 0 {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		device, err := app.Queries.GetDeviceByTokenHash(r.Context(), hashDeviceToken(token))
		return err == nil && device.ID == auth.deviceID
	}

	if auth.sessionToken == "" {
		return false
	}
	_, found, err := app.SessionManager.Store.Find(auth.sessionToken)
	if err != nil || !found {
		return false
	}

	current, err := app.currentSessionVersion(r.Context(), userID)
	return err == nil && current == auth.sessionVersion
}
