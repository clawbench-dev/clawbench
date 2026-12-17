<template>
  <!-- Shared summary-model picker. The model is always one a configured
       provider actually serves, so the row reads "provider · model" and the
       sheet lists provider → models instead of asking for an endpoint again. -->
  <BottomSheet :open="open" auto @close="close">
    <template #header>
      <Sparkles :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ sceneLabel ? `${sceneLabel} · ${t('settings.items.helperModelPickScene')}` : t('settings.items.summaryModelTitle') }}</span>
    </template>

    <div class="summary-picker">
      <div class="summary-search">
        <SearchInput v-model="query" :placeholder="t('settings.items.summaryModelSearch')" />
      </div>

      <div v-if="loading" class="summary-empty">{{ t('settings.items.providerModelsLoading') }}</div>
      <div v-else-if="baseGroups.length === 0" class="summary-empty">
        {{ providers.length === 0
          ? t('settings.items.summaryModelNoProviders')
          : t('settings.items.summaryModelNoCompatibleProviders') }}
      </div>
      <div v-else-if="groups.length === 0" class="summary-empty">
        {{ t('settings.items.providerModelsNoMatch') }}
      </div>

      <div v-else class="summary-list">
        <!-- 场景专用：清掉这个场景自己的配置，回到跟随通用辅助模型。-->
        <button
          v-if="scene"
          type="button"
          class="summary-row summary-row--follow"
          :class="{ 'summary-row--active': !currentProviderId }"
          data-action="follow-general"
          @click="followGeneral"
        >
          <span class="summary-row-model">{{ t('settings.items.helperModelFollowGeneral') }}</span>
          <Check v-if="!currentProviderId" :size="16" class="summary-row-check" />
        </button>
        <!-- 通用辅助模型：清空（所有没单独配的场景一起回到「未配置」）。 -->
        <button
          v-else
          type="button"
          class="summary-row summary-row--follow"
          :class="{ 'summary-row--active': !currentProviderId }"
          data-action="clear-general"
          @click="clearGeneral"
        >
          <span class="summary-row-model">{{ t('settings.items.helperModelClearGeneral') }}</span>
          <Check v-if="!currentProviderId" :size="16" class="summary-row-check" />
        </button>
        <div
          v-for="group in groups"
          :key="group.provider.id"
          class="summary-group"
          :class="{ 'summary-group--disabled': group.noEndpoint }"
        >
          <div class="summary-group-head">
            <ProviderIcon :provider-id="group.provider.presetId || String(group.provider.id)" :name="group.provider.name" :size="18" />
            <span class="summary-group-name">{{ group.provider.name }}</span>
          </div>
          <!-- A provider without a base_url only injects credentials into an
               agent's environment: it has nowhere to send a completion
               request, so the server rejects binding it (and the summary
               features would stay silently off). -->
          <div v-if="group.noEndpoint" class="summary-group-hint">
            {{ t('settings.items.summaryModelProviderNoEndpoint') }}
          </div>
          <template v-else>
            <div v-if="group.resolving" class="summary-group-hint">
              {{ t('settings.items.providerModelsLoading') }}
            </div>
            <button
              v-for="model in group.models"
              :key="model"
              type="button"
              class="summary-row"
              :class="{ 'summary-row--active': isCurrent(group.provider.id, model) }"
              @click="choose(group.provider.id, model)"
            >
              <span class="summary-row-model">{{ model }}</span>
              <Check v-if="isCurrent(group.provider.id, model)" :size="16" class="summary-row-check" />
            </button>

            <!-- A provider without a curated list accepts any model id, so typing
                 one is the only way to pick a model its endpoint does not
                 publish (many Anthropic-compatible gateways have no /models). -->
            <template v-if="!group.curated">
              <div v-if="!group.resolving" class="summary-group-hint">
                {{ group.error
                  ? t('settings.items.summaryModelProbeFailed', { reason: group.error })
                  : t('settings.items.summaryModelManualHint') }}
              </div>
              <div class="summary-manual">
                <input
                  v-model="manualDraft[group.provider.id]"
                  class="summary-manual-input"
                  type="text"
                  autocomplete="off"
                  :placeholder="t('settings.items.providerModelsCustom')"
                  @keydown.enter.prevent="useManual(group.provider.id)"
                />
                <button
                  type="button"
                  class="summary-manual-use"
                  :disabled="!manualText(group.provider.id)"
                  @click="useManual(group.provider.id)"
                >
                  {{ t('settings.items.summaryModelUse') }}
                </button>
              </div>
            </template>
          </template>
        </div>
      </div>
    </div>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Sparkles } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import ProviderIcon from '@/components/common/ProviderIcon.vue'
import { apiGet } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { rememberProviderNames } from '@/utils/providerNames'

const props = defineProps<{
  open: boolean
  /** null = 通用辅助模型；字符串 = 某个场景的 id（helper_model.tasks.<id>）。*/
  scene?: string | null
  /** 场景的中文名，显示在标题里（"会议纪要 · 用哪个模型"）。*/
  sceneLabel?: string
}>()
const emit = defineEmits<{
  'update:open': [value: boolean]
  /** 选好了：providerId 为 null 表示「跟随通用辅助模型」。*/
  picked: [payload: { providerId: number | null; model: string }]
}>()

interface ProviderRow {
  id: number
  name: string
  protocol: string
  presetId?: string
  /** Endpoint the provider calls. Empty = key-only provider (no endpoint), which
   *  can never back the summary — see docs/spec/features/model-providers.md. */
  baseUrl?: string
  models?: string[]
}

const { t } = useI18n()
const { serverConfig } = useSettingsConfig()
const toast = useToast()

const query = ref('')
const loading = ref(false)
const providers = ref<ProviderRow[]>([])
/** Models resolved for a provider that curates none, via the same
 *  live-probe → catalog resolution the provider editor uses. */
const resolvedModels = ref<Record<number, string[]>>({})
const resolvingIds = ref<number[]>([])
const probeErrors = ref<Record<number, string>>({})
const manualDraft = reactive<Record<number, string>>({})

/**
 * Successful probe results, cached for as long as this sheet is alive.
 *
 * Every uncatalogued provider costs one real outbound request (the endpoint
 * tries `/models` and `/v1/models` with a 10s budget each), and the sheet is
 * reopened often — without the cache a user with eight such providers fires
 * 8–16 upstream calls per open and gets 429s from any gateway with a rate
 * limit. Failures are deliberately NOT cached so a transient error retries.
 *
 * Component-scoped rather than module-scoped: the list must not outlive the
 * page it was probed from (a provider edited in another category would keep
 * serving its old list).
 */
const PROBE_CACHE_TTL_MS = 5 * 60 * 1000
const probeCache = new Map<number, { at: number; models: string[] }>()

/** Probes run three at a time for the same reason. */
const PROBE_CONCURRENCY = 3

/** Bumped on every load; a probe from a previous open must not write into the
 *  current one (it would overwrite the list and clear the spinner early). */
let loadGeneration = 0

/** 当前场景自己的配置（scene 为 null 时就是通用辅助模型那一条）。*/
function sceneConfig(): { provider_id?: number; model?: string } | undefined {
  const cfg = serverConfig.value.helper_model as
    | { provider_id?: number; model?: string; tasks?: Record<string, { provider_id?: number; model?: string }> }
    | undefined
  if (!cfg) return undefined
  if (props.scene) return cfg.tasks?.[props.scene]
  return cfg
}

const currentProviderId = computed<number | null>(() => {
  const raw = sceneConfig()?.provider_id
  return typeof raw === 'number' && raw > 0 ? raw : null
})
const currentModel = computed<string>(() => {
  const raw = sceneConfig()?.model
  return typeof raw === 'string' ? raw : ''
})

watch(
  () => props.open,
  (open) => {
    if (!open) return
    query.value = ''
    void load()
  },
  { immediate: true },
)

async function load() {
  const generation = ++loadGeneration
  loading.value = true
  resolvedModels.value = {}
  probeErrors.value = {}
  resolvingIds.value = []
  for (const key of Object.keys(manualDraft)) delete manualDraft[Number(key)]
  try {
    const data = await apiGet<{ providers: ProviderRow[] }>('/api/providers')
    if (generation !== loadGeneration) return
    providers.value = data.providers ?? []
    rememberProviderNames(providers.value)
  } catch (err) {
    if (generation !== loadGeneration) return
    appLog.w('HelperModelPicker', 'load providers failed', err)
    providers.value = []
  } finally {
    if (generation === loadGeneration) loading.value = false
  }
  // The sheet is already usable at this point: curated lists render
  // immediately and each uncatalogued provider fills in when its probe lands.
  void resolveUncatalogued(generation)
}

function isEligible(p: ProviderRow): boolean {
  return p.protocol === 'anthropic' || p.protocol === 'openai'
}

/** A provider with no base_url has no endpoint to summarize against. It stays
 *  visible (so the user can see why it is not offered) but is not selectable. */
function hasEndpoint(p: ProviderRow): boolean {
  return (p.baseUrl ?? '').trim() !== ''
}

/** Resolve every uncatalogued provider with at most PROBE_CONCURRENCY probes
 *  in flight. A shared cursor is safe here: JavaScript runs one worker at a
 *  time between awaits, so no two workers claim the same index. */
async function resolveUncatalogued(generation: number) {
  const pending = providers.value.filter(
    (p) => isEligible(p) && hasEndpoint(p) && (p.models?.length ?? 0) === 0,
  )
  if (pending.length === 0) return
  let cursor = 0
  const worker = async () => {
    while (cursor < pending.length && generation === loadGeneration) {
      await resolveOne(pending[cursor++], generation)
    }
  }
  const workers = Math.min(PROBE_CONCURRENCY, pending.length)
  await Promise.all(Array.from({ length: workers }, worker))
}

async function resolveOne(p: ProviderRow, generation: number) {
  const cached = probeCache.get(p.id)
  if (cached && Date.now() - cached.at < PROBE_CACHE_TTL_MS) {
    resolvedModels.value = { ...resolvedModels.value, [p.id]: cached.models }
    return
  }
  resolvingIds.value = [...resolvingIds.value, p.id]
  try {
    const data = await apiGet<{ models?: string[]; error?: string }>(
      `/api/providers/${p.id}/models`,
    )
    if (generation !== loadGeneration) return
    const models = data.models ?? []
    if (!data.error) probeCache.set(p.id, { at: Date.now(), models })
    resolvedModels.value = { ...resolvedModels.value, [p.id]: models }
    if (data.error) probeErrors.value = { ...probeErrors.value, [p.id]: clipError(data.error) }
  } catch (err) {
    if (generation !== loadGeneration) return
    appLog.w('HelperModelPicker', 'resolve provider models failed', err)
    probeErrors.value = {
      ...probeErrors.value,
      [p.id]: clipError(err instanceof Error ? err.message : String(err)),
    }
  } finally {
    if (generation === loadGeneration) {
      resolvingIds.value = resolvingIds.value.filter((id) => id !== p.id)
    }
  }
}

/** The endpoint relays the upstream body verbatim (an HTML error page can be a
 *  megabyte) and this hint renders it inline — clip before display. */
function clipError(text: string): string {
  const s = text.trim()
  return s.length > 300 ? s.slice(0, 300) + '…' : s
}

/** Every provider that can back the summary, with the models it offers. A
 *  provider that curates a list is authoritative (the server rejects models
 *  outside it); otherwise the resolved list is a suggestion and typing a model
 *  id stays possible. */
const baseGroups = computed(() => {
  return providers.value.filter(isEligible).map((p) => {
    const curated = p.models ?? []
    let models = curated.length > 0 ? curated : (resolvedModels.value[p.id] ?? [])
    // The saved choice stays visible even when the endpoint no longer lists it,
    // so the current selection is never invisible in the sheet.
    if (currentProviderId.value === p.id && currentModel.value && !models.includes(currentModel.value)) {
      models = [...models, currentModel.value]
    }
    return {
      provider: p,
      curated: curated.length > 0,
      noEndpoint: !hasEndpoint(p),
      resolving: resolvingIds.value.includes(p.id),
      error: probeErrors.value[p.id] ?? '',
      models,
    }
  })
})

const groups = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return baseGroups.value
  return baseGroups.value
    .map((g) => {
      if (g.provider.name.toLowerCase().includes(q)) return g
      return { ...g, models: g.models.filter((m) => m.toLowerCase().includes(q)) }
    })
    // A group with nothing left to show is noise — except an uncatalogued one,
    // whose manual input is still a valid answer to any query.
    .filter((g) => g.models.length > 0 || (!g.curated && g.provider.name.toLowerCase().includes(q)))
})

function isCurrent(providerId: number, model: string): boolean {
  return currentProviderId.value === providerId && currentModel.value === model
}

function manualText(providerId: number): string {
  return (manualDraft[providerId] ?? '').trim()
}

function useManual(providerId: number) {
  const model = manualText(providerId)
  if (!model) return
  void choose(providerId, model)
}

async function choose(providerId: number, model: string) {
  // Defensive: the group is rendered disabled, but a stale click must not
  // produce a request the server will reject anyway.
  const provider = providers.value.find((p) => p.id === providerId)
  if (!provider || !hasEndpoint(provider)) return
  try {
    // The caller owns the PATCH: the general model and a scene's model are
    // written to different config paths (helper_model vs
    // helper_model.tasks.<id>), so the picker reports the choice and lets
    // HelperModelSetting./SettingsCategory write it.
    emit('picked', { providerId, model })
    close()
  } catch (err) {
    appLog.w('HelperModelPicker', 'save summary model failed', err)
    toast.show(err instanceof Error ? err.message : String(err), { type: 'error', icon: 'error' })
  }
}

/** 场景回到「跟随通用辅助模型」：providerId 传 null，由调用方清掉这个场景的配置。*/
function followGeneral() {
  emit('picked', { providerId: null, model: '' })
  close()
}

/** 通用辅助模型清空：providerId 传 null，由调用方写 provider_id: null。*/
function clearGeneral() {
  emit('picked', { providerId: null, model: '' })
  close()
}

function close() {
  emit('update:open', false)
}
</script>

<style scoped>
.summary-picker {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-height: 0;
  /* Clear the header's 1px shadow rule; matches ProviderModelsPicker. */
  padding-top: var(--space-4);
}
/* Gutter only: the field is the shared SearchInput pill. */
.summary-search {
  margin: 0 var(--space-6);
}
.summary-list {
  display: flex;
  flex-direction: column;
  max-height: 55vh;
  overflow-y: auto;
}
.summary-group + .summary-group {
  border-top: 1px solid var(--border-color);
  margin-top: var(--space-2);
  padding-top: var(--space-2);
}
/* Shown but not selectable: the group explains why it cannot back the summary. */
.summary-group--disabled .summary-group-head {
  opacity: 0.6;
}
.summary-group-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-6) var(--space-2);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.summary-group-name {
  font-weight: var(--font-weight-medium);
}
.summary-group-hint {
  padding: 0 var(--space-6) var(--space-2);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.summary-manual {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin: 0 var(--space-6) var(--space-3);
}
.summary-manual-input {
  flex: 1;
  min-width: 0;
  height: calc(24 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  outline: none;
}
.summary-manual-use {
  flex-shrink: 0;
  height: calc(24 * var(--dp));
  padding: 0 var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.summary-manual-use:disabled {
  opacity: 0.5;
  cursor: default;
}
.summary-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-3) var(--space-7);
  border: none;
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
}
/* Inside a --bg-secondary card, so the hover must move past the card step. */
.summary-row:hover {
  background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
}
.summary-row--active {
  background: color-mix(in srgb, var(--accent-color) 8%, transparent);
}
.summary-row-model {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.summary-row-check {
  color: var(--accent-color);
  flex-shrink: 0;
}
.summary-empty {
  padding: var(--space-6);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
</style>
