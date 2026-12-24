package helpers

import (
	"fmt"
	"os"
	"path/filepath"
)

// The extracted FFmpeg binaries in cmd/internal/mediabin deliberately use a
// stricter mode.
const dirMode = 0o755

// AbsoluteAsWritten anchors a relative path to the working directory without
// cleaning it, as filepath.Abs does: a ".." cleaned out after a symlink names
// another file.
func AbsoluteAsWritten(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	workDir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return workDir + string(filepath.Separator) + path, nil
}

func ValidateDir(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsPermission(err) {
			return fmt.Errorf("permission denied: %w", err)
		}
		return fmt.Errorf("failed to stat path: %w", err)
	}

	if !info.IsDir() {
		return fmt.Errorf("path is not a directory: %s", path)
	}

	f, err := os.Open(path)
	if err != nil {
		if os.IsPermission(err) {
			return fmt.Errorf("permission denied reading directory: %w", err)
		}
		return fmt.Errorf("failed to open directory: %w", err)
	}

	err = f.Close()
	if err != nil {
		return fmt.Errorf("failed to close directory: %w", err)
	}
	return nil
}

func GetOrCreateDir(path string) (bool, error) {
	if path == "" {
		return false, fmt.Errorf("path cannot be empty")
	}

	_, err := os.Stat(path)
	if os.IsNotExist(err) {
		err = os.MkdirAll(path, dirMode)
		if err != nil {
			return false, fmt.Errorf("failed to create directory: %w", err)
		}
		return true, nil
	}
	return false, ValidateDir(path)
}
