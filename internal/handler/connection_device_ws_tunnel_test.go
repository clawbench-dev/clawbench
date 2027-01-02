package handler

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"clawbench/internal/browserproxy"
	"clawbench/internal/dbschema"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 一个真的 TCP 回显服务，浏览器隧道要连到它。
func echoTarget(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						_, _ = c.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func readTunnelFrame(t *testing.T, conn *websocket.Conn, wantType string) browserproxy.Frame {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for a %s frame", wantType)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, data, err := conn.Read(ctx)
		cancel()
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		var f browserproxy.Frame
		if json.Unmarshal(data, &f) != nil {
			continue
		}
		if f.Type == wantType {
			return f
		}
	}
}

// 一条登录会话的原生客户端：开隧道、拿到 ready、数据回显、设备断线后隧道收场。
func TestDeviceWS_BrowserTunnelRoundTrip(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	origSession, origCookie := model.SessionToken, model.CookieToken
	model.SessionToken, model.CookieToken = "", ""
	t.Cleanup(func() { model.SessionToken, model.CookieToken = origSession, origCookie })
	restoreHub := browserproxy.SetDefaultForTest(browserproxy.NewHub())
	defer restoreHub()
	// 浏览器功能开着（生产里 cfg 默认就是 true；测试环境里 ConfigInstance 是零值）。
	origEnabled := model.ConfigInstance.Browser.Enabled
	model.ConfigInstance.Browser.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.Browser.Enabled = origEnabled })

	port := echoTarget(t)
	conn, _, err := dialDeviceWSRaw(t, "local_id=local-browser-1&name=Laptop&platform=electron", nil)
	require.NoError(t, err)

	send := func(f browserproxy.Frame) {
		raw, mErr := json.Marshal(f)
		require.NoError(t, mErr)
		require.NoError(t, conn.Write(context.Background(), websocket.MessageText, raw))
	}
	send(browserproxy.Frame{Type: browserproxy.FrameOpen, TunnelID: "t1", Host: "127.0.0.1", Port: port})
	ready := readTunnelFrame(t, conn, browserproxy.FrameReady)
	require.True(t, ready.OK, "a logged-in native client may open a tunnel: %+v", ready)

	send(browserproxy.Frame{Type: browserproxy.FrameData, TunnelID: "t1", Data: []byte("ping")})
	data := readTunnelFrame(t, conn, browserproxy.FrameData)
	assert.Equal(t, "ping", string(data.Data))

	// 设备断线：它的隧道跟着收场（不再占并发名额）。
	_ = conn.CloseNow()
	deadline := time.Now().Add(2 * time.Second)
	for browserproxy.Default().Active() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("tunnel still active after the device went away: %d", browserproxy.Default().Active())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 用配对码登记的独立桥接器不能开隧道（哪怕它自报 kind:native）。
func TestDeviceWS_BrowserTunnelRefusedForConnector(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	restoreHub := browserproxy.SetDefaultForTest(browserproxy.NewHub())
	defer restoreHub()

	// 一台「自报 native」的 connector：认证方式是 Bearer，不是登录会话。
	// Kind 是配对时自报的，所以不能靠 device.Kind 判断权限——靠的是认证方式。
	device, credential, err := deviceaccess.RegisterDeviceCredential("", "Bridge", "native", "linux-amd64", []string{"tcp_probe"})
	require.NoError(t, err)
	_ = device
	conn := dialDeviceWS(t, credential)

	port := echoTarget(t)
	raw, mErr := json.Marshal(browserproxy.Frame{Type: browserproxy.FrameOpen, TunnelID: "t1", Host: "127.0.0.1", Port: port})
	require.NoError(t, mErr)
	require.NoError(t, conn.Write(context.Background(), websocket.MessageText, raw))

	ready := readTunnelFrame(t, conn, browserproxy.FrameReady)
	assert.False(t, ready.OK, "a paired bridge must not be able to use the server as a browser exit")
	assert.NotEmpty(t, ready.Error)
	assert.Zero(t, browserproxy.Default().Active())
}

// 浏览器功能关掉后，隧道也一起关（browser.enabled=false）。
func TestDeviceWS_BrowserTunnelRefusedWhenFeatureDisabled(t *testing.T) {
	cleanup := setupAgentTestEnv(t)
	defer cleanup()
	_, err := store.WriteExec(dbschema.DeviceNetworkDDL)
	require.NoError(t, err)
	origSession, origCookie := model.SessionToken, model.CookieToken
	model.SessionToken, model.CookieToken = "", ""
	t.Cleanup(func() { model.SessionToken, model.CookieToken = origSession, origCookie })
	restoreHub := browserproxy.SetDefaultForTest(browserproxy.NewHub())
	defer restoreHub()

	origEnabled := model.ConfigInstance.Browser.Enabled
	model.ConfigInstance.Browser.Enabled = false
	t.Cleanup(func() { model.ConfigInstance.Browser.Enabled = origEnabled })

	port := echoTarget(t)
	conn, _, err := dialDeviceWSRaw(t, "local_id=local-browser-2&platform=electron", nil)
	require.NoError(t, err)
	raw, mErr := json.Marshal(browserproxy.Frame{Type: browserproxy.FrameOpen, TunnelID: "t1", Host: "127.0.0.1", Port: port})
	require.NoError(t, mErr)
	require.NoError(t, conn.Write(context.Background(), websocket.MessageText, raw))

	ready := readTunnelFrame(t, conn, browserproxy.FrameReady)
	assert.False(t, ready.OK)
	assert.Zero(t, browserproxy.Default().Active())
}
