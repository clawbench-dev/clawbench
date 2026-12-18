<template>
  <div class="proxy-port-item" :class="{ disabled: !enabled }">
    <!-- Header row: identity + toggle -->
    <div class="port-row-top">
      <div class="port-badges">
        <span class="port-number">{{ localPort }}</span>
        <span class="port-protocol" :class="protocol">{{ protocol }}</span>
        <span
          class="port-direction"
          :class="direction === 'reverse' ? 'reverse' : 'forward'"
          :title="direction === 'reverse' ? t('proxy.directionReverseHint') : t('proxy.directionForwardHint')"
        >{{ direction === 'reverse' ? '↓' : '↑' }}</span>
        <span
          v-if="isAuto"
          class="port-source"
          :title="t('proxy.autoCreatedHint')"
        >{{ t('proxy.autoCreated') }}</span>
        <span class="port-status" :class="statusClass" :title="statusTitle"></span>
      </div>
      <div class="port-toggle">
        <button
          class="toggle-switch"
          :class="{ on: enabled }"
          :disabled="toggling"
          :title="enabled ? t('proxy.disable') : t('proxy.enable')"
          @click.stop="$emit('toggleEnabled', localPort, !enabled)"
        >
          <span class="toggle-thumb" />
        </button>
      </div>
    </div>

    <!-- Info row: name + target.
         The big number is always the port this entry owns on the machine that
         listens (client side for a forward, server side for a reverse), so the
         chip points at the other end. -->
    <div class="port-info">
      <span v-if="name" class="port-name">{{ name }}</span>
      <span v-if="direction === 'reverse'" class="port-target reverse">
        ← {{ host || '127.0.0.1' }}:{{ port }}
      </span>
      <span v-else-if="port !== localPort" class="port-target">→ {{ host || 'localhost' }}:{{ port }}</span>
      <span v-else-if="host" class="port-host">{{ host }}</span>
    </div>

    <!-- Actions row -->
    <div class="port-actions">
      <!-- Reverse mappings bind the SERVER's loopback: there is nothing to open
           on this device, so the useful action is copying the server-side
           address. Forward mappings keep the browser actions. -->
      <CopyButton
        v-if="direction === 'reverse'"
        :text="serverAddress"
        title-key="proxy.copyServerAddress"
        class="port-action-btn copy-address"
        @click.stop
      />
      <template v-else>
        <button class="port-action-btn sandbox" :disabled="!enabled" @click.stop="$emit('open', localPort, protocol, host)" :title="t('proxy.openInSandbox')">
          <Box :size="14" />
        </button>
        <button class="port-action-btn open" :disabled="!enabled" @click.stop="$emit('openExternal', localPort, protocol, host)" :title="t('proxy.openInBrowser')">
          <ExternalLink :size="14" />
        </button>
      </template>
      <RefreshButton icon="RotateCcw" class="port-action-btn reconnect" :loading="reconnecting" :disabled="reconnecting || !enabled" :title="t('proxy.reconnectPort')" @click.stop="$emit('reconnect', localPort)" />
      <span class="port-actions-spacer" />
      <button class="port-action-btn edit" @click.stop="$emit('edit', localPort)" :title="t('common.edit')">
        <Pencil :size="14" />
      </button>
      <button class="port-action-btn delete" @click.stop="$emit('remove', localPort)" :title="t('common.delete')">
        <Trash2 :size="14" />
      </button>
    </div>
  </div>
</template>

<script setup>
import { Box, ExternalLink, Pencil, Trash2 } from 'lucide-vue-next'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import RefreshButton from '@/components/common/RefreshButton.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import { buildServerAddress, isAutoPort } from '@/utils/portForwardUtils.ts'

const { t } = useI18n()

const props = defineProps({
  port: { type: Number, required: true },
  localPort: { type: Number, required: true },
  host: { type: String, default: '' },
  name: { type: String, default: '' },
  protocol: { type: String, default: 'http' },
  /** 'forward' (ssh -L) or 'reverse' (ssh -R). */
  direction: { type: String, default: 'forward' },
  /** 'manual' (stays until deleted) or 'auto' (reclaimed after 30 min idle). */
  source: { type: String, default: 'manual' },
  active: { type: Boolean, default: false },
  enabled: { type: Boolean, default: true },
  tunnelDisconnected: { type: Boolean, default: false },
  reconnecting: { type: Boolean, default: false },
  connecting: { type: Boolean, default: false },
  toggling: { type: Boolean, default: false },
  /**
   * Whether THIS device's local listener for the port is accepting connections.
   * null = not probed (or web mode) → fall back to `active`/`tunnelDisconnected`.
   *
   * Deliberately not `type: Boolean`: Vue coerces an absent Boolean prop to
   * `false`, which would erase the "unknown" state and paint every unprobed
   * port red.
   */
  tunnelReady: { type: null, default: null },
})

defineEmits(['open', 'openExternal', 'reconnect', 'edit', 'remove', 'toggleEnabled'])

// The server-side loopback address a reverse mapping exposes. Built here rather
// than passed up through `copyAddress` so the copy button owns its own feedback
// state — the emit-based version could only show a toast (there was no button
// element for the parent to flash).
const serverAddress = computed(() => buildServerAddress(props.localPort, props.protocol))

// Shared predicate so the badge and any future consumer agree on what "auto"
// means (an absent source is manual — the side that is never reclaimed).
const isAuto = computed(() => isAutoPort({ source: props.source }))

const statusClass = computed(() => computeStatusClass())

function computeStatusClass() {
  if (!props.enabled) return 'disabled'
  if (props.connecting) return 'connecting'
  // A reverse mapping has no client-side listener, so the local probe is never
  // populated for it and `tunnelReady` stays null — `active` (the server-side
  // bind) is already the right answer.
  // Local probe is authoritative when available: the server-side `active` flag
  // only reports whether the TARGET port is up on the server, so a dead tunnel
  // used to show a healthy green dot.
  if (props.tunnelReady === false) return 'tunnel-down'
  if (props.tunnelReady === true) return props.active ? 'active' : 'inactive'
  if (props.active) return 'active'
  if (props.tunnelDisconnected) return 'tunnel-down'
  return 'inactive'
}

const statusTitle = computed(() => {
  if (!props.enabled) return t('proxy.portItem.disabled')
  if (props.connecting) return t('proxy.portItem.connecting')
  if (props.tunnelReady === false) return t('proxy.portItem.tunnelDown')
  if (props.tunnelReady === true) return props.active ? t('proxy.portItem.active') : t('proxy.portItem.inactive')
  if (props.active) return t('proxy.portItem.active')
  if (props.tunnelDisconnected) return t('proxy.portItem.tunnelDown')
  // Inactive reverse mappings are waiting for the client to establish the
  // tunnel — a distinct reason worth naming.
  if (props.direction === 'reverse') return t('proxy.reverseInactiveHint')
  return t('proxy.portItem.inactive')
})
</script>

<style scoped>
.proxy-port-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-6) calc(14 * var(--dp));
  border-radius: var(--radius-md);
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  cursor: pointer;
  transition: all var(--duration-slow) ease;
  position: relative;
  overflow: hidden;
}

@media (hover: hover) {
  .proxy-port-item:hover {
    border-color: var(--accent-color, #0066cc);
    box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.04);
  }
}

/* Disabled ports keep their normal card appearance (no whole-card dimming);
   state is conveyed via the toggle switch, status dot, and disabled actions. */

/* Header row: badges left, toggle right */
.port-row-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
}

.port-badges {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
}

.port-number {
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-bold);
  font-family: var(--font-mono);
  color: var(--text-primary, #1a1a1a);
  line-height: 1;
}

.port-protocol {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  padding: var(--space-1) var(--space-3);
  border-radius: 0;
  text-transform: uppercase;
  line-height: 1;
}

.port-protocol.http {
  background: rgba(34, 197, 94, 0.12);
  color: #16a34a;
}

.port-protocol.https {
  background: rgba(59, 130, 246, 0.12);
  color: #2563eb;
}

/* Direction badge: ↑ = ssh -L (server → local), ↓ = ssh -R (local → server). */
.port-direction {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-bold);
  line-height: 1;
  padding: var(--space-1) var(--space-2);
  border-radius: 0;
}

.port-direction.forward {
  background: rgba(107, 114, 128, 0.12);
  color: var(--text-secondary, #666);
}

.port-direction.reverse {
  background: rgba(139, 92, 246, 0.14);
  color: #8b5cf6;
}

/* Auto-created mappings are reclaimed after 30 minutes idle — the badge says so
   so a row disappearing later is not a mystery. */
.port-source {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  padding: var(--space-1) var(--space-3);
  border-radius: 0;
  background: rgba(245, 158, 11, 0.14);
  color: #b45309;
  line-height: 1;
}

.port-status {
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  flex-shrink: 0;
}

.port-status.active {
  background: #22c55e;
  box-shadow: 0 0 calc(4 * var(--dp)) rgba(34, 197, 94, 0.4);
}

.port-status.connecting {
  background: #f59e0b;
  box-shadow: 0 0 calc(4 * var(--dp)) rgba(245, 158, 11, 0.4);
  animation: pulse-yellow 1.5s ease-in-out infinite;
}

.port-status.inactive {
  background: #9ca3af;
}

.port-status.tunnel-down {
  background: #ef4444;
  box-shadow: 0 0 calc(4 * var(--dp)) rgba(239, 68, 68, 0.4);
  animation: pulse-red 2s ease-in-out infinite;
}

.port-status.disabled {
  background: #9ca3af;
  opacity: var(--opacity-muted);
}

@keyframes pulse-red {
  0%, 100% {
    box-shadow: 0 0 calc(4 * var(--dp)) rgba(239, 68, 68, 0.4);
  }
  50% {
    box-shadow: 0 0 calc(8 * var(--dp)) rgba(239, 68, 68, 0.7);
  }
}

@keyframes pulse-yellow {
  0%, 100% {
    opacity: var(--opacity-muted);
    box-shadow: 0 0 calc(4 * var(--dp)) rgba(245, 158, 11, 0.4);
  }
  50% {
    opacity: 1;
    box-shadow: 0 0 calc(8 * var(--dp)) rgba(245, 158, 11, 0.7);
  }
}

/* Toggle switch */
.port-toggle {
  display: flex;
  align-items: center;
  flex-shrink: 0;
}

.toggle-switch {
  width: calc(38 * var(--dp));
  height: calc(20 * var(--dp));
  border-radius: var(--radius-md);
  border: none;
  background: var(--bg-tertiary, #e9ecef);
  position: relative;
  cursor: pointer;
  transition: background var(--duration-slow) ease;
  padding: 0;
  flex-shrink: 0;
}

.toggle-switch.on {
  background: var(--accent-color, #0066cc);
}

.toggle-switch:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.toggle-thumb {
  position: absolute;
  top: calc(2 * var(--dp));
  left: calc(2 * var(--dp));
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  border-radius: 50%;
  background: #fff;
  box-shadow: 0 1px calc(2 * var(--dp)) rgba(0, 0, 0, 0.25);
  transition: transform var(--duration-slow) ease;
}

.toggle-switch.on .toggle-thumb {
  transform: translateX(calc(18 * var(--dp)));
}

/* Info row */
.port-info {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-3);
  min-width: 0;
  padding-left: var(--space-1);
}

.port-name {
  font-size: var(--font-size-md);
  color: var(--text-secondary, #666);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
  max-width: 100%;
}

.port-target {
  font-size: var(--font-size-xs);
  font-family: var(--font-mono);
  font-weight: var(--font-weight-medium);
  padding: 1px var(--space-3);
  border-radius: 0;
  background: rgba(59, 130, 246, 0.1);
  color: #3b82f6;
}

/* Reverse mappings read right-to-left: the server-side chip points at the
   client-side service it relays to. */
.port-target.reverse {
  background: rgba(139, 92, 246, 0.1);
  color: #8b5cf6;
}

.port-host {
  font-size: var(--font-size-xs);
  font-family: var(--font-mono);
  font-weight: var(--font-weight-medium);
  padding: 1px var(--space-3);
  border-radius: 0;
  background: rgba(107, 114, 128, 0.1);
  color: var(--text-secondary, #666);
}

/* Actions row */
.port-actions {
  display: flex;
  gap: var(--space-1);
  align-items: center;
  border-top: 1px solid var(--border-color, #e5e5e5);
  padding-top: var(--space-3);
}

.port-actions-spacer {
  flex: 1;
}

.port-action-btn {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  background: none;
  color: var(--text-muted, #999);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: 0;
  transition: all var(--duration-base);
}

@media (hover: hover) {
  .port-action-btn:hover:not(:disabled) {
    color: var(--text-secondary, #666);
    background: var(--bg-tertiary, #f0f0f0);
  }
  .port-action-btn.open:hover:not(:disabled) {
    color: var(--accent-color, #0066cc);
    background: var(--bg-tertiary, #f0f0f0);
  }
  .port-action-btn.sandbox:hover:not(:disabled) {
    color: #8b5cf6;
    background: var(--bg-tertiary, #f0f0f0);
  }
  .port-action-btn.reconnect:hover:not(:disabled) {
    color: #22c55e;
    background: var(--bg-tertiary, #f0f0f0);
  }
  .port-action-btn.edit:hover:not(:disabled) {
    color: #f59e0b;
    background: var(--bg-tertiary, #f0f0f0);
  }
  .port-action-btn.delete:hover:not(:disabled) {
    color: #dc3545;
    background: var(--bg-tertiary, #f0f0f0);
  }
  .port-action-btn.copy-address:hover:not(:disabled) {
    color: #8b5cf6;
    background: var(--bg-tertiary, #f0f0f0);
  }
}

.port-action-btn:disabled {
  cursor: not-allowed;
  opacity: var(--opacity-disabled);
}
</style>
