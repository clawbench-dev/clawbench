package lanscan

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeCIDR(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"192.168.1.0/24", "192.168.1.0/24", false},
		// 主机地址也要归一成网段：用户/客户端可能填 .5
		{"192.168.1.5/24", "192.168.1.0/24", false},
		{"10.0.0.0/8", "10.0.0.0/8", false},
		{"not-a-cidr", "", true},
		{"192.168.1.0/33", "", true},
		{"::1/128", "", true}, // 只支持 IPv4
	}
	for _, c := range cases {
		got, err := normalizeCIDR(c.in)
		if c.wantErr {
			assert.Error(t, err, c.in)
			continue
		}
		require.NoError(t, err, c.in)
		assert.Equal(t, c.want, got, c.in)
	}
}

// TestSubnetAddressesExcludesNetworkAndBroadcast 是 /24 的常规情形：
// 254 个地址，不含 .0 与 .255。
func TestSubnetAddressesExcludesNetworkAndBroadcast(t *testing.T) {
	hosts, err := subnetAddresses("192.168.1.0/24")
	require.NoError(t, err)
	require.Len(t, hosts, 254)
	assert.Equal(t, "192.168.1.1", hosts[0])
	assert.Equal(t, "192.168.1.254", hosts[len(hosts)-1])
}

// TestSubnetAddressesShortMasks 钉住 /31 与 /32 的 RFC 3021 语义。
//
// 少这一条会算出 0 个地址（total-1-start = 0），扫描看起来是「什么都没扫到」——
// 界面上分不清是网段没设备还是网段算错了。
func TestSubnetAddressesShortMasks(t *testing.T) {
	hosts, err := subnetAddresses("192.168.1.0/31")
	require.NoError(t, err)
	assert.Equal(t, []string{"192.168.1.0", "192.168.1.1"}, hosts)

	hosts, err = subnetAddresses("192.168.1.7/32")
	require.NoError(t, err)
	assert.Equal(t, []string{"192.168.1.7"}, hosts)
}

// TestSubnetAddressesWideMaskIsCapped 钉住「比 /24 宽的网段不会打出几万个目标」。
func TestSubnetAddressesWideMaskIsCapped(t *testing.T) {
	hosts, err := subnetAddresses("10.0.0.0/16")
	require.NoError(t, err)
	assert.Len(t, hosts, maxAddresses+1, "只取到上限+1，让调用方知道被裁了")
}

func TestValidateCIDRRejectsForeignSubnet(t *testing.T) {
	// 8.8.8.0/24 不可能是这台机器的网卡网段（测试环境没有公网网卡）。
	_, err := ValidateCIDR("8.8.8.0/24")
	assert.Error(t, err, "只允许扫本机网卡所在网段")
}

func TestMarkDefaultPrefersPhysicalPrivate(t *testing.T) {
	list := []Interface{
		{Name: "docker0", IP: "172.17.0.1", CIDR: "172.17.0.0/16"},
		{Name: "eth0", IP: "192.168.1.5", CIDR: "192.168.1.0/24"},
	}
	markDefault(list)
	assert.False(t, list[0].Default)
	assert.True(t, list[1].Default, "虚拟网卡排在物理网卡之后")
}

func TestMarkDefaultFallsBackToPrivateVirtual(t *testing.T) {
	list := []Interface{
		{Name: "eth0", IP: "203.0.113.5", CIDR: "203.0.113.0/24"},
		{Name: "wg0", IP: "10.8.0.2", CIDR: "10.8.0.0/24"},
	}
	markDefault(list)
	assert.True(t, list[1].Default, "有私有地址的连虚拟网卡也优先于公网地址")
}

func TestMarkDefaultEmptyIsNoop(t *testing.T) {
	markDefault(nil) // 不 panic
}

// TestInterfacesHaveConsistentCIDR 对真机网卡跑一遍：CIDR 必须能解析回同一个
// 网段（cidrOf 拼错的话，后面「只允许本机网段」的校验会永远失败）。
func TestInterfacesHaveConsistentCIDR(t *testing.T) {
	list := Interfaces()
	defaults := 0
	for _, iface := range list {
		_, ipNet, err := net.ParseCIDR(iface.CIDR)
		require.NoError(t, err, iface.CIDR)
		ip := net.ParseIP(iface.IP)
		require.NotNil(t, ip, iface.IP)
		assert.True(t, ipNet.Contains(ip), "%s 不在它自己的网段 %s 里", iface.IP, iface.CIDR)
		if iface.Default {
			defaults++
		}
	}
	if len(list) > 0 {
		assert.Equal(t, 1, defaults, "有网卡时恰好一张是默认")
	}
}

// TestDialTCPAndTLSProbe 用真实 loopback 监听走一遍探测的两种判定。
func TestDialTCPAndTLSProbe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	addr := addrFor("127.0.0.1", port)

	assert.True(t, dialTCP(addr, 500*time.Millisecond))
	assert.False(t, tlsProbe(addr, 200*time.Millisecond), "明文监听不该被判成 TLS")
}
