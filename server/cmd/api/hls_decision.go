package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
)

const (
	hdrTransferPQ  = "smpte2084"
	hdrTransferHLG = "arib-std-b67"
)

// Mirrors HEADROOM_FACTOR in the web playback recommendation so server fallback
// and client pick agree.
const hlsBandwidthHeadroomFactor = 0.8

// Everything the HLS playback decision reads. Source is data only; the rows
// are what the catalog stores for it.
type hlsDecisionInput struct {
	Source       playbackSource
	VideoStreams []database.VideoStream
	AudioStreams []database.AudioStream
	Profile      string
	AudioTrack   *int
	AudioProfile *helpers.HLSAudioProfileRequest
	VideoCodecs  helpers.HLSVideoCodecs
	IsRoom       bool
	Settings     *database.Setting
	Capabilities ffmpeg.Capabilities
	// Asked only for a remux request that passes the static gate: the gate is
	// deterministic from the stored rows and must stay ahead of the verdict.
	RemuxVerdict func(primaryVideo *database.VideoStream) (remuxSafetyVerdict, bool)
}

// What an HLS session streams. The video fields follow EffectiveProfile and
// are recomputed by fallback.
type hlsDecision struct {
	PrimaryVideo  *database.VideoStream
	SelectedAudio *database.AudioStream
	// AudioTrack is nil for a room whose movie has no audio, whatever it stored.
	AudioTrack *int

	RequestedProfile string
	EffectiveProfile string
	// FallbackProfile is set for every remux request: the transcode a refused
	// remux runs instead.
	FallbackProfile     string
	NeedsRemuxPreflight bool

	// Resolved once so the height cap and the encoder agree even if a capacity
	// retry reruns the plan after the stored device changed.
	Device ffmpeg.HLSDeviceDecision

	RequestedAudioProfile *helpers.HLSAudioProfileRequest
	// ResolvedAudioProfile is nil in legacy mode, which keeps FFmpeg on
	// CopyAudio or AAC stereo.
	ResolvedAudioProfile *helpers.HLSResolvedAudioProfile
	// EffectiveAudio is what the session plays, for headers and logs.
	EffectiveAudio *helpers.HLSResolvedAudioProfile
	CopyAudio      bool

	SourceIsHDR  bool
	VFR          bool
	CopyVideo    bool
	TonemapHDR   bool
	Deinterlace  bool
	ConvertBT601 bool

	// Why, for the planner's logs.
	MaxTranscodeHeight int
	UploadCapMbps      float64
	BestFitProfile     string
	// RemuxStaticRefusal is the static gate's reason for refusing remux.
	RemuxStaticRefusal string
	// RemuxVerdict is the stored verdict the decision used, if it asked.
	RemuxVerdict *remuxSafetyVerdict
}

func decideHLSPlayback(in hlsDecisionInput) (hlsDecision, error) {
	media := in.Source.Ref

	primaryVideo := primaryVideoStream(in.VideoStreams)
	if primaryVideo == nil {
		return hlsDecision{}, &hlsMediaMetadataError{Media: media, Reason: "no playable video track is stored"}
	}

	audioTrack := in.AudioTrack
	// A room always passes its stored audio_track, and 0 is the only value
	// room creation accepts for a movie without audio, so for a room it names
	// no track and the session is video-only like a personal one.
	roomWithoutAudio := in.IsRoom && len(in.AudioStreams) == 0
	if roomWithoutAudio {
		audioTrack = nil
	}

	selectedAudio, err := selectHLSAudio(media, in.AudioStreams, audioTrack, in.AudioProfile)
	if err != nil {
		return hlsDecision{}, err
	}

	decision := hlsDecision{
		PrimaryVideo:          primaryVideo,
		SelectedAudio:         selectedAudio,
		AudioTrack:            audioTrack,
		RequestedProfile:      in.Profile,
		RequestedAudioProfile: in.AudioProfile,
		SourceIsHDR:           isHDRStream(primaryVideo),
		VFR:                   isVFRStream(primaryVideo),
	}

	// Explicit audio is resolved and gated on encoder availability here, before
	// the session creates a temp dir or takes a permit.
	explicitAudio := in.AudioProfile != nil && selectedAudio != nil
	if explicitAudio {
		if selectedAudio.Channels <= 0 {
			return hlsDecision{}, &hlsAudioMetadataError{Media: media, AudioTrack: *audioTrack}
		}

		resolved := helpers.ResolveHLSAudioProfile(
			*in.AudioProfile,
			int(selectedAudio.Channels),
			selectedAudio.ChannelLayout.String,
		)

		// AAC is required for legacy playback, but a swapped external FFmpeg
		// build may lack the Dolby encoders without preventing startup.
		// Unprobed capabilities (only possible in tests) are trusted, matching
		// ResolveHLSDevice.
		encoderSupported := !in.Capabilities.Probed || in.Capabilities.SupportsEncoder(resolved.Encoder)
		if !encoderSupported {
			return hlsDecision{}, &hlsAudioEncoderUnavailableError{Encoder: resolved.Encoder}
		}

		decision.ResolvedAudioProfile = &resolved
		decision.EffectiveAudio = &resolved
	}

	// The legacy AAC copy decision must not leak into explicit mode, which
	// always encodes with the resolved profile.
	legacyAudio := in.AudioProfile == nil && selectedAudio != nil
	if legacyAudio {
		decision.CopyAudio = isCopySafeAACStream(selectedAudio)
		decision.EffectiveAudio = legacyEffectiveHLSAudio(selectedAudio, decision.CopyAudio)
	}

	decision.Device = ffmpeg.ResolveHLSDevice(in.Settings.HardwareAccelerationDevice.String, in.Capabilities)
	decision.MaxTranscodeHeight = helpers.HLSMaxTranscodeHeight(decision.Device.Effective)

	remuxRequested := in.Profile == helpers.HLS_PROFILE_REMUX
	if !remuxRequested {
		// An explicit transcode request is the viewer's choice of bitrate, so
		// only the device's height cap applies to it; the bandwidth cap is for
		// the fallback the server picks on the viewer's behalf.
		return decision.withProfile(helpers.ConstrainHLSProfile(in.Profile, decision.MaxTranscodeHeight, 0)), nil
	}

	// The transcode a refused remux falls back to, lowered to what the device
	// can encode in real time and the upload can carry: a 4K source on a
	// 5 Mbps link must not get 16 Mbps. TV clients ask for remux without
	// knowing either.
	decision.BestFitProfile = helpers.BestFitHLSFallbackProfile(primaryVideo.Height, sourceVideoBitRate(in.Source, primaryVideo))
	if in.Settings.ServerUploadMbps.Valid {
		decision.UploadCapMbps = in.Settings.ServerUploadMbps.Float64 * hlsBandwidthHeadroomFactor
	}
	decision.FallbackProfile = helpers.ConstrainHLSProfile(decision.BestFitProfile, decision.MaxTranscodeHeight, decision.UploadCapMbps)

	remuxable, refusal := isRemuxCandidate(primaryVideo, in.VideoCodecs)
	if !remuxable {
		decision.RemuxStaticRefusal = refusal
		return decision.withProfile(decision.FallbackProfile), nil
	}

	verdict, known := in.RemuxVerdict(primaryVideo)
	if !known {
		decision.NeedsRemuxPreflight = true
		return decision.withProfile(helpers.HLS_PROFILE_REMUX), nil
	}

	decision.RemuxVerdict = &verdict
	if !verdict.Safe {
		return decision.withProfile(decision.FallbackProfile), nil
	}
	return decision.withProfile(helpers.HLS_PROFILE_REMUX), nil
}

// audioTrack is an ordinal into the stream_index-ordered audio rows, the same
// ordering the client's audio picker renders, not an ffprobe index.
func selectHLSAudio(
	media mediaRef,
	audioStreams []database.AudioStream,
	audioTrack *int,
	audioProfile *helpers.HLSAudioProfileRequest,
) (*database.AudioStream, error) {
	if len(audioStreams) == 0 {
		if audioProfile != nil {
			return nil, &hlsInvalidAudioSelectionError{
				Media:         media,
				PublicMessage: "audio profiles are not valid for video-only media",
			}
		}
		if audioTrack != nil {
			return nil, &hlsInvalidAudioSelectionError{
				Media:         media,
				PublicMessage: "audio_track is not valid for video-only media",
			}
		}
		return nil, nil
	}

	if audioTrack == nil {
		return nil, &hlsInvalidAudioSelectionError{
			Media:         media,
			PublicMessage: "audio_track is required for media with audio",
		}
	}
	outOfRange := *audioTrack < 0 || *audioTrack >= len(audioStreams)
	if outOfRange {
		return nil, &hlsInvalidAudioSelectionError{
			Media:         media,
			PublicMessage: "audio_track is out of range",
		}
	}
	return &audioStreams[*audioTrack], nil
}

func (d hlsDecision) withProfile(profile string) hlsDecision {
	d.EffectiveProfile = profile
	d.CopyVideo = profile == helpers.HLS_PROFILE_REMUX
	d.TonemapHDR = d.SourceIsHDR && !d.CopyVideo
	d.Deinterlace = !d.CopyVideo && isInterlacedStream(d.PrimaryVideo)
	d.ConvertBT601 = !d.CopyVideo && !d.TonemapHDR && isBT601Stream(d.PrimaryVideo)
	return d
}

// The decision a remux that failed its preflight runs instead.
func (d hlsDecision) fallback() hlsDecision {
	d.NeedsRemuxPreflight = false
	return d.withProfile(d.FallbackProfile)
}

// Maps to HTTP 422: a media-profile problem, not a malformed query.
type hlsAudioMetadataError struct {
	Media      mediaRef
	AudioTrack int
}

func (e *hlsAudioMetadataError) Error() string {
	return fmt.Sprintf(
		"audio track %d of %s has no stored channel metadata; cannot resolve the requested audio profile",
		e.AudioTrack, e.Media,
	)
}

// Maps to HTTP 500: a non-retryable install problem.
type hlsAudioEncoderUnavailableError struct {
	Encoder string
}

func (e *hlsAudioEncoderUnavailableError) Error() string {
	return fmt.Sprintf("this server's ffmpeg build does not provide the %q audio encoder", e.Encoder)
}

// PublicMessage is safe for clients; Error keeps media context for logs.
type hlsInvalidAudioSelectionError struct {
	Media         mediaRef
	PublicMessage string
}

func (e *hlsInvalidAudioSelectionError) Error() string {
	return fmt.Sprintf("%s: %s", e.Media, e.PublicMessage)
}

func isHDRStream(stream *database.VideoStream) bool {
	ct := strings.ToLower(strings.TrimSpace(stream.ColorTransfer.String))
	return ct == hdrTransferPQ || ct == hdrTransferHLG
}

// Unknown or NULL field_order counts as progressive: ffprobe omits it for many
// streams, and that must not cost a remux or add a deinterlace pass.
func isInterlacedStream(stream *database.VideoStream) bool {
	switch strings.ToLower(strings.TrimSpace(stream.FieldOrder.String)) {
	case "tt", "bb", "tb", "bt":
		return true
	}
	return false
}

// Untagged SD (narrower than 1280, at most 576 tall) is BT.601, as players read
// it. The transcode tags output BT.709, so the matrix is converted, not
// relabelled.
func isBT601Stream(stream *database.VideoStream) bool {
	switch strings.ToLower(strings.TrimSpace(stream.ColorSpace.String)) {
	case "smpte170m", "bt470bg":
		return true
	case "", "unknown":
		return stream.Width < 1280 && stream.Height <= 576
	}
	return false
}

// Separates real VFR from rounding noise (23.976 vs 24000/1001).
const hlsVFRRelativeTolerance = 0.005

// Only feeds the session log; no filter acts on it.
func isVFRStream(stream *database.VideoStream) bool {
	if !stream.AvgFrameRate.Valid || stream.FrameRate <= 0 {
		return false
	}
	avg := helpers.ParseFrameRate(stream.AvgFrameRate.String)
	if avg <= 0 {
		return false
	}
	return math.Abs(avg-stream.FrameRate)/stream.FrameRate > hlsVFRRelativeTolerance
}

// HE-AAC in fMP4 HLS is spotty and an unknown profile proves nothing. Channel
// count is not gated: browsers downmix AAC-LC themselves.
func isCopySafeAACStream(stream *database.AudioStream) bool {
	return strings.EqualFold(strings.TrimSpace(stream.Codec), "aac") &&
		strings.EqualFold(strings.TrimSpace(stream.CodecProfile.String), "LC")
}

// Diagnostics only (headers, logs); never feeds FFmpeg arguments.
func legacyEffectiveHLSAudio(stream *database.AudioStream, copyAudio bool) *helpers.HLSResolvedAudioProfile {
	if copyAudio {
		bitrate := ""
		if stream.BitRate > 0 {
			bitrate = strconv.FormatInt(stream.BitRate, 10)
		}
		return &helpers.HLSResolvedAudioProfile{
			Codec:         helpers.HLSAudioCodecAAC,
			Channels:      int(stream.Channels),
			ChannelLayout: strings.TrimSpace(stream.ChannelLayout.String),
			Bitrate:       bitrate,
			SampleRate:    int(stream.SampleRate.Int64),
		}
	}

	return &helpers.HLSResolvedAudioProfile{
		Codec:         helpers.HLSAudioCodecAAC,
		Encoder:       helpers.HLS_LEGACY_AUDIO_ENCODER,
		Channels:      helpers.HLS_LEGACY_AUDIO_CHANNELS,
		ChannelLayout: helpers.HLSDefaultChannelLayoutName(helpers.HLS_LEGACY_AUDIO_CHANNELS),
		Bitrate:       helpers.HLS_LEGACY_AUDIO_BITRATE,
	}
}

func isBrowserSafeH264RemuxCandidate(stream *database.VideoStream) (bool, string) {
	if !helpers.IsBrowserCompatibleH264(stream.Codec) {
		return false, fmt.Sprintf("requested remux is not supported for codec %q", stream.Codec)
	}

	if stream.BitDepth.Valid && stream.BitDepth.Int64 > 8 {
		return false, fmt.Sprintf("requested remux is not supported for %d-bit H.264", stream.BitDepth.Int64)
	}

	if stream.PixelFormat.Valid && isNonBrowserH264PixelFormat(stream.PixelFormat.String) {
		return false, fmt.Sprintf("requested remux is not supported for pixel format %q", stream.PixelFormat.String)
	}

	if stream.CodecProfile.Valid && isNonBrowserH264Profile(stream.CodecProfile.String) {
		return false, fmt.Sprintf("requested remux is not supported for H.264 profile %q", stream.CodecProfile.String)
	}

	// Browsers do not deinterlace, so a copied interlaced stream displays
	// combed; only the transcode path can apply yadif.
	if isInterlacedStream(stream) {
		return false, fmt.Sprintf("requested remux is not supported for interlaced content (field_order %q)", stream.FieldOrder.String)
	}

	return true, ""
}

func isRemuxCandidate(stream *database.VideoStream, videoCodecs helpers.HLSVideoCodecs) (bool, string) {
	isHEVC := helpers.IsHEVC(stream.Codec)
	if isHEVC && videoCodecs.HEVC {
		return isHEVCRemuxCandidate(stream)
	}
	return isBrowserSafeH264RemuxCandidate(stream)
}

// 4:2:0 at 8 or 10 bits; Rext and multilayer profiles are left to a transcode.
var remuxHEVCProfiles = map[string]bool{
	"main":    true,
	"main 10": true,
}

var remuxHEVCPixelFormats = map[string]bool{
	"yuv420p":     true,
	"yuv420p10le": true,
}

// Base-layer ids a copy plays as plain HEVC: HDR10 (1, 6), SDR (2), HLG (4). Id
// 0 (profile 5) has none; its colors need Dolby Vision reshaping.
var remuxDolbyVisionBaseLayers = map[int64]bool{
	1: true,
	2: true,
	4: true,
	6: true,
}

func isHEVCRemuxCandidate(stream *database.VideoStream) (bool, string) {
	if stream.BitDepth.Valid && stream.BitDepth.Int64 > 10 {
		return false, fmt.Sprintf("requested remux is not supported for %d-bit HEVC", stream.BitDepth.Int64)
	}

	pixelFormat := strings.ToLower(strings.TrimSpace(stream.PixelFormat.String))
	unsupportedPixelFormat := pixelFormat != "" && !remuxHEVCPixelFormats[pixelFormat]
	if unsupportedPixelFormat {
		return false, fmt.Sprintf("requested remux is not supported for pixel format %q", stream.PixelFormat.String)
	}

	profile := strings.ToLower(strings.TrimSpace(stream.CodecProfile.String))
	unsupportedProfile := profile != "" && !remuxHEVCProfiles[profile]
	if unsupportedProfile {
		return false, fmt.Sprintf("requested remux is not supported for HEVC profile %q", stream.CodecProfile.String)
	}

	if isInterlacedStream(stream) {
		return false, fmt.Sprintf("requested remux is not supported for interlaced content (field_order %q)", stream.FieldOrder.String)
	}

	unplayableBaseLayer := stream.DvBlSignalCompatibilityID.Valid && !remuxDolbyVisionBaseLayers[stream.DvBlSignalCompatibilityID.Int64]
	if unplayableBaseLayer {
		return false, fmt.Sprintf("requested remux is not supported for Dolby Vision profile %d without a compatible base layer", stream.DvProfile.Int64)
	}

	return true, ""
}

func isNonBrowserH264Profile(profile string) bool {
	profile = strings.ToLower(strings.TrimSpace(profile))
	unsupportedMarkers := []string{
		"10",
		"4:2:2",
		"422",
		"4:4:4",
		"444",
	}
	for _, marker := range unsupportedMarkers {
		if strings.Contains(profile, marker) {
			return true
		}
	}
	return false
}

// An allowlist: substring matching misreads 8-bit names (nv12 contains 12,
// yuv410p contains 10). Keep in sync with web/src/lib/playback.ts.
var browserSafeH264PixelFormats = map[string]bool{
	"yuv420p":  true,
	"yuvj420p": true,
	"nv12":     true,
	"nv21":     true,
}

func isNonBrowserH264PixelFormat(pixelFormat string) bool {
	pixelFormat = strings.ToLower(strings.TrimSpace(pixelFormat))
	if pixelFormat == "" {
		return false
	}

	return !browserSafeH264PixelFormats[pixelFormat]
}
