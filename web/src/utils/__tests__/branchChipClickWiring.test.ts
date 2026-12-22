import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Wiring contract for the branch-name chip click layer.
 *
 * A chip that no layer listens to looks like a link and does nothing, and
 * neither end is observable from a unit test (the click layer test installs
 * its own listener; the panel test mounts the panel alone), so both ends are
 * asserted at the source level.
 */
describe('branchChipClick wiring', () => {
  const APP = 'src/App.vue'
  const HISTORY = 'src/components/git/GitHistoryContent.vue'

  it('imports and installs the layer on mount', () => {
    const src = readWebFile(APP)
    expect(src).toMatch(/import \{[^}]*installBranchChipClick[^}]*\} from '\.\/utils\/branchChipClick'/)
    expect(src).toMatch(/onMounted\(\(\) => \{[\s\S]*?installBranchChipClick\(/)
  })

  it('disposes the layer on unmount', () => {
    const src = readWebFile(APP)
    expect(src).toMatch(/onUnmounted\(\(\) => \{[\s\S]*?stopBranchChipClick\?\.\(\)/)
  })

  it('installs AFTER dragClickGuard so defaultPrevented is meaningful', () => {
    const src = readWebFile(APP)
    const dragIdx = src.indexOf('installDragClickGuard()')
    const branchIdx = src.indexOf('installBranchChipClick(')
    expect(dragIdx).toBeGreaterThan(-1)
    expect(branchIdx).toBeGreaterThan(dragIdx)
  })

  it('opens 项目历史 on the clicked branch', () => {
    const src = readWebFile(APP)
    expect(src).toMatch(/openBranchInHistory\(branch, switchTab\)/)
  })

  it('the history panel consumes the pending branch (watcher + mount path)', () => {
    const src = readWebFile(HISTORY)
    // Panel already mounted → the watcher fires.
    expect(src).toMatch(/watch\(pendingBranch, async \(name\) => \{[\s\S]*?applyPendingBranch\(\)/)
    // Panel mounted BY this tab switch → nothing to watch, onMounted picks it up.
    expect(src.split('await applyPendingBranch()').length - 1).toBeGreaterThanOrEqual(2)
    expect(src).toContain('consumePendingBranchNav()')
  })
})
