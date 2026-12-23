import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 工作流「正在执行」的动效守卫。
 *
 * 用户要求：运行全景图里的节点和结构视图的节点行，正在执行时都要有动效，
 * 且两处一致。所以两处必须挂同一个全局宿主类 `.wf-running-surface` 和
 * 同一份扫光带 `.wf-running-sheen`（声明在 `assets/workflow-running.css`），
 * 不许各写一份 scoped 动画——那样迟早漂移成两套视觉。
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

const css = readWebFile('src/assets/workflow-running.css')
const nodeSfc = readWebFile('src/components/workflow/WorkflowNode.vue')
const structureSfc = readWebFile('src/components/workflow/RunStructure.vue')

describe('workflow running motion', () => {
  it('declares the shared surface + sheen animations globally', () => {
    expect(css).toMatch(/\.wf-running-surface\s*\{[\s\S]*?animation:\s*wf-running-glow/)
    expect(css).toMatch(/\.wf-running-sheen\s*\{[\s\S]*?animation:\s*wf-running-sheen/)
    expect(css).toMatch(/@keyframes wf-running-glow/)
    expect(css).toMatch(/@keyframes wf-running-sheen/)
  })

  it('only animates the running node in the graph', () => {
    expect(nodeSfc).toContain(`'wf-running-surface': status === 'running'`)
    expect(nodeSfc).toMatch(/v-if="status === 'running'"[\s\S]*?wf-running-sheen/)
    expect(nodeSfc).toContain("import '@/assets/workflow-running.css'")
  })

  it('animates the same node in the list, with the same classes', () => {
    expect(structureSfc).toContain(`'wf-running-surface': row.status === 'running'`)
    expect(structureSfc).toMatch(/v-if="row.status === 'running'"[\s\S]*?wf-running-sheen/)
    expect(structureSfc).toContain("import '@/assets/workflow-running.css'")
  })

  it('does not opt out its own animation in either component', () => {
    // 动效只能有一份声明，组件 scoped 块里出现同名 keyframes 就是漂移
    expect(nodeSfc).not.toMatch(/@keyframes[\s\S]*?wf-running/)
    expect(structureSfc).not.toMatch(/@keyframes[\s\S]*?wf-running/)
  })

  it('freezes the motion for prefers-reduced-motion (status text already says running)', () => {
    expect(css).toMatch(/@media \(prefers-reduced-motion: reduce\)[\s\S]*?\.wf-running-surface\s*\{\s*animation:\s*none/)
    expect(css).toMatch(/@media \(prefers-reduced-motion: reduce\)[\s\S]*?\.wf-running-sheen\s*\{\s*animation:\s*none/)
  })
})
