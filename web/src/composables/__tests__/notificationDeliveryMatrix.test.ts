import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'
import { NOTIFICATION_SPECS } from '@/utils/notificationKinds'
import type { NotificationKind } from '@/utils/notificationsApi'

/**
 * 通知送达矩阵：每种通知分别走哪些提醒面，写在一处、由测试钉住。
 *
 * 背景：应用通知曾经只落通知中心——系统横幅接了、界面卡片和 IM 没接，
 * 而「哪些面接了」没有任何一处能一眼看全。这个矩阵就是那份清单：加一种
 * 通知必须在这里加一行，漏接一面测试直接红。
 *
 * 三个面：
 *   - banner：页面失焦时的系统通知。实现在 useGlobalEvents 的
 *     showEventBrowserNotification，会议事件例外（见 handleMeetingEvent）。
 *   - card：页面开着时的界面提醒。'completion' = 右下角卡片（App.vue 的
 *     handleCompletionEvent），'toast' = 会议专用浮层（handleMeetingEvent）。
 *   - IM：钉钉/飞书/微信。Go 侧统一走 internal/push，页面开着时渠道自身会
 *     抑制发送，所以这里不单独判断。
 *
 * 没有哪一面的行必须写 note 说明原因——「故意不弹」和「忘了接」看起来一样，
 * 只有写下来才能区分。
 */
interface DeliveryRow {
  /** WS 事件名（wire 上的 event）。 */
  event: string
  /** 通知中心里的种类；必须在那张 kind 表里登记过。 */
  kind: NotificationKind
  banner: 'showEventBrowserNotification' | 'handleMeetingEvent' | 'none'
  card: 'completion' | 'toast' | 'none'
  /** 缺少某一面时，为什么是故意的。 */
  note?: string
}

const MATRIX: readonly DeliveryRow[] = [
  { event: 'session_update', kind: 'session', banner: 'showEventBrowserNotification', card: 'completion' },
  { event: 'task_update', kind: 'task', banner: 'showEventBrowserNotification', card: 'completion' },
  { event: 'forge_event', kind: 'forge', banner: 'showEventBrowserNotification', card: 'completion' },
  {
    event: 'usage_meter_update',
    kind: 'usage',
    banner: 'showEventBrowserNotification',
    card: 'none',
    note: '用量胶囊本身就是页面里的实时读数；阈值越线只需要在没看页面时提醒',
  },
  {
    event: 'mail_event',
    kind: 'mail',
    banner: 'showEventBrowserNotification',
    card: 'none',
    note: '新邮件靠左栏角标提示；邮件没有可跳转的完成卡片',
  },
  {
    event: 'live_event',
    kind: 'meeting',
    banner: 'handleMeetingEvent',
    card: 'toast',
    note: '会议提醒要能叫到正在看别的标签页的主持人，所以走常驻浮层而不是按焦点门控的横幅',
  },
  { event: 'app_notification', kind: 'app', banner: 'showEventBrowserNotification', card: 'completion' },
]

/** Strip comments so a mention in prose cannot satisfy a presence check. */
function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|[^:])\/\/[^\n]*/g, '$1')
}

/** Body of a `function name(` declaration, brace-matched. */
function functionBody(src: string, signature: string): string {
  const at = src.indexOf(signature)
  if (at === -1) throw new Error(`${signature} not found`)
  const open = src.indexOf('{', at)
  let depth = 0
  for (let i = open; i < src.length; i++) {
    if (src[i] === '{') depth++
    else if (src[i] === '}') {
      depth--
      if (depth === 0) return src.slice(open, i + 1)
    }
  }
  throw new Error(`unbalanced braces after ${signature}`)
}

/** Event names a handler branches on (`event === 'x'`). */
function eventsHandledIn(body: string): string[] {
  return [...new Set([...body.matchAll(/event\s*===\s*'([a-z_]+)'/g)].map((m) => m[1]))]
}

const eventsSource = stripComments(readWebFile('src/composables/useGlobalEvents.ts'))
const appSource = stripComments(readWebFile('src/App.vue'))

const bannerBody = functionBody(eventsSource, 'function showEventBrowserNotification(')
const meetingBody = functionBody(eventsSource, 'function handleMeetingEvent(')
const cardBody = functionBody(appSource, 'function handleCompletionEvent(')

describe('notification delivery matrix', () => {
  it('the matrix covers exactly the events the banner handler branches on', () => {
    const expected = MATRIX.filter((r) => r.banner === 'showEventBrowserNotification')
      .map((r) => r.event)
      .sort()
    expect(eventsHandledIn(bannerBody).sort()).toEqual(expected)
  })

  it('the matrix covers exactly the events the completion card branches on', () => {
    const expected = MATRIX.filter((r) => r.card === 'completion')
      .map((r) => r.event)
      .sort()
    expect(eventsHandledIn(cardBody).sort()).toEqual(expected)
  })

  it('meeting events are wired to their own handler, not the banner one', () => {
    const row = MATRIX.find((r) => r.banner === 'handleMeetingEvent')
    expect(row, 'a row must declare the meeting handler').toBeDefined()
    // The dispatcher, not the handler body, is where live_event is routed.
    expect(eventsSource).toMatch(/msg\.event === 'live_event'[\s\S]{0,120}handleMeetingEvent\(/)
    expect(meetingBody).toMatch(/showBrowserNotification\(/)
  })

  it('every kind in the matrix is registered in the notification-center table', () => {
    for (const row of MATRIX) {
      expect(NOTIFICATION_SPECS[row.kind], `${row.event} → kind ${row.kind} is not registered`).toBeDefined()
    }
  })

  it('an intentionally missing surface must say why', () => {
    for (const row of MATRIX) {
      if (row.banner === 'none' || row.card === 'none') {
        expect(row.note, `${row.event} skips a surface without a note`).toBeTruthy()
      }
    }
  })
})
