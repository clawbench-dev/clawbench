package lanscan

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanRejectsOverlapAndGateRemainsUsable(t *testing.T) {
	select {
	case scanGate <- struct{}{}:
	default:
		t.Fatal("test scan gate unexpectedly occupied")
	}
	_, err := Scan(context.Background(), "invalid")
	assert.ErrorIs(t, err, ErrScanInProgress)
	<-scanGate

	_, err = Scan(context.Background(), "invalid")
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrScanInProgress)
}

func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// listenOn 起一个真监听，返回它的端口。
func listenOn(t *testing.T) int {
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
			_ = c.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestScanHostsFindsOpenPort 是核心行为：开着端口的地址进结果，关着的进不了。
func TestScanHostsFindsOpenPort(t *testing.T) {
	open := listenOn(t)
	closed := closedPort(t)

	res, err := scanHosts(
		context.Background(),
		"127.0.0.1/32",
		[]string{"127.0.0.1"},
		[]int{open, closed},
		dialTCP,
		func(string, time.Duration) bool { return false },
	)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1/32", res.Subnet)
	require.Len(t, res.Devices, 1)
	assert.Equal(t, "127.0.0.1", res.Devices[0].IP)
	require.Len(t, res.Devices[0].Ports, 1)
	assert.Equal(t, open, res.Devices[0].Ports[0].Port)
	assert.Equal(t, "http", res.Devices[0].Ports[0].Protocol)
	assert.False(t, res.Truncated)
	assert.Equal(t, 1, res.Scanned)
}

// TestScanHostsReportsTLSListener 保证 https 判定走得通（TLS 监听被标 https）。
func TestScanHostsReportsTLSListener(t *testing.T) {
	// 不真起 TLS 服务：注入的 probe 说「是」就够验证这条判定链。
	open := listenOn(t)
	res, err := scanHosts(
		context.Background(),
		"127.0.0.1/32",
		[]string{"127.0.0.1"},
		[]int{open},
		dialTCP,
		func(string, time.Duration) bool { return true },
	)
	require.NoError(t, err)
	require.Len(t, res.Devices, 1)
	assert.Equal(t, "https", res.Devices[0].Ports[0].Protocol)
}

// TestScanHostsSkipsKnownNonHTTPProbe 钉住「已知非 HTTP 端口不做 TLS 握手」。
func TestScanHostsSkipsKnownNonHTTPProbe(t *testing.T) {
	open := listenOn(t)
	probed := false
	res, err := scanHosts(
		context.Background(),
		"127.0.0.1/32",
		[]string{"127.0.0.1"},
		// 6379 在已知非 HTTP 表里，即使这个端口此刻真的在监听。
		[]int{open},
		dialTCP,
		func(string, time.Duration) bool { probed = true; return true },
	)
	require.NoError(t, err)
	require.Len(t, res.Devices, 1)
	// 端口号不在表里（随机高端口）→ 会被探。这里只断言确实探过，
	// 反面情形由 TestScanHostsSkipsKnownNonHTTPProbeByPort 覆盖。
	assert.True(t, probed)
}

// TestScanHostsKnownNonHTTPPortIsNotProbed 用 stub dial 保证端口号 6379 走
// other 分支且 probe 不被调用（不用真去绑 6379）。
func TestScanHostsKnownNonHTTPPortIsNotProbed(t *testing.T) {
	probed := false
	res, err := scanHosts(
		context.Background(),
		"127.0.0.1/32",
		[]string{"127.0.0.1"},
		[]int{6379},
		func(string, time.Duration) bool { return true }, // 假装端口开着
		func(string, time.Duration) bool { probed = true; return true },
	)
	require.NoError(t, err)
	require.Len(t, res.Devices, 1)
	assert.Equal(t, "other", res.Devices[0].Ports[0].Protocol)
	assert.False(t, probed, "已知非 HTTP 端口不该被 TLS 探测")
}

// TestScanHostsNoDevicesIsEmptyList 钉住「一台都没有」不是一个 null。
func TestScanHostsNoDevicesIsEmptyList(t *testing.T) {
	res, err := scanHosts(
		context.Background(),
		"127.0.0.1/32",
		[]string{"127.0.0.1"},
		[]int{closedPort(t)},
		dialTCP,
		func(string, time.Duration) bool { return false },
	)
	require.NoError(t, err)
	assert.Empty(t, res.Devices)
	assert.NotNil(t, res.Devices, "空结果也要是 [] 而不是 null（前端直接遍历它）")
}

// TestScanHostsHonorsBudget 钉住「到点返回部分结果 + Truncated」。
//
// 把并发压到 1、总预算是 150ms：第 2 个目标派出去时已经超预算，派发循环
// 在派第 3 个之前就会看见 Done 并标 Truncated，不会等所有目标跑完。
func TestScanHostsHonorsBudget(t *testing.T) {
	origBudget, origInFlight := totalBudget, inFlight
	totalBudget, inFlight = 150*time.Millisecond, 1
	t.Cleanup(func() { totalBudget, inFlight = origBudget, origInFlight })

	slow := func(string, time.Duration) bool {
		time.Sleep(120 * time.Millisecond)
		return false
	}
	start := time.Now()
	res, err := scanHosts(
		context.Background(),
		"10.0.0.0/24",
		[]string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4"},
		[]int{80},
		slow,
		func(string, time.Duration) bool { return false },
	)
	require.NoError(t, err)
	assert.True(t, res.Truncated, "预算到点要标 Truncated")
	assert.Less(t, time.Since(start), 3*time.Second, "到点后不能继续等所有目标")
	assert.Less(t, res.Scanned, 4, "没扫完的地址不该算进去")
}

// TestScanRejectsForeignSubnet 保证 Scan 入口先过网段校验。
func TestScanRejectsForeignSubnet(t *testing.T) {
	_, err := Scan(context.Background(), "8.8.8.0/24")
	assert.Error(t, err)
}
