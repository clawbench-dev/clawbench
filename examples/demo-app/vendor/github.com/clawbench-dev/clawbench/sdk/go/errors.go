package app

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Error 是平台返回的一次失败。
//
// 平台的所有错误响应都是 `{"error": "...", "msgKey": "..."}` 的形状（部分还带
// 一个数字 `code`）。这里把状态码和文案保留下来，调用方既能直接展示，也能按
// 状态码分支（例如 403 = 清单里没声明这项能力）。
type Error struct {
	// Status 是 HTTP 状态码。
	Status int
	// Message 是平台给的错误文案（已经是用户能读的那种）。
	Message string
	// MsgKey 是平台本地化文案的键；为空表示没有。
	MsgKey string
}

func (e *Error) Error() string {
	if e == nil {
		return "app: <nil> error"
	}
	if e.Message == "" {
		return fmt.Sprintf("app: platform returned HTTP %d", e.Status)
	}
	return fmt.Sprintf("app: %s (HTTP %d)", e.Message, e.Status)
}

// IsForbidden 判断这次失败是不是"清单里没声明这项能力"。
//
// 403 也可能来自路径越界，但两者对应用作者是同一件事：这次调用不被允许。要区分
// 具体原因，读 Message。
func (e *Error) IsForbidden() bool {
	return e != nil && e.Status == 403
}

func decodeError(status int, body []byte) *Error {
	var payload struct {
		Error  string `json:"error"`
		MsgKey string `json:"msgKey"`
	}
	_ = json.Unmarshal(body, &payload)
	msg := strings.TrimSpace(payload.Error)
	if msg == "" {
		// 非 JSON 错误（反代给的 HTML、网关的空响应）：保留一小段原文，别让
		// 调用方只看到一个状态码。
		msg = strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
	}
	return &Error{Status: status, Message: msg, MsgKey: payload.MsgKey}
}
