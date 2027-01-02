//nolint:noctx,govet,rowserrcheck // db global, context not applicable; shadowed err is acceptable; legacy store.ReadDB().Query pattern
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/cardkit"
	"clawbench/internal/cardreq"
	"clawbench/internal/model"
)

// taskExecutionRunning is the task_executions.status value of an in-flight run.
const taskExecutionRunning = "running"

// restoreArchivedSession restores an archived session by setting archived=0.
// Messages in chat_history are not affected — only the session record needs restoring
// since session-level archival controls visibility.
//
// A deleted session (deleted_at set) is NOT restorable: delete is a soft delete
// that must stay invisible until the cleanup worker purges it. The
// deleted_at guard makes that refusal atomic — a concurrent delete cannot slip
// between a read and this UPDATE.
func restoreArchivedSession(sessionID string) error {
	res, err := store.WriteExec(
		"UPDATE chat_sessions SET archived = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND deleted_at IS NULL",
		sessionID,
	)
	if err != nil {
		return fmt.Errorf("failed to restore archived session %s: %w", sessionID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to restore archived session %s: %w", sessionID, err)
	}
	if n == 0 {
		return fmt.Errorf("session %s is deleted or does not exist", sessionID)
	}
	return nil
}

// CheckContinueSession checks whether a continued chat session already exists
// for the given task execution (including archived ones that can be restored).
// If an archived continued session is found, it is automatically restored
// (both the session record and its messages).
// Returns (exists, sessionID, error).
func CheckContinueSession(execID int64) (bool, string, error) {
	var sourceSessionID string
	err := store.ReadDB().QueryRow("SELECT session_id FROM task_executions WHERE id = ?", execID).Scan(&sourceSessionID)
	if err == sql.ErrNoRows {
		return false, "", fmt.Errorf("execution %d not found", execID)
	}
	if err != nil {
		return false, "", err
	}

	var existingID string
	var existingArchived int
	err = store.ReadDB().QueryRow(
		"SELECT id, archived FROM chat_sessions WHERE source_session_id = ? AND session_type = 'chat' AND deleted_at IS NULL ORDER BY archived ASC, updated_at DESC LIMIT 1",
		sourceSessionID,
	).Scan(&existingID, &existingArchived)
	if err == sql.ErrNoRows {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}

	// Auto-restore archived session so subsequent GET requests can find it
	if existingArchived == 1 {
		if err := restoreArchivedSession(existingID); err != nil {
			return false, "", err
		}
	}

	return true, existingID, nil
}

// ContinueFromExecution creates a new chat session from a task execution,
// copying the original session's chat_history. If a continued session
// already exists (and is not archived), it returns the existing session ID with
// alreadyExists=true.
//
// In production, DB has MaxOpenConns=1 so all writes are serialized through a single
// connection — this provides the same atomicity guarantee as BEGIN IMMEDIATE without
// the risk of connection-pool deadlocks in test environments.
func ContinueFromExecution(execID int64, projectPath string) (sessionID string, alreadyExists bool, err error) { //nolint:gocognit,gocyclo // multi-step session continuation with dedup
	// 1. Get execution info
	var sourceSessionID string
	var taskID int64
	var execStatus string
	var execCreatedAt time.Time
	err = store.ReadDB().QueryRow(
		"SELECT session_id, task_id, status, created_at FROM task_executions WHERE id = ?",
		execID,
	).Scan(&sourceSessionID, &taskID, &execStatus, &execCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, fmt.Errorf("execution %d not found", execID)
	}
	if err != nil {
		return "", false, err
	}

	// 2. Check execution status
	if execStatus == taskExecutionRunning {
		return "", false, fmt.Errorf("execution %d is still running", execID)
	}

	// 3. Get task name and validate project ownership
	var taskName string
	var taskProjectID int64
	err = store.ReadDB().QueryRow(
		"SELECT name, project_id FROM scheduled_tasks WHERE id = ?",
		taskID,
	).Scan(&taskName, &taskProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, fmt.Errorf("task %d not found", taskID)
	}
	if err != nil {
		return "", false, err
	}

	// 4. Validate project ownership (compare ids, not paths, so a renamed
	//    project directory cannot break the check).
	callerProjectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return "", false, idErr
	}
	if taskProjectID != callerProjectID {
		return "", false, fmt.Errorf("execution %d does not belong to project %q", execID, projectPath)
	}

	// 5. Get source session metadata (without archived=0 — archived sessions still have valid metadata)
	var backend, agentID, agentSource, modelName, externalSessionID string
	var sessProjectID int64
	err = store.ReadDB().QueryRow(
		`SELECT s.backend, s.agent_id, s.agent_source, s.model, s.project_id, s.external_session_id
		   FROM chat_sessions s WHERE s.id = ?`,
		sourceSessionID,
	).Scan(&backend, &agentID, &agentSource, &modelName, &sessProjectID, &externalSessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, fmt.Errorf("source session %s not found", sourceSessionID)
	}
	if err != nil {
		return "", false, err
	}

	// 工作流执行：源会话是运行会话（调度记录，没有正文），正文在各节点会话里。
	// 续接要把「运行会话 + 它用过的所有节点会话」整套复制成一条普通单聊，身份
	// 取最后一步的节点会话（agent / model / backend），否则新会话会继承
	// backend='workflow'、agent_id='' 这种跑不了回合的假配置。
	//
	// external_session_id 刻意不继承（与 ForkSession 同一口径）：合并后的时间线
	// 在 DB 里，外部后端靠 fork 背景注入拿到完整上下文；继承最后一步的 ext id
	// 只会让 CLI/ACP 看到最后一步，还会和新会话共用那个 ACP 会话（之后「从节点
	// 重跑」两个 ClawBench 会话会互相写）。
	isWorkflowRun := IsWorkflowRunSession(sourceSessionID)
	var workflowSourceIDs []string
	var lastNodeSessionID string
	if isWorkflowRun {
		workflowSourceIDs = WorkflowRunAggregateSessionIDs(sourceSessionID)
		lastNodeSessionID = LastWorkflowNodeSession(sourceSessionID)
		if lastNodeSessionID != "" {
			var lb, la, las, lm string
			if lerr := store.ReadDB().QueryRow(
				`SELECT backend, agent_id, agent_source, model FROM chat_sessions WHERE id = ?`,
				lastNodeSessionID,
			).Scan(&lb, &la, &las, &lm); lerr == nil {
				backend, agentID, agentSource, modelName = lb, la, las, lm
			}
		}
		externalSessionID = ""
		// agent_source 的合法取值只有 default / user；工作流节点会话写的是
		// "workflow"（惰性脏值），普通单聊不能继承它。
		if agentSource != AgentSourceDefault && agentSource != AgentSourceUser {
			agentSource = AgentSourceDefault
		}
		// 没有节点会话（运行在第一个节点之前就失败/取消了），或最后一步的
		// 专家已经不在：退回项目里可见的默认专家。不能留下 backend='workflow'
		// 这个假后端名（也没有专家可用时就留空，让发送时如实报错）。
		if agentID == "" || model.GetAgent(agentID) == nil {
			if def := resolveContinueDefaultAgent(projectPath); def != "" {
				agentID = def
				if a := model.GetAgent(def); a != nil {
					backend = a.Backend
				}
				modelName = ""
			} else {
				agentID = ""
				backend = ""
			}
		}
	}

	// 6. Dedup check — if a continued session already exists (even archived), restore it
	var existingID string
	var existingArchived int
	err = store.ReadDB().QueryRow(
		"SELECT id, archived FROM chat_sessions WHERE source_session_id = ? AND session_type = 'chat' AND deleted_at IS NULL ORDER BY archived ASC, updated_at DESC LIMIT 1",
		sourceSessionID,
	).Scan(&existingID, &existingArchived)
	if err == nil {
		if existingArchived == 1 {
			// Restore archived session and its messages
			if err := restoreArchivedSession(existingID); err != nil {
				return "", false, err
			}
		}
		return existingID, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}

	// 7. Max session count check
	if err := checkSessionLimitByProjectID(sessProjectID); err != nil {
		return "", false, err
	}

	// 8. Create new chat session
	newSessionID := generateSessionID()
	// Prefix title with execution date+time (no year) to identify which run this came from
	execTime := execCreatedAt.Format("01-02 15:04")
	displayTitle := "⏰ [" + execTime + "] " + taskName
	// Copy external_session_id from the source session so that --resume works correctly.
	// The continued session inherits the CLI backend's session context, allowing the
	// same resume flow as a normal session (no special-casing needed).
	// sort_order stays at its default 0 so the new session lands at the top of the
	// manual order (#492) via the updated_at DESC tiebreak.
	_, err = store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, source_session_id, external_session_id, last_read_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'chat', ?, ?, CURRENT_TIMESTAMP)",
		newSessionID, sessProjectID, backend, displayTitle, agentID, agentSource, modelName, sourceSessionID, externalSessionID,
	)
	if err != nil {
		return "", false, fmt.Errorf("failed to create continued session: %w", err)
	}
	// The "⏰ [time] task" title is a PLACEHOLDER, not a deliberate choice: it
	// identifies which run this session came from, but says nothing about what
	// the user wants to do with it. Like a fork, this session copies the source
	// history (so its own first message is never message #1), and it should be
	// named by the first message after that point — see maybeAutoTitleSessionTx.
	// A manual rename still locks it by writing 'custom'.
	markSessionTitlePlaceholder(newSessionID)
	// Apply the agent's auto-approve default like CreateSession does, so the
	// continued interactive session matches a freshly created one.
	applyAgentAutoApproveDefault(newSessionID, agentID)
	slog.Info("continued session created",
		slog.String("session", newSessionID),
		slog.String("source_session", sourceSessionID),
		slog.String("external_session_id", externalSessionID),
		slog.String("backend", backend),
		slog.String("agent", agentID),
		slog.Int64("execution", execID))

	// 9. Copy chat_history (only streaming=0) and its detail tables.
	// created_at is deliberately not copied — see copySessionMessages.
	//
	// 工作流执行：正文全在节点会话里（运行会话是壳，自己一条消息都不写），
	// 按原消息 id（全局递增 = 写入先后）合并成一条时间线复制过来，顺序与运行
	// 时间轴一致。用户填的初始输入存在 workflow_runs.input 里，也补成一条
	// 用户消息（它就是这次运行「用户说的第一句话」）。
	if isWorkflowRun {
		if err := copyWorkflowRunInput(sessProjectID, sourceSessionID, newSessionID); err != nil {
			discardContinuedSession(newSessionID)
			return "", false, err
		}
		idMap, err := copyMessagesFromSessions(workflowSourceIDs, newSessionID)
		if err != nil {
			discardContinuedSession(newSessionID)
			return "", false, err
		}
		for _, sid := range workflowSourceIDs {
			if err := copySessionDetailTables(idMap, sid, newSessionID); err != nil {
				discardContinuedSession(newSessionID)
				return "", false, err
			}
		}
		// 最后一步的思考深度 / 模式（存在节点会话的 context_state 里）与流程级
		// 「自动同意审批」跟着走：续接出来的会话要跟最后一步跑的时候同一套配置。
		if lastNodeSessionID != "" {
			inheritLastNodeTurnConfig(lastNodeSessionID, newSessionID)
		}
		// 复制过来的历史里有每一步的交接卡（普通单聊没有引擎接收），提醒模型
		// 别再写交接卡——与节点分叉同款提示。
		SetForkNote(newSessionID, WorkflowRunContinueNote)
		return newSessionID, false, nil
	}

	idMap, err := copySessionMessages(sourceSessionID, newSessionID, 0)
	if err != nil {
		discardContinuedSession(newSessionID)
		return "", false, err
	}

	if err := copySessionDetailTables(idMap, sourceSessionID, newSessionID); err != nil {
		discardContinuedSession(newSessionID)
		return "", false, err
	}

	return newSessionID, false, nil
}

// WorkflowRunContinueNote is the first-turn note for a session continued from
// a workflow execution: the copied timeline contains every step's handoff card,
// and a plain conversation has no engine to consume one.
const WorkflowRunContinueNote = "[注意：本会话是从一次工作流运行（定时任务的一次执行）续接出来的普通会话，不再属于任何工作流运行。历史里的交接卡都已失效，请不要再输出 handoff 交接卡片（cb-card handoff）或其他工作流调度信号，像普通对话一样回复即可。]"

// resolveContinueDefaultAgent picks the agent a continued session falls back to
// when the source has none (a workflow run whose node sessions are gone): the
// configured default if it is usable in this project, else the first enabled
// agent visible in the project. Mirrors the handler's resolveDefaultAgentForProject
// (handler cannot be imported from service); disabled agents are skipped because
// a brand-new conversation on one would refuse the first message.
func resolveContinueDefaultAgent(projectPath string) string {
	visible := func(a *model.Agent) bool {
		if a == nil || a.Disabled {
			return false
		}
		if a.ProjectID == nil {
			return true
		}
		pid, ok, err := store.ProjectIDByPath(projectPath)
		return err == nil && ok && *a.ProjectID == pid
	}
	if def := model.GetDefaultAgentID(); visible(model.GetAgent(def)) {
		return def
	}
	for _, a := range model.GetAgentList() {
		if visible(a) {
			return a.ID
		}
	}
	return ""
}

// inheritLastNodeTurnConfig copies the last node execution's thinking effort /
// mode pick (and its process-level auto-approve switch) onto the continued
// session. Usage / tokenRate / fork_context are deliberately NOT copied: they
// describe the node session's own context window, not the new conversation's.
func inheritLastNodeTurnConfig(nodeSessionID, newSessionID string) { //nolint:gocyclo // three optional context-state fields, each with its own nil/empty guard
	var raw string
	if err := store.ReadDB().QueryRow(
		`SELECT COALESCE(context_state, '') FROM chat_sessions WHERE id = ?`, nodeSessionID,
	).Scan(&raw); err != nil || raw == "" {
		return
	}
	var state ContextState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return
	}
	patches := map[string]string{}
	if state.Mode != nil && state.Mode.CurrentModeID != "" {
		if b, merr := json.Marshal(state.Mode); merr == nil {
			patches["mode"] = string(b)
		}
	}
	if state.ThinkingEffort != nil && state.ThinkingEffort.CurrentID != "" {
		if b, merr := json.Marshal(state.ThinkingEffort); merr == nil {
			patches["thinkingEffort"] = string(b)
		}
	}
	if state.ConfigOptions != nil && len(state.ConfigOptions.Values) > 0 {
		if b, merr := json.Marshal(state.ConfigOptions); merr == nil {
			patches["configOptions"] = string(b)
		}
	}
	if len(patches) > 0 {
		PatchContextStateMerge(newSessionID, patches)
	}
	var autoApprove int
	if err := store.ReadDB().QueryRow(
		`SELECT auto_approve FROM chat_sessions WHERE id = ?`, nodeSessionID,
	).Scan(&autoApprove); err == nil && autoApprove == 1 {
		_ = UpdateSessionAutoApprove(newSessionID, true)
	}
}

// discardContinuedSession removes a half-built continued session (its row and
// every copied child row) after a copy failure. Without it the new row keeps
// its source_session_id, so the dedup check would forever return the broken
// session and "continue" could never be retried.
func discardContinuedSession(sessionID string) {
	if sessionID == "" {
		return
	}
	for _, q := range []string{
		"DELETE FROM chat_tool_calls WHERE session_id = ?",
		"DELETE FROM chat_thinking WHERE session_id = ?",
		"DELETE FROM card_settlements WHERE session_id = ?",
		"DELETE FROM btw_questions WHERE session_id = ?",
		"DELETE FROM chat_history WHERE session_id = ?",
		"DELETE FROM chat_sessions WHERE id = ?",
	} {
		if _, err := store.WriteExec(q, sessionID); err != nil {
			slog.Warn("discard half-built continued session failed",
				slog.String("session", sessionID), slog.String("query", q), slog.String("err", err.Error()))
		}
	}
}

// copyMessagesFromSessions copies non-streaming messages from SEVERAL sessions
// (the node sessions of one workflow run) into one target session,
// keeping the original global message-id order. Returns old id → new id.
//
// Every source row's agent_id is cleared: node-session messages carry the hidden
// node session id as their speaker attribution, which resolves to nothing (and
// is not a group member) inside a plain conversation.
func copyMessagesFromSessions(sourceSessionIDs []string, newSessionID string) (map[int64]int64, error) {
	if len(sourceSessionIDs) == 0 {
		return map[int64]int64{}, nil
	}
	type sourceMsg struct {
		id        int64
		projectID int64
		role      string
		content   string
		preview   string
		files     sql.NullString
		backend   string
		source    string
	}
	var messages []sourceMsg
	// 按会话 id 分块查询，避免超 SQLite 的绑定变量上限（见 shareIDChunk）。
	for start := 0; start < len(sourceSessionIDs); start += shareIDChunk {
		chunk := sourceSessionIDs[start:min(start+shareIDChunk, len(sourceSessionIDs))]
		args := make([]any, 0, len(chunk))
		for _, sid := range chunk {
			args = append(args, sid)
		}
		query := "SELECT id, project_id, role, content, preview, files, backend, source FROM chat_history WHERE streaming = 0 AND session_id IN (" + sqlPlaceholders(len(chunk)) + ") ORDER BY id"
		// 分块读放进闭包，好让 rows 的关闭走 defer（sqlclosecheck）。
		readErr := func() error {
			rows, err := store.ReadDB().Query(query, args...)
			if err != nil {
				return fmt.Errorf("failed to query source messages: %w", err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var m sourceMsg
				if err := rows.Scan(&m.id, &m.projectID, &m.role, &m.content, &m.preview, &m.files, &m.backend, &m.source); err != nil {
					return fmt.Errorf("failed to scan source message: %w", err)
				}
				messages = append(messages, m)
			}
			return rows.Err()
		}()
		if readErr != nil {
			return nil, readErr
		}
	}
	// 各块分别按 id 升序，合并后统一排序还原全局写入顺序。
	sort.Slice(messages, func(i, j int) bool { return messages[i].id < messages[j].id })

	idMap := make(map[int64]int64, len(messages))
	for _, m := range messages {
		result, err := store.WriteExec(
			"INSERT INTO chat_history (project_id, role, content, preview, files, session_id, backend, streaming, agent_id, source) VALUES (?, ?, ?, ?, ?, ?, ?, 0, '', ?)",
			m.projectID, m.role, m.content, m.preview, m.files, newSessionID, m.backend, m.source,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to copy message %d: %w", m.id, err)
		}
		newID, _ := result.LastInsertId()
		idMap[m.id] = newID
	}
	return idMap, nil
}

// WorkflowRunInput returns the initial input a workflow run was started with
// (workflow_runs.input), or "" when the run has none.
//
// The run session is a shell with no chat rows, so this is the only place the
// user's first words live — callers that rebuild the run's timeline (continue,
// export) prepend it as a user message.
func WorkflowRunInput(runSessionID string) string {
	var input string
	if err := store.ReadDB().QueryRow(
		`SELECT COALESCE(input, '') FROM workflow_runs WHERE session_id = ? ORDER BY started_at DESC LIMIT 1`,
		runSessionID,
	).Scan(&input); err != nil {
		return ""
	}
	return input
}

// copyWorkflowRunInput copies the run's initial input (workflow_runs.input) into
// the continued session as a user message: the run session is a shell and has
// no chat rows, so the input is the only place that text lives.
func copyWorkflowRunInput(projectID int64, runSessionID, newSessionID string) error {
	input := WorkflowRunInput(runSessionID)
	if input == "" {
		return nil
	}
	if _, err := store.WriteExec(
		"INSERT INTO chat_history (project_id, role, content, preview, files, session_id, backend, streaming, agent_id, source) VALUES (?, 'user', ?, '', '', ?, 'workflow', 0, '', '')",
		projectID, input, newSessionID,
	); err != nil {
		return fmt.Errorf("copy workflow run input: %w", err)
	}
	return nil
}

// Fork target kinds. A fork may land on a single chat or on a new group; the
// distinction decides whether the source history is COPIED into the target
// (chat→chat, the original behavior) or rendered as BACKGROUND text
// (everything else).
const (
	// ForkTargetChat is a single-agent session.
	ForkTargetChat = "chat"
	// ForkTargetGroup is a group chat (members supplied by the caller).
	ForkTargetGroup = "group"
)

// ForkRequest describes one fork operation.
//
// The combination of the SOURCE kind (read from the DB) and Target decides the
// history handling:
//
//	source      target   history
//	chat        chat     copied message rows (unchanged legacy path)
//	chat        group    background text on the new group row
//	group       chat     background text on the new chat row
//	group       group    background text on the new group row
//	node        chat     copied message rows, plus a "no handoff cards" fork note
//	node        group    background text on the new group row
//
// "Background text" rather than copied rows is not an optimization: a group
// timeline stores MEMBER ROW ids in chat_history.agent_id, and those ids do not
// exist in a freshly created session, so copied rows would render as
// unattributed AI speech. It is also the only option in the other direction —
// member rows carry no chat_history at all.
//
// A workflow NODE session forks like an ordinary chat (rows copied, so the user
// sees the node's conversation), with the hidden node-session speaker id cleared
// and a note prepended to the first turn's background telling the model not to
// write handoff cards again.
type ForkRequest struct {
	SourceSessionID string
	ProjectPath     string
	Title           string
	// BeforeMessageID (>0) forks at that message; 0 forks at the end.
	BeforeMessageID int64

	// Target is ForkTargetChat (default when empty) or ForkTargetGroup.
	Target string

	// OverrideAgentID replaces the source's agent for a chat target.
	OverrideAgentID string

	// Group target only: the host (empty ⇒ free mode) and the members.
	HostAgentID string
	MemberSpecs []GroupMemberSpec
}

// ForkSession creates a new single-chat session by copying non-streaming
// messages from the source session. Unlike ContinueFromExecution,
// this does NOT copy external_session_id — the forked session starts fresh.
// If beforeMessageID > 0, only messages up to and including the assistant reply
// following the specified user message are copied. The title is provided by the caller.
//
// Kept as a thin wrapper over ForkSessionTo for the many existing callers/tests
// that only ever fork into a single chat.
func ForkSession(sourceSessionID, projectPath, title string, beforeMessageID int64, overrideAgentID string) (string, error) {
	return ForkSessionTo(ForkRequest{
		SourceSessionID: sourceSessionID,
		ProjectPath:     projectPath,
		Title:           title,
		BeforeMessageID: beforeMessageID,
		Target:          ForkTargetChat,
		OverrideAgentID: overrideAgentID,
	})
}

// ForkSessionTo forks a session into either a single chat or a new group.
func ForkSessionTo(req ForkRequest) (string, error) { //nolint:gocyclo // multi-step fork with two target kinds
	target := req.Target
	if target == "" {
		target = ForkTargetChat
	}
	if target != ForkTargetChat && target != ForkTargetGroup {
		return "", fmt.Errorf("fork: unknown target %q", target)
	}

	sourceKind := GetSessionType(req.SourceSessionID)
	if sourceKind == groupMemberSessionType {
		// A member row is a hidden connection carrier with no timeline of its
		// own; forking it would copy nothing.
		return "", fmt.Errorf("cannot fork session %s: it is a group member", req.SourceSessionID)
	}
	sourceIsGroup := sourceKind == groupSessionType
	// 工作流节点会话（隐藏行）分叉出来是一条普通单聊：像单聊→单聊那样复制
	// 消息行（用户看得到节点那段聊天记录），后台照旧把这段历史当背景注入；
	// 只是多带一条「别再写交接卡」的提示（见 forkChatWithCopiedMessages）。
	sourceIsNode := sourceKind == store.SessionTypeWorkflowNode

	// 1. Get source session metadata. A group row's agent_id/backend describe the
	//    host (or the first member in free mode), which is a sensible fallback
	//    for a chat target when the caller did not pick an agent.
	var backend, agentID, agentSource, modelName, sessProjectPath string
	var sessProjectID int64
	err := store.ReadDB().QueryRow(
		`SELECT s.backend, s.agent_id, s.agent_source, s.model, s.project_id, COALESCE(p.path, '')
		   FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ? AND s.archived = 0`,
		req.SourceSessionID,
	).Scan(&backend, &agentID, &agentSource, &modelName, &sessProjectID, &sessProjectPath)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("source session %s not found", req.SourceSessionID)
	}
	if err != nil {
		return "", err
	}

	// 1b. Override agent if specified (user chose a different agent in the fork dialog).
	// Remember the SOURCE agent first: a backend-native fork is only possible
	// when the target is the same agent that owns the agent-side session.
	sourceAgentID := agentID
	if req.OverrideAgentID != "" {
		if agent := model.GetAgent(req.OverrideAgentID); agent != nil {
			agentID = req.OverrideAgentID
			agentSource = cancelReasonUser
			if agent.Backend != "" {
				backend = agent.Backend
			}
			// Clear model — let the frontend fall back to the global localStorage preference,
			// same as the create-session flow. The source session's model may not be
			// compatible with the new agent.
			modelName = ""
		}
	}

	// 2. Validate project ownership by id: a renamed project directory must not
	//    make a session look like it belongs elsewhere.
	callerProjectID, idErr := store.ProjectIDForPath(req.ProjectPath)
	if idErr != nil {
		return "", idErr
	}
	if sessProjectID != callerProjectID {
		return "", fmt.Errorf("session %s does not belong to project %q", req.SourceSessionID, req.ProjectPath)
	}

	// 2b. Validate beforeMessageID if provided, and resolve the cut point.
	//
	// The cut semantics differ by SOURCE kind. A single chat extends a user-message
	// fork point to the assistant reply that answered it (that reply is the
	// decision the user is branching from). A group has no single answering
	// reply — one user message is answered by a multi-member discussion — so
	// extending would arbitrarily keep only the first speaker and drop the rest.
	cutBeforeID, err := resolveForkCutPoint(req.SourceSessionID, req.BeforeMessageID, sourceIsGroup)
	if err != nil {
		return "", err
	}

	// 3. Max session count check
	if err := checkSessionLimit(sessProjectPath); err != nil {
		return "", err
	}

	// 4. Title is provided by handler (localized prefix + source title)

	// 5. Backend-native fork: let the agent fork its own session so the new
	//    ClawBench session resumes it, keeping the parent's prompt prefix (and
	//    its provider cache) intact. Only chat→chat at the end of an idle
	//    session with the same agent can use it; every other shape needs the
	//    history replayed as text.
	if canForkOnBackend(req, target, sourceIsGroup || sourceIsNode, cutBeforeID, sourceAgentID, agentID) {
		id, ferr := forkChatOnBackend(req, sessProjectID, backend, agentID, agentSource, modelName, sessProjectPath)
		if ferr == nil {
			return id, nil
		}
		if !errors.Is(ferr, errBackendForkUnavailable) {
			return "", ferr
		}
	}

	// 6. Copy-based path: chat source → chat target. Every other combination
	//    materializes the source as background text instead (see ForkRequest).
	if !sourceIsGroup && target == ForkTargetChat {
		return forkChatWithCopiedMessages(req, sessProjectID, backend, agentID, agentSource, modelName, cutBeforeID, sourceIsNode)
	}

	// 节点会话分叉成新群聊：群里没有可复制的行，只能背景注入；「别再写交接
	// 卡」的提示放进信封头部，由 BoundForkContext 一并计入字符预算。
	background := renderForkBackground(req.SourceSessionID, sourceIsGroup, cutBeforeID, sourceIsNode)

	if target == ForkTargetGroup {
		groupID, _, gerr := CreateGroupWithMembersFrom(req.ProjectPath, req.Title, req.HostAgentID, req.SourceSessionID, req.MemberSpecs)
		if gerr != nil {
			return "", gerr
		}
		SetForkContext(groupID, background)
		slog.Info("session forked into group",
			slog.String("session", groupID),
			slog.String("source_session", req.SourceSessionID),
			slog.Bool("source_is_group", sourceIsGroup),
			slog.String("host", req.HostAgentID),
			slog.Int("members", len(req.MemberSpecs)),
			slog.Int("background_chars", len([]rune(background))))
		return groupID, nil
	}

	// Chat target with a group source: a fresh single-agent session that carries
	// no copied rows (their agent_id values are member row ids that cannot
	// resolve here) and receives the rendered timeline as background instead.
	return forkChatWithBackground(req, sessProjectID, backend, agentID, agentSource, modelName, background)
}

// resolveForkCutPoint validates the fork point and returns the highest message
// id to keep.
//
// The rule differs by SOURCE kind. A single chat extends a user-message fork
// point to the assistant reply that answered it — that reply is the decision the
// user is branching from. A group has no single answering reply (one user
// message is answered by a multi-member discussion), so the clicked row is the
// cut point verbatim; extending would arbitrarily keep only the first speaker.
func resolveForkCutPoint(sourceSessionID string, beforeMessageID int64, sourceIsGroup bool) (int64, error) {
	if beforeMessageID <= 0 {
		return beforeMessageID, nil
	}
	var role string
	var streaming int
	err := store.ReadDB().QueryRow(
		"SELECT role, streaming FROM chat_history WHERE id = ? AND session_id = ?",
		beforeMessageID, sourceSessionID,
	).Scan(&role, &streaming)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("message %d not found in session %s", beforeMessageID, sourceSessionID)
	}
	if err != nil {
		return 0, err
	}
	if streaming == 1 {
		return 0, fmt.Errorf("cannot fork from a streaming message (message %d)", beforeMessageID)
	}
	if sourceIsGroup {
		return beforeMessageID, nil
	}
	switch role {
	case roleUser:
		// User message: include the next non-streaming assistant reply. When the
		// user message is the last row there is none, so the cut stays on it.
		var asstID int64
		if err := store.ReadDB().QueryRow(
			"SELECT id FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 0 AND id > ? ORDER BY id LIMIT 1",
			sourceSessionID, beforeMessageID,
		).Scan(&asstID); err == nil {
			return asstID, nil
		}
		return beforeMessageID, nil
	case roleAssistant:
		return beforeMessageID, nil
	default:
		return 0, fmt.Errorf("fork point must be a user or assistant message, message %d is role %q", beforeMessageID, role)
	}
}

// renderForkBackground renders the source history as injectable background text.
// A group source uses the group renderer (speech only, speaker names, system
// rows skipped); a single-chat source reuses the existing renderer with the
// fork-point cutoff applied.
//
// fromWorkflowNode puts WorkflowNodeForkNote at the head of the envelope (right
// after the "this is earlier conversation" line): it is guidance on how to read
// the history, not history itself, and being part of Header means
// BoundForkContext counts it against the character budget. A source with nothing
// renderable yields "" — the caller then writes no injection notice either.
func renderForkBackground(sourceSessionID string, sourceIsGroup bool, cutoff int64, fromWorkflowNode bool) string {
	opts := forkInjectionOptions(cutoff)
	if fromWorkflowNode {
		opts.Header = forkBackgroundHeader + WorkflowNodeForkNote + "\n\n"
	}
	if sourceIsGroup {
		return RenderGroupForkContext(sourceSessionID, cutoff, opts)
	}
	return BuildForkContextWithOptions(sourceSessionID, opts)
}

// WorkflowNodeForkNote is prepended to the first turn's background when a
// workflow NODE session is forked into an ordinary session. The new session is
// not part of any workflow run: a handoff card the model writes has no engine to
// consume it, and the node session's own history shows the model writing one on
// every step — so the note has to say so explicitly. It is stored separately
// (SetForkNote) so the copied rows stay visible as a normal conversation.
const WorkflowNodeForkNote = "[注意：本会话是从工作流某一步的节点会话分叉出来的普通会话，不再属于任何工作流运行。请不要再输出 handoff 交接卡片（cb-card handoff）或其他工作流调度信号，像普通对话一样回复即可。]"

// insertForkedSessionRow creates the chat_sessions row shared by both fork
// paths. sort_order stays at its default 0 so the fork lands at the top of the
// manual order (#492) via the updated_at DESC tiebreak.
func insertForkedSessionRow(req ForkRequest, projectID int64, backend, agentID, agentSource, modelName string) (string, error) {
	// agent_source 的合法取值只有 default / user；工作流节点会话写的是
	// "workflow"，分叉出来的普通单聊不该继承这个惰性脏值。
	if agentSource != AgentSourceDefault && agentSource != AgentSourceUser {
		agentSource = AgentSourceDefault
	}
	newSessionID := generateSessionID()
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, source_session_id) VALUES (?, ?, ?, ?, ?, ?, ?, 'chat', ?)",
		newSessionID, projectID, backend, req.Title, agentID, agentSource, modelName, req.SourceSessionID,
	)
	if err != nil {
		return "", fmt.Errorf("failed to create forked session: %w", err)
	}
	// The fork title ("🔀 <source title>") is a PLACEHOLDER, not a deliberate
	// choice: the source's title says nothing about what this branch is for, and
	// a fork copies the source history so its own first message is never message
	// #1. Leaving the source as placeholder lets the first message after the fork
	// point name the branch (see maybeAutoTitleSessionTx); a manual rename still
	// locks it by writing 'custom'.
	markSessionTitlePlaceholder(newSessionID)
	// Inherit the agent's auto-approve default like CreateSession does, so a
	// forked session matches a freshly created one for the same agent.
	applyAgentAutoApproveDefault(newSessionID, agentID)
	return newSessionID, nil
}

// forkChatWithCopiedMessages is the original fork path: copy the source's
// messages and detail rows into a new single-chat session.
func forkChatWithCopiedMessages(req ForkRequest, projectID int64, backend, agentID, agentSource, modelName string, cutBeforeID int64, fromWorkflowNode bool) (string, error) {
	newSessionID, err := insertForkedSessionRow(req, projectID, backend, agentID, agentSource, modelName)
	if err != nil {
		return "", err
	}
	slog.Info("session forked",
		slog.String("session", newSessionID),
		slog.String("source_session", req.SourceSessionID),
		slog.String("backend", backend),
		slog.String("agent", agentID))

	idMap, err := copySessionMessages(req.SourceSessionID, newSessionID, cutBeforeID)
	if err != nil {
		return "", err
	}
	if err := copySessionDetailTables(idMap, req.SourceSessionID, newSessionID); err != nil {
		return "", err
	}
	if fromWorkflowNode {
		// 复制过来的消息照常显示；后台照旧把这段历史当背景注入。额外带一条
		// 提示：新会话不属于任何运行，别再写交接卡。
		SetForkNote(newSessionID, WorkflowNodeForkNote)
		// 懒渲染（resolveForkInjection）要求「有真实 assistant 内容」：节点那一轮
		// 只留下 warning 行（失败/取消）时它不会触发，外部后端就只会拿到 note、
		// 看不到那段历史。这种边界下把背景直接存下来兜底（正常情况不存，避免
		// 与懒渲染双份注入）。
		if !SessionHasRealAssistantContent(newSessionID) {
			if bg := renderForkBackground(req.SourceSessionID, false, cutBeforeID, false); bg != "" {
				SetForkContext(newSessionID, bg)
			}
		}
	}
	return newSessionID, nil
}

// forkChatWithBackground creates a single-chat fork that copies NO messages and
// carries the source timeline as background instead (used when the source is a
// group).
func forkChatWithBackground(req ForkRequest, projectID int64, backend, agentID, agentSource, modelName, background string) (string, error) {
	newSessionID, err := insertForkedSessionRow(req, projectID, backend, agentID, agentSource, modelName)
	if err != nil {
		return "", err
	}
	SetForkContext(newSessionID, background)
	slog.Info("session forked with background history",
		slog.String("session", newSessionID),
		slog.String("source_session", req.SourceSessionID),
		slog.String("backend", backend),
		slog.String("agent", agentID),
		slog.Int("background_chars", len([]rune(background))))
	return newSessionID, nil
}

// backendForkTimeout bounds the backend-native fork. The source connection may
// need to be spawned and resumed first, so this is larger than a plain RPC.
const backendForkTimeout = 20 * time.Second

// errBackendForkUnavailable means "the agent could not fork right now"; the
// caller must fall back to replaying the history as text. Any other error from
// forkChatOnBackend is a local failure AFTER the agent-side fork succeeded and
// must be surfaced instead of silently forking a second time.
var errBackendForkUnavailable = errors.New("backend fork unavailable")

// forkSessionFromACP is the backend-native fork call. A variable so tests can
// drive both the success and failure branches without a live agent.
var forkSessionFromACP = ai.ForkSessionFrom

// SetForkSessionFromACPForTest replaces the backend-native fork call and
// returns a restore function.
func SetForkSessionFromACPForTest(fn func(ctx context.Context, agent *model.Agent, sourceClawbenchSID, cwd string) (string, error)) func() {
	prev := forkSessionFromACP
	forkSessionFromACP = fn
	return func() { forkSessionFromACP = prev }
}

// canForkOnBackend reports whether this fork can reuse the agent's own
// session/fork instead of replaying the history as text.
//
// All conditions are necessary:
//   - chat → chat: a group timeline / workflow node session has no agent-side
//     session of its own to fork (the fork must not resume the node's backend
//     session, which would bypass the background + note injection).
//   - target agent == source agent: the fork belongs to that agent's process;
//     switching agents leaves nothing to fork.
//   - the cut point is the end: session/fork has no cutoff parameter, it forks
//     the agent's CURRENT state.
//   - the source session is idle: forking a running turn is undefined.
//   - the capability was CONFIRMED by this process's probe (not the
//     advertisement, and not a value written by an older build).
//   - the source has an agent-side session id.
func canForkOnBackend(req ForkRequest, target string, sourceIsGroupOrNode bool, cutBeforeID int64, sourceAgentID, targetAgentID string) bool {
	if sourceIsGroupOrNode || target != ForkTargetChat {
		return false
	}
	if sourceAgentID == "" || sourceAgentID != targetAgentID {
		return false
	}
	if IsSessionRunning(req.SourceSessionID) {
		return false
	}
	if !forkAtEnd(req.SourceSessionID, cutBeforeID) {
		return false
	}
	agent := model.GetAgent(sourceAgentID)
	if agent == nil || !agent.SupportsACP() {
		return false
	}
	if !ai.ForkProbeSettled(sourceAgentID) || !ai.GetAgentCapabilityRegistry().GetForkSession(sourceAgentID) {
		return false
	}
	return store.GetExternalSessionID(req.SourceSessionID) != ""
}

// forkAtEnd reports whether the cut point is the end of the source timeline.
//
// session/fork has no cutoff: it forks the agent's CURRENT state, so it can only
// represent a fork at the end. A streaming row also disqualifies it — the copy
// path drops streaming rows, while the backend fork would include the in-flight
// turn.
func forkAtEnd(sessionID string, cutBeforeID int64) bool {
	var maxID int64
	var streaming int
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(MAX(id), 0), COALESCE(SUM(CASE WHEN streaming = 1 THEN 1 ELSE 0 END), 0) FROM chat_history WHERE session_id = ?",
		sessionID,
	).Scan(&maxID, &streaming); err != nil {
		return false
	}
	if cutBeforeID <= 0 {
		return streaming == 0
	}
	return cutBeforeID >= maxID
}

// forkChatOnBackend forks the source session on the agent and records the result
// in a new ClawBench session. The new session's external_session_id is the
// agent-side fork, so its first turn resumes it instead of replaying the text.
//
// Returns errBackendForkUnavailable when the agent could not fork (the caller
// falls back to the copy path). Any other error happened AFTER the agent-side
// fork succeeded and must be surfaced.
func forkChatOnBackend(req ForkRequest, projectID int64, backend, agentID, agentSource, modelName, projectPath string) (string, error) {
	agent := model.GetAgent(agentID)
	ctx, cancel := context.WithTimeout(context.Background(), backendForkTimeout)
	defer cancel()

	forkedID, err := forkSessionFromACP(ctx, agent, req.SourceSessionID, projectPath)
	if err != nil || forkedID == "" {
		slog.Warn("fork: backend-native fork failed, falling back to history replay",
			slog.String("source_session", req.SourceSessionID),
			slog.String("agent", agentID),
			slog.String("error", fmt.Sprint(err)))
		return "", errBackendForkUnavailable
	}

	newSessionID, err := insertForkedSessionRow(req, projectID, backend, agentID, agentSource, modelName)
	if err != nil {
		return "", err
	}
	if err := UpdateExternalSessionID(newSessionID, forkedID); err != nil {
		return "", err
	}
	// The first turn carries a text fallback in case the agent loses the fork
	// before it is resumed; see IsBackendForkPending.
	SetBackendForkPending(newSessionID)

	idMap, err := copySessionMessages(req.SourceSessionID, newSessionID, 0)
	if err != nil {
		return "", err
	}
	if err := copySessionDetailTables(idMap, req.SourceSessionID, newSessionID); err != nil {
		return "", err
	}
	slog.Info("session forked on backend",
		slog.String("session", newSessionID),
		slog.String("source_session", req.SourceSessionID),
		slog.String("forked_acp_session", forkedID),
		slog.String("backend", backend),
		slog.String("agent", agentID))
	return newSessionID, nil
}

// checkSessionLimit returns an error if the session count has reached the maximum.
func checkSessionLimit(projectPath string) error {
	if model.SessionMaxCount <= 0 {
		return nil
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	return checkSessionLimitByProjectID(projectID)
}

// checkSessionLimitByProjectID is the id-based form, for callers that already
// resolved the project (ContinueFromExecution reads it from the source session).
func checkSessionLimitByProjectID(projectID int64) error {
	if model.SessionMaxCount <= 0 {
		return nil
	}
	var count int
	err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_sessions WHERE project_id = ? AND archived = 0 AND session_type IN ("+store.VisibleSessionTypeInClause+")",
		projectID,
	).Scan(&count)
	if err != nil {
		return err
	}
	if count >= model.SessionMaxCount {
		return fmt.Errorf("session limit reached (%d/%d)", count, model.SessionMaxCount)
	}
	return nil
}

// copySessionMessages copies non-streaming messages from sourceSessionID to newSessionID.
// If beforeMessageID > 0, only messages with id <= beforeMessageID are copied.
// Returns a map from old message IDs to new message IDs.
//
// created_at is deliberately NOT copied. The Go SQLite driver (modernc.org/sqlite)
// converts DATETIME columns to ISO 8601 UTC format (e.g. "2026-05-29T01:59:53Z")
// when reading, but CURRENT_TIMESTAMP produces "YYYY-MM-DD HH:MM:SS" local
// format. Writing the ISO format back would break string-based time comparisons
// (e.g. the unread count query uses h.created_at > s2.last_read_at). Letting the
// database assign CURRENT_TIMESTAMP guarantees format consistency; message
// ordering relies on the auto-increment id, not created_at.
func copySessionMessages(sourceSessionID, newSessionID string, beforeMessageID int64) (map[int64]int64, error) {
	// 从工作流节点会话分叉出来的是一条普通单聊：节点会话里消息的 agent_id 是
	// 那条隐藏节点会话的 id（发言人归属用），原样搬进单聊会被当成群成员发言人
	// 去解析、也指向一条看不见的会话，所以这一类来源复制时清空 agent_id。
	clearSpeaker := GetSessionType(sourceSessionID) == store.SessionTypeWorkflowNode
	query := "SELECT id, project_id, role, content, preview, files, backend, agent_id, source FROM chat_history WHERE session_id = ? AND streaming = 0"
	args := []any{sourceSessionID}
	if beforeMessageID > 0 {
		query += " AND id <= ?"
		args = append(args, beforeMessageID)
	}
	query += " ORDER BY id"
	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query source messages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type sourceMsg struct {
		id        int64
		projectID int64
		role      string
		content   string
		preview   string
		files     sql.NullString
		backend   string
		agentID   string
		source    string
	}
	var messages []sourceMsg
	for rows.Next() {
		var m sourceMsg
		if err := rows.Scan(&m.id, &m.projectID, &m.role, &m.content, &m.preview, &m.files, &m.backend, &m.agentID, &m.source); err != nil {
			return nil, fmt.Errorf("failed to scan source message: %w", err)
		}
		if clearSpeaker {
			m.agentID = ""
		}
		messages = append(messages, m)
	}

	idMap := make(map[int64]int64)
	for _, m := range messages {
		result, err := store.WriteExec(
			"INSERT INTO chat_history (project_id, role, content, preview, files, session_id, backend, streaming, agent_id, source) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)",
			m.projectID, m.role, m.content, m.preview, m.files, newSessionID, m.backend, m.agentID, m.source,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to copy message %d: %w", m.id, err)
		}
		newID, _ := result.LastInsertId()
		idMap[m.id] = newID
	}
	return idMap, nil
}

// copySessionDetailTables copies chat_tool_calls and chat_thinking rows from the
// source session to the fork/continued session, remapping message_id via idMap.
// Rows whose source message_id is not in idMap (e.g. fork truncation) are skipped.
//
// chat_metadata is deliberately NOT copied: it is a usage ledger of tokens/cost
// actually consumed by the source session. Duplicating it into the fork would
// double-count that usage in the statistics.
func copySessionDetailTables(idMap map[int64]int64, sourceSessionID, newSessionID string) error { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if len(idMap) == 0 {
		return nil
	}

	// chat_tool_calls
	tcRows, err := store.ReadDB().Query(
		"SELECT message_id, tool_id, name, input, output, status, done, summary, duration_ms, created_at FROM chat_tool_calls WHERE session_id = ?",
		sourceSessionID,
	)
	if err != nil {
		return fmt.Errorf("failed to query source tool calls: %w", err)
	}
	defer func() { _ = tcRows.Close() }()
	type toolRow struct {
		messageID  int64
		toolID     string
		name       string
		input      string
		output     string
		status     string
		done       int
		summary    string
		durationMs int
		createdAt  time.Time
	}
	var toolRows []toolRow
	for tcRows.Next() {
		var r toolRow
		if err := tcRows.Scan(&r.messageID, &r.toolID, &r.name, &r.input, &r.output, &r.status, &r.done, &r.summary, &r.durationMs, &r.createdAt); err != nil {
			return fmt.Errorf("failed to scan tool call: %w", err)
		}
		toolRows = append(toolRows, r)
	}
	for _, r := range toolRows {
		newID, ok := idMap[r.messageID]
		if !ok {
			continue
		}
		if _, err := store.WriteExec(
			"INSERT OR REPLACE INTO chat_tool_calls (message_id, session_id, tool_id, name, input, output, status, done, summary, duration_ms, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			newID, newSessionID, r.toolID, r.name, r.input, r.output, r.status, r.done, r.summary, r.durationMs, r.createdAt,
		); err != nil {
			return fmt.Errorf("failed to copy tool call %s: %w", r.toolID, err)
		}
	}

	// chat_thinking
	thRows, err := store.ReadDB().Query(
		"SELECT message_id, think_id, seq, text, created_at FROM chat_thinking WHERE session_id = ?",
		sourceSessionID,
	)
	if err != nil {
		return fmt.Errorf("failed to query source thinking: %w", err)
	}
	defer func() { _ = thRows.Close() }()
	type thinkRow struct {
		messageID int64
		thinkID   string
		seq       int
		text      string
		createdAt time.Time
	}
	var thinkRows []thinkRow
	for thRows.Next() {
		var r thinkRow
		if err := thRows.Scan(&r.messageID, &r.thinkID, &r.seq, &r.text, &r.createdAt); err != nil {
			return fmt.Errorf("failed to scan thinking: %w", err)
		}
		thinkRows = append(thinkRows, r)
	}
	for _, r := range thinkRows {
		newID, ok := idMap[r.messageID]
		if !ok {
			continue
		}
		if _, err := store.WriteExec(
			"INSERT OR REPLACE INTO chat_thinking (message_id, session_id, think_id, seq, text, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			newID, newSessionID, r.thinkID, r.seq, r.text, r.createdAt,
		); err != nil {
			return fmt.Errorf("failed to copy thinking %s: %w", r.thinkID, err)
		}
	}

	// card_settlements: the answers given to the session's cards.
	if err := copySessionCardSettlements(idMap, sourceSessionID, newSessionID); err != nil {
		return err
	}

	// btw_questions: the /btw markers follow their conversation into the fork,
	// re-anchored to the copied message they sat after. A marker whose anchor
	// message was truncated away by the fork point is skipped, exactly like the
	// tool/thinking rows above — it would otherwise float at the end of the new
	// session with no relationship to its position.
	if err := copySessionBtwQuestions(idMap, sourceSessionID, newSessionID); err != nil {
		return err
	}

	return nil
}

// blockTypeCard is the content type of a platform card block.
const blockTypeCard = "card"

// cardIDsFromMessages returns the ids of every card block carried by the
// session's messages with id >= anchorID (the anchor message included). A
// rewind keeps the anchor message and deletes everything after it, so a card
// block there is either gone with its message or is the card the user answered
// right after the anchor — in both cases its settlement row must go too.
func cardIDsFromMessages(tx *sql.Tx, sessionID string, anchorID int64) ([]string, error) {
	rows, err := tx.Query(
		`SELECT content FROM chat_history WHERE session_id = ? AND id >= ? AND content LIKE '%"type":"card"%'`,
		sessionID, anchorID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := make(map[string]bool)
	var out []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return nil, err
		}
		var doc struct {
			Blocks []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"blocks"`
		}
		if err := json.Unmarshal([]byte(content), &doc); err != nil {
			continue
		}
		for _, b := range doc.Blocks {
			if b.Type == blockTypeCard && b.ID != "" && !seen[b.ID] {
				seen[b.ID] = true
				out = append(out, b.ID)
			}
		}
	}
	return out, rows.Err()
}

// cardNameAsk 是提问卡（ask）的 name。
const cardNameAsk = "ask"

// copySessionCardSettlements copies the source session's card settlements (the
// answers the user gave to ask/confirm cards, and the actions on content cards)
// into the fork/continued session.
//
// Without this the copied card blocks come back as "waiting": the stored block
// never carries the outcome, card_settlements does — and it is keyed by
// session_id, so the fork's copy of the block has nothing to match and
// cardsettle.AnnotateCardStates leaves it unanswered. Same class of loss as the
// export that dropped the answers.
//
// card_id is copied verbatim: the block ids inside the copied content are the
// source's, so that is what annotations and back-fills match on.
//
// notified_at is deliberately cleared, not copied. The notice
// (cardsettle.TakeCardNotices) is the only way a model learns an answer: the
// stored block keeps only the question, and history replay renders the question
// without its outcome. Delivery is tracked per session, and the fork starts a
// fresh model conversation that has never been told — copying the source's
// notified_at would mark these rows delivered in a session whose model never
// saw them, leaving it with a question and no answer. NULL re-arms the receipt
// for the fork's first turn.
//
// Exception: a handoff card (tag=handoff) is a workflow engine signal that means
// nothing to a plain conversation's model, so it is written as already-delivered
// (notified_at = now) and is never re-armed.
func copySessionCardSettlements(idMap map[int64]int64, sourceSessionID, newSessionID string) error {
	if len(idMap) == 0 {
		return nil
	}
	// Only settlements whose card is still in the branch are copied. Rows hang
	// off the session by card_id, not off a message, so a row whose card block
	// the fork point truncated away would still be a real row — and would arm a
	// receipt for a card the branch does not contain.
	kept, err := copiedCardIDs(idMap, sourceSessionID)
	if err != nil {
		return err
	}
	if len(kept) == 0 {
		return nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT card_id, tag, kind, state, verb, answers, title, data FROM card_settlements WHERE session_id = ?`,
		sourceSessionID,
	)
	if err != nil {
		return fmt.Errorf("failed to query source card settlements: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type settleRow struct {
		cardID, tag, kind, state, verb, answers, title, data string
	}
	var list []settleRow
	for rows.Next() {
		var r settleRow
		if err := rows.Scan(&r.cardID, &r.tag, &r.kind, &r.state, &r.verb, &r.answers, &r.title, &r.data); err != nil {
			return fmt.Errorf("failed to scan card settlement: %w", err)
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	copied := make(map[string]bool, len(kept))
	for _, r := range list {
		if _, inBranch := kept[r.cardID]; !inBranch {
			continue
		}
		copied[r.cardID] = true
		// 交接卡（tag=handoff）是工作流引擎的调度信号：分叉出来的会话不属于
		// 任何运行，点它只会得到「这张交接卡已经不对应任何运行了」。已提交的
		// 保留 settled（它确实被提交过、下一步也真的走了），其余的标成已过期
		// ——卡片就不再给「提交到下一步」按钮。
		state := r.state
		var notified any // nil = NULL (re-arm the receipt)
		if r.tag == cardkit.TagHandoff {
			if state != cardreq.StateSettled {
				state = cardreq.StateExpired
			}
			// 交接卡对普通单聊没有语义：别再给新会话的模型发一条「handoff:
			// expired」回执（它不认识这种卡）。标成已送达即不重新武装回执。
			notified = time.Now().Format("2006-01-02 15:04:05")
		}
		if _, err := store.WriteExec(
			`INSERT OR IGNORE INTO card_settlements
			   (session_id, card_id, tag, kind, state, verb, answers, title, data, notified_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			newSessionID, r.cardID, r.tag, r.kind, state, r.verb, r.answers, r.title, r.data, notified,
		); err != nil {
			return fmt.Errorf("failed to copy card settlement %s: %w", r.cardID, err)
		}
	}
	// 没有结算行的交接卡：节点开着「交接前问我」停在等用户点、或运行中途取消/
	// 失败时，源会话里根本没有 card_settlements 行，上面那圈扫不到。这类卡复制
	// 过去也照样可点、点了同样报「已经不对应任何运行了」，所以按卡块补一行
	// expired。
	return expireHandoffCardsWithoutSettlement(kept, copied, newSessionID)
}

// expireHandoffCardsWithoutSettlement 给分支里没有结算行的交接卡补一行 expired
// （notified_at 直接写当前时间：普通单聊的模型不该收到交接卡回执）。
func expireHandoffCardsWithoutSettlement(kept map[string]string, copied map[string]bool, newSessionID string) error {
	for _, cardID := range handoffCardIDs(kept) {
		if copied[cardID] {
			continue
		}
		if _, err := store.WriteExec(
			`INSERT OR IGNORE INTO card_settlements
			   (session_id, card_id, tag, kind, state, verb, answers, title, data, notified_at)
			 VALUES (?, ?, ?, 'answer', ?, 'answer', '', '', '', ?)`,
			newSessionID, cardID, cardkit.TagHandoff, cardreq.StateExpired, time.Now().Format("2006-01-02 15:04:05"),
		); err != nil {
			return fmt.Errorf("failed to expire handoff card %s: %w", cardID, err)
		}
	}
	return nil
}

// handoffCardIDs returns the ids of the handoff card blocks in the branch
// (sorted for deterministic writes in tests).
func handoffCardIDs(kept map[string]string) []string {
	var out []string
	for id, name := range kept {
		if name == cardkit.TagHandoff && id != "" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// copiedCardIDs returns the id → card name of the card blocks that made it into
// the copied messages, read from the source rows idMap maps. A card block
// without an id cannot be settled (card_settlements is keyed by it) and is
// skipped.
func copiedCardIDs(idMap map[int64]int64, sourceSessionID string) (map[string]string, error) { //nolint:gocognit // chunked query + card JSON extraction; splitting would scatter the shared out map
	ids := make([]int64, 0, len(idMap))
	for old := range idMap {
		ids = append(ids, old)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make(map[string]string)
	// 分块查询：工作流续接时 idMap 覆盖所有节点会话的全部消息，可能上万条。
	for start := 0; start < len(ids); start += shareIDChunk {
		chunk := ids[start:min(start+shareIDChunk, len(ids))]
		placeholders := make([]string, 0, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, sourceSessionID)
		for _, id := range chunk {
			placeholders = append(placeholders, "?")
			args = append(args, id)
		}
		// 分块读放进闭包，好让 rows 的关闭走 defer（sqlclosecheck）。
		readErr := func() error {
			rows, err := store.ReadDB().Query(
				"SELECT content FROM chat_history WHERE session_id = ? AND id IN ("+strings.Join(placeholders, ",")+")",
				args...,
			)
			if err != nil {
				return fmt.Errorf("failed to query copied messages: %w", err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var content string
				if err := rows.Scan(&content); err != nil {
					return fmt.Errorf("failed to scan copied message: %w", err)
				}
				if !strings.Contains(content, `"type":"`+blockTypeCard+`"`) {
					continue
				}
				var doc struct {
					Blocks []struct {
						Type string `json:"type"`
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"blocks"`
				}
				if err := json.Unmarshal([]byte(content), &doc); err != nil {
					continue
				}
				for _, b := range doc.Blocks {
					if b.Type == blockTypeCard && b.ID != "" {
						out[b.ID] = b.Name
					}
				}
			}
			return rows.Err()
		}()
		if readErr != nil {
			return nil, readErr
		}
	}
	return out, nil
}

// copySessionBtwQuestions copies a session's /btw records into its fork,
// re-anchoring each to the copied message it sat after. Rows whose anchor is
// absent from idMap (truncated away by the fork point) are skipped.
//
// Split out of copySessionDetailTables so that function stays within the
// cyclomatic-complexity budget; the shape mirrors the tool/thinking copies.
func copySessionBtwQuestions(idMap map[int64]int64, sourceSessionID, newSessionID string) error {
	rows, err := store.ReadDB().Query(
		"SELECT anchor_message_id, project_id, question, answer, model, error, created_at FROM btw_questions WHERE session_id = ?",
		sourceSessionID,
	)
	if err != nil {
		return fmt.Errorf("failed to query source btw questions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type btwRow struct {
		anchorID  int64
		projectID int64
		question  string
		answer    string
		model     string
		errMsg    string
		createdAt time.Time
	}
	var list []btwRow
	for rows.Next() {
		var r btwRow
		if err := rows.Scan(&r.anchorID, &r.projectID, &r.question, &r.answer, &r.model, &r.errMsg, &r.createdAt); err != nil {
			return fmt.Errorf("failed to scan btw question: %w", err)
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range list {
		newAnchor, ok := idMap[r.anchorID]
		if !ok {
			continue
		}
		if _, err := store.WriteExec(
			`INSERT INTO btw_questions (session_id, project_id, anchor_message_id, question, answer, model, error, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			newSessionID, r.projectID, newAnchor, r.question, r.answer, r.model, r.errMsg, r.createdAt,
		); err != nil {
			return fmt.Errorf("failed to copy btw question: %w", err)
		}
	}
	return nil
}

// RewindResult carries the outcome of an in-place session history truncation.
type RewindResult struct {
	// DeletedCount is the number of chat_history rows removed.
	DeletedCount int64
	// QueuedCount is the number of queued (not yet run) messages discarded.
	// Rewind discards work that has not run yet, and the queue is exactly that,
	// so it is cleared alongside the history. It is reported separately because
	// the handler's no-op guard must treat "a queued message was discarded" as a
	// real rewind — otherwise it would report NothingToRewind while having just
	// deleted the user's message.
	QueuedCount int64
	// RestoredText is the plain text of the first user message removed by the
	// truncation (the user message immediately following the anchor assistant
	// reply). Empty when no user message was removed. Still reported over the
	// API, but the client no longer pre-fills the input box with it.
	RestoredText string
}

// Sentinel errors for TruncateSessionAfterMessage anchor validation. The handler
// maps them to an InvalidRewindPoint client response via errors.Is, so error
// matching does not depend on error-message wording.
var (
	// ErrRewindAnchorNotFound reports that the anchor message id does not exist
	// in the session.
	ErrRewindAnchorNotFound = errors.New("rewind anchor message not found in session")
	// ErrRewindAnchorStreaming reports that the anchor message is still streaming.
	ErrRewindAnchorStreaming = errors.New("rewind anchor message is still streaming")
	// ErrRewindAnchorNotAssistant reports that the anchor message is not an
	// assistant message.
	ErrRewindAnchorNotAssistant = errors.New("rewind anchor must be an assistant message")
	// ErrGroupNotRewindable reports that the target session is a group chat.
	// Rewinding a group would delete timeline rows while each member's
	// seen_cursor still points past the deleted ids, so members would re-inject
	// an off-by-gap context next round. Symmetric with ForkSession's group
	// guard (decision #52/#74); the frontend hides the button but the API must
	// enforce it too.
	ErrGroupNotRewindable = errors.New("group sessions are not rewindable")
	// ErrWorkflowRunNotRewindable reports that the target is a workflow RUN
	// session. Its timeline aggregates the node sessions' messages; truncating
	// rows here would leave the run's node records pointing at history that no
	// longer exists. The frontend hides rewind on run sessions; the API refuses
	// it too.
	ErrWorkflowRunNotRewindable = errors.New("workflow run sessions are not rewindable")
)

// ValidateRewindAnchor is a read-only check that the anchor message is a valid
// rewind point: it must exist in the session, be an assistant message, and be
// finalized (streaming=0). It returns one of the ErrRewindAnchor* sentinel
// errors (or nil) WITHOUT mutating anything.
//
// The handler calls it BEFORE cancelling a running session, so an invalid
// rewind request (stale UI, double-click race, client bug) fails fast with a
// 400 instead of first cancelling the user's in-flight AI turn.
func ValidateRewindAnchor(sessionID string, anchorID int64) error {
	// A group chat cannot be rewound (decision #52/#74, symmetric with
	// ForkSession). The group timeline is shared by every member, whose
	// seen_cursor points past the rows this would delete — truncating it would
	// leave each member re-injecting an off-by-gap context next round. Checked
	// FIRST (before the anchor lookup) so a group rewind fails fast with a clear
	// error instead of a confusing "anchor not found".
	if GetSessionType(sessionID) == groupSessionType {
		return fmt.Errorf("%w: session %s", ErrGroupNotRewindable, sessionID)
	}
	if IsWorkflowRunSession(sessionID) {
		return fmt.Errorf("%w: session %s", ErrWorkflowRunNotRewindable, sessionID)
	}
	var role string
	var streaming int
	err := store.ReadDB().QueryRow(
		"SELECT role, streaming FROM chat_history WHERE id = ? AND session_id = ?",
		anchorID, sessionID,
	).Scan(&role, &streaming)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: message %d in session %s", ErrRewindAnchorNotFound, anchorID, sessionID)
	}
	if err != nil {
		return err
	}
	if streaming == 1 {
		return fmt.Errorf("%w (message %d)", ErrRewindAnchorStreaming, anchorID)
	}
	if role != roleAssistant {
		return fmt.Errorf("%w, message %d is role %q", ErrRewindAnchorNotAssistant, anchorID, role)
	}
	return nil
}

// CountMessagesAfterAnchor returns the number of chat_history rows strictly
// after the anchor message in the session. Read-only; used by the rewind
// handler to short-circuit a no-op rewind (nothing follows the anchor) BEFORE
// cancelling a running session.
func CountMessagesAfterAnchor(sessionID string, anchorID int64) (int, error) {
	var trailingCount int
	err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND id > ?",
		sessionID, anchorID,
	).Scan(&trailingCount)
	return trailingCount, err
}

// TruncateSessionAfterMessage truncates a session's history IN PLACE: every
// chat_history row with id > anchorID is deleted (the anchor assistant message
// and everything before it are preserved), along with all child rows. It is the
// "rewind/回溯" sibling of ForkSession — instead of copying to a new session,
// the current session is cut back to an earlier assistant reply.
//
// The anchor must be a finalized (streaming=0) assistant message. Because DB ids
// are strictly chronological and the anchor is finalized, id > anchorID captures
// exactly everything semantically after it, including queued user messages and
// any in-flight streaming placeholder.
//
// Child rows are deleted transactionally in the same order as HardDeleteSession.
// chat_tool_calls / chat_thinking carry ON DELETE CASCADE on message_id, but
// they are deleted explicitly anyway to keep semantics visible and tests robust.
// chat_metadata (the usage ledger) is NOT deleted — the rewound turns really did
// consume tokens/cost and must remain counted. RAG chunks for the removed
// messages are purged best-effort after commit via the injected range callback
// (a separate SQLite store that cannot be touched inside this DB transaction).
//
// The caller (handler) is responsible for resetting the AI-side session state
// (clearing external_session_id and closing the ACP connection) — this function
// only rewrites the local DB history.
func TruncateSessionAfterMessage(sessionID string, anchorID int64) (RewindResult, error) { //nolint:gocyclo // rewind validation + queue drain + transactional delete are inherently branchy
	var res RewindResult

	// 1. Validate the anchor message: must exist, be an assistant message and finalized.
	if err := ValidateRewindAnchor(sessionID, anchorID); err != nil {
		return res, err
	}

	// 2. No-op when nothing follows the anchor — in chat_history OR in the queue.
	//    The queue is checked too: a queued message is work that has not run yet,
	//    so rewinding past it must discard it and return its text for re-editing.
	//    Without this check a session whose only trailing work is queued would
	//    silently keep the queue.
	trailingCount, err := CountMessagesAfterAnchor(sessionID, anchorID)
	if err != nil {
		return res, err
	}
	if trailingCount == 0 {
		queued, qErr := GetQueuedMessages(sessionID)
		if qErr != nil {
			return res, qErr
		}
		if len(queued) == 0 {
			return res, nil
		}
		res.RestoredText = ExtractPlainText(queued[0].Text)
		if err := ClearQueuedMessagesAndNotify(sessionID); err != nil {
			return res, err
		}
		// Reported so the handler knows a real rewind happened (it must not
		// answer NothingToRewind after discarding a message the user queued).
		res.QueuedCount = int64(len(queued))
		return res, nil
	}

	// 3. Capture the prefill text of the first removed user message BEFORE the
	//    rows are deleted. A streaming (in-flight) user row is included
	//    deliberately — it is a user-typed input the rewind discards, so it
	//    belongs in the input box for re-editing.
	//
	//    Queued messages are NOT in chat_history any more. They are cleared
	//    wholesale below (rewind discards everything after the anchor, and the
	//    queue is by definition work that has not run yet). When nothing was
	//    removed from chat_history but the queue is non-empty, the first queued
	//    message is the input the user most likely wants back.
	var removedContent sql.NullString
	err = store.ReadDB().QueryRow(
		"SELECT content FROM chat_history WHERE session_id = ? AND id > ? AND role = 'user' ORDER BY id ASC LIMIT 1",
		sessionID, anchorID,
	).Scan(&removedContent)
	if err == nil && removedContent.Valid {
		res.RestoredText = ExtractPlainText(removedContent.String)
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, err
	} else if queued, qErr := GetQueuedMessages(sessionID); qErr == nil && len(queued) > 0 {
		res.RestoredText = ExtractPlainText(queued[0].Text)
	}

	// 4. Transactional delete — mirrors HardDeleteSession (chat.go): child rows
	//    are deleted first, with errors discarded — tts_summaries in particular
	//    only exists after the InitDB migration, not in the base schema, and the
	//    established pattern treats these best-effort cleanups as non-fatal. The
	//    authoritative chat_history delete below carries the real error.
	tx, err := store.WriteBegin()
	if err != nil {
		return res, err
	}
	// writeMu is held from store.WriteBegin until explicitly released below. The RAG
	// cleanup (step 5) must run AFTER store.WriteUnlock(): rag.Store shares the
	// service-global writeMu (serviceWriteLocker), so calling it while still
	// holding the mutex would self-deadlock on a non-reentrant lock.
	unlocked := false
	defer func() {
		_ = tx.Rollback() // no-op after Commit
		if !unlocked {
			store.WriteUnlock()
		}
	}()

	childPred := "SELECT id FROM chat_history WHERE session_id = ? AND id > ?"
	// chat_tool_calls / chat_thinking: FK ON DELETE CASCADE, but deleted
	// explicitly for visible semantics.
	_, _ = tx.Exec(
		"DELETE FROM chat_tool_calls WHERE session_id = ? AND message_id IN ("+childPred+")",
		sessionID, sessionID, anchorID,
	)
	_, _ = tx.Exec(
		"DELETE FROM chat_thinking WHERE session_id = ? AND message_id IN ("+childPred+")",
		sessionID, sessionID, anchorID,
	)
	// chat_metadata (the usage ledger) is intentionally NOT deleted. The
	// removed turns consumed real tokens/cost; discarding their records would
	// under-count usage. Re-sending after a rewind creates fresh message ids
	// (AUTOINCREMENT never reuses ids) and therefore fresh ledger rows, so the
	// preserved rows never double-count.
	// tts_summaries: no FK on message_id.
	_, _ = tx.Exec(
		"DELETE FROM tts_summaries WHERE message_id IN ("+childPred+")",
		sessionID, anchorID,
	)
	// chat_recommendations: message_id has no FK. Orphan rows pointing at removed
	// messages are inert (LatestChatRecommendation queries by exact message_id)
	// but are cleaned anyway to avoid accumulating stale follow-up suggestions.
	_, _ = tx.Exec(
		"DELETE FROM chat_recommendations WHERE session_id = ? AND message_id IN ("+childPred+")",
		sessionID, sessionID, anchorID,
	)
	// btw_questions: a rewind removes the messages after the anchor, so any /btw
	// marker anchored into that removed range has nothing left to sit after.
	// Deleted alongside the messages it points at; markers anchored at or before
	// the anchor survive.
	_, _ = tx.Exec(
		"DELETE FROM btw_questions WHERE session_id = ? AND anchor_message_id IN ("+childPred+")",
		sessionID, sessionID, anchorID,
	)

	// Card settlements of the cards being cut away: a card whose block lives in
	// the anchor message or after it loses its block only if the message goes
	// (the anchor's card block survives, the answer message after it does not).
	// Without this the settlement row outlives the answer that produced it and
	// the surviving card stays "already answered" forever — clicking it again
	// hits the first-write-wins row and returns 409. Collected BEFORE the
	// chat_history delete below, in the same transaction so both go together.
	cutCardIDs, err := cardIDsFromMessages(tx, sessionID, anchorID)
	if err != nil {
		return res, err
	}
	if len(cutCardIDs) > 0 {
		args := make([]any, 0, len(cutCardIDs)+1)
		args = append(args, sessionID)
		placeholders := make([]string, 0, len(cutCardIDs))
		for _, id := range cutCardIDs {
			placeholders = append(placeholders, "?")
			args = append(args, id)
		}
		if _, err := tx.Exec(
			"DELETE FROM card_settlements WHERE session_id = ? AND card_id IN ("+strings.Join(placeholders, ",")+")",
			args...,
		); err != nil {
			return res, err
		}
	}

	result, err := tx.Exec("DELETE FROM chat_history WHERE session_id = ? AND id > ?", sessionID, anchorID)
	if err != nil {
		return res, err
	}
	res.DeletedCount, _ = result.RowsAffected()

	// Discard the queue in the SAME transaction as the history delete: a queued
	// message is work that has not run yet, so rewinding past it must drop it,
	// and doing it here means a failure rolls both back together (never a
	// truncated history with an orphaned queue, or vice versa). Counted so the
	// handler can tell "this was a real rewind" from "nothing followed the
	// anchor" — a queue-only rewind must not answer NothingToRewind.
	qres, err := tx.Exec("DELETE FROM queued_messages WHERE session_id = ?", sessionID)
	if err != nil {
		return res, err
	}
	res.QueuedCount, _ = qres.RowsAffected()

	if err := tx.Commit(); err != nil {
		return res, err
	}
	// Release the global writeMu BEFORE the RAG cleanup (step 5): rag.Store
	// serializes on the same lock via serviceWriteLocker, so holding it here
	// would self-deadlock.
	store.WriteUnlock()
	unlocked = true

	// The stored compaction summary is a boundary into the history that was just
	// cut. When it covered rows after the anchor, keeping it would make the next
	// turn replay ONLY the summary — describing work the user just discarded —
	// while skipping the surviving turns it also stands for.
	invalidateBuiltinSummaryAfterCut(sessionID, anchorID)

	// 5. Best-effort RAG chunk cleanup (separate store, after the DB transaction
	//    commits). Failures are logged, never fatal. A range predicate
	//    (session_id + message_id > anchor) is used rather than a pre-captured id
	//    list so chunks the RAG indexer inserted concurrently between the
	//    truncation commit and this cleanup are removed too (no snapshot gap).
	if _, ragErr := PurgeRAGChunksAfterMessage(sessionID, anchorID); ragErr != nil {
		slog.Warn("rewind: failed to purge RAG chunks after truncation",
			slog.String("session", sessionID),
			slog.Int64("anchor_message", anchorID),
			slog.String("error", ragErr.Error()))
	}

	slog.Info("session history rewound (truncated)",
		slog.String("session", sessionID),
		slog.Int64("anchor_message", anchorID),
		slog.Int64("deleted_messages", res.DeletedCount))
	return res, nil
}
