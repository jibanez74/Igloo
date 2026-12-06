package ffprobe

import (
	"context"

	"igloo/cmd/internal/mediabin"
)

type FfprobeInterface interface {
	GetMetadata(ctx context.Context, filePath string) (*FfprobeResult, error)
	GetAudioMetadata(ctx context.Context, filePath string) (*FfprobeResult, error)
}

type ffprobe struct {
	bin string
}

var _ FfprobeInterface = (*ffprobe)(nil)

var instance = mediabin.Binary[FfprobeInterface]{
	Name:     "ffprobe",
	EnvVar:   "IGLOO_FFPROBE_PATH",
	Embedded: embeddedCompressed,
	Build: func(path, _ string) FfprobeInterface {
		return &ffprobe{bin: path}
	},
}

// New returns the process-wide ffprobe.
func New() (FfprobeInterface, error) {
	return instance.Get()
}

// Cleanup releases the binary at shutdown; New may run again afterwards.
func Cleanup() error {
	return instance.Cleanup()
}
