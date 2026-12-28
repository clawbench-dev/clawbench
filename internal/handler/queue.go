//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/ws"
)

// QueueHandler handles pending message queue operations.
// POST   /api/ai/queue?session_id=xxx  — enqueue a message (unified send endpoint)
// GET    /api/ai/queue?session_id=xxx  — get current queued messages
// PATCH  /api/ai/queue?session_id=xxx  — edit a queued message's text in place
// DELETE /api/ai/queue?session_id=xxx[&queueId=xxx] — cancel a queued message or clear all
//
// The "insert into the running turn" action lives on its own route
// (QueueInjectHandler, registered at /api/ai/queue/inject) so it gets the same
// auth/ownership middleware as the rest of the queue API.
func QueueHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		handleQueueEnqueue(w, r)
	case http.MethodGet:
		handleQueueGet(w, r)
	case http.MethodPatch:
		handleQueueUpdate(w, r)
	case http.MethodDelete:
		handleQueueDelete(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// QueueInjectHandler delivers an already-queued message into the turn that is
// running right now, instead of waiting for the next one. It backs the queued
// bubble's "insert into the current reply" action (shown only for backends that
// can inject — see model.Agent.SupportsMidTurn).
//
// POST /api/ai/queue/inject?session_id=xxx&queueId=xxx
//
// A decline is not an error: the message stays queued and the drain loop will
// still deliver it. The response distinguishes the two so the UI can say
// "couldn't insert" without implying the message was lost.
func QueueInjectHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}
	queueID := r.URL.Query().Get("queueId")
	if queueID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "QueueIdRequired")
		return
	}

	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	inserted, msgID, err := service.InjectQueuedMessage(sessionID, queueID)
	if err != nil {
		// The claim succeeded but the row could not be restored to the queue, so
		// it is now invisible to the drain loop. Do NOT claim "queued" here —
		// that would tell the user their message is safe when it is stranded.
		// Tell them to resend instead.
		slog.Error("queue: inject left the message stranded",
			slog.String("session", sessionID),
			slog.String("queue_id", queueID),
			slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueInjectStranded")
		return
	}
	if !inserted {
		// Benign decline: the message is still queued (or was already drained by
		// its own turn). Nothing was lost. 409 rather than 500 — the request was
		// well-formed, the session simply was not in an injectable state.
		writeJSON(w, http.StatusConflict, map[string]any{
			"inserted": false,
			"queued":   true,
		})
		return
	}

	// Tell clients the entry is no longer waiting in the queue. This is NOT
	// queue_drain: a drain means "this message starts its OWN turn" and makes
	// clients open a new assistant placeholder. An inserted message joins the
	// turn already running, so clients must only drop it from the queue panel
	// and leave the current reply alone (the steer boundary handles the split).
	//
	// No content/files: the message's own user_message event is emitted by
	// InjectQueuedMessage (it is a real chat_history row now), so emitting them
	// here too would duplicate the bubble. No SenderClientID: the message may
	// have been queued by another device, so the acting device must update too.
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type: "queue_inject",
		QueueEvent: &ai.QueueEventData{
			SessionID: sessionID,
			QueueID:   queueID,
			MessageID: msgID,
		},
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"inserted": true,
		"msgId":    msgID,
	})
}

// QueueInterruptHandler stops the turn that is running right now so the next
// queued message can run, WITHOUT ending the session or dropping the queue.
// It backs the queued bubble's "interrupt and send" action (shown for backends
// that cannot inject into a running turn — see model.Agent.SupportsMidTurn).
//
// POST /api/ai/queue/interrupt?session_id=xxx&queueId=xxx
//
// Semantics: "stop the current reply; the queue continues in order." It does
// NOT change the manual send order. queueId is a freshness check: it must
// still be a queued message, so a stale click on an already-drained bubble
// cannot silently kill an unrelated turn.
//
// Unlike POST /api/ai/chat/cancel this is NOT a user cancel: it keeps the
// queue, does not mark the session stopped, and does not stamp the interrupted
// reply as "cancelled".
func QueueInterruptHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}
	queueID := r.URL.Query().Get("queueId")
	if queueID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "QueueIdRequired")
		return
	}

	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	// Capture the turn before the lookup. A concurrent drain can replace it
	// while we check that the requested entry still belongs to the user queue.
	turnID, running := service.CurrentTurnID(sessionID)
	_, found, err := service.GetQueuedMessage(sessionID, queueID)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueReadFailed")
		return
	}
	if !found || (service.QueuePaused != nil && service.QueuePaused(sessionID)) {
		writeJSON(w, http.StatusConflict, map[string]any{"interrupted": false, "reason": "not_queued"})
		return
	}

	if !running || !service.InterruptSessionTurnIfCurrent(sessionID, turnID) {
		// The turn was replaced (or consumed) between the read and the act. Same
		// outcome as idle: nothing of the user's was stopped, and the queue runs.
		writeJSON(w, http.StatusOK, map[string]any{"interrupted": false, "reason": "idle"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"interrupted": true})
}

// QueueMergeHandler collapses the user-visible queue into one message. It
// backs the expanded queue panel's "merge" action, which is offered only when
// more than one message is waiting.
//
// POST /api/ai/queue/merge?session_id=xxx
//
// The merge is ATOMIC: the service deletes the old rows and inserts the merged
// one in a single transaction, so a failure cannot duplicate or lose a message
// (doing it as "insert then delete N" from the client would). A session with
// fewer than two queued messages has nothing to merge and is reported as a 409
// decline rather than an error.
func QueueMergeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	merged, oldQueueIDs, ok, err := service.MergeQueuedMessages(sessionID, "")
	if err != nil {
		slog.Error("queue: merge failed",
			slog.String("session", sessionID),
			slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueMergeFailed")
		return
	}
	if !ok {
		// Fewer than two queued messages: nothing to merge. A decline, not an
		// error — the UI only offers the action when 2+ are present, so this is
		// a race (a drain emptied the queue between render and click).
		writeJSON(w, http.StatusConflict, map[string]any{"merged": false, "reason": "not_enough"})
		return
	}

	// Tell clients the old entries are gone. queue_cancel removes them from the
	// queue panel on every device; the merged entry then arrives as queue_added.
	// Two events rather than one keeps the existing client handling untouched.
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type: "queue_cancel",
		QueueEvent: &ai.QueueEventData{
			SessionID: sessionID,
			QueueIDs:  oldQueueIDs,
		},
	})
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type: "queue_added",
		QueueAdded: &ai.QueueAddedData{
			QueueID: merged.QueueID,
			Text:    merged.Content,
			Files:   merged.Files,
		},
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"merged":        true,
		"queueId":       merged.QueueID,
		liveNoteTextKey: merged.Content,
		"files":         merged.Files,
	})
}

// QueueReorderHandler applies a new manual order to a session's queue. It backs
// the queue panel's drag-to-reorder.
//
// POST /api/ai/queue/reorder?session_id=xxx
//
// Body: {"queueIds": ["q-…", "q-…"]} — the whole user-visible queue in its new order.
//
// A stale list (another device enqueued, or a message was drained between the
// drag and the drop) is refused with 409 rather than partially applied: writing
// half an order would silently pin the wrong message to the next turn. The
// client answers by re-reading the queue, which is the only state it can trust.
func QueueReorderHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	var req struct {
		QueueIDs []string `json:"queueIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if len(req.QueueIDs) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	err := service.ReorderQueuedMessages(sessionID, req.QueueIDs)
	if errors.Is(err, service.ErrQueueOrderMismatch) {
		// Benign: the queue moved under the client. 409 so the client refreshes
		// instead of showing an order the server never accepted.
		writeJSON(w, http.StatusConflict, map[string]any{"reordered": false, "reason": "stale"})
		return
	}
	if err != nil {
		slog.Error("queue: reorder failed",
			slog.String("session", sessionID),
			slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueReorderFailed")
		return
	}

	// No wake here on purpose. A reorder adds no work: whichever consumer picks
	// the queue next (the live runner at its turn boundary, or the reaper after
	// a restart) reads the new order when it claims. And if a drain claimed the
	// old head between the drag and this request, the set comparison above fails
	// with 409 and the client rolls back — so "the message I dragged to the top
	// still went second" cannot happen silently.

	// The acting device already shows the new order (it dragged it), so this
	// event only matters for the others. No SenderClientID: applying the same
	// order twice is a no-op.
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type: "queue_reordered",
		QueueReordered: &ai.QueueReorderedData{
			SessionID: sessionID,
			QueueIDs:  req.QueueIDs,
		},
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"reordered": true,
		"queueIds":  req.QueueIDs,
	})
}

func handleQueueEnqueue(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	// Verify the session belongs to the requesting project (ISS-180)
	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	enqueueOwnedSession(w, r, projectPath, sessionID)
}

// AIChat can resolve an explicit project for a cross-project reply. Keep the
// verified project and session together when validating its attachments.
func enqueueOwnedSession(w http.ResponseWriter, r *http.Request, projectPath, sessionID string) {
	// 工作流运行会话不接受排队消息（同 /api/ai/chat：时间线由引擎写，答案走
	// workflow-runs 的 answer 接口）。
	if rejectWorkflowRunSession(w, r, sessionID) {
		return
	}
	// Verify the session exists and resolve its backend/agent.
	info := service.GetSessionFullInfo(sessionID)
	if info == nil {
		writeLocalizedError(w, r, model.NotFound(nil, "SessionNotFound"))
		return
	}
	if info.ProjectPath != projectPath {
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return
	}

	var req struct {
		Message   string            `json:"message"`
		QueueID   string            `json:"queueId"`
		FilePaths []string          `json:"filePaths"`
		Files     []model.FileEntry `json:"files"`
		AgentID   string            `json:"agentId"`
		ModelID   string            `json:"modelId"`
		ClientID  string            `json:"clientId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	if req.Message == "" && len(req.Files) == 0 && len(req.FilePaths) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MessageOrFilesRequired")
		return
	}

	if !validateQueueAgentOverride(w, r, req.AgentID, projectPath) {
		return
	}

	// Validate file paths: reject traversal outside the project and resolve to
	// absolute paths with isDir from os.Stat, matching the POST /api/ai/chat
	// path. Without this the unified endpoint would persist raw (possibly
	// malicious) paths (R3).
	validatedFiles, ok := validateQueueFiles(w, r, projectPath, req.FilePaths, req.Files)
	if !ok {
		return
	}

	if !validateMemberEnqueue(w, r, sessionID, info.AgentID, req.AgentID) {
		return
	}

	// Group-chat delegation (decision #45/#76): a message to a group must be
	// driven by the group orchestrator, not run as a host-only single-agent
	// turn. Without this branch the host answers alone, its reply lands on the
	// group timeline unattributed, and the other members never participate —
	// the exact degradation decision #76 fixed for the IM path. EnqueueGroupMessage
	// is the shared group entry: it queues when a group turn is running and
	// launches the group drain loop when the group is idle, so the queueing
	// semantics match the chat endpoint.
	if service.IsGroupSession(sessionID) {
		started, err := service.EnqueueGroupMessage(sessionID, req.Message, validatedFiles, req.QueueID)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "EnqueueFailed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "started": started})
		return
	}

	// Persist the message + start execution or signal the running drain loop.
	// EnqueueAndMaybeStart emits the announcement itself: user_message when the
	// session was idle (the message is a real chat_history row now) or
	// queue_added when a runner is live. Centralizing it there keeps this
	// handler and the /api/ai/chat busy path from drifting.
	//
	// AgentID resolution (empty request → session's agent → default) is shared
	// with every other turn entry point; see service.ResolveAgentID. A pure-ACP
	// session enqueued without an explicit agentId must inherit the session's
	// agent, or backend creation would fall back to the CLI factory and fail
	// with "unsupported backend type".
	started, _, err := service.EnqueueAndMaybeStart(service.EnqueueStartConfig{
		SessionID:      sessionID,
		ProjectPath:    info.ProjectPath,
		BackendName:    info.Backend,
		AgentID:        service.ResolveAgentID(sessionID, req.AgentID),
		Message:        req.Message,
		Files:          validatedFiles,
		QueueID:        req.QueueID,
		ModelID:        req.ModelID,
		SenderClientID: req.ClientID,
	})
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "EnqueueFailed")
		return
	}

	if r.URL.Path == "/api/ai/chat" && !started {
		writeJSON(w, http.StatusOK, map[string]any{"running": true, "queued": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"started": started,
	})
}

func validateMemberEnqueue(w http.ResponseWriter, r *http.Request, sessionID, assigned, requested string) bool {
	if !service.IsDelegateMemberSession(sessionID) {
		return true
	}
	if service.QueuePaused != nil && service.QueuePaused(sessionID) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "DelegateUnavailable")
		return false
	}
	if requested != "" && requested != assigned {
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return false
	}
	return true
}

// validateQueueAgentOverride rejects an explicit agentId that the caller may not
// use, writing the response itself. Extracted so the enqueue handler's own
// branch count stays readable.
//
// Two checks, in this order:
//   - ISS-246: an unknown id would silently fall back to the CLI backend and run
//     with the wrong agent/config. Empty keeps the existing default behavior.
//   - disabled / project scope: the same rules every creation entry enforces.
//     Queueing is a send path — it starts a turn as soon as the session is idle,
//     so leaving it ungated made both switches bypassable from any open session.
func validateQueueAgentOverride(w http.ResponseWriter, r *http.Request, agentID, projectPath string) bool {
	if agentID == "" {
		return true
	}
	if _, _, _, agentOK := resolveAgentConfig(agentID); !agentOK {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentID")
		return false
	}
	if msgKey := explicitAgentRejection(agentID, projectPath); msgKey != "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, msgKey)
		return false
	}
	return true
}

// validateQueueFiles validates and resolves attached file paths for the queue
// endpoint, mirroring the POST /api/ai/chat handler's checks: every path must
// stay within the configured roots (path traversal → 403) and exist (missing →
// 404). Paths may be project-relative or absolute (see resolveAttachmentPath).
// Returns the validated file entries (absolute paths, isDir from os.Stat) and
// ok=false when an error response has been written.
func validateQueueFiles(w http.ResponseWriter, r *http.Request, projectPath string, filePaths []string, fileEntries []model.FileEntry) ([]model.FileEntry, bool) {
	basePath, _ := filepath.Abs(projectPath)

	// filePaths (legacy raw paths) → validated entries.
	validated := make([]model.FileEntry, 0, len(filePaths)+len(fileEntries))
	for _, fp := range filePaths {
		fAbsPath, ok := resolveAttachmentPath(w, r, basePath, fp)
		if !ok {
			return nil, false
		}
		info, statErr := os.Stat(fAbsPath)
		kind := attachmentKind(virtualScope(basePath, fp), fAbsPath, infoIfNoErr(info, statErr))
		if kind == kindNone {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFound", map[string]any{i18nParamPath: fp})
			return nil, false
		}
		validated = append(validated, model.FileEntry{Path: fAbsPath, IsDir: kind == entryTypeDir})
	}

	// files (structured entries with optional line ranges) → validated entries.
	for _, fEntry := range fileEntries {
		// Item entries carry a title, text and pictures — no path at all, so
		// resolving one would 404 the whole enqueue.
		if fEntry.IsItem() {
			entry, ok := validatedItemEntry(w, r, basePath, fEntry)
			if !ok {
				return nil, false
			}
			validated = append(validated, entry)
			continue
		}
		// Quote entries carry text, not a path. Their Path is a label and may
		// be empty, so resolving it would 404 the whole enqueue.
		if fEntry.IsQuote() {
			validated = append(validated, validatedQuoteEntry(fEntry))
			continue
		}
		// URL entries carry an external address, not a local path. Resolving one
		// as a path would 404 ("File not found: owner/repo#123") and drop the
		// attachment — which is what happened before the chat endpoint's URL
		// handling was mirrored here.
		if fEntry.IsURL() {
			entry, ok := validatedURLEntry(w, r, fEntry)
			if !ok {
				return nil, false
			}
			validated = append(validated, entry)
			continue
		}
		fAbsPath, ok := resolveAttachmentPath(w, r, basePath, fEntry.Path)
		if !ok {
			return nil, false
		}
		info, statErr := os.Stat(fAbsPath)
		kind := attachmentKind(virtualScope(basePath, fEntry.Path), fAbsPath, infoIfNoErr(info, statErr))
		if kind == kindNone {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFound", map[string]any{i18nParamPath: fEntry.Path})
			return nil, false
		}
		validated = append(validated, model.FileEntry{
			Path:      fAbsPath,
			IsDir:     kind == entryTypeDir,
			StartLine: fEntry.StartLine,
			EndLine:   fEntry.EndLine,
		})
	}
	// Deduplicate across BOTH channels before persisting.
	//
	// The frontend sends a fresh upload through `filePaths` (its legacy channel)
	// AND `files` (the structured channel) — buildSendChannels puts whole files
	// in the former and every entry in the latter — so the concatenation above
	// stores the same attachment twice per send. The direct-send path already
	// cross-dedupes (internal/handler/chat.go passes the filePaths set into
	// ClassifyAttachments); this endpoint had no equivalent, so a queued message
	// accumulated one extra copy per enqueue and the user bubble rendered the
	// same image N times.
	//
	// Identity (not path) is the key: distinct line ranges of one path are
	// genuinely different attachments and must both survive.
	return model.DedupeFileEntries(validated), true
}

func handleQueueGet(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	msgs, err := service.GetQueuedMessages(sessionID)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueReadFailed")
		return
	}
	if msgs == nil {
		msgs = []model.QueuedMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"queue": msgs,
	})
}

// handleQueueUpdate rewrites a still-queued message in place: its text and,
// optionally, its attachments.
//
// PATCH /api/ai/queue?session_id=xxx
// Body: {"queueId": "...", "message": "...", "files": [...]}
//
// In-place editing (rather than "recall into the input box and resend") is the
// point: a queued message can wait many minutes, and re-queuing would send the
// edited copy to the BACK of the queue, costing the user exactly the wait they
// were trying to avoid. The row's DB id — which is the queue order — is never
// touched.
//
// `files` is a FULL REPLACEMENT list: the client sends every attachment the
// message should end up with. Omitting the key leaves the stored attachments
// untouched (text-only edit), which is why an absent field and an empty array
// must stay distinguishable — `[]` means "remove them all". Every path goes
// through the same validation as enqueue (validateQueueFiles): a path outside
// the project or one that no longer exists is rejected rather than persisted.
func handleQueueUpdate(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	var req struct {
		QueueID string            `json:"queueId"`
		Message string            `json:"message"`
		Files   []model.FileEntry `json:"files"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatBodySize)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	queueID := strings.TrimSpace(req.QueueID)
	if queueID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "QueueIdRequired")
		return
	}

	// Trimmed: a whitespace-only body is not a message. Empty is still allowed
	// when the entry keeps attachments — that combination is sendable.
	content := strings.TrimSpace(req.Message)

	// nil vs [] is the "leave attachments alone" vs "remove them all" signal, so
	// it is captured before validation normalises the slice.
	files, filesProvided, ok := queueUpdateFiles(w, r, projectPath, req.Files)
	if !ok {
		return
	}

	// Reject an edit that would leave nothing to send: such a row would drain
	// into an empty turn. Only the text-only path needs a read (the effective
	// attachments are then whatever is stored); with files supplied the outcome
	// is known from the request. A row claimed between this read and the update
	// is reported as not-found below, so the pre-check can only be stale, never
	// wrong.
	if content == "" {
		effective := files
		if !filesProvided {
			current, found, gErr := service.GetQueuedMessage(sessionID, queueID)
			if gErr != nil {
				writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueUpdateFailed")
				return
			}
			if !found {
				writeLocalizedErrorf(w, r, http.StatusConflict, "QueueAlreadyDrained")
				return
			}
			effective = current.Files
		}
		if len(effective) == 0 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "MessageOrFilesRequired")
			return
		}
	}

	updated, found, err := service.UpdateQueuedMessage(sessionID, queueID, content, files)
	if err != nil {
		slog.Error("queue: update failed",
			slog.String("session", sessionID),
			slog.String("queue_id", queueID),
			slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueUpdateFailed")
		return
	}
	if !found {
		// The drain loop claimed the row: the message is already a real turn with
		// the OLD text. Deliberately NOT a 200 — the caller must be able to tell
		// "saved" from "too late" with a single status check.
		writeLocalizedErrorf(w, r, http.StatusConflict, "QueueAlreadyDrained")
		return
	}

	// queue_added is an UPSERT on the client (addQueued replaces by queueId), so
	// the same event the enqueue path emits converges every device — including
	// the editing one, which does not update optimistically. No SenderClientID:
	// the editor must receive its own echo, otherwise its panel would keep
	// showing the old text until the next reload.
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type: "queue_added",
		QueueAdded: &ai.QueueAddedData{
			QueueID: updated.QueueID,
			Text:    updated.Text,
			Files:   updated.Files,
		},
	})

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queue": updated})
}

// queueUpdateFiles validates an optional replacement attachment list for
// PATCH /api/ai/queue.
//
// provided=false means the request omitted the key, so the stored attachments
// must be kept. An explicit empty array is provided=true with an empty (non-nil)
// result, which the service reads as "remove them all" — the two intents must
// stay distinguishable, or a text-only edit would wipe the user's images.
//
// Writes the error response itself and reports ok=false when the request is
// rejected (path outside the project, missing file, …).
func queueUpdateFiles(
	w http.ResponseWriter,
	r *http.Request,
	projectPath string,
	entries []model.FileEntry,
) (files []model.FileEntry, provided bool, ok bool) {
	if entries == nil {
		return nil, false, true
	}
	validated, valid := validateQueueFiles(w, r, projectPath, nil, entries)
	if !valid {
		return nil, true, false
	}
	if validated == nil {
		// validateQueueFiles dedupes, and an empty input can come back as nil —
		// which would degrade into the "keep the attachments" sentinel.
		validated = []model.FileEntry{}
	}
	return validated, true, true
}

func handleQueueDelete(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}

	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	// Cancel by queueId (preferred).
	queueID := r.URL.Query().Get("queueId")
	if queueID != "" {
		removed, err := service.CancelUserQueuedMessage(sessionID, queueID)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueDeleteFailed")
			return
		}
		if !removed {
			writeLocalizedErrorf(w, r, http.StatusConflict, "QueueAlreadyDrained")
			return
		}
		// Emit queue_cancel so other subscribed devices remove their pending
		// /_remote bubble for this message immediately (the row is deleted —
		// without the event they would keep a stale bubble until the next
		// loadHistory).
		ws.EmitToSession(sessionID, ai.StreamEvent{
			Type: "queue_cancel",
			QueueEvent: &ai.QueueEventData{
				SessionID: sessionID,
				QueueIDs:  []string{queueID},
			},
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	// Legacy index-based delete — no longer supported (queued messages are
	// identified by queueId; index is ambiguous under concurrent drains).
	indexStr := r.URL.Query().Get("index")
	if indexStr != "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidQueueDelete")
		return
	}

	queueIDs, err := service.ClearUserQueue(sessionID)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "QueueClearFailed")
		return
	}
	// Emit queue_cancel unconditionally (even with empty queueIDs) so every
	// clear path — including archive/destroy of a session with no queued
	// messages — reaches other devices; a cross-device _remote bubble must not
	// linger until the next loadHistory. The frontend treats an empty queueIds
	// array as a no-op.
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type: "queue_cancel",
		QueueEvent: &ai.QueueEventData{
			SessionID: sessionID,
			QueueIDs:  queueIDs,
		},
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
