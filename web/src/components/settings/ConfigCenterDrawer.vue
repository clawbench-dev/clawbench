<template>
  <BottomSheet
    :open="open"
    :title="t('settings.items.configCenter')"
    auto
    @close="emit('close')"
  >
    <div class="cc-drawer">
      <ConfigCenterSetting v-if="open" />
    </div>

    <template #footer>
      <button type="button" class="fbtn" data-action="config-center-done" @click="emit('close')">
        {{ t('common.done') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import ConfigCenterSetting from './ConfigCenterSetting.vue'
import '@/assets/modal-footer-btn.css'

defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
</script>

<style scoped>
.cc-drawer {
  padding: 16px;
  display: flex;
  flex-direction: column;
}
</style>
