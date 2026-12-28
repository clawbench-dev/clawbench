// Command bridge is the standalone ClawBench LAN bridge (the 桥接器 binary).
//
// It runs inside the network you want ClawBench to reach, connects out to the
// ClawBench server (no inbound port is opened here), and answers only commands
// addressed to its own device ID: a TCP reachability probe, a LAN scan limited
// to this machine's own interfaces, or a stream open (a TCP target or a serial
// port the server asked it to expose).
//
// Subcommands:
//
//	clawbench-bridge pair --server https://host --code ABCD-EFGH [--name office]
//	clawbench-bridge run
//	clawbench-bridge status
//	clawbench-bridge unpair
//	clawbench-bridge fingerprint --server https://host
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"clawbench/internal/lanscan"
	"clawbench/internal/localports"

	"github.com/coder/websocket"
)

type config struct {
	Server     string `json:"server"`
	DeviceID   string `json:"device_id"`
	Credential string `json:"credential"`
	Name       string `json:"name,omitempty"`
	// Fingerprint is the user-approved SHA-256 fingerprint of the server's TLS
	// certificate. Empty means "verify normally against system roots".
	Fingerprint string `json:"fingerprint,omitempty"`
}

// configPath is the bridge's own credential file. CLAWBENCH_BRIDGE_CONFIG
// overrides the default location so a portable copy can keep its config next
// to the binary (and so tests never touch the real home directory).
//
// The path and the environment variable were renamed with the binary
// (connector → bridge); the old CLAWBENCH_CONNECTOR_CONFIG and
// ~/.clawbench-connector/config.json are not read any more — re-pair a bridge
// that still sits on the old file.
func configPath() string {
	if p := strings.TrimSpace(os.Getenv("CLAWBENCH_BRIDGE_CONFIG")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "bridge-config.json"
	}
	return filepath.Join(home, ".clawbench-bridge", "config.json")
}

func loadConfig() (config, error) {
	data, err := os.ReadFile(configPath())
	if err != nil {
		return config{}, fmt.Errorf("no bridge config at %s (run `clawbench-bridge pair` first)", configPath())
	}
	var cfg config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return config{}, fmt.Errorf("invalid bridge config: %w", err)
	}
	if cfg.Server == "" || cfg.DeviceID == "" || cfg.Credential == "" {
		return config{}, errors.New("bridge config is incomplete")
	}
	return cfg, nil
}

func saveConfig(cfg config) error {
	dir := filepath.Dir(configPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	// 0600: the credential in this file identifies this bridge.
	return os.WriteFile(configPath(), data, 0o600)
}

// runWSURL is the device channel URL for a bridge: the server's ws(s) base
// plus the query carrying this machine's hostname. The hostname is reported on
// every connect so an existing bridge gets it as its default name; a name the
// user chose in the UI is never overwritten.
func runWSURL(cfg config) string {
	wsURL := strings.Replace(strings.Replace(cfg.Server, "https://", "wss://", 1), "http://", "ws://", 1) + "/api/connections/device/ws"
	if h := localHostname(); h != "" {
		wsURL += "?name=" + url.QueryEscape(h)
	}
	return wsURL
}

// localHostname is this machine's hostname, reported as the default bridge
// display name (the same default the desktop client sends).
func localHostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(h)
}

type pairResponse struct {
	Device struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"device"`
	Credential string `json:"credential"`
}

func cmdPair(args []string) error {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	server := fs.String("server", "", "ClawBench server base URL")
	code := fs.String("code", "", "one-time pairing code")
	name := fs.String("name", "", "bridge display name (default: this machine's hostname)")
	fingerprint := fs.String("fingerprint", "", "SHA-256 fingerprint of the server certificate (required for a self-signed HTTPS server; compare with the ClawBench UI first)")
	_ = fs.Parse(args)
	if *server == "" || *code == "" {
		return errors.New("pair needs --server and --code")
	}
	// No --name given: report this machine's hostname, the same default the
	// desktop client sends. A user-chosen name in the UI still wins.
	if strings.TrimSpace(*name) == "" {
		*name = localHostname()
	}
	base := strings.TrimRight(*server, "/")
	// Plain http carries the pairing code and the device credential in clear
	// text. It is still allowed (a home LAN server has no certificate), but the
	// operator is told, once, rather than left to assume TLS is on.
	if strings.HasPrefix(strings.ToLower(base), "http://") {
		fmt.Fprintln(os.Stderr, "注意：正在用明文 http 连接服务端，配对码与设备凭据会以明文传输。条件允许时请用 https（自签名证书配合 --fingerprint 固定）。")
	}
	// Report the platform this binary was actually built for: the bridge is
	// cross-compiled for five platforms, and a hardcoded "linux-amd64" made a
	// Windows/macOS bridge register as Linux.
	body, _ := json.Marshal(map[string]any{"code": *code, "name": *name, "platform": runtime.GOOS + "-" + runtime.GOARCH})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := newJSONRequest(ctx, "POST", base+"/api/connections/pair", body)
	if err != nil {
		return err
	}
	resp, err := tlsClientFor(*fingerprint).Do(req)
	if err != nil {
		if errors.Is(err, errFingerprintMismatch) {
			return fmt.Errorf("%w — run `clawbench-bridge fingerprint --server %s` and compare it with the ClawBench certificate panel before retrying", errFingerprintMismatch, base)
		}
		if strings.HasPrefix(base, "https://") && normalizeFingerprint(*fingerprint) == "" {
			return fmt.Errorf("cannot verify the HTTPS server certificate (%w). Run `clawbench-bridge fingerprint --server %s`, compare it with the certificate fingerprint in ClawBench settings, then retry with --fingerprint", err, base)
		}
		return fmt.Errorf("cannot reach %s: %w", base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 201 {
		return fmt.Errorf("pairing rejected (HTTP %d) — the code may be wrong, used or expired", resp.StatusCode)
	}
	var out pairResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return err
	}
	cfg := config{
		Server: base, DeviceID: out.Device.ID, Credential: out.Credential, Name: out.Device.Name,
		Fingerprint: normalizeFingerprint(*fingerprint),
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Printf("已配对：设备 %s\n", cfg.DeviceID)
	fmt.Printf("配置已保存到 %s（权限 0600，请勿分享）\n", configPath())
	return nil
}

// cmdFingerprint prints the SHA-256 fingerprint of the server's TLS
// certificate. The user compares this value with the one shown in the
// ClawBench settings (HTTPS certificate panel) and then passes it to
// `pair --fingerprint`.
func cmdFingerprint(args []string) error {
	fs := flag.NewFlagSet("fingerprint", flag.ExitOnError)
	server := fs.String("server", "", "ClawBench server base URL (https)")
	_ = fs.Parse(args)
	if *server == "" {
		return errors.New("fingerprint needs --server")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fp, err := fetchServerFingerprint(ctx, strings.TrimRight(*server, "/"))
	if err != nil {
		return err
	}
	fmt.Println(fp)
	return nil
}

type wsCommand struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ServiceID string `json:"service_id"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	CIDR      string `json:"cidr"`
}

type wsReply struct {
	ID        string          `json:"id"`
	OK        bool            `json:"ok"`
	Reachable bool            `json:"reachable,omitempty"`
	Error     string          `json:"error,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
}

func cmdRun(args []string) error {
	_ = args
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	wsURL := runWSURL(cfg)
	for {
		if err := runOnce(ctx, cfg, wsURL); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, errCredentialRejected) {
				// Revoked or replaced credential: retrying cannot succeed, and a
				// silent reconnect loop would look like a network problem.
				fmt.Fprintln(os.Stderr, "桥接器凭据已被服务端拒绝（设备可能已被撤销）。请重新配对。")
				return nil
			}
			if errors.Is(err, errFingerprintMismatch) {
				// The server's certificate changed: retrying cannot succeed and
				// the fix is a fingerprint comparison, not re-pairing.
				fmt.Fprintln(os.Stderr, "服务端证书指纹与已固定的不一致，已停止连接。请运行 `clawbench-bridge fingerprint --server ...` 核对后在配对时用 --fingerprint 重新固定。")
				return nil
			}
			fmt.Fprintln(os.Stderr, "连接断开：", err, "，3 秒后重连")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(3 * time.Second):
		}
	}
}

// errCredentialRejected marks a 401 from the server: the credential is revoked
// or unknown, so reconnecting forever is pointless.
var errCredentialRejected = errors.New("credential rejected")

func runOnce(ctx context.Context, cfg config, wsURL string) error {
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, wsURL, wsDialOptions(cfg.Fingerprint, cfg.Credential))
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if err != nil {
		if errors.Is(err, errFingerprintMismatch) {
			// A changed certificate is not a transient network fault: stop and
			// let the user re-approve the new fingerprint. Keep it a SEPARATE
			// error from a rejected credential — the message must not send the
			// user off to re-pair when the real fix is comparing the fingerprint.
			return errFingerprintMismatch
		}
		if resp != nil && resp.StatusCode == 401 {
			return errCredentialRejected
		}
		return err
	}
	defer func() { _ = conn.CloseNow() }()
	// The server relays stream_data as base64 inside a JSON text frame: a
	// 32KiB chunk arrives as ~43KB, over the library's 32KiB default read cap.
	// Without this the bridge drops the whole device channel with "message
	// too big" the first time the caller sends a full-sized chunk. The server
	// caps a caller frame at 256KiB (~350KB after base64), so 2MiB is plenty.
	conn.SetReadLimit(2 << 20)
	var writeMu sync.Mutex
	st := newStreams(conn, &writeMu)
	lm := newListenManager(st)
	setActiveListenManager(lm)
	defer func() {
		st.closeAll()
		lm.stopAll()
		setActiveListenManager(nil)
	}()
	fmt.Printf("已连接到 %s（设备 %s）\n", cfg.Server, cfg.DeviceID)
	for {
		typ, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return rErr
		}
		if typ != websocket.MessageText {
			continue
		}
		// A stream frame carries a "type" of its own; a command has "type" too
		// (probe/scan), so try the stream shapes first — stream_* is a
		// disjoint namespace from probe/scan.
		var sf streamFrame
		if json.Unmarshal(data, &sf) == nil && st.dispatch(ctx, sf) {
			continue
		}
		var cmd wsCommand
		if json.Unmarshal(data, &cmd) != nil || cmd.ID == "" {
			continue
		}
		reply := handleCommand(ctx, cmd)
		payload, _ := json.Marshal(reply)
		wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
		writeMu.Lock()
		wErr := conn.Write(wctx, websocket.MessageText, payload)
		writeMu.Unlock()
		wcancel()
		if wErr != nil {
			return wErr
		}
	}
}

func handleCommand(ctx context.Context, cmd wsCommand) wsReply {
	switch cmd.Type {
	case "probe":
		return probeTarget(ctx, cmd)
	case "scan":
		return scanOwnNetwork(ctx, cmd)
	case "list_interfaces":
		return listOwnInterfaces(cmd)
	case "listen_ports":
		return listOwnListeningPorts(cmd)
	case "listen":
		return cmdListen(ctx, activeListener(), cmd)
	case "unlisten":
		return cmdUnlisten(activeListener(), cmd)
	default:
		return wsReply{ID: cmd.ID, OK: false, Error: "unsupported command"}
	}
}

// listOwnListeningPorts 列出本机正在监听的 TCP 端口（端口 + 进程名 + 协议）。
// 只读、只读本机自己的系统套接字表（Linux /proc、macOS lsof、Windows netstat），
// 与服务器的 /api/proxy/detect 共用 internal/localports 这一份检测实现。
func listOwnListeningPorts(cmd wsCommand) wsReply {
	ports := localports.Detect(0)
	if ports == nil {
		ports = []localports.DetectedPort{}
	}
	raw, err := json.Marshal(ports)
	if err != nil {
		return wsReply{ID: cmd.ID, OK: false, Error: "encode ports"}
	}
	return wsReply{ID: cmd.ID, OK: true, Result: raw}
}

// listOwnInterfaces 列出本机可扫描的网卡（只读、不探测）：界面先让用户选网段，
// 再发 scan。形状与 /api/proxy/lan-interfaces 同一份 Interface JSON。
func listOwnInterfaces(cmd wsCommand) wsReply {
	ifaces := lanscan.Interfaces()
	if ifaces == nil {
		ifaces = []lanscan.Interface{}
	}
	raw, err := json.Marshal(ifaces)
	if err != nil {
		return wsReply{ID: cmd.ID, OK: false, Error: "encode interfaces"}
	}
	return wsReply{ID: cmd.ID, OK: true, Result: raw}
}

func probeTarget(ctx context.Context, cmd wsCommand) wsReply {
	if cmd.Host == "" || cmd.Port <= 0 || cmd.Port > 65535 {
		return wsReply{ID: cmd.ID, OK: false, Error: "invalid target"}
	}
	addr := fmt.Sprintf("%s:%d", cmd.Host, cmd.Port)
	dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := (&netDialer{}).DialContext(dctx, "tcp", addr)
	if err != nil {
		return wsReply{ID: cmd.ID, OK: true, Reachable: false, Error: "目标端口不可达"}
	}
	_ = conn.Close()
	return wsReply{ID: cmd.ID, OK: true, Reachable: true}
}

func scanOwnNetwork(ctx context.Context, cmd wsCommand) wsReply {
	cidr := cmd.CIDR
	if cidr != "" {
		// The bridge only ever scans its own NIC subnets; the server's
		// request is not trusted to widen the range.
		valid, err := lanscan.ValidateCIDR(cidr)
		if err != nil {
			return wsReply{ID: cmd.ID, OK: false, Error: err.Error()}
		}
		cidr = valid
	}
	res, err := lanscan.Scan(ctx, cidr)
	if err != nil {
		return wsReply{ID: cmd.ID, OK: false, Error: err.Error()}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return wsReply{ID: cmd.ID, OK: false, Error: "encode scan result"}
	}
	return wsReply{ID: cmd.ID, OK: true, Result: raw}
}

func cmdStatus(args []string) error {
	_ = args
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := newJSONRequest(ctx, "POST", cfg.Server+"/api/connections/device/heartbeat", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Credential)
	resp, err := tlsClientFor(cfg.Fingerprint).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return fmt.Errorf("server rejected this bridge's credential (HTTP %d)", resp.StatusCode)
	}
	fmt.Printf("服务端：%s\n设备：%s\n状态：凭据有效\n", cfg.Server, cfg.DeviceID)
	return nil
}

func cmdUnpair(args []string) error {
	_ = args
	if err := os.Remove(configPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Println("本地配对信息已删除。请在 ClawBench 中撤销该设备，使旧凭据立即失效。")
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法：clawbench-bridge <pair|run|status|unpair|fingerprint>")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "pair":
		err = cmdPair(os.Args[2:])
	case "run":
		err = cmdRun(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "unpair":
		err = cmdUnpair(os.Args[2:])
	case "fingerprint":
		err = cmdFingerprint(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		os.Exit(1)
	}
}
