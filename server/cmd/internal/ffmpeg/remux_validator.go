package ffmpeg

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/isobmff"
)

// A segment the muxer wrote without a fragment. A stream it had no packet for
// when the segment closed does this, late audio among them, so it does not
// show the video unsafe to copy.
var ErrRemuxSegmentWithoutFragment = errors.New("missing moof box")

type RemuxValidationSummary struct {
	CheckedSegments    int
	CheckedSyncSamples int
}

type trackFragment struct {
	TrackID        uint32
	BaseDataOffset *int64
	DefaultSize    *uint32
	DefaultFlags   *uint32
	Runs           []trackRun
}

type trackRun struct {
	DataOffset *int32
	Samples    []fragmentSample
}

type fragmentSample struct {
	Size  uint32
	Flags uint32
}

const visualSampleEntryHeaderSize = 78

// boxes reads FFmpeg's output strictly.
var boxes isobmff.Reader

type videoSampleFormat struct {
	nalLengthSize int
	hevc          bool
}

// HEVC accepts any IRAP picture (IDR, CRA, BLA) since Blu-ray streams start most
// GOPs with a CRA.
func ValidateRemuxSafety(outDir string, segmentCount int) (RemuxValidationSummary, error) {
	if segmentCount <= 0 {
		return RemuxValidationSummary{}, fmt.Errorf("segmentCount must be positive")
	}

	initPath := filepath.Join(outDir, helpers.HLS_INIT_FILENAME)
	initData, err := os.ReadFile(initPath)
	if err != nil {
		return RemuxValidationSummary{}, fmt.Errorf("read init segment: %w", err)
	}

	videoTrackID, format, err := parseVideoTrackConfig(initData)
	if err != nil {
		return RemuxValidationSummary{}, err
	}

	summary := RemuxValidationSummary{}
	for i := 0; i < segmentCount; i++ {
		name := fmt.Sprintf("%s%d%s", helpers.HLS_SEGMENT_FILENAME_PREFIX, i, helpers.HLS_SEGMENT_FILENAME_SUFFIX)
		segmentData, readErr := os.ReadFile(filepath.Join(outDir, name))
		if readErr != nil {
			return summary, fmt.Errorf("read segment %d: %w", i, readErr)
		}

		syncSamples, inspectErr := validateSegmentVideoTrack(segmentData, videoTrackID, format)
		if inspectErr != nil {
			return summary, fmt.Errorf("validate segment %d: %w", i, inspectErr)
		}

		summary.CheckedSegments++
		summary.CheckedSyncSamples += syncSamples
		if syncSamples == 0 {
			return summary, fmt.Errorf("validate segment %d: no sync samples found", i)
		}
	}
	return summary, nil
}

func parseVideoTrackConfig(data []byte) (uint32, videoSampleFormat, error) {
	moov, ok, err := boxes.FindChild(data, 0, len(data), "moov")
	if err != nil {
		return 0, videoSampleFormat{}, err
	}
	if !ok {
		return 0, videoSampleFormat{}, fmt.Errorf("missing moov box")
	}

	traks, err := boxes.ChildBoxes(data, moov.PayloadStart, moov.End)
	if err != nil {
		return 0, videoSampleFormat{}, err
	}

	for _, trak := range traks {
		if trak.Type != "trak" {
			continue
		}

		trackID, handlerType, parseErr := parseTrackHeader(data, trak)
		if parseErr != nil {
			return 0, videoSampleFormat{}, parseErr
		}
		if handlerType != "vide" {
			continue
		}

		config, found, findErr := findVideoConfigBox(data, trak)
		if findErr != nil {
			return 0, videoSampleFormat{}, findErr
		}
		if !found {
			return 0, videoSampleFormat{}, fmt.Errorf("missing avcC or hvcC box for video track")
		}

		payload := data[config.PayloadStart:config.End]
		isHEVC := config.Type == "hvcC"
		lengthSizeOffset := 4
		if isHEVC {
			lengthSizeOffset = 21
		}
		if len(payload) <= lengthSizeOffset {
			return 0, videoSampleFormat{}, fmt.Errorf("invalid %s payload", config.Type)
		}

		format := videoSampleFormat{
			nalLengthSize: int(payload[lengthSizeOffset]&0x03) + 1,
			hevc:          isHEVC,
		}
		return trackID, format, nil
	}
	return 0, videoSampleFormat{}, fmt.Errorf("missing video track")
}

func parseTrackHeader(data []byte, trak isobmff.Box) (uint32, string, error) {
	children, err := boxes.ChildBoxes(data, trak.PayloadStart, trak.End)
	if err != nil {
		return 0, "", err
	}

	var trackID uint32
	var haveTrackID bool
	var handlerType string

	for _, child := range children {
		switch child.Type {
		case "tkhd":
			parsedTrackID, parseErr := parseTrackID(data, child)
			if parseErr != nil {
				return 0, "", parseErr
			}
			trackID = parsedTrackID
			haveTrackID = true
		case "mdia":
			parsedHandlerType, parseErr := parseHandlerType(data, child)
			if parseErr != nil {
				return 0, "", parseErr
			}
			handlerType = parsedHandlerType
		}
	}

	if !haveTrackID {
		return 0, "", fmt.Errorf("missing tkhd box")
	}
	if handlerType == "" {
		return 0, "", fmt.Errorf("missing hdlr box")
	}
	return trackID, handlerType, nil
}

func parseTrackID(data []byte, tkhd isobmff.Box) (uint32, error) {
	payload := data[tkhd.PayloadStart:tkhd.End]
	if len(payload) < 20 {
		return 0, fmt.Errorf("invalid tkhd payload")
	}

	version := payload[0]
	var trackIDOffset int
	if version == 1 {
		trackIDOffset = 20
	} else {
		trackIDOffset = 12
	}
	if len(payload) < trackIDOffset+4 {
		return 0, fmt.Errorf("invalid tkhd payload")
	}
	return binary.BigEndian.Uint32(payload[trackIDOffset : trackIDOffset+4]), nil
}

func parseHandlerType(data []byte, mdia isobmff.Box) (string, error) {
	hdlr, ok, err := boxes.FindChild(data, mdia.PayloadStart, mdia.End, "hdlr")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("missing hdlr box")
	}

	payload := data[hdlr.PayloadStart:hdlr.End]
	if len(payload) < 12 {
		return "", fmt.Errorf("invalid hdlr payload")
	}
	return string(payload[8:12]), nil
}

// ValidateDolbyInit checks the selected track in each new output, even when
// the source's video already has a safe remux verdict.
func ValidateDolbyInit(outDir string, codec helpers.HLSAudioCodec) error {
	data, err := os.ReadFile(filepath.Join(outDir, helpers.HLS_INIT_FILENAME))
	if err != nil {
		return err
	}
	moov, ok, err := boxes.FindChild(data, 0, len(data), "moov")
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("missing moov box")
	}
	_, ok, err = boxes.FindChild(data, moov.PayloadStart, moov.End, "mvex")
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("missing mvex box")
	}
	children, err := boxes.ChildBoxes(data, moov.PayloadStart, moov.End)
	if err != nil {
		return err
	}
	for _, trak := range children {
		if trak.Type != "trak" {
			continue
		}
		_, handler, err := parseTrackHeader(data, trak)
		if err != nil {
			return err
		}
		if handler != "soun" {
			continue
		}
		stsd, err := trackSampleDescriptions(data, trak)
		if err != nil {
			return err
		}
		return validateDolbyDescription(data, stsd, codec)
	}
	return errors.New("missing audio track")
}

func validateDolbyDescription(data []byte, stsd isobmff.Box, codec helpers.HLSAudioCodec) error {
	entryType, configType, minSize := "ac-3", "dac3", 3
	switch codec {
	case helpers.HLSAudioCodecEAC3:
		entryType, configType, minSize = "ec-3", "dec3", 5
	case helpers.HLSAudioCodecAC3:
	default:
		return fmt.Errorf("unexpected Dolby codec %q", codec)
	}
	// FFmpeg writes a single version-zero AudioSampleEntry.
	const audioHeader = 28
	payload := data[stsd.PayloadStart:stsd.End]
	if len(payload) < 8 || binary.BigEndian.Uint32(payload[4:8]) != 1 {
		return errors.New("invalid audio stsd")
	}
	entry, err := boxes.ReadBox(data, stsd.PayloadStart+8, stsd.End)
	if err != nil {
		return err
	}
	if entry.Type != entryType || entry.End != stsd.End || entry.End-entry.PayloadStart < audioHeader {
		return fmt.Errorf("invalid %s sample entry", entryType)
	}
	config, ok, err := boxes.FindChild(data, entry.PayloadStart+audioHeader, entry.End, configType)
	if err != nil {
		return err
	}
	if !ok || config.End-config.PayloadStart < minSize {
		return fmt.Errorf("missing or short %s box", configType)
	}
	return nil
}

func trackSampleDescriptions(data []byte, parent isobmff.Box) (isobmff.Box, error) {
	for _, name := range []string{"mdia", "minf", "stbl", "stsd"} {
		child, ok, err := boxes.FindChild(data, parent.PayloadStart, parent.End, name)
		if err != nil {
			return isobmff.Box{}, err
		}
		if !ok {
			return isobmff.Box{}, fmt.Errorf("missing %s box", name)
		}
		parent = child
	}
	return parent, nil
}

func findVideoConfigBox(data []byte, trak isobmff.Box) (isobmff.Box, bool, error) {
	stsd, err := trackSampleDescriptions(data, trak)
	if err != nil {
		return isobmff.Box{}, false, err
	}
	return findVideoConfigInSampleDescriptions(data, stsd)
}

var videoConfigBoxBySampleEntry = map[string]string{
	"avc1": "avcC",
	"avc3": "avcC",
	"hvc1": "hvcC",
	"hev1": "hvcC",
}

func findVideoConfigInSampleDescriptions(data []byte, stsd isobmff.Box) (isobmff.Box, bool, error) {
	payload := data[stsd.PayloadStart:stsd.End]
	if len(payload) < 8 {
		return isobmff.Box{}, false, fmt.Errorf("invalid stsd payload")
	}

	entryCount := int(binary.BigEndian.Uint32(payload[4:8]))
	offset := stsd.PayloadStart + 8
	maximumEntries := (stsd.End - offset) / 8
	if entryCount > maximumEntries {
		return isobmff.Box{}, false, fmt.Errorf("invalid stsd entry count")
	}

	for i := 0; i < entryCount; i++ {
		entry, err := boxes.ReadBox(data, offset, stsd.End)
		if err != nil {
			return isobmff.Box{}, false, err
		}

		configType, isVideoEntry := videoConfigBoxBySampleEntry[entry.Type]
		if isVideoEntry {
			childStart := entry.PayloadStart + visualSampleEntryHeaderSize
			if childStart > entry.End {
				return isobmff.Box{}, false, fmt.Errorf("invalid %s sample entry", entry.Type)
			}

			config, ok, findErr := boxes.FindChild(data, childStart, entry.End, configType)
			if findErr != nil {
				return isobmff.Box{}, false, findErr
			}
			if ok {
				return config, true, nil
			}
		}

		offset = entry.End
	}
	return isobmff.Box{}, false, nil
}

func validateSegmentVideoTrack(data []byte, videoTrackID uint32, format videoSampleFormat) (int, error) {
	topLevel, err := boxes.ChildBoxes(data, 0, len(data))
	if err != nil {
		return 0, err
	}

	var moof isobmff.Box
	moofFound := false
	var mdatRanges [][2]int64
	for _, box := range topLevel {
		switch box.Type {
		case "moof":
			if !moofFound {
				moof = box
				moofFound = true
			}
		case "mdat":
			mdatRanges = append(mdatRanges, [2]int64{int64(box.PayloadStart), int64(box.End)})
		}
	}
	if !moofFound {
		return 0, ErrRemuxSegmentWithoutFragment
	}
	if len(mdatRanges) == 0 {
		return 0, fmt.Errorf("missing mdat box")
	}

	fragments, err := parseTrackFragments(data, moof)
	if err != nil {
		return 0, err
	}

	for _, fragment := range fragments {
		if fragment.TrackID != videoTrackID {
			continue
		}

		baseOffset := int64(moof.Start)
		if fragment.BaseDataOffset != nil {
			baseOffset = *fragment.BaseDataOffset
		}

		var cursor int64
		cursorInitialized := false
		syncSamples := 0

		for _, run := range fragment.Runs {
			if run.DataOffset != nil {
				dataOffset := int64(*run.DataOffset)
				// baseOffset >= 0 (a moof start, or a tfhd offset parseTFHD bounds)
				// and dataOffset is an int32: only the positive side overflows.
				if dataOffset > 0 && baseOffset > math.MaxInt64-dataOffset {
					return 0, fmt.Errorf("sample data offset overflows")
				}
				cursor = baseOffset + dataOffset
				cursorInitialized = true
			} else if !cursorInitialized {
				return 0, fmt.Errorf("missing initial trun data offset")
			}

			for _, sample := range run.Samples {
				sampleSize := int64(sample.Size)
				if sampleSize == 0 {
					return 0, fmt.Errorf("invalid sample size %d", sample.Size)
				}
				segmentSize := int64(len(data))
				if cursor < 0 || cursor > segmentSize || sampleSize > segmentSize-cursor {
					return 0, fmt.Errorf("sample exceeds segment bounds")
				}
				sampleEnd := cursor + sampleSize
				if !sampleWithinMdat(cursor, sampleEnd, mdatRanges) {
					return 0, fmt.Errorf("sample outside mdat payload")
				}

				if isSyncSample(sample.Flags) {
					syncSamples++
					sampleData := data[int(cursor):int(sampleEnd)]
					var validateErr error
					if format.hevc {
						validateErr = validateHEVCSyncSample(sampleData, format.nalLengthSize)
					} else {
						validateErr = validateSyncSample(sampleData, format.nalLengthSize)
					}
					if validateErr != nil {
						return 0, validateErr
					}
				}

				cursor = sampleEnd
			}
		}
		return syncSamples, nil
	}
	return 0, fmt.Errorf("missing video traf for track %d", videoTrackID)
}

func sampleWithinMdat(start int64, end int64, mdatRanges [][2]int64) bool {
	for _, mdatRange := range mdatRanges {
		if start >= mdatRange[0] && end <= mdatRange[1] {
			return true
		}
	}
	return false
}

func parseTrackFragments(data []byte, moof isobmff.Box) ([]trackFragment, error) {
	children, err := boxes.ChildBoxes(data, moof.PayloadStart, moof.End)
	if err != nil {
		return nil, err
	}

	fragments := make([]trackFragment, 0, len(children))
	for _, child := range children {
		if child.Type != "traf" {
			continue
		}

		fragment, parseErr := parseTrackFragment(data, moof, child)
		if parseErr != nil {
			return nil, parseErr
		}
		fragments = append(fragments, fragment)
	}

	if len(fragments) == 0 {
		return nil, fmt.Errorf("missing traf boxes")
	}
	return fragments, nil
}

func parseTrackFragment(data []byte, moof isobmff.Box, traf isobmff.Box) (trackFragment, error) {
	children, err := boxes.ChildBoxes(data, traf.PayloadStart, traf.End)
	if err != nil {
		return trackFragment{}, err
	}

	fragment := trackFragment{}
	var trackIDSet bool

	for _, child := range children {
		switch child.Type {
		case "tfhd":
			parsed, parseErr := parseTFHD(data, moof, child)
			if parseErr != nil {
				return trackFragment{}, parseErr
			}
			fragment = parsed
			trackIDSet = true
		case "trun":
			run, parseErr := parseTRUN(data, child, fragment.DefaultSize, fragment.DefaultFlags)
			if parseErr != nil {
				return trackFragment{}, parseErr
			}
			fragment.Runs = append(fragment.Runs, run)
		}
	}

	if !trackIDSet {
		return trackFragment{}, fmt.Errorf("missing tfhd box")
	}
	if len(fragment.Runs) == 0 {
		return trackFragment{}, fmt.Errorf("missing trun box")
	}
	return fragment, nil
}

func parseTFHD(data []byte, moof isobmff.Box, tfhd isobmff.Box) (trackFragment, error) {
	payload := data[tfhd.PayloadStart:tfhd.End]
	if len(payload) < 8 {
		return trackFragment{}, fmt.Errorf("invalid tfhd payload")
	}

	flags := readFullBoxFlags(payload)
	offset := 4
	fragment := trackFragment{TrackID: binary.BigEndian.Uint32(payload[offset : offset+4])}
	offset += 4
	defaultBaseIsMoof := flags&0x020000 != 0

	if flags&0x000001 != 0 {
		if len(payload) < offset+8 {
			return trackFragment{}, fmt.Errorf("invalid tfhd base data offset")
		}
		baseDataOffsetValue := binary.BigEndian.Uint64(payload[offset : offset+8])
		if baseDataOffsetValue > math.MaxInt64 {
			return trackFragment{}, fmt.Errorf("invalid tfhd base data offset")
		}
		baseDataOffset := int64(baseDataOffsetValue)
		fragment.BaseDataOffset = &baseDataOffset
		offset += 8
	} else if defaultBaseIsMoof {
		moofStart := int64(moof.Start)
		fragment.BaseDataOffset = &moofStart
	}

	if flags&0x000002 != 0 {
		if len(payload) < offset+4 {
			return trackFragment{}, fmt.Errorf("invalid tfhd sample description index")
		}
		offset += 4
	}
	if flags&0x000008 != 0 {
		if len(payload) < offset+4 {
			return trackFragment{}, fmt.Errorf("invalid tfhd default sample duration")
		}
		offset += 4
	}
	if flags&0x000010 != 0 {
		if len(payload) < offset+4 {
			return trackFragment{}, fmt.Errorf("invalid tfhd default sample size")
		}
		defaultSize := binary.BigEndian.Uint32(payload[offset : offset+4])
		fragment.DefaultSize = &defaultSize
		offset += 4
	}
	if flags&0x000020 != 0 {
		if len(payload) < offset+4 {
			return trackFragment{}, fmt.Errorf("invalid tfhd default sample flags")
		}
		defaultFlags := binary.BigEndian.Uint32(payload[offset : offset+4])
		fragment.DefaultFlags = &defaultFlags
	}
	return fragment, nil
}

func parseTRUN(
	data []byte,
	trun isobmff.Box,
	defaultSampleSize *uint32,
	defaultSampleFlags *uint32,
) (trackRun, error) {
	payload := data[trun.PayloadStart:trun.End]
	if len(payload) < 8 {
		return trackRun{}, fmt.Errorf("invalid trun payload")
	}

	flags := readFullBoxFlags(payload)
	offset := 4
	sampleCountValue := binary.BigEndian.Uint32(payload[offset : offset+4])
	offset += 4

	run := trackRun{}
	if flags&0x000001 != 0 {
		if len(payload) < offset+4 {
			return trackRun{}, fmt.Errorf("invalid trun data offset")
		}
		dataOffset := int32(binary.BigEndian.Uint32(payload[offset : offset+4]))
		run.DataOffset = &dataOffset
		offset += 4
	}

	var firstSampleFlags *uint32
	if flags&0x000004 != 0 {
		if len(payload) < offset+4 {
			return trackRun{}, fmt.Errorf("invalid trun first sample flags")
		}
		value := binary.BigEndian.Uint32(payload[offset : offset+4])
		firstSampleFlags = &value
		offset += 4
	}

	sampleCount := uint64(sampleCountValue)
	if sampleCount > uint64(len(data)) {
		return trackRun{}, fmt.Errorf("invalid trun sample count %d", sampleCountValue)
	}

	perSampleFields := []struct {
		flag uint32
		name string
	}{
		{flag: 0x000100, name: "duration"},
		{flag: 0x000200, name: "size"},
		{flag: 0x000400, name: "flags"},
		{flag: 0x000800, name: "composition time offset"},
	}
	perSampleBytes := uint64(0)
	for _, field := range perSampleFields {
		if flags&field.flag != 0 {
			perSampleBytes += 4
		}
	}
	requiredBytes := sampleCount * perSampleBytes
	remainingBytes := uint64(len(payload) - offset)
	if requiredBytes > remainingBytes {
		position := remainingBytes % perSampleBytes
		for _, field := range perSampleFields {
			if flags&field.flag == 0 {
				continue
			}
			if position < 4 {
				return trackRun{}, fmt.Errorf("invalid trun sample %s", field.name)
			}
			position -= 4
		}
		return trackRun{}, fmt.Errorf("invalid trun sample fields")
	}

	hasSampleSizes := flags&0x000200 != 0
	if !hasSampleSizes && defaultSampleSize == nil && sampleCount > 0 {
		return trackRun{}, fmt.Errorf("missing sample size")
	}
	hasSampleFlags := flags&0x000400 != 0
	needsDefaultFlags := sampleCount > 1 || (sampleCount == 1 && firstSampleFlags == nil)
	if !hasSampleFlags && needsDefaultFlags && defaultSampleFlags == nil {
		return trackRun{}, fmt.Errorf("missing sample flags")
	}

	run.Samples = make([]fragmentSample, 0, int(sampleCountValue))

	for i := uint32(0); i < sampleCountValue; i++ {
		var sampleSize *uint32
		var sampleFlags *uint32

		if flags&0x000100 != 0 {
			if len(payload) < offset+4 {
				return trackRun{}, fmt.Errorf("invalid trun sample duration")
			}
			offset += 4
		}
		if flags&0x000200 != 0 {
			if len(payload) < offset+4 {
				return trackRun{}, fmt.Errorf("invalid trun sample size")
			}
			value := binary.BigEndian.Uint32(payload[offset : offset+4])
			sampleSize = &value
			offset += 4
		}
		if flags&0x000400 != 0 {
			if len(payload) < offset+4 {
				return trackRun{}, fmt.Errorf("invalid trun sample flags")
			}
			value := binary.BigEndian.Uint32(payload[offset : offset+4])
			sampleFlags = &value
			offset += 4
		}
		if flags&0x000800 != 0 {
			if len(payload) < offset+4 {
				return trackRun{}, fmt.Errorf("invalid trun sample composition time offset")
			}
			offset += 4
		}

		resolvedSize := sampleSize
		if resolvedSize == nil {
			resolvedSize = defaultSampleSize
		}
		if resolvedSize == nil {
			return trackRun{}, fmt.Errorf("missing sample size")
		}

		resolvedFlags := sampleFlags
		if resolvedFlags == nil {
			if i == 0 && firstSampleFlags != nil {
				resolvedFlags = firstSampleFlags
			} else {
				resolvedFlags = defaultSampleFlags
			}
		}
		if resolvedFlags == nil {
			return trackRun{}, fmt.Errorf("missing sample flags")
		}

		run.Samples = append(run.Samples, fragmentSample{
			Size:  *resolvedSize,
			Flags: *resolvedFlags,
		})
	}
	return run, nil
}

func validateSyncSample(sample []byte, nalLengthSize int) error {
	nalType, err := firstVCLNALType(sample, nalLengthSize, false)
	if err != nil {
		return err
	}
	if nalType != 5 {
		return fmt.Errorf("sync sample starts with non-IDR VCL NAL type %d", nalType)
	}
	return nil
}

// A CRA's RASL leading pictures reference the previous GOP; decoders drop them
// when playback starts at the CRA, as HEVC requires.
func validateHEVCSyncSample(sample []byte, nalLengthSize int) error {
	nalType, err := firstVCLNALType(sample, nalLengthSize, true)
	if err != nil {
		return err
	}
	isIRAP := nalType >= 16 && nalType <= 21
	if !isIRAP {
		return fmt.Errorf("sync sample starts with non-IRAP VCL NAL type %d", nalType)
	}
	return nil
}

func firstVCLNALType(sample []byte, nalLengthSize int, hevc bool) (byte, error) {
	// Kept because the loop would read past the sample otherwise.
	if nalLengthSize < 1 || nalLengthSize > 4 {
		return 0, fmt.Errorf("invalid NAL length size %d", nalLengthSize)
	}

	headerSize := uint32(1)
	if hevc {
		headerSize = 2
	}

	offset := 0
	for offset+nalLengthSize <= len(sample) {
		nalSize := readNALUnitSize(sample[offset:offset+nalLengthSize], nalLengthSize)
		offset += nalLengthSize
		if nalSize < headerSize || uint64(nalSize) > uint64(len(sample)-offset) {
			return 0, fmt.Errorf("invalid NAL unit size")
		}

		if hevc {
			nalType := (sample[offset] >> 1) & 0x3f
			if nalType <= 31 {
				return nalType, nil
			}
		} else {
			nalType := sample[offset] & 0x1f
			if nalType >= 1 && nalType <= 5 {
				return nalType, nil
			}
		}

		offset += int(nalSize)
	}
	return 0, fmt.Errorf("sync sample does not contain a VCL NAL")
}

func readNALUnitSize(data []byte, nalLengthSize int) uint32 {
	switch nalLengthSize {
	case 1:
		return uint32(data[0])
	case 2:
		return uint32(binary.BigEndian.Uint16(data))
	case 3:
		return uint32(data[0])<<16 | uint32(data[1])<<8 | uint32(data[2])
	default:
		return binary.BigEndian.Uint32(data)
	}
}

func isSyncSample(flags uint32) bool {
	return flags&0x00010000 == 0
}

func readFullBoxFlags(payload []byte) uint32 {
	return uint32(payload[1])<<16 | uint32(payload[2])<<8 | uint32(payload[3])
}
