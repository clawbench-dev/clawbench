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
  /** 过期时间（毫秒时间戳）；没有过期时间时为 undefined。 */
  expiresAt?: number
}

const cardsBySession = reactive(new Map<string, PendingCard[]>())

/**
 * 每个会话的刷新序号：每发起一次刷新 +1，只有序号仍然最新的那次刷新才能把快照
 * 写进 map。两次刷新重叠时，早发的那份晚回来不能拿旧清单盖掉新清单。
 */
const refreshSeq = new Map<string, number>()

/**
 * 每个会话「已经在本地结清」的卡片 id。卡片是被本地动作结掉的（作答成功 /
 * card_update / 409 过期 / 404 失效），而比这个动作更早发出的快照里还带着它 ——
 * 采纳快照时按这份名单把它滤掉，否则刚答完的卡会闪回来。
 *
 * 只滤这一张，不整份丢弃：同一份快照里别的仍在等的卡必须照常收下（否则它会既
 * 不出现在弹层里也不出现在胶囊上，要等到下一次事件或重新切会话才回来）。
 */
const settledBySession = new Map<string, Set<string>>()

/** 记下本地已经结清的一张卡（采纳快照时用它挡住过期的副本）。 */
function markSettled(sessionId: string, cardId: string): void {
  if (!sessionId || !cardId) return
  const settled = settledBySession.get(sessionId) || new Set<string>()
  settled.add(cardId)
  settledBySession.set(sessionId, settled)
}

/** 下一个刷新序号并记下来。 */
function nextRefreshSeq(sessionId: string): number {
  const next = (refreshSeq.get(sessionId) || 0) + 1
  refreshSeq.set(sessionId, next)
  return next
}

/** 一个会话的待答卡片（按出现顺序）。 */
export function pendingCardsOf(sessionId: string): PendingCard[] {
  if (!sessionId) return []
  return cardsBySession.get(sessionId) || []
}

/** 重新拉一个会话的待答卡片快照。 */
export async function refreshPendingCards(sessionId: string): Promise<void> {
  if (!sessionId) return
  // 每发一次请求就占一个新序号：顺带作废掉还在飞的更早那次刷新。
  const seq = nextRefreshSeq(sessionId)
  try {
    const resp = await fetch(`/api/cards/pending?session_id=${encodeURIComponent(sessionId)}`, {
      credentials: 'same-origin',
    })
    const body = resp.ok ? await resp.json() : null
    const cards = resp.ok && Array.isArray(body?.cards) ? (body.cards as PendingCard[]) : []
    if ((refreshSeq.get(sessionId) || 0) !== seq) {
      // 等待响应期间又发起了一次刷新：这份快照已经过期，让更晚的那次去写。
      appLog.d('CardPending', `discarded stale refresh for ${sessionId}`)
      return
    }
    // 等待响应期间本地结清过卡片：那些卡不能从快照里回来，快照里的其它卡照收。
    const settled = settledBySession.get(sessionId)
    const kept = settled ? cards.filter((c) => !settled.has(c.cardId)) : cards
    cardsBySession.set(sessionId, kept)
    if (settled) {
      // 服务端这份快照里已经没有的 id 不用再挡了：这份快照是本地变更之后发出
      // 的，比它更早的在飞刷新都已经作废（见 refreshSeq），它们不会冒出来。
      for (const id of [...settled]) if (!cards.some((c) => c.cardId === id)) settled.delete(id)
      if (settled.size === 0) settledBySession.delete(sessionId)
    }
  } catch (err) {
    appLog.w('CardPending', `refresh failed: ${err}`)
  }
}

/** 删掉本地的某张待答卡片（它已经结算 / 过期 / 取消）。 */
export function dropPendingCard(sessionId: string, cardId: string): void {
  if (!sessionId || !cardId) return
  // 本地快照里还没有这张卡（列表没拉过、或者还在拉）时也要记下：否则那份在飞
  // 的快照回来会把它放回列表。
  markSettled(sessionId, cardId)
  const list = cardsBySession.get(sessionId)
  if (!list) return
  cardsBySession.set(sessionId, list.filter((c) => c.cardId !== cardId))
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
  // 答成功了：这张卡已经结清，在飞的刷新（那会儿还看得到它）回来时不能把它
  // 放回列表。
  markSettled(sessionId, cardId)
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
  // 凭证卡答成功了：它已经结清。这个接口按卡片 id 结，拿不到 sessionId，所以
  // 把本地快照里还留着这张卡的会话都记一次（调用方随后还会 drop 一次）。
  for (const [sid, list] of cardsBySession) {
    if (list.some((c) => c.cardId === cardId)) markSettled(sid, cardId)
  }
}

/** 测试用：清空全部快照。 */
export function resetCardPendingForTesting(): void {
  cardsBySession.clear()
  refreshSeq.clear()
  settledBySession.clear()
}
