import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import OtherProjectCards from '@/components/session/OtherProjectCards.vue'
import { formatRelativeTime } from '@/utils/format'

// Partial mock: `format.ts` builds the real i18n instance at import time, so
// `createI18n` must survive. Only the component's `useI18n` is stubbed.
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (k: string) => k }) }
})
vi.mock('@/stores/app', () => ({ store: { state: reactive({ projectRoot: '/proj/current' }) } }))

/**
 * Guard for the "other project" rows' recency label.
 *
 * A card can hold several unread sessions from a project the user is not in.
 * The rows used to show only the title, so telling which one was touched most
 * recently meant opening each one. The fix renders the same relative time the
 * current project's rows use, in a muted trailing slot.
 *
 * Two things are easy to lose later:
 *   1. The label must go through `formatRelativeTime` — a second formatter
 *      drifts from the main list ("3 天前" vs "3d").
 *   2. The sidebar is resizable (220–480px), so the hide rule must key off the
 *      CARD's width (container query), not the viewport (@media). The
 *      threshold is in rem so it follows the UI scale.
 *
 * jsdom does not apply scoped styles or container queries, so the styling half
 * is a source guard; the rendering half mounts the real component.
 */
const src = readFileSync(join(__dirname, '..', 'OtherProjectCards.vue'), 'utf8')

/** The declaration block for one selector, or '' when absent. */
function block(selector: string): string {
  const i = src.indexOf(`${selector} {`)
  if (i === -1) return ''
  return src.slice(i, src.indexOf('}', i))
}

const threeDaysAgo = new Date(Date.now() - 3 * 24 * 60 * 60 * 1000).toISOString()

function mountCards(sessions: Array<Record<string, unknown>>) {
  return mount(OtherProjectCards, {
    props: {
      groups: [
        {
          name: '/proj/other',
          displayName: 'other',
          displayPath: '~/other',
          sessions,
          lastActiveAt: (sessions[0]?.updatedAt as string) || '',
        },
      ],
    },
    global: { stubs: { LoadingIndicator: true } },
  })
}

it('marks a standby delegation on the card but prioritizes pending and running indicators on rows', () => {
  const lead = { title: 'Lead', delegateGroup: 'Review', delegateStandby: true }
  const wrapper = mountCards([
    { ...lead, id: 'idle' },
    { ...lead, id: 'active', running: true },
    { ...lead, id: 'blocked', pendingCard: true },
  ])
  expect(wrapper.get('.pcard-head .delegate-light').attributes('title')).toBe('delegate.standby')
  const idle = wrapper.get('[data-session-id="idle"]')
  expect(idle.get('svg.lucide-network').attributes('aria-label')).toBe('Review')
  expect(idle.get('.pcard-row-title').attributes('title')).toBe('Review')
  expect(idle.find('.delegate-light').exists()).toBe(true)
  expect(wrapper.findAll('.pcard-row .delegate-light')).toHaveLength(1)
  expect(wrapper.find('[data-session-id="active"] .pcard-row-ring').exists()).toBe(true)
  expect(wrapper.find('[data-session-id="blocked"] .pcard-row-pending').exists()).toBe(true)
  wrapper.unmount()
})

it('switches the compact standby light to a full frame only on the expanded standby row', async () => {
  const sessions = [
    { id: 'lead', title: 'Lead', delegateStandby: true },
    { id: 'busy', title: 'Busy', delegateStandby: true, running: true },
    { id: 'paused', title: 'Paused', delegateStandby: true, delegatePaused: true },
  ]
  const wrapper = mountCards(sessions)
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ sessions }) }))
  try {
    expect(wrapper.find('.delegate-standby-frame').exists()).toBe(false)
    await wrapper.get('.pcard-head').trigger('click')
    await flushPromises()
    expect(wrapper.find('.delegate-light').exists()).toBe(false)
    expect(wrapper.findAll('.delegate-standby-frame')).toHaveLength(1)
    expect(wrapper.get('[data-session-id="lead"] > .delegate-standby-frame').attributes('aria-label')).toBe('delegate.standby')
    await wrapper.get('.pcard-head').trigger('click')
    expect(wrapper.find('.delegate-standby-frame').exists()).toBe(false)
    expect(wrapper.find('[data-session-id="lead"] .delegate-light').exists()).toBe(true)
  } finally {
    wrapper.unmount()
    vi.unstubAllGlobals()
  }
})

describe('other-project card — row recency', () => {
  it('renders the relative time on every row, using the shared formatter', () => {
    const wrapper = mountCards([
      { id: 's1', title: 'first', updatedAt: threeDaysAgo },
      { id: 's2', title: 'second', updatedAt: threeDaysAgo },
    ])
    const times = wrapper.findAll('.pcard-row-time')
    expect(times).toHaveLength(2)
    expect(times[0].text()).toBe(formatRelativeTime(threeDaysAgo))
    expect(times[0].text()).not.toBe('')
  })

  it('omits the slot entirely when a row has no timestamp', () => {
    const wrapper = mountCards([
      { id: 's1', title: 'with time', updatedAt: threeDaysAgo },
      { id: 's2', title: 'without time' },
    ])
    const rows = wrapper.findAll('.pcard-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].find('.pcard-row-time').exists()).toBe(true)
    expect(rows[1].find('.pcard-row-time').exists()).toBe(false)
  })

  it('omits the slot when the timestamp formats to nothing', () => {
    // Go's zero-value time renders as '' from formatRelativeTime; a v-if on the
    // raw field would keep an empty span and leave a gap before the row edge.
    const wrapper = mountCards([{ id: 'z', title: 'zero', updatedAt: '0001-01-01T00:00:00Z' }])
    expect(wrapper.find('.pcard-row-time').exists()).toBe(false)
  })

  it('renders the time on rows loaded when a card is expanded', async () => {
    // Expanded rows come from /api/ai/sessions/by-project, a different payload
    // from the collapsed card. Both must carry the label.
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => ({
        ok: true,
        json: async () => ({ sessions: [{ id: 'e1', title: 'expanded row', updatedAt: threeDaysAgo }] }),
      })),
    )
    try {
      const wrapper = mountCards([{ id: 's1', title: 'collapsed row', updatedAt: threeDaysAgo }])
      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()
      await nextTick()

      const rows = wrapper.findAll('.pcard-row')
      expect(rows).toHaveLength(1)
      expect(rows[0].text()).toContain('expanded row')
      expect(rows[0].find('.pcard-row-time').text()).toBe(formatRelativeTime(threeDaysAgo))
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('keeps the time trailing and muted, not competing with the title', () => {
    const rule = block('.pcard-row-time')
    expect(rule, '.pcard-row-time must be styled').not.toBe('')
    expect(rule).toContain('flex: 0 0 auto')
    expect(rule).toContain('--text-hint')
    expect(rule).toContain('--font-size-2xs')
  })

  it('hides the time on a narrow CARD via a container query in rem', () => {
    expect(block('.other-cards')).toContain('container-type: inline-size')
    expect(src).toMatch(/@container\s*\(max-width:\s*16rem\)/)
    // px would not follow the UI scale, so the hide point would drift.
    expect(src).not.toMatch(/@container\s*\(max-width:\s*\d+px\)/)
  })
})
