package ws

import (
	"testing"

	"clawbench/internal/ai"
)

// TestErrorPayload_CarriesLoginIdentity 确认登录类错误把"哪个后端、要不要出二维码"
// 一起送出去。
//
// 前端靠这两个字段决定显示扫码按钮还是纯文案：少一个，用户就只看到一句
// "需要登录"却没有任何入口，只能去翻命令行。
func TestErrorPayload_CarriesLoginIdentity(t *testing.T) {
	payload, ok := errorPayload(ai.StreamEvent{
		Error:    "login required",
		Backend:  "doubao",
		LoginQR:  true,
		LoginCmd: "doubao login",
	}).(map[string]any)
	if !ok {
		t.Fatal("errorPayload must return a map")
	}
	if payload["backend"] != "doubao" {
		t.Fatalf("backend = %v", payload["backend"])
	}
	if payload["login_qr"] != true {
		t.Fatalf("login_qr = %v", payload["login_qr"])
	}
	if payload["login_cmd"] != "doubao login" {
		t.Fatalf("login_cmd = %v", payload["login_cmd"])
	}

	// 不涉及登录时不能凭空多出这两个键。
	plain, _ := errorPayload(ai.StreamEvent{Error: "boom"}).(map[string]any)
	if _, exists := plain["backend"]; exists {
		t.Fatal("backend must be omitted when empty")
	}
	if _, exists := plain["login_qr"]; exists {
		t.Fatal("login_qr must be omitted when false")
	}
}

// TestWarningPayload_CarriesLoginIdentity 同上，警告通道也要带。
func TestWarningPayload_CarriesLoginIdentity(t *testing.T) {
	payload, ok := warningPayload(ai.StreamEvent{
		Content: "login required",
		Backend: "doubao",
		LoginQR: true,
	}).(map[string]any)
	if !ok {
		t.Fatal("warningPayload must return a map")
	}
	if payload["backend"] != "doubao" || payload["login_qr"] != true {
		t.Fatalf("payload = %+v", payload)
	}
}
