package apphost

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// outboundManifest 造一份带出站声明的清单，省掉每个用例重复写样板。
func outboundManifest(t *testing.T, svc OutboundService) *Manifest {
	t.Helper()
	return &Manifest{
		ID:           "probe",
		Name:         "Probe",
		Kind:         KindFrontend,
		Capabilities: []string{CapabilityNetFetch},
		Outbound:     map[string]OutboundService{"svc": svc},
	}
}

func TestValidateOutboundAcceptsAReasonableDeclaration(t *testing.T) {
	m := &Manifest{
		ID:           "toolbox",
		Name:         "Toolbox",
		Kind:         KindFrontend,
		Capabilities: []string{CapabilityNetFetch},
		Outbound: map[string]OutboundService{
			"weather": {URL: "https://api.example.com/v1/", Methods: []string{"GET"}},
			"github":  {URL: "https://api.github.com/", Methods: []string{"get", "post"}, Headers: []string{"Authorization", "Accept"}},
		},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("合法的出站声明被拒: %v", err)
	}
}

// TestOutboundRejectsPrivateTargets 是这张能力表的安全边界本身：
// 清单能写内网地址，应用就能借平台打内网。
func TestOutboundRejectsPrivateTargets(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:20000/api/",
		"http://localhost/",
		"http://LOCALHOST/v1/",
		"http://foo.localhost/v1/",
		"http://192.168.1.1/",
		"http://10.0.0.1/",
		"http://172.16.5.4/",
		"http://169.254.169.254/",
		"http://[::1]/",
		"http://0.0.0.0/",
		"http://100.64.0.1/",
	} {
		t.Run(raw, func(t *testing.T) {
			m := outboundManifest(t, OutboundService{URL: raw})
			if err := m.Validate(); err == nil {
				t.Fatalf("%q 指向本机或内网，却被接受", raw)
			}
		})
	}
}

func TestOutboundRejectsMalformedURLs(t *testing.T) {
	cases := map[string]string{
		"no trailing slash":  "https://api.example.com/v1",
		"credentials inline": "https://user:pass@api.example.com/",
		"query in prefix":    "https://api.example.com/v1/?key=1",
		"fragment":           "https://api.example.com/v1/#x",
		"not http":           "ftp://api.example.com/",
		"empty":              "",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			m := outboundManifest(t, OutboundService{URL: raw})
			if err := m.Validate(); err == nil {
				t.Fatalf("%q 应当被拒", raw)
			}
		})
	}
}

func TestOutboundRequiresCapability(t *testing.T) {
	m := outboundManifest(t, OutboundService{URL: "https://api.example.com/"})
	m.Capabilities = nil
	err := m.Validate()
	if err == nil {
		t.Fatal("没有 net.fetch 能力却能声明 outbound")
	}
	if !strings.Contains(err.Error(), CapabilityNetFetch) {
		t.Fatalf("错误信息要点出缺哪个能力，实际: %v", err)
	}
}

func TestOutboundRejectsDuplicateURLs(t *testing.T) {
	m := &Manifest{
		ID:           "dup",
		Name:         "Dup",
		Kind:         KindFrontend,
		Capabilities: []string{CapabilityNetFetch},
		Outbound: map[string]OutboundService{
			"a": {URL: "https://api.example.com/v1/"},
			// 大小写不同但指向同一个地址，也算重复：同一个目标挂两个名字，
			// 改一处漏一处。
			"b": {URL: "https://API.EXAMPLE.COM/v1/"},
		},
	}
	if err := m.Validate(); err == nil {
		t.Fatal("两条声明指向同一地址却通过了")
	}
}

func TestOutboundRejectsBadNames(t *testing.T) {
	for _, name := range []string{"", "Upper", "with space", "trailing-", "-leading", strings.Repeat("a", 70)} {
		m := &Manifest{
			ID:           "n",
			Name:         "N",
			Kind:         KindFrontend,
			Capabilities: []string{CapabilityNetFetch},
			Outbound:     map[string]OutboundService{name: {URL: "https://api.example.com/"}},
		}
		if err := m.Validate(); err == nil {
			t.Fatalf("服务名 %q 应当被拒", name)
		}
	}
}

func TestOutboundRejectsDangerousMethodsAndHeaders(t *testing.T) {
	t.Run("CONNECT", func(t *testing.T) {
		m := outboundManifest(t, OutboundService{URL: "https://api.example.com/", Methods: []string{"CONNECT"}})
		if err := m.Validate(); err == nil {
			t.Fatal("CONNECT 应当被拒：它是建隧道")
		}
	})
	t.Run("TRACE", func(t *testing.T) {
		m := outboundManifest(t, OutboundService{URL: "https://api.example.com/", Methods: []string{"TRACE"}})
		if err := m.Validate(); err == nil {
			t.Fatal("TRACE 应当被拒")
		}
	})
	for _, h := range []string{"Cookie", "cookie", "Host", "X-ClawBench-Token", "Transfer-Encoding"} {
		t.Run("header "+h, func(t *testing.T) {
			m := outboundManifest(t, OutboundService{URL: "https://api.example.com/", Headers: []string{h}})
			if err := m.Validate(); err == nil {
				t.Fatalf("请求头 %q 应当被拒", h)
			}
		})
	}
}

func TestOutboundRejectsUnknownFields(t *testing.T) {
	// LoadManifest 开了 DisallowUnknownFields；这条确认它在出站段里也生效。
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	body := `{
	  "id": "x", "name": "X", "kind": "frontend",
	  "capabilities": ["net.fetch"],
	  "outbound": {"a": {"url": "https://api.example.com/", "timeout": 5}}
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("出站段里的未知字段应当被拒（写错了却静默忽略会让人以为生效了）")
	}
}

func TestIsPrivateHostTable(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.1.2.3", true},
		{"localhost", true},
		{"LocalHost.", true},
		{"x.localhost", true},
		{"::1", true},
		{"[::1]", true},
		{"10.1.2.3", true},
		{"172.20.1.1", true},
		{"192.168.0.9", true},
		{"169.254.169.254", true},
		{"0.0.0.0", true},
		{"100.64.1.1", true},
		{"224.0.0.1", true},
		{"fe80::1", true},
		{"fc00::1", true},
		// 公网与普通域名应当放行。
		{"8.8.8.8", false},
		{"1.1.1.1", false},
		{"api.example.com", false},
		{"", true},
	}
	for _, c := range cases {
		if got := IsPrivateHost(c.host); got != c.want {
			t.Errorf("IsPrivateHost(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

// TestPrivateAddrRejectsResolvedPrivate 覆盖"装上时解析到公网、跑起来解析到内网"。
func TestPrivateAddrRejectsResolvedPrivateIPs(t *testing.T) {
	private := []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "169.254.169.254", "::1", "0.0.0.0", "fe80::1"}
	for _, s := range private {
		if !PrivateAddr(net.ParseIP(s)) {
			t.Errorf("PrivateAddr(%s) = false，应当拒绝", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2001:4860:4860::8888"} {
		if PrivateAddr(net.ParseIP(s)) {
			t.Errorf("PrivateAddr(%s) = true，公网地址应当放行", s)
		}
	}
}

func TestPathEscapes(t *testing.T) {
	for _, p := range []string{"../admin", "a/../../b", "//evil.com/", `a\b`, "%2e%2e/x", "%2f%2f", "x%5cy"} {
		if !PathEscapes(p) {
			t.Errorf("PathEscapes(%q) = false，应当判为逃逸", p)
		}
	}
	for _, p := range []string{"", "now", "repos/foo/bar", "v1/users/42"} {
		if PathEscapes(p) {
			t.Errorf("PathEscapes(%q) = true，正常路径不该被拒", p)
		}
	}
}
