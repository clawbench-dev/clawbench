package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
)

// 详情接口要回答的是"这个应用是什么、怎么配的"，不是"在不在跑"——后者是
// /status 的活。这组测试钉住的是详情页真正依赖的那几个字段确实被带出来了。
func TestServeAppDetail_HostedCarriesManifest(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "full")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"full","name":"完整","kind":"hosted",
		"description":"带后台的样例",
		"command":["go","run","main.go"],
		"workingDir":"backend",
		"env":{"TODO_ENV":"prod"},
		"healthPath":"/healthz",
		"capabilities":["ai.ask","notify.write"]
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/full/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got appDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (body %s)", err, rec.Body.String())
	}

	if got.ID != "full" || got.Name != "完整" {
		t.Errorf("id/name = %q/%q", got.ID, got.Name)
	}
	if got.Description != "带后台的样例" {
		t.Errorf("description = %q", got.Description)
	}
	// 启动命令原样带出来：详情页上用户要核对的就是这一行。
	if strings.Join(got.Command, " ") != "go run main.go" {
		t.Errorf("command = %v", got.Command)
	}
	if got.WorkingDir != "backend" {
		t.Errorf("workingDir = %q", got.WorkingDir)
	}
	if got.Env["TODO_ENV"] != "prod" {
		t.Errorf("env = %v", got.Env)
	}
	// 健康检查为空时前端要能说"没配"，所以这个字段必须存在且为空串，
	// 不能被 omitempty 吃掉——这里配了，验的是值本身。
	if got.HealthPath != "/healthz" {
		t.Errorf("healthPath = %q", got.HealthPath)
	}
	// 带后台的应用默认开守护：清单没写也应该是 true，详情页不能显示「关」。
	if !got.RestartOnFailure {
		t.Error("hosted app must default to supervised")
	}
	if len(got.Capabilities) != 2 {
		t.Errorf("capabilities = %v", got.Capabilities)
	}
	// 带后台的应用一定有 app.log 的位置。
	if !strings.HasSuffix(got.LogPath, filepath.Join("full", "app.log")) {
		t.Errorf("logPath = %q", got.LogPath)
	}
	if got.Dir != appDir {
		t.Errorf("dir = %q, want %q", got.Dir, appDir)
	}
}

// 只有页面的应用没有进程，也就没有日志和启动命令。这时 logPath 必须为空——
// 否则详情页会显示一个永远不存在的路径。
func TestServeAppDetail_FrontendHasNoLogPath(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "lite")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"lite","name":"轻","kind":"frontend","capabilities":["ai.ask"]}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/lite/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got appDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.LogPath != "" {
		t.Errorf("纯前端应用不该有日志路径，得到 %q", got.LogPath)
	}
	if len(got.Command) != 0 {
		t.Errorf("纯前端应用不该有启动命令，得到 %v", got.Command)
	}
}

// 坏掉的应用必须**能打开详情**：用户最需要的信息恰恰是"它哪里坏了"。
// 这条守的是"别把它当成 404 一枪打死"。
func TestServeAppDetail_BrokenAppStillOpens(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "bad")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 未知字段：清单对拼错的字段名零容忍（DisallowUnknownFields），这类
	// 清单会整条落进 broken。这正是用户最常踩的一种——手写完拼错一个键。
	//nolint:misspell // 故意拼错：这条用例验证的就是未知字段被拒绝
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(`{"id":"bad","name":"坏","kind":"hosted","capabilites":["ai.ask"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/bad/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("坏应用详情应当仍可打开，status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got appDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Broken == "" {
		t.Error("坏应用必须带上 broken 原因，否则详情页无法说明哪里坏了")
	}
}

// 不存在的应用要 404，而不是返回一个空壳详情——前端靠它判定"没了"。
func TestServeAppDetail_NotFound(t *testing.T) {
	dir := t.TempDir()
	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/ghost/detail", http.NoBody))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// 日志接口只回尾部：一次全读会把详情请求变成几兆的响应。
func TestServeAppLog_ReturnsTailOnly(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "chatty")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"chatty","name":"吵","kind":"hosted","command":["go","run","."]}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	// 写 500 行，只该回最后 200 行。
	var sb strings.Builder
	for i := range 500 {
		sb.WriteString("line-")
		sb.WriteString(strings.Repeat("x", 0))
		sb.WriteString(itoa(i))
		sb.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(appDir, "app.log"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppLog(rec, httptest.NewRequest(http.MethodGet, "/api/apps/chatty/log", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != appLogTailLines {
		t.Fatalf("回的行数 = %d, want %d", len(got.Lines), appLogTailLines)
	}
	// 最后一行必须是最后写进去的那一行：尾部截取不能错位。
	if got.Lines[len(got.Lines)-1] != "line-499" {
		t.Errorf("最后一行 = %q, want line-499", got.Lines[len(got.Lines)-1])
	}
}

// 从没启动过的应用没有 app.log，这是正常的，不是错误。
func TestServeAppLog_MissingFileIsEmpty(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "fresh")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"fresh","name":"新","kind":"hosted","command":["go","run","."]}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppLog(rec, httptest.NewRequest(http.MethodGet, "/api/apps/fresh/log", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200（没有日志不是错误）", rec.Code)
	}
}

// setAppHostForTest 装配托管器并在用例结束时复位。
//
// 复位不是洁癖：appHost 是包级变量，同包的其它用例假设它是 nil（"没装配就
// 503"那条分支），漏了复位会让它们随机失败。
func setAppHostForTest(t *testing.T, rt *AppHostRuntime) {
	t.Helper()
	SetAppHost(rt)
	t.Cleanup(func() { SetAppHost(nil) })
}

// itoa 避免为一个测试再引 strconv 的噪音。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// 一个应用可以声明多张卡片，详情接口必须把它们全带出来——详情页是用户
// 唯一能看到"我这个应用到底给聊天提供了哪几种卡片"的地方。
func TestServeAppDetail_MultipleCardsAndSkills(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "rich")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 技能是目录约定：放进去就被扫到，清单里没有对应字段。
	skillDir := filepath.Join(appDir, "skills", "todo-tasks")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillBody := "---\nname: todo-tasks\ndescription: 管理待办清单\n---\n\n# 待办\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillBody), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"rich","name":"丰富","kind":"frontend","hidden":true,
		"cards":[
			{"tag":"todo","title":"待办","prompt":"p","promptScope":"always","fallback":"待办 #{{id}}",
			 "attributes":[{"name":"id","required":true,"type":"number"}],
			 "demo":{"attributes":{"id":1},"data":{"id":1,"title":"样例"}}},
			{"tag":"todo-digest","title":"汇总","prompt":"p","promptScope":"always","fallback":"汇总"}
		]
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "card.js"), []byte("export function mount() {}"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/rich/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got appDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Cards) != 2 {
		t.Fatalf("卡片数 = %d, want 2 (%+v)", len(got.Cards), got.Cards)
	}
	if got.Cards[0].Tag != "todo" || got.Cards[1].Tag != "todo-digest" {
		t.Errorf("卡片标签 = %q/%q", got.Cards[0].Tag, got.Cards[1].Tag)
	}
	// 详情页直接拿 demo 渲染样例；模块版本用于给 URL 加 ?v=，避免跑旧缓存。
	if got.Cards[0].Demo == nil || string(got.Cards[0].Demo.Attributes["id"]) != "1" {
		t.Fatalf("demo 没带出来: %+v", got.Cards[0].Demo)
	}
	if len(got.Cards[0].Demo.Data) == 0 {
		t.Fatal("demo.data 没带出来")
	}
	if got.Cards[0].Version == "" {
		t.Error("卡片版本应当来自模块文件的修改时间")
	}
	// 示例是 card 块的唯一生成器产出的：一个 cb-card 围栏 + JSON，
	// 详情页照抄它就不会写出坏格式（上一版手写的是旧标签写法）。
	if !strings.Contains(got.Cards[0].Example, "```cb-card\n") ||
		!strings.Contains(got.Cards[0].Example, `{"card":"todo","data":{"id":1}}`) {
		t.Errorf("卡片示例 = %q", got.Cards[0].Example)
	}
	if !strings.Contains(got.Cards[1].Example, `"card":"todo-digest"`) {
		t.Errorf("没有属性的卡片示例 = %q", got.Cards[1].Example)
	}
	if len(got.Skills) != 1 || got.Skills[0].Name != "todo-tasks" {
		t.Fatalf("技能 = %+v", got.Skills)
	}
	if got.Skills[0].Description != "管理待办清单" {
		t.Errorf("技能说明 = %q", got.Skills[0].Description)
	}
}

// 没有 skills/ 目录是常态，不能报错也不能让详情打不开。
func TestServeAppDetail_NoSkillsIsFine(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "plain")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"),
		[]byte(`{"id":"plain","name":"普通","kind":"frontend"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/plain/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got appDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Skills) != 0 || len(got.Cards) != 0 {
		t.Fatalf("应当既无卡片也无技能: skills=%+v cards=%+v", got.Skills, got.Cards)
	}
}

// The detail page must show the app's built-in agents too, not just the list.
func TestServeAppDetail_CarriesAgents(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "with-agent")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"with-agent","name":"带智能体","kind":"frontend",
		"agents":[{"id":"butler","name":"管家","description":"帮你干活","prompt":"help","tools":{"read":true}}]
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	old := model.GetAgentList()
	model.ReplaceAgents(
		map[string]*model.Agent{"app.with-agent.butler": {
			ID: "app.with-agent.butler", Name: "管家", Specialty: "帮你干活",
			SourceApp: "with-agent", SourceKey: "butler",
		}},
		[]*model.Agent{{
			ID: "app.with-agent.butler", Name: "管家", Specialty: "帮你干活",
			SourceApp: "with-agent", SourceKey: "butler",
		}},
	)
	t.Cleanup(func() { model.ReplaceAgents(nil, old) })

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/with-agent/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got appDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (body %s)", err, rec.Body.String())
	}
	if len(got.Agents) != 1 || got.Agents[0].Name != "管家" {
		t.Fatalf("agents = %+v", got.Agents)
	}
	if len(got.AgentTools) != 1 || got.AgentTools[0] != model.CapFSRead {
		t.Fatalf("agentTools = %v", got.AgentTools)
	}
}

// 应用给自带的 MCP 工具声明了渲染，详情接口必须把这几条带出来——详情页要
// 列"这个应用画哪些工具、怎么呈现"，这是唯一的数据来源。
func TestServeAppDetail_CarriesToolRenderers(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "acme")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"acme","name":"部署助手","kind":"frontend",
		"mcp":[{"name":"acme","transport":"http","url":"https://acme.internal/mcp"}],
		"toolRenderers":[
			{"server":"acme","tools":["deploy"],"entry":"deploy-tool.js","presentation":"expand"},
			{"server":"acme","tools":["status"],"entry":"status-tool.js","presentation":"inline"}
		]
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/acme/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got appDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (body %s)", err, rec.Body.String())
	}
	if len(got.ToolRenderers) != 2 {
		t.Fatalf("工具渲染条数 = %d, want 2 (%+v)", len(got.ToolRenderers), got.ToolRenderers)
	}
	first, second := got.ToolRenderers[0], got.ToolRenderers[1]
	if first.Server != "acme" || strings.Join(first.Tools, ",") != "deploy" {
		t.Errorf("第一条绑定 = %q/%v", first.Server, first.Tools)
	}
	if first.Entry != "deploy-tool.js" || first.Presentation != "expand" {
		t.Errorf("第一条 entry/presentation = %q/%q", first.Entry, first.Presentation)
	}
	if second.Server != "acme" || strings.Join(second.Tools, ",") != "status" ||
		second.Entry != "status-tool.js" || second.Presentation != "inline" {
		t.Errorf("第二条 = %+v", second)
	}
}

// 没声明工具渲染的应用，详情里不能出现 toolRenderers 这个键——空数组会让
// 详情页以为"声明了但没有条目"，跟"没声明"是两件事。
func TestServeAppDetail_NoToolRenderersOmitsField(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "plain-tools")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"),
		[]byte(`{"id":"plain-tools","name":"普通","kind":"frontend"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := apphost.NewRegistry(dir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	setAppHostForTest(t, &AppHostRuntime{Registry: reg, Supervisor: apphost.NewSupervisor(reg)})

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/plain-tools/detail", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "toolRenderers") {
		t.Errorf("没声明工具渲染时不该带 toolRenderers 字段: %s", rec.Body.String())
	}
}
