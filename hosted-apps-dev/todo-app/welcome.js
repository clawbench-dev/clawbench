/*
 * 待办管家的欢迎页。
 *
 * 平台在「这个智能体的新会话、一条消息都没有」时把它挂进聊天区，契约和
 * 聊天卡片一样：导出 mount(root, ctx)，返回卸载函数。
 *
 * 这里做三件事：
 *   1. 说清这个管家能干什么；
 *   2. 把最近没做完的待办摆出来，点一条就把「帮我完成：…」填进聊天框；
 *   3. 给三个常用问题，点一下同样只填进聊天框，用户确认后再发。
 *
 * 注意：
 *   - 只往 root 里放节点，不碰 document.body；
 *   - 不自动聚焦任何东西（会抢聊天输入框的焦点）；
 *   - 后端读不到时不要整块报错，保留标题和快捷问题即可。
 */

const STYLE_ID = 'cb-todo-welcome-style'

const CSS = `
.cbw {
  font: inherit;
  color: var(--text-primary, #1f2328);
  display: flex;
  flex-direction: column;
  gap: 18px;
}
.cbw-head { display: flex; align-items: center; gap: 12px; }
.cbw-mark {
  width: 42px; height: 42px; flex: none;
  border-radius: 12px;
  display: grid; place-items: center;
  color: #fff;
  background: linear-gradient(160deg, var(--accent-color, #2563eb), color-mix(in oklab, var(--accent-color, #2563eb) 62%, #7c3aed));
  box-shadow: 0 4px 10px -4px color-mix(in oklab, var(--accent-color, #2563eb) 70%, transparent);
}
.cbw-title { min-width: 0; }
.cbw-title h2 { margin: 0; font-size: 17px; font-weight: 650; letter-spacing: -.01em; }
.cbw-title p { margin: 3px 0 0; font-size: 12.5px; line-height: 1.5; color: var(--text-secondary, #545c68); }

.cbw-section { display: flex; flex-direction: column; gap: 7px; }
.cbw-label { font-size: 11.5px; font-weight: 600; letter-spacing: .04em; text-transform: uppercase; color: var(--text-muted, #8b929c); }

.cbw-list { display: flex; flex-direction: column; gap: 6px; }
.cbw-row {
  display: flex; align-items: center; gap: 9px;
  width: 100%; text-align: left;
  padding: 8px 10px;
  border: 1px solid var(--border-color, #e6e8ec);
  border-radius: 9px;
  background: var(--bg-secondary, #f7f8fa);
  color: inherit; font: inherit; font-size: 13px;
  cursor: pointer;
  transition: border-color .15s ease, background .15s ease;
}
.cbw-row:hover { border-color: var(--accent-color, #2563eb); background: var(--bg-primary, #fff); }
.cbw-row:focus-visible { outline: none; box-shadow: 0 0 0 3px color-mix(in oklab, var(--accent-color, #2563eb) 18%, transparent); }
.cbw-dot { width: 7px; height: 7px; flex: none; border-radius: 50%; background: var(--warning-color, #d97706); }
.cbw-row-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cbw-row.done { cursor: default; color: var(--text-muted, #8b929c); background: transparent; }
.cbw-row.done:hover { border-color: var(--border-color, #e6e8ec); background: transparent; }
.cbw-row.done .cbw-dot { background: var(--success-color, #16a34a); }
.cbw-row.done .cbw-row-text { text-decoration: line-through; }
.cbw-empty { font-size: 13px; color: var(--text-secondary, #545c68); padding: 2px 1px 4px; }
.cbw-more { align-self: flex-start; border: none; background: none; color: var(--accent-color, #2563eb); font: inherit; font-size: 12.5px; padding: 2px 0; cursor: pointer; }

.cbw-chips { display: flex; flex-wrap: wrap; gap: 8px; }
.cbw-chip {
  border: 1px solid var(--border-color, #e6e8ec);
  background: var(--bg-primary, #fff);
  color: inherit; font: inherit; font-size: 12.5px;
  padding: 7px 11px;
  border-radius: 999px;
  cursor: pointer;
  transition: border-color .15s ease, color .15s ease;
}
.cbw-chip:hover { border-color: var(--accent-color, #2563eb); color: var(--accent-color, #2563eb); }
.cbw-chip:focus-visible { outline: none; box-shadow: 0 0 0 3px color-mix(in oklab, var(--accent-color, #2563eb) 18%, transparent); }

.cbw-foot { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding-top: 2px; border-top: 1px solid var(--border-color, #e6e8ec); }
.cbw-hint { font-size: 11.5px; color: var(--text-muted, #8b929c); }
.cbw-open {
  border: none; background: none; padding: 6px 0;
  color: var(--accent-color, #2563eb); font: inherit; font-size: 12.5px; font-weight: 600;
  cursor: pointer; white-space: nowrap;
}
.cbw-open:hover { text-decoration: underline; }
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
    ? {
        name: '待办管家',
        intro: '帮你记、查、完成待办，挑出今天最该做的那件。',
        recent: '最近待办',
        empty: '还没有待办。说说你要做什么，我来记。',
        more: '查看全部',
        ask: '试着这样问',
        chips: ['今天最该做什么？', '帮我加一条待办', '这周完成了多少？'],
        open: '打开待办',
        hint: '点一条待办或问题，会先填进输入框。',
        done: '已完成',
      }
    : {
        name: 'Todo keeper',
        intro: 'Remembers, finds and finishes your todos — and picks the one to do today.',
        recent: 'Recent todos',
        empty: 'Nothing yet. Tell me what to remember.',
        more: 'See all',
        ask: 'Try asking',
        chips: ['What should I do today?', 'Add a todo', 'How much did I finish this week?'],
        open: 'Open todos',
        hint: 'Clicking a todo or question fills the input first.',
        done: 'Done',
      }
}

export function mount(root, ctx) {
  ensureStyle()

  const L = labels(ctx.locale)
  let disposed = false
  let todos = []
  let state = 'loading' // loading | ready | error

  root.classList.add('cbw')
  root.textContent = ''

  const head = el('div', 'cbw-head')
  const mark = el('div', 'cbw-mark')
  mark.innerHTML = '<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 11l3 3L22 4"/><path d="M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11"/></svg>'
  const title = el('div', 'cbw-title')
  title.append(el('h2', null, L.name), el('p', null, L.intro))
  head.append(mark, title)

  const listSection = el('div', 'cbw-section')
  listSection.appendChild(el('div', 'cbw-label', L.recent))
  const list = el('div', 'cbw-list')
  listSection.appendChild(list)

  const askSection = el('div', 'cbw-section')
  askSection.appendChild(el('div', 'cbw-label', L.ask))
  const chips = el('div', 'cbw-chips')
  for (const text of L.chips) {
    const chip = el('button', 'cbw-chip', text)
    chip.type = 'button'
    chip.onclick = function () { ctx.host.injectChat(text) }
    chips.appendChild(chip)
  }
  askSection.appendChild(chips)

  const foot = el('div', 'cbw-foot')
  foot.appendChild(el('span', 'cbw-hint', L.hint))
  const open = el('button', 'cbw-open', L.open + ' →')
  open.type = 'button'
  open.onclick = function () { ctx.host.open({ app: ctx.app }) }
  foot.appendChild(open)

  root.append(head, listSection, askSection, foot)

  function todoRow(todo, clickable) {
    const row = el('button', 'cbw-row' + (todo.done ? ' done' : ''))
    row.type = 'button'
    row.appendChild(el('span', 'cbw-dot'))
    row.appendChild(el('span', 'cbw-row-text', todo.title || ('#' + todo.id)))
    if (clickable) {
      row.onclick = function () {
        const verb = String(ctx.locale || '').toLowerCase().indexOf('zh') === 0 ? '帮我完成：' : 'Mark this done: '
        ctx.host.injectChat(verb + (todo.title || ('#' + todo.id)))
      }
    } else {
      row.disabled = true
    }
    return row
  }

  function render() {
    if (disposed) return
    list.textContent = ''

    if (state === 'loading') {
      list.appendChild(el('div', 'cbw-empty', '…'))
      return
    }
    if (state === 'error') {
      // The backend being down is not the user's problem to read here: the
      // header and the suggested questions still work, so leave them.
      list.appendChild(el('div', 'cbw-empty', L.empty))
      return
    }
    if (!todos.length) {
      list.appendChild(el('div', 'cbw-empty', L.empty))
      return
    }

    const pending = todos.filter(function (t) { return !t.done })
    const done = todos.filter(function (t) { return t.done })
    const rows = pending.slice(0, 3).concat(done.slice(0, 1))
    for (const todo of rows) list.appendChild(todoRow(todo, !todo.done))

    if (pending.length > 3) {
      const more = el('button', 'cbw-more', L.more + ' (' + pending.length + ')')
      more.type = 'button'
      more.onclick = function () { ctx.host.open({ app: ctx.app }) }
      list.appendChild(more)
    }
  }

  async function load() {
    try {
      const res = await ctx.host.request('GET', '/api/todos')
      if (disposed) return
      todos = (res && res.todos) || []
      state = 'ready'
    } catch {
      if (disposed) return
      state = 'error'
    }
    render()
  }

  render()
  void load()

  return function unmount() {
    disposed = true
    root.textContent = ''
    root.classList.remove('cbw')
  }
}
