//go:build windows

package inputinject

// Window and control probing on Windows.
//
// Two OS interfaces do the work:
//
//   - Win32 window enumeration (EnumWindows + DwmGetWindowAttribute) answers
//     "what is under the pointer". The DWM extended frame bounds exclude the
//     invisible resize border Windows 10+ keeps around a window, so the
//     outline lands on the pixels the user sees.
//   - UI Automation answers "what controls are inside that window". It is the
//     same tree a screen reader reads, and every control property is fetched
//     through one cache request attached to a single FindAll: one
//     cross-process round trip per window instead of several per control.
//
// No CGO: the UIAutomation COM object is reached through its vtable. The slot
// numbers below come from the IUIAutomation IDL (slot = 3 + declaration
// index; IUnknown's QueryInterface/AddRef/Release are 0..2).

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	oleaut32             = windows.NewLazySystemDLL("oleaut32.dll")
	probeUser32          = windows.NewLazySystemDLL("user32.dll")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procSysFreeString    = oleaut32.NewProc("SysFreeString")
	procGetWindowRect    = probeUser32.NewProc("GetWindowRect")
	procIsIconic         = probeUser32.NewProc("IsIconic")
	procGetWindowTextLen = probeUser32.NewProc("GetWindowTextLengthW")
	procGetWindowText    = probeUser32.NewProc("GetWindowTextW")
	procGetWindowLongW   = probeUser32.NewProc("GetWindowLongW")
)

// CLSID_CUIAutomation and IID_IUIAutomation, from uiautomationclient.idl.
var (
	clsidCUIAutomation = windows.GUID{
		Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201,
		Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e},
	}
	iidIUIAutomation = windows.GUID{
		Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a,
		Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee},
	}
)

// UIAutomation vtable slots (IUnknown Release is slot 2 on every interface).
const (
	uiaSlotRelease = 2

	// IUIAutomation
	uiaSlotElementFromHandle = 6
	uiaSlotCreateCacheReq    = 20
	uiaSlotCreateTrueCond    = 21

	// IUIAutomationCacheRequest
	uiaSlotCacheAddProperty = 3

	// IUIAutomationElement
	uiaSlotFindAllBuildCache       = 8
	uiaSlotCachedControlType       = 53
	uiaSlotCachedLocalizedCtrlType = 54
	uiaSlotCachedName              = 55
	uiaSlotCachedIsControlElement  = 65
	uiaSlotCachedIsOffscreen       = 70
	uiaSlotCachedBoundingRectangle = 75

	// IUIAutomationElementArray
	uiaSlotArrayLength   = 3
	uiaSlotArrayGetByPos = 4
)

// UIA property ids the cache request asks for.
const (
	uiaPropBoundingRectangle    = 30001
	uiaPropControlType          = 30003
	uiaPropLocalizedControlType = 30004
	uiaPropName                 = 30005
	uiaPropIsControlElement     = 30016
	uiaPropIsOffscreen          = 30022

	// TreeScope_Descendants: every element below the window, not the window
	// itself.
	uiaTreeScopeDescendants = 0x04
)

// uiaCacheProps is the property set cached for every element of one FindAll.
var uiaCacheProps = []uintptr{
	uiaPropBoundingRectangle,
	uiaPropControlType,
	uiaPropLocalizedControlType,
	uiaPropName,
	uiaPropIsControlElement,
	uiaPropIsOffscreen,
}

// Non-zero HRESULTs that are not failures for CoInitializeEx.
const (
	hrSFalse      = 1
	hrChangedMode = 0x80010106
)

// ptrFromUintptr turns an integer address back into a pointer without tripping
// go vet's "possible misuse of unsafe.Pointer": the integer came from a COM
// call, never from converting a Go pointer to an integer.
func ptrFromUintptr(p uintptr) unsafe.Pointer {
	//nolint:gosec // the address came out of a COM call, not from a Go pointer
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

// comCall invokes vtable slot `slot` of the COM object at `obj`, with `this`
// prepended to `args`. Returns the raw HRESULT.
func comCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(ptrFromUintptr(obj))
	fn := *(*uintptr)(ptrFromUintptr(vtbl + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, obj)
	callArgs = append(callArgs, args...)
	hr, _, _ := syscall.SyscallN(fn, callArgs...)
	return hr
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, uiaSlotRelease)
	}
}

func hrFailed(hr uintptr) bool {
	return hr != 0
}

func hresultError(what string, hr uintptr) error {
	return fmt.Errorf("%s failed: 0x%x", what, hr)
}

// withCOM runs fn on an OS thread with COM initialized and tears the
// apartment down afterwards: an apartment belongs to a thread, and the
// helper's request loop is not pinned to one.
func withCOM(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	uninit := false
	switch {
	case err == nil:
		uninit = true
	case errors.Is(err, syscall.Errno(hrSFalse)):
		// Already initialized on this thread: the call still incremented the
		// count, so it has to be balanced.
		uninit = true
	case errors.Is(err, syscall.Errno(hrChangedMode)):
		// The thread already lives in another apartment model. UIA works in
		// either; we did not initialize, so we must not uninitialize.
	default:
		return fmt.Errorf("CoInitializeEx: %w", err)
	}
	if uninit {
		defer windows.CoUninitialize()
	}
	return fn()
}

// newUIAutomation creates the IUIAutomation object.
func newUIAutomation() (uintptr, error) {
	var obj uintptr
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCUIAutomation)), //nolint:gosec // Windows API takes the address of this struct
		0,
		windows.CLSCTX_INPROC_SERVER,
		uintptr(unsafe.Pointer(&iidIUIAutomation)), //nolint:gosec // same
		uintptr(unsafe.Pointer(&obj)),              //nolint:gosec // out-parameter written by COM
	)
	if hrFailed(hr) {
		return 0, hresultError("CoCreateInstance(CUIAutomation)", hr)
	}
	return obj, nil
}

// bstrToString reads a BSTR (a 4-byte byte-length prefix before the pointer).
func bstrToString(b uintptr) string {
	if b == 0 {
		return ""
	}
	p := ptrFromUintptr(b)
	n := *(*uint32)(unsafe.Add(p, -4))
	if n == 0 || n%2 != 0 {
		return ""
	}
	u16 := unsafe.Slice((*uint16)(p), int(n/2)) //nolint:gosec // BSTR payload written by COM, length checked above
	return windows.UTF16ToString(u16)
}

// readBstrProp calls a BSTR getter and frees the returned string.
func readBstrProp(obj uintptr, slot int) string {
	var b uintptr
	hr := comCall(obj, slot, uintptr(unsafe.Pointer(&b))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) || b == 0 {
		return ""
	}
	s := bstrToString(b)
	_, _, _ = procSysFreeString.Call(b)
	return s
}

// readInt32Prop calls a getter that returns a 4-byte value via an
// out-parameter (a BOOL uses the same shape).
func readInt32Prop(obj uintptr, slot int) (int32, bool) {
	var v int32
	hr := comCall(obj, slot, uintptr(unsafe.Pointer(&v))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) {
		return 0, false
	}
	return v, true
}

func readBoolProp(obj uintptr, slot int) (bool, bool) {
	v, ok := readInt32Prop(obj, slot)
	return v != 0, ok
}

// readRectProp reads a RECT out-parameter.
func readRectProp(obj uintptr, slot int) (ProbeRect, bool) {
	var r windows.Rect
	hr := comCall(obj, slot, uintptr(unsafe.Pointer(&r))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) {
		return ProbeRect{}, false
	}
	return rectFromWindows(r), true
}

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

func windowRect(hwnd windows.HWND) ProbeRect {
	rect, ok := windowFrameRect(hwnd)
	if !ok {
		return ProbeRect{}
	}
	return rect
}

// probeWindowElements walks a window's control tree with UI Automation.
func probeWindowElements(handle uint64) ([]ElementInfo, error) {
	var raw []ElementInfo
	err := withCOM(func() error {
		var err error
		raw, err = readControlTree(handle)
		return err
	})
	if err != nil {
		return nil, err
	}
	return NormalizeElements(raw, windowRect(windows.HWND(handle)), MaxProbedElements), nil
}

// readControlTree collects every control below a window. Must run with COM
// initialized on the calling thread.
func readControlTree(handle uint64) ([]ElementInfo, error) {
	uia, err := newUIAutomation()
	if err != nil {
		return nil, err
	}
	defer comRelease(uia)

	root, err := uiaElementFromHandle(uia, handle)
	if err != nil {
		return nil, err
	}
	defer comRelease(root)

	cache, cond, err := uiaQueryObjects(uia)
	if err != nil {
		return nil, err
	}
	defer comRelease(cache)
	defer comRelease(cond)

	var arr uintptr
	hr := comCall(root, uiaSlotFindAllBuildCache, uiaTreeScopeDescendants, cond, cache,
		uintptr(unsafe.Pointer(&arr))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) {
		return nil, hresultError("FindAllBuildCache", hr)
	}
	if arr == 0 {
		return nil, nil
	}
	defer comRelease(arr)

	length, ok := readInt32Prop(arr, uiaSlotArrayLength)
	if !ok || length <= 0 {
		return nil, nil
	}
	limit := minInt(int(length), MaxProbedElements)
	out := make([]ElementInfo, 0, limit)
	for i := range limit {
		if el, ok := readElementListItem(arr, i); ok {
			out = append(out, el)
		}
	}
	return out, nil
}

func uiaElementFromHandle(uia uintptr, handle uint64) (uintptr, error) {
	var root uintptr
	hr := comCall(uia, uiaSlotElementFromHandle, uintptr(handle),
		uintptr(unsafe.Pointer(&root))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) {
		return 0, hresultError("ElementFromHandle", hr)
	}
	if root == 0 {
		return 0, errors.New("ElementFromHandle returned no element")
	}
	return root, nil
}

// uiaQueryObjects creates the cache request (every property the reply needs)
// and the condition ("all elements").
func uiaQueryObjects(uia uintptr) (cache, cond uintptr, err error) {
	hr := comCall(uia, uiaSlotCreateCacheReq, uintptr(unsafe.Pointer(&cache))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) {
		return 0, 0, hresultError("CreateCacheRequest", hr)
	}
	for _, prop := range uiaCacheProps {
		comCall(cache, uiaSlotCacheAddProperty, prop)
	}
	hr = comCall(uia, uiaSlotCreateTrueCond, uintptr(unsafe.Pointer(&cond))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) {
		comRelease(cache)
		return 0, 0, hresultError("CreateTrueCondition", hr)
	}
	return cache, cond, nil
}

// readElementListItem reads element `i` of a UIA element array.
func readElementListItem(arr uintptr, i int) (ElementInfo, bool) {
	var el uintptr
	hr := comCall(arr, uiaSlotArrayGetByPos, uintptr(i),
		uintptr(unsafe.Pointer(&el))) //nolint:gosec // out-parameter written by COM
	if hrFailed(hr) || el == 0 {
		return ElementInfo{}, false
	}
	defer comRelease(el)

	if control, ok := readBoolProp(el, uiaSlotCachedIsControlElement); ok && !control {
		// A content-only node (a document's text run, a layout pane) is not
		// something the user points at.
		return ElementInfo{}, false
	}
	if offscreen, ok := readBoolProp(el, uiaSlotCachedIsOffscreen); ok && offscreen {
		return ElementInfo{}, false
	}
	rect, ok := readRectProp(el, uiaSlotCachedBoundingRectangle)
	if !ok {
		return ElementInfo{}, false
	}
	role := readBstrProp(el, uiaSlotCachedLocalizedCtrlType)
	if role == "" {
		if id, ok := readInt32Prop(el, uiaSlotCachedControlType); ok {
			role = controlTypeName(id)
		}
	}
	return ElementInfo{Name: readBstrProp(el, uiaSlotCachedName), Role: role, Rect: rect}, true
}
