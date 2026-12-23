<template>
  <!-- Read-only capability table: which session and transport capabilities the
       backend actually has. Read from the acpStates cache the mode/effort
       pickers use, so it describes what was measured, not what was promised.

       It used to be its own drawer. It now sits inside the "About this agent"
       drawer, one level down instead of two, which is also why the backend
       name / ACP command rows went away: that drawer states them itself. -->
  <div class="agent-caps">
    <p class="agent-caps__intro">{{ t('settings.items.agentCapabilitiesIntro') }}</p>

    <p v-if="agent?.builtinBackend" class="agent-caps__empty">
      {{ t('settings.items.agentCapabilitiesBuiltin') }}
    </p>

    <template v-else>
      <div class="agent-caps__group-title">{{ t('settings.items.agentCapabilitiesSession') }}</div>
      <div class="agent-caps__rows">
        <div
          v-for="row in sessionRows"
          :key="row.key"
          class="agent-caps__row"
          :data-capability="row.key"
        >
          <span class="agent-caps__label">{{ row.label }}</span>
          <span class="agent-caps__status" :class="statusClass(row)">{{ statusText(row) }}</span>
        </div>
      </div>

      <div class="agent-caps__group-title">{{ t('settings.items.agentCapabilitiesTransport') }}</div>
      <div class="agent-caps__rows">
        <div
          v-for="row in transportRows"
          :key="row.key"
          class="agent-caps__row"
          :data-capability="row.key"
        >
          <span class="agent-caps__label">{{ row.label }}</span>
          <span class="agent-caps__status" :class="statusClass(row)">{{ statusText(row) }}</span>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AcpState, AgentRecord } from '@/composables/useAgents'

const props = defineProps<{
  agent: AgentRecord | null
  state: AcpState | null
}>()

const { t } = useI18n()

interface CapabilityRow {
  key: string
  label: string
  value: boolean
  /** false = the probe has not answered yet (only fork/delete have probes). */
  probed: boolean
}

const sessionRows = computed<CapabilityRow[]>(() => [
  {
    key: 'load',
    label: t('settings.items.agentCapabilitiesLoad'),
    value: !!props.state?.loadSession,
    probed: true,
  },
  {
    key: 'list',
    label: t('settings.items.agentCapabilitiesList'),
    value: !!props.state?.listSessions,
    probed: true,
  },
  {
    key: 'fork',
    label: t('settings.items.agentCapabilitiesFork'),
    value: !!props.state?.forkSession,
    probed: !!props.state?.forkSessionProbed,
  },
  {
    key: 'delete',
    label: t('settings.items.agentCapabilitiesDelete'),
    value: !!props.state?.deleteSession,
    probed: !!props.state?.deleteSessionProbed,
  },
])

const transportRows = computed<CapabilityRow[]>(() => [
  { key: 'mcp-http', label: 'HTTP', value: !!props.state?.mcpHTTP, probed: true },
  { key: 'mcp-sse', label: 'SSE', value: !!props.state?.mcpSSE, probed: true },
])

function statusText(row: CapabilityRow): string {
  if (!row.probed) return t('settings.items.agentCapabilitiesUnprobed')
  return row.value
    ? t('settings.items.agentCapabilitiesSupported')
    : t('settings.items.agentCapabilitiesUnsupported')
}

function statusClass(row: CapabilityRow): string {
  if (!row.probed) return 'is-unprobed'
  return row.value ? 'is-supported' : 'is-unsupported'
}
</script>

<style scoped>
.agent-caps {
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
}

.agent-caps__intro {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: 1.6;
  color: var(--text-secondary);
}

.agent-caps__group-title {
  font-size: var(--font-size-xs);
  letter-spacing: calc(0.4 * var(--dp));
  color: var(--text-muted);
}

.agent-caps__rows {
  overflow: hidden;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
}

.agent-caps__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-5);
  font-size: var(--font-size-sm);
}

.agent-caps__row + .agent-caps__row {
  border-top: 1px solid var(--border-color);
}

.agent-caps__label {
  color: var(--text-primary);
}

.agent-caps__status {
  font-size: var(--font-size-xs);
}

.agent-caps__status.is-supported {
  color: var(--color-green);
}

.agent-caps__status.is-unsupported {
  color: var(--text-muted);
}

.agent-caps__status.is-unprobed {
  color: var(--text-hint);
}

.agent-caps__empty {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
</style>
