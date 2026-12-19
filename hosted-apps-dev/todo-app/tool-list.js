/*
 * 「列待办」的聊天渲染。
 *
 * 清单 manifest.json 的 toolRenderers[] 把 todo/list_todos 绑到这个模块，呈现
 * 方式是 inline：标题条 + 正文直接摊在消息里。
 *
 * 平台画外壳（图标、名字、摘要、状态、耗时、来源徽标与折叠按钮），这个模块
 * 只画正文——把 list_todos 返回的清单画成一个列表。同一个模块换个
 * presentation 就是抽屉里的正文，代码一个字都不用改。
 *
 * 数据可能晚到：第一次挂载时 ctx.item.output 还没有值（调用还没结束，或者结果
 * 还没取回来）。宿主在数据落地后会重挂一次这个模块，所以这里只按「现在拿到了
 * 什么」画一版，不自己订阅。
 */

const STYLE_ID = 'cb-todo-tool-list-style'

const CSS = `
.cb-todo-list { font: inherit; color: var(--text-primary, #1f2328); padding: 8px 11px; }
.cb-todo-list .tl-note { color: var(--text-secondary, #6b7280); font-size: 13px; }
.cb-todo-list .tl-raw { margin: 0; color: var(--text-secondary, #6b7280); font-size: 12px; white-space: pre-wrap; }
.cb-todo-list .tl-items { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 6px; }
.cb-todo-list .tl-item { display: flex; align-items: flex-start; gap: 8px; min-width: 0; }
.cb-todo-list .tl-box { flex: none; width: 13px; height: 13px; margin-top: 2px; border: 1.5px solid var(--border-color, #d1d5db); border-radius: 4px; display: inline-flex; align-items: center; justify-content: center; font-size: 10px; line-height: 1; color: #fff; }
.cb-todo-list .tl-box.done { background: var(--success-color, #16a34a); border-color: var(--success-color, #16a34a); }
.cb-todo-list .tl-title { min-width: 0; overflow-wrap: anywhere; }
.cb-todo-list .tl-title.done { color: var(--text-muted, #6b7280); text-decoration: line-through; }
.cb-todo-list .tl-count { margin-top: 8px; color: var(--text-secondary, #6b7280); font-size: 12px; }
`

function ensureStyle() {
  if (document.getElementById(STYLE_ID)) return
  const style = document.createElement('style')
  style.id = STYLE_ID
  style.textContent = CSS
  document.head.appendChild(style)
}

function node(tag, cls, text) {
  const n = document.createElement(tag)
  if (cls) n.className = cls
  if (text != null) n.textContent = String(text)
  return n
}

function labels(locale) {
  const zh = String(locale || '').toLowerCase().indexOf('zh') === 0
  return zh
    ? {
        loading: '加载中…',
        none: '还没有待办',
        empty: '这次调用没有输出',
        failed: '这次调用出错了',
        count: function (done, total) { return '共 ' + total + ' 条，已完成 ' + done + ' 条' },
      }
    : {
        loading: 'Loading…',
        none: 'No todos yet',
        empty: 'This call returned nothing',
        failed: 'This call failed',
        count: function (done, total) { return total + ' todo(s), ' + done + ' done' },
      }
}

export function mount(root, ctx) {
  ensureStyle()

  const L = labels(ctx.locale)
  const item = ctx.item || {}

  root.classList.add('cb-todo-list')
  root.textContent = ''

  function unmount() {
    root.classList.remove('cb-todo-list')
    root.textContent = ''
  }

  function note(text, cls) {
    root.textContent = ''
    root.appendChild(node('div', cls || 'tl-note', text))
  }

  // 输出还没到：调用在跑是「加载中…」，跑完了还没有结果就是没有输出。
  // list_todos 不吃参数（schema 里 properties 是空的），所以入参没有可画的。
  const output = item.output == null ? '' : String(item.output)
  if (output.trim() === '') {
    if (item.done) note(item.status === 'error' ? L.failed : L.empty)
    else note(L.loading)
    return unmount
  }

  let todos = null
  try {
    const parsed = JSON.parse(output)
    if (parsed && Array.isArray(parsed.todos)) todos = parsed.todos
  } catch (err) {
    todos = null
  }

  // 不是那段 JSON（工具报错、或将来换了纯文本）就原样显示，别把输出弄丢。
  if (!todos) {
    note(output, 'tl-raw')
    return unmount
  }

  root.textContent = ''
  if (todos.length === 0) {
    note(L.none)
    return unmount
  }

  const list = node('ul', 'tl-items')
  let done = 0
  for (const todo of todos) {
    const isDone = !!(todo && todo.done)
    if (isDone) done++
    const li = node('li', 'tl-item')
    li.append(
      node('span', 'tl-box' + (isDone ? ' done' : ''), isDone ? '✓' : ''),
      node('span', 'tl-title' + (isDone ? ' done' : ''), (todo && todo.title) || ('#' + (todo && todo.id))),
    )
    list.appendChild(li)
  }
  root.appendChild(list)
  root.appendChild(node('div', 'tl-count', L.count(done, todos.length)))

  return unmount
}
