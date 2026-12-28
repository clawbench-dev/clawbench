package confirm

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardreq"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/ws"
)

// 确认的工作方式（走卡片体系，与提问卡同一套结算）：
//
//	MCP 工具 → 主进程 HTTP → 中间件命中需确认的动作
//	  → Broker.Request：确定所属会话 → 在 cardreq 登记一张 confirm 卡片
//	    （dialog 呈现、waiter 通道、2 分钟过期）→ 该会话的聊天面板弹出确认卡
//	  → 用户点允许/拒绝 → POST /api/cards/answer → cardreq 结算并唤醒这里
//	  → 中间件放行（2xx 继续执行）或返回 403
//
// 弹不弹由这里决定，模型没有选择权：它没有「这次不用确认」的参数，也绕不过——
// 需确认逻辑在主进程，先弹卡再执行，中间没有第二条路。
const Timeout = 2 * time.Minute

// 确认卡的选项 id。不透明令牌：原样交回这里判断，label 只是给人看的。
const (
	optionAllow = "allow"
	optionDeny  = "deny"
)

var (
	// ErrNoClient：没有活跃的 WS 连接（用户不在线），直接拒绝、不排队等。
	ErrNoClient = errors.New("用户当前不在线，无法确认此操作，已取消")
	// ErrUnattributed：这次 MCP 调用说不出属于哪个会话。不猜，也不静默放行。
	ErrUnattributed = errors.New("无法确定这次操作属于哪个会话，已取消；请重试")
	// ErrTimeout：2 分钟内没人点。
	ErrTimeout = errors.New("用户未在时限内确认，操作已取消")
	// ErrDenied：用户点了拒绝。
	ErrDenied = errors.New("用户拒绝执行此操作")
	// ErrCancelled：卡片被取消（回合结束、用户取消或服务退出）。
	ErrCancelled = errors.New("确认已取消，操作未执行")
	// ErrUnattended：这次调用属于一个无人值守在跑的会话（定时任务、工作流
	// 无人值守运行、单聊/群聊的无人值守开关）。没人守着，需确认的动作一律
	// 直接拒绝，不弹卡也不等待。
	ErrUnattended = errors.New("当前会话处于无人值守模式，没人能确认这个操作，已拒绝；请改为不需要确认的做法或跳过它")
)

var defaultBroker = NewBroker()

// Default 返回进程级的确认通道。
func Default() *Broker { return defaultBroker }

// Broker 把一次「要不要执行」的等待挂到卡片体系上。
type Broker struct {
	closing atomic.Bool
	// hasClient 报告当前是否有活跃 WS 连接。没有人在线就没有可答的界面，
	// 直接拒绝比占着一张卡干等两分钟好。测试可替换。
	hasClient func() bool
}

// NewBroker 创建确认通道。
func NewBroker() *Broker {
	return &Broker{
		hasClient: func() bool {
			mgr := ws.GetManager()
			return mgr != nil && mgr.HasConnectedClients()
		},
	}
}

// Close 让所有等待中的确认立刻返回「已取消」，并拒绝新的确认（服务退出）。
func (b *Broker) Close() {
	b.closing.Store(true)
	cardreq.Default().Close()
}

// Request 在会话里弹一张确认卡并阻塞，直到用户决定、超时或这次调用被取消。
//
// err 非 nil 表示不放行，错误文本直接给模型看。
func (b *Broker) Request(ctx context.Context, sessionID, tool, title, detail string) error {
	if b.closing.Load() {
		return ErrCancelled
	}
	if sessionID == "" {
		return ErrUnattributed
	}
	if !b.hasClient() {
		return ErrNoClient
	}

	timeline := cardreq.TimelineSession(sessionID)
	loc := i18n.LocalizerForLocale(model.Language)
	data := map[string]any{
		"title":  title,
		"detail": detail,
		"options": []any{
			map[string]any{"id": optionAllow, "label": i18n.T(loc, "CardConfirmAllow"), "kind": "allow_once"},
			map[string]any{"id": optionDeny, "label": i18n.T(loc, "CardConfirmDeny"), "kind": "reject_once"},
		},
	}
	cardID, out, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID:      timeline,
		OwnerSessionID: sessionID,
		Tag:            "confirm",
		Title:          title,
		Detail:         detail,
		Data:           data,
		Channel:        cardkit.ChannelWaiter,
		ExpiresAt:      time.Now().Add(Timeout),
	})
	if err != nil {
		// 登记不上（注册表正在关闭、或同 id 已在等）不能放行，也不干等。
		slog.Warn("needs confirm: could not open the confirm card",
			"session", sessionID, "tool", tool, "err", err)
		return ErrCancelled
	}
	slog.Info("needs confirm: waiting for the user",
		"session", sessionID, "card", cardID, "tool", tool, "title", title)

	select {
	case res := <-out:
		switch res.State {
		case cardreq.StateSettled:
			if len(res.Answers) > 0 && len(res.Answers[0].Selected) == 1 && res.Answers[0].Selected[0] == optionAllow {
				return nil
			}
			return ErrDenied
		case cardreq.StateExpired:
			return ErrTimeout
		default:
			return ErrCancelled
		}
	case <-ctx.Done():
		cardreq.Default().Cancel(timeline, cardID)
		return ErrCancelled
	}
}
