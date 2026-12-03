import { describe, expect, it, vi } from 'vitest'

/**
 * The built-in task card is plain browser JavaScript, served from the app
 * directory. This mounts it directly, without the Vue host, to pin what the
 * module itself draws.
 */
async function loadModule(): Promise<any> {
  return await import(
    /* @vite-ignore */ '../../../../../internal/apphost/builtin/task-card/card.js'
  )
}

function context(task: unknown, overrides: Record<string, unknown> = {}) {
  return {
    data: { id: 42 },
    card: { action: 'scheduled-task', title: 'Task', brief: 'Task #42 created', details: { id: 42 } },
    theme: 'light',
    locale: 'en',
    uiScale: 1,
    host: {
      readCard: () => Promise.resolve(task),
      open: vi.fn(),
      isVisible: () => true,
      onVisible: () => () => {},
      act: () => Promise.resolve(),
      onTheme: () => () => {},
      ...overrides,
    },
  }
}

describe('task-card module', () => {
  it('draws the schedule and an open button', async () => {
    const mod = await loadModule()
    const root = document.createElement('div')
    document.body.appendChild(root)

    const cleanup = mod.mount(root, context({
      id: 42,
      name: 'Nightly build',
      cronExpr: '0 1 * * *',
      agentId: 'agent-a',
      status: 'active',
      repeatMode: 'forever',
    }))
    await Promise.resolve()
    await Promise.resolve()

    expect(root.classList.contains('cb-task-card')).toBe(true)
    expect(root.textContent).toContain('0 1 * * *')
    expect(root.textContent).toContain('Open task')

    cleanup()
    expect(root.classList.contains('cb-task-card')).toBe(false)
    expect(root.textContent).toBe('')
    root.remove()
  })

  it('turns into deleted state when a later read returns 404', async () => {
    vi.useFakeTimers()
    try {
      const mod = await loadModule()
      const root = document.createElement('div')
      document.body.appendChild(root)
      const readCard = vi.fn()
        .mockResolvedValueOnce({
          id: 42, name: 'Nightly', cronExpr: '0 1 * * *',
          status: 'active', repeatMode: 'forever',
        })
        .mockRejectedValueOnce(Object.assign(new Error('404'), { status: 404 }))

      const cleanup = mod.mount(root, context({ id: 42 }, { readCard }))
      await vi.advanceTimersByTimeAsync(0)
      expect(root.textContent).toContain('Schedule')

      await vi.advanceTimersByTimeAsync(30000)
      expect(root.textContent).toContain('Task deleted')

      cleanup()
      root.remove()
    } finally {
      vi.useRealTimers()
    }
  })

  it('opens the task page through the host', async () => {
    const mod = await loadModule()
    const root = document.createElement('div')
    document.body.appendChild(root)
    const open = vi.fn()

    const cleanup = mod.mount(root, context(
      { id: 42, name: 'Nightly', cronExpr: '* * * * *', status: 'active', repeatMode: 'forever' },
      { open },
    ))
    await Promise.resolve()
    await Promise.resolve()

    ;(root.querySelector('.cb-open') as HTMLButtonElement).click()
    expect(open).toHaveBeenCalledWith({ tab: 'tasks', id: 42 })

    cleanup()
    root.remove()
  })

  it('shows a deleted state when the task is gone', async () => {
    const mod = await loadModule()
    const root = document.createElement('div')
    document.body.appendChild(root)

    const cleanup = mod.mount(root, {
      ...context(null),
      host: {
        ...context(null).host,
        readCard: () => Promise.reject(Object.assign(new Error('404'), { status: 404 })),
      },
    })
    await Promise.resolve()
    await Promise.resolve()

    expect(root.textContent).toContain('Task deleted')
    cleanup()
    root.remove()
  })
})
