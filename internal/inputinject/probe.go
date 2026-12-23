package inputinject

// Window and control probing for the desktop screenshot picker.
//
// The picker overlay covers the whole display, so it cannot tell what window
// sits under the pointer: the OS is the only source. This file holds the
// request/reply shape and every PURE decision (validating a request, picking
// the eligible window in z-order, normalising the element list), so the logic
// is unit-tested on every platform; the Win32/UIAutomation calls live in
// probe_windows.go and are stubbed in probe_other.go.
//
// Coordinates on the wire are PHYSICAL screen pixels (what the OS reports and
// what the frozen screenshot is made of). The overlay converts its CSS pixels
// to that space itself, the same way the remote-control injector does.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ProbeRect is a rectangle in physical screen pixels.
type ProbeRect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Width  int32 `json:"width"`
	Height int32 `json:"height"`
}

// Empty reports whether the rectangle has no area.
func (r ProbeRect) Empty() bool {
	return r.Width <= 0 || r.Height <= 0
}

// Contains reports whether the point lies inside the rectangle. The right and
// bottom edges are exclusive: a window that ends where the next one begins
// must not claim a pixel that belongs to the other.
func (r ProbeRect) Contains(x, y int32) bool {
	return x >= r.Left && y >= r.Top && x < r.Left+r.Width && y < r.Top+r.Height
}

// Intersect returns the overlap of two rectangles (an empty rect when they do
// not overlap).
func (r ProbeRect) Intersect(o ProbeRect) ProbeRect {
	left := max32(r.Left, o.Left)
	top := max32(r.Top, o.Top)
	right := min32(r.Left+r.Width, o.Left+o.Width)
	bottom := min32(r.Top+r.Height, o.Top+o.Height)
	if right <= left || bottom <= top {
		return ProbeRect{}
	}
	return ProbeRect{Left: left, Top: top, Width: right - left, Height: bottom - top}
}

// WindowInfo describes the window found under a screen point.
type WindowInfo struct {
	// Handle is the OS window handle (an HWND on Windows); the control probe
	// takes it back to ask for that window's elements.
	Handle uint64    `json:"handle"`
	Title  string    `json:"title"`
	Class  string    `json:"class"`
	PID    uint32    `json:"pid"`
	Rect   ProbeRect `json:"rect"`
}

// ElementInfo describes one control inside a window.
type ElementInfo struct {
	Name string    `json:"name"`
	Role string    `json:"role"`
	Rect ProbeRect `json:"rect"`
}

// ProbeResult is the `result` payload of a probe reply.
type ProbeResult struct {
	Window   *WindowInfo   `json:"window,omitempty"`
	Elements []ElementInfo `json:"elements,omitempty"`
}

// Reply is one line the helper writes to stdout.
type Reply struct {
	OK     bool         `json:"ok"`
	Error  string       `json:"error,omitempty"`
	Result *ProbeResult `json:"result,omitempty"`
}

// Probe request kinds on the line protocol.
const (
	KindProbeWindow   = "probe-window"
	KindProbeElements = "probe-elements"
)

// Limits that keep one probe bounded: a huge window (a browser page, an IDE)
// can expose thousands of controls and each property read is a cross-process
// call.
const (
	// MaxProbedElements caps how many controls one reply carries.
	MaxProbedElements = 250
	// minElementSide is the narrowest box (in pixels) still offered as a
	// control: anything thinner is a hairline the user cannot aim at.
	minElementSide = 3
	// maxProbedNameRunes caps a control name so the reply stays small.
	maxProbedNameRunes = 120
)

type probeWindowRequest struct {
	Kind string `json:"kind"`
	X    int32  `json:"x"`
	Y    int32  `json:"y"`
	// ExcludeHWND is the picker overlay's own window. Only THAT window is
	// skipped — not the whole process: the app's main window is a visible
	// window like any other, and skipping it made the window behind it get
	// picked while the user was pointing at the app itself.
	ExcludeHWND uint64 `json:"exclude_hwnd"`
}

type probeElementsRequest struct {
	Kind   string `json:"kind"`
	Handle uint64 `json:"hwnd"`
}

// windowCandidate is one top-level window as the platform enumeration reported
// it, in z-order (topmost first).
type windowCandidate struct {
	Handle    uint64
	Rect      ProbeRect
	PID       uint32
	Title     string
	Class     string
	Visible   bool
	Cloaked   bool
	Minimized bool
}

// eligible reports whether the window may be offered as a picking target,
// skipping `excludeHWND` (the picker overlay itself: it covers the whole
// display, so an unfiltered search always finds the overlay first).
func (c windowCandidate) eligible(excludeHWND uint64) bool {
	if !c.Visible || c.Cloaked || c.Minimized {
		return false
	}
	if excludeHWND != 0 && c.Handle == excludeHWND {
		return false
	}
	return !c.Rect.Empty()
}

// PickWindowUnderPoint returns the topmost eligible window that contains the
// point, or nil when none does.
//
// The candidates are in z-order (topmost first), which is what makes an
// occluded window unreachable: its covering window is higher in the list and
// claims the point first. A window only belongs to this list when it is
// visible at all, so a hidden or minimized one never wins either.
func PickWindowUnderPoint(candidates []windowCandidate, x, y int32, excludeHWND uint64) *WindowInfo {
	for _, c := range candidates {
		if !c.eligible(excludeHWND) || !c.Rect.Contains(x, y) {
			continue
		}
		return &WindowInfo{
			Handle: c.Handle,
			Title:  c.Title,
			Class:  c.Class,
			PID:    c.PID,
			Rect:   c.Rect,
		}
	}
	return nil
}

// NormalizeElements clips every element to the window's rectangle, drops the
// ones with no visible area and caps the list.
//
// Clipping matters: providers report controls scrolled out of view (and
// sometimes whole off-screen subtrees), and a box drawn outside the window
// would let the user select a region of a different application.
func NormalizeElements(raw []ElementInfo, window ProbeRect, limit int) []ElementInfo {
	if limit <= 0 || window.Empty() {
		return nil
	}
	out := make([]ElementInfo, 0, minInt(len(raw), limit))
	for _, el := range raw {
		if len(out) >= limit {
			break
		}
		rect := el.Rect
		if !window.Empty() {
			// An element that straddles the window edge is clipped to it; the
			// window itself (same rect) is not an element of its own list.
			rect = rect.Intersect(window)
		}
		// Both sides need a few pixels: a hairline separator has area but is
		// too thin to aim at.
		if rect.Width < minElementSide || rect.Height < minElementSide {
			continue
		}
		el.Rect = rect
		el.Name = truncateRunes(strings.TrimSpace(el.Name), maxProbedNameRunes)
		el.Role = strings.TrimSpace(el.Role)
		out = append(out, el)
	}
	return out
}

// controlTypeNames maps the UIAutomation control-type ids to English names,
// used when the OS leaves the localized control type empty.
var controlTypeNames = map[int32]string{
	50000: "button",
	50001: "calendar",
	50002: "checkbox",
	50003: "combobox",
	50004: "edit",
	50005: "hyperlink",
	50006: "image",
	50007: "listitem",
	50008: "list",
	50009: "menu",
	50010: "menubar",
	50011: "menuitem",
	50012: "progressbar",
	50013: "radiobutton",
	50014: "scrollbar",
	50015: "slider",
	50016: "spinner",
	50017: "statusbar",
	50018: "tab",
	50019: "tabitem",
	50020: "text",
	50021: "toolbar",
	50022: "tooltip",
	50023: "tree",
	50024: "treeitem",
	50025: "custom",
	50026: "group",
	50027: "thumb",
	50028: "datagrid",
	50029: "dataitem",
	50030: "document",
	50031: "splitbutton",
	50032: "window",
	50033: "pane",
	50034: "header",
	50035: "headeritem",
	50036: "table",
	50037: "titlebar",
	50038: "separator",
}

// controlTypeName returns the English name for a UIA control-type id.
func controlTypeName(id int32) string {
	if name, ok := controlTypeNames[id]; ok {
		return name
	}
	return "control"
}

// peekKind extracts only the `kind` field so Dispatch can route a line before
// decoding it with the strict parser. A line that is not JSON at all returns
// "" and is handed to ParseLine, which produces the event parser's error text.
func peekKind(line string) string {
	var probe struct {
		Kind string `json:"kind"`
	}
	dec := json.NewDecoder(bytes.NewBufferString(line))
	if err := dec.Decode(&probe); err != nil {
		return ""
	}
	return probe.Kind
}

// isProbeKind reports whether the kind is one of the desktop probe commands.
func isProbeKind(kind string) bool {
	return kind == KindProbeWindow || kind == KindProbeElements
}

// Run handles one request line of the helper protocol: an input event
// (move / down / up / wheel / key / text) or a desktop probe.
func Run(line string) Reply {
	if kind := peekKind(strings.TrimSpace(line)); isProbeKind(kind) {
		result, err := runProbe(strings.TrimSpace(line))
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true, Result: result}
	}
	ev, err := ParseLine(line)
	if err == nil {
		err = Apply(ev)
	}
	if err != nil {
		return Reply{Error: err.Error()}
	}
	return Reply{OK: true}
}

// runProbe decodes and executes one probe request.
func runProbe(line string) (*ProbeResult, error) {
	kind := peekKind(line)
	switch kind {
	case KindProbeWindow:
		var req probeWindowRequest
		if err := decodeStrict(line, &req); err != nil {
			return nil, err
		}
		info, err := probeWindow(req.X, req.Y, req.ExcludeHWND)
		if err != nil {
			return nil, err
		}
		return &ProbeResult{Window: info}, nil
	case KindProbeElements:
		var req probeElementsRequest
		if err := decodeStrict(line, &req); err != nil {
			return nil, err
		}
		if req.Handle == 0 {
			return nil, errors.New("probe-elements needs a window handle")
		}
		elements, err := probeElements(req.Handle)
		if err != nil {
			return nil, err
		}
		return &ProbeResult{Elements: elements}, nil
	}
	return nil, fmt.Errorf("unknown probe kind %q", kind)
}

func decodeStrict(line string, dst any) error {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid probe request: %w", err)
	}
	return nil
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit])
	}
	return s
}

func min32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func max32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Platform seams: the real implementations live in probe_windows.go (probe_other.go
// stubs them elsewhere). Variables so the dispatch logic above is testable on
// every platform.
var (
	probeWindow   = probeWindowAt
	probeElements = probeWindowElements
)

// errProbeUnsupported means this platform has no window probe compiled in.
var errProbeUnsupported = errors.New("window probing is not supported on this platform")
