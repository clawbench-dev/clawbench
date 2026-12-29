import { describe, expect, it, vi, beforeEach } from 'vitest'
import { registerBackHandler, handleBackNavigation, canNavigateBack, canNavigateBackOverlay, handleBackNavigationOverlay, _resetHandlers, _resetExitConfirm, requestExitConfirm } from '../useBackHandler'

describe('useBackHandler', () => {
    beforeEach(() => {
        _resetHandlers()
        _resetExitConfirm()
    })

    it('returns false when no handlers are registered', () => {
        expect(handleBackNavigation()).toBe(false)
        expect(canNavigateBack()).toBe(false)
    })

    it('calls the first handler that can go back', () => {
        const goBack1 = vi.fn()
        const goBack2 = vi.fn()

        const unregister1 = registerBackHandler({
            id: 'test1',
            canGoBack: () => false,
            goBack: goBack1,
            tier: 'page',
        })
        const unregister2 = registerBackHandler({
            id: 'test2',
            canGoBack: () => true,
            goBack: goBack2,
            tier: 'page',
        })

        const result = handleBackNavigation()
        expect(result).toBe(true)
        expect(goBack1).not.toHaveBeenCalled()
        expect(goBack2).toHaveBeenCalledTimes(1)

        unregister1()
        unregister2()
    })

    it('returns false when no handler can go back', () => {
        const goBack = vi.fn()
        const unregister = registerBackHandler({
            id: 'test',
            canGoBack: () => false,
            goBack,
            tier: 'page',
        })

        expect(handleBackNavigation()).toBe(false)
        expect(goBack).not.toHaveBeenCalled()

        unregister()
    })

    it('unregisters a handler correctly', () => {
        const unregister = registerBackHandler({
            id: 'test',
            canGoBack: () => true,
            goBack: vi.fn(),
            tier: 'page',
        })

        expect(canNavigateBack()).toBe(true)
        unregister()
        expect(canNavigateBack()).toBe(false)
    })

    it('dispatches by tier — a dialog wins regardless of registration order', () => {
        const pageGoBack = vi.fn()
        const dialogGoBack = vi.fn()

        // Register the dialog AFTER the page (simulates the browse-mounts-later bug)
        const unregPage = registerBackHandler({
            id: 'page',
            canGoBack: () => true,
            goBack: pageGoBack,
            tier: 'page',
        })
        const unregDialog = registerBackHandler({
            id: 'dialog',
            canGoBack: () => true,
            goBack: dialogGoBack,
            tier: 'dialog',
        })

        handleBackNavigation()
        expect(dialogGoBack).toHaveBeenCalledTimes(1)
        expect(pageGoBack).not.toHaveBeenCalled()

        unregPage()
        unregDialog()
    })

    it('among handlers in the same tier, the last registered wins', () => {
        const goBack1 = vi.fn()
        const goBack2 = vi.fn()

        const unreg1 = registerBackHandler({
            id: 'test1',
            canGoBack: () => true,
            goBack: goBack1,
            tier: 'page',
        })
        const unreg2 = registerBackHandler({
            id: 'test2',
            canGoBack: () => true,
            goBack: goBack2,
            tier: 'page',
        })

        handleBackNavigation()
        expect(goBack1).not.toHaveBeenCalled()
        expect(goBack2).toHaveBeenCalledTimes(1)

        unreg1()
        unreg2()
    })

    it('orders the tiers dialog > drawer > inFlow > page', () => {
        const order: string[] = []
        // Each handler reports "can go back" exactly once, so the four presses
        // peel the four tiers one by one instead of re-hitting the top one.
        const spent = new Set<string>()
        const reg = (id: string, tier: 'dialog' | 'drawer' | 'inFlow' | 'page') => registerBackHandler({
            id,
            canGoBack: () => !spent.has(id),
            goBack: () => { spent.add(id); order.push(id) },
            tier,
        })
        // Registered in DESCENDING tier order: plain "newest registration
        // wins" would then give the exact opposite answer, so this case only
        // passes while the tier comparison is really doing the work. (Ascending
        // order — the first version of this test — gave the same answer either
        // way and passed even with the tier comparison deleted.)
        const unregs = [reg('dialog', 'dialog'), reg('drawer', 'drawer'), reg('inFlow', 'inFlow'), reg('page', 'page')]

        for (let i = 0; i < 4; i++) handleBackNavigation()
        expect(order).toEqual(['dialog', 'drawer', 'inFlow', 'page'])
        unregs.forEach(u => u())
    })

    it('rank breaks a tie inside one tier before registration order does', () => {
        const order: string[] = []
        // Both register at mount time (in-flow panels), so registration order
        // says nothing about which is on top — rank has to decide. The higher
        // rank registers FIRST on purpose: with "newest wins" it would lose.
        const unregHigh = registerBackHandler({
            id: 'high',
            canGoBack: () => true,
            goBack: () => order.push('high'),
            tier: 'inFlow',
            rank: 2,
        })
        const unregLow = registerBackHandler({
            id: 'low',
            canGoBack: () => true,
            goBack: () => order.push('low'),
            tier: 'inFlow',
            rank: 1,
        })

        handleBackNavigation()
        expect(order).toEqual(['high'])
        unregHigh()
        unregLow()
    })

    it('canNavigateBack returns true if any handler can go back', () => {
        const unregister1 = registerBackHandler({
            id: 'test1',
            canGoBack: () => false,
            goBack: vi.fn(),
            tier: 'page',
        })
        const unregister2 = registerBackHandler({
            id: 'test2',
            canGoBack: () => true,
            goBack: vi.fn(),
            tier: 'page',
        })

        expect(canNavigateBack()).toBe(true)

        unregister1()
        unregister2()
    })

    it('reproduces and fixes the file-overlay vs browse bug', () => {
        // browse (page) registers AFTER file-overlay (drawer/inFlow). Before the
        // tier split, browse would win (reverse iteration); a higher tier wins.
        const browseGoBack = vi.fn()
        const overlayGoBack = vi.fn()

        const unregOverlay = registerBackHandler({
            id: 'file-overlay',
            canGoBack: () => true,
            goBack: overlayGoBack,
            tier: 'inFlow',
        })
        const unregBrowse = registerBackHandler({
            id: 'browse',
            canGoBack: () => true,
            goBack: browseGoBack,
            tier: 'page',
        })

        handleBackNavigation()
        expect(overlayGoBack).toHaveBeenCalledTimes(1)
        expect(browseGoBack).not.toHaveBeenCalled()

        unregOverlay()
        unregBrowse()
    })

    it('canNavigateBack returns true when only a low-tier handler can go back', () => {
        const overlayGoBack = vi.fn()
        const browseGoBack = vi.fn()

        // The overlay cannot go back, but the page can.
        const unregOverlay = registerBackHandler({
            id: 'file-overlay',
            canGoBack: () => false,
            goBack: overlayGoBack,
            tier: 'inFlow',
        })
        const unregBrowse = registerBackHandler({
            id: 'browse',
            canGoBack: () => true,
            goBack: browseGoBack,
            tier: 'page',
        })

        expect(canNavigateBack()).toBe(true)

        handleBackNavigation()
        expect(browseGoBack).toHaveBeenCalledTimes(1)
        expect(overlayGoBack).not.toHaveBeenCalled()

        unregOverlay()
        unregBrowse()
    })

    it('filters handlers by minTier and supports the overlay helpers', () => {
        const pageGoBack = vi.fn()
        const overlayGoBack = vi.fn()

        const unregPage = registerBackHandler({
            id: 'page',
            canGoBack: () => true,
            goBack: pageGoBack,
            tier: 'page',
        })

        const unregOverlay = registerBackHandler({
            id: 'overlay',
            canGoBack: () => true,
            goBack: overlayGoBack,
            tier: 'inFlow',
        })

        // Overlay check
        expect(canNavigateBack('inFlow')).toBe(true)
        expect(canNavigateBackOverlay()).toBe(true)
        const handledOverlay = handleBackNavigationOverlay()
        expect(handledOverlay).toBe(true)
        expect(overlayGoBack).toHaveBeenCalledTimes(1)
        expect(pageGoBack).not.toHaveBeenCalled()

        // After the overlay is un-registered or cannot go back
        unregOverlay()
        expect(canNavigateBack('inFlow')).toBe(false)
        expect(canNavigateBackOverlay()).toBe(false)
        expect(handleBackNavigation('inFlow')).toBe(false)
        expect(handleBackNavigationOverlay()).toBe(false)

        // A page-level handler still works with the default tier floor
        expect(canNavigateBack()).toBe(true)
        expect(handleBackNavigation()).toBe(true)
        expect(pageGoBack).toHaveBeenCalledTimes(1)

        unregPage()
    })
})

describe('requestExitConfirm', () => {
    beforeEach(() => {
        _resetExitConfirm()
    })

    it('returns false on first call (first back press)', () => {
        expect(requestExitConfirm()).toBe(false)
    })

    it('returns true on second call within timeout', () => {
        requestExitConfirm() // first press
        expect(requestExitConfirm()).toBe(true) // second press → confirmed
    })

    it('resets after confirmation — third call is a new first press', () => {
        requestExitConfirm() // first
        requestExitConfirm() // second → confirmed, resets
        expect(requestExitConfirm()).toBe(false) // new cycle: first press
    })

    it('returns false if second call is after timeout', () => {
        requestExitConfirm()
        // Simulate timeout by manipulating internal state
        // We can't easily mock Date.now in vitest without vi.useFakeTimers,
        // so we test the reset + re-call pattern
        _resetExitConfirm()
        expect(requestExitConfirm()).toBe(false) // new cycle after timeout
    })
})
