package ffprobe

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/must"
)

func TestRunMetadataRejectsEmptyPath(t *testing.T) {
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{})}

	_, err := probe.GetMetadata(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "file path is required") {
		t.Fatalf("GetMetadata(\"\") error = %v, want missing file path error", err)
	}

	_, err = probe.GetAudioMetadata(context.Background(), "   ")
	if err == nil || !strings.Contains(err.Error(), "file path is required") {
		t.Fatalf("GetAudioMetadata(blank) error = %v, want missing file path error", err)
	}
}

func TestRunMetadataValidJSON(t *testing.T) {
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{
		Stdout: `{"streams":[{"index":1,"codec_name":"aac","codec_type":"audio","sample_rate":"44100"}],"format":{"duration":"12.34","tags":{"title":"Song Title"}},"chapters":[]}`,
	})}

	result, err := probe.GetMetadata(context.Background(), "/tmp/song.mp3")
	must.NoErr(t, err, "GetMetadata failed")

	if len(result.Streams) != 1 {
		t.Fatalf("len(Streams) = %d, want 1", len(result.Streams))
	}
	if result.Streams[0].CodecName != "aac" {
		t.Fatalf("CodecName = %q, want %q", result.Streams[0].CodecName, "aac")
	}
	if result.Streams[0].CodecType != "audio" {
		t.Fatalf("CodecType = %q, want %q", result.Streams[0].CodecType, "audio")
	}
	if result.Format.Tags.Title != "Song Title" {
		t.Fatalf("Format.Tags.Title = %q, want %q", result.Format.Tags.Title, "Song Title")
	}
}

func TestRunMetadataInvalidJSONIncludesFilePath(t *testing.T) {
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{
		Stdout: `{invalid json`,
	})}

	_, err := probe.GetMetadata(context.Background(), "/tmp/bad.mp3")
	if err == nil {
		t.Fatal("Expected parse error")
	}

	errText := err.Error()
	if !strings.Contains(errText, "failed to parse ffprobe output for /tmp/bad.mp3") {
		t.Fatalf("error = %q, want parse error with file path", errText)
	}
}

func TestRunMetadataNonzeroExitSurfacesTrimmedStderr(t *testing.T) {
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{
		Stderr:   "  fake stderr  ",
		ExitCode: 2,
	})}

	_, err := probe.GetMetadata(context.Background(), "/tmp/fail.mp3")
	if err == nil {
		t.Fatal("Expected ffprobe failure")
	}

	errText := err.Error()
	if !strings.Contains(errText, "ffprobe failed for /tmp/fail.mp3") {
		t.Fatalf("error = %q, want ffprobe failure with file path", errText)
	}
	if !strings.Contains(errText, "fake stderr") {
		t.Fatalf("error = %q, want stderr", errText)
	}
	if strings.Contains(errText, "  fake stderr  ") {
		t.Fatalf("error = %q, want trimmed stderr", errText)
	}
}

func TestRunMetadataNonzeroExitWithoutStderr(t *testing.T) {
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{
		ExitCode: 2,
	})}

	_, err := probe.GetMetadata(context.Background(), "/tmp/fail.mp3")
	if err == nil {
		t.Fatal("Expected ffprobe failure")
	}

	errText := err.Error()
	if !strings.Contains(errText, "ffprobe failed for /tmp/fail.mp3") {
		t.Fatalf("error = %q, want ffprobe failure with file path", errText)
	}
	if !strings.Contains(errText, "exit status 2") {
		t.Fatalf("error = %q, want the exit status", errText)
	}
}

func TestRunMetadataEmptyStreamsRejected(t *testing.T) {
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{
		Stdout: `{"streams":[],"format":{},"chapters":[]}`,
	})}

	_, err := probe.GetMetadata(context.Background(), "/tmp/empty.mp3")
	if err == nil {
		t.Fatal("Expected empty streams error")
	}

	if !strings.Contains(err.Error(), "no streams found in /tmp/empty.mp3") {
		t.Fatalf("error = %q, want no streams error with file path", err.Error())
	}
}

func TestRunMetadataHonorsCallerCancellation(t *testing.T) {
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{})}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := probe.GetMetadata(ctx, "/tmp/movie.mkv")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if strings.Contains(err.Error(), "timed out") {
		t.Fatalf("a canceled scan must not be reported as a timeout: %v", err)
	}
}

func TestGetAudioMetadataRequestsScannerFields(t *testing.T) {
	argsLog := filepath.Join(t.TempDir(), "args.log")
	probe := &ffprobe{bin: fakebin.WriteSpec(t, "ffprobe", fakebin.Spec{
		Stdout:  `{"streams":[{"codec_name":"aac","codec_type":"audio","channels":2}],"format":{"duration":"12.34","bit_rate":"256000","tags":{"title":"Song Title"}}}`,
		ArgsLog: argsLog,
	})}

	_, err := probe.GetAudioMetadata(context.Background(), "/tmp/song.mp3")
	must.NoErr(t, err, "GetAudioMetadata failed")

	args := fakebin.ReadLog(t, argsLog)
	requireArgumentValue(t, args, "-print_format", "json")
	requireArgumentValue(t, args, "-show_entries",
		"format=duration,bit_rate:format_tags:stream=index,codec_name,codec_type,profile,channels,channel_layout:stream_disposition=attached_pic:stream_tags")
	if args[len(args)-1] != "/tmp/song.mp3" {
		t.Fatalf("last argument = %q, want the probed file path", args[len(args)-1])
	}
}

func TestFormatTagsUnmarshalAliases(t *testing.T) {
	var tags FormatTags
	err := json.Unmarshal([]byte(`{
		"title": "Song Title",
		"albumartist": "Album Artist",
		"tracknumber": "2/10",
		"discnumber": "1/2",
		"titlesort": "Song Title Sort",
		"albumsort": "Album Sort",
		"artistsort": "Artist Sort"
	}`), &tags)
	must.NoErr(t, err, "Unmarshal failed")

	if tags.Title != "Song Title" {
		t.Fatalf("Title = %q, want %q", tags.Title, "Song Title")
	}
	if tags.AlbumArtist != "Album Artist" {
		t.Fatalf("AlbumArtist = %q, want %q", tags.AlbumArtist, "Album Artist")
	}
	if tags.Track != "2/10" {
		t.Fatalf("Track = %q, want %q", tags.Track, "2/10")
	}
	if tags.Disc != "1/2" {
		t.Fatalf("Disc = %q, want %q", tags.Disc, "1/2")
	}
	if tags.SortName != "Song Title Sort" {
		t.Fatalf("SortName = %q, want %q", tags.SortName, "Song Title Sort")
	}
	if tags.SortAlbum != "Album Sort" {
		t.Fatalf("SortAlbum = %q, want %q", tags.SortAlbum, "Album Sort")
	}
	if tags.SortArtist != "Artist Sort" {
		t.Fatalf("SortArtist = %q, want %q", tags.SortArtist, "Artist Sort")
	}
}

func TestFormatTagsAliasPrecedence(t *testing.T) {
	var tags FormatTags
	err := json.Unmarshal([]byte(`{
		"track": "3",
		"tracknumber": "9",
		"disc": "1",
		"discnumber": "5",
		"date": "2001",
		"year": "1999",
		"sortname": "Canonical Sort",
		"titlesort": "Alias Sort"
	}`), &tags)
	must.NoErr(t, err, "Unmarshal failed")

	if tags.Track != "3" {
		t.Fatalf("Track = %q, want canonical %q over alias", tags.Track, "3")
	}
	if tags.Disc != "1" {
		t.Fatalf("Disc = %q, want canonical %q over alias", tags.Disc, "1")
	}
	if tags.Date != "2001" {
		t.Fatalf("Date = %q, want canonical %q over alias", tags.Date, "2001")
	}
	if tags.SortName != "Canonical Sort" {
		t.Fatalf("SortName = %q, want canonical %q over alias", tags.SortName, "Canonical Sort")
	}
}

func TestStreamTagsUnmarshalNormalizesKeys(t *testing.T) {
	cases := []struct {
		name         string
		payload      string
		wantTitle    string
		wantLanguage string
	}{
		{
			name:         "uppercase matroska keys",
			payload:      `{"TITLE": "Director Commentary", "LANGUAGE": "eng"}`,
			wantTitle:    "Director Commentary",
			wantLanguage: "eng",
		},
		{
			name:         "lang alias and padded values",
			payload:      `{"lang": "  fra  ", "title": "  Main  "}`,
			wantTitle:    "Main",
			wantLanguage: "fra",
		},
		{
			name:         "empty values ignored",
			payload:      `{"title": "", "language": ""}`,
			wantTitle:    "",
			wantLanguage: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tags StreamTags
			err := json.Unmarshal([]byte(tc.payload), &tags)
			must.NoErr(t, err, "Unmarshal failed")
			if tags.Title != tc.wantTitle {
				t.Errorf("Title = %q, want %q", tags.Title, tc.wantTitle)
			}
			if tags.Language != tc.wantLanguage {
				t.Errorf("Language = %q, want %q", tags.Language, tc.wantLanguage)
			}
		})
	}
}

func TestStreamRotationFromSideDataList(t *testing.T) {
	cases := []struct {
		name       string
		payload    string
		wantDeg    int64
		wantMatrix bool
	}{
		{
			// Trimmed from what the bundled ffprobe (8.1.2-Jellyfin) prints
			// for an mp4 written with -display_rotation 90: one displaymatrix
			// row kept as deliberately unparsed noise, other stream fields
			// dropped.
			name:       "display matrix rotation",
			payload:    `{"field_order": "progressive", "side_data_list": [{"side_data_type": "Display Matrix", "displaymatrix": "\n00000000:            0      -65536           0\n", "rotation": 90}]}`,
			wantDeg:    90,
			wantMatrix: true,
		},
		{
			name:       "explicit zero-degree matrix",
			payload:    `{"side_data_list": [{"side_data_type": "Display Matrix", "rotation": 0}]}`,
			wantMatrix: true,
		},
		{
			name:    "no side data",
			payload: `{"field_order": "tb"}`,
		},
		{
			name:    "other side data types are not a matrix",
			payload: `{"side_data_list": [{"side_data_type": "H.26[45] User Data Unregistered SEI message"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stream Stream
			err := json.Unmarshal([]byte(tc.payload), &stream)
			must.NoErr(t, err, "Unmarshal failed")
			deg, hasMatrix := stream.Rotation()
			if deg != tc.wantDeg || hasMatrix != tc.wantMatrix {
				t.Errorf("Rotation() = (%d, %v), want (%d, %v)", deg, hasMatrix, tc.wantDeg, tc.wantMatrix)
			}
		})
	}
}

func TestStreamDolbyVisionFromSideDataList(t *testing.T) {
	cases := []struct {
		name              string
		payload           string
		wantProfile       int64
		wantCompatibility int64
		wantRecord        bool
	}{
		{
			// What the pinned ffprobe (8.1.4-Igloo) prints for a profile 7
			// Blu-ray remux.
			name:              "profile 7 record",
			payload:           `{"side_data_list": [{"side_data_type": "DOVI configuration record", "dv_version_major": 1, "dv_version_minor": 0, "dv_profile": 7, "dv_level": 6, "rpu_present_flag": 1, "el_present_flag": 1, "bl_present_flag": 1, "dv_bl_signal_compatibility_id": 6, "dv_md_compression": "none"}]}`,
			wantProfile:       7,
			wantCompatibility: 6,
			wantRecord:        true,
		},
		{
			// Profile 5 really reports compatibility id 0, which must stay
			// distinguishable from no record.
			name:        "profile 5 record",
			payload:     `{"side_data_list": [{"side_data_type": "Display Matrix", "rotation": 0}, {"side_data_type": "DOVI configuration record", "dv_profile": 5, "dv_bl_signal_compatibility_id": 0}]}`,
			wantProfile: 5,
			wantRecord:  true,
		},
		{
			name:    "no record",
			payload: `{"side_data_list": [{"side_data_type": "Display Matrix", "rotation": 90}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stream Stream
			err := json.Unmarshal([]byte(tc.payload), &stream)
			must.NoErr(t, err, "Unmarshal failed")
			profile, compatibility, hasRecord := stream.DolbyVision()
			if profile != tc.wantProfile || compatibility != tc.wantCompatibility || hasRecord != tc.wantRecord {
				t.Errorf("DolbyVision() = (%d, %d, %v), want (%d, %d, %v)", profile, compatibility, hasRecord, tc.wantProfile, tc.wantCompatibility, tc.wantRecord)
			}
		})
	}
}

func TestTagAliasSelectionIsDeterministic(t *testing.T) {
	cases := []struct {
		input string
		want  FormatTags
	}{
		{`"sort_artist":"canonical","SORT_ARTIST":"case","sortartist":"equivalent","artistsort":"alias","track":"1","TRACK":"2","tracknumber":"3"`, FormatTags{SortArtist: "canonical", Track: "1"}},
		{`"sort_artist":" ","SORT_ARTIST":"case","sortartist":"equivalent","artistsort":"alias","track":42,"TRACK":"2","tracknumber":"3"`, FormatTags{SortArtist: "case", Track: "2"}},
		{`"sort-artist":"dash","sort artist":"space","sortartist":"compact","artistsort":"alias","track":null,"tracknumber":"3"`, FormatTags{SortArtist: "space", Track: "3"}},
		{`"TITLE":"upper","Title":"mixed","LANGUAGE":"eng","lang":"spa","album_artist":"canonical","albumartist":"compact"`, FormatTags{Title: "upper", Language: "eng", AlbumArtist: "canonical"}},
		{`"language":false,"LANGUAGE":" ","lang":"zxx"`, FormatTags{Language: "zxx"}},
	}
	for _, tc := range cases {
		// Reverse JSON field order as well as exercising randomized map iteration.
		fields := strings.Split(tc.input, ",")
		for reverse := 0; reverse < 2; reverse++ {
			for i := 0; i < 200; i++ {
				input := []byte("{" + strings.Join(fields, ",") + "}")
				var tags FormatTags
				err := json.Unmarshal(input, &tags)
				if err != nil || tags != tc.want {
					t.Fatalf("%s: got %+v, want %+v: %v", input, tags, tc.want, err)
				}
				var stream StreamTags
				err = json.Unmarshal(input, &stream)
				if err != nil || stream.Title != tc.want.Title || stream.Language != tc.want.Language {
					t.Fatalf("stream %s: %+v: %v", input, stream, err)
				}
			}
			for i, j := 0, len(fields)-1; i < j; i, j = i+1, j-1 {
				fields[i], fields[j] = fields[j], fields[i]
			}
		}
	}
}

// Each container spells the music keys its own way; ffprobe passes Vorbis
// comments through, maps a few ID3 frames (TPUB to publisher, TCMP to
// compilation), leaves others under their frame id (TSRC) and names TXXX and
// MP4 freeform tags by their description.
func TestFormatTagsReadMusicFieldsInEachContainerSpelling(t *testing.T) {
	const release = "03271bb1-a396-4038-a068-b7d5945c2c37"
	const group = "a8d9bd8d-1b0b-3e3d-9c4c-3c8e3d0a7e11"
	const artist = "cc197bad-dc9c-440d-a5b5-d52ba2e14234"
	const recording = "6f7a3c0e-2d4b-4f0a-9a43-2f6c1b8e5d21"
	want := FormatTags{
		Compilation: "1", TrackTotal: "10", ISRC: "GBAYE0000351", Label: "Parlophone",
		Artists: "Coldplay;Guest", MusicBrainzReleaseID: release, MusicBrainzReleaseGroupID: group,
		MusicBrainzArtistID: artist, MusicBrainzAlbumArtistID: artist, MusicBrainzRecordingID: recording,
	}
	cases := []struct {
		name    string
		payload string
		want    FormatTags
	}{
		{
			name: "vorbis comments",
			payload: `{"COMPILATION":"1","TRACKTOTAL":"10","DISCTOTAL":"2","ISRC":"GBAYE0000351","LABEL":"Parlophone",
				"ARTISTS":"Coldplay;Guest","MUSICBRAINZ_ALBUMID":"` + release + `","MUSICBRAINZ_RELEASEGROUPID":"` + group + `",
				"MUSICBRAINZ_ARTISTID":"` + artist + `","MUSICBRAINZ_ALBUMARTISTID":"` + artist + `","MUSICBRAINZ_TRACKID":"` + recording + `"}`,
			want: want,
		},
		{
			name: "id3 frames and mp4 freeform descriptions",
			payload: `{"compilation":"1","totaltracks":"10","totaldiscs":"2","TSRC":"GBAYE0000351","publisher":"Parlophone",
				"ARTISTS":"Coldplay;Guest","MusicBrainz Album Id":"` + release + `","MusicBrainz Release Group Id":"` + group + `",
				"MusicBrainz Artist Id":"` + artist + `","MusicBrainz Album Artist Id":"` + artist + `","MusicBrainz Track Id":"` + recording + `"}`,
			want: want,
		},
		{
			name:    "vorbis organization stands in for label",
			payload: `{"ORGANIZATION":"Parlophone"}`,
			want:    FormatTags{Label: "Parlophone"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tags FormatTags
			err := json.Unmarshal([]byte(tc.payload), &tags)
			must.NoErr(t, err, "Unmarshal failed")
			if tags != tc.want {
				t.Errorf("tags = %+v, want %+v", tags, tc.want)
			}
		})
	}
}

func TestAudioTagsFillBlanksFromTheAudioStream(t *testing.T) {
	var result FfprobeResult
	// An Opus file: the container has no music tags, the audio stream has all
	// of them, and a picture stream before it carries only its own.
	err := json.Unmarshal([]byte(`{
		"format": {"duration": "3.0", "tags": {"title": "Container Title"}},
		"streams": [
			{"index": 0, "codec_type": "video", "tags": {"comment": "Cover (front)", "title": "Picture"}},
			{"index": 1, "codec_type": "audio", "codec_name": "opus", "tags": {
				"TITLE": "Stream Title", "ARTIST": "Stream Artist", "ALBUM": "Summer Hits 2010",
				"TRACKNUMBER": "2", "TRACKTOTAL": "3", "COMPILATION": "1"}}
		]}`), &result)
	must.NoErr(t, err, "Unmarshal failed")

	tags := result.AudioTags()
	if tags.Title != "Container Title" {
		t.Errorf("Title = %q, want the container's %q", tags.Title, "Container Title")
	}
	if tags.Artist != "Stream Artist" || tags.Album != "Summer Hits 2010" {
		t.Errorf("Artist, Album = %q, %q, want the audio stream's", tags.Artist, tags.Album)
	}
	if tags.Track != "2" || tags.TrackTotal != "3" || tags.Compilation != "1" {
		t.Errorf("Track, TrackTotal, Compilation = %q, %q, %q, want 2, 3, 1", tags.Track, tags.TrackTotal, tags.Compilation)
	}
	if result.Format.Tags.Artist != "" {
		t.Errorf("Format.Tags.Artist = %q, want the container's tags left as read", result.Format.Tags.Artist)
	}
}

func TestAudioTagsWithoutAnAudioStreamAreTheContainers(t *testing.T) {
	result := FfprobeResult{Format: Format{Tags: FormatTags{Album: "Only Album"}}}
	tags := result.AudioTags()
	if tags != result.Format.Tags {
		t.Errorf("AudioTags() = %+v, want the container's %+v", tags, result.Format.Tags)
	}
}

func TestStreamTagsUnmarshalPictureComment(t *testing.T) {
	var stream Stream
	err := json.Unmarshal([]byte(`{"index": 1, "codec_type": "video", "disposition": {"attached_pic": 1}, "tags": {"COMMENT": " Cover (front) "}}`), &stream)
	must.NoErr(t, err, "Unmarshal failed")
	if stream.Index != 1 || stream.Disposition.AttachedPic != 1 || stream.Tags.Comment != "Cover (front)" {
		t.Fatalf("stream = index %d, attached_pic %d, comment %q; want 1, 1, %q", stream.Index, stream.Disposition.AttachedPic, stream.Tags.Comment, "Cover (front)")
	}
}

// Shutdown cancels a probe that is running, which must end the process now and
// not at its own timeout.
func TestRunMetadataCanceledStopsTheProcess(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	probe := &ffprobe{bin: fakebin.Write(t, "ffprobe", ": > "+fakebin.Quote(started)+"\nexec sleep 30\n")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := probe.GetMetadata(ctx, "/tmp/film.mkv")
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := os.Stat(started)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the probe never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want it canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the probe outlived its context")
	}
}
