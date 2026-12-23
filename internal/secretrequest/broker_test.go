package secretrequest

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/cardsettle"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/secretstore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setup 装一个只有凭证表与卡片结算表的进程级库，并清空进程级卡片登记表。
// 卡片就登记在 cardreq.Default() 里，每跑一张卡之前都必须清干净。
func setup(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.SecretsDDL)
	require.NoError(t, err)
	// 卡片结清会把答案写进 card_settlements——「值不进结算表」这条不变量要靠它验。
	_, err = db.Exec(`
		CREATE TABLE card_settlements (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			card_id TEXT NOT NULL,
			tag TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'settled',
			verb TEXT NOT NULL DEFAULT '',
			answers TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			data TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			notified_at DATETIME,
			UNIQUE(session_id, card_id)
		);`)
	require.NoError(t, err)

	restore := store.SetDBForTest(db, db)
	origDataDir := model.DataDir
	origLang := model.Language
	model.DataDir = t.TempDir()
	model.Language = "zh"
	cardreq.Default().ResetForTest()
	t.Cleanup(func() {
		cardreq.Default().ResetForTest()
		model.DataDir = origDataDir
		model.Language = origLang
		restore()
		_ = db.Close()
	})
}

// newTestBroker 造一个可注入「有没有人在线」的 Broker。
func newTestBroker(online bool) *Broker {
	cardreq.Default().ResetForTest()
	b := NewBroker()
	b.hasClient = func() bool { return online }
	return b
}

type result struct {
	outcome Outcome
	err     error
}

// startRequest 在另一个 goroutine 里发起请求（它阻塞等用户作答）。
func startRequest(ctx context.Context, b *Broker, description, reason string) <-chan result {
	ch := make(chan result, 1)
	go func() {
		out, err := b.Request(ctx, "s1", "API_KEY", description, reason)
		ch <- result{outcome: out, err: err}
	}()
	return ch
}

// openPending 等那张凭证卡登记进 cardreq（Request 在另一个 goroutine 里）。
func openPending(t *testing.T) cardreq.PendingCard {
	t.Helper()
	var card cardreq.PendingCard
	require.Eventually(t, func() bool {
		cards := cardreq.Default().PendingBySession("s1")
		if len(cards) != 1 {
			return false
		}
		card = cards[0]
		return true
	}, time.Second, time.Millisecond, "凭证请求必须登记成一张等待作答的卡片")
	return card
}

// answersRaw 读出 card_settlements 里那行原样的答案 JSON。
func answersRaw(t *testing.T, sessionID, cardID string) string {
	t.Helper()
	var raw string
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT answers FROM card_settlements WHERE session_id = ? AND card_id = ?`,
		sessionID, cardID).Scan(&raw))
	return raw
}

// 保存成功：卡片形状对、值进凭证库、卡片结清，而结算里只有「保存了」三个字。
func TestRequestSaved(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ch := startRequest(context.Background(), b, "Call API", "Need it for the request")

	card := openPending(t)
	assert.Equal(t, "secret", card.Tag)
	assert.Equal(t, "waiter", card.Channel)
	assert.Equal(t, "需要填写凭证", card.Title)
	assert.Equal(t, "Need it for the request", card.Detail)
	assert.Equal(t, map[string]any{
		"name":        "API_KEY",
		"description": "Call API",
		"reason":      "Need it for the request",
	}, card.Data)
	assert.WithinDuration(t, time.Now().Add(Timeout), card.ExpiresAt, 5*time.Second, "卡片 2 分钟后过期")

	const secret = "sk-saved-value-123"
	require.NoError(t, b.Respond(card.CardID, true, secret))

	res := <-ch
	assert.Equal(t, OutcomeSaved, res.outcome)
	require.NoError(t, res.err)

	vals, err := secretstore.ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, secret, vals["API_KEY"])
	meta, err := secretstore.GetMeta("API_KEY")
	require.NoError(t, err)
	assert.Equal(t, "Call API", meta.Description)

	// 卡片从登记表消失。
	_, still := cardreq.Default().Pending("s1", card.CardID)
	assert.False(t, still)
	assert.Zero(t, cardreq.Default().Count())

	// 结算记录落到 card_settlements，且答案里只有令牌，绝无凭证值。
	row, ok := cardsettle.GetCardSettlement("s1", card.CardID)
	require.True(t, ok, "卡片结清要写进 card_settlements")
	assert.Equal(t, cardreq.StateSettled, row.State)
	require.Len(t, row.Answers, 1)
	assert.Equal(t, answerID, row.Answers[0].ID)
	assert.Equal(t, []string{answerSaved}, row.Answers[0].Selected)
	assert.NotContains(t, answersRaw(t, "s1", card.CardID), secret, "凭证值绝不能进结算表")
}

// reason 为空时用用途当卡片副标题（弹层不能只有个标题）。
func TestRequestDetailFallsBackToDescription(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ch := startRequest(context.Background(), b, "Call API", "")

	card := openPending(t)
	assert.Equal(t, "Call API", card.Detail)

	require.NoError(t, b.Respond(card.CardID, false, ""))
	require.Equal(t, OutcomeDeclined, (<-ch).outcome)
}

// 用户拒绝：卡片结清、凭证库不留东西。
func TestRequestDeclined(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ch := startRequest(context.Background(), b, "desc", "why")

	card := openPending(t)
	require.NoError(t, b.Respond(card.CardID, false, ""))

	res := <-ch
	assert.Equal(t, OutcomeDeclined, res.outcome)
	require.NoError(t, res.err)

	list, err := secretstore.List()
	require.NoError(t, err)
	assert.Empty(t, list)
	row, ok := cardsettle.GetCardSettlement("s1", card.CardID)
	require.True(t, ok)
	require.Len(t, row.Answers, 1)
	assert.Equal(t, []string{answerDeclined}, row.Answers[0].Selected)
}

// 写库失败（非法值）：卡片必须继续等待着，用户能改。
func TestRespondInvalidValueKeepsPending(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ch := startRequest(context.Background(), b, "desc", "why")
	card := openPending(t)

	err := b.Respond(card.CardID, true, "")
	require.ErrorIs(t, err, secretstore.ErrInvalidValue)
	_, still := cardreq.Default().Pending("s1", card.CardID)
	assert.True(t, still, "非法输入不能把卡片结清，用户要能改")
	assert.Equal(t, 1, cardreq.Default().Count())

	require.NoError(t, b.Respond(card.CardID, true, "sk-valid-value-123"))
	assert.Equal(t, OutcomeSaved, (<-ch).outcome)
}

// 名字已存在：直接告诉模型「已有，直接用」，不登记卡片。
func TestRequestAlreadyExists(t *testing.T) {
	setup(t)
	require.NoError(t, secretstore.Create("API_KEY", "x", "value-123456"))
	b := newTestBroker(true)

	out, err := b.Request(context.Background(), "s1", "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrAlreadyExists)
	assert.Equal(t, OutcomeDeclined, out)
	assert.Zero(t, cardreq.Default().Count(), "已有凭证不该弹卡片")
}

// 非法凭证名：不登记卡片。
func TestRequestInvalidName(t *testing.T) {
	setup(t)
	b := newTestBroker(true)

	out, err := b.Request(context.Background(), "s1", "bad-name", "desc", "why")
	require.ErrorIs(t, err, secretstore.ErrInvalidName)
	assert.Equal(t, OutcomeDeclined, out)
	assert.Zero(t, cardreq.Default().Count())
}

// 归不到会话：不猜、不弹卡。
func TestRequestUnattributed(t *testing.T) {
	setup(t)
	b := newTestBroker(true)

	out, err := b.Request(context.Background(), "", "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrUnattributed)
	assert.Equal(t, OutcomeUnavailable, out)
	assert.Zero(t, cardreq.Default().Count())
}

// 没有界面连着：立刻拒绝，不占着一张卡干等两分钟。
func TestRequestOffline(t *testing.T) {
	setup(t)
	b := newTestBroker(false)

	out, err := b.Request(context.Background(), "s1", "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrNoClient)
	assert.Equal(t, OutcomeUnavailable, out)
	assert.Zero(t, cardreq.Default().Count())
}

// 调用方放弃（ctx 取消）：卡片从登记表消失。
func TestRequestContextCancelled(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ctx, cancel := context.WithCancel(context.Background())
	ch := startRequest(ctx, b, "desc", "why")
	card := openPending(t)

	cancel()
	res := <-ch
	assert.Equal(t, OutcomeDeclined, res.outcome)
	require.ErrorIs(t, res.err, context.Canceled)
	_, still := cardreq.Default().Pending("s1", card.CardID)
	assert.False(t, still, "调用方走了，卡片必须一起消失")
}

// 超时：卡片过期后等待者收到「超时」，卡片离开登记表。
func TestRequestExpires(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ch := startRequest(context.Background(), b, "desc", "why")
	card := openPending(t)

	require.True(t, cardreq.Default().ExpireForTest("s1", card.CardID), "过期计时器走的是同一条路径")
	res := <-ch
	assert.Equal(t, OutcomeTimeout, res.outcome)
	require.ErrorIs(t, res.err, ErrTimeout)
	assert.Zero(t, cardreq.Default().Count())
}

// 未知 id、以及同一张卡作答两次。
func TestRespondUnknownOrTwice(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	require.ErrorIs(t, b.Respond("nope", true, "v"), ErrUnknownID)

	ch := startRequest(context.Background(), b, "desc", "why")
	card := openPending(t)
	require.NoError(t, b.Respond(card.CardID, true, "value-123456"))
	assert.Equal(t, OutcomeSaved, (<-ch).outcome)
	assert.ErrorIs(t, b.Respond(card.CardID, true, "value-654321"), ErrUnknownID)
}

// 服务退出：等待者立刻收到「已取消」，卡片收场，新的请求直接被拒。
func TestCloseUnblocksWaiter(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ch := startRequest(context.Background(), b, "desc", "why")
	card := openPending(t)

	b.Close()
	res := <-ch
	assert.Equal(t, OutcomeDeclined, res.outcome)
	require.ErrorIs(t, res.err, ErrCancelled)
	_, still := cardreq.Default().Pending("s1", card.CardID)
	assert.False(t, still)

	// 关掉之后再来的请求不排队，也不建卡。
	out, err := b.Request(context.Background(), "s1", "OTHER_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrShuttingDown)
	assert.Equal(t, OutcomeUnavailable, out)
	assert.Zero(t, cardreq.Default().Count())
	assert.False(t, errors.Is(err, ErrNoClient), "退出与不在线是两回事，模型看到的说法不同")
}

// 卡片登记不上（登记表已关闭）：请求失败、不干等，自己那份记录也不许留下。
func TestRequestCardOpenFailure(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	cardreq.Default().Close() // 登记表关闭后 Open 一定失败

	out, err := b.Request(context.Background(), "s1", "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrShuttingDown)
	assert.Equal(t, OutcomeUnavailable, out)

	b.mu.Lock()
	open := len(b.open)
	b.mu.Unlock()
	assert.Zero(t, open, "登记失败不能留下一条指向不存在卡片的记录")
}

// 关掉卡片登记表是 confirm.Broker.Close 的事，这里只取消自己开的卡：退出路径
// 上两个 Close 都会跑，先后顺序不该出错。
func TestCloseThenRegistryClose(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	ch := startRequest(context.Background(), b, "desc", "why")
	openPending(t)

	b.Close()
	cardreq.Default().Close() // main 里 confirm.Broker.Close 做的正是这一句

	res := <-ch
	assert.Equal(t, OutcomeDeclined, res.outcome)
	require.ErrorIs(t, res.err, ErrCancelled)
	assert.Zero(t, cardreq.Default().Count())
}

// 隐藏成员会话要凭证：卡片弹在用户在看的主会话里，也在那里作答。
func TestRequestFromHiddenSessionUsesTimeline(t *testing.T) {
	setup(t)
	b := newTestBroker(true)
	cardreq.SetTimelineResolver(func(id string) string { return map[string]string{"member": "s1"}[id] })
	t.Cleanup(func() { cardreq.SetTimelineResolver(nil) })
	ch := make(chan result, 1)
	go func() {
		out, err := b.Request(context.Background(), "member", "API_KEY", "d", "r")
		ch <- result{outcome: out, err: err}
	}()
	card := openPending(t)
	require.NoError(t, b.Respond(card.CardID, false, ""))
	res := <-ch
	require.NoError(t, res.err)
	require.Equal(t, OutcomeDeclined, res.outcome)
}
