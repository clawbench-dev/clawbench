package handler

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"clawbench/internal/appagents"
	"clawbench/internal/apphost"
	"clawbench/internal/cardkit"
	"clawbench/internal/plugin/workflow"
	"clawbench/internal/skill"
)

// appDetail 是应用详情页要的全部信息。
//
// 为什么不复用 appEntry：列表只要"够画一行"的字段，详情要的是"排查问题"的字段。
// 塞进同一个结构会让列表每次请求都多读一遍清单、多算一次目录大小，而列表是刷得
// 最勤的那个接口。
//
// 这里返回**清单原文**（command / env / healthPath …），因为它本来就躺在用户自己
// 写的 manifest.json 里，不是秘密；而端口、进程号这些运行期信息只对登录用户可见，
// 和其他应用接口同一道门。
type appDetail struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Version / Author 是清单里的展示信息，平台不据此做任何判断。
	Version string       `json:"version,omitempty"`
	Author  string       `json:"author,omitempty"`
	Kind    apphost.Kind `json:"kind"`
	Icon    string       `json:"icon,omitempty"`
	Hidden  bool         `json:"hidden,omitempty"`

	Capabilities []string      `json:"capabilities,omitempty"`
	MCP          []appMCPEntry `json:"mcp,omitempty"`
	// Agents 是这个应用自带的专家。详情页要展示它们，用户才知道装完应用
	// 会多出哪些专家；实际专家仍然在 agents 表里，这里只是摘要。
	Agents []appagents.Summary `json:"agents,omitempty"`
	// Workflows 是这个应用自带的工作流摘要（只读，装完出现在流程列表里）。
	Workflows []workflow.AppWorkflowSummary `json:"workflows,omitempty"`
	// AgentTools 是这些专家请求的工具权限并集（fs.read / fs.write / exec）。
	AgentTools []string `json:"agentTools,omitempty"`
	// Cards 是这个应用声明的全部聊天卡片。一个应用可以有多张。
	Cards []appCardEntry `json:"cards,omitempty"`
	// ToolRenderers 是这个应用给自己 MCP 工具声明的渲染。卡片与工具渲染是
	// 清单里分开的两段，详情页也是分开的两节列出。
	ToolRenderers []appToolRendererEntry `json:"toolRenderers,omitempty"`
	// Skills 是这个应用目录下 skills/ 里被平台扫到的技能。
	//
	// 清单里**没有**这个字段：技能是放进去就被扫到的数据
	// （{apps}/<id>/skills/<名字>/SKILL.md，见 internal/skill/registry.go 的
	// scanAppSkillDirs）。以前详情页不列它，用户装完应用根本不知道自己
	// 顺带获得了什么能力。
	Skills []appSkill `json:"skills,omitempty"`

	// —— 只有带后台的应用才有 ——

	// Command / WorkingDir / Env 是清单原样：看详情的人通常正是要核对
	// "我这行命令写对了吗"。
	Command    []string          `json:"command,omitempty"`
	WorkingDir string            `json:"workingDir,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// HealthPath 为空表示这个应用没配健康检查，平台只能看进程活没活。
	HealthPath string `json:"healthPath,omitempty"`
	// RestartOnFailure 就是这个应用有没有进程守护。带后台的应用默认开，
	// 清单里显式写 false 才关。
	RestartOnFailure bool `json:"restartOnFailure"`

	// Dir 是应用目录的绝对路径。排查问题时用户要自己去这个目录看东西。
	Dir string `json:"dir"`
	// LogPath 是 app.log 的位置；没有进程的应用没有日志，返回空串。
	LogPath string `json:"logPath,omitempty"`

	Runtime apphost.Runtime `json:"runtime"`

	// Broken 非空表示这个应用的清单读不起来。此时上面的字段大多为零值，
	// 只有 ID、Name（等于目录名）、Dir 和 Broken 有意义。
	Broken string `json:"broken,omitempty"`
}

// appCardEntry 是详情页里的一张卡片：清单原文，加上模块文件的版本。
//
// 版本用于详情页预览时给模块 URL 加 ?v=：作者改了 card.js 后，浏览器不会
// 继续跑缓存里的旧模块。聊天侧用的是同一份修改时间（见 apphost.Registry）。
type appCardEntry struct {
	apphost.Card
	Version string `json:"version,omitempty"`
	// Example 是模型该写的 card 块（一个 `cb-card` 围栏 + JSON），由
	// cardkit.FormatExample 生成。详情页照它展示，作者照抄就不会写错格式——
	// 手写示例正是上一版把标签写法教给所有人的原因。
	Example string `json:"example,omitempty"`
}

// appToolRendererEntry 是详情页里的一条工具渲染，就是清单里声明的那四个
// 字段。
//
// 这里**不去补缺省值**（`entry` 空着就是 `tool.js`、`presentation` 空着就是
// `expand`）：详情页要给用户看的是作者在 manifest.json 里写的东西。通配展开
// 成 `tool:<server>/*` 的归一在 `/api/apps/_renderers` 那一侧做，那是聊天渲染
// 要用的形态，不是作者写的那份。
type appToolRendererEntry struct {
	Server       string   `json:"server"`
	Tools        []string `json:"tools,omitempty"`
	Entry        string   `json:"entry,omitempty"`
	Presentation string   `json:"presentation,omitempty"`
}

// ServeAppDetail 返回单个应用的完整信息：GET /api/apps/<id>/detail。
//
// 与 /status 的区别：/status 只回答"在不在跑、端口几号"，是给轮询用的热路径；
// 这个接口回答"它是什么、怎么配的、坏在哪"，只在用户打开详情页时读一次。
func ServeAppDetail(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	id := appIDFromPath(r, "/detail")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}

	dir := appHost.Registry.Dir(id)
	m, ok := appHost.Registry.Get(id)
	if !ok {
		// 坏掉的应用也要能打开详情：用户最需要的信息恰恰是"它哪里坏了"。
		// 它不在 apps 里，只在 broken 里。
		reason, isBroken := appHost.Registry.Broken()[id]
		if !isBroken {
			writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errAppNotFound})
			return
		}
		writeJSON(w, http.StatusOK, appDetail{
			ID:     id,
			Name:   id,
			Dir:    dir,
			Broken: reason.Error(),
		})
		return
	}

	d := appDetail{
		ID:               m.ID,
		Name:             m.Name,
		Description:      m.Description,
		Version:          m.Version,
		Author:           m.Author,
		Kind:             m.Kind,
		Icon:             appHost.Registry.IconDataURL(m.ID),
		Hidden:           m.Hidden,
		Capabilities:     m.Capabilities,
		Agents:           appagents.SummariesFor(m),
		Workflows:        workflow.SummariesFor(m),
		AgentTools:       appAgentTools(m),
		Skills:           appSkillsOf(dir),
		Command:          m.Command,
		WorkingDir:       m.WorkingDir,
		Env:              m.Env,
		HealthPath:       m.HealthPath,
		RestartOnFailure: appHost.Supervisor.RestartOnFailure(m.ID),
		Dir:              dir,
		Runtime:          appHost.Supervisor.Runtime(m.ID),
	}
	for _, s := range m.MCP {
		d.MCP = append(d.MCP, appMCPEntry{Name: s.Name, Transport: s.Transport})
	}
	// 示例由 cardkit 生成（唯一生成器）：TS 再写一份就会和解析器漂移。
	specs := m.CardSpecs()
	for i, c := range m.Cards {
		entry := appCardEntry{Card: c}
		if i < len(specs) {
			entry.Example = cardkit.FormatExample(specs[i])
		}
		// 卡片模块的版本就是文件的修改时间；读不到就不带版本，前端仍能加载。
		entryFile := c.Entry
		if entryFile == "" {
			entryFile = "card.js"
		}
		if info, err := os.Stat(filepath.Join(dir, entryFile)); err == nil {
			entry.Version = strconv.FormatInt(info.ModTime().UnixNano(), 10)
		}
		d.Cards = append(d.Cards, entry)
	}
	// 工具渲染按清单原样带出：详情页要列"这个应用画哪些工具"，字段一个不少。
	for _, tr := range m.ToolRenderers {
		d.ToolRenderers = append(d.ToolRenderers, appToolRendererEntry{
			Server:       tr.Server,
			Tools:        tr.Tools,
			Entry:        tr.Entry,
			Presentation: tr.Presentation,
		})
	}
	// 只有带后台的应用才会写 app.log（见 apphost.buildCommand）。
	if m.Kind == apphost.KindHosted {
		d.LogPath = filepath.Join(dir, "app.log")
	}
	writeJSON(w, http.StatusOK, d)
}

// appLogTailLines 是详情页日志卡片最多回多少行。
//
// 不是行数越多越好：app.log 上限 4MB（apphost.logCapBytes），真读全文会把一次
// 详情请求变成几兆的响应；而排查"为什么起不来"几乎总在最后几十行里。
const appLogTailLines = 200

// appLogTailBytes 是日志尾部的字节上限，防止单行超长（例如一个巨大的 JSON
// 被打进日志）撑爆响应。两个上限取先到者。
const appLogTailBytes = 256 << 10

// ServeAppLog 返回应用日志的尾部：GET /api/apps/<id>/log。
//
// 路径是 app.log，由平台自己写在应用目录里——所以这里**不接受任何路径参数**，
// 也就不存在"用应用日志接口读别的文件"这条路。
func ServeAppLog(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	id := appIDFromPath(r, "/log")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	m, ok := appHost.Registry.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errAppNotFound})
		return
	}
	if m.Kind != apphost.KindHosted {
		// 只有页面的应用没有进程，也就没有日志。返回空而不是 404：对用户来说
		// "这个应用没有日志"和"日志不存在"是同一件事，不值得多一种错误码。
		writeJSON(w, http.StatusOK, map[string]any{"lines": []string{}})
		return
	}

	path := filepath.Join(appHost.Registry.Dir(id), "app.log")
	lines, err := tailLines(path, appLogTailLines, appLogTailBytes)
	if err != nil {
		// 文件还不存在是正常的：应用从没启动过就没有日志。
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"lines": []string{}})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

// tailLines 读文件末尾最多 maxLines 行、最多 maxBytes 字节。
//
// 只从尾部读：日志是 append-only 而且在长，一次全读进来没有任何好处。
func tailLines(path string, maxLines, maxBytes int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	start := int64(0)
	if size > int64(maxBytes) {
		start = size - int64(maxBytes)
	}
	buf := make([]byte, size-start)
	if _, err := f.ReadAt(buf, start); err != nil {
		return nil, err
	}

	// 截断点几乎总落在一行中间：丢掉它，否则首行是半截。
	if start > 0 {
		if i := indexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		}
	}

	lines := splitLines(buf)
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, nil
}

// indexByte 是 bytes.IndexByte 的本地副本，免得为了一个换行再引一个包。
func indexByte(b []byte, c byte) int {
	for i := range b {
		if b[i] == c {
			return i
		}
	}
	return -1
}

// splitLines 按行切分并去掉末尾空行。
func splitLines(b []byte) []string {
	out := make([]string, 0, 16)
	start := 0
	for i := range b {
		if b[i] != '\n' {
			continue
		}
		out = append(out, trimCR(string(b[start:i])))
		start = i + 1
	}
	if start < len(b) {
		out = append(out, trimCR(string(b[start:])))
	}
	// 末尾空行（文件以 \n 结尾）不算一行。
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// trimCR 去掉 Windows 换行留下的 \r。
func trimCR(s string) string {
	if n := len(s); n > 0 && s[n-1] == '\r' {
		return s[:n-1]
	}
	return s
}

// appSkill 是详情页里“这个应用带了哪些技能”的一行。
//
// 只给名字、说明和是否有命名不一致：技能是放进去就被扫到的，用户在这里
// 关心的是“我装完多了哪些能力”，不是“文件在哪”（那在设置 → 技能里能看到）。
type appSkill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// NameMismatch 表示 SKILL.md 里写的 name 和目录名不一致——按技能规范这是
	// 错的，平台仍会注入，但不能当斜杠命令用。详情页如实标出来。
	NameMismatch bool `json:"nameMismatch,omitempty"`
}

// appSkillsOf 扫描某个应用目录下的 skills/。
//
// 目录不存在是正常的（多数应用没有技能），返回 nil 而不是错误。
func appSkillsOf(appDir string) []appSkill {
	dir := filepath.Join(appDir, "skills")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	found, _ := skill.ScanDirReport(dir, skill.Source{Kind: skill.SourceApp, Dir: dir})
	out := make([]appSkill, 0, len(found))
	for _, s := range found {
		out = append(out, appSkill{
			Name:         s.Name,
			Description:  s.Description,
			NameMismatch: s.NameMismatch,
		})
	}
	return out
}
