package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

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
				Paused:           false,
				PositionSec:      115,
				UpdatedAt:        now.Add(-10 * time.Second),
				MovieDurationSec: new(120.0),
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
		event, ok := hub.applyPlaybackEvent(client, "play", 30, nil, watchRoomStreamSpan{})
		if !ok || event == nil || event.Playback == nil {
			t.Fatalf("applyPlaybackEvent(play) = %+v, %v", event, ok)
		}
		if event.Type != "playback_changed" || event.Playback.Paused || event.Playback.PositionSec != 30 {
			t.Fatalf("unexpected play event: %+v", event.Playback)
		}
	})

	t.Run("pause keeps position and pauses", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		_, _ = hub.applyPlaybackEvent(client, "play", 30, nil, watchRoomStreamSpan{})
		event, ok := hub.applyPlaybackEvent(client, "pause", 31, nil, watchRoomStreamSpan{})
		if !ok || event == nil || !event.Playback.Paused || event.Playback.PositionSec != 31 {
			t.Fatalf("unexpected pause event: %+v ok=%v", event, ok)
		}
	})

	t.Run("seek repositions without changing paused state", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		_, _ = hub.applyPlaybackEvent(client, "play", 5, nil, watchRoomStreamSpan{})
		event, ok := hub.applyPlaybackEvent(client, "seek", 90, nil, watchRoomStreamSpan{})
		if !ok || event == nil || event.Playback.Paused {
			t.Fatalf("seek while playing should stay unpaused: %+v ok=%v", event, ok)
		}
		if event.Playback.PositionSec < 90 || event.Playback.PositionSec > 90.5 {
			t.Fatalf("seek position = %.3f, want ~90", event.Playback.PositionSec)
		}

		_, _ = hub.applyPlaybackEvent(client, "pause", 90, nil, watchRoomStreamSpan{})
		event, ok = hub.applyPlaybackEvent(client, "seek", 10, nil, watchRoomStreamSpan{})
		if !ok || event == nil || !event.Playback.Paused || event.Playback.PositionSec != 10 {
			t.Fatalf("seek while paused should stay paused: %+v ok=%v", event, ok)
		}
	})

	t.Run("a room that ran to the end of the film plays on from a seek back", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		hub.setMovieDuration(client.roomID, 120)
		_, _ = hub.applyPlaybackEvent(client, "play", 119.9, nil, watchRoomStreamSpan{})
		time.Sleep(150 * time.Millisecond)
		hub.mu.Lock()
		snapshot := hub.buildSnapshotLocked(1, hub.sessions[1], time.Now().UTC())
		hub.mu.Unlock()
		if snapshot.Playback.PositionSec != 120 {
			t.Fatalf("position past the end = %.3f, want 120", snapshot.Playback.PositionSec)
		}
		hub.setMovieDuration(client.roomID, 120)
		event, ok := hub.applyPlaybackEvent(client, "seek", 60, nil, watchRoomStreamSpan{})
		if !ok || event.Playback.Paused || event.Playback.PositionSec != 60 {
			t.Fatalf("unexpected seek event: %+v ok=%v", event, ok)
		}
	})

	t.Run("missing position falls back to extrapolated current position", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		_, _ = hub.applyPlaybackEvent(client, "play", 20, nil, watchRoomStreamSpan{})
		time.Sleep(50 * time.Millisecond)
		event, ok := hub.applyPlaybackEvent(client, "pause", -1, nil, watchRoomStreamSpan{})
		if !ok || event == nil || !event.Playback.Paused {
			t.Fatalf("unexpected fallback pause event: %+v ok=%v", event, ok)
		}
		if event.Playback.PositionSec <= 20 || event.Playback.PositionSec > 21 {
			t.Fatalf("fallback position = %.3f, want just past 20", event.Playback.PositionSec)
		}
	})

	t.Run("unknown event type is rejected", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		event, ok := hub.applyPlaybackEvent(client, "warp", 10, nil, watchRoomStreamSpan{})
		if ok || event != nil {
			t.Fatalf("expected unknown event to be rejected, got %+v ok=%v", event, ok)
		}
	})

	t.Run("unknown room is rejected", func(t *testing.T) {
		hub := NewWatchRoomHub()
		stranger := newWatchRoomClient(nil, 404, userSummary{ID: 1})
		event, ok := hub.applyPlaybackEvent(stranger, "play", 10, nil, watchRoomStreamSpan{})
		if ok || event != nil {
			t.Fatalf("expected unknown room to be rejected, got %+v ok=%v", event, ok)
		}
	})

	// revokeMembers closes a socket before its read loop ends; a command read
	// in between must not move the room for the members still in it.
	t.Run("a closed or unregistered sender changes nothing", func(t *testing.T) {
		hub, client := newHubWithSession(1)
		other := newWatchRoomClient(nil, 1, userSummary{ID: 2})
		event, ok := hub.applyPlaybackEvent(other, "play", 10, nil, watchRoomStreamSpan{})
		if ok || event != nil {
			t.Fatalf("an unregistered sender changed playback: %+v ok=%v", event, ok)
		}

		hub.revokeMembers(1, []int64{1})
		event, ok = hub.applyPlaybackEvent(client, "play", 10, nil, watchRoomStreamSpan{})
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

	// Shutdown waits for open sockets through this wait group.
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
	// Shutdown and the test harness both shut the hub down, so a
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
