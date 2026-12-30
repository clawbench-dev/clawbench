import { describe, it, expect, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import TaskWebhookCard from '../TaskWebhookCard.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

// The card builds its URL list through the share-address helper; stub it so the
// test does not hit the network and can assert the URL directly.
vi.mock('@/composables/useShareLinks', () => ({
  buildShareLinks: async (path: string) => [
    { url: 'http://127.0.0.1:20000' + path, address: { ip: '127.0.0.1', interface: '', kind: 'current' } },
  ],
}))

vi.mock('@/components/common/ShareAddressList.vue', () => ({
  default: {
    name: 'ShareAddressList',
    props: { links: Array },
    template: '<input class="share-addr-input" readonly :value="links && links[0] ? links[0].url : \'\'" />',
  },
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, props: { size: Number }, template: '<svg />' })
  return { Webhook: stub('Webhook'), AlertTriangle: stub('AlertTriangle') }
})

function mountCard(task: Record<string, unknown>) {
  return mount(TaskWebhookCard, { props: { task } })
}

describe('TaskWebhookCard', () => {
  it('renders the full call URL built from the token', async () => {
    const wrapper = mountCard({ status: 'active', webhookToken: 'tok-123' })
    await flushPromises()
    expect(wrapper.find('.share-addr-input').attributes('value')).toContain('/api/webhook/tasks/tok-123')
    expect(wrapper.text()).toContain('task.webhook.method')
    expect(wrapper.text()).toContain('POST')
  })

  it('shows a placeholder when the task carries no token', () => {
    const wrapper = mountCard({ status: 'active' })
    expect(wrapper.find('.share-addr-input').exists()).toBe(false)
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
