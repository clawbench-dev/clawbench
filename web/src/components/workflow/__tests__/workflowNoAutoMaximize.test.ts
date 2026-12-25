import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 画布不自动最大化（源码断言式，Vue Flow 画布在 jsdom 里挂不动）。
 *
 * 出过的事：进画布时若宿主太窄就自动点一次「最大化面板」（把会话栏折叠），
 * 返回列表时再恢复——用户没点过那颗按钮，面板宽度却自己变了。现在进去和
 * 出来都不碰面板状态，宽度保持用户自己调的那个。
 */
describe('workflow canvas does not auto-maximize the panel', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')

  it('does not collapse the chat pane on mount or restore it on unmount', () => {
    expect(canvas).not.toContain('toggleChatPane')
    expect(canvas).not.toContain('autoMaximized')
  })
})
