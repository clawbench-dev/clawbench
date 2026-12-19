/*
 * 待办卡片。
 *
 * 和聊天同页运行，所以直接继承主题和字号。数据来自应用自己的后端：
 * ctx.host.readCard() 会走 manifest 里的 readPath，由平台代理到 todo-app。
 *
 * **整张卡由这个模块自己画**：边框、底色、标题行、正文都是这里的样式，
 * 平台只给一个挂载点（模块加载失败时它显示存下来的兜底文本）。所以这里
 * 不画的话，聊天里就没有卡片的样子。
 *
 * 互动：
 *   - 完成 / 重新打开：ctx.host.request() 改后端，再 ctx.host.act() 给模型回执；
 *   - 打开待办：ctx.host.open({ app: 'todo-app' }) 切到左栏应用页。
 */

const STYLE_ID = 'cb-todo-card-style'

const CSS = `
.todo-card { font: inherit; color: var(--text-primary, #1f2328); margin: 8px 0; border: 1px solid color-mix(in srgb, var(--accent-color, #2563eb) 30%, var(--border-color, #e5e7eb)); border-radius: 8px; background: color-mix(in srgb, var(--accent-color, #2563eb) 6%, var(--bg-primary, #fff)); overflow: hidden; }
.todo-card .tc-head { display: flex; align-items: center; gap: 8px; padding: 9px 11px; background: color-mix(in srgb, var(--accent-color, #2563eb) 12%, transparent); border-bottom: 1px solid color-mix(in srgb, var(--accent-color, #2563eb) 15%, var(--border-color, #e5e7eb)); }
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
.todo-card .tc-actions { display: flex; flex-wrap: wrap; gap: 6px; padding: 0 11px 10px; }
.todo-card .tc-act { border: 1px solid var(--border-color, #e5e7eb); background: var(--bg-secondary, #f9fafb); color: inherit; border-radius: 6px; padding: 4px 9px; font: inherit; font-size: 12px; cursor: pointer; }
.todo-card .tc-act:hover { border-color: var(--accent-color, #2563eb); color: var(--accent-color, #2563eb); }
.todo-card .tc-act:disabled { opacity: .55; cursor: default; }
.todo-card .tc-out { margin: 0 11px 10px; padding: 8px 10px; background: var(--bg-secondary, #f9fafb); border: 1px solid var(--border-color, #e5e7eb); border-radius: 7px; color: var(--text-secondary, #6b7280); font-size: 12px; white-space: pre-wrap; max-height: 120px; overflow: auto; }
.todo-card .tc-out a { color: var(--accent-color, #2563eb); }
.todo-stats { font: inherit; color: var(--text-primary, #1f2328); margin: 8px 0; border: 1px solid color-mix(in srgb, var(--accent-color, #2563eb) 30%, var(--border-color, #e5e7eb)); border-radius: 8px; background: color-mix(in srgb, var(--accent-color, #2563eb) 6%, var(--bg-primary, #fff)); overflow: hidden; padding-bottom: 2px; }
.todo-stats .ts-head { display: flex; align-items: center; gap: 8px; padding: 9px 11px; font-weight: 600; background: color-mix(in srgb, var(--accent-color, #2563eb) 12%, transparent); border-bottom: 1px solid color-mix(in srgb, var(--accent-color, #2563eb) 15%, var(--border-color, #e5e7eb)); }
.todo-stats .ts-bar { height: 8px; margin: 10px 11px 0; border-radius: 999px; background: var(--bg-secondary, #f0f1f3); overflow: hidden; }
.todo-stats .ts-fill { display: block; height: 100%; border-radius: inherit; background: var(--accent-color, #2563eb); transition: width .2s ease; }
.todo-stats .ts-line { padding: 7px 11px 10px; font-size: 12px; color: var(--text-secondary, #6b7280); }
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
    ? { open: '打开待办', complete: '完成', reopen: '重新打开', done: '已完成', pending: '待办中', deleted: '待办已删除', failed: '卡片加载失败', loading: '加载中…', summary: 'AI 总结', import: '导入 TODO.md', share: '导出分享', remind: '每天提醒', working: '处理中…', stats: '待办进度' }
    : { open: 'Open todos', complete: 'Complete', reopen: 'Reopen', done: 'Done', pending: 'To do', deleted: 'Todo deleted', failed: 'Card failed to load', loading: 'Loading…', summary: 'AI summary', import: 'Import TODO.md', share: 'Export & share', remind: 'Daily reminder', working: 'Working…', stats: 'Todo progress' }
}

/**
 * The progress card carries its numbers in the tag attributes, so it needs no
 * backend read. It exists to demonstrate that one app can declare several
 * cards and one module can mount more than one shape.
 */
function mountStats(root, ctx) {
  const L = labels(ctx.locale)
  const total = Math.max(0, Number(ctx.data && ctx.data.total) || 0)
  const done = Math.min(total, Math.max(0, Number(ctx.data && ctx.data.done) || 0))
  const pct = total > 0 ? Math.round((done * 100) / total) : 0

  root.classList.add('todo-stats')
  root.textContent = ''
  root.appendChild(el('div', 'ts-head', (ctx.card && ctx.card.title) || L.stats))
  const bar = el('div', 'ts-bar')
  const fill = el('span', 'ts-fill')
  fill.style.width = pct + '%'
  bar.appendChild(fill)
  root.appendChild(bar)
  root.appendChild(el('div', 'ts-line', done + ' / ' + total + ' ' + L.done))

  return function unmount() {
    root.classList.remove('todo-stats')
    root.textContent = ''
  }
}

export function mount(root, ctx) {
  ensureStyle()
  if (ctx.data && ctx.data.total != null && ctx.data.id == null) {
    return mountStats(root, ctx)
  }
  root.classList.add('todo-card')
  const L = labels(ctx.locale)
  let disposed = false
  let current = null
  let notice = ''
  let shareURL = ''
  let busy = false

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

    const actions = el('div', 'tc-actions')
    actions.append(
      actionButton('summary', L.summary),
      actionButton('import', L.import),
      actionButton('share', L.share),
      actionButton('remind', L.remind),
    )
    root.appendChild(actions)

    if (notice || shareURL) {
      const out = el('div', 'tc-out')
      if (shareURL) {
        const a = el('a', null, '打开分享链接')
        a.href = shareURL
        a.target = '_blank'
        a.rel = 'noopener'
        out.appendChild(a)
        if (notice) out.appendChild(document.createTextNode('\n' + notice))
      } else {
        out.textContent = notice
      }
      root.appendChild(out)
    }
  }

  function actionButton(kind, label) {
    const b = el('button', 'tc-act tc-act-' + kind, label)
    b.type = 'button'
    b.disabled = busy
    b.onclick = function () { void run(kind) }
    return b
  }

  async function run(kind) {
    if (disposed || busy || !current) return
    busy = true
    notice = L.working
    shareURL = ''
    render(current)
    try {
      if (kind === 'summary') {
        const res = await ctx.host.request('POST', '/api/summary')
        notice = (res && res.text) || '没有拿到总结。'
      } else if (kind === 'import') {
        const res = await ctx.host.request('POST', '/api/import', { path: 'TODO.md' })
        notice = '已导入 ' + ((res && res.imported) || 0) + ' 条待办。'
      } else if (kind === 'share') {
        const res = await ctx.host.request('POST', '/api/share')
        shareURL = (res && res.url) || ''
        notice = shareURL ? '已生成分享链接。' : '没有拿到分享链接。'
      } else if (kind === 'remind') {
        const res = await ctx.host.request('POST', '/api/remind')
        notice = res && res.created ? '已创建每天 9 点的提醒。' : '每天 9 点的提醒已经存在。'
      }
    } catch (err) {
      const body = err && err.body
      const detail = body && (body.error || body.message)
      notice = err && err.status === 404 ? '找不到 TODO.md。' : String(detail || (err && err.message ? err.message : err))
    } finally {
      busy = false
      if (!disposed) render(current)
    }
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
