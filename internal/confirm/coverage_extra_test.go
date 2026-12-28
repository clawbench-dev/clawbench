package confirm

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/middleware"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jsonReq(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (failingReader) Close() error             { return nil }

func bodyErrorReq(method, path string) *http.Request {
	r := httptest.NewRequest(method, path, http.NoBody)
	r.Body = failingReader{}
	return r
}

func TestDescribeBranches(t *testing.T) {
	origTask := taskLookup
	origServers := mcpServerNamesLookup
	origPort := portMappingLookup
	origColl := kbCollectionLookup
	origDoc := kbDocumentLookup
	t.Cleanup(func() {
		taskLookup = origTask
		mcpServerNamesLookup = origServers
		portMappingLookup = origPort
		kbCollectionLookup = origColl
		kbDocumentLookup = origDoc
	})

	// 设置器。
	SetMCPToolSwitchesLookup(func() map[string]bool { return nil })
	SetPortMappingLookup(func(localPort int) (model.ForwardedPort, bool) {
		return model.ForwardedPort{Name: "m", Host: "h", Port: localPort}, true
	})
	SetKBCollectionLookup(func(id int64) (string, bool) { return "库" + string(rune('0'+id)), id < 10 })
	SetKBDocumentLookup(func(id int64) (string, bool) { return "文档" + string(rune('0'+id)), id < 10 })
	// nil 不应覆盖已有查询。
	SetPortMappingLookup(nil)
	require.NotNil(t, portMappingLookup)

	// /api/agents 命中专家名。
	origAgents := model.GetAgentList()
	model.ReplaceAgents(map[string]*model.Agent{"a1": {ID: "a1", Name: "小助手"}}, []*model.Agent{{ID: "a1", Name: "小助手"}})
	t.Cleanup(func() { model.ReplaceAgents(nil, origAgents) })
	desc := Describe(Rule{}, jsonReq(http.MethodPost, "/api/agents", `{"id":"a1"}`))
	assert.Contains(t, desc, "专家「小助手」")

	// /api/kb/collections：按 id 与按名称。
	assert.Contains(t, Describe(Rule{}, jsonReq(http.MethodDelete, "/api/kb/collections?id=1", "")), "知识库「库1」")
	assert.Contains(t, Describe(Rule{}, jsonReq(http.MethodPost, "/api/kb/collections", `{"name":"新库"}`)), "知识库「新库」")
	assert.Equal(t, "知识库 #99", kbCollectionLabel(99))
	kbCollectionLookup = nil
	assert.Equal(t, "知识库 #5", kbCollectionLabel(5))
	SetKBCollectionLookup(func(id int64) (string, bool) { return "库" + string(rune('0'+id)), id < 10 })

	// 文档接口：id、path、url、collection_id。
	desc = Describe(Rule{}, jsonReq(http.MethodPost, "/api/kb/documents?id=2", `{"path":"/a/b/report.pdf","url":"https://example.com/x","collection_id":3}`))
	assert.Contains(t, desc, "文档「文档2」")
	assert.Contains(t, desc, "文件「report.pdf」")
	assert.Contains(t, desc, "链接「https://example.com/x」")
	assert.Contains(t, desc, "知识库「库3」")
	assert.Equal(t, int64(0), queryID(jsonReq(http.MethodGet, "/api/kb/documents?id=-1", "")))
	assert.Equal(t, int64(0), queryID(jsonReq(http.MethodGet, "/api/kb/documents?id=abc", "")))
	assert.Equal(t, int64(7), queryID(jsonReq(http.MethodGet, "/api/kb/documents?id=7", "")))
	kbDocumentLookup = nil
	assert.Equal(t, "文档 #4", kbDocumentLabel(4))
	kbDocumentLookup = origDoc

	// 配置：default_agent、user、skills、mcp。
	desc = Describe(Rule{}, jsonReq(http.MethodPut, "/api/config", `{"default_agent":"codebuddy","user":{"nickname":"昵称","profile":"简介"},"skills":{"dirs":["/a","/b"],"repos":[{"url":"u"}]},"mcp":{"servers":[{"name":"s1"}]}}`))
	assert.Contains(t, desc, "默认专家改为「codebuddy」")
	assert.Contains(t, desc, "称谓改为「昵称」")
	assert.Contains(t, desc, "自我介绍改为 2 字")
	assert.Contains(t, desc, "技能目录：2 个")
	assert.Contains(t, desc, "技能仓库：1 个")
	assert.Contains(t, desc, "MCP")
	assert.Contains(t, Describe(Rule{}, jsonReq(http.MethodPut, "/api/config", `{"user":{"nickname":"","profile":""}}`)), "清空称谓")
	assert.Contains(t, Describe(Rule{}, jsonReq(http.MethodPut, "/api/config", `{"user":{"profile":""}}`)), "清空自我介绍")
	assert.Equal(t, "各项服务配置", Describe(Rule{}, bodyErrorReq(http.MethodPut, "/api/config")))
	assert.Equal(t, "各项服务配置", Describe(Rule{}, jsonReq(http.MethodPut, "/api/config", `{bad`)))
	assert.Equal(t, "各项服务配置", Describe(Rule{}, jsonReq(http.MethodPut, "/api/config", `{}`)))

	// 记忆写入与删除。
	assert.Contains(t, Describe(Rule{}, jsonReq(http.MethodPost, "/api/self-improve/memory", `{"subject":"主题","content":"内容"}`)), "记忆「主题」：内容")
	assert.Equal(t, "记忆 mem-1", describeMemoryWrite(jsonReq(http.MethodDelete, "/api/self-improve/memory/mem-1", "")))
	assert.Equal(t, "", describeMemoryWrite(jsonReq(http.MethodDelete, "/api/self-improve/memory/", "")))
	assert.Equal(t, "", describeMemoryWrite(jsonReq(http.MethodDelete, "/api/self-improve/memory", "")))
	assert.Equal(t, "", describeMemoryWrite(jsonReq(http.MethodPost, "/api/self-improve/memory", "")))
	assert.Equal(t, "", describeMemoryWrite(jsonReq(http.MethodPost, "/api/self-improve/memory", `{bad`)))
	assert.Equal(t, "", describeMemoryWrite(jsonReq(http.MethodPost, "/api/self-improve/memory", `{"subject":" ","content":" "}`)))
	assert.Equal(t, "", describeMemoryWrite(bodyErrorReq(http.MethodPost, "/api/self-improve/memory")))

	// 技能写入。
	assert.Equal(t, "新建技能「my-skill」", describeSkillWrite(jsonReq(http.MethodPost, "/api/skills", `{"name":"my-skill","action":"create"}`)))
	assert.Equal(t, "修改技能「my-skill」", describeSkillWrite(jsonReq(http.MethodPut, "/api/skills", `{"name":" my-skill "}`)))
	assert.Equal(t, "", describeSkillWrite(jsonReq(http.MethodPut, "/api/skills", `{bad`)))
	assert.Equal(t, "", describeSkillWrite(jsonReq(http.MethodPut, "/api/skills", `{"name":" "}`)))
	assert.Equal(t, "", describeSkillWrite(bodyErrorReq(http.MethodPut, "/api/skills")))

	// 端口映射描述分支。
	assert.Equal(t, "", describePortMapping(jsonReq(http.MethodDelete, "/api/proxy/ports?port=0", "")))
	assert.Equal(t, "", describePortMapping(jsonReq(http.MethodDelete, "/api/proxy/ports?port=abc", "")))
	portMappingLookup = nil
	assert.Equal(t, "端口映射 #22", describePortMapping(jsonReq(http.MethodDelete, "/api/proxy/ports?port=22", "")))
	portMappingLookup = func(localPort int) (model.ForwardedPort, bool) {
		return model.ForwardedPort{Name: " ", Host: "", Port: 80}, true
	}
	got := describePortMapping(jsonReq(http.MethodDelete, "/api/proxy/ports?port=8080", ""))
	assert.Contains(t, got, "#8080")
	assert.Contains(t, got, "127.0.0.1:80")

	// 局域网扫描读体失败。
	assert.Equal(t, "", describeLanScan(bodyErrorReq(http.MethodPost, "/api/proxy/lan-scan")))
	assert.Contains(t, describeLanScan(jsonReq(http.MethodPost, "/api/proxy/lan-scan", `{"where":"client","cidr":"10.0.0.0/24"}`)), "10.0.0.0/24")
	assert.Contains(t, describeLanScan(jsonReq(http.MethodPost, "/api/proxy/lan-scan", `{}`)), "它的所有网卡所在网段")

	// 邮件发送坏 JSON 返回空。
	assert.Empty(t, describeMailSend(jsonReq(http.MethodPost, "/api/mail/send", `{bad`)))
	assert.Empty(t, describeMailSend(bodyErrorReq(http.MethodPost, "/api/mail/send")))

	// 任务描述在查询缺失时退回 id。
	taskLookup = nil
	assert.Contains(t, Describe(Rule{}, jsonReq(http.MethodDelete, "/api/tasks/42", "")), "任务 #42")
}

func TestAttributionSettersAndSingleRunningFallback(t *testing.T) {
	origExists := sessionExists
	origRunning := runningSessions
	t.Cleanup(func() {
		sessionExists = origExists
		runningSessions = origRunning
		middleware.SetMCPToken("")
	})

	calls := 0
	SetRunningSessionsLookup(func(agentID string) []string {
		calls++
		if calls == 1 {
			return []string{"a", "b"}
		}
		return []string{"s1"}
	})
	SetSessionExists(nil)
	SetRunningSessionsLookup(func(agentID string) []string {
		if calls == 0 {
			calls++
			return []string{"a", "b"}
		}
		return []string{"s1"}
	})

	middleware.SetMCPToken(testToken)
	r := httptest.NewRequest(http.MethodPost, "/api/x", http.NoBody)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set(middleware.MCPTokenHeader, testToken)
	sid, why := ResolveSession(r)
	require.Equal(t, "s1", sid)
	require.Equal(t, "only running session", why)

	// 显式注入的存在性查询生效。
	SetSessionExists(func(id string) bool { return id == "s9" })
	r = httptest.NewRequest(http.MethodPost, "/api/x", http.NoBody)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set(middleware.MCPTokenHeader, testToken)
	r.Header.Set(middleware.SessionIDHeader, "s9")
	sid, why = ResolveSession(r)
	require.Equal(t, "s9", sid)
	require.Equal(t, "header", why)
}

func TestDescribeKBWithEmptyBodyAndInvalidJSON(t *testing.T) {
	origColl := kbCollectionLookup
	origDoc := kbDocumentLookup
	t.Cleanup(func() {
		kbCollectionLookup = origColl
		kbDocumentLookup = origDoc
	})
	kbCollectionLookup = nil
	kbDocumentLookup = nil
	assert.Empty(t, describeKB(jsonReq(http.MethodPost, "/api/kb/documents", `{bad`)))
	assert.Empty(t, describeKB(jsonReq(http.MethodPost, "/api/kb/collections", `{}`)))
	_ = bytes.NewReader
}
