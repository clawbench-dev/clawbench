package ai

import (
	"context"
	"strings"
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
	assert.Equal(t, permissionCardID("sid-ask", "tc-1"), card.CardID)
	assert.Contains(t, card.CardID, "_tc-1", "the agent's tool call id stays readable at the end")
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

func TestRequestPermission_PluginHookPrecedesAutoApprove(t *testing.T) {
	old := PermissionHook
	t.Cleanup(func() { PermissionHook = old })
	c, _ := newPermissionTestClient("delegate-member")
	defer cardreq.Default().ResetForTest()
	c.connRef.autoApprove = true
	PermissionHook = func(ctx context.Context, session, kind, tool, input string) PermissionDecision {
		require.Equal(t, "delegate-member", session)
		return PermissionDeny
	}
	resp, err := c.RequestPermission(context.Background(), permissionRequest())
	require.NoError(t, err)
	require.NotNil(t, resp.Outcome.Selected)
	assert.Equal(t, acp.PermissionOptionId("reject"), resp.Outcome.Selected.OptionId)
	assert.Zero(t, cardreq.Default().Count())
	resp, err = c.RequestPermission(context.Background(), permissionRequest(acp.PermissionOption{
		Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce, OptionId: "allow",
	}))
	require.NoError(t, err)
	require.NotNil(t, resp.Outcome.Cancelled)

	PermissionHook = func(context.Context, string, string, string, string) PermissionDecision {
		return PermissionAskUser
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = c.RequestPermission(ctx, permissionRequest())
	}()
	waitPermissionCard(t, "delegate-member")
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("escalated approval did not cancel")
	}
}

// A hook decides on one request. It must not grant or refuse the later ones,
// whatever order the agent lists its options in.
func TestRequestPermission_HookPicksOneTimeOptions(t *testing.T) {
	old := PermissionHook
	t.Cleanup(func() { PermissionHook = old })
	c, _ := newPermissionTestClient("delegate-member")
	defer cardreq.Default().ResetForTest()
	for decision, want := range map[PermissionDecision]acp.PermissionOptionId{
		PermissionAllow: "once", PermissionDeny: "reject",
	} {
		PermissionHook = func(context.Context, string, string, string, string) PermissionDecision { return decision }
		resp, err := c.RequestPermission(context.Background(), permissionRequest(
			acp.PermissionOption{Name: "Always", Kind: acp.PermissionOptionKindAllowAlways, OptionId: "always"},
			acp.PermissionOption{Name: "Once", Kind: acp.PermissionOptionKindAllowOnce, OptionId: "once"},
			acp.PermissionOption{Name: "Never", Kind: acp.PermissionOptionKindRejectAlways, OptionId: "never"},
			acp.PermissionOption{Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce, OptionId: "reject"},
		))
		require.NoError(t, err)
		require.NotNil(t, resp.Outcome.Selected)
		assert.Equal(t, want, resp.Outcome.Selected.OptionId)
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

// 权限卡正文取命令/路径，取不到才退回原样输入（超长才截断）。
func TestPermissionDetailText(t *testing.T) {
	assert.Equal(t, "", permissionDetailText(""))
	assert.Equal(t, "rm -rf /tmp/x", permissionDetailText(`{"command":"rm -rf /tmp/x"}`))
	assert.Equal(t, "/a/b.go", permissionDetailText(`{"file_path":"/a/b.go"}`))
	assert.Equal(t, "/c/d.go", permissionDetailText(`{"path":"/c/d.go"}`))
	assert.Equal(t, `{"unknown":1}`, permissionDetailText(`{"unknown":1}`))
}

// 长命令要完整展示（弹窗按 Markdown 渲染并可滚动），不再截断成 120 字。
func TestPermissionDetailText_KeepsLongCommand(t *testing.T) {
	cmd := "echo " + strings.Repeat("很长的一段命令参数 ", 60) + "END"
	got := permissionDetailText(`{"command":"` + cmd + `"}`)
	assert.Equal(t, cmd, got)
	assert.False(t, strings.HasSuffix(got, "…"))
}

func TestPermissionOptionKind(t *testing.T) {
	assert.Equal(t, "allow_once", permissionOptionKind(acp.PermissionOptionKindAllowOnce))
	assert.Equal(t, "allow_always", permissionOptionKind(acp.PermissionOptionKindAllowAlways))
	assert.Equal(t, "reject_once", permissionOptionKind(acp.PermissionOptionKindRejectOnce))
	assert.Equal(t, "reject_always", permissionOptionKind(acp.PermissionOptionKindRejectAlways))
	assert.Equal(t, "", permissionOptionKind(acp.PermissionOptionKind("weird")))
}

// 卡 id 带上成员身份：群聊时间线上两个成员（同一后端）可能发出同一个工具调用 id
// —— 它只在单个 agent 进程内唯一。旧的 "perm_" + toolCallID 会撞 (时间线会话, id)
// 这个键，第二张卡建不出来（ErrDuplicateCard），那个成员的权限请求被直接回成
// cancelled，工具调用没经过用户就无声丢了。
func TestRequestPermission_SameToolCallIDFromTwoMembersOnOneTimeline(t *testing.T) {
	orig := resolveTimelineSession
	resolveTimelineSession = func(string) string { return "group-row" }
	t.Cleanup(func() { resolveTimelineSession = orig })
	cardreq.Default().ResetForTest()
	defer cardreq.Default().ResetForTest()

	clientA, _ := newPermissionTestClient("member-row-a")
	clientB, _ := newPermissionTestClient("member-row-b")

	respA := make(chan acp.RequestPermissionResponse, 1)
	respB := make(chan acp.RequestPermissionResponse, 1)
	go func() {
		r, _ := clientA.RequestPermission(context.Background(), permissionRequest())
		respA <- r
	}()
	go func() {
		r, _ := clientB.RequestPermission(context.Background(), permissionRequest())
		respB <- r
	}()

	var cards []cardreq.PendingCard
	require.Eventually(t, func() bool {
		cards = cardreq.Default().PendingBySession("group-row")
		return len(cards) == 2
	}, 2*time.Second, 5*time.Millisecond, "both members' permission requests must wait on their own card")

	assert.NotEqual(t, cards[0].CardID, cards[1].CardID, "two members with the same tool call id must not share a card")
	for _, c := range cards {
		assert.Contains(t, c.CardID, "_tc-1", "the agent's tool call id stays readable")
		assert.Equal(t, "confirm", c.Tag)
	}
	// 两个方向都能解回 agent 的工具调用 id。
	for _, c := range cards {
		assert.Equal(t, "tc-1", permissionCardToolCallID(c.CardID))
	}

	for _, c := range cards {
		require.NoError(t, cardreq.Default().Settle("group-row", c.CardID, []model.CardAnswer{
			{ID: "decision", Selected: []string{"allow-once"}},
		}))
	}
	for i, ch := range []chan acp.RequestPermissionResponse{respA, respB} {
		select {
		case resp := <-ch:
			require.NotNil(t, resp.Outcome.Selected, "member %d must receive its allow option", i)
			assert.Equal(t, acp.PermissionOptionId("allow-once"), resp.Outcome.Selected.OptionId)
		case <-time.After(2 * time.Second):
			t.Fatalf("member %d's RequestPermission did not return", i)
		}
	}
}

// 两处成员短哈希不同时，同一工具调用 id 得到的卡 id 必须不同（逆函数只切掉定长哈希段）。
func TestPermissionCardIDCarriesMemberAndToolCallID(t *testing.T) {
	a := permissionCardID("member-row-a", "call_write_perm_1")
	b := permissionCardID("member-row-b", "call_write_perm_1")
	assert.NotEqual(t, a, b)
	assert.True(t, strings.HasPrefix(a, "perm_"))
	assert.Equal(t, "call_write_perm_1", permissionCardToolCallID(a), "underscores inside the tool call id survive")
	assert.Equal(t, "", permissionCardToolCallID("not-a-perm-card"))
}

// Without a one-time option the hook's decision is not turned into a standing
// one: an approval goes to the user, a refusal cancels the request.
func TestRequestPermission_HookNeverPicksAlways(t *testing.T) {
	old := PermissionHook
	t.Cleanup(func() { PermissionHook = old })
	c, _ := newPermissionTestClient("delegate-member")
	defer cardreq.Default().ResetForTest()
	always := []acp.PermissionOption{
		{Name: "Always", Kind: acp.PermissionOptionKindAllowAlways, OptionId: "always"},
		{Name: "Never", Kind: acp.PermissionOptionKindRejectAlways, OptionId: "never"},
	}
	PermissionHook = func(context.Context, string, string, string, string) PermissionDecision { return PermissionDeny }
	resp, err := c.RequestPermission(context.Background(), permissionRequest(always...))
	require.NoError(t, err)
	require.NotNil(t, resp.Outcome.Cancelled)

	PermissionHook = func(context.Context, string, string, string, string) PermissionDecision { return PermissionAllow }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = c.RequestPermission(ctx, permissionRequest(always...))
	}()
	waitPermissionCard(t, "delegate-member")
	cancel()
	<-done
}
