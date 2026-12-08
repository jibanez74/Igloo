// Package fakebin writes POSIX shell scripts that stand in for external
// binaries such as ffmpeg and ffprobe in tests, and reads back the argument
// logs those scripts record.
//
// It imports only the standard library so in-package tests of the packages it
// fakes avoid an import cycle.
package fakebin

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const header = "#!/bin/sh\nset -eu\n"

func Write(t testing.TB, name, body string) string {
	t.Helper()
	contents := header + body
	if !strings.HasSuffix(contents, "\n") {
		contents += "\n"
	}
	path := filepath.Join(t.TempDir(), name)
	err := os.WriteFile(path, []byte(contents), 0o755)
	if err != nil {
		t.Fatalf("write fake %s: %v", name, err)
	}
	return path
}

type Spec struct {
	Stdout   string // printed to stdout with a trailing newline
	Stderr   string // printed to stderr with a trailing newline
	ExitCode int
	ArgsLog  string // when set, see ArgsLogLine
	CallLog  string // when set, see CallLogLine
}

func WriteSpec(t testing.TB, name string, spec Spec) string {
	t.Helper()
	var body strings.Builder
	if spec.ArgsLog != "" {
		body.WriteString(ArgsLogLine(spec.ArgsLog))
	}
	if spec.CallLog != "" {
		body.WriteString(CallLogLine(spec.CallLog))
	}
	if spec.Stdout != "" {
		body.WriteString("printf '%s\\n' " + Quote(spec.Stdout) + "\n")
	}
	if spec.Stderr != "" {
		body.WriteString("printf '%s\\n' " + Quote(spec.Stderr) + " >&2\n")
	}
	if spec.ExitCode != 0 {
		body.WriteString("exit " + strconv.Itoa(spec.ExitCode) + "\n")
	}
	return Write(t, name, body.String())
}

func ArgsLogLine(logPath string) string {
	return "printf '%s\\n' \"$@\" > " + Quote(logPath) + "\n"
}

func CallLogLine(logPath string) string {
	return "printf '%s\\n' \"$*\" >> " + Quote(logPath) + "\n"
}

func Quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// The log is trimmed first, so an empty log reads as [""] and whitespace at the
// ends of the logged arguments is dropped.
func ReadLog(t testing.TB, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read argument log: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func CountLine(t testing.TB, path, line string) int {
	t.Helper()
	count := 0
	for _, got := range ReadLog(t, path) {
		if got == line {
			count++
		}
	}
	return count
}
