import { reactive } from 'vue'
import { appLog } from '@/utils/appLog'

/**
 * 会话里「正在等用户作答」的卡片（需确认卡、阻塞式提问、凭证卡）。
 *
 * 服务端把待答卡片登记在卡片登记表里，事件（session_update 的 card_pending /
 * card_resolved 与 card_update）只说明「有卡片出现了 / 结束了」；卡片的内容与
 * 刷新后的恢复都从 GET /api/cards/pending 取 —— 事件的顺序与重连补发都不影响
 * 结果，弹层只看这份快照。
 *
 * 卡片按会话分开存：它只弹在所属会话的聊天面板里，用户在看别的会话时由通知
 * （会话列表盾牌、浮条、系统通知、通知中心）提醒。
 */

export interface PendingCardOption {
  id: string
  label: string
  kind?: string
}

export interface PendingCard {
  cardId: string
  tag: string
  title: string
  detail: string
  data: Record<string, unknown>
  channel: string
  /** 过期时间（毫秒时间戳）；没有过期时间时为 undefined。 */
  expiresAt?: number
}

const cardsBySession = reactive(new Map<string, PendingCard[]>())

/** 一个会话的待答卡片（按出现顺序）。 */
export function pendingCardsOf(sessionId: string): PendingCard[] {
  if (!sessionId) return []
  return cardsBySession.get(sessionId) || []
}

/** 重新拉一个会话的待答卡片快照。 */
export async function refreshPendingCards(sessionId: string): Promise<void> {
  if (!sessionId) return
  try {
    const resp = await fetch(`/api/cards/pending?session_id=${encodeURIComponent(sessionId)}`, {
      credentials: 'same-origin',
    })
    if (!resp.ok) {
      cardsBySession.set(sessionId, [])
      return
    }
    const body = await resp.json()
    const cards = Array.isArray(body?.cards) ? (body.cards as PendingCard[]) : []
    cardsBySession.set(sessionId, cards)
  } catch (err) {
    appLog.w('CardPending', `refresh failed: ${err}`)
  }
}

/** 删掉本地的某张待答卡片（它已经结算 / 过期 / 取消）。 */
export function dropPendingCard(sessionId: string, cardId: string): void {
  const list = cardsBySession.get(sessionId)
  if (!list || !cardId) return
  cardsBySession.set(sessionId, list.filter((c) => c.cardId !== cardId))
}

/** 丢掉一个会话的本地快照（切会话时用）。 */
export function clearPendingCards(sessionId: string): void {
  if (sessionId) cardsBySession.delete(sessionId)
}

/**
 * 提交一张待答卡片的答案（POST /api/cards/answer）。
 *
 * 409 表示卡片已经结算 / 过期 / 取消（别人先答了或超时了）——调用方据此把弹层
 * 收起，不是错误。其它失败原样抛出，卡片的错误文案由调用方显示。
 */
export async function answerPendingCard(
  sessionId: string,
  cardId: string,
  answers: Array<{ id: string; selected: string[]; custom?: string }>,
): Promise<void> {
  const resp = await fetch('/api/cards/answer', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ sessionId, cardId, answers }),
  })
  if (!resp.ok) {
    const err = new Error(`HTTP ${resp.status}`) as Error & { status?: number }
    err.status = resp.status
    throw err
  }
}

/**
 * 回答一张凭证卡（POST /api/secrets/request/respond）。
 *
 * 凭证卡不走 /api/cards/answer：值直接进凭证库，服务端按 id 结清那张卡。
 * 404 表示卡片已经失效（超时或别处已答）——调用方据此把它从待答列表里拿掉；
 * 400/409 是校验错误（卡片不关，用户改完再交），其它失败原样抛出。
 */
export async function respondSecretCard(cardId: string, save: boolean, value = ''): Promise<void> {
  const resp = await fetch('/api/secrets/request/respond', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    // 拒绝时不带值：值只在保存时才离开输入框。
    body: JSON.stringify(save ? { id: cardId, save: true, value } : { id: cardId, save: false }),
  })
  if (!resp.ok) {
    let message = `HTTP ${resp.status}`
    try {
      const body = await resp.json()
      if (body && typeof body.error === 'string' && body.error) message = body.error
    } catch {
      // 响应体不是 JSON：保留状态码文案。
    }
    const err = new Error(message) as Error & { status?: number }
    err.status = resp.status
    throw err
  }
}

/** 测试用：清空全部快照。 */
export function resetCardPendingForTesting(): void {
  cardsBySession.clear()
}
