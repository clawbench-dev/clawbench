/*
 * 「新建待办」的抽屉正文。
 *
 * 清单 manifest.json 的 toolRenderers[] 把 todo/create_todo 绑到这个模块，呈现
 * 方式是 expand：消息流里只有一行胶囊，点开才在抽屉里看到这份正文。
 *
 * 外壳（图标、名字、摘要、状态、耗时、来源徽标）和抽屉头都是平台画的，这个
 * 模块只画新建出来那条待办，**不要重画标题条**。
 *
 * 入参在 ctx.item.data 里（create_todo 只有 title），结果在 ctx.item.output 里
 * （{"todo":{"id":…,"title":…,"done":…}}）。输出可能晚到：抽屉是点开后才取结果
 * 的，第一次挂载时它还没有值；宿主在数据落地后会重挂一次这个模块，所以这里只
 * 按「现在拿到了什么」画一版，不自己订阅，也不自己发请求。
 */

const STYLE_ID = 'cb-todo-tool-create-style'

const CSS = `
.cb-todo-created { font: inherit; color: var(--text-primary, #1f2328); padding: 10px 11px; }
.cb-todo-created .tn-title { font-weight: 600; overflow-wrap: anywhere; }
.cb-todo-created .tn-title.done { color: var(--text-muted, #6b7280); text-decoration: line-through; }
.cb-todo-created .tn-meta { margin-top: 5px; display: flex; flex-wrap: wrap; align-items: center; gap: 6px; color: var(--text-secondary, #6b7280); font-size: 12px; }
.cb-todo-created .tn-pill { border: 1px solid var(--border-color, #e5e7eb); background: var(--bg-secondary, #f9fafb); border-radius: 999px; padding: 1px 8px; }
.cb-todo-created .tn-pill.done { border-color: var(--success-color, #16a34a); color: var(--success-color, #16a34a); }
.cb-todo-created .tn-note { margin-top: 8px; color: var(--text-secondary, #6b7280); font-size: 13px; }
.cb-todo-created .tn-raw { margin: 8px 0 0; color: var(--text-secondary, #6b7280); font-size: 12px; white-space: pre-wrap; }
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
    ? { creating: '正在新建…', done: '已完成', pending: '待办中', empty: '这次调用没有输出', failed: '这次调用出错了', idPrefix: '编号 ' }
    : { creating: 'Creating…', done: 'Done', pending: 'To do', empty: 'This call returned nothing', failed: 'This call failed', idPrefix: 'id ' }
}

export function mount(root, ctx) {
  ensureStyle()

  const L = labels(ctx.locale)
  const item = ctx.item || {}
  const input = item.data || {}
  const inputTitle = input.title == null ? '' : String(input.title)

  root.classList.add('cb-todo-created')
  root.textContent = ''

  function unmount() {
    root.classList.remove('cb-todo-created')
    root.textContent = ''
  }

  function note(text) {
    root.appendChild(node('div', 'tn-note', text))
  }

  function raw(text) {
    root.appendChild(node('pre', 'tn-raw', text))
  }

  const output = item.output == null ? '' : String(item.output)

  // 结果还没到：先把入参里那个标题摆出来，让人知道点开的这一条是在建什么。
  if (output.trim() === '') {
    if (item.done) {
      if (item.status === 'error') {
        note(L.failed)
      } else {
        if (inputTitle) root.appendChild(node('div', 'tn-title', inputTitle))
        note(L.empty)
      }
    } else {
      if (inputTitle) root.appendChild(node('div', 'tn-title', inputTitle))
      note(L.creating)
    }
    return unmount
  }

  let todo = null
  try {
    const parsed = JSON.parse(output)
    if (parsed && parsed.todo && typeof parsed.todo === 'object') todo = parsed.todo
  } catch (err) {
    todo = null
  }

  // 不是那段 JSON（工具报错、或将来换了纯文本）就原样显示，别把输出弄丢。
  if (!todo) {
    if (inputTitle) root.appendChild(node('div', 'tn-title', inputTitle))
    raw(output)
    return unmount
  }

  const isDone = !!todo.done
  root.appendChild(node('div', 'tn-title' + (isDone ? ' done' : ''), todo.title || inputTitle || ('#' + todo.id)))

  const meta = node('div', 'tn-meta')
  meta.appendChild(node('span', 'tn-pill' + (isDone ? ' done' : ''), isDone ? L.done : L.pending))
  if (todo.id != null) meta.appendChild(node('span', null, L.idPrefix + todo.id))
  root.appendChild(meta)

  return unmount
}
