import { describe, expect, it } from 'vitest'
import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Source guard for the numbering counter of the screenshot picker.
 *
 * `clearAnnotations()` wipes every annotation, so the numbered badge counter has
 * to go back to 1 with it. Without that call the next badge placed after a clear
 * continued from the old `nextNumber` — the same gap `undo()` already avoided by
 * calling `syncNextNumber()`.
 */

function readAsset(name: string): string {
  const candidates = [
    resolve(process.cwd(), `desktop/assets/${name}`),
    resolve(process.cwd(), `assets/${name}`),
  ]
  const found = candidates.find((p) => existsSync(p))
  if (!found) throw new Error(`none of these exist (cwd=${process.cwd()}):\n${candidates.join('\n')}`)
  return readFileSync(found, 'utf8')
}

describe('screenshot picker numbering after clear', () => {
  const html = readAsset('screenshot.html')

  it('resets the badge counter when every annotation is cleared', () => {
    const clearFn = /function clearAnnotations\(\) \{[\s\S]*?\n        \}/.exec(html)
    expect(clearFn, 'missing clearAnnotations').toBeTruthy()
    expect(clearFn![0]).toContain('syncNextNumber()')
    // syncNextNumber itself is what puts the counter back to 1 (no badges left).
    expect(html).toMatch(/function syncNextNumber\(\) \{[\s\S]*?nextNumber = max \+ 1/)
  })
})
