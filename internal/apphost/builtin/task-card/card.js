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
.cb-task-card .cb-body { padding: 12px 14px 4px; font-size: var(--font-size-sm, 13px); line-height: 1.6; }
.cb-task-card .cb-row { display: flex; gap: 8px; margin-bottom: 6px; }
.cb-task-card .cb-k { flex: none; width: 70px; color: var(--text-secondary, #6b7280); }
.cb-task-card .cb-v { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cb-task-card .cb-v.wrap { white-space: normal; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; }
.cb-task-card .cb-actions { display: flex; justify-content: flex-end; padding: 0 14px 12px; }
.cb-task-card .cb-open { flex: none; border: 1px solid var(--border-color, #e5e7eb); background: var(--bg-secondary, #f9fafb); color: inherit; border-radius: 6px; padding: 4px 10px; font: inherit; font-size: 12px; cursor: pointer; }
.cb-task-card .cb-open:hover { border-color: var(--accent-color, #2563eb); color: var(--accent-color, #2563eb); }
.cb-task-card .cb-state { padding: 12px 14px; font-size: 13px; color: var(--text-secondary, #6b7280); }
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
  let refreshing = false

  function startTimer() {
    if (timer || disposed) return
    // Relative times go stale, and a task deleted in another tab must not keep
    // looking alive until the page reloads. Re-read on the same cadence.
    timer = setInterval(function () {
      if (!visible || disposed || refreshing) return
      refreshing = true
      ctx.host.readCard()
        .then(function (task) {
          if (disposed) return
          if (!task) {
            currentTask = null
            stopTimer()
            state(L.deleted)
            return
          }
          render(task)
        })
        .catch(function (err) {
          if (disposed) return
          if (err && err.status === 404) {
            currentTask = null
            stopTimer()
            state(L.deleted)
          }
        })
        .finally(function () { refreshing = false })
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
    currentTask = task
    startTimer()
    root.textContent = ''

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

    const actions = el('div', 'cb-actions')
    const open = el('button', 'cb-open', L.open)
    open.type = 'button'
    open.addEventListener('click', function () {
      ctx.host.open({ tab: 'tasks', id: task.id })
    })
    actions.appendChild(open)
    root.appendChild(actions)
  }

  // The card may scroll out of view; pause the refresh while it is not
  // visible so a long history of cards does not keep polling.
  if (ctx.host.onVisible) {
    ctx.host.onVisible(function (v) {
      visible = v
      if (v && currentTask && !disposed) startTimer()
      if (!v) stopTimer()
    })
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
