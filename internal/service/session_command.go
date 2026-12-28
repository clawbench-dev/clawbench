package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"clawbench/internal/textutil"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/ws"
)

// DingTalkSessionInfo carries session metadata for the DingTalk session command feature.
type DingTalkSessionInfo struct {
	ID          string
	Title       string
	ProjectPath string
	Backend     string
	AgentID     string
	Model       string
}

// FindSessionsByPrefix finds non-archived chat sessions whose ID starts with the given prefix.
// Case-insensitive matching.
func FindSessionsByPrefix(prefix string) ([]DingTalkSessionInfo, error) {
	if !store.ReadDBReady() {
		return nil, fmt.Errorf("database not initialized")
	}
	rows, err := store.ReadDB().QueryContext(
		context.Background(),
		`SELECT s.id, s.title, COALESCE(p.path, ''), s.backend, s.agent_id, s.model
		   FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE LOWER(s.id) LIKE LOWER(?) AND s.archived = 0 AND s.session_type IN (`+store.VisibleSessionTypeInClause+`)
		  ORDER BY s.updated_at DESC
		  LIMIT 10`,
		prefix+"%",
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanDingTalkSessionInfos(rows), nil
}

// ListRecentSessions returns the most recently updated non-archived chat sessions.
func ListRecentSessions(limit int) ([]DingTalkSessionInfo, error) {
	if !store.ReadDBReady() {
		return nil, fmt.Errorf("database not initialized")
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := store.ReadDB().QueryContext(
		context.Background(),
		`SELECT s.id, s.title, COALESCE(p.path, ''), s.backend, s.agent_id, s.model
		   FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.archived = 0 AND s.session_type IN (`+store.VisibleSessionTypeInClause+`)
		  ORDER BY s.updated_at DESC
		  LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanDingTalkSessionInfos(rows), nil
}

// FindRunningSessionsByPrefix finds currently-running sessions whose ID starts with the given prefix.
// Case-insensitive matching.
func FindRunningSessionsByPrefix(prefix string) ([]DingTalkSessionInfo, error) {
	if !store.ReadDBReady() {
		return nil, fmt.Errorf("database not initialized")
	}
	runningIDs := GetRunningSessionIDs()
	if len(runningIDs) == 0 {
		return nil, nil
	}

	lowerPrefix := strings.ToLower(prefix)
	var matchingIDs []string
	for _, id := range runningIDs {
		if len(id) >= len(lowerPrefix) && strings.ToLower(id[:len(lowerPrefix)]) == lowerPrefix {
			matchingIDs = append(matchingIDs, id)
		}
	}
	if len(matchingIDs) == 0 {
		return nil, nil
	}

	var sb strings.Builder
	args := make([]any, len(matchingIDs))
	for i, id := range matchingIDs {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte('?')
		args[i] = id
	}

	rows, err := store.ReadDB().QueryContext(
		context.Background(),
		fmt.Sprintf(
			`SELECT s.id, s.title, COALESCE(p.path, ''), s.backend, s.agent_id, s.model
			   FROM chat_sessions s
			   LEFT JOIN projects p ON p.id = s.project_id
			  WHERE s.id IN (%s) AND s.archived = 0`,
			sb.String(),
		),
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanDingTalkSessionInfos(rows), nil
}

func scanDingTalkSessionInfos(rows *sql.Rows) []DingTalkSessionInfo {
	var results []DingTalkSessionInfo
	for rows.Next() {
		var info DingTalkSessionInfo
		if err := rows.Scan(&info.ID, &info.Title, &info.ProjectPath, &info.Backend, &info.AgentID, &info.Model); err != nil {
			slog.Warn("scanDingTalkSessionInfos: skipping row", "error", err)
			continue
		}
		results = append(results, info)
	}
	return results
}

// EnqueueCardAnswerMessage delivers an answer to the model's ask card (the
// card's "message" channel): the answer becomes an ordinary user message
// through the same send entry a typed message uses, so it starts a turn when
// the session is idle and queues when one is running. A group session goes
// through its orchestrator, exactly like POST /api/ai/queue.
//
// The wording is assembled by internal/cardtext from the card's questions and
// the validated answer batch.
func EnqueueCardAnswerMessage(sessionID, content string) error {
	if strings.TrimSpace(content) == "" || sessionID == "" {
		return nil
	}
	info := store.GetSessionFullInfo(sessionID)
	if info == nil {
		return fmt.Errorf("session %s not found", sessionID)
	}
	if IsGroupSession(sessionID) {
		_, err := EnqueueGroupMessage(sessionID, content, nil, "")
		return err
	}
	// 工作流节点会话：答案必须喂回工作流引擎那一轮，而不是另起普通对话。
	if WorkflowCardAnswerHook != nil && WorkflowCardAnswerHook(sessionID, content) {
		return nil
	}
	_, _, err := EnqueueAndMaybeStart(EnqueueStartConfig{
		SessionID:   sessionID,
		ProjectPath: info.ProjectPath,
		BackendName: info.Backend,
		AgentID:     ResolveAgentID(sessionID, ""),
		Message:     content,
	})
	return err
}

// SendMessageToSessionFromDingTalk sends a message to a non-running session from DingTalk.
func SendMessageToSessionFromDingTalk(sessionID, message string, files []model.FileEntry) error {
	return sendMessageToSessionFromPush(sessionID, message, files)
}

// SendMessageToSessionFromFeishu sends a message to a non-running session from Feishu.
func SendMessageToSessionFromFeishu(sessionID, message string, files []model.FileEntry) error {
	return sendMessageToSessionFromPush(sessionID, message, files)
}

// SendMessageToSessionFromWeChat sends a message to a non-running session from WeChat.
func SendMessageToSessionFromWeChat(sessionID, message string, files []model.FileEntry) error {
	return sendMessageToSessionFromPush(sessionID, message, files)
}

// GetSessionInfoForPush returns session metadata for a push backend, or an
// error when the session does not exist (or is archived).
//
// Push backends need ProjectPath to place a downloaded IM attachment in the
// session's own .clawbench/uploads/ directory.
func GetSessionInfoForPush(sessionID string) (DingTalkSessionInfo, error) {
	info := store.GetSessionFullInfo(sessionID)
	if info == nil {
		return DingTalkSessionInfo{}, fmt.Errorf("session %s not found", sessionID)
	}
	return DingTalkSessionInfo{
		ID:          sessionID,
		Title:       info.Title,
		ProjectPath: info.ProjectPath,
		Backend:     info.Backend,
		AgentID:     info.AgentID,
		Model:       info.Model,
	}, nil
}

// sendMessageToSessionFromPush is the shared implementation for sending a message
// to a non-running session from any push backend (DingTalk, Feishu, etc.).
//
// files are the message's attachments, already written to disk by the caller.
// An empty message with files is valid: a bare file sent from IM carries no
// text, and the execution engine injects the attachment path into the prompt.
func sendMessageToSessionFromPush(sessionID, message string, files []model.FileEntry) error {
	info := store.GetSessionFullInfo(sessionID)
	if info == nil {
		return fmt.Errorf("session %s not found", sessionID)
	}

	// Mint a queue id for the message. An IM backend has no queue id of its
	// own, and the id is the queue entity's identity (cancel/inject address it)
	// as well as the token the sender-side dedup uses on queue_added.
	queueID := newPushQueueID()

	// Group-chat delegation: a message to a group session is driven by the group
	// orchestrator (host routes, members speak) rather than a single-agent turn,
	// which would otherwise run the host agent alone and pollute the group
	// timeline.
	//
	// It goes through the SAME enqueue entry point as single chat (decision
	// #45): while a group turn is running the message must be QUEUED, not run as
	// a second concurrent orchestrator. EnqueueAndMaybeStart claims or queues,
	// materializes the row, and launches the group drain loop when it starts one.
	// It runs the launch in a goroutine because the IM callback is synchronous
	// and a group turn is potentially multi-minute; blocking it would stall the
	// bot stream. Attachments are supported (decision #65).
	if GetSessionType(sessionID) == groupSessionType {
		_, err := EnqueueGroupMessage(sessionID, message, files, queueID)
		return err
	}

	// Persist the message + start execution or signal the running drain loop.
	// EnqueueAndMaybeStart handles the B2 drain-loop exit race internally and
	// emits the appropriate announcement (user_message when idle, queue_added
	// when a runner is live).
	_, _, err := EnqueueAndMaybeStart(EnqueueStartConfig{
		SessionID:   sessionID,
		ProjectPath: info.ProjectPath,
		BackendName: info.Backend,
		AgentID:     info.AgentID,
		Message:     message,
		Files:       files,
		QueueID:     queueID,
	})
	return err
}

// newPushQueueID mints a queue id for a caller that has no client-supplied one:
// an IM backend, or EnqueueGroupMessage (the shared group entry used by both the
// IM path and POST /api/ai/queue). The web client always sends its own queueId,
// so this is only the fallback.
//
// The format mirrors NewQueueID so ids from both paths look alike; uniqueness
// comes from the timestamp plus a monotonic counter, not from randomness, so a
// burst of messages cannot collide on a coarse clock.
func newPushQueueID() string {
	return fmt.Sprintf("q-%s-%d", time.Now().Format("20060102150405"), pushQueueSeq.Add(1))
}

// pushQueueSeq disambiguates push queue ids minted within the same second.
var pushQueueSeq atomic.Int64

// LaunchConfig configures a session execution launched from non-HTTP contexts.
type LaunchConfig struct {
	memberMode, memberInstructions string
	memberWorkspace                string
	SessionID                      string
	ProjectPath                    string
	BackendName                    string
	AgentID                        string
	Message                        string
	// Files are the message's attachments. They MUST be carried here: this
	// engine builds its own prompt (executeStreamRunShared) and does not go
	// through the handler's prompt builder, so omitting them silently drops
	// every attachment — the URL of a quoted issue/PR and ordinary files alike.
	Files []model.FileEntry

	// MessageID is the chat_history row of Message, already materialized when
	// this launch was prepared. The self-hosted backend replays its history from
	// chat_history, so it needs this row to know where the reply begins —
	// otherwise the question being answered is replayed as context too and the
	// model reads it twice. 0 means "not known": such a turn still runs, it just
	// falls back to the newest row (see LastChatMessageID).
	MessageID int64

	// RunCtx is the execution context returned by TryClaimSessionRun. It must be
	// passed through so the execution is both the one the claim created and the
	// one a cancel reaches. Nil falls back to a registry lookup (see
	// LaunchSessionExecution).
	RunCtx context.Context

	// QueueID identifies the queued row this launch belongs to. Empty for
	// launchers that never enqueue (restart resume, reaper). It is echoed on
	// OnTurnDone so a caller that posted a specific message can tell its own
	// turn apart from the rest of the session's queue.
	QueueID string

	// OnTurnStart, when set, is called as soon as this launch's message has been
	// claimed out of the queue and its turn is about to run. A waiter uses it to
	// tell "my message is running" (cancel the session's turn) apart from "my
	// message is still queued" (remove the row).
	OnTurnStart func(queueID string)

	// OnTurnDone, when set, is called once the turn for this launch's message
	// has finished, with that message's queue id, the chat_history user row id
	// and the turn's outcome. It is the only completion signal a caller outside
	// the drain loop gets, so a producer that must know "did MY message finish,
	// and how" (scheduled in-chat runs) can wait on it without polling.
	//
	// It is called for the FIRST turn too (the one launched directly, which
	// never passes through the queue), so every launcher sees exactly one call
	// per message. It must not block: it runs on the execution goroutine.
	OnTurnDone func(queueID string, msgID int64, res DrainResult)

	// ExecutionID is the task execution this message belongs to (0 for a message
	// the user typed). The turn reports it to the executor, which pins the reply
	// to that execution — the only way a run's history can name its own reply
	// when several runs share one conversation.
	ExecutionID int64
}

// launchSessionExecution is an indirection over LaunchSessionExecution so tests
// can assert the enqueue path's resolved LaunchConfig (notably AgentID) without
// starting a real AI backend. Mirrors launchConsumerExecution in queue_reaper.go.
var launchSessionExecution = LaunchSessionExecution

// SetLaunchSessionExecutionForTest swaps the enqueue-launch seam and returns the
// previous one, so tests (including those in the external handler package) can
// assert what EnqueueAndMaybeStart hands to the executor — e.g. that an omitted
// agentId was resolved to the session's agent. Pass nil to restore the default.
func SetLaunchSessionExecutionForTest(fn func(LaunchConfig)) func(LaunchConfig) {
	prev := launchSessionExecution
	if fn == nil {
		launchSessionExecution = LaunchSessionExecution
	} else {
		launchSessionExecution = fn
	}
	return prev
}

// LaunchSessionExecution starts the AI execution goroutine for a session.
// The caller must have already persisted the user message and called TrySetSessionRunning.
func LaunchSessionExecution(cfg LaunchConfig) {
	sessionID := cfg.SessionID
	// The execution context is the one the claim returned (see
	// TryClaimSessionRun). It is passed in rather than looked up here on purpose:
	// a cancel landing between the claim and this call removes the registry
	// entry, and a lookup would then find nothing — after the caller had already
	// consumed the message row, which the reaper cannot recover (it only scans
	// rows still queued).
	ctx := cfg.RunCtx
	if ctx == nil {
		// Defensive: a caller that bypassed TryClaimSessionRun. Fall back to the
		// registry so behavior is unchanged for such callers, and warn because
		// it re-opens the window this field exists to close.
		ctx = runnerContext(sessionID)
	}
	if ctx == nil {
		slog.Warn("launch: no execution context for session, nothing to run",
			slog.String("session", sessionID))
		return
	}
	cfg.RunCtx = ctx

	// Counted BEFORE the goroutine is created, not on its first line: the run
	// is in flight from the moment it is launched, and a goroutine that has
	// been created but not yet scheduled is invisible to anything that asks
	// "is a turn running right now". A test fixture that restored the global
	// handles in that window got a nil-pointer panic from this goroutine while
	// the counter still read zero.
	//
	// It must also be counted here and not only at the runTurn call inside
	// executeStreamRunShared: building the chat request READS the DB
	// (BuildChatRequest → SessionHasAssistant → GetAssistantMessageCount)
	// before any turn exists.
	sessionRunDone := beginTurn()

	go func() {
		// Registered BEFORE the panic net on purpose (defers are LIFO): the
		// handler's recover branch writes to the DB (FinalizeStreamingMessage),
		// so the count must come down AFTER it, not before. Same order as the
		// interactive goroutine in internal/handler/chat.go.
		defer sessionRunDone()

		// Keep the claim through panic cleanup, which can finalize a row.
		defer FinishClaimedSessionRun(ctx, sessionID)
		defer handleSessionPanic(cfg, sessionID)
		defer handleACPCleanup(sessionID, cfg.AgentID)

		markDoneAndSendFinal := func(event ai.StreamEvent) {
			defer ConcludeSessionRun(ctx, sessionID)() // no event — we emit directly
			emitDrainEvent(sessionID, event)
			// DingTalk/Feishu push — EmitSessionEvent is skipped above, so push
			// must be triggered here for normal completion.
			// Skip for cancelled: CancelSession already calls EmitSessionEvent("cancelled")
			// which handles push. Skip for error: no meaningful push content.
			if event.Type == eventTypeDone {
				// Only the first terminal state may push + broadcast "completed".
				// If a concurrent CancelSession already claimed the terminal guard
				// (broadcasting "cancelled"), EmitSessionPushNotification returns
				// false and we must NOT also broadcast "completed" — otherwise
				// clients see cancelled followed by a contradictory completed.
				if !EmitSessionPushNotification(sessionID, statusCompleted) {
					return
				}
				// Global WS broadcast so all clients (even ones that missed the
				// stream "done") clear the session's running flag.
				emitSessionEvent(sessionID, statusCompleted, false, false, true)
			}
		}

		if cfg.OnTurnStart != nil {
			cfg.OnTurnStart(cfg.QueueID)
		}
		result := executeStreamRunShared(ctx, cfg)
		// The first turn never passes through the queue, so its completion is
		// reported here (see LaunchConfig.OnTurnDone). Guarded so a caller that
		// does not care pays nothing.
		if cfg.OnTurnDone != nil {
			cfg.OnTurnDone(cfg.QueueID, cfg.MessageID, drainResultOf(result))
		}
		RunDrainLoop(DrainConfig{
			Owner:       ctx,
			SessionID:   sessionID,
			ProjectPath: cfg.ProjectPath,
			BackendName: cfg.BackendName,
			ExecuteRunWithMessage: func(msgID int64, row QueuedRow) DrainResult {
				cfg.Message = row.Content
				cfg.MessageID = msgID
				// Carry the drained row's own attachments, replacing whatever the
				// previous turn carried — otherwise turn N's files would be
				// re-prefixed onto turn N+1's prompt.
				cfg.Files = row.Files
				// Same per-row replacement for the execution the message belongs
				// to: the loop serves every message in the session, so a task's
				// message must not inherit the previous (or next) row's execution
				// id, and a user message must carry none.
				cfg.ExecutionID = row.ExecutionID
				if cfg.OnTurnStart != nil {
					cfg.OnTurnStart(row.QueueID)
				}
				nextResult := executeStreamRunShared(ctx, cfg)
				res := drainResultOf(nextResult)
				// Report the drained turn before returning: the drain loop may go
				// on to other messages, and the caller only cares about its own.
				if cfg.OnTurnDone != nil {
					cfg.OnTurnDone(row.QueueID, msgID, res)
				}
				return res
			},
			// Resume an abnormally terminated turn by sending a localized
			// "continue" and running one more turn. The prompt/queueID come from
			// the shared runner, which also owns the delay and cancel checks.
			AutoContinue: NewAutoContinueRunner(AutoContinueRunnerConfig{
				Ctx:         ctx,
				SessionID:   sessionID,
				ProjectPath: cfg.ProjectPath,
				RunTurn: func(prompt string) DrainResult {
					// Mutate the shared cfg for this attempt only; the drain loop
					// overwrites Message/Files when it dequeues the next real user
					// message, so nothing leaks forward.
					cfg.Message = prompt
					cfg.MessageID = 0
					cfg.Files = nil
					res := executeStreamRunShared(ctx, cfg)
					return DrainResult{
						CancelReason:   res.cancelReason,
						Err:            res.err,
						Empty:          res.empty,
						AbnormalReason: res.abnormalReason,
						MsgID:          res.msgID,
					}
				},
			}),
			// Single-chat auto-cruise: after a clean turn, keep the AI working
			// through confirmation rounds until it declares the goal met (see
			// cruise.go). The runner checks the session's switch itself.
			CruiseContinue: NewCruiseRunner(CruiseRunnerConfig{
				Ctx:         ctx,
				SessionID:   sessionID,
				ProjectPath: cfg.ProjectPath,
				BackendName: cfg.BackendName,
				RunTurn: func(prompt string) DrainResult {
					cfg.Message = prompt
					cfg.MessageID = 0
					cfg.Files = nil
					res := executeStreamRunShared(ctx, cfg)
					return DrainResult{
						CancelReason: res.cancelReason,
						Err:          res.err,
						Empty:        res.empty,
						// See the handler/chat.go twin: a failed confirmation
						// round must stop the cruise, not look like a clean
						// finish.
						AbnormalReason: res.abnormalReason,
						MsgID:          res.msgID,
						GoalSatisfied:  res.goalSatisfied,
					}
				},
			}),
			// An intermediate answer in a multi-message drain is its own
			// completed turn: notify now rather than waiting for the whole
			// queue (see DrainConfig.OnTurnAnswered).
			OnTurnAnswered: func() {
				EmitTurnAnsweredNotification(sessionID)
			},
			MarkDoneAndSendFinal: markDoneAndSendFinal,
		}, DrainResult{
			CancelReason:   result.cancelReason,
			Err:            result.err,
			Empty:          result.empty,
			AbnormalReason: result.abnormalReason,
			MsgID:          result.msgID,
		})
	}()
}

// EnqueueStartConfig carries the parameters for EnqueueAndMaybeStart.
type EnqueueStartConfig struct {
	SessionID   string
	ProjectPath string
	BackendName string
	AgentID     string
	Message     string
	Files       []model.FileEntry
	QueueID     string
	// ModelID is persisted to the session so the drain loop's
	// buildChatRequestFromQueue uses the user's choice, not the agent default
	// (parity with the POST /api/ai/chat path).
	ModelID string
	// SenderClientID is the WS client id of the sending device, echoed on the
	// queue_added event so the sender can skip its own optimistic entry.
	SenderClientID string

	// OnTurnDone is forwarded to the execution that ends up running this
	// message (see LaunchConfig.OnTurnDone). Nil for every UI caller: only a
	// producer that has to observe its own message's outcome passes one.
	OnTurnDone func(queueID string, msgID int64, res DrainResult)

	// OnTurnStart is forwarded to the execution (see LaunchConfig.OnTurnStart).
	OnTurnStart func(queueID string)

	// Source tags the queued message (see chat_history.source). Empty for a
	// message the user typed; "scheduled" for an in-chat task run.
	Source string

	// ExecutionID identifies the task execution posting this message (0 for a
	// message the user typed). Stored on the queued row so the turn that runs it
	// — possibly minutes later, from the drain loop or the reaper — can still
	// pin its reply to that execution.
	ExecutionID int64
}

// EnqueueAndMaybeStart is the unified enqueue entry point (POST /api/ai/queue
// and the busy branch of POST /api/ai/chat).
//
// It inserts the message into queued_messages, then:
//   - if the session is idle, claims it, materializes it into chat_history, and
//     starts an execution goroutine that runs it and then drains the rest of the
//     queue (started=true, msgID = the chat_history row id);
//   - if the session is already running, marks its runner as having pending work
//     and returns (started=false, msgID=0) — that runner's loop will claim and
//     materialize it.
//
// A message can no longer be stranded between those two outcomes: a runner only
// exits after re-checking for late work under the same lock this function uses
// to submit (see retireRunner).
//
// Emission is centralized here so the two HTTP callers cannot drift:
//   - idle: the materialized message is announced with user_message (it is a
//     real chat_history row now);
//   - busy: the queued message is announced with queue_added (it has no
//     chat_history row yet, so there is no message id).
func EnqueueAndMaybeStart(cfg EnqueueStartConfig) (started bool, msgID int64, err error) {
	if IsDelegateMemberSession(cfg.SessionID) {
		return false, 0, enqueueMemberChat(cfg)
	}
	// Sending always queues while a turn is running — for every backend.
	//
	// Mid-turn injection is NOT attempted here on purpose: joining the running
	// turn is an explicit action on the queued entry (POST /api/ai/queue/inject),
	// so the flow is uniform across backends and the message is always visible
	// and cancelable in the queue instead of silently disappearing into the
	// reply being written.

	// Persist model/transport selection so the drain loop uses the user's
	// choices (parity with the POST /api/ai/chat handler).
	if cfg.ModelID != "" {
		if updateErr := UpdateSessionModel(cfg.SessionID, cfg.ModelID); updateErr != nil {
			slog.Warn("enqueue: failed to persist session model",
				slog.String("session", cfg.SessionID), slog.String("error", updateErr.Error()))
		}
	}

	// Mint the queue id here (not inside AddQueuedMessage) so the queue_added
	// broadcast below carries the same id the row stores. AddQueuedMessage's own
	// empty-id fallback would otherwise generate an id this function never sees,
	// and clients would hold an entry they can never match to its drain.
	effectiveQueueID := cfg.QueueID
	if effectiveQueueID == "" {
		effectiveQueueID = NewQueueID()
	}

	queueRowID, err := AddQueuedMessageForExecution(cfg.ProjectPath, cfg.BackendName, cfg.SessionID, cfg.Message, cfg.Files, effectiveQueueID, "", cfg.Source, cfg.ExecutionID)
	if err != nil {
		return false, 0, err
	}

	// Claim the session. created=true means we must start the execution; false
	// means a live runner exists and has been woken to pick this message up.
	if runCtx, created := TryClaimSessionRun(cfg.SessionID); created {
		// Session was idle — claim and materialize the row we just inserted so
		// the execution has a real chat_history user message (and so the drain
		// loop cannot pick it up a second time).
		//
		// Claim BY ID: a concurrent enqueue may have slipped an earlier row into
		// the queue between our insert and the claim, and that earlier row
		// belongs to the drain loop, not to this execution.
		row, matMsgID, ok, cerr := runOwner{ctx: runCtx}.claimAndMaterialize(cfg.SessionID, "q.id = ?", []any{queueRowID}, false)
		if errors.Is(cerr, errRunPaused) {
			// Pause won after registration. The message is still accepted;
			// reporting failure would invite the sender to post it twice.
			FinishClaimedSessionRun(runCtx, cfg.SessionID)
			emitQueuedMessage(cfg, effectiveQueueID)
			return false, 0, nil
		}
		if cerr != nil || !ok {
			// The row we just inserted is gone — a concurrent cancel/clear took
			// it, or materializing it failed. Nothing to run; report failure so
			// the caller restores input.
			//
			// The claim MUST be released here: we created the runner, so leaving
			// it claimed would strand the session as "running" with nothing
			// consuming it — the user could never send again and no drain loop
			// would ever run (this path never reaches LaunchSessionExecution).
			slog.Warn("enqueue: queued row vanished before materialize",
				slog.String("session", cfg.SessionID),
				slog.Int64("queue_row_id", queueRowID),
				slog.Any("error", cerr))
			FinishClaimedSessionRun(runCtx, cfg.SessionID)
			return false, 0, fmt.Errorf("queued message could not be materialized")
		}
		// Announce the real user message so every device renders it inline.
		emitUserMessage(cfg.SessionID, matMsgID, row, false)

		// Start execution now; the loop inside will consume the REST of the
		// queue (any messages beyond the first).
		launchSessionExecution(LaunchConfig{
			SessionID:   cfg.SessionID,
			ProjectPath: cfg.ProjectPath,
			BackendName: cfg.BackendName,
			AgentID:     ResolveAgentID(cfg.SessionID, cfg.AgentID),
			Message:     cfg.Message,
			Files:       cfg.Files,
			MessageID:   matMsgID,
			RunCtx:      runCtx,
			QueueID:     effectiveQueueID,
			OnTurnDone:  cfg.OnTurnDone,
			OnTurnStart: cfg.OnTurnStart,
			ExecutionID: cfg.ExecutionID,
		})
		return true, matMsgID, nil
	}

	// A runner already exists and has been woken; its loop will claim and
	// materialize this message. Announce it as queued so other devices render it.
	//
	// effectiveQueueID (not cfg.QueueID) is broadcast: when the caller sent no
	// id, AddQueuedMessage generated one, and that stored id is what the later
	// queue_drain/queue_inject events carry. Broadcasting the empty input would
	// leave clients holding an entry they can never match or cancel.
	emitQueuedMessage(cfg, effectiveQueueID)
	return false, 0, nil
}

func emitQueuedMessage(cfg EnqueueStartConfig, effectiveQueueID string) {
	ws.EmitToSession(cfg.SessionID, ai.StreamEvent{
		Type: "queue_added",
		QueueAdded: &ai.QueueAddedData{
			QueueID:        effectiveQueueID,
			Text:           cfg.Message,
			Files:          cfg.Files,
			SenderClientID: cfg.SenderClientID,
			Source:         cfg.Source,
		},
	})
}

// EnqueueGroupMessage is the group counterpart of EnqueueAndMaybeStart, shared
// by the IM path (decisions #45/#75/#76) and the queue endpoint (POST
// /api/ai/queue, decision #45). It inserts the message into the queue and:
//
//   - idle: claims the group, materializes the row, and launches the group
//     drain loop in a goroutine (a group turn is potentially multi-minute);
//   - busy: marks the running group's loop as having pending work and returns —
//     that loop claims and materializes this message, exactly like single chat.
//
// Doing this through the queue (rather than calling the orchestrator directly)
// is what makes a message sent while a group turn runs QUEUE instead of
// starting a second concurrent orchestrator. started reports which branch was
// taken, matching EnqueueAndMaybeStart's contract.
//
// The name no longer says "FromPush": the queue endpoint is not a push path, and
// naming it after one caller invited exactly the gap where /api/ai/queue ran a
// host-only single-agent turn for a group (review B3).
//
// There is deliberately no `source` parameter, unlike EnqueueAndMaybeStart: a
// group message has no non-user producer. The only producer of a non-empty
// chat_history.source today is an in-chat scheduled TASK (scheduler.go,
// MessageSourceScheduled), and that path requires `session_type = chat`
// (InspectInChatTargetSession refuses anything else), so it never reaches here.
// A group message comes from the queue endpoint (a user action), an IM push (a
// user's own message) or a scheduled MESSAGE (also a user's own words). Both
// queue_added announcements below therefore carry an explicitly empty Source.
func EnqueueGroupMessage(sessionID, message string, files []model.FileEntry, queueID string) (started bool, err error) {
	info := store.GetSessionFullInfo(sessionID)
	if info == nil {
		return false, fmt.Errorf("session %s not found", sessionID)
	}
	effectiveQueueID := queueID
	if effectiveQueueID == "" {
		effectiveQueueID = newPushQueueID()
	}
	queueRowID, err := AddQueuedMessage(info.ProjectPath, info.Backend, sessionID, message, files, effectiveQueueID, "", "")
	if err != nil {
		return false, err
	}
	// A group member compaction drives that member's ACP connection directly and
	// does NOT hold the group's session-runner claim, so the claim below would
	// succeed and start a second prompt on the same ACP session. Queue the
	// message and stop: the compaction's deferred wake starts the consumer once
	// the member's connection is free.
	//
	// This is the SECOND group entry point (the first is POST /api/ai/chat, which
	// has its own gate). Putting the check here — at the only function that
	// starts a group drain from a queued row — is what makes it cover every
	// caller: cross-session "send to this group" and the IM push paths both land
	// here, and neither went through the chat handler.
	if GroupHasCompactingMember(sessionID) {
		ws.EmitToSession(sessionID, ai.StreamEvent{
			Type: "queue_added",
			QueueAdded: &ai.QueueAddedData{
				QueueID: effectiveQueueID,
				Text:    message,
				Files:   files,
				// No non-user producer exists on the group path (see the doc
				// comment above): the row this announcement mirrors was stored
				// with an empty source too.
				Source: "",
			},
		})
		return false, nil
	}
	runCtx, created := TryClaimSessionRun(sessionID)
	if !created {
		// A group loop is live and has been woken; it will claim this message.
		WakeSessionRunner(sessionID)
		ws.EmitToSession(sessionID, ai.StreamEvent{
			Type: "queue_added",
			QueueAdded: &ai.QueueAddedData{
				QueueID: effectiveQueueID,
				Text:    message,
				Files:   files,
				// Empty for the same reason as the compaction branch above.
				Source: "",
			},
		})
		return false, nil
	}
	row, matMsgID, ok, cerr := ClaimByIDAndMaterialize(sessionID, queueRowID)
	if cerr != nil || !ok {
		// The row vanished (concurrent cancel/clear). Release the claim so the
		// session is not stranded as running with nothing consuming it.
		slog.Warn("group: queued row vanished before materialize",
			slog.String("session", sessionID), slog.Int64("queue_row_id", queueRowID), slog.Any("error", cerr))
		FinishClaimedSessionRun(runCtx, sessionID)
		return false, fmt.Errorf("group queued message could not be materialized")
	}
	emitUserMessage(sessionID, matMsgID, row, false)
	go func() {
		// Counted here — one run, owned end to end — with the same unit and the
		// same order as the group goroutine in internal/handler/chat.go:642: this
		// goroutine holds the session-run claim from the first message to
		// FinishClaimedSessionRun, and it touches the DB BETWEEN member turns
		// (claiming the next queued row, composing each member's context). The
		// member turns count themselves through runTurn, so counting them alone
		// reported zero exactly while this loop was still reading and writing —
		// the window a fixture restoring the global DB handles falls into.
		//
		// Registered BEFORE FinishClaimedSessionRun on purpose (defers are LIFO):
		// releasing the claim writes to the DB, so the count must come down after
		// that, not before.
		sessionRunDone := beginTurn()
		defer sessionRunDone()

		defer FinishClaimedSessionRun(runCtx, sessionID)
		runGroupDrainLoopFn(runCtx, sessionID, info.ProjectPath, matMsgID, row.Content, row.Files)
	}()
	return true, nil
}

// runGroupDrainLoopFn is the injectable indirection over RunGroupDrainLoop, so
// tests can assert the IM group path launches the group drain without running a
// real orchestrator.
var runGroupDrainLoopFn = RunGroupDrainLoop

// SetRunGroupDrainLoopForTest swaps the group-drain seam and returns the
// previous one. Pass nil to restore the default.
func SetRunGroupDrainLoopForTest(fn func(context.Context, string, string, int64, string, []model.FileEntry)) func(context.Context, string, string, int64, string, []model.FileEntry) {
	prev := runGroupDrainLoopFn
	if fn == nil {
		runGroupDrainLoopFn = RunGroupDrainLoop
	} else {
		runGroupDrainLoopFn = fn
	}
	return prev
}

// handleSessionPanic recovers from panics in the session goroutine.
func handleSessionPanic(cfg LaunchConfig, sessionID string) {
	if r := recover(); r != nil {
		slog.Error(
			"session goroutine panicked",
			slog.String("session", sessionID),
			slog.Any("panic", r),
			slog.String("stack", string(debug.Stack())),
		)
		if staleRun(cfg.RunCtx, sessionID) || queuePaused(sessionID) {
			if cfg.OnTurnDone != nil {
				cfg.OnTurnDone(cfg.QueueID, cfg.MessageID, DrainResult{CancelReason: cancelReasonUser})
			}
			return
		}
		// The run ended here (the panic unwound the drain loop before any of its
		// terminal exits), so auto-cruise must not stay armed: nothing would ever
		// run a confirmation round for it again, and the next message would
		// silently cruise.
		DisarmCruiseOnRunEnd(sessionID)
		emitDrainEvent(sessionID, ai.StreamEvent{Type: eventTypeError, Error: aiInternalErrorMessage, Reason: ai.ReasonPanic})
		// A producer waiting on this message's outcome (an in-chat scheduled
		// run) would otherwise block forever: the panic skips the normal
		// per-turn report. Report the launch's own message as failed.
		if cfg.OnTurnDone != nil {
			cfg.OnTurnDone(cfg.QueueID, cfg.MessageID, DrainResult{Err: aiInternalErrorMessage})
		}
		// Push cancelled notification — panic is a terminal state
		EmitSessionPushNotification(sessionID, statusCancelled)
		errMsg := aiInternalErrorMessage
		errContent, _ := json.Marshal(map[string]any{contentKeyBlocks: []any{map[string]string{contentKeyType: blockTypeWarning, contentKeyText: errMsg, contentKeyReason: ai.ReasonPanic}}})
		_, _ = FinalizeStreamingMessage(cfg.ProjectPath, cfg.BackendName, sessionID, string(errContent))
	}
}

// handleACPCleanup marks the ACP connection as idle after session completion.
func handleACPCleanup(sessionID, agentID string) {
	if agent := model.GetAgent(agentID); agent != nil && agent.SupportsACP() {
		slog.Info("acp: marking connection idle for completed session", "session_id", sessionID, "agent_id", agentID)
		ai.GetACPConnManager().MarkIdle(sessionID)
	}
}

// forkToolOutputMaxLen is the maximum number of runes kept from a tool_use
// output field when building fork context.  Long outputs (file reads, command
// results, etc.) are truncated to avoid blowing up the context window of the
// forked session.
const forkToolOutputMaxLen = 500

// FormatToolUseBlock renders a tool_use ContentBlock as structured JSON wrapped
// in <tool_use> tags. Enriches the block with input/output from the detail table
// when available. Applies truncation to keep the output reasonable.
func FormatToolUseBlock(b model.ContentBlock, toolCallMap map[string]*ToolCallRecord) string {
	// Base fields from the slim content block
	obj := map[string]any{
		"name": b.Name,
		"id":   b.ID,
	}
	if b.Status != "" {
		obj["status"] = b.Status
	}
	if b.Done {
		obj["done"] = true
	}
	if b.DurationMs > 0 {
		obj["duration_ms"] = b.DurationMs
	}
	if b.Summary != "" {
		obj["summary"] = b.Summary
	}

	// Enrich with input/output from chat_tool_calls detail table
	tc, found := toolCallMap[b.ID]
	if found {
		inputStr := string(tc.Input)
		obj["input"] = inputStr
		obj["output"] = textutil.TruncateRunes(tc.Output, forkToolOutputMaxLen, "...(truncated)")
	} else if b.Input != nil {
		// Fallback: use input from content block (interactive tools keep input inline)
		inputJSON, _ := json.Marshal(b.Input)
		obj["input"] = string(inputJSON)
		if b.Output != "" {
			obj["output"] = textutil.TruncateRunes(b.Output, forkToolOutputMaxLen, "...(truncated)")
		}
	}

	jsonBytes, err := json.Marshal(obj)
	if err != nil {
		return ""
	}
	return "<tool_use>" + string(jsonBytes) + "</tool_use>"
}

type streamRunResultShared struct {
	cancelReason   string
	err            string
	empty          bool
	abnormalReason string
	msgID          int64
	goalSatisfied  bool
}

// drainResultOf adapts one shared run result to the drain loop's result type.
// Extracted because the launch path now reports the same outcome to both the
// drain loop and OnTurnDone; two hand-written copies could drift.
func drainResultOf(r streamRunResultShared) DrainResult {
	return DrainResult{
		CancelReason:   r.cancelReason,
		Err:            r.err,
		Empty:          r.empty,
		AbnormalReason: r.abnormalReason,
		MsgID:          r.msgID,
		GoalSatisfied:  r.goalSatisfied,
	}
}

// executeStreamRunShared runs one AI backend execution.
// Uses the correct SessionExecutor API: NewSessionExecutor(ctx, RunConfig) -> RunWithChannel(eventCh) -> Finalize(result, eventCh)
func executeStreamRunShared(ctx context.Context, cfg LaunchConfig) streamRunResultShared {
	fileDir := resolveFileDir(cfg.ProjectPath)
	if cfg.memberWorkspace != "" {
		fileDir = cfg.memberWorkspace
	}

	// Prefix the attachments onto the prompt. runTurn is the single turn
	// implementation, but the prompt itself is built here, so the attachment
	// classification must happen on this side too — otherwise every attachment
	// is silently dropped (both an ordinary file's path and a quoted issue/PR's
	// URL). Paths arrive already resolved/validated (the handler resolves them
	// before persisting, and the drain loop reads them back from the DB), so
	// there is no legacy filePaths channel to de-duplicate against.
	prompt := cfg.Message
	parts := model.ClassifyAttachments(cfg.Files, nil)
	prompt = model.ApplyAttachmentPrefixes(prompt, nil, nil, parts)

	// User-message command injection (built-in "/cb-*" and the explicit "#skill"
	// reference). Detection runs on the RAW message — attachment prefixes would
	// bury a leading "/" or "#" — and the rendered template is prepended, so the
	// AI sees both the injected contract and the attachment context.
	//
	// This path builds its own prompt (it does not go through the handler's
	// builder), so it MUST call the shared seam too: without this, a message
	// enqueued into an idle session, reaped, or pushed from IM would silently
	// lose every command injection.
	if injected := renderCommandInjection(cfg.Message, cfg.ProjectPath, cfg.SessionID); injected != "" {
		prompt = injected + "\n\n" + prompt
	}

	agentID := ResolveAgentID(cfg.SessionID, cfg.AgentID)

	var opts []ChatRequestOption
	// Bound the replayed history just before this turn's own user row. Launchers
	// that materialized the row pass its id; the rest (restart resume, retries)
	// only know that the newest row IS that message, so the fallback reads it
	// back. Either way the built-in backend must not replay the question it is
	// answering — the direct-send path has always done this, and every path that
	// skipped it sent the same question twice.
	msgID := cfg.MessageID
	if msgID <= 0 {
		msgID = LastChatMessageID(cfg.SessionID)
	}
	if msgID > 0 {
		opts = append(opts, WithCurrentMessageID(msgID))
	}
	if len(cfg.Files) > 0 {
		opts = append(opts, WithTurnFiles(cfg.Files))
	}
	// A scheduled task's message in a conversation (in-chat run) is unattended.
	// Nobody is watching the conversation for an answer, so tell the model not
	// to ask. The execution id is what marks the message as a task's.
	if cfg.ExecutionID > 0 {
		opts = append(opts, WithUnattendedPrompt())
	}
	if cfg.memberInstructions != "" && !ai.IsACPSlashCommand(cfg.Message) {
		prompt = cfg.memberInstructions + "\n\n" + prompt
	}
	chatReq := BuildChatRequest(prompt, cfg.SessionID, cfg.ProjectPath, cfg.BackendName, agentID, "", "", cfg.memberMode, fileDir, model.HasAttachmentEntries(cfg.Files), opts...)

	// The one AI-turn implementation — shared with the /api/ai/chat handler and
	// the scheduler so a fix can no longer land in only one copy.
	if !BeginSessionTurn(ctx, cfg.SessionID) {
		return streamRunResultShared{cancelReason: cancelReasonUser}
	}
	res := runTurn(TurnSpec{
		Ctx:                    ctx,
		Mode:                   ModeInteractive,
		ProjectPath:            cfg.ProjectPath,
		BackendName:            cfg.BackendName,
		SessionID:              cfg.SessionID,
		AgentID:                agentID,
		ChatReq:                chatReq,
		FileDir:                fileDir,
		DrainOnFinalize:        true,
		SuppressRecommendation: cfg.memberInstructions != "",
		LocalizeError:          serviceLocalizeError,
		// Carried so the executor can pin this turn's reply to the scheduled
		// execution that posted the message (0 for the user's own turns).
		ExecutionID: cfg.ExecutionID,
	})
	return streamRunResultShared{
		cancelReason:   res.CancelReason,
		err:            res.Err,
		empty:          res.Empty,
		abnormalReason: res.AbnormalReason,
		msgID:          res.MsgID,
		goalSatisfied:  res.GoalSatisfied,
	}
}

// cancelReasonDropped is reported to a waiter whose queued message was removed
// without being run — the drain loop abandons the queue when a turn fails or
// the user cancels (see clearQueueAndEmitCancel). It is deliberately distinct
// from "user": the user cancelled THEIR turn, not this task, and the task's
// execution must be recorded as not-run rather than as cancelled by request.
const cancelReasonDropped = "dropped"

// queuedWaiters maps a queue id to the channel its EnqueueAndWait is blocked on.
//
// The drain loop clears the queue on every abandoning terminal branch. A waiter
// whose message was in that queue would then never see OnTurnDone and would
// block until the task is cancelled by hand — so the clearing paths notify it
// here.
var queuedWaiters sync.Map // map[string]chan DrainResult

// notifyQueuedMessagesDropped wakes every waiter whose message was removed
// without running.
func notifyQueuedMessagesDropped(queueIDs []string) {
	for _, qid := range queueIDs {
		v, ok := queuedWaiters.LoadAndDelete(qid)
		if !ok {
			continue
		}
		ch, ok := v.(chan DrainResult)
		if !ok {
			continue
		}
		select {
		case ch <- DrainResult{CancelReason: cancelReasonDropped}:
		default:
		}
	}
}

// inChatCancelSettleTimeout bounds how long a cancelled in-chat turn is given to
// settle (finalize the reply row, pin it to the execution) before the cancel is
// reported anyway. Long enough for a normal finalize, short enough that a
// backend ignoring the cancel cannot keep the task "running" forever.
const inChatCancelSettleTimeout = 10 * time.Second

// settleCancelledInChatTurn cancels the running turn of an in-chat task message
// and waits (bounded) for it to report.
//
// The wait is the point: the caller records the run's outcome and emits its task
// event, and both read back what the turn persisted — the reply row and the
// execution's message id, which is written during Finalize on the turn's own
// goroutine. Returning as soon as the cancel was signaled made a cancelled
// in-chat run's notification carry no preview and message id 0, while the
// history row (same pin) described the reply: the "describe it before it is
// stamped" mistake the standalone cancel path avoids by finalizing first (see
// finishCancelledTask).
//
// Bounded so a backend that ignores the cancel cannot keep the task "running"
// forever; the caller's synthesized result is unchanged either way.
func settleCancelledInChatTurn(sessionID, queueID string, done <-chan DrainResult) {
	CancelSession(sessionID)
	select {
	case <-done:
	case <-time.After(inChatCancelSettleTimeout):
		slog.Warn("in-chat task: turn did not settle after cancel",
			slog.String("session", sessionID),
			slog.String("queue_id", queueID))
	}
}

// EnqueueAndWait posts a message into an existing session and blocks until THAT
// message's own turn has finished, returning its outcome.
//
// It is the in-chat scheduled-run primitive: the task must run inside the
// user's conversation (sharing its history, its agent and its run state) and
// still know whether the run succeeded, so it goes through the normal queue —
// which already serializes against the user's own messages — instead of the
// standalone "build a request and run it" path.
//
// Waiting on ctx: a cancel before the turn starts removes the queued row; a
// cancel after it started cancels the session's turn (that turn IS this
// message, since a session runs one turn at a time) and then waits for that
// turn to settle before returning — the caller's bookkeeping reads back what
// the turn persisted, and the turn writes its execution pin during finalize.
func EnqueueAndWait(ctx context.Context, cfg EnqueueStartConfig) (DrainResult, error) {
	queueID := cfg.QueueID
	if queueID == "" {
		queueID = NewQueueID()
		cfg.QueueID = queueID
	}

	done := make(chan DrainResult, 1)
	// Registered BEFORE the enqueue so a queue cleared during the enqueue
	// cannot slip past the notification.
	queuedWaiters.Store(queueID, done)
	defer queuedWaiters.Delete(queueID)

	var started atomic.Bool
	// Chained, not replaced: a caller that set its own hooks keeps them.
	prevOnTurnStart := cfg.OnTurnStart
	cfg.OnTurnStart = func(qid string) {
		if prevOnTurnStart != nil {
			prevOnTurnStart(qid)
		}
		if qid == queueID {
			started.Store(true)
		}
	}
	prevOnTurnDone := cfg.OnTurnDone
	cfg.OnTurnDone = func(qid string, msgID int64, res DrainResult) {
		if prevOnTurnDone != nil {
			prevOnTurnDone(qid, msgID, res)
		}
		if qid != queueID {
			return
		}
		// Non-blocking: the producer must never stall the execution goroutine,
		// and a duplicate terminal report (drain + terminal event) is ignored.
		select {
		case done <- res:
		default:
		}
	}

	if _, _, err := EnqueueAndMaybeStart(cfg); err != nil {
		return DrainResult{}, err
	}

	select {
	case res := <-done:
		return res, nil
	case <-ctx.Done():
		// The turn and the cancel can land together (deleting the conversation
		// cancels it while the queue clearing wakes this waiter). Take the
		// reported outcome when it is already there, instead of letting Go pick
		// randomly between the two ready cases — otherwise the same deletion
		// would sometimes be recorded as cancelled and sometimes as a plain
		// cancel request.
		select {
		case res := <-done:
			return res, nil
		default:
		}

		// Which cancel applies depends on whether this message's own turn had
		// started. The queue row's absence is NOT a reliable signal: it also
		// disappears when the drain loop clears the queue, and cancelling the
		// session then would kill whatever the USER is running.
		if started.Load() {
			settleCancelledInChatTurn(cfg.SessionID, queueID, done)
		} else if removed, err := CancelQueuedMessageIfPresent(cfg.SessionID, queueID); err != nil {
			slog.Warn("in-chat task: failed to cancel queued message",
				slog.String("session", cfg.SessionID),
				slog.String("queue_id", queueID),
				slog.String("error", err.Error()))
		} else if removed {
			// Tell every device to drop the pending bubble it rendered from
			// queue_added — the row is gone and would otherwise linger until the
			// next loadHistory (same contract as DELETE /api/ai/queue?queueId=).
			ws.EmitToSession(cfg.SessionID, ai.StreamEvent{
				Type: "queue_cancel",
				QueueEvent: &ai.QueueEventData{
					SessionID: cfg.SessionID,
					QueueIDs:  []string{queueID},
				},
			})
		}
		return DrainResult{CancelReason: bccRoleUser}, nil
	}
}
