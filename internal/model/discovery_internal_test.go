package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"clawbench/internal/cardkit"
)

// --- canDiscoverModels internal tests ---

func TestCanDiscoverModels(t *testing.T) {
	// Register a test source to exercise the positive case
	RegisterModelSource(StaticSource("test-can-discover", "", []AgentModel{{ID: "m"}}))

	tests := []struct {
		name     string
		spec     BackendSpec
		expected bool
	}{
		{
			name:     "with registered model source",
			spec:     BackendSpec{Backend: "test-can-discover"},
			expected: true,
		},
		{
			name:     "with nothing registered",
			spec:     BackendSpec{Backend: "nonexistent_backend_xyz"},
			expected: false,
		},
		{
			name:     "empty spec",
			spec:     BackendSpec{},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, CanDiscoverModels(tt.spec))
		})
	}
}

// --- BuildCommonPrompt edge cases ---

func TestBuildCommonPrompt_ReturnsContent(t *testing.T) {
	// BuildCommonPrompt always returns the embedded rules content
	result := BuildCommonPrompt()
	assert.NotEmpty(t, result)
	assert.Contains(t, result, "User Interaction")
	assert.Contains(t, result, "Media Generation")
	// Multi-Agent removed from common prompt
	assert.NotContains(t, result, "Multi-Agent")
	// Media reading rules are separate — must NOT appear in common prompt
	assert.NotContains(t, result, "Media File Handling")
}

// The ask-card rules must teach the cb-card form (the shape cardkit reads),
// carry the cardkit-generated example, and never mention the retired tag.
func TestBuildCommonPrompt_AskCardRules(t *testing.T) {
	result := BuildCommonPrompt()
	for _, want := range []string{
		"ask",
		"cb-card",
		`"card":"ask"`,
		"questions",
		"multiSelect",
		"NOT a tool call",
		"skipped",
		`"options": []`,
		"unknown key",
		"JSON must be valid",
		"same language",
	} {
		assert.Contains(t, result, want)
	}
	assert.NotContains(t, result, "<clawbench-ask-question>", "the retired tag must not be taught")
	// The «» placeholders are an internal encoding; leaking one into the
	// rendered prompt would reach the model verbatim.
	assert.NotContains(t, result, "«")
	assert.NotContains(t, result, "»")

	// The example in the prompt must be a block the platform actually accepts.
	matches := cardkit.Extract(result)
	found := false
	for _, m := range matches {
		if m.Tag == "ask" && m.Parsed {
			found = true
		}
	}
	assert.Truef(t, found, "the prompt's ask card example does not parse through cardkit:\n%s", result)
}

func TestBuildMediaPrompt_ReturnsContent(t *testing.T) {
	result := BuildMediaPrompt()
	assert.NotEmpty(t, result)
	assert.Contains(t, result, "Media File Handling")
	assert.Contains(t, result, ".clawbench/uploads/")
	assert.Contains(t, result, "Reading:")
	// Generation rules are in common prompt, not media prompt
	assert.NotContains(t, result, "Generation:")
}

func TestBuildCommonPrompt_MediaRulesSeparated(t *testing.T) {
	common := BuildCommonPrompt()
	media := BuildMediaPrompt()
	// Common and media prompts are distinct, non-overlapping
	assert.NotContains(t, common, "Media File Handling")
	assert.Contains(t, media, "Media File Handling")
	// Concatenation should produce the full original rules
	full := common + "\n\n" + media
	assert.Contains(t, full, "User Interaction")
	assert.Contains(t, full, "Media Generation")
	assert.Contains(t, full, "Media File Handling")
}

// The media-embed instructions must not be reproducible as a literal template.
//
// Message 65399 (2026-10-25) shipped
// `![设备编排方案](/…/_hero_layouts.html)` — an image embed aimed at a rendered
// HTML page. It is well-formed markdown, so nothing rejected it: the browser
// could not decode it and the user saw a "failed to load" placeholder. The same
// class of mistake produced 34 messages where the model copied the prompt's
// backtick-wrapped placeholder verbatim (`![x](`.clawbench/a.png`)`) and 22 where
// it copied the literal word "desc".
//
// The fix is to give REAL example values and say what the form is for, so the
// model has nothing to copy and no reason to aim an image at a page. This test
// pins those properties — a prompt that goes back to `![desc](`relative_path`)`
// will fail it.
func TestBuildCommonPrompt_MediaEmbedRules(t *testing.T) {
	prompt := BuildCommonPrompt()

	// Placeholders must not be backtick-wrapped: that is what the model copied.
	assert.NotContains(t, prompt, "![desc](`", "placeholder must not be wrapped in backticks")
	assert.NotContains(t, prompt, "`relative_path`", "placeholder must not be wrapped in backticks")

	// Real example values, so there is no placeholder to copy at all.
	assert.Contains(t, prompt, "![short description](.clawbench/generated/img_chart.png)")
	assert.Contains(t, prompt, "[short description](.clawbench/generated/audio_intro.mp3)")
	assert.Contains(t, prompt, "[short description](.clawbench/generated/video_demo.mp4)")

	// The form's scope: image syntax is for real image files only.
	assert.Contains(t, prompt, "renders ONLY for real image files")
	assert.Contains(t, prompt, ".html page")

	// An absolute path works (the render layer serves it via ?target=), so the
	// prompt must not forbid what the implementation supports.
	assert.NotContains(t, prompt, "No absolute paths")
}

// The browser-tool guidance lives in the MCP tool descriptions themselves
// (internal/mcpserver/tools_browser.go), so the shared prompt must not repeat
// it: every agent got a paragraph about tools it may not even have.
func TestBuildCommonPrompt_NoBrowserToolsSection(t *testing.T) {
	prompt := BuildCommonPrompt()
	assert.NotContains(t, prompt, "## Browser Tools")
	assert.NotContains(t, prompt, "browser_*")
	assert.NotContains(t, prompt, "Playwright")
}

// A lightweight HTML snippet is rendered inline in an iframe by the platform,
// so the prompt has to teach the «html-preview» fence language, say when to
// use it, and warn about the three things that silently break: the sandbox
// (no project/API access), the transparent frame background (dark theme), and
// content-sized height (no 100vh).
func TestBuildCommonPrompt_HtmlPreviewFenceRule(t *testing.T) {
	prompt := BuildCommonPrompt()
	assert.Contains(t, prompt, "html-preview")
	assert.Contains(t, prompt, "lightweight HTML")
	assert.Contains(t, prompt, "iframe")
	assert.Contains(t, prompt, "sandboxed")
	assert.Contains(t, prompt, "self-contained")
	assert.Contains(t, prompt, "100vh")
	assert.Contains(t, prompt, "background")
	assert.Contains(t, prompt, "Not for")
}

// The built-in agent has to be told to settle things itself before it asks.
//
// The shared prefix already pushes hard the other way ("anything that expects a
// user response MUST use a question card"), and the Judgment list said only
// "when the user has to decide, ask" — so the model read every uncertainty as a
// decision the user had to make and asked instead of spending one tool call.
// The Initiative section and the go-read-it line are what push back; without
// them the question habit wins on position.
func TestBuildBuiltinPrompt_AsksOnlyWhenToolsCannotAnswer(t *testing.T) {
	prompt := BuildBuiltinPrompt()

	assert.Contains(t, prompt, "## Initiative")
	assert.Contains(t, prompt, "do not ask the user")
	assert.Contains(t, prompt, "offer options instead of just")
	assert.Contains(t, prompt, "Never replace one read or one command with \"please confirm\"")

	// Initiative must come before Judgment: the model weighs earlier sections
	// more heavily, and a rule filed after the ask-the-user line loses to it.
	assert.Less(t,
		strings.Index(prompt, "## Initiative"),
		strings.Index(prompt, "## Judgment"),
		"the Initiative section must precede Judgment, not be appended after it")

	// It stays out of the shared prefix: external backends bring their own
	// prompt and would get a second set of behavioral rules.
	assert.NotContains(t, BuildCommonPrompt(), "## Initiative")
}
