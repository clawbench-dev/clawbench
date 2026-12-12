<template>
  <ModalDialog
    :open="open"
    :title="t('settings.items.agentSwitchBackendTitle')"
    :z-index="2500"
    @close="handleClose"
  >
    <div class="switch-backend-dialog__body">
      <p class="switch-backend-dialog__warning">
        {{ t('settings.items.agentSwitchBackendWarning') }}
      </p>

      <div v-if="loading" class="switch-backend-dialog__hint">{{ t('common.loading') }}</div>
      <div v-else-if="backends.length === 0" class="switch-backend-dialog__hint">
        {{ t('settings.items.agentSwitchBackendNoBackends') }}
      </div>

      <div v-else class="switch-backend-dialog__list settings-scroll-list">
        <label
          v-for="b in backends"
          :key="b.id"
          class="switch-backend-dialog__row"
          :class="{ 'switch-backend-dialog__row--current': b.id === currentBackend }"
        >
          <input
            type="radio"
            class="settings-item__choice"
            name="switch-backend"
            :value="b.id"
            :checked="selected === b.id"
            :disabled="b.id === currentBackend"
            @change="selected = b.id"
          />
          <span class="switch-backend-dialog__text">
            <span class="switch-backend-dialog__name">{{ b.name }}</span>
            <span v-if="b.specialty" class="switch-backend-dialog__desc">{{ b.specialty }}</span>
          </span>
          <span v-if="b.id === currentBackend" class="switch-backend-dialog__badge">
            {{ t('settings.items.agentSwitchBackendCurrent') }}
          </span>
        </label>
      </div>

      <div v-if="selected === CUSTOM_ACP" class="switch-backend-dialog__field">
        <label class="switch-backend-dialog__label">{{ t('settings.items.agentSwitchBackendCustom') }}</label>
        <input
          v-model="acpCommand"
          type="text"
          class="switch-backend-dialog__input"
          :placeholder="t('settings.items.agentSwitchBackendCustomPlaceholder')"
          @keydown.enter="submit"
        />
      </div>

      <div v-if="error" class="switch-backend-dialog__error">{{ error }}</div>
    </div>

    <template #footer>
      <button class="fbtn" @click="handleClose">{{ t('common.cancel') }}</button>
      <button
        class="fbtn fbtn-primary"
        :disabled="!canSubmit"
        @click="submit"
      >
        {{ t('settings.items.agentSwitchBackendConfirm') }}
      </button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { useBackendCatalog } from '@/composables/useBackendCatalog'
import '@/assets/modal-footer-btn.css'

const CUSTOM_ACP = 'custom-acp'

const props = defineProps<{
  open: boolean
  currentBackend: string
  errorMessage?: string
}>()

const emit = defineEmits<{
  close: []
  confirmed: [payload: { backend: string; acpCommand: string }]
}>()

const { t } = useI18n()
const { backends: catalog, loading, load } = useBackendCatalog()

const selected = ref('')
const acpCommand = ref('')
const error = ref('')

const backends = computed(() => {
  const list = catalog.value.map(b => ({ id: b.id, name: b.name, specialty: b.specialty }))
  // custom-acp has no registry spec, so it is not in the catalogue. It is a
  // first-class target: the user supplies the spawn command.
  if (!list.some(b => b.id === CUSTOM_ACP)) {
    list.push({ id: CUSTOM_ACP, name: t('settings.items.agentBackendCustom'), specialty: '' })
  }
  return list
})

const canSubmit = computed(() => {
  if (!selected.value || selected.value === props.currentBackend) return false
  if (selected.value === CUSTOM_ACP) return acpCommand.value.trim().length > 0
  return true
})

watch(() => props.open, (open) => {
  if (!open) return
  error.value = props.errorMessage ?? ''
  selected.value = ''
  acpCommand.value = ''
  void load()
}, { immediate: true })

watch(() => props.errorMessage, (msg) => {
  error.value = msg ?? ''
})

function submit() {
  if (!canSubmit.value) return
  error.value = ''
  emit('confirmed', { backend: selected.value, acpCommand: acpCommand.value.trim() })
}

function handleClose() {
  emit('close')
}
</script>

<style scoped>
.switch-backend-dialog__body {
  display: flex;
  flex-direction: column;
  gap: calc(10 * var(--dp));
  padding: calc(14 * var(--dp)) var(--space-7) var(--space-3);
}

.switch-backend-dialog__warning {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: 1.5;
  color: var(--text-secondary);
}

.switch-backend-dialog__list {
  display: flex;
  flex-direction: column;
  gap: calc(2 * var(--dp));
  max-height: 42vh;
}

.switch-backend-dialog__row {
  display: flex;
  align-items: center;
  gap: calc(8 * var(--dp));
  padding: calc(8 * var(--dp)) calc(10 * var(--dp));
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.switch-backend-dialog__row:hover {
  background: var(--bg-secondary);
}

.switch-backend-dialog__row--current {
  opacity: 0.55;
  cursor: default;
}

.switch-backend-dialog__text {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.switch-backend-dialog__name {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.switch-backend-dialog__desc {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.switch-backend-dialog__badge {
  margin-left: auto;
  font-size: var(--font-size-2xs);
  color: var(--text-secondary);
}

.switch-backend-dialog__field {
  display: flex;
  flex-direction: column;
  gap: calc(4 * var(--dp));
}

.switch-backend-dialog__label {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.switch-backend-dialog__input {
  width: 100%;
  box-sizing: border-box;
  padding: calc(7 * var(--dp)) calc(9 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
}

.switch-backend-dialog__hint {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.switch-backend-dialog__error {
  font-size: var(--font-size-sm);
  color: var(--danger-color, #d33);
}
</style>
