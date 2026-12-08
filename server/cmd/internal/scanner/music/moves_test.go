package music

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

// An album folder renamed within the library, as Picard's or Lidarr's
// renaming does when it leaves the tags alone, keeps
// its tracks' rows and with them their likes, whether a run of changes or a
// library scan sees the rename.
func TestMusicRenameKeepsTheTrackAndItsLike(t *testing.T) {
	for _, watched := range []bool{false, true} {
		t.Run(map[bool]string{false: "library scan", true: "run of changes"}[watched], func(t *testing.T) {
			s := setupMusicScanner(t)
			s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata()}
			root := t.TempDir()
			old := scannertest.WriteFile(t, filepath.Join(root, "Album", "01 Track.flac"), "track")
			s.scan(root)
			db := s.tx.DB
			var id int64
			revision := s.Status().CatalogRevision
			err := db.QueryRow("SELECT id FROM tracks WHERE file_path = ?", old).Scan(&id)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec("INSERT INTO users (name, email, password) VALUES ('u', 'u@example.com', 'p')")
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec("INSERT INTO user_liked_tracks (user_id, track_id) VALUES (1, ?)", id)
			if err != nil {
				t.Fatal(err)
			}

			err = os.Rename(filepath.Join(root, "Album"), filepath.Join(root, "Album (2001)"))
			if err != nil {
				t.Fatal(err)
			}
			renamed := filepath.Join(root, "Album (2001)", "01 Track.flac")
			if watched {
				s.scanChanges(root, scanner.Changes{Paths: []string{"Album", "Album (2001)/01 Track.flac"}})
			} else {
				s.scan(root)
			}

			var movedID int64
			err = db.QueryRow("SELECT id FROM tracks WHERE file_path = ?", renamed).Scan(&movedID)
			if err != nil {
				t.Fatal(err)
			}
			if movedID != id || scannertest.CountRows(t, db, "SELECT count(*) FROM tracks") != 1 {
				t.Fatalf("moved row id %d, want %d, with no second track", movedID, id)
			}
			if scannertest.CountRows(t, db, "SELECT count(*) FROM user_liked_tracks") != 1 {
				t.Fatal("the rename lost the like")
			}
			status := s.Status()
			if status.Deleted != 0 || status.Imported != 0 {
				t.Fatalf("a rename counted as a removal and an import: %+v", status.Counts)
			}
			// The web client refreshes its lists when the revision moves.
			if status.CatalogRevision <= revision {
				t.Fatalf("catalog revision %d after the rename, was %d", status.CatalogRevision, revision)
			}
		})
	}
}

// A rename that keeps the bytes only records the new fingerprint, while a
// tagger that rewrote the file in place, keeping its size and modification
// time, and moved it has it processed again.
func TestMusicMoveReprocessesATrackRewrittenWithItsTimestampKept(t *testing.T) {
	for _, rewritten := range []bool{false, true} {
		t.Run(map[bool]string{false: "rename", true: "retag and rename"}[rewritten], func(t *testing.T) {
			s := setupMusicScanner(t)
			probe := &scannertest.CountingProbe{Default: testMusicMetadata()}
			s.Ffprobe = probe
			root := t.TempDir()
			old := scannertest.WriteFile(t, filepath.Join(root, "Album", "01.flac"), "tags-v1")
			s.scan(root)
			calls := probe.Calls()
			info, err := os.Stat(old)
			if err != nil {
				t.Fatal(err)
			}
			if rewritten {
				err = os.WriteFile(old, []byte("tags-v2"), 0o644)
				if err != nil {
					t.Fatal(err)
				}
				err = os.Chtimes(old, info.ModTime(), info.ModTime())
				if err != nil {
					t.Fatal(err)
				}
			}
			renamed := filepath.Join(root, "Album", "01 Intro.flac")
			err = os.Rename(old, renamed)
			if err != nil {
				t.Fatal(err)
			}
			s.scan(root)
			if scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks") != 1 {
				t.Fatal("the rename left a second track")
			}
			reprocessed := probe.Calls() > calls
			if reprocessed != rewritten {
				t.Fatalf("probed again: %v, want %v", reprocessed, rewritten)
			}
		})
	}
}

// A library root named like a disc folder is no disc folder: a tagged file
// moved into it keeps its digest, so it is not probed again, and takes no
// disc number.
func TestMusicMoveIntoALibraryRootNamedLikeADiscFolder(t *testing.T) {
	s := setupMusicScanner(t)
	probe := &scannertest.CountingProbe{Default: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "One", Artist: "Band", Album: "Album", Track: "1"})}
	s.Ffprobe = probe
	root := filepath.Join(t.TempDir(), "CD2")
	old := scannertest.WriteFile(t, filepath.Join(root, "Album", "01.flac"), "tags")
	s.scan(root)
	calls := probe.Calls()

	moved := filepath.Join(root, "01.flac")
	err := os.Rename(old, moved)
	if err != nil {
		t.Fatal(err)
	}
	s.scan(root)
	if probe.Calls() != calls {
		t.Fatalf("probed %d more times, want the moved file kept as it was", probe.Calls()-calls)
	}
	var disc int64
	err = s.tx.DB.QueryRow(`SELECT disc FROM tracks WHERE file_path=?`, moved).Scan(&disc)
	if err != nil || disc != 0 {
		t.Fatalf("disc = %d (%v), want 0", disc, err)
	}
}

// A disc folder gives a disc number only to a file whose tags give none: such
// a file moved into one is resolved again and takes the folder's disc, while
// a file with a disc tag only records its new fingerprint, keeping its
// provider pairing.
func TestMusicMoveIntoADiscFolder(t *testing.T) {
	for _, tt := range []struct {
		name     string
		disc     string
		wantDisc int64
	}{
		{name: "disc tagged", disc: "1", wantDisc: 1},
		{name: "no disc tag", wantDisc: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := setupMusicScanner(t)
			probe := &scannertest.CountingProbe{Default: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "Song", Artist: "Artist", Album: "Album", Track: "1", Disc: tt.disc})}
			s.Ffprobe = probe
			root := t.TempDir()
			old := scannertest.WriteFile(t, filepath.Join(root, "Artist", "Album", "01 Song.flac"), "song")
			s.scan(root)
			db := s.tx.DB
			_, err := db.Exec("UPDATE tracks SET spotify_id = 'sp1'")
			if err != nil {
				t.Fatal(err)
			}
			calls := probe.Calls()

			moved := filepath.Join(root, "Artist", "Album", "CD 2", "01 Song.flac")
			err = os.MkdirAll(filepath.Dir(moved), 0o755)
			if err == nil {
				err = os.Rename(old, moved)
			}
			if err != nil {
				t.Fatal(err)
			}
			s.scan(root)

			var disc int64
			var spotifyID sql.NullString
			err = db.QueryRow("SELECT disc, spotify_id FROM tracks WHERE file_path = ?", moved).Scan(&disc, &spotifyID)
			if err != nil {
				t.Fatal(err)
			}
			if disc != tt.wantDisc {
				t.Fatalf("disc = %d, want %d", disc, tt.wantDisc)
			}
			resolved := probe.Calls() > calls
			if resolved != (tt.disc == "") {
				t.Fatalf("resolved again: %v, want %v", resolved, tt.disc == "")
			}
			if tt.disc != "" && spotifyID.String != "sp1" {
				t.Fatalf("spotify_id = %v, want the pairing kept", spotifyID)
			}
		})
	}
}

// A file whose tags leave its album and track number to its folders and name
// is resolved again when it moves, keeping its row: moved from one album
// folder to another under a new number, it lands in the new album at that
// number, with its playlist entry.
func TestMusicMoveResolvesAnUntaggedFileFromItsNewPath(t *testing.T) {
	for _, tt := range []struct {
		name    string
		watched bool
		// folder renames the album folder, which keeps the file's ctime,
		// rather than moving the file.
		folder bool
	}{
		{name: "file moved, library scan"},
		{name: "file moved, run of changes", watched: true},
		{name: "folder renamed, library scan", folder: true},
		{name: "folder renamed, run of changes", watched: true, folder: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := setupMusicScanner(t)
			s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadataWithTags(ffprobe.FormatTags{})}
			root := t.TempDir()
			old := scannertest.WriteFile(t, filepath.Join(root, "Artist", "Album A", "01 Song.flac"), "song")
			s.scan(root)
			db := s.tx.DB
			var id int64
			err := db.QueryRow("SELECT id FROM tracks WHERE file_path = ?", old).Scan(&id)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec("INSERT INTO users (name, email, password) VALUES ('u', 'u@example.com', 'p')")
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec("INSERT INTO playlists (user_id, name) VALUES (1, 'Mix')")
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec("INSERT INTO playlist_tracks (playlist_id, track_id, position) VALUES (1, ?, 0)", id)
			if err != nil {
				t.Fatal(err)
			}

			moved, wantIndex := filepath.Join(root, "Artist", "Album B", "02 Song.flac"), int64(2)
			paths := []string{"Artist/Album A/01 Song.flac", "Artist/Album B/02 Song.flac"}
			if tt.folder {
				moved, wantIndex = filepath.Join(root, "Artist", "Album B", "01 Song.flac"), 1
				paths = []string{"Artist/Album A", "Artist/Album B/01 Song.flac"}
				err = os.Rename(filepath.Dir(old), filepath.Dir(moved))
			} else {
				err = os.MkdirAll(filepath.Dir(moved), 0o755)
				if err == nil {
					err = os.Rename(old, moved)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.watched {
				s.scanChanges(root, scanner.Changes{Paths: paths})
			} else {
				s.scan(root)
			}

			var movedID, index int64
			var album string
			err = db.QueryRow("SELECT t.id, t.track_index, a.title FROM tracks t JOIN albums a ON a.id = t.album_id WHERE t.file_path = ?", moved).Scan(&movedID, &index, &album)
			if err != nil {
				t.Fatal(err)
			}
			if movedID != id || album != "Album B" || index != wantIndex {
				t.Fatalf("moved track = id %d album %q track %d, want id %d in Album B as track %d", movedID, album, index, id, wantIndex)
			}
			if scannertest.CountRows(t, db, "SELECT count(*) FROM playlist_tracks WHERE track_id = ?", id) != 1 {
				t.Fatal("the move lost the playlist entry")
			}
			if scannertest.CountRows(t, db, "SELECT count(*) FROM track_file_fingerprints WHERE track_id = ? AND sha256 = zeroblob(32)", id) != 0 {
				t.Fatal("the resolved file kept the forgotten digest")
			}
		})
	}
}
