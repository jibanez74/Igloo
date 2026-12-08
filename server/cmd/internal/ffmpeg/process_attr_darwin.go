package ffmpeg

import "syscall"

// Keeps a terminal Ctrl-C from reaching FFmpeg. macOS has no parent-death
// signal, so an orphan runs until it finishes or its output directory is
// removed.
func childProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
