<template>
  <ModalDialog :open="open" size="narrow" @close="$emit('close')">
    <template #header>
      <Network :size="16" class="modal-header-icon" />
      <span class="modal-title">{{ title }}</span>
    </template>

    <div class="ipc-content">
      <p class="ipc-sub">{{ t('proxy.ifacePickHint') }}</p>

      <PanelSkeleton v-if="loading" variant="list" :rows="3" :meta="false" :label="t('common.loading')" />

      <div v-else-if="error" class="ipc-error" role="alert" data-role="iface-error">{{ error }}</div>

      <template v-else>
        <div v-if="interfaces.length === 0" class="ipc-empty" data-role="iface-empty">
          {{ t('proxy.ifacePickEmpty') }}
        </div>
        <div v-else class="ipc-list" data-role="iface-list">
          <button
            v-for="i in interfaces"
            :key="i.cidr"
            type="button"
            class="ipc-row"
            data-action="iface-pick"
            :data-cidr="i.cidr"
            @click="$emit('pick', i.cidr)"
          >
            <Network :size="14" class="ipc-row-icon" />
            <span class="ipc-row-main">{{ i.name }} — {{ i.ip }} <span class="ipc-row-cidr">({{ i.cidr }})</span></span>
            <span v-if="i.default" class="ipc-default">{{ t('proxy.ifacePickDefault') }}</span>
          </button>
          <button
            type="button"
            class="ipc-row ipc-row-all"
            data-action="iface-pick-all"
            @click="$emit('pick', '')"
          >
            <Layers :size="14" class="ipc-row-icon" />
            <span class="ipc-row-main">{{ t('proxy.ifacePickAll') }}</span>
          </button>
        </div>
        <p class="ipc-risk">{{ t('proxy.ifacePickRisk') }}</p>
      </template>
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" @click="$emit('close')">{{ t('common.cancel') }}</button>
    </template>
  </ModalDialog>
</template>

<script setup>
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import { Network, Layers } from 'lucide-vue-next'

const { t } = useI18n()

defineProps({
  open: { type: Boolean, default: false },
  /** Modal title — "选择要扫描的网卡 · Clawbench 服务端" or its bridge variant. */
  title: { type: String, default: '' },
  /** [{ name, ip, cidr, default }] — the NICs the target device reported. */
  interfaces: { type: Array, default: () => [] },
  loading: { type: Boolean, default: false },
  error: { type: String, default: '' },
})
defineEmits(['close', 'pick'])
</script>

<style scoped>
.ipc-content {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5) var(--space-5);
}

.ipc-sub {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  line-height: 1.5;
}

.ipc-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.ipc-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  font-size: var(--font-size-sm);
  font-family: inherit;
  text-align: left;
  cursor: pointer;
  transition: border-color var(--duration-base) ease, background var(--duration-base) ease;
}

.ipc-row:hover {
  border-color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 6%, var(--bg-primary, #fff));
}

.ipc-row-icon {
  flex-shrink: 0;
  color: var(--text-muted, #999);
}

.ipc-row-main {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ipc-row-cidr {
  font-family: var(--font-mono);
  color: var(--text-secondary, #666);
}

.ipc-default {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  padding: var(--space-1) var(--space-2);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--color-green, #16a34a) 12%, transparent);
  color: var(--color-green, #16a34a);
}

.ipc-row-all .ipc-row-main {
  color: var(--accent-color, #0066cc);
  font-weight: var(--font-weight-semibold);
}

.ipc-empty,
.ipc-error {
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1.5;
}

.ipc-empty {
  color: var(--text-muted, #999);
  background: var(--bg-secondary, #f8f9fa);
}

.ipc-error {
  color: var(--color-red, #dc2626);
  background: color-mix(in srgb, var(--color-red, #ef4444) 8%, transparent);
}

.ipc-risk {
  margin: 0;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  line-height: 1.5;
}
</style>
