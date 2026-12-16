import { describe, expect, it } from 'vitest'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * Ensures the conversation-index (user message index drawer) keys exist in
 * both en and zh locales and are non-empty, so the drawer's search box / empty
 * states always render translated text rather than silently falling back to
 * raw keys. Keys are reached through a data map, so literalKeys cannot see them.
 */
describe('i18n conversation-index keys completeness', () => {
  const keys = [
    'conversationIndexTitle',
    'conversationIndexSearch',
    'conversationIndexNoResults',
    'noUserMessages',
    'noUserMessagesHint',
    'userMsgIndexAttachment',
    'conversationIndexRoleUser',
    'conversationIndexRoleAssistant',
    'conversationIndexNoText',
    'messageRailLabel',
    'messageRailGenerating',
  ]

  it('defines every conversation-index key, non-empty, in both locales', () => {
    for (const [name, list] of [
      ['en', en.chat?.messageList as Record<string, string>],
      ['zh', zh.chat?.messageList as Record<string, string>],
    ] as const) {
      const missing = keys.filter(k => typeof list?.[k] !== 'string' || list[k].length === 0)
      expect(missing, `${name}.chat.messageList missing`).toEqual([])
    }
  })
})
