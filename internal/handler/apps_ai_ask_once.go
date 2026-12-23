package handler

import (
	"context"
	"strings"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/summarize"
)

// askOnce 做一次不带上下文的模型调用。
//
// 走的是 /btw 用的同一个通用辅助模型（`helper_model`），理由：它是用户显式选定的
// "用来总结和回答的那一个"，而 agent 后端那套围绕会话运行态，绕不开会话。
// 通用辅助模型缺失时直接报错——不能悄悄退回到某个 agent，那样调用方拿到的是
// "成功但有副作用"的结果，比失败更难查。
func askOnce(ctx context.Context, prompt string) (string, error) {
	if service.ConfigSummaryModelMissingFor(model.SummaryTaskAppAsk) {
		return "", livenotes.ErrSummaryModelNotConfigured
	}
	summarizer := summarize.NewAISummarizer(model.ResolveHelperModelConfig(model.SummaryTaskAppAsk))
	if summarizer == nil {
		return "", livenotes.ErrSummaryModelNotConfigured
	}
	answer, err := summarize.AskAboutContext(ctx, summarizer, appAskSystemPrompt, "", prompt, appAskMaxTokens)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(answer), nil
}

// askOnceStream 与 askOnce 是同一次调用，只是把文本增量交给 onDelta。
//
// 两条入口（带后台应用的 /_ask、纯前端应用的 /invoke）共用它，避免流式与非
// 流式在“用哪个模型、系统提示词、输出上限”上各写一份。
func askOnceStream(ctx context.Context, prompt string, onDelta func(string) error) (string, bool, string, error) {
	if service.ConfigSummaryModelMissingFor(model.SummaryTaskAppAsk) {
		return "", false, "", livenotes.ErrSummaryModelNotConfigured
	}
	summarizer := summarize.NewAISummarizer(model.ResolveHelperModelConfig(model.SummaryTaskAppAsk))
	if summarizer == nil {
		return "", false, "", livenotes.ErrSummaryModelNotConfigured
	}
	answer, truncated, finishReason, err := summarize.AskAboutContextStream(
		ctx, summarizer, appAskSystemPrompt, "", prompt, appAskMaxTokens, onDelta,
	)
	if err != nil {
		return "", false, "", err
	}
	return strings.TrimSpace(answer), truncated, finishReason, nil
}

const (
	// appAskMaxTokens bounds the answer. Enough for a summary or an explanation,
	// not enough for one runaway call to drain the budget.
	appAskMaxTokens = 2048
	// appAskSystemPrompt keeps the answer in the shape a panel can render
	// directly: no pleasantries, no follow-up question, no pretending to
	// remember a previous turn. It is an AI prompt, never shown to the user.
	appAskSystemPrompt = "You are an assistant called by a UI panel. Answer only the one " +
		"question asked. Do not greet, do not ask follow-up questions, do not refer to " +
		"conversation history or a previous turn. The answer must be displayable on the " +
		"page as-is."
)
