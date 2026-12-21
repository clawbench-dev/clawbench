import { describe, expect, it, vi, beforeEach } from 'vitest'
import {
  prepareSnapshotClone,
  expandScrollContainers,
  pairTree,
  computeScale,
  MAX_CANVAS_DIM,
  FOOTER_HEIGHT,
} from '@/utils/snapshotCapture.ts'

/**
 * 截图引擎里能脱离浏览器验证的部分：克隆清理、树配对与倍率计算。
 *
 * 像素本身（SVG foreignObject 画到 canvas）只能在真实浏览器里验，由 E2E 覆盖；
 * 这里钉住三条容易悄悄写错的规则：
 *   1. 哪些东西在截图里必须消失、哪些滚动容器必须展开；
 *   2. 源树与克隆必须一一对应 —— 抄样式靠下标配对，错位会把 A 的样式抄到 B 上；
 *   3. 画布尺寸上限前如何降倍率，放不下时返回 null 而不是硬画一张白图。
 *
 * 单行判定与伪元素收集依赖真实布局（getClientRects / getComputedStyle），
 * jsdom 里跑不出有意义的结果，由 E2E 钉（见 chat-screenshot-copy.spec）。
 */
describe('prepareSnapshotClone', () => {
  function buildMessage(): HTMLElement {
    const row = document.createElement('div')
    row.className = 'chat-message assistant'
    row.innerHTML = `
      <div class="msg-speaker"><span class="msg-speaker-name">Agent</span></div>
      <div class="msg-card">
        <div class="msg-content-wrapper">
          <p>正文</p>
          <div class="table-block-wrapper">
            <div class="dt">
              <div class="dt-head"></div>
              <div class="dt-scroll" style="--dt-scroll-max-h: 420px"><table></table></div>
            </div>
          </div>
          <div class="block-copy-menu is-open"></div>
          <img src="/api/fs/raw/a.png" />
        </div>
      </div>
      <div class="chat-meta-bar"><span class="chat-meta-time">刚刚</span></div>`
    return row
  }

  it('drops the meta bar (time + action buttons) and open menus', () => {
    const clone = prepareSnapshotClone(buildMessage())
    expect(clone.querySelector('.chat-meta-bar')).toBeNull()
    expect(clone.querySelector('.block-copy-menu')).toBeNull()
    // Content stays.
    expect(clone.querySelector('.msg-card')).not.toBeNull()
    expect(clone.querySelector('.msg-speaker')).not.toBeNull()
  })

  it('does not mutate the source element', () => {
    const source = buildMessage()
    prepareSnapshotClone(source)
    expect(source.querySelector('.chat-meta-bar')).not.toBeNull()
  })

  it('marks images as settled so the pending placeholder cannot paint', () => {
    const clone = prepareSnapshotClone(buildMessage())
    expect(clone.querySelector('img')!.getAttribute('data-media-settled')).toBe('1')
  })

  it('honours a custom remove-selector list', () => {
    const source = buildMessage()
    const clone = prepareSnapshotClone(source, '.msg-speaker')
    expect(clone.querySelector('.msg-speaker')).toBeNull()
    // The default list is NOT applied when a custom one is passed.
    expect(clone.querySelector('.chat-meta-bar')).not.toBeNull()
  })
})

describe('expandScrollContainers', () => {
  it('lifts the height cap and the clipping so the whole block is captured', () => {
    const source = document.createElement('div')
    source.innerHTML = `
      <div class="table-block-wrapper">
        <div class="dt-scroll" style="--dt-scroll-max-h: 420px"><table></table></div>
      </div>`
    const clone = prepareSnapshotClone(source, '.nothing')
    expandScrollContainers(clone)
    const scroll = clone.querySelector<HTMLElement>('.dt-scroll')!
    expect(scroll.style.maxHeight).toBe('none')
    expect(scroll.style.overflow).toBe('visible')
  })
})

describe('pairTree', () => {
  function build(): { source: HTMLElement; clone: HTMLElement } {
    const source = document.createElement('div')
    source.className = 'chat-message assistant'
    source.innerHTML = `
      <div class="msg-card">
        <p>正文</p>
        <div class="block-copy-menu"></div>
      </div>
      <div class="chat-meta-bar"></div>`
    const clone = prepareSnapshotClone(source)
    return { source, clone }
  }

  it('pairs the source subtree with the clone one-to-one, skipping removed nodes', () => {
    const { source, clone } = build()
    const pairs = pairTree(source, clone, '.chat-meta-bar, .block-copy-menu')
    // Root + msg-card + p — the menu and the meta bar are excluded from BOTH.
    expect(pairs).toHaveLength(3)
    expect(pairs[0][0]).toBe(source)
    expect(pairs[0][1]).toBe(clone)
    expect(pairs[1][0].className).toBe('msg-card')
    expect(pairs[1][1].className).toBe('msg-card')
    expect(pairs[2][0].tagName).toBe('P')
    expect(pairs[2][1].tagName).toBe('P')
  })

  it('throws when the trees cannot be paired (never copies one element’s style onto another)', () => {
    const { source } = build()
    // A clone that still has the meta bar → one extra element on the clone side.
    const broken = source.cloneNode(true) as HTMLElement
    expect(() => pairTree(source, broken, '.chat-meta-bar, .block-copy-menu')).toThrow(/diverged/)
  })

  it('skips the whole subtree of a removed node', () => {
    const source = document.createElement('div')
    source.innerHTML = `<div class="chat-meta-bar"><span><b>deep</b></span></div><p>keep</p>`
    const clone = prepareSnapshotClone(source)
    const pairs = pairTree(source, clone, '.chat-meta-bar')
    expect(pairs.map(([el]) => el.tagName)).toEqual(['DIV', 'P'])
  })
})

describe('computeScale', () => {
  it('uses the device pixel ratio, capped at 2', () => {
    expect(computeScale(400, 300, 1)).toBe(1)
    expect(computeScale(400, 300, 2)).toBe(2)
    expect(computeScale(400, 300, 3)).toBe(2)
  })

  it('treats a missing / invalid dpr as 1', () => {
    expect(computeScale(400, 300, NaN)).toBe(1)
    expect(computeScale(400, 300, 0)).toBe(1)
  })

  it('lowers the scale when the canvas side limit would be exceeded', () => {
    // 10000 x 500 at dpr 2 would be 20000 wide → clamp to 16384 / 10000.
    const scale = computeScale(10000, 500, 2)!
    expect(scale).toBeLessThan(2)
    expect(scale * 10000).toBeLessThanOrEqual(MAX_CANVAS_DIM)
  })

  it('lowers the scale when the area limit would be exceeded', () => {
    const scale = computeScale(8000, 8000, 2)!
    expect(scale * 8000 * 8000).toBeLessThanOrEqual(100_000_000)
  })

  it('returns null when even 1x does not fit (never paints a blank image)', () => {
    expect(computeScale(20000, 400, 2)).toBeNull()
    expect(computeScale(400, 20000, 1)).toBeNull()
  })

  it('returns null for a zero-size element', () => {
    expect(computeScale(0, 100, 1)).toBeNull()
    expect(computeScale(100, 0, 1)).toBeNull()
  })
})

describe('snapshot constants', () => {
  it('reserves a footer band tall enough for logo + name + tagline + credit', () => {
    // 三层信息（圆形 logo、名称+标语、右侧溯源小字）在 30px 里排不下。
    expect(FOOTER_HEIGHT).toBeGreaterThan(30)
    expect(FOOTER_HEIGHT).toBeLessThan(60)
  })
})

describe('snapshot capture smoke (mocked DOM)', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  it('rejects an element without layout width instead of drawing a blank PNG', async () => {
    const { captureElementToPng } = await import('@/utils/snapshotCapture.ts')
    const el = document.createElement('div')
    // jsdom has no layout engine → width 0.
    await expect(captureElementToPng(el)).rejects.toThrow(/no layout width/)
  })
})
