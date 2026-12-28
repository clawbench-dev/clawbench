import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 工作流页签插件清单：页签元数据、懒加载入口与引用跳转深链。
 *
 * 深链的失败方式是静默的：`switchTab` 对被隐藏的页签直接返回，用户点了引用卡
 * 「跳转到来源」什么都没发生。所以这里钉住：被挡住时给提示、没被挡住时切页签
 * 并把「打开这条流程」的请求 park 住。
 */
const { toastShow } = vi.hoisted(() => ({ toastShow: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
vi.mock('@/i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/i18n')>()
  return { ...actual, default: { global: { t: (k: string) => k } } }
})

async function workflowPlugin() {
  return (await import('@/plugins/workflow/plugin')).default
}

function deeplink() {
  const link = (plugin.deeplinks ?? []).find((d) => d.event === 'clawbench-open-workflow')
  expect(link).toBeDefined()
  return link!.handler as (detail: unknown, ctx: Record<string, unknown>) => void
}

const plugin = await workflowPlugin()

beforeEach(async () => {
  toastShow.mockClear()
  const { openWorkflowRequest } = await import('@/components/workflow/newRequest')
  openWorkflowRequest.value = ''
})

describe('workflow dock plugin', () => {
  it('declares the dock tab metadata', () => {
    expect(plugin.id).toBe('workflow')
    expect(plugin.order).toBe(55)
    expect(plugin.titleKey).toBe('nav.workflow')
    expect(plugin.descriptionKey).toBe('settings.dockPlugins.desc.workflow')
    expect(plugin.group).toBe('project')
    expect(plugin.closable).toBe(true)
    expect(plugin.settingsCategory).toBe('workflow')
    expect(plugin.settingsPage).toEqual({
      group: 'dockModules',
      icon: plugin.icon,
      kind: 'flat',
    })
  })

  it('lazy-loads the workflow panel component', async () => {
    const mod = await plugin.panel.load()
    expect(mod).toBeTruthy()
  }, 30_000)
})

describe('workflow 引用跳转深链', () => {
  it('页签被挡住时只提示、不切页签也不打开流程', async () => {
    const switchTab = vi.fn()
    const { openWorkflowRequest } = await import('@/components/workflow/newRequest')
    deeplink()({ workflowId: 'wf-1' }, { switchTab, tabBlocked: () => true })

    expect(toastShow).toHaveBeenCalledTimes(1)
    expect(toastShow.mock.calls[0][0]).toBe('workflow.tabHidden')
    expect(switchTab).not.toHaveBeenCalled()
    expect(openWorkflowRequest.value).toBe('')
  })

  it('页签可达时切页签并 park 打开请求', async () => {
    const switchTab = vi.fn()
    const { openWorkflowRequest } = await import('@/components/workflow/newRequest')
    deeplink()({ workflowId: 'wf-9' }, { switchTab, tabBlocked: () => false })

    expect(switchTab).toHaveBeenCalledWith('workflow')
    expect(openWorkflowRequest.value).toBe('wf-9')
    expect(toastShow).not.toHaveBeenCalled()
  })
})
