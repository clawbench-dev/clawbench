<template>
  <div class="appcenter-panel">
    <ActionBar class="list-header" mode="menu" size="header">
      <div class="appcenter-breadcrumb">
        <Boxes :size="14" class="panel-header-icon" />
        <span>{{ t('nav.appCenter') }}</span>
      </div>
      <RefreshButton
        :size="16"
        class="header-btn"
        :loading="loading"
        :disabled="loading"
        :title="t('hostApps.refresh')"
        @click="reload"
      />
    </ActionBar>

    <div class="appcenter-body">
      <p class="appcenter-desc">{{ t('appCenter.desc') }}</p>

      <ul v-if="items.length" class="appcenter-list">
        <li
          v-for="item in items"
          :key="item.id"
          class="appcenter-row"
          :class="{ 'is-broken': !!item.broken }"
          :data-app-id="item.id"
        >
          <img v-if="item.icon" class="appcenter-icon" :src="item.icon" alt="" aria-hidden="true" />
          <Boxes v-else class="appcenter-icon appcenter-icon-default" :size="26" />

          <div class="appcenter-main">
            <div class="appcenter-line">
              <span class="appcenter-name">{{ item.name }}</span>
              <span class="appcenter-meta">{{ metaFor(item) }}</span>
              <span v-if="item.broken" class="appcenter-bad">{{ t('hostApps.broken') }}</span>
              <span v-if="isHidden(item.id)" class="appcenter-hidden-tag">{{ t('appCenter.hiddenTag') }}</span>
            </div>

            <!-- 坏在哪：原样显示，用户不需要自己去翻日志。
                 用共享的横幅而不是一行红字——同一个"装得不对"，在左栏和应用中心
                 必须是同一种长相。 -->
            <WarningBanner
              v-if="item.broken"
              class="appcenter-reason"
              :title="t('hostApps.broken')"
              :text="item.broken"
            />

            <div class="appcenter-actions">
              <button
                v-if="item.kind === 'hosted' && item.runtime.state !== 'running'"
                class="fbtn"
                :disabled="busy === item.id"
                @click="onStart(item.id)"
              >{{ t('hostApps.start') }}</button>
              <button
                v-if="item.kind === 'hosted' && item.runtime.state === 'running'"
                class="fbtn"
                :disabled="busy === item.id"
                @click="onStop(item.id)"
              >{{ t('hostApps.stop') }}</button>
              <button
                v-if="!item.broken"
                class="fbtn"
                @click="toggleHidden(item.id)"
              >{{ isHidden(item.id) ? t('appCenter.showInDock') : t('appCenter.hideInDock') }}</button>
              <button
                class="fbtn fbtn-danger"
                :disabled="busy === item.id"
                @click="onDelete(item.id, item.name)"
              >{{ t('hostApps.remove') }}</button>
            </div>
          </div>
        </li>
      </ul>

      <EmptyState
        v-else
        :icon="Boxes"
        :title="t('hostApps.manageEmpty')"
        :desc="t('hostApps.manageEmptyHint')"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Boxes } from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import WarningBanner from '@/components/common/WarningBanner.vue'
import '@/assets/modal-footer-btn.css'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import {
  deleteHostApp,
  startHostApp,
  stopHostApp,
  useHostApps,
  type HostApp,
  type HostAppOpResult,
} from '@/composables/useHostApps'

/**
 * 应用中心面板。
 *
 * 这里是"装了什么、什么状态、坏了、怎么管"的唯一入口。以前它是一个挂在左栏
 * 底部的小弹层，只在装过应用时才出现——空着的时候用户根本找不到。做成插件页签
 * 之后它和别的模块一样常驻、可被收进溢出菜单，也有自己的设置页。
 *
 * 应用本身仍然不是插件：它们在左栏长得像插件，但来源是数据目录里的清单。
 */
const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const { apps, broken, loading, isHidden, setHidden, reload } = useHostApps()

/** 好的在前、坏的在后：正在用的东西排在前面。 */
const items = computed<HostApp[]>(() => [...apps.value, ...broken.value])

const busy = ref('')

function metaFor(app: HostApp): string {
  if (app.broken) return app.id
  const base = app.kind === 'hosted' ? t('hostApps.kindHosted') : t('hostApps.kindFrontend')
  const kind = app.hidden ? `${base} · ${t('hostApps.kindCard')}` : base
  if (app.kind === 'frontend') return kind
  switch (app.runtime.state) {
    case 'running': return `${kind} · ${t('hostApps.stateRunning')}`
    case 'starting': return `${kind} · ${t('hostApps.stateStarting')}`
    case 'failed': return `${kind} · ${t('hostApps.stateFailed')}`
    default: return `${kind} · ${t('hostApps.stateStopped')}`
  }
}

function opFailedToast(error: string | null): string {
  return t('hostApps.opFailed', { error: error || t('hostApps.opFailedGeneric') })
}

async function runOp(fn: () => Promise<HostAppOpResult>, id: string): Promise<void> {
  busy.value = id
  try {
    const result = await fn()
    if (!result.runtime) {
      toast.show(opFailedToast(result.error), { type: 'error', duration: 4000 })
      return
    }
    await reload()
  } finally {
    busy.value = ''
  }
}

function onStart(id: string): Promise<void> {
  return runOp(() => startHostApp(id), id)
}

function onStop(id: string): Promise<void> {
  return runOp(() => stopHostApp(id), id)
}

function toggleHidden(id: string): void {
  setHidden(id, !isHidden(id))
}

async function onDelete(id: string, name: string): Promise<void> {
  const ok = await dialog.confirm(t('hostApps.removeConfirm', { name }), {
    title: t('hostApps.remove'),
    confirmText: t('hostApps.remove'),
    dangerous: true,
  })
  if (!ok) return
  busy.value = id
  try {
    const removed = await deleteHostApp(id)
    if (!removed.ok) {
      toast.show(t('hostApps.removeFailed', { error: removed.error || t('hostApps.opFailedGeneric') }), {
        type: 'error',
        duration: 4000,
      })
      return
    }
    await reload()
  } finally {
    busy.value = ''
  }
}
</script>

<style scoped>
/* 面板骨架沿用通知/任务面板：占满高度、头固定、内容自己滚。 */
.appcenter-panel {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--panel-page-bg);
}

/* 头部与通知/任务面板一致（高度、左右内边距、底部分隔线）。 */
.list-header {
  display: flex;
  align-items: center;
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
  gap: var(--space-3);
}

.appcenter-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
  overflow: hidden;
}

/* 头按钮的尺寸/圆角/悬停来自 ActionBar 的 size="header"，这里只补它没有的。 */
.header-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}
.header-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.appcenter-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: var(--space-4) var(--space-6) var(--space-8);
}

.appcenter-desc {
  margin: 0 0 var(--space-4);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: 1.5;
}

.appcenter-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin: 0;
  padding: 0;
  list-style: none;
}

/* 行卡片与任务列表同一套：次级底色 + 细边框 + 中号圆角。 */
.appcenter-row {
  display: flex;
  gap: var(--space-4);
  padding: var(--space-5);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
}

.appcenter-row.is-broken {
  border-color: color-mix(in srgb, #ef4444 55%, var(--border-color));
}

.appcenter-icon {
  width: calc(32 * var(--dp));
  height: calc(32 * var(--dp));
  object-fit: contain;
  border-radius: var(--radius-sm, 6px);
  flex: none;
}

.appcenter-icon-default {
  color: var(--text-secondary);
}

.appcenter-main {
  flex: 1;
  min-width: 0;
}

.appcenter-line {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.appcenter-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.appcenter-meta {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.appcenter-bad {
  font-size: var(--font-size-sm);
  color: #ef4444;
}

.appcenter-hidden-tag {
  padding: 0 var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
}

/* 横幅本身的样子归 `WarningBanner`（橙色底、圆角、图标）；这里只留它在这张
   卡片里的位置——和上面那行名字隔开一点。scoped 规则能到子组件的根元素。 */
.appcenter-reason {
  margin-top: var(--space-3);
  /* 卡片宽度由列表决定，横幅不必再收一道 420dp。 */
  max-width: none;
}

/* 按钮沿用全站 .fbtn（30dp 高、胶囊圆角），不再自己造一套。 */
.appcenter-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
  margin-top: var(--space-4);
}
</style>
