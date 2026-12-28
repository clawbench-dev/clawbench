<template>
  <!-- 只读壳提示条：这条会话不在会话列表里，用户是从别处点进来的（定时任务
       的一次执行，或会话检索里的归档会话）。消息区照常渲染，只是不能写、不能
       改，顶部这条说明「这是哪条、怎么回去 / 怎么恢复」。

       刻意不做圆角卡片：它跟工作流运行的状态条是同一层东西（一条贴着消息区
       顶部的横条），做成卡片会跟消息割裂。 -->
  <div
    class="chat-readonly-banner"
    data-role="chat-readonly-banner"
    :data-mode="mode"
  >
    <div class="chat-readonly-main">
      <template v-if="mode === 'scheduled'">
        <Clock :size="13" class="chat-readonly-icon" />
        <span class="chat-readonly-title" data-role="chat-readonly-title">{{ taskTitle }}</span>
        <span v-if="seq" class="chat-readonly-meta">{{ t('chat.readOnly.executionNo', { id: seq }) }}</span>
      </template>
      <template v-else>
        <Archive :size="13" class="chat-readonly-icon" />
        <span class="chat-readonly-title">{{ t('chat.readOnly.archivedTitle') }}</span>
        <span class="chat-readonly-meta">{{ t('chat.readOnly.archivedHint') }}</span>
      </template>
    </div>
    <div class="chat-readonly-actions">
      <button
        v-if="mode === 'scheduled' && taskId"
        type="button"
        class="chat-readonly-btn"
        data-action="chat-readonly-back-to-task"
        @click="emit('back-to-task')"
      >
        <ArrowLeft :size="12" />
        <span>{{ t('chat.readOnly.backToTask') }}</span>
      </button>
      <button
        v-if="mode === 'archived'"
        type="button"
        class="chat-readonly-btn chat-readonly-btn--primary"
        data-action="chat-readonly-resume"
        :disabled="resuming"
        @click="emit('resume')"
      >
        <RotateCcw :size="12" />
        <span>{{ resuming ? t('common.loading') : t('chat.readOnly.resume') }}</span>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 只读壳的顶部提示条（见 docs/plans/2026-12-27-session-readonly-shell-design.md）。
 *
 * 两种会话共用它，区别只在文案与右侧按钮：
 *   - scheduled：定时任务的一次执行（会话类型 scheduled，本来就不在会话列表里）
 *     → 「⏰ 任务名 · 第 N 次执行」+「返回任务」
 *   - archived：归档会话（在会话检索里搜到，点「查看」进来的）
 *     → 「已归档」+「恢复会话」
 *
 * 它只管展示与发事件，切页签 / 调恢复接口由 ChatPanelContent 做（那里有
 * switchTab 注入与 identity）。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Archive, ArrowLeft, Clock, RotateCcw } from 'lucide-vue-next'

const props = defineProps<{
  mode: 'scheduled' | 'archived'
  /** 定时任务名（mode='scheduled' 时用）。 */
  taskName?: string
  taskId?: number
  /** 这次执行在该任务内的序号（1-based）。不是 task_executions 的主键。 */
  seq?: number
  /** 恢复请求进行中（按钮禁用 + 显示加载中）。 */
  resuming?: boolean
}>()

const emit = defineEmits<{
  'back-to-task': []
  resume: []
}>()

const { t } = useI18n()

const taskTitle = computed(() => {
  const name = props.taskName || ''
  return name ? t('chat.readOnly.taskTitle', { name }) : t('chat.readOnly.taskTitleUnnamed')
})
</script>

<style scoped>
.chat-readonly-banner {
  position: sticky;
  top: 0;
  z-index: 4;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  flex: none;
  padding: var(--space-2) var(--space-4);
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  min-width: 0;
}

.chat-readonly-main {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1;
}

.chat-readonly-icon {
  flex: none;
  color: var(--text-muted);
}

.chat-readonly-title {
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.chat-readonly-meta {
  color: var(--text-muted);
  white-space: nowrap;
}

.chat-readonly-actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
}

.chat-readonly-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: calc(3 * var(--dp)) calc(10 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  cursor: pointer;
  white-space: nowrap;
}

@media (hover: hover) {
  .chat-readonly-btn:hover:not(:disabled) {
    color: var(--accent-color);
    border-color: var(--accent-color);
  }
}

.chat-readonly-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.chat-readonly-btn--primary {
  color: var(--accent-color);
  border-color: var(--accent-color);
}
</style>
