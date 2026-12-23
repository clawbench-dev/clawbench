import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 画布线段选中态（jsdom 没有布局，按源码钉）：
 * Vue Flow 默认的 .selected 只有一条 #555，还会被组件自己的行内 stroke 盖掉，
 * 所以选中高亮必须由 WorkflowEdge.vue 自己画：描边换主题色、加粗，标签一起高亮。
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

const edgeSfc = readWebFile('src/components/workflow/WorkflowEdge.vue')

describe('workflow edge selection highlight', () => {
  it('reads the selected prop Vue Flow hands to custom edges', () => {
    expect(edgeSfc).toMatch(/const selected = computed\(\(\) => !!props\.selected\)/)
  })

  it('paints the selected path with the accent colour and a thicker stroke', () => {
    const script = edgeSfc.replace(/\/\*[\s\S]*?\*\//g, '')
    expect(script).toMatch(/selected\.value \|\| traversed\.value\s*\?\s*'var\(--accent-color\)'/)
    expect(script).toMatch(/strokeWidth: selected\.value \? 2\.6/)
  })

  it('keeps error colour and failure dashes untouched', () => {
    expect(edgeSfc).toMatch(/hasError\.value\s*\?\s*'var\(--color-danger, #d33\)'/)
    expect(edgeSfc).toMatch(/props\.data\?\.when === 'failure' \|\| isBackEdge\.value \? '5 4' : undefined/)
  })

  it('highlights the edge label as well when selected', () => {
    expect(edgeSfc).toMatch(/'is-selected': selected/)
    expect(edgeSfc).toMatch(/\.wf-edge-label\.is-selected \{[^}]*border-color: var\(--accent-color\)/)
  })
})
