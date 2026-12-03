package dingtalk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

type registrationCall struct {
	action string
	body   map[string]any
}

type registrationStub struct {
	mu       sync.Mutex
	calls    []registrationCall
	respond  func(action string, body map[string]any) map[string]any
	httpDone chan struct{}
}

func (s *registrationStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimPrefix(r.URL.Path, "/app/registration/")
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	s.calls = append(s.calls, registrationCall{action: action, body: body})
	s.mu.Unlock()

	resp := s.respond(action, body)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
	if s.httpDone != nil {
		close(s.httpDone)
		s.httpDone = nil
	}
}

func (s *registrationStub) callsFor(action string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, c := range s.calls {
		if c.action == action {
			out = append(out, c.body)
		}
	}
	return out
}

func defaultRegistrationResponse(action string, _ map[string]any) map[string]any {
	switch action {
	case "init":
		return map[string]any{"errcode": 0, "nonce": "nonce-abc123"}
	case "begin":
		return map[string]any{
			"errcode":                   0,
			"device_code":               "device-code-SECRET-must-not-leak",
			"expires_in":                300,
			"interval":                  1,
			"verification_uri_complete": "https://open-dev.dingtalk.com/openapp/registration/openClaw?user_code=ABCD1234&source=openClaw",
		}
	case "poll":
		return map[string]any{"errcode": 0, "status": "WAITING"}
	}
	return map[string]any{"errcode": 0}
}

func newRegistrationSetup(t *testing.T, persist func(string, string, int64) error, respond func(string, map[string]any) map[string]any) (*Setup, *registrationStub) {
	t.Helper()
	if respond == nil {
		respond = defaultRegistrationResponse
	}
	stub := &registrationStub{respond: respond}
	srv := httptest.NewServer(stub)
	old := registrationBaseURL
	registrationBaseURL = srv.URL + "/app/registration/"
	t.Cleanup(func() {
		registrationBaseURL = old
		srv.Close()
	})
	return NewSetup(persist), stub
}

func beginView(t *testing.T, s *Setup) SetupView {
	t.Helper()
	view := s.Begin(context.Background())
	if view.State != "waiting" {
		t.Fatalf("Begin state = %q, want waiting (error=%q)", view.State, view.Error)
	}
	return view
}

func TestSetupBeginRequestBodies(t *testing.T) {
	s, stub := newRegistrationSetup(t, nil, nil)
	view := beginView(t, s)

	if len(stub.callsFor("init")) != 1 || len(stub.callsFor("begin")) != 1 {
		t.Fatalf("calls: init=%d begin=%d", len(stub.callsFor("init")), len(stub.callsFor("begin")))
	}
	init := stub.callsFor("init")[0]
	if init["source"] != "openClaw" {
		t.Errorf("init.source = %v, want openClaw (DingTalk-registered integrator)", init["source"])
	}
	begin := stub.callsFor("begin")[0]
	if begin["nonce"] != "nonce-abc123" {
		t.Errorf("begin.nonce = %v", begin["nonce"])
	}
	if begin["mode"] != "STREAM" {
		t.Errorf("begin.mode = %v, want STREAM", begin["mode"])
	}
	settings, ok := begin["settings"].(map[string]any)
	if !ok || settings["defaultRobotName"] != "ClawBench" {
		t.Errorf("begin.settings = %v, want defaultRobotName=ClawBench", begin["settings"])
	}
	welcome, _ := begin["welcome_message"].(string)
	if !strings.Contains(welcome, "ClawBench") {
		t.Errorf("begin.welcome_message = %q, want ClawBench mention", welcome)
	}
	if view.LoginID == "" {
		t.Error("LoginID is empty")
	}
	if view.QRURL == "" || !strings.HasPrefix(view.QRURL, "https://open-dev.dingtalk.com/openapp/registration/") {
		t.Errorf("QRURL = %q", view.QRURL)
	}
	if view.ExpiresAt <= time.Now().UnixMilli() || view.PollIntervalMs != 1000 {
		t.Errorf("expiresAt=%d interval=%d", view.ExpiresAt, view.PollIntervalMs)
	}

	// device_code 绝不出现在返回给 UI 的快照中。
	blob, _ := json.Marshal(view)
	if strings.Contains(string(blob), "device-code-SECRET") || strings.Contains(string(blob), "device_code") {
		t.Errorf("view leaked device code: %s", blob)
	}
}

func TestSetupQRURLValidation(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{"relaxed path allowed", "https://open-dev.dingtalk.com/openapp/registration/anything?user_code=A1B2C3", true},
		{"source echo ignored", "https://open-dev.dingtalk.com/openapp/registration/openClaw?user_code=A1B2C3&source=OPEN_CLAW", true},
		{"evil host", "https://evil.com/openapp/registration/openClaw?user_code=A1B2C3", false},
		{"host lookalike", "https://open-dev.dingtalk.com.evil.com/openapp/registration/x?user_code=A1", false},
		{"http scheme", "http://open-dev.dingtalk.com/openapp/registration/x?user_code=A1", false},
		{"wrong path", "https://open-dev.dingtalk.com/evil/path?user_code=A1B2C3", false},
		{"missing user_code", "https://open-dev.dingtalk.com/openapp/registration/x?source=openClaw", false},
		{"empty user_code", "https://open-dev.dingtalk.com/openapp/registration/x?user_code=", false},
		{"any source ignored", "https://open-dev.dingtalk.com/openapp/registration/x?user_code=A1&source=ClawBench", true},
		{"empty source ignored", "https://open-dev.dingtalk.com/openapp/registration/x?user_code=A1&source=", true},
		{"port", "https://open-dev.dingtalk.com:8443/openapp/registration/x?user_code=A1", false},
		{"userinfo", "https://evil@open-dev.dingtalk.com/openapp/registration/x?user_code=A1", false},
		{"fragment", "https://open-dev.dingtalk.com/openapp/registration/x?user_code=A1#frag", false},
		{"path traversal", "https://open-dev.dingtalk.com/openapp/registration/../evil?user_code=A1", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			respond := func(action string, body map[string]any) map[string]any {
				if action == "begin" {
					base := defaultRegistrationResponse(action, body)
					base["verification_uri_complete"] = tc.url
					return base
				}
				return defaultRegistrationResponse(action, body)
			}
			s, _ := newRegistrationSetup(t, nil, respond)
			view := s.Begin(context.Background())
			if tc.want {
				if view.State != "waiting" {
					t.Fatalf("state = %q error=%q, want waiting", view.State, view.Error)
				}
				return
			}
			if view.State != "failed" || view.Error != "CHANNEL_SETUP_INVALID" {
				t.Fatalf("state=%q error=%q, want failed/CHANNEL_SETUP_INVALID", view.State, view.Error)
			}
		})
	}
}

func TestSetupBeginValidation(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(map[string]any)
		wantCode string
	}{
		{"empty nonce", func(v map[string]any) { v["nonce"] = "" }, "CHANNEL_SETUP_INVALID"},
		{"bad device code", func(v map[string]any) { v["device_code"] = "" }, "CHANNEL_SETUP_INVALID"},
		{"zero expires in", func(v map[string]any) { v["expires_in"] = 0 }, "CHANNEL_SETUP_INVALID"},
		{"expires in too large", func(v map[string]any) { v["expires_in"] = 7201 }, "CHANNEL_SETUP_INVALID"},
		{"interval too large", func(v map[string]any) { v["interval"] = 61 }, "CHANNEL_SETUP_INVALID"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			respond := func(action string, body map[string]any) map[string]any {
				v := defaultRegistrationResponse(action, body)
				if action == "init" || action == "begin" {
					tc.mutate(v)
				}
				return v
			}
			s, _ := newRegistrationSetup(t, nil, respond)
			view := s.Begin(context.Background())
			if view.State != "failed" || view.Error != tc.wantCode {
				t.Fatalf("state=%q error=%q, want failed/%s", view.State, view.Error, tc.wantCode)
			}
		})
	}
}

func TestSetupBeginErrcodeAndLimit(t *testing.T) {
	t.Run("nonzero errcode", func(t *testing.T) {
		respond := func(action string, body map[string]any) map[string]any {
			return map[string]any{"errcode": 40001, "errmsg": "bad"}
		}
		s, _ := newRegistrationSetup(t, nil, respond)
		view := s.Begin(context.Background())
		if view.State != "failed" || view.Error != "CHANNEL_SETUP_FAILED" {
			t.Fatalf("state=%q error=%q", view.State, view.Error)
		}
	})
	t.Run("missing errcode", func(t *testing.T) {
		respond := func(string, map[string]any) map[string]any { return map[string]any{"nonce": "x"} }
		s, _ := newRegistrationSetup(t, nil, respond)
		view := s.Begin(context.Background())
		if view.State != "failed" || view.Error != "CHANNEL_SETUP_INVALID" {
			t.Fatalf("state=%q error=%q", view.State, view.Error)
		}
	})
	t.Run("response too large", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"errcode":0,` + strings.Repeat("x", 64*1024) + `}`))
		}))
		defer srv.Close()
		old := registrationBaseURL
		registrationBaseURL = srv.URL + "/app/registration/"
		defer func() { registrationBaseURL = old }()
		view := NewSetup(nil).Begin(context.Background())
		if view.State != "failed" || view.Error != "CHANNEL_RESPONSE_LIMIT" {
			t.Fatalf("state=%q error=%q", view.State, view.Error)
		}
	})
	t.Run("no redirect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.com/steal", http.StatusFound)
		}))
		defer srv.Close()
		old := registrationBaseURL
		registrationBaseURL = srv.URL + "/app/registration/"
		defer func() { registrationBaseURL = old }()
		view := NewSetup(nil).Begin(context.Background())
		if view.State != "failed" || view.Error != "CHANNEL_SETUP_FAILED" {
			t.Fatalf("state=%q error=%q", view.State, view.Error)
		}
	})
}

func TestSetupPollPendingStatuses(t *testing.T) {
	for _, status := range []string{"WAITING", "SCANNED", "CREATING", "SELECTING", "PUBLISHING", "APPROVING", " scanned "} {
		t.Run(status, func(t *testing.T) {
			respond := func(action string, body map[string]any) map[string]any {
				if action == "poll" {
					return map[string]any{"errcode": 0, "status": status}
				}
				return defaultRegistrationResponse(action, body)
			}
			s, stub := newRegistrationSetup(t, nil, respond)
			view := beginView(t, s)
			got, alive := s.Poll(view.LoginID)
			if !alive || got.State != "waiting" {
				t.Fatalf("alive=%v state=%q error=%q", alive, got.State, got.Error)
			}
			wantStage := strings.ToUpper(strings.TrimSpace(status))
			if got.Stage != wantStage {
				t.Errorf("stage=%q want %q", got.Stage, wantStage)
			}
			polls := stub.callsFor("poll")
			if len(polls) != 1 || polls[0]["device_code"] != "device-code-SECRET-must-not-leak" {
				t.Errorf("poll body = %v", polls)
			}
			blob, _ := json.Marshal(got)
			if strings.Contains(string(blob), "device-code-SECRET") {
				t.Errorf("view leaked device code: %s", blob)
			}
		})
	}
}

func TestSetupPollSuccessPersist(t *testing.T) {
	var gotKey, gotSecret string
	var gotAgentID int64
	persistCalls := 0
	respond := func(action string, body map[string]any) map[string]any {
		if action == "poll" {
			return map[string]any{
				"errcode":       0,
				"status":        "SUCCESS",
				"client_id":     "app-key-123",
				"client_secret": "app-SECRET-xyz",
				"agent_id":      "424242",
			}
		}
		return defaultRegistrationResponse(action, body)
	}
	s, _ := newRegistrationSetup(t, func(key, secret string, agentID int64) error {
		persistCalls++
		gotKey, gotSecret, gotAgentID = key, secret, agentID
		return nil
	}, respond)
	view := beginView(t, s)
	got, alive := s.Poll(view.LoginID)
	if !alive || got.State != "success" {
		t.Fatalf("alive=%v state=%q error=%q", alive, got.State, got.Error)
	}
	if persistCalls != 1 || gotKey != "app-key-123" || gotSecret != "app-SECRET-xyz" || gotAgentID != 424242 {
		t.Fatalf("persist calls=%d key=%q secret=%q agent=%d", persistCalls, gotKey, gotSecret, gotAgentID)
	}
	blob, _ := json.Marshal(got)
	if strings.Contains(string(blob), "app-SECRET-xyz") || strings.Contains(string(blob), "device-code-SECRET") {
		t.Errorf("view leaked secret: %s", blob)
	}
	if got.Stage != "SUCCESS" {
		t.Errorf("stage=%q want SUCCESS", got.Stage)
	}
	if _, alive := s.Poll(view.LoginID); alive {
		t.Error("session should be gone after success")
	}
}

func TestSetupPollSuccessAgentIDFallback(t *testing.T) {
	tests := []struct {
		name string
		id   any
		want int64
	}{
		{"missing", nil, 0},
		{"unparsable", "not-a-number", 0},
		{"numeric", float64(99), 99},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got int64
			respond := func(action string, body map[string]any) map[string]any {
				if action == "poll" {
					v := map[string]any{"errcode": 0, "status": "SUCCESS", "client_id": "k", "client_secret": "s"}
					if tc.id != nil {
						v["agent_id"] = tc.id
					}
					return v
				}
				return defaultRegistrationResponse(action, body)
			}
			s, _ := newRegistrationSetup(t, func(_, _ string, agentID int64) error { got = agentID; return nil }, respond)
			view := beginView(t, s)
			if res, _ := s.Poll(view.LoginID); res.State != "success" {
				t.Fatalf("state=%q", res.State)
			}
			if got != tc.want {
				t.Errorf("agentID=%d want %d", got, tc.want)
			}
		})
	}
}

func TestSetupPollSuccessBadCredentials(t *testing.T) {
	for _, missing := range []string{"client_id", "client_secret"} {
		t.Run(missing, func(t *testing.T) {
			called := false
			respond := func(action string, body map[string]any) map[string]any {
				if action == "poll" {
					v := map[string]any{"errcode": 0, "status": "SUCCESS", "client_id": "k", "client_secret": "s"}
					delete(v, missing)
					return v
				}
				return defaultRegistrationResponse(action, body)
			}
			s, _ := newRegistrationSetup(t, func(string, string, int64) error { called = true; return nil }, respond)
			view := beginView(t, s)
			got, _ := s.Poll(view.LoginID)
			if got.State != "failed" || got.Error != "CHANNEL_SETUP_INVALID" || called {
				t.Fatalf("state=%q error=%q persistCalled=%v", got.State, got.Error, called)
			}
		})
	}
}

func TestSetupPersistFailureAndNil(t *testing.T) {
	t.Run("persist error", func(t *testing.T) {
		respond := func(action string, body map[string]any) map[string]any {
			if action == "poll" {
				return map[string]any{"errcode": 0, "status": "SUCCESS", "client_id": "k", "client_secret": "s"}
			}
			return defaultRegistrationResponse(action, body)
		}
		s, _ := newRegistrationSetup(t, func(string, string, int64) error { return io.ErrClosedPipe }, respond)
		view := beginView(t, s)
		got, _ := s.Poll(view.LoginID)
		if got.State != "failed" || got.Error != "CHANNEL_TOKEN_UNAVAILABLE" {
			t.Fatalf("state=%q error=%q", got.State, got.Error)
		}
	})
	t.Run("nil persist", func(t *testing.T) {
		respond := func(action string, body map[string]any) map[string]any {
			if action == "poll" {
				return map[string]any{"errcode": 0, "status": "SUCCESS", "client_id": "k", "client_secret": "s"}
			}
			return defaultRegistrationResponse(action, body)
		}
		s, _ := newRegistrationSetup(t, nil, respond)
		view := beginView(t, s)
		got, _ := s.Poll(view.LoginID)
		if got.State != "failed" || got.Error != "CHANNEL_TOKEN_UNAVAILABLE" {
			t.Fatalf("state=%q error=%q", got.State, got.Error)
		}
	})
}

func TestSetupPollFailAndExpired(t *testing.T) {
	for _, tc := range []struct {
		status    string
		wantState string
		wantAlive bool
	}{
		{"FAIL", "failed", true},
		{"EXPIRED", "expired", false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			respond := func(action string, body map[string]any) map[string]any {
				if action == "poll" {
					return map[string]any{"errcode": 0, "status": tc.status}
				}
				return defaultRegistrationResponse(action, body)
			}
			s, _ := newRegistrationSetup(t, nil, respond)
			view := beginView(t, s)
			got, alive := s.Poll(view.LoginID)
			if got.State != tc.wantState || alive != tc.wantAlive {
				t.Fatalf("state=%q alive=%v, want %q/%v", got.State, alive, tc.wantState, tc.wantAlive)
			}
			if tc.status == "FAIL" && got.Error != "CHANNEL_SETUP_FAILED" {
				t.Errorf("FAIL error=%q", got.Error)
			}
			if _, alive := s.Poll(view.LoginID); alive {
				t.Error("session should be gone")
			}
		})
	}
}

func TestSetupFailureReasonClassification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		failReason string
		errmsg     string
		wantCode   string
		wantText   string
	}{
		{
			name:       "no organization",
			failReason: "该账号还未加入组织",
			wantCode:   "CHANNEL_PERMISSION_REQUIRED",
			wantText:   "未加入钉钉组织",
		},
		{
			name:     "developer permission",
			errmsg:   "当前账号没有应用开发子管理员权限",
			wantCode: "CHANNEL_PERMISSION_REQUIRED",
			wantText: "没有创建机器人的权限",
		},
		{
			name:       "org restricts app creation",
			failReason: "组织限制了创建机器人",
			wantCode:   "CHANNEL_PERMISSION_REQUIRED",
			wantText:   "切换到新组织",
		},
		{
			name:       "english permission text",
			failReason: "permission denied by organization",
			wantCode:   "CHANNEL_PERMISSION_REQUIRED",
			wantText:   "重新扫码",
		},
		{
			name:       "fail_reason wins over errmsg",
			failReason: "该账号还未加入组织",
			errmsg:     "permission denied",
			wantCode:   "CHANNEL_PERMISSION_REQUIRED",
			wantText:   "未加入钉钉组织",
		},
		{
			name:       "unknown reason keeps raw hint",
			failReason: "some unusual upstream failure",
			wantCode:   "CHANNEL_SETUP_FAILED",
			wantText:   "some unusual upstream failure",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			respond := func(action string, body map[string]any) map[string]any {
				if action == "poll" {
					return map[string]any{
						"errcode":     0,
						"status":      "FAIL",
						"fail_reason": tc.failReason,
						"errmsg":      tc.errmsg,
					}
				}
				return defaultRegistrationResponse(action, body)
			}
			s, _ := newRegistrationSetup(t, nil, respond)
			view := beginView(t, s)
			got, alive := s.Poll(view.LoginID)
			if !alive || got.State != "failed" {
				t.Fatalf("state=%q alive=%v", got.State, alive)
			}
			if got.Error != tc.wantCode {
				t.Errorf("error=%q, want %q", got.Error, tc.wantCode)
			}
			if !strings.Contains(got.Message, tc.wantText) {
				t.Errorf("message=%q does not contain %q", got.Message, tc.wantText)
			}
			if tc.failReason != "" && !strings.Contains(got.Message, tc.failReason) {
				t.Errorf("message=%q dropped raw fail_reason", got.Message)
			}
		})
	}
}

func TestSetupFailureReasonTruncation(t *testing.T) {
	reason := strings.Repeat("很", 200)
	got, code := classifyRegistrationFailure(map[string]any{"fail_reason": reason})
	if code != "CHANNEL_SETUP_FAILED" {
		t.Errorf("code=%q", code)
	}
	if !strings.HasSuffix(got, "…）") {
		t.Errorf("long reason not truncated: %q", got)
	}
	// 100 runes of raw reason + the fixed Chinese explanation around it.
	if utf8.RuneCountInString(got) > 200 {
		t.Errorf("message too long: %d runes", utf8.RuneCountInString(got))
	}
}

func TestSetupPollClockExpiry(t *testing.T) {
	s, _ := newRegistrationSetup(t, nil, nil)
	now := time.Now()
	s.now = func() time.Time { return now }
	view := beginView(t, s)
	now = now.Add(301 * time.Second)
	got, alive := s.Poll(view.LoginID)
	if got.State != "expired" || alive {
		t.Fatalf("state=%q alive=%v, want expired/false", got.State, alive)
	}
}

func TestSetupPollRetryWindow(t *testing.T) {
	respond := func(action string, body map[string]any) map[string]any {
		if action == "poll" {
			return map[string]any{"errcode": 500, "errmsg": "transient"}
		}
		return defaultRegistrationResponse(action, body)
	}
	s, stub := newRegistrationSetup(t, nil, respond)
	now := time.Now()
	s.now = func() time.Time { return now }
	view := beginView(t, s)

	got, alive := s.Poll(view.LoginID)
	if got.State != "waiting" || !alive {
		t.Fatalf("first poll: state=%q alive=%v", got.State, alive)
	}
	now = now.Add(119 * time.Second)
	got, alive = s.Poll(view.LoginID)
	if got.State != "waiting" || !alive {
		t.Fatalf("within window: state=%q alive=%v", got.State, alive)
	}
	now = now.Add(2 * time.Second)
	got, alive = s.Poll(view.LoginID)
	if got.State != "failed" || got.Error != "CHANNEL_REQUEST_TIMEOUT" || !alive {
		t.Fatalf("after window: state=%q error=%q alive=%v", got.State, got.Error, alive)
	}
	if len(stub.callsFor("poll")) != 3 {
		t.Errorf("poll calls=%d", len(stub.callsFor("poll")))
	}
}

func TestSetupRetryResetsOnProgress(t *testing.T) {
	calls := 0
	respond := func(action string, body map[string]any) map[string]any {
		if action == "poll" {
			calls++
			if calls == 1 {
				return map[string]any{"errcode": 500}
			}
			return map[string]any{"errcode": 0, "status": "SCANNED"}
		}
		return defaultRegistrationResponse(action, body)
	}
	s, _ := newRegistrationSetup(t, nil, respond)
	now := time.Now()
	s.now = func() time.Time { return now }
	view := beginView(t, s)
	if got, _ := s.Poll(view.LoginID); got.State != "waiting" {
		t.Fatalf("first poll state=%q", got.State)
	}
	now = now.Add(119 * time.Second)
	got, _ := s.Poll(view.LoginID)
	if got.State != "waiting" || got.Stage != "SCANNED" {
		t.Fatalf("progress state=%q stage=%q", got.State, got.Stage)
	}
	now = now.Add(119 * time.Second)
	if got, _ := s.Poll(view.LoginID); got.State != "waiting" {
		t.Fatalf("retry window should have reset: state=%q error=%q", got.State, got.Error)
	}
}

func TestSetupCancel(t *testing.T) {
	blocked := make(chan struct{})
	respond := func(action string, body map[string]any) map[string]any {
		if action == "poll" {
			<-blocked // 模拟在途请求
			return map[string]any{"errcode": 0, "status": "WAITING"}
		}
		return defaultRegistrationResponse(action, body)
	}
	s, _ := newRegistrationSetup(t, nil, respond)
	view := beginView(t, s)

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Poll(view.LoginID)
	}()
	// 等待 poll 请求真正进入 handler。
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		a := s.current
		s.mu.Unlock()
		if a != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session not registered")
		}
		time.Sleep(time.Millisecond)
	}
	s.Cancel(view.LoginID)
	s.Cancel(view.LoginID) // 幂等
	close(blocked)
	<-done

	if got, alive := s.Poll(view.LoginID); alive || got.State != "expired" {
		t.Fatalf("after cancel: state=%q alive=%v", got.State, alive)
	}
}

func TestSetupBeginCancelsPrevious(t *testing.T) {
	s, stub := newRegistrationSetup(t, nil, nil)
	first := beginView(t, s)
	second := beginView(t, s)
	if first.LoginID == second.LoginID {
		t.Fatal("two Begin calls returned the same login id")
	}
	if got, alive := s.Poll(first.LoginID); alive || got.State != "expired" {
		t.Fatalf("old session still alive: state=%q alive=%v", got.State, alive)
	}
	if len(stub.callsFor("init")) != 2 {
		t.Errorf("init calls=%d", len(stub.callsFor("init")))
	}
}

func TestSetupHTTPTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Wait long enough for the client's 60ms timeout to fire, but never
		// block forever: httptest.Server.Close() waits for in-flight handlers,
		// and the server-side request context is not guaranteed to be canceled
		// when the client times out. A hard upper bound keeps the test finite.
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	old := registrationBaseURL
	registrationBaseURL = srv.URL + "/app/registration/"
	defer func() { registrationBaseURL = old }()

	s := NewSetup(nil)
	s.client = &http.Client{Timeout: 60 * time.Millisecond}
	view := s.Begin(context.Background())
	if view.State != "failed" || view.Error != "CHANNEL_REQUEST_TIMEOUT" {
		t.Fatalf("state=%q error=%q", view.State, view.Error)
	}
}
