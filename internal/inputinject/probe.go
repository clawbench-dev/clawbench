package inputinject

// Window and control probing for the desktop screenshot picker.
//
// The picker overlay covers the whole display, so it cannot tell what window
// sits under the pointer: the OS is the only source. This file holds the
// request/reply shape and every PURE decision (validating a request, picking
// the eligible window in z-order), so the logic is unit-tested on every
// platform; the Win32 calls live in probe_windows.go and are stubbed in
// probe_other.go.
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
	// Handle is the OS window handle (an HWND on Windows).
	Handle uint64    `json:"handle"`
	Title  string    `json:"title"`
	Class  string    `json:"class"`
	PID    uint32    `json:"pid"`
	Rect   ProbeRect `json:"rect"`
}

// ProbeResult is the `result` payload of a probe reply.
type ProbeResult struct {
	Window *WindowInfo `json:"window,omitempty"`
}

// Reply is one line the helper writes to stdout.
type Reply struct {
	OK     bool         `json:"ok"`
	Error  string       `json:"error,omitempty"`
	Result *ProbeResult `json:"result,omitempty"`
}

// Probe request kinds on the line protocol.
const (
	KindProbeWindow = "probe-window"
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
	return kind == KindProbeWindow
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

// Platform seams: the real implementations live in probe_windows.go (probe_other.go
// stubs them elsewhere). Variables so the dispatch logic above is testable on
// every platform.
var probeWindow = probeWindowAt

// errProbeUnsupported means this platform has no window probe compiled in.
var errProbeUnsupported = errors.New("window probing is not supported on this platform")
