package lanscanbroker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"clawbench/internal/lanscan"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// brokerEnv 装好一个不上 WS 的通道：在线客户端与推送都可控。
type brokerEnv struct {
	b        *Broker
	mu       sync.Mutex
	clients  []string
	pushed   []Command
	pushedTo []string
	online   map[string]bool
}

func newBrokerEnv(t *testing.T, timeout time.Duration, clients ...string) *brokerEnv {
	t.Helper()
	env := &brokerEnv{clients: clients, online: map[string]bool{}}
	for _, c := range clients {
		env.online[c] = true
	}
	b := NewBroker()
	env.b = b
	restore := b.SetHooksForTest(
		func() []string {
			env.mu.Lock()
			defer env.mu.Unlock()
			return append([]string(nil), env.clients...)
		},
		func(id string) bool {
			env.mu.Lock()
			defer env.mu.Unlock()
			return env.online[id]
		},
		func(id string, ev Command) bool {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.pushed = append(env.pushed, ev)
			env.pushedTo = append(env.pushedTo, id)
			return true
		},
		timeout,
	)
	t.Cleanup(restore)
	return env
}

func (e *brokerEnv) lastCommand() Command {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pushed[len(e.pushed)-1]
}

// TestBrokerNoClient 钉住「一台在线客户端都没有」的报错要能指导用户。
func TestBrokerNoClient(t *testing.T) {
	env := newBrokerEnv(t, 100*time.Millisecond)
	_, err := env.b.Request(context.Background(), "192.168.1.0/24")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoClient)
	assert.Equal(t, 0, env.b.Pending(), "没人可派的请求不能留在等待表里")
}

// TestBrokerIgnoresBackgroundClient 钉住安卓后台通知那条连接不会被当成能干活的客户端。
func TestBrokerIgnoresBackgroundClient(t *testing.T) {
	env := newBrokerEnv(t, 100*time.Millisecond, "native-bg-4e16b045")
	_, err := env.b.Request(context.Background(), "192.168.1.0/24")
	assert.ErrorIs(t, err, ErrNoClient)
}

// TestBrokerResolveDeliversResult 是正常路径：推出去、客户端交回、拿到结果。
func TestBrokerResolveDeliversResult(t *testing.T) {
	env := newBrokerEnv(t, 2*time.Second, "client-1")

	done := make(chan lanscan.Result, 1)
	errCh := make(chan error, 1)
	go func() {
		res, err := env.b.Request(context.Background(), "192.168.1.0/24")
		if err != nil {
			errCh <- err
			return
		}
		done <- res
	}()

	require.Eventually(t, func() bool {
		env.mu.Lock()
		defer env.mu.Unlock()
		return len(env.pushed) == 1
	}, time.Second, 5*time.Millisecond)

	cmd := env.lastCommand()
	assert.Equal(t, "192.168.1.0/24", cmd.CIDR)
	assert.NotEmpty(t, cmd.ID)
	assert.Equal(t, []string{"client-1"}, env.pushedTo)

	require.NoError(t, env.b.Resolve(ClientResult{
		ID:     cmd.ID,
		OK:     true,
		Result: &lanscan.Result{Subnet: "192.168.1.0/24", Scanned: 254},
	}))

	select {
	case res := <-done:
		assert.Equal(t, "192.168.1.0/24", res.Subnet)
		assert.Equal(t, 254, res.Scanned)
	case err := <-errCh:
		t.Fatalf("unexpected error: %v", err)
	case <-time.After(time.Second):
		t.Fatal("结果交回后调用方还在等")
	}
	require.Eventually(t, func() bool { return env.b.Pending() == 0 }, time.Second, 5*time.Millisecond)
}

// TestBrokerResolveTwiceIsRejected 钉住「重复交回不会执行两次」。
func TestBrokerResolveTwiceIsRejected(t *testing.T) {
	env := newBrokerEnv(t, 2*time.Second, "client-1")
	go func() {
		_, _ = env.b.Request(context.Background(), "192.168.1.0/24")
	}()
	require.Eventually(t, func() bool { return env.b.Pending() == 1 }, time.Second, 5*time.Millisecond)

	var id string
	require.Eventually(t, func() bool {
		env.mu.Lock()
		defer env.mu.Unlock()
		if len(env.pushed) == 0 {
			return false
		}
		id = env.pushed[0].ID
		return true
	}, time.Second, 5*time.Millisecond)

	require.NoError(t, env.b.Resolve(ClientResult{ID: id, OK: true, Result: &lanscan.Result{}}))
	assert.ErrorIs(t, env.b.Resolve(ClientResult{ID: id, OK: true, Result: &lanscan.Result{}}), ErrUnknownID)
}

// TestBrokerTimeout 钉住超时报的是 ErrTimeout（不是一句含糊的取消）。
func TestBrokerTimeout(t *testing.T) {
	env := newBrokerEnv(t, 30*time.Millisecond, "client-1")
	_, err := env.b.Request(context.Background(), "192.168.1.0/24")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTimeout)
	assert.Equal(t, 0, env.b.Pending())
}

// TestBrokerClientReportsFailure 钉住「客户端自己报的原因要原样转达」。
func TestBrokerClientReportsFailure(t *testing.T) {
	env := newBrokerEnv(t, 2*time.Second, "client-1")
	errCh := make(chan error, 1)
	go func() {
		_, err := env.b.Request(context.Background(), "192.168.1.0/24")
		errCh <- err
	}()
	require.Eventually(t, func() bool {
		env.mu.Lock()
		defer env.mu.Unlock()
		return len(env.pushed) == 1
	}, time.Second, 5*time.Millisecond)

	require.NoError(t, env.b.Resolve(ClientResult{ID: env.lastCommand().ID, OK: false, Error: "没有网络"}))
	err := <-errCh
	require.Error(t, err)
	assert.Contains(t, err.Error(), "没有网络")
}

// TestBrokerCloseWakesWaiters 钉住「服务端退出时等待中的调用立刻收场」。
func TestBrokerCloseWakesWaiters(t *testing.T) {
	env := newBrokerEnv(t, 5*time.Second, "client-1")
	errCh := make(chan error, 1)
	go func() {
		_, err := env.b.Request(context.Background(), "192.168.1.0/24")
		errCh <- err
	}()
	require.Eventually(t, func() bool { return env.b.Pending() == 1 }, time.Second, 5*time.Millisecond)

	env.b.Close()

	select {
	case err := <-errCh:
		assert.True(t, errors.Is(err, ErrShuttingDown), "got %v", err)
	case <-time.After(time.Second):
		t.Fatal("Close 之后等待中的调用没被唤醒")
	}
}

// TestBrokerFallsBackToSecondClient 钉住「第一台推不到就换下一台」。
func TestBrokerFallsBackToSecondClient(t *testing.T) {
	env := newBrokerEnv(t, 2*time.Second, "dead-client", "live-client")
	env.mu.Lock()
	env.online["dead-client"] = false
	env.mu.Unlock()

	go func() {
		_, _ = env.b.Request(context.Background(), "192.168.1.0/24")
	}()
	require.Eventually(t, func() bool {
		env.mu.Lock()
		defer env.mu.Unlock()
		return len(env.pushedTo) == 1
	}, time.Second, 5*time.Millisecond)

	env.mu.Lock()
	defer env.mu.Unlock()
	assert.Equal(t, "live-client", env.pushedTo[0], "不在线的那台不该收到命令")
}
