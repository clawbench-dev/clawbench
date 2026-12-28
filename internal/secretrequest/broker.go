// Package secretrequest coordinates the "ask the user for a missing credential"
// flow. The model calls secret_request; the request registers a `secret` card in
// cardreq and blocks while that card waits in the conversation that asked for
// it (a masked input card in the session's own dialog overlay, with the same
// shield and notification a tool confirmation gets); the value goes straight
// into the credential vault and the model only learns whether the user saved it.
//
// 卡片本身归卡片体系管：谁在等、什么时候过期、被谁取消，都由 cardreq 的状态机
// 收场。这里只记「这张卡对应哪个凭证名与用途」——写库与结清卡片都要用它。凭证
// 值从不落在这份记录里，也不进 cardreq 的答案、card_settlements、card_update
// 广播、card_pending 事件、日志或模型上下文：它唯一的去处是 Respond 里的
// secretstore.Create。
package secretrequest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardreq"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/secretstore"
	"clawbench/internal/ws"
)

// Timeout is how long a request waits for the user. Kept under the MCP
// gateway's callback timeout so a third-party CLI call does not time out at the
// transport before this expires.
const Timeout = 2 * time.Minute

// 凭证请求卡的 tag 由 cardkit 定义（TagSecret）：弹层按它画打码输入框，作答走
// /api/secrets/request/respond。
const cardTag = cardkit.TagSecret

// 结清卡片时交回去的答案。不透明的令牌：只说明「保存了」还是「拒绝了」，
// 永远不含凭证值（值进结算表就等于进了历史与模型上下文）。
const (
	answerID       = "decision"
	answerSaved    = "saved"
	answerDeclined = "declined"
)

// Outcome is what happened to a secret request.
type Outcome int

const (
	OutcomeSaved Outcome = iota
	OutcomeDeclined
	OutcomeTimeout
	OutcomeUnavailable
)

var (
	// ErrNoClient means no UI is connected to ask.
	ErrNoClient = errors.New("no active client is available to ask the user")
	// ErrUnattributed means the request cannot be traced back to a conversation,
	// so there is nowhere to show the card. It is shown to the model as-is: the
	// model has to stop asking and send the user to the vault instead.
	ErrUnattributed = errors.New("无法确定这次请求属于哪个会话，所以没有弹出凭证卡片；请让用户在 设置 › 凭证 里手动添加这个凭证")
	// ErrUnattended means the conversation is running unattended: nobody is
	// there to fill in the credential card, so the request is refused instead of
	// opening a card nobody will answer.
	ErrUnattended = errors.New("当前会话处于无人值守模式，没人能填写凭证，已拒绝；请让用户在 设置 › 凭证 里手动添加这个凭证")
	// ErrTimeout means the user did not answer in time.
	ErrTimeout = errors.New("timed out waiting for the user")
	// ErrCancelled means the card was cancelled before the user answered: the
	// turn ended, the caller gave up, or the server is exiting.
	ErrCancelled = errors.New("the credential request was cancelled")
	// ErrUnknownID means the request does not exist, expired, or was answered.
	ErrUnknownID = errors.New("secret request does not exist or has expired")
	// ErrAlreadyExists means the credential name is already in the vault.
	ErrAlreadyExists = errors.New("credential already exists")
	// ErrShuttingDown means the server is exiting.
	ErrShuttingDown = errors.New("server is shutting down")
)

// openCard is one waiting credential card: which credential it asks for and in
// which conversation. The credential VALUE is never part of this.
type openCard struct {
	sessionID   string
	name        string
	description string
}

// Broker tracks the credential cards this process opened. One process-wide
// instance serves both the built-in agent tool and the built-in MCP server's
// tool.
type Broker struct {
	mu     sync.Mutex
	open   map[string]openCard
	closed bool
	// hasClient reports whether any UI is connected. Nobody online means no
	// card to answer, so the request is refused instead of occupying a card for
	// two minutes. Tests replace it.
	hasClient func() bool
}

// NewBroker creates a broker wired to the real WebSocket manager.
func NewBroker() *Broker {
	return &Broker{
		open: map[string]openCard{},
		hasClient: func() bool {
			mgr := ws.GetManager()
			return mgr != nil && mgr.HasConnectedClients()
		},
	}
}

var defaultBroker = NewBroker()

// Default returns the process-wide broker.
func Default() *Broker { return defaultBroker }

// SetDefaultForTest replaces the process-wide broker and returns a restore
// function. Test-only.
func SetDefaultForTest(b *Broker) func() {
	orig := defaultBroker
	defaultBroker = b
	return func() { defaultBroker = orig }
}

// Request asks the user for a credential. It blocks until the user saves or
// declines, the card expires, the context is cancelled, or the broker closes.
//
// sessionID is the conversation the card belongs to: it is where the card is
// shown, and it is the only place it can be answered. An empty sessionID is
// refused rather than guessed — a card planted in somebody else's conversation
// is worse than no card.
func (b *Broker) Request(ctx context.Context, sessionID, name, description, reason string) (Outcome, error) {
	if err := secretstore.ValidateName(name); err != nil {
		return OutcomeDeclined, err
	}
	if _, err := secretstore.GetMeta(name); err == nil {
		return OutcomeDeclined, ErrAlreadyExists
	} else if !errors.Is(err, secretstore.ErrNotFound) {
		return OutcomeDeclined, err
	}
	if sessionID == "" {
		return OutcomeUnavailable, ErrUnattributed
	}
	if !b.hasClient() {
		return OutcomeUnavailable, ErrNoClient
	}

	// 自己 mint 卡片 id：先把「这张卡对应哪个凭证」记下来，再登记卡片。作答
	// 只带卡片 id，这个顺序保证 Respond 永远不会早于记录（反过来先登记卡片，
	// 用户在两步之间点了保存就会拿到 404）。
	timeline := cardreq.TimelineSession(sessionID)
	id := newID()
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return OutcomeUnavailable, ErrShuttingDown
	}
	b.open[id] = openCard{sessionID: timeline, name: name, description: description}
	b.mu.Unlock()
	defer b.forget(id)

	detail := reason
	if detail == "" {
		detail = description
	}
	loc := i18n.LocalizerForLocale(model.Language)
	_, out, err := cardreq.Default().Open(cardreq.OpenRequest{
		CardID:         id,
		SessionID:      timeline,
		OwnerSessionID: sessionID,
		Tag:            cardTag,
		Title:          i18n.T(loc, "SecretRequestTitle"),
		Detail:         detail,
		Data: map[string]any{
			"name":        name,
			"description": description,
			"reason":      reason,
		},
		Channel:   cardkit.ChannelWaiter,
		ExpiresAt: time.Now().Add(Timeout),
	})
	if err != nil {
		// 登记不上（登记表正在关闭，或同 id 已在等）就没有卡片可弹，也不干等。
		slog.Warn("secret request: could not open the card",
			"session", sessionID, "name", name, "err", err)
		return OutcomeUnavailable, ErrShuttingDown
	}
	slog.Info("secret request: waiting for the user", "session", sessionID, "card", id, "name", name)

	select {
	case res := <-out:
		switch res.State {
		case cardreq.StateSettled:
			if decisionOf(res.Answers) == answerSaved {
				return OutcomeSaved, nil
			}
			return OutcomeDeclined, nil
		case cardreq.StateExpired:
			return OutcomeTimeout, ErrTimeout
		default:
			return OutcomeDeclined, ErrCancelled
		}
	case <-ctx.Done():
		// 调用方走了：卡片跟着取消，不能留在界面上等一个已经没人要的凭证。
		cardreq.Default().Cancel(timeline, id)
		return OutcomeDeclined, ctx.Err()
	}
}

// Respond answers a waiting credential card from the UI. On save the value is
// written directly to the vault; it never travels back to the model, never
// reaches the card registry and never lands in a settlement row — only the
// token "saved" / "declined" does. If validation or storage fails the card
// stays open so the user can correct it.
func (b *Broker) Respond(id string, save bool, value string) error {
	// 校验与写库都在锁里做：超时、取消或服务退出不能插在「值已写进库」和
	// 「结清卡片」之间。写库失败时什么都不落地，卡片继续等。
	b.mu.Lock()
	card, ok := b.open[id]
	if !ok {
		b.mu.Unlock()
		return ErrUnknownID
	}
	if save {
		if err := secretstore.Create(card.name, card.description, value); err != nil {
			b.mu.Unlock()
			return err
		}
	}
	delete(b.open, id)
	b.mu.Unlock()

	decision := answerDeclined
	if save {
		decision = answerSaved
	}
	err := cardreq.Default().Settle(card.sessionID, id, []model.CardAnswer{
		{ID: answerID, Selected: []string{decision}},
	})
	if err != nil {
		// 卡片在写库与结清之间过期或被取消了。值已经在库里：等待者拿到的是
		// 「超时」，模型下次调 secret_request 会收到「已经存在，直接用」。
		slog.Info("secret request: card was already closed when the user answered",
			"session", card.sessionID, "card", id, "name", card.name, "err", err)
	}
	return nil
}

// forget drops the broker's own bookkeeping for one card.
func (b *Broker) forget(id string) {
	b.mu.Lock()
	delete(b.open, id)
	b.mu.Unlock()
}

// SetHasClientForTest replaces the "is any UI connected" check and returns a
// restore function. Test-only: the integration test in internal/handler drives
// the whole path through Default() and cannot reach this unexported field, and
// it should not have to fake a real WebSocket connection either.
func (b *Broker) SetHasClientForTest(fn func() bool) func() {
	orig := b.hasClient
	if fn != nil {
		b.hasClient = fn
	}
	return func() { b.hasClient = orig }
}

// Close unblocks every waiter with a declined outcome (server shutdown) and
// refuses new requests. The registry's own shutdown is cardreq's job — it is
// already closed by confirm.Broker.Close on the same exit path, so this does
// not close it a second time.
func (b *Broker) Close() {
	type ref struct{ sessionID, id string }
	b.mu.Lock()
	b.closed = true
	refs := make([]ref, 0, len(b.open))
	for id, card := range b.open {
		refs = append(refs, ref{sessionID: card.sessionID, id: id})
	}
	b.mu.Unlock()
	for _, r := range refs {
		cardreq.Default().Cancel(r.sessionID, r.id)
	}
}

// decisionOf returns the option token of a settled answer batch: an empty
// string when the user answered something else, which counts as a decline.
func decisionOf(answers []model.CardAnswer) string {
	for _, a := range answers {
		if a.ID != answerID {
			continue
		}
		if len(a.Selected) == 1 {
			return a.Selected[0]
		}
		return ""
	}
	return ""
}

func newID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "sreq_" + hex.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	return "sreq_" + hex.EncodeToString(buf)
}
