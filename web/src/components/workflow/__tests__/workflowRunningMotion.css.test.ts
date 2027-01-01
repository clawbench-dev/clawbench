import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 工作流「正在执行」的动效守卫。
 *
 * 用户要求：画布里的节点和结构视图的节点行，正在执行时都要有动效，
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

  it('breathes the waiting row (等你回答) with the shared waiting class', () => {
    // 用户要求：等待用户操作的那一行卡片要有显眼的闪烁动效，不能只是静态橙色文字。
    expect(css).toMatch(/\.wf-waiting-surface\s*\{[\s\S]*?animation:\s*wf-waiting-breathe/)
    expect(css).toMatch(/@keyframes wf-waiting-breathe/)
    expect(structureSfc).toContain(`'wf-waiting-surface': isWaiting(row)`)
    expect(structureSfc).toMatch(/function isWaiting\(row[\s\S]*?row\.waiting/)
  })

  it('breathes the waiting node on the read-only snapshot canvas too', () => {
    // 只读快照页现在也会把「打开的那条运行」的节点状态挂到节点上，画布节点
    // 复用同一套等待动效（同一个类，不另写动画）。
    expect(nodeSfc).toContain(`'wf-waiting-surface': isWaiting`)
    expect(nodeSfc).toMatch(/const isWaiting = computed\(\(\) => status\.value === 'paused'/)
  })

  it('does not opt out its own animation in either component', () => {
    // 动效只能有一份声明，组件 scoped 块里出现同名 keyframes 就是漂移
    expect(nodeSfc).not.toMatch(/@keyframes[\s\S]*?wf-running/)
    expect(structureSfc).not.toMatch(/@keyframes[\s\S]*?wf-running/)
  })

  it('has NO prefers-reduced-motion opt-out (the motion is the only running cue)', () => {
    // 用户明确要求：系统开了「减少动画」时，正在执行的节点与详情卡片照常动。
    // 这条动效是「在跑」唯一的动感通道（与 BusyBar / 会话行底边彗星同一口径），
    // 冻结它会把「在跑」和「卡住」看成一样。断言前先去掉注释（说明文字里写着
    // prefers-reduced-motion，见 BusyBar.test.ts 的同一处理）。
    const decls = css.replace(/\/\*[\s\S]*?\*\//g, '')
    expect(decls).not.toMatch(/prefers-reduced-motion/)
    // 同时钉住动画还在——只断言「没有 opt-out」在动画被整个删掉时也会过。
    expect(decls).toMatch(/animation:\s*wf-running-glow/)
    expect(decls).toMatch(/animation:\s*wf-running-sheen/)
  })
})

describe('workflow stage header running chip motion', () => {
  // 阶段条上「正在跑」的那一格必须整格呼吸（底色 + 边框一起动），只闪 6px
  // 小圆点的话一眼扫过去和「已完成」分不出来。同样不 opt-out 减少动画。
  const stageSfc = readWebFile('src/components/workflow/WorkflowStageHeader.vue')

  it('breathes the whole running chip', () => {
    expect(stageSfc).toMatch(/\.wf-stage-chip\[data-status='running'\]\s*\{[\s\S]*?animation:\s*wf-stage-breathe/)
    expect(stageSfc).toMatch(/@keyframes wf-stage-breathe/)
  })

  it('has NO prefers-reduced-motion opt-out on the stage chip', () => {
    // 只看 <style> 块：脚本里那个 prefersReducedMotion() 是滚动行为用的，无关。
    const style = stageSfc.match(/<style[^>]*>([\s\S]*)<\/style>/)?.[1] ?? ''
    const decls = style.replace(/\/\*[\s\S]*?\*\//g, '')
    expect(decls).not.toMatch(/prefers-reduced-motion/)
    expect(decls).toMatch(/animation:\s*wf-stage-breathe/)
  })
})
