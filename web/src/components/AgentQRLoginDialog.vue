<template>
  <ModalDialog
    :open="true"
    :title="t('agentQRLogin.title', { name: backendName })"
    :z-index="2500"
    size="narrow"
    @close="close"
  >
    <div class="qr-login">
      <p class="qr-login__hint">{{ t('agentQRLogin.hint') }}</p>

      <div class="qr-login__stage">
        <img
          v-if="image"
          :src="image"
          class="qr-login__image"
          :alt="t('agentQRLogin.imageAlt')"
        />
        <div v-else class="qr-login__placeholder">
          <LoadingIndicator size="sm" inline />
          <span>{{ t('agentQRLogin.preparing') }}</span>
        </div>
      </div>

      <p v-if="state === 'waiting'" class="qr-login__status">
        {{ t('agentQRLogin.waiting') }}
      </p>
      <p v-else-if="state === 'success'" class="qr-login__status qr-login__status--ok">
        {{ t('agentQRLogin.success') }}
      </p>
      <p v-else-if="state === 'expired'" class="qr-login__status qr-login__status--error">
        {{ message || t('agentQRLogin.expired') }}
      </p>
      <p v-else-if="state === 'failed'" class="qr-login__status qr-login__status--error">
        {{ message || t('agentQRLogin.failed') }}
      </p>
      <p v-else-if="error" class="qr-login__status qr-login__status--error">
        {{ error }}
      </p>
    </div>

    <template #footer>
      <button class="fbtn fbtn--lg" @click="close">
        {{ state === 'success' ? t('common.close') : t('common.cancel') }}
      </button>
      <button
        v-if="state === 'expired' || state === 'failed' || !!error"
        class="fbtn fbtn--lg fbtn-primary"
        :disabled="starting"
        @click="start"
      >
        {{ t('agentQRLogin.retry') }}
      </button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { useAgentQRLogin } from '@/composables/useAgentQRLogin'

const props = defineProps<{
  /** Backend registry id, e.g. "doubao". */
  backendId: string
  /** Display name shown in the title. */
  backendName: string
}>()

const emit = defineEmits<{ close: []; success: [] }>()

const { t } = useI18n()
const { state, image, message, error, starting, start } = useAgentQRLogin(props.backendId)

// The scan landed. The surface that opened this dialog may still be showing the
// failure that sent the user here, so tell it to drop that stale verdict.
watch(state, (now) => {
  if (now === 'success') emit('success')
})

function close() {
  emit('close')
}

onMounted(() => {
  void start()
})
</script>

<style scoped>
.qr-login {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-2) var(--space-5) var(--space-4);
}

.qr-login__hint {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  text-align: center;
}

.qr-login__stage {
  width: calc(220 * var(--dp));
  height: calc(220 * var(--dp));
  border-radius: var(--radius-md);
  background: var(--bg-tertiary, #f5f5f5);
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}

.qr-login__image {
  width: 100%;
  height: 100%;
  object-fit: contain;
  /* The code is black-on-white; a themed backdrop would destroy contrast. */
  background: #fff;
}

.qr-login__placeholder {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.qr-login__status {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  text-align: center;
}

.qr-login__status--ok {
  color: var(--color-success, #18a058);
}

.qr-login__status--error {
  color: var(--color-red, #d03050);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: calc(120 * var(--dp));
  overflow-y: auto;
}
</style>
