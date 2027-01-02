//nolint:govet // shadowed err is standard Go pattern in sequential blocks
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"clawbench/internal/store"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"

	"clawbench/internal/ai"
	// Registers every backend sub-package for its init() side effect.
	// Generated: add a backend by creating its directory, then
	// go generate ./internal/ai/backends/all
	"clawbench/internal/agentstore"
	_ "clawbench/internal/ai/backends/all"
	"clawbench/internal/apphost"
	"clawbench/internal/bootmigrate"
	"clawbench/internal/browserproxy"
	"clawbench/internal/cardreq"
	"clawbench/internal/cfgmigrate"
	"clawbench/internal/cfgwrite"
	"clawbench/internal/cli"
	"clawbench/internal/confirm"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/filewatch"
	"clawbench/internal/frontend"
	"clawbench/internal/handler"
	"clawbench/internal/kb"
	lanscanbroker "clawbench/internal/lanscan/broker"
	"clawbench/internal/liveturn"
	"clawbench/internal/mcp"
	"clawbench/internal/mcpserver"
	"clawbench/internal/metricspusher"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/permguard"
	"clawbench/internal/platform"
	pluginall "clawbench/internal/plugin/all"
	plugbrowser "clawbench/internal/plugin/browser"
	pluginconfig "clawbench/internal/plugin/config"
	pluglive "clawbench/internal/plugin/live"
	plugtodo "clawbench/internal/plugin/todo"
	plugworkflow "clawbench/internal/plugin/workflow"
	"clawbench/internal/plugins"
	"clawbench/internal/portregistry"
	"clawbench/internal/push/common"
	"clawbench/internal/push/dingtalk"
	"clawbench/internal/push/feishu"
	"clawbench/internal/push/webhook"
	"clawbench/internal/push/wechat"
	"clawbench/internal/rag"
	"clawbench/internal/secretrequest"
	"clawbench/internal/selfimprove"
	"clawbench/internal/service"
	"clawbench/internal/skill"
	"clawbench/internal/speech"
	"clawbench/internal/ssh"
	"clawbench/internal/startup"
	"clawbench/internal/stt"
	"clawbench/internal/summarize"
	"clawbench/internal/upgrade"
	"clawbench/internal/uploadcleanup"
	"clawbench/internal/version"
	"clawbench/internal/wallpaper"
	"clawbench/internal/ws"
)

const (
	summarizeBackendAPI    = "api"
	summarizeBackendSimple = "simple"
	summarizeBackendAuto   = "auto"

	// strOpenAI is the TTS engine key for the OpenAI-compatible
	// /v1/audio/speech provider. Shared by the startup switch and the
	// hot-reload factory so the two cannot drift.
	strOpenAI = "openai"

	// URL schemes. Kept as a pair so the `scheme` value and every comparison
	// against it stay in sync.
	schemeHTTP  = "http"
	schemeHTTPS = "https"

	// instanceLockWait is how long a starting process waits for the outgoing
	// one to release the data directory.
	//
	// It must cover the outgoing process's FULL shutdown, not just the port:
	// the lock is held until the process exits, while the port is released at
	// the start of the drain. A replacement therefore waits on this lock, not
	// on the port — which is why 10s was not enough on 2026-11-11: ten open
	// terminals took 30s to close (3s SIGTERM grace each, serially), the new
	// process gave up after 10s and exited, and the service stayed down with
	// nobody left to start it. Terminal sessions now close concurrently
	// (internal/terminal/manager.go), so the drain is ~3s, but a stuck session
	// still costs its full 4s SIGTERM+SIGKILL budget and the process has final
	// writes after that. 30s keeps a real second instance from hanging around
	// while leaving generous headroom over the worst observed drain.
	instanceLockWait = 30 * time.Second
)

// dingtalkDBAdapter bridges the dingtalk package's DB interface to service package
// functions, avoiding import cycles between service → dingtalk → service.
type dingtalkDBAdapter struct{}

func (dingtalkDBAdapter) MergeConfigSubscribers(users []string) {
	service.MergeDingTalkConfigSubscribers(users)
}

func (dingtalkDBAdapter) GetSubscribers() ([]common.SubscriberInfo, error) {
	subs, err := service.GetDingTalkSubscribers()
	if err != nil {
		return nil, err
	}
	result := make([]common.SubscriberInfo, len(subs))
	for i, s := range subs {
		result[i] = common.SubscriberInfo{
			UserID:         s.UserID,
			ConversationID: s.ConversationID,
			UserName:       s.UserName,
			Source:         s.Source,
		}
	}
	return result, nil
}

func (dingtalkDBAdapter) UpsertSubscriber(userID, conversationID, userName, source string) error {
	return service.UpsertDingTalkSubscriber(userID, conversationID, userName, source)
}

func (dingtalkDBAdapter) DeleteSubscriber(userID string) error {
	return service.DeleteDingTalkSubscriber(userID)
}

func (dingtalkDBAdapter) GetLastSessionID(userID string) (string, error) {
	return service.GetDingTalkLastSessionID(userID)
}

func (dingtalkDBAdapter) SetLastSessionID(userID, sessionID string) error {
	return service.SetDingTalkLastSessionID(userID, sessionID)
}

// dingtalkSessionMessenger bridges the dingtalk package's SessionMessenger interface
// to service package functions, avoiding import cycles (service → dingtalk → service).
// pushModelOptions returns the models a session's agent offers for the IM
// "/model" command. What the running agent reported wins; the stored agent
// record is the fallback, because a session that never started has no live
// capability entry yet.
func pushModelOptions(sessionID string) ([]common.ModelOption, string, error) {
	info, err := service.GetSessionInfoForPush(sessionID)
	if err != nil {
		return nil, "", err
	}
	var models []model.AgentModel
	if live := ai.GetAgentCapabilityRegistry().Get(info.AgentID); live != nil {
		models = live.AvailableModels
	}
	if len(models) == 0 {
		if a := agentForPush(info.AgentID); a != nil {
			models = a.Models
		}
	}
	current := service.GetSessionModel(sessionID)
	out := make([]common.ModelOption, 0, len(models))
	for _, m := range models {
		label := m.Name
		if label == "" {
			label = m.ID
		}
		out = append(out, common.ModelOption{ID: m.ID, Label: label})
	}
	if len(out) == 0 {
		// The agent never reported a model list (the built-in agent does not:
		// its models belong to the provider). Fall back to exactly what the web
		// picker offers, so "/model" cannot claim there is nothing to pick on a
		// session whose model is plainly set, and so the two agree on the ids.
		if a := agentForPush(info.AgentID); a != nil {
			for _, m := range a.ProviderPickerModels() {
				label := m.Name
				if label == "" {
					label = m.ID
				}
				out = append(out, common.ModelOption{ID: m.ID, Label: label})
			}
		}
	}
	return out, current, nil
}

// setPushModel applies a model the same way the web picker does: push it to
// the live agent first so a hard rejection reaches the user, then persist the
// choice so the next prompt re-applies it. A busy or unstarted agent defers,
// which is still the outcome the user asked for.
func setPushModel(sessionID, modelID string) error {
	if conn := ai.GetACPConnManager().GetConn(sessionID); conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if err := conn.ApplyModel(ctx, modelID); err != nil && !ai.IsModelSwitchRetryable(err) {
			return err
		}
	}
	return service.UpdateSessionModel(sessionID, modelID)
}

// agentForPush resolves one agent record for the push bridges. nil when unknown.
func agentForPush(agentID string) *model.Agent {
	if agentID == "" {
		return nil
	}
	agents, err := agentstore.LoadAgentsFromDB()
	if err != nil {
		return nil
	}
	for _, a := range agents {
		if a.ID == agentID {
			return a
		}
	}
	return nil
}

// pushSessionInfo converts one service-level session row to the push
// package's view. Shared by the three channel messengers so the field mapping
// cannot drift between channels.
func pushSessionInfo(s service.DingTalkSessionInfo) common.SessionInfo {
	return common.SessionInfo{
		ID:          s.ID,
		Title:       s.Title,
		ProjectPath: s.ProjectPath,
		Backend:     s.Backend,
		AgentID:     s.AgentID,
		Model:       s.Model,
	}
}

// pushSessionInfos converts a session list, preserving nil for an empty list.
func pushSessionInfos(sessions []service.DingTalkSessionInfo) []common.SessionInfo {
	result := make([]common.SessionInfo, len(sessions))
	for i, s := range sessions {
		result[i] = pushSessionInfo(s)
	}
	return result
}

// pushSessionInfoFor returns the push view of one session, or the underlying
// error when the session does not exist.
func pushSessionInfoFor(sessionID string) (common.SessionInfo, error) {
	info, err := service.GetSessionInfoForPush(sessionID)
	if err != nil {
		return common.SessionInfo{}, err
	}
	return pushSessionInfo(info), nil
}

// listRecentSessionsForPush adapts service.ListRecentSessions to the push view.
func listRecentSessionsForPush(limit int) ([]common.SessionInfo, error) {
	sessions, err := service.ListRecentSessions(limit)
	if err != nil {
		return nil, err
	}
	return pushSessionInfos(sessions), nil
}

// findSessionsByPrefixForPush adapts the session search to the push view.
func findSessionsByPrefixForPush(prefix string, runningOnly bool) ([]common.SessionInfo, error) {
	var sessions []service.DingTalkSessionInfo
	var err error
	if runningOnly {
		sessions, err = service.FindRunningSessionsByPrefix(prefix)
	} else {
		sessions, err = service.FindSessionsByPrefix(prefix)
	}
	if err != nil {
		return nil, err
	}
	return pushSessionInfos(sessions), nil
}

type dingtalkSessionMessenger struct{}

func (dingtalkSessionMessenger) FindSessionsByPrefix(prefix string, runningOnly bool) ([]common.SessionInfo, error) {
	return findSessionsByPrefixForPush(prefix, runningOnly)
}

func (dingtalkSessionMessenger) ListRecentSessions(limit int) ([]common.SessionInfo, error) {
	return listRecentSessionsForPush(limit)
}

func (dingtalkSessionMessenger) IsSessionRunning(sessionID string) bool {
	return service.IsSessionRunning(sessionID)
}

func (dingtalkSessionMessenger) GetSessionInfo(sessionID string) (common.SessionInfo, error) {
	return pushSessionInfoFor(sessionID)
}

func (dingtalkSessionMessenger) SendMessageToSession(sessionID, message string, files []model.FileEntry) error {
	return service.SendMessageToSessionFromDingTalk(sessionID, message, files)
}

func (dingtalkSessionMessenger) LastAssistantReply(sessionID string) (string, bool, error) {
	return service.GetLastAssistantReply(sessionID)
}

func (dingtalkSessionMessenger) StopAndClearSession(sessionID string) (bool, int, error) {
	return service.StopAndClearSession(sessionID)
}

func (dingtalkSessionMessenger) ListProjects() ([]common.ProjectRef, error) {
	return listProjectsForPush()
}

func (dingtalkSessionMessenger) CreateSessionInProject(projectPath string) (string, string, error) {
	return service.CreatePushSession(projectPath)
}

func (m dingtalkSessionMessenger) ListSessionModels(sessionID string) ([]common.ModelOption, string, error) {
	return pushModelOptions(sessionID)
}

func (m dingtalkSessionMessenger) SetSessionModel(sessionID, modelID string) error {
	return setPushModel(sessionID, modelID)
}

// feishuDBAdapter bridges the feishu package's DB interface to service package
// functions, avoiding import cycles between service → feishu → service.
type feishuDBAdapter struct{}

func (feishuDBAdapter) MergeConfigSubscribers(users []string) {
	service.MergeFeishuConfigSubscribers(users)
}

func (feishuDBAdapter) GetSubscribers() ([]common.SubscriberInfo, error) {
	subs, err := service.GetFeishuSubscribers()
	if err != nil {
		return nil, err
	}
	result := make([]common.SubscriberInfo, len(subs))
	for i, s := range subs {
		result[i] = common.SubscriberInfo{
			UserID:         s.UserID,
			ConversationID: s.ChatID,
			UserName:       s.UserName,
			Source:         s.Source,
		}
	}
	return result, nil
}

func (feishuDBAdapter) UpsertSubscriber(userID, conversationID, userName, source string) error {
	return service.UpsertFeishuSubscriber(userID, conversationID, userName, source)
}

func (feishuDBAdapter) DeleteSubscriber(userID string) error {
	return service.DeleteFeishuSubscriber(userID)
}

func (feishuDBAdapter) GetLastSessionID(userID string) (string, error) {
	return service.GetFeishuLastSessionID(userID)
}

func (feishuDBAdapter) SetLastSessionID(userID, sessionID string) error {
	return service.SetFeishuLastSessionID(userID, sessionID)
}

// feishuSessionMessenger bridges the feishu package's SessionMessenger interface
// to service package functions, avoiding import cycles.
type feishuSessionMessenger struct{}

func (feishuSessionMessenger) FindSessionsByPrefix(prefix string, runningOnly bool) ([]common.SessionInfo, error) {
	return findSessionsByPrefixForPush(prefix, runningOnly)
}

func (feishuSessionMessenger) ListRecentSessions(limit int) ([]common.SessionInfo, error) {
	return listRecentSessionsForPush(limit)
}

func (feishuSessionMessenger) IsSessionRunning(sessionID string) bool {
	return service.IsSessionRunning(sessionID)
}

func (feishuSessionMessenger) GetSessionInfo(sessionID string) (common.SessionInfo, error) {
	return pushSessionInfoFor(sessionID)
}

func (feishuSessionMessenger) SendMessageToSession(sessionID, message string, files []model.FileEntry) error {
	return service.SendMessageToSessionFromFeishu(sessionID, message, files)
}

func (feishuSessionMessenger) LastAssistantReply(sessionID string) (string, bool, error) {
	return service.GetLastAssistantReply(sessionID)
}

func (feishuSessionMessenger) StopAndClearSession(sessionID string) (bool, int, error) {
	return service.StopAndClearSession(sessionID)
}

func (feishuSessionMessenger) ListProjects() ([]common.ProjectRef, error) {
	return listProjectsForPush()
}

func (feishuSessionMessenger) CreateSessionInProject(projectPath string) (string, string, error) {
	return service.CreatePushSession(projectPath)
}

func (m feishuSessionMessenger) ListSessionModels(sessionID string) ([]common.ModelOption, string, error) {
	return pushModelOptions(sessionID)
}

func (m feishuSessionMessenger) SetSessionModel(sessionID, modelID string) error {
	return setPushModel(sessionID, modelID)
}

// listProjectsForPush adapts the service-level project list to the push
// package's type. Shared by both IM backends so their /new lists cannot drift.
func listProjectsForPush() ([]common.ProjectRef, error) {
	refs, err := service.ListProjectsForPush()
	if err != nil {
		return nil, err
	}
	out := make([]common.ProjectRef, len(refs))
	for i, r := range refs {
		out[i] = common.ProjectRef{
			Index:  r.Index,
			Path:   r.Path,
			Exists: r.Exists,
		}
	}
	return out, nil
}

// wechatDBAdapter bridges the wechat package's DB interface to service package
// functions, avoiding import cycles between service → wechat → service.
type wechatDBAdapter struct{}

// MergeConfigSubscribers is a no-op: WeChat has no static subscriber list. A
// push needs a context_token, which only an inbound message can mint, so a
// config-provided user list would be a dead field (see model.WeChatConfig).
func (wechatDBAdapter) MergeConfigSubscribers([]string) {}

func (wechatDBAdapter) GetSubscribers() ([]common.SubscriberInfo, error) {
	subs, err := service.GetWeChatSubscribers()
	if err != nil {
		return nil, err
	}
	result := make([]common.SubscriberInfo, len(subs))
	for i, s := range subs {
		result[i] = common.SubscriberInfo{
			UserID:       s.UserID,
			UserName:     s.UserName,
			Source:       s.Source,
			ContextToken: s.ContextToken,
		}
	}
	return result, nil
}

func (wechatDBAdapter) UpsertSubscriber(userID, conversationID, userName, source string) error {
	return service.UpsertWeChatSubscriber(userID, conversationID, userName, source)
}

func (wechatDBAdapter) DeleteSubscriber(userID string) error {
	return service.DeleteWeChatSubscriber(userID)
}

func (wechatDBAdapter) GetLastSessionID(userID string) (string, error) {
	return service.GetWeChatLastSessionID(userID)
}

func (wechatDBAdapter) SetLastSessionID(userID, sessionID string) error {
	return service.SetWeChatLastSessionID(userID, sessionID)
}

// SetContextToken persists the reply token from an inbound message. This is the
// WeChat-only write on top of common.PushDB; without it every restart would
// disable outbound push until each user messaged the bot again.
func (wechatDBAdapter) SetContextToken(userID, token string) error {
	return service.SetWeChatContextToken(userID, token)
}

// wechatSessionMessenger bridges the wechat package's SessionMessenger interface
// to service package functions, avoiding import cycles.
type wechatSessionMessenger struct{}

func (wechatSessionMessenger) FindSessionsByPrefix(prefix string, runningOnly bool) ([]common.SessionInfo, error) {
	return findSessionsByPrefixForPush(prefix, runningOnly)
}

func (wechatSessionMessenger) ListRecentSessions(limit int) ([]common.SessionInfo, error) {
	return listRecentSessionsForPush(limit)
}

func (wechatSessionMessenger) IsSessionRunning(sessionID string) bool {
	return service.IsSessionRunning(sessionID)
}

func (wechatSessionMessenger) GetSessionInfo(sessionID string) (common.SessionInfo, error) {
	return pushSessionInfoFor(sessionID)
}

func (wechatSessionMessenger) SendMessageToSession(sessionID, message string, files []model.FileEntry) error {
	return service.SendMessageToSessionFromWeChat(sessionID, message, files)
}

func (wechatSessionMessenger) LastAssistantReply(sessionID string) (string, bool, error) {
	return service.GetLastAssistantReply(sessionID)
}

func (wechatSessionMessenger) StopAndClearSession(sessionID string) (bool, int, error) {
	return service.StopAndClearSession(sessionID)
}

func (wechatSessionMessenger) ListProjects() ([]common.ProjectRef, error) {
	return listProjectsForPush()
}

func (wechatSessionMessenger) CreateSessionInProject(projectPath string) (string, string, error) {
	return service.CreatePushSession(projectPath)
}

func (m wechatSessionMessenger) ListSessionModels(sessionID string) ([]common.ModelOption, string, error) {
	return pushModelOptions(sessionID)
}

func (m wechatSessionMessenger) SetSessionModel(sessionID, modelID string) error {
	return setPushModel(sessionID, modelID)
}

// wechatLoginAdapter adapts wechat.LoginService to the handler's view types,
// keeping internal/handler free of any internal/push import.
type wechatLoginAdapter struct {
	svc *wechat.LoginService
}

func (a wechatLoginAdapter) Start(ctx context.Context) handler.WeChatLoginView {
	return toWeChatLoginView(a.svc.Start(ctx))
}

func (a wechatLoginAdapter) Poll(id string) (handler.WeChatLoginView, bool) {
	snap, ok := a.svc.Poll(id)
	if !ok {
		return handler.WeChatLoginView{}, false
	}
	return toWeChatLoginView(snap), true
}

func (a wechatLoginAdapter) Cancel(id string) { a.svc.Cancel(id) }

func toWeChatLoginView(s wechat.LoginSnapshot) handler.WeChatLoginView {
	return handler.WeChatLoginView{
		LoginID:    s.ID,
		State:      string(s.State),
		QRURL:      s.QRURL,
		QRSeq:      s.QRSeq,
		Refresh:    s.Refresh,
		RefreshMax: s.RefreshMax,
		BotID:      s.BotID,
		Message:    s.Message,
		Error:      s.Error,
		ExpiresAt:  s.ExpiresAt.UnixMilli(),
	}
}

// dingTalkSetupAdapter bridges the DingTalk QR registration engine (push
// package) to the handler-local view type. The handler package cannot import
// internal/push/* without an import cycle, so the conversion lives here.
type dingTalkSetupAdapter struct {
	setup *dingtalk.Setup
}

func (a dingTalkSetupAdapter) Start(ctx context.Context) handler.DingTalkLoginView {
	return toDingTalkLoginView(a.setup.Begin(ctx))
}

func (a dingTalkSetupAdapter) Poll(id string) (handler.DingTalkLoginView, bool) {
	v, ok := a.setup.Poll(id)
	if !ok {
		return handler.DingTalkLoginView{}, false
	}
	return toDingTalkLoginView(v), true
}

func (a dingTalkSetupAdapter) Cancel(id string) { a.setup.Cancel(id) }

func toDingTalkLoginView(s dingtalk.SetupView) handler.DingTalkLoginView {
	return handler.DingTalkLoginView{
		LoginID:        s.LoginID,
		State:          s.State,
		QRURL:          s.QRURL,
		Stage:          s.Stage,
		Message:        s.Message,
		Error:          s.Error,
		ExpiresAt:      s.ExpiresAt,
		PollIntervalMs: s.PollIntervalMs,
	}
}

// feishuSetupAdapter bridges the Feishu QR registration engine (push package) to
// the handler-local view type. Same reason as dingTalkSetupAdapter: the handler
// package cannot import internal/push/* without an import cycle.
type feishuSetupAdapter struct {
	setup *feishu.SetupService
}

func (a feishuSetupAdapter) Start(ctx context.Context) handler.FeishuLoginView {
	return toFeishuLoginView(a.setup.Start(ctx))
}

func (a feishuSetupAdapter) Poll(id string) (handler.FeishuLoginView, bool) {
	v, ok := a.setup.Poll(id)
	if !ok {
		return handler.FeishuLoginView{}, false
	}
	return toFeishuLoginView(v), true
}

func (a feishuSetupAdapter) Cancel(id string) { a.setup.Cancel(id) }

func toFeishuLoginView(s feishu.SetupSnapshot) handler.FeishuLoginView {
	return handler.FeishuLoginView{
		LoginID:   s.ID,
		State:     string(s.State),
		QRURL:     s.QRURL,
		Message:   s.Message,
		Error:     s.Error,
		ExpiresAt: s.ExpiresAt.UnixMilli(),
	}
}

// persistFeishuLogin adapts the push package's result type to the handler's.
func persistFeishuLogin(r feishu.SetupResult) error {
	return handler.PersistFeishuLogin(handler.FeishuCredentials{
		AppID:     r.AppID,
		AppSecret: r.AppSecret,
	})
}

// persistWeChatLogin adapts the push package's result type to the handler's.
func persistWeChatLogin(r wechat.LoginResult) error {
	return handler.PersistWeChatLogin(handler.WeChatCredentials{
		BotToken: r.BotToken,
		BotID:    r.BotID,
		BaseURL:  r.BaseURL,
		UserID:   r.UserID,
	})
}

// wechatConnState exposes the live manager state to the settings panel.
//
// Without this the panel can only see `has_token`, so a `-14` expiry (token still
// stored, channel dead) would keep rendering a green "connected" card while no
// notification ever arrives.
func wechatConnState() handler.WeChatConnState {
	mgr := wechat.GetManager()
	if mgr == nil {
		return handler.WeChatConnState{State: "stopped"}
	}
	st := mgr.Status()
	return handler.WeChatConnState{State: st.State, LastError: st.LastError}
}

// multiHandler sends log records to multiple handlers
type multiHandler struct {
	handlers []slog.Handler
}

func (h *multiHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, handler := range h.handlers {
		if handler.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (h *multiHandler) Handle(ctx context.Context, r slog.Record) error {
	var lastError error
	for _, handler := range h.handlers {
		if err := handler.Handle(ctx, r); err != nil {
			lastError = err
		}
	}
	return lastError
}

func (h *multiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	newHandlers := make([]slog.Handler, len(h.handlers))
	for i, handler := range h.handlers {
		newHandlers[i] = handler.WithAttrs(attrs)
	}
	return &multiHandler{handlers: newHandlers}
}

func (h *multiHandler) WithGroup(name string) slog.Handler {
	newHandlers := make([]slog.Handler, len(h.handlers))
	for i, handler := range h.handlers {
		newHandlers[i] = handler.WithGroup(name)
	}
	return &multiHandler{handlers: newHandlers}
}

// buildLogHandlers constructs the list of slog handlers for the multi-handler.
// If fileHandler is nil (e.g., file logging failed to initialize), only the
// text handler is used; otherwise both are included.
func buildLogHandlers(textHandler, fileHandler slog.Handler) []slog.Handler {
	handlers := []slog.Handler{textHandler}
	if fileHandler != nil {
		handlers = append(handlers, fileHandler)
	}
	return handlers
}

// generateBcryptHash creates a bcrypt hash of the given password.
// If bcrypt generation fails (e.g., password too long), it logs a warning
// and returns nil, causing the auth system to fall back to SHA256.
func generateBcryptHash(password string) []byte {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		slog.Warn("failed to generate bcrypt hash, password verification will use SHA256 fallback", slog.String("err", err.Error()))
		return nil
	}
	return hash
}

// makeRestartFunc returns the function called when a server restart is requested.
// Under a supervisor (systemd/Docker), it just triggers graceful shutdown and
// lets the supervisor restart the process. Otherwise, it launches a sentinel
// process that waits for this process to exit, then starts a new one.
//
// The returned function reports whether a restart was actually set in motion.
// A nil error means the process is going down (or the supervisor will bring it
// back); a non-nil error means nothing was triggered and the caller must not
// assume the service will come back. The upgrade short-circuit depends on this
// distinction: it has no other action to take, so silently returning on failure
// would leave the upgrade stuck at "restarting" forever.
func makeRestartFunc(shutdown func()) func() error {
	return func() error {
		if handler.IsRunningUnderSupervisor() {
			slog.Info("running under supervisor, triggering graceful shutdown for restart")
		} else {
			cmd, err := handler.LaunchSentinelProcess()
			if err != nil {
				slog.Error("failed to launch sentinel process for restart", "err", err)
				return fmt.Errorf("failed to launch sentinel process: %w", err)
			}
			slog.Info("sentinel process launched for restart", "sentinel_pid", cmd.Process.Pid)
		}
		shutdown()
		return nil
	}
}

// Main-listener bind retry. The outgoing process holds the main port until
// shutdown step 4 (srv.Shutdown), which runs AFTER the stream-finalize grace
// (5s, plus the HTTP drain and ACP grace that follow). A replacement launched
// in that window — the Windows sentinel waits a fixed 2s, and any manual
// launch races the drain — used to hit "bind: address already in use" and
// os.Exit(1) immediately, leaving the service down. This is the same class of
// race the SSH tunnel port had (see internal/ssh listenWithRetry), and this is
// the symmetric fix for the main port.
const (
	// mainListenRetryWindow must cover the outgoing process's drain, because
	// (unlike the SSH port, which releaseSSHPortOnShutdown frees in
	// milliseconds) there is no early-release path for the main port: it stays
	// bound until srv.Shutdown at shutdown step 4, which runs after the 5s
	// stream-finalize grace. Issue #538 measured a ~7.3s drain, so 10s left
	// little margin; 15s also covers the stream grace plus a slow HTTP drain.
	// Still bounded, so a genuinely occupied port reports its conflict.
	mainListenRetryWindow = 15 * time.Second
	// mainListenRetryInterval is the gap between bind attempts. 500ms keeps
	// the warning log to ~30 lines worst case while still recovering within
	// half a second of the port being released.
	mainListenRetryInterval = 500 * time.Millisecond
)

// listenMainWithRetry binds addr for the main HTTP listener, retrying while
// the bind keeps failing until the retry window elapses.
//
// Retrying on ANY bind failure (rather than only address-in-use) is
// deliberate and mirrors internal/ssh listenWithRetry: detecting
// address-in-use portably would need per-OS errno handling, because
// syscall.EADDRINUSE is an invented value on Windows and never matches the
// real WSAEADDRINUSE. The cost is bounded — a permanently un-bindable address
// simply fails after the window instead of immediately.
func listenMainWithRetry(addr string, window, interval time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(window)
	for attempt := 0; ; attempt++ {
		ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
		if err == nil {
			if attempt > 0 {
				slog.Info(
					"main listener bound after retry",
					slog.String("addr", addr),
					slog.Int("attempts", attempt+1),
				)
			}
			return ln, nil
		}

		if !time.Now().Before(deadline) {
			return nil, err
		}
		slog.Warn(
			"main listener bind failed, retrying (port may still be held by the outgoing process)",
			slog.String("addr", addr),
			slog.Int("attempt", attempt+1),
			slog.String("err", err.Error()),
		)
		time.Sleep(interval)
	}
}

func main() { //nolint:gocognit,gocyclo // complex startup orchestration
	startTime := time.Now()

	// Root --version flag
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(version.Get())
		os.Exit(0)
	}

	// Root --help handler
	if len(os.Args) > 1 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println("ClawBench - AI Workbench, United Across Devices")
		fmt.Println()
		fmt.Println("Usage: clawbench [options]")
		fmt.Println()
		fmt.Println("Runs the ClawBench server. There are no user-facing subcommands;")
		fmt.Println("tasks and conversation search are driven by the built-in")
		fmt.Println("slash commands in the web UI.")
		fmt.Println()
		fmt.Println("Server options:")
		fmt.Println("  --port PORT       Server port (overrides config file, default: 20000)")
		fmt.Println("  --host ADDR       Bind address (overrides config file, default: 0.0.0.0)")
		fmt.Println("  --data-dir DIR    Runtime data directory (default: ~/.clawbench)")
		fmt.Println("  --config-center URL")
		fmt.Println("                    Pull enterprise config from this config center at startup")
		fmt.Println("  --exit-on-stdin-close")
		fmt.Println("                    Shut down when stdin closes (opt-in for an embedder")
		fmt.Println("                    that holds the pipe; the desktop shell does not use it)")
		fmt.Println("  --managed         Refuse self-upgrade and in-app restart (the")
		fmt.Println("                    embedding program owns the binary)")
		fmt.Println("  --mcp-server      Run as a stdio MCP server that forwards tool calls")
		fmt.Println("                    to a running ClawBench (started by AI agents;")
		fmt.Println("                    honors --data-dir)")
		fmt.Println("  --gen-cert        Generate a self-signed HTTPS certificate and exit")
		fmt.Println("                    (add --host IP[,IP] for addresses to cover)")
		fmt.Println("  --version         Print version and exit")
		os.Exit(0)
	}

	// Parse --data-dir early (before subcommand dispatch) so upgrade-replace
	// can locate the data directory it is operating on.
	for i, arg := range os.Args[1:] {
		if arg == "--data-dir" && i+1 < len(os.Args[1:]) {
			absDataDir, err := filepath.Abs(os.Args[i+2])
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: invalid --data-dir path: %v\n", err)
				os.Exit(1)
			}
			model.DataDir = absDataDir
		}
	}

	// Upgrade-replace subcommand dispatch (launched by upgrade service)
	if len(os.Args) > 1 && os.Args[1] == "upgrade-replace" {
		os.Exit(cli.RunUpgradeReplaceCommand(os.Args[2:]))
	}

	// Service subcommand dispatch (register/unregister/status of this install
	// as a systemd unit). Must run before any server startup: it writes a unit
	// file and exits, and it is invoked both through the npm launcher (which
	// forwards argv unchanged) and directly on the binary.
	if len(os.Args) > 1 && os.Args[1] == "service" {
		os.Exit(cli.RunServiceCommand(os.Args[2:]))
	}

	// Parse CLI flags
	cliPort := 0
	cliDataDir := ""
	// cliAgentID 只在 --mcp-server 模式下有意义：它说「这个 MCP 子进程是给
	// 哪个专家用的」，由内置服务的启动命令传进来（见
	// internal/mcpserver/builtin.go 的 builtinServerArgs）。空值 = 不带身份，
	// 回调主进程时不发身份头，权限按「不是任何专家」处理（与浏览器同）。
	cliAgentID := ""
	// cliSessionID 只在 --mcp-server 模式下有意义：这个 MCP 子进程是给哪个
	// 会话用的（外部 CLI 一个会话一个进程）。空值 = 不知道会话，需确认卡会按
	// 「归不到会话」拒绝，不猜。
	cliSessionID := ""
	// cliHost is "" when --host was not given, which must stay distinguishable
	// from an explicit empty value: "" means "keep whatever config.yaml says"
	// (0.0.0.0 by default), not "bind nowhere".
	cliHost := ""
	// cliConfigCenter 是企业配置中心地址（--config-center）。空值表示沿用本地
	// config.yaml 里上次记录的地址。
	cliConfigCenter := ""
	for i, arg := range os.Args[1:] {
		if arg == "--port" && i+1 < len(os.Args[1:]) {
			if p, err := strconv.Atoi(os.Args[i+2]); err == nil && p > 0 && p <= 65535 {
				cliPort = p
			}
		}
		if arg == "--data-dir" && i+1 < len(os.Args[1:]) {
			cliDataDir = os.Args[i+2]
		}
		if arg == "--host" && i+1 < len(os.Args[1:]) {
			cliHost = os.Args[i+2]
		}
		if arg == "--agent-id" && i+1 < len(os.Args[1:]) {
			cliAgentID = os.Args[i+2]
		}
		if arg == "--session-id" && i+1 < len(os.Args[1:]) {
			cliSessionID = os.Args[i+2]
		}
		if arg == "--config-center" && i+1 < len(os.Args[1:]) {
			cliConfigCenter = os.Args[i+2]
		}
	}
	// Managed mode: the desktop shell owns this process (it starts it, holds
	// its stdin and decides when it dies). Self-upgrade and restart are disabled
	// because both would replace or relaunch the binary the shell shipped with,
	// leaving the shell pointed at a server it no longer controls.
	model.ManagedByEmbedder = hasFlag("--managed")

	// Determine binary directory for config search path
	absBinPath, _ := filepath.Abs(os.Args[0])
	model.BinDir = filepath.Dir(absBinPath)

	// Set data directory: --data-dir flag > default ~/.clawbench
	if cliDataDir != "" {
		absDataDir, err := filepath.Abs(cliDataDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid --data-dir path: %v\n", err)
			os.Exit(1)
		}
		model.DataDir = absDataDir
	} else {
		homeDir := platform.UserHomeDir()
		if homeDir == "" {
			fmt.Fprintf(os.Stderr, "Error: cannot determine home directory (set $HOME or $USERPROFILE)\n")
			os.Exit(1)
		}
		model.DataDir = filepath.Join(homeDir, ".clawbench")
	}

	// --mcp-server：以 stdio 跑 MCP 服务端，由专家启动。
	//
	// 必须在任何数据库、端口、实例锁之前分派：MCP 子进程只读令牌文件、
	// 回调主进程，自己不开库、不监听端口、不拿 .instance.lock——否则会和
	// 主进程抢同一个数据目录（一个数据目录只能跑一个服务）。
	if hasFlag("--mcp-server") {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
		if err := mcpserver.Run(context.Background(), model.DataDir, cliAgentID, cliSessionID); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	// Give the resolver Termux's DNS configuration when Go cannot read the
	// system one (see android_resolver.go, issue #679). Before anything that
	// may resolve a name — config loading below already reaches the network.
	// A failure only means outbound DNS stays broken, so it must not stop the
	// server: local data and LAN access still work.
	if err := setupAndroidResolver(); err != nil {
		// Written straight to stderr: the logging handler is configured much
		// later in startup, and this line is the only hint a Termux user gets
		// about why outbound requests still fail.
		fmt.Fprintf(os.Stderr, "Warning: Android DNS setup failed: %v\n", err)
	}

	// --gen-cert: write a self-signed certificate covering this machine's
	// addresses and exit. Dispatched after the data directory is resolved
	// because the default cert directory lives inside it.
	if hasFlag("--gen-cert") {
		os.Exit(runGenerateCert())
	}

	// One server per data directory. Acquired HERE — before the file
	// conversions below and before the config is read — because those rewrite
	// the data directory: a second instance that is about to be refused must
	// not be doing that to the live one's directory. Two instances sharing one
	// do not merely fight over the port — they corrupt each other: startup
	// reads a streaming=1 row as proof that the previous process died mid-turn,
	// so the second instance rewrites the first one's in-flight reply into
	// "cancelled + server restarted" and starts a duplicate turn. The user then
	// sees a finished bubble while the still-running turn keeps the stop button
	// and the session-list animation alive. Refuse to start instead.
	//
	// The wait covers a RESTART: build.sh launches the new process as soon as
	// the port is free, which happens before the outgoing process finishes
	// draining, so the lock is briefly still held. A genuine second instance
	// still fails, just after the window.
	instanceLock, lockErr := platform.AcquireInstanceLock(model.DataDir, instanceLockWait)
	if lockErr != nil {
		if errors.Is(lockErr, platform.ErrDataDirInUse) {
			slog.Error("refusing to start: another ClawBench instance is using this data directory",
				slog.String("data_dir", model.DataDir),
				slog.Duration("waited", instanceLockWait),
				slog.String("hint", "stop the running instance, or start this one with a different --data-dir"))
		} else {
			slog.Error("refusing to start: cannot lock the data directory",
				slog.String("data_dir", model.DataDir),
				slog.String("err", lockErr.Error()))
		}
		os.Exit(1)
	}
	defer instanceLock.Release()

	// Start-up file conversions: legacy data-dir layout move, master key file
	// format, app manifest card spelling. Must run after the lock (they rewrite
	// the data directory) and before the config is read (the legacy layout move
	// is what puts an old config in the new place). See internal/bootmigrate.
	if err := bootmigrate.RunFiles(model.BinDir, model.DataDir, cliDataDir == ""); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1) //nolint:gocritic // process exit releases the flock; the failure path intentionally skips deferred teardown
	}

	// Record the running binary's path under the data directory.
	//
	// Self-upgrade and restart need a path to this binary that survives a
	// package manager replacing the package while the service runs (npm
	// retires the old package directory and deletes it, after which
	// os.Executable() points at a deleted inode). The data directory is never
	// touched by npm, so this record stays valid. Best-effort: a failure only
	// degrades the upgrade path, which is why startup continues.
	if exe, exeErr := os.Executable(); exeErr == nil {
		if writeErr := upgrade.WriteSelfPath(exe); writeErr != nil {
			slog.Warn("failed to record self-path", "error", writeErr)
		}
	} else {
		slog.Warn("failed to resolve executable path for self-path record", "error", exeErr)
	}

	// Load configuration — config/config.yaml is optional
	var cfg model.Config
	var presence map[string]bool
	// rawConfigMap is the whole file as parsed YAML. It is handed to
	// cfgmigrate so a file written by an older build can be cleaned once and
	// rewritten with config_version set — after that nothing reads old key
	// names.
	var rawConfigMap map[string]any

	// Search for config in priority order:
	// 1. <DataDir>/config/config.yaml (data directory)
	// 2. config/config.yaml (CWD-relative, standard layout)
	configPath := platform.FindConfigPath(model.DataDir)

	data, err := os.ReadFile(configPath)
	if err == nil {
		// Parse into raw map first for presence detection (bool defaults)
		var raw map[string]any
		if err := yaml.Unmarshal(data, &raw); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to parse %s: %v\n", configPath, err)
			os.Exit(1)
		}
		rawConfigMap = raw

		// One-time cleanup of old config key names. A file that has not been
		// cleaned yet is rewritten to the current shape and stamped with
		// config_version; a failure only logs — the server still starts with
		// whatever the typed unmarshal produced below.
		if !cfgmigrate.IsClean(rawConfigMap) {
			if bootmigrate.CleanConfig(rawConfigMap) {
				if werr := cfgwrite.WriteRaw(rawConfigMap); werr != nil {
					slog.Warn("config cleanup could not be written back; old keys stay on disk",
						"path", configPath, "err", werr)
				} else {
					slog.Info("config.yaml cleaned to the current format",
						"path", configPath, "version", cfgmigrate.ConfigVersion)
				}
			}
			// Re-encode the cleaned map so the typed unmarshal reads the new
			// key names.
			if cleaned, merr := yaml.Marshal(rawConfigMap); merr == nil {
				data = cleaned
			} else {
				slog.Warn("config cleanup could not be re-encoded", "err", merr)
			}
		}
		presence = model.ParsePresenceMap(rawConfigMap)

		// Parse into typed config struct
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to parse %s: %v\n", configPath, err)
			os.Exit(1)
		}
	} else if !os.IsNotExist(err) {
		// File exists but can't be read (permissions, etc.)
		fmt.Fprintf(os.Stderr, "Failed to read %s: %v\n", configPath, err)
		os.Exit(1)
	}
	// If file doesn't exist: cfg stays zero-value, presence is nil → all defaults apply

	// Enterprise config center: pull before any business initialization. An
	// instance that has never synced refuses to start on failure; one that has
	// synced before falls back to its last local config.
	if mergedRaw, cerr := pullConfigCenterAtStartup(rawConfigMap, cliConfigCenter, configPath); cerr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", cerr)
		os.Exit(1)
	} else if mergedRaw != nil {
		rawConfigMap = mergedRaw
		presence = model.ParsePresenceMap(rawConfigMap)
		encoded, merr := yaml.Marshal(rawConfigMap)
		if merr != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to encode config: %v\n", merr)
			os.Exit(1)
		}
		if uerr := yaml.Unmarshal(encoded, &cfg); uerr != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to parse merged config: %v\n", uerr)
			os.Exit(1)
		}
	}

	// Apply all defaults (returns auto-generated password if created)
	autoPassword := model.ApplyDefaults(&cfg, presence)
	// 功能自己的默认值（开关缺省为开、调参范围等）住在
	// internal/plugin/config/<id>.go；model 只处理宿主字段（端口、语言、
	// 上传…）。放在这里而不是 model 里，是因为 model 不能 import 插件配置
	// 包（会成环），而配置包必须能被 handler 直接引用。
	pluginconfig.ApplyDefaults(&cfg, presence)
	model.ConfigInstance = cfg
	// Close the embedded meeting TCP relay on normal exit (it is started lazily
	// per meeting; Stop is a no-op when idle).
	defer liveturn.Stop()
	// Publish the MCP snapshot before any agent connection can be created:
	// internal/ai reads the list through an atomic pointer rather than the
	// mutable ConfigInstance (see model.PublishMCPSnapshot).
	model.PublishMCPSnapshot(cfg.MCP)
	// Same for the compaction settings: the built-in backend reads them on
	// every turn through this atomic pointer (see model.PublishCompactionSnapshot).
	model.PublishCompactionSnapshot(cfg.Chat.Compaction)

	// A fresh install derives factory appearance defaults (the Bing daily
	// wallpaper) that exist only in memory at this point. Persist them now:
	// the fresh-install marker is the absence of the database file, which
	// InitDB creates moments from now, so a restart before the first config
	// write would otherwise classify this install as pre-existing and silently
	// drop the factory wallpaper.
	// Reclaim gallery images left on disk but no longer referenced by config
	// (e.g. an upload that failed between writing the file and recording it).
	knownGalleryFiles := make([]string, 0, len(model.ConfigInstance.Appearance.Local.Items))
	for _, it := range model.ConfigInstance.Appearance.Local.Items {
		knownGalleryFiles = append(knownGalleryFiles, it.File)
	}
	if removed := wallpaper.ReconcileLocalGallery(knownGalleryFiles); len(removed) > 0 {
		slog.Info("reclaimed orphaned gallery images", slog.Int("count", len(removed)))
	}

	// Set global variables from config
	model.RootPaths = platform.ListRootPaths()
	model.UploadMaxSizeMB = cfg.Upload.MaxSizeMB
	model.UploadMaxFiles = cfg.Upload.MaxFiles
	model.ChatInitialMessages = cfg.Chat.InitialMessages
	model.ChatPageSize = cfg.Chat.PageSize
	model.ChatSystemPromptInterval = cfg.Chat.SystemPromptInterval
	model.ChatForkContextBudget = cfg.Chat.ForkContextBudget
	model.ChatAutoContinueEnabled = cfg.Chat.AutoContinueEnabled
	model.ChatAutoContinueMaxRetries = cfg.Chat.AutoContinueMaxRetries
	model.ChatRestartResumeWindowMinutes = cfg.Chat.RestartResumeWindowMinutes
	model.ChatAutoRenameEnabled = cfg.Chat.AutoRenameEnabled
	model.UserNickname = cfg.User.Nickname
	model.UserProfile = cfg.User.Profile
	model.ChatGroupMaxSpeeches = cfg.Chat.GroupMaxSpeeches
	model.ChatRecentProjectCardsMaxCount = cfg.Chat.RecentProjectCardsMaxCount
	model.ChatRecentProjectCardsWindowHours = cfg.Chat.RecentProjectCardsWindowHours
	model.ChatSessionSortRecent = cfg.Chat.SessionSortRecent
	model.Language = cfg.Language
	model.SessionMaxCount = cfg.Session.MaxCount
	model.RecentProjectsMaxCount = cfg.RecentProjects.MaxCount
	model.TTSMaxCacheFiles = cfg.TTS.MaxCacheFiles
	model.TasksEnabled = cfg.Tasks.Enabled
	model.ShareEnabled = cfg.Share.Enabled
	model.FeaturePolicy = model.FeaturePolicyConfig{
		TasksNotifyOnSuccess: cfg.Tasks.NotifyOnSuccess,
		TasksNotifyOnFailure: cfg.Tasks.NotifyOnFailure,
		ShareAllowFiles:      cfg.Share.AllowFiles,
		ShareAllowSessions:   cfg.Share.AllowSessions,
		ShareAllowMeetings:   cfg.Share.AllowMeetings,
		ShareAllowDownload:   cfg.Share.AllowDownload,
		ShareShowProjectName: cfg.Share.ShowProjectName,
	}

	// Apply TTS text processing config (defaults applied in ApplyDefaults)
	summarize.InlineCodeMaxLen = cfg.TTS.InlineCodeMaxLen
	summarize.MaxSummarizeRunes = cfg.TTS.MaxSummarizeRunes
	summarize.AutoJunkRatio = cfg.Summarize.AutoJunkRatio

	// ClawBench 自己那份 Node.js（一键安装脚本装的、或点「安装专家」时自动
	// 装的）放在固定目录里，不走 shell 启动文件。下面那步只把 shell 里的目录
	// 追加在后面，这里放到最前面：装好的专家 CLI 是按这份 Node 解析的，
	// 让更旧的系统 Node 抢先会在启动时报语法错误。目录不存在时什么也不做。
	// 必须在 InheritUserPath 之前：那个函数按「当前 PATH 里有没有」去重。
	platform.PrependManagedNodePath()

	// 专家装进 ClawBench 自己的 npm 前缀（$CLAWBENCH_HOME/npm），不走系统
	// 全局前缀——那是 root 拥有的目录，普通用户 npm install -g 直接 EACCES。
	// 这里把它放到 PATH 更前面（后调用的 prepend 排在最前），因为老版本把专家
	// 装进了私有 Node 的 bin 目录：重装到新前缀后必须让新的一份赢，否则用户
	// 升级了却还在跑旧二进制。目录不存在时什么也不做。
	platform.PrependManagedNpmPath()

	// 把用户 shell 的 PATH 目录补到本进程 PATH 后面。
	//
	// 服务端经常不是从终端启动的（桌面图标、systemd、容器外的守护进程），
	// 那样的 PATH 里没有用户自己装的东西：一键安装脚本把 Node.js 放在
	// ~/.local/share/clawbench，nvm 也是从 .bashrc 里加的。不补的话，
	// 欢迎界面点「安装」会报「未检测到 npm」，装完的专家也探测不到。
	//
	// 后台跑：读 shell 启动文件可能要一两秒，不能拖住启动；正常情况下等用户
	// 打开网页、点按钮时早就合并完了。已有的 PATH 项位置不变，只往后追加。
	go platform.InheritUserPath()

	// NOTE: TTS summarizer initialization is deferred until after DB init.

	// Initialize TTS synthesis provider from config.
	//
	// Goes through newTTSProvider — the SAME constructor the hot-reload path
	// uses — instead of a second hand-written switch. The copy that lived here
	// only knew "edge" and "openai"; every other engine (minimax, alibaba,
	// tencent, volcano) fell into the default arm and silently became Edge, so
	// picking MiniMax in the settings panel worked until the next restart and
	// then reverted to Edge while config.yaml still said minimax. Keep one
	// switch: a new engine must not have to be added in two places.
	ttsProvider := newTTSProvider(cfg)
	handler.SetSpeechProvider(ttsProvider)
	// Log the engine CONFIGURED and the type actually built. Logging only the
	// built type hid the old bug: an unrecognized engine became Edge while
	// config.yaml kept saying otherwise, and nothing in the log disagreed.
	slog.Info(
		"tts provider configured",
		slog.String("engine", cfg.TTS.Engine),
		slog.String("provider", fmt.Sprintf("%T", ttsProvider)),
	)

	// Initialize STT (speech-to-text) provider from config
	sttProvider := newSTTProvider(cfg)
	handler.SetSTTProvider(sttProvider)
	slog.Info(
		"stt provider configured",
		slog.String("provider", cfg.STT.Provider),
		slog.Bool("streaming", cfg.STT.ActiveStreaming()),
	)

	fileHandler, err := service.NewFileHandler(cfg.LogDir, "clawbench", cfg.LogMaxDays)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to initialize file logger, logging to stderr only: %v\n", err)
	} else {
		defer func() { _ = fileHandler.Close() }()
	}

	// Log level from config (default: "info")
	logLevel := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		logLevel = slog.LevelDebug
	case "warn":
		logLevel = slog.LevelWarn
	case "error":
		logLevel = slog.LevelError
	}

	// Create a multi-writer for both stderr and file
	textHandler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel})
	multiHandler := &multiHandler{
		handlers: buildLogHandlers(textHandler, fileHandler),
	}
	slog.SetDefault(slog.New(multiHandler))
	slog.Info("server starting")

	// Ensure $SHELL reflects the user's login shell (from /etc/passwd).
	// On Debian/Ubuntu, $SHELL may be /bin/sh (dash) when started from
	// non-login contexts (systemd, cron, nohup), but AI CLI tools read
	// $SHELL to decide which shell their "Bash tool" uses.
	platform.SetLoginShell()

	// Auto-generated password info is now shown in the startup banner (below).
	// ISS-003d: don't log plaintext password to slog.
	if autoPassword != "" {
		slog.Info(
			"auto-generated password (no password configured)",
			slog.String("file", filepath.Join(model.DataDir, "auto-password")),
		)
	}

	// Initialize password verification state
	if sha256Hash := model.ParseSHA256Hash(cfg.Password); sha256Hash != "" {
		// Password is stored as SHA-256 hash — use directly for login/SSH verification
		model.SessionToken = sha256Hash
		model.PasswordIsSHA256 = true
		// No bcrypt: the SHA-256 hash IS the verifier for login/SSH
		model.PasswordHash = nil
	} else {
		// Plaintext password (or auto-generated) — existing behavior
		hash := sha256.Sum256([]byte(cfg.Password + "clawbench-salt"))
		model.SessionToken = hex.EncodeToString(hash[:])
		model.PasswordIsSHA256 = false
		// Generate bcrypt hash for secure password verification (ISS-003a)
		if cfg.Password != "" {
			bcryptHash := generateBcryptHash(cfg.Password)
			model.PasswordHash = bcryptHash
		}
	}

	// Initialize cookie token (cryptographically random, decoupled from password).
	// Load from disk if available; otherwise generate a new one.
	// This ensures the cookie value cannot be derived from the password hash.
	// (ISS-117, ISS-131, ISS-183)
	if model.SessionToken != "" {
		if persisted := model.LoadCookieToken(); persisted != "" {
			model.CookieToken = persisted
		} else {
			model.CookieToken = model.GenerateRandomToken(32)
			model.PersistCookieToken(model.CookieToken)
		}
	}

	// 出厂自带技能：嵌在二进制里，启动时解到 {数据目录}/shipped-skills/（目录名
	// 固定、不带版本号，版本写在目录里的 .version 文件）。
	// 用户手册也是从这里出去的：它在编译前被生成成一个出厂技能（见
	// internal/cmd/genshippedskills），不再有单独的手册解压逻辑。
	//
	// AFTER the lock, not before: the extractor stages and swaps a shared tree
	// (and clears leftovers from an interrupted run), which a second instance
	// that is about to be refused must not be doing to the live one's directory.
	if dir, ssErr := skill.ExtractShippedSkills(model.DataDir, version.Get()); ssErr != nil {
		slog.Warn("failed to extract shipped skills", "error", ssErr)
	} else {
		slog.Info("shipped skills extracted", "dir", dir)
	}

	// Record the PID only after the lock: before it, another process owns this
	// data directory and a PID file would point a future recovery at the wrong
	// process. Removed on a graceful exit; left behind by a hard kill so the
	// desktop shell can find and stop the server it left running.
	if cleanupPID, pidErr := writePIDFile(model.DataDir); pidErr != nil {
		slog.Warn("failed to write server.pid", slog.String("err", pidErr.Error()))
	} else {
		defer cleanupPID()
	}

	// 数据目录权限收紧：凭证库、config.yaml（模型 API key、密码哈希）、cookie
	// 令牌、SSH 主机密钥都在这个目录里。早期写入路径在默认 umask（0002）下留下
	// 了 0755/0644 的文件，任何同机账号都能读。这里统一收到仅本人可读写，并且
	// 只要发现过宽的权限就打一条告警——宽松本身就是要让人知道的事。
	if changes := permguard.Harden(model.DataDir); len(changes) > 0 {
		tightened := make([]string, 0, len(changes))
		for _, c := range changes {
			tightened = append(tightened, fmt.Sprintf("%s (%s -> %s)", c.Path, c.From, c.To))
		}
		slog.Warn("data directory permissions were wider than owner-only and have been tightened",
			slog.String("data_dir", model.DataDir),
			slog.Any("tightened", tightened))
	}

	// Initialize SQLite database (runFromServer=true: clean up orphaned streaming messages)
	if err := service.InitDB(true); err != nil {
		slog.Error("failed to initialize database", slog.String("err", err.Error()))
		store.Close()
		os.Exit(1)
	}
	defer store.Close()

	// Load persisted agent capabilities from DB so mode/thinking/command chips
	// appear immediately on startup without requiring prefetch.
	ai.SetRegistryDB(store.WriteDB())
	ai.GetAgentCapabilityRegistry().LoadFromDB(store.ReadDB())

	// Kill orphan AI subprocesses from a previous server crash.
	// On Linux, scans /proc for CLAWBENCH_CHILD=1 env marker.
	ai.CleanupOrphans()

	// Inject external session ID getter for ResumeSession recovery
	ai.SetExternalSessionIDGetter(store.GetExternalSessionID)

	// Inject the clearer for the same column: when the agent answers that it no
	// longer has a session (e.g. an in-memory session lost with the backend
	// process), the stale id must be dropped or every later turn — and every
	// server restart — retries a session that cannot come back.
	ai.SetExternalSessionIDClearer(service.ClearExternalSessionID)

	// Inject auto-approve getter for ACP permission auto-approval
	ai.SetAutoApproveGetter(service.GetSessionAutoApprove)
	ai.SetBackgroundDetachGetter(service.SessionDetachesBackgroundWork)
	ai.SetSessionCruiseGetter(service.GetSessionCruise)

	// Inject session mode getter so a respawned ACP connection starts from the
	// mode the session last ran instead of no mode at all (a fresh conn's
	// snapshotCachedConfig is empty, which makes reapplyConfigAfterResume skip
	// the mode RPC and leaves the agent on its own default).
	ai.SetSessionModeIDGetter(service.GetSessionModeID)

	// Inject session running checker for ACP idle sweep (avoids import cycle).
	//
	// IsSessionRunningForSweep, NOT IsSessionRunning: a group member's connection
	// is keyed by its MEMBER row id, which is never registered as "running" —
	// only the group row is. Without the member-aware variant the sweep kills a
	// member's connection mid-discussion. The member rows stay invisible to
	// GetRunningSessionIDs (session list / project-delete guard), which is the
	// whole point of the separate predicate (decision #73).
	ai.GetACPConnManager().SetSessionRunningChecker(service.IsSessionRunningForSweep)

	// ACP 权限请求的确认卡要落在用户在看的那个会话上：群聊成员的连接挂在隐藏的
	// 成员行上（映射成群会话），工作流节点的连接挂在隐藏的节点会话行上（映射成
	// 运行会话），弹层、结算记录与通知才都对着同一个 id。
	ai.SetTimelineSessionResolver(service.ResolveTimelineSessionID)
	// 同一套映射也交给卡片登记表：MCP 确认卡与凭证卡的会话 id 来自 MCP 请求头，
	// 那是隐藏的节点会话行；不映射的话卡会登记在用户看不见的会话上（弹层不弹、
	// 通知点进去是空会话）。
	cardreq.SetTimelineSessionResolver(service.ResolveTimelineSessionID)

	// Inject the consumer for turns the AGENT starts on its own (CodeBuddy
	// background_drain: a background task finished and the CLI opens a new turn
	// on the idle session). Without a consumer every frame of that turn is
	// dropped and the session stays silent — issue #644. The AI layer has
	// already routed the turn's frames to the channel it hands over, so the
	// service layer only has to run the ordinary turn lifecycle on them.
	ai.SetBackgroundTurnCallback(service.RunBackgroundTurn)

	// The TTS summarizer is initialized further down, after the provider
	// registry is in memory (see the SetSummarizer call after
	// LoadProvidersIntoMemory). Language is per-request (sent from the
	// frontend), not configured at startup.

	// Initialize RAG history memory system
	if err := rag.Init(cfg.RAG); err != nil {
		slog.Warn("failed to initialize RAG system, search will be limited", slog.String("err", err.Error()))
	}
	defer rag.Shutdown()

	// Knowledge base: its own tables and indexer, sharing the embedder config
	// with RAG. Failure here must not stop the server — chat and file browsing
	// still work without a knowledge base.
	if err := kb.Init(cfg.KB, cfg.RAG); err != nil {
		slog.Warn("failed to initialize knowledge base", slog.String("err", err.Error()))
	}
	defer kb.Shutdown()
	defer service.StopSessionCleanupWorker()
	defer uploadcleanup.StopUploadCleanupWorker()
	defer service.StopQueueReaper()
	defer wallpaper.StopBingWallpaperWorker()
	defer metricspusher.StopMetricsPusher()
	// A pending in-app QR sign-in owns a child process; stop it with the server
	// so it does not outlive the state that describes it.
	defer service.ShutdownAgentQRLogins()

	// Determine port before loading skills/agents (skills and agents need {{PORT}})
	port := cfg.Port
	// Allow PORT environment variable to override config
	if portStr := os.Getenv("PORT"); portStr != "" {
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	}
	// CLI --port flag takes highest priority
	if cliPort > 0 {
		port = cliPort
	}

	cfg.Port = port

	// Set global port for cookie name scoping (multi-instance on same hostname)
	model.ServerPort = port

	// 1. 同步：探测已安装的 CLI、插入 agent、加载 YAML、重载内存。
	// 跳过模型发现——那一步会 fork 各家 CLI（串行约 18s），已移到下面的
	// 后台 goroutine，否则会拖住启动。
	//
	// 必须同步完成的部分：model.Agents / AgentList 要在默认 agent 选择
	// （下方）与 scheduler.LoadTasksFromDB（其会校验 task.AgentID 是否存在，
	// 否则静默跳过注册）之前就绪。
	// Model providers must be in memory before the first turn: the spawn paths
	// read the snapshot (not the DB) to keep every turn off the read pool.
	if err := service.LoadProvidersIntoMemory(); err != nil {
		slog.Error("failed to load model providers", "error", err)
	}

	// Authoritative model catalog: load the last snapshot synchronously (so a
	// cold start still has a list) and refresh in the background when it is
	// missing or stale. Nothing on the turn path waits for the download.
	if err := model.LoadCatalogFromDisk(); err != nil {
		slog.Warn("failed to load model catalog snapshot", "error", err)
	}
	model.RefreshCatalogIfStale()

	// Initialize the TTS summarizer only now: it resolves the summary model
	// through the provider registry, which is populated above.
	//
	// Building it earlier (right after InitDB) made a provider-bound config read
	// as "not configured" on every start, because GetProvider had nothing to
	// resolve. Startup and hot-reload now share one builder so the two paths
	// cannot diverge again.
	handler.SetSummarizer(newTTSSummarizer(model.ConfigInstance))

	if _, err := model.RefreshAgents(store.WriteDB(), model.RefreshOptions{
		ConfigDir:     filepath.Dir(configPath),
		SkipDiscovery: true,
	}); err != nil {
		slog.Error("failed to refresh agents", "error", err)
	}

	// Config-file backends (codex) mirror the provider into their own file.
	// Reconciling at startup keeps that file in step with the database even if
	// the previous process died between a binding edit and the write.
	if err := service.ReconcileProviderConfigs(); err != nil {
		slog.Error("failed to reconcile provider config files", "error", err)
	}

	slog.Info("agents loaded", slog.Int("count", len(model.AgentList)))

	// Set default agent ID from config, or fall back to first agent
	if cfg.DefaultAgent != "" {
		if _, ok := model.Agents[cfg.DefaultAgent]; ok {
			model.DefaultAgentID = cfg.DefaultAgent
		} else {
			// List available agent IDs to help the user fix the config
			availableIDs := make([]string, 0, len(model.AgentList))
			for _, a := range model.AgentList {
				availableIDs = append(availableIDs, a.ID)
			}
			slog.Warn("configured default_agent not found, using first agent",
				slog.String("configured", cfg.DefaultAgent),
				slog.Any("available", availableIDs))
		}
	}
	if model.DefaultAgentID == "" && len(model.AgentList) > 0 {
		model.DefaultAgentID = model.AgentList[0].ID
	}
	if model.DefaultAgentID != "" {
		slog.Info("default agent", slog.String("id", model.DefaultAgentID))
	} else {
		slog.Warn("no agents available, session creation will fail")
	}

	// Initialize and start scheduler (MUST be after agents are loaded so model.Agents is populated)
	scheduler := service.NewScheduler()

	// The zone must be set BEFORE the tasks are registered: registration parses
	// the cron expression with the scheduler's current zone.
	if err := scheduler.SetTimezone(cfg.Tasks.Timezone); err != nil {
		slog.Warn("failed to apply tasks.timezone, using server local time", slog.String("err", err.Error()))
	}

	// Load all tasks from all projects
	if err := scheduler.LoadTasksFromDB(""); err != nil {
		slog.Warn("failed to load tasks", slog.String("err", err.Error()))
	}
	scheduler.Start()
	// Apply the tasks master switch: when it is off the scheduler must not
	// fire, and the cron entries loaded above simply stay registered until the
	// switch comes back (their next activation is recomputed from that moment,
	// so runs missed while off are not replayed).
	scheduler.SetEnabled(cfg.Tasks.Enabled)
	defer scheduler.Stop()
	service.GlobalScheduler = scheduler

	// Future-dated chat messages ("send at 12:30"). Deliberately independent of
	// the task scheduler above: it delivers through the ordinary send path, not
	// by creating a scheduled session, and must keep running even when the task
	// master switch is off.
	stopScheduledMessages := service.StartScheduledMessageWorker()
	defer stopScheduledMessages()

	// Stop ACP connection pool on shutdown (kills long-lived agent processes)
	defer ai.GetACPConnManager().StopAll()

	// Start periodic cleanup of stale WS subscriptions (every 60s)
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if mgr := ws.GetManager(); mgr != nil {
				mgr.CleanupStale()
			}
			service.CleanupPendingEvents()
			service.CleanupNotifications()
			// Throttled internally to a few times a day; reads the current
			// retention rule on every call.
			_, _ = service.MaybeCleanupTaskExecutions()
		}
	}()

	host := cfg.Host
	// --host overrides the bind address without touching config.yaml. It exists
	// for embedders (the desktop shell) that must pin one address regardless of
	// what a previous standalone run wrote into the config file.
	if cliHost != "" {
		host = cliHost
	}
	addr := fmt.Sprintf("%s:%d", host, port)
	slog.Info(
		"server ready",
		slog.String("addr", addr),
		slog.String("roots", strings.Join(model.RootPaths, ", ")),
		slog.Bool("auth_enabled", model.SessionToken != ""),
	)
	// Initialize RAG indexer (needs final port number)
	if rag.GlobalStore != nil {
		rag.StartIndexer(cfg.RAG)
	}

	// Knowledge base indexer: extraction and embedding both run off the request
	// path, so a large PDF never blocks the upload response.
	kb.StartIndexer()

	// Session deletion cleanup (soft delete → physical purge) is started below.

	// Start the session delete cleanup worker. It physically removes sessions
	// the user deleted once their retention period expires (delete itself is a
	// soft delete). It purges RAG chunks directly through internal/rag (no
	// callback indirection): the service↔rag import cycle that once required
	// injection is gone.
	service.StartSessionCleanupWorker(cfg)

	// Start upload retention cleanup. Off by default: it deletes files, so it
	// only runs when the user opted in. Even then it never touches a file a
	// message still references.
	uploadcleanup.StartUploadCleanupWorker(cfg)

	// Register every server-side feature BEFORE anything reads the registry.
	//
	// This order is load-bearing, not stylistic: startPlugins below iterates
	// plugins.All(), and RegisterRoutes asks plugins.ForRoute which feature owns
	// each prefix. Registering after either of them leaves the registry empty,
	// so NO worker starts and NO route is gated — silently, with a clean boot
	// log. (That was a real bug: mail stopped syncing, forge stopped polling and
	// the terminal never came up.)
	//
	// port is already final here (CLI/env overrides applied above); only the
	// terminal plugin uses it, to construct its Manager.
	registerPlugins(port)

	// Start every enabled plugin's background work (mail sync, forge polling,
	// terminal manager, …). The registry decides what to start: a feature whose
	// switch is off never gets a goroutine, and adding a worker no longer means
	// editing this function.
	//
	// Started here — after the scheduler is published as
	// service.GlobalScheduler — because the forge poller wires an
	// event-triggered task sink onto it.
	startPlugins(cfg)
	defer stopPlugins()

	// Start the queue reaper: a safety net that recovers user messages left
	// stranded at queued=1 by a lost consumer handoff (stale running flag,
	// consumer exit race). Without it such a message gets no AI response until
	// the user cancels and re-sends.
	service.StartQueueReaper()

	// Initialize the shared port registry (port forwarding) and, when enabled,
	// the SSH tunnel server.
	//
	// The registry is shared by BOTH transports: the SSH server below and the
	// h2 stream tunnel handlers, which ride the always-on main HTTP server (see
	// server_protocols.go). It used to be created only when SSH was enabled,
	// which handed the tunnel handlers a nil registry and a blanket 503 — see
	// shouldCreateProxyRegistry, which now always answers true.
	var sshServerRef *ssh.Server
	if shouldCreateProxyRegistry(cfg) {
		proxyService := portregistry.NewProxyRegistry(port)
		// Always apply config — empty AllowedPorts means "allow all ports"
		proxyService.SetAllowedPorts(cfg.PortForward.AllowedPorts)

		// Reverse mappings bind ports on the server, so ClawBench's own HTTP
		// port must never be handed out. The SSH port stays reserved even when
		// the transport is h2: otherwise a reverse mapping could squat 20001
		// and a later switch back to ssh would fail to bind.
		sshPort := cfg.PortForward.Port
		if sshPort == 0 {
			sshPort = port + 1
		}
		proxyService.SetReservedPorts(reservedPortsFor(port, sshPort)...)
		installPortReclaimedHook(proxyService)
		portregistry.ProxyService = proxyService
		defer proxyService.Stop()
	}

	// 应用托管：读 {data-dir}/apps/*/manifest.json，起停用户自己写的应用进程。
	//
	// 这里**不启动任何应用**。应用是用户放进去的代码，开服就全拉起会让主服务
	// 启动时间取决于装了多少应用；而且大部分应用大多数时候根本没人用。
	// 打开某个应用时才起（见 handler.ServeAppStart）。
	//
	// 关闭时必须连同子进程一起收掉：应用进程活过主服务就是孤儿，它会一直占着
	// 端口，下次启动分到同一个端口就直接失败。
	// 令牌签发器起不来（拿不到随机数）时整条功能不启用：没有令牌，应用就无法
	// 证明"我是谁"，转发出去只会得到一堆 401。宁可整块关掉，也不留半个。
	appsDir := filepath.Join(model.DataDir, "apps")
	// **不再随安装包分发任何示例应用。**
	//
	// 以前首次启动会把内置的待办样例拷进 apps/，让用户一装上就有一张能用的
	// 卡片。现在收回这条：示例的作用是"照着写"，而不是"占着左栏"。它留在仓库
	// 的 hosted-apps-dev/todo-app，需要的人自己拷进数据目录。
	//
	// 已经装过的人不受影响：apps/ 里那份是他自己目录里的数据，平台不该删。
	appReg := apphost.NewRegistry(appsDir)
	if err := appReg.Reload(); err != nil {
		slog.Warn("app registry load failed", slog.String("err", err.Error()))
	}
	if appTokens, tokErr := apphost.NewTokens(); tokErr != nil {
		slog.Warn("app hosting disabled: cannot issue tokens", slog.String("err", tokErr.Error()))
	} else {
		reserved := reservedPortsFor(port, cfg.PortForward.Port)
		appSup := apphost.NewSupervisor(appReg, reserved...)
		handler.SetAppHost(&handler.AppHostRuntime{
			Supervisor: appSup,
			Registry:   appReg,
			Tokens:     appTokens,
		})

		// 应用建的定时任务必须在它自己的私有目录里跑。
		//
		// 任务执行器在 service 层，拿不到托管器；这里把"应用 id → 私有目录"
		// 注入下去，执行器就不必为了一个路径去依赖整个进程托管包。应用被删掉
		// 后返回空串，任务直接失败——回落到项目根目录等于把应用从"只能动自己
		// 目录"悄悄放宽成"能动整个项目"。
		service.AppWorkspaceResolver = func(id string) string {
			ws, err := appSup.Workspace(id)
			if err != nil {
				return ""
			}
			return ws
		}

		// 闲置回收：没人用的应用过一段时间停掉，把端口和内存收回去。
		//
		// 应用是"有人打开才起"的，所以必须有反方向的另一半——否则每个被点过
		// 一次的应用都会开到主服务退出。停在这里（而不是让应用自己管）是因为
		// 运行态只有一个归属：托管器已经握着它，回收只是它的另一个消费者。
		//
		// 0 分钟 = 不回收，Run 会直接返回。
		idleCtx, cancelIdle := context.WithCancel(context.Background())
		defer cancelIdle()
		idleStop := time.Duration(cfg.AppIdleStopMinutes) * time.Minute
		// 启动时打一行：回收是"看不见的后台行为"，出问题时第一个要确认的
		// 就是它到底有没有在跑、时限是多少。
		slog.Info("app idle reclaim started", "timeout", idleStop.String())
		go apphost.NewIdleReclaimer(appSup, idleStop).Run(idleCtx)

		defer func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			appSup.StopAll(stopCtx)
		}()
	}

	// The SSH listener exists only when the server's transport is ssh. With h2
	// the forwards ride the always-on main HTTP server instead, so nothing
	// listens on 20001 at all (see ApplyDefaults / shouldListenSSH).
	if shouldListenSSH(cfg) {
		sshServerRef = ssh.NewServer(cfg.PortForward, port, cfg.Password, portregistry.ProxyService)
		startSSHServer(sshServerRef)
		defer func() { sshServerRef.Close() }()
	}

	// Initialize DingTalk push notifications (enterprise internal bot via Stream API).
	// DingTalk is disabled by default; requires app_key + app_secret configuration.
	// DB adapter and session messenger are always registered (needed for hot-reload enable/disable).
	dingtalk.RegisterDBAdapter(&dingtalkDBAdapter{})
	dingtalk.RegisterSessionMessenger(&dingtalkSessionMessenger{})
	if cfg.PushMode == "dingtalk" && cfg.DingTalk.AppKey != "" && cfg.DingTalk.AppSecret != "" {
		dingtalkMgr := dingtalk.NewManager(&cfg.DingTalk)
		dingtalk.SetManager(dingtalkMgr)
		if err := dingtalkMgr.Start(); err != nil {
			slog.Warn("DingTalk push failed to start", slog.String("err", err.Error()))
		} else {
			slog.Info("DingTalk push enabled")
		}
	}
	defer func() {
		if mgr := dingtalk.GetManager(); mgr != nil {
			mgr.Stop()
		}
	}()

	// DingTalk scan-to-connect (device-code registration, the same protocol the
	// DingTalk desktop connector uses). Registered unconditionally so a user can
	// connect a bot from settings at any time; a successful scan writes the
	// credentials into the single-bot DingTalk config, and the normal hot-reload
	// path applies them.
	dingTalkSetup := dingtalk.NewSetup(func(appKey, appSecret string, agentID int64) error {
		if err := handler.PersistDingTalkLogin(handler.DingTalkCredentials{
			AppKey:    appKey,
			AppSecret: appSecret,
			AgentID:   agentID,
		}); err != nil {
			return err
		}
		// TriggerReconfigure takes configMutex itself, so it must run only after
		// PersistDingTalkLogin has released the lock.
		handler.TriggerReconfigure()
		return nil
	})
	handler.SetDingTalkLoginService(dingTalkSetupAdapter{setup: dingTalkSetup})

	// Initialize Feishu push notifications (enterprise internal bot via WebSocket).
	// Feishu is disabled by default; requires app_id + app_secret configuration.
	feishu.RegisterDBAdapter(&feishuDBAdapter{})
	feishu.RegisterSessionMessenger(&feishuSessionMessenger{})
	// Feishu scan-to-connect: the same one-click app creation Feishu's own SDK
	// offers, so the user scans a QR code instead of copying App ID / App Secret
	// out of the developer console. Registered unconditionally — a user can set
	// the bot up from settings at any time, and the resulting credentials take
	// effect through hot-reload.
	feishuSetup := feishu.NewSetupService(feishu.SetupOptions{
		Persist: persistFeishuLogin,
		Reload:  handler.TriggerReconfigure,
	})
	handler.SetFeishuLoginService(feishuSetupAdapter{setup: feishuSetup})
	if cfg.PushMode == "feishu" && cfg.Feishu.AppID != "" && cfg.Feishu.AppSecret != "" {
		feishuMgr := feishu.NewManager(&cfg.Feishu)
		feishu.SetManager(feishuMgr)
		if err := feishuMgr.Start(); err != nil {
			slog.Warn("Feishu push failed to start", slog.String("err", err.Error()))
		} else {
			slog.Info("Feishu push enabled")
		}
	}
	defer func() {
		if mgr := feishu.GetManager(); mgr != nil {
			mgr.Stop()
		}
	}()

	// Initialize WeChat push (personal WeChat via the iLink Bot protocol).
	// Credentials come from a QR scan, not from config.yaml typed by hand, so the
	// login service is registered unconditionally: a user can log in at any time
	// and the resulting credentials take effect through hot-reload.
	wechat.RegisterDBAdapter(&wechatDBAdapter{})
	wechat.RegisterSessionMessenger(&wechatSessionMessenger{})
	wechatLogin := wechat.NewLoginService(wechat.LoginServiceOptions{
		Persist: persistWeChatLogin,
		Reload:  handler.TriggerReconfigure,
	})
	handler.SetWeChatLoginService(wechatLoginAdapter{svc: wechatLogin})
	handler.SetWeChatStatusProvider(wechatConnState)
	handler.SetWeChatLogoutHook(func(botID string) {
		if err := wechat.ClearSyncBuf(botID); err != nil {
			slog.Warn("wechat: clear sync buf on logout failed", slog.String("err", err.Error()))
		}
	})
	if cfg.PushMode == pushModeWeChat && cfg.WeChat.BotToken != "" {
		wechatMgr := wechat.NewManager(&cfg.WeChat)
		wechat.SetManager(wechatMgr)
		if err := wechatMgr.Start(); err != nil {
			slog.Warn("WeChat push failed to start", slog.String("err", err.Error()))
		} else {
			slog.Info("WeChat push enabled")
		}
	} else if cfg.PushMode == pushModeWeChat {
		slog.Info("WeChat push selected but not logged in; scan the QR code in settings")
	}
	defer func() {
		wechatLogin.CancelAll()
		feishuSetup.CancelAll()
		if mgr := wechat.GetManager(); mgr != nil {
			mgr.Stop()
		}
	}()

	// Initialize file watcher for auto-refresh (non-critical — continue on failure)
	// Idle live-share rooms are in-memory and have no other cleanup path: a
	// publisher that vanished without a clean socket close would otherwise hold
	// one of the maxLiveRooms slots forever.
	pluglive.StartLiveShareReaper()

	if err := filewatch.InitFileWatcher(); err != nil {
		slog.Warn(
			"file watcher not available, auto-refresh disabled",
			slog.String("err", err.Error()),
		)
	} else {
		defer filewatch.StopFileWatcher()
	}

	// Initialize WS event manager
	ws.InitManager()
	dingtalk.RegisterClientChecker(ws.GetManager())
	feishu.RegisterClientChecker(ws.GetManager())
	wechat.RegisterClientChecker(ws.GetManager())
	webhook.RegisterClientChecker(ws.GetManager())
	handler.SetWebhookTester(func(ctx context.Context, cfg handler.WebhookTestConfig) error {
		return webhook.TestSend(ctx, model.WebhookConfig{
			URL:            cfg.URL,
			Method:         cfg.Method,
			Format:         cfg.Format,
			Body:           cfg.Body,
			Headers:        cfg.Headers,
			TimeoutSeconds: cfg.TimeoutSeconds,
		})
	})

	// 模型发现放到后台：探测会 fork 各家 CLI（antigravity 未登录时挂满超时），
	// 串行约 18s。这里必须晚于 ws.InitManager，否则广播时 Manager 还没建好。
	//
	// withAgentsLock 用 handler.WithConfigLock：后台重载会替换 model.Agents/
	// AgentList，而 HTTP handler 在同一把锁下读写它们。
	model.StartModelDiscoveryAsync(store.WriteDB(), handler.WithConfigLock, func() {
		ws.GetManager().BroadcastEvent(ws.ServerMessage{
			Type:  ws.MessageTypeEvent,
			ID:    ws.GenerateEventID(),
			Event: "agents_updated",
		})
	})

	// Initialize cluster worker (on-demand, no cron) — must be after ws.InitManager()
	mgr := ws.GetManager()
	if mgr != nil {
		rag.StartClusterWorker(mgr.StreamHub())
		// Rebuild coordinator: all three rebuild kinds re-segment/re-embed/re-chunk
		// in the background (a full re-segmentation takes minutes on a large
		// store), so they must run off the request path.
		rag.StartRebuildCoordinator(mgr.StreamHub())
	}

	// Register WS chat stream callbacks (breaks import cycle between ws and service)
	ws.OnSubscribe = func(mgr *ws.Manager, clientID, sessionID string) {
		hub := mgr.StreamHub()
		hub.EmitACPStateEvents(clientID, sessionID)
		// Re-emit the live run's question + stream_start so a client that
		// subscribed mid-flight can render the reply under its own question.
		// The frontend drains its buffered content events only on stream_start,
		// so skipping this leaves a mid-flight subscriber with an empty reply.
		// See EmitLiveRunStateToClient for why the order matters.
		if service.IsSessionRunning(sessionID) {
			hub.EmitLiveRunStateToClient(clientID, sessionID)
		}
	}
	ws.OnCancelSession = service.CancelSession
	// A page that goes away (reload, close, network drop) takes its browser
	// claim with it. Without this the claim outlives the page: the server skips
	// "wake a client and open the tab" and pushes the command to a page that
	// no longer exists, so the model waits out the full 60s timeout instead of
	// the tab simply opening.
	ws.OnClientDisconnected = plugbrowser.Default().Release

	// Inject DB context state usage fallback into StreamHub (breaks import cycle).
	// Both UsageStatePersist and ContextStateUsage are type aliases of ai.UsageState,
	// so direct assignment is safe — no manual field mapping needed.
	ws.GetManager().StreamHub().SetGetContextStateUsageFunc(func(sessionID string) *ws.ContextStateUsage {
		ctxState := service.GetContextState(sessionID)
		if ctxState == nil || ctxState.Usage == nil {
			return nil
		}
		return ctxState.Usage
	})

	// Inject the lookup behind the subscribe-time live-run recovery emit
	// (breaks import cycle between ws and service).
	ws.GetManager().StreamHub().SetStreamStateLookupFunc(service.GetLiveRunStates)

	// Inject pending_events write-ahead for user_message events (breaks import
	// cycle between ws and service). StreamHub.Emit stores user_message before
	// broadcast so offline clients can recover them after reconnect.
	ws.GetManager().StreamHub().SetEventStoreFunc(service.StoreNotifiableEvent)

	// Per-session ordered stream delivery + the integrity hooks internal/ai asks
	// for (must-deliver classification, subscriber presence). Must be installed
	// before any turn starts: once a session has a sender, EVERY event of that
	// session goes through it, so the frames and their stream_seq stay in order.
	ws.ActivateStreamIntegrity(ws.GetManager().StreamHub())

	// Push system-resource metrics over WS while (and only while) a client
	// declares interest. Started after ws.InitManager so GetManager is non-nil.
	metricspusher.StartMetricsPusher()

	// MCP 危险动作的确认通道：退出时让等待中的确认立刻返回「服务端正在退出」，
	// 而不是让 MCP 进程干等到 2 分钟超时。
	defer confirm.Default().Close()
	// 凭证请求卡也登记在同一张表里（secretrequest 只取消自己开的那几张卡；
	// 表的关闭由上面的 confirm.Broker.Close 负责，这里不重复关）。defer 是后进
	// 先出，所以这个先跑：卡片按自己所属的会话取消，再关整张表。
	defer secretrequest.Default().Close()
	// 确认卡要落在「它所属的那个会话」里：会话归属按 请求头 > 该专家唯一在跑
	// 的会话 > 主进程唯一在跑的会话 三条来源算，归不到就拒绝（见 confirm/attribution.go）。
	confirm.SetSessionExists(func(sessionID string) bool {
		_, ok := service.GetSessionProjectPathAny(sessionID)
		return ok
	})
	// 卡片登记时记下「开它的那一回合」：回合收尾只按这个归属收自己的卡，
	// 并行群聊里成员的卡不会被兄弟成员收走，回合结束后才到的权限请求（后台
	// 任务）没有归属、留给用户答（见 internal/cardreq 与 service.cancelTurnCards）。
	cardreq.SetOwnerLookup(service.CurrentTurnOwner)
	confirm.SetRunningSessionsLookup(service.RunningSessionsForConfirm)
	// 无人值守（定时任务、工作流无人值守运行、单聊/群聊的无人值守开关）时
	// 需确认的 MCP 动作一律直接拒绝：没人守着，弹卡也等不到人。
	confirm.SetSessionUnattendedLookup(service.SessionIsUnattended)
	// 确认弹窗里要写清动的是哪个任务（「每日备份」每天 18:00）。
	confirm.SetTaskLookup(service.GetTaskByID)
	// 确认弹窗里要写清运行的是哪个工作流（「工作流「发布流程」」）。
	confirm.SetWorkflowNameLookup(plugworkflow.GetWorkflowName)
	// 确认弹窗里要写清删的是哪条待办（「待办「xxx」」）。
	confirm.SetTodoTitleLookup(func(id int64) (string, error) {
		t, err := plugtodo.GetTodoTitle(id)
		if err != nil {
			return "", err
		}
		return t, nil
	})
	// 确认弹窗里要写清删的是哪条记忆（「记忆「主题」」）。
	confirm.SetMemorySubjectLookup(selfimprove.FindMemorySubject)
	// 改知识库是危险动作：弹窗要说出动的是哪个库、哪份文档，而不是只给路径。
	confirm.SetKBCollectionLookup(func(id int64) (string, bool) {
		c, err := kb.GetCollection(id)
		if err != nil || c == nil {
			return "", false
		}
		return c.Name, true
	})
	confirm.SetKBDocumentLookup(func(id int64) (string, bool) {
		d, err := kb.GetDocument(id)
		if err != nil || d == nil {
			return "", false
		}
		return d.Title, true
	})
	// 改 MCP 服务列表是整段替换，确认弹窗要能说出这次会删掉哪个服务。
	confirm.SetMCPServerNamesLookup(func() []string {
		servers := model.MCPServersSnapshot()
		names := make([]string, 0, len(servers))
		for _, s := range servers {
			names = append(names, s.Name)
		}
		return names
	})
	// 内置工具开关同样是整表替换（模型每次把还启用的几十个名字一起发来），确认弹窗
	// 要跟当前生效的开关做差分，才说得出这次开了/关了哪个（见 confirm.detail）。
	// EnabledSnapshot 只读不建文件；读不出来返回 nil，弹窗退回只说规模。
	confirm.SetMCPToolSwitchesLookup(func() map[string]bool {
		enabled, err := mcpserver.EnabledSnapshot(model.DataDir)
		if err != nil {
			return nil
		}
		return enabled
	})
	// 删除一条端口映射是危险动作：弹窗要说出删的是哪条（名字 + 目标主机）。
	// 查不到映射（并发删除）时弹窗退回 localPort，不影响拦截本身。
	confirm.SetPortMappingLookup(func(localPort int) (model.ForwardedPort, bool) {
		if portregistry.ProxyService == nil {
			return model.ForwardedPort{}, false
		}
		for _, p := range portregistry.ProxyService.ListPorts() {
			if p.LocalPort == localPort {
				return p, true
			}
		}
		return model.ForwardedPort{}, false
	})

	// 扫描桥接器所在网段是危险动作：弹窗要说出是哪台桥接器（名字）。
	confirm.SetDeviceLookup(func(deviceID string) (string, bool) {
		d, err := deviceaccess.GetDevice(deviceID)
		if err != nil || d.Name == "" {
			return "", false
		}
		return d.Name, true
	})

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	// Wire up the restart function for POST /api/config/restart
	// The sentinel process approach: launch a watcher that starts a new process
	// after this one exits, then trigger graceful shutdown.
	handler.SetRestartFunc(makeRestartFunc(selfSignalInterrupt))

	// Wire up the upgrade service functions
	// upgradeShutdownFunc: just graceful shutdown, no sentinel.
	// The upgrade-replace subprocess handles restarting after replacing the binary.
	upgrade.SetUpgradeShutdownFunc(selfSignalInterrupt)
	upgrade.SetUpgradeIsSupervised(handler.IsRunningUnderSupervisor)

	// upgradeRestartFunc: restart without replacing the binary. Used by the
	// version short-circuit when the wanted binary is already on disk.
	// Reuses the config-restart path (supervisor-aware sentinel).
	upgrade.SetUpgradeRestartFunc(makeRestartFunc(selfSignalInterrupt))

	// Clean up stale temp directories from previous upgrade attempts
	upgrade.CleanStaleUpgradeTempDirs()

	// Wire up the hot-reload reconfigure function for config PATCH.
	// Called by applyHotReloadGlobals() after each successful patch.
	handler.SetReconfigureFunc(func() { hotReloadReconfigure(port) })

	// Wire up the Bing wallpaper worker: the handler persists fetch outcomes
	// (it owns the config mutex + YAML writer) and can request an immediate
	// fetch when the user hits "sync now".
	wallpaper.SetPersistBingStateFn(handler.PersistBingWallpaperState)
	handler.SetTriggerBingSyncFunc(wallpaper.TriggerBingSync)
	wallpaper.StartBingWallpaperWorker()

	// Wire up the user-message command renderer for GROUP host prompts. The
	// templates live in the handler package (OpenAPI-rendered), and the group
	// orchestrator is in service, which cannot import handler — so the renderer
	// is injected here (same pattern as SetPersistBingStateFn). Only the
	// explicit "#skill" reference remains; the old /cb-* commands now go
	// through MCP tools.
	service.SetRenderGroupCommandFn(handler.RenderSkillInjection)

	// Cross-agent skill discovery: scan every agent's native skill directory
	// (plus the user's own directory and cloned git repos) so a skill installed
	// for one agent is visible to all of them. The handler owns the config
	// mutex + YAML writer, so it persists the sync outcome.
	skill.SetPersistSyncStateFn(handler.PersistSkillSyncState)
	// Project-scoped skill repos are found by project id, so the skill package
	// needs a path→id lookup. Injected here to keep that package free of the
	// store dependency.
	skill.SetProjectIDResolver(func(path string) (int64, bool) {
		id, ok, err := store.ProjectIDByPath(path)
		return id, ok && err == nil
	})
	skill.StartGitSyncWorker()

	// 技能清单清理：每次扫描之后把「已经不存在于任何来源的技能名」从所有
	// 专家的技能清单里摘掉。技能没有单一删除入口（目录 / Git 仓库 / 市场
	// 三条路），扫描是它们唯一的共同终点。
	skill.RegisterSkillPruner(func(exists func(string) bool) {
		if _, err := agentstore.PruneSkillNames(exists); err != nil {
			slog.Warn("skill: prune agent skill checklists failed", "err", err)
		}
	})
	// 项目技能也算「存在」：它们会被写进 skill_allow，但不在全局技能表里。
	// 没有这个回调，清理会把用户的项目技能勾选当垃圾删掉。
	skill.RegisterProjectPathsForPrune(func() []string {
		items, err := service.ListAllProjects()
		if err != nil {
			slog.Warn("skill: list projects for checklist cleanup failed", "err", err)
			return nil
		}
		paths := make([]string, 0, len(items))
		for _, it := range items {
			if it.Path != "" {
				paths = append(paths, it.Path)
			}
		}
		return paths
	})

	// Protocols is assigned below, once `scheme` is known: it must enable
	// HTTP/1.1 explicitly (the WebSocket endpoints need http.Hijacker, which
	// h2 lacks) alongside the h2 variant matching this deployment.
	srv := &http.Server{Handler: mux}

	// Resolve TLS config and scheme before banner.
	// This also logs the HTTP/TLS mode so those slog lines appear
	// *before* the banner and don't visually disrupt it.
	scheme := schemeHTTP
	tlsCertFile := ""
	tlsKeyFile := ""
	if certs, ok := model.ResolveTLSCerts(cfg.TLS.CertDir); ok {
		tlsCertFile = certs.CertFile
		tlsKeyFile = certs.KeyFile
		scheme = schemeHTTPS
		slog.Info("starting with TLS", slog.String("dir", cfg.TLS.CertDir), slog.String("cert", tlsCertFile))
	} else {
		if cfg.TLS.CertDir != "" {
			slog.Info("no valid TLS cert found in cert dir, starting with HTTP", slog.String("dir", cfg.TLS.CertDir))
		} else {
			slog.Info("starting with HTTP")
		}
	}
	// Let the handler pin the certificate THIS listener serves when it writes
	// the add-bridge pairing command: files on disk can be rotated later
	// without a restart taking effect.
	handler.SetServingTLSCert(tlsCertFile)

	// Enable HTTP/1.1 + h2 on the main listener. `scheme` is the same switch
	// that selects ServeTLS/Serve below, so the protocol set always matches
	// how this instance is actually served.
	srv.Protocols = serverProtocols(scheme == schemeHTTPS)

	// Pre-bind the main listener to detect port conflicts BEFORE printing the banner.
	// Without this, PrintBanner shows a password for an instance that immediately fails
	// to bind, confusing users who then see "wrong password" when they connect to
	// whichever process actually holds the port.
	//
	// The bind retries: a restart routinely races the outgoing process for this
	// port, because the old process keeps it until shutdown step 4 (srv.Shutdown)
	// — after the stream-finalize grace. Failing here is fatal (os.Exit(1)), so
	// without the retry a replacement launched during the drain stayed down.
	rawLn, err := listenMainWithRetry(addr, mainListenRetryWindow, mainListenRetryInterval)
	if err != nil {
		slog.Error("failed to listen", slog.String("addr", addr), slog.String("err", err.Error()))
		os.Exit(1)
	}

	// In HTTPS mode the listener speaks TLS only, so a plain http:// request
	// dies in the handshake and never gets a response. Wrap it in the sniffing
	// mux: TLS connections go to srv.ServeTLS unchanged, plaintext ones get a
	// 301 to the https URL on this same port. In HTTP mode the listener is
	// passed through untouched — there is nothing to redirect to.
	mainLn := rawLn
	var redirect *redirectMux
	if scheme == schemeHTTPS {
		redirect, mainLn = newRedirectMux(rawLn, port)
		slog.Info("http→https redirect enabled on the same port", slog.Int("port", port))
	}

	// --- Print startup banner (MUST be the last output before HTTP server starts) ---
	// All subsystem initialization is complete; this is the final summary
	// shown to the operator before the server begins accepting connections.
	// Placed here to avoid being visually disrupted by subsequent slog lines.

	// Build agent info list
	agentInfos := make([]startup.AgentInfo, 0, len(model.AgentList))
	for _, a := range model.AgentList {
		agentInfos = append(agentInfos, startup.AgentInfo{
			Name:   a.Name,
			Models: len(a.Models),
		})
	}

	// Count tasks
	taskCount := scheduler.TaskCount()

	// Determine SSH port. The listener is always on, so the only question is
	// whether it actually came up. Read the handler, not main's local
	// sshServerRef: a bind failure only retracts the handler's publication (see
	// ClearSSHServer), so the local variable stays non-nil and the banner would
	// claim "SSH enabled" even when nothing is listening. Same rationale as
	// releaseSSHPortOnShutdown.
	sshEnabled := false
	sshPort := 0
	if srv := handler.GetSSHServer(); srv != nil {
		sshEnabled = true
		sshPort = srv.Port()
	}

	startup.PrintBanner(startup.BannerConfig{
		Version:         version.Get(),
		Scheme:          scheme,
		Port:            port,
		LocalIPs:        platform.GetLocalIPs(),
		AutoPassword:    autoPassword,
		DataDir:         model.DataDir,
		Agents:          agentInfos,
		SSHEnabled:      sshEnabled,
		SSHPort:         sshPort,
		TTSEngine:       cfg.TTS.Engine,
		RAGAvailable:    rag.GlobalStore != nil,
		TerminalOn:      cfg.Terminal.Enabled,
		TaskCount:       taskCount,
		StartupDuration: time.Since(startTime),
		FrontendMode:    frontend.ModeLabel(),
	})

	// MCP 子进程的令牌：此刻端口已定（可能被 --port / PORT 改过），
	// 令牌文件里的 base_url 才能写对。MCP 子进程每次请求都重读令牌文件，
	// 所以主进程重启换了令牌后，不用重启子进程。
	//
	// 这一步失败必须退出：令牌是 MCP 工具与危险动作确认闸的前提。没有它，
	// 子进程无法回调、确认闸也无法 fail-closed 地校验。启动失败比「起来了
	// 但所有 MCP 工具静默不可用」更容易发现。
	mcpToken, err := mcpserver.GenerateToken()
	if err != nil {
		slog.Error("生成 MCP 令牌失败", slog.String("err", err.Error()))
		os.Exit(1)
	}
	mcpBaseURL := fmt.Sprintf("%s://127.0.0.1:%d", scheme, port)
	if err := mcpserver.WriteTokenFile(model.DataDir, mcpBaseURL, mcpToken); err != nil {
		slog.Error("写入 MCP 令牌文件失败", slog.String("err", err.Error()))
		os.Exit(1)
	}
	middleware.SetMCPToken(mcpToken)

	// Graceful shutdown on SIGINT/SIGTERM
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Opt-in stdin-close shutdown (--exit-on-stdin-close). The desktop shell no
	// longer uses it: its bundled server must outlive the app so phones and
	// browsers keep working, and the shell stops it explicitly instead. Armed
	// only now, after the listeners are bound, so the watcher and the shutdown
	// goroutine below start in an order where the channel already has a reader.
	enableParentPipeExit()

	// shutdownComplete is closed by the shutdown goroutine AFTER every in-flight
	// stream has finalized and the AI processes are reaped. main blocks on it
	// once Serve returns (which only happens after srv.Shutdown, i.e. on the
	// signal path), so the deferred teardown (StopAll + CloseDB) runs only after
	// the last Finalize has written streaming=0 — otherwise CloseDB can fire
	// mid-Finalize and the final content is lost.
	shutdownComplete := make(chan struct{})

	// shutdown waits for in-flight AI streams to finalize before force-killing
	// the AI processes. Total worst-case shutdown latency before HTTP drain is
	// streamFinalizeGrace + acpGracefulExitGrace (8s).
	const (
		// Wait for the active SessionExecutors to finish Finalize (write the
		// streaming=0 completion marker + the last few hundred ms of output).
		// 5s covers the common case (a stream's finalize is near-instant once
		// its done event arrives; the drain loop of queued messages is the
		// slowest part, but it is bounded by channel closure after the AI
		// process exits).
		streamFinalizeGrace = 5 * time.Second
		// After the finalize wait, give ACP agents a grace period to exit
		// cleanly after their prompts are cancelled before SIGKILL.
		acpGracefulExitGrace = 3 * time.Second
		// secondFinalizeGrace bounds the post-cancel finalize wait. Most streams
		// finalize near-instantly once their prompt is cancelled; this is a
		// backstop for stragglers.
		secondFinalizeGrace = 3 * time.Second
	)

	go func() {
		// Two shutdown sources: OS signals (Ctrl+C, systemd, SIGTERM) and an
		// in-process request (the settings panel's restart button). The latter
		// has to be a channel rather than a self-delivered signal because on
		// Windows Go cannot send a non-Kill signal to a process — not even to
		// itself — so the previous implementation silently did nothing there.
		select {
		case <-ctx.Done():
		case <-shutdownRequests:
		}
		slog.Info("received shutdown signal, draining connections...")

		// 0. Release the SSH tunnel port FIRST.
		//
		// The SSH listener is otherwise closed by the deferred
		// sshServerRef.Close() registered earlier in main(), and defer is LIFO:
		// it runs after every other teardown — terminal sessions (up to ~4s
		// each), the HTTP drain, the ACP grace period. The replacement process
		// is launched as soon as the MAIN port is free, so it reached the SSH
		// port while this process still held it, lost the bind, and (before
		// listenWithRetry existed) never listened again.
		//
		// Closing here decouples the SSH port from the unrelated teardown
		// below: it is free within milliseconds of the shutdown signal, long
		// before the replacement can start. The deferred Close still runs and
		// is a no-op (closeOnce).
		releaseSSHPortOnShutdown()
		lanscanbroker.Default().Close()
		// Wake every device-broker waiter (probe/scan/stream handshakes) now,
		// not at the HTTP drain timeout: a shutdown must not leave a request
		// hanging on a device channel that is about to die with the process.
		deviceaccess.DefaultBroker().Close()
		// Same for the browser tunnel hub: close every live tunnel so a
		// shutdown does not leave target sockets (and their pump goroutines)
		// hanging while the process is going away.
		browserproxy.Default().Close()
		// Release the embedded meeting TCP relay listener as well: it is
		// normally bound only while a meeting is in progress, but a restart
		// while one is running must not leave the port held by the outgoing
		// process (same reasoning as the SSH port above).
		liveturn.Stop()

		// Record the shutdown BEFORE cancelling anything: CancelAllSessions only
		// reaches the runners that exist right now, so a worker that claims a
		// session afterwards would run while the DB is closing (leaving a fresh
		// streaming=1 row and a duplicate resume on the next boot). Background
		// workers that can start new work check this flag. It also has to be set
		// BEFORE CancelAllRunning/CancelAllSessions: the workflow engine reads it
		// to tell a restart interrupt (paused · restart, resumable on boot) from
		// a user cancel (cancelled, never resumed).
		service.MarkShuttingDown()
		// 1. Cancel running tasks and all interactive session contexts
		//    so their executors can finalize. Must happen before the stream waits,
		//    or an executor kept alive by a long-running prompt would never reach
		//    Finalize before the DB closes. CancelAllSessions unblocks CLI streams
		//    (their process stays alive; ctx.Done() makes the event loop exit and
		//    Finalize run) and ACP prompts.
		if service.GlobalScheduler != nil {
			service.GlobalScheduler.CancelAllRunning()
		}
		service.CancelAllSessions()

		// 2. Force a final flush of every actively streaming session BEFORE
		//    draining HTTP connections: a restart mid-stream then keeps all but
		//    the last few hundred ms of AI output (including thinking) instead
		//    of losing the tail.
		service.FlushStreamingNow()

		// 3. Wait for active streams to finish finalizing. FlushStreamingNow
		//    only snapshots the streaming row; the streaming=0 completion marker
		//    and the last rate-limit-window of output are written by Finalize.
		//    Give the AI goroutines time to run Finalize before we cancel their
		//    prompts and kill the AI processes.
		streamCtx, streamCancel := context.WithTimeout(context.Background(), streamFinalizeGrace)
		service.WaitStreamsDrained(streamCtx)
		streamCancel()

		// 4. Drain HTTP connections so no new request can create a
		//    connection/stream after the snapshot below.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Drain the HTTP server FIRST, then stop the mux. Order matters: the mux
		// owns the raw listener that srv.ServeTLS is blocked on, so closing the
		// mux first makes Serve return "use of closed network connection" —
		// which is NOT http.ErrServerClosed, so the main goroutine logs "server
		// failed" and calls os.Exit(1) on every clean shutdown. Draining first
		// lets Shutdown set its closed flag and Serve return ErrServerClosed.
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("server shutdown error", slog.String("err", err.Error()))
		}
		// Now free the port. srv.Shutdown only closes connections it accepted
		// itself; anything still being sniffed (no bytes sent yet) is invisible
		// to it, and the raw listener is not its to close — the chanListener
		// handed to srv has a no-op Close. redirect.Close() closes both.
		if redirect != nil {
			if err := redirect.Close(); err != nil {
				slog.Warn("redirect mux close failed", slog.String("err", err.Error()))
			}
		}
		// 5. Cancel any remaining in-flight prompts so their executors exit the
		//    event loop and run Finalize (streaming=0). Do this AFTER the HTTP
		//    drain so no new prompt can start while we reap.
		ai.GetACPConnManager().GracefulStopAll(acpGracefulExitGrace)

		// 6. Wait again for the executors unblocked by the prompt cancellations
		//    to finish Finalize before we proceed to teardown (deferred StopAll
		//    + CloseDB). This is the wait that actually catches the data.
		secondCtx, secondCancel := context.WithTimeout(context.Background(), secondFinalizeGrace)
		service.WaitStreamsDrained(secondCtx)
		secondCancel()

		// 7. Close cached MCP connections. Every turn that could use one has
		//    finished or been cancelled by now, so this only reaps idle servers.
		//    Without it, stdio MCP children outlive the process that started
		//    them (npx/uvx interpreters keep running).
		mcp.CloseAllSessions()

		slog.Info("shutdown drain complete")
		close(shutdownComplete)
	}()

	// Resume the sessions the previous process exit interrupted. InitDB already
	// recorded them (a streaming=1 row at startup is an exact "died mid-turn"
	// signal) and rewrote those rows to "cancelled + restart warning"; this
	// starts one follow-up turn per session asking the AI to re-evaluate and
	// continue, so a long task survives a restart without the user pressing
	// "continue" by hand.
	//
	// Deliberately started HERE, not next to the other workers: the point of its
	// delay is to give clients time to reconnect and re-subscribe, which is only
	// meaningful once the listener is bound. Starting it earlier would count the
	// delay against the rest of the startup tail (DingTalk/Feishu handshakes, the
	// file watcher walk, TLS parsing) and could begin streaming before the port
	// even accepts connections — the resumed reply would then land in the DB with
	// nothing rendering it live.
	//
	// Gated on the same switch as abnormal-end auto-continue
	// (chat.auto_continue_enabled): resuming spends tokens without the user
	// asking, so it must be an opt-in.
	service.StartRestartResume()

	// Scheduled-task runs interrupted by the same restart. Kept separate from the
	// call above because they resume at the execution level (same session, same
	// execution row, same task) rather than as an interactive turn — see
	// internal/service/task_restart_resume.go.
	service.StartTaskRestartResume()

	// Workflow runs interrupted by the same restart (paused · wait_reason=restart):
	// the engine writes that pause on a graceful shutdown, markRunningRunsPaused
	// fills in hard-kill leftovers. Resumed through ResumeRun (short "continue"
	// prompt, succeeded nodes keep their output), gated on the same switch.
	plugworkflow.StartRestartResume()

	// Register this instance with the enterprise config center and keep its
	// heartbeat going. No-op when no config center is configured.
	handler.StartConfigCenterHeartbeat()

	// Start HTTP server using the pre-bound listener (blocking)
	if scheme == schemeHTTPS {
		if err := srv.ServeTLS(mainLn, tlsCertFile, tlsKeyFile); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", slog.String("err", err.Error()))
			os.Exit(1)
		}
	} else {
		if err := srv.Serve(mainLn); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", slog.String("err", err.Error()))
			os.Exit(1)
		}
	}
	// The HTTP server has stopped accepting connections, but the shutdown
	// goroutine may still be waiting on streams to finalize. Block here so the
	// deferred teardown (StopAll, CloseDB) does not run until Finalize has
	// written streaming=0 — this is the durability guarantee for graceful stop.
	<-shutdownComplete
	slog.Info("server stopped")
}

// registerPlugins 登记全部服务端功能。
//
// 注册点已经不在本文件：每个功能在 internal/plugin/<id> 里自己声明
// （ID / 路由 / 配置字段 / 生命周期 / 开关效果），internal/plugin/all 负责
// 汇总，这里只调一次。加一个功能不必再改 main.go。
//
// 为什么参数是 port：终端 Manager 需要服务端口，init() 拿不到构造参数，
// 所以走显式的 RegisterAll(port) 而不是各插件 init() 自注册。
//
// Enabled 必须读**实时值**（model.ConfigInstance / model.TasksEnabled 这类
// 包级全局），不能读启动时的快照：热更新会在进程生命周期内改它，读快照会让
// "关掉邮件"只对重启后的进程生效。这条约束现在由各插件包自己遵守。
//
// Section 只声明 config.yaml 的段名，PATCH 白名单仍然手写——反射派生白名单
// 等于把安全边界交给反射，守卫测试会检查该段下每个 yaml 字段都在白名单里。
func registerPlugins(port int) {
	// 具体有哪些功能、各自管哪些路由与配置，全在 internal/plugin/<id> 里。
	// 加一个功能：建那个包，再在 internal/plugin/all 里加一行。
	pluginall.RegisterAll(port)
	// 待办到期提醒走现有的应用通知路径：写入 notifications（kind=app、
	// event_type=todo_due），广播与 IM 推送由 StoreNotification 自己完成。
	// 必须在这里注入——startPlugins 会立刻拉起 todo 的提醒 worker 并先查
	// 一次，注入晚了那一次补提醒就丢了。
	plugtodo.SetNotifier(func(n plugtodo.DueNotice) bool {
		return service.StoreNotification(service.NotificationRecord{
			EventID:   n.EventID,
			Kind:      service.NotificationKindApp,
			EventType: n.EventType,
			Title:     n.Title,
			Body:      n.Body,
			ProjectID: n.ProjectID,
			SubjectID: n.SubjectID,
		})
	})
}

// ── 插件生命周期 ──────────────────────────────────────────────────────────
//
// 每个插件自己声明 Start / Stop / Reconfigure，这里只负责"什么时候调"。
// 三条规则：
//   - 启动：遍历注册表，只启动**已启用**的（关掉的功能不该占常驻 goroutine）；
//   - 关闭：反向遍历（后启动的先停），Stop 必须幂等；
//   - 热更新：开关翻转 → Start/Stop，开关没变 → Reconfigure。
//
// 为什么要一张表来判断"翻转"：Enabled() 读的是**新**配置，插件自己回答不了
// "上一刻我是不是开着"。表只在真正 Start/Stop 时更新，与实际的 goroutine
// 同源，所以不会出现"以为在跑其实没跑"。
var (
	pluginRunningMu sync.Mutex
	pluginRunning   = map[string]bool{}
)

func markPluginRunning(id string, running bool) {
	pluginRunningMu.Lock()
	defer pluginRunningMu.Unlock()
	if running {
		pluginRunning[id] = true
		return
	}
	delete(pluginRunning, id)
}

func pluginIsRunning(id string) bool {
	pluginRunningMu.Lock()
	defer pluginRunningMu.Unlock()
	return pluginRunning[id]
}

// startPlugins 启动所有已启用插件的后台资源。
func startPlugins(cfg model.Config) {
	for _, p := range plugins.All() {
		if p.Start == nil || !p.IsEnabled() {
			continue
		}
		p.Start(cfg)
		markPluginRunning(p.ID, true)
	}
}

// stopPlugins 反向停掉全部插件（后启动的先停）。
func stopPlugins() {
	all := plugins.All()
	for i := len(all) - 1; i >= 0; i-- {
		p := all[i]
		if p.Stop == nil {
			continue
		}
		p.Stop()
		markPluginRunning(p.ID, false)
	}
}

// syncPluginLifecycle 在热更新后把开关变化映射成起停，否则只调 Reconfigure。
//
// 它跑在 applyHotReloadGlobals 里（配置写盘**之前**），所以这里只允许做可逆的
// 事：起停 goroutine / 重建 manager。不可逆的"关闭即撤销"由 handler 在写盘
// 成功之后调 Plugin.OnDisable。
func syncPluginLifecycle(cfg model.Config) {
	for _, p := range plugins.All() {
		if p.Start == nil && p.Stop == nil && p.Reconfigure == nil {
			continue
		}
		enabled := p.IsEnabled()
		running := pluginIsRunning(p.ID)
		switch {
		case p.Start != nil && enabled && !running:
			p.Start(cfg)
			markPluginRunning(p.ID, true)
		case p.Stop != nil && !enabled && running:
			p.Stop()
			markPluginRunning(p.ID, false)
		case p.Reconfigure != nil:
			p.Reconfigure(cfg)
		}
	}
}

// hotReloadReconfigure is called by applyHotReloadGlobals() after a successful
// config PATCH to reconfigure subsystems that support hot-reload.
// It recreates TTS provider, TTS summarizer, and reconfigures terminal.
func hotReloadReconfigure(port int) {
	cfg := model.ConfigInstance

	// --- TTS: recreate speech provider if engine or sub-config changed ---
	ttsProvider := newTTSProvider(cfg)
	handler.SetSpeechProvider(ttsProvider)
	slog.Info("hot-reload: TTS provider reconfigured", slog.String("engine", cfg.TTS.Engine))

	// --- STT: recreate provider on config change ---
	sttProvider := newSTTProvider(cfg)
	handler.SetSTTProvider(sttProvider)
	slog.Info("hot-reload: STT provider reconfigured", slog.String("provider", cfg.STT.Provider))

	// --- Summarize: reconstruct TTS summarizer ---
	// Re-apply the text-processing globals first: the reconstructed summarizer
	// (esp. AutoSummarizer) reads them at request time, so a changed
	// auto_junk_ratio / inline_code_max_len must land before the swap.
	summarize.InlineCodeMaxLen = cfg.TTS.InlineCodeMaxLen
	summarize.MaxSummarizeRunes = cfg.TTS.MaxSummarizeRunes
	summarize.AutoJunkRatio = cfg.Summarize.AutoJunkRatio
	ttsSummarizer := newTTSSummarizer(cfg)
	handler.SetSummarizer(ttsSummarizer)

	// --- SSH/Port-Forward: reconfigure or toggle enabled ---
	hotReloadSSH(cfg, port)

	// --- RAG: reconfigure embedder, indexer, cleanup worker ---
	rag.Reconfigure(cfg.RAG)

	// --- Feature plugins: flip Start/Stop on a switch change, else Reconfigure ---
	//
	// This covers terminal (manager up/down), mail (sync worker), forge (poller)
	// and kb (indexer, sharing the embedder settings reconfigured just above).
	// The destructive half of a disable — clearing forge bindings, revoking share
	// links — is NOT here: it runs after the config write succeeds (see
	// handler.applyPluginDisableEffects).
	syncPluginLifecycle(cfg)

	// --- Session cleanup: reconfigure deleted-session retention worker ---
	service.ReconfigureSessionCleanup(cfg)

	// --- Upload cleanup: apply a changed retention policy without a restart ---
	uploadcleanup.ReconfigureUploadCleanup(cfg)

	// --- DingTalk: reconfigure or toggle enabled ---
	hotReloadDingTalk(cfg)
	hotReloadFeishu(cfg)
	hotReloadWeChat(cfg)
}

// hotReloadDingTalk reconfigures or toggles the DingTalk push subsystem on hot-reload.
func hotReloadDingTalk(cfg model.Config) {
	mgr := dingtalk.GetManager()

	if cfg.PushMode == "dingtalk" && cfg.DingTalk.AppKey != "" && cfg.DingTalk.AppSecret != "" {
		if mgr != nil {
			// Manager is running — try in-place reconfigure
			result := mgr.Reconfigure(&cfg.DingTalk)
			if result.NeedsRestart {
				// Credentials or enabled changed — stop old + start new
				mgr.Stop()
				dingtalk.SetManager(nil)
				newMgr := dingtalk.NewManager(&cfg.DingTalk)
				if err := newMgr.Start(); err != nil {
					slog.Warn("hot-reload: DingTalk restart failed", slog.String("err", err.Error()))
					handler.AddHotReloadWarning(fmt.Sprintf("DingTalk: %s", err.Error()))
				} else {
					dingtalk.SetManager(newMgr)
					slog.Info("hot-reload: DingTalk restarted (credentials changed)")
				}
			} else {
				slog.Info("hot-reload: DingTalk reconfigured (in-place update)")
			}
		} else {
			// DingTalk was disabled, now enabled — create new Manager
			newMgr := dingtalk.NewManager(&cfg.DingTalk)
			if err := newMgr.Start(); err != nil {
				slog.Warn("hot-reload: DingTalk failed to start", slog.String("err", err.Error()))
				handler.AddHotReloadWarning(fmt.Sprintf("DingTalk: %s", err.Error()))
			} else {
				dingtalk.SetManager(newMgr)
				slog.Info("hot-reload: DingTalk enabled")
			}
		}
	} else {
		// DingTalk should be disabled
		if mgr != nil {
			mgr.Stop()
			dingtalk.SetManager(nil)
			slog.Info("hot-reload: DingTalk disabled")
		}
	}
}

// hotReloadFeishu reconfigures or toggles the Feishu push subsystem on hot-reload.
func hotReloadFeishu(cfg model.Config) {
	mgr := feishu.GetManager()

	if cfg.PushMode == "feishu" && cfg.Feishu.AppID != "" && cfg.Feishu.AppSecret != "" {
		if mgr != nil {
			// Manager is running — try in-place reconfigure
			result := mgr.Reconfigure(&cfg.Feishu)
			if result.NeedsRestart {
				// Credentials or enabled changed — stop old + start new
				mgr.Stop()
				feishu.SetManager(nil)
				newMgr := feishu.NewManager(&cfg.Feishu)
				if err := newMgr.Start(); err != nil {
					slog.Warn("hot-reload: Feishu restart failed", slog.String("err", err.Error()))
					handler.AddHotReloadWarning(fmt.Sprintf("Feishu: %s", err.Error()))
				} else {
					feishu.SetManager(newMgr)
					slog.Info("hot-reload: Feishu restarted (credentials changed)")
				}
			} else {
				slog.Info("hot-reload: Feishu reconfigured (in-place update)")
			}
		} else {
			// Feishu was disabled, now enabled — create new Manager
			newMgr := feishu.NewManager(&cfg.Feishu)
			if err := newMgr.Start(); err != nil {
				slog.Warn("hot-reload: Feishu failed to start", slog.String("err", err.Error()))
				handler.AddHotReloadWarning(fmt.Sprintf("Feishu: %s", err.Error()))
			} else {
				feishu.SetManager(newMgr)
				slog.Info("hot-reload: Feishu enabled")
			}
		}
	} else {
		// Feishu should be disabled
		if mgr != nil {
			mgr.Stop()
			feishu.SetManager(nil)
			slog.Info("hot-reload: Feishu disabled")
		}
	}
}

// hotReloadWeChat reconfigures or toggles the WeChat push subsystem on hot-reload.
//
// Differs from the DingTalk/Feishu versions in one place: selecting the channel
// without credentials is a normal state (not logged in yet), not an error. It
// must NOT start a manager with an empty token, and it must surface a warning so
// the user knows to scan.
func hotReloadWeChat(cfg model.Config) {
	mgr := wechat.GetManager()

	if cfg.PushMode == pushModeWeChat && cfg.WeChat.BotToken != "" {
		if mgr != nil {
			result := mgr.Reconfigure(&cfg.WeChat)
			// A manager that is not running (e.g. it retired after a -14 expiry)
			// must be rebuilt even when the credentials are unchanged: nothing
			// else would ever bring it back, because the in-place branch assumes
			// a live monitor.
			if result.NeedsRestart || !mgr.IsStarted() {
				mgr.Stop()
				wechat.SetManager(nil)
				newMgr := wechat.NewManager(&cfg.WeChat)
				if err := newMgr.Start(); err != nil {
					slog.Warn("hot-reload: WeChat restart failed", slog.String("err", err.Error()))
					handler.AddHotReloadWarning(fmt.Sprintf("WeChat: %s", err.Error()))
				} else {
					wechat.SetManager(newMgr)
					slog.Info("hot-reload: WeChat restarted")
				}
			} else {
				slog.Info("hot-reload: WeChat reconfigured (in-place update)")
			}
		} else {
			newMgr := wechat.NewManager(&cfg.WeChat)
			if err := newMgr.Start(); err != nil {
				slog.Warn("hot-reload: WeChat failed to start", slog.String("err", err.Error()))
				handler.AddHotReloadWarning(fmt.Sprintf("WeChat: %s", err.Error()))
			} else {
				wechat.SetManager(newMgr)
				slog.Info("hot-reload: WeChat enabled")
			}
		}
		wechatNotLoggedInWarned = false
		return
	}

	if cfg.PushMode == pushModeWeChat {
		// Selected but not logged in: stop any stale manager and tell the user
		// to scan, rather than silently doing nothing.
		if mgr != nil {
			mgr.Stop()
			wechat.SetManager(nil)
		}
		// Warn once per transition into this state. This function also runs from
		// TriggerReconfigure (login/logout), and warnings are only drained by the
		// next config PATCH — re-adding it on every reconfigure would surface a
		// "not logged in" toast on every unrelated settings save.
		if !wechatNotLoggedInWarned {
			handler.AddHotReloadWarning(common.T("PushWeChatNotLoggedIn"))
			wechatNotLoggedInWarned = true
		}
		slog.Info("hot-reload: WeChat selected but not logged in")
		return
	}

	if mgr != nil {
		mgr.Stop()
		wechat.SetManager(nil)
		slog.Info("hot-reload: WeChat disabled")
	}
	wechatNotLoggedInWarned = false
}

// wechatNotLoggedInWarned de-duplicates the "selected but not logged in"
// hot-reload warning. hotReloadWeChat also runs from TriggerReconfigure (on
// login/logout), and warnings are only drained by the next config PATCH, so
// re-adding it on every reconfigure would show the toast on unrelated saves.
var wechatNotLoggedInWarned bool

// pushModeWeChat is the push_mode value that selects the WeChat channel.
const pushModeWeChat = "wechat"

// newTTSProvider creates a SpeechProvider from TTS config.
func newTTSProvider(cfg model.Config) speech.SpeechProvider {
	switch cfg.TTS.Engine {
	case "edge":
		return newEdgeTTSProvider(cfg)
	case strOpenAI:
		return newOpenAITTSProvider(cfg)
	case "alibaba":
		return newAlibabaTTSProvider(cfg)
	case "tencent":
		return newTencentTTSProvider(cfg)
	case "volcano":
		return newVolcanoTTSProvider(cfg)
	case "minimax":
		return newMinimaxTTSProvider(cfg)
	default:
		return newEdgeTTSProvider(cfg)
	}
}

func newEdgeTTSProvider(cfg model.Config) *speech.EdgeTTSProvider {
	p := speech.NewEdgeTTSProvider()
	if cfg.TTS.Voice != "" {
		p.Voice = cfg.TTS.Voice
	}
	if cfg.TTS.Speed > 0 {
		ratePercent := int((cfg.TTS.Speed - 1.0) * 100)
		if ratePercent > 0 {
			p.Rate = fmt.Sprintf("+%d%%", ratePercent)
		} else if ratePercent < 0 {
			p.Rate = fmt.Sprintf("%d%%", ratePercent)
		}
	}
	return p
}

// newOpenAITTSProvider builds the OpenAI-compatible TTS provider. Every field
// is user configuration — no defaults are applied here, matching the provider's
// own validate(), so an unconfigured engine fails with a message naming the
// missing config path rather than synthesizing with a guessed model.
func newOpenAITTSProvider(cfg model.Config) *speech.OpenAITTSProvider {
	o := speech.NewOpenAITTSProvider()
	o.BaseURL = cfg.TTS.OpenAI.BaseURL
	o.APIKey = cfg.TTS.OpenAI.APIKey
	o.Model = cfg.TTS.OpenAI.Model
	o.Voice = cfg.TTS.OpenAI.Voice
	// StreamMode is the escape hatch for a compatible server whose model name
	// does not reveal whether it streams SSE or a raw body. It must be copied
	// here: this is the ONLY production construction point (startup and hot
	// reload both go through it), so a missing assignment makes the setting
	// silently inert — the provider keeps the per-model default forever.
	o.StreamMode = cfg.TTS.OpenAI.StreamMode
	if cfg.TTS.Speed > 0 {
		o.Speed = cfg.TTS.Speed
	}
	return o
}

// newAlibabaTTSProvider builds the Alibaba Cloud Model Studio (DashScope)
// provider. Base URL, model and voice all have documented defaults applied by
// model.ApplyDefaults, so only the key is required.
func newAlibabaTTSProvider(cfg model.Config) *speech.AlibabaTTSProvider {
	p := speech.NewAlibabaTTSProvider()
	p.APIKey = cfg.TTS.Alibaba.APIKey
	if cfg.TTS.Alibaba.BaseURL != "" {
		p.BaseURL = cfg.TTS.Alibaba.BaseURL
	}
	if cfg.TTS.Alibaba.Model != "" {
		p.Model = cfg.TTS.Alibaba.Model
	}
	if cfg.TTS.Alibaba.Voice != "" {
		p.Voice = cfg.TTS.Alibaba.Voice
	}
	if cfg.TTS.Speed > 0 {
		p.Speed = cfg.TTS.Speed
	}
	return p
}

// newTencentTTSProvider builds the Tencent Cloud provider. The voice type has
// a catalog default; the SecretId/SecretKey pair is required.
func newTencentTTSProvider(cfg model.Config) *speech.TencentTTSProvider {
	p := speech.NewTencentTTSProvider()
	p.SecretID = cfg.TTS.Tencent.SecretID
	p.SecretKey = cfg.TTS.Tencent.SecretKey
	if cfg.TTS.Tencent.VoiceType > 0 {
		p.VoiceType = cfg.TTS.Tencent.VoiceType
	}
	if cfg.TTS.Speed > 0 {
		p.Speed = cfg.TTS.Speed
	}
	return p
}

// newVolcanoTTSProvider builds the Volcano Engine (Doubao) provider. Resource
// id and speaker have defaults; the API key is required.
func newVolcanoTTSProvider(cfg model.Config) *speech.VolcanoTTSProvider {
	p := speech.NewVolcanoTTSProvider()
	p.APIKey = cfg.TTS.Volcano.APIKey
	if cfg.TTS.Volcano.ResourceID != "" {
		p.ResourceID = cfg.TTS.Volcano.ResourceID
	}
	if cfg.TTS.Volcano.Voice != "" {
		p.Voice = cfg.TTS.Volcano.Voice
	}
	if cfg.TTS.Speed > 0 {
		p.Speed = cfg.TTS.Speed
	}
	return p
}

// newMinimaxTTSProvider builds the MiniMax provider. Base URL, model and voice
// have documented defaults; the API key is required.
func newMinimaxTTSProvider(cfg model.Config) *speech.MinimaxTTSProvider {
	p := speech.NewMinimaxTTSProvider()
	p.APIKey = cfg.TTS.Minimax.APIKey
	p.GroupID = cfg.TTS.Minimax.GroupID
	if cfg.TTS.Minimax.BaseURL != "" {
		p.BaseURL = cfg.TTS.Minimax.BaseURL
	}
	if cfg.TTS.Minimax.Model != "" {
		p.Model = cfg.TTS.Minimax.Model
	}
	if cfg.TTS.Minimax.Voice != "" {
		p.Voice = cfg.TTS.Minimax.Voice
	}
	if cfg.TTS.Speed > 0 {
		p.Speed = cfg.TTS.Speed
	}
	return p
}

// buildAISummarizer creates an LLM summarizer for ONE scene (场景).
// Returns nil when that scene's model is not configured.
//
// The scene is passed in rather than read from config here so the caller cannot
// accidentally build the TTS summarizer from another scene's model — the
// resolution (scene → its own entry → 通用辅助模型) happens in
// model.ResolveHelperModelConfig, which needs no Config argument and reads the
// live ConfigInstance.
//
// The gate is SummaryConfigured, so both supported shapes work: a bound provider
// row (what the settings page writes) and the endpoint block left in
// helper_model.api by an older config.
//
// It resolves the model through the provider registry, so it may only be called
// after service.LoadProvidersIntoMemory — see the SetSummarizer call site.
func buildAISummarizer(task model.SummaryTask) summarize.Summarizer {
	cfg := model.ResolveHelperModelConfig(task)
	baseURL, _, format, ok := cfg.SummaryEndpoint()
	if !ok {
		return nil
	}
	s := summarize.NewAISummarizer(cfg)
	if s == nil {
		return nil
	}
	slog.Info(
		"ai summarizer configured",
		slog.String("scene", string(task)),
		slog.String("format", summarize.ResolveFormat(baseURL, format)),
		slog.String("base_url", baseURL),
		slog.String("model", cfg.SummaryModel()),
	)
	return s
}

// newTTSSummarizer creates a TTS summarizer from config. It is the ONLY
// construction point — startup and hot-reload both call it, deliberately.
//
// They used to be two copies of the same switch, and only the hot-reload copy
// degraded gracefully: with tts_backend "api" and no resolvable summary model
// the startup copy called os.Exit(1), killing the process before it listened.
// That state is reachable without hand-editing: the settings page allows
// switching to "api" before a model is bound (one field per autosave). A dead
// process also means no UI to fix the config, so degrading to the simple
// cleaner is strictly better than refusing to boot.
func newTTSSummarizer(cfg model.Config) summarize.Summarizer {
	switch cfg.Summarize.TTSBackend {
	case "", summarizeBackendSimple:
		return summarize.NewSimple()
	case summarizeBackendAPI:
		s := buildAISummarizer(model.SummaryTaskTTSSummary)
		if s == nil {
			slog.Error("summarize.tts_backend is \"api\" but no summary model is configured, falling back to simple (bind a provider in settings)")
			return summarize.NewSimple()
		}
		return s
	case summarizeBackendAuto:
		// api may be nil here: auto degrades to simple when no LLM is set.
		api := buildAISummarizer(model.SummaryTaskTTSSummary)
		slog.Info(
			"tts summarizer configured",
			slog.String("backend", summarizeBackendAuto),
			slog.Bool("llm_available", api != nil),
			slog.Float64("auto_junk_ratio", summarize.AutoJunkRatio),
		)
		return summarize.NewAuto(summarize.NewSimple(), api)
	default:
		slog.Warn("unsupported tts_backend, falling back to simple", slog.String("backend", cfg.Summarize.TTSBackend))
		return summarize.NewSimple()
	}
}

// installPortReclaimedHook tells every connected client which local ports the
// idle reaper just reclaimed, so it can drop the local listeners it bound for
// them and refresh the list instead of waiting for the next poll.
//
// Best-effort: the manager may not exist yet (the registry is created before
// ws.InitManager), and a client that misses the event still converges on its
// next /api/proxy/ports read.
func installPortReclaimedHook(reg *portregistry.Registry) {
	if reg == nil {
		return
	}
	reg.SetPortsReclaimedHook(func(localPorts []int) {
		mgr := ws.GetManager()
		if mgr == nil {
			return
		}
		mgr.BroadcastEvent(ws.ServerMessage{
			Type:  ws.MessageTypeEvent,
			ID:    ws.GenerateEventID(),
			Event: "port_mapping_reclaimed",
			Data:  map[string]any{"localPorts": localPorts},
		})
	})
}

// reserveSSHPorts marks ClawBench's own HTTP port as unbindable by reverse port
// mappings, plus the SSH port when SSH is enabled. Called on every
// (re)configuration so a changed SSH port is protected too.
//
// sshPort == 0 means "no SSH port to protect" (SSH disabled). It is
// deliberately NOT expanded to mainPort+1: with SSH off nothing listens there,
// and the h2 tunnel's own guard already hard-denies model.ServerPort+1
// (internal/handler/tunnel_control.go tunnelGuard). mainPort stays reserved
// unconditionally. SetReservedPorts drops p <= 0, so 0 is safe to pass.
func reserveSSHPorts(mainPort, sshPort int) {
	if portregistry.ProxyService == nil {
		return
	}
	portregistry.ProxyService.SetReservedPorts(reservedPortsFor(mainPort, sshPort)...)
}

// startSSHServer publishes and starts an already-created SSH tunnel server.
//
// Publishing happens BEFORE ListenAndServe so handlers can see the port while
// the listener comes up. That ordering means a bind failure must retract the
// publication: the reference is what /api/ssh/info and the port-forward
// connectivity test read, and a reference whose listener never bound makes the
// test dial a dead port and report "SSH tunnel server is not listening on port
// N" for the rest of the process lifetime — the reference is never retried.
// ClearSSHServer is a compare-and-clear, so a concurrent hot-reload that
// installed a successor is not clobbered by this late failure.
//
// Every start path (startup, hot-reload enable, hot-reload port change) goes
// through here so the retraction cannot be forgotten in one of them — the
// hot-reload path had it and the startup path did not, which is exactly how
// the stale-reference bug survived.
func startSSHServer(srv *ssh.Server) {
	handler.SetSSHServer(srv)
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			slog.Error("SSH server failed", slog.String("err", err.Error()))
			handler.ClearSSHServer(srv)
		}
	}()
}

// releaseSSHPortOnShutdown closes the SSH listener at the START of shutdown,
// before any of the slow unrelated teardown runs.
//
// Why it must happen first: the listener is otherwise released by the deferred
// sshServerRef.Close() registered early in main(), and defer is LIFO — it runs
// last, after terminal sessions (up to ~4s each), the HTTP drain and the ACP
// grace period. The replacement process is launched as soon as the MAIN port is
// free, so it reached the SSH port while the outgoing process still held it and
// lost the bind. Releasing here makes the port free within milliseconds of the
// shutdown signal, long before the replacement can start. The deferred Close
// still runs and is a no-op (closeOnce).
//
// The reference is read from the handler, not main's local variable: a
// hot-reload that changed the port or toggled SSH leaves the local one pointing
// at an already-closed server, while the handler holds whichever listener
// currently owns the port.
func releaseSSHPortOnShutdown() {
	if srv := handler.GetSSHServer(); srv != nil {
		srv.Close()
	}
}

// hotReloadSSH reconfigures or toggles the SSH tunnel / port-forward server on
// hot-reload.
//
// The ProxyRegistry it touches is shared with the h2 stream tunnel handlers, so
// this function may never stop or nil it while those handlers are reachable.
// Only the SSH listener is SSH's to own.
func hotReloadSSH(cfg model.Config, port int) {
	sshRef := handler.GetSSHServer()

	// Ensure the shared registry exists. Startup creates it under the same
	// predicate (shouldCreateProxyRegistry), which is now unconditionally true;
	// this guard is kept as a cheap nil check so the h2 handlers can never see
	// a nil registry after a hot-reload.
	if portregistry.ProxyService == nil && shouldCreateProxyRegistry(cfg) {
		portregistry.ProxyService = portregistry.NewProxyRegistry(port)
		installPortReclaimedHook(portregistry.ProxyService)
		slog.Info("hot-reload: proxy registry created (transport now needs it)")
	}
	// The allowed-port whitelist is shared by both transports, so it is
	// refreshed whenever the registry exists — not only on the SSH-enabled path
	// below. (Creating the registry above without applying it would leave
	// NewProxyRegistry's 1024-65535 fallback in force instead of the configured
	// range.)
	if portregistry.ProxyService != nil {
		portregistry.ProxyService.SetAllowedPorts(cfg.PortForward.AllowedPorts)
	}

	// The transport decides whether an SSH listener should exist at all. It is
	// the server-side switch the clients follow, so a PATCH that changes it has
	// to actually start or stop the listener here — otherwise "transport: h2"
	// would only be a hint.
	newPort := cfg.PortForward.Port
	if newPort == 0 {
		newPort = port + 1
	}
	reserveSSHPorts(port, newPort)

	if !shouldListenSSH(cfg) {
		if sshRef != nil {
			sshRef.Close()
			// Unpublish through the compare-and-clear so a concurrently started
			// successor is not stranded with a nil reference.
			handler.ClearSSHServer(sshRef)
			slog.Info("hot-reload: SSH tunnel listener stopped (transport is h2)")
		}
		return
	}

	if sshRef == nil {
		// SSH was disabled (or its listener failed to bind) — start it. The
		// registry already exists (created above if missing); do not create
		// another.
		startSSHServer(ssh.NewServer(cfg.PortForward, port, cfg.Password, portregistry.ProxyService))
		slog.Info("hot-reload: SSH tunnel enabled")
		return
	}

	if sshRef.Port() != newPort {
		// Port changed — close old server, start new one.
		sshRef.Close()
		startSSHServer(ssh.NewServer(cfg.PortForward, port, cfg.Password, portregistry.ProxyService))
		slog.Info("hot-reload: SSH tunnel restarted on new port", slog.Int("port", newPort))
		return
	}

	// Port unchanged — allowed ports were already refreshed above.
	slog.Info("hot-reload: SSH tunnel reconfigured (allowed_ports)")
}

// newSTTProvider builds the STT provider from config.
//
// Each branch reads its own section: a single shared set of credentials and
// options would be overwritten the moment the user switches engines, so the
// configuration of the engine they are not using has to survive untouched.
func newSTTProvider(cfg model.Config) stt.STTProvider {
	switch cfg.STT.Provider {
	case "doubao":
		p := stt.NewDoubaoProvider(cfg.STT.Doubao.APIKey, cfg.STT.Doubao.ResourceID)
		p.EnableITN = cfg.STT.Doubao.EnableITN
		p.EnablePunc = cfg.STT.Doubao.EnablePunc
		p.EnableDDC = cfg.STT.Doubao.EnableDDC
		p.OutputZHVariant = cfg.STT.Doubao.OutputZHVariant
		p.EndWindowSize = cfg.STT.Doubao.EndWindowSize
		return p
	case "alibaba":
		p := stt.NewAlibabaProvider(cfg.STT.Alibaba.APIKey)
		if cfg.STT.Alibaba.BaseURL != "" {
			p.BaseURL = cfg.STT.Alibaba.BaseURL
		}
		if cfg.STT.Alibaba.Model != "" {
			p.StreamModel = cfg.STT.Alibaba.Model
		}
		if cfg.STT.Alibaba.FileModel != "" {
			p.FileModel = cfg.STT.Alibaba.FileModel
		}
		p.Language = cfg.STT.Alibaba.Language
		p.EnableITN = cfg.STT.Alibaba.EnableITN
		p.EnablePunc = cfg.STT.Alibaba.EnablePunc
		p.EnableDDC = cfg.STT.Alibaba.EnableDDC
		p.EndWindowSize = cfg.STT.Alibaba.EndWindowSize
		p.VocabularyID = cfg.STT.Alibaba.HotwordTableID
		return p
	case "":
		// No engine selected: voice input stays off instead of silently pointing
		// at a localhost Whisper that was never configured.
		return nil
	case "tencent":
		p := stt.NewTencentProvider(
			cfg.STT.Tencent.SecretID, cfg.STT.Tencent.SecretKey, cfg.STT.Tencent.AppID,
		)
		if cfg.STT.Tencent.Model != "" {
			p.Model = cfg.STT.Tencent.Model
		}
		p.EnableITN = cfg.STT.Tencent.EnableITN
		p.EnableDDC = cfg.STT.Tencent.EnableDDC
		p.EndWindowSize = cfg.STT.Tencent.EndWindowSize
		p.HotwordID = cfg.STT.Tencent.HotwordTableID
		return p
	default:
		return stt.NewVLLMProvider(
			cfg.STT.VLLM.BaseURL, cfg.STT.VLLM.Model, cfg.STT.VLLM.APIKey, cfg.STT.VLLM.Language,
		)
	}
}

// hasFlag reports whether argv contains flag (without consuming a value).
func hasFlag(flag string) bool {
	for _, arg := range os.Args[1:] {
		if arg == flag {
			return true
		}
	}
	return false
}

// certDirForCLI resolves the certificate directory for the one-shot
// `--gen-cert` command.
//
// It cannot use model.ConfigInstance: the flag is dispatched before the server
// loads its config (that load generates an admin password and touches the data
// directory, both wrong for a command that only writes two files), so the
// instance still holds the zero value. Reading the same config file the server
// reads keeps the two paths pointing at the SAME directory — otherwise a user
// with a custom tls.cert_dir gets a "已生成" message for a directory the server
// never looks at.
func certDirForCLI() string {
	path := platform.FindConfigPath(model.DataDir)
	if data, err := os.ReadFile(path); err == nil {
		var cfg struct {
			TLS struct {
				CertDir string `yaml:"cert_dir"`
			} `yaml:"tls"`
		}
		if yaml.Unmarshal(data, &cfg) == nil && strings.TrimSpace(cfg.TLS.CertDir) != "" {
			return cfg.TLS.CertDir
		}
	}
	if dir := model.ConfigInstance.TLS.CertDir; dir != "" {
		return dir
	}
	return model.DefaultTLSCertDir()
}

// runGenerateCert writes a self-signed certificate for this machine and prints
// what it covers. Returns the process exit code.
//
// The SAN list is the point of this command: browsers ignore Common Name, so a
// certificate without IP entries is rejected with a name mismatch even after the
// user accepts the self-signed warning.
func runGenerateCert() int {
	dir := certDirForCLI()
	ips, dnsNames := model.LocalTLSSANs()

	// Extra addresses: --host 10.0.0.5,192.168.1.7 (useful when the machine has
	// an address that is not currently assigned, e.g. a fixed office IP).
	for i, arg := range os.Args[1:] {
		if arg != "--host" || i+2 > len(os.Args)-1 {
			continue
		}
		for _, raw := range strings.Split(os.Args[i+2], ",") {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			if ip := net.ParseIP(raw); ip != nil {
				ips = append(ips, ip)
			} else {
				dnsNames = append(dnsNames, raw)
			}
		}
	}

	certs, err := model.GenerateSelfSignedCert(dir, ips, dnsNames)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	fmt.Println("已生成自签名证书：")
	fmt.Println("  证书:", certs.CertFile)
	fmt.Println("  私钥:", certs.KeyFile)
	fmt.Println("  覆盖:", model.DescribeTLSSANs(ips, dnsNames))
	fmt.Println()
	fmt.Println("重启 ClawBench 后生效。浏览器首次访问会提示证书不受信任，")
	fmt.Println("点「高级」→「继续前往」即可；之后该地址就是安全上下文。")
	return 0
}
