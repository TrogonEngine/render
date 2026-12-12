package window

import "syscall"

// threadID returns the calling OS thread's ID.
func threadID() int64 { return int64(syscall.Gettid()) }
