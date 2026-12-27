package confirm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// TestProxyConfirmRules 钉住「删映射要弹、扫局域网要弹、其它写操作不弹」。
//
// 这三件事只有 rules.go 一处事实源：漏登记 = 静默执行，多登记 = 每次对话都在弹。
func TestProxyConfirmRules(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
		title        string
	}{
		{http.MethodDelete, "/api/proxy/ports", true, "删除端口映射"},
		{http.MethodPost, "/api/proxy/lan-scan", true, "扫描局域网设备"},
		{http.MethodDelete, "/api/connections/devices", true, "撤销设备"},
		{http.MethodPost, "/api/connections/scan", true, "扫描设备所在网络"},
		// 列举设备、测试映射都不弹（只读）。设备服务相关路由已删除，不应再命中任何规则。
		{http.MethodGet, "/api/connections/devices", false, ""},
		// 改显示名是纯标签、可逆，不弹确认。
		{http.MethodPut, "/api/connections/devices", false, ""},
		{http.MethodPost, "/api/connections/test", false, ""},
		{http.MethodPost, "/api/connections/services", false, ""},
		{http.MethodPut, "/api/connections/services", false, ""},
		{http.MethodDelete, "/api/connections/services", false, ""},
		// 新增 / 修改 / 启停映射不弹（可逆，改回来就行）。
		{http.MethodPost, "/api/proxy/ports", false, ""},
		{http.MethodPut, "/api/proxy/ports", false, ""},
		{http.MethodPut, "/api/proxy/ports/enabled", false, ""},
		{http.MethodPost, "/api/proxy/ports/rebind", false, ""},
		// 客户端交回扫描结果是登录态接口（不带 MCP 令牌），绝不能被拦。
		{http.MethodPost, "/api/proxy/lan-scan-result", false, ""},
		{http.MethodGet, "/api/proxy/lan-scan", false, ""},
	}
	for _, c := range cases {
		rule, got := Match(c.method, c.path)
		assert.Equal(t, c.want, got, "%s %s", c.method, c.path)
		if c.want {
			assert.Equal(t, c.title, rule.Title, "%s %s", c.method, c.path)
		}
	}
}

func TestDescribePortMappingDelete(t *testing.T) {
	orig := portMappingLookup
	t.Cleanup(func() { portMappingLookup = orig })

	portMappingLookup = func(localPort int) (model.ForwardedPort, bool) {
		if localPort != 3000 {
			return model.ForwardedPort{}, false
		}
		return model.ForwardedPort{
			LocalPort: 3000, Port: 3000, Host: "", Name: "dev-server", Direction: model.DirectionForward,
		}, true
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/proxy/ports?port=3000", http.NoBody)
	desc := Describe(Rule{Title: "删除端口映射"}, req)
	assert.Contains(t, desc, "dev-server", "弹窗要说出删的是哪条映射")
	assert.Contains(t, desc, "127.0.0.1:3000", "空 host 要显示成 127.0.0.1")
	assert.Equal(t, 1, strings.Count(desc, "端口映射「dev-server」"), "描述不能重复拼接")

	// 查不到的 localPort 退回编号，不能空着。
	req = httptest.NewRequest(http.MethodDelete, "/api/proxy/ports?port=9999", http.NoBody)
	desc = Describe(Rule{Title: "删除端口映射"}, req)
	assert.Contains(t, desc, "9999")
}

func TestDescribePortMappingReverseShowsDirection(t *testing.T) {
	orig := portMappingLookup
	t.Cleanup(func() { portMappingLookup = orig })

	portMappingLookup = func(int) (model.ForwardedPort, bool) {
		return model.ForwardedPort{
			LocalPort: 2222, Port: 22, Host: "192.168.1.10", Name: "nas", Direction: model.DirectionReverse,
		}, true
	}
	req := httptest.NewRequest(http.MethodDelete, "/api/proxy/ports?port=2222", http.NoBody)
	desc := Describe(Rule{Title: "删除端口映射"}, req)
	assert.Contains(t, desc, "反向")
	assert.Contains(t, desc, "192.168.1.10:22")
}

func TestDescribeLanScan(t *testing.T) {
	body, err := json.Marshal(map[string]any{"where": "client", "cidr": "192.168.1.0/24"})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, "/api/proxy/lan-scan", bytes.NewReader(body))
	require.NoError(t, err)
	desc := Describe(Rule{Title: "扫描局域网设备"}, req)
	assert.Contains(t, desc, "192.168.1.0/24")
	assert.Contains(t, desc, "在线客户端")
	assert.Contains(t, desc, "触发安全策略", "确认卡必须说明扫描的危险性")

	// 缺省值：服务端自己扫，网段写「它的所有网卡所在网段」而不是空着。
	req, err = http.NewRequest(http.MethodPost, "/api/proxy/lan-scan", bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	desc = Describe(Rule{Title: "扫描局域网设备"}, req)
	assert.Contains(t, desc, "服务端")
	assert.Contains(t, desc, "网段")
	assert.Contains(t, desc, "触发安全策略")
}

func TestDescribeConnectionScan(t *testing.T) {
	orig := deviceLookup
	deviceLookup = func(id string) (string, bool) {
		if id == "dev-1" {
			return "办公室开发机", true
		}
		return "", false
	}
	t.Cleanup(func() { deviceLookup = orig })

	body, err := json.Marshal(map[string]any{"device_id": "dev-1", "cidr": "192.168.1.0/24"})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, "/api/connections/scan", bytes.NewReader(body))
	require.NoError(t, err)
	desc := Describe(Rule{Title: "扫描设备所在网络"}, req)
	assert.Contains(t, desc, "办公室开发机", "弹窗要说出是哪台桥接器")
	assert.Contains(t, desc, "192.168.1.0/24")
	assert.Contains(t, desc, "触发安全策略", "确认卡必须说明扫描的危险性")
	assert.LessOrEqual(t, len([]rune(desc)), maxDetailRunes)

	// 空 cidr = 它的全部网卡；查不到名字退回 id。
	body, err = json.Marshal(map[string]any{"device_id": "dev-x"})
	require.NoError(t, err)
	req, err = http.NewRequest(http.MethodPost, "/api/connections/scan", bytes.NewReader(body))
	require.NoError(t, err)
	desc = Describe(Rule{Title: "扫描设备所在网络"}, req)
	assert.Contains(t, desc, "dev-x")
	assert.Contains(t, desc, "所有网卡")
	assert.Contains(t, desc, "触发安全策略")
}
