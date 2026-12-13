import { describe, expect, it, afterEach } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AgentCapabilitiesDialog from '@/components/settings/AgentCapabilitiesDialog.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          agentCapabilitiesTitle: 'AI 后端能力位',
          agentCapabilitiesIntro: '加载、列举和 MCP 来自后端握手；分叉和删除是实测值。',
          agentCapabilitiesBackend: '后端',
          agentCapabilitiesCommand: 'ACP 命令',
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
      common: { close: '关闭' },
    },
  },
})

const agent = { id: 'a1', name: 'Claude', backend: 'claude', acpCommand: 'claude --acp' }

let wrapper: VueWrapper | null = null
let host: HTMLDivElement | null = null

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  host?.parentNode?.removeChild(host)
  host = null
  document.body.querySelectorAll('.modal-overlay').forEach((el) => el.remove())
})

function mountDialog(state: Record<string, unknown> | null, overrides: Record<string, unknown> = {}) {
  host = document.createElement('div')
  document.body.appendChild(host)
  wrapper = mount(AgentCapabilitiesDialog, {
    props: { open: true, agent: { ...agent, ...overrides }, state },
    attachTo: host,
    global: { plugins: [i18n] },
  })
  return wrapper
}

function status(key: string): string {
  return document.body.querySelector(`[data-capability="${key}"] .agent-caps__status`)?.textContent?.trim() || ''
}

describe('AgentCapabilitiesDialog', () => {
  it('renders probe-confirmed and unprobed capabilities', () => {
    mountDialog({
      loadSession: true,
      listSessions: true,
      forkSession: false,
      forkSessionProbed: false,
      deleteSession: false,
      deleteSessionProbed: true,
      mcpHTTP: true,
      mcpSSE: false,
    })

    expect(status('load')).toBe('支持')
    expect(status('fork')).toBe('未探测')
    expect(status('delete')).toBe('不支持')
    expect(status('mcp-http')).toBe('支持')
    expect(status('mcp-sse')).toBe('不支持')
  })

  it('explains that the built-in agent has no ACP capabilities', () => {
    mountDialog(null, { builtinBackend: true })

    expect(document.body.textContent).toContain('内置智能体不走 ACP')
    expect(document.body.querySelector('[data-capability="fork"]')).toBeNull()
  })

  it('emits close from the footer button', () => {
    const w = mountDialog({})
    const button = document.body.querySelector('.modal-footer .fbtn') as HTMLButtonElement
    button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    expect(w.emitted('close')).toBeTruthy()
  })
})
