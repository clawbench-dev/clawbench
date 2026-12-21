package lanscan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPortsMatchSharedCorpus 钉住「四端端口清单必须一致」。
//
// 同一个清单在服务端（Go）、桌面（Electron 主进程）、安卓、鸿蒙各写一份——
// 客户端离线也要能扫，不可能回服务端查。重复的代价用这份语料钉住：
// 任何一端单独加了个端口而其它端没加，那一端的测试就红。
func TestPortsMatchSharedCorpus(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "ports_corpus.json"))
	require.NoError(t, err, "共享语料必须存在（其它三端的测试也读它）")

	var want []int
	require.NoError(t, json.Unmarshal(raw, &want))

	assert.Equal(t, want, Ports(), "probePorts 与 testdata/ports_corpus.json 不一致：两端要一起改")
}

// TestPortsReturnsACopy 保证调用方改动不了共享清单。
func TestPortsReturnsACopy(t *testing.T) {
	first := Ports()
	require.NotEmpty(t, first)
	first[0] = 1

	assert.NotEqual(t, 1, Ports()[0], "Ports() 必须返回副本，不能是内部切片本身")
}

func TestIsKnownNonHTTP(t *testing.T) {
	cases := []struct {
		port int
		proc string
		want bool
	}{
		{22, "", true},
		{3306, "", true},
		{6379, "redis-server", true},
		{5432, "", true},
		{8080, "", false},
		{8080, "mysqld", true},
		{3000, "node", false},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, IsKnownNonHTTP(c.port, c.proc), "port=%d proc=%q", c.port, c.proc)
	}
}

// TestClassifyDoesNotProbeKnownNonHTTP 钉住「已知非 HTTP 端口不做 TLS 握手」：
// 握手对它们是纯浪费，而且这类服务接了连接就不说话，会顶满握手超时。
func TestClassifyDoesNotProbeKnownNonHTTP(t *testing.T) {
	called := false
	got := Classify(6379, "redis-server", func(int) bool {
		called = true
		return true
	})
	assert.Equal(t, "other", got)
	assert.False(t, called, "已知非 HTTP 端口不该被 TLS 探测")
}

func TestClassifyByProbe(t *testing.T) {
	assert.Equal(t, "https", Classify(8080, "app", func(int) bool { return true }))
	assert.Equal(t, "http", Classify(8080, "app", func(int) bool { return false }))
}

// TestClassifyAddrMatchesPortTable 保证扫描用的分类与端口表是同一份。
func TestClassifyAddrMatchesPortTable(t *testing.T) {
	probed := false
	probe := func(string, time.Duration) bool { probed = true; return false }
	assert.Equal(t, "other", classifyAddr(5432, "10.0.0.5:5432", handshakeTimeout, probe))
	assert.False(t, probed)
	assert.Equal(t, "http", classifyAddr(8080, "10.0.0.5:8080", handshakeTimeout, probe))
	assert.True(t, probed)
}
