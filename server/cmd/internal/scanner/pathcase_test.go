package scanner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner/scannertest"

	"golang.org/x/text/unicode/norm"
)

// foldCase finds the spelling path has on disk with case ignored, as a
// case-insensitive filesystem does when it resolves a path.
func foldCase(root, path string) string {
	relative, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(relative, "..") {
		return path
	}
	found := root
	for name := range strings.SplitSeq(relative, string(filepath.Separator)) {
		listing, err := readDirNames(found)
		if err != nil {
			return filepath.Join(found, name)
		}
		index := slices.IndexFunc(listing, func(entry string) bool { return strings.EqualFold(entry, name) })
		if index < 0 {
			return filepath.Join(found, name)
		}
		found = filepath.Join(found, listing[index])
	}
	return found
}

// caseInsensitive stands for a case-insensitive filesystem over the real,
// case-sensitive one under root: any spelling of a name stats as the file.
func caseInsensitive(root string, stat func(string) (os.FileInfo, error)) func(string) (os.FileInfo, error) {
	return func(path string) (os.FileInfo, error) {
		return stat(foldCase(root, path))
	}
}

func TestListedAsWritten(t *testing.T) {
	root := t.TempDir()
	composed := norm.NFC.String("Café")
	scannertest.WriteFile(t, filepath.Join(root, "The Beatles", "01.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, composed, "01.mkv"), "b")
	unreadable := errors.New("unreadable")
	cases := []struct {
		name  string
		path  string
		names func(string) ([]string, error)
		want  bool
	}{
		{name: "as written", path: filepath.Join(root, "The Beatles", "01.mkv"), want: true},
		{name: "folder in another case", path: filepath.Join(root, "the beatles", "01.mkv"), want: false},
		{name: "file in another case", path: filepath.Join(root, "The Beatles", "01.MKV"), want: false},
		{name: "decomposed spelling", path: filepath.Join(root, norm.NFD.String("Café"), "01.mkv"), want: true},
		{name: "the root itself", path: root, want: true},
		{name: "outside the root", path: filepath.Join(filepath.Dir(root), "elsewhere"), want: true},
		{name: "unreadable folder", path: filepath.Join(root, "the beatles", "01.mkv"), names: func(string) ([]string, error) { return nil, unreadable }, want: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			names := c.names
			if names == nil {
				names = readDirNames
			}
			got := listedAsWritten(root, c.path, names)
			if got != c.want {
				t.Fatalf("listedAsWritten(%q) = %v, want %v", c.path, got, c.want)
			}
		})
	}
}

// A folder replaced with a FIFO is refused at once, not waited on for a
// writer.
func TestReadDirNamesRefusesAFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	err := syscall.Mkfifo(path, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readDirNames(path)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("listed a FIFO")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listing a FIFO blocked")
	}
}

func TestCachedNamesListsEachFolderOnce(t *testing.T) {
	calls := 0
	names := cachedNames(func(string) ([]string, error) {
		calls++
		return []string{"a"}, nil
	})
	for range 3 {
		_, err := names("/music")
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := names("/other")
	if err != nil || calls != 2 {
		t.Fatalf("calls = %d (%v), want one per folder", calls, err)
	}
}

// On a case-insensitive filesystem the old spelling of a folder renamed only
// in case still stats; the rename is a move all the same, and the file under
// its own spelling is never confirmed missing.
func TestCaseOnlyRenameIsAMove(t *testing.T) {
	root, tx := guardFixture(t)
	old := scannertest.WriteFile(t, filepath.Join(root, "the beatles", "01.mkv"), "song")
	file := cataloged(t, 1, old)
	renamed := filepath.Join(root, "The Beatles")
	err := os.Rename(filepath.Dir(old), renamed)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(renamed, "01.mkv")
	r, err := NewReconciliation(context.Background(), root, []CatalogFile{file})
	if err != nil {
		t.Fatal(err)
	}
	r.stat = caseInsensitive(root, os.Stat)
	_, err = r.stat(old)
	if err != nil {
		t.Fatalf("the fake filesystem does not fold case: %v", err)
	}

	present, err := r.ConfirmMissing(context.Background(), CatalogFile{ID: 2, Path: moved})
	if err != nil || present {
		t.Fatalf("ConfirmMissing(new spelling) = %v, %v, want present", present, err)
	}
	if !r.Gone(old) || r.Gone(renamed) {
		t.Fatalf("Gone(old)=%v Gone(new)=%v, want only the old spelling gone", r.Gone(old), r.Gone(renamed))
	}
	move, found := r.MovedFrom(moved)
	if !found {
		t.Fatal("the renamed file was not paired with its catalog row")
	}
	report := NewReport()
	committed, err := r.MoveConfirmed(context.Background(), tx, move, &report, func(*database.Queries) (bool, error) { return true, nil }, nil)
	if err != nil || !committed {
		t.Fatalf("MoveConfirmed = %v, %v, want the case-only rename moved", committed, err)
	}
}

// A run of changes reads the old spelling of a case-only rename as gone, so
// only the new spelling is visited.
func TestWalkChangesSkipsTheOldSpellingOfACaseOnlyRename(t *testing.T) {
	root := t.TempDir()
	moved := scannertest.WriteFile(t, filepath.Join(root, "The Beatles", "01.mkv"), "song")
	old := filepath.Join(root, "the beatles", "01.mkv")
	real := lstat
	lstat = caseInsensitive(root, real)
	t.Cleanup(func() { lstat = real })

	files, failures := walkChangesPaths(t, root, []string{old, filepath.Join(root, "the beatles"), moved}, nil)
	if !slices.Equal(files, []string{moved}) || len(failures) != 0 {
		t.Fatalf("files = %q failures = %q, want only %q", files, failures, moved)
	}
}

// A file renamed into a folder after the run listed it is still visited, so
// its catalog row is seen at the new path and paired as a move rather than
// deleted.
func TestWalkChangesVisitsAFileRenamedAfterItsFolderWasListed(t *testing.T) {
	root := t.TempDir()
	first := scannertest.WriteFile(t, filepath.Join(root, "Album", "01.mkv"), "a")
	old := scannertest.WriteFile(t, filepath.Join(root, "Album", "02.mkv"), "b")
	renamed := filepath.Join(root, "Album", "02 - Song.mkv")
	var files []string
	err := walkChanges(context.Background(), root, []string{first, renamed}, map[string]bool{"mkv": true},
		func(path string, err error) { t.Errorf("walk failed at %s: %v", path, err) },
		func(file ScanFile) error {
			files = append(files, file.Path)
			if file.Path == first {
				return os.Rename(old, renamed)
			}
			return nil
		}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(files, []string{first, renamed}) {
		t.Fatalf("files = %q, want %q and the renamed %q", files, first, renamed)
	}
}
