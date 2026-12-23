/**
 * The injected helper: what actually runs INSIDE the browser page.
 *
 * One self-contained function, serialized with `toString()` and executed in the
 * guest page through `webview.executeJavaScript`. It must not reference
 * anything outside its own body — no imports, no closures, no `window` names
 * that the page could have shadowed.
 *
 * Four rules that decide whether this works on real sites:
 *
 *  1. **Dispatch events, don't focus.** `sendInputEvent` (Electron's OS-level
 *     input) requires the webContents to have focus, so the AI's first click
 *     would steal the keyboard from whatever the user was typing in. Everything
 *     here is a synthetic DOM event instead.
 *  2. **Use the native value setter when filling an input.** React/Vue keep
 *     their own value tracker; assigning `.value` directly is ignored by the
 *     framework, which reverts it on the next render. The native setter plus
 *     `input`/`change` events is what the framework listens for.
 *  3. **Tag elements with `data-clawbench-ref`.** A ref from one snapshot is
 *     only meaningful in the page that produced it, so the marker is written
 *     into the DOM and looked up by later actions. Old markers are cleared
 *     before each new snapshot.
 *  4. **Cap everything.** 200 elements and 2000 characters of text: a long page
 *     would otherwise flood the model's context with one tool result.
 */

/** The snapshot limits, shared with the tool description and the tests. */
export const SNAPSHOT_MAX_ELEMENTS = 200
export const SNAPSHOT_MAX_TEXT = 2000

/** The ref attribute written into the page. */
export const REF_ATTR = 'data-clawbench-ref'

/**
 * 无障碍树快照（桌面端）——照 Playwright 的规则把整页转成一棵树。
 *
 * 与下面那份老快照的区别（老的那份留着给安卓，也留着当兜底）：
 *
 *  1. **不再只认 10 类元素。** 老快照靠一张选择器白名单（a[href]/button/input…），
 *     页面上 `div role="tab"`、`[role="menuitem"]` 这些自定义组件根本进不去。
 *     这里遍历整棵 DOM，按无障碍规范算「这个元素是什么角色」。
 *  2. **带层级。** 老快照是一串平铺清单，看不出「这个按钮在第 2 行表格里」。
 *  3. **带状态。** `[selected]` / `[checked]` / `[disabled]` / `[level=1]` 这些。
 *  4. **不按屏幕过滤。** 老快照把零尺寸的元素全跳过，屏幕外的按钮因此不在
 *     快照里，模型只能靠滚动去找。这里按「读屏软件会不会忽略它」判断，
 *     整页元素一次给全。
 *
 * 编号仍用 `r1`/`r2`（不是 Playwright 的 `e1`），因为点击、输入那些动作脚本
 * 认的就是 `data-clawbench-ref` 里的这个值。
 *
 * 与 Playwright 有意不同的一处：**`aria-hidden="true"` 的整棵子树直接跳过。**
 * Playwright 的 ai 模式会把「视觉上可见但 aria-hidden」的元素也列出来
 * （`ariaOrVisible`），于是装饰用的假按钮也在树里。对模型来说那是点错的来源，
 * 所以这里跟读屏软件一样忽略它。
 */
export function buildAriaSnapshotScript(maxElements: number, maxText: number): string {
  return `(${ariaSnapshotInPage.toString()})(${maxElements}, ${maxText})`
}

/** 把无障碍树快照渲染成模型读的文本。 */
export function formatAriaSnapshot(snap: {
  url: string
  title: string
  tree: string
}): string {
  const head = [`url: ${snap.url}`]
  if (snap.title) head.push(`title: ${snap.title}`)
  return snap.tree ? `${head.join('\n')}\n${snap.tree}` : head.join('\n')
}

/**
 * 无障碍树快照本身。跑在页面里，所以不能引用函数体之外的任何东西。
 *
 * 导出只为让单元测试能直接调它（与 `snapshotInPage` 同一个理由）。
 */
export function ariaSnapshotInPage(maxElements: number, maxText: number): {
  url: string
  title: string
  tree: string
  refCount: number
} {
  const REF = 'data-clawbench-ref'
  // 旧标记先清掉：编号是位置性的，攒到下一次快照就全错位了。
  document.querySelectorAll('[' + REF + ']').forEach((el) => el.removeAttribute(REF))

  // 会拿到编号的角色：这些是模型能「对它做点什么」的元素。
  const INTERACTIVE_ROLES: Record<string, boolean> = {
    button: true, link: true, textbox: true, searchbox: true, checkbox: true,
    radio: true, combobox: true, listbox: true, option: true, menuitem: true,
    menuitemcheckbox: true, menuitemradio: true, tab: true, switch: true,
    slider: true, spinbutton: true, treeitem: true, gridcell: true,
  }

  /** 这个元素在无障碍树里是什么角色（显式 role 优先，否则按标签推）。 */
  const roleOf = (el: Element): string => {
    const explicit = el.getAttribute('role')
    if (explicit && explicit.trim()) {
      const first = explicit.trim().split(/\s+/)[0]
      if (first) return first
    }
    const tag = el.tagName.toLowerCase()
    if (tag === 'a') return el.hasAttribute('href') ? 'link' : ''
    if (tag === 'button') return 'button'
    if (tag === 'textarea') return 'textbox'
    if (tag === 'select') {
      const sel = el as HTMLSelectElement
      return sel.multiple || sel.size > 1 ? 'listbox' : 'combobox'
    }
    if (tag === 'option') return 'option'
    if (tag === 'optgroup') return 'group'
    if (tag === 'input') {
      const type = (el as HTMLInputElement).type
      if (type === 'hidden') return ''
      if (type === 'checkbox') return 'checkbox'
      if (type === 'radio') return 'radio'
      if (type === 'range') return 'slider'
      if (type === 'number') return 'spinbutton'
      if (type === 'search') return 'searchbox'
      // 选文件的框是 button 不是 textbox：按 textbox 推，模型会去
      // `browser_type` 一个根本打不进字的框。
      if (type === 'file') return 'button'
      if (type === 'submit' || type === 'button' || type === 'reset' || type === 'image') return 'button'
      return 'textbox'
    }
    if (tag === 'h1' || tag === 'h2' || tag === 'h3' || tag === 'h4' || tag === 'h5' || tag === 'h6') return 'heading'
    if (tag === 'img') return el.getAttribute('alt') === '' ? 'presentation' : 'img'
    if (tag === 'ul' || tag === 'ol') return 'list'
    if (tag === 'li') return 'listitem'
    if (tag === 'table') return 'table'
    if (tag === 'tr') return 'row'
    if (tag === 'th') return 'columnheader'
    if (tag === 'td') return 'cell'
    if (tag === 'nav') return 'navigation'
    if (tag === 'main') return 'main'
    if (tag === 'header') return 'banner'
    if (tag === 'footer') return 'contentinfo'
    if (tag === 'aside') return 'complementary'
    if (tag === 'form') return 'form'
    if (tag === 'article') return 'article'
    if (tag === 'dialog') return 'dialog'
    if (tag === 'fieldset') return 'group'
    if (tag === 'p') return 'paragraph'
    if (tag === 'iframe') return 'iframe'
    if (tag === 'section') return 'region'
    if (tag === 'label') return ''
    // 富文本编辑器（评论框、CMS、Notion 类）没有 role 也没有标签可推——
    // 老快照靠 `[contenteditable="true"]` 认它，这里得补上，否则整块编辑器
    // 会被当透明容器穿过去，模型拿不到编号也就输入不了。
    //
    // **只认「自己就是编辑器」的那一层。** 两个坑都在这里：
    //  - `isContentEditable` 在真浏览器里对**每个后代**都是 true —— 一个
    //    编辑器里 200 个 `<span>` 会变成 200 个 textbox，把编号配额吃光，
    //    页面上真按钮一个都点不到（实测）。
    //  - 属性值不止 true/false：`contenteditable="inherit"` 和 `"yes"` 在浏览器
    //    里都不可编辑（`isContentEditable === false`），按 `!== 'false'` 判会误伤。
    //
    // 所以：祖先已经是可编辑的就跳过（后代不该再当控件）；属性只认
    // `""`（空串，HTML 里等价于 true）、`"true"`、`"plaintext-only"`。
    // jsdom（单测环境）没有 `isContentEditable` 这个属性（undefined），
    // 所以属性那一半必须留着。
    if (el.parentElement && (el.parentElement as HTMLElement).isContentEditable === true) return ''
    if ((el as HTMLElement).isContentEditable === true) return 'textbox'
    const editableAttr = el.getAttribute('contenteditable')
    if (editableAttr === '' || editableAttr === 'true' || editableAttr === 'plaintext-only') return 'textbox'
    return ''
  }

  /**
   * 哪些角色才允许「从内容里取名字」。
   *
   * 这条规则是从 Playwright 的 `allowsNameFromContent` 抄来的，也是上一版快照
   * 最难看的地方：不加它，`<main>` 这种地标节点会把整棵子树的文字都塞进
   * 自己的名字里（实测：`main "订单列表 全部 待发货 已完成 订单号金额操作…"`）。
   * 读屏软件不这么念——地标节点的名字只能来自 aria-label。
   */
  const NAME_FROM_CONTENT: Record<string, boolean> = {
    button: true, cell: true, checkbox: true, columnheader: true, gridcell: true,
    heading: true, link: true, menuitem: true, menuitemcheckbox: true,
    menuitemradio: true, option: true, radio: true, row: true, rowheader: true,
    switch: true, tab: true, tooltip: true, treeitem: true,
  }

  /** 名字的硬上限：一个 aria-label 写几千字的页面不能把上下文灌满。 */
  const NAME_MAX = 120

  /**
   * `for` 属性 → label 元素 的映射，**只建一次**。
   *
   * 之前是每个 input 都 `document.getElementsByTagName('label')` 扫一遍
   * （O(n²)），label 多的页面会明显变慢。
   */
  let labelByFor: Map<string, Element> | null = null
  const labelsFor = (id: string): Element | null => {
    if (labelByFor === null) {
      labelByFor = new Map<string, Element>()
      const labels = document.getElementsByTagName('label')
      for (let i = 0; i < labels.length; i++) {
        const f = labels[i].getAttribute('for')
        // 第一个 wins（与 document.querySelector 的语义一致）
        if (f && !labelByFor.has(f)) labelByFor.set(f, labels[i])
      }
    }
    return labelByFor.get(id) ?? null
  }

  /** 读屏软件会念的那个名字（不是简单取 textContent）。 */
  const nameOf = (el: Element, role: string): string => {
    const byId = el.getAttribute('aria-labelledby')
    if (byId && byId.trim()) {
      const parts: string[] = []
      for (const id of byId.trim().split(/\s+/)) {
        const target = document.getElementById(id)
        if (target) {
          const t = (target.textContent || '').trim()
          if (t) parts.push(t)
        }
      }
      if (parts.length) return parts.join(' ')
    }
    const aria = el.getAttribute('aria-label')
    if (aria && aria.trim()) return aria.trim()

    const tag = el.tagName.toLowerCase()
    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      const id = el.getAttribute('id')
      if (id) {
        // 别拼选择器：HTML 的 id 允许含换行，拼出来的 `label[for="a\nb"]` 是
        // 非法选择器，`querySelector` 直接抛错——一个输入框的 id 就能让整张
        // 快照失败，模型那边表现为「等了 30 秒超时」。
        const lab = labelsFor(id)
        if (lab) {
          const t = (lab.textContent || '').trim()
          if (t) return t
        }
      }
      const wrap = el.closest ? el.closest('label') : null
      if (wrap) {
        const t = (wrap.textContent || '').trim()
        if (t) return t
      }
      // `<input type=submit value="提交">` 的「名字」就是那个 value——不读它，
      // 页面上每个提交按钮都是无名的 button，模型分不清哪个是提交哪个是取消。
      const type = tag === 'input' ? (el as HTMLInputElement).type : ''
      if (type === 'submit' || type === 'button' || type === 'reset') {
        const v = (el as HTMLInputElement).value
        if (v && v.trim()) return v.trim()
      }
      if (type === 'image') {
        const alt = el.getAttribute('alt')
        if (alt && alt.trim()) return alt.trim()
      }
    }
    if (tag === 'img' || tag === 'area') {
      const alt = el.getAttribute('alt')
      if (alt && alt.trim()) return alt.trim()
    }
    const title = el.getAttribute('title')
    if (title && title.trim()) return title.trim()
    if (tag === 'input' || tag === 'textarea') {
      const ph = el.getAttribute('placeholder')
      if (ph && ph.trim()) return ph.trim()
    }
    // 只有允许从内容取名字的角色才走这一条。地标节点（main / banner /
    // navigation / form …）到这里就返回空名字——它们的名字只能来自 aria-label。
    if (!NAME_FROM_CONTENT[role]) return ''
    // 名字不在这里截断：`visit` 要用**未截断的**名字去判断「这段文字是不是
    // 已经在名字里说过了」（截断后再比会得出「不一样」，同一段文字被算两遍
    // 预算——实测 h2 把 300 字的预算全吃光，后面整段正文消失）。截断在输出
    // 那一层做（`takeText(rawName, NAME_MAX)`）。
    // 这里给一个宽松上限只是防极端页面（几十万字的文本节点），不影响去重。
    return nameFromContent(el).slice(0, 4000)
  }

  /**
   * 从子树里把名字拼出来。
   *
   * **块级元素前后要补空格**——不补的话 `row` 的名字会拼成
   * `"A-1001¥99.00 查看"`（实测过），相邻单元格糊成一坨。这条也是照
   * Playwright 的 `innerAccumulatedElementText` 来的：`display !== 'inline'`
   * 时把 token 包在空格里。
   *
   * 往下递归而不是取 `child.textContent`：后者会把 `display:none` /
   * `aria-hidden` 的后代文字也拼进名字（实测一个按钮能把隐藏菜单的几千字
   * 全带出来）。
   */
  const nameFromContent = (el: Element, depth = 0): string => {
    // 深度上限：不加的话 2500 层嵌套的 `<span>` 会把调用栈撑爆
    // （实测 `RangeError: Maximum call stack size exceeded`，整张快照抛错）。
    if (depth > 12) return ''
    const tokens: string[] = []
    const walk = (node: Node): void => {
      if (node.nodeType === 3) {
        tokens.push(node.nodeValue || '')
        return
      }
      if (node.nodeType !== 1) return
      const child = node as Element
      if (child.getAttribute('aria-hidden') === 'true') return
      const style = window.getComputedStyle(child)
      if (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') return
      const tag = child.tagName.toLowerCase()
      const label = child.getAttribute('aria-label')
      let token: string
      if (label && label.trim()) {
        token = label.trim()
      } else if (tag === 'img') {
        token = child.getAttribute('alt') || ''
      } else if (tag === 'br') {
        token = ' '
      } else if (child.childElementCount === 0) {
        token = child.textContent || ''
      } else {
        // 有子元素：递归拼，块级子元素照旧补空格（由它自己那一层决定）。
        // 传 depth + 1：不传的话上限永远碰不到（每一层都从 0 重新数）。
        const inner = nameFromContent(child, depth + 1)
        tokens.push(style.display !== 'inline' ? ' ' + inner + ' ' : inner)
        return
      }
      if (style.display !== 'inline' || tag === 'br') token = ' ' + token + ' '
      tokens.push(token)
    }
    for (let node = el.firstChild; node; node = node.nextSibling) walk(node)
    return tokens.join('').replace(/\s+/g, ' ').trim()
  }

  /** 有没有真的占地方（零尺寸的东西点不到）。 */
  const hasBox = (el: Element): boolean => {
    const r = el.getBoundingClientRect()
    return r.width > 0 && r.height > 0
  }

  /**
   * 这个元素里面有没有「带角色的子元素」——有就说明它是个容器，不是控件。
   *
   * 只看直接子元素：判断的是「这个 div 是包着正文的容器，还是自己就是那一行」。
   * `<div style="cursor:pointer"><p>段落</p></div>` 就是容器——里面的 `<p>`
   * 有角色，所以这个 div 不该自己拿编号（否则模型会去点一整块正文）。
   */
  const hasRoleChild = (el: Element): boolean => {
    for (let node = el.firstChild; node; node = node.nextSibling) {
      if (node.nodeType !== 1) continue
      const r = roleOf(node as Element)
      if (r && r !== 'presentation' && r !== 'none') return true
    }
    return false
  }

  /**
   * 这个元素的祖先里有没有一个「没有角色、cursor:pointer」的可点区域。
   *
   * 有的话它就是那个区域里的内容（`<span>`、`<p>` 这些），不该再单独当控件
   * 拿编号 —— `cursor` 是继承属性，不判这一条，列表页最常见的
   * `<div style="cursor:pointer"><span>A</span><span>¥</span>…</div>` 里
   * 每个 span 都会拿到编号，几十行就把配额吃光（实测 50 行 = 200 个编号）。
   *
   * 沿祖先链往上找，不是只看直接父元素：中间隔一层无角色的 `<span>` 也要认。
   */
  const hasPointerAncestor = (el: Element): boolean => {
    let cur: Element | null = el.parentElement
    let hops = 0
    while (cur && hops < 30) {
      const r = roleOf(cur)
      const roleless = !r || r === 'presentation' || r === 'none'
      if (roleless && window.getComputedStyle(cur).cursor === 'pointer') return true
      // 撞到有角色的祖先就停：那是另一个语义单元（表格、列表、按钮…），
      // 它里面的 cursor 不该再影响我们。
      if (!roleless) return false
      cur = cur.parentElement
      hops += 1
    }
    return false
  }

  /** 这个元素该不该被忽略（读屏软件会跳过的那些）。 */
  const isIgnored = (el: Element, style: CSSStyleDeclaration): boolean => {
    if (el.getAttribute('aria-hidden') === 'true') return true
    if (style.display === 'none') return true
    if (style.visibility === 'hidden' || style.visibility === 'collapse') return true
    // 不看 `.hidden` 属性：`[hidden]{display:block}` 的页面里那个元素其实是
    // 看得见的，Playwright 也会输出它。computed `display:none` 已经覆盖了
    // 「真的藏着」这一半。
    if (el.tagName.toLowerCase() === 'input' && (el as HTMLInputElement).type === 'hidden') return true
    return false
  }

  const lines: string[] = []
  let refCount = 0
  /** 交互元素的配额（`maxElements`）——只有能点/能输入的元素才算。 */
  let refBudget = maxElements
  /**
   * 「遍历了多少个元素」的上限 —— 防的是整页几万个节点的极端页面。
   *
   * 与下面 `lineBudget` 分开：这个是**遍历成本**，不是输出量。不分开的话，
   * 一个 200 行的表格（每行 1 个 tr + 3 个 td = 4 个节点 = 800）就把预算
   * 吃光，表格下面那个「翻到下一页」按钮连编号带名字一起消失（实测）。
   */
  let visitBudget = maxElements * 40
  /** 「输出了多少行」的上限 —— 这才是模型上下文真正的开销。 */
  let lineBudget = maxElements * 4
  let textBudget = maxText
  let truncated = false
  /**
   * 递归深度上限（防爆栈）。
   *
   * 40 太紧：SPA 里层层包 `<div>` 的页面几十上百层很常见，实测 800 层的
   * 页面会在第 40 层就停掉、整页内容全丢（连 `deep` 那个按钮都不在树里）。
   * 200 够覆盖任何正常页面，同时把最坏情况钉死（栈溢出在 ~1000 层以上）。
   */
  const MAX_DEPTH = 200

  /**
   * 这段文字是不是「已经说过了」——跟它所属节点的名字重合度太高。
   *
   * 不判这一条，`tab "全部"` 下面会再挂一个 `- text: 全部`（实测过）：
   * 名字本来就是从这段文字推出来的，再列一遍纯属浪费上下文。
   * 规则照 Playwright 的 `textContributesInfo`：去掉与名字重合的那一段后，
   * 剩下的有效字符不到原来的 10% 就不算信息。
   */
  const textAddsInfo = (parentName: string, text: string): boolean => {
    if (!text) return false
    if (!parentName) return true
    // 先比一眼再决定要不要走动态规划：这段文字就是名字（或名字的开头/结尾）
    // 的话，它显然「已经在名字里说过了」。
    //
    // 这一步必须在长度短路**之前**：`rawName` 放宽到 4000 字之后，
    // `parentName.length > 200` 那条会把去重整个废掉 —— 实测
    // `<h2>甲×201</h2><p>乙×50</p>` 在 300 字预算下，201 字的标题把预算吃光、
    // 后面的段落一个字都不输出（200 字的标题就是对的，卡在阈值下沿一个字）。
    if (text === parentName) return false
    if (parentName.indexOf(text) >= 0) return false
    if (text.indexOf(parentName) >= 0) return true
    if (text.length > 200 || parentName.length > 200) return true
    // 最长公共子串（动态规划，短字符串够用）
    let best = 0
    let prev = new Array(parentName.length + 1).fill(0) as number[]
    for (let i = 1; i <= text.length; i++) {
      const cur = new Array(parentName.length + 1).fill(0) as number[]
      for (let j = 1; j <= parentName.length; j++) {
        if (text[i - 1] === parentName[j - 1]) {
          cur[j] = prev[j - 1] + 1
          if (cur[j] > best) best = cur[j]
        }
      }
      prev = cur
    }
    if (!best) return true
    return text.length - best > text.length * 0.1
  }

  /** 取一段文字并扣掉预算；返回能输出的那一截（可能为空）。 */
  const takeText = (value: string, cap: number): string => {
    if (textBudget <= 0) {
      // 预算没了但还有文字要输出：这是「被截断」——不标记的话模型看到的
      // 是一个没有名字的按钮，还以为是页面本来就这样（实测 75 行表格
      // 就有 13 行没有名字）。
      if (value) truncated = true
      return ''
    }
    const room = Math.min(textBudget, cap)
    const out = value.slice(0, room)
    if (out.length < value.length) truncated = true
    textBudget -= out.length
    return out
  }

  const pushText = (depth: number, value: string, parentName = ''): void => {
    if (textBudget <= 0) return
    const trimmed = value.replace(/\s+/g, ' ').trim()
    if (!trimmed) return
    if (!textAddsInfo(parentName, trimmed)) return
    const slice = takeText(trimmed, 200)
    if (!slice) return
    lines.push('  '.repeat(depth) + '- text: ' + slice)
  }

  const visit = (el: Element, depth: number): void => {
    if (depth > MAX_DEPTH) {
      truncated = true
      return
    }
    if (visitBudget <= 0) {
      truncated = true
      return
    }
    visitBudget -= 1
    const style = window.getComputedStyle(el)
    if (isIgnored(el, style)) return

    const role = roleOf(el)
    const box = hasBox(el)
    const pointerNone = style.pointerEvents === 'none'
    const tabindex = el.getAttribute('tabindex')
    const focusable = tabindex !== null && Number(tabindex) >= 0
    // 能点/能输入：交互角色、自己可聚焦，或者是个没有角色的 cursor:pointer
    // 元素（`<div onclick=...>` 这种自己就是控件的行）。
    //
    // **cursor:pointer 只对「整条链上最外层那一个」算数。** 它是继承属性：
    // 容器上一设，里面每个 `<p>`/`<h2>`/`<span>` 的 computed cursor 都变成
    // pointer。实测 `<div style="cursor:pointer"><span>A</span><span>¥</span>
    // …</div>`（列表页最常见的写法）每个 span 都拿到编号，50 行就把 200 个
    // 编号吃光，底部「加载更多」按钮拿不到编号、模型点不到。
    //
    // 三个条件一起：
    //  - **没有角色**：`<button>` 那种本来就有角色，走 `INTERACTIVE_ROLES`。
    //  - **祖先里没有可点区域**（`hasPointerAncestor`）：有就说明它是那个
    //    可点区域里的内容。这条覆盖了 `<div style=cursor:pointer><span><p>
    //    段落</p></span></div>`（中间隔了一层无角色 span）这种 `hasRoleChild`
    //    只看直接子元素漏掉的情况。
    //  - **里面没有带角色的子元素**（`hasRoleChild`）：
    //    `<div style="cursor:pointer"><p>段落</p></div>` 是个容器，不是控件——
    //    给它编号只会占配额、还可能让模型去点一整块正文。
    const hasRole = !!role && role !== 'presentation' && role !== 'none'
    const pointerClickable = !hasRole && style.cursor === 'pointer'
      && !hasPointerAncestor(el) && !hasRoleChild(el)
    const clickable = box && !pointerNone
      && (INTERACTIVE_ROLES[role] === true || focusable || pointerClickable)

    // 没有角色、也没有名字的容器：不单独占一行，把它的孩子提上来。
    // 但一个「能点/能聚焦」的容器要留一行并给编号——否则
    // `<div tabindex="0" onclick=...>` 这种自己就是控件的 div 会被当透明
    // 容器穿过去，模型拿不到编号也就点不到它。
    const transparent = !role || role === 'presentation' || role === 'none'
    const keepAsControl = transparent && clickable

    if (transparent && !keepAsControl) {
      // 深度要 +1：透明容器把 depth 原样传下去的话，`depth > MAX_DEPTH`
      // 永远碰不到——1800 层 `<div>` 链会一路递归到栈溢出（实测 20 秒后
      // 整页崩溃）。顺带让「深嵌套」这件事在树里也体现出来。
      visitChildren(el, depth + 1)
      return
    }

    // 可点 div 自己的名字也要取（`<div style=cursor:pointer aria-label="点我
    // 打开详情">` 之前输出成没有名字的 generic）。传 'generic' 是因为
    // NAME_FROM_CONTENT 里没有它——内容不会被当名字，只有 aria-label / title
    // 会进来，正是想要的。
    const rawName = nameOf(el, keepAsControl ? 'generic' : role)
    // 名字与正文共用一份「可见文字」预算（名字不设限的话，一个 aria-label
    // 写几千字的页面就能把上下文灌满——实测 200 个这样的按钮输出 20 万字符）。
    // 只有真要输出这一行时才扣：透明容器的名字扣了却永不输出，等于白吃预算。
    //
    // 名字从正文推出来的那种（`<h2>200 字</h2>` 的 name 就是那 200 字），
    // 不能再把同一段文字当「正文」扣一次——那是同一个内容，只该花一份预算。

    // 配额检查要在取名字**之前**：先扣了 120 字预算再发现「这个元素拿不到
    // 编号、整行都不输出」，那 120 字就白扣了（实测 5 个长 aria-label 按钮
    // 就能把后面的正文预算吃光，整段文章没有文字）。
    if (clickable) {
      if (refBudget <= 0) {
        truncated = true
        return
      }
      refBudget -= 1
    }
    // 交互元素不占 lineBudget：它已经有 refBudget 管着了。不这样分，一个
    // 200 行的表格（每行 1 个 tr + 3 个 td = 4 行）就把行配额吃光，表格下面
    // 那个「翻到下一页」按钮连编号带名字一起消失（实测）。
    if (!clickable) {
      if (lineBudget <= 0) {
        truncated = true
        return
      }
      lineBudget -= 1
    }

    const name = rawName ? takeText(rawName, NAME_MAX) : ''

    const bits: string[] = [keepAsControl ? 'generic' : role]
    if (name) bits.push(JSON.stringify(name))
    const selectedFlag = el.getAttribute('aria-selected') === 'true'
      || (role === 'option' && (el as HTMLOptionElement).selected === true)
    if (selectedFlag) bits.push('[selected]')
    if (el.getAttribute('aria-expanded') === 'true') bits.push('[expanded]')
    const ariaChecked = el.getAttribute('aria-checked')
    const nativeChecked = (el as HTMLInputElement).checked === true
    if (ariaChecked === 'true' || (nativeChecked && (role === 'checkbox' || role === 'radio'))) bits.push('[checked]')
    if (ariaChecked === 'mixed') bits.push('[checked=mixed]')
    if (el.getAttribute('aria-disabled') === 'true' || (el as HTMLInputElement).disabled === true) bits.push('[disabled]')
    if (role === 'heading') {
      const tag = el.tagName.toLowerCase()
      if (tag.length === 2 && tag[0] === 'h') bits.push('[level=' + tag[1] + ']')
      else if (el.getAttribute('aria-level')) bits.push('[level=' + el.getAttribute('aria-level') + ']')
    }
    if (el.tagName.toLowerCase() === 'a') {
      const href = el.getAttribute('href')
      if (href) bits.push('/url: ' + href.slice(0, 120))
    }
    if ((el as HTMLInputElement).value && (role === 'textbox' || role === 'searchbox' || role === 'combobox' || role === 'spinbutton')) {
      bits.push('value=' + JSON.stringify(String((el as HTMLInputElement).value).slice(0, 120)))
    }
    if (role === 'textbox' || role === 'searchbox') {
      const ph = el.getAttribute('placeholder')
      if (ph) bits.push('/placeholder: ' + ph.slice(0, 80))
    }

    if (clickable) {
      const ref = 'r' + ++refCount
      el.setAttribute(REF, ref)
      bits.push('[ref=' + ref + ']')
    }

    // 只有一个文本孩子、且那段文字不是节点名字本身：并到同一行里。
    // 判重用**没截断的** rawName：名字被截到 120 字后，剩下的字会被当成
    // 「新信息」再列一遍，同一段文字就花了两份预算（实测 `h2` 把 300 字的
    // 预算全吃掉，后面整段正文消失）。
    const onlyText = el.childElementCount === 0 ? (el.textContent || '').replace(/\s+/g, ' ').trim() : ''
    if (onlyText && onlyText !== rawName && textAddsInfo(rawName, onlyText)) {
      const slice = takeText(onlyText, 200)
      lines.push('  '.repeat(depth) + '- ' + bits.join(' ') + (slice ? ': ' + slice : ''))
      return
    }

    lines.push('  '.repeat(depth) + '- ' + bits.join(' '))
    visitChildren(el, depth + 1, rawName)
  }

  const visitChildren = (el: Element, depth: number, parentName = ''): void => {
    // 连续的文字攒成一句再输出：`共 <b>2</b> 条订单。` 是一句话，不是三行
    // （Playwright 也是并成一句的——它那边有 normalizeStringChildren）。
    let run = ''
    const flush = (): void => {
      if (!run) return
      pushText(depth, run, parentName)
      run = ''
    }
    for (let node = el.firstChild; node; node = node.nextSibling) {
      if (visitBudget <= 0) {
        truncated = true
        break
      }
      if (node.nodeType === 3) {
        // 文本节点：名字里已经说过的那段不再重复列（见 textAddsInfo）。
        run += ' ' + (node.nodeValue || '')
        continue
      }
      if (node.nodeType !== 1) continue
      const child = node as Element
      // 没有角色、也不会是控件、也没占地方的一支：它的文字直接并进当前这句。
      // 走 `gatherPlainText` 前先问一句「它有没有可能是控件」——否则一个
      // 可聚焦的 div 会被当成纯文字并掉。
      const plain = gatherPlainText(child, depth + 1)
      if (plain !== null) {
        run += ' ' + plain
        continue
      }
      flush()
      visit(child, depth)
    }
    flush()
  }

  /**
   * 把一支「只有文字、没有角色」的子树整段收下来；里面有带角色的元素时返回 null。
   *
   * 只看一层（不递归）：递归会让同一棵子树被反复扫两遍（外层 `gatherPlainText`
   * 扫一遍、返回 null 后 `visit` 再扫一遍），在深嵌套页面上是平方级
   * （实测 800 层要 287ms，旧快照同页面 2ms）。
   */
  const gatherPlainText = (el: Element, depth: number): string | null => {
    // 太深了就**返回 null**（交给 visit 处理）而不是返回空串：
    // 返回 `''` 会被当成「这一支是纯文字、没有内容」，于是它的整棵子树被
    // 并进当前这句、再也不走 visit —— 深度上限就永远碰不到，800 层的页面
    // 整个树输出为空（实测：depth 200 起 len 0、refCount 0）。
    if (depth > MAX_DEPTH) return null
    const style = window.getComputedStyle(el)
    if (isIgnored(el, style)) return ''
    const r = roleOf(el)
    if (r && r !== 'presentation' && r !== 'none') return null
    // 可聚焦 / 能点：它不是「纯文字」，得留一行拿编号。
    const tabindex = el.getAttribute('tabindex')
    if (tabindex !== null && Number(tabindex) >= 0) return null
    if (hasBox(el) && style.pointerEvents !== 'none' && style.cursor === 'pointer') return null
    let out = ''
    for (let node = el.firstChild; node; node = node.nextSibling) {
      if (node.nodeType === 3) {
        out += ' ' + (node.nodeValue || '')
        continue
      }
      if (node.nodeType !== 1) continue
      const child = node as Element
      const childStyle = window.getComputedStyle(child)
      if (isIgnored(child, childStyle)) continue
      const childRole = roleOf(child)
      if (childRole && childRole !== 'presentation' && childRole !== 'none') return null
      const childTab = child.getAttribute('tabindex')
      if (childTab !== null && Number(childTab) >= 0) return null
      if (hasBox(child) && childStyle.pointerEvents !== 'none' && childStyle.cursor === 'pointer') return null
      // 再往下还有嵌套：交给外层 visit 处理（不再递归扫第二遍）。
      if (child.childElementCount > 0) return null
      out += ' ' + (child.textContent || '')
    }
    return out.replace(/\s+/g, ' ').trim()
  }

  if (document.body) visitChildren(document.body, 0)
  if (truncated) lines.push('- (快照已截断：页面还有内容没列出来)')

  return {
    url: location.href,
    title: document.title,
    tree: lines.join('\n'),
    refCount,
  }
}

/**
 * Build the snapshot: `{ url, title, text, elements: [{ ref, role, name, value, checked, disabled }] }`.
 *
 * Serialized and run inside the page.
 */
export function buildSnapshotScript(maxElements: number, maxText: number): string {
  return `(${snapshotInPage.toString()})(${maxElements}, ${maxText})`
}

/**
 * The snapshot function itself. Runs INSIDE the page — see the file header for
 * why it cannot close over anything.
 *
 * 导出只为让单元测试能直接调它（`toString()` 序列化后在页面里跑的那份是同一
 * 个函数体）。测试直接调才能被覆盖率统计到，也才能断言「快照里到底有什么」。
 */
export function snapshotInPage(maxElements: number, maxText: number): {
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
} {
  const REF = 'data-clawbench-ref'
  // Clear the previous snapshot's markers: refs are positional and must not
  // accumulate across snapshots.
  document.querySelectorAll('[' + REF + ']').forEach((el) => el.removeAttribute(REF))

  const INTERACTIVE = [
    'a[href]',
    'button',
    'input',
    'select',
    'textarea',
    '[role="button"]',
    '[role="link"]',
    '[role="textbox"]',
    '[role="checkbox"]',
    '[role="combobox"]',
    '[contenteditable="true"]',
  ].join(',')

  const elements: Array<{
    ref: string
    role: string
    name: string
    value?: string
    checked?: boolean
    disabled?: boolean
  }> = []

  let n = 0
  for (const el of Array.from(document.querySelectorAll(INTERACTIVE))) {
    if (n >= maxElements) break
    const html = el as HTMLElement
    // Skip anything invisible: a hidden button cannot be clicked, and offering
    // it makes the model try again and again.
    const rect = html.getBoundingClientRect()
    const style = window.getComputedStyle(html)
    if (rect.width === 0 && rect.height === 0) continue
    if (style.visibility === 'hidden' || style.display === 'none') continue

    const tag = html.tagName.toLowerCase()
    let role = 'element'
    if (tag === 'a') role = 'link'
    else if (tag === 'button') role = 'button'
    else if (tag === 'select') role = 'select'
    else if (tag === 'textarea') role = 'textbox'
    else if (tag === 'input') {
      const type = (html as HTMLInputElement).type
      if (type === 'checkbox' || type === 'radio') role = type
      else if (type === 'submit' || type === 'button' || type === 'reset') role = 'button'
      else role = 'textbox'
    } else if (html.getAttribute('role')) role = html.getAttribute('role') as string
    else if (html.isContentEditable) role = 'textbox'

    const ref = 'r' + ++n
    html.setAttribute(REF, ref)

    const entry: {
      ref: string
      role: string
      name: string
      value?: string
      checked?: boolean
      disabled?: boolean
    } = {
      ref,
      role,
      name: (html.getAttribute('aria-label') || html.textContent || html.getAttribute('placeholder') || '').trim().slice(0, 120),
    }

    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      const value = (html as HTMLInputElement).value
      if (value) entry.value = String(value).slice(0, 120)
      if ((html as HTMLInputElement).type === 'checkbox' || (html as HTMLInputElement).type === 'radio') {
        entry.checked = !!(html as HTMLInputElement).checked
      }
      if ((html as HTMLInputElement).disabled) entry.disabled = true
    }
    elements.push(entry)
  }

  // Visible text: body innerText excludes hidden nodes, which is what the model
  // should read. Cap it — a long article would flood one tool result.
  const text = ((document.body && (document.body as HTMLElement).innerText) || '').trim().slice(0, maxText)

  return {
    url: location.href,
    title: document.title,
    text,
    elements,
  }
}

/** Click the element with the given ref. */
export function clickScript(ref: string): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ' + ${JSON.stringify(ref)} + '（页面可能变了，请重新取快照）' }
    el.scrollIntoView({ block: 'center' })
    const rect = el.getBoundingClientRect()
    const opts = { bubbles: true, cancelable: true, view: window, clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2 }
    el.dispatchEvent(new MouseEvent('mouseover', opts))
    el.dispatchEvent(new MouseEvent('mousedown', opts))
    el.dispatchEvent(new MouseEvent('mouseup', opts))
    el.dispatchEvent(new MouseEvent('click', opts))
    return { ok: true }
  })()`
}

/** Fill an input with text (and optionally press Enter). */
export function typeScript(ref: string, text: string, submit: boolean): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ' + ${JSON.stringify(ref)} + '（页面可能变了，请重新取快照）' }
    el.scrollIntoView({ block: 'center' })
    if (el.isContentEditable) {
      el.textContent = ${JSON.stringify(text)}
    } else {
      // The native setter: React/Vue's controlled inputs ignore a plain
      // \`.value =\` (their value tracker sees no change and reverts it).
      const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
      const setter = Object.getOwnPropertyDescriptor(proto, 'value')
      if (setter && setter.set) setter.set.call(el, ${JSON.stringify(text)})
      else el.value = ${JSON.stringify(text)}
    }
    el.dispatchEvent(new Event('input', { bubbles: true }))
    el.dispatchEvent(new Event('change', { bubbles: true }))
    ${submit ? `el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    el.dispatchEvent(new KeyboardEvent('keyup', { key: 'Enter', bubbles: true, cancelable: true }))` : ''}
    return { ok: true }
  })()`
}

/** Press a key in the page. */
export function pressScript(key: string): string {
  return `(() => {
    const key = ${JSON.stringify(key)}
    const target = document.activeElement || document.body
    const opts = { key, bubbles: true, cancelable: true }
    target.dispatchEvent(new KeyboardEvent('keydown', opts))
    target.dispatchEvent(new KeyboardEvent('keyup', opts))
    return { ok: true }
  })()`
}

/** Scroll the page, or bring an element into view. */
export function scrollScript(direction: string, ref: string): string {
  return `(() => {
    const ref = ${JSON.stringify(ref)}
    if (ref) {
      const el = document.querySelector('[${REF_ATTR}="' + ref + '"]')
      if (!el) return { ok: false, error: '找不到元素 ' + ref }
      el.scrollIntoView({ block: 'center' })
      return { ok: true }
    }
    const down = ${JSON.stringify(direction)} !== 'up'
    window.scrollBy(0, down ? window.innerHeight * 0.8 : -window.innerHeight * 0.8)
    return { ok: true }
  })()`
}

/** Format a snapshot as the text the model reads. */export function formatSnapshot(snap: {
  url: string
  title: string
  text: string
  elements: Array<{ ref: string; role: string; name: string; value?: string; checked?: boolean; disabled?: boolean }>
}): string {
  const lines = [`url: ${snap.url}`, `title: ${snap.title}`]
  if (snap.text) lines.push(`text: ${snap.text}`)
  if (snap.elements.length) {
    lines.push('elements:')
    for (const el of snap.elements) {
      const bits = [`  ${el.ref}`, el.role, JSON.stringify(el.name)]
      if (el.value) bits.push(`value=${JSON.stringify(el.value)}`)
      if (el.checked !== undefined) bits.push(el.checked ? 'checked' : 'unchecked')
      if (el.disabled) bits.push('disabled')
      lines.push(bits.join('  '))
    }
  }
  return lines.join('\n')
}

/**
 * 在目标元素上闪一下高亮框：让用户看见「AI 刚才是点了这里」。
 *
 * 只画一个绝对定位的空心框、1.2 秒后自己摘掉——不改元素自身的样式（改
 * outline 会在动画结束后残留，或者被站点自己的样式覆盖掉）。位置用
 * `position: fixed` 跟着视口，页面滚动时框会跟着错位，但 1.2 秒内无妨。
 *
 * 顺带把「命中框」的坐标返回给调用方，测试与将来的录制都用得上。
 */
export function highlightScript(ref: string): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false }
    const rect = el.getBoundingClientRect()
    const box = document.createElement('div')
    box.setAttribute('data-clawbench-highlight', '')
    box.style.cssText = [
      'position: fixed',
      'left: ' + rect.left + 'px',
      'top: ' + rect.top + 'px',
      'width: ' + rect.width + 'px',
      'height: ' + rect.height + 'px',
      'border: 2px solid #3b82f6',
      'border-radius: 4px',
      'background: rgba(59, 130, 246, 0.12)',
      'pointer-events: none',
      'z-index: 2147483647',
      'transition: opacity 0.3s ease',
    ].join(';')
    document.documentElement.appendChild(box)
    setTimeout(() => {
      box.style.opacity = '0'
      setTimeout(() => box.remove(), 350)
    }, 900)
    return { ok: true }
  })()`
}

/**
 * 装一个页面内的错误收集器：把 `error` / `unhandledrejection` 记进一个数组，
 * 后面的动作顺手把它读回来。
 *
 * 为什么要它：页面报错时页面上往往**什么都没变**，模型看到快照跟上一张
 * 一模一样，只会反复重试同一个动作。把最近几条错误贴进快照，它才有线索
 * 换个做法。收集器只装一次（用 `__clawbenchErrors` 做幂等标记），并且
 * 只留最近 10 条、每条 300 字。
 */
export function installErrorCollectorScript(): string {
  return `(() => {
    if (window.__clawbenchErrors) return { ok: true, already: true }
    const list = []
    window.__clawbenchErrors = list
    const push = (msg) => {
      try {
        list.push(String(msg).slice(0, 300))
        if (list.length > 10) list.shift()
      } catch (e) { /* 收集器自己不能抛 */ }
    }
    window.addEventListener('error', (e) => {
      push((e.message || 'error') + (e.filename ? ' @ ' + e.filename + ':' + e.lineno : ''))
    })
    window.addEventListener('unhandledrejection', (e) => {
      const r = e.reason
      push('unhandledrejection: ' + (r && r.message ? r.message : r))
    })
    return { ok: true }
  })()`
}

/** 读走页面里收集到的错误（读完清空，避免同一批错误反复出现在每张快照里）。 */
export function drainErrorsScript(): string {
  return `(() => {
    const list = window.__clawbenchErrors
    if (!Array.isArray(list) || list.length === 0) return { errors: [] }
    const out = list.slice()
    list.length = 0
    return { errors: out }
  })()`
}

/** 把收集到的错误拼进快照文本（附在末尾，不影响快照本身的形状）。 */
export function appendErrorsToSnapshot(snapshotText: string, errors: string[]): string {
  if (!errors.length) return snapshotText
  return `${snapshotText}\npage_errors:\n${errors.map((e) => `  - ${e}`).join('\n')}`
}

/**
 * 悬浮：把鼠标「停」在元素上（mouseover / mouseenter / mousemove）。
 *
 * 桌面端现在走协议层的真实鼠标移动；这几个脚本只留给安卓（以及没有 CDP
 * 驱动的回退路径）：在页面里派发事件是唯一能做的事，但那只够让「悬停展开
 * 菜单」这类靠 JS 监听器显形的页面动一下，做不了真正的 :hover 样式。
 */
export function hoverScript(ref: string): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ' + ${JSON.stringify(ref)} }
    el.scrollIntoView({ block: 'center' })
    const r = el.getBoundingClientRect()
    const opts = { bubbles: true, cancelable: true, view: window, clientX: r.left + r.width / 2, clientY: r.top + r.height / 2 }
    el.dispatchEvent(new MouseEvent('mouseover', opts))
    el.dispatchEvent(new MouseEvent('mouseenter', opts))
    el.dispatchEvent(new MouseEvent('mousemove', opts))
    return { ok: true }
  })()`
}

/**
 * 下拉框：按值或按可见文字选中（多选时全选）。
 *
 * 与填输入框同理——直接改 `.value` 框架不认，所以后头要补 input/change。
 */
export function selectScript(ref: string, values: string[]): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ${ref}' }
    if (el.tagName.toLowerCase() !== 'select') return { ok: false, error: '这个元素不是下拉框' }
    const want = ${JSON.stringify(values)}
    const opts = Array.from(el.options)
    const picked = []
    for (const w of want) {
      const s = String(w)
      const hit = opts.find(o => o.value === s) ||
        opts.find(o => (o.textContent || '').trim() === s.trim()) ||
        opts.find(o => (o.textContent || '').toLowerCase().indexOf(s.toLowerCase()) >= 0)
      if (!hit) {
        return { ok: false, error: '下拉框里没有这一项：' + s + '（可选项：' + opts.map(o => (o.textContent || '').trim()).join(' / ') + '）' }
      }
      picked.push(hit)
    }
    if (!picked.length) return { ok: false, error: '没有给出要选的值' }
    if (!el.multiple) el.value = picked[0].value
    else for (const o of opts) o.selected = picked.indexOf(o) >= 0
    el.dispatchEvent(new Event('input', { bubbles: true }))
    el.dispatchEvent(new Event('change', { bubbles: true }))
    return { ok: true }
  })()`
}

/**
 * 按文字找元素：在快照里挑出「名字里含这段文字」的那个，给它一个新编号。
 *
 * 找到 0 个或 2 个以上都算失败并把候选列出来——「多个匹配就随便挑一个」
 * 是点错地方的开始。
 */
export function findScript(text: string): string {
  return `(() => {
    const q = ${JSON.stringify(text)}
    const want = q.toLowerCase()
    const nodes = Array.from(document.querySelectorAll(
      'a,button,input,select,textarea,[role="button"],[role="link"],[role="textbox"],[role="checkbox"],[role="combobox"],[contenteditable="true"]'
    ))
    const visible = (el) => {
      const r = el.getBoundingClientRect()
      const s = getComputedStyle(el)
      return (r.width > 0 || r.height > 0) && s.visibility !== 'hidden' && s.display !== 'none'
    }
    const nameOf = (el) => (el.getAttribute('aria-label') || el.textContent || el.getAttribute('placeholder') || el.value || '').trim()
    const all = nodes.filter(visible)
    const matches = all.filter(el => nameOf(el).toLowerCase().indexOf(want) >= 0)
    if (!matches.length) {
      const cands = all.map(nameOf).filter(Boolean).slice(0, 20)
      return { ok: false, error: '没找到包含「' + q + '」的元素' + (cands.length ? '，页面上有：' + cands.slice(0, 5).join(' / ') : '') }
    }
    if (matches.length > 1) {
      const names = matches.map(nameOf).filter(Boolean).slice(0, 10)
      return { ok: false, error: '找到 ' + matches.length + ' 个包含「' + q + '」的元素，请说得更具体些：' + names.join(' / ') }
    }
    const el = matches[0]
    el.setAttribute('${REF_ATTR}', 'f1')
    return { ok: true, ref: 'f1' }
  })()`
}

/** browser_evaluate 的结果文字上限（超过就截断并说明）。 */
export const EVALUATE_MAX_TEXT = 8000

/**
 * 在页面里跑一段模型给的脚本（browser_evaluate）。
 *
 * 写法是**把脚本原样拼成一个表达式**（`(${code})`），不调 `eval`——很多站点
 * 的 CSP 禁 eval，那样脚本在真实页面上根本跑不起来。代价是脚本必须是一个
 * 表达式或函数（语句块会得到一句 SyntaxError）。
 *
 * 三条与「裸 eval」不同的：
 *  1. **只交 JSON 能表示的东西**。循环引用直接抛错会让模型以为是脚本写错了，
 *     这里说清是结果序列化不了；DOM 节点 `JSON.stringify` 出来是个 `{}`，
 *     所以单独给出它的标签与文字，不然模型拿到 `{}` 只能瞎猜。
 *  2. **结果封顶**（`EVALUATE_MAX_TEXT`）：一句 `return document.body.innerText`
 *     能把整轮上下文撑爆。
 *  3. **字符串不加引号**：`return document.title` 得到 `标题` 而不是 `"标题"`。
 *
 * 桌面端走 CDP 时传 `awaitPromise: true`（等 Promise 的结果）；安卓端与回退
 * 路径是同步的（`executeJavascript` 拿不到 Promise 的结果），碰到 thenable
 * 必须明说做不到，不能返回一个 `{}` 骗模型。
 */
export function evaluateScript(code: string, ref: string, opts: { awaitPromise?: boolean } = {}): string {
  const wantRef = JSON.stringify(ref)
  const lookup = ref
    ? `  const __el = document.querySelector('[${REF_ATTR}="' + ${wantRef} + '"]')
  if (!__el) return { ok: false, text: '', error: '找不到元素 ' + ${wantRef} + '（页面可能变了，请重新取快照）' }
`
    : ''
  const call = ref ? '__fn(__el)' : '__fn()'
  const settle = opts.awaitPromise
    ? `    if (__v && typeof __v.then === 'function') __v = await __v`
    : `    if (__v && typeof __v.then === 'function') return { ok: false, text: '', error: '安卓端只支持同步脚本（拿不到 Promise 的结果）：先用 browser_wait 等到条件满足，再取结果' }`
  const open = opts.awaitPromise ? '(async function () {' : '(function () {'
  // 函数要一个参数却没给 ref：调用时那个参数是 undefined，模型看到的会是一句
  // 「Cannot read properties of undefined」——与真正的原因无关。这里提前说清。
  const missingRef = ref
    ? ''
    : `    if (__v.length > 0) return { ok: false, text: '', error: '这个函数要一个元素参数，但没传 ref（传了 ref 才会把快照里那个元素交给它）' }
`
  return `${open}
${lookup}  let __v
  try {
    __v = (${code})
    if (typeof __v === 'function') {
      const __fn = __v
${missingRef}      __v = ${call}
    }
${settle}
  } catch (e) {
    return { ok: false, text: '', error: '脚本执行出错：' + (e && e.message ? e.message : String(e)) }
  }
  if (__v && __v.nodeType === 1) {
    return { ok: true, text: '<' + __v.tagName.toLowerCase() + '>' + String(__v.textContent || '').trim().slice(0, 200) + '  （DOM 节点 JSON 化只会是 {}；要它的文字或属性请在脚本里 return 出来）', error: '' }
  }
  let __text
  if (typeof __v === 'string') {
    __text = __v
  } else {
    try {
      __text = JSON.stringify(__v)
    } catch (e) {
      return { ok: false, text: '', error: '结果没法转成 JSON（循环引用？）：' + (e && e.message ? e.message : String(e)) }
    }
  }
  if (__text === undefined) return { ok: true, text: 'undefined（脚本没有 return 出东西）', error: '' }
  if (__text.length > ${EVALUATE_MAX_TEXT}) __text = __text.slice(0, ${EVALUATE_MAX_TEXT}) + '…（结果太长，已截断 ' + (__text.length - ${EVALUATE_MAX_TEXT}) + ' 个字符）'
  return { ok: true, text: __text, error: '' }
})()`
}

/** 等待的参数。 */
export interface WaitOptions {
  mode: string
  text: string
  selector: string
  /** 秒；>0 表示纯等一段时间。 */
  seconds: number
}

/**
 * 等待：文字出现 / 文字消失 / 某元素出现 / 等一段时间。
 *
 * 页面里轮询（每 100ms 看一眼），最多 30 秒。桌面端走协议层的版本更准（能
 * 等请求也停下来）；这个脚本版是安卓与回退路径用的。
 */
export function waitScript(opts: WaitOptions): string {
  const condition = opts.mode === 'textGone'
    ? `(document.body && document.body.innerText || '').indexOf(${JSON.stringify(opts.text)}) < 0`
    : opts.mode === 'selector'
      ? `!!document.querySelector(${JSON.stringify(opts.selector)})`
      : `(document.body && document.body.innerText || '').indexOf(${JSON.stringify(opts.text)}) >= 0`
  const label = opts.mode === 'textGone'
    ? `文字「${opts.text}」消失`
    : opts.mode === 'selector'
      ? `元素 ${opts.selector} 出现`
      : `文字「${opts.text}」出现`
  if (opts.mode === 'time' || opts.seconds > 0) {
    const ms = Math.max(0, Math.min(30000, opts.seconds * 1000))
    return `new Promise((resolve) => setTimeout(() => resolve({ ok: true }), ${ms}))`
  }
  return `new Promise((resolve) => {
    const t0 = Date.now()
    const tick = () => {
      let hit = false
      try { hit = ${condition} } catch (e) { hit = false }
      if (hit) return resolve({ ok: true })
      if (Date.now() - t0 > 30000) return resolve({ ok: false, error: '等了 30 秒还没等到：${label}' })
      setTimeout(tick, 100)
    }
    tick()
  })`
}
