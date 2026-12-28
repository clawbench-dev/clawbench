// Package lanscan 是「扫局域网里的设备」这件事的纯扫描实现：固定端口清单 +
// TCP 连接探测（scan.go）、网卡与网段枚举（interfaces.go）、端口分类
// （ports.go）。它不依赖任何服务端内部包，桥接器（cmd/bridge）直接就引这一个
// 包，所以这里不能长回对 internal/ws 的依赖。
//
// 「客户端代扫的中转」（服务端推 WS 事件给一台在线客户端、等结果交回）在子包
// internal/lanscan/broker 里：那部分只有服务端用，且要引 internal/ws（进而拖进
// ai / i18n / yaml / 图片解码器，让桥接器凭空胖 1~2 MB）。两者分家就是那次的
// 结果，新加的东西按「桥接器用不用得上」决定放哪边。
//
// 端口清单在四端各写一份（服务端 Go / 桌面 Electron / 安卓 / 鸿蒙），由
// testdata/ports_corpus.json 钉住一致性：任何一端单独加了端口，那一端的测试就红。
// 这是刻意的重复——客户端扫描不可能回服务端来查清单（离线就扫不了）。
package lanscan

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"time"
)

// probePorts 是扫描要试的端口。挑的是「局域网设备上最常见会开的服务」：
// SSH(22)、HTTP(S)(80/443)、开发服务器(3000/5173/8000/8080/8081/8443/9000)、
// 数据库(3306/5432/6379/27017)、常见后台(3389/5000/5001/7000/8000/8888/9090)。
//
// 加一条端口必须在四端各加一次并同步 testdata/ports_corpus.json，否则测试红。
var probePorts = []int{
	22, 80, 443,
	3000, 3001,
	3306, 3389,
	5000, 5001, 5173, 5432, 6379,
	7000, 8000, 8001,
	8080, 8081, 8443, 8888,
	9000, 9090,
	27017,
}

// Ports 返回探测端口清单的副本。返回副本而不是切片本身：调用方排序/过滤
// 不该改到这份共享清单。
func Ports() []int {
	out := make([]int, len(probePorts))
	copy(out, probePorts)
	return out
}

// 已知不跑 HTTP 的端口（按端口号）与进程名关键词。
//
// 这张表的意义：这类端口直接标 other，不做 TLS 握手——握手对它们是纯浪费，而
// 一个「接了就挂起」的服务（SSH、MySQL）会把握手超时顶满。
var nonHTTPPorts = map[int]bool{
	21:    true, // FTP
	22:    true, // SSH
	25:    true, // SMTP
	465:   true, // SMTPS
	587:   true, // SMTP submission
	2222:  true, // SSH（常见改口）
	3306:  true, // MySQL
	5432:  true, // PostgreSQL
	6379:  true, // Redis
	27017: true, // MongoDB
}

var nonHTTPProcessNames = []string{
	"ssh", "sshd", "mysql", "mysqld", "postgres", "redis", "mongod",
}

// IsKnownNonHTTP 报告某个端口（按端口号或进程名）是不是已知不跑 HTTP。
// 本机扫描能拿到进程名，局域网扫描拿不到（只能看端口号）。
func IsKnownNonHTTP(port int, processName string) bool {
	if nonHTTPPorts[port] {
		return true
	}
	name := strings.ToLower(processName)
	for _, kw := range nonHTTPProcessNames {
		if strings.Contains(name, kw) {
			return true
		}
	}
	return false
}

// Classify 判断一个端口说的是 http、https 还是 other。
// probe 只在「不是已知非 HTTP 端口」时才问（它做一次 TLS 握手）。
func Classify(port int, processName string, probe func(int) bool) string {
	if IsKnownNonHTTP(port, processName) {
		return "other"
	}
	if probe(port) {
		return "https"
	}
	return "http"
}

// 探测的时间预算。三者都调得很短是有意的：局域网里一台不在线的机器，
// 在 ARP 超时前最多吃掉 300ms，而一次扫描要打 254×22 个目标。
const (
	// dialTimeout 是一条 TCP 连接的超时。
	dialTimeout = 300 * time.Millisecond
	// handshakeTimeout 是 TLS 握手的超时（只有在端口连上了才会走这一步）。
	handshakeTimeout = 500 * time.Millisecond
)

// dialFunc 拨一个地址，成功即关掉连接。注入是为了让测试不打真网络。
type dialFunc func(addr string, timeout time.Duration) bool

// probeFunc 判断某地址上的 TLS 握手是否成得下来。
type probeFunc func(addr string, timeout time.Duration) bool

// dialTCP 是生产用的 dialFunc。
func dialTCP(addr string, timeout time.Duration) bool {
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// tlsProbe 是生产用的 probeFunc：连上后直接开始 TLS 握手。
func tlsProbe(addr string, timeout time.Duration) bool {
	ctx := context.Background()
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()

	tlsConn := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
	_ = conn.SetDeadline(time.Now().Add(timeout))
	return tlsConn.HandshakeContext(ctx) == nil
}

// ScanAddr 是探测某个 addr 的判定：先查已知非 HTTP 表，再握手。
//
// 抽成一个函数是为了让「端口分类」这件事在 scan.go 与测试里只有一份。
func classifyAddr(port int, addr string, tlsTimeout time.Duration, probe probeFunc) string {
	if IsKnownNonHTTP(port, "") {
		return "other"
	}
	if probe(addr, tlsTimeout) {
		return "https"
	}
	return "http"
}

// addrFor 拼 host:port。用 net.JoinHostPort 而不是 fmt.Sprintf("%s:%d")：
// IPv6 地址要加方括号。
func addrFor(host string, port int) string {
	return net.JoinHostPort(host, fmt.Sprintf("%d", port))
}
