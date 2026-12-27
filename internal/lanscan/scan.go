package lanscan

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// 一次扫描的规模上限。
const (
	// maxAddresses 是一次扫描最多打的地址数（一个 /24 是 254 台）。
	//
	// 掩码比 /24 宽（/16 之类）时只打该网段的前 254 台并把 Truncated 置位：
	// 一个 /16 有 65534 个地址，全量打过去要几分钟，还容易被当成扫描器。
	maxAddresses = 254
	// concurrency 是同时在飞的连接数。
	//
	// 254 台 × 22 个端口 = 5588 个探测目标；最坏情况（一台都不在线，全部等
	// 到超时）下 5588/256×300ms ≈ 6.5 秒，落在总预算里。
	concurrency = 256
	// TotalBudget 是一次扫描的总时长上限。到点返回已经扫到的部分结果
	// （Truncated 为 true），不报错、不挂起。
	TotalBudget = 15 * time.Second
)

// 下面两个是上面两个上限的运行时副本：写成变量只为了让测试把它们压到
// 毫秒级 / 小并发（时长与并发数本身跟行为无关，真等 15 秒会把单测拖成
// 分钟级）。生产路径只读不改。
var (
	totalBudget = TotalBudget
	inFlight    = concurrency
)

// Port 是一个探明的端口。
type Port struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"` // "http" | "https" | "other"
}

// Device 是一台扫到的设备（有至少一个探测端口通）。
type Device struct {
	IP    string `json:"ip"`
	Ports []Port `json:"ports"`
}

// Result 是一次扫描的结果。
//
// 这个形状是前后端与三端原生层共用的 JSON 约定：桌面、安卓、鸿蒙各自产出
// 同样字段的对象，前端只认这份字段名。
type Result struct {
	Subnet    string   `json:"subnet"`
	Subnets   []string `json:"subnets,omitempty"`
	Scanned   int      `json:"scanned"`
	Truncated bool     `json:"truncated"`
	ElapsedMs int64    `json:"elapsed_ms"`
	Devices   []Device `json:"devices"`
}

var ErrScanInProgress = errors.New("a LAN scan is already running, try again later")

var scanGate = make(chan struct{}, 1)

// Scan 扫本机的局域网：cidr 为空 = 依次扫本机所有网卡所在的网段（结果合并），
// cidr 非空 = 只扫该网段（必须是本机某张网卡的网段）。
// 同一进程只允许一轮扫描，避免多轮各自启动 256 个探测任务而叠加资源占用。
//
// 只做 TCP 连接探测：连上即认为这台设备开着这个服务，不做 ping、不做 mDNS。
func Scan(ctx context.Context, cidr string) (Result, error) {
	select {
	case scanGate <- struct{}{}:
		defer func() { <-scanGate }()
	default:
		return Result{}, ErrScanInProgress
	}
	targets, err := scanTargets(cidr)
	if err != nil {
		return Result{}, err
	}
	// One budget for the whole scan, shared by every subnet: a machine with N
	// NICs must not get N × TotalBudget. (Nested subnets on two NICs — e.g.
	// 10.0.0.0/16 and 10.0.0.0/24 — would otherwise also dial the same address
	// twice and count it twice in Scanned.)
	budgetCtx, cancel := context.WithTimeout(ctx, totalBudget)
	defer cancel()
	// Addresses already queued by an earlier subnet are dropped from later ones,
	// so Scanned counts each address once.
	targets = dedupeTargets(targets)
	var out Result
	for _, target := range targets {
		mergeResult(&out, scanOne(budgetCtx, target))
	}
	return out, nil
}

// dedupeTargets drops hosts already claimed by an earlier target, keeping each
// target's order. Two NICs on nested subnets (10.0.0.0/16 and 10.0.0.0/24) would
// otherwise dial the same address twice and count it twice in Scanned.
func dedupeTargets(targets []scanTarget) []scanTarget {
	seen := make(map[string]bool)
	for i := range targets {
		hosts := make([]string, 0, len(targets[i].hosts))
		for _, h := range targets[i].hosts {
			if seen[h] {
				continue
			}
			seen[h] = true
			hosts = append(hosts, h)
		}
		targets[i].hosts = hosts
	}
	return targets
}

// scanTarget 是一个要扫的网段及它要打的地址。
type scanTarget struct {
	subnet string
	hosts  []string
	// truncated 为 true 表示网段比 /24 宽、地址被裁到前 maxAddresses 个。
	truncated bool
}

// scanTargets 把请求解析成要扫的网段列表：空 cidr = 本机所有网卡网段
// （自动选中的那张排第一），否则校验后只扫那一个。
func scanTargets(cidr string) ([]scanTarget, error) {
	var subnets []string
	if strings.TrimSpace(cidr) == "" {
		subnets = AllCIDRs()
		if len(subnets) == 0 {
			return nil, errors.New("no scannable network interface on this machine")
		}
	} else {
		valid, err := ValidateCIDR(cidr)
		if err != nil {
			return nil, err
		}
		subnets = []string{valid}
	}
	out := make([]scanTarget, 0, len(subnets))
	for _, subnet := range subnets {
		hosts, err := subnetAddresses(subnet)
		if err != nil {
			return nil, err
		}
		truncated := false
		if len(hosts) > maxAddresses {
			hosts = hosts[:maxAddresses]
			truncated = true
		}
		out = append(out, scanTarget{subnet: subnet, hosts: hosts, truncated: truncated})
	}
	return out, nil
}

// scanOne 扫一个网段。Subnet 写本次网段的 CIDR。
func scanOne(ctx context.Context, target scanTarget) Result {
	res, _ := scanHosts(ctx, target.subnet, target.hosts, Ports(), dialTCP, tlsProbe)
	// 地址被裁掉时，即使没到总时长上限也要告诉调用方「没扫全」。
	res.Truncated = res.Truncated || target.truncated
	return res
}

// mergeResult 把一个网段的结果并进总结果：设备按 ip 去重合并端口，
// scanned 相加（Scan 已按地址去重，所以同一地址不会计两次），
// truncated 取或；Subnets 记实际扫的网段，Subnet 保留第一个。
func mergeResult(out *Result, res Result) {
	if res.Subnet != "" && !containsString(out.Subnets, res.Subnet) {
		out.Subnets = append(out.Subnets, res.Subnet)
	}
	if out.Subnet == "" {
		out.Subnet = res.Subnet
	}
	out.Scanned += res.Scanned
	out.Truncated = out.Truncated || res.Truncated
	out.ElapsedMs += res.ElapsedMs
	if len(res.Devices) == 0 {
		return
	}
	if len(out.Devices) == 0 {
		out.Devices = res.Devices
		return
	}
	byIP := make(map[string]int, len(out.Devices))
	for i, d := range out.Devices {
		byIP[d.IP] = i
	}
	for _, d := range res.Devices {
		if idx, ok := byIP[d.IP]; ok {
			out.Devices[idx].Ports = mergePorts(out.Devices[idx].Ports, d.Ports)
			continue
		}
		byIP[d.IP] = len(out.Devices)
		out.Devices = append(out.Devices, d)
	}
	sort.Slice(out.Devices, func(i, j int) bool {
		return binaryAddr(net.ParseIP(out.Devices[i].IP)) < binaryAddr(net.ParseIP(out.Devices[j].IP))
	})
}

func mergePorts(a, b []Port) []Port {
	seen := make(map[int]bool, len(a))
	for _, p := range a {
		seen[p.Port] = true
	}
	for _, p := range b {
		if !seen[p.Port] {
			a = append(a, p)
		}
	}
	return a
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// subnetAddresses 列出一个网段里要打的地址：去掉网络号与广播地址
// （a.b.c.0 与 a.b.c.255）。
//
// /31 与 /32 没有「网络号与广播地址」这两个特殊地址，按 RFC 3021 全部可用：
// /32 是 1 个，/31 是 2 个。少这一条会算出 0 个地址，扫描看起来是「什么都没扫到」。
func subnetAddresses(cidr string) ([]string, error) {
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, fmt.Errorf("invalid subnet: %w", err)
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return nil, fmt.Errorf("only IPv4 subnets are supported: %s", cidr)
	}
	ones, bits := ipNet.Mask.Size()
	if bits != 32 {
		return nil, fmt.Errorf("invalid subnet: %s", cidr)
	}

	base := ip4.Mask(ipNet.Mask)
	// 网段内地址总数 2^(32-ones)。
	total := uint64(1) << uint(32-ones)
	out := make([]string, 0, maxAddresses)
	// 起止下标：/31、/32 全要；其余去掉首尾（网络号与广播地址）。
	start, end := uint64(1), total-1
	if ones >= 31 {
		start, end = 0, total
	}
	baseNum := binaryAddr(base)
	for i := start; i < end && len(out) < maxAddresses+1; i++ {
		out = append(out, numToIP(baseNum+i).String())
	}
	return out, nil
}

func binaryAddr(ip net.IP) uint64 {
	v := ip.To4()
	if v == nil {
		return 0
	}
	return uint64(v[0])<<24 | uint64(v[1])<<16 | uint64(v[2])<<8 | uint64(v[3])
}

func numToIP(n uint64) net.IP {
	// n is a 32-bit IPv4 address built by binaryAddr; each shift selects one byte.
	return net.IPv4(byte(n>>24), byte(n>>16), byte(n>>8), byte(n)) //nolint:gosec // shifts mask each byte of a 32-bit IPv4 address
}

// scanHosts 是真正的探测循环。hosts 与 ports 都显式传进来，测试可以只打
// 127.0.0.1 上的一个真监听端口。
//
// 返回的 Result.Truncated 只在「总时长到点、还有探测没做完」时为 true。
func scanHosts(
	ctx context.Context,
	subnet string,
	hosts []string,
	ports []int,
	dial dialFunc,
	probe probeFunc,
) (Result, error) {
	started := time.Now()
	budgetCtx, cancel := context.WithTimeout(ctx, totalBudget)
	defer cancel()

	type job struct {
		host string
		port int
	}
	jobs := make(chan job)

	var mu sync.Mutex
	found := make(map[string][]Port) // ip → 探明的端口
	scanned := make(map[string]bool) // 至少在总预算内被探过一轮的地址

	var wg sync.WaitGroup
	for range inFlight {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				addr := addrFor(j.host, j.port)
				ok := dial(addr, dialTimeout)
				if !ok {
					continue
				}
				proto := classifyAddr(j.port, addr, handshakeTimeout, probe)
				mu.Lock()
				found[j.host] = append(found[j.host], Port{Port: j.port, Protocol: proto})
				mu.Unlock()
			}
		}()
	}

	truncated := false
sendLoop:
	for _, host := range hosts {
		for _, port := range ports {
			select {
			case <-budgetCtx.Done():
				// 预算用尽：不再派新活，等已经派出去的收尾。
				truncated = true
				break sendLoop
			default:
			}
			jobs <- job{host: host, port: port}
		}
		mu.Lock()
		scanned[host] = true
		mu.Unlock()
	}
	close(jobs)
	wg.Wait()

	res := Result{
		Subnet:    subnet,
		Scanned:   len(scanned),
		Truncated: truncated,
		ElapsedMs: time.Since(started).Milliseconds(),
		Devices:   devicesFrom(found),
	}
	return res, nil
}

// devicesFrom 把 ip → 端口 的映射整理成排序过的设备列表。
func devicesFrom(found map[string][]Port) []Device {
	out := make([]Device, 0, len(found))
	for ip, ports := range found {
		if len(ports) == 0 {
			continue
		}
		sort.Slice(ports, func(i, j int) bool { return ports[i].Port < ports[j].Port })
		out = append(out, Device{IP: ip, Ports: ports})
	}
	sort.Slice(out, func(i, j int) bool {
		return binaryAddr(net.ParseIP(out[i].IP)) < binaryAddr(net.ParseIP(out[j].IP))
	})
	return out
}
