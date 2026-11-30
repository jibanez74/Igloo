package artwork

import (
	"context"
	"database/sql"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner/scannertest"
)

// A copy is published only into the folder the row names now: a Spotify
// match found while a download under the MusicBrainz id ran moves the row's
// folder, and the download's write is refused.
func TestSetArtworkAcceptsOnlyTheFolderTheRowNamesNow(t *testing.T) {
	db, q := scannertest.OpenDB(t, ":memory:?_foreign_keys=on")
	ctx := context.Background()
	group, artist, source := "9796da06-2d59-3176-8598-2105f31ee54a", "cc2c9c3c-b7bc-4b8b-84d8-4fbd8779e493", "https://img.example/a.jpg"
	_, err := db.Exec(`INSERT INTO albums (id, title, sort_title, spotify_id, musicbrainz_release_group_id, cover_source) VALUES (1, 'A', 'a', 'spotifyAlbum1', ?, ?)`, group, source)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO musicians (id, name, sort_name, spotify_id, musicbrainz_id, thumb_source, fanart_source) VALUES (1, 'M', 'm', 'spotifyArtist1', ?, ?, ?)`, artist, source, source)
	if err != nil {
		t.Fatal(err)
	}
	value := sql.NullString{String: "/api/static/x.jpg?v=1", Valid: true}
	src := sql.NullString{String: source, Valid: true}

	for name, set := range map[string]func(key string) (int64, error){
		"album cover": func(key string) (int64, error) {
			return q.SetAlbumCoverArtwork(ctx, database.SetAlbumCoverArtworkParams{ID: 1, Value: value, Source: src, Key: key})
		},
		"musician photo": func(key string) (int64, error) {
			return q.SetMusicianThumbArtwork(ctx, database.SetMusicianThumbArtworkParams{ID: 1, Value: value, Source: src, Key: key})
		},
		"musician background": func(key string) (int64, error) {
			return q.SetMusicianFanartArtwork(ctx, database.SetMusicianFanartArtworkParams{ID: 1, Value: value, Source: src, Key: key})
		},
	} {
		stale := group
		if name != "album cover" {
			stale = artist
		}
		rows, err := set(stale)
		if err != nil || rows != 0 {
			t.Fatalf("%s: the superseded MusicBrainz folder wrote %d rows, err %v", name, rows, err)
		}
		current := "spotifyAlbum1"
		if name != "album cover" {
			current = "spotifyArtist1"
		}
		rows, err = set(current)
		if err != nil || rows != 1 {
			t.Fatalf("%s: the current Spotify folder wrote %d rows, err %v", name, rows, err)
		}
	}
}

// An empty provider ID names no folder (providerKey), so the guard falls back
// to the next ID as albumImages and musicianImages do: the copy they saved
// under that ID is recorded rather than refused.
func TestSetArtworkSkipsAnEmptyProviderID(t *testing.T) {
	db, q := scannertest.OpenDB(t, ":memory:?_foreign_keys=on")
	ctx := context.Background()
	artist, source := "cc2c9c3c-b7bc-4b8b-84d8-4fbd8779e493", "https://img.example/a.jpg"
	_, err := db.Exec(`INSERT INTO albums (id, title, sort_title, spotify_id, apple_id, cover_source) VALUES (1, 'A', 'a', '', 1440833098, ?)`, source)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO musicians (id, name, sort_name, spotify_id, musicbrainz_id, thumb_source, fanart_source) VALUES (1, 'M', 'm', '', ?, ?, ?)`, artist, source, source)
	if err != nil {
		t.Fatal(err)
	}
	value := sql.NullString{String: "/api/static/x.jpg?v=1", Valid: true}
	src := sql.NullString{String: source, Valid: true}

	for name, set := range map[string]func() (int64, error){
		"album cover": func() (int64, error) {
			return q.SetAlbumCoverArtwork(ctx, database.SetAlbumCoverArtworkParams{ID: 1, Value: value, Source: src, Key: "1440833098"})
		},
		"musician photo": func() (int64, error) {
			return q.SetMusicianThumbArtwork(ctx, database.SetMusicianThumbArtworkParams{ID: 1, Value: value, Source: src, Key: artist})
		},
		"musician background": func() (int64, error) {
			return q.SetMusicianFanartArtwork(ctx, database.SetMusicianFanartArtworkParams{ID: 1, Value: value, Source: src, Key: artist})
		},
	} {
		rows, err := set()
		if err != nil || rows != 1 {
			t.Fatalf("%s: the fallback folder wrote %d rows, err %v", name, rows, err)
		}
	}
}

// A copy goes back to its source only when the row's folder changes: an ID
// below the one that names the folder, such as a release group found for an
// album Spotify names, leaves the copy where it is.
func TestKeyTriggersRevertOnlyWhenTheFolderChanges(t *testing.T) {
	db, _ := scannertest.OpenDB(t, ":memory:?_foreign_keys=on")
	group, artist, source, copied := "9796da06-2d59-3176-8598-2105f31ee54a", "cc2c9c3c-b7bc-4b8b-84d8-4fbd8779e493", "https://img.example/a.jpg", "/api/static/x.jpg?v=1"
	for _, stmt := range []string{
		`INSERT INTO albums (id, title, sort_title, spotify_id, cover_source) VALUES (1, 'A', 'a', 'spotifyAlbum1', '` + source + `')`,
		`UPDATE albums SET cover = '` + copied + `' WHERE id = 1`,
		`INSERT INTO musicians (id, name, sort_name, spotify_id, thumb_source, fanart_source) VALUES (1, 'M', 'm', 'spotifyArtist1', '` + source + `', '` + source + `')`,
		`UPDATE musicians SET thumb = '` + copied + `', fanart = '` + copied + `' WHERE id = 1`,
		`UPDATE albums SET musicbrainz_release_group_id = '` + group + `' WHERE id = 1`,
		`UPDATE musicians SET musicbrainz_id = '` + artist + `' WHERE id = 1`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	read := func() (cover, thumb, fanart string) {
		t.Helper()
		err := db.QueryRow(`SELECT (SELECT cover FROM albums WHERE id = 1), thumb, fanart FROM musicians WHERE id = 1`).Scan(&cover, &thumb, &fanart)
		if err != nil {
			t.Fatal(err)
		}
		return cover, thumb, fanart
	}
	if cover, thumb, fanart := read(); cover != copied || thumb != copied || fanart != copied {
		t.Fatalf("after a MusicBrainz id: cover %q thumb %q fanart %q, want the copies kept", cover, thumb, fanart)
	}

	for _, stmt := range []string{
		`UPDATE albums SET spotify_id = NULL WHERE id = 1`,
		`UPDATE musicians SET spotify_id = NULL WHERE id = 1`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if cover, thumb, fanart := read(); cover != source || thumb != source || fanart != source {
		t.Fatalf("after the folder moved: cover %q thumb %q fanart %q, want the sources", cover, thumb, fanart)
	}
}
