package ffmpeg

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"

	"igloo/cmd/internal/helpers"
)

type SeekLandingParams struct {
	SourcePath       string
	VideoStreamIndex int
	StartSec         float64
	AccurateSeek     bool // Measure decoded audio after the transcode input trim.
}

// Returns the first copied video packet's time in seconds from the container
// start, not its raw PTS. The input seek does not simply land on the last
// keyframe at or before the start: with B-frames Matroska aims 3/23 s early (a
// whole GOP back), and MP4 picks by decode time, which can land after the
// start. Rather than model those rules, run the same seek.
func (f *ffmpeg) SeekLanding(ctx context.Context, params SeekLandingParams) (float64, error) {
	if strings.TrimSpace(params.SourcePath) == "" {
		return 0, fmt.Errorf("source path is required")
	}
	if params.VideoStreamIndex < 0 {
		return 0, fmt.Errorf("video stream index must be non-negative")
	}
	if params.StartSec <= 0 {
		return 0, fmt.Errorf("start must be greater than zero")
	}

	var stdout bytes.Buffer
	err := f.run(ctx, "ffmpeg seek measurement failed", seekLandingArgs(params), &stdout)
	if err != nil {
		return 0, err
	}

	landing, found := framecrcFirstPackets(stdout.Bytes())[0]
	if !found {
		return 0, errors.New("ffmpeg seek measurement copied no video packet")
	}
	return landing.presentSec, nil
}

func seekLandingInputArgs(params SeekLandingParams) []string {
	args := []string{"-v", "error", "-nostdin"}
	args = append(args, hlsProbeArgs()...)
	return append(args, hlsSeekArgs(params.StartSec, !params.AccurateSeek)...)
}

func seekLandingArgs(params SeekLandingParams) []string {
	return append(seekLandingInputArgs(params),
		"-i", params.SourcePath,
		"-map", fmt.Sprintf("0:%d", params.VideoStreamIndex),
		"-c", "copy",
		"-copyts",
		"-start_at_zero",
		"-frames:v", "1",
		"-f", "framecrc",
		"pipe:1",
	)
}

// Where the selected streams begin after a seek, in seconds from
// the container start.
type SeekLandingStreams struct {
	VideoSec float64
	// How long before its display time the copied keyframe is decoded: the
	// stream's reorder delay, two frames with two B-frames.
	VideoDecodeLeadSec float64
	AudioSec           float64
	// False when no audio was seen before EOF or the measurement cutoff.
	HasAudio bool
}

// Stop at the first usable audio and video timestamps or when video passes
// the latest audio we could pad to the requested start.
func (f *ffmpeg) SeekLandingWithAudio(ctx context.Context, params SeekLandingParams, audioStreamIndex int) (SeekLandingStreams, error) {
	var streams SeekLandingStreams
	if strings.TrimSpace(params.SourcePath) == "" {
		return streams, fmt.Errorf("source path is required")
	}
	if params.VideoStreamIndex < 0 || audioStreamIndex < 0 {
		return streams, fmt.Errorf("stream indices must be non-negative")
	}
	if params.StartSec < 0 {
		return streams, fmt.Errorf("start must be nonnegative")
	}

	const action = "ffmpeg seek measurement failed"
	readCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(readCtx, f.bin, seekLandingWithAudioArgs(params, audioStreamIndex)...)
	cmd.SysProcAttr = childProcessAttributes()
	var stderr subtitleStderr
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return streams, fmt.Errorf("%s: %w", action, err)
	}
	err = cmd.Start()
	if err != nil {
		return streams, commandError(action, ctx, err, "")
	}

	scanner := bufio.NewScanner(stdout)
	timeBases := framecrcTimeBases{}
	haveVideo, done := false, false
	for scanner.Scan() {
		line := scanner.Text()
		stream, packet, ok := timeBases.parse(line)
		if params.AccurateSeek && strings.HasPrefix(line, "audio ") {
			pts, parseErr := strconv.ParseInt(strings.TrimPrefix(line, "audio "), 10, 64)
			if parseErr != nil || pts == math.MinInt64 {
				continue
			}
			stream, ok = 1, true
			packet.presentSec = float64(pts) / helpers.HLS_EXPLICIT_AUDIO_SAMPLE_RATE
		}
		if !ok {
			continue
		}
		switch stream {
		case 0:
			if !haveVideo {
				streams.VideoSec = packet.presentSec
				streams.VideoDecodeLeadSec = packet.presentSec - packet.decodeSec
				haveVideo = true
			}
			done = packet.decodeSec > params.StartSec+hlsMaxAudioPadSec
		case 1:
			if !streams.HasAudio {
				streams.AudioSec = packet.presentSec
				streams.HasAudio = true
			}
		}
		done = done || (haveVideo && streams.HasAudio)
		if done {
			break
		}
	}
	// A deliberate early stop has a nonzero exit status. Always reap it and
	// give parent cancellation precedence, even if the last packet just arrived.
	readErr := scanner.Err()
	if done || readErr != nil {
		stop()
	}
	err = cmd.Wait()
	if readErr != nil {
		return SeekLandingStreams{}, commandError(action, ctx, readErr, stderr.String())
	}
	if ctx.Err() != nil || (!done && err != nil) {
		return SeekLandingStreams{}, commandError(action, ctx, err, stderr.String())
	}
	if !haveVideo {
		return SeekLandingStreams{}, errors.New("ffmpeg seek measurement copied no video packet")
	}
	return streams, nil
}

func seekLandingWithAudioArgs(params SeekLandingParams, audioStreamIndex int) []string {
	args := append(seekLandingInputArgs(params),
		"-i", params.SourcePath, "-copyts", "-start_at_zero",
		"-map", fmt.Sprintf("0:%d", params.VideoStreamIndex))
	audio := fmt.Sprintf("0:%d", audioStreamIndex)
	if params.AccurateSeek {
		// A copied packet may be entirely trimmed away. Report the first surviving
		// frame before encoding. Use separate muxers so waiting for the audio
		// encoder to open cannot buffer video past the measurement horizon.
		return append(args, "-c:v", "copy", "-flush_packets", "1", "-f", "framecrc", "pipe:1",
			"-map", audio, "-c:a", "pcm_s16le", "-ar", strconv.Itoa(helpers.HLS_EXPLICIT_AUDIO_SAMPLE_RATE),
			"-frames:a", "1", "-stats_enc_pre", "pipe:1", "-stats_enc_pre_fmt", "audio {pts}", "-f", "null", "-")
	}
	// Copy-video uses one interleaved listing to preserve packet order.
	return append(args, "-map", audio,
		"-c", "copy", "-max_interleave_delta", "1", "-flush_packets", "1",
		"-f", "framecrc", "pipe:1",
	)
}

// A listed packet's times in seconds. Either stands in for the other when
// FFmpeg lists it as missing.
type framecrcTimes struct {
	decodeSec  float64
	presentSec float64
}

func framecrcFirstPackets(listing []byte) map[int]framecrcTimes {
	timeBases := framecrcTimeBases{}
	first := map[int]framecrcTimes{}
	for line := range strings.Lines(string(listing)) {
		stream, packet, ok := timeBases.parse(line)
		_, seen := first[stream]
		if ok && !seen {
			first[stream] = packet
		}
	}
	return first
}

type framecrcTimeBases map[int]float64

func (timeBases framecrcTimeBases) parse(line string) (int, framecrcTimes, bool) {
	line = strings.TrimSpace(line)

	// "#tb 0: 1/1000"
	timeBaseLine, isTimeBase := strings.CutPrefix(line, "#tb ")
	if isTimeBase {
		index, fraction, _ := strings.Cut(timeBaseLine, ": ")
		num, den, _ := strings.Cut(fraction, "/")
		stream, indexErr := strconv.Atoi(index)
		numerator, numErr := strconv.ParseFloat(num, 64)
		denominator, denErr := strconv.ParseFloat(den, 64)
		valid := indexErr == nil && numErr == nil && denErr == nil && denominator > 0
		if valid {
			timeBases[stream] = numerator / denominator
		}
		return 0, framecrcTimes{}, false
	}

	isPacket := line != "" && !strings.HasPrefix(line, "#")
	if !isPacket {
		return 0, framecrcTimes{}, false
	}

	// "stream, dts, pts, duration, size, crc[, flags...]"
	fields := strings.Split(line, ",")
	if len(fields) < 3 {
		return 0, framecrcTimes{}, false
	}
	stream, err := strconv.Atoi(strings.TrimSpace(fields[0]))
	if err != nil {
		return 0, framecrcTimes{}, false
	}

	timeBase, known := timeBases[stream]
	if !known {
		return 0, framecrcTimes{}, false
	}

	dts, dtsErr := strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64)
	pts, ptsErr := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
	hasDTS := dtsErr == nil && dts != math.MinInt64
	hasPTS := ptsErr == nil && pts != math.MinInt64
	if !hasDTS && !hasPTS {
		return 0, framecrcTimes{}, false
	}
	if !hasPTS {
		pts = dts
	}
	if !hasDTS {
		dts = pts
	}
	return stream, framecrcTimes{decodeSec: float64(dts) * timeBase, presentSec: float64(pts) * timeBase}, true
}
