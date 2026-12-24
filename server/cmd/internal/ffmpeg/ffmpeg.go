package ffmpeg

import (
	"context"
	"os/exec"

	"igloo/cmd/internal/mediabin"
)

type FFmpegInterface interface {
	RunHLS(ctx context.Context, params HLSParams, onExit func(exitErr error, stderrTail []string)) (*exec.Cmd, error)
	ExtractSubtitleAsWebVTT(ctx context.Context, sourcePath string, streamIndex int64) (vtt []byte, diagnostics string, err error)
	ExtractCachedSubtitleAsWebVTT(ctx context.Context, cachePath string, sourceStartSec float64) ([]byte, error)
	StreamSubtitleMatroska(ctx context.Context, params SubtitleStreamParams) (SubtitleStream, error)
	ExtractSubtitleMatroska(ctx context.Context, params SubtitleExtractParams) (diagnostics string, err error)
	SeekLanding(ctx context.Context, params SeekLandingParams) (float64, error)
	SeekLandingWithAudio(ctx context.Context, params SeekLandingParams, audioStreamIndex int) (SeekLandingStreams, error)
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

// Its own process group keeps a terminal Ctrl-C from reaching FFmpeg, so
// shutdown stops sessions in order. The startup probes stay in the server's:
// nothing else would stop them on macOS, since shutdown is not listening yet.
func (f *ffmpeg) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := mediabin.Command(ctx, f.bin, args...)
	cmd.SysProcAttr.Setpgid = true
	return cmd
}

var instance = mediabin.Binary[FFmpegInterface]{
	Name:     "ffmpeg",
	EnvVar:   "IGLOO_FFMPEG_PATH",
	Embedded: embeddedCompressed,
	Build: func(path, versionOutput string) FFmpegInterface {
		return &ffmpeg{bin: path, capabilities: probeCapabilities(path, versionOutput)}
	},
}

func New() (FFmpegInterface, error) {
	return instance.Get()
}

func Cleanup() error {
	return instance.Cleanup()
}
