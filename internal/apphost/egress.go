package apphost

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// 出站访问的范围判定。
//
// 这一份代码是整个 net.fetch 能力的边界所在：清单是用户手写的，可以写
// `http://127.0.0.1:20000/api/...` 去绕过能力白名单直接打平台自己的接口，
// 也可以写内网地址去碰局域网设备。所以地址必须是"公网可达"的，且**安装时与
// 拨号时各查一次**——只查安装时挡不住 DNS rebinding（装上时解析到公网 IP，
// 跑起来解析到 127.0.0.1）。

// loopbackNames 是只在本机有意义的主机名。
//
// 它们不需要解析就能判定：写成这些名字的应用要的必然是这一台机器。
var loopbackNames = map[string]bool{
	"localhost":     true,
	"ip6-localhost": true,
	"ip6-loopback":  true,
}

// IsPrivateHost 报告 host（主机名或 IP 字面量）是否指向本机或私有网络。
//
// 它只做**词法**判断，不解析域名：安装校验不能联网（装一个应用不该依赖 DNS
// 可用），而"域名解析到哪"这件事必须在真正拨号时按 IP 再判一次（见
// PrivateAddr）。
func IsPrivateHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" {
		return true
	}
	// 去掉可能带的端口（清单里的 url 通常不带端口，但不能假定）。
	if hostPart, _, err := net.SplitHostPort(h); err == nil {
		h = hostPart
	}
	h = strings.Trim(h, "[]")
	// 去掉末尾的点："localhost." 与 "localhost" 是同一个名字。
	h = strings.TrimSuffix(h, ".")

	if loopbackNames[h] {
		return true
	}
	// "foo.localhost" 整段都指向回环（RFC 6761）。
	if strings.HasSuffix(h, ".localhost") {
		return true
	}

	ip := net.ParseIP(h)
	if ip == nil {
		// 不是 IP 字面量：是域名。词法上判不出它解析到哪，交给拨号时的
		// PrivateAddr 兜底，这里放行。
		return false
	}
	return PrivateAddr(ip)
}

// PrivateAddr 报告一个**已解析**的 IP 是否属于不许出站的地址范围。
//
// 与 IsPrivateHost 的分工：那个判"写下来的名字"，这个判"真正连过去的地址"。
// 两者都要用——只用前者挡不住 DNS rebinding，只用后者会让安装校验依赖网络。
func PrivateAddr(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if ip.IsPrivate() {
		return true
	}
	// 云厂商元数据地址 169.254.169.254 落在链路本地段里，上面已挡；
	// 这里补一段 IPv4 的"本网络"与保留段。
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 {
			return true
		}
		// 100.64.0.0/10 运营商级 NAT，常见于内网穿透。
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
	}
	// 组播不需要出站访问。
	if ip.IsMulticast() {
		return true
	}
	return false
}

// ValidateOutboundURL 校验一条出站声明的地址。
//
// 返回的错误是给写清单的人看的：要说清哪一处不对、为什么。
func ValidateOutboundURL(field, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%s is required", field)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%s %q is not a valid URL", field, raw)
	}
	if u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS {
		return fmt.Errorf("%s %q must use http or https", field, raw)
	}
	if u.Host == "" {
		return fmt.Errorf("%s %q has no host", field, raw)
	}
	// 地址是**前缀**，必须能以 `/` 结尾才能安全地往后拼片段。写成
	// "https://api.example.com/v1" 会让人以为能拼 "now"，实际拼出
	// "v1now"——这种错必须装的时候就报出来。
	if !strings.HasSuffix(u.Path, "/") {
		return fmt.Errorf("%s %q must end with / (it is a prefix, not a full address)", field, raw)
	}
	// 凭据写在清单里等于写死一个共享密钥，并随应用目录一起被拷走。
	if u.User != nil {
		return fmt.Errorf("%s %q must not carry credentials (user:pass@)", field, raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s %q must not carry a query or fragment (the caller supplies them)", field, raw)
	}
	if IsPrivateHost(u.Hostname()) {
		return fmt.Errorf("%s %q points at this machine or a private network", field, raw)
	}
	return nil
}

// PathEscapes 报告一段由调用方给的路片段会不会逃出前缀。
//
// 与 validateCardReadPath 同一套理由：URL 解析器会把 %2e / %2f / %5c 还原成
// 点段与分隔符，"v1/" + "../../admin" 能拼出别的主机路径。
func PathEscapes(p string) bool {
	lower := strings.ToLower(p)
	for _, bad := range []string{"..", "//", "\\", "%2e", "%2f", "%5c"} {
		if strings.Contains(lower, bad) {
			return true
		}
	}
	return false
}
