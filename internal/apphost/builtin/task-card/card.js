/*
 * 任务卡模块。
 *
 * 它和聊天在同一个页面里，所以主题、字号、语言都直接继承，不需要 iframe
 * 也不需要桥接。唯一的出口是 ctx.host：按 id 取任务数据、打开任务页。
 *
 * 契约（宿主调用）：
 *   export function mount(el, ctx) -> 清理函数
 * ctx: { data, card, theme, locale, uiScale, host }
 * host: { readCard(), open(target), onVisible(fn), isVisible() }
 */

const STYLE_ID = 'cb-task-card-style'

const CSS = `
.cb-task-card { font: inherit; color: var(--text-primary, #1f2328); }
.cb-task-card .cb-head { display: flex; align-items: center; gap: 8px; padding: 8px 10px; border-bottom: 1px solid var(--border-color, #e5e7eb); }
.cb-task-card .cb-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--text-muted, #9ca3af); flex: none; }
.cb-task-card .cb-dot.active { background: var(--success-color, #16a34a); }
.cb-task-card .cb-dot.paused { background: var(--warning-color, #d97706); }
.cb-task-card .cb-dot.error { background: var(--error-color, #dc2626); }
.cb-task-card .cb-title { font-weight: 600; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cb-task-card .cb-spacer { flex: 1; }
.cb-task-card .cb-open { flex: none; border: 1px solid var(--border-color, #e5e7eb); background: var(--bg-secondary, #f9fafb); color: inherit; border-radius: 6px; padding: 3px 9px; font: inherit; font-size: 12px; cursor: pointer; }
.cb-task-card .cb-open:hover { border-color: var(--accent-color, #2563eb); color: var(--accent-color, #2563eb); }
.cb-task-card .cb-body { padding: 6px 10px 8px; }
.cb-task-card .cb-row { display: flex; gap: 10px; padding: 2px 0; font-size: 13px; }
.cb-task-card .cb-k { flex: none; width: 4.5em; color: var(--text-secondary, #6b7280); }
.cb-task-card .cb-v { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cb-task-card .cb-v.wrap { white-space: normal; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; }
.cb-task-card .cb-state { padding: 10px; font-size: 13px; color: var(--text-secondary, #6b7280); }
`

function ensureStyle() {
  if (document.getElementById(STYLE_ID)) return
  const style = document.createElement('style')
  style.id = STYLE_ID
  style.textContent = CSS
  document.head.appendChild(style)
}

function labels(locale) {
  const zh = String(locale || '').toLowerCase().indexOf('zh') === 0
  const L = zh
    ? { cron: '频率', agent: '执行者', repeat: '重复', status: '状态', last: '上次运行', next: '下次运行', prompt: '提示词', open: '打开任务', deleted: '任务已删除', failed: '卡片加载失败', unlimited: '不限次数', once: '仅一次', active: '运行中', paused: '已暂停', error: '异常', loading: '加载中…' }
    : { cron: 'Schedule', agent: 'Agent', repeat: 'Repeat', status: 'Status', last: 'Last run', next: 'Next run', prompt: 'Prompt', open: 'Open task', deleted: 'Task deleted', failed: 'Card failed to load', unlimited: 'Unlimited', once: 'Once', active: 'Active', paused: 'Paused', error: 'Error', loading: 'Loading…' }
  L.zh = zh
  return L
}

function relative(iso, zh) {
  if (!iso) return ''
  const t = Date.parse(iso)
  if (isNaN(t)) return ''
  const diff = t - Date.now()
  const abs = Math.abs(diff)
  const unit = abs < 60000 ? ['秒', 'second', 1000]
    : abs < 3600000 ? ['分钟', 'minute', 60000]
    : abs < 86400000 ? ['小时', 'hour', 3600000]
    : ['天', 'day', 86400000]
  const n = Math.round(abs / unit[2])
  const text = n + (zh ? unit[0] : ' ' + unit[1] + (n === 1 ? '' : 's'))
  return diff >= 0 ? (zh ? text + '后' : 'in ' + text) : (zh ? text + '前' : text + ' ago')
}

function el(tag, cls, text) {
  const n = document.createElement(tag)
  if (cls) n.className = cls
  if (text != null) n.textContent = String(text)
  return n
}

function row(L, key, value, wrap) {
  const r = el('div', 'cb-row')
  r.appendChild(el('span', 'cb-k', key))
  r.appendChild(el('span', 'cb-v' + (wrap ? ' wrap' : ''), value))
  return r
}

function statusText(task, L) {
  if (task.status === 'active') return L.active
  if (task.status === 'paused') return L.paused
  if (task.status === 'error') return L.error
  return task.status || ''
}

export function mount(root, ctx) {
  ensureStyle()
  // Every rule is scoped under .cb-task-card; without this the module's DOM
  // renders as unstyled text.
  root.classList.add('cb-task-card')
  const L = labels(ctx.locale)
  let disposed = false
  let visible = true
  let currentTask = null
  let timer = null

  function startTimer() {
    if (timer || disposed) return
    // Relative times ("in 5 minutes") go stale while the card stays open.
    timer = setInterval(function () {
      if (visible && currentTask && !disposed) render(currentTask)
    }, 30000)
  }

  function stopTimer() {
    if (!timer) return
    clearInterval(timer)
    timer = null
  }

  function state(text) {
    root.textContent = ''
    root.appendChild(el('div', 'cb-state', text))
  }

  function render(task) {
    if (disposed) return
    root.textContent = ''

    const head = el('div', 'cb-head')
    head.appendChild(el('span', 'cb-dot ' + (task.status || '')))
    head.appendChild(el('span', 'cb-title', task.name || ('#' + task.id)))
    head.appendChild(el('span', 'cb-spacer'))
    const open = el('button', 'cb-open', L.open)
    open.type = 'button'
    open.addEventListener('click', function () {
      ctx.host.open({ tab: 'tasks', id: task.id })
    })
    head.appendChild(open)
    root.appendChild(head)

    const body = el('div', 'cb-body')
    if (task.triggerMode === 'event') {
      body.appendChild(row(L, L.cron, task.eventTypes || ''))
    } else if (task.triggerMode === 'email') {
      body.appendChild(row(L, L.cron, task.mailSubject || task.mailFolder || 'email'))
    } else {
      body.appendChild(row(L, L.cron, task.cronExpr || ''))
    }
    if (task.agentId) body.appendChild(row(L, L.agent, task.agentId))
    let repeat = task.repeatMode === 'once' ? L.once : L.unlimited
    if (task.maxRuns > 0) repeat += ' (' + (task.runCount || 0) + '/' + task.maxRuns + ')'
    body.appendChild(row(L, L.repeat, repeat))
    body.appendChild(row(L, L.status, statusText(task, L)))
    if (task.lastRunAt) body.appendChild(row(L, L.last, relative(task.lastRunAt, L.zh)))
    if (task.nextRunAt) body.appendChild(row(L, L.next, relative(task.nextRunAt, L.zh)))
    if (task.prompt) body.appendChild(row(L, L.prompt, task.prompt, true))
    root.appendChild(body)
  }

  state(L.loading)
  ctx.host
    .readCard()
    .then(function (task) {
      if (disposed) return
      if (!task) state(L.deleted)
      else render(task)
    })
    .catch(function (err) {
      if (disposed) return
      const notFound = err && err.status === 404
      state((notFound ? L.deleted : L.failed) + (ctx.card && ctx.card.brief ? ' · ' + ctx.card.brief : ''))
    })

  return function unmount() {
    disposed = true
    stopTimer()
    currentTask = null
    root.classList.remove('cb-task-card')
    root.textContent = ''
  }
}
