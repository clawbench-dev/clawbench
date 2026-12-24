//go:build windows

package inputinject

// Window probing on Windows.
//
// Win32 window enumeration (EnumWindows + DwmGetWindowAttribute) answers
// "what is under the pointer". The DWM extended frame bounds exclude the
// invisible resize border Windows 10+ keeps around a window, so the outline
// lands on the pixels the user sees.

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	probeUser32          = windows.NewLazySystemDLL("user32.dll")
	procGetWindowRect    = probeUser32.NewProc("GetWindowRect")
	procIsIconic         = probeUser32.NewProc("IsIconic")
	procGetWindowTextLen = probeUser32.NewProc("GetWindowTextLengthW")
	procGetWindowText    = probeUser32.NewProc("GetWindowTextW")
	procGetWindowLongW   = probeUser32.NewProc("GetWindowLongW")
)

// probeWindowAt finds the topmost eligible window under a screen point.
func probeWindowAt(x, y int32, excludeHWND uint64) (*WindowInfo, error) {
	return PickWindowUnderPoint(enumerateTopWindows(), x, y, excludeHWND), nil
}

// enumCollector buffers the windows EnumWindows reports. The callback is a
// single module-level function (syscall.NewCallback never frees its callback
// slots, so creating one per request would run out after 1024 probes) and
// reads whichever collector is current: the helper serves one request at a
// time.
var (
	enumTarget   *[]windowCandidate
	enumCallback = syscall.NewCallback(enumWindowsProc)
)

func enumWindowsProc(hwnd uintptr, _ uintptr) uintptr {
	if enumTarget != nil {
		if c, ok := describeWindow(windows.HWND(hwnd)); ok {
			*enumTarget = append(*enumTarget, c)
		}
	}
	return 1 // keep enumerating
}

// enumerateTopWindows lists candidate top-level windows in z-order (topmost
// first), which is the order EnumWindows reports.
func enumerateTopWindows() []windowCandidate {
	var out []windowCandidate
	enumTarget = &out
	// The lparam is unused by the callback; nil keeps Go from pinning a value.
	_ = windows.EnumWindows(enumCallback, nil)
	enumTarget = nil
	return out
}

// describeWindow turns one HWND into a candidate, or reports false when the
// window is not a picking target (hidden, clamped away, the desktop shell
// itself).
func describeWindow(hwnd windows.HWND) (windowCandidate, bool) {
	if hwnd == 0 || !windows.IsWindowVisible(hwnd) {
		return windowCandidate{}, false
	}
	class := windowClassName(hwnd)
	// The shell's full-screen backdrop IS the desktop: picking it would select
	// the whole screen whenever the pointer rests on empty desktop.
	if isDesktopShellClass(class) {
		return windowCandidate{}, false
	}
	if windowClickThrough(hwnd) {
		// A click-through window (WS_EX_TRANSPARENT) is on top in z-order but
		// the user sees straight through it: letting it win the hit test made
		// the window UNDER it look "covered" when it is fully visible.
		return windowCandidate{}, false
	}
	rect, ok := windowFrameRect(hwnd)
	if !ok || rect.Empty() {
		return windowCandidate{}, false
	}
	var pid uint32
	_, _ = windows.GetWindowThreadProcessId(hwnd, &pid)
	return windowCandidate{
		Handle:    uint64(hwnd),
		Rect:      rect,
		PID:       pid,
		Title:     windowTitle(hwnd),
		Class:     class,
		Visible:   true,
		Cloaked:   windowCloaked(hwnd),
		Minimized: windowMinimized(hwnd),
	}, true
}

// windowClickThrough reports WS_EX_TRANSPARENT: the window ignores the mouse
// and the user sees what is under it, so it is not what "the window under the
// pointer" means.
func windowClickThrough(hwnd windows.HWND) bool {
	const (
		wsExTransparent = 0x00000020
		// GetWindowLongW takes an int index and GWL_EXSTYLE is -20; the
		// two's-complement uintptr keeps the value intact on 64-bit.
		gwlExStyle = ^uintptr(19)
	)
	style, _, _ := procGetWindowLongW.Call(uintptr(hwnd), gwlExStyle)
	return style&wsExTransparent != 0
}

// isDesktopShellClass reports the window classes that ARE the desktop.
func isDesktopShellClass(class string) bool {
	switch class {
	case "Progman", "WorkerW", "Shell_SecondaryTrayWnd":
		return true
	}
	return false
}

// windowFrameRect returns the visible frame of a window.
//
// DWMWA_EXTENDED_FRAME_BOUNDS excludes the invisible resize border, so the
// outline lands on the pixels the user sees. It is not available for every
// window, so GetWindowRect is the fallback.
func windowFrameRect(hwnd windows.HWND) (ProbeRect, bool) {
	var r windows.Rect
	if err := windows.DwmGetWindowAttribute(hwnd, windows.DWMWA_EXTENDED_FRAME_BOUNDS,
		unsafe.Pointer(&r), uint32(unsafe.Sizeof(r))); err == nil { //nolint:gosec // synchronous Win32 call filling our own struct
		if rect := rectFromWindows(r); !rect.Empty() {
			return rect, true
		}
	}
	hr, _, _ := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&r))) //nolint:gosec // synchronous Win32 call filling our own struct
	if hr == 0 {
		return ProbeRect{}, false
	}
	return rectFromWindows(r), true
}

func rectFromWindows(r windows.Rect) ProbeRect {
	return ProbeRect{
		Left:   r.Left,
		Top:    r.Top,
		Width:  r.Right - r.Left,
		Height: r.Bottom - r.Top,
	}
}

// windowCloaked reports whether the window is hidden from the user even
// though Windows still considers it visible (another virtual desktop, a
// suspended UWP app). A failed DWM query means "not cloaked".
func windowCloaked(hwnd windows.HWND) bool {
	var cloaked uint32
	err := windows.DwmGetWindowAttribute(hwnd, windows.DWMWA_CLOAKED,
		unsafe.Pointer(&cloaked), uint32(unsafe.Sizeof(cloaked))) //nolint:gosec // synchronous Win32 call filling our own local
	return err == nil && cloaked != 0
}

func windowMinimized(hwnd windows.HWND) bool {
	hr, _, _ := procIsIconic.Call(uintptr(hwnd))
	return hr != 0
}

const maxClassNameChars = 256

func windowClassName(hwnd windows.HWND) string {
	buf := make([]uint16, maxClassNameChars)
	n, err := windows.GetClassName(hwnd, &buf[0], maxClassNameChars)
	if err != nil || n <= 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func windowTitle(hwnd windows.HWND) string {
	n, _, _ := procGetWindowTextLen.Call(uintptr(hwnd))
	if n == 0 {
		return ""
	}
	buf := make([]uint16, int(n)+1)
	got, _, _ := procGetWindowText.Call(uintptr(hwnd),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) //nolint:gosec // synchronous Win32 call filling our own buffer
	if got == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:int(got)])
}
