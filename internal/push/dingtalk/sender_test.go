package dingtalk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
)

func TestSendMarkdownMessage_Success(t *testing.T) {
	var receivedReq struct {
		RobotCode string   `json:"robotCode"`
		UserIDs   []string `json:"userIds"`
		MsgKey    string   `json:"msgKey"`
		MsgParam  string   `json:"msgParam"`
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-acs-dingtalk-access-token") != "test-access-token" {
			t.Errorf("expected access token header, got %q", r.Header.Get("x-acs-dingtalk-access-token"))
		}
		_ = json.NewDecoder(r.Body).Decode(&receivedReq)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	origSendURL := dingtalkRobotSendURL
	origTokenURL := dingtalkTokenURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	defer func() {
		dingtalkRobotSendURL = origSendURL
		dingtalkTokenURL = origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-app-key"})
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Test Title", "## Hello")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if receivedReq.RobotCode != "test-app-key" {
		t.Errorf("expected robotCode test-app-key, got %q", receivedReq.RobotCode)
	}
	if receivedReq.MsgKey != "sampleMarkdown" {
		t.Errorf("expected msgKey sampleMarkdown, got %q", receivedReq.MsgKey)
	}
	if len(receivedReq.UserIDs) != 1 || receivedReq.UserIDs[0] != "staff123" {
		t.Errorf("expected userIds [staff123], got %v", receivedReq.UserIDs)
	}
}

func TestSendMarkdownMessage_TokenExpired401(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"Unauthorized"}`))
	}))
	defer srv.Close()

	origSendURL := dingtalkRobotSendURL
	origTokenURL := dingtalkTokenURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	defer func() {
		dingtalkRobotSendURL = origSendURL
		dingtalkTokenURL = origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-key"})
	mgr.cachedToken = "expired-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Title", "Text")
	if err == nil {
		t.Fatal("expected error for 401, got nil")
	}

	// After 401 + retry (which also 401s), token should be invalidated
	if mgr.cachedToken != "" {
		t.Error("expected token to be invalidated after 401")
	}
}

func TestSendMarkdownMessage_InvalidAuthentication(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":"InvalidAuthentication","message":"token is invalid"}`))
	}))
	defer srv.Close()

	origSendURL := dingtalkRobotSendURL
	origTokenURL := dingtalkTokenURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	defer func() {
		dingtalkRobotSendURL = origSendURL
		dingtalkTokenURL = origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-key"})
	mgr.cachedToken = "bad-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Title", "Text")
	if err == nil {
		t.Fatal("expected error for InvalidAuthentication, got nil")
	}

	if mgr.cachedToken != "" {
		t.Error("expected token to be invalidated after InvalidAuthentication")
	}
}

func TestSendMarkdownMessage_APIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":"BadRequest","message":"invalid parameter"}`))
	}))
	defer srv.Close()

	origSendURL := dingtalkRobotSendURL
	origTokenURL := dingtalkTokenURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	defer func() {
		dingtalkRobotSendURL = origSendURL
		dingtalkTokenURL = origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-key"})
	mgr.cachedToken = "valid-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Title", "Text")
	if err == nil {
		t.Fatal("expected error for API error response, got nil")
	}
}

func TestSendMarkdownMessage_InvalidJSONResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv.Close()

	origSendURL := dingtalkRobotSendURL
	origTokenURL := dingtalkTokenURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	defer func() {
		dingtalkRobotSendURL = origSendURL
		dingtalkTokenURL = origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-key"})
	mgr.cachedToken = "valid-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Title", "Text")
	if err == nil {
		t.Fatal("expected error for invalid JSON response, got nil")
	}
}

func TestSendMarkdownMessage_TokenFetchError(t *testing.T) {
	mgr := NewManager(&model.DingTalkConfig{AppKey: "key", AppSecret: "secret"})
	defer resetTokenCache(mgr)

	err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Title", "Text")
	if err == nil {
		t.Fatal("expected error when token fetch fails, got nil")
	}
}

// A 200 batchSend that names refused recipients is a failed send: without this
// the caller books a message nobody received as delivered, and the streaming
// ledger then suppresses the retry. Qoder reads the same lists (channel.mjs:86202).
func TestSendMarkdownMessage_InvalidStaffIDList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"processQueryKey":"k","invalidStaffIdList":["staff123"]}`))
	}))
	defer srv.Close()

	origSendURL, origTokenURL := dingtalkRobotSendURL, dingtalkTokenURL
	dingtalkRobotSendURL, dingtalkTokenURL = srv.URL, srv.URL
	defer func() {
		dingtalkRobotSendURL, dingtalkTokenURL = origSendURL, origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-key"})
	mgr.cachedToken = "valid-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Title", "Text")
	if err == nil {
		t.Fatal("a refused recipient must surface as an error")
	}
	if !strings.Contains(err.Error(), "staff123") {
		t.Errorf("error should name the refused recipient, got %v", err)
	}
}

func TestSendMarkdownMessage_FlowControlledStaffIDList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"flowControlledStaffIdList":["staff123"]}`))
	}))
	defer srv.Close()

	origSendURL, origTokenURL := dingtalkRobotSendURL, dingtalkTokenURL
	dingtalkRobotSendURL, dingtalkTokenURL = srv.URL, srv.URL
	defer func() {
		dingtalkRobotSendURL, dingtalkTokenURL = origSendURL, origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-key"})
	mgr.cachedToken = "valid-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	if err := mgr.SendMarkdownMessage(context.Background(), "staff123", "Title", "Text"); err == nil {
		t.Fatal("a rate-limited recipient must surface as an error")
	}
}

// The recipient lists are a batchSend concept. A group send that echoed them
// must not be booked as failed: that would trigger the private-member fallback
// and duplicate a message the group already received.
func TestSendGroupMarkdownMessage_IgnoresRecipientLists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"invalidStaffIdList":["someone"],"flowControlledStaffIdList":["other"]}`))
	}))
	defer srv.Close()

	origGroupURL, origTokenURL := dingtalkGroupSendURL, dingtalkTokenURL
	dingtalkGroupSendURL, dingtalkTokenURL = srv.URL, srv.URL
	defer func() {
		dingtalkGroupSendURL, dingtalkTokenURL = origGroupURL, origTokenURL
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-key"})
	mgr.cachedToken = "valid-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	defer resetTokenCache(mgr)

	if err := mgr.SendGroupMarkdownMessage(context.Background(), "cid-group", "Title", "Text"); err != nil {
		t.Errorf("group send must not read the direct-send lists, got %v", err)
	}
}
