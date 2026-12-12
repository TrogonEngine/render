//go:build !windows

package window

// nativeWindow answers what gogpu does not: on these platforms nothing.
type nativeWindow struct{}

func (*nativeWindow) find()           {}
func (*nativeWindow) minimized() bool { return false }
func (*nativeWindow) restore() bool   { return false }
