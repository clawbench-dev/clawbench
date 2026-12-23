//go:build !windows

package inputinject

// Window probing is only compiled for Windows (the only platform the desktop
// app shares a screen from). Building the stub everywhere else keeps the
// helper and `go test ./...` green without pretending the feature works.

func probeWindowAt(int32, int32, uint64) (*WindowInfo, error) {
	return nil, errProbeUnsupported
}

func probeWindowElements(uint64) ([]ElementInfo, error) {
	return nil, errProbeUnsupported
}
