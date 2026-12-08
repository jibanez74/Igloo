//go:build externalbin

package ffprobe

import (
	"testing"

	"igloo/cmd/internal/fakebin"
)

func TestNewUsesTheConfiguredBinary(t *testing.T) {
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
	script := fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{Stdout: "ffprobe version test"})
	t.Setenv("IGLOO_FFPROBE_PATH", script)

	first, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if first.(*ffprobe).bin != script {
		t.Fatalf("New binary = %q, want %q", first.(*ffprobe).bin, script)
	}
	second, err := New()
	if err != nil || second != first {
		t.Fatalf("second New = %v, %v; want the same ffprobe", second, err)
	}
}
