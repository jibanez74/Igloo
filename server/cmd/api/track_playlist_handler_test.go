package main

import (
	"context"
	"encoding/json"
	"fmt"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAddTracksToPlaylist_SkipsUnknownIDs(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	handler := authenticatedRouter(t, app, fixtures.owner.ID)
	tracksPath := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10) + "/tracks"

	body := fmt.Sprintf(`{"track_ids":[%d,999999,%d]}`, fixtures.trackID, fixtures.trackID)
	added := serveOpenAPIExchange(t, handler, "addTracksToPlaylist", newOpenAPIJSONRequest(http.MethodPost, tracksPath, body), http.StatusOK)
	var addResponse struct {
		Data struct {
			Added   int `json:"added"`
			Skipped int `json:"skipped"`
		} `json:"data"`
	}
	err := json.Unmarshal(added.Body.Bytes(), &addResponse)
	must.NoErr(t, err, "decode add response")
	if addResponse.Data.Added != 1 || addResponse.Data.Skipped != 2 {
		t.Fatalf("added/skipped = %d/%d, want 1/2 (the unknown id and the repeat are skipped)", addResponse.Data.Added, addResponse.Data.Skipped)
	}
}

func TestReorderPlaylistTracks_AppliesTheRequestedOrderForEditors(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	musicianID := createTestMusician(t, app, "Reorder Artist")
	albumID := createTestAlbum(t, app, "Reorder Album", "Reorder Artist")
	second := createTestTrack(t, app, "Reorder Two", "/music/reorder-2.flac", albumID, musicianID)
	third := createTestTrack(t, app, "Reorder Three", "/music/reorder-3.flac", albumID, musicianID)
	playlistPath := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10)

	w := serveAs(t, app, fixtures.owner.ID, http.MethodPost, playlistPath+"/tracks",
		fmt.Sprintf(`{"track_ids":[%d,%d,%d]}`, fixtures.trackID, second, third))
	must.Status(t, w, http.StatusOK)
	if got := playlistTrackIDs(t, app, fixtures.owner.ID, fixtures.trackPlaylist.ID); !slices.Equal(got, []int64{fixtures.trackID, second, third}) {
		t.Fatalf("initial order = %v, want insertion order", got)
	}

	reordered := fmt.Sprintf(`{"track_ids":[%d,%d,%d]}`, third, fixtures.trackID, second)
	w = serveAs(t, app, fixtures.viewer.ID, http.MethodPut, playlistPath+"/tracks/reorder", reordered)
	must.Status(t, w, http.StatusForbidden)
	w = serveAs(t, app, fixtures.editor.ID, http.MethodPut, playlistPath+"/tracks/reorder", reordered)
	must.Status(t, w, http.StatusOK)
	if got := playlistTrackIDs(t, app, fixtures.owner.ID, fixtures.trackPlaylist.ID); !slices.Equal(got, []int64{third, fixtures.trackID, second}) {
		t.Fatalf("order after reorder = %v, want %v", got, []int64{third, fixtures.trackID, second})
	}
}

// A drag in a list the server has since added to sends only the tracks it knew.
func TestReorderPlaylistTracks_TracksLeftOutFollowTheListedOnes(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	musicianID := createTestMusician(t, app, "Partial Artist")
	albumID := createTestAlbum(t, app, "Partial Album", "Partial Artist")
	playlistPath := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10)
	tracks := []int64{fixtures.trackID}
	for i := 2; i <= 5; i++ {
		tracks = append(tracks, createTestTrack(t, app, fmt.Sprintf("Partial %d", i), fmt.Sprintf("/music/partial-%d.flac", i), albumID, musicianID))
	}
	first, second, third, fourth, fifth := tracks[0], tracks[1], tracks[2], tracks[3], tracks[4]
	w := serveAs(t, app, fixtures.owner.ID, http.MethodPost, playlistPath+"/tracks",
		fmt.Sprintf(`{"track_ids":[%d,%d,%d,%d,%d]}`, first, second, third, fourth, fifth))
	must.Status(t, w, http.StatusOK)

	const unknownID = 987654
	steps := []struct{ listed, want []int64 }{
		{[]int64{third}, []int64{third, first, second, fourth, fifth}},
		{[]int64{fifth, first}, []int64{fifth, first, third, second, fourth}},
		{[]int64{fourth, unknownID, second}, []int64{fourth, second, fifth, first, third}},
	}
	for _, step := range steps {
		body, err := json.Marshal(ReorderTracksRequest{TrackIds: step.listed})
		must.NoErr(t, err)
		w = serveAs(t, app, fixtures.owner.ID, http.MethodPut, playlistPath+"/tracks/reorder", string(body))
		must.Status(t, w, http.StatusOK)
		got := playlistTrackIDs(t, app, fixtures.owner.ID, fixtures.trackPlaylist.ID)
		if !slices.Equal(got, step.want) {
			t.Fatalf("order after listing %v = %v, want %v", step.listed, got, step.want)
		}
	}
}

func TestReorderPlaylistTracks_RejectsARepeatedTrack(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	musicianID := createTestMusician(t, app, "Repeat Artist")
	albumID := createTestAlbum(t, app, "Repeat Album", "Repeat Artist")
	second := createTestTrack(t, app, "Repeat Two", "/music/repeat-2.flac", albumID, musicianID)
	playlistPath := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10)
	w := serveAs(t, app, fixtures.owner.ID, http.MethodPost, playlistPath+"/tracks",
		fmt.Sprintf(`{"track_ids":[%d,%d]}`, fixtures.trackID, second))
	must.Status(t, w, http.StatusOK)

	repeated := fmt.Sprintf(`{"track_ids":[%d,%d,%d]}`, second, fixtures.trackID, second)
	var body any
	err := json.Unmarshal([]byte(repeated), &body)
	must.NoErr(t, err)
	document, _ := loadOpenAPIContract(t)
	err = document.Components.Schemas["ReorderTracksRequest"].Value.VisitJSON(body)
	if err == nil {
		t.Fatal("the contract accepts a repeated id")
	}

	w = serveAs(t, app, fixtures.owner.ID, http.MethodPut, playlistPath+"/tracks/reorder", repeated)
	must.Status(t, w, http.StatusBadRequest)
	got := playlistTrackIDs(t, app, fixtures.owner.ID, fixtures.trackPlaylist.ID)
	if !slices.Equal(got, []int64{fixtures.trackID, second}) {
		t.Fatalf("order after a refused reorder = %v, want it unchanged", got)
	}
}

type playlistTracksPage struct {
	Tracks []struct {
		ID int64 `json:"id"`
	} `json:"tracks"`
	Total     int64  `json:"total"`
	UpdatedAt string `json:"updated_at"`
	HasMore   bool   `json:"has_more"`
}

func decodePlaylistTracksPage(t *testing.T, w *httptest.ResponseRecorder) playlistTracksPage {
	t.Helper()

	var body struct {
		Data playlistTracksPage `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &body)
	must.NoErr(t, err, "decode tracks page")
	return body.Data
}

// A client tells from updated_at and total that its earlier pages are outdated.
func TestGetPlaylistTracks_PagesShowAnEditBetweenThem(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	musicianID := createTestMusician(t, app, "Paged Artist")
	albumID := createTestAlbum(t, app, "Paged Album", "Paged Artist")
	second := createTestTrack(t, app, "Paged Two", "/music/paged-2.flac", albumID, musicianID)
	third := createTestTrack(t, app, "Paged Three", "/music/paged-3.flac", albumID, musicianID)
	playlistPath := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10)
	handler := authenticatedRouter(t, app, fixtures.viewer.ID)
	fetch := func(query string) playlistTracksPage {
		req := httptest.NewRequest(http.MethodGet, playlistPath+"/tracks"+query, nil)
		return decodePlaylistTracksPage(t, serveOpenAPIExchange(t, handler, "getPlaylistTracks", req, http.StatusOK))
	}
	edit := func(method, path, body string) {
		time.Sleep(2 * time.Millisecond)
		w := serveAs(t, app, fixtures.editor.ID, method, playlistPath+path, body)
		must.Status(t, w, http.StatusOK)
	}
	edit(http.MethodPost, "/tracks", fmt.Sprintf(`{"track_ids":[%d,%d,%d]}`, fixtures.trackID, second, third))

	firstPage := fetch("?limit=1")
	lastPage := fetch("?limit=2&offset=1")
	must.Eq(t, "updated_at without an edit", lastPage.UpdatedAt, firstPage.UpdatedAt)
	must.Eq(t, "total", lastPage.Total, int64(3))
	must.Eq(t, "first page has_more", firstPage.HasMore, true)
	must.Eq(t, "last page has_more", lastPage.HasMore, false)

	edit(http.MethodPut, "/tracks/reorder", fmt.Sprintf(`{"track_ids":[%d]}`, third))
	afterReorder := fetch("?offset=1")
	if afterReorder.UpdatedAt <= lastPage.UpdatedAt {
		t.Fatalf("updated_at after a reorder in the same second = %q, want it after %q", afterReorder.UpdatedAt, lastPage.UpdatedAt)
	}

	execOrFatal(t, app, "DELETE FROM tracks WHERE id = ?", second)
	afterDelete := fetch("?offset=1")
	must.Eq(t, "total after a library deletion", afterDelete.Total, int64(2))
}

// Rows read outside the revision's snapshot would pass for the wrong revision.
func TestGetPlaylistTracks_RowsMatchTheirRevision(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	musicianID := createTestMusician(t, app, "Snapshot Artist")
	albumID := createTestAlbum(t, app, "Snapshot Album", "Snapshot Artist")
	second := createTestTrack(t, app, "Snapshot Two", "/music/snapshot-2.flac", albumID, musicianID)
	playlistPath := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10)
	w := serveAs(t, app, fixtures.owner.ID, http.MethodPost, playlistPath+"/tracks",
		fmt.Sprintf(`{"track_ids":[%d,%d]}`, fixtures.trackID, second))
	must.Status(t, w, http.StatusOK)

	var firstTracks sync.Map
	var revisionsSeen atomic.Int64
	var readers sync.WaitGroup
	stop := make(chan struct{})
	defer func() {
		close(stop)
		readers.Wait()
	}()
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				page := decodePlaylistTracksPage(t, serveAs(t, app, fixtures.viewer.ID, http.MethodGet, playlistPath+"/tracks", ""))
				if len(page.Tracks) != 2 {
					t.Errorf("a page during the edits has %d tracks, want 2", len(page.Tracks))
					return
				}
				known, seen := firstTracks.LoadOrStore(page.UpdatedAt, page.Tracks[0].ID)
				if !seen {
					revisionsSeen.Add(1)
				}
				if seen && known != page.Tracks[0].ID {
					t.Errorf("revision %s starts with track %d and with track %d", page.UpdatedAt, known, page.Tracks[0].ID)
					return
				}
			}
		})
	}

	// Edits go on for as long as the readers need, however slow the machine.
	const wantRevisions = 100
	deadline := time.Now().Add(time.Minute)
	for i := 0; revisionsSeen.Load() < wantRevisions && !t.Failed(); i++ {
		if time.Now().After(deadline) {
			t.Fatalf("the readers saw %d of %d revisions within a minute and %d edits", revisionsSeen.Load(), wantRevisions, i)
		}
		// Past the last edit's millisecond, or two revisions would share a stamp.
		time.Sleep(2 * time.Millisecond)
		first := []int64{fixtures.trackID, second}[i%2]
		w = serveAs(t, app, fixtures.editor.ID, http.MethodPut, playlistPath+"/tracks/reorder",
			fmt.Sprintf(`{"track_ids":[%d]}`, first))
		must.Status(t, w, http.StatusOK)
	}
}

// The web client aborts page reads all the time, and a transaction on the
// request's context would cost the server its only connection each time. The
// temporary view stands in front of the table and never ends, so every abort
// lands inside the transaction; it is gone when its connection is.
func TestGetPlaylistTracks_AbortedReadKeepsTheConnection(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	path := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10) + "/tracks"
	handler := authenticatedRouter(t, app, fixtures.owner.ID)
	execOrFatal(t, app, `CREATE TEMP VIEW playlist_tracks AS
		WITH RECURSIVE endless (n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM endless)
		SELECT n AS id, `+strconv.FormatInt(fixtures.trackPlaylist.ID, 10)+` AS playlist_id FROM endless`)

	for range 10 {
		ctx, cancel := context.WithCancel(t.Context())
		answered := make(chan int, 1)
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx))
			answered <- w.Code
		}()

		// Only the endless query holds the connection this long.
		deadline := time.Now().Add(10 * time.Second)
		for held := 0; held < 20; held++ {
			if app.DB.Stats().InUse == 0 {
				held = -1
			}
			if time.Now().After(deadline) {
				cancel()
				t.Fatalf("the read never held the connection (status %d)", <-answered)
			}
			time.Sleep(time.Millisecond)
		}
		cancel()
		must.Eq(t, "status of the aborted read", <-answered, http.StatusInternalServerError)

		var views int
		err := app.DB.QueryRow("SELECT COUNT(*) FROM temp.sqlite_schema WHERE name = 'playlist_tracks'").Scan(&views)
		must.NoErr(t, err)
		must.Eq(t, "the temporary view on the connection", views, 1)
	}
}
