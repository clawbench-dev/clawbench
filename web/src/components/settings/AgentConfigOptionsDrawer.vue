<template>
  <!-- Defaults for the options the agent itself declares for its default model
       (issue #746).

       These rows used to be inline on the settings page: one select per option
       the agent reported, which is a number nobody controls — an agent that
       declares a dozen turned the page into nothing but its own questions. The
       drawer shows the same picks in one place. -->
  <AgentCapabilityDrawer
    :open="open"
    :icon="SlidersHorizontal"
    :title="t('settings.items.agentConfigOptionsSection')"
    :subtitle="t('settings.items.agentConfigOptionsDesc')"
    :count-text="countText"
    @close="emit('close')"
  >
    <div
      v-for="opt in options"
      :key="opt.configId"
      class="cfg-opt"
      :data-config-option="opt.configId"
    >
      <span class="cfg-opt__text">
        <span class="cfg-opt__name">{{ opt.name || opt.configId }}</span>
        <span v-if="opt.description" class="cfg-opt__desc">{{ opt.description }}</span>
      </span>
      <select
        class="cfg-opt__select"
        :value="picks[opt.configId] || ''"
        :disabled="saving"
        :aria-label="opt.name || opt.configId"
        @change="onChange(opt.configId, $event)"
      >
        <!-- The empty option is "no default configured": picking it clears the
             stored entry, so the agent's own default applies again. It is also
             the only way back, which is why a boolean option is a tri-state
             select rather than a switch. -->
        <option value="">{{ t('settings.items.agentConfigOptionUnset') }}</option>
        <option v-for="choice in choicesOf(opt)" :key="choice.id" :value="choice.id">
          {{ choice.label }}
        </option>
      </select>
    </div>

    <div v-if="options.length === 0" class="cfg-opt__empty">
      {{ t('settings.items.agentConfigOptionsEmpty') }}
    </div>
  </AgentCapabilityDrawer>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { SlidersHorizontal } from 'lucide-vue-next'
import AgentCapabilityDrawer from './AgentCapabilityDrawer.vue'
import type { AcpState } from '@/composables/useAgents'

/** The shape the backend reports for one agent-declared option. */
type ConfigOption = NonNullable<AcpState['configOptions']>[number]

const props = defineProps<{
  open: boolean
  options: ConfigOption[]
  /** Remembered picks: configId → value. Absent means "follow the agent". */
  picks: Record<string, string>
  saving: boolean
}>()

const emit = defineEmits<{
  close: []
  set: [configId: string, value: string]
}>()

const { t } = useI18n()

interface Choice {
  id: string
  label: string
}

/**
 * The choices for one option.
 *
 * A boolean option gets the translated on/off pair instead of its own strings —
 * the agent reports them in English ("true" / "false" as ids), and the same
 * choice must read the same as the chat session sheet's.
 */
function choicesOf(opt: ConfigOption): Choice[] {
  if (opt.type === 'boolean') {
    return [
      { id: 'true', label: t('chat.sessionSetting.on') },
      { id: 'false', label: t('chat.sessionSetting.off') },
    ]
  }
  return (opt.values ?? []).map((v) => ({ id: v.id, label: v.name || v.id }))
}

const countText = computed(() => {
  const total = props.options.length
  const selected = props.options.filter((o) => (props.picks[o.configId] || '') !== '').length
  return t('settings.items.agentConfigOptionsCount', { selected, total })
})

function onChange(configId: string, event: Event) {
  emit('set', configId, (event.target as HTMLSelectElement).value)
}
</script>

<style scoped>
.cfg-opt {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-7);
  position: relative;
}

.cfg-opt + .cfg-opt::before {
  content: '';
  position: absolute;
  top: 0;
  left: calc(16 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.cfg-opt__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.cfg-opt__name {
  font-size: var(--font-size-md);
  color: var(--text-primary);
}

.cfg-opt__desc {
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  color: var(--text-muted);
}

.cfg-opt__select {
  flex: none;
  max-width: calc(150 * var(--dp));
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
}

.cfg-opt__select:disabled {
  opacity: var(--opacity-disabled);
}

.cfg-opt__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
</style>
