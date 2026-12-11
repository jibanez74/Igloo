package main

import (
	"encoding/json"
	"fmt"
	"igloo/cmd/internal/must"
	"net/http"
	"slices"
	"strconv"
	"testing"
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

// A reorder that leaves tracks out ties their positions with listed ones; the
// listing breaks those ties by the order the tracks were added.
func TestReorderPlaylistTracks_PartialListKeepsTiesInAddedOrder(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	musicianID := createTestMusician(t, app, "Tie Artist")
	albumID := createTestAlbum(t, app, "Tie Album", "Tie Artist")
	second := createTestTrack(t, app, "Tie Two", "/music/tie-2.flac", albumID, musicianID)
	third := createTestTrack(t, app, "Tie Three", "/music/tie-3.flac", albumID, musicianID)
	playlistPath := "/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10)

	w := serveAs(t, app, fixtures.owner.ID, http.MethodPost, playlistPath+"/tracks",
		fmt.Sprintf(`{"track_ids":[%d,%d,%d]}`, fixtures.trackID, second, third))
	must.Status(t, w, http.StatusOK)

	// third moves to position 0, which the first track still holds.
	w = serveAs(t, app, fixtures.owner.ID, http.MethodPut, playlistPath+"/tracks/reorder", fmt.Sprintf(`{"track_ids":[%d]}`, third))
	must.Status(t, w, http.StatusOK)
	want := []int64{fixtures.trackID, third, second}
	if got := playlistTrackIDs(t, app, fixtures.owner.ID, fixtures.trackPlaylist.ID); !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}
