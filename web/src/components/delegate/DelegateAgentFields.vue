<template>
  <div class="delegate-agent-fields">
    <label>{{ t('delegate.agent') }}
      <MenuSelect block :model-value="config.agentId" :options="agentOptions"
        :placeholder="config.agentId || t('session.selectAgent')" @update:model-value="changeAgent" />
    </label>
    <label>{{ t('delegate.model') }}
      <MenuSelect block :model-value="config.model" :options="modelOptions"
        :placeholder="config.model" :disabled="!config.agentId" @update:model-value="config.model = String($event)" />
    </label>
    <label>{{ t('delegate.thinkingEffort') }}
      <MenuSelect block :model-value="config.thinkingEffort" :options="effortOptions"
        :placeholder="config.thinkingEffort" :disabled="!config.agentId" @update:model-value="config.thinkingEffort = String($event)" />
    </label>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import MenuSelect from '@/components/common/MenuSelect.vue'
import { useAgents } from '@/composables/useAgents'
import { effortDisplayName } from '@/utils/optionDisplay'
import type { AgentConfig } from './api'

const props = defineProps<{ config: AgentConfig }>()
const emit = defineEmits<{ agentChange: [previous: string, next: string] }>()
const { t } = useI18n()
const { selectableAgents, getAgentModels, getAgentThinkingEffortLevelsIncludingACP } = useAgents()
const agentOptions = computed(() => selectableAgents.value.map(a => ({ value: a.id, label: a.name })))
const defaultOption = computed(() => ({ value: '', label: t('delegate.default') }))
const modelOptions = computed(() => [
  defaultOption.value,
  ...getAgentModels(props.config.agentId).map(m => ({ value: m.id, label: m.name })),
])
const effortOptions = computed(() => [
  defaultOption.value,
  ...getAgentThinkingEffortLevelsIncludingACP(props.config.agentId).map(id => ({ value: id, label: effortDisplayName({ id }) })),
])

function changeAgent(value: unknown) {
  const previous = props.config.agentId
  if (previous === String(value)) return
  props.config.agentId = String(value)
  props.config.model = ''
  props.config.thinkingEffort = ''
  emit('agentChange', previous, props.config.agentId)
}
</script>

<style scoped>
.delegate-agent-fields {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-3);
}
.delegate-agent-fields label {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  min-width: 0;
}
.delegate-agent-fields label:first-child {
  grid-column: 1 / -1;
}
</style>
