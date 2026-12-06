package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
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

	cmd := exec.CommandContext(ctx, f.bin, seekLandingArgs(params)...)
	cmd.SysProcAttr = childProcessAttributes()
	var stdout bytes.Buffer
	var stderr subtitleStderr
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		return 0, commandError("ffmpeg seek measurement failed", ctx, err, stderr.String())
	}

	firstPTS := framecrcFirstPTS(stdout.Bytes())
	landing, found := firstPTS[0]
	if !found {
		return 0, errors.New("ffmpeg seek measurement copied no video packet")
	}
	return landing, nil
}

func seekLandingArgs(params SeekLandingParams) []string {
	args := []string{"-v", "error", "-nostdin"}
	args = append(args, hlsProbeArgs()...)
	args = append(args, hlsSeekArgs(params.StartSec, true)...)
	return append(args,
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

func framecrcFirstPTS(listing []byte) map[int]float64 {
	timeBases := map[int]float64{}
	first := map[int]float64{}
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

		ts, err := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		noPTS := err != nil || ts == math.MinInt64
		if noPTS {
			ts, err = strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64)
			if err != nil || ts == math.MinInt64 {
				continue
			}
		}
		first[stream] = float64(ts) * timeBase
	}
	return first
}
