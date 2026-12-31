<template>
  <div class="session-list-footer">
    <SessionScopeSwitch
      :model-value="modelValue"
      @update:model-value="$emit('update:modelValue', $event)"
    />
    <!-- Tag filter: only exists while the displayed scope has tags in use.
         It replaced the chip bar that used to sit above the list and cost
         vertical space on every screen. -->
    <button
      v-if="tags.length > 0"
      ref="filterBtnRef"
      type="button"
      class="session-sort-btn session-filter-btn"
      :class="{ 'is-open': filterOpen, 'is-active': !!activeTag }"
      :title="activeTag ? t('sessionTags.filterTitle') + ' · ' + activeTag : t('sessionTags.filterTitle')"
      :aria-label="t('sessionTags.filterTitle')"
      :aria-expanded="filterOpen"
      data-role="session-tag-filter-btn"
      @click.stop="toggleFilterMenu"
    >
      <Filter :size="14" />
      <span class="session-sort-btn-label">{{ activeTag || t('sessionTags.filterButton') }}</span>
      <ChevronDown :size="11" class="session-sort-btn-chev" />
    </button>

    <PopupMenu
      :show="filterOpen"
      :target-element="filterBtnRef"
      :menu-items-count="tags.length + 1"
      :max-width="220"
      :scrollbar-lane="false"
      anchor="right"
      @update:show="filterOpen = $event"
    >
      <div class="session-tag-filter-menu" role="menu">
        <div class="session-sort-menu-head">{{ t('sessionTags.filterTitle') }}</div>
        <!-- Each option is a tag chip in the tag's own colour, same shape as
             the chips on the session rows — no leading check column, so the
             label starts at the menu's left edge. Selected = filled accent. -->
        <div class="session-tag-filter-chips">
          <button
            v-for="tag in tags"
            :key="tag.name"
            type="button"
            class="session-tag-chip"
            :class="{ active: activeTag === tag.name }"
            :style="chipStyle(tag.name)"
            role="menuitemradio"
            :aria-checked="activeTag === tag.name"
            :data-tag-filter="tag.name"
            :title="tag.name"
            @click.stop="chooseTag(tag.name)"
          >
            <span class="session-tag-chip-name">{{ tag.name }}</span>
            <span v-if="tag.count > 0" class="session-tag-chip-count">{{ tag.count }}</span>
          </button>
        </div>
        <template v-if="activeTag">
          <div class="session-sort-menu-divider" />
          <button
            type="button"
            class="session-sort-menu-item"
            role="menuitem"
            data-tag-filter-clear
            @click.stop="chooseTag('')"
          >
            <span class="session-sort-menu-text">{{ t('sessionTags.filterClear') }}</span>
          </button>
        </template>
      </div>
    </PopupMenu>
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
      :menu-items-count="modelValue === 'global' ? 5 : 4"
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
          v-if="modelValue === 'global'"
          type="button"
          class="session-sort-menu-item"
          :class="{ active: sort.groupByProject.value }"
          role="menuitemcheckbox"
          :aria-checked="sort.groupByProject.value"
          data-sort-mode="group-by-project"
          @click.stop="toggleGroupByProject"
        >
          <span class="session-sort-menu-check" aria-hidden="true">
            <Check v-if="sort.groupByProject.value" :size="14" />
          </span>
          <span class="session-sort-menu-text">{{ t('session.sortGroupByProject') }}</span>
        </button>
        <button
          type="button"
          class="session-sort-menu-item"
          :class="{ active: sort.hideEmpty.value }"
          role="menuitemcheckbox"
          :aria-checked="sort.hideEmpty.value"
          data-sort-mode="hide-empty"
          @click.stop="toggleHideEmpty"
        >
          <span class="session-sort-menu-check" aria-hidden="true">
            <Check v-if="sort.hideEmpty.value" :size="14" />
          </span>
          <span class="session-sort-menu-text">{{ t('session.sortHideEmpty') }}</span>
        </button>
      </div>
    </PopupMenu>
  </div>
</template>

<script setup>
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowUpDown, Check, ChevronDown, Filter } from 'lucide-vue-next'
import PopupMenu from '@/components/common/PopupMenu.vue'
import SessionScopeSwitch from '@/components/session/SessionScopeSwitch.vue'
import { useSessionSort, setSessionSortMode, setHideEmpty, setGroupByProject } from '@/composables/useSessionSort'
import { tagFilterTags, projectTagFilter, globalTagFilter } from '@/composables/useSessionTagFilter'
import { tagAccent, readableTextOn } from '@/utils/tagColor'

const props = defineProps({
  /** 'project' | 'global' — passed through to the scope switch. */
  modelValue: { type: String, default: 'project' },
})
defineEmits(['update:modelValue'])

const { t } = useI18n()
const sort = useSessionSort()
const menuOpen = ref(false)
const sortBtnRef = ref(null)
const filterOpen = ref(false)
const filterBtnRef = ref(null)

// The in-use tags of the displayed scope, and the filter applied in that
// scope (the two views keep separate selections — see useSessionTagFilter).
const tags = tagFilterTags
const activeTag = computed(() => (props.modelValue === 'global' ? globalTagFilter.value : projectTagFilter.value))

function toggleFilterMenu() {
  filterOpen.value = !filterOpen.value
}

/**
 * Per-theme accent for one tag chip, plus the label colour that stays readable
 * on the filled (selected) chip — the same recipe the session rows' tag chips
 * use, so one tag looks the same everywhere.
 */
function chipStyle(name) {
  const { light, dark } = tagAccent(name)
  return {
    '--tag-accent-light': light,
    '--tag-accent-dark': dark,
    '--tag-chip-text-light': readableTextOn(light),
    '--tag-chip-text-dark': readableTextOn(dark),
  }
}

/** Single-select toggle: picking the active tag again clears the filter. */
function chooseTag(name) {
  const next = activeTag.value === name ? '' : name
  if (props.modelValue === 'global') globalTagFilter.value = next
  else projectTagFilter.value = next
  filterOpen.value = false
}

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

function toggleHideEmpty() {
  setHideEmpty(!sort.hideEmpty.value)
}

function toggleGroupByProject() {
  setGroupByProject(!sort.groupByProject.value)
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
/* A tag filter is applied: the button states it so the list does not look
   mysteriously short. */
.session-filter-btn.is-active {
  color: var(--accent-color, #4a90d9);
}
.session-filter-btn.is-active .session-sort-btn-label {
  font-weight: var(--font-weight-medium);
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

/* ── Tag filter menu: chips in each tag's own accent ── */
.session-tag-filter-menu {
  padding: calc(4 * var(--dp));
}

.session-tag-filter-chips {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2, 4px);
  padding: calc(2 * var(--dp)) calc(8 * var(--dp)) calc(4 * var(--dp));
}

.session-tag-chip {
  --tag-accent: var(--tag-accent-light);
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-1, 2px);
  max-width: 100%;
  padding: 0 var(--space-4, 8px);
  border: 1px solid color-mix(in srgb, var(--tag-accent) 30%, transparent);
  border-radius: calc(999 * var(--dp));
  background: color-mix(in srgb, var(--tag-accent) 12%, transparent);
  color: var(--tag-accent);
  font: inherit;
  font-size: var(--font-size-xs);
  line-height: calc(20 * var(--dp));
  cursor: pointer;
  transition: background var(--duration-fast, 120ms) ease, color var(--duration-fast, 120ms) ease;
}

.session-tag-chip:hover:not(.active) {
  background: color-mix(in srgb, var(--tag-accent) 22%, transparent);
}

.session-tag-chip.active {
  background: var(--tag-accent);
  border-color: var(--tag-accent);
  color: var(--tag-chip-text-light);
}

:root[data-theme-base="dark"] .session-tag-chip {
  --tag-accent: var(--tag-accent-dark);
}

:root[data-theme-base="dark"] .session-tag-chip.active {
  color: var(--tag-chip-text-dark);
}

.session-tag-chip:focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: 1px;
}

.session-tag-chip-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.session-tag-chip-count {
  flex-shrink: 0;
  opacity: 0.7;
}
</style>
