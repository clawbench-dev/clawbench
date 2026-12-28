<template>
  <section class="meeting-card">
    <div v-if="title" class="meeting-card__title">{{ title }}</div>
    <slot />
  </section>
</template>

<script setup lang="ts">
/**
 * One card of the meeting form.
 *
 * 创建会议 and the running meeting's 会议管理 tab draw the SAME card: a bordered
 * panel with an optional muted title over its controls. Before this, each
 * screen laid its controls out as flat hairline-separated sections and the two
 * had already drifted apart — the create form grouped them, the stage did not.
 * The look itself lives in `assets/meeting-form.css` (global, like every other
 * meeting form primitive).
 */
defineProps<{ title?: string }>()
</script>
