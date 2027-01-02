package ffmpeg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"igloo/cmd/internal/helpers"
)

const (
	hlsIntelQSVDeviceName   = "igloo_qsv"
	hlsNvidiaCUDADeviceName = "igloo_cuda"
	hlsAppleVTDeviceName    = "igloo_vt"

	hlsReadrateSpeed           = 4
	hlsReadrateInitialBurstSec = 60
	hlsStderrTailLines         = 20
	hlsStderrScannerBufferSize = 64 * 1024
	hlsStderrScannerMaxToken   = 1024 * 1024
	hlsSDRColorParams          = "setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709"
	// The setparams tag only relabels frames; without this a BT.601 source's
	// reds and greens shift.
	hlsBT601ToBT709Matrix = "in_color_matrix=bt601:out_color_matrix=bt709"
	// Loud surround mixes sum to several dB above full scale in stereo, which
	// players clip. The limiter holds peaks at -1 dBFS and passes quieter audio
	// unchanged; level=0 stops its make-up gain and latency=1 its 5 ms delay.
	hlsStereoDownmixFilter = "aresample=out_chlayout=stereo,alimiter=limit=0.89:level=0:latency=1"
)

// The pinned resampler logs a failed injection but can still exit successfully.
var ErrHLSAudioCompensation = errors.New("HLS audio timestamp compensation failed")

func isExpectedHLSStderrClose(err error) bool {
	return errors.Is(err, os.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
}

// VideoStreamIndex and AudioStreamIndex are absolute ffprobe stream indices,
// used as -map 0:<index>, not per-type ordinals.
type HLSParams struct {
	SourcePath string
	OutDir     string
	// The remux profile copies video; every other profile encodes it.
	Profile          string
	VideoStreamIndex int
	AudioStreamIndex int
	// Device is the effective device ResolveHLSDevice picked, not the
	// configured one.
	Device       string
	CopyVideoTag string
	CopyAudio    bool
	// The default AAC encode mixes a surround source down to stereo.
	DownmixAudio bool
	// Nil keeps the legacy CopyAudio/AAC-stereo arguments.
	AudioProfile *helpers.HLSResolvedAudioProfile
	StartSec     float64
	// Where a copy-video seek lands, as SeekLanding reports it, when explicit
	// audio is to be padded back to it. Nil leaves that audio unpadded.
	SeekLandingSec  *float64
	SkipStartPad    bool // No bounded first audio timestamp for an exact start.
	TonemapHDR      bool // true when source is HDR and the profile requires SDR output
	Deinterlace     bool // true when the scanned field_order marks the source interlaced
	SourceFrameRate float64
	Capabilities    Capabilities
	ConvertBT601    bool
}

var hlsEncoderByDevice = map[string]string{
	helpers.HARDWARE_ACCELERATION_DEVICE_APPLE:  "h264_videotoolbox",
	helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA: "h264_nvenc",
	helpers.HARDWARE_ACCELERATION_DEVICE_INTEL:  "h264_qsv",
}

func hlsCopiesVideo(p HLSParams) bool {
	return p.Profile == helpers.HLS_PROFILE_REMUX
}

func hlsVideoEncoder(hwDevice string) string {
	encoder, ok := hlsEncoderByDevice[hwDevice]
	if !ok {
		return "libx264"
	}
	return encoder
}

// NVENC and QSV force IDR only because their encoder args set the forced-IDR
// option.
func hlsEncoderForcesIDR(encoder string) bool {
	switch strings.ToLower(encoder) {
	case "libx264", "h264_videotoolbox", "h264_nvenc", "h264_qsv":
		return true
	default:
		return false
	}
}

// Copy-video is always false: the remux validator inspects only a few fragments
// at the start offset, so a later GOP change is never ruled out.
func HLSSegmentsAreIndependent(p HLSParams) bool {
	if hlsCopiesVideo(p) {
		return false
	}
	return hlsEncoderForcesIDR(hlsVideoEncoder(p.Device))
}

// Slowest common rate on purpose: overestimating the frame duration only drops a
// final segment shorter than one frame; underestimating advertises a segment
// that never exists.
const hlsFallbackFrameRate = 24.0

// The muxer opens a segment only on a keyframe video packet at or past each
// segment boundary, so the count follows the last video frame, not the
// container duration (which runs a few ms past video; ceil(duration/segment)
// would list a segment FFmpeg never writes).
func HLSSegmentCount(durationSec float64, frameRate float64) int {
	if frameRate <= 0 {
		frameRate = hlsFallbackFrameRate
	}

	// The epsilon absorbs float noise on exact frame boundaries (961/24 must
	// count 961 frames).
	frames := math.Floor(durationSec*frameRate + 1e-6)
	if frames < 1 {
		return 1
	}

	lastFrameSec := (frames - 1) / frameRate
	return int(lastFrameSec/float64(helpers.HLS_SEGMENT_TIME_SEC)) + 1
}

func buildHLSArgs(p HLSParams) ([]string, error) {
	if !helpers.IsAllowedHLSProfile(p.Profile) {
		return nil, fmt.Errorf("invalid HLS profile: %s", p.Profile)
	}

	if strings.TrimSpace(p.SourcePath) == "" {
		return nil, fmt.Errorf("source path is required")
	}

	if p.VideoStreamIndex < 0 {
		return nil, fmt.Errorf("video stream index must be non-negative")
	}

	if p.AudioProfile != nil {
		err := validateHLSAudioProfile(p.AudioProfile)
		if err != nil {
			return nil, err
		}
	}

	copyVideo := hlsCopiesVideo(p)

	var cfg helpers.HLSProfileConfig
	if !copyVideo {
		var ok bool
		cfg, ok = helpers.HLSProfileConfigs[p.Profile]
		if !ok {
			return nil, fmt.Errorf("unknown HLS profile: %s", p.Profile)
		}
	}

	// Thread count is left unset so a single transcode can use the whole
	// machine; the limiter in the api package bounds CPU pressure.
	// -nostats is load-bearing: progress lines end in \r, so the line-based
	// stderr tail would grow one huge line, overflow the scanner and lose the
	// real error. -nostdin keeps the process from reading the terminal.
	args := []string{"-nostdin", "-nostats", "-y"}
	if p.padsAudio() {
		// Bound swresample's growing silence buffer even after startup. This
		// allows an 8K 10-bit decoder plane (over 64 MiB) before scaling.
		args = append(args, "-max_alloc", strconv.Itoa(80<<20))
	}
	args = append(args, hlsProbeArgs()...)

	hwLower := p.Device
	useNvidiaCUDAFilters := !copyVideo && hwLower == helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA &&
		p.Capabilities.SupportsNvidiaCUDAFilters(p.TonemapHDR)
	useIntelQSVScale := !copyVideo &&
		hwLower == helpers.HARDWARE_ACCELERATION_DEVICE_INTEL &&
		!p.TonemapHDR &&
		p.Capabilities.SupportsIntelQSVScale()
	// The startup probe proves only the progressive chain, so interlaced HDR
	// takes the software tone-map chain.
	useAppleVTTonemap := !copyVideo &&
		hwLower == helpers.HARDWARE_ACCELERATION_DEVICE_APPLE &&
		p.TonemapHDR &&
		!p.Deinterlace &&
		p.Capabilities.SupportsAppleVTTonemap()
	chain := hlsFilterChain{
		cudaFilters:    useNvidiaCUDAFilters,
		qsvScale:       useIntelQSVScale,
		appleVTTonemap: useAppleVTTonemap,
	}

	if !copyVideo {
		// The three chains need different devices, so at most one is set.
		switch {
		case useNvidiaCUDAFilters:
			args = append(args, "-init_hw_device", "cuda="+hlsNvidiaCUDADeviceName, "-filter_hw_device", hlsNvidiaCUDADeviceName)
		case useIntelQSVScale:
			args = append(args, "-init_hw_device", "qsv="+hlsIntelQSVDeviceName, "-filter_hw_device", hlsIntelQSVDeviceName)
		case useAppleVTTonemap:
			args = append(args, "-init_hw_device", "videotoolbox="+hlsAppleVTDeviceName, "-filter_hw_device", hlsAppleVTDeviceName)
		}
		// -hwaccel without -hwaccel_output_format falls back to software decode
		// transparently and leaves frames in system memory, so the filter chains
		// below work unchanged. QSV decode is not enabled: its generic hwaccel
		// does not fall back reliably.
		switch {
		case hwLower == helpers.HARDWARE_ACCELERATION_DEVICE_APPLE:
			args = append(args, "-hwaccel", "videotoolbox")
		case hwLower == helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA && p.Capabilities.SupportsHWAccel("cuda"):
			args = append(args, "-hwaccel", "cuda")
		}
	}

	args = append(args, hlsSeekArgs(p.StartSec, copyVideo)...)

	args = append(args,
		"-readrate", fmt.Sprintf("%d", hlsReadrateSpeed),
		"-readrate_initial_burst", fmt.Sprintf("%d", hlsReadrateInitialBurstSec),
	)

	args = append(args,
		"-i", p.SourcePath,
		"-map", fmt.Sprintf("0:%d", p.VideoStreamIndex),
	)
	hasAudio := p.AudioStreamIndex >= 0
	if hasAudio {
		args = append(args, "-map", fmt.Sprintf("0:%d", p.AudioStreamIndex))
	}
	args = append(args,
		"-map_metadata", "-1",
		"-map_chapters", "-1",
	)

	if copyVideo {
		args = append(args, "-c:v", "copy")
		if p.CopyVideoTag != "" {
			args = append(args, "-tag:v", p.CopyVideoTag)
		}
	} else {
		encoder := hlsVideoEncoder(hwLower)

		args = append(args, "-c:v", encoder, "-profile:v", "high")
		switch hwLower {
		case helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA:
			args = append(args, "-rc", "vbr", "-preset", "p4", "-forced-idr", "1")
		case helpers.HARDWARE_ACCELERATION_DEVICE_INTEL:
			args = append(args, "-preset", "veryfast", "-look_ahead", "1", "-forced_idr", "1")
		case helpers.HARDWARE_ACCELERATION_DEVICE_CPU:
			// veryfast rather than fast: halves CPU per stream on real
			// 1080p/720p film with no measurable quality loss (docs/ffmpeg.md).
			args = append(args, "-preset", "veryfast")
		}

		args = append(args,
			"-b:v", cfg.VideoBitrate,
			"-maxrate", cfg.VideoBitrate,
			"-bufsize", cfg.Bufsize,
		)

		args = append(args, "-vf", hlsVideoFilter(cfg, p, hwLower, chain))
		if shouldSetHLSPixelFormat(encoder, chain) {
			args = append(args, "-pix_fmt", "yuv420p")
		}
		args = append(args,
			"-color_primaries", "bt709",
			"-color_trc", "bt709",
			"-colorspace", "bt709",
		)
		args = appendHLSKeyframeArgs(args, encoder, p.SourceFrameRate)
	}

	if hasAudio {
		switch {
		case p.AudioProfile != nil:
			// Pass the layout itself, not -ac: -ac lets the encoder pick its own
			// layout and drops the LFE of 2.1, 3.1 and 4.1. Stereo downmixes
			// include LFE and normalize the matrix to avoid clipping.
			args = append(args,
				"-max_interleave_delta", "18000000",
				"-c:a", p.AudioProfile.Encoder,
				"-af", hlsExplicitAudioFilter(p, copyVideo),
				"-ch_layout:a", p.AudioProfile.ChannelLayout,
				"-b:a", p.AudioProfile.Bitrate,
				"-ar", fmt.Sprintf("%d", p.AudioProfile.SampleRate),
			)
		case p.CopyAudio:
			args = append(args, "-c:a", "copy")
		default:
			if p.DownmixAudio {
				args = append(args, "-af", hlsStereoDownmixFilter)
			}
			args = append(args,
				"-c:a", helpers.HLS_LEGACY_AUDIO_ENCODER,
				"-ac", strconv.Itoa(helpers.HLS_LEGACY_AUDIO_CHANNELS),
				"-b:a", helpers.HLS_LEGACY_AUDIO_BITRATE,
			)
		}
	}

	args = append(args, "-avoid_negative_ts", "make_zero", "-max_muxing_queue_size", "1024")

	// Relative to p.OutDir, where FFmpeg runs: it would fill in a "%d" in the
	// directory's own name as well.
	segmentPattern := helpers.HLS_SEGMENT_FILENAME_PREFIX + "%d" + helpers.HLS_SEGMENT_FILENAME_SUFFIX
	args = append(args,
		"-f", "hls",
		"-hls_segment_type", "fmp4",
		"-hls_segment_options", "movflags=+frag_discont",
		"-hls_playlist_type", "event",
	)
	// A second -hls_flags would replace the first, so merge every flag into one
	// plus-joined value.
	hlsFlags := "temp_file"
	if HLSSegmentsAreIndependent(p) {
		hlsFlags = "independent_segments+temp_file"
	}
	args = append(args, "-hls_flags", hlsFlags)
	args = append(args,
		"-hls_list_size", "0",
		"-hls_time", fmt.Sprintf("%d", helpers.HLS_SEGMENT_TIME_SEC),
		"-hls_segment_filename", segmentPattern,
		"-hls_fmp4_init_filename", helpers.HLS_INIT_FILENAME,
		filepath.Join(p.OutDir, helpers.HLS_PLAYLIST_FILENAME),
	)
	return args, nil
}

// Probe bounds also move an input seek (see SeekLanding), so every command that
// must land where a session lands uses these.
func hlsProbeArgs() []string {
	return []string{
		"-fflags", "+genpts",
		"-analyzeduration", "5000000", "-probesize", "5000000",
	}
}

func hlsSeekArgs(startSec float64, copyVideo bool) []string {
	if startSec <= 0 {
		return nil
	}
	if !copyVideo {
		return []string{"-ss", fmt.Sprintf("%.3f", startSec)}
	}
	// Copied video starts at the keyframe the seek lands on, but an accurate
	// seek trims decoded audio to the target, so encoded audio would start up to
	// a GOP late. If that gap outlasts the first segment, the fMP4 muxer writes
	// init.mp4 without dec3/mvex and Media3 fails. Starting audio at the same
	// keyframe keeps A/V sync.
	return []string{"-noaccurate_seek", "-ss", fmt.Sprintf("%.3f", startSec)}
}

// Use a ratio so the 2% limit holds at any input rate. Ignore timestamp
// noise below 5 ms and insert or trim samples for gaps of 250 ms or more.
func hlsAudioStartPad(firstPTS int64) string {
	return fmt.Sprintf("max_soft_comp=0.02:first_pts=%d:min_hard_comp=0.25:min_comp=0.005", firstPTS)
}

// The muxer closes the first segment by decode time, normally a segment after
// the copied keyframe's. Unpadded audio that began 0.1 s short of that was
// muxed in time and 0.05 s past it was not, so a second short of a segment
// needs no pad. A heuristic: the keyframe that closes the segment can be
// decoded further ahead of its display time than the landing one is.
const hlsLateAudioSec = float64(helpers.HLS_SEGMENT_TIME_SEC - 1)

// Bound the silence aresample allocates independently of the muxer queue.
const hlsMaxAudioPadSec = 18

func (s SeekLandingStreams) CanPadFrom(startSec float64) bool {
	return s.HasAudio && s.AudioSec <= startSec+hlsMaxAudioPadSec
}

// ShouldPadAudio checks lateness against decode time, but counts silence
// from the landing or, for a seek that lands past the start, output zero.
func (s SeekLandingStreams) ShouldPadAudio(startSec float64) bool {
	videoDecodeSec := s.VideoSec - s.VideoDecodeLeadSec
	padStartSec := min(s.VideoSec, startSec)
	return s.AudioSec-videoDecodeSec > hlsLateAudioSec && s.CanPadFrom(padStartSec)
}

func (p HLSParams) padsAudio() bool {
	return p.AudioProfile != nil && p.AudioStreamIndex >= 0 && !p.SkipStartPad &&
		(p.StartSec <= 0 || !hlsCopiesVideo(p) || p.SeekLandingSec != nil)
}

// A source whose audio starts over a segment after its video otherwise has no
// Dolby packet when the first segment closes, so init.mp4 lacks dec3/mvex and
// Media3 cannot play it. Audio is padded with silence back to where the video
// starts: output time zero, or below it the keyframe a copy-video seek lands
// on, where first_pts=0 would trim audio the video needs. A seek that lands
// past the start pads to zero, the start the session reports.
func hlsExplicitAudioFilter(p HLSParams, copyVideo bool) string {
	mix := "out_chlayout=" + p.AudioProfile.ChannelLayout + ":lfe_mix_level=0.70710678:rematrix_maxval=1"
	if !p.padsAudio() {
		return "aresample=" + mix
	}
	// Bound the cost per second of silence even for high-rate, wide inputs.
	// Use the encoder's planar float format to avoid intermediate quantization.
	rate := p.AudioProfile.SampleRate
	var firstPTS int64
	if copyVideo && p.StartSec > 0 {
		firstPTS = min(int64(math.Round((*p.SeekLandingSec-p.StartSec)*float64(rate))), 0)
	}
	return fmt.Sprintf("aresample=%s:out_sample_rate=%d:osf=fltp,aresample=%s", mix, rate, hlsAudioStartPad(firstPTS))
}

// Rejects fields that did not come from the server-owned tables, so raw query
// values never reach the FFmpeg command line.
func validateHLSAudioProfile(profile *helpers.HLSResolvedAudioProfile) error {
	if profile.Encoder == "" || profile.Encoder != helpers.HLSAudioEncoder(profile.Codec) {
		return fmt.Errorf("invalid HLS audio encoder %q for codec %q", profile.Encoder, profile.Codec)
	}
	if profile.Channels < 1 || profile.Channels > helpers.HLS_AUDIO_MAX_CHANNELS_SURROUND {
		return fmt.Errorf("invalid HLS audio channel count %d", profile.Channels)
	}
	if !helpers.IsHLSOutputChannelLayout(profile.ChannelLayout, profile.Channels) {
		return fmt.Errorf("invalid HLS audio channel layout %q for %d-channel output", profile.ChannelLayout, profile.Channels)
	}
	if profile.Bitrate != helpers.HLSAudioBitrate(profile.Codec, profile.Channels) {
		return fmt.Errorf("invalid HLS audio bitrate %q for %s %d-channel output", profile.Bitrate, profile.Codec, profile.Channels)
	}
	if profile.SampleRate != helpers.HLS_EXPLICIT_AUDIO_SAMPLE_RATE {
		return fmt.Errorf("invalid HLS audio sample rate %d", profile.SampleRate)
	}
	return nil
}

type hlsFilterChain struct {
	cudaFilters    bool
	qsvScale       bool
	appleVTTonemap bool
}

// Chains ending on hardware frames pick the pixel format inside the chain; a
// later -pix_fmt asks for a software conversion the frames cannot reach.
func shouldSetHLSPixelFormat(encoder string, chain hlsFilterChain) bool {
	if chain.cudaFilters || chain.appleVTTonemap {
		return false
	}
	return !strings.EqualFold(encoder, "h264_qsv")
}

func hlsSoftwareOutputPixelFormat(hwDevice string) string {
	if hwDevice == helpers.HARDWARE_ACCELERATION_DEVICE_INTEL {
		return "nv12"
	}
	return "yuv420p"
}

func hlsVideoFilter(cfg helpers.HLSProfileConfig, p HLSParams, hwDevice string, chain hlsFilterChain) string {
	deinterlace := p.Deinterlace
	// Hardware SDR chains scale after upload, so a BT.601 matrix conversion runs
	// in software first.
	matrixPrepass := ""
	if p.ConvertBT601 && !p.TonemapHDR {
		matrixPrepass = "scale=" + hlsBT601ToBT709Matrix + ","
	}

	switch {
	case p.TonemapHDR && chain.cudaFilters:
		return hlsMaybeDeinterlace(deinterlace, fmt.Sprintf(
			"format=p010le,hwupload,scale_cuda=w=-2:h=%d:format=p010,"+
				"tonemap_cuda=format=yuv420p:p=bt709:t=bt709:m=bt709:tonemap=hable:desat=0",
			cfg.Height,
		))
	// Tagged BT.709 before upload: with -hwaccel cuda decode of an untagged
	// source, -colorspace otherwise requests a software-only conversion CUDA
	// frames cannot reach and the session fails.
	case chain.cudaFilters:
		return hlsMaybeDeinterlace(deinterlace, fmt.Sprintf(
			"%sformat=nv12,%s,hwupload,scale_cuda=w=-2:h=%d:format=yuv420p",
			matrixPrepass,
			hlsSDRColorParams,
			cfg.Height,
		))
	case chain.qsvScale:
		return hlsMaybeDeinterlace(deinterlace, fmt.Sprintf(
			"%sformat=nv12,hwupload=extra_hw_frames=64,scale_qsv=w=-2:h=%d:format=nv12",
			matrixPrepass,
			cfg.Height,
		))
	case chain.appleVTTonemap:
		return hlsAppleVTTonemapFilter(cfg.Height)
	case p.TonemapHDR:
		outputFormat := hlsSoftwareOutputPixelFormat(hwDevice)
		return hlsMaybeDeinterlace(deinterlace, fmt.Sprintf(
			"zscale=w=-2:h=%d:t=linear:npl=100,format=gbrpf32le,"+
				"zscale=p=bt709,tonemap=tonemap=hable:desat=0,"+
				"zscale=t=bt709:m=bt709:r=tv,format=%s,%s",
			cfg.Height,
			outputFormat,
			hlsSDRColorParams,
		))
	default:
		matrix := ""
		if p.ConvertBT601 {
			matrix = ":" + hlsBT601ToBT709Matrix
		}
		outputFormat := hlsSoftwareOutputPixelFormat(hwDevice)
		return hlsMaybeDeinterlace(deinterlace,
			fmt.Sprintf("scale=-2:%d%s,format=%s,%s", cfg.Height, matrix, outputFormat, hlsSDRColorParams))
	}
}

// scale_vt accepts only hardware frames, so decoded system-memory frames are
// uploaded first. The startup probe runs this exact chain.
func hlsAppleVTTonemapFilter(height int) string {
	return fmt.Sprintf(
		"format=p010le,hwupload,scale_vt=w=-2:h=%d:color_matrix=bt709:color_primaries=bt709:color_transfer=bt709",
		height,
	)
}

// yadif uses send_frame so the output frame rate (and GOP math in
// appendHLSKeyframeArgs) is unchanged; it runs at native resolution before any
// scaling.
func hlsMaybeDeinterlace(deinterlace bool, chain string) string {
	if deinterlace {
		return "yadif," + chain
	}
	return chain
}

func appendHLSKeyframeArgs(args []string, encoder string, frameRate float64) []string {
	segmentTime := float64(helpers.HLS_SEGMENT_TIME_SEC)

	if frameRate > 0 {
		gop := int(math.Ceil(segmentTime * frameRate))
		if gop > 0 {
			args = append(args,
				"-g:v:0", fmt.Sprintf("%d", gop),
				"-keyint_min:v:0", fmt.Sprintf("%d", gop),
			)
		}
	}

	// -force_key_frames pins keyframes to exact segment timestamps;
	// -g/-keyint_min only set the GOP size and drift on VFR and non-integer
	// rates (23.976 -> gop 96 = 4.004s).
	// -sc_threshold:v:0 0 stops libx264 inserting unaligned scene-cut IDRs.
	args = append(args,
		"-force_key_frames:0",
		fmt.Sprintf("expr:gte(t,n_forced*%d)", helpers.HLS_SEGMENT_TIME_SEC),
	)
	if strings.EqualFold(encoder, "libx264") {
		args = append(args, "-sc_threshold:v:0", "0")
	}
	return args
}

// The returned command is for lifecycle control only; RunHLS owns cmd.Wait.
func (f *ffmpeg) RunHLS(
	ctx context.Context,
	params HLSParams,
	onExit func(exitErr error, stderrTail []string),
) (*exec.Cmd, error) {
	outDir := strings.TrimSpace(params.OutDir)
	if outDir == "" {
		return nil, fmt.Errorf("output directory is required")
	}

	absOutDir, err := filepath.Abs(outDir)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}

	info, err := os.Stat(absOutDir)
	if err != nil {
		return nil, fmt.Errorf("stat output directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("output path is not a directory: %s", absOutDir)
	}

	params.OutDir = absOutDir

	// FFmpeg runs in the output directory, where a source path relative to
	// the server's working directory (a relative library path) would not
	// resolve. A blank path is left for buildHLSArgs to reject.
	if strings.TrimSpace(params.SourcePath) != "" {
		params.SourcePath, err = helpers.AbsoluteAsWritten(params.SourcePath)
		if err != nil {
			return nil, fmt.Errorf("resolve source path: %w", err)
		}
	}

	if !params.Capabilities.Probed {
		params.Capabilities = f.Capabilities()
	}

	args, err := buildHLSArgs(params)
	if err != nil {
		return nil, err
	}

	cmd := f.command(ctx, args...)
	cmd.Dir = absOutDir

	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}

	ring := make([]string, hlsStderrTailLines)
	var ringIdx int
	appendTail := func(line string) {
		ring[ringIdx%hlsStderrTailLines] = line
		ringIdx++
	}

	startErr := cmd.Start()
	if startErr != nil {
		return nil, startErr
	}

	go func() {
		guardAudio := params.padsAudio()
		var audioErr error
		scanner := bufio.NewScanner(stderrPipe)
		scanner.Buffer(make([]byte, hlsStderrScannerBufferSize), hlsStderrScannerMaxToken)
		for scanner.Scan() {
			line := scanner.Text()
			appendTail(line)
			if guardAudio && strings.Contains(line, "] Failed to compensate for timestamp delta of ") {
				audioErr = ErrHLSAudioCompensation
				break
			}
		}
		scanErr := scanner.Err()
		if scanErr != nil && !isExpectedHLSStderrClose(scanErr) {
			appendTail(fmt.Sprintf("stderr scan error: %v", scanErr))
			if guardAudio {
				audioErr = fmt.Errorf("%w: lost stderr: %v", ErrHLSAudioCompensation, scanErr)
			}
		}
		if audioErr != nil {
			_ = cmd.Process.Kill()
		}
		if scanErr != nil || audioErr != nil {
			_, _ = io.Copy(io.Discard, stderrPipe)
		}
		exitErr := cmd.Wait()
		if audioErr != nil {
			exitErr = audioErr
		}
		if onExit != nil {
			n := min(ringIdx, hlsStderrTailLines)
			tail := make([]string, 0, n)
			for i := ringIdx - n; i < ringIdx; i++ {
				tail = append(tail, ring[i%hlsStderrTailLines])
			}
			onExit(exitErr, tail)
		}
	}()
	return cmd, nil
}
