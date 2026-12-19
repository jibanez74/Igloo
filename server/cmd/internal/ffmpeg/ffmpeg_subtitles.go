package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Caps the stderr tail carried in a command error.
const stderrTailBytes = 4096

const subtitleStreamWaitDelay = 5 * time.Second

type SubtitleStreamParams struct {
	InputPath string
	// Absolute ffprobe index (-map 0:<index>), not a subtitle ordinal; a cached
	// track carries its one stream at 0.
	StreamIndex int64
	// A cached track's timestamps begin at its first cue, which an input -ss
	// would add to the seek, so it is read from the start and only the output
	// -ss drops earlier packets.
	FromCache       bool
	ConvertToSubRip bool
	StartSec        float64
}

type SubtitleExtractParams struct {
	SourcePath      string
	StreamIndex     int64
	ConvertToSubRip bool
	OutputPath      string
	// FFmpeg exits as if the track ended, so the caller must treat a file that
	// reached the cap as cut short.
	MaxBytes int64
}

// Call Wait only once Read has reached EOF or the stream's context has ended;
// it reports a failure with FFmpeg's stderr tail.
type SubtitleStream interface {
	io.Reader
	Wait() error
}

type subtitleStream struct {
	io.Reader

	ctx    context.Context
	cmd    *exec.Cmd
	stderr *subtitleStderr
}

func (s *subtitleStream) Wait() error {
	err := s.cmd.Wait()
	if err != nil {
		return commandError("ffmpeg subtitle stream failed", s.ctx, err, s.stderr.String())
	}
	return nil
}

// Bounded so a process running a whole film cannot grow it.
type subtitleStderr struct {
	buf []byte
}

func (s *subtitleStderr) Write(p []byte) (int, error) {
	s.buf = append(s.buf, p...)
	overflow := len(s.buf) - stderrTailBytes
	if overflow > 0 {
		s.buf = append(s.buf[:0:0], s.buf[overflow:]...)
	}
	return len(p), nil
}

func (s *subtitleStderr) String() string {
	return string(s.buf)
}

// What FFmpeg logged about reading its input or writing its output, which
// means the run may have stopped short: such a line comes from the file's own
// context ("[in#0/matroska,webm @ ...] File ended prematurely", "Read error",
// an element it could not read). A decoder's complaints are dropped: a
// damaged video stream gives them on every read while FFmpeg probes it
// ("[h264 @ ...]") and leaves the subtitle packets whole, and a cue the
// subtitle decoder cannot read is lost the same way on every read, so
// reading the file again would not bring it back. A line with no context is
// kept, and an indented one ("Last message repeated") goes with the one
// before it. Lines are told apart as they come, so no amount of a decoder's
// output pushes one about the file out of the bounded tail. The in#/out#
// contexts are FFmpeg 7's; the pinned build has them.
type readFailures struct {
	kept    []byte
	pending []byte
	keeping bool
}

func (r *readFailures) Write(p []byte) (int, error) {
	r.pending = append(r.pending, p...)
	start := 0
	for {
		end := bytes.IndexByte(r.pending[start:], '\n')
		unended := end < 0 && len(r.pending)-start > stderrTailBytes
		if unended {
			end = len(r.pending) - start - 1
		}
		if end < 0 {
			break
		}
		r.take(r.pending[start : start+end+1])
		start += end + 1
	}
	// The unended rest moves to the front, so the buffer is reused.
	r.pending = append(r.pending[:0], r.pending[start:]...)
	return len(p), nil
}

// What the demuxer and FFmpeg's reader say when a read stops short. FFmpeg
// writes a message logged without its line end and the next one on the same
// line, the second with no context of its own, so one of these can follow a
// decoder's text: "[hevc @ ...] Invalid value for log2_min_tb_sizeFile ended
// prematurely at pos. 13332". A decoder that ran out of memory skipped what it
// was decoding, which a later read can bring back: "[sist#0:0/webvtt @ ...]
// Error decoding subtitles: Cannot allocate memory" (ENOMEM's text on Linux
// and macOS).
var readFailurePhrases = [][]byte{
	[]byte("File ended prematurely"),
	[]byte("Read error"),
	[]byte("Error during demuxing"),
	[]byte("invalid as first byte of an EBML number"),
	[]byte("partial file"),
	[]byte("Cannot allocate memory"),
}

func (r *readFailures) take(line []byte) {
	blank := len(bytes.TrimSpace(line)) == 0
	if blank {
		return
	}
	indented := line[0] == ' ' || line[0] == '\t'
	if !indented {
		fromFile := bytes.HasPrefix(line, []byte("[in#")) || bytes.HasPrefix(line, []byte("[out#"))
		attributed := line[0] == '['
		saysReadFailed := slices.ContainsFunc(readFailurePhrases, func(phrase []byte) bool {
			return bytes.Contains(line, phrase)
		})
		r.keeping = fromFile || !attributed || saysReadFailed
	}
	if !r.keeping {
		return
	}
	r.kept = append(r.kept, line...)
	overflow := len(r.kept) - 2*stderrTailBytes
	if overflow > 0 {
		r.kept = append(r.kept[:0], r.kept[len(r.kept)-stderrTailBytes:]...)
	}
}

// Once the run has ended: its last line may have no line end.
func (r *readFailures) String() string {
	r.take(r.pending)
	r.pending = nil
	return stderrTail(string(r.kept))
}

// streamIndex is the absolute ffprobe index, not an ordinal; the caller must
// reject bitmap codecs. diagnostics is what FFmpeg logged about reading the
// file in a run that ended well (readFailures): it exits 0 on a file that ends
// early or cannot be read on, so WebVTT that comes with diagnostics may be
// missing cues.
func (f *ffmpeg) ExtractSubtitleAsWebVTT(
	ctx context.Context,
	sourcePath string,
	streamIndex int64,
) (vtt []byte, diagnostics string, err error) {
	args := []string{
		"-v", "error",
		"-i", sourcePath,
		"-map", fmt.Sprintf("0:%d", streamIndex),
		"-c:s", "webvtt",
		"-f", "webvtt",
		"pipe:1",
	}
	return f.runSubtitleWebVTT(ctx, args)
}

// The cache keeps the source's own timestamps (-copyts keeps them in the cues)
// while converting the media file subtracts its container start;
// -output_ts_offset subtracts sourceStartSec here to match.
func (f *ffmpeg) ExtractCachedSubtitleAsWebVTT(ctx context.Context, cachePath string, sourceStartSec float64) ([]byte, error) {
	args := []string{
		"-v", "error",
		"-nostdin",
		"-i", cachePath,
		"-copyts",
		"-map", "0:0",
	}
	if sourceStartSec != 0 {
		args = append(args, "-output_ts_offset", strconv.FormatFloat(-sourceStartSec, 'f', 6, 64))
	}
	args = append(args, "-c:s", "webvtt", "-f", "webvtt", "pipe:1")
	vtt, _, err := f.runSubtitleWebVTT(ctx, args)
	return vtt, err
}

func (f *ffmpeg) runSubtitleWebVTT(ctx context.Context, args []string) (vtt []byte, diagnostics string, err error) {
	// Not f.run: the whole stderr is kept, so commandError trims it before taking
	// its tail.
	cmd := exec.CommandContext(ctx, f.bin, args...)
	cmd.SysProcAttr = childProcessAttributes()
	var stdout, stderr bytes.Buffer
	var failures readFailures
	cmd.Stdout = &stdout
	cmd.Stderr = io.MultiWriter(&stderr, &failures)
	err = cmd.Run()
	if err != nil {
		return nil, "", commandError("ffmpeg subtitle extraction failed", ctx, err, stderr.String())
	}

	out := stdout.Bytes()
	out = bytes.ReplaceAll(out, []byte(`\h`), []byte(" "))
	return out, failures.String(), nil
}

func (f *ffmpeg) StreamSubtitleMatroska(ctx context.Context, params SubtitleStreamParams) (SubtitleStream, error) {
	cmd := exec.CommandContext(ctx, f.bin, subtitleStreamArgs(params)...)
	cmd.SysProcAttr = childProcessAttributes()
	cmd.WaitDelay = subtitleStreamWaitDelay
	stderr := &subtitleStderr{}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg subtitle stream pipe: %w", err)
	}

	err = cmd.Start()
	if err != nil {
		return nil, fmt.Errorf("start ffmpeg subtitle stream: %w", err)
	}
	return &subtitleStream{Reader: stdout, ctx: ctx, cmd: cmd, stderr: stderr}, nil
}

// diagnostics is as ExtractSubtitleAsWebVTT's: a copy that comes with it may be
// missing packets.
func (f *ffmpeg) ExtractSubtitleMatroska(ctx context.Context, params SubtitleExtractParams) (diagnostics string, err error) {
	args := []string{
		"-v", "error",
		"-nostdin",
		"-y",
		"-i", params.SourcePath,
		"-copyts",
		"-map", fmt.Sprintf("0:%d", params.StreamIndex),
		"-c:s", subtitleMatroskaCodec(params.ConvertToSubRip),
		"-map_chapters", "-1",
		"-map_metadata:g", "-1",
	}
	if params.MaxBytes > 0 {
		args = append(args, "-fs", strconv.FormatInt(params.MaxBytes, 10))
	}
	args = append(args, "-f", "matroska", params.OutputPath)
	return f.runLogged(ctx, "ffmpeg subtitle track extraction failed", args, nil)
}

// run runs ffmpeg to the end; a failure carries action and the stderr tail.
func (f *ffmpeg) run(ctx context.Context, action string, args []string, stdout io.Writer) error {
	return f.runLoggingTo(ctx, action, args, stdout, io.Discard)
}

// runLogged is run that also returns what a run that ended well logged about
// reading its input or writing its output (readFailures).
func (f *ffmpeg) runLogged(ctx context.Context, action string, args []string, stdout io.Writer) (string, error) {
	var failures readFailures
	err := f.runLoggingTo(ctx, action, args, stdout, &failures)
	if err != nil {
		return "", err
	}
	return failures.String(), nil
}

func (f *ffmpeg) runLoggingTo(ctx context.Context, action string, args []string, stdout io.Writer, log io.Writer) error {
	cmd := exec.CommandContext(ctx, f.bin, args...)
	cmd.SysProcAttr = childProcessAttributes()
	cmd.Stdout = stdout
	var stderr subtitleStderr
	cmd.Stderr = io.MultiWriter(&stderr, log)
	err := cmd.Run()
	if err != nil {
		return commandError(action, ctx, err, stderr.String())
	}
	return nil
}

// Only global metadata is dropped: the track keeps the language and title a
// player labels it with. With -copyts the output -ss drops packets before the
// start and subtracts it from the rest, which lands them on the session
// timeline; the input -ss only skips ahead, compared against raw timestamps
// (-seek_timestamp). An encoder ignores the output -ss shift, so converted text
// also takes -output_ts_offset.
func subtitleStreamArgs(params SubtitleStreamParams) []string {
	seeking := params.StartSec > 0
	start := strconv.FormatFloat(params.StartSec, 'f', 3, 64)

	args := []string{"-v", "error", "-nostdin"}
	seekInput := seeking && !params.FromCache
	if seekInput {
		args = append(args, "-seek_timestamp", "1", "-ss", start)
	}
	args = append(args,
		"-i", params.InputPath,
		"-copyts",
		"-map", fmt.Sprintf("0:%d", params.StreamIndex),
		"-c:s", subtitleMatroskaCodec(params.ConvertToSubRip),
		"-map_chapters", "-1",
		"-map_metadata:g", "-1",
	)
	if seeking {
		args = append(args, "-ss", start)
		if params.ConvertToSubRip {
			args = append(args, "-output_ts_offset", "-"+start)
		}
	}
	return append(args, "-flush_packets", "1", "-f", "matroska", "pipe:1")
}

func subtitleMatroskaCodec(convertToSubRip bool) string {
	if convertToSubRip {
		return "srt"
	}
	return "copy"
}

func commandError(action string, ctx context.Context, err error, stderr string) error {
	commandErr := err
	contextErr := ctx.Err()
	if contextErr != nil {
		commandErr = contextErr
	}
	tail := stderrTail(stderr)
	if tail != "" {
		return fmt.Errorf("%s: %w: %s", action, commandErr, tail)
	}
	return fmt.Errorf("%s: %w", action, commandErr)
}

func stderrTail(stderr string) string {
	tail := strings.TrimSpace(stderr)
	if len(tail) > stderrTailBytes {
		tail = tail[len(tail)-stderrTailBytes:]
	}
	for len(tail) > 0 && tail[0]&0xC0 == 0x80 {
		tail = tail[1:]
	}
	return tail
}
