<template>
  <aside class="wf-inspector">
    <div class="wf-inspector-head">
      <span class="wf-inspector-title">
        <component :is="node.type === 'script' ? TerminalSquare : Bot" :size="14" />
        {{ node.type === 'script' ? t('workflow.node.typeScript') : t('workflow.node.typeAgent') }}
      </span>
      <button class="wf-inspector-delete" :title="t('workflow.node.delete')" @click="$emit('delete')">
        <Trash2 :size="14" />
      </button>
    </div>

    <div v-if="runStatus && runStatus !== 'pending'" class="wf-inspector-run" :data-tone="runStatusTone(runStatus)">
      {{ t('workflow.node.runStatusJoin', { label: t('workflow.node.runStatus'), status: t(`workflow.status.${runStatusKey(runStatus)}`) }) }}
    </div>

    <div class="wf-field">
      <label class="wf-label">{{ t('workflow.node.name') }}</label>
      <input v-model="node.name" class="wf-input" :disabled="readonly" :placeholder="t('workflow.node.namePlaceholder')" />
    </div>

    <template v-if="node.type === 'agent'">
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.agent') }} <span class="wf-required">*</span></label>
        <MenuSelect
          :model-value="node.agentId || ''"
          :options="agentOptions"
          block
          :disabled="readonly"
          :placeholder="t('workflow.node.selectAgent')"
          @update:model-value="onAgentChange"
        />
      </div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.model') }}</label>
        <MenuSelect
          :model-value="node.model || ''"
          :options="modelOptions"
          block
          :disabled="readonly || !node.agentId"
          :placeholder="t('workflow.node.defaultModel')"
          @update:model-value="(v: unknown) => (node.model = String(v))"
        />
      </div>

      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.prompt') }} <span class="wf-required">*</span></label>
        <textarea ref="promptEl" v-model="node.prompt" class="wf-textarea wf-textarea-prompt" :disabled="readonly" rows="8"></textarea>
        <div class="wf-var-bar">
          <span class="wf-var-hint">{{ t('workflow.node.vars') }}</span>
          <button type="button" class="wf-var-btn" :disabled="readonly" @click="insertVar('{{input}}')">input</button>
          <button type="button" class="wf-var-btn" :disabled="readonly" @click="insertVar('{{prev}}')">prev</button>
          <MenuSelect
            v-if="prevNodeOptions.length"
            :model-value="''"
            :options="prevNodeOptions"
            :disabled="readonly"
            :placeholder="t('workflow.node.insertStepVar')"
            @update:model-value="(v: unknown) => insertStepVar(String(v))"
          />
        </div>
      </div>

      <label class="wf-switch-row">
        <span class="wf-switch">
          <input v-model="node.allowQuestion" type="checkbox" :disabled="readonly" />
          <span class="wf-switch-track"></span>
        </span>
        <span class="wf-switch-label">{{ t('workflow.node.allowQuestion') }}</span>
      </label>
      <p class="wf-hint">{{ t('workflow.node.allowQuestionHint') }}</p>

      <!-- 入口澄清：一般只开在第一步。开了它就不需要运行前填输入，开跑先聊。 -->
      <label class="wf-switch-row">
        <span class="wf-switch">
          <input v-model="node.clarify" type="checkbox" :disabled="readonly" data-role="node-clarify" />
          <span class="wf-switch-track"></span>
        </span>
        <span class="wf-switch-label">{{ t('workflow.node.clarify') }}</span>
      </label>
      <p class="wf-hint">{{ t('workflow.node.clarifyHint') }}</p>
    </template>

    <template v-else>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.scriptLanguage') }} <span class="wf-required">*</span></label>
        <SegmentedTabs
          :model-value="node.scriptLanguage || 'shell'"
          :options="[
            { value: 'shell', label: 'Shell' },
            { value: 'python', label: 'Python' },
          ]"
          @update:model-value="(v: string) => (node.scriptLanguage = v as 'shell' | 'python')"
        />
      </div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.script') }} <span class="wf-required">*</span></label>
        <textarea v-model="node.script" class="wf-textarea wf-textarea-script" :disabled="readonly" rows="6" spellcheck="false"></textarea>
        <p class="wf-hint wf-hint-warn">{{ t('workflow.node.scriptWarning') }}</p>
      </div>
    </template>

    <!-- 通用执行设置 -->
    <div class="wf-section-title">{{ t('workflow.node.execSection') }}</div>
    <div class="wf-grid-2">
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.timeoutSec') }}</label>
        <input v-model.number="node.timeoutSec" type="number" class="wf-input" min="60" max="7200" :disabled="readonly" />
      </div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.maxRetries') }}</label>
        <input v-model.number="node.maxRetries" type="number" class="wf-input" min="0" max="5" :disabled="readonly" />
      </div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.retryDelaySec') }}</label>
        <input v-model.number="node.retryDelaySec" type="number" class="wf-input" min="0" max="60" :disabled="readonly" />
      </div>
    </div>

    <!-- 确认点（只对 agent 节点） -->
    <template v-if="node.type === 'agent'">
      <label class="wf-switch-row wf-switch-row-section">
        <span class="wf-switch">
          <input v-model="node.confirm.enabled" type="checkbox" :disabled="readonly" />
          <span class="wf-switch-track"></span>
        </span>
        <span class="wf-switch-label">{{ t('workflow.node.confirm') }}</span>
      </label>
      <template v-if="node.confirm.enabled">
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.rejectTo') }}</label>
          <MenuSelect
            :model-value="node.confirm.rejectTo || ''"
            :options="rejectTargetOptions"
            block
            :disabled="readonly"
            :placeholder="t('workflow.node.rejectToPlaceholder')"
            @update:model-value="(v: unknown) => (node.confirm.rejectTo = String(v))"
          />
        </div>
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.maxReworks') }}</label>
          <input v-model.number="node.confirm.maxReworks" type="number" class="wf-input" min="0" max="5" :disabled="readonly" />
        </div>
      </template>
    </template>
  </aside>
</template>

<script setup lang="ts">
/**
 * Right-hand panel for the selected node.
 *
 * Edits the node's `data` object in place (the canvas owns the nodes array and
 * tracks dirtiness from a deep watch), so there is no local copy that can drift
 * from what is drawn.
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bot, TerminalSquare, Trash2 } from 'lucide-vue-next'
import MenuSelect from '@/components/common/MenuSelect.vue'
import SegmentedTabs from '@/components/common/SegmentedTabs.vue'
import { useAgents } from '@/composables/useAgents'
import { runStatusKey, runStatusTone } from './api'
import type { FlowNodeData } from './graphAdapter'

const props = defineProps<{
  node: FlowNodeData
  /** 上游 agent 节点（打回目标只能从这里选）。 */
  upstreamAgents: Array<{ id: string; name: string }>
  /** `{{step:id}}` 变量可引用的前序节点。 */
  prevNodes: Array<{ id: string; name: string }>
  readonly: boolean
  runStatus?: string
}>()

defineEmits<{ delete: [] }>()

const { t } = useI18n()
const { selectableAgents, getAgentModels } = useAgents()

const promptEl = ref<HTMLTextAreaElement | null>(null)

const agentOptions = computed(() =>
  (selectableAgents.value as Array<{ id: string; name: string }>).map((a) => ({ value: a.id, label: a.name })),
)

const modelOptions = computed(() => {
  if (!props.node.agentId) return []
  const models = getAgentModels(props.node.agentId) as Array<{ id: string; name: string }>
  return models.map((m) => ({ value: m.id, label: m.name }))
})

const rejectTargetOptions = computed(() => props.upstreamAgents.map((n) => ({ value: n.id, label: n.name })))
const prevNodeOptions = computed(() => props.prevNodes.map((n) => ({ value: n.id, label: n.name })))

function onAgentChange(v: unknown) {
  props.node.agentId = String(v)
  // A model belongs to its agent; keeping the old id would silently pin a model
  // the new agent does not have.
  props.node.model = ''
}

function insertVar(token: string) {
  insertText(token)
}

function insertStepVar(nodeId: string) {
  insertText(`{{step:${nodeId}}}`)
}

function insertText(text: string) {
  const el = promptEl.value
  const cur = props.node.prompt ?? ''
  if (!el) {
    props.node.prompt = cur + text
    return
  }
  const start = el.selectionStart ?? cur.length
  const end = el.selectionEnd ?? cur.length
  props.node.prompt = cur.slice(0, start) + text + cur.slice(end)
  requestAnimationFrame(() => {
    const pos = start + text.length
    el.focus()
    el.setSelectionRange(pos, pos)
  })
}

</script>

<style scoped>
.wf-inspector {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  overflow-y: auto;
  height: 100%;
}

.wf-inspector-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.wf-inspector-title {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.wf-inspector-delete {
  border: none;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
}

.wf-inspector-delete:hover {
  color: var(--color-danger, #d33);
}

.wf-inspector-run {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-inspector-run[data-tone='running'],
.wf-inspector-run[data-tone='waiting'] {
  color: var(--color-warning, #e08a00);
}

.wf-inspector-run[data-tone='ok'] {
  color: var(--color-success, #2f9e44);
}

.wf-inspector-run[data-tone='bad'] {
  color: var(--color-danger, #d33);
}

.wf-field {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.wf-grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3);
}

.wf-label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.wf-required {
  color: var(--color-danger, #d33);
}

.wf-input,
.wf-textarea {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: calc(4 * var(--dp)) var(--space-3);
}

.wf-textarea {
  resize: vertical;
  line-height: 1.5;
}

.wf-textarea-script {
  font-family: var(--font-mono, monospace);
}

.wf-var-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  margin-top: 3px;
}

.wf-var-hint {
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
}

.wf-var-btn {
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  border-radius: var(--radius-xs);
  font-size: calc(10 * var(--dp));
  padding: 1px 5px;
  cursor: pointer;
}

.wf-switch-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-switch-row-section {
  margin-top: var(--space-2);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color);
}

.wf-switch {
  position: relative;
  display: inline-flex;
  flex: none;
}

.wf-switch input {
  position: absolute;
  inset: 0;
  opacity: 0;
  margin: 0;
  cursor: pointer;
}

.wf-switch-track {
  width: calc(30 * var(--dp));
  height: calc(17 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--border-color);
  position: relative;
  transition: background var(--duration-base);
}

.wf-switch-track::after {
  content: '';
  position: absolute;
  top: 2px;
  left: 2px;
  width: calc(13 * var(--dp));
  height: calc(13 * var(--dp));
  border-radius: 50%;
  background: #fff;
  transition: transform var(--duration-base);
}

.wf-switch input:checked + .wf-switch-track {
  background: var(--accent-color);
}

.wf-switch input:checked + .wf-switch-track::after {
  transform: translateX(calc(13 * var(--dp)));
}

.wf-switch-label {
  font-size: var(--font-size-xs);
  color: var(--text-primary);
}

.wf-hint {
  margin: 0;
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
}

.wf-hint-warn {
  color: var(--color-warning, #e08a00);
}

.wf-section-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color);
}
</style>
