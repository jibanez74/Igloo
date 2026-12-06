package watch

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"igloo/cmd/internal/scanner"
)

type identity struct {
	device string
	inode  string
}

func identityOf(info os.FileInfo) identity {
	fingerprint := scanner.FingerprintOf(info)
	return identity{device: fingerprint.Device, inode: fingerprint.Inode}
}

// layout is what a library looked like when armed. A dropped mount leaves an
// empty readable directory that the scanner would read as every file deleted,
// so nothing is dispatched while part of the layout is missing.
type layout struct {
	root      string
	rootID    identity
	rootMount bool
	mounts    map[string]bool
	// table is the mount points beneath the root, relative to it; tableRead is
	// unset when the mount table could not be read.
	table       []string
	tableRead   bool
	mountPoints func() ([]string, error)
}

// check reports whether the layout is present, and whether the root changed
// identity (a filesystem mounted over it, a remount, a recreated directory),
// which calls for re-arming. A mount point is mounted while its device differs
// from its parent's; a remount may bring a new device number, so the old one
// is not compared.
func (l layout) check() (present, changed bool) {
	info, err := os.Stat(l.root)
	if err != nil || !info.IsDir() {
		return false, false
	}
	recorded := l.rootID != identity{}
	if !recorded {
		return true, false
	}
	if l.rootMount && !mounted(l.root, info) {
		return false, false
	}
	for mount := range l.mounts {
		mountInfo, err := os.Stat(mount)
		if err != nil || !mounted(mount, mountInfo) {
			return false, false
		}
	}
	return true, identityOf(info) != l.rootID
}

// mountAppeared reports a filesystem mounted since recording on a directory
// the walk reached (such as a disk that came up late after a power cut):
// mounting over a watched directory sends no event, and its watch no longer
// sees the new files. Mounts the walk never reaches (ZFS .zfs snapshots) are
// ignored. It reads the mount table, never a share.
func (l layout) mountAppeared(walked func(directory string) bool) bool {
	if l.mountPoints == nil || !l.tableRead {
		return false
	}
	points, err := l.mountPoints()
	if err != nil {
		return false
	}
	for _, point := range scanner.MountPointsBeneath(points, l.root) {
		known := slices.Contains(l.table, point)
		path := filepath.Join(l.root, point)
		reached := point == "." || walked(path) || walked(filepath.Dir(path))
		if !known && reached {
			return true
		}
	}
	return false
}

// noteWalkedMounts adds mounts the walk passed, such as automounts it set off
// after the table was read.
func (l *layout) noteWalkedMounts() {
	for mount := range l.mounts {
		point, err := filepath.Rel(l.root, mount)
		known := slices.Contains(l.table, point)
		if err == nil && !known {
			l.table = append(l.table, point)
		}
	}
}

func mounted(path string, info os.FileInfo) bool {
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return false
	}
	return identityOf(parent).device != identityOf(info).device
}

func recordRoot(root string, mountPoints func() ([]string, error)) (layout, error) {
	info, err := os.Stat(root)
	if err != nil {
		return layout{}, err
	}
	recorded := layout{root: root, rootID: identityOf(info), rootMount: mounted(root, info), mounts: make(map[string]bool), mountPoints: mountPoints}
	if mountPoints != nil {
		points, err := mountPoints()
		recorded.tableRead = err == nil
		recorded.table = scanner.MountPointsBeneath(points, root)
	}
	return recorded, nil
}

func unavailable(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ESTALE) || errors.Is(err, syscall.ENOTCONN) ||
		errors.Is(err, syscall.EHOSTDOWN) || errors.Is(err, syscall.ETIMEDOUT) || errors.Is(err, syscall.ENODEV)
}

func relative(root, path string) (string, bool) {
	if path == root || !scanner.PathWithin(root, path) {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	return rel, err == nil
}
