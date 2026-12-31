<template>
  <!-- Global model-provider list. A provider is one endpoint + credential;
       agents reference it from their own settings page, so a key rotation is
       one edit here instead of one edit per agent. Creating and editing happen
       in the two dialogs — this page only ever shows what is configured. -->
  <div class="provider-setting">
    <!-- One list, two groups: a provider is either an endpoint you fill in
         yourself or a token the vendor issued. Those are the only two kinds, and
         they are the same two the agent's model-source picker offers — a third
         axis (which vendor it belongs to) used to be a tab per backend, which
         does not scale past the handful that ship today and made the same row
         appear both in the list and in a per-backend panel. -->
    <p class="provider-hint">{{ description || t('settings.items.providerDesc') }}</p>

    <section
      v-for="g in groups"
      :key="g.key"
      class="provider-group"
      :data-group="g.key"
    >
      <div class="provider-group-head">
        <h3 class="provider-group-title">{{ g.title }}</h3>
        <span class="provider-group-count">{{ g.items.length }}</span>
        <button
          type="button"
          class="provider-group-add"
          :data-action="g.addAction"
          :aria-label="g.addLabel"
          @click="g.key === 'custom' ? openCreate() : openOfficialCreate()"
        >
          <Plus :size="12" />
          {{ t('settings.items.providerGroupAdd') }}
        </button>
      </div>

      <div v-if="g.items.length === 0" class="provider-empty">{{ g.empty }}</div>

      <div v-else class="provider-list">
        <!-- The whole row opens the editor. The two things you do *to* a
             provider without opening it (test, delete) are compact icon buttons
             on the right; three full-width pills per card read as a toolbar and
             pushed the information they belong to out of view. -->
        <div
          v-for="p in g.items"
          :key="p.id"
          class="provider-row"
          :data-provider-id="p.id"
          data-action="provider-edit"
          @click="openEdit(p)"
        >
          <ProviderIcon tile :provider-id="iconIdFor(p)" :name="p.name" :size="34" />
          <div class="provider-row-body">
            <div class="provider-row-head">
              <!-- The name is the keyboard-reachable "open" affordance: the row
                   itself is a convenience tap target, but a focusable wrapper
                   around the two action buttons would be an interactive element
                   inside an interactive element. -->
              <button type="button" class="provider-name" @click.stop="openEdit(p)">{{ p.name }}</button>
              <span class="provider-key-badge" :class="p.hasKey ? 'provider-key-badge--ok' : 'provider-key-badge--missing'">
                {{ p.hasKey ? t('settings.items.providerKeySet') : t('settings.items.providerNoKey') }}
              </span>
            </div>
            <div class="provider-meta">{{ rowMeta(p) }}</div>
            <div
              v-if="testResults[p.id]"
              class="provider-test-result"
              :class="testResults[p.id].ok ? 'provider-test-result--ok' : 'provider-test-result--fail'"
            >
              <component :is="testResults[p.id].ok ? CheckCircle2 : AlertCircle" :size="13" />
              <span>{{ testResults[p.id].message }}</span>
            </div>
          </div>
          <div class="provider-row-actions">
            <button
              v-if="p.protocol !== 'private'"
              type="button"
              class="icon-btn"
              data-action="provider-test"
              :disabled="testingId !== null"
              :title="t('settings.items.providerTestHint')"
              :aria-label="t('settings.items.providerTest')"
              @click.stop="testProvider(p)"
            >
              <component :is="testingId === p.id ? Loader2 : PlugZap" :size="16" :class="{ 'provider-spin': testingId === p.id }" />
            </button>
            <button
              type="button"
              class="icon-btn icon-btn--danger"
              data-action="provider-remove"
              :title="t('settings.items.providerRemove')"
              :aria-label="t('settings.items.providerRemove')"
              @click.stop="removeProvider(p)"
            >
              <Trash2 :size="16" />
            </button>
          </div>
        </div>
      </div>
    </section>

    <!-- Catalogue state is bookkeeping, not a setting: it sits below the list
         so it stops competing with the providers themselves. -->
    <div class="provider-catalog">
      <span class="provider-catalog-text">
        {{ catalogFetchedAt
          ? t('settings.items.providerCatalogUpdated', { date: catalogDate, count: catalogCount })
          : t('settings.items.providerCatalogMissing') }}
        <span v-if="catalogStale" class="provider-catalog-stale">{{ t('settings.items.providerCatalogStale') }}</span>
      </span>
      <button
        type="button"
        class="icon-btn"
        :disabled="refreshingCatalog"
        :title="t('settings.items.providerCatalogRefresh')"
        :aria-label="t('settings.items.providerCatalogRefresh')"
        @click="refreshCatalog"
      >
        <component :is="refreshingCatalog ? Loader2 : RefreshCw" :size="13" :class="{ 'provider-spin': refreshingCatalog }" />
      </button>
    </div>

    <div v-if="error" class="provider-error">
      <AlertCircle :size="13" />
      <span>{{ error }}</span>
    </div>

    <ProviderFormDialog
      :open="formOpen"
      :provider="editingProvider"
      :presets="presets"
      :saving="saving"
      :error-message="formError"
      :just-created="justCreated"
      @close="closeForm"
      @submit="saveDraft"
    />

    <OfficialTokenDialog
      :open="officialOpen"
      :provider="officialProvider"
      :backend="officialBackend"
      :backends="backendCatalog"
      :taken-names="takenNames"
      @close="closeOfficial"
      @saved="onOfficialSaved"
      @apply="onOfficialApply"
      @navigate="(cid: string) => emit('navigate', cid)"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, CheckCircle2, Loader2, Plus, PlugZap, RefreshCw, Trash2 } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { apiDelete, apiGet, apiPatch, apiPost, apiPut } from '@/utils/api'
import { useDialog } from '@/composables/useDialog'
import { useAgents } from '@/composables/useAgents'
import { useBackendCatalog } from '@/composables/useBackendCatalog'
import { useToast } from '@/composables/useToast'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { maybeRemindHelperModel } from '@/utils/helperModelReminderFlow'
import ProviderIcon from '@/components/common/ProviderIcon.vue'
import ProviderFormDialog, { type ProviderFormValue, type ProviderRow } from './ProviderFormDialog.vue'
import OfficialTokenDialog from './OfficialTokenDialog.vue'
import type { PresetOption } from './ProviderPresetPicker.vue'
import { rememberProviderNames } from '@/utils/providerNames'
import { deploymentLabel } from '@/utils/providerDeployments'
import { appLog } from '@/utils/appLog'

defineProps<{ description?: string }>()
const emit = defineEmits<{ navigate: [categoryId: string] }>()

const { t } = useI18n()
const { serverConfig } = useSettingsConfig()
const { confirm } = useDialog()
const { agents, loadAgents } = useAgents()
const { backends: backendCatalog, load: loadBackendCatalog } = useBackendCatalog()
const toast = useToast()

const providers = ref<ProviderRow[]>([])
/** Existing names, so a second token for the same backend does not start on a
 *  name the unique constraint will reject. */
const takenNames = computed(() => providers.value.map((p) => p.name))
const presets = ref<PresetOption[]>([])
const saving = ref(false)
/** List-level failures (load / delete / catalogue). Form failures live in
 *  `formError` so the dialog can show them without closing. */
const error = ref('')
const formError = ref('')
const formOpen = ref(false)
const editingProvider = ref<ProviderRow | null>(null)
/** True for the dialog session that immediately followed a successful create,
 *  so the form can continue on its model view and say the provider exists. */
const justCreated = ref(false)
const testingId = ref<number | null>(null)
const testResults = ref<Record<number, { ok: boolean; message: string }>>({})

/** Official-token editor. `officialProvider` is the row being edited (null =
 *  creating); `officialBackend` tells the dialog whose editions to show. */
const officialOpen = ref(false)
const officialProvider = ref<ProviderRow | null>(null)
const officialBackend = ref('')

/** The two kinds of credential, in the words the agent's model-source picker
 *  uses. Anything not marked official is a custom endpoint (the column defaults
 *  to custom, so rows predating the split land here). */
const groups = computed(() => [
  {
    key: 'custom' as const,
    title: t('settings.items.agentModelSourceCustom'),
    items: providers.value.filter((p) => !isTokenRow(p)),
    empty: t('settings.items.providerEmptyCustom'),
    addAction: 'provider-add',
    addLabel: t('settings.items.providerAdd'),
  },
  {
    key: 'official' as const,
    title: t('settings.items.providerGroupOfficial'),
    items: providers.value.filter(isTokenRow),
    empty: t('settings.items.providerEmptyOfficial'),
    addAction: 'provider-official-add',
    addLabel: t('settings.items.providerGroupOfficialAdd'),
  },
])

/** A row is a vendor token when it says so, or when it is an own-service
 *  credential. `kind` only exists since the split: a private-protocol row
 *  created before it is still a token, and the generic form would drop the
 *  fields it cannot show (the server then refuses the save). */
function isTokenRow(p: ProviderRow): boolean {
  return p.kind === 'official' || p.protocol === 'private'
}

// Authoritative catalogue state (models.dev snapshot).
const catalogFetchedAt = ref('')
const catalogCount = ref(0)
const catalogStale = ref(true)
const refreshingCatalog = ref(false)
const catalogDate = computed(() => {
  if (!catalogFetchedAt.value) return ''
  const d = new Date(catalogFetchedAt.value)
  return Number.isNaN(d.getTime()) ? catalogFetchedAt.value : d.toLocaleDateString()
})

async function loadProviders() {
  try {
    const data = await apiGet<{ providers: ProviderRow[] }>('/api/providers')
    providers.value = data.providers ?? []
    // Publish the names for screens that only hold a provider id (the summary
    // model row), so it can show "provider · model" without its own request.
    rememberProviderNames(providers.value)
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('ProviderSetting', 'load providers failed', error.value)
  }
}

async function loadPresets() {
  try {
    const data = await apiGet<{ presets: PresetOption[] }>('/api/providers/presets')
    presets.value = data.presets ?? []
  } catch (err) {
    // Presets are a convenience; the manual form still works.
    appLog.w('ProviderSetting', 'load presets failed', err)
  }
}

/** A provider created by hand carries no `presetId`; its display name still
 *  names the brand, and `resolveProviderIconId` folds "Moonshot AI" onto the
 *  same family slug the catalogue uses. An official token names its backend
 *  instead — the name has "官方 Token" appended and would fall through to the
 *  initial letter on its own. */
function iconIdFor(p: ProviderRow): string {
  if (isTokenRow(p) && p.backend) return p.backend
  return p.presetId || p.name
}

/** One muted line under the name: where it points and who depends on it. The
 *  protocol and auth mode live in the editor — they are what you change when
 *  something is wrong, not what you scan the list for. */
function rowMeta(p: ProviderRow): string {
  const parts: string[] = []
  if (isTokenRow(p)) {
    // An own-service edition names the service; a token that rides the vendor's
    // own API has no address of its own, so it says where it points instead of
    // "no endpoint".
    parts.push(p.deployment
      ? deploymentLabel(p.deployment, t)
      : (p.baseUrl || t('settings.items.providerOfficialEndpoint')))
  } else {
    parts.push(p.baseUrl || t('settings.items.providerNoBaseUrl'))
  }
  parts.push(p.agentCount > 0
    ? t('settings.items.providerUsedBy', { count: p.agentCount })
    : t('settings.items.providerUnused'))
  if (!isTokenRow(p)) {
    const count = p.models?.length ?? 0
    parts.push(count > 0
      ? t('settings.items.providerModelCount', { count })
      : t('settings.items.providerNoModels'))
  }
  return parts.join(' · ')
}

function openCreate() {
  editingProvider.value = null
  justCreated.value = false
  formError.value = ''
  formOpen.value = true
}

function openOfficialCreate() {
  officialProvider.value = null
  officialBackend.value = ''
  officialOpen.value = true
}

/** An official token carries fields the generic form does not know about, and
 *  its save would clear them; a private-protocol row is always one. */
function openEdit(p: ProviderRow) {
  if (isTokenRow(p)) {
    officialProvider.value = p
    officialBackend.value = p.backend ?? ''
    officialOpen.value = true
    return
  }
  editingProvider.value = p
  justCreated.value = false
  formError.value = ''
  formOpen.value = true
}

function closeOfficial() {
  officialOpen.value = false
  officialProvider.value = null
  officialBackend.value = ''
}

/** Refresh the list, then offer to point the backend's agents at the token. */
async function onOfficialSaved(id: number) {
  closeOfficial()
  await loadProviders()
  await offerApplyToAgents(id)
}

/** The dialog's own "apply" button: same flow, but the user explicitly asked
 *  for it, so "nothing to do" must say so instead of staying silent. */
function onOfficialApply(id: number) {
  void offerApplyToAgents(id, { interactive: true })
}

/**
 * After an own-service token is saved, every agent of that backend is very
 * likely meant to run on it — that token is usually why the user came to this
 * page at all. Ask once, then bind them all, instead of making the user repeat
 * the same provider pick in each agent's settings page.
 *
 * Only agents not already on this provider are counted, so re-saving a token
 * that everything already uses stays silent. The binding is refused per agent
 * with a reason (ownership, protocol, consent); those reasons are surfaced
 * rather than collapsed into one "save failed".
 */
async function offerApplyToAgents(providerId: number, opts: { interactive?: boolean } = {}) {
  const provider = providers.value.find((p) => p.id === providerId)
  if (!provider || provider.protocol !== 'private') return
  if (!provider.backend) {
    // Bulk binding is found by backend, so a row without one has nothing to act
    // on; the editor asks for the backend first, and the user is standing there.
    if (opts.interactive) {
      toast.show(t('settings.items.accountApplyNoBackend'), { icon: 'info', type: 'info' })
    }
    return
  }
  const backendName = backendCatalog.value.find((b) => b.id === provider.backend)?.name ?? provider.backend
  // A keyless row can still be saved (the form only requires a key when
  // creating), but binding agents to it makes every turn fail with "provider
  // has no API key" — so it gets no offer.
  if (!provider.hasKey) {
    if (opts.interactive) {
      toast.show(t('settings.items.accountApplyNoKey'), { icon: 'warning', type: 'error' })
    }
    return
  }

  await loadAgents()
  const targets = agents.value.filter((a) => a.backend === provider.backend && a.providerId !== providerId)
  if (targets.length === 0) {
    if (opts.interactive) {
      toast.show(t('settings.items.accountApplyNone', { backend: backendName }), { icon: 'info', type: 'info' })
    }
    return
  }

  const ok = await confirm(
    t('settings.items.accountApplyMessage', { count: targets.length, backend: backendName, provider: provider.name }),
    {
      title: t('settings.items.accountApplyTitle'),
      confirmText: t('settings.items.accountApplyConfirm'),
      cancelText: t('settings.items.accountApplyCancel'),
    },
  )
  if (!ok) return

  const failures: string[] = []
  for (const agent of targets) {
    try {
      await apiPatch('/api/agents', { id: agent.id, provider_id: providerId })
    } catch (err) {
      const reason = err instanceof Error && err.message ? err.message : String(err)
      failures.push(`${agent.name}: ${reason}`)
    }
  }

  // The provider's "used by N agents" line and every agent picker read from
  // these two lists; both are now stale.
  await Promise.all([loadAgents(true), loadProviders()])

  if (failures.length > 0) {
    // The list-level error banner sits below the list, possibly off-screen on a
    // phone — the toast is the reliable place for this one.
    toast.show(t('settings.items.accountApplyFailed', { count: failures.length, reason: failures[0] }), {
      icon: 'warning',
      type: 'error',
      duration: 5000,
    })
    return
  }
  toast.show(t('settings.items.accountApplyDone', { count: targets.length, provider: provider.name }), { icon: 'success' })
}

function closeForm() {
  formOpen.value = false
  justCreated.value = false
  formError.value = ''
}

async function saveDraft(value: ProviderFormValue) {
  if (saving.value) return
  saving.value = true
  formError.value = ''
  try {
    if (editingProvider.value === null) {
      // The create response IS the new row: the dialog turns into its editor
      // and continues on the model view, so "create then pick models" is one
      // uninterrupted flow instead of create → close → find it → edit → models.
      const created = await apiPost<ProviderRow>('/api/providers', {
        name: value.name,
        protocol: value.protocol,
        baseUrl: value.baseUrl,
        apiKey: value.apiKey,
        authMode: value.authMode,
        wireApi: value.wireApi,
        presetId: value.presetId,
      })
      editingProvider.value = created
      justCreated.value = true
      await loadProviders()
      // 刚加完一个服务商：如果通用辅助模型還空着，提醒一次（说清它是什么、
      // 影响哪些功能、每个场景都能单独配）。
      maybeRemindHelperModel(serverConfig, t, () => emit('navigate', 'helperModel'))
      return
    }
    await apiPut(`/api/providers/${editingProvider.value.id}`, {
      name: value.name,
      protocol: value.protocol,
      baseUrl: value.baseUrl,
      authMode: value.authMode,
      wireApi: value.wireApi,
      apiKey: value.apiKey,
      clearApiKey: value.clearApiKey,
      models: value.models,
      defaultModel: value.defaultModel,
      contextWindows: value.contextWindows,
      visionOverrides: value.visionOverrides,
    })
    // The verdict belonged to the configuration that was just replaced; a green
    // "connection OK" left over an edited endpoint is worse than no verdict.
    delete testResults.value[editingProvider.value.id]
    closeForm()
    await loadProviders()
    // 改完服务商同理：此时用户正在这页配置"我有模型了"，是最自然的提醒时机。
    maybeRemindHelperModel(serverConfig, t, () => emit('navigate', 'helperModel'))
  } catch (err) {
    // Keep the dialog open with the typed values so the user can correct them.
    formError.value = providerSaveErrorText(err, value)
    appLog.w('ProviderSetting', 'save provider failed', formError.value)
  } finally {
    saving.value = false
  }
}

/**
 * The server localizes `error` itself, so it is usable as-is — except for the
 * one rejection this form can explain better: an auth mode the protocol cannot
 * express (`ProviderInvalid` + `detail.field === 'authMode'`). Its raw reason
 * names internal identifiers; the form already knows both values, so it can say
 * what to change instead.
 */
function providerSaveErrorText(err: unknown, value: ProviderFormValue): string {
  const typed = err as { msgKey?: string; detail?: { field?: string } } | null
  if (typed?.msgKey === 'ProviderInvalid' && typed.detail?.field === 'authMode') {
    return t('settings.items.providerAuthUnsupported', {
      mode: value.authMode,
      protocol: value.protocol,
    })
  }
  return err instanceof Error && err.message ? err.message : String(err)
}

async function removeProvider(p: ProviderRow) {
  // A referenced provider is deletable, not blocked: the confirmation names the
  // agents that will lose their binding, so the user decides once instead of
  // being sent to each agent's page to unbind by hand.
  const bound = p.agentCount > 0
  const names = p.agents ?? []
  const message = !bound
    ? t('settings.items.providerDeleteConfirm', { name: p.name })
    : names.length > 0
      ? t('settings.items.providerDeleteConfirmDetach', {
          name: p.name,
          count: p.agentCount,
          agents: names.join('\n'),
        })
      : t('settings.items.providerDeleteConfirmDetachUnnamed', { name: p.name, count: p.agentCount })
  const ok = await confirm(message, { dangerous: true })
  if (!ok) return
  error.value = ''
  try {
    await apiDelete(`/api/providers/${p.id}${bound ? '?detachAgents=1' : ''}`)
    if (editingProvider.value?.id === p.id) closeForm()
    if (officialProvider.value?.id === p.id) closeOfficial()
    delete testResults.value[p.id]
    // A detach cleared provider_id on the bound agents; every agent picker and
    // the "used by N agents" line read these two lists.
    if (bound) await loadAgents(true)
    await loadProviders()
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
  }
}

async function testProvider(p: ProviderRow) {
  if (testingId.value !== null) return
  testingId.value = p.id
  delete testResults.value[p.id]
  try {
    const result = await apiPost<{ ok: boolean; status?: number; models?: string[]; error?: string }>(
      '/api/providers/test',
      { id: p.id },
    )
    const message = result.ok
      ? t('settings.items.providerTestOk', { count: result.models?.length ?? 0 })
      : clipError(result.error || t('settings.items.providerTestFailed'))
    testResults.value = { ...testResults.value, [p.id]: { ok: result.ok, message } }
  } catch (err) {
    testResults.value = {
      ...testResults.value,
      [p.id]: { ok: false, message: clipError(err instanceof Error ? err.message : String(err)) },
    }
  } finally {
    testingId.value = null
  }
}

/** The /models probe relays the upstream body verbatim (an HTML error page can
 *  be a megabyte), and this card renders it inline — so clip before display. */
function clipError(text: string): string {
  const s = text.trim()
  return s.length > 300 ? s.slice(0, 300) + '…' : s
}

async function loadCatalog() {
  try {
    const data = await apiGet<{ fetchedAt?: string; providers?: unknown[]; stale?: boolean }>('/api/catalog')
    catalogFetchedAt.value = data.fetchedAt ?? ''
    catalogCount.value = data.providers?.length ?? 0
    catalogStale.value = data.stale ?? true
  } catch (err) {
    appLog.w('ProviderSetting', 'load catalog status failed', err)
  }
}

async function refreshCatalog() {
  if (refreshingCatalog.value) return
  refreshingCatalog.value = true
  error.value = ''
  try {
    await apiPost('/api/catalog', {})
    await loadCatalog()
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
  } finally {
    refreshingCatalog.value = false
  }
}

onMounted(() => {
  void loadProviders()
  void loadPresets()
  void loadCatalog()
  void loadBackendCatalog()
})
</script>

<style scoped>
/* Geometry and type tokens mirror MCPSetting: both are "list" cards rendered
 * inside the same settings card, so they must share the 16px inset, the row
 * chrome and the control height. Using the wrong token names here
 * (--text-sm / --border-primary) silently falls back to inherited values —
 * that is exactly how this page drifted out of alignment before. */
.provider-setting {
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
}
.provider-hint {
  margin: 0;
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.provider-group {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.provider-group-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding-bottom: var(--space-2);
  border-bottom: 1px solid var(--border-color);
}
.provider-group-title {
  margin: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.provider-group-count {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  background: var(--bg-tertiary);
  border-radius: var(--radius-full);
  padding: 0 var(--space-3);
  line-height: calc(16 * var(--dp));
}
/* A text action, not a second primary button: adding is the only thing to do
   in an empty group, and two filled buttons per screen competed with the rows. */
.provider-group-add {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-1) var(--space-2);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.provider-group-add:hover {
  background: var(--bg-hover);
}
.provider-empty {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  padding: var(--space-5);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-md);
}
.provider-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
/* A row is a surface you can tap, not a card with a toolbar under it. */
.provider-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  cursor: pointer;
  min-width: 0;
  transition: border-color var(--duration-base), background var(--duration-base);
}
.provider-row:hover,
.provider-row:focus-visible {
  border-color: color-mix(in srgb, var(--accent-color) 45%, var(--border-color));
  outline: none;
}
.provider-row-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  flex: 1;
  min-width: 0;
}
.provider-row-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
  min-width: 0;
}
.provider-name {
  border: none;
  background: transparent;
  padding: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  cursor: pointer;
  text-align: left;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.provider-name:hover {
  text-decoration: underline;
}
/* Key state is a colored dot + word rather than another bordered chip: the row
   already had four boxes competing with the name. */
.provider-key-badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  white-space: nowrap;
}
.provider-key-badge::before {
  content: '';
  width: calc(5 * var(--dp));
  height: calc(5 * var(--dp));
  border-radius: var(--radius-full);
  background: currentColor;
  flex-shrink: 0;
}
.provider-key-badge--ok {
  color: var(--color-green);
}
.provider-key-badge--missing {
  color: var(--color-orange);
}
.provider-meta {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  overflow-wrap: anywhere;
}
/* Icon actions sit in their own column so the row body keeps its full width. */
.provider-row-actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
}
.provider-catalog {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding-top: var(--space-4);
  border-top: 1px solid var(--border-color);
  font-size: var(--font-size-xs);
  color: var(--text-hint);
  line-height: var(--line-height-normal);
}
.provider-catalog-text {
  min-width: 0;
  overflow-wrap: anywhere;
}
.provider-catalog-stale {
  color: var(--color-orange);
}
.provider-error,
.provider-test-result {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  overflow-wrap: anywhere;
}
.provider-error,
.provider-test-result--fail {
  color: var(--color-red);
}
.provider-test-result--ok {
  color: var(--color-green);
}
.provider-spin {
  animation: provider-spin 1s linear infinite;
}
@keyframes provider-spin {
  to {
    transform: rotate(360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .provider-spin {
    animation-duration: 3s;
  }
}
</style>
