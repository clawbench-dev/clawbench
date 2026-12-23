package lanscan

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

// Interface 是一张本机网卡的一个 IPv4 地址连同它所在网段。
//
// CIDR 就是扫描范围（"192.168.1.0/24"）；Default 标记自动选中的那张。
type Interface struct {
	Name    string `json:"name"`
	IP      string `json:"ip"`
	CIDR    string `json:"cidr"`
	Default bool   `json:"default"`
}

// virtualIfPrefixes 是常见虚拟网卡的名字前缀。它们通常不是「用户想扫的那个
// 局域网」，所以自动选网卡时排在物理网卡之后（但仍出现在下拉里，用户能选）。
var virtualIfPrefixes = []string{
	"docker", "veth", "br-", "virbr", "vmnet", "vboxnet", "tun", "tap",
	"utun", "wg", "tailscale", "zt", "ztnl", "lo",
}

func looksVirtual(name string) bool {
	lower := strings.ToLower(name)
	for _, p := range virtualIfPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// Interfaces 枚举本机所有可扫描的网卡地址（IPv4、非回环、非链路本地）。
//
// 自动选中的那张（Default=true）按这个顺序挑：
//
//  1. 有私有地址（10/8、172.16/12、192.168/16）且名字不像虚拟网卡；
//  2. 有私有地址（哪怕名字像虚拟网卡，比如 wg0 上的内网地址）；
//  3. 其它非回环 IPv4（公网地址的机器）；
//  4. 一张都没有 → 返回空切片（不是错误：没有可扫的网卡是正常状态，
//     调用方据此回一句「没有可扫描的网段」）。
func Interfaces() []Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]Interface, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			cidr := cidrOf(ip4, ipNet.Mask)
			if cidr == "" {
				continue
			}
			out = append(out, Interface{Name: iface.Name, IP: ip4.String(), CIDR: cidr})
		}
	}
	markDefault(out)
	return out
}

// cidrOf 把「地址 + 掩码」写成网段（"192.168.1.0/24"）。
// 掩码不是 IPv4 长度（/32 之类会被 Mask.Size 归一到 32）时返回空串。
func cidrOf(ip net.IP, mask net.IPMask) string {
	ones, bits := mask.Size()
	if bits != 32 || ones <= 0 || ones > 32 {
		return ""
	}
	network := ip.Mask(mask)
	if network == nil {
		return ""
	}
	return fmt.Sprintf("%s/%d", network.String(), ones)
}

// markDefault 挑出自动选中的那张网卡并打标。就地改 list。
func markDefault(list []Interface) {
	if len(list) == 0 {
		return
	}
	best := -1
	// 优先级：私有+非虚拟 > 私有 > 其它；同优先级取先出现的。
	bestRank := 100
	for i, iface := range list {
		rank := rankOf(iface)
		if rank < bestRank {
			best, bestRank = i, rank
		}
	}
	if best >= 0 {
		list[best].Default = true
	}
}

func rankOf(iface Interface) int {
	ip := net.ParseIP(iface.IP)
	private := ip != nil && ip.IsPrivate()
	switch {
	case private && !looksVirtual(iface.Name):
		return 0
	case private:
		return 1
	default:
		return 2
	}
}

// DefaultCIDR 返回自动选中的那张网卡的网段；没有网卡时返回空串。
func DefaultCIDR() string {
	for _, iface := range Interfaces() {
		if iface.Default {
			return iface.CIDR
		}
	}
	return ""
}

// AllCIDRs 返回本机所有可扫描网卡的网段（去重，自动选中的那张排最前）。
// 空切片表示没有可扫的网卡。
func AllCIDRs() []string {
	ifaces := Interfaces()
	out := make([]string, 0, len(ifaces))
	seen := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Default {
			if !seen[iface.CIDR] {
				seen[iface.CIDR] = true
				out = append(out, iface.CIDR)
			}
			break
		}
	}
	for _, iface := range ifaces {
		if seen[iface.CIDR] {
			continue
		}
		seen[iface.CIDR] = true
		out = append(out, iface.CIDR)
	}
	return out
}

// ValidateCIDR 报告 cidr 是不是本机某张网卡的网段，返回规范化后的写法。
//
// 只允许扫本机某张网卡所在的网段：这个东西很容易被当成「扫别人内网」的工具，
// 所以不接受手填任意网段。空串表示「用自动选中的那张」。
func ValidateCIDR(cidr string) (string, error) {
	if strings.TrimSpace(cidr) == "" {
		def := DefaultCIDR()
		if def == "" {
			return "", errors.New("no scannable network interface on this machine")
		}
		return def, nil
	}
	want, err := normalizeCIDR(cidr)
	if err != nil {
		return "", err
	}
	for _, iface := range Interfaces() {
		if iface.CIDR == want {
			return want, nil
		}
	}
	return "", fmt.Errorf("subnet %s is not one of this machine's interface subnets", cidr)
}

// normalizeCIDR 把 "192.168.1.5/24" 这类主机地址归一成网段写法
// （"192.168.1.0/24"），并拒掉非法输入。
func normalizeCIDR(cidr string) (string, error) {
	ip, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return "", fmt.Errorf("invalid subnet (expected something like 192.168.1.0/24): %w", err)
	}
	ip4 := ip.To4()
	if ip4 == nil || ipNet == nil {
		return "", fmt.Errorf("only IPv4 subnets are supported: %s", cidr)
	}
	ones, bits := ipNet.Mask.Size()
	if bits != 32 || ones <= 0 {
		return "", fmt.Errorf("invalid subnet: %s", cidr)
	}
	return fmt.Sprintf("%s/%d", ip4.Mask(ipNet.Mask).String(), ones), nil
}
