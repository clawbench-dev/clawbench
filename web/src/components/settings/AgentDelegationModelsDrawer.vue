<template>
  <!-- Delegation models: models a sub-task may run on, each with the user's
       condition for using it. The main model reads the condition and picks one
       for the task tool's `model` argument.

       The model picker is a sheet of the same shape the session model drawer
       uses: shared ModelRow rows (provider icon + name over id + price tag),
       provider headings, a search box, and a check on the current pick. An
       entry with a model but no condition (or the reverse) stays on the row so
       the text is not lost, but it is NOT offered to the model and says so. -->
  <BottomSheet
    :open="open"
    :title="t('settings.items.agentDelegationModels')"
    auto
    @close="emit('close')"
  >
    <div class="delegation-drawer">
      <div class="delegation-drawer__top">
        <p class="delegation-drawer__desc">{{ t('settings.items.agentDelegationModelsDesc') }}</p>
        <p class="delegation-drawer__hint">{{ t('settings.items.agentDelegationModelsHint') }}</p>
      </div>

      <div v-if="draft.length === 0" class="delegation-drawer__empty">
        {{ t('settings.items.agentDelegationModelsEmpty') }}
      </div>

      <div v-for="(entry, idx) in draft" :key="idx" class="delegation-entry" :data-entry="idx">
        <div class="delegation-entry__head">
          <button
            type="button"
            class="delegation-entry__model"
            :class="{ 'is-empty': !entry.model }"
            :disabled="saving"
            :data-action="'delegation-model-pick'"
            :aria-label="t('settings.items.agentDelegationModelPick')"
            @click="openPicker(idx)"
          >
            <template v-if="entry.model && modelById(entry.model)">
              <ModelRow
                :name="modelById(entry.model)!.name"
                :model-id="bareModelId(entry.model)"
                :price="modelById(entry.model)!.price"
                :credits="modelById(entry.model)!.credits"
                :icon-size="16"
              />
            </template>
            <template v-else-if="entry.model">
              <ModelRow :name="bareModelId(entry.model)" :icon-size="16" />
            </template>
            <span v-else class="delegation-entry__placeholder">
              {{ t('settings.items.agentDelegationModelPick') }}
            </span>
            <ChevronRight :size="14" class="delegation-entry__chevron" />
          </button>
          <button
            type="button"
            class="link-btn delegation-entry__remove"
            :disabled="saving"
            :aria-label="t('settings.items.agentDelegationModelRemove')"
            @click="removeEntry(idx)"
          >{{ t('settings.items.agentDelegationModelRemove') }}</button>
        </div>
        <div class="delegation-entry__test-row">
          <button
            type="button"
            class="link-btn"
            :disabled="saving || testingIdx === idx || !entry.model"
            :data-action="'delegation-model-test'"
            @click="testEntry(idx)"
          >
            <Loader2 v-if="testingIdx === idx" :size="13" class="delegation-entry__spin" />
            {{ testingIdx === idx
              ? t('settings.items.providerTestingConn')
              : t('settings.items.providerTestConn') }}
          </button>
          <span
            v-if="testResult(idx)"
            class="delegation-entry__test-result"
            :class="testResult(idx)!.ok ? 'is-ok' : 'is-fail'"
          >
            <component :is="testResult(idx)!.ok ? CheckCircle2 : AlertCircle" :size="12" />
            <span>{{ testResult(idx)!.text }}</span>
          </span>
          <span v-else-if="!entry.model" class="delegation-entry__test-hint">
            {{ t('settings.items.agentDelegationModelTestNeedModel') }}
          </span>
        </div>
        <textarea
          v-model="entry.prompt"
          class="delegation-entry__prompt"
          rows="2"
          :disabled="saving"
          :placeholder="t('settings.items.agentDelegationModelPromptPlaceholder')"
          :aria-label="t('settings.items.agentDelegationModelPrompt')"
        ></textarea>
        <div class="delegation-entry__effort-row">
          <span class="delegation-entry__effort-label">{{ t('settings.items.agentDelegationModelThinkingEffort') }}</span>
          <div class="seg" role="group" :aria-label="t('settings.items.agentDelegationModelThinkingEffort')">
            <button
              v-for="level in effortChoices"
              :key="level.value"
              type="button"
              class="seg-btn"
              :class="{ active: (entry.thinkingEffort || 'auto') === level.value }"
              :disabled="saving"
              :data-effort="level.value"
              @click="entry.thinkingEffort = level.value === 'auto' ? '' : level.value"
            >{{ level.label }}</button>
          </div>
        </div>
        <div v-if="!entry.model || !entry.prompt.trim()" class="delegation-entry__warn">
          <AlertTriangle :size="12" />
          <span>{{ !entry.model
            ? t('settings.items.agentDelegationModelIncompleteModel')
            : t('settings.items.agentDelegationModelIncomplete') }}</span>
        </div>
      </div>

      <button
        type="button"
        class="link-btn link-btn--primary delegation-drawer__add"
        :disabled="saving"
        data-action="delegation-model-add"
        @click="addEntry"
      ><Plus :size="13" />{{ t('settings.items.agentDelegationModelAdd') }}</button>

      <div v-if="error" class="delegation-drawer__error">{{ error }}</div>
    </div>

    <template #footer>
      <span class="delegation-drawer__count">
        {{ countText }}
        <span v-if="!allTested" class="delegation-drawer__need-test">
          {{ t('settings.items.agentDelegationModelNeedTest') }}
        </span>
      </span>
      <button type="button" class="fbtn fbtn--lg" @click="emit('close')">{{ t('common.cancel') }}</button>
      <button
        type="button"
        class="fbtn fbtn--lg fbtn-primary"
        data-action="delegation-models-save"
        :disabled="saving || !dirty || !allTested"
        @click="save"
      >{{ t('common.save') }}</button>
    </template>
  </BottomSheet>

  <!-- Model picker: the same list shape as the session model drawer (provider
       heading + ModelRow rows + search), opened for one entry at a time. -->
  <BottomSheet
    :open="pickerOpen"
    :title="t('settings.items.agentDelegationModelPickTitle')"
    auto
    @close="pickerOpen = false"
  >
    <div class="delegation-picker">
      <div class="delegation-picker__search">
        <SearchInput v-model="query" :placeholder="t('chat.sessionSetting.searchPlaceholder')" />
      </div>
      <div class="delegation-picker__list">
        <template v-for="group in filteredGroups" :key="group.key">
          <div v-if="group.label" class="delegation-picker__group">{{ group.label }}</div>
          <button
            v-for="m in group.models"
            :key="m.id"
            type="button"
            class="delegation-picker__row"
            :class="{ 'is-active': pickerTargetModel === m.id }"
            :data-model-id="m.id"
            @click="chooseModel(m.id)"
          >
            <ModelRow
              :name="m.name"
              :model-id="bareModelId(m.id)"
              :price="m.price"
              :credits="m.credits"
              :active="pickerTargetModel === m.id"
              :icon-size="16"
            />
            <Check v-if="pickerTargetModel === m.id" :size="16" class="delegation-picker__check" />
          </button>
        </template>
        <div v-if="filteredGroups.length === 0" class="delegation-picker__empty">
          {{ t('chat.sessionSetting.noSearchResults') }}
        </div>
      </div>
    </div>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, AlertTriangle, Check, CheckCircle2, ChevronRight, Loader2, Plus } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import ModelRow from '@/components/common/ModelRow.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import '@/assets/modal-footer-btn.css'
import { apiPost } from '@/utils/api'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import type { DelegationModel } from '@/composables/useAgents'
import { bareModelId } from '@/utils/modelSelection'
import { effortDisplayName } from '@/utils/optionDisplay'
import type { ModelPrice } from '@/utils/modelPrice'

interface ModelChoice {
  id: string
  name: string
  price?: ModelPrice
  credits?: string
  provider?: string
  providerId?: number
}

const props = defineProps<{
  open: boolean
  agent: {
    id: string
    providerId?: number | null
    delegationModels?: DelegationModel[]
    providerModels?: ModelChoice[]
    models?: ModelChoice[]
    catalogModels?: ModelChoice[]
  } | null
}>()

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const { patchAgentField } = useSettingsConfig()

const draft = ref<DelegationModel[]>([])
const saving = ref(false)
const error = ref('')

/** Per-entry connection-test verdict, keyed by the model id it was tested on.
 *  A verdict belongs to the model it ran against: changing the model drops it,
 *  so a green result can never be carried over to another model. */
const testResults = ref<Record<string, { ok: boolean; text: string }>>({})
const testingIdx = ref<number | null>(null)

function testResult(idx: number) {
  const m = draft.value[idx]?.model
  return m ? testResults.value[m] : undefined
}

/** Every entry that names a model must have passed its test before saving. */
const allTested = computed(() => draft.value.every(d => !d.model || testResults.value[d.model]?.ok === true))

function providerIdFor(modelId: string): number | null {
  const scoped = /^p(\d+):(.+)$/.exec(modelId)
  if (scoped) return Number(scoped[1])
  const hit = props.agent?.providerModels?.find(m => m.id === modelId)
  if (hit?.providerId != null) return hit.providerId
  return props.agent?.providerId ?? null
}

function bareModel(modelId: string): string {
  return bareModelId(modelId)
}

async function testEntry(idx: number) {
  const entry = draft.value[idx]
  if (!entry?.model || testingIdx.value !== null) return
  const pid = providerIdFor(entry.model)
  const key0 = entry.model
  if (pid == null) {
    testResults.value = {
      ...testResults.value,
      [key0]: { ok: false, text: t('settings.items.providerModelTestFail', { model: bareModel(entry.model), reason: t('settings.items.providerTestFailed') }) },
    }
    return
  }
  testingIdx.value = idx
  const key = entry.model
  const next = { ...testResults.value }
  delete next[key]
  testResults.value = next
  try {
    const res = await apiPost<{ ok: boolean; latencyMs?: number; error?: string }>(
      '/api/providers/test',
      { id: pid, model: bareModel(entry.model) },
      { timeoutMs: 45_000 },
    )
    testResults.value = {
      ...testResults.value,
      [key]: res.ok
        ? { ok: true, text: t('settings.items.providerModelTestOk', { model: bareModel(entry.model), ms: res.latencyMs ?? 0 }) }
        : { ok: false, text: t('settings.items.providerModelTestFail', { model: bareModel(entry.model), reason: res.error || t('settings.items.providerTestFailed') }) },
    }
  } catch (err) {
    testResults.value = {
      ...testResults.value,
      [key]: { ok: false, text: t('settings.items.providerModelTestFail', { model: bareModel(entry.model), reason: err instanceof Error ? err.message : String(err) }) },
    }
  } finally {
    testingIdx.value = null
  }
}

const effortChoices = computed(() =>
  ['auto', 'low', 'medium', 'high'].map(value => ({ value, label: effortDisplayName({ id: value }) })),
)

const pickerOpen = ref(false)
const query = ref('')
const pickerTargetIdx = ref<number | null>(null)

/** The model options: the same union the preferred-model row offers. */
const modelChoices = computed<ModelChoice[]>(() => {
  const a = props.agent
  if (!a) return []
  const seen = new Set<string>()
  const out: ModelChoice[] = []
  for (const list of [a.providerModels ?? [], a.models ?? [], a.catalogModels ?? []]) {
    for (const m of list) {
      if (!m?.id || seen.has(m.id)) continue
      seen.add(m.id)
      out.push({ ...m, name: m.name || m.id })
    }
  }
  return out
})

const choiceById = computed(() => {
  const map = new Map<string, ModelChoice>()
  for (const m of modelChoices.value) map.set(m.id, m)
  return map
})

function modelById(id: string): ModelChoice | undefined {
  return choiceById.value.get(id)
}

/** Groups for the picker: one heading per provider when the list spans
 *  several, a single unheaded group otherwise. */
const groups = computed(() => {
  const hasProvider = modelChoices.value.some(m => m.provider)
  if (!hasProvider) {
    return [{ key: 'all', label: '', models: modelChoices.value }]
  }
  const map = new Map<string, { key: string; label: string; models: ModelChoice[] }>()
  for (const m of modelChoices.value) {
    const label = m.provider || ''
    const key = `provider:${m.providerId ?? label}`
    if (!map.has(key)) map.set(key, { key, label, models: [] })
    map.get(key)!.models.push(m)
  }
  return [...map.values()]
})

const filteredGroups = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return groups.value
  return groups.value
    .map(g => ({
      ...g,
      models: g.models.filter(m =>
        m.name.toLowerCase().includes(q) ||
        m.id.toLowerCase().includes(q) ||
        g.label.toLowerCase().includes(q)),
    }))
    .filter(g => g.models.length > 0)
})

const pickerTargetModel = computed(() =>
  pickerTargetIdx.value == null ? '' : (draft.value[pickerTargetIdx.value]?.model ?? ''),
)

function openPicker(idx: number) {
  pickerTargetIdx.value = idx
  query.value = ''
  pickerOpen.value = true
}

function chooseModel(id: string) {
  if (pickerTargetIdx.value != null && draft.value[pickerTargetIdx.value]) {
    draft.value[pickerTargetIdx.value].model = id
  }
  pickerOpen.value = false
}

const countText = computed(() =>
  t('settings.items.agentDelegationModelsCount', { n: draft.value.filter(d => d.model && d.prompt.trim()).length }),
)

const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(props.agent?.delegationModels ?? []))

watch(
  () => props.open,
  (open) => {
    if (!open) return
    error.value = ''
    testResults.value = {}
    testingIdx.value = null
    draft.value = (props.agent?.delegationModels ?? []).map(d => ({
      model: d.model,
      prompt: d.prompt,
      thinkingEffort: d.thinkingEffort ?? '',
    }))
  },
  { immediate: true },
)

function addEntry() {
  draft.value.push({ model: '', prompt: '', thinkingEffort: '' })
}

function removeEntry(idx: number) {
  draft.value.splice(idx, 1)
}

async function save() {
  const agent = props.agent
  if (!agent) return
  saving.value = true
  error.value = ''
  try {
    await patchAgentField(agent.id, 'delegation_models', draft.value.map(d => ({
      model: d.model.trim(),
      prompt: d.prompt.trim(),
      thinkingEffort: d.thinkingEffort || '',
    })))
    emit('close')
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.delegation-drawer {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-5) var(--space-7) var(--space-6);
  overflow-y: auto;
}
.delegation-drawer__top {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.delegation-drawer__desc {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}
.delegation-drawer__hint {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-snug);
  color: var(--text-muted);
}
.delegation-drawer__empty {
  padding: var(--space-6) var(--space-5);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-muted);
  text-align: center;
}
.delegation-drawer__count {
  margin-right: auto;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.delegation-entry {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
}
.delegation-entry__head {
  display: flex;
  gap: var(--space-3);
  align-items: stretch;
}
.delegation-entry__model {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-primary);
  color: var(--text-primary);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: border-color var(--duration-base);
}
@media (hover: hover) {
  .delegation-entry__model:hover {
    border-color: var(--accent-color);
  }
}
.delegation-entry__model:disabled {
  opacity: var(--opacity-disabled);
  cursor: default;
}
.delegation-entry__model .model-row {
  flex: 1;
  min-width: 0;
}
.delegation-entry__placeholder {
  flex: 1;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
.delegation-entry__chevron {
  flex: none;
  color: var(--text-muted);
}
.delegation-entry__remove {
  flex: none;
  align-self: center;
}
.delegation-entry__prompt {
  width: 100%;
  box-sizing: border-box;
  font: inherit;
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-primary);
  color: var(--text-primary);
  resize: vertical;
  min-height: calc(60 * var(--dp));
}
.delegation-entry__prompt:focus {
  outline: none;
  border-color: var(--accent-color);
}
.delegation-entry__test-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.delegation-entry__spin {
  animation: delegation-spin 1s linear infinite;
}
@keyframes delegation-spin {
  to { transform: rotate(360deg); }
}
.delegation-entry__test-result {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  min-width: 0;
  overflow-wrap: anywhere;
}
.delegation-entry__test-result.is-ok {
  color: var(--color-green, var(--text-secondary));
}
.delegation-entry__test-result.is-fail {
  color: var(--color-red);
}
.delegation-entry__test-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.delegation-drawer__need-test {
  margin-left: var(--space-3);
  color: var(--color-yellow, var(--text-muted));
}
.delegation-entry__effort-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.delegation-entry__effort-label {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  white-space: nowrap;
}
.delegation-entry__warn {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--color-amber, var(--text-muted));
}
.delegation-drawer__add {
  align-self: flex-start;
}
.delegation-drawer__error {
  color: var(--color-red);
  font-size: var(--font-size-sm);
}

/* Model picker sheet */
.delegation-picker {
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.delegation-picker__search {
  padding: var(--space-4) var(--space-6) var(--space-3);
}
.delegation-picker__list {
  display: flex;
  flex-direction: column;
  max-height: 55vh;
  overflow-y: auto;
  padding-bottom: var(--space-4);
}
.delegation-picker__group {
  position: sticky;
  top: 0;
  z-index: 1;
  padding: var(--space-4) var(--space-6) var(--space-2);
  background: var(--bg-primary);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
}
.delegation-picker__row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4) var(--space-6);
  border: none;
  background: none;
  color: var(--text-primary);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}
@media (hover: hover) {
  .delegation-picker__row:hover {
    background: var(--bg-tertiary);
  }
}
.delegation-picker__row.is-active {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 6%, transparent);
}
.delegation-picker__check {
  flex: none;
  color: var(--accent-color);
}
.delegation-picker__empty {
  padding: var(--space-6) var(--space-6);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  text-align: center;
}
</style>
