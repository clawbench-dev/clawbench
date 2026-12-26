package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/summarize"
	"clawbench/internal/ws"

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
		fmt.Fprintf(&b, "- [专家步骤] %s", n.Name)
		if strings.TrimSpace(n.Prompt) != "" {
			b.WriteString("：")
			b.WriteString(clipText(strings.TrimSpace(n.Prompt), 600))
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
			}
			if e.Label != "" {
				desc += "，名称：" + e.Label
			}
			fmt.Fprintf(&b, "- %s → %s（%s）\n", from, to, desc)
		}
	}
	return b.String()
}

// workflowNameTask 是工作流自动命名走哪个辅助模型场景。
//
// 会话标题、会议标题、工作流名是同一件事——给一段内容起个短名字——主线把
// 它们放在同一个 auto_rename 场景里（见 internal/model/summary_task.go），
// 所以工作流命名也跟随那一份配置：用户配一次就对所有命名入口生效。
const workflowNameTask = model.SummaryTaskAutoRename

func generateWorkflowNameRoute(w http.ResponseWriter, r *http.Request, wf *Workflow) {
	if !model.HelperModelConfiguredFor(workflowNameTask) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "SummaryModelNotConfigured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	summarizer := summarize.NewAISummarizer(model.ResolveHelperModelConfig(workflowNameTask))
	if summarizer == nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "SummaryModelNotConfigured")
		return
	}
	language := model.ConfigInstance.Language
	if language == "" {
		language = model.DefaultLanguage
	}
	// 自动命名优先参考用户第一次运行时的输入（用户自己说的话最能说明这个
	// 流程是干什么的）；没跑过或每次输入都留空时，退回用流程定义命名。
	var name string
	var err error
	if input := firstRunInput(wf.ID); input != "" {
		name, err = summarize.GenerateWorkflowNameFromRequest(ctx, summarizer, input, language)
	} else {
		name, err = summarize.GenerateWorkflowName(ctx, summarizer, workflowDefinitionText(wf), language)
	}
	if err != nil {
		writeWorkflowError(w, r, &GraphError{Status: http.StatusInternalServerError, Msg: "生成名称失败：" + err.Error()})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"name": name})
}

// ── 第一次带输入的运行开始时的自动改名 ──

// workflowAutoRenameTimeout bounds the background AI call (same ceiling as the
// manual generate-name endpoint).
const workflowAutoRenameTimeout = 60 * time.Second

// ScheduleAutoRenameAfterFirstRun 在流程第一次带输入的运行创建后，异步让
// 辅助模型按这段输入给流程起名，并写回 workflows.name。
//
// 与普通会话的自动命名同一套逻辑：只有名字还是占位（name_source = ” 或
// placeholder）才会被覆盖；用户亲手改过名、复制出来的副本、应用自带的流程
// 才是 custom，不会被冲掉；AI 调用中途用户改了名，写回用原子 SQL 守卫兜底。
// 开关复用 chat.auto_rename_enabled，模型复用 auto_rename 场景。任何失败
// （模型没配、调用失败、空结果）都保持原名，不报错。
//
// 每次带输入的运行开始都可以调用：名字还是占位才会改，改完变成 auto 之后
// 后面第 2、3 次运行自己就跳过了（用户手动改名记 custom 同理）。
func ScheduleAutoRenameAfterFirstRun(wf *Workflow, input string) {
	if wf == nil || strings.TrimSpace(input) == "" {
		return
	}
	if wf.SourceApp != "" {
		return
	}
	if workflowNameSourceRank(wf.NameSource) >= workflowNameSourceRank(WorkflowNameSourceAuto) {
		return
	}
	if !model.ChatAutoRenameEnabled || !model.HelperModelConfiguredFor(workflowNameTask) {
		return
	}
	go autoRenameWorkflow(wf.ID, input)
}

// autoRenameWorkflow 是自动改名的后台协程：起名 → 原子写回 → 广播。
// 独立于请求与运行上下文，panic 兜底并自带超时。
func autoRenameWorkflow(workflowID, input string) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("workflow: auto-rename panicked",
				slog.String("workflow", workflowID), slog.Any("panic", r))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), workflowAutoRenameTimeout)
	defer cancel()

	summarizer := summarize.NewAISummarizer(model.ResolveHelperModelConfig(workflowNameTask))
	if summarizer == nil {
		return
	}
	language := model.ConfigInstance.Language
	if language == "" {
		language = model.DefaultLanguage
	}
	name, err := summarize.GenerateWorkflowNameFromRequest(ctx, summarizer, input, language)
	if err != nil {
		slog.Debug("workflow: auto-rename skipped",
			slog.String("workflow", workflowID), slog.String("err", err.Error()))
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	oldWf, _ := getWorkflow(workflowID)
	oldName := ""
	if oldWf != nil {
		oldName = oldWf.Name
	}
	applied, err := setWorkflowNameAutoIfNotCustom(workflowID, name)
	if err != nil {
		slog.Warn("workflow: auto-rename persist failed",
			slog.String("workflow", workflowID), slog.String("err", err.Error()))
		return
	}
	if !applied {
		// 模型思考期间用户把名字改了：用户的选择优先。
		return
	}
	workflowRenamed(workflowID, oldName, name)
}

// workflowRenamed 是流程改名后的统一收尾（自动改名与手动改名共用一处）：
// 把这条流程的运行会话（「流程名」，重名时「流程名 2」）与节点会话
// （「流程名 · 节点名」）标题里的旧流程名前缀换成新名，并广播
// workflow_title_update 让列表与画布跟上。
// 改名本身（写 workflows.name）由各自调用方负责。
func workflowRenamed(workflowID, oldName, newName string) {
	if oldName == newName {
		return
	}
	renameWorkflowSessions(workflowID, oldName, newName)
	broadcastWorkflowTitleUpdate(workflowID, newName)
}

// renameWorkflowSessions 把这条流程所有运行会话与节点会话标题里的旧流程名换成新名。
//
// 运行会话标题是「流程名」（同项目重名时「流程名 2」），节点会话是
// 「流程名 · 节点名」，创建时写死（title_source=custom）。流程改名后它们不会
// 自己变，会话列表就还显示旧名——用户看到的「没改名」多半就是这条。
//
// 只改「前缀正好是旧流程名」的标题（后面是结尾、空格+数字、或「 · 节点名」），
// 用户手动改过的会话标题不会被动到。运行会话改名后若和目标重名，按新名再排一次
// 序号。改完逐条广播 session_title_update，开着聊天标题栏和会话列表立刻跟上。
func renameWorkflowSessions(workflowID, oldName, newName string) {
	if !dbReady() || workflowID == "" || oldName == "" || newName == "" {
		return
	}
	type row struct{ id, title string }
	var runs, nodes []row
	projectID := int64(0)
	if rows, err := readDB().Query(
		`SELECT s.id, s.title, s.project_id FROM chat_sessions s
		   JOIN workflow_runs r ON r.session_id = s.id
		  WHERE r.workflow_id = ?`,
		workflowID,
	); err == nil {
		for rows.Next() {
			var r row
			var pid int64
			if rows.Scan(&r.id, &r.title, &pid) == nil {
				runs = append(runs, r)
				projectID = pid
			}
		}
		_ = rows.Close()
	}
	if rows, err := readDB().Query(
		`SELECT s.id, s.title FROM chat_sessions s
		   JOIN workflow_run_nodes n ON n.session_id = s.id
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE r.workflow_id = ?`,
		workflowID,
	); err == nil {
		for rows.Next() {
			var r row
			if rows.Scan(&r.id, &r.title) == nil {
				nodes = append(nodes, r)
			}
		}
		_ = rows.Close()
	}
	apply := func(id, next string) {
		if _, err := writeExec(`UPDATE chat_sessions SET title = ? WHERE id = ?`, next, id); err != nil {
			slog.Warn("workflow: rename session title failed", "session", id, "err", err)
			return
		}
		service.BroadcastSessionTitleUpdate(id, next)
	}
	// 运行会话：标题只有「旧流程名」或「旧流程名 N」两种形状；换名后若与同项目
	// 其它运行会话重名，再按新名排一次序号。先把这批要改的会话 id 记下来，
	// 判重时把它们排除掉（它们自己马上就不是旧标题了）。
	changing := map[string]bool{}
	for _, r := range runs {
		changing[r.id] = true
	}
	taken := workflowSessionTitles(projectID, changing)
	for _, r := range runs {
		next, ok := renameWorkflowSessionTitle(r.title, oldName, newName)
		if !ok {
			continue
		}
		if taken[next] {
			next = nextTitleIn(newName, taken)
		}
		taken[next] = true
		apply(r.id, next)
	}
	for _, n := range nodes {
		next, ok := renameWorkflowSessionTitle(n.title, oldName, newName)
		if !ok {
			continue
		}
		apply(n.id, next)
	}
}

// renameWorkflowSessionTitle 把标题里的旧流程名前缀换成新名。不是流程生成的
// 标题形状（「旧名」「旧名 2」「旧名 · 节点名」「旧名 · 第 N 次」）时返回
// false，不动它。
//
// 「旧名 · 第 N 次」是老版本的运行会话标题（现在已经不带次数了）：遇到就还原
// 成新流程名本身，由调用方按判重再排序号。
func renameWorkflowSessionTitle(title, oldName, newName string) (string, bool) {
	if title == oldName {
		return newName, true
	}
	if strings.HasPrefix(title, oldName+" · ") {
		if legacyRunNumberSuffix(title[len(oldName):]) {
			return newName, true
		}
		return newName + title[len(oldName):], true
	}
	if rest := strings.TrimPrefix(title, oldName+" "); rest != title {
		if n, err := strconv.Atoi(rest); err == nil && n > 0 {
			return newName + " " + rest, true
		}
	}
	return "", false
}

// legacyRunNumberSuffix 判断「 · xxx」是不是老版本运行会话的「· 第 N 次」尾巴。
func legacyRunNumberSuffix(suffix string) bool {
	s := strings.TrimPrefix(suffix, " · 第 ")
	if s == suffix {
		return false
	}
	s = strings.TrimSuffix(s, " 次")
	if s == suffix {
		return false
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

// setWorkflowNameAutoIfNotCustom 把自动起的名写回流程，只在名字还是占位时生效。
// 守卫写在 UPDATE 的 WHERE 里（不是先查后写），不会和并发的手动改名竞态。
func setWorkflowNameAutoIfNotCustom(workflowID, name string) (bool, error) {
	res, err := writeExec(
		`UPDATE workflows SET name = ?, name_source = ?, updated_at = ? WHERE id = ? AND COALESCE(name_source, '') NOT IN (?, ?)`,
		name, WorkflowNameSourceAuto, now(), workflowID, WorkflowNameSourceAuto, WorkflowNameSourceCustom,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// broadcastWorkflowTitleUpdate 告诉在线客户端某条流程改名了（自动改名不经过
// 发起改名的那个客户端，工作流列表/画布标题要自己跟上）。
func broadcastWorkflowTitleUpdate(workflowID, name string) {
	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	mgr.BroadcastEvent(ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		ID:    ws.GenerateEventID(),
		Event: "workflow_title_update",
		Data:  ws.WorkflowTitleUpdateData{WorkflowID: workflowID, Name: name},
	})
}
