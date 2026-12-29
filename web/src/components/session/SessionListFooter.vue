<template>
  <div class="session-list-footer">
    <SessionScopeSwitch
      :model-value="modelValue"
      @update:model-value="$emit('update:modelValue', $event)"
    />
    <button
      ref="sortBtnRef"
      type="button"
      class="session-sort-btn"
      :class="{ 'is-open': menuOpen }"
      :title="t('session.sortMenuTitle')"
      :aria-label="t('session.sortMenuTitle')"
      :aria-expanded="menuOpen"
      data-role="session-sort-btn"
      @click.stop="toggleMenu"
    >
      <ArrowUpDown :size="14" />
      <span class="session-sort-btn-label">{{ currentLabel }}</span>
      <ChevronDown :size="11" class="session-sort-btn-chev" />
    </button>

    <PopupMenu
      :show="menuOpen"
      :target-element="sortBtnRef"
      :menu-items-count="4"
      :max-width="220"
      :scrollbar-lane="false"
      anchor="right"
      @update:show="menuOpen = $event"
    >
      <div class="session-sort-menu" role="menu">
        <div class="session-sort-menu-head">{{ t('session.sortMenuTitle') }}</div>
        <button
          v-for="opt in modeOptions"
          :key="opt.value"
          type="button"
          class="session-sort-menu-item"
          :class="{ active: sort.mode.value === opt.value }"
          :role="'menuitemradio'"
          :aria-checked="sort.mode.value === opt.value"
          :data-sort-mode="opt.value"
          @click.stop="chooseMode(opt.value)"
        >
          <span class="session-sort-menu-check" aria-hidden="true">
            <Check v-if="sort.mode.value === opt.value" :size="14" />
          </span>
          <span class="session-sort-menu-text">{{ opt.label }}</span>
          <span class="session-sort-menu-desc">{{ opt.desc }}</span>
        </button>
        <div class="session-sort-menu-divider" />
        <button
          type="button"
          class="session-sort-menu-item"
          :class="{ active: sort.emptyLast.value }"
          role="menuitemcheckbox"
          :aria-checked="sort.emptyLast.value"
          data-sort-mode="empty-last"
          @click.stop="toggleEmptyLast"
        >
          <span class="session-sort-menu-check" aria-hidden="true">
            <Check v-if="sort.emptyLast.value" :size="14" />
          </span>
          <span class="session-sort-menu-text">{{ t('session.sortEmptyLast') }}</span>
        </button>
      </div>
    </PopupMenu>
  </div>
</template>

<script setup>
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowUpDown, Check, ChevronDown } from 'lucide-vue-next'
import PopupMenu from '@/components/common/PopupMenu.vue'
import SessionScopeSwitch from '@/components/session/SessionScopeSwitch.vue'
import { useSessionSort, setSessionSortMode, setEmptyLast } from '@/composables/useSessionSort'

defineProps({
  /** 'project' | 'global' — passed through to the scope switch. */
  modelValue: { type: String, default: 'project' },
})
defineEmits(['update:modelValue'])

const { t } = useI18n()
const sort = useSessionSort()
const menuOpen = ref(false)
const sortBtnRef = ref(null)

const modeOptions = computed(() => [
  { value: 'recent', label: t('session.sortRecent'), desc: t('session.sortRecentDesc') },
  { value: 'created', label: t('session.sortCreated'), desc: t('session.sortCreatedDesc') },
  { value: 'manual', label: t('session.sortManual'), desc: t('session.sortManualDesc') },
])

const currentLabel = computed(() => {
  const m = modeOptions.value.find(o => o.value === sort.mode.value)
  return m?.label || ''
})

function toggleMenu() {
  menuOpen.value = !menuOpen.value
}

function chooseMode(mode) {
  if (mode === sort.mode.value) return
  setSessionSortMode(mode)
}

function toggleEmptyLast() {
  setEmptyLast(!sort.emptyLast.value)
}
</script>

<style scoped>
/* Footer bar: a strip below the list whose surface is --bg-primary (one step
   away from the list's --bg-secondary) with a 1px top rule. The scope tabs
   hang from that rule (see SessionScopeSwitch); the sort button sits at the
   right, vertically centred, as a flat borderless text button so it reads as
   a utility action next to the tabs rather than a third tab. */
.session-list-footer {
  flex-shrink: 0;
  width: 100%;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
  padding: calc(5 * var(--dp)) calc(10 * var(--dp));
  background: var(--bg-primary, #fff);
  border-top: 1px solid var(--border-color, #dee2e6);
  min-height: calc(36 * var(--dp));
}

.session-sort-btn {
  flex: 0 0 auto;
  align-self: center;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: calc(3 * var(--dp));
  padding: calc(5 * var(--dp)) calc(6 * var(--dp));
  border: none;
  border-radius: var(--radius-xs, 6px);
  background: transparent;
  color: var(--text-secondary, #495057);
  font: inherit;
  font-size: var(--font-size-xs);
  line-height: 1;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--duration-base), background var(--duration-base);
}
.session-sort-btn:hover {
  color: var(--text-primary, #212529);
  background: var(--bg-hover, rgba(0, 0, 0, 0.04));
}
.session-sort-btn.is-open {
  color: var(--accent-color, #4a90d9);
  background: var(--bg-active, rgba(0, 0, 0, 0.08));
}
.session-sort-btn-label {
  max-width: calc(72 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
}
/* Narrow sidebar (min width 220px): the label no longer fits beside the two
   scope tabs — drop it to the icon only (the menu still names the mode). */
@container session-sidebar (max-width: 250px) {
  .session-sort-btn-label { display: none; }
}
.session-sort-btn-chev {
  transition: transform var(--duration-base);
}
.session-sort-btn.is-open .session-sort-btn-chev {
  transform: rotate(180deg);
}
.session-sort-btn:focus-visible {
  outline: 2px solid var(--accent-color, #4a90d9);
  outline-offset: -2px;
}

.session-sort-menu {
  padding: calc(4 * var(--dp));
}
.session-sort-menu-head {
  padding: calc(4 * var(--dp)) calc(8 * var(--dp)) calc(2 * var(--dp));
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #6c757d);
}
.session-sort-menu-item {
  display: flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  width: 100%;
  padding: calc(6 * var(--dp)) calc(8 * var(--dp));
  border: none;
  border-radius: var(--radius-xs, 6px);
  background: transparent;
  color: var(--text-primary, #212529);
  font: inherit;
  font-size: var(--font-size-sm);
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
}
.session-sort-menu-item:hover {
  background: var(--bg-hover, rgba(0, 0, 0, 0.04));
}
.session-sort-menu-check {
  width: calc(14 * var(--dp));
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--accent-color, #4a90d9);
}
.session-sort-menu-text {
  flex: 1;
}
.session-sort-menu-desc {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #6c757d);
}
.session-sort-menu-divider {
  height: 1px;
  margin: calc(4 * var(--dp)) 0;
  background: var(--border-color, #dee2e6);
}
</style>
