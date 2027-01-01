<template>
  <!-- HTTPS certificate, one level down. The body is the same TlsCertPanel the
       安全 page used to render inline, plus the certificate directory field —
       that field is a server setting (needs a restart), so it is edited here
       next to the certificate it belongs to. -->
  <BottomSheet
    :open="open"
    :title="t('settings.items.tlsSection')"
    auto
    @close="emit('close')"
  >
    <div class="tls-drawer">
      <!-- `v-if="open"`: the panel loads the certificate status on mount, so
           remounting per opening is what keeps the status fresh. -->
      <template v-if="open">
        <TlsCertPanel />

        <div class="tls-drawer__dir">
          <label class="tls-drawer__label" for="tls-drawer-cert-dir">
            {{ t('settings.items.tlsCertDir') }}
          </label>
          <p class="tls-drawer__hint">{{ t('settings.items.tlsCertDirDesc') }}</p>
          <div class="tls-drawer__row">
            <input
              id="tls-drawer-cert-dir"
              class="tls-drawer__input"
              type="text"
              spellcheck="false"
              :value="dirDraft"
              :disabled="saving"
              @input="dirDraft = ($event.target as HTMLInputElement).value"
            />
            <button
              class="fbtn fbtn-primary"
              type="button"
              data-action="tls-dir-save"
              :disabled="saving || !dirty"
              @click="saveDir"
            >{{ t('common.save') }}</button>
          </div>
        </div>
      </template>
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" data-action="tls-drawer-done" @click="emit('close')">
        {{ t('common.close') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import TlsCertPanel from './TlsCertPanel.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{ open: boolean }>()

const emit = defineEmits<{
  close: []
  /** The directory was saved and the server wants a restart to apply it. */
  restartNeeded: [fields: string[]]
}>()

const { t } = useI18n()
const toast = useToast()
const { getServerValueWithDefault, setServerValue } = useSettingsConfig()

const dirDraft = ref('')
const saving = ref(false)
const savedDir = ref('')

const dirty = computed(() => dirDraft.value !== savedDir.value)

// Load the stored directory when the sheet opens (and when the page moves to a
// different value underneath it). A failed save rolls the store back, so the
// draft is re-read from the store on the next open.
watch(
  () => props.open,
  (open) => {
    if (!open) return
    savedDir.value = String(getServerValueWithDefault('tls.cert_dir') ?? '')
    dirDraft.value = savedDir.value
  },
  { immediate: true },
)

async function saveDir() {
  if (saving.value || !dirty.value) return
  saving.value = true
  try {
    const result = await setServerValue('tls.cert_dir', dirDraft.value)
    savedDir.value = dirDraft.value
    if (result.needsRestart && result.changedColdFields.length > 0) {
      emit('restartNeeded', result.changedColdFields)
    }
    for (const warning of result.warnings ?? []) {
      toast.show(warning, { icon: 'warning', type: 'error', duration: 8000 })
    }
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    // The store rolled itself back; show what is actually stored.
    dirDraft.value = savedDir.value
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.tls-drawer {
  display: flex;
  flex-direction: column;
}

.tls-drawer__dir {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5) var(--space-7) var(--space-6);
  border-top: 1px solid var(--border-color);
}

.tls-drawer__label {
  font-size: var(--font-size-md);
  color: var(--text-primary);
}

.tls-drawer__hint {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  color: var(--text-muted);
}

.tls-drawer__row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}

.tls-drawer__input {
  flex: 1;
  min-width: 0;
  padding: var(--space-2) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: var(--font-size-lg);
}

.tls-drawer__input:focus {
  outline: none;
  border-color: var(--accent-color);
}

.tls-drawer__input:disabled {
  opacity: var(--opacity-disabled);
}
</style>
