package portregistry

import (
	"os"
	"strings"
	"testing"
	"time"

	"clawbench/internal/deviceaccess"
)

// TestMain installs a hermetic dialer for the port-activity probe.
//
// checkPortActive runs SYNCHRONOUSLY inside RegisterPort/UpdatePort, and the
// tests register non-localhost targets (192.168.1.100) purely to exercise host
// persistence — never to assert reachability. Against a real, unreachable
// address every such call burned the full 5s non-localhost budget (~95s across
// the suite on Linux), and on Windows the OS connect can outlast even that cap.
// The stub keeps those tests hermetic; tests that DO care about the probe's
// result install their own dialer with SetPortDialForTest.
func TestMain(m *testing.M) {
	SetPortDialForTest(func(addr string, timeout time.Duration) bool {
		// Loopback targets keep their real semantics; only the non-localhost
		// dial — the one that stalls — is short-circuited.
		if strings.HasPrefix(addr, "127.0.0.1:") || strings.HasPrefix(addr, "localhost:") {
			return dialPort(addr, timeout)
		}
		return false
	})
	// Bridge mappings are checked against the device's capability bits before
	// they register. These tests use stand-in device ids ("dev-1", "ghost", …)
	// with no device row at all, so the lookup answers with a device that can
	// do everything; the tests that care about the check install their own
	// lookup with SetDeviceLookupForTest.
	SetDeviceLookupForTest(func(id string) (deviceaccess.Device, error) {
		return deviceaccess.Device{
			ID:           id,
			Kind:         "connector",
			Capabilities: []string{"tcp_probe", "lan_scan", "port_scan", "tcp_stream", "tcp_listen", "serial"},
		}, nil
	})
	os.Exit(m.Run())
}
