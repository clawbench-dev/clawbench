package browser

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestClients_ModeColumn：browser_clients 的清单里显示每台设备的网络模式；
// 老壳没报过模式时按客户端模式算。
func TestClients_ModeColumn(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "laptop", "electron", ModeServer)
	b.Claim("dev-2", "Pixel 9", "android")

	clients := b.Clients()
	require.Len(t, clients, 2)
	for _, c := range clients {
		if c.ClientID == "dev-1" {
			assert.Equal(t, ModeServer, c.Mode)
		} else {
			assert.Equal(t, "", c.Mode, "没报过模式的设备 Mode 留空（按客户端模式算）")
		}
	}
	text := formatClients(clients, "")
	assert.Contains(t, text, "服务端模式")
	assert.Contains(t, text, "客户端模式")
}

// TestClaim_KeepsModeWhenNotReported：认领时没带 mode（老壳）不该把上次记下的
// 模式冲掉。
func TestClaim_KeepsModeWhenNotReported(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron", ModeServer)
	b.Claim("dev-1", "laptop", "electron")
	clients := b.Clients()
	require.Len(t, clients, 1)
	assert.Equal(t, ModeServer, clients[0].Mode)
}

// TestExec_NavigateLoopbackSwitchesToServer：导航到回环地址、目标在客户端模式
// 时，先下发 set_mode 再下发 navigate；返回文本里说明切过了。
func TestExec_NavigateLoopbackSwitchesToServer(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron", ModeClient)

	done := make(chan struct{})
	var res Result
	var err error
	go func() {
		res, err = b.Exec(context.Background(), "s1", "", "navigate", map[string]any{"url": "http://127.0.0.1:3000/"})
		close(done)
	}()

	// 第一条应该是 set_mode。
	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 1 }, time.Second, 5*time.Millisecond)
	first := sent.of("dev-1")[0]
	assert.Equal(t, "set_mode", first.Name)
	assert.Equal(t, ModeServer, first.Args["mode"])
	require.NoError(t, b.Resolve(Result{ID: first.ID, OK: true, Text: "已切换到服务端模式"}))

	// 第二条才是 navigate。
	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 2 }, time.Second, 5*time.Millisecond)
	second := sent.of("dev-1")[1]
	assert.Equal(t, "navigate", second.Name)
	require.NoError(t, b.Resolve(Result{ID: second.ID, OK: true, Text: "snapshot..."}))

	<-done
	require.NoError(t, err)
	assert.Contains(t, res.Text, "已自动切换到服务端模式")
	assert.Contains(t, res.Text, "snapshot...")
	assert.Equal(t, ModeServer, b.Clients()[0].Mode, "切完模式后清单里应是服务端模式")
}

// TestExec_NavigateLoopbackAlreadyServerDoesNotSwitch：已经是服务端模式就不再
// 下发 set_mode。
func TestExec_NavigateLoopbackAlreadyServerDoesNotSwitch(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron", ModeServer)

	done := make(chan struct{})
	var err error
	go func() {
		_, err = b.Exec(context.Background(), "s1", "", "navigate", map[string]any{"url": "http://127.0.0.1:3000/"})
		close(done)
	}()

	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 1 }, time.Second, 5*time.Millisecond)
	cmd := sent.of("dev-1")[0]
	assert.Equal(t, "navigate", cmd.Name, "已经在服务端模式，不该再切")
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "ok"}))
	<-done
	require.NoError(t, err)
}

// TestExec_NavigatePublicDoesNotSwitch：公网地址不动用户的模式。
func TestExec_NavigatePublicDoesNotSwitch(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron", ModeClient)

	done := make(chan struct{})
	go func() {
		_, _ = b.Exec(context.Background(), "s1", "", "navigate", map[string]any{"url": "https://example.com/"})
		close(done)
	}()

	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 1 }, time.Second, 5*time.Millisecond)
	cmd := sent.of("dev-1")[0]
	assert.Equal(t, "navigate", cmd.Name)
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "ok"}))
	<-done
	assert.Equal(t, ModeClient, b.Clients()[0].Mode)
}

// TestExec_SetModeRecordsMode：set_mode 成功后清单里的模式跟着变。
func TestExec_SetModeRecordsMode(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron", ModeClient)

	done := make(chan struct{})
	go func() {
		_, _ = b.Exec(context.Background(), "s1", "", "set_mode", map[string]any{"mode": ModeServer})
		close(done)
	}()

	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 1 }, time.Second, 5*time.Millisecond)
	cmd := sent.of("dev-1")[0]
	assert.Equal(t, "set_mode", cmd.Name)
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "ok"}))
	<-done
	assert.Equal(t, ModeServer, b.Clients()[0].Mode)
}

// TestExec_NavigateLoopbackSwitchFails：切换失败时不导航，把原因交回给模型。
func TestExec_NavigateLoopbackSwitchFails(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron", ModeClient)

	done := make(chan struct{})
	var err error
	go func() {
		_, err = b.Exec(context.Background(), "s1", "", "navigate", map[string]any{"url": "http://localhost:3000/"})
		close(done)
	}()

	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 1 }, time.Second, 5*time.Millisecond)
	first := sent.of("dev-1")[0]
	require.Equal(t, "set_mode", first.Name)
	require.NoError(t, b.Resolve(Result{ID: first.ID, OK: false, Error: "安卓端不支持服务端模式"}))

	<-done
	require.Error(t, err)
	assert.Contains(t, err.Error(), "服务端模式")
	assert.Len(t, sent.of("dev-1"), 1, "切换失败后不该再发 navigate")
}
