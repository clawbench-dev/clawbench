// Cross-component chat-input injection channel.
//
// Some features (e.g. "analyze this GitHub issue/PR", an app referencing a
// screenshot) need to place text and/or attachments into the chat input from a
// different tab, before the input component is mounted or while it is
// off-screen. The chat draft store is keyed by session id, which is not always
// known at the call site, so this module provides a simple module-level pending
// value that ChatInputBar drains when it becomes active.
import { ref } from 'vue'

/** One injection request: text to append plus project-relative image paths. */
export interface ChatInputInjection {
  text: string
  files: string[]
}

/** Pending injection. Null when nothing is queued. */
export const pendingChatInput = ref<ChatInputInjection | null>(null)

/**
 * Queue text (and optionally attachment paths) to be appended to the chat input.
 *
 * `files` are project-relative paths, normally returned by the app upload
 * endpoint. They are attached to the pending-send area, not sent — the user
 * still confirms.
 */
export function injectChatInput(text: string, files: string[] = []): void {
  const cleanText = typeof text === 'string' ? text : ''
  const cleanFiles = Array.isArray(files)
    ? files.filter((f): f is string => typeof f === 'string' && f.length > 0)
    : []
  if (!cleanText && cleanFiles.length === 0) return
  pendingChatInput.value = { text: cleanText, files: cleanFiles }
}

/** Drain and return the pending injection, clearing it. */
export function consumePendingChatInput(): ChatInputInjection | null {
  const pending = pendingChatInput.value
  pendingChatInput.value = null
  return pending
}

/** Reset for tests. */
export function _resetChatInputInjectionForTesting(): void {
  pendingChatInput.value = null
}
