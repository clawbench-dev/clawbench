<template>
  <div class="ent-panel">
    <div class="ent-panel__desc">{{ t('settings.items.enterpriseLoginDesc') }}</div>

    <!-- Which entry the login page opens with. Local password is never
         removed; the switch only decides what is shown first. -->
    <div class="ent-panel__row">
      <div class="ent-panel__row-text">
        <span class="ent-panel__label">{{ t('settings.items.enterpriseEnabled') }}</span>
        <span class="ent-panel__hint">{{ t('settings.items.enterpriseEnabledHint') }}</span>
      </div>
      <label class="ent-switch">
        <input v-model="form.enabled" type="checkbox" data-role="ent-enabled">
        <span class="ent-switch__track"></span>
      </label>
    </div>

    <div class="ent-panel__row">
      <div class="ent-panel__row-text">
        <span class="ent-panel__label">{{ t('settings.items.enterpriseDefault') }}</span>
        <span class="ent-panel__hint">{{ t('settings.items.enterpriseDefaultHint') }}</span>
      </div>
      <label class="ent-switch">
        <input v-model="form.default" type="checkbox" :disabled="!form.enabled" data-role="ent-default">
        <span class="ent-switch__track"></span>
      </label>
    </div>

    <div class="ent-panel__field">
      <label class="ent-panel__label">{{ t('settings.items.enterpriseKind') }}</label>
      <div class="ent-segmented">
        <button
          type="button"
          :class="{ active: form.kind === 'ldap' }"
          data-action="ent-kind-ldap"
          @click="form.kind = 'ldap'"
        >{{ t('settings.items.enterpriseKindLdap') }}</button>
        <button
          type="button"
          :class="{ active: form.kind === 'oidc' }"
          data-action="ent-kind-oidc"
          @click="form.kind = 'oidc'"
        >{{ t('settings.items.enterpriseKindOidc') }}</button>
      </div>
    </div>

    <!-- ── LDAP / AD ── -->
    <template v-if="form.kind === 'ldap'">
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-ldap-url">{{ t('settings.items.entLdapUrl') }}</label>
        <input id="ent-ldap-url" v-model="form.ldap.url" class="ent-panel__input" type="text" spellcheck="false" placeholder="ldaps://ad.corp.example:636">
        <span class="ent-panel__hint">{{ t('settings.items.entLdapUrlHint') }}</span>
      </div>
      <div class="ent-panel__row">
        <div class="ent-panel__row-text">
          <span class="ent-panel__label">{{ t('settings.items.entLdapStartTls') }}</span>
          <span class="ent-panel__hint">{{ t('settings.items.entLdapStartTlsHint') }}</span>
        </div>
        <label class="ent-switch">
          <input v-model="form.ldap.start_tls" type="checkbox">
          <span class="ent-switch__track"></span>
        </label>
      </div>
      <div class="ent-panel__row">
        <div class="ent-panel__row-text">
          <span class="ent-panel__label">{{ t('settings.items.entLdapInsecure') }}</span>
          <span class="ent-panel__hint">{{ t('settings.items.entLdapInsecureHint') }}</span>
        </div>
        <label class="ent-switch">
          <input v-model="form.ldap.insecure_skip_verify" type="checkbox">
          <span class="ent-switch__track"></span>
        </label>
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-ldap-binddn">{{ t('settings.items.entLdapBindDn') }}</label>
        <input id="ent-ldap-binddn" v-model="form.ldap.bind_dn" class="ent-panel__input" type="text" spellcheck="false">
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-ldap-bindpw">{{ t('settings.items.entLdapBindPassword') }}</label>
        <input
          id="ent-ldap-bindpw"
          v-model="form.ldap.bind_password"
          class="ent-panel__input"
          type="password"
          autocomplete="new-password"
          :placeholder="saved.ldap.bind_password_set ? t('settings.items.entSecretSaved') : ''"
        >
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-ldap-basedn">{{ t('settings.items.entLdapBaseDn') }}</label>
        <input id="ent-ldap-basedn" v-model="form.ldap.base_dn" class="ent-panel__input" type="text" spellcheck="false" placeholder="dc=corp,dc=example">
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-ldap-filter">{{ t('settings.items.entLdapFilter') }}</label>
        <input id="ent-ldap-filter" v-model="form.ldap.user_filter" class="ent-panel__input" type="text" spellcheck="false">
        <span class="ent-panel__hint">{{ t('settings.items.entLdapFilterHint', { f: FILTER_SAMPLE }) }}</span>
      </div>

      <details class="ent-panel__advanced">
        <summary>{{ t('settings.items.entAdvanced') }}</summary>
        <div class="ent-grid">
          <label v-for="f in ldapAttrFields" :key="f.key" class="ent-panel__field">
            <span class="ent-panel__label">{{ t(f.label) }}</span>
            <input v-model="form.ldap[f.key]" class="ent-panel__input" type="text" spellcheck="false">
          </label>
        </div>
      </details>
    </template>

    <!-- ── SSO (OIDC) ── -->
    <template v-else>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-oidc-issuer">{{ t('settings.items.entOidcIssuer') }}</label>
        <input id="ent-oidc-issuer" v-model="form.oidc.issuer" class="ent-panel__input" type="text" spellcheck="false" placeholder="https://login.corp.example">
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-oidc-client">{{ t('settings.items.entOidcClientId') }}</label>
        <input id="ent-oidc-client" v-model="form.oidc.client_id" class="ent-panel__input" type="text" spellcheck="false">
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-oidc-secret">{{ t('settings.items.entOidcSecret') }}</label>
        <input
          id="ent-oidc-secret"
          v-model="form.oidc.client_secret"
          class="ent-panel__input"
          type="password"
          autocomplete="new-password"
          :placeholder="saved.oidc.client_secret_set ? t('settings.items.entSecretSaved') : ''"
        >
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-oidc-redirect">{{ t('settings.items.entOidcRedirect') }}</label>
        <input
          id="ent-oidc-redirect"
          v-model="form.oidc.redirect_url"
          class="ent-panel__input"
          type="text"
          spellcheck="false"
          :placeholder="suggestedRedirect"
        >
        <span class="ent-panel__hint">{{ t('settings.items.entOidcRedirectHint') }}</span>
      </div>
      <div class="ent-panel__field">
        <label class="ent-panel__label" for="ent-oidc-scopes">{{ t('settings.items.entOidcScopes') }}</label>
        <input id="ent-oidc-scopes" v-model="form.oidc.scopes" class="ent-panel__input" type="text" spellcheck="false">
      </div>
      <details class="ent-panel__advanced">
        <summary>{{ t('settings.items.entAdvanced') }}</summary>
        <div class="ent-grid">
          <label v-for="f in oidcClaimFields" :key="f.key" class="ent-panel__field">
            <span class="ent-panel__label">{{ t(f.label) }}</span>
            <input v-model="form.oidc[f.key]" class="ent-panel__input" type="text" spellcheck="false">
          </label>
        </div>
      </details>
    </template>

    <div class="ent-panel__field">
      <label class="ent-panel__label" for="ent-grace">{{ t('settings.items.enterpriseGrace') }}</label>
      <input id="ent-grace" v-model.number="form.offline_grace_days" class="ent-panel__input ent-panel__input--narrow" type="number" min="-1" max="90">
      <span class="ent-panel__hint">{{ t('settings.items.enterpriseGraceHint') }}</span>
    </div>

    <!-- What the last successful login said the user is. -->
    <div class="ent-panel__row">
      <span class="ent-panel__label">{{ t('settings.items.enterpriseIdentity') }}</span>
      <span class="ent-panel__value" data-role="ent-identity">
        {{ identity.display_name || identity.username || t('settings.items.enterpriseIdentityEmpty') }}
        <template v-if="identity.department"> · {{ identity.department }}</template>
      </span>
    </div>

    <div class="ent-panel__actions">
      <button type="button" class="ent-btn" :disabled="saving" data-action="ent-save" @click="save">
        {{ saving ? t('common.saving') : t('common.save') }}
      </button>
      <button type="button" class="ent-btn ent-btn--ghost" :disabled="testing" data-action="ent-test" @click="test">
        {{ testing ? t('settings.items.entTesting') : t('settings.items.entTest') }}
      </button>
    </div>
    <div v-if="testSample && form.kind === 'ldap'" class="ent-panel__field">
      <label class="ent-panel__label" for="ent-sample">{{ t('settings.items.entTestSample') }}</label>
      <input id="ent-sample" v-model="testSample" class="ent-panel__input" type="text" spellcheck="false">
    </div>

    <div v-if="message" class="ent-msg" :class="`ent-msg--${message.kind}`" data-role="ent-message">
      {{ message.text }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiGet, apiPost, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'

interface LdapForm {
  url: string
  start_tls: boolean
  insecure_skip_verify: boolean
  bind_dn: string
  bind_password: string
  base_dn: string
  user_filter: string
  attr_display_name: string
  attr_email: string
  attr_department: string
  attr_employee_id: string
  attr_title: string
}

interface OidcForm {
  issuer: string
  client_id: string
  client_secret: string
  scopes: string
  redirect_url: string
  claim_display_name: string
  claim_email: string
  claim_department: string
  claim_employee_id: string
  claim_title: string
}

const { t } = useI18n()

// The literal placeholder, kept out of the message so vue-i18n never parses
// the double braces as an interpolation.
const FILTER_SAMPLE = '(sAMAccountName={{username}})'

const form = reactive({
  enabled: false,
  kind: 'ldap' as 'ldap' | 'oidc',
  default: false,
  offline_grace_days: 0,
  ldap: {
    url: '', start_tls: false, insecure_skip_verify: false,
    bind_dn: '', bind_password: '', base_dn: '',
    user_filter: '(sAMAccountName={{username}})',
    attr_display_name: 'displayName', attr_email: 'mail', attr_department: 'department',
    attr_employee_id: 'employeeID', attr_title: 'title',
  } as LdapForm,
  oidc: {
    issuer: '', client_id: '', client_secret: '', scopes: 'openid profile email',
    redirect_url: '', claim_display_name: 'name', claim_email: 'email',
    claim_department: 'department', claim_employee_id: 'employee_id', claim_title: 'title',
  } as OidcForm,
})

const saved = reactive({
  ldap: { bind_password_set: false },
  oidc: { client_secret_set: false },
})
const identity = reactive({
  username: '',
  display_name: '',
  department: '',
})
const saving = ref(false)
const testing = ref(false)
const testSample = ref('')
const message = ref<{ kind: 'ok' | 'error'; text: string } | null>(null)

const ldapAttrFields = [
  { key: 'attr_display_name' as const, label: 'settings.items.entAttrDisplayName' },
  { key: 'attr_email' as const, label: 'settings.items.entAttrEmail' },
  { key: 'attr_department' as const, label: 'settings.items.entAttrDepartment' },
  { key: 'attr_employee_id' as const, label: 'settings.items.entAttrEmployeeId' },
  { key: 'attr_title' as const, label: 'settings.items.entAttrTitle' },
]
const oidcClaimFields = [
  { key: 'claim_display_name' as const, label: 'settings.items.entAttrDisplayName' },
  { key: 'claim_email' as const, label: 'settings.items.entAttrEmail' },
  { key: 'claim_department' as const, label: 'settings.items.entAttrDepartment' },
  { key: 'claim_employee_id' as const, label: 'settings.items.entAttrEmployeeId' },
  { key: 'claim_title' as const, label: 'settings.items.entAttrTitle' },
]

// The address IT must register as the callback. Derived, not configured, so a
// fresh install can already tell IT what to whitelist.
const suggestedRedirect = computed(() => `${window.location.origin}/api/auth/enterprise/callback`)

function applyConfig(data: Record<string, unknown>) {
  form.enabled = Boolean(data.enabled)
  form.kind = data.kind === 'oidc' ? 'oidc' : 'ldap'
  form.default = Boolean(data.default)
  form.offline_grace_days = Number(data.offline_grace_days ?? 0)
  const l = (data.ldap ?? {}) as Record<string, unknown>
  const o = (data.oidc ?? {}) as Record<string, unknown>
  Object.assign(form.ldap, {
    url: String(l.url ?? ''),
    start_tls: Boolean(l.start_tls),
    insecure_skip_verify: Boolean(l.insecure_skip_verify),
    bind_dn: String(l.bind_dn ?? ''),
    bind_password: '',
    base_dn: String(l.base_dn ?? ''),
    user_filter: String(l.user_filter ?? ''),
    attr_display_name: String(l.attr_display_name ?? ''),
    attr_email: String(l.attr_email ?? ''),
    attr_department: String(l.attr_department ?? ''),
    attr_employee_id: String(l.attr_employee_id ?? ''),
    attr_title: String(l.attr_title ?? ''),
  })
  Object.assign(form.oidc, {
    issuer: String(o.issuer ?? ''),
    client_id: String(o.client_id ?? ''),
    client_secret: '',
    scopes: String(o.scopes ?? ''),
    redirect_url: String(o.redirect_url ?? ''),
    claim_display_name: String(o.claim_display_name ?? ''),
    claim_email: String(o.claim_email ?? ''),
    claim_department: String(o.claim_department ?? ''),
    claim_employee_id: String(o.claim_employee_id ?? ''),
    claim_title: String(o.claim_title ?? ''),
  })
  saved.ldap.bind_password_set = Boolean(l.bind_password_set)
  saved.oidc.client_secret_set = Boolean(o.client_secret_set)
}

async function load() {
  try {
    const [cfg, id] = await Promise.all([
      apiGet<Record<string, unknown>>('/api/auth/enterprise/config'),
      apiGet<{ identity: Record<string, unknown> }>('/api/auth/identity').catch(() => null),
    ])
    applyConfig(cfg)
    if (id?.identity) {
      identity.username = String(id.identity.username ?? '')
      identity.display_name = String(id.identity.display_name ?? '')
      identity.department = String(id.identity.department ?? '')
    }
  } catch (e) {
    appLog.w('settings', 'enterprise config load failed')
    message.value = { kind: 'error', text: (e as Error).message }
  }
}

/**
 * Only the block in use is sent. Sending both would overwrite the other
 * method's saved settings with whatever this form happens to hold (including
 * defaults for fields it never loaded), so switching back and forth would
 * quietly erase them.
 */
function activeBlock(): Record<string, unknown> {
  return form.kind === 'ldap' ? { ...form.ldap } : { ...form.oidc }
}

function errorText(e: unknown): string {
  const err = e as Error & { detail?: unknown }
  // The settings endpoints put the human reason in `detail`; the code alone
  // ("invalid_config") tells the admin nothing actionable.
  if (typeof err.detail === 'string' && err.detail) return err.detail
  if (err.message === 'local_password_required') return t('settings.items.entNeedLocalPassword')
  if (err.message === 'invalid_config') return t('settings.items.entInvalidConfig')
  if (err.message === 'write_failed') return t('settings.items.entWriteFailed')
  return err.message
}

async function save() {
  saving.value = true
  message.value = null
  try {
    const data = await apiPut<Record<string, unknown>>('/api/auth/enterprise/config', {
      enabled: form.enabled,
      kind: form.kind,
      default: form.default,
      offline_grace_days: form.offline_grace_days,
      [form.kind]: activeBlock(),
    }, { timeoutMs: 20_000 })
    applyConfig(data)
    message.value = { kind: 'ok', text: t('settings.items.entSaved') }
  } catch (e) {
    message.value = { kind: 'error', text: errorText(e) }
  } finally {
    saving.value = false
  }
}

async function test() {
  testing.value = true
  message.value = null
  try {
    const res = await apiPost<{ attributes?: Record<string, string> }>(
      '/api/auth/enterprise/test',
      {
        sample_username: testSample.value.trim(),
        kind: form.kind,
        [form.kind]: activeBlock(),
      },
      { timeoutMs: 20_000 },
    )
    const attrs = res.attributes ?? {}
    const mapped = attrs.display_name || attrs.email || attrs.department
    message.value = {
      kind: 'ok',
      text: mapped
        ? `${t('settings.items.entTestOk')} ${attrd(attrs)}`
        : t('settings.items.entTestOk'),
    }
  } catch (e) {
    message.value = { kind: 'error', text: errorText(e) }
  } finally {
    testing.value = false
  }
}

function attrd(attrs: Record<string, string>): string {
  return ['display_name', 'email', 'department', 'employee_id', 'title']
    .filter(k => attrs[k])
    .map(k => `${k}=${attrs[k]}`)
    .join(', ')
}

onMounted(load)
</script>

<style scoped>
.ent-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  /* The card body itself has no padding (SettingsCard leaves it to the panel),
     so the inset lives here like TlsCertPanel / MeetingRelaySetting. */
  padding: var(--space-6) var(--space-7);
  font-size: var(--font-size-md);
}

.ent-panel__desc,
.ent-panel__hint {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  line-height: 1.5;
}

.ent-panel__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-5);
}

.ent-panel__row-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.ent-panel__label {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.ent-panel__value {
  color: var(--text-secondary);
  text-align: right;
  word-break: break-all;
}

.ent-panel__field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.ent-panel__input {
  width: 100%;
  box-sizing: border-box;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
}

.ent-panel__input--narrow {
  width: calc(120 * var(--dp));
}

.ent-panel__advanced summary {
  cursor: pointer;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  padding: var(--space-2) 0;
}

.ent-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(calc(180 * var(--dp)), 1fr));
  gap: var(--space-4);
  padding-top: var(--space-3);
}

.ent-panel__actions {
  display: flex;
  gap: var(--space-4);
}

.ent-btn {
  padding: var(--space-3) var(--space-6);
  border: none;
  border-radius: var(--radius-sm);
  background: var(--accent-color);
  color: #fff;
  font-size: var(--font-size-md);
  cursor: pointer;
}

.ent-btn--ghost {
  background: transparent;
  border: 1px solid var(--border-color);
  color: var(--text-primary);
}

.ent-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: default;
}

.ent-segmented {
  display: inline-flex;
  padding: 2px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  align-self: flex-start;
}

.ent-segmented button {
  padding: var(--space-2) var(--space-5);
  border: none;
  border-radius: calc(var(--radius-sm) - 1px);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}

.ent-segmented button.active {
  background: var(--bg-secondary);
  color: var(--text-primary);
  box-shadow: var(--shadow-sm);
}

.ent-switch {
  position: relative;
  flex-shrink: 0;
  width: calc(38 * var(--dp));
  height: calc(22 * var(--dp));
  cursor: pointer;
}

.ent-switch input {
  opacity: 0;
  width: 0;
  height: 0;
}

.ent-switch__track {
  position: absolute;
  inset: 0;
  border-radius: 999px;
  background: var(--border-color);
  transition: background var(--duration-base);
}

.ent-switch__track::after {
  content: '';
  position: absolute;
  top: 2px;
  left: 2px;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: 50%;
  background: #fff;
  transition: transform var(--duration-base);
}

.ent-switch input:checked + .ent-switch__track {
  background: var(--accent-color);
}

.ent-switch input:checked + .ent-switch__track::after {
  transform: translateX(calc(16 * var(--dp)));
}

.ent-msg {
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-sm);
  overflow-wrap: anywhere;
}

.ent-msg--ok {
  background: color-mix(in srgb, var(--color-green, #16a34a) 10%, transparent);
  color: var(--color-green, #16a34a);
}

.ent-msg--error {
  background: color-mix(in srgb, var(--color-red, #dc2626) 10%, transparent);
  color: var(--color-red, #dc2626);
}
</style>
