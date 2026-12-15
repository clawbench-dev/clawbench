package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	plugforge "clawbench/internal/plugin/forge"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/speech"
	"clawbench/internal/store"
	"clawbench/internal/version"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestServeConfig_Get(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Upload.MaxSizeMB = 50
	cfg.Upload.MaxFiles = 10
	cfg.Chat.InitialMessages = 15
	cfg.Chat.PageSize = 25
	cfg.Chat.SystemPromptInterval = 5
	cfg.Session.MaxCount = 5
	cfg.Terminal.Enabled = true
	cfg.Terminal.IdleTimeout = "10m"
	cfg.Terminal.MaxSessions = 8
	cfg.Terminal.BufferLines = 3000
	cfg.TTS.Engine = "edge"
	cfg.TTS.Speed = 1.5
	cfg.TTS.Voice = "zh-CN-XiaoxiaoNeural"
	cfg.TTS.MaxCacheFiles = 50
	cfg.RAG.BaseURL = "http://localhost:11434"
	cfg.RAG.Model = "bge-m3"
	cfg.RAG.ChunkSize = 512
	cfg.RAG.SearchLimit = 20
	cfg.PortForward.Enabled = true
	cfg.PortForward.Port = 20001
	cfg.Summarize.TTSBackend = "simple"
	cfg.HelperModel.Model = ""
	cfg.WebDAV = model.WebDAVConfig{
		Enabled:      true,
		Root:         "/srv/share",
		Username:     "davuser",
		Password:     "davpass",
		PasswordAuto: true,
		ReadOnly:     true,
		Hide:         []string{".git", ".env"},
	}
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)

	// Verify version is present
	assert.Contains(t, resp, "version")
	assert.NotEmpty(t, resp["version"])

	// Verify allowed sections ARE present
	assert.Contains(t, resp, "chat")
	assert.Contains(t, resp, "session")
	assert.Contains(t, resp, "upload")
	assert.Contains(t, resp, "terminal")
	assert.Contains(t, resp, "tts")
	assert.Contains(t, resp, "rag")
	assert.Contains(t, resp, "port_forward")
	assert.Contains(t, resp, "summarize")

	// Verify specific values
	chat, _ := resp["chat"].(map[string]any)
	assert.Equal(t, float64(5), chat["system_prompt_interval"])
	assert.Equal(t, float64(15), chat["initial_messages"])

	upload, _ := resp["upload"].(map[string]any)
	assert.Equal(t, float64(50), upload["max_size_mb"])

	terminal, _ := resp["terminal"].(map[string]any)
	assert.Equal(t, true, terminal["enabled"])
	assert.Equal(t, "10m", terminal["idle_timeout"])

	// Verify summarize section
	summarize, _ := resp["summarize"].(map[string]any)
	assert.Equal(t, "simple", summarize["tts_backend"])

	// When engine=edge, engine-specific sub-configs should NOT be present
	tts, _ := resp["tts"].(map[string]any)
	assert.NotContains(t, tts, "openai")
	// TTS response no longer contains summarize_backend, summarize_model, or api
	assert.NotContains(t, tts, "summarize_backend")
	assert.NotContains(t, tts, "summarize_model")
	assert.NotContains(t, tts, "api")
	// Internal fields should never be present
	assert.NotContains(t, tts, "inline_code_max_len")
	assert.NotContains(t, tts, "max_summarize_runes")

	// Verify sensitive fields are NOT present
	assert.NotContains(t, resp, "password")
	assert.NotContains(t, resp, "host")
	assert.NotContains(t, resp, "port")
	assert.NotContains(t, resp, "log_level")
	assert.NotContains(t, resp, "log_dir")
	assert.NotContains(t, resp, "watch_dir")

	// TLS exposes only the cert directory path and active state — never the
	// legacy private key path or PEM contents.
	tls, _ := resp["tls"].(map[string]any)
	assert.Contains(t, tls, "cert_dir")
	assert.Contains(t, tls, "active")
	assert.NotContains(t, tls, "key_file")
	assert.NotContains(t, tls, "cert_file")
	assert.NotContains(t, tls, "enabled")

	// Verify port_forward doesn't expose host_key
	pf, _ := resp["port_forward"].(map[string]any)
	assert.NotContains(t, pf, "host_key")

	// WebDAV must be present: the settings page's status row and its credential
	// / read-only / hide rows all read this snapshot. Omitting the section made
	// an enabled share report 已停用 while 功能编排 (which reads /api/features)
	// showed it on.
	webdav, _ := resp["webdav"].(map[string]any)
	require.NotNil(t, webdav, "GET /api/config must include the webdav section")
	assert.Equal(t, true, webdav["enabled"])
	assert.Equal(t, "/srv/share", webdav["root"])
	assert.Equal(t, "davuser", webdav["username"])
	assert.Equal(t, "davpass", webdav["password"])
	assert.Equal(t, true, webdav["password_auto"])
	assert.Equal(t, true, webdav["read_only"])
	assert.Equal(t, []any{".git", ".env"}, webdav["hide"])
}

func TestServeConfig_Get_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeConfig_Get_Unauthorized(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.SessionToken = "test-token"

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	w := callHandler(middleware.Auth(ServeConfig), req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// --- PATCH /api/config tests ---

func TestServeConfig_Patch_Success(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	cfg.Upload.MaxSizeMB = 100
	model.ConfigInstance = cfg

	body := `{"chat":{"system_prompt_interval":20},"upload":{"max_size_mb":50}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	// Both chat.system_prompt_interval and upload.max_size_mb are hot-reload fields
	assert.False(t, resp["needs_restart"].(bool), "hot-reload fields should not need restart")
	changed, ok := resp["changed_cold_fields"].([]any)
	assert.True(t, ok)
	assert.Empty(t, changed, "no cold fields should be reported for hot-reload changes")

	assert.Equal(t, 20, model.ConfigInstance.Chat.SystemPromptInterval)
	assert.Equal(t, 50, model.ConfigInstance.Upload.MaxSizeMB)
}

// The auto-continue toggle and its retry count must survive a PATCH round trip:
// a field that is in PatchableConfigPaths but missing from applyConfigPatch is
// accepted, written to config.yaml, and then never reflected in
// ConfigInstance — the UI toggle would silently snap back.
func TestServeConfig_Patch_AutoContinue(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"chat":{"auto_continue_enabled":true,"auto_continue_max_retries":-1},"language":"en"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.Chat.AutoContinueEnabled,
		"auto_continue_enabled must be applied to ConfigInstance")
	assert.Equal(t, -1, model.ConfigInstance.Chat.AutoContinueMaxRetries,
		"auto_continue_max_retries must keep the -1 unlimited sentinel")
	assert.Equal(t, "en", model.ConfigInstance.Language)
	// Hot-reload fields must not trigger a restart dialog.
	assert.Equal(t, "en", model.Language, "applyHotReloadGlobals must sync model.Language")
	assert.True(t, model.ChatAutoContinueEnabled)
	assert.Equal(t, -1, model.ChatAutoContinueMaxRetries)
}

// The auto-rename toggle must survive a PATCH round trip: in
// PatchableConfigPaths but missing from applyConfigPatch means the PATCH is
// accepted, written to config.yaml, and then never reflected in ConfigInstance
// — the UI toggle would silently snap back.
func TestServeConfig_Patch_AutoRename(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.ChatAutoRenameEnabled = false
	t.Cleanup(func() { model.ChatAutoRenameEnabled = false })

	body := `{"chat":{"auto_rename_enabled":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.Chat.AutoRenameEnabled,
		"auto_rename_enabled must be applied to ConfigInstance")
	assert.True(t, model.ChatAutoRenameEnabled,
		"applyHotReloadGlobals must sync model.ChatAutoRenameEnabled")
	// It is a hot-reload field: no restart may be requested.
	assert.NotContains(t, w.Body.String(), `"needs_restart":true`)
}

// The group-chat user nickname must survive a PATCH round trip and be mirrored
// into the model global so group prompts pick it up without a restart.
func TestServeConfig_Patch_UserNickname(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.UserNickname = "User"
	t.Cleanup(func() { model.UserNickname = "" })

	body := `{"user":{"nickname":"老板"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "老板", model.ConfigInstance.User.Nickname,
		"user.nickname must be applied to ConfigInstance")
	assert.Equal(t, "老板", model.UserNickname,
		"applyHotReloadGlobals must sync model.UserNickname")
	assert.NotContains(t, w.Body.String(), `"needs_restart":true`)
}

// 参会称呼 (meeting.attendee_name) is the meeting's OWN name for the user. It
// round-trips through PATCH /api/config, is trimmed and stored, and — the point
// of the whole field — never touches user.nickname.
func TestServeConfig_Patch_MeetingAttendeeName(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.User.Nickname = "老板"
	model.UserNickname = "老板"
	t.Cleanup(func() { model.UserNickname = "" })

	body := `{"meeting":{"attendee_name":"  泷泽  "}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "泷泽", model.ConfigInstance.Meeting.AttendeeName,
		"a meeting-only change must be stored trimmed")
	assert.Equal(t, "老板", model.ConfigInstance.User.Nickname,
		"editing 参会称呼 must not rewrite the chat nickname")
	assert.Equal(t, "老板", model.UserNickname,
		"the chat identity global must be untouched")
	assert.NotContains(t, w.Body.String(), `"needs_restart":true`)

	// The reverse direction: editing the chat nickname leaves 参会称呼 alone.
	body = `{"user":{"nickname":"新老板"}}`
	req = httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "泷泽", model.ConfigInstance.Meeting.AttendeeName,
		"editing the chat nickname must not rewrite 参会称呼")
}

// 参会称呼 has its own rules: it is only ever READ on screen, so the
// group-routing delimiters and agent-name uniqueness do not apply — but a
// control character still cannot be stored, because the value is written
// verbatim into chat.md as a speaker label.
func TestServeConfig_Patch_MeetingAttendeeNameValidation(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// A comma, quotes and an angle bracket are all legitimate meeting names.
	model.ConfigInstance = model.Config{}
	body := `{"meeting":{"attendee_name":"张, 李 <访客>"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "张, 李 <访客>", model.ConfigInstance.Meeting.AttendeeName)

	// An agent's name is a fine meeting name too: nothing routes to it.
	model.ConfigInstance = model.Config{}
	body = `{"meeting":{"attendee_name":"Claude"}}`
	req = httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeConfig, req)
	assert.Equal(t, http.StatusOK, w.Code, "a meeting name must not be checked against agent names")

	for _, bad := range []string{"a\nb", "a\u0007b", strings.Repeat("字", model.MaxMeetingAttendeeRunes+1)} {
		model.ConfigInstance = model.Config{}
		model.ConfigInstance.Meeting.AttendeeName = "原名"
		body, _ := json.Marshal(map[string]any{"meeting": map[string]any{"attendee_name": bad}})
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, "attendee name %q must be rejected", bad)
		assert.Contains(t, w.Body.String(), "InvalidMeetingAttendeeName",
			"the 400 must carry the localized msgKey")
		assert.Equal(t, "原名", model.ConfigInstance.Meeting.AttendeeName,
			"a rejected value must not be stored")
	}
}

// Surrounding whitespace must be stripped before validation and storage. The
// nickname is a routing target and the mention parser trims each target, so a
// stored "  User  " would be unreachable (byName keys it untrimmed, lookup
// trims). The PATCH path normalizes it so stored == validated == looked-up.
func TestServeConfig_Patch_UserNicknameTrimsWhitespace(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.UserNickname = "User"
	t.Cleanup(func() { model.UserNickname = "" })

	body, _ := json.Marshal(map[string]any{"user": map[string]any{"nickname": "  老板  "}})
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "老板", model.ConfigInstance.User.Nickname, "surrounding whitespace must be stripped")
	assert.Equal(t, "老板", model.UserNickname, "the model global must hold the trimmed value")

	// An all-whitespace nickname trims to empty, which is a VALID value meaning
	// "not configured" — the fallback literal is applied where the name is
	// used, never stored. This is what makes "user set this" distinguishable
	// from "the user has no name".
	model.ConfigInstance.User.Nickname = "老板"
	blank, _ := json.Marshal(map[string]any{"user": map[string]any{"nickname": "   "}})
	req = httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(blank)))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeConfig, req)
	assert.Equal(t, http.StatusOK, w.Code, "clearing the nickname must be allowed")
	assert.Equal(t, "", model.ConfigInstance.User.Nickname, "the cleared value must be stored as empty")
	assert.Equal(t, "", model.UserNickname, "the model global must hold the cleared value")
}

// The user profile is the free-form half of the identity: optional, trimmed,
// hot-reloaded into the model global, and bounded because it is injected into
// every agent system prompt.
func TestServeConfig_Patch_UserProfile(t *testing.T) {
	teardown := setupPersistTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	origProfile := model.UserProfile
	t.Cleanup(func() { model.UserProfile = origProfile })

	body, _ := json.Marshal(map[string]any{"user": map[string]any{"profile": "  做后端，偏好简洁回答  "}})
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "做后端，偏好简洁回答", model.ConfigInstance.User.Profile,
		"the profile must be trimmed and stored")
	assert.Equal(t, "做后端，偏好简洁回答", model.UserProfile,
		"applyHotReloadGlobals must sync model.UserProfile")
	assert.NotContains(t, w.Body.String(), `"needs_restart":true`,
		"the profile is injected per request, so no restart is needed")

	// An over-long profile is rejected rather than silently truncated, and the
	// stored value is left untouched.
	model.ConfigInstance.User.Profile = "做后端"
	long, _ := json.Marshal(map[string]any{"user": map[string]any{
		"profile": strings.Repeat("字", model.MaxUserProfileRunes+1),
	}})
	req = httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(long)))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "InvalidUserProfile")
	assert.Equal(t, "做后端", model.ConfigInstance.User.Profile, "a rejected value must not be stored")
}

// A malformed nickname answers 400 with the localized InvalidUserNickname key,
// not the raw English validation message (which the UI cannot translate).
func TestServeConfig_Patch_UserNicknameInvalidIsLocalized(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.User.Nickname = "User"
	model.ConfigInstance = cfg

	body := `{"user":{"nickname":"a,b"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "InvalidUserNickname",
		"the 400 must carry the localized msgKey, not the raw English message")
	assert.NotContains(t, w.Body.String(), "user.nickname must be",
		"the raw validation string must not leak into the response")
}

// A nickname containing a protocol delimiter (quote / angle bracket / comma) or
// a control character is rejected — it would break the routing tag's targets
// attribute. The value is validated before it is stored.
func TestServeConfig_Patch_UserNicknameRejectsInvalidChars(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	for _, bad := range []string{`a"b`, `a<b`, `a>b`, `a,b`, "a\nb"} {
		cfg := model.Config{}
		cfg.User.Nickname = "User"
		model.ConfigInstance = cfg
		body, _ := json.Marshal(map[string]any{"user": map[string]any{"nickname": bad}})
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, "nickname %q must be rejected", bad)
		assert.Equal(t, "User", model.ConfigInstance.User.Nickname, "a rejected value must not be stored")
	}
}

// group_max_speeches round-trips through PATCH /api/config and is synced into
// the model global so the group orchestrator picks it up without a restart. It
// must be a positive integer: 0 / negative would stop the discussion before
// anyone spoke, so those are rejected.
func TestServeConfig_Patch_GroupMaxSpeeches(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	orig := model.ChatGroupMaxSpeeches
	t.Cleanup(func() { model.ChatGroupMaxSpeeches = orig })

	body := `{"chat":{"group_max_speeches":42}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 42, model.ConfigInstance.Chat.GroupMaxSpeeches,
		"group_max_speeches must be applied to ConfigInstance")
	assert.Equal(t, 42, model.ChatGroupMaxSpeeches,
		"applyHotReloadGlobals must sync model.ChatGroupMaxSpeeches")
	assert.NotContains(t, w.Body.String(), `"needs_restart":true`)

	// Non-positive values are rejected and do not overwrite the stored value.
	model.ConfigInstance.Chat.GroupMaxSpeeches = 42
	for _, bad := range []int{0, -1} {
		b, _ := json.Marshal(map[string]any{"chat": map[string]any{"group_max_speeches": bad}})
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, "group_max_speeches=%d must be rejected", bad)
		assert.Equal(t, 42, model.ConfigInstance.Chat.GroupMaxSpeeches, "a rejected value must not be stored")
	}
}

// recent_project_cards_max_count round-trips through PATCH /api/config and is
// synced into the model global so the overview endpoint honors it without a
// restart. 0 is rejected rather than read as "hide the section": an empty active
// set already hides it, so 0 has no distinct meaning.
func TestServeConfig_Patch_RecentProjectCardsMaxCount(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	orig := model.ChatRecentProjectCardsMaxCount
	t.Cleanup(func() { model.ChatRecentProjectCardsMaxCount = orig })

	body := `{"chat":{"recent_project_cards_max_count":3}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 3, model.ConfigInstance.Chat.RecentProjectCardsMaxCount,
		"the value must be applied to ConfigInstance")
	assert.Equal(t, 3, model.ChatRecentProjectCardsMaxCount,
		"applyHotReloadGlobals must sync the model global")

	model.ConfigInstance.Chat.RecentProjectCardsMaxCount = 3
	for _, bad := range []int{0, -1} {
		b, _ := json.Marshal(map[string]any{"chat": map[string]any{"recent_project_cards_max_count": bad}})
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, "count=%d must be rejected", bad)
		assert.Equal(t, 3, model.ConfigInstance.Chat.RecentProjectCardsMaxCount, "a rejected value must not be stored")
	}
}

// recent_project_cards_window_hours is the other half of the same feature: how
// far back a project still earns a collapsed card. It round-trips like the cap
// and rejects 0 for the same reason — a zero window reads as "the feature is
// off", not as a preference.
func TestServeConfig_Patch_RecentProjectCardsWindowHours(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	orig := model.ChatRecentProjectCardsWindowHours
	t.Cleanup(func() { model.ChatRecentProjectCardsWindowHours = orig })

	body := `{"chat":{"recent_project_cards_window_hours":72}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 72, model.ConfigInstance.Chat.RecentProjectCardsWindowHours,
		"the value must be applied to ConfigInstance")
	assert.Equal(t, 72, model.ChatRecentProjectCardsWindowHours,
		"applyHotReloadGlobals must sync the model global")

	model.ConfigInstance.Chat.RecentProjectCardsWindowHours = 72
	for _, bad := range []int{0, -1} {
		b, _ := json.Marshal(map[string]any{"chat": map[string]any{"recent_project_cards_window_hours": bad}})
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, "hours=%d must be rejected", bad)
		assert.Equal(t, 72, model.ConfigInstance.Chat.RecentProjectCardsWindowHours, "a rejected value must not be stored")
	}
}

// chat.session_sort_recent round-trips through PATCH /api/config and is synced
// into the model global so the session queries honor it without a restart.
func TestServeConfig_Patch_SessionSortRecent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	orig := model.ChatSessionSortRecent
	t.Cleanup(func() { model.ChatSessionSortRecent = orig })
	model.ChatSessionSortRecent = false

	body := `{"chat":{"session_sort_recent":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.Chat.SessionSortRecent,
		"the value must be applied to ConfigInstance")
	assert.True(t, model.ChatSessionSortRecent,
		"applyHotReloadGlobals must sync the model global")

	// GET must expose it so the settings switch renders the saved state.
	getReq := newRequest(t, http.MethodGet, "/api/config", nil)
	getW := callHandler(ServeConfig, getReq)
	assertOK(t, getW)
	var result struct {
		Chat struct {
			SessionSortRecent bool `json:"session_sort_recent"`
		} `json:"chat"`
	}
	require.NoError(t, json.Unmarshal(getW.Body.Bytes(), &result))
	assert.True(t, result.Chat.SessionSortRecent, "the switch must be part of GET /api/config")
}

// The window must reach the client, otherwise the settings row renders empty
// even though the server honors it.
func TestServeConfig_Get_ExposesRecentProjectCardsWindow(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.RecentProjectCardsWindowHours = 36

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	w := callHandler(ServeConfig, req)
	assertOK(t, w)

	var result struct {
		Chat struct {
			RecentProjectCardsWindow int `json:"recent_project_cards_window_hours"`
		} `json:"chat"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, 36, result.Chat.RecentProjectCardsWindow, "the window must be part of GET /api/config")
}

// A nickname equal to an existing agent's name is a conflict (409), not a
// malformed value: the agent-side guard rejects the reverse direction, so the
// two must agree.
func TestServeConfig_Patch_UserNicknameCollidesWithAgent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.User.Nickname = "User"
	model.ConfigInstance = cfg
	require.NoError(t, service.SaveAgent(store.WriteDB(), &model.Agent{ID: "claude", Name: "老板", Backend: "claude"}))

	body := `{"user":{"nickname":"老板"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "UserNicknameTaken")
	assert.Equal(t, "User", model.ConfigInstance.User.Nickname, "a rejected nickname must not be stored")
}

// Retry counts below the -1 sentinel are unrepresentable and must be rejected
// rather than stored (they would read as "unlimited" by accident).
func TestServeConfig_Patch_AutoContinueRetriesBelowSentinel(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"chat":{"auto_continue_max_retries":-2}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// The forge kill-switch must survive a PATCH round trip. It is in
// PatchableConfigPaths, so a PATCH is accepted and written to config.yaml — but
// when applyConfigPatch has no branch for it, ConfigInstance (and therefore the
// event-trigger consumer and GET /api/config) never sees the change. The toggle
// then flips visually for one render and snaps back on the reload that
// patchConfig() performs.
func TestServeConfig_Patch_ForgePauseEventTasks(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"forge":{"pause_event_tasks":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.Forge.PauseEventTasks,
		"pause_event_tasks must be applied to ConfigInstance")

	// GET must echo the stored value, otherwise the switch resets on reload.
	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	gw := callHandler(ServeConfig, getReq)
	assert.Equal(t, http.StatusOK, gw.Code)
	assert.Contains(t, gw.Body.String(), `"pause_event_tasks":true`)
}

// TestServeConfig_Patch_ForgeEnabledRoundTrip covers the master switch: the
// value must reach ConfigInstance (a whitelisted-but-unapplied field is the bug
// the guard below exists for) and must be echoed by GET, or the toggle snaps
// back on the reload patchConfig() performs.
func TestServeConfig_Patch_ForgeEnabledRoundTrip(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{Forge: model.ForgeConfig{Enabled: true}}

	body := `{"forge":{"enabled":false}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.False(t, model.ConfigInstance.Forge.Enabled,
		"forge.enabled must be applied to ConfigInstance")

	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	gw := callHandler(ServeConfig, getReq)
	assert.Equal(t, http.StatusOK, gw.Code)
	assert.Contains(t, gw.Body.String(), `"enabled":false`,
		"GET must echo the switch, otherwise the UI resets it on reload")
}

// TestServeConfig_Patch_MailEnabledRoundTrip covers the mail master switch. The
// value must reach ConfigInstance (a whitelisted-but-unapplied field is the bug
// the guard below exists for) and must be echoed by GET, or the toggle snaps
// back on the reload patchConfig() performs — and the dock tab would reappear.
func TestServeConfig_Patch_MailEnabledRoundTrip(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{Mail: model.MailConfig{Enabled: true}}

	body := `{"mail":{"enabled":false}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.False(t, model.ConfigInstance.Mail.Enabled,
		"mail.enabled must be applied to ConfigInstance")

	// A feature switch is hot by construction: the plugin lifecycle has already
	// stopped the mail worker, so telling the user to restart would be wrong.
	// (In production this is derived from the registry; here it is covered by
	// hotReloadFields, so this pins the response shape either way.)
	var patchResp struct {
		NeedsRestart bool `json:"needs_restart"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patchResp))
	assert.False(t, patchResp.NeedsRestart, "a feature switch must not ask for a restart")

	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	gw := callHandler(ServeConfig, getReq)
	assert.Equal(t, http.StatusOK, gw.Code)
	assert.Contains(t, gw.Body.String(), `"mail":{"enabled":false,`,
		"GET must echo the switch, otherwise the UI resets it on reload")
}

// TestServeConfig_Patch_MailNotifyRoundTrip covers the new-mail notification
// switch: it must land in ConfigInstance and be reported as hot (the sync
// worker reads it at the next pass, so a restart prompt would be wrong).
func TestServeConfig_Patch_MailNotifyRoundTrip(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{Mail: model.MailConfig{Enabled: true, Notify: true}}

	body := `{"mail":{"notify":false}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.False(t, model.ConfigInstance.Mail.Notify,
		"mail.notify must be applied to ConfigInstance")

	var patchResp struct {
		NeedsRestart bool `json:"needs_restart"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patchResp))
	assert.False(t, patchResp.NeedsRestart, "mail.notify is read live; it must not ask for a restart")
}

// TestServeConfig_Patch_MailSyncTuningRoundTrip covers the three sync knobs.
//
// They are server-side numbers the worker re-reads every pass, so a value that
// reaches config.yaml but not ConfigInstance would look saved and change
// nothing — the exact bug TestApplyConfigPatchCoversEveryPatchableField guards
// structurally. This is the behavioral half.
func TestServeConfig_Patch_MailSyncTuningRoundTrip(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{Mail: model.MailConfig{Enabled: true}}

	body := `{"mail":{"sync_interval_minutes":15,"sync_window":300,"body_prefetch":0}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 15, model.ConfigInstance.Mail.SyncIntervalMinutes)
	assert.Equal(t, 300, model.ConfigInstance.Mail.SyncWindow)
	// 0 is a real value here ("do not prefetch"), so it must survive both the
	// patch and the JSON round trip instead of being read as "absent".
	assert.Equal(t, 0, model.ConfigInstance.Mail.BodyPrefetch)

	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	gw := callHandler(ServeConfig, getReq)
	assert.Equal(t, http.StatusOK, gw.Code)
	assert.Contains(t, gw.Body.String(), `"sync_interval_minutes":15`)
	assert.Contains(t, gw.Body.String(), `"sync_window":300`)
	assert.Contains(t, gw.Body.String(), `"body_prefetch":0`)
}

// TestServeConfig_Patch_MailSyncTuningBounds keeps the stored value inside the
// range the UI advertises. PATCH does not re-run ApplyDefaults, so whatever is
// accepted here is echoed back by GET — an out-of-range number would make the
// panel show a value the worker cannot honor.
func TestServeConfig_Patch_MailSyncTuningBounds(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"interval below 1", `{"mail":{"sync_interval_minutes":0}}`},
		{"interval above 120", `{"mail":{"sync_interval_minutes":121}}`},
		{"window below 20", `{"mail":{"sync_window":19}}`},
		{"window above 500", `{"mail":{"sync_window":501}}`},
		{"prefetch below 0", `{"mail":{"body_prefetch":-1}}`},
		{"prefetch above 50", `{"mail":{"body_prefetch":51}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()
			model.ConfigInstance = model.Config{Mail: model.MailConfig{Enabled: true}}

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "mail.")
			// A rejected patch must not half-apply.
			assert.Equal(t, 0, model.ConfigInstance.Mail.SyncWindow)
		})
	}
}

// TestServeConfig_Patch_ForgeDisableClearsBindings is the behavior the user
// asked for: turning the integration off is a real disable, not a hidden tab —
// every project's repository binding must be removed so polling has nothing to
// fetch and nothing can be notified about.
func TestServeConfig_Patch_ForgeDisableClearsBindings(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	registerDisableHookPlugin(t, "forge", "forge", plugforge.ForgeDisableEffect, map[string]bool{
		"forge.enabled":      true,
		"forge.insecure_tls": true,
	})
	model.ConfigInstance = model.Config{Forge: model.ForgeConfig{Enabled: true}}

	// Bind the test project (and a second one) so the clear has something to do.
	dirs := []string{env.ProjectDir, filepath.Join(env.WatchDir, "project2")}
	for _, dir := range dirs {
		_ = os.MkdirAll(dir, 0o755)
		require.NoError(t, service.UpsertProjectForge(service.ProjectForge{
			ProjectPath: dir, Platform: "github", Host: "github.com",
			Owner: "acme", Repo: "widgets", Source: "auto",
		}))
	}

	body := `{"forge":{"enabled":false}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code)

	for _, dir := range dirs {
		got, err := service.GetProjectForge(dir)
		require.NoError(t, err)
		assert.Nil(t, got, "disabling must clear every project's binding, not just the active one")
	}
}

// TestServeConfig_Patch_ForgeEnableKeepsBindings is the mirror image: turning it
// back on must NOT clear anything. A switch whose "off" is destructive and
// whose "on" also mutates state would make the value meaningless.
func TestServeConfig_Patch_ForgeEnableKeepsBindings(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{Forge: model.ForgeConfig{Enabled: false}}
	require.NoError(t, service.UpsertProjectForge(service.ProjectForge{
		ProjectPath: env.ProjectDir, Platform: "github", Host: "github.com",
		Owner: "acme", Repo: "widgets", Source: "auto",
	}))

	body := `{"forge":{"enabled":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code)

	got, err := service.GetProjectForge(env.ProjectDir)
	require.NoError(t, err)
	assert.NotNil(t, got, "enabling must not touch bindings")
}

// TestApplyConfigPatchCoversEveryPatchableField is the structural guard for the
// class of bug above. PatchableConfigPaths decides what a PATCH may contain;
// applyConfigPatch decides what actually reaches ConfigInstance. Nothing forces
// the two to agree, so a field can be whitelisted, persisted to config.yaml, and
// still never applied — the write looks successful (HTTP 200, value on disk) and
// only the in-memory state is stale, which the UI shows as a toggle that snaps
// back after the reload patchConfig() performs.
//
// The check is deliberately coarse: it only requires that each whitelisted
// leaf's name appears somewhere in applyConfigPatch. That is enough to catch a
// wholly missing branch (this bug) without pinning down how a field is applied,
// so refactors that restructure the function stay green. It cannot catch a
// branch that reads the wrong key or assigns the wrong target — those need a
// round-trip test, which every whitelisted field should have anyway.
func TestApplyConfigPatchCoversEveryPatchableField(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok, "runtime.Caller must resolve this test file")
	path := filepath.Join(filepath.Dir(file), "settings.go")
	fset := token.NewFileSet()
	// Parsed rather than grepped: the leaf names are Go string literals, and a
	// regex over the raw text has to get quote pairing right across every
	// comment and raw string in the function. The AST has no such ambiguity.
	parsed, err := parser.ParseFile(fset, path, nil, 0)
	require.NoError(t, err, "settings.go must parse")

	// Collect the string literals used as map keys inside applyConfigPatch.
	// Bounding the walk to that function keeps a leaf from being "covered" by
	// an unrelated mention elsewhere in the file.
	// applyConfigPatch delegates the per-engine STT sections to small appliers
	// (three engines x ~9 fields would otherwise bloat an already exhaustive
	// function). The guard follows those explicitly rather than by name prefix:
	// a renamed or dropped helper must fail here, not silently stop covering the
	// fields it used to apply.
	extractedAppliers := map[string]bool{
		"applySTTVLLMPatch":    false,
		"applySTTDoubaoPatch":  false,
		"applySTTAlibabaPatch": false,
		"applySTTTencentPatch": false,
	}

	bodies := map[string]*ast.BlockStmt{}
	ast.Inspect(parsed, func(n ast.Node) bool {
		fn, isFn := n.(*ast.FuncDecl)
		if !isFn {
			return true
		}
		if fn.Name.Name == "applyConfigPatch" {
			bodies[fn.Name.Name] = fn.Body
			return true
		}
		if _, want := extractedAppliers[fn.Name.Name]; want {
			bodies[fn.Name.Name] = fn.Body
			extractedAppliers[fn.Name.Name] = true
		}
		return true
	})
	_, ok = bodies["applyConfigPatch"]
	require.True(t, ok, "applyConfigPatch must exist")
	for name, found := range extractedAppliers {
		assert.True(t, found, "%s is listed as an extracted applier but no longer exists; "+
			"update this guard alongside the extraction", name)
	}

	applied := map[string]bool{}
	appliedByFunc := map[string]map[string]bool{}
	for name, body := range bodies {
		leaves := map[string]bool{}
		ast.Inspect(body, func(n ast.Node) bool {
			if lit, isLit := n.(*ast.BasicLit); isLit && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					applied[s] = true
					leaves[s] = true
				}
			}
			return true
		})
		appliedByFunc[name] = leaves
	}

	// The engine sections are applied by three sibling helpers whose field names
	// overlap almost entirely (every engine has its own enable_itn, streaming,
	// …). A union check would let one engine's branch be deleted and still pass,
	// because the same leaf name survives in a sibling. So a section's fields
	// are checked against ITS applier.
	sectionApplier := map[string]string{
		"stt.vllm.":    "applySTTVLLMPatch",
		"stt.doubao.":  "applySTTDoubaoPatch",
		"stt.alibaba.": "applySTTAlibabaPatch",
		"stt.tencent.": "applySTTTencentPatch",
	}

	var missing []string
	for p := range PatchableConfigPaths {
		// Fields that are deliberately PATCHable but NOT applied to
		// ConfigInstance. The premise of this guard — "whitelisted means
		// applied" — does not hold for a value the server pins and ignores:
		// port_forward.transport is accepted for API compatibility (a 200, not
		// a 400) and then overwritten with the pinned constant, so it will
		// never appear as an applied leaf. Listed explicitly (and checked
		// below) so the exception cannot rot silently into a real gap.
		if ignoredOnPurpose[p] {
			continue
		}
		leaf := p
		if i := strings.LastIndex(p, "."); i >= 0 {
			leaf = p[i+1:]
		}
		for prefix, fn := range sectionApplier {
			if strings.HasPrefix(p, prefix) {
				if !appliedByFunc[fn][leaf] {
					missing = append(missing, p)
				}
				leaf = ""
				break
			}
		}
		if leaf == "" {
			continue
		}
		if !applied[leaf] {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)

	assert.Empty(t, missing,
		"these paths are PATCHable but never applied to ConfigInstance; "+
			"the PATCH returns 200 and writes config.yaml, so the value silently "+
			"never takes effect: %v", missing)

	// An ignored-on-purpose path must still be whitelisted — otherwise it is
	// dead weight here and the exception is hiding a removal.
	for p := range ignoredOnPurpose {
		assert.True(t, PatchableConfigPaths[p],
			"%s is listed as ignored-on-purpose but is no longer PATCHable; "+
				"drop it from ignoredOnPurpose", p)
	}
}

// ignoredOnPurpose are PATCHable config paths whose value the server accepts and
// then discards. Keeping this list short and justified is the point.
var ignoredOnPurpose = map[string]bool{
	// Pinned to "both" by applyConfigPatch (see the transport pin there). The
	// frontend still PATCHes and reads the field, so it must stay whitelisted;
	// it just no longer reaches ConfigInstance.
	"port_forward.transport": true,
	// Legacy retention keys: accepted for old clients (200), deliberately not
	// applied — cfgwrite drops them and nothing reads the fields.
	"session.archive_retention_enabled": true,
	"session.archive_retention_days":    true,
	"rag.retention_days":                true,
}

// An unsupported language would make every background-localized string fall
// back to its message key, so it is rejected at the boundary.
func TestServeConfig_Patch_InvalidLanguage(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"language":"fr"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfig_Patch_ForbiddenField_Password(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{"password":"hacked"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfig_Patch_ForbiddenField_TLSLegacyEnabled(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Legacy tls.enabled is deprecated and no longer patchable.
	body := `{"tls":{"enabled":false}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfig_Patch_TLSCertDir(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{"tls":{"cert_dir":"/custom/certs"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "/custom/certs", model.ConfigInstance.TLS.CertDir)
}

func TestServeConfig_Patch_InvalidEngine(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{"tts":{"engine":"invalid_engine"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfig_Patch_InvalidSummarizeTtsBackend(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{"summarize":{"tts_backend":"nonexistent"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "summarize.tts_backend must be one of")
}

func TestServeConfig_Patch_NegativeNumber(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{"chat":{"initial_messages":-1}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfig_Patch_InvalidJSON(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{invalid json`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfig_Patch_EmptyBody(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// --- POST /api/config/restart tests ---

func TestServeConfigRestart_Success(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	restartCh := make(chan struct{}, 1)
	SetRestartFunc(func() error {
		restartCh <- struct{}{}
		return nil
	})

	req := httptest.NewRequest(http.MethodPost, "/api/config/restart", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigRestart, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Equal(t, "restarting", resp["status"])

	select {
	case <-restartCh:
	case <-time.After(5 * time.Second):
		t.Fatal("restart function was not called within timeout")
	}
}

// TestServeConfigRestart_FailureIsReported is the regression test for the
// "clicked restart, page reloaded, still the old server" report.
//
// The handler used to answer 200 "restarting" unconditionally from a
// goroutine, so a restart that never started (the running binary's path was
// gone after an npm reinstall) looked identical to a successful one: the client
// polled, the still-alive old process answered, and the page reloaded onto the
// same build. A failure must now surface as 500 so the UI can say so.
func TestServeConfigRestart_FailureIsReported(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origRestartFunc := restartFunc
	restartFunc = func() error {
		return errors.New("running binary is not accessible at /nope/clawbench")
	}
	defer func() { restartFunc = origRestartFunc }()

	req := httptest.NewRequest(http.MethodPost, "/api/config/restart", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigRestart, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "RestartFailed", resp["msgKey"])
	// The reason must reach the user — "restart failed" alone is not actionable.
	assert.Contains(t, fmt.Sprint(resp["detail"]), "/nope/clawbench")
}

func TestServeConfigRestart_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := httptest.NewRequest(http.MethodGet, "/api/config/restart", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigRestart, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeConfig_Get_DefaultAgent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.DefaultAgent = "codebuddy"
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)

	assert.Contains(t, resp, "default_agent")
	assert.Equal(t, "codebuddy", resp["default_agent"])
}

func TestServeConfig_Patch_DefaultAgent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.DefaultAgent = "codebuddy"
	model.ConfigInstance = cfg

	body := `{"default_agent":"claude"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "claude", model.ConfigInstance.DefaultAgent)
	assert.Equal(t, "claude", model.DefaultAgentID)
}

// Switching to the OpenAI engine must be accepted without sub-config (the user
// fills it in one field at a time).
func TestServeConfig_Patch_OpenAIEngineWithoutConfig(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.TTS.Engine = "edge"
	model.ConfigInstance = cfg

	body := `{"tts":{"engine":"openai"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "openai", model.ConfigInstance.TTS.Engine)
}

// Once the engine is already "openai", saving a partial sub-config that leaves
// base_url / model / voice empty must be rejected — the provider has no
// sensible default for any of them.
func TestServeConfig_Patch_OpenAISubConfigRequiresFields(t *testing.T) {
	cases := []struct {
		name    string
		cfg     model.Config
		body    string
		wantSub string
	}{
		{
			name:    "missing base_url",
			cfg:     model.Config{},
			body:    `{"tts":{"openai":{"model":"gpt-4o-mini-tts","voice":"alloy"}}}`,
			wantSub: "openai.base_url is required",
		},
		{
			name:    "missing model",
			cfg:     model.Config{},
			body:    `{"tts":{"openai":{"base_url":"https://api.openai.com/v1","voice":"alloy"}}}`,
			wantSub: "openai.model is required",
		},
		{
			name:    "missing voice",
			cfg:     model.Config{},
			body:    `{"tts":{"openai":{"base_url":"https://api.openai.com/v1","model":"gpt-4o-mini-tts"}}}`,
			wantSub: "openai.voice is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()

			tc.cfg.TTS.Engine = "openai"
			model.ConfigInstance = tc.cfg

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), tc.wantSub)
		})
	}
}

func TestServeConfig_Patch_OpenAISubConfigAccepted(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.TTS.Engine = "openai"
	cfg.TTS.OpenAI.BaseURL = "https://api.openai.com/v1"
	cfg.TTS.OpenAI.Model = "gpt-4o-mini-tts"
	cfg.TTS.OpenAI.Voice = "alloy"
	model.ConfigInstance = cfg

	body := `{"tts":{"openai":{"api_key":"sk-abc"}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "sk-abc", model.ConfigInstance.TTS.OpenAI.APIKey)
}

func TestServeConfig_Patch_OpenAIInvalidBaseURL(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"tts":{"openai":{"base_url":"not a url"}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tts.openai.base_url must be a valid URL")
}

func TestServeConfig_Patch_AlibabaInvalidBaseURL(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"tts":{"alibaba":{"base_url":"not a url"}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tts.alibaba.base_url must be a valid URL")
}

// GET must return every vendor block regardless of which engine is selected:
// hiding the saved credentials of the engines you are not using makes switching
// back look like the configuration was lost.
func TestServeConfig_Get_VendorTTSBlocksAlwaysPresent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.TTS.Engine = "edge"
	cfg.TTS.Alibaba.APIKey = "sk-a"
	cfg.TTS.Tencent.SecretID = "AKID"
	cfg.TTS.Tencent.VoiceType = 101001
	cfg.TTS.Volcano.APIKey = "key-x"
	cfg.TTS.Volcano.Voice = "voice-x"
	cfg.TTS.Minimax.APIKey = "mm-key"
	cfg.TTS.Minimax.Voice = "voice-m"
	model.ConfigInstance = cfg

	req := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	tts, ok := resp["tts"].(map[string]any)
	require.True(t, ok, "response must carry a tts object")

	alibaba, ok := tts["alibaba"].(map[string]any)
	require.True(t, ok, "alibaba block must be present")
	assert.Equal(t, "sk-a", alibaba["api_key"])

	tencent, ok := tts["tencent"].(map[string]any)
	require.True(t, ok, "tencent block must be present")
	assert.Equal(t, "AKID", tencent["secret_id"])

	volcano, ok := tts["volcano"].(map[string]any)
	require.True(t, ok, "volcano block must be present")
	assert.Equal(t, "voice-x", volcano["voice"])

	minimax, ok := tts["minimax"].(map[string]any)
	require.True(t, ok, "minimax block must be present")
	assert.Equal(t, "voice-m", minimax["voice"])
}

func TestServeConfig_Patch_InvalidDefaultAgent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Set up agents so we can validate
	model.Agents = map[string]*model.Agent{"test": {ID: "test", Name: "Test", Backend: "test"}}
	model.AgentList = []*model.Agent{{ID: "test", Name: "Test", Backend: "test"}}
	defer func() { model.Agents = nil; model.AgentList = nil }()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"default_agent":"nonexistent"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "not found")
}

func TestServeConfig_Patch_DisabledDefaultAgent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.Agents = map[string]*model.Agent{"test": {ID: "test", Name: "Test", Backend: "test", Disabled: true}}
	model.AgentList = []*model.Agent{{ID: "test", Name: "Test", Backend: "test", Disabled: true}}
	defer func() { model.Agents = nil; model.AgentList = nil }()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"default_agent":"test"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "disabled")
}

// --- PATCH needs_restart / cold-vs-hot field classification ---

func TestServeConfig_Patch_HotReloadFields_NoRestartNeeded(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	cfg.Upload.MaxSizeMB = 100
	model.ConfigInstance = cfg

	// Only hot-reload fields — no restart should be needed
	body := `{"chat":{"system_prompt_interval":20},"upload":{"max_size_mb":50}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.False(t, resp["needs_restart"].(bool), "needs_restart should be false when only hot-reload fields are changed")
	changed, ok := resp["changed_cold_fields"].([]any)
	assert.True(t, ok)
	assert.Empty(t, changed, "changed_cold_fields should be empty when only hot-reload fields are changed")

	assert.Equal(t, 20, model.ConfigInstance.Chat.SystemPromptInterval)
	assert.Equal(t, 50, model.ConfigInstance.Upload.MaxSizeMB)
}

func TestServeConfig_Patch_ColdFields_NeedRestart(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.PortForward.Enabled = false
	cfg.RAG.BaseURL = "http://localhost:11434"
	model.ConfigInstance = cfg

	// All patchable fields are now hot-reload — no restart should be needed
	body := `{"port_forward":{"enabled":true},"rag":{"base_url":"http://other:11434"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.False(t, resp["needs_restart"].(bool), "needs_restart should be false when all changed fields are hot-reload")
	changed, ok := resp["changed_cold_fields"].([]any)
	assert.True(t, ok)
	assert.Equal(t, 0, len(changed), "no cold fields should remain")
}

func TestServeConfig_Patch_MixedHotAndColdFields(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	cfg.PortForward.Enabled = false
	model.ConfigInstance = cfg

	// Mix of hot (chat.system_prompt_interval, port_forward.enabled) fields
	// port_forward.enabled is now a hot-reload field (SSH tunnel can be toggled at runtime)
	body := `{"chat":{"system_prompt_interval":20},"port_forward":{"enabled":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.False(t, resp["needs_restart"].(bool), "needs_restart should be false when all changed fields are hot-reload")
	changed, ok := resp["changed_cold_fields"].([]any)
	assert.True(t, ok)
	assert.Equal(t, 0, len(changed), "no cold fields should appear when all are hot-reload")
}

func TestServeConfig_Patch_SessionMaxCount_IsHotField(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Session.MaxCount = 10
	model.ConfigInstance = cfg

	// session.max_count is a hot-reload field — no restart should be needed
	body := `{"session":{"max_count":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.False(t, resp["needs_restart"].(bool), "session.max_count is hot-reloadable, should not need restart")
	changed, ok := resp["changed_cold_fields"].([]any)
	assert.True(t, ok)
	assert.Empty(t, changed)
}

// --- validatePatchValues additional coverage ---

// A rejected usage-meter value must name the field and be translated. The old
// body was a generic `error: "invalid_value"` with an English `message`; the
// frontend API helper surfaces only `error`, so every one of the four fields
// looked identical to the user and said nothing about what was wrong.
func TestServeConfig_Patch_UsageMeterInvalidIsSpecificAndLocalized(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cases := []struct {
		name      string
		body      string
		wantKey   string
		wantField string
	}{
		{
			name:      "period over the cap",
			body:      `{"usage_meter":{"quota":10,"anchor_date":"2026-10-05","period_days":999,"metric":"cost"}}`,
			wantKey:   "UsageMeterPeriodRange",
			wantField: "usage_meter.period_days",
		},
		{
			name:      "negative quota",
			body:      `{"usage_meter":{"quota":-1}}`,
			wantKey:   "UsageMeterQuotaNegative",
			wantField: "usage_meter.quota",
		},
		{
			name:      "negative period",
			body:      `{"usage_meter":{"anchor_date":"2026-10-05","period_days":-1,"metric":"cost"}}`,
			wantKey:   "UsageMeterPeriodRange",
			wantField: "usage_meter.period_days",
		},
		{
			name:      "unknown metric",
			body:      `{"usage_meter":{"quota":10,"anchor_date":"2026-10-05","period_days":30,"metric":"usd"}}`,
			wantKey:   "UsageMeterMetricInvalid",
			wantField: "usage_meter.metric",
		},
		{
			name:      "quota sent as a string",
			body:      `{"usage_meter":{"quota":"5000000"}}`,
			wantKey:   "UsageMeterQuotaNotNumber",
			wantField: "usage_meter.quota",
		},
		{
			name:      "unknown cycle mode",
			body:      `{"usage_meter":{"quota":10,"anchor_date":"2026-10-05","cycle_mode":"weekly","period_days":30,"metric":"cost"}}`,
			wantKey:   "UsageMeterCycleModeInvalid",
			wantField: "usage_meter.cycle_mode",
		},
		{
			name:      "cycle mode sent as a number",
			body:      `{"usage_meter":{"quota":10,"anchor_date":"2026-10-05","cycle_mode":1,"period_days":30,"metric":"cost"}}`,
			wantKey:   "UsageMeterCycleModeInvalid",
			wantField: "usage_meter.cycle_mode",
		},
		{
			name:      "agent scope sent as a string",
			body:      `{"usage_meter":{"agent_ids":"agent-a"}}`,
			wantKey:   "UsageMeterAgentsInvalid",
			wantField: "usage_meter.agent_ids",
		},
		{
			name:      "agent scope with a blank id",
			body:      `{"usage_meter":{"agent_ids":["agent-a"," "]}}`,
			wantKey:   "UsageMeterAgentsInvalid",
			wantField: "usage_meter.agent_ids",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model.ConfigInstance = model.Config{}

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Locale", "en")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)

			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, tc.wantKey, resp["msgKey"],
				"the response must name the specific failing rule, not a generic code")
			assert.NotEqual(t, "invalid_value", resp["error"],
				"a usage-meter failure must not collapse into the generic error code")
			assert.NotEmpty(t, resp["error"], "the localized text goes in `error`")

			detail, ok := resp["detail"].(map[string]any)
			require.True(t, ok, "detail must carry the offending field path")
			assert.Equal(t, tc.wantField, detail["field"])
		})
	}
}

// The localized text is what the panel shows, so it has to differ per field —
// a single shared string would bring back the original "which field?" problem.
func TestServeConfig_Patch_UsageMeterLocalizedTextDiffersByField(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	textFor := func(locale, body string) string {
		model.ConfigInstance = model.Config{}
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Locale", locale)
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return resp["error"].(string)
	}

	zhQuota := textFor("zh", `{"usage_meter":{"quota":-1}}`)
	zhPeriod := textFor("zh", `{"usage_meter":{"quota":10,"anchor_date":"2026-10-05","period_days":999,"metric":"cost"}}`)
	assert.NotEqual(t, zhQuota, zhPeriod, "different fields must not share one message")
	assert.NotContains(t, zhQuota, "{{", "placeholders must be rendered")
	assert.Contains(t, zhPeriod, "366", "the period message must state the actual cap")

	enQuota := textFor("en", `{"usage_meter":{"quota":-1}}`)
	assert.NotEqual(t, enQuota, zhQuota, "the message must follow the request locale")
}

// A user who wants a start time naturally writes "2026-10-05 14:30" (a space,
// as in every log line). That value is rejected, and the copy they get back must
// show the accepted shape WITH a time — otherwise the advice is "use YYYY-MM-DD",
// and following it silently drops the time they were trying to set.
func TestServeConfig_Patch_AnchorRejectionShowsTheTimeForm(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	for _, locale := range []string{"en", "zh"} {
		t.Run(locale, func(t *testing.T) {
			model.ConfigInstance = model.Config{}
			req := httptest.NewRequest(http.MethodPatch, "/api/config",
				strings.NewReader(`{"usage_meter":{"quota":10,"anchor_date":"2026-10-05 14:30","period_days":30,"metric":"cost"}}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Locale", locale)
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			require.Equal(t, http.StatusBadRequest, w.Code)
			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, "UsageMeterAnchorInvalid", resp["msgKey"])

			msg, _ := resp["error"].(string)
			assert.Contains(t, msg, "YYYY-MM-DD", "the date form must still be named")
			assert.Contains(t, msg, "HH:MM",
				"a rejected anchor must show the accepted form that carries a time; got %q", msg)
		})
	}
}

func TestServeConfig_Patch_TTSFormatInvalid(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"tts":{"format":"ogg"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tts.format must be one of")
}

func TestServeConfig_Patch_TTSFormatEmptyAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	// Empty format string is allowed (means "use default")
	body := `{"tts":{"format":""}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestServeConfig_Patch_TTSSpeedTooLow(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"tts":{"speed":0.1}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tts.speed must be between 0.5 and 3.0")
}

func TestServeConfig_Patch_TTSSpeedTooHigh(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"tts":{"speed":5.0}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tts.speed must be between 0.5 and 3.0")
}

func TestServeConfig_Patch_SessionNegativeMaxCount(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"session":{"max_count":-1}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "session.max_count must be non-negative")
}

func TestServeConfig_Patch_UploadNegativeMaxSizeMB(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"upload":{"max_size_mb":-1}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "upload.max_size_mb must be non-negative")
}

func TestServeConfig_Patch_UploadNegativeMaxFiles(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"upload":{"max_files":-1}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "upload.max_files must be non-negative")
}

func TestServeConfig_Patch_ChatNegativeSystemPromptInterval(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"chat":{"system_prompt_interval":-1}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "chat.system_prompt_interval must be non-negative")
}

// --- ServeConfigRestart with a wired restartFunc ---

// TestServeConfigRestart_RunsSynchronously pins the ordering the failure
// reporting depends on: the restart must be attempted BEFORE the response is
// written, so a failure can be turned into a 500 instead of a 200 that lies.
// (TestServeConfigRestart_FailureIsReported is the semantic guard — an async
// implementation would deterministically return 200 there.)
func TestServeConfigRestart_RunsSynchronously(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// The handler calls restartFunc synchronously, so no goroutine can read it
	// concurrently and a plain save/restore is race-free.
	origRestartFunc := restartFunc
	var calledBeforeResponse bool
	restartFunc = func() error {
		calledBeforeResponse = true
		return nil
	}
	defer func() { restartFunc = origRestartFunc }()

	req := httptest.NewRequest(http.MethodPost, "/api/config/restart", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigRestart, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "restarting", resp["status"])

	assert.True(t, calledBeforeResponse,
		"restartFunc must have run before the response was written")
}

// --- validatePatchFields nested forbidden field ---

func TestServeConfig_Patch_ForbiddenNestedField(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Nested field that isn't in the patchable paths — e.g. ssh.host_key
	body := `{"ssh":{"host_key":"secret"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "forbidden_field")
}

// TestServeConfig_Patch_STTProvider covers the full PATCH path for the STT
// engine switch. PatchableConfigPaths and applyConfigPatch are separate lists,
// so a field missing from the allowlist answers forbidden_field even though
// applyConfigPatch would happily accept it — this test exercises the allowlist.
func TestServeConfig_Patch_STTProvider(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// The PATCH validates `summarize.tts_backend` against the global config, and
	// `model.ConfigInstance` is not reset by setupTestEnv: a sibling test that
	// leaves it on "api" would otherwise make this one fail depending on order.
	model.ConfigInstance = model.Config{}

	body := `{"stt":{"provider":"doubao","doubao":{"resource_id":"volc.seedasr.sauc.duration","api_key":"k"}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "doubao", model.ConfigInstance.STT.Provider)
	assert.Equal(t, "volc.seedasr.sauc.duration", model.ConfigInstance.STT.Doubao.ResourceID)
	assert.Equal(t, "k", model.ConfigInstance.STT.Doubao.APIKey)
}

// TestServeConfig_Patch_STTAlibaba covers the Alibaba Cloud fields end to end:
// both must be in PatchableConfigPaths (otherwise the PATCH answers
// forbidden_field) and in applyConfigPatch (otherwise the value is dropped).
func TestServeConfig_Patch_STTAlibaba(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"stt":{"provider":"alibaba","alibaba":{"api_key":"sk-dash","base_url":"https://dashscope-intl.aliyuncs.com","model":"paraformer-realtime-8k-v2"}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "alibaba", model.ConfigInstance.STT.Provider)
	assert.Equal(t, "sk-dash", model.ConfigInstance.STT.Alibaba.APIKey)
	assert.Equal(t, "https://dashscope-intl.aliyuncs.com", model.ConfigInstance.STT.Alibaba.BaseURL)
	assert.Equal(t, "paraformer-realtime-8k-v2", model.ConfigInstance.STT.Alibaba.Model)
}

// TestServeConfig_Patch_STTTencent covers the Tencent Cloud fields end to end:
// every one must be in PatchableConfigPaths (otherwise forbidden_field) and in
// applySTTTencentPatch (otherwise the value is dropped silently).
func TestServeConfig_Patch_STTTencent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"stt":{"provider":"tencent","tencent":{"secret_id":"AKIDtest","secret_key":"sk-test","app_id":"1250000000","model":"16k_zh_dialect","enable_itn":false,"enable_ddc":true,"end_window_size":1200,"streaming":false}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "tencent", model.ConfigInstance.STT.Provider)
	assert.Equal(t, "AKIDtest", model.ConfigInstance.STT.Tencent.SecretID)
	assert.Equal(t, "sk-test", model.ConfigInstance.STT.Tencent.SecretKey)
	assert.Equal(t, "1250000000", model.ConfigInstance.STT.Tencent.AppID)
	assert.Equal(t, "16k_zh_dialect", model.ConfigInstance.STT.Tencent.Model)
	assert.False(t, model.ConfigInstance.STT.Tencent.EnableITN, "an explicit false must survive the PATCH")
	assert.True(t, model.ConfigInstance.STT.Tencent.EnableDDC)
	assert.Equal(t, 1200, model.ConfigInstance.STT.Tencent.EndWindowSize)
	assert.False(t, model.ConfigInstance.STT.Tencent.Streaming, "an explicit false must survive the PATCH")
}

// TestServeConfig_Get_STTTencent proves GET echoes the Tencent section. The
// settings panel reads `stt.tencent.*` from this payload, so a field missing
// from configSTT (or from the struct that fills it) shows up as an empty form
// even though the value is stored — the same trap the other engines have.
func TestServeConfig_Get_STTTencent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.STT.Provider = "tencent"
	model.ConfigInstance.STT.Tencent = model.STTTencentConfig{
		SecretID:      "AKIDtest",
		SecretKey:     "sk-test",
		AppID:         "1250000000",
		Model:         "16k_zh_dialect",
		EnableITN:     true,
		EnableDDC:     true,
		EndWindowSize: 1200,
		Streaming:     true,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		STT struct {
			Provider string `json:"provider"`
			Tencent  struct {
				SecretID      string `json:"secret_id"`
				SecretKey     string `json:"secret_key"`
				AppID         string `json:"app_id"`
				Model         string `json:"model"`
				EnableITN     bool   `json:"enable_itn"`
				EnableDDC     bool   `json:"enable_ddc"`
				EndWindowSize int    `json:"end_window_size"`
				Streaming     bool   `json:"streaming"`
			} `json:"tencent"`
		} `json:"stt"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "tencent", resp.STT.Provider)
	assert.Equal(t, "AKIDtest", resp.STT.Tencent.SecretID)
	assert.Equal(t, "sk-test", resp.STT.Tencent.SecretKey)
	assert.Equal(t, "1250000000", resp.STT.Tencent.AppID)
	assert.Equal(t, "16k_zh_dialect", resp.STT.Tencent.Model)
	assert.True(t, resp.STT.Tencent.EnableITN)
	assert.True(t, resp.STT.Tencent.EnableDDC)
	assert.Equal(t, 1200, resp.STT.Tencent.EndWindowSize)
	assert.True(t, resp.STT.Tencent.Streaming)
}

// TestServeConfig_Patch_STTEnginesAreIndependent is the point of the per-engine
// split: configuring one engine must not overwrite another's saved credentials.
func TestServeConfig_Patch_STTEnginesAreIndependent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	steps := []string{
		`{"stt":{"vllm":{"base_url":"http://whisper.local/v1","api_key":"sk-vllm","model":"large-v3"}}}`,
		`{"stt":{"doubao":{"api_key":"volc-key","resource_id":"volc.bigasr.auc"}}}`,
		`{"stt":{"alibaba":{"api_key":"sk-dash","base_url":"https://dashscope-intl.aliyuncs.com"}}}`,
	}
	for _, body := range steps {
		req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		withAuthCookie(req, model.SessionToken)
		w := callHandler(ServeConfig, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}

	sttCfg := model.ConfigInstance.STT
	assert.Equal(t, "http://whisper.local/v1", sttCfg.VLLM.BaseURL, "vLLM base URL must survive the other engines' saves")
	assert.Equal(t, "sk-vllm", sttCfg.VLLM.APIKey, "vLLM key must survive the other engines' saves")
	assert.Equal(t, "large-v3", sttCfg.VLLM.Model)
	assert.Equal(t, "volc-key", sttCfg.Doubao.APIKey, "Doubao key must survive the Alibaba save")
	assert.Equal(t, "volc.bigasr.auc", sttCfg.Doubao.ResourceID)
	assert.Equal(t, "sk-dash", sttCfg.Alibaba.APIKey)
	assert.Equal(t, "https://dashscope-intl.aliyuncs.com", sttCfg.Alibaba.BaseURL)
}

// TestServeConfig_Patch_STTProviderRejectsUnknown guards the enum: an unknown
// engine must be rejected instead of silently falling back to vLLM.
func TestServeConfig_Patch_STTProviderRejectsUnknown(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := `{"stt":{"provider":"whisper.cpp"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "stt.provider")
	assert.NotEqual(t, "whisper.cpp", model.ConfigInstance.STT.Provider)
}

// --- recent_projects.max_count tests ---
func TestServeConfig_Get_RecentProjects(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.RecentProjects.MaxCount = 15
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)

	// recent_projects section should be present
	assert.Contains(t, resp, "recent_projects")
	rp, ok := resp["recent_projects"].(map[string]any)
	assert.True(t, ok, "recent_projects should be a map")
	assert.Equal(t, float64(15), rp["max_count"])
}

func TestServeConfig_Patch_RecentProjectsMaxCount(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.RecentProjects.MaxCount = 10
	model.ConfigInstance = cfg

	body := `{"recent_projects":{"max_count":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 20, model.ConfigInstance.RecentProjects.MaxCount)
	assert.Equal(t, 20, model.RecentProjectsMaxCount, "global variable should be updated via hot-reload")
}

func TestServeConfig_Patch_RecentProjectsMaxCount_IsHotField(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.RecentProjects.MaxCount = 10
	model.ConfigInstance = cfg

	// recent_projects.max_count is a hot-reload field — no restart should be needed
	body := `{"recent_projects":{"max_count":25}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.False(t, resp["needs_restart"].(bool), "recent_projects.max_count is hot-reloadable, should not need restart")
	changed, ok := resp["changed_cold_fields"].([]any)
	assert.True(t, ok)
	assert.Empty(t, changed)
}

func TestServeConfig_Patch_RecentProjectsMaxCount_ZeroRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.RecentProjects.MaxCount = 10
	model.ConfigInstance = cfg

	// 0 should be rejected (min is 1)
	body := `{"recent_projects":{"max_count":0}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "recent_projects.max_count must be at least 1")
}

func TestServeConfig_Patch_RecentProjectsMaxCount_NegativeRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"recent_projects":{"max_count":-5}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "recent_projects.max_count must be at least 1")
}

// --- mergePatchIntoRaw: new nested map creation ---

func TestMergePatchIntoRaw_NewNestedKey(t *testing.T) {
	raw := map[string]any{
		"existing": "value",
	}

	patch := map[string]any{
		"new_key": map[string]any{
			"sub_key": "sub_value",
		},
	}

	mergePatchIntoRaw(raw, patch)

	assert.Equal(t, "value", raw["existing"])
	newKey, ok := raw["new_key"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "sub_value", newKey["sub_key"])
}

// --- getBuildVersion tests ---

func TestGetBuildVersion_FallbackVCS(t *testing.T) {
	origVersion := version.Version
	version.Version = ""
	defer func() { version.Version = origVersion }()

	v := getBuildVersion()
	assert.NotEmpty(t, v)
}

func TestGetBuildVersion_SetVersion(t *testing.T) {
	origVersion := version.Version
	version.Version = "v1.2.3"
	defer func() { version.Version = origVersion }()

	v := getBuildVersion()
	assert.Equal(t, "v1.2.3", v)
}

// --- serveConfigPatch error paths ---

func TestServeConfigPatch_BodyReadError(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := httptest.NewRequest(http.MethodPatch, "/api/config", errorReader{})
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// errorReader is an io.Reader that always returns an error.
type errorReader struct{}

func (errorReader) Read(_ []byte) (n int, err error) {
	return 0, fmt.Errorf("simulated read error")
}

func TestServeConfigPatch_ApplyConfigPatchError(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	// API key containing *** is now accepted (maskAPIKey removed)
	body := `{"rag":{"api_key":"sk-1***xyz"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestServeConfigPatch_WriteConfigYAMLError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("invalid BinDir path behavior differs on Windows")
	}
	if os.Getuid() == 0 {
		t.Skip("skipping as root: root can create directories in non-existent paths")
	}
	if os.Getuid() == 0 {
		t.Skip("skipping as root: root can create directories in non-existent paths")
	}
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	origDataDir := model.DataDir
	model.DataDir = "/nonexistent/path/that/cannot/be/created"
	defer func() { model.DataDir = origDataDir }()

	body := `{"chat":{"system_prompt_interval":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "write_failed")
}

// --- writeConfigYAML: no existing file ---

func TestServeConfigPatch_NoExistingConfig(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	model.ConfigInstance = cfg
	model.BinDir = t.TempDir()

	body := `{"chat":{"system_prompt_interval":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 20, model.ConfigInstance.Chat.SystemPromptInterval)
}

// TestServeConfigPatch_DropsLegacySTTKeys pins the write-path cleanup: a
// config.yaml that still carries the flat stt.* keys must have them removed, so
// a hand-edit of one cannot look effective while nothing reads it.
func TestServeConfigPatch_DropsLegacySTTKeys(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	configDir := filepath.Join(model.DataDir, "config")
	require.NoError(t, os.MkdirAll(configDir, 0o755))
	configPath := filepath.Join(configDir, "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte(
		"stt:\n  provider: vllm\n  api_key: old-flat-key\n  base_url: http://old/v1\n  streaming: true\n",
	), 0o600))

	model.ConfigInstance = model.Config{}

	body := `{"stt":{"vllm":{"api_key":"new-key"}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	written, err := os.ReadFile(configPath)
	require.NoError(t, err)
	text := string(written)
	for _, legacy := range []string{"old-flat-key", "http://old/v1"} {
		assert.NotContains(t, text, legacy, "the flat stt.* key must be dropped from config.yaml")
	}
	assert.Contains(t, text, "new-key", "the per-engine key must be written")
	assert.Contains(t, text, "vllm:", "the per-engine section must be written")
}

// --- IsRunningUnderSupervisor ---

// INVOCATION_ID alone must NOT imply supervision: a process started from a
// systemd agent shell (e.g. tat_agent) inherits INVOCATION_ID but is not the
// unit's MainPID, so systemd will not restart it. Regression test for the
// upgrade "fake death" bug where this made upgrades wait forever for a
// supervisor restart that never came.
func TestIsRunningUnderSupervisor_InvocationID(t *testing.T) {
	systemdCgroupPath = filepath.Join(testdataDir(), "cgroup-empty") // not inside any .service unit
	systemctlShowFunc = func(string) string { return "" }
	defer func() {
		systemdCgroupPath = "/proc/self/cgroup"
		systemctlShowFunc = systemctlShowMainPID
	}()
	t.Setenv("INVOCATION_ID", "test-invocation-id")
	t.Setenv("container", "")

	assert.False(t, IsRunningUnderSupervisor())
}

// --- ServeConfigPassword: auto-password file ---

func TestServeConfigPassword_WithAutoPasswordFile(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}

	binDir := t.TempDir()
	clawbenchDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(clawbenchDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(clawbenchDir, "auto-password"), []byte("old-auto-password"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(binDir, "config"), 0o755))

	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = binDir
	model.DataDir = clawbenchDir
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "brand-new1",
	})
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusOK, w.Code)

	_, err := os.Stat(filepath.Join(clawbenchDir, "auto-password"))
	assert.True(t, os.IsNotExist(err), "auto-password file should be removed")
}

// --- ServeConfigRestart: nil restartFunc ---

// A server that never wired up the restart function cannot restart. Answering
// 200 "restarting" here was the same lie as the failed-launch case: the client
// would poll and reload onto the unchanged process.
func TestServeConfigRestart_NilRestartFuncWarn(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origRestartFunc := restartFunc
	restartFunc = nil
	defer func() { restartFunc = origRestartFunc }()

	req := httptest.NewRequest(http.MethodPost, "/api/config/restart", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigRestart, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "RestartUnavailable", resp["msgKey"])
}

// --- ServeConfigPassword: RemoteAddr without port ---

func TestServeConfigPassword_RemoteAddrNoPort(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	password := "test-password"
	hash := sha256.Sum256([]byte(password + "clawbench-salt"))
	model.SessionToken = hex.EncodeToString(hash[:])
	model.PasswordIsSHA256 = false
	bcryptHash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	model.PasswordHash = bcryptHash
	model.ConfigInstance = model.Config{}
	model.BinDir = t.TempDir()
	model.DataDir = model.BinDir
	_ = os.MkdirAll(filepath.Join(model.DataDir, "config"), 0o755)

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": password,
		"new_password":     "brand-new1",
	})
	req.RemoteAddr = "192.0.2.1"
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// --- writeConfigYAML: malformed existing config.yaml ---

func TestServeConfigPatch_MalformedExistingConfig(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	model.ConfigInstance = cfg

	binDir := t.TempDir()
	configDir := filepath.Join(binDir, "config")
	require.NoError(t, os.MkdirAll(configDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("{{invalid yaml:::"), 0o644))

	origBinDir := model.BinDir
	model.BinDir = binDir
	defer func() { model.BinDir = origBinDir }()

	body := `{"chat":{"system_prompt_interval":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 20, model.ConfigInstance.Chat.SystemPromptInterval)
}

// --- applyConfigPatch: TTS model, voice, format, speed, max_cache_files ---

func TestServeConfigPatch_TTSModelAndVoice(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.TTS.Engine = "edge"
	model.ConfigInstance = cfg

	body := `{"tts":{"tts_model":"test-model","voice":"test-voice","format":"mp3","speed":1.5,"max_cache_files":200}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "test-model", model.ConfigInstance.TTS.TTSModel)
	assert.Equal(t, "test-voice", model.ConfigInstance.TTS.Voice)
	assert.Equal(t, "mp3", model.ConfigInstance.TTS.Format)
	assert.Equal(t, 1.5, model.ConfigInstance.TTS.Speed)
	assert.Equal(t, 200, model.ConfigInstance.TTS.MaxCacheFiles)
}

// --- applyConfigPatch: port forward, push, terminal, rag ---

func TestServeConfigPatch_PortForward(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"port_forward":{"enabled":true,"port":2222}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.PortForward.Enabled)
	assert.Equal(t, 2222, model.ConfigInstance.PortForward.Port)
}

func TestServeConfigPatch_PortForwardEnabledCannotBeTurnedOff(t *testing.T) {
	// The SSH listener is always on (see ApplyDefaults), so `enabled: false` is
	// accepted for backward compatibility and then ignored. A 400 would break
	// older clients that still send the field; honoring it would let a client
	// put the runtime into a state the loader immediately converges away from.
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"port_forward":{"enabled":false,"port":2222}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.PortForward.Enabled, "enabled must stay pinned true")
	// The rest of the patch still applies — only the pinned field is dropped.
	assert.Equal(t, 2222, model.ConfigInstance.PortForward.Port)
}

func TestServeConfigPatch_TerminalFields(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"terminal":{"enabled":true,"idle_timeout":"15m","max_sessions":5,"buffer_lines":5000}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.Terminal.Enabled)
	assert.Equal(t, "15m", model.ConfigInstance.Terminal.IdleTimeout)
	assert.Equal(t, 5, model.ConfigInstance.Terminal.MaxSessions)
	assert.Equal(t, 5000, model.ConfigInstance.Terminal.BufferLines)
}

func TestServeConfigPatch_RAGFields(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"rag":{"vector_enabled":false,"base_url":"http://localhost:11434","model":"bge-m3","api_key":"valid-full-key","chunk_size":256,"batch_size":25,"search_limit":10,"search_pool_size":100}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.False(t, model.ConfigInstance.RAG.VectorEnabled)
	assert.Equal(t, "http://localhost:11434", model.ConfigInstance.RAG.BaseURL)
	assert.Equal(t, "bge-m3", model.ConfigInstance.RAG.Model)
	assert.Equal(t, "valid-full-key", model.ConfigInstance.RAG.APIKey)
	assert.Equal(t, 256, model.ConfigInstance.RAG.ChunkSize)
	assert.Equal(t, 25, model.ConfigInstance.RAG.BatchSize)
	assert.Equal(t, 10, model.ConfigInstance.RAG.SearchLimit)
	assert.Equal(t, 100, model.ConfigInstance.RAG.SearchPoolSize)
}

// --- serveConfigGet: RAG API key masking ---

func TestServeConfig_Get_RAGAPIKeyMasked(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.RAG.APIKey = "sk-1234567890abcdefghijklmnopqrstuvwxyz"
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)

	rag, _ := resp["rag"].(map[string]any)
	assert.Equal(t, "sk-1234567890abcdefghijklmnopqrstuvwxyz", rag["api_key"])
}

// --- serveConfigGet: the summary row shows the model actually requested ---

// Regression for #786: a provider-bound config with no explicit model still
// summarizes with the provider's default, so the settings row must report that
// model instead of an empty label.
func TestServeConfig_Get_HelperModelEffectiveModel(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	pid := int64(51)
	model.ReplaceProviders([]*model.Provider{{
		ID: 51, Name: "GW", Protocol: model.ProviderProtocolAnthropic,
		BaseURL: "https://gw.example/v1", APIKey: "k", AuthMode: model.ProviderAuthAuto,
		Models: []string{"claude-haiku-4-5", "claude-sonnet-4-5"}, DefaultModel: "claude-sonnet-4-5",
	}})
	t.Cleanup(func() { model.ReplaceProviders(nil) })

	cfg := model.Config{}
	cfg.HelperModel.ProviderID = &pid
	cfg.HelperModel.Model = ""
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	aiSummary, _ := resp["helper_model"].(map[string]any)
	assert.Equal(t, "claude-sonnet-4-5", aiSummary["model"])
}

// --- serveConfigGet: RAG batch_size is exposed to the settings UI ---
func TestServeConfig_Get_RAGBatchSize(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.RAG.BatchSize = 37
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	rag, _ := resp["rag"].(map[string]any)
	assert.Equal(t, float64(37), rag["batch_size"])
}

// --- validatePatchValues: RAG numeric bounds ---

func TestServeConfig_Patch_RAGBatchSizeZeroRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	// batch_size becomes the SQL LIMIT for GetUnindexedMessages: 0 would stop
	// indexing entirely, so it must be rejected rather than silently persisted.
	body := `{"rag":{"batch_size":0}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "rag.batch_size must be at least 1")
}

func TestServeConfig_Patch_RAGBatchSizeNegativeRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	// A negative LIMIT means "no limit" in SQLite — would pull every unindexed
	// message at once.
	body := `{"rag":{"batch_size":-5}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "rag.batch_size must be at least 1")
}

func TestServeConfig_Patch_RAGChunkSizeZeroRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"rag":{"chunk_size":0}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "rag.chunk_size must be at least 1")
}

// --- validatePatchValues: default_agent with nil Agents ---

func TestServeConfig_Patch_DefaultAgentEmptyAgents(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	origAgents := model.Agents
	model.Agents = nil
	defer func() { model.Agents = origAgents }()

	body := `{"default_agent":"anything"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// --- ServeConfigPassword: body read error ---

func TestServeConfigPassword_BodyReadError(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	req := httptest.NewRequest(http.MethodPost, "/api/config/password", errorReader{})
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "192.0.2.1:1234"
	withAuthCookie(req, "sometoken")
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --- writeConfigYAML: backup path ---

func TestServeConfigPatch_WithExistingConfigBackup(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	model.ConfigInstance = cfg

	binDir := t.TempDir()
	configDir := filepath.Join(binDir, "config")
	require.NoError(t, os.MkdirAll(configDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("chat:\n  system_prompt_interval: 5\n"), 0o644))

	origDataDir := model.DataDir
	model.DataDir = binDir
	defer func() { model.DataDir = origDataDir }()

	body := `{"chat":{"system_prompt_interval":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 20, model.ConfigInstance.Chat.SystemPromptInterval)

	_, err := os.Stat(filepath.Join(configDir, "config.yaml.bak"))
	assert.NoError(t, err, "backup file should exist")
}

func TestApplyHotReloadGlobals_TTSVoice_EdgeTTS(t *testing.T) {
	origProvider := GetSpeechProvider()
	defer SetSpeechProvider(origProvider)

	SetSpeechProvider(&speech.EdgeTTSProvider{Voice: "original-voice", Rate: "+0%"})
	model.ConfigInstance.TTS.Voice = "new-voice"
	model.ConfigInstance.TTS.Speed = 0 // don't trigger speed logic

	applyHotReloadGlobals()

	p := GetSpeechProvider().(*speech.EdgeTTSProvider)
	assert.Equal(t, "new-voice", p.Voice)
}

func TestApplyHotReloadGlobals_TTSSpeed_EdgeTTS(t *testing.T) {
	origProvider := GetSpeechProvider()
	defer SetSpeechProvider(origProvider)

	SetSpeechProvider(&speech.EdgeTTSProvider{Rate: "+0%"})
	model.ConfigInstance.TTS.Voice = ""
	model.ConfigInstance.TTS.Speed = 1.5 // 50% faster

	applyHotReloadGlobals()

	p := GetSpeechProvider().(*speech.EdgeTTSProvider)
	assert.Equal(t, "+50%", p.Rate)
}

func TestApplyHotReloadGlobals_TTSSlow_EdgeTTS(t *testing.T) {
	origProvider := GetSpeechProvider()
	defer SetSpeechProvider(origProvider)

	SetSpeechProvider(&speech.EdgeTTSProvider{Rate: "+0%"})
	model.ConfigInstance.TTS.Voice = ""
	model.ConfigInstance.TTS.Speed = 0.5 // 50% slower => -50%

	applyHotReloadGlobals()

	p := GetSpeechProvider().(*speech.EdgeTTSProvider)
	assert.Equal(t, "-50%", p.Rate)
}

// --- SetReconfigureFunc and reconfigureOnHotReload ---

func TestSetReconfigureFunc(t *testing.T) {
	called := false
	SetReconfigureFunc(func() {
		called = true
	})
	defer func() { reconfigureOnHotReload = nil }()

	// Invoke the set function directly
	reconfigureOnHotReload()
	assert.True(t, called, "reconfigureOnHotReload should call the function set by SetReconfigureFunc")
}

func TestReconfigureOnHotReload_CalledDuringPatch(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	reconfigureCalled := false
	SetReconfigureFunc(func() {
		reconfigureCalled = true
	})
	defer func() { reconfigureOnHotReload = nil }()

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	model.ConfigInstance = cfg

	// Patch a hot-reload field — should trigger reconfigureOnHotReload
	body := `{"chat":{"system_prompt_interval":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, reconfigureCalled, "reconfigureOnHotReload should be called when hot-reload fields are patched")
}

func TestReconfigureOnHotReload_NilDoesNotPanic(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Ensure reconfigureOnHotReload is nil (default in tests)
	reconfigureOnHotReload = nil

	cfg := model.Config{}
	cfg.Chat.SystemPromptInterval = 10
	model.ConfigInstance = cfg

	// Patch should succeed without panicking even when reconfigureOnHotReload is nil
	body := `{"chat":{"system_prompt_interval":20}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestServeConfig_Patch_FileSearchDisplayLimit(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"file_search":{"display_limit":50}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 50, model.ConfigInstance.FileSearch.DisplayLimit)
}

func TestServeConfig_Patch_FileSearchDisplayLimitOutOfRange(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"file_search":{"display_limit":5}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "file_search.display_limit must be between 10 and 500")
}

// --- ServeConfigPassword: validation tests ---

func TestServeConfigPassword_Validation_EmptyPassword(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	// Pin the state: the empty current_password is only refused when the live
	// password is a user choice (the auto-generated case accepts it).
	origAuto := model.PasswordIsAutoGenerated
	model.PasswordIsAutoGenerated = false
	defer func() { model.PasswordIsAutoGenerated = origAuto }()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "",
		"new_password":     "brand-new1",
	})
	req.RemoteAddr = "192.0.2.1:1234"
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "empty_password")
}

func TestServeConfigPassword_Validation_TooShort(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "test",
		"new_password":     "short1",
	})
	req.RemoteAddr = "192.0.2.1:1234"
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "password_too_short")
}

func TestServeConfigPassword_Validation_TooLong(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "test",
		"new_password":     strings.Repeat("a", 33) + "1",
	})
	req.RemoteAddr = "192.0.2.1:1234"
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "password_too_long")
}

func TestServeConfigPassword_Validation_NoDigit(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "test",
		"new_password":     "onlylettershere",
	})
	req.RemoteAddr = "192.0.2.1:1234"
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "password_no_letter_digit")
}

func TestServeConfigPassword_Validation_NoLetter(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/config/password", map[string]string{
		"current_password": "test",
		"new_password":     "12345678",
	})
	req.RemoteAddr = "192.0.2.1:1234"
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "password_no_letter_digit")
}

func TestServeConfigPassword_Validation_InvalidJSON(t *testing.T) {
	_, teardown := setupTestEnv(t)
	globalLoginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	defer teardown()

	req := httptest.NewRequest(http.MethodPost, "/api/config/password", strings.NewReader(`{invalid json`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "192.0.2.1:1234"
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfigPassword_Validation_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := httptest.NewRequest(http.MethodGet, "/api/config/password", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigPassword, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// --- maskAPIKey tests (removed) ---
// maskAPIKey was removed — config API now returns full values for password fields.

// --- shellQuote tests ---

func TestShellQuote_NoSpecial(t *testing.T) {
	assert.Equal(t, "'hello'", shellQuote("hello"))
}

func TestShellQuote_WithSingleQuote(t *testing.T) {
	assert.Equal(t, "'it'\\''s'", shellQuote("it's"))
}

func TestShellQuote_Empty(t *testing.T) {
	assert.Equal(t, "''", shellQuote(""))
}

// --- joinArgs tests ---

func TestJoinArgs_Settings(t *testing.T) {
	assert.Equal(t, "'a' 'b' 'c'", joinArgs([]string{"a", "b", "c"}))
}

func TestJoinArgs_SettingsEmpty(t *testing.T) {
	assert.Equal(t, "", joinArgs([]string{}))
}

func TestJoinArgs_SettingsSingleArg(t *testing.T) {
	assert.Equal(t, "'hello'", joinArgs([]string{"hello"}))
}

// --- copyFile tests (indirectly via writeConfigYAML backup) ---

func TestTriggerRestart(t *testing.T) {
	called := false
	origRestartFunc := restartFunc
	restartFunc = func() error { called = true; return nil }
	defer func() { restartFunc = origRestartFunc }()

	TriggerRestart()
	assert.True(t, called, "TriggerRestart should call the configured restartFunc")
}

// TriggerRestart is fire-and-forget: the upgrade path calls it after doing its
// own work and has no user-facing channel, so a failing restart must not panic
// or leak an unhandled error.
func TestTriggerRestart_IgnoresError(t *testing.T) {
	origRestartFunc := restartFunc
	restartFunc = func() error { return errors.New("boom") }
	defer func() { restartFunc = origRestartFunc }()

	assert.NotPanics(t, TriggerRestart)
}

func TestTriggerRestart_NilFunc(t *testing.T) {
	origRestartFunc := restartFunc
	restartFunc = nil
	defer func() { restartFunc = origRestartFunc }()

	// Should not panic when restartFunc is nil
	TriggerRestart()
}

// --- STT config: applyConfigPatch, validation, GET response ---

func TestApplyConfigPatch_STT(t *testing.T) {
	origConfig := model.ConfigInstance
	defer func() { model.ConfigInstance = origConfig }()

	applyConfigPatch(map[string]any{
		"stt": map[string]any{
			"provider":     "doubao",
			"shortcut_key": "Ctrl+M",
			"vllm": map[string]any{
				"base_url": "http://localhost:9000/v1",
				"api_key":  "k",
				"model":    "whisper-small",
				"language": "en",
				"chunk_ms": float64(800),
			},
			"doubao": map[string]any{
				"api_key":     "volc-k",
				"resource_id": "volc.seedasr.sauc.duration",
			},
		},
	})
	cfg2 := model.ConfigInstance
	if cfg2.STT.Provider != "doubao" {
		t.Errorf("STT.Provider = %q, want doubao", cfg2.STT.Provider)
	}
	if cfg2.STT.ShortcutKey != "Ctrl+M" {
		t.Errorf("STT.ShortcutKey = %q, want Ctrl+M", cfg2.STT.ShortcutKey)
	}
	if cfg2.STT.VLLM.BaseURL != "http://localhost:9000/v1" {
		t.Errorf("STT.VLLM.BaseURL = %q, want http://localhost:9000/v1", cfg2.STT.VLLM.BaseURL)
	}
	if cfg2.STT.VLLM.APIKey != "k" {
		t.Errorf("STT.VLLM.APIKey = %q, want k", cfg2.STT.VLLM.APIKey)
	}
	if cfg2.STT.VLLM.Model != "whisper-small" {
		t.Errorf("STT.VLLM.Model = %q, want whisper-small", cfg2.STT.VLLM.Model)
	}
	if cfg2.STT.VLLM.Language != "en" {
		t.Errorf("STT.VLLM.Language = %q, want en", cfg2.STT.VLLM.Language)
	}
	if cfg2.STT.VLLM.ChunkMs != 800 {
		t.Errorf("STT.VLLM.ChunkMs = %d, want 800", cfg2.STT.VLLM.ChunkMs)
	}
	// The Doubao block is written independently of the vLLM block.
	if cfg2.STT.Doubao.APIKey != "volc-k" {
		t.Errorf("STT.Doubao.APIKey = %q, want volc-k", cfg2.STT.Doubao.APIKey)
	}
	if cfg2.STT.Doubao.ResourceID != "volc.seedasr.sauc.duration" {
		t.Errorf("STT.Doubao.ResourceID = %q, want volc.seedasr.sauc.duration", cfg2.STT.Doubao.ResourceID)
	}
	if cfg2.STT.VLLM.APIKey == cfg2.STT.Doubao.APIKey {
		t.Error("vLLM and Doubao keys must be separate fields, got the same value")
	}
}

func TestValidatePatchValues_STTBadURL(t *testing.T) {
	err := validatePatchValues(map[string]any{
		"stt": map[string]any{"vllm": map[string]any{"base_url": "://bad"}},
	})
	if err == nil {
		t.Fatal("expected error for invalid stt.vllm.base_url, got nil")
	}
}

func TestServeConfig_Get_STT(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.STT.Provider = "doubao"
	cfg.STT.ShortcutKey = "Ctrl+M"
	cfg.STT.VLLM.BaseURL = "http://localhost:9000/v1"
	cfg.STT.VLLM.APIKey = "k"
	cfg.STT.VLLM.Model = "whisper-small"
	cfg.STT.VLLM.Language = "en"
	cfg.STT.VLLM.ChunkMs = 800
	cfg.STT.Doubao.APIKey = "volc-k"
	cfg.STT.Doubao.ResourceID = "volc.seedasr.sauc.duration"
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	stt, ok := resp["stt"].(map[string]any)
	require.True(t, ok, "response should contain stt section")
	assert.Equal(t, "doubao", stt["provider"])
	assert.Equal(t, "Ctrl+M", stt["shortcut_key"])

	vllm, ok := stt["vllm"].(map[string]any)
	require.True(t, ok, "response should contain stt.vllm")
	assert.Equal(t, "http://localhost:9000/v1", vllm["base_url"])
	assert.Equal(t, "k", vllm["api_key"])
	assert.Equal(t, "whisper-small", vllm["model"])
	assert.Equal(t, "en", vllm["language"])
	assert.Equal(t, float64(800), vllm["chunk_ms"])
	// The OpenAI-compatible engine has no streaming switch: it cannot decode
	// live PCM, so the key must not come back in the config response.
	assert.NotContains(t, vllm, "streaming")

	doubao, ok := stt["doubao"].(map[string]any)
	require.True(t, ok, "response should contain stt.doubao")
	assert.Equal(t, "volc-k", doubao["api_key"])
	assert.Equal(t, "volc.seedasr.sauc.duration", doubao["resource_id"])

	// The engine sections must not leak into each other.
	assert.NotEqual(t, vllm["api_key"], doubao["api_key"])
}

// --- fonts.dir: config response + PATCH plumbing ---

func TestServeConfig_Get_FontsDir(t *testing.T) {
	origDataDir := model.DataDir
	model.DataDir = filepath.Join("/data", ".clawbench")
	defer func() { model.DataDir = origDataDir }()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	req := newRequest(t, http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	fonts, ok := resp["fonts"].(map[string]any)
	require.True(t, ok, "response should contain fonts section")
	// Unset config → resolved default <DataDir>/fonts is reported.
	assert.Equal(t, filepath.Join(model.DataDir, "fonts"), fonts["dir"])
}

func TestServeConfig_Patch_FontsDir(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	defer func() { model.DataDir = origDataDir }()

	defaultDir := filepath.Join(t.TempDir(), "default", "fonts")
	customDir := filepath.Join(t.TempDir(), "custom", "fonts")

	cfg := model.Config{}
	cfg.Fonts.Dir = defaultDir
	model.ConfigInstance = cfg

	bodyJSON, err := json.Marshal(map[string]any{"fonts": map[string]any{"dir": customDir}})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(bodyJSON)))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, customDir, model.ConfigInstance.Fonts.Dir)

	// fonts.dir is a hot-reload field — no restart needed, no cold fields.
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.False(t, resp["needs_restart"].(bool), "fonts.dir should not require restart")
	changed, ok := resp["changed_cold_fields"].([]any)
	assert.True(t, ok)
	assert.Empty(t, changed)
}

func TestServeConfig_Patch_FontsDirEmptyResetsToDefault(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	defer func() { model.DataDir = origDataDir }()

	cfg := model.Config{}
	cfg.Fonts.Dir = "/custom/fonts"
	model.ConfigInstance = cfg

	body := `{"fonts":{"dir":""}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	// Stored empty — runtime resolution falls back to the default dir.
	assert.Equal(t, "", model.ConfigInstance.Fonts.Dir)
	assert.Equal(t, filepath.Join(model.DataDir, "fonts"), model.ConfigInstance.ResolveFontsDir())
}

func TestServeConfig_Patch_FontsForbiddenNestedKey(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"fonts":{"enabled":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeConfig_Patch_FontsDirRelativeRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Fonts.Dir = "/default/fonts"
	model.ConfigInstance = cfg

	body := `{"fonts":{"dir":"relative/fonts"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	// Patch must not have been applied.
	assert.Equal(t, "/default/fonts", model.ConfigInstance.Fonts.Dir)
}

// --- appearance (custom wallpaper): config response + PATCH plumbing ---

// --- appearance (wallpaper resources): config response + PATCH plumbing ---
//
// The wallpaper *choice* (source / on-off / selected image) is per-device
// browser state, so it is neither exposed nor writable here. Only the shared
// resources the server owns — the gallery list and the Bing cache — round-trip
// through the config endpoint.

func TestServeConfig_Get_AppearanceExposesGalleryAndBing(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Appearance.Local.Items = []model.LocalWallpaperItem{
		{File: "local-1-a.png", Name: "a.png", UploadedAt: 5, Size: 6},
	}
	cfg.Appearance.Bing.File = "bing-20260910.jpg"
	cfg.Appearance.Bing.Copyright = "\u00a9 Someone"
	cfg.Appearance.Bing.Title = "A Title"
	cfg.Appearance.Bing.LastError = "boom"
	model.ConfigInstance = cfg

	req := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	appearance, ok := resp["appearance"].(map[string]any)
	require.True(t, ok, "response should contain appearance section")

	// The per-device choice must not be sent: a client reading these would sync
	// one device's wallpaper onto every other device.
	for _, key := range []string{"wallpaper_mode", "wallpaper_enabled", "active_file", "panel_opacity"} {
		_, present := appearance[key]
		assert.False(t, present, "appearance.%s must not appear in the config response", key)
	}

	local, ok := appearance["local"].(map[string]any)
	require.True(t, ok)
	_, hasSelected := local["selected"]
	assert.False(t, hasSelected, "local.selected is per-device and must not be exposed")
	items, ok := local["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)

	bing, ok := appearance["bing"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "bing-20260910.jpg", bing["file"])
	assert.Equal(t, "A Title", bing["title"])
	assert.Equal(t, "boom", bing["last_error"])
	_, hasBingEnabled := bing["enabled"]
	assert.False(t, hasBingEnabled, "bing.enabled no longer exists: the fetch is unconditional")
}

// TestServeConfig_Patch_WallpaperChoiceRejected guards the move of the wallpaper
// choice to per-device localStorage: the keys were removed from the PATCH
// whitelist, so a client still sending them must be rejected rather than
// silently writing config.yaml.
func TestServeConfig_Patch_WallpaperChoiceRejected(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"wallpaper_enabled", `{"appearance":{"wallpaper_enabled":false}}`},
		{"wallpaper_mode", `{"appearance":{"wallpaper_mode":"bing"}}`},
		{"wallpaper_mode wave", `{"appearance":{"wallpaper_mode":"wave"}}`},
		{"panel_opacity", `{"appearance":{"panel_opacity":0.75}}`},
		{"bing.enabled", `{"appearance":{"bing":{"enabled":true}}}`},
		{"bing.mkt", `{"appearance":{"bing":{"mkt":"en-US"}}}`},
		// Wrong-typed values of the same keys: rejected by the whitelist before
		// type checking even matters.
		{"wallpaper_enabled as object", `{"appearance":{"wallpaper_enabled":{}}}`},
		{"wallpaper_mode as number", `{"appearance":{"wallpaper_mode":123}}`},
		{"bing.mkt as object", `{"appearance":{"bing":{"mkt":{}}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()

			origDataDir := model.DataDir
			model.DataDir = t.TempDir()
			defer func() { model.DataDir = origDataDir }()
			model.ConfigInstance = model.Config{}

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code, "body %s must be rejected", tc.body)
			assert.NoFileExists(t, filepath.Join(model.DataDir, "config", "config.yaml"),
				"a rejected patch must not write config.yaml")
		})
	}
}

func TestServeConfig_Patch_LocalItemsRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	// The gallery list is written only by the upload endpoint, which also stores
	// the file — a PATCH-supplied list would reference nonexistent/arbitrary files.
	body := `{"appearance":{"local":{"items":[{"file":"../../etc/passwd"}]}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, model.ConfigInstance.Appearance.Local.Items)
}

func TestServeConfig_Patch_BingFileRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	// bing.file is server-owned (the fetch worker writes it after storing the
	// image) and must not be settable through PATCH.
	body := `{"appearance":{"bing":{"file":"../../etc/passwd"}}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, model.ConfigInstance.Appearance.Bing.File)
}

// --- port_forward.transport ---
//
// The field is a real server-side switch: PATCH stores what it was given
// (normalized), GET echoes it, and the hot-reload path starts or stops the SSH
// listener accordingly. The retired "both" is still accepted from old clients
// and normalized to "h2".

// A PATCH must store the transport it was given and must not demand a restart:
// switching it starts/stops the SSH listener in place (cmd/server/hotReloadSSH).
func TestServeConfigPatch_PortForwardTransport(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"port_forward":{"transport":"h2"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, model.TransportH2, model.ConfigInstance.PortForward.Transport,
		"the patched transport must be applied")

	// Hot-reload: the change must not demand a restart.
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.False(t, resp["needs_restart"].(bool), "transport is a hot-reload field")

	// GET must echo the stored value.
	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	gw := callHandler(ServeConfig, getReq)
	assert.Equal(t, http.StatusOK, gw.Code)
	assert.Contains(t, gw.Body.String(), `"transport":"h2"`)
}

// The ssh value is the one that confines the tunnel to the SSH listener — it
// must survive the round trip, otherwise the switch could only ever select h2.
func TestServeConfigPatch_PortForwardTransportSSHIsApplied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"port_forward":{"transport":"ssh"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, "ssh is a recognized value")
	assert.Equal(t, model.TransportSSH, model.ConfigInstance.PortForward.Transport,
		"patching ssh must confine the runtime to the SSH listener")

	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	gw := callHandler(ServeConfig, getReq)
	assert.Equal(t, http.StatusOK, gw.Code)
	assert.Contains(t, gw.Body.String(), `"transport":"ssh"`)
}

// Each accepted value must be stored — except the retired "both", which is
// normalized to "h2" (its old meaning was "h2 is available, probe it first").
// Old clients still send it, so rejecting it would break their save.
func TestServeConfigPatch_PortForwardTransportAcceptedValues(t *testing.T) {
	tests := map[string]string{
		model.TransportSSH:  model.TransportSSH,
		model.TransportH2:   model.TransportH2,
		model.TransportBoth: model.TransportH2,
	}
	for sent, want := range tests {
		t.Run(sent, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()

			model.ConfigInstance = model.Config{}

			body := `{"port_forward":{"transport":"` + sent + `"}}`
			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, want, model.ConfigInstance.PortForward.Transport,
				"%q must be accepted and stored as %q", sent, want)
		})
	}
}

// An unknown transport would leave every client probing a transport that does
// not exist, so the PATCH is refused outright rather than stored and converged
// later (convergence is ApplyDefaults' job for hand-edited config.yaml).
func TestServeConfigPatch_PortForwardTransportInvalidRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	before := model.ConfigInstance.PortForward.Transport

	body := `{"port_forward":{"transport":"quic"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "port_forward.transport must be one of: ssh,h2,both")
	assert.Equal(t, before, model.ConfigInstance.PortForward.Transport,
		"a rejected value must not be applied")
}

// The new voice settings are validated at the boundary rather than trusted: an
// unknown sensitivity would make the frontend fall back to "standard" while the
// settings page shows the typo, and a negative pause would arm a timer with a
// negative delay.
func TestServeConfigPatch_STTVoiceSettingsValidated(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "unknown sensitivity",
			body: `{"stt":{"voice_gate_sensitivity":"wild"}}`,
			want: "stt.voice_gate_sensitivity must be one of: conservative,standard,aggressive",
		},
		{
			name: "unknown barge-in mode",
			body: `{"stt":{"barge_in":"sometimes"}}`,
			want: "stt.barge_in must be one of: off,any,keyword",
		},
		{
			name: "negative pause",
			body: `{"stt":{"silence_send_seconds":-1}}`,
			want: "stt.silence_send_seconds must not be negative",
		},
		{
			name: "negative idle exit",
			body: `{"stt":{"idle_exit_seconds":-1}}`,
			want: "stt.idle_exit_seconds must not be negative",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()

			model.ConfigInstance = model.Config{}

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), tt.want)
		})
	}
}

// A valid voice-settings patch must be applied and echoed back, so the settings
// page can round-trip without a reload.
func TestServeConfigPatch_STTVoiceSettingsRoundTrip(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"stt":{"mic_echo_cancel":false,"mic_band_filter":false,"voice_gate":false,` +
		`"voice_gate_sensitivity":"aggressive","trigger_words":"开工,收工",` +
		`"silence_send_seconds":0,"idle_exit_seconds":0,"barge_in":"keyword","barge_in_words":"打住"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.False(t, model.ConfigInstance.STT.MicEchoCancel)
	assert.False(t, model.ConfigInstance.STT.MicBandFilter)
	assert.False(t, model.ConfigInstance.STT.VoiceGate)
	assert.Equal(t, "aggressive", model.ConfigInstance.STT.VoiceGateSensitivity)
	assert.Equal(t, "开工,收工", model.ConfigInstance.STT.TriggerWords)
	assert.Equal(t, 0, model.ConfigInstance.STT.SilenceSendSeconds)
	assert.Equal(t, 0, model.ConfigInstance.STT.IdleExitSeconds)
	assert.Equal(t, "keyword", model.ConfigInstance.STT.BargeIn)
	assert.Equal(t, "打住", model.ConfigInstance.STT.BargeInWords)
}

// A non-string transport (e.g. a number or an object) must be refused, not
// silently ignored: ignoring it would let the value reach config.yaml through
// mergePatchIntoRaw while never reaching the typed config, and the next startup
// would fail to unmarshal.
func TestServeConfigPatch_PortForwardTransportWrongTypeRejected(t *testing.T) {
	tests := []struct{ name, body string }{
		{name: "number", body: `{"port_forward":{"transport":2}}`},
		{name: "boolean", body: `{"port_forward":{"transport":true}}`},
		{name: "null is a type error too", body: `{"port_forward":{"transport":null}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()

			model.ConfigInstance = model.Config{}

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "port_forward.transport must be a string")
		})
	}
}

// Omitting the field must leave the stored value alone — the validator must not
// treat "absent" as "invalid", and an unrelated port_forward PATCH must not
// silently reset the operator's transport choice.
func TestServeConfigPatch_PortForwardTransportAbsentKeepsValue(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.PortForward.Transport = model.TransportSSH
	model.ConfigInstance = cfg

	body := `{"port_forward":{"enabled":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, model.TransportSSH, model.ConfigInstance.PortForward.Transport,
		"an unrelated port_forward PATCH must not reset the transport")
}

// GET /api/config must expose the stored transport (the web client reads it to
// decide whether the h2 panel is reachable) and must not expose host_key.
func TestServeConfigGet_PortForwardExposesTransport(t *testing.T) {
	for _, want := range []string{model.TransportSSH, model.TransportH2} {
		t.Run(want, func(t *testing.T) {
			_, teardown := setupTestEnv(t)
			defer teardown()

			cfg := model.Config{}
			cfg.PortForward.Enabled = true
			cfg.PortForward.Port = 2222
			cfg.PortForward.Transport = want
			cfg.PortForward.HostKey = "/secret/host_key"
			model.ConfigInstance = cfg

			req := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusOK, w.Code)

			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			pf, ok := resp["port_forward"].(map[string]any)
			require.True(t, ok, "port_forward must be present")
			assert.Equal(t, want, pf["transport"], "GET must report the stored transport")
			assert.NotContains(t, pf, "host_key", "host_key must stay server-side")
		})
	}
}

// TestValidatePatchValues_MCPServers pins the save-time checks. The command
// lookup is the important one: "command not found" is the most common MCP
// configuration mistake and the only failure the probe found that can be caught
// before an agent tries (and silently fails) to start the server.
func TestValidatePatchValues_MCPServers(t *testing.T) {
	valid := func(srv map[string]any) map[string]any {
		return map[string]any{"mcp": map[string]any{"servers": []any{srv}}}
	}

	cases := []struct {
		name    string
		patch   map[string]any
		wantErr string
	}{
		{
			name:  "valid stdio with an existing command",
			patch: valid(map[string]any{"name": "ok", "transport": "stdio", "command": "sh"}),
		},
		{
			name:    "stdio command not in PATH",
			patch:   valid(map[string]any{"name": "x", "transport": "stdio", "command": "clawbench-no-such-binary"}),
			wantErr: "not found in PATH",
		},
		{
			name:    "stdio without command",
			patch:   valid(map[string]any{"name": "x", "transport": "stdio"}),
			wantErr: "command is required",
		},
		{
			name:  "valid http",
			patch: valid(map[string]any{"name": "h", "transport": "http", "url": "https://example.com/mcp"}),
		},
		{
			name:    "http with a non-http scheme",
			patch:   valid(map[string]any{"name": "h", "transport": "http", "url": "ftp://example.com/mcp"}),
			wantErr: "must be an http(s) URL",
		},
		{
			name:    "http with a garbage url",
			patch:   valid(map[string]any{"name": "h", "transport": "http", "url": "://bad"}),
			wantErr: "must be an http(s) URL",
		},
		{
			name:    "unknown transport",
			patch:   valid(map[string]any{"name": "x", "transport": "carrier-pigeon", "url": "https://x"}),
			wantErr: "transport must be one of",
		},
		{
			name: "duplicate names",
			patch: map[string]any{"mcp": map[string]any{"servers": []any{
				map[string]any{"name": "dup", "transport": "stdio", "command": "sh"},
				map[string]any{"name": "dup", "transport": "stdio", "command": "sh"},
			}}},
			wantErr: "duplicated",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePatchValues(tc.patch)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

// TestMCPConfigIsHotReload pins that editing the server list does NOT ask the
// user to restart. The whole point of the feature is that it takes effect
// without one (connections compare a policy hash before each turn), so being
// classified as cold would be actively misleading.
func TestMCPConfigIsHotReload(t *testing.T) {
	if !hotReloadFields["mcp.servers"] {
		t.Fatal("mcp.servers must be a hot-reload field")
	}
	if !PatchableConfigPaths["mcp.servers"] {
		t.Fatal("mcp.servers must be patchable")
	}
}

// TestBuildConfigMCP_ReturnsSecretsInPlaintext pins the decision to mirror the
// STT / RAG / TTS api_key behavior: env values are returned as-is so the user
// can verify what is stored. If this ever changes to key-only, the settings page
// needs a matching write-only input.
func TestBuildConfigMCP_ReturnsSecretsInPlaintext(t *testing.T) {
	cfg := model.Config{}
	cfg.MCP.Servers = []model.MCPServer{{
		Name: "s", Transport: model.MCPTransportStdio, Command: "node",
		Env: map[string]string{"API_KEY": "secret-value"},
	}}

	got := buildConfigMCP(cfg)
	if len(got.Servers) != 1 {
		t.Fatalf("expected 1 server, got %d", len(got.Servers))
	}
	if got.Servers[0].Env["API_KEY"] != "secret-value" {
		t.Fatalf("env value must be returned in plaintext, got %q", got.Servers[0].Env["API_KEY"])
	}
}

func TestServeConfig_Patch_UploadRetention(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	model.ConfigInstance = cfg

	body := `{"upload":{"retention_enabled":true,"retention_days":30}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code)
	// The fields are hot-reload: the worker is recreated from the new config,
	// so a restart is not required.
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.False(t, resp["needs_restart"].(bool))

	assert.True(t, model.ConfigInstance.Upload.RetentionEnabled)
	assert.Equal(t, 30, model.ConfigInstance.Upload.RetentionDays)
}

func TestServeConfig_Patch_UploadRetentionRejectsNonPositiveDays(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"upload":{"retention_days":0}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "upload.retention_days must be at least 1")
}

// The GET response must carry the retention fields, or the settings UI would
// render them as unset and overwrite the user's choice on the next save.
func TestServeConfig_Get_ExposesUploadRetention(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	cfg := model.Config{}
	cfg.Upload.RetentionEnabled = true
	cfg.Upload.RetentionDays = 7
	model.ConfigInstance = cfg

	req := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Upload struct {
			RetentionEnabled bool `json:"retention_enabled"`
			RetentionDays    int  `json:"retention_days"`
		} `json:"upload"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.Upload.RetentionEnabled)
	assert.Equal(t, 7, resp.Upload.RetentionDays)
}

// The minutes cap is a user-facing number, so an out-of-range value must be
// rejected with a message naming the range — not clamped silently, which would
// leave the UI showing a number the server never used.
func TestServeConfig_Patch_MeetingMinutesMaxTokensRange(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	for _, tc := range []struct {
		name string
		body string
	}{
		{"below the minimum", `{"meeting":{"minutes_max_tokens":500}}`},
		{"above the maximum", `{"meeting":{"minutes_max_tokens":9000}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model.ConfigInstance = model.Config{}

			req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Locale", "en")
			withAuthCookie(req, model.SessionToken)
			w := callHandler(ServeConfig, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)

			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, "MeetingMinutesMaxTokensRange", resp["msgKey"])
			detail, ok := resp["detail"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "meeting.minutes_max_tokens", detail["field"])
		})
	}
}

// 0 is the "auto" sentinel (follow the summary model's published limit), not an
// out-of-range value: rejecting it would make the recommended setting unusable.
func TestServeConfig_Patch_MeetingMinutesMaxTokensAcceptsAuto(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	req := httptest.NewRequest(http.MethodPatch, "/api/config",
		strings.NewReader(`{"meeting":{"minutes_max_tokens":0}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Locale", "en")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Zero(t, model.ConfigInstance.Meeting.MinutesMaxTokens)
}

func TestServeConfig_Patch_MeetingRejectsUnknownLanguage(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(`{"meeting":{"language":"fr"}}`))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "meeting.language")
}

// GET must carry the meeting section, otherwise the settings rows fall back to
// their defaults forever and a saved value looks like it was ignored.
func TestServeConfig_GetIncludesMeeting(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Meeting = model.MeetingConfig{
		AutoMinutes:      false,
		Proofread:        false,
		Language:         "en",
		FileExcerpts:     false,
		MinutesMaxTokens: 4500,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	meeting, ok := resp["meeting"].(map[string]any)
	require.True(t, ok, "GET /api/config must include the meeting section")
	assert.Equal(t, false, meeting["auto_minutes"])
	assert.Equal(t, false, meeting["proofread"])
	assert.Equal(t, "en", meeting["language"])
	assert.Equal(t, false, meeting["file_excerpts"])
	assert.Equal(t, float64(4500), meeting["minutes_max_tokens"])
}

// The agent-environment toggle must survive a PATCH round trip and be readable
// back through GET. It is off by default, so the switch has to be able to turn
// it on (and off again) without a restart.
func TestServeConfig_Patch_ShellEnvInherit(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}
	if model.ConfigInstance.ShellEnv.Inherit {
		t.Fatal("shell_env.inherit must default to false")
	}

	body := `{"shell_env":{"inherit":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, model.ConfigInstance.ShellEnv.Inherit,
		"shell_env.inherit must be applied to ConfigInstance")
	// Hot-reload field: the setting is read at spawn time, so no restart dialog.
	assert.NotContains(t, w.Body.String(), "shell_env.inherit")

	getReq := httptest.NewRequest(http.MethodGet, "/api/config", http.NoBody)
	withAuthCookie(getReq, model.SessionToken)
	getResp := callHandler(ServeConfig, getReq)
	assert.Equal(t, http.StatusOK, getResp.Code)
	assert.Contains(t, getResp.Body.String(), `"shell_env":{"inherit":true}`)
}

// --- ServeConfigRestart: managed by the desktop shell ---

// Restarting a managed server either orphans the shell (the child exits and
// nothing brings it back) or hands the port to a sentinel the shell does not
// own. Refuse, and say why, instead of pretending a restart is coming.
func TestServeConfigRestart_RefusedWhenManaged(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origManaged := model.ManagedByEmbedder
	model.ManagedByEmbedder = true
	defer func() { model.ManagedByEmbedder = origManaged }()

	origRestartFunc := restartFunc
	called := false
	restartFunc = func() error {
		called = true
		return nil
	}
	defer func() { restartFunc = origRestartFunc }()

	req := httptest.NewRequest(http.MethodPost, "/api/config/restart", http.NoBody)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfigRestart, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.False(t, called, "the restart function must not run on a managed server")

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "ManagedByEmbedder", resp["msgKey"])
}

// TestServeConfig_Patch_WebDAVRoundTrip covers every WebDAV field except the
// switch: they land in ConfigInstance and are reported as HOT.
//
// Reported as hot because the endpoint reads them per request (see `current()`
// in internal/plugin/webdav). Telling the user to restart there would be wrong
// twice over: nothing about the running process caches them, and a mounted
// drive would drop for no reason.
//
// The switch is covered separately by the feature-switch derivation, so this
// patch deliberately leaves `enabled` out. The assertions check BOTH halves:
// the values really land, and no cold field is reported.
func TestServeConfig_Patch_WebDAVRoundTrip(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// 根目录必须是平台意义上的绝对路径：Windows 上 "/srv/old" 不算绝对路径，
	// 校验会（正确地）拒掉它。
	oldRoot := t.TempDir()
	newRoot := t.TempDir()
	model.ConfigInstance = model.Config{
		WebDAV: model.WebDAVConfig{Enabled: true, Root: oldRoot, Username: "u", Password: "p", ReadOnly: true},
	}

	body := `{"webdav":{"root":` + strconv.Quote(newRoot) + `,"password":"davpass","read_only":false,"hide":["private"]}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, newRoot, model.ConfigInstance.WebDAV.Root)
	assert.Equal(t, model.DefaultWebDAVUsername, model.ConfigInstance.WebDAV.Username,
		"the username is fixed regardless of what the file said")
	assert.Equal(t, "davpass", model.ConfigInstance.WebDAV.Password)
	assert.False(t, model.ConfigInstance.WebDAV.ReadOnly, "read_only must reach ConfigInstance")
	assert.Equal(t, []string{"private"}, model.ConfigInstance.WebDAV.Hide)

	var patchResp struct {
		NeedsRestart      bool     `json:"needs_restart"`
		ChangedColdFields []string `json:"changed_cold_fields"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patchResp))
	assert.False(t, patchResp.NeedsRestart,
		"every webdav field is read per request; a restart prompt would be wrong")
	assert.Empty(t, patchResp.ChangedColdFields)
}

// ---------- WebDAV 自动生成密码的落盘 ----------

// 自动生成的密码必须进到将被写盘的那份 patch 里。
//
// 这条对应的是一次实测抓到的真 bug：applyWebDAV 生成密码后，值只存在
// ConfigInstance，而 writeConfigYAML 只合并 patch 里出现过的键——密码没落盘，
// 服务一重启就换一个，用户已经填进访达的挂载点会毫无征兆地开始 401。
func TestMergeGeneratedWebDAVPassword_ReachesTheWrite(t *testing.T) {
	patch := map[string]any{"webdav": map[string]any{"enabled": true}}
	dav := model.WebDAVConfig{
		Enabled:      true,
		Username:     model.DefaultWebDAVUsername,
		Password:     "generated-value",
		PasswordAuto: true,
	}

	writePatch := mergeGeneratedWebDAVPassword(patch, dav)
	davMap, ok := writePatch["webdav"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "generated-value", davMap["password"], "generated password must reach the YAML write")
	assert.Equal(t, true, davMap["password_auto"])
	// 用户名不写进文件：它是固定的，读的时候统一填，留副本只会和代码漂移。
	_, hasUsername := davMap["username"]
	assert.False(t, hasUsername, "the fixed username must not be written to config.yaml")

	// 调用方的 patch 不能被就地改写：它还要用于热更新与 changedFields 判定。
	_, originalHasPassword := patch["webdav"].(map[string]any)["password"]
	assert.False(t, originalHasPassword, "the caller's patch must not be mutated")
}

// 用户自己给了密码时，不该再补一个生成值盖掉它。
func TestMergeGeneratedWebDAVPassword_SkipsUserPassword(t *testing.T) {
	patch := map[string]any{"webdav": map[string]any{"enabled": true, "password": "mine"}}
	dav := model.WebDAVConfig{Enabled: true, Username: "u", Password: "mine"}

	writePatch := mergeGeneratedWebDAVPassword(patch, dav)
	assert.Equal(t, "mine", writePatch["webdav"].(map[string]any)["password"])
}

// 设置页留空保存 = "重新生成一个"：patch 里的空密码不能挡住刚生成的值。
//
// 空密码不可能是有效凭据（认证对它一律拒绝），所以它只能表示"给我生成一个"。
func TestMergeGeneratedWebDAVPassword_EmptyMeansGenerate(t *testing.T) {
	patch := map[string]any{"webdav": map[string]any{"password": ""}}
	dav := model.WebDAVConfig{
		Enabled:      true,
		Username:     model.DefaultWebDAVUsername,
		Password:     "freshly-generated",
		PasswordAuto: true,
	}

	writePatch := mergeGeneratedWebDAVPassword(patch, dav)
	davMap := writePatch["webdav"].(map[string]any)
	assert.Equal(t, "freshly-generated", davMap["password"],
		"an empty password in the patch must not erase the generated one")
	assert.Equal(t, true, davMap["password_auto"])
}

// 用户设了自己的密码之后，password_auto 必须跟着落盘为 false。
//
// 否则文件里留着上一次的 true，下次启动读回来会把用户自己的密码当成"服务器
// 生成的"明文显示在设置页——正是这个标记要避免的事。（第二个实测 bug。）
func TestMergeWebDAVAutoFlag_ClearsAfterUserPassword(t *testing.T) {
	patch := map[string]any{"webdav": map[string]any{"password": "mine"}}
	dav := model.WebDAVConfig{Password: "mine", PasswordAuto: false}

	writePatch := mergeWebDAVAutoFlag(patch, dav)
	assert.Equal(t, false, writePatch["webdav"].(map[string]any)["password_auto"])
}

// 没碰 webdav 段的 patch 不该被塞进 webdav 键：那会让一次无关的保存出现在
// changedFields 里。
func TestMergeWebDAVAutoFlag_LeavesUnrelatedPatchAlone(t *testing.T) {
	patch := map[string]any{"mail": map[string]any{"notify": false}}
	dav := model.WebDAVConfig{Password: "mine", PasswordAuto: true}

	writePatch := mergeWebDAVAutoFlag(patch, dav)
	_, has := writePatch["webdav"]
	assert.False(t, has)
}
