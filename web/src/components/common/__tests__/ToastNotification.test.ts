import { describe, it, expect, vi } from 'vitest'
import { ref } from 'vue'
import { mount } from '@vue/test-utils'
import ToastNotification from '../ToastNotification.vue'
import { readWebFile } from '@/testUtils/readWebFile'

function makeToast(overrides = {}) {
  return {
    visible: ref(true),
    type: ref('info'),
    message: ref('Test message'),
    icon: ref(''),
    onClick: ref(null),
    dismiss: vi.fn(),
    pause: vi.fn(),
    resume: vi.fn(),
    ...overrides,
  }
}

function mountToast(toast) {
  return mount(ToastNotification, {
    props: { toast },
    global: { stubs: { Teleport: { template: '<div><slot/></div>' } } },
  })
}

describe('ToastNotification', () => {
  it('renders message when visible', () => {
    expect(mountToast(makeToast()).text()).toContain('Test message')
  })

  it('applies type class', () => {
    const wrapper = mountToast(makeToast({ type: ref('error') }))
    expect(wrapper.find('.toast').classes()).toContain('toast-error')
  })

  it('applies the warning class and its default glyph', () => {
    const wrapper = mountToast(makeToast({ type: ref('warning'), icon: ref('') }))
    expect(wrapper.find('.toast').classes()).toContain('toast-warning')
    expect(wrapper.find('.toast-icon').exists()).toBe(true)
  })

  // The icon is part of the toast's built-in structure: it renders for every
  // toast, including one that names no icon, falling back to the type default.
  it('renders an icon even when the caller names none', () => {
    const wrapper = mountToast(makeToast({ icon: ref(''), type: ref('success') }))
    expect(wrapper.find('.toast-icon').exists()).toBe(true)
  })

  it('renders the icon for a named key', () => {
    const wrapper = mountToast(makeToast({ icon: ref('attach') }))
    expect(wrapper.find('.toast-icon').exists()).toBe(true)
  })

  it('calls dismiss on click', async () => {
    const toast = makeToast()
    const wrapper = mountToast(toast)
    await wrapper.find('.toast').trigger('click')
    expect(toast.dismiss).toHaveBeenCalled()
  })

  it('calls onClick and dismiss when onClick is set', async () => {
    const onClick = vi.fn()
    const toast = makeToast({ onClick: ref(onClick) })
    const wrapper = mountToast(toast)
    await wrapper.find('.toast').trigger('click')
    expect(onClick).toHaveBeenCalled()
    expect(toast.dismiss).toHaveBeenCalled()
  })

  it('does not dismiss when the click ends a text selection inside the toast', async () => {
    // The text is selectable so it can be copied; releasing the mouse over the
    // selection must not close the toast (and fire onClick) mid-copy.
    const onClick = vi.fn()
    const toast = makeToast({ onClick: ref(onClick) })
    const wrapper = mountToast(toast)
    const textEl = wrapper.find('.toast-text').element
    const sel = vi.spyOn(window, 'getSelection').mockReturnValue({
      isCollapsed: false,
      anchorNode: textEl,
    } as unknown as Selection)
    await wrapper.find('.toast').trigger('click')
    expect(onClick).not.toHaveBeenCalled()
    expect(toast.dismiss).not.toHaveBeenCalled()
    sel.mockRestore()
  })

  it('still dismisses when the selection is outside the toast', async () => {
    // A selection left elsewhere on the page must not swallow the dismissal.
    const toast = makeToast()
    const wrapper = mountToast(toast)
    const sel = vi.spyOn(window, 'getSelection').mockReturnValue({
      isCollapsed: false,
      anchorNode: document.body,
    } as unknown as Selection)
    await wrapper.find('.toast').trigger('click')
    expect(toast.dismiss).toHaveBeenCalled()
    sel.mockRestore()
  })

  it('hides when not visible', () => {
    expect(mountToast(makeToast({ visible: ref(false) })).find('.toast').exists()).toBe(false)
  })

  // ── hover pause ──
  it('pauses the countdown on mouseenter and resumes on mouseleave', async () => {
    const toast = makeToast()
    const wrapper = mountToast(toast)
    await wrapper.find('.toast').trigger('mouseenter')
    expect(toast.pause).toHaveBeenCalled()
    await wrapper.find('.toast').trigger('mouseleave')
    expect(toast.resume).toHaveBeenCalled()
  })

  // ── loading type ──
  it('renders a spinner instead of the icon for the loading type', () => {
    const wrapper = mountToast(makeToast({ type: ref('loading'), icon: ref('sync'), message: ref('Forking session… 2s') }))
    expect(wrapper.find('.toast').classes()).toContain('toast-loading')
    expect(wrapper.find('.toast-spinner').exists()).toBe(true)
    // The icon slot must not also render — a spinner AND a glyph reads as two
    // conflicting signals.
    expect(wrapper.find('.toast-icon').exists()).toBe(false)
    expect(wrapper.text()).toContain('Forking session… 2s')
  })

  it('still renders the icon for non-loading types', () => {
    const wrapper = mountToast(makeToast({ type: ref('info'), icon: ref('sync') }))
    expect(wrapper.find('.toast-spinner').exists()).toBe(false)
    expect(wrapper.find('.toast-icon').exists()).toBe(true)
  })

  // The toast is a floating pill: jsdom resolves neither var() nor layout, so
  // the shape is pinned at the source level (same pattern as
  // chatActionBarShape.test.ts). `--radius-lg` (14px) left the short toasts
  // looking like rounded rectangles; a capsule needs the pill token.
  it('shapes the toast as a capsule via the pill radius token', () => {
    const source = readWebFile('src/components/common/ToastNotification.vue')
    const m = source.match(/\n\s*\.toast\s*\{([\s\S]*?)\n\s*\}/)
    expect(m, 'the .toast base rule should exist').not.toBeNull()
    const base = m![1]
    expect(base).toMatch(/border-radius:\s*var\(--radius-full\)/)
    expect(base, '--radius-lg is the rounded-rect that was replaced').not.toMatch(
      /border-radius:\s*var\(--radius-lg\)/,
    )
  })

  // Each context gets its own style: capsule for the light ones, a rounded
  // rectangle with a left bar for warning / error. Pinned at source level
  // because jsdom resolves neither var() nor layout.
  it('gives warning and error the rounded-rect + left-bar shape, distinct from the capsule', () => {
    const source = readWebFile('src/components/common/ToastNotification.vue')
    for (const cls of ['toast-warning', 'toast-error']) {
      const rule = source.match(new RegExp(`\\.${cls}\\s*\\{([\\s\\S]*?)\\n\\s*\\}`))
      expect(rule, `.${cls} rule should exist`).not.toBeNull()
      expect(rule![1]).toMatch(/border-radius:\s*var\(--radius-md\)/)
      const bar = source.match(new RegExp(`\\.${cls}::before\\s*\\{([\\s\\S]*?)\\n\\s*\\}`))
      expect(bar, `.${cls}::before bar should exist`).not.toBeNull()
      expect(bar![1]).toMatch(/position:\s*absolute/)
      expect(bar![1]).toMatch(/background:/)
    }
    // warning is the amber recipe; error the solid red one.
    const warning = source.match(/\.toast-warning\s*\{([\s\S]*?)\n\s*\}/)![1]
    expect(warning).toMatch(/--color-yellow/)
    const error = source.match(/\.toast-error\s*\{([\s\S]*?)\n\s*\}/)![1]
    expect(error).toMatch(/--color-red/)
    expect(error).toMatch(/color:\s*#fff/)
  })

  it('colours the success and info capsules from their own status tokens', () => {
    const source = readWebFile('src/components/common/ToastNotification.vue')
    const success = source.match(/\.toast-success\s*\{([\s\S]*?)\n\s*\}/)![1]
    expect(success).toMatch(/--color-success/)
    const infoIcon = source.match(/\.toast-info\s+\.toast-icon\s*\{([\s\S]*?)\n\s*\}/)![1]
    expect(infoIcon).toMatch(/--color-info/)
  })
})
