<template>
  <!-- Speaker split, drawn at the TOP of the 转写 tab: that is the only place
       its result is visible, and the only place where "is this transcript
       telling me who said what" is the reader's actual question. It used to sit
       in 资源 next to the share card, where it read as a second publish toggle
       with no visible effect on the page it lived in. -->
  <div class="dz" :data-on="diarize.enabled ? 'y' : 'n'" data-role="meeting-diarize">
    <span class="dz-icon"><AudioLines :size="14" /></span>
    <div class="dz-main">
      <div class="dz-head">
        <span class="dz-title">{{ t('meeting.detail.diarizeTitle') }}</span>
        <span class="dz-state" data-role="meeting-diarize-state">
          {{ diarize.enabled ? t('meeting.detail.diarizeOn') : t('meeting.detail.diarizeOff') }}
        </span>
      </div>
      <!-- One line of feedback, not two buttons and silence: the job's outcome
           ("6 个说话人，改写 34 行") is the thing the reader came for. -->
      <div class="dz-note" data-role="meeting-diarize-note">{{ note }}</div>
    </div>
    <div class="dz-actions">
      <button
        class="fbtn"
        type="button"
        data-role="meeting-diarize-toggle"
        :disabled="!canToggle"
        @click="toggleDiarize"
      >
        {{ diarize.enabled ? t('meeting.detail.diarizeTurnOff') : t('meeting.detail.diarizeTurnOn') }}
      </button>
      <button
        class="fbtn"
        type="button"
        data-role="meeting-diarize-run"
        :disabled="!canRun"
        @click="runDiarize"
      >
        {{ ran ? t('meeting.detail.diarizeRerun') : t('meeting.detail.diarizeStart') }}
      </button>
    </div>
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
 */
import { computed, onBeforeUnmount, onMounted, reactive, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AudioLines } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { useToast } from '@/composables/useToast'
import { apiGet, apiPatch, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'

const props = defineProps<{
  token: string
  /**
   * Whether the proofread transcript or the minutes already exist. They were
   * generated from the pre-split names, so after a split the reader has to be
   * told they need regenerating — otherwise the 纪要 tab quietly disagrees with
   * the 转写 tab about who said what.
   */
  hasDownstream?: boolean
}>()

const emit = defineEmits<{ finished: [] }>()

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
  enabled: false,
  /** The voiceprint model is installed — without it the split cannot run. */
  ready: false,
  saving: false,
  job: { ...EMPTY_JOB } as DiarizeJob,
})
let timer: ReturnType<typeof setInterval> | null = null

/** Whether a finished run left anything to re-read. */
const ran = computed(() => diarize.job.phase === 'done' || diarize.job.changed > 0)
const canToggle = computed(() => diarize.ready && !diarize.saving)
const canRun = computed(() => diarize.ready && !diarize.job.running)

const note = computed(() => {
  if (!diarize.ready) return t('meeting.create.diarizeNeedsModel')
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
    const data = await apiGet<{ enabled: boolean; ready: boolean; job: DiarizeJob }>(url())
    diarize.enabled = data.enabled
    diarize.ready = data.ready
    diarize.job = { ...EMPTY_JOB, ...(data.job || {}) }
    if (diarize.job.running) startPoll()
    else stopPoll()
    // The split rewrote transcript.vtt; the tab is reading the old copy until
    // its parent re-fetches.
    if (wasRunning && !diarize.job.running && diarize.job.changed > 0) emit('finished')
  } catch (e) {
    appLog.e('MeetingDiarize', 'load diarize state failed', e)
  }
}

async function toggleDiarize(): Promise<void> {
  if (!canToggle.value) return
  diarize.saving = true
  try {
    const data = await apiPatch<{ enabled: boolean }>(url(), { enabled: !diarize.enabled })
    diarize.enabled = data.enabled
  } catch (e) {
    appLog.e('MeetingDiarize', 'toggle diarize failed', e)
    toast.show(t('meeting.detail.diarizeFailed'), { icon: 'warning', type: 'error' })
  } finally {
    diarize.saving = false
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
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-4);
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
  background: var(--bg-tertiary);
  color: var(--text-muted);
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}
.dz[data-on='y'] .dz-icon {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}
.dz-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.dz-head { display: flex; align-items: center; gap: var(--space-3); }
.dz-title { font-size: var(--font-size-sm); font-weight: 650; color: var(--text-primary); }
/* State is a word, not just a colour: three of the 36 themes paint the accent
   orange, which on its own would read as "warning". */
.dz-state {
  flex-shrink: 0;
  height: calc(18 * var(--dp));
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  color: var(--text-muted);
  font-size: var(--font-size-2xs);
  font-weight: 600;
  line-height: calc(18 * var(--dp));
}
.dz[data-on='y'] .dz-state {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}
.dz-note { font-size: var(--font-size-xs); line-height: 1.6; color: var(--text-hint); }
.dz-actions { display: flex; gap: var(--space-3); flex-shrink: 0; align-items: center; }
</style>
