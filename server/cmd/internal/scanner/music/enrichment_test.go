package music

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/scanner/scannertest"
)

func TestMusicNormalizedIdentityAndMutableMetadata(t *testing.T) {
	fixtureDir := t.TempDir()
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse_%v", reverse), func(t *testing.T) {
			s := setupMusicScanner(t)
			tags := []ffprobe.FormatTags{
				{Title: "One", Artist: " ÉCHO ", Album: " Record ", AlbumArtist: " ÉCHO ", Genre: " RÖCK ", SortArtist: "Z", SortAlbum: "Z", Date: "2020"},
				{Title: "Two", Artist: "écho", Album: "record", AlbumArtist: "écho", Genre: "röck", SortArtist: "A", SortAlbum: "A", Date: "2019"},
				{Title: "Three", Artist: "ÉCHO", Album: "RECORD", AlbumArtist: "ÉCHO", Genre: "RÖCK", SortArtist: "Z", SortAlbum: "Z", Date: "2020"},
			}
			scan := newMusicScanContext(nil)
			for i := range tags {
				if i == 2 {
					scan = newMusicScanContext(nil)
				}
				j := i
				if reverse {
					j = len(tags) - i - 1
				}
				// Exercise both same-scan caches and persisted Unicode identities.
				scanTaggedTrack(t, s, scan, fmt.Sprintf(fixtureDir+"/%d.m4a", j), 1, tags[j])
			}
			for _, table := range []string{"musicians", "albums", "genres"} {
				tableRows := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM "+table)
				if tableRows != 1 {
					t.Fatalf("duplicate %s", table)
				}
			}
			var sortName, sortTitle, date string
			var year int
			err := s.tx.DB.QueryRow("SELECT m.sort_name,a.sort_title,a.release_date,a.year FROM musicians m CROSS JOIN albums a").Scan(&sortName, &sortTitle, &date, &year)
			if err != nil {
				t.Fatal(err)
			}
			if sortName != "Z" || sortTitle != "Z" || date != "2020-01-01" || year != 2020 {
				t.Fatalf("majority=%s/%s/%s/%d", sortName, sortTitle, date, year)
			}
			tags[2].SortArtist = ""
			tags[2].SortAlbum = ""
			tags[2].Date = ""
			scanTaggedTrack(t, s, newMusicScanContext(nil), fixtureDir+"/2.m4a", 2, tags[2])
			err = s.tx.DB.QueryRow("SELECT m.sort_name,a.sort_title,a.release_date FROM musicians m CROSS JOIN albums a").Scan(&sortName, &sortTitle, &date)
			if err != nil {
				t.Fatal(err)
			}
			if sortName != "A" || sortTitle != "A" || date != "2019-01-01" {
				t.Fatalf("ties=%s/%s/%s", sortName, sortTitle, date)
			}
			for i := 0; i < 2; i++ {
				tags[i].SortArtist = ""
				tags[i].SortAlbum = ""
				tags[i].Date = "invalid"
				scanTaggedTrack(t, s, newMusicScanContext(nil), fmt.Sprintf(fixtureDir+"/%d.m4a", i), 2, tags[i])
			}
			fallbackAlbums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums WHERE sort_title=title AND release_date IS NULL AND year IS NULL")
			fallbackMusicians := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musicians WHERE sort_name=name")
			if fallbackMusicians != 1 || fallbackAlbums != 1 {
				t.Fatal("removed tags did not restore fallback")
			}
			// Music genres normalise case; movie genres must keep it, since
			// TMDB names are the identity there.
			for _, tag := range []string{"Movie", "movie"} {
				_, err = s.queries.GetOrCreateGenre(context.Background(), database.GetOrCreateGenreParams{Tag: tag, GenreType: "movie"})
				if err != nil {
					t.Fatal(err)
				}
			}
			movieGenres := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM genres WHERE genre_type='movie'")
			if movieGenres != 2 {
				t.Fatal("movie identity changed")
			}
		})
	}
}

func TestMusicRelationshipsAndProviderDateFallback(t *testing.T) {
	fixtureDir := t.TempDir()
	s := setupMusicScanner(t)
	scan := newMusicScanContext(nil)
	tags := ffprobe.FormatTags{Title: "Track", Artist: "Artist", Album: "Album", Genre: "Rock", Date: "2022"}
	scanTaggedTrack(t, s, scan, fixtureDir+"/one", 1, tags)
	scanTaggedTrack(t, s, scan, fixtureDir+"/two", 1, tags)
	err := s.queries.SaveMusicAlbumSpotify(context.Background(), database.SaveMusicAlbumSpotifyParams{AlbumID: 1, ReleaseDate: sql.NullString{String: "2000-01-01", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	// Spotify no longer supplies genres, so every link is local.
	localMusicianGenres := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musician_genres WHERE source='local'")
	spotifyGenres := scannertest.CountRows(t, s.tx.DB, "SELECT (SELECT count(*) FROM musician_genres WHERE source='spotify') + (SELECT count(*) FROM album_genres WHERE source='spotify')")
	if localMusicianGenres != 1 || spotifyGenres != 0 {
		t.Fatalf("genre provenance: local=%d spotify=%d", localMusicianGenres, spotifyGenres)
	}
	genres, err := s.queries.GetGenresByMusicianID(context.Background(), 1)
	if err != nil || len(genres) != 1 {
		t.Fatalf("distinct genres=%v %v", genres, err)
	}
	tags.Artist = ""
	tags.Album = ""
	tags.Genre = ""
	tags.Date = ""
	scanTaggedTrack(t, s, scan, fixtureDir+"/one", 2, tags)
	musicianAlbums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musician_albums")
	if musicianAlbums != 1 {
		t.Fatal("removed multiply supported link")
	}
	// Remove the last local date and genre while retaining album membership.
	tags.Artist = "Artist"
	tags.Album = "Album"
	scanTaggedTrack(t, s, scan, fixtureDir+"/two", 2, tags)
	datedAlbums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums WHERE release_date='2000-01-01' AND year=2000")
	if datedAlbums != 1 {
		t.Fatal("missing provider date fallback")
	}
	remainingGenres := scannertest.CountRows(t, s.tx.DB, "SELECT (SELECT count(*) FROM musician_genres) + (SELECT count(*) FROM album_genres)")
	if remainingGenres != 0 {
		t.Fatal("genre provenance removal")
	}
	tags.Genre = "Rock"
	tags.SortArtist = "Sort"
	scanTaggedTrack(t, s, scan, fixtureDir+"/two", 3, tags)
	restoredLocalGenres := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musician_genres WHERE source='local'")
	if restoredLocalGenres != 1 {
		t.Fatal("local genre not restored within scan")
	}
	_, err = s.queries.DeleteAlbum(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	localGenresAfterDelete := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musician_genres WHERE source='local'")
	albumLinksAfterDelete := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musician_albums")
	if albumLinksAfterDelete != 0 || localGenresAfterDelete != 0 {
		t.Fatal("album deletion left local relationships")
	}
	fallbackSortMusicians := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musicians WHERE sort_name=name")
	if fallbackSortMusicians != 1 {
		t.Fatal("album deletion left sort contribution")
	}
}

func TestMusicAlbumMoveReconcilesBothSides(t *testing.T) {
	fixtureDir := t.TempDir()
	s := setupMusicScanner(t)
	scan := newMusicScanContext(nil)
	tags := ffprobe.FormatTags{Title: "Track", Artist: "Artist", Album: "First", Genre: "Rock", Date: "2020", SortAlbum: "Sort"}
	scanTaggedTrack(t, s, scan, fixtureDir+"/one", 1, tags)
	tags.Date = "2019"
	tags.SortAlbum = ""
	scanTaggedTrack(t, s, scan, fixtureDir+"/two", 1, tags)
	tags.Album = "Second"
	tags.Artist = "Other"
	tags.Date = "2021"
	tags.Genre = "Jazz"
	scanTaggedTrack(t, s, scan, fixtureDir+"/one", 2, tags)
	first := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums WHERE title='First' AND release_date='2019-01-01' AND sort_title='First'")
	second := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums WHERE title='Second' AND release_date='2021-01-01'")
	links := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musician_albums")
	localGenres := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM album_genres WHERE source='local'")
	if first != 1 || second != 1 || links != 2 || localGenres != 2 {
		t.Fatalf("move: first=%d second=%d links=%d genres=%d", first, second, links, localGenres)
	}
	tags.Artist = ""
	tags.Album = ""
	tags.Genre = ""
	scanTaggedTrack(t, s, scan, fixtureDir+"/two", 2, tags)
	links = scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM musician_albums")
	localGenres = scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM album_genres WHERE source='local'")
	if links != 1 || localGenres != 1 {
		t.Fatal("last supporting track left stale relationships")
	}
}

func TestMusicUnchangedDerivedMetadataDoesNotWrite(t *testing.T) {
	fixtureDir := t.TempDir()
	s := setupMusicScanner(t)
	tags := ffprobe.FormatTags{Title: "Track", Artist: "Artist", Album: "Album", SortArtist: "Sort Artist", SortAlbum: "Sort Album", Date: "2020"}
	scan := newMusicScanContext(nil)
	scanTaggedTrack(t, s, scan, fixtureDir+"/one", 1, tags)
	_, err := s.tx.DB.Exec(`
 CREATE TABLE derived_writes(entity TEXT);
 CREATE TRIGGER count_artist_sort AFTER UPDATE OF sort_name ON musicians BEGIN INSERT INTO derived_writes VALUES('artist'); END;
 CREATE TRIGGER count_album_sort AFTER UPDATE OF sort_title ON albums BEGIN INSERT INTO derived_writes VALUES('album sort'); END;
 CREATE TRIGGER count_album_date AFTER UPDATE OF release_date ON albums BEGIN INSERT INTO derived_writes VALUES('album date'); END;
 CREATE TRIGGER count_album_year AFTER UPDATE OF year ON albums BEGIN INSERT INTO derived_writes VALUES('album year'); END;
 `)
	if err != nil {
		t.Fatal(err)
	}
	scanTaggedTrack(t, s, scan, fixtureDir+"/one", 2, tags)
	// A provider date the track's own date wins over changes nothing either.
	err = s.queries.SaveMusicAlbumSpotify(context.Background(), database.SaveMusicAlbumSpotifyParams{AlbumID: 1, ReleaseDate: sql.NullString{String: "1999-01-01", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	err = reconcileAlbum(context.Background(), s.queries, 1)
	if err != nil {
		t.Fatal(err)
	}

	count := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM derived_writes")
	if count != 0 {
		t.Fatalf("unchanged derived metadata caused %d writes", count)
	}
}
