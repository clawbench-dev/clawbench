<template>
  <!-- Delegation models: models a sub-task may run on, each with the user's
       condition for using it. The main model reads the condition and picks one
       for the task tool's `model` argument.

       An entry with a model but no condition (or a condition but no model) is
       kept on the row so the text is not lost, but it is NOT offered to the
       model and the row says so. -->
  <BottomSheet
    :open="open"
    :title="t('settings.items.agentDelegationModels')"
    auto
    @close="emit('close')"
  >
    <div class="delegation-drawer">
      <p class="delegation-drawer__desc">{{ t('settings.items.agentDelegationModelsDesc') }}</p>
      <p class="delegation-drawer__hint">{{ t('settings.items.agentDelegationModelsHint') }}</p>

      <div v-for="(entry, idx) in draft" :key="idx" class="delegation-entry" :data-entry="idx">
        <div class="delegation-entry__head">
          <select
            class="form-select delegation-entry__select"
            :value="entry.model"
            :disabled="saving"
            :aria-label="t('settings.items.agentDelegationModelPick')"
            @change="entry.model = ($event.target as HTMLSelectElement).value"
          >
            <option value="">{{ t('settings.items.agentDelegationModelPick') }}</option>
            <option v-for="m in modelChoices" :key="m.id" :value="m.id">{{ m.label }}</option>
          </select>
          <button
            type="button"
            class="fbtn delegation-entry__remove"
            :disabled="saving"
            :aria-label="t('settings.items.agentDelegationModelRemove')"
            @click="removeEntry(idx)"
          >{{ t('settings.items.agentDelegationModelRemove') }}</button>
        </div>
        <textarea
          v-model="entry.prompt"
          class="delegation-entry__prompt"
          rows="2"
          :disabled="saving"
          :placeholder="t('settings.items.agentDelegationModelPromptPlaceholder')"
          :aria-label="t('settings.items.agentDelegationModelPrompt')"
        ></textarea>
        <div
          v-if="!entry.model || !entry.prompt.trim()"
          class="delegation-entry__warn"
        >
          {{ !entry.model
            ? t('settings.items.agentDelegationModelIncompleteModel')
            : t('settings.items.agentDelegationModelIncomplete') }}
        </div>
      </div>

      <div v-if="draft.length === 0" class="delegation-drawer__empty">
        {{ t('settings.items.agentDelegationModelsEmpty') }}
      </div>

      <button
        type="button"
        class="fbtn delegation-drawer__add"
        :disabled="saving"
        data-action="delegation-model-add"
        @click="addEntry"
      >{{ t('settings.items.agentDelegationModelAdd') }}</button>

      <div v-if="error" class="delegation-drawer__error">{{ error }}</div>
    </div>

    <template #footer>
      <span class="delegation-drawer__count">{{ countText }}</span>
      <button type="button" class="fbtn" @click="emit('close')">{{ t('common.cancel') }}</button>
      <button
        type="button"
        class="fbtn fbtn-primary"
        data-action="delegation-models-save"
        :disabled="saving || !dirty"
        @click="save"
      >{{ t('common.save') }}</button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import '@/assets/modal-footer-btn.css'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import type { DelegationModel } from '@/composables/useAgents'

const props = defineProps<{
  open: boolean
  agent: {
    id: string
    delegationModels?: DelegationModel[]
    providerModels?: Array<{ id: string; name: string; provider?: string }>
    models?: Array<{ id: string; name: string }>
    catalogModels?: Array<{ id: string; name: string }>
  } | null
}>()

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const { patchAgentField } = useSettingsConfig()

const draft = ref<DelegationModel[]>([])
const saving = ref(false)
const error = ref('')

/** The model options: the same union the preferred-model row offers. */
const modelChoices = computed(() => {
  const a = props.agent
  if (!a) return []
  const seen = new Set<string>()
  const out: Array<{ id: string; label: string }> = []
  for (const list of [a.providerModels ?? [], a.models ?? [], a.catalogModels ?? []]) {
    for (const m of list) {
      if (!m?.id || seen.has(m.id)) continue
      seen.add(m.id)
      out.push({ id: m.id, label: m.name && m.name !== m.id ? `${m.name} · ${m.id}` : m.id })
    }
  }
  return out
})

const countText = computed(() =>
  t('settings.items.agentDelegationModelsCount', { n: draft.value.filter(d => d.model && d.prompt.trim()).length }),
)

const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(props.agent?.delegationModels ?? []))

watch(
  () => props.open,
  (open) => {
    if (!open) return
    error.value = ''
    draft.value = (props.agent?.delegationModels ?? []).map(d => ({ model: d.model, prompt: d.prompt }))
  },
  { immediate: true },
)

function addEntry() {
  draft.value.push({ model: '', prompt: '' })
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
  gap: var(--space-4);
  padding: var(--space-6) var(--space-7);
}
.delegation-drawer__desc {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}
.delegation-drawer__count {
  margin-right: auto;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.delegation-drawer__hint {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.delegation-drawer__empty {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.delegation-entry {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3) 0;
  border-bottom: 1px solid var(--border-subtle);
}
.delegation-entry__head {
  display: flex;
  gap: var(--space-3);
  align-items: center;
}
.delegation-entry__select {
  flex: 1;
  min-width: 0;
}
.delegation-entry__prompt {
  width: 100%;
  box-sizing: border-box;
  font: inherit;
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  color: var(--text-primary);
  resize: vertical;
}
.delegation-entry__warn {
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
</style>
