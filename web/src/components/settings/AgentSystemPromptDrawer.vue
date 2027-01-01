<template>
  <!-- The agent's extra system prompt, one level down.

       It was an inline multi-line field on the settings page: once a user wrote
       a real prompt into it, the field alone pushed the rest of the page below
       the fold. The row now states whether anything is set; editing happens in
       the room a real prompt needs. -->
  <BottomSheet
    :open="open"
    :title="t('settings.items.agentSystemPrompt')"
    auto
    @close="emit('close')"
  >
    <div class="agent-prompt">
      <p class="agent-prompt__desc">{{ t('settings.items.agentSystemPromptDesc') }}</p>
      <!-- An app-provided agent's persona is owned by the app; the field is
           readable but not editable, and says where it comes from. -->
      <p class="agent-prompt__note">
        {{ managed ? t('settings.items.agentAppManagedDesc') : t('settings.items.agentSystemPromptNote') }}
      </p>
      <textarea
        class="agent-prompt__input"
        data-role="agent-system-prompt-input"
        rows="10"
        :value="draft"
        :readonly="managed"
        :disabled="saving"
        :aria-label="t('settings.items.agentSystemPrompt')"
        @input="draft = ($event.target as HTMLTextAreaElement).value"
      ></textarea>
      <!-- The caution only shows where it can be acted on. -->
      <p v-if="!managed" class="agent-prompt__warning">
        {{ t('settings.items.agentSystemPromptWarning') }}
      </p>
      <div v-if="error" class="agent-prompt__error">{{ error }}</div>
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" @click="emit('close')">{{ t('common.cancel') }}</button>
      <button
        v-if="!managed"
        type="button"
        class="fbtn fbtn--lg fbtn-primary"
        data-action="system-prompt-save"
        :disabled="saving || !dirty"
        @click="save"
      >{{ t('common.save') }}</button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  open: boolean
  agent: {
    id: string
    customSystemPrompt?: string
    sourceApp?: string
  } | null
}>()

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const { patchAgentField } = useSettingsConfig()

const managed = computed(() => !!props.agent?.sourceApp)

const draft = ref('')
const error = ref('')
const saving = ref(false)
const dirty = computed(() => draft.value !== (props.agent?.customSystemPrompt ?? ''))

// Load the current text on open (and when the page moves to another agent while
// the sheet is up). Watching the text itself would throw away what the user is
// typing the moment the record is re-read from the server.
watch(
  () => [props.open, props.agent?.id] as const,
  ([open]) => {
    if (!open) return
    draft.value = props.agent?.customSystemPrompt ?? ''
    error.value = ''
  },
  { immediate: true },
)

async function save() {
  const a = props.agent
  if (!a || saving.value || !dirty.value) return
  saving.value = true
  error.value = ''
  try {
    // The user's own text is the only prompt value stored; the shared prefix is
    // composed at runtime and never round-trips through the client.
    await patchAgentField(a.id, 'custom_system_prompt', draft.value)
    emit('close')
  } catch (err) {
    error.value = err instanceof Error && err.message ? err.message : t('settings.saveFailed')
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.agent-prompt {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-6) var(--space-7);
}

.agent-prompt__desc {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}

.agent-prompt__note {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-snug);
  color: var(--text-muted);
}

.agent-prompt__input {
  width: 100%;
  min-height: calc(160 * var(--dp));
  padding: var(--space-4) var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-family: inherit;
  font-size: var(--font-size-lg);
  line-height: var(--line-height-normal);
  outline: none;
  resize: vertical;
}

.agent-prompt__input:focus {
  border-color: var(--accent-color);
}

.agent-prompt__input:disabled {
  opacity: var(--opacity-disabled);
}

.agent-prompt__warning {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-snug);
  color: var(--text-muted);
}

.agent-prompt__error {
  font-size: var(--font-size-sm);
  color: var(--color-red);
}
</style>
