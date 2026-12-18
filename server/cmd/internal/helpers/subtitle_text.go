package helpers

import "bytes"

// The only tags FFmpeg's WebVTT encoder writes itself.
var webvttEncoderTags = [][]byte{
	[]byte("<i>"), []byte("</i>"),
	[]byte("<b>"), []byte("</b>"),
	[]byte("<u>"), []byte("</u>"),
}

// FFmpeg's WebVTT encoder writes cue text as it decoded it, so a "<" that was
// text in the source reaches the browser as the start of a tag, and the text up
// to the next ">" is not shown. Escapes every "<" in cue text that does not
// begin one of the encoder's own tags. "&" is left alone: a source may carry
// character references, which the browser already reads as the source meant.
func EscapeWebVTTText(raw []byte) []byte {
	if !hasWebVTTTextToEscape(raw) {
		return raw
	}

	lines := bytes.Split(raw, []byte("\n"))
	inCue := false
	for i, line := range lines {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			inCue = false
			continue
		}
		if !inCue {
			inCue = webvttCueTiming.Match(trimmed)
			continue
		}
		lines[i] = escapeWebVTTLine(line)
	}
	return bytes.Join(lines, []byte("\n"))
}

// Nearly every track has none, and is then served without a copy being made.
func hasWebVTTTextToEscape(raw []byte) bool {
	for {
		at := bytes.IndexByte(raw, '<')
		if at < 0 {
			return false
		}
		raw = raw[at:]
		tag := webvttEncoderTagAt(raw)
		if tag == nil {
			return true
		}
		raw = raw[len(tag):]
	}
}

func escapeWebVTTLine(line []byte) []byte {
	if !hasWebVTTTextToEscape(line) {
		return line
	}

	escaped := make([]byte, 0, len(line)+len("&lt;"))
	for len(line) > 0 {
		if line[0] != '<' {
			escaped = append(escaped, line[0])
			line = line[1:]
			continue
		}
		tag := webvttEncoderTagAt(line)
		if tag == nil {
			escaped = append(escaped, "&lt;"...)
			line = line[1:]
			continue
		}
		escaped = append(escaped, tag...)
		line = line[len(tag):]
	}
	return escaped
}

func webvttEncoderTagAt(text []byte) []byte {
	for _, tag := range webvttEncoderTags {
		if bytes.HasPrefix(text, tag) {
			return tag
		}
	}
	return nil
}
