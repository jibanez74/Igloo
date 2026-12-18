package helpers

import (
	"bytes"
	"regexp"
)

// What a browser reads as WebVTT markup: a start or end tag of one of its
// names, with classes or an annotation, or a timestamp, closed on its line.
// FFmpeg's encoder writes <i>, <b> and <u> itself, and its SubRip decoder
// passes on a tag with a class and a timestamp as the text they were.
var webvttTag = regexp.MustCompile(
	`^<(?:/?(?:c|i|b|u|v|lang|ruby|rt)(?:[ \t.][^<>]*)?|(?:\d+:)?\d{2}:\d{2}\.\d{3})>`,
)

// FFmpeg's WebVTT encoder writes cue text as it decoded it, so a "<" that was
// text in the source reaches the browser as the start of a tag, and the text up
// to the next ">" is not shown. Escapes every "<" in cue text that does not
// begin WebVTT markup. "&" is left alone: a source may carry character
// references, which the browser already reads as the source meant.
func EscapeWebVTTText(raw []byte) []byte {
	needsEscape := hasWebVTTTextToEscape(raw)
	if !needsEscape {
		return raw
	}

	lines := bytes.Split(raw, []byte("\n"))
	inCue := false
	for i, line := range lines {
		// Only an empty line ends a cue: FFmpeg writes a line of one space for
		// a hard space on a line of its own, and the browser reads on past it.
		isEmpty := len(bytes.TrimSuffix(line, []byte("\r"))) == 0
		if isEmpty {
			inCue = false
			continue
		}
		if !inCue {
			inCue = webvttCueTiming.Match(bytes.TrimSpace(line))
			continue
		}
		lines[i] = escapeWebVTTLine(line)
	}
	return bytes.Join(lines, []byte("\n"))
}

// Nearly every track has none, and is then served without a copy being made.
// A tag is matched within its line, as escapeWebVTTLine matches it.
func hasWebVTTTextToEscape(raw []byte) bool {
	for {
		at := bytes.IndexByte(raw, '<')
		if at < 0 {
			return false
		}
		raw = raw[at:]
		tagLen := webvttTagLen(raw)
		if tagLen == 0 {
			return true
		}
		raw = raw[tagLen:]
	}
}

func escapeWebVTTLine(line []byte) []byte {
	needsEscape := hasWebVTTTextToEscape(line)
	if !needsEscape {
		return line
	}

	escaped := make([]byte, 0, len(line)+len("&lt;"))
	for len(line) > 0 {
		if line[0] != '<' {
			escaped = append(escaped, line[0])
			line = line[1:]
			continue
		}
		tagLen := webvttTagLen(line)
		if tagLen == 0 {
			escaped = append(escaped, "&lt;"...)
			line = line[1:]
			continue
		}
		escaped = append(escaped, line[:tagLen]...)
		line = line[tagLen:]
	}
	return escaped
}

// The length of the WebVTT markup text begins with, or 0. An annotation does
// not run past its line: a ">" on a later one closes no tag here.
func webvttTagLen(text []byte) int {
	lineEnd := bytes.IndexByte(text, '\n')
	if lineEnd >= 0 {
		text = text[:lineEnd]
	}
	return len(webvttTag.Find(text))
}
