/**
 * 把一块 DOM 画成 PNG —— 「复制为截图」的栅格化引擎。
 *
 * 浏览器没有「对元素截图」的 API，只能自己把 DOM 搬到一张 SVG 的
 * foreignObject 里再画到 canvas 上。要画成「屏幕上看到的样子」，有三件事
 * 必须跟着搬过去：样式、字体、图片。
 *
 * ── 样式为什么是「逐元素抄计算样式」而不是「筛样式表规则」─────────────
 *
 * 先试过把命中克隆的样式表规则内联成一段 <style>（与导出 HTML 共用的
 * serializeCss）。**这条路在这个项目里走不通**：页面样式大量依赖祖先选择器
 * （`.chat-message.assistant .msg-card`、`.chat-message.user .code-block-wrapper`
 * …），而克隆搬走之后祖先 `.chat-message` 不在了 —— 那些规则一条都命中不了，
 * 于是气泡背景、圆角、工具调用行的配色全丢，画出来是一张裸文字图。
 *
 * 现在改成：浏览器已经把每个元素「最终长什么样」算完了（getComputedStyle），
 * 把结果逐条抄成元素自己的内联 style。这样没有「漏规则」这个概念，祖先依赖
 * 自然被包含在算好的值里。
 *
 * 代价是产物大：一条普通消息约 2 万条属性、SVG 文本 ~500KB。成品 PNG 不受
 * 影响，只是截图那一瞬间的内存占用与耗时更高，换来的是像素级还原。
 *
 * 尺寸上限：canvas 有单边与面积上限（Chromium 单边 16384）。先按设备像素比
 * 定倍率，超限就降倍率；连 1 倍都放不下时明确报错（抛 Error），绝不输出白图。
 */

import { appLog } from '@/utils/appLog'
import { buildKatexFontCss } from '@/utils/katexFontEmbed.ts'
import { inlineImages } from '@/utils/inlineMedia.ts'

const TAG = 'SnapshotCapture'

const SVG_NS = 'http://www.w3.org/2000/svg'
const XHTML_NS = 'http://www.w3.org/1999/xhtml'

/** canvas 单边上限（Chromium 实测值，超了画出来是空白）。 */
export const MAX_CANVAS_DIM = 16384

/** canvas 面积上限（留足内存余量，超过在低端设备上会直接失败）。 */
export const MAX_CANVAS_AREA = 100_000_000

/** 品牌页脚的高度（CSS 像素）。放三层信息（logo / 名称+标语 / 溯源小字）。 */
export const FOOTER_HEIGHT = 38

/**
 * 截图前从克隆里删掉的东西。
 *
 * 只删「浮在内容之上、不属于这块内容」的东西：菜单、抽屉、浮层。
 * 操作按钮与表头原样保留 —— 「照屏幕所见」就是连按钮一起拍进去。
 */
const DEFAULT_REMOVE_SELECTORS = [
  '.chat-meta-bar',
  '.block-copy-menu',
  '.dt-pop',
  '.block-landscape',
  '.popup-menu',
  '.bs-overlay',
].join(', ')

/**
 * 需要在截图里「展开」的滚动容器。
 *
 * 屏幕上这些容器只露出一截（表格 `max-height: min(60vh, 420px)`、长代码块
 * `overflow: auto`），照原样拍就只是半张表。块截图的口径是「完整内容」，
 * 所以在克隆上把高度上限与裁剪一并去掉。
 *
 * 注意：这一步必须发生在「抄计算样式」之后 —— 抄样式时这些元素已经带着
 * 算好的 px 高度上限，直接改 style 会被抄回来的 max-height 覆盖。
 */
const SCROLL_CONTAINERS = [
  '.dt-scroll',
  '.table-wrap',
  '.code-block-wrapper pre',
  '.code-block-wrapper',
  '.markdown-body',
  '.msg-card',
  '.msg-content-wrapper',
].join(', ')

/**
 * 把源元素的子树与克隆的子树按顺序配对。
 *
 * 两条树的节点必须一一对应 —— 抄样式的前提是「第 i 个源元素对应第 i 个克隆
 * 元素」。先按 `removeSelectors` 在两边各标记一次要删的节点（含其子树），再各自
 * 走一遍 TreeWalker，跳过被删的。对不上就抛错：宁可不截，也不能把 A 元素的样式
 * 抄到 B 元素上（那会画出一张似是而非的图）。
 */
export function pairTree(
  source: Element,
  clone: Element,
  removeSelectors: string,
): Array<[Element, HTMLElement]> {
  const pairs: Array<[Element, HTMLElement]> = []

  const skippedSource = new Set<Element>()
  for (const node of Array.from(source.querySelectorAll(removeSelectors))) {
    skippedSource.add(node)
  }
  const isSkipped = (el: Element, set: Set<Element>): boolean => {
    let p: Element | null = el
    while (p) {
      if (set.has(p)) return true
      p = p.parentElement
    }
    return false
  }

  const walk = (root: Element, skip: Set<Element>): Element[] => {
    const out: Element[] = []
    if (!isSkipped(root, skip)) out.push(root)
    const w = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT)
    let n = w.nextNode()
    while (n) {
      const el = n as Element
      if (!isSkipped(el, skip)) out.push(el)
      n = w.nextNode()
    }
    return out
  }

  const srcEls = walk(source, skippedSource)
  // 克隆里这些节点已经在 prepareSnapshotClone 里 remove 掉了，直接走一遍即可。
  const cloneEls = walk(clone, new Set())

  if (srcEls.length !== cloneEls.length) {
    throw new Error(
      `snapshot: element trees diverged (source ${srcEls.length} vs clone ${cloneEls.length})`,
    )
  }

  for (let i = 0; i < srcEls.length; i++) {
    pairs.push([srcEls[i], cloneEls[i] as HTMLElement])
  }
  return pairs
}

/**
 * 把每个元素的**计算样式**抄成内联 style。
 *
 * 这是整个引擎的核心：不去猜哪些 CSS 规则该带（猜不对，祖先依赖的会全漏），
 * 而是直接读浏览器算好的最终值。`getComputedStyle` 返回的是已解析的值
 * （px、rgb()、具体字体栈），所以搬进 SVG 之后不依赖任何样式表。
 *
 * 会跳过 `url(...)` 指向外部资源的属性值：SVG 图里取不到它们，留着只会让
 * 浏览器去发起请求（或被画成一块黑）。图片类的 `url()` 已在此之前内联成
 * data URI（见 inlineImages / inlineRemainingImages），所以这里只挡真取不到的。
 *
 * ── 两个「照屏幕所见」的坑 ────────────────────────────────────────────────
 *
 * 1. **别把 `width` 写死成布局后的 px**。`getComputedStyle().width` 是布局后
 *    的结果；把它内联成 style，等于把「内容宽度」钉成「恰好算出来的那个值」。
 *    克隆里字体度量只要有半点差异（SVG 图里的字体回退、字距微调），文字就挤
 *    不进那个盒子而折行 —— 屏幕上明明一行，截出来变两行（
 *    `chat-file-changes-banner` 的「查看变更文件」就是这么折的）。
 *    修法是**只给单行文本加 `white-space: nowrap`**：盒子宽度照抄、文字不折。
 *    （先试过一律 `width: auto`，那会把定宽方块一起改掉 —— 头像的圆形底、
 *    图标按钮的 22px 方块全塌了。）
 *
 * 2. **伪元素不是元素**，遍历 `querySelectorAll('*')` 抓不到它们。而有的文字
 *    **只存在于 `::before` 里**：`RollingText.vue` 用 `::before { content:
 *    attr(data-text) }` 当宽度撑子，真正的字放在绝对定位的轨道里。不抄伪元素，
 *    那个撑子就没了，整段文字跟着消失（工具行上的「Completed 1 step」）。
 *    所以另出一份 `::before/::after` 的 CSS 规则，按属性选择器挂回克隆。
 */
export function inlineComputedStyles(pairs: Array<[Element, HTMLElement]>): number {
  let copied = 0
  for (const [src, dst] of pairs) {
    const cs = getComputedStyle(src)
    let text = ''
    for (let i = 0; i < cs.length; i++) {
      const prop = cs[i]
      const val = cs.getPropertyValue(prop)
      if (!val) continue
      if (val.includes('url(') && !/url\(\s*["']?data:/.test(val)) continue
      text += `${prop}:${val};`
      copied++
    }
    // 单行文本锁成不折行（见函数头 1）。只认「屏幕上确实只有一行」的元素，
    // 本来就该折行的段落不动。
    if (hasSingleLineText(src)) {
      text += 'white-space:nowrap;'
    }
    dst.setAttribute('style', text)
    // foreignObject 里的内联 <svg> 必须带命名空间，否则序列化后被当成未知
    // 元素（图标、mermaid 图都会消失）。
    if (dst.tagName.toLowerCase() === 'svg') {
      dst.setAttribute('xmlns', SVG_NS)
    }
  }
  return copied
}

/** 这个元素里的文字在屏幕上是不是只占一行（用来决定要不要锁 nowrap）。 */
function hasSingleLineText(el: Element): boolean {
  let hasText = false
  const rects: DOMRect[] = []
  for (const node of Array.from(el.childNodes)) {
    if (node.nodeType !== 3) continue
    if (!(node.textContent || '').trim()) continue
    hasText = true
    const range = document.createRange()
    range.selectNodeContents(node)
    rects.push(...Array.from(range.getClientRects()))
  }
  if (!hasText) return false
  if (rects.length <= 1) return true
  // 多个 rect：同一行（top 相同）也算单行。
  const top = Math.round(rects[0].top)
  return rects.every((r) => Math.abs(Math.round(r.top) - top) < 2)
}

/**
 * 把 `::before` / `::after` 的样式收成一段 CSS。
 *
 * 见函数头 2：伪元素抓不到，但它们可能承载真正的文字（`content: attr(...)`）
 * 或装饰（圆点、箭头）。做法是给克隆元素打一个 `data-snap-ps="N"` 标记，
 * 再生成 `[data-snap-ps="N"]::before { … }` 规则，塞进 <style> 里。
 */
export function collectPseudoElementCss(pairs: Array<[Element, HTMLElement]>): string {
  const rules: string[] = []
  let seq = 0
  for (const [src, dst] of pairs) {
    for (const which of ['::before', '::after'] as const) {
      const ps = getComputedStyle(src, which)
      const content = ps.getPropertyValue('content')
      if (!content || content === 'none' || content === 'normal') continue
      let decls = ''
      for (let i = 0; i < ps.length; i++) {
        const prop = ps[i]
        const val = ps.getPropertyValue(prop)
        if (!val) continue
        if (val.includes('url(') && !/url\(\s*["']?data:/.test(val)) continue
        decls += `${prop}:${val};`
      }
      if (!decls) continue
      // 一个元素可能同时有 ::before 和 ::after，所以标记要**分开**（不能共用
      // 一个属性名，否则后写的会顶掉前一个）。
      const attr = which === '::before' ? 'data-snap-before' : 'data-snap-after'
      const id = `ps${++seq}`
      dst.setAttribute(attr, id)
      rules.push(`[${attr}="${id}"]${which}{${decls}}`)
    }
  }
  return rules.join('\n')
}

/**
 * 克隆一块 DOM 并做截图前的清理。
 *
 * 纯 DOM 操作（不读布局、不碰 canvas），可以脱离浏览器在 jsdom 里单测。
 */
export function prepareSnapshotClone(el: HTMLElement, removeSelectors?: string): HTMLElement {
  const clone = el.cloneNode(true) as HTMLElement
  const selector = removeSelectors || DEFAULT_REMOVE_SELECTORS

  for (const node of Array.from(clone.querySelectorAll(selector))) {
    node.remove()
  }

  // 懒加载的媒体占位：占位由「没有 data-media-settled」驱动，克隆里必须已经
  // 是 settled 状态，否则整块图都是占位框。
  for (const img of Array.from(clone.querySelectorAll('img'))) {
    img.setAttribute('data-media-settled', '1')
  }

  return clone
}

/**
 * 展开滚动容器：去掉高度上限与裁剪，让整块内容都进画面。
 *
 * 必须在 `inlineComputedStyles` 之后调用 —— 抄来的 style 里带着算好的
 * `max-height: 420px`，先改会被覆盖。
 */
export function expandScrollContainers(clone: HTMLElement): void {
  for (const node of Array.from(clone.querySelectorAll<HTMLElement>(SCROLL_CONTAINERS))) {
    node.style.maxHeight = 'none'
    node.style.overflow = 'visible'
    node.style.overflowX = 'visible'
    node.style.overflowY = 'visible'
  }
}

/**
 * 决定栅格化倍率。
 *
 * @returns 倍率；连 1 倍都放不下（超过画布上限）时返回 null，调用方应报错而不是
 *          硬画一张白图。
 */
export function computeScale(
  width: number,
  height: number,
  dpr: number,
  maxDimension = MAX_CANVAS_DIM,
  maxArea = MAX_CANVAS_AREA,
): number | null {
  if (!(width > 0) || !(height > 0)) return null
  const fit = Math.min(
    maxDimension / width,
    maxDimension / height,
    Math.sqrt(maxArea / (width * height)),
  )
  if (fit < 1) return null
  const preferred = Number.isFinite(dpr) && dpr > 1 ? dpr : 1
  return Math.min(preferred, 2, fit)
}

export interface SnapshotFooter {
  /** logo 的 data URI（`?inline` 导入的 `assets/logo-64.png`）。 */
  logoDataUri: string
  /** logo 右边的产品名，例如 `ClawBench`。 */
  label: string
  /** 品牌名后面的标语（例如「多端一体的 AI 工作台」）。留空则只画名称。 */
  tagline?: string
  /** 页脚最右侧的溯源小字（例如「截图自 ClawBench」）。留空则不画。 */
  credit?: string
}

export interface CaptureOptions {
  /** 覆盖默认的「删掉哪些浮层」选择器。 */
  removeSelectors?: string
  /** 底部品牌页脚；不传就不画。 */
  footer?: SnapshotFooter
  /** 背景色；不传则取元素（或其最近的不透明祖先）的实际背景。 */
  background?: string
  /** 外链图片取不到时替换成的占位文字。 */
  imagePlaceholder?: string
}

export interface CaptureResult {
  blob: Blob
  /** 逻辑尺寸（CSS 像素），不含倍率。 */
  width: number
  height: number
  scale: number
  /** 取不到而被换成占位块的图片张数。 */
  skippedImages: number
}

/** 取一个元素「实际看到的」背景色（透明就往祖先找）。 */
function resolveBackdropColor(el: Element): string {
  let node: Element | null = el
  while (node) {
    const bg = getComputedStyle(node).backgroundColor
    if (bg && bg !== 'transparent' && bg !== 'rgba(0, 0, 0, 0)') return bg
    node = node.parentElement
  }
  const fallback = getComputedStyle(document.documentElement).getPropertyValue('--bg-primary').trim()
  return fallback || '#ffffff'
}

/**
 * 把剩下的 `<img>` 全部 fetch 成 data URI；取不到就替换成占位块。
 *
 * 为什么要扫「剩下的全部」，而不是只扫 http(s)：`inlineImages` 只认
 * `/api/fs/raw/…` 这种文件服务地址，而界面里还有一类**根绝对路径**的图片 ——
 * 最典型的就是内置智能体的头像 `/logo-64.png`（见 `utils/agentIcons.ts` 的
 * `imageUrl`）。截图 SVG 是 data: URI，没有文档基准地址，`/logo-64.png` 在
 * 里面解析不出来，图标就整块消失（用户反馈的「智能体图标渲染不出来」）。
 * 所以这里按「不是 data: 就抓」处理：同源根路径直接 fetch，外链走 cors，
 * 相对路径按当前文档地址补全。
 */
async function inlineRemainingImages(container: HTMLElement, placeholder: string): Promise<number> {
  let failed = 0
  const imgs = Array.from(container.querySelectorAll('img'))
  for (const img of imgs) {
    const src = img.getAttribute('src') || ''
    if (!src || src.startsWith('data:')) continue
    try {
      const abs = new URL(src, document.baseURI).href
      const resp = await fetch(abs)
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
      const blob = await resp.blob()
      img.setAttribute('src', await blobToDataUri(blob))
    } catch {
      failed++
      const note = document.createElement('span')
      note.className = 'cb-snapshot-img-missing'
      note.textContent = placeholder
      img.replaceWith(note)
    }
  }
  return failed
}

function blobToDataUri(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(reader.error || new Error('read failed'))
    reader.readAsDataURL(blob)
  })
}

// ─── 字体 ────────────────────────────────────────────────────────────────────

/** url → data URI 缓存：连续截几条消息时同一份字体只取一次。 */
const fontCache = new Map<string, string>()

/** 收集当前页面所有 @font-face 规则（family → 规则文本）。 */
function collectFontFaces(): Array<{ family: string; url: string; cssText: string }> {
  const faces: Array<{ family: string; url: string; cssText: string }> = []
  for (const sheet of Array.from(document.styleSheets)) {
    let rules: CSSRuleList
    try {
      rules = sheet.cssRules
    } catch {
      continue // 跨域样式表
    }
    for (const rule of Array.from(rules)) {
      if (!(rule instanceof CSSFontFaceRule)) continue
      const family = (rule.style.getPropertyValue('font-family') || '').replace(/["']/g, '').trim()
      if (!family) continue
      const src = rule.style.getPropertyValue('src')
      const woff2 = src.match(/url\(\s*["']?([^"')]+\.woff2)["']?\s*\)\s*format\(["']?woff2/i)
      const any = src.match(/url\(\s*["']?([^"')]+)["']?\s*\)/)
      const url = (woff2 ? woff2[1] : any ? any[1] : '').trim()
      if (!url) continue
      faces.push({ family, url, cssText: rule.cssText })
    }
  }
  return faces
}

/** 收集页面用到的字体族（根变量 + 传入元素的实际 font-family）。 */
function collectUsedFamilies(containers: Element[]): Set<string> {
  const used = new Set<string>()
  const addStack = (stack: string) => {
    for (const part of (stack || '').split(',')) {
      const name = part.replace(/["']/g, '').trim()
      if (name) used.add(name)
    }
  }
  const root = getComputedStyle(document.documentElement)
  addStack(root.getPropertyValue('--font-ui'))
  addStack(root.getPropertyValue('--font-mono'))
  for (const node of containers) {
    addStack(getComputedStyle(node).fontFamily)
  }
  return used
}

/**
 * 把实际用到的 @font-face 全部转成 data URI。
 *
 * 覆盖内置字体（`web/src/assets/self-hosted-fonts.css`）与用户自定义字体
 * （`/api/fonts/file`）；公式字体由 `buildKatexFontCss` 另行处理。
 *
 * @param containers 用来判断「用到哪些族」的元素（传源树的元素，不是克隆 ——
 *                   克隆此刻已挂到隐藏宿主里，但计算样式与源一致，两边都行）。
 */
export async function buildUsedFontCss(containers: Element[]): Promise<string> {
  const used = collectUsedFamilies(containers)
  if (used.size === 0) return ''
  const blocks: string[] = []
  for (const face of collectFontFaces()) {
    if (/^katex/i.test(face.family)) continue // 公式字体走 buildKatexFontCss
    if (!used.has(face.family)) continue
    const dataUri = await fontDataUri(face.url)
    if (!dataUri) continue
    blocks.push(face.cssText.replace(/url\([^)]*\)/, `url("${dataUri}")`))
  }
  return blocks.join('\n')
}

async function fontDataUri(url: string): Promise<string> {
  const cached = fontCache.get(url)
  if (cached) return cached
  try {
    const abs = new URL(url, window.location.href).href
    const resp = await fetch(abs)
    if (!resp.ok) return ''
    const dataUri = await blobToDataUri(await resp.blob())
    fontCache.set(url, dataUri)
    return dataUri
  } catch {
    return ''
  }
}

// ─── 拼装 ────────────────────────────────────────────────────────────────────

/** 基础排版：字体与图片占位块这类不随元素走的规则。 */
function baseCss(): string {
  return `
.cb-snapshot-img-missing {
  display: inline-block;
  padding: 4px 8px;
  border: 1px dashed #cccccc;
  border-radius: 4px;
  color: #888888;
  font-size: 12px;
}
`
}

function loadImage(src: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image()
    img.decoding = 'sync'
    img.onload = () => resolve(img)
    img.onerror = () => reject(new Error('snapshot: image decode failed'))
    img.src = src
  })
}

/**
 * 把一块 DOM 画成 PNG。
 *
 * 流程：克隆 → 内联图片 → 逐元素抄计算样式 → 展开滚动容器 → 内联字体 →
 * 量尺寸 → 拼 SVG(foreignObject) → 画到 canvas → 画页脚 → 编码 PNG。
 */
export async function captureElementToPng(el: HTMLElement, opts: CaptureOptions = {}): Promise<CaptureResult> {
  const width = Math.ceil(el.getBoundingClientRect().width || el.offsetWidth || 0)
  if (!width) throw new Error('snapshot: element has no layout width')

  const background = opts.background || resolveBackdropColor(el)
  const removeSelectors = opts.removeSelectors || DEFAULT_REMOVE_SELECTORS

  // 源树与克隆的节点配对必须在删节点之前算（pairTree 自己跳过被删的）。
  const clone = prepareSnapshotClone(el, removeSelectors)
  const pairs = pairTree(el, clone, removeSelectors)

  // 隐藏宿主：克隆要有真实布局才能量出高度（visibility:hidden 不影响布局）。
  const host = document.createElement('div')
  host.style.cssText =
    `position:fixed;left:-99999px;top:0;visibility:hidden;pointer-events:none;` +
    `width:${width}px;`
  host.appendChild(clone)
  document.body.appendChild(host)

  try {
    // 1. 图片：本地图走 batch-base64，外链图 fetch，失败换占位块。
    await inlineImages(clone)
    const skippedImages = await inlineRemainingImages(clone, opts.imagePlaceholder || 'image')
    for (const img of Array.from(clone.querySelectorAll('img'))) {
      img.setAttribute('data-media-settled', '1')
    }

    // 2. 逐元素抄计算样式（核心：浏览器算好的最终值，不依赖任何样式表）。
    //    必须在克隆挂进宿主之后 —— getComputedStyle 对未挂载的元素返回空。
    inlineComputedStyles(pairs)
    // 2b. 伪元素（`::before` 可能承载真正的文字，如 RollingText 的宽度撑子）。
    //     必须在抄完元素样式、且在克隆改动之前取 —— 它读的是**源元素**的
    //     计算样式，打标记的对象是克隆元素。
    const pseudoCss = collectPseudoElementCss(pairs)

    // 3. 展开滚动容器（抄完样式之后再改，否则会被抄回来的 max-height 覆盖）。
    expandScrollContainers(clone)
    for (const node of Array.from(clone.querySelectorAll<HTMLElement>('.dt-scroll'))) {
      node.style.removeProperty('--dt-scroll-max-h')
    }

    // 4. 字体与公式字体。
    const fontCss = await buildUsedFontCss(pairs.map(([src]) => src))
    const katexCss = await buildKatexFontCss(clone)

    // 5. 量尺寸（CSS 像素）。
    const height = Math.ceil(clone.getBoundingClientRect().height || clone.offsetHeight || 0)
    if (!height) throw new Error('snapshot: element has no layout height')

    const footerHeight = opts.footer ? FOOTER_HEIGHT : 0
    const totalHeight = height + footerHeight
    const scale = computeScale(width, totalHeight, window.devicePixelRatio || 1)
    if (scale === null) {
      throw Object.assign(new Error('snapshot: content exceeds canvas limit'), { code: 'too-large' })
    }

    // 6. 拼 SVG：克隆（每个元素都带着自己的计算样式）塞进 foreignObject。
    const stage = document.createElement('div')
    stage.setAttribute('xmlns', XHTML_NS)
    stage.style.cssText = `width:${width}px;`
    const styleEl = document.createElement('style')
    styleEl.textContent = [baseCss(), pseudoCss, fontCss, katexCss].join('\n')
    stage.appendChild(styleEl)
    stage.appendChild(clone)

    const svg = document.createElementNS(SVG_NS, 'svg')
    svg.setAttribute('xmlns', SVG_NS)
    svg.setAttribute('width', String(width))
    svg.setAttribute('height', String(height))
    const fo = document.createElementNS(SVG_NS, 'foreignObject')
    fo.setAttribute('width', '100%')
    fo.setAttribute('height', '100%')
    fo.appendChild(stage)
    svg.appendChild(fo)
    const svgText = new XMLSerializer().serializeToString(svg)

    // 用 data: URI，不用 blob: URL。
    //
    // Chromium 把 blob: 地址的 SVG（含 foreignObject 时）当作跨源数据：图能画
    // 进 canvas，但 canvas 立刻被标记为 tainted —— 之后 `toBlob` / `getImageData`
    // 一律抛 SecurityError（「Tainted canvases may not be exported」）。data: URI
    // 载入的同一张图不污染画布。实测（Chromium 143）：
    //   blob: → getImageData TAINTED, toBlob 抛错
    //   data: → clean, clean
    const svgUrl = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svgText)}`
    const img = await loadImage(svgUrl)

    // 7. 画到 canvas。
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.round(width * scale))
    canvas.height = Math.max(1, Math.round(totalHeight * scale))
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('snapshot: canvas 2d context unavailable')
    ctx.fillStyle = background
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    ctx.drawImage(img, 0, 0, Math.round(width * scale), Math.round(height * scale))

    // 8. 品牌页脚。
    if (opts.footer) {
      await drawFooter(ctx, opts.footer, width * scale, height * scale, footerHeight * scale, scale)
    }

    const blob = await canvasToPng(canvas)
    return { blob, width, height: totalHeight, scale, skippedImages }
  } finally {
    host.remove()
  }
}

/**
 * 底部品牌页脚：细分隔线 + 圆形 logo + 名称 + 标语。
 *
 * 版式（从左到右，垂直居中）：
 *
 *   ─────────────────────────────────────────────────────────────
 *   ●  ClawBench · 多端一体的 AI 工作台              截图自 ClawBench
 *
 * - logo 裁成**圆形**（界面里 .share-logo / .header-logo 都是 50% 圆角，
 *   方图直接画会显得比界面上「重」）；
 * - 名称用主题正文色、稍粗；标语跟在后面、更淡一档 —— 两层信息靠颜色深浅
 *   与字号区分，不用分隔符堆砌；
 * - 最右边是「截图自 ClawBench」的溯源小字（右对齐），只做归属说明，
 *   与左边的品牌块拉开距离，读起来不抢。
 */
async function drawFooter(
  ctx: CanvasRenderingContext2D,
  footer: SnapshotFooter,
  widthPx: number,
  topPx: number,
  footerPx: number,
  scale: number,
): Promise<void> {
  const rootStyle = getComputedStyle(document.documentElement)
  const muted = rootStyle.getPropertyValue('--text-muted').trim() || '#888888'
  const border = rootStyle.getPropertyValue('--border-color').trim() || '#dddddd'
  const textColor = rootStyle.getPropertyValue('--text-primary').trim() || '#222222'
  const secondary = rootStyle.getPropertyValue('--text-secondary').trim() || muted

  ctx.fillStyle = border
  ctx.fillRect(0, topPx, widthPx, 1)

  const pad = Math.round(12 * scale)
  const logoSize = Math.round(18 * scale)
  const gap = Math.round(8 * scale)
  const midY = topPx + footerPx / 2

  // ── 圆形 logo ──
  let logoDrawn = false
  try {
    const logo = await loadImage(footer.logoDataUri)
    ctx.save()
    ctx.beginPath()
    ctx.arc(pad + logoSize / 2, midY, logoSize / 2, 0, Math.PI * 2)
    ctx.closePath()
    ctx.clip()
    ctx.drawImage(logo, pad, midY - logoSize / 2, logoSize, logoSize)
    ctx.restore()
    logoDrawn = true
  } catch {
    // logo 取不到就不画，文字照常。
  }

  const fontStack = `-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'PingFang SC', 'Microsoft YaHei', sans-serif`
  const nameFont = `600 ${Math.round(12.5 * scale)}px ${fontStack}`
  const taglineFont = `${Math.round(11.5 * scale)}px ${fontStack}`
  const creditFont = `${Math.round(11 * scale)}px ${fontStack}`

  let cursorX = pad + (logoDrawn ? logoSize + gap : 0)
  ctx.textBaseline = 'middle'

  // ── 品牌名（第一层：正文色、稍粗） ──
  ctx.font = nameFont
  ctx.fillStyle = textColor
  ctx.fillText(footer.label, cursorX, midY)
  cursorX += ctx.measureText(footer.label).width

  // ── 标语（第二层：更淡一档，前面留一个间隔点） ──
  if (footer.tagline) {
    const dotGap = Math.round(7 * scale)
    ctx.font = taglineFont
    ctx.fillStyle = secondary
    const dotX = cursorX + dotGap
    ctx.fillText('·', dotX, midY)
    const tagX = dotX + ctx.measureText('·').width + dotGap
    ctx.fillText(footer.tagline, tagX, midY)
  }

  // ── 右侧溯源小字（右对齐，更淡） ──
  if (footer.credit) {
    ctx.font = creditFont
    ctx.fillStyle = muted
    const creditW = ctx.measureText(footer.credit).width
    ctx.fillText(footer.credit, widthPx - pad - creditW, midY)
  }
}

function canvasToPng(canvas: HTMLCanvasElement): Promise<Blob> {
  return new Promise((resolve, reject) => {
    canvas.toBlob((blob) => {
      if (blob) resolve(blob)
      else reject(new Error('snapshot: png encode failed'))
    }, 'image/png')
  })
}

/** 把 PNG 字节编成 base64（给原生桥的 `writeClipboardImage` 用）。 */
export async function blobToBase64(blob: Blob): Promise<string> {
  const dataUri = await blobToDataUri(blob)
  const comma = dataUri.indexOf(',')
  return comma >= 0 ? dataUri.slice(comma + 1) : ''
}

/** 记录一次截图失败（调用方负责给用户提示，这里只留日志）。 */
export function logSnapshotFailure(err: unknown): void {
  appLog.w(TAG, 'snapshot failed', err)
}
