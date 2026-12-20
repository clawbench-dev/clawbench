import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AskCard from '@/components/chat/AskCard.vue'
import { applyCardUpdate, cardLiveStateOf, resetCardLiveStates } from '@/utils/cardLiveState'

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

function mountCard(props: Record<string, unknown>) {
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
    await new Promise((r) => setTimeout(r, 0))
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
})
