package window

// threadID returns the calling OS thread's ID.
func threadID() int64 {
	id, _, _ := procGetCurrentThread.Call()
	return int64(id)
}
