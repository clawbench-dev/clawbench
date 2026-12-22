package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// skillsHost 是技能相关接口的假主进程。
type skillsHost struct {
	mu      sync.Mutex
	config  map[string]any
	patched []map[string]any
	puts    []recordedCall
	posts   []recordedCall
	// skill_write 的落点：POST /api/skills/write。
	writes     []map[string]any
	writeReply map[string]any
	writeCode  int
}

func newSkillsHost(t *testing.T) (*skillsHost, *Gateway) {
	t.Helper()
	h := &skillsHost{config: map[string]any{
		"skills": map[string]any{"dirs": []any{"/old/skills"}, "repos": []any{}},
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &body))
		}
		switch {
		case r.URL.Path == "/api/skills" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dirs":          []any{"/old/skills"},
				"project_dirs":  []any{"/proj/skills"},
				"repos":         []any{map[string]any{"url": "https://example.com/skills.git", "slug": "skills", "has_token": true}},
				"project_repos": []any{},
				"skills": []any{
					map[string]any{"name": "deploy", "description": "部署", "source": "用户目录", "path": "/old/skills/deploy/SKILL.md"},
				},
				"refresh_hours": 24,
				"project_path":  "/proj",
			})
		case r.URL.Path == "/api/config" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(h.config)
		case r.URL.Path == "/api/config" && r.Method == http.MethodPatch:
			h.patched = append(h.patched, body)
			if bad := firstForbiddenPatchPath(body, ""); bad != "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "forbidden_field", "message": bad})
				return
			}
			mergeConfigPatch(h.config, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"needs_restart": false})
		case r.URL.Path == "/api/skills/project-dirs" && r.Method == http.MethodPut:
			h.puts = append(h.puts, recordedCall{Method: r.Method, Path: r.URL.Path, Body: body})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "dirs": body["dirs"]})
		case r.URL.Path == "/api/skills/project-repos" && r.Method == http.MethodPut:
			h.puts = append(h.puts, recordedCall{Method: r.Method, Path: r.URL.Path, Body: body})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "repos": body["repos"]})
		case r.URL.Path == "/api/skills/rescan" && r.Method == http.MethodPost:
			h.posts = append(h.posts, recordedCall{Method: r.Method, Path: r.URL.Path})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "skill_count": 3})
		case r.URL.Path == "/api/skills/refresh" && r.Method == http.MethodPost:
			h.posts = append(h.posts, recordedCall{Method: r.Method, Path: r.URL.Path + "?" + r.URL.RawQuery})
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "skill_count": 4, "errors": map[string]string{}})
		case r.URL.Path == "/api/skills/write" && r.Method == http.MethodPost:
			h.writes = append(h.writes, body)
			code := h.writeCode
			if code == 0 {
				code = http.StatusOK
			}
			w.WriteHeader(code)
			if h.writeReply != nil {
				_ = json.NewEncoder(w).Encode(h.writeReply)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "message": "Patched deploy.", "display": "deploy"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	return h, NewGateway(srv.URL, dir, "", "")
}

func connectSkills(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsSkills(srv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// No `list_skills` tool exists, on purpose.
//
// It returned EVERY discovered skill with its absolute path, for every agent.
// That made the per-agent skill whitelist meaningless: an agent could read the
// whole catalog — including skills nobody ticked for it — and then open any of
// them by path. The built-in agent has skill_list/skill_read, which honor the
// whitelist; humans keep Settings > Skills and GET /api/skills.
//
// Pinned as a NEGATIVE assertion because re-adding it would silently reopen the
// hole, and no other test would notice.
func TestListSkillsToolIsGone(t *testing.T) {
	_, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	tools, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range tools.Tools {
		require.NotEqual(t, "list_skills", tool.Name,
			"list_skills must stay deleted: it exposes every skill path regardless of the per-agent whitelist")
	}

	// Calling it by name must fail at the protocol level (unknown tool) rather
	// than return the catalog. Either shape counts — what must NOT happen is a
	// successful result.
	_, callErr := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_skills"})
	require.Error(t, callErr, "calling a removed tool must not succeed")
}

func TestUpdateSkillDirsGlobal(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	// Global dirs must be absolute; t.TempDir() is absolute on every platform
	// (a literal "/new/skills" is not on Windows).
	dir := t.TempDir()
	out := callOK(t, session, "update_skill_dirs", map[string]any{
		"scope": "global",
		"dirs":  []any{dir},
	})
	require.Equal(t, []any{dir}, out["dirs"])

	host.mu.Lock()
	defer host.mu.Unlock()
	require.Len(t, host.patched, 1)
	require.Equal(t, []string{"skills"}, keysOf(host.patched[0]))
	skills := host.patched[0]["skills"].(map[string]any)
	require.Equal(t, []string{"dirs"}, keysOf(skills), "只改 dirs，不能顺手带上 repos")
	require.Empty(t, host.puts, "global 不该走项目端点")
}

func TestUpdateSkillDirsProject(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	callOK(t, session, "update_skill_dirs", map[string]any{
		"scope": "project",
		"dirs":  []any{"skills"},
	})
	host.mu.Lock()
	defer host.mu.Unlock()
	require.Empty(t, host.patched, "project 不该写全局配置")
	require.Len(t, host.puts, 1)
	require.Equal(t, "/api/skills/project-dirs", host.puts[0].Path)
	require.Equal(t, []any{"skills"}, host.puts[0].Body["dirs"])
}

func TestUpdateSkillDirsRejectsRelativeGlobal(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	msg := callErr(t, session, "update_skill_dirs", map[string]any{
		"scope": "global",
		"dirs":  []any{"relative/dir"},
	})
	require.Contains(t, msg, "绝对路径")
	host.mu.Lock()
	defer host.mu.Unlock()
	require.Empty(t, host.patched)
}

func TestUpdateSkillReposGlobal(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	callOK(t, session, "update_skill_repos", map[string]any{
		"scope": "global",
		"repos": []any{map[string]any{"url": "https://example.com/a.git"}},
	})
	host.mu.Lock()
	defer host.mu.Unlock()
	require.Len(t, host.patched, 1)
	repos := host.patched[0]["skills"].(map[string]any)["repos"].([]any)
	require.Len(t, repos, 1)
	require.Equal(t, "https://example.com/a.git", repos[0].(map[string]any)["url"])
	require.NotContains(t, repos[0].(map[string]any), "token", "令牌绝不能作为工具参数传给主进程")
}

func TestUpdateSkillReposProject(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	callOK(t, session, "update_skill_repos", map[string]any{
		"scope": "project",
		"repos": []any{map[string]any{"url": "https://example.com/b.git"}},
	})
	host.mu.Lock()
	defer host.mu.Unlock()
	require.Empty(t, host.patched)
	require.Len(t, host.puts, 1)
	require.Equal(t, "/api/skills/project-repos", host.puts[0].Path)
	repos := host.puts[0].Body["repos"].([]any)
	require.Len(t, repos, 1)
	require.Equal(t, "https://example.com/b.git", repos[0].(map[string]any)["url"])
	require.NotContains(t, repos[0].(map[string]any), "token")
}

func TestUpdateSkillReposRejectsBadURL(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	msg := callErr(t, session, "update_skill_repos", map[string]any{
		"scope": "global",
		"repos": []any{map[string]any{"url": "not a url"}},
	})
	require.Contains(t, msg, "不是合法地址")
	host.mu.Lock()
	defer host.mu.Unlock()
	require.Empty(t, host.patched)
}

func TestRefreshSkillsRescanAndSync(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	out := callOK(t, session, "refresh_skills", map[string]any{"rescan": true})
	require.Equal(t, "rescan", out["mode"])
	require.EqualValues(t, 3, out["skill_count"])

	out = callOK(t, session, "refresh_skills", map[string]any{"scope": "project"})
	require.Equal(t, "sync", out["mode"])
	require.EqualValues(t, 4, out["skill_count"])

	host.mu.Lock()
	defer host.mu.Unlock()
	require.Len(t, host.posts, 2)
	require.Equal(t, "/api/skills/rescan", host.posts[0].Path)
	require.Equal(t, "/api/skills/refresh?scope=project", host.posts[1].Path)
}

func TestSkillToolsRejectBadScope(t *testing.T) {
	_, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	msg := callErr(t, session, "update_skill_dirs", map[string]any{"scope": "everywhere", "dirs": []any{}})
	require.Contains(t, msg, "scope")
	msg = callErr(t, session, "update_skill_repos", map[string]any{"scope": "everywhere", "repos": []any{}})
	require.Contains(t, msg, "scope")
	msg = callErr(t, session, "refresh_skills", map[string]any{"scope": "everywhere"})
	require.Contains(t, msg, "scope")
}

// skill_write 把内置专家的那套参数原样转给主进程的 /api/skills/write：
// 真正执行的是同一个 SkillWriteTool，这里只钉住「参数没被改写、结果透传」。
func TestSkillWritePostsToolArgs(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)

	out := callOK(t, session, "skill_write", map[string]any{
		"name":       "deploy",
		"old_string": "- step",
		"new_string": "- better step",
	})
	require.Equal(t, true, out["ok"])
	require.Equal(t, "Patched deploy.", out["message"])

	host.mu.Lock()
	defer host.mu.Unlock()
	require.Len(t, host.writes, 1)
	require.Equal(t, "deploy", host.writes[0]["name"])
	require.Equal(t, "- step", host.writes[0]["old_string"])
	require.Equal(t, "- better step", host.writes[0]["new_string"])
}

// 被工具拒绝时，拒绝原因（主进程 400 的 error）要原样交到模型面前，不能
// 换成一句「请求失败」——模型得照着它改。
func TestSkillWriteSurfacesTheToolRefusal(t *testing.T) {
	host, gw := newSkillsHost(t)
	session := connectSkills(t, gw)
	host.mu.Lock()
	host.writeCode = http.StatusBadRequest
	host.writeReply = map[string]any{"error": "old_string does not occur in the skill as it is now."}
	host.mu.Unlock()

	msg := callErr(t, session, "skill_write", map[string]any{
		"name": "deploy", "old_string": "x", "new_string": "y",
	})
	require.Contains(t, msg, "does not occur")
}
