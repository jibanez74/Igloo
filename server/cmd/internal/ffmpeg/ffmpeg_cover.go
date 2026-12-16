package ffmpeg

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const pictureTimeout = 60 * time.Second

// The caller writes to a temporary name and checks the bytes before using them.
func (f *ffmpeg) ExtractAttachedPicture(ctx context.Context, sourcePath string, streamIndex int, destPath string) error {
	if strings.TrimSpace(sourcePath) == "" || strings.TrimSpace(destPath) == "" {
		return fmt.Errorf("source and destination paths are required")
	}
	if streamIndex < 0 {
		return fmt.Errorf("stream index must be non-negative")
	}

	extractCtx, cancel := context.WithTimeout(ctx, pictureTimeout)
	defer cancel()
	return f.run(extractCtx, "ffmpeg picture extraction failed", attachedPictureArgs(sourcePath, streamIndex, destPath), nil)
}

func attachedPictureArgs(sourcePath string, streamIndex int, destPath string) []string {
	return []string{
		"-hide_banner", "-nostdin", "-v", "error", "-y",
		"-i", sourcePath,
		"-map", "0:" + strconv.Itoa(streamIndex),
		"-c", "copy", "-frames:v", "1",
		"-f", "image2", "-update", "1",
		destPath,
	}
}
