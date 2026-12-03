/*
 * 待办卡片。
 *
 * 和聊天同页运行，所以直接继承主题和字号。数据来自应用自己的后端：
 * ctx.host.readCard() 会走 manifest 里的 readPath，由平台代理到 todo-app。
 *
 * 互动：
 *   - 完成 / 重新打开：ctx.host.request() 改后端，再 ctx.host.act() 给模型回执；
 *   - 打开待办：ctx.host.open({ app: 'todo-app' }) 切到左栏应用页。
 */

const STYLE_ID = 'cb-todo-card-style'

const CSS = `
.todo-card { font: inherit; color: var(--text-primary, #1f2328); }
.todo-card .tc-head { display: flex; align-items: center; gap: 8px; padding: 9px 11px; border-bottom: 1px solid var(--border-color, #e5e7eb); }
.todo-card .tc-dot { width: 8px; height: 8px; border-radius: 50%; background: var(--warning-color, #d97706); flex: none; }
.todo-card .tc-dot.done { background: var(--success-color, #16a34a); }
.todo-card .tc-title { font-weight: 600; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.todo-card .tc-title.done { color: var(--text-muted, #6b7280); text-decoration: line-through; }
.todo-card .tc-spacer { flex: 1; }
.todo-card .tc-open { flex: none; border: 1px solid var(--border-color, #e5e7eb); background: var(--bg-secondary, #f9fafb); color: inherit; border-radius: 6px; padding: 3px 9px; font: inherit; font-size: 12px; cursor: pointer; }
.todo-card .tc-open:hover { border-color: var(--accent-color, #2563eb); color: var(--accent-color, #2563eb); }
.todo-card .tc-body { padding: 8px 11px 10px; display: flex; align-items: center; gap: 10px; }
.todo-card .tc-meta { color: var(--text-secondary, #6b7280); font-size: 12px; flex: 1; min-width: 0; }
.todo-card .tc-btn { flex: none; border: 1px solid var(--border-color, #e5e7eb); background: var(--bg-secondary, #f9fafb); color: inherit; border-radius: 6px; padding: 4px 10px; font: inherit; font-size: 12px; cursor: pointer; }
.todo-card .tc-btn.primary { background: var(--accent-color, #2563eb); border-color: var(--accent-color, #2563eb); color: #fff; }
.todo-card .tc-btn:disabled { opacity: .55; cursor: default; }
.todo-card .tc-state { padding: 12px 11px; color: var(--text-secondary, #6b7280); font-size: 13px; }
`

function ensureStyle() {
  if (document.getElementById(STYLE_ID)) return
  const style = document.createElement('style')
  style.id = STYLE_ID
  style.textContent = CSS
  document.head.appendChild(style)
}

function el(tag, cls, text) {
  const n = document.createElement(tag)
  if (cls) n.className = cls
  if (text != null) n.textContent = String(text)
  return n
}

function labels(locale) {
  const zh = String(locale || '').toLowerCase().indexOf('zh') === 0
  return zh
    ? { open: '打开待办', complete: '完成', reopen: '重新打开', done: '已完成', pending: '待办中', deleted: '待办已删除', failed: '卡片加载失败', loading: '加载中…' }
    : { open: 'Open todos', complete: 'Complete', reopen: 'Reopen', done: 'Done', pending: 'To do', deleted: 'Todo deleted', failed: 'Card failed to load', loading: 'Loading…' }
}

export function mount(root, ctx) {
  ensureStyle()
  root.classList.add('todo-card')
  const L = labels(ctx.locale)
  let disposed = false
  let current = null

  function state(text) {
    root.textContent = ''
    root.appendChild(el('div', 'tc-state', text))
  }

  function render(todo) {
    if (disposed) return
    current = todo
    root.textContent = ''

    const head = el('div', 'tc-head')
    head.appendChild(el('span', 'tc-dot' + (todo.done ? ' done' : '')))
    head.appendChild(el('span', 'tc-title' + (todo.done ? ' done' : ''), todo.title || ('#' + todo.id)))
    head.appendChild(el('span', 'tc-spacer'))
    const open = el('button', 'tc-open', L.open)
    open.type = 'button'
    open.onclick = function () { ctx.host.open({ app: 'todo-app' }) }
    head.appendChild(open)

    const body = el('div', 'tc-body')
    const meta = el('span', 'tc-meta', (todo.done ? L.done : L.pending) + (todo.createdAt ? ' · ' + new Date(todo.createdAt).toLocaleString() : ''))
    const toggle = el('button', 'tc-btn' + (todo.done ? '' : ' primary'), todo.done ? L.reopen : L.complete)
    toggle.type = 'button'
    toggle.onclick = function () { void toggleTodo(todo, toggle) }
    body.append(meta, toggle)
    root.append(head, body)
  }

  async function toggleTodo(todo, button) {
    if (disposed) return
    button.disabled = true
    try {
      const updated = await ctx.host.request('POST', '/api/todos/' + encodeURIComponent(String(todo.id)) + '/toggle')
      if (disposed) return
      render(updated)
      // The app state changed; tell the platform so the next model turn knows.
      await ctx.host.act(updated.done ? 'complete' : 'reopen', { id: updated.id })
    } catch (err) {
      if (disposed) return
      button.disabled = false
      const status = err && err.status
      state(status === 404 ? L.deleted : L.failed)
    }
  }

  state(L.loading)
  ctx.host.readCard()
    .then(function (todo) {
      if (!disposed) render(todo)
    })
    .catch(function (err) {
      if (disposed) return
      state(err && err.status === 404 ? L.deleted : L.failed)
    })

  if (ctx.host.onTheme) {
    ctx.host.onTheme(function () {
      if (current) render(current)
    })
  }

  return function unmount() {
    disposed = true
    current = null
    root.classList.remove('todo-card')
    root.textContent = ''
  }
}
