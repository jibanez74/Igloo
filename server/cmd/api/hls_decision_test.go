package main

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

// Asks for remux with no stored verdict on an unprobed CPU build.
func decisionTestInput(edits ...func(*hlsDecisionInput)) hlsDecisionInput {
	in := hlsDecisionInput{
		Source: playbackSource{
			Ref:      movieRef(1),
			FileID:   1,
			Size:     1_000_000,
			Duration: sql.NullFloat64{Float64: 7200, Valid: true},
		},
		PrimaryVideo: &database.VideoStream{
			StreamIndex: 0,
			Codec:       "h264",
			BitRate:     5_000_000,
			Width:       1920,
			Height:      1080,
			FrameRate:   23.976,
		},
		AudioStreams: []database.AudioStream{{
			StreamIndex:  1,
			Codec:        "aac",
			CodecProfile: sql.NullString{String: "LC", Valid: true},
			BitRate:      192000,
			Channels:     2,
		}},
		Profile:    helpers.HLS_PROFILE_REMUX,
		AudioTrack: testIntPtr(0),
		Settings:   &database.Setting{},
		LookupRemuxVerdict: func() (remuxSafetyVerdict, bool) {
			return remuxSafetyVerdict{}, false
		},
	}
	for _, edit := range edits {
		edit(&in)
	}
	return in
}

func withVideo(edit func(*database.VideoStream)) func(*hlsDecisionInput) {
	return func(in *hlsDecisionInput) { edit(in.PrimaryVideo) }
}

func withAudio(edit func(*database.AudioStream)) func(*hlsDecisionInput) {
	return func(in *hlsDecisionInput) { edit(&in.AudioStreams[0]) }
}

func requestProfile(profile string) func(*hlsDecisionInput) {
	return func(in *hlsDecisionInput) { in.Profile = profile }
}

func withVerdict(verdict remuxSafetyVerdict) func(*hlsDecisionInput) {
	return func(in *hlsDecisionInput) {
		in.LookupRemuxVerdict = func() (remuxSafetyVerdict, bool) { return verdict, true }
	}
}

func withServer(device string, uploadMbps float64, caps ffmpeg.Capabilities) func(*hlsDecisionInput) {
	return func(in *hlsDecisionInput) {
		in.Settings = &database.Setting{
			HardwareAccelerationDevice: sql.NullString{String: device, Valid: true},
			ServerUploadMbps:           sql.NullFloat64{Float64: uploadMbps, Valid: uploadMbps > 0},
		}
		in.Capabilities = caps
	}
}

func with4KHEVC(profile string) func(*hlsDecisionInput) {
	return withVideo(func(v *database.VideoStream) {
		v.Codec = "hevc"
		v.Height = 2160
		v.CodecProfile = sql.NullString{String: profile, Valid: profile != ""}
		v.PixelFormat = sql.NullString{String: "yuv420p10le", Valid: true}
		v.ColorTransfer = sql.NullString{String: "smpte2084", Valid: true}
	})
}

// The test input encodes on the CPU, capped at 1080p, so a 4K source's best-fit
// 2160p fallback is lowered to the richest 1080p profile.
func TestDecideHLSPlayback_Profiles(t *testing.T) {
	nvenc := ffmpeg.Capabilities{
		Probed:                 true,
		Encoders:               map[string]bool{"h264_nvenc": true, "aac": true},
		H264NVENCRuntimeUsable: true,
	}
	hevc := func(in *hlsDecisionInput) { in.VideoCodecs = helpers.HLSVideoCodecs{HEVC: true} }

	tests := []struct {
		name          string
		edits         []func(*hlsDecisionInput)
		wantProfile   string
		wantFallback  string
		wantPreflight bool
		// wantStatic expects the static gate's refusal, which must come
		// before any stored verdict is read.
		wantStatic bool
	}{
		{
			name:          "remux without a stored verdict runs the preflight",
			wantProfile:   helpers.HLS_PROFILE_REMUX,
			wantFallback:  helpers.HLS_PROFILE_1080P_4MBPS,
			wantPreflight: true,
		},
		{
			name:         "RemuxOrTranscode/RemuxNonH264StartsDirectlyWithFallback",
			edits:        []func(*hlsDecisionInput){with4KHEVC("Main 10")},
			wantProfile:  helpers.HLS_PROFILE_1080P_8MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_8MBPS,
			wantStatic:   true,
		},
		{
			name: "RemuxOrTranscode/RemuxHigh10H264FallsBackToTranscode",
			edits: []func(*hlsDecisionInput){withVideo(func(v *database.VideoStream) {
				v.CodecProfile = sql.NullString{String: "High 10", Valid: true}
				v.BitDepth = sql.NullInt64{Int64: 10, Valid: true}
				v.PixelFormat = sql.NullString{String: "yuv420p10le", Valid: true}
			})},
			wantProfile:  helpers.HLS_PROFILE_1080P_4MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_4MBPS,
			wantStatic:   true,
		},
		{
			name: "interlaced remux is refused statically",
			edits: []func(*hlsDecisionInput){withVideo(func(v *database.VideoStream) {
				v.FieldOrder = sql.NullString{String: "tt", Valid: true}
			})},
			wantProfile:  helpers.HLS_PROFILE_1080P_4MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_4MBPS,
			wantStatic:   true,
		},
		{
			name:        "RemuxOrTranscode/NonRemuxProfilesRemainUnchanged",
			edits:       []func(*hlsDecisionInput){requestProfile(helpers.HLS_PROFILE_1080P_6MBPS)},
			wantProfile: helpers.HLS_PROFILE_1080P_6MBPS,
		},
		{
			name:         "a stored safe verdict skips the preflight",
			edits:        []func(*hlsDecisionInput){withVerdict(remuxSafetyVerdict{Safe: true})},
			wantProfile:  helpers.HLS_PROFILE_REMUX,
			wantFallback: helpers.HLS_PROFILE_1080P_4MBPS,
		},
		{
			name:         "a stored unsafe verdict starts the fallback",
			edits:        []func(*hlsDecisionInput){withVerdict(remuxSafetyVerdict{Reason: "cached"})},
			wantProfile:  helpers.HLS_PROFILE_1080P_4MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_4MBPS,
		},
		{
			name:         "CapsProfileToDeviceAndUpload/hardware fallback keeps 2160p",
			edits:        []func(*hlsDecisionInput){with4KHEVC("Main 10"), withServer(helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA, 0, nvenc)},
			wantProfile:  helpers.HLS_PROFILE_2160P_16MBPS,
			wantFallback: helpers.HLS_PROFILE_2160P_16MBPS,
			wantStatic:   true,
		},
		{
			name:         "CapsProfileToDeviceAndUpload/fallback fits the server upload",
			edits:        []func(*hlsDecisionInput){with4KHEVC("Main 10"), withServer(helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA, 6, nvenc)},
			wantProfile:  helpers.HLS_PROFILE_1080P_4MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_4MBPS,
			wantStatic:   true,
		},
		{
			name: "CapsProfileToDeviceAndUpload/explicit 2160p on cpu is capped by height only",
			edits: []func(*hlsDecisionInput){
				with4KHEVC("Main 10"),
				withServer(helpers.HARDWARE_ACCELERATION_DEVICE_CPU, 6, ffmpeg.Capabilities{}),
				requestProfile(helpers.HLS_PROFILE_2160P_16MBPS),
			},
			wantProfile: helpers.HLS_PROFILE_1080P_8MBPS,
		},
		{
			name:          "HEVC Main 10 for a declaring client runs the preflight",
			edits:         []func(*hlsDecisionInput){with4KHEVC("Main 10"), hevc},
			wantProfile:   helpers.HLS_PROFILE_REMUX,
			wantFallback:  helpers.HLS_PROFILE_1080P_8MBPS,
			wantPreflight: true,
		},
		{
			name:         "HEVCRemuxFallsBack/without video_codecs",
			edits:        []func(*hlsDecisionInput){with4KHEVC("Main 10")},
			wantProfile:  helpers.HLS_PROFILE_1080P_8MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_8MBPS,
			wantStatic:   true,
		},
		{
			name:         "HEVCRemuxFallsBack/Rext",
			edits:        []func(*hlsDecisionInput){with4KHEVC("Rext"), hevc},
			wantProfile:  helpers.HLS_PROFILE_1080P_8MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_8MBPS,
			wantStatic:   true,
		},
		{
			name: "HEVCRemuxFallsBack/Dolby Vision 5",
			edits: []func(*hlsDecisionInput){with4KHEVC("Main 10"), hevc, withVideo(func(v *database.VideoStream) {
				v.DvProfile = sql.NullInt64{Int64: 5, Valid: true}
				v.DvBlSignalCompatibilityID = sql.NullInt64{Int64: 0, Valid: true}
			})},
			wantProfile:  helpers.HLS_PROFILE_1080P_8MBPS,
			wantFallback: helpers.HLS_PROFILE_1080P_8MBPS,
			wantStatic:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := decisionTestInput(tt.edits...)
			verdictAsked := false
			lookup := in.LookupRemuxVerdict
			in.LookupRemuxVerdict = func() (remuxSafetyVerdict, bool) {
				verdictAsked = true
				return lookup()
			}

			decision, err := decideHLSPlayback(in)
			must.NoErr(t, err, "decideHLSPlayback")

			must.Eq(t, "EffectiveProfile", decision.EffectiveProfile, tt.wantProfile)
			must.Eq(t, "FallbackProfile", decision.FallbackProfile, tt.wantFallback)
			must.Eq(t, "NeedsRemuxPreflight", decision.NeedsRemuxPreflight, tt.wantPreflight)
			must.Eq(t, "CopyVideo", decision.CopyVideo, tt.wantProfile == helpers.HLS_PROFILE_REMUX)
			must.Eq(t, "static refusal", decision.RemuxStaticRefusal != "", tt.wantStatic)
			verdictReadAfterRefusal := tt.wantStatic && verdictAsked
			if verdictReadAfterRefusal {
				t.Fatal("a statically refused remux read the stored verdict")
			}
		})
	}
}

func TestDecideHLSPlayback_AudioSelection(t *testing.T) {
	videoOnly := func(in *hlsDecisionInput) { in.AudioStreams = nil }
	noTrack := func(in *hlsDecisionInput) { in.AudioTrack = nil }
	track := func(n int) func(*hlsDecisionInput) {
		return func(in *hlsDecisionInput) { in.AudioTrack = testIntPtr(n) }
	}
	explicit := func(codec helpers.HLSAudioCodec, maxChannels int) func(*hlsDecisionInput) {
		return func(in *hlsDecisionInput) { in.AudioProfile = explicitAudioRequest(codec, maxChannels) }
	}
	aacOnlyBuild := func(in *hlsDecisionInput) {
		in.Capabilities = ffmpeg.Capabilities{Probed: true, Encoders: map[string]bool{"aac": true}}
	}
	room := func(in *hlsDecisionInput) { in.IsRoom = true }

	var (
		selection *hlsInvalidAudioSelectionError
		metadata  *hlsAudioMetadataError
		encoder   *hlsAudioEncoderUnavailableError
	)
	tests := []struct {
		name        string
		edits       []func(*hlsDecisionInput)
		wantErr     any
		wantMessage string
		wantNoTrack bool
	}{
		{name: "AudioTrackValidation/video-only movie without a track starts", edits: []func(*hlsDecisionInput){videoOnly, noTrack}, wantNoTrack: true},
		{name: "AudioTrackValidation/video-only movie rejects a track", edits: []func(*hlsDecisionInput){videoOnly}, wantErr: &selection, wantMessage: "not valid for video-only"},
		{name: "AudioTrackValidation/movie with audio requires a track", edits: []func(*hlsDecisionInput){noTrack}, wantErr: &selection, wantMessage: "audio_track is required"},
		{name: "AudioTrackValidation/movie with audio rejects a track past the stream count", edits: []func(*hlsDecisionInput){track(1)}, wantErr: &selection, wantMessage: "out of range"},
		{name: "AudioTrackValidation/a room's stored track names nothing without audio", edits: []func(*hlsDecisionInput){videoOnly, room}, wantNoTrack: true},
		{name: "RejectsExplicitAudioForVideoOnlyMovie", edits: []func(*hlsDecisionInput){videoOnly, noTrack, explicit(helpers.HLSAudioCodecAC3, 2)}, wantErr: &selection, wantMessage: "video-only"},
		{
			name: "ExplicitAudioMissingChannelMetadata",
			edits: []func(*hlsDecisionInput){
				withAudio(func(a *database.AudioStream) { a.Codec = "dts"; a.CodecProfile = sql.NullString{}; a.Channels = 0 }),
				explicit(helpers.HLSAudioCodecAC3, 6),
			},
			wantErr: &metadata,
		},
		{
			name:        "ExplicitAudioEncoderUnavailable/explicit eac3 is refused",
			edits:       []func(*hlsDecisionInput){aacOnlyBuild, explicit(helpers.HLSAudioCodecEAC3, 6)},
			wantErr:     &encoder,
			wantMessage: `"eac3"`,
		},
		{
			name: "ExplicitAudioEncoderUnavailable/an unread encoder list is not a missing encoder",
			edits: []func(*hlsDecisionInput){
				func(in *hlsDecisionInput) {
					in.Capabilities = ffmpeg.Capabilities{Probed: true, EncodersUnknown: true}
				},
				explicit(helpers.HLSAudioCodecEAC3, 6),
			},
		},
		{name: "ExplicitAudioEncoderUnavailable/legacy audio still starts", edits: []func(*hlsDecisionInput){aacOnlyBuild}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := decideHLSPlayback(decisionTestInput(tt.edits...))
			if tt.wantErr == nil {
				must.NoErr(t, err, "decideHLSPlayback")
				must.Eq(t, "AudioTrack is nil", decision.AudioTrack == nil, tt.wantNoTrack)
				must.Eq(t, "SelectedAudio is nil", decision.SelectedAudio == nil, tt.wantNoTrack)
				return
			}
			isWantedType := errors.As(err, tt.wantErr)
			if !isWantedType {
				t.Fatalf("error = %v, want %T", err, tt.wantErr)
			}
			hasMessage := strings.Contains(err.Error(), tt.wantMessage)
			if !hasMessage {
				t.Fatalf("error = %v, want it to contain %q", err, tt.wantMessage)
			}
		})
	}
}

// Explicit requests always encode with the resolved profile (the legacy AAC copy
// gate never applies), and the channel maximum is a ceiling resolved against the
// selected source row.
func TestDecideHLSPlayback_ExplicitAudioResolution(t *testing.T) {
	tests := []struct {
		name           string
		sourceCodec    string
		sourceProfile  string
		sourceChannels int64
		sourceLayout   string
		request        *helpers.HLSAudioProfileRequest
		wantEncoder    string
		wantChannels   int
		wantBitrate    string
		wantLayout     string
	}{
		{
			name:        "copy-safe AAC 5.1 encodes to ac3 and keeps six channels",
			sourceCodec: "aac", sourceProfile: "LC", sourceChannels: 6, sourceLayout: "5.1(side)",
			request:     explicitAudioRequest(helpers.HLSAudioCodecAC3, 6),
			wantEncoder: "ac3", wantChannels: 6, wantBitrate: "640k", wantLayout: "5.1(side)",
		},
		{
			name:        "copy-safe AAC 5.1 encodes to eac3 and keeps six channels",
			sourceCodec: "aac", sourceProfile: "LC", sourceChannels: 6, sourceLayout: "5.1(side)",
			request:     explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6),
			wantEncoder: "eac3", wantChannels: 6, wantBitrate: "768k", wantLayout: "5.1(side)",
		},
		{
			name:        "DTS-HD MA 5.1 encodes to eac3 with six channels",
			sourceCodec: "dts", sourceProfile: "DTS-HD MA", sourceChannels: 6, sourceLayout: "5.1(side)",
			request:     explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6),
			wantEncoder: "eac3", wantChannels: 6, wantBitrate: "768k", wantLayout: "5.1(side)",
		},
		{
			name:        "DTS-HD MA 5.1 encodes to ac3 with six channels",
			sourceCodec: "dts", sourceProfile: "DTS-HD MA", sourceChannels: 6, sourceLayout: "5.1(side)",
			request:     explicitAudioRequest(helpers.HLSAudioCodecAC3, 6),
			wantEncoder: "ac3", wantChannels: 6, wantBitrate: "640k", wantLayout: "5.1(side)",
		},
		{
			// An explicit profile always encodes, so a source that already matches the
			// codec is not copied.
			name:        "matching ac3 source still encodes",
			sourceCodec: "ac3", sourceChannels: 6, sourceLayout: "5.1(side)",
			request:     explicitAudioRequest(helpers.HLSAudioCodecAC3, 6),
			wantEncoder: "ac3", wantChannels: 6, wantBitrate: "640k", wantLayout: "5.1(side)",
		},
		{
			name:        "mono is never upmixed",
			sourceCodec: "aac", sourceProfile: "LC", sourceChannels: 1, sourceLayout: "mono",
			request:     explicitAudioRequest(helpers.HLSAudioCodecAC3, 6),
			wantEncoder: "ac3", wantChannels: 1, wantBitrate: "192k", wantLayout: "mono",
		},
		{
			name:        "stereo is never upmixed",
			sourceCodec: "aac", sourceProfile: "LC", sourceChannels: 2, sourceLayout: "stereo",
			request:     explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6),
			wantEncoder: "eac3", wantChannels: 2, wantBitrate: "384k", wantLayout: "stereo",
		},
		{
			name:        "5.0 keeps its channel count and layout under a maximum of six",
			sourceCodec: "dts", sourceChannels: 5, sourceLayout: "5.0(side)",
			request:     explicitAudioRequest(helpers.HLSAudioCodecAC3, 6),
			wantEncoder: "ac3", wantChannels: 5, wantBitrate: "640k", wantLayout: "5.0(side)",
		},
		{
			name:        "5.1 downmixes to standard stereo under a maximum of two",
			sourceCodec: "dts", sourceProfile: "DTS-HD MA", sourceChannels: 6, sourceLayout: "5.1(side)",
			request:     explicitAudioRequest(helpers.HLSAudioCodecEAC3, 2),
			wantEncoder: "eac3", wantChannels: 2, wantBitrate: "384k", wantLayout: "stereo",
		},
		{
			name:        "7.1 downmixes to standard 5.1 under a maximum of six",
			sourceCodec: "truehd", sourceChannels: 8, sourceLayout: "7.1",
			request:     explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6),
			wantEncoder: "eac3", wantChannels: 6, wantBitrate: "768k", wantLayout: "5.1",
		},
		{
			name:        "a row without a stored layout resolves the standard name",
			sourceCodec: "dts", sourceChannels: 6,
			request:     explicitAudioRequest(helpers.HLSAudioCodecAC3, 6),
			wantEncoder: "ac3", wantChannels: 6, wantBitrate: "640k", wantLayout: "5.1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := decisionTestInput(
				requestProfile(helpers.HLS_PROFILE_720P_3MBPS),
				withAudio(func(a *database.AudioStream) {
					a.Codec = tt.sourceCodec
					a.CodecProfile = sql.NullString{String: tt.sourceProfile, Valid: tt.sourceProfile != ""}
					a.Channels = tt.sourceChannels
					a.ChannelLayout = sql.NullString{String: tt.sourceLayout, Valid: tt.sourceLayout != ""}
				}),
			)
			in.AudioProfile = tt.request

			decision, err := decideHLSPlayback(in)
			must.NoErr(t, err, "decideHLSPlayback")

			if decision.CopyAudio {
				t.Fatal("CopyAudio = true, want false: the legacy copy decision must not leak into explicit mode")
			}
			profile := decision.ResolvedAudioProfile
			if profile == nil {
				t.Fatal("ResolvedAudioProfile = nil, want the resolved explicit profile")
			}
			must.Eq(t, "Encoder", profile.Encoder, tt.wantEncoder)
			must.Eq(t, "Channels", profile.Channels, tt.wantChannels)
			must.Eq(t, "Bitrate", profile.Bitrate, tt.wantBitrate)
			must.Eq(t, "ChannelLayout", profile.ChannelLayout, tt.wantLayout)
			must.Eq(t, "SampleRate", profile.SampleRate, helpers.HLS_EXPLICIT_AUDIO_SAMPLE_RATE)
			must.Eq(t, "EffectiveAudio", decision.EffectiveAudio, profile)
			must.Eq(t, "RequestedAudioProfile", decision.RequestedAudioProfile, tt.request)
		})
	}
}

// A copy keeps the source's own tags, and an HDR source goes through the
// tone-map, which reads the matrix itself, so neither converts BT.601.
func TestDecideHLSPlayback_Flags(t *testing.T) {
	sd := func(space, transfer string) func(*hlsDecisionInput) {
		return withVideo(func(v *database.VideoStream) {
			v.Width = 720
			v.Height = 480
			v.ColorSpace = sql.NullString{String: space, Valid: space != ""}
			v.ColorTransfer = sql.NullString{String: transfer, Valid: transfer != ""}
		})
	}
	transcode := requestProfile(helpers.HLS_PROFILE_720P_3MBPS)
	audio := func(codec string, channels int64) func(*hlsDecisionInput) {
		return withAudio(func(a *database.AudioStream) {
			a.Codec = codec
			a.Channels = channels
		})
	}

	tests := []struct {
		name            string
		edits           []func(*hlsDecisionInput)
		wantBT601       bool
		wantTonemap     bool
		wantDeinterlace bool
		wantCopyAudio   bool
		wantDownmix     bool
	}{
		{name: "ConvertsBT601SourcesOnTranscode/untagged DVD transcode", edits: []func(*hlsDecisionInput){sd("", ""), transcode}, wantBT601: true, wantCopyAudio: true},
		{name: "ConvertsBT601SourcesOnTranscode/tagged PAL transcode", edits: []func(*hlsDecisionInput){sd("bt470bg", ""), transcode}, wantBT601: true, wantCopyAudio: true},
		{name: "ConvertsBT601SourcesOnTranscode/untagged HD transcode", edits: []func(*hlsDecisionInput){transcode}, wantCopyAudio: true},
		{name: "ConvertsBT601SourcesOnTranscode/HDR tone-map", edits: []func(*hlsDecisionInput){sd("bt470bg", "smpte2084"), transcode}, wantTonemap: true, wantCopyAudio: true},
		{name: "ConvertsBT601SourcesOnTranscode/a copy keeps the source tags", edits: []func(*hlsDecisionInput){sd("", ""), withVerdict(remuxSafetyVerdict{Safe: true})}, wantCopyAudio: true},
		{
			name:            "RemuxOrTranscode/InterlacedFallsBackToTranscodeWithDeinterlace",
			edits:           []func(*hlsDecisionInput){withVideo(func(v *database.VideoStream) { v.FieldOrder = sql.NullString{String: "tt", Valid: true} })},
			wantDeinterlace: true,
			wantCopyAudio:   true,
		},
		{name: "AACProfileGatesAudioCopy/confirmed LC copies", edits: []func(*hlsDecisionInput){transcode}, wantCopyAudio: true},
		{name: "AACProfileGatesAudioCopy/unknown profile transcodes", edits: []func(*hlsDecisionInput){transcode, withAudio(func(a *database.AudioStream) { a.CodecProfile = sql.NullString{} })}},
		{name: "DownmixAudio/copied AAC 5.1", edits: []func(*hlsDecisionInput){audio("aac", 6)}, wantCopyAudio: true},
		{name: "DownmixAudio/mono", edits: []func(*hlsDecisionInput){audio("ac3", 1)}},
		{name: "DownmixAudio/stereo", edits: []func(*hlsDecisionInput){audio("ac3", 2)}},
		{name: "DownmixAudio/2.1", edits: []func(*hlsDecisionInput){audio("ac3", 3)}, wantDownmix: true},
		{name: "DownmixAudio/7.1", edits: []func(*hlsDecisionInput){audio("truehd", 8)}, wantDownmix: true},
		{name: "DownmixAudio/unknown channel count", edits: []func(*hlsDecisionInput){audio("ac3", 0)}, wantDownmix: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := decideHLSPlayback(decisionTestInput(tt.edits...))
			must.NoErr(t, err, "decideHLSPlayback")

			must.Eq(t, "ConvertBT601", decision.ConvertBT601, tt.wantBT601)
			must.Eq(t, "TonemapHDR", decision.TonemapHDR, tt.wantTonemap)
			must.Eq(t, "Deinterlace", decision.Deinterlace, tt.wantDeinterlace)
			must.Eq(t, "CopyAudio", decision.CopyAudio, tt.wantCopyAudio)
			must.Eq(t, "DownmixAudio", decision.DownmixAudio, tt.wantDownmix)
			wantLegacyAudio := legacyEffectiveHLSAudio(decision.SelectedAudio, tt.wantCopyAudio)
			must.Eq(t, "EffectiveAudio", *decision.EffectiveAudio, *wantLegacyAudio)
		})
	}
}

func TestHLSDecisionFallback(t *testing.T) {
	in := decisionTestInput(with4KHEVC("Main 10"), func(in *hlsDecisionInput) {
		in.VideoCodecs = helpers.HLSVideoCodecs{HEVC: true}
	})
	decision, err := decideHLSPlayback(in)
	must.NoErr(t, err, "decideHLSPlayback")
	must.Eq(t, "remux CopyVideo", decision.CopyVideo, true)
	must.Eq(t, "remux TonemapHDR", decision.TonemapHDR, false)

	fallback := decision.fallback()
	must.Eq(t, "fallback EffectiveProfile", fallback.EffectiveProfile, helpers.HLS_PROFILE_1080P_8MBPS)
	must.Eq(t, "fallback CopyVideo", fallback.CopyVideo, false)
	must.Eq(t, "fallback TonemapHDR", fallback.TonemapHDR, true)
	must.Eq(t, "fallback NeedsRemuxPreflight", fallback.NeedsRemuxPreflight, false)
	must.Eq(t, "fallback RequestedProfile", fallback.RequestedProfile, helpers.HLS_PROFILE_REMUX)
}

func TestIsHDRStream(t *testing.T) {
	tests := []struct {
		name          string
		colorTransfer sql.NullString
		want          bool
	}{
		{name: "unset transfer is not HDR", colorTransfer: sql.NullString{}},
		{name: "empty transfer is not HDR", colorTransfer: sql.NullString{String: "", Valid: true}},
		{name: "SDR transfer is not HDR", colorTransfer: sql.NullString{String: "bt709", Valid: true}},
		{name: "PQ is HDR10", colorTransfer: sql.NullString{String: "smpte2084", Valid: true}, want: true},
		// ffprobe reports HLG with mixed case and the scanner stores it verbatim.
		{name: "HLG is matched case-insensitively", colorTransfer: sql.NullString{String: " ARIB-STD-B67 ", Valid: true}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isHDRStream(&database.VideoStream{ColorTransfer: tt.colorTransfer})
			if got != tt.want {
				t.Fatalf("isHDRStream(%q) = %v, want %v", tt.colorTransfer.String, got, tt.want)
			}
		})
	}
}

func TestIsInterlacedStream(t *testing.T) {
	tests := []struct {
		name       string
		fieldOrder sql.NullString
		want       bool
	}{
		// NULL means ffprobe reported no field order; it must stay eligible for
		// everything progressive content is.
		{name: "unset field order is progressive", fieldOrder: sql.NullString{}},
		{name: "progressive", fieldOrder: sql.NullString{String: "progressive", Valid: true}},
		{name: "empty string is progressive", fieldOrder: sql.NullString{String: "", Valid: true}},
		{name: "unrecognized value is progressive", fieldOrder: sql.NullString{String: "unknown", Valid: true}},
		{name: "top field first", fieldOrder: sql.NullString{String: "tt", Valid: true}, want: true},
		{name: "bottom field first", fieldOrder: sql.NullString{String: "bb", Valid: true}, want: true},
		{name: "top coded first displayed first", fieldOrder: sql.NullString{String: "tb", Valid: true}, want: true},
		{name: "bottom coded first displayed first", fieldOrder: sql.NullString{String: "bt", Valid: true}, want: true},
		{name: "matched case-insensitively", fieldOrder: sql.NullString{String: " TT ", Valid: true}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isInterlacedStream(&database.VideoStream{FieldOrder: tt.fieldOrder})
			if got != tt.want {
				t.Fatalf("isInterlacedStream(%q) = %v, want %v", tt.fieldOrder.String, got, tt.want)
			}
		})
	}
}

func TestIsBT601Stream(t *testing.T) {
	tagged := func(space string, width, height int64) *database.VideoStream {
		return &database.VideoStream{
			ColorSpace: sql.NullString{String: space, Valid: space != ""},
			Width:      width,
			Height:     height,
		}
	}

	tests := []struct {
		name   string
		stream *database.VideoStream
		want   bool
	}{
		{name: "NTSC tag", stream: tagged("smpte170m", 720, 480), want: true},
		{name: "PAL tag", stream: tagged("bt470bg", 720, 576), want: true},
		// The tag wins over the size either way.
		{name: "BT.601 tag on an HD frame", stream: tagged("smpte170m", 1920, 1080), want: true},
		{name: "BT.709 tag on an SD frame", stream: tagged("bt709", 720, 480)},
		{name: "untagged DVD frame", stream: tagged("", 720, 480), want: true},
		{name: "untagged PAL frame", stream: tagged("", 720, 576), want: true},
		{name: "unknown tag on an SD frame", stream: tagged("unknown", 640, 480), want: true},
		{name: "untagged 720p frame", stream: tagged("", 1280, 720)},
		{name: "untagged 1080p frame", stream: tagged("", 1920, 1080)},
		{name: "untagged frame taller than PAL", stream: tagged("", 1024, 600)},
		{name: "BT.2020 is never BT.601", stream: tagged("bt2020nc", 720, 480)},
		{name: "tags match case-insensitively", stream: tagged(" BT470BG ", 1920, 1080), want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isBT601Stream(tt.stream)
			if got != tt.want {
				t.Fatalf("isBT601Stream(%q %dx%d) = %v, want %v",
					tt.stream.ColorSpace.String, tt.stream.Width, tt.stream.Height, got, tt.want)
			}
		})
	}
}

func TestIsVFRStream(t *testing.T) {
	tests := []struct {
		name         string
		frameRate    float64
		avgFrameRate sql.NullString
		want         bool
	}{
		{name: "matching rates are constant", frameRate: 23.976, avgFrameRate: sql.NullString{String: "24000/1001", Valid: true}},
		{name: "rounding noise is constant", frameRate: 23.976, avgFrameRate: sql.NullString{String: "23976/1000", Valid: true}},
		{name: "diverging average is VFR", frameRate: 30, avgFrameRate: sql.NullString{String: "18574/1000", Valid: true}, want: true},
		{name: "unset average cannot prove VFR", frameRate: 23.976, avgFrameRate: sql.NullString{}},
		{name: "zero average cannot prove VFR", frameRate: 23.976, avgFrameRate: sql.NullString{String: "0/0", Valid: true}},
		{name: "unparseable average cannot prove VFR", frameRate: 23.976, avgFrameRate: sql.NullString{String: "garbage", Valid: true}},
		{name: "zero nominal rate cannot prove VFR", frameRate: 0, avgFrameRate: sql.NullString{String: "24/1", Valid: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isVFRStream(&database.VideoStream{FrameRate: tt.frameRate, AvgFrameRate: tt.avgFrameRate})
			if got != tt.want {
				t.Fatalf("isVFRStream(rate=%v, avg=%q) = %v, want %v", tt.frameRate, tt.avgFrameRate.String, got, tt.want)
			}
		})
	}
}

func TestIsCopySafeAACStream(t *testing.T) {
	tests := []struct {
		name     string
		codec    string
		profile  sql.NullString
		channels int64
		want     bool
	}{
		{name: "confirmed LC copies", codec: "aac", profile: sql.NullString{String: "LC", Valid: true}, channels: 2, want: true},
		// Channel count is deliberately not part of the gate: every browser
		// that decodes AAC-LC in fMP4 decodes it multichannel and downmixes at
		// the output device, so surround survives instead of being re-encoded
		// to stereo.
		{name: "5.1 copies", codec: "aac", profile: sql.NullString{String: "LC", Valid: true}, channels: 6, want: true},
		{name: "7.1 copies", codec: "aac", profile: sql.NullString{String: "LC", Valid: true}, channels: 8, want: true},
		// ffprobe reports the profile verbatim; case and padding must not matter.
		{name: "profile matched case-insensitively", codec: "aac", profile: sql.NullString{String: "lc", Valid: true}, want: true},
		{name: "profile trimmed", codec: "aac", profile: sql.NullString{String: " LC ", Valid: true}, want: true},
		{name: "codec matched case-insensitively", codec: "AAC", profile: sql.NullString{String: "LC", Valid: true}, want: true},
		{name: "HE-AAC transcodes", codec: "aac", profile: sql.NullString{String: "HE-AAC", Valid: true}},
		{name: "HE-AACv2 transcodes", codec: "aac", profile: sql.NullString{String: "HE-AACv2", Valid: true}},
		{name: "unknown profile cannot prove safety", codec: "aac", profile: sql.NullString{}},
		{name: "empty profile cannot prove safety", codec: "aac", profile: sql.NullString{String: "", Valid: true}},
		{name: "non-AAC never copies", codec: "ac3", profile: sql.NullString{String: "LC", Valid: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isCopySafeAACStream(&database.AudioStream{
				Codec:        tt.codec,
				CodecProfile: tt.profile,
				Channels:     tt.channels,
			})
			if got != tt.want {
				t.Fatalf("isCopySafeAACStream(%q, %q, %dch) = %v, want %v", tt.codec, tt.profile.String, tt.channels, got, tt.want)
			}
		})
	}
}

// Copied tracks report their stored source values, encoded tracks the stereo AAC
// fallback.
func TestLegacyEffectiveHLSAudio(t *testing.T) {
	copied := legacyEffectiveHLSAudio(&database.AudioStream{
		Codec:         "aac",
		BitRate:       192000,
		Channels:      6,
		ChannelLayout: sql.NullString{String: "5.1(side)", Valid: true},
		SampleRate:    sql.NullInt64{Int64: 48000, Valid: true},
	}, true)
	want := helpers.HLSResolvedAudioProfile{
		Codec:         helpers.HLSAudioCodecAAC,
		Channels:      6,
		ChannelLayout: "5.1(side)",
		Bitrate:       "192000",
		SampleRate:    48000,
	}
	if *copied != want {
		t.Fatalf("copied profile = %+v, want %+v", *copied, want)
	}

	encoded := legacyEffectiveHLSAudio(&database.AudioStream{Codec: "dts", Channels: 6}, false)
	wantEncoded := helpers.HLSResolvedAudioProfile{
		Codec:         helpers.HLSAudioCodecAAC,
		Encoder:       "aac",
		Channels:      2,
		ChannelLayout: "stereo",
		Bitrate:       helpers.HLS_LEGACY_AUDIO_BITRATE,
	}
	if *encoded != wantEncoded {
		t.Fatalf("encoded profile = %+v, want %+v", *encoded, wantEncoded)
	}
}

func TestIsRemuxCandidate(t *testing.T) {
	hevc := helpers.HLSVideoCodecs{HEVC: true}
	main10 := database.VideoStream{
		Codec:         "hevc",
		CodecProfile:  sql.NullString{String: "Main 10", Valid: true},
		PixelFormat:   sql.NullString{String: "yuv420p10le", Valid: true},
		ColorTransfer: sql.NullString{String: "smpte2084", Valid: true},
	}
	withDolbyVision := func(profile, compatibility int64) database.VideoStream {
		stream := main10
		stream.DvProfile = sql.NullInt64{Int64: profile, Valid: true}
		stream.DvBlSignalCompatibilityID = sql.NullInt64{Int64: compatibility, Valid: true}
		return stream
	}
	with := func(edit func(*database.VideoStream)) database.VideoStream {
		stream := main10
		edit(&stream)
		return stream
	}

	tests := []struct {
		name        string
		stream      database.VideoStream
		videoCodecs helpers.HLSVideoCodecs
		want        bool
	}{
		{name: "H.264 stays on the browser-safe rules", stream: database.VideoStream{Codec: "h264"}, want: true},
		{name: "H.264 High 10 is still refused with hevc", stream: database.VideoStream{Codec: "h264", CodecProfile: sql.NullString{String: "High 10", Valid: true}}, videoCodecs: hevc},
		{name: "HEVC without the request", stream: main10},
		{name: "HEVC Main 8-bit without the request", stream: with(func(s *database.VideoStream) {
			s.CodecProfile.String = "Main"
			s.PixelFormat.String = "yuv420p"
		})},
		{name: "HEVC Main 10 HDR10", stream: main10, videoCodecs: hevc, want: true},
		{name: "HEVC Main 8-bit", stream: with(func(s *database.VideoStream) {
			s.CodecProfile.String = "Main"
			s.PixelFormat.String = "yuv420p"
		}), videoCodecs: hevc, want: true},
		{name: "HEVC with nothing probed", stream: database.VideoStream{Codec: "hevc"}, videoCodecs: hevc, want: true},
		{name: "HEVC Rext", stream: with(func(s *database.VideoStream) { s.CodecProfile.String = "Rext" }), videoCodecs: hevc},
		{name: "HEVC 4:2:2", stream: with(func(s *database.VideoStream) { s.PixelFormat.String = "yuv422p10le" }), videoCodecs: hevc},
		{name: "HEVC 12-bit", stream: with(func(s *database.VideoStream) { s.BitDepth = sql.NullInt64{Int64: 12, Valid: true} }), videoCodecs: hevc},
		{name: "HEVC interlaced", stream: with(func(s *database.VideoStream) { s.FieldOrder = sql.NullString{String: "tt", Valid: true} }), videoCodecs: hevc},
		{name: "Dolby Vision 7 on an HDR10 base layer", stream: withDolbyVision(7, 6), videoCodecs: hevc, want: true},
		{name: "Dolby Vision 8.1", stream: withDolbyVision(8, 1), videoCodecs: hevc, want: true},
		{name: "Dolby Vision 8.4 HLG", stream: withDolbyVision(8, 4), videoCodecs: hevc, want: true},
		{name: "Dolby Vision 5 has no base layer", stream: withDolbyVision(5, 0), videoCodecs: hevc},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason := isRemuxCandidate(&tt.stream, tt.videoCodecs)
			if got != tt.want {
				t.Fatalf("isRemuxCandidate = %t (%s), want %t", got, reason, tt.want)
			}
			if !got && reason == "" {
				t.Fatal("a refusal carries no reason")
			}
		})
	}
}

func TestIsBrowserSafeH264RemuxCandidate_PixelFormats(t *testing.T) {
	tests := []struct {
		pixelFormat string
		wantSafe    bool
	}{
		{"yuv420p", true},
		{"yuvj420p", true},
		// 8-bit 4:2:0 names that a "contains 10/12" marker list misread.
		{"nv12", true},
		{"nv21", true},
		{"", true},
		{"yuv420p10le", false},
		{"yuv422p", false},
		{"yuv444p", false},
		{"gray", false},
	}

	for _, tt := range tests {
		t.Run(tt.pixelFormat, func(t *testing.T) {
			stream := database.VideoStream{
				Codec:        "h264",
				CodecProfile: sql.NullString{String: "High", Valid: true},
				BitDepth:     sql.NullInt64{Int64: 8, Valid: true},
				PixelFormat:  sql.NullString{String: tt.pixelFormat, Valid: tt.pixelFormat != ""},
			}

			safe, reason := isBrowserSafeH264RemuxCandidate(&stream)
			if safe != tt.wantSafe {
				t.Fatalf("pixel format %q: got safe=%t (%s), want %t", tt.pixelFormat, safe, reason, tt.wantSafe)
			}
		})
	}
}
