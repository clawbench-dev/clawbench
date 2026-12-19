import { describe, expect, it, afterEach } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AgentCapabilityTable from '@/components/settings/AgentCapabilityTable.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          agentCapabilitiesIntro: '加载、列举和 MCP 来自后端握手；分叉和删除是实测值。',
          agentCapabilitiesSession: '会话能力',
          agentCapabilitiesTransport: 'MCP 传输',
          agentCapabilitiesLoad: '加载已有会话',
          agentCapabilitiesList: '列举会话',
          agentCapabilitiesFork: '分叉会话',
          agentCapabilitiesDelete: '删除会话',
          agentCapabilitiesSupported: '支持',
          agentCapabilitiesUnsupported: '不支持',
          agentCapabilitiesUnprobed: '未探测',
          agentCapabilitiesBuiltin: '内置智能体不走 ACP，没有这些能力位。',
        },
      },
    },
  },
})

const agent = { id: 'a1', name: 'Claude', backend: 'claude', acpCommand: 'claude --acp' }

let wrapper: VueWrapper | null = null

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
})

function mountTable(state: Record<string, unknown> | null, overrides: Record<string, unknown> = {}) {
  wrapper = mount(AgentCapabilityTable, {
    props: { agent: { ...agent, ...overrides }, state },
    global: { plugins: [i18n] },
  })
  return wrapper
}

function status(w: VueWrapper, key: string): string {
  return w.find(`[data-capability="${key}"] .agent-caps__status`).text().trim()
}

describe('AgentCapabilityTable', () => {
  it('renders probe-confirmed and unprobed capabilities', () => {
    const w = mountTable({
      loadSession: true,
      listSessions: true,
      forkSession: false,
      forkSessionProbed: false,
      deleteSession: false,
      deleteSessionProbed: true,
      mcpHTTP: true,
      mcpSSE: false,
    })

    expect(status(w, 'load')).toBe('支持')
    expect(status(w, 'fork')).toBe('未探测')
    expect(status(w, 'delete')).toBe('不支持')
    expect(status(w, 'mcp-http')).toBe('支持')
    expect(status(w, 'mcp-sse')).toBe('不支持')
  })

  it('explains that the built-in agent has no ACP capabilities', () => {
    const w = mountTable(null, { builtinBackend: true })

    expect(w.text()).toContain('内置智能体不走 ACP')
    expect(w.find('[data-capability="fork"]').exists()).toBe(false)
  })
})
