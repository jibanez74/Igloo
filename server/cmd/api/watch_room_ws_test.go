package main

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"

	"github.com/gorilla/websocket"
)

type watchRoomWSTestEvent struct {
	Type             string                  `json:"type"`
	RoomID           int64                   `json:"room_id"`
	Playback         *watchRoomPlaybackState `json:"playback"`
	Member           *userSummary            `json:"member"`
	Members          []userSummary           `json:"members"`
	ConnectedUserIDs []int64                 `json:"connected_user_ids"`
	Command          string                  `json:"command"`
	CommandID        *int64                  `json:"command_id"`
}

type countingSessionStore struct {
	store interface {
		Delete(string) error
		Find(string) ([]byte, bool, error)
		Commit(string, []byte, time.Time) error
	}
	mu      sync.Mutex
	commits int
}

func (s *countingSessionStore) Delete(token string) error {
	return s.store.Delete(token)
}

func (s *countingSessionStore) Find(token string) ([]byte, bool, error) {
	return s.store.Find(token)
}

func (s *countingSessionStore) Commit(token string, b []byte, expiry time.Time) error {
	s.mu.Lock()
	s.commits++
	s.mu.Unlock()
	return s.store.Commit(token, b, expiry)
}

func (s *countingSessionStore) DeleteCtx(ctx context.Context, token string) error {
	if store, ok := s.store.(interface {
		DeleteCtx(context.Context, string) error
	}); ok {
		return store.DeleteCtx(ctx, token)
	}
	return s.Delete(token)
}

func (s *countingSessionStore) FindCtx(ctx context.Context, token string) ([]byte, bool, error) {
	if store, ok := s.store.(interface {
		FindCtx(context.Context, string) ([]byte, bool, error)
	}); ok {
		return store.FindCtx(ctx, token)
	}
	return s.Find(token)
}

func (s *countingSessionStore) CommitCtx(ctx context.Context, token string, b []byte, expiry time.Time) error {
	s.mu.Lock()
	s.commits++
	s.mu.Unlock()
	if store, ok := s.store.(interface {
		CommitCtx(context.Context, string, []byte, time.Time) error
	}); ok {
		return store.CommitCtx(ctx, token, b, expiry)
	}
	return s.store.Commit(token, b, expiry)
}

func (s *countingSessionStore) CommitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commits
}

// setupWatchRoomWSTestServer serves the production router over a real
// listener for websocket tests. At cleanup the server closes first, then the
// hub shuts down and its connection goroutines drain from app.Wait.
func setupWatchRoomWSTestServer(t *testing.T, app *Application) *httptest.Server {
	t.Helper()

	app.InitSession()
	app.InitRouter()

	t.Cleanup(func() {
		app.WatchRoomHub.Shutdown()
		app.Wait.Wait()
	})
	server := httptest.NewServer(app.Router)
	t.Cleanup(server.Close)
	return server
}

func dialWatchRoomSocketWithHeader(t *testing.T, serverURL string, roomID int64, header http.Header) (*websocket.Conn, *http.Response) {
	t.Helper()

	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + fmt.Sprintf("/api/watch-rooms/%d/ws", roomID)
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		if resp != nil {
			return nil, resp
		}
		t.Fatalf("dial websocket: %v", err)
	}
	return conn, resp
}

func dialWatchRoomSocketWithCookie(
	t *testing.T,
	serverURL string,
	roomID int64,
	cookie *http.Cookie,
) (*websocket.Conn, *http.Response) {
	t.Helper()

	return dialWatchRoomSocketWithHeader(t, serverURL, roomID, http.Header{"Cookie": {cookie.String()}})
}

func dialWatchRoomSocket(t *testing.T, app *Application, serverURL string, roomID, userID int64) (*websocket.Conn, *http.Response) {
	t.Helper()

	return dialWatchRoomSocketWithCookie(t, serverURL, roomID, newAuthSessionCookie(t, app, userID))
}

func readWatchRoomEvent(t *testing.T, conn *websocket.Conn) watchRoomWSTestEvent {
	t.Helper()

	err := conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	must.NoErr(t, err, "set read deadline")

	var raw json.RawMessage
	err = conn.ReadJSON(&raw)
	must.NoErr(t, err, "read websocket event")
	var value any
	err = json.Unmarshal(raw, &value)
	must.NoErr(t, err)
	document, _ := loadOpenAPIContract(t)
	err = document.Components.Schemas["WatchRoomServerEvent"].Value.VisitJSON(value)
	must.NoErr(t, err, "server event schema")
	var event watchRoomWSTestEvent
	err = json.Unmarshal(raw, &event)
	must.NoErr(t, err)
	return event
}

func readUntilEventType(t *testing.T, conn *websocket.Conn, eventType string) watchRoomWSTestEvent {
	t.Helper()

	for i := 0; i < 5; i++ {
		event := readWatchRoomEvent(t, conn)
		if event.Type == eventType {
			return event
		}
	}

	t.Fatalf("did not receive %q event", eventType)
	return watchRoomWSTestEvent{}
}

const watchRoomPlaybackChangedEvent = "playback_changed"

func readUntilPlaybackPosition(
	t *testing.T,
	conn *websocket.Conn,
	minPosition float64,
	maxPosition float64,
) watchRoomWSTestEvent {
	t.Helper()

	for i := 0; i < 8; i++ {
		event := readWatchRoomEvent(t, conn)
		if event.Type != watchRoomPlaybackChangedEvent || event.Playback == nil {
			continue
		}
		if event.Playback.PositionSec >= minPosition && event.Playback.PositionSec <= maxPosition {
			return event
		}
	}

	t.Fatalf("did not receive %q event with position in range %.3f-%.3f", watchRoomPlaybackChangedEvent, minPosition, maxPosition)
	return watchRoomWSTestEvent{}
}

// expectNoEventWait is how long a socket is watched before concluding that a
// forbidden event is genuinely not coming.
const expectNoEventWait = 250 * time.Millisecond

func expectNoEventType(t *testing.T, conn *websocket.Conn, forbiddenType string) {
	t.Helper()

	err := conn.SetReadDeadline(time.Now().Add(expectNoEventWait))
	must.NoErr(t, err, "set read deadline")

	for {
		var event watchRoomWSTestEvent
		err = conn.ReadJSON(&event)
		if err != nil {
			netErr, ok := err.(net.Error)
			if ok && netErr.Timeout() {
				return
			}
			t.Fatalf("read websocket event: %v", err)
		}
		if event.Type == forbiddenType {
			t.Fatalf("unexpected %q event", forbiddenType)
		}
	}
}

func expectSocketToClose(t *testing.T, conn *websocket.Conn) {
	t.Helper()

	err := conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	must.NoErr(t, err, "set read deadline")

	for {
		_, _, err = conn.ReadMessage()
		if err != nil {
			netErr, ok := err.(net.Error)
			if ok && netErr.Timeout() {
				t.Fatalf("expected websocket connection to close before read deadline, got timeout: %v", err)
			}
			return
		}
	}
}

func expectConnectedUserIDs(t *testing.T, event watchRoomWSTestEvent, want ...int64) {
	t.Helper()

	if len(event.ConnectedUserIDs) != len(want) {
		t.Fatalf("connected_user_ids = %v, want %v", event.ConnectedUserIDs, want)
	}

	got := make(map[int64]int, len(event.ConnectedUserIDs))
	for _, userID := range event.ConnectedUserIDs {
		got[userID]++
	}
	for _, userID := range want {
		if got[userID] == 0 {
			t.Fatalf("connected_user_ids = %v, want %v", event.ConnectedUserIDs, want)
		}
		got[userID]--
	}
}

func TestWatchRoomWebSocket_LoadsSessionReadOnlyWithoutCommit(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)

	cookie := newAuthSessionCookie(t, app, ownerID)
	store := &countingSessionStore{store: app.SessionManager.Store}
	app.SessionManager.Store = store

	conn, resp := dialWatchRoomSocketWithCookie(t, server.URL, room.ID, cookie)
	if conn == nil {
		if resp != nil {
			t.Fatalf("expected websocket connection, got status %d", resp.StatusCode)
		}
		t.Fatal("expected websocket connection")
	}

	snapshot := readUntilEventType(t, conn, "room_snapshot")
	must.Eq(t, "snapshot room_id", snapshot.RoomID, room.ID)

	if setCookies := resp.Header.Values("Set-Cookie"); len(setCookies) != 0 {
		t.Fatalf("websocket handshake wrote session cookies: %v", setCookies)
	}

	_ = conn.Close()
	app.WatchRoomHub.Shutdown()
	app.Wait.Wait()

	if commits := store.CommitCount(); commits != 0 {
		t.Fatalf("read-only websocket session made %d store commits, want 0", commits)
	}
}

func TestWatchRoomWebSocket_PingPongAndIgnoresMalformedMessages(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)

	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()

	_ = readUntilEventType(t, conn, "room_snapshot")

	if err := conn.WriteMessage(websocket.TextMessage, []byte("{not json")); err != nil {
		t.Fatalf("write malformed message: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{"type": "unknown"}); err != nil {
		t.Fatalf("write unknown message: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{"type": "ping"}); err != nil {
		t.Fatalf("write ping message: %v", err)
	}

	pong := readUntilEventType(t, conn, "pong")
	must.Eq(t, "pong room_id", pong.RoomID, room.ID)
}

func TestIsAllowedWatchRoomOrigin(t *testing.T) {
	tests := []struct {
		name          string
		requestURL    string
		host          string
		origin        string
		viteDevServer string
		tls           bool
		want          bool
	}{
		{
			name:       "allows same origin request",
			requestURL: "http://localhost:8080/api/watch-rooms/2/ws",
			host:       "localhost:8080",
			origin:     "http://localhost:8080",
			want:       true,
		},
		{
			name:       "rejects unrelated origin by default",
			requestURL: "http://localhost:8080/api/watch-rooms/2/ws",
			host:       "localhost:8080",
			origin:     "http://evil.example",
			want:       false,
		},
		{
			name:          "allows configured vite dev origin",
			requestURL:    "http://localhost:8080/api/watch-rooms/2/ws",
			host:          "localhost:8080",
			origin:        "http://localhost:3000",
			viteDevServer: "http://localhost:3000",
			want:          true,
		},
		{
			name:          "requires exact configured vite dev origin",
			requestURL:    "http://localhost:8080/api/watch-rooms/2/ws",
			host:          "localhost:8080",
			origin:        "http://127.0.0.1:3000",
			viteDevServer: "http://localhost:3000",
			want:          false,
		},
		{
			name:       "rejects the local dev origin without vite env",
			requestURL: "http://localhost:8080/api/watch-rooms/2/ws",
			host:       "localhost:8080",
			origin:     "http://localhost:3000",
			want:       false,
		},
		{
			// Vite's proxy sends Host 127.0.0.1 for a page opened there.
			name:          "allows the local dev origin on another name than the vite env's",
			requestURL:    "http://127.0.0.1:8080/api/watch-rooms/2/ws",
			host:          "127.0.0.1:8080",
			origin:        "http://127.0.0.1:3000",
			viteDevServer: "http://localhost:3000",
			want:          true,
		},
		{
			name:       "allows same origin https request",
			requestURL: "https://igloo.tailnet/api/watch-rooms/2/ws",
			host:       "igloo.tailnet",
			origin:     "https://igloo.tailnet",
			tls:        true,
			want:       true,
		},
		{
			// A TLS-terminating proxy (Caddy, nginx, tailscale serve) that
			// keeps the Host header: the page is https, the hop to Igloo http.
			name:       "allows the same host behind a TLS-terminating proxy",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://igloo.example",
			want:       true,
		},
		{
			name:       "rejects another host behind a TLS-terminating proxy",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://evil.example",
			want:       false,
		},
		{
			name:       "rejects the same host on another port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://igloo.example:8443",
			want:       false,
		},
		{
			name:       "rejects a non-web scheme on the same host",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "file://igloo.example",
			want:       false,
		},
		{
			name:       "allows a host that names the https default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "IGLOO.example:443",
			origin:     "https://igloo.example",
			want:       true,
		},
		{
			name:       "allows a host that names the http default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:80",
			origin:     "http://igloo.example",
			want:       true,
		},
		{
			name:       "allows an origin that names its default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://igloo.example:443",
			want:       true,
		},
		{
			name:       "allows an IPv6 host that names the default port",
			requestURL: "http://[2001:db8::1]/api/watch-rooms/2/ws",
			host:       "[2001:db8::1]:443",
			origin:     "https://[2001:db8::1]",
			want:       true,
		},
		{
			name:       "rejects an http page when the host names the https port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:443",
			origin:     "http://igloo.example",
			want:       false,
		},
		{
			name:       "rejects an https page when the host names the http port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:80",
			origin:     "https://igloo.example",
			want:       false,
		},
		{
			name:       "rejects a default-port page when the host names another port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:8443",
			origin:     "https://igloo.example",
			want:       false,
		},
		{
			name:       "rejects a host with a second port after its own",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:8443:443",
			origin:     "https://igloo.example:8443",
			want:       false,
		},
		{
			name:       "rejects another host that names the default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:443",
			origin:     "https://evil.example",
			want:       false,
		},
		{
			name:          "allows a configured vite dev origin that names the default port",
			requestURL:    "http://localhost:8080/api/watch-rooms/2/ws",
			host:          "localhost:8080",
			origin:        "https://igloo.test",
			viteDevServer: "https://igloo.test:443",
			want:          true,
		},
		{
			name:          "allows an IPv6 local dev origin when the server is on port 80",
			requestURL:    "http://[::1]/api/watch-rooms/2/ws",
			host:          "[::1]",
			origin:        "http://[::1]:3000",
			viteDevServer: "http://dev.test:3000",
			want:          true,
		},
		{
			name:          "allows an IPv6 local dev origin when the host has a port",
			requestURL:    "http://[::1]:8080/api/watch-rooms/2/ws",
			host:          "[::1]:8080",
			origin:        "http://[::1]:3000",
			viteDevServer: "http://dev.test:3000",
			want:          true,
		},
		{
			name:          "rejects another local name as the local dev origin",
			requestURL:    "http://[::1]/api/watch-rooms/2/ws",
			host:          "[::1]",
			origin:        "http://localhost:3000",
			viteDevServer: "http://dev.test:3000",
			want:          false,
		},
		{
			name:          "rejects port 3000 of an IPv6 host that is not local",
			requestURL:    "http://[2001:db8::1]/api/watch-rooms/2/ws",
			host:          "[2001:db8::1]",
			origin:        "http://[2001:db8::1]:3000",
			viteDevServer: "http://dev.test:3000",
			want:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.requestURL, nil)
			req.Host = tt.host
			req.Header.Set("Origin", tt.origin)
			if tt.tls {
				req.TLS = &tls.ConnectionState{}
			}
			t.Setenv("VITE_DEV_SERVER", tt.viteDevServer)

			got := isAllowedWatchRoomOrigin(req, nil)
			must.Eq(t, "isAllowedWatchRoomOrigin()", got, tt.want)
		})
	}
}

// A router can forward public port 8443 to a proxy on 443, which then names its
// own port in Host and the public one in X-Forwarded-Host.
func TestIsAllowedWatchRoomOrigin_ForwardedPortDiffersFromHost(t *testing.T) {
	tests := []struct {
		name    string
		trusted string
		origin  string
		want    bool
	}{
		{"the forwarded port", "127.0.0.1", "https://igloo.example:8443", true},
		{"another app on the default port", "127.0.0.1", "https://igloo.example", false},
		{"an origin equal to Host as written", "127.0.0.1", "https://igloo.example:443", true},
		{"a non-web origin equal to Host", "127.0.0.1", "file://igloo.example:443", false},
		{"a proxy not listed leaves only Host", "10.0.0.1", "https://igloo.example", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prefixes, err := parseTrustedProxies(tt.trusted)
			must.NoErr(t, err)
			req := httptest.NewRequest(http.MethodGet, "/api/watch-rooms/2/ws", nil)
			req.RemoteAddr = "127.0.0.1:40000"
			req.Host = "igloo.example:443"
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("X-Forwarded-Host", "igloo.example:8443")

			got := isAllowedWatchRoomOrigin(req, prefixes)
			must.Eq(t, "isAllowedWatchRoomOrigin()", got, tt.want)
		})
	}
}

// A proxy that rewrites Host (a path-based one, or one with a different
// upstream port) had every socket refused.
func TestWatchRoomWebSocket_TrustedProxyNamesThePageHost(t *testing.T) {
	const page = "https://igloo.example"
	tests := []struct {
		name          string
		trusted       string
		forwardedHost []string
		origin        string
		want          int
	}{
		{"trusted proxy", "127.0.0.1", []string{"igloo.example"}, page, http.StatusSwitchingProtocols},
		{"trusted network", "127.0.0.0/8", []string{"IGLOO.example"}, page, http.StatusSwitchingProtocols},
		{"the first host of a chain", "127.0.0.1", []string{"igloo.example, inner.lan"}, page, http.StatusSwitchingProtocols},
		{"the first header line", "127.0.0.1", []string{"igloo.example", "inner.lan"}, page, http.StatusSwitchingProtocols},
		{"a later header line", "127.0.0.1", []string{"igloo.example", "inner.lan"}, "https://inner.lan", http.StatusForbidden},
		{"plain http page", "127.0.0.1", []string{"igloo.example:8080"}, "http://igloo.example:8080", http.StatusSwitchingProtocols},
		{"the default port spelled out", "127.0.0.1", []string{"igloo.example:443"}, page, http.StatusSwitchingProtocols},
		{"the other scheme's default port", "127.0.0.1", []string{"igloo.example:80"}, page, http.StatusForbidden},
		{"the default port from a peer not listed", "10.0.0.1", []string{"igloo.example:443"}, page, http.StatusForbidden},
		{"a Host that already matches", "127.0.0.1", []string{"inner.lan"}, "", http.StatusSwitchingProtocols},
		{"another host", "127.0.0.1", []string{"igloo.example"}, "https://evil.example", http.StatusForbidden},
		{"another port", "127.0.0.1", []string{"igloo.example"}, page + ":8443", http.StatusForbidden},
		{"a later host of a chain", "127.0.0.1", []string{"igloo.example, inner.lan"}, "https://inner.lan", http.StatusForbidden},
		{"no forwarded host", "127.0.0.1", nil, page, http.StatusForbidden},
		{"peer not listed", "10.0.0.1", []string{"igloo.example"}, page, http.StatusForbidden},
		{"no trusted proxies", "", []string{"igloo.example"}, page, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			prefixes, err := parseTrustedProxies(tt.trusted)
			must.NoErr(t, err)
			app.Config.TrustedProxies = prefixes
			ownerID, movieID := createTestUserAndMovie(t, app)
			room := createTestRoom(t, app, ownerID, movieID)
			addMembersToRoom(t, app, room.ID, ownerID)
			server := setupWatchRoomWSTestServer(t, app)

			// An empty origin stands for the server's own.
			header := http.Header{"Origin": {cmp.Or(tt.origin, server.URL)}, "Cookie": {newAuthSessionCookie(t, app, ownerID).String()}}
			header["X-Forwarded-Host"] = tt.forwardedHost
			// The browser behind the proxy, which is not a listed one itself.
			header.Set("X-Forwarded-For", "203.0.113.7")
			conn, response := dialWatchRoomSocketWithHeader(t, server.URL, room.ID, header)
			if conn != nil {
				defer conn.Close()
			}
			must.Eq(t, "handshake status", response.StatusCode, tt.want)
		})
	}
}

func TestWatchRoomWebSocket_BroadcastsPresenceAndMemberLeft(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Presence Guest", "presence-guest@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	ownerSnapshot := readUntilEventType(t, ownerConn, "room_snapshot")
	expectConnectedUserIDs(t, ownerSnapshot, ownerID)

	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	guestSnapshot := readUntilEventType(t, guestConn, "room_snapshot")
	expectConnectedUserIDs(t, guestSnapshot, ownerID, guest.ID)

	joined := readUntilEventType(t, ownerConn, "member_joined")
	if joined.Member == nil || joined.Member.ID != guest.ID {
		t.Fatalf("member_joined member = %+v, want guest %d", joined.Member, guest.ID)
	}
	expectConnectedUserIDs(t, joined, ownerID, guest.ID)

	_ = guestConn.Close()
	left := readUntilEventType(t, ownerConn, "member_left")
	if left.Member == nil || left.Member.ID != guest.ID {
		t.Fatalf("member_left member = %+v, want guest %d", left.Member, guest.ID)
	}
	expectConnectedUserIDs(t, left, ownerID)
}

func TestWatchRoomWebSocket_BroadcastsPlaybackChanges(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()

	ownerSnapshot := readUntilEventType(t, ownerConn, "room_snapshot")
	if ownerSnapshot.Playback == nil || !ownerSnapshot.Playback.Paused || ownerSnapshot.Playback.PositionSec != 0 {
		t.Fatalf("unexpected owner snapshot: %+v", ownerSnapshot.Playback)
	}

	guestSnapshot := readUntilEventType(t, guestConn, "room_snapshot")
	if guestSnapshot.Playback == nil || !guestSnapshot.Playback.Paused || guestSnapshot.Playback.PositionSec != 0 {
		t.Fatalf("unexpected guest snapshot: %+v", guestSnapshot.Playback)
	}

	err := ownerConn.WriteJSON(map[string]any{
		"type":         "play",
		"position_sec": 12.5,
	})
	must.NoErr(t, err, "owner send play event")

	playEvent := readUntilEventType(t, guestConn, "playback_changed")
	if playEvent.Playback == nil {
		t.Fatal("expected playback payload on play event")
	}
	if playEvent.Playback.Paused {
		t.Fatal("expected play event to set paused=false")
	}
	if playEvent.Playback.PositionSec < 12 || playEvent.Playback.PositionSec > 13 {
		t.Fatalf("expected play position near 12.5, got %.3f", playEvent.Playback.PositionSec)
	}

	err = guestConn.WriteJSON(map[string]any{
		"type":         "seek",
		"position_sec": 42.0,
	})
	must.NoErr(t, err, "guest send seek event")

	seekEvent := readUntilPlaybackPosition(t, ownerConn, 41.5, 42.5)
	if seekEvent.Playback == nil {
		t.Fatal("expected playback payload on seek event")
	}

	err = ownerConn.WriteJSON(map[string]any{
		"type":         "pause",
		"position_sec": 45.0,
	})
	must.NoErr(t, err, "owner send pause event")

	pauseEvent := readUntilPlaybackPosition(t, guestConn, 44.5, 45.5)
	if pauseEvent.Playback == nil {
		t.Fatal("expected playback payload on pause event")
	}
	if !pauseEvent.Playback.Paused {
		t.Fatal("expected pause event to set paused=true")
	}
}

func TestWatchRoomWebSocket_JoinSnapshotReflectsCurrentPlaybackState(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest-join-snapshot@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()

	_ = readUntilEventType(t, ownerConn, "room_snapshot")
	_ = readUntilEventType(t, guestConn, "room_snapshot")

	err := ownerConn.WriteJSON(map[string]any{
		"type":         "play",
		"position_sec": 18.5,
	})
	must.NoErr(t, err, "owner send play event")

	playEvent := readUntilPlaybackPosition(t, guestConn, 18.0, 19.5)
	if playEvent.Playback == nil || playEvent.Playback.Paused {
		t.Fatalf("expected guest play event to reflect active playback, got %+v", playEvent.Playback)
	}

	err = guestConn.WriteJSON(map[string]any{
		"type": "join",
	})
	must.NoErr(t, err, "guest send join event")

	joinSnapshot := readUntilEventType(t, guestConn, "room_snapshot")
	if joinSnapshot.Playback == nil {
		t.Fatal("expected room snapshot playback on join")
	}
	if joinSnapshot.Playback.Paused {
		t.Fatalf("expected join snapshot to keep playback running, got %+v", joinSnapshot.Playback)
	}
	if joinSnapshot.Playback.PositionSec < 18.0 || joinSnapshot.Playback.PositionSec > 20.0 {
		t.Fatalf("expected join snapshot position near active playback, got %.3f", joinSnapshot.Playback.PositionSec)
	}
}

func TestWatchRoomWebSocket_DoesNotBroadcastMemberLeftUntilLastSocketCloses(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest-last-socket@example.com", false)
	observer := createTestUser(t, app, "Observer", "observer-last-socket@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID, observer.ID)
	server := setupWatchRoomWSTestServer(t, app)

	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()
	_ = readUntilEventType(t, guestConn, "room_snapshot")
	observerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, observer.ID)
	defer observerConn.Close()
	_ = readUntilEventType(t, observerConn, "room_snapshot")
	observerJoined := readUntilEventType(t, guestConn, "member_joined")
	if observerJoined.Member == nil || observerJoined.Member.ID != observer.ID {
		t.Fatalf("member_joined member = %+v, want observer %d", observerJoined.Member, observer.ID)
	}

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	_ = readUntilEventType(t, ownerConn, "room_snapshot")
	joined := readUntilEventType(t, guestConn, "member_joined")
	if joined.Member == nil || joined.Member.ID != ownerID {
		t.Fatalf("member_joined member = %+v, want owner %d", joined.Member, ownerID)
	}
	expectConnectedUserIDs(t, joined, guest.ID, observer.ID, ownerID)
	_ = readUntilEventType(t, observerConn, "member_joined")

	ownerSecondConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerSecondConn.Close()
	_ = readUntilEventType(t, ownerSecondConn, "room_snapshot")
	// A member's second socket is not a second member: no join, and no leave
	// until the last socket goes.
	expectNoEventType(t, guestConn, "member_joined")

	_ = ownerSecondConn.Close()
	expectNoEventType(t, guestConn, "member_left")

	_ = ownerConn.Close()
	left := readUntilEventType(t, observerConn, "member_left")
	if left.Member == nil || left.Member.ID != ownerID {
		t.Fatalf("member_left member = %+v, want owner %d", left.Member, ownerID)
	}
	expectConnectedUserIDs(t, left, guest.ID, observer.ID)
}

func TestWatchRoomWebSocket_ReceivesRoomDeletedOnDelete(t *testing.T) {
	app := setupTestApp(t)

	ctx := context.Background()
	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest-delete@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()

	_ = readUntilEventType(t, ownerConn, "room_snapshot")
	_ = readUntilEventType(t, guestConn, "room_snapshot")

	err := app.Queries.DeleteWatchRoom(ctx, room.ID)
	must.NoErr(t, err, "delete watch room query failed")
	app.WatchRoomHub.deleteRoom(room.ID)

	ownerDeleted := readUntilEventType(t, ownerConn, "room_deleted")
	if ownerDeleted.RoomID != room.ID {
		t.Fatalf("owner room_deleted event had wrong room_id: got %d want %d", ownerDeleted.RoomID, room.ID)
	}

	guestDeleted := readUntilEventType(t, guestConn, "room_deleted")
	if guestDeleted.RoomID != room.ID {
		t.Fatalf("guest room_deleted event had wrong room_id: got %d want %d", guestDeleted.RoomID, room.ID)
	}
}

// Deleting a user cascades away the rooms they own, and both delete paths must
// finish the job the way a room or movie deletion does: members hear
// room_deleted, cached authorizations go, and the room is tombstoned.
func TestDeletingRoomOwnerEndsTheirRooms(t *testing.T) {
	tests := []struct {
		name        string
		operationID string
		request     func(ownerID int64) *http.Request
		caller      func(t *testing.T, app *Application, ownerID int64) int64
	}{
		{
			name:        "self delete",
			operationID: "deleteUserAccount",
			request: func(int64) *http.Request {
				return newOpenAPIJSONRequest(http.MethodDelete, "/api/user", "")
			},
			caller: func(_ *testing.T, _ *Application, ownerID int64) int64 { return ownerID },
		},
		{
			name:        "admin delete",
			operationID: "adminDeleteUser",
			request: func(ownerID int64) *http.Request {
				return newOpenAPIJSONRequest(http.MethodDelete, "/api/admin/users/"+strconv.FormatInt(ownerID, 10), "")
			},
			caller: func(t *testing.T, app *Application, _ int64) int64 {
				return createTestUser(t, app, "Admin", "admin-owner-delete@example.com", true).ID
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			ctx := context.Background()
			ownerID, movieID := createTestUserAndMovie(t, app)
			guest := createTestUser(t, app, "Guest", "guest-owner-delete@example.com", false)
			room := createTestRoom(t, app, ownerID, movieID)
			addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
			_, err := app.loadAuthorizedWatchRoom(ctx, room.ID, guest.ID)
			must.NoErr(t, err)
			server := setupWatchRoomWSTestServer(t, app)
			guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
			defer guestConn.Close()
			readUntilEventType(t, guestConn, "room_snapshot")

			callerID := tt.caller(t, app, ownerID)
			serveOpenAPIExchange(t, authenticatedRouter(t, app, callerID), tt.operationID, tt.request(ownerID), http.StatusOK)

			event := readUntilEventType(t, guestConn, "room_deleted")
			must.Eq(t, "room_deleted room_id", event.RoomID, room.ID)
			app.WatchRoomAuthCache.mu.Lock()
			_, cached := app.WatchRoomAuthCache.entries[watchRoomAuthKey{roomID: room.ID, userID: guest.ID}]
			app.WatchRoomAuthCache.mu.Unlock()
			if cached {
				t.Fatal("room authorization survived the owner's deletion")
			}
			if !roomTombstoned(app.HLS, room.ID) {
				t.Fatal("room HLS session was not marked deleted")
			}
		})
	}
}

func TestWatchRoomHub_ShutdownClosesConnectionsAndClearsSessions(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest-shutdown@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()

	_ = readUntilEventType(t, ownerConn, "room_snapshot")
	_ = readUntilEventType(t, guestConn, "room_snapshot")

	// Open sockets hold the application wait group, which is what lets
	// ListenForShutdown wait for them.
	waitReleased := make(chan struct{})
	go func() {
		app.Wait.Wait()
		close(waitReleased)
	}()
	select {
	case <-waitReleased:
		t.Fatal("expected wait group to remain blocked while websockets are connected")
	case <-time.After(150 * time.Millisecond):
	}

	app.WatchRoomHub.Shutdown()
	// ListenForShutdown and the test harness both shut the hub down, so a
	// second call must be a no-op rather than a panic.
	app.WatchRoomHub.Shutdown()

	expectSocketToClose(t, ownerConn)
	expectSocketToClose(t, guestConn)

	select {
	case <-waitReleased:
	case <-time.After(2 * time.Second):
		t.Fatal("expected wait group to release after websocket shutdown")
	}

	app.WatchRoomHub.mu.Lock()
	sessionCount := len(app.WatchRoomHub.sessions)
	app.WatchRoomHub.mu.Unlock()
	if sessionCount != 0 {
		t.Fatalf("expected hub sessions to be cleared after shutdown, got %d", sessionCount)
	}
}

// Shutdown stops HLS before it closes the hub and waits on app.Wait, which a
// hijacked socket is outside of: one that upgrades in between must close
// rather than join a wait group shutdown may already be waiting on.
func TestWatchRoomWebSocketClosesOnceShutdownBegins(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)

	app.stopHLSSessions()
	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()

	err := conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	must.NoErr(t, err, "set read deadline")
	_, message, err := conn.ReadMessage()
	if err == nil {
		t.Fatalf("a socket opened during shutdown was served %s", message)
	}
	netErr, ok := err.(net.Error)
	timedOut := ok && netErr.Timeout()
	if timedOut {
		t.Fatal("a socket opened during shutdown stayed open")
	}

	released := make(chan struct{})
	go func() {
		app.Wait.Wait()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("a socket opened during shutdown is counted in app.Wait")
	}
}

func TestWatchRoomClient_EnqueueEvictsStalledClientWithoutBlocking(t *testing.T) {
	client := newWatchRoomClient(nil, 1, userSummary{ID: 1})

	for i := 0; i < watchRoomSendBufferSize; i++ {
		client.send <- []byte("queued")
	}

	done := make(chan struct{})
	go func() {
		client.enqueue([]byte("overflow"))
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("enqueue blocked on a full outbox")
	}

	select {
	case <-client.done:
	default:
		t.Fatal("expected stalled client to be marked closed when its outbox is full")
	}
}

func TestWatchRoomWebSocket_ServerPingKeepsIdleConnectionAlive(t *testing.T) {
	origReadTimeout := watchRoomReadTimeout
	origPingInterval := watchRoomPingInterval
	watchRoomReadTimeout = 100 * time.Millisecond
	watchRoomPingInterval = 40 * time.Millisecond
	// A cleanup registered first runs last, after the server's cleanup has
	// waited out every socket handler still reading these.
	t.Cleanup(func() {
		watchRoomReadTimeout = origReadTimeout
		watchRoomPingInterval = origPingInterval
	})

	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)
	// Each event read is checked against the contract. Parse it before
	// dialing: a first parse takes seconds under -race, and a client that is
	// not reading answers no pings, so the short read window would expire.
	loadOpenAPIContract(t)

	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()

	_ = readUntilEventType(t, conn, "room_snapshot")

	// Block in a read for several server read-timeout windows. Gorilla's
	// default ping handler answers the server's ping control frames while
	// this goroutine is blocked reading, which must keep the connection
	// alive; a server-side disconnect would surface as a read error.
	type readResult struct {
		event watchRoomWSTestEvent
		err   error
	}
	results := make(chan readResult, 1)
	go func() {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var event watchRoomWSTestEvent
		err := conn.ReadJSON(&event)
		results <- readResult{event: event, err: err}
	}()

	time.Sleep(400 * time.Millisecond)

	if err := conn.WriteJSON(map[string]any{"type": "ping"}); err != nil {
		t.Fatalf("write ping after idle period: %v", err)
	}

	select {
	case res := <-results:
		if res.err != nil {
			t.Fatalf("connection dropped while idle: %v", res.err)
		}
		if res.event.Type != "pong" || res.event.RoomID != room.ID {
			t.Fatalf("unexpected event after idle period: %+v", res.event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pong after idle period")
	}
}

func TestWatchRoomHandshakeFailuresConformToOpenAPI(t *testing.T) {
	app := setupSessionTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	outsider := createTestUser(t, app, "Outsider", "ws-outsider@example.com", false)
	app.InitRouter()
	ownerCookie := newAuthSessionCookie(t, app, ownerID)
	outsiderCookie := newAuthSessionCookie(t, app, outsider.ID)
	path := fmt.Sprintf("/api/watch-rooms/%d/ws", room.ID)
	cases := []struct {
		name, path, header, value string
		cookie                    *http.Cookie
		upgrade                   bool
		status                    int
		contentType               string
	}{
		{"invalid room id", "/api/watch-rooms/invalid/ws", "", "", ownerCookie, false, 400, "application/json"},
		{"missing authentication", path, "", "", nil, false, 401, "application/json"},
		{"nonmember", path, "", "", outsiderCookie, false, 403, "application/json"},
		{"nonexistent room", "/api/watch-rooms/999999/ws", "", "", ownerCookie, false, 403, "application/json"},
		{"missing upgrade headers", path, "", "", ownerCookie, false, 400, "text/plain; charset=utf-8"},
		{"invalid version", path, "Sec-WebSocket-Version", "12", ownerCookie, true, 400, "text/plain; charset=utf-8"},
		{"invalid key", path, "Sec-WebSocket-Key", "invalid", ownerCookie, true, 400, "text/plain; charset=utf-8"},
		{"rejected origin", path, "Origin", "https://unrelated.example", ownerCookie, true, 403, "text/plain; charset=utf-8"},
		// ResponseRecorder cannot hijack a socket, exercising the upgrader's 500 response.
		{"unsupported writer", path, "", "", ownerCookie, true, 500, "text/plain; charset=utf-8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.cookie != nil {
				request.AddCookie(tc.cookie)
			}
			if tc.upgrade {
				request.Header.Set("Connection", "Upgrade")
				request.Header.Set("Upgrade", "websocket")
				request.Header.Set("Sec-WebSocket-Version", "13")
				request.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			}
			if tc.header != "" {
				request.Header.Set(tc.header, tc.value)
			}
			response := httptest.NewRecorder()
			app.Router.ServeHTTP(response, request)
			if response.Code != tc.status || response.Header().Get("Content-Type") != tc.contentType {
				t.Fatalf("response = %d %v %s", response.Code, response.Header(), response.Body.String())
			}
			if tc.name == "invalid room id" || tc.cookie == nil {
				assertOpenAPIResponse(t, "watchRoomWebSocket", request, response)
			} else {
				assertOpenAPIExchange(t, "watchRoomWebSocket", request, response)
			}
		})
	}
}

func TestWatchRoomClientEventsConformToOpenAPI(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)
	conn, response := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	if conn == nil {
		t.Fatalf("upgrade failed: %v", response)
	}
	defer conn.Close()
	snapshot := readWatchRoomEvent(t, conn)
	if snapshot.Type != "room_snapshot" || snapshot.Playback == nil || !snapshot.Playback.Paused {
		t.Fatalf("initial snapshot = %+v", snapshot)
	}
	document, _ := loadOpenAPIContract(t)
	cases := []struct {
		body, event string
		paused      bool
		position    float64
	}{
		{`{"type":"seek","position_sec":12}`, "playback_changed", true, 12},
		{`{"type":"pause"}`, "playback_changed", true, 12},
		{`{"type":"seek","position_sec":null}`, "playback_changed", true, 12},
		{`{"type":"seek","position_sec":-1}`, "playback_changed", true, 12},
		{`{"type":"join","position_sec":99}`, "room_snapshot", true, 12},
		{`{"type":"ping","position_sec":99}`, "pong", true, 12},
		{`{"type":"play"}`, "playback_changed", false, 12},
		{`{"type":"pause","position_sec":0}`, "playback_changed", true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.body, func(t *testing.T) {
			var value any
			err := json.Unmarshal([]byte(tc.body), &value)
			must.NoErr(t, err)
			err = document.Components.Schemas["WatchRoomClientEvent"].Value.VisitJSON(value)
			must.NoErr(t, err, "client schema")
			err = conn.WriteMessage(websocket.TextMessage, []byte(tc.body))
			must.NoErr(t, err)
			event := readWatchRoomEvent(t, conn)
			if event.Type != tc.event {
				t.Fatalf("event = %+v, want %s", event, tc.event)
			}
			if tc.event != "pong" && (event.Playback == nil || event.Playback.Paused != tc.paused || event.Playback.PositionSec != tc.position) {
				t.Fatalf("playback = %+v", event.Playback)
			}
		})
	}
}

func TestWatchRoomWebSocket_AnswersOnlyTheSenderWithItsCommandID(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest@example.com", false)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()
	// The dial returns before the hub has the socket.
	readUntilEventType(t, guestConn, "room_snapshot")

	// IglooTV sends no id and gets none.
	for _, body := range []string{
		`{"type":"seek","position_sec":12,"command_id":7}`,
		`{"type":"seek","position_sec":13}`,
	} {
		err := ownerConn.WriteMessage(websocket.TextMessage, []byte(body))
		must.NoErr(t, err)
	}

	answers := []*int64{
		readUntilEventType(t, ownerConn, "playback_changed").CommandID,
		readUntilEventType(t, ownerConn, "playback_changed").CommandID,
	}
	if answers[0] == nil || *answers[0] != 7 {
		t.Fatalf("answer's command_id = %v, want 7", answers[0])
	}
	if answers[1] != nil {
		t.Fatalf("answer to a command without an id has command_id %d", *answers[1])
	}
	for range answers {
		event := readUntilEventType(t, guestConn, "playback_changed")
		if event.CommandID != nil {
			t.Fatalf("another member got command_id %d", *event.CommandID)
		}
	}
}

func TestWatchRoomWebSocket_SaysWhenTheRoomLastChanged(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest@example.com", false)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	changedAt := readUntilEventType(t, ownerConn, "room_snapshot").Playback.ChangedAt
	if changedAt != nil {
		t.Fatalf("a new room says it changed at %v", changedAt)
	}

	for _, command := range []string{"play", "seek", "pause"} {
		err := ownerConn.WriteJSON(watchRoomClientEvent{Type: command})
		must.NoErr(t, err)
		next := readUntilEventType(t, ownerConn, "playback_changed").Playback.ChangedAt
		if next == nil {
			t.Fatalf("no changed_at after %s", command)
		}
		if changedAt != nil && !next.After(*changedAt) {
			t.Fatalf("changed_at after %s = %v, want later than %v", command, next, changedAt)
		}
		changedAt = next
	}

	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()
	snapshot := readUntilEventType(t, guestConn, "room_snapshot").Playback
	if snapshot.ChangedAt == nil || !snapshot.ChangedAt.Equal(*changedAt) {
		t.Fatalf("changed_at in a later snapshot = %v, want %v", snapshot.ChangedAt, changedAt)
	}
	if !snapshot.UpdatedAt.After(*changedAt) {
		t.Fatalf("updated_at = %v, want the snapshot's own time", snapshot.UpdatedAt)
	}

	_ = ownerConn.Close()
	_ = guestConn.Close()
	// Each socket is counted there until it has left the hub.
	app.Wait.Wait()
	againConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer againConn.Close()
	changedAt = readUntilEventType(t, againConn, "room_snapshot").Playback.ChangedAt
	if changedAt != nil {
		t.Fatalf("a room that was empty says it changed at %v", changedAt)
	}
}

// A Pause in a paused room looks like a seek there but for the command.
func TestWatchRoomWebSocket_NamesTheCommandThatChangedTheRoom(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "guest@example.com", false)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()
	snapshot := readUntilEventType(t, guestConn, "room_snapshot")
	if snapshot.Command != "" {
		t.Fatalf("a snapshot names the command %q", snapshot.Command)
	}

	for _, command := range []string{"pause", "seek", "play"} {
		err := ownerConn.WriteJSON(watchRoomClientEvent{Type: command})
		must.NoErr(t, err)
		for _, conn := range []*websocket.Conn{ownerConn, guestConn} {
			event := readUntilEventType(t, conn, "playback_changed")
			if event.Command != command {
				t.Fatalf("command = %q after %q", event.Command, command)
			}
		}
	}
}

func TestWatchRoomPlaybackState_CurrentPosition(t *testing.T) {
	now := time.Now().UTC()

	tests := []struct {
		name  string
		state watchRoomPlaybackState
		at    time.Time
		min   float64
		max   float64
	}{
		{
			name: "paused state does not extrapolate",
			state: watchRoomPlaybackState{
				Paused:      true,
				PositionSec: 42,
				UpdatedAt:   now.Add(-10 * time.Second),
			},
			at:  now,
			min: 42,
			max: 42,
		},
		{
			name: "playing state adds elapsed wall clock",
			state: watchRoomPlaybackState{
				Paused:      false,
				PositionSec: 42,
				UpdatedAt:   now.Add(-10 * time.Second),
			},
			at:  now,
			min: 52,
			max: 52,
		},
		{
			name: "position is clamped at the drift floor",
			state: watchRoomPlaybackState{
				Paused:      true,
				PositionSec: -5,
				UpdatedAt:   now,
			},
			at:  now,
			min: watchRoomPositionDriftFloor,
			max: watchRoomPositionDriftFloor,
		},
		{
			name: "playing state stops at the end of the film",
			state: watchRoomPlaybackState{
				Paused:         false,
				PositionSec:    115,
				UpdatedAt:      now.Add(-10 * time.Second),
				maxPositionSec: 120,
			},
			at:  now,
			min: 120,
			max: 120,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.state.currentPosition(tt.at)
			if got < tt.min || got > tt.max {
				t.Fatalf("currentPosition() = %.3f, want in [%.3f, %.3f]", got, tt.min, tt.max)
			}
		})
	}
}

func TestWatchRoomPlaybackState_SnapshotRebasesUpdatedAt(t *testing.T) {
	now := time.Now().UTC()
	state := watchRoomPlaybackState{
		Paused:      false,
		PositionSec: 10,
		UpdatedAt:   now.Add(-4 * time.Second),
	}

	snap := state.snapshot(now)
	if snap.Paused {
		t.Fatal("snapshot flipped paused state")
	}
	if snap.PositionSec < 13.9 || snap.PositionSec > 14.1 {
		t.Fatalf("snapshot position = %.3f, want ~14", snap.PositionSec)
	}
	if !snap.UpdatedAt.Equal(now) {
		t.Fatalf("snapshot UpdatedAt = %v, want %v", snap.UpdatedAt, now)
	}
}

func TestWatchRoomHub_ApplyPlaybackEventTransitions(t *testing.T) {
	// A hub with one client connected to room 1: playback commands come from
	// a registered sender.
	newHubWithSession := func(roomID int64) (*WatchRoomHub, *watchRoomClient) {
		hub := NewWatchRoomHub()
		client := newWatchRoomClient(nil, roomID, userSummary{ID: 1})
		if !hub.connect(roomID, client) {
			t.Fatal("connect refused")
		}
		return hub, client
	}

	t.Run("play sets position and unpauses", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		event, ok := hub.applyPlaybackEvent(client, "play", 30, 0, nil)
		if !ok || event == nil || event.Playback == nil {
			t.Fatalf("applyPlaybackEvent(play) = %+v, %v", event, ok)
		}
		if event.Type != "playback_changed" || event.Playback.Paused || event.Playback.PositionSec != 30 {
			t.Fatalf("unexpected play event: %+v", event.Playback)
		}
	})

	t.Run("pause keeps position and pauses", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		_, _ = hub.applyPlaybackEvent(client, "play", 30, 0, nil)
		event, ok := hub.applyPlaybackEvent(client, "pause", 31, 0, nil)
		if !ok || event == nil || !event.Playback.Paused || event.Playback.PositionSec != 31 {
			t.Fatalf("unexpected pause event: %+v ok=%v", event, ok)
		}
	})

	t.Run("seek repositions without changing paused state", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		_, _ = hub.applyPlaybackEvent(client, "play", 5, 0, nil)
		event, ok := hub.applyPlaybackEvent(client, "seek", 90, 0, nil)
		if !ok || event == nil || event.Playback.Paused {
			t.Fatalf("seek while playing should stay unpaused: %+v ok=%v", event, ok)
		}
		if event.Playback.PositionSec < 90 || event.Playback.PositionSec > 90.5 {
			t.Fatalf("seek position = %.3f, want ~90", event.Playback.PositionSec)
		}

		_, _ = hub.applyPlaybackEvent(client, "pause", 90, 0, nil)
		event, ok = hub.applyPlaybackEvent(client, "seek", 10, 0, nil)
		if !ok || event == nil || !event.Playback.Paused || event.Playback.PositionSec != 10 {
			t.Fatalf("seek while paused should stay paused: %+v ok=%v", event, ok)
		}
	})

	t.Run("a room that ran to the end of the film plays on from a seek back", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		_, _ = hub.applyPlaybackEvent(client, "play", 119.9, 120, nil)
		time.Sleep(150 * time.Millisecond)
		hub.mu.Lock()
		snapshot := hub.buildSnapshotLocked(1, hub.sessions[1], time.Now().UTC())
		hub.mu.Unlock()
		if snapshot.Playback.PositionSec != 120 {
			t.Fatalf("position past the end = %.3f, want 120", snapshot.Playback.PositionSec)
		}
		event, ok := hub.applyPlaybackEvent(client, "seek", 60, 120, nil)
		if !ok || event.Playback.Paused || event.Playback.PositionSec != 60 {
			t.Fatalf("unexpected seek event: %+v ok=%v", event, ok)
		}
	})

	t.Run("missing position falls back to extrapolated current position", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		_, _ = hub.applyPlaybackEvent(client, "play", 20, 0, nil)
		time.Sleep(50 * time.Millisecond)
		event, ok := hub.applyPlaybackEvent(client, "pause", -1, 0, nil)
		if !ok || event == nil || !event.Playback.Paused {
			t.Fatalf("unexpected fallback pause event: %+v ok=%v", event, ok)
		}
		if event.Playback.PositionSec <= 20 || event.Playback.PositionSec > 21 {
			t.Fatalf("fallback position = %.3f, want just past 20", event.Playback.PositionSec)
		}
	})

	t.Run("unknown event type is rejected", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		event, ok := hub.applyPlaybackEvent(client, "warp", 10, 0, nil)
		if ok || event != nil {
			t.Fatalf("expected unknown event to be rejected, got %+v ok=%v", event, ok)
		}
	})

	t.Run("unknown room is rejected", func(t *testing.T) {
		hub := NewWatchRoomHub()
		stranger := newWatchRoomClient(nil, 404, userSummary{ID: 1})
		event, ok := hub.applyPlaybackEvent(stranger, "play", 10, 0, nil)
		if ok || event != nil {
			t.Fatalf("expected unknown room to be rejected, got %+v ok=%v", event, ok)
		}
	})

	// revokeMembers closes a socket before its read loop ends; a command read
	// in between must not move the room for the members still in it.
	t.Run("a closed or unregistered sender changes nothing", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		other := newWatchRoomClient(nil, 1, userSummary{ID: 2})
		event, ok := hub.applyPlaybackEvent(other, "play", 10, 0, nil)
		if ok || event != nil {
			t.Fatalf("an unregistered sender changed playback: %+v ok=%v", event, ok)
		}

		hub.revokeMembers(1, []int64{1})
		event, ok = hub.applyPlaybackEvent(client, "play", 10, 0, nil)
		if ok || event != nil {
			t.Fatalf("a revoked sender changed playback: %+v ok=%v", event, ok)
		}
		hub.mu.Lock()
		paused := hub.sessions[1].state.Paused
		hub.mu.Unlock()
		if !paused {
			t.Fatal("the room started playing from a revoked sender")
		}
	})
}

func TestWatchRoomWebSocket_RoomsAreIsolated(t *testing.T) {
	app := setupTestApp(t)

	ownerAID, movieID := createTestUserAndMovie(t, app)
	ownerB := createTestUser(t, app, "Owner B", "owner-b-isolated@example.com", false)

	roomA := createTestRoom(t, app, ownerAID, movieID)
	addMembersToRoom(t, app, roomA.ID, ownerAID)
	roomB := createTestRoom(t, app, ownerB.ID, movieID)
	addMembersToRoom(t, app, roomB.ID, ownerB.ID)

	server := setupWatchRoomWSTestServer(t, app)

	connA, _ := dialWatchRoomSocket(t, app, server.URL, roomA.ID, ownerAID)
	defer connA.Close()
	connB, _ := dialWatchRoomSocket(t, app, server.URL, roomB.ID, ownerB.ID)
	defer connB.Close()

	_ = readUntilEventType(t, connA, "room_snapshot")
	_ = readUntilEventType(t, connB, "room_snapshot")

	if err := connA.WriteJSON(map[string]any{"type": "play", "position_sec": 25}); err != nil {
		t.Fatalf("room A play event: %v", err)
	}

	playEvent := readUntilEventType(t, connA, "playback_changed")
	must.Eq(t, "playback_changed room_id", playEvent.RoomID, roomA.ID)

	expectNoEventType(t, connB, "playback_changed")
}

func TestWatchRoomWebSocket_ConcurrentPlaybackEventsDoNotDeadlock(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)

	const guestCount = 2
	userIDs := []int64{ownerID}
	for i := 0; i < guestCount; i++ {
		guest := createTestUser(t, app, fmt.Sprintf("Storm Guest %d", i), fmt.Sprintf("storm-guest-%d@example.com", i), false)
		userIDs = append(userIDs, guest.ID)
	}
	addMembersToRoom(t, app, room.ID, userIDs...)

	server := setupWatchRoomWSTestServer(t, app)

	conns := make([]*websocket.Conn, 0, len(userIDs))
	for _, userID := range userIDs {
		conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, userID)
		defer conn.Close()
		_ = readUntilEventType(t, conn, "room_snapshot")
		conns = append(conns, conn)
	}

	// Every client fires a burst of playback events at the same time. The
	// hub must survive the storm without deadlocking and still deliver a
	// final, distinctive seek to every client.
	const eventsPerClient = 15
	var writers sync.WaitGroup
	for _, conn := range conns {
		writers.Add(1)
		go func(conn *websocket.Conn) {
			defer writers.Done()
			for i := 0; i < eventsPerClient; i++ {
				eventType := []string{"play", "pause", "seek"}[i%3]
				_ = conn.WriteJSON(map[string]any{
					"type":         eventType,
					"position_sec": float64(i),
				})
			}
		}(conn)
	}
	writers.Wait()

	if err := conns[0].WriteJSON(map[string]any{"type": "seek", "position_sec": 5000}); err != nil {
		t.Fatalf("final seek event: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for i, conn := range conns {
		found := false
		for time.Now().Before(deadline) {
			if err := conn.SetReadDeadline(deadline); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			var event watchRoomWSTestEvent
			if err := conn.ReadJSON(&event); err != nil {
				t.Fatalf("client %d read during storm drain: %v", i, err)
			}
			if event.Type == "playback_changed" && event.Playback != nil &&
				event.Playback.PositionSec >= 5000 && event.Playback.PositionSec < 5001 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("client %d never received the final seek event", i)
		}
	}
}

func TestWatchRoomWebSocket_PlaybackStateSurvivesPartialDisconnectAndResetsWhenEmpty(t *testing.T) {
	app := setupTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Lifecycle Guest", "lifecycle-guest@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	_ = readUntilEventType(t, ownerConn, "room_snapshot")

	if err := ownerConn.WriteJSON(map[string]any{"type": "play", "position_sec": 100}); err != nil {
		t.Fatalf("owner play event: %v", err)
	}
	_ = readUntilEventType(t, ownerConn, "playback_changed")

	// While the owner stays connected, a joining guest sees live playback.
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	guestSnapshot := readUntilEventType(t, guestConn, "room_snapshot")
	if guestSnapshot.Playback == nil || guestSnapshot.Playback.Paused {
		t.Fatalf("guest snapshot should reflect live playback, got %+v", guestSnapshot.Playback)
	}
	if guestSnapshot.Playback.PositionSec < 100 || guestSnapshot.Playback.PositionSec > 102 {
		t.Fatalf("guest snapshot position = %.3f, want ~100", guestSnapshot.Playback.PositionSec)
	}
	_ = guestConn.Close()

	// Wait for the guest departure to settle so the owner is last out.
	_ = readUntilEventType(t, ownerConn, "member_left")
	_ = ownerConn.Close()

	// Once the room fully empties, its in-memory session is discarded and
	// a fresh connection starts from the default paused state.
	var rejoinSnapshot watchRoomWSTestEvent
	for attempt := 0; attempt < 20; attempt++ {
		rejoinConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
		rejoinSnapshot = readUntilEventType(t, rejoinConn, "room_snapshot")
		_ = rejoinConn.Close()
		if rejoinSnapshot.Playback != nil && rejoinSnapshot.Playback.Paused {
			break
		}
		// The previous socket's server-side cleanup may not have finished;
		// give it a moment and retry.
		time.Sleep(50 * time.Millisecond)
	}
	if rejoinSnapshot.Playback == nil || !rejoinSnapshot.Playback.Paused || rejoinSnapshot.Playback.PositionSec != 0 {
		t.Fatalf("expected fresh paused snapshot after room emptied, got %+v", rejoinSnapshot.Playback)
	}
}

func dialWatchRoomSocketWithBearer(t *testing.T, serverURL string, roomID int64, token string) (*websocket.Conn, *http.Response) {
	t.Helper()

	return dialWatchRoomSocketWithHeader(t, serverURL, roomID, http.Header{"Authorization": {"Bearer " + token}})
}

// readUntilEventTypes reads until it has seen each type once, in any order.
func readUntilEventTypes(t *testing.T, conn *websocket.Conn, types ...string) map[string]watchRoomWSTestEvent {
	t.Helper()

	seen := make(map[string]watchRoomWSTestEvent, len(types))
	for i := 0; i < 10 && len(seen) < len(types); i++ {
		event := readWatchRoomEvent(t, conn)
		if slices.Contains(types, event.Type) {
			seen[event.Type] = event
		}
	}
	if len(seen) < len(types) {
		t.Fatalf("saw %v, want all of %v", seen, types)
	}
	return seen
}

func watchRoomMemberIDs(t *testing.T, app *Application, roomID int64) []int64 {
	t.Helper()

	ids, err := app.Queries.ListWatchRoomMemberIDs(context.Background(), roomID)
	must.NoErr(t, err, "list members")
	return ids
}

func summaryIDs(members []userSummary) []int64 {
	ids := make([]int64, len(members))
	for i, member := range members {
		ids[i] = member.ID
	}
	return ids
}

func isWatchRoomAuthCached(app *Application, roomID, userID int64) bool {
	app.WatchRoomAuthCache.mu.Lock()
	defer app.WatchRoomAuthCache.mu.Unlock()
	_, cached := app.WatchRoomAuthCache.entries[watchRoomAuthKey{roomID: roomID, userID: userID}]
	return cached
}

func membersRequest(roomID int64, body string) *http.Request {
	return newOpenAPIJSONRequest(http.MethodPut, fmt.Sprintf("/api/watch-rooms/%d/members", roomID), body)
}

func leaveRequest(roomID int64) *http.Request {
	return newOpenAPIJSONRequest(http.MethodPost, fmt.Sprintf("/api/watch-rooms/%d/leave", roomID), "")
}

// Deleting an invited member's account tells the rest of the room the new
// member list, and closes the member's own socket with their credentials.
func TestDeletingInvitedMemberAnnouncesMembers(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "deleted-member@example.com", false)
	admin := createTestUser(t, app, "Admin", "deleted-member-admin@example.com", true)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	readUntilEventType(t, ownerConn, "room_snapshot")
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()
	readUntilEventType(t, guestConn, "room_snapshot")
	readUntilEventType(t, ownerConn, "member_joined")

	req := newOpenAPIJSONRequest(http.MethodDelete, "/api/admin/users/"+strconv.FormatInt(guest.ID, 10), "")
	serveOpenAPIExchange(t, authenticatedRouter(t, app, admin.ID), "adminDeleteUser", req, http.StatusOK)

	changed := readUntilEventType(t, ownerConn, "members_changed")
	if got := summaryIDs(changed.Members); !slices.Equal(got, []int64{ownerID}) {
		t.Fatalf("members_changed members = %v", got)
	}
	expectSocketToClose(t, guestConn)
}

// Each way of ending a credential closes the sockets it opened, and only
// those: the room stays open on the user's other credential.
func TestWatchRoomWebSocket_ClosedWhenCredentialRevoked(t *testing.T) {
	cases := []struct {
		name string
		// revoke ends the credential under test; closes names the socket it
		// must close, and the other must stay open.
		revoke func(t *testing.T, app *Application, userID int64, cookie *http.Cookie, deviceID int64) *httptest.ResponseRecorder
		closes string
	}{
		{
			name: "cookie logout",
			revoke: func(t *testing.T, app *Application, _ int64, cookie *http.Cookie, _ int64) *httptest.ResponseRecorder {
				return serveWithCookie(t, app, cookie, http.MethodDelete, "/api/auth/logout", "")
			},
			closes: "cookie",
		},
		{
			name: "device revoked",
			revoke: func(t *testing.T, app *Application, userID int64, _ *http.Cookie, deviceID int64) *httptest.ResponseRecorder {
				// Revoke from another browser session, as Settings does.
				other := newAuthSessionCookie(t, app, userID)
				return serveWithCookie(t, app, other, http.MethodDelete, fmt.Sprintf("/api/devices/%d", deviceID), "")
			},
			closes: "device",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			ownerID, movieID := createTestUserAndMovie(t, app)
			room := createTestRoom(t, app, ownerID, movieID)
			addMembersToRoom(t, app, room.ID, ownerID)
			server := setupWatchRoomWSTestServer(t, app)

			cookie := newAuthSessionCookie(t, app, ownerID)
			cookieConn, _ := dialWatchRoomSocketWithCookie(t, server.URL, room.ID, cookie)
			defer cookieConn.Close()
			readUntilEventType(t, cookieConn, "room_snapshot")

			token := createTestDevice(t, app, ownerID, "TV", "android_tv")
			devices, err := app.Queries.GetDevicesByUser(context.Background(), ownerID)
			if err != nil || len(devices) != 1 {
				t.Fatalf("devices = %v, %v", devices, err)
			}
			deviceConn, _ := dialWatchRoomSocketWithBearer(t, server.URL, room.ID, token)
			defer deviceConn.Close()
			readUntilEventType(t, deviceConn, "room_snapshot")

			w := tc.revoke(t, app, ownerID, cookie, devices[0].ID)
			must.Status(t, w, http.StatusOK)

			closed, kept := cookieConn, deviceConn
			if tc.closes == "device" {
				closed, kept = deviceConn, cookieConn
			}
			expectSocketToClose(t, closed)
			// The other socket still answers, and was never told to leave.
			err = kept.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))
			must.NoErr(t, err, "kept socket write")
			for {
				event := readWatchRoomEvent(t, kept)
				if event.Type == "room_access_revoked" {
					t.Fatal("the kept socket was revoked")
				}
				if event.Type == "pong" {
					break
				}
			}
		})
	}
}

// A password change ends every other session and every device: their sockets
// close, while the session that changed it carries on under a renewed token.
func TestWatchRoomWebSocket_PasswordChangeClosesOtherSessions(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)

	otherConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer otherConn.Close()
	readUntilEventType(t, otherConn, "room_snapshot")
	deviceConn, _ := dialWatchRoomSocketWithBearer(t, server.URL, room.ID, createTestDevice(t, app, ownerID, "TV", "android_tv"))
	defer deviceConn.Close()
	readUntilEventType(t, deviceConn, "room_snapshot")

	body := fmt.Sprintf(`{"current_password":%q,"new_password":"a new correct horse"}`, testUserPassword)
	w := serveWithCookie(t, app, newAuthSessionCookie(t, app, ownerID), http.MethodPut, "/api/user/password", body)
	must.Status(t, w, http.StatusOK)

	expectSocketToClose(t, otherConn)
	expectSocketToClose(t, deviceConn)
	conn, resp := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	if conn == nil {
		t.Fatalf("a fresh session could not reconnect: %v", resp)
	}
	conn.Close()
}

// A device token opens the socket and the room routes, as the TV uses them.
func TestWatchRoom_DeviceTokenReachesRoutesAndSocket(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "TV Guest", "tv-guest@example.com", false)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)
	token := createTestDevice(t, app, guest.ID, "TV", "android_tv")

	for _, tc := range []struct {
		operationID string
		req         *http.Request
	}{
		{"getWatchRooms", newOpenAPIJSONRequest(http.MethodGet, "/api/watch-rooms", "")},
		{"getWatchRoom", newOpenAPIJSONRequest(http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d", room.ID), "")},
		{"joinWatchRoom", newOpenAPIJSONRequest(http.MethodPost, fmt.Sprintf("/api/watch-rooms/%d/join", room.ID), "")},
	} {
		tc.req.Header.Set("Authorization", "Bearer "+token)
		serveOpenAPIExchange(t, app.Router, tc.operationID, tc.req, http.StatusOK)
	}

	conn, resp := dialWatchRoomSocketWithBearer(t, server.URL, room.ID, token)
	if conn == nil {
		t.Fatalf("bearer upgrade failed: %v", resp)
	}
	defer conn.Close()
	snapshot := readUntilEventType(t, conn, "room_snapshot")
	expectConnectedUserIDs(t, snapshot, guest.ID)

	// The TV leaves with its token too.
	req := leaveRequest(room.ID)
	req.Header.Set("Authorization", "Bearer "+token)
	serveOpenAPIExchange(t, app.Router, "leaveWatchRoom", req, http.StatusOK)
	readUntilEventType(t, conn, "room_access_revoked")
}

func TestWatchRoomWebSocket_OversizedFrameClosesConnection(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)

	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()
	readUntilEventType(t, conn, "room_snapshot")

	padding := strings.Repeat(" ", watchRoomReadLimit)
	err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"`+padding+`}`))
	must.NoErr(t, err)
	expectSocketToClose(t, conn)
}

func TestWatchRoomWebSocket_ClampsPositionToMovieDuration(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	_, err := app.DB.Exec(`UPDATE movies SET duration = 120 WHERE id = ?`, movieID)
	must.NoErr(t, err)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := setupWatchRoomWSTestServer(t, app)

	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()
	readUntilEventType(t, conn, "room_snapshot")

	err = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"seek","position_sec":1e12}`))
	must.NoErr(t, err)
	event := readUntilEventType(t, conn, watchRoomPlaybackChangedEvent)
	if event.Playback == nil || event.Playback.PositionSec != 120 {
		t.Fatalf("playback = %+v, want position clamped to 120", event.Playback)
	}
}

// Members seeking at once must leave every socket on the state the hub
// holds: each client's last playback_changed is the hub's final position.
func TestWatchRoomWebSocket_ConcurrentCommandsArriveInHubOrder(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	guest := createTestUser(t, app, "Guest", "ordering-guest@example.com", false)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	conns := make([]*websocket.Conn, 0, 4)
	for _, userID := range []int64{ownerID, ownerID, guest.ID, guest.ID} {
		conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, userID)
		defer conn.Close()
		readUntilEventType(t, conn, "room_snapshot")
		conns = append(conns, conn)
	}

	const perSender = 40
	var wg sync.WaitGroup
	for i, conn := range conns[:2] {
		wg.Add(1)
		go func(sender int, conn *websocket.Conn) {
			defer wg.Done()
			for n := range perSender {
				body := fmt.Sprintf(`{"type":"seek","position_sec":%d}`, sender*1000+n)
				_ = conn.WriteMessage(websocket.TextMessage, []byte(body))
			}
		}(i, conn)
	}
	// The other two sockets send too, so commands interleave from both users.
	for i, conn := range conns[2:] {
		wg.Add(1)
		go func(sender int, conn *websocket.Conn) {
			defer wg.Done()
			for n := range perSender {
				body := fmt.Sprintf(`{"type":"seek","position_sec":%d}`, (sender+2)*1000+n)
				_ = conn.WriteMessage(websocket.TextMessage, []byte(body))
			}
		}(i, conn)
	}
	wg.Wait()

	// Every socket receives every change; read each one's last.
	for i, conn := range conns {
		var last float64
		seen := 0
		for seen < 4*perSender {
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			var event watchRoomWSTestEvent
			err := conn.ReadJSON(&event)
			if err != nil {
				t.Fatalf("socket %d after %d changes: %v", i, seen, err)
			}
			if event.Type == watchRoomPlaybackChangedEvent && event.Playback != nil {
				last = event.Playback.PositionSec
				seen++
			}
		}
		app.WatchRoomHub.mu.Lock()
		want := app.WatchRoomHub.sessions[room.ID].state.PositionSec
		app.WatchRoomHub.mu.Unlock()
		if last != want {
			t.Fatalf("socket %d ended on %v, hub holds %v", i, last, want)
		}
	}
}

func TestWatchRoomHub_ConnectRefusedAfterShutdown(t *testing.T) {
	hub := NewWatchRoomHub()
	hub.Shutdown()

	client := newWatchRoomClient(nil, 1, userSummary{ID: 1})
	if hub.connect(1, client) {
		t.Fatal("connect succeeded after shutdown")
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.sessions) != 0 {
		t.Fatalf("shutdown hub registered a session: %d", len(hub.sessions))
	}
}

// A socket that joins the hub after its room was deleted, or its member
// removed, missed the sweep that ended the others; the re-check after
// connect sends it the event the sweep would have and closes it.
func TestWatchRoomSocketStillAllowed_CatchesChangesDuringUpgrade(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, app *Application, roomID, guestID int64)
		want   string
	}{
		{
			name: "room deleted",
			change: func(t *testing.T, app *Application, roomID, _ int64) {
				err := app.deleteWatchRoom(context.Background(), roomID)
				must.NoErr(t, err)
			},
			want: "room_deleted",
		},
		{
			name: "member removed",
			change: func(t *testing.T, app *Application, roomID, guestID int64) {
				_, err := app.Queries.RemoveWatchRoomMember(context.Background(), database.RemoveWatchRoomMemberParams{
					RoomID: roomID,
					UserID: guestID,
				})
				must.NoErr(t, err)
			},
			want: "room_access_revoked",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := setupSessionTestApp(t)
			ownerID, movieID := createTestUserAndMovie(t, app)
			guest := createTestUser(t, app, "Guest", "upgrade-race@example.com", false)
			room := createTestRoom(t, app, ownerID, movieID)
			addMembersToRoom(t, app, room.ID, ownerID, guest.ID)

			client := newWatchRoomClient(nil, room.ID, userSummary{ID: guest.ID})
			if !app.WatchRoomHub.connect(room.ID, client) {
				t.Fatal("connect refused")
			}
			// Both events are queued before the call that sends them returns.
			expectQueued := func(want string) {
				t.Helper()
				select {
				case data := <-client.send:
					var event watchRoomWSTestEvent
					err := json.Unmarshal(data, &event)
					must.NoErr(t, err)
					if event.Type != want {
						t.Fatalf("event = %q, want %q", event.Type, want)
					}
				default:
					t.Fatalf("the socket was sent nothing, want %q", want)
				}
			}
			expectQueued("room_snapshot")

			tc.change(t, app, room.ID, guest.ID)

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if app.watchRoomSocketStillAllowed(req, client) {
				t.Fatal("the socket was still allowed")
			}
			expectQueued(tc.want)
			select {
			case <-client.done:
			default:
				t.Fatal("the socket was not closed")
			}
		})
	}
}

// A logout destroys the session without changing its version, so the
// post-connect re-check must look for the session itself: a socket that
// registered after the logout's sweep would otherwise keep its control.
func TestWatchRoomCredentialCurrent_RejectsALoggedOutCookieSession(t *testing.T) {
	app := setupSessionTestApp(t)
	ownerID, _ := createTestUserAndMovie(t, app)
	cookie := newAuthSessionCookie(t, app, ownerID)
	version, err := app.Queries.GetUserSessionVersion(context.Background(), ownerID)
	must.NoErr(t, err)
	auth := watchRoomClientAuth{sessionToken: cookie.Value, sessionVersion: version}
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	if !app.watchRoomCredentialCurrent(req, ownerID, auth) {
		t.Fatal("a live session was refused")
	}

	err = app.SessionManager.Store.Delete(cookie.Value)
	must.NoErr(t, err)
	if app.watchRoomCredentialCurrent(req, ownerID, auth) {
		t.Fatal("a logged-out session was still allowed")
	}
}

// A revoked socket's last word is room_access_revoked: the member list that
// follows goes only to the sockets still open.
func TestWatchRoomHub_RevokedClientsMissLaterBroadcasts(t *testing.T) {
	hub := NewWatchRoomHub()
	kept := newWatchRoomClient(nil, 1, userSummary{ID: 1})
	revoked := newWatchRoomClient(nil, 1, userSummary{ID: 2})
	for _, client := range []*watchRoomClient{kept, revoked} {
		if !hub.connect(1, client) {
			t.Fatal("connect refused")
		}
	}
	drain := func(client *watchRoomClient) []string {
		var types []string
		for {
			select {
			case data := <-client.send:
				var event watchRoomWSTestEvent
				if err := json.Unmarshal(data, &event); err != nil {
					t.Fatal(err)
				}
				types = append(types, event.Type)
			default:
				return types
			}
		}
	}
	drain(kept)
	drain(revoked)

	hub.revokeMembers(1, []int64{2})
	hub.membersChanged(1, []userSummary{{ID: 1}})

	if got := drain(revoked); !slices.Equal(got, []string{"room_access_revoked"}) {
		t.Fatalf("revoked client got %v", got)
	}
	if got := drain(kept); !slices.Equal(got, []string{"members_changed"}) {
		t.Fatalf("kept client got %v", got)
	}
}
