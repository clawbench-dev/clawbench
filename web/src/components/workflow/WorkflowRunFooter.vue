<template>
  <!-- 运行概览的底部条：最左侧是会话列表入口（概览页没有输入栏，入口补在这里，
       跟聊天输入栏那枚是同一个 SessionListPill 组件，样式与动效一致）；紧挨着它
       放「查看快照」；右侧是整条运行的命令（继续 / 暂停 / 全部暂停 / 取消运行，
       常用的靠左、破坏性的靠右），放不下时靠右的收进「更多」弹出菜单。
       进节点会话后整条不渲染（节点视图有自己的输入栏，本步的命令在头部）。
       终态没有命令仍保留；宽屏侧栏已展开时会话列表入口自身隐藏，整条也没有别的
       可隐藏就照常渲染（快照还在）。 -->
  <div
    v-if="showFooter"
    ref="rootRef"
    class="wf-run-footer"
    data-role="workflow-run-footer"
  >
    <div ref="leftRef" class="wf-run-footer-left">
      <!-- 底栏空间够：触摸屏上也照桌面端保留文字标签（`show-label`）。 -->
      <SessionListPill
        :chat-unread-count="chatUnreadCount"
        :chat-running="chatRunning"
        show-label
        size="lg"
        @open="emit('open-session-list')"
      />
      <button
        v-if="showSnapshot"
        type="button"
        class="fbtn fbtn--lg"
        data-action="workflow-view-snapshot"
        @click="emit('open-snapshot', { runId: props.run!.id, workflowId: props.run!.workflowId })"
      >
        <Eye :size="12" />
        {{ t('workflow.run.viewSnapshot') }}
      </button>
    </div>
    <div
      v-if="commands.length"
      ref="cmdsRef"
      class="wf-run-footer-cmds"
      data-role="workflow-run-commands"
    >
      <button
        v-for="(cmd, i) in commands"
        v-show="i < visibleCount"
        :key="cmd.key"
        type="button"
        class="fbtn fbtn--lg"
        :class="cmd.cls"
        :data-action="cmd.action"
        :data-cmd="cmd.key"
        :disabled="ctlBusy"
        @click="cmd.run()"
      >{{ cmd.label }}</button>
      <button
        v-show="hiddenCount > 0"
        ref="moreBtnRef"
        type="button"
        class="fbtn fbtn--lg wf-run-footer-more"
        data-action="workflow-run-more"
        :title="t('nav.more')"
        :aria-label="t('nav.more')"
        @click="menuOpen = !menuOpen"
      >
        <MoreHorizontal :size="14" />
      </button>
      <!-- 只在打开时挂载：PopupMenu teleport 到 body，常驻会让测试之间互相干扰。 -->
      <PopupMenu
        v-if="menuOpen && hiddenCount > 0"
        v-model:show="menuOpen"
        :target-element="moreBtnRef"
        :menu-items-count="hiddenCount + 4"
        anchor="right"
      >
        <button
          v-for="cmd in hiddenCommands"
          :key="cmd.key"
          class="ab-menu-item"
          :data-menu-action="cmd.action"
          :disabled="ctlBusy"
          @click.stop="runHidden(cmd)"
        >
          <span class="ab-menu-text">{{ cmd.label }}</span>
        </button>
      </PopupMenu>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 工作流运行概览的底部条：会话列表 + 查看快照（左）+ 整条运行的命令（右）。
 *
 * 挂载位置：ChatPanelContent 在 ChatInputBar **之后**（整块面板的最底部）。
 * 运行详情由 WorkflowRunPanel 经 `run-change` 交给宿主、再作为 prop 传进来；
 * 操作成功后 emit `refresh` 让面板与历史立刻重拉。
 *
 * 命令顺序：继续 / 暂停（或全部暂停）在前，取消运行在最后（破坏性、折进「更多」
 * 时先收它）。宽度不够时靠右的命令收进「更多」弹出菜单，不横向滚动。
 * 无人值守开关在头部 WorkflowStageHeader（跟阶段条同一行）。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Eye, MoreHorizontal } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { appLog } from '@/utils/appLog'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useSessionSidebar } from '@/composables/useSessionSidebar'
import PopupMenu from '@/components/common/PopupMenu.vue'
import SessionListPill from '@/components/chat/SessionListPill.vue'
import { cancelRun, pauseRun, resumeRun, runPhase, type WorkflowRun } from './api'

const props = defineProps<{
  /** 当前运行详情（null = 还没拉到 / 没有运行）。 */
  run?: WorkflowRun | null
  /** 当前选中的节点会话（有值 = 进了节点视图，整条底栏不渲染）。 */
  nodeChat?: { nodeId: string; name: string } | null
  /** 未读会话数（会话列表胶囊的未读小圆点，与聊天输入栏同一份数据）。 */
  chatUnreadCount?: number
  /** 有没有会话正在跑（会话列表胶囊的运行中扫光，与聊天输入栏同一份数据）。 */
  chatRunning?: boolean
}>()

const emit = defineEmits<{
  /** 操作成功：宿主让运行面板立刻重拉一次（不等下一次推送）。 */
  refresh: []
  /** 点了最左侧的会话列表胶囊：宿主打开会话抽屉。 */
  'open-session-list': []
  /** 点了「查看快照」：宿主切到工作流页签的只读快照页。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunFooter'

/** 「查看快照」：运行有冻结的图才给（老数据没有 graph 时没有可看的快照）。 */
const showSnapshot = computed(() => !!props.run?.graph)

// ── 整条运行的命令（继续 / 暂停 / 取消运行） ──
interface RunCommand {
  key: string
  label: string
  cls: string
  action: string
  run: () => void
}

const ctlBusy = ref(false)
async function runControl(fn: (runId: string) => Promise<void>, tag: string) {
  const r = props.run
  if (!r || ctlBusy.value) return
  ctlBusy.value = true
  try {
    await fn(r.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, tag, err)
  } finally {
    ctlBusy.value = false
  }
}

const phase = computed(() => runPhase(props.run))
/** 部分暂停（还在跑）时这颗按钮写「全部暂停」：它会把在跑的分支也停掉。 */
const pauseLabel = computed(() => (phase.value === 'waiting' ? t('workflow.run.pauseAll') : t('workflow.run.pause')))

/** 常用的靠前，破坏性的（取消运行）靠后——放不下时先收它。 */
const commands = computed<RunCommand[]>(() => {
  const r = props.run
  if (!r) return []
  const out: RunCommand[] = []
  if (r.status === 'paused' || r.status === 'cancelled') {
    out.push({
      key: 'resume',
      label: t('workflow.run.resume'),
      cls: 'fbtn-primary',
      action: 'workflow-run-resume',
      run: () => runControl(resumeRun, 'resume run failed'),
    })
  }
  if (r.status === 'running') {
    out.push({
      key: 'pause',
      label: pauseLabel.value,
      cls: 'fbtn-warn',
      action: 'workflow-run-pause',
      run: () => runControl(pauseRun, 'pause run failed'),
    })
  }
  if (r.status === 'running' || r.status === 'paused') {
    out.push({
      key: 'cancel',
      label: t('workflow.run.cancel'),
      cls: 'fbtn-danger',
      action: 'workflow-run-cancel',
      run: () => runControl(cancelRun, 'cancel run failed'),
    })
  }
  return out
})

// ── 放不下就收进「更多」：按宽度决定留几颗在外面 ──
const rootRef = ref<HTMLElement | null>(null)
const leftRef = ref<HTMLElement | null>(null)
const cmdsRef = ref<HTMLElement | null>(null)
const moreBtnRef = ref<HTMLElement | null>(null)
const menuOpen = ref(false)
/** 留在外面的命令数（其余收进「更多」）。 */
const visibleCount = ref(99)

const hiddenCount = computed(() => Math.max(0, commands.value.length - visibleCount.value))
const hiddenCommands = computed(() => commands.value.slice(visibleCount.value))

function runHidden(cmd: RunCommand) {
  menuOpen.value = false
  cmd.run()
}

function gapPx(el: HTMLElement): number {
  return parseFloat(getComputedStyle(el).columnGap) || 0
}

let frame = 0
function schedule() {
  if (frame) return
  frame = requestAnimationFrame(() => {
    frame = 0
    measure()
  })
}

function measure() {
  const root = rootRef.value
  const cmds = cmdsRef.value
  if (!root || !cmds) return
  const buttons = Array.from(cmds.querySelectorAll<HTMLElement>('[data-cmd]'))
  if (buttons.length === 0) {
    visibleCount.value = 0
    return
  }
  const cs = getComputedStyle(root)
  const inner = root.clientWidth - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0)
  if (inner <= 0) {
    // 还没布局（隐藏的面板 / jsdom）：全留外面。
    visibleCount.value = buttons.length
    return
  }
  buttons.forEach((b) => { b.style.display = '' })
  const widths = buttons.map((b) => b.getBoundingClientRect().width)
  const left = leftRef.value?.getBoundingClientRect().width ?? 0
  // 「更多」按钮此刻可能还藏着（v-show），量出来是 0：按图标 14 + 左右 padding 兜底。
  const more = moreBtnRef.value?.getBoundingClientRect().width || 34
  const gap = gapPx(cmds)
  const available = inner - left - gapPx(root)
  const total = widths.reduce((a, b) => a + b, 0) + gap * Math.max(0, buttons.length - 1)
  if (total <= available) {
    visibleCount.value = buttons.length
    return
  }
  // 放不下：给「更多」留位置，从左边开始数能留几颗。
  let used = 0
  let count = 0
  for (let i = 0; i < buttons.length; i++) {
    const add = widths[i] + (i > 0 ? gap : 0)
    const needMore = i < buttons.length - 1
    const cap = available - (needMore ? more + gap : 0)
    if (used + add > cap) break
    used += add
    count++
  }
  visibleCount.value = count
}

let observer: ResizeObserver | null = null
defineExpose({ measure })
onMounted(() => {
  void nextTick(measure)
  if (typeof ResizeObserver !== 'undefined' && rootRef.value) {
    observer = new ResizeObserver(() => schedule())
    observer.observe(rootRef.value)
  }
})
onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
  if (frame) cancelAnimationFrame(frame)
})
watch(() => commands.value.map((c) => c.key).join(','), () => { void nextTick(measure) })

// 宽屏且会话侧栏已展开时，会话列表胶囊自己会隐藏（列表已在屏幕上）；这时
// 若也没有快照 / 命令，整条底栏就没有东西了，干脆不渲染。
const { isWideScreen } = useWideScreenLayout()
const sessionSidebar = useSessionSidebar()
const sessionListPinned = computed(() => isWideScreen.value && sessionSidebar.open.value)
const hasContent = computed(() => showSnapshot.value || commands.value.length > 0)
/** 概览视图才渲染底栏：节点视图有自己的输入栏。 */
const showFooter = computed(() => !props.nodeChat && (hasContent.value || !sessionListPinned.value))
</script>

<style scoped>
/* 底部条：左边会话列表胶囊 + 查看快照，右边整条运行的命令。不换行、不滚动
   （放不下的命令收进「更多」菜单）。 */
.wf-run-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  flex: none;
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--border-color);
  background: var(--bg-primary, #ffffff);
  overflow: hidden;
}

/* 左侧一组：会话列表胶囊 + 「查看快照」次按钮（等高）。 */
.wf-run-footer-left {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
  min-width: 0;
}

/* 右侧一组：整条运行的命令（继续 / 暂停 / 取消运行）。 */
.wf-run-footer-cmds {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  flex: none;
  margin-left: auto;
}

/* 「更多」按钮：跟命令按钮同高，方形只放图标。 */
.wf-run-footer-more {
  padding: 0 var(--space-4);
}
</style>
