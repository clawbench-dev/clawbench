package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

func platformBody(appID, payload string) string {
	if payload == "" {
		return `{"appId":"` + appID + `"}`
	}
	return `{"appId":"` + appID + `","payload":` + payload + `}`
}

func TestScriptOutcomeName(t *testing.T) {
	cases := map[service.ScriptOutcome]string{
		service.ScriptSucceeded: "succeeded",
		service.ScriptFailed:    "failed",
		service.ScriptTimedOut:  "timedOut",
		service.ScriptCanceled:  "canceled",
	}
	for in, want := range cases {
		if got := scriptOutcomeName(in); got != want {
			t.Errorf("scriptOutcomeName(%v) = %q, want %q", in, got, want)
		}
	}
	if got := scriptOutcomeName(service.ScriptOutcome(99)); got != "unknown" {
		t.Errorf("unknown outcome = %q", got)
	}
}

func TestWriteAskError(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{service.ErrSummaryModelNotConfigured, http.StatusBadRequest},
		{context.DeadlineExceeded, http.StatusGatewayTimeout},
		{errors.New("boom"), http.StatusBadGateway},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		writeAskError(w, httptest.NewRequest(http.MethodPost, "/", http.NoBody), c.err)
		if w.Code != c.want {
			t.Errorf("%v: status %d, want %d", c.err, w.Code, c.want)
		}
	}
}

func TestAskOnceRequiresSummaryModel(t *testing.T) {
	prev := model.ConfigInstance.AISummary
	model.ConfigInstance.AISummary = model.AISummaryConfig{}
	t.Cleanup(func() { model.ConfigInstance.AISummary = prev })

	if _, err := askOnce(context.Background(), "hi"); !errors.Is(err, service.ErrSummaryModelNotConfigured) {
		t.Fatalf("err = %v, want ErrSummaryModelNotConfigured", err)
	}
}

func TestServeAppAsk_Validation(t *testing.T) {
	beginAskFixture(t)
	w := httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodGet, "/api/apps/_ask", http.NoBody)).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apps/_ask", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodPost, "/api/apps/_ask", strings.NewReader("not json"))).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/apps/_ask", strings.NewReader("not json")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodPost, "/api/apps/_ask", strings.NewReader(`{"prompt":"   "}`))).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/apps/_ask", strings.NewReader(`{"prompt":"   "}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for an empty prompt", w.Code)
	}

	tooLong := strings.Repeat("x", appAskMaxPrompt+1)
	w = httptest.NewRecorder()
	ServeAppAsk(w, askRequest("/api/apps/_ask", `{"prompt":"`+tooLong+`"}`))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", w.Code)
	}
}

func TestServeAppChatInject(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"],"capabilities":["chat.inject"]}`)

	w := httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodGet, "/api/apps/_chat/inject", http.NoBody)).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apps/_chat/inject", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodPost, "/api/apps/_chat/inject", strings.NewReader("nope"))).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/apps/_chat/inject", strings.NewReader("nope")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppChatInject(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_chat/inject", `{"text":"  "}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for empty text", w.Code)
	}

	tooLong := strings.Repeat("x", appAskMaxPrompt+1)
	w = httptest.NewRecorder()
	ServeAppChatInject(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_chat/inject", `{"text":"`+tooLong+`"}`))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppChatInject(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_chat/inject", `{"text":"hello"}`))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sent":false`) {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

func TestServeAppShare_Validation(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"],"capabilities":["share.link"]}`)
	putApp(t, reg, "bare", `{"id":"bare","name":"B","kind":"hosted","command":["true"]}`)

	w := httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodGet, "/api/apps/_share", http.NoBody)).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apps/_share", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodPost, "/api/apps/_share", strings.NewReader("nope"))).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/apps/_share", strings.NewReader("nope")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppShare(w, backendReq("ghost", "/api/apps/_share", `{"path":"a.txt"}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 for an unknown app", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppShare(w, backendReq("bare", "/api/apps/_share", `{"path":"a.txt"}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 without the capability", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppShare(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_share", `{"path":"   "}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for a missing path", w.Code)
	}

	prev := model.FeaturePolicy.ShareAllowFiles
	model.FeaturePolicy.ShareAllowFiles = false
	t.Cleanup(func() { model.FeaturePolicy.ShareAllowFiles = prev })
	w = httptest.NewRecorder()
	ServeAppShare(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_share", `{"path":"a.txt"}`))
	if w.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409 when file sharing is off", w.Code)
	}
	model.FeaturePolicy.ShareAllowFiles = prev

	w = httptest.NewRecorder()
	ServeAppShare(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_share", `{"path":"../../etc/passwd"}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 for an escaping path", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppShare(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_share", `{"path":"missing.txt"}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 for a missing file", w.Code)
	}
}

func TestServeAppScript_Validation(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"],"capabilities":["script.run"]}`)
	putApp(t, reg, "bare", `{"id":"bare","name":"B","kind":"hosted","command":["true"]}`)
	frontendApp(t, reg, `["script.run"]`)

	w := httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodGet, "/api/apps/_script", http.NoBody)).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apps/_script", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodPost, "/api/apps/_script", strings.NewReader("nope"))).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/apps/_script", strings.NewReader("nope")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppScript(w, backendReq("bare", "/api/apps/_script", `{"script":"true"}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 without the capability", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppScript(w, backendReqWithProject("hosted", t.TempDir(), "/api/apps/_script", `{"script":"  "}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for an empty script", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppScript(w, backendReq("lite", "/api/apps/_script", `{"script":"true"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for a frontend app", w.Code)
	}
}

// TestServeAppScript_RunsInWorkspace 真的跑一小段脚本，确认输出被带回来。

// TestDecodePlatformRequest_TokenIdentityWins 确认凭令牌进来时 appId 以令牌为准，
// 令牌与 body 不一致则拒绝。
func TestDecodePlatformRequest_TokenIdentityWins(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "a", `{"id":"a","name":"A","kind":"hosted","command":["true"]}`)
	putApp(t, reg, "b", `{"id":"b","name":"B","kind":"hosted","command":["true"]}`)

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"appId":"b"}`))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("a", "/tmp/proj"))
	w := httptest.NewRecorder()
	var req appPlatformRequest
	if decodePlatformRequest(w, r, &req) {
		t.Fatal("token/boddy mismatch should be rejected")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}

	// body 不带 appId 时用令牌里的身份。
	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("a", "/tmp/proj"))
	w = httptest.NewRecorder()
	req = appPlatformRequest{}
	if !decodePlatformRequest(w, r, &req) {
		t.Fatalf("token identity should be accepted: %d %s", w.Code, w.Body.String())
	}
	if req.AppID != "a" {
		t.Fatalf("appId = %q, want the token's app", req.AppID)
	}
}

func TestAppRequestAllowed(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "a", `{"id":"a","name":"A","kind":"hosted","command":["true"]}`)

	// 令牌里没有项目：不知道要动谁的数据。
	r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("a", ""))
	w := httptest.NewRecorder()
	if appRequestAllowed(w, r) {
		t.Fatal("token without a project should be refused")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}

	// 令牌带项目：放行。
	r = httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("a", "/tmp/proj"))
	w = httptest.NewRecorder()
	if !appRequestAllowed(w, r) {
		t.Fatalf("token with a project should pass: %d", w.Code)
	}
}
