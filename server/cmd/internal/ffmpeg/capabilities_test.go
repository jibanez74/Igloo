package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/mediabin"
	"igloo/cmd/internal/must"
)

// The parsed version keys persisted remux-safety verdicts, so an unreadable
// banner has to collapse to one stable value rather than a partial string that
// would churn fingerprints and re-run preflight on every play.
func TestParseFFmpegVersion(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "jellyfin build",
			output: "ffmpeg version 7.0.2-Jellyfin Copyright (c) 2000-2024 the FFmpeg developers\nbuilt with gcc 13\n",
			want:   "7.0.2-Jellyfin",
		},
		{
			name:   "distribution build",
			output: "ffmpeg version 6.1.1-3ubuntu5 Copyright (c) 2000-2023 the FFmpeg developers\n",
			want:   "6.1.1-3ubuntu5",
		},
		{
			name:   "banner after a leading notice",
			output: "some wrapper notice\nffmpeg version n7.1 Copyright (c) 2000-2024\n",
			want:   "n7.1",
		},
		{name: "empty output", output: "", want: ffmpegUnknownVersion},
		{name: "unexpected shape", output: "ffmpeg 7.0.2\n", want: ffmpegUnknownVersion},
		{name: "truncated banner", output: "ffmpeg version\n", want: ffmpegUnknownVersion},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseFFmpegVersion(tt.output)
			if got != tt.want {
				t.Fatalf("parseFFmpegVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSupportsNvidiaCUDAFilters(t *testing.T) {
	base := func() Capabilities {
		return Capabilities{
			Probed:                         true,
			Encoders:                       map[string]bool{"h264_nvenc": true},
			HWAccels:                       map[string]bool{"cuda": true},
			Filters:                        map[string]bool{"hwupload": true, "scale_cuda": true, "tonemap_cuda": true},
			H264NVENCRuntimeUsable:         true,
			NvidiaCUDAScaleRuntimeUsable:   true,
			NvidiaCUDATonemapRuntimeUsable: true,
		}
	}

	tests := []struct {
		name    string
		tonemap bool
		mutate  func(*Capabilities)
		want    bool
	}{
		{name: "scale supported", want: true},
		{name: "tone-map supported", tonemap: true, want: true},
		{
			name:   "not probed",
			mutate: func(c *Capabilities) { c.Probed = false },
		},
		{
			name:   "missing h264_nvenc encoder",
			mutate: func(c *Capabilities) { delete(c.Encoders, "h264_nvenc") },
		},
		{
			name:   "nvenc runtime failed",
			mutate: func(c *Capabilities) { c.H264NVENCRuntimeUsable = false },
		},
		{
			name:   "missing cuda hwaccel",
			mutate: func(c *Capabilities) { c.HWAccels = map[string]bool{} },
		},
		{
			name:   "missing hwupload filter",
			mutate: func(c *Capabilities) { delete(c.Filters, "hwupload") },
		},
		{
			name:   "scale runtime probe failed",
			mutate: func(c *Capabilities) { c.NvidiaCUDAScaleRuntimeUsable = false },
		},
		{
			name:    "tone-map needs the tonemap_cuda filter",
			tonemap: true,
			mutate:  func(c *Capabilities) { delete(c.Filters, "tonemap_cuda") },
		},
		{
			name:    "tone-map runtime probe failed",
			tonemap: true,
			mutate:  func(c *Capabilities) { c.NvidiaCUDATonemapRuntimeUsable = false },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caps := base()
			if tt.mutate != nil {
				tt.mutate(&caps)
			}

			got := caps.SupportsNvidiaCUDAFilters(tt.tonemap)
			if got != tt.want {
				t.Fatalf("SupportsNvidiaCUDAFilters(%v) = %v, want %v", tt.tonemap, got, tt.want)
			}
		})
	}
}

func TestSupportsIntelQSVScaleRequiresEncodeAndScaleSupport(t *testing.T) {
	base := func() Capabilities {
		return Capabilities{
			Probed:                true,
			Encoders:              map[string]bool{"h264_qsv": true},
			HWAccels:              map[string]bool{"qsv": true},
			Filters:               map[string]bool{"scale_qsv": true},
			H264QSVRuntimeUsable:  true,
			QSVScaleRuntimeUsable: true,
		}
	}

	tests := []struct {
		name   string
		mutate func(*Capabilities)
		want   bool
	}{
		{
			name: "supported",
			want: true,
		},
		{
			name: "not probed",
			mutate: func(c *Capabilities) {
				c.Probed = false
			},
		},
		{
			name: "missing h264_qsv encoder",
			mutate: func(c *Capabilities) {
				delete(c.Encoders, "h264_qsv")
			},
		},
		{
			name: "h264_qsv runtime failed",
			mutate: func(c *Capabilities) {
				c.H264QSVRuntimeUsable = false
			},
		},
		{
			name: "missing qsv hwaccel",
			mutate: func(c *Capabilities) {
				c.HWAccels = map[string]bool{}
			},
		},
		{
			name: "missing scale_qsv filter",
			mutate: func(c *Capabilities) {
				c.Filters = map[string]bool{}
			},
		},
		{
			name: "scale runtime failed",
			mutate: func(c *Capabilities) {
				c.QSVScaleRuntimeUsable = false
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caps := base()
			if tt.mutate != nil {
				tt.mutate(&caps)
			}

			got := caps.SupportsIntelQSVScale()
			must.Eq(t, "SupportsIntelQSVScale()", got, tt.want)
		})
	}
}

func TestSupportsAppleVTTonemapRequiresTheRuntimeProbe(t *testing.T) {
	base := func() Capabilities {
		return Capabilities{
			Probed:                      true,
			Encoders:                    map[string]bool{"h264_videotoolbox": true},
			Filters:                     map[string]bool{"hwupload": true, "scale_vt": true},
			AppleVTTonemapRuntimeUsable: true,
		}
	}

	tests := []struct {
		name   string
		mutate func(*Capabilities)
		want   bool
	}{
		{name: "supported", want: true},
		{name: "not probed", mutate: func(c *Capabilities) { c.Probed = false }},
		{name: "missing h264_videotoolbox encoder", mutate: func(c *Capabilities) { c.Encoders = map[string]bool{} }},
		{name: "missing hwupload filter", mutate: func(c *Capabilities) { delete(c.Filters, "hwupload") }},
		{name: "missing scale_vt filter", mutate: func(c *Capabilities) { delete(c.Filters, "scale_vt") }},
		{name: "runtime probe failed", mutate: func(c *Capabilities) { c.AppleVTTonemapRuntimeUsable = false }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caps := base()
			if tt.mutate != nil {
				tt.mutate(&caps)
			}

			got := caps.SupportsAppleVTTonemap()
			must.Eq(t, "SupportsAppleVTTonemap()", got, tt.want)
		})
	}
}

func TestResolveHLSDeviceScenarios(t *testing.T) {
	tests := []struct {
		name           string
		configured     string
		caps           Capabilities
		wantConfigured string
		wantEffective  string
		wantReason     string
	}{
		{
			name:           "blank defaults to CPU",
			configured:     "  ",
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
		},
		{
			name:           "CPU is normalized",
			configured:     " CPU ",
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
		},
		{
			name:           "unprobed NVIDIA remains configured",
			configured:     " NVIDIA ",
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
		},
		{
			name:           "missing NVENC",
			configured:     helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			caps:           Capabilities{Probed: true},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantReason:     "does not list h264_nvenc",
		},
		{
			name:       "NVENC runtime probe failed",
			configured: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			caps: Capabilities{
				Probed:                 true,
				Encoders:               map[string]bool{"h264_nvenc": true},
				H264NVENCRuntimeUsable: false,
				H264NVENCProbeError:    "no capable devices",
			},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantReason:     "runtime probe failed: no capable devices",
		},
		{
			name:       "usable NVENC",
			configured: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			caps: Capabilities{
				Probed:                 true,
				Encoders:               map[string]bool{"h264_nvenc": true},
				H264NVENCRuntimeUsable: true,
			},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
		},
		{
			name:           "missing QSV",
			configured:     helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
			caps:           Capabilities{Probed: true},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantReason:     "does not list h264_qsv",
		},
		{
			name:       "QSV runtime probe failed",
			configured: helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
			caps: Capabilities{
				Probed:               true,
				Encoders:             map[string]bool{"h264_qsv": true},
				H264QSVRuntimeUsable: false,
				H264QSVProbeError:    "no qsv device",
			},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantReason:     "runtime probe failed: no qsv device",
		},
		{
			name:       "usable QSV",
			configured: helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
			caps: Capabilities{
				Probed:               true,
				Encoders:             map[string]bool{"h264_qsv": true},
				H264QSVRuntimeUsable: true,
			},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
		},
		{
			name:           "missing VideoToolbox",
			configured:     helpers.HARDWARE_ACCELERATION_DEVICE_APPLE,
			caps:           Capabilities{Probed: true},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_APPLE,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantReason:     "does not list h264_videotoolbox",
		},
		{
			name:       "usable VideoToolbox",
			configured: helpers.HARDWARE_ACCELERATION_DEVICE_APPLE,
			caps: Capabilities{
				Probed:   true,
				Encoders: map[string]bool{"h264_videotoolbox": true},
			},
			wantConfigured: helpers.HARDWARE_ACCELERATION_DEVICE_APPLE,
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_APPLE,
		},
		{
			name:           "unknown falls back",
			configured:     " Mystery ",
			caps:           Capabilities{Probed: true},
			wantConfigured: "mystery",
			wantEffective:  helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantReason:     "unknown hardware acceleration device",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision := ResolveHLSDevice(tt.configured, tt.caps)
			if decision.Configured != tt.wantConfigured {
				t.Fatalf("Configured = %q, want %q", decision.Configured, tt.wantConfigured)
			}
			if decision.Effective != tt.wantEffective {
				t.Fatalf("Effective = %q, want %q", decision.Effective, tt.wantEffective)
			}
			if !strings.Contains(decision.Reason, tt.wantReason) {
				t.Fatalf("Reason = %q, want substring %q", decision.Reason, tt.wantReason)
			}
			ffmpegError := tt.caps.H264NVENCProbeError + tt.caps.H264QSVProbeError
			must.Eq(t, "PublicReason", decision.PublicReason, strings.TrimSuffix(decision.Reason, ": "+ffmpegError))
		})
	}
}

func TestCapabilityLookupsNormalizeNamesAndHandleNilMaps(t *testing.T) {
	caps := Capabilities{
		Encoders: map[string]bool{"h264_nvenc": true},
		Filters:  map[string]bool{"scale_cuda": true},
		HWAccels: map[string]bool{"cuda": true},
	}

	if !caps.SupportsEncoder(" H264_NVENC ") || !caps.SupportsFilter(" SCALE_CUDA ") || !caps.SupportsHWAccel(" CUDA ") {
		t.Fatal("capability names were not normalized")
	}

	empty := Capabilities{}
	if empty.SupportsEncoder("x") || empty.SupportsFilter("x") || empty.SupportsHWAccel("x") {
		t.Fatal("nil capability maps reported support")
	}
}

func TestCapabilityParsersHandleHeadersMalformedRowsAndCase(t *testing.T) {
	named := parseFFmpegNamedRows(`
Encoders:
 V..... H264_NVENC description
 V..... h264_qsv Intel encoder
 ... SCALE_CUDA V->V
 -bad rejected
 X
 .. name=value malformed
`)
	for _, want := range []string{"h264_nvenc", "h264_qsv", "scale_cuda"} {
		if !named[want] {
			t.Fatalf("missing %q in parsed named rows: %#v", want, named)
		}
	}
	if named["rejected"] || named["name=value"] {
		t.Fatalf("malformed rows were accepted: %#v", named)
	}

	hwaccels := parseFFmpegHWAccels("Hardware acceleration methods:\n CUDA \nQSV\n\n")
	if !hwaccels["cuda"] || !hwaccels["qsv"] || len(hwaccels) != 2 {
		t.Fatalf("parsed hardware accelerators = %#v", hwaccels)
	}
}

// fakeFFmpegVersionBanner stands in for the `-version` output that New hands
// to probeCapabilities.
const fakeFFmpegVersionBanner = "ffmpeg version 7.0.2-Jellyfin Copyright (c) 2000-2024 the FFmpeg developers\n"

func probeCapabilities(bin, versionOutput string) Capabilities {
	return newCapabilityChecks(bin, versionOutput).run(context.Background(), ffmpegProbeTimeout)
}

func startupProbe(bin string) probeFunc {
	return newCapabilityChecks(bin, "").probe(context.Background(), ffmpegProbeTimeout)
}

func fullCapabilityProbeFake(t *testing.T, runtimeExit int, logPath string) string {
	t.Helper()
	runtimeResult := "exit 0"
	if runtimeExit != 0 {
		runtimeResult = "printf '%0300d' 0 >&2\nexit " + strconv.Itoa(runtimeExit)
	}
	body := fakebin.CallLogLine(logPath) + `
if [ "$1" = "-encoders" ]; then
  printf '%s\n' ' V..... h264_nvenc NVIDIA' ' V..... h264_qsv Intel' ' V..... libx264 CPU'
  exit 0
fi
if [ "$1" = "-filters" ]; then
  printf '%s\n' ' ... hwupload V->V' ' ... scale_cuda V->V' ' ... tonemap_cuda V->V' ' ... scale_qsv V->V'
  exit 0
fi
if [ "$1" = "-hwaccels" ]; then
  printf '%s\n' 'Hardware acceleration methods:' 'cuda' 'qsv'
  exit 0
fi
` + runtimeResult + "\n"
	return fakebin.Write(t, "probe ffmpeg", body)
}

func TestProbeCapabilitiesSuccessfulStaticAndRuntimeProbes(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "probes.log")
	script := fullCapabilityProbeFake(t, 0, logPath)

	caps := probeCapabilities(script, fakeFFmpegVersionBanner)
	if !caps.Probed || !caps.SupportsEncoder("h264_nvenc") || !caps.SupportsEncoder("h264_qsv") {
		t.Fatalf("encoder capabilities were not orchestrated: %#v", caps)
	}
	if !caps.SupportsFilter("scale_cuda") || !caps.SupportsHWAccel("qsv") {
		t.Fatalf("filter/hwaccel capabilities were not orchestrated: %#v", caps)
	}
	if caps.Version != "7.0.2-Jellyfin" {
		t.Fatalf("Version = %q, want the token from the -version banner", caps.Version)
	}
	if !caps.H264NVENCRuntimeUsable || !caps.NvidiaCUDAScaleRuntimeUsable {
		t.Fatalf("NVENC/CUDA runtime probes did not succeed: %#v", caps)
	}
	if !caps.NvidiaCUDATonemapRuntimeUsable || !caps.H264QSVRuntimeUsable || !caps.QSVScaleRuntimeUsable {
		t.Fatalf("tone-map/QSV runtime probes did not succeed: %#v", caps)
	}

	// NVENC refuses an H.264 frame below a minimum that depends on the GPU
	// and driver; 145x49 is the one the QA server's GTX 1660 SUPER enforces.
	// A probe that hands it a smaller frame fails on hardware that works, and
	// the only symptom is that every transcode quietly runs on libx264. The
	// frame each probe encodes is its lavfi source, or the scale_cuda output
	// when the chain rescales it.
	const nvencMinWidth, nvencMinHeight = 145, 49
	sourceSize := regexp.MustCompile(`testsrc2=s=(\d+)x(\d+)`)
	scaledHeight := regexp.MustCompile(`scale_cuda=w=-2:h=(\d+)`)
	nvencProbes := 0
	for _, line := range fakebin.ReadLog(t, logPath) {
		isNVENCProbe := strings.Contains(line, "-c:v h264_nvenc") && strings.Contains(line, "testsrc2")
		if !isNVENCProbe {
			continue
		}
		nvencProbes++

		size := sourceSize.FindStringSubmatch(line)
		if size == nil {
			t.Fatalf("NVENC probe has no sized source: %s", line)
		}
		width, _ := strconv.Atoi(size[1])
		height, _ := strconv.Atoi(size[2])
		scaled := scaledHeight.FindStringSubmatch(line)
		if scaled != nil {
			scaledTo, _ := strconv.Atoi(scaled[1])
			width = width * scaledTo / height
			height = scaledTo
		}

		belowMinimum := width < nvencMinWidth || height < nvencMinHeight
		if belowMinimum {
			t.Errorf("NVENC probe encodes %dx%d, below the %dx%d minimum: %s",
				width, height, nvencMinWidth, nvencMinHeight, line)
		}
	}
	if nvencProbes != 3 {
		t.Fatalf("found %d NVENC runtime probes, want encode, CUDA scale, and CUDA tone-map", nvencProbes)
	}
}

// tonemap_cuda only accepts a PQ or HLG frame; an untagged lavfi frame made
// the probe fail on every GPU, whatever the hardware could do.
func TestNvidiaToneMapProbeTagsItsFrameAsHDR(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "tonemap.log")
	script := fakebin.Write(t, "probe ffmpeg", fakebin.ArgsLogLine(logPath)+"exit 0\n")

	err := probeNvidiaCUDATonemap(startupProbe(script))
	must.NoErr(t, err, "tone-map probe against a fake that accepts it")
	args := fakebin.ReadLog(t, logPath)
	filterIndex := slices.Index(args, "-vf")
	if filterIndex < 0 || filterIndex+1 >= len(args) {
		t.Fatalf("tone-map probe has no filter chain: %q", args)
	}
	chain := args[filterIndex+1]
	tagIndex := strings.Index(chain, "color_trc=smpte2084")
	tonemapIndex := strings.Index(chain, "tonemap_cuda=")
	taggedFirst := tagIndex >= 0 && tagIndex < tonemapIndex
	if !taggedFirst {
		t.Fatalf("tone-map probe does not tag its frame as PQ before tonemap_cuda: %s", chain)
	}
}

func TestProbeCapabilitiesMissingPrerequisitesSuppressesFilterRuntimeProbes(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "probes.log")
	body := fakebin.CallLogLine(logPath) + `
if [ "$1" = "-encoders" ]; then
  printf '%s\n' ' V..... h264_nvenc NVIDIA' ' V..... h264_qsv Intel'
fi
exit 0
`
	script := fakebin.Write(t, "probe ffmpeg", body)

	caps := probeCapabilities(script, fakeFFmpegVersionBanner)
	if !caps.H264NVENCRuntimeUsable || !caps.H264QSVRuntimeUsable {
		t.Fatalf("encoder runtime probes should succeed in the fake: %#v", caps)
	}
	if caps.NvidiaCUDAScaleRuntimeUsable || caps.NvidiaCUDATonemapRuntimeUsable || caps.QSVScaleRuntimeUsable {
		t.Fatalf("filter runtime probes ran without prerequisites: %#v", caps)
	}

	invocations := fakebin.ReadLog(t, logPath)
	usedHWDevice := slices.ContainsFunc(invocations, func(line string) bool {
		return strings.Contains(line, "-init_hw_device")
	})
	if usedHWDevice {
		t.Fatalf("hardware filter runtime probe was not suppressed:\n%s", strings.Join(invocations, "\n"))
	}
}

func TestProbeCapabilitiesRecordsBoundedEncoderDiagnostics(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "probes.log")
	script := fullCapabilityProbeFake(t, 7, logPath)

	caps := probeCapabilities(script, fakeFFmpegVersionBanner)
	if caps.H264NVENCRuntimeUsable || caps.H264QSVRuntimeUsable {
		t.Fatalf("failing encoder runtime probes reported usable: %#v", caps)
	}
	if caps.H264NVENCProbeError == "" || caps.H264QSVProbeError == "" {
		t.Fatalf("encoder diagnostics were not retained: %#v", caps)
	}
	if len(caps.H264NVENCProbeError) > 240 || len(caps.H264QSVProbeError) > 240 {
		t.Fatalf("encoder diagnostics were not bounded: nvenc=%d qsv=%d", len(caps.H264NVENCProbeError), len(caps.H264QSVProbeError))
	}
}

// -version passed, so the server starts; every later run dies the same way.
func TestProbeCapabilitiesReportsOnceThatFFmpegCannotRun(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "probes.log")
	script := fakebin.Write(t, "broken ffmpeg", fakebin.CallLogLine(logPath)+`
case "$*" in
  *-hide_banner*) ;;
  *) printf 'configuration: %0300d\n' 0 >&2 ;;
esac
echo 'libva.so.2: cannot open shared object file' >&2
exit 127
`)

	caps := probeCapabilities(script, fakeFFmpegVersionBanner)
	if len(caps.ProbeFailures) != 1 {
		t.Fatalf("ProbeFailures = %+v, want the encoder list alone", caps.ProbeFailures)
	}
	failure := caps.ProbeFailures[0]
	if failure.Check != "encoder list" || !strings.Contains(failure.Error, "libva.so.2: cannot open") {
		t.Fatalf("failure = %+v, want the encoder list with FFmpeg's own reason", failure)
	}
	runs := len(fakebin.ReadLog(t, logPath))
	if runs != 1 {
		t.Fatalf("FFmpeg ran %d times, want 1", runs)
	}

	for _, device := range []string{
		helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
		helpers.HARDWARE_ACCELERATION_DEVICE_INTEL,
		helpers.HARDWARE_ACCELERATION_DEVICE_APPLE,
	} {
		decision := ResolveHLSDevice(device, caps)
		must.Eq(t, device+" effective device", decision.Effective, helpers.HARDWARE_ACCELERATION_DEVICE_CPU)
		must.Eq(t, device+" reason", decision.Reason, "ffmpeg could not list its encoders")
	}
}

func TestProbeCapabilitiesKeepsWhatOneFailedCheckDoesNotDecide(t *testing.T) {
	appleFFmpeg := fakebin.Write(t, "apple ffmpeg", `
case "$1" in
  -encoders) echo ' V..... h264_videotoolbox VideoToolbox' ;;
  -filters) printf '%s\n' ' ... hwupload V->V' ' ... scale_vt V->V' ;;
esac
`)
	allFFmpeg := fullCapabilityProbeFake(t, 0, filepath.Join(t.TempDir(), "probes.log"))

	type usable struct{ nvenc, cudaScale, cudaTonemap, qsv, qsvScale, apple, appleTonemap bool }
	tests := []struct {
		name      string
		ffmpeg    string
		broken    string
		wantCheck string
		want      usable
	}{
		{name: "nothing", ffmpeg: allFFmpeg, broken: "none",
			want: usable{nvenc: true, cudaScale: true, cudaTonemap: true, qsv: true, qsvScale: true}},
		{name: "filter list", ffmpeg: allFFmpeg, broken: "-filters*", wantCheck: "filter list",
			want: usable{nvenc: true, qsv: true}},
		{name: "hardware list", ffmpeg: allFFmpeg, broken: "-hwaccels*", wantCheck: "hardware acceleration list",
			want: usable{nvenc: true, qsv: true}},
		{name: "CUDA scaling", ffmpeg: allFFmpeg, broken: "*scale_cuda*", wantCheck: "CUDA scaling",
			want: usable{nvenc: true, qsv: true, qsvScale: true}},
		{name: "CUDA tone mapping", ffmpeg: allFFmpeg, broken: "*tonemap_cuda*", wantCheck: "CUDA tone mapping",
			want: usable{nvenc: true, cudaScale: true, qsv: true, qsvScale: true}},
		{name: "QSV scaling", ffmpeg: allFFmpeg, broken: "*scale_qsv*", wantCheck: "QSV scaling",
			want: usable{nvenc: true, cudaScale: true, cudaTonemap: true, qsv: true}},
		{name: "VideoToolbox tone mapping", ffmpeg: appleFFmpeg, broken: "*scale_vt*", wantCheck: "VideoToolbox tone mapping",
			want: usable{apple: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			script := fakebin.Write(t, "probe ffmpeg", `
case "$*" in
  `+tt.broken+`) echo 'broken here' >&2; exit 3 ;;
esac
exec `+fakebin.Quote(tt.ffmpeg)+` "$@"
`)

			caps := probeCapabilities(script, fakeFFmpegVersionBanner)
			effective := func(device string) bool {
				return ResolveHLSDevice(device, caps).Effective == device
			}
			must.Eq(t, "usable hardware", usable{
				nvenc:        effective(helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA),
				cudaScale:    caps.SupportsNvidiaCUDAFilters(false),
				cudaTonemap:  caps.SupportsNvidiaCUDAFilters(true),
				qsv:          effective(helpers.HARDWARE_ACCELERATION_DEVICE_INTEL),
				qsvScale:     caps.SupportsIntelQSVScale(),
				apple:        effective(helpers.HARDWARE_ACCELERATION_DEVICE_APPLE),
				appleTonemap: caps.SupportsAppleVTTonemap(),
			}, tt.want)

			var want []ProbeFailure
			if tt.wantCheck != "" {
				want = []ProbeFailure{{Check: tt.wantCheck, Error: "exit status 3: broken here"}}
			}
			if !slices.Equal(caps.ProbeFailures, want) {
				t.Fatalf("ProbeFailures = %+v, want %+v", caps.ProbeFailures, want)
			}
		})
	}
}

// A disk or GPU driver that was slow at startup used to cost hardware encoding
// until the next start.
func TestRecheckCapabilitiesRepeatsOnlyWhatTimedOut(t *testing.T) {
	const nvencCheck = "-v error -f lavfi -i " + nvidiaProbeSource + " -frames:v 1 -c:v h264_nvenc -f null -"
	for _, tt := range []struct{ name, stuckCheck string }{
		{name: "encoder list", stuckCheck: "-encoders -hide_banner"},
		{name: "NVENC", stuckCheck: nvencCheck},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "probes.log")
			slow := filepath.Join(t.TempDir(), "slow")
			must.NoErr(t, os.WriteFile(slow, nil, 0o600), "mark the machine slow")
			ready := fullCapabilityProbeFake(t, 0, logPath)
			script := fakebin.Write(t, "slow ffmpeg", `
if [ "$*" = '`+tt.stuckCheck+`' ] && [ -e `+fakebin.Quote(slow)+` ]; then
  exec sleep 60
fi
case "$*" in
  *scale_qsv*) echo 'no qsv device' >&2; echo "$*" >> `+fakebin.Quote(logPath)+`; exit 3 ;;
esac
exec `+fakebin.Quote(ready)+` "$@"
`)
			checks := newCapabilityChecks(script, fakeFFmpegVersionBanner)
			started := time.Now()
			f := &ffmpeg{bin: script, checks: checks, capabilities: checks.run(t.Context(), 2*time.Second)}
			if time.Since(started) > 30*time.Second {
				t.Fatalf("the first run ignored its limit: %s", time.Since(started))
			}
			nvidia := helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA
			before := ResolveHLSDevice(nvidia, f.Capabilities())
			must.Eq(t, "effective device of a slow start", before.Effective, helpers.HARDWARE_ACCELERATION_DEVICE_CPU)

			shutdown, cancel := context.WithCancel(t.Context())
			cancel()
			must.Eq(t, "a recheck cut off by shutdown", f.RecheckCapabilities(shutdown), false)
			must.Eq(t, "device after a cut recheck", ResolveHLSDevice(nvidia, f.Capabilities()), before)

			must.NoErr(t, os.Remove(slow), "let the machine answer")
			var playback sync.WaitGroup
			playback.Go(func() {
				for range 100 {
					_ = f.Capabilities()
				}
			})
			must.Eq(t, "recheck", f.RecheckCapabilities(t.Context()), true)
			playback.Wait()

			caps := f.Capabilities()
			must.Eq(t, "device after the recheck", ResolveHLSDevice(nvidia, caps).Effective, nvidia)
			must.Eq(t, "CUDA tone mapping", caps.SupportsNvidiaCUDAFilters(true), true)
			must.Eq(t, "version", caps.Version, "7.0.2-Jellyfin")
			want := []ProbeFailure{{Check: "QSV scaling", Error: "exit status 3: no qsv device"}}
			if !slices.Equal(caps.ProbeFailures, want) {
				t.Fatalf("ProbeFailures = %+v, want %+v", caps.ProbeFailures, want)
			}

			must.Eq(t, "a recheck with nothing left to ask", f.RecheckCapabilities(t.Context()), false)
			runs := fakebin.ReadLog(t, logPath)
			slices.Sort(runs)
			unique := slices.Compact(slices.Clone(runs))
			if len(runs) != 8 || len(unique) != 8 {
				t.Fatalf("answered checks ran again: %q", runs)
			}
		})
	}
}

// IGLOO_FFMPEG_PATH may name a wrapper script whose child outlives it with the
// output pipe open. That held up shutdown during a second try, and startup after
// a check that had passed.
func TestProbesDoNotWaitForAChildThatHoldsThePipe(t *testing.T) {
	const list = " V..... h264_nvenc NVIDIA"
	for _, tt := range []struct {
		name, wrapperEnd string
		run              func(ctx context.Context, script string) error
	}{
		{name: "canceled second try", wrapperEnd: "wait", run: func(ctx context.Context, script string) error {
			checks := newCapabilityChecks(script, fakeFFmpegVersionBanner)
			checks.unanswered = true
			f := &ffmpeg{bin: script, checks: checks}
			rechecked := f.RecheckCapabilities(ctx)
			if rechecked || f.Capabilities().Probed {
				return errors.New("a canceled second try was adopted")
			}
			return nil
		}},
		{name: "check that passed", wrapperEnd: "exit 0", run: func(ctx context.Context, script string) error {
			output, err := mediabin.RunCheck(ctx, script, "-encoders")
			if err != nil || strings.TrimRight(output, "\n") != list {
				return fmt.Errorf("output = %q, error = %v; want the list", output, err)
			}
			return nil
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pids := filepath.Join(t.TempDir(), "pids")
			script := fakebin.Write(t, "wrapped ffmpeg", `
echo '`+list+`'
sleep 60 &
echo "$$ $!" > `+fakebin.Quote(pids+".tmp")+`
mv `+fakebin.Quote(pids+".tmp")+" "+fakebin.Quote(pids)+`
`+tt.wrapperEnd+`
`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- tt.run(ctx, script) }()

			deadline := time.Now().Add(testProcessTimeout)
			raw, err := os.ReadFile(pids)
			for err != nil && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
				raw, err = os.ReadFile(pids)
			}
			must.NoErr(t, err, "read pids")
			var wrapper, child int
			_, err = fmt.Sscan(string(raw), &wrapper, &child)
			must.NoErr(t, err, "parse pids")
			defer func() { _ = syscall.Kill(child, syscall.SIGKILL) }()

			// The passed check is canceled too, while it waits for the pipe.
			for tt.wrapperEnd != "wait" && syscall.Kill(wrapper, 0) == nil && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			select {
			case err = <-done:
				must.NoErr(t, err, tt.name)
			case <-time.After(mediabin.CheckWaitDelay + testProcessTimeout):
				t.Fatal("still waiting for the child's pipe")
			}
			must.NoErr(t, syscall.Kill(child, 0), "the child still holds the pipe")
		})
	}
}

func TestCompactProbeError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "success is empty"},
		{name: "surrounding whitespace is trimmed", err: errors.New("  no device \n"), want: "no device"},
		{name: "long diagnostics are cut at 240 bytes", err: errors.New(strings.Repeat("x", 300)), want: strings.Repeat("x", 240)},
		{name: "a cut keeps the beginning and whole characters", err: errors.New("cause: " + strings.Repeat("é", 300)), want: "cause: " + strings.Repeat("é", 116)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := compactProbeError(tt.err); got != tt.want {
				t.Fatalf("compactProbeError() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRuntimeFilterProbesFailOnNonzeroExit(t *testing.T) {
	script := fakebin.Write(t, "probe ffmpeg", "printf '%s\\n' unavailable >&2\nexit 8\n")
	if probeNvidiaCUDAScale(startupProbe(script)) == nil {
		t.Fatal("failed CUDA scale probe reported usable")
	}
	if probeNvidiaCUDATonemap(startupProbe(script)) == nil {
		t.Fatal("failed CUDA tone-map probe reported usable")
	}
	if probeQSVScale(startupProbe(script)) == nil {
		t.Fatal("failed QSV scale probe reported usable")
	}
}

func TestRunFFmpegProbeContextTimesOut(t *testing.T) {
	script := fakebin.Write(t, "slow ffmpeg", "exec sleep 5\n")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()

	_, err := mediabin.RunCheck(ctx, script, "-version")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline", err)
	}
	if time.Since(started) > time.Second {
		t.Fatalf("context-aware probe did not stop promptly: %s", time.Since(started))
	}
}

func TestRunFFmpegProbeContextReturnsOutputAndNonzeroError(t *testing.T) {
	script := fakebin.Write(t, "bad ffmpeg", "printf '%s\\n' diagnostic >&2\nexit 4\n")

	output, err := mediabin.RunCheck(context.Background(), script, "-version")
	if err == nil {
		t.Fatal("expected nonzero probe error")
	}
	if !strings.Contains(output, "diagnostic") || !strings.Contains(err.Error(), "diagnostic") {
		t.Fatalf("probe output/error lost diagnostics: output=%q err=%v", output, err)
	}
}

// scale_vt was trusted on the strength of the encoder being listed, and the
// chain it was handed (system-memory frames, no upload) could not run on it.
// The probe runs the production chain itself, so a chain the hardware refuses
// costs the hardware tone-map rather than every HDR session on the device.
func TestProbeCapabilitiesGatesAppleToneMapOnTheProductionChain(t *testing.T) {
	appleFake := func(t *testing.T, logPath string, filters string, runtimeExit int) string {
		t.Helper()
		body := fakebin.CallLogLine(logPath) + `
if [ "$1" = "-encoders" ]; then
  printf '%s\n' ' V..... h264_videotoolbox VideoToolbox' ' V..... libx264 CPU'
  exit 0
fi
if [ "$1" = "-filters" ]; then
  printf '%s\n' ` + filters + `
  exit 0
fi
if [ "$1" = "-hwaccels" ]; then
  printf '%s\n' 'Hardware acceleration methods:' 'videotoolbox'
  exit 0
fi
case "$*" in
  *scale_vt*) exit ` + strconv.Itoa(runtimeExit) + ` ;;
esac
exit 0
`
		return fakebin.Write(t, "probe ffmpeg", body)
	}
	bothFilters := `' ... hwupload V->V' ' ... scale_vt V->V'`

	t.Run("a passing probe enables scale_vt", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "probes.log")
		caps := probeCapabilities(appleFake(t, logPath, bothFilters, 0), fakeFFmpegVersionBanner)
		if !caps.AppleVTTonemapRuntimeUsable || !caps.SupportsAppleVTTonemap() {
			t.Fatalf("scale_vt probe passed but the chain is not enabled: %#v", caps)
		}

		var probe string
		for _, line := range fakebin.ReadLog(t, logPath) {
			if strings.Contains(line, "scale_vt") {
				probe = line
			}
		}
		chain := hlsAppleVTTonemapFilter(appleProbeHeight)
		wantParts := []string{
			"-init_hw_device videotoolbox=" + hlsAppleVTDeviceName,
			"-filter_hw_device " + hlsAppleVTDeviceName,
			"color_trc=smpte2084",
			chain,
			"-c:v h264_videotoolbox",
		}
		for _, part := range wantParts {
			if !strings.Contains(probe, part) {
				t.Fatalf("scale_vt probe %q is missing %q", probe, part)
			}
		}
		taggedFirst := strings.Index(probe, "color_trc=smpte2084") < strings.Index(probe, chain)
		if !taggedFirst {
			t.Fatalf("scale_vt probe does not tag its frame as PQ before the chain: %s", probe)
		}
	})

	t.Run("a failing probe keeps the tone-map in software", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "probes.log")
		caps := probeCapabilities(appleFake(t, logPath, bothFilters, 1), fakeFFmpegVersionBanner)
		if caps.AppleVTTonemapRuntimeUsable || caps.SupportsAppleVTTonemap() {
			t.Fatalf("scale_vt enabled although its probe failed: %#v", caps)
		}
	})

	t.Run("a build without scale_vt is not probed", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "probes.log")
		caps := probeCapabilities(appleFake(t, logPath, `' ... hwupload V->V'`, 0), fakeFFmpegVersionBanner)
		if caps.AppleVTTonemapRuntimeUsable {
			t.Fatalf("scale_vt probe ran without the filter: %#v", caps)
		}
		ranProbe := slices.ContainsFunc(fakebin.ReadLog(t, logPath), func(line string) bool {
			return strings.Contains(line, "scale_vt")
		})
		if ranProbe {
			t.Fatal("scale_vt runtime probe ran although the build does not list the filter")
		}
	})
}
