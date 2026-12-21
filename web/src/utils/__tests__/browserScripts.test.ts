import { describe, it, expect } from 'vitest'
import {
  REF_ATTR,
  ariaSnapshotInPage,
  buildAriaSnapshotScript,
  formatAriaSnapshot,
  snapshotInPage,
  SNAPSHOT_MAX_ELEMENTS,
  SNAPSHOT_MAX_TEXT,
  appendErrorsToSnapshot,
  buildSnapshotScript,
  clickScript,
  drainErrorsScript,
  evaluateScript,
  EVALUATE_MAX_TEXT,
  formatSnapshot,
  findScript,
  highlightScript,
  hoverScript,
  installErrorCollectorScript,
  pressScript,
  scrollScript,
  selectScript,
  typeScript,
  waitScript,
} from '@/utils/browserScripts'

/**
 * The injected scripts are strings that run INSIDE the page. These tests pin
 * what they contain and what they do, not that the page behaves — a real site
 * is the only proof of that.
 */

describe('snapshot script', () => {
  it('embeds the limits it was called with', () => {
    const src = buildSnapshotScript(SNAPSHOT_MAX_ELEMENTS, SNAPSHOT_MAX_TEXT)
    expect(src).toContain(String(SNAPSHOT_MAX_ELEMENTS))
    expect(src).toContain(String(SNAPSHOT_MAX_TEXT))
  })

  it('clears old refs before tagging new ones', () => {
    const src = buildSnapshotScript(200, 2000)
    // A ref from a previous snapshot must never survive into the next one:
    // the model would click an element that is no longer the one it read.
    expect(src).toContain('removeAttribute')
    expect(src).toContain(REF_ATTR)
  })

  it('collects the interactive elements only', () => {
    const src = buildSnapshotScript(200, 2000)
    // The script is serialized by toString(), so string literals inside it
    // come out with whatever quoting the serializer picked — assert on the
    // selector text itself, not on a quote style.
    for (const sel of ['a[href]', 'button', 'input', 'select', 'textarea', 'contenteditable=']) {
      expect(src, sel).toContain(sel)
    }
  })

  it('skips invisible elements', () => {
    const src = buildSnapshotScript(200, 2000)
    expect(src).toContain('getBoundingClientRect')
    expect(src).toContain('visibility')
    expect(src).toContain('hidden')
  })
})

describe('click script', () => {
  it('dispatches DOM events instead of using OS-level input', () => {
    const src = clickScript('r7')
    // sendInputEvent requires focus and would steal the keyboard from the user.
    expect(src).toContain('dispatchEvent')
    expect(src).not.toContain('sendInputEvent')
    expect(src).toContain('mousedown')
    expect(src).toContain('mouseup')
    expect(src).toContain('click')
  })

  it('names the ref in the error when the element is gone', () => {
    expect(clickScript('r7')).toContain('r7')
  })

  it('scrolls the element into view first', () => {
    expect(clickScript('r1')).toContain('scrollIntoView')
  })
})

describe('type script', () => {
  it('uses the native value setter so React/Vue inputs notice the change', () => {
    const src = typeScript('r2', 'hello', false)
    expect(src).toContain('getOwnPropertyDescriptor')
    expect(src).toContain('setter.set.call')
    expect(src).toContain('input')
    expect(src).toContain('change')
  })

  it('escapes the text it was given', () => {
    const src = typeScript('r2', 'a"b\nc', false)
    expect(src).toContain('a\\"b\\nc')
  })

  it('presses Enter only when asked to submit', () => {
    expect(typeScript('r2', 'x', false)).not.toContain('Enter')
    expect(typeScript('r2', 'x', true)).toContain('Enter')
  })
})

describe('press and scroll scripts', () => {
  it('press dispatches keydown and keyup on the active element', () => {
    const src = pressScript('Escape')
    expect(src).toContain('Escape')
    expect(src).toContain('keydown')
    expect(src).toContain('keyup')
  })

  it('scroll goes down by default and up when told to', () => {
    expect(scrollScript('down', '')).toContain('window.scrollBy')
    expect(scrollScript('up', '')).toContain("!== 'up'")
    expect(scrollScript('', 'r3')).toContain('scrollIntoView')
  })
})

describe('formatSnapshot', () => {
  it('prints url, title, text and one line per element', () => {
    const out = formatSnapshot({
      url: 'https://example.com/login',
      title: '登录',
      text: '请登录',
      elements: [
        { ref: 'r1', role: 'textbox', name: '账号' },
        { ref: 'r2', role: 'checkbox', name: '记住我', checked: true },
        { ref: 'r3', role: 'button', name: '登录', disabled: true },
      ],
    })
    expect(out).toContain('url: https://example.com/login')
    expect(out).toContain('title: 登录')
    expect(out).toContain('text: 请登录')
    expect(out).toContain('r1')
    expect(out).toContain('textbox')
    expect(out).toContain('checked')
    expect(out).toContain('disabled')
  })

  it('prints a value when the field has one', () => {
    const out = formatSnapshot({
      url: 'https://x.test',
      title: 't',
      text: '',
      elements: [{ ref: 'r1', role: 'textbox', name: '账号', value: 'alice' }],
    })
    expect(out).toContain('value="alice"')
  })

  it('omits the element list when the page has none', () => {
    const out = formatSnapshot({ url: 'https://x.test', title: '', text: 'hi', elements: [] })
    expect(out).not.toContain('elements:')
  })
})


describe('highlight script', () => {
  it('draws a pointer-events-free box that removes itself', () => {
    const src = highlightScript('r3')
    expect(src).toContain('r3')
    // A highlight that eats clicks would break the very click it advertises.
    expect(src).toContain('pointer-events: none')
    expect(src).toContain('remove()')
    // It must not touch the element's own style: the page's stylesheet would
    // fight it and the leftover outline would stay after the animation.
    expect(src).not.toContain('el.style')
  })

  it('uses a fixed overlay rather than mutating the element', () => {
    expect(highlightScript('r1')).toContain('position: fixed')
  })
})

describe('error collector', () => {
  it('is idempotent through a window flag', () => {
    const src = installErrorCollectorScript()
    expect(src).toContain('__clawbenchErrors')
    expect(src).toContain('already: true')
  })

  it('listens to both error and unhandledrejection', () => {
    const src = installErrorCollectorScript()
    expect(src).toContain("addEventListener('error'")
    expect(src).toContain("addEventListener('unhandledrejection'")
  })

  it('caps how many it keeps', () => {
    expect(installErrorCollectorScript()).toContain('list.length > 10')
  })

  it('drains the list so the same errors do not repeat in every snapshot', () => {
    const src = drainErrorsScript()
    expect(src).toContain('list.length = 0')
    expect(src).toContain('errors')
  })

  it('appends errors to the snapshot text and leaves it alone when empty', () => {
    expect(appendErrorsToSnapshot('url: x', [])).toBe('url: x')
    const withErr = appendErrorsToSnapshot('url: x', ['TypeError: boom'])
    expect(withErr).toContain('url: x')
    expect(withErr).toContain('page_errors:')
    expect(withErr).toContain('TypeError: boom')
  })
})


/**
 * 安卓与回退路径用的四个脚本（桌面端走协议层的版本，在 browserDriver.ts）。
 * 这些只钉「生成的脚本里有该有的东西」——真跑在页面上是 E2E 的事。
 */
describe('hover script', () => {
  it('dispatches the hover events, not a click', () => {
    const src = hoverScript('r3')
    expect(src).toContain('mouseover')
    expect(src).toContain('mouseenter')
    expect(src).toContain('mousemove')
    expect(src).not.toContain("'click'")
    expect(src).toContain(REF_ATTR)
  })
})

describe('select script', () => {
  it('matches by value then by visible text, and refuses a non-select', () => {
    const src = selectScript('r4', ['北京'])
    expect(src).toContain('北京')
    expect(src).toContain('o.value === s')
    expect(src).toContain('textContent')
    expect(src).toContain('不是下拉框')
  })

  it('fires input and change so a framework-controlled select updates', () => {
    const src = selectScript('r4', ['x'])
    expect(src).toContain("new Event('input'")
    expect(src).toContain("new Event('change'")
    // and REFUSES instead of silently doing nothing when the option is missing
    expect(src).toContain('没有这一项')
  })
})

describe('find script', () => {
  it('matches on the visible name and stamps a ref on a single hit', () => {
    const src = findScript('提交')
    expect(src).toContain('提交')
    expect(src).toContain('aria-label')
    expect(src).toContain(REF_ATTR)
  })

  it('fails on several matches and lists them instead of picking one', () => {
    const src = findScript('提交')
    expect(src).toContain('请说得更具体')
    expect(src).toContain('找到')
  })
})

describe('wait script', () => {
  it('polls for text to appear', () => {
    const src = waitScript({ mode: 'text', text: '成功', selector: '', seconds: 0 })
    expect(src).toContain('成功')
    expect(src).toContain('innerText')
    expect(src).toContain('setTimeout')
  })

  it('waits for text to disappear', () => {
    const src = waitScript({ mode: 'textGone', text: '加载中', selector: '', seconds: 0 })
    expect(src).toContain('< 0')
    expect(src).toContain('加载中')
  })

  it('waits for a selector to appear', () => {
    const src = waitScript({ mode: 'selector', text: '', selector: '#done', seconds: 0 })
    expect(src).toContain('querySelector')
    expect(src).toContain('#done')
  })

  it('time mode is a plain sleep, capped', () => {
    const src = waitScript({ mode: 'time', text: '', selector: '', seconds: 2 })
    expect(src).toContain('2000')
    expect(src).toContain('setTimeout')
    const capped = waitScript({ mode: 'time', text: '', selector: '', seconds: 999 })
    expect(capped).toContain('30000')
  })

  it('says what it was waiting for when it gives up', () => {
    const src = waitScript({ mode: 'text', text: '结果', selector: '', seconds: 0 })
    expect(src).toContain('还没等到')
    expect(src).toContain('结果')
  })
})

/**
 * 真跑一遍页面内函数：把 buildSnapshotScript 的产物在 jsdom 里 eval，
 * 钉住「快照里到底有什么」——只断言字符串包含哪些片段无法发现
 * 「角色判错 / 不可见元素没跳过 / 值被截断」这类真问题。
 */
describe('snapshot script actually runs in a page', () => {
  type Snap = {
    url: string
    title: string
    text: string
    elements: Array<{
      ref: string
      role: string
      name: string
      value?: string
      checked?: boolean
      disabled?: boolean
    }>
  }

  // jsdom 里每个元素的 getBoundingClientRect 都是 0×0，而快照会跳过不可见元素
  // （真实浏览器里那是「看不见的按钮点不动」）。所以先给可见元素补上尺寸，
  // 需要「不可见」的用例再单独把它清零。
  function giveBoxes(selector = '*'): void {
    document.querySelectorAll(selector).forEach((el) => {
      el.getBoundingClientRect = () =>
        ({
          width: 100,
          height: 20,
          top: 0,
          left: 0,
          right: 100,
          bottom: 20,
          x: 0,
          y: 0,
          toJSON: () => ({}),
        }) as DOMRect
    })
  }

  function runSnapshot(maxElements = 200, maxText = 2000): Snap {
    giveBoxes()
    return snapshotInPage(maxElements, maxText)
  }

  it('tags each interactive element with a positional ref and clears old ones', () => {
    document.body.innerHTML = `
      <button id="b1">提交</button>
      <a href="/x">链接</a>
      <span data-clawbench-ref="r99">旧标记</span>
    `
    giveBoxes()
    const snap = snapshotInPage(200, 2000)
    const refs = snap.elements.map((e) => e.ref)
    expect(refs).toEqual(['r1', 'r2'])
    expect(document.querySelector('[data-clawbench-ref="r99"]')).toBeNull()
    expect(document.getElementById('b1')!.getAttribute('data-clawbench-ref')).toBe('r1')
  })

  it('derives roles from the tag and input type', () => {
    document.body.innerHTML = `
      <a href="/a">link</a>
      <button>btn</button>
      <input type="text" value="v">
      <input type="checkbox" checked>
      <input type="submit" value="go">
      <select><option>a</option></select>
      <textarea>hi</textarea>
      <div role="combobox">cb</div>
      <div role="textbox">tb</div>
    `
    giveBoxes()
    const snap = snapshotInPage(200, 2000)
    const roles = snap.elements.map((e) => e.role)
    expect(roles).toEqual(['link', 'button', 'textbox', 'checkbox', 'button', 'select', 'textbox', 'combobox', 'textbox'])
  })

  it('records values, checked and disabled for form controls', () => {
    document.body.innerHTML = `
      <input type="text" value="hello">
      <input type="checkbox" checked>
      <input type="radio" disabled>
      <select><option>a</option></select>
    `
    giveBoxes()
    const snap = snapshotInPage(200, 2000)
    expect(snap.elements[0].value).toBe('hello')
    expect(snap.elements[1].checked).toBe(true)
    expect(snap.elements[2].disabled).toBe(true)
  })

  it('skips invisible elements (zero box or hidden style)', () => {
    document.body.innerHTML = `
      <button style="display:none">hidden</button>
      <button style="visibility:hidden">invisible</button>
      <button>可见</button>
    `
    giveBoxes()
    // 第一个按钮尺寸为 0（真的没占地方）。
    document.querySelectorAll('button')[0].getBoundingClientRect = () =>
      ({ width: 0, height: 0, top: 0, left: 0, right: 0, bottom: 0, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    const snap = snapshotInPage(200, 2000)
    expect(snap.elements.map((e) => e.name)).toEqual(['可见'])
  })

  it('respects the element cap', () => {
    document.body.innerHTML = Array.from({ length: 10 }, (_, i) => `<button>b${i}</button>`).join('')
    giveBoxes()
    const snap = snapshotInPage(3, 2000)
    expect(snap.elements).toHaveLength(3)
  })

  it('caps the visible text length', () => {
    // jsdom 没有 innerText（undefined），快照读的是它；在 body 上补一个，
    // 让「截断到 maxText」这条规则真的被测到。
    document.body.innerHTML = '<p>' + 'x'.repeat(500) + '</p>'
    Object.defineProperty(document.body, 'innerText', {
      value: 'x'.repeat(500),
      configurable: true,
    })
    giveBoxes()
    const snap = snapshotInPage(200, 50)
    expect(snap.text).toHaveLength(50)
  })

  it('falls back to aria-label / placeholder for the name', () => {
    document.body.innerHTML = `
      <input aria-label="搜索框">
      <input placeholder="请输入">
    `
    giveBoxes()
    const snap = snapshotInPage(200, 2000)
    expect(snap.elements[0].name).toBe('搜索框')
    expect(snap.elements[1].name).toBe('请输入')
  })

  it('reports url and title from the page', () => {
    document.body.innerHTML = '<button>ok</button>'
    giveBoxes()
    const snap = snapshotInPage(200, 2000)
    expect(snap.url).toBe(location.href)
    expect(snap.title).toBe(document.title)
  })

  // 空页面也要能跑（body 可能为空），不能抛异常。
  it('handles an empty body', () => {
    document.body.innerHTML = ''
    Object.defineProperty(document.body, 'innerText', { value: '', configurable: true })
    giveBoxes()
    const snap = snapshotInPage(200, 2000)
    expect(snap.elements).toEqual([])
    expect(snap.text).toBe('')
  })
})

/**
 * 无障碍树快照（桌面端）。
 *
 * 与上面那份老快照的关键差别都钉在这里：元素不再靠白名单、带层级、带状态、
 * 不按屏幕过滤。这些是这次换快照的全部理由，一条条写死。
 */
describe('aria snapshot (desktop)', () => {
  function giveBoxes(selector = '*'): void {
    document.querySelectorAll(selector).forEach((el) => {
      el.getBoundingClientRect = () =>
        ({
          width: 100,
          height: 20,
          top: 0,
          left: 0,
          right: 100,
          bottom: 20,
          x: 0,
          y: 0,
          toJSON: () => ({}),
        }) as DOMRect
    })
  }

  function snap(maxElements = 200, maxText = 2000) {
    giveBoxes()
    return ariaSnapshotInPage(maxElements, maxText)
  }

  it('embeds the limits in the script it builds', () => {
    const src = buildAriaSnapshotScript(SNAPSHOT_MAX_ELEMENTS, SNAPSHOT_MAX_TEXT)
    expect(src).toContain(String(SNAPSHOT_MAX_ELEMENTS))
    expect(src).toContain(String(SNAPSHOT_MAX_TEXT))
  })

  it('prints url and title above the tree', () => {
    document.body.innerHTML = '<button>ok</button>'
    const out = formatAriaSnapshot({ url: 'https://x.test/p', title: '页面', tree: '- button "ok" [ref=r1]' })
    expect(out).toContain('url: https://x.test/p')
    expect(out).toContain('title: 页面')
    expect(out).toContain('- button "ok" [ref=r1]')
  })

  it('leaves the title out when the page has none', () => {
    const out = formatAriaSnapshot({ url: 'https://x.test', title: '', tree: '' })
    expect(out).toBe('url: https://x.test')
  })

  it('sees elements the old selector whitelist missed (role=tab)', () => {
    // 老快照只认 10 类选择器，div role=tab 进不去——实测那三个标签页在旧快照
    // 里一个都没有，模型根本不知道有它们。
    document.body.innerHTML = `
      <div role="tablist" aria-label="订单状态">
        <div role="tab" aria-selected="true">全部</div>
        <div role="tab">待发货</div>
      </div>
    `
    const { tree } = snap()
    expect(tree).toContain('tablist "订单状态"')
    expect(tree).toContain('tab "全部" [selected]')
    expect(tree).toContain('tab "待发货"')
  })

  it('keeps the hierarchy so a button can be told apart by its row', () => {
    // 平铺清单里两个「查看」按钮长得一模一样；有了层级才看得出谁属于哪一行。
    document.body.innerHTML = `
      <table>
        <tr><td>A-1001</td><td><button>查看</button></td></tr>
        <tr><td>A-1002</td><td><button>查看</button></td></tr>
      </table>
    `
    const { tree } = snap()
    expect(tree).toContain('row "A-1001 查看"')
    expect(tree).toContain('row "A-1002 查看"')
    // 缩进表示层级：按钮在 cell 里面，比 row 更深。
    const rowLine = tree.split('\n').find((l) => l.includes('row "A-1001 查看"'))!
    const btnLine = tree.split('\n').find((l) => l.includes('button "查看"'))!
    expect(btnLine.indexOf('- ')).toBeGreaterThan(rowLine.indexOf('- '))
  })

  it('reports state the old snapshot had no way to express', () => {
    document.body.innerHTML = `
      <h2>标题</h2>
      <div role="tab" aria-selected="true">当前</div>
      <div role="tab" aria-selected="false">别的</div>
      <button aria-expanded="true">展开的</button>
      <button disabled>禁用的</button>
    `
    const { tree } = snap()
    expect(tree).toContain('heading "标题" [level=2]')
    expect(tree).toContain('[selected]')
    expect(tree).toContain('[expanded]')
    expect(tree).toContain('[disabled]')
  })

  it('prints the link target', () => {
    document.body.innerHTML = '<a href="/docs">文档</a>'
    expect(snap().tree).toContain('/url: /docs')
  })

  it('prints the placeholder separately from the name', () => {
    document.body.innerHTML = '<input placeholder="输入订单号">'
    const { tree } = snap()
    expect(tree).toContain('/placeholder: 输入订单号')
  })

  it('computes the name from a <label> like a screen reader does', () => {
    // 老快照只会取 aria-label / textContent / placeholder，所以
    // `<label><input type=checkbox> 只看未付款</label>` 的名字是空的。
    document.body.innerHTML = `
      <label for="kw">关键词</label><input id="kw">
      <label><input type="checkbox"> 只看未付款</label>
    `
    const { tree } = snap()
    expect(tree).toContain('textbox "关键词"')
    expect(tree).toContain('checkbox "只看未付款"')
  })

  it('ignores aria-hidden subtrees entirely', () => {
    // 有意与 Playwright 不同：它的 ai 模式会把「看得见但 aria-hidden」的元素
    // 也列出来，于是装饰用的假按钮也在树里——对模型那是点错的来源。
    document.body.innerHTML = `
      <div aria-hidden="true"><button>装饰用的假按钮</button></div>
      <button>真的按钮</button>
    `
    const { tree } = snap()
    expect(tree).not.toContain('装饰用的假按钮')
    expect(tree).toContain('真的按钮')
  })

  it('skips display:none and visibility:hidden', () => {
    document.body.innerHTML = `
      <button style="display:none">看不见</button>
      <button style="visibility:hidden">也看不见</button>
      <button>看得见</button>
    `
    const { tree } = snap()
    expect(tree).not.toContain('看不见')
    expect(tree).toContain('看得见')
  })

  it('does NOT filter by viewport — off-screen elements are listed', () => {
    // 老快照按「有没有占地方」过滤，屏幕外的按钮因此不在快照里，模型只能靠
    // 滚动去找。这里按「读屏软件会不会忽略」判断，整页一次给全。
    document.body.innerHTML = '<button>屏幕外的</button>'
    giveBoxes()
    document.querySelector('button')!.getBoundingClientRect = () =>
      ({ width: 100, height: 20, top: 5000, left: 0, right: 100, bottom: 5020, x: 0, y: 5000, toJSON: () => ({}) }) as DOMRect
    const { tree } = ariaSnapshotInPage(200, 2000)
    expect(tree).toContain('屏幕外的')
  })

  it('gives refs only to things the model can act on', () => {
    document.body.innerHTML = `
      <h1>标题</h1>
      <button>按钮</button>
      <p>正文</p>
    `
    const { tree, refCount } = snap()
    expect(refCount).toBe(1)
    const buttonLine = tree.split('\n').find((l) => l.includes('button'))!
    expect(buttonLine).toContain('[ref=r1]')
    // 标题与正文不该拿到编号：模型对它们「做不了什么」。
    expect(tree.split('\n').find((l) => l.includes('heading'))!).not.toContain('[ref=')
  })

  it('tags elements with the same attribute the click/type scripts look up', () => {
    // 编号机制没变：动作脚本认的还是 data-clawbench-ref 里那个值。
    document.body.innerHTML = '<button>点我</button>'
    snap()
    expect(document.querySelector('button')!.getAttribute(REF_ATTR)).toBe('r1')
  })

  it('clears the previous snapshot\'s refs before tagging', () => {
    document.body.innerHTML = '<span data-clawbench-ref="r99">旧标记</span><button>b</button>'
    snap()
    expect(document.querySelector('[data-clawbench-ref="r99"]')).toBeNull()
  })

  it('does not repeat the text a node is already named after', () => {
    // 名字就是从这段文字推出来的，再列一遍纯属浪费上下文。
    document.body.innerHTML = '<button>提交</button>'
    const { tree } = snap()
    expect(tree).toContain('button "提交"')
    expect(tree).not.toContain('- text: 提交')
  })

  it('merges a run of text into one line', () => {
    // `共 <b>2</b> 条订单。` 是一句话，不该被拆成三行。
    document.body.innerHTML = '<p>共 <b>2</b> 条订单。</p>'
    const { tree } = snap()
    expect(tree).toContain('- text: 共 2 条订单。')
  })

  it('keeps a landmark node\'s name from aria-label only, never from its content', () => {
    // 上一版最难看的地方：<main> 把整棵子树的文字都塞进自己的名字里。
    // 读屏软件不这么念——地标节点的名字只能来自 aria-label。
    document.body.innerHTML = `
      <main>
        <h1>订单列表</h1>
        <button>查询</button>
      </main>
    `
    const { tree } = snap()
    const mainLine = tree.split('\n').find((l) => l.trim().startsWith('- main'))!
    expect(mainLine).not.toContain('订单列表')
    expect(tree).toContain('heading "订单列表"')
  })

  it('joins block children with spaces in a name (row cells do not run together)', () => {
    document.body.innerHTML = '<table><tr><td>A-1001</td><td>¥99.00</td></tr></table>'
    const { tree } = snap()
    expect(tree).toContain('row "A-1001 ¥99.00"')
  })

  it('respects the element cap', () => {
    document.body.innerHTML = Array.from({ length: 10 }, (_, i) => `<button>b${i}</button>`).join('')
    const { refCount } = snap(3, 2000)
    expect(refCount).toBeLessThanOrEqual(3)
  })

  it('caps the text it prints', () => {
    document.body.innerHTML = '<p>' + 'x'.repeat(500) + '</p>'
    const { tree } = snap(200, 50)
    expect(tree.length).toBeLessThan(200)
  })

  it('handles an empty body without throwing', () => {
    document.body.innerHTML = ''
    giveBoxes()
    const out = ariaSnapshotInPage(200, 2000)
    expect(out.tree).toBe('')
    expect(out.refCount).toBe(0)
  })
})

/**
 * Review 抓出来的十个问题，逐条钉住。
 *
 * 上面那组测试全绿而这些问题还在，是因为它们一条都没测到——「勾选状态」
 * 「元素配额」「contenteditable」这些分支从没被断言过。
 */
describe('aria snapshot — review 抓出来的坑', () => {
  function giveBoxes(selector = '*'): void {
    document.querySelectorAll(selector).forEach((el) => {
      el.getBoundingClientRect = () =>
        ({
          width: 100, height: 20, top: 0, left: 0, right: 100, bottom: 20,
          x: 0, y: 0, toJSON: () => ({}),
        }) as DOMRect
    })
  }
  function snap(maxElements = 200, maxText = 2000) {
    giveBoxes()
    return ariaSnapshotInPage(maxElements, maxText)
  }

  it('keeps the checked state of a native checkbox and radio', () => {
    // B1：`[checked]` 的另一个来源只有 aria-checked，而原生 input 走的是
    // .checked 属性 —— 之前显式排除了 checkbox/radio，勾上的框输出成没勾。
    document.body.innerHTML = `
      <label><input type="checkbox" checked> 同意</label>
      <input type="checkbox">
      <input type="radio" checked>
    `
    const { tree } = snap()
    expect(tree).toContain('checkbox "同意" [checked]')
    expect(tree).toContain('checkbox [ref=')
    expect(tree).toContain('radio [checked]')
  })

  it('does not let body text eat the whole element quota', () => {
    // B2：nodeCount 曾对每个有角色的节点 +1，200 个 <p> 就把配额吃光，
    // 底部那个按钮拿不到编号、模型点不到任何东西。
    document.body.innerHTML = Array.from({ length: 200 }, (_, i) => `<p>段落${i}</p>`).join('') +
      '<button>下一页</button>'
    const { tree, refCount } = snap()
    expect(refCount).toBeGreaterThan(0)
    expect(tree).toContain('下一页')
    expect(tree).toMatch(/\[ref=r\d+\]/)
  })

  it('survives an id containing a newline (no selector syntax error)', () => {
    // M1：以前拼 `label[for="a\nb"]` 是非法选择器，querySelector 直接抛错，
    // 整张快照失败、模型等到 30 秒超时。
    document.body.innerHTML = '<input id="a\nb"><button>ok</button>'
    expect(() => snap()).not.toThrow()
    expect(snap().tree).toContain('ok')
  })

  it('treats contenteditable as a textbox', () => {
    // M2：富文本编辑器没有 role 也没有标签可推，之前被当透明容器穿过去。
    document.body.innerHTML = '<div contenteditable="true" aria-label="评论框">写点什么</div>'
    const { tree, refCount } = snap()
    expect(tree).toContain('textbox "评论框"')
    expect(refCount).toBe(1)
  })

  it('uses the value of a submit button as its name', () => {
    // M3：`<input type=submit value="提交">` 之前是个无名 button。
    document.body.innerHTML = '<input type="submit" value="提交"><input type="button" value="取消">'
    const { tree } = snap()
    expect(tree).toContain('button "提交"')
    expect(tree).toContain('button "取消"')
  })

  it('caps an over-long aria-label instead of dumping the whole thing', () => {
    // M4：名字完全不受 maxText 管 —— 200 个 1000 字的 aria-label 曾输出 20 万字符。
    document.body.innerHTML = Array.from({ length: 200 }, (_, i) =>
      `<button aria-label="${'字'.repeat(1000)}">b${i}</button>`).join('')
    const { tree } = snap()
    expect(tree.length).toBeLessThan(30000)
  })

  it('does not spend the text budget twice on a node whose name IS its text', () => {
    // M5：名字被截到 120 字后，`onlyText` 与它「不相等」被当成新信息再扣一次，
    // 结果 h2 把 300 字的预算吃光、后面整段正文消失。
    document.body.innerHTML = `<h2>${'甲'.repeat(200)}</h2><p>${'乙'.repeat(50)}</p>`
    const { tree } = snap(200, 300)
    expect(tree).toContain('乙')
  })

  it('does not give refs to body nodes just because a container sets cursor:pointer', () => {
    // M6a：cursor 是继承属性，容器一设，里面每个 <p>/<h2>/<li> 都中招。
    document.body.innerHTML = '<div style="cursor:pointer"><p>段落</p><h2>标题</h2><ul><li>项</li></ul></div>'
    const { tree, refCount } = snap()
    expect(refCount).toBe(0)
    expect(tree).not.toContain('[ref=')
  })

  it('keeps a role-less clickable div as a control with a ref', () => {
    // M6b：`<div onclick=...>` 自己就是控件，之前被当透明容器穿过去、拿不到编号。
    document.body.innerHTML = '<div style="cursor:pointer">点我这一行</div><div tabindex="0">可聚焦 div</div>'
    const { tree, refCount } = snap()
    expect(refCount).toBe(2)
    expect(tree).toContain('[ref=r1]')
    expect(tree).toContain('[ref=r2]')
  })

  it('does not leak hidden descendants into a name', () => {
    // M8：`child.textContent` 会把 display:none / aria-hidden 的后代文字
    // 也拼进名字（实测一个按钮能把隐藏菜单的几千字全带出来）。
    document.body.innerHTML = `
      <button>提交<span style="display:block"><span style="display:none">隐藏</span>确认</span></button>
    `
    const { tree } = snap()
    expect(tree).toContain('button "提交 确认"')
    expect(tree).not.toContain('隐藏')
  })

  it('prints [selected] only once on an option', () => {
    // m1：aria-selected 与 .selected 同时为真时曾打两遍。
    document.body.innerHTML = '<select><option selected aria-selected="true">选项</option></select>'
    expect(snap().tree).toContain('option "选项" [selected]')
    expect(snap().tree).not.toContain('[selected] [selected]')
  })

  it('does not walk a deep subtree twice (no quadratic getComputedStyle)', () => {
    // M7：以前 gatherPlainText 递归扫一遍、返回 null 后 visit 再扫一遍，
    // getComputedStyle 调用数是 0.5n²（实测 800 层 32 万次、287ms）。
    //
    // 数调用次数而不是卡耗时：jsdom 的 getComputedStyle 比真实浏览器慢好几倍，
    // 用毫秒断言会脆皮（同一段代码在 Chromium 里 41ms、在 jsdom 里 2 秒）。
    //
    // 深度取 150（在 MAX_DEPTH 200 之内）：取 800 的话递归会先被深度上限截住，
    // 调用次数天然很小、平方级的 bug 也测不出来（那条断言会变成假绿）。
    const depth = 150
    document.body.innerHTML = '<div>'.repeat(depth) + '<button>deep</button>' + '</div>'.repeat(depth)
    let calls = 0
    const real = window.getComputedStyle
    window.getComputedStyle = ((...args: Parameters<typeof real>) => {
      calls += 1
      return real.apply(window, args)
    }) as typeof real
    try {
      snap()
    } finally {
      window.getComputedStyle = real
    }
    // 线性量级：每个节点几倍于 1 次的常数开销（实测 ~2.1×）。平方级会到 1 万次以上。
    expect(calls).toBeLessThan(depth * 8)
    // 还要确认这一页真的被遍历了（而不是又被什么上限提前截住）
    expect(calls).toBeGreaterThan(depth)
  })

  it('says so when the snapshot was cut short', () => {
    // m5：截断曾是静默的，模型不知道后面还有东西。
    document.body.innerHTML = Array.from({ length: 400 }, (_, i) => `<p>段落${i}</p>`).join('')
    const { tree } = snap(3, 2000)
    expect(tree).toContain('快照已截断')
  })

  it('reads a name from aria-labelledby', () => {
    // m4：这个分支之前一条测试都没有。
    document.body.innerHTML = '<span id="t">删除订单</span><button aria-labelledby="t">×</button>'
    expect(snap().tree).toContain('button "删除订单"')
  })

  it('uses the alt text of an image as its name', () => {
    document.body.innerHTML = '<img alt="公司标志" src="x.png">'
    expect(snap().tree).toContain('img "公司标志"')
  })

  it('prints the value of a filled input', () => {
    document.body.innerHTML = '<input value="hello">'
    expect(snap().tree).toContain('value="hello"')
  })

  it('treats a multi-select as a listbox', () => {
    document.body.innerHTML = '<select multiple><option>a</option></select>'
    expect(snap().tree).toContain('listbox')
  })
})

/**
 * 第三轮 review 抓出来的回归（都是前两轮修的东西互相打架打出来的）。
 *
 * 每条都在真实 Chromium 里复现过：一个富文本编辑器 200 个 span 变成 200 个
 * textbox、列表页 50 行 span 把 200 个编号吃光、201 字的标题又把预算吃光……
 */
describe('aria snapshot — 第三轮 review 的回归', () => {
  function giveBoxes(selector = '*'): void {
    document.querySelectorAll(selector).forEach((el) => {
      el.getBoundingClientRect = () =>
        ({
          width: 100, height: 20, top: 0, left: 0, right: 100, bottom: 20,
          x: 0, y: 0, toJSON: () => ({}),
        }) as DOMRect
    })
  }
  function snap(maxElements = 200, maxText = 2000) {
    giveBoxes()
    return ariaSnapshotInPage(maxElements, maxText)
  }

  it('gives a textbox ref to the editor itself, not to every descendant', () => {
    // 真浏览器里 `isContentEditable` 对**每个后代**都是 true：一个编辑器里
    // 200 个 span 会变成 200 个 textbox，把编号吃光、页面上真按钮点不到。
    //
    // jsdom 没有 `isContentEditable` 这个属性（undefined），所以那条路在单测
    // 里根本走不到——不把它模拟出来，这条断言是假绿（删掉修复也照样通过）。
    document.body.innerHTML = `
      <div contenteditable="true" aria-label="正文">${'<span>词</span>'.repeat(200)}</div>
      <button>保存</button>
    `
    // 模拟真浏览器：可编辑容器本身与它的每个后代都是 isContentEditable=true。
    const host = document.querySelector('div[contenteditable]') as HTMLElement
    Object.defineProperty(host, 'isContentEditable', { value: true, configurable: true })
    host.querySelectorAll('*').forEach((el) => {
      Object.defineProperty(el, 'isContentEditable', { value: true, configurable: true })
    })

    const { tree, refCount } = snap()
    expect(refCount).toBeLessThan(20)
    expect(tree).toContain('textbox "正文"')
    expect(tree).toContain('保存')
  })

  it('does not treat contenteditable="inherit" / "yes" as editable', () => {
    // 浏览器里这两个值都不可编辑（isContentEditable === false）。
    document.body.innerHTML = '<div contenteditable="inherit">a</div><div contenteditable="yes">b</div>'
    expect(snap().tree).not.toContain('textbox')
  })

  it('gives one ref to a clickable row, not one per span inside it', () => {
    // 列表页最常见的写法：`<div style="cursor:pointer"><span>A</span><span>¥</span>
    // <span>查看</span></div>`。cursor 是继承属性，每个 span 都会中招——
    // 实测 50 行就把 200 个编号吃光，底部「加载更多」按钮拿不到编号。
    document.body.innerHTML =
      Array.from({ length: 50 }, (_, i) =>
        `<div style="cursor:pointer"><span>A${i}</span><span>¥</span><span>查看</span><span>编辑</span></div>`).join('') +
      '<button>加载更多</button>'
    const { tree, refCount } = snap()
    expect(refCount).toBeLessThan(60)
    expect(tree).toContain('加载更多')
  })

  it('still withholds a ref from a cursor:pointer CONTAINER wrapping role children', () => {
    // `<div style="cursor:pointer"><p>段落</p></div>` 是容器不是控件。
    // （这条是上一轮 M6a 的守卫，第三轮差点被 cursor 祖先判断覆盖掉。）
    document.body.innerHTML = '<div style="cursor:pointer"><p>段落</p></div>'
    const { tree, refCount } = snap()
    expect(refCount).toBe(0)
    expect(tree).not.toContain('[ref=')
  })

  it('dedupes text against a name longer than 200 chars too', () => {
    // 201 字的标题：`parentName.length > 200` 那条长度短路曾把去重整个废掉，
    // 标题 120 字 + 正文 200 字 = 320 字，把 300 字预算吃光、后面的段落消失。
    // （200 字的标题正好是对的，卡在阈值下沿一个字。）
    document.body.innerHTML = `<h2>${'甲'.repeat(201)}</h2><p>${'乙'.repeat(50)}</p>`
    expect(snap(200, 300).tree).toContain('乙')
  })

  it('does not spend text budget on a node that got dropped for quota', () => {
    // 先扣 120 字名字预算、再发现「拿不到编号、整行不输出」= 白扣。
    // 5 个长 aria-label 按钮就能把后面整段正文的预算吃光。
    document.body.innerHTML =
      Array.from({ length: 5 }, () => `<button aria-label="${'字'.repeat(120)}">b</button>`).join('') +
      `<p>${'丙'.repeat(60)}</p>`
    expect(snap(2, 250).tree).toContain('丙')
  })

  it('keeps the aria-label of a clickable div (not just "generic")', () => {
    // `keepAsControl` 那一支曾把元素自己的名字整个跳过。
    document.body.innerHTML = '<div style="cursor:pointer" aria-label="点我打开详情">内容</div>'
    const { tree } = snap()
    expect(tree).toContain('generic "点我打开详情"')
  })

  it('reaches the button below a 200-row table', () => {
    // `nodeBudget` 按节点数算时，200 行表格（每行 tr+3×td = 4 个）正好 800
    // 把预算吃光，表格下面那个按钮连编号带名字一起消失。
    document.body.innerHTML =
      `<table>${Array.from({ length: 200 }, (_, i) => `<tr><td>A${i}</td><td>¥${i}</td><td>看</td></tr>`).join('')}</table>` +
      '<button>翻到下一页</button>'
    const { tree, refCount } = snap()
    expect(refCount).toBe(1)
    expect(tree).toContain('[ref=r1]')
    // 文本预算在 200 行之后就没了，所以至少要说清「截断了」。
    expect(tree).toContain('快照已截断')
  })

  it('says the snapshot was cut short when the text budget runs out', () => {
    // 截断曾是静默的：75 行表格就有 13 行没有名字，模型还以为页面本来就这样。
    document.body.innerHTML =
      `<table>${Array.from({ length: 75 }, (_, i) => `<tr><td>很长的单元格文字${i}</td><td>¥${i}</td><td>查看</td></tr>`).join('')}</table>`
    const { tree } = snap(200, 300)
    expect(tree).toContain('快照已截断')
  })

  it('stops descending a chain of role-less containers', () => {
    // 透明容器把 depth 原样传下去的话 `depth > MAX_DEPTH` 永远碰不到 ——
    // 1800 层 `<div>` 链会一路递归到栈溢出（实测 20 秒后整页崩溃）。
    const depth = 1800
    document.body.innerHTML = '<div>'.repeat(depth) + '<button>deep</button>' + '</div>'.repeat(depth)
    expect(() => snap()).not.toThrow()
  })

  it('does not blow the stack on deeply nested inline elements inside a button', () => {
    // `nameFromContent` 的 depth 参数曾是死代码（每次都从 0 重新数），
    // 2500 层 span 的按钮名字会把调用栈撑爆、整张快照抛错。
    document.body.innerHTML = '<button>' + '<span>'.repeat(2500) + 'x' + '</span>'.repeat(2500) + '</button>'
    expect(() => snap()).not.toThrow()
  })
})

/**
 * browser_evaluate 的页面内执行器：真跑一遍，钉住「模型拿到的到底是什么」。
 *
 * 这些断言全是实测过的坑：DOM 节点 JSON 化是 `{}`、循环引用会让
 * JSON.stringify 抛、一句 `innerText` 能把整轮上下文撑爆、`eval` 在带 CSP 的
 * 站点上根本跑不起来。
 */
describe('evaluate script actually runs in a page', () => {
  type Outcome = { ok: boolean; text: string; error: string }

  /** 把生成的脚本在 jsdom 里跑一遍（桌面端的 awaitPromise 版是 async 的）。 */
  async function run(code: string, ref = '', awaitPromise = false): Promise<Outcome> {
    // eslint-disable-next-line no-new-func
    const fn = new Function(`return ${evaluateScript(code, ref, { awaitPromise })}`) as () => Outcome | Promise<Outcome>
    return await fn()
  }

  it('returns a plain value and a string without added quotes', async () => {
    expect(await run('() => 42')).toMatchObject({ ok: true, text: '42' })
    document.title = '标题'
    expect(await run('() => document.title')).toMatchObject({ ok: true, text: '标题' })
  })

  it('JSON-encodes objects and says so when nothing was returned', async () => {
    expect((await run('() => ({ a: 1 })')).text).toBe('{"a":1}')
    expect((await run('() => undefined')).text).toContain('没有 return')
  })

  it('handles a bare expression as well as a function', async () => {
    expect(await run('1 + 1')).toMatchObject({ ok: true, text: '2' })
  })

  it('describes a DOM node instead of returning {}', async () => {
    document.body.innerHTML = '<button>提交订单</button>'
    const out = await run('() => document.querySelector("button")')
    expect(out.ok).toBe(true)
    expect(out.text).toContain('<button>')
    expect(out.text).toContain('提交订单')
    expect(out.text).not.toBe('{}')
  })

  it('hands the element with the given ref to the function', async () => {
    document.body.innerHTML = '<button data-clawbench-ref="r7">去结算</button>'
    const out = await run('(el) => el.textContent', 'r7')
    expect(out).toMatchObject({ ok: true, text: '去结算' })
  })

  it('a missing ref is a failure that tells the model to take a new snapshot', async () => {
    document.body.innerHTML = ''
    const out = await run('(el) => el.textContent', 'r9')
    expect(out.ok).toBe(false)
    expect(out.error).toContain('找不到元素')
    expect(out.error).toContain('重新取快照')
  })

  it('a function that wants an element but got no ref says so instead of throwing', async () => {
    // 不给 ref 时 __fn() 收到 undefined，模型看到的会是一句
    // 「Cannot read properties of undefined」——与真正的原因无关。
    const out = await run('(el) => el.textContent')
    expect(out.ok).toBe(false)
    expect(out.error).toContain('没传 ref')
  })

  it('a zero-argument function is still called without a ref', async () => {
    expect(await run('() => 7')).toMatchObject({ ok: true, text: '7' })
  })

  it('a throwing script comes back as a failure with its message', async () => {
    const out = await run('() => { throw new Error("没有这个字段") }')
    expect(out.ok).toBe(false)
    expect(out.error).toContain('没有这个字段')
  })

  it('a circular result is an error about serialising, not a crash', async () => {
    const out = await run('() => { const a = {}; a.self = a; return a }')
    expect(out.ok).toBe(false)
    expect(out.error).toContain('JSON')
  })

  it('caps a huge result and says how much was cut', async () => {
    const out = await run(`() => 'x'.repeat(${EVALUATE_MAX_TEXT + 500})`)
    expect(out.ok).toBe(true)
    expect(out.text).toContain('已截断')
    expect(out.text.length).toBeLessThan(EVALUATE_MAX_TEXT + 200)
  })

  it('desktop awaits a returned promise; Android refuses it instead of returning {}', async () => {
    const desktop = await run('() => Promise.resolve("异步结果")', '', true)
    expect(desktop).toMatchObject({ ok: true, text: '异步结果' })

    const android = await run('() => Promise.resolve("异步结果")')
    expect(android.ok).toBe(false)
    expect(android.error).toContain('只支持同步脚本')
    expect(android.error).toContain('browser_wait')
  })

  it('does not rely on eval (a site with a CSP that forbids eval still works)', () => {
    // 脚本是原样拼成表达式执行的；一旦写成 eval(code)，带 CSP 的站点会直接
    // 抛 EvalError，模型看到的是「脚本执行出错」而不知道原因。
    expect(evaluateScript('() => 1', '')).not.toMatch(/\beval\s*\(/)
  })
})
