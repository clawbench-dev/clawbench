package handler

import (
	"context"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/summarize"
)

// askOnce 做一次不带上下文的模型调用。
//
// 走的是 /btw 用的同一个摘要模型（`ai_summary`），理由：它是用户显式选定的
// "用来总结和回答的那一个"，而 agent 后端那套围绕会话运行态，绕不开会话。
// 摘要模型缺失时直接报错——不能悄悄退回到某个 agent，那样调用方拿到的是
// "成功但有副作用"的结果，比失败更难查。
func askOnce(ctx context.Context, prompt string) (string, error) {
	if service.ConfigSummaryModelMissing() {
		return "", service.ErrSummaryModelNotConfigured
	}
	summarizer := summarize.NewAISummarizer(model.ConfigInstance.AISummary)
	if summarizer == nil {
		return "", service.ErrSummaryModelNotConfigured
	}
	answer, err := summarize.AskAboutContext(ctx, summarizer, appAskSystemPrompt, "", prompt, appAskMaxTokens)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(answer), nil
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
