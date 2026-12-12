<template>
  <div class="vp-page">
    <!-- Same card as every other settings page: the surface, header style and
         horizontal padding come from SettingsCard, not from a local copy. -->
    <SettingsCard :title="t('settings.items.voiceprintSection')">
      <!-- Every block below is a settings row of the shared shape (padding
           8px 16px, inset divider), the same rhythm the 识别设置 card uses, so
           the two cards on this page no longer have different insets. -->
      <div class="vp-item">
        <p class="vp-hint">{{ t('settings.items.voiceprintIntro') }}</p>
      </div>

      <!-- One install button covers both halves: the helper binary (released
           with the server) and the models. The helper comes first because it
           is what runs them. A build that was never published has no asset to
           fetch, so it shows the build-script hint instead of a dead button. -->
      <div v-if="!ready" class="vp-item vp-missing">
        <p v-if="status.helperState === 'unavailable'">{{ t('settings.items.voiceprintHelperMissing') }}</p>
        <p v-else-if="status.installTarget === 'helper'">{{ t('settings.items.voiceprintHelperNeeded') }}</p>
        <p v-else-if="status.helperState === 'outdated'">{{ t('settings.items.voiceprintHelperOutdated') }}</p>
        <p v-else>{{ t('settings.items.voiceprintModelMissing') }}</p>
        <div class="vp-progress" v-if="status.downloading">
          <div class="vp-progress-bar" :style="{ width: percent + '%' }" />
        </div>
        <button
          v-if="!status.downloading && status.helperState !== 'unavailable'"
          class="fbtn"
          data-role="voiceprint-install"
          @click="download()"
        >
          {{ status.helperState === 'missing' || status.helperState === 'outdated'
            ? t('settings.items.voiceprintInstall')
            : t('settings.items.voiceprintDownload') }}
        </button>
        <span v-else-if="status.downloading" class="vp-dim">{{ percent }}%</span>
        <span v-if="status.error" class="vp-error">{{ status.error }}</span>
      </div>

      <!-- Once everything is in place the install block disappears; this is
           the way back when the tool starts but misbehaves. Models are kept. -->
      <div v-else class="vp-item vp-ready">
        <span class="vp-dim">{{ t('settings.items.voiceprintReady') }}</span>
        <button class="fbtn" :disabled="status.downloading" @click="download(true)">
          {{ t('settings.items.voiceprintReinstall') }}
        </button>
        <div class="vp-progress" v-if="status.downloading">
          <div class="vp-progress-bar" :style="{ width: percent + '%' }" />
        </div>
      </div>

      <!-- Automatic install can fail on networks that cannot reach the
           release host. The same files are always available by hand. -->
      <details class="vp-item vp-manual">
        <summary>{{ t('settings.items.voiceprintManual') }}</summary>
        <ol class="vp-manual-steps">
          <li>{{ t('settings.items.voiceprintManualStep1') }}</li>
          <li>{{ t('settings.items.voiceprintManualStep2') }}</li>
          <li>{{ t('settings.items.voiceprintManualStep3') }}</li>
        </ol>
        <p class="vp-hint">
          <a href="https://github.com/clawbench-dev/clawbench/releases" target="_blank" rel="noopener">GitHub Releases</a>
          ·
          <code>./scripts/build-voiceprint-helper.sh dist/voiceprint</code>
        </p>
      </details>

      <div
        v-for="slot in 3"
        :key="slot"
        class="vp-item vp-slot"
        :class="{ 'vp-slot-recorded': isRecorded(slot) }"
      >
        <div class="vp-slot-head">
          <span class="vp-slot-index">{{ slot }}</span>
          <span class="vp-slot-state">
            {{ isRecorded(slot) ? t('settings.items.voiceprintRecorded') : t('settings.items.voiceprintNotRecorded') }}
          </span>
        </div>
        <p class="vp-sentence">{{ t(`settings.items.voiceprintSentence${slot}`) }}</p>
        <div class="vp-slot-actions">
          <button
            class="fbtn"
            :disabled="recordingSlot !== 0 || !ready"
            @click="startRecord(slot)"
          >
            {{ recordingSlot === slot
              ? t('settings.items.voiceprintReading', { n: elapsed })
              : (isRecorded(slot) ? t('settings.items.voiceprintRerecord') : t('settings.items.voiceprintRecord')) }}
          </button>
          <button
            v-if="isRecorded(slot)"
            class="fbtn"
            :disabled="recordingSlot !== 0"
            @click="remove(slot)"
          >
            {{ t('settings.items.voiceprintDelete') }}
          </button>
        </div>
      </div>

      <div v-if="error" class="vp-item">
        <p class="vp-error">{{ error }}</p>
      </div>
    </SettingsCard>

    <SettingsCard :title="t('settings.items.voiceprintSettings')">
      <!-- Same structure as a standard settings row (SettingsItem): label,
           control and description all in ONE row, so the description wraps under
           the label at the same left edge and the divider spans the card. The
           previous version put the description in a sibling block with its own
           padding, which pushed it out of line and left the two cards with
           different insets. -->
      <div class="vp-item">
        <div class="vp-item__row">
          <span class="vp-item__label">{{ t('settings.items.voiceprintSensitivity') }}</span>
          <select
            class="vp-select"
            :value="settings.sensitivity"
            @change="setSensitivity(($event.target as HTMLSelectElement).value)"
          >
            <option value="strict">{{ t('settings.items.voiceprintSensitivityStrict') }}</option>
            <option value="standard">{{ t('settings.items.voiceprintSensitivityStandard') }}</option>
            <option value="loose">{{ t('settings.items.voiceprintSensitivityLoose') }}</option>
          </select>
        </div>
        <div class="vp-item__desc">{{ t('settings.items.voiceprintSensitivityDesc') }}</div>
      </div>
    </SettingsCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiDelete, apiGet, apiPatch, apiPost } from '@/utils/api'
import { acquireMic, classifyMicError } from '@/utils/micCapture'
import { buildMicConstraints, rmsThreshold, VOICE_TUNING_DEFAULTS } from '@/utils/audioTuning'
import { PcmStreamer, encodeWav } from '@/utils/pcmCapture'
import { appLog } from '@/utils/appLog'
import SettingsCard from './SettingsCard.vue'
// The buttons on this page are pill buttons (.fbtn); without this stylesheet
// they would render with no geometry at all and each one would size itself
// from its own label — which is exactly what made them look mismatched.
import '@/assets/modal-footer-btn.css'

interface Status {
  helper: boolean
  helperState: 'missing' | 'outdated' | 'ready' | 'unavailable'
  helperVersion?: string
  campplus: boolean
  pyannote: boolean
  installTarget?: 'helper' | 'models'
  downloading: boolean
  bytes: number
  total: number
  error?: string
}

interface SampleView { slot: number; durationMs: number }

const { t } = useI18n()

const status = ref<Status>({
  helper: false, helperState: 'missing', campplus: false, pyannote: false,
  downloading: false, bytes: 0, total: 0,
})
const settings = ref({ sensitivity: 'standard' })
const samples = ref<SampleView[]>([])
const error = ref('')
const recordingSlot = ref(0)
const elapsed = ref(0)

// Reading pace varies; the sample ends on silence, these are only the guards.
const VOICEPRINT_MAX_MS = 15_000
// The server refuses anything under 5 s: a shorter clip cannot describe a
// voice, so the recorder keeps going (and pads with silence) until then.
const VOICEPRINT_MIN_MS = 5_000
const VOICEPRINT_SILENCE_MS = 1_500

const ready = computed(() => status.value.helper && status.value.campplus)
const percent = computed(() => {
  const total = status.value.total
  if (!total) return 0
  return Math.min(100, Math.round((status.value.bytes / total) * 100))
})

function isRecorded(slot: number): boolean {
  return samples.value.some((s) => s.slot === slot)
}

async function load(): Promise<void> {
  try {
    const data = await apiGet<{ status: Status; settings: { sensitivity: string }; samples: SampleView[] }>('/api/voiceprint')
    status.value = data.status
    settings.value = data.settings
    samples.value = data.samples || []
  } catch (e) {
    appLog.e('Voiceprint', 'load failed', e)
  }
}

async function download(force = false): Promise<void> {
  try {
    await apiPost(force ? '/api/voiceprint/download?force=1' : '/api/voiceprint/download', {})
  } catch (e) {
    appLog.e('Voiceprint', 'download failed', e)
  }
  await load()
}

async function setSensitivity(value: string): Promise<void> {
  error.value = ''
  try {
    const res = await apiPatch<{ settings: { sensitivity: string } }>('/api/voiceprint/config', { sensitivity: value })
    settings.value = res.settings
  } catch (e) {
    appLog.e('Voiceprint', 'sensitivity failed', e)
    error.value = t('settings.items.voiceprintSaveFailed')
    await load()
  }
}

async function remove(slot: number): Promise<void> {
  try {
    await apiDelete(`/api/voiceprint/samples/${slot}`)
  } catch (e) {
    appLog.e('Voiceprint', 'delete failed', e)
  }
  await load()
}

let mic: MediaStream | null = null
let streamer: PcmStreamer | null = null
let frames: ArrayBuffer[] = []
let ticker: ReturnType<typeof setInterval> | null = null
// Unmount can happen while the permission prompt is open: `acquireMic` may
// resolve AFTER onBeforeUnmount ran, and a stream assigned at that point would
// keep the microphone live forever.
let disposed = false

async function startRecord(slot: number): Promise<void> {
  error.value = ''
  let stream: MediaStream
  try {
    stream = await acquireMic({ audio: buildMicConstraints({ ...VOICE_TUNING_DEFAULTS, voiceGate: false }) })
  } catch (e) {
    const kind = classifyMicError(e)
    error.value = kind === 'denied'
      ? t('settings.items.voiceprintMicDenied')
      : t('settings.items.voiceprintMicUnavailable')
    return
  }
  if (disposed) {
    stream.getTracks().forEach((track) => track.stop())
    return
  }
  mic = stream
  frames = []
  const threshold = rmsThreshold({ ...VOICE_TUNING_DEFAULTS, voiceGate: false })
  let heard = false
  let lastVoiceAt = Date.now()
  streamer = new PcmStreamer({
    stream: mic,
    tuning: { ...VOICE_TUNING_DEFAULTS, voiceGate: false },
    onFrame: (frame) => frames.push(frame),
    onLevel: (rms) => {
      if (rms >= threshold) {
        heard = true
        lastVoiceAt = Date.now()
      }
    },
  })
  await streamer.start()
  if (disposed) {
    streamer.stop()
    mic?.getTracks().forEach((track) => track.stop())
    mic = null
    streamer = null
    return
  }
  recordingSlot.value = slot
  const startedAt = Date.now()
  elapsed.value = 0
  // Stop when the reading is over, not when a fixed clock runs out: after the
  // first speech, this much silence means "done". The cap only exists so a
  // forgotten recording cannot run forever; the floor matches the server's
  // 5 s minimum, so a short sentence is padded rather than rejected.
  ticker = setInterval(() => {
    const now = Date.now()
    const elapsedMs = now - startedAt
    elapsed.value = Math.floor(elapsedMs / 1000)
    if (elapsedMs >= VOICEPRINT_MAX_MS) {
      if (heard) {
        void finishRecord(slot)
      } else {
        // Nothing above the floor for the whole window: uploading silence
        // would store a meaningless sample.
        cancelRecord()
        error.value = t('settings.items.voiceprintNoSpeech')
      }
      return
    }
    if (heard && elapsedMs >= VOICEPRINT_MIN_MS && now - lastVoiceAt >= VOICEPRINT_SILENCE_MS) {
      void finishRecord(slot)
    }
  }, 100)
}

function cancelRecord(): void {
  if (ticker) {
    clearInterval(ticker)
    ticker = null
  }
  recordingSlot.value = 0
  streamer?.stop()
  streamer = null
  mic?.getTracks().forEach((track) => track.stop())
  mic = null
  frames = []
}

async function finishRecord(slot: number): Promise<void> {
  if (ticker) {
    clearInterval(ticker)
    ticker = null
  }
  recordingSlot.value = 0
  streamer?.stop()
  streamer = null
  mic?.getTracks().forEach((track) => track.stop())
  mic = null
  if (frames.length === 0) return
  const blob = encodeWav(frames)
  frames = []
  try {
    const resp = await fetch(`/api/voiceprint/samples?slot=${slot}`, {
      method: 'POST',
      body: blob,
      credentials: 'include',
      headers: { 'Content-Type': 'audio/wav' },
    })
    if (!resp.ok) {
      const body = await resp.json().catch(() => null) as { error?: string } | null
      error.value = body?.error || t('settings.items.voiceprintSaveFailed')
    }
  } catch (e) {
    appLog.e('Voiceprint', 'upload failed', e)
    error.value = t('settings.items.voiceprintSaveFailed')
  }
  await load()
}

let poll: ReturnType<typeof setInterval> | null = null

onMounted(async () => {
  await load()
  poll = setInterval(() => {
    if (status.value.downloading) void load()
  }, 2000)
})

onBeforeUnmount(() => {
  disposed = true
  if (poll) clearInterval(poll)
  if (ticker) clearInterval(ticker)
  streamer?.stop()
  mic?.getTracks().forEach((track) => track.stop())
})
</script>

<style scoped>
/* Page surface + the same inset every other settings page gives its cards
   (SettingsCategory / SettingsAgentsIndex / SettingsAgentDetail /
   NotificationsSetting). Without it the cards ran edge to edge while every
   sibling page kept a gap — the page used to paint no surface at all. */
.vp-page {
  display: flex;
  flex-direction: column;
  padding: var(--space-4);
  /* Shared page surface (see --panel-page-bg). */
  background: var(--panel-page-bg);
  min-height: 100%;
}

/* The trailing gap after the last card is redundant page padding (same rule as
   SettingsIndex). */
.vp-page > :deep(.settings-card:last-child) {
  margin-bottom: 0;
}

.vp-hint { margin: 0; color: var(--text-secondary); font-size: var(--font-size-sm, 12px); line-height: 1.5; }
/* A slot follows its head at the same tight rhythm a settings row uses, instead
   of a full-bleed 1px rule drawn edge to edge across the card. */
.vp-slot { display: flex; flex-direction: column; gap: 6px; }
.vp-slot-head { display: flex; align-items: center; gap: 8px; }
.vp-slot-index {
  width: calc(18 * var(--dp)); height: calc(18 * var(--dp)); border-radius: 50%;
  background: var(--bg-tertiary, rgba(127,127,127,.15));
  font-size: var(--font-size-xs); display: inline-flex; align-items: center; justify-content: center;
}
.vp-slot-state { font-size: var(--font-size-sm); color: var(--text-secondary); }
.vp-slot-recorded .vp-slot-state { color: var(--accent-color, #e07a2f); }
.vp-sentence { margin: 0; font-size: var(--font-size-md, 14px); line-height: 1.7; }
.vp-slot-actions { display: flex; flex-wrap: wrap; gap: var(--space-4); }
/* A settings row, measured against `.settings-item` in the chat settings page:
   padding 8px 16px, label and control on one line, description wrapping beneath
   at the same left edge, inset divider like the shared card rows. */
.vp-item {
  position: relative;
  padding: 8px 16px;
}
.vp-item:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: 16px;
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}
.vp-item__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-6);
}
.vp-item__label {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  min-width: 0;
}
.vp-item__desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: 1.5;
  margin-top: 2px;
}
/* Same shape as the buttons beside it: it takes --space-7 / the pill radius /
   --font-size-md straight from .fbtn in modal-footer-btn.css, so the dropdown
   and the pills on this page sit on one line height instead of three.
   (`--dp` keeps 30 as the design height, see design-guide.) */
.vp-select {
  flex-shrink: 0;
  max-width: calc(160 * var(--dp));
  height: calc(30 * var(--dp));
  padding: 0 var(--space-7);
  border: 1px solid var(--border-color);
  border-radius: calc(15 * var(--dp));
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  cursor: pointer;
}
.vp-select:focus-visible { outline: 2px solid var(--accent-color); outline-offset: 1px; }
.vp-error { margin: 0; color: var(--color-red, #d33); font-size: var(--font-size-sm); }
.vp-missing { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; font-size: var(--font-size-md); }
.vp-missing p { margin: 0; }
.vp-ready { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; font-size: var(--font-size-md); }
.vp-progress { width: 160px; height: 6px; background: var(--bg-tertiary, rgba(127,127,127,.15)); border-radius: 3px; overflow: hidden; }
.vp-progress-bar { height: 100%; background: var(--accent-color, #e07a2f); transition: width .3s; }
.vp-dim { color: var(--text-secondary); font-size: var(--font-size-sm); }
.vp-manual { font-size: var(--font-size-sm); color: var(--text-secondary); }
.vp-manual summary { cursor: pointer; }
.vp-manual-steps { margin: 8px 0 6px; padding-left: 20px; line-height: 1.7; }
.vp-manual code { font-size: var(--font-size-xs); }
.vp-manual a { color: var(--accent-color, #e07a2f); }
</style>
