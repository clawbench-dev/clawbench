//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/cardsettle"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/rag"
	"clawbench/internal/service"
	"clawbench/internal/sessionexport"
)

// normalizeCursorTime converts a frontend cursor timestamp to the format SQLite
// stores in chat_sessions.created_at ("2006-01-02 15:04:05"). The frontend
// sends RFC3339 (e.g. "2026-05-16T15:25:50Z"); the T separator and zone suffix
// would otherwise make the lexicographic comparison miss.
func normalizeCursorTime(cursor string) string {
	if cursor == "" {
		return ""
	}
	cursor = strings.ReplaceAll(cursor, "T", " ")
	cursor = strings.TrimSuffix(cursor, "Z")
	cursor = strings.TrimSuffix(cursor, "+00:00")
	return cursor
}

// normalizeTimeBound converts a frontend time-range bound into the UTC
// "2006-01-02 15:04:05" text SQLite compares created_at against.
//
// Note the two search paths apply the window to different columns: search mode
// filters rag_chunks.created_at (when the matching message was written), while
// browse mode filters chat_sessions.created_at (when the session was created).
// A session created months ago whose only match is today therefore appears in
// search mode but not in browse mode. This mirrors the two modes' semantics —
// browse lists sessions, search lists matches — and is called out in the spec.
//
// The stored timestamps are UTC, not local:
//   - chat_sessions.created_at is filled by DEFAULT CURRENT_TIMESTAMP, which
//     SQLite evaluates in UTC ("2026-09-10 12:12:54").
//   - rag_chunks.created_at is bound from a time.Time, which the modernc driver
//     renders as UTC with a suffix ("2026-09-10 12:16:35 +0000 UTC").
//
// The user picks days in their own calendar, so a date-only bound is read as a
// local day and converted to the matching UTC instant. Parsing it with
// time.Parse would silently use UTC and shift the window by the zone offset —
// in UTC+8 the "today" preset would span local 08:00 → next-day 07:59 and drop
// every session created in the local small hours.
//
// Two input shapes are accepted:
//   - date-only "2024-03-01" (from <input type="date">): `endOfDay` expands it
//     to the last second of that local day so the whole day is included;
//     otherwise it becomes the start of the local day.
//   - RFC3339 "2024-03-01T10:00:00Z": an absolute instant, converted to UTC.
//
// Unparseable input is returned trimmed so callers never bind garbage that
// would silently match nothing.
func normalizeTimeBound(value string, endOfDay bool) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	const layout = "2006-01-02 15:04:05"
	// An upper bound gets a literal fractional suffix so it sorts after a row
	// whose text continues past the second — rag_chunks stores
	// "…15:59:59 +0000 UTC", which is lexicographically greater than a bare
	// "…15:59:59" and would otherwise drop the final second of the range.
	// A literal, not a ".999999" format verb: Go omits trailing zeros, so the
	// verb would emit the bare second and defeat the purpose.
	const endSuffix = ".999999"
	render := func(t time.Time) string {
		if endOfDay {
			return t.UTC().Format(layout) + endSuffix
		}
		return t.UTC().Format(layout)
	}

	if t, err := time.ParseInLocation("2006-01-02", value, time.Local); err == nil {
		if endOfDay {
			// Expand to the last second of the selected local day. AddDate (not
			// Add 24h) so a DST transition day still lands on the next local
			// midnight before stepping back.
			t = t.AddDate(0, 0, 1).Add(-time.Second)
		}
		return render(t)
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return render(t)
	}
	return value
}

// Rebuild mutual exclusion lives in rag.RebuildCoordinator (single slot for all
// three rebuild kinds), so no handler-local guard is needed.

// ServeRAGSearch handles POST /api/rag/search — hybrid/FTS/vector search.
// Auth: a local AI token bypasses auth; remote requires cookie.
// Project isolation: remote requests require the project cookie; a local AI
// token may omit it for global search.
func ServeRAGSearch(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// Remote requests require the project cookie; a local AI token may omit it for global search.
	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" && !middleware.IsAITokenRequest(r) {
		writeLocalizedError(w, r, model.Forbidden(model.ErrProjectNotSet, "NoProjectSelected"))
		return
	}

	var req struct {
		Query            string `json:"q"`
		Limit            int    `json:"limit"`
		Backend          string `json:"backend"`
		Role             string `json:"role"`
		SessionID        string `json:"session_id"`
		ExcludeSessionID string `json:"exclude_session_id"`
		FromTime         string `json:"from"`
		ToTime           string `json:"to"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Query == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SearchQueryRequired")
		return
	}

	defaultLimit := 5
	effectiveLimit := defaultLimit
	if req.Limit > 0 {
		effectiveLimit = req.Limit
	}

	// Project isolation: use cookie-derived project path when set.
	// Empty projectPath (AI-token global search) searches across all projects.
	params := rag.SearchParams{
		Query:            req.Query,
		ProjectPath:      projectPath,
		Backend:          req.Backend,
		Role:             req.Role,
		SessionID:        req.SessionID,
		ExcludeSessionID: req.ExcludeSessionID,
		FromTime:         req.FromTime,
		ToTime:           req.ToTime,
	}

	searchPoolSize := model.ConfigInstance.RAG.SearchPoolSize
	result, err := rag.RAGSearch(r.Context(), rag.GlobalStore, rag.GlobalEmbedder, params, effectiveLimit, searchPoolSize)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "RAGSearchFailed")
		return
	}

	if result.Results == nil {
		result.Results = []rag.SearchHit{}
	}
	writeJSON(w, http.StatusOK, result)
}

// ServeRAGMessage handles GET /api/rag/message?id=<id> — get full message by ID.
// Project isolation: remote requires the project cookie; a local AI token may omit it for cross-project access.
func ServeRAGMessage(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	// Remote requests require the project cookie; a local AI token may omit it.
	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" && !middleware.IsAITokenRequest(r) {
		writeLocalizedError(w, r, model.Forbidden(model.ErrProjectNotSet, "NoProjectSelected"))
		return
	}

	idStr := r.URL.Query().Get("id")
	if idStr == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MessageIdRequired")
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidMessageId")
		return
	}

	msg, err := service.GetMessageByID(id)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "MessageNotFound")
		return
	}

	// Verify the message belongs to the authenticated project (skip for AI-token global access)
	if projectPath != "" && msg.ProjectPath != projectPath {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	writeJSON(w, http.StatusOK, msg)
}

// ServeRAGMessageIndexStatus handles GET /api/rag/message-index-status?id=<id> —
// returns FTS and vector embedding status for a specific message.
// Project isolation: remote requires the project cookie; a local AI token may omit it for cross-project access.
func ServeRAGMessageIndexStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" && !middleware.IsAITokenRequest(r) {
		writeLocalizedError(w, r, model.Forbidden(model.ErrProjectNotSet, "NoProjectSelected"))
		return
	}

	idStr := r.URL.Query().Get("id")
	if idStr == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MessageIdRequired")
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidMessageId")
		return
	}

	// Verify message exists and belongs to the authenticated project
	msg, err := service.GetMessageByID(id)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "MessageNotFound")
		return
	}
	if projectPath != "" && msg.ProjectPath != projectPath {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	// Query RAG store for index status
	ftsIndexed, vecIndexed := false, false
	if rag.GlobalStore != nil {
		fts, vec, err := rag.GlobalStore.GetMessageIndexStatus(id)
		if err != nil {
			slog.Warn("rag: failed to get message index status", slog.Int64("message_id", id), slog.String("err", err.Error()))
		} else {
			ftsIndexed, vecIndexed = fts, vec
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"fts_indexed": ftsIndexed,
		"vec_indexed": vecIndexed,
	})
}

// ServeRAGSessionExport handles POST /api/rag/session-export — writes one
// session's full transcript to a text file under <project>/.clawbench/exports/
// and returns its path, size and message count.
//
// The file carries the text of every message plus each tool call's input and
// output (tool detail lives in chat_tool_calls, not in chat_history.content).
// Thinking is deliberately left out. The content never travels back through the
// model's context — the caller gets a path and reads the file with its own
// read/grep tools.
//
// Every message is headed by its message_id, the same id a search returns, so
// the caller can grep the file for the hit it already found.
//
// Archived sessions are exportable on purpose: archiving keeps every message,
// and search still returns those sessions.
func ServeRAGSessionExport(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// 远程请求要求项目 cookie；本机 AI 令牌可以不带（与 /api/rag/search 同一条规则）。
	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" && !middleware.IsAITokenRequest(r) {
		writeLocalizedError(w, r, model.Forbidden(model.ErrProjectNotSet, "NoProjectSelected"))
		return
	}

	var req struct {
		SessionID string `json:"session_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}
	// 会话 id 会成为文件名：生成的 id 是 UUID，但一个带路径分隔符的 id 会把文件
	// 写到 exports 目录外，所以在这里挡一下。
	if strings.ContainsAny(sessionID, `/\`) || sessionID == "." || sessionID == ".." {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
		return
	}

	// 项目归属用「含归档」的版本：归档会话也要能导出。
	sessionProject := service.GetSessionProjectPathIncludeArchived(sessionID)
	if sessionProject == "" {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotFound")
		return
	}
	if projectPath != "" && sessionProject != projectPath {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}
	// 这里也要含归档的版本：GetSessionInfo 会过滤归档，标题就拿不到了。
	info := service.GetSessionFullInfoAny(sessionID)
	if info == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "SessionNotFound")
		return
	}

	messages, err := loadExportMessages(projectPath, sessionID)
	if err != nil {
		writeLocalizedError(w, r, model.Internal(fmt.Errorf("load session messages: %w", err)))
		return
	}
	ids := make([]int64, 0, len(messages))
	for i := range messages {
		ids = append(ids, messages[i].ID)
	}
	records, err := service.GetToolCallsByMessageIDs(ids)
	if err != nil {
		writeLocalizedError(w, r, model.Internal(fmt.Errorf("load session tool calls: %w", err)))
		return
	}

	// 群消息的说话人记在 agent_id 上，解析成成员名字写进消息头。
	var speakers map[string]string
	if service.IsGroupSession(sessionID) {
		byGroup, speakersErr := service.GroupMemberSpeakersForGroups([]string{sessionID})
		if speakersErr != nil {
			slog.Warn("rag: failed to load group speakers for session export", "err", speakersErr)
		} else {
			speakers = byGroup[sessionID]
		}
	}

	calls := make([]sessionexport.ToolCall, 0, len(records))
	for _, rec := range records {
		calls = append(calls, sessionexport.ToolCall{
			MessageID:  rec.MessageID,
			ToolID:     rec.ToolID,
			Name:       rec.Name,
			Input:      string(rec.Input),
			Output:     rec.Output,
			Status:     rec.Status,
			Done:       rec.Done,
			DurationMs: rec.DurationMs,
		})
	}

	text := sessionexport.Render(messages, sessionexport.Options{
		SessionID:  sessionID,
		Title:      info.Title,
		Backend:    info.Backend,
		ExportedAt: time.Now(),
		Speakers:   speakers,
		ToolCalls:  calls,
	})

	// 目标目录永远是「当前项目」：调用方的工作目录就是它，写到别处读不到。
	targetDir := projectPath
	if targetDir == "" {
		targetDir = sessionProject
	}
	dir := filepath.Join(targetDir, ".clawbench", "exports")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		writeLocalizedError(w, r, model.Internal(fmt.Errorf("create export dir: %w", err)))
		return
	}
	path, err := writeSessionExportFile(dir, sessionID+".txt", text)
	if err != nil {
		writeLocalizedError(w, r, model.Internal(fmt.Errorf("write session export: %w", err)))
		return
	}
	pruneSessionExports(dir, sessionExportKeep)

	writeJSON(w, http.StatusOK, map[string]any{
		"path":          path,
		"message_count": len(messages),
		"byte_size":     len(text),
	})
}

// loadExportMessages 读出一条会话导出的全部消息并回填卡片结算状态。
//
// 工作流运行会话（主会话）是壳：它自己没有聊天记录，正文都在各节点会话里。
// 导出主会话时按时间把各节点会话的消息合起来（与运行时间轴同一份聚合），
// 否则导出的就是一个空壳。用户填的初始输入只存在 workflow_runs.input，也
// 补成一条用户消息放在最前（与「继续对话」续接出来的时间线一致）。
func loadExportMessages(projectPath, sessionID string) ([]model.ChatMessage, error) {
	aggregateRun := service.IsWorkflowRunSessionWithHistory(sessionID)
	var messages []model.ChatMessage
	var err error
	if aggregateRun {
		messages, _, err = service.GetWorkflowRunHistoryPaged(projectPath, sessionID, 0, 0)
		if err == nil {
			if input := service.WorkflowRunInput(sessionID); input != "" {
				messages = append([]model.ChatMessage{{Role: "user", Content: input, SessionID: sessionID}}, messages...)
			}
		}
	} else {
		messages, err = service.GetMessagesBySessionID(sessionID)
	}
	if err != nil {
		return nil, err
	}
	// 存入的卡片块不带结果（card_settlements 才是权威），不回填的话导出的每张
	// 卡都写着「等待中」、答案全丢：与聊天历史接口走同一条回填。
	// 聚合视图里每条消息来自不同会话，结算状态要按它自己那条会话查。
	if aggregateRun {
		return cardsettle.AnnotateCardStatesBySession(sessionID, messages), nil
	}
	return cardsettle.AnnotateCardStates(sessionID, messages), nil
}

// sessionExportKeep 是 exports 目录里保留的文件数。同一个会话重复导出会覆盖
// 同名文件，但不同会话会越堆越多，所以每次导出后顺手删掉最旧的。
const sessionExportKeep = 20

// writeSessionExportFile 先写临时文件再改名：避免读的一方看到半个文件。
func writeSessionExportFile(dir, name, text string) (string, error) {
	tmp, err := os.CreateTemp(dir, ".export-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, name)
	if err := os.Rename(tmpName, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// pruneSessionExports 只保留最近 keep 个 .txt 导出文件（按修改时间）。
// 清理失败一律跳过：删旧文件失败不该让一次成功的导出变成 500。
func pruneSessionExports(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type exportFile struct {
		name string
		mod  time.Time
	}
	files := make([]exportFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, exportFile{name: e.Name(), mod: info.ModTime()})
	}
	if len(files) <= keep {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for _, f := range files[keep:] {
		_ = os.Remove(filepath.Join(dir, f.name))
	}
}

// ServeRAGRebuild handles POST /api/rag/rebuild — starts an asynchronous index
// rebuild of the requested kind ("fts" | "vector" | "full").
//
// All three kinds share one shape: mark the target layer stale, then let the
// indexer redo that work in bounded batches. The handler therefore only marks and
// returns 202; clients poll GET /api/rag/rebuild/status for progress.
//
// The work is never performed inline. Re-segmentation alone measured ~149s on a
// 44k-chunk production store, far beyond the frontend's 10s request timeout, so
// an inline rebuild completed successfully on the server while the UI reported
// failure. See rag.RebuildKind for what each kind discards.
//
// No project-scoping: the RAG store is shared across all projects, so the index
// is rebuilt globally.
func ServeRAGRebuild(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	if rag.GlobalStore == nil || rag.GlobalRebuildCoordinator == nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "RAGNotAvailable")
		return
	}

	var req struct {
		Kind string `json:"kind"`
	}
	// An empty body is accepted and treated as the default kind, so a bare POST
	// (and the older FTS-only client) keeps working.
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	kind := rag.RebuildKind(req.Kind)
	if req.Kind == "" {
		kind = rag.RebuildFTS
	}

	err := rag.GlobalRebuildCoordinator.Start(rag.GlobalStore, kind)
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status": "accepted",
			"kind":   string(kind),
		})
	case errors.Is(err, rag.ErrRebuildInProgress):
		writeLocalizedErrorf(w, r, http.StatusConflict, "RAGResetInProgress")
	case errors.Is(err, rag.ErrSegmenterUnavailable):
		// Refused before anything was modified: SegmentText would fall back to
		// returning raw text and overwrite correctly segmented CJK.
		slog.Error("rag: rebuild refused, segmenter unavailable")
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "RAGSegmenterUnavailable")
	case errors.Is(err, rag.ErrIndexerUnavailable):
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "RAGNotAvailable")
	case errors.Is(err, rag.ErrStoreUnavailable):
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "RAGNotAvailable")
	default:
		slog.Error("rag: rebuild start failed", slog.String("kind", req.Kind), slog.String("err", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
	}
}

// ServeRAGRebuildStatus handles GET /api/rag/rebuild/status — returns the
// progress of the background rebuild so the UI can poll instead of holding a
// request open for the duration.
func ServeRAGRebuildStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	if rag.GlobalRebuildCoordinator == nil {
		// No coordinator (RAG disabled): report idle rather than an error so the
		// client can treat it as "nothing running" uniformly.
		writeJSON(w, http.StatusOK, rag.RebuildStatus{Status: "idle"})
		return
	}

	writeJSON(w, http.StatusOK, rag.GlobalRebuildCoordinator.GetStatus())
}

// ServeRAGStatus handles GET /api/rag/status — returns RAG availability status and indexing progress.
func ServeRAGStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	// Mode determination: config-based, not data-based.
	// FTS is always enabled when store exists; VectorEnabled controls vector mode.
	// Empty data (e.g. after rebuild) doesn't change mode — indexer will fill data.
	vectorEnabled := model.ConfigInstance.RAG.VectorEnabled

	mode := "none"
	if rag.GlobalStore != nil {
		if vectorEnabled && rag.EmbedderHealthy() {
			mode = "hybrid"
		} else {
			mode = "fts"
		}
	}

	hasFTSData := rag.GlobalStore != nil && rag.GlobalStore.HasFTSData()
	embedderHealthy := rag.EmbedderHealthy()

	// Progress counters — combined queries to reduce round trips
	totalMessages, indexedMessages, err := service.MessageIndexCounts()
	if err != nil {
		slog.Warn("rag: failed to count messages", slog.String("err", err.Error()))
	}
	var embeddedMessages int
	if rag.GlobalStore != nil {
		embeddedMessages, err = rag.GlobalStore.EmbeddedMessageCount()
		if err != nil {
			slog.Warn("rag: failed to count embedded messages", slog.String("err", err.Error()))
		}
	}
	hasVecData := embeddedMessages > 0 && vectorEnabled

	// Per-index disk footprint. Best-effort: dbstat may be unavailable, in
	// which case sizes stay at 0 and the UI simply hides them.
	var ftsBytes, vecBytes int64
	if rag.GlobalStore != nil {
		ftsBytes, vecBytes, err = rag.GlobalStore.IndexDiskUsage()
		if err != nil {
			slog.Warn("rag: failed to compute index disk usage", slog.String("err", err.Error()))
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"available":         hasFTSData || hasVecData,
		"mode":              mode,
		"has_fts_data":      hasFTSData,
		"has_vec_data":      hasVecData,
		"embedder_healthy":  embedderHealthy,
		"total_messages":    totalMessages,
		"indexed_messages":  indexedMessages,
		"embedded_messages": embeddedMessages,
		"fts_size_bytes":    ftsBytes,
		"vec_size_bytes":    vecBytes,
	})
}

// ServeRAGSessionFirstMessage handles GET /api/rag/session-first-message?session_id=<id>
// — lazily returns the earliest message of a session for the session-search
// browse detail view. The browse list intentionally omits message content for
// performance, so the detail preview is fetched on demand. Archived sessions
// are supported. Project isolation: remote requires the project cookie.
func ServeRAGSessionFirstMessage(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" && !middleware.IsAITokenRequest(r) {
		writeLocalizedError(w, r, model.Forbidden(model.ErrProjectNotSet, "NoProjectSelected"))
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	// project_path lets a cross-project search detail view read the first
	// message of a session that belongs to another project (same override
	// contract as DestroySession): only an exact match with the session's own
	// project is accepted, so it cannot widen access.
	if qp := service.NormalizeProjectPath(r.URL.Query().Get("project_path")); qp != "" {
		sessionProject := service.GetSessionProjectPathIncludeArchived(sessionID)
		if sessionProject == "" || sessionProject != qp {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
	} else if projectPath != "" {
		// Verify the session belongs to the authenticated project (skip for
		// AI-token global access). Archived sessions are allowed.
		sessionProject := service.GetSessionProjectPathIncludeArchived(sessionID)
		if sessionProject == "" || sessionProject != projectPath {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
	}

	msg, err := service.GetSessionFirstMessage(sessionID)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "MessageNotFound")
		return
	}

	resp := struct {
		MessageID int64      `json:"message_id"`
		Role      string     `json:"role"`
		Content   string     `json:"content"`
		AgentID   string     `json:"agent_id,omitempty"`
		CreatedAt *time.Time `json:"created_at"`
	}{}
	if msg != nil {
		resp.MessageID = msg.MessageID
		resp.Role = msg.Role
		resp.Content = msg.Content
		resp.AgentID = msg.AgentID
		resp.CreatedAt = &msg.CreatedAt
	}

	writeJSON(w, http.StatusOK, resp)
}

// ServeRAGSessionSearch handles POST /api/rag/session-search — session-aggregated RAG search.
//
// scope narrows or widens the project filter: "project" (default) searches the
// project the cookie points at; "all" drops the project_id predicate so one
// search covers every project (see issue #883). In "all" mode results whose
// project directory no longer exists are dropped — the same rule the overview
// list applies, so a dead project cannot fill the list with unopenable rows.
func ServeRAGSessionSearch(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" && !middleware.IsAITokenRequest(r) {
		writeLocalizedError(w, r, model.Forbidden(model.ErrProjectNotSet, "NoProjectSelected"))
		return
	}

	var req struct {
		Query            string `json:"q"`
		Backend          string `json:"backend"`
		Role             string `json:"role"`
		SessionID        string `json:"session_id"`
		ExcludeSessionID string `json:"exclude_session_id"`
		FromTime         string `json:"from"`
		ToTime           string `json:"to"`
		PreferMode       string `json:"prefer_mode"`
		Archived         string `json:"archived"`
		SortOrder        string `json:"sort"`
		SessionType      string `json:"session_type"`
		Scope            string `json:"scope"`
		Cursor           string `json:"cursor"`
		CursorID         string `json:"cursor_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	// "all" = cross-project: an empty projectPath means "no project filter" to
	// every layer below (resolveSearchProjectID / GetRecentSessions /
	// SearchSessionsByTitle all skip the predicate when it is empty).
	allProjects := strings.EqualFold(strings.TrimSpace(req.Scope), "all")
	if allProjects {
		projectPath = ""
	}

	// Normalize the time-range bounds once: date-only inputs expand to the
	// start/end of the selected day in local time, RFC3339 inputs convert to
	// local, so both line up with the "2006-01-02 15:04:05" text SQLite stores.
	fromTime := normalizeTimeBound(req.FromTime, false)
	toTime := normalizeTimeBound(req.ToTime, true)

	searchLimit := model.ConfigInstance.RAG.SearchLimit
	if searchLimit <= 0 {
		searchLimit = 100
	}

	// Empty query → "browse all" mode: list the project's sessions instead of
	// rejecting the request. Archive filter, type filter, time range, time sort
	// and cursor pagination apply here too. The frontend requests pages of
	// searchLimit rows and scrolls to load more, so there is no hard cap on the
	// number shown.
	if req.Query == "" {
		cursor := normalizeCursorTime(req.Cursor)
		result, err := rag.RecentSessions(r.Context(), projectPath, searchLimit, req.Archived, req.SessionType, req.SortOrder, fromTime, toTime, cursor, req.CursorID)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "RAGSearchFailed")
			return
		}
		if result.Sessions == nil {
			result.Sessions = []rag.SessionSearchResult{}
		}
		if allProjects {
			result.Sessions = dropMissingProjectDirSessions(result.Sessions)
			result.Total = len(result.Sessions)
		}
		attachGroupMembersToSearchResults(result.Sessions)
		attachWorkflowTargetsToSearchResults(result.Sessions)
		writeJSON(w, http.StatusOK, result)
		return
	}

	searchPoolSize := model.ConfigInstance.RAG.SearchPoolSize

	params := rag.SearchParams{
		Query:            req.Query,
		ProjectPath:      projectPath,
		Backend:          req.Backend,
		Role:             req.Role,
		SessionID:        req.SessionID,
		ExcludeSessionID: req.ExcludeSessionID,
		FromTime:         fromTime,
		ToTime:           toTime,
		PreferMode:       req.PreferMode,
		Archived:         req.Archived,
		SortOrder:        req.SortOrder,
		SessionType:      req.SessionType,
	}

	// A nil store means RAG is not configured, not that search is impossible:
	// the title channel is plain SQL and still answers. RAGSessionSearch handles
	// the nil store itself and returns title matches only.
	result, err := rag.RAGSessionSearch(r.Context(), rag.GlobalStore, rag.GlobalEmbedder, params, searchLimit, searchPoolSize)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "RAGSearchFailed")
		return
	}

	if result.Sessions == nil {
		result.Sessions = []rag.SessionSearchResult{}
	}
	if allProjects {
		result.Sessions = dropMissingProjectDirSessions(result.Sessions)
		result.Total = len(result.Sessions)
	}
	attachGroupMembersToSearchResults(result.Sessions)
	attachWorkflowTargetsToSearchResults(result.Sessions)
	writeJSON(w, http.StatusOK, result)
}

// dropMissingProjectDirSessions removes cross-project search hits whose
// project directory no longer exists. A session in a deleted project cannot be
// opened (hotSwitchProject rejects it), so listing it would only produce dead
// results. Sessions with no recorded project path are kept — there is no
// directory to check.
func dropMissingProjectDirSessions(sessions []rag.SessionSearchResult) []rag.SessionSearchResult {
	kept := sessions[:0]
	for _, s := range sessions {
		if s.ProjectPath != "" && !projectDirExists(s.ProjectPath) {
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

// attachGroupMembersToSearchResults batch-loads the group preview and speaker
// roster for group-chat results. GroupMembers (enabled only) drives the stacked
// avatars; GroupSpeakers (disabled members included) resolves a chunk's speaker to
// a name even while that member is disabled. The rag package owns no service
// dependency, so the enrichment lives here. Like the session list's
// attachGroupMembers, a lookup failure is logged and swallowed: this is
// decoration and must not take down a search that otherwise succeeded.
func attachGroupMembersToSearchResults(sessions []rag.SessionSearchResult) {
	groupIDs := make([]string, 0, len(sessions))
	for i := range sessions {
		if service.IsGroupSessionType(sessions[i].SessionType) {
			groupIDs = append(groupIDs, sessions[i].SessionID)
		}
	}
	if len(groupIDs) == 0 {
		return
	}
	if membersByGroup, err := service.GroupMembersForGroups(groupIDs); err != nil {
		slog.Warn("failed to load group members for search results", "error", err)
	} else {
		for i := range sessions {
			if members := membersByGroup[sessions[i].SessionID]; len(members) > 0 {
				sessions[i].GroupMembers = members
			}
		}
	}
	if speakersByGroup, err := service.GroupMemberSpeakersForGroups(groupIDs); err != nil {
		slog.Warn("failed to load group speakers for search results", "error", err)
	} else {
		for i := range sessions {
			if speakers := speakersByGroup[sessions[i].SessionID]; len(speakers) > 0 {
				sessions[i].GroupSpeakers = speakers
			}
		}
	}
}

// attachWorkflowTargetsToSearchResults fills WorkflowTarget on workflow NODE
// session results — the run + node execution that session belongs to. A node
// session is hidden (session_type = workflow_node) and cannot be opened as a
// plain chat, so the drawer needs this to land the user on the run's node view
// instead. Same best-effort shape as the group enrichment above: a lookup
// failure is logged and swallowed.
func attachWorkflowTargetsToSearchResults(sessions []rag.SessionSearchResult) {
	nodeIDs := make([]string, 0, len(sessions))
	for i := range sessions {
		if sessions[i].SessionType == "workflow_node" {
			nodeIDs = append(nodeIDs, sessions[i].SessionID)
		}
	}
	if len(nodeIDs) == 0 {
		return
	}
	targets := service.WorkflowNodeTargets(nodeIDs)
	for i := range sessions {
		if sessions[i].SessionType != "workflow_node" {
			continue
		}
		t, ok := targets[sessions[i].SessionID]
		if !ok {
			continue
		}
		sessions[i].WorkflowTarget = &rag.WorkflowNodeTarget{
			RunSessionID: t.RunSessionID,
			NodeID:       t.NodeID,
			NodeName:     t.NodeName,
			ExecID:       t.ExecID,
			RunArchived:  t.RunArchived,
		}
	}
}
