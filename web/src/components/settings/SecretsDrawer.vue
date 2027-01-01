<template>
  <!-- 凭证（加密存储），一个下钻抽屉。
       列表、新增/编辑、删除与主密钥轮换都在原来的 SecretsSetting 里，抽屉只负责
       外壳与关闭。 -->
  <BottomSheet
    :open="open"
    :title="t('settings.secrets.title')"
    auto
    @close="emit('close')"
  >
    <div class="secrets-drawer">
      <!-- `v-if="open"`：列表在挂载时拉一次，每次打开重新挂载才会看到最新清单。 -->
      <SecretsSetting v-if="open" @changed="emit('changed')" />
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" data-action="secrets-drawer-done" @click="emit('close')">
        {{ t('common.close') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SecretsSetting from './SecretsSetting.vue'
import '@/assets/modal-footer-btn.css'

defineProps<{ open: boolean }>()

const emit = defineEmits<{
  close: []
  /** A credential was added, edited or deleted — the count row is stale. */
  changed: []
}>()

const { t } = useI18n()
</script>

<style scoped>
.secrets-drawer {
  display: flex;
  flex-direction: column;
}
</style>
