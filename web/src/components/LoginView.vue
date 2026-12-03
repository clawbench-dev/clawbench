<template>
  <div class="login-page">
    <!-- Decorative background elements -->
    <div class="login-bg-gradient"></div>
    <div class="login-bg-grid"></div>

    <div class="login-content">
      <!-- Brand section -->
      <div class="login-brand">
        <div class="login-logo-wrapper">
          <img class="login-logo" src="/logo-128.png" alt="ClawBench">
          <div class="login-logo-ring"></div>
        </div>
        <h1 class="login-title">ClawBench</h1>
        <p class="login-slogan">{{ t('login.slogan') }}</p>
        <p class="login-subtitle">{{ t('login.subtitle') }}</p>
      </div>

      <!-- Form section -->
      <div class="login-form-card">
        <!-- Server selector (APP mode, >=2 servers) -->
        <div v-if="isAppMode && showServerSelector" class="server-selector-wrapper">
          <div class="server-list-header">{{ t('login.savedServers') }}</div>
          <div class="server-selector">
            <div
              v-for="srv in servers"
              :key="srv.url"
              class="server-item"
              :class="{ active: srv.url === selectedServerUrl }"
              @click="selectServer(srv)"
            >
              <div class="server-info">
                <span class="server-indicator"></span>
                <Server :size="14" class="server-icon" />
                <!-- Named servers show the name; unnamed fall back to the
                     address. The full address stays available as a tooltip so
                     a named row is still identifiable. -->
                <span class="server-url" :title="srv.url">{{ getLabel(srv) }}</span>
              </div>
              <button class="server-delete" @click.stop="deleteServer(srv.url)" :title="t('login.deleteServer')">
                <X :size="12" />
              </button>
            </div>
          </div>
          <hr class="server-list-divider">
        </div>

        <!-- Login form (existing server) -->
        <form v-if="!showAddForm" @submit.prevent="handleSubmit">
          <!-- Enterprise login (LDAP/AD): the account is the company login
               name, verified against the directory. -->
          <template v-if="loginMode === 'enterprise' && enterpriseKind === 'ldap'">
            <div class="enterprise-head">
              <Building2 :size="16" class="enterprise-head-icon" />
              <span>{{ t('login.enterpriseLogin') }}</span>
              <span v-if="enterpriseDisplayName" class="enterprise-who">{{ enterpriseDisplayName }}</span>
            </div>
            <div class="input-group">
              <UserRound :size="18" class="input-icon" />
              <input
                type="text"
                class="text-input"
                v-model="username"
                :placeholder="t('login.usernamePlaceholder')"
                autocorrect="off"
                autocapitalize="none"
                spellcheck="false"
                autocomplete="username"
                :disabled="loading"
              />
            </div>
          </template>

          <!-- Enterprise login (SSO): a button that hands over to the company
               login page; this form never sees the password. -->
          <template v-else-if="loginMode === 'enterprise' && enterpriseKind === 'oidc'">
            <div class="enterprise-head">
              <Building2 :size="16" class="enterprise-head-icon" />
              <span>{{ t('login.enterpriseLogin') }}</span>
            </div>
            <a class="login-btn sso-btn" :href="ssoStartHref">
              <Building2 :size="18" />
              <span>{{ t('login.ssoGo') }}</span>
            </a>
          </template>

          <template v-if="showPasswordField && !(loginMode === 'enterprise' && enterpriseKind === 'oidc')">
            <div class="input-group" :class="{ 'input-group-after': enterpriseKind === 'ldap' && loginMode === 'enterprise' }">
              <svg class="input-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                <rect x="3" y="11" width="18" height="11" rx="2" ry="2"/>
                <path d="M7 11V7a5 5 0 0 1 10 0v4"/>
              </svg>
              <input
                type="password"
                v-model="password"
                :placeholder="inEnterprise ? t('login.companyPasswordPlaceholder') : t('login.passwordPlaceholder')"
                autocomplete="current-password"
                :disabled="loading"
              />
            </div>
          </template>

          <button v-if="!ssoOnly" type="submit" :disabled="loading || !canSubmit" class="login-btn">
            <LoadingIndicator v-if="loading" class="btn-spinner" size="sm" inline />
            <span>{{ loading ? t('login.verifying') : (inEnterprise ? t('login.enterpriseSubmit') : t('login.submit')) }}</span>
          </button>

          <!-- Enterprise login switch. Only drawn when the server has it on:
               a deployment that never configured it keeps the old page. -->
          <button
            v-if="methods?.enterprise?.enabled && !showAddForm"
            type="button"
            class="mode-switch"
            @click="setLoginMode(inEnterprise ? 'local' : 'enterprise')"
          >
            <Building2 v-if="!inEnterprise" :size="14" />
            <KeyRound v-else :size="14" />
            <span>{{ inEnterprise ? t('login.useLocalPassword') : t('login.useEnterpriseLogin') }}</span>
          </button>

          <div v-if="ssoError && !error" class="error sso-error">
            <AlertCircle :size="16" />
            {{ t(ssoErrorKey(ssoError) || 'login.serverError') }}
          </div>
          <div v-if="error" class="error">
            <AlertCircle :size="16" />
            {{ error }}
            <button v-if="isAppMode && networkError" class="reconfigure-link" @click="handleReconfigure">{{ t('appHeader.reconfigureServer') }}</button>
          </div>
        </form>

        <!-- Add server form -->
        <form v-else @submit.prevent="handleAddServer">
          <div class="input-group">
            <Tag :size="18" class="input-icon" />
            <input
              type="text"
              v-model="newServerName"
              :placeholder="t('login.serverNamePlaceholder')"
              maxlength="40"
              autocomplete="off"
              :disabled="loading"
            />
          </div>
          <div class="input-group" style="margin-top: var(--space-5);">
            <Server :size="18" class="input-icon" />
            <input
              type="text"
              class="server-url-input"
              v-model="newServerUrl"
              :placeholder="t('login.serverUrlPlaceholder')"
              autocorrect="off"
              autocapitalize="none"
              spellcheck="false"
              inputmode="url"
              autocomplete="off"
              :disabled="loading"
            />
          </div>
          <div class="input-group" style="margin-top: var(--space-5);">
            <svg class="input-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <rect x="3" y="11" width="18" height="11" rx="2" ry="2"/>
              <path d="M7 11V7a5 5 0 0 1 10 0v4"/>
            </svg>
            <input
              type="password"
              v-model="newServerPassword"
              :placeholder="t('login.serverPasswordPlaceholder')"
              autocomplete="off"
              :disabled="loading"
            />
          </div>
          <button type="submit" :disabled="loading || !newServerUrl" class="login-btn">
            <LoadingIndicator v-if="loading" class="btn-spinner" size="sm" inline />
            <span>{{ loading ? t('login.verifying') : t('login.addServerSubmit') }}</span>
          </button>
          <button type="button" class="cancel-btn" @click="showAddForm = false">{{ t('common.cancel') }}</button>
          <div v-if="error" class="error">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">
              <circle cx="12" cy="12" r="10"/><line x1="15" y1="9" x2="9" y2="15"/><line x1="9" y1="9" x2="15" y2="15"/>
            </svg>
            {{ error }}
          </div>
        </form>

        <!-- Add server button (APP mode) -->
        <button v-if="isAppMode && !showAddForm" class="add-server-btn" @click="showAddForm = true">
          <Plus :size="14" />
          <span>{{ t('login.addServer') }}</span>
        </button>
      </div>

      <!-- Install banner (mobile web only) -->
      <div v-if="showInstallBanner" class="install-banner">
        <div v-if="pwaInstall.showPwaInstall.value" class="install-row" role="button" tabindex="0" @click="handlePwaInstall" @keydown.enter="handlePwaInstall">
          <MonitorSmartphone :size="18" class="install-icon" />
          <div class="install-info">
            <span class="install-label">{{ t('pwa.addToHomeScreen') }}</span>
            <span class="install-desc">{{ t('pwa.installDescription') }}</span>
          </div>
          <ChevronRight :size="16" class="install-arrow" />
        </div>
        <div v-if="pwaInstall.showApkDownload.value" class="install-row" role="button" tabindex="0" @click="handleApkDownload" @keydown.enter="handleApkDownload">
          <Smartphone :size="18" class="install-icon" />
          <div class="install-info">
            <span class="install-label">{{ t('pwa.downloadAndroidApp') }}</span>
            <span class="install-desc">{{ t('pwa.downloadAndroidAppDesc') }}</span>
          </div>
          <ChevronRight :size="16" class="install-arrow" />
        </div>
      </div>

      <!-- Version line. The server version comes from the public /api/health
           probe (the only version source reachable before login); the client
           version is added only inside a native shell, where the bridge can
           report its own package version. -->
      <div v-if="serverVersion || clientVersion" class="login-versions">
        <span v-if="serverVersion" class="login-version-item">{{ t('login.versionServer', { v: serverVersion }) }}</span>
        <span v-if="serverVersion && clientVersion" class="login-version-sep">·</span>
        <span v-if="clientVersion" class="login-version-item">{{ t('login.versionClient', { v: clientVersion }) }}</span>
      </div>
    </div>

    <!-- iOS install instructions sheet -->
    <IosInstallDrawer :open="showIosSheet" @close="showIosSheet = false" />
  </div>
</template>

<script setup>
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppMode } from '@/composables/useAppMode'
import { usePwaInstall } from '@/composables/usePwaInstall'
import { useServerList, findNameConflict } from '@/composables/useServerList'
import { useDialog } from '@/composables/useDialog'
import { Server, X, Plus, Tag, MonitorSmartphone, Smartphone, ChevronRight, Building2, UserRound, KeyRound, AlertCircle } from 'lucide-vue-next'
import IosInstallDrawer from './common/IosInstallDrawer.vue'
import LoadingIndicator from './common/LoadingIndicator.vue'
import { downloadByUrl } from '@/utils/download'
import { getNative } from '@/utils/clawbenchNative'
import { normalizeServerUrl } from '@/utils/url'
import { appLog } from '@/utils/appLog'
import { apiGet, apiPost } from '@/utils/api'
import { enterpriseErrorKey, initialLoginMode, ssoErrorKey } from '@/utils/enterpriseLogin'
import { ssoErrorFromURL, ssoStartURL, urlWithoutSSOError } from '@/utils/enterpriseLoginPure'

const { t } = useI18n()
const { isAppMode } = useAppMode()
const dialog = useDialog()
const pwaInstall = usePwaInstall()
const emit = defineEmits(['loginSuccess'])

const { servers, load: loadServers, save: saveServer, remove: removeServer, getPassword, getLabel } = useServerList()

const password = ref('')
const loading = ref(false)
const error = ref('')
const networkError = ref(false)
const selectedServerUrl = ref('')
const showAddForm = ref(false)
const newServerUrl = ref('')
const newServerName = ref('')
const newServerPassword = ref('')
const showIosSheet = ref(false)
const showPasswordField = ref(true)

// ── Enterprise login ──
// `methods` is what the server reports (fetched on mount, public endpoint).
// `loginMode` is what the user picked; it starts from the server's default but
// the local password entry is always one click away.
const methods = ref(null)
const loginMode = ref('local')
const username = ref('')
const ssoError = ref('')

const enterpriseKind = computed(() => methods.value?.enterprise?.kind ?? 'ldap')
const enterpriseDisplayName = computed(() => methods.value?.enterprise?.display_name ?? '')
const inEnterprise = computed(() => loginMode.value === 'enterprise' && methods.value?.enterprise?.enabled === true)
const ssoOnly = computed(() => inEnterprise.value && enterpriseKind.value === 'oidc')
// Absolute so the SSO hand-off works from the native shells too (they load the
// page from a file/app origin and a relative link would stay in the shell).
const ssoStartHref = computed(() => ssoStartURL(window.location.origin))
const canSubmit = computed(() => {
  if (inEnterprise.value && enterpriseKind.value === 'ldap') {
    return username.value.trim() !== '' && password.value !== ''
  }
  return showPasswordField.value ? password.value !== '' : true
})

function setLoginMode(mode) {
  loginMode.value = mode
  error.value = ''
  ssoError.value = ''
}

async function loadAuthMethods() {
  try {
    methods.value = await apiGet('/api/auth/methods')
    loginMode.value = initialLoginMode(methods.value)
  } catch {
    // An older server has no such endpoint; the local password still works.
    appLog.d('login', 'auth methods probe failed')
    methods.value = null
  }
  const reason = ssoErrorFromURL(window.location.search)
  if (reason) {
    ssoError.value = reason
    // Never leave the error in the address bar: a refresh would show it again.
    // Pass a full URL (not a bare query) so older Android WebView builds, which
    // reject the query-only form, keep the path they are on.
    window.history.replaceState(null, '', urlWithoutSSOError(window.location.href))
  }
}

function handleSubmit() {
  if (inEnterprise.value && enterpriseKind.value === 'ldap') {
    return handleEnterpriseLogin()
  }
  return handleLogin()
}

async function handleEnterpriseLogin() {
  if (!username.value.trim() || !password.value) return
  loading.value = true
  error.value = ''
  networkError.value = false
  try {
    await apiPost('/api/auth/enterprise/login', {
      username: username.value.trim(),
      password: password.value,
    }, { timeoutMs: 20_000 })
    password.value = ''
    emit('loginSuccess')
  } catch (e) {
    // The server sends a machine-readable code in `error`; apiPost surfaces it
    // as the Error message (statusText on a network-level failure).
    const err = e ?? {}
    const key = enterpriseErrorKey(err.status === undefined ? '' : err.message)
    // A directory outage is not a wrong password: say so, and keep what the
    // user typed so they can retry once IT fixes the server.
    networkError.value = key === 'login.directoryUnavailable'
    error.value = t(key)
    if (key === 'login.wrongPassword') password.value = ''
    appLog.w('login', 'enterprise login rejected', { status: err.status })
  } finally {
    loading.value = false
  }
}

const showServerSelector = computed(() => servers.value.length >= 1)
const showInstallBanner = computed(() => pwaInstall.showPwaInstall.value || pwaInstall.showApkDownload.value)

// Version line at the bottom of the page. Server version is fetched from the
// public /api/health probe (see loadServerVersion); client version only exists
// inside a native shell.
const serverVersion = ref('')
const clientVersion = ref('')

async function loadServerVersion() {
  try {
    const res = await fetch('/api/health', { cache: 'no-store' })
    if (!res.ok) return
    const data = await res.json()
    serverVersion.value = typeof data?.version === 'string' ? data.version : ''
  } catch {
    // The login form already surfaces a network error when it matters; a
    // missing version line is not worth a second message.
    appLog.d('login', 'server version probe failed')
  }
}

async function loadClientVersion() {
  try {
    const native = getNative()
    if (!native?.getAppVersion) return
    const v = await native.getAppVersion()
    clientVersion.value = typeof v === 'string' ? v : ''
  } catch {
    appLog.d('login', 'client version probe failed')
  }
}

function selectServer(srv) {
  if (srv.url === selectedServerUrl.value) return
  selectedServerUrl.value = srv.url
  error.value = ''
  // Show password field only if no saved password; hide if password is stored
  const savedPassword = getPassword(srv.url)
  if (savedPassword) {
    password.value = savedPassword
    showPasswordField.value = false
  } else {
    password.value = ''
    showPasswordField.value = true
  }
  // Use native connectToServer for pre-auth, SSL handling, and error recovery
  if (getNative()?.connectToServer) {
    getNative()?.connectToServer?.(srv.url, savedPassword || '')
  } else {
    window.location.href = srv.url + '/login'
  }
}

async function deleteServer(url) {
  if (!await dialog.confirm(t('login.deleteServer'), { dangerous: true })) return
  await removeServer(url)
}

async function handleLogin() {
  if (!password.value) return
  loading.value = true
  error.value = ''
  networkError.value = false
  try {
    const res = await fetch('/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: password.value })
    })
    if (res.ok) {
      // Save password to Android native layer
      if (getNative()?.isNativeApp?.()) {
        getNative()?.setSSHPassword?.(password.value)
        // Also save to server list
        const currentUrl = window.location.origin
        await saveServer(currentUrl, password.value)
      }
      emit('loginSuccess')
    } else if (res.status >= 500) {
      error.value = t('login.serverError')
      // Don't show password field for server errors — not an auth issue
    } else if (res.status === 429) {
      error.value = t('login.wrongPassword')
      showPasswordField.value = true
      password.value = ''
    } else {
      // 401 or other 4xx — auth failure
      error.value = t('login.wrongPassword')
      showPasswordField.value = true
      password.value = ''
    }
  } catch {
    error.value = t('login.networkError')
    networkError.value = true
    // Don't show password field for network errors — not an auth issue
  } finally {
    loading.value = false
  }
}

async function handleAddServer() {
  if (!newServerUrl.value) return
  error.value = ''

  // Names are unique labels. Checked before touching the network so a
  // duplicate is rejected without a pointless connection attempt.
  if (findNameConflict(servers.value, newServerName.value)) {
    error.value = t('login.duplicateServerName')
    return
  }

  // Normalize URL. Nothing is guessed for IPv6: it must be written as
  // scheme://[address]:port, and anything shorter is rejected with a hint
  // rather than saved as an address the native layer cannot load.
  const url = normalizeServerUrl(newServerUrl.value)
  if (!url) {
    error.value = t('login.invalidServerAddress')
    return
  }

  loading.value = true

  // Save to native server list first (so it persists even if connection fails later)
  await saveServer(url, newServerPassword.value, newServerName.value)

  // Use native connectToServer for pre-auth, CORS bypass, SSL handling, and error recovery
  if (getNative()?.connectToServer) {
    getNative()?.connectToServer?.(url, newServerPassword.value)
    // connectToServer handles navigation, cookie injection, and error display
    // No need to handle response here — the native layer takes over
    return
  }

  // Fallback for non-APP mode (same-origin only)
  try {
    const res = await fetch(url + '/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: newServerPassword.value })
    })
    if (res.ok) {
      window.location.href = url + '/'
    } else if (res.status >= 500) {
      error.value = t('login.serverError')
    } else {
      error.value = t('login.wrongPassword')
    }
  } catch {
    error.value = t('login.networkError')
  } finally {
    loading.value = false
  }
}

function handleReconfigure() {
  if (getNative()?.showServerDialog) {
    getNative()?.showServerDialog?.()
  }
}

async function handlePwaInstall() {
  if (pwaInstall.canInstallPwa.value) {
    await pwaInstall.installPwa()
  } else if (pwaInstall.isIOS.value) {
    showIosSheet.value = true
  }
}

function handleApkDownload() {
  downloadByUrl('/api/apk', 'clawbench-android.apk', { viaNativeApp: true })
}

onMounted(() => {
  void loadServerVersion()
  void loadAuthMethods()
  if (isAppMode.value) {
    void loadClientVersion()
    void loadServers()
    // Set current server URL
    selectedServerUrl.value = window.location.origin
    // Pre-fill password if available
    const savedPassword = getPassword(selectedServerUrl.value)
    if (savedPassword) {
      password.value = savedPassword
      // Hide password field when saved password exists — only show on auth failure
      showPasswordField.value = false
    }
  }
})
</script>

<style scoped>
.login-page {
    min-height: 100vh;
    min-height: 100dvh;
    display: flex;
    align-items: center;
    justify-content: center;
    background: var(--bg-primary);
    position: relative;
    overflow: hidden;
}

/* Decorative background */
.login-bg-gradient {
    position: absolute;
    inset: 0;
    background: radial-gradient(ellipse 60% 50% at 20% 20%, color-mix(in srgb, var(--accent-color) 8%, transparent), transparent),
        radial-gradient(ellipse 50% 60% at 80% 80%, color-mix(in srgb, var(--accent-color) 6%, transparent), transparent);
    pointer-events: none;
}

.login-bg-grid {
    position: absolute;
    inset: 0;
    background-image: linear-gradient(color-mix(in srgb, var(--border-color) 30%, transparent) 1px, transparent 1px),
        linear-gradient(90deg, color-mix(in srgb, var(--border-color) 30%, transparent) 1px, transparent 1px);
    background-size: calc(48 * var(--dp)) calc(48 * var(--dp));
    mask-image: radial-gradient(ellipse 70% 70% at center, black, transparent);
    -webkit-mask-image: radial-gradient(ellipse 70% 70% at center, black, transparent);
    opacity: var(--opacity-disabled);
    pointer-events: none;
}

/* Content layout */
.login-content {
    position: relative;
    z-index: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    width: 100%;
    max-width: calc(380 * var(--dp));
    padding: 0 calc(24 * var(--dp));
    gap: calc(36 * var(--dp));
}

/* Brand section */
.login-brand {
    text-align: center;
    display: flex;
    flex-direction: column;
    align-items: center;
}

.login-logo-wrapper {
    position: relative;
    width: calc(96 * var(--dp));
    height: calc(96 * var(--dp));
    margin-bottom: var(--space-8);
}

.login-logo {
    width: calc(96 * var(--dp));
    height: calc(96 * var(--dp));
    border-radius: 50%;
    display: block;
    position: relative;
    z-index: 1;
    box-shadow: var(--shadow-md);
}

.login-logo-ring {
    position: absolute;
    inset: calc(-4 * var(--dp));
    border-radius: 50%;
    border: 2px solid color-mix(in srgb, var(--accent-color) 30%, transparent);
    animation: ring-pulse 3s ease-in-out infinite;
}

@keyframes ring-pulse {
    0%, 100% { opacity: var(--opacity-disabled); transform: scale(1); }
    50% { opacity: var(--opacity-hover); transform: scale(1.04); }
}

.login-title {
    font-size: calc(26 * var(--dp));
    font-weight: var(--font-weight-bold);
    color: var(--text-primary);
    letter-spacing: -0.02em;
    margin: 0 0 var(--space-4);
}

.login-slogan {
    font-size: var(--font-size-2xl);
    font-weight: var(--font-weight-medium);
    color: var(--accent-color);
    margin: 0 0 var(--space-2);
    letter-spacing: 0.08em;
}

.login-subtitle {
    font-size: var(--font-size-md);
    color: var(--text-muted);
    margin: 0;
}

/* Form card */
.login-form-card {
    width: 100%;
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    border-radius: var(--radius-lg);
    padding: calc(28 * var(--dp)) calc(24 * var(--dp));
    box-shadow: var(--shadow-sm);
}

/* Server selector */
.server-selector-wrapper {
    margin-bottom: 0;
}

.server-selector {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    margin-bottom: 0;
    max-height: calc(160 * var(--dp));
    overflow-y: auto;
}

/* Firefox only: Chromium 121+ ignores every ::-webkit-scrollbar rule (the
   themed bar and the hidden arrow buttons in css/scrollbar.css) as soon as the
   element sets `scrollbar-width`. Gating keeps the custom bar in Chromium while
   Firefox still gets a slim bar here. */
@supports not selector(::-webkit-scrollbar) {
    .server-selector {
        scrollbar-width: thin;
    }
}

.server-list-header {
    font-size: var(--font-size-sm);
    color: var(--text-secondary);
    margin-bottom: var(--space-3);
    letter-spacing: 0.02em;
    font-weight: var(--font-weight-medium);
}

.server-list-divider {
    border: none;
    border-top: 1px solid var(--border-color);
    margin: 0 0 var(--space-7) 0;
}

.server-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: var(--space-4) var(--space-5);
    border-radius: var(--radius-sm);
    border: 1.5px solid var(--border-color);
    cursor: pointer;
    transition: background var(--duration-fast), border-color var(--duration-fast);
    font-size: var(--font-size-md);
    background: transparent;
}

@media (hover: hover) {
  .server-item:hover {
    background: var(--bg-tertiary);
    border-color: #484f58;
  }
}

.server-item.active {
    background: color-mix(in srgb, var(--accent-color) 6%, var(--bg-primary));
    border: 1.5px solid var(--accent-color);
    color: var(--text-primary);
}

.server-item.active .server-icon {
    color: var(--accent-color);
}

.server-item.active .server-delete {
    color: var(--text-secondary);
}

@media (hover: hover) {
  .server-item.active .server-delete:hover {
    color: var(--color-red, #ef4444);
    background: color-mix(in srgb, var(--color-red, #ef4444) 12%, transparent);
  }
}

.server-info {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-width: 0;
    flex: 1;
}

.server-indicator {
    flex-shrink: 0;
    width: calc(8 * var(--dp));
    height: calc(8 * var(--dp));
    border-radius: 50%;
    border: 1.5px solid var(--border-color);
    background: transparent;
    transition: background var(--duration-base), border-color var(--duration-base);
}

.server-item.active .server-indicator {
    border-color: var(--accent-color);
    background: var(--accent-color);
}

.server-icon {
    flex-shrink: 0;
    color: var(--text-secondary);
    transition: color var(--duration-base);
}

.server-url {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: var(--font-weight-medium);
}

.server-delete {
    flex-shrink: 0;
    border: none;
    background: transparent;
    color: var(--text-secondary);
    cursor: pointer;
    padding: var(--space-1);
    border-radius: var(--radius-xs);
    display: flex;
    align-items: center;
    justify-content: center;
    transition: background var(--duration-fast), color var(--duration-fast);
}

@media (hover: hover) {
  .server-delete:hover {
    background: color-mix(in srgb, var(--color-red, #ef4444) 10%, transparent);
    color: var(--color-red, #ef4444);
  }
}

.input-group {
    position: relative;
    display: flex;
    align-items: center;
}

/* Enterprise login */
.enterprise-head {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    margin-bottom: var(--space-4);
    font-size: var(--font-size-md);
    font-weight: var(--font-weight-semibold);
    color: var(--text-primary);
}

.enterprise-head-icon {
    color: var(--accent-color);
    flex-shrink: 0;
}

.enterprise-who {
    margin-left: auto;
    font-weight: var(--font-weight-regular);
    font-size: var(--font-size-xs);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

/* Second input directly under the first (username + password). */
.input-group-after {
    margin-top: var(--space-5);
}

input[type="text"].text-input {
    width: 100%;
    padding: calc(13 * var(--dp)) calc(14 * var(--dp)) calc(13 * var(--dp)) calc(42 * var(--dp));
    border: 1.5px solid var(--border-color);
    border-radius: var(--radius-md);
    font-size: var(--font-size-xl);
    outline: none;
    background: var(--bg-primary);
    color: var(--text-primary);
    transition: border-color var(--duration-slow), box-shadow var(--duration-slow);
    box-sizing: border-box;
}

/* SSO hand-off: an anchor styled like the submit button. */
.sso-btn {
    text-decoration: none;
    box-sizing: border-box;
}

/* Switch between the enterprise entry and the local password. */
.mode-switch {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-2);
    width: 100%;
    margin-top: var(--space-5);
    padding: var(--space-3);
    border: none;
    background: transparent;
    color: var(--text-muted);
    font-size: var(--font-size-sm);
    cursor: pointer;
    border-radius: var(--radius-sm);
    transition: color var(--duration-base), background var(--duration-base);
}

@media (hover: hover) {
  .mode-switch:hover {
    color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 6%, transparent);
  }
}

.input-icon {
    position: absolute;
    left: calc(14 * var(--dp));
    width: calc(18 * var(--dp));
    height: calc(18 * var(--dp));
    color: var(--text-muted);
    pointer-events: none;
    flex-shrink: 0;
}

input[type="password"],
.server-url-input {
    width: 100%;
    padding: calc(13 * var(--dp)) calc(14 * var(--dp)) calc(13 * var(--dp)) calc(42 * var(--dp));
    border: 1.5px solid var(--border-color);
    border-radius: var(--radius-md);
    font-size: var(--font-size-xl);
    outline: none;
    background: var(--bg-primary);
    color: var(--text-primary);
    transition: border-color var(--duration-slow), box-shadow var(--duration-slow);
    box-sizing: border-box;
}

input:focus {
    border-color: var(--accent-color);
    box-shadow: 0 0 0 calc(3 * var(--dp)) color-mix(in srgb, var(--accent-color) 12%, transparent);
}

.login-btn {
    width: 100%;
    padding: calc(13 * var(--dp));
    margin-top: var(--space-7);
    border: none;
    border-radius: var(--radius-md);
    background: var(--accent-color);
    color: #fff;
    font-size: var(--font-size-xl);
    font-weight: var(--font-weight-semibold);
    cursor: pointer;
    transition: background var(--duration-slow), transform var(--duration-fast), box-shadow var(--duration-slow);
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-4);
}

@media (hover: hover) {
  .login-btn:hover:not(:disabled) {
    background: var(--accent-hover);
    box-shadow: 0 calc(4 * var(--dp)) calc(14 * var(--dp)) color-mix(in srgb, var(--accent-color) 30%, transparent);
  }
}

.login-btn:active:not(:disabled) {
    transform: scale(0.98);
}

.login-btn:disabled {
    opacity: var(--opacity-muted);
    cursor: default;
}

/* Unified loader inside the accent button → white arc */
.login-btn .btn-spinner {
    --li-color: #fff;
}

.cancel-btn {
    width: 100%;
    padding: var(--space-5);
    margin-top: var(--space-4);
    border: 1px solid var(--border-color);
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text-secondary);
    font-size: var(--font-size-lg);
    cursor: pointer;
    transition: background var(--duration-base);
}

@media (hover: hover) {
  .cancel-btn:hover {
    background: var(--bg-tertiary);
  }

  .reconfigure-link:hover {
    background: color-mix(in srgb, var(--color-red, #dc2626) 20%, transparent);
  }

  .add-server-btn:hover {
    background: color-mix(in srgb, var(--accent-color) 6%, transparent);
    color: var(--accent-color);
    border-color: var(--accent-color);
  }
}

.error {
    margin-top: calc(14 * var(--dp));
    padding: var(--space-5) calc(14 * var(--dp));
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--color-red, #dc2626) 8%, var(--bg-primary));
    border: 1px solid color-mix(in srgb, var(--color-red, #dc2626) 20%, var(--border-color));
    color: var(--color-red, #dc2626);
    font-size: var(--font-size-md);
    display: flex;
    align-items: center;
    gap: var(--space-4);
}

.error svg {
    flex-shrink: 0;
}

.reconfigure-link {
    margin-left: auto;
    padding: var(--space-1) var(--space-4);
    border: 1px solid color-mix(in srgb, var(--color-red, #dc2626) 40%, transparent);
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--color-red, #dc2626) 10%, transparent);
    color: var(--color-red, #dc2626);
    font-size: var(--font-size-xs);
    font-weight: var(--font-weight-medium);
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: background var(--duration-base);
}

/* Add server button */
.add-server-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-3);
    width: 100%;
    padding: var(--space-5);
    margin-top: var(--space-6);
    border: 1px dashed var(--border-color);
    border-radius: var(--radius-md);
    background: transparent;
    color: color-mix(in srgb, var(--accent-color) 70%, var(--text-secondary));
    font-size: var(--font-size-md);
    cursor: pointer;
    transition: background var(--duration-base), color var(--duration-base), border-color var(--duration-base);
}

/* Install banner */
.install-banner {
    width: 100%;
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
}

.install-row {
    display: flex;
    align-items: center;
    gap: var(--space-5);
    padding: var(--space-5) var(--space-6);
    border-radius: var(--radius-md);
    background: var(--bg-secondary);
    border: 1px solid var(--border-color);
    cursor: pointer;
    transition: background var(--duration-base), border-color var(--duration-base);
}

@media (hover: hover) {
  .install-row:hover {
    background: var(--bg-tertiary);
    border-color: var(--accent-color);
  }
}

.install-icon {
    color: var(--accent-color);
    flex-shrink: 0;
}

.install-info {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
}

.install-label {
    font-size: var(--font-size-md);
    font-weight: var(--font-weight-semibold);
    color: var(--text-primary);
}

.install-desc {
    font-size: var(--font-size-xs);
    color: var(--text-muted);
}

.install-arrow {
    color: var(--text-muted);
    flex-shrink: 0;
}

/* Version line */
.login-versions {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-wrap: wrap;
    gap: var(--space-3);
    font-size: var(--font-size-xs);
    color: var(--text-muted);
    /* The parent column already adds a 36dp gap between blocks; the version
       line belongs closer to the card it annotates. */
    margin-top: calc(-20 * var(--dp));
    user-select: text;
}

.login-version-item {
    white-space: nowrap;
}

.login-version-sep {
    opacity: var(--opacity-disabled);
}
</style>
