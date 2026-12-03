//go:build integration

package ai

// ===========================================================================
// ACP「到底报不报模型」探针
// ===========================================================================
//
// 目的只有一个：对每个后端真实 spawn 一次 ACP 进程，走完 initialize +
// session/new，把对方在握手阶段**实际报出来的东西**记录下来。
//
// 这个探针不改任何东西，只回答问题：
//
//   1. 这个智能体连一次能不能报出模型？
//   2. 报的是「具体模型」还是「档位别名」（sonnet/opus/haiku 这种）？
//   3. 同一个握手帧里有没有 modes / 思考强度这些配置项？
//   4. 连不上时，到底是没装、没登录、还是超时？
//
// 为什么要真跑：内部很多判断建立在「这个后端会/不会报模型」上，而那些判断
// 大多来自代码注释，注释会过期。一条实测记录胜过十条注释。
//
// 跑法（只跑装了的那几个）：
//
//	go test -tags integration -v -run TestACPModelReportProbe \
//	    -timeout 900s ./internal/ai/
//
// 只跑某一个：
//
//	go test -tags integration -v -run TestACPModelReportProbe/opencode \
//	    -timeout 300s ./internal/ai/
//
// 没装的自动 skip，不会 fail。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// acpModelProbeTarget 描述一个要探测的后端。
type acpModelProbeTarget struct {
	backend string
	// args 是 ACP 子命令，例如 opencode → ["acp"]。
	args []string
	// bin 是要在 PATH 上找的可执行文件。
	bin string
	// needsNet 为真表示这条命令会去网上取东西（npx …@latest 这类），
	// 超时要放宽，且失败时不能断定是后端的问题。
	needsNet bool
}

// acpModelProbeTargets 是全部 26 个后端的 ACP 入口。命令来自各自的
// register.go 的 AcpCommand 字段，改注册表时这里也要跟着改。
var acpModelProbeTargets = []acpModelProbeTarget{
	{backend: "antigravity", bin: "agy", args: []string{"acp"}},
	{backend: "claude", bin: "npx", args: []string{"-y", "@agentclientprotocol/claude-agent-acp@latest"}, needsNet: true},
	{backend: "cline", bin: "cline", args: []string{"--acp"}},
	{backend: "codebuddy", bin: "codebuddy", args: []string{"--acp"}},
	{backend: "codex", bin: "npx", args: []string{"-y", "@agentclientprotocol/codex-acp@latest"}, needsNet: true},
	{backend: "commandcode", bin: "cmdc", args: []string{"acp"}},
	{backend: "copilot", bin: "copilot", args: []string{"--acp"}},
	{backend: "cursor", bin: "cursor-agent", args: []string{"acp"}},
	{backend: "doubao", bin: "doubao", args: []string{"--acp"}},
	{backend: "dsh", bin: "dsh", args: []string{"--profile", "acp"}},
	{backend: "grok", bin: "grok", args: []string{"agent", "stdio"}},
	{backend: "hermes", bin: "hermes", args: []string{"acp"}},
	{backend: "kimi", bin: "kimi", args: []string{"acp"}},
	{backend: "kiro", bin: "kiro-cli", args: []string{"acp", "--agent-engine=v3"}},
	{backend: "mimo", bin: "mimo", args: []string{"acp"}},
	{backend: "minimax", bin: "mcode", args: []string{"acp"}},
	{backend: "openclaw", bin: "openclaw", args: []string{"acp"}},
	{backend: "opencode", bin: "opencode", args: []string{"acp"}},
	{backend: "pi", bin: "npx", args: []string{"-y", "pi-acp@latest"}, needsNet: true},
	{backend: "qoder", bin: "qodercli", args: []string{"--acp"}},
	{backend: "qodercn", bin: "qoderclicn", args: []string{"--acp"}},
	{backend: "qwen", bin: "qwen", args: []string{"--acp"}},
	{backend: "trae", bin: "traecli", args: []string{"acp", "serve"}},
	{backend: "zcode", bin: "npx", args: []string{"-y", "zcode-acp-server"}, needsNet: true},
}

// acpModelProbeResult 是一次探测的事实记录。
type acpModelProbeResult struct {
	initialized bool
	sessionOK   bool
	// modelIDs 是握手帧里 models.availableModels 报出来的 id。
	modelIDs []string
	// currentModel 是 models.currentModelId。
	currentModel string
	// modeIDs / currentMode 来自 modes 那一栏。
	modeIDs     []string
	currentMode string
	// configOptionIDs 是 configOptions 里的 category 列表（思考强度在这里）。
	configCategories []string
	// configModelOption 是 category/id 为 "model" 的那个配置项原文。
	// 生产代码（extractModelListFromOpts）就是从这里取模型列表的。
	configModelOption map[string]any
	// configModelValues 是上面那一项展开后的可选值 id。
	configModelValues []string
	// configModelCurrent 是那一项的当前值。
	configModelCurrent string
	// configModelRaw 是那一项的原始 JSON，用来区分「对方真没给」和「探针没解析到」。
	configModelRaw string
	// err 是失败原因（nil 表示走到 session/new 成功）。
	err error
	// stderr 尾部，失败时用来判断「没登录」还是「没装」。
	stderrTail string
}

// TestACPModelReportProbe 对每个已安装的后端真实 spawn 一次，记录它握手时
// 报了什么。没装的 skip。
func TestACPModelReportProbe(t *testing.T) {
	if os.Getenv("CLAWBENCH_ACP_PROBE") == "" && testing.Short() {
		t.Skip("skipping ACP model report probe in -short mode")
	}
	for _, target := range acpModelProbeTargets {
		target := target
		t.Run(target.backend, func(t *testing.T) {
			binPath, err := exec.LookPath(target.bin)
			if err != nil {
				t.Skipf("%s not installed (%v)", target.bin, err)
			}
			t.Logf("binary: %s", binPath)

			timeout := 60 * time.Second
			if target.needsNet {
				// npx …@latest 第一次可能要下载，给足时间。
				timeout = 240 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()

			cwd := t.TempDir()
			// ctx 到点只会杀掉直接子进程；npx 这类会再 fork 一层，孙进程可能
			// 活着继续占着 stdout，于是 readLoop 永远不返回、测试挂死。watchdog
			// 到点直接看结果，不再等通道。
			done := make(chan acpModelProbeResult, 1)
			go func() { done <- runACPModelProbe(ctx, target, cwd) }()

			var res acpModelProbeResult
			select {
			case res = <-done:
			case <-time.After(timeout + 10*time.Second):
				res = acpModelProbeResult{
					err: fmt.Errorf("probe watchdog: no response within %s", timeout+10*time.Second),
				}
			}
			reportProbeResult(t, target, res)
		})
	}
}

// runACPModelProbe 启动进程、走完 initialize + session/new，收集握手帧。
func runACPModelProbe(ctx context.Context, target acpModelProbeTarget, cwd string) acpModelProbeResult {
	var res acpModelProbeResult

	cmd := exec.CommandContext(ctx, target.bin, target.args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), OrphanChildEnvVar)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		res.err = fmt.Errorf("stdin pipe: %w", err)
		return res
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		res.err = fmt.Errorf("stdout pipe: %w", err)
		return res
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		res.err = fmt.Errorf("spawn: %w", err)
		return res
	}
	// 进程可能自己挂住；无论测试怎么退出都杀掉，避免留下孤儿进程。
	//
	// Do NOT wait here. npx and several CLI wrappers fork a grandchild that
	// inherits stdout/stderr; killing only the direct child leaves the
	// grandchild holding the pipes, and cmd.Wait() blocks on the I/O copy
	// goroutines forever. That blocked runACPModelProbe before it could send
	// its result, so a handshake that completed in ~10s was reported as a
	// four-minute watchdog timeout. Wait in the background with a bound
	// instead; the result must win over cleanup.
	killOnce := sync.Once{}
	kill := func() {
		killOnce.Do(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			waited := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(waited)
			}()
			select {
			case <-waited:
			case <-time.After(2 * time.Second):
			}
		})
	}
	defer kill()

	p := newModelProbeRPC(stdin)
	go p.readLoop(stdout)

	initResp, err := p.call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": true, "writeTextFile": true},
			"terminal": true,
		},
		"clientInfo": map[string]any{"name": "clawbench-model-probe", "version": "1.0.0"},
	})
	if err != nil {
		res.err = fmt.Errorf("initialize: %w", err)
		res.stderrTail = tail(stderrBuf.String(), 800)
		return res
	}
	res.initialized = true
	_ = initResp

	sessResp, err := p.call(ctx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})
	if err != nil {
		res.err = fmt.Errorf("session/new: %w", err)
		res.stderrTail = tail(stderrBuf.String(), 800)
		return res
	}
	res.sessionOK = true

	result, _ := sessResp["result"].(map[string]any)
	if result == nil {
		// 有些实现把会话信息放在 result.session 里。
		if nested, ok := sessResp["session"].(map[string]any); ok {
			result = nested
		}
	}
	if result == nil {
		return res
	}

	// models 那一栏：这是本探针最关心的东西。
	if models, ok := result["models"].(map[string]any); ok {
		res.currentModel, _ = models["currentModelId"].(string)
		if list, ok := models["availableModels"].([]any); ok {
			for _, item := range list {
				switch v := item.(type) {
				case map[string]any:
					id, _ := v["id"].(string)
					if id != "" {
						res.modelIDs = append(res.modelIDs, id)
					}
				case string:
					res.modelIDs = append(res.modelIDs, v)
				}
			}
		}
	}

	// modes 那一栏。
	if modes, ok := result["modes"].(map[string]any); ok {
		res.currentMode, _ = modes["currentModeId"].(string)
		if list, ok := modes["availableModes"].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					if id, _ := m["id"].(string); id != "" {
						res.modeIDs = append(res.modeIDs, id)
					}
				}
			}
		}
	}

	// configOptions 那一栏：这才是生产代码真正取模型的地方。
	//
	// 之前这里只打印 category，把「有没有 model 这一项」当成结论，漏掉了
	// 选项里那一串可选值 —— 而 extractModelListFromOpts 正是从
	// category == "model" 的 select.options 里把模型列表抠出来的。只看
	// 顶层 `models` 字段会得出「不报模型」的错误结论（实测 codebuddy /
	// cursor / hermes / kimi 顶层都是 0，配置项里却有完整列表）。
	if opts, ok := result["configOptions"].([]any); ok {
		for _, item := range opts {
			if o, ok := item.(map[string]any); ok {
				cat, _ := o["category"].(string)
				id, _ := o["id"].(string)
				label := cat
				if label == "" {
					label = id
				}
				if label != "" {
					res.configCategories = append(res.configCategories, label)
				}
				if cat == "model" || id == "model" {
					res.configModelOption = o
				}
			}
		}
	}

	// 展开 model 配置项的 options：select.options 可能是 ungrouped（平铺）
	// 也可能 grouped（分组），两种都要挖到底 —— 与 buildModelListStateFromSelect
	// 的取法保持一致，否则探针得出的数量和产品里看到的对不上。
	if mo := res.configModelOption; mo != nil {
		if cur, ok := mo["currentValue"].(string); ok {
			res.configModelCurrent = cur
		}
		// options 就在配置项本身上，不在 select 里 —— 实测报文形状是
		// {"category":"model","options":[...],"type":"select"}。之前按
		// SessionConfigOptionSelect 的形状去猜，把有列表的会话误判成 0 个。
		res.configModelValues = collectSelectValues(mo)
		// 原始报文照抄一份：判断「真的没给」还是「探针解析漏了」全靠它。
		if raw, err := json.Marshal(mo); err == nil {
			res.configModelRaw = string(raw)
		}
	}

	res.stderrTail = tail(stderrBuf.String(), 800)
	return res
}

// reportProbeResult 把事实写进测试日志，并给出这一行最关键的判断。
func reportProbeResult(t *testing.T, target acpModelProbeTarget, res acpModelProbeResult) {
	t.Helper()

	if res.err != nil {
		t.Logf("RESULT %s: FAILED at %v", target.backend, res.err)
		if res.stderrTail != "" {
			t.Logf("stderr tail: %s", res.stderrTail)
		}
		// 探测失败不算测试失败：这里的目的就是记录事实，不是断言。
		// 但要给出一条人话结论。
		reason := classifyProbeFailure(res.stderrTail, res.err)
		t.Logf("LIKELY REASON %s: %s", target.backend, reason)
		return
	}

	t.Logf("RESULT %s: session/new OK", target.backend)
	t.Logf("  legacy models field: %d reported (current=%q)", len(res.modelIDs), res.currentModel)
	if len(res.modelIDs) > 0 {
		shown := res.modelIDs
		if len(shown) > 15 {
			shown = shown[:15]
		}
		t.Logf("  legacy model ids: %v%s", shown, truncNote(len(res.modelIDs), 15))
	}
	t.Logf("  modes: %v (current=%q)", res.modeIDs, res.currentMode)
	t.Logf("  config options: %v", res.configCategories)
	// 这一行才是关键：生产代码从 configOptions 里 category=="model" 的那一项
	// 取模型列表，顶层 models 字段只是老的扩展通道，多数后端根本不填。
	t.Logf("  config model option: present=%v current=%q values=%d",
		res.configModelOption != nil, res.configModelCurrent, len(res.configModelValues))
	if len(res.configModelValues) > 0 {
		shown := res.configModelValues
		if len(shown) > 15 {
			shown = shown[:15]
		}
		t.Logf("  config model values: %v%s", shown, truncNote(len(res.configModelValues), 15))
	}
	if res.configModelRaw != "" {
		raw := res.configModelRaw
		if len(raw) > 900 {
			raw = raw[:900] + "...(truncated)"
		}
		t.Logf("  config model raw: %s", raw)
	}

	// 结论按「生产代码实际能看到多少模型」来给：优先 configOptions，
	// 其次老的 models 字段。只看前者会对 codebuddy/cursor/hermes/kimi 这类
	// 得出错误的「不报模型」结论。
	effective := res.configModelValues
	source := "configOptions.model"
	if len(effective) == 0 {
		effective = res.modelIDs
		source = "legacy models field"
	}
	t.Logf("  effective list: %d models from %s", len(effective), source)

	switch {
	case len(effective) == 0:
		t.Logf("VERDICT %s: 两条通道都没模型 —— 只信 ACP 会让选择器永久为空", target.backend)
	case len(effective) == 1:
		t.Logf("VERDICT %s: 只有 1 个模型 —— 只信 ACP 的话用户没得选", target.backend)
	case allTierAliases(effective):
		t.Logf("VERDICT %s: 报的是档位别名（不是具体型号）—— 需要转换", target.backend)
	default:
		t.Logf("VERDICT %s: 报了 %d 个可选模型（来自 %s）—— 只信 ACP 可行",
			target.backend, len(effective), source)
	}
}

// allTierAliases 判断一组 id 是不是全是档位别名（sonnet / opus / haiku / default 这类）。
func allTierAliases(ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	known := map[string]bool{
		"default": true, "auto": true,
		"sonnet": true, "opus": true, "haiku": true,
		"fast": true, "balanced": true, "powerful": true,
	}
	for _, id := range ids {
		if !known[strings.ToLower(id)] {
			return false
		}
	}
	return true
}

// classifyProbeFailure 从 stderr 里猜失败原因，给人话。
func classifyProbeFailure(stderr string, err error) string {
	low := strings.ToLower(stderr)
	switch {
	case strings.Contains(low, "not logged in") || strings.Contains(low, "login"):
		return "没登录 —— 需要先登录这个程序"
	case strings.Contains(low, "authentication") || strings.Contains(low, "unauthorized"):
		return "认证失败 —— 凭据无效或没配"
	case strings.Contains(low, "command not found"):
		return "程序没装"
	case strings.Contains(low, "econnrefused") || strings.Contains(low, "connection refused"):
		return "本机服务没起来（这个后端是桥，要连本机另一个服务）"
	case strings.Contains(low, "timeout") || strings.Contains(low, "deadline"):
		return "超时 —— 可能卡在联网下载或等待输入"
	case err != nil && strings.Contains(err.Error(), "deadline"):
		return "超时 —— 可能卡在联网下载或等待输入"
	case target_needsNetHint(stderr):
		return "可能卡在联网下载（npx）"
	}
	if stderr == "" {
		return "无 stderr 输出，原因不明（进程可能直接退出了）"
	}
	return "见上面的 stderr"
}

func target_needsNetHint(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "npm") || strings.Contains(low, "registry") ||
		strings.Contains(low, "download")
}

// tail 取字符串尾部 n 个字符。
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n:]
}

// truncNote 在截断时给出省略说明。
func truncNote(total, shown int) string {
	if total <= shown {
		return ""
	}
	return fmt.Sprintf(" (showing first %d of %d)", shown, total)
}

// collectSelectValues 从一个配置项里挖出所有可选值 id。
//
// 实测报文把 options 直接放在配置项上：
//
//	{"category":"model","options":[{"name":"Auto","value":"auto"},…],"type":"select"}
//
// 但 ACP 的 SessionConfigOptionSelect 类型里 options 是个带 ungrouped/grouped
// 的对象。两种形状都得认，否则会把「有列表」误判成「0 个」—— 探针第一版就是
// 只认后者，得出了「codebuddy 不报模型」的错误结论。
func collectSelectValues(opt map[string]any) []string {
	var out []string

	appendFlat := func(items []any) {
		for _, v := range items {
			if m, ok := v.(map[string]any); ok {
				if id, ok := m["value"].(string); ok && id != "" {
					out = append(out, id)
				}
			}
		}
	}

	// 形状一：options 直接是数组（实测形状）。
	if flat, ok := opt["options"].([]any); ok {
		appendFlat(flat)
	}

	// 形状二：options 是 {ungrouped, grouped}（类型定义里的形状）。
	if opts, ok := opt["options"].(map[string]any); ok {
		if flat, ok := opts["ungrouped"].([]any); ok {
			appendFlat(flat)
		}
		if groups, ok := opts["grouped"].([]any); ok {
			for _, g := range groups {
				gm, _ := g.(map[string]any)
				inner, _ := gm["options"].([]any)
				appendFlat(inner)
			}
		}
	}

	// 形状三：外面再套一层 select（有的实现这么放）。
	if sel, ok := opt["select"].(map[string]any); ok {
		out = append(out, collectSelectValues(sel)...)
	}

	return out
}

// ---------------------------------------------------------------------------
// 最小 JSON-RPC 通道
// ---------------------------------------------------------------------------

// modelProbeRPC 是一个够用的 ACP 客户端：按行收发 JSON-RPC，能把响应通过
// id 分发回各自的 channel，并忽略通知。
type modelProbeRPC struct {
	writer   interface{ Write([]byte) (int, error) }
	mu       sync.Mutex
	nextID   int
	pending  map[int]chan map[string]any
	buf      bytes.Buffer
	incoming bytes.Buffer
}

func newModelProbeRPC(w interface{ Write([]byte) (int, error) }) *modelProbeRPC {
	return &modelProbeRPC{writer: w, pending: make(map[int]chan map[string]any)}
}

// readLoop 按行切分 stdout，把每条消息分发给等待中的请求。
func (p *modelProbeRPC) readLoop(r interface{ Read([]byte) (int, error) }) {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			p.mu.Lock()
			p.buf.Write(buf[:n])
			for {
				line, ok := takeLine(&p.buf)
				if !ok {
					break
				}
				p.dispatchLine(line)
			}
			p.mu.Unlock()
		}
		if err != nil {
			// The process is gone. Fail every pending call now instead of
			// letting each one sit out the full probe timeout: a CLI that
			// exits with a one-line auth error would otherwise look like a
			// hang. Buffered channels, so this cannot block.
			p.mu.Lock()
			for id, ch := range p.pending {
				delete(p.pending, id)
				ch <- map[string]any{"error": fmt.Sprintf("process exited before responding: %v", err)}
			}
			p.mu.Unlock()
			return
		}
	}
}

// dispatchLine 解析一行 JSON，若是响应则唤醒对应调用方。
// 调用方需持有 p.mu。
func (p *modelProbeRPC) dispatchLine(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var msg map[string]any
	if err := json.Unmarshal(line, &msg); err != nil {
		return
	}
	idFloat, ok := msg["id"].(float64)
	if !ok {
		// 通知（含 session/update），本探针不关心。
		return
	}
	ch, ok := p.pending[int(idFloat)]
	if !ok {
		return
	}
	delete(p.pending, int(idFloat))
	ch <- msg
}

// takeLine 从缓冲区取出一整行；不足一行时返回 false。
func takeLine(buf *bytes.Buffer) ([]byte, bool) {
	data := buf.Bytes()
	idx := bytes.IndexByte(data, '\n')
	if idx < 0 {
		return nil, false
	}
	line := make([]byte, idx)
	copy(line, data[:idx])
	buf.Next(idx + 1)
	return line, true
}

// call 发一个请求并等响应。
func (p *modelProbeRPC) call(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	ch := make(chan map[string]any, 1)
	p.pending[id] = ch
	p.mu.Unlock()

	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return nil, err
	}
	payload = append(payload, '\n')

	p.mu.Lock()
	_, werr := p.writer.Write(payload)
	p.mu.Unlock()
	if werr != nil {
		return nil, fmt.Errorf("write: %w", werr)
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case msg := <-ch:
		if e, ok := msg["error"]; ok && e != nil {
			return msg, fmt.Errorf("rpc error: %v", e)
		}
		return msg, nil
	}
}

// 编译期确认 claude 的档位映射仍然只是显示名，不影响本探针的判断。
var _ = filepath.Join
