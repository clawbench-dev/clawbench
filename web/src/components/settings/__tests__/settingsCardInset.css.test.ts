import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 设置卡片里的整块内容，左右必须有 16dp 留白 —— 而这件事只能靠一条守卫保证。
 *
 * 反复出过的问题：设置页的卡片里放的不是一行 `SettingsItem`，而是一整块手写
 * 组件（settingsFieldMap 的 `cardBody`：模型提供商 / MCP / 技能 / 知识库 /
 * 辅助模型 / 工具…）。`.settings-card__body` **自己没有任何内边距**（它刻意是 0，
 * 好让 `SettingsItem` 行自己铺满卡片、由行来内缩），所以这类组件的根元素必须
 * 自己写
 *
 *     padding: var(--space-6) var(--space-7);
 *
 * 忘了写的那一个，正文就顶着卡片左右边缘。同一个毛病先后出现在
 * HelperModelSetting、ToolsTranslateSetting、ToolsScreenshotSetting、
 * ProjectsSetting、SkillsDiscoveredSetting 上 ——「辅助模型」那是最近一次
 * （用户截图：条目左右没有边距，和别的设置页对不齐）。
 *
 * 之前是靠"作者记得写"（MCPSetting / ProviderSetting / EnterpriseLoginSetting
 * 的注释里都写着 "match the 16px inset"）。这条守卫把「记得写」变成「不写就红」：
 *
 *  1. `cardBody` 组件的**根规则**必须声明左右 padding（`--space-7`）；
 *  2. 这份名单**从字段表里扫出来**，不是手抄的 —— 新增 cardBody 自动纳入，
 *     不会因为忘了登记而永远绿灯；
 *  3. 万一将来把留白搬到卡片上（`.settings-card__body > :not(.settings-item)`），
 *     这条守卫会红，提醒你把这里一起改 —— 两种方案不能同时成立，否则叠成 32dp。
 */

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

/** 一个 .vue 可以有多个 `<style>` 块，全部拼起来看（design-guide 提醒过）。 */
function styleBlocks(sfc: string): string[] {
  return [...sfc.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)].map((m) => stripComments(m[1]))
}

/** 模板里第一个 `class="…"` 的第一个类名 = 根元素。 */
function rootClass(sfc: string): string | null {
  const tpl = sfc.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? ''
  const m = tpl.match(/class="([^"]+)"/)
  return m ? m[1].split(/\s+/)[0] : null
}

function normalize(p: string): string {
  const parts: string[] = []
  for (const seg of p.split('/')) {
    if (seg === '.' || seg === '') continue
    if (seg === '..') parts.pop()
    else parts.push(seg)
  }
  return parts.join('/')
}

/** 字段表里所有 `cardBody` 组件的路径（相对 `web/`）。 */
function cardBodyPaths(): string[] {
  const out: string[] = []
  const pluginGlob = import.meta.glob('../../../plugins/*/settings.ts')
  const sources = [
    'src/components/settings/settingsFieldMap.ts',
    ...Object.keys(pluginGlob).map((k) => normalize(k.replace(/^(\.\.\/)+/, 'src/'))),
  ]
  for (const src of sources) {
    const text = readWebFile(src)
    const dir = src.slice(0, src.lastIndexOf('/'))
    for (const m of text.matchAll(/cardBody:\s*\{\s*load:\s*\(\)\s*=>\s*import\('([^']+)'\)/g)) {
      const spec = m[1]
      out.push(spec.startsWith('.') ? normalize(`${dir}/${spec}`) : spec.replace(/^@\//, 'src/'))
    }
  }
  return [...new Set(out)]
}

/** 某条选择器的声明块（取第一个匹配）。 */
function ruleFor(css: string, selector: string): string | null {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const m = css.match(new RegExp(`(?:^|\\})\\s*${escaped}\\s*\\{([^}]*)\\}`))
  return m ? m[1] : null
}

/**
 * 某个 class 的"有效内边距"：按"选择器的最后一个复合选择器"认，不看整串相等。
 * 这是 settingsControls.css.test.ts 已经踩过一次的同一条教训 ——
 * `.wallpaper-setting > .settings-item`、`.a .b:hover` 这种带限定词的写法
 * 同样算数，只认整串相等会让守卫对这些页面全绿（也就是等于没查）。
 */
function horizontalPaddingFor(css: string, cls: string): string | null {
  let found: string | null = null
  for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    const selectors = m[1].split(',')
    const hit = selectors.some((sel) => {
      const last = sel.trim().split(/\s+|>/).pop() ?? ''
      return last === `.${cls}` || last === `.${cls}:hover`
    })
    if (!hit) continue
    if (hasHorizontalPadding(m[2])) found = m[2]
  }
  return found
}

/** 声明块里有没有左右（横向）内边距，且用的是那一个 16dp 值。 */
function hasHorizontalPadding(decls: string): boolean {
  if (/padding-left\s*:/.test(decls) || /padding-right\s*:/.test(decls)) return true
  const shorthand = decls.match(/padding\s*:\s*([^;]+)/)
  if (!shorthand) return false
  const parts = shorthand[1].trim().split(/\s+/)
  // 单值写法四个方向一样，横向也一样（`.projects-empty` 的 `padding: var(--space-7)`）。
  if (parts.length === 1) return true
  // 两/三/四值写法：横向分量是第 2 个（两值时）或第 2 个（四值时）—— 只要
  // 第二个不是 0 就算内缩了。`padding: var(--space-2) 0` 这种横向是 0，不算。
  return parts[1] !== '0' && parts[1] !== '0px'
}

/**
 * 模板里某个元素的第一层子元素各自用了哪些 class（去重的第一个类名）。
 * 不传 `parent` 时取根元素。
 *
 * 注意：这里只认**起始标签**，而且必须先把 `<template>` 里的注释去掉 ——
 * 注释里常出现 `.settings-item` 之类的字样（"match the 16px inset"），
 * 不删注释的话会把注释当成元素。
 */
function directChildClasses(sfc: string, parent?: string): string[] {
  const rawTpl = sfc.match(/<template>([\s\S]*?)<\/template>/)?.[1] ?? ''
  const tpl = rawTpl.replace(/<!--[\s\S]*?-->/g, '')
  const startMatch = parent
    ? tpl.match(new RegExp(`<[A-Za-z][\\w-]*[^>]*class="[^"]*\\b${parent}\\b`))
    : tpl.match(/<[A-Za-z][\w-]*[^>]*\sclass="/)
  if (!startMatch || startMatch.index === undefined) return []
  const start = startMatch.index
  const out: string[] = []
  // 从起始标签之后开始扫，跳过起始标签自己的 class。
  const firstGt = tpl.indexOf('>', start)
  const tagRe = /<(\/?)([A-Za-z][\w-]*)([^>]*?)(\/?)>/g
  tagRe.lastIndex = firstGt + 1
  let depth = 1
  let m: RegExpExecArray | null
  while ((m = tagRe.exec(tpl))) {
    const closing = m[1] === '/'
    if (closing) {
      depth--
      if (depth === 0) break
      continue
    }
    if (depth === 1) {
      const cls = m[3].match(/\sclass="([^"]+)"/)
      if (cls) out.push(cls[1].split(/\s+/)[0])
    }
    if (m[4] !== '/') depth++
  }
  return [...new Set(out)]
}

/** 这个 class 有没有把左右各内缩 16dp（根规则或任意一条命中它的规则都算）。 */
function insetsAt(css: string, cls: string): boolean {
  const decls = horizontalPaddingFor(css, cls)
  if (!decls || !hasHorizontalPadding(decls)) return false
  // 两种写法都算 16dp：`var(--space-7)`（行内边距的通用值），或骨架屏的
  // `--panel-skeleton-inset: calc(16 * var(--dp))`（见 PanelSkeleton 那条约定）。
  return /var\(--space-7\)/.test(decls) || /--panel-skeleton-inset|calc\(16 \* var\(--dp\)\)/.test(decls)
}

/**
 * 骨架屏占位的容器：它自己横向 0 是对的 —— PanelSkeleton 原语按
 * `--panel-skeleton-inset` 给每一行内缩，容器再加一层就会让骨架比真实行更缩。
 * 新增这类容器时加到这里（同 panelSkeletonInsetCalibration.test.ts 的思路）。
 */
const skeletonSurfaces = new Set(['projects-skeleton'])

describe('settings card bodies carry the row inset (16dp) on their root', () => {
  it('finds the cardBody components from the field tables, not a hand-kept list', () => {
    const paths = cardBodyPaths()
    // 名单是扫出来的：少于 5 个说明 glob / 正则已经悄悄失效，下面的检查等于没跑。
    expect(paths.length).toBeGreaterThanOrEqual(5)
    for (const p of paths) {
      expect(() => readWebFile(p), `${p} must exist`).not.toThrow()
    }
  })

  it('every cardBody keeps its content off the card edge by 16dp', () => {
    const offenders: string[] = []
    for (const p of cardBodyPaths()) {
      const sfc = readWebFile(p)
      const root = rootClass(sfc)
      if (!root) {
        offenders.push(`${p}: 找不到根元素的 class（守卫无法判断）`)
        continue
      }
      const css = styleBlocks(sfc).join('\n')
      const decls = horizontalPaddingFor(css, root)
      // 合格的三种形状（设置页里都真实存在）：
      //  a) 根元素自己内缩 —— 绝大多数（MCPSetting / ProviderSetting /
      //     HelperModelSetting / KbSetting…）。
      //  b) 根元素不内缩，但**每个直接子元素**都内缩 —— 墙纸页的第一层全是
      //     `.settings-item` 行。
      //  c) 根元素不内缩，第一层是"列表"容器（自身 0），内缩落在**每个行**上 ——
      //     项目列表（`.projects-row`）、已发现技能（`.skills-item`）。
      if (decls && hasHorizontalPadding(decls)) {
        if (!/var\(--space-7\)/.test(decls)) {
          offenders.push(
            `${p}: .${root} 的左右内边距不是 var(--space-7)（16dp），和同页的 SettingsItem 行对不齐`,
          )
        }
        continue
      }
      const children = directChildClasses(sfc)
      const uninset = children.filter((c) => {
        if (insetsAt(css, c)) return false
        // 骨架屏占位：它的左右内缩由 PanelSkeleton 原语按
        // `--panel-skeleton-inset` 自己给（那正是它存在的意义），容器横向为 0 是对的。
        if (skeletonSurfaces.has(c)) return false
        // 下层：这个容器的每个子块也得内缩（c 那层容器自己可以是 0）。
        const grandChildren = directChildClasses(sfc, c)
        return !(grandChildren.length > 0 && grandChildren.every((g) => insetsAt(css, g)))
      })
      if (children.length === 0 || uninset.length > 0) {
        offenders.push(
          `${p}: .${root} 没有左右内边距，第一层也没有全部自带 16dp` +
            (uninset.length ? `（缺：${uninset.map((c) => '.' + c).join(', ')}）` : ''),
        )
      }
    }
    expect(
      offenders,
      'cardBody 必须让内容离卡片左右边 16dp（`.settings-card__body` 刻意是 0）：\n' +
        offenders.join('\n'),
    ).toEqual([])
  })

  // 两种方案互斥：留白要么在卡片上、要么在 cardBody 自己身上。若有人把留白搬进
  // `.settings-card__body > :not(.settings-item)` 却忘了删上面那条，就会叠成 32dp。
  it('does not also inset card children at the card level', () => {
    const cardCss = styleBlocks(readWebFile('src/components/settings/SettingsCard.vue')).join('\n')
    const offenders = [...cardCss.matchAll(/([^{}]+)\{([^}]*)\}/g)]
      .filter(([, selector, decls]) => {
        // 只管"卡片的直接子元素"这类选择器：`:deep(.settings-item)` 那条是行的，
        // 行自己的内边距是另一回事。
        if (!/\.settings-card__body\s*>/.test(selector)) return false
        if (/settings-item/.test(selector)) return false
        return hasHorizontalPadding(decls)
      })
      .map(([, selector]) => selector.trim())
    expect(
      offenders,
      'SettingsCard 不能再给 `.settings-card__body > *` 加横向内边距（会和 cardBody 自己那层叠成 32dp）；' +
        '真要搬到这里，就得同时删掉 cardBody 根规则里的 padding 并改本测试',
    ).toEqual([])
  })
})
