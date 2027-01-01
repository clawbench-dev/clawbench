<template>
  <!-- 企业登录（AD/LDAP 或公司统一登录），一个下钻抽屉。
       里面的表单就是原来的 EnterpriseLoginSetting——它自带保存与测试按钮，
       抽屉只负责外壳与关闭。 -->
  <BottomSheet
    :open="open"
    :title="t('settings.items.enterpriseLogin')"
    auto
    @close="emit('close')"
  >
    <div class="ent-drawer">
      <!-- `v-if="open"`：表单在挂载时读当前配置，每次打开重新挂载才能拿到最新值。 -->
      <EnterpriseLoginSetting v-if="open" @saved="emit('saved')" />
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" data-action="enterprise-drawer-done" @click="emit('close')">
        {{ t('common.close') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import EnterpriseLoginSetting from './EnterpriseLoginSetting.vue'
import '@/assets/modal-footer-btn.css'

defineProps<{ open: boolean }>()

const emit = defineEmits<{
  close: []
  /** The form saved successfully, so the page's summary row can refresh. */
  saved: []
}>()

const { t } = useI18n()
</script>

<style scoped>
.ent-drawer {
  display: flex;
  flex-direction: column;
}
</style>
