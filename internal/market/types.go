// Package market 是 MCP / 技能 / 应用三个市场的「目录层」。
//
// 它只负责发现和安装：装完的东西仍然落在原来的位置（config.yaml 的
// mcp.servers、{DataDir}/skills、{DataDir}/apps），所以已有的测试、握手、
// 同步、启停逻辑全部继续适用。三种市场没有统一协议——每家一个适配器，
// 外壳（源列表 / 浏览 / 详情 / 安装）共用。
//
// 依赖方向：market 可以引 model / cfgwrite / apphost / skill；不能引 handler。
// 应用落位（StageArchive → 停旧进程 → Commit）需要 handler 里的 appHost，
// 所以那一步由 handler 调 market.DownloadAppArchive 之后自己在 handler
// 包内完成。
package market

import "fmt"

// Kinds are the three market kinds.
const (
	KindMCP    = "mcp"
	KindSkills = "skills"
	KindApps   = "apps"
)

// Source types. A type belongs to exactly one kind.
const (
	TypeMCPRegistry       = "mcp-registry"
	TypeSkillsSh          = "skills-sh"
	TypeClaudeMarketplace = "claude-marketplace"
	TypeAppIndex          = "clawbench-app-index"
	TypeSkillIndex        = "clawbench-skill-index"
)

// kindTypes is the accepted source types per kind. An unknown type is
// rejected outright: there is no "guess what this is" fallback.
var kindTypes = map[string][]string{
	KindMCP:    {TypeMCPRegistry},
	KindSkills: {TypeSkillsSh, TypeClaudeMarketplace, TypeSkillIndex},
	KindApps:   {TypeAppIndex},
}

// ValidKind reports whether kind is one of the three markets.
func ValidKind(kind string) bool {
	_, ok := kindTypes[kind]
	return ok
}

// ValidType reports whether typ is a known source type for kind.
func ValidType(kind, typ string) bool {
	for _, t := range kindTypes[kind] {
		if t == typ {
			return true
		}
	}
	return false
}

// ValidTypes lists the accepted types for a kind (for error messages).
func ValidTypes(kind string) []string {
	return kindTypes[kind]
}

// Source is one market source as the API sees it. Fields the client must never
// see (the token) are excluded; HasToken stands in for them.
type Source struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	Builtin  bool   `json:"builtin"`
	Enabled  bool   `json:"enabled"`
	HasToken bool   `json:"has_token"`
	// Token is the stored credential. It never appears in JSON: the API
	// exposes HasToken instead, and only the adapters read it.
	Token string `json:"-"`
}

// Item is one market entry in a list.
type Item struct {
	SourceID    string   `json:"source_id"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Publisher   string   `json:"publisher"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	Icon        string   `json:"icon"`
	Installs    int64    `json:"installs"`
	Verified    bool     `json:"verified"`
	Categories  []string `json:"categories"`
	// InstallName is the local name an install will use by default (MCP: the
	// sanitized name segment; skills: the skill name; apps: the app id). The
	// page compares it — not Name, which is a display title — against the
	// installed entries to decide "已安装", and uses it as the default name.
	InstallName string `json:"install_name,omitempty"`
}

// EnvVar / HeaderSpec describe an input the installer must collect.
type EnvVar struct {
	Name        string `json:"name"`
	Required    bool   `json:"required"`
	Secret      bool   `json:"secret"`
	Description string `json:"description"`
	Default     string `json:"default"`
}

// MCPDetail describes how an MCP server will be run or reached.
type MCPDetail struct {
	Transport     string   `json:"transport"`
	Command       string   `json:"command"`
	Args          []string `json:"args"`
	URL           string   `json:"url"`
	Env           []EnvVar `json:"env"`
	Headers       []EnvVar `json:"headers"`
	Tools         int      `json:"tools"`
	ToolNames     []string `json:"tool_names"`
	SuggestedName string   `json:"suggested_name"`
}

// SkillDetail describes a skill package.
type SkillDetail struct {
	Files      int    `json:"files"`
	Preview    string `json:"preview"`
	InstallDir string `json:"install_dir"`
	// SHA256 is the package digest an indexed skill source publishes, used
	// by the update check in addition to the version label.
	SHA256 string `json:"sha256,omitempty"`
}

// AppDetail describes an app package.
type AppDetail struct {
	Size               int64    `json:"size"`
	SHA256             string   `json:"sha256"`
	Capabilities       []string `json:"capabilities"`
	Agents             int      `json:"agents"`
	MCP                int      `json:"mcp"`
	Skills             int      `json:"skills"`
	MinPlatformVersion string   `json:"min_platform_version"`
}

// Detail is an Item plus the fields of exactly one kind.
type Detail struct {
	Item
	Homepage string       `json:"homepage"`
	License  string       `json:"license"`
	MCP      *MCPDetail   `json:"mcp,omitempty"`
	Skill    *SkillDetail `json:"skill,omitempty"`
	App      *AppDetail   `json:"app,omitempty"`
}

// InstallRequest is the common body of POST /api/markets/{kind}/install.
type InstallRequest struct {
	SourceID string            `json:"source_id"`
	ID       string            `json:"id"`
	Env      map[string]string `json:"env"`
	Headers  map[string]string `json:"headers"`
	Name     string            `json:"name"`
	Replace  bool              `json:"replace"`
}

// InstallResult is the common install response.
type InstallResult struct {
	OK       bool   `json:"ok"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Replaced bool   `json:"replaced"`
	// Hash is the content hash recorded in the ledger (skills). Empty for
	// kinds that compare versions.
	Hash string `json:"-"`
}

// ListResult is one page of items.
type ListResult struct {
	Items      []Item `json:"items"`
	NextCursor string `json:"next_cursor"`
}

// Adapter is one source type's protocol implementation.
type Adapter interface {
	// List returns one page of items. cursor is opaque to the caller.
	List(src Source, q Cursor, limit int) (ListResult, error)
	// Detail fetches one item.
	Detail(src Source, id string) (*Detail, error)
}

// Cursor is what an adapter receives: the search text plus the adapter's own
// continuation token ("" = first page).
type Cursor struct {
	Query string
	After string
}

// ErrorKind classifies an install/list failure so the handler can pick a
// status code and the client can show the step that failed.
type ErrorKind int

const (
	// ErrSource: the source could not be reached or returned garbage.
	ErrSource ErrorKind = iota + 1
	// ErrNotFound: the item does not exist in the source.
	ErrNotFound
	// ErrConflict: a local name collision that needs the user's decision.
	ErrConflict
	// ErrUnsupported: the source declares something we do not install
	// (npm plugins, archive/command sources, unknown transports).
	ErrUnsupported
	// ErrRuntime: a required local runner (npx / uvx / docker) is missing.
	ErrRuntime
	// ErrVerify: integrity check (sha256 / content hash) failed.
	ErrVerify
	// ErrLocal: writing the local store failed.
	ErrLocal
	// ErrConfig: the source configuration itself is invalid (bad type, dup id).
	ErrConfig
)

// Error carries a kind plus a human message. The message is shown verbatim to
// the user (the contract says the client must not translate it into a generic
// "install failed"), so it names the source and the step.
type Error struct {
	Kind   ErrorKind
	Source string
	Msg    string
	// SuggestedName is set for ErrConflict on MCP names.
	SuggestedName string
}

func (e *Error) Error() string {
	if e.Source != "" {
		return fmt.Sprintf("%s: %s", e.Source, e.Msg)
	}
	return e.Msg
}

func newErr(kind ErrorKind, source, format string, args ...any) *Error {
	return &Error{Kind: kind, Source: source, Msg: fmt.Sprintf(format, args...)}
}
