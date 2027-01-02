import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 条件边必须填条件提示词（默认边删掉之后，「留空 = 无条件」这条隐式状态也没了：
 * 无条件由面板上的开关明确表态）。留空的 prompt 边在保存时被服务端 400 拦，
 * 前端本地检查也要先报一条，让用户保存前就看到。
 */
describe('conditional edges require a prompt', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')

  it('reports an empty condition prompt from the local check', () => {
    expect(canvas).toMatch(
      /if \(e\.condition\?\.type === 'prompt' && !e\.condition\.prompt\?\.trim\(\)\)/,
    )
    expect(canvas).toContain("t('workflow.check.emptyCondition'")
  })

  it('has both Chinese and English copy for the check row', () => {
    const zh = readWebFile('src/i18n/locales/zh.ts')
    const en = readWebFile('src/i18n/locales/en.ts')
    expect(zh).toContain('emptyCondition:')
    expect(en).toContain('emptyCondition:')
  })
})
