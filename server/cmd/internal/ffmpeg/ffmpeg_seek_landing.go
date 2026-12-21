package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

type SeekLandingParams struct {
	SourcePath       string
	VideoStreamIndex int
	StartSec         float64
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
	return append(args, hlsSeekArgs(params.StartSec, true)...)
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

// Where a copy-video session's streams begin after its seek, in seconds from
// the container start.
type SeekLandingStreams struct {
	VideoSec float64
	// How long before its display time the copied keyframe is decoded: the
	// stream's reorder delay, two frames with two B-frames.
	VideoDecodeLeadSec float64
	AudioSec           float64
	// False when the demuxer returns no audio packet after the seek: Matroska
	// past the end of the track. MP4 returns the track's last sample instead.
	HasAudio bool
}

// SeekLanding that also reports the first packet of the session's audio
// stream after the same seek. FFmpeg reads the source until that packet turns
// up, however far on it is, so the caller's deadline is what bounds a
// measurement of late audio.
func (f *ffmpeg) SeekLandingWithAudio(ctx context.Context, params SeekLandingParams, audioStreamIndex int) (SeekLandingStreams, error) {
	var streams SeekLandingStreams
	if strings.TrimSpace(params.SourcePath) == "" {
		return streams, fmt.Errorf("source path is required")
	}
	if params.VideoStreamIndex < 0 || audioStreamIndex < 0 {
		return streams, fmt.Errorf("stream indices must be non-negative")
	}
	if params.StartSec <= 0 {
		return streams, fmt.Errorf("start must be greater than zero")
	}

	const action = "ffmpeg seek measurement failed"
	audioRead, audioWrite, err := os.Pipe()
	if err != nil {
		return streams, fmt.Errorf("%s: %w", action, err)
	}
	defer audioRead.Close()

	cmd := exec.CommandContext(ctx, f.bin, seekLandingWithAudioArgs(params, audioStreamIndex)...)
	cmd.SysProcAttr = childProcessAttributes()
	cmd.ExtraFiles = []*os.File{audioWrite}
	var videoListing bytes.Buffer
	var stderr subtitleStderr
	cmd.Stdout = &videoListing
	cmd.Stderr = &stderr
	err = cmd.Start()
	_ = audioWrite.Close()
	if err != nil {
		return streams, commandError(action, ctx, err, "")
	}
	audioListing, readErr := io.ReadAll(audioRead)
	err = cmd.Wait()
	if err != nil {
		return streams, commandError(action, ctx, err, stderr.String())
	}
	if readErr != nil {
		return streams, fmt.Errorf("%s: %w", action, readErr)
	}

	landing, found := framecrcFirstPackets(videoListing.Bytes())[0]
	if !found {
		return streams, errors.New("ffmpeg seek measurement copied no video packet")
	}
	streams.VideoSec = landing.presentSec
	streams.VideoDecodeLeadSec = landing.presentSec - landing.decodeSec
	audio, hasAudio := framecrcFirstPackets(audioListing)[0]
	streams.AudioSec = audio.presentSec
	streams.HasAudio = hasAudio
	return streams, nil
}

// One listing per stream, the audio's on descriptor 3 (the first of
// cmd.ExtraFiles): a single listing of both streams ends with whichever stream
// reaches its frame limit first.
func seekLandingWithAudioArgs(params SeekLandingParams, audioStreamIndex int) []string {
	return append(seekLandingInputArgs(params),
		"-i", params.SourcePath,
		"-copyts",
		"-start_at_zero",
		"-map", fmt.Sprintf("0:%d", params.VideoStreamIndex),
		"-c", "copy",
		"-frames:v", "1",
		"-f", "framecrc",
		"pipe:1",
		"-map", fmt.Sprintf("0:%d", audioStreamIndex),
		"-c", "copy",
		"-frames:a", "1",
		"-f", "framecrc",
		"pipe:3",
	)
}

// A listed packet's times in seconds. Either stands in for the other when
// FFmpeg lists it as missing.
type framecrcTimes struct {
	decodeSec  float64
	presentSec float64
}

func framecrcFirstPackets(listing []byte) map[int]framecrcTimes {
	timeBases := map[int]float64{}
	first := map[int]framecrcTimes{}
	for line := range strings.Lines(string(listing)) {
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
			continue
		}

		isPacket := line != "" && !strings.HasPrefix(line, "#")
		if !isPacket {
			continue
		}

		// "stream, dts, pts, duration, size, crc[, flags...]"
		fields := strings.Split(line, ",")
		if len(fields) < 3 {
			continue
		}
		stream, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil {
			continue
		}
		_, seen := first[stream]
		timeBase, known := timeBases[stream]
		if seen || !known {
			continue
		}

		dts, dtsErr := strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64)
		pts, ptsErr := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		hasDTS := dtsErr == nil && dts != math.MinInt64
		hasPTS := ptsErr == nil && pts != math.MinInt64
		if !hasDTS && !hasPTS {
			continue
		}
		if !hasPTS {
			pts = dts
		}
		if !hasDTS {
			dts = pts
		}
		first[stream] = framecrcTimes{decodeSec: float64(dts) * timeBase, presentSec: float64(pts) * timeBase}
	}
	return first
}
