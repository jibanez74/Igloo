package ffmpeg

import (
	"context"
	"os/exec"
	"sync"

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
	RecheckCapabilities(ctx context.Context) bool
}

type ffmpeg struct {
	bin    string
	checks *capabilityChecks

	capabilitiesMu sync.RWMutex
	capabilities   Capabilities
}

var _ FFmpegInterface = (*ffmpeg)(nil)

func (f *ffmpeg) Capabilities() Capabilities {
	f.capabilitiesMu.RLock()
	defer f.capabilitiesMu.RUnlock()
	return cloneCapabilities(f.capabilities)
}

// RecheckCapabilities repeats, with more time, the checks that timed out. It
// reports whether there were any. One caller at a time.
func (f *ffmpeg) RecheckCapabilities(ctx context.Context) bool {
	if !f.checks.unanswered {
		return false
	}
	capabilities := f.checks.run(ctx, ffmpegRecheckTimeout)
	if ctx.Err() != nil {
		return false
	}

	f.capabilitiesMu.Lock()
	defer f.capabilitiesMu.Unlock()
	f.capabilities = capabilities
	return true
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
		checks := newCapabilityChecks(path, versionOutput)
		return &ffmpeg{bin: path, checks: checks, capabilities: checks.run(context.Background(), ffmpegProbeTimeout)}
	},
}

func New() (FFmpegInterface, error) {
	return instance.Get()
}

func Cleanup() error {
	return instance.Cleanup()
}
