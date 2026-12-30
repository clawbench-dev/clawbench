package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// coverage_test.go 补齐 bridge 的 serial / stream / CLI / TLS 分支覆盖。

// ---------------------------------------------------------------------------
// serial
// ---------------------------------------------------------------------------

type fakeSerialPort struct {
	mu      sync.Mutex
	r       *bytes.Reader
	written bytes.Buffer
	closed  bool
}

func newFakeSerialPort(data string) *fakeSerialPort {
	return &fakeSerialPort{r: bytes.NewReader([]byte(data))}
}

func (p *fakeSerialPort) Read(b []byte) (int, error) { return p.r.Read(b) }
func (p *fakeSerialPort) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.written.Write(b)
}

func (p *fakeSerialPort) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}

func TestSerial_ParityAndStopBits(t *testing.T) {
	if parityOf("even") == parityOf("odd") || parityOf("none") != parityOf("") {
		t.Fatal("unexpected parity mapping")
	}
	if stopBitsOf(2) == stopBitsOf(1) || stopBitsOf(0) != stopBitsOf(1) {
		t.Fatal("unexpected stop bits mapping")
	}
}

func TestSerial_ClassifyOpenErrors(t *testing.T) {
	cases := []struct {
		msg  string
		want string
	}{
		{"open /dev/ttyUSB0: no such file or directory", serialErrNotFound},
		{"device not found", serialErrNotFound},
		{"cannot find port", serialErrNotFound},
		{"port does not exist", serialErrNotFound},
		{"permission denied", serialErrPermission},
		{"access is denied", serialErrPermission},
		{"device busy", serialErrBusy},
		{"port in use", serialErrBusy},
		{"resource temporarily unavailable", serialErrBusy},
		{"invalid baud rate", serialErrParams},
		{"unsupported configuration", serialErrParams},
		{"boom", serialErrIO},
	}
	for _, tc := range cases {
		err := classifySerialOpenErr("/dev/ttyUSB0", errors.New(tc.msg))
		if !strings.HasPrefix(err.Error(), tc.want+":") {
			t.Fatalf("classify(%q) = %q, want prefix %s", tc.msg, err.Error(), tc.want)
		}
	}
}

func TestSerial_ParamsOf(t *testing.T) {
	if _, err := serialParamsOf(streamFrame{}); err == nil {
		t.Fatal("missing params must fail")
	}
	if _, err := serialParamsOf(streamFrame{Params: map[string]any{"baud": float64(9600)}}); err == nil {
		t.Fatal("missing port must fail")
	}
	p, err := serialParamsOf(streamFrame{Params: map[string]any{"port": " /dev/ttyS0 "}})
	if err != nil {
		t.Fatalf("paramsOf: %v", err)
	}
	if p.Port != "/dev/ttyS0" || p.Baud != 115200 || p.DataBits != 8 || p.StopBits != 1 || p.Parity != "none" || p.Flow != "none" {
		t.Fatalf("defaults wrong: %+v", p)
	}
	p, err = serialParamsOf(streamFrame{Params: map[string]any{
		"port": "/dev/ttyS1", "baud": int(9600), "data_bits": float64(7), "parity": "odd", "stop_bits": int(2), "flow": "rts",
	}})
	if err != nil {
		t.Fatalf("paramsOf explicit: %v", err)
	}
	if p.Baud != 9600 || p.DataBits != 7 || p.Parity != "odd" || p.StopBits != 2 || p.Flow != "rts" {
		t.Fatalf("explicit params wrong: %+v", p)
	}
	// 类型不匹配时回退默认值。
	p, err = serialParamsOf(streamFrame{Params: map[string]any{"port": "/dev/ttyS2", "baud": "fast", "data_bits": "eight"}})
	if err != nil {
		t.Fatalf("paramsOf fallback: %v", err)
	}
	if p.Baud != 115200 || p.DataBits != 8 {
		t.Fatalf("fallback wrong: %+v", p)
	}
}

func TestSerial_HandleOpenSuccessPumpsAndCloses(t *testing.T) {
	old := openSerialPort
	port := newFakeSerialPort("serial-data")
	openSerialPort = func(serialOpenParams) (io.ReadWriteCloser, error) { return port, nil }
	t.Cleanup(func() { openSerialPort = old })

	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()

	st.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "ser1", Protocol: "serial", Params: map[string]any{"port": "/dev/ttyX"}})
	ready := sock.of(frameReady)
	if len(ready) != 1 || !ready[0].OK || ready[0].StreamID != "ser1" {
		t.Fatalf("unexpected ready: %+v", ready)
	}

	deadline := time.Now().Add(2 * time.Second)
	for len(sock.of(frameClose)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("pump did not send stream_close after EOF")
		}
		time.Sleep(5 * time.Millisecond)
	}
	data := sock.of(frameData)
	if len(data) == 0 || string(data[0].Data) != "serial-data" {
		t.Fatalf("unexpected data frames: %+v", data)
	}
	st.mu.Lock()
	_, stillOpen := st.open["ser1"]
	st.mu.Unlock()
	if stillOpen {
		t.Fatal("stream should be dropped after EOF")
	}
	if !port.closed {
		t.Fatal("port should be closed on drop")
	}

	// 写入方向：handleData 把字节交给端口并回一条 credit。
	st.mu.Lock()
	st.open["ser1"] = &connStream{id: "ser1", conn: portConn{port}, done: make(chan struct{}), credit: streamCreditInitial}
	st.mu.Unlock()
	st.handleData(streamFrame{Type: frameData, StreamID: "ser1", Data: []byte("to-device")})
	if port.written.String() != "to-device" {
		t.Fatalf("port wrote %q", port.written.String())
	}
	credit := sock.of(frameCredit)
	if len(credit) != 1 || credit[0].Bytes != len("to-device") {
		t.Fatalf("unexpected credit frames: %+v", credit)
	}
}

func TestSerial_HandleOpenErrorPaths(t *testing.T) {
	old := openSerialPort
	t.Cleanup(func() { openSerialPort = old })

	// 参数缺失。
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	st.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "bad", Protocol: "serial"})
	ready := sock.of(frameReady)
	if len(ready) != 1 || ready[0].OK || ready[0].Error != serialErrParams {
		t.Fatalf("missing params must report serial_params_invalid: %+v", ready)
	}

	// 打开失败。
	openSerialPort = func(serialOpenParams) (io.ReadWriteCloser, error) {
		return nil, errors.New(serialErrNotFound + ": /dev/nope")
	}
	st.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "nf", Protocol: "serial", Params: map[string]any{"port": "/dev/nope"}})
	ready = sock.of(frameReady)
	if len(ready) != 2 || ready[1].OK || !strings.Contains(ready[1].Error, serialErrNotFound) {
		t.Fatalf("open error must be reported: %+v", ready)
	}
	st.mu.Lock()
	_, open := st.open["nf"]
	st.mu.Unlock()
	if open {
		t.Fatal("failed open must not leave a slot")
	}

	// 重复 stream id：旧流被关掉，新流接管。
	oldPort := newFakeSerialPort("")
	openSerialPort = func(serialOpenParams) (io.ReadWriteCloser, error) { return oldPort, nil }
	prev := &connStream{id: "dup", done: make(chan struct{})}
	st.mu.Lock()
	st.open["dup"] = prev
	st.mu.Unlock()
	st.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "dup", Protocol: "serial", Params: map[string]any{"port": "/dev/x"}})
	select {
	case <-prev.done:
	default:
		t.Fatal("duplicate open must close the previous stream")
	}

	// 超过上限。
	full := newStreamsWithSender(sock.send)
	full.mu.Lock()
	for i := range maxBridgeStreams {
		full.open[string(rune('a'+i%26))+string(rune('a'+i/26))] = &connStream{done: make(chan struct{})}
	}
	full.mu.Unlock()
	before := len(sock.of(frameReady))
	full.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "over", Protocol: "serial", Params: map[string]any{"port": "/dev/x"}})
	ready = sock.of(frameReady)
	if len(ready) != before+1 || ready[len(ready)-1].Error != "too many open streams" {
		t.Fatalf("cap must reject: %+v", ready)
	}
	full.closeAll()

	// 打开期间槽位被关掉：关闭刚打开的端口并报 stream closed。
	racePort := newFakeSerialPort("")
	var raceStreams *streams
	openSerialPort = func(serialOpenParams) (io.ReadWriteCloser, error) {
		raceStreams.drop("race")
		return racePort, nil
	}
	raceSock := &fakeDeviceSocket{}
	raceStreams = newStreamsWithSender(raceSock.send)
	raceStreams.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "race", Protocol: "serial", Params: map[string]any{"port": "/dev/x"}})
	ready = raceSock.of(frameReady)
	if len(ready) != 1 || ready[0].OK || ready[0].Error != "stream closed" {
		t.Fatalf("race close must report stream closed: %+v", ready)
	}
	if !racePort.closed {
		t.Fatal("port must be closed when slot disappeared")
	}

	// ready 写失败：丢弃槽位。
	openSerialPort = func(serialOpenParams) (io.ReadWriteCloser, error) { return newFakeSerialPort(""), nil }
	failSock := newStreamsWithSender(func(f streamFrame) error {
		if f.Type == frameReady && f.OK {
			return errors.New("send failed")
		}
		return nil
	})
	failStreams := newStreamsWithSender(func(f streamFrame) error {
		if f.Type == frameReady && f.OK {
			return errors.New("send failed")
		}
		return nil
	})
	_ = failSock
	failStreams.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "wfail", Protocol: "serial", Params: map[string]any{"port": "/dev/x"}})
	failStreams.mu.Lock()
	_, open = failStreams.open["wfail"]
	failStreams.mu.Unlock()
	if open {
		t.Fatal("stream must be dropped when ready write fails")
	}

	// pump 发送失败：丢弃流。
	openSerialPort = func(serialOpenParams) (io.ReadWriteCloser, error) { return newFakeSerialPort("data"), nil }
	pumpFail := newStreamsWithSender(func(f streamFrame) error {
		if f.Type == frameData {
			return errors.New("send failed")
		}
		return nil
	})
	pumpFail.handleSerialOpen(streamFrame{Type: frameOpen, StreamID: "pf", Protocol: "serial", Params: map[string]any{"port": "/dev/x"}})
	deadline := time.Now().Add(2 * time.Second)
	for {
		pumpFail.mu.Lock()
		_, open = pumpFail.open["pf"]
		pumpFail.mu.Unlock()
		if !open {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pump send failure must drop stream")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSerial_PortConnAdapter(t *testing.T) {
	port := newFakeSerialPort("abc")
	c := portConn{port}
	buf := make([]byte, 3)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "abc" {
		t.Fatalf("Read = %q, %v", buf[:n], err)
	}
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := c.SetWriteDeadline(time.Now()); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	if err := c.SetDeadline(time.Now()); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if err := c.SetReadDeadline(time.Now()); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	if c.LocalAddr().Network() != "serial" || c.RemoteAddr().String() != "serial" {
		t.Fatal("unexpected serial address")
	}
	if err := c.Close(); err != nil || !port.closed {
		t.Fatal("Close must reach the underlying port")
	}
}

// ---------------------------------------------------------------------------
// streams
// ---------------------------------------------------------------------------

func TestStreams_OpenCapDuplicateAndWriteFailure(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)

	// 上限：填满后拒绝。
	st.mu.Lock()
	for i := range maxBridgeStreams {
		st.open[string(rune('a'+i%26))+string(rune('a'+i/26))] = &connStream{done: make(chan struct{})}
	}
	st.mu.Unlock()
	st.handleOpen(context.Background(), streamFrame{Type: frameOpen, StreamID: "over", Host: "127.0.0.1", Port: 22})
	ready := sock.of(frameReady)
	if len(ready) != 1 || ready[0].OK || ready[0].Error != "too many open streams" {
		t.Fatalf("cap must reject: %+v", ready)
	}
	st.closeAll()

	// 重复 id：旧流关闭。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { time.Sleep(time.Hour); _ = c.Close() }(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	prev := &connStream{id: "dup", done: make(chan struct{})}
	st.mu.Lock()
	st.open["dup"] = prev
	st.mu.Unlock()
	st.handleOpen(context.Background(), streamFrame{Type: frameOpen, StreamID: "dup", Host: "127.0.0.1", Port: port})
	select {
	case <-prev.done:
	default:
		t.Fatal("duplicate open must close previous stream")
	}
	if got := sock.of(frameReady); len(got) != 2 || !got[1].OK {
		t.Fatalf("replacement open should succeed: %+v", got)
	}
	st.closeAll()

	// ready 写失败：丢弃流。
	failStreams := newStreamsWithSender(func(f streamFrame) error {
		if f.Type == frameReady && f.OK {
			return errors.New("send failed")
		}
		return nil
	})
	failStreams.handleOpen(context.Background(), streamFrame{Type: frameOpen, StreamID: "wf", Host: "127.0.0.1", Port: port})
	failStreams.mu.Lock()
	_, open := failStreams.open["wf"]
	failStreams.mu.Unlock()
	if open {
		t.Fatal("failed ready write must drop stream")
	}
}

func TestStreams_HandleDataFailureCreditAndDispatch(t *testing.T) {
	sock := &fakeDeviceSocket{}
	st := newStreamsWithSender(sock.send)
	defer st.closeAll()

	// handleData：未知流直接忽略。
	st.handleData(streamFrame{Type: frameData, StreamID: "ghost", Data: []byte("x")})

	// handleData：写失败 → 发 stream_close 并丢弃流。
	a, b := net.Pipe()
	_ = b.Close()
	st.mu.Lock()
	st.open["bad"] = &connStream{id: "bad", conn: a, done: make(chan struct{}), credit: streamCreditInitial}
	st.mu.Unlock()
	st.handleData(streamFrame{Type: frameData, StreamID: "bad", Data: []byte("x")})
	if len(sock.of(frameClose)) != 1 {
		t.Fatalf("write failure must emit stream_close: %+v", sock.of(frameClose))
	}
	st.mu.Lock()
	_, open := st.open["bad"]
	st.mu.Unlock()
	if open {
		t.Fatal("write failure must drop stream")
	}

	// credit 帧：给流加额度；未知流忽略。
	st.mu.Lock()
	st.open["c1"] = &connStream{id: "c1", done: make(chan struct{}), credit: 0}
	st.mu.Unlock()
	if !st.dispatch(context.Background(), streamFrame{Type: frameCredit, StreamID: "c1", Bytes: 10}) {
		t.Fatal("credit frame must be a stream frame")
	}
	st.mu.Lock()
	credit := st.open["c1"].credit
	st.mu.Unlock()
	if credit != 10 {
		t.Fatalf("credit = %d, want 10", credit)
	}
	st.dispatch(context.Background(), streamFrame{Type: frameCredit, StreamID: "ghost", Bytes: 5})

	// waitForCredit：有额度 true；额度 0 且 done 关闭 false。
	cs := st.open["c1"]
	if !st.waitForCredit(cs) {
		t.Fatal("positive credit must pass")
	}
	zero := &connStream{id: "z", done: make(chan struct{}), credit: 0}
	close(zero.done)
	if st.waitForCredit(zero) {
		t.Fatal("closed stream with zero credit must stop waiting")
	}

	// dispatch：serial 打开、tcp 打开、close、data、未知类型。
	oldOpen := openSerialPort
	openSerialPort = func(serialOpenParams) (io.ReadWriteCloser, error) {
		return nil, errors.New(serialErrNotFound + ": /dev/x")
	}
	t.Cleanup(func() { openSerialPort = oldOpen })
	if !st.dispatch(context.Background(), streamFrame{Type: frameOpen, Protocol: "serial", StreamID: "ser", Params: map[string]any{"port": "/dev/x"}}) {
		t.Fatal("serial open must be a stream frame")
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(sock.of(frameReady)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("serial open did not answer")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !st.dispatch(context.Background(), streamFrame{Type: frameClose, StreamID: "none"}) {
		t.Fatal("close must be a stream frame")
	}
	if !st.dispatch(context.Background(), streamFrame{Type: frameData, StreamID: "none"}) {
		t.Fatal("data must be a stream frame")
	}
	if st.dispatch(context.Background(), streamFrame{Type: "stream_unknown"}) {
		t.Fatal("unknown type is not a stream frame")
	}

	// closeAll 关闭所有流。
	a2, b2 := net.Pipe()
	defer b2.Close()
	st.mu.Lock()
	st.open["ca"] = &connStream{id: "ca", conn: a2, done: make(chan struct{})}
	st.mu.Unlock()
	st.closeAll()
	st.mu.Lock()
	left := len(st.open)
	st.mu.Unlock()
	if left != 0 {
		t.Fatalf("closeAll left %d streams", left)
	}

	// nil conn 的 close 不 panic，重复 close 幂等。
	pending := &connStream{done: make(chan struct{})}
	pending.close()
	pending.close()
}

// ---------------------------------------------------------------------------
// CLI / config / tls
// ---------------------------------------------------------------------------

func TestConfigPathFallbackAndSaveErrors(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Setenv("CLAWBENCH_BRIDGE_CONFIG", "")
		t.Setenv("HOME", "")
		if got := configPath(); got != "bridge-config.json" {
			t.Fatalf("configPath fallback = %q", got)
		}
	}

	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", filepath.Join(blocker, "config.json"))
	if err := saveConfig(config{Server: "https://x", DeviceID: "d", Credential: "c"}); err == nil {
		t.Fatal("saveConfig under a regular file must fail")
	}

	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", filepath.Join(dir, "missing.json"))
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "no bridge config") {
		t.Fatalf("missing config error = %v", err)
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", bad)
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "invalid bridge config") {
		t.Fatalf("invalid config error = %v", err)
	}
}

func TestCmdPairErrors(t *testing.T) {
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", filepath.Join(t.TempDir(), "config.json"))

	if err := cmdPair(nil); err == nil {
		t.Fatal("pair without --server/--code must fail")
	}
	if err := cmdPair([]string{"--server", "://bad", "--code", "X"}); err == nil {
		t.Fatal("invalid server URL must fail")
	}

	// 拒绝配对（HTTP 400）。
	srv400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv400.Close()
	if err := cmdPair([]string{"--server", srv400.URL, "--code", "X"}); err == nil || !strings.Contains(err.Error(), "pairing rejected") {
		t.Fatalf("400 pair error = %v", err)
	}

	// 响应 JSON 非法。
	srvBadJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("{bad"))
	}))
	defer srvBadJSON.Close()
	if err := cmdPair([]string{"--server", srvBadJSON.URL, "--code", "X"}); err == nil {
		t.Fatal("invalid pair response JSON must fail")
	}

	// 不可达。
	if err := cmdPair([]string{"--server", "http://127.0.0.1:1", "--code", "X"}); err == nil || !strings.Contains(err.Error(), "cannot reach") {
		t.Fatalf("unreachable error = %v", err)
	}

	// 自签名 HTTPS：未固定指纹 / 指纹不匹配。
	srv, fp := selfSignedServer(t)
	if err := cmdPair([]string{"--server", srv.URL, "--code", "X"}); err == nil || !strings.Contains(err.Error(), "cannot verify the HTTPS server certificate") {
		t.Fatalf("unpinned https error = %v", err)
	}
	err := cmdPair([]string{"--server", srv.URL, "--code", "X", "--fingerprint", "00:00:00"})
	if !errors.Is(err, errFingerprintMismatch) {
		t.Fatalf("wrong pin error = %v", err)
	}
	// 指纹正确：服务器返回 200（不是 201）→ 配对被拒。
	err = cmdPair([]string{"--server", srv.URL, "--code", "X", "--fingerprint", fp})
	if err == nil || !strings.Contains(err.Error(), "pairing rejected") {
		t.Fatalf("pinned https non-201 error = %v", err)
	}
}

func TestCmdFingerprintAndStatusAndUnpair(t *testing.T) {
	if err := cmdFingerprint(nil); err == nil {
		t.Fatal("fingerprint without --server must fail")
	}
	srv, fp := selfSignedServer(t)
	if err := cmdFingerprint([]string{"--server", srv.URL}); err != nil {
		t.Fatalf("cmdFingerprint: %v", err)
	}
	_ = fp
	if err := cmdFingerprint([]string{"--server", "http://127.0.0.1:1"}); err == nil {
		t.Fatal("fingerprint over http must fail")
	}

	// status：缺配置 / 凭据被拒 / 不可达 / 非法 URL。
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", path)
	if err := cmdStatus(nil); err == nil {
		t.Fatal("status without config must fail")
	}

	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv401.Close()
	if err := saveConfig(config{Server: srv401.URL, DeviceID: "d", Credential: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdStatus(nil); err == nil || !strings.Contains(err.Error(), "rejected this bridge's credential") {
		t.Fatalf("401 status error = %v", err)
	}

	if err := saveConfig(config{Server: "http://127.0.0.1:1", DeviceID: "d", Credential: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdStatus(nil); err == nil {
		t.Fatal("unreachable status must fail")
	}

	if err := saveConfig(config{Server: "://bad", DeviceID: "d", Credential: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdStatus(nil); err == nil {
		t.Fatal("invalid server URL status must fail")
	}

	// unpair：删除配置；不存在也算成功；路径是目录时报错。
	if err := saveConfig(config{Server: "https://x", DeviceID: "d", Credential: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdUnpair(nil); err != nil {
		t.Fatalf("unpair: %v", err)
	}
	if err := cmdUnpair(nil); err != nil {
		t.Fatalf("second unpair: %v", err)
	}
	dirPath := filepath.Join(dir, "as-dir")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", dirPath)
	if err := cmdUnpair(nil); err == nil {
		t.Fatal("unpair of a directory must fail")
	}
}

func TestNewJSONRequestRejectsBadURL(t *testing.T) {
	if _, err := newJSONRequest(context.Background(), "GET", "://bad", nil); err == nil {
		t.Fatal("bad URL must fail")
	}
}

func TestCmdRunStopsOnRejectedCredential(t *testing.T) {
	t.Setenv("CLAWBENCH_BRIDGE_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	if err := cmdRun(nil); err == nil {
		t.Fatal("run without config must fail")
	}
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv401.Close()
	if err := saveConfig(config{Server: srv401.URL, DeviceID: "d", Credential: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdRun(nil); err != nil {
		t.Fatalf("cmdRun should stop cleanly on 401, got %v", err)
	}
}

func TestRunOnce_ErrorsAndProtocolFlow(t *testing.T) {
	// 非法 URL。
	if err := runOnce(context.Background(), config{Credential: "c"}, "://bad"); err == nil {
		t.Fatal("bad ws url must fail")
	}

	// 401 → errCredentialRejected。
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv401.Close()
	ws401 := "ws" + strings.TrimPrefix(srv401.URL, "http")
	if err := runOnce(context.Background(), config{Server: srv401.URL, DeviceID: "d", Credential: "c"}, ws401); !errors.Is(err, errCredentialRejected) {
		t.Fatalf("401 dial error = %v", err)
	}

	// 指纹不匹配。
	srvTLS, _ := selfSignedServer(t)
	wss := "wss" + strings.TrimPrefix(srvTLS.URL, "https")
	err := runOnce(context.Background(), config{Server: srvTLS.URL, DeviceID: "d", Credential: "c", Fingerprint: "00:00"}, wss)
	if !errors.Is(err, errFingerprintMismatch) {
		t.Fatalf("fingerprint mismatch dial error = %v", err)
	}

	// 协议流：二进制帧、stream 帧、坏 JSON、空 ID、probe 命令、回写回复。
	//
	// 探测目标用固定端口 1，不用「先 Listen(":0") 再 Close」的临时端口：关掉的
	// 端口会回到系统临时端口池，并行跑的其他测试包可能正好监听上它，probe 就会
	// 被误判为可达（CI 上偶发过一次）。端口 1 是特权端口，普通进程占不到。
	const unreachablePort = 1

	replies := make(chan wsReply, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.Write(ctx, websocket.MessageBinary, []byte("binary-frame"))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"stream_close","stream_id":"none"}`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{bad json`))
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"probe","id":"","host":"127.0.0.1","port":1}`))
		cmd, _ := json.Marshal(wsCommand{ID: "p1", Type: "probe", Host: "127.0.0.1", Port: unreachablePort})
		_ = c.Write(ctx, websocket.MessageText, cmd)
		_, data, rErr := c.Read(ctx)
		if rErr == nil {
			var reply wsReply
			if json.Unmarshal(data, &reply) == nil {
				replies <- reply
			}
		}
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	if err := runOnce(context.Background(), config{Server: srv.URL, DeviceID: "d", Credential: "c"}, wsURL); err == nil {
		t.Fatal("runOnce should return the read error after the server closes")
	}
	select {
	case reply := <-replies:
		if reply.ID != "p1" || !reply.OK || reply.Reachable {
			t.Fatalf("unexpected probe reply: %+v", reply)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive a reply")
	}
}

func TestHandleCommandScanValidation(t *testing.T) {
	reply := handleCommand(context.Background(), wsCommand{ID: "scan1", Type: "scan", CIDR: "not-a-cidr"})
	if reply.OK || reply.Error == "" {
		t.Fatalf("invalid cidr must be rejected: %+v", reply)
	}
	reply = handleCommand(context.Background(), wsCommand{ID: "scan2", Type: "scan", CIDR: "10.0.0.0/8"})
	if reply.OK || reply.Error == "" {
		t.Fatalf("foreign subnet must be rejected: %+v", reply)
	}
}
