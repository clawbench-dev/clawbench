<template>
  <!-- Terminal-panel drawer: manage the saved SSH connections (list + create /
       edit / test / delete / import). This is the primary place — the settings
       page has the same list embedded under the terminal settings page, but
       the terminal is where you actually use them. -->
  <BottomSheet :open="open" size="wide" :title="t('terminal.sshManageTitle')" @close="close">
    <template #header>
      <ArrowLeftRight :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ t('terminal.sshManageTitle') }}</span>
    </template>
    <SshConnectionsPanel @changed="onChanged" />
  </BottomSheet>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { ArrowLeftRight } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SshConnectionsPanel from './SshConnectionsPanel.vue'

defineProps<{ open: boolean }>()
const emit = defineEmits<{
  close: []
  /** The saved list changed — the SSH dialog re-reads it next time it opens. */
  changed: []
}>()

const { t } = useI18n()

function close() {
  emit('close')
}

function onChanged() {
  emit('changed')
}
</script>
