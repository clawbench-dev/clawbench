import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import TaskWebhookCard from '../TaskWebhookCard.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, props: { size: Number }, template: '<svg />' })
  return { Webhook: stub('Webhook'), AlertTriangle: stub('AlertTriangle') }
})

function mountCard(task: Record<string, unknown>) {
  return mount(TaskWebhookCard, { props: { task } })
}

describe('TaskWebhookCard', () => {
  it('renders the full call URL built from the token', () => {
    const wrapper = mountCard({ status: 'active', webhookToken: 'tok-123' })
    expect(wrapper.find('.webhook-url').text()).toContain('/api/webhook/tasks/tok-123')
    expect(wrapper.text()).toContain('task.webhook.method')
    expect(wrapper.text()).toContain('POST')
  })

  it('shows a placeholder when the task carries no token', () => {
    const wrapper = mountCard({ status: 'active' })
    expect(wrapper.find('.webhook-url').text()).toBe('—')
  })

  it('warns when the task is paused (a POST would be refused)', () => {
    const wrapper = mountCard({ status: 'paused', webhookToken: 'tok-123' })
    expect(wrapper.find('.webhook-paused-note').exists()).toBe(true)
    expect(wrapper.text()).toContain('task.webhook.pausedNote')
  })

  it('does not show the paused note for an active task', () => {
    const wrapper = mountCard({ status: 'active', webhookToken: 'tok-123' })
    expect(wrapper.find('.webhook-paused-note').exists()).toBe(false)
  })
})
