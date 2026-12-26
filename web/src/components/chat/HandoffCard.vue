<template>
  <div
    ref="cardRef"
    class="handoff-card"
    :class="{ 'is-settled': settled || closedState }"
    data-role="workflow-handoff-card"
    tabindex="-1"
  >
    <div class="handoff-head">
      <ArrowRight :size="14" class="handoff-head-icon" />
      <span class="handoff-head-title">{{ t('workflow.handoff.title') }}</span>
      <CheckCircle2 v-if="settled" :size="14" class="handoff-head-done" />
    </div>

    <div class="handoff-body">
      <!-- 交接内容按 Markdown 渲染（与结构视图 / 聊天同一个渲染管线）。 -->
      <!-- eslint-disable-next-line vue/no-v-html -->
      <div class="handoff-content markdown-body" v-html="contentHtml"></div>

      <!-- 「走这几条线」：写的是下一步的名字（节点名），不是边 id。每个标签自带一个
           小跳转图标，点了进那一步的会话（并行的下一步各跳各的）。 -->
      <div v-if="nextSteps.length" class="handoff-routes" data-role="workflow-handoff-routes">
        <span class="handoff-routes-label">{{ t('workflow.handoff.routesLabel') }}</span>
        <template v-for="s in nextSteps" :key="s.edgeId">
          <button
            v-if="s.sessionId && canOpen"
            type="button"
            class="handoff-route-chip is-link"
            data-action="workflow-handoff-open-session"
            :title="t('workflow.handoff.openNext')"
            :aria-label="t('workflow.handoff.openNext')"
            v-tip
            @click="openStep(s.sessionId)"
          >
            <span class="handoff-route-name">{{ s.name }}</span>
            <ArrowUpRight :size="12" class="handoff-route-jump" />
          </button>
          <span v-else class="handoff-route-chip">{{ s.name }}</span>
        </template>
      </div>

      <div class="handoff-actions">
        <span v-if="settled || closedState" class="handoff-state">{{ stateText }}</span>
        <button
          v-else
          type="button"
          class="handoff-submit fbtn fbtn-primary"
          data-action="workflow-handoff-submit"
          :disabled="readOnly || submitting"
          @click="submit"
        >{{ submitting ? t('workflow.handoff.sending') : t('workflow.handoff.submit') }}</button>
      </div>
      <div v-if="error" class="handoff-error">{{ error }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 工作流交接卡片（handoff）：AI 做完一步后写在回复里的内联卡片。
 *
 * 它既是给人看的（交接内容按 Markdown 渲染、命中的走向），也是给引擎的
 * 调度信号：唯一的按钮「提交到下一步」经 POST /api/cards/answer 结算，服务端
 * 按 handoff 通道交给工作流引擎——那一步的产出就是这里的交接内容、走向就是
 * 这里的 routes。
 *
 * 节点开着「交接前问我」才需要点；关着时引擎自动把它结算成已提交（状态来自
 * card_update 事件或历史里的 state），卡片只显示「已提交」。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowRight, ArrowUpRight, CheckCircle2 } from 'lucide-vue-next'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { handoffNextFor } from '@/components/workflow/handoffTargets'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  handoff?: string
  routes?: string[]
  state?: string
  readOnly?: boolean
  /** 这条卡片所在消息属于哪条会话（节点会话 id）：按它查「下一步」。 */
  sessionId?: string
  /** 点了下一步标签里的小跳转图标：跳到那一步的会话。 */
  onOpenSession?: (sessionId: string) => void
  onAnswer?: (answers: Array<{ id: string; selected: string[]; custom?: string }>) => Promise<void>
}>()

const { t } = useI18n()

/**
 * 这一步接下来走哪几步（模块级表，见 `workflow/handoffTargets.ts`）。
 *
 * 不能靠 inject：卡片由 CardHost 用 render() 单独挂载，宿主的 provide 拿不到。
 */
const nextSteps = computed(() => handoffNextFor(props.sessionId, props.routes))

/** 下一步标签能不能点：没接回调（分享页等）就只显示名字。 */
const canOpen = computed(() => typeof props.onOpenSession === 'function')

function openStep(sessionId: string): void {
  if (!sessionId || !canOpen.value) return
  props.onOpenSession?.(sessionId)
}

const contentHtml = computed(() =>
  renderMarkdownHtml(String(props.handoff || ''), { skipEnhancements: true }),
)

const submitted = ref(false)
const submitting = ref(false)
const error = ref('')
const cardRef = ref<HTMLElement | null>(null)

const settled = computed(() => submitted.value || props.state === 'settled')
/** 已过期 / 已作废（不再是可点的卡）。 */
const closedState = computed(() => props.state === 'expired' || props.state === 'cancelled')
const stateText = computed(() => {
  if (settled.value) return t('workflow.handoff.submitted')
  if (props.state === 'expired') return t('workflow.handoff.expired')
  return t('workflow.handoff.cancelled')
})

async function submit(): Promise<void> {
  if (settled.value || closedState.value || submitting.value || props.readOnly) return
  submitting.value = true
  error.value = ''
  try {
    await props.onAnswer?.([{ id: 'submit', selected: ['submit'] }])
    submitted.value = true
  } catch (err) {
    const status = (err as { status?: number })?.status
    if (status === 409) {
      // 已经结算 / 已经作废 / 流程已不在等这一步：卡片到此为止。
      submitted.value = true
    } else {
      // 其它失败（网络等）允许再点一次重试。
      error.value = t('workflow.handoff.failed')
    }
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
/* 与提问卡片同一套视觉（橙色「等你处理」框 + 标题条 + 正文区）。 */
.handoff-card {
  --handoff-accent: var(--color-orange, #d9730d);
  --handoff-accent-text: color-mix(in srgb, var(--handoff-accent) 88%, var(--text-primary, #1a1a1a));

  display: flex;
  flex-direction: column;
  min-width: 0;
  margin: var(--space-4) 0;
  border: 1px solid color-mix(in srgb, var(--handoff-accent) 30%, var(--border-color, #dee2e6));
  border-radius: var(--radius-sm, 6px);
  background: color-mix(in srgb, var(--handoff-accent) 5%, var(--bg-primary, #fff));
  overflow: hidden;
}

.handoff-card.is-settled {
  --handoff-accent: var(--text-muted, #999);
}

.handoff-head {
  display: flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  padding: var(--space-2) var(--space-5);
  background: color-mix(in srgb, var(--handoff-accent) 12%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--handoff-accent) 15%, var(--border-color, #dee2e6));
  color: var(--handoff-accent-text);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
}

.handoff-head-icon {
  flex-shrink: 0;
  margin-right: var(--space-1);
  color: color-mix(in srgb, var(--handoff-accent) 80%, transparent);
}

.handoff-head-done {
  flex-shrink: 0;
  margin-left: auto;
  color: var(--color-green, #16a34a);
}

.handoff-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-5) var(--space-6);
  min-width: 0;
}

.handoff-content {
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-primary, inherit);
  line-height: var(--line-height-normal);
  overflow-wrap: anywhere;
}

.handoff-routes {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.handoff-routes-label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, inherit);
}

.handoff-route-chip {
  padding: 1px var(--space-3);
  border-radius: 999px;
  background: color-mix(in srgb, var(--handoff-accent) 12%, transparent);
  color: var(--handoff-accent-text);
  font-size: var(--font-size-xs);
}

/* 下一步标签可点（带小跳转图标）：同一颗胶囊，只多一个手型与悬停底色。 */
.handoff-route-chip.is-link {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  border: none;
  cursor: pointer;
  font-family: inherit;
  line-height: inherit;
}

@media (hover: hover) {
  .handoff-route-chip.is-link:hover {
    background: color-mix(in srgb, var(--handoff-accent) 22%, transparent);
  }
}

.handoff-route-chip.is-link:focus-visible {
  outline: 2px solid color-mix(in srgb, var(--handoff-accent) 60%, transparent);
  outline-offset: 1px;
}

.handoff-route-jump {
  flex: none;
  opacity: 0.75;
}

.handoff-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2);
}

.handoff-state {
  font-size: var(--font-size-sm);
  color: var(--text-secondary, inherit);
}

.handoff-error {
  font-size: var(--font-size-xs);
  color: var(--color-red, #dc2626);
}

.handoff-card:focus {
  outline: none;
}

.handoff-card:focus-visible {
  outline: 2px solid color-mix(in srgb, var(--handoff-accent) 60%, transparent);
  outline-offset: 2px;
}
</style>
