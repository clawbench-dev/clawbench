package lanscan

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBrokerDefaultHooksWithoutWSManager(t *testing.T) {
	b := NewBroker()
	assert.Nil(t, defaultOnlineClients())
	assert.False(t, defaultIsOnline("c"))
	assert.False(t, defaultPublish("c", Command{}))
	_, err := b.Request(context.Background(), "192.168.1.0/24")
	assert.ErrorIs(t, err, ErrNoClient)
	assert.NotNil(t, Default())
	restore := SetDefaultForTest(b)
	assert.Same(t, b, Default())
	restore()
}

func TestBrokerErrorBranches(t *testing.T) {
	// Online client exists but is not actually online -> ErrNoClient.
	env := newBrokerEnv(t, 50*time.Millisecond, "c1")
	env.online["c1"] = false
	_, err := env.b.Request(context.Background(), "192.168.1.0/24")
	assert.ErrorIs(t, err, ErrNoClient)

	// Client reports failure without a message -> default message.
	env = newBrokerEnv(t, 2*time.Second, "c1")
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = env.b.Resolve(ClientResult{ID: env.lastCommand().ID, OK: false})
	}()
	_, err = env.b.Request(context.Background(), "192.168.1.0/24")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not complete the scan")

	// Client reports OK with no result.
	env = newBrokerEnv(t, 2*time.Second, "c1")
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = env.b.Resolve(ClientResult{ID: env.lastCommand().ID, OK: true})
	}()
	_, err = env.b.Request(context.Background(), "192.168.1.0/24")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty scan result")

	// Context cancellation wakes the waiter.
	env = newBrokerEnv(t, 2*time.Second, "c1")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err = env.b.Request(ctx, "192.168.1.0/24")
	assert.ErrorIs(t, err, ErrShuttingDown)
}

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
