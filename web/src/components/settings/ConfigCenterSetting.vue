<template>
  <div class="cc-panel">
    <div class="cc-panel__desc">{{ t('settings.items.configCenterDesc') }}</div>
    <div class="cc-panel__row">
      <span class="cc-panel__label">{{ t('settings.items.configCenterUrl') }}</span>
      <span class="cc-panel__value mono">{{ status.url || t('settings.items.configCenterNotConfigured') }}</span>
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
    <div class="cc-panel__actions">
      <button
        type="button"
        class="btn btn-primary"
        data-action="config-center-sync"
        :disabled="!status.url || syncing"
        @click="sync"
      >
        {{ syncing ? t('settings.saving') : t('settings.items.configCenterSync') }}
      </button>
    </div>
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

const { t } = useI18n()
const toast = useToast()
const syncing = ref(false)
const status = reactive<Status>({ url: '', last_sync_at: '', last_version: 0, last_error: '' })

async function load() {
  try {
    const res = await apiGet<Status>('/api/config-center')
    Object.assign(status, res)
  } catch (err) {
    appLog.w('ConfigCenterSetting', 'load status failed', err)
  }
}

async function sync() {
  syncing.value = true
  try {
    const res = await apiPost<{ changed?: boolean; version?: number; message?: string }>('/api/config-center', {})
    if (res.changed === false) {
      toast.show(t('settings.items.configCenterUpToDate'), { icon: 'success', type: 'success', duration: 2500 })
    } else {
      toast.show(t('settings.items.configCenterSynced', { version: res.version ?? '' }), { icon: 'success', type: 'success', duration: 3000 })
    }
    await load()
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    toast.show(msg || t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 4000 })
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
.cc-panel__row { display: flex; justify-content: space-between; gap: 12px; }
.cc-panel__label { color: var(--text-secondary); }
.cc-panel__value { word-break: break-all; }
.cc-panel__error { color: var(--danger); font-size: var(--font-size-sm); }
.cc-panel__actions { display: flex; justify-content: flex-end; }
</style>
