// Package aiff serves AIFF audio to browsers, which outside Safari play the
// same samples only as WAV.
package aiff

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"slices"
)

// ErrUnsupported means the file is not AIFF, or holds compressed audio.
var ErrUnsupported = errors.New("aiff: no uncompressed AIFF audio")

const (
	wavHeaderSize  = 44
	wavFormatPCM   = 1
	wavFormatFloat = 3
)

type format struct {
	channels     int
	sampleRate   uint32
	sampleBytes  int
	float        bool
	littleEndian bool
}

type wavReader struct {
	file        io.ReaderAt
	header      []byte
	dataOffset  int64
	dataSize    int64
	sampleBytes int
	convert     func(sample []byte)
}

// WAV presents an AIFF file of size bytes as a WAV file. Nothing is converted
// ahead of a read, so any part can be read at once.
func WAV(file io.ReaderAt, size int64) (*io.SectionReader, error) {
	audio, dataOffset, dataSize, err := parse(file, size)
	if err != nil {
		return nil, err
	}

	frameBytes := int64(audio.channels * audio.sampleBytes)
	dataSize -= dataSize % frameBytes
	if dataSize > math.MaxUint32-wavHeaderSize {
		return nil, ErrUnsupported
	}

	reader := &wavReader{
		file:        file,
		header:      wavHeader(audio, uint32(dataSize)),
		dataOffset:  dataOffset,
		dataSize:    dataSize,
		sampleBytes: audio.sampleBytes,
	}
	if audio.sampleBytes == 1 {
		// AIFF's 8-bit samples are signed, WAV's are not.
		reader.convert = func(sample []byte) { sample[0] ^= 0x80 }
	} else if !audio.littleEndian {
		reader.convert = slices.Reverse[[]byte]
	}
	return io.NewSectionReader(reader, 0, wavHeaderSize+dataSize), nil
}

func (r *wavReader) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	if off < wavHeaderSize {
		n = copy(p, r.header[off:])
		off += int64(n)
	}

	pos := off - wavHeaderSize
	wanted := min(int64(len(p)-n), r.dataSize-pos)
	if wanted <= 0 {
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}

	// Whole samples, however the range cuts them.
	width := int64(r.sampleBytes)
	skip := pos % width
	samples := make([]byte, (skip+wanted+width-1)/width*width)
	_, err := r.file.ReadAt(samples, r.dataOffset+pos-skip)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, err
	}
	if r.convert != nil {
		for sample := range slices.Chunk(samples, r.sampleBytes) {
			r.convert(sample)
		}
	}

	n += copy(p[n:], samples[skip:skip+wanted])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func parse(file io.ReaderAt, size int64) (format, int64, int64, error) {
	var audio format
	var dataOffset, dataSize int64

	form := make([]byte, 12)
	_, err := file.ReadAt(form, 0)
	if err != nil {
		return audio, 0, 0, unsupportedAtEOF(err)
	}
	formType := string(form[8:12])
	if string(form[:4]) != "FORM" || (formType != "AIFF" && formType != "AIFC") {
		return audio, 0, 0, ErrUnsupported
	}

	header := make([]byte, 8)
	for offset := int64(len(form)); audio.channels == 0 || dataOffset == 0; {
		_, err = file.ReadAt(header, offset)
		if err != nil {
			return audio, 0, 0, unsupportedAtEOF(err)
		}
		body := offset + int64(len(header))
		length := int64(binary.BigEndian.Uint32(header[4:]))

		switch string(header[:4]) {
		case "COMM":
			common := make([]byte, min(length, 22))
			_, err = file.ReadAt(common, body)
			if err != nil {
				return audio, 0, 0, unsupportedAtEOF(err)
			}
			audio, err = parseCommon(common, formType == "AIFC")
			if err != nil {
				return audio, 0, 0, err
			}
		case "SSND":
			sound := make([]byte, 8)
			_, err = file.ReadAt(sound, body)
			if err != nil {
				return audio, 0, 0, unsupportedAtEOF(err)
			}
			skipped := int64(len(sound)) + int64(binary.BigEndian.Uint32(sound))
			dataOffset = body + skipped
			// A copy cut short ends before its chunk does.
			dataSize = max(0, min(length-skipped, size-dataOffset))
		}
		// Chunks are padded to an even length.
		offset = body + length + length%2
	}
	return audio, dataOffset, dataSize, nil
}

func parseCommon(common []byte, compressible bool) (format, error) {
	if len(common) < 18 {
		return format{}, ErrUnsupported
	}

	audio := format{
		channels:    int(binary.BigEndian.Uint16(common)),
		sampleBytes: (int(binary.BigEndian.Uint16(common[6:])) + 7) / 8,
		sampleRate:  extendedToUint32(common[8:18]),
	}
	if compressible {
		if len(common) < 22 {
			return format{}, ErrUnsupported
		}
		switch string(common[18:22]) {
		case "NONE", "twos":
		case "sowt":
			audio.littleEndian = true
		case "fl32", "FL32":
			audio.float = true
		default:
			return format{}, ErrUnsupported
		}
	}

	playable := audio.channels > 0 && audio.sampleRate > 0 && audio.sampleBytes >= 1 && audio.sampleBytes <= 4 &&
		(!audio.float || audio.sampleBytes == 4)
	if !playable {
		return format{}, ErrUnsupported
	}
	return audio, nil
}

// extendedToUint32 reads the 80-bit float AIFF keeps a sample rate in.
func extendedToUint32(b []byte) uint32 {
	exponent := int(binary.BigEndian.Uint16(b)) - 16383
	if exponent < 0 || exponent > 31 {
		return 0
	}
	return uint32(binary.BigEndian.Uint64(b[2:]) >> (63 - exponent))
}

func wavHeader(audio format, dataSize uint32) []byte {
	formatTag := uint16(wavFormatPCM)
	if audio.float {
		formatTag = wavFormatFloat
	}
	frameBytes := audio.channels * audio.sampleBytes

	header := make([]byte, 0, wavHeaderSize)
	header = append(header, "RIFF"...)
	header = binary.LittleEndian.AppendUint32(header, wavHeaderSize-8+dataSize)
	header = append(header, "WAVEfmt "...)
	header = binary.LittleEndian.AppendUint32(header, 16)
	header = binary.LittleEndian.AppendUint16(header, formatTag)
	header = binary.LittleEndian.AppendUint16(header, uint16(audio.channels))
	header = binary.LittleEndian.AppendUint32(header, audio.sampleRate)
	header = binary.LittleEndian.AppendUint32(header, audio.sampleRate*uint32(frameBytes))
	header = binary.LittleEndian.AppendUint16(header, uint16(frameBytes))
	header = binary.LittleEndian.AppendUint16(header, uint16(audio.sampleBytes*8))
	header = append(header, "data"...)
	return binary.LittleEndian.AppendUint32(header, dataSize)
}

func unsupportedAtEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return ErrUnsupported
	}
	return err
}
