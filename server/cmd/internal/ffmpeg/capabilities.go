package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/mediabin"
)

const (
	ffmpegProbeTimeout = 5 * time.Second
	// Nothing waits for the second try, so it can outlast a cold disk or a GPU
	// driver that is still loading.
	ffmpegRecheckTimeout = time.Minute
	// How long an ended check waits for its output pipe, which a child of a
	// wrapper script can hold open. Shutdown waits for the second try.
	ffmpegProbeWaitDelay = 2 * time.Second
)

// Stable on purpose: an unreadable banner must not churn the remux-safety
// fingerprints that embed it.
const ffmpegUnknownVersion = "unknown"

type Capabilities struct {
	Probed bool
	// Identifies the muxer behind a remux-safety verdict, so a binary swap
	// invalidates verdicts it did not produce.
	Version                        string
	Encoders                       map[string]bool
	Filters                        map[string]bool
	HWAccels                       map[string]bool
	H264NVENCRuntimeUsable         bool
	H264NVENCProbeError            string
	NvidiaCUDAScaleRuntimeUsable   bool
	NvidiaCUDATonemapRuntimeUsable bool
	H264QSVRuntimeUsable           bool
	H264QSVProbeError              string
	QSVScaleRuntimeUsable          bool
	AppleVTTonemapRuntimeUsable    bool
	// The encoder list could not be read, so an absent encoder says nothing about
	// the build.
	EncodersUnknown bool
	// For the startup log; the two encode probes keep their errors above.
	ProbeFailures []ProbeFailure
}

type ProbeFailure struct {
	Check string
	Error string
}

type HLSDeviceDecision struct {
	Configured string
	Effective  string
	// For the log and administrators: FFmpeg's own error can name local paths.
	Reason string
	// Reason without FFmpeg's error.
	PublicReason string
}

// Every capability map read and write goes through this: a key spelled
// differently from its Supports* lookup silently demotes playback to the CPU
// path.
func normalizeCapabilityName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func (c Capabilities) SupportsEncoder(name string) bool {
	return c.Encoders[normalizeCapabilityName(name)]
}

func cloneCapabilities(source Capabilities) Capabilities {
	cloned := source
	cloned.Encoders = maps.Clone(source.Encoders)
	cloned.Filters = maps.Clone(source.Filters)
	cloned.HWAccels = maps.Clone(source.HWAccels)
	cloned.ProbeFailures = slices.Clone(source.ProbeFailures)
	return cloned
}

func (c Capabilities) SupportsFilter(name string) bool {
	return c.Filters[normalizeCapabilityName(name)]
}

func (c Capabilities) SupportsHWAccel(name string) bool {
	return c.HWAccels[normalizeCapabilityName(name)]
}

func (c Capabilities) SupportsNvidiaCUDAFilters(tonemap bool) bool {
	if !c.Probed {
		return false
	}
	if !c.SupportsEncoder("h264_nvenc") ||
		!c.H264NVENCRuntimeUsable ||
		!c.SupportsHWAccel("cuda") ||
		!c.SupportsFilter("hwupload") ||
		!c.SupportsFilter("scale_cuda") ||
		!c.NvidiaCUDAScaleRuntimeUsable {
		return false
	}
	if !tonemap {
		return true
	}
	return c.SupportsFilter("tonemap_cuda") && c.NvidiaCUDATonemapRuntimeUsable
}

func (c Capabilities) SupportsIntelQSVScale() bool {
	if !c.Probed {
		return false
	}
	return c.SupportsEncoder("h264_qsv") &&
		c.H264QSVRuntimeUsable &&
		c.QSVScaleRuntimeUsable &&
		c.SupportsHWAccel("qsv") &&
		c.SupportsFilter("scale_qsv")
}

// Listing the filter proves nothing about the chain, so the runtime probe
// decides.
func (c Capabilities) SupportsAppleVTTonemap() bool {
	if !c.Probed {
		return false
	}
	return c.SupportsEncoder("h264_videotoolbox") &&
		c.SupportsFilter("hwupload") &&
		c.SupportsFilter("scale_vt") &&
		c.AppleVTTonemapRuntimeUsable
}

func (c Capabilities) missingEncoderReason(encoder string) string {
	if c.EncodersUnknown {
		return "ffmpeg could not list its encoders"
	}
	return "ffmpeg does not list " + encoder
}

func ResolveHLSDevice(configured string, caps Capabilities) HLSDeviceDecision {
	cfg := normalizeCapabilityName(configured)
	if cfg == "" {
		cfg = helpers.HARDWARE_ACCELERATION_DEVICE_CPU
	}

	decision := HLSDeviceDecision{Configured: cfg, Effective: cfg}
	refuse := func(reason string) {
		decision.Effective = helpers.HARDWARE_ACCELERATION_DEVICE_CPU
		decision.Reason = reason
		decision.PublicReason = reason
	}

	switch cfg {
	case helpers.HARDWARE_ACCELERATION_DEVICE_CPU:
		return decision
	case helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA, helpers.HARDWARE_ACCELERATION_DEVICE_INTEL:
		if !caps.Probed {
			return decision
		}
		encoder, usable, probeError := "h264_nvenc", caps.H264NVENCRuntimeUsable, caps.H264NVENCProbeError
		if cfg == helpers.HARDWARE_ACCELERATION_DEVICE_INTEL {
			encoder, usable, probeError = "h264_qsv", caps.H264QSVRuntimeUsable, caps.H264QSVProbeError
		}
		switch {
		case !caps.SupportsEncoder(encoder):
			refuse(caps.missingEncoderReason(encoder))
		case !usable:
			refuse(encoder + " runtime probe failed")
			if probeError != "" {
				decision.Reason += ": " + probeError
			}
		}
	case helpers.HARDWARE_ACCELERATION_DEVICE_APPLE:
		if caps.Probed && !caps.SupportsEncoder("h264_videotoolbox") {
			refuse(caps.missingEncoderReason("h264_videotoolbox"))
		}
	default:
		refuse(fmt.Sprintf("unknown hardware acceleration device %q", configured))
	}
	return decision
}

func (c *Capabilities) passed(check string, err error) bool {
	if err == nil {
		return true
	}
	c.ProbeFailures = append(c.ProbeFailures, ProbeFailure{Check: check, Error: compactProbeError(err)})
	return false
}

type probeFunc func(args ...string) (output string, err error)

type probeAnswer struct {
	output string
	err    error
}

// capabilityChecks keeps every answer FFmpeg gave, so a second run repeats only
// the checks that timed out and cannot lose one that passed.
type capabilityChecks struct {
	bin string
	// The banner the caller already ran, reused so startup does not invoke it
	// twice.
	versionOutput string
	answers       map[string]probeAnswer
	unanswered    bool
}

func newCapabilityChecks(bin, versionOutput string) *capabilityChecks {
	return &capabilityChecks{bin: bin, versionOutput: versionOutput, answers: map[string]probeAnswer{}}
}

// limit applies to each check, not to all of them together.
func (c *capabilityChecks) probe(ctx context.Context, limit time.Duration) probeFunc {
	return func(args ...string) (string, error) {
		check := strings.Join(args, " ")
		answer, answered := c.answers[check]
		if answered {
			return answer.output, answer.err
		}

		probeCtx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		output, err := runFFmpegProbeContext(probeCtx, c.bin, args...)
		unanswered := err != nil && probeCtx.Err() != nil
		if unanswered {
			c.unanswered = true
			return output, fmt.Errorf("no answer within %s: %w", limit, err)
		}
		c.answers[check] = probeAnswer{output: output, err: err}
		return output, err
	}
}

func (c *capabilityChecks) run(ctx context.Context, limit time.Duration) Capabilities {
	c.unanswered = false
	probe := c.probe(ctx, limit)
	caps := Capabilities{
		Probed:   true,
		Version:  parseFFmpegVersion(c.versionOutput),
		Encoders: map[string]bool{},
		Filters:  map[string]bool{},
		HWAccels: map[string]bool{},
	}

	// The banner would fill the bounded error before FFmpeg's own reason.
	encoders, err := probe("-encoders", "-hide_banner")
	if !caps.passed("encoder list", err) {
		// Every hardware path needs a listed encoder, so nothing is left to check.
		caps.EncodersUnknown = true
		return caps
	}
	caps.Encoders = parseFFmpegNamedRows(encoders)

	filters, err := probe("-filters", "-hide_banner")
	if caps.passed("filter list", err) {
		caps.Filters = parseFFmpegNamedRows(filters)
	}

	hwaccels, err := probe("-hwaccels", "-hide_banner")
	if caps.passed("hardware acceleration list", err) {
		caps.HWAccels = parseFFmpegHWAccels(hwaccels)
	}

	if caps.SupportsEncoder("h264_nvenc") {
		err := runEncodeProbe(probe, "", nvidiaProbeSource, "", "h264_nvenc")
		caps.H264NVENCRuntimeUsable, caps.H264NVENCProbeError = err == nil, compactProbeError(err)
		if caps.H264NVENCRuntimeUsable &&
			caps.SupportsHWAccel("cuda") &&
			caps.SupportsFilter("hwupload") &&
			caps.SupportsFilter("scale_cuda") {
			caps.NvidiaCUDAScaleRuntimeUsable = caps.passed("CUDA scaling", probeNvidiaCUDAScale(probe))
		}
		if caps.NvidiaCUDAScaleRuntimeUsable &&
			caps.SupportsFilter("tonemap_cuda") {
			caps.NvidiaCUDATonemapRuntimeUsable = caps.passed("CUDA tone mapping", probeNvidiaCUDATonemap(probe))
		}
	}
	if caps.SupportsEncoder("h264_qsv") {
		err := runEncodeProbe(probe, "", qsvProbeSource, "format=nv12", "h264_qsv")
		caps.H264QSVRuntimeUsable, caps.H264QSVProbeError = err == nil, compactProbeError(err)
		if caps.H264QSVRuntimeUsable &&
			caps.SupportsHWAccel("qsv") &&
			caps.SupportsFilter("scale_qsv") {
			caps.QSVScaleRuntimeUsable = caps.passed("QSV scaling", probeQSVScale(probe))
		}
	}
	if caps.SupportsEncoder("h264_videotoolbox") &&
		caps.SupportsFilter("hwupload") &&
		caps.SupportsFilter("scale_vt") {
		caps.AppleVTTonemapRuntimeUsable = caps.passed("VideoToolbox tone mapping", probeAppleVTTonemap(probe))
	}
	return caps
}

// NVENC rejects H.264 frames below a GPU/driver-dependent minimum (145x49 on a
// GTX 1660 SUPER), so the probe encodes a frame that clears the reported
// minimums; 128x72 failed and sent every transcode to libx264.
const (
	nvidiaProbeSource = "testsrc2=s=256x144:d=0.1"
	nvidiaProbeHeight = "144"
)

func probeNvidiaCUDAScale(probe probeFunc) error {
	filter := "format=nv12,hwupload,scale_cuda=w=-2:h=" + nvidiaProbeHeight + ":format=yuv420p"
	return runEncodeProbe(probe, "cuda="+hlsNvidiaCUDADeviceName, nvidiaProbeSource, filter, "h264_nvenc")
}

// tonemap_cuda refuses a frame with no PQ/HLG transfer, and a lavfi test frame
// has none, so the probe tags it like an HDR10 source.
func probeNvidiaCUDATonemap(probe probeFunc) error {
	filter := "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc," +
		"format=p010le,hwupload,scale_cuda=w=-2:h=" + nvidiaProbeHeight + ":format=p010," +
		"tonemap_cuda=format=yuv420p:p=bt709:t=bt709:m=bt709:tonemap=hable:desat=0"
	return runEncodeProbe(probe, "cuda="+hlsNvidiaCUDADeviceName, nvidiaProbeSource, filter, "h264_nvenc")
}

const qsvProbeSource = "testsrc2=s=128x72:d=0.1"

func probeQSVScale(probe probeFunc) error {
	filter := "format=nv12,hwupload=extra_hw_frames=64,scale_qsv=w=-2:h=72:format=nv12"
	return runEncodeProbe(probe, "qsv="+hlsIntelQSVDeviceName, qsvProbeSource, filter, "h264_qsv")
}

const appleProbeHeight = 144

func probeAppleVTTonemap(probe probeFunc) error {
	filter := "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc," +
		hlsAppleVTTonemapFilter(appleProbeHeight)
	return runEncodeProbe(probe, "videotoolbox="+hlsAppleVTDeviceName, nvidiaProbeSource, filter, "h264_videotoolbox", "-profile:v", "high")
}

// runEncodeProbe encodes one lavfi frame of source with encoder, through filter
// when set and on the hardware device ("type=name") when set.
func runEncodeProbe(probe probeFunc, hwDevice, source, filter, encoder string, encoderArgs ...string) error {
	args := []string{"-v", "error"}
	if hwDevice != "" {
		_, deviceName, _ := strings.Cut(hwDevice, "=")
		args = append(args, "-init_hw_device", hwDevice, "-filter_hw_device", deviceName)
	}
	args = append(args, "-f", "lavfi", "-i", source, "-frames:v", "1")
	if filter != "" {
		args = append(args, "-vf", filter)
	}
	args = append(args, "-c:v", encoder)
	args = append(append(args, encoderArgs...), "-f", "null", "-")
	_, err := probe(args...)
	return err
}

func runFFmpegProbeContext(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := mediabin.Command(ctx, bin, args...)
	cmd.WaitDelay = ffmpegProbeWaitDelay
	output, err := cmd.CombinedOutput()
	// Only a run that exited with 0 by itself ends with this error.
	passed := errors.Is(err, exec.ErrWaitDelay)
	if passed {
		return string(output), nil
	}
	if ctx.Err() != nil {
		return string(output), ctx.Err()
	}
	if err != nil {
		return string(output), fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}

// The result stays stable across probes of the same binary: anything off-shape
// yields ffmpegUnknownVersion, never a partial string.
func parseFFmpegVersion(output string) string {
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if !strings.EqualFold(fields[0], "ffmpeg") || !strings.EqualFold(fields[1], "version") {
			continue
		}
		return fields[2]
	}
	return ffmpegUnknownVersion
}

func parseFFmpegNamedRows(output string) map[string]bool {
	found := map[string]bool{}
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		flags := fields[0]
		if len(flags) < 2 || strings.HasPrefix(flags, "-") {
			continue
		}
		name := normalizeCapabilityName(fields[1])
		if name != "" && !strings.Contains(name, "=") {
			found[name] = true
		}
	}
	return found
}

func parseFFmpegHWAccels(output string) map[string]bool {
	found := map[string]bool{}
	for line := range strings.SplitSeq(output, "\n") {
		name := normalizeCapabilityName(line)
		if name == "" || strings.Contains(name, "hardware acceleration") {
			continue
		}
		found[name] = true
	}
	return found
}

// The beginning is kept because FFmpeg names the cause first ("Cannot load
// libcuda.so.1") and ends with what followed from it.
func compactProbeError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 240 {
		msg = strings.ToValidUTF8(msg[:240], "")
	}
	return msg
}
