import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { SCOPES_KEY, createAppScope, wrapAppScript } from '../appScope'

/**
 * 一个应用页面的 `window` / `document` 替身。
 *
 * 这层东西存在的唯一理由是：两个应用的页面要能**同时活着**（切走不拆、切回来
 * 还是原来那一份）。它们会撞的地方有三处，每条用例对应一处：
 *
 *   - `window.clawbench` / `__clawbenchHostApp` / `__clawbenchAppId` 是同名全局；
 *   - `document.getElementById` 是整篇文档的查询，两个应用用同一个 id 会找错元素；
 *   - `document.addEventListener('paste')` 会抢主界面的粘贴。
 */

let containers: HTMLElement[] = []

function makeContainer(id: string, html: string): HTMLElement {
  const el = document.createElement('div')
  el.className = 'host-app-page'
  el.dataset.hostApp = id
  el.innerHTML = html
  document.body.appendChild(el)
  containers.push(el)
  return el
}

beforeEach(() => {
  containers = []
})

afterEach(() => {
  for (const el of containers) el.remove()
  containers = []
  delete (window as unknown as Record<string, unknown>)[SCOPES_KEY]
})

describe('createAppScope 的 window 替身', () => {
  it('两个应用的 SDK 对象各是各的，不会互相覆盖', () => {
    const a = createAppScope({ appId: 'a', container: makeContainer('a', ''), host: { tag: 'host-a' } })
    const b = createAppScope({ appId: 'b', container: makeContainer('b', ''), host: { tag: 'host-b' } })

    a.window.clawbench = { tag: 'sdk-a' }
    b.window.clawbench = { tag: 'sdk-b' }

    expect((a.window.clawbench as { tag: string }).tag).toBe('sdk-a')
    expect((b.window.clawbench as { tag: string }).tag).toBe('sdk-b')
    // 主界面的 window 上没有被塞进任何一个应用的 SDK。
    expect((window as unknown as Record<string, unknown>).clawbench).toBeUndefined()
    a.release()
    b.release()
  })

  it('应用 id 与宿主接口也是各自一份', () => {
    const a = createAppScope({ appId: 'a', container: makeContainer('a', ''), host: { tag: 'host-a' } })
    const b = createAppScope({ appId: 'b', container: makeContainer('b', ''), host: { tag: 'host-b' } })

    expect(a.window.__clawbenchAppId).toBe('a')
    expect(b.window.__clawbenchAppId).toBe('b')
    expect((a.window.__clawbenchHostApp as { tag: string }).tag).toBe('host-a')
    expect((b.window.__clawbenchHostApp as { tag: string }).tag).toBe('host-b')
    a.release()
    b.release()
  })

  it('window / self / globalThis 指向替身自己，不是主界面的 window', () => {
    const scope = createAppScope({ appId: 'a', container: makeContainer('a', ''), host: {} })
    expect(scope.window.window).toBe(scope.window)
    expect(scope.window.self).toBe(scope.window)
    expect(scope.window.globalThis).toBe(scope.window)
    scope.release()
  })

  it('宿主函数仍然可用（要绑回真 window，否则 Illegal invocation）', () => {
    const scope = createAppScope({ appId: 'a', container: makeContainer('a', ''), host: {} })
    expect(() => (scope.window.setTimeout as (fn: () => void) => void)(() => {})).not.toThrow()
    expect(scope.window.document).toBe(scope.document)
    scope.release()
  })

  it('给 SDK 赋值时回调一次（宿主据此补推环境）', () => {
    let calls = 0
    const scope = createAppScope({
      appId: 'a',
      container: makeContainer('a', ''),
      host: {},
      onSdkAssigned: () => { calls++ },
    })
    expect(calls).toBe(0)
    scope.window.clawbench = { tag: 'sdk' }
    expect(calls).toBe(1)
    scope.release()
  })

  it('release 之后注册表里不留这一条', () => {
    const scope = createAppScope({ appId: 'a', container: makeContainer('a', ''), host: {} })
    const table = (window as unknown as Record<string, Record<string, unknown>>)[SCOPES_KEY]
    expect(Object.keys(table)).toHaveLength(1)
    scope.release()
    expect(Object.keys(table)).toHaveLength(0)
  })
})

describe('createAppScope 的 document 替身', () => {
  it('getElementById 只在应用自己的容器里找', () => {
    const host = makeContainer('host', '<div id="list">主界面的列表</div>')
    expect(host).toBeTruthy()
    const a = createAppScope({ appId: 'a', container: makeContainer('a', '<div id="list">A 的列表</div>'), host: {} })
    const b = createAppScope({ appId: 'b', container: makeContainer('b', '<div id="list">B 的列表</div>'), host: {} })

    const docA = a.document as unknown as Document
    const docB = b.document as unknown as Document
    expect(docA.getElementById('list')?.textContent).toBe('A 的列表')
    expect(docB.getElementById('list')?.textContent).toBe('B 的列表')
    a.release()
    b.release()
  })

  it('容器里没有那个 id 时返回 null，不会掉到主界面上', () => {
    const scope = createAppScope({
      appId: 'a',
      container: makeContainer('a', '<div id="mine"></div>'),
      host: {},
    })
    // 主界面上确实有这个东西。
    const outside = document.createElement('div')
    outside.id = 'chat-only'
    document.body.appendChild(outside)
    try {
      expect((scope.document as unknown as Document).getElementById('chat-only')).toBeNull()
    } finally {
      outside.remove()
      scope.release()
    }
  })

  it('querySelector / querySelectorAll 同样只在自己的容器里', () => {
    const outside = document.createElement('p')
    outside.className = 'row'
    document.body.appendChild(outside)
    const scope = createAppScope({
      appId: 'a',
      container: makeContainer('a', '<p class="row">应用里的行</p><p class="row">第二行</p>'),
      host: {},
    })
    const doc = scope.document as unknown as Document
    try {
      expect(doc.querySelector('.row')?.textContent).toBe('应用里的行')
      // 主界面那一份没有被算进来。
      expect(doc.querySelectorAll('.row')).toHaveLength(2)
    } finally {
      outside.remove()
      scope.release()
    }
  })

  it('id 里带引号也不会把选择器拼坏', () => {
    const scope = createAppScope({
      appId: 'a',
      container: makeContainer('a', '<div id="a&quot;b">带引号的 id</div>'),
      host: {},
    })
    const doc = scope.document as unknown as Document
    expect(() => doc.getElementById('a"b')).not.toThrow()
    scope.release()
  })

  it('addEventListener 挂在容器上：别的应用与主界面的操作打不到它', () => {
    const container = makeContainer('a', '<div id="inner"></div>')
    const scope = createAppScope({ appId: 'a', container, host: {} })
    const doc = scope.document as unknown as Document
    let seen = 0
    doc.addEventListener('paste', () => { seen++ })

    // 主界面上的粘贴（事件在 body 上，不在容器里）：不该触发。
    document.body.dispatchEvent(new Event('paste', { bubbles: true }))
    expect(seen).toBe(0)

    // 应用自己容器里的粘贴：要触发。
    container.dispatchEvent(new Event('paste', { bubbles: true }))
    expect(seen).toBe(1)
    scope.release()
  })

  it('body / head 指向自己的容器，应用挂上去的东西不会跑到主界面上', () => {
    const container = makeContainer('a', '')
    const scope = createAppScope({ appId: 'a', container, host: {} })
    const doc = scope.document as unknown as Document
    expect(doc.body).toBe(container)
    expect(doc.head).toBe(container)

    const layer = document.createElement('div')
    doc.body.appendChild(layer)
    expect(container.contains(layer)).toBe(true)
    expect(document.body.children).toContain(container)
    scope.release()
  })
})

describe('wrapAppScript', () => {
  it('普通脚本包函数作用域，并把替身当参数传进去', () => {
    const out = wrapAppScript('const x = 1', 's1', false)
    expect(out).toContain('(function () {')
    expect(out).toContain('const x = 1')
    expect(out).toContain('__cbScope.window')
    expect(out).toContain('__cbScope.document')
    expect(out).toContain('"s1"')
  })

  it('模块脚本不包函数，改成遮蔽全局名字', () => {
    const out = wrapAppScript('export const a = 1', 's2', true)
    expect(out).not.toContain('(function () {')
    expect(out).toContain('const window = __cbScope.window;')
    expect(out).toContain('const document = __cbScope.document;')
    expect(out).toContain('export const a = 1')
    expect(out).toContain('"s2"')
  })
})
