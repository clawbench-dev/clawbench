<template>
  <div class="delegate-agent-fields" :class="{ fixed: fixedAgent }">
    <label v-if="!fixedAgent">{{ t('delegate.agent') }}
      <MenuSelect block :model-value="config.agentId" :options="agentOptions"
        :placeholder="config.agentId || t('session.selectAgent')" @update:model-value="changeAgent" />
    </label>
    <div class="delegate-model">
      <span>{{ t('delegate.model') }}</span>
      <button type="button" class="meeting-input" :disabled="!config.agentId" :title="label" @click="open = true">
        <AgentIcon :backend="agent?.backend || config.agentId" :name="agent?.name || config.agentId" :avatar="agent?.avatar" size="sm" />
        <span>{{ label }}</span><SlidersHorizontal :size="14" />
      </button>
    </div>
    <SessionDrawer v-if="open" :open="true" :draft="config" :agent-id="config.agentId" @close="open = false" />
  </div>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, ref } from 'vue'
import { SlidersHorizontal } from 'lucide-vue-next'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { useI18n } from 'vue-i18n'
import MenuSelect from '@/components/common/MenuSelect.vue'
import { useAgents } from '@/composables/useAgents'
import { settingsLabel } from './settings'
import type { AgentConfig } from './api'

const SessionDrawer = defineAsyncComponent(() => import('@/components/chat/SessionDrawer.vue'))
const props = defineProps<{ config: AgentConfig; fixedAgent?: boolean }>()
const emit = defineEmits<{ agentChange: [previous: string, next: string] }>()
const { t } = useI18n()
const { selectableAgents, getAgent, getAgentModels, getAgentDefaultModelName } = useAgents()
const open = ref(false)
const agent = computed(() => getAgent(props.config.agentId))
const label = computed(() => settingsLabel(props.config, getAgentModels, getAgentDefaultModelName, t))
const agentOptions = computed(() => selectableAgents.value.map(a => ({ value: a.id, label: a.name })))

function changeAgent(value: unknown) {
  const previous = props.config.agentId
  if (previous === String(value)) return
  props.config.agentId = String(value)
  props.config.model = ''
  props.config.thinkingEffort = ''
  props.config.modeId = ''
  props.config.configOptions = {}
  emit('agentChange', previous, props.config.agentId)
}
</script>

<style scoped>
.delegate-agent-fields {
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(0, 3fr);
  gap: var(--space-3);
}
.delegate-agent-fields label, .delegate-model {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  min-width: 0;
}
.delegate-agent-fields.fixed { grid-template-columns: minmax(0, 1fr); }
.delegate-agent-fields:not(.fixed) > :is(label, .delegate-model) { justify-content: flex-end; }
.delegate-agent-fields label :deep(.menu-select),
.delegate-model button {
  min-width: 0;
  min-height: calc(40 * var(--dp));
}
.delegate-agent-fields label :deep(.menu-select) {
  padding: 0 var(--space-6);
  background: var(--bg-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-lg);
}
.delegate-agent-fields label :deep(.menu-select-label) { min-width: 0; }
.delegate-model button {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  cursor: pointer;
}
.delegate-model button span {
  text-align: left;
  flex: 1;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
</style>
