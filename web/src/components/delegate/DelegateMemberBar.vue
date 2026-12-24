<template>
  <div class="member-bar">
    <button v-if="member" type="button" class="member-settings" :title="label" @click="edit">
      <SlidersHorizontal :size="16" />
      <span>{{ label }}</span>
    </button>
    <span v-else>{{ t('delegate.memberSessionHint') }}</span>
    <span v-if="group?.paused" class="paused">{{ t('delegate.status.paused') }}</span>
    <button v-if="parent" type="button" class="fbtn" @click="emit('back', parent)">
      <CornerUpLeft :size="14" />{{ t('delegate.backToLead') }}
    </button>
    <BottomSheet v-if="draft" :open="true" auto :title="draft.name" :close-guard="saving" @close="draft = null">
      <div class="member-editor">
        <p>{{ t('delegate.sessionOnly') }}</p>
        <DelegateAgentFields :config="draft" fixed-agent />
        <DelegateBrief v-model="draft.brief" />
      </div>
      <template #footer>
        <button class="fbtn" type="button" :disabled="saving" @click="draft = null">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-primary" type="button" :disabled="saving" @click="save">{{ t('common.save') }}</button>
      </template>
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { CornerUpLeft, SlidersHorizontal } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import { useAgents } from '@/composables/useAgents'
import { useToast } from '@/composables/useToast'
import DelegateAgentFields from './DelegateAgentFields.vue'
import DelegateBrief from './DelegateBrief.vue'
import { updateMember, type Member, type SessionState } from './api'
import { settingsLabel } from './settings'
import '@/assets/meeting-form.css'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{ sessionId: string; parent: string; group: SessionState | null }>()
const emit = defineEmits<{ back: [id: string]; refresh: [] }>()
const { t } = useI18n()
const { getAgentModels, getAgentDefaultModelName } = useAgents()
const toast = useToast()
const member = computed(() => props.group?.members.find(m => m.sessionId === props.sessionId))
const draft = ref<Member | null>(null)
const saving = ref(false)
const label = computed(() => member.value ? settingsLabel(member.value, getAgentModels, getAgentDefaultModelName, t) : '')
let disposed = false
onBeforeUnmount(() => { disposed = true })

function edit() {
  if (member.value) draft.value = { ...member.value, configOptions: { ...member.value.configOptions } }
}

async function save() {
  if (!draft.value || saving.value) return
  saving.value = true
  try {
    await updateMember(props.parent, draft.value)
    if (!disposed) emit('refresh')
    draft.value = null
  } catch (err) {
    if (!disposed) toast.show(err instanceof Error ? err.message : String(err), { type: 'error' })
  }
  finally { saving.value = false }
}
</script>

<style scoped>
.member-bar, .member-settings {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.member-bar {
  flex: none;
  padding: var(--space-1) var(--chat-content-card-gutter);
  border-bottom: 1px solid var(--border-color);
}
.paused { flex: none; }
.member-bar .fbtn { margin-left: auto; flex: none; }
.member-settings {
  border: 0;
  background: transparent;
  min-height: calc(44 * var(--dp));
  cursor: pointer;
}
.member-settings:hover { color: var(--accent-color); }
.member-settings svg { flex: none; }
.member-settings span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.member-editor {
  min-height: 0;
  overflow-y: auto;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-4);
  padding: var(--space-4);
}
.member-editor p { margin: 0; font-size: var(--font-size-xs); color: var(--text-secondary); }
</style>
