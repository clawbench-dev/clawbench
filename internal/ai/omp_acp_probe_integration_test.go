//go:build integration

package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ===========================================================================
// OMP (oh-my-pi) ACP — 接入探针
// ===========================================================================
//
// 目的：在把 OMP 作为 ACP 后端接入 ClawBench 之前（以及之后回归），用真实
// `omp acp` 进程实测 wire 形状。全部为**观测型**探针：事实写入 t.Logf，硬断言
// 只覆盖"必须成立才能接入"的前提。
//
// OMP 是 Pi 的分支，与上游 Pi 不同：它自带 ACP server（`omp acp`），不需要
// pi-acp 这类桥接适配器。结论记录在 docs/dev/omp_acp_probe_results.md。
//
// 关键问题：
//
//	P1  initialize 广告了什么（loadSession / sessionCapabilities / _meta.steering）？
//	P2  session/new 返回哪些 modes 与 configOptions（mode/model/thinking）？
//	P3  一轮 prompt 的事件形状（agent_message_chunk / tool_call / usage）？
//	P4  工具：write 的 title/kind/locations，bash 的权限询问与执行走向？
//	P5  轮中 `_session/steering` 与 session/cancel 的行为？
//	P6  session/{list,load,resume,fork,close} 哪些方法名可用？
//
// 运行：
//
//	MINIMAX_API_KEY=... go test -tags integration -v \
//	    -run 'TestOMPACPProbe' -timeout 900s ./internal/ai/
//
// 需要本机安装 omp（npm 包需要 bun ≥ 1.4.4；官方 installer 是独立二进制）。
// 已登录 ~/.omp（agent.db 有凭据）时可省略 MINIMAX_API_KEY。模型可用
// OMP_PROBE_MODEL 覆盖，默认 minimax-cn/MiniMax-M3。

// ompProbeDefaultModel 是探针默认模型（ACP 里模型 id 是 "provider/model"）。
const ompProbeDefaultModel = "minimax-cn/MiniMax-M3"

// ompProbeArgs 返回 `omp acp` 的 argv。
//
// The model is passed as a global flag (the ACP subcommand parses them even
// though `omp acp --help` lists none). Credentials are NOT passed on argv: OMP
// reads them from provider environment variables, so the probe sets
// MINIMAX_CN_API_KEY instead (see startOMPProbe).
func ompProbeArgs() []string {
	return []string{"acp", "--model", ompProbeModel()}
}

func ompProbeModel() string {
	if v := os.Getenv("OMP_PROBE_MODEL"); v != "" {
		return v
	}
	return ompProbeDefaultModel
}

// requireOMPACP skips the probe when the CLI or credentials are missing.
func requireOMPACP(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("omp"); err != nil {
		t.Skip("omp CLI not installed, skipping OMP ACP probe")
	}
	if os.Getenv("MINIMAX_API_KEY") != "" {
		return
	}
	home, err := os.UserHomeDir()
	if err == nil {
		if _, statErr := os.Stat(filepath.Join(home, ".omp", "agent", "agent.db")); statErr == nil {
			return
		}
	}
	t.Skip("no OMP credentials: set MINIMAX_API_KEY or sign in once with `omp`")
}

// ---------------------------------------------------------------------------
// Raw JSON-RPC probe (newline-delimited JSON over stdio)
// ---------------------------------------------------------------------------

type ompProbe struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	mu     sync.Mutex
	nextID int
	pend   map[int]chan map[string]any
	notes  []map[string]any
	reqs   []string // agent → client request methods, in order
}

func startOMPProbe(t *testing.T, ctx context.Context) *ompProbe {
	t.Helper()

	args := ompProbeArgs()
	cmd := exec.CommandContext(ctx, "omp", args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), OrphanChildEnvVar)
	// OMP reads one env var per provider: provider "minimax-cn" (the CN endpoint)
	// uses MINIMAX_CN_API_KEY, while MINIMAX_API_KEY belongs to the global
	// "minimax" provider (a CN key 401s there). The probe's default model is the
	// CN one, so map the key across.
	if key := os.Getenv("MINIMAX_API_KEY"); key != "" {
		cmd.Env = append(cmd.Env, "MINIMAX_CN_API_KEY="+key)
	}
	// `omp` installed through npm is a bun bundle; make the common bun location
	// reachable even when the test process' PATH lacks it.
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Env = append(cmd.Env, "PATH="+filepath.Join(home, ".bun", "bin")+":"+os.Getenv("PATH"))
	}

	stdin, err := cmd.StdinPipe()
	require.NoError(t, err, "stdin pipe")
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err, "stdout pipe")
	require.NoError(t, cmd.Start(), "spawn omp %s", strings.Join(args, " "))
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	p := &ompProbe{cmd: cmd, stdin: stdin, pend: map[int]chan map[string]any{}}
	go p.readLoop(stdout)
	return p
}

func (p *ompProbe) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		if id, ok := msg["id"].(float64); ok {
			if _, hasResult := msg["result"]; hasResult {
				if ch, ok := p.takePending(int(id)); ok {
					ch <- msg
				}
				continue
			}
			if _, hasError := msg["error"]; hasError {
				if ch, ok := p.takePending(int(id)); ok {
					ch <- msg
				}
				continue
			}
			// Agent → client request (has id + method).
			if method, ok := msg["method"].(string); ok {
				p.recordRequest(method)
				p.answerAgentRequest(msg)
				continue
			}
		}
		if method, ok := msg["method"].(string); ok {
			p.recordNotification(method, msg)
		}
	}
}

func (p *ompProbe) takePending(id int) (chan map[string]any, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch, ok := p.pend[id]
	if ok {
		delete(p.pend, id)
	}
	return ch, ok
}

func (p *ompProbe) recordRequest(method string) {
	p.mu.Lock()
	p.reqs = append(p.reqs, method)
	p.mu.Unlock()
}

func (p *ompProbe) recordNotification(method string, msg map[string]any) {
	p.mu.Lock()
	p.notes = append(p.notes, msg)
	p.mu.Unlock()
}

// answerAgentRequest keeps the agent unblocked. The probe advertises no fs or
// terminal capability, so the only request expected is a permission prompt.
func (p *ompProbe) answerAgentRequest(msg map[string]any) {
	id := int(msg["id"].(float64))
	method, _ := msg["method"].(string)
	if method != "session/request_permission" {
		p.write(map[string]any{
			"jsonrpc": "2.0", "id": id,
			"error": map[string]any{"code": -32601, "message": "probe does not implement " + method},
		})
		return
	}
	optionID := "allow_once"
	if params, ok := msg["params"].(map[string]any); ok {
		if opts, ok := params["options"].([]any); ok {
			for _, raw := range opts {
				opt, _ := raw.(map[string]any)
				if oid, _ := opt["optionId"].(string); strings.HasPrefix(oid, "allow") {
					optionID = oid
					break
				}
			}
		}
	}
	p.write(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}},
	})
}

func (p *ompProbe) write(msg map[string]any) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = p.stdin.Write(append(data, '\n'))
}

func (p *ompProbe) request(ctx context.Context, method string, params any, timeout time.Duration) (map[string]any, error) {
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	ch := make(chan map[string]any, 1)
	p.pend[id] = ch
	p.mu.Unlock()

	p.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})

	select {
	case msg := <-ch:
		if errVal, ok := msg["error"]; ok {
			return nil, fmt.Errorf("%s: %v", method, errVal)
		}
		result, _ := msg["result"].(map[string]any)
		return result, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("%s: timeout after %s", method, timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// mark returns the current notification count, for slicing "this turn".
func (p *ompProbe) mark() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.notes)
}

func (p *ompProbe) notesSince(mark int) []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]map[string]any(nil), p.notes[mark:]...)
}

func (p *ompProbe) requestMethods() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.reqs...)
}

// updatesSince returns the session/update payloads of one turn.
func updatesSince(notes []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(notes))
	for _, n := range notes {
		if n["method"] != "session/update" {
			continue
		}
		params, _ := n["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		if update != nil {
			out = append(out, update)
		}
	}
	return out
}

func updateKindOf(update map[string]any) string {
	kind, _ := update["sessionUpdate"].(string)
	return kind
}

// agentText joins agent_message_chunk text from one turn.
func agentText(updates []map[string]any) string {
	var b strings.Builder
	for _, u := range updates {
		if updateKindOf(u) != "agent_message_chunk" {
			continue
		}
		if c, ok := u["content"].(map[string]any); ok {
			if text, ok := c["text"].(string); ok {
				b.WriteString(text)
			}
		}
	}
	return b.String()
}

func initializeOMPProbe(t *testing.T, ctx context.Context) (*ompProbe, string, map[string]any) {
	t.Helper()
	p := startOMPProbe(t, ctx)

	init, err := p.request(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			// Declare nothing: with fs/terminal advertised, OMP routes writes and
			// commands through the CLIENT (fs/write_text_file, terminal/create)
			// and a client that does not implement them fails the tool.
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
			"auth":     map[string]any{"terminal": false},
		},
	}, 90*time.Second)
	require.NoError(t, err, "initialize")
	t.Logf("P1 initialize: %s", ompJSON(init))

	newResp, err := p.request(ctx, "session/new", map[string]any{
		"cwd": p.cmd.Dir, "mcpServers": []any{},
	}, 120*time.Second)
	require.NoError(t, err, "session/new")
	t.Logf("P2 session/new: %s", ompJSON(newResp))

	sessionID, _ := newResp["sessionId"].(string)
	require.NotEmpty(t, sessionID, "session/new must return a sessionId")
	return p, sessionID, newResp
}

func ompJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	if len(data) > 4000 {
		return string(data[:4000]) + "…"
	}
	return string(data)
}

// ---------------------------------------------------------------------------
// P1 — capabilities
// ---------------------------------------------------------------------------

func TestOMPACPProbe_InitializeCapabilities(t *testing.T) {
	requireOMPACP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	p := startOMPProbe(t, ctx)
	init, err := p.request(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]any{}, "terminal": false},
	}, 90*time.Second)
	require.NoError(t, err, "initialize")

	caps, _ := init["agentCapabilities"].(map[string]any)
	require.NotNil(t, caps, "initialize must return agentCapabilities")
	assert.Equal(t, true, caps["loadSession"], "OMP implements session/load")

	sessionCaps, _ := caps["sessionCapabilities"].(map[string]any)
	for _, key := range []string{"list", "fork", "resume", "close"} {
		assert.Contains(t, sessionCaps, key, "sessionCapabilities must advertise %q", key)
	}

	promptCaps, _ := caps["promptCapabilities"].(map[string]any)
	assert.Equal(t, true, promptCaps["image"], "OMP accepts image input")

	mcpCaps, _ := caps["mcpCapabilities"].(map[string]any)
	assert.Equal(t, true, mcpCaps["http"], "OMP accepts HTTP MCP servers")

	// Typed SDK structs drop _meta, so the steering advertisement only shows on
	// the raw wire — ClawBench gates its steering policy on it.
	meta, _ := init["_meta"].(map[string]any)
	steering, _ := meta["steering"].(map[string]any)
	assert.Equal(t, true, steering["supported"], "OMP advertises _meta.steering.supported")

	authMethods, _ := init["authMethods"].([]any)
	require.NotEmpty(t, authMethods, "initialize must advertise an auth method")
	t.Logf("P1 CONFIRMED: capabilities %s", ompJSON(caps))
}

// ---------------------------------------------------------------------------
// P2/P3 — session/new shape and one prompt turn
// ---------------------------------------------------------------------------

func TestOMPACPProbe_SessionAndPrompt(t *testing.T) {
	requireOMPACP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()

	p, sessionID, created := initializeOMPProbe(t, ctx)

	// session/new must advertise the three controls ClawBench renders.

	opts, _ := created["configOptions"].([]any)
	require.NotEmpty(t, opts, "session/new must return configOptions")
	byCategory := map[string]map[string]any{}
	for _, raw := range opts {
		opt, _ := raw.(map[string]any)
		if cat, _ := opt["category"].(string); cat != "" {
			byCategory[cat] = opt
		}
	}
	for _, cat := range []string{"mode", "model", "thought_level"} {
		require.Contains(t, byCategory, cat, "configOptions must include the %q option", cat)
	}
	modelOpt := byCategory["model"]
	modelValues, _ := modelOpt["options"].([]any)
	require.NotEmpty(t, modelValues, "model option must list selectable models")
	firstModel, _ := modelValues[0].(map[string]any)
	modelID, _ := firstModel["value"].(string)
	assert.Contains(t, modelID, "/", "model ids are provider/model")

	modes, _ := created["modes"].(map[string]any)
	availableModes, _ := modes["availableModes"].([]any)
	require.NotEmpty(t, availableModes, "session/new must return availableModes")
	t.Logf("P2 CONFIRMED: modes=%s configOptions=%s", ompJSON(modes), ompJSON(opts))

	// P3: one plain turn.
	mark := p.mark()
	res, err := p.request(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": "Reply with exactly: OMP-ACP-OK"}},
	}, 240*time.Second)
	require.NoError(t, err, "session/prompt")

	updates := updatesSince(p.notesSince(mark))
	assert.Equal(t, "end_turn", res["stopReason"])
	assert.Equal(t, "OMP-ACP-OK", strings.TrimSpace(agentText(updates)))

	usage, _ := res["usage"].(map[string]any)
	assert.NotZero(t, usage["outputTokens"], "prompt response carries token usage")
	t.Logf("P3 CONFIRMED: stopReason=%v usage=%s", res["stopReason"], ompJSON(usage))
}

// ---------------------------------------------------------------------------
// P4 — tool calls: write (kind=edit) and bash (permission)
// ---------------------------------------------------------------------------

func TestOMPACPProbe_ToolCalls(t *testing.T) {
	requireOMPACP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 360*time.Second)
	defer cancel()

	p, sessionID, _ := initializeOMPProbe(t, ctx)

	mark := p.mark()
	res, err := p.request(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": "Use the write tool to create probe-write.txt in the current directory with exactly the text hello. Then run `echo done` with bash. Then reply DONE."}},
	}, 300*time.Second)
	require.NoError(t, err, "session/prompt")

	updates := updatesSince(p.notesSince(mark))
	var titles []string
	for _, u := range updates {
		if kind := updateKindOf(u); kind == "tool_call" {
			title, _ := u["title"].(string)
			titles = append(titles, title)
			t.Logf("P4 tool_call: %s", ompJSON(u))
			if strings.HasPrefix(title, "write:") {
				locations, _ := u["locations"].([]any)
				require.NotEmpty(t, locations, "write tool_call must carry locations")
			}
		}
	}
	require.NotEmpty(t, titles, "the turn must produce tool_call frames")

	written, readErr := os.ReadFile(filepath.Join(p.cmd.Dir, "probe-write.txt"))
	require.NoError(t, readErr, "the write tool must create the file")
	assert.Contains(t, string(written), "hello")

	// The client advertised no terminal, so bash runs inside OMP — but only
	// after a permission prompt, which the probe auto-approves.
	reqs := p.requestMethods()
	t.Logf("P4 agent→client requests: %v", reqs)
	assert.Contains(t, reqs, "session/request_permission", "bash must ask for permission")
	assert.NotContains(t, reqs, "fs/write_text_file", "no fs capability was advertised")
	assert.NotContains(t, reqs, "terminal/create", "no terminal capability was advertised")
	t.Logf("P4 CONFIRMED: stopReason=%v titles=%v", res["stopReason"], titles)
}

// ---------------------------------------------------------------------------
// P5 — mid-turn steering + cancel
// ---------------------------------------------------------------------------

func TestOMPACPProbe_SteeringAndCancel(t *testing.T) {
	requireOMPACP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 360*time.Second)
	defer cancel()

	p, sessionID, _ := initializeOMPProbe(t, ctx)

	// Idle steering is a clean decline, not an error.
	idle, err := p.request(ctx, "_session/steering", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": "noop"}},
	}, 30*time.Second)
	require.NoError(t, err, "_session/steering must exist")
	assert.Equal(t, "promptRequired", idle["outcome"])

	// Start a turn that keeps the agent busy, steer into it, then cancel.
	type promptResult struct {
		res map[string]any
		err error
	}
	done := make(chan promptResult, 1)
	go func() {
		res, err := p.request(ctx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt":    []map[string]any{{"type": "text", "text": "Run this bash command: sleep 12. Then reply SLOWDONE."}},
		}, 300*time.Second)
		done <- promptResult{res, err}
	}()

	time.Sleep(4 * time.Second)
	steered, steerErr := p.request(ctx, "_session/steering", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": "Also mention BANANA in your final reply."}},
	}, 30*time.Second)
	require.NoError(t, steerErr, "mid-turn steering")
	assert.Equal(t, "injected", steered["outcome"])

	p.write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sessionID}})

	select {
	case got := <-done:
		require.NoError(t, got.err, "the cancelled prompt must still answer")
		assert.Equal(t, "cancelled", got.res["stopReason"], "session/cancel must end the turn as cancelled")
		t.Logf("P5 CONFIRMED: steering=%v cancel=%v", steered, got.res["stopReason"])
	case <-time.After(120 * time.Second):
		t.Fatal("P5 FAILED: prompt did not return after session/cancel")
	}
}

// ---------------------------------------------------------------------------
// L2 — ClawBench 生产链路（ACPBackend.ExecuteStream）
// ---------------------------------------------------------------------------

// TestOMPACPProbe_ProductionPath drives the same path chat uses: the backend
// spawns `omp acp`, creates a session, applies the model through the config
// option, and streams a reply back as StreamEvents.
func TestOMPACPProbe_ProductionPath(t *testing.T) {
	requireOMPACP(t)
	if key := os.Getenv("MINIMAX_API_KEY"); key != "" {
		t.Setenv("MINIMAX_CN_API_KEY", key)
	}

	agent := &model.Agent{
		ID:         "omp-probe",
		Name:       "OMP Probe",
		Backend:    "omp",
		Transport:  "acp-stdio",
		AcpCommand: "omp acp",
	}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err, "NewACPBackend")

	sessionID := uuid.New().String()
	cleanupConn(t, sessionID)

	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()

	ch, err := backend.ExecuteStream(ctx, ChatRequest{
		Prompt:    "Reply with exactly: OMP-ACP-OK",
		SessionID: sessionID,
		WorkDir:   t.TempDir(),
		Model:     ompProbeModel(),
	})
	require.NoError(t, err, "ExecuteStream should not return an error")

	events := collectACPEvents(t, ch, 240*time.Second)
	t.Logf("L2 event types: %v", acpEventTypes(events))
	content := concatACPContent(events)
	t.Logf("L2 concatenated content: %.200q", content)

	requireDoneEvent(t, events)
	requireNoErrorEvents(t, events)
	require.Contains(t, content, "OMP-ACP-OK",
		"L2 FAILED: the production ACP path did not deliver the reply")
}

// ---------------------------------------------------------------------------
// P6 — session lifecycle method names
// ---------------------------------------------------------------------------

func TestOMPACPProbe_SessionLifecycle(t *testing.T) {
	requireOMPACP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()

	p, sessionID, _ := initializeOMPProbe(t, ctx)

	// The probe's session was never prompted, so list may hide it; the call
	// itself must still answer with a sessions array.
	list, err := p.request(ctx, "session/list", map[string]any{"cwd": p.cmd.Dir}, 60*time.Second)
	require.NoError(t, err, "session/list")
	assert.Contains(t, list, "sessions")

	// Fork is the stable method name; the `unstable_` prefix answers
	// "Unknown ACP ext method".
	forked, err := p.request(ctx, "session/fork", map[string]any{
		"sessionId": sessionID, "cwd": p.cmd.Dir, "mcpServers": []any{},
	}, 120*time.Second)
	require.NoError(t, err, "session/fork")
	forkID, _ := forked["sessionId"].(string)
	assert.NotEmpty(t, forkID)
	assert.NotEqual(t, sessionID, forkID)

	loaded, err := p.request(ctx, "session/load", map[string]any{
		"sessionId": sessionID, "cwd": p.cmd.Dir, "mcpServers": []any{},
	}, 120*time.Second)
	require.NoError(t, err, "session/load")
	assert.NotEmpty(t, loaded["configOptions"], "load replays the same config surface")

	resumed, err := p.request(ctx, "session/resume", map[string]any{
		"sessionId": sessionID, "cwd": p.cmd.Dir, "mcpServers": []any{},
	}, 120*time.Second)
	require.NoError(t, err, "session/resume")
	assert.NotEmpty(t, resumed["configOptions"])

	_, err = p.request(ctx, "session/close", map[string]any{"sessionId": forkID}, 60*time.Second)
	require.NoError(t, err, "session/close")
	t.Logf("P6 CONFIRMED: list/fork/load/resume/close all answered")
}
