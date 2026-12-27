package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestToggleLikeTrack_HTTPPersistsLikeAndUnlike(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Listener", "listener@example.com", false)
	musicianID := createTestMusician(t, app, "Like Artist")
	albumID := createTestAlbum(t, app, "Like Album", "Like Artist")
	trackID := createTestTrack(t, app, "Like Track", "/music/like-track.flac", albumID, musicianID)
	handler := authenticatedRouter(t, app, user.ID)

	toggle := func(t *testing.T) bool {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/music/tracks/%d/like", trackID), nil)
		w := serveOpenAPIExchange(t, handler, "toggleLikeTrack", req, http.StatusOK)
		var resp struct {
			Data struct {
				TrackID int64 `json:"track_id"`
				IsLiked bool  `json:"is_liked"`
			} `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &resp)
		must.NoErr(t, err, "decode response")
		must.Eq(t, "track_id", resp.Data.TrackID, trackID)
		return resp.Data.IsLiked
	}
	liked := func(t *testing.T) bool {
		t.Helper()
		ids, err := app.Queries.GetLikedTrackIDsByUserID(context.Background(), user.ID)
		must.NoErr(t, err, "GetLikedTrackIDsByUserID")
		return slices.Contains(ids, trackID)
	}

	if !toggle(t) || !liked(t) {
		t.Fatal("first toggle did not like the track")
	}
	if toggle(t) || liked(t) {
		t.Fatal("second toggle did not remove the like")
	}

	for name, target := range map[string]string{
		"non-numeric id": "/api/music/tracks/abc/like",
		"negative id":    "/api/music/tracks/-1/like",
		"unknown track":  "/api/music/tracks/999999/like",
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, target, nil))
			wantStatus, wantMessage := http.StatusBadRequest, invalidTrackIDMessage
			if name == "unknown track" {
				wantStatus, wantMessage = http.StatusNotFound, trackNotFoundMessage
			}
			if w.Code != wantStatus {
				t.Fatalf("status = %d, want %d: %s", w.Code, wantStatus, w.Body.String())
			}
			var resp helpers.JSONResponse
			err := json.Unmarshal(w.Body.Bytes(), &resp)
			if err != nil || !resp.Error || resp.Message != wantMessage {
				t.Fatalf("response = %s (%v), want %q", w.Body.String(), err, wantMessage)
			}
		})
	}
}

// has_more used to be offset+limit < total, which overflows to a negative
// number at the largest offset the parser accepts and reported more rows for
// an empty library.
func TestGetTracksAlphabetical_HasMore(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Listener", "listener@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	type tracksPage struct {
		Data struct {
			Tracks  []json.RawMessage `json:"tracks"`
			Total   int64             `json:"total"`
			Offset  int64             `json:"offset"`
			HasMore bool              `json:"has_more"`
		} `json:"data"`
	}
	fetch := func(t *testing.T, query string) tracksPage {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/music/tracks?"+query, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		assertOpenAPIExchange(t, "getTracksAlphabetical", req, w)
		must.Status(t, w, http.StatusOK)
		var page tracksPage
		err := json.Unmarshal(w.Body.Bytes(), &page)
		must.NoErr(t, err)
		return page
	}

	maxOffset := fmt.Sprint(int64(math.MaxInt64))

	empty := fetch(t, "offset="+maxOffset)
	if empty.Data.Total != 0 || len(empty.Data.Tracks) != 0 || empty.Data.HasMore {
		t.Fatalf("empty library at the maximum offset = %+v, want no rows and has_more false", empty.Data)
	}

	seedShuffleTracks(t, app, 3)

	tests := []struct {
		offset      string
		wantTracks  int
		wantHasMore bool
	}{
		{"0", 2, true},
		{"1", 2, false},
		{"2", 1, false},
		{"3", 0, false},
		{"4", 0, false},
		{maxOffset, 0, false},
	}
	for _, tc := range tests {
		t.Run("offset="+tc.offset, func(t *testing.T) {
			page := fetch(t, "limit=2&offset="+tc.offset)
			if page.Data.Total != 3 {
				t.Fatalf("total = %d, want 3", page.Data.Total)
			}
			if len(page.Data.Tracks) != tc.wantTracks || page.Data.HasMore != tc.wantHasMore {
				t.Fatalf("tracks = %d, has_more = %v; want %d and %v", len(page.Data.Tracks), page.Data.HasMore, tc.wantTracks, tc.wantHasMore)
			}
		})
	}
}

// scanBetweenTrackReads runs scan before the second statement that reads tracks.
type scanBetweenTrackReads struct {
	database.DBTX
	scan  func()
	reads int
}

func (db *scanBetweenTrackReads) before(query string) {
	readsTracks := strings.HasPrefix(query, "-- name: GetTracks")
	if !readsTracks {
		return
	}
	db.reads++
	if db.reads == 2 {
		db.scan()
	}
}

func (db *scanBetweenTrackReads) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	db.before(query)
	return db.DBTX.QueryContext(ctx, query, args...)
}

func (db *scanBetweenTrackReads) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	db.before(query)
	return db.DBTX.QueryRowContext(ctx, query, args...)
}

// A list paged by offset ended where a scan had just added tracks.
func TestGetTracksAlphabetical_OffsetPageCountsWhatAScanChangedMeanwhile(t *testing.T) {
	for _, tt := range []struct {
		name          string
		before        []string
		offset        string
		scan          func(app *Application, add func(string) int64)
		wantTracks    int
		wantTotal     int64
		wantMoreAfter bool
	}{
		{"tracks added after a full page", []string{"A", "B"}, "0", func(_ *Application, add func(string) int64) { add("C") }, 2, 3, true},
		{"the page filled", []string{"A"}, "0", func(_ *Application, add func(string) int64) { add("B") }, 2, 2, false},
		{"tracks added where the list ended", []string{"A"}, "1", func(_ *Application, add func(string) int64) { add("B") }, 1, 2, false},
		{"the rest deleted", []string{"A", "B", "C"}, "0", func(app *Application, _ func(string) int64) {
			execOrFatal(t, app, "DELETE FROM tracks WHERE title = 'C'")
		}, 2, 3, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app, fetch, add := tracksPager(t)
			for _, title := range tt.before {
				add(title)
			}
			queries := app.Queries
			app.Queries = database.New(&scanBetweenTrackReads{DBTX: app.DB, scan: func() {
				app.Queries = queries
				tt.scan(app, add)
			}})

			page := fetch(url.Values{"limit": {"2"}, "offset": {tt.offset}})
			must.Eq(t, "tracks", len(page.Tracks), tt.wantTracks)
			must.Eq(t, "total", page.Total, tt.wantTotal)
			must.Eq(t, "has_more", page.HasMore, tt.wantMoreAfter)
		})
	}
}

type tracksCursorPage struct {
	Tracks []struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
	} `json:"tracks"`
	Total      int64   `json:"total"`
	Offset     int64   `json:"offset"`
	HasMore    bool    `json:"has_more"`
	NextCursor *string `json:"next_cursor"`
}

func (p tracksCursorPage) ids() []int64 {
	ids := make([]int64, len(p.Tracks))
	for i, track := range p.Tracks {
		ids[i] = track.ID
	}
	return ids
}

// tracksPager returns a library's own way in: fetch reads one page, add stores
// a track and returns its id.
func tracksPager(t *testing.T) (app *Application, fetch func(url.Values) tracksCursorPage, add func(title string) int64) {
	t.Helper()

	app = setupSessionTestApp(t)
	user := createTestUser(t, app, "Listener", "listener@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)
	musicianID := createTestMusician(t, app, "Artist")
	albumID := createTestAlbum(t, app, "Album", "Artist")

	fetch = func(query url.Values) tracksCursorPage {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/music/tracks?"+query.Encode(), nil)
		w := serveOpenAPIExchange(t, handler, "getTracksAlphabetical", req, http.StatusOK)
		var body struct {
			Data tracksCursorPage `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &body)
		must.NoErr(t, err, "decode response")
		return body.Data
	}
	added := 0
	add = func(title string) int64 {
		t.Helper()
		added++
		return createTestTrack(t, app, title, fmt.Sprintf("/music/%d.flac", added), albumID, musicianID)
	}
	return app, fetch, add
}

// One track a page puts every track at a page's end, so each kind of title is
// a cursor once.
func TestGetTracksAlphabetical_CursorFollowsTheOffsetOrder(t *testing.T) {
	_, fetch, add := tracksPager(t)

	ordered := []string{
		"", "(live)", "1999", "7:30", "[untitled]", "_", "`tick", "{brace",
		// \xc9 and \xe9 are no UTF-8, as a file name can have them; JSON shows
		// them as U+FFFD.
		"\u00c9lan", "\u00e9t\u00e9", "\xc9lan", "\u65e5\u672c", "\xe9t\xe9",
		"a", "A", "Alpha", "alpha", "ALPHA", "Alpha 2", "B\u00e9b\u00e9", "B\xe9b\xe9",
		"Intro", "Intro", "Intro", "Z", "z\u00e9",
	}
	// Last to first, so only the id can put ties in id order.
	for _, title := range slices.Backward(ordered) {
		add(title)
	}

	all := fetch(url.Values{"limit": {"100"}, "offset": {"0"}})
	must.Eq(t, "tracks by offset", len(all.Tracks), len(ordered))
	for i, track := range all.Tracks {
		want := strings.ToValidUTF8(ordered[i], "\uFFFD")
		if !strings.EqualFold(track.Title, want) {
			t.Errorf("track %d by offset = %q, want %q", i, track.Title, want)
		}
		tied := i > 0 && strings.EqualFold(track.Title, all.Tracks[i-1].Title)
		if tied && track.ID < all.Tracks[i-1].ID {
			t.Errorf("track %d, %q, comes after its tie %d", track.ID, track.Title, all.Tracks[i-1].ID)
		}
	}

	byOffset := fetch(url.Values{"limit": {"1"}, "offset": {"3"}})
	assertOrder(t, "page by offset", byOffset.ids(), all.ids()[3:4])
	if !byOffset.HasMore || byOffset.NextCursor != nil {
		t.Errorf("page by offset: has_more %v, next_cursor %v; want more and no cursor", byOffset.HasMore, byOffset.NextCursor)
	}

	for _, limit := range []string{"1", "2", "5", "26", "100"} {
		t.Run("limit="+limit, func(t *testing.T) {
			var walked []int64
			after := ""
			for {
				page := fetch(url.Values{"limit": {limit}, "after": {after}, "offset": {"3"}})
				must.Eq(t, "total", page.Total, int64(len(ordered)))
				must.Eq(t, "offset", page.Offset, int64(0))
				must.Eq(t, "has a next_cursor", page.NextCursor != nil, page.HasMore)
				walked = append(walked, page.ids()...)
				if page.NextCursor == nil || len(walked) > len(ordered) {
					break
				}
				after = *page.NextCursor
			}
			assertOrder(t, "tracks by cursor", walked, all.ids())
		})
	}
}

func TestGetTracksAlphabetical_CursorKeepsItsPlaceWhileTheLibraryChanges(t *testing.T) {
	app, fetch, add := tracksPager(t)

	var ids []int64
	for i := range 6 {
		ids = append(ids, add(fmt.Sprintf("Track %d", i)))
	}

	first := fetch(url.Values{"limit": {"3"}, "after": {""}})
	assertOrder(t, "first page", first.ids(), ids[:3])

	// The cursor's own track goes too.
	execOrFatal(t, app, "DELETE FROM tracks WHERE id IN (?, ?)", ids[0], ids[2])
	add("Before")
	behind := add("Track 2 and a half")

	second := fetch(url.Values{"limit": {"3"}, "after": {*first.NextCursor}})
	assertOrder(t, "second page", second.ids(), []int64{behind, ids[3], ids[4]})
	must.Eq(t, "total", second.Total, int64(6))

	execOrFatal(t, app, "DELETE FROM tracks WHERE id = ?", ids[5])
	last := fetch(url.Values{"limit": {"3"}, "after": {*second.NextCursor}})
	if len(last.Tracks) != 0 || last.HasMore || last.NextCursor != nil {
		t.Errorf("page after the last track = %+v, want no rows and nothing after it", last)
	}
}

func TestGetTracksAlphabetical_KeepsALongTitleOutOfTheCursor(t *testing.T) {
	_, fetch, add := tracksPager(t)

	long := strings.Repeat("Long ", 1300)
	var ids []int64
	for _, title := range []string{"Intro", long + "1", long + "2", "Middle", long + "3", "Nocturne", "Outro"} {
		ids = append(ids, add(title))
	}
	// L comes before M, so the third long title moves up.
	ordered := []int64{ids[0], ids[1], ids[2], ids[4], ids[3], ids[5], ids[6]}

	first := fetch(url.Values{"limit": {"3"}, "after": {""}})
	assertOrder(t, "first page", first.ids(), ordered[:1])
	must.Eq(t, "has_more", first.HasMore, true)
	if len(*first.NextCursor) > 2000 {
		t.Errorf("the cursor has %d characters, want it to fit an address", len(*first.NextCursor))
	}

	// Pages of long titles only still move on.
	for _, limit := range []string{"1", "2", "3", "4", "5"} {
		t.Run("limit="+limit, func(t *testing.T) {
			var walked []int64
			after := ""
			for len(walked) <= len(ordered) {
				page := fetch(url.Values{"limit": {limit}, "after": {after}})
				walked = append(walked, page.ids()...)
				if page.NextCursor == nil {
					break
				}
				after = *page.NextCursor
			}
			assertOrder(t, "walked", walked, ordered)
		})
	}
}

func TestGetTracksAlphabetical_RejectsABadCursor(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Listener", "listener@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	encode := func(cursor string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(cursor))
	}
	for name, after := range map[string]string{
		"not base64":   "%25%25",
		"no id":        encode("Track"),
		"id only":      encode("1"),
		"id zero":      encode("0:Track"),
		"negative id":  encode("-1:Track"),
		"id too large": encode("9223372036854775808:Track"),
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/music/tracks?after="+after, nil)
			serveOpenAPIExchange(t, handler, "getTracksAlphabetical", req, http.StatusBadRequest)
		})
	}
}

func TestParseShuffleExcludeIDs(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		want   string
	}{
		{
			name:   "no parameter yields an empty array",
			values: nil,
			want:   "[]",
		},
		{
			name:   "repeated parameters",
			values: []string{"3", "7", "11"},
			want:   "[3,7,11]",
		},
		{
			name:   "comma separated values in one parameter",
			values: []string{"3,7,11"},
			want:   "[3,7,11]",
		},
		{
			name:   "surrounding whitespace and empty fields are ignored",
			values: []string{" 3 , ,7 ", ""},
			want:   "[3,7]",
		},
		{
			// An exclusion is an optimization. Rejecting the request over one
			// bad id would stop playback for no benefit.
			name:   "unparseable and non-positive ids are skipped, not rejected",
			values: []string{"abc", "0", "-4", "9"},
			want:   "[9]",
		},
		{
			name:   "duplicates are collapsed",
			values: []string{"5", "5", "5,5"},
			want:   "[5]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseShuffleExcludeIDs(tt.values)
			if got != tt.want {
				t.Errorf("parseShuffleExcludeIDs(%q) = %s, want %s", tt.values, got, tt.want)
			}
		})
	}
}

func TestParseShuffleExcludeIDsCapsTheList(t *testing.T) {
	values := make([]string, 0, maxShuffleExcludeIDs+50)
	for i := 1; i <= maxShuffleExcludeIDs+50; i++ {
		values = append(values, fmt.Sprintf("%d", i))
	}

	got := parseShuffleExcludeIDs(values)

	// Cheap structural check: the encoded array must hold exactly the cap.
	var count int
	for _, r := range got {
		if r == ',' {
			count++
		}
	}
	if count+1 != maxShuffleExcludeIDs {
		t.Fatalf("expected %d ids, got %d", maxShuffleExcludeIDs, count+1)
	}
}

// The accepted-id cap alone does not bound the work: skipped values never reach
// it, so a request made entirely of junk would be walked in full.
func TestParseShuffleExcludeIDsBoundsSkippedFields(t *testing.T) {
	junk := make([]string, 0, maxShuffleExcludeFields+100)
	for range maxShuffleExcludeFields + 100 {
		junk = append(junk, "abc")
	}

	// A real id parked past the field budget must not be reached — that is the
	// observable proof the walk stopped.
	junk = append(junk, "42")

	if got := parseShuffleExcludeIDs(junk); got != "[]" {
		t.Errorf("parseShuffleExcludeIDs(junk) = %s, want []", got)
	}

	// The same id inside the budget is still collected, so the bound is not
	// simply dropping everything.
	if got := parseShuffleExcludeIDs([]string{"42"}); got != "[42]" {
		t.Errorf("parseShuffleExcludeIDs([42]) = %s, want [42]", got)
	}
}

// One value holding many comma-separated fields is the same walk, so the budget
// has to apply inside a value as well as across them.
func TestParseShuffleExcludeIDsBoundsOneLongValue(t *testing.T) {
	fields := make([]string, 0, maxShuffleExcludeFields+100)
	for range maxShuffleExcludeFields + 100 {
		fields = append(fields, "abc")
	}
	fields = append(fields, "42")

	if got := parseShuffleExcludeIDs([]string{strings.Join(fields, ",")}); got != "[]" {
		t.Errorf("parseShuffleExcludeIDs(one long value) = %s, want []", got)
	}
}

func seedShuffleTracks(t *testing.T, app *Application, count int) {
	t.Helper()

	for i := 1; i <= count; i++ {
		_, err := app.DB.Exec(
			`INSERT INTO tracks (
				title, sort_title, file_path, file_name, container, mime_type,
				codec, size, track_index, duration, disc, channels,
				channel_layout, bit_rate, profile
			) VALUES (?, ?, ?, ?, 'flac', 'audio/flac', 'flac', 1, ?, 100, 1, '2', 'stereo', 900000, '')`,
			fmt.Sprintf("Song %d", i),
			fmt.Sprintf("song %d", i),
			fmt.Sprintf("/music/%d.flac", i),
			fmt.Sprintf("%d.flac", i),
			i,
		)
		if err != nil {
			t.Fatalf("failed to seed track %d: %v", i, err)
		}
	}
}

func TestGetRandomTracksWithoutExclusionsReturnsTheWholeLibrary(t *testing.T) {
	app := setupSessionTestApp(t)
	seedShuffleTracks(t, app, 5)

	// The empty case is the trap: an empty sqlc.slice renders as `NOT IN (NULL)`,
	// which is NULL rather than true and would silently return nothing. The
	// query uses json_each instead, so "[]" must exclude nothing at all.
	tracks, err := app.Queries.GetRandomTracks(context.Background(), database.GetRandomTracksParams{
		ExcludeIds: parseShuffleExcludeIDs(nil),
		RowLimit:   10,
	})
	must.NoErr(t, err, "GetRandomTracks failed")

	if len(tracks) != 5 {
		t.Fatalf("expected all 5 seeded tracks, got %d", len(tracks))
	}
}

func TestGetRandomTracksOmitsExcludedIDs(t *testing.T) {
	app := setupSessionTestApp(t)
	seedShuffleTracks(t, app, 20)

	excluded := map[int64]bool{}
	for i := int64(1); i <= 15; i++ {
		excluded[i] = true
	}

	tracks, err := app.Queries.GetRandomTracks(context.Background(), database.GetRandomTracksParams{
		ExcludeIds: parseShuffleExcludeIDs([]string{"1,2,3,4,5,6,7,8,9,10,11,12,13,14,15"}),
		RowLimit:   20,
	})
	must.NoErr(t, err, "GetRandomTracks failed")

	if len(tracks) != 5 {
		t.Fatalf("expected the 5 unexcluded tracks, got %d", len(tracks))
	}
	for _, track := range tracks {
		if excluded[track.ID] {
			t.Errorf("track %d was excluded but came back anyway", track.ID)
		}
	}
}

func TestGetRandomTracksReturnsNothingWhenEverythingIsExcluded(t *testing.T) {
	app := setupSessionTestApp(t)
	seedShuffleTracks(t, app, 3)

	// This is how the client learns the library is exhausted, so an empty
	// result here has to stay empty rather than fall back to the full table.
	tracks, err := app.Queries.GetRandomTracks(context.Background(), database.GetRandomTracksParams{
		ExcludeIds: parseShuffleExcludeIDs([]string{"1", "2", "3"}),
		RowLimit:   10,
	})
	must.NoErr(t, err, "GetRandomTracks failed")

	if len(tracks) != 0 {
		t.Fatalf("expected no tracks, got %d", len(tracks))
	}
}

func TestGetRandomTracksHonoursTheLimit(t *testing.T) {
	app := setupSessionTestApp(t)
	seedShuffleTracks(t, app, 30)

	tracks, err := app.Queries.GetRandomTracks(context.Background(), database.GetRandomTracksParams{
		ExcludeIds: parseShuffleExcludeIDs(nil),
		RowLimit:   7,
	})
	must.NoErr(t, err, "GetRandomTracks failed")

	if len(tracks) != 7 {
		t.Fatalf("expected 7 tracks, got %d", len(tracks))
	}
}

// The web player names a format it cannot play from the queued row's type, so
// every list a queue starts from carries it.
func TestTrackListsCarryTheStoredMimeType(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Listener", "listener@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	musicianID := createTestMusician(t, app, "Glacier Band")
	albumID := createTestAlbum(t, app, "Glacier Album", "Glacier Band")
	trackID := createTestTrack(t, app, "Glacier", "/music/glacier.aiff", albumID, musicianID)
	_, err := app.DB.Exec("UPDATE tracks SET mime_type = 'audio/aiff' WHERE id = ?", trackID)
	must.NoErr(t, err, "store AIFF type")
	err = app.Queries.LikeTrack(t.Context(), database.LikeTrackParams{UserID: user.ID, TrackID: trackID})
	must.NoErr(t, err, "like track")
	playlistID := createTrackPlaylistWithTrack(t, app, user.ID, trackID)
	seedTrackRelationships(t, app, trackID, musicianID, "ambient")

	paths := []struct{ path, listKey string }{
		{"/api/music/tracks", "tracks"},
		{"/api/music/tracks/shuffle", "tracks"},
		{"/api/music/tracks/liked", "tracks"},
		{fmt.Sprintf("/api/music/playlists/%d/tracks", playlistID), "tracks"},
		{fmt.Sprintf("/api/music/musicians/%d", musicianID), "tracks"},
		{"/api/search/tracks?q=glacier", "results"},
	}
	for _, tc := range paths {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			must.Status(t, w, http.StatusOK)

			var body struct {
				Data map[string]json.RawMessage `json:"data"`
			}
			must.NoErr(t, json.Unmarshal(w.Body.Bytes(), &body))
			var rows []struct {
				ID       int64  `json:"id"`
				MimeType string `json:"mime_type"`
			}
			must.NoErr(t, json.Unmarshal(body.Data[tc.listKey], &rows))
			if len(rows) != 1 || rows[0].ID != trackID || rows[0].MimeType != "audio/aiff" {
				t.Fatalf("rows = %+v, want track %d with audio/aiff", rows, trackID)
			}
		})
	}
}

// One 16-bit channel at 44.1 kHz, two samples.
const (
	testAIFF = "FORM\x00\x00\x00\x32AIFFCOMM\x00\x00\x00\x12\x00\x01\x00\x00\x00\x02\x00\x10\x40\x0e\xac\x44\x00\x00\x00\x00\x00\x00" +
		"SSND\x00\x00\x00\x0c\x00\x00\x00\x00\x00\x00\x00\x00\x01\x02\x03\x04"
	testAIFFAsWAV = "RIFF\x28\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x44\xac\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00" +
		"data\x04\x00\x00\x00\x02\x01\x04\x03"
)

// TestMediaResponsesConformToOpenAPI covers the delivery of the WAV form.
func TestStreamTrackFormat(t *testing.T) {
	app := setupTestApp(t)
	listener := createTestUser(t, app, "Listener", "listener@example.com", false)
	handler := authenticatedRouter(t, app, listener.ID)
	aiffID := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/aiff", []byte(testAIFF)).ID
	flacID := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/flac", []byte("fLaC")).ID

	etags := map[string]bool{}
	for _, tt := range []struct {
		name        string
		id          int64
		query       string
		status      int
		contentType string
		body        string
	}{
		{"as stored", aiffID, "", http.StatusOK, "audio/aiff", testAIFF},
		{"as WAV", aiffID, "?format=wav", http.StatusOK, "audio/wav", testAIFFAsWAV},
		{"another format as WAV", flacID, "?format=wav", http.StatusUnsupportedMediaType, "application/json", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/music/tracks/%d/stream%s", tt.id, tt.query), nil)
			w := serveOpenAPIExchange(t, handler, "streamTrack", r, tt.status)
			must.Eq(t, "content type", w.Header().Get("Content-Type"), tt.contentType)
			if tt.status == http.StatusOK {
				must.Eq(t, "body", w.Body.String(), tt.body)
				etags[w.Header().Get("ETag")] = true
			}
		})
	}
	must.Eq(t, "a validator for each form", len(etags), 2)

	unknown := httptest.NewRecorder()
	handler.ServeHTTP(unknown, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/music/tracks/%d/stream?format=mp3", aiffID), nil))
	must.Status(t, unknown, http.StatusBadRequest)
}

// The file delivery itself is covered for tracks by
// TestMediaResponsesConformToOpenAPI; only the missing-row path is unique here.
func TestStreamTrack_MissingTrackReturnsNotFound(t *testing.T) {
	app := setupTestApp(t)
	listener := createTestUser(t, app, "Listener", "listener@example.com", false)

	w := httptest.NewRecorder()
	authenticatedRouter(t, app, listener.ID).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/music/tracks/999999/stream", nil))

	must.Eq(t, "status", w.Code, http.StatusNotFound)
}
