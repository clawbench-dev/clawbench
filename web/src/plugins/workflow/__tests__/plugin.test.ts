import { describe, expect, it } from 'vitest'

/**
 * 工作流页签插件清单：页签元数据与懒加载入口。
 */
async function workflowPlugin() {
  return (await import('@/plugins/workflow/plugin')).default
}

describe('workflow dock plugin', () => {
  it('declares the dock tab metadata', async () => {
    const plugin = await workflowPlugin()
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
    const plugin = await workflowPlugin()
    const mod = await plugin.panel.load()
    expect(mod).toBeTruthy()
  }, 30_000)
})
