import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import PromptVarHelpDialog from '@/components/workflow/PromptVarHelpDialog.vue'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'

/**
 * 变量说明弹窗：六类变量（input / prev / step / now / round / trigger）
 * 都要有「是什么 / 例子 / 注意」三段文案，且例子里的变量名要真的换进去。
 */
const kinds = ['input', 'prev', 'step', 'now', 'round', 'trigger', 'project'] as const

const suffixes = ['What', 'Before', 'After', 'Note'] as const

// 真实的 zh.workflow.node 文案 + 只做 {name} 占位替换的 t：
// 这样既验证键都存在，也不依赖 vue-i18n 的安装（安装时的 devtools promise 会算 leak）。
const node = (zh as unknown as { workflow: { node: Record<string, string> } }).workflow.node
const common = (zh as unknown as { common: Record<string, string> }).common
const t = (key: string, params?: Record<string, unknown>) => {
  const dict = key.startsWith('common.') ? common : node
  const raw = dict[key.replace(/^(common|workflow\.node)\./, '')] ?? key
  return params ? raw.replace(/\{(\w+)\}/g, (_, k: string) => String(params[k] ?? '')) : raw
}
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t }) }
})

function mountDialog(kind: (typeof kinds)[number], token: string, name = '') {
  return mount(PromptVarHelpDialog, {
    props: {
      open: true,
      row: { kind, token, desc: 'desc', hint: 'hint', used: false, name },
    },
    global: {
      stubs: {
        // ModalDialog 会 teleport 到 body；这里只留内容与页脚，方便按 DOM 断言。
        ModalDialog: {
          props: ['open', 'title'],
          template: '<div class="modal-stub"><slot /><slot name="footer" /></div>',
        },
      },
    },
  })
}

describe('PromptVarHelpDialog', () => {
  it('has all four sections in both locales for every variable kind', () => {
    for (const locale of [zh, en]) {
      const dict = (locale as unknown as { workflow: { node: Record<string, string> } }).workflow.node
      for (const kind of kinds) {
        const cap = kind[0].toUpperCase() + kind.slice(1)
        for (const suffix of suffixes) {
          const key = `varHelp${cap}${suffix}`
          expect(dict[key], key).toBeTruthy()
        }
      }
      for (const key of ['varHelpExample', 'varHelpNote', 'varHelpFoot', 'varHelpTitle', 'varHelpAria']) {
        expect(dict[key], key).toBeTruthy()
      }
      // 脚注是给专家提示词的一句总说明；脚本节点已删，不再有「脚本里不替换」的说法。
      const foot = dict.varHelpFoot as string
      expect(foot).not.toContain('不做替换')
      expect(foot).not.toContain('no substitution')
      expect(foot).not.toContain('脚本')
    }
  })

  it('interpolates the token and the step name into the example', () => {
    const wrapper = mountDialog('step', '{{step:n0}}', '准备')
    const text = wrapper.text()
    expect(text).toContain('{{step:n0}}')
    expect(text).toContain('准备')
    // 渲染后不该留下未替换的 {token} / {name} 占位
    expect(text).not.toMatch(/\{(token|name)\}/)
  })

  it('shows the three sections for every kind', () => {
    for (const kind of kinds) {
      const wrapper = mountDialog(kind, `{{${kind}}}`)
      const sections = wrapper.findAll('.wf-var-help-section')
      expect(sections.length, kind).toBe(3)
      expect(wrapper.find('.wf-var-help-example').exists(), kind).toBe(true)
      expect(wrapper.text(), kind).not.toBe(t('workflow.node.varHelpExample'))
    }
  })

  it('stays empty when no row is set yet', () => {
    const wrapper = mount(PromptVarHelpDialog, {
      props: { open: true, row: null },
      global: { stubs: { ModalDialog: { template: '<div class="modal-stub"><slot /></div>' } } },
    })
    expect(wrapper.find('.wf-var-help-example').exists()).toBe(false)
  })
})
