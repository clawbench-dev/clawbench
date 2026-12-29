package lanscanbroker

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
		// 故意等待：结果要在 Request 阻塞等待期间回来（这是测试的时序前提）。
		time.Sleep(20 * time.Millisecond)
		_ = env.b.Resolve(ClientResult{ID: env.lastCommand().ID, OK: false})
	}()
	_, err = env.b.Request(context.Background(), "192.168.1.0/24")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not complete the scan")

	// Client reports OK with no result.
	env = newBrokerEnv(t, 2*time.Second, "c1")
	go func() {
		// 故意等待：结果要在 Request 阻塞等待期间回来（这是测试的时序前提）。
		time.Sleep(20 * time.Millisecond)
		_ = env.b.Resolve(ClientResult{ID: env.lastCommand().ID, OK: true})
	}()
	_, err = env.b.Request(context.Background(), "192.168.1.0/24")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty scan result")

	// Context cancellation wakes the waiter — and it is a cancelled REQUEST,
	// not the server shutting down.
	env = newBrokerEnv(t, 2*time.Second, "c1")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// 故意等待：取消要落在 Request 阻塞等待期间（这是测试的时序前提）。
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err = env.b.Request(ctx, "192.168.1.0/24")
	assert.ErrorIs(t, err, ErrCanceled)
	assert.NotErrorIs(t, err, ErrShuttingDown)
	assert.ErrorIs(t, err, context.Canceled)

	// Only Close() is reported as the server shutting down.
	env = newBrokerEnv(t, 2*time.Second, "c1")
	go func() {
		// 故意等待：Close 要落在 Request 阻塞等待期间（这是测试的时序前提）。
		time.Sleep(20 * time.Millisecond)
		env.b.Close()
	}()
	_, err = env.b.Request(context.Background(), "192.168.1.0/24")
	assert.ErrorIs(t, err, ErrShuttingDown)
}
