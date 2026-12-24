package helpers

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"igloo/cmd/internal/must"
	"io"
	"slices"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

var (
	testEBMLID     = []byte{0x1A, 0x45, 0xDF, 0xA3}
	testSegmentID  = []byte{0x18, 0x53, 0x80, 0x67}
	testSeekHeadID = []byte{0x11, 0x4D, 0x9B, 0x74}
	testInfoID     = []byte{0x15, 0x49, 0xA9, 0x66}
	testTracksID   = []byte{0x16, 0x54, 0xAE, 0x6B}
	testTagsID     = []byte{0x12, 0x54, 0xC3, 0x67}
	testClusterID  = []byte{0x1F, 0x43, 0xB6, 0x75}
	testVoidID     = []byte{0xEC}

	// testUnknownSize is the 8-byte all-ones size FFmpeg gives a streamed
	// Segment.
	testUnknownSize = []byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
)

// testElement encodes an element with a one-byte size up to 126 bytes of
// payload and a two-byte size up to 16382.
func testElement(id []byte, payload []byte) []byte {
	out := slices.Clone(id)
	if len(payload) < 0x7F {
		out = append(out, 0x80|byte(len(payload)))
	} else {
		out = append(out, 0x40|byte(len(payload)>>8), byte(len(payload)))
	}
	return append(out, payload...)
}

func testCluster(timestamp byte, block []byte) []byte {
	payload := append([]byte{0xE7, 0x81, timestamp}, testElement([]byte{0xA3}, block)...)
	return testElement(testClusterID, payload)
}

// testMatroskaStream lays out a single-track stream the way FFmpeg writes one
// to a pipe: EBML header, Segment of unknown size, SeekHead, Void, Info,
// Tracks, Tags, then Clusters.
type testMatroskaStream struct {
	beforeTracks []byte
	tracks       []byte
	afterTracks  []byte
}

func newTestMatroskaStream() testMatroskaStream {
	var before []byte
	before = append(before, testElement(testEBMLID, []byte{0x42, 0x82, 0x88, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a'})...)
	before = append(before, testSegmentID...)
	before = append(before, testUnknownSize...)
	before = append(before, testElement(testSeekHeadID, bytes.Repeat([]byte{0x4D}, 20))...)
	before = append(before, testElement(testVoidID, make([]byte, 30))...)
	before = append(before, testElement(testInfoID, []byte{0x2A, 0xD7, 0xB1, 0x83, 0x0F, 0x42, 0x40})...)

	tracks := testElement(testTracksID, testElement([]byte{0xAE}, []byte{0xD7, 0x81, 0x01, 0x86, 0x8A, 'S', '_', 'H', 'D', 'M', 'V', '/', 'P', 'G', 'S'}))

	var after []byte
	after = append(after, testElement(testTagsID, []byte("encoder"))...)
	after = append(after, testCluster(1, []byte{0x81, 0x00, 0x00, 0x80, 0xAA})...)
	after = append(after, testCluster(4, bytes.Repeat([]byte{0xBB}, 300))...)

	return testMatroskaStream{beforeTracks: before, tracks: tracks, afterTracks: after}
}

func (s testMatroskaStream) bytes() []byte {
	out := slices.Concat(s.beforeTracks, s.tracks, s.afterTracks)
	return out
}

func TestReadMatroskaHeaderAppendsPrimerAfterTracks(t *testing.T) {
	t.Parallel()

	stream := newTestMatroskaStream()
	readers := map[string]io.Reader{
		"whole":        bytes.NewReader(stream.bytes()),
		"one byte":     iotest.OneByteReader(bytes.NewReader(stream.bytes())),
		"half read":    iotest.HalfReader(bytes.NewReader(stream.bytes())),
		"data err EOF": iotest.DataErrReader(bytes.NewReader(stream.bytes())),
	}

	for name, reader := range readers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := bufio.NewReader(reader)
			header, err := ReadMatroskaHeader(src)
			must.NoErr(t, err, "ReadMatroskaHeader")
			want := slices.Concat(stream.beforeTracks, stream.tracks, MatroskaPrimerCluster)
			if !bytes.Equal(header, want) {
				t.Fatalf("header = %x\nwant     %x", header, want)
			}
			rest, err := io.ReadAll(src)
			must.NoErr(t, err, "read rest")
			if !bytes.Equal(rest, stream.afterTracks) {
				t.Fatalf("rest = %x, want %x", rest, stream.afterTracks)
			}
		})
	}
}

// The primer must decode as an empty Cluster whose only child is a zero
// Timestamp; a player that reads it as anything else never prepares.
func TestMatroskaPrimerClusterIsAnEmptyClusterAtZero(t *testing.T) {
	t.Parallel()

	src := bufio.NewReader(bytes.NewReader(MatroskaPrimerCluster))
	id, size, unknownSize, raw, err := readMatroskaElementHeader(src)
	must.NoErr(t, err, "read primer header")
	if id != matroskaClusterID || size != 3 || unknownSize || len(raw) != 5 {
		t.Fatalf("primer header = id %#x size %d unknown %v raw %x", id, size, unknownSize, raw)
	}
	id, size, _, _, err = readMatroskaElementHeader(src)
	must.NoErr(t, err, "read timestamp header")
	value, err := src.ReadByte()
	must.NoErr(t, err, "read timestamp value")
	if id != 0xE7 || size != 1 || value != 0 {
		t.Fatalf("timestamp = id %#x size %d value %d, want 0xe7 1 0", id, size, value)
	}
}

func TestReadMatroskaHeaderAcceptsKnownSizeSegment(t *testing.T) {
	t.Parallel()

	stream := newTestMatroskaStream()
	segmentAt := bytes.Index(stream.beforeTracks, testSegmentID)
	knownSize := []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00}
	before := slices.Concat(stream.beforeTracks[:segmentAt+4], knownSize, stream.beforeTracks[segmentAt+4+len(testUnknownSize):])
	input := slices.Concat(before, stream.tracks, stream.afterTracks)

	header, err := ReadMatroskaHeader(bufio.NewReader(bytes.NewReader(input)))
	must.NoErr(t, err, "ReadMatroskaHeader")
	want := slices.Concat(before, stream.tracks, MatroskaPrimerCluster)
	if !bytes.Equal(header, want) {
		t.Fatalf("header = %x, want %x", header, want)
	}
}

func TestReadMatroskaHeaderRejectsStreamsItCannotPrime(t *testing.T) {
	t.Parallel()

	stream := newTestMatroskaStream()
	ebml := testElement(testEBMLID, []byte{0x42, 0x82, 0x81, 'x'})
	segment := slices.Concat(testSegmentID, testUnknownSize)
	info := testElement(testInfoID, []byte{0x01})

	tests := []struct {
		name    string
		input   []byte
		wantErr error
	}{
		{name: "empty", input: nil, wantErr: io.EOF},
		{name: "not EBML", input: info, wantErr: ErrMatroskaHeader},
		{name: "EBML of unknown size", input: slices.Concat(testEBMLID, testUnknownSize), wantErr: ErrMatroskaHeader},
		{name: "no Segment", input: slices.Concat(ebml, info), wantErr: ErrMatroskaHeader},
		{name: "Cluster before Tracks", input: slices.Concat(ebml, segment, info, testCluster(0, []byte{1})), wantErr: ErrMatroskaHeader},
		{name: "unknown size before Tracks", input: slices.Concat(ebml, segment, testInfoID, testUnknownSize), wantErr: ErrMatroskaHeader},
		{name: "invalid ID byte", input: slices.Concat(ebml, segment, []byte{0x00, 0x81, 0x00}), wantErr: ErrMatroskaHeader},
		{name: "five-byte ID", input: slices.Concat(ebml, segment, []byte{0x08, 0x01, 0x02, 0x03, 0x04, 0x81, 0x00}), wantErr: ErrMatroskaHeader},
		{name: "invalid size byte", input: slices.Concat(ebml, segment, testInfoID, []byte{0x00}), wantErr: ErrMatroskaHeader},
		{name: "ends inside an ID", input: slices.Concat(ebml, segment, testInfoID[:2]), wantErr: io.ErrUnexpectedEOF},
		{name: "ends inside a payload", input: slices.Concat(ebml, segment, testInfoID, []byte{0x85, 0x01}), wantErr: io.ErrUnexpectedEOF},
		{name: "ends before Tracks", input: stream.beforeTracks, wantErr: io.EOF},
		{
			name:    "header too large",
			input:   slices.Concat(ebml, segment, testInfoID, []byte{0x10, 0x20, 0x00, 0x00}),
			wantErr: ErrMatroskaHeader,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := ReadMatroskaHeader(bufio.NewReader(bytes.NewReader(tt.input)))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ReadMatroskaHeader error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// relayRecorder collects relayed bytes and counts flushes; the relay writes
// from its own goroutine while tests read.
type relayRecorder struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	writes  int
	flushes int
	err     error
}

func (r *relayRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return 0, r.err
	}
	r.writes++
	return r.buf.Write(p)
}

func (r *relayRecorder) flush() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flushes++
	return nil
}

func (r *relayRecorder) bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.buf.Bytes())
}

func (r *relayRecorder) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writes, r.flushes
}

func TestRelayMatroskaElementsCopiesElementsAndFlushesEachWrite(t *testing.T) {
	t.Parallel()

	stream := newTestMatroskaStream()
	recorder := &relayRecorder{}

	err := RelayMatroskaElements(bufio.NewReader(bytes.NewReader(stream.afterTracks)), recorder, recorder.flush, time.Hour, nil)
	must.NoErr(t, err, "RelayMatroskaElements")
	if !bytes.Equal(recorder.bytes(), stream.afterTracks) {
		t.Fatalf("relayed = %x, want %x", recorder.bytes(), stream.afterTracks)
	}
	writes, flushes := recorder.counts()
	if writes == 0 || writes != flushes {
		t.Fatalf("writes = %d, flushes = %d, want every write flushed", writes, flushes)
	}
}

func TestRelayMatroskaElementsSplitsLargePayloads(t *testing.T) {
	t.Parallel()

	payload := bytes.Repeat([]byte{0x5A}, matroskaRelayChunkBytes*2+17)
	sizeBytes := []byte{0x01, 0x00, 0x00, 0x00, 0x00, byte(len(payload) >> 16), byte(len(payload) >> 8), byte(len(payload))}
	element := slices.Concat(testClusterID, sizeBytes, payload)
	recorder := &relayRecorder{}

	err := RelayMatroskaElements(bufio.NewReader(bytes.NewReader(element)), recorder, recorder.flush, time.Hour, nil)
	must.NoErr(t, err, "RelayMatroskaElements")
	if !bytes.Equal(recorder.bytes(), element) {
		t.Fatal("large element was not relayed byte for byte")
	}
	writes, _ := recorder.counts()
	if writes != 4 {
		t.Fatalf("writes = %d, want the header and three payload chunks", writes)
	}
}

// Only a block's text is edited: the same two bytes in a timestamp, a block's
// header or another element are no text.
func TestReplaceSubRipHardSpacesChangesOnlyTheTextOfBlocks(t *testing.T) {
	t.Parallel()

	blockHeader := []byte{0x81, '\\', 'h', 0x80}
	block := func(text string) []byte { return append(slices.Clone(blockHeader), text...) }
	cluster := func(text string) []byte {
		return slices.Concat(
			testElement([]byte{0xE7}, []byte(`\h`)),
			testElement([]byte{0xA3}, block(text)),
			testElement([]byte{0xA0}, slices.Concat(
				testElement([]byte{0xA1}, block(text)),
				testElement([]byte{0x9B}, []byte(`\h`)),
			)),
			testElement([]byte{0xA3}, block(text)),
		)
	}
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "one", text: `a\hb`, want: "a\u00a0b"},
		{name: "several, at both ends", text: `\h\ha\h`, want: "\u00a0\u00a0a\u00a0"},
		{name: "none", text: `a\Nb \ h H`, want: `a\Nb \ h H`},
		{name: "empty", text: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := cluster(tt.text)
			ReplaceSubRipHardSpaces(got)

			want := cluster(tt.want)
			if !bytes.Equal(got, want) {
				t.Fatalf("cluster = %q\nwant      %q", got, want)
			}
		})
	}

	checksummed := func(text string) []byte {
		rest := cluster(text)
		sum := binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(rest))
		return append(testElement([]byte{0xBF}, sum), rest...)
	}
	edited := checksummed(`a\hb`)
	ReplaceSubRipHardSpaces(edited)
	must.Eq(t, "Cluster with a checksum", string(edited), string(checksummed("a\u00a0b")))

	// A Cluster cut or damaged inside an element is left for the player.
	for cut := range checksummed(`a\hb`) {
		ReplaceSubRipHardSpaces(checksummed(`a\hb`)[:cut])
	}
}

func TestRelayMatroskaElementsEditsWholeClustersOnly(t *testing.T) {
	t.Parallel()

	sizeOf := func(payload []byte) []byte {
		return []byte{0x01, 0x00, 0x00, 0x00, 0x00, byte(len(payload) >> 16), byte(len(payload) >> 8), byte(len(payload))}
	}
	largeText := bytes.Repeat([]byte("x"), matroskaRelayChunkBytes+10)
	overLimit := bytes.Repeat([]byte("y"), maxMatroskaEditedClusterBytes+1)
	stream := slices.Concat(
		testElement(testTagsID, []byte("tags")),
		testCluster(1, []byte{0x81, 0x00, 0x00, 0x80, 'a'}),
		testClusterID, sizeOf(overLimit), overLimit,
		testClusterID, sizeOf(largeText), largeText,
	)
	recorder := &relayRecorder{}
	var editedSizes []int

	err := RelayMatroskaElements(bufio.NewReader(bytes.NewReader(stream)), recorder, recorder.flush, time.Hour, func(cluster []byte) {
		editedSizes = append(editedSizes, len(cluster))
		cluster[len(cluster)-1] = '!'
	})

	must.NoErr(t, err, "RelayMatroskaElements")
	want := bytes.Replace(stream, []byte{0x80, 'a'}, []byte{0x80, '!'}, 1)
	want[len(want)-1] = '!'
	if !bytes.Equal(recorder.bytes(), want) {
		t.Fatal("the relayed stream is not the source with each Cluster under the limit edited once")
	}
	must.Eq(t, "Clusters edited", len(editedSizes), 2)
	must.Eq(t, "size of the large Cluster edited", editedSizes[1], len(largeText))
}

func TestRelayMatroskaElementsReportsAStreamCutInsideAnElement(t *testing.T) {
	t.Parallel()

	cluster := testCluster(2, []byte{1, 2, 3, 4})
	inputs := map[string][]byte{
		"inside the header":  cluster[:2],
		"inside the payload": cluster[:len(cluster)-2],
	}

	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := RelayMatroskaElements(bufio.NewReader(bytes.NewReader(input)), &relayRecorder{}, func() error { return nil }, time.Hour, nil)
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("RelayMatroskaElements error = %v, want io.ErrUnexpectedEOF", err)
			}
		})
	}
}

func TestRelayMatroskaElementsReturnsReadAndWriteErrors(t *testing.T) {
	t.Parallel()

	// Only a failure on the destination side carries ErrMatroskaRelayWrite:
	// the caller tells a broken source from a player that stopped reading.
	readFailure := errors.New("pipe broke")
	err := RelayMatroskaElements(bufio.NewReader(iotest.ErrReader(readFailure)), &relayRecorder{}, func() error { return nil }, time.Hour, nil)
	if !errors.Is(err, readFailure) || errors.Is(err, ErrMatroskaRelayWrite) {
		t.Fatalf("read error = %v, want %v alone", err, readFailure)
	}

	stream := newTestMatroskaStream()
	cut := stream.afterTracks[:len(stream.afterTracks)-1]
	err = RelayMatroskaElements(bufio.NewReader(bytes.NewReader(cut)), &relayRecorder{}, func() error { return nil }, time.Hour, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrMatroskaRelayWrite) {
		t.Fatalf("cut source error = %v, want io.ErrUnexpectedEOF alone", err)
	}

	writeFailure := errors.New("client gone")
	recorder := &relayRecorder{err: writeFailure}
	err = RelayMatroskaElements(bufio.NewReader(bytes.NewReader(stream.afterTracks)), recorder, recorder.flush, time.Hour, nil)
	if !errors.Is(err, writeFailure) || !errors.Is(err, ErrMatroskaRelayWrite) {
		t.Fatalf("write error = %v, want %v marked as a write", err, writeFailure)
	}

	flushFailure := errors.New("flush failed")
	err = RelayMatroskaElements(bufio.NewReader(bytes.NewReader(stream.afterTracks)), &relayRecorder{}, func() error { return flushFailure }, time.Hour, nil)
	if !errors.Is(err, flushFailure) || !errors.Is(err, ErrMatroskaRelayWrite) {
		t.Fatalf("flush error = %v, want %v marked as a write", err, flushFailure)
	}
}

// expectRelayed compares once the relay has passed on all it was given. In a
// synctest bubble only: no time passes meanwhile, so no keepalive slips in.
func expectRelayed(t *testing.T, recorder *relayRecorder, want ...[]byte) {
	t.Helper()
	synctest.Wait()
	relayed, expected := recorder.bytes(), slices.Concat(want...)
	if !bytes.Equal(relayed, expected) {
		t.Fatalf("relayed = %x\nwant      %x", relayed, expected)
	}
}

// A silent source gets Void elements only between elements: one inside a
// half-written Cluster would corrupt it.
func TestRelayMatroskaElementsKeepsSilenceAliveOnlyAtBoundaries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const keepalive = 20 * time.Millisecond
		pipeReader, pipeWriter := io.Pipe()
		recorder := &relayRecorder{}
		relayDone := make(chan error, 1)
		go func() {
			relayDone <- RelayMatroskaElements(bufio.NewReader(pipeReader), recorder, recorder.flush, keepalive, nil)
		}()
		// A relay left waiting for a failed test would panic the bubble.
		defer pipeWriter.Close()

		first := testCluster(1, []byte{0xAA})
		_, err := pipeWriter.Write(first)
		must.NoErr(t, err, "write first cluster")
		expectRelayed(t, recorder, first)
		time.Sleep(keepalive)
		expectRelayed(t, recorder, first, matroskaVoid)

		// The relay passes an element's header on at once and holds a partial
		// payload chunk until it is complete.
		second := testCluster(9, []byte{0xBB, 0xCC})
		split := len(second) - 2
		secondHeader := second[:len(testClusterID)+1]
		_, err = pipeWriter.Write(second[:split])
		must.NoErr(t, err, "write half a cluster")
		expectRelayed(t, recorder, first, matroskaVoid, secondHeader)
		time.Sleep(10 * keepalive)
		expectRelayed(t, recorder, first, matroskaVoid, secondHeader)

		_, err = pipeWriter.Write(second[split:])
		must.NoErr(t, err, "finish the cluster")
		err = pipeWriter.Close()
		must.NoErr(t, err, "close pipe")
		err = <-relayDone
		must.NoErr(t, err, "RelayMatroskaElements")
		expectRelayed(t, recorder, first, matroskaVoid, second)
	})
}

// After an element of unknown size nothing is at a known boundary, so the
// rest is copied as it comes and no Void is ever written.
func TestRelayMatroskaElementsCopiesRawAfterAnUnknownSize(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const keepalive = 10 * time.Millisecond
		pipeReader, pipeWriter := io.Pipe()
		recorder := &relayRecorder{}
		relayDone := make(chan error, 1)
		go func() {
			relayDone <- RelayMatroskaElements(bufio.NewReader(pipeReader), recorder, recorder.flush, keepalive, nil)
		}()
		// A relay left waiting for a failed test would panic the bubble.
		defer pipeWriter.Close()

		unknownCluster := slices.Concat(testClusterID, testUnknownSize)
		_, err := pipeWriter.Write(unknownCluster)
		must.NoErr(t, err, "write cluster header")
		time.Sleep(10 * keepalive)
		expectRelayed(t, recorder, unknownCluster)
		content := []byte{0xE7, 0x81, 0x00}
		_, err = pipeWriter.Write(content)
		must.NoErr(t, err, "write cluster content")
		time.Sleep(10 * keepalive)
		expectRelayed(t, recorder, unknownCluster, content)
		trailing := []byte{0xA3, 0x81, 0x01}
		_, err = pipeWriter.Write(trailing)
		must.NoErr(t, err, "write trailing bytes")
		expectRelayed(t, recorder, unknownCluster, content, trailing)
		err = pipeWriter.Close()
		must.NoErr(t, err, "close pipe")

		err = <-relayDone
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("RelayMatroskaElements error = %v, want the cut inside an element of unknown size", err)
		}
		expectRelayed(t, recorder, unknownCluster, content, trailing)
	})
}
