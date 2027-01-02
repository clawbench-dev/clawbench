<template>
  <div class="cc-panel">
    <div class="cc-panel__desc">{{ t('settings.items.configCenterDesc') }}</div>

    <div v-if="loading" class="cc-panel__hint">
      <LoadingIndicator size="sm" inline />
      {{ t('common.loading') }}
    </div>

    <template v-else>
      <div v-if="loadError" class="cc-msg cc-msg--error">
        {{ t('settings.items.configCenterLoadFailedDetail', { error: loadError }) }}
      </div>
      <template v-else>
        <div class="cc-panel__list">
          <div class="cc-panel__row">
            <span class="cc-panel__label">{{ t('settings.items.configCenterUrl') }}</span>
            <span class="cc-panel__value cc-panel__mono">{{ status.url || t('settings.items.configCenterNotConfigured') }}</span>
          </div>
          <div class="cc-panel__row">
            <span class="cc-panel__label">{{ t('settings.items.configCenterLastSync') }}</span>
            <span class="cc-panel__value">{{ status.last_sync_at || '—' }}</span>
          </div>
          <div class="cc-panel__row">
            <span class="cc-panel__label">{{ t('settings.items.configCenterVersion') }}</span>
            <span class="cc-panel__value">{{ status.last_version || '—' }}</span>
          </div>
        </div>
        <div v-if="status.last_error" class="cc-msg cc-msg--error">{{ status.last_error }}</div>
      </template>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { useToast } from '@/composables/useToast'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'

interface Status {
  url: string
  last_sync_at: string
  last_version: number
  last_error: string
}

interface SyncResult {
  changed?: boolean
  version?: number
  restart_required?: boolean
  message?: string
}

const { t } = useI18n()
const toast = useToast()
const loading = ref(true)
const loadError = ref('')
const syncing = ref(false)
const status = reactive<Status>({ url: '', last_sync_at: '', last_version: 0, last_error: '' })
/** 「立即同步」能不能点：读状态失败或没配地址时都不给点。 */
const canSync = computed(() => !loading.value && !loadError.value && !!status.url && !syncing.value)

function errText(err: unknown, fallback: string): string {
  if (err && typeof err === 'object') {
    const e = err as { serverMessage?: string; message?: string }
    if (e.serverMessage) return e.serverMessage
    if (e.message) return e.message
  }
  return typeof err === 'string' && err ? err : fallback
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const res = await apiGet<Status>('/api/config-center')
    Object.assign(status, res)
  } catch (err) {
    appLog.w('ConfigCenterSetting', 'load status failed', err)
    loadError.value = errText(err, t('settings.items.configCenterLoadFailed'))
  } finally {
    loading.value = false
  }
}

async function sync() {
  syncing.value = true
  try {
    // The server may spend up to its own 10s fetch budget before answering.
    const res = await apiPost<SyncResult>('/api/config-center', {}, { timeoutMs: 20000 })
    if (res.changed === false) {
      toast.show(t('settings.items.configCenterUpToDate'), { icon: 'success', type: 'success', duration: 2500 })
    } else if (res.restart_required) {
      toast.show(t('settings.items.configCenterSyncedRestart', { version: res.version ?? '' }), { icon: 'success', type: 'success', duration: 4000 })
    } else {
      toast.show(t('settings.items.configCenterSynced', { version: res.version ?? '' }), { icon: 'success', type: 'success', duration: 3000 })
    }
    await load()
  } catch (err) {
    toast.show(errText(err, t('settings.saveFailed')), { icon: 'warning', type: 'error', duration: 4000 })
    await load()
  } finally {
    syncing.value = false
  }
}

onMounted(load)

// 抽屉的 Footer 上放「立即同步 / 重试」按钮，这里只把状态和动作交出去。
defineExpose({ load, sync, loading, loadError, syncing, canSync })
</script>

<style scoped>
.cc-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  /* 抽屉正文自带的留白：bs-body 自己没有内边距（见 BottomSheet），
     这里对齐 TlsCertPanel / SecretsSetting 的内缩。 */
  padding: var(--space-6) var(--space-7);
}

.cc-panel__desc,
.cc-panel__hint {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.cc-panel__hint {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

/* 三条事实一行一条，收进一块带描边的列表（抽屉里不用 SettingsCard：
   卡底和抽屉面板同为 --bg-secondary，会看不出边界）。 */
.cc-panel__list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.cc-panel__row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-5);
  font-size: var(--font-size-md);
}

.cc-panel__row + .cc-panel__row {
  border-top: 1px solid var(--border-color);
}

.cc-panel__label {
  flex: 0 0 auto;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.cc-panel__value {
  min-width: 0;
  color: var(--text-primary);
  text-align: right;
  overflow-wrap: anywhere;
}

.cc-panel__mono {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
}

.cc-msg {
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-sm);
  overflow-wrap: anywhere;
}

.cc-msg--error {
  background: color-mix(in srgb, var(--color-red, #dc2626) 10%, transparent);
  color: var(--color-red, #dc2626);
}
</style>
