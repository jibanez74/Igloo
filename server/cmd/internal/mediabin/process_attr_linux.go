package mediabin

import "syscall"

// Setpgid keeps a terminal Ctrl-C from reaching the child so shutdown stops
// sessions in order. Pdeathsig kills an orphan after a server crash/SIGKILL: a
// session encodes the whole remaining film into a directory the next startup
// deletes. The kernel sends it when the thread that started the child exits; Go
// ends a thread only when a goroutine returns still locked to it, so never run
// a command from one that called runtime.LockOSThread.
func childProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}
