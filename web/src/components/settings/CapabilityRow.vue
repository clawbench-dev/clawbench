<template>
  <!-- One row of a capability checklist (per-agent MCP / skills). Both drawers
       used to carry their own copy of this markup AND its styles, so every
       tweak had to be made twice and the two drifted.

       The tick column is a shared `.settings-item__choice`; `mark="lock"` swaps
       it for the caller's slot (a row the agent loads by itself, so a checkbox
       would be a lie). -->
  <component
    :is="mark === 'checkbox' ? 'label' : 'div'"
    class="cap-row"
    :class="{ 'cap-row--off': dimmed, 'cap-row--static': mark !== 'checkbox' }"
    :title="tooltip"
  >
    <span class="cap-row__mark">
      <input
        v-if="mark === 'checkbox'"
        type="checkbox"
        class="settings-item__choice"
        :checked="checked"
        :disabled="disabled"
        @change="emit('toggle', ($event.target as HTMLInputElement).checked)"
      />
      <slot v-else name="mark" />
    </span>
    <div class="cap-row__body">
      <div class="cap-row__head">
        <span class="cap-row__name">{{ name }}</span>
        <span v-if="chip" class="cap-row__chip">{{ chip }}</span>
        <slot v-if="badge || $slots.badge" name="badge">
          <span
            v-if="badge"
            class="cap-row__badge"
            :class="{ 'cap-row__badge--app': badgeTone === 'app' }"
          >{{ badge }}</span>
        </slot>
        <span v-if="note" class="cap-row__note">{{ note }}</span>
      </div>
      <div v-if="description" class="cap-row__desc">{{ description }}</div>
      <div v-if="path" class="cap-row__path">{{ path }}</div>
    </div>
    <span v-if="trailing" class="cap-row__trailing">{{ trailing }}</span>
  </component>
</template>

<script setup lang="ts">
/** `checkbox` = tickable row; `lock` = read-only row whose mark comes from the
 *  `mark` slot (an agent's own skills: it loads them without ClawBench). */
const props = withDefaults(defineProps<{
  name: string
  mark?: 'checkbox' | 'lock'
  checked?: boolean
  disabled?: boolean
  /** Dim the whole row (a row that cannot be ticked, or a locked-off one). */
  dimmed?: boolean
  /** Small outlined label (where it came from). */
  chip?: string
  /** Filled pill (built-in / locked / app). */
  badge?: string
  badgeTone?: 'accent' | 'app'
  /** Warning-coloured line inside the title row (e.g. "this backend cannot use it"). */
  note?: string
  description?: string
  path?: string
  /** Right-aligned tag (an MCP server's transport). */
  trailing?: string
  tooltip?: string
}>(), {
  mark: 'checkbox',
  checked: false,
  disabled: false,
  dimmed: false,
  chip: '',
  badge: '',
  badgeTone: 'accent',
  note: '',
  description: '',
  path: '',
  trailing: '',
  tooltip: undefined,
})

const emit = defineEmits<{ toggle: [checked: boolean] }>()

void props
</script>

<style scoped>
.cap-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
  cursor: pointer;
  position: relative;
}
/* Hairline starts at the text column, not at the row edge. */
.cap-row + .cap-row::before {
  content: '';
  position: absolute;
  top: 0;
  left: calc(42 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}
.cap-row--static {
  cursor: default;
}
/* Grayed AND disabled: a tick that cannot work is worse than no tick. */
.cap-row--off {
  opacity: 0.55;
  cursor: not-allowed;
}
.cap-row__mark {
  display: flex;
  justify-content: center;
  width: calc(18 * var(--dp));
  flex: none;
  padding-top: calc(1 * var(--dp));
  color: var(--text-muted);
}
.cap-row__body {
  flex: 1;
  min-width: 0;
}
.cap-row__head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.cap-row__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.cap-row__chip {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  padding: 0 var(--space-2);
}
.cap-row__badge {
  font-size: var(--font-size-xs);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  border-radius: var(--radius-full);
  padding: 0 var(--space-3);
}
.cap-row__badge--app {
  color: var(--color-green);
  background: color-mix(in srgb, var(--color-green) 14%, transparent);
}
.cap-row__note {
  font-size: var(--font-size-xs);
  color: var(--color-orange);
}
.cap-row__desc {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  margin-top: calc(1 * var(--dp));
}
.cap-row__path {
  color: var(--text-hint);
  font-size: var(--font-size-xs);
  margin-top: calc(1 * var(--dp));
  word-break: break-all;
}
.cap-row__trailing {
  flex: none;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  padding: 0 var(--space-2);
  margin-top: calc(2 * var(--dp));
}
</style>
