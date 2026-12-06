package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/push/common"

	"github.com/google/uuid"
)

// SetupView 是返回给 UI 的脱敏快照，绝不包含 device_code / client_secret。
type SetupView struct {
	LoginID        string `json:"login_id"`
	State          string `json:"state"` // "waiting" | "success" | "failed" | "expired"
	QRURL          string `json:"qr_url"`
	Stage          string `json:"stage"` // 原始钉钉状态：WAITING/SCANNED/CREATING/SELECTING/PUBLISHING/APPROVING/SUCCESS/FAIL/EXPIRED
	Message        string `json:"message"`
	Error          string `json:"error"`      // 诊断码，如 CHANNEL_SETUP_FAILED / CHANNEL_PERMISSION_REQUIRED
	ExpiresAt      int64  `json:"expires_at"` // unix 毫秒
	PollIntervalMs int    `json:"poll_interval_ms"`
}

const (
	// errSetupInvalid / errSetupFailed are the diagnostic codes the settings
	// page shows when the scan cannot produce usable credentials.
	errSetupInvalid = "CHANNEL_SETUP_INVALID"
	errSetupFailed  = "CHANNEL_SETUP_FAILED"

	registrationQRHost = "open-dev.dingtalk.com"
	registrationQRPath = "/openapp/registration/"
	// registrationSource is the DingTalk-side integrator identity sent to
	// /app/registration/init. It must be a value DingTalk recognizes —
	// "openClaw" is the official connector default and maps to the channel
	// admins enable under CLI 设置 → Agent 管理 → 其他渠道. A custom value
	// ("ClawBench") leaves the scan stuck at SCANNED: the phone scans but the
	// authorization page refuses to confirm with "当前组织无法使用此接入方".
	// Branding stays ClawBench via registrationRobot + the welcome message.
	registrationSource   = "openClaw"
	registrationRobot    = "ClawBench"
	maxRegistrationBody  = 64 * 1024
	registrationTimeout  = 15 * time.Second
	registrationRetryWin = 2 * time.Minute
)

// registrationBaseURL 可在测试中替换为 httptest.Server 的地址。
var registrationBaseURL = "https://oapi.dingtalk.com/app/registration/"

var pendingRegistrationStatuses = map[string]bool{
	"WAITING": true, "SCANNED": true, "CREATING": true,
	"SELECTING": true, "PUBLISHING": true, "APPROVING": true,
}

var forbiddenIdentifierChars = regexp.MustCompile(`[\x00-\x20\x7f-\x9f\x{202a}-\x{202e}\x{2066}-\x{2069}]`)

type attempt struct {
	id             string
	deviceCode     string
	qrURL          string
	expiresAt      time.Time
	pollIntervalMs int
	ctx            context.Context
	cancel         context.CancelFunc
	retryStartedAt time.Time
	lastStatus     string // last observed DingTalk stage, for transition logs
}

func (a *attempt) view(state, stage, message, code string) SetupView {
	return SetupView{
		LoginID:        a.id,
		State:          state,
		QRURL:          a.qrURL,
		Stage:          stage,
		Message:        message,
		Error:          code,
		ExpiresAt:      a.expiresAt.UnixMilli(),
		PollIntervalMs: a.pollIntervalMs,
	}
}

// Setup 管理钉钉扫码建连的会话。同一时刻只有一个在途会话。
type Setup struct {
	persist func(appKey, appSecret string, agentID int64) error
	client  *http.Client
	now     func() time.Time

	beginMu sync.Mutex // 串行化 Begin，避免两个并发 Begin 各建一个会话
	mu      sync.Mutex // 保护 current 与 attempt 可变字段
	current *attempt
}

// NewSetup 创建扫码建连管理器。persist 为 nil 不会 panic：SUCCESS 时返回错误。
func NewSetup(persist func(appKey, appSecret string, agentID int64) error) *Setup {
	return &Setup{
		persist: persist,
		client: &http.Client{
			Timeout: registrationTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse // 禁止重定向
			},
		},
		now: time.Now,
	}
}

// Begin 发起扫码会话。新会话会取消并替换此前的在途会话。
func (s *Setup) Begin(ctx context.Context) SetupView {
	s.beginMu.Lock()
	defer s.beginMu.Unlock()

	// 只允许一个在途会话：先取消旧的。
	s.mu.Lock()
	if s.current != nil {
		s.current.cancel()
		s.current = nil
	}
	s.mu.Unlock()

	failedView := func(code string) SetupView { return SetupView{State: "failed", Error: code} }

	// DINGTALK_SCAN is a grep marker for diagnosing scan failures. Never log
	// nonce / device_code / client_secret / full QR URL — they are credentials.
	slog.Info("DINGTALK_SCAN begin_start", "source", registrationSource, "mode", "STREAM", "robot", registrationRobot)
	initVal, code, ok := s.post(ctx, "init", map[string]any{"source": registrationSource})
	if !ok {
		slog.Warn("DINGTALK_SCAN init_failed", "code", code)
		return failedView(code)
	}
	nonce, ok := identifier(initVal["nonce"], 4096)
	if !ok {
		return failedView(errSetupInvalid)
	}

	beginVal, code, ok := s.post(ctx, "begin", map[string]any{
		"nonce":           nonce,
		"mode":            "STREAM",
		"settings":        map[string]any{"defaultRobotName": registrationRobot},
		"welcome_message": common.T("PushSetupWelcome"),
	})
	if !ok {
		return failedView(code)
	}
	deviceCode, ok1 := identifier(beginVal["device_code"], 4096)
	expiresIn, ok2 := positiveSeconds(beginVal["expires_in"], 7200)
	interval, ok3 := positiveSeconds(beginVal["interval"], 60)
	if !ok1 || !ok2 || !ok3 {
		slog.Warn("DINGTALK_SCAN begin_invalid_response",
			"has_device_code", ok1, "expires_in", ok2, "interval", ok3)
		return failedView(errSetupInvalid)
	}

	candidate, _ := beginVal["pc_verification_uri_complete"].(string)
	if candidate == "" {
		candidate, _ = beginVal["verification_uri_complete"].(string)
	}
	qrURL, ok := checkedQR(candidate)
	if !ok {
		slog.Warn("DINGTALK_SCAN qr_url_rejected", "qr_url_length", len(candidate))
		return failedView(errSetupInvalid)
	}

	if err := ctx.Err(); err != nil {
		return failedView("CHANNEL_REQUEST_TIMEOUT")
	}

	id := uuid.NewString()
	expiresAt := s.now().Add(time.Duration(expiresIn * float64(time.Second)))
	attemptCtx, cancel := context.WithCancel(context.Background())
	a := &attempt{
		id:             id,
		deviceCode:     deviceCode,
		qrURL:          qrURL,
		expiresAt:      expiresAt,
		pollIntervalMs: int(math.Max(1000, interval*1000)),
		ctx:            attemptCtx,
		cancel:         cancel,
	}

	s.mu.Lock()
	s.current = a
	s.mu.Unlock()

	slog.Info("DINGTALK_SCAN begin_ok", "login_id", id,
		"expires_in", expiresIn, "interval", interval, "poll_interval_ms", a.pollIntervalMs)
	return a.view("waiting", "", common.T("PushSetupScan"), "")
}

// Poll 轮询一次扫码结果。bool=false 表示会话不存在或已过期。
func (s *Setup) Poll(id string) (SetupView, bool) {
	a := s.getAttempt(id)
	if a == nil {
		return SetupView{LoginID: id, State: "expired", Message: common.T("PushSetupSessionExpired")}, false
	}
	if !s.now().Before(a.expiresAt) {
		s.deleteAttempt(id)
		return a.view("expired", "EXPIRED", common.T("PushSetupQRExpired"), ""), false
	}

	val, _, ok := s.post(a.ctx, "poll", map[string]any{"device_code": a.deviceCode})
	if s.getAttempt(id) != a || !s.now().Before(a.expiresAt) {
		// 会话在请求期间被取消或被新 Begin 替换。
		return a.view("expired", "EXPIRED", common.T("PushSetupSessionExpired"), ""), false
	}
	if !ok {
		// 瞬态网络错误：沿用 2 分钟重试窗口。
		return s.retryOrFail(a)
	}

	status := strings.ToUpper(strings.TrimSpace(stringValue(val["status"])))
	// DINGTALK_SCAN poll fields are the key diagnostic for org/channel
	// admission failures. The raw fail_reason / errmsg are safe to log;
	// credentials are never included.
	slog.Debug("DINGTALK_SCAN poll", "login_id", id, "status", status,
		"fail_reason", stringValue(val["fail_reason"]), "errmsg", stringValue(val["errmsg"]))
	switch {
	case pendingRegistrationStatuses[status]:
		s.markProgress(a)
		if changed := s.noteStage(a, status); changed {
			slog.Info("DINGTALK_SCAN poll_stage", "login_id", id, "stage", status)
		}
		return a.view("waiting", status, common.T("PushSetupWaitingAuth"), ""), true
	case status == "FAIL":
		s.deleteAttempt(id)
		message, code := classifyRegistrationFailure(val)
		slog.Warn("DINGTALK_SCAN poll_failed", "login_id", id, "status", status,
			"fail_reason", stringValue(val["fail_reason"]), "errmsg", stringValue(val["errmsg"]),
			"code", code, "message", message)
		return a.view("failed", "FAIL", message, code), true
	case status == "EXPIRED":
		s.deleteAttempt(id)
		slog.Info("DINGTALK_SCAN poll_expired", "login_id", id)
		return a.view("expired", "EXPIRED", common.T("PushSetupQRExpired"), ""), false
	case status == "SUCCESS":
		slog.Info("DINGTALK_SCAN poll_success", "login_id", id)
		return s.finishSuccess(a, val)
	default:
		slog.Warn("DINGTALK_SCAN poll_unknown_status", "login_id", id, "status", status,
			"fail_reason", stringValue(val["fail_reason"]), "errmsg", stringValue(val["errmsg"]))
		return s.retryOrFail(a)
	}
}

// Cancel 取消会话并中止在途 HTTP 请求，幂等。
func (s *Setup) Cancel(id string) {
	s.deleteAttempt(id)
}

func (s *Setup) finishSuccess(a *attempt, val map[string]any) (SetupView, bool) {
	clientID, ok1 := identifier(val["client_id"], 256)
	secret, ok2 := identifier(val["client_secret"], 4096)
	if !ok1 || !ok2 {
		s.deleteAttempt(a.id)
		return a.view("failed", "SUCCESS", common.T("PushSetupInvalidCredentials"), errSetupInvalid), true
	}
	agentID := parseAgentID(val["agent_id"])

	if s.persist == nil {
		s.deleteAttempt(a.id)
		return a.view("failed", "SUCCESS", common.T("PushSetupSaveFailed"), "CHANNEL_TOKEN_UNAVAILABLE"), true
	}
	if err := s.persist(clientID, secret, agentID); err != nil {
		s.deleteAttempt(a.id)
		return a.view("failed", "SUCCESS", common.T("PushSetupSaveFailed"), "CHANNEL_TOKEN_UNAVAILABLE"), true
	}
	s.deleteAttempt(a.id)
	return a.view("success", "SUCCESS", common.T("PushSetupConnected"), ""), true
}

// retryOrFail 实现参考实现的 2 分钟重试窗口。
func (s *Setup) retryOrFail(a *attempt) (SetupView, bool) {
	s.mu.Lock()
	now := s.now()
	if a.retryStartedAt.IsZero() {
		a.retryStartedAt = now
	}
	withinWindow := now.Sub(a.retryStartedAt) < registrationRetryWin
	s.mu.Unlock()

	if withinWindow {
		return a.view("waiting", "", common.T("PushSetupConnecting"), ""), true
	}
	s.deleteAttempt(a.id)
	return a.view("failed", "", common.T("PushSetupTimeout"), "CHANNEL_REQUEST_TIMEOUT"), true
}

// noteStage records a stage transition so the log shows how far the DingTalk
// side got (SCANNED → CREATING → …) without spamming one line per poll.
func (s *Setup) noteStage(a *attempt, status string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.lastStatus == status {
		return false
	}
	a.lastStatus = status
	return true
}

func (s *Setup) markProgress(a *attempt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == a {
		a.retryStartedAt = time.Time{}
	}
}

func (s *Setup) getAttempt(id string) *attempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && s.current.id == id {
		return s.current
	}
	return nil
}

func (s *Setup) deleteAttempt(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && s.current.id == id {
		s.current.cancel()
		s.current = nil
	}
}

// post 执行一次 JSON POST，强制 errcode==0、响应体 ≤64KB、禁止重定向。
func (s *Setup) post(ctx context.Context, action string, body any) (map[string]any, string, bool) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, errSetupInvalid, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, registrationBaseURL+action, bytes.NewReader(payload))
	if err != nil {
		return nil, errSetupInvalid, false
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "CHANNEL_REQUEST_CANCELLED", false
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Timeout() {
			return nil, "CHANNEL_REQUEST_TIMEOUT", false
		}
		return nil, errSetupFailed, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		slog.Warn("DINGTALK_SCAN http_error", "action", action, "status", resp.StatusCode)
		return nil, errSetupFailed, false
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistrationBody+1))
	if err != nil {
		return nil, errSetupFailed, false
	}
	if len(raw) > maxRegistrationBody {
		return nil, "CHANNEL_RESPONSE_LIMIT", false
	}
	return decodeSetupResponse(raw, action)
}

// decodeSetupResponse enforces the envelope every registration endpoint
// returns: a JSON object carrying errcode == 0. A missing errcode is treated
// as malformed rather than as success — an endpoint that stops sending the
// field must not silently look healthy.
func decodeSetupResponse(raw []byte, action string) (map[string]any, string, bool) {
	var val map[string]any
	if err := json.Unmarshal(raw, &val); err != nil || val == nil {
		return nil, errSetupInvalid, false
	}
	errcode, exists := val["errcode"]
	if !exists {
		return nil, errSetupInvalid, false
	}
	code, ok := errcode.(float64)
	if !ok || code != 0 {
		slog.Warn("DINGTALK_SCAN api_error", "action", action,
			"errcode", errcode, "errmsg", stringValue(val["errmsg"]))
		return nil, errSetupFailed, false
	}
	return val, "", true
}

// checkedQR 严格校验二维码地址：https + 域名白名单 + 路径前缀 + 合法 user_code。
//
// source 参数不在此校验：钉钉按自己的规范回显它（init 传 openClaw 时返回的
// URL 里是 source=OPEN_CLAW；传自定义值时可能干脆不回显），它不等于我们发送
// 的值。二维码来自钉钉 API 的响应，https + 域名白名单 + user_code 已经足以
// 把它绑定到钉钉的注册流程；再要求 source 相等只会误拒合法二维码。
func checkedQR(raw string) (string, bool) {
	if raw == "" || len(raw) > 4096 {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() != registrationQRHost ||
		u.Port() != "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	if !strings.HasPrefix(u.Path, registrationQRPath) || strings.Contains(u.Path, "..") {
		return "", false
	}
	q := u.Query()
	if _, ok := identifier(q.Get("user_code"), 256); !ok {
		return "", false
	}
	return u.String(), true
}

func identifier(v any, limit int) (string, bool) {
	s, ok := v.(string)
	if !ok || s == "" || len(s) > limit || forbiddenIdentifierChars.MatchString(s) {
		return "", false
	}
	return s, true
}

func positiveSeconds(v any, maximum float64) (float64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > maximum {
		return 0, false
	}
	return f, true
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// classifyRegistrationFailure turns DingTalk's fail_reason / errmsg into an
// actionable Chinese message plus a stable diagnostic code. The common case
// is an account sitting in a default organization that forbids app creation,
// so org/permission failures get CHANNEL_PERMISSION_REQUIRED — the UI uses it
// to highlight the create-org guide instead of showing a generic failure.
func classifyRegistrationFailure(val map[string]any) (string, string) {
	reason := strings.TrimSpace(stringValue(val["fail_reason"]))
	if reason == "" {
		reason = strings.TrimSpace(stringValue(val["errmsg"]))
	}
	lower := strings.ToLower(reason)

	message, code := common.T("PushSetupRejected"), errSetupFailed
	switch {
	case containsAny(lower, "未加入组织", "没有组织", "无组织", "no organization", "no org", "not joined"):
		message, code = common.T("PushSetupNoOrg"), "CHANNEL_PERMISSION_REQUIRED"
	case containsAny(lower, "权限", "permission", "forbidden", "unauthor", "denied", "not allowed", "管理员"):
		message, code = common.T("PushSetupNoPermission"), "CHANNEL_PERMISSION_REQUIRED"
	case containsAny(lower, "创建应用", "创建机器人", "create app", "create bot", "组织", "org", "corp", "enterprise"):
		message, code = common.T("PushSetupOrgRestricted"), "CHANNEL_PERMISSION_REQUIRED"
	}
	if reason != "" {
		message += common.T("PushSetupReasonHint", map[string]any{"Reason": truncateForMessage(reason, 100)})
	}
	return message, code
}

func containsAny(s string, parts ...string) bool {
	for _, part := range parts {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

// truncateForMessage bounds the raw DingTalk reason so a hostile or verbose
// upstream string cannot blow up the UI message.
func truncateForMessage(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func parseAgentID(v any) int64 {
	switch x := v.(type) {
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
			return n
		}
	case float64:
		if x == math.Trunc(x) && x >= math.MinInt64 && x <= math.MaxInt64 {
			return int64(x)
		}
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
	}
	return 0
}
