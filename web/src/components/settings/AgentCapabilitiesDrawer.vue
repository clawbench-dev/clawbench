<template>
  <!-- Read-only capability table. Same shell as the two sibling per-agent
       drawers (AgentCapabilityDrawer), which this row sits next to. -->
  <BottomSheet
    :open="open"
    :title="t('settings.items.agentCapabilitiesTitle')"
    auto
    @close="emit('close')"
  >
    <div class="agent-caps">
      <p class="agent-caps__intro">{{ t('settings.items.agentCapabilitiesIntro') }}</p>

      <div class="agent-caps__meta">
        <div class="agent-caps__meta-row">
          <span class="agent-caps__meta-label">{{ t('settings.items.agentCapabilitiesBackend') }}</span>
          <span class="agent-caps__meta-value">{{ agent?.name || agent?.backend || '—' }}</span>
        </div>
        <div v-if="agent?.acpCommand" class="agent-caps__meta-row">
          <span class="agent-caps__meta-label">{{ t('settings.items.agentCapabilitiesCommand') }}</span>
          <code class="agent-caps__command">{{ agent.acpCommand }}</code>
        </div>
      </div>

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

    <template #footer>
      <button class="fbtn" type="button" @click="emit('close')">
        {{ t('common.close') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import type { AcpState, AgentRecord } from '@/composables/useAgents'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  open: boolean
  agent: AgentRecord | null
  state: AcpState | null
}>()

const emit = defineEmits<{ close: [] }>()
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
  padding: var(--space-7);
}

.agent-caps__intro {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: 1.6;
  color: var(--text-secondary);
}

.agent-caps__meta {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
}

.agent-caps__meta-row {
  display: flex;
  gap: var(--space-5);
  font-size: var(--font-size-sm);
}

.agent-caps__meta-label {
  flex: none;
  min-width: calc(56 * var(--dp));
  color: var(--text-muted);
}

.agent-caps__meta-value {
  color: var(--text-primary);
}

.agent-caps__command {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  word-break: break-all;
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
