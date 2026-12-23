package deviceaccess

import (
	"errors"
	"sync"
)

// ErrScanBusy means a LAN scan is already in flight (globally, or for that
// device). A scan launches up to 256 concurrent probes; stacking several of
// them on one server is how a "scan" turns into a port-scan storm, so only one
// runs at a time.
var ErrScanBusy = errors.New("a LAN scan is already running")

// ScanGate limits how many LAN scans may be in flight at once.
//
// Two limits, both enforced: at most maxGlobal scans across the whole server,
// and at most one per device (a second request for the same device while its
// scan is running is refused rather than queued).
type ScanGate struct {
	mu     sync.Mutex
	max    int
	active int
	perDev map[string]bool
}

// NewScanGate returns a gate allowing at most max concurrent scans.
func NewScanGate(limit int) *ScanGate {
	if limit < 1 {
		limit = 1
	}
	return &ScanGate{max: limit, perDev: map[string]bool{}}
}

// Acquire reserves a scan slot for deviceID. The returned release must be
// called (defer) when the scan finishes. Returns ErrScanBusy when a slot is not
// available.
func (g *ScanGate) Acquire(deviceID string) (release func(), err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active >= g.max || g.perDev[deviceID] {
		return nil, ErrScanBusy
	}
	g.active++
	g.perDev[deviceID] = true
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			g.active--
			delete(g.perDev, deviceID)
			g.mu.Unlock()
		})
	}, nil
}

// Active reports how many scans are currently in flight (for tests/diagnostics).
func (g *ScanGate) Active() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active
}

var defaultScanGate = NewScanGate(1)

// DefaultScanGate is the process-wide scan limiter used by the handler.
func DefaultScanGate() *ScanGate { return defaultScanGate }

// SetDefaultScanGateForTest swaps the process-wide gate and returns a restore
// function.
func SetDefaultScanGateForTest(g *ScanGate) func() {
	orig := defaultScanGate
	defaultScanGate = g
	return func() { defaultScanGate = orig }
}
