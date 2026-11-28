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

            <!-- 坏在哪：原样显示，用户不需要自己去翻日志。 -->
            <p v-if="item.broken" class="appcenter-reason">{{ item.broken }}</p>

            <div class="appcenter-actions">
              <button
                v-if="item.kind === 'hosted' && item.runtime.state !== 'running'"
                class="appcenter-btn"
                :disabled="busy === item.id"
                @click="onStart(item.id)"
              >{{ t('hostApps.start') }}</button>
              <button
                v-if="item.kind === 'hosted' && item.runtime.state === 'running'"
                class="appcenter-btn"
                :disabled="busy === item.id"
                @click="onStop(item.id)"
              >{{ t('hostApps.stop') }}</button>
              <button
                v-if="!item.broken"
                class="appcenter-btn"
                @click="toggleHidden(item.id)"
              >{{ isHidden(item.id) ? t('appCenter.showInDock') : t('appCenter.hideInDock') }}</button>
              <button
                class="appcenter-btn is-danger"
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
  const kind = app.kind === 'hosted' ? t('hostApps.kindHosted') : t('hostApps.kindFrontend')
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
.appcenter-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.appcenter-breadcrumb {
  display: flex;
  align-items: center;
  gap: 6px;
  font-weight: 600;
}

.appcenter-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 10px 12px 16px;
}

.appcenter-desc {
  margin: 0 0 10px;
  color: var(--color-text-secondary, #666);
  font-size: 0.8125rem;
  line-height: 1.5;
}

.appcenter-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.appcenter-row {
  display: flex;
  gap: 10px;
  padding: 10px;
  border: 1px solid var(--color-border, #ddd);
  border-radius: 8px;
}

.appcenter-row.is-broken {
  border-color: var(--color-text-danger, #c0392b);
}

.appcenter-icon {
  width: 26px;
  height: 26px;
  object-fit: contain;
  border-radius: 4px;
  flex: none;
}

.appcenter-icon-default {
  color: var(--color-text-secondary, #666);
}

.appcenter-main {
  flex: 1;
  min-width: 0;
}

.appcenter-line {
  display: flex;
  align-items: baseline;
  gap: 6px;
  flex-wrap: wrap;
}

.appcenter-name {
  font-weight: 600;
}

.appcenter-meta,
.appcenter-bad,
.appcenter-hidden-tag {
  color: var(--color-text-secondary, #666);
  font-size: 0.75rem;
}

.appcenter-bad {
  color: var(--color-text-danger, #c0392b);
}

.appcenter-hidden-tag {
  padding: 0 5px;
  border: 1px solid var(--color-border, #ddd);
  border-radius: 999px;
}

.appcenter-reason {
  margin: 4px 0 0;
  font-size: 0.75rem;
  color: var(--color-text-danger, #c0392b);
  word-break: break-all;
}

.appcenter-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}

.appcenter-btn {
  padding: 3px 10px;
  border: 1px solid var(--color-border, #ddd);
  border-radius: 6px;
  background: var(--color-bg-secondary, #f5f5f5);
  font: inherit;
  font-size: 0.75rem;
  cursor: pointer;
}

.appcenter-btn:disabled {
  cursor: default;
  opacity: 0.6;
}

.appcenter-btn.is-danger {
  color: var(--color-text-danger, #c0392b);
}
</style>
