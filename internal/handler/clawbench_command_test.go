package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	userguide "clawbench/docs/user-guide"
	"clawbench/internal/apphost"
	"clawbench/internal/cardkit"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/rag"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withServerPort pins model.ServerPort for the duration of a test so the
// rendered base URL is deterministic.
func withServerPort(t *testing.T, port int) {
	t.Helper()
	orig := model.ServerPort
	model.ServerPort = port
	t.Cleanup(func() { model.ServerPort = orig })
}

// --- processClawbenchCommand tests ---

func TestProcessClawbenchCommand_ChatSearchInjects(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-chatsearch fix login bug", "/project", "session-123")
	require.NoError(t, err)

	// The endpoint reference is rendered from the embedded spec.
	assert.Contains(t, result, "historical conversation search")
	assert.Contains(t, result, "POST /api/rag/search")
	assert.Contains(t, result, "GET /api/rag/message")
	assert.Contains(t, result, "http://localhost:20000")
	// Project scoping and current-session exclusion are carried by the template.
	assert.Contains(t, result, "clawbench_project=/project")
	assert.Contains(t, result, "session-123")
	// Returns ONLY the template; the caller prepends it to a prompt that already
	// contains the user's original message.
	assert.NotContains(t, result, "/cb-chatsearch fix login bug")
}

func TestProcessClawbenchCommand_TaskInjects(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-task daily build", "/project", "session-456")
	require.NoError(t, err)

	assert.Contains(t, result, "task management")
	assert.Contains(t, result, "POST /api/tasks")
	assert.Contains(t, result, "GET /api/agents")
	assert.Contains(t, result, "clawbench_project=/project")
	assert.NotContains(t, result, "/cb-task daily build")
}

// TestProcessClawbenchCommand_TaskDocumentsGatingScript pins the gating-script
// knowledge the AI needs when creating a task from the slash command. Without
// it the model only sees the `script` field name in the endpoint dump and
// cannot explain the gate, or know that the prompt may reference the script via
// template variables — so it would create a task with an inert script.
func TestProcessClawbenchCommand_TaskDocumentsGatingScript(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-task daily build", "/project", "session-456")
	require.NoError(t, err)

	// The gate semantics: exit 0 runs the agent, non-zero/timeout skips it.
	assert.Contains(t, result, "Exit code 0", "the gate condition must be stated")
	assert.Contains(t, result, "skipped", "the closed-gate outcome must be stated")

	// All four prompt template variables, spelled literally so the model copies
	// the exact syntax rather than paraphrasing it into something that is never
	// substituted.
	for _, tok := range []string{"{{code}}", "{{stdout}}", "{{stderr}}", "{{output}}"} {
		assert.Containsf(t, result, tok, "the %s prompt variable must be documented", tok)
	}

	// Cron-only, matching the backend, which ignores a script on an event task.
	assert.Contains(t, result, "ignored for an event task")

	// The default timeout, so the model does not invent one.
	assert.Contains(t, result, "300")
}

// TestProcessClawbenchCommand_NoCliReferences guards the core of the refactor:
// the injected instructions must never tell the AI to shell out to the
// clawbench binary again.
func TestProcessClawbenchCommand_NoCliReferences(t *testing.T) {
	withServerPort(t, 20000)

	for _, msg := range []string{"/cb-chatsearch auth bug", "/cb-task daily build", "/cb-usage last week", "/cb-agent list"} {
		result, err := processClawbenchCommand(msg, "/project", "sess-1")
		require.NoError(t, err)
		assert.NotContainsf(t, result, "clawbench rag", "%s must not reference the rag CLI", msg)
		assert.NotContainsf(t, result, "clawbench task", "%s must not reference the task CLI", msg)
		assert.NotContainsf(t, result, "--data-dir", "%s must not reference CLI flags", msg)
		assert.NotContainsf(t, result, "--exclude-session-id", "%s must not reference CLI flags", msg)
	}
}

func TestProcessClawbenchCommand_NoPrefixPassesThrough(t *testing.T) {
	result, err := processClawbenchCommand("hello world", "/project", "session-123")
	require.NoError(t, err)
	assert.Equal(t, "hello world", result)
}

func TestProcessClawbenchCommand_EmptyQueryReturnsRaw(t *testing.T) {
	// /cb-chatsearch with only whitespace after it is not a template case —
	// the caller emits SearchQueryRequired. (The handler rejects it before
	// reaching the renderer, so this only pins the pass-through.)
	result, err := processClawbenchCommand("/cb-chatsearch  ", "/project", "session-123")
	require.NoError(t, err)
	assert.Equal(t, "/cb-chatsearch  ", result)
}

func TestProcessClawbenchCommand_TaskEmptyDescReturnsInjected(t *testing.T) {
	withServerPort(t, 20000)

	// /cb-task with just a space still injects — the task description can be
	// short or absent.
	result, err := processClawbenchCommand("/cb-task ", "/project", "session-123")
	require.NoError(t, err)
	assert.Contains(t, result, "task management")
}

func TestProcessClawbenchCommand_PartialPrefixNoMatch(t *testing.T) {
	result, err := processClawbenchCommand("/cb-chat something", "/project", "session-123")
	require.NoError(t, err)
	assert.Equal(t, "/cb-chat something", result)
}

func TestProcessClawbenchCommand_BareChatSearchReturnsRaw(t *testing.T) {
	// A bare /cb-chatsearch (no trailing space) — exactly what the frontend
	// sends after trimming a menu selection — has an empty query and must
	// return the raw message so the caller can emit SearchQueryRequired.
	result, err := processClawbenchCommand("/cb-chatsearch", "/project", "session-123")
	require.NoError(t, err)
	assert.Equal(t, "/cb-chatsearch", result)
}

func TestProcessClawbenchCommand_BareTaskInjects(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-task", "/project", "session-123")
	require.NoError(t, err)
	assert.Contains(t, result, "task management")
	assert.NotContains(t, result, "/cb-task")
}

func TestProcessClawbenchCommand_AgentSlashCommandPassesThrough(t *testing.T) {
	// A regular agent slash command (no cb- namespace) must pass through
	// untouched — it is forwarded to the agent, not injected locally.
	result, err := processClawbenchCommand("/compact", "/project", "session-123")
	require.NoError(t, err)
	assert.Equal(t, "/compact", result)
}

// --- /cb-agent ---

func TestProcessClawbenchCommand_AgentInjects(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-agent 创建一个代码审查智能体", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "AI agent management")
	assert.Contains(t, result, "GET /api/agents")
	assert.Contains(t, result, "POST /api/agents")
	assert.Contains(t, result, "PATCH /api/agents")
	assert.Contains(t, result, "DELETE /api/agents")
	// Returns only the template; the caller prepends the original message.
	assert.NotContains(t, result, "/cb-agent 创建一个代码审查智能体")
}

// TestProcessClawbenchCommand_AgentCarriesProjectCookie asserts the agent
// command carries the project cookie in its rendered prompt. This checks the
// *template* only (that it tells the AI to send the cookie) — it does not
// exercise the backend. The backend-side contract (GET /api/agents filtering by
// project, PATCH resolving project_scope) is covered by the agent handler tests
// (TestServeAgentsGet_FiltersByProjectScope, TestServeAgentsPatch_ProjectScope*).
func TestProcessClawbenchCommand_AgentCarriesProjectCookie(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-agent list", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "clawbench_project=/project",
		"the prompt must tell the AI to send the project cookie")
	assert.Contains(t, result, "http://localhost:20000")
}

// TestProcessClawbenchCommand_AgentDocumentsCreateByClone pins the create
// semantics: cloning is one of two shapes, and the prompt must state both the
// source_id contract and the custom-ACP contract (issue #557), plus the
// name-uniqueness conflicts.
func TestProcessClawbenchCommand_AgentDocumentsCreateByClone(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-agent create a reviewer", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "source_id", "the clone contract must be stated")
	assert.Contains(t, result, "CLONE", "the AI must know cloning is a supported shape")
	assert.Contains(t, result, "acp_command",
		"the AI must know it can create a custom ACP agent from a command")
	assert.Contains(t, result, "AgentNameTaken", "the name-uniqueness conflict must be stated")
	assert.Contains(t, result, "AgentNameReserved", "the reserved-nickname conflict must be stated")
}

// TestProcessClawbenchCommand_AgentDocumentsVerifyStep pins the create-then-verify
// workflow. Creating an agent is only half the job: the prompt must tell the AI
// to run the self-test afterwards, and it must expose BOTH routes (the free
// configuration check and the paid real-turn check) so it can report evidence
// instead of asserting success from the create response.
func TestProcessClawbenchCommand_AgentDocumentsVerifyStep(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-agent 添加 trae 并测试", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "self-test-deep", "the real-turn check must be documented")
	assert.Contains(t, result, "POST /api/agents/{id}/self-test",
		"the endpoint reference must include the free self-test route")
	assert.Contains(t, result, "POST /api/agents/{id}/self-test-deep",
		"the endpoint reference must include the deep self-test route")
	assert.Contains(t, result, "Verifying an agent",
		"the workflow section must exist, not just the endpoint list")
	assert.Contains(t, result, "never spawns the agent",
		"the AI must know the cheap check has no side effects")
	assert.Contains(t, result, "costs tokens",
		"the AI must know the deep check spends credit")
	assert.Contains(t, result, "Never claim an agent \"works\"",
		"the prompt must forbid claiming success without running a check")

	// Discovery-owned operations must stay out: rescanning rewrites every
	// built-in agent's command, which is the opposite of what this command is for.
	assert.NotContains(t, result, "refresh-models")
	assert.NotContains(t, result, "POST /api/agents/rescan")
}

// TestProcessClawbenchCommand_AgentDocumentsDeleteGuard pins the destructive-op
// guardrails: deletion hands the conversations to the default agent, a live turn
// blocks it, the default agent is protected, and the AI must confirm first.
func TestProcessClawbenchCommand_AgentDocumentsDeleteGuard(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-agent delete myagent", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "AgentHasRunningSessions", "the live-turn guard must be stated")
	assert.Contains(t, result, "handed to the DEFAULT agent", "the takeover semantics must be stated")
	assert.Contains(t, result, "CannotDeleteDefaultAgent", "the default-agent protection must be stated")
	assert.Contains(t, result, "CannotDisableDefaultAgent", "the disable protection must be stated")
	assert.Contains(t, result, "NEVER delete without explicit user confirmation",
		"the AI must confirm before a destructive delete")
}

// TestProcessClawbenchCommand_AgentIsRecognizedAsBuiltin guards the routing:
// IsClawbenchCommand must claim "/cb-agent" or it is forwarded to the agent as
// an ACP slash command and the injection never happens.
func TestProcessClawbenchCommand_AgentIsRecognizedAsBuiltin(t *testing.T) {
	assert.True(t, IsClawbenchCommand("/cb-agent"))
	assert.True(t, IsClawbenchCommand("/cb-agent list all"))
	assert.False(t, IsClawbenchCommand("/cb-agentx"))
	assert.False(t, IsClawbenchCommand("/cb-agen"))
}

// TestAgentTemplateMsgKeysAreEmitted guards the template↔backend contract in
// both directions: every error msgKey the /cb-agent prompt names must be
// emitted by a real call site in agent.go, AND must still appear in the
// agentInjectTemplate constant. A template that names a msgKey the server never
// produces would make the AI explain a failure that cannot happen; a rename in
// either place without the other would desync them.
//
// The check matches actual writeLocalizedError* call sites (not a bare
// substring) so a key mentioned only in a comment does not satisfy it, and it
// is scoped to agent.go because several of these keys (notably
// NoProjectSelected) are emitted from many other handlers where the agent
// command's own site could be deleted unnoticed.
func TestAgentTemplateMsgKeysAreEmitted(t *testing.T) {
	// The msgKeys named in agentInjectTemplate's rules — the shared contract.
	keys := []string{
		"AgentNameTaken",
		"AgentNameReserved",
		"AgentHasRunningSessions",
		"CannotDeleteDefaultAgent",
		"CannotDisableDefaultAgent",
		"CannotScopeDefaultAgent",
		"NoProjectSelected",
	}

	// Collect the msgKeys agent.go actually passes to writeLocalizedError(f).
	// The call shape is writeLocalizedErrorf(w, r, status, "Key", ...) — the
	// first three args (w, r, http.StatusX) never contain a comma, so the
	// fourth argument is the msgKey. This matches a real call site, so a key
	// present only in a comment is not counted.
	src, err := os.ReadFile("agent.go")
	require.NoError(t, err)
	callRe := regexp.MustCompile(`writeLocalizedErrorf?\(\s*[^,]+,\s*[^,]+,\s*[^,]+,\s*"([A-Za-z0-9_]+)"`)
	emitted := map[string]bool{}
	for _, m := range callRe.FindAllStringSubmatch(string(src), -1) {
		emitted[m[1]] = true
	}
	require.NotEmpty(t, emitted, "no writeLocalizedError* call sites found in agent.go — the scan regexp is wrong")

	// The reverse direction is checked against the hand-written template
	// constant, NOT the rendered prompt: the rendered prompt also carries the
	// spec's endpoint descriptions, which independently name these msgKeys, so
	// a rename in the template alone would still match there. The constant
	// isolates the part this test owns.
	for _, k := range keys {
		assert.Truef(t, emitted[k],
			"the /cb-agent template names msgKey %q but agent.go has no writeLocalizedError* call emitting it — the prompt would describe a failure the server cannot produce", k)
		// Word-boundary match: a bare substring check would let a renamed key
		// ("...AgentXX") satisfy it, since it contains the original token.
		keyRe := regexp.MustCompile(`\b` + regexp.QuoteMeta(k) + `\b`)
		assert.Truef(t, keyRe.MatchString(agentInjectTemplate),
			"msgKey %q is emitted by agent.go but missing from agentInjectTemplate — the contract list and the template have drifted", k)
	}
}

// --- /cb-user-guide ---

// withGuideDir points the userguide package at a fixture directory and restores
// the previous value afterwards.
func withGuideDir(t *testing.T, dir string) {
	t.Helper()
	orig := userguide.Dir()
	userguide.SetDir(dir)
	t.Cleanup(func() { userguide.SetDir(orig) })
}

func TestProcessClawbenchCommand_UserGuideInjects(t *testing.T) {
	withGuideDir(t, "/data/user-guide/v1.2.3")

	result, err := processClawbenchCommand("/cb-user-guide 怎么归档会话", "/project", "sess-1")
	require.NoError(t, err)

	// The manual directory is the whole contract: the AI reads the files
	// directly rather than calling an HTTP endpoint.
	assert.Contains(t, result, "ClawBench user manual")
	assert.Contains(t, result, "/data/user-guide/v1.2.3")
	// Concise answers with an absolute-path source citation are the point.
	assert.Contains(t, result, "section heading")
	assert.Contains(t, result, "absolute file path")
	// The AI explores the directory itself; no chapter list is injected.
	assert.Contains(t, result, "List the directory")
	assert.NotContains(t, result, "README.md", "no baked-in chapter list may be injected")
	// No HTTP/auth plumbing is needed for a local-file command.
	assert.NotContains(t, result, "clawbench_project=")
	// Returns only the template; the caller prepends the original message.
	assert.NotContains(t, result, "/cb-user-guide 怎么归档会话")
}

// TestProcessClawbenchCommand_UserGuideNotExtracted asserts the renderer refuses
// when no directory is set, instead of injecting a prompt that points the AI at
// files which do not exist. The queue-drain path calls the renderer directly, so
// this guard cannot live only in the precheck.
func TestProcessClawbenchCommand_UserGuideNotExtracted(t *testing.T) {
	withGuideDir(t, "")

	_, err := processClawbenchCommand("/cb-user-guide anything", "/project", "sess-1")
	require.Error(t, err)
}

// TestProcessClawbenchCommand_UserGuideIsRecognizedAsBuiltin guards the routing:
// IsClawbenchCommand must claim "/cb-user-guide" or it is forwarded to the agent
// as an ACP slash command and the injection never happens.
func TestProcessClawbenchCommand_UserGuideIsRecognizedAsBuiltin(t *testing.T) {
	assert.True(t, IsClawbenchCommand("/cb-user-guide"))
	assert.True(t, IsClawbenchCommand("/cb-user-guide how to archive"))
	assert.False(t, IsClawbenchCommand("/cb-user-guidex"))
	assert.False(t, IsClawbenchCommand("/cb-user"))
}

// TestProcessClawbenchCommand_UserGuidePlaceholders asserts the injection
// placeholders are all substituted. A leftover "{{GUIDE_DIR}}" would reach the
// model verbatim and hide the real path.
func TestProcessClawbenchCommand_UserGuidePlaceholders(t *testing.T) {
	withGuideDir(t, "/data/user-guide/v1")

	result, err := processClawbenchCommand("/cb-user-guide x", "/project", "sess-1")
	require.NoError(t, err)
	assert.Empty(t, braceTokens(result), "no injection placeholder may survive")
}

// --- IsClawbenchCommand tests ---

func TestIsClawbenchCommand(t *testing.T) {
	assert.True(t, IsClawbenchCommand("/cb-chatsearch query"))
	assert.True(t, IsClawbenchCommand("/cb-task do thing"))
	assert.True(t, IsClawbenchCommand("/cb-user-guide archive"))
	assert.True(t, IsClawbenchCommand("/cb-agent list"))
	assert.True(t, IsClawbenchCommand("/cb-mcp add a server"))
	// Bare commands (no trailing space) are what the frontend sends after
	// trimming — they must still be recognized so they are not misrouted to
	// the ACP slash-command path (regression).
	assert.True(t, IsClawbenchCommand("/cb-chatsearch"))
	assert.True(t, IsClawbenchCommand("/cb-task"))
	assert.True(t, IsClawbenchCommand("/cb-agent"))
	assert.True(t, IsClawbenchCommand("/cb-mcp"))
	assert.False(t, IsClawbenchCommand("/compact"))
	assert.False(t, IsClawbenchCommand("/cb-chatsearchx query")) // no space after command
	assert.False(t, IsClawbenchCommand("hello"))
	assert.False(t, IsClawbenchCommand(""))
}

// TestProcessClawbenchCommand_PlaceholderReplacement asserts every *injection*
// placeholder is substituted: a leftover "{{BASE_URL}}" would reach the model
// verbatim as noise.
//
// It deliberately does NOT assert "no {{ at all". The /cb-task injection
// documents the task-prompt template variables ({{code}} / {{stdout}} /
// {{stderr}} / {{output}}, plus the email ones) on purpose — the model must see the literal syntax
// and reproduce it in the prompt, or the substitution silently never happens.
// So the rule is narrower and still strict: every brace token that survives
// must be one of those documented variables, which catches a typo'd injection
// placeholder just as well (the set is closed, not a free pass).
func TestProcessClawbenchCommand_PlaceholderReplacement(t *testing.T) {
	withServerPort(t, 20000)

	// Brace tokens allowed to survive, per command. Only /cb-task documents
	// prompt variables; /cb-chatsearch injects none, so nothing may survive.
	allowedForTask := map[string]bool{
		"{{code}}": true, "{{stdout}}": true, "{{stderr}}": true, "{{output}}": true,
		// Email-triggered tasks document the mail context variables, which the
		// scheduler substitutes at run time (applyMailTemplateVars).
		"{{mailSubject}}": true, "{{mailFrom}}": true, "{{mailTo}}": true,
		"{{mailDate}}": true, "{{mailBody}}": true, "{{mailFolder}}": true,
	}
	tests := []struct {
		msg   string
		allow map[string]bool
	}{
		{"/cb-chatsearch auth bug", nil},
		{"/cb-task daily report", allowedForTask},
		{"/cb-agent create a reviewer", nil},
		{"/cb-mcp add a server", nil},
	}
	for _, tc := range tests {
		result, err := processClawbenchCommand(tc.msg, "/my/project", "sess-abc")
		require.NoError(t, err)
		assert.Containsf(t, result, "/my/project", "%s must carry the project path", tc.msg)

		for _, tok := range braceTokens(result) {
			assert.Truef(t, tc.allow[tok],
				"%s: unreplaced placeholder %q would reach the model", tc.msg, tok)
		}
	}
}

// braceTokens returns every {{...}} token in s, so a test can assert on the
// exact set that survived substitution rather than pattern-matching for "{{".
func braceTokens(s string) []string {
	return regexp.MustCompile(`\{\{[^{}]*\}\}`).FindAllString(s, -1)
}

// TestProcessClawbenchCommand_BaseURLTracksPort verifies the injected base URL
// follows the configured port: the AI runs as a child process and has no other
// way to discover where the server listens.
func TestProcessClawbenchCommand_BaseURLTracksPort(t *testing.T) {
	for _, port := range []int{20000, 8080, 3000} {
		withServerPort(t, port)
		result, err := processClawbenchCommand("/cb-task daily build", "/project", "sess-1")
		require.NoError(t, err)
		assert.Containsf(t, result, "http://localhost:"+itoa(port),
			"base URL must reflect port %d", port)
	}
}

// TestProcessClawbenchCommand_BaseURLDefaultPort covers the unset-port fallback.
func TestProcessClawbenchCommand_BaseURLDefaultPort(t *testing.T) {
	withServerPort(t, 0)
	result, err := processClawbenchCommand("/cb-task test", "/project", "sess-1")
	require.NoError(t, err)
	assert.Contains(t, result, "http://localhost:20000")
}

func TestProcessClawbenchCommand_ChatSearchContainsNaturalFormat(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-chatsearch test", "/project", "session-123")
	require.NoError(t, err)

	// Must instruct AI to present results naturally (no structured XML card format)
	assert.Contains(t, result, "natural, readable format")
	assert.NotContains(t, result, "<rag-results>")
	assert.NotContains(t, result, "<rag-item>")
}

// TestProcessClawbenchCommand_TaskKeepsBehaviourRules pins the hand-written
// rules that are not derivable from the spec.
func TestProcessClawbenchCommand_TaskKeepsBehaviourRules(t *testing.T) {
	withServerPort(t, 20000)
	require.NoError(t, cardkit.Set([]cardkit.Spec{{
		Tag:         "scheduled-task",
		App:         "task-card",
		Title:       "定时任务",
		Prompt:      `After creating a task, you MUST include in your response: <scheduled-task id="task-id" />`,
		PromptScope: "command:cb-task",
	}}))
	t.Cleanup(cardkit.ResetForTest)

	result, err := processClawbenchCommand("/cb-task test task", "/project", "session-123")
	require.NoError(t, err)

	assert.Contains(t, result, "<scheduled-task", "the completion marker must survive")
	// The cron rule must not promise a validation step that does not exist:
	// there is no validation endpoint, so the create call is the only check.
	assert.Contains(t, result, "no validation endpoint")
	assert.Contains(t, result, "HTTP 400")
	assert.NotContains(t, result, "Always validate cron expression",
		"the rule must not instruct the AI to validate via a non-existent endpoint")
	assert.Contains(t, result, "high frequency")
	assert.Contains(t, result, "user's language")
}

// TestProcessClawbenchCommand_TaskWarnsEventPreconditions asserts the injected
// prompt tells the AI the two things that make an event task silently dead:
// an unbound repository, and repeat_mode not constraining an event task.
func TestProcessClawbenchCommand_TaskWarnsEventPreconditions(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-task review new PRs", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "GET /api/forge/binding",
		"the binding check endpoint must be advertised")
	assert.Contains(t, result, "never run",
		"the AI must be told an unbound project yields a dead task")
	assert.Contains(t, result, "repeat_mode",
		"the repeat_mode caveat must reach the prompt")
}

// TestProcessClawbenchCommand_TaskExcludesDestructiveAgentOps asserts the task
// command never advertises agent mutation. Tag-based selection would have
// leaked DELETE/PATCH/POST /api/agents into this prompt.
func TestProcessClawbenchCommand_TaskExcludesDestructiveAgentOps(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-task something", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "GET /api/agents")
	assert.NotContains(t, result, "DELETE /api/agents")
	assert.NotContains(t, result, "PATCH /api/agents")
	assert.NotContains(t, result, "POST /api/agents")
}

// TestProcessClawbenchCommand_ChatSearchExcludesIndexMaintenance asserts the
// search command never advertises index rebuild or summarization.
func TestProcessClawbenchCommand_ChatSearchExcludesIndexMaintenance(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-chatsearch auth bug", "/project", "sess-1")
	require.NoError(t, err)

	assert.NotContains(t, result, "/api/rag/rebuild")
	assert.NotContains(t, result, "message/summarize")
}

// TestProcessClawbenchCommand_NoMessageDuplication verifies the fix for ISS-287:
// processClawbenchCommand must return ONLY the template without appending the
// original message, because the caller already prepends the result to a
// prompt that contains the user's original message.
func TestProcessClawbenchCommand_NoMessageDuplication(t *testing.T) {
	withServerPort(t, 20000)

	userMsg := "/cb-chatsearch how to fix auth"
	prompt := userMsg
	injected, err := processClawbenchCommand(userMsg, "/project", "sess-1")
	require.NoError(t, err)
	prompt = injected + "\n\n" + prompt
	assert.Equal(t, 1, strings.Count(prompt, "/cb-chatsearch how to fix auth"),
		"user message should appear exactly once in the final prompt (ISS-287)")

	userMsgTask := "/cb-task daily build"
	prompt = userMsgTask
	injected, err = processClawbenchCommand(userMsgTask, "/project", "sess-1")
	require.NoError(t, err)
	prompt = injected + "\n\n" + prompt
	assert.Equal(t, 1, strings.Count(prompt, "/cb-task daily build"),
		"user message should appear exactly once in the final prompt for /cb-task (ISS-287)")
}

// TestProcessClawbenchCommand_ChatSearchDocumentsProjectSelection guards the
// project-selection contract. The AI can only target another project if the
// prompt tells it (a) that the project list endpoint exists, (b) that the
// cookie value is what selects the project, and (c) that omitting the cookie
// means "all projects". A bare "send the cookie for this project" wording
// leaves the other two paths undiscoverable.
func TestProcessClawbenchCommand_ChatSearchDocumentsProjectSelection(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-chatsearch 搜索所有项目", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "GET /api/conversation-projects",
		"the project list endpoint must be advertised so the AI can resolve a named project")
	assert.Contains(t, result, "clawbench_project=/project",
		"the current-project path must carry the concrete cookie value")
	assert.Contains(t, result, "send NO project cookie",
		"the all-projects path must be stated explicitly")
	assert.Contains(t, result, "cookie",
		"the prompt must explain that the cookie value selects the project")
}

// --- /cb-usage ---

func TestProcessClawbenchCommand_UsageInjects(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-usage 最近一周哪个模型最贵", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "token usage statistics")
	assert.Contains(t, result, "GET /api/usage/stats")
	assert.Contains(t, result, "clawbench_project=/project")
	// Returns only the template; the caller prepends the original message.
	assert.NotContains(t, result, "/cb-usage 最近一周哪个模型最贵")
}

// TestProcessClawbenchCommand_UsageInjectsCurrentTime asserts the prompt
// carries "now". The AI runs as a subprocess with no reliable clock, so
// without this it would have to guess the date when building start/end.
func TestProcessClawbenchCommand_UsageInjectsCurrentTime(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-usage this month", "/project", "sess-1")
	require.NoError(t, err)

	now := clawbenchNow()
	assert.Contains(t, result, "Current time (UTC): "+now)
	// Must be an RFC3339 UTC instant the AI can reuse verbatim.
	_, parseErr := time.Parse(time.RFC3339, now)
	assert.NoError(t, parseErr, "injected time must be RFC3339")
	assert.True(t, strings.HasSuffix(now, "Z"), "injected time must be UTC")
}

// TestProcessClawbenchCommand_UsageRendersEnums asserts the permitted values
// reach the prompt. dims is the parameter the AI most easily gets wrong.
func TestProcessClawbenchCommand_UsageRendersEnums(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-usage usage", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "dims:model|backend|agent|project")
	assert.Contains(t, result, "metrics:input|output|total|cacheHit|credit|cost")
	assert.Contains(t, result, "scope:project|all")
}

// TestProcessClawbenchCommand_UsageDocumentsBothScopes guards the cross-project
// capability: the AI can only use scope=all if the prompt tells it both that
// the mode exists and that the project cookie must be omitted. The cookie
// instruction and the scope=all instruction are mutually exclusive per request,
// so the prompt has to make the choice explicit — a bare "send the cookie on
// every request" (the pre-cross-project wording) actively contradicts scope=all
// and the AI would keep sending it, earning a 400.
func TestProcessClawbenchCommand_UsageDocumentsBothScopes(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-usage 所有项目这个月花了多少", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "scope=all", "the cross-project mode must be advertised")
	assert.Contains(t, result, "do NOT send the project cookie",
		"the prompt must say the cookie is omitted for scope=all, not sent")
	assert.Contains(t, result, "clawbench_project=/project",
		"the single-project path must still carry the concrete cookie value")
	assert.NotContains(t, result, "Send the cookie \"clawbench_project=/project\" on every request",
		"an unconditional cookie instruction contradicts scope=all")
}

// TestProcessClawbenchCommand_UsageDocumentsProjectSelection guards the
// "a specific other project" path: the AI must be told to look the path up in
// the project list (which includes deleted directories) before sending it as
// the cookie, otherwise it can only ever report on the current project.
func TestProcessClawbenchCommand_UsageDocumentsProjectSelection(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-usage myapp 上个月花了多少", "/project", "sess-1")
	require.NoError(t, err)

	assert.Contains(t, result, "GET /api/conversation-projects",
		"the project list endpoint must be advertised so the AI can resolve a named project")
	assert.Contains(t, result, "A specific other project",
		"the prompt must describe targeting a project other than the current one")
}

// TestProcessClawbenchCommand_UsageExcludesUnrelatedSystemOps asserts the
// usage command exposes only the statistics endpoint. System is a broad tag,
// so a regression to tag-based selection would leak unrelated operations.
func TestProcessClawbenchCommand_UsageExcludesUnrelatedSystemOps(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-usage totals", "/project", "sess-1")
	require.NoError(t, err)

	assert.NotContains(t, result, "POST /api/config")
	assert.NotContains(t, result, "POST /api/upgrade")
	assert.NotContains(t, result, "GET /api/health")
}

// TestProcessClawbenchCommand_UsageIsRecognizedAsBuiltin guards the routing:
// IsClawbenchCommand must claim "/cb-usage" or it is forwarded to the agent as
// an ACP slash command and the injection never happens.
func TestProcessClawbenchCommand_UsageIsRecognizedAsBuiltin(t *testing.T) {
	assert.True(t, IsClawbenchCommand("/cb-usage"))
	assert.True(t, IsClawbenchCommand("/cb-usage last week"))
	assert.False(t, IsClawbenchCommand("/cb-usagex"))
}

// TestProcessClawbenchCommand_ProjectCookieIsPortScoped guards a real bug: on a
// non-default port the server only accepts the scoped cookie name
// ("cb21999_clawbench_project"), so telling the AI to send the bare name made
// every call 403. The default port keeps the bare name, which is why this only
// shows up on multi-instance / custom-port setups.
func TestProcessClawbenchCommand_ProjectCookieIsPortScoped(t *testing.T) {
	t.Run("default port uses bare name", func(t *testing.T) {
		withServerPort(t, 20000)
		for _, msg := range []string{"/cb-chatsearch auth bug", "/cb-task daily", "/cb-usage last week", "/cb-agent list"} {
			result, err := processClawbenchCommand(msg, "/project", "sess-1")
			require.NoError(t, err)
			assert.Containsf(t, result, "clawbench_project=/project",
				"%s must name the bare cookie on the default port", msg)
		}
	})

	t.Run("custom port uses scoped name", func(t *testing.T) {
		withServerPort(t, 21999)
		for _, msg := range []string{"/cb-chatsearch auth bug", "/cb-task daily", "/cb-usage last week", "/cb-agent list"} {
			result, err := processClawbenchCommand(msg, "/project", "sess-1")
			require.NoError(t, err)
			assert.Containsf(t, result, "cb21999_clawbench_project=/project",
				"%s must name the port-scoped cookie", msg)
			// The bare name must not appear: it would 403 on this port.
			assert.NotContainsf(t, result, `"clawbench_project=/project"`,
				"%s must not advertise the bare cookie name on a custom port", msg)
		}
	})
}

// --- clawbenchCommandPrecheck ---

// TestClawbenchCommandPrecheck covers the per-command precondition that the
// converged dispatch relies on. It returns false only when it has written an
// error response, so the caller must stop.
//
// RAG readiness is process-global and false in this test binary, so the
// chatsearch cases assert the *ordering* of the two checks rather than a fixed
// status: with the store nil, RAGNotReady (503) must win over the empty-query
// check (400), and both must reject.
func TestClawbenchCommandPrecheck(t *testing.T) {
	ragReady := rag.GlobalStore != nil

	t.Run("chatsearch rejects a bare command", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody)
		assert.False(t, clawbenchCommandPrecheck(w, r, "/cb-chatsearch"),
			"a bare /cb-chatsearch has nothing to search for")
		if ragReady {
			assert.Equal(t, http.StatusBadRequest, w.Code)
		} else {
			assert.Equal(t, http.StatusServiceUnavailable, w.Code,
				"RAG-not-ready must be reported before the empty-query check")
		}
	})

	t.Run("chatsearch accepts a query when RAG is ready", func(t *testing.T) {
		if !ragReady {
			t.Skip("RAG store not initialized in this test binary")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody)
		assert.True(t, clawbenchCommandPrecheck(w, r, "/cb-chatsearch auth bug"))
		assert.Equal(t, http.StatusOK, w.Code, "no error response should be written")
	})

	t.Run("commands without a precondition pass through", func(t *testing.T) {
		for _, msg := range []string{"/cb-task daily", "/cb-usage totals", "/cb-agent list", "/compact"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody)
			assert.Truef(t, clawbenchCommandPrecheck(w, r, msg),
				"%s has no precondition and must pass", msg)
			assert.Equalf(t, http.StatusOK, w.Code, "%s must not write an error", msg)
		}
	})

	t.Run("user-guide rejects when the manual was not extracted", func(t *testing.T) {
		withGuideDir(t, "")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody)
		assert.False(t, clawbenchCommandPrecheck(w, r, "/cb-user-guide how to archive"),
			"a missing manual must be refused, not injected")
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})

	t.Run("user-guide accepts when the manual is present", func(t *testing.T) {
		withGuideDir(t, "/data/user-guide/v1")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/ai/chat", http.NoBody)
		assert.True(t, clawbenchCommandPrecheck(w, r, "/cb-user-guide how to archive"))
		assert.Equal(t, http.StatusOK, w.Code)
	})
}

// --- AI token injection ---

// injectedAIToken extracts the token the template tells the AI to send.
func injectedAIToken(t *testing.T, prompt string) string {
	t.Helper()
	prefix := model.AITokenHeader + ": "
	idx := strings.Index(prompt, prefix)
	require.GreaterOrEqual(t, idx, 0, "prompt must carry the %s header", model.AITokenHeader)
	rest := prompt[idx+len(prefix):]
	end := strings.IndexByte(rest, '"')
	require.Greater(t, end, 0, "token must be quoted so the AI knows where it ends")
	return rest[:end]
}

// TestProcessClawbenchCommand_InjectsVerifiableToken is the end-to-end guard for
// the auth change: the token rendered into the prompt must satisfy the exact
// check the middleware performs. A template that advertises a header the server
// does not accept would break every built-in command at runtime.
func TestProcessClawbenchCommand_InjectsVerifiableToken(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	model.SessionToken = hashPassword("testpass")
	model.CookieToken = "instance-key"
	withServerPort(t, 20000)

	for _, msg := range []string{"/cb-chatsearch auth bug", "/cb-task daily", "/cb-usage last week", "/cb-agent list"} {
		result, err := processClawbenchCommand(msg, "/project", "sess-1")
		require.NoError(t, err)

		token := injectedAIToken(t, result)
		req, reqErr := http.NewRequest(http.MethodGet, "/api/tasks", http.NoBody)
		require.NoError(t, reqErr)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(model.AITokenHeader, token)

		assert.Truef(t, middleware.IsAITokenRequest(req),
			"%s must inject a token the middleware accepts", msg)
	}
}

// The token must not be usable from off-machine: the address check is the half
// of IsAITokenRequest that a leaked token cannot satisfy.
func TestProcessClawbenchCommand_TokenRejectedOffMachine(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	model.SessionToken = hashPassword("testpass")
	model.CookieToken = "instance-key"

	result, err := processClawbenchCommand("/cb-task daily", "/project", "sess-1")
	require.NoError(t, err)
	token := injectedAIToken(t, result)

	req, reqErr := http.NewRequest(http.MethodGet, "/api/tasks", http.NoBody)
	require.NoError(t, reqErr)
	req.RemoteAddr = "203.0.113.9:12345" // public address
	req.Header.Set(model.AITokenHeader, token)

	assert.False(t, middleware.IsAITokenRequest(req))
}

// A fresh token is signed per injection, so the validity window starts when the
// prompt is built rather than at server start.
func TestProcessClawbenchCommand_TokenSignedPerInjection(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	model.SessionToken = hashPassword("testpass")
	model.CookieToken = "instance-key"

	first, err := processClawbenchCommand("/cb-task a", "/project", "sess-1")
	require.NoError(t, err)

	// Move past the current second so the encoded expiry must differ.
	time.Sleep(1100 * time.Millisecond)

	second, err := processClawbenchCommand("/cb-task b", "/project", "sess-1")
	require.NoError(t, err)

	assert.NotEqualf(t, injectedAIToken(t, first), injectedAIToken(t, second),
		"a later injection must carry a later expiry")
}

// With no configured cookie token there is nothing to sign with; the template
// must not advertise an empty credential as if it were usable.
// The token is signed with a per-process key, not CookieToken, so it must be
// injected even when no password/cookie token is configured. (Previously the
// template rendered an empty credential in that case.)
func TestProcessClawbenchCommand_InjectsTokenWithoutCookieToken(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	model.SessionToken = ""
	model.CookieToken = ""

	result, err := processClawbenchCommand("/cb-task daily", "/project", "sess-1")
	require.NoError(t, err)

	token := injectedAIToken(t, result)
	assert.NotEmpty(t, token, "a token must be injected regardless of cookie-token state")
}

// itoa avoids pulling strconv into the test's import list for one call.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// RenderCommandInjection is the exported wrapper main.go injects into the
// service layer for GROUP host prompts. It dispatches every injection kind
// (built-in "/cb-*" and explicit "#skill"): a non-command returns the input
// verbatim (the caller treats "unchanged" as "no injection"), and a /cb-task
// returns the rendered template.
func TestRenderCommandInjection_Wrapper(t *testing.T) {
	// Non-command: returned unchanged.
	got, err := RenderCommandInjection("hello world", "/project", "sess-1")
	require.NoError(t, err)
	require.Equal(t, "hello world", got)

	// A built-in command: rendered (differs from the input).
	got, err = RenderCommandInjection("/cb-task daily build", "/project", "sess-1")
	require.NoError(t, err)
	require.NotEqual(t, "/cb-task daily build", got)
	require.Contains(t, got, "/api/")
}

// Source guard: main.go must wire the group command renderer. The service layer
// holds the seam but cannot see the handler implementation, so if the wiring
// line is ever dropped the group injection silently stops working — exactly the
// class of "tests pass while the feature is gone" defect this batch fixes.
func TestMainWiresGroupCommandRenderer(t *testing.T) {
	src, err := os.ReadFile("../../cmd/server/main.go")
	require.NoError(t, err)
	require.Contains(t, string(src), "service.SetRenderGroupCommandFn(handler.RenderCommandInjection)",
		"main.go must wire the group command renderer into the service layer")
}

// TestProcessClawbenchCommand_MCPInjects pins the /cb-mcp contract.
//
// The command drives two DIFFERENT resources (the global list in config.yaml and
// the per-agent policy), and getting that wrong is the failure mode that
// matters: writing a server definition onto an agent would scatter its secrets
// across records, and patching the global list without reading it first deletes
// every other server.
func TestProcessClawbenchCommand_MCPInjects(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-mcp add a server", "/project", "sess-mcp")
	require.NoError(t, err)

	// Both resources are exposed, with the correct verbs.
	assert.Contains(t, result, "GET /api/config")
	assert.Contains(t, result, "PATCH /api/config")
	assert.Contains(t, result, "PATCH /api/agents")
	assert.Contains(t, result, "clawbench_project=/project")
	assert.Contains(t, result, "http://localhost:20000")

	// The three rules whose absence causes real damage.
	assert.Contains(t, result, "WHOLESALE",
		"the AI must know PATCH replaces the whole array, or it will delete servers")
	assert.Contains(t, result, "Never copy a server definition into an agent",
		"definitions carry secrets and must live only in the global list")
	assert.Contains(t, result, "does NOT need a restart",
		"the policy is hot-reloaded; telling the user to restart would be wrong")

	// It must NOT be able to touch credentials or destructive agent operations.
	assert.NotContains(t, result, "POST /api/config/password")
	assert.NotContains(t, result, "DELETE /api/agents")

	// Returns only the template, like every other command.
	assert.NotContains(t, result, "/cb-mcp add a server")
}

// TestProcessClawbenchCommand_MCPDocumentsBackendLimits pins that the command
// tells the AI which backends silently ignore MCP. Without this the AI writes a
// policy, reports success, and the user's tools never appear.
func TestProcessClawbenchCommand_MCPDocumentsBackendLimits(t *testing.T) {
	withServerPort(t, 20000)
	result, err := processClawbenchCommand("/cb-mcp enable for all agents", "/p", "s")
	require.NoError(t, err)

	for _, backend := range []string{"dsh", "pi"} {
		assert.Containsf(t, result, backend, "backend %q ignores MCP and must be named", backend)
	}
	assert.Contains(t, result, "sse", "the sse transport restriction must be stated")
	assert.Contains(t, result, "cli", "CLI transport is unaffected and must be stated")
}

func TestProcessClawbenchCommand_KBSearchInjects(t *testing.T) {
	withServerPort(t, 20000)

	result, err := processClawbenchCommand("/cb-kbsearch 报销流程", "/project", "session-123")
	require.NoError(t, err)

	assert.Contains(t, result, "knowledge base")
	assert.Contains(t, result, "POST /api/kb/search")
	assert.Contains(t, result, "GET /api/kb/collections")
	assert.Contains(t, result, "GET /api/kb/documents")
	assert.Contains(t, result, "clawbench_project=/project")
	// Read-only: the command must not offer the mutating endpoints.
	assert.NotContains(t, result, "DELETE /api/kb")
	assert.NotContains(t, result, "/cb-kbsearch 报销流程")
}

func TestIsClawbenchCommand_KBSearch(t *testing.T) {
	assert.True(t, IsClawbenchCommand("/cb-kbsearch"))
	assert.True(t, IsClawbenchCommand("/cb-kbsearch 报销"))
	assert.False(t, IsClawbenchCommand("/cb-kbsearchx 报销"))
}

func TestClawbenchCommandPrecheck_KBSearchRequiresAvailability(t *testing.T) {
	// The KB is not initialized in this test process.
	req := newRequest(t, http.MethodPost, "/api/ai/chat", nil)
	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		if !clawbenchCommandPrecheck(w, r, "/cb-kbsearch 报销") {
			return
		}
		w.WriteHeader(http.StatusOK)
	}, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

func TestProcessClawbenchCommand_TodoInjects(t *testing.T) {
	withServerPort(t, 20000)
	root := t.TempDir()
	appDir := filepath.Join(root, "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"todo-app","name":"Todo","kind":"hosted","command":["true"],
		"card":{"tag":"todo","title":"Todo","fallback":"Todo #{{id}}",
		"attributes":[{"name":"id","required":true,"type":"number"}],
		"readPath":"/api/todos/{{id}}","prompt":"emit >>> <todo id=\"7\" /> <<<","promptScope":"command:cb-todo"}}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := apphost.NewRegistry(root)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() {
		SetAppHost(nil)
		cardkit.ResetForTest()
	})

	result, err := processClawbenchCommand("/cb-todo 买牛奶", "/project", "session-1")
	require.NoError(t, err)
	assert.Contains(t, result, "POST /api/apps/todo-app/api/todos")
	assert.Contains(t, result, "clawbench_project=/project")
	// The card instruction comes from the manifest, not from this file.
	assert.Contains(t, result, `<todo id="7" />`)
	assert.NotContains(t, result, "/cb-todo 买牛奶")

	if !IsClawbenchCommand("/cb-todo x") {
		t.Fatal("/cb-todo must be treated as a ClawBench command")
	}
}
