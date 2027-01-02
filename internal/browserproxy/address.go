package browserproxy

import (
	"net"
	"net/url"
	"strings"
)

// IsServerSideAddress 报告一个网址指向的地址是不是「只有服务端那台机器才看得到」
// 的那类：回环地址（localhost / 127.0.0.0/8 / ::1）、私网段、链路本地、或不带点
// 的内网主机名。
//
// 判定只看字面，不做 DNS 解析：一次导航不该为它多等一次解析，而且把公网域名
// 解析到内网 IP 也算内网会让判定随网络环境漂移。
//
// 用于 browser_navigate 的自动切模式：目标地址是这一类、而目标客户端此刻在
// 客户端模式时，先把它切到服务端模式再导航（见 internal/mcpserver/tools_browser.go）。
func IsServerSideAddress(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
	}
	// 不带点的主机名（intranet、mybox 这类）只可能是内网机器名。
	return !strings.Contains(host, ".")
}
