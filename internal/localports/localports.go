// Package localports 是「读这台机器上正在监听端口的进程」的纯本机检测实现：
// 枚举本机 TCP LISTEN 端口 + 进程名 + 协议分类（http / https / other）。
//
// 三处共用这一份：服务端的 `GET /api/proxy/detect`（portregistry 调它）、
// 独立桥接器 `clawbench-bridge` 的 `listen_ports` 设备命令（cmd/bridge 调它）。
// 桌面客户端另有一份等价的 Node 实现（desktop/src/main/localPorts.ts）——
// 读本机端口必须在各自机器上做，不可能经网络回服务端来问。
//
// 依赖方向：只引 internal/lanscan（端口分类表）与 internal/platform（Windows
// 隐藏子进程控制台窗口），桥接器直接引本包，所以这里不能再长别的依赖。
package localports

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/lanscan"
	"clawbench/internal/platform"
)

// DetectedPort 是一个本机正在监听的端口，连同占用它的进程与协议。
type DetectedPort struct {
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"`    // "http", "https", or "other" (non-HTTP like SSH)
	ProcessName string `json:"processName"` // Name of the process listening on this port
	ProcessArgs string `json:"processArgs"` // Partial command-line arguments
}

// detectedPortInfo is an internal type for platform-specific scan results.
type detectedPortInfo struct {
	Port        int
	ProcessName string
	ProcessArgs string
}

// TLS probe tuning. The probe target is always loopback, where a real handshake
// completes in well under a millisecond, so these are generous by orders of
// magnitude. They must stay short because ports that accept TCP but never speak
// TLS (a very common shape — dev-server worker pools and ephemeral listeners)
// burn the full handshake timeout each. A busy host can expose 100+ listening
// ports, so a long per-port timeout multiplies straight into the request
// latency the UI waits on.
const (
	// ProbeConcurrency is the number of ports probed in parallel.
	ProbeConcurrency = 32
	// DialTimeout bounds establishing the TCP connection.
	DialTimeout = 500 * time.Millisecond
	// HandshakeTimeout bounds the TLS handshake that follows.
	HandshakeTimeout = 500 * time.Millisecond
)

// tlsProbe reports whether a loopback port speaks TLS. Injected so tests can
// observe and control probing without touching the network.
type tlsProbe func(port int) bool

// detectSem bounds the TOTAL number of concurrent TLS probes across every
// in-flight scan, not just within one request — N simultaneous calls would
// otherwise each fan out to the per-call worker count. Mirrors thumbDecodeSem
// in internal/handler/file_thumb.go.
var detectSem = make(chan struct{}, ProbeConcurrency)

// classifyPorts determines the protocol of every detected port, probing in
// parallel with a bounded worker pool.
//
// Each goroutine writes only its own result[i], so no mutex is needed. Input
// order is preserved because the index is the loop index, not completion order.
func classifyPorts(infos []detectedPortInfo, probe tlsProbe) []DetectedPort {
	result := make([]DetectedPort, len(infos))
	var wg sync.WaitGroup

	for i, p := range infos {
		wg.Add(1)
		go func(i int, p detectedPortInfo) {
			defer wg.Done()
			detectSem <- struct{}{}
			defer func() { <-detectSem }()
			result[i] = DetectedPort{
				Port:        p.Port,
				Protocol:    classifyPort(p.Port, p.ProcessName, probe),
				ProcessName: p.ProcessName,
				ProcessArgs: p.ProcessArgs,
			}
		}(i, p)
	}

	wg.Wait()
	return result
}

// portSource 读本机监听端口（平台原语）。换成变量只为了让测试注入假数据。
var portSource = detectPlatformSource

// 下面四个是读本机状态的原语，换成变量只为了让测试注入假数据（不碰真的 /proc 与
// 子进程）。生产实现就是标准库的直接调用。
var (
	runCommand = func(name string, args ...string) ([]byte, error) {
		cmd := exec.Command(name, args...)
		platform.HideWindow(cmd)
		return cmd.Output()
	}
	readFile = os.ReadFile
	readDir  = os.ReadDir
	readlink = os.Readlink
	hostGOOS = func() string { return runtime.GOOS }
)

// detectPlatformSource reads the listening sockets from the OS's own source
// (a warning is logged and nil returned on an unsupported platform).
func detectPlatformSource() []detectedPortInfo {
	return detectPlatformSourceFor(hostGOOS())
}

// detectPlatformSourceFor 是 detectPlatformSource 的 OS 参数化版本：真入口传
// runtime.GOOS，测试可以传任何平台名，把三个平台的解析路径都跑到。
func detectPlatformSourceFor(goos string) []detectedPortInfo {
	switch goos {
	case "linux":
		return parseProcNetTCP()
	case "darwin":
		return parseLsof()
	case "windows":
		return parseNetstat()
	default:
		slog.Warn("port auto-detection not supported on this OS", slog.String("os", goos))
		return nil
	}
}

// Detect returns a list of TCP ports currently in LISTEN state on this machine,
// sorted by port number, with each port probed to determine whether it speaks
// TLS (https). excludePort (0 = none) drops one port — the caller's own
// listening port, which nobody wants to forward to itself.
//
// Returns nil when the OS is not supported or the platform source is unreadable
// (a warning is logged; the caller answers "nothing found" rather than failing).
func Detect(excludePort int) []DetectedPort {
	portInfos := portSource()

	filtered := make([]detectedPortInfo, 0, len(portInfos))
	seen := make(map[int]bool, len(portInfos))
	for _, p := range portInfos {
		if p.Port > 0 && p.Port <= 65535 && p.Port != excludePort && !seen[p.Port] {
			seen[p.Port] = true
			filtered = append(filtered, p)
		}
	}

	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].Port < filtered[j].Port
	})

	// Classify each port (parallel: the TLS probe dominates the scan latency)
	return classifyPorts(filtered, detectTLS)
}

// classifyPort determines the protocol of a listening port.
// Known non-HTTP ports (SSH, MySQL, Redis, etc.) are marked as "other"
// since they cannot be forwarded through an HTTP proxy/browser.
// probe is only consulted for ports that survive the known-service checks.
//
// The table lives in internal/lanscan and is shared with the LAN scan: both
// answer the same question ("does this port speak HTTP?") and a port known to
// be non-HTTP must be treated the same way on both paths.
func classifyPort(port int, processName string, probe tlsProbe) string {
	return lanscan.Classify(port, processName, probe)
}

// detectTLS attempts a TLS handshake to determine if a port speaks HTTPS.
// The target is always loopback, so the timeouts stay short — see the tuning
// constants above for why that matters.
//
//nolint:noctx // 本机回环的短超时探测，超时由 DialTimeout / SetDeadline 约束，无上下文可传
func detectTLS(port int) bool {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", addr, DialTimeout)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()

	tlsConn := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
	_ = conn.SetDeadline(time.Now().Add(HandshakeTimeout))
	err = tlsConn.Handshake() //nolint:noctx // 同上：deadline 已设，握手被它约束
	return err == nil
}

// parseProcNetTCP reads /proc/net/tcp on Linux to find LISTEN sockets
// and resolves the process name for each port.
func parseProcNetTCP() []detectedPortInfo {
	data, err := readFile("/proc/net/tcp")
	if err != nil {
		slog.Debug("failed to read /proc/net/tcp", slog.String("err", err.Error()))
		return nil
	}

	// Parse /proc/net/tcp to get port -> inode mapping
	portInodes := parseProcNetTCPData(string(data))

	// Build inode -> process name mapping by scanning /proc/PID/fd/
	inodeProcess := resolveInodeToProcess()

	result := make([]detectedPortInfo, 0, len(portInodes))
	for port, inode := range portInodes {
		info := procInfo{}
		if inode > 0 {
			if p, ok := inodeProcess[inode]; ok {
				info = p
			}
		}
		result = append(result, detectedPortInfo{Port: port, ProcessName: info.Name, ProcessArgs: info.Args})
	}

	return result
}

// parseProcNetTCPData parses the content of /proc/net/tcp.
// Returns a mapping of port number to socket inode for LISTEN sockets.
func parseProcNetTCPData(data string) map[int]uint64 {
	portInodes := make(map[int]uint64)
	scanner := bufio.NewScanner(strings.NewReader(data))

	// Skip header line
	if !scanner.Scan() {
		return portInodes
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}

		// local_address:port is in field[1], e.g. "00000000:1F90"
		localAddr := fields[1]
		colonIdx := strings.LastIndex(localAddr, ":")
		if colonIdx < 0 {
			continue
		}
		portHex := localAddr[colonIdx+1:]

		// state is in field[3], "0A" = LISTEN
		state := fields[3]
		if state != "0A" {
			continue
		}

		port, err := strconv.ParseInt(portHex, 16, 32)
		if err != nil {
			continue
		}

		// inode is in field[9]
		var inode uint64
		if len(fields) > 9 {
			inode, _ = strconv.ParseUint(fields[9], 10, 64)
		}

		portInodes[int(port)] = inode
	}

	return portInodes
}

// procInfo holds resolved process information for a PID.
type procInfo struct {
	Name string
	Args string
}

// resolveInodeToProcess scans /proc/PID/fd/ to build a mapping from
// socket inode numbers to process info.
func resolveInodeToProcess() map[uint64]procInfo { //nolint:gocognit,gocyclo // multi-source inode resolution
	inodeMap := make(map[uint64]procInfo)

	entries, err := readDir("/proc")
	if err != nil {
		return inodeMap
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidStr := entry.Name()
		// Check if directory name is a number (PID)
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 0 {
			continue
		}

		// Read process info from /proc/PID/cmdline
		// cmdline uses null bytes as separators; fields: exe_path arg1 arg2 ...
		cmdlinePath := "/proc/" + pidStr + "/cmdline"
		cmdlineData, err := readFile(cmdlinePath)
		if err != nil {
			continue
		}

		// Split by null bytes
		fields := bytes.Split(cmdlineData, []byte{0})
		if len(fields) == 0 || len(fields[0]) == 0 {
			continue
		}

		// First field is the executable path — extract basename
		procName := filepath.Base(string(fields[0]))

		// Remaining fields are arguments — join with space, truncate to 120 chars
		var argsStr string
		if len(fields) > 1 {
			argParts := make([]string, 0, len(fields)-1)
			for _, f := range fields[1:] {
				if len(f) > 0 {
					argParts = append(argParts, string(f))
				}
			}
			argsStr = strings.Join(argParts, " ")
			// Truncate long args
			if len(argsStr) > 120 {
				argsStr = argsStr[:120] + "…"
			}
		}

		info := procInfo{Name: procName, Args: argsStr}

		// Scan /proc/PID/fd/ for socket inodes
		fdDir := "/proc/" + pidStr + "/fd"
		fdEntries, err := readDir(fdDir)
		if err != nil {
			continue
		}

		for _, fd := range fdEntries {
			link, err := readlink(fdDir + "/" + fd.Name())
			if err != nil {
				continue
			}
			// Links look like: socket:[12345]
			if !strings.HasPrefix(link, "socket:[") {
				continue
			}
			inodeStr := strings.TrimPrefix(link, "socket:[")
			inodeStr = strings.TrimSuffix(inodeStr, "]")
			inode, err := strconv.ParseUint(inodeStr, 10, 64)
			if err != nil {
				continue
			}
			// Only store first process per inode (avoid overwriting with less relevant one)
			if _, exists := inodeMap[inode]; !exists {
				inodeMap[inode] = info
			}
		}
	}

	return inodeMap
}

// parseLsof uses lsof on macOS to find LISTEN sockets and their process names.
func parseLsof() []detectedPortInfo {
	output, err := runCommand("lsof", "-iTCP", "-sTCP:LISTEN", "-P", "-n")
	if err != nil {
		slog.Debug("lsof command failed", slog.String("err", err.Error()))
		return nil
	}
	return parseLsofOutput(string(output))
}

// parseLsofOutput 解析 lsof 的 LISTEN 输出（每行一个监听）。
func parseLsofOutput(output string) []detectedPortInfo {
	// Map port -> process name (first process wins for dedup)
	portProcess := make(map[int]string)
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := scanner.Text()
		// Lines look like: node  12345 user  23u  IPv4 ...  TCP *:5173 (LISTEN)
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// COMMAND is field[0]
		procName := fields[0]

		if idx := strings.LastIndex(line, ":"); idx >= 0 {
			rest := line[idx+1:]
			// Extract port number (stop at space or paren)
			var portStr string
			for _, ch := range rest {
				if ch >= '0' && ch <= '9' {
					portStr += string(ch)
				} else {
					break
				}
			}
			if port, err := strconv.Atoi(portStr); err == nil && port > 0 {
				if _, exists := portProcess[port]; !exists {
					portProcess[port] = procName
				}
			}
		}
	}

	result := make([]detectedPortInfo, 0, len(portProcess))
	for port, procName := range portProcess {
		result = append(result, detectedPortInfo{Port: port, ProcessName: procName})
	}

	return result
}

// parseNetstat uses netstat on Windows to find LISTEN sockets and their process names.
func parseNetstat() []detectedPortInfo {
	output, err := runCommand("netstat", "-ano")
	if err != nil {
		slog.Debug("netstat command failed", slog.String("err", err.Error()))
		return nil
	}
	return parseNetstatOutput(string(output), resolveWindowsPIDs)
}

// parseNetstatOutput 解析 netstat -ano 的 LISTENING 行，再用 resolve 把 PID
// 换成进程名。resolve 作为参数传进来，测试可以给一张假的 PID→进程名表。
func parseNetstatOutput(output string, resolve func(map[int]int) map[int]string) []detectedPortInfo {
	// Map port -> PID
	portPID := make(map[int]int)
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.Contains(line, "LISTENING") {
			continue
		}
		// Lines look like:  TCP    0.0.0.0:5173          0.0.0.0:0              LISTENING       12345
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		localAddr := fields[1]
		colonIdx := strings.LastIndex(localAddr, ":")
		if colonIdx < 0 {
			continue
		}
		port, err := strconv.Atoi(localAddr[colonIdx+1:])
		if err != nil || port <= 0 {
			continue
		}
		pid, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil {
			continue
		}
		if _, exists := portPID[port]; !exists {
			portPID[port] = pid
		}
	}

	// Resolve PID -> process name via tasklist
	pidProcess := resolve(portPID)

	result := make([]detectedPortInfo, 0, len(portPID))
	for port, pid := range portPID {
		procName := pidProcess[pid]
		result = append(result, detectedPortInfo{Port: port, ProcessName: procName})
	}

	return result
}

// resolveWindowsPIDs uses tasklist to map PIDs to process names.
func resolveWindowsPIDs(portPID map[int]int) map[int]string {
	if len(portPID) == 0 {
		return map[int]string{}
	}
	// Collect unique PIDs
	pids := make(map[int]bool)
	for _, pid := range portPID {
		pids[pid] = true
	}
	output, err := runCommand("tasklist", "/FO", "CSV", "/NH")
	if err != nil {
		slog.Debug("tasklist command failed", slog.String("err", err.Error()))
		return map[int]string{}
	}
	return parseTasklistCSV(string(output), pids)
}

// parseTasklistCSV 解析 tasklist /FO CSV /NH 的输出，只留下 pids 里要的进程。
func parseTasklistCSV(output string, pids map[int]bool) map[int]string {
	pidProcess := make(map[int]string)
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		// CSV format: "name.exe","12345","Console","1","12,345 K"
		// Simple CSV parse
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		name := strings.Trim(parts[0], "\"")
		pidStr := strings.Trim(parts[1], "\"")
		pid, err := strconv.Atoi(pidStr)
		if err != nil {
			continue
		}
		if pids[pid] {
			pidProcess[pid] = name
		}
	}

	return pidProcess
}
