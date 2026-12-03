<template>
  <div class="dingtalk-login">
    <!-- 建组织引导常驻：钉钉没有「建组织」API，程序无法代做。用户若停留在
         默认组织且该组织限制创建应用，扫码后会在 CREATING 阶段失败。 -->
    <div class="dingtalk-login__guide" :class="{ 'dingtalk-login__guide--alert': isFailed }">
      <div class="dingtalk-login__guide-title">{{ t('settings.items.dingtalkLogin.orgGuideTitle') }}</div>
      <div class="dingtalk-login__guide-text">{{ t('settings.items.dingtalkLogin.orgGuideText') }}</div>
      <a
        class="fbtn dingtalk-login__org-link"
        :class="{ 'fbtn-primary': isFailed }"
        :href="CREATE_ORG_URL"
        target="_blank"
        rel="noopener noreferrer"
      >
        <ExternalLink :size="13" />
        {{ t('settings.items.dingtalkLogin.createOrg') }}
      </a>
    </div>

    <div class="dingtalk-login__desc">{{ t('settings.items.dingtalkLogin.desc') }}</div>

    <!-- The QR session lives only in server memory, so a page refresh or a
         service restart wipes it — the credentials it wrote do not. Hold the
         card on a spinner until the persisted config has been read; showing
         "not started" first would read as "my login was lost". -->
    <div v-if="!statusReady" class="dingtalk-login__card">
      <div class="dingtalk-login__qr dingtalk-login__qr--empty">
        <LoadingIndicator size="md" />
      </div>
      <div class="dingtalk-login__hint">{{ t('settings.items.dingtalkLogin.loading') }}</div>
    </div>

    <div v-else-if="login" class="dingtalk-login__card">
      <div class="dingtalk-login__head">
        <span class="dingtalk-login__name">{{ statusLabel }}</span>
        <span v-if="isSuccess" class="dingtalk-login__badge dingtalk-login__badge--ok">
          <Check :size="12" />
          {{ t('settings.items.dingtalkLogin.connected') }}
        </span>
        <span v-else-if="isFailed" class="dingtalk-login__badge dingtalk-login__badge--bad">
          <AlertCircle :size="12" />
          {{ t('settings.items.dingtalkLogin.failed') }}
        </span>
      </div>

      <template v-if="!isTerminal">
        <div v-if="qrDataUrl" class="dingtalk-login__qr">
          <img :src="qrDataUrl" :alt="t('settings.items.dingtalkLogin.scanHint')" />
        </div>
        <div v-else class="dingtalk-login__qr dingtalk-login__qr--empty">
          <LoadingIndicator size="md" />
        </div>
        <div class="dingtalk-login__hint">{{ t('settings.items.dingtalkLogin.scanHint') }}</div>
      </template>

      <!-- The backend message is the actionable Chinese explanation; the
           diagnostic code is only a last-resort fallback for older servers. -->
      <div v-if="login.message" :class="isFailed ? 'dingtalk-login__error' : 'dingtalk-login__hint'">
        {{ login.message }}
      </div>
      <div v-else-if="login.error" class="dingtalk-login__error">{{ login.error }}</div>

      <div class="dingtalk-login__actions">
        <button
          v-if="!isTerminal"
          type="button"
          class="fbtn"
          :disabled="busy"
          @click="cancelLogin"
        >
          {{ t('settings.items.dingtalkLogin.cancel') }}
        </button>
        <button
          v-if="isTerminal"
          type="button"
          class="fbtn fbtn-primary"
          :disabled="busy"
          @click="startLogin"
        >
          <QrCode :size="13" />
          {{ t('settings.items.dingtalkLogin.rescan') }}
        </button>
      </div>
    </div>

    <!-- A connection saved by an earlier scan (or manual save). Derived from
         the persisted config, so it survives both a page refresh and a server
         restart — unlike the in-memory QR session above. -->
    <div v-else-if="savedConnection" class="dingtalk-login__card">
      <div class="dingtalk-login__head">
        <span class="dingtalk-login__name">{{ t('settings.items.dingtalkLogin.connected') }}</span>
        <span class="dingtalk-login__badge dingtalk-login__badge--ok">
          <Check :size="12" />
          {{ t('settings.items.dingtalkLogin.connected') }}
        </span>
      </div>
      <div class="dingtalk-login__meta">
        {{ t('settings.items.dingtalkAppKey') }}: {{ savedConnection.appKey }}
      </div>
      <div class="dingtalk-login__hint">{{ t('settings.items.dingtalkLogin.connectedHint') }}</div>
      <div class="dingtalk-login__actions">
        <button type="button" class="fbtn" :disabled="busy" @click="startLogin">
          <LoadingIndicator v-if="busy" size="sm" inline class="dingtalk-login__spin" />
          <QrCode v-else :size="13" />
          {{ t('settings.items.dingtalkLogin.rescan') }}
        </button>
      </div>
    </div>

    <div v-else class="dingtalk-login__card">
      <div class="dingtalk-login__hint">{{ t('settings.items.dingtalkLogin.notStarted') }}</div>
      <div class="dingtalk-login__actions">
        <button type="button" class="fbtn fbtn-primary" :disabled="busy" @click="startLogin">
          <LoadingIndicator v-if="busy" size="sm" inline class="dingtalk-login__spin" />
          <QrCode v-else :size="13" />
          {{ t('settings.items.dingtalkLogin.start') }}
        </button>
      </div>
    </div>

    <div v-if="error" class="dingtalk-login__error">{{ error }}</div>
    <div v-else-if="statusFailed" class="dingtalk-login__error">
      {{ t('settings.items.dingtalkLogin.statusFailed') }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, Check, ExternalLink, QrCode } from 'lucide-vue-next'
import QRCode from 'qrcode'
import { apiDelete, apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import '@/assets/modal-footer-btn.css'

const TAG = 'DingTalkLogin'
const { t } = useI18n()
const { loadConfig, serverConfig } = useSettingsConfig()

const CREATE_ORG_URL = 'https://applink.dingtalk.com/page/createorg'

interface LoginView {
  login_id: string
  state: string
  qr_url: string
  stage: string
  message: string
  error: string
  expires_at: number
  poll_interval_ms: number
}

const DEFAULT_POLL_INTERVAL_MS = 2000
const MIN_POLL_INTERVAL_MS = 500
const MAX_POLL_INTERVAL_MS = 60000
const REQUEST_TIMEOUT_MS = 15000
/** Transient poll failures tolerated before giving up (same as WeChat). */
const MAX_POLL_FAILURES = 5
/** Rasterise large, downscale with CSS — stays crisp at any UI scale. */
const QR_PIXEL_SIZE = 512

const login = ref<LoginView | null>(null)
const qrDataUrl = ref('')
const busy = ref(false)
const error = ref('')
/** False until the persisted config has been read once. */
const statusReady = ref(false)
/** The read produced nothing — distinct from "the server says not connected". */
const statusFailed = ref(false)

/** The slice of GET /api/config that decides whether a connection is saved. */
interface PersistedDingTalkConfig {
  push_mode?: string
  dingtalk?: {
    enabled?: boolean
    app_key?: string
    app_secret?: string
  }
}

/** Stops every loop and the in-flight request handling once the panel is gone. */
let cancelled = false
/** Generation of the active poll loop; bumped on cancel/unmount/supersede. */
let loopToken = 0
/** Releases the pending poll sleep immediately on unmount. */
let cancelSleep: (() => void) | null = null
/** qr_url last rendered — repeated polls must not redraw an unchanged QR. */
let renderedUrl = ''

const isSuccess = computed(() => login.value?.state === 'success')
const isFailed = computed(() => login.value?.state === 'failed' || login.value?.state === 'expired')
const isTerminal = computed(() => isSuccess.value || isFailed.value)

/**
 * A connection saved by an earlier scan or manual save.
 *
 * The QR session only lives in server memory, so a page refresh or a service
 * restart wipes it. The credentials it produced are written to config.yaml and
 * reloaded on startup, so they are what the panel must fall back to — showing
 * "not started" after either event is exactly the bug this guards against.
 *
 * Mirrors the server's own start gate (dingtalkPushEnabled): mode, explicit
 * enable flag, and both credentials.
 */
const savedConnection = computed(() => {
  const cfg = serverConfig.value as PersistedDingTalkConfig
  if (cfg.push_mode !== 'dingtalk') return null
  const dt = cfg.dingtalk
  if (!dt || dt.enabled === false) return null
  if (!dt.app_key || !dt.app_secret) return null
  return { appKey: dt.app_key }
})

const statusLabel = computed(() => {
  const view = login.value
  if (!view) return ''
  if (view.state === 'success') return t('settings.items.dingtalkLogin.connected')
  if (view.state === 'failed') return t('settings.items.dingtalkLogin.failed')
  if (view.state === 'expired') return t('settings.items.dingtalkLogin.expired')
  const stageKey = `settings.items.dingtalkLogin.stage_${view.stage}`
  // vue-i18n returns the key itself when a stage is unknown (e.g. a newer
  // backend adds one). Fall back to the generic waiting label then.
  const label = t(stageKey)
  return label === stageKey ? t('settings.items.dingtalkLogin.stage_WAITING') : label
})

async function renderQR(view: LoginView) {
  if (!view.qr_url || view.qr_url === renderedUrl) return
  try {
    qrDataUrl.value = await QRCode.toDataURL(view.qr_url, {
      width: QR_PIXEL_SIZE,
      margin: 1,
      errorCorrectionLevel: 'M',
    })
    // Record only after success so a failed render can be retried on the next poll.
    renderedUrl = view.qr_url
  } catch (e) {
    appLog.w(TAG, 'QR render failed', e)
    error.value = t('settings.items.dingtalkLogin.qrRenderFailed')
  }
}

function sleep(ms: number) {
  return new Promise<void>(resolve => {
    const timer = setTimeout(() => {
      cancelSleep = null
      resolve()
    }, ms)
    cancelSleep = () => {
      clearTimeout(timer)
      cancelSleep = null
      resolve()
    }
  })
}

function stopLoop() {
  loopToken++
  cancelSleep?.()
}

function pollInterval(view: LoginView): number {
  const raw = view.poll_interval_ms
  if (!Number.isFinite(raw) || raw <= 0) return DEFAULT_POLL_INTERVAL_MS
  return Math.min(Math.max(raw, MIN_POLL_INTERVAL_MS), MAX_POLL_INTERVAL_MS)
}

async function pollLoop(id: string, interval: number) {
  const mine = ++loopToken
  let failures = 0

  while (!cancelled && mine === loopToken) {
    await sleep(interval)
    if (cancelled || mine !== loopToken) return

    let view: LoginView
    try {
      view = await apiGet<LoginView>(
        `/api/push/dingtalk/login?id=${encodeURIComponent(id)}`,
        { timeoutMs: REQUEST_TIMEOUT_MS },
      )
    } catch (e) {
      if (cancelled || mine !== loopToken) return
      const code = (e as Error & { status?: number }).status
      // 404 = the session was reaped or the server restarted. It does NOT
      // necessarily mean the scan failed: if the phone approved just before
      // the restart, the credentials are already on disk and the login
      // succeeded. Re-read the persisted config before declaring expiry.
      if (code === 404) {
        appLog.w(TAG, 'login session gone', { id, code })
        await loadConfig()
        if (cancelled || mine !== loopToken) return
        if (savedConnection.value) {
          login.value = null
          return
        }
        login.value = {
          login_id: id,
          state: 'expired',
          qr_url: '',
          stage: 'EXPIRED',
          message: t('settings.items.dingtalkLogin.sessionExpired'),
          error: '',
          expires_at: 0,
          poll_interval_ms: interval,
        }
        return
      }
      failures++
      if (failures >= MAX_POLL_FAILURES) {
        appLog.w(TAG, 'giving up polling', { id, failures })
        error.value = t('settings.items.dingtalkLogin.pollGaveUp')
        return
      }
      continue
    }
    if (cancelled || mine !== loopToken) return

    failures = 0
    login.value = view
    if (!isTerminal.value) await renderQR(view)

    if (view.state === 'success') {
      // The scan has already changed the server config. Pull it now so the
      // manual credential rows below re-sync from the snapshot watcher and
      // show the masked values — without this they still read as empty.
      void loadConfig()
      return
    }
    if (isTerminal.value) return
  }
}

async function startLogin() {
  if (busy.value) return
  stopLoop()
  busy.value = true
  error.value = ''
  qrDataUrl.value = ''
  renderedUrl = ''
  try {
    const view = await apiPost<LoginView>('/api/push/dingtalk/login', {}, {
      timeoutMs: REQUEST_TIMEOUT_MS,
    })
    // The panel may have been torn down while the POST was in flight; `login`
    // is still null at that point, so onBeforeUnmount had nothing to cancel.
    if (cancelled) {
      void apiDelete(`/api/push/dingtalk/login?id=${encodeURIComponent(view.login_id)}`).catch(() => {})
      return
    }
    login.value = view
    await renderQR(view)
    if (!isTerminal.value) void pollLoop(view.login_id, pollInterval(view))
  } catch (e) {
    appLog.w(TAG, 'start login failed', e)
    error.value = t('settings.items.dingtalkLogin.startFailed')
  } finally {
    busy.value = false
  }
}

async function cancelLogin() {
  const id = login.value?.login_id
  // Stop the loop BEFORE the request: otherwise the next tick re-renders the
  // cancelled session and the QR card comes back.
  stopLoop()
  login.value = null
  qrDataUrl.value = ''
  renderedUrl = ''
  if (!id) return
  busy.value = true
  try {
    await apiDelete(`/api/push/dingtalk/login?id=${encodeURIComponent(id)}`, {
      timeoutMs: REQUEST_TIMEOUT_MS,
    })
  } catch (e) {
    appLog.w(TAG, 'cancel failed', e)
  } finally {
    busy.value = false
  }
}

onMounted(async () => {
  // SettingsPage refreshes /api/config when the tab opens, so only fetch when
  // nothing has landed yet (cold start or an earlier failed load). Either way
  // the card stays on the spinner until this settles, so the panel never
  // flashes "not started" at a user who is in fact connected.
  if (Object.keys(serverConfig.value).length === 0) {
    await loadConfig()
  }
  statusFailed.value = Object.keys(serverConfig.value).length === 0
  statusReady.value = true
})

onBeforeUnmount(() => {
  cancelled = true
  stopLoop()
  // Tell the server to stop its login goroutine: it would otherwise keep
  // polling for minutes with no UI to report to. A terminal session is done.
  const id = login.value?.login_id
  if (id && !isTerminal.value) {
    void apiDelete(`/api/push/dingtalk/login?id=${encodeURIComponent(id)}`).catch(() => {})
  }
})
</script>

<style scoped>
.dingtalk-login {
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}
.dingtalk-login__guide {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-5);
  border: 1px solid color-mix(in srgb, var(--color-info) 30%, var(--border-color));
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--color-info) 6%, var(--bg-tertiary));
}
/* A failed scan is almost always an org/permission problem — make the
   create-org action impossible to miss at that moment. */
.dingtalk-login__guide--alert {
  border-color: color-mix(in srgb, var(--color-red) 55%, var(--border-color));
  background: color-mix(in srgb, var(--color-red) 6%, var(--bg-tertiary));
}
.dingtalk-login__guide-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.dingtalk-login__guide-text {
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
  overflow-wrap: anywhere;
}
/* <a> reusing .fbtn must drop the UA anchor border explicitly. */
.dingtalk-login__org-link {
  border: none;
  text-decoration: none;
  flex-shrink: 0;
}
.dingtalk-login__desc {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.dingtalk-login__card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
}
.dingtalk-login__head {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  width: 100%;
}
.dingtalk-login__name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}
.dingtalk-login__meta {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  font-family: var(--font-mono);
  overflow-wrap: anywhere;
}
.dingtalk-login__badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: calc(2 * var(--dp)) var(--space-4);
  border-radius: var(--radius-full);
  font-size: var(--font-size-sm);
}
.dingtalk-login__badge--ok {
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
}
.dingtalk-login__badge--bad {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 12%, transparent);
}
.dingtalk-login__qr {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(200 * var(--dp));
  height: calc(200 * var(--dp));
  padding: var(--space-4);
  border-radius: var(--radius-sm);
  /* QR plates stay white in every theme — dark-on-dark is unscannable. */
  background: #fff;
}
.dingtalk-login__qr img {
  width: 100%;
  height: 100%;
  display: block;
}
.dingtalk-login__qr--empty {
  background: var(--bg-tertiary);
}
.dingtalk-login__hint {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  text-align: center;
  line-height: var(--line-height-normal);
}
.dingtalk-login__actions {
  display: flex;
  gap: var(--space-4);
  flex-wrap: wrap;
  justify-content: center;
}
.dingtalk-login__error {
  color: var(--color-red);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
  overflow-wrap: anywhere;
}
.dingtalk-login__spin {
  --li-color: currentColor;
}
</style>
