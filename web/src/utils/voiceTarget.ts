/**
 * Where dictated text goes.
 *
 * A *target* is a live writing surface the transcript is written into at the
 * caret. Two kinds exist:
 *
 *   - a plain `input` / `textarea`, handled right here;
 *   - any other editor that registers a host for itself (CodeMirror being the
 *     one in this app), through `registerVoiceHost`.
 *
 * Everything a target needs is expressed as `VoiceTargetHost`, so the caret
 * arithmetic below is written once and knows nothing about the concrete
 * editor. This module stays a plain DOM module (no Vue, no i18n) so that
 * arithmetic can be tested on its own — the voice pipeline only has to decide
 * *whether* there is a target, never how to splice text into one.
 *
 * Streaming rewrites the same range on every partial (the recogniser revises
 * earlier words as it hears more), so the target remembers where its own text
 * starts and how long it currently is. Nothing else in the surface is touched.
 *
 * Why not generic `contenteditable`: writing raw DOM text into one bypasses
 * the editor's model and the next render reverts it (CodeMirror keeps its own
 * state). Editors therefore have to opt in through a host that writes through
 * their own API; an unregistered contenteditable is still "no target" and
 * falls through to the capsule rather than silently losing text.
 *
 * Besides "whatever holds the caret", this module names the chat composer: it
 * is the default destination when nothing focused can take the text (see
 * `findChatVoiceTarget`).
 */

/** A writable surface dictation can be spliced into. */
export interface VoiceTargetHost {
  /** Full current text of the surface. */
  read(): string
  /** Selection as offsets into `read()`. */
  range(): { from: number; to: number }
  /** Whether the surface itself owns the caret right now. */
  focused(): boolean
  /** Replace `[from, to)` with `text` and leave the caret after it. */
  replace(from: number, to: number, text: string): boolean
  /** Restore a selection (used when a dictation is cancelled). */
  select(from: number, to: number): void
  /** False once the surface is gone — a re-rendered editor is not writable. */
  alive(): boolean
  /** Where the caret is on screen, for placing the status pill. */
  rect?(): DOMRect | null
}

export interface VoiceTarget {
  /**
   * Element the overlay anchors to. For an `input`/`textarea` that is the
   * field itself; for a registered editor it is the registered container.
   */
  el: HTMLElement
  host: VoiceTargetHost
  /** Index in `host.read()` where our text starts. */
  start: number
  /** Length of the text we currently occupy. */
  inserted: number
  /** What we last wrote — used to detect that someone else changed the field. */
  applied: string
  /** Text the caret/selection covered before the first write, restored on cancel. */
  replaced: string
  hasWritten: boolean
}

/** Input types whose value supports the selection API. */
const TEXT_INPUT_TYPES = new Set(['text', 'search', 'email', 'url', 'tel'])

/**
 * How much text in front of the caret is sent as recognition context.
 *
 * Enough for the engine to hear where a sentence started, but bounded: an
 * editor can hold a whole file, and posting all of it as `context` on every
 * recording would be megabytes the engine never asked for.
 */
const CONTEXT_LIMIT = 200

function isEditableField(el: Element | null): el is HTMLInputElement | HTMLTextAreaElement {
  if (!el) return false
  if (el instanceof HTMLTextAreaElement) return !el.disabled && !el.readOnly
  if (el instanceof HTMLInputElement) {
    const type = (el.type || 'text').toLowerCase()
    // `password`: dictating a password out loud is a decision the user should
    // make deliberately, not something a global shortcut does for them.
    // `number`/`date`/…: the selection API throws on them.
    return TEXT_INPUT_TYPES.has(type) && !el.disabled && !el.readOnly
  }
  return false
}

function fieldHost(el: HTMLInputElement | HTMLTextAreaElement): VoiceTargetHost {
  return {
    read: () => el.value,
    range: () => {
      const from = el.selectionStart ?? el.value.length
      return { from, to: el.selectionEnd ?? from }
    },
    focused: () => el.ownerDocument.activeElement === el,
    replace(from, to, text) {
      try {
        el.setRangeText(text, from, to, 'end')
      } catch {
        // A field that refuses the selection API mid-flight (type switched to a
        // non-text input) must not take the recording down with it.
        return false
      }
      // Vue's v-model (and every other listener) reads the value on `input`.
      el.dispatchEvent(new Event('input', { bubbles: true }))
      return true
    },
    select(from, to) {
      try {
        el.setSelectionRange(from, to)
      } catch { /* field stopped accepting ranges */ }
    },
    alive: () => el.isConnected,
  }
}

type VoiceHostFactory = () => VoiceTargetHost | null

/**
 * Containers that can take dictation but are not `input`/`textarea`.
 *
 * A `WeakMap` (not a list) so a torn-down editor is collectable, and the
 * factory is called per lookup so a host can report itself unavailable
 * (read-only mode, disabled form field) without re-registering.
 */
const hostFactories = new WeakMap<Element, VoiceHostFactory>()

/**
 * Lets an editor accept dictation.
 *
 * `container` is the element that wraps the focusable content; the lookup walks
 * up from whatever holds the caret, so any node inside it resolves to the same
 * host. Returns an unregister function for `onUnmounted`.
 */
export function registerVoiceHost(container: Element, factory: VoiceHostFactory): () => void {
  hostFactories.set(container, factory)
  return () => {
    if (hostFactories.get(container) === factory) hostFactories.delete(container)
  }
}

function registeredHost(el: Element): { container: HTMLElement; host: VoiceTargetHost } | null {
  for (let node: Element | null = el; node; node = node.parentElement) {
    const factory = hostFactories.get(node)
    if (!factory) continue
    const host = factory()
    // A registered container that says "not now" (read-only) ends the search:
    // nesting another writable editor inside it is not a thing.
    return host && node instanceof HTMLElement ? { container: node, host } : null
  }
  return null
}

function clamp(value: number, max: number): number {
  return Math.max(0, Math.min(value, max))
}

/**
 * Wraps a writing surface as a target, capturing the caret and any selected
 * text.
 *
 * Returns null for anything that must not receive dictation — callers treat
 * that exactly like "there is no caret here" and use the capsule.
 */
export function createVoiceTarget(el: Element | null): VoiceTarget | null {
  if (!el) return null
  // Opt-out for widgets that own their keyboard handling (canvases pretending
  // to be inputs, command boxes whose content is not prose, …).
  if (el.closest('[data-voice-ignore]')) return null
  // The terminal is such a widget: xterm keeps focus on a hidden textarea and
  // consumes function keys itself, and what goes into a shell prompt is a
  // command, not prose. Checked here rather than in `findVoiceTarget` alone so
  // the touch mic button — which resolves the focused element directly — obeys
  // the same rule; it used to float over the terminal and dictate into it.
  if (el.closest('.xterm')) return null

  let anchor: HTMLElement
  let host: VoiceTargetHost
  if (isEditableField(el)) {
    anchor = el
    host = fieldHost(el)
  } else {
    const registered = registeredHost(el)
    if (!registered) return null
    anchor = registered.container
    host = registered.host
  }

  // A host that reports itself dead is not a target. For a plain field this is
  // "the element left the document"; for a registered editor it can also mean
  // "I could not be reached right now" — the iframe bridge answers this way
  // before the embedded page has reported in. Treating a dead host as a target
  // sends dictation into a surface that will silently drop it, which is worse
  // than falling back to the capsule (the text is then at least visible).
  if (!host.alive()) return null

  const text = host.read()
  const { from, to } = host.range()
  const start = clamp(from, text.length)
  const end = Math.max(start, clamp(to, text.length))
  return {
    el: anchor,
    host,
    start,
    inserted: 0,
    applied: '',
    replaced: end > start ? text.slice(start, end) : '',
    hasWritten: false,
  }
}

/**
 * The surface that currently owns the caret, if it can take dictation.
 *
 * `document.activeElement` is the only honest source: it is the element the
 * caret is actually in, which is exactly the rule the feature promises.
 */
export function findVoiceTarget(doc: Document = document): VoiceTarget | null {
  const active = doc.activeElement
  if (!active || active === doc.body) return null
  return createVoiceTarget(active)
}

/**
 * The chat composer, by the one attribute it sets for this purpose.
 *
 * The composer is the app's default writing surface: with no caret anywhere,
 * dictation belongs there rather than in the capsule — the user is talking to
 * the assistant, and a capsule they then have to copy out of is a step they
 * never asked for.
 */
export function findChatComposer(doc: Document = document): Element | null {
  return doc.querySelector('[data-voice-chat-input]')
}

/**
 * Whether a surface is on screen *right now*.
 *
 * The composer is kept mounted (v-show) when the user switches to another tab,
 * so "it is in the DOM" says nothing: dictating into a hidden box writes the
 * text where nobody can see it, and the capsule would have shown it. A
 * zero-sized box is hidden too — it takes no room on the pane it claims to
 * occupy.
 */
export function voiceSurfaceVisible(el: Element | null): el is HTMLElement {
  if (!el || !el.isConnected) return false
  const r = el.getBoundingClientRect()
  return r.width > 0 && r.height > 0
}

/**
 * The composer as a dictation target, or null when it is not on screen.
 *
 * Read-only / disabled and `data-voice-ignore` are inherited from
 * `createVoiceTarget`, so there is exactly one rule for what may be written to.
 */
export function findChatVoiceTarget(doc: Document = document): VoiceTarget | null {
  const el = findChatComposer(doc)
  if (!voiceSurfaceVisible(el)) return null
  return createVoiceTarget(el)
}

/** Text in front of our insertion point, sent as recognition context. */
export function textBeforeTarget(t: VoiceTarget): string {
  return t.host.read().slice(0, t.start).slice(-CONTEXT_LIMIT)
}

/**
 * Puts `text` where the target's caret is, replacing whatever we wrote last
 * time (or the original selection on the first call).
 *
 * Two things make this more than a splice:
 *
 *   - **The user may have edited around us.** Re-anchoring on the caret in that
 *     case spliced a SECOND copy of the whole transcript in (type one character
 *     in front of the dictation and it appeared twice). Our own text is looked
 *     for first: if it is still in the surface exactly once, that is where the
 *     next rewrite belongs.
 *   - **The user may have moved the caret.** Every rewrite ends with the caret
 *     after the inserted text, which is right while it was following the
 *     dictation — but the arrow keys are how someone corrects a word, and being
 *     dragged back to the end on the next partial is why typing then landed in
 *     the wrong place. A caret that sits anywhere else is put back where it was.
 */
export function writeVoiceText(t: VoiceTarget, text: string): void {
  const value = t.host.read()
  const occupied = t.hasWritten ? t.inserted : t.replaced.length
  const expected = t.hasWritten ? t.applied : t.replaced

  if (value.slice(t.start, t.start + occupied) !== expected) {
    const moved = t.hasWritten && expected !== '' ? value.indexOf(expected) : -1
    if (moved >= 0 && value.indexOf(expected, moved + 1) < 0) {
      // Still there, just somewhere else: follow it instead of starting over.
      t.start = moved
    } else {
      // Gone (the message was sent, the box was cleared): continue from the
      // caret, or from the end when the surface no longer has focus.
      const caret = t.host.focused() ? t.host.range().from : value.length
      t.start = clamp(caret, value.length)
      t.inserted = 0
      t.applied = ''
      t.replaced = ''
      t.hasWritten = false
    }
  }

  const end = t.hasWritten ? t.start + t.inserted : t.start + t.replaced.length
  // Read before the rewrite: `replace` always leaves the caret at the end of the
  // inserted text, so where the user actually was has to be captured first.
  const sel = t.host.range()
  if (!t.host.replace(t.start, end, text)) return
  keepCaret(t, sel, end, text.length, t.host.read().length)
  t.inserted = text.length
  t.applied = text
  t.hasWritten = true
}

/**
 * Puts the caret back where the user left it after a rewrite.
 *
 * `before` is the selection as it was prior to replacing `[t.start, end)` with
 * `length` characters, and `max` is the surface's new length. A caret that was
 * at the end of our text follows the new text (the plain dictation case, where
 * `replace` already left it there); anything else is the user's own position and
 * is preserved.
 *
 * This is what makes correcting a word with the arrow keys possible while the
 * recogniser is still revising: every rewrite would otherwise yank the caret to
 * the end of the transcript, and the next keystroke then landed in the wrong
 * place — which is exactly when people start editing, because the final text of
 * a take arrives right after the button is released.
 */
function keepCaret(
  t: VoiceTarget,
  before: { from: number; to: number },
  end: number,
  length: number,
  max: number,
): void {
  const newEnd = t.start + length
  if (before.from === end && before.to === end) return
  const delta = length - (end - t.start)
  let from: number
  let to: number
  if (before.to <= t.start) {
    // Entirely in front of the dictation: nothing moved under it.
    from = before.from
    to = before.to
  } else if (before.from >= end) {
    // Past its end: move with the text, keeping the same gap.
    from = before.from + delta
    to = before.to + delta
  } else {
    // Inside the transcript: stay at that offset within it, never beyond it.
    from = Math.min(before.from, newEnd)
    to = Math.min(before.to, newEnd)
  }
  from = Math.max(0, Math.min(from, max))
  to = Math.max(from, Math.min(to, max))
  t.host.select(from, to)
}

/**
 * Takes the dictation back out — Esc, or a cancel from the engine.
 *
 * Leaves the surface alone if the text we wrote is no longer there: at that
 * point it belongs to the user, and splicing it out would delete their edit.
 */
export function removeVoiceText(t: VoiceTarget): void {
  if (!t.hasWritten) return
  if (t.host.read().slice(t.start, t.start + t.inserted) !== t.applied) return
  if (!t.host.replace(t.start, t.start + t.inserted, t.replaced)) return
  // Put the selection back where it was before dictation started (a caret,
  // usually) — cancelling should leave the surface exactly as it was found.
  t.host.select(t.start, t.start + t.replaced.length)
  t.inserted = 0
  t.applied = ''
  t.hasWritten = false
}
