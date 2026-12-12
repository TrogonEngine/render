package window

import "syscall"

// gogpu v0.56 neither reports a minimized window on Windows (it ignores
// the zero-size WM_SIZE) nor restores one, so the plugin asks user32 for
// the window gogpu made on the main thread. These are the only OS calls the
// plugin makes; all run on gogpu's main thread, which owns the window.
var (
	user32                = syscall.NewLazyDLL("user32.dll")
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	procEnumThreadWindows = user32.NewProc("EnumThreadWindows")
	procIsWindowVisible   = user32.NewProc("IsWindowVisible")
	procIsIconic          = user32.NewProc("IsIconic")
	procShowWindow        = user32.NewProc("ShowWindow")
	procGetCurrentThread  = kernel32.NewProc("GetCurrentThreadId")
)

const swRestore = 9

// nativeWindow holds the window handle and the enumeration callback that
// finds it. The package keeps no mutable state of its own: the callback
// writes into the nativeWindow it was made for.
type nativeWindow struct {
	hwnd  uintptr
	found uintptr // set by enum
	// enum is the EnumThreadWindows callback, made once per window
	// (syscall.NewCallback never frees one, and a process may make only a
	// limited number), on the first lookup.
	enum uintptr
}

// find looks up the window, on the thread that created it, until found:
// the first visible top-level window of the thread.
func (n *nativeWindow) find() {
	if n.hwnd != 0 {
		return
	}
	if n.enum == 0 {
		n.enum = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
			if v, _, _ := procIsWindowVisible.Call(hwnd); v != 0 {
				n.found = hwnd
				return 0 // stop
			}
			return 1
		})
	}
	tid, _, _ := procGetCurrentThread.Call()
	n.found = 0
	procEnumThreadWindows.Call(tid, n.enum, 0)
	n.hwnd = n.found
}

func (n *nativeWindow) minimized() bool {
	if n.hwnd == 0 {
		return false
	}
	r, _, _ := procIsIconic.Call(n.hwnd)
	return r != 0
}

func (n *nativeWindow) restore() bool {
	if n.hwnd == 0 {
		return false
	}
	procShowWindow.Call(n.hwnd, swRestore)
	return true
}
