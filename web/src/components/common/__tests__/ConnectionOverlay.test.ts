import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { DOMWrapper, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick, type Ref } from 'vue'
import ConnectionOverlay from '@/components/common/ConnectionOverlay.vue'
import ServerSwitchDialog from '@/components/common/ServerSwitchDialog.vue'
import type { ConnectionOverlayMode } from '@/composables/useConnectionOverlay'

// Mock useConnectionOverlay so the component test focuses purely on RENDERING
// given a mode. The mode-computation logic (restart/reconnect/null + the
// reconnect delay) is covered by the composable's own test
// (__tests__/useConnectionOverlay.test.ts).
const mockMode = vi.hoisted(() => {
    // eslint-disable-next-line @typescript-eslint/no-require-imports
    const { ref } = require('vue') as typeof import('vue')
    return ref<ConnectionOverlayMode>(null)
})
vi.mock('@/composables/useConnectionOverlay', () => ({
    useConnectionOverlay: () => ({ mode: mockMode }),
}))

// The close button is gated on the HOST's answer (frameless desktop only).
// Pinned here so the two cases below do not depend on the test environment.
const windowControlsMock = vi.hoisted(() => {
    // eslint-disable-next-line @typescript-eslint/no-require-imports
    const { ref } = require('vue') as typeof import('vue')
    return {
        hasControls: false,
        isMaximized: ref(false),
        minimize: vi.fn(),
        toggleMaximize: vi.fn(),
        close: vi.fn(),
    }
})
vi.mock('@/composables/useWindowControls', () => ({
    useWindowControls: () => ({
        hasCustomControls: windowControlsMock.hasControls,
        isMaximized: windowControlsMock.isMaximized,
        minimize: windowControlsMock.minimize,
        toggleMaximize: windowControlsMock.toggleMaximize,
        close: windowControlsMock.close,
    }),
}))

const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    messages: {
        zh: {
            systemResources: { overlayReconnecting: '连接断开，正在重连…' },
            settings: { restartingPleaseWait: '正在重启，请稍候…' },
            login: { switchServer: '切换服务端' },
            appHeader: {
                windowClose: '关闭',
                windowMinimize: '最小化',
                windowMaximize: '最大化',
                windowRestore: '向下还原',
            },
        },
    },
})

const LucideStub = { template: '<span class="lucide-stub" />' }

function $(selector: string) {
    return document.body.querySelector(selector) as HTMLElement | null
}

function mountOverlay() {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const wrapper = mount(ConnectionOverlay, {
        attachTo: container,
        global: {
            plugins: [i18n],
            stubs: { 'lucide-vue-next': LucideStub },
        },
    })
    return { wrapper, container }
}

describe('ConnectionOverlay', () => {
    // Every mounted instance, so cleanup can UNMOUNT them.
    //
    // Removing the teleported elements from <body> is not enough: the Vue
    // instance stays alive and keeps its teleport target registered, so each
    // later mount leaves another live copy behind (CI measured SIX
    // `.connection-overlay` nodes by the time the last case ran). `$()` queries
    // document.body and returns the first match, so it could be looking at a
    // dead instance while the live one behaved correctly.
    const mounted: { wrapper: ReturnType<typeof mountOverlay>['wrapper']; container: HTMLDivElement }[] = []

    beforeEach(() => {
        mockMode.value = null
        windowControlsMock.hasControls = false
        windowControlsMock.close.mockClear()
        // Start from a clean <body>. The component teleports there, and a case
        // that throws still runs afterEach — but a stale node from a case that
        // died before cleanup would otherwise be the FIRST match for `$()`.
        document.body.querySelectorAll('.connection-overlay').forEach(el => el.remove())
        document.body.querySelectorAll('.modal-overlay').forEach(el => el.remove())
    })

    afterEach(() => {
        for (const { wrapper, container } of mounted.splice(0)) {
            wrapper.unmount()
            container.remove()
        }
        // Belt and braces: drop anything a failed case left teleported.
        document.body.querySelectorAll('.connection-overlay').forEach(el => el.remove())
        document.body.querySelectorAll('.modal-overlay').forEach(el => el.remove())
    })

    async function mountAndWait() {
        const m = mountOverlay()
        mounted.push(m)
        await nextTick()
        return m.wrapper
    }

    it('renders nothing when mode is null', async () => {
        mockMode.value = null
        await mountAndWait()
        expect($('.connection-overlay')).toBeNull()
    })

    it('renders reconnect mask with server icon, spinner and text', async () => {
        mockMode.value = 'reconnect'
        await mountAndWait()
        const overlay = $('.connection-overlay')
        expect(overlay).not.toBeNull()
        expect($('.connection-overlay__icon')).not.toBeNull()
        expect($('.connection-overlay__spinner')).not.toBeNull()
        expect($('.connection-overlay__text')?.textContent).toContain('连接断开，正在重连…')
    })

    it('renders restart mask immediately with restart text, taking priority', async () => {
        mockMode.value = 'restart'
        await mountAndWait()
        const overlay = $('.connection-overlay')
        expect(overlay).not.toBeNull()
        expect($('.connection-overlay__text')?.textContent).toContain('正在重启，请稍候…')
    })

    it('shows the reconnect overlay only while mode is reconnect', async () => {
        mockMode.value = 'reconnect'
        await mountAndWait()
        expect($('.connection-overlay')).not.toBeNull()

        // Mount a second instance with a null mode and verify it stays hidden.
        mockMode.value = null
        const second = mountOverlay()
        await nextTick()
        expect(second.wrapper.find('.connection-overlay').exists()).toBe(false)
        if (second.container.parentNode) document.body.removeChild(second.container)
    })

    // The mask covers the whole screen including the header's server button, so
    // without this escape hatch a reconnect that never succeeds leaves the user
    // with no way to reach another server.
    // 20 s budget: the default 5 s is not enough on a CI runner running three
    // vitest workers (measured: this case died at 5239 ms with a bare "test
    // timed out", which says nothing about which assertion was waiting). The
    // work is one mount, one click and two render flushes — nothing is slow by
    // design, so the budget is the only knob.
    it('offers a switch-server escape hatch while reconnecting', { timeout: 20_000 }, async () => {
        mockMode.value = 'reconnect'
        const wrapper = await mountAndWait()

        // Take the button from the LAST mask in <body>, not the first: this
        // case's own mask is the most recently teleported one. `$()` returns
        // the first match, which on CI could be a stale mask that a previous
        // case left behind — clicking that one changed a dead instance's state
        // and left `open` false (measured: "expected false to be true").
        const masks = document.body.querySelectorAll('.connection-overlay')
        expect(masks.length).toBeGreaterThan(0)
        const maskCountBefore = masks.length
        const btn = masks[masks.length - 1].querySelector('.connection-overlay__switch') as HTMLElement | null
        expect(btn).not.toBeNull()
        expect(btn?.textContent).toContain('切换服务端')

        // `DOMWrapper.trigger` rather than the native `el.click()`: it awaits
        // the render flush, so the assertions below see the post-click state.
        // The native call left `open` false on CI (measured "expected false to
        // be true") even though the same code passed locally.
        await new DOMWrapper(btn!).trigger('click')

        // The dialog is up and the mask is out of the way (it would otherwise
        // paint above the dialog at --z-popover).
        //
        // Asserted through the dialog's own state, not by querying <body>:
        // the mask is teleported there, and anything an earlier case left
        // behind makes a body-wide selector depend on unrelated history (CI
        // kept failing on exactly that, while the same code passed locally).
        const dialog = wrapper.findComponent(ServerSwitchDialog)
        expect(dialog.props('open')).toBe(true)
        // The mask yields to the dialog (it would paint above it at --z-popover).
        //
        // Compared against the count from BEFORE the click, not against null:
        // the mask is teleported to <body>, so a leftover from an earlier case
        // would make `=== null` fail on unrelated history. What this case
        // promises is that ITS mask goes away.
        await expect
            .poll(() => document.body.querySelectorAll('.connection-overlay').length, { timeout: 10_000 })
            .toBe(maskCountBefore - 1)

        // Closing the dialog brings the mask back while still disconnected.
        dialog.vm.$emit('close')
        await nextTick()
        expect(dialog.props('open')).toBe(false)
    })

    it('does not offer the switch-server escape hatch while restarting', async () => {
        mockMode.value = 'restart'
        await mountAndWait()
        expect($('.connection-overlay')).not.toBeNull()
        expect($('.connection-overlay__switch')).toBeNull()
    })

    // The mask covers the header's window controls, so on the frameless desktop
    // it is the only way to minimize, maximize or close the client while a
    // reconnect is in flight.
    it('offers the window-control cluster on the frameless desktop and wires all three', async () => {
        windowControlsMock.hasControls = true
        windowControlsMock.isMaximized.value = false
        windowControlsMock.minimize.mockClear()
        windowControlsMock.toggleMaximize.mockClear()
        mockMode.value = 'reconnect'
        await mountAndWait()

        const masks = document.body.querySelectorAll('.connection-overlay')
        expect(masks.length).toBeGreaterThan(0)
        const controls = masks[masks.length - 1].querySelector('.connection-overlay__controls') as HTMLElement | null
        expect(controls).not.toBeNull()
        const buttons = [...controls!.querySelectorAll('.connection-overlay__control')]
        expect(buttons.length).toBe(3)
        expect(buttons[0].getAttribute('aria-label')).toBe('最小化')
        expect(buttons[1].getAttribute('aria-label')).toBe('最大化')
        expect(buttons[2].getAttribute('aria-label')).toBe('关闭')
        expect(buttons[2].classList.contains('connection-overlay__control--close')).toBe(true)

        await new DOMWrapper(buttons[0]).trigger('click')
        await new DOMWrapper(buttons[1]).trigger('click')
        await new DOMWrapper(buttons[2]).trigger('click')
        expect(windowControlsMock.minimize).toHaveBeenCalledTimes(1)
        expect(windowControlsMock.toggleMaximize).toHaveBeenCalledTimes(1)
        expect(windowControlsMock.close).toHaveBeenCalledTimes(1)
    })

    it('shows the restore glyph and label while the window is maximized', async () => {
        windowControlsMock.hasControls = true
        windowControlsMock.isMaximized.value = true
        mockMode.value = 'reconnect'
        await mountAndWait()
        const masks = document.body.querySelectorAll('.connection-overlay')
        const buttons = [...masks[masks.length - 1].querySelectorAll('.connection-overlay__control')]
        expect(buttons[1].getAttribute('aria-label')).toBe('向下还原')
        windowControlsMock.isMaximized.value = false
    })

    it('keeps the controls while the restart mask is up', async () => {
        windowControlsMock.hasControls = true
        mockMode.value = 'restart'
        await mountAndWait()
        const masks = document.body.querySelectorAll('.connection-overlay')
        expect(masks[masks.length - 1].querySelector('.connection-overlay__controls')).not.toBeNull()
    })

    it('shows no window controls when the host has a native title bar', async () => {
        windowControlsMock.hasControls = false
        mockMode.value = 'reconnect'
        await mountAndWait()
        const masks = document.body.querySelectorAll('.connection-overlay')
        expect(masks[masks.length - 1].querySelector('.connection-overlay__controls')).toBeNull()
    })
})
