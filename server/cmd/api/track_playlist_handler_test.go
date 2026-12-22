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
