import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 交接卡解析失败后的「重新生成」接口调用：URL 里的 runId / nodeId 都要
 * 做 URI 编码（节点 id 可能带特殊字符），execId 只在给了的时候才进请求体
 * （不给时服务端回落到该节点最新一次执行）。
 */
const apiPost = vi.hoisted(() => vi.fn(async () => ({})))
vi.mock('@/utils/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/api')>()
  return { ...actual, apiPost }
})

import { retryHandoff } from '@/components/workflow/api'

describe('retryHandoff', () => {
  beforeEach(() => {
    apiPost.mockClear()
  })

  it('posts to the handoff-retry endpoint with the execId when given', async () => {
    await retryHandoff('run-1', 'n1', 'exec-7')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/workflow-runs/run-1/nodes/n1/handoff-retry',
      { execId: 'exec-7' },
    )
  })

  it('sends an empty body when no execId is given', async () => {
    await retryHandoff('run-1', 'n1')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/workflow-runs/run-1/nodes/n1/handoff-retry',
      {},
    )
  })

  it('encodes run and node ids in the path', async () => {
    await retryHandoff('run/1', 'node 2')
    expect(apiPost.mock.calls[0][0]).toBe(
      '/api/workflow-runs/run%2F1/nodes/node%202/handoff-retry',
    )
  })
})
