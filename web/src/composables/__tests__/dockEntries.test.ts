import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'

/**
 * 一个左栏条目的统一外观（插件页签与托管应用）。
 *
 * 两边来源不同（编译期 / 数据），但界面是同一类条目：名字、图标、打不开的原因、
 * 齿轮的去处都从这一份解析器出来，左栏按钮 / 功能编排行 / 标题栏共用它。
 */
const apps = ref<Array<Record<string, unknown>>>([])
const broken = ref<Array<Record<string, unknown>>>([])

vi.mock('@/composables/useHostApps', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useHostApps')>()
  return { ...actual, useHostApps: () => ({ apps, broken }) }
})


import { resolveDockEntry, hostAppBadReason } from '@/composables/dockEntries'
import { resolveDockPlugin } from '@/composables/dockPluginRuntime'

function app(over: Record<string, unknown> = {}) {
  return {
    id: 'todo-app',
    name: '待办清单',
    kind: 'hosted',
    runtime: { appId: 'todo-app', state: 'stopped' },
    capabilities: [],
    ...over,
  }
}

describe('resolveDockEntry', () => {
  beforeEach(() => {
    apps.value = []
    broken.value = []
  })

  it('应用条目：名字、图片图标、齿轮去它自己的详情页', () => {
    apps.value = [app({ icon: 'data:image/svg+xml;base64,AAAA' })]
    const entry = resolveDockEntry('app:todo-app')
    expect(entry?.kind).toBe('app')
    expect(entry?.title).toBe('待办清单')
    expect(entry?.image).toBe('data:image/svg+xml;base64,AAAA')
    expect(entry?.settingsTarget).toBe('appcenter:todo-app')
    expect(entry?.bad).toBe('')
  })

  it('应用没配图标时退回 lucide 字形（不留空）', () => {
    apps.value = [app()]
    const entry = resolveDockEntry('app:todo-app')
    expect(entry?.image).toBeUndefined()
    expect(entry?.icon).toBeTruthy()
  })

  it('坏应用也算条目，原因一并带出来', () => {
    broken.value = [app({ id: 'oops', name: '坏应用', kind: '', broken: 'kind "" is invalid' })]
    const entry = resolveDockEntry('app:oops')
    expect(entry?.bad).toBe('kind "" is invalid')
  })

  it('进程起不来的应用也带原因，只是没启动不算坏', () => {
    apps.value = [app({ runtime: { appId: 'todo-app', state: 'failed', lastError: 'health check failed' } })]
    expect(resolveDockEntry('app:todo-app')?.bad).toBe('health check failed')

    apps.value = [app()]
    expect(resolveDockEntry('app:todo-app')?.bad).toBe('')
  })

  it('插件条目：名字来自注册表，齿轮去它自己的设置分类', () => {
    const entry = resolveDockEntry('tasks')
    expect(entry?.kind).toBe('plugin')
    expect(entry?.title || entry?.titleKey).toBeTruthy()
    expect(entry?.bad).toBe('')
    // 齿轮去处就是该插件自己声明的 settingsCategory，不是写死的字符串。
    expect(entry?.settingsTarget).toBe(resolveDockPlugin('tasks')?.settingsCategory)
    expect(entry?.settingsTarget).toBeTruthy()
  })

  it('动态标题优先于 titleKey（如代码托管集成绑了平台时）', () => {
    // forge 的标题随绑定平台变；左栏按钮 / 功能编排行 / 标题栏都靠 entry.title。
    const plugin = resolveDockPlugin('forge')
    expect(plugin?.title).toBeTypeOf('function')
    const dynamic = plugin!.title!()
    const entry = resolveDockEntry('forge')
    expect(entry?.title).toBe(dynamic)
    expect(entry?.titleKey).toBeUndefined()
  })

  it('既不认识的 id 返回 undefined（不画一个空按钮）', () => {
    expect(resolveDockEntry('nope')).toBeUndefined()
  })
})

describe('hostAppBadReason', () => {
  it('坏清单优先于运行态', () => {
    expect(
      hostAppBadReason(app({ broken: 'bad manifest', runtime: { appId: 'x', state: 'failed', lastError: 'x' } }) as never),
    ).toBe('bad manifest')
  })
})
