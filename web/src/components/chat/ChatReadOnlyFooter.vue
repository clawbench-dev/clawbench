<template>
  <!-- 只读壳的底部命令栏：整块面板的最底部，照工作流运行概览的
       WorkflowRunFooter 同一套布局——左边是会话列表胶囊（与聊天输入栏共用
       SessionListPill，窄屏没有侧栏时靠它打开会话抽屉），右边是命令。

       只读时输入栏不渲染，这枚胶囊就是移动端唯一的会话列表入口；宽屏侧栏
       已展开时它自己隐藏（列表就在屏幕上）。 -->
  <div
    class="chat-readonly-footer"
    data-role="chat-readonly-footer"
    :data-mode="mode"
  >
    <!-- 底栏空间够：触摸屏上也照桌面端保留文字标签（`show-label`）。 -->
    <SessionListPill
      :chat-unread-count="chatUnreadCount"
      :chat-running="chatRunning"
      show-label
      size="lg"
      @open="emit('open-session-list')"
    />
    <div class="chat-readonly-footer-actions">
      <!-- 定时任务：继续对话（新建一条普通会话接着聊）→ 返回任务（次）。
           执行还没结束时不藏起来，只禁用灰显——原因走 v-tip（禁用按钮会吞掉
           指针事件，所以套一层 .tip-anchor 让悬停仍能落到包装上）。 -->
      <template v-if="mode === 'scheduled'">
        <span class="tip-anchor" v-tip="continueTip">
          <button
            type="button"
            class="fbtn fbtn--lg fbtn-primary"
            data-action="chat-readonly-continue"
            :disabled="!canContinue || continuing"
            @click="emit('continue')"
          >{{ continuing ? t('task.exec.continueConversationLoading') : t('task.exec.continueConversation') }}</button>
        </span>
        <!-- 宽屏时任务页就在左边，不用再给「返回任务」；窄屏没有左侧面板，
             这枚按钮才是回到任务详情的唯一入口。 -->
        <button
          v-if="taskId && !isWideScreen"
          type="button"
          class="fbtn fbtn--lg"
          data-action="chat-readonly-back-to-task"
          @click="emit('back-to-task')"
        >
          <ArrowLeft :size="14" />
          <span>{{ t('chat.readOnly.backToTask') }}</span>
        </button>
      </template>
      <!-- 归档会话：恢复会话（恢复后输入栏回来）+ 删除（不可恢复，带确认）。 -->
      <template v-else>
        <button
          type="button"
          class="fbtn fbtn--lg fbtn-primary"
          data-action="chat-readonly-resume"
          :disabled="resuming"
          @click="emit('resume')"
        >{{ resuming ? t('common.loading') : t('chat.readOnly.resume') }}</button>
        <button
          type="button"
          class="fbtn fbtn--lg fbtn-danger"
          data-action="chat-readonly-destroy"
          :disabled="destroying"
          @click="emit('destroy')"
        >
          <Trash2 :size="14" />
          <span>{{ destroying ? t('common.loading') : t('sessionSearch.destroy') }}</span>
        </button>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 只读壳的底部命令栏。
 *
 * 挂载位置：ChatPanelContent 里 ChatInputBar 的位置之后（整块面板最底部），
 * 与工作流运行概览的 WorkflowRunFooter 同一套：左边 SessionListPill（窄屏上
 * 这就是会话列表入口），右边一排 .fbtn 命令。
 *
 * 两种模式：
 *   - scheduled：定时任务的一次执行 → 「继续对话」+「返回任务」
 *   - archived：归档会话 → 「恢复会话」+「删除」（删除不可恢复，确认弹窗由
 *     宿主 ChatPanelContent 弹）
 *
 * 只管发事件，具体动作（续接、切页签、调恢复接口）在 ChatPanelContent。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, Trash2 } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import SessionListPill from '@/components/chat/SessionListPill.vue'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'

const props = defineProps<{
  mode: 'scheduled' | 'archived'
  /** 定时任务 id（mode='scheduled' 时用；没有就隐藏「返回任务」）。 */
  taskId?: number
  /** 能否「继续对话」：有执行行（executionId）且执行已结束。 */
  canContinue?: boolean
  /** 续接请求进行中（按钮禁用 + 显示「继续中…」）。 */
  continuing?: boolean
  /** 恢复请求进行中。 */
  resuming?: boolean
  /** 删除请求进行中（归档会话的「删除」）。 */
  destroying?: boolean
  /** 未读会话数（会话列表胶囊的未读小圆点，与聊天输入栏同一份数据）。 */
  chatUnreadCount?: number
  /** 有没有会话正在跑（会话列表胶囊的运行中扫光）。 */
  chatRunning?: boolean
}>()

const emit = defineEmits<{
  continue: []
  'back-to-task': []
  resume: []
  destroy: []
  'open-session-list': []
}>()

const { t } = useI18n()

/** 「继续对话」的悬停提示：禁用时说原因（执行中），可用时不给提示。 */
const continueTip = computed(() =>
  props.canContinue ? '' : t('task.exec.continueWhileRunning'))

// 底栏常驻：归档会话总有「恢复会话」，定时任务的「继续对话」也常驻（执行中
// 只是禁用），所以不存在「没有命令可下」的情况，整条底栏一直渲染。
const { isWideScreen } = useWideScreenLayout()
</script>

<style scoped>
/* 底部命令栏：左边会话列表胶囊，右边一排 .fbtn 命令胶囊（靠右），样式照
   WorkflowRunFooter 的 .wf-run-footer。窄屏横向滚动而不是换行。 */
.chat-readonly-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  flex: none;
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--border-color);
  background: var(--bg-primary, #ffffff);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.chat-readonly-footer::-webkit-scrollbar {
  display: none;
}

.chat-readonly-footer-actions {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  margin-left: auto;
  flex: none;
}

/* 禁用按钮吞掉指针事件，v-tip 挂在包装上才能显示禁用原因（照 ProxyBridgeCard）。 */
.tip-anchor {
  display: inline-flex;
}

.tip-anchor:has(:disabled) {
  cursor: not-allowed;
}

.tip-anchor button:disabled {
  /* 让悬停事件冒泡到 .tip-anchor，禁用原因才出得来。 */
  pointer-events: none;
}
</style>
