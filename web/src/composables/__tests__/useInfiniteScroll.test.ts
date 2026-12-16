import { defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useInfiniteScroll } from '../useInfiniteScroll'

class FakeIO {
  static instances: FakeIO[] = []
  cb: IntersectionObserverCallback
  options: IntersectionObserverOptions | undefined
  observed: Element[] = []
  disconnected = false
  constructor(cb: IntersectionObserverCallback, options?: IntersectionObserverOptions) {
    this.cb = cb
    this.options = options
    FakeIO.instances.push(this)
  }
  observe(el: Element) { this.observed.push(el) }
  disconnect() { this.disconnected = true; this.cb = () => {} }
  fire(isIntersecting: boolean) {
    this.cb([{ isIntersecting } as IntersectionObserverEntry], this as unknown as IntersectionObserver)
  }
}

describe('useInfiniteScroll', () => {
  beforeEach(() => {
    FakeIO.instances = []
    vi.stubGlobal('IntersectionObserver', FakeIO)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  function setup(initialCanLoad = true) {
    const onLoad = vi.fn()
    const canLoad = ref(initialCanLoad)
    const root = document.createElement('div')
    const exposed: { arm: () => void; disarm: () => void } = { arm: () => {}, disarm: () => {} }
    const Comp = defineComponent({
      setup() {
        const target = ref<HTMLElement | null>(document.createElement('div'))
        const api = useInfiniteScroll({
          target: () => target.value,
          root: () => root,
          rootMargin: '120px',
          threshold: 0.1,
          canLoad: () => canLoad.value,
          onLoad,
        })
        exposed.arm = api.arm
        exposed.disarm = api.disarm
        return () => h('div')
      },
    })
    const wrapper = mount(Comp)
    return { wrapper, onLoad, canLoad, root, exposed }
  }

  it('arms on mount with the given root/threshold/rootMargin and loads once', () => {
    const { onLoad, root } = setup()
    expect(FakeIO.instances).toHaveLength(1)
    const io = FakeIO.instances[0]
    expect(io.options).toMatchObject({ root, rootMargin: '120px', threshold: 0.1 })
    expect(io.observed).toHaveLength(1)
    io.fire(false)
    expect(onLoad).not.toHaveBeenCalled()
    io.fire(true)
    expect(onLoad).toHaveBeenCalledTimes(1)
    // disarmed while in flight: a second entry does nothing
    io.fire(true)
    expect(onLoad).toHaveBeenCalledTimes(1)
  })

  it('does not load when canLoad is false', () => {
    const { onLoad, canLoad, exposed } = setup(false)
    FakeIO.instances[0].fire(true)
    expect(onLoad).not.toHaveBeenCalled()
    canLoad.value = true
    exposed.arm()
    FakeIO.instances[1].fire(true)
    expect(onLoad).toHaveBeenCalledTimes(1)
  })

  it('disarms the previous observer on re-arm and on unmount', () => {
    const { wrapper, exposed } = setup()
    const first = FakeIO.instances[0]
    exposed.arm()
    expect(first.disconnected).toBe(true)
    const second = FakeIO.instances[1]
    expect(FakeIO.instances).toHaveLength(2)
    wrapper.unmount()
    expect(second.disconnected).toBe(true)
  })

  it('unmount disconnects', async () => {
    const { wrapper } = setup()
    const io = FakeIO.instances[0]
    wrapper.unmount()
    await nextTick()
    expect(io.disconnected).toBe(true)
  })
})
