package aiff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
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

func common(channels, bits uint16, compression string) []byte {
	out := binary.BigEndian.AppendUint16(nil, channels)
	out = binary.BigEndian.AppendUint32(out, 0)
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
		{"8-bit samples lose their sign", form("AIFF", chunk("COMM", common(1, 8, "")), sound(0x00, 0x7F, 0x80, 0xFF)), 1, 1, 8, []byte{0x80, 0xFF, 0x00, 0x7F}},
		{"16-bit samples are turned around", form("AIFF", chunk("COMM", common(2, 16, "")), sound(1, 2, 3, 4)), 1, 2, 16, []byte{2, 1, 4, 3}},
		{"24-bit", form("AIFF", chunk("COMM", common(1, 24, "")), sound(1, 2, 3, 4, 5, 6)), 1, 1, 24, []byte{3, 2, 1, 6, 5, 4}},
		{"32-bit", form("AIFF", chunk("COMM", common(1, 32, "")), sound(1, 2, 3, 4)), 1, 1, 32, []byte{4, 3, 2, 1}},
		{"20-bit samples take three bytes", form("AIFF", chunk("COMM", common(1, 20, "")), sound(1, 2, 0x30)), 1, 1, 24, []byte{0x30, 2, 1}},
		{"AIFF-C without compression", form("AIFC", chunk("COMM", common(1, 16, "NONE")), sound(1, 2)), 1, 1, 16, []byte{2, 1}},
		{"AIFF-C in little-endian order", form("AIFC", chunk("COMM", common(1, 16, "sowt")), sound(1, 2)), 1, 1, 16, []byte{1, 2}},
		{"AIFF-C with float samples", form("AIFC", chunk("COMM", common(1, 32, "fl32")), sound(1, 2, 3, 4)), 3, 1, 32, []byte{4, 3, 2, 1}},
		{"sound before its description, after an odd chunk", form("AIFF", chunk("NAME", []byte("odd")), sound(1, 2), chunk("COMM", common(1, 16, ""))), 1, 1, 16, []byte{2, 1}},
		{"sound that starts after a gap", form("AIFF", chunk("COMM", common(1, 16, "")), chunk("SSND", []byte{0, 0, 0, 2, 0, 0, 0, 0}, []byte{9, 9, 1, 2})), 1, 1, 16, []byte{2, 1}},
		{"a frame cut short is dropped", form("AIFF", chunk("COMM", common(2, 16, "")), sound(1, 2, 3, 4, 5, 6)), 1, 2, 16, []byte{2, 1, 4, 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wav, err := WAV(bytes.NewReader(tt.file), int64(len(tt.file)))
			must.NoErr(t, err, "WAV")
			got, err := io.ReadAll(wav)
			must.NoErr(t, err, "read")

			frame := tt.channels * tt.bits / 8
			var want []byte
			want = append(want, "RIFF"...)
			want = binary.LittleEndian.AppendUint32(want, uint32(36+len(tt.samples)))
			want = append(want, "WAVEfmt \x10\x00\x00\x00"...)
			want = binary.LittleEndian.AppendUint16(want, tt.formatTag)
			want = binary.LittleEndian.AppendUint16(want, tt.channels)
			want = binary.LittleEndian.AppendUint32(want, 44100)
			want = binary.LittleEndian.AppendUint32(want, 44100*uint32(frame))
			want = binary.LittleEndian.AppendUint16(want, frame)
			want = binary.LittleEndian.AppendUint16(want, tt.bits)
			want = append(want, "data"...)
			want = binary.LittleEndian.AppendUint32(want, uint32(len(tt.samples)))
			want = append(want, tt.samples...)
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
	file := form("AIFF", chunk("COMM", common(1, 16, "")), sound(1, 2, 3, 4, 5, 6))
	file = file[:len(file)-2]

	wav, err := WAV(bytes.NewReader(file), int64(len(file)))
	must.NoErr(t, err, "WAV")
	got, err := io.ReadAll(wav)
	must.NoErr(t, err, "read")
	if !bytes.Equal(got[wavHeaderSize:], []byte{2, 1, 4, 3}) {
		t.Fatalf("samples = % x", got[wavHeaderSize:])
	}
}

func TestWAV_Unsupported(t *testing.T) {
	tests := []struct {
		name string
		file []byte
	}{
		{"an empty file", nil},
		{"another format", []byte("RIFF\x00\x00\x00\x00WAVEfmt ")},
		{"compressed audio", form("AIFC", chunk("COMM", common(2, 16, "ima4")), sound(1, 2))},
		{"no sound", form("AIFF", chunk("COMM", common(2, 16, "")))},
		{"no description", form("AIFF", sound(1, 2))},
		{"a description cut short", form("AIFF", chunk("COMM", []byte{0, 1}), sound(1, 2))},
		{"no channels", form("AIFF", chunk("COMM", common(0, 16, "")), sound(1, 2))},
		{"64-bit samples", form("AIFF", chunk("COMM", common(1, 64, "")), sound(1, 2, 3, 4, 5, 6, 7, 8))},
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

func TestWAV_ReadFailure(t *testing.T) {
	failure := errors.New("disk gone")
	_, err := WAV(failingReaderAt{failure}, 100)
	if !errors.Is(err, failure) || errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want the read failure", err)
	}
}

type failingReaderAt struct{ err error }

func (r failingReaderAt) ReadAt([]byte, int64) (int, error) { return 0, r.err }
