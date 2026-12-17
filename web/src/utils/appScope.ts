/**
 * 一个托管应用页面的"自己的世界"：`window` 与 `document` 的替身。
 *
 * # 为什么需要
 *
 * 应用页面和主界面在同一个文档里跑（没有 iframe）。以前平台的做法是"同一时刻
 * 只挂一个应用页面"——切走就把页面拆掉，切回来重新加载。代价是用户切一下页签
 * 再回来，应用就像刚打开：输入到一半的东西、滚动位置、筛选状态全没了。
 *
 * 要留住页面，就得让两个应用同时活着。它们会撞的是两样东西：
 *
 *   - `window`：SDK 往 `window.clawbench`、`window.__clawbenchHostApp`、
 *     `window.__clawbenchAppId` 上挂东西，后挂的会盖掉先挂的；
 *   - `document`：`getElementById` / `querySelectorAll` 是整篇文档的查询，两个
 *     应用用同一个 id（`#title`、`#list`）就会互相找错元素；后台那个应用的
 *     `document.addEventListener('paste')` 还会抢走主界面的粘贴。
 *
 * 这里给每个应用页面做一份替身：`window` 上那几个平台名字是这个应用自己的，
 * `document` 的查询与监听被关进它自己的容器里。页面脚本注入时把这两个替身当
 * 参数传进去（见 `wrapAppScript`），应用代码一个字都不用改。
 *
 * # 这不是隔离
 *
 * 替身只挡住"应用之间互相撞"，不挡应用读主界面：`window` 上别的属性照旧读得到
 * 真 window，请求照旧是同源请求。隔离的前提仍然是"应用都是自己人写"（见
 * `docs/spec/features/hosted-apps.md` 的「渲染方式」一节）。
 */

/** 注册表挂在 window 上的名字：注入的脚本靠它找到自己那份替身。 */
export const SCOPES_KEY = '__clawbenchScopes'

export interface AppScope {
  /** 传给应用脚本的 window 替身。 */
  window: Record<string, unknown>
  /** 传给应用脚本的 document 替身（查询与监听限定在容器里）。 */
  document: Record<string, unknown>
  /** 注册表里的钥匙（就是应用 id）；`wrapAppScript` 用它让脚本找到自己那份替身。 */
  token: string
  /** 这个应用自己的 SDK 对象（`window.clawbench`），宿主推环境与数据变化用。 */
  sdk(): Record<string, unknown> | undefined
  /** 卸载：把注册表里这一条删掉，否则容器没了它还在内存里。 */
  release(): void
}

type Fn = (...args: unknown[]) => unknown

interface ScopeEntry {
  window: unknown
  document: unknown
}

/**
 * 需要绑回真对象上的宿主函数。
 *
 * 普通函数（`setTimeout`、`addEventListener`、`getComputedStyle`）没有 `prototype`，
 * 脱离 window 调用会报 `Illegal invocation`；构造器（`Event`、`URL`、
 * `AbortController`）有 `prototype`，绑了反而没法 `new`。
 */
function needsBinding(value: unknown): value is Fn {
  return typeof value === 'function' && !('prototype' in (value as object))
}

/** 属性选择器里的字符串字面量转义：`"` 与 `\` 必须转，否则选择器会断开。 */
function escapeAttr(value: string): string {
  return value.replace(/\\/g, '\\\\').replace(/"/g, '\\"')
}

function createWindowProxy(
  own: Record<string, unknown>,
  doc: unknown,
  onSdkAssigned: () => void,
): unknown {
  const real = window as unknown as Record<string, unknown>
  return new Proxy(real, {
    get(target, prop, receiver) {
      // `window.window`、`self`、`globalThis` 都指向这份替身自己：应用拿到的是
      // 自己那一份，而不是主界面的 window。
      if (
        prop === 'window' || prop === 'self' || prop === 'globalThis' ||
        prop === 'top' || prop === 'parent' || prop === 'frames'
      ) {
        return receiver
      }
      if (prop === 'document') return doc
      if (typeof prop === 'string' && Object.prototype.hasOwnProperty.call(own, prop)) return own[prop]
      const value = Reflect.get(target, prop, target)
      return needsBinding(value) ? value.bind(target) : value
    },
    set(target, prop, value) {
      if (typeof prop === 'string' && Object.prototype.hasOwnProperty.call(own, prop)) {
        own[prop] = value
        if (prop === 'clawbench') onSdkAssigned()
        return true
      }
      // 其它名字照旧写到真 window 上（"别往 window 上挂东西"那条规矩仍然成立：
      // 挂上去就跑到主界面了，和别的应用撞名）。
      return Reflect.set(target, prop, value)
    },
    has(target, prop) {
      if (typeof prop === 'string' && Object.prototype.hasOwnProperty.call(own, prop)) return true
      return prop in target
    },
  })
}

function createDocumentProxy(container: HTMLElement): unknown {
  const real = document as unknown as Record<string, unknown>
  const scoped: Record<string, unknown> = {
    getElementById: (id: string) => container.querySelector(`[id="${escapeAttr(String(id))}"]`),
    querySelector: (sel: string) => container.querySelector(sel),
    querySelectorAll: (sel: string) => container.querySelectorAll(sel),
    getElementsByClassName: (cls: string) => container.getElementsByClassName(cls),
    getElementsByTagName: (tag: string) => container.getElementsByTagName(tag),
    getElementsByName: (name: string) => container.querySelectorAll(`[name="${escapeAttr(String(name))}"]`),
    // 监听挂在容器上，不是整篇文档：应用里的输入框获得焦点时事件会冒泡到容器，
    // 而用户在别处（聊天输入框、另一个应用）的操作不会打到它。
    addEventListener: (type: string, fn: EventListenerOrEventListenerObject, opts?: unknown) =>
      container.addEventListener(type, fn, opts as AddEventListenerOptions),
    removeEventListener: (type: string, fn: EventListenerOrEventListenerObject, opts?: unknown) =>
      container.removeEventListener(type, fn, opts as AddEventListenerOptions),
    // 应用往 body / head 上挂东西（全屏预览层、临时样式）都落在自己的容器里，
    // 不会跑到主界面的文档上。
    body: container,
    head: container,
    documentElement: container,
  }
  return new Proxy(real, {
    get(target, prop) {
      if (typeof prop === 'string' && Object.prototype.hasOwnProperty.call(scoped, prop)) return scoped[prop]
      const value = Reflect.get(target, prop, target)
      return needsBinding(value) ? value.bind(target) : value
    },
  })
}

function registry(): Record<string, ScopeEntry> {
  const w = window as unknown as Record<string, unknown>
  let table = w[SCOPES_KEY] as Record<string, ScopeEntry> | undefined
  if (!table) {
    table = {}
    w[SCOPES_KEY] = table
  }
  return table
}

/**
 * 给一个应用页面建一份替身。
 *
 * `container` 是页面挂进去的那个元素：`document` 的查询与监听都以它为边界，
 * 所以两个应用同时活着也不会互相找错元素。
 */
export function createAppScope(options: {
  appId: string
  container: HTMLElement
  /** 宿主接口（`__clawbenchHostApp`）：SDK 用它通知"数据变了 / 塞文字 / 打开文件"。 */
  host: Record<string, unknown>
  /**
   * 页面把 SDK 装上来（给 `window.clawbench` 赋值）时回调。
   *
   * 宿主在挂载完成后会推一次环境，但页面脚本可能比它晚执行（外链脚本走浏览器
   * 加载那条路），只推一次会漏。这里在 SDK 出现时再推一次。
   */
  onSdkAssigned?: (scope: AppScope) => void
}): AppScope {
  const own: Record<string, unknown> = {
    __clawbenchAppId: options.appId,
    __clawbenchHostApp: options.host,
    clawbench: undefined,
  }
  let scope: AppScope | null = null
  const doc = createDocumentProxy(options.container)
  const win = createWindowProxy(own, doc, () => {
    if (scope) options.onSdkAssigned?.(scope)
  })
  // 钥匙就是应用 id：一个应用只有一份替身，注入的脚本按 id 找它。
  const token = options.appId
  const entry: ScopeEntry = { window: win, document: doc }
  registry()[token] = entry
  scope = {
    window: win as Record<string, unknown>,
    document: doc as Record<string, unknown>,
    token,
    sdk: () => own.clawbench as Record<string, unknown> | undefined,
    release: () => {
      const table = registry()
      // 只删自己那一条：同一应用重新挂载时旧的那份 release 不能把新的删掉。
      if (table[token] === entry) delete table[token]
    },
  }
  return scope
}

/**
 * 把应用页面的一段脚本包上替身，返回可以直接注入的源码。
 *
 * 普通脚本包一层函数，把替身当参数传进去（函数作用域顺带让顶层 `const` 重复
 * 执行不报"已声明"）。模块脚本自带作用域、不能包函数，改成在顶部用同名常量
 * 把全局名字遮蔽掉——模块作用域允许这么做，`import` 也不受影响。
 */
export function wrapAppScript(source: string, token: string, isModule: boolean): string {
  const key = JSON.stringify(token)
  const table = JSON.stringify(SCOPES_KEY)
  if (isModule) {
    return [
      `const __cbScopes = globalThis[${table}] || {};`,
      `const __cbScope = __cbScopes[${key}];`,
      `if (!__cbScope) throw new Error('clawbench: app scope is gone');`,
      'const window = __cbScope.window;',
      'const self = __cbScope.window;',
      'const top = __cbScope.window;',
      'const parent = __cbScope.window;',
      'const frames = __cbScope.window;',
      'const document = __cbScope.document;',
      source,
    ].join('\n')
  }
  return [
    '(function () {',
    `  var __cbScopes = window[${table}] || {};`,
    `  var __cbScope = __cbScopes[${key}];`,
    '  if (!__cbScope) return;',
    '  return (function (window, self, globalThis, top, parent, frames, document) {',
    source,
    '  })(__cbScope.window, __cbScope.window, __cbScope.window, __cbScope.window, __cbScope.window, __cbScope.window, __cbScope.document);',
    '})();',
  ].join('\n')
}
