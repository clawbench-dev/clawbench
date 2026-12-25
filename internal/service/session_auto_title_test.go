package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/store"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/testfixtures"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupAutoRenameTest prepares a DB + WS manager and a fake OpenAI-compatible
// summary server that returns titleBody. It restores global config and the WS
// manager on cleanup so tests do not leak into each other.
func setupAutoRenameTest(t *testing.T, handler http.HandlerFunc) (*httptest.Server, func()) {
	t.Helper()
	srv := httptest.NewServer(handler)
	_, cleanup := setupRecommendTest(t)
	return srv, func() {
		srv.Close()
		cleanup()
	}
}

// titleServer returns a summary server that always answers with body.
func titleServer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

// testProjectID is the projects.id these fixtures attach their rows to. It is
// registered on demand so a path -> id lookup finds a real project: several
// assertions read the project path back out through the registry.
const testProjectID = 1

// testProjectPath is the canonical path testProjectID maps to. It is
// canonicalized because the registry stores canonical paths and the accessors
// resolve a project_id back to that form — on Windows filepath.Abs("/test") is
// a drive-rooted path, not "/test".
var testProjectPath = store.NormalizeProjectPath("/test")

// ensureTestProject registers testProjectPath in the projects registry, so
// fixtures that store project_id = testProjectID can resolve it back to a path.
func ensureTestProject(t *testing.T) {
	t.Helper()
	_, err := store.WriteExec(
		"INSERT INTO projects (id, path) VALUES (?, ?) ON CONFLICT(id) DO NOTHING",
		testProjectID, testProjectPath,
	)
	require.NoError(t, err)
}

func insertSessionWithTitle(t *testing.T, sessionID, title, source string) {
	t.Helper()
	ensureTestProject(t)
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, title_source) VALUES (?, ?, 'claude', ?, ?)",
		sessionID, testProjectID, title, source,
	)
	require.NoError(t, err)
}

func insertAutoRenameUserMessage(t *testing.T, id int64, sessionID, content string) {
	t.Helper()
	ensureTestProject(t)
	_, err := store.WriteExec(
		"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (?, ?, 'user', ?, ?, 0)",
		id, testProjectID, content, sessionID,
	)
	require.NoError(t, err)
}

func insertAutoRenameUserMessageWithFiles(t *testing.T, id int64, sessionID, content, filesJSON string) {
	t.Helper()
	ensureTestProject(t)
	_, err := store.WriteExec(
		"INSERT INTO chat_history (id, project_id, role, content, files, session_id, streaming) VALUES (?, ?, 'user', ?, ?, ?, 0)",
		id, testProjectID, content, filesJSON, sessionID,
	)
	require.NoError(t, err)
}

func sessionTitleOf(t *testing.T, sessionID string) string {
	t.Helper()
	var title string
	require.NoError(t, store.ReadDB().QueryRow("SELECT title FROM chat_sessions WHERE id = ?", sessionID).Scan(&title))
	return title
}

// ── CollectSessionUserMessages ──

// A fork/continued session has its source history copied in, so the whole
// history at titling time IS "old messages + the new one" — no special-casing.
func TestCollectSessionUserMessages_IncludesCopiedHistory(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-collect", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 101, "sess-collect", "继承来的旧问题")
	insertAutoRenameUserMessage(t, 102, "sess-collect", "分支上的新问题")
	insertAutoRenameUserMessage(t, 103, "sess-collect", "internal result")
	_, err := store.WriteExec(`UPDATE chat_history SET source = 'delegate' WHERE id = 103`)
	require.NoError(t, err)

	got := CollectSessionUserMessages("sess-collect", "")
	assert.Equal(t, []string{"继承来的旧问题", "分支上的新问题"}, got)
}

// A queued first message is not in chat_history yet, so it must be appended via
// extraText — otherwise the AI would have nothing to summarize.
func TestCollectSessionUserMessages_AppendsExtraText(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-collect-extra", "t", TitleSourcePlaceholder)

	got := CollectSessionUserMessages("sess-collect-extra", "排队中的第一条")
	assert.Equal(t, []string{"排队中的第一条"}, got)
}

// extraText equal to the last stored message must not be duplicated: on the
// normal send path the message is already persisted, and it is passed as the
// trigger text too.
func TestCollectSessionUserMessages_DedupesTrailingExtraText(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-collect-dup", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 111, "sess-collect-dup", "同一条消息")

	got := CollectSessionUserMessages("sess-collect-dup", "同一条消息")
	assert.Equal(t, []string{"同一条消息"}, got)
}

// A group user message carries the @ protocol, including `private` (密送) notes.
// The AI rename feeds these messages to a model and writes the result as the
// session TITLE — which everyone who sees the session list reads. The note must
// be stripped BEFORE it reaches the model, or the local-title strip is undone.
func TestCollectSessionUserMessages_GroupStripsPrivateNote(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/collect-group"
	if _, err := store.ProjectIDForPath(project); err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	groupID, _, err := CreateGroup(project, "G", "codebuddy", "agent-host", "Host")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	insertAutoRenameUserMessage(t, 201, groupID,
		`<clawbench-mention targets="A"></clawbench-mention> <clawbench-mention targets="A" private>你的词是西瓜</clawbench-mention> 大家聊聊`)

	got := CollectSessionUserMessages(groupID, "")
	require.Len(t, got, 1)
	assert.NotContains(t, got[0], "你的词是西瓜", "a private note must never reach the title model")
	assert.NotContains(t, got[0], "clawbench-mention")
	assert.Contains(t, got[0], "大家聊聊")
}

// The extraText (a queued, not-yet-persisted first message) goes through the
// same strip — it is the one path the DB rows do not cover.
func TestCollectSessionUserMessages_GroupStripsPrivateNoteInExtraText(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/collect-group-extra"
	if _, err := store.ProjectIDForPath(project); err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	groupID, _, err := CreateGroup(project, "G", "codebuddy", "agent-host", "Host")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	got := CollectSessionUserMessages(groupID,
		`<clawbench-mention targets="A" private>排队中的秘密</clawbench-mention> 请开始`)
	require.Len(t, got, 1)
	assert.NotContains(t, got[0], "排队中的秘密")
	assert.Contains(t, got[0], "请开始")
}

// A single chat has no protocol, so a message that merely DISCUSSES the tag
// syntax keeps its text verbatim.
func TestCollectSessionUserMessages_SingleChatKeepsText(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-collect-chat", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 202, "sess-collect-chat", `看 <clawbench-mention targets="A" private>字面</clawbench-mention> 语法`)

	got := CollectSessionUserMessages("sess-collect-chat", "")
	assert.Equal(t, []string{`看 <clawbench-mention targets="A" private>字面</clawbench-mention> 语法`}, got)
}

// A message can be nothing but "修了" plus a quote, with the entire topic inside
// the quote. Feeding only the typed text to the titling model produced a real
// useless title ("简短对话片段") on a session whose subject was spelled out in
// the quoted defect list.
func TestCollectSessionUserMessages_IncludesQuoteContent(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-collect-quote", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessageWithFiles(t, 301, "sess-collect-quote", "修了",
		`[{"path":"OpenCode 额度耗尽卡死修复","kind":"quote","text":"未修的既有缺陷：\n5 处后端发 error 不带 Reason"}]`)

	got := CollectSessionUserMessages("sess-collect-quote", "")
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "修了")
	assert.Contains(t, got[0], "OpenCode 额度耗尽卡死修复", "the quote label names the source session")
	assert.Contains(t, got[0], "5 处后端发 error 不带 Reason", "the quoted body carries the topic")
}

// A whole-file / whole-issue quote has no inline text by design (the AI is meant
// to open the source itself), so the label is all the title model gets. Plain
// file attachments must NOT leak in — a filename says nothing about the topic.
func TestCollectSessionUserMessages_QuoteLabelFallbackAndNonQuoteSkipped(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-collect-quote-label", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessageWithFiles(t, 302, "sess-collect-quote-label", "看看这个",
		`[{"path":"src/a.go","isDir":false},`+
			`{"path":"产品评审会 · 纪要","kind":"quote","text":""}]`)

	got := CollectSessionUserMessages("sess-collect-quote-label", "")
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "产品评审会 · 纪要")
	assert.NotContains(t, got[0], "src/a.go", "a plain file attachment is not a topic")
}

// The queued-first-message path hands the message over as trigger content
// instead of reading it from the DB, so the quote has to be composed there too —
// otherwise a queued quote-only message titles as badly as the stored one did.
func TestUserMessageTitleText_ComposesQuoteForTrigger(t *testing.T) {
	files := []model.FileEntry{{Path: "缺陷清单", Kind: "quote", Text: "5 处 error 不带 Reason"}}

	got := userMessageTitleText("修了", files)
	assert.Contains(t, got, "修了")
	assert.Contains(t, got, "缺陷清单")
	assert.Contains(t, got, "5 处 error 不带 Reason")

	assert.Equal(t, "只有正文", userMessageTitleText("只有正文", nil))
	assert.Equal(t, "[Quote] 缺陷清单\n5 处 error 不带 Reason", userMessageTitleText("  ", files))
}

// End to end over the real request body: the payload the titling model receives
// must contain the quoted text. This is the assertion the "自动摘要看不到引用
// 内容" report maps to — the collection tests above would still pass if the
// payload builder dropped it downstream.
func TestGenerateSessionTitleFromMessages_PayloadCarriesQuote(t *testing.T) {
	payloads := make(chan string, 1)
	srv, cleanup := setupAutoRenameTest(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		payloads <- string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"额度耗尽缺陷修复"}}]}`))
	})
	defer cleanup()

	insertSessionWithTitle(t, "sess-payload-quote", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessageWithFiles(t, 303, "sess-payload-quote", "修了",
		`[{"path":"OpenCode 额度耗尽卡死修复","kind":"quote","text":"未修的既有缺陷"}]`)
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid

	title, err := GenerateSessionTitleFromMessages(context.Background(), "sess-payload-quote", "")
	require.NoError(t, err)
	assert.Equal(t, "额度耗尽缺陷修复", title)
	assert.Contains(t, <-payloads, "未修的既有缺陷")
}

// ── GenerateSessionTitleFromMessages ──

func TestGenerateSessionTitleFromMessages_NoModelConfigured(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	model.ConfigInstance = model.Config{} // no helper_model base_url
	_, err := GenerateSessionTitleFromMessages(context.Background(), "sess-nomodel", "")
	assert.ErrorIs(t, err, livenotes.ErrSummaryModelNotConfigured)
}

func TestGenerateSessionTitleFromMessages_NoUserMessages(t *testing.T) {
	srv, cleanup := setupAutoRenameTest(t, titleServer(`{"choices":[{"message":{"content":"标题"}}]}`))
	defer cleanup()

	insertSessionWithTitle(t, "sess-empty", "t", TitleSourcePlaceholder)
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid

	_, err := GenerateSessionTitleFromMessages(context.Background(), "sess-empty", "")
	assert.ErrorIs(t, err, ErrNoUserMessages)
}

func TestGenerateSessionTitleFromMessages_ReturnsModelTitle(t *testing.T) {
	srv, cleanup := setupAutoRenameTest(t, titleServer(`{"choices":[{"message":{"content":"修复登录超时"}}]}`))
	defer cleanup()

	insertSessionWithTitle(t, "sess-gen", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 121, "sess-gen", "登录总是超时")
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid

	title, err := GenerateSessionTitleFromMessages(context.Background(), "sess-gen", "")
	require.NoError(t, err)
	assert.Equal(t, "修复登录超时", title)
}

// ── SetSessionTitleAutoIfNotCustom (overwrite guard) ──

func TestSetSessionTitleAutoIfNotCustom_OverwritesPlaceholderAndAuto(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	for _, source := range []string{TitleSourcePlaceholder, TitleSourceAuto, ""} {
		sid := "sess-guard-" + source
		insertSessionWithTitle(t, sid, "旧标题", source)
		applied, err := SetSessionTitleAutoIfNotCustom(sid, "AI 标题")
		require.NoError(t, err)
		assert.True(t, applied, "source %q must be overwritable", source)
		assert.Equal(t, "AI 标题", sessionTitleOf(t, sid))
	}
}

// The user renaming mid-flight writes 'custom'; the AI result must not clobber
// it. This is the race the SQL guard exists to close.
func TestSetSessionTitleAutoIfNotCustom_NeverOverwritesCustom(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-guard-custom", "用户起的名字", TitleSourceCustom)
	applied, err := SetSessionTitleAutoIfNotCustom("sess-guard-custom", "AI 标题")
	require.NoError(t, err)
	assert.False(t, applied)
	assert.Equal(t, "用户起的名字", sessionTitleOf(t, "sess-guard-custom"))
}

// ── autoRenameSession (end to end, synchronous call) ──

// A group user message carries the @ protocol, including `private` (密送) notes.
// Those must never become the session title: a note addressed to one member
// would be exposed to everyone who sees the session list.
func TestSessionTitleSourceText_GroupStripsPrivateNote(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/autotitle-group"
	if _, err := store.ProjectIDForPath(project); err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	groupID, _, err := CreateGroup(project, "G", "codebuddy", "agent-host", "Host")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	content := `<clawbench-mention targets="A"></clawbench-mention> <clawbench-mention targets="A" private>你的词是西瓜</clawbench-mention> 大家聊聊`

	tx, err := store.WriteBegin()
	require.NoError(t, err)
	defer store.WriteUnlock()
	defer tx.Rollback()

	got := sessionTitleSourceText(tx, groupID, content)
	assert.NotContains(t, got, "你的词是西瓜", "a private note must never become the title")
	assert.NotContains(t, got, "clawbench-mention", "the protocol tag must not survive")
	assert.Contains(t, got, "大家聊聊", "the public prose must survive")
}

// A single chat has no protocol, so a message that merely DISCUSSES the tag
// syntax keeps its text verbatim.
func TestSessionTitleSourceText_SingleChatKeepsText(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/autotitle-chat"
	if _, err := store.ProjectIDForPath(project); err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	chatID, err := CreateSession(project, "codebuddy", "t", "agent-x", "", "default", "chat")
	require.NoError(t, err)
	content := `看这个 <clawbench-mention targets="A" private>字面</clawbench-mention> 语法`

	tx, err := store.WriteBegin()
	require.NoError(t, err)
	defer store.WriteUnlock()
	defer tx.Rollback()

	got := sessionTitleSourceText(tx, chatID, content)
	assert.Equal(t, content, got)
}

func TestAutoRenameSession_AppliesModelTitle(t *testing.T) {
	srv, cleanup := setupAutoRenameTest(t, titleServer(`{"choices":[{"message":{"content":"AI 生成的标题"}}]}`))
	defer cleanup()

	insertSessionWithTitle(t, "sess-auto", "本地标题", TitleSourceAuto)
	insertAutoRenameUserMessage(t, 131, "sess-auto", "帮我看下登录")
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ChatAutoRenameEnabled = true
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	autoRenameSession(context.Background(), "sess-auto", "帮我看下登录")
	assert.Equal(t, "AI 生成的标题", sessionTitleOf(t, "sess-auto"))
}

// A model failure must leave the local title untouched (the fallback contract).
func TestAutoRenameSession_ModelFailureKeepsLocalTitle(t *testing.T) {
	srv, cleanup := setupAutoRenameTest(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	defer cleanup()

	insertSessionWithTitle(t, "sess-auto-fail", "本地标题", TitleSourceAuto)
	insertAutoRenameUserMessage(t, 141, "sess-auto-fail", "问题")
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ChatAutoRenameEnabled = true
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	autoRenameSession(context.Background(), "sess-auto-fail", "问题")
	assert.Equal(t, "本地标题", sessionTitleOf(t, "sess-auto-fail"))
}

// A user rename that lands while the model is thinking wins; the AI title is
// discarded. Simulated by writing 'custom' before the rename runs.
func TestAutoRenameSession_UserRenameDuringCallWins(t *testing.T) {
	srv, cleanup := setupAutoRenameTest(t, titleServer(`{"choices":[{"message":{"content":"AI 标题"}}]}`))
	defer cleanup()

	insertSessionWithTitle(t, "sess-auto-race", "本地标题", TitleSourceAuto)
	insertAutoRenameUserMessage(t, 151, "sess-auto-race", "问题")
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ChatAutoRenameEnabled = true
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	// The user renames while the (fake, fast) model call is in flight.
	require.NoError(t, SetSessionTitleLocked("sess-auto-race", "用户手动改的"))
	autoRenameSession(context.Background(), "sess-auto-race", "问题")
	assert.Equal(t, "用户手动改的", sessionTitleOf(t, "sess-auto-race"))
}

// ── AutoRenameEnabled gate ──

func TestAutoRenameEnabled_RequiresToggleAndModel(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	model.ConfigInstance = model.Config{}
	model.ChatAutoRenameEnabled = false
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	assert.False(t, AutoRenameEnabled(), "off when toggle is off")

	model.ChatAutoRenameEnabled = true
	assert.False(t, AutoRenameEnabled(), "off when no summary model is configured")

	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "https://example.com", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	assert.True(t, AutoRenameEnabled())
}

// ScheduleAutoRename is a no-op when the feature is off — callers invoke it
// unconditionally after titling.
func TestScheduleAutoRename_DisabledIsNoop(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-sched-off", "本地标题", TitleSourceAuto)
	model.ConfigInstance = model.Config{}
	model.ChatAutoRenameEnabled = false
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	ScheduleAutoRename("sess-sched-off", "问题", nil)
	assert.Equal(t, "本地标题", sessionTitleOf(t, "sess-sched-off"))
}

// The fallback contract the user asked about: with the toggle ON but the shared
// helper_model model unconfigured, the local title must survive untouched. This
// is the exact "通用辅助模型未配置" case — it must degrade to the local title, not
// blank the session or error out. ScheduleAutoRename gates on AutoRenameEnabled
// (which folds in the model check) so it returns before spawning anything.
func TestScheduleAutoRename_UnconfiguredModelKeepsLocalTitle(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-sched-nomodel", "本地标题", TitleSourceAuto)
	insertAutoRenameUserMessage(t, 161, "sess-sched-nomodel", "问题")
	model.ConfigInstance = model.Config{} // no helper_model base_url
	model.ChatAutoRenameEnabled = true
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	assert.False(t, AutoRenameEnabled(), "toggle on but no model must be unusable")

	ScheduleAutoRename("sess-sched-nomodel", "问题", nil)
	assert.Equal(t, "本地标题", sessionTitleOf(t, "sess-sched-nomodel"))
}

// Even when reached directly (bypassing the ScheduleAutoRename gate), the
// rename must keep the local title if the model is unconfigured. Pins the
// GenerateSessionTitleFromMessages → ErrSummaryModelNotConfigured → early-return
// path so a future refactor cannot turn a missing model into a blank title.
func TestAutoRenameSession_UnconfiguredModelKeepsLocalTitle(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-auto-nomodel", "本地标题", TitleSourceAuto)
	insertAutoRenameUserMessage(t, 162, "sess-auto-nomodel", "问题")
	model.ConfigInstance = model.Config{} // no helper_model base_url
	model.ChatAutoRenameEnabled = true
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	autoRenameSession(context.Background(), "sess-auto-nomodel", "问题")
	assert.Equal(t, "本地标题", sessionTitleOf(t, "sess-auto-nomodel"))
}

// ── additional branch coverage ──

// A read failure must not panic and must yield no messages, so the caller
// degrades to "nothing to summarize" instead of crashing. A closed DB produces
// a real query error (a nil *sql.DB would panic inside database/sql).
func TestCollectSessionUserMessages_DBErrorReturnsNil(t *testing.T) {
	closed, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	cleanup := store.SetDBForTest(closed, closed)
	defer cleanup()

	got := CollectSessionUserMessages("sess-no-db", "extra")
	assert.Nil(t, got)
}

// Non-user rows and empty-text user rows are skipped; only real user text is
// collected. This pins the role filter and the empty-text guard.
func TestCollectSessionUserMessages_SkipsNonUserAndEmptyText(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-filter", "t", TitleSourcePlaceholder)
	// assistant row — must be skipped by the role filter
	_, err := store.WriteExec(
		"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (?, 1, 'assistant', ?, ?, 0)",
		int64(201), "assistant text", "sess-filter",
	)
	require.NoError(t, err)
	// user row whose content is whitespace-only — must be skipped by the
	// empty-text guard after trimming.
	insertAutoRenameUserMessage(t, 202, "sess-filter", "   ")
	insertAutoRenameUserMessage(t, 203, "sess-filter", "真正的问题")

	got := CollectSessionUserMessages("sess-filter", "")
	assert.Equal(t, []string{"真正的问题"}, got)
}

// IsNoUserMessagesError distinguishes the expected "nothing to summarize"
// outcome from a real model failure via errors.Is.
func TestIsNoUserMessagesError(t *testing.T) {
	assert.True(t, IsNoUserMessagesError(ErrNoUserMessages))
	assert.False(t, IsNoUserMessagesError(livenotes.ErrSummaryModelNotConfigured))
	assert.False(t, IsNoUserMessagesError(nil))
}

// A model that returns a whitespace-only title must be treated as "no title":
// the local title is kept rather than being overwritten with blanks.
func TestAutoRenameSession_BlankModelTitleKeepsLocalTitle(t *testing.T) {
	srv, cleanup := setupAutoRenameTest(t, titleServer(`{"choices":[{"message":{"content":"   "}}]}`))
	defer cleanup()

	insertSessionWithTitle(t, "sess-blank", "本地标题", TitleSourceAuto)
	insertAutoRenameUserMessage(t, 211, "sess-blank", "问题")
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ChatAutoRenameEnabled = true
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	autoRenameSession(context.Background(), "sess-blank", "问题")
	assert.Equal(t, "本地标题", sessionTitleOf(t, "sess-blank"))
}

// SetSessionTitleAutoIfNotCustom must surface a DB error rather than silently
// reporting success, so the caller's warning path is reachable.
func TestSetSessionTitleAutoIfNotCustom_DBError(t *testing.T) {
	closed, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	cleanup := store.SetDBForTest(closed, closed)
	defer cleanup()

	applied, err := SetSessionTitleAutoIfNotCustom("sess-no-db", "标题")
	assert.Error(t, err)
	assert.False(t, applied)
}

// BroadcastSessionTitleUpdate is a no-op without a WS manager (e.g. during
// tests or before the server wires one up) — it must not panic.
func TestBroadcastSessionTitleUpdate_NoManagerIsNoop(t *testing.T) {
	ws.SetManagerForTest(nil)
	assert.NotPanics(t, func() {
		BroadcastSessionTitleUpdate("sess-x", "标题")
	})
}

// With a manager installed, a title broadcast must reach a subscribed client.
func TestBroadcastSessionTitleUpdate_EmitsEvent(t *testing.T) {
	sub, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-broadcast", "旧标题", TitleSourceAuto)
	BroadcastSessionTitleUpdate("sess-broadcast", "新标题")

	evts := sub.GetBufferedEvents()
	require.NotEmpty(t, evts, "expected a session_title_update event")
	found := false
	for _, raw := range evts {
		b, err := json.Marshal(raw)
		require.NoError(t, err)
		if strings.Contains(string(b), "session_title_update") && strings.Contains(string(b), "新标题") {
			found = true
			break
		}
	}
	assert.True(t, found, "expected session_title_update carrying the new title, got %v", evts)
}

// BroadcastSessionRemoved must not panic before the WS manager is wired up.
func TestBroadcastSessionRemoved_NoManagerIsNoop(t *testing.T) {
	ws.SetManagerForTest(nil)
	assert.NotPanics(t, func() {
		BroadcastSessionRemoved("sess-x", "/proj", "")
	})
}

// A removal broadcast must carry the session id AND the project the caller
// captured: receivers use the id to recognize their own open session and the
// project to tell a same-named session in another project apart.
func TestBroadcastSessionRemoved_EmitsEventWithProject(t *testing.T) {
	sub, cleanup := setupRecommendTest(t)
	defer cleanup()

	BroadcastSessionRemoved("sess-removed", "/tmp/proj-removed", "")

	evts := sub.GetBufferedEvents()
	require.NotEmpty(t, evts, "expected a session_removed event")
	var payload ws.SessionRemovedData
	found := false
	for _, raw := range evts {
		b, err := json.Marshal(raw)
		require.NoError(t, err)
		if !strings.Contains(string(b), "session_removed") {
			continue
		}
		var msg ws.ServerMessage
		require.NoError(t, json.Unmarshal(b, &msg))
		found = true
		if data, ok := msg.Data.(map[string]any); ok {
			payload.SessionID, _ = data["session_id"].(string)
			payload.ProjectPath, _ = data["project_path"].(string)
		}
		break
	}
	require.True(t, found, "expected a session_removed event, got %v", evts)
	assert.Equal(t, "sess-removed", payload.SessionID)
	assert.Equal(t, "/tmp/proj-removed", payload.ProjectPath)
}

// When the removal emptied the project, the event must name the session the
// server created to take over, so no receiver has to invent one — that
// invention is exactly what used to leave the user with two sessions.
func TestBroadcastSessionRemoved_CarriesReplacement(t *testing.T) {
	sub, cleanup := setupRecommendTest(t)
	defer cleanup()

	BroadcastSessionRemoved("sess-removed", "/tmp/proj-removed", "sess-replacement")

	evts := sub.GetBufferedEvents()
	require.NotEmpty(t, evts, "expected a session_removed event")
	found := false
	for _, raw := range evts {
		b, err := json.Marshal(raw)
		require.NoError(t, err)
		if !strings.Contains(string(b), "session_removed") {
			continue
		}
		var msg ws.ServerMessage
		require.NoError(t, json.Unmarshal(b, &msg))
		data, ok := msg.Data.(map[string]any)
		require.True(t, ok)
		// camelCase on the wire is wrong here: the payload is Go-marshaled from
		// SessionRemovedData, so the key is its json tag.
		assert.Equal(t, "sess-replacement", data["replacement_session_id"])
		found = true
		break
	}
	require.True(t, found, "expected a session_removed event, got %v", evts)
}

// A quote with only one of the two parts still contributes what it has: the
// titler should never see an empty "[Quote]" stub.
func TestUserMessageTitleText_QuoteWithOnlyOnePart(t *testing.T) {
	bodyOnly := []model.FileEntry{{Path: "  ", Kind: "quote", Text: "只有正文"}}
	assert.Equal(t, "[Quote]\n只有正文", userMessageTitleText("", bodyOnly))

	labelOnly := []model.FileEntry{{Path: "只有标签", Kind: "quote", Text: "  "}}
	assert.Equal(t, "[Quote] 只有标签", userMessageTitleText("", labelOnly))

	// Neither part: the entry contributes nothing rather than an empty stub.
	empty := []model.FileEntry{{Path: "", Kind: "quote", Text: ""}}
	assert.Equal(t, "", userMessageTitleText("", empty))
}
