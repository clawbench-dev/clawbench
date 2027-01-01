<template>
  <ModalDialog :open="open" :title="editingCommand ? t('terminal.editCommand') : t('terminal.addCommand')" @close="$emit('close')">
    <template #header>
      <span class="modal-header-icon">
        <PencilIcon v-if="editingCommand" :size="16" />
        <PlusIcon v-else :size="16" />
      </span>
      <span class="modal-title">{{ editingCommand ? t('terminal.editCommand') : t('terminal.addCommand') }}</span>
    </template>

    <div class="qce-edit-content">
      <div class="form-group">
        <label class="form-label">{{ t('terminal.commandLabel') }} <span class="required">*</span></label>
        <input type="text" class="form-input" v-model="form.label" :placeholder="t('terminal.commandLabel')" />
      </div>
      <div class="form-group">
        <label class="form-label">{{ t('terminal.commandText') }} <span class="required">*</span></label>
        <textarea class="form-input form-textarea" v-model="form.command" :placeholder="t('terminal.commandText')" rows="4" />
      </div>
      <div v-if="formError" class="form-error">{{ formError }}</div>

      <CheckboxRow :model-value="form.hidden" @update:model-value="(v) => (form.hidden = v)">
        {{ t('terminal.commandHidden') }}
      </CheckboxRow>
      <CheckboxRow :model-value="form.auto_execute" @update:model-value="(v) => (form.auto_execute = v)">
        {{ t('terminal.commandAutoExecute') }}
      </CheckboxRow>
      <div v-if="form.auto_execute && hasExistingAutoExec" class="form-hint">{{ t('terminal.autoExecuteWarning') }}</div>
      <div class="form-group">
        <label class="form-label">{{ t('terminal.commandScopeLabel') }}</label>
        <div class="scope-row">
          <ScopeBadge
            data-role="quick-command-scope-toggle"
            :scope="form.project_only ? 'project' : 'global'"
            :hint="form.project_only ? t('terminal.commandScopeProjectHint') : t('terminal.commandScopeGlobalHint')"
            interactive
            size="md"
            @click="form.project_only = !form.project_only"
          />
        </div>
      </div>
    </div>

    <template #footer>
      <button class="fbtn fbtn--lg" @click="$emit('close')">{{ t('common.cancel') }}</button>
      <button class="fbtn fbtn--lg fbtn-primary" :disabled="saving" @click="saveCommand"><LoadingIndicator v-if="saving" size="sm" inline /><span v-else>{{ t('common.save') }}</span></button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import CheckboxRow from '@/components/common/CheckboxRow.vue'
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { PencilIcon, PlusIcon } from 'lucide-vue-next'
import '@/assets/form-controls.css'
import { useQuickCommands, type QuickCommand } from '@/composables/useQuickCommands'
import { useToast } from '@/composables/useToast'

const props = defineProps<{
  open: boolean
  editingCommand: QuickCommand | null
}>()

const emit = defineEmits<{
  close: []
  saved: []
}>()

const { t } = useI18n()
const toast = useToast()
const { commands, addCommand, updateCommand } = useQuickCommands()

const form = ref({ label: '', command: '', hidden: false, auto_execute: false, project_only: false })
const formError = ref('')
const saving = ref(false)

// Whether another command already has auto_execute (for warning)
const hasExistingAutoExec = computed(() => {
  if (!props.editingCommand) {
    return commands.value.some(c => c.auto_execute)
  }
  return commands.value.some(c => c.auto_execute && c.id !== props.editingCommand!.id)
})

// Reset form when dialog opens
watch(() => props.open, (isOpen) => {
  if (isOpen) {
    if (props.editingCommand) {
      form.value = {
        label: props.editingCommand.label,
        command: props.editingCommand.command,
        hidden: props.editingCommand.hidden,
        auto_execute: props.editingCommand.auto_execute,
        project_only: props.editingCommand.project_only,
      }
    } else {
      form.value = { label: '', command: '', hidden: false, auto_execute: false, project_only: false }
    }
    formError.value = ''
  }
})

async function saveCommand() {
  const label = form.value.label.trim()
  const command = form.value.command.trim()
  if (!label || !command) {
    formError.value = t('terminal.commandRequired')
    return
  }
  formError.value = ''
  saving.value = true

  try {
    let ok: boolean
    if (props.editingCommand) {
      ok = await updateCommand(props.editingCommand.id, { label, command, hidden: form.value.hidden, auto_execute: form.value.auto_execute, project_only: form.value.project_only })
    } else {
      ok = await addCommand({ label, command, hidden: form.value.hidden, auto_execute: form.value.auto_execute, project_only: form.value.project_only })
    }

    if (ok) {
      toast.show(t('terminal.commandSaved'), { icon: 'save', type: 'success' })
      emit('saved')
    } else {
      formError.value = t('terminal.saveFailed')
    }
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.scope-row { display: flex; align-items: center; }
</style>
