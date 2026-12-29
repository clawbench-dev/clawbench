<template>
  <div class="cc-panel">
    <div class="cc-panel__desc">{{ t('settings.items.configCenterDesc') }}</div>
    <div v-if="loading" class="cc-panel__loading">{{ t('common.loading') }}</div>
    <template v-else>
      <div v-if="loadError" class="cc-panel__error">
        <span>{{ t('settings.items.configCenterLoadFailed') }}：{{ loadError }}</span>
        <button
          type="button"
          class="fbtn cc-panel__retry"
          data-action="config-center-retry"
          @click="load"
        >
          {{ t('settings.items.configCenterRetry') }}
        </button>
      </div>
      <template v-else>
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
        <div v-if="status.last_error" class="cc-panel__error">{{ status.last_error }}</div>
      </template>
      <div class="cc-panel__actions">
        <button
          type="button"
          class="fbtn fbtn-primary"
          data-action="config-center-sync"
          :disabled="!status.url || syncing || !!loadError"
          @click="sync"
        >
          {{ syncing ? t('common.saving') : t('settings.items.configCenterSync') }}
        </button>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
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
</script>

<style scoped>
.cc-panel { display: flex; flex-direction: column; gap: 12px; }
.cc-panel__desc { color: var(--text-secondary); font-size: var(--font-size-sm); }
.cc-panel__loading { color: var(--text-secondary); }
.cc-panel__row { display: flex; justify-content: space-between; gap: 12px; }
.cc-panel__label { color: var(--text-secondary); }
.cc-panel__value { word-break: break-all; }
.cc-panel__mono { font-family: var(--font-mono); }
.cc-panel__error { color: var(--color-danger); font-size: var(--font-size-sm); display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.cc-panel__retry { flex-shrink: 0; }
.cc-panel__actions { display: flex; justify-content: flex-end; }
</style>
