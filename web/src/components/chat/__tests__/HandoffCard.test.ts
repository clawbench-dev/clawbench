import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HandoffCard from '@/components/chat/HandoffCard.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      workflow: {
        handoff: {
          title: '交接',
          submit: '提交到下一步',
          submitted: '已提交',
          sending: '提交中…',
          failed: '提交失败，请重试',
          routesLabel: '走这几条线',
          expired: '已过期',
          cancelled: '已作废',
        },
      },
    },
  },
})

function mountCard(props: Record<string, unknown> = {}) {
  return mount(HandoffCard, {
    props: { handoff: '## 结论\n做完了', routes: ['e1'], ...props },
    global: { plugins: [i18n] },
  })
}

describe('HandoffCard', () => {
  it('renders the handoff content as Markdown and the routes it matched', () => {
    const w = mountCard({ routeLabels: ['通过线', '补测线'] })
    expect(w.find('.handoff-content').html()).toContain('<h2>结论</h2>')
    expect(w.text()).toContain('做完了')
    expect(w.text()).toContain('走这几条线')
    expect(w.text()).toContain('通过线')
    expect(w.text()).toContain('补测线')
    expect(w.find('[data-action="workflow-handoff-submit"]').exists()).toBe(true)
  })

  it('submits the single "submit" answer and then shows 已提交', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({ onAnswer })
    await w.find('[data-action="workflow-handoff-submit"]').trigger('click')
    expect(onAnswer).toHaveBeenCalledWith([{ id: 'submit', selected: ['submit'] }])
    await w.vm.$nextTick()
    expect(w.text()).toContain('已提交')
    expect(w.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
  })

  it('shows 已提交 without a button when the card is already settled (auto submit)', () => {
    const w = mountCard({ state: 'settled' })
    expect(w.text()).toContain('已提交')
    expect(w.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
  })

  it('treats a 409 as already settled and reports other failures', async () => {
    const conflict = vi.fn(() => Promise.reject(Object.assign(new Error('x'), { status: 409 })))
    const w1 = mountCard({ onAnswer: conflict })
    await w1.find('[data-action="workflow-handoff-submit"]').trigger('click')
    await w1.vm.$nextTick()
    expect(w1.text()).toContain('已提交')

    const boom = vi.fn(() => Promise.reject(new Error('net')))
    const w2 = mountCard({ onAnswer: boom })
    await w2.find('[data-action="workflow-handoff-submit"]').trigger('click')
    await w2.vm.$nextTick()
    expect(w2.text()).toContain('提交失败')
    // 非 409 的失败可以再点一次重试（按钮不禁用）。
    const again = w2.find('[data-action="workflow-handoff-submit"]')
    expect(again.exists()).toBe(true)
    expect(again.attributes('disabled')).toBeUndefined()
  })

  it('treats expired / cancelled as closed (no button, state text)', () => {
    const expired = mountCard({ state: 'expired' })
    expect(expired.text()).toContain('已过期')
    expect(expired.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
    const cancelled = mountCard({ state: 'cancelled' })
    expect(cancelled.text()).toContain('已作废')
    expect(cancelled.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
  })

  it('maps route ids to edge labels from the provided edge map', () => {
    const w = mount(HandoffCard, {
      props: { handoff: 'x', routes: ['e1', 'e2'] },
      global: { plugins: [i18n], provide: { workflowEdgeLabels: { e1: '通过线' } } },
    })
    expect(w.text()).toContain('通过线')
    expect(w.text()).toContain('e2')
  })

  it('never submits when read-only', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({ onAnswer, readOnly: true })
    await w.find('[data-action="workflow-handoff-submit"]').trigger('click')
    expect(onAnswer).not.toHaveBeenCalled()
  })
})
