package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/builtintask"
	"clawbench/internal/model"
)

// BtwQuestionsDDL (internal/dbschema) creates the table holding "/btw" side questions.
//
// Each row records one side question asked while the user was at a particular
// point in the conversation. anchor_message_id is the message the question was
// asked "after" — the last message that existed when the question was sent, so
// the chat list can render a marker at that position even after the reply
// finishes streaming. 0 means the session had no messages yet (the marker then
// sits at the top of the list).
//
// Both the answer and the error are stored: a failed question is still a thing
// the user asked, and the marker must appear for it too (the drawer then shows
// why it failed rather than silently omitting it).
//
// No foreign key to chat_history: anchor_message_id is a position marker, and
// rewind legitimately deletes the anchored message while the /btw record is
// cleaned up by the same statement. session_id is indexed so every
// session-deletion path can clean up in one statement.

// BtwQuestion is one stored "/btw" side question.
type BtwQuestion struct {
	ID              int64  `json:"id"`
	SessionID       string `json:"sessionId"`
	ProjectPath     string `json:"projectPath"`
	AnchorMessageID int64  `json:"anchorMessageId"`
	Question        string `json:"question"`
	Answer          string `json:"answer"`
	Model           string `json:"model"`
	Error           string `json:"error"`
	CreatedAt       string `json:"createdAt"`
}

// btwContextBudgetChars bounds the session history handed to the built-in agent
// for a "/btw" question.
//
// "/btw" reuses the fork-context compressor (L0 structural trimming + L1
// priority tail window, see fork_context.go), so the budget has the same
// character semantics. The value targets a 100K-token context window at ~80%
// utilization: 80,000 tokens. ClawBench has no tokenizer or per-model context
// metadata, so the conversion uses the most conservative ratio found in the
// codebase (rag.estimateTokens: CJK ~1.5 chars/token) — 80,000 x 1.5 = 120,000
// characters, which cannot exceed 80K tokens for any content mix.
//
// Deliberately a fixed constant rather than a config key: /btw is a convenience
// path and the budget only needs to be "large enough to be safe", not tuned.
const btwContextBudgetChars = 120000

// btwMaxTokens caps the "/btw" answer. The reply length is deliberately not
// treated as a tunable: a large fixed value is enough for a side answer, and
// Anthropic's max_tokens is a required field so "unlimited" is not expressible.
const btwMaxTokens = 8192

// btwAgentTimeout bounds one "/btw" run. The question is asked mid-conversation
// and the user is waiting on it, so a run that wanders is worse than a plain
// "I could not answer that". The caller's own request timeout is the outer
// bound; this one keeps the run from outliving it.
const btwAgentTimeout = 2 * time.Minute

// BtwSystemPrompt is the system prompt for the "/btw" side question. The run is
// thrown away when it returns, so the model must answer in that one turn: it has
// no tools, no file access, and must not pretend otherwise. It answers strictly
// from the supplied conversation context.
const BtwSystemPrompt = `You are a helpful assistant answering a side question about an ongoing conversation between a user and an AI coding agent.

Rules:
1. Answer the user's question directly and concisely, using the conversation history provided as context.
2. The conversation history is background material only. Do NOT continue the conversation, do NOT perform or pretend to perform any task, and do NOT call tools — you have none.
3. If the history does not contain enough information to answer, say so plainly and answer from general knowledge if you can, making clear which part is not from the conversation.
4. Use Markdown for formatting when it improves readability (lists, tables, code blocks).
5. Reply in the same language as the user's question.`

// BtwGroupSystemPrompt is the group-chat variant. It differs in what the model
// is told the transcript IS: several AI members speaking in turn, each line
// labeled with the speaker's name. The private-note rule is stated explicitly
// because the transcript is deliberately missing those notes (see
// RenderGroupForkContext) — without it the model would invent a plausible
// "somebody privately said..." answer instead of saying the note is not visible.
const BtwGroupSystemPrompt = `You are a helpful assistant answering a side question about an ongoing group chat between a user and several AI members.

Rules:
1. Answer the user's question directly and concisely, using the group discussion provided as context.
2. Each line of the history is labeled with its speaker's name. Attribute what was said to the right speaker; do not merge members into one voice.
3. Private notes (密送) are not part of this transcript. If the question is about what was said privately, say that you cannot see private notes.
4. The discussion history is background material only. Do NOT continue the conversation, do NOT speak as a member, do NOT perform or pretend to perform any task, and do NOT call tools — you have none.
5. If the history does not contain enough information to answer, say so plainly and answer from general knowledge if you can, making clear which part is not from the conversation.
6. Use Markdown for formatting when it improves readability (lists, tables, code blocks).
7. Reply in the same language as the user's question.`

// BuildBtwContext renders the session's history for a "/btw" question, bounded
// by btwContextBudgetChars. It reuses the fork-context compressor so /btw and
// fork/rewind cannot drift apart in how they trim and prioritize history.
//
// A GROUP session takes the group renderer: its timeline rows are speaker-
// attributed and carry the group protocol tags, so the single-chat renderer
// would hand the model a nameless "User/Assistant" transcript with raw
// <clawbench-mention> tags in it. The group renderer also drops private notes,
// which is the "filter by member permission" half of the /btw contract.
//
// Unlike the fork paths it INCLUDES the in-flight reply (IncludeStreaming): the
// question is typically asked while the agent is still writing ("what does that
// mean?"), so the half-written reply is the subject, not noise. The renderer
// marks it as partial so the model does not read a mid-sentence stop as a
// finished answer.
//
// Returns "" when the session has no renderable history; the caller still asks
// the question, just without context.
func BuildBtwContext(sessionID string) string {
	if IsGroupSession(sessionID) {
		return RenderGroupForkContext(sessionID, 0, btwInjectionOptions(true))
	}
	return BuildForkContextWithOptions(sessionID, btwInjectionOptions(false))
}

// btwInjectionOptions starts from the shared fork preset and changes only what
// /btw genuinely differs in: its own envelope, its smaller budget, and the
// in-flight reply (the question is asked while the agent is still writing).
func btwInjectionOptions(group bool) ForkContextOptions {
	o := forkInjectionOptions(0)
	if group {
		o.Header = btwGroupHeader
	} else {
		o.Header = btwHeader
	}
	o.Footer = btwFooter
	o.BudgetChars = btwContextBudgetChars
	o.IncludeStreaming = true
	return o
}

const (
	btwHeader      = "[Below is the current conversation between the user and the AI coding agent. Use it as background to answer the user's side question.]\n\n"
	btwGroupHeader = "[Below is the current discussion in a group chat between the user and several AI members. " +
		"Each line starts with the speaker's name. Use it as background to answer the user's side question.]\n\n"
	btwFooter = "[End of conversation history. Now answer the user's side question.]\n\n"
)

// btwSystemPromptFor picks the system prompt matching the session's shape. The
// two prompts differ only in how the transcript is described (one agent vs.
// several named members) and in whether private notes are mentioned.
func btwSystemPromptFor(sessionID string) string {
	if IsGroupSession(sessionID) {
		return BtwGroupSystemPrompt
	}
	return BtwSystemPrompt
}

// ErrBtwEmptyQuestion is returned when the question has no non-whitespace text.
var ErrBtwEmptyQuestion = errors.New("btw question is empty")

// AnswerBtwQuestion answers a side question about a session and records it.
//
// The answer comes from the built-in agent, run as a single throwaway task
// (RunBuiltinAgentTask): no chat session, no WS events, no tools. A side
// question used to go through the shared summary model, which meant /btw was
// DEAD whenever that model was not configured — even though the user's own
// agent was sitting right there, already bound to a provider and a model. The
// task path resolves that endpoint itself, so /btw now follows the agent the
// user is actually talking to.
//
// No tools on purpose: /btw is asked mid-reply, and an agent that decides to
// grep the project before answering makes the user wait for work they did not
// ask for. The conversation context is all a side answer may stand on.
//
// The session history is compressed with the fork-context compressor
// (BuildBtwContext) and sent as the prompt's prefix, so the model reads the
// conversation first and the question last.
//
// The record is persisted whether the model call succeeds or fails: a failed
// question is still something the user asked, and the chat list must be able to
// show its marker (the drawer then explains the failure). The anchor is the
// last message id at ask time, so the marker lands where the user was.
//
// The returned BtwQuestion is the stored row. On failure both the row and the
// error are returned — callers that only care about the error can ignore the row.
func AnswerBtwQuestion(ctx context.Context, sessionID, question string) (BtwQuestion, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return BtwQuestion{}, ErrBtwEmptyQuestion
	}

	anchorID := lastMessageID(sessionID)
	projectPath := store.GetSessionProjectPath(sessionID)

	// Resolved before the call so a failed question still names the model that
	// was meant to answer it. An agent with no provider/model cannot run at
	// all, so the row records the failure instead of leaving a silent blank.
	agent := model.GetAgent(builtintask.BuiltinAgentID)
	modelName := ""
	if agent != nil {
		modelName = agent.DefaultModelID()
	}

	// The question goes LAST: the compressed history is the stable prefix, the
	// question is the rolling tail (same layout the summary path used, so the
	// model sees the same message shape as before).
	prompt := question
	if history := BuildBtwContext(sessionID); history != "" {
		prompt = history + question
	}

	answer, err := builtintask.RunBuiltinAgentTask(ctx, builtintask.BuiltinAgentTask{
		Prompt:       prompt,
		SystemPrompt: btwSystemPromptFor(sessionID),
		// No WorkDir and no Policy: the zero policy means the model is declared
		// NO tools at all (see agentcore), which is exactly the contract the
		// system prompt states.
		MaxOutputTokens: btwMaxTokens,
		Timeout:         btwAgentTimeout,
	})
	if err != nil {
		rec := persistBtwQuestion(sessionID, projectPath, anchorID, question, "", modelName, err.Error())
		return rec, err
	}
	return persistBtwQuestion(sessionID, projectPath, anchorID, question, strings.TrimSpace(answer), modelName, ""), nil
}

// lastMessageID returns the highest chat_history id for a session, or 0 when
// the session has no messages. This is the /btw anchor: the position the user
// was looking at when they asked.
func lastMessageID(sessionID string) int64 {
	var id int64
	_ = store.ReadDB().QueryRowContext(context.Background(),
		"SELECT COALESCE(MAX(id), 0) FROM chat_history WHERE session_id = ?", sessionID).Scan(&id)
	return id
}

// persistBtwQuestion inserts a /btw record and returns it with its assigned id
// and created_at. A write failure is logged rather than returned: the answer is
// already in hand, and losing the anchor row must not turn a successful
// question into an error the user sees. The row is still returned (with id 0)
// so the caller can render it.
func persistBtwQuestion(sessionID, projectPath string, anchorID int64, question, answer, modelName, errMsg string) BtwQuestion {
	rec := BtwQuestion{
		SessionID:       sessionID,
		ProjectPath:     projectPath,
		AnchorMessageID: anchorID,
		Question:        question,
		Answer:          answer,
		Model:           modelName,
		Error:           errMsg,
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		slog.Error("failed to resolve project for btw question", "session_id", sessionID, "err", idErr)
		return rec
	}
	res, err := store.WriteExec(
		`INSERT INTO btw_questions (session_id, project_id, anchor_message_id, question, answer, model, error)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		sessionID, projectID, anchorID, question, answer, modelName, errMsg,
	)
	if err != nil {
		slog.Error("failed to persist btw question", "session_id", sessionID, "err", err)
		return rec
	}
	if id, idErr := res.LastInsertId(); idErr == nil {
		rec.ID = id
	}
	// created_at is written by SQLite's CURRENT_TIMESTAMP default, so read it
	// back rather than writing a Go time (which would break the string ordering
	// every other table relies on).
	if rec.ID > 0 {
		_ = store.ReadDB().QueryRowContext(context.Background(),
			"SELECT created_at FROM btw_questions WHERE id = ?", rec.ID).Scan(&rec.CreatedAt)
	}
	return rec
}

// ListBtwQuestions returns a session's /btw records in chronological order,
// oldest first. The chat list groups them by anchor to render its markers.
func ListBtwQuestions(sessionID string) ([]BtwQuestion, error) {
	rows, err := store.ReadDB().QueryContext(
		context.Background(),
		`SELECT b.id, b.session_id, COALESCE(p.path, ''), b.anchor_message_id, b.question, b.answer, b.model, b.error, b.created_at
		   FROM btw_questions b
		   LEFT JOIN projects p ON p.id = b.project_id
		  WHERE b.session_id = ? ORDER BY b.id ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query btw questions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []BtwQuestion
	for rows.Next() {
		var r BtwQuestion
		var createdAt time.Time
		if err := rows.Scan(&r.ID, &r.SessionID, &r.ProjectPath, &r.AnchorMessageID, &r.Question, &r.Answer, &r.Model, &r.Error, &createdAt); err != nil {
			return nil, fmt.Errorf("failed to scan btw question: %w", err)
		}
		r.CreatedAt = formatBtwTime(createdAt)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// formatBtwTime renders a stored timestamp as RFC3339. The frontend formats it
// for display; sending the raw value keeps the timezone decision in one place.
func formatBtwTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
