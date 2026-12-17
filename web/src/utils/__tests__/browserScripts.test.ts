import { describe, it, expect } from 'vitest'
import {
  REF_ATTR,
  SNAPSHOT_MAX_ELEMENTS,
  SNAPSHOT_MAX_TEXT,
  appendErrorsToSnapshot,
  buildSnapshotScript,
  clickScript,
  drainErrorsScript,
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
