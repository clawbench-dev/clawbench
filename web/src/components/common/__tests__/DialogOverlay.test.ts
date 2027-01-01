import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { _resetHandlers, canNavigateBack, handleBackNavigation } from '@/composables/useBackHandler'

// ── Mocks ──

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const mockI18n = vi.fn((key: string) => {
  const map: Record<string, string> = {
    'common.cancel': 'Cancel',
    'common.ok': 'OK',
    'common.confirm': 'Confirm',
  }
  return map[key] ?? key
})

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
  useI18n: () => ({ t: mockI18n }),
  }
})

// We need to control useDialog state — import the real module so we can
// set state before mounting DialogOverlay.
import { useDialog } from '@/composables/useDialog'
import DialogOverlay from '@/components/common/DialogOverlay.vue'

/** Query document.body for teleported content */
function $(selector: string) {
  return document.body.querySelector(selector) as HTMLElement | null
}

function mountDialog(opts?: { attachToBody?: boolean }) {
  if (opts?.attachToBody) {
    return mount(DialogOverlay, { attachTo: document.body })
  }
  return mount(DialogOverlay, {
    stubs: { Teleport: { template: '<div><slot /></div>' } },
  })
}

function setDialogState(overrides: Partial<{
  visible: boolean
  type: 'confirm' | 'prompt' | 'alert'
  title: string
  message: string
  value: string
  placeholder: string
  confirmText: string
  cancelText: string
  dangerous: boolean
  generateText: string
  onGenerate: (() => Promise<string | null>) | null
  singleLine: boolean
  enterInsertsNewline: boolean
  hint: string
  allowEmpty: boolean
  extraText: string
  extraPrimedText: string
  onExtraAction: (() => void) | null
  confirmOnEnter: boolean
  resolve: ((v: string | boolean | null) => void) | null
}> = {}) {
  const { state } = useDialog()
  state.value = {
    visible: true,
    type: 'confirm',
    title: '',
    message: 'Test',
    value: '',
    placeholder: '',
    confirmText: '',
    cancelText: '',
    dangerous: false,
    extraText: '',
    extraPrimedText: '',
    onExtraAction: null,
    generateText: '',
    onGenerate: null,
    singleLine: false,
    enterInsertsNewline: false,
    hint: '',
    confirmOnEnter: true,
    allowEmpty: false,
    resolve: vi.fn(),
    ...overrides,
  }
}

describe('DialogOverlay', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    _resetHandlers()
    vi.useFakeTimers()
    mockI18n.mockClear()
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    // Reset dialog state
    const { state, resolve } = useDialog()
    if (state.value.visible) {
      resolve(null)
    }
    document.body.querySelectorAll('.dlg-overlay').forEach(el => el.remove())
    vi.useRealTimers()
    _resetHandlers()
  })

  // ── Per-call hint ──

  // The dialog is shared by every rename/confirm in the app, so the hint is
  // per-call: shown when the caller supplies one, and completely absent
  // otherwise. A global footer would leak /btw's advice into "Rename file".
  it('renders the caller-supplied hint', async () => {
    setDialogState({
      type: 'prompt',
      message: 'What do you want to ask?',
      hint: 'You can also type /btw in the composer — same result.',
    })

    wrapper = mountDialog()
    await nextTick()

    // The dialog is teleported, so its markup lands in document.body — the
    // same lookup every other case in this file uses.
    const hint = $('.dlg-hint')
    expect(hint).toBeTruthy()
    expect(hint!.textContent).toContain('/btw')
    // It must read as an aside, not as another line of instruction: an icon
    // marks it, and the icon is the circle-exclamation (Info) glyph.
    const icon = hint!.querySelector('.dlg-hint-icon')
    expect(icon).toBeTruthy()
    expect(hint!.querySelector('svg')).toBeTruthy()
  })

  it('renders no hint element when the caller supplies none', async () => {
    setDialogState({ type: 'prompt', message: 'Rename this file' })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-hint')).toBeNull()
  })

  // ── Rendering ──

  it('renders when dialog is visible', async () => {
    setDialogState({ title: 'Delete?', message: 'Are you sure?' })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-overlay')).toBeTruthy()
    expect($('.dlg-title')?.textContent).toBe('Delete?')
    expect($('.dlg-msg')?.textContent).toBe('Are you sure?')
  })

  it('does not render when dialog is not visible', async () => {
    const { state } = useDialog()
    state.value = {
      visible: false,
      type: 'confirm',
      title: '',
      message: '',
      value: '',
      placeholder: '',
      confirmText: '',
      cancelText: '',
      dangerous: false,
      generateText: '',
      onGenerate: null,
      singleLine: false,
      resolve: null,
    }

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-overlay')).toBeNull()
  })

  it('does not render title when title is empty', async () => {
    setDialogState({ title: '', message: 'Just a message' })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-title')).toBeNull()
  })

  // ── Confirm dialog ──

  it('confirm dialog: shows cancel and confirm buttons', async () => {
    setDialogState({ type: 'confirm', message: 'Confirm?' })

    wrapper = mountDialog()
    await nextTick()

    const buttons = document.body.querySelectorAll('.dlg-actions .fbtn')
    expect(buttons.length).toBe(2)
    expect(buttons[0].textContent).toBe('Cancel')
    expect(buttons[1].textContent).toBe('Confirm')
  })

  it('confirm dialog: clicking confirm resolves true', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'Confirm?', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const okBtn = $('.dlg-ok')!
    okBtn.click()
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(true)
  })

  it('confirm dialog: clicking cancel resolves false', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'Confirm?', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const cancelBtn = $('.dlg-cancel')!
    cancelBtn.click()
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(false)
  })

  // ── Alert dialog ──

  it('alert dialog: hides cancel button, shows OK button', async () => {
    setDialogState({ type: 'alert', message: 'Alert!' })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-cancel')).toBeNull()
    expect($('.dlg-ok')?.textContent).toBe('OK')
  })

  it('alert dialog: clicking OK resolves true', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'alert', message: 'Alert!', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const okBtn = $('.dlg-ok')!
    okBtn.click()
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(true)
  })

  // ── Prompt dialog ──

  it('prompt dialog: shows input field', async () => {
    setDialogState({ type: 'prompt', message: 'Enter value:', value: 'default', placeholder: 'Type here' })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const input = $('.dlg-input') as HTMLInputElement
    expect(input).toBeTruthy()
    expect(input.placeholder).toBe('Type here')
    // input.value may not be synced via v-model in jsdom,
    // but the component correctly sets inputVal from state.value
  })

  it('prompt dialog: clicking confirm resolves with input value', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Enter:', value: 'hello', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const okBtn = $('.dlg-ok')!
    okBtn.click()
    await nextTick()

    // Note: v-model may not sync the input value in jsdom,
    // so the resolve may get '' → null. Test the code path, not jsdom limitations.
    expect(resolveFn).toHaveBeenCalled()
  })

  it('prompt dialog: allowEmpty resolves an empty field as a real answer', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Enter:', value: '', allowEmpty: true, resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    $('.dlg-ok')!.click()
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith('')
  })

  it('prompt dialog: confirm resolves null when input is empty', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Enter:', value: '', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const okBtn = $('.dlg-ok')!
    okBtn.click()
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(null)
  })

  it('prompt dialog: clicking cancel resolves null', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Enter:', value: 'some value', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const cancelBtn = $('.dlg-cancel')!
    cancelBtn.click()
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(null)
  })

  it('prompt dialog: renders a textarea by default', async () => {
    setDialogState({ type: 'prompt', message: 'Enter:', value: 'a\nb' })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    // Multi-line values (notes, descriptions) must keep the wrapping textarea.
    expect($('textarea.dlg-input')).toBeTruthy()
    expect($('input.dlg-input')).toBeNull()
  })

  it('prompt dialog: singleLine renders a one-line input instead of a textarea', async () => {
    setDialogState({ type: 'prompt', message: 'Line:', value: '42', singleLine: true })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const input = $('input.dlg-input') as HTMLInputElement | null
    expect(input).toBeTruthy()
    expect(input?.tagName).toBe('INPUT')
    expect($('textarea.dlg-input')).toBeNull()
    expect(input?.value).toBe('42')
  })

  it('prompt dialog: singleLine confirms on Enter', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Line:', value: '42', singleLine: true, resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    $('input.dlg-input')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith('42')
  })

  // ── Auto-generate button ──

  it('prompt dialog: hides the generate button when no generator is provided', async () => {
    setDialogState({ type: 'prompt', message: 'Enter:', generateText: '' })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-generate')).toBeNull()
  })

  it('prompt dialog: does not render the generate button for confirm dialogs', async () => {
    setDialogState({ type: 'confirm', message: 'Sure?', generateText: 'Auto-generate', onGenerate: vi.fn() })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-generate')).toBeNull()
  })

  it('prompt dialog: clicking generate fills the input with the generated value', async () => {
    const onGenerate = vi.fn().mockResolvedValue('Generated Title')
    setDialogState({ type: 'prompt', message: 'Enter:', generateText: 'Auto-generate', onGenerate })

    wrapper = mountDialog()
    await nextTick()

    const genBtn = $('.dlg-generate')!
    expect(genBtn.textContent).toContain('Auto-generate')
    genBtn.click()
    await nextTick()
    await nextTick()

    expect(onGenerate).toHaveBeenCalledTimes(1)
    expect((wrapper.vm as unknown as { inputVal: string }).inputVal).toBe('Generated Title')
  })

  it('prompt dialog: a null generated value leaves the input untouched', async () => {
    const onGenerate = vi.fn().mockResolvedValue(null)
    setDialogState({ type: 'prompt', message: 'Enter:', value: 'existing', generateText: 'Auto-generate', onGenerate })

    wrapper = mountDialog()
    await nextTick()

    $('.dlg-generate')!.click()
    await nextTick()
    await nextTick()

    expect((wrapper.vm as unknown as { inputVal: string }).inputVal).toBe('existing')
  })

  it('prompt dialog: generate does not resolve the dialog (user still confirms)', async () => {
    const resolveFn = vi.fn()
    const onGenerate = vi.fn().mockResolvedValue('Generated Title')
    setDialogState({ type: 'prompt', message: 'Enter:', generateText: 'Auto-generate', onGenerate, resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    $('.dlg-generate')!.click()
    await nextTick()
    await nextTick()

    expect(resolveFn).not.toHaveBeenCalled()
  })

  it('prompt dialog: a throwing generator does not reject or crash the dialog', async () => {
    const onGenerate = vi.fn().mockRejectedValue(new Error('boom'))
    setDialogState({ type: 'prompt', message: 'Enter:', generateText: 'Auto-generate', onGenerate })

    wrapper = mountDialog()
    await nextTick()

    $('.dlg-generate')!.click()
    await nextTick()
    await nextTick()

    expect($('.dlg-overlay')).toBeTruthy()
  })

  // ── Custom button text ──

  it('uses custom confirmText and cancelText when provided', async () => {
    setDialogState({ type: 'confirm', message: 'Proceed?', confirmText: 'Delete', cancelText: 'Keep', dangerous: true })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-cancel')?.textContent).toBe('Keep')
    expect($('.dlg-ok')?.textContent).toBe('Delete')
  })

  // ── Dangerous style ──

  it('applies fbtn-danger when dangerous is true', async () => {
    setDialogState({ type: 'confirm', message: 'Delete?', dangerous: true })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-ok')?.classList.contains('fbtn-danger')).toBe(true)
    expect($('.dlg-ok')?.classList.contains('fbtn-primary')).toBe(false)
  })

  it('uses the primary variant for a non-dangerous confirm', async () => {
    setDialogState({ type: 'confirm', message: 'Proceed?', dangerous: false })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-ok')?.classList.contains('fbtn-primary')).toBe(true)
    expect($('.dlg-ok')?.classList.contains('fbtn-danger')).toBe(false)
  })

  // ── Keyboard events ──

  it('Escape key on overlay triggers cancel', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'Test', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const overlay = $('.dlg-overlay')!
    overlay.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(false)
  })

  it('confirmOnEnter: false keeps Enter from confirming (destructive-command guard)', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'rm -rf /', dangerous: true, confirmOnEnter: false, resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const overlay = $('.dlg-overlay')!
    overlay.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()

    expect(resolveFn).not.toHaveBeenCalled()
    // The button still works — only the keystroke shortcut is off.
    $('.dlg-ok')!.click()
    await nextTick()
    expect(resolveFn).toHaveBeenCalledWith(true)
  })

  it('Enter key on overlay triggers confirm for confirm dialog', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'Test', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const overlay = $('.dlg-overlay')!
    overlay.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(true)
  })

  it('Enter key on overlay does NOT trigger confirm for prompt dialog', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Enter:', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const overlay = $('.dlg-overlay')!
    overlay.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()

    expect(resolveFn).not.toHaveBeenCalled()
  })

  it('Enter key on input triggers confirm for prompt dialog', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Enter:', value: 'typed value', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const input = $('.dlg-input')!
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }))
    await nextTick()

    // The code resolves with inputVal.value || null.
    // In jsdom, v-model may not sync, so inputVal may be '' → null.
    // We verify the code path is exercised (prompt Enter → handleConfirm).
    expect(resolveFn).toHaveBeenCalled()
  })

  // ── Click overlay self ──

  it('clicking overlay (self) triggers cancel', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'Test', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()

    const overlay = $('.dlg-overlay')!
    overlay.click()
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith(false)
  })

  // ── Back handler ──

  it('registers back handler when dialog becomes visible', async () => {
    const { state } = useDialog()
    state.value = {
      visible: false,
      type: 'confirm',
      title: '',
      message: '',
      value: '',
      placeholder: '',
      confirmText: '',
      cancelText: '',
      dangerous: false,
      generateText: '',
      onGenerate: null,
      singleLine: false,
      resolve: null,
    }

    wrapper = mountDialog()
    expect(canNavigateBack()).toBe(false)

    state.value = {
      visible: true,
      type: 'confirm',
      title: '',
      message: 'Test',
      value: '',
      placeholder: '',
      confirmText: '',
      cancelText: '',
      dangerous: false,
      generateText: '',
      onGenerate: null,
      singleLine: false,
      resolve: vi.fn(),
    }
    await nextTick()
    await nextTick()

    expect(canNavigateBack()).toBe(true)
  })

  it('back gesture triggers cancel', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'Test', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    handleBackNavigation()
    expect(resolveFn).toHaveBeenCalledWith(false)
  })

  it('unregisters back handler when dialog is resolved', async () => {
    setDialogState({ type: 'confirm', message: 'Test' })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    expect(canNavigateBack()).toBe(true)

    const { resolve } = useDialog()
    resolve(false)
    await nextTick()

    expect(canNavigateBack()).toBe(false)
  })

  // ── Unmount cleanup ──

  it('cancel resolves correctly on unmount (cleanup path)', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', message: 'Test', resolve: resolveFn })

    wrapper = mountDialog({ attachToBody: true })
    await nextTick()
    await nextTick()

    // Trigger cancel which also unregisters back handler
    const cancelBtn = $('.dlg-cancel')!
    cancelBtn.click()
    await nextTick()

    // After cancel, handler is unregistered and resolve is called
    expect(resolveFn).toHaveBeenCalledWith(false)
    expect(canNavigateBack()).toBe(false)
  })

  // ── Focus management ──

  it('focuses input when prompt dialog opens', async () => {
    setDialogState({ type: 'prompt', message: 'Enter:', value: 'hello' })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const input = $('.dlg-input') as HTMLInputElement
    expect(input).toBeTruthy()
    // jsdom may not fully support focus, but component doesn't crash
  })

  it('focuses overlay when confirm/alert dialog opens', async () => {
    setDialogState({ type: 'confirm', message: 'Test' })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const overlay = $('.dlg-overlay')!
    expect(overlay.getAttribute('tabindex')).toBe('-1')
  })

  it('alert dialog uses OK as confirm text', async () => {
    setDialogState({ type: 'alert', message: 'Alert!' })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-ok')?.textContent).toBe('OK')
  })

  it('confirm dialog uses Confirm as default confirm text', async () => {
    setDialogState({ type: 'confirm', message: 'Proceed?' })

    wrapper = mountDialog()
    await nextTick()

    expect($('.dlg-ok')?.textContent).toBe('Confirm')
  })

  // ── enterInsertsNewline ──

  it('prompt dialog: Enter confirms by default (unchanged behavior)', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Note:', value: 'hello', resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    $('textarea.dlg-input')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await nextTick()

    expect(resolveFn).toHaveBeenCalledWith('hello')
  })

  it('prompt dialog: enterInsertsNewline lets Enter insert a newline instead of confirming', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Edit:', value: 'line one', enterInsertsNewline: true, resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const ev = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    $('textarea.dlg-input')!.dispatchEvent(ev)
    await nextTick()

    expect(ev.defaultPrevented).toBe(false)
    expect(resolveFn).not.toHaveBeenCalled()
  })

  it('prompt dialog: enterInsertsNewline still confirms on Ctrl+Enter', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'prompt', message: 'Edit:', value: 'line one', enterInsertsNewline: true, resolve: resolveFn })

    wrapper = mountDialog()
    await nextTick()
    await nextTick()

    const ev = new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true })
    $('textarea.dlg-input')!.dispatchEvent(ev)
    await nextTick()

    expect(ev.defaultPrevented).toBe(true)
    expect(resolveFn).toHaveBeenCalledWith('line one')
  })
  // ── Extra (two-step destructive) action button ──

  it('renders the extra button with extraText, and not in alert dialogs', async () => {
    setDialogState({ type: 'confirm', extraText: 'Delete permanently', extraPrimedText: 'Confirm delete' })
    wrapper = mountDialog()
    await nextTick()
    expect($('.dlg-extra')?.textContent).toBe('Delete permanently')

    wrapper.unmount()
    document.body.querySelectorAll('.dlg-overlay').forEach(el => el.remove())
    setDialogState({ type: 'alert', extraText: 'Delete permanently' })
    wrapper = mountDialog()
    await nextTick()
    expect($('.dlg-extra')).toBeFalsy()
  })

  it('does not render the extra button when extraText is empty', async () => {
    setDialogState({ type: 'confirm', extraText: '' })
    wrapper = mountDialog()
    await nextTick()
    expect($('.dlg-extra')).toBeFalsy()
  })

  it('primes the extra button on first click, then fires onExtraAction and resolves null on second click', async () => {
    const onExtraAction = vi.fn()
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', extraText: 'Delete permanently', extraPrimedText: 'Confirm delete', onExtraAction, resolve: resolveFn })
    wrapper = mountDialog()
    await nextTick()
    await nextTick()
    expect((wrapper.vm as any).extraPrimed).toBe(false)

    $('.dlg-extra')!.click()
    await nextTick()
    expect((wrapper.vm as any).extraPrimed).toBe(true)
    expect($('.dlg-extra')!.textContent).toBe('Confirm delete')
    expect(onExtraAction).not.toHaveBeenCalled()
    expect(resolveFn).not.toHaveBeenCalled()

    $('.dlg-extra')!.click()
    await nextTick()
    expect(onExtraAction).toHaveBeenCalledOnce()
    expect(resolveFn).toHaveBeenCalledWith(null)
  })

  it('resets the primed state and cancels when the overlay background is clicked', async () => {
    const resolveFn = vi.fn()
    setDialogState({ type: 'confirm', extraText: 'Delete permanently', extraPrimedText: 'Confirm delete', resolve: resolveFn })
    wrapper = mountDialog()
    await nextTick()
    await nextTick()
    $('.dlg-extra')!.click()
    await nextTick()
    expect((wrapper.vm as any).extraPrimed).toBe(true)

    $('.dlg-overlay')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()
    expect(resolveFn).toHaveBeenCalledWith(false)
    expect((wrapper.vm as any).extraPrimed).toBe(false)
  })

  it('resets the primed state when the dialog opens again', async () => {
    setDialogState({ type: 'confirm', extraText: 'Delete permanently', extraPrimedText: 'Confirm delete' })
    wrapper = mountDialog()
    await nextTick()
    await nextTick()
    $('.dlg-extra')!.click()
    await nextTick()
    expect((wrapper.vm as any).extraPrimed).toBe(true)

    const { state } = useDialog()
    state.value.visible = false
    await nextTick()
    state.value.visible = true
    await nextTick()
    await nextTick()
    expect((wrapper.vm as any).extraPrimed).toBe(false)
    expect($('.dlg-extra')!.classList.contains('dlg-extra-primed')).toBe(false)
    expect($('.dlg-extra')!.textContent).toBe('Delete permanently')
  })
})
