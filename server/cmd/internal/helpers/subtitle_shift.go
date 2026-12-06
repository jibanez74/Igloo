package helpers

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Anything after the end timestamp is cue settings that must survive untouched.
var webvttCueTiming = regexp.MustCompile(
	`^((?:\d+:)?\d{2}:\d{2}\.\d{3})\s+-->\s+((?:\d+:)?\d{2}:\d{2}\.\d{3})(.*)$`,
)

// Cues are extracted with absolute timestamps but an HLS session started with
// -ss has a timeline beginning at zero, so cues shift to match. Cues ending
// before the new zero are dropped; one straddling it keeps its text with start
// clamped to zero.
func ShiftWebVTT(raw []byte, offsetSec float64) []byte {
	if len(raw) == 0 || offsetSec <= 0 {
		return raw
	}

	lines := strings.Split(string(raw), "\n")
	shifted := make([]string, 0, len(lines))

	droppingCue := false

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		if trimmed == "" {
			droppingCue = false
			shifted = append(shifted, line)
			continue
		}

		match := webvttCueTiming.FindStringSubmatch(trimmed)
		if match == nil {
			if droppingCue {
				continue
			}
			shifted = append(shifted, line)
			continue
		}

		startSec, startErr := parseWebVTTTimestamp(match[1])
		endSec, endErr := parseWebVTTTimestamp(match[2])
		if startErr != nil || endErr != nil {
			shifted = append(shifted, line)
			continue
		}

		newEnd := endSec - offsetSec
		if newEnd < 0 {
			droppingCue = true
			shifted = dropTrailingCueIdentifier(shifted)
			continue
		}

		newStart := max(startSec-offsetSec, 0)

		droppingCue = false
		shifted = append(shifted, fmt.Sprintf(
			"%s --> %s%s",
			formatWebVTTTimestamp(newStart),
			formatWebVTTTimestamp(newEnd),
			match[3],
		))
	}

	return []byte(strings.Join(shifted, "\n"))
}

func dropTrailingCueIdentifier(lines []string) []string {
	if len(lines) == 0 {
		return lines
	}

	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return lines
	}

	if strings.HasPrefix(last, "WEBVTT") ||
		strings.HasPrefix(last, "NOTE") ||
		strings.HasPrefix(last, "STYLE") ||
		strings.HasPrefix(last, "REGION") {
		return lines
	}

	return lines[:len(lines)-1]
}

func parseWebVTTTimestamp(value string) (float64, error) {
	parts := strings.Split(value, ":")
	if len(parts) == 2 {
		parts = append([]string{"0"}, parts...)
	}
	if len(parts) != 3 {
		return 0, fmt.Errorf("invalid WebVTT timestamp %q", value)
	}

	hours, hoursErr := strconv.Atoi(parts[0])
	minutes, minutesErr := strconv.Atoi(parts[1])
	seconds, secondsErr := strconv.ParseFloat(parts[2], 64)
	err := errors.Join(hoursErr, minutesErr, secondsErr)
	if err != nil {
		return 0, err
	}

	return float64(hours)*3600 + float64(minutes)*60 + seconds, nil
}

func formatWebVTTTimestamp(totalSec float64) string {
	if totalSec < 0 {
		totalSec = 0
	}

	// Round to milliseconds first so 59.9999 does not format as ":60.000".
	totalMillis := int64(totalSec*1000 + 0.5)

	hours := totalMillis / 3600000
	totalMillis -= hours * 3600000
	minutes := totalMillis / 60000
	totalMillis -= minutes * 60000
	seconds := totalMillis / 1000
	millis := totalMillis - seconds*1000

	return fmt.Sprintf("%02d:%02d:%02d.%03d", hours, minutes, seconds, millis)
}
