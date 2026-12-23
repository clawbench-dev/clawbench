import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * 工作流画布的小地图（jsdom 没有布局，按源码钉）：
 *  1. 小地图入口是一枚按钮，插在右下角 Controls 那一列的末尾（默认三枚之后）；
 *  2. 默认收起，点一下展开、再点收起（同一枚按钮切 showMinimap）；
 *  3. 小地图浮在控件列的上方，不盖住缩放按钮。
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
const packageJson = JSON.parse(readWebFile('package.json')) as { dependencies: Record<string, string> }

describe('workflow canvas minimap', () => {
  it('depends on @vue-flow/minimap and imports its styles', () => {
    expect(packageJson.dependencies['@vue-flow/minimap']).toBeTruthy()
    expect(canvasSfc).toMatch(/import \{ MiniMap \} from '@vue-flow\/minimap'/)
    expect(canvasSfc).toMatch(/import '@vue-flow\/minimap\/dist\/style\.css'/)
  })

  it('renders the toggle as the last button inside the bottom-right Controls', () => {
    const controls = canvasSfc.slice(canvasSfc.indexOf('<Controls'), canvasSfc.indexOf('</Controls>'))
    expect(controls).toMatch(/<ControlButton[\s\S]*data-action="workflow-minimap-toggle"/)
    expect(controls).toMatch(/@click="showMinimap = !showMinimap"/)
    // 按钮是 Controls 默认插槽的最后一项，也就是缩放控件列的最下面。
    expect(controls.lastIndexOf('<ControlButton')).toBeGreaterThan(controls.indexOf('<Controls'))
  })

  it('starts collapsed and toggles the minimap from the same button', () => {
    expect(canvasSfc).toMatch(/const showMinimap = ref\(false\)/)
    expect(canvasSfc).toMatch(/<MiniMap\s+v-if="showMinimap"/)
    expect(canvasSfc).toMatch(/:aria-pressed="showMinimap"/)
    expect(canvasSfc).toMatch(/t\('workflow\.canvas\.showMinimap'\)/)
    expect(canvasSfc).toMatch(/t\('workflow\.canvas\.hideMinimap'\)/)
  })

  it('sits to the left of the controls column, bottom-aligned with it', () => {
    const css = canvasSfc.replace(/<script[\s\S]*?<\/script>/, '').replace(/\/\*[\s\S]*?\*\//g, '')
    const m = css.match(/:deep\(\.wf-minimap\.vue-flow__minimap\)\s*\{([^}]*)\}/)
    expect(m, '.wf-minimap rule must exist').toBeTruthy()
    // 不再往上堆：底部与控件列齐平，右边留出控件列（15px 外边距 + 26px 宽 + 2px 边）。
    expect(m![1]).toMatch(/bottom:\s*15px/)
    expect(m![1]).toMatch(/right:\s*calc\(15px \+ 28px/)
    expect(m![1]).not.toMatch(/margin-bottom/)
  })
})
