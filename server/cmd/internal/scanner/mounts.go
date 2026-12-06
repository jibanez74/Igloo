package scanner

import "path/filepath"

type Mount struct {
	Point string
	Type  string
}

func MountPoints() ([]string, error) {
	mounts, err := Mounts()
	if err != nil {
		return nil, err
	}
	points := make([]string, 0, len(mounts))
	for _, mount := range mounts {
		points = append(points, mount.Point)
	}
	return points, nil
}

// root must have its symlinks resolved, as the mount table's paths do.
func MountPointsBeneath(points []string, root string) []string {
	var beneath []string
	for _, point := range points {
		within := PathWithin(root, point)
		if !within {
			continue
		}
		relative, err := filepath.Rel(root, point)
		if err == nil {
			beneath = append(beneath, relative)
		}
	}
	return beneath
}
