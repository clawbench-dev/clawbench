<template>
  <ModalDialog :open="open" :title="editingItem ? t('chat.quickSend.editItem') : t('chat.quickSend.addItem')" @close="$emit('close')">
    <template #header>
      <span class="modal-header-icon">
        <PencilIcon v-if="editingItem" :size="16" />
        <PlusIcon v-else :size="16" />
      </span>
      <span class="modal-title">{{ editingItem ? t('chat.quickSend.editItem') : t('chat.quickSend.addItem') }}</span>
    </template>

    <div class="qse-edit-content">
      <div class="form-group">
        <label class="form-label">{{ t('chat.quickSend.itemLabel') }} <span class="required">*</span></label>
        <input type="text" class="form-input" v-model="form.label" :placeholder="t('chat.quickSend.itemLabel')" />
      </div>
      <div class="form-group">
        <label class="form-label">{{ t('chat.quickSend.itemCommand') }} <span class="required">*</span></label>
        <textarea class="form-input form-textarea" v-model="form.command" :placeholder="t('chat.quickSend.itemCommand')" rows="8" style="min-height: calc(160 * var(--dp))" />
      </div>
      <div class="form-group">
        <label class="form-label">{{ t('chat.quickSend.scopeLabel') }}</label>
        <div class="scope-row">
          <ScopeBadge
            data-role="quick-send-scope-toggle"
            :scope="form.project_only ? 'project' : 'global'"
            :hint="form.project_only ? t('chat.quickSend.scopeProjectHint') : t('chat.quickSend.scopeGlobalHint')"
            interactive
            size="md"
            @click="form.project_only = !form.project_only"
          />
        </div>
      </div>
      <div v-if="formError" class="form-error">{{ formError }}</div>
    </div>

    <template #footer>
      <button class="fbtn fbtn--lg" @click="$emit('close')">{{ t('common.cancel') }}</button>
      <button class="fbtn fbtn--lg fbtn-primary" :disabled="saving" @click="saveItem"><LoadingIndicator v-if="saving" size="sm" inline /><span v-else>{{ t('common.save') }}</span></button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { PencilIcon, PlusIcon } from 'lucide-vue-next'
import { useQuickSend, type QuickSendItem } from '@/composables/useQuickSend'
import { useToast } from '@/composables/useToast'
import '@/assets/form-controls.css'
import { validateQuickSendForm } from '@/utils/quickSendValidation.ts'

const props = defineProps<{
  open: boolean
  editingItem: QuickSendItem | null
  initialValues?: { label: string; command: string }
}>()
const emit = defineEmits<{
  close: []
  saved: []
}>()

const { t } = useI18n()
const toast = useToast()
const { addItem, updateItem } = useQuickSend()

const form = ref({ label: '', command: '', project_only: false })
const formError = ref('')
const saving = ref(false)

// Reset form when dialog opens
watch(() => props.open, (isOpen) => {
  if (isOpen) {
    if (props.editingItem) {
      form.value = { label: props.editingItem.label, command: props.editingItem.command, project_only: props.editingItem.project_only }
    } else if (props.initialValues) {
      form.value = { label: props.initialValues.label, command: props.initialValues.command, project_only: false }
    } else {
      form.value = { label: '', command: '', project_only: false }
    }
    formError.value = ''
  }
})

async function saveItem() {
  const label = form.value.label.trim()
  const command = form.value.command.trim()
  const error = validateQuickSendForm({ label, command })
  if (error) {
    formError.value = t(error)
    return
  }
  formError.value = ''
  saving.value = true

  try {
    let ok: boolean
    if (props.editingItem) {
      ok = await updateItem(props.editingItem.id, { label, command, project_only: form.value.project_only })
    } else {
      ok = await addItem({ label, command, project_only: form.value.project_only })
    }

    if (ok) {
      toast.show(t('chat.quickSend.itemSaved'), { icon: 'success', type: 'success' })
      emit('saved')
    } else {
      formError.value = t('chat.quickSend.saveFailed')
    }
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.scope-row { display: flex; align-items: center; }
</style>
