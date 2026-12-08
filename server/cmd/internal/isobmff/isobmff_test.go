package isobmff_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"

	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/isobmff"
)

func TestReadMoovFindsMoovAtEitherEnd(t *testing.T) {
	moov := fmp4testutil.Box("moov", fmp4testutil.Box("udta"))
	ftyp := fmp4testutil.Box("ftyp", []byte("M4A "))
	mdat := fmp4testutil.Box("mdat", make([]byte, 64))
	layouts := map[string][]byte{
		"front": bytes.Join([][]byte{ftyp, moov, mdat}, nil),
		"back":  bytes.Join([][]byte{ftyp, mdat, moov}, nil),
	}
	for name, file := range layouts {
		t.Run(name, func(t *testing.T) {
			payload, err := isobmff.ReadMoov(context.Background(), bytes.NewReader(file), int64(len(file)))
			if err != nil {
				t.Fatalf("ReadMoov returned error: %v", err)
			}
			if !bytes.Equal(payload, moov[8:]) {
				t.Fatalf("payload = %x, want %x", payload, moov[8:])
			}
		})
	}
}

func TestReadMoovRejectsMissingAndOversizedMoov(t *testing.T) {
	file := bytes.Join([][]byte{fmp4testutil.Box("ftyp", []byte("M4A ")), fmp4testutil.Box("mdat", make([]byte, 8))}, nil)
	_, err := isobmff.ReadMoov(context.Background(), bytes.NewReader(file), int64(len(file)))
	if err == nil {
		t.Fatal("a file without moov did not error")
	}

	// The declared moov fits the declared file size, so only the payload cap
	// can reject it, and it must do so before reading the payload.
	header := make([]byte, 16)
	binary.BigEndian.PutUint32(header[0:4], isobmff.MaxMoovPayloadBytes+16)
	copy(header[4:8], "moov")
	_, err = isobmff.ReadMoov(context.Background(), bytes.NewReader(header), isobmff.MaxMoovPayloadBytes+16)
	if !errors.Is(err, isobmff.ErrMoovTooLarge) {
		t.Fatalf("error = %v, want ErrMoovTooLarge", err)
	}
}

func TestFindChildWalksOnlyDirectChildren(t *testing.T) {
	data := bytes.Join([][]byte{
		fmp4testutil.Box("udta", fmp4testutil.Box("ilst")),
		fmp4testutil.Box("ilst", []byte{1, 2}),
	}, nil)
	box, found, err := isobmff.Reader{}.FindChild(data, 0, len(data), "ilst")
	if err != nil || !found {
		t.Fatalf("FindChild = found %v, error %v", found, err)
	}
	got := data[box.PayloadStart:box.End]
	if !bytes.Equal(got, []byte{1, 2}) {
		t.Fatalf("payload = %v, want the top-level ilst's", got)
	}

	binary.BigEndian.PutUint32(data[0:4], uint32(len(data)+1))
	_, err = isobmff.Reader{}.ChildBoxes(data, 0, len(data))
	if err == nil {
		t.Fatal("a box overrunning its parent did not error")
	}
}

func TestReadBoxSupportsStandardExtendedAndParentSizedBoxes(t *testing.T) {
	standardData := fmp4testutil.Box("free", []byte{1, 2, 3})
	standard, err := isobmff.Reader{}.ReadBox(standardData, 0, len(standardData))
	if err != nil {
		t.Fatalf("standard ReadBox: %v", err)
	}
	if standard.Type != "free" || standard.PayloadStart != 8 || standard.End != len(standardData) {
		t.Fatalf("standard box = %#v", standard)
	}

	extendedData := make([]byte, 19)
	binary.BigEndian.PutUint32(extendedData[0:4], 1)
	copy(extendedData[4:8], []byte("uuid"))
	binary.BigEndian.PutUint64(extendedData[8:16], uint64(len(extendedData)))
	copy(extendedData[16:], []byte{4, 5, 6})
	extended, err := isobmff.Reader{}.ReadBox(extendedData, 0, len(extendedData))
	if err != nil {
		t.Fatalf("extended ReadBox: %v", err)
	}
	if extended.PayloadStart != 16 || extended.End != len(extendedData) {
		t.Fatalf("extended box = %#v", extended)
	}

	parentData := fmp4testutil.Box("mdat", []byte{7, 8})
	binary.BigEndian.PutUint32(parentData[0:4], 0)
	parentSized, err := isobmff.Reader{}.ReadBox(parentData, 0, len(parentData))
	if err != nil {
		t.Fatalf("parent-sized ReadBox: %v", err)
	}
	if parentSized.End != len(parentData) {
		t.Fatalf("parent-sized box = %#v", parentSized)
	}

	// A trailing extended box with a zero largesize runs to the parent's end
	// only for a reader that allows it.
	extendedParentData := append(fmp4testutil.Box("free", []byte{1}), make([]byte, 18)...)
	binary.BigEndian.PutUint32(extendedParentData[9:13], 1)
	copy(extendedParentData[13:17], []byte("skip"))
	boxes, err := isobmff.Reader{ZeroLargeSizeToEnd: true}.ChildBoxes(extendedParentData, 0, len(extendedParentData))
	if err != nil {
		t.Fatalf("extended parent-sized ChildBoxes: %v", err)
	}
	if len(boxes) != 2 || boxes[1].Type != "skip" || boxes[1].PayloadStart != 25 || boxes[1].End != len(extendedParentData) {
		t.Fatalf("extended parent-sized boxes = %#v", boxes)
	}
	_, _, err = isobmff.Reader{}.FindChild(extendedParentData, 0, len(extendedParentData), "free")
	if err == nil || !strings.Contains(err.Error(), "invalid MP4 box size") {
		t.Fatalf("strict FindChild past a zero largesize: err = %v, want invalid MP4 box size", err)
	}
}

func TestReadBoxRejectsMalformedSizesAndBounds(t *testing.T) {
	extendedTooLarge := make([]byte, 16)
	binary.BigEndian.PutUint32(extendedTooLarge[0:4], 1)
	copy(extendedTooLarge[4:8], []byte("free"))
	binary.BigEndian.PutUint64(extendedTooLarge[8:16], math.MaxUint64)
	undersized := fmp4testutil.Box("free")
	binary.BigEndian.PutUint32(undersized[0:4], 4)
	oversized := fmp4testutil.Box("free")
	binary.BigEndian.PutUint32(oversized[0:4], uint32(len(oversized)+1))
	truncatedExtended := append([]byte(nil), extendedTooLarge[:12]...)

	tests := []struct {
		name  string
		data  []byte
		start int
		end   int
		want  string
	}{
		{name: "truncated header", data: []byte{0, 0, 0, 8}, end: 4, want: "invalid MP4 box bounds"},
		{name: "undersized", data: undersized, end: len(undersized), want: "invalid MP4 box size"},
		{name: "oversized", data: oversized, end: len(oversized), want: "MP4 box exceeds parent bounds"},
		{name: "truncated extended", data: truncatedExtended, end: len(truncatedExtended), want: "invalid extended MP4 box"},
		{name: "extended integer overflow", data: extendedTooLarge, end: len(extendedTooLarge), want: "MP4 box exceeds parent bounds"},
		{name: "negative start", data: oversized, start: -1, end: len(oversized), want: "invalid MP4 box bounds"},
		{name: "end beyond data", data: oversized, end: len(oversized) + 1, want: "invalid MP4 box bounds"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := isobmff.Reader{}.ReadBox(tt.data, tt.start, tt.end)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}
