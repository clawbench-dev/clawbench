package wfhistory

// wfhistory 聚合一次工作流运行的全部消息（运行会话 + 它用过的所有节点会话）。
//
// 为什么单独一个包：这组查询不碰会话运行时（不起回合、不管取消、不写 chat_history），
// 按 internal/archguard 的规则 5（internal/service 只放会话运行时）它不该待在
// service 里，与 internal/usagestats、internal/portregistry 同一类。

import (
	"encoding/json"
	"log/slog"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// workflow_run_history.go 聚合一次工作流运行的全部消息。
//
// 一次节点执行 = 一条普通会话（`chat_sessions.session_type = 'workflow_node'`），
// 它的消息写在自己那条会话里；运行会话（`workflow`）只放跨节点的东西——系统行、
// 流转确认卡、运行级提问。运行总览屏要看到的是「这一整轮运行发生过什么」，所以
// 它必须把运行会话 + 该运行下所有节点会话的消息合起来读。
//
// **排序按 `chat_history.id`**：id 是全局 AUTOINCREMENT（不是每个会话各自计数），
// 所以跨会话时它仍然严格跟着写入先后走。设计稿里预留的「按时间戳升序、同毫秒按
// id」在这张表上其实不需要——`created_at` 只有秒级精度，而 id 本身就是全序。
// 分页游标（before_id）因此也不用改：它本来就是 `id < ?`。
//
// 聚合只在服务端做（前端仍走现有消息渲染管线），与设计稿第 4.2 节一致。

// NodeSessions 返回一次运行用过的全部节点会话 id。
//
// 读 workflow_* 表是 service 里已有的做法（IsWorkflowRunSessionRunning 就这么干）：
// 引擎与运行表在工作流插件里，service 不许引那个包，但这两张表是全进程共用的。
func NodeSessions(runSessionID string) []string {
	if runSessionID == "" || !store.ReadDBReady() {
		return nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT DISTINCT n.session_id
		   FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE r.session_id = ? AND n.session_id != ''
		  ORDER BY n.session_id`,
		runSessionID,
	)
	if err != nil {
		slog.Warn("workflow run history: list node sessions failed", "session", runSessionID, "err", err)
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			continue
		}
		out = append(out, sid)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("workflow run history: node session rows failed", "session", runSessionID, "err", err)
	}
	return out
}

// NodeTarget 描述一条工作流节点会话所属的运行与那次节点执行。
type NodeTarget struct {
	RunSessionID string
	NodeID       string
	NodeName     string
	ExecID       string
	RunArchived  bool
}

// NodeTargets 批量查节点会话的归属（运行会话、节点、那次执行）。
//
// 一次节点执行 = 一条节点会话，但节点会话本身在会话列表里看不见、也不能当
// 普通单聊打开；会话搜索命中它时要把用户送到「那条运行 + 那个节点视图」，
// 所以结果里带上这份归属。一条会话对应多条执行记录时取最新一次
// （started_at 降序，同一秒按插入顺序）。查不到（孤儿行 / 表缺失）就不出现。
func NodeTargets(nodeSessionIDs []string) map[string]NodeTarget {
	out := map[string]NodeTarget{}
	if len(nodeSessionIDs) == 0 || !store.ReadDBReady() {
		return out
	}
	args := make([]any, len(nodeSessionIDs))
	for i, id := range nodeSessionIDs {
		args[i] = id
	}
	rows, err := store.ReadDB().Query(
		`SELECT n.session_id, COALESCE(r.session_id, ''), n.node_id, n.node_name, n.id,
		        COALESCE(rs.archived, 0)
		   FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		   LEFT JOIN chat_sessions rs ON rs.id = r.session_id
		  WHERE n.session_id IN (`+placeholders(len(nodeSessionIDs))+`)
		    AND r.session_id != ''
		  ORDER BY n.started_at DESC, n.rowid DESC`,
		args...,
	)
	if err != nil {
		slog.Warn("workflow node targets: query failed", "err", err)
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sid, runSid, nodeID, nodeName, execID string
		var archived int
		if err := rows.Scan(&sid, &runSid, &nodeID, &nodeName, &execID, &archived); err != nil {
			continue
		}
		if _, seen := out[sid]; seen {
			continue // 已取到最新那条
		}
		out[sid] = NodeTarget{
			RunSessionID: runSid,
			NodeID:       nodeID,
			NodeName:     nodeName,
			ExecID:       execID,
			RunArchived:  archived == 1,
		}
	}
	return out
}

// LastNodeSession 返回一次运行最后开始的那次节点执行的会话 id（没有返回 ""）。
//
// 按 workflow_run_nodes 自己的执行顺序判定（started_at 升序，同一秒按插入
// 顺序），不看 chat_history：最后一步建了会话却一条消息都没留下（刚建就被
// 取消）时，按「最后一条消息落在哪条会话」找会退回到上一步。
func LastNodeSession(runSessionID string) string {
	if runSessionID == "" || !store.ReadDBReady() {
		return ""
	}
	var sid string
	err := store.ReadDB().QueryRow(
		`SELECT n.session_id
		   FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE r.session_id = ? AND n.session_id != ''
		  ORDER BY n.started_at DESC, n.rowid DESC LIMIT 1`,
		runSessionID,
	).Scan(&sid)
	if err != nil {
		return ""
	}
	return sid
}

// IsWorkflowRunSessionWithHistory reports whether sessionID is a workflow RUN
// session (the only session type whose history is an aggregate).
func IsWorkflowRunSessionWithHistory(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	t := sessionType(sessionID)
	return t == store.SessionTypeWorkflow || t == store.SessionTypeWorkflowCron
}

// chatMessageColumnsWithSession 是 chatMessageColumns 加一列 session_id：
// 聚合查询里每一行来自哪条会话必须跟着消息走（前端按它归属节点）。
const chatMessageColumnsWithSession = "id, role, content, files, backend, streaming, created_at, indexed, agent_id, injected, source, session_id"

// scanChatMessageWithSession 按 chatMessageColumnsWithSession 的顺序读一行，
// 并把行自己的 session_id 盖到消息上。
func scanChatMessageWithSession(scan func(dest ...any) error) (model.ChatMessage, error) {
	var msg model.ChatMessage
	var filesJSON *string
	var streaming, indexed, injected int
	if err := scan(&msg.ID, &msg.Role, &msg.Content, &filesJSON, &msg.Backend, &streaming,
		&msg.CreatedAt, &indexed, &msg.AgentID, &injected, &msg.Source, &msg.SessionID); err != nil {
		return model.ChatMessage{}, err
	}
	msg.Streaming = streaming != 0
	msg.Indexed = indexed != 0
	msg.Injected = injected != 0
	if filesJSON != nil && *filesJSON != "" {
		msg.Files = unmarshalFilesJSON(*filesJSON)
	}
	return msg, nil
}

// GetWorkflowRunHistoryPaged 读一次运行的全部消息：运行会话 + 它的所有节点会话。
//
// 分页语义与 GetChatHistoryPaged 完全相同（limit=0 不限量；before_id 是游标；
// 返回按 id 升序），所以前端那条消息渲染 / 懒加载管线一行都不用改。
func GetWorkflowRunHistoryPaged(projectPath, sessionID string, limit int, beforeID int) ([]model.ChatMessage, int, error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return []model.ChatMessage{}, 0, idErr
	}
	sessions := append([]string{sessionID}, NodeSessions(sessionID)...)
	// 占位符：IN (...) 里每个会话一个。
	in := "(" + placeholders(len(sessions)) + ")"
	args := make([]any, 0, len(sessions)+3)
	args = append(args, projectID)
	for _, s := range sessions {
		args = append(args, s)
	}

	totalCount := 0
	countArgs := make([]any, 0, len(sessions))
	for _, s := range sessions {
		countArgs = append(countArgs, s)
	}
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE project_id = ? AND session_id IN "+in,
		append([]any{projectID}, countArgs...)...,
	).Scan(&totalCount); err != nil {
		slog.Warn("workflow run history: count failed", "session", sessionID, "err", err)
		totalCount = 0
	}

	messages := []model.ChatMessage{}
	scan := func(rows interface {
		Next() bool
		Scan(dest ...any) error
		Err() error
	},
	) ([]model.ChatMessage, error) {
		for rows.Next() {
			msg, err := scanChatMessageWithSession(rows.Scan)
			if err != nil {
				return nil, err
			}
			messages = append(messages, msg)
		}
		return messages, rows.Err()
	}

	// 游标分页：id < beforeID 里最新的 limit 条，再按 id 升序给出。
	if limit > 0 && beforeID > 0 {
		query := `SELECT ` + chatMessageColumnsWithSession + ` FROM (
			SELECT ` + chatMessageColumnsWithSession + ` FROM chat_history
			WHERE project_id = ? AND session_id IN ` + in + ` AND id < ?
			ORDER BY id DESC LIMIT ?
		) sub ORDER BY id ASC`
		rows, err := store.ReadDB().Query(query, append(args, beforeID, limit)...)
		if err != nil {
			return messages, totalCount, err
		}
		defer func() { _ = rows.Close() }()
		msgs, err := scan(rows)
		return msgs, totalCount, err
	}

	// 首次加载：最新 limit 条。
	if limit > 0 {
		query := `SELECT ` + chatMessageColumnsWithSession + ` FROM (
			SELECT ` + chatMessageColumnsWithSession + ` FROM chat_history
			WHERE project_id = ? AND session_id IN ` + in + `
			ORDER BY id DESC LIMIT ?
		) sub ORDER BY id ASC`
		rows, err := store.ReadDB().Query(query, append(args, limit)...)
		if err != nil {
			return messages, totalCount, err
		}
		defer func() { _ = rows.Close() }()
		msgs, err := scan(rows)
		return msgs, totalCount, err
	}

	query := `SELECT ` + chatMessageColumnsWithSession + ` FROM chat_history
		WHERE project_id = ? AND session_id IN ` + in + ` ORDER BY id ASC`
	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return messages, totalCount, err
	}
	defer func() { _ = rows.Close() }()
	msgs, err := scan(rows)
	return msgs, totalCount, err
}

// WorkflowRunAggregateSessionIDs 是 GetWorkflowRunHistoryPaged 读的那批会话 id
// （运行会话 + 节点会话），供调用方按会话补状态（卡片结算、未读等）。
func WorkflowRunAggregateSessionIDs(runSessionID string) []string {
	nodes := NodeSessions(runSessionID)
	out := make([]string, 0, len(nodes)+1)
	out = append(out, runSessionID)
	out = append(out, nodes...)
	return out
}

// sessionType 读一条会话的 session_type（空串表示查不到）。
func sessionType(sessionID string) string {
	var t string
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(session_type, '') FROM chat_sessions WHERE id = ?", sessionID,
	).Scan(&t); err != nil {
		return ""
	}
	return t
}

// placeholders 生成 n 个逗号分隔的 SQL 占位符。
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	b := make([]byte, 0, n*2)
	for i := range n {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b)
}

// unmarshalFilesJSON 解出 chat_history.files 的 JSON 列。
func unmarshalFilesJSON(raw string) []model.FileEntry {
	var entries []model.FileEntry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil
	}
	return entries
}
