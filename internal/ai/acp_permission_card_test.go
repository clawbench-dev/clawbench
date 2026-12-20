package ai

import (
	"context"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/ai/acptest"
	"clawbench/internal/cardreq"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newPermissionTestClient 造一个带会话路由与 clawbench 会话的连接，并清空进程
// 级卡片登记表（ACP 的确认卡就登记在那里）。
func newPermissionTestClient(sid string) (*ClawBenchACPClient, chan StreamEvent) {
	cardreq.Default().ResetForTest()
	c := NewClawBenchACPClient()
	c.connRef = &ACPConn{clawbenchSID: sid}
	ch := make(chan StreamEvent, 16)
	c.RegisterSession("acp-sess", ch)
	return c, ch
}

func permissionRequest(options ...acp.PermissionOption) acp.RequestPermissionRequest {
	if len(options) == 0 {
		options = []acp.PermissionOption{
			{Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce, OptionId: "allow-once"},
			{Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce, OptionId: "reject"},
		}
	}
	return acp.RequestPermissionRequest{
		SessionId: acp.SessionId("acp-sess"),
		ToolCall: acp.ToolCallUpdate{
			ToolCallId: acp.ToolCallId("tc-1"),
			Title:      acptest.Patch("Bash"),
			RawInput:   acptest.PatchRaw(map[string]any{"command": "ls -la"}),
		},
		Options: options,
	}
}

// waitPermissionCard 等确认卡登记进 cardreq（RequestPermission 在另一个 goroutine）。
func waitPermissionCard(t *testing.T, sessionID string) cardreq.PendingCard {
	t.Helper()
	var card cardreq.PendingCard
	require.Eventually(t, func() bool {
		cards := cardreq.Default().PendingBySession(sessionID)
		if len(cards) != 1 {
			return false
		}
		card = cards[0]
		return true
	}, time.Second, time.Millisecond, "a confirm card must be opened for the ACP session")
	return card
}

// 权限请求变成一张 confirm 确认卡（waiter 通道，挂在 clawbench 会话上），答「允
// 许」时用 agent 给的 OptionId 应答。
func TestRequestPermission_CardAllow(t *testing.T) {
	c, _ := newPermissionTestClient("sid-ask")
	defer cardreq.Default().ResetForTest()

	done := make(chan acp.RequestPermissionResponse, 1)
	go func() {
		resp, err := c.RequestPermission(context.Background(), permissionRequest())
		require.NoError(t, err)
		done <- resp
	}()

	card := waitPermissionCard(t, "sid-ask")
	assert.Equal(t, "confirm", card.Tag)
	assert.Equal(t, "waiter", card.Channel)
	assert.Equal(t, "Bash", card.Title)
	assert.Equal(t, "ls -la", card.Detail, "the card says WHAT the agent wants to run")
	assert.Equal(t, "perm_tc-1", card.CardID)
	opts, _ := card.Data["options"].([]any)
	require.Len(t, opts, 2)

	require.NoError(t, cardreq.Default().Settle("sid-ask", card.CardID, []model.CardAnswer{
		{ID: "decision", Selected: []string{"allow-once"}},
	}))

	select {
	case resp := <-done:
		require.NotNil(t, resp.Outcome.Selected)
		assert.Equal(t, acp.PermissionOptionId("allow-once"), resp.Outcome.Selected.OptionId)
	case <-time.After(2 * time.Second):
		t.Fatal("RequestPermission did not return")
	}
}

// 用户选了 agent 给的拒绝项：把那个选项原样交回 agent（协议里「拒绝」也是一个
// 选项）；选了一个 agent 没给过的选项则不放行（按取消应答）。
func TestRequestPermission_CardPicksOfferedOption(t *testing.T) {
	t.Run("offered reject option", func(t *testing.T) {
		c, _ := newPermissionTestClient("sid-reject")
		done := make(chan acp.RequestPermissionResponse, 1)
		go func() {
			resp, err := c.RequestPermission(context.Background(), permissionRequest())
			require.NoError(t, err)
			done <- resp
		}()
		card := waitPermissionCard(t, "sid-reject")
		require.NoError(t, cardreq.Default().Settle("sid-reject", card.CardID, []model.CardAnswer{
			{ID: "decision", Selected: []string{"reject"}},
		}))
		select {
		case resp := <-done:
			require.NotNil(t, resp.Outcome.Selected)
			assert.Equal(t, acp.PermissionOptionId("reject"), resp.Outcome.Selected.OptionId)
		case <-time.After(2 * time.Second):
			t.Fatal("RequestPermission did not return")
		}
	})

	t.Run("option the agent never offered", func(t *testing.T) {
		c, _ := newPermissionTestClient("sid-unknown")
		done := make(chan acp.RequestPermissionResponse, 1)
		go func() {
			resp, err := c.RequestPermission(context.Background(), permissionRequest())
			require.NoError(t, err)
			done <- resp
		}()
		card := waitPermissionCard(t, "sid-unknown")
		require.NoError(t, cardreq.Default().Settle("sid-unknown", card.CardID, []model.CardAnswer{
			{ID: "decision", Selected: []string{"allow-always"}},
		}))
		select {
		case resp := <-done:
			assert.NotNil(t, resp.Outcome.Cancelled, "an option the agent never offered is not an answer")
		case <-time.After(2 * time.Second):
			t.Fatal("RequestPermission did not return")
		}
	})
}

// 回合取消（ctx 结束）：确认卡跟着取消，不留一张没人答的卡。
func TestRequestPermission_ContextCancelClosesCard(t *testing.T) {
	c, _ := newPermissionTestClient("sid-ctx")
	defer cardreq.Default().ResetForTest()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.RequestPermission(ctx, permissionRequest())
		done <- err
	}()
	waitPermissionCard(t, "sid-ctx")
	cancel()

	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("RequestPermission did not return")
	}
	assert.Zero(t, cardreq.Default().Count(), "the card must be closed with the turn")
}

// 自动批准：直接选第一个允许项，不产生任何确认卡。
func TestRequestPermission_AutoApproveOpensNoCard(t *testing.T) {
	c, ch := newPermissionTestClient("sid-auto")
	c.connRef.autoApprove = true
	defer cardreq.Default().ResetForTest()

	resp, err := c.RequestPermission(context.Background(), permissionRequest())
	require.NoError(t, err)
	require.NotNil(t, resp.Outcome.Selected)
	assert.Equal(t, acp.PermissionOptionId("allow-once"), resp.Outcome.Selected.OptionId)
	assert.Zero(t, cardreq.Default().Count(), "auto-approve must not leave a card waiting")
	select {
	case ev := <-ch:
		t.Fatalf("auto-approve must not emit stream events, got %+v", ev)
	default:
	}
}

// 没有会话归属的连接（connRef 没有 clawbench 会话）：取消，不留卡。
func TestRequestPermission_NoSessionCancels(t *testing.T) {
	cardreq.Default().ResetForTest()
	defer cardreq.Default().ResetForTest()
	c := NewClawBenchACPClient()
	c.RegisterSession("acp-sess", make(chan StreamEvent, 4))

	resp, err := c.RequestPermission(context.Background(), permissionRequest())
	require.NoError(t, err)
	assert.NotNil(t, resp.Outcome.Cancelled)
	assert.Zero(t, cardreq.Default().Count())
}

// agent 没给拒绝项：补一个拒绝出口（读规则里的「卡片必须有『不』的出口」）。
func TestRequestPermission_AddsRejectOptionWhenMissing(t *testing.T) {
	c, _ := newPermissionTestClient("sid-one")
	defer cardreq.Default().ResetForTest()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = c.RequestPermission(context.Background(), permissionRequest(
			acp.PermissionOption{Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce, OptionId: "allow-once"},
		))
	}()

	card := waitPermissionCard(t, "sid-one")
	opts, _ := card.Data["options"].([]any)
	require.Len(t, opts, 2, "a reject option must be added so the user can say no")
	second, _ := opts[1].(map[string]any)
	assert.Equal(t, "deny", second["id"])
	assert.Equal(t, "reject_once", second["kind"])

	require.NoError(t, cardreq.Default().Settle("sid-one", card.CardID, []model.CardAnswer{
		{ID: "decision", Selected: []string{"deny"}},
	}))
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RequestPermission did not return")
	}
}

// 权限卡写在「用户在看的会话」上：群聊成员的连接挂在隐藏成员行上，卡要落到群。
func TestRequestPermission_CardUsesTimelineSession(t *testing.T) {
	c, _ := newPermissionTestClient("member-row")
	orig := resolveTimelineSession
	resolveTimelineSession = func(sid string) string {
		if sid == "member-row" {
			return "group-row"
		}
		return sid
	}
	t.Cleanup(func() { resolveTimelineSession = orig })
	defer cardreq.Default().ResetForTest()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = c.RequestPermission(context.Background(), permissionRequest())
	}()

	card := waitPermissionCard(t, "group-row")
	assert.Equal(t, "group-row", card.SessionID)
	require.NoError(t, cardreq.Default().Settle("group-row", card.CardID, []model.CardAnswer{
		{ID: "decision", Selected: []string{"allow-once"}},
	}))
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RequestPermission did not return")
	}
}

// 权限卡正文取命令/路径，取不到才退回原样输入（截断）。
func TestPermissionDetailText(t *testing.T) {
	assert.Equal(t, "", permissionDetailText(""))
	assert.Equal(t, "rm -rf /tmp/x", permissionDetailText(`{"command":"rm -rf /tmp/x"}`))
	assert.Equal(t, "/a/b.go", permissionDetailText(`{"file_path":"/a/b.go"}`))
	assert.Equal(t, "/c/d.go", permissionDetailText(`{"path":"/c/d.go"}`))
	assert.Equal(t, `{"unknown":1}`, permissionDetailText(`{"unknown":1}`))
}

func TestPermissionOptionKind(t *testing.T) {
	assert.Equal(t, "allow_once", permissionOptionKind(acp.PermissionOptionKindAllowOnce))
	assert.Equal(t, "allow_always", permissionOptionKind(acp.PermissionOptionKindAllowAlways))
	assert.Equal(t, "reject_once", permissionOptionKind(acp.PermissionOptionKindRejectOnce))
	assert.Equal(t, "reject_always", permissionOptionKind(acp.PermissionOptionKindRejectAlways))
	assert.Equal(t, "", permissionOptionKind(acp.PermissionOptionKind("weird")))
}
