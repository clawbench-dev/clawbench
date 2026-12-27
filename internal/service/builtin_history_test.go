package service

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"clawbench/internal/agentcore/compaction"
	"clawbench/internal/ai"
	"clawbench/internal/cardkit"
	"clawbench/internal/cardtext"
	"clawbench/internal/model"
	"clawbench/internal/store"

	_ "clawbench/internal/ai/backends/builtin"

	_ "modernc.org/sqlite"
)

// setupTestDBForBuiltinHistory creates an in-memory DB with the two tables this
// file's code path touches.
//
// It is a local fixture rather than a shared one because AddChatMessage updates
// chat_sessions.updated_at and creates a session row: a fixture missing those
// columns would fail for a reason unrelated to the behavior under test.
func setupTestDBForBuiltinHistory(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)

	stmts := []string{
		store.ProjectsDDL,
		`CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
			agent_id TEXT DEFAULT '',
			agent_source TEXT DEFAULT 'default',
			model TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			title_source TEXT NOT NULL DEFAULT '',
			context_state TEXT NOT NULL DEFAULT '{}',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			disabled INTEGER NOT NULL DEFAULT 0,
			removed INTEGER NOT NULL DEFAULT 0,
			pinned INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			last_read_at DATETIME,
			awaiting_user_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
		)`,
		`CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			preview TEXT NOT NULL DEFAULT '',
			files TEXT,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS chat_tool_calls (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL,
			session_id TEXT NOT NULL,
			tool_id TEXT NOT NULL,
			name TEXT NOT NULL,
			input TEXT NOT NULL DEFAULT '{}',
			output TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			done INTEGER NOT NULL DEFAULT 0,
			summary TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			parent_tool_id TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			UNIQUE(tool_id, message_id)
		)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("create fixture schema: %v", err)
		}
	}

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})
}

// segmentText joins an assistant turn's text for assertions. A user turn keeps
// its body in Text; an assistant turn carries it per step.
func segmentText(m ai.HistoryMessage) string {
	if m.Role == roleUser {
		return m.Text
	}
	parts := make([]string, 0, len(m.Segments))
	for _, s := range m.Segments {
		if s.Text != "" {
			parts = append(parts, s.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// segmentTools flattens an assistant turn's calls across its steps.
func segmentTools(m ai.HistoryMessage) []ai.HistoryToolCall {
	var out []ai.HistoryToolCall
	for _, s := range m.Segments {
		out = append(out, s.Tools...)
	}
	return out
}

// seedHistory inserts finalized messages into the fixture DB.
//
// It also creates the chat_sessions row, because the compaction state
// (context_state) lives on that row: a fixture with only chat_history rows would
// make every summary write silently match zero rows.
func seedHistory(t *testing.T, sessionID string, turns [][2]string) {
	t.Helper()
	seedHistoryWithIDs(t, sessionID, turns)
}

// seedHistoryWithIDs is seedHistory that also reports the row id of each turn,
// in order — the tests that follow a compaction boundary need to say WHICH
// stored message an event refers to.
func seedHistoryWithIDs(t *testing.T, sessionID string, turns [][2]string) []int64 {
	t.Helper()
	if _, err := store.WriteExec(
		`INSERT OR IGNORE INTO chat_sessions (id, project_id, backend, title) VALUES (?, 0, 'builtin', '')`,
		sessionID,
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	ids := make([]int64, 0, len(turns))
	for _, turn := range turns {
		content, err := json.Marshal(map[string]any{
			"blocks": []map[string]any{{"type": "text", "text": turn[1]}},
		})
		if err != nil {
			t.Fatal(err)
		}
		id, err := AddChatMessage("/tmp/p", "builtin", sessionID, turn[0], string(content), nil, false, "")
		if err != nil {
			t.Fatalf("seed message: %v", err)
		}
		ids = append(ids, id)
	}
	return ids
}

// TestBuildBuiltinHistory_ReplaysTurnsInOrder pins the basic contract: the
// model's context is ClawBench's own transcript, in order.
func TestBuildBuiltinHistory_ReplaysTurnsInOrder(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	seedHistory(t, "s1", [][2]string{
		{"user", "what is this repo"},
		{"assistant", "a multi-end AI workbench"},
		{"user", "where is the entry point"},
		{"assistant", "cmd/server/main.go"},
	})

	got := buildBuiltinHistory("s1", 0, builtinSummary{})
	if len(got) != 4 {
		t.Fatalf("expected 4 turns, got %d", len(got))
	}
	if got[0].Role != roleUser || got[0].Text != "what is this repo" {
		t.Fatalf("first turn wrong: %+v", got[0])
	}
	if got[3].Role != roleAssistant || segmentText(got[3]) != "cmd/server/main.go" {
		t.Fatalf("last turn wrong: %+v", got[3])
	}
}

// TestBuildBuiltinHistory_ExcludesCurrentTurn pins the boundary that keeps the
// prompt from appearing twice.
//
// The user message is persisted BEFORE the request is built, so a history that
// included it would hand the model the same question twice (once as history,
// once as the prompt). The model then answers a doubled instruction, which
// reads to the user as the agent "repeating the question back".
func TestBuildBuiltinHistory_ExcludesCurrentTurn(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	seedHistory(t, "s5", [][2]string{
		{"user", "first question"},
		{"assistant", "first answer"},
		{"user", "current question"},
	})

	// Find the current message's id, as the handler would after persisting it.
	var currentID int64
	if err := store.ReadDB().QueryRow(
		"SELECT id FROM chat_history WHERE session_id = ? AND content LIKE ? ORDER BY id DESC LIMIT 1",
		"s5", "%current question%",
	).Scan(&currentID); err != nil {
		t.Fatalf("find current message: %v", err)
	}

	got := buildBuiltinHistory("s5", currentID, builtinSummary{})
	if len(got) != 2 {
		t.Fatalf("expected only the two prior turns, got %d: %+v", len(got), got)
	}
	for _, m := range got {
		if strings.Contains(m.Text, "current question") {
			t.Fatal("the current turn must not be replayed as history")
		}
	}

	// Without the boundary (a caller that forgot to pass it) the current
	// message IS included — the documented degradation, asserted so a future
	// reader knows it is intentional rather than a silent bug.
	all := buildBuiltinHistory("s5", 0, builtinSummary{})
	if len(all) != 3 {
		t.Fatalf("without a boundary the history includes the current turn, got %d", len(all))
	}
}

// TestBuildBuiltinHistory_EmptyForNewSession pins that a brand-new session
// replays nothing rather than a header.
func TestBuildBuiltinHistory_EmptyForNewSession(t *testing.T) {
	setupTestDBForBuiltinHistory(t)
	if got := buildBuiltinHistory("nope", 0, builtinSummary{}); got != nil {
		t.Fatalf("expected no history, got %+v", got)
	}
	if got := buildBuiltinHistory("", 0, builtinSummary{}); got != nil {
		t.Fatalf("an empty session id must yield nothing, got %+v", got)
	}
}

// TestBuildBuiltinHistory_AnnouncesTruncation pins that the model is told
// earlier turns exist but were dropped.
//
// Without the notice the model treats the visible window as the whole
// conversation and confidently answers "you never mentioned that" about a turn
// that exists.
func TestBuildBuiltinHistory_AnnouncesTruncation(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	// Each turn is ~1000 tokens of Chinese; 60 turns exceed the 40k budget.
	long := strings.Repeat("测", 1000)
	turns := make([][2]string, 0, 60)
	for i := range 60 {
		role := roleUser
		if i%2 == 1 {
			role = roleAssistant
		}
		turns = append(turns, [2]string{role, long})
	}
	seedHistory(t, "s2", turns)

	got := buildBuiltinHistory("s2", 0, builtinSummary{})
	if len(got) == 0 {
		t.Fatal("expected a truncated window, got nothing")
	}
	if !strings.Contains(got[0].Text, "Earlier conversation omitted") {
		head := got[0].Text
		if len(head) > 60 {
			head = head[:60]
		}
		t.Fatalf("the first entry must announce the truncation, got %q", head)
	}
	// The most recent turns must survive: that is what the next reply depends on.
	if len(got) < 10 {
		t.Fatalf("the tail must be kept, got only %d entries", len(got))
	}
}

// TestBuildBuiltinHistory_StaysWithinBudget pins the actual bound, which is
// what keeps a long session from overflowing the model's window.
func TestBuildBuiltinHistory_StaysWithinBudget(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	// Chinese is ~1 token per rune, so this is a real token-sized fixture.
	long := strings.Repeat("测", 2000)
	turns := make([][2]string, 0, 50)
	for range 50 {
		turns = append(turns, [2]string{roleUser, long})
	}
	seedHistory(t, "s3", turns)

	const budget = 5000
	got := buildBuiltinHistoryWithBudget("s3", 0, builtinSummary{}, budget)
	total := 0
	for _, m := range got {
		total += compaction.EstimateTokens(m.Text)
	}
	// The budget plus the one-message overshoot allowance and the notice.
	if total > budget+2000 {
		t.Fatalf("history must stay within the budget, got %d tokens", total)
	}
	if len(got) >= 50 {
		t.Fatalf("the oldest turns must be dropped, got all %d", len(got))
	}
}

// TestBuildBuiltinHistory_KeepsToolEvidence pins the core of the fix: a tool
// turn is replayed with the calls and their outputs, not as prose.
func TestBuildBuiltinHistory_KeepsToolEvidence(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"type": "text", "text": "let me check"},
			{"type": "tool_use", "name": "read", "id": "c1"},
		},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s8", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := UpsertToolCall(msgID, "s8", "c1", "read",
		json.RawMessage(`{"file_path":"a.go"}`), "package a", "success", "read a.go", true, 12); err != nil {
		t.Fatal(err)
	}

	got := buildBuiltinHistory("s8", 0, builtinSummary{})
	if len(got) != 1 {
		t.Fatalf("expected one turn, got %d: %+v", len(got), got)
	}
	tools := segmentTools(got[0])
	if len(tools) != 1 {
		t.Fatalf("the tool call must ride the turn, got %+v", tools)
	}
	tool := tools[0]
	if tool.ID != "c1" || tool.Name != "read" || tool.Output != "package a" {
		t.Fatalf("the call must keep id/name/output, got %+v", tool)
	}
}

// TestBuildBuiltinHistory_CutsStepsInOrder pins that a stored turn is cut where
// its blocks say, not into "text first, calls after": the order is the only
// record of what the model did when, and flattening it taught the model to write
// a whole turn before acting.
func TestBuildBuiltinHistory_CutsStepsInOrder(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"type": "text", "text": "先看现状"},
			{"type": "tool_use", "name": "read", "id": "c1"},
			{"type": "text", "text": "改好了"},
			{"type": "tool_use", "name": "bash", "id": "c2"},
			{"type": "text", "text": "全部完成"},
		},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s-steps", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, name string }{{"c1", "read"}, {"c2", "bash"}} {
		if err := UpsertToolCall(msgID, "s-steps", c.id, c.name,
			json.RawMessage(`{}`), "ok", "success", "", true, 0); err != nil {
			t.Fatal(err)
		}
	}

	got := buildBuiltinHistory("s-steps", 0, builtinSummary{})
	if len(got) != 1 {
		t.Fatalf("expected one turn, got %d: %+v", len(got), got)
	}
	segs := got[0].Segments
	if len(segs) != 3 {
		t.Fatalf("expected three steps, got %d: %+v", len(segs), segs)
	}
	for i, want := range []struct{ text, tool string }{
		{"先看现状", "c1"},
		{"改好了", "c2"},
		{"全部完成", ""},
	} {
		if segs[i].Text != want.text {
			t.Fatalf("step %d text = %q, want %q", i, segs[i].Text, want.text)
		}
		switch {
		case want.tool == "" && len(segs[i].Tools) != 0:
			t.Fatalf("step %d must have no call, got %+v", i, segs[i].Tools)
		case want.tool != "" && (len(segs[i].Tools) != 1 || segs[i].Tools[0].ID != want.tool):
			t.Fatalf("step %d must carry %q, got %+v", i, want.tool, segs[i].Tools)
		}
	}
}

// TestBuildBuiltinHistory_UnansweredCallDoesNotSplitNarration pins that a step
// is only cut at a call the model actually made. A call that was cancelled (or
// belongs to a sub-agent) is dropped, and the narration on both sides of it
// must stay in ONE step — otherwise the model sees a bare "said something, did
// nothing" message, which is the shape this replay exists to stop teaching.
func TestBuildBuiltinHistory_UnansweredCallDoesNotSplitNarration(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"type": "text", "text": "第一段"},
			{"type": "tool_use", "name": "read", "id": "c1"},
			{"type": "text", "text": "第二段"},
			{"type": "tool_use", "name": "read", "id": "c2"}, // cancelled
			{"type": "text", "text": "第三段"},
			{"type": "tool_use", "name": "bash", "id": "c3"},
			{"type": "text", "text": "收尾"},
		},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s-split", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, name string
		done     bool
	}{{"c1", "read", true}, {"c2", "read", false}, {"c3", "bash", true}} {
		status := "success"
		if !c.done {
			status = "cancelled"
		}
		if err := UpsertToolCall(msgID, "s-split", c.id, c.name,
			json.RawMessage(`{}`), "ok", status, "", c.done, 0); err != nil {
			t.Fatal(err)
		}
	}

	got := buildBuiltinHistory("s-split", 0, builtinSummary{})
	if len(got) != 1 {
		t.Fatalf("expected one turn, got %d: %+v", len(got), got)
	}
	segs := got[0].Segments
	if len(segs) != 3 {
		t.Fatalf("expected three steps, got %d: %+v", len(segs), segs)
	}
	if segs[1].Text != "第二段\n\n第三段" || len(segs[1].Tools) != 1 || segs[1].Tools[0].ID != "c3" {
		t.Fatalf("narration around a dropped call must stay one step, got %+v", segs[1])
	}
	// The invariant the flattening bug taught the model to break: only the
	// closing step may exist without a call.
	for i, s := range segs[:len(segs)-1] {
		if len(s.Tools) == 0 {
			t.Fatalf("step %d says %q but calls nothing; only the closing step may do that", i, s.Text)
		}
	}
}

// TestBuildBuiltinHistory_TruncatesOversizedTurn pins the last-resort budget:
// when one turn alone exceeds the whole budget it is kept and cut, not dropped.
// Assistant turns carry their text per step, so the cut has to reach the steps
// — a top-level truncation would silently do nothing.
func TestBuildBuiltinHistory_TruncatesOversizedTurn(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	long := strings.Repeat("长", 200)
	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"type": "text", "text": long},
			{"type": "tool_use", "name": "bash", "id": "c1"},
			{"type": "text", "text": long},
			{"type": "tool_use", "name": "bash", "id": "c2"},
		},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s-big", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"c1", "c2"} {
		if err := UpsertToolCall(msgID, "s-big", id, "bash",
			json.RawMessage(`{}`), "ok", "success", "", true, 0); err != nil {
			t.Fatal(err)
		}
	}

	got := buildBuiltinHistoryWithBudget("s-big", 0, builtinSummary{}, 30)
	if len(got) != 1 {
		t.Fatalf("an oversized newest turn must be kept, got %d turns", len(got))
	}
	segs := got[0].Segments
	if len(segs) != 2 {
		t.Fatalf("expected two steps, got %d: %+v", len(segs), segs)
	}
	if !strings.Contains(segs[0].Text, "(truncated)") {
		t.Fatalf("the first step must be cut to the budget, got %q", segs[0].Text)
	}
	if segs[1].Text != "" {
		t.Fatalf("the tail that no longer fits must be emptied, got %q", segs[1].Text)
	}
	// The calls stay: they are the evidence, and the pairing must remain valid.
	if len(segs[0].Tools) != 1 || len(segs[1].Tools) != 1 {
		t.Fatalf("calls must survive truncation, got %+v", segs)
	}
}

// A user turn keeps a single body of text, so the cut is a plain prefix.
func TestTruncateTurnText_UserTurnKeepsItsHead(t *testing.T) {
	turn := builtinTurn{role: roleUser, text: strings.Repeat("长", 100)}
	truncateTurnText(&turn, 10)
	if !strings.HasPrefix(turn.text, strings.Repeat("长", 10)) || !strings.HasSuffix(turn.text, "(truncated)") {
		t.Fatalf("a user turn must be cut to the budget, got %q", turn.text)
	}
}

// TestBuildBuiltinHistory_ReplaysQuestionCardsAsText pins the fix for the
// repeated "提问 ✕" card: the card is stored as a done tool call named
// AskUserQuestion, but this backend has no such tool. Replaying it taught the
// model to call it, so the card must come back as text and never as a call.
//
// The text must be the block the system prompt tells the model to write, not a
// prose paraphrase: a paraphrase is a second example of "what a card looks
// like", and the model copied that one instead.
func TestBuildBuiltinHistory_ReplaysQuestionCardsAsText(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"type": "text", "text": "这条得你先定。"},
			{"type": "tool_use", "name": "AskUserQuestion", "id": "ask-1"},
		},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s-card", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	cardInput := `{"questions":[{"header":"这份 PPT 给谁看","multiSelect":false,` +
		`"options":[{"label":"你自己讲课用","description":"当提词板"},{"label":"发给学员"}]}]}`
	if err := UpsertToolCall(msgID, "s-card", "ask-1", "AskUserQuestion",
		json.RawMessage(cardInput), "", "", "", true, 0); err != nil {
		t.Fatal(err)
	}

	got := buildBuiltinHistory("s-card", 0, builtinSummary{})
	if len(got) != 1 {
		t.Fatalf("expected one turn, got %d: %+v", len(got), got)
	}
	if tools := segmentTools(got[0]); len(tools) != 0 {
		t.Fatalf("a card must not be replayed as a tool call, got %+v", tools)
	}
	text := segmentText(got[0])
	if strings.Contains(text, "AskUserQuestion") {
		t.Fatalf("the tool name must not reach the model, got %q", text)
	}
	if strings.Contains(text, "I asked the user") {
		t.Fatalf("a card must replay as a tag block, not as prose, got %q", text)
	}
	for _, want := range []string{
		"```cb-card",
		`"card":"ask"`,
		`"header":"这份 PPT 给谁看"`,
		`"label":"你自己讲课用"`,
		`"description":"当提词板"`,
		`"label":"发给学员"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the card must replay as the ask card block, missing %q in %q", want, text)
		}
	}
}

// A persisted ask card block (the current shape) replays as the same cb-card
// fence, at the point in the turn where it was written, and never as a tool call.
func TestBuildBuiltinHistory_ReplaysAskCardBlock(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"type": "text", "text": "这条得你先定。"},
			{
				"type": "card", "id": "card-9-1", "name": "ask", "text": "等待你的回答", "done": true,
				"input": map[string]any{"questions": []any{
					map[string]any{
						"id": "q1", "question": "选哪个？", "multiSelect": false,
						"options": []any{map[string]any{"label": "甲"}, map[string]any{"label": "乙"}},
					},
				}},
			},
		},
	})
	if _, err := AddChatMessage("/tmp/p", "builtin", "s-card-block", roleAssistant, string(content), nil, false, ""); err != nil {
		t.Fatal(err)
	}

	got := buildBuiltinHistory("s-card-block", 0, builtinSummary{})
	if len(got) != 1 {
		t.Fatalf("expected one turn, got %d: %+v", len(got), got)
	}
	if tools := segmentTools(got[0]); len(tools) != 0 {
		t.Fatalf("an ask card must not become a tool call, got %+v", tools)
	}
	text := segmentText(got[0])
	if !strings.Contains(text, "```cb-card") || !strings.Contains(text, `"question":"选哪个？"`) {
		t.Fatalf("the ask card block must replay as a fence, got %q", text)
	}
}

// The block must be something the model could legally have written: parsing the
// replayed text back yields the same question. Otherwise the "example" teaches a
// shape the parser rejects.
func TestBuildBuiltinHistory_ReplayedCardParsesBack(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{{"type": "tool_use", "name": "AskUserQuestion", "id": "ask-3"}},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s-card2", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	cardInput := `{"questions":[{"header":"选哪个","multiSelect":true,"question":"两种都可以，你定。",` +
		`"options":[{"label":"甲","description":"快"},{"label":"乙"}]}]}`
	if err := UpsertToolCall(msgID, "s-card2", "ask-3", "AskUserQuestion",
		json.RawMessage(cardInput), "", "", "", true, 0); err != nil {
		t.Fatal(err)
	}

	text := segmentText(buildBuiltinHistory("s-card2", 0, builtinSummary{})[0])
	matches := cardkit.Extract(text)
	if len(matches) != 1 || !matches[0].Parsed {
		t.Fatalf("the replayed card must parse back through cardkit, got %+v (%q)", matches, text)
	}
	items := cardtext.QuestionsFromData(matches[0].Attrs)
	if len(items) != 1 {
		t.Fatalf("the replayed card must parse back as one question, got %d (%q)", len(items), text)
	}
	it := items[0]
	if it.Header != "选哪个" || it.Question != "两种都可以，你定。" || !it.MultiSelect {
		t.Fatalf("header/question/multiSelect lost in the round trip: %+v", it)
	}
	if len(it.Options) != 2 || it.Options[0].Label != "甲" || it.Options[0].Description != "快" {
		t.Fatalf("options lost in the round trip: %+v", it.Options)
	}
}

// TestBuildBuiltinHistory_DropsPermissionCards pins that an approval card,
// whose input is another tool's request rather than a question, is dropped
// without leaving an empty turn behind.
func TestBuildBuiltinHistory_DropsPermissionCards(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{{"type": "tool_use", "name": "PermissionApproval", "id": "ask-2"}},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s-perm", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := UpsertToolCall(msgID, "s-perm", "ask-2", "PermissionApproval",
		json.RawMessage(`{"tool":"bash"}`), "", "success", "", true, 0); err != nil {
		t.Fatal(err)
	}

	if got := buildBuiltinHistory("s-perm", 0, builtinSummary{}); len(got) != 0 {
		t.Fatalf("a bare approval card must not become a turn, got %+v", got)
	}
}

// TestBuildBuiltinHistory_SkipsUnansweredTools pins the pairing rule: a
// tool_use with no completed result is dropped, because both wire protocols
// reject an unanswered call.
func TestBuildBuiltinHistory_SkipsUnansweredTools(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{{"type": "tool_use", "name": "read", "id": "c1"}},
	})
	msgID, err := AddChatMessage("/tmp/p", "builtin", "s9", roleAssistant, string(content), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	// Not done: the turn was cancelled mid-call.
	if err := UpsertToolCall(msgID, "s9", "c1", "read",
		json.RawMessage(`{}`), "", "", "", false, 0); err != nil {
		t.Fatal(err)
	}

	if got := buildBuiltinHistory("s9", 0, builtinSummary{}); len(got) != 0 {
		t.Fatalf("an unanswered call must not be replayed, got %+v", got)
	}
}

// TestBuildBuiltinHistory_SkipsNonTextTurns pins that a turn with no renderable
// text and no completed tool call does not produce an empty message (which some
// APIs reject).
func TestBuildBuiltinHistory_SkipsNonTextTurns(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	// A tool-only assistant turn with no stored call: nothing to replay.
	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{{"type": "tool_use", "name": "read", "id": "c1"}},
	})
	if _, err := AddChatMessage("/tmp/p", "builtin", "s4", roleAssistant, string(content), nil, false, ""); err != nil {
		t.Fatal(err)
	}

	if got := buildBuiltinHistory("s4", 0, builtinSummary{}); len(got) != 0 {
		t.Fatalf("a turn with neither text nor a completed call must not be replayed, got %+v", got)
	}
}

// TestBuildBuiltinHistory_SkipsMessagesTheSummaryCovers pins the boundary that
// makes compaction happen ONCE.
//
// Without it, every turn would replay the same history, compact it again, and
// store a new summary — a model call per turn that also degrades the facts each
// time (a summary of a summary).
func TestBuildBuiltinHistory_SkipsMessagesTheSummaryCovers(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	seedHistory(t, "s6", [][2]string{
		{"user", "old question one"},
		{"assistant", "old answer one"},
		{"user", "old question two"},
		{"assistant", "old answer two"},
		{"user", "new question"},
		{"assistant", "new answer"},
	})

	// The summary covers everything up to and including "old answer two".
	var boundary int64
	if err := store.ReadDB().QueryRow(
		"SELECT id FROM chat_history WHERE session_id = ? AND content LIKE ? ORDER BY id DESC LIMIT 1",
		"s6", "%old answer two%",
	).Scan(&boundary); err != nil {
		t.Fatalf("find boundary: %v", err)
	}

	got := buildBuiltinHistory("s6", 0, builtinSummary{Text: "sum", UpToMessageID: boundary})
	if len(got) != 2 {
		t.Fatalf("only the messages after the summary must be replayed, got %d: %+v", len(got), got)
	}
	for _, m := range got {
		if strings.Contains(segmentText(m), "old ") {
			t.Fatalf("a covered message must not be replayed, got %q", segmentText(m))
		}
	}
	if !strings.Contains(segmentText(got[0]), "new question") {
		t.Fatalf("the newest turns must survive, got %+v", got)
	}
}

// TestBuildBuiltinHistory_ZeroBoundaryReplaysEverything pins the "never
// compacted" state: a summary with no boundary is not a summary.
func TestBuildBuiltinHistory_ZeroBoundaryReplaysEverything(t *testing.T) {
	setupTestDBForBuiltinHistory(t)
	seedHistory(t, "s7", [][2]string{
		{"user", "q1"}, {"assistant", "a1"},
	})

	got := buildBuiltinHistory("s7", 0, builtinSummary{})
	if len(got) != 2 {
		t.Fatalf("expected the full history, got %d", len(got))
	}
}

// TestLastCoveredMessageID pins the boundary computation.
func TestLastCoveredMessageID(t *testing.T) {
	setupTestDBForBuiltinHistory(t)
	seedHistory(t, "s8", [][2]string{
		{"user", "q1"}, {"assistant", "a1"}, {"user", "q2"},
	})

	var newest int64
	if err := store.ReadDB().QueryRow(
		"SELECT MAX(id) FROM chat_history WHERE session_id = ?", "s8",
	).Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if got := lastCoveredMessageID("s8", 0); got != newest {
		t.Fatalf("expected the newest id %d, got %d", newest, got)
	}
	// A boundary excludes the message it points at (that message is this turn's
	// own user message, which is not part of the history).
	if got := lastCoveredMessageID("s8", newest); got >= newest {
		t.Fatalf("a before-id must exclude that message, got %d for before %d", got, newest)
	}
	if got := lastCoveredMessageID("unknown-session", 0); got != 0 {
		t.Fatalf("an unknown session must yield 0, got %d", got)
	}
}

// TestBuiltinSummaryRoundTrip pins that the summary and its boundary survive the
// storage layer together.
func TestBuiltinSummaryRoundTrip(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	// The row must exist for context_state to be patchable.
	seedHistory(t, "s9", [][2]string{{"user", "q"}})

	want := builtinSummary{Text: "the user wants X", UpToMessageID: 42}
	SetBuiltinSummary("s9", want)

	got := GetBuiltinSummary("s9")
	if got.Text != want.Text || got.UpToMessageID != want.UpToMessageID {
		t.Fatalf("round trip mismatch: got %+v, want %+v", got, want)
	}

	// An unknown session reads as "never compacted", not as a partial value.
	if s := GetBuiltinSummary("nope"); s.Text != "" || s.UpToMessageID != 0 {
		t.Fatalf("an unknown session must read as empty, got %+v", s)
	}
	// An empty summary must not be written (it would mark a boundary with
	// nothing behind it, silently dropping history).
	SetBuiltinSummary("s9", builtinSummary{Text: "  ", UpToMessageID: 99})
	if s := GetBuiltinSummary("s9"); s.UpToMessageID == 99 {
		t.Fatal("an empty summary must not be stored")
	}
}

// TestBuildChatRequest_BuiltinSkipsForkInjection pins the bug that made
// compaction loop forever.
//
// A self-hosted backend replays history as real messages. If the fork-context
// path also ran, the same history arrived TWICE — once as a rendered "previous
// conversation" block (the larger of the two), once as messages. Every turn then
// re-overflowed the window and compacted again, so the agent paid a summary call
// per turn and never got under the limit.
func TestBuildChatRequest_BuiltinSkipsForkInjection(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	seedHistory(t, "fork-sess", [][2]string{
		{"user", "first question"},
		{"assistant", "first answer"},
	})

	req := BuildChatRequest("next question", "fork-sess", "/tmp/p", builtinBackendID,
		builtinBackendID, "", "", "", "/tmp/p", false)

	if req.ForkContext != "" {
		t.Fatalf("the built-in backend must not receive fork context (it replays history instead), got %d chars",
			len(req.ForkContext))
	}
	if len(req.History) != 2 {
		t.Fatalf("the history must be replayed as messages, got %d", len(req.History))
	}
}

// TestBuildChatRequest_BuiltinCompactCommand pins the manual "/compact" path
// for the built-in agent.
//
// The in-process agent has no slash-command channel: without this flag the text
// reached the model as prose and nothing was compacted, leaving no way to
// compact a session that sits under the 75% gate while the endpoint is already
// refusing its prompt.
func TestBuildChatRequest_BuiltinCompactCommand(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	seedHistory(t, "compact-sess", [][2]string{
		{"user", "first question"},
		{"assistant", "first answer"},
	})

	req := BuildChatRequest("/compact", "compact-sess", "/tmp/p", builtinBackendID,
		builtinBackendID, "", "", "", "/tmp/p", false)
	if !req.ForceCompact {
		t.Fatal("a /compact message must set ForceCompact for the built-in agent")
	}

	// An ordinary message must NOT set it, or every turn would pay for a
	// summary call.
	plain := BuildChatRequest("next question", "compact-sess", "/tmp/p", builtinBackendID,
		builtinBackendID, "", "", "", "/tmp/p", false)
	if plain.ForceCompact {
		t.Fatal("an ordinary message must not force compaction")
	}

	// The words after "/compact" focus the summary (pi's customInstructions)
	// and must ride the request instead of being dropped.
	focused := BuildChatRequest("/compact keep the API notes", "compact-sess", "/tmp/p", builtinBackendID,
		builtinBackendID, "", "", "", "/tmp/p", false)
	if !focused.ForceCompact {
		t.Fatal("a focused /compact message must still force compaction")
	}
	if focused.CompactInstructions != "keep the API notes" {
		t.Fatalf("the /compact focus must ride the request, got %q", focused.CompactInstructions)
	}
	// A plain /compact has no focus.
	if req.CompactInstructions != "" {
		t.Fatalf("a bare /compact must carry no focus, got %q", req.CompactInstructions)
	}
}

// TestBuildChatRequest_ExternalBackendKeepsForkInjection pins the other side:
// every external CLI still needs the rendered block, because it has no way to
// read our rows.
func TestBuildChatRequest_ExternalBackendKeepsForkInjection(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	seedHistory(t, "fork-ext", [][2]string{
		{"user", "first question"},
		{"assistant", "first answer"},
	})

	req := BuildChatRequest("next question", "fork-ext", "/tmp/p", "claude",
		"claude", "", "", "", "/tmp/p", false)

	if len(req.History) != 0 {
		t.Fatalf("an external backend must not receive replayed history, got %d", len(req.History))
	}
}

// TestBuiltinHistoryEnabled pins that only the built-in backend replays
// history. Every external backend keeps its own transcript and resumes it by
// id; replaying ours would duplicate the conversation.
func TestBuiltinHistoryEnabled(t *testing.T) {
	if !builtinHistoryEnabled("builtin") {
		t.Fatal("the built-in backend must replay history")
	}
	for _, other := range []string{"claude", "codebuddy", "pi", "opencode", ""} {
		if builtinHistoryEnabled(other) {
			t.Fatalf("%q must not replay history", other)
		}
	}
}

// TestBuiltinBackendIDMatchesSpec pins the duplicated constant against the
// registered backend, so a rename cannot leave history silently disabled.
func TestBuiltinBackendIDMatchesSpec(t *testing.T) {
	if model.FindSpecByBackend(builtinBackendID) == nil {
		t.Fatalf("no backend is registered as %q; the constant has drifted from the plugin id",
			builtinBackendID)
	}
}

// A background-only fork (group / workflow node source) copied NO rows: the
// built-in backend has nothing to replay, so the stored background must still
// reach it as its own user message — the same text an external backend gets
// prepended to its prompt.
func TestBuildChatRequest_BuiltinReceivesStoredForkBackground(t *testing.T) {
	setupTestDBForBuiltinHistory(t)

	if _, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type) VALUES (?, 1, 'builtin', 'T', '', 'default', '', 'chat')",
		"sess-bg-builtin",
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	SetForkContext("sess-bg-builtin", "历史正文XYZ")

	req := BuildChatRequest("新问题", "sess-bg-builtin", "/tmp/p", builtinBackendID,
		builtinBackendID, "", "", "", "/tmp/p", false)
	if !strings.Contains(req.ForkContext, "历史正文XYZ") {
		t.Fatalf("the built-in backend must receive the stored fork background, got %q", req.ForkContext)
	}
	if len(req.History) != 0 {
		t.Fatalf("no rows were copied, so there is nothing to replay, got %d", len(req.History))
	}
}
