package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"clawbench/internal/model"
)

// 自我提升记忆：读写用户的长期记忆（偏好、项目固定事实、环境情况）。
//
// 这两条工具让**任何**走内置 MCP 的专家（内置专家、外部 CLI）都能在对话
// 里直接记下「以后都这么做」，而不是只靠夜间整理那一趟。写入与夜间整理共用
// 同一套存储规则：同主题替换、每个作用域有上限、敏感内容丢弃、必须带来源。
//
// 两个刻意的限制：
//   - 作用域只能是当前项目（不暴露 global 参数）：让模型挑 global，等于一次
//     对话能改写所有项目的提示词。要升为全局由用户在面板里点。
//   - 写入/删除需要用户确认（confirm 规则拦截，弹确认卡）：写错的能在
//     「自我提升 → 记忆」里删掉，删除进回收站、保留期内可恢复。
//
// 归档（删除）走 DELETE /api/self-improve/memory/{id}?deleted_by=ai，面板上会
// 标成「AI 删除的」，与用户自己删的区分开。

func init() {
	register(toolsMemory)
}

// MemoryEntryView 是给模型看的记忆条目形状（不带来源引文等内部细节）。
type MemoryEntryView struct {
	ID             string `json:"id" jsonschema:"记忆 id"`
	Kind           string `json:"kind" jsonschema:"preference / fact / environment"`
	Subject        string `json:"subject" jsonschema:"主题"`
	Content        string `json:"content" jsonschema:"内容（一句话）"`
	ConfirmedCount int    `json:"confirmed_count" jsonschema:"被确认过的次数"`
	Pinned         bool   `json:"pinned,omitempty" jsonschema:"用户钉住的记忆：AI 不能删除也不能改内容（用户自己仍可删改）"`
}

// MemoryListResult 是 memory_list 的返回值。
type MemoryListResult struct {
	Global  []MemoryEntryView `json:"global" jsonschema:"全局记忆（所有项目可见）"`
	Project []MemoryEntryView `json:"project" jsonschema:"本项目记忆"`
}

// MemoryWriteArgs 是 memory_write 的参数。
type MemoryWriteArgs struct {
	Action    string `json:"action" jsonschema:"add（默认，写一条）或 archive（删一条）；看图用 memory_list"`
	Kind      string `json:"kind,omitempty" jsonschema:"preference（用户希望怎样做事）、fact（这个项目已确认的结论）、environment（这台机器有什么）"`
	Subject   string `json:"subject,omitempty" jsonschema:"稳定短主题，同主题会被替换而不是新增"`
	Content   string `json:"content,omitempty" jsonschema:"一句话陈述，不超过 80 字"`
	Quote     string `json:"quote,omitempty" jsonschema:"用户的原话（写 add 时至少给 quote 或来源会话之一）"`
	ID        string `json:"id,omitempty" jsonschema:"archive 时必填：要删的记忆 id（从 memory_list 取）"`
	Reason    string `json:"reason,omitempty" jsonschema:"archive 时说明为什么删（记在条目上）"`
	MessageID int64  `json:"message_id,omitempty" jsonschema:"这条原话所在的消息 id，没有就不填"`
}

// MemoryWriteResult 是 memory_write 的返回值。
type MemoryWriteResult struct {
	OK      bool   `json:"ok" jsonschema:"是否成功"`
	ID      string `json:"id,omitempty" jsonschema:"写入或删除的记忆 id"`
	Action  string `json:"action" jsonschema:"实际执行的动作"`
	Message string `json:"message,omitempty" jsonschema:"给模型看的一句话结果"`
}

// memoryWire 是 GET /api/self-improve/memory 的响应里本工具要读的字段。
type memoryWire struct {
	Global []struct {
		ID             string `json:"id"`
		Kind           string `json:"kind"`
		Subject        string `json:"subject"`
		Content        string `json:"content"`
		ConfirmedCount int    `json:"confirmed_count"`
		Status         string `json:"status"`
		ArchivedAt     string `json:"archived_at"`
		MergedInto     string `json:"merged_into"`
		Pinned         bool   `json:"pinned"`
	} `json:"global"`
	Project []struct {
		ID             string `json:"id"`
		Kind           string `json:"kind"`
		Subject        string `json:"subject"`
		Content        string `json:"content"`
		ConfirmedCount int    `json:"confirmed_count"`
		Status         string `json:"status"`
		ArchivedAt     string `json:"archived_at"`
		MergedInto     string `json:"merged_into"`
		Pinned         bool   `json:"pinned"`
	} `json:"project"`
}

func toolsMemory(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "memory_list",
		Description: "List the confirmed memories (global + the current project): short standing facts about the user, " +
			"this project and the environment that are injected into every prompt. Read it before memory_write so a " +
			"memory is updated rather than duplicated.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		res, err := fetchMemories(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		out, err := textResult(res)
		return out, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "memory_write",
		Description: "Remember something across conversations: a preference (how the user wants things done), a fixed " +
			"fact about this project, or an environment detail. action=add stores one memory (the same subject replaces " +
			"the old entry); action=archive removes one entry (it goes to the recycle bin and can be restored in " +
			"Self-improve > Memory). Use memory_list to see what is already stored. One sentence, at most 80 characters — " +
			"a memory is injected into every prompt. Scope is always the current project; the user can promote an entry " +
			"to global. A memory marked pinned=true was locked by the user: do not archive it and do not replace its " +
			"content. Never store secrets, keys, passwords or long numbers — they are refused. " +
			"Do not store facts that code, AGENTS.md or docs/spec already answer, or one-off implementation " +
			"details (a card's layout/colour/button shape, a field's wording) — keep only what still holds next " +
			"month and a new session cannot learn without reading the code. " +
			"If the thing to remember is long, has several steps, or is something to handle later, use add_todo instead — " +
			"a memory is only a one-line statement.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args MemoryWriteArgs) (*mcp.CallToolResult, any, error) {
		action := strings.ToLower(strings.TrimSpace(args.Action))
		if action == "" {
			action = "add"
		}
		switch action {
		case "add":
			res, err := addMemory(ctx, gw, args)
			if err != nil {
				return nil, nil, err
			}
			out, err := textResult(res)
			return out, nil, err
		case "archive":
			res, err := archiveMemory(ctx, gw, args)
			if err != nil {
				return nil, nil, err
			}
			out, err := textResult(res)
			return out, nil, err
		default:
			return nil, nil, fmt.Errorf("unknown action %q: use add or archive (use memory_list to see what is stored)",
				args.Action)
		}
	})
}

func fetchMemories(ctx context.Context, gw *Gateway) (MemoryListResult, error) {
	var wire memoryWire
	if err := gw.Get(ctx, "/api/self-improve/memory", &wire); err != nil {
		return MemoryListResult{}, errFromGateway(err)
	}
	out := MemoryListResult{Global: []MemoryEntryView{}, Project: []MemoryEntryView{}}
	for _, e := range wire.Global {
		if liveMemory(e.Status, e.ArchivedAt, e.MergedInto) {
			out.Global = append(out.Global, MemoryEntryView{
				ID: e.ID, Kind: e.Kind, Subject: e.Subject, Content: e.Content, ConfirmedCount: e.ConfirmedCount, Pinned: e.Pinned,
			})
		}
	}
	for _, e := range wire.Project {
		if liveMemory(e.Status, e.ArchivedAt, e.MergedInto) {
			out.Project = append(out.Project, MemoryEntryView{
				ID: e.ID, Kind: e.Kind, Subject: e.Subject, Content: e.Content, ConfirmedCount: e.ConfirmedCount, Pinned: e.Pinned,
			})
		}
	}
	return out, nil
}

// liveMemory 复刻服务端「生效中」的判定：applied 且没有归档/合并。
// 已删除的条目留在文件里等保留期到期，不该出现在模型看到的清单里。
func liveMemory(status, archivedAt, mergedInto string) bool {
	return status == "applied" && archivedAt == "" && mergedInto == ""
}

func addMemory(ctx context.Context, gw *Gateway, args MemoryWriteArgs) (MemoryWriteResult, error) {
	subject := strings.TrimSpace(args.Subject)
	content := strings.TrimSpace(args.Content)
	if subject == "" || content == "" {
		return MemoryWriteResult{}, fmt.Errorf("subject and content are both required to add a memory")
	}
	if n := len([]rune(subject)); n > model.MaxMemorySubjectRunes {
		return MemoryWriteResult{}, fmt.Errorf("subject is %d characters, over the %d-character limit for a topic",
			n, model.MaxMemorySubjectRunes)
	}
	if n := len([]rune(content)); n > model.MaxMemoryContentRunes {
		return MemoryWriteResult{}, fmt.Errorf("content is %d characters, over the %d-character limit: "+
			"a memory is injected into every prompt, so cut it down to one short sentence",
			n, model.MaxMemoryContentRunes)
	}
	quote := strings.TrimSpace(args.Quote)
	// 内置专家调用时会把当前对话 id 放进 context（见 callerctx.go）；外部 CLI
	// 不带它，那就必须由模型自己给出用户原话作为出处。
	caller := callerFromContext(ctx)
	if caller.sessionID == "" && quote == "" {
		return MemoryWriteResult{}, fmt.Errorf("a source is required: pass the user's own words in quote " +
			"(or call from a conversation that provides a session id)")
	}

	body := map[string]any{
		"scope":   skillScopeProject,
		"subject": subject,
		"content": content,
	}
	if args.Kind != "" {
		body["kind"] = args.Kind
	}
	if quote != "" {
		body["quote"] = quote
	}
	if caller.sessionID != "" {
		body["session_id"] = caller.sessionID
	}
	if args.MessageID > 0 {
		body["message_id"] = args.MessageID
	}

	var stored struct {
		ID      string `json:"id"`
		Subject string `json:"subject"`
		Content string `json:"content"`
	}
	if err := gw.Post(ctx, "/api/self-improve/memory", body, &stored); err != nil {
		return MemoryWriteResult{}, memoryGatewayErr(err)
	}
	return MemoryWriteResult{
		OK:      true,
		ID:      stored.ID,
		Action:  "add",
		Message: fmt.Sprintf("已记住（id %s，主题「%s」）：%s", stored.ID, stored.Subject, stored.Content),
	}, nil
}

func archiveMemory(ctx context.Context, gw *Gateway, args MemoryWriteArgs) (MemoryWriteResult, error) {
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return MemoryWriteResult{}, fmt.Errorf("id is required for archive: take it from memory_list")
	}
	path := "/api/self-improve/memory/" + url.PathEscape(id) + "?deleted_by=ai"
	if reason := strings.TrimSpace(args.Reason); reason != "" {
		path += "&reason=" + url.QueryEscape(reason)
	}
	if err := gw.Delete(ctx, path, nil); err != nil {
		return MemoryWriteResult{}, memoryGatewayErr(err)
	}
	return MemoryWriteResult{
		OK:      true,
		ID:      id,
		Action:  "archive",
		Message: fmt.Sprintf("已把记忆 %s 移出提示词（进回收站，保留期内可恢复）", id),
	}, nil
}

// memoryGatewayErr 把主进程的状态码翻成模型能据此改写的提示：记忆接口的
// 400 是内容不合规（太长、含敏感内容、缺来源），409 是容量满了，都要让模型
// 看到服务端的原话，而不是一句「请求失败」。
func memoryGatewayErr(err error) error {
	var ge *GatewayError
	if errors.As(err, &ge) {
		switch ge.Status {
		case http.StatusBadRequest:
			return fmt.Errorf("ClawBench refused the memory: %s", ge.Message)
		case http.StatusConflict:
			// 功能关着时接口门控回 409 SelfImproveDisabled——这不是「存满了」，
			// 模型需要知道该说什么（让用户在设置里打开自我提升），而不是换措辞重试。
			if strings.EqualFold(strings.TrimSpace(ge.Message), "SelfImproveDisabled") {
				return fmt.Errorf("the self-improvement feature is turned off in ClawBench, so memories cannot be stored: " +
					"tell the user to enable it in Settings > Self-improvement")
			}
			return fmt.Errorf("memory store refused: %s", ge.Message)
		case http.StatusNotFound:
			return fmt.Errorf("no such memory: %s", ge.Message)
		}
	}
	return err
}
