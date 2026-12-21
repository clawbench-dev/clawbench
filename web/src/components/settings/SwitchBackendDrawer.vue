<template>
  <BottomSheet
    :open="open"
    :title="t('settings.items.agentSwitchBackendTitle')"
    auto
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
        <!-- One row per HARNESS instance, not per vendor: a vendor can have
             several (the scanned default plus user-added ones with their own
             command), and only the instance is a real switch target. -->
        <label
          v-for="b in backends"
          :key="b.id"
          class="switch-backend-dialog__row"
          :class="{
            'switch-backend-dialog__row--current': b.id === currentHarnessId,
            'switch-backend-dialog__row--missing': !b.detected,
          }"
        >
          <input
            type="radio"
            class="settings-item__choice"
            name="switch-backend"
            :value="b.id"
            :checked="selected === b.id"
            :disabled="b.id === currentHarnessId || !b.detected"
            @change="selected = b.id"
          />
          <AgentIcon :backend="b.vendor" size="lg" />
          <span class="switch-backend-dialog__text">
            <span class="switch-backend-dialog__name">{{ b.name }}</span>
            <span v-if="b.specialty" class="switch-backend-dialog__desc">{{ b.specialty }}</span>
          </span>
          <span v-if="b.id === currentHarnessId" class="switch-backend-dialog__badge">
            {{ t('settings.items.agentSwitchBackendCurrent') }}
          </span>
          <span v-else-if="!b.detected" class="switch-backend-dialog__badge">
            {{ t('settings.items.harnessNotDetected') }}
          </span>
        </label>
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
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AgentIcon from '@/components/common/AgentIcon.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import { useHarnesses } from '@/composables/useHarnesses'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  open: boolean
  /** The agent's current harness id — that row is shown as "current". */
  currentHarnessId: string
  errorMessage?: string
}>()

const emit = defineEmits<{
  close: []
  confirmed: [payload: { harnessId: string }]
}>()

const { t } = useI18n()
const { harnesses, loadHarnesses } = useHarnesses()

const selected = ref('')
const error = ref('')
const loading = ref(false)

/** Every harness instance, in the server's own order. */
const backends = computed(() =>
  harnesses.value.map(h => ({
    id: h.id,
    vendor: h.vendor,
    name: h.name,
    specialty: h.specialty || '',
    // A harness whose CLI was not found cannot run anything: it is listed (so
    // the user can see it exists) but cannot be picked.
    detected: h.detected,
  })),
)

const canSubmit = computed(() => {
  if (!selected.value || selected.value === props.currentHarnessId) return false
  return true
})

watch(() => props.open, async (open) => {
  if (!open) return
  error.value = props.errorMessage ?? ''
  selected.value = ''
  loading.value = true
  try {
    await loadHarnesses(true)
  } finally {
    loading.value = false
  }
}, { immediate: true })

watch(() => props.errorMessage, (msg) => {
  error.value = msg ?? ''
})

function submit() {
  if (!canSubmit.value) return
  error.value = ''
  emit('confirmed', { harnessId: selected.value })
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

/* The backend's own mark, so a row is recognisable at a glance. AgentIcon
   already sizes itself; only the flex shrink needs pinning. */
.switch-backend-dialog__row :deep(.agent-icon-svg),
.switch-backend-dialog__row :deep(.agent-icon-img),
.switch-backend-dialog__row :deep(.agent-icon-initial) {
  flex-shrink: 0;
}

.switch-backend-dialog__row:hover {
  background: var(--bg-secondary);
}

.switch-backend-dialog__row--current {
  opacity: 0.55;
  cursor: default;
}

/* A harness whose CLI was not found: visible (so the user knows it is there)
   but not selectable. */
.switch-backend-dialog__row--missing {
  opacity: 0.55;
  cursor: not-allowed;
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

.switch-backend-dialog__hint {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.switch-backend-dialog__error {
  font-size: var(--font-size-sm);
  color: var(--color-red);
}
</style>
