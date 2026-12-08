<template>
  <!-- Speaker split: one action, one status line.
       There used to be a 已开启/未开启 badge plus an 开启/关闭 button next to the
       run button, and nobody could tell what it meant — reasonably so. That
       switch is read exactly once, when the recording is merged at the end of
       the meeting; flipping it here, on a finished meeting, did nothing at all.
       It is gone. What is left says what happened ("分出 2 个说话人，改写 34
       行") and offers the one action that can change it. -->
  <div class="dz" data-role="meeting-diarize">
    <span class="dz-icon"><AudioLines :size="14" /></span>
    <div class="dz-main">
      <div class="dz-title">{{ t('meeting.detail.diarizeTitle') }}</div>
      <div class="dz-note" data-role="meeting-diarize-note">{{ note }}</div>
    </div>
    <button
      class="fbtn dz-act"
      type="button"
      data-role="meeting-diarize-run"
      :disabled="!canRun"
      @click="runDiarize"
    >
      <span v-if="diarize.job.running" class="li-spinner dz-spin" aria-hidden="true" />
      {{ actionLabel }}
    </button>
  </div>
</template>

<script setup lang="ts">
/**
 * Per-meeting speaker split, for one channel carrying several people.
 *
 * A meeting records one channel per participant, so the transcript already has a
 * speaker per row; the split only matters when one microphone (a room mic, a
 * phone being passed around) carries several. It runs after the recording is
 * merged, because the model needs the whole thing before it can say who spoke
 * when.
 *
 * The component owns the ACTION and the STATE, and reports both up: the parent
 * needs the per-channel pre-split labels to draw the 区分前 view, and needs to
 * know whether a split landed to offer that view at all.
 */
import { computed, onBeforeUnmount, onMounted, reactive, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AudioLines } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { useToast } from '@/composables/useToast'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'

/** What the parent needs from this component. */
export interface DiarizeState {
  /** A split has been applied to the transcript rows. */
  split: boolean
  running: boolean
  /** The voiceprint model is installed; without it nothing can run. */
  ready: boolean
  /** channel → the label that channel carried BEFORE the split. */
  channels: Record<string, string>
}

const props = defineProps<{
  token: string
  /**
   * Whether the proofread transcript or the minutes already exist. They were
   * generated from the pre-split names, so after a split the reader has to be
   * told they need regenerating — otherwise the 纪要 tab quietly disagrees with
   * the 转写 tab about who said what.
   */
  hasDownstream?: boolean
  /**
   * How many speakers the transcript currently shows, counted by the parent from
   * the rows it is drawing.
   *
   * It is what lets the state line say "分成 3 个说话人" about a meeting that was
   * split in an earlier session: the job's own count lives in memory and is gone
   * after a restart, so without this the only thing left to say about a finished
   * split was "needs the voiceprint model", which reads as if nothing happened.
   */
  speakerCount?: number
}>()

const emit = defineEmits<{ finished: []; state: [DiarizeState] }>()

const { t } = useI18n()
const toast = useToast()

interface DiarizeJob {
  running: boolean
  phase: string
  done: number
  total: number
  speakers: number
  changed: number
  error?: string
}

const EMPTY_JOB: DiarizeJob = { running: false, phase: '', done: 0, total: 0, speakers: 0, changed: 0 }

const diarize = reactive({
  split: false,
  ready: false,
  job: { ...EMPTY_JOB } as DiarizeJob,
})
let timer: ReturnType<typeof setInterval> | null = null

const canRun = computed(() => diarize.ready && !diarize.job.running)

const actionLabel = computed(() => {
  if (diarize.split) return t('meeting.detail.diarizeRerun')
  return t('meeting.detail.diarizeStart')
})

const note = computed(() => {
  const job = diarize.job
  if (job.running) {
    return job.phase === 'render'
      ? t('meeting.detail.diarizeRendering')
      : t('meeting.detail.diarizeRunning', { done: job.done, total: job.total })
  }
  if (job.phase === 'error') return job.error || t('meeting.detail.diarizeFailed')
  if (job.phase === 'done') {
    // Zero changed lines has two different causes and the reader can tell them
    // apart: a channel that carried one voice, or a re-run over rows that
    // already carry the new names.
    if (job.changed > 0) {
      const split = t('meeting.detail.diarizeResult', { lines: job.changed, speakers: job.speakers })
      return props.hasDownstream ? `${split} ${t('meeting.detail.diarizeDownstream')}` : split
    }
    return job.speakers > 1
      ? t('meeting.detail.diarizeAlreadySplit', { speakers: job.speakers })
      : t('meeting.detail.diarizeNoChange')
  }
  // A split that happened in an EARLIER session has no job state left, but the
  // transcript is still split — saying "needs the model" here would claim
  // nothing had happened. The missing model only limits re-running it.
  if (diarize.split) {
    const speakers = props.speakerCount ?? 0
    if (!diarize.ready) return t('meeting.detail.diarizeSplitNoModel', { speakers })
    return t('meeting.detail.diarizeSplitState', { speakers })
  }
  if (!diarize.ready) return t('meeting.create.diarizeNeedsModel')
  // Nothing has run on this meeting yet. Say what the button will do, since the
  // switch that used to explain it is gone.
  return t('meeting.detail.diarizeHint')
})

function url(suffix = ''): string {
  return `/api/live-share/notes/sessions/diarize${suffix}?token=${encodeURIComponent(props.token)}`
}

function startPoll(): void {
  if (timer) return
  timer = setInterval(() => { void load() }, 2500)
}

function stopPoll(): void {
  if (!timer) return
  clearInterval(timer)
  timer = null
}

async function load(): Promise<void> {
  if (!props.token) return
  const wasRunning = diarize.job.running
  try {
    const data = await apiGet<{
      enabled: boolean
      ready: boolean
      split: boolean
      job: DiarizeJob
      channels?: Record<string, string>
    }>(url())
    diarize.ready = data.ready
    diarize.split = Boolean(data.split)
    diarize.job = { ...EMPTY_JOB, ...(data.job || {}) }
    emit('state', {
      split: diarize.split,
      running: diarize.job.running,
      ready: diarize.ready,
      channels: data.channels ?? {},
    })
    if (diarize.job.running) startPoll()
    else stopPoll()
    // The split rewrote transcript.vtt; the tab is reading the old copy until
    // its parent re-fetches.
    if (wasRunning && !diarize.job.running && diarize.job.changed > 0) emit('finished')
  } catch (e) {
    appLog.e('MeetingDiarize', 'load diarize state failed', e)
  }
}

async function runDiarize(): Promise<void> {
  if (!canRun.value) return
  try {
    await apiPost(url('/run'), {})
    startPoll()
    await load()
  } catch (e) {
    appLog.e('MeetingDiarize', 'run diarize failed', e)
    toast.show(t('meeting.detail.diarizeFailed'), { icon: 'warning', type: 'error' })
  }
}

watch(() => props.token, () => { void load() })
onMounted(() => { void load() })
onBeforeUnmount(stopPoll)
</script>

<style scoped>
.dz {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  flex: 0 0 auto;
}
.dz-icon {
  display: grid;
  place-items: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  flex-shrink: 0;
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}
.dz-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.dz-title { font-size: var(--font-size-sm); font-weight: 650; color: var(--text-primary); }
/* --text-secondary, not the --text-hint other hint rows use: this line is the
   whole state of the control (did it run, how many speakers, why the button is
   off), and hint reads at 2.4:1 on the dark themes — the reader who complained
   about this banner could not read the explanation either. */
.dz-note { font-size: var(--font-size-xs); line-height: 1.6; color: var(--text-secondary); }
.dz-act { flex-shrink: 0; }
.dz-spin { --li-size: calc(12 * var(--dp)); }
</style>
