//go:build externalbin

package ffmpeg

import (
	"testing"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/mediabin"
)

// externalFFmpegPath is the host ffmpeg the externalbin build runs.
func externalFFmpegPath(t *testing.T) string {
	t.Helper()
	path, err := mediabin.ResolveExternal("ffmpeg", "IGLOO_FFMPEG_PATH")
	if err != nil {
		t.Fatalf("resolve external FFmpeg: %v", err)
	}
	return path
}

func TestNewProbesTheConfiguredBinary(t *testing.T) {
	err := Cleanup()
	if err != nil {
		t.Fatalf("initial Cleanup: %v", err)
	}
	t.Cleanup(func() {
		err := Cleanup()
		if err != nil {
			t.Errorf("final Cleanup: %v", err)
		}
	})
	script := fakebin.Write(t, "fake ffmpeg", `
if [ "$#" -eq 1 ] && [ "$1" = "-version" ]; then
  printf '%s\n' 'ffmpeg version test'
fi
exit 0
`)
	t.Setenv("IGLOO_FFMPEG_PATH", script)

	first, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	impl := first.(*ffmpeg)
	if impl.bin != script || !impl.capabilities.Probed || impl.capabilities.Version != "test" {
		t.Fatalf("New built bin=%q capabilities=%+v, want the probed override", impl.bin, impl.capabilities)
	}
	second, err := New()
	if err != nil || second != first {
		t.Fatalf("second New = %v, %v; want the same FFmpeg", second, err)
	}
}
