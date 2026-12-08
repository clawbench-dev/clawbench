import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import enMessages from '@/i18n/locales/en'

const { apiGet, apiPost, toastShow } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  toastShow: vi.fn(),
}))

vi.mock('@/utils/api', () => ({ apiGet, apiPost }))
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

function state(over: JobOverrides = {}, extra: Record<string, unknown> = {}) {
  return { enabled: true, ready: true, split: false, job: job(over), channels: {}, ...extra }
}

function mountBar(props: Record<string, unknown> = {}) {
  return mount(MeetingDiarizeBar, {
    props: { token: 'tok', ...props },
    global: { plugins: [i18n] },
  })
}

beforeEach(() => {
  apiGet.mockReset()
  apiPost.mockReset()
  toastShow.mockReset()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('MeetingDiarizeBar', () => {
  it('explains the missing model instead of offering a dead button', async () => {
    apiGet.mockResolvedValue(state({}, { ready: false }))
    const w = mountBar()
    await flushPromises()

    expect(w.get('[data-role="meeting-diarize-note"]').text()).toContain('voiceprint')
    expect(w.get('[data-role="meeting-diarize-run"]').attributes('disabled')).toBeDefined()
  })

  // The 已开启/未开启 badge and its 开启/关闭 button are gone: that switch is read
  // once, when the recording is merged, so flipping it on a finished meeting did
  // nothing — which is exactly why it made no sense to read.
  it('offers one action and no switch', async () => {
    apiGet.mockResolvedValue(state())
    const w = mountBar()
    await flushPromises()

    expect(w.find('[data-role="meeting-diarize-toggle"]').exists()).toBe(false)
    expect(w.find('[data-role="meeting-diarize-state"]').exists()).toBe(false)
    expect(w.find('[data-role="meeting-diarize-run"]').exists()).toBe(true)
  })

  it('asks to split before it has run, and to re-split after', async () => {
    apiGet.mockResolvedValueOnce(state())
    const first = mountBar()
    await flushPromises()
    expect(first.get('[data-role="meeting-diarize-run"]').text()).toBe('Split now')

    apiGet.mockResolvedValueOnce(state({ phase: 'done', speakers: 2, changed: 9 }, { split: true }))
    const second = mountBar()
    await flushPromises()
    expect(second.get('[data-role="meeting-diarize-run"]').text()).toContain('again')
  })

  it('shows the channel progress while it runs', async () => {
    apiGet.mockResolvedValue(state({ running: true, phase: 'channel', done: 1, total: 3 }))
    const w = mountBar()
    await flushPromises()

    expect(w.get('[data-role="meeting-diarize-note"]').text()).toContain('1/3')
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
    apiGet.mockResolvedValue(state({ phase: 'done', speakers: 3, changed: 34 }, { split: true }))
    const w = mountBar({ hasDownstream: true })
    await flushPromises()

    const note = w.get('[data-role="meeting-diarize-note"]').text()
    expect(note).toContain('3 speakers')
    expect(note).toContain('34 transcript lines')
    // The proofread transcript and the minutes still say the old names.
    expect(note).toContain('still use the old names')
  })

  it('says so when the channel carried one voice, rather than "done"', async () => {
    apiGet.mockResolvedValue(state({ phase: 'done', speakers: 1, changed: 0 }, { split: true }))
    const w = mountBar()
    await flushPromises()

    expect(w.get('[data-role="meeting-diarize-note"]').text()).toContain('unchanged')
  })

  // A re-run rewrites no rows (they already carry the new names) but it is not
  // the same thing as "one voice", and saying it was would look like a failure.
  it('distinguishes a re-run from a channel with one voice', async () => {
    apiGet.mockResolvedValue(state({ phase: 'done', speakers: 3, changed: 0 }, { split: true }))
    const w = mountBar()
    await flushPromises()

    const note = w.get('[data-role="meeting-diarize-note"]').text()
    expect(note).toContain('already split into 3 speakers')
    expect(note).not.toContain('unchanged')
  })

  it('reports the pre-split labels up, so the parent can draw that view', async () => {
    apiGet.mockResolvedValue(state({}, { split: true, channels: { mic: '张三', 'viewer:2': '李四' } }))
    const w = mountBar()
    await flushPromises()

    const states = w.emitted('state')
    expect(states).toHaveLength(1)
    expect(states![0][0]).toMatchObject({
      split: true,
      running: false,
      ready: true,
      channels: { mic: '张三', 'viewer:2': '李四' },
    })
  })

  it('tells the parent to re-read the transcript once the split lands', async () => {
    // Fake timers first: the poll interval is created during the first read, so
    // swapping the clock afterwards leaves it on the real one.
    vi.useFakeTimers()
    apiGet
      .mockResolvedValueOnce(state({ running: true, phase: 'channel', done: 0, total: 1 }))
      .mockResolvedValueOnce(state({ phase: 'done', speakers: 2, changed: 9 }, { split: true }))
    const w = mountBar()
    await vi.advanceTimersByTimeAsync(0)
    expect(w.emitted('finished')).toBeUndefined()

    await vi.advanceTimersByTimeAsync(2500)
    expect(w.emitted('finished')).toHaveLength(1)
  })

  // A split done in an earlier session leaves no job state behind, and the
  // machine that opens the record may not even have the model. Saying "needs the
  // voiceprint model" there read as if the split had never happened.
  it('describes a split from an earlier session by its result, not by the model', async () => {
    apiGet.mockResolvedValue(state({}, { split: true, ready: false }))
    const w = mountBar({ speakerCount: 3 })
    await flushPromises()

    const note = w.get('[data-role="meeting-diarize-note"]').text()
    expect(note).toContain('split into 3 speakers')
    // The missing model only limits re-running it, and the note says exactly that.
    expect(note).toContain('cannot be re-run')
  })

  it('does not mention the model when it is installed', async () => {
    apiGet.mockResolvedValue(state({}, { split: true, ready: true }))
    const w = mountBar({ speakerCount: 2 })
    await flushPromises()

    const note = w.get('[data-role="meeting-diarize-note"]').text()
    expect(note).toContain('split into 2 speakers')
    expect(note.toLowerCase()).not.toContain('voiceprint')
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
