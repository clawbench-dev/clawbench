<template>
  <div v-if="state" class="wf-confirm-card" :class="{ 'is-done': handled }" data-role="workflow-confirm-card" :data-node-id="state.input.nodeId">
    <div class="wf-confirm-head">
      <ShieldCheck :size="13" class="wf-confirm-icon" />
      <span class="wf-confirm-title">{{ state.input.title || t('workflow.confirm.titleFallback') }}</span>
      <span v-if="handled" class="wf-confirm-done" :data-action="state.action">
        {{ t(confirmActionLabelKey(state.action!, state.input.kind)) }}
      </span>
      <span v-else class="wf-confirm-wait">{{ t('workflow.confirm.awaiting') }}</span>
    </div>

    <div v-if="state.input.preview" class="wf-confirm-preview">
      <div class="wf-confirm-preview-label">{{ t('workflow.confirm.previewLabel') }}</div>
      <div class="wf-confirm-preview-body">{{ state.input.preview }}</div>
    </div>

    <div v-if="handled && state.comment" class="wf-confirm-comment">{{ state.comment }}</div>

    <template v-if="!handled">
      <div v-if="rejectOpen" class="wf-confirm-reject">
        <div class="wf-confirm-reject-to">
          {{ state.input.rejectTo ? t('workflow.confirm.rejectTo', { node: state.input.rejectTo }) : t('workflow.confirm.rejectToUnknown') }}
        </div>
        <label class="wf-confirm-label">{{ t('workflow.confirm.commentLabel') }}</label>
        <textarea
          ref="commentEl"
          v-model="comment"
          class="wf-confirm-textarea"
          data-role="workflow-confirm-comment"
          rows="3"
          :placeholder="t('workflow.confirm.commentPlaceholder')"
        ></textarea>
        <div v-if="showCommentError" class="wf-confirm-error">{{ t('workflow.confirm.commentRequired') }}</div>
        <div class="wf-confirm-actions">
          <button class="wf-confirm-btn" data-action="workflow-confirm-cancel" :disabled="busy" @click="cancelReject">
            {{ t('workflow.confirm.cancel') }}
          </button>
          <button
            class="wf-confirm-btn wf-confirm-btn-reject"
            data-action="workflow-confirm-reject-submit"
            :disabled="busy || !comment.trim()"
            @click="submit('reject')"
          >
            {{ t('workflow.confirm.submit') }}
          </button>
        </div>
      </div>
      <div v-else class="wf-confirm-actions">
        <button class="wf-confirm-btn" data-action="workflow-confirm-abort" :disabled="busy" @click="submit('abort')">
          {{ isBudget ? t('workflow.confirm.stopRun') : t('workflow.confirm.abort') }}
        </button>
        <!-- 预算卡只有「放行 / 中止」两个选择：再打回没有意义（打回即失败），
             也不该藏在三个按钮里让用户误选。 -->
        <button v-if="!isBudget" class="wf-confirm-btn" data-action="workflow-confirm-reject" :disabled="busy" @click="openReject">
          {{ t('workflow.confirm.reject') }}
        </button>
        <button class="wf-confirm-btn wf-confirm-btn-primary" data-action="workflow-confirm-approve" :disabled="busy" @click="submit('approve')">
          <LoadingIndicator v-if="busy" size="sm" inline />
          {{ busy ? t('workflow.confirm.sending') : isBudget ? t('workflow.confirm.release') : t('workflow.confirm.approve') }}
        </button>
      </div>
      <div v-if="failed" class="wf-confirm-error">{{ t('workflow.confirm.failed') }}</div>
    </template>
  </div>
</template>

<script setup lang="ts">
/**
 * 工作流「需确认」卡片（规格 11.3 / 12.6）。
 *
 * 通过 / 终止一键提交；打回要先填意见（必填），旁边写明会打回到哪一步。
 * 提交成功后由 run 的轮询/重放把 output 写进卡里，组件自身只负责"这次点击"
 * 期间的 busy 与失败提示——不自己记"已处理"，否则刷新后和持久状态会打架。
 */
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ShieldCheck } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { appLog } from '@/utils/appLog'
import { confirmNode } from './api'
import {
  canSubmitConfirm,
  confirmActionLabelKey,
  isConfirmHandled,
  readConfirmCard,
  type ConfirmAction,
} from './confirmCard'

const props = defineProps<{
  input: unknown
  output: unknown
  /** 只读（分享页/历史快照）时不发请求，只显示状态。 */
  readOnly?: boolean
}>()

const emit = defineEmits<{
  /** 提交成功：宿主刷新运行态（列表行、结构视图）。 */
  submitted: [action: ConfirmAction]
}>()

const { t } = useI18n()
const TAG = 'WorkflowConfirmCard'

const state = computed(() => readConfirmCard(props.input, props.output))

const handled = computed(() => isConfirmHandled(state.value))

/** 预算卡（返工次数用完）：标题在「放行还是中止？」之间二选一，按钮文案也跟着换。 */
const isBudget = computed(() => state.value?.input.kind === 'budget')

const busy = ref(false)
const failed = ref(false)
const rejectOpen = ref(false)
const comment = ref('')
const commentEl = ref<HTMLTextAreaElement | null>(null)

/** 输入时不再红，提交空意见时才提示。 */
const showCommentError = ref(false)

function openReject() {
  rejectOpen.value = true
  showCommentError.value = false
  void nextTick(() => commentEl.value?.focus())
}

function cancelReject() {
  rejectOpen.value = false
  comment.value = ''
  showCommentError.value = false
}

async function submit(action: ConfirmAction) {
  const s = state.value
  if (!s || handled.value || busy.value) return
  if (props.readOnly) return
  if (!canSubmitConfirm(action, comment.value)) {
    showCommentError.value = true
    return
  }
  busy.value = true
  failed.value = false
  try {
    await confirmNode(s.input.runId, s.input.nodeId, action, action === 'reject' ? comment.value.trim() : '')
    rejectOpen.value = false
    emit('submitted', action)
  } catch (err) {
    appLog.w(TAG, 'confirm failed', err)
    failed.value = true
  } finally {
    busy.value = false
  }
}

// 从未处理切到已处理时不用清 comment：整块 action 区已经不再渲染。
</script>

<style scoped>
.wf-confirm-card {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: var(--space-3);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: var(--space-2) 0;
}

.wf-confirm-card:not(.is-done) {
  border-color: var(--color-warning, #e08a00);
}

.wf-confirm-head {
  display: flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}

.wf-confirm-icon {
  flex: none;
  color: var(--color-warning, #e08a00);
}

.wf-confirm-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-confirm-wait,
.wf-confirm-done {
  margin-left: auto;
  flex: none;
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--bg-hover);
  color: var(--color-warning, #e08a00);
}

.wf-confirm-done[data-action='approve'] {
  color: var(--color-success, #2f9e44);
}

.wf-confirm-done[data-action='abort'] {
  color: var(--color-danger, #d33);
}

.wf-confirm-preview {
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  border: 1px solid var(--border-color);
  padding: var(--space-2) var(--space-3);
}

.wf-confirm-preview-label {
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
  margin-bottom: 2px;
}

.wf-confirm-preview-body {
  font-size: var(--font-size-xs);
  color: var(--text-primary);
  white-space: pre-wrap;
  word-break: break-word;
  max-height: calc(160 * var(--dp));
  overflow-y: auto;
}

.wf-confirm-comment {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  white-space: pre-wrap;
  border-left: 2px solid var(--border-color);
  padding-left: var(--space-3);
}

.wf-confirm-reject {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.wf-confirm-reject-to {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-confirm-label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.wf-confirm-textarea {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: var(--space-2) var(--space-3);
  resize: vertical;
}

.wf-confirm-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}

.wf-confirm-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: calc(3 * var(--dp)) var(--space-3);
  cursor: pointer;
}

.wf-confirm-btn:disabled {
  opacity: 0.5;
  cursor: default;
}

.wf-confirm-btn-primary {
  background: var(--accent-color);
  border-color: var(--accent-color);
  color: #fff;
}

.wf-confirm-btn-reject {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

.wf-confirm-error {
  font-size: var(--font-size-xs);
  color: var(--color-danger, #d33);
}
</style>
