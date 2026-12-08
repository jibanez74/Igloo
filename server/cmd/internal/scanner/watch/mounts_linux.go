package watch

import (
	"strings"

	"igloo/cmd/internal/scanner"
)

// networkFilesystem names the filesystem holding root, or mounted beneath it,
// whose changes inotify cannot see. It reads the mount table, never the
// filesystem, so a share whose server is down cannot stall it.
func networkFilesystem(root string) (string, error) {
	mounts, err := scanner.Mounts()
	if err != nil {
		return "", err
	}
	return networkFilesystemIn(mounts, root), nil
}

func networkFilesystemIn(mounts []scanner.Mount, root string) string {
	holder, holderType := "", ""
	for _, mount := range mounts {
		beneath := mount.Point != root && scanner.PathWithin(root, mount.Point)
		if beneath && untrustedFilesystem(mount.Type) {
			return mount.Type
		}
		holds := scanner.PathWithin(mount.Point, root) && len(mount.Point) >= len(holder)
		if holds {
			holder, holderType = mount.Point, mount.Type
		}
	}
	if untrustedFilesystem(holderType) {
		return holderType
	}
	return ""
}

// untrustedFilesystem: network shares and FUSE (mergerfs), whose branches
// change underneath it.
func untrustedFilesystem(fsType string) bool {
	switch fsType {
	case "nfs", "nfs4", "cifs", "smb3", "smbfs", "9p", "ceph", "fuse", "fuseblk":
		return true
	}
	return strings.HasPrefix(fsType, "fuse.")
}
