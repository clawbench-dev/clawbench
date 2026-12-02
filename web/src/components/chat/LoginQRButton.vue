<template>
  <button class="warning-qr-btn" type="button" @click.stop="open = true">
    {{ t('chat.contentBlocks.qrLogin') }}
  </button>
  <AgentQRLoginDialog
    v-if="open"
    :backend-id="backend"
    :backend-name="backendName"
    @close="open = false"
    @success="emit('success')"
  />
</template>

<script setup lang="ts">
/**
 * In-app sign-in for an `auth_required` banner whose backend can show a QR
 * code. Sits beside the copy-the-command button: the command still works, but
 * on a headless server "open a terminal and scan a code" is exactly the step
 * the user cannot do from the device they are holding.
 *
 * Keyed by backend, not agent: the CLI account belongs to the machine, so every
 * agent of that backend shares it.
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AgentQRLoginDialog from '@/components/AgentQRLoginDialog.vue'
import { getBackendDisplayName } from '@/utils/backendNames'

const props = defineProps<{ backend: string }>()
/** Forwarded so the surface that offered the button can clear its stale hint. */
const emit = defineEmits<{ success: [] }>()
const { t } = useI18n()
const open = ref(false)
const backendName = computed(() => getBackendDisplayName(props.backend))
</script>

<style scoped>
/* Same slot and weight as the copy button, one step more prominent: this is
   the action that actually finishes the sign-in. */
.warning-qr-btn {
  flex-shrink: 0;
  margin-left: var(--space-3);
  padding: var(--space-1) var(--space-5);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: #fff;
  background: var(--accent-color, #0066cc);
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
  transition: filter var(--duration-slow);
}

@media (hover: hover) {
  .warning-qr-btn:hover {
    filter: brightness(1.1);
  }
}
</style>
