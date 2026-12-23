package helpers

import (
	"bytes"
	"regexp"
)

// How WebVTT markup begins, as a browser reads it: a start or end tag of one
// of its names, up to the character that ends the name, or a timestamp, here
// from the ":" after its first number, which is hours when another ":" follows
// the minutes. FFmpeg's encoder writes <i>, <b> and <u> itself, and the SubRip
// decoder of an upstream FFmpeg passes on a tag with a class and a timestamp as
// the text they were.
var (
	webvttTagHead         = regexp.MustCompile(`^</?(?:c|i|b|u|v|lang|ruby|rt)[ \t\f\r\n.>]`)
	webvttTimestampTail   = regexp.MustCompile(`^:[0-5]\d\.\d{3}`)
	webvttTimestampInHour = regexp.MustCompile(`^:[0-5]\d:[0-5]\d\.\d{3}`)
)

// Longer than what a pattern above can match. Each is matched against this
// much of the text and no more, so its cost does not grow with the cue.
const webvttTagWindow = 16

// The WebVTT encoder of an upstream FFmpeg writes cue text as it decoded it, so
// a "<" that was text in the source reaches the browser as the start of a tag,
// and the text up to the next ">" is not shown. Escapes every "<" in cue text
// that does not begin WebVTT markup. Igloo's FFmpeg writes "&lt;" itself, and
// its output is returned as it is. "&" is left alone: a source may carry
// character references, which the browser already reads as the source meant.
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
// with, or 0 when its "<" is text. A tag's classes and annotation, and whatever
// follows a timestamp, run to the next ">", over the ends of lines and any "<"
// on the way, as a browser reads them.
func webvttTagLen(text []byte) int {
	// What runs up to the ">" begins after a timestamp, and at the last
	// character of a tag's head, which may be the ">" itself.
	runsFrom := webvttTimestampLen(text)
	if runsFrom == 0 {
		headLen := len(webvttTagHead.Find(webvttTagWindowOf(text)))
		if headLen == 0 {
			return 0
		}
		runsFrom = headLen - 1
	}
	return runsFrom + bytes.IndexByte(text[runsFrom:], '>') + 1
}

// The length of "<" and the timestamp after it that text begins with, or 0:
// minutes and seconds under 60, after hours of any number of digits or none.
func webvttTimestampLen(text []byte) int {
	afterFirst := bytes.TrimLeft(text[1:], "0123456789")
	firstEnd := len(text) - len(afterFirst)
	tail := webvttTagWindowOf(afterFirst)
	inHourLen := len(webvttTimestampInHour.Find(tail))
	if inHourLen > 0 && firstEnd > 1 {
		return firstEnd + inHourLen
	}
	tailLen := len(webvttTimestampTail.Find(tail))
	isMinutes := firstEnd == 3 && text[1] <= '5'
	if tailLen == 0 || !isMinutes {
		return 0
	}
	return firstEnd + tailLen
}

func webvttTagWindowOf(text []byte) []byte {
	return text[:min(len(text), webvttTagWindow)]
}
