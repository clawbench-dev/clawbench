import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import {
  appDataScope,
  bumpDataRevision,
  dataRevision,
  resetDataRevisionForTest,
  useDataRefresh,
} from '../useDataRevision'

/**
 * 订阅者必须在组件里注册：`watch` 的默认刷新回调交给组件更新队列，裸
 * `nextTick()` 推不动它。这里挂一个空壳组件，返回它注册的 watch 的停止函数。
 */
function subscribe(scopes: string[], refresh: () => void): () => void {
  let stop: () => void = () => {}
  const wrapper = mount(defineComponent({
    setup() {
      stop = useDataRefresh(scopes as never, refresh)
      return () => null
    },
  }))
  mounted.push(wrapper)
  return stop
}

const mounted: Array<{ unmount: () => void }> = []
afterEach(() => {
  for (const w of mounted.splice(0)) w.unmount()
})

async function flush(): Promise<void> {
  await Promise.resolve()
  await nextTick()
}

describe('data revision bus', () => {
  it('bumps only the named scopes', () => {
    resetDataRevisionForTest()
    bumpDataRevision('project', 'tasks')
    expect(dataRevision('project')).toBe(1)
    expect(dataRevision('tasks')).toBe(1)
    expect(dataRevision('files')).toBe(0)
  })

  it('ignores empty scope names so callers can pass optional ids', () => {
    resetDataRevisionForTest()
    bumpDataRevision('', null, undefined, appDataScope('todo-app'))
    expect(dataRevision('')).toBe(0)
    expect(dataRevision('app:todo-app')).toBe(1)
  })

  it('refreshes a subscriber when its scope changes, and only then', async () => {
    resetDataRevisionForTest()
    const refresh = vi.fn()
    subscribe(['app:todo-app'], refresh)

    bumpDataRevision('project')
    await flush()
    expect(refresh).not.toHaveBeenCalled()

    bumpDataRevision('app:todo-app')
    await flush()
    expect(refresh).toHaveBeenCalledTimes(1)
  })

  it('does not call the subscriber on registration', () => {
    resetDataRevisionForTest()
    const refresh = vi.fn()
    subscribe(['project'], refresh)
    expect(refresh).not.toHaveBeenCalled()
  })

  it('stops calling after the returned stop function runs', async () => {
    resetDataRevisionForTest()
    const refresh = vi.fn()
    const stop = subscribe(['files'], refresh)
    stop()

    bumpDataRevision('files')
    await flush()
    expect(refresh).not.toHaveBeenCalled()
  })

  it('does not loop when the refresh itself writes reactive state', async () => {
    // 回归：计数器以前放在 reactive() 里，订阅者在回调里改列表状态（读写了
    // 同一张响应式图）会让 watch 无限重跑，Vue 最后报 "Maximum recursive updates"。
    resetDataRevisionForTest()
    const list = ref<string[]>([])
    let calls = 0
    subscribe(['project'], () => {
      calls++
      list.value = [...list.value, 'x']
    })

    bumpDataRevision('project')
    await flush()
    await flush()
    expect(calls).toBe(1)
  })
})
