package helpers

import (
	"bytes"
	"regexp"
)

// How WebVTT markup begins, as a browser reads it: a start or end tag of one
// of its names, up to the character that ends the name, or a timestamp tag.
// FFmpeg's encoder writes <i>, <b> and <u> itself, and its SubRip decoder
// passes on a tag with a class and a timestamp as the text they were.
var (
	webvttTagHead   = regexp.MustCompile(`^</?(?:c|i|b|u|v|lang|ruby|rt)[ \t\r\n.>]`)
	webvttTimestamp = regexp.MustCompile(`^<(?:\d+:)?[0-5]\d:[0-5]\d\.\d{3}>`)
)

// Longer than a tag's head or a timestamp tag. A pattern is matched against
// this much of the text and no more, so its cost does not grow with the cue.
const webvttTagWindow = 32

// FFmpeg's WebVTT encoder writes cue text as it decoded it, so a "<" that was
// text in the source reaches the browser as the start of a tag, and the text up
// to the next ">" is not shown. Escapes every "<" in cue text that does not
// begin WebVTT markup. "&" is left alone: a source may carry character
// references, which the browser already reads as the source meant.
func EscapeWebVTTText(raw []byte) []byte {
	// Most tracks have none, and are served without a look at their lines.
	hasBracket := bytes.IndexByte(raw, '<') >= 0
	if !hasBracket {
		return raw
	}

	// Allocated at the first "<" to escape: a track whose every "<" is markup,
	// as one with italics is, is served without a copy being made.
	var escaped []byte
	kept := 0
	for pos := 0; pos < len(raw); {
		line, next := webvttLine(raw, pos)
		pos = next
		isTiming := webvttCueTiming.Match(bytes.TrimSpace(line))
		if !isTiming {
			continue
		}
		end := webvttCueTextEnd(raw, pos)
		text := raw[pos:end]
		lastClose := bytes.LastIndexByte(text, '>')
		for at := webvttTextBracket(text, 0, lastClose); at >= 0; at = webvttTextBracket(text, at+1, lastClose) {
			if escaped == nil {
				escaped = make([]byte, 0, len(raw)+64)
			}
			escaped = append(escaped, raw[kept:pos+at]...)
			escaped = append(escaped, "&lt;"...)
			kept = pos + at + 1
		}
		pos = end
	}
	if escaped == nil {
		return raw
	}
	return append(escaped, raw[kept:]...)
}

// The line of raw that begins at pos, and where the next one does.
func webvttLine(raw []byte, pos int) ([]byte, int) {
	end := bytes.IndexByte(raw[pos:], '\n')
	if end < 0 {
		return raw[pos:], len(raw)
	}
	return raw[pos : pos+end], pos + end + 1
}

// Where the text of the cue whose first line begins at pos ends. Only an empty
// line ends it: FFmpeg writes a line of one space for a hard space on a line of
// its own, and the browser reads on past it.
func webvttCueTextEnd(raw []byte, pos int) int {
	for pos < len(raw) {
		line, next := webvttLine(raw, pos)
		isEmpty := len(bytes.TrimSuffix(line, []byte("\r"))) == 0
		if isEmpty {
			return pos
		}
		pos = next
	}
	return len(raw)
}

// The offset, at or after from, of the next "<" in a cue's text that begins no
// WebVTT markup, or -1. lastClose is where the last ">" of the text is: a "<"
// after it closes nowhere, and is text without a search for where it might.
func webvttTextBracket(text []byte, from, lastClose int) int {
	for from < len(text) {
		open := bytes.IndexByte(text[from:], '<')
		if open < 0 {
			return -1
		}
		from += open
		tagLen := 0
		closes := from < lastClose
		if closes {
			tagLen = webvttTagLen(text[from:])
		}
		if tagLen == 0 {
			return from
		}
		from += tagLen
	}
	return -1
}

// The length of the WebVTT markup that text, with a ">" somewhere in it, begins
// with, or 0 when its "<" is text. A tag's classes and annotation run to the
// next ">", over the ends of lines and any "<" on the way, as a browser reads
// them.
func webvttTagLen(text []byte) int {
	head := text[:min(len(text), webvttTagWindow)]
	timestampLen := len(webvttTimestamp.Find(head))
	if timestampLen > 0 {
		return timestampLen
	}
	headLen := len(webvttTagHead.Find(head))
	if headLen == 0 {
		return 0
	}
	// The head's last character is the ">" or begins what runs up to it.
	return headLen + bytes.IndexByte(text[headLen-1:], '>')
}
