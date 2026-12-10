import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick } from 'vue'
import McpToolConfirmDialog from '@/components/McpToolConfirmDialog.vue'
import {
  useMcpConfirm,
  _resetMcpConfirmForTesting,
  parseConfirmRequest,
  type McpConfirmRequest,
} from '@/composables/useMcpConfirm'

/**
 * 契约：每条入队请求最终都必须有一个答复，且弹窗只展示队首那条。
 * 重点覆盖：入队即显示、允许/拒绝各自发对 body、关闭等同拒绝、
 * 倒计时归零自动拒绝、请求失败要提示用户。
 */

// ModalDialog 用 Teleport 到 body，测试里替换成普通容器即可；关闭事件照常透传。
vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: defineComponent({
    name: 'ModalDialog',
    props: ['open', 'title', 'size', 'zIndex'],
    emits: ['close'],
    setup(props, { slots, emit }) {
      return () => h('div', { class: 'modal-stub', 'data-open': String(!!props.open) }, [
        typeof slots.default === 'function' ? slots.default() : null,
        typeof slots.footer === 'function' ? slots.footer() : null,
        h('button', { class: 'stub-close', onClick: () => emit('close') }),
      ])
    },
  }),
}))

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      mcpConfirm: {
        title: 'Confirm this action',
        aboutToDelete: 'About to delete',
        aboutToSend: 'About to send',
        aboutToChange: 'About to change',
        aboutToRun: 'About to run',
        irreversible: 'This cannot be undone',
        countdown: 'Rejecting in {seconds}s',
        expired: 'Timed out — action cancelled',
        allow: 'Allow',
        reject: 'Reject',
        notDelivered: 'The confirmation did not reach the server — the action was cancelled',
      },
    },
  },
})

function req(over: Partial<McpConfirmRequest> = {}): McpConfirmRequest {
  return {
    id: 'c1',
    tool: 'delete_task',
    title: '删除任务',
    detail: '「每日备份」每天 18:00',
    expires_at: Date.now() + 60000,
    ...over,
  }
}

function mountDialog() {
  return mount(McpToolConfirmDialog, { global: { plugins: [i18n] } })
}

function postCalls(fetchMock: ReturnType<typeof vi.fn>) {
  return fetchMock.mock.calls.map((c) => ({ url: String(c[0]), body: JSON.parse(String(c[1]?.body)) }))
}

describe('useMcpConfirm.parseConfirmRequest', () => {
  it('缺 id 视为畸形事件', () => {
    expect(parseConfirmRequest(null)).toBeNull()
    expect(parseConfirmRequest({ tool: 'x' })).toBeNull()
    expect(parseConfirmRequest({ id: 'a', tool: 'delete_task' })).toMatchObject({ id: 'a', tool: 'delete_task' })
  })
})

describe('McpToolConfirmDialog', () => {
  let fetchMock: ReturnType<typeof vi.fn>

  beforeEach(() => {
    _resetMcpConfirmForTesting()
    toastShow.mockReset()
    fetchMock = vi.fn(async () => new Response('{}', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('收到事件入队并显示队首那一条', async () => {
    const { enqueue } = useMcpConfirm()
    enqueue(req({ id: 'a', detail: '第一条' }))
    enqueue(req({ id: 'b', detail: '第二条' }))

    const wrapper = mountDialog()
    await nextTick()

    expect(wrapper.find('.modal-stub').attributes('data-open')).toBe('true')
    expect(wrapper.text()).toContain('第一条')
    expect(wrapper.text()).not.toContain('第二条')
  })

  it('点允许 POST allow:true 并出队显示下一条', async () => {
    const { enqueue, queue } = useMcpConfirm()
    enqueue(req({ id: 'a', detail: '第一条' }))
    enqueue(req({ id: 'b', detail: '第二条' }))

    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.mcp-confirm__allow').trigger('click')
    await nextTick()
    await nextTick()

    expect(postCalls(fetchMock)).toEqual([
      { url: '/api/mcp/confirm', body: { id: 'a', allow: true } },
    ])
    expect(queue.value.map((r) => r.id)).toEqual(['b'])
    expect(wrapper.text()).toContain('第二条')
  })

  it('点拒绝 POST allow:false', async () => {
    const { enqueue } = useMcpConfirm()
    enqueue(req({ id: 'a' }))

    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.mcp-confirm__reject').trigger('click')
    await nextTick()

    expect(postCalls(fetchMock)).toEqual([
      { url: '/api/mcp/confirm', body: { id: 'a', allow: false } },
    ])
  })

  it('关闭弹窗（遮罩 / Esc / × 统一走 close）等同拒绝并发请求', async () => {
    const { enqueue, queue } = useMcpConfirm()
    enqueue(req({ id: 'a' }))

    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.stub-close').trigger('click')
    await nextTick()

    expect(postCalls(fetchMock)).toEqual([
      { url: '/api/mcp/confirm', body: { id: 'a', allow: false } },
    ])
    expect(queue.value).toHaveLength(0)
  })

  it('倒计时归零自动按拒绝处理', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-09T10:00:00Z'))
    const { enqueue, queue } = useMcpConfirm()
    enqueue(req({ id: 'a', expires_at: Date.now() + 1500 }))

    const wrapper = mountDialog()
    await nextTick()
    expect(wrapper.text()).toContain('Rejecting in 2s')

    await vi.advanceTimersByTimeAsync(2000)

    expect(postCalls(fetchMock)).toEqual([
      { url: '/api/mcp/confirm', body: { id: 'a', allow: false } },
    ])
    expect(queue.value).toHaveLength(0)
  })

  it('请求失败时提示「确认没送达」而不是静默吞掉', async () => {
    fetchMock.mockRejectedValueOnce(new Error('network down'))
    const { enqueue, queue } = useMcpConfirm()
    enqueue(req({ id: 'a' }))

    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.mcp-confirm__allow').trigger('click')
    await nextTick()
    await nextTick()
    await new Promise((r) => setTimeout(r, 0))

    expect(toastShow).toHaveBeenCalledTimes(1)
    expect(toastShow.mock.calls[0][0]).toContain('did not reach the server')
    expect(toastShow.mock.calls[0][1]).toMatchObject({ type: 'error' })
    // 失败也不能让这条卡在队列里
    expect(queue.value).toHaveLength(0)
  })

  it('HTTP 非 2xx 同样提示', async () => {
    fetchMock.mockResolvedValueOnce(new Response('boom', { status: 500 }))
    const { enqueue } = useMcpConfirm()
    enqueue(req({ id: 'a' }))

    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.mcp-confirm__reject').trigger('click')
    await new Promise((r) => setTimeout(r, 0))
    await nextTick()

    expect(toastShow).toHaveBeenCalledTimes(1)
  })

  it('同一请求重复入队只弹一次；已答复的再入队被忽略', async () => {
    const { enqueue, queue } = useMcpConfirm()
    enqueue(req({ id: 'a' }))
    enqueue(req({ id: 'a' }))
    expect(queue.value).toHaveLength(1)

    const wrapper = mountDialog()
    await nextTick()
    await wrapper.find('.mcp-confirm__allow').trigger('click')
    await new Promise((r) => setTimeout(r, 0))

    enqueue(req({ id: 'a' }))
    expect(queue.value).toHaveLength(0)
  })

  it('对象放进独立块，倒计时收成胶囊，旁边写明不可撤销', async () => {
    const { enqueue } = useMcpConfirm()
    enqueue(req({ id: 'a', detail: '任务「每日备份」每天 18:00' }))

    const wrapper = mountDialog()
    await nextTick()

    expect(wrapper.find('.mcp-confirm__target').text()).toContain('任务「每日备份」每天 18:00')
    expect(wrapper.find('.mcp-confirm__chip').text()).toContain('Rejecting in')
    expect(wrapper.find('.mcp-confirm__warn').text()).toBe('This cannot be undone')
  })

  it('小标签按标题里的动词走，认不出来退回中性说法', async () => {
    const { enqueue, queue } = useMcpConfirm()
    const wrapper = mountDialog()
    const cases: Array<[string, string]> = [
      ['删除任务', 'About to delete'],
      ['发送邮件', 'About to send'],
      ['修改配置', 'About to change'],
      ['其他动作', 'About to run'],
    ]
    for (const [title, expected] of cases) {
      enqueue(req({ id: title, title }))
      await nextTick()
      expect(wrapper.find('.mcp-confirm__label').text()).toBe(expected)
      // 清空队列，让下一条接上（同一实例，避免重复挂载）
      queue.value.splice(0)
      await nextTick()
    }
  })

  it('没有过期时间时不显示倒计时胶囊，但不可撤销提示仍在', async () => {
    const { enqueue } = useMcpConfirm()
    enqueue(req({ id: 'a', expires_at: 0 }))

    const wrapper = mountDialog()
    await nextTick()

    expect(wrapper.find('.mcp-confirm__chip').exists()).toBe(false)
    expect(wrapper.find('.mcp-confirm__warn').text()).toBe('This cannot be undone')
  })
})
