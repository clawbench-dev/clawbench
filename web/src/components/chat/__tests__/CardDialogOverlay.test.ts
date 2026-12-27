import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import CardDialogOverlay from '@/components/chat/CardDialogOverlay.vue'
import { pendingCardsOf, resetCardPendingForTesting } from '@/composables/useCardPending'

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    props: ['open', 'title'],
    template: '<div v-if="open" class="modal-stub" :data-title="title"><slot /><div class="modal-stub__footer"><slot name="footer" /></div></div>',
  },
}))

// 每个用例结束后卸载弹层：留着的组件会继续在 window 上接快捷键（Ctrl/Cmd+Enter），
// 下一份用例就会把它当成自己的弹层。真实界面里弹层随会话面板一起卸载。
enableAutoUnmount(afterEach)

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
        pendingChip: '有 {count} 张卡片等待处理',
      },
      tool: {
        name: {
          askUserQuestion: '提问',
        },
        askUser: {
          submit: '提交',
          submitHint: '提交（{key}）',
          submitted: '已提交',
          expired: '已过期',
          cancelled: '已取消',
          supplementary: '补充说明',
          supplementaryPlaceholder: '补充说明',
        },
      },
      secretRequest: {
        title: '需要填写凭证',
        intro: 'AI 需要以下凭证才能继续。填写后直接保存，AI 看不到真实值。',
        nameLabel: '凭证名',
        purposeLabel: '用途',
        reasonLabel: '为什么需要',
        valueLabel: '值',
        placeholder: '粘贴 API key、密码或 token',
        toggle: '显示或隐藏输入内容',
        save: '保存',
        cancel: '拒绝',
        valueRequired: '请填写值',
        countdown: '{seconds} 秒后失效',
        expired: '已超时',
        saveFailed: '保存失败，请重试',
        cancelFailed: '拒绝请求没有送达服务端',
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

/** 可控的 fetch：待答列表 + 凭证作答的响应。 */
function mockFetchWith(opts: {
  cards: unknown[]
  respond?: { ok: boolean; status: number; body?: unknown }
}) {
  globalThis.fetch = vi.fn((url: string) => {
    if (url.startsWith('/api/cards/pending')) {
      return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ cards: opts.cards }) })
    }
    if (url === '/api/secrets/request/respond') {
      const r = opts.respond ?? { ok: true, status: 200, body: { ok: true } }
      return Promise.resolve({ ok: r.ok, status: r.status, json: () => Promise.resolve(r.body ?? {}) })
    }
    return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true, state: 'settled' }) })
  }) as unknown as typeof fetch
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
    expiresAt: Date.now() + 1800000,
  }
}

/** 凭证卡：模型调 secret_request 时登记在 cardreq 里的 secret 卡。 */
function secretCard(cardId: string) {
  return {
    cardId,
    tag: 'secret',
    title: '需要填写凭证',
    detail: '要调用模型接口',
    data: {
      name: 'OPENAI_API_KEY',
      description: '调用模型接口',
      reason: '要调用模型接口',
    },
    expiresAt: Date.now() + 120000,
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

  it('puts the allow/deny buttons in the dialog footer next to 稍后处理', async () => {
    mockPending([confirmCard('card-req-1', '删除任务')])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(true))

    // 选项按钮不在正文里，而是弹窗底部栏（footer slot）的槽位里。
    const footer = w.find('.modal-stub__footer')
    expect(footer.find('.card-dialog__later').exists()).toBe(true)
    expect(footer.findAll('.confirm-card__option').map((b) => b.text())).toEqual(['允许', '拒绝'])
    expect(w.find('.card-dialog .confirm-card__option').exists()).toBe(false)
  })

  it('puts the secret card buttons in the dialog footer too', async () => {
    mockFetchWith({ cards: [secretCard('sec-1')] })
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.secret-card').exists()).toBe(true))

    const footer = w.find('.modal-stub__footer')
    expect(footer.findAll('.secret-card__actions button').map((b) => b.text())).toEqual(['拒绝', '保存'])
    expect(w.find('.secret-card .secret-card__actions').exists()).toBe(false)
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

  it('ignores cards whose tag is not answerable in this popup', async () => {
    mockPending([{ ...confirmCard('card-req-9'), tag: 'note' }])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(globalThis.fetch).toHaveBeenCalled())
    await nextTick()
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

  it('submits the ask card on Ctrl/Cmd+Enter even while focus sits on the overlay', async () => {
    mockPending([askCard('elic_1')])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.ask-card').exists()).toBe(true))

    const docker = w.findAll('.ask-option').find((b) => b.text().includes('Docker'))!
    await docker.trigger('click')
    // 弹层打开时焦点在遮罩上，不在卡片里：卡片自己的 keydown 收不到这个组合键。
    ;(document.activeElement as HTMLElement | null)?.blur()

    const press = new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true })
    window.dispatchEvent(press)

    expect(press.defaultPrevented).toBe(true)
    await vi.waitFor(() => expect(pendingCardsOf('s1')).toEqual([]))
    const call = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
      .find((c: unknown[]) => c[0] === '/api/cards/answer')
    expect(JSON.parse((call as unknown[])[1].body).answers).toEqual([{ id: 'q0', selected: ['Docker'] }])
  })

  it('stops listening for the shortcut once the popup is gone', async () => {
    mockPending([askCard('elic_1')])
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.ask-card').exists()).toBe(true))
    await w.findAll('.ask-option').find((b) => b.text().includes('Docker'))!.trigger('click')

    await w.find('.card-dialog__later').trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true }))
    await nextTick()

    expect(globalThis.fetch).not.toHaveBeenCalledWith('/api/cards/answer', expect.anything())
    expect(pendingCardsOf('s1').map((c) => c.cardId)).toEqual(['elic_1'])
    w.unmount()
  })

  it('renders a secret card inside the popup with its name and purpose', async () => {
    mockFetchWith({ cards: [secretCard('sec-1')] })
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.secret-card').exists()).toBe(true))
    expect(w.find('.modal-stub').exists()).toBe(true)
    expect(w.find('.secret-card').text()).toContain('OPENAI_API_KEY')
    expect(w.find('.secret-card').text()).toContain('调用模型接口')
    expect(w.find('.secret-card__input').attributes('type')).toBe('password')

    // 眼睛按钮：把输入内容显示出来，再切回去。
    const toggle = w.find('.secret-card__toggle')
    await toggle.trigger('click')
    expect(w.find('.secret-card__input').attributes('type')).toBe('text')
    await toggle.trigger('click')
    expect(w.find('.secret-card__input').attributes('type')).toBe('password')
  })

  it('saving a secret posts to /api/secrets/request/respond and drops the card', async () => {
    mockFetchWith({ cards: [secretCard('sec-1')] })
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.secret-card').exists()).toBe(true))

    await w.find('.secret-card__input').setValue('sk-test-123')
    await w.find('.secret-card__actions .fbtn-primary').trigger('click')

    await vi.waitFor(() => expect(pendingCardsOf('s1')).toEqual([]))
    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(false))

    const calls = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
    const call = calls.find((c: unknown[]) => c[0] === '/api/secrets/request/respond')
    expect(call).toBeTruthy()
    expect(JSON.parse((call as unknown[])[1].body)).toEqual({
      id: 'sec-1',
      save: true,
      value: 'sk-test-123',
    })
    expect(calls.some((c: unknown[]) => c[0] === '/api/cards/answer')).toBe(false)
  })

  it('declining a secret card posts save:false and drops the card', async () => {
    mockFetchWith({ cards: [secretCard('sec-1')] })
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.secret-card').exists()).toBe(true))

    const decline = w.findAll('.secret-card__actions button').find((b) => b.text() === '拒绝')!
    await decline.trigger('click')

    await vi.waitFor(() => expect(pendingCardsOf('s1')).toEqual([]))
    const calls = (globalThis.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
    const call = calls.find((c: unknown[]) => c[0] === '/api/secrets/request/respond')
    expect(JSON.parse((call as unknown[])[1].body)).toEqual({ id: 'sec-1', save: false })
  })

  it('treats a 404 on a secret card as expired and drops it', async () => {
    mockFetchWith({ cards: [secretCard('sec-1')], respond: { ok: false, status: 404, body: { error: 'not found' } } })
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.secret-card').exists()).toBe(true))

    await w.find('.secret-card__input').setValue('sk-test-123')
    await w.find('.secret-card__actions .fbtn-primary').trigger('click')

    await vi.waitFor(() => expect(pendingCardsOf('s1')).toEqual([]))
    await vi.waitFor(() => expect(w.find('.modal-stub').exists()).toBe(false))
    expect(w.find('.card-dialog-chip').exists()).toBe(false)
  })

  it('keeps the secret card open and shows an error when the value is rejected', async () => {
    mockFetchWith({ cards: [secretCard('sec-1')], respond: { ok: false, status: 400, body: { error: 'invalid value' } } })
    const w = mountOverlay('s1')
    await vi.waitFor(() => expect(w.find('.secret-card').exists()).toBe(true))

    await w.find('.secret-card__input').setValue('short')
    await w.find('.secret-card__actions .fbtn-primary').trigger('click')

    await vi.waitFor(() => expect(w.find('.secret-card__error').exists()).toBe(true))
    expect(w.find('.secret-card__error').text()).toBe('保存失败，请重试')
    expect(pendingCardsOf('s1').map((c) => c.cardId)).toEqual(['sec-1'])
    expect(w.find('.modal-stub').exists()).toBe(true)
  })

})
