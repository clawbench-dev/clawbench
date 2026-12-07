import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import enMessages from '@/i18n/locales/en'

const { apiGet, apiPatch, apiPost, toastShow } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPatch: vi.fn(),
  apiPost: vi.fn(),
  toastShow: vi.fn(),
}))

vi.mock('@/utils/api', () => ({ apiGet, apiPatch, apiPost }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))

import MeetingDiarizeBar from '../MeetingDiarizeBar.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: enMessages } })

interface JobOverrides {
  running?: boolean
  phase?: string
  done?: number
  total?: number
  speakers?: number
  changed?: number
  error?: string
}

function job(over: JobOverrides = {}) {
  return { running: false, phase: '', done: 0, total: 0, speakers: 0, changed: 0, ...over }
}

function state(over: JobOverrides = {}, enabled = true) {
  return { enabled, ready: true, job: job(over) }
}

function mountBar(props: Record<string, unknown> = {}) {
  return mount(MeetingDiarizeBar, {
    props: { token: 'tok', ...props },
    global: { plugins: [i18n] },
  })
}

beforeEach(() => {
  apiGet.mockReset()
  apiPatch.mockReset()
  apiPost.mockReset()
  toastShow.mockReset()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('MeetingDiarizeBar', () => {
  it('explains the missing model instead of offering a dead button', async () => {
    apiGet.mockResolvedValue({ enabled: false, ready: false, job: job() })
    const w = mountBar()
    await flushPromises()

    expect(w.get('[data-role="meeting-diarize-note"]').text()).toContain('voiceprint')
    expect(w.get('[data-role="meeting-diarize-run"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-role="meeting-diarize-toggle"]').attributes('disabled')).toBeDefined()
  })

  it('shows the channel progress while it runs', async () => {
    apiGet.mockResolvedValue(state({ running: true, phase: 'channel', done: 1, total: 3 }))
    const w = mountBar()
    await flushPromises()

    expect(w.get('[data-role="meeting-diarize-note"]').text()).toContain('1/3')
    expect(w.get('[data-role="meeting-diarize-state"]').text()).toBe('On')
  })

  it('says "rewriting the transcript" while the file is re-rendered', async () => {
    apiGet.mockResolvedValue(state({ running: true, phase: 'render', done: 1, total: 1 }))
    const w = mountBar()
    await flushPromises()

    expect(w.get('[data-role="meeting-diarize-note"]').text()).toContain('Rewriting the transcript')
  })

  // The whole complaint behind this control: the job finished and the reader
  // could not tell what had happened. The outcome has to be on screen.
  it('reports how many speakers and lines a finished split produced', async () => {
    apiGet.mockResolvedValue(state({ phase: 'done', speakers: 3, changed: 34 }))
    const w = mountBar({ hasDownstream: true })
    await flushPromises()

    const note = w.get('[data-role="meeting-diarize-note"]').text()
    expect(note).toContain('3 speakers')
    expect(note).toContain('34 transcript lines')
    // The proofread transcript and the minutes still say the old names.
    expect(note).toContain('still use the old names')
  })

  it('says so when the channel carried one voice, rather than "done"', async () => {
    apiGet.mockResolvedValue(state({ phase: 'done', speakers: 1, changed: 0 }))
    const w = mountBar()
    await flushPromises()

    expect(w.get('[data-role="meeting-diarize-note"]').text()).toContain('unchanged')
  })

  // A re-run rewrites no rows (they already carry the new names) but it is not
  // the same thing as "one voice", and saying it was would look like a failure.
  it('distinguishes a re-run from a channel with one voice', async () => {
    apiGet.mockResolvedValue(state({ phase: 'done', speakers: 3, changed: 0 }))
    const w = mountBar()
    await flushPromises()

    const note = w.get('[data-role="meeting-diarize-note"]').text()
    expect(note).toContain('already split into 3 speakers')
    expect(note).not.toContain('unchanged')
  })

  it('tells the parent to re-read the transcript once the split lands', async () => {
    // Fake timers first: the poll interval is created during the first read, so
    // swapping the clock afterwards leaves it on the real one.
    vi.useFakeTimers()
    apiGet
      .mockResolvedValueOnce(state({ running: true, phase: 'channel', done: 0, total: 1 }))
      .mockResolvedValueOnce(state({ phase: 'done', speakers: 2, changed: 9 }))
    const w = mountBar()
    await vi.advanceTimersByTimeAsync(0)
    expect(w.emitted('finished')).toBeUndefined()

    await vi.advanceTimersByTimeAsync(2500)
    expect(w.emitted('finished')).toHaveLength(1)
  })

  it('flips the auto-run switch through the server', async () => {
    apiGet.mockResolvedValue(state({}, false))
    apiPatch.mockResolvedValue({ enabled: true })
    const w = mountBar()
    await flushPromises()

    await w.get('[data-role="meeting-diarize-toggle"]').trigger('click')
    await flushPromises()

    expect(apiPatch).toHaveBeenCalledWith(
      '/api/live-share/notes/sessions/diarize?token=tok',
      { enabled: true },
    )
    expect(w.get('[data-role="meeting-diarize-state"]').text()).toBe('On')
  })

  it('starts a split and then polls', async () => {
    apiGet.mockResolvedValue(state())
    apiPost.mockResolvedValue({ ok: true })
    const w = mountBar()
    await flushPromises()

    await w.get('[data-role="meeting-diarize-run"]').trigger('click')
    await flushPromises()

    expect(apiPost).toHaveBeenCalledWith('/api/live-share/notes/sessions/diarize/run?token=tok', {})
    expect(apiGet.mock.calls.length).toBeGreaterThan(1)
  })
})
