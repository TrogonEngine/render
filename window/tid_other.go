//go:build !linux && !darwin && !windows

package window

// threadID returns 0: there is no OS thread to tell apart here.
func threadID() int64 { return 0 }
