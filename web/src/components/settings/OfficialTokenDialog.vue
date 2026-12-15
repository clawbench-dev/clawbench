<template>
  <!-- A vendor-issued token: the credential the vendor hands out for its own
       service, stored as a provider so agents bind to it like any other. It has
       fields the generic form cannot express — which backend it belongs to, and
       for an own-service backend its edition and the address an enterprise
       edition lives at — so it gets its own editor instead of teaching the
       generic form about every backend.

       One shell, two views: the backend list (create only) and the form. The
       list is built from the server catalogue, so a backend that starts
       accepting tokens shows up without a client change. -->
  <BottomSheet :open="open" :title="title" auto @close="close">
    <template #header>
      <button
        v-if="canGoBack"
        type="button"
        class="ot-back"
        :aria-label="t('common.back')"
        :title="t('common.back')"
        @click.stop="view = 'pick'"
      >
        <ChevronLeft :size="16" />
      </button>
      <span class="bs-header-title">{{ title }}</span>
    </template>

    <div v-if="view === 'pick'" class="ot-body">
      <p class="ot-hint">{{ t('settings.items.providerOfficialPickHint') }}</p>
      <p v-if="officialBackends.length === 0" class="ot-hint">{{ t('settings.items.providerOfficialNoBackends') }}</p>
      <div v-else class="ot-pick-list">
        <button
          v-for="b in officialBackends"
          :key="b.id"
          type="button"
          class="ot-pick"
          :data-backend="b.id"
          @click="choose(b.id)"
        >
          <AgentIcon :backend="b.id" :name="b.name" size="lg" />
          <span class="ot-pick-name">{{ b.name }}</span>
          <ChevronRight :size="15" class="ot-pick-chev" />
        </button>
      </div>
    </div>

    <div v-else class="ot-body">
      <p class="ot-hint">{{ hint }}</p>

      <label class="ot-field">
        <span class="ot-label">{{ t('settings.items.providerName') }}</span>
        <input
          v-model="draft.name"
          class="ot-input"
          data-role="account-name"
          :placeholder="defaultName"
        />
      </label>

      <label v-if="deployments.length" class="ot-field">
        <span class="ot-label">{{ t('settings.items.codebuddyProtocolType') }}</span>
        <select v-model="draft.deployment" class="ot-input ot-select" data-role="account-deployment">
          <option v-for="d in deployments" :key="d.value" :value="d.value">{{ deploymentLabel(d.value, t) }}</option>
        </select>
        <span class="ot-hint">{{ t('settings.items.codebuddyDeploymentHint') }}</span>
      </label>

      <!-- Only the enterprise editions have an address of their own; the others
           use a fixed official host, so showing the box there would invite a
           value nothing reads. -->
      <label v-if="needsEndpoint" class="ot-field">
        <span class="ot-label">{{ t('settings.items.codebuddyDomain') }}</span>
        <input
          v-model="draft.baseUrl"
          class="ot-input"
          data-role="account-domain"
          inputmode="url"
          autocapitalize="off"
          spellcheck="false"
          :placeholder="t('settings.items.codebuddyDomainPlaceholder')"
        />
        <span class="ot-hint">{{ t('settings.items.codebuddyDomainHint') }}</span>
      </label>

      <div class="ot-field">
        <div class="ot-label-row">
          <span class="ot-label">{{ t('settings.items.providerKey') }}</span>
          <span v-if="provider" class="ot-key-state" :class="{ 'ot-key-state--ok': provider.hasKey }">
            {{ provider.hasKey ? t('settings.items.providerKeyStateSaved') : t('settings.items.providerKeyStateMissing') }}
          </span>
        </div>
        <div class="ot-key-field">
          <input
            v-model="draft.apiKey"
            :type="showKey ? 'text' : 'password'"
            class="ot-input"
            data-role="account-key"
            autocomplete="off"
            :placeholder="provider ? t('settings.items.codebuddyKeyKeep') : t('settings.items.providerKey')"
          />
          <button
            type="button"
            class="ot-key-toggle"
            :title="showKey ? t('settings.items.providerKeyHide') : t('settings.items.providerKeyReveal')"
            :aria-label="showKey ? t('settings.items.providerKeyHide') : t('settings.items.providerKeyReveal')"
            @click="showKey = !showKey"
          >
            <component :is="showKey ? EyeOff : Eye" :size="15" />
          </button>
        </div>
      </div>

      <p v-if="error" class="ot-error" data-role="account-error">{{ error }}</p>
    </div>

    <template #footer>
      <template v-if="view === 'form'">
        <!-- Manual repeat of the offer that follows a save: the user may have
             declined it, or agents may have been added since. Only an
             own-service row can be applied in bulk — see canApply. -->
        <button
          v-if="canApply"
          type="button"
          class="fbtn"
          data-action="account-apply"
          :disabled="saving"
          @click="applyToAgents"
        >
          {{ t('settings.items.accountApplyButton') }}
        </button>
        <span class="ot-spacer" />
        <button type="button" class="fbtn" data-action="account-cancel" @click="close">
          {{ t('settings.items.providerCancel') }}
        </button>
        <button
          type="button"
          class="fbtn fbtn-primary"
          data-action="account-save"
          :disabled="!canSave || saving"
          @click="save"
        >
          <Loader2 v-if="saving" :size="13" class="ot-spin" />
          {{ provider ? t('settings.items.providerSave') : t('settings.items.accountAdd') }}
        </button>
      </template>
      <template v-else>
        <span class="ot-spacer" />
        <button type="button" class="fbtn" data-action="account-cancel" @click="close">
          {{ t('settings.items.providerCancel') }}
        </button>
      </template>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronLeft, ChevronRight, Eye, EyeOff, Loader2 } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { apiPost, apiPut } from '@/utils/api'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { maybeRemindHelperModel } from '@/utils/helperModelReminderFlow'
import { appLog } from '@/utils/appLog'
import { deploymentLabel } from '@/utils/providerDeployments'
import type { BackendInfo } from '@/composables/useBackendCatalog'
import BottomSheet from '@/components/common/BottomSheet.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import type { ProviderRow } from './ProviderFormDialog.vue'

const props = defineProps<{
  open: boolean
  /** Row being edited; null creates a new token. */
  provider: ProviderRow | null
  /** Backend the edited row belongs to ('' for a native-protocol token, which
   *  stores no backend). Ignored when creating — the picker decides. */
  backend: string
  /** The server's backend catalogue: which backends accept a token, and the
   *  editions their own service offers. */
  backends: BackendInfo[]
  /** Names already in use, so a second token for the same backend does not
   *  start on a name the unique constraint will reject. */
  takenNames?: string[]
}>()

/** `saved` carries the row's id so the parent can offer to bind the backend's
 *  agents to it; `apply` asks for that same flow explicitly. */
const emit = defineEmits<{ close: []; saved: [id: number]; apply: [id: number]; navigate: [categoryId: string] }>()

const { t } = useI18n()
const { serverConfig } = useSettingsConfig()

/** Which of the two bodies is showing. `pick` is create-only: editing an
 *  existing row already knows its backend. */
const view = ref<'pick' | 'form'>('pick')
/** Backend chosen in the picker (create only). */
const chosen = ref('')

const officialBackends = computed(() => props.backends.filter((b) => b.official_token === true))

const chosenInfo = computed(() => props.backends.find((b) => b.id === chosen.value) ?? null)

/** Wire protocol the row is stored with. Editing keeps whatever the row has;
 *  creating asks the server (it owns the rule — an own-service backend stores a
 *  private-protocol row, the others keep their native API). */
const protocol = computed(() => props.provider?.protocol || chosenInfo.value?.official_token_protocol || '')

/** Backend id to store. The token names the vendor that issued it even when it
 *  keeps that vendor's native protocol — the server uses the owner to refuse
 *  binding it somewhere else, and the list uses it for the icon. `||` rather
 *  than `??`: a row that predates the owner field stores an empty backend and
 *  must adopt the one chosen in the picker. */
const backendId = computed(() => props.provider?.backend || chosen.value)

const deployments = computed(() => {
  const id = props.provider?.backend || chosen.value
  return props.backends.find((b) => b.id === id)?.provider_deployments ?? []
})

const defaultName = computed(() => {
  const info = chosenInfo.value ?? props.backends.find((b) => b.id === props.backend)
  if (!info) return ''
  const base = t('settings.items.agentModelSourceOfficial', { name: info.name })
  // A second token for the same backend is a normal case; numbering the default
  // beats letting the save fail on the unique name.
  const taken = new Set(props.takenNames ?? [])
  if (!taken.has(base)) return base
  for (let n = 2; n < 100; n += 1) {
    const candidate = `${base} ${n}`
    if (!taken.has(candidate)) return candidate
  }
  return base
})

const hint = computed(() => (deployments.value.length > 0
  ? t('settings.items.providerOfficialEnterpriseHint')
  : t('settings.items.providerOfficialFixedEndpointHint')))

/** A token row without an owner cannot be saved (the server refuses it), so
 *  opening one starts at the backend list to adopt one — whether it keeps the
 *  vendor's native protocol or the private one. A custom row without an owner
 *  opens normally: it was never a token. */
const needsBackendPick = computed(() => {
  if (props.provider === null) return true
  return isTokenRow(props.provider) && !props.provider.backend
})

function isTokenRow(p: ProviderRow): boolean {
  return p.kind === 'official' || p.protocol === 'private'
}

const canGoBack = computed(() => view.value === 'form' && needsBackendPick.value && officialBackends.value.length > 0)

const title = computed(() => {
  if (view.value === 'pick') return t('settings.items.providerOfficialPickTitle')
  return props.provider ? t('settings.items.providerOfficialEditTitle') : t('settings.items.providerOfficialAddTitle')
})

const draft = reactive({
  name: '',
  deployment: '',
  baseUrl: '',
  apiKey: '',
})

const saving = ref(false)
const showKey = ref(false)
const error = ref('')

const needsEndpoint = computed(() =>
  deployments.value.find((d) => d.value === draft.deployment)?.needs_endpoint === true,
)

const canSave = computed(() => {
  if (!draft.name.trim()) return false
  if (needsEndpoint.value && !/^https?:\/\/\S+$/i.test(draft.baseUrl.trim())) return false
  // A new account has no stored credential to fall back on.
  if (!props.provider && !draft.apiKey.trim()) return false
  return true
})

/** Bulk binding is found by backend AND skips the per-agent config-write
 *  consent, so it only exists for a saved own-service row: those inject the key
 *  into the environment, while a native-API token writes a config file and is
 *  bound from the agent page instead. */
const canApply = computed(() => props.provider !== null
  && props.provider.protocol === 'private'
  && (props.provider.backend ?? '') !== '')

/** Re-seed on every open: the dialog is reused for create and for each row.
 *  `immediate` covers a mount that starts open (the tests mount it that way). */
watch(
  () => props.open,
  (open) => {
    if (!open) return
    chosen.value = props.provider?.backend ?? ''
    // Creating always starts at the backend list — even when the catalogue is
    // empty, because the form cannot be filled without one.
    view.value = needsBackendPick.value ? 'pick' : 'form'
    error.value = ''
    seed()
  },
  { immediate: true },
)

function seed() {
  const p = props.provider
  draft.name = p?.name ?? defaultName.value
  draft.deployment = p?.deployment ?? ''
  draft.baseUrl = p?.baseUrl ?? ''
  // The stored key never travels to the list; an empty box means "keep it".
  draft.apiKey = ''
  showKey.value = false
}

function choose(backend: string) {
  chosen.value = backend
  // Adopting an existing row keeps what it already holds; only a new token
  // starts from the backend's default name.
  if (props.provider === null) {
    draft.name = defaultName.value
    draft.deployment = ''
    draft.baseUrl = ''
  }
  view.value = 'form'
}

function close() {
  emit('close')
}

function applyToAgents() {
  if (saving.value || !props.provider) return
  emit('apply', props.provider.id)
}

async function save() {
  if (!canSave.value || saving.value) return
  saving.value = true
  error.value = ''
  // The edition list comes from the backend catalogue, which is a separate
  // request. If it has not loaded (or failed), the form has no picker — keep
  // the row's stored edition and address instead of silently clearing them.
  const hasEditions = deployments.value.length > 0
  const deployment = hasEditions ? draft.deployment : (props.provider?.deployment ?? '')
  const baseUrl = hasEditions
    ? (needsEndpoint.value ? draft.baseUrl.trim() : '')
    : (props.provider?.baseUrl ?? '')
  const payload = {
    name: draft.name.trim(),
    protocol: protocol.value,
    kind: 'official',
    backend: backendId.value,
    deployment,
    baseUrl,
    // Empty means "keep the stored key" (the server ignores an empty one).
    apiKey: draft.apiKey,
  }
  try {
    const row = props.provider
      ? await apiPut<ProviderRow>(`/api/providers/${props.provider.id}`, payload)
      : await apiPost<ProviderRow>('/api/providers', payload)
    emit('saved', row.id)
    // 刚配好一个提供商（或改了它）：通用辅助模型还空着就提醒一次。
    // 「去配置」要把用户送到辅助模型那一页 —— 不能接成 emit('close')（那只
    // 关掉这个对话框，点完什么都不会发生）。
    maybeRemindHelperModel(serverConfig, t, () => emit('navigate', 'helperModel'))
  } catch (err) {
    // Keep the dialog open with the typed values so they can be corrected.
    error.value = err instanceof Error && err.message ? err.message : String(err)
    appLog.w('OfficialTokenDialog', 'save failed', error.value)
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
/* Metrics mirror ProviderFormDialog (.provider-form / .provider-field /
   .provider-input) so the two credential editors read as one family. */
.ot-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-5) var(--space-6) var(--space-6);
}
.ot-back {
  display: grid;
  place-items: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  flex-shrink: 0;
  border: none;
  border-radius: 50%;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
.ot-back:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
}
.ot-pick-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.ot-pick {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
}
.ot-pick:hover {
  border-color: color-mix(in srgb, var(--accent-color) 45%, var(--border-color));
}
.ot-pick-name {
  font-size: var(--font-size-md);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ot-pick-chev {
  margin-left: auto;
  flex-shrink: 0;
  color: var(--text-muted);
}
.ot-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}
.ot-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}
.ot-label {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.ot-input {
  box-sizing: border-box;
  width: 100%;
  height: calc(34 * var(--dp));
  padding: 0 var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-lg);
  font-family: inherit;
  min-width: 0;
}
.ot-input:focus {
  outline: none;
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring);
}
.ot-select {
  cursor: pointer;
}
.ot-key-field {
  position: relative;
  display: flex;
  align-items: center;
}
.ot-key-field > .ot-input {
  padding-right: calc(36 * var(--dp));
}
.ot-key-toggle {
  position: absolute;
  right: calc(4 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
}
.ot-key-toggle:hover {
  color: var(--text-primary);
}
.ot-key-state {
  font-size: var(--font-size-xs);
  color: var(--color-orange);
}
.ot-key-state--ok {
  color: var(--color-green);
}
.ot-hint {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-muted);
}
.ot-error {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--color-red);
}
.ot-spacer {
  flex: 1;
}
.ot-spin {
  animation: ot-spin 1s linear infinite;
}
@keyframes ot-spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
