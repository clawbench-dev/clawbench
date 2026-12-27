import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 节点追问要能定位到「那一次执行」的会话（M7）。
 *
 * 同一个节点跑过多轮时它有多条执行记录、多条节点会话；只带 nodeId 服务端会
 * 按 iteration/exec_seq 取最新那条，点开较早那次执行发消息就写进了别的会话。
 * 所以前端把 `execId` 一起带上（后端路由给了就按它定位）。
 */
const apiPost = vi.hoisted(() => vi.fn(async () => ({})))
vi.mock('@/utils/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/api')>()
  return { ...actual, apiPost }
})

import { chatWithNode } from '@/components/workflow/api'

describe('chatWithNode carries execId', () => {
  beforeEach(() => {
    apiPost.mockClear()
  })

  it('sends execId (camelCase) alongside message and files when given', async () => {
    await chatWithNode('run-1', 'n1', '改一下', [], 'exec-7')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/workflow-runs/run-1/nodes/n1/chat',
      { message: '改一下', files: [], execId: 'exec-7' },
    )
  })

  it('omits execId when it is not known (server falls back to the latest execution)', async () => {
    await chatWithNode('run-1', 'n1', '改一下', [])
    const body = apiPost.mock.calls[0][1] as Record<string, unknown>
    expect(body).toEqual({ message: '改一下', files: [] })
    expect('execId' in body).toBe(false)
  })
})
