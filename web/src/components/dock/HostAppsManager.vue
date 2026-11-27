<template>
  <!-- 弹出式面板：从应用区的"管理"按钮打开，盖在左侧栏上方。 -->
  <div v-if="open" class="host-apps-manager" role="dialog" :aria-label="t('hostApps.manageTitle')">
    <div class="host-apps-manager-head">
      <span class="host-apps-manager-title">{{ t('hostApps.manageTitle') }}</span>
      <button class="host-apps-manager-close" :aria-label="t('common.close')" @click="emit('close')">×</button>
    </div>

    <p class="host-apps-manager-desc">{{ t('hostApps.manageDesc') }}</p>

    <ul v-if="items.length" class="host-apps-manager-list">
      <li v-for="item in items" :key="item.id" class="host-apps-manager-row" :class="{ 'is-broken': !!item.broken }">
        <div class="host-apps-manager-line">
          <span class="host-apps-manager-name">{{ item.name }}</span>
          <span class="host-apps-manager-meta">{{ metaFor(item) }}</span>
          <span v-if="item.broken" class="host-apps-manager-bad">{{ t('hostApps.broken') }}</span>
        </div>
        <!-- 坏在哪：把这句原因原样显示出来。用户不需要自己去翻日志。 -->
        <p v-if="item.broken" class="host-apps-manager-reason">{{ item.broken }}</p>
        <div class="host-apps-manager-actions">
          <button
            v-if="item.kind === 'hosted' && item.runtime.state !== 'running'"
            class="host-apps-manager-btn"
            :disabled="busy === item.id"
            @click="onStart(item.id)"
          >{{ t('hostApps.start') }}</button>
          <button
            v-if="item.kind === 'hosted' && item.runtime.state === 'running'"
            class="host-apps-manager-btn"
            :disabled="busy === item.id"
            @click="onStop(item.id)"
          >{{ t('hostApps.stop') }}</button>
          <button
            class="host-apps-manager-btn is-danger"
            :disabled="busy === item.id"
            @click="onDelete(item.id, item.name)"
          >{{ t('hostApps.remove') }}</button>
        </div>
      </li>
    </ul>

    <p v-else class="host-apps-manager-empty">{{ t('hostApps.manageEmpty') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  deleteHostApp,
  startHostApp,
  stopHostApp,
  useHostApps,
  type HostApp,
} from '@/composables/useHostApps'
import { useDialog } from '@/composables/useDialog'

/**
 * 应用管理：装了什么、什么状态、坏在哪、怎么删。
 *
 * 为什么是左栏弹出的面板而不是设置页里的一页：它管的是**左边这一栏里有什么**，
 * 和"功能编排"是同一类事情，放在被它影响的东西旁边比埋进设置目录容易找到。
 *
 * 为什么没有"安装"按钮：装应用就是把一个目录放进数据目录。这里不提供上传，
 * 也不做假的安装流程——给一个按不动的按钮比不给更糟。
 */
defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const { t } = useI18n()
const dialog = useDialog()
const { apps, broken } = useHostApps()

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

async function onStart(id: string): Promise<void> {
  busy.value = id
  try {
    await startHostApp(id)
  } finally {
    busy.value = ''
  }
}

async function onStop(id: string): Promise<void> {
  busy.value = id
  try {
    await stopHostApp(id)
  } finally {
    busy.value = ''
  }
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
    await deleteHostApp(id)
  } finally {
    busy.value = ''
  }
}

defineExpose({ refresh: () => items.value })
</script>

<style scoped>
.host-apps-manager {
  position: absolute;
  inset-block-end: 8px;
  inset-inline-start: calc(100% + 8px);
  z-index: var(--z-popover, 1200);
  width: 320px;
  max-height: 70vh;
  overflow: auto;
  padding: 12px;
  border: 1px solid var(--color-border, #ddd);
  border-radius: 10px;
  background: var(--color-bg-primary, #fff);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.16);
  font-size: 0.8125rem;
}

.host-apps-manager-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 6px;
}

.host-apps-manager-title {
  font-weight: 600;
}

.host-apps-manager-close {
  border: 0;
  background: transparent;
  font-size: 1.125rem;
  line-height: 1;
  cursor: pointer;
  color: inherit;
}

.host-apps-manager-desc,
.host-apps-manager-empty {
  margin: 0 0 8px;
  color: var(--color-text-secondary, #666);
}

.host-apps-manager-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.host-apps-manager-row {
  padding: 8px;
  border: 1px solid var(--color-border, #ddd);
  border-radius: 8px;
}

.host-apps-manager-row.is-broken {
  border-color: var(--color-text-danger, #c0392b);
}

.host-apps-manager-line {
  display: flex;
  align-items: baseline;
  gap: 6px;
  flex-wrap: wrap;
}

.host-apps-manager-name {
  font-weight: 600;
}

.host-apps-manager-meta,
.host-apps-manager-bad {
  color: var(--color-text-secondary, #666);
  font-size: 0.75rem;
}

.host-apps-manager-bad {
  color: var(--color-text-danger, #c0392b);
}

.host-apps-manager-reason {
  margin: 4px 0 0;
  font-size: 0.75rem;
  color: var(--color-text-danger, #c0392b);
  word-break: break-all;
}

.host-apps-manager-actions {
  display: flex;
  gap: 6px;
  margin-top: 6px;
}

.host-apps-manager-btn {
  padding: 3px 10px;
  border: 1px solid var(--color-border, #ddd);
  border-radius: 6px;
  background: var(--color-bg-secondary, #f5f5f5);
  font: inherit;
  font-size: 0.75rem;
  cursor: pointer;
}

.host-apps-manager-btn:disabled {
  cursor: default;
  opacity: 0.6;
}

.host-apps-manager-btn.is-danger {
  color: var(--color-text-danger, #c0392b);
}
</style>
