package lanscan

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scanOne folds the target's truncation flag into the subnet result: a subnet
// wider than /24 must report Truncated even when the budget did not run out.
func TestScanOne_CarriesTruncatedAndEmptyHosts(t *testing.T) {
	res := scanOne(context.Background(), scanTarget{
		subnet:    "10.0.0.0/16",
		hosts:     nil,
		truncated: true,
	})
	assert.Equal(t, "10.0.0.0/16", res.Subnet)
	assert.True(t, res.Truncated)
	assert.Equal(t, 0, res.Scanned)
	assert.Empty(t, res.Devices)

	// Without the flag and with nothing to dial, Truncated stays false.
	res = scanOne(context.Background(), scanTarget{subnet: "10.0.0.0/24"})
	assert.False(t, res.Truncated)
}

// mergeResult: an empty contribution returns early without touching devices,
// and an address already present merges its ports instead of duplicating.
func TestMergeResult_EmptyDevicesAndPortMerge(t *testing.T) {
	var out Result
	mergeResult(&out, Result{Subnet: "10.0.0.0/24", Scanned: 2, ElapsedMs: 5})
	assert.Equal(t, "10.0.0.0/24", out.Subnet)
	assert.Equal(t, 2, out.Scanned)
	assert.Empty(t, out.Devices)

	// Second subnet with no devices: only the bookkeeping changes.
	mergeResult(&out, Result{Subnet: "10.0.0.0/24", Scanned: 1})
	assert.Equal(t, 3, out.Scanned)
	assert.Equal(t, []string{"10.0.0.0/24"}, out.Subnets)

	// Same IP from a later subnet merges its ports and does not duplicate.
	mergeResult(&out, Result{Subnet: "10.0.0.0/24", Devices: []Device{
		{IP: "10.0.0.5", Ports: []Port{{Port: 80, Protocol: "http"}}},
	}})
	mergeResult(&out, Result{Subnet: "10.0.1.0/24", Devices: []Device{
		{IP: "10.0.0.5", Ports: []Port{{Port: 443, Protocol: "https"}}},
		{IP: "10.0.1.2", Ports: []Port{{Port: 22, Protocol: "other"}}},
	}})
	require.Len(t, out.Devices, 2)
	assert.Equal(t, "10.0.0.5", out.Devices[0].IP)
	assert.Equal(t, []Port{{Port: 80, Protocol: "http"}, {Port: 443, Protocol: "https"}}, out.Devices[0].Ports)
	assert.Equal(t, "10.0.1.2", out.Devices[1].IP)
	assert.Equal(t, []string{"10.0.0.0/24", "10.0.1.0/24"}, out.Subnets)
}

func TestContainsString(t *testing.T) {
	assert.True(t, containsString([]string{"a", "b"}, "b"))
	assert.False(t, containsString([]string{"a", "b"}, "c"))
	assert.False(t, containsString(nil, "a"))
}
