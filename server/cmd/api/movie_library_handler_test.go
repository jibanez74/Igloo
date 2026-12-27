package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
)

func listedMovieTitles(t *testing.T, handler http.Handler, target string) []string {
	t.Helper()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("%s status = %d: %s", target, response.Code, response.Body.String())
	}
	var body struct {
		Data struct {
			Movies []struct {
				Title string `json:"title"`
			} `json:"movies"`
		} `json:"data"`
	}
	err := json.Unmarshal(response.Body.Bytes(), &body)
	if err != nil {
		t.Fatalf("decode %s: %v", target, err)
	}
	titles := make([]string, 0, len(body.Data.Movies))
	for _, movie := range body.Data.Movies {
		titles = append(titles, movie.Title)
	}
	return titles
}

// Descending rows come from a separate query and are mapped onto the ascending
// row type.
func TestMovieLists_SortDescendingReversesTheAscendingOrder(t *testing.T) {
	app := setupSessionTestApp(t)
	ctx := context.Background()
	user := createTestUser(t, app, "Sorter", "sorter@example.com", false)

	movieIDs := make([]int64, 0, 3)
	for i, title := range []string{"beta", "Alpha", "gamma"} {
		movieIDs = append(movieIDs, createTestMovie(t, app, title, fmt.Sprintf("/movies/sort-%d.mkv", i)))
	}
	genreID := createMovieGenre(t, app, movieIDs[0], "Sorted Genre")
	playlistID := createMoviePlaylist(t, app, user.ID, movieIDs[0])
	for i, movieID := range movieIDs {
		if i > 0 {
			err := app.Queries.CreateMovieGenre(ctx, database.CreateMovieGenreParams{MovieID: movieID, GenreID: genreID})
			must.NoErr(t, err, "link genre")
			_, err = app.DB.Exec("INSERT INTO playlist_movies (playlist_id, movie_id, position, added_by) VALUES (?, ?, ?, ?)", playlistID, movieID, i+1, user.ID)
			must.NoErr(t, err, "add movie to playlist")
		}
		_, err := app.DB.Exec("INSERT INTO user_liked_movies (user_id, movie_id) VALUES (?, ?)", user.ID, movieID)
		must.NoErr(t, err, "like movie")
	}
	handler := authenticatedRouter(t, app, user.ID)

	routes := map[string]string{
		"library":  "/api/movies/library",
		"liked":    "/api/movies/liked",
		"genre":    fmt.Sprintf("/api/movies/genres/%d/movies", genreID),
		"playlist": fmt.Sprintf("/api/movies/playlists/%d/movies", playlistID),
	}
	for name, path := range routes {
		t.Run(name, func(t *testing.T) {
			ascending := listedMovieTitles(t, handler, path+"?sort=asc")
			descending := listedMovieTitles(t, handler, path+"?sort=desc")
			if len(ascending) != 3 {
				t.Fatalf("ascending titles = %v, want all three movies", ascending)
			}
			slices.Reverse(ascending)
			if !slices.Equal(descending, ascending) {
				t.Fatalf("descending titles = %v, want the ascending order reversed %v", descending, ascending)
			}
		})
	}
}

// The home billboard shows both when nothing is in progress.
func TestGetLatestMovies_CarriesBackdropAndOverview(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Viewer", "latest-billboard@example.com", false)
	withArt := createTestMovie(t, app, "With Art", "/movies/latest-with-art.mkv")
	bare := createTestMovie(t, app, "Bare", "/movies/latest-bare.mkv")
	_, err := app.DB.Exec(
		`UPDATE movies SET backdrop_path_source = '/latest-backdrop.jpg', overview = 'Newly added.' WHERE id = ?`,
		withArt,
	)
	must.NoErr(t, err)

	w := serveAs(t, app, user.ID, http.MethodGet, "/api/movies/latest", "")
	must.Status(t, w, http.StatusOK)
	var resp struct {
		Data struct {
			Movies []struct {
				ID           int64          `json:"id"`
				BackdropPath sql.NullString `json:"backdrop_path"`
				Overview     sql.NullString `json:"overview"`
			} `json:"movies"`
		} `json:"data"`
	}
	err = json.Unmarshal(w.Body.Bytes(), &resp)
	must.NoErr(t, err)

	byID := map[int64]int{}
	for index, movie := range resp.Data.Movies {
		byID[movie.ID] = index
	}
	got := resp.Data.Movies[byID[withArt]]
	if want := (sql.NullString{String: "/latest-backdrop.jpg", Valid: true}); got.BackdropPath != want {
		t.Errorf("backdrop = %+v, want %+v", got.BackdropPath, want)
	}
	if want := (sql.NullString{String: "Newly added.", Valid: true}); got.Overview != want {
		t.Errorf("overview = %+v, want %+v", got.Overview, want)
	}
	// A movie with neither still sends both keys, as nulls.
	if !strings.Contains(w.Body.String(), `"backdrop_path":{"String":"","Valid":false}`) {
		t.Errorf("a movie without a backdrop must send a null backdrop_path: %s", w.Body.String())
	}
	if none := resp.Data.Movies[byID[bare]]; none.BackdropPath.Valid {
		t.Errorf("bare movie backdrop = %+v, want null", none.BackdropPath)
	}
}

func TestGetLatestMovies_BreaksSameSecondTiesByNewestID(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Viewer", "latest-viewer@example.com", false)
	var ids []int64
	for i := range 3 {
		ids = append(ids, createTestMovie(t, app, fmt.Sprintf("Latest %d", i), fmt.Sprintf("/movies/latest-%d.mkv", i)))
	}
	_, err := app.DB.Exec(`UPDATE movies SET created_at = '2026-01-01 00:00:00'`)
	must.NoErr(t, err)

	w := serveAs(t, app, user.ID, http.MethodGet, "/api/movies/latest", "")
	must.Status(t, w, http.StatusOK)
	var resp struct {
		Data struct {
			Movies []struct {
				ID int64 `json:"id"`
			} `json:"movies"`
		} `json:"data"`
	}
	err = json.Unmarshal(w.Body.Bytes(), &resp)
	must.NoErr(t, err)
	got := make([]int64, 0, len(resp.Data.Movies))
	for _, movie := range resp.Data.Movies {
		got = append(got, movie.ID)
	}
	want := []int64{ids[2], ids[1], ids[0]}
	if !slices.Equal(got, want) {
		t.Fatalf("latest ids = %v, want %v", got, want)
	}
}

func TestToggleLikeMovie_HTTPPersistsLikeAndUnlike(t *testing.T) {
	app := setupSessionTestApp(t)

	userID, movieID := createTestUserAndMovie(t, app)

	handler := authenticatedRouter(t, app, userID)

	postLike := func(t *testing.T) bool {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/movies/%d/like", movieID), nil)
		w := serveOpenAPIExchange(t, handler, "toggleLikeMovie", req, http.StatusOK)

		var resp struct {
			Error bool `json:"error"`
			Data  struct {
				MovieID int64 `json:"movie_id"`
				IsLiked bool  `json:"is_liked"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if resp.Error {
			t.Fatalf("expected success response, got %s", w.Body.String())
		}
		if resp.Data.MovieID != movieID {
			t.Fatalf("movie_id=%d, want %d", resp.Data.MovieID, movieID)
		}

		return resp.Data.IsLiked
	}

	if isLiked := postLike(t); !isLiked {
		t.Fatal("first like toggle returned is_liked=false, want true")
	}
	statusReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/movies/%d/like-status", movieID), nil)
	serveOpenAPIExchange(t, handler, "getMovieLikeStatus", statusReq, http.StatusOK)
	persistedLike, err := app.Queries.IsMovieLiked(context.Background(), database.IsMovieLikedParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "IsMovieLiked after like")
	if !persistedLike {
		t.Fatal("expected liked row after first toggle")
	}

	if isLiked := postLike(t); isLiked {
		t.Fatal("second like toggle returned is_liked=true, want false")
	}
	persistedLike, err = app.Queries.IsMovieLiked(context.Background(), database.IsMovieLikedParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "IsMovieLiked after unlike")
	if persistedLike {
		t.Fatal("expected liked row to be removed after second toggle")
	}
}
