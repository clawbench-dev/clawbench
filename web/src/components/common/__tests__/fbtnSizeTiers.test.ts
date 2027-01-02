import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Two sizes of the rounded-rect button, and one size per container.
 *
 * The rule (design-guide §按钮) is about **what the press does**, not where the
 * button sits:
 *   - `.fbtn--lg` (28dp): the press ends the surface — dialog / drawer footer,
 *     a page's bottom action bar, an empty state's way out.
 *   - `.fbtn` (24dp): an in-place action — settings rows, list rows, cards.
 *
 * A first pass that hung `--lg` by "container class" missed everything that
 * reaches a footer in a less obvious way: `<template v-if="…" #action>` (the
 * attribute order), `<footer>` tags, and cards Teleport-ing their buttons into
 * the dialog footer. It also left a few screens with both sizes on them. This
 * guard scans the source for those shapes instead of trusting a list.
 *
 * jsdom has no CSS engine, so these are source checks — same pattern as
 * fbtnUsageGuard.test.ts. cwd differs between a bare vitest run (web/) and
 * scripts/vitest-run.sh (repo root), so probe both.
 */

function webRoot(): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      readdirSync(join(base, 'src'))
      return join(base, 'src')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error('web/src not found from cwd: ' + process.cwd())
}

function vueFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      if (entry === '__tests__') continue
      vueFiles(full, out)
    } else if (entry.endsWith('.vue')) {
      out.push(full)
    }
  }
  return out
}

const ROOT = webRoot()
const FILES = vueFiles(ROOT)

function rel(file: string): string {
  return file.slice(ROOT.length + 1).replace(/\\/g, '/')
}

function templateOf(sfc: string): string {
  const m = sfc.match(/<template>([\s\S]*)<\/template>/)
  return m ? m[1] : ''
}

/** Strip comments so a commented-out button is not counted. */
function stripComments(text: string): string {
  return text.replace(/<!--[\s\S]*?-->/g, '')
}

/** The inner text of every `<template … #slotName …>…</template>` block. */
function slotBlocks(sfc: string, slot: string): string[] {
  const out: string[] = []
  const open = new RegExp(`<template\\b[^>]*\\s#${slot}\\b[^>]*>`, 'g')
  let m: RegExpExecArray | null
  while ((m = open.exec(sfc))) {
    const start = m.index + m[0].length
    let depth = 1
    const scan = /<template\b|<\/template>/g
    scan.lastIndex = start
    let t: RegExpExecArray | null
    let end = start
    while ((t = scan.exec(sfc))) {
      depth += t[0].startsWith('</') ? -1 : 1
      if (depth === 0) {
        end = t.index
        break
      }
    }
    out.push(sfc.slice(start, end))
  }
  return out
}

/** Static `class="…"` of every <button> in a chunk of markup. */
function buttonClasses(markup: string): string[] {
  const out: string[] = []
  const re = /<button\b[^>]*>/g
  let m: RegExpExecArray | null
  while ((m = re.exec(markup))) {
    const c = /\bclass="([^"]*)"/.exec(m[0])
    if (c) out.push(c[1])
  }
  return out
}

/** A bottom action bar: the class names that mark a page's own footer row. */
const BOTTOM_BARS = [
  'detail-actions',
  'meeting-footer',
  'form-footer',
  // 'wf-run-footer' is deliberately NOT here: the workflow run overview's
  // bottom bar was asked to use the small .fbtn tier (24dp) to stay compact.
  'chat-readonly-footer-actions',
  'proxy-footer',
  'settings-page__footer',
  'dlg-actions',
  'ug-footer',
  'detail-footer-row',
  'ad-footer-actions',
  'kcd-footer',
  'detail-footer',
  'market-detail__footer',
  'create-agent-wizard__actions',
  'mail-compose__actions',
  'si-footer',
  // Settings panels: their action row lands in the settings page's persistent
  // footer (Teleport), so it is that page's bottom bar.
  'group-panel__save-row',
  'settings-agent-detail__actions',
  'harness-detail__actions',
  'settings-agents-index__actions',
  'settings-harnesses-index__actions',
  'mcp-footer-actions',
  'market-section__actions',
  'skills-discovered__actions',
]

/** Inner markup of a `<div … class="…bottomBar…">` / `<footer …>` block. */
function barBlocks(sfc: string): string[] {
  const out: string[] = []
  const open = new RegExp(
    // `(?![\w-])` — `__actions` must not also match the per-row
    // `__actions-row` class (a row's buttons are small, not a bottom bar).
    `<((?:div|footer|section))\\b[^>]*\\bclass="[^"]*\\b(?:${BOTTOM_BARS.join('|')})(?![\w-])[^"]*"[^>]*>`,
    'g',
  )
  let m: RegExpExecArray | null
  while ((m = open.exec(sfc))) {
    const tag = m[1]
    const start = m.index + m[0].length
    let depth = 1
    const scan = new RegExp(`<${tag}\\b|</${tag}>`, 'g')
    scan.lastIndex = start
    let t: RegExpExecArray | null
    let end = start
    while ((t = scan.exec(sfc))) {
      depth += t[0].startsWith('</') ? -1 : 1
      if (depth === 0) {
        end = t.index
        break
      }
    }
    out.push(sfc.slice(start, end))
  }
  return out
}

const isFbtn = (cls: string) => /\bfbtn\b/.test(cls)
const isLarge = (cls: string) => /\bfbtn--lg\b/.test(cls)

describe('the two button sizes are pinned to the press, not the place', () => {
  it('every .fbtn in a #footer slot is the large size', () => {
    const offenders: string[] = []
    for (const file of FILES) {
      const tpl = stripComments(templateOf(readFileSync(file, 'utf8')))
      for (const block of slotBlocks(tpl, 'footer')) {
        for (const cls of buttonClasses(block)) {
          if (isFbtn(cls) && !isLarge(cls)) offenders.push(`${rel(file)} → ${cls}`)
        }
      }
    }
    expect(offenders, 'a dialog / drawer footer button must be .fbtn--lg').toEqual([])
  })

  it('every .fbtn in an empty-state #action slot is the large size', () => {
    const offenders: string[] = []
    for (const file of FILES) {
      const tpl = stripComments(templateOf(readFileSync(file, 'utf8')))
      for (const block of slotBlocks(tpl, 'action')) {
        for (const cls of buttonClasses(block)) {
          if (isFbtn(cls) && !isLarge(cls)) offenders.push(`${rel(file)} → ${cls}`)
        }
      }
    }
    expect(offenders, 'an empty-state primary button must be .fbtn--lg').toEqual([])
  })

  it('every .fbtn in a page bottom action bar is the large size', () => {
    const offenders: string[] = []
    for (const file of FILES) {
      const tpl = stripComments(templateOf(readFileSync(file, 'utf8')))
      for (const block of barBlocks(tpl)) {
        for (const cls of buttonClasses(block)) {
          if (isFbtn(cls) && !isLarge(cls)) offenders.push(`${rel(file)} → ${cls}`)
        }
      }
    }
    expect(offenders, 'a bottom action bar button must be .fbtn--lg').toEqual([])
  })

  it('cards that Teleport their buttons into the dialog footer use the large size', () => {
    const offenders: string[] = []
    for (const file of FILES) {
      const src = readFileSync(file, 'utf8')
      if (!/:\s*to="footerEl/.test(src)) continue
      for (const cls of buttonClasses(stripComments(templateOf(src)))) {
        if (isFbtn(cls) && !isLarge(cls)) offenders.push(`${rel(file)} → ${cls}`)
      }
    }
    expect(offenders, 'a card whose buttons land in the dialog footer must be .fbtn--lg').toEqual([])
  })

  it('no container mixes the two sizes', () => {
    // The innermost element that directly holds both a large and a small .fbtn
    // is a container that decided nothing: one row must read as one size, and
    // the primary/secondary split is the colour, not the height.
    const offenders: string[] = []
    for (const file of FILES) {
      const tpl = stripComments(templateOf(readFileSync(file, 'utf8')))
      const tagRe = /<(\/?)([A-Za-z][\w.-]*)((?:"[^"]*"|'[^']*'|[^>"'])*?)(\/?)>/g
      const stack: Array<{ cls: string; line: number; classes: string[] }> = []
      let m: RegExpExecArray | null
      while ((m = tagRe.exec(tpl))) {
        const [, closing, name, attrs, selfClose] = m
        if (closing) {
          const node = stack.pop()
          if (!node) continue
          const large = node.classes.some((c) => isFbtn(c) && isLarge(c))
          const small = node.classes.some((c) => isFbtn(c) && !isLarge(c))
          if (large && small) {
            offenders.push(`${rel(file)}:${node.line} <${name} class="${node.cls}">`)
          }
          continue
        }
        if (name.toLowerCase() === 'button') {
          const c = /\bclass="([^"]*)"/.exec(attrs)
          if (c && stack.length) stack[stack.length - 1].classes.push(c[1])
        }
        if (selfClose) continue
        const c = /\bclass="([^"]*)"/.exec(attrs)
        stack.push({
          cls: c ? c[1] : '',
          line: tpl.slice(0, m.index).split('\n').length,
          classes: [],
        })
      }
    }
    expect(offenders, 'one row / one bar is one size: no container may mix .fbtn and .fbtn--lg').toEqual([])
  })
})
