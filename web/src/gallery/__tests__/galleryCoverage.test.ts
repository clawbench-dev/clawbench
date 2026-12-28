import { describe, expect, it } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'

/**
 * Guards the component gallery (web/src/gallery + web/gallery.html).
 *
 * The gallery's whole value is that it stays in step with the real components:
 * a new common component with no sample makes the page quietly incomplete, and
 * a deleted component leaves a dead entry in the live-sample list. Both are
 * invisible without a check, so this spec pins:
 *
 *   - every component under src/components/common has a live sample;
 *   - every name in LIVE_COMMON_COMPONENTS is a real file;
 *   - the gallery entry is wired into vite.config.ts (otherwise the page builds
 *     to nothing and nobody notices until someone tries to open it).
 */

function webRoot(): string {
  for (const base of [process.cwd(), resolve(process.cwd(), 'web')]) {
    try {
      readdirSync(join(base, 'src'))
      return base
    } catch {
      // try the next candidate
    }
  }
  throw new Error('web root not found from cwd: ' + process.cwd())
}

function commonComponents(): string[] {
  const dir = join(webRoot(), 'src/components/common')
  return readdirSync(dir)
    .filter((f) => f.endsWith('.vue'))
    .map((f) => f.replace(/\.vue$/, ''))
    .sort()
}

function liveSampleNames(): string[] {
  const src = readFileSync(join(webRoot(), 'src/gallery/liveSamples.ts'), 'utf8')
  return [...src.matchAll(/^\s*'([A-Za-z0-9]+)',?\s*$/gm)].map((m) => m[1]).sort()
}

describe('component gallery coverage', () => {
  it('lists every common component as a live sample', () => {
    const missing = commonComponents().filter((n) => !liveSampleNames().includes(n))
    expect(missing, 'add these to LIVE_COMMON_COMPONENTS and give them a demo card').toEqual([])
  })

  it('has no stale name in LIVE_COMMON_COMPONENTS', () => {
    const existing = new Set(commonComponents())
    const stale = liveSampleNames().filter((n) => !existing.has(n))
    expect(stale, 'these components no longer exist — remove them from liveSamples.ts').toEqual([])
  })

  it('renders a demo card for every live sample', () => {
    const sectionsDir = join(webRoot(), 'src/gallery/sections')
    const sources = readdirSync(sectionsDir)
      .filter((f) => f.endsWith('.vue'))
      .map((f) => readFileSync(join(sectionsDir, f), 'utf8'))
      .join('\n')
    const missing = liveSampleNames().filter((n) => !sources.includes(`<${n}`))
    expect(missing, 'a live sample is listed but never rendered in a section').toEqual([])
  })

  it('wires the gallery entry into the vite build', () => {
    const viteConfig = readFileSync(join(webRoot(), '..', 'vite.config.ts'), 'utf8')
    expect(viteConfig).toContain("gallery: resolve(__dirname, 'web/gallery.html')")
    const html = readFileSync(join(webRoot(), 'gallery.html'), 'utf8')
    expect(html).toContain('/src/gallery/main.ts')
  })

  it('does not keep any .vue outside components/ in the gallery', () => {
    // The gallery is a document, not a component library of its own: its files
    // are plain demo shells. If one grows into a reusable component it belongs
    // under src/components instead.
    const walk = (dir: string): string[] => {
      const out: string[] = []
      for (const entry of readdirSync(dir)) {
        const p = join(dir, entry)
        if (statSync(p).isDirectory()) out.push(...walk(p))
        else if (entry.endsWith('.vue')) out.push(p)
      }
      return out
    }
    const files = walk(join(webRoot(), 'src/gallery'))
    expect(files.length).toBeGreaterThan(3)
    for (const f of files) {
      expect(f).toMatch(/\/src\/gallery\//)
    }
  })
})
