import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { handleBackNavigation, canNavigateBack, registerBackHandler, _resetHandlers } from '../useBackHandler'

// Mock the lifecycle hooks so the registration can be driven by hand: the
// predicate has to be evaluated lazily on each back press, not at mount.
const mountedCallbacks: (() => void)[] = []
const unmountedCallbacks: (() => void)[] = []

vi.mock('vue', async () => {
    const actual = await vi.importActual('vue')
    return {
        ...actual,
        onMounted: (cb: () => void) => mountedCallbacks.push(cb),
        onBeforeUnmount: (cb: () => void) => unmountedCallbacks.push(cb),
    }
})

describe('usePanelBack', () => {
    let usePanelBack: typeof import('../useBackHandler')['usePanelBack']

    beforeEach(async () => {
        _resetHandlers()
        mountedCallbacks.length = 0
        unmountedCallbacks.length = 0
        const mod = await import('../useBackHandler')
        usePanelBack = mod.usePanelBack
    })

    afterEach(() => {
        unmountedCallbacks.forEach(cb => cb())
        unmountedCallbacks.length = 0
        mountedCallbacks.length = 0
        _resetHandlers()
    })

    it('registers on mount and unregisters on unmount', () => {
        const goBack = vi.fn()

        usePanelBack('test-page', { active: () => true, canGoBack: () => true, goBack })
        mountedCallbacks.forEach(cb => cb())

        expect(handleBackNavigation()).toBe(true)
        expect(goBack).toHaveBeenCalledTimes(1)

        unmountedCallbacks.forEach(cb => cb())
        expect(canNavigateBack()).toBe(false)
    })

    it('respects canGoBack', () => {
        let hasLevel = false
        const goBack = vi.fn()

        usePanelBack('test-page', { active: () => true, canGoBack: () => hasLevel, goBack })
        mountedCallbacks.forEach(cb => cb())

        expect(handleBackNavigation()).toBe(false)
        expect(goBack).not.toHaveBeenCalled()

        hasLevel = true
        expect(handleBackNavigation()).toBe(true)
        expect(goBack).toHaveBeenCalledTimes(1)
    })

    it('folds the visibility check in: an inactive page never answers', () => {
        let visible = false
        const goBack = vi.fn()

        usePanelBack('test-page', { active: () => visible, canGoBack: () => true, goBack })
        mountedCallbacks.forEach(cb => cb())

        // The page is mounted (panels are kept alive by v-show) but hidden, so
        // it must not swallow a back press meant for whatever is on screen.
        expect(canNavigateBack()).toBe(false)
        expect(handleBackNavigation()).toBe(false)
        expect(goBack).not.toHaveBeenCalled()

        visible = true
        expect(handleBackNavigation()).toBe(true)
        expect(goBack).toHaveBeenCalledTimes(1)
    })

    it('a visible overlay outranks an active page', () => {
        const pageGoBack = vi.fn()
        const drawerGoBack = vi.fn()

        usePanelBack('test-page', { active: () => true, canGoBack: () => true, goBack: pageGoBack })
        mountedCallbacks.forEach(cb => cb())

        const unregisterDrawer = registerBackHandler({
            id: 'drawer',
            canGoBack: () => true,
            goBack: drawerGoBack,
            tier: 'drawer',
        })

        handleBackNavigation()
        expect(drawerGoBack).toHaveBeenCalledTimes(1)
        expect(pageGoBack).not.toHaveBeenCalled()

        unregisterDrawer()
    })
})
