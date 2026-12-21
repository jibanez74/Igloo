package ffmpeg

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/isobmff"
	"igloo/cmd/internal/must"
)

func TestValidateRemuxSafetyAcceptsSafeFixtures(t *testing.T) {
	tests := []struct {
		name    string
		fixture fmp4testutil.Fixture
	}{
		{
			name:    "safe fragments",
			fixture: fmp4testutil.Fixture{SafeVideo: true, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS},
		},
		{
			name:    "audio track noise is ignored",
			fixture: fmp4testutil.Fixture{SafeVideo: true, AudioNoise: true, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := fmp4testutil.WriteHLSFixture(dir, tt.fixture)
			must.NoErr(t, err, "WriteHLSFixture")

			summary, err := ValidateRemuxSafety(dir, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS)
			must.NoErr(t, err, "ValidateRemuxSafety returned error")
			must.Eq(t, "CheckedSegments", summary.CheckedSegments, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS)
			must.Eq(t, "CheckedSyncSamples", summary.CheckedSyncSamples, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS)
		})
	}
}

// The unsafe fixture flags its samples as sync samples but starts them on a
// non-IDR slice, which is exactly the remux hazard the validator exists for.
func TestValidateRemuxSafetyRejectsNonIDRSyncSample(t *testing.T) {
	dir := t.TempDir()
	fixture := fmp4testutil.Fixture{SafeVideo: false, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS}
	err := fmp4testutil.WriteHLSFixture(dir, fixture)
	must.NoErr(t, err, "WriteHLSFixture")

	summary, err := ValidateRemuxSafety(dir, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS)
	want := "validate segment 0: sync sample starts with non-IDR VCL NAL type 1"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if summary.CheckedSegments != 0 || summary.CheckedSyncSamples != 0 {
		t.Fatalf("summary = %#v, want nothing counted before the first rejection", summary)
	}
}

func TestValidateRemuxSafetyRejectsInvalidSegmentCounts(t *testing.T) {
	for _, segmentCount := range []int{0, -1} {
		_, err := ValidateRemuxSafety(t.TempDir(), segmentCount)
		if err == nil {
			t.Fatalf("segment count %d did not return an error", segmentCount)
		}
		if !strings.Contains(err.Error(), "segmentCount must be positive") {
			t.Fatalf("error = %q, want segment count validation", err.Error())
		}
	}
}

func TestValidateRemuxSafetyRejectsMissingAndInvalidInitSegments(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		_, err := ValidateRemuxSafety(t.TempDir(), 1)
		if err == nil || !strings.Contains(err.Error(), "read init segment") {
			t.Fatalf("error = %v, want missing init failure", err)
		}
	})

	t.Run("invalid", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte("invalid"), 0644)
		must.NoErr(t, err, "write invalid init")
		_, err = ValidateRemuxSafety(dir, 1)
		if err == nil || !strings.Contains(err.Error(), "invalid MP4 box bounds") {
			t.Fatalf("error = %v, want the init segment rejected as a malformed box", err)
		}
	})
}

func TestValidateRemuxSafetyRejectsMissingVideoConfiguration(t *testing.T) {
	dir := t.TempDir()
	initData := fmp4testutil.BuildInitMP4()
	_, videoTrak := videoTrakForTest(t, initData)
	avcC, found, err := findVideoConfigBox(initData, videoTrak)
	if err != nil || !found {
		t.Fatalf("fixture did not contain avcC: found=%v err=%v", found, err)
	}
	mutated := append([]byte(nil), initData...)
	copy(mutated[avcC.Start+4:avcC.Start+8], []byte("free"))
	err = os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), mutated, 0644)
	must.NoErr(t, err, "write init")

	_, err = ValidateRemuxSafety(dir, 1)
	if err == nil || !strings.Contains(err.Error(), "missing avcC") {
		t.Fatalf("error = %v, want missing avcC", err)
	}
}

// Each case corrupts one field of an otherwise valid single-segment fixture and
// checks both the reported error and how much of the summary survived.
func TestValidateRemuxSafetyRejectsCorruptFragments(t *testing.T) {
	tests := []struct {
		name            string
		mutate          func(t *testing.T, segment []byte)
		wantErr         string
		wantSegments    int
		wantSyncSamples int
	}{
		{
			name: "video track absent from the fragment",
			mutate: func(t *testing.T, segment []byte) {
				patchTrafFieldForTest(t, segment, "tfhd", tfhdTrackIDOffset, 99)
			},
			wantErr: "missing video traf",
		},
		{
			name: "sample size exceeds the segment",
			mutate: func(t *testing.T, segment []byte) {
				patchTrafFieldForTest(t, segment, "trun", trunFirstSampleSizeOffset, math.MaxUint32)
			},
			wantErr: "sample exceeds segment bounds",
		},
		{
			// Point the run at the moof interior: the bytes stay inside the
			// segment but outside any mdat payload.
			name: "sample lands outside mdat",
			mutate: func(t *testing.T, segment []byte) {
				patchTrafFieldForTest(t, segment, "trun", trunDataOffsetOffset, 8)
			},
			wantErr: "sample outside mdat payload",
		},
		{
			name: "no sync samples in the segment",
			mutate: func(t *testing.T, segment []byte) {
				patchTrafFieldForTest(t, segment, "trun", trunFirstSampleFlagsOffset, 0x00010000)
			},
			wantErr:      "no sync samples",
			wantSegments: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			segment := fmp4testutil.BuildSegment(fmp4testutil.BuildVideoSample(true), false)
			tt.mutate(t, segment)
			err := fmp4testutil.WriteFragmentFiles(dir, fmp4testutil.BuildInitMP4(), segment)
			must.NoErr(t, err, "write fixture")

			summary, err := ValidateRemuxSafety(dir, 1)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			must.Eq(t, "CheckedSegments", summary.CheckedSegments, tt.wantSegments)
			must.Eq(t, "CheckedSyncSamples", summary.CheckedSyncSamples, tt.wantSyncSamples)
		})
	}
}

// The remux validator reads boxes strictly: an extended box whose largesize is
// 0 is malformed here, unlike in the iTunes catalog reader.
func TestValidateRemuxSafetyRejectsZeroLargeSizeBox(t *testing.T) {
	dir := t.TempDir()
	segment := fmp4testutil.BuildSegment(fmp4testutil.BuildVideoSample(true), false)
	segment = append(segment, 0, 0, 0, 1, 'f', 'r', 'e', 'e', 0, 0, 0, 0, 0, 0, 0, 0)
	if err := fmp4testutil.WriteFragmentFiles(dir, fmp4testutil.BuildInitMP4(), segment); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	_, err := ValidateRemuxSafety(dir, 1)
	if err == nil || !strings.Contains(err.Error(), "invalid MP4 box size") {
		t.Fatalf("error = %v, want invalid MP4 box size", err)
	}
}

// A failure partway through must still report the segments already validated.
func TestValidateRemuxSafetyReturnsPartialSummaryOnLaterSegmentFailure(t *testing.T) {
	validSegment := fmp4testutil.BuildSegment(fmp4testutil.BuildVideoSample(true), false)

	tests := []struct {
		name         string
		segments     [][]byte
		requestCount int
		wantErr      string
	}{
		{
			name:         "later segment is malformed",
			segments:     [][]byte{validSegment, []byte("not-a-valid-fragment")},
			requestCount: 2,
			wantErr:      "validate segment 1",
		},
		{
			name:         "later segment is missing",
			segments:     [][]byte{validSegment},
			requestCount: 2,
			wantErr:      "read segment 1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := fmp4testutil.WriteFragmentFiles(dir, fmp4testutil.BuildInitMP4(), tt.segments...)
			must.NoErr(t, err, "write fixture")

			summary, err := ValidateRemuxSafety(dir, tt.requestCount)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if summary.CheckedSegments != 1 || summary.CheckedSyncSamples != 1 {
				t.Fatalf("summary = %#v, want 1 checked segment with 1 sync sample", summary)
			}
		})
	}
}

func TestValidateRemuxSafetyAcceptsHEVCIRAPFragments(t *testing.T) {
	for _, nalType := range []byte{fmp4testutil.HEVCNALIDRWRADL, fmp4testutil.HEVCNALCRA} {
		t.Run(fmt.Sprintf("type %d", nalType), func(t *testing.T) {
			dir := t.TempDir()
			segments := make([][]byte, 0, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS)
			for range helpers.HLS_REMUX_PREVALIDATE_SEGMENTS {
				segments = append(segments, fmp4testutil.BuildSegmentWithFlags(fmp4testutil.BuildHEVCVideoSample(nalType), 0, true))
			}
			err := fmp4testutil.WriteFragmentFiles(dir, fmp4testutil.BuildHEVCInitMP4("hvc1"), segments...)
			must.NoErr(t, err, "WriteFragmentFiles")

			summary, err := ValidateRemuxSafety(dir, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS)
			must.NoErr(t, err, "ValidateRemuxSafety returned error")
			must.Eq(t, "CheckedSyncSamples", summary.CheckedSyncSamples, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS)
		})
	}
}

func TestValidateRemuxSafetyRejectsHEVCTrailingSyncSample(t *testing.T) {
	dir := t.TempDir()
	segment := fmp4testutil.BuildSegmentWithFlags(fmp4testutil.BuildHEVCVideoSample(fmp4testutil.HEVCNALTrailR), 0, false)
	err := fmp4testutil.WriteFragmentFiles(dir, fmp4testutil.BuildHEVCInitMP4("hev1"), segment)
	must.NoErr(t, err, "WriteFragmentFiles")

	_, err = ValidateRemuxSafety(dir, 1)
	if err == nil || !strings.Contains(err.Error(), "non-IRAP") {
		t.Fatalf("error = %v, want a non-IRAP rejection", err)
	}
}

func TestParseVideoTrackConfig_IgnoresFakeAvcCBytePatternOutsideSampleEntry(t *testing.T) {
	initData := fmp4testutil.BuildInitMP4()
	moov, videoTrak := videoTrakForTest(t, initData)

	tkhd, found, err := boxes.FindChild(initData, videoTrak.PayloadStart, videoTrak.End, "tkhd")
	must.NoErr(t, err, "find tkhd")
	if !found {
		t.Fatal("missing tkhd box")
	}

	fakePayload := make([]byte, 13)
	binary.BigEndian.PutUint32(fakePayload[0:4], 13)
	copy(fakePayload[4:8], []byte("avcC"))
	fakePayload[12] = 0xfc
	fakeBox := fmp4testutil.Box("free", fakePayload)

	mutated := make([]byte, 0, len(initData)+len(fakeBox))
	mutated = append(mutated, initData[:tkhd.End]...)
	mutated = append(mutated, fakeBox...)
	mutated = append(mutated, initData[tkhd.End:]...)

	binary.BigEndian.PutUint32(mutated[moov.Start:], uint32(moov.End-moov.Start+len(fakeBox)))
	binary.BigEndian.PutUint32(mutated[videoTrak.Start:], uint32(videoTrak.End-videoTrak.Start+len(fakeBox)))

	trackID, format, err := parseVideoTrackConfig(mutated)
	must.NoErr(t, err, "parseVideoTrackConfig returned error")
	if trackID != 1 {
		t.Fatalf("trackID = %d, want 1", trackID)
	}
	if format.nalLengthSize != 4 || format.hevc {
		t.Fatalf("format = %+v, want 4-byte H.264", format)
	}
}

func TestParseTFHDResolvesBaseOffsetsAndDefaults(t *testing.T) {
	flags := uint32(0x000001 | 0x000002 | 0x000008 | 0x000010 | 0x000020)
	payload := fmp4testutil.FullBoxPayload(
		flags,
		fmp4testutil.U32(9),
		fmp4testutil.U64(1234),
		fmp4testutil.U32(2),
		fmp4testutil.U32(1000),
		fmp4testutil.U32(55),
		fmp4testutil.U32(0x00010000),
	)
	data, tfhd := readTestBox(t, "tfhd", payload)
	fragment, err := parseTFHD(data, isobmff.Box{Start: 22}, tfhd)
	must.NoErr(t, err, "parseTFHD")
	if fragment.TrackID != 9 || fragment.BaseDataOffset == nil || *fragment.BaseDataOffset != 1234 {
		t.Fatalf("parsed base fragment = %#v", fragment)
	}
	if fragment.DefaultSize == nil || *fragment.DefaultSize != 55 {
		t.Fatalf("default size = %v, want 55", fragment.DefaultSize)
	}
	if fragment.DefaultFlags == nil || *fragment.DefaultFlags != 0x00010000 {
		t.Fatalf("default flags = %v, want non-sync", fragment.DefaultFlags)
	}

	defaultMoofPayload := fmp4testutil.FullBoxPayload(0x020000, fmp4testutil.U32(3))
	defaultMoofData, defaultMoofBox := readTestBox(t, "tfhd", defaultMoofPayload)
	defaultMoof, err := parseTFHD(defaultMoofData, isobmff.Box{Start: 44}, defaultMoofBox)
	must.NoErr(t, err, "parse default-moof tfhd")
	if defaultMoof.BaseDataOffset == nil || *defaultMoof.BaseDataOffset != 44 {
		t.Fatalf("default-base-is-moof offset = %v, want 44", defaultMoof.BaseDataOffset)
	}
}

// Every optional tfhd field must be bounds-checked, both the ones the parser
// only skips over and the ones it reads.
func TestParseTFHDRejectsInvalidOptionalFields(t *testing.T) {
	tests := []struct {
		name  string
		flags uint32
		extra []byte
		want  string
	}{
		{name: "sample description index truncated", flags: 0x000002, want: "invalid tfhd sample description index"},
		{name: "default sample duration truncated", flags: 0x000008, want: "invalid tfhd default sample duration"},
		{name: "base offset truncated", flags: 0x000001, want: "base data offset"},
		{name: "base offset overflow", flags: 0x000001, extra: fmp4testutil.U64(math.MaxUint64), want: "base data offset"},
		{name: "default size truncated", flags: 0x000010, want: "default sample size"},
		{name: "default flags truncated", flags: 0x000020, want: "default sample flags"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parts := [][]byte{fmp4testutil.U32(1)}
			if tt.extra != nil {
				parts = append(parts, tt.extra)
			}
			data, tfhd := readTestBox(t, "tfhd", fmp4testutil.FullBoxPayload(tt.flags, parts...))

			_, err := parseTFHD(data, isobmff.Box{}, tfhd)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestParseTRUNResolvesOffsetsFlagsAndSampleOverrides(t *testing.T) {
	defaultSize := uint32(11)
	defaultFlags := uint32(0x00010000)

	t.Run("data offset and first sample flags", func(t *testing.T) {
		payload := fmp4testutil.FullBoxPayload(
			0x000001|0x000004,
			fmp4testutil.U32(1),
			fmp4testutil.U32(math.MaxUint32-7),
			fmp4testutil.U32(0),
		)
		data, trun := readTestBox(t, "trun", payload)
		runResult, err := parseTRUN(data, trun, &defaultSize, &defaultFlags)
		must.NoErr(t, err, "parseTRUN")
		if runResult.DataOffset == nil || *runResult.DataOffset != -8 {
			t.Fatalf("data offset = %v, want -8", runResult.DataOffset)
		}
		if len(runResult.Samples) != 1 || runResult.Samples[0].Size != defaultSize || runResult.Samples[0].Flags != 0 {
			t.Fatalf("first-sample resolution = %#v", runResult.Samples)
		}
	})

	t.Run("per sample overrides", func(t *testing.T) {
		payload := fmp4testutil.FullBoxPayload(
			0x000200|0x000400,
			fmp4testutil.U32(2),
			fmp4testutil.U32(5), fmp4testutil.U32(0),
			fmp4testutil.U32(7), fmp4testutil.U32(0x00010000),
		)
		data, trun := readTestBox(t, "trun", payload)
		runResult, err := parseTRUN(data, trun, &defaultSize, &defaultFlags)
		must.NoErr(t, err, "parseTRUN")
		if len(runResult.Samples) != 2 || runResult.Samples[0].Size != 5 || runResult.Samples[1].Size != 7 {
			t.Fatalf("sample size overrides = %#v", runResult.Samples)
		}
		if runResult.Samples[0].Flags != 0 || runResult.Samples[1].Flags != 0x00010000 {
			t.Fatalf("sample flag overrides = %#v", runResult.Samples)
		}
	})

	t.Run("tfhd defaults", func(t *testing.T) {
		payload := fmp4testutil.FullBoxPayload(0, fmp4testutil.U32(1))
		data, trun := readTestBox(t, "trun", payload)
		runResult, err := parseTRUN(data, trun, &defaultSize, &defaultFlags)
		must.NoErr(t, err, "parseTRUN")
		if len(runResult.Samples) != 1 || runResult.Samples[0].Size != defaultSize || runResult.Samples[0].Flags != defaultFlags {
			t.Fatalf("default sample resolution = %#v", runResult.Samples)
		}
	})
}

func TestParseTRUNRejectsMissingDefaultsAndInvalidCounts(t *testing.T) {
	defaultSize := uint32(1)
	defaultFlags := uint32(0)
	tests := []struct {
		name         string
		count        uint32
		defaultSize  *uint32
		defaultFlags *uint32
		want         string
	}{
		{name: "missing size", count: 1, defaultFlags: &defaultFlags, want: "missing sample size"},
		{name: "missing flags", count: 1, defaultSize: &defaultSize, want: "missing sample flags"},
		{name: "disproportionate count", count: math.MaxUint32, defaultSize: &defaultSize, defaultFlags: &defaultFlags, want: "invalid trun sample count"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := fmp4testutil.FullBoxPayload(0, fmp4testutil.U32(tt.count))
			data, trun := readTestBox(t, "trun", payload)
			_, err := parseTRUN(data, trun, tt.defaultSize, tt.defaultFlags)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

// Every optional trun field must be bounds-checked, both the ones the parser
// only skips over and the ones it reads.
func TestParseTRUNRejectsTruncatedOptionalFields(t *testing.T) {
	defaultSize := uint32(1)
	defaultFlags := uint32(0)
	tests := []struct {
		name  string
		flags uint32
		want  string
	}{
		{name: "data offset", flags: 0x000001, want: "data offset"},
		{name: "first sample flags", flags: 0x000004, want: "first sample flags"},
		{name: "sample duration", flags: 0x000100, want: "invalid trun sample duration"},
		{name: "sample size", flags: 0x000200, want: "sample size"},
		{name: "sample flags", flags: 0x000400, want: "sample flags"},
		{name: "sample composition time offset", flags: 0x000800, want: "invalid trun sample composition time offset"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := fmp4testutil.FullBoxPayload(tt.flags, fmp4testutil.U32(1))
			data, trun := readTestBox(t, "trun", payload)
			_, err := parseTRUN(data, trun, &defaultSize, &defaultFlags)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestValidateSyncSampleSupportsNALLengthWidthsOneThroughFour(t *testing.T) {
	for width := 1; width <= 4; width++ {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			sample := appendNALForTest(nil, width, []byte{0x67, 0x64})
			sample = appendNALForTest(sample, width, []byte{0x65, 0x88})
			err := validateSyncSample(sample, width)
			if err != nil {
				t.Fatalf("validateSyncSample width %d: %v", width, err)
			}
		})
	}
}

func TestValidateSyncSampleRejectsMalformedOrNonIDRSamples(t *testing.T) {
	tests := []struct {
		name   string
		sample []byte
		width  int
		want   string
	}{
		{name: "invalid width zero", sample: []byte{1, 0x65}, width: 0, want: "invalid NAL length size"},
		{name: "invalid width five", sample: []byte{1, 0x65}, width: 5, want: "invalid NAL length size"},
		{name: "non IDR", sample: appendNALForTest(nil, 2, []byte{0x41, 0x01}), width: 2, want: "non-IDR"},
		{name: "missing VCL", sample: appendNALForTest(nil, 3, []byte{0x67, 0x01}), width: 3, want: "does not contain a VCL"},
		{name: "invalid length", sample: []byte{0, 0, 0, 8, 0x65}, width: 4, want: "invalid NAL unit size"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateSyncSample(tt.sample, tt.width)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestParseVideoTrackConfigReadsHEVCSampleEntries(t *testing.T) {
	for _, entryType := range []string{"hvc1", "hev1"} {
		t.Run(entryType, func(t *testing.T) {
			trackID, format, err := parseVideoTrackConfig(fmp4testutil.BuildHEVCInitMP4(entryType))
			must.NoErr(t, err, "parseVideoTrackConfig returned error")
			if trackID != 1 || format.nalLengthSize != 4 || !format.hevc {
				t.Fatalf("trackID = %d, format = %+v; want track 1, 4-byte HEVC", trackID, format)
			}
		})
	}
}

// hvcC keeps lengthSizeMinusOne in byte 21, where avcC keeps it in byte 4, so
// reading the wrong offset would mis-split every sample.
func TestParseVideoTrackConfigReadsHEVCNALLengthSize(t *testing.T) {
	for width := 1; width <= 4; width++ {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			initData := fmp4testutil.BuildHEVCInitMP4WithConfig("hvc1", fmp4testutil.HEVCConfigPayload(width))

			_, format, err := parseVideoTrackConfig(initData)
			must.NoErr(t, err, "parseVideoTrackConfig returned error")
			must.Eq(t, "nalLengthSize", format.nalLengthSize, width)
		})
	}
}

func TestParseVideoTrackConfigRejectsTruncatedHVCC(t *testing.T) {
	// 21 bytes end just before lengthSizeMinusOne.
	truncated := fmp4testutil.HEVCConfigPayload(4)[:21]
	initData := fmp4testutil.BuildHEVCInitMP4WithConfig("hvc1", truncated)

	_, _, err := parseVideoTrackConfig(initData)
	if err == nil || !strings.Contains(err.Error(), "invalid hvcC payload") {
		t.Fatalf("error = %v, want invalid hvcC payload", err)
	}
}

func TestValidateHEVCSyncSampleAcceptsIRAPPictures(t *testing.T) {
	tests := []struct {
		name     string
		nalTypes []byte
	}{
		{name: "BLA", nalTypes: []byte{fmp4testutil.HEVCNALBLAWLP}},
		{name: "IDR with RADL", nalTypes: []byte{fmp4testutil.HEVCNALIDRWRADL}},
		{name: "IDR without leading pictures", nalTypes: []byte{fmp4testutil.HEVCNALIDRNLP}},
		{name: "CRA", nalTypes: []byte{fmp4testutil.HEVCNALCRA}},
		// Dolby Vision profile 7 single-track copies carry the enhancement
		// layer and RPU after the base-layer slices.
		{name: "CRA with Dolby Vision layers", nalTypes: []byte{
			fmp4testutil.HEVCNALCRA, fmp4testutil.HEVCNALCRA,
			fmp4testutil.HEVCNALDolbyVisionEL, fmp4testutil.HEVCNALDolbyVisionRPU,
		}},
		// Profile 8 puts the RPU ahead of the next access unit's slices.
		{name: "RPU before the slice", nalTypes: []byte{fmp4testutil.HEVCNALDolbyVisionRPU, fmp4testutil.HEVCNALIDRWRADL}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateHEVCSyncSample(fmp4testutil.BuildHEVCVideoSample(tt.nalTypes...), 4)
			must.NoErr(t, err, "validateHEVCSyncSample")
		})
	}
}

func TestValidateHEVCSyncSampleRejectsNonIRAPOrMalformedSamples(t *testing.T) {
	tests := []struct {
		name   string
		sample []byte
		width  int
		want   string
	}{
		{name: "trailing picture", sample: fmp4testutil.BuildHEVCVideoSample(fmp4testutil.HEVCNALTrailR), width: 4, want: "non-IRAP VCL NAL type 1"},
		{name: "leading picture", sample: fmp4testutil.BuildHEVCVideoSample(fmp4testutil.HEVCNALRASLN), width: 4, want: "non-IRAP VCL NAL type 8"},
		{name: "no slice", sample: fmp4testutil.BuildHEVCVideoSample(fmp4testutil.HEVCNALDolbyVisionRPU), width: 4, want: "does not contain a VCL"},
		// A one-byte NAL unit cannot hold HEVC's two-byte header.
		{name: "short NAL unit", sample: []byte{0, 0, 0, 1, fmp4testutil.HEVCNALCRA << 1}, width: 4, want: "invalid NAL unit size"},
		{name: "invalid width", sample: fmp4testutil.BuildHEVCVideoSample(fmp4testutil.HEVCNALCRA), width: 0, want: "invalid NAL length size"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateHEVCSyncSample(tt.sample, tt.width)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

// An H.264 IDR header byte (0x65) reads as HEVC type 50, a non-VCL type, so
// the codec must come from the sample entry, not from guessing at the bytes.
func TestValidateSyncSampleReadsTheTrackCodec(t *testing.T) {
	hevcCRA := fmp4testutil.BuildHEVCVideoSample(fmp4testutil.HEVCNALCRA)
	err := validateSyncSample(hevcCRA, 4)
	if err == nil {
		t.Fatal("validateSyncSample accepted an HEVC CRA as an H.264 IDR")
	}
}

func FuzzRemuxParsers(f *testing.F) {
	f.Add(fmp4testutil.BuildInitMP4())
	f.Add(fmp4testutil.BuildSegment(fmp4testutil.BuildVideoSample(true), true))
	f.Add(fmp4testutil.BuildHEVCInitMP4("hvc1"))
	f.Add(fmp4testutil.BuildSegmentWithFlags(fmp4testutil.BuildHEVCVideoSample(fmp4testutil.HEVCNALCRA), 0, true))

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _, _ = parseVideoTrackConfig(data)
		_, _ = boxes.ChildBoxes(data, 0, len(data))
		_, _ = validateSegmentVideoTrack(data, 1, videoSampleFormat{nalLengthSize: 4})
		_, _ = validateSegmentVideoTrack(data, 1, videoSampleFormat{nalLengthSize: 4, hevc: true})
	})
}

func TestValidateDolbyInit(t *testing.T) {
	const codec = helpers.HLSAudioCodecEAC3
	valid := fmp4testutil.BuildInitMP4WithAudio(codec)
	replace := func(from, to string) []byte { return bytes.Replace(valid, []byte(from), []byte(to), 1) }
	for _, tc := range []struct {
		name  string
		init  []byte
		valid bool
	}{
		{"valid", valid, true},
		{"wrong codec", fmp4testutil.BuildInitMP4WithAudio(helpers.HLSAudioCodecAC3), false},
		{"missing mvex", replace("mvex", "free"), false},
		{"wrong handler", replace("soun", "vide"), false},
		{"wrong entry", replace("ec-3", "ac-3"), false},
		{"decoy", append(replace("dec3", "free"), fmp4testutil.Box("dec3", make([]byte, 5))...), false},
		{"truncated", valid[:len(valid)-1], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			must.NoErr(t, fmp4testutil.WriteFragmentFiles(dir, tc.init))
			err := ValidateDolbyInit(dir, codec)
			if (err == nil) != tc.valid {
				t.Fatalf("ValidateDolbyInit returned %v, want valid=%v", err, tc.valid)
			}
		})
	}
}

func TestValidateDolbyDescriptionRejectsShortConfig(t *testing.T) {
	for _, tc := range []struct {
		codec         helpers.HLSAudioCodec
		entry, config string
		size          int
	}{
		{helpers.HLSAudioCodecAC3, "ac-3", "dac3", 2},
		{helpers.HLSAudioCodecEAC3, "ec-3", "dec3", 4},
	} {
		t.Run(tc.config, func(t *testing.T) {
			config := fmp4testutil.Box(tc.config, make([]byte, tc.size))
			entry := fmp4testutil.Box(tc.entry, make([]byte, 28), config)
			stsd := fmp4testutil.Box("stsd", fmp4testutil.FullBoxPayload(0, fmp4testutil.U32(1)), entry)
			box, err := boxes.ReadBox(stsd, 0, len(stsd))
			must.NoErr(t, err)
			err = validateDolbyDescription(stsd, box, tc.codec)
			if err == nil || !strings.Contains(err.Error(), "short "+tc.config) {
				t.Fatalf("expected short config error, got %v", err)
			}
		})
	}
}
