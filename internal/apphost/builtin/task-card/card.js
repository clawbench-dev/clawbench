/*
 * 任务卡应用。
 *
 * 它只做两件事：按卡片里的 id 取任务数据，然后画出来。取数走平台代发
 * （card.read），点击交给宿主（card.open）。页面自己拿不到登录态，也不
 * 需要拿——这正是卡片跑在沙箱 iframe 里的意义。
 */
;(function () {
  'use strict'

  var root = document.getElementById('card')
  var loading = false
  var rendered = false

  function el(tag, cls, text) {
    var n = document.createElement(tag)
    if (cls) n.className = cls
    if (text != null) n.textContent = String(text)
    return n
  }

  function state(text) {
    root.textContent = ''
    root.appendChild(el('div', 'state', text))
    reportHeight()
  }

  function labels(locale) {
    var zh = String(locale || '').toLowerCase().indexOf('zh') === 0
    var L = zh
      ? { cron: '频率', agent: '执行者', repeat: '重复', status: '状态', last: '上次运行', next: '下次运行', prompt: '提示词', open: '打开任务', deleted: '任务已删除', failed: '卡片加载失败', unlimited: '不限次数', once: '仅一次', active: '运行中', paused: '已暂停', error: '异常', loading: '加载中…' }
      : { cron: 'Schedule', agent: 'Agent', repeat: 'Repeat', status: 'Status', last: 'Last run', next: 'Next run', prompt: 'Prompt', open: 'Open task', deleted: 'Task deleted', failed: 'Card failed to load', unlimited: 'Unlimited', once: 'Once', active: 'Active', paused: 'Paused', error: 'Error', loading: 'Loading…' }
    L.zh = zh
    return L
  }

  function statusText(task, L) {
    if (task.status === 'active') return L.active
    if (task.status === 'paused') return L.paused
    if (task.status === 'error') return L.error
    return task.status || ''
  }

  function relative(iso, zh) {
    if (!iso) return ''
    var t = Date.parse(iso)
    if (isNaN(t)) return ''
    var diff = t - Date.now()
    var abs = Math.abs(diff)
    var unit = abs < 60000 ? ['秒', 'second', 1000]
      : abs < 3600000 ? ['分钟', 'minute', 60000]
      : abs < 86400000 ? ['小时', 'hour', 3600000]
      : ['天', 'day', 86400000]
    var n = Math.round(abs / unit[2])
    var text = n + (zh ? unit[0] : ' ' + unit[1] + (n === 1 ? '' : 's'))
    return diff >= 0 ? (zh ? text + '后' : 'in ' + text) : (zh ? text + '前' : text + ' ago')
  }

  function row(k, v, wrap) {
    var r = el('div', 'row')
    r.appendChild(el('span', 'k', k))
    r.appendChild(el('span', 'v' + (wrap ? ' wrap' : ''), v))
    return r
  }

  function render(task) {
    var L = labels(window.clawbench.getContext() && window.clawbench.getContext().locale)
    root.textContent = ''

    var head = el('div', 'head')
    head.appendChild(el('span', 'dot ' + (task.status || '')))
    head.appendChild(el('span', 'title', task.name || ('#' + task.id)))
    head.appendChild(el('span', 'spacer'))
    if (task.id) {
      var open = el('button', 'open', L.open)
      open.addEventListener('click', function () {
        window.clawbench.card.open({ tab: 'tasks', id: task.id })
      })
      head.appendChild(open)
    }
    root.appendChild(head)

    var body = el('div', 'body')
    if (task.triggerMode === 'event') {
      body.appendChild(row(L.cron, task.eventTypes || ''))
    } else if (task.triggerMode === 'email') {
      body.appendChild(row(L.cron, task.mailSubject || task.mailFolder || 'email'))
    } else {
      body.appendChild(row(L.cron, task.cronExpr || ''))
    }
    if (task.agentId) body.appendChild(row(L.agent, task.agentId))
    var repeat = task.repeatMode === 'once' ? L.once : L.unlimited
    if (task.maxRuns > 0) repeat += ' (' + (task.runCount || 0) + '/' + task.maxRuns + ')'
    body.appendChild(row(L.repeat, repeat))
    body.appendChild(row(L.status, statusText(task, L)))
    if (task.lastRunAt) body.appendChild(row(L.last, relative(task.lastRunAt, L.zh)))
    if (task.nextRunAt) body.appendChild(row(L.next, relative(task.nextRunAt, L.zh)))
    if (task.prompt) body.appendChild(row(L.prompt, task.prompt, true))
    root.appendChild(body)
    reportHeight()
  }

  function reportHeight() {
    var h = Math.ceil(document.documentElement.scrollHeight || 0)
    h = Math.max(0, Math.min(h, 2000))
    if (window.clawbench && window.clawbench.card) window.clawbench.card.setHeight(h)
  }

  function load(card) {
    if (loading || rendered) return
    loading = true
    state(labels(window.clawbench.getContext() && window.clawbench.getContext().locale).loading)
    window.clawbench
      .invoke('card.read', { card: card.name, id: String(card.payload && card.payload.id) })
      .then(function (task) {
        rendered = true
        loading = false
        if (!task) {
          state(labels(window.clawbench.getContext().locale).deleted)
          return
        }
        render(task)
      })
      .catch(function (err) {
        loading = false
        var L = labels(window.clawbench.getContext() && window.clawbench.getContext().locale)
        state((err && err.status === 404 ? L.deleted : L.failed) + (card.fallback ? ' · ' + card.fallback : ''))
      })
  }

  function applyContext(ctx) {
    if (!ctx) return
    document.documentElement.dataset.theme = ctx.themeBase === 'dark' ? 'dark' : 'light'
    var scale = typeof ctx.uiScale === 'number' && ctx.uiScale > 0 ? ctx.uiScale : 1
    document.documentElement.style.fontSize = 15 * scale + 'px'
    if (ctx.card) load(ctx.card)
    reportHeight()
  }

  if (!window.clawbench) {
    state('SDK 未加载')
    return
  }

  window.clawbench.onContext(applyContext)
  if (window.clawbench.getContext()) applyContext(window.clawbench.getContext())

  if (window.ResizeObserver) {
    new ResizeObserver(function () { reportHeight() }).observe(document.body)
  }
  window.addEventListener('load', reportHeight)
})()
