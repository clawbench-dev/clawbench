package lanscan

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCIDRAndSubnetErrors(t *testing.T) {
	assert.Equal(t, "", cidrOf(nil, nil))
	_, err := normalizeCIDR("not-a-cidr")
	require.Error(t, err)
	_, err = normalizeCIDR("::1/128")
	require.Error(t, err)
	_, err = normalizeCIDR("0.0.0.0/0")
	require.Error(t, err)

	_, err = subnetAddresses("bad")
	require.Error(t, err)
	_, err = subnetAddresses("::1/128")
	require.Error(t, err)

	// DefaultCIDR and ValidateCIDR("") follow the machine's interfaces.
	if ifaces := Interfaces(); len(ifaces) > 0 {
		def := DefaultCIDR()
		assert.NotEmpty(t, def)
		got, err := ValidateCIDR("")
		require.NoError(t, err)
		assert.Equal(t, def, got)
		got, err = ValidateCIDR(ifaces[0].CIDR)
		require.NoError(t, err)
		assert.Equal(t, ifaces[0].CIDR, got)
	}
}

func TestDevicesFromSkipsEmptyPortsAndSorts(t *testing.T) {
	out := devicesFrom(map[string][]Port{
		"10.0.0.9": {},
		"10.0.0.2": {{Port: 80}},
		"10.0.0.1": {{Port: 443}},
	})
	require.Len(t, out, 2)
	assert.Equal(t, "10.0.0.1", out[0].IP)
	assert.Equal(t, "10.0.0.2", out[1].IP)
	assert.Equal(t, uint64(0), binaryAddr(nil))

	// tlsProbe against a closed port returns false.
	assert.False(t, tlsProbe("127.0.0.1:1", 50*time.Millisecond))
}
