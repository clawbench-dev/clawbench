<template>
  <div class="meeting-panel">
    <div class="meeting-header">
      <span class="panel-header-icon" aria-hidden="true"><component :is="MEETING_ICON" :size="16" /></span>
      <button class="icon-btn icon-btn--lg" type="button" :title="t('common.back')" data-action="meeting-create-back" @click="emit('back')">
        <ArrowLeft :size="14" />
      </button>
      <span class="meeting-header__title">{{ t('meeting.create.title') }}</span>
      <span class="meeting-header__spacer" />
    </div>

    <!-- The desktop shell can capture on http (its own origin is promoted), but
         the link it hands out cannot. Say so before the form is filled in — the
         same notice the meeting list carries, so the two cannot drift. -->
    <HttpsNotice v-if="desktopInsecure" variant="banner" />

    <div class="meeting-body meeting-body--form">
      <template v-if="!supported">
        <!-- An insecure origin is not a stale client: the page has no capture
             API at all. Offer the one action that actually fixes it instead of
             sending the user to update an app that is already up to date. -->
        <HttpsNotice v-if="insecure" variant="block" />
        <div v-else class="meeting-warn">{{ unsupportedHint }}</div>
      </template>

      <template v-else>
        <!-- 开场信息: the two fields the host fills in every time, one row each.
             Name is optional (an unnamed meeting is named after its start
             time); 参会称呼 is the only required field and is pre-filled from
             meeting.attendee_name when set — NOT from the account nickname
             agents use in a chat. Empty is a blocked state, not a silent one:
             the hint under the field says why the footer button is disabled. -->
        <MeetingCard>
          <div class="meeting-field-row">
            <label for="meeting-title-input">{{ t('meeting.create.name') }}</label>
            <input
              id="meeting-title-input"
              v-model="title"
              class="meeting-field-input"
              type="text"
              maxlength="80"
              data-role="meeting-title"
              :placeholder="t('meeting.create.namePlaceholder')"
              @keydown.enter="start"
            />
          </div>
          <div class="meeting-field-row">
            <label for="meeting-nick-input">{{ t('meeting.join.nick') }}</label>
            <input
              id="meeting-nick-input"
              v-model="nickname"
              class="meeting-field-input"
              type="text"
              :maxlength="MEETING_NICK_MAX"
              data-role="meeting-nick"
              :placeholder="t('meeting.join.nickPlaceholder')"
              :aria-invalid="!nicknameValid"
            />
          </div>
          <!-- The only line the field needs: why the footer button is disabled.
               Nothing explains what a 称谓 is — the placeholder already does. -->
          <div
            v-if="!nicknameValid"
            class="meeting-hint meeting-hint--required"
            data-role="meeting-nick-hint"
          >
            {{ t('meeting.create.nickRequired') }}
          </div>
        </MeetingCard>

        <!-- No meeting type: the picture is a CHOICE between "nothing" and the
             actual screens/windows, so it is a grid of frames rather than a
             checkbox followed by a list. Camera, microphone and 听记 are the
             independent parts of the same setup and share one group. -->
        <MeetingCard :title="t('meeting.create.av')">
          <div class="meeting-subsection">{{ t('meeting.create.picture') }}</div>
          <CaptureSourceGrid
            compact
            allow-off
            :sources="sources"
            :selected-id="screenChoice"
            :pick-label="pickLabel"
            :pick-busy="loadingSources"
            @select="screenChoice = $event"
            @pick="loadSources"
          />
          <div v-if="sourceHint" class="meeting-hint" data-role="meeting-sources">
            {{ sourceHint }}
          </div>

          <!-- Camera and microphone are one-line pill choices: the off state is
               the first pill, so one control answers the question instead of a
               checkbox plus a list underneath. A camera has no thumbnail, so an
               empty 16:9 frame would only promise a preview it cannot draw. The
               camera group stays on screen with no camera at all — 「不共享摄像头」
               is still the answer to "which camera". -->
          <DeviceChoiceGrid
            kind="video"
            :available="cameraAvailable"
            :label="t('meeting.create.cameraDevices')"
            :off-label="t('meeting.create.cameraOffCard')"
            :selected-id="cameraChoice"
            @select="cameraChoice = $event"
          />

          <div v-if="pictureHint" class="meeting-hint" data-role="meeting-picture">
            {{ pictureHint }}
          </div>

          <DeviceChoiceGrid
            kind="audio"
            :label="t('meeting.create.micDevices')"
            :off-label="t('meeting.create.micOffCard')"
            :selected-id="micChoice"
            @select="micChoice = $event"
          />
        </MeetingCard>

        <!-- The room-level switches the host decides for THIS meeting: they are
             not part of "which picture / which microphone", they are what the
             meeting allows. One pill per decision, on one line. -->
        <MeetingCard :title="t('meeting.create.options')">
          <div class="meeting-chips">
            <MeetingChip
              :on="allowTalk"
              data-role="meeting-allow-talk"
              @toggle="allowTalk = !allowTalk"
            >
              <Mic :size="13" />
              {{ t('liveShare.allowTalking') }}
            </MeetingChip>
            <MeetingChip
              :on="allowMemberScreen"
              data-role="meeting-allow-member-screen"
              @toggle="allowMemberScreen = !allowMemberScreen"
            >
              <component :is="MEETING_ICON" :size="13" />
              {{ t('liveShare.allowScreenShare') }}
            </MeetingChip>
            <!-- 听记 needs `MediaRecorder`, which not every engine has. The
                 switch is shown disabled with the reason rather than left on:
                 an enabled switch that produces no transcript is worse than an
                 honest "not here". -->
            <MeetingChip
              :on="notes"
              :disabled="!notesSupported"
              data-role="meeting-notes"
              @toggle="setNotes(!notes)"
            >
              <NotebookPen :size="13" />
              {{ t('meeting.create.notes') }}
            </MeetingChip>
          </div>
          <div v-if="!notesSupported" class="meeting-hint">
            {{ t('meeting.create.notesUnsupported') }}
          </div>
        </MeetingCard>

        <!-- 更多设置: everything that is set once in a while and then left
             alone. Collapsed by default so the form is one screen; when any
             value differs from its default the heading carries the count, so a
             collapsed section never hides a change the host made. -->
        <section class="meeting-card meeting-more" data-role="meeting-more">
          <button
            class="meeting-more__head"
            type="button"
            data-action="meeting-more-toggle"
            :aria-expanded="moreOpenEffective"
            aria-controls="meeting-more-body"
            @click="moreOpen = !moreOpen"
          >
            <span class="meeting-more__chev" aria-hidden="true"><ChevronRight :size="14" /></span>
            {{ t('meeting.create.more') }}
            <span class="meeting-more__spacer" />
            <span
              v-if="customizedCount > 0"
              class="meeting-more__badge"
              data-role="meeting-more-badge"
            >
              {{ t('meeting.create.moreCustomized', { n: customizedCount }) }}
            </span>
          </button>

          <div id="meeting-more-body" class="meeting-more__body" :hidden="!moreOpenEffective">
            <!-- Per meeting: split a shared microphone into separate speakers
                 after the meeting. Always visible so the option is discoverable,
                 but unusable until the models are installed — a switch that can
                 only fail must not look available. -->
            <label class="meeting-check">
              <input
                class="settings-item__choice"
                type="checkbox"
                :checked="diarize && notes && diarizeReady"
                :disabled="!notes || !diarizeReady"
                data-role="meeting-diarize"
                @change="diarize = ($event.target as HTMLInputElement).checked"
              />
              <span class="meeting-check__icon"><AudioLines :size="13" /></span>
              {{ t('meeting.create.diarize') }}
              <span v-if="!notes" class="meeting-check__note">
                {{ t('meeting.create.diarizeNeedsNotes') }}
              </span>
              <span v-else-if="!diarizeReady" class="meeting-check__note">
                {{ t('meeting.create.diarizeNeedsModel') }}
              </span>
            </label>
            <!-- Pictures are independent of the transcript: they are a persistent
                 artifact of this machine, and wanting one does not imply wanting
                 the other. Always shown, including for a voice meeting. -->
            <label class="meeting-check">
              <input
                class="settings-item__choice"
                type="checkbox"
                :checked="shots"
                data-role="meeting-shots"
                @change="shots = ($event.target as HTMLInputElement).checked"
              />
              <span class="meeting-check__icon"><ImageIcon :size="13" /></span>
              {{ t('meeting.create.shots') }}
            </label>

            <div class="meeting-more__divider" />

            <div class="meeting-subsection">{{ t('meeting.create.shareSecurity') }}</div>
            <ShareSecurityFields
              v-model:password="sharePassword"
              v-model:ttl-days="shareTtlDays"
              mode="create"
              layout="row"
              :default-ttl-days="defaultTtlDays"
            />

            <div class="meeting-more__divider" />

            <!-- 媒体转发服务: the only option here that needs a second deployment.
                 Only the per-meeting switch lives on this form — the endpoint and
                 credential are installation-wide and edited in 设置 → 视频会议
                 (MeetingRelaySetting). The action in the heading row goes there
                 instead of making the user find the page: it records the meeting
                 panel as the jump origin, so Back (edge swipe / Android back)
                 returns to this half-filled form. -->
            <div class="meeting-more__row" data-role="meeting-relay-section">
              <span class="meeting-subsection">{{ t('meeting.create.relay') }}</span>
              <button
                class="meeting-text-btn"
                type="button"
                data-action="meeting-relay-settings"
                @click="emit('relaySettings')"
              >
                {{ t('meeting.create.relaySettings') }}
              </button>
            </div>
            <div class="meeting-hint">{{ t('meeting.create.relayHint') }}</div>
            <div class="meeting-checks">
              <label class="meeting-check">
                <input
                  class="settings-item__choice"
                  type="checkbox"
                  :checked="useRelay"
                  data-role="meeting-relay"
                  @change="useRelay = ($event.target as HTMLInputElement).checked"
                />
                <span class="meeting-check__icon"><Radio :size="13" /></span>
                {{ t('meeting.create.relayEnable') }}
              </label>
            </div>
            <!-- Not configured yet: the switch can be flipped (the choice is still
                 a choice), but starting is blocked, and this is the only place that
                 can say where the missing half is edited. -->
            <div
              v-if="useRelay && !relayReady"
              class="meeting-hint meeting-hint--required"
              data-role="meeting-relay-missing"
            >
              {{ t('meeting.create.relayNotConfigured') }}
            </div>

            <div class="meeting-more__divider" />

            <!-- 传输与画面: two single-choice groups fixed for the life of the room.
                 Transport picks which path to try first (TCP relay or UDP/direct);
                 priority picks what to sacrifice when the link is tight. -->
            <div class="meeting-subsection" data-role="meeting-transport-section">
              {{ t('meeting.create.transportSection') }}
            </div>
            <div class="meeting-subsection meeting-more__label">{{ t('meeting.create.transportMode') }}</div>
            <div class="meeting-radio-group" role="radiogroup" data-role="meeting-transport">
              <label class="meeting-radio">
                <input
                  class="settings-item__choice"
                  type="radio"
                  name="meeting-transport"
                  value="tcp"
                  :checked="transportMode === 'tcp'"
                  data-role="meeting-transport-tcp"
                  @change="transportMode = 'tcp'"
                />
                {{ t('meeting.create.transportTcp') }}
              </label>
              <label class="meeting-radio">
                <input
                  class="settings-item__choice"
                  type="radio"
                  name="meeting-transport"
                  value="udp"
                  :checked="transportMode === 'udp'"
                  data-role="meeting-transport-udp"
                  @change="transportMode = 'udp'"
                />
                {{ t('meeting.create.transportUdp') }}
              </label>
            </div>
            <div class="meeting-hint">{{ t('meeting.create.transportHint') }}</div>

            <div class="meeting-subsection meeting-more__label">{{ t('meeting.create.priorityMode') }}</div>
            <div class="meeting-radio-group" role="radiogroup" data-role="meeting-priority">
              <label class="meeting-radio">
                <input
                  class="settings-item__choice"
                  type="radio"
                  name="meeting-priority"
                  value="latency"
                  :checked="priorityMode === 'latency'"
                  data-role="meeting-priority-latency"
                  @change="priorityMode = 'latency'"
                />
                {{ t('meeting.create.priorityLatency') }}
              </label>
              <label class="meeting-radio">
                <input
                  class="settings-item__choice"
                  type="radio"
                  name="meeting-priority"
                  value="quality"
                  :checked="priorityMode === 'quality'"
                  data-role="meeting-priority-quality"
                  @change="priorityMode = 'quality'"
                />
                {{ t('meeting.create.priorityQuality') }}
              </label>
            </div>
            <div class="meeting-hint">{{ t('meeting.create.priorityHint') }}</div>
          </div>
        </section>
      </template>
    </div>

    <div class="meeting-footer">
      <button class="fbtn fbtn--lg" type="button" @click="emit('back')">{{ t('common.cancel') }}</button>
      <button
        class="fbtn fbtn--lg fbtn-primary"
        type="button"
        data-action="meeting-start"
        :disabled="!canStart"
        @click="start"
      >
        {{ starting ? t('meeting.create.starting') : t('meeting.create.start') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 创建会议: name (optional) and the capture options.
 *
 * The options are the SAME refs the running meeting edits (useMeetingOptions),
 * so turning 听记 off here means it is off in the meeting too, and vice versa.
 *
 * There is no meeting type. What the host picks here is just the starting
 * state: the picture is a choice of frame, camera/microphone/听记 are
 * independent, every one of them can be changed again during the meeting, and
 * sharing no picture at all is allowed.
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, AudioLines, ChevronRight, ImageIcon, Mic, NotebookPen, Radio } from 'lucide-vue-next'
import CaptureSourceGrid from '@/components/live/CaptureSourceGrid.vue'
import DeviceChoiceGrid from '@/components/live/DeviceChoiceGrid.vue'
import MeetingCard from '@/components/live/MeetingCard.vue'
import MeetingChip from '@/components/live/MeetingChip.vue'
import HttpsNotice from '@/components/live/HttpsNotice.vue'
import ShareSecurityFields from '@/components/share/ShareSecurityFields.vue'
import { useToast } from '@/composables/useToast'
import { DEFAULT_DEVICE, applyMeetingDefaults, useMeetingOptions } from '@/composables/useMeetingOptions'
import { useMeetingNickname } from '@/composables/useMeetingNickname'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { notesRecordingSupported } from '@/composables/liveNotes'
import { useLiveSFUConfig } from '@/composables/useLiveSFUConfig'
import { apiGet } from '@/utils/api'
import { MEETING_NICK_MAX } from '@/share/meetingNickname'
import {
  hasCameraDevice,
  listCaptureSources,
  useLiveShare,
  type CaptureSource,
} from '@/composables/useLiveShare'
import { getNative } from '@/utils/clawbenchNative'
import { readMeetingTransportDefaults } from '@/utils/liveQualityPrefs'
import type { QualityPriority, TransportPref } from '@/utils/liveTransport'
import {
  browserScreenCaptureAvailable,
  isHttpOrigin,
  isInsecureCaptureContext,
} from '@/utils/screenCaptureSupport'
import { buildCaptureChoices, captureSourceIdOf } from '@/utils/captureSourceChoices'
import { recallCaptureSources, rememberCaptureSources } from '@/utils/captureSourceCache'
import { appLog } from '@/utils/appLog'
import { MEETING_ICON } from '@/utils/meetingIcon'
import '@/assets/modal-footer-btn.css'
import '@/assets/meeting-panel.css'
// The section / field / hint / checkbox primitives, shared with the running
// meeting's 会议管理 tab so one form has one look.
import '@/assets/meeting-form.css'
// The relay heading's word-level action (配置媒体转发服务) — the meeting views'
// shared inline text button.
import '@/assets/meeting-text-btn.css'

const props = defineProps<{ active?: boolean }>()
const emit = defineEmits<{ back: []; started: []; relaySettings: [] }>()

const { t } = useI18n()
const toast = useToast()
const share = useLiveShare()
const { micChoice, cameraChoice, notes, shots, diarize } = useMeetingOptions()
const transportDefaults = readMeetingTransportDefaults()
const transportMode = ref<TransportPref>(transportDefaults.transport)
const priorityMode = ref<QualityPriority>(transportDefaults.priority)
const { localConfig, serverConfig } = useSettingsConfig()
// A new create flow starts from the per-device defaults (设置 → 会议). The stage
// never re-applies them, so a choice made during the meeting survives.
applyMeetingDefaults({
  notes: localConfig.meetingDefaultNotes !== false,
  shots: localConfig.meetingDefaultShots !== false,
})
const { nickname, persist } = useMeetingNickname()
/**
 * 听记 needs `MediaRecorder`, which not every engine has. The switch is shown
 * disabled with the reason rather than left on: an enabled switch that produces
 * no transcript is worse than an honest "not here".
 */
const notesSupported = notesRecordingSupported()

// The speaker-split switch only appears when it can work: helper and both
// models. Asked once when the page opens.
const diarizeReady = ref(false)

// Turning notes off makes the split meaningless; clearing it prevents a stale
// tick from silently coming back when notes are turned on again.
function setNotes(on: boolean): void {
  notes.value = on
  if (!on) diarize.value = false
}
onMounted(async () => {
  try {
    const st = await apiGet<{ status?: { helper?: boolean; campplus?: boolean; pyannote?: boolean } }>(
      '/api/voiceprint',
    )
    diarizeReady.value = Boolean(st.status?.helper && st.status?.campplus && st.status?.pyannote)
  } catch {
    diarizeReady.value = false
  }
})

/**
 * What the host chose: '' for no picture, the browser tile for "let the browser
 * ask", otherwise a source id from the list.
 */
const screenChoice = ref('')

const title = ref('')
const sources = ref<CaptureSource[]>([])
const loadingSources = ref(false)
/**
 * Whether the OS has actually been asked for a source list.
 *
 * Enumerating screens is not free: on Wayland the request goes through the
 * desktop portal, which raises its own "what do you want to share" dialog. That
 * dialog must appear when the host asks to share something, not because this
 * form was opened — and "there is nothing to share" may only be claimed after a
 * real answer.
 */
const sourcesProbed = ref(false)
const starting = ref(false)
/** Whether this machine has a camera at all. */
const cameraAvailable = ref(true)

/**
 * The two audience permissions, seeded from the per-device defaults (both ON
 * out of the box).
 *
 * They are room-level switches rather than local capture choices, so they are
 * not part of useMeetingOptions: the running meeting reads them back from the
 * room, and the create response is what seeds that state. Turning one off here
 * is the same decision as turning it off in the 会议管理 tab, only earlier.
 */
const allowTalk = ref(localConfig.meetingDefaultAllowTalk !== false)
const allowMemberScreen = ref(localConfig.meetingDefaultAllowMemberScreen !== false)

// Optional access password and expiry for this meeting's share link.
const sharePassword = ref('')
const shareTtlDays = ref('')
const defaultTtlDays = computed(() => {
  const share = serverConfig.value.share as { link_ttl_days?: number } | undefined
  return Number(share?.link_ttl_days ?? 0) || 0
})

/**
 * Whether the client should ask for minutes when the meeting ends.
 *
 * Server config, read at start time: the trigger is client-side, so the
 * server's job is only to expose the preference. The stage still shows the
 * "生成" action, which is the manual path when this is off.
 */
const autoMinutes = computed(() => {
  const meeting = serverConfig.value.meeting as { auto_minutes?: boolean } | undefined
  return meeting?.auto_minutes !== false
})

/**
 * 媒体转发服务: a per-meeting choice backed by installation-wide credentials.
 *
 * The switch is what decides the topology (and with it the viewer ceiling).
 * The endpoint and credential are NOT edited here — they are shared by every
 * meeting on this server and live in 设置 → 视频会议. Default OFF: a meeting
 * that never asked for a relay must not start paying a hop through one.
 */
const useRelay = ref(false)
const { state: relayState, load: loadRelay } = useLiveSFUConfig()
/** The relay can only be selected once a working endpoint is stored. */
const relayReady = computed(() => relayState.value.configured)

/**
 * 更多设置: closed by default; the heading carries a badge when anything inside
 * differs from its default, so a collapsed section never hides a change the
 * host made (a relay meeting, a password, a different transport).
 */
const moreOpen = ref(false)
/** Whether any value inside the fold differs from its default. */
const customizedCount = computed(() => {
  let n = 0
  if (shots.value !== true) n += 1
  if (sharePassword.value !== '') n += 1
  if (shareTtlDays.value.trim() !== '') n += 1
  if (useRelay.value) n += 1
  if (transportMode.value !== transportDefaults.transport) n += 1
  if (priorityMode.value !== transportDefaults.priority) n += 1
  return n
})
const moreOpenEffective = computed(() => moreOpen.value)

const hasNativeCapture = computed(() => Boolean(getNative()?.listCaptureSources))
const browserCapture = browserScreenCaptureAvailable()
const canCapture = computed(() => hasNativeCapture.value || browserCapture)
/** Android has no source list: the system dialog decides what is mirrored. */
const isAndroidCapture = computed(() => Boolean(getNative()?.startScreenCapture))

const supported = computed(() => canCapture.value || isAndroidCapture.value || cameraAvailable.value)
/** Whether the user asked for a screen. */
const hasScreen = computed(() => screenChoice.value !== '')

/**
 * The tile that asks a host for a list it has not given yet.
 *
 * Only a native host can be in this state: a browser has the synthetic tile
 * above, and Android always has its one sentinel. Clicking re-runs the probe,
 * which is what makes the OS raise its own permission dialog (macOS screen
 * recording, Wayland portal).
 */
const pickLabel = computed(() => {
  if (sources.value.length > 0 || !canCapture.value) return ''
  return loadingSources.value ? t('meeting.create.picking') : t('meeting.create.pickSource')
})

/**
 * The one line under the picture grid, when there is nothing to show at all.
 *
 * The grid does NOT scroll and does not need a "scroll for more" hint: every
 * tile is laid out inline and the form body is the only scroll container.
 */
const sourceHint = computed(() => {
  if (
    sourcesProbed.value &&
    sources.value.length === 0 &&
    canCapture.value &&
    !loadingSources.value
  ) {
    return t('liveShare.noSources')
  }
  return ''
})

const unsupportedHint = computed(() => {
  return t('liveShare.captureNeedsClient')
})

/**
 * An insecure origin has no capture API at all. That case renders the shared
 * HTTPS notice (with its one-click fix) instead of the generic "update your
 * client" line, which would send the user looking in the wrong place.
 */
const insecure = isInsecureCaptureContext()

/**
 * The desktop shell promotes its own origin to a secure context, so this form
 * still works on http — but a guest opening the link cannot talk or share a
 * screen. The same banner the meeting list shows, repeated here because this is
 * where the link is about to be created.
 *
 * Gated on `canCapture`: when this machine cannot capture either, the block
 * notice below already says everything, and two notices with the same button
 * would be noise. (`canCapture` rather than `supported` because the latter also
 * waits on the camera probe — the banner would flash in and out on a host that
 * has no camera.)
 *
 * Gated on the protocol rather than on `isSecureContext`: the promotion above
 * makes that flag true in this shell, so asking it would never show the banner.
 */
const desktopInsecure = computed(
  () => canCapture.value && isHttpOrigin() && getNative()?.isDesktopApp?.() === true,
)

/** Camera on AND usable — a camera the OS cannot provide is not a picture. */
const cameraOn = computed(() => cameraChoice.value !== '' && cameraAvailable.value)

/**
 * The one line under the picture, when — and only when — it says something the
 * cards do not.
 *
 * The two card groups already show what is being sent, so "screen only",
 * "camera only" or "camera in the corner" would just repeat the selection back.
 * What they cannot show is why the camera group is missing altogether.
 */
const pictureHint = computed(() => {
  if (!cameraAvailable.value) return t('meeting.create.cameraNoDevice')
  return ''
})

/** The one required field: viewers see it in chat, and an empty name would fall
 *  back to the shared "User" label. */
const nicknameValid = computed(() => Boolean(nickname.value.trim()))

const canStart = computed(() => {
  if (starting.value) return false
  if (!supported.value) return false
  // Asking for the relay without a tested endpoint would create a room that
  // cannot carry media. Refusing here is the honest failure: the alternative is
  // a meeting that silently falls back to 8 seats.
  if (useRelay.value && !relayReady.value) return false
  return nicknameValid.value
})

/** Which id to publish: a browser pick has no id, the dialog decides. */
const selectedSourceId = computed(() => captureSourceIdOf(screenChoice.value))

/**
 * Draw the picture tiles for a source list.
 *
 * `[]` is a legitimate input and means "nobody has been asked yet": Android and
 * a plain browser still get their synthetic tile from it, while a native host
 * gets the "选择共享画面" tile that asks for a real list when clicked.
 *
 * Keeping the current choice when it still exists; otherwise default to the
 * first screen. Screen sharing stays the default (it is what this feature has
 * always been) and the camera stays opt-IN — turning somebody's camera on
 * because they opened a form is exactly the surprise this must not give —
 * unless there is no screen capture at all, where it is the only picture left.
 *
 * `pickDefault` is off when the list comes from the cache: a new meeting starts
 * with no picture (the host asks to share, this form does not decide for them),
 * while a list this visit actually asked for is a fresh answer to that question.
 */
function applyChoices(list: CaptureSource[], pickDefault = true): void {
  sources.value = buildCaptureChoices({
    list,
    android: isAndroidCapture.value,
    browser: browserCapture && !hasNativeCapture.value,
    entireScreen: t('liveShare.entireScreen'),
    browserSource: t('meeting.create.browserSource'),
  })

  if (!pickDefault) return
  const stillThere = sources.value.some((s) => s.id === screenChoice.value)
  if (!stillThere) {
    const screen = sources.value.find((s) => s.kind === 'screen')
    screenChoice.value = screen?.id ?? sources.value[0]?.id ?? ''
  }
}

/**
 * Ask the host for the source list — the click on "选择共享画面".
 *
 * This is the ONLY place that enumerates screens, because it is the only moment
 * the host has said they want to share one.
 */
async function loadSources(): Promise<void> {
  if (loadingSources.value) return
  loadingSources.value = true
  try {
    const [list, hasCamera] = await Promise.all([listCaptureSources(), hasCameraDevice()])
    sourcesProbed.value = true
    cameraAvailable.value = hasCamera
    rememberCaptureSources(list)
    applyChoices(list)

    // No screen to share: the camera is the only picture left, so it starts on.
    if (sources.value.length === 0 && hasCamera && cameraChoice.value === '') {
      cameraChoice.value = DEFAULT_DEVICE
    }
  } catch (e) {
    appLog.e('MeetingCreate', 'loadSources failed', e)
  } finally {
    loadingSources.value = false
  }
}

/**
 * The publisher's own label, frozen when the meeting starts.
 *
 * Read live from the account instead and a rename mid-meeting (this account
 * edited on another device) would split one person into two speakers, which the
 * transcript then merges as if they were different people.
 */
let hostLabel = ''

/**
 * Speaker labels for the transcript channels (publisher-side, localized).
 *
 * Every channel is labelled with the 称谓 the person entered, the publisher's
 * own included. A line like `[00:08] 泷泽：…` needs no separate explanation of
 * who "我" is, and the 称谓 is the spelling viewers use when they address the
 * host in the body — so the proofreader has something to check it against.
 *
 * A viewer's name is only known once the join frame has delivered it, hence the
 * ordinal fallback: an unattributable line is still better than a mislabelled
 * one. Called once per uploaded segment, not once per channel, so a name that
 * arrives after that viewer's first audio track still applies to the next one.
 */
function notesLabel(channel: string): string {
  if (channel === 'mic') return hostLabel
  const id = channel.startsWith('viewer:') ? channel.slice('viewer:'.length) : ''
  const name = share.viewers.value.find((v) => v.id === id)?.name.trim()
  if (name) return name
  const n = Number(id.replace(/^v/, '')) || 0
  return t('liveShare.notes.speakerViewer', { n })
}

async function start(): Promise<void> {
  if (!canStart.value) return
  if (sharePassword.value && (sharePassword.value.length < 4 || sharePassword.value.length > 64)) {
    toast.show(t('shareSecurity.passwordInvalid'), { type: 'error', icon: 'warning' })
    return
  }
  const ttlRaw = shareTtlDays.value.trim()
  if (ttlRaw !== '' && (!Number.isInteger(Number(ttlRaw)) || Number(ttlRaw) < 0)) {
    toast.show(t('shareSecurity.ttlInvalid'), { type: 'error', icon: 'warning' })
    return
  }
  starting.value = true
  try {
    // 参会称呼 (meeting.attendee_name), persisted before the room exists so the
    // name viewers see in chat is the one saved here. It never touches
    // user.nickname. A rejected name must stop the meeting rather than start it
    // under a different label.
    try {
      await persist()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : String(e), { type: 'error', icon: 'warning' })
      return
    }
    // Freeze the label now: `persist()` has just made it the account's name, and
    // every segment of this meeting must carry the same one.
    hostLabel = nickname.value.trim()
    const ok = await share.start({
      sourceId: selectedSourceId.value,
      screen: hasScreen.value,
      microphone: micChoice.value !== '',
      micDeviceId: micChoice.value === DEFAULT_DEVICE ? '' : micChoice.value,
      cameraDeviceId: cameraOn.value ? cameraChoice.value : '',
      notes: notes.value,
      shots: shots.value,
      diarize: diarize.value && diarizeReady.value,
      // When off, the audio is still merged on finish (so "重新识别转写" keeps
      // its source); only the automatic minutes request is skipped.
      autoMinutes: autoMinutes.value,
      allowTalk: allowTalk.value,
      allowMemberScreen: allowMemberScreen.value,
      // Fixed for the life of the room: the topology cannot change mid-meeting.
      useRelay: useRelay.value,
      // Transport and quality/latency priority, likewise fixed at creation.
      transport: transportMode.value,
      priority: priorityMode.value,
      shareTitle: title.value.trim(),
      password: sharePassword.value || undefined,
      ttlDays: ttlRaw !== '' ? Number(ttlRaw) : undefined,
      // The audience's member list names the host with this; without it the
      // host row can only say "主持人".
      hostName: hostLabel,
      notesLabel,
    })
    if (ok) {
      // A camera that failed while the screen still works does not fail the
      // meeting, so the error is surfaced here rather than by a false return.
      if (share.error.value) toast.show(share.error.value, { type: 'error', icon: 'warning' })
      emit('started')
      return
    }
    if (share.error.value) toast.show(share.error.value, { type: 'error', icon: 'warning' })
  } finally {
    starting.value = false
  }
}

onMounted(() => {
  // A disabled switch must not be left ON (it is a shared singleton, so the
  // running stage would read it back as "notes wanted").
  if (!notesSupported) notes.value = false
  // Read the installation-wide relay state: the switch is only usable once an
  // endpoint has been stored and tested in 设置 → 视频会议. The read is cached
  // module-wide, so entering this form twice costs one request.
  void loadRelay()
  // The host always starts with the microphone on. The choice is a shared
  // singleton (the running stage mutes/unmutes the same ref), so a previous
  // meeting — or a previous visit to this form — may have left it muted. A
  // chosen DEVICE is kept; only "muted" is reset. It stays a default, not a
  // lock: the mute card is right there.
  if (micChoice.value === '') micChoice.value = DEFAULT_DEVICE
  // Draw the tiles that need no OS call (Android's sentinel, a browser's own
  // picker) and leave the native list unasked: enumerating screens here would
  // raise the OS screen-share dialog merely because this form was opened. The
  // camera probe only reads device kinds, so it may run.
  //
  // A list the OS gave earlier in this session is drawn as-is, without choosing
  // a default: the tiles must not disappear on the second visit, but a new
  // meeting still starts with no picture unless the host asks for one.
  const known = recallCaptureSources()
  sourcesProbed.value = known !== null
  applyChoices(known ?? [], known === null)
  void hasCameraDevice().then((has) => {
    cameraAvailable.value = has
  })
})

/**
 * Re-read the relay state when the form comes back on screen.
 *
 * Jumping to 设置 → 视频会议 leaves this component mounted (the tab is only
 * hidden), so `onMounted` does not run again — without this the switch would
 * keep reporting the state from before the user configured the relay, and a
 * relay meeting would stay blocked until the tab was left for good.
 */
watch(
  () => props.active,
  (active) => {
    if (active) void loadRelay(true)
  },
)
</script>

<style scoped>
.meeting-panel { display: flex; flex-direction: column; flex: 1; min-height: 0; overflow: hidden; background: var(--panel-page-bg); }

/* .meeting-header / __title / __spacer / .meeting-body /
   .meeting-footer live in assets/meeting-panel.css (shared by all five meeting
   screens). This form page only widens the body via `.meeting-body--form`. */
/* .meeting-section / .meeting-input / .meeting-hint / .meeting-check /
   .meeting-subsection / .meeting-radio / .meeting-card / .meeting-field-row /
   .meeting-chip / .meeting-more live in assets/meeting-form.css — the running
   meeting's 会议管理 tab draws the same controls and must not grow a second
   copy. Nothing layout-related is left here. */
.meeting-warn {
  padding: var(--space-4) var(--space-5); border-radius: var(--radius-md);
  background: var(--bg-tertiary); color: var(--text-muted);
  font-size: var(--font-size-sm); line-height: 1.6;
}

</style>
