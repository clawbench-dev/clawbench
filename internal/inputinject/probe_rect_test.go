package inputinject

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProbeRect_Intersect(t *testing.T) {
	a := ProbeRect{Left: 10, Top: 10, Width: 100, Height: 50}
	b := ProbeRect{Left: 50, Top: 30, Width: 100, Height: 100}

	got := a.Intersect(b)
	assert.Equal(t, ProbeRect{Left: 50, Top: 30, Width: 60, Height: 30}, got)

	// Disjoint on both axes → empty rect.
	assert.Equal(t, ProbeRect{}, a.Intersect(ProbeRect{Left: 200, Top: 200, Width: 10, Height: 10}))
	// Touching edges do not overlap (half-open rects).
	assert.Equal(t, ProbeRect{}, a.Intersect(ProbeRect{Left: 110, Top: 10, Width: 10, Height: 10}))
	assert.Equal(t, ProbeRect{}, a.Intersect(ProbeRect{Left: 10, Top: 60, Width: 10, Height: 10}))

	// Fully contained → the smaller rect.
	inner := ProbeRect{Left: 20, Top: 20, Width: 5, Height: 5}
	assert.Equal(t, inner, a.Intersect(inner))
	assert.Equal(t, inner, inner.Intersect(a))

	// max32/min32 tie branches.
	assert.Equal(t, int32(5), min32(5, 5))
	assert.Equal(t, int32(5), max32(5, 5))
}
