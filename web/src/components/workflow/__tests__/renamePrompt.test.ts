import { describe, expect, it, vi } from 'vitest'
import { buildWorkflowRenamePromptOptions } from '@/components/workflow/renamePrompt'

const labels = {
  title: '重命名',
  placeholder: '流程名',
  confirmText: '保存',
  cancelText: '取消',
  generateText: '自动命名',
}

describe('buildWorkflowRenamePromptOptions', () => {
  it('hides auto-name when no summary model is configured', () => {
    const opts = buildWorkflowRenamePromptOptions({
      currentName: '旧名',
      summaryConfigured: false,
      labels,
      generate: async () => '新名',
      onError: () => {},
    })
    expect(opts.value).toBe('旧名')
    expect(opts.singleLine).toBe(true)
    expect(opts.generateText).toBeUndefined()
    expect(opts.onGenerate).toBeUndefined()
  })

  it('returns the generated name and reports failures through onError', async () => {
    const onError = vi.fn()
    const generate = vi.fn().mockResolvedValueOnce('新名字').mockRejectedValueOnce(new Error('boom'))
    const opts = buildWorkflowRenamePromptOptions({
      currentName: '旧名',
      summaryConfigured: true,
      labels,
      generate,
      onError,
    })
    expect(opts.generateText).toBe('自动命名')
    await expect(opts.onGenerate!()).resolves.toBe('新名字')
    await expect(opts.onGenerate!()).resolves.toBeNull()
    expect(onError).toHaveBeenCalledTimes(1)
    expect((onError.mock.calls[0][0] as Error).message).toBe('boom')
  })
})
