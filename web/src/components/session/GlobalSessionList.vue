<template>
  <div ref="listRef" class="global-session-list">
    <PanelSkeleton
      v-if="loading && sessions.length === 0"
      class="global-session-skeleton"
      variant="list"
      :rows="8"
      :meta="false"
      :label="t('common.loading')"
    />
    <div v-else-if="sessions.length === 0" class="global-session-empty">
      <Inbox :size="36" class="global-session-empty-icon" aria-hidden="true" />
      <div class="global-session-empty-title">{{ t('session.globalEmptyTitle') }}</div>
      <div class="global-session-empty-desc">{{ t('session.globalEmptyDesc') }}</div>
    </div>
    <template v-else>
      <SessionRow
        v-for="(session, index) in sessions"
        :key="session.projectPath + '\u0000' + session.id"
        :data-session-id="session.id"
        :data-project-path="session.projectPath"
        :class="{
          active: session.id === currentSessionId,
          running: isRunning(session),
          pinned: !!session.pinned,
          'session-row-active': listNav.activeIndex.value === index,
        }"
        :session="session"
        :active="session.id === currentSessionId"
        :running="isRunning(session)"
        :blocked="isBlocked(session)"
        :status="sessionStatus(session)"
        :show-project-tag="true"
        :project-label="projectLabel(session)"
        :project-style="projectStyle(session)"
        :project-current="isCurrentProject(session)"
        @select="select(session)"
        @menu="showMenuFromButton"
      />
    </template>

    <div ref="sentinelRef" class="global-session-sentinel" aria-hidden="true"></div>
    <div v-if="loadingMore" class="global-session-loading-more">{{ t('common.loading') }}</div>

    <SessionRowMenu :actions="rowActions" />
  </div>
</template>

<script setup>
import { ref, watch, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { Inbox } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import SessionRow from '@/components/session/SessionRow.vue'
import SessionRowMenu from '@/components/session/SessionRowMenu.vue'
import { useListNav } from '@/composables/useListNav'
import { useListKeys } from '@/composables/useListKeys'
import { useInfiniteScroll } from '@/composables/useInfiniteScroll'
import { useSessionRowActions } from '@/composables/useSessionRowActions'
import { projectTagStyle } from '@/utils/projectTag'
import { sessionRowRunning, sessionRowBlocked } from '@/utils/workflowRow'

const props = defineProps({
  sessions: { type: Array, default: () => [] },
  loading: { type: Boolean, default: false },
  currentSessionId: String,
  currentProjectPath: String,
  runningSessionIds: { type: Set, default: () => new Set() },
  isActive: { type: Boolean, default: true },
  hasMore: { type: Boolean, default: false },
  loadingMore: { type: Boolean, default: false },
})

const emit = defineEmits(['select', 'load-more'])
const { t } = useI18n()
const listRef = ref(null)
const sentinelRef = ref(null)

function isRunning(session) {
  return sessionRowRunning(session, props.runningSessionIds)
}

function isBlocked(session) {
  return sessionRowBlocked(session)
}

function sessionStatus(session) {
  if (session?.pendingCard) return 'pending'
  if ((session?.unreadCount ?? 0) > 0) return 'unread'
  return ''
}

// Colour is deterministic per project full path; the tag shows only the name.
// The current project's tag gets the solid border and bolder label, so it
// stands out from the faintly bordered tags of every other project — colour
// alone, no wording.
function projectLabel(session) {
  return session.projectName || session.projectPath || ''
}
function isCurrentProject(session) {
  const path = session.projectPath || ''
  return !!props.currentProjectPath && path === props.currentProjectPath
}
function projectStyle(session) {
  return projectTagStyle(session.projectPath || '', isCurrentProject(session))
}

function select(session) {
  if (!session) return
  emit('select', session.id, session.backend, session.projectPath)
}

const rowActions = useSessionRowActions({
  getSessions: () => props.sessions,
  isRunning,
  onSelectMoved: (sessionId, backend, targetPath) => emit('select', sessionId, backend, targetPath),
  getCurrentSessionId: () => props.currentSessionId,
})
const { showMenuFromButton } = rowActions

const listNav = useListNav({
  getCount: () => props.sessions.length,
  onConfirm: (idx) => {
    const session = props.sessions[idx]
    if (session) select(session)
  },
  scrollSelector: '.session-item',
  scrollContainer: () => listRef.value,
})

useListKeys({ isOpen: () => props.isActive, nav: listNav })
watch(() => props.sessions.length, () => listNav.reset())

const { arm: armSentinel, disarm: disarmSentinel } = useInfiniteScroll({
  target: () => sentinelRef.value,
  root: () => listRef.value,
  threshold: 0.1,
  rootMargin: '120px',
  canLoad: () => props.hasMore && !props.loadingMore && !props.loading,
  onLoad: () => emit('load-more'),
})
watch(
  () => [props.sessions.length, props.hasMore, props.loading],
  async () => {
    await nextTick()
    if (props.sessions.length > 0 && props.hasMore) armSentinel()
    else disarmSentinel()
  },
  { immediate: true },
)

watch(() => props.currentSessionId, async (id) => {
  if (!id) return
  await nextTick()
  const el = listRef.value?.querySelector('.session-row.active')
  if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ behavior: 'auto', block: 'nearest' })
})
</script>

<style scoped>
/* 上下内边距为 0：滚动容器 `.session-list-pane` 的几何归 SessionList，
   本项目列表（.session-rows）也是零内边距；这里曾多写一个
   `padding: var(--space-2) 0 var(--space-6)`，全局视图最后一行底下就多出一条
   空白带，和本项目视图不一致。 */
.global-session-list {
  display: flex;
  flex-direction: column;
}
.global-session-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: calc(6 * var(--dp));
  padding: calc(48 * var(--dp)) calc(20 * var(--dp));
  text-align: center;
  color: var(--text-muted, #8a93a3);
}
.global-session-empty-icon {
  color: color-mix(in srgb, var(--text-primary) 22%, transparent);
  margin-bottom: calc(2 * var(--dp));
}
.global-session-empty-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary, #5b6472);
}
.global-session-empty-desc {
  font-size: var(--font-size-xs);
  line-height: 1.6;
  max-width: 24em;
}
.global-session-list :deep(.session-row:first-child) {
  border-top: none;
}
.global-session-sentinel { height: 1px; }
.global-session-loading-more {
  padding: calc(8 * var(--dp));
  text-align: center;
  font-size: var(--font-size-xs);
  color: var(--text-muted, #8a93a3);
}
.global-session-skeleton {
  padding: var(--space-2) 0;
  /* 真实行（.session-item）左内边距 --space-6（12dp）；之前骨架外层又加了
     12dp 再叠骨架自带 8dp，比真实行多缩进 8dp。 */
  --panel-skeleton-inset: calc(12 * var(--dp));
}
</style>
