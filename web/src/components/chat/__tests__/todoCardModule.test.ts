// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest'

/** The built-in todo card is plain browser JavaScript served from the app dir. */
async function loadModule(): Promise<any> {
  return await import(
    /* @vite-ignore */ '../../../../../internal/apphost/builtin/todo-app/card.js'
  )
}

function context(overrides: Record<string, unknown> = {}) {
  return {
    app: 'todo-app',
    kind: 'hosted',
    data: { id: 1 },
    card: { action: 'todo', title: '待办', brief: '待办 #1', details: { id: 1 } },
    theme: 'light',
    locale: 'zh',
    uiScale: 1,
    host: {
      readCard: () => Promise.resolve({ id: 1, title: '买牛奶', done: false, createdAt: '2026-12-03T10:00:00Z' }),
      request: vi.fn(),
      invoke: vi.fn(),
      open: vi.fn(),
      isVisible: () => true,
      onVisible: () => () => {},
      act: vi.fn(() => Promise.resolve()),
      onTheme: () => () => {},
      ...overrides,
    },
  }
}

describe('todo card module', () => {
  it('draws the todo and completes it through the app backend', async () => {
    const mod = await loadModule()
    const root = document.createElement('div')
    document.body.appendChild(root)
    const request = vi.fn(() => Promise.resolve({ id: 1, title: '买牛奶', done: true, createdAt: '2026-12-03T10:00:00Z' }))
    const act = vi.fn(() => Promise.resolve())
    const ctx = context({ request, act })

    const cleanup = mod.mount(root, ctx)
    await Promise.resolve()
    await Promise.resolve()

    expect(root.classList.contains('todo-card')).toBe(true)
    expect(root.textContent).toContain('买牛奶')
    expect(root.textContent).toContain('完成')

    ;(root.querySelector('.tc-btn') as HTMLButtonElement).click()
    await Promise.resolve()
    await Promise.resolve()

    expect(request).toHaveBeenCalledWith('POST', '/api/todos/1/toggle')
    expect(act).toHaveBeenCalledWith('complete', { id: 1 })
    expect(root.textContent).toContain('重新打开')

    cleanup()
    expect(root.classList.contains('todo-card')).toBe(false)
    root.remove()
  })

  it('opens the app page through the host', async () => {
    const mod = await loadModule()
    const root = document.createElement('div')
    document.body.appendChild(root)
    const open = vi.fn()
    const cleanup = mod.mount(root, context({ open }))
    await Promise.resolve()
    await Promise.resolve()

    ;(root.querySelector('.tc-open') as HTMLButtonElement).click()
    expect(open).toHaveBeenCalledWith({ app: 'todo-app' })

    cleanup()
    root.remove()
  })

  it('exposes the four capability actions from the card', async () => {
    const mod = await loadModule()
    const root = document.createElement('div')
    document.body.appendChild(root)
    const request = vi.fn((_method: string, path: string) => {
      if (path === '/api/summary') return Promise.resolve({ text: '先做最要紧的那件' })
      if (path === '/api/import') return Promise.resolve({ imported: 2 })
      if (path === '/api/share') return Promise.resolve({ url: '/share/tok' })
      if (path === '/api/remind') return Promise.resolve({ created: true })
      return Promise.resolve({})
    })
    const cleanup = mod.mount(root, context({ request }))
    await Promise.resolve()
    await Promise.resolve()

    ;(root.querySelector('.tc-act-summary') as HTMLButtonElement).click()
    await Promise.resolve()
    await Promise.resolve()
    expect(request).toHaveBeenCalledWith('POST', '/api/summary')
    expect(root.textContent).toContain('先做最要紧的那件')

    ;(root.querySelector('.tc-act-import') as HTMLButtonElement).click()
    await Promise.resolve()
    await Promise.resolve()
    expect(request).toHaveBeenCalledWith('POST', '/api/import', { path: 'TODO.md' })
    expect(root.textContent).toContain('已导入 2 条')

    ;(root.querySelector('.tc-act-share') as HTMLButtonElement).click()
    await Promise.resolve()
    await Promise.resolve()
    expect(root.querySelector('.tc-out a')?.getAttribute('href')).toBe('/share/tok')

    ;(root.querySelector('.tc-act-remind') as HTMLButtonElement).click()
    await Promise.resolve()
    await Promise.resolve()
    expect(root.textContent).toContain('已创建每天 9 点')

    cleanup()
    root.remove()
  })

  it('shows a deleted state when the todo is gone', async () => {
    const mod = await loadModule()
    const root = document.createElement('div')
    document.body.appendChild(root)
    const cleanup = mod.mount(root, context({
      readCard: () => Promise.reject(Object.assign(new Error('404'), { status: 404 })),
    }))
    await Promise.resolve()
    await Promise.resolve()

    expect(root.textContent).toContain('待办已删除')
    cleanup()
    root.remove()
  })
})
