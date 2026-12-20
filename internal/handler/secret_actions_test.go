package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/cardsettle"
	"clawbench/internal/confirm"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/secretrequest"
	"clawbench/internal/secretstore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMCPGatewayToken = "test-mcp-gateway-token"

func setupSecretActionsTest(t *testing.T) (*testEnv, func()) {
	t.Helper()
	env, teardown := setupTestEnv(t)
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	middleware.SetMCPToken(testMCPGatewayToken)
	require.NoError(t, secretstore.Create("API_KEY", "Call API", "sk-action-secret-123456"))
	return env, func() {
		middleware.SetMCPToken("")
		model.DataDir = origDataDir
		teardown()
	}
}

func mcpRequest(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	req := newRequest(t, method, path, body)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(middleware.MCPTokenHeader, testMCPGatewayToken)
	return req
}

func TestSecretToolActionsRequireMCPToken(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/secrets/tools/list", nil)
	w := callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusForbidden)

	// Wrong token is rejected too.
	req = newRequest(t, http.MethodGet, "/api/secrets/tools/list", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(middleware.MCPTokenHeader, "wrong")
	w = callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusForbidden)
}

func TestSecretToolList(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := mcpRequest(t, http.MethodGet, "/api/secrets/tools/list", nil)
	w := callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.False(t, resp.IsError)
	assert.Contains(t, resp.Text, "API_KEY: Call API")
	assert.NotContains(t, resp.Text, "sk-action-secret-123456")
}

func TestSecretToolHTTPSubstitutesAndRedacts(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_, _ = fmt.Fprintf(w, "got=%s body=%s", gotAuth, b)
	}))
	defer srv.Close()

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/http", map[string]any{
		"url":     srv.URL + "/echo",
		"headers": map[string]string{"Authorization": "Bearer $API_KEY"},
		"body":    "k=${API_KEY}",
	})
	w := callHandler(ServeSecretToolHTTP, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.False(t, resp.IsError)
	assert.Equal(t, "Bearer sk-action-secret-123456", gotAuth)
	assert.Contains(t, resp.Text, "[已隐藏:API_KEY]")
	assert.NotContains(t, resp.Text, "sk-action-secret-123456")
}

func TestSecretToolRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		// 这条靠 `echo key=$API_KEY` 让 shell 展开注入的变量；Windows 上 bash 工具
		// 走 cmd.exe，$NAME 不是变量语法（那里是 %NAME%），命令只会回显字面量。
		t.Skip("POSIX shell $NAME expansion is not available in cmd.exe")
	}
	env, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/run", map[string]any{
		"command":     "echo key=$API_KEY",
		"description": "print key",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSecretToolRun, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.False(t, resp.IsError, resp.Text)
	assert.Contains(t, resp.Text, "[已隐藏:API_KEY]")
	assert.NotContains(t, resp.Text, "sk-action-secret-123456")

	// Without a project cookie the command must not run in the server's cwd.
	req = mcpRequest(t, http.MethodPost, "/api/secrets/tools/run", map[string]any{
		"command":     "echo key=$API_KEY",
		"description": "print key",
	})
	w = callHandler(ServeSecretToolRun, req)
	assertStatus(t, w, http.StatusOK)
	resp = secretToolResponse{}
	decodeRespJSON(t, w.Body, &resp)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Text, "No project is selected")
}

func TestSecretToolActionsRejectWrongMethodAndBadBody(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/list", nil)
	w := callHandler(ServeSecretToolList, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)

	req = mcpRequest(t, http.MethodPost, "/api/secrets/tools/http", nil)
	req.Body = http.NoBody
	w = callHandler(ServeSecretToolHTTP, req)
	assertStatus(t, w, http.StatusBadRequest)

	// Ensure raw JSON body path still decodes valid args.
	req = mcpRequest(t, http.MethodPost, "/api/secrets/tools/http", map[string]any{"url": "://bad"})
	w = callHandler(ServeSecretToolHTTP, req)
	assertStatus(t, w, http.StatusOK)
	var resp secretToolResponse
	decodeRespJSON(t, w.Body, &resp)
	assert.True(t, resp.IsError)
	_ = json.Valid(w.Body.Bytes())
}

// secretCardEnv 装好会话归因钩子与一张干净的卡片登记表。exists 是认得出来的
// 会话，running 是「当前在跑的会话」——归因规则两条都要用（见 confirm.ResolveSession）。
func secretCardEnv(t *testing.T, exists, running []string) {
	t.Helper()
	origLang := model.Language
	model.Language = "zh"
	cardreq.Default().ResetForTest()
	// 有一个「在线的界面」：没有它，凭证请求会当场被拒（没人能答的卡片不占着）。
	broker := secretrequest.NewBroker()
	restoreBroker := secretrequest.SetDefaultForTest(broker)
	restoreClient := broker.SetHasClientForTest(func() bool { return true })
	confirm.SetSessionExists(func(id string) bool {
		for _, s := range exists {
			if s == id {
				return true
			}
		}
		return false
	})
	confirm.SetRunningSessionsLookup(func(string) []string { return running })
	t.Cleanup(func() {
		model.Language = origLang
		confirm.SetSessionExists(func(string) bool { return false })
		confirm.SetRunningSessionsLookup(func(string) []string { return nil })
		restoreClient()
		restoreBroker()
		cardreq.Default().ResetForTest()
	})
}

// waitPendingCard 等那张凭证卡登记进 cardreq（工具在另一个 goroutine 里等）。
func waitPendingCard(t *testing.T, sessionID string) cardreq.PendingCard {
	t.Helper()
	var card cardreq.PendingCard
	require.Eventually(t, func() bool {
		cards := cardreq.Default().PendingBySession(sessionID)
		if len(cards) != 1 {
			return false
		}
		card = cards[0]
		return true
	}, 2*time.Second, 2*time.Millisecond, "凭证请求要登记成一张等在那会话里的卡片")
	return card
}

// 带会话头的 MCP 调用：凭证卡落在那个会话里，作答照旧走 /api/secrets/request/respond。
func TestSecretRequestToolAndRespondFlow(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()
	secretCardEnv(t, []string{"s1"}, []string{"s1"})

	recCh := make(chan *httptest.ResponseRecorder, 1)
	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/request", map[string]any{
		"name": "NEW_KEY", "description": "For tests", "reason": "Need it now",
	})
	req.Header.Set(middleware.SessionIDHeader, "s1")
	go func() { recCh <- callHandler(ServeSecretToolRequest, req) }()

	card := waitPendingCard(t, "s1")
	assert.Equal(t, "secret", card.Tag)
	assert.Equal(t, "waiter", card.Channel)
	assert.Equal(t, "需要填写凭证", card.Title)
	assert.Equal(t, "Need it now", card.Detail, "模型给的 reason 就是卡片副标题")
	assert.Equal(t, map[string]any{
		"name": "NEW_KEY", "description": "For tests", "reason": "Need it now",
	}, card.Data)
	assert.NotZero(t, card.ExpiresAt, "弹层要按到期时间倒计时")

	// Invalid value keeps the request pending and returns a field error.
	respReq := newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": card.CardID, "save": true, "value": "",
	})
	w := callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusBadRequest)
	_, still := cardreq.Default().Pending("s1", card.CardID)
	assert.True(t, still, "非法值不能让卡片收起，用户要能改")

	// Saving stores the value and unblocks the tool with a value-free result.
	const secret = "new-secret-value-123456"
	respReq = newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": card.CardID, "save": true, "value": secret,
	})
	w = callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusOK)

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-recCh:
	case <-time.After(2 * time.Second):
		t.Fatal("secret_request tool did not return")
	}
	assertStatus(t, rec, http.StatusOK)
	assert.NotContains(t, rec.Body.String(), secret)
	var out secretToolResponse
	decodeRespJSON(t, rec.Body, &out)
	assert.False(t, out.IsError, out.Text)
	assert.Contains(t, out.Text, "saved credential NEW_KEY")

	vals, err := secretstore.ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, secret, vals["NEW_KEY"])

	// 卡片结清：登记表里没有它了，结算行里的答案不含凭证值。
	_, still = cardreq.Default().Pending("s1", card.CardID)
	assert.False(t, still, "保存成功后卡片必须结清")
	row, ok := cardsettle.GetCardSettlement("s1", card.CardID)
	require.True(t, ok, "结算要落到 card_settlements")
	assert.Equal(t, cardreq.StateSettled, row.State)
	for _, a := range row.Answers {
		assert.NotContains(t, strings.Join(a.Selected, ","), secret)
		assert.NotContains(t, a.Custom, secret)
	}
	var raw string
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT answers FROM card_settlements WHERE session_id = ? AND card_id = ?`,
		"s1", card.CardID).Scan(&raw))
	assert.NotContains(t, raw, secret, "凭证值绝不能进 card_settlements 的 answers")

	// Answering the same card twice is 404.
	respReq = newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": card.CardID, "save": false,
	})
	w = callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusNotFound)
}

// 用户拒绝：卡片结清、凭证库不留东西。
func TestSecretRequestToolDeclined(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()
	secretCardEnv(t, []string{"s1"}, []string{"s1"})

	recCh := make(chan *httptest.ResponseRecorder, 1)
	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/request", map[string]any{
		"name": "DECLINED_KEY", "description": "d", "reason": "r",
	})
	req.Header.Set(middleware.SessionIDHeader, "s1")
	go func() { recCh <- callHandler(ServeSecretToolRequest, req) }()
	card := waitPendingCard(t, "s1")

	respReq := newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{
		"id": card.CardID, "save": false,
	})
	w := callHandler(ServeSecretRequestRespond, respReq)
	assertStatus(t, w, http.StatusOK)

	rec := <-recCh
	assertStatus(t, rec, http.StatusOK)
	var out secretToolResponse
	decodeRespJSON(t, rec.Body, &out)
	assert.True(t, out.IsError)
	assert.Contains(t, out.Text, "declined")
	list, err := secretstore.List()
	require.NoError(t, err)
	for _, item := range list {
		assert.NotEqual(t, "DECLINED_KEY", item.Name)
	}
	assert.Zero(t, cardreq.Default().Count(), "拒绝也要把卡片结清")
}

// 归不到会话（没带头、多个会话在跑）：不弹卡片、不猜，409 把原因交给模型。
func TestSecretRequestWithoutAttributionIsRefused(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()
	secretCardEnv(t, []string{"s1", "s2"}, []string{"s1", "s2"})

	req := mcpRequest(t, http.MethodPost, "/api/secrets/tools/request", map[string]any{
		"name": "NEW_KEY", "description": "d", "reason": "r",
	})
	w := callHandler(ServeSecretToolRequest, req)
	assertStatus(t, w, http.StatusConflict)
	var body struct {
		Error string `json:"error"`
	}
	decodeRespJSON(t, w.Body, &body)
	assert.Contains(t, body.Error, "无法确定这次请求属于哪个会话")
	assert.Contains(t, body.Error, "设置 › 凭证")
	assert.Zero(t, cardreq.Default().Count(), "归不到会话时绝不能弹出一张卡片")
	_, err := secretstore.GetMeta("NEW_KEY")
	assert.ErrorIs(t, err, secretstore.ErrNotFound, "被拒的请求不该在凭证库留下任何东西")
}

func TestSecretRequestRespondValidation(t *testing.T) {
	_, teardown := setupSecretActionsTest(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/secrets/request/respond", map[string]any{"save": false})
	w := callHandler(ServeSecretRequestRespond, req)
	assertStatus(t, w, http.StatusBadRequest)

	req = newRequest(t, http.MethodGet, "/api/secrets/request/respond", nil)
	w = callHandler(ServeSecretRequestRespond, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)
}
