package inputinject

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The window picker's job: given the top-level windows in z-order, name the
// one under the pointer — skipping our own windows (the picker overlay covers
// the whole screen, so an unfiltered search always finds the overlay first),
// and skipping windows the user cannot see.
//
// The coordinates are physical screen pixels, matching what EnumWindows and
// the frozen screenshot use.

func win(handle uint64, pid uint32, left, top, w, h int32) windowCandidate {
	return windowCandidate{
		Handle:  handle,
		PID:     pid,
		Title:   "window",
		Class:   "TestClass",
		Rect:    ProbeRect{Left: left, Top: top, Width: w, Height: h},
		Visible: true,
	}
}

func TestPickWindowUnderPoint_TopmostWins(t *testing.T) {
	// EnumWindows reports topmost first: the first match is what the user sees.
	top := win(1, 100, 100, 100, 300, 200)
	bottom := win(2, 200, 0, 0, 1920, 1080)

	got := PickWindowUnderPoint([]windowCandidate{top, bottom}, 150, 150, 999)
	require.NotNil(t, got)
	assert.Equal(t, uint64(1), got.Handle)
	assert.Equal(t, "window", got.Title)

	got = PickWindowUnderPoint([]windowCandidate{top, bottom}, 10, 10, 999)
	require.NotNil(t, got)
	assert.Equal(t, uint64(2), got.Handle, "outside the top window the one behind is picked")
}

func TestPickWindowUnderPoint_SkipsOnlyTheOverlayWindow(t *testing.T) {
	// The picker overlay is ours and covers the display: without excluding its
	// handle every probe would return the overlay itself.
	overlay := win(1, 42, 0, 0, 1920, 1080)
	target := win(2, 7, 100, 100, 400, 300)

	got := PickWindowUnderPoint([]windowCandidate{overlay, target}, 200, 200, 1)
	require.NotNil(t, got)
	assert.Equal(t, uint64(2), got.Handle)
}

func TestPickWindowUnderPoint_AnotherWindowOfOurProcessIsAPickTarget(t *testing.T) {
	// The app's main window is a visible window like any other. Excluding the
	// whole process (as the first version did) made its covering neighbor get
	// picked instead — the user saw a window outlined while pointing at a
	// different, clearly visible one.
	mainWindow := win(1, 42, 100, 100, 800, 600)
	behind := win(2, 7, 0, 0, 1920, 1080)

	got := PickWindowUnderPoint([]windowCandidate{mainWindow, behind}, 200, 200, 999)
	require.NotNil(t, got)
	assert.Equal(t, uint64(1), got.Handle, "the visible window on top wins, even when it is ours")
}

func TestPickWindowUnderPoint_CoveringWindowHidesTheOneBehind(t *testing.T) {
	// Pointing at a covered part must name the window the user actually sees.
	front := win(1, 7, 100, 100, 400, 300)
	behind := win(2, 8, 0, 0, 1920, 1080)

	got := PickWindowUnderPoint([]windowCandidate{front, behind}, 250, 250, 999)
	require.NotNil(t, got)
	assert.Equal(t, uint64(1), got.Handle)

	// Outside the covering window the one behind is picked, as it is visible.
	got = PickWindowUnderPoint([]windowCandidate{front, behind}, 50, 50, 999)
	require.NotNil(t, got)
	assert.Equal(t, uint64(2), got.Handle)
}

func TestPickWindowUnderPoint_SkipsWindowsTheUserCannotSee(t *testing.T) {
	base := func() windowCandidate { return win(1, 7, 0, 0, 1920, 1080) }
	cases := []struct {
		name    string
		mutate  func(*windowCandidate)
		visible bool
	}{
		{"hidden", func(c *windowCandidate) { c.Visible = false }, false},
		{"cloaked (another virtual desktop)", func(c *windowCandidate) { c.Cloaked = true }, false},
		{"minimized", func(c *windowCandidate) { c.Minimized = true }, false},
		{"no area", func(c *windowCandidate) { c.Rect = ProbeRect{} }, false},
		{"visible normally", func(*windowCandidate) {}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			tc.mutate(&c)
			got := PickWindowUnderPoint([]windowCandidate{c}, 10, 10, 999)
			if tc.visible {
				assert.NotNil(t, got)
			} else {
				assert.Nil(t, got)
			}
		})
	}
}

func TestPickWindowUnderPoint_NothingUnderThePointer(t *testing.T) {
	// No window at all (the desktop itself is filtered out by the caller).
	assert.Nil(t, PickWindowUnderPoint(nil, 10, 10, 999))
	assert.Nil(t, PickWindowUnderPoint([]windowCandidate{win(1, 7, 100, 100, 50, 50)}, 10, 10, 999))
}

func TestProbeRect_ContainsExcludesTheRightAndBottomEdges(t *testing.T) {
	// A window that ends where the next begins must not claim the neighbour's
	// first pixel.
	r := ProbeRect{Left: 100, Top: 100, Width: 50, Height: 50}
	assert.True(t, r.Contains(100, 100))
	assert.True(t, r.Contains(149, 149))
	assert.False(t, r.Contains(150, 149))
	assert.False(t, r.Contains(149, 150))
	assert.False(t, r.Contains(99, 100))
}

func TestPeekKind_RoutesOnlyProbeKinds(t *testing.T) {
	assert.True(t, isProbeKind(peekKind(`{"kind":"probe-window","x":1,"y":2,"exclude_hwnd":3}`)))
	// Input events and junk keep going through the event parser.
	assert.False(t, isProbeKind(peekKind(`{"kind":"move","x":0.1,"y":0.1}`)))
	assert.False(t, isProbeKind(peekKind(`not json`)))
	assert.False(t, isProbeKind(peekKind(``)))
}

// stubProbe swaps the platform probe function for the duration of a test.
func stubProbe(
	t *testing.T,
	window func(x, y int32, excludeHWND uint64) (*WindowInfo, error),
) {
	t.Helper()
	prevWindow := probeWindow
	probeWindow = window
	t.Cleanup(func() { probeWindow = prevWindow })
}

func TestRun_ProbeWindowCarriesTheWindow(t *testing.T) {
	var got struct {
		x, y int32
		pid  uint64
	}
	win := &WindowInfo{Handle: 9, Title: "Notepad", PID: 55, Rect: ProbeRect{Left: 10, Top: 20, Width: 300, Height: 200}}
	stubProbe(t, func(x, y int32, excludeHWND uint64) (*WindowInfo, error) {
		got.x, got.y, got.pid = x, y, excludeHWND
		return win, nil
	})

	r := Run(`{"kind":"probe-window","x":150,"y":250,"exclude_hwnd":42}`)
	require.True(t, r.OK)
	require.NotNil(t, r.Result)
	assert.Equal(t, win, r.Result.Window)
	assert.Equal(t, int32(150), got.x)
	assert.Equal(t, int32(250), got.y)
	assert.Equal(t, uint64(42), got.pid)
}

func TestRun_ProbeWindowWithNothingUnderThePointer(t *testing.T) {
	stubProbe(t, func(int32, int32, uint64) (*WindowInfo, error) {
		return nil, nil
	})

	r := Run(`{"kind":"probe-window","x":1,"y":1,"exclude_hwnd":1}`)
	// No window is a successful answer with an empty result, not an error.
	require.True(t, r.OK)
	require.NotNil(t, r.Result)
	assert.Nil(t, r.Result.Window)
}

func TestRun_ProbePlatformErrorsSurface(t *testing.T) {
	stubProbe(t, func(int32, int32, uint64) (*WindowInfo, error) {
		return nil, errors.New("boom window")
	})

	r := Run(`{"kind":"probe-window","x":1,"y":1,"exclude_hwnd":1}`)
	assert.False(t, r.OK)
	assert.Equal(t, "boom window", r.Error)
	assert.Nil(t, r.Result)
}

func TestRun_RejectsMalformedProbeRequests(t *testing.T) {
	cases := []struct {
		name    string
		line    string
		wantSub string
	}{
		{
			name:    "probe-window with an unknown field",
			line:    `{"kind":"probe-window","x":1,"y":2,"bogus":3}`,
			wantSub: "invalid probe request",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Run(tc.line)
			assert.False(t, r.OK)
			assert.Contains(t, r.Error, tc.wantSub)
			assert.Nil(t, r.Result)
		})
	}
}

func TestRun_InputEventsStillWork(t *testing.T) {
	// The probe dispatch must not swallow the original event protocol.
	r := Run(`{"kind":"bogus"}`)
	assert.False(t, r.OK)
	assert.Contains(t, r.Error, `unknown kind "bogus"`)

	r = Run(`{"kind":"move","x":1.5,"y":0.5}`)
	assert.False(t, r.OK)
	assert.Contains(t, r.Error, "coordinates out of range")

	// On a build without an injector, a well-formed event reports the stub's
	// error; where one exists it succeeds. Either way the reply is the bare
	// event shape, with no probe result attached.
	if Supported() {
		assert.True(t, Run(`{"kind":"move","x":0.5,"y":0.5}`).OK)
	} else {
		r = Run(`{"kind":"move","x":0.5,"y":0.5}`)
		assert.False(t, r.OK)
		assert.Equal(t, ErrUnsupported.Error(), r.Error)
	}
	assert.Nil(t, Run(`{"kind":"move","x":0.5,"y":0.5}`).Result)
}

func TestRun_ProbeWithoutAPlatformImplementationFails(t *testing.T) {
	if Supported() {
		t.Skip("this build has a probe implementation; the stub error path is for others")
	}
	r := Run(`{"kind":"probe-window","x":10,"y":10,"exclude_hwnd":1}`)
	assert.False(t, r.OK)
	assert.Equal(t, errProbeUnsupported.Error(), r.Error)
}
