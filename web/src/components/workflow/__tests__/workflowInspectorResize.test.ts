import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 画布右侧属性面板的宽度要能拖。
 *
 * 拖拽走公共的 SplitDivider（和工作流 / Git 历史 / 会话侧栏同一套指针捕获 +
 * 高亮），不要自己再写一份拖拽逻辑。jsdom 没有布局，所以这里钉三件事：
 * 复用的是 SplitDivider、宽度写回 panelState、以及分隔线确实落在画布与面板之间。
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

const canvasSfc = readWebFile('src/components/workflow/WorkflowCanvas.vue')
const panelStateSrc = readWebFile('src/utils/panelState.ts')

describe('workflow inspector pane is resizable', () => {
  it('uses the shared SplitDivider instead of a private drag handler', () => {
    expect(canvasSfc).toMatch(/import SplitDivider from '@\/components\/common\/SplitDivider\.vue'/)
    expect(canvasSfc).toMatch(/<SplitDivider[\s\S]*?@dragmove="onInspectorDrag"/)
    expect(canvasSfc).not.toMatch(/setPointerCapture/)
  })

  it('places the divider before the inspector slot, in the inline layout', () => {
    const dividerIdx = canvasSfc.indexOf('v-if="wide.isWideScreen.value && showInspector"')
    const slotIdx = canvasSfc.indexOf('class="wf-inspector-slot"')
    expect(dividerIdx).toBeGreaterThan(-1)
    expect(slotIdx).toBeGreaterThan(dividerIdx)
    expect(canvasSfc).toMatch(/<SplitDivider\s+v-if="wide\.isWideScreen\.value && showInspector"/)
  })

  it('also gives the narrow-screen overlay its own draggable divider', () => {
    // 窄屏浮层也要能拖大：分隔条绝对定位贴在面板左边缘，宽度跟着面板实际宽度走。
    expect(canvasSfc).toMatch(/<SplitDivider\s+v-if="!wide\.isWideScreen\.value && inspectorOpen"[\s\S]{0,300}?@dragmove="onInspectorDrag"/)
    expect(canvasSfc).toContain('wf-inspector-divider is-overlay')
    expect(canvasSfc).toMatch(/\.wf-inspector-divider\.is-overlay[^{]*\{[^}]*position:\s*absolute/)
    // 跟别处完全一致：宽度（含触屏那档 3dp）交给 SplitDivider，不在这里覆盖。
    expect(canvasSfc).not.toMatch(/\.wf-inspector-divider\.is-overlay[^{]*\{[^}]*width:/)
    expect(canvasSfc).not.toMatch(/\.wf-inspector-divider\.is-overlay[^{]*\{[^}]*margin:/)
    // 窄屏浮层的宽度不再写死：内联样式 min(拖出来的宽度, 90%)。
    expect(canvasSfc).toMatch(/:style="\{ width: wide\.isWideScreen\.value \? `\$\{inspectorWidth\}px` : `min\(\$\{inspectorWidth\}px, 90%\)` \}"/)
    expect(canvasSfc).not.toMatch(/\.wf-inspector-slot\.is-overlay\s*\{[^}]*width:\s*min\(calc\(320/)
    // 拖拽时窄屏的上限是画布宽度的九成。
    expect(canvasSfc).toMatch(/Math\.round\(rect\.width \* 0\.9\)/)
  })

  it('hides the inspector until something is selected, but keeps an edge handle to open it', () => {
    expect(canvasSfc).toMatch(/const hasSelection = computed\(/)
    expect(canvasSfc).toMatch(/const showInspector = computed\(\(\) => hasSelection\.value \|\| inspectorPinned\.value \|\| showFlowSettings\.value\)/)
    expect(canvasSfc).toMatch(/const inspectorOpen = computed\(\(\) =>/)
    expect(canvasSfc).toMatch(/v-if="inspectorOpen"/)
    expect(canvasSfc).toMatch(/v-if="wide\.isWideScreen\.value && !showInspector"[\s\S]*?data-action="workflow-inspector-open"/)
  })

  it('drives the pane width from state and persists it', () => {
    expect(canvasSfc).toMatch(/wide\.isWideScreen\.value \? `\$\{inspectorWidth\}px` : `min\(\$\{inspectorWidth\}px, 90%\)`/)
    expect(canvasSfc).toMatch(/readPanelState<number>\('workflowInspectorWidth'\)/)
    expect(canvasSfc).toMatch(/writePanelState\('workflowInspectorWidth', (width|clamped)\)/)
    // 宽度有上下限，不能拖成 0 宽或吃掉整个画布。
    expect(canvasSfc).toMatch(/WF_INSPECTOR_MIN_WIDTH = \d+/)
    expect(canvasSfc).toMatch(/WF_INSPECTOR_MAX_WIDTH = \d+/)
  })

  it('registers the width in the panel-state registry as a global number', () => {
    expect(panelStateSrc).toMatch(/id: 'workflowInspectorWidth', key: 'workflow-inspector-width', scope: 'global'/)
  })

  it('drops the static border-left (the divider draws the line now)', () => {
    const css = canvasSfc.replace(/\/\*[\s\S]*?\*\//g, '')
    expect(css).not.toMatch(/\.wf-inspector-slot\s*\{[^}]*border-left/)
  })
})
