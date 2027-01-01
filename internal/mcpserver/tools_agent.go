//nolint:goconst // JSON response field names are domain strings, not config constants
package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"clawbench/internal/avatar"
	"clawbench/internal/model"
)

// 专家管理工具：列表、查看、创建（克隆 / 自定义 ACP）、修改、删除、两级自检。
//
// 与旧的 /cb-agent 斜杠命令相比，这里把「怎么调接口」固化在工具里：项目作用域
// 由 Gateway 带上的 cookie 决定，模型不再需要拼 base URL、令牌或 cookie。
//
// 两条安全边界：
//   - 删除是危险动作。本文件只做实现，执行前的用户确认由主进程统一拦截。
//   - 创建后必须自检。新建出来的专家「看起来建好了」和「真能用」在没有自检
//     之前完全一样，所以工具描述里明确要求模型接着调 self_test_agent；若自检
//     失败，模型必须如实报告，而不是宣称成功。

func init() {
	register(toolsAgent)
}

// ── 共享响应结构 ──

// ToolPolicyView 是内置专家工具授权的可读形状（与 model.ToolPolicy 的
// JSON 字段一致）。零值表示什么工具都不给。
type ToolPolicyView struct {
	Allow []string `json:"allow"`
	// RestrictToWorkDir 是文件工具的工作目录栅栏（专家级安全边界）。
	RestrictToWorkDir bool `json:"restrictToWorkDir,omitempty"`
	// ToolBudgets 是这套专家所在智能体运行框架的预算（轮数 / 工具调用 /
	// 子任务 / 并发 / 命令超时）。预算属于框架、不属某个专家，所以它在
	// harness 上，这里只是顺带展示（见 ToolBudgetsView）。
	ToolBudgets ToolBudgetsView `json:"toolBudgets"`
}

// ToolBudgetsView 是框架级工具预算的可读形状（与 model.ToolBudgets 一致）。
type ToolBudgetsView struct {
	MaxRounds            int `json:"maxRounds,omitempty"`
	MaxToolCalls         int `json:"maxToolCalls,omitempty"`
	MaxSubagents         int `json:"maxSubagents,omitempty"`
	MaxParallelSubagents int `json:"maxParallelSubagents,omitempty"`
	BashTimeoutSec       int `json:"bashTimeoutSec,omitempty"`
}

// agentRecord 是 GET /api/agents 里单个专家的原始记录，只保留工具需要的字段。
// 模型价格、ACP 缓存、派生能力位由前端消费，这里不取。
//
// 注意：列表里的 agent 是 model.Agent 的嵌入包装，字段名走 model.Agent 的
// json tag（驼峰 preferredModel），不是 PATCH body 的下划线名。
type agentRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Specialty string `json:"specialty"`
	Backend   string `json:"backend"`
	// HarnessID is the harness instance the agent runs on. The model list and
	// every capability bit belong to that row, so a refresh targets it.
	HarnessID               string `json:"harnessId"`
	Transport               string `json:"transport"`
	AcpCommand              string `json:"acpCommand"`
	PreferredModel          string `json:"preferredModel"`
	PreferredMode           string `json:"preferredMode"`
	PreferredThinkingEffort string `json:"preferredThinkingEffort"`
	CustomSystemPrompt      string `json:"customSystemPrompt"`
	Models                  []struct {
		ID string `json:"id"`
	} `json:"models"`
	Disabled bool `json:"disabled"`
	// Default 是 defaultAgent 的标记。GET /api/agents 的 agent 行本身不带
	// default 字段（顶层 defaultAgent 才是权威），fetchAgentList 读取后回填。
	Default    bool   `json:"-"`
	ProjectID  *int64 `json:"projectId"`
	ProviderID *int64 `json:"providerId"`
	// SourceApp 非空表示这是应用自带的专家：应用清单里的 skills / mcp 只是
	// 它的初始勾选；之后跟普通专家一样按同一张清单判断（见 model.ServerPicked）。
	SourceApp  string    `json:"sourceApp"`
	MCPServers mcpPolicy `json:"mcpServers"`
	// SkillAllow 是这个专家显式勾上的技能名；SkillUnpicked 是显式取消的。
	// 两边都没写的技能按来源默认表判断（系统内置、自我提升维护的技能、应用自带、用户主动加
	// 的默认勾上；扫描发现的默认不勾）。
	SkillAllow    []string `json:"skillAllow"`
	SkillUnpicked []string `json:"skillUnpicked"`
	// ToolPolicy 是内置专家的工具授权；外部 CLI 忽略它。
	ToolPolicy ToolPolicyView `json:"toolPolicy"`
	// HarnessToolBudgets 是它所在智能体运行框架的工具预算（GET /api/harnesses
	// 读出来，填进 ToolPolicy.ToolBudgets 供模型看）。
	HarnessToolBudgets ToolBudgetsView `json:"-"`
	// AvatarStyle 只用来告诉模型「头像是什么风格」；头像原始 SVG 不返回。
	AvatarStyle string `json:"avatarStyle"`
	Avatar      string `json:"avatar"`
}

// modelIDs 把模型列表压成 id 数组。
func (r agentRecord) modelIDs() []string {
	ids := make([]string, 0, len(r.Models))
	for _, m := range r.Models {
		ids = append(ids, m.ID)
	}
	return ids
}

// agentListResponse 对应 GET /api/agents 的响应，只取工具需要的部分。
type agentListResponse struct {
	Agents       []agentRecord `json:"agents"`
	DefaultAgent string        `json:"defaultAgent"`
}

// fetchAgentList 拉一次列表，供列表工具与「按 id 找专家」共用。
func fetchAgentList(ctx context.Context, gw *Gateway) (agentListResponse, error) {
	var list agentListResponse
	if err := gw.Get(ctx, "/api/agents", &list); err != nil {
		return agentListResponse{}, err
	}
	// 默认标记来自顶层 defaultAgent，回填到每一行，按 id 取详情的调用方
	// 就不用再拿一次列表。
	for i := range list.Agents {
		list.Agents[i].Default = list.Agents[i].ID == list.DefaultAgent
	}
	return list, nil
}

// errAgentNotFound 按 id 找不到专家时的统一文案。带上可用 id 列表，
// 模型能据此自己改正，不必再猜一次。
func errAgentNotFound(list agentListResponse, id string) error {
	ids := make([]string, 0, len(list.Agents))
	for _, r := range list.Agents {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return fmt.Errorf("当前项目中找不到专家 %q（当前项目没有任何可见的专家，先用 list_agents 确认）", id)
	}
	return fmt.Errorf("当前项目中找不到专家 %q（可用：%s；先用 list_agents 确认 id）", id, strings.Join(ids, ", "))
}

// fetchAgentByID 按 id 找专家，找不到时用统一文案。
//
// 没有「按 id 单查」的接口，列表端点已按当前项目过滤，正是模型视角下可见的
// 那一批。本包多个模块（专家工具、MCP 策略工具）都靠它，只此一份实现，
// 免得同一件事出现两套错误文案。
func fetchAgentByID(ctx context.Context, gw *Gateway, id string) (agentRecord, error) {
	if strings.TrimSpace(id) == "" {
		return agentRecord{}, fmt.Errorf("agent_id 不能为空")
	}
	list, err := fetchAgentList(ctx, gw)
	if err != nil {
		return agentRecord{}, err
	}
	for _, r := range list.Agents {
		if r.ID == id {
			return r, nil
		}
	}
	return agentRecord{}, errAgentNotFound(list, id)
}

// toolPolicyWithBudgets 把框架预算填进工具授权视图里，让模型在 get_agent 一次
// 就能看到「这个专家能碰什么 + 它所在框架的预算」。
func toolPolicyWithBudgets(p ToolPolicyView, b ToolBudgetsView) ToolPolicyView {
	p.ToolBudgets = b
	return p
}

// fetchHarnessByID 按 id 找智能体运行框架（GET /api/harnesses 列表里取）。
func fetchHarnessByID(ctx context.Context, gw *Gateway, id string) (harnessRecord, error) {
	if strings.TrimSpace(id) == "" {
		return harnessRecord{}, fmt.Errorf("harness id 不能为空")
	}
	var resp struct {
		Harnesses []harnessRecord `json:"harnesses"`
	}
	if err := gw.Get(ctx, "/api/harnesses", &resp); err != nil {
		return harnessRecord{}, err
	}
	for _, h := range resp.Harnesses {
		if h.ID == id {
			return h, nil
		}
	}
	return harnessRecord{}, fmt.Errorf("找不到智能体运行框架 %q", id)
}

// harnessRecord 是 GET /api/harnesses 里单个框架里工具需要的那几个字段。
type harnessRecord struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	ToolBudgets ToolBudgetsView `json:"toolBudgets"`
}

// ── 精简视图 ──

// AgentSummary 是列表和写操作返回给模型的精简信息：能定位、能辨认即可。
type AgentSummary struct {
	ID             string   `json:"id" jsonschema:"专家 ID，后续工具都靠它"`
	Name           string   `json:"name" jsonschema:"显示名"`
	Backend        string   `json:"backend" jsonschema:"后端类型（如 codebuddy、claude、builtin、custom-acp）"`
	Models         []string `json:"models,omitempty" jsonschema:"该专家可用的模型 ID 列表"`
	PreferredModel string   `json:"preferredModel,omitempty" jsonschema:"默认模型，空表示由专家自己决定"`
	Disabled       bool     `json:"disabled" jsonschema:"是否已停用（停用后不出现在任何新建入口）"`
}

func summarizeAgent(r agentRecord) AgentSummary {
	return AgentSummary{
		ID:             r.ID,
		Name:           r.Name,
		Backend:        r.Backend,
		Models:         r.modelIDs(),
		PreferredModel: r.PreferredModel,
		Disabled:       r.Disabled,
	}
}

// ── list_agents ──

type listAgentsArgs struct{}

// AgentListResult 是 list_agents 的返回值。
type AgentListResult struct {
	Agents       []AgentSummary `json:"agents" jsonschema:"当前项目可见的专家"`
	DefaultAgent string         `json:"defaultAgent,omitempty" jsonschema:"默认专家的 ID"`
}

func toolListAgents(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_agents",
		Description: "List the AI agents visible in the current project (including disabled ones) with ids, names, " +
			"backends and models. Use it to resolve an agent id.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ listAgentsArgs) (*mcp.CallToolResult, any, error) {
		list, err := fetchAgentList(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		out := AgentListResult{
			Agents:       make([]AgentSummary, 0, len(list.Agents)),
			DefaultAgent: list.DefaultAgent,
		}
		for _, r := range list.Agents {
			out.Agents = append(out.Agents, summarizeAgent(r))
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ── get_agent ──

// GetAgentArgs 是 get_agent 的参数。
type GetAgentArgs struct {
	AgentID string `json:"agent_id" jsonschema:"专家 ID，先从 list_agents 取得"`
}

// AgentDetail 是 get_agent 的返回值：比列表多出用户可改的配置项，
// 但不含头像原始数据、模型价格与派生能力位。
type AgentDetail struct {
	ID                      string         `json:"id" jsonschema:"专家 ID"`
	Name                    string         `json:"name" jsonschema:"显示名"`
	Specialty               string         `json:"specialty,omitempty" jsonschema:"专长描述"`
	Backend                 string         `json:"backend" jsonschema:"后端类型"`
	Transport               string         `json:"transport" jsonschema:"传输方式：acp-stdio 或 in-process"`
	AcpCommand              string         `json:"acpCommand,omitempty" jsonschema:"ACP 启动命令（仅自定义 ACP 专家可改）"`
	Models                  []string       `json:"models,omitempty" jsonschema:"可用模型 ID"`
	PreferredModel          string         `json:"preferredModel,omitempty" jsonschema:"默认模型"`
	PreferredMode           string         `json:"preferredMode,omitempty" jsonschema:"默认 ACP 模式，空表示用专家默认"`
	PreferredThinkingEffort string         `json:"preferredThinkingEffort,omitempty" jsonschema:"默认思考深度"`
	CustomSystemPrompt      string         `json:"customSystemPrompt,omitempty" jsonschema:"用户追加的系统提示词"`
	Disabled                bool           `json:"disabled" jsonschema:"是否已停用"`
	Default                 bool           `json:"default" jsonschema:"是否为默认专家（默认专家不能删除、不能停用、不能限定项目）"`
	ProjectScoped           bool           `json:"projectScoped" jsonschema:"是否只在本项目可见"`
	ProviderID              *int64         `json:"providerId,omitempty" jsonschema:"绑定的模型提供商 ID；空表示不绑定"`
	SkillAllow              []string       `json:"skillAllow" jsonschema:"显式勾上的技能名（注入系统提示词）"`
	SkillUnpicked           []string       `json:"skillUnpicked" jsonschema:"显式取消的技能名"`
	ToolPolicy              ToolPolicyView `json:"toolPolicy" jsonschema:"内置专家的工具授权；外部 CLI 忽略"`
	AvatarStyle             string         `json:"avatarStyle,omitempty" jsonschema:"头像风格；空表示默认"`
	HasAvatar               bool           `json:"hasAvatar" jsonschema:"是否设置过头像（原始图片不返回）"`
}

// agentDetail 把原始记录转成对外详情；get_agent 与 update_agent 共用，
// 免得两处字段一多一少。
func agentDetail(r agentRecord) AgentDetail {
	return AgentDetail{
		ID:                      r.ID,
		Name:                    r.Name,
		Specialty:               r.Specialty,
		Backend:                 r.Backend,
		Transport:               r.Transport,
		AcpCommand:              r.AcpCommand,
		Models:                  r.modelIDs(),
		PreferredModel:          r.PreferredModel,
		PreferredMode:           r.PreferredMode,
		PreferredThinkingEffort: r.PreferredThinkingEffort,
		CustomSystemPrompt:      r.CustomSystemPrompt,
		Disabled:                r.Disabled,
		Default:                 r.Default,
		ProjectScoped:           r.ProjectID != nil,
		ProviderID:              r.ProviderID,
		SkillAllow:              r.SkillAllow,
		SkillUnpicked:           r.SkillUnpicked,
		ToolPolicy:              toolPolicyWithBudgets(r.ToolPolicy, r.HarnessToolBudgets),
		AvatarStyle:             r.AvatarStyle,
		HasAvatar:               r.Avatar != "",
	}
}

func toolGetAgent(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "get_agent",
		Description: "Show one agent's full configuration (backend, command, models, default model/mode/thinking effort, " +
			"system prompt, disabled, project scope). Read it before update_agent.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args GetAgentArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.AgentID) == "" {
			return nil, nil, fmt.Errorf("agent_id 不能为空")
		}
		r, err := fetchAgentByID(ctx, gw, args.AgentID)
		if err != nil {
			return nil, nil, err
		}
		if h, herr := fetchHarnessByID(ctx, gw, r.HarnessID); herr == nil {
			r.HarnessToolBudgets = h.ToolBudgets
		}
		res, err := textResult(agentDetail(r))
		return res, nil, err
	})
}

// ── create_agent ──

// CreateAgentArgs 是 create_agent 的参数。
//
// 两种形态由参数是否携带 SourceID 区分，与 POST /api/agents 的两种 body 一一
// 对应：
//   - 克隆：source_id + name
//   - 自定义 ACP：name + acp_command
//
// 两者都不传或都传时直接报错，不替模型猜。服务端不接受客户端指定 backend，
// 所以这里也没有 backend 参数。
type CreateAgentArgs struct {
	Name       string `json:"name" jsonschema:"新专家的显示名，全局唯一"`
	SourceID   string `json:"source_id,omitempty" jsonschema:"克隆形态：被克隆的专家 ID（来自 list_agents），克隆会继承它的后端、命令与模型"`
	AcpCommand string `json:"acp_command,omitempty" jsonschema:"自定义 ACP 形态：启动其 ACP 服务端的命令，如 trae acp；按空格拆分，不支持引号"`
}

// CreateAgentResult 是 create_agent 的返回值。
type CreateAgentResult struct {
	Agent    AgentSummary `json:"agent" jsonschema:"新建的专家"`
	NextStep string       `json:"nextStep" jsonschema:"下一步必须做的事"`
}

func toolCreateAgent(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "create_agent",
		Description: "Create an agent in exactly one of two shapes: clone (source_id + name) or custom ACP " +
			"(name + acp_command). If the user's request fits neither, ask instead of guessing. " +
			"Names are globally unique; a duplicate returns 409 — ask for another name. " +
			"After creating, always run self_test_agent before telling the user it works; never claim success from the create call alone.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args CreateAgentArgs) (*mcp.CallToolResult, any, error) {
		name := strings.TrimSpace(args.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("name 不能为空")
		}
		sourceID := strings.TrimSpace(args.SourceID)
		acpCommand := strings.TrimSpace(args.AcpCommand)
		if (sourceID == "") == (acpCommand == "") {
			return nil, nil, fmt.Errorf(
				"必须且只能选择一种创建方式：克隆已有专家传 source_id，创建自定义 ACP 专家传 acp_command",
			)
		}

		body := map[string]string{"name": name}
		if sourceID != "" {
			body["source_id"] = sourceID
		} else {
			body["acp_command"] = acpCommand
		}

		var created agentRecord
		if err := gw.Post(ctx, "/api/agents", body, &created); err != nil {
			return nil, nil, err
		}
		res, err := textResult(CreateAgentResult{
			Agent:    summarizeAgent(created),
			NextStep: "Call self_test_agent with this id now. If it reports failures, fix them with update_agent and re-run, then report the failing detail verbatim instead of saying the agent works.",
		})
		return res, nil, err
	})
}

// ── update_agent ──

// ToolPolicyPatch 是 update_agent 里 tool_policy 的入参：只有传了的字段会变，
// 其余沿用当前值（主进程的 PATCH 是整份替换，合并必须在这里做，否则改一个
// 字段会把预算和沙箱开关一起清零）。
type ToolPolicyPatch struct {
	Allow             *[]string `json:"allow,omitempty" jsonschema:"授予的能力：fs.read / fs.write / exec；exec 隐含另外两项"`
	RestrictToWorkDir *bool     `json:"restrictToWorkDir,omitempty" jsonschema:"true = 文件工具只能在工作目录内"`
}

// ToolBudgetsPatch 是 update_agent 里 tool_budgets 的入参：只有传了的字段会变。
// 预算是智能体运行框架的（同一框架下所有专家共用），所以它写在 harness 上。
type ToolBudgetsPatch struct {
	MaxRounds            *int `json:"maxRounds,omitempty" jsonschema:"每回合最多几轮模型往返，0 = 不限"`
	MaxToolCalls         *int `json:"maxToolCalls,omitempty" jsonschema:"每回合最多几次工具调用，0 = 不限"`
	MaxSubagents         *int `json:"maxSubagents,omitempty" jsonschema:"每回合最多几个子专家，0 = 不限"`
	MaxParallelSubagents *int `json:"maxParallelSubagents,omitempty" jsonschema:"最多几个子专家同时跑，超出的排队；0 = 默认 4"`
	BashTimeoutSec       *int `json:"bashTimeoutSec,omitempty" jsonschema:"单条命令超时（秒），0 = 默认"`
}

// UpdateAgentArgs 是 update_agent 的参数。指针字段表示「是否修改」：
// nil 表示不改，非 nil 表示写入该值（包括空串、false）。
type UpdateAgentArgs struct {
	AgentID                 string            `json:"agent_id" jsonschema:"要修改的专家 ID"`
	Name                    *string           `json:"name,omitempty" jsonschema:"新显示名，全局唯一"`
	Specialty               *string           `json:"specialty,omitempty" jsonschema:"专长描述"`
	PreferredModel          *string           `json:"preferred_model,omitempty" jsonschema:"默认模型，须为 models 里的 id；空串交给专家决定"`
	PreferredMode           *string           `json:"preferred_mode,omitempty" jsonschema:"默认 ACP 模式，必须是该专家上报过的模式"`
	PreferredThinkingEffort *string           `json:"preferred_thinking_effort,omitempty" jsonschema:"默认思考深度（low / medium / high），须为支持的等级"`
	CustomSystemPrompt      *string           `json:"custom_system_prompt,omitempty" jsonschema:"用户追加的系统提示词"`
	AcpCommand              *string           `json:"acp_command,omitempty" jsonschema:"ACP 启动命令，仅自定义 ACP 专家（backend=custom-acp）可改；内置后端改会报错"`
	Disabled                *bool             `json:"disabled,omitempty" jsonschema:"是否停用；默认专家不能停用"`
	AutoApprove             *bool             `json:"auto_approve,omitempty" jsonschema:"新会话是否默认自动批准工具调用"`
	ProjectScope            *bool             `json:"project_scope,omitempty" jsonschema:"true 只在本项目可见，false 恢复全局；默认专家不能限定"`
	SortOrder               *int              `json:"sort_order,omitempty" jsonschema:"排序号，0 起，越小越靠前"`
	SkillAllow              *[]string         `json:"skill_allow,omitempty" jsonschema:"显式勾上的技能名（完整替换）；未在两份名单里的按来源默认表"`
	SkillUnpicked           *[]string         `json:"skill_unpicked,omitempty" jsonschema:"显式取消的技能名（完整替换）"`
	ToolPolicy              *ToolPolicyPatch  `json:"tool_policy,omitempty" jsonschema:"内置专家的工具授权（能力开关与工作目录栅栏）；只改传了的字段，其余保持当前值"`
	ToolBudgets             *ToolBudgetsPatch `json:"tool_budgets,omitempty" jsonschema:"工具预算（轮数/工具调用/子任务/并发/命令超时）——写在专家所在的智能体运行框架上，同一框架下所有专家共用；只改传了的字段"`
	ProviderID              *int64            `json:"provider_id,omitempty" jsonschema:"绑定的模型提供商 ID（先用 list_model_providers 查）；0 表示解绑"`
	Avatar                  *string           `json:"avatar,omitempty" jsonschema:"头像原始 SVG 或 data:image URI；一般让用户在设置页挑选，不要自己画"`
}

// UpdateAgentResult 是 update_agent 的返回值。
type UpdateAgentResult struct {
	Agent    AgentDetail `json:"agent" jsonschema:"修改后的专家（含技能白名单与工具授权）"`
	NextStep string      `json:"nextStep" jsonschema:"下一步建议"`
}

func toolUpdateAgent(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "update_agent",
		Description: "Change an agent's configuration; only the fields you pass are changed. Check current values with " +
			"get_agent first (model/mode/effort must be ones the agent supports, else 400). acp_command only for custom " +
			"ACP agents. Requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min). " +
			"Verify with self_test_agent afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args UpdateAgentArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.AgentID) == "" {
			return nil, nil, fmt.Errorf("agent_id 不能为空")
		}
		body, err := buildAgentPatch(ctx, gw, args)
		if err != nil {
			return nil, nil, err
		}
		// 预算的框架 PATCH 先算好（只读：取当前值合并、本地校验），等专家这一层
		// 写成功再发。以前是在 buildAgentPatch 里就发出去，专家 PATCH 被拒
		// （用户点拒绝确认卡 / 400）时预算已经写进框架了——调用方看到失败，
		// 配置却改了一半。
		var harnessPatch map[string]any
		if args.ToolBudgets != nil {
			harnessPatch, err = planToolBudgetsPatch(ctx, gw, args)
			if err != nil {
				return nil, nil, err
			}
		}
		if len(body) == 1 && harnessPatch == nil {
			return nil, nil, fmt.Errorf("没有要修改的字段")
		}
		var updated agentRecord
		if len(body) == 1 { // 只有 id：预算写框架，专家这一层没改
			r, ferr := fetchAgentByID(ctx, gw, args.AgentID)
			if ferr != nil {
				return nil, nil, ferr
			}
			updated = r
		} else if patchErr := gw.Patch(ctx, "/api/agents", body, &updated); patchErr != nil {
			return nil, nil, patchErr
		}
		if harnessPatch != nil {
			if hErr := gw.Patch(ctx, "/api/harnesses", harnessPatch, nil); hErr != nil {
				return nil, nil, fmt.Errorf("专家这一层已改，但工具预算没写进智能体运行框架（%w）", hErr)
			}
		}
		if h, herr := fetchHarnessByID(ctx, gw, updated.HarnessID); herr == nil {
			updated.HarnessToolBudgets = h.ToolBudgets
		}
		res, err := textResult(UpdateAgentResult{
			// PATCH /api/agents 回的是完整的 model.Agent（不是差量），所以这里
			// 直接展示它；若将来改成只回改动字段，必须改成回读一次列表。
			Agent:    agentDetail(updated),
			NextStep: "Call self_test_agent with this id to confirm the agent still works, then report what changed.",
		})
		return res, nil, err
	})
}

// buildAgentPatch 把参数压成 PATCH /api/agents 的 body。nil 指针不写入，
// 这样「不改」与「改成零值」不会混淆。
//
// tool_policy 需要先读当前值：主进程对它是整份替换，只传一个字段会把其余
// 字段清零（预算变成不限、沙箱开关关掉），所以合并只能在这里做。
func buildAgentPatch(ctx context.Context, gw *Gateway, args UpdateAgentArgs) (map[string]any, error) {
	body := map[string]any{"id": args.AgentID}
	if err := applyAgentScalars(body, args); err != nil {
		return nil, err
	}
	if args.SkillAllow != nil {
		// 空数组是合法值（什么都没显式勾），不能当成「没传」。
		body["skill_allow"] = *args.SkillAllow
	}
	if args.SkillUnpicked != nil {
		body["skill_unpicked"] = *args.SkillUnpicked
	}
	if err := applyToolPolicyPatch(ctx, gw, body, args); err != nil {
		return nil, err
	}
	if err := applyProviderPatch(body, args.ProviderID); err != nil {
		return nil, err
	}
	if err := applyAvatarPatch(body, args.Avatar); err != nil {
		return nil, err
	}
	return body, nil
}

// applyAgentScalars 处理所有「传了就写、没传就不写」的普通字段。
func applyAgentScalars(body map[string]any, args UpdateAgentArgs) error {
	// name 传了空串是非法值（服务端会拒）；本地先说清楚，省一次往返。
	if args.Name != nil && strings.TrimSpace(*args.Name) == "" {
		return fmt.Errorf("name 不能为空")
	}
	for key, v := range map[string]*string{
		"name":                      args.Name,
		"specialty":                 args.Specialty,
		"preferred_model":           args.PreferredModel,
		"preferred_mode":            args.PreferredMode,
		"preferred_thinking_effort": args.PreferredThinkingEffort,
		"custom_system_prompt":      args.CustomSystemPrompt,
		"acp_command":               args.AcpCommand,
	} {
		if v != nil {
			body[key] = *v
		}
	}
	for key, v := range map[string]*bool{
		"disabled":      args.Disabled,
		"auto_approve":  args.AutoApprove,
		"project_scope": args.ProjectScope,
	} {
		if v != nil {
			body[key] = *v
		}
	}
	if args.SortOrder != nil {
		if *args.SortOrder < 0 {
			return fmt.Errorf("sort_order 不能为负数")
		}
		body["sort_order"] = *args.SortOrder
	}
	return nil
}

// applyToolPolicyPatch 读当前授权再合并，避免整份替换把没传的字段清零。
func applyToolPolicyPatch(ctx context.Context, gw *Gateway, body map[string]any, args UpdateAgentArgs) error {
	if args.ToolPolicy == nil {
		return nil
	}
	current, err := fetchAgentByID(ctx, gw, args.AgentID)
	if err != nil {
		return err
	}
	merged, err := mergeToolPolicy(current.ToolPolicy, *args.ToolPolicy)
	if err != nil {
		return err
	}
	body["tool_policy"] = merged
	return nil
}

// planToolBudgetsPatch 把预算写成「框架 PATCH 的 body」（只读，不发请求）。
//
// 预算是框架级的（同一框架下所有专家共用）：并发上限是模型端点的限流，
// 命令超时是机器的。先读 harness 当前值再合并，与工具授权同样的理由——整份
// 替换会把没传的字段清零。真正发出去由调用方在专家 PATCH 成功之后做（见
// toolUpdateAgent）：先发这里的话，专家那一层被拒时预算已经改了。
func planToolBudgetsPatch(ctx context.Context, gw *Gateway, args UpdateAgentArgs) (map[string]any, error) {
	agent, err := fetchAgentByID(ctx, gw, args.AgentID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(agent.HarnessID) == "" {
		return nil, fmt.Errorf("专家 %s 没有智能体运行框架，无法设置工具预算", args.AgentID)
	}
	h, err := fetchHarnessByID(ctx, gw, agent.HarnessID)
	if err != nil {
		return nil, err
	}
	merged, err := mergeToolBudgets(h.ToolBudgets, *args.ToolBudgets)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":           agent.HarnessID,
		"tool_budgets": merged,
	}, nil
}

// applyProviderPatch 处理提供商绑定：0 = 解绑（发 null），正数 = 绑定。
func applyProviderPatch(body map[string]any, id *int64) error {
	if id == nil {
		return nil
	}
	switch {
	case *id < 0:
		return fmt.Errorf("provider_id 不能为负数")
	case *id == 0:
		// null = 解绑，回到 CLI 自己的配置。
		body["provider_id"] = nil
	default:
		body["provider_id"] = *id
	}
	return nil
}

// applyAvatarPatch 只做格式预检；空串表示清空头像。
func applyAvatarPatch(body map[string]any, value *string) error {
	if value == nil {
		return nil
	}
	if *value != "" && !avatar.Validate([]byte(*value)) {
		return fmt.Errorf("avatar 不是合法的 SVG 或 data:image URI（大小/格式不合规）")
	}
	body["avatar"] = *value
	return nil
}

// mergeToolPolicy 用当前值补齐没传的字段，并校验枚举。
//
// 预算不在这里：它属于智能体运行框架（见 ToolBudgetsPatch），专家这一份只剩
// 能力开关与工作目录栅栏。
func mergeToolPolicy(cur ToolPolicyView, patch ToolPolicyPatch) (map[string]any, error) {
	allow := cur.Allow
	if patch.Allow != nil {
		allow = make([]string, 0, len(*patch.Allow))
		for _, c := range *patch.Allow {
			c = strings.TrimSpace(c)
			switch c {
			case model.CapFSRead, model.CapFSWrite, model.CapExec:
				allow = append(allow, c)
			default:
				return nil, fmt.Errorf("tool_policy.allow 只接受 %s / %s / %s，收到 %q",
					model.CapFSRead, model.CapFSWrite, model.CapExec, c)
			}
		}
	}
	restrict := cur.RestrictToWorkDir
	if patch.RestrictToWorkDir != nil {
		restrict = *patch.RestrictToWorkDir
	}
	return map[string]any{
		"allow":             allow,
		"restrictToWorkDir": restrict,
	}, nil
}

// mergeToolBudgets 用当前值补齐没传的预算字段，并校验范围（负数与超时上限）。
//
// 上限与主进程的 model.ValidateToolBudgets 同一口径：超了主进程会 400，但
// 模型拿到的是笼统的「请求非法」，不如本地直接说清是哪一个字段、上限多少。
func mergeToolBudgets(cur ToolBudgetsView, patch ToolBudgetsPatch) (map[string]any, error) {
	maxRounds := pickInt(patch.MaxRounds, cur.MaxRounds)
	maxToolCalls := pickInt(patch.MaxToolCalls, cur.MaxToolCalls)
	maxSubagents := pickInt(patch.MaxSubagents, cur.MaxSubagents)
	maxParallel := pickInt(patch.MaxParallelSubagents, cur.MaxParallelSubagents)
	bashTimeoutSec := pickInt(patch.BashTimeoutSec, cur.BashTimeoutSec)
	for name, v := range map[string]int{
		"maxRounds": maxRounds, "maxToolCalls": maxToolCalls,
		"maxSubagents": maxSubagents, "maxParallelSubagents": maxParallel,
		"bashTimeoutSec": bashTimeoutSec,
	} {
		if v < 0 {
			return nil, fmt.Errorf("tool_budgets.%s 不能为负数", name)
		}
	}
	if bashTimeoutSec > model.MaxBashTimeoutSec {
		return nil, fmt.Errorf("tool_budgets.bashTimeoutSec 不能超过 %d 秒", model.MaxBashTimeoutSec)
	}
	return map[string]any{
		"maxRounds":            maxRounds,
		"maxToolCalls":         maxToolCalls,
		"maxSubagents":         maxSubagents,
		"maxParallelSubagents": maxParallel,
		"bashTimeoutSec":       bashTimeoutSec,
	}, nil
}

func pickInt(v *int, fallback int) int {
	if v != nil {
		return *v
	}
	return fallback
}

// ── delete_agent ──

// DeleteAgentArgs 是 delete_agent 的参数。
type DeleteAgentArgs struct {
	AgentID string `json:"agent_id" jsonschema:"要删除的专家 ID"`
}

// DeleteAgentResult 是 delete_agent 的返回值。
type DeleteAgentResult struct {
	Deleted            string `json:"deleted" jsonschema:"已删除的专家 ID"`
	ReplacementAgentID string `json:"replacementAgentId" jsonschema:"接管其会话的默认专家 ID"`
	ReplacementName    string `json:"replacementName" jsonschema:"接管其会话的默认专家名称"`
	Sessions           int    `json:"sessions" jsonschema:"被转交的会话数"`
	Tasks              int    `json:"tasks" jsonschema:"被转交的定时任务数"`
	Groups             int    `json:"groups" jsonschema:"被转交的群成员关系数"`
}

func toolDeleteAgent(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "delete_agent",
		Description: "Delete an agent. Its conversations, group memberships and scheduled tasks move to the default agent " +
			"(counts in the response). The default agent cannot be deleted; a live turn returns 409, ask the user to stop it. " +
			"Destructive: requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min). " +
			"Only delete the agent the user named.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args DeleteAgentArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.AgentID) == "" {
			return nil, nil, fmt.Errorf("agent_id 不能为空")
		}
		// DELETE /api/agents 的 id 在请求体里，不在路径上。
		body := map[string]any{"id": args.AgentID}
		var out DeleteAgentResult
		// gw.Delete 只发无 body 的 DELETE，这里要带 id，所以走通用 do。
		if err := gw.do(ctx, http.MethodDelete, "/api/agents", body, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ── self_test_agent / deep_self_test_agent ──

// SelfTestArgs 是两个自检工具共用的参数。
type SelfTestArgs struct {
	AgentID string `json:"agent_id" jsonschema:"要自检的专家 ID"`
}

// SelfTestCheck 是一项自检结果。
type SelfTestCheck struct {
	Key    string `json:"key" jsonschema:"检查项标识"`
	Status string `json:"status" jsonschema:"ok / warn / fail"`
	Detail string `json:"detail,omitempty" jsonschema:"具体说明；失败时会点出是哪个命令、后端或模型不对"`
}

// SelfTestResult 是 self_test_agent 的返回值。
type SelfTestResult struct {
	AgentID string          `json:"agentId" jsonschema:"被测专家 ID"`
	OK      bool            `json:"ok" jsonschema:"是否没有失败项（warn 不算失败）"`
	Passed  int             `json:"passed" jsonschema:"通过项数"`
	Failed  int             `json:"failed" jsonschema:"失败项数"`
	Warned  int             `json:"warned" jsonschema:"警告项数（降级但可用，如 ACP 专家首轮前尚未上报模型）"`
	Checks  []SelfTestCheck `json:"checks" jsonschema:"逐项结果"`
}

// DeepSelfTestDeep 是深度自检里真实回合的结果。
type DeepSelfTestDeep struct {
	Reply      string `json:"reply,omitempty" jsonschema:"模型的实际回复"`
	Transport  string `json:"transport,omitempty" jsonschema:"实际使用的传输方式（来自落库的元数据）"`
	StopReason string `json:"stopReason,omitempty" jsonschema:"停止原因，如 end_turn"`
	Model      string `json:"model,omitempty" jsonschema:"本轮实际请求的模型，空表示交给专家决定"`
	DurationMs int64  `json:"durationMs" jsonschema:"耗时（毫秒）"`
}

// DeepSelfTestResult 是 deep_self_test_agent 的返回值。
type DeepSelfTestResult struct {
	OK     bool              `json:"ok" jsonschema:"整轮是否成功"`
	Error  string            `json:"error,omitempty" jsonschema:"失败原因（具体到可执行层面，如可执行文件缺失、握手失败）"`
	Deep   *DeepSelfTestDeep `json:"deep,omitempty" jsonschema:"真实回合结果"`
	Static SelfTestResult    `json:"static" jsonschema:"先跑的静态自检结果"`
}

// agentSubPath 拼出带转义 id 的子资源路径，避免 id 里的 / 或 % 破坏路由。
func agentSubPath(id, suffix string) string {
	return "/api/agents/" + url.PathEscape(id) + suffix
}

// harnessSubPath 同 agentSubPath，针对 /api/harnesses 下的实例子资源。
func harnessSubPath(id, suffix string) string {
	return "/api/harnesses/" + url.PathEscape(id) + suffix
}

func toolSelfTest(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "self_test_agent",
		Description: "Static self-test of an agent (no tokens, no process spawned): checks config and files, returns checks " +
			"with status ok/warn/fail. Treat fail as a blocker and relay its detail; warn is not a failure. " +
			"Run after create_agent and after any config change.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args SelfTestArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.AgentID) == "" {
			return nil, nil, fmt.Errorf("agent_id 不能为空")
		}
		var out SelfTestResult
		if err := gw.Post(ctx, agentSubPath(args.AgentID, "/self-test"), map[string]any{}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

func toolDeepSelfTest(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "deep_self_test_agent",
		Description: "Deep self-test: sends ONE real short message and waits for the reply (up to ~90 s). " +
			"COSTS TOKENS/MONEY — only when the user asked to verify/test the agent. Runs the static checks first and " +
			"refuses if they fail, so run self_test_agent before it. On failure relay the error verbatim.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args SelfTestArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.AgentID) == "" {
			return nil, nil, fmt.Errorf("agent_id 不能为空")
		}
		var out DeepSelfTestResult
		if err := gw.Post(ctx, agentSubPath(args.AgentID, "/self-test-deep"), map[string]any{}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// toolsAgent 注册本模块全部工具。
func toolsAgent(srv *mcp.Server, gw *Gateway) {
	toolListAgents(srv, gw)
	toolGetAgent(srv, gw)
	toolCreateAgent(srv, gw)
	toolUpdateAgent(srv, gw)
	toolDeleteAgent(srv, gw)
	toolSelfTest(srv, gw)
	toolDeepSelfTest(srv, gw)
}
