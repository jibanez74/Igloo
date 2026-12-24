package helpers

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"time"
)

const (
	matroskaEBMLID    = 0x1A45DFA3
	matroskaSegmentID = 0x18538067
	matroskaTracksID  = 0x1654AE6B
	matroskaClusterID = 0x1F43B675

	matroskaSimpleBlockID = 0xA3
	matroskaBlockGroupID  = 0xA0
	matroskaBlockID       = 0xA1
	matroskaCRC32ID       = 0xBF
)

const maxMatroskaHeaderBytes = 1 << 20

const matroskaRelayChunkBytes = 64 << 10

// Far above what FFmpeg puts in one Cluster of text; a larger one is relayed
// unchanged.
const maxMatroskaEditedClusterBytes = 1 << 20

// The track number, timestamp and flags before a block's text. FFmpeg numbers
// its one track 1, which takes a single byte.
const matroskaBlockHeaderBytes = 4

// A player's demuxer counts a non-seekable Matroska stream as ready only once it
// reaches a Cluster, and FFmpeg writes its first only at the track's first
// packet, which can be minutes in.
var MatroskaPrimerCluster = []byte{0x1F, 0x43, 0xB6, 0x75, 0x83, 0xE7, 0x81, 0x00}

var matroskaVoid = []byte{0xEC, 0x81, 0x00}

var ErrMatroskaHeader = errors.New("unexpected matroska header")

var ErrMatroskaRelayWrite = errors.New("write matroska stream")

// Anything FFmpeg writes after Tracks (such as Tags) follows the primer, which
// Matroska allows.
func ReadMatroskaHeader(r *bufio.Reader) ([]byte, error) {
	header := make([]byte, 0, 1024)

	id, size, unknownSize, raw, err := readMatroskaElementHeader(r)
	if err != nil {
		return nil, err
	}
	isEBMLHeader := id == matroskaEBMLID && !unknownSize
	if !isEBMLHeader {
		return nil, fmt.Errorf("%w: stream does not start with an EBML header", ErrMatroskaHeader)
	}
	header, err = appendMatroskaElement(header, r, raw, size)
	if err != nil {
		return nil, err
	}

	id, _, _, raw, err = readMatroskaElementHeader(r)
	if err != nil {
		return nil, err
	}
	if id != matroskaSegmentID {
		return nil, fmt.Errorf("%w: no Segment after the EBML header", ErrMatroskaHeader)
	}
	header = append(header, raw...)

	for {
		id, size, unknownSize, raw, err = readMatroskaElementHeader(r)
		if err != nil {
			return nil, err
		}
		if id == matroskaClusterID {
			return nil, fmt.Errorf("%w: Cluster before Tracks", ErrMatroskaHeader)
		}
		if unknownSize {
			return nil, fmt.Errorf("%w: element %#x of unknown size before Tracks", ErrMatroskaHeader, id)
		}
		header, err = appendMatroskaElement(header, r, raw, size)
		if err != nil {
			return nil, err
		}
		if id == matroskaTracksID {
			return append(header, MatroskaPrimerCluster...), nil
		}
	}
}

// An element of unknown size ends the keepalives; the rest is copied as it
// comes. editCluster, when not nil, may change a Cluster's payload in place. The
// caller must end src once it returns, since a read may still be pending on it.
func RelayMatroskaElements(src *bufio.Reader, dst io.Writer, flush func() error, keepalive time.Duration, editCluster func([]byte)) error {
	pieces := make(chan matroskaPiece)
	done := make(chan struct{})
	defer close(done)
	go readMatroskaPieces(src, pieces, done, editCluster)

	timer := time.NewTimer(keepalive)
	defer timer.Stop()
	atBoundary := true

	for {
		select {
		case piece := <-pieces:
			if piece.err != nil {
				srcEnded := errors.Is(piece.err, io.EOF)
				if srcEnded && atBoundary {
					return nil
				}
				if srcEnded {
					return io.ErrUnexpectedEOF
				}
				return piece.err
			}
			err := writeAndFlush(dst, flush, piece.data)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrMatroskaRelayWrite, err)
			}
			atBoundary = piece.boundary
			timer.Reset(keepalive)
		case <-timer.C:
			if atBoundary {
				err := writeAndFlush(dst, flush, matroskaVoid)
				if err != nil {
					return fmt.Errorf("%w: %w", ErrMatroskaRelayWrite, err)
				}
			}
			timer.Reset(keepalive)
		}
	}
}

type matroskaPiece struct {
	data     []byte
	boundary bool
	err      error
}

func readMatroskaPieces(src *bufio.Reader, pieces chan<- matroskaPiece, done <-chan struct{}, editCluster func([]byte)) {
	send := func(piece matroskaPiece) bool {
		select {
		case pieces <- piece:
			return true
		case <-done:
			return false
		}
	}

	for {
		id, size, unknownSize, raw, err := readMatroskaElementHeader(src)
		if err != nil {
			send(matroskaPiece{err: err})
			return
		}
		if unknownSize {
			sent := send(matroskaPiece{data: raw})
			if sent {
				relayRawPieces(src, send)
			}
			return
		}
		sent := send(matroskaPiece{data: raw, boundary: size == 0})
		if !sent {
			return
		}

		edited := editCluster != nil && id == matroskaClusterID && size <= maxMatroskaEditedClusterBytes
		maxChunkSize := uint64(matroskaRelayChunkBytes)
		if edited {
			maxChunkSize = maxMatroskaEditedClusterBytes
		}
		remaining := size
		for remaining > 0 {
			chunkSize := min(remaining, maxChunkSize)
			chunk := make([]byte, chunkSize)
			_, err = io.ReadFull(src, chunk)
			if err != nil {
				send(matroskaPiece{err: unexpectedEOF(err)})
				return
			}
			if edited {
				editCluster(chunk)
			}
			remaining -= chunkSize
			sent = send(matroskaPiece{data: chunk, boundary: remaining == 0})
			if !sent {
				return
			}
		}
	}
}

// Whether a stream's header, as ReadMatroskaHeader returns it, declares a SubRip
// track. The stored codec may be that of a file replaced since its scan, and the
// blocks of a bitmap track are no text. The bytes are a CodecID element.
func IsSubRipMatroskaHeader(header []byte) bool {
	return bytes.Contains(header, []byte("\x86\x8BS_TEXT/UTF8"))
}

// Some SubRip files spell a hard space as ASS does, "\h", which a player shows
// as those two characters. U+00A0 takes two bytes as well, so no element's size
// changes. FFmpeg opens each Cluster with a CRC-32 of the rest, which is made
// again: a player may skip a Cluster that does not match its own.
func ReplaceSubRipHardSpaces(cluster []byte) {
	replaced := replaceBlockHardSpaces(cluster)
	if !replaced {
		return
	}
	src := bufio.NewReader(bytes.NewReader(cluster))
	id, size, _, raw, err := readMatroskaElementHeader(src)
	hasChecksum := err == nil && id == matroskaCRC32ID && size == crc32.Size
	if hasChecksum {
		rest := len(raw) + crc32.Size
		binary.LittleEndian.PutUint32(cluster[len(raw):rest], crc32.ChecksumIEEE(cluster[rest:]))
	}
}

func replaceBlockHardSpaces(cluster []byte) (replaced bool) {
	src := bufio.NewReader(bytes.NewReader(cluster))
	offset := uint64(0)
	for {
		id, size, unknownSize, raw, err := readMatroskaElementHeader(src)
		if err != nil || unknownSize {
			return replaced
		}
		offset += uint64(len(raw))
		// Its Block is read as the next element.
		if id == matroskaBlockGroupID {
			continue
		}
		end := offset + size
		if end > uint64(len(cluster)) {
			return replaced
		}
		isBlock := id == matroskaSimpleBlockID || id == matroskaBlockID
		if isBlock && size > matroskaBlockHeaderBytes {
			text := cluster[offset+matroskaBlockHeaderBytes : end]
			replaced = replaceHardSpaces(text) || replaced
		}
		_, err = src.Discard(int(size))
		if err != nil {
			return replaced
		}
		offset = end
	}
}

func replaceHardSpaces(text []byte) (replaced bool) {
	for {
		at := bytes.Index(text, []byte(`\h`))
		if at < 0 {
			return replaced
		}
		copy(text[at:], "\u00a0")
		text = text[at+2:]
		replaced = true
	}
}

func relayRawPieces(src *bufio.Reader, send func(matroskaPiece) bool) {
	for {
		chunk := make([]byte, matroskaRelayChunkBytes)
		n, err := src.Read(chunk)
		if n > 0 {
			sent := send(matroskaPiece{data: chunk[:n]})
			if !sent {
				return
			}
		}
		if err != nil {
			send(matroskaPiece{err: unexpectedEOF(err)})
			return
		}
	}
}

func writeAndFlush(dst io.Writer, flush func() error, data []byte) error {
	_, err := dst.Write(data)
	if err != nil {
		return err
	}
	return flush()
}

func appendMatroskaElement(header []byte, r *bufio.Reader, raw []byte, size uint64) ([]byte, error) {
	total := uint64(len(header)) + uint64(len(raw)) + size
	if total > maxMatroskaHeaderBytes {
		return nil, fmt.Errorf("%w: header exceeds %d bytes", ErrMatroskaHeader, maxMatroskaHeaderBytes)
	}
	header = append(header, raw...)
	start := len(header)
	header = append(header, make([]byte, size)...)
	_, err := io.ReadFull(r, header[start:])
	if err != nil {
		return nil, unexpectedEOF(err)
	}
	return header, nil
}

func readMatroskaElementHeader(r *bufio.Reader) (id uint32, size uint64, unknownSize bool, raw []byte, err error) {
	first, err := r.ReadByte()
	if err != nil {
		return 0, 0, false, nil, err
	}
	idLength := matroskaVintLength(first)
	if idLength == 0 || idLength > 4 {
		return 0, 0, false, nil, fmt.Errorf("%w: invalid element ID byte %#x", ErrMatroskaHeader, first)
	}
	raw = append(raw, first)
	id = uint32(first)
	for range idLength - 1 {
		next, readErr := r.ReadByte()
		if readErr != nil {
			return 0, 0, false, nil, unexpectedEOF(readErr)
		}
		raw = append(raw, next)
		id = id<<8 | uint32(next)
	}

	first, err = r.ReadByte()
	if err != nil {
		return 0, 0, false, nil, unexpectedEOF(err)
	}
	sizeLength := matroskaVintLength(first)
	if sizeLength == 0 {
		return 0, 0, false, nil, fmt.Errorf("%w: invalid element size byte %#x", ErrMatroskaHeader, first)
	}
	raw = append(raw, first)
	marker := byte(0x80) >> (sizeLength - 1)
	size = uint64(first &^ marker)
	allOnes := first&^marker == marker-1
	for range sizeLength - 1 {
		next, readErr := r.ReadByte()
		if readErr != nil {
			return 0, 0, false, nil, unexpectedEOF(readErr)
		}
		raw = append(raw, next)
		size = size<<8 | uint64(next)
		allOnes = allOnes && next == 0xFF
	}
	return id, size, allOnes, raw, nil
}

func matroskaVintLength(first byte) int {
	for length := 1; length <= 8; length++ {
		marker := byte(0x80) >> (length - 1)
		hasMarker := first&marker != 0
		if hasMarker {
			return length
		}
	}
	return 0
}

func unexpectedEOF(err error) error {
	isEOF := errors.Is(err, io.EOF)
	if isEOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
