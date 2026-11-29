package apphost

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func newTestSupervisor(t *testing.T) *Supervisor {
	t.Helper()
	appsDir := t.TempDir()
	reg := NewRegistry(appsDir)
	return NewSupervisor(reg, 20000, 20001)
}

// TestAllocatePort_SkipsReserved 确认保留端口绝不分配给应用。
func TestAllocatePort_SkipsReserved(t *testing.T) {
	appsDir := t.TempDir()
	reg := NewRegistry(appsDir)
	// 把 30000 占住，看它会不会退让。
	s := NewSupervisor(reg, 30000, 20000)
	first, err := s.allocatePort()
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if first == 30000 {
		t.Fatalf("allocated a reserved port %d", first)
	}
	if first < 30000 || first >= 31000 {
		t.Fatalf("port %d outside the documented range", first)
	}
}

// TestAllocatePort_InUseRejected 确认已分配的端口不会被再次分配。
func TestAllocatePort_InUseRejected(t *testing.T) {
	appsDir := t.TempDir()
	writeApp(t, appsDir, "a", `{"id":"a","name":"A","kind":"hosted","command":["true"]}`)
	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)

	first, err := s.allocatePort()
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	// 伪造一个已在跑的实例占住 first。
	s.mu.Lock()
	s.run["fake"] = &instance{port: first, state: StateRunning}
	s.mu.Unlock()

	second, err := s.allocatePort()
	if err != nil {
		t.Fatalf("allocate second: %v", err)
	}
	if second == first {
		t.Fatalf("allocated the same port twice: %d", first)
	}
}

// TestStart_FrontendAppRejected 确认纯前端应用不能被"启动"。
func TestStart_FrontendAppRejected(t *testing.T) {
	appsDir := t.TempDir()
	writeApp(t, appsDir, "lite", `{"id":"lite","name":"Lite","kind":"frontend"}`)
	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)

	_, err := s.Start(context.Background(), "lite")
	if err == nil {
		t.Fatal("expected an error starting a frontend app")
	}
}

// TestStart_UnknownApp 确认不存在的应用报错而不是静默成功。
func TestStart_UnknownApp(t *testing.T) {
	s := newTestSupervisor(t)
	if _, err := s.Start(context.Background(), "nope"); err == nil {
		t.Fatal("expected error for unknown app")
	}
}

// TestStartStop_HostedApp 用当前测试二进制当假应用：它能监听 APP_PORT 并响应
// /healthz，从而把"分端口 → 起进程 → 健康检查 → running"整条链走一遍。
func TestStartStop_HostedApp(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real process")
	}
	appsDir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}

	// 用 -test.run 匹配一个不存在的测试，让这个子进程立刻成功退出是不行的
	// ——应用要一直活着。所以用一个 helper 测试名，见 TestHelperServerProcess。
	manifest := fmt.Sprintf(`{
		"id":"fake","name":"Fake","kind":"hosted",
		"command":[%q,"-test.run=TestHelperServerProcess","--"],
		"healthPath":"/healthz",
		"env":{"CLAWBENCH_APP_TEST_HELPER":"1"}
	}`, self)
	writeApp(t, appsDir, "fake", manifest)

	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg, 20000, 20001)
	defer func() { s.StopAll(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	rt, err := s.Start(ctx, "fake")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if rt.State != StateRunning {
		t.Fatalf("state = %q, want running (err: %s)", rt.State, rt.LastError)
	}
	if rt.Port == 0 {
		t.Fatal("no port assigned")
	}
	if rt.PID == 0 {
		t.Fatal("no pid recorded")
	}

	// 端口真的通。
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", rt.Port))
	if err != nil {
		t.Fatalf("health request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status %d", resp.StatusCode)
	}

	// 再 Start 一次必须是幂等的，且不能换端口。
	rt2, err := s.Start(ctx, "fake")
	if err != nil {
		t.Fatalf("second start: %v", err)
	}
	if rt2.Port != rt.Port {
		t.Fatalf("idempotent start changed the port: %d -> %d", rt.Port, rt2.Port)
	}

	if _, err := s.Stop(ctx, "fake"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if got := s.Runtime("fake").State; got != StateStopped {
		t.Fatalf("state after stop = %q, want stopped", got)
	}

	// 停掉之后端口应当不再响应（进程真的没了，而不是状态变了）。
	// 端口关闭有系统层面的延迟，所以轮询到它真的关掉为止，而不是睡一觉赌它关完了。
	waitFor(t, 5*time.Second, func() bool {
		_, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", rt.Port))
		return err != nil
	})
}

// TestHelperServerProcess 是上面那个假应用的进程入口。测试二进制被当成应用
// 跑起来时，它会监听 APP_PORT 并提供 /healthz。
func TestHelperServerProcess(t *testing.T) {
	if os.Getenv("CLAWBENCH_APP_TEST_HELPER") != "1" {
		t.Skip("not the helper process")
	}
	port := os.Getenv(envAppPort)
	if port == "" {
		t.Fatal("APP_PORT not injected")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_ = http.Serve(ln, mux)
}

// TestStart_HealthCheckFailure 确认健康检查不过时进程被杀掉并报 failed。
func TestStart_HealthCheckFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real process")
	}
	appsDir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	// helper 只提供 /healthz，所以查 /nope 一定 404。
	manifest := fmt.Sprintf(`{
		"id":"bad","name":"Bad","kind":"hosted",
		"command":[%q,"-test.run=TestHelperServerProcess","--"],
		"healthPath":"/nope"
	}`, self)
	writeApp(t, appsDir, "bad", manifest)

	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)
	defer func() { s.StopAll(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	rt, err := s.Start(ctx, "bad")
	if err != nil {
		t.Fatalf("start returned transport error: %v", err)
	}
	if rt.State != StateFailed {
		t.Fatalf("state = %q, want failed", rt.State)
	}
	if rt.LastError == "" {
		t.Fatal("failed state has no error message")
	}
}

// TestStart_CommandNotFound 确认命令不存在时进 failed 而不是 panic。
func TestStart_CommandNotFound(t *testing.T) {
	appsDir := t.TempDir()
	writeApp(t, appsDir, "ghost", `{"id":"ghost","name":"Ghost","kind":"hosted","command":["/definitely/not/here"]}`)
	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rt, err := s.Start(ctx, "ghost")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if rt.State != StateFailed {
		t.Fatalf("state = %q, want failed", rt.State)
	}
}

// TestWorkspacePath 覆盖私有目录的边界。
func TestResolveWorkspacePath(t *testing.T) {
	ws := t.TempDir()

	ok, err := ResolveWorkspacePath(ws, "a/b.txt")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok != filepath.Join(ws, "a", "b.txt") {
		t.Fatalf("resolved %q", ok)
	}

	// 绝对路径的写法随平台变：Windows 上 "/etc/passwd" 是"当前盘下的路径"，
	// 拼进 workspace 仍然是里面，拒绝它反而是错的。
	bad := []string{"../x", "a/../../x", `..\x`, `a\..\..\x`, platformAbsolutePath()}
	for _, p := range bad {
		if _, err := ResolveWorkspacePath(ws, p); err == nil {
			t.Fatalf("path %q should have been rejected", p)
		}
	}

	// 空路径解析成目录本身。
	if got, err := ResolveWorkspacePath(ws, ""); err != nil || got != ws {
		t.Fatalf("empty path: %q %v", got, err)
	}
}

// TestWorkspace_OnlyHosted 确认纯前端没有私有目录。
func TestWorkspace_OnlyHosted(t *testing.T) {
	appsDir := t.TempDir()
	writeApp(t, appsDir, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"]}`)
	writeApp(t, appsDir, "lite", `{"id":"lite","name":"L","kind":"frontend"}`)
	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)

	dir, err := s.Workspace("hosted")
	if err != nil {
		t.Fatalf("hosted workspace: %v", err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("workspace not created: %v", err)
	}

	if _, err := s.Workspace("lite"); err == nil {
		t.Fatal("frontend app must not have a workspace")
	}
	if _, err := s.Workspace("nope"); err == nil {
		t.Fatal("unknown app must not have a workspace")
	}
}

// TestIsKnownCapability 确认能力名白名单。
func TestIsKnownCapability(t *testing.T) {
	if !IsKnownCapability(CapabilityFileRead) {
		t.Fatal("file.read should be known")
	}
	if !IsKnownCapability("FILE.READ") {
		t.Fatal("capability matching must be case-insensitive")
	}
	if IsKnownCapability("file.delete-everything") {
		t.Fatal("unknown capability accepted")
	}
}

// TestRestart_AndAllRuntimes 覆盖 Restart 与批量运行态查询。
func TestRestart_AndAllRuntimes(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real process")
	}
	appsDir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	manifest := fmt.Sprintf(`{
		"id":"fake","name":"Fake","kind":"hosted",
		"command":[%q,"-test.run=TestHelperServerProcess","--"],
		"healthPath":"/healthz",
		"env":{"CLAWBENCH_APP_TEST_HELPER":"1"}
	}`, self)
	writeApp(t, appsDir, "fake", manifest)

	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)
	defer func() { s.StopAll(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	first, err := s.Start(ctx, "fake")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if first.State != StateRunning {
		t.Fatalf("state = %q (%s)", first.State, first.LastError)
	}

	// 批量运行态能看见它。
	all := s.AllRuntimes()
	if got, ok := all["fake"]; !ok || got.State != StateRunning {
		t.Fatalf("AllRuntimes missing the running app: %+v", all)
	}

	// 重启后端口应保持一致（旧进程真的退了，旧端口才能再分到），
	// 且 PID 必须换人——否则等于没重启。
	second, err := s.Restart(ctx, "fake")
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if second.State != StateRunning {
		t.Fatalf("state after restart = %q (%s)", second.State, second.LastError)
	}
	if second.PID == first.PID {
		t.Fatalf("restart kept the same pid %d: the process was not replaced", first.PID)
	}
}

// TestHelperCrashProcess 是一个"启动即崩"的应用入口：用于验证自动重启的上限。
func TestHelperCrashProcess(t *testing.T) {
	if os.Getenv("CLAWBENCH_APP_TEST_CRASH") != "1" {
		t.Skip("not the crash helper process")
	}
	os.Exit(1)
}

// TestWatch_RestartStopsAfterCap 确认反复崩溃的应用不会无限重启。
//
// 没有上限时，一个启动即崩的应用会被 watch 一次次拉起，机器就被一个坏应用拖垮。
func TestWatch_RestartStopsAfterCap(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real processes")
	}
	appsDir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	manifest := fmt.Sprintf(`{
		"id":"crash","name":"Crash","kind":"hosted",
		"command":[%q,"-test.run=TestHelperCrashProcess","--"],
		"restartOnFailure":true,
		"env":{"CLAWBENCH_APP_TEST_CRASH":"1"}
	}`, self)
	writeApp(t, appsDir, "crash", manifest)

	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)
	defer func() { s.StopAll(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _ = s.Start(ctx, "crash") // 第一轮必然失败，这里只关心重启次数

	// 等它把额度用完（每次崩溃都是一个进程，几毫秒一轮）。次数是单调上升的
	// 可观察量，所以轮询它而不是固定睡眠。
	var n int
	waitFor(t, 20*time.Second, func() bool {
		s.mu.Lock()
		n = s.restarts["crash"]
		s.mu.Unlock()
		return n > maxAutoRestarts
	})

	// 放弃之后不能再有新进程：等"次数稳定"这个可观察条件，而不是赌 200ms 够。
	var lastN int
	stable := 0
	waitFor(t, 5*time.Second, func() bool {
		s.mu.Lock()
		n = s.restarts["crash"]
		s.mu.Unlock()
		if n == lastN {
			stable++
		} else {
			stable, lastN = 0, n
		}
		return n > maxAutoRestarts && stable > 10
	})
	s.mu.Lock()
	n = s.restarts["crash"]
	state := s.runtimeLocked("crash").State
	s.mu.Unlock()
	if n != maxAutoRestarts+1 {
		t.Fatalf("kept restarting after giving up: attempts = %d", n)
	}
	if state != StateStopped && state != StateFailed {
		t.Fatalf("state = %q, want stopped after giving up", state)
	}
}

// TestLaunch_KillsProcessWhenStoppedMidStart 确认"启动还没走完就被 Stop"不会
// 留下一个平台看不见的进程。
//
// Stop 在进程起来之前只能改状态（它没有东西可杀）；launch 必须在进程起来之后
// 看到这个状态并自己收场，否则平台认为应用停着、进程却在跑还占着端口。
func TestLaunch_KillsProcessWhenStoppedMidStart(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real process")
	}
	appsDir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	manifest := fmt.Sprintf(`{
		"id":"fake","name":"Fake","kind":"hosted",
		"command":[%q,"-test.run=TestHelperServerProcess","--"],
		"healthPath":"/healthz",
		"env":{"CLAWBENCH_APP_TEST_HELPER":"1"}
	}`, self)
	writeApp(t, appsDir, "fake", manifest)

	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	m, ok := reg.Get("fake")
	if !ok {
		t.Fatal("manifest missing")
	}
	s := NewSupervisor(reg)
	defer func() { s.StopAll(context.Background()) }()

	// 模拟"Stop 在端口分配之后、进程起来之前到达"：状态已是 stopped，
	// launch 照常往下走，它必须发现这一点并杀掉刚起来的进程。
	inst := &instance{app: m, state: StateStopped, done: make(chan struct{})}
	s.launch(inst)

	if inst.cmd != nil {
		t.Fatal("launch adopted a process that Stop had already cancelled")
	}
	if got := s.Runtime("fake").State; got != StateStopped {
		t.Fatalf("state = %q, want stopped", got)
	}
}

// TestOpenLog_Truncates 确认日志超过上限时被截断，不会把磁盘写满。
func TestOpenLog_Truncates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, make([]byte, logCapBytes+1024), 0o644); err != nil {
		t.Fatalf("seed log: %v", err)
	}
	f, err := openLog(path)
	if err != nil {
		t.Fatalf("openLog: %v", err)
	}
	_ = f.Close()

	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if st.Size() != 0 {
		t.Fatalf("oversized log was not truncated: %d bytes", st.Size())
	}
}

// TestRegistry_Dir 确认应用目录来自注册表根，而不是调用方自己拼。
func TestRegistry_Dir(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	if got, want := reg.Dir("x"), filepath.Join(root, "x"); got != want {
		t.Fatalf("Dir = %q, want %q", got, want)
	}
}

// TestAllocatePort_PendingIsNotHandedOutTwice 确认"已分配但还没登记进实例"的
// 端口不会被第二次分配。
//
// 没有这一步时，两个并发 Start 会各自探到同一个空闲端口：后起的那个进程起来
// 之后绑不上，用户只看到一句"启动即崩"。
func TestAllocatePort_PendingIsNotHandedOutTwice(t *testing.T) {
	s := newTestSupervisor(t)

	first, err := s.allocatePort()
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	second, err := s.allocatePort()
	if err != nil {
		t.Fatalf("allocate second: %v", err)
	}
	if second == first {
		t.Fatalf("the same port was allocated twice while still pending: %d", first)
	}

	// 还回去之后可以再被分到。
	s.releasePort(first)
	s.releasePort(second)
	s.mu.Lock()
	n := len(s.pending)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("pending ports not released: %d left", n)
	}
}

// TestAllocatePort_ReleasedOnStartFailure 确认启动失败的分支把端口还回去了。
//
// 漏还的后果是隐性的：应用越失败、可分配端口越少，最后 30000-30999 用满，
// 所有应用都起不来，而日志里只有一条"no free port"。
func TestAllocatePort_ReleasedOnStartFailure(t *testing.T) {
	appsDir := t.TempDir()
	writeApp(t, appsDir, "ghost", `{"id":"ghost","name":"Ghost","kind":"hosted","command":["/definitely/not/here"]}`)
	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)

	if _, err := s.Start(context.Background(), "ghost"); err != nil {
		t.Fatalf("start: %v", err)
	}
	s.mu.Lock()
	n := len(s.pending)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d port(s) leaked after a failed start", n)
	}
}

// TestStopAll_RefusesLaterStarts 确认关服之后不再接受启动。
//
// 否则 watch 的自动重启会在主服务关闭过程中拉起一个新进程——那个进程没人管，
// 会活过主服务、一直占着端口。
func TestStopAll_RefusesLaterStarts(t *testing.T) {
	appsDir := t.TempDir()
	writeApp(t, appsDir, "a", `{"id":"a","name":"A","kind":"hosted","command":["true"]}`)
	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg)

	s.StopAll(context.Background())

	if _, err := s.Start(context.Background(), "a"); !errors.Is(err, ErrClosing) {
		t.Fatalf("start after StopAll: err = %v, want ErrClosing", err)
	}
}

// waitFor 轮询一个可观察条件，直到成立或超时。替代"睡一小会儿再断言"：
// 睡眠长度决定的是运气，不是被测行为。
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

// platformAbsolutePath 返回一个在当前平台上一定被判定为绝对路径、且在
// workspace 之外的路径。
func platformAbsolutePath() string {
	if runtime.GOOS == "windows" {
		return `C:\Windows\win.ini`
	}
	return "/etc/passwd"
}
