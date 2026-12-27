package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"igloo/cmd/internal/must"
)

// The first directory of a subtree walk has no visited parent; a mount there
// must still be recognized. /proc is its own filesystem on Linux.
func TestWalkLibraryDirsRecognizesAMountAtTheSubtreeRoot(t *testing.T) {
	proc, err := os.Stat("/proc")
	if err != nil {
		t.Skip("no /proc")
	}
	rootInfo, err := os.Stat("/")
	if err != nil || identityOf(rootInfo).device == identityOf(proc).device {
		t.Skip("/proc is not a separate mount here")
	}
	mounts := map[string]bool{}
	only := func(_, path string) bool { return path == "/proc" }
	err = walkLibraryDirs(t.Context(), "/", "/proc", only, nil, nil, func(path string, _ os.FileInfo, mount bool) error {
		mounts[path] = mount
		return nil
	})
	must.NoErr(t, err)
	if !mounts["/proc"] || len(mounts) != 1 {
		t.Fatalf("visited %v, want /proc as a mount", mounts)
	}
}

func TestWalkLibraryDirsStopsWhenItsContextEnds(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		must.NoErr(t, os.Mkdir(filepath.Join(root, name), 0o755))
	}
	ctx, cancel := context.WithCancel(t.Context())
	visited := 0
	err := walkLibraryDirs(ctx, root, root, nil, nil, nil, func(string, os.FileInfo, bool) error {
		visited++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || visited != 1 {
		t.Fatalf("visited %d directories, err=%v; want 1 and a canceled walk", visited, err)
	}
}
