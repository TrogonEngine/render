package window

import "syscall"

// threadID returns the calling OS thread's ID, from the thread_selfid
// system call (number 372), which needs no cgo.
func threadID() int64 {
	id, _, _ := syscall.RawSyscall(372, 0, 0, 0)
	return int64(id)
}
