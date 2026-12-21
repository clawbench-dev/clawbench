<template>
  <div class="create-agent-wizard">
    <!-- 三步：选 Harness → 起名 → 高级项（可整步跳过）。 -->
    <div class="create-agent-wizard__steps">
      <span
        v-for="(label, i) in stepLabels"
        :key="i"
        class="create-agent-wizard__step"
        :class="{
          'create-agent-wizard__step--active': step === i,
          'create-agent-wizard__step--done': step > i,
        }"
      >{{ i + 1 }}. {{ label }}</span>
    </div>

    <!-- 第 1 步：选 Harness -->
    <div v-if="step === 0" class="create-agent-wizard__body">
      <div v-if="harnesses.length === 0" class="create-agent-wizard__empty">
        {{ t('settings.items.harnessNoHarnesses') }}
      </div>
      <div
        v-for="h in harnesses"
        :key="h.id"
        class="create-agent-wizard__harness"
        :class="{
          'create-agent-wizard__harness--selected': pickedHarnessId === h.id,
          'create-agent-wizard__harness--disabled': !h.detected,
        }"
        :data-harness="h.id"
        @click="pickHarness(h)"
      >
        <AgentIcon :backend="h.vendor" :name="h.name" size="md" />
        <div class="create-agent-wizard__harness-text">
          <span class="create-agent-wizard__harness-name">{{ h.name }}</span>
          <span class="create-agent-wizard__harness-vendor">
            {{ h.vendor }} · {{ h.detected ? t('settings.items.harnessDetected') : t('settings.items.harnessNotDetected') }}
          </span>
        </div>
      </div>
    </div>

    <!-- 第 2 步：起名 / 专长 -->
    <div v-else-if="step === 1" class="create-agent-wizard__body">
      <label class="create-agent-wizard__field">
        <span>{{ t('settings.items.createAgentName') }}</span>
        <input
          v-model="name"
          type="text"
          data-field="name"
          :placeholder="t('settings.items.createAgentNamePlaceholder')"
        />
      </label>
      <label class="create-agent-wizard__field">
        <span>{{ t('settings.items.createAgentSpecialty') }}</span>
        <input
          v-model="specialty"
          type="text"
          data-field="specialty"
          :placeholder="t('settings.items.createAgentSpecialtyPlaceholder')"
        />
      </label>
    </div>

    <!-- 第 3 步：高级项（可跳过） -->
    <div v-else class="create-agent-wizard__body">
      <div class="create-agent-wizard__advanced-hint">{{ t('settings.items.createAgentAdvancedHint') }}</div>
      <div class="create-agent-wizard__advanced-list">
        <span>{{ t('settings.items.createAgentAdvancedSkills') }}</span>
        <span>{{ t('settings.items.createAgentAdvancedMcp') }}</span>
        <span>{{ t('settings.items.createAgentAdvancedKb') }}</span>
        <span>{{ t('settings.items.createAgentAdvancedTools') }}</span>
      </div>
    </div>

    <div v-if="error" class="create-agent-wizard__error">{{ error }}</div>

    <div class="create-agent-wizard__actions">
      <button v-if="step > 0" class="fbtn" type="button" data-action="wizard-back" @click="step--">
        {{ t('settings.items.createAgentBack') }}
      </button>
      <button
        v-if="step === 2"
        class="fbtn"
        type="button"
        data-action="wizard-skip"
        @click="submit"
      >
        {{ t('settings.items.createAgentSkip') }}
      </button>
      <button
        v-if="step < 2"
        class="fbtn fbtn--primary"
        type="button"
        data-action="wizard-next"
        :disabled="!canAdvance"
        @click="step++"
      >
        {{ t('settings.items.createAgentNext') }}
      </button>
      <button
        v-else
        class="fbtn fbtn--primary"
        type="button"
        data-action="wizard-submit"
        :disabled="submitting"
        @click="submit"
      >
        {{ t('settings.items.createAgentCreate') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiPost } from '@/utils/api'
import { useHarnesses, type HarnessRecord } from '@/composables/useHarnesses'
import { useAgents } from '@/composables/useAgents'
import { useToast } from '@/composables/useToast'
import AgentIcon from '@/components/common/AgentIcon.vue'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  /** Harness preselected from the "创建智能体" row button. */
  harnessId?: string
}>()

const emit = defineEmits<{
  /** The agent was created: the parent navigates to its detail page. */
  created: [agentId: string]
  /** Cancel / leave the wizard. */
  cancel: []
}>()

const { t } = useI18n()
const toast = useToast()
const { harnesses, loadHarnesses } = useHarnesses()
const { loadAgents } = useAgents()

const step = ref(0)
const pickedHarnessId = ref(props.harnessId || '')
const name = ref('')
const specialty = ref('')
const error = ref('')
const submitting = ref(false)

const stepLabels = computed(() => [
  t('settings.items.createAgentStepHarness'),
  t('settings.items.createAgentStepName'),
  t('settings.items.createAgentStepAdvanced'),
])

/** Step 1 needs a harness; step 2 needs a name. */
const canAdvance = computed(() => {
  if (step.value === 0) return !!pickedHarnessId.value
  if (step.value === 1) return name.value.trim().length > 0
  return true
})

function pickHarness(h: HarnessRecord) {
  if (!h.detected) return
  pickedHarnessId.value = h.id
}

async function submit() {
  error.value = ''
  if (!pickedHarnessId.value || !name.value.trim()) return
  submitting.value = true
  try {
    const created = await apiPost<{ id?: string }>('/api/agents', {
      harness_id: pickedHarnessId.value,
      name: name.value.trim(),
      specialty: specialty.value.trim(),
    })
    await loadAgents(true)
    const id = created?.id || ''
    if (id) emit('created', id)
    else emit('cancel')
  } catch (err) {
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    switch (msgKey) {
      case 'AgentNameTaken':
        error.value = t('settings.items.agentCopyNameTaken')
        return
      case 'AgentNameReserved':
        error.value = t('settings.items.agentNameReserved')
        return
      case 'InvalidAgentName':
        error.value = t('settings.items.agentCreateAcpInvalidName')
        return
      default:
        toast.show(t('settings.items.createAgentFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    }
  } finally {
    submitting.value = false
  }
}

onMounted(() => {
  void loadHarnesses(true)
  // A preselected harness skips step 1 — the user came here from that row.
  if (props.harnessId) step.value = 1
})
</script>

<style scoped>
.create-agent-wizard {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.create-agent-wizard__steps {
  display: flex;
  gap: 12px;
  font-size: 12px;
  color: var(--text-muted);
}

.create-agent-wizard__step--active {
  color: var(--text-primary);
  font-weight: 500;
}

.create-agent-wizard__step--done {
  color: var(--accent);
}

.create-agent-wizard__body {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.create-agent-wizard__harness {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: 8px;
  cursor: pointer;
}

.create-agent-wizard__harness--selected {
  border-color: var(--accent);
  background: var(--bg-hover);
}

.create-agent-wizard__harness--disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.create-agent-wizard__harness-text {
  display: flex;
  flex-direction: column;
}

.create-agent-wizard__harness-name {
  font-weight: 500;
}

.create-agent-wizard__harness-vendor {
  font-size: 12px;
  color: var(--text-muted);
}

.create-agent-wizard__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 13px;
}

.create-agent-wizard__error {
  color: var(--danger);
  font-size: 12px;
}

.create-agent-wizard__actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
