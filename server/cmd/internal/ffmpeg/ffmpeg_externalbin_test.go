//go:build externalbin

package ffmpeg

import (
	"testing"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/mediabin"
	"igloo/cmd/internal/must"
)

// externalFFmpegPath is the host ffmpeg the externalbin build runs.
func externalFFmpegPath(t *testing.T) string {
	t.Helper()
	path, err := mediabin.ResolveExternal("ffmpeg", "IGLOO_FFMPEG_PATH")
	must.NoErr(t, err, "resolve external FFmpeg")
	return path
}

func TestNewProbesTheConfiguredBinary(t *testing.T) {
	err := Cleanup()
	must.NoErr(t, err, "initial Cleanup")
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
	must.NoErr(t, err, "New")
	impl := first.(*ffmpeg)
	if impl.bin != script || !impl.capabilities.Probed || impl.capabilities.Version != "test" {
		t.Fatalf("New built bin=%q capabilities=%+v, want the probed override", impl.bin, impl.capabilities)
	}
	second, err := New()
	if err != nil || second != first {
		t.Fatalf("second New = %v, %v; want the same FFmpeg", second, err)
	}
}
