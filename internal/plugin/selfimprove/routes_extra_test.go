package selfimprove

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	core "clawbench/internal/selfimprove"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 记忆被钉住后，内置 MCP 的 memory_write（POST /api/self-improve/memory）用同主题
// 替换会被拒 409，并给出「钉住」的专用说法（不是通用的冲突文案）。
func TestServeMemoryCreate_PinnedSubjectRejected(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact,
		Subject: "产物目录", Content: "输出到 .clawbench-web/",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, project, 1)
	_, err = core.SetMemoryPinned(core.ScopeProject, 1, project[0].ID, true, now)
	require.NoError(t, err)

	body := `{"scope":"project","kind":"fact","subject":"产物目录","content":"换个说法","session_id":"s","quote":"q"}`
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory?project_id=1", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemory(w, req)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "钉住")
}

// 图钉只能钉生效中的条目：已归档的条目点钉住返回 409 的专用文案。
func TestServeMemoryPin_ArchivedRejected(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact,
		Subject: "主题", Content: "内容",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, project, 1)
	id := project[0].ID
	require.NoError(t, core.DeleteMemory(core.ScopeProject, 1, id, core.DeletedByUser, "", now))

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/pin?project_id=1",
		strings.NewReader(`{"pinned":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "只有生效中的记忆才能钉住")

	// 取消钉住（pinned=false）对已归档条目仍放行：返回 200。
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/pin?project_id=1",
		strings.NewReader(`{"pinned":false}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// 图钉接口的其它错误分支：请求体坏 → 400；记忆文件损坏导致查询失败 → 500。
func TestServeMemoryPin_BadBodyAndLookupError(t *testing.T) {
	useTestDB(t)

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/mem-1/pin?project_id=1",
		strings.NewReader(`{bad`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 把项目记忆文件写成坏 JSON：findMemory 读失败 → 500。
	dir := filepath.Join(model.DataDir, "self-improve", "memory")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p1.json"), []byte("{not json"), 0o600))

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/mem-1/pin?project_id=1",
		strings.NewReader(`{"pinned":true}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
