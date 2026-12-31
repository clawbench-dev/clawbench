import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import i18n from '@/i18n'

/**
 * 功能编排页里的「已安装应用」行也要能被设置搜索找到。
 *
 * 应用是运行期数据（装一个多一行、删一个少一行），和插件页签同页、同一个
 * `data-settings-key`（`app:<id>`）。搜索索引只从插件注册表生成时，「找我装的
 * 那个应用」是这一页唯一搜不到的东西。
 */
const apps = ref<Array<Record<string, unknown>>>([])
const broken = ref<Array<Record<string, unknown>>>([])

vi.mock('@/composables/useHostApps', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useHostApps')>()
  return { ...actual, useHostApps: () => ({ apps, broken }) }
})

import { searchSettings } from '@/components/settings/settingsSearch'

function app(over: Record<string, unknown> = {}) {
  return {
    id: 'todo-app',
    name: '待办清单',
    description: '自己写的待办应用',
    kind: 'frontend',
    runtime: { appId: 'todo-app', state: 'stopped' },
    capabilities: [],
    ...over,
  }
}

describe('设置搜索：已安装应用', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'zh'
    apps.value = []
    broken.value = []
  })

  it('按名字搜到应用行，落点是功能编排页的 app:<id>', () => {
    apps.value = [app()]
    const hit = searchSettings('待办清单').find((h) => h.id === 'app:todo-app')
    expect(hit).toBeDefined()
    expect(hit?.categoryId).toBe('dockPlugins')
  })

  it('按简介也能搜到', () => {
    apps.value = [app()]
    expect(searchSettings('自己写的待办').some((h) => h.id === 'app:todo-app')).toBe(true)
  })

  it('坏应用也能被搜到（它同样有那一行）', () => {
    broken.value = [app({ id: 'oops', name: '坏应用', broken: 'kind is invalid' })]
    expect(searchSettings('坏应用').some((h) => h.id === 'app:oops')).toBe(true)
  })

  it('应用清单变了索引跟着变（不是按语言缓存一次就锁死）', () => {
    apps.value = [app()]
    expect(searchSettings('待办清单').some((h) => h.id === 'app:todo-app')).toBe(true)

    apps.value = []
    expect(searchSettings('待办清单').some((h) => h.id === 'app:todo-app')).toBe(false)
  })
})
