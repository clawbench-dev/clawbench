<template>
  <div class="feishu-login">
    <div class="feishu-login__desc">{{ t('settings.items.feishuLogin.desc') }}</div>

    <!-- The QR session lives only in server memory, so a page refresh or a
         service restart wipes it — the credentials it wrote do not. Hold the
         card on a spinner until the persisted config has been read; showing
         "not started" first would read as "my setup was lost". -->
    <div v-if="!statusReady" class="feishu-login__card">
      <div class="feishu-login__qr feishu-login__qr--empty">
        <LoadingIndicator size="md" />
      </div>
      <div class="feishu-login__hint">{{ t('settings.items.feishuLogin.loading') }}</div>
    </div>

    <div v-else-if="login" class="feishu-login__card">
      <div class="feishu-login__head">
        <span class="feishu-login__name">{{ statusLabel }}</span>
        <span v-if="isSuccess" class="feishu-login__badge feishu-login__badge--ok">
          <Check :size="12" />
          {{ t('settings.items.feishuLogin.connected') }}
        </span>
        <span v-else-if="isFailed" class="feishu-login__badge feishu-login__badge--bad">
          <AlertCircle :size="12" />
          {{ t('settings.items.feishuLogin.failed') }}
        </span>
      </div>

      <template v-if="!isTerminal">
        <div v-if="qrDataUrl" class="feishu-login__qr">
          <img :src="qrDataUrl" :alt="t('settings.items.feishuLogin.scanHint')" />
        </div>
        <div v-else class="feishu-login__qr feishu-login__qr--empty">
          <LoadingIndicator size="md" />
        </div>
        <div class="feishu-login__hint">{{ t('settings.items.feishuLogin.scanHint') }}</div>
      </template>

      <!-- The backend message is the actionable Chinese explanation; the
           diagnostic code is only a last-resort fallback for older servers. -->
      <div v-if="login.message" :class="isFailed ? 'feishu-login__error' : 'feishu-login__hint'">
        {{ login.message }}
      </div>
      <div v-else-if="login.error" class="feishu-login__error">{{ login.error }}</div>

      <div class="feishu-login__actions">
        <button
          v-if="!isTerminal"
          type="button"
          class="fbtn"
          :disabled="busy"
          @click="cancelLogin"
        >
          {{ t('settings.items.feishuLogin.cancel') }}
        </button>
        <button
          v-if="isTerminal"
          type="button"
          class="fbtn fbtn-primary"
          :disabled="busy"
          @click="startLogin"
        >
          <QrCode :size="13" />
          {{ t('settings.items.feishuLogin.rescan') }}
        </button>
      </div>
    </div>

    <!-- A setup saved by an earlier scan (or typed by hand). Derived from the
         persisted config, so it survives both a page refresh and a server
         restart — unlike the in-memory QR session above. -->
    <div v-else-if="savedConnection" class="feishu-login__card">
      <div class="feishu-login__head">
        <span class="feishu-login__name">{{ t('settings.items.feishuLogin.connected') }}</span>
        <span class="feishu-login__badge feishu-login__badge--ok">
          <Check :size="12" />
          {{ t('settings.items.feishuLogin.connected') }}
        </span>
      </div>
      <div class="feishu-login__meta">
        {{ t('settings.items.feishuAppId') }}: {{ savedConnection.appId }}
      </div>
      <div class="feishu-login__hint">{{ t('settings.items.feishuLogin.connectedHint') }}</div>
      <div class="feishu-login__actions">
        <button type="button" class="fbtn" :disabled="busy" @click="startLogin">
          <LoadingIndicator v-if="busy" size="sm" inline class="feishu-login__spin" />
          <QrCode v-else :size="13" />
          {{ t('settings.items.feishuLogin.rescan') }}
        </button>
      </div>
    </div>

    <div v-else class="feishu-login__card">
      <div class="feishu-login__hint">{{ t('settings.items.feishuLogin.notStarted') }}</div>
      <div class="feishu-login__actions">
        <button type="button" class="fbtn fbtn-primary" :disabled="busy" @click="startLogin">
          <LoadingIndicator v-if="busy" size="sm" inline class="feishu-login__spin" />
          <QrCode v-else :size="13" />
          {{ t('settings.items.feishuLogin.start') }}
        </button>
      </div>
    </div>

    <div v-if="error" class="feishu-login__error">{{ error }}</div>
    <div v-else-if="statusFailed" class="feishu-login__error">
      {{ t('settings.items.feishuLogin.statusFailed') }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, Check, QrCode } from 'lucide-vue-next'
import QRCode from 'qrcode'
import { apiDelete, apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import '@/assets/modal-footer-btn.css'

const TAG = 'FeishuLogin'
const { t } = useI18n()
const { loadConfig, serverConfig } = useSettingsConfig()

interface LoginView {
  login_id: string
  state: string
  qr_url: string
  message: string
  error: string
  expires_at: number
}

const DEFAULT_POLL_INTERVAL_MS = 2000
const REQUEST_TIMEOUT_MS = 15000
/** Transient poll failures tolerated before giving up (same as WeChat/DingTalk). */
const MAX_POLL_FAILURES = 5
/** Rasterise large, downscale with CSS — stays crisp at any UI scale. */
const QR_PIXEL_SIZE = 512

const login = ref<LoginView | null>(null)
const qrDataUrl = ref('')
const busy = ref(false)
const error = ref('')
/** False until the persisted config has been read once. */
const statusReady = ref(false)
/** The read produced nothing — distinct from "the server says not configured". */
const statusFailed = ref(false)

/** The slice of GET /api/config that decides whether a setup is saved. */
interface PersistedFeishuConfig {
  feishu?: {
    enabled?: boolean
    app_id?: string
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
 * A setup saved by an earlier scan or by hand.
 *
 * The QR session only lives in server memory, so a page refresh or a service
 * restart wipes it. The credentials it produced are written to config.yaml and
 * reloaded on startup, so they are what the panel must fall back to.
 *
 * Only the presence of both credentials is checked: unlike DingTalk, a scan does
 * not switch push_mode, so requiring mode === 'feishu' would hide a setup the
 * user deliberately saved without enabling it yet.
 */
const savedConnection = computed(() => {
  const cfg = serverConfig.value as PersistedFeishuConfig
  const fs = cfg.feishu
  if (!fs) return null
  if (!fs.app_id || !fs.app_secret) return null
  return { appId: fs.app_id }
})

const statusLabel = computed(() => {
  const view = login.value
  if (!view) return ''
  if (view.state === 'success') return t('settings.items.feishuLogin.connected')
  if (view.state === 'failed') return t('settings.items.feishuLogin.failed')
  if (view.state === 'expired') return t('settings.items.feishuLogin.expired')
  return t('settings.items.feishuLogin.waiting')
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
    error.value = t('settings.items.feishuLogin.qrRenderFailed')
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

async function pollLoop(id: string, interval: number) {
  const mine = ++loopToken
  let failures = 0

  while (!cancelled && mine === loopToken) {
    await sleep(interval)
    if (cancelled || mine !== loopToken) return

    let view: LoginView
    try {
      view = await apiGet<LoginView>(
        `/api/push/feishu/login?id=${encodeURIComponent(id)}`,
        { timeoutMs: REQUEST_TIMEOUT_MS },
      )
    } catch (e) {
      if (cancelled || mine !== loopToken) return
      const code = (e as Error & { status?: number }).status
      // 404 = the session was reaped or the server restarted. It does NOT
      // necessarily mean the scan failed: if the phone approved just before
      // the restart, the credentials are already on disk and the setup
      // succeeded. Re-read the persisted config before declaring expiry.
      if (code === 404) {
        appLog.w(TAG, 'setup session gone', { id, code })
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
          message: t('settings.items.feishuLogin.sessionExpired'),
          error: '',
          expires_at: 0,
        }
        return
      }
      failures++
      if (failures >= MAX_POLL_FAILURES) {
        appLog.w(TAG, 'giving up polling', { id, failures })
        error.value = t('settings.items.feishuLogin.pollGaveUp')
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
      // manual credential rows below re-sync and show the masked values —
      // without this they still read as empty.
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
    const view = await apiPost<LoginView>('/api/push/feishu/login', {}, {
      timeoutMs: REQUEST_TIMEOUT_MS,
    })
    // The panel may have been torn down while the POST was in flight; `login`
    // is still null at that point, so onBeforeUnmount had nothing to cancel.
    if (cancelled) {
      void apiDelete(`/api/push/feishu/login?id=${encodeURIComponent(view.login_id)}`).catch(() => {})
      return
    }
    login.value = view
    await renderQR(view)
    if (!isTerminal.value) void pollLoop(view.login_id, DEFAULT_POLL_INTERVAL_MS)
  } catch (e) {
    appLog.w(TAG, 'start setup failed', e)
    error.value = t('settings.items.feishuLogin.startFailed')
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
    await apiDelete(`/api/push/feishu/login?id=${encodeURIComponent(id)}`, {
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
  // flashes "not started" at a user who is in fact configured.
  if (Object.keys(serverConfig.value).length === 0) {
    await loadConfig()
  }
  statusFailed.value = Object.keys(serverConfig.value).length === 0
  statusReady.value = true
})

onBeforeUnmount(() => {
  cancelled = true
  stopLoop()
})
</script>

<style scoped>
.feishu-login {
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}
.feishu-login__desc {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.feishu-login__card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
}
.feishu-login__head {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  width: 100%;
}
/* flex: 1 pushes the badge to the right and stops it from stretching. */
.feishu-login__name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}
.feishu-login__meta {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  font-family: var(--font-mono);
  overflow-wrap: anywhere;
}
.feishu-login__badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: calc(2 * var(--dp)) var(--space-4);
  border-radius: var(--radius-full);
  font-size: var(--font-size-sm);
  flex-shrink: 0;
}
/* A tinted background, not the solid colour: the text must stay readable. */
.feishu-login__badge--ok {
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
}
.feishu-login__badge--bad {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 12%, transparent);
}
.feishu-login__qr {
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
.feishu-login__qr img {
  width: 100%;
  height: 100%;
  display: block;
}
.feishu-login__qr--empty {
  background: var(--bg-tertiary);
}
.feishu-login__hint {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  text-align: center;
  line-height: var(--line-height-normal);
}
.feishu-login__error {
  color: var(--color-red);
  font-size: var(--font-size-sm);
  text-align: center;
  line-height: var(--line-height-normal);
}
.feishu-login__actions {
  display: flex;
  gap: var(--space-4);
  flex-wrap: wrap;
  justify-content: center;
}
</style>
