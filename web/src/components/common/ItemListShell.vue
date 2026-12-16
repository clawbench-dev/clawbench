<template>
  <div class="item-list-shell__content">
    <VueDraggable
      :model-value="items"
      class="item-list-shell__list"
      handle=".drag-handle"
      @update:model-value="updateItems"
      @end="emit('end')"
    >
      <slot />
    </VueDraggable>
  </div>
</template>

<script setup lang="ts">
import { VueDraggable } from 'vue-draggable-plus'

interface ItemWithId { id: number }

const props = defineProps<{
  items: ItemWithId[]
}>()

const emit = defineEmits<{
  'update:items': [value: ItemWithId[]]
  end: []
}>()

// v-model on a generic array loses the element type in the template.
function updateItems(value: unknown) {
  emit('update:items', value as ItemWithId[])
}
void props
</script>

<style>
.item-list-shell__content {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
}

.item-list-shell__list {
  flex: 1;
  overflow-y: auto;
  padding: var(--space-2) 0;
}

.item-list-shell__item {
  border-bottom: 1px solid var(--border-color, #e5e5e5);
}

.item-list-shell__item:last-child {
  border-bottom: none;
}

.item-list-shell__row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  transition: background var(--duration-base);
}

@media (hover: hover) {
  .item-list-shell__row:hover {
    background: var(--bg-tertiary, #f5f5f5);
  }
}

.drag-handle {
  cursor: grab;
  color: var(--text-muted, #999);
  font-size: var(--font-size-2xl);
  line-height: 1;
  user-select: none;
  padding: 0 var(--space-1);
}

.drag-handle:active {
  cursor: grabbing;
}

.item-list-shell__label {
  flex-shrink: 0;
  font-weight: var(--font-weight-medium);
  max-width: calc(100 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  display: flex;
  align-items: center;
  gap: calc(3 * var(--dp));
}

.item-list-shell__cmd {
  flex: 1;
  min-width: 0;
  color: var(--text-muted, #999);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.item-list-shell__action {
  background: none;
  border: none;
  color: var(--text-muted, #999);
  cursor: pointer;
  padding: var(--space-2);
  display: flex;
  align-items: center;
  border-radius: var(--radius-xs);
  transition: background var(--duration-base), color var(--duration-base);
}

@media (hover: hover) {
  .item-list-shell__action:hover {
    background: var(--bg-tertiary, #f0f0f0);
    color: var(--text-primary);
  }

  .item-list-shell__action.danger:hover {
    color: #e53e3e;
  }
}

.item-list-shell__delete-confirm {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-5) var(--space-3) calc(28 * var(--dp));
  background: color-mix(in srgb, #e53e3e 8%, transparent);
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #666);
}

.item-list-shell__confirm-btn {
  padding: calc(3 * var(--dp)) var(--space-5);
  border: 1px solid var(--border-color, #ddd);
  border-radius: var(--radius-xs);
  font-size: var(--font-size-sm);
  cursor: pointer;
  background: var(--bg-primary, #fff);
  color: var(--text-primary);
}

.item-list-shell__confirm-btn.delete {
  background: #e53e3e;
  color: #fff;
  border-color: #e53e3e;
}

.item-list-shell__confirm-btn.cancel {
  color: var(--text-muted, #999);
}

.bs-header-actions {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.create-btn {
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border: none;
  background: none;
  color: var(--accent-color, #0066cc);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-xs);
  transition: background var(--duration-base), color var(--duration-base);
}

.create-btn.danger {
  color: #e53e3e;
}

@media (hover: hover) {
  .create-btn:hover {
    background: rgba(0, 102, 204, 0.1);
  }

  .create-btn.danger:hover {
    background: color-mix(in srgb, #e53e3e 12%, transparent);
  }
}

.item-list-shell__empty {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  padding: var(--space-8);
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

.item-list-shell__empty-hint {
  font-size: var(--font-size-sm);
  text-align: center;
  opacity: var(--opacity-muted);
}

/* PopupMenu teleports to body — these styles must be unscoped */
.menu-item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4) var(--space-6);
  border: none;
  background: none;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  cursor: pointer;
  text-align: left;
}

@media (hover: hover) {
  .menu-item:hover {
    background: var(--bg-tertiary, #f0f0f0);
  }
}
</style>
