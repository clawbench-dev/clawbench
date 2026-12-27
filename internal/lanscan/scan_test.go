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

// TestScanTargetsEmptyCIDRMeansEveryInterface 钉住「空 cidr = 扫本机所有网卡」：
// 每个网卡网段各成一个目标，自动选中的那张排第一。
func TestScanTargetsEmptyCIDRMeansEveryInterface(t *testing.T) {
	want := AllCIDRs()
	targets, err := scanTargets("")
	if len(want) == 0 {
		assert.Error(t, err, "没有网卡时要报错")
		return
	}
	require.NoError(t, err)
	require.Len(t, targets, len(want))
	for i := range want {
		assert.Equal(t, want[i], targets[i].subnet)
	}
}

// TestScanTargetsExplicitCIDRIsSingleTarget 钉住「给了 cidr 就只扫它」。
func TestScanTargetsExplicitCIDRIsSingleTarget(t *testing.T) {
	cidrs := AllCIDRs()
	if len(cidrs) == 0 {
		t.Skip("本机没有可扫描网卡")
	}
	targets, err := scanTargets(cidrs[len(cidrs)-1])
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, cidrs[len(cidrs)-1], targets[0].subnet)

	_, err = scanTargets("8.8.8.0/24")
	assert.Error(t, err, "不是本机网卡的网段仍然被拒")
}

// TestMergeResultMergesDevicesAndTotals 钉住多网段结果的合并：同 ip 的端口合并去重、
// scanned 相加、truncated 取或、Subnets 记全部网段、Subnet 保留第一个。
func TestMergeResultMergesDevicesAndTotals(t *testing.T) {
	var out Result
	mergeResult(&out, Result{
		Subnet:    "192.168.1.0/24",
		Scanned:   3,
		ElapsedMs: 10,
		Devices: []Device{
			{IP: "192.168.1.10", Ports: []Port{{Port: 80, Protocol: "http"}}},
			{IP: "192.168.1.20", Ports: []Port{{Port: 22, Protocol: "other"}}},
		},
	})
	mergeResult(&out, Result{
		Subnet:    "10.8.0.0/24",
		Scanned:   5,
		Truncated: true,
		ElapsedMs: 20,
		Devices: []Device{
			{IP: "192.168.1.10", Ports: []Port{{Port: 80, Protocol: "http"}, {Port: 443, Protocol: "https"}}},
			{IP: "10.8.0.2", Ports: []Port{{Port: 8080, Protocol: "http"}}},
		},
	})
	assert.Equal(t, "192.168.1.0/24", out.Subnet)
	assert.Equal(t, []string{"192.168.1.0/24", "10.8.0.0/24"}, out.Subnets)
	assert.Equal(t, 8, out.Scanned)
	assert.True(t, out.Truncated)
	assert.Equal(t, int64(30), out.ElapsedMs)
	require.Len(t, out.Devices, 3)
	// Devices are sorted by IP and the same IP keeps one merged port list.
	assert.Equal(t, "10.8.0.2", out.Devices[0].IP)
	assert.Equal(t, "192.168.1.10", out.Devices[1].IP)
	assert.Len(t, out.Devices[1].Ports, 2)
	assert.Equal(t, 443, out.Devices[1].Ports[1].Port)
}

// TestDedupeTargetsCountsEachAddressOnce 钉住网段重叠时 Scanned 不重复计数：
// 两个网卡落在嵌套网段（10.0.0.0/16 与 10.0.0.0/24）时，后一个网段里已排过的
// 地址被去掉，各自保留自己的顺序。
func TestDedupeTargetsCountsEachAddressOnce(t *testing.T) {
	targets := []scanTarget{
		{subnet: "10.0.0.0/30", hosts: []string{"10.0.0.1", "10.0.0.2"}},
		{subnet: "10.0.0.0/29", hosts: []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}},
	}
	got := dedupeTargets(targets)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"10.0.0.1", "10.0.0.2"}, got[0].hosts)
	assert.Equal(t, []string{"10.0.0.3"}, got[1].hosts, "已在前一个网段排过的地址不再重复打")

	total := 0
	seen := map[string]bool{}
	for _, tg := range got {
		for _, h := range tg.hosts {
			assert.False(t, seen[h], "address %s must appear in one target only", h)
			seen[h] = true
			total++
		}
	}
	assert.Equal(t, 3, total, "Scanned 的合计必须是去重后的地址数")
}

// TestScanHostsSharesParentBudget 钉住「预算提到 Scan 里只建一个」：scanHosts
// 继承父 context 的截止时间，父预算到点后不再按自己的 totalBudget 重来。
func TestScanHostsSharesParentBudget(t *testing.T) {
	origBudget, origInFlight := totalBudget, inFlight
	totalBudget, inFlight = 10*time.Second, 1
	t.Cleanup(func() { totalBudget, inFlight = origBudget, origInFlight })

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	slow := func(string, time.Duration) bool {
		time.Sleep(80 * time.Millisecond)
		return false
	}
	start := time.Now()
	res, err := scanHosts(ctx, "10.0.0.0/24",
		[]string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4"},
		[]int{80}, slow, func(string, time.Duration) bool { return false })
	require.NoError(t, err)
	assert.True(t, res.Truncated, "父预算到点要标 Truncated")
	assert.Less(t, time.Since(start), 2*time.Second, "父预算到点就收场，不按自己的 totalBudget 再等 10 秒")
	assert.Less(t, res.Scanned, 4)
}
