<template>
  <!-- 弹出式面板：从应用区的"管理"按钮打开，盖在左侧栏上方。 -->
  <div v-if="open" class="host-apps-manager" role="dialog" :aria-label="t('hostApps.manageTitle')">
    <div class="host-apps-manager-head">
      <span class="host-apps-manager-title">{{ t('hostApps.manageTitle') }}</span>
      <div class="host-apps-manager-head-actions">
        <!-- 在数据目录里手动换了应用（加一个、改个清单）之后，不重启也要能看见。 -->
        <button
          class="host-apps-manager-refresh"
          :aria-label="t('hostApps.refresh')"
          :title="t('hostApps.refresh')"
          :disabled="loading"
          @click="onRefresh"
        >{{ t('hostApps.refresh') }}</button>
        <button class="host-apps-manager-close" :aria-label="t('common.close')" @click="emit('close')">×</button>
      </div>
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

    <template v-else>
      <p class="host-apps-manager-empty">{{ t('hostApps.manageEmpty') }}</p>
      <p class="host-apps-manager-hint">{{ t('hostApps.manageEmptyHint') }}</p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  deleteHostApp,
  loadHostApps,
  startHostApp,
  stopHostApp,
  useHostApps,
  type HostApp,
  type HostAppOpResult,
} from '@/composables/useHostApps'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'

/**
 * 应用管理：装了什么、什么状态、坏在哪、怎么删。
 *
 * 为什么是左栏弹出的面板而不是设置页里的一页：它管的是**左边这一栏里有什么**，
 * 和"功能编排"是同一类事情，放在被它影响的东西旁边比埋进设置目录容易找到。
 *
 * 为什么没有"安装"按钮：装应用就是把一个目录放进数据目录。这里不提供上传，
 * 也不做假的安装流程——给一个按不动的按钮比不给更糟。
 */
const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const { apps, broken, loading, lastError } = useHostApps()

/**
 * 失败 toast 的文案。
 *
 * 原因取自**这一次**操作的返回值（`useHostApps` 的结果里带回原因），不读模块级
 * `lastError`——它是共享状态，可能已被另一次操作覆盖成 null。拿不到原因也必须有
 * 一句说明，否则半截 "失败：" 比不弹更糟。
 */
function opFailedToast(error: string | null): string {
  return t('hostApps.opFailed', { error: error || t('hostApps.opFailedGeneric') })
}

function removeFailedToast(error: string | null): string {
  return t('hostApps.removeFailed', { error: error || t('hostApps.opFailedGeneric') })
}

/** 好的在前、坏的在后：正在用的东西排在前面。 */
const items = computed<HostApp[]>(() => [...apps.value, ...broken.value])

/**
 * 打开面板时重拉一次。
 *
 * 用户点这个入口，多半就是刚把应用目录拷进数据目录、想确认装上了没有。不重拉
 * 的话他看到的是打开前那份列表，还得自己再点"刷新"——那一步没有道理要他做。
 */
watch(
  () => props.open,
  (open) => {
    if (open) void loadHostApps()
  },
)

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

async function onRefresh(): Promise<void> {
  // 以**本次**拉取的结果为准，而不是读上一次留下的值：那会让一次成功的刷新也弹出
  // 一条假的错误。`loadHostApps` 成功会把 `lastError` 清空、失败才写入，所以
  // 拉完读到非空就一定是这一次的错误。
  await loadHostApps()
  const err = lastError.value
  if (err) toast.show(opFailedToast(err), { type: 'error', duration: 4000 })
}

/** 起停：失败要说出来，成功后整表重拉（坏应用修好清单后状态会变）。 */
async function runOp(fn: () => Promise<HostAppOpResult>, id: string): Promise<void> {
  busy.value = id
  try {
    const result = await fn()
    if (!result.runtime) {
      toast.show(opFailedToast(result.error), { type: 'error', duration: 4000 })
      return
    }
    await loadHostApps()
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
      toast.show(removeFailedToast(removed.error), { type: 'error', duration: 4000 })
      return
    }
    // 别处（另一个标签页，或清单里还有它的残留）可能让本地过滤不完整，重拉一次
    // 才是真相；它比回写单行贵一点点，但这里是人点出来的动作，不是热路径。
    await loadHostApps()
  } finally {
    busy.value = ''
  }
}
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

.host-apps-manager-head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.host-apps-manager-refresh {
  border: 0;
  background: transparent;
  font: inherit;
  font-size: 0.75rem;
  color: var(--color-text-secondary, #666);
  cursor: pointer;
}

.host-apps-manager-refresh:disabled {
  cursor: default;
  opacity: 0.6;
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

.host-apps-manager-hint {
  margin: 0 0 8px;
  color: var(--color-text-secondary, #666);
  font-size: 0.75rem;
  line-height: 1.5;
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
