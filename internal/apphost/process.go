package apphost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 应用进程的生命周期参数。
//
// 这些值刻意保守：应用是用户随手写的代码，第一次启动慢一点是常态，
// 平台等不起只会让人以为"坏了"。
const (
	// healthTimeout 是端口通了之后，等 /healthz 返回 2xx 的最长时间。
	healthTimeout = 30 * time.Second
	// healthInterval 是健康检查的轮询间隔。
	healthInterval = 200 * time.Millisecond
	// stopGrace 是停止时从 SIGTERM 到 SIGKILL 的宽限期。
	stopGrace = 5 * time.Second
	// logCapBytes 是应用日志文件的上限，超过就截断重写。
	logCapBytes = 4 << 20
	// maxAutoRestarts 是连续自动重启的次数上限。超过就放弃，把失败原因留给
	// 用户看——一个启动即崩的应用不该让机器陪它重启到天亮。
	maxAutoRestarts = 3
	// autoRestartResetAfter 是"这一次算不算连续崩溃"的分界：跑过这么久再崩，
	// 说明它本来能工作，自动重启的计数重新从 0 算。
	autoRestartResetAfter = time.Minute
)

// State 是一个应用的运行态。
//
// **运行态只有这一个归属**：前端不能另存一份，否则会出现"界面显示在跑、
// 实际进程已经没了"这种最难排查的错位。
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateFailed   State = "failed"
	StateDisabled State = "disabled"
)

// Runtime 是一个应用此刻的运行情况。它是快照，不是活对象。
type Runtime struct {
	AppID     string `json:"appId"`
	State     State  `json:"state"`
	Port      int    `json:"port,omitempty"`
	PID       int    `json:"pid,omitempty"`
	StartedAt int64  `json:"startedAt,omitempty"`
	// LastError 是最近一次失败的原因，给用户看的。
	LastError string `json:"lastError,omitempty"`
}

// instance 是一个应用的运行态内部记录。
type instance struct {
	app *Manifest
	cmd *exec.Cmd

	state   State
	port    int
	started time.Time
	lastErr error

	// lastActive 是最后一次被用到的时间：启动完成、转发进来的任何请求、显式查询
	// 状态都会刷新它。闲置回收靠它判断"还有没有人用"。
	//
	// 从**启动成功那一刻**算起，不从 StateStarting 算：一个启动要几秒的应用，
	// 那几秒里它确实还没在服务任何人，但也不能被当成"闲置了很久"（第一版就是
	// 这么写的，测试里 50ms 的回收窗口直接把刚起来的应用杀了）。
	lastActive time.Time

	// logFile 是应用 stdout/stderr 的落点。
	logFile *os.File

	// done 在进程退出时关闭，用来让并发的 Start 等待这一次启动的结果。
	done chan struct{}
}

// Supervisor 负责起停全部应用进程。
//
// 它**不随主服务一次性拉起全部应用**：有人打开某个应用时才起。理由是应用可能
// 几十个，全起一遍会让主服务启动慢到不可接受，而且大部分根本没人用。
type Supervisor struct {
	registry *Registry
	appsDir  string

	// reserved 是绝不能分配给应用的端口（主服务端口、SSH 端口）。
	reserved []int

	mu  sync.Mutex
	run map[string]*instance
	// pending 是已经分配出去、但进程还没起来（或刚起来还没登记）的端口。
	//
	// 没有它就会有两段窗口拿到同一个端口：一是"探到空闲 → 进程绑定"之间，
	// 二是并发的两个 Start 各自探一遍都看到空闲。后者表现为后起的那个应用
	// 起得来但绑不上，用户只看到一句"启动即崩"。
	pending map[int]struct{}
	// closing 在主服务开始关闭时置位：此后的 Start 一律拒绝，watch 的自动
	// 重启也就不会再拉起一个活过主服务的孤儿进程。
	closing bool
	// restarts 记每个应用连续自动重启了几次。它是"连续"的：跑够久再崩算新
	// 一轮（见 watch），用户显式停止也会清零（见 Stop）。没有它，一个启动即崩
	// 的应用会被无限重启，机器就被一个坏应用拖垮了。
	restarts map[string]int
	// restartOverride 是详情页开关的即时值。清单里的 restartOnFailure 是
	// 持久来源，但运行中的实例拿着启动时的清单快照；开关改完要立刻影响
	// "下一次崩溃"，所以这里存一份覆盖值。主服务重启后清空，回到清单值。
	restartOverride map[string]bool
}

// NewSupervisor 建立托管器。reserved 是平台自己要用的端口，绝不能分给应用。
func NewSupervisor(registry *Registry, reserved ...int) *Supervisor {
	return &Supervisor{
		registry:        registry,
		appsDir:         registry.Root(),
		reserved:        reserved,
		run:             make(map[string]*instance),
		pending:         make(map[int]struct{}),
		restarts:        make(map[string]int),
		restartOverride: make(map[string]bool),
	}
}

// SetRestartOnFailure applies the detail-page switch immediately. The manifest
// remains the persisted source; this only covers the running instance, which
// holds the manifest snapshot from its start.
func (s *Supervisor) SetRestartOnFailure(id string, on bool) {
	s.mu.Lock()
	if s.restartOverride == nil {
		s.restartOverride = make(map[string]bool)
	}
	s.restartOverride[id] = on
	s.mu.Unlock()
}

// ForgetRestartOnFailure drops an override (app removed or reinstalled). The
// next start reads the manifest again.
func (s *Supervisor) ForgetRestartOnFailure(id string) {
	s.mu.Lock()
	delete(s.restartOverride, id)
	s.mu.Unlock()
}

// RestartOnFailure returns the effective value for the detail page: the
// in-process override if the user toggled it, otherwise the manifest default.
func (s *Supervisor) RestartOnFailure(id string) bool {
	s.mu.Lock()
	if v, ok := s.restartOverride[id]; ok {
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()
	m, ok := s.registry.Get(id)
	if !ok {
		return false
	}
	return m.Supervised()
}

// restartEnabled is the watch-side read: override first, then the manifest.
func (s *Supervisor) restartEnabled(inst *instance) bool {
	s.mu.Lock()
	if v, ok := s.restartOverride[inst.app.ID]; ok {
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()
	return inst.app.Supervised()
}

// Runtime 返回某个应用此刻的运行情况。
//
// **读取 instance 的字段必须在锁内**：这些字段会被 launch/watch/Stop 在各自的
// goroutine 里改写，锁外读是实打实的数据竞争（`-race` 抓到过：watch 写 state
// 的同时，一次状态查询正在读它）。
func (s *Supervisor) Runtime(id string) Runtime {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runtimeLocked(id)
}

// AllRuntimes 返回全部已知运行态，按 id 排序保证顺序稳定。
func (s *Supervisor) AllRuntimes() map[string]Runtime {
	s.mu.Lock()
	ids := make([]string, 0, len(s.run))
	for id := range s.run {
		ids = append(ids, id)
	}
	s.mu.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Runtime, len(ids))
	for _, id := range ids {
		out[id] = s.runtimeLocked(id)
	}
	return out
}

// ErrAppNotFound / ErrNoProcess 让调用方能区分"请求本身不成立"与"服务端故障"：
// 前者该报 4xx，后者报 5xx。只返回一段文字时，handler 只能一律猜 400。
var (
	ErrAppNotFound = errors.New("app not found")
	ErrNoProcess   = errors.New("frontend app has no process to start")
	// ErrClosing 表示主服务正在关闭，不再接受启动请求。
	ErrClosing = errors.New("app supervisor is shutting down")
)

// Start 启动一个应用。已经在跑时直接返回当前运行态（幂等）。
//
// 纯前端形态没有进程，调用它一律报错：它没有可起停的东西，返回"成功"会让人
// 以为后台真的起来了。
func (s *Supervisor) Start(ctx context.Context, id string) (Runtime, error) {
	m, ok := s.registry.Get(id)
	if !ok {
		return Runtime{AppID: id}, fmt.Errorf("%w: %q", ErrAppNotFound, id)
	}
	if m.Kind == KindFrontend {
		return Runtime{AppID: id, State: StateDisabled},
			fmt.Errorf("%w: %q is a frontend app", ErrNoProcess, id)
	}

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return Runtime{AppID: id}, fmt.Errorf("%w: %q", ErrClosing, id)
	}
	if inst := s.run[id]; inst != nil {
		switch inst.state {
		case StateRunning, StateStarting:
			// 已经在跑或正在起：不要起第二个。等它这一轮结束再回报。
			done := inst.done
			s.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return Runtime{AppID: id}, ctx.Err()
			}
			return s.Runtime(id), nil
		}
	}

	inst := &instance{
		app:   m,
		state: StateStarting,
		done:  make(chan struct{}),
	}
	s.run[id] = inst
	s.mu.Unlock()

	// 启动本身可能耗时（等健康检查），但**不能阻塞主服务**。失败只记在
	// 这个应用的运行态上，不影响别的应用，也不影响主服务。
	go s.launch(inst)

	select {
	case <-inst.done:
	case <-ctx.Done():
		return s.Runtime(id), ctx.Err()
	}
	return s.Runtime(id), nil
}

// Restart 先停再起。停止失败不阻止再起——用户点"重启"的意图就是"让它重新跑"。
func (s *Supervisor) Restart(ctx context.Context, id string) (Runtime, error) {
	_, _ = s.Stop(ctx, id)
	return s.Start(ctx, id)
}

// launch 完成一次启动：分端口、起进程、等健康检查。
func (s *Supervisor) launch(inst *instance) {
	defer close(inst.done)

	appDir := filepath.Join(s.appsDir, inst.app.ID)

	port, err := s.allocatePort()
	if err != nil {
		s.fail(inst, fmt.Errorf("cannot allocate port: %w", err))
		return
	}
	// 从这里到"登记 inst.port"之间，端口一直是 pending；任何提前退出的分支
	// 都必须还回去，否则它会被永久占着，30000-30999 用满之后就再也起不来新应用。
	adopted := false
	defer func() {
		if !adopted {
			s.releasePort(port)
		}
	}()

	cmd, logFile, err := s.buildCommand(inst.app, appDir, port)
	if err != nil {
		s.fail(inst, err)
		return
	}

	if err := cmd.Start(); err != nil {
		// 进程没起来，日志文件也就没人会关：Windows 上这会占住句柄，临时目录
		// 在测试清理时删不掉（"The process cannot access the file"）。
		_ = logFile.Close()
		s.fail(inst, fmt.Errorf("start process: %w", err))
		return
	}

	// 停止请求可能落在端口分配与进程起来之间。那种情况下 Stop 已经把状态置成
	// stopped 并直接返回（它没东西可杀），这里起来之后必须自己收场——否则平台
	// 认为应用停着，进程却在跑、还占着端口。
	s.mu.Lock()
	if inst.state == StateStopped {
		s.mu.Unlock()
		killProcessGroup(cmd.Process)
		_ = logFile.Close()
		return
	}
	inst.cmd = cmd
	inst.port = port
	// 同一次加锁里把 pending 换成 inst.port：先 release 再赋值，中间就会有人
	// 拿这个端口去起另一个应用。
	delete(s.pending, port)
	adopted = true
	inst.started = time.Now()
	inst.logFile = logFile
	s.mu.Unlock()

	slog.Info("app started", "app", inst.app.ID, "pid", cmd.Process.Pid, "port", port)

	// 等健康检查。这一步在后台 goroutine 里做，Start 的调用方等的是
	// inst.done，所以这里慢不会拖住请求以外的任何人。
	// watch 必须在健康检查**之前**就开始等：进程若在健康检查期间退出，
	// waitHealthy 要能立刻知道（exited 关闭），而不是空等到超时。
	//
	// 这一条踩过：先做健康检查、失败后才 startWatch，结果"启动即崩"的应用
	// 每次都要等满 30 秒超时，日志里那句真正的崩溃原因也晚 30 秒才出来。
	exited := make(chan struct{})
	go s.watch(inst, exited)

	if inst.app.HealthPath != "" {
		if err := waitHealthy(port, inst.app.HealthPath, healthTimeout, exited); err != nil {
			// 健康检查没过：进程还活着但服务不可用，杀掉它并报失败。
			// 留着只会得到一个"占着端口但不响应"的僵尸。
			killProcessGroup(cmd.Process)
			// 光说"连不上"等于什么都没说：应用崩在启动阶段时，真正的原因
			// 写在它自己的 stdout/stderr 里。把日志尾带上，用户才知道去看哪。
			s.fail(inst, fmt.Errorf("health check %s failed: %w%s",
				inst.app.HealthPath, err, tailHint(filepath.Join(appDir, "app.log"))))
			return
		}
	}

	// 进程可能在健康检查通过的同一瞬间死掉；watch 已经在跑，它会写 stopped。
	// 这里用 CompareAndSwap 式的写法：只有仍是 starting 才升为 running，
	// 免得把 watch 刚写下的 stopped 覆盖成 running。
	s.mu.Lock()
	if inst.state == StateStarting {
		inst.state = StateRunning
		inst.lastErr = nil
		// 从这一刻起才算"有人在用"。启动耗时的几秒不该被算成闲置。
		inst.lastActive = time.Now()
	}
	s.mu.Unlock()
}

// watch 等进程退出并把运行态更新掉。
//
// exited 在进程真正退出后关闭，供健康检查等待期间判定"它已经死了"。
func (s *Supervisor) watch(inst *instance, exited chan struct{}) {
	err := inst.cmd.Wait()
	close(exited)

	s.mu.Lock()
	// 已经被人显式停掉的情况：Stop 会把状态置成 stopped，这里不要覆盖它。
	stoppedOnPurpose := inst.state == StateStopped
	inst.state = StateStopped
	inst.port = 0
	if inst.logFile != nil {
		_ = inst.logFile.Close()
		inst.logFile = nil
	}
	s.mu.Unlock()

	if err != nil && !stoppedOnPurpose {
		slog.Warn("app exited", "app", inst.app.ID, "error", err)
	} else {
		slog.Info("app stopped", "app", inst.app.ID)
	}

	// 自动重启要有上限：应用反复崩时无限重启会把机器拖垮。
	// 跑够久再崩不算"连续"——那说明它本来能工作，给一轮新的额度。
	if err != nil && !stoppedOnPurpose && s.restartEnabled(inst) {
		s.mu.Lock()
		if !inst.started.IsZero() && time.Since(inst.started) > autoRestartResetAfter {
			s.restarts[inst.app.ID] = 0
		}
		s.restarts[inst.app.ID]++
		attempt := s.restarts[inst.app.ID]
		s.mu.Unlock()

		if attempt > maxAutoRestarts {
			slog.Warn("app keeps crashing; giving up auto-restart",
				"app", inst.app.ID, "attempts", attempt)
			return
		}
		slog.Info("restarting app after failure", "app", inst.app.ID, "attempt", attempt)
		_, _ = s.Start(context.Background(), inst.app.ID)
	}
}

// fail 记录失败并清理。
func (s *Supervisor) fail(inst *instance, err error) {
	slog.Warn("app failed to start", "app", inst.app.ID, "error", err)
	s.mu.Lock()
	inst.state = StateFailed
	inst.lastErr = err
	if inst.logFile != nil {
		_ = inst.logFile.Close()
		inst.logFile = nil
	}
	s.mu.Unlock()
}

// Stop 停止一个应用。没在跑时是无操作（幂等）。
func (s *Supervisor) Stop(ctx context.Context, id string) (Runtime, error) {
	s.mu.Lock()
	inst := s.run[id]
	// 停止是一个明确的"别跑了"：自动重启的额度跟着清零，下次再崩重新算。
	s.restarts[id] = 0
	if inst == nil || (inst.state != StateRunning && inst.state != StateStarting) {
		rt := s.runtimeLocked(id)
		s.mu.Unlock()
		return rt, nil
	}
	// 先置成 stopped，让 watch 知道这次是"故意停的"，不要触发自动重启。
	// 这一步对"还在分配端口、进程尚未起来"的启动也做：launch 会在进程起来
	// 之后看到这个状态并立刻把它杀掉（否则平台认为停了、进程却在跑）。
	inst.state = StateStopped
	var proc *os.Process
	if inst.cmd != nil {
		proc = inst.cmd.Process
	}
	done := inst.done
	s.mu.Unlock()

	if proc != nil {
		// 发 SIGKILL 到整个进程组：子进程继承了管道，只杀组长会让 Wait 一直阻塞
		// （做法照抄 internal/service/task_script.go）。
		killProcessGroup(proc)
	}

	// 等这一轮启动流程走完，避免 Stop 返回后 launch 又把状态改回 running。
	select {
	case <-done:
	case <-time.After(stopGrace):
	}

	s.mu.Lock()
	if inst.logFile != nil {
		_ = inst.logFile.Close()
		inst.logFile = nil
	}
	inst.port = 0
	// 停着的应用不持有"最后使用时间"：下次启动会重新记。留着旧值会让一次
	// 刚被停掉的应用在下一轮回收里立刻又被判成闲置（无害但没意义）。
	inst.lastActive = time.Time{}
	s.mu.Unlock()

	return s.Runtime(id), nil
}

// Touch 记一次"这个应用刚被用到"。
//
// 转发层每来一个请求就调一次——闲置回收靠它判断还有没有人用。只对 running
// 的应用生效：正在启动的应用由 launch 自己记，已经停掉的记了也没意义。
//
// 一次锁 + 一次时间赋值的开销不值得优化：转发本身的成本远高于它。
func (s *Supervisor) Touch(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inst := s.run[id]; inst != nil && inst.state == StateRunning {
		inst.lastActive = time.Now()
	}
}

// runtimeLocked 与 Runtime 相同，但要求调用方已持有 s.mu。
func (s *Supervisor) runtimeLocked(id string) Runtime {
	inst := s.run[id]
	if inst == nil {
		return Runtime{AppID: id, State: StateStopped}
	}
	rt := Runtime{AppID: id, State: inst.state, Port: inst.port}
	if inst.cmd != nil && inst.cmd.Process != nil {
		rt.PID = inst.cmd.Process.Pid
	}
	if !inst.started.IsZero() {
		rt.StartedAt = inst.started.UnixMilli()
	}
	if inst.lastErr != nil {
		rt.LastError = inst.lastErr.Error()
	}
	return rt
}

// StopAll 停掉全部应用进程。主服务退出时调用，保证不留下孤儿进程。
//
// 先置 closing：此后 Start 一律拒绝，watch 的自动重启就不会在主服务关闭的
// 过程中又拉起一个新进程——那种进程没人管，会活过主服务。并发停而不是一个
// 个来：每个 Stop 最多等 stopGrace，串行时应用一多就把退出时间拖成 N×5s。
func (s *Supervisor) StopAll(ctx context.Context) {
	s.mu.Lock()
	s.closing = true
	ids := make([]string, 0, len(s.run))
	for id, inst := range s.run {
		if inst.cmd != nil {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, _ = s.Stop(ctx, id)
		}(id)
	}
	wg.Wait()
}

// buildCommand 组装启动命令。
func (s *Supervisor) buildCommand(m *Manifest, appDir string, port int) (*exec.Cmd, *os.File, error) {
	if len(m.Command) == 0 {
		return nil, nil, fmt.Errorf("app %q has no command", m.ID)
	}

	dir := appDir
	if m.WorkingDir != "" {
		dir = filepath.Join(appDir, m.WorkingDir)
	}

	// 应用进程的生命周期由 Supervisor 管理，不跟随启动请求的 context：
	// 请求结束就杀掉应用会让"启动后立刻退出"变成常态。
	cmd := exec.Command(m.Command[0], m.Command[1:]...) //nolint:noctx // 见上
	cmd.Dir = dir

	// 环境变量：继承主服务的，再叠加清单里的，最后写死 APP_PORT。
	// APP_PORT 放最后是为了保证它一定是我们分配的那个——清单里写了也在
	// Validate 里被拒了，这里是第二道。
	cmd.Env = os.Environ()
	for k, v := range m.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Env = append(cmd.Env, envAppPort+"="+strconv.Itoa(port))

	// 私有目录：只有带后台的应用有，且由平台建好再告诉它。让应用自己拼
	// "../workspace" 等于把目录布局这个实现细节写进每个应用里。
	if m.Kind == KindHosted {
		ws := filepath.Join(appDir, WorkspaceDirName)
		if err := ensureDir(ws); err != nil {
			// 建不出目录不该阻止启动：应用可能压根不用它。但要留下痕迹，
			// 否则应用第一次写文件失败会变成"不知道为什么"。
			slog.Warn("app workspace unavailable", "app", m.ID, "dir", ws, "error", err)
		}
		cmd.Env = append(cmd.Env, envAppWorkspace+"="+ws)
	}

	logFile, err := openLog(filepath.Join(appDir, "app.log"))
	if err != nil {
		return nil, nil, fmt.Errorf("open app log: %w", err)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	// 独立进程组：停止时能连子进程一起收掉。
	setProcessGroup(cmd)

	return cmd, logFile, nil
}

// openLog 打开应用日志，超过上限时截断重写。
func openLog(path string) (*os.File, error) {
	if st, err := os.Stat(path); err == nil && st.Size() > logCapBytes {
		// 截断而不是滚动：第一版不需要保留历史，重要的是别把磁盘写满。
		if err := os.Truncate(path, 0); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// tailHint 读日志文件末尾，拼成一段可读的补充说明。读不到就返回空串——
// 诊断信息缺席不该让启动失败这件事本身变得无法处理。
func tailHint(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return ""
	}
	const tailBytes = 2 << 10
	offset := st.Size() - tailBytes
	if offset < 0 {
		offset = 0
	}
	buf := make([]byte, st.Size()-offset)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return ""
	}
	text := strings.TrimSpace(string(buf))
	if text == "" {
		return ""
	}
	return "; app log: " + text
}

// allocatePort 找一个可用的端口。
//
// 从 30000 往上试：避开常见服务端口，也避开主服务（20000）和 SSH（20001）。
// 分配的端口要经过"真的能监听"验证，只看空闲列表会出现"分出去又被人抢了"。
//
// 找到之后立刻记进 pending **在同一把锁里**：否则两个并发 Start 会各自探到
// 同一个空闲端口，后起的那个进程绑不上，用户看到的是"启动即崩"。
func (s *Supervisor) allocatePort() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	inUse := make(map[int]bool, len(s.run)+len(s.pending))
	for _, inst := range s.run {
		if inst.port > 0 {
			inUse[inst.port] = true
		}
	}
	for p := range s.pending {
		inUse[p] = true
	}
	for _, p := range s.reserved {
		inUse[p] = true
	}

	for port := 30000; port < 31000; port++ {
		if inUse[port] {
			continue
		}
		var lc net.ListenConfig
		ln, err := lc.Listen(context.Background(), "tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		s.pending[port] = struct{}{}
		return port, nil
	}
	return 0, fmt.Errorf("no free port in 30000-30999")
}

// releasePort 把一个还没被实例登记的端口还回去。重复调用无副作用。
func (s *Supervisor) releasePort(port int) {
	if port <= 0 {
		return
	}
	s.mu.Lock()
	delete(s.pending, port)
	s.mu.Unlock()
}

// waitHealthy 轮询健康检查路径直到通过或超时。
func waitHealthy(port int, path string, timeout time.Duration, exited <-chan struct{}) error {
	if path != "" && path[0] != '/' {
		path = "/" + path
	}
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(timeout)

	var lastErr error
	for time.Now().Before(deadline) {
		// 进程已经退出就不要再等了：它不会突然开始响应。
		select {
		case <-exited:
			if lastErr == nil {
				lastErr = fmt.Errorf("process exited before becoming healthy")
			}
			return lastErr
		default:
		}

		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
		if reqErr != nil {
			lastErr = reqErr
		} else if resp, err := client.Do(req); err == nil {
			code := resp.StatusCode
			_ = resp.Body.Close()
			if code >= 200 && code < 300 {
				return nil
			}
			lastErr = fmt.Errorf("status %d", code)
		} else {
			lastErr = err
		}
		time.Sleep(healthInterval)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("timeout")
	}
	return lastErr
}
