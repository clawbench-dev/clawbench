<template>
  <ProviderIcon v-if="provider !== 'command'" tile :provider-id="provider" :name="name" :size="size" />
  <span
    v-else
    class="usage-command-icon"
    :style="{ width: `${size}px`, height: `${size}px` }"
  >
    <Terminal :size="Math.max(10, Math.round(size * 0.5))" />
  </span>
</template>

<script setup lang="ts">
import ProviderIcon from '@/components/common/ProviderIcon.vue'
import { Terminal } from 'lucide-vue-next'

withDefaults(defineProps<{
  provider: string
  name?: string
  size?: number
}>(), {
  name: '',
  size: 20,
})
</script>

<style scoped>
.usage-command-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--text-secondary) 10%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--text-secondary) 10%, transparent);
  color: var(--text-secondary);
}
</style>
