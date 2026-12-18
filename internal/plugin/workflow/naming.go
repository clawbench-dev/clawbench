package workflow

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/summarize"

	"clawbench/internal/httpx"
)

// workflowDefinitionText 把工作流当前状态压成一段给 AI 总结用的文本。
func workflowDefinitionText(wf *Workflow) string {
	var b strings.Builder
	b.WriteString("名称：")
	b.WriteString(wf.Name)
	b.WriteString("\n")
	if strings.TrimSpace(wf.Description) != "" {
		b.WriteString("描述：")
		b.WriteString(strings.TrimSpace(wf.Description))
		b.WriteString("\n")
	}
	b.WriteString("\n节点：\n")
	for _, n := range wf.Graph.Nodes {
		kind := "智能体步骤"
		if n.Type == NodeTypeScript {
			kind = "脚本步骤"
		}
		b.WriteString(fmt.Sprintf("- [%s] %s", kind, n.Name))
		if n.Type == NodeTypeAgent && strings.TrimSpace(n.Prompt) != "" {
			b.WriteString("：")
			b.WriteString(clipText(strings.TrimSpace(n.Prompt), 600))
		} else if n.Type == NodeTypeScript && strings.TrimSpace(n.Script) != "" {
			b.WriteString("：")
			b.WriteString(clipText(strings.TrimSpace(n.Script), 400))
		}
		b.WriteString("\n")
	}
	if len(wf.Graph.Edges) > 0 {
		b.WriteString("\n连线：\n")
		for _, e := range wf.Graph.Edges {
			from := nodeByName(wf.Graph, e.From)
			to := nodeByName(wf.Graph, e.To)
			desc := string(e.When)
			if e.Condition.Type == ConditionPrompt && strings.TrimSpace(e.Condition.Prompt) != "" {
				desc += "，条件：" + strings.TrimSpace(e.Condition.Prompt)
			} else if e.Condition.Type == ConditionRoute && len(e.Condition.Values) > 0 {
				desc += "，标签：" + strings.Join(e.Condition.Values, "/")
			}
			if e.Label != "" {
				desc += "，名称：" + e.Label
			}
			b.WriteString(fmt.Sprintf("- %s → %s（%s）\n", from, to, desc))
		}
	}
	return b.String()
}

func generateWorkflowNameRoute(w http.ResponseWriter, r *http.Request, wf *Workflow) {
	if serviceConfigSummaryMissing() {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "SummaryModelNotConfigured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	summarizer := summarize.NewAISummarizer(model.ConfigInstance.AISummary)
	if summarizer == nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "SummaryModelNotConfigured")
		return
	}
	language := model.ConfigInstance.Language
	if language == "" {
		language = model.DefaultLanguage
	}
	name, err := summarize.GenerateWorkflowName(ctx, summarizer, workflowDefinitionText(wf), language)
	if err != nil {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusInternalServerError, Msg: "生成名称失败：" + err.Error()})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"name": name})
}

// serviceConfigSummaryMissing 与 service.ConfigSummaryModelMissing 同口径，避免
// 在命名文件里再 import 一次 service（该包已在别处引用）。
func serviceConfigSummaryMissing() bool {
	return !model.ConfigInstance.AISummary.SummaryConfigured()
}
