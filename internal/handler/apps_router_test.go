package handler

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// testRouter 是测试用的真实路由表：按 URL 路径决定走哪个接口，和
// RegisterRoutes 里的注册一致。测试调 testRouter(r).ServeHTTP(w, r) 而不是
// 直接调 ServeAppAsk，是为了让"请求进的是哪条路"由路径决定——这正是生产里
// 的行为。
func testRouter(r *http.Request) http.Handler {
	switch r.URL.Path {
	case "/api/apps/_self":
		return appTokenAllowed(ServeAppSelf)
	case "/api/apps/_ask":
		return appTokenAllowed(ServeAppAsk)
	case "/api/apps/<id>/invoke":
		return http.HandlerFunc(ServeAppInvoke)
	case "/api/apps/_list":
		return appTokenAllowed(ServeAppFileList)
	case "/api/apps/_read":
		return appTokenAllowed(ServeAppFileRead)
	case "/api/apps/_notify":
		return appTokenAllowed(ServeAppNotify)
	case "/api/apps/_share":
		return appTokenAllowed(ServeAppShare)
	case "/api/apps/_script":
		return appTokenAllowed(ServeAppScript)
	case "/api/apps/_chat/inject":
		return appTokenAllowed(ServeAppChatInject)
	case "/api/apps/_upload":
		return appTokenAllowed(ServeAppUpload)
	case "/api/apps/_task":
		return appTokenAllowed(ServeAppTaskCreate)
	}
	if strings.HasSuffix(r.URL.Path, "/invoke") && strings.HasPrefix(r.URL.Path, "/api/apps/") {
		return http.HandlerFunc(ServeAppInvoke)
	}
	return http.HandlerFunc(ServeAppPrefix)
}

// issueTestToken 给测试请求签发一个应用令牌（带项目）。
func issueTestToken(appID, project string) string {
	if appHost == nil || appHost.Tokens == nil {
		return ""
	}
	return appHost.Tokens.Issue(appID, project)
}

// backendReq 构造一条带应用令牌的平台能力请求（业务字段包一层 payload）。
func backendReq(appID, capabilityURL, payload string) *http.Request {
	body := `{"appId":"` + appID + `","payload":` + payload + `}`
	r := httptest.NewRequest(http.MethodPost, capabilityURL, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(appCapabilityHeader, issueTestToken(appID, "/tmp"))
	return r
}

// withoutToken 去掉令牌，模拟"既没有登录态、也没有应用令牌"的请求。
func withoutToken(r *http.Request) *http.Request {
	r.Header.Del(appCapabilityHeader)
	return r
}

// backendReqWithProject 同 backendReq，但令牌绑在指定项目上（文件类能力要用）。
func backendReqWithProject(appID, project, capabilityURL, payload string) *http.Request {
	body := `{"appId":"` + appID + `","payload":` + payload + `}`
	r := httptest.NewRequest(http.MethodPost, capabilityURL, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(appCapabilityHeader, issueTestToken(appID, project))
	return r
}

// multipartUploadTo 构造一次带指定项目令牌的 multipart 上传请求。
func multipartUploadTo(t *testing.T, target, appID, project string, data []byte, filename string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("appId", appID); err != nil {
		t.Fatalf("write appId: %v", err)
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, target, &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set(appCapabilityHeader, issueTestToken(appID, project))
	return r
}
