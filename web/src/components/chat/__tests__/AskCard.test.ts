import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AskCard from '@/components/chat/AskCard.vue'
import { applyCardUpdate, cardLiveStateOf, clearSessionCardLiveStates, resetCardLiveStates } from '@/utils/cardLiveState'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      tool: {
        name: {
          askUserQuestion: '提问',
        },
        askUser: {
          submit: '提交',
          submitHint: '提交（{key}）',
          submitted: '已提交',
          supplementary: '补充说明',
          expired: '这个问题已失效',
          cancelled: '已取消',
          supplementaryPlaceholder: '可选，添加额外补充说明…',
          answerFailed: '提交失败，请重试',
        },
      },
    },
  },
})

function mountCard(props: Record<string, unknown>, options: Record<string, unknown> = {}) {
  return mount(AskCard, {
    props: {
      questions: [
        {
          id: 'q1',
          header: '方案选择',
          question: '你选哪种？',
          options: [
            { label: '方案 A', description: '快但不够安全' },
            { label: '方案 B', description: '安全但慢' },
          ],
        },
      ],
      ...props,
    },
    global: { plugins: [i18n] },
    ...options,
  })
}

describe('AskCard', () => {
  it('renders the questions and options the card data carries', () => {
    const w = mountCard({})
    expect(w.text()).toContain('方案选择')
    expect(w.text()).toContain('你选哪种？')
    expect(w.text()).toContain('方案 A')
    expect(w.text()).toContain('快但不够安全')
    expect(w.text()).toContain('方案 B')
  })

  it('keeps submit disabled until every question is answered, then submits the batch', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({ onAnswer })
    const submit = w.find('.ask-submit')
    expect(submit.attributes('disabled')).toBeDefined()

    await w.findAll('.ask-option')[0].trigger('click')
    expect(w.findAll('.ask-option')[0].classes()).toContain('selected')
    expect(w.find('.ask-submit').attributes('disabled')).toBeUndefined()

    await w.find('.ask-submit').trigger('click')
    expect(onAnswer).toHaveBeenCalledWith([{ id: 'q1', selected: ['方案 A'] }])
    // The card turns read-only after a successful submit.
    expect(w.text()).toContain('已提交')
    expect(w.find('.ask-submit').exists()).toBe(false)
  })

  it('sends a free-text note as custom, and a note-only answer as the answer', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({
      onAnswer,
      questions: [{ id: 'note', question: '还有什么要求？' }],
    })
    await w.find('.ask-note').setValue('  少放盐  ')
    await w.find('.ask-submit').trigger('click')
    expect(onAnswer).toHaveBeenCalledWith([{ id: 'note', selected: [], custom: '少放盐' }])
  })

  it('allows several answers on a multiSelect question', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({
      onAnswer,
      questions: [{
        id: 'm', question: '要哪些？', multiSelect: true,
        options: [{ label: 'A' }, { label: 'B' }, { label: 'C' }],
      }],
    })
    await w.findAll('.ask-option')[0].trigger('click')
    await w.findAll('.ask-option')[2].trigger('click')
    await w.find('.ask-submit').trigger('click')
    expect(onAnswer).toHaveBeenCalledWith([{ id: 'm', selected: ['A', 'C'] }])
  })

  it('shows the recorded answer read-only when the card is already settled', () => {
    const w = mountCard({
      state: 'settled',
      answers: [{ id: 'q1', selected: ['方案 B'] }],
    })
    expect(w.text()).toContain('已提交')
    expect(w.find('.ask-submit').exists()).toBe(false)
    const opts = w.findAll('.ask-option')
    expect(opts[1].classes()).toContain('selected')
    expect(opts[0].classes()).not.toContain('selected')
    expect(opts[0].attributes('disabled')).toBeDefined()
  })

  it('shows an expired or cancelled card as closed', () => {
    const expired = mountCard({ state: 'expired' })
    expect(expired.text()).toContain('这个问题已失效')
    expect(expired.find('.ask-submit').exists()).toBe(false)

    const cancelled = mountCard({ state: 'cancelled' })
    expect(cancelled.text()).toContain('已取消')
  })

  it('treats a 409 on submit as "already settled" rather than an error', async () => {
    const onAnswer = vi.fn(() => Promise.reject(Object.assign(new Error('HTTP 409'), { status: 409 })))
    const w = mountCard({ onAnswer })
    await w.findAll('.ask-option')[0].trigger('click')
    await w.find('.ask-submit').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('已提交')
  })

  it('draws a header strip with the card name and hides it in a titled dialog', () => {
    const inline = mountCard({})
    expect(inline.find('.ask-head').exists()).toBe(true)
    expect(inline.find('.ask-head-title').text()).toBe('提问')
    expect(inline.find('.ask-head-done').exists()).toBe(false)

    const settled = mountCard({ state: 'settled', answers: [{ id: 'q1', selected: ['方案 A'] }] })
    expect(settled.find('.ask-head-done').exists()).toBe(true)

    const dialog = mountCard({ headless: true })
    expect(dialog.find('.ask-head').exists()).toBe(false)
    // The body is untouched: the questions are still there to answer.
    expect(dialog.findAll('.ask-option')).toHaveLength(2)
  })

  it('marks a multi-select option with a checkbox indicator instead of a radio', () => {
    const w = mountCard({
      questions: [{ id: 'm', question: '要哪些？', multiSelect: true, options: [{ label: 'A' }] }],
    })
    const mark = w.find('.ask-option-indicator')
    expect(mark.classes()).toContain('ask-option-indicator--checkbox')
    expect(mark.classes()).not.toContain('ask-option-indicator--radio')

    const single = mountCard({})
    expect(single.find('.ask-option-indicator').classes()).toContain('ask-option-indicator--radio')
  })

  it('submits on Ctrl/Cmd+Enter from inside the card, like clicking Submit', async () => {
    for (const mod of [{ ctrlKey: true }, { metaKey: true }]) {
      const onAnswer = vi.fn(() => Promise.resolve())
      const w = mountCard({ onAnswer })
      await w.findAll('.ask-option')[1].trigger('click')

      const press = new KeyboardEvent('keydown', { key: 'Enter', cancelable: true, ...mod })
      w.find('.ask-card').element.dispatchEvent(press)

      expect(press.defaultPrevented).toBe(true)
      expect(onAnswer).toHaveBeenCalledWith([{ id: 'q1', selected: ['方案 B'] }])
      await flushPromises()
      expect(w.text()).toContain('已提交')
    }
  })

  it('ignores a bare Enter, a shifted chord and an IME composition on the card', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({ onAnswer })
    await w.findAll('.ask-option')[0].trigger('click')

    for (const init of [
      { key: 'Enter' },
      { key: 'Enter', ctrlKey: true, shiftKey: true },
      { key: 'Enter', ctrlKey: true, altKey: true },
      { key: 'Enter', ctrlKey: true, isComposing: true },
      { key: 'a', ctrlKey: true },
    ]) {
      w.find('.ask-card').element.dispatchEvent(
        new KeyboardEvent('keydown', { cancelable: true, ...init }),
      )
    }

    expect(onAnswer).not.toHaveBeenCalled()
    expect(w.text()).not.toContain('已提交')
  })

  it('does nothing on the shortcut while the card is unanswered, settled or read-only', async () => {
    const notReady = mountCard({ onAnswer: vi.fn(() => Promise.resolve()) })
    notReady.find('.ask-card').element.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, cancelable: true }),
    )
    expect(notReady.text()).not.toContain('已提交')

    const settled = mountCard({
      onAnswer: vi.fn(() => Promise.resolve()),
      state: 'settled',
      answers: [{ id: 'q1', selected: ['方案 A'] }],
    })
    settled.find('.ask-card').element.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, cancelable: true }),
    )
    expect(settled.props('onAnswer')).not.toHaveBeenCalled()

    const readOnly = mountCard({ readOnly: true, onAnswer: vi.fn(() => Promise.resolve()) })
    readOnly.find('.ask-card').element.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, cancelable: true }),
    )
    expect(readOnly.props('onAnswer')).not.toHaveBeenCalled()
  })

  it('keeps focus inside the card after a mouse pick, so the shortcut still reaches it', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({ onAnswer }, { attachTo: document.body })
    // A browser that does not focus a clicked <button> (Safari): focus stays on
    // <body> and a keydown there never bubbles into the card.
    ;(document.activeElement as HTMLElement | null)?.blur()

    await w.findAll('.ask-option')[0].trigger('click')

    expect(w.find('.ask-card').element.contains(document.activeElement)).toBe(true)
    w.unmount()
  })

  it('shows the shortcut hint next to Submit', () => {
    const w = mountCard({})
    const hint = w.find('.ask-submit-hint')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toMatch(/提交（(Ctrl|Cmd)\+Enter）/)
  })

  it('grows the note field with its content instead of offering a drag handle', async () => {
    const w = mountCard({})
    const note = w.find('.ask-note')
    const el = note.element as HTMLTextAreaElement
    // jsdom has no layout: fake a content height of 60px, plus the 1px borders
    // the box-sizing: border-box height has to account for.
    Object.defineProperty(el, 'scrollHeight', { value: 60, configurable: true })
    el.style.borderTopWidth = '1px'
    el.style.borderBottomWidth = '1px'
    await note.setValue('第一行\n第二行\n第三行')
    expect(el.style.height).toBe('62px')

    // No manual resize: the CSS handle is gone, so the height is always ours.
    expect(el.style.resize).not.toBe('vertical')
  })
})

describe('cardLiveState', () => {
  it('stores the latest card_update payload per card id', () => {
    resetCardLiveStates()
    applyCardUpdate({ card_id: 'card-1', state: 'settled', answers: [{ id: 'q1', selected: ['A'] }] })
    const live = cardLiveStateOf('card-1')
    expect(live?.state).toBe('settled')
    expect(live?.answers?.[0].selected).toEqual(['A'])
    expect(cardLiveStateOf('card-2')).toBeUndefined()

    applyCardUpdate({ card_id: 'card-1', state: 'expired' })
    expect(cardLiveStateOf('card-1')?.state).toBe('expired')

    // Invalid payloads are ignored.
    applyCardUpdate({ state: 'settled' })
    applyCardUpdate({ card_id: 'card-3' })
    expect(cardLiveStateOf('card-3')).toBeUndefined()
  })

  it('drops a session live entries on rewind without touching other sessions', () => {
    resetCardLiveStates()
    applyCardUpdate({ session_id: 's1', card_id: 'card-1', state: 'settled' })
    applyCardUpdate({ session_id: 's2', card_id: 'card-2', state: 'settled' })
    clearSessionCardLiveStates('s1')
    expect(cardLiveStateOf('card-1')).toBeUndefined()
    expect(cardLiveStateOf('card-2')?.state).toBe('settled')
  })
})
