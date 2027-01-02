import { ref } from 'vue'
import { appLog } from '@/utils/appLog'
import { captureOverlayScope, getLastOverlayScopeTarget, isOverlayScopeVisible } from '@/composables/overlayScope'

const TAG = 'useDialog'

// Singleton dialog state — shared across the whole app

interface DialogState {
  visible: boolean
  type: 'confirm' | 'prompt' | 'alert'
  title: string
  message: string
  value: string
  placeholder: string
  confirmText: string
  cancelText: string
  dangerous: boolean
  extraText: string
  extraPrimedText: string
  onExtraAction: (() => void) | null
  // Auto-generate affordance for prompt dialogs: the button label, and the
  // async producer that fills the input. Absent when the caller has nothing to
  // generate (e.g. the summary model is not configured).
  generateText: string
  onGenerate: (() => Promise<string | null>) | null
  /**
   * Render the prompt as a one-line text field instead of the default 3-row
   * textarea. For values that are never multi-line (a line number, a name),
   * the textarea adds a resize-free box the height of three lines and invites
   * a newline the caller would have to strip.
   */
  singleLine: boolean
  /**
   * Let Enter insert a newline in a prompt's textarea instead of confirming.
   *
   * Off by default because the prompt is used for one-line-ish values (a name,
   * a line number, a short note) where Enter-to-submit is the expected
   * behaviour. On for values that are genuinely multi-line — editing a queued
   * message's text — where the default made a newline impossible to type.
   * Ctrl/Cmd+Enter still confirms.
   */
  enterInsertsNewline: boolean
  /**
   * A short line shown between the input and the action buttons, for a
   * call-specific aside that does not belong in the question text (where /btw
   * also explains that the same thing can be typed into the composer).
   *
   * Deliberately per-call rather than a global footer: this dialog is shared by
   * every rename/confirm/prompt in the app, and a hint that only makes sense for
   * one caller would be wrong everywhere else.
   */
  hint: string
  /**
   * Whether Enter confirms the dialog.
   *
   * On for every ordinary confirm: Enter is how people dismiss a question they
   * already answered. Off for the terminal's destructive-command guard, where
   * the keystroke that opens the dialog (Enter on the shell's input line) must
   * NOT also be the one that runs `rm -rf`: two taps of the same key would
   * execute the command the guard exists to stop.
   */
  confirmOnEnter: boolean
  /**
   * Prompt only: confirming with an empty field resolves `''` instead of `null`.
   *
   * Off by default because for most prompts an empty answer is meaningless and
   * callers treat null as "cancelled". On for callers where an empty value is
   * a real choice (starting a workflow run without any input).
   */
  allowEmpty: boolean
  /** Element this dialog is mounted into (panel/column); null = global body. */
  scopeTarget?: HTMLElement | null
  resolve: ((v: string | boolean | null) => void) | null
}

const state = ref<DialogState>({
  visible: false,
  type: 'confirm',
  title: '',
  message: '',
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
  scopeTarget: null,
  resolve: null,
})

function open(type: DialogState['type'], message: string, opts: {
  title?: string
  value?: string
  placeholder?: string
  confirmText?: string
  cancelText?: string
  dangerous?: boolean
  extraText?: string
  extraPrimedText?: string
  onExtraAction?: () => void
  generateText?: string
  onGenerate?: () => Promise<string | null>
  singleLine?: boolean
  enterInsertsNewline?: boolean
  hint?: string
  confirmOnEnter?: boolean
  allowEmpty?: boolean
  scopeTarget?: HTMLElement | null
} = {}): Promise<string | boolean | null> {
  return new Promise(resolve => {
    // Resolve the previous dialog as cancelled before replacing it,
    // so its awaiter doesn't hang forever.
    const prev = state.value
    if (prev.visible && prev.resolve) {
      appLog.w(
        TAG,
        'resolve overwritten while previous dialog is still open!',
        '\n  Previous:', prev.type, prev.message?.slice(0, 60),
        '\n  New:     ', type, message?.slice(0, 60),
      )
      prev.resolve(null)
    }
    const rawScope = opts.scopeTarget !== undefined ? opts.scopeTarget : getLastOverlayScopeTarget()
    state.value = {
      visible: true,
      type,
      title: opts.title || '',
      message,
      value: opts.value ?? '',
      placeholder: opts.placeholder || '',
      confirmText: opts.confirmText || '',
      cancelText: opts.cancelText || '',
      dangerous: opts.dangerous ?? false,
      extraText: opts.extraText || '',
      extraPrimedText: opts.extraPrimedText || '',
      onExtraAction: opts.onExtraAction ?? null,
      generateText: opts.generateText || '',
      onGenerate: opts.onGenerate ?? null,
      singleLine: opts.singleLine ?? false,
      enterInsertsNewline: opts.enterInsertsNewline ?? false,
      hint: opts.hint || '',
      confirmOnEnter: opts.confirmOnEnter ?? true,
      allowEmpty: opts.allowEmpty ?? false,
      scopeTarget: isOverlayScopeVisible(rawScope) ? rawScope : null,
      resolve,
    }
  })
}

function resolve(result: string | boolean | null) {
  if (!state.value.resolve) {
    appLog.w(TAG, 'resolve() called but no pending dialog')
  }
  state.value.resolve?.(result)
  state.value.visible = false
  state.value.scopeTarget = null
}

type DialogOpenOptions = NonNullable<Parameters<typeof open>[2]>

export function useDialog() {
  // Capture the overlay scope now when called during setup; a root-mounted
  // DialogOverlay renders later. Outside setup (module helpers, event handlers)
  // fall back to the last-interaction scope resolved inside open().
  const captured = captureOverlayScope()
  function scopeFor(opts?: { scopeTarget?: HTMLElement | null }): HTMLElement | null | undefined {
    if (opts?.scopeTarget !== undefined) return opts.scopeTarget
    if (captured === undefined) return undefined
    return captured ? captured() : null
  }
  return {
    state,
    confirm: (message: string, opts?: DialogOpenOptions) =>
      open('confirm', message, { ...opts, scopeTarget: scopeFor(opts) }) as Promise<boolean>,
    prompt: (message: string, opts?: DialogOpenOptions) =>
      open('prompt', message, { ...opts, scopeTarget: scopeFor(opts) }) as Promise<string | null>,
    alert: (message: string, opts?: DialogOpenOptions) =>
      open('alert', message, { ...opts, scopeTarget: scopeFor(opts) }) as Promise<boolean>,
    resolve,
  }
}
