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

// ErrUnsupported means the file is not AIFF, or its audio cannot be a WAV
// file's: it is compressed, or has more than two channels, whose order the two
// formats do not share.
var ErrUnsupported = errors.New("aiff: no uncompressed mono or stereo AIFF audio")

const (
	wavFormatPCM   = 1
	wavFormatFloat = 3
	// FORM counts what follows its first eight bytes in 32 bits. Its headers are
	// never shorter than the WAV ones, so RIFF can count the rest too.
	maxFileSize   = math.MaxUint32 + 8
	maxSampleRate = 768_000
	// A damaged file can read as an endless row of empty chunks.
	maxChunks = 1000
)

type format struct {
	channels     int
	frames       int64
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
	if size > maxFileSize {
		return nil, ErrUnsupported
	}
	audio, dataOffset, dataSize, err := parse(file, size)
	if err != nil {
		return nil, err
	}

	frameBytes := int64(audio.channels * audio.sampleBytes)
	dataSize -= dataSize % frameBytes
	// Block padding can follow the last frame. A recorder that was cut off left
	// the count at 0.
	if audio.frames > 0 {
		dataSize = min(dataSize, audio.frames*frameBytes)
	}
	if dataSize <= 0 {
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
	return io.NewSectionReader(reader, 0, reader.size()), nil
}

// A chunk with an odd number of bytes is followed by a pad byte.
func (r *wavReader) size() int64 {
	return int64(len(r.header)) + r.dataSize + r.dataSize%2
}

func (r *wavReader) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	headerSize := int64(len(r.header))
	if off < headerSize {
		n = copy(p, r.header[off:])
	}

	pos := off + int64(n) - headerSize
	wanted := min(int64(len(p)-n), r.dataSize-pos)
	if wanted > 0 {
		err := r.readSamples(p[n:n+int(wanted)], pos)
		if err != nil {
			return n, err
		}
		n += int(wanted)
	}

	if n < len(p) && off+int64(n) < r.size() {
		p[n] = 0
		n++
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Reads whole samples, however p cuts them.
func (r *wavReader) readSamples(p []byte, pos int64) error {
	width := int64(r.sampleBytes)
	skip := pos % width
	samples := p
	cut := skip > 0 || int64(len(p))%width > 0
	if cut {
		samples = make([]byte, (skip+int64(len(p))+width-1)/width*width)
	}
	read, err := r.file.ReadAt(samples, r.dataOffset+pos-skip)
	if read < len(samples) {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	if r.convert != nil {
		for sample := range slices.Chunk(samples, r.sampleBytes) {
			r.convert(sample)
		}
	}
	if cut {
		copy(p, samples[skip:])
	}
	return nil
}

func parse(file io.ReaderAt, size int64) (format, int64, int64, error) {
	var audio format
	var dataOffset, dataSize int64

	form := make([]byte, 12)
	err := readFull(file, form, 0)
	if err != nil {
		return audio, 0, 0, err
	}
	formType := string(form[8:12])
	if string(form[:4]) != "FORM" || (formType != "AIFF" && formType != "AIFC") {
		return audio, 0, 0, ErrUnsupported
	}

	header := make([]byte, 8)
	offset := int64(len(form))
	for range maxChunks {
		err = readFull(file, header, offset)
		if err != nil {
			return audio, 0, 0, err
		}
		body := offset + int64(len(header))
		length := int64(binary.BigEndian.Uint32(header[4:]))

		switch string(header[:4]) {
		case "COMM":
			common := make([]byte, min(length, 22))
			err = readFull(file, common, body)
			if err != nil {
				return audio, 0, 0, err
			}
			audio, err = parseCommon(common, formType == "AIFC")
			if err != nil {
				return audio, 0, 0, err
			}
		case "SSND":
			sound := make([]byte, 8)
			err = readFull(file, sound, body)
			if err != nil {
				return audio, 0, 0, err
			}
			skipped := int64(len(sound)) + int64(binary.BigEndian.Uint32(sound))
			dataOffset = body + skipped
			// A copy cut short ends before its chunk does.
			dataSize = max(0, min(length-skipped, size-dataOffset))
		}
		if audio.channels > 0 && dataOffset > 0 {
			return audio, dataOffset, dataSize, nil
		}
		// Chunks are padded to an even length.
		offset = body + length + length%2
	}
	return audio, 0, 0, ErrUnsupported
}

func parseCommon(common []byte, compressible bool) (format, error) {
	if len(common) < 18 {
		return format{}, ErrUnsupported
	}

	audio := format{
		channels:    int(binary.BigEndian.Uint16(common)),
		frames:      int64(binary.BigEndian.Uint32(common[2:])),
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
			// Some writers give another sample size here.
			audio.float, audio.sampleBytes = true, 4
		default:
			return format{}, ErrUnsupported
		}
	}

	playable := (audio.channels == 1 || audio.channels == 2) &&
		audio.sampleRate > 0 && audio.sampleRate <= maxSampleRate &&
		audio.sampleBytes >= 1 && audio.sampleBytes <= 4
	if !playable {
		return format{}, ErrUnsupported
	}
	return audio, nil
}

// extendedToUint32 rounds the 80-bit float AIFF keeps a sample rate in.
func extendedToUint32(b []byte) uint32 {
	exponent := int(binary.BigEndian.Uint16(b)) - 16383
	if exponent < 0 || exponent > 31 {
		return 0
	}
	doubled := binary.BigEndian.Uint64(b[2:]) >> (62 - exponent)
	return uint32((doubled + 1) / 2)
}

func wavHeader(audio format, dataSize uint32) []byte {
	formatTag := uint16(wavFormatPCM)
	if audio.float {
		formatTag = wavFormatFloat
	}
	frameBytes := uint32(audio.channels * audio.sampleBytes)

	description := binary.LittleEndian.AppendUint16(nil, formatTag)
	description = binary.LittleEndian.AppendUint16(description, uint16(audio.channels))
	description = binary.LittleEndian.AppendUint32(description, audio.sampleRate)
	description = binary.LittleEndian.AppendUint32(description, audio.sampleRate*frameBytes)
	description = binary.LittleEndian.AppendUint16(description, uint16(frameBytes))
	description = binary.LittleEndian.AppendUint16(description, uint16(audio.sampleBytes*8))
	var frameCount []byte
	if audio.float {
		// Anything but PCM has an extension, empty here, and a frame count.
		description = append(description, 0, 0)
		frameCount = binary.LittleEndian.AppendUint32([]byte("fact\x04\x00\x00\x00"), dataSize/frameBytes)
	}

	chunks := binary.LittleEndian.AppendUint32([]byte("WAVEfmt "), uint32(len(description)))
	chunks = slices.Concat(chunks, description, frameCount, []byte("data"))
	chunks = binary.LittleEndian.AppendUint32(chunks, dataSize)
	header := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(chunks))+dataSize+dataSize%2)
	return append(header, chunks...)
}

// A file that ends too early is damaged.
func readFull(file io.ReaderAt, p []byte, off int64) error {
	n, err := file.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if errors.Is(err, io.EOF) {
		return ErrUnsupported
	}
	return err
}
