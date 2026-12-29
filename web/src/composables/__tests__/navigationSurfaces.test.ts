import { describe, expect, it } from 'vitest'
import {
  normalizeSurface,
  resolveSourceSurface,
  surfaceLabelKey,
  surfaceToTab,
  type SourceSurfaceContext,
} from '../navigationSurfaces'

/**
 * The surface table is the single place that answers "which tab is this,
 * what do we call it, and may an un-named jump be inferred from it".
 *
 * The inference half used to live in an 8-branch if-chain inside
 * useNavigationCoordinator, and it was never covered by a test of its own —
 * every coordinator case passes an explicit source. These pin the rules that
 * chain encoded, so a future edit cannot silently move a return target.
 */
describe('navigationSurfaces', () => {
  describe('normalizeSurface', () => {
    it('maps aliases to their canonical name', () => {
      expect(normalizeSurface('tasks')).toBe('task')
      expect(normalizeSurface('view')).toBe('file')
    })

    it('returns the canonical name for a canonical input', () => {
      expect(normalizeSurface('chat')).toBe('chat')
      expect(normalizeSurface('live')).toBe('live')
    })

    it('returns null for anything it does not know', () => {
      expect(normalizeSurface('unknown')).toBeNull()
      expect(normalizeSurface('')).toBeNull()
      expect(normalizeSurface('Chat')).toBeNull()
      // A plain object would answer these from the prototype and turn an
      // unknown surface into a bogus hit.
      expect(normalizeSurface('constructor')).toBeNull()
      expect(normalizeSurface('toString')).toBeNull()
    })
  })

  describe('surfaceToTab', () => {
    it('resolves the surfaces whose tab differs in spelling', () => {
      expect(surfaceToTab('task')).toBe('tasks')
      expect(surfaceToTab('tasks')).toBe('tasks')
      expect(surfaceToTab('file')).toBe('view')
      expect(surfaceToTab('view')).toBe('view')
    })

    it('maps the dock tabs that are their own surface', () => {
      expect(surfaceToTab('notifications')).toBe('notifications')
      expect(surfaceToTab('live')).toBe('live')
      expect(surfaceToTab('share')).toBe('share')
      expect(surfaceToTab('selfimprove')).toBe('selfimprove')
      expect(surfaceToTab('forge')).toBe('forge')
      expect(surfaceToTab('history')).toBe('history')
      expect(surfaceToTab('settings')).toBe('settings')
      expect(surfaceToTab('proxy')).toBe('proxy')
      expect(surfaceToTab('terminal')).toBe('terminal')
      expect(surfaceToTab('stats')).toBe('stats')
    })

    it('returns null for a hosted app — its tab id is `app:<id>`, known only to the caller', () => {
      expect(surfaceToTab('app')).toBeNull()
    })

    it('returns null for an unknown surface rather than falling back to chat', () => {
      expect(surfaceToTab('unknown')).toBeNull()
      expect(surfaceToTab('')).toBeNull()
    })
  })

  describe('surfaceLabelKey', () => {
    it('gives every jump origin its own "Back to …" key', () => {
      expect(surfaceLabelKey('chat')).toBe('file.nav.backToChat')
      expect(surfaceLabelKey('task')).toBe('file.nav.backToTask')
      // `tasks` is an alias: the label must resolve through it too.
      expect(surfaceLabelKey('tasks')).toBe('file.nav.backToTask')
      expect(surfaceLabelKey('live')).toBe('file.nav.backToMeeting')
      expect(surfaceLabelKey('notifications')).toBe('file.nav.backToNotifications')
    })

    it('falls back to the generic label for an unknown surface', () => {
      expect(surfaceLabelKey('unknown')).toBe('common.back')
    })
  })

  describe('resolveSourceSurface', () => {
    const narrow = (tab: string): SourceSurfaceContext => ({
      chatPaneActive: tab === 'chat',
      leftPanelActive: tab,
    })
    const wide = (leftTab: string, chatFocused: boolean): SourceSurfaceContext => ({
      chatPaneActive: chatFocused,
      leftPanelActive: leftTab,
    })

    it('lets an explicit source win over the tab that happens to be open', () => {
      // The old chain OR-ed the current tab into every branch, so this case
      // recorded `task` and dropped the caller's explicit `history`.
      expect(resolveSourceSurface('history', narrow('tasks'))).toBe('history')
      expect(resolveSourceSurface('history', wide('tasks', false))).toBe('history')
    })

    it('ignores an explicit source that is not a jump origin', () => {
      // `file` / `browse` are file-stack pushes, not cross-surface jumps.
      expect(resolveSourceSurface('file', narrow('chat'))).toBeNull()
      expect(resolveSourceSurface('browse', narrow('browse'))).toBeNull()
      expect(resolveSourceSurface('proxy', narrow('proxy'))).toBeNull()
    })

    it('returns null for an unknown explicit source', () => {
      expect(resolveSourceSurface('nope', narrow('chat'))).toBeNull()
    })

    it('infers the chat pane when it is the one in front', () => {
      expect(resolveSourceSurface(undefined, narrow('chat'))).toBe('chat')
      expect(resolveSourceSurface(undefined, wide('tasks', true))).toBe('chat')
    })

    it('infers the left tab on a narrow screen', () => {
      expect(resolveSourceSurface(undefined, narrow('tasks'))).toBe('task')
      expect(resolveSourceSurface(undefined, narrow('history'))).toBe('history')
      expect(resolveSourceSurface(undefined, narrow('forge'))).toBe('forge')
    })

    it('prefers the meeting and share panels over a focused chat column', () => {
      // Wide screen, chat column focused, left tab on the meeting panel: the
      // old chain checked live/share first, and the panel with a record to
      // return to must win over "the chat pane was the last thing touched".
      expect(resolveSourceSurface(undefined, wide('live', true))).toBe('live')
      expect(resolveSourceSurface(undefined, wide('share', true))).toBe('share')
      // …and they still win when the chat column is not focused.
      expect(resolveSourceSurface(undefined, wide('live', false))).toBe('live')
    })

    it('does not infer surfaces that only count when named explicitly', () => {
      // A hosted app's tab id is dynamic, and the self-improvement / port
      // mapping panels would steal the origin from the tab that really jumped.
      expect(resolveSourceSurface(undefined, narrow('settings'))).toBeNull()
      expect(resolveSourceSurface(undefined, narrow('selfimprove'))).toBeNull()
      expect(resolveSourceSurface(undefined, narrow('proxy'))).toBeNull()
      expect(resolveSourceSurface(undefined, narrow('terminal'))).toBeNull()
      expect(resolveSourceSurface(undefined, narrow('notifications'))).toBeNull()
    })

    it('returns null when there is no context to infer from', () => {
      expect(resolveSourceSurface(undefined)).toBeNull()
      expect(resolveSourceSurface(undefined, undefined)).toBeNull()
    })
  })
})
