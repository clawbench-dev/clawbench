import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const { mockCatalog } = vi.hoisted(() => ({ mockCatalog: { value: [] as Array<{ id: string; name: string; specialty: string; default_cmd: string }> } }))

// The dialog reads the installable catalogue through this composable; stub it
// so the list is deterministic instead of depending on jsdom's fetch.
vi.mock('@/composables/useBackendCatalog', async () => {
  const { ref } = await import('vue')
  return {
    useBackendCatalog: () => ({ backends: mockCatalog, loading: ref(false), load: vi.fn().mockResolvedValue(mockCatalog.value) }),
  }
})

// Keep the real module (the shared dialog shell pulls `@/i18n`, which calls
// createI18n) and stub only the component's t().
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

// ModalDialog Teleports to <body>; stub it to a plain wrapper so the list can be
// asserted in place (and so the real component's back-handler registration,
// which needs a live overlay stack, stays out of this test).
vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open', 'title', 'zIndex'],
    template: '<div v-if="open" class="modal-stub"><slot /><slot name="footer" /></div>',
  },
}))

import SwitchBackendDialog from '../SwitchBackendDialog.vue'

const CATALOG = [
  { id: 'claude', name: 'Claude Code', specialty: 'Anthropic 编码智能体', default_cmd: 'claude --acp' },
  { id: 'kiro', name: 'Kiro', specialty: 'AWS Kiro 编码代理', default_cmd: 'kiro acp' },
]

function mountDialog(props: Partial<{ open: boolean; currentBackend: string }> = {}) {
  return mount(SwitchBackendDialog, {
    props: { open: true, currentBackend: 'claude', ...props },
  })
}

describe('SwitchBackendDialog', () => {
  beforeEach(() => {
    mockCatalog.value = [...CATALOG]
  })

  it('prepends the built-in backend (absent from the installable catalogue) and lists every catalogue entry', async () => {
    const wrapper = mountDialog()
    await flushPromises()

    const names = wrapper.findAll('.switch-backend-dialog__name').map(n => n.text())
    // builtin first (registry SortOrder 0 keeps it at the top server-side too),
    // then the catalogue in server order.
    expect(names).toEqual(['ClawBench Agent', 'Claude Code', 'Kiro'])
  })

  it('renders the backend mark on every row', async () => {
    const wrapper = mountDialog()
    await flushPromises()

    const rows = wrapper.findAll('.switch-backend-dialog__row')
    expect(rows).toHaveLength(3)
    for (const row of rows) {
      // AgentIcon renders svg / img / initial-tile; any of the three counts.
      expect(row.find('.agent-icon-svg, .agent-icon-img, .agent-icon-initial').exists()).toBe(true)
    }
  })

  it('no longer offers the custom ACP target or its command field', async () => {
    const wrapper = mountDialog()
    await flushPromises()

    expect(wrapper.text()).not.toContain('custom-acp')
    expect(wrapper.find('.switch-backend-dialog__input').exists()).toBe(false)
  })

  it('emits only the chosen backend on confirm (no ACP command payload)', async () => {
    const wrapper = mountDialog()
    await flushPromises()

    const kiroRow = wrapper.findAll('.switch-backend-dialog__row').find(r => r.text().includes('Kiro'))!
    await kiroRow.find('input').setValue(true)
    await wrapper.findAll('button').find(b => b.classes().includes('fbtn-primary'))!.trigger('click')

    expect(wrapper.emitted('confirmed')).toEqual([[{ backend: 'kiro' }]])
  })

  it('disables the current backend row so the dialog cannot re-emit it', async () => {
    const wrapper = mountDialog({ currentBackend: 'claude' })
    await flushPromises()

    const currentRow = wrapper.findAll('.switch-backend-dialog__row').find(r => r.text().includes('Claude Code'))!
    expect(currentRow.find('input').attributes('disabled')).toBeDefined()
  })
})
