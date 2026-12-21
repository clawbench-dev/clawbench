import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const { mockHarnesses } = vi.hoisted(() => ({
  mockHarnesses: {
    value: [] as Array<{ id: string; vendor: string; name: string; specialty?: string; detected: boolean }>,
  },
}))

// The dialog lists HARNESS instances through this composable (a vendor can have
// several, and only an instance is a switch target). Stub it so the list is
// deterministic instead of depending on jsdom's fetch.
vi.mock('@/composables/useHarnesses', async () => {
  const { ref } = await import('vue')
  return {
    useHarnesses: () => ({
      harnesses: mockHarnesses,
      loadHarnesses: vi.fn().mockResolvedValue(mockHarnesses.value),
      rescanHarnesses: vi.fn(),
      createHarness: vi.fn(),
      patchHarness: vi.fn(),
      deleteHarness: vi.fn(),
      reorderHarnesses: vi.fn(),
      refreshHarnessModels: vi.fn(),
      loading: ref(false),
    }),
  }
})

// Keep the real module (the shared dialog shell pulls `@/i18n`, which calls
// createI18n) and stub only the component's t().
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

// BottomSheet teleports to <body>; stub it to a plain wrapper so the list can be
// asserted in place (and so the real component's back-handler registration,
// which needs a live overlay stack, stays out of this test).
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: {
    name: 'BottomSheet',
    props: ['open', 'title', 'auto'],
    template: '<div v-if="open" class="sheet-stub"><slot /><slot name="footer" /></div>',
  },
}))

import SwitchBackendDrawer from '../SwitchBackendDrawer.vue'

const HARNESSES = [
  { id: 'builtin', vendor: 'builtin', name: 'ClawBench Agent', specialty: '内置', detected: true },
  { id: 'claude', vendor: 'claude', name: 'Claude Code', specialty: 'Anthropic 编码智能体', detected: true },
  { id: 'kiro', vendor: 'kiro', name: 'Kiro', specialty: 'AWS Kiro 编码代理', detected: true },
]

function mountDialog(props: Partial<{ open: boolean; currentHarnessId: string }> = {}) {
  return mount(SwitchBackendDrawer, {
    props: { open: true, currentHarnessId: 'claude', ...props },
  })
}

describe('SwitchBackendDrawer', () => {
  beforeEach(() => {
    mockHarnesses.value = [...HARNESSES]
  })

  it('lists every harness instance, in the server order', async () => {
    const wrapper = mountDialog()
    await flushPromises()

    const names = wrapper.findAll('.switch-backend-dialog__name').map(n => n.text())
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

    expect(wrapper.emitted('confirmed')).toEqual([[{ harnessId: 'kiro' }]])
  })

  it('disables the current harness row so the dialog cannot re-emit it', async () => {
    const wrapper = mountDialog({ currentHarnessId: 'claude' })
    await flushPromises()

    const currentRow = wrapper.findAll('.switch-backend-dialog__row').find(r => r.text().includes('Claude Code'))!
    expect(currentRow.find('input').attributes('disabled')).toBeDefined()
  })

  // A harness whose CLI was not found cannot run anything. It stays visible (so
  // the user knows the row exists) but must not be selectable.
  it('shows an undetected harness but refuses to select it', async () => {
    mockHarnesses.value = [
      ...HARNESSES,
      { id: 'kimi', vendor: 'kimi', name: 'Kimi', specialty: '未装', detected: false },
    ]
    const wrapper = mountDialog()
    await flushPromises()

    const missingRow = wrapper.findAll('.switch-backend-dialog__row').find(r => r.text().includes('Kimi'))!
    expect(missingRow.classes()).toContain('switch-backend-dialog__row--missing')
    expect(missingRow.find('input').attributes('disabled')).toBeDefined()
    expect(missingRow.text()).toContain('settings.items.harnessNotDetected')

    // The confirm button stays disabled while nothing valid is picked.
    await missingRow.find('input').trigger('change')
    const confirm = wrapper.findAll('button').find(b => b.classes().includes('fbtn-primary'))!
    expect(confirm.attributes('disabled')).toBeDefined()
  })
})
