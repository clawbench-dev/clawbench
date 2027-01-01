<template>
  <!-- 待开始（pending）时的初始输入卡片：排在时间轴最上方。
       填好点「开始运行」（空文本也能点，等同不填）；不想填就点「不填，直接开始」。
       走的都是 POST /api/workflow-runs/{id}/start。 -->
  <div class="wf-start-card" data-role="workflow-start-card">
    <div class="wf-start-head">
      <MessageSquareText :size="12" />
      <span>{{ t('workflow.run.startCardTitle') }}</span>
    </div>
    <textarea
      v-model="text"
      class="wf-start-input"
      data-role="workflow-start-input"
      rows="3"
      :placeholder="t('workflow.run.inputPlaceholder')"
      :disabled="busy"
      @keydown.meta.enter.prevent="start()"
      @keydown.ctrl.enter.prevent="start()"
    ></textarea>
    <div class="wf-start-actions">
      <button
        type="button"
        class="wf-start-empty"
        data-action="workflow-run-start-empty"
        :disabled="busy"
        @click="startEmpty"
      >{{ t('workflow.run.startWithoutInput') }}</button>
      <button
        type="button"
        class="fbtn fbtn-primary"
        data-action="workflow-run-start"
        :disabled="busy"
        @click="start()"
      >{{ t('workflow.run.startRun') }}</button>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 运行概览里「待开始」的输入卡片（本次运行的输入 {{input}} 就从这里来）。
 *
 * 不再借用聊天输入栏：概览页没有对话对象，聊天框只在待开始时有用。这里是一张
 * 内联卡片，跟时间轴同一个语境。点「开始运行」/「不填，直接开始」都调
 * `startPendingRun`，成功后 emit `refresh` 让运行面板立刻重拉。
 */
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessageSquareText } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { appLog } from '@/utils/appLog'
import { startPendingRun, type WorkflowRun } from './api'

const props = defineProps<{
  run: WorkflowRun
}>()

const emit = defineEmits<{
  /** 已提交开始：宿主让运行面板立刻重拉一次。 */
  refresh: []
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunStartCard'

const text = ref('')
const busy = ref(false)

/** 开始这次运行：`input` 为空 = 不填直接开始（同一接口）。 */
async function start(input = text.value.trim()) {
  if (busy.value) return
  busy.value = true
  try {
    await startPendingRun(props.run.id, input)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'start run failed', err)
  } finally {
    busy.value = false
  }
}

function startEmpty() {
  void start('')
}
</script>

<style scoped>
.wf-start-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  /* 与下方时间轴（.wf-structure 的 padding）同一条左右边距，不能贴边。 */
  margin: var(--space-3) var(--space-4) 0;
  padding: var(--space-3);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--accent-color) 55%, var(--border-color));
  background: color-mix(in srgb, var(--accent-color) 8%, var(--bg-secondary));
}

.wf-start-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--accent-color);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
}

.wf-start-input {
  width: 100%;
  min-height: calc(68 * var(--dp));
  resize: vertical;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font: inherit;
  font-size: var(--font-size-xs);
  padding: var(--space-2) var(--space-3);
  box-sizing: border-box;
}

.wf-start-input:focus {
  outline: none;
  border-color: var(--accent-color);
}

.wf-start-actions {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.wf-start-empty {
  border: none;
  background: none;
  padding: 0;
  cursor: pointer;
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  text-decoration: underline;
  text-underline-offset: 2px;
}

.wf-start-empty:hover {
  color: var(--text-primary);
}

.wf-start-empty:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.wf-start-actions .fbtn {
  margin-left: auto;
}
</style>
