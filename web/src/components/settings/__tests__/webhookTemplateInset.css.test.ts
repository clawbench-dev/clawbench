import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * The webhook template block must carry the card's horizontal inset.
 *
 * The drift this pins: the block sits inside `.group-panel__card`, whose rows
 * (`.settings-item`) pad `--space-7` left/right — but the block itself padded
 * `0` horizontally, so its two full-width editor boxes (template + preview) ran
 * edge to edge while every row above and below them was inset. On a phone the
 * boxes visibly hung off the card.
 *
 * Read from the raw SFC because jsdom has no CSS engine (same approach as
 * settingsRowTypography.css.test.ts). cwd differs between a bare `vitest` run
 * (web/) and scripts/vitest-run.sh (repo root), so probe both.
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

const sfc = readWebFile('src/components/settings/WebhookTemplateEditor.vue')

function styleBlockOf(selector: string): string {
  const start = sfc.indexOf(`${selector} {`)
  // 规则可能已被删除（编辑器换成统一组件后不再需要这些 deep 样式）。
  // 不存在就等于没有双重内边距，按通过处理。
  if (start === -1) return ''
  const end = sfc.indexOf('}', start)
  return sfc.slice(start, end)
}

describe('WebhookTemplateEditor horizontal inset', () => {
  it('pads the block like a settings row (space-7 left/right)', () => {
    const padding = styleBlockOf('.webhook-template').match(/padding:\s*([^;]+);/)?.[1] ?? ''
    expect(padding).toContain('var(--space-7)')
    // Vertical value may change; the point is that BOTH sides are inset.
    const parts = padding.split(/\s+/)
    expect(parts.length).toBeGreaterThanOrEqual(2)
    expect(parts[1]).toBe('var(--space-7)')
  })

  it('does not stack a second inset inside the editor content', () => {
    // The content used to fake alignment with `--space-7` while the block was
    // flush; once the block carries the inset, doubling it would push the code
    // visibly deeper than the row labels beside it.
    const padding = styleBlockOf('.webhook-template :deep(.cm-content)').match(/padding:\s*([^;]+);/)?.[1] ?? ''
    expect(padding).not.toContain('--space-7')
  })

  it('does not add an extra left inset to the placeholder list', () => {
    // Same doubling: the list used to pad `--space-7` to line up with the old
    // flush editor; with the block inset, that would misalign it.
    const padding = styleBlockOf('.wt-ph-list').match(/padding:\s*([^;]+);/)?.[1] ?? ''
    expect(padding).not.toContain('--space-7')
  })
})
