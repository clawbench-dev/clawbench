<template>
  <Teleport to="body">
    <div v-if="open" class="cc-drawer__mask" @click.self="emit('close')">
      <div class="cc-drawer" role="dialog" aria-modal="true">
        <div class="cc-drawer__header">
          <span>{{ t('settings.items.configCenter') }}</span>
          <button type="button" class="fbtn" data-action="config-center-done" @click="emit('close')">
            {{ t('common.done') }}
          </button>
        </div>
        <div class="cc-drawer__body">
          <ConfigCenterSetting v-if="open" />
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import '@/assets/modal-footer-btn.css'
import ConfigCenterSetting from './ConfigCenterSetting.vue'

defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
</script>

<style scoped>
.cc-drawer__mask { position: fixed; inset: 0; background: rgba(0, 0, 0, 0.4); display: flex; justify-content: flex-end; z-index: 1000; }
.cc-drawer { width: min(520px, 100vw); height: 100%; background: var(--bg-primary); display: flex; flex-direction: column; }
.cc-drawer__header { display: flex; align-items: center; justify-content: space-between; padding: 16px; border-bottom: 1px solid var(--border-color); }
.cc-drawer__body { padding: 16px; overflow: auto; }
</style>
