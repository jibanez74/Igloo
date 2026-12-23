package aiff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"

	"igloo/cmd/internal/must"
)

// 44100 as an 80-bit float.
var rate44100 = []byte{0x40, 0x0E, 0xAC, 0x44, 0, 0, 0, 0, 0, 0}

func chunk(id string, body ...[]byte) []byte {
	content := bytes.Join(body, nil)
	out := binary.BigEndian.AppendUint32([]byte(id), uint32(len(content)))
	out = append(out, content...)
	if len(content)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func wavChunk(id string, body []byte) []byte {
	out := binary.LittleEndian.AppendUint32([]byte(id), uint32(len(body)))
	out = append(out, body...)
	if len(body)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func common(channels, bits uint16, frames uint32, compression string) []byte {
	out := binary.BigEndian.AppendUint16(nil, channels)
	out = binary.BigEndian.AppendUint32(out, frames)
	out = binary.BigEndian.AppendUint16(out, bits)
	out = append(out, rate44100...)
	return append(out, compression...)
}

func form(formType string, chunks ...[]byte) []byte {
	return chunk("FORM", append([][]byte{[]byte(formType)}, chunks...)...)
}

func sound(samples ...byte) []byte {
	return chunk("SSND", make([]byte, 8), samples)
}

func TestWAV(t *testing.T) {
	tests := []struct {
		name      string
		file      []byte
		formatTag uint16
		channels  uint16
		bits      uint16
		samples   []byte
	}{
		{"8-bit samples lose their sign", form("AIFF", chunk("COMM", common(1, 8, 4, "")), sound(0x00, 0x7F, 0x80, 0xFF)), 1, 1, 8, []byte{0x80, 0xFF, 0x00, 0x7F}},
		{"16-bit samples are turned around", form("AIFF", chunk("COMM", common(2, 16, 1, "")), sound(1, 2, 3, 4)), 1, 2, 16, []byte{2, 1, 4, 3}},
		{"24-bit", form("AIFF", chunk("COMM", common(1, 24, 2, "")), sound(1, 2, 3, 4, 5, 6)), 1, 1, 24, []byte{3, 2, 1, 6, 5, 4}},
		{"32-bit", form("AIFF", chunk("COMM", common(1, 32, 1, "")), sound(1, 2, 3, 4)), 1, 1, 32, []byte{4, 3, 2, 1}},
		{"20-bit samples take three bytes", form("AIFF", chunk("COMM", common(1, 20, 1, "")), sound(1, 2, 0x30)), 1, 1, 24, []byte{0x30, 2, 1}},
		{"AIFF-C without compression", form("AIFC", chunk("COMM", common(1, 16, 1, "NONE")), sound(1, 2)), 1, 1, 16, []byte{2, 1}},
		{"AIFF-C in little-endian order", form("AIFC", chunk("COMM", common(1, 16, 1, "sowt")), sound(1, 2)), 1, 1, 16, []byte{1, 2}},
		{"AIFF-C with float samples", form("AIFC", chunk("COMM", common(1, 32, 1, "fl32")), sound(1, 2, 3, 4)), 3, 1, 32, []byte{4, 3, 2, 1}},
		{"float samples with another size in their description", form("AIFC", chunk("COMM", common(1, 16, 1, "fl32")), sound(1, 2, 3, 4)), 3, 1, 32, []byte{4, 3, 2, 1}},
		{"sound before its description, after an odd chunk", form("AIFF", chunk("NAME", []byte("odd")), sound(1, 2), chunk("COMM", common(1, 16, 1, ""))), 1, 1, 16, []byte{2, 1}},
		{"sound that starts after a gap", form("AIFF", chunk("COMM", common(1, 16, 1, "")), chunk("SSND", []byte{0, 0, 0, 2, 0, 0, 0, 0}, []byte{9, 9, 1, 2})), 1, 1, 16, []byte{2, 1}},
		{"a frame cut short is dropped", form("AIFF", chunk("COMM", common(2, 16, 2, "")), sound(1, 2, 3, 4, 5, 6)), 1, 2, 16, []byte{2, 1, 4, 3}},
		{"block padding after the last frame is left out", form("AIFF", chunk("COMM", common(1, 16, 2, "")), sound(1, 2, 3, 4, 0, 0, 0, 0)), 1, 1, 16, []byte{2, 1, 4, 3}},
		{"a recorder that never wrote its frame count", form("AIFF", chunk("COMM", common(1, 16, 0, "")), sound(1, 2, 3, 4)), 1, 1, 16, []byte{2, 1, 4, 3}},
		{"an odd number of bytes is padded", form("AIFF", chunk("COMM", common(1, 24, 1, "")), sound(1, 2, 3)), 1, 1, 24, []byte{3, 2, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wav, err := WAV(bytes.NewReader(tt.file), int64(len(tt.file)))
			must.NoErr(t, err, "WAV")
			got, err := io.ReadAll(wav)
			must.NoErr(t, err, "read")

			frame := tt.channels * tt.bits / 8
			description := binary.LittleEndian.AppendUint16(nil, tt.formatTag)
			description = binary.LittleEndian.AppendUint16(description, tt.channels)
			description = binary.LittleEndian.AppendUint32(description, 44100)
			description = binary.LittleEndian.AppendUint32(description, 44100*uint32(frame))
			description = binary.LittleEndian.AppendUint16(description, frame)
			description = binary.LittleEndian.AppendUint16(description, tt.bits)
			chunks := wavChunk("fmt ", description)
			if tt.formatTag == wavFormatFloat {
				frames := binary.LittleEndian.AppendUint32(nil, uint32(len(tt.samples))/uint32(frame))
				chunks = append(wavChunk("fmt ", append(description, 0, 0)), wavChunk("fact", frames)...)
			}
			chunks = append(chunks, wavChunk("data", tt.samples)...)
			want := wavChunk("RIFF", append([]byte("WAVE"), chunks...))
			if !bytes.Equal(got, want) {
				t.Fatalf("wav =\n% x\nwant\n% x", got, want)
			}

			// Ranges that cut the header and the samples anywhere.
			for from := range want {
				for to := from + 1; to <= len(want); to++ {
					part := make([]byte, to-from)
					_, err = wav.ReadAt(part, int64(from))
					must.NoErr(t, err, "read a part")
					if !bytes.Equal(part, want[from:to]) {
						t.Fatalf("bytes %d to %d = % x, want % x", from, to, part, want[from:to])
					}
				}
			}
		})
	}
}

func TestWAV_CopyCutShort(t *testing.T) {
	file := form("AIFF", chunk("COMM", common(1, 16, 3, "")), sound(1, 2, 3, 4, 5, 6))
	file = file[:len(file)-2]

	wav, err := WAV(bytes.NewReader(file), int64(len(file)))
	must.NoErr(t, err, "WAV")
	got, err := io.ReadAll(wav)
	must.NoErr(t, err, "read")
	if !bytes.HasSuffix(got, []byte("data\x04\x00\x00\x00\x02\x01\x04\x03")) {
		t.Fatalf("wav = % x", got)
	}
}

// Silence in place of what is missing would play as if it were there.
func TestWAV_FileShrinksWhileItIsServed(t *testing.T) {
	file := form("AIFF", chunk("COMM", common(1, 16, 3, "")), sound(1, 2, 3, 4, 5, 6))
	shrinking := &shrinkingReaderAt{content: file}
	wav, err := WAV(shrinking, int64(len(file)))
	must.NoErr(t, err, "WAV")

	shrinking.content = file[:len(file)-3]
	_, err = io.ReadAll(wav)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestWAV_Unsupported(t *testing.T) {
	tests := []struct {
		name string
		file []byte
	}{
		{"an empty file", nil},
		{"another format", []byte("RIFF\x00\x00\x00\x00WAVEfmt ")},
		{"compressed audio", form("AIFC", chunk("COMM", common(2, 16, 1, "ima4")), sound(1, 2))},
		{"no sound", form("AIFF", chunk("COMM", common(2, 16, 1, "")))},
		{"no description", form("AIFF", sound(1, 2))},
		{"a description cut short", form("AIFF", chunk("COMM", []byte{0, 1}), sound(1, 2))},
		{"no channels", form("AIFF", chunk("COMM", common(0, 16, 1, "")), sound(1, 2))},
		{"more than two channels", form("AIFF", chunk("COMM", common(4, 16, 1, "")), sound(1, 2, 3, 4, 5, 6, 7, 8))},
		{"a sample rate no player has", form("AIFF", chunk("COMM", append([]byte{0, 1, 0, 0, 0, 1, 0, 16}, 0x40, 0x1E, 0xFF, 0xFF, 0, 0, 0, 0, 0, 0)), sound(1, 2))},
		{"sound that starts past its end", form("AIFF", chunk("COMM", common(1, 16, 1, "")), chunk("SSND", []byte{0, 0, 0, 9, 0, 0, 0, 0}, []byte{1, 2}))},
		{"64-bit samples", form("AIFF", chunk("COMM", common(1, 64, 1, "")), sound(1, 2, 3, 4, 5, 6, 7, 8))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := WAV(bytes.NewReader(tt.file), int64(len(tt.file)))
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
		})
	}
}

// An io.ReaderAt may return the end of the file together with its last bytes.
func TestWAV_EndOfFileWithTheLastRead(t *testing.T) {
	file := form("AIFF", sound(1, 2), chunk("COMM", common(1, 16, 1, "")))
	_, err := WAV(eagerEOF{file}, int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
}

type eagerEOF struct{ file []byte }

func (r eagerEOF) ReadAt(p []byte, off int64) (int, error) {
	n := copy(p, r.file[off:])
	if off+int64(n) == int64(len(r.file)) {
		return n, io.EOF
	}
	return n, nil
}

// Past the limit an AIFF file's sizes wrap around, and cannot be trusted.
func TestWAV_LargestFile(t *testing.T) {
	const largest = 1<<32 + 7
	for _, tt := range []struct {
		formType    string
		bits        uint16
		compression string
	}{{"AIFF", 8, ""}, {"AIFC", 32, "fl32"}} {
		t.Run(tt.formType, func(t *testing.T) {
			start := form(tt.formType, chunk("COMM", common(1, tt.bits, 0, tt.compression)), sound())
			binary.BigEndian.PutUint32(start[len(start)-12:], uint32(largest-len(start)+8))
			wav, err := WAV(&countingZeros{start: start}, largest)
			must.NoErr(t, err, "WAV")
			samples := int64(largest-len(start)) / int64(tt.bits/8) * int64(tt.bits/8)
			if wav.Size() < samples || wav.Size() > samples+64 {
				t.Fatalf("size = %d, want a header and %d bytes of samples", wav.Size(), samples)
			}

			header := make([]byte, 8)
			_, err = wav.ReadAt(header, 0)
			must.NoErr(t, err, "read")
			must.Eq(t, "RIFF size", int64(binary.LittleEndian.Uint32(header[4:])), wav.Size()-8)

			_, err = WAV(&countingZeros{start: start}, largest+1)
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
		})
	}
}

func TestExtendedToUint32(t *testing.T) {
	for want, extended := range map[uint32][]byte{
		44100: rate44100,
		// 22254.545, the first Macintosh's
		22255:          {0x40, 0x0D, 0xAD, 0xDD, 0x17, 0x45, 0xD1, 0x74, 0x5D, 0x17},
		1:              {0x3F, 0xFF, 0x80, 0, 0, 0, 0, 0, 0, 0},
		math.MaxUint32: {0x40, 0x1E, 0xFF, 0xFF, 0xFF, 0xFF, 0, 0, 0, 0},
		0:              {0x40, 0x1F, 0x80, 0, 0, 0, 0, 0, 0, 0},
	} {
		must.Eq(t, "rate", extendedToUint32(extended), want)
	}
}

func TestWAV_DamagedFileIsNotReadThrough(t *testing.T) {
	zeros := &countingZeros{start: form("AIFF", chunk("COMM", common(1, 16, 1, "")))}
	_, err := WAV(zeros, 1<<30)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
	if zeros.reads > 2*maxChunks {
		t.Fatalf("read the file %d times", zeros.reads)
	}
}

func TestWAV_ReadFailure(t *testing.T) {
	failure := errors.New("disk gone")
	_, err := WAV(failingReaderAt{failure}, 100)
	if !errors.Is(err, failure) || errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want the read failure", err)
	}
}

type failingReaderAt struct{ err error }

func (r failingReaderAt) ReadAt([]byte, int64) (int, error) { return 0, r.err }

type shrinkingReaderAt struct{ content []byte }

func (r *shrinkingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	return bytes.NewReader(r.content).ReadAt(p, off)
}

// countingZeros is start and then nothing but zeros.
type countingZeros struct {
	start []byte
	reads int
}

func (r *countingZeros) ReadAt(p []byte, off int64) (int, error) {
	r.reads++
	clear(p)
	if off < int64(len(r.start)) {
		copy(p, r.start[off:])
	}
	return len(p), nil
}
