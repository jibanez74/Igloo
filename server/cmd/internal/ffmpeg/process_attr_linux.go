package ffmpeg

import "syscall"

// Setpgid keeps a terminal Ctrl-C from reaching FFmpeg so shutdown stops
// sessions in order. Pdeathsig kills an orphan after a server crash/SIGKILL: a
// session encodes the whole remaining film into a directory the next startup
// deletes.
func childProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}
}
