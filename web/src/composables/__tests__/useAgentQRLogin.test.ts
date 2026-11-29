import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { apiDelete, apiGet, apiPost } from '@/utils/api'
import { useAgentQRLogin } from '@/composables/useAgentQRLogin'

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  apiDelete: vi.fn(),
}))

const getMock = vi.mocked(apiGet)
const postMock = vi.mocked(apiPost)
const deleteMock = vi.mocked(apiDelete)

const Host = defineComponent({
  props: { backend: { type: String, required: true } },
  setup(props) {
    return useAgentQRLogin(props.backend)
  },
  template: '<div />',
})

function mountHost() {
  return mount(Host, { props: { backend: 'doubao' } })
}

describe('useAgentQRLogin', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    getMock.mockReset()
    postMock.mockReset()
    deleteMock.mockReset()
    deleteMock.mockResolvedValue({} as never)
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('starts the sign-in and shows the image from the first poll', async () => {
    postMock.mockResolvedValue({ backend: 'doubao', state: 'starting' } as never)
    getMock.mockResolvedValue({
      backend: 'doubao',
      state: 'waiting',
      image: 'data:image/png;base64,AAA',
    } as never)

    const wrapper = mountHost()
    await (wrapper.vm as unknown as { start: () => Promise<void> }).start()
    await flushPromises()

    // POST only reports that the process started; the QR arrives with a poll.
    expect(postMock).toHaveBeenCalledWith('/api/backends/doubao/login/qr', {})
    expect((wrapper.vm as any).state).toBe('starting')

    await vi.advanceTimersByTimeAsync(1500)
    expect((wrapper.vm as any).state).toBe('waiting')
    expect((wrapper.vm as any).image).toBe('data:image/png;base64,AAA')

    wrapper.unmount()
  })

  it('stops polling once the scan succeeds', async () => {
    postMock.mockResolvedValue({ backend: 'doubao', state: 'starting' } as never)
    getMock.mockResolvedValue({ backend: 'doubao', state: 'waiting' } as never)

    const wrapper = mountHost()
    await (wrapper.vm as unknown as { start: () => Promise<void> }).start()
    await vi.advanceTimersByTimeAsync(1500)

    getMock.mockResolvedValue({ backend: 'doubao', state: 'success' } as never)
    await vi.advanceTimersByTimeAsync(1500)
    expect((wrapper.vm as any).state).toBe('success')

    const calls = getMock.mock.calls.length
    await vi.advanceTimersByTimeAsync(6000)
    expect(getMock.mock.calls.length, 'a finished sign-in must not keep polling').toBe(calls)

    wrapper.unmount()
  })

  it('cancels the server process when the dialog closes while waiting', async () => {
    postMock.mockResolvedValue({ backend: 'doubao', state: 'starting' } as never)
    getMock.mockResolvedValue({ backend: 'doubao', state: 'waiting' } as never)

    const wrapper = mountHost()
    await (wrapper.vm as unknown as { start: () => Promise<void> }).start()
    await vi.advanceTimersByTimeAsync(1500)
    expect((wrapper.vm as any).state).toBe('waiting')

    wrapper.unmount()
    await flushPromises()

    // Without this the CLI sits blocked until the server's 5-minute deadline.
    expect(deleteMock).toHaveBeenCalledWith('/api/backends/doubao/login/qr')
  })

  it('surfaces the server error instead of pretending to wait', async () => {
    postMock.mockRejectedValue(new Error('该智能体不支持站内扫码登录'))

    const wrapper = mountHost()
    await (wrapper.vm as unknown as { start: () => Promise<void> }).start()
    await flushPromises()

    expect((wrapper.vm as any).error).toContain('不支持站内扫码登录')
    expect((wrapper.vm as any).state).toBe('idle')
    expect(getMock).not.toHaveBeenCalled()

    wrapper.unmount()
  })
})
