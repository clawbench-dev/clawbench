import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'

/**
 * The `.fbtn` pill family has exactly one spelling and one stylesheet.
 *
 * Two real bugs this pins down:
 *
 *  1. `MailCompose.vue` wrote `fbtn--ghost` / `fbtn--primary` (double hyphen).
 *     Those classes do not exist — the pill variants are single-hyphen — so the
 *     buttons silently fell back to the neutral grey pill and the send button
 *     lost its accent fill. jsdom applies no stylesheets and `vue-tsc` only sees
 *     a string, so nothing caught it.
 *  2. `HttpsNotice.vue` re-declared `.fbtn-sm` in its own scoped block: a second
 *     size for the shared pill, and a scoped rule outranks the shared sheet, so
 *     the one banner drifted from every other pill in the app.
 *
 * Source sniff (no CSS engine in jsdom), same pattern as
 * settingsButtonLanguage.css.test.ts. cwd differs between a bare `vitest` run
 * (web/) and scripts/vitest-run.sh (repo root), so probe both.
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

function stripComments(text: string): string {
  return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
}

function styleBlock(sfc: string): string {
  const m = sfc.match(/<style[^>]*>([\s\S]*?)<\/style>/)
  return m ? stripComments(m[1]) : ''
}

function rel(file: string): string {
  return file.slice(ROOT.length + 1).replace(/\\/g, '/')
}

describe('.fbtn variants are single-hyphen and declared only in the shared sheet', () => {
  it('no component writes a double-hyphen fbtn class (fbtn--primary / fbtn--ghost)', () => {
    const offenders: string[] = []
    for (const file of FILES) {
      const src = stripComments(readFileSync(file, 'utf8'))
      // `.fbtn--lg` is the sanctioned size modifier (same naming as
      // `.icon-btn--lg`); any other double-hyphen token is a typo.
      if (/\bfbtn--(?!lg\b)[a-z]/.test(src)) offenders.push(rel(file))
    }
    expect(offenders, 'use fbtn-primary / fbtn-danger (one hyphen)').toEqual([])
  })

  it('no component declares a new pill variant (appearance on a bare .fbtn* class)', () => {
    // Scoped *layout* overrides (`.share-actions .fbtn { margin-left: auto }`) are
    // fine — they position the shared pill. What must not exist is a second
    // pill shape: appearance (height / padding / border / radius / colour) on a
    // selector that is the pill class itself, i.e. a local `.fbtn-sm`-style
    // variant that outranks the shared sheet.
    const APPEARANCE = /(?:^|;|\s)(height|padding|border|border-radius|background|background-color|color|font-size)\s*:/
    const offenders: string[] = []
    for (const file of FILES) {
      const css = styleBlock(readFileSync(file, 'utf8'))
      for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
        const selector = m[1].trim()
        const body = m[2]
        if (!/^\.fbtn(?:-[a-z-]+)?$/.test(selector)) continue
        if (!APPEARANCE.test(body)) continue
        offenders.push(`${rel(file)} → ${selector}`)
      }
    }
    expect(offenders, 'the pill family lives only in assets/modal-footer-btn.css').toEqual([])
  })

  it('the shared sheet declares the two sizes and the colour variants', () => {
    const css = readFileSync(join(ROOT, 'assets', 'modal-footer-btn.css'), 'utf8')
    expect(css).toMatch(/\.fbtn--lg\s*\{/)
    expect(css).toMatch(/\.fbtn-primary\s*\{/)
    expect(css).toMatch(/\.fbtn-danger\s*\{/)
    // The old icon-only and ghost variants are gone: icon buttons use
    // `.icon-btn`, and the "ghost" look folded into the plain secondary button.
    expect(css).not.toMatch(/\.fbtn-icon\s*\{/)
    expect(css).not.toMatch(/\.fbtn-ghost\s*\{/)
  })
})
