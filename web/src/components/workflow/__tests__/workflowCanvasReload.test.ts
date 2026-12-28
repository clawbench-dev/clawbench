import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 画布两处小修（L16 / L18，源码断言式——Vue Flow 画布在 jsdom 里挂不动）：
 *
 *  L16 空名字不能把占位文案（`workflow.list.namePlaceholder`）当成真名提交。
 *  L18 画布组件只在 onMounted 调一次 load()，没有 watch(props.workflowId)；
 *      WorkflowTab 的编辑分支又没给 :key，从外部切流程时 props 变了但组件复用、
 *      不会重新加载（快照分支有 :key）。给编辑分支加 :key="editing" 顺带清掉
 *      撤销栈与选中态。
 */
describe('workflow canvas save: empty name is rejected instead of saved as placeholder', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')

  it('bails out before calling saveWorkflow when the name is blank', () => {
    const body = canvas.slice(canvas.indexOf('async function save('), canvas.indexOf('const starting = ref(false)'))
    expect(body).toContain('const trimmedName = name.value.trim()')
    expect(body).toMatch(/if \(!trimmedName\) \{[\s\S]{0,200}return false/)
    expect(body).not.toContain("|| t('workflow.list.namePlaceholder')")
    expect(body).toContain('name: trimmedName,')
  })
})

describe('workflow tab keys the editing canvas by workflow id', () => {
  const tab = readWebFile('src/components/workflow/WorkflowTab.vue')

  it('remounts the canvas when the edited workflow changes', () => {
    const editingBranch = tab.slice(tab.indexOf('v-else'), tab.indexOf('</WorkflowCanvas>', tab.indexOf('v-else')))
    expect(editingBranch).toMatch(/:key="editing(?: as string| \?\? '')?"/)
    expect(editingBranch).toContain(':workflow-id="editing as string"')
  })

  it('keeps the snapshot branch keyed by the run id too', () => {
    expect(tab).toMatch(/:key="`snap-\$\{snapshotRunId\}`"/)
  })
})
