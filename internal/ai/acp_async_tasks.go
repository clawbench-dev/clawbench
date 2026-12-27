package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	acp "github.com/coder/acp-go-sdk"
)

var errBackgroundFollowup = errors.New("background follow-up")

const backgroundEventKey = "clawbench/backgroundEvent"

// finishedTaskCap bounds the finishedTasks set. The set exists for one purpose:
// a repeated "started" announcement for an id that already finished must not
// revive it. A connection sees hundreds of tasks, and the only other clear point
// is teardown, so the set is trimmed to the newest N ids instead of growing for
// the life of the connection.
const finishedTaskCap = 256

// The SDK drops extension fields. Carry these two lifecycle edges through its
// ordered notification queue, so an end cannot overtake the final text chunk
// and a spawn is processed before the response to session/prompt.
//
// replies is how many prompts the agent had answered when it wrote the line.
// The SDK may run a frame that follows a response before the goroutine waiting
// for that response, so the order on the wire is recorded here.
func normalizeAsyncTaskUpdate(line []byte, replies int) []byte {
	if !bytes.Contains(line, []byte(`"async_task_`)) {
		return line
	}
	var frame struct {
		Method string `json:"method"`
		Params struct {
			SID    string `json:"sessionId"`
			Update struct {
				Kind        string `json:"sessionUpdate"`
				ID          string `json:"asyncTaskId"`
				TaskType    string `json:"taskType"`
				State       string `json:"state"`
				Description string `json:"description"`
				Summary     string `json:"summary"`
			} `json:"update"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &frame) != nil || frame.Method != "session/update" || frame.Params.SID == "" {
		return line
	}
	u := frame.Params.Update
	if u.ID == "" {
		return line
	}
	switch u.Kind {
	case "async_task_spawned":
		u.State = "started"
	case "async_task_state_update":
		if u.State != "completed" && u.State != "failed" && u.State != "stopped" {
			return line
		}
	default:
		return line
	}
	event := map[string]any{
		"id": u.ID, "kind": u.TaskType, "state": u.State,
		"description": u.Description, "summary": u.Summary, "replies": replies,
	}
	update := map[string]any{
		"sessionUpdate": "session_info_update",
		"_meta":         map[string]any{backgroundEventKey: event},
	}
	out, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": frame.Method,
		"params": map[string]any{"sessionId": frame.Params.SID, "update": update},
	})
	return out
}

// isPromptReply reports whether line is the agent's response to a prompt.
func isPromptReply(line []byte) bool {
	if !bytes.Contains(line, []byte(`"stopReason"`)) {
		return false
	}
	var frame struct {
		Method string `json:"method"`
		Result struct {
			StopReason string `json:"stopReason"`
		} `json:"result"`
	}
	return json.Unmarshal(line, &frame) == nil && frame.Method == "" && frame.Result.StopReason != ""
}

// A prompt that hands work to the background keeps its original route and
// runner through the agent's follow-up. Each task has its own identity. A
// completed shell and the subsequent autonomous turn have DIFFERENT ids.
type promptBackgroundWork struct {
	expectFollowup bool
	commands       *asyncCommandReply // optional native agy command-completion signals
	mu             sync.Mutex
	active         map[string]string
	spawnedAt      map[string]int // task id to the replies seen when it started
	finished       map[string]bool
	changed        chan struct{}
	waiting        bool
	followup       bool
	subagents      map[string]struct{}
	suppressStall  atomic.Bool
	sawTurn        bool
	turnErr        error
}

func newPromptBackgroundWork() *promptBackgroundWork {
	return &promptBackgroundWork{active: make(map[string]string), spawnedAt: make(map[string]int), changed: make(chan struct{}, 1)}
}

//nolint:unparam // conn 与 observeTo 成对保留，测试直接调 observe 时传 nil（不碰连接）
func (w *promptBackgroundWork) observe(id, kind, state, description, summary string, ch chan<- StreamEvent, conn *ACPConn) {
	w.observeTo(id, kind, state, description, summary, 0, func(ev StreamEvent) {
		emitStreamEvent(ch, acpNotificationSource, ev)
	}, conn)
}

func (w *promptBackgroundWork) observeTo(id, kind, state, description, summary string, replies int, emit func(StreamEvent), conn *ACPConn) {
	w.mu.Lock()
	defer w.mu.Unlock()
	previous, known := w.active[id]
	if state == "started" {
		if known || w.finished[id] {
			return
		}
		w.active[id] = kind
		w.spawnedAt[id] = replies
		w.sawTurn = w.sawTurn || kind == "turn"
		if conn != nil {
			conn.RecordTurnOutput()
		}
	} else {
		if !known {
			return
		}
		kind = previous
		w.finishLocked(id, kind, state, summary, replies)
	}
	if conn != nil {
		// Detached work can legitimately be silent for longer than the prompt
		// watchdog. Once only the model is outstanding its watchdog applies again.
		conn.TouchModelProgress()
		conn.TouchSessionUpdate()
	}
	if kind != "turn" {
		emit(backgroundTaskCard(id, state, description, summary))
	}
	w.updateWatchdog()
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

func (w *promptBackgroundWork) finishLocked(id, kind, state, summary string, replies int) {
	delete(w.active, id)
	if w.finished == nil {
		w.finished = make(map[string]bool)
	}
	w.finished[id] = true
	if kind == "turn" {
		w.followup = false
		if state != "completed" {
			w.turnErr = fmt.Errorf("background turn %s: %s", state, summary)
		}
	} else if w.expectFollowup && state != "stopped" && (w.waiting || replies > w.spawnedAt[id]) {
		// The agent had answered the prompt by then, so a report follows.
		w.followup = true
	}
}

func (w *promptBackgroundWork) noteSubagent(id string) {
	w.mu.Lock()
	if w.subagents == nil {
		w.subagents = make(map[string]struct{})
	}
	w.subagents[id] = struct{}{}
	w.mu.Unlock()
}

// The PostToolUse update carries the launch result in claudeCode.toolResponse.
// AIR patches can omit the unchanged toolName.
func isBackgroundSubagentLaunch(update acp.SessionUpdate) bool {
	u := update.ToolCallUpdate
	if u == nil {
		return false
	}
	meta, _ := PatchMetaAny(u.Meta)["claudeCode"].(map[string]any)
	result, _ := meta["toolResponse"].(map[string]any)
	return result["isAsync"] == true
}

// noteSubagentLaunchLocked records a background subagent under the turn that
// started it, a user turn or an adopted one. Called with c.mu held.
func (c *ClawBenchACPClient) noteSubagentLaunchLocked(sid, toolCallID string) bool {
	if work := c.backgroundWork[sid]; work != nil {
		work.noteSubagent(toolCallID)
		return true
	}
	box := c.backgroundTurns[sid]
	if box == nil {
		return false
	}
	turn := box.Turn()
	if turn.subagents == nil {
		turn.subagents = make(map[string]struct{})
	}
	turn.subagents[toolCallID] = struct{}{}
	return true
}

// detachSubagentsLocked hands the subagents an ending turn leaves running to
// the connection, along with every child tool seen so far. The parent links
// are only needed while their turn runs, so they do not outlive it. Called
// with c.mu held.
func (c *ClawBenchACPClient) detachSubagentsLocked(subagents map[string]struct{}) {
	if c.detachedSubagents == nil {
		c.detachedSubagents = make(map[string]struct{})
	}
	for id := range subagents {
		c.detachedSubagents[id] = struct{}{}
	}
	for id := range c.subagentToolParents {
		if c.descendsFromLocked(id, c.detachedSubagents) {
			c.detachedSubagents[id] = struct{}{}
		}
	}
	clear(c.subagentToolParents)
}

// descendsFromLocked reports whether id or one of its known ancestors is in
// roots. Called with c.mu held.
func (c *ClawBenchACPClient) descendsFromLocked(id string, roots map[string]struct{}) bool {
	for hops := 0; id != "" && hops <= len(c.subagentToolParents); hops++ {
		if _, ok := roots[id]; ok {
			return true
		}
		id = c.subagentToolParents[id]
	}
	return false
}

// outlivesCurrentRun reports whether a permission request comes from work that
// the run holding the session does not own. That is a subagent left by an
// earlier turn or already sent to the background by the current one, or a turn
// the agent started: its consumer may still be waiting for the previous run, and
// a card opened then would be closed when that run ends. The agent withdraws the
// request itself when such a turn is stopped.
func (c *ClawBenchACPClient) outlivesCurrentRun(sid string, p acp.RequestPermissionRequest) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.detachBackground {
		return false
	}
	ids := []string{string(p.ToolCall.ToolCallId), parentLinkWithoutBackend(PatchMetaAny(p.ToolCall.Meta))}
	descends := func(roots map[string]struct{}) bool {
		return c.descendsFromLocked(ids[0], roots) || c.descendsFromLocked(ids[1], roots)
	}
	if c.backgroundTurns[sid] != nil || descends(c.detachedSubagents) {
		return true
	}
	work := c.backgroundWork[sid]
	if work == nil {
		return false
	}
	work.mu.Lock()
	defer work.mu.Unlock()
	return descends(work.subagents)
}

// resetToolInputsLocked drops the inputs cached for earlier turns. A detached
// subagent's tool can still be waiting to ask for permission, so its input
// stays. Called with c.mu held.
func (c *ClawBenchACPClient) resetToolInputsLocked(sid string) {
	prefix := sid + ":"
	for k := range c.toolInputs {
		id, ours := strings.CutPrefix(k, prefix)
		if _, detached := c.detachedSubagents[id]; ours && !detached {
			delete(c.toolInputs, k)
		}
	}
}

// Child output from a detached tool does not belong to a later reply, and
// its in-progress tools must not disarm that reply's watchdog. Remember links
// even before detachment: AIR patches can omit an unchanged parentToolUseId.
// Called with c.mu held.
func (c *ClawBenchACPClient) isDetachedSubagentUpdate(update acp.SessionUpdate) bool {
	parent := parentLinkWithoutBackend(acpUpdateMeta(update))
	id := parent
	switch {
	case update.ToolCall != nil:
		id = string(update.ToolCall.ToolCallId)
	case update.ToolCallUpdate != nil:
		id = string(update.ToolCallUpdate.ToolCallId)
	}
	if parent != "" && id != parent {
		if c.subagentToolParents == nil {
			c.subagentToolParents = make(map[string]string)
		}
		c.subagentToolParents[id] = parent
	}
	if !c.descendsFromLocked(id, c.detachedSubagents) {
		return false
	}
	c.detachedSubagents[id] = struct{}{}
	delete(c.subagentToolParents, id)
	return true
}

// Called with w.mu held.
func (w *promptBackgroundWork) hasDetachedTask() bool {
	for _, kind := range w.active {
		if kind != "turn" {
			return true
		}
	}
	return false
}

func backgroundTaskCard(id, state, description, summary string) StreamEvent {
	tool := &ToolCall{ID: "async-task:" + id, Name: "BackgroundTask"}
	typ := "tool_use"
	if state == "started" {
		input, _ := json.Marshal(map[string]string{"description": description})
		tool.Input = string(input)
	} else {
		typ = "tool_result"
		tool.Done = true
		tool.Status = "success"
		if state != "completed" {
			tool.Status = "error"
		}
		tool.Output = state
		if summary != "" {
			tool.Output += ": " + summary
		}
	}
	return StreamEvent{Type: typ, Tool: tool}
}

func (w *promptBackgroundWork) wait(ctx context.Context, disconnected <-chan struct{}) error {
	return w.waitFor(ctx, disconnected, false, false)
}

func (w *promptBackgroundWork) updateWatchdog() {
	w.suppressStall.Store(w.waiting && (w.hasDetachedTask() || (len(w.subagents) > 0 && !w.sawTurn)))
}

func (w *promptBackgroundWork) hasTurn() bool {
	for _, kind := range w.active {
		if kind == "turn" {
			return true
		}
	}
	return false
}

func (w *promptBackgroundWork) waitFor(ctx context.Context, disconnected <-chan struct{}, detach, cruise bool) error {
	defer func() {
		w.mu.Lock()
		w.waiting = false
		w.updateWatchdog()
		w.mu.Unlock()
	}()
	if w.commands != nil {
		if _, err := w.commands.wait(ctx, disconnected); err != nil {
			return err
		}
	}
	for {
		w.mu.Lock()
		w.waiting = true
		w.updateWatchdog()
		done := len(w.active) == 0 && !w.followup
		if detach {
			done = !w.hasTurn()
		} else if cruise && len(w.subagents) > 0 && !w.sawTurn {
			done = false
		}
		err := w.turnErr
		w.mu.Unlock()
		if done {
			return err
		}
		select {
		case <-w.changed:
		case <-ctx.Done():
			return ctx.Err()
		case <-disconnected:
			return errors.New("ACP connection closed during background work")
		}
	}
}

//nolint:gocyclo,gocognit // 事件帧逐个字段解析并分发，顺序分支多、线性，拆分只会多传中间值
func (c *ClawBenchACPClient) onBackgroundEvent(sid string, value any) {
	e, _ := value.(map[string]any)
	id, _ := e["id"].(string)
	state, _ := e["state"].(string)
	if c.connRef != nil {
		// The card this event becomes lands in the session's stream, so it is a
		// frame like any other. Count it, or a turn waiting on a background task
		// would look silent for as long as the task runs — see
		// backgroundTurnActivitySince.
		c.connRef.TouchBackgroundTurnActivity()
	}
	switch state {
	case "started", "completed", "failed", "stopped":
	default:
		return
	}
	kind, _ := e["kind"].(string)
	description, _ := e["description"].(string)
	summary, _ := e["summary"].(string)
	replies, _ := e["replies"].(float64)
	c.mu.Lock()
	if sid != c.activeSessionID || c.historySyncReserved || c.lifetime.Err() != nil {
		c.mu.Unlock()
		return
	}
	if state == "started" {
		if kind == "turn" {
			if _, over := c.finishedTasks[id]; over {
				c.mu.Unlock()
				return
			}
		} else {
			_, live := c.backgroundTasks[id]
			_, over := c.finishedTasks[id]
			if live || over {
				c.mu.Unlock()
				return
			}
			c.backgroundTasks[id] = struct{}{}
		}
	} else {
		// Remember every finished id, not only live tasks: an autonomous turn
		// (kind "turn") never enters backgroundTasks, and a repeated start
		// announcement for it must not open a second empty turn.
		//
		// The set only has to answer "was THIS id already over?" for the window
		// an agent could repeat a start announcement, so it is trimmed to the
		// newest finishedTaskCap ids: a long-lived connection sees hundreds of
		// tasks per session and nothing else ever cleared the map (the only
		// other clear point is connection teardown).
		if id != "" {
			if c.finishedTasks == nil {
				c.finishedTasks = make(map[string]struct{})
			}
			if _, seen := c.finishedTasks[id]; !seen {
				// A teardown clears finishedTasks without knowing about the order
				// slice (clearBackgroundStateLocked), so drop the stale order
				// alongside it instead of carrying ids the set no longer has.
				if len(c.finishedTasks) == 0 {
					c.finishedTaskOrder = c.finishedTaskOrder[:0]
				}
				c.finishedTasks[id] = struct{}{}
				c.finishedTaskOrder = append(c.finishedTaskOrder, id)
				if len(c.finishedTaskOrder) > finishedTaskCap {
					drop := c.finishedTaskOrder[0]
					c.finishedTaskOrder = c.finishedTaskOrder[1:]
					delete(c.finishedTasks, drop)
				}
			}
		}
		delete(c.backgroundTasks, id)
	}
	if c.connRef != nil {
		c.connRef.TouchSessionUpdate()
		c.connRef.backgroundTasksRunning.Store(len(c.backgroundTasks) > 0)
	}
	work := c.backgroundWork[sid]
	if work != nil {
		work.observeTo(id, kind, state, description, summary, int(replies), c.pumps[sid].pump.push, c.connRef)
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	if state == "started" {
		if kind == "turn" {
			c.adoptBackgroundTurn(sid, id)
		}
		return
	}
	// A scheduled wakeup can also start on a completely idle conversation.
	c.finishBackgroundTurn(sid, id, state, summary)
}

// tryDetachPrompt removes the old route under the same lock used to deliver
// task starts. A racing turn either already belongs to work or adopts an idle
// route. The pump stays alive until the old reply's tail has been drained.
func (c *ClawBenchACPClient) tryDetachPrompt(sid string, work *promptBackgroundWork, emitTail func(func(StreamEvent))) (func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	work.mu.Lock()
	defer work.mu.Unlock()
	if work.hasTurn() {
		return nil, false
	}
	pump := c.pumps[sid].pump
	var tasks []string
	for id := range work.active {
		ev := backgroundTaskCard(id, "completed", "", "")
		ev.Tool.Output = "still running in background"
		pump.push(ev)
		tasks = append(tasks, id)
	}
	for id := range work.subagents {
		tasks = append(tasks, id)
	}
	c.detachSubagentsLocked(work.subagents)
	if len(tasks) > 0 {
		slog.Info("acp conn: turn ended with background tasks still running",
			"clawbench_sid", c.connRef.clawbenchSID, "acp_sid", sid, "tasks", tasks)
	}
	cleanup := c.removePromptRouteLocked(sid)
	emitTail(pump.push)
	return cleanup, true
}

// hasEarlierBackgroundWork reports whether the connection still runs work that
// an earlier turn left behind. Killing the process would take that down too.
func (c *ClawBenchACPClient) hasEarlierBackgroundWork(work *promptBackgroundWork) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.detachedSubagents) > 0 {
		return true
	}
	work.mu.Lock()
	defer work.mu.Unlock()
	for id := range c.backgroundTasks {
		if _, own := work.active[id]; !own {
			return true
		}
	}
	return false
}
