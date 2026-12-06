//go:build externalbin

package ffprobe

import (
	"testing"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/must"
)

func TestNewUsesTheConfiguredBinary(t *testing.T) {
	err := Cleanup()
	must.NoErr(t, err, "initial Cleanup")
	t.Cleanup(func() {
		err := Cleanup()
		if err != nil {
			t.Errorf("final Cleanup: %v", err)
		}
	})
	script := fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{Stdout: "ffprobe version test"})
	t.Setenv("IGLOO_FFPROBE_PATH", script)

	first, err := New()
	must.NoErr(t, err, "New")
	if first.(*ffprobe).bin != script {
		t.Fatalf("New binary = %q, want %q", first.(*ffprobe).bin, script)
	}
	second, err := New()
	if err != nil || second != first {
		t.Fatalf("second New = %v, %v; want the same ffprobe", second, err)
	}
}
