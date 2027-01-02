<template>
  <BottomSheet
    :open="open"
    :title="t('settings.items.configCenter')"
    auto
    @close="emit('close')"
  >
    <div class="cc-drawer">
      <ConfigCenterSetting v-if="open" ref="panel" />
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" data-action="config-center-done" @click="emit('close')">
        {{ t('common.done') }}
      </button>
      <button
        v-if="loadError"
        type="button"
        class="fbtn fbtn--lg fbtn-primary"
        data-action="config-center-retry"
        @click="panel?.load()"
      >
        {{ t('settings.items.configCenterRetry') }}
      </button>
      <button
        v-else
        type="button"
        class="fbtn fbtn--lg fbtn-primary"
        data-action="config-center-sync"
        :disabled="!canSync"
        @click="panel?.sync()"
      >
        {{ syncing ? t('common.saving') : t('settings.items.configCenterSync') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import ConfigCenterSetting from './ConfigCenterSetting.vue'
import '@/assets/modal-footer-btn.css'

defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()

const panel = ref<InstanceType<typeof ConfigCenterSetting> | null>(null)
// 子组件自己的状态直接透到 Footer 的按钮上：抽屉只搬运，不再另算一份。
const loadError = computed(() => panel.value?.loadError ?? '')
const syncing = computed(() => panel.value?.syncing ?? false)
const canSync = computed(() => panel.value?.canSync ?? false)
</script>

<style scoped>
.cc-drawer {
  display: flex;
  flex-direction: column;
}
</style>
