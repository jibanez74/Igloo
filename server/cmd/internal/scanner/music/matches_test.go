package music

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner/scannertest"
)

func TestUnknownAlbumTypeIsStoredAsUnknown(t *testing.T) {
	f := newSpotifyFixture(t)
	album := testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false))
	album.AlbumType = "ep"
	f.spotify.add(album)
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.scan(t)

	var albumType sql.NullString
	err := f.s.tx.DB.QueryRow("SELECT album_type FROM albums WHERE spotify_id = 'album'").Scan(&albumType)
	if err != nil {
		t.Fatal(err)
	}
	if albumType.Valid {
		t.Fatalf("album_type = %#v, want NULL for a type the schema does not know", albumType)
	}
}

// One run counts a failure once, however often it saves it again; the next
// run counts again and starts the wait.
func TestSaveProviderOutcomeCountsOneFailurePerRun(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	musician, err := s.queries.UpsertMusician(ctx, database.UpsertMusicianParams{Name: "Flaky", SortName: "Flaky"})
	if err != nil {
		t.Fatal(err)
	}
	failed := &resolvedMatch{status: musicStatusFailed}
	read := func() (attempts int64, retryAfter sql.NullInt64) {
		t.Helper()
		err := s.tx.DB.QueryRow(`SELECT attempts, retry_after FROM music_provider_matches WHERE entity_type='musician' AND entity_id=?`, musician.ID).
			Scan(&attempts, &retryAfter)
		if err != nil {
			t.Fatal(err)
		}
		return attempts, retryAfter
	}

	first := newMusicScanContext(nil)
	for range 3 {
		err = saveProviderOutcome(ctx, s.queries, first.startedAt.UnixMilli(), musicProviderSpotify, musicEntityMusician, musician.ID, failed)
		if err != nil {
			t.Fatal(err)
		}
	}
	if attempts, retryAfter := read(); attempts != 1 || retryAfter.Valid {
		t.Fatalf("one scan's repeated saves: attempts=%d retry_after=%v, want 1 and none", attempts, retryAfter)
	}

	second := newMusicScanContext(nil)
	second.startedAt = time.Now().Add(2 * time.Second)
	for range 2 {
		err = saveProviderOutcome(ctx, s.queries, second.startedAt.UnixMilli(), musicProviderSpotify, musicEntityMusician, musician.ID, failed)
		if err != nil {
			t.Fatal(err)
		}
	}
	attempts, retryAfter := read()
	if attempts != 2 || !retryAfter.Valid {
		t.Fatalf("the next scan's failure: attempts=%d retry_after=%v, want 2 and a wait", attempts, retryAfter)
	}

	err = saveProviderOutcome(ctx, s.queries, second.startedAt.UnixMilli(), musicProviderSpotify, musicEntityMusician, musician.ID, &resolvedMatch{status: musicStatusMatched})
	if err != nil {
		t.Fatal(err)
	}
	if attempts, retryAfter := read(); attempts != 0 || retryAfter.Valid {
		t.Fatalf("a match: attempts=%d retry_after=%v, want the count cleared", attempts, retryAfter)
	}
}

// Each provider keeps its own outcome for an entity: saving one provider's
// outcome leaves the other's status and failure count alone, and deleting an
// entity's outcomes deletes every provider's.
func TestProviderOutcomesKeepTheirOwnRows(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	const albumID = 42
	failed := &resolvedMatch{status: musicStatusFailed}
	notListed := &resolvedMatch{status: musicStatusUnmatched, reason: sql.NullString{String: musicAppleReasonNotListed, Valid: true}}
	attempts := func(provider string) int64 {
		t.Helper()
		var n int64
		err := s.tx.DB.QueryRow(`SELECT attempts FROM music_provider_matches WHERE entity_type='album' AND entity_id=? AND provider=?`, albumID, provider).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	err := saveProviderOutcome(ctx, s.queries, time.Now().UnixMilli(), musicProviderApple, musicEntityAlbum, albumID, notListed)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		scan := newMusicScanContext(nil)
		scan.startedAt = time.Now().Add(time.Duration(i) * 2 * time.Second)
		err = saveProviderOutcome(ctx, s.queries, scan.startedAt.UnixMilli(), musicProviderSpotify, musicEntityAlbum, albumID, failed)
		if err != nil {
			t.Fatal(err)
		}
	}
	err = saveProviderOutcome(ctx, s.queries, time.Now().UnixMilli(), musicProviderApple, musicEntityAlbum, albumID, notListed)
	if err != nil {
		t.Fatal(err)
	}
	if spotify, apple := attempts(musicProviderSpotify), attempts(musicProviderApple); spotify != 2 || apple != 0 {
		t.Fatalf("attempts spotify=%d apple=%d, want Spotify's two failures kept through Apple's save", spotify, apple)
	}

	err = s.queries.DeleteMusicProviderMatches(ctx, database.DeleteMusicProviderMatchesParams{EntityType: musicEntityAlbum, EntityID: albumID})
	if err != nil {
		t.Fatal(err)
	}
	if n := scannertest.CountRows(t, s.tx.DB, `SELECT count(*) FROM music_provider_matches`); n != 0 {
		t.Fatalf("outcomes after the delete = %d, want none", n)
	}
}
