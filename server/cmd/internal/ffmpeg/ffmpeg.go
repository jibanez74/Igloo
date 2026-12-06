package ffmpeg

import (
	"context"
	"os/exec"

	"igloo/cmd/internal/mediabin"
)

type FFmpegInterface interface {
	RunHLS(ctx context.Context, params HLSParams, onExit func(exitErr error, stderrTail []string)) (*exec.Cmd, error)
	ExtractSubtitleAsWebVTT(ctx context.Context, sourcePath string, streamIndex int64) ([]byte, error)
	ExtractCachedSubtitleAsWebVTT(ctx context.Context, cachePath string, sourceStartSec float64) ([]byte, error)
	StreamSubtitleMatroska(ctx context.Context, params SubtitleStreamParams) (SubtitleStream, error)
	ExtractSubtitleMatroska(ctx context.Context, params SubtitleExtractParams) error
	SeekLanding(ctx context.Context, params SeekLandingParams) (float64, error)
	ExtractAttachedPicture(ctx context.Context, sourcePath string, streamIndex int, destPath string) error
	Capabilities() Capabilities
}

type ffmpeg struct {
	bin          string
	capabilities Capabilities
}

var _ FFmpegInterface = (*ffmpeg)(nil)

func (f *ffmpeg) Capabilities() Capabilities {
	return cloneCapabilities(f.capabilities)
}

var instance = mediabin.Binary[FFmpegInterface]{
	Name:     "ffmpeg",
	EnvVar:   "IGLOO_FFMPEG_PATH",
	Embedded: embeddedCompressed,
	Build: func(path, versionOutput string) FFmpegInterface {
		return &ffmpeg{bin: path, capabilities: probeCapabilities(path, versionOutput)}
	},
}

// New returns the process-wide FFmpeg, probing its capabilities on first use.
func New() (FFmpegInterface, error) {
	return instance.Get()
}

// Cleanup releases the binary at shutdown; New may run again afterwards.
func Cleanup() error {
	return instance.Cleanup()
}
