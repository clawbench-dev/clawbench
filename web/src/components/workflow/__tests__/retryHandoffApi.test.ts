import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 节点暂停后的三条动作接口：stop / resume / handoff。URL 里的 runId / nodeId
 * 都要做 URI 编码（节点 id 可能带特殊字符），execId 只在给了的时候才进请求体
 * （不给时服务端回落到该节点最新一次执行）。
 */
const apiPost = vi.hoisted(() => vi.fn(async () => ({})))
vi.mock('@/utils/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/api')>()
  return { ...actual, apiPost }
})

import { resumeNode, startHandoff, stopNode } from '@/components/workflow/api'

describe('node pause actions', () => {
  beforeEach(() => {
    apiPost.mockClear()
  })

  it('stopNode posts to the stop endpoint with execId when given', async () => {
    await stopNode('run-1', 'n1', 'exec-7')
    expect(apiPost).toHaveBeenCalledWith('/api/workflow-runs/run-1/nodes/n1/stop', { execId: 'exec-7' })
  })

  it('resumeNode sends an empty body when no execId is given', async () => {
    await resumeNode('run-1', 'n1')
    expect(apiPost).toHaveBeenCalledWith('/api/workflow-runs/run-1/nodes/n1/resume', {})
  })

  it('startHandoff posts to the handoff endpoint and encodes ids', async () => {
    await startHandoff('run/1', 'node 2')
    expect(apiPost.mock.calls[0][0]).toBe('/api/workflow-runs/run%2F1/nodes/node%202/handoff')
  })
})
