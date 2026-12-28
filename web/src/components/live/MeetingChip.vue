<template>
  <button
    class="meeting-chip"
    :class="{ 'meeting-chip--on': on }"
    type="button"
    :disabled="disabled"
    :aria-pressed="on"
    @click="emit('toggle')"
  >
    <slot />
    <span class="meeting-chip__dot" aria-hidden="true" />
  </button>
</template>

<script setup lang="ts">
/**
 * One room-level option as a pill switch: icon, label, and a dot that turns
 * green when on. It is a `<button>` with `aria-pressed` rather than a checkbox
 * so a row of them reads as a toolbar of choices — the same pill on 创建会议
 * (允许成员发言 / 允许成员共享屏幕 / AI 听记) and in the running meeting's
 * 会议管理 tab (the same three plus 关键画面). The look lives in
 * `assets/meeting-form.css`.
 */
defineProps<{ on: boolean; disabled?: boolean }>()
const emit = defineEmits<{ toggle: [] }>()
</script>
