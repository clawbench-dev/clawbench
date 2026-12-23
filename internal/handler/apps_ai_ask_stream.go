package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"clawbench/internal/livenotes"
)

// 应用的一次流式问答。
//
// 传输用 SSE over POST，而不是平台 WS：两个入口（/_ask 与 /invoke）本来就是
// “一次请求 = 一次能力调用”，鉴权、项目绑定、取消（断开连接）都已经就位；
// 走 WS 还要再发明一层订阅键和重连语义。
//
// 帧的顺序是硬约束：start 必须首帧，done / error 互斥且必须末帧。写错顺序在
// 界面上表现为“气泡一直转圈”或“答案被截断”，所以由 appAskStreamWriter 的
// 状态字段兜住，测试里也会钉。

type appAskStreamWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
	started bool
	closed  bool
}

func newAppAskStreamWriter(w http.ResponseWriter) (*appAskStreamWriter, bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, false
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	// 反代（nginx 等）默认会攒满缓冲区再发；这一条让它立刻往下游送。
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return &appAskStreamWriter{w: w, flusher: flusher}, true
}

func (s *appAskStreamWriter) send(event string, payload any) error {
	if s.closed {
		return errors.New("ask stream is already closed")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

func (s *appAskStreamWriter) start() error {
	s.started = true
	return s.send("start", map[string]any{"sessionCreated": false})
}

func (s *appAskStreamWriter) delta(text string) error {
	if !s.started {
		return errors.New("ask stream delta before start")
	}
	return s.send("delta", map[string]any{"text": text})
}

func (s *appAskStreamWriter) done(text string, truncated bool, finishReason string) error {
	if !s.started {
		return errors.New("ask stream done before start")
	}
	err := s.send("done", map[string]any{
		"text":         text,
		jsonTruncated:  truncated,
		"finishReason": finishReason,
	})
	s.closed = true
	return err
}

func (s *appAskStreamWriter) fail(r *http.Request, err error) {
	msg := err.Error()
	if errors.Is(err, livenotes.ErrSummaryModelNotConfigured) {
		msg = T(r, "SummaryModelNotConfigured")
	}
	// 流已经开始了，HTTP 状态码改不了；把状态码放进帧里，调用方按同一套
	// 错误语义处理（400 去设置里配模型，504 重试，其余看服务端）。
	_ = s.send("error", map[string]any{strReqError: msg, jsonKeyStatus: appAskErrorStatus(err)})
	s.closed = true
}

func appAskErrorStatus(err error) int {
	switch {
	case errors.Is(err, livenotes.ErrSummaryModelNotConfigured):
		return http.StatusBadRequest
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}

// serveAskStream 是 /_ask 与 /invoke 共用的流式实现。
//
// prompt 已经由调用方校验过（非空、长度在上限内）。总超时沿用 appAskTimeout：
// 流式不改变“用户愿意等多久”，只改变等待期间能不能看到东西。
func serveAskStream(w http.ResponseWriter, r *http.Request, prompt string) {
	serveAskStreamPrompt(w, r, prompt)
}

// serveAskStreamPrompt 是流式问答的唯一实现：写出 start 帧、边算边发 delta、
// 以 done / error 收尾。代发与带后台令牌两条入口都到这一份。
func serveAskStreamPrompt(w http.ResponseWriter, r *http.Request, prompt string) {
	sw, ok := newAppAskStreamWriter(w)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			strReqError: "this connection does not support streaming",
		})
		return
	}
	_ = sw.start()

	ctx, cancel := context.WithTimeout(r.Context(), appAskTimeout)
	defer cancel()

	text, truncated, finishReason, err := askOnceStream(ctx, prompt, sw.delta)
	if err != nil {
		sw.fail(r, err)
		return
	}
	_ = sw.done(text, truncated, finishReason)
}
