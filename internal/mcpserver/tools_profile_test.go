package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// connectProfileTools 只注册身份工具，避免其它模块的 schema 问题连累本组测试。
func connectProfileTools(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsUserProfile(srv, gw)

	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = srv.Run(ctx, st)
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestGetUserProfile(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), nil)
	session := connectProfileTools(t, env.gw)

	out := callOK(t, session, "get_user_profile", nil)
	require.Equal(t, "泷泽", out["nickname"])
	require.Equal(t, "后台", out["profile"])
}

// TestUpdateUserProfileOnlySendsUser 是这组工具的核心保障：请求体只有 user 段，
// 不会把 GET 视图里的密码状态、TLS、TTS 密钥等一起写回去。
func TestUpdateUserProfileOnlySendsUser(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), nil)
	session := connectProfileTools(t, env.gw)

	out := callOK(t, session, "update_user_profile", map[string]any{
		"nickname": "阿泽",
		"profile":  "做产品，关注转化",
	})
	require.Equal(t, "阿泽", out["nickname"], "返回值应是服务端回读的真实值")

	env.mu.Lock()
	defer env.mu.Unlock()
	require.Len(t, env.patched, 1)
	sent := env.patched[0]
	require.Equal(t, []string{"user"}, keysOf(sent), "PATCH 请求体必须只有 user 段")
	user := sent["user"].(map[string]any)
	require.Equal(t, "阿泽", user["nickname"])
	require.Equal(t, "做产品，关注转化", user["profile"])
	// 其余配置原样保留。
	require.Equal(t, sampleConfig()["tls"], env.config["tls"])
	require.Equal(t, sampleConfig()["has_password"], env.config["has_password"])
}

func TestUpdateUserProfileEmptyClears(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), nil)
	session := connectProfileTools(t, env.gw)

	out := callOK(t, session, "update_user_profile", map[string]any{"profile": ""})
	require.Equal(t, "", out["profile"])

	env.mu.Lock()
	defer env.mu.Unlock()
	require.Equal(t, "", env.patched[0]["user"].(map[string]any)["profile"])
}

// TestUpdateUserProfileRejectsBadNicknameLocally 保证明显非法的输入不会先弹一次
// 确认再被服务端拒绝。
func TestUpdateUserProfileRejectsBadNicknameLocally(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), nil)
	session := connectProfileTools(t, env.gw)

	for _, bad := range []string{"a,b", "a<b", "a\"b", strings.Repeat("字", 33)} {
		msg := callErr(t, session, "update_user_profile", map[string]any{"nickname": bad})
		require.Contains(t, msg, "称谓")
	}
	env.mu.Lock()
	defer env.mu.Unlock()
	require.Empty(t, env.patched, "本地校验失败不能发 PATCH")
}

func TestUpdateUserProfileRequiresAField(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), nil)
	session := connectProfileTools(t, env.gw)
	msg := callErr(t, session, "update_user_profile", map[string]any{})
	require.Contains(t, msg, "没有要修改的字段")
}

func TestUpdateUserProfilePatchErrorSaysUnchanged(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"UserNicknameTaken"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"nickname": "", "profile": ""}})
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	gw := NewGateway(srv.URL, dir, "", "")
	session := connectProfileTools(t, gw)

	msg := callErr(t, session, "update_user_profile", map[string]any{"nickname": "阿泽"})
	require.Contains(t, msg, "配置未变更")
}
