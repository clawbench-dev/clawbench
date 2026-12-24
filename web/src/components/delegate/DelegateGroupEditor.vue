<template>
  <BottomSheet :open="true" auto :title="t(group ? 'delegate.editGroup' : 'delegate.newGroup')" :close-guard="busy" @close="emit('close')">
    <div class="delegate-editor">
      <label class="delegate-field">
        {{ t('delegate.groupName') }}
        <input v-model="draft.name" class="meeting-input" />
      </label>
      <DelegateBrief v-model="draft.rules" class="delegate-rules"
        :label="t('delegate.rules')" :placeholder="t('delegate.rulesPlaceholder')" />
      <div class="meeting-section">{{ t('delegate.lead') }}</div>
      <DelegateAgentFields :config="draft.lead" />
      <div class="delegate-approval" role="group" :aria-label="t('delegate.summary')">
        <span>{{ t('delegate.summary') }}</span>
        <button v-for="limit in [120, 300, 600]" :key="limit" type="button" class="fbtn"
          :class="{ 'is-selected': draft.summaryLimit === limit }" :aria-pressed="draft.summaryLimit === limit"
          @click="draft.summaryLimit = limit">{{ t('delegate.characters', { limit }) }}</button>
      </div>

      <template v-for="zone in zones" :key="zone">
        <div class="meeting-section delegate-section">
          <span>{{ t(`delegate.${zone}`) }}</span>
          <button type="button" class="fbtn" :disabled="!selectableAgents.length" @click="addMember(zone)">
            <Plus :size="14" />{{ t('delegate.addMember') }}
          </button>
        </div>
        <p v-if="zone === 'readonly'" class="meeting-hint">{{ t('delegate.readonlyHint') }}</p>
        <template v-for="(member, index) in draft.members" :key="index">
        <section v-if="member.zone === zone" class="delegate-member">
          <div class="delegate-member-name">
            <label class="delegate-field">
              {{ t('delegate.memberName') }}
              <input v-model="member.name" class="meeting-input" :aria-invalid="!!nameErrors[index]" />
            </label>
            <button type="button" class="icon-btn icon-btn--danger" :title="t('delegate.removeMember')" @click="draft.members.splice(index, 1)">
              <Trash2 :size="14" />
            </button>
          </div>
          <p v-if="nameErrors[index]" class="meeting-hint meeting-hint--required">{{ t(`delegate.${nameErrors[index]}`) }}</p>
          <DelegateAgentFields :config="member" @agent-change="(prev, next) => updateDefaultName(member, prev, next)" />
          <DelegateBrief v-model="member.brief" />
          <div v-if="zone === 'readonly'" class="delegate-uses">
            <label v-for="use in readonlyUses" :key="use" class="meeting-check">
              <input v-model="member.uses" type="checkbox" class="settings-item__choice" :value="use" />
              {{ t(`delegate.${use}`) }}
            </label>
            <span v-if="!member.uses.length" class="meeting-hint meeting-hint--required">{{ t('delegate.usesRequired') }}</span>
          </div>
        </section>
        </template>
      </template>
      <WarningBanner v-if="error" :title="t('delegate.operationFailed')" :text="error" />
    </div>
    <template #footer>
      <button v-if="group" type="button" class="fbtn fbtn-danger delegate-delete" :disabled="busy" @click="removeGroup">
        <Trash2 :size="14" />{{ t('common.delete') }}
      </button>
      <button type="button" class="fbtn" :disabled="busy" @click="emit('close')">{{ t('common.cancel') }}</button>
      <button type="button" class="fbtn fbtn-primary" :disabled="!valid || busy" @click="save">{{ t('common.save') }}</button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Plus, Trash2 } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import WarningBanner from '@/components/common/WarningBanner.vue'
import { useAgents } from '@/composables/useAgents'
import { useDialog } from '@/composables/useDialog'
import DelegateAgentFields from './DelegateAgentFields.vue'
import DelegateBrief from './DelegateBrief.vue'
import { defaultMemberName, memberNameError } from './memberNames'
import { deleteGroup, saveGroup, type Group, type GroupInput, type Member } from './api'
import '@/assets/meeting-form.css'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{ group: Group | null }>()
const emit = defineEmits<{ close: []; changed: [] }>()
const { t } = useI18n()
const { selectableAgents, getAgentName } = useAgents()
const dialog = useDialog()
const zones = ['execute', 'readonly'] as const
const readonlyUses = ['discuss', 'review'] as const
const firstAgent = () => selectableAgents.value[0]?.id || ''
const draft = reactive<GroupInput>(props.group
  ? { name: props.group.name, rules: props.group.rules ?? '', lead: { ...props.group.lead }, members: props.group.members.map(m => ({
    ...m, uses: [...m.uses], autoApprove: m.autoApprove ?? !props.group?.leadApproves,
  })), leadApproves: props.group.leadApproves, summaryLimit: props.group.summaryLimit || 300 }
  : { name: '', rules: '', lead: { agentId: firstAgent(), model: '', thinkingEffort: '' }, members: [], leadApproves: false, summaryLimit: 300 })
const busy = ref(false)
const error = ref('')
const nameErrors = computed(() => draft.members.map((m, i) =>
  memberNameError(m.name, draft.members.filter((_, j) => i !== j).map(other => other.name))))
const valid = computed(() => !!draft.name.trim() && !!draft.lead.agentId && draft.members.length > 0
  && !nameErrors.value.some(Boolean)
  && draft.members.every(m => m.agentId && (m.zone === 'execute' || m.uses.length > 0)))

function addMember(zone: Member['zone']) {
  const agent = selectableAgents.value[0]
  if (!agent) return
  draft.members.push({
    id: '', name: defaultMemberName(agent.name, draft.members.map(m => m.name)),
    zone, uses: zone === 'readonly' ? [...readonlyUses] : [], brief: '',
    agentId: agent.id, model: '', thinkingEffort: '', autoApprove: true,
  })
}

function updateDefaultName(member: Member, previous: string, next: string) {
  if (member.id) return
  const others = draft.members.filter(m => m !== member).map(m => m.name)
  if (member.name === defaultMemberName(getAgentName(previous), others)) {
    member.name = defaultMemberName(getAgentName(next), others)
  }
}

async function save() {
  if (!valid.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await saveGroup(props.group?.id || '', {
      ...draft, name: draft.name.trim(), members: draft.members.map(m => ({ ...m, name: m.name.trim() })),
    })
    emit('changed')
  } catch (err) {
    error.value = String(err instanceof Error ? err.message : err)
  } finally {
    busy.value = false
  }
}

async function removeGroup() {
  if (!props.group || busy.value) return
  if (!await dialog.confirm(t('delegate.deleteConfirm', { name: props.group.name }), { title: t('common.delete') })) return
  busy.value = true
  error.value = ''
  try {
    await deleteGroup(props.group.id)
    emit('changed')
  } catch (err) {
    error.value = String(err instanceof Error ? err.message : err)
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.delegate-editor {
  display: flex;
  flex-direction: column;
  overflow-y: auto;
  min-height: 0;
  gap: var(--space-4);
  padding: var(--space-4);
}
.delegate-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
  font-size: var(--font-size-sm);
}
.delegate-approval { flex-wrap: wrap; font-size: var(--font-size-sm); }
.delegate-approval span { margin-right: auto; }
.delegate-approval .is-selected { color: var(--accent-color); background: var(--bg-tertiary); font-weight: var(--font-weight-semibold); }
.delegate-section, .delegate-approval, .delegate-member-name, .delegate-uses {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}
.delegate-section {
  justify-content: space-between;
}
.delegate-member {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
}
.delegate-member-name .delegate-field {
  flex: 1;
  font-weight: var(--font-weight-semibold);
}
.delegate-uses {
  flex-wrap: wrap;
}
.delegate-delete {
  margin-right: auto;
}
.meeting-hint {
  margin: 0;
}
</style>
