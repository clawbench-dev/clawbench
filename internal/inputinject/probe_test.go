package inputinject

import (
	"errors"
	"strings"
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
	// whole process (as the first version did) made its covering neighbour get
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

func TestNormalizeElements_ClipsToTheWindowAndDropsTinyOnes(t *testing.T) {
	window := ProbeRect{Left: 100, Top: 100, Width: 400, Height: 300}
	raw := []ElementInfo{
		// Straddles the window edge: clipped to it.
		{Name: "Edge", Role: "button", Rect: ProbeRect{Left: 450, Top: 150, Width: 100, Height: 40}},
		// Completely outside: dropped.
		{Name: "ScrolledAway", Role: "text", Rect: ProbeRect{Left: 600, Top: 150, Width: 80, Height: 20}},
		// A hairline: dropped (a box the user cannot aim at).
		{Name: "Seam", Role: "separator", Rect: ProbeRect{Left: 120, Top: 120, Width: 30, Height: 1}},
	}

	out := NormalizeElements(raw, window, MaxProbedElements)
	require.Len(t, out, 1)
	assert.Equal(t, "Edge", out[0].Name)
	assert.Equal(t, ProbeRect{Left: 450, Top: 150, Width: 50, Height: 40}, out[0].Rect)
}

func TestNormalizeElements_TrimsNamesAndCapsTheList(t *testing.T) {
	window := ProbeRect{Left: 0, Top: 0, Width: 1000, Height: 1000}
	raw := make([]ElementInfo, 0, 5)
	for i := range 5 {
		raw = append(raw, ElementInfo{
			Name: "  padded  ",
			Role: "button",
			Rect: ProbeRect{Left: int32(i * 10), Top: 0, Width: 10, Height: 10},
		})
	}
	out := NormalizeElements(raw, window, 3)
	require.Len(t, out, 3)
	assert.Equal(t, "padded", out[0].Name)
}

func TestNormalizeElements_LongNameIsTruncated(t *testing.T) {
	window := ProbeRect{Left: 0, Top: 0, Width: 1000, Height: 1000}
	name := strings.Repeat("字", maxProbedNameRunes+50)
	out := NormalizeElements([]ElementInfo{{Name: name, Rect: ProbeRect{Width: 20, Height: 20}}}, window, 10)
	require.Len(t, out, 1)
	assert.Len(t, []rune(out[0].Name), maxProbedNameRunes)
}

func TestNormalizeElements_EmptyWindowOrLimitYieldsNothing(t *testing.T) {
	els := []ElementInfo{{Name: "A", Rect: ProbeRect{Width: 20, Height: 20}}}
	assert.Nil(t, NormalizeElements(els, ProbeRect{}, 10))
	assert.Nil(t, NormalizeElements(els, ProbeRect{Width: 100, Height: 100}, 0))
}

func TestControlTypeName(t *testing.T) {
	assert.Equal(t, "button", controlTypeName(50000))
	assert.Equal(t, "edit", controlTypeName(50004))
	assert.Equal(t, "control", controlTypeName(99999), "unknown ids stay generic rather than empty")
}

func TestPeekKind_RoutesOnlyProbeKinds(t *testing.T) {
	assert.True(t, isProbeKind(peekKind(`{"kind":"probe-window","x":1,"y":2,"exclude_hwnd":3}`)))
	assert.True(t, isProbeKind(peekKind(`{"kind":"probe-elements","hwnd":5}`)))
	// Input events and junk keep going through the event parser.
	assert.False(t, isProbeKind(peekKind(`{"kind":"move","x":0.1,"y":0.1}`)))
	assert.False(t, isProbeKind(peekKind(`not json`)))
	assert.False(t, isProbeKind(peekKind(``)))
}

// stubProbe swaps the platform probe functions for the duration of a test.
func stubProbe(
	t *testing.T,
	window func(x, y int32, excludeHWND uint64) (*WindowInfo, error),
	elements func(handle uint64) ([]ElementInfo, error),
) {
	t.Helper()
	prevWindow, prevElements := probeWindow, probeElements
	probeWindow, probeElements = window, elements
	t.Cleanup(func() { probeWindow, probeElements = prevWindow, prevElements })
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
	}, nil)

	r := Run(`{"kind":"probe-window","x":150,"y":250,"exclude_hwnd":42}`)
	require.True(t, r.OK)
	require.NotNil(t, r.Result)
	assert.Equal(t, win, r.Result.Window)
	assert.Nil(t, r.Result.Elements)
	assert.Equal(t, int32(150), got.x)
	assert.Equal(t, int32(250), got.y)
	assert.Equal(t, uint64(42), got.pid)
}

func TestRun_ProbeWindowWithNothingUnderThePointer(t *testing.T) {
	stubProbe(t, func(int32, int32, uint64) (*WindowInfo, error) {
		return nil, nil
	}, nil)

	r := Run(`{"kind":"probe-window","x":1,"y":1,"exclude_hwnd":1}`)
	// No window is a successful answer with an empty result, not an error.
	require.True(t, r.OK)
	require.NotNil(t, r.Result)
	assert.Nil(t, r.Result.Window)
}

func TestRun_ProbeElementsCarriesTheControls(t *testing.T) {
	var gotHandle uint64
	els := []ElementInfo{{Name: "OK", Role: "button", Rect: ProbeRect{Left: 1, Top: 2, Width: 30, Height: 20}}}
	stubProbe(t, nil, func(handle uint64) ([]ElementInfo, error) {
		gotHandle = handle
		return els, nil
	})

	r := Run(`{"kind":"probe-elements","hwnd":77}`)
	require.True(t, r.OK)
	require.NotNil(t, r.Result)
	assert.Equal(t, els, r.Result.Elements)
	assert.Equal(t, uint64(77), gotHandle)
}

func TestRun_ProbePlatformErrorsSurface(t *testing.T) {
	stubProbe(t, func(int32, int32, uint64) (*WindowInfo, error) {
		return nil, errors.New("boom window")
	}, func(uint64) ([]ElementInfo, error) {
		return nil, errors.New("boom elements")
	})

	r := Run(`{"kind":"probe-window","x":1,"y":1,"exclude_hwnd":1}`)
	assert.False(t, r.OK)
	assert.Equal(t, "boom window", r.Error)
	assert.Nil(t, r.Result)

	r = Run(`{"kind":"probe-elements","hwnd":5}`)
	assert.False(t, r.OK)
	assert.Equal(t, "boom elements", r.Error)
	assert.Nil(t, r.Result)
}

func TestTruncateRunes_NoLimitMeansUnchanged(t *testing.T) {
	assert.Equal(t, "abc", truncateRunes("abc", 0))
	assert.Equal(t, "ab", truncateRunes("abc", 2))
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
		{
			name:    "probe-elements without a handle",
			line:    `{"kind":"probe-elements"}`,
			wantSub: "needs a window handle",
		},
		{
			name:    "probe-elements with junk handle",
			line:    `{"kind":"probe-elements","hwnd":"x"}`,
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

	r = Run(`{"kind":"probe-elements","hwnd":1}`)
	assert.False(t, r.OK)
	assert.Equal(t, errProbeUnsupported.Error(), r.Error)
}
