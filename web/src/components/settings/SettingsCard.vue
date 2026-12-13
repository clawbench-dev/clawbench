<template>
  <div class="settings-card">
    <div class="settings-card__body">
      <div v-if="title || $slots.actions" class="settings-card__header">
        <span v-if="title" class="settings-card__header-title">{{ title }}</span>
        <!-- Optional header actions (e.g. the agent page's refresh). Kept in
             the header row so an action that reloads the whole card reads as
             belonging to it, not to one row inside. -->
        <span v-if="$slots.actions" class="settings-card__header-actions">
          <slot name="actions" />
        </span>
      </div>
      <slot />
    </div>
  </div>
</template>

<script setup lang="ts">
defineProps<{
  title?: string
}>()
</script>

<style scoped>
.settings-card {
  margin-bottom: var(--space-4);
}

/* Compact iOS-style card: the surface step above the shared page surface
   (--panel-page-bg). The page used to be the darker step and the card the
   lighter one; unifying the page with the other tabs flipped the polarity. */
.settings-card__body {
  border-radius: var(--radius-md);
  overflow: hidden;
  background: var(--bg-secondary);
}

/* Group title inside the card, distinct from card body and page background */
.settings-card__header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  padding: calc(4 * var(--dp)) var(--space-7);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
  font-weight: var(--font-weight-medium);
  position: relative;
  background: var(--bg-tertiary);
}

.settings-card__header-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.settings-card__header-actions {
  margin-left: auto;
  display: flex;
  align-items: center;
  flex-shrink: 0;
}

/* Inside the card, items become transparent rows with an inset divider.
   5dp vertical padding + the 24dp control = a 34dp row; the 30dp baseline
   this used to match was the pill height, so the padding shrinks with it. */
.settings-card__body :deep(.settings-item) {
  background: transparent;
  padding: calc(5 * var(--dp)) var(--space-7);
}
.settings-card__body :deep(.settings-item::after) {
  left: calc(16 * var(--dp));
}
.settings-card__body :deep(.settings-item:last-child::after) {
  display: none;
}
</style>
