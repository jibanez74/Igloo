package ffmpeg

import "testing"

// Capabilities() hands out a copy: a caller that edits the maps it gets back
// must not change what the next caller sees, and cloning must not turn an
// unprobed instance's nil maps into empty ones.
func TestCapabilitiesReturnsIndependentSnapshot(t *testing.T) {
	original := Capabilities{
		Probed:   true,
		Encoders: map[string]bool{"libx264": true},
		Filters:  map[string]bool{"scale": true},
		HWAccels: map[string]bool{"cuda": true},

		ProbeFailures: []ProbeFailure{{Check: "filter list"}},
	}
	f := &ffmpeg{capabilities: original}

	first := f.Capabilities()
	delete(first.Encoders, "libx264")
	delete(first.Filters, "scale")
	delete(first.HWAccels, "cuda")
	first.ProbeFailures[0].Check = "changed"

	second := f.Capabilities()
	if !second.Encoders["libx264"] || !second.Filters["scale"] || !second.HWAccels["cuda"] {
		t.Fatalf("top-level maps were mutated through snapshot: %#v", second)
	}

	if second.ProbeFailures[0].Check != "filter list" {
		t.Fatalf("probe failures were mutated through snapshot: %#v", second)
	}

	empty := (&ffmpeg{}).Capabilities()
	if empty.Encoders != nil || empty.Filters != nil || empty.HWAccels != nil {
		t.Fatalf("nil maps changed while cloning: %#v", empty)
	}
}
