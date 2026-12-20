import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import CardDialogOverlay from '@/components/chat/CardDialogOverlay.vue'
import { pendingCardsOf, resetCardPendingForTesting } from '@/composables/useCardPending'

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    props: ['open', 'title'],
    template: '<div v-if="open" class="modal-stub" :data-title="title"><slot /><slot name="footer" /></div>',
  },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      cardConfirm: {
        title: '需要你确认',
        countdown: '{seconds} 秒后自动取消',
        expired: '已超时，操作已取消',
        irreversible: '此操作不可撤销',
        notDelivered: '确认没送达，操作已取消',
        later: '稍后处理',
        pendingChip: '有 {count} 张卡片等待确认',
      },
      tool: {
        askUser: {
          submit: '提交',
          submitted: '已提交',
          expired: '已过期',
          cancelled: '已取消',
          supplementaryPlaceholder: '补充说明',
        },
      },
    },
  },
})

function confirmCard(cardId: string, title = '删除任务') {
  return {
    cardId,
    tag: 'confirm',
    title,
    detail: `详情 ${cardId}`,
    data: {
      title,
      detail: `详情 ${cardId}`,
      options: [
        { id: 'allow', label: '允许', kind: 'allow_once' },
        { id: 'deny', label: '拒绝', kind: 'reject_once' },
      ],
    },
    channel: 'waiter',
    expiresAt: Date.now() + 120000,
  }
}

function mockPending(cards: unknown[]) {
  globalThis.fetch = vi.fn((url: string) => {
    if (url.startsWith('/api/cards/pending')) {
      return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ cards }) })
    }
    return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true, state: 'settled' }) })
  }) as unknown as typeof fetch
}

function mountOverlay(sessionId: string) {
  return mount(CardDialogOverlay, { props: { sessionId }, global: { plugins: [i18n] } })
}

/** 阻塞式 ACP 表单：平台以 dialog 呈现登记的 ask 卡。 */
function askCard(cardId: string) {
  return {
    cardId,
    tag: 'ask',
    title: '部署方式',
    detail: 'Please answer',
    data: {
      questions: [{
        id: 'q0',
        header: '部署方式',
        question: '你想怎么部署？',
        multiSelect: false,
        options: [{ label: 'Docker' }, { label: '二进制' }],
      }],
    },
    channel: 'waiter',
    expiresAt: Date.now() + 1800000,
  }
}

describe('CardDialogOverlay', () => {
  beforeEach(() => {
    resetCardPendingForTesting()
    vi.restoreAllMocks()
  })

  it('pops the waiting card of THIS session and nothing when there is none', async () => {
    mockPending([confirmCard('card-req-1')])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(true))
    expect(w.find('.modal-stub').attributes('data-title')).toBe('删除任务')
    expect(w.text()).toContain('详情 card-req-1')

    resetCardPendingForTesting()
    const empty = mountOverlay('s2')
    await nextTick()
    expect(empty.find('.modal-stub').exists()).toBe(false)
  })

  it('closing hides the popup but leaves a chip — closing is not refusing', async () => {
    mockPending([confirmCard('card-req-1', '删除任务'), confirmCard('card-req-2', '发送邮件')])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(true))

    // 稍后处理：只收起这一屏，卡片还在等（胶囊还在，写着一共几张）。
    await w.find('.card-dialog__later').trigger('click')
    expect(w.find('.modal-stub').exists()).toBe(false)
    const chip = w.find('.card-dialog-chip')
    expect(chip.exists()).toBe(true)
    expect(chip.text()).toContain('2')
    expect(globalThis.fetch).not.toHaveBeenCalledWith('/api/cards/answer', expect.anything())

    // 点胶囊再打开，还是最早的那一张。
    await chip.trigger('click')
    expect(w.find('.modal-stub').attributes('data-title')).toBe('删除任务')
  })

  it('answering posts the batch and takes the card off the waiting list', async () => {
    mockPending([confirmCard('card-req-1', '删除任务'), confirmCard('card-req-2', '发送邮件')])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(true))

    const allow = w.findAll('.confirm-card__option').find((b) => b.text() === '允许')!
    await allow.trigger('click')
    await vi.waitFor(() => expect(w.find('.modal-stub').attributes('data-title')).toBe('发送邮件'))

    const call = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
      .find((c: unknown[]) => c[0] === '/api/cards/answer')
    expect(JSON.parse((call as unknown[])[1].body)).toEqual({
      sessionId: 's1',
      cardId: 'card-req-1',
      answers: [{ id: 'decision', selected: ['allow'] }],
    })
    expect(pendingCardsOf('s1').map((c) => c.cardId)).toEqual(['card-req-2'])
  })

  it('treats a 409 as already settled and drops the card', async () => {
    globalThis.fetch = vi.fn((url: string) => {
      if (url.startsWith('/api/cards/pending')) {
        return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ cards: [confirmCard('card-req-1')] }) })
      }
      return Promise.resolve({ ok: false, status: 409, json: () => Promise.resolve({ error: 'card is no longer open' }) })
    }) as unknown as typeof fetch
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(true))

    const deny = w.findAll('.confirm-card__option').find((b) => b.text() === '拒绝')!
    await deny.trigger('click')
    await vi.waitFor(() => expect(pendingCardsOf('s1')).toEqual([]))
    expect(w.find('.modal-stub').exists()).toBe(false)
    expect(w.find('.card-dialog-chip').exists()).toBe(false)
  })

  it('ignores cards of other kinds (only confirm is answered in this popup)', async () => {
    mockPending([{ ...confirmCard('card-req-9'), tag: 'ask' }])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(globalThis.fetch).toHaveBeenCalled())
    await nextTick()
    expect(w.find('.modal-stub').exists()).toBe(false)
  })
  it('renders a blocking ACP question as the ask card and answers it by card id', async () => {
    mockPending([askCard('elic_1')])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.ask-card').exists()).toBe(true))
    expect(w.text()).toContain('你想怎么部署？')

    const docker = w.findAll('.ask-option').find((b) => b.text().includes('Docker'))!
    await docker.trigger('click')
    await w.find('.ask-submit').trigger('click')

    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(false))
    const call = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
      .find((c: unknown[]) => c[0] === '/api/cards/answer')
    expect(JSON.parse((call as unknown[])[1].body)).toEqual({
      sessionId: 's1',
      cardId: 'elic_1',
      answers: [{ id: 'q0', selected: ['Docker'] }],
    })
    expect(pendingCardsOf('s1')).toEqual([])
  })

})
