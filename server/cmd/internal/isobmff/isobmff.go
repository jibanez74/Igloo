// Package isobmff walks the box structure of ISO base media files (mp4, m4a,
// m4v, mov). It reads the moov box wherever the muxer put it and lists boxes
// inside an in-memory payload; callers interpret the boxes they need.
package isobmff

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// MaxMoovPayloadBytes caps the moov read. A corrupt or hostile file must cost
// a bounded read and a clean fallback, never an OOM.
const MaxMoovPayloadBytes = 32 << 20

// ErrMoovTooLarge means the file's moov box exceeds MaxMoovPayloadBytes.
var ErrMoovTooLarge = errors.New("isobmff: moov box too large")

// ReadMoov walks top-level boxes to find moov wherever the muxer put it and
// reads its payload with a single sequential read.
func ReadMoov(ctx context.Context, r io.ReaderAt, size int64) ([]byte, error) {
	offset := int64(0)
	for offset < size {
		err := ctx.Err()
		if err != nil {
			return nil, err
		}

		header := make([]byte, 16)
		n, err := r.ReadAt(header, offset)
		if err != nil && err != io.EOF {
			return nil, fmt.Errorf("read box header at %d: %w", offset, err)
		}
		if n < 8 {
			return nil, fmt.Errorf("truncated box header at %d", offset)
		}

		boxSize := int64(binary.BigEndian.Uint32(header[0:4]))
		boxType := string(header[4:8])
		payloadStart := offset + 8
		switch boxSize {
		case 0:
			// Box extends to end of file.
			boxSize = size - offset
		case 1:
			if n < 16 {
				return nil, fmt.Errorf("truncated largesize header at %d", offset)
			}
			largeSize := binary.BigEndian.Uint64(header[8:16])
			if largeSize > uint64(size) {
				return nil, fmt.Errorf("box %q largesize overruns file", boxType)
			}
			boxSize = int64(largeSize)
			payloadStart = offset + 16
		}
		if boxSize < payloadStart-offset || offset+boxSize > size {
			return nil, fmt.Errorf("box %q overruns file", boxType)
		}

		if boxType == "moov" {
			payloadSize := offset + boxSize - payloadStart
			if payloadSize > MaxMoovPayloadBytes {
				return nil, ErrMoovTooLarge
			}
			payload := make([]byte, payloadSize)
			_, err = io.ReadFull(io.NewSectionReader(r, payloadStart, payloadSize), payload)
			if err != nil {
				return nil, fmt.Errorf("read moov payload: %w", err)
			}
			return payload, nil
		}

		offset += boxSize
	}

	return nil, fmt.Errorf("missing moov box")
}

// Box delimits one box inside an in-memory payload.
type Box struct {
	Type         string
	Start        int
	PayloadStart int
	End          int
}

// Reader reads the boxes inside an in-memory payload.
type Reader struct {
	// ZeroLargeSizeToEnd reads an extended box whose largesize is 0 as running
	// to its parent's end, as the iTunes catalog reader always has. Without it
	// such a box is invalid, as the remux validator has always held.
	ZeroLargeSizeToEnd bool
}

// ReadBox reads the box at start, which must end by end.
func (r Reader) ReadBox(data []byte, start, end int) (Box, error) {
	if start < 0 || end < start || end > len(data) || end-start < 8 {
		return Box{}, fmt.Errorf("invalid MP4 box bounds")
	}

	size32 := binary.BigEndian.Uint32(data[start : start+4])
	headerSize := 8
	boxSize := uint64(size32)
	switch size32 {
	case 0:
		boxSize = uint64(end - start)
	case 1:
		if end-start < 16 {
			return Box{}, fmt.Errorf("invalid extended MP4 box")
		}
		boxSize = binary.BigEndian.Uint64(data[start+8 : start+16])
		headerSize = 16
		if boxSize == 0 && r.ZeroLargeSizeToEnd {
			boxSize = uint64(end - start)
		}
	}

	if boxSize < uint64(headerSize) {
		return Box{}, fmt.Errorf("invalid MP4 box size")
	}
	if boxSize > uint64(end-start) {
		return Box{}, fmt.Errorf("MP4 box exceeds parent bounds")
	}

	return Box{
		Type:         string(data[start+4 : start+8]),
		Start:        start,
		PayloadStart: start + headerSize,
		End:          start + int(boxSize),
	}, nil
}

// ChildBoxes lists the boxes between start and end of data.
func (r Reader) ChildBoxes(data []byte, start, end int) ([]Box, error) {
	boxes := make([]Box, 0, 8)
	for offset := start; offset < end; {
		box, err := r.ReadBox(data, offset, end)
		if err != nil {
			return nil, err
		}
		boxes = append(boxes, box)
		offset = box.End
	}
	return boxes, nil
}

// FindChild returns the first box of boxType between start and end of data,
// once every sibling there has been read without error.
func (r Reader) FindChild(data []byte, start, end int, boxType string) (Box, bool, error) {
	var found Box
	ok := false
	for offset := start; offset < end; {
		box, err := r.ReadBox(data, offset, end)
		if err != nil {
			return Box{}, false, err
		}
		if !ok && box.Type == boxType {
			found, ok = box, true
		}
		offset = box.End
	}
	return found, ok, nil
}
