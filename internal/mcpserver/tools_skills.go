package mcpserver

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 技能：来源目录、Git 仓库、已发现列表，以及手动同步/重扫。
//
// 写入分两种范围（scope）：
//   - global：所有项目可见，目录走 PATCH /api/config 的 skills.dirs，
//     仓库走同一接口的 skills.repos；
//   - project：只对当前项目生效，走 PUT /api/skills/project-dirs 与
//     /api/skills/project-repos（作用域由 Gateway 带上的项目 cookie 决定）。
//
// 仓库令牌不进工具参数：列表只回报「有没有配」，私有仓库的令牌让用户在设置页
// 填写（令牌一旦作为工具参数传进来就会留在聊天记录里）。编辑其它字段时主进程
// 会按 URL 沿用已存的令牌，不会因为这里没传而清空。

const (
	skillScopeGlobal  = "global"
	skillScopeProject = "project"
)

func init() {
	register(toolsSkills)
}

// skillRepoView 是一个技能仓库的对外形状（令牌只报有无）。
type skillRepoView struct {
	URL       string `json:"url" jsonschema:"仓库地址"`
	Slug      string `json:"slug" jsonschema:"本地检出目录名"`
	HasToken  bool   `json:"has_token" jsonschema:"是否已配置访问令牌（值本身不会返回）"`
	LastError string `json:"last_error,omitempty" jsonschema:"最近一次同步失败的原因"`
}

// skillView 是已发现的一个技能。
type skillView struct {
	Name         string   `json:"name" jsonschema:"技能名（#名字 用它触发）"`
	Description  string   `json:"description" jsonschema:"技能说明"`
	SourceLabel  string   `json:"source_label" jsonschema:"来源：用户目录、Git 仓库或某个智能体自带"`
	Path         string   `json:"path" jsonschema:"SKILL.md 的路径"`
	NameMismatch bool     `json:"name_mismatch,omitempty" jsonschema:"目录名与技能名不一致时无法用 #名字 触发"`
	ShadowedBy   string   `json:"shadowed_by,omitempty" jsonschema:"同名技能里真正生效的那份的路径"`
	Backends     []string `json:"backends,omitempty" jsonschema:"这个技能所在的原生目录属于哪些后端"`
}

// skippedSkillView 是看起来像技能但加载失败的目录。
type skippedSkillView struct {
	Path   string `json:"path" jsonschema:"SKILL.md 路径"`
	Reason string `json:"reason" jsonschema:"失败原因代码"`
}

// ListSkillsResult 是 list_skills 的返回值。
type ListSkillsResult struct {
	Skills       []skillView        `json:"skills" jsonschema:"已发现的技能"`
	Count        int                `json:"count" jsonschema:"技能数量"`
	Dirs         []string           `json:"dirs" jsonschema:"全局用户技能目录"`
	ProjectDirs  []string           `json:"project_dirs,omitempty" jsonschema:"只对当前项目生效的技能目录"`
	Repos        []skillRepoView    `json:"repos" jsonschema:"全局 Git 技能仓库"`
	ProjectRepos []skillRepoView    `json:"project_repos,omitempty" jsonschema:"只对当前项目生效的 Git 技能仓库"`
	Skipped      []skippedSkillView `json:"skipped,omitempty" jsonschema:"加载失败的技能目录"`
	RefreshHours int                `json:"refresh_hours" jsonschema:"自动同步间隔（小时）"`
	LastError    string             `json:"last_error,omitempty" jsonschema:"最近一次同步的全局错误"`
	LastSyncAt   int64              `json:"last_sync_at,omitempty" jsonschema:"最近一次同步时间（Unix 秒）"`
	ProjectPath  string             `json:"project_path,omitempty" jsonschema:"当前项目路径；为空表示没有项目作用域"`
}

// skillsListWire 是 GET /api/skills 的原始响应，只取工具需要的字段。
type skillsListWire struct {
	Dirs         []string           `json:"dirs"`
	ProjectDirs  []string           `json:"project_dirs"`
	Repos        []skillRepoView    `json:"repos"`
	ProjectRepos []skillRepoView    `json:"project_repos"`
	Skills       []skillView        `json:"skills"`
	Skipped      []skippedSkillView `json:"skipped"`
	RefreshHours int                `json:"refresh_hours"`
	LastError    string             `json:"last_error"`
	LastSyncAt   int64              `json:"last_sync_at"`
	ProjectPath  string             `json:"project_path"`
}

// skillRepoInput 是一个待写入的仓库。
//
// 刻意不接受 token：令牌一旦作为工具参数传进来就会留在聊天记录里，违反
// 「凭证不进模型」这条硬规矩。私有仓库的令牌让用户在设置页填；编辑其它字段
// 时主进程会按 URL 沿用已存的令牌，不会因为这里没传而清空。
type skillRepoInput struct {
	URL  string `json:"url" jsonschema:"Git 仓库地址（http/https）"`
	Slug string `json:"slug,omitempty" jsonschema:"本地检出目录名；省略时由 URL 推导"`
}

// UpdateSkillDirsArgs 是 update_skill_dirs 的参数。
type UpdateSkillDirsArgs struct {
	Scope string   `json:"scope" jsonschema:"global = 所有项目可见；project = 只对当前项目生效"`
	Dirs  []string `json:"dirs" jsonschema:"完整的新目录列表，未包含的会被删除；global 必须是绝对路径"`
}

// UpdateSkillReposArgs 是 update_skill_repos 的参数。
type UpdateSkillReposArgs struct {
	Scope string           `json:"scope" jsonschema:"global = 所有项目可见；project = 只对当前项目生效"`
	Repos []skillRepoInput `json:"repos" jsonschema:"完整的新仓库列表，未包含的会被删除"`
}

// RefreshSkillsArgs 是 refresh_skills 的参数。
type RefreshSkillsArgs struct {
	Scope  string `json:"scope,omitempty" jsonschema:"global（默认）或 project"`
	Rescan bool   `json:"rescan,omitempty" jsonschema:"true = 只重扫本地目录，不访问网络；false = 从 Git 拉取最新"`
}

// RefreshSkillsResult 是 refresh_skills 的返回值。
type RefreshSkillsResult struct {
	Mode       string            `json:"mode" jsonschema:"sync 或 rescan"`
	OK         bool              `json:"ok" jsonschema:"是否全部成功"`
	SkillCount int               `json:"skill_count" jsonschema:"重扫/同步后的技能数量"`
	Errors     map[string]string `json:"errors,omitempty" jsonschema:"按仓库地址列出的同步失败原因"`
}

func toolsSkills(srv *mcp.Server, gw *Gateway) {
	toolListSkills(srv, gw)
	toolUpdateSkillDirs(srv, gw)
	toolUpdateSkillRepos(srv, gw)
	toolRefreshSkills(srv, gw)
}

func toolListSkills(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_skills",
		Description: "List discovered skills (name, description, source, path) plus the configured skill directories and " +
			"Git repositories, for both global and current-project scope. Repository tokens are never returned; " +
			"only whether one is stored.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var wire skillsListWire
		if err := gw.Get(ctx, "/api/skills", &wire); err != nil {
			return nil, nil, err
		}
		out := ListSkillsResult{
			Skills:       wire.Skills,
			Count:        len(wire.Skills),
			Dirs:         wire.Dirs,
			ProjectDirs:  wire.ProjectDirs,
			Repos:        wire.Repos,
			ProjectRepos: wire.ProjectRepos,
			Skipped:      wire.Skipped,
			RefreshHours: wire.RefreshHours,
			LastError:    wire.LastError,
			LastSyncAt:   wire.LastSyncAt,
			ProjectPath:  wire.ProjectPath,
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

func toolUpdateSkillDirs(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "update_skill_dirs",
		Description: "Replace the skill directory list for one scope (global or the current project). The list is a full " +
			"replacement: directories not included are removed. Global entries must be absolute paths; project entries " +
			"may be relative to the project root. Pass only list_skills' dirs (global) or project_dirs (project); " +
			"mixing the two changes their scope. Read list_skills first. " +
			"Requires UI confirmation for the project scope (403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args UpdateSkillDirsArgs) (*mcp.CallToolResult, any, error) {
		scope, err := normalizeSkillScope(args.Scope)
		if err != nil {
			return nil, nil, err
		}
		if verr := validateSkillDirs(scope, args.Dirs); verr != nil {
			return nil, nil, verr
		}
		if scope == skillScopeProject {
			return updateProjectSkillDirs(ctx, gw, args.Dirs)
		}
		return updateGlobalSkillDirs(ctx, gw, args.Dirs)
	})
}

func updateProjectSkillDirs(ctx context.Context, gw *Gateway, dirs []string) (*mcp.CallToolResult, any, error) {
	var out struct {
		OK   bool     `json:"ok"`
		Dirs []string `json:"dirs"`
	}
	body := map[string]any{"dirs": dirs}
	if err := gw.Put(ctx, "/api/skills/project-dirs", body, &out); err != nil {
		return nil, nil, fmt.Errorf("写入项目技能目录失败，配置未变更: %w", err)
	}
	res, err := textResult(out)
	return res, nil, err
}

func updateGlobalSkillDirs(ctx context.Context, gw *Gateway, dirs []string) (*mcp.CallToolResult, any, error) {
	body := map[string]any{"skills": map[string]any{"dirs": dirs}}
	if err := gw.Patch(ctx, "/api/config", body, nil); err != nil {
		return nil, nil, fmt.Errorf("写入技能目录失败，配置未变更: %w", err)
	}
	var cfg struct {
		Skills struct {
			Dirs []string `json:"dirs"`
		} `json:"skills"`
	}
	if err := gw.Get(ctx, "/api/config", &cfg); err != nil {
		return nil, nil, err
	}
	res, err := textResult(map[string]any{"ok": true, "dirs": cfg.Skills.Dirs})
	return res, nil, err
}

func toolUpdateSkillRepos(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "update_skill_repos",
		Description: "Replace the Git skill repository list for one scope (global or the current project). The list is a " +
			"full replacement: repositories not included are removed. Private-repo tokens are NOT accepted here (they " +
			"would end up in the conversation); ask the user to set the token in Settings > Skills. Existing tokens " +
			"are kept by URL. Pass only list_skills' repos (global) or project_repos (project); mixing the two " +
			"changes their scope. Read list_skills first. " +
			"Requires UI confirmation for the project scope (403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args UpdateSkillReposArgs) (*mcp.CallToolResult, any, error) {
		scope, err := normalizeSkillScope(args.Scope)
		if err != nil {
			return nil, nil, err
		}
		if verr := validateSkillRepos(args.Repos); verr != nil {
			return nil, nil, verr
		}
		if scope == skillScopeProject {
			return updateProjectSkillRepos(ctx, gw, args.Repos)
		}
		return updateGlobalSkillRepos(ctx, gw, args.Repos)
	})
}

func updateProjectSkillRepos(ctx context.Context, gw *Gateway, repos []skillRepoInput) (*mcp.CallToolResult, any, error) {
	var out struct {
		OK    bool            `json:"ok"`
		Repos []skillRepoView `json:"repos"`
	}
	body := map[string]any{"repos": repos}
	if err := gw.Put(ctx, "/api/skills/project-repos", body, &out); err != nil {
		return nil, nil, fmt.Errorf("写入项目技能仓库失败，配置未变更: %w", err)
	}
	res, err := textResult(out)
	return res, nil, err
}

func updateGlobalSkillRepos(ctx context.Context, gw *Gateway, repos []skillRepoInput) (*mcp.CallToolResult, any, error) {
	body := map[string]any{"skills": map[string]any{"repos": repos}}
	if err := gw.Patch(ctx, "/api/config", body, nil); err != nil {
		return nil, nil, fmt.Errorf("写入技能仓库失败，配置未变更: %w", err)
	}
	var cfg struct {
		Skills struct {
			Repos []skillRepoView `json:"repos"`
		} `json:"skills"`
	}
	if err := gw.Get(ctx, "/api/config", &cfg); err != nil {
		return nil, nil, err
	}
	res, err := textResult(map[string]any{"ok": true, "repos": cfg.Skills.Repos})
	return res, nil, err
}

func toolRefreshSkills(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "refresh_skills",
		Description: "Reload skills. With rescan=true it only re-reads local directories (fast, no network); otherwise it " +
			"pulls the configured Git repositories, which can take a while. A single failing repository is reported " +
			"per URL and does not fail the others. Afterwards use list_skills to see the result.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args RefreshSkillsArgs) (*mcp.CallToolResult, any, error) {
		scope, err := normalizeSkillScope(args.Scope)
		if err != nil {
			return nil, nil, err
		}
		if args.Rescan {
			return rescanSkills(ctx, gw)
		}
		return syncSkills(ctx, gw, scope)
	})
}

func rescanSkills(ctx context.Context, gw *Gateway) (*mcp.CallToolResult, any, error) {
	var out struct {
		OK         bool `json:"ok"`
		SkillCount int  `json:"skill_count"`
	}
	if err := gw.Post(ctx, "/api/skills/rescan", nil, &out); err != nil {
		return nil, nil, err
	}
	res, err := textResult(RefreshSkillsResult{Mode: "rescan", OK: out.OK, SkillCount: out.SkillCount})
	return res, nil, err
}

func syncSkills(ctx context.Context, gw *Gateway, scope string) (*mcp.CallToolResult, any, error) {
	path := "/api/skills/refresh"
	if scope == skillScopeProject {
		path += "?scope=project"
	}
	var out struct {
		OK         bool              `json:"ok"`
		SkillCount int               `json:"skill_count"`
		Errors     map[string]string `json:"errors"`
	}
	if err := gw.Post(ctx, path, nil, &out); err != nil {
		// 同步可能仍在后台继续（服务端不依赖本次请求存活），别让模型以为全废了。
		return nil, nil, fmt.Errorf("触发技能同步失败（服务端可能仍在后台继续，稍后用 list_skills 确认）: %w", err)
	}
	res, err := textResult(RefreshSkillsResult{Mode: "sync", OK: out.OK, SkillCount: out.SkillCount, Errors: out.Errors})
	return res, nil, err
}

// normalizeSkillScope 只接受 global / project；空串按 global。
func normalizeSkillScope(s string) (string, error) {
	switch strings.TrimSpace(strings.ToLower(s)) {
	case "", skillScopeGlobal:
		return skillScopeGlobal, nil
	case skillScopeProject:
		return skillScopeProject, nil
	default:
		return "", fmt.Errorf("scope 必须是 global 或 project，收到 %q", s)
	}
}

// validateSkillDirs 在弹确认之前挡掉必然被主进程拒绝的输入。
func validateSkillDirs(scope string, dirs []string) error {
	for i, d := range dirs {
		if strings.TrimSpace(d) == "" {
			return fmt.Errorf("dirs[%d] 不能为空", i)
		}
		if scope == skillScopeGlobal && !filepath.IsAbs(d) {
			return fmt.Errorf("dirs[%d] 必须是绝对路径（全局目录不接受相对路径）：%q", i, d)
		}
	}
	return nil
}

// validateSkillRepos 检查每个仓库都有合法 URL。
func validateSkillRepos(repos []skillRepoInput) error {
	for i, r := range repos {
		u := strings.TrimSpace(r.URL)
		if u == "" {
			return fmt.Errorf("repos[%d].url 不能为空", i)
		}
		if _, err := url.ParseRequestURI(u); err != nil {
			return fmt.Errorf("repos[%d].url 不是合法地址：%q", i, r.URL)
		}
	}
	return nil
}
