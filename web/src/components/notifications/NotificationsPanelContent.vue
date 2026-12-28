<template>
  <div class="notif-panel">
    <!-- Header: mirrors TaskListPage's .list-header (breadcrumb + icon buttons). -->
    <ActionBar class="list-header" mode="menu" size="header" v-tip>
      <div class="notif-breadcrumb">
        <span class="panel-header-icon" aria-hidden="true"><Inbox :size="16" /></span>
        <span class="panel-header-title">{{ t('nav.notifications') }}</span>
      </div>
      <RefreshButton
        :size="16"
        class="header-btn"
        :loading="loading"
        :disabled="loading"
        :title="t('notifications.refresh')"
        @click="refresh"
      >
      </RefreshButton>
      <button
        class="header-btn"
        :disabled="items.length === 0 || loading"
        :title="t('notifications.clear')"
        data-action="clear"
        @click="onClear"
      >
        <Trash2 :size="14" />
      </button>
    </ActionBar>

    <!-- Filters: three dropdowns on one row (project / type / time).
         The project picker stays the app-header-shaped MenuSelect: it needs an
         icon, a two-line name+path row and a divider, which the shared
         FilterSelect pill deliberately does not express. Type and time are
         plain FilterSelect pills. -->
    <div class="notif-filters">
      <MenuSelect
        :model-value="projectValue"
        :options="projectSelectOptions"
        :menu-width="300"
        app-surface
        :menu-title="t('notifications.projectFilter')"
        @update:model-value="onProjectChange"
      >
        <template #options>
          <button
            type="button"
            class="app-menu-item"
            :class="{ active: projectValue === ALL_PROJECTS }"
            :title="t('notifications.allProjects')"
            @click="onProjectChange(ALL_PROJECTS)"
          >
            <Layers :size="14" class="item-icon" />
            <span class="item-label">{{ t('notifications.allProjects') }}</span>
          </button>
          <div class="menu-divider"></div>
          <button
            v-for="item in projectMenuItems"
            :key="item.value"
            type="button"
            class="app-menu-item app-menu-item--stacked"
            :class="{ active: projectValue === item.value }"
            :title="item.path"
            @click="onProjectChange(item.value)"
          >
            <Folder :size="14" class="item-icon" />
            <span class="item-body">
              <span class="item-name">{{ item.name }}</span>
              <span class="item-path">{{ item.path }}</span>
            </span>
          </button>
        </template>
      </MenuSelect>
      <FilterSelect
        :model-value="filterKind"
        :options="kindOptions"
        :caption="t('notifications.kindFilter')"
        :all-label="t('notifications.all')"
        @update:model-value="onKindChange"
      />
      <FilterSelect
        :model-value="filterRange"
        :options="rangeOptions"
        :caption="t('notifications.rangeFilter')"
        :all-label="t('notifications.all')"
        @update:model-value="onRangeChange"
      />
      <span class="filter-count">{{ t('notifications.count', { n: total }) }}</span>
    </div>

    <!-- Body -->
    <div class="notif-body" @scroll="onScroll">
      <div v-if="loading && items.length === 0" class="notif-skeleton">
        <PanelSkeleton variant="list" :rows="8" :meta="true" :label="t('notifications.loading')" />
      </div>

      <div v-else-if="error" class="notif-state notif-error">
        <AlertCircle :size="28" />
        <span>{{ error }}</span>
      </div>

      <EmptyState
        v-else-if="items.length === 0"
        :icon="Inbox"
        :title="isFiltered ? t('notifications.emptyFiltered') : t('notifications.empty')"
        :desc="isFiltered ? '' : t('notifications.emptyHint')"
      />

      <template v-else>
        <!-- Grouped timeline: one bucket per local calendar day, rows carry
             only a clock. The date is spelled out exactly once, in the sticky
             header — repeating "10-19 14:32" on every row is what made the
             old flat list unscannable. -->
        <section
          v-for="group in dayGroups"
          :key="group.key"
          class="day-group"
          :data-day="group.key"
        >
          <div class="day-head">
            <span class="day-label">{{ group.label }}</span>
            <span class="day-rule"></span>
            <span class="day-count">{{ t('notifications.count', { n: group.items.length }) }}</span>
          </div>

          <div
            v-for="n in group.items"
            :key="n.id"
            class="notif-card"
            :class="['tone-' + eventTone(n), { 'is-missing': n.sourceMissing }]"
            :data-notif-id="n.id"
            :title="formatFullTimestamp(n.createdAt)"
            @click="onOpen(n)"
          >
            <!-- The rail + node live INSIDE the card's row wrapper so a hovered
                 row can light up its own segment without touching neighbours. -->
            <div class="nc-gutter">
              <span class="nc-time">{{ formatClockTime(n.createdAt) }}</span>
              <span class="nc-rail"><span class="nc-node">
                <component :is="kindIcon(n)" :size="11" />
              </span></span>
            </div>

            <div class="nc-main">
              <div class="nc-header">
                <span class="nc-kind"><component :is="kindIcon(n)" :size="13" /></span>
                <span class="nc-title">{{ n.title || fallbackTitle(n) }}</span>
                <!-- Narrow panel: the gutter is dropped and the clock returns
                     to the header. Hidden at full width (the gutter owns it). -->
                <span class="nc-time-inline">{{ formatClockTime(n.createdAt) }}</span>
              </div>
              <div v-if="n.body" class="nc-body">{{ n.body }}</div>
              <div class="nc-meta">
                <span class="evt" :class="eventTone(n)">
                  <component :is="eventIcon(n)" :size="11" />
                  {{ eventLabel(n) }}
                </span>
                <span v-if="n.sourceMissing" class="nc-gone" :title="t('notifications.sourceDeletedHint')">
                  <Unlink :size="11" />
                  {{ t('notifications.sourceDeleted') }}
                </span>
                <!-- Only OTHER projects are named, and the name is pinned to the
                     right edge (see .nc-proj). A row from the project you are
                     already in needs no label: the absence of a name is the
                     signal, and repeating your own project on every row is noise.
                     The tooltip spells out the "clicking switches projects"
                     consequence, so the row itself stays plain.
                     Placed AFTER the source-deleted chip so it is the rightmost
                     element in every combination. -->
                <span
                  v-if="isExternalProject(n)"
                  class="nc-proj"
                  :title="t('notifications.externalProjectTip', { name: projectName(n.projectPath) })"
                >
                  <Folder :size="11" />
                  {{ projectName(n.projectPath) }}
                </span>
              </div>
            </div>
          </div>
        </section>

        <button v-if="hasMore" class="load-more" :disabled="loadingMore" @click="onLoadMore">
          {{ loadingMore ? t('notifications.loading') : t('notifications.loadMore') }}
        </button>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Inbox, Folder, Layers, Unlink, Trash2, AlertCircle,
} from 'lucide-vue-next'
import MenuSelect, { type MenuSelectOption, type MenuSelectValue } from '@/components/common/MenuSelect.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import { useNotifications, ALL_PROJECTS } from '@/composables/useNotifications'
import { useDataRefresh } from '@/composables/useDataRevision'
import { useToast } from '@/composables/useToast'
import { isFeatureEnabled, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { useDialog } from '@/composables/useDialog'
import { store } from '@/stores/app'
import { formatClockTime, formatDayLabel, formatFullTimestamp, startOfLocalDay } from '@/utils/format'
import { normalizeSlashes, toProjectRelative } from '@/utils/path'
import {
  NOTIFICATION_KINDS,
  notificationKindSpec,
  type NotificationKindSpec,
} from '@/utils/notificationKinds'
import type { NotificationItem, NotificationKind, NotificationRange } from '@/utils/notificationsApi'

const props = defineProps<{ active: boolean }>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()

const {
  items, total, hasMore, loading, loadingMore, error,
  filterKind, filterRange, filterProject, projectOptions,
  load, loadMore, loadProjects, setKind, setRange, setProject, clear,
} = useNotifications()

// The active project, offered as a shortcut option in the dropdown. It is NOT
// the default — scope is global (see useNotifications).
const activeProject = computed(() => store.state.projectRoot || '')
const isFiltered = computed(() =>
  filterKind.value !== '' || filterRange.value !== '' || filterProject.value !== ALL_PROJECTS,
)

// The kind/range filters hand FilterSelect the raw `''` (their "no filter"
// value). The project picker cannot: its reset target is ALL_PROJECTS, which
// FilterSelect is told about via `all-value`.
const projectValue = computed(() => filterProject.value || ALL_PROJECTS)

/**
 * Project rows for the picker: the active project first (the common case),
 * then the registry, each de-duplicated. The path rides alongside the name so
 * the custom row can render the app-header two-line shape.
 */
const projectMenuItems = computed<{ value: string; name: string; path: string }[]>(() => {
  const out: { value: string; name: string; path: string }[] = []
  const seen = new Set<string>()
  const push = (path: string) => {
    if (!path || seen.has(path)) return
    seen.add(path)
    out.push({ value: path, name: projectName(path), path })
  }
  push(activeProject.value)
  for (const p of projectOptions.value) push(p.path)
  return out
})

// MenuSelect needs a label for the trigger; the custom slot below replaces the
// rows. The "all" row is keyed to ALL_PROJECTS so its click and the stored
// sentinel are the same value.
const projectSelectOptions = computed<MenuSelectOption[]>(() => [
  { value: ALL_PROJECTS, label: t('notifications.allProjects') },
  ...projectMenuItems.value.map(i => ({ value: i.value, label: i.name })),
])

/**
 * Rows bucketed by LOCAL calendar day, newest day first.
 *
 * The server returns the log in descending `created_at` order, so a single
 * pass suffices — a Map would lose that order and a sort would re-derive what
 * the query already guarantees. The key is local midnight (not a `YYYY-MM-DD`
 * slice of the ISO string, which is UTC and would put a 23:30 event in the
 * next day for UTC+8 users).
 *
 * One label per bucket, computed here rather than per row: every row in a
 * bucket shares it, and `formatDayLabel` does a date-diff + weekday lookup.
 */
const dayGroups = computed(() => {
  const groups: { key: number; label: string; items: NotificationItem[] }[] = []
  for (const n of items.value) {
    const key = startOfLocalDay(n.createdAt)
    let group = groups[groups.length - 1]
    if (!group || group.key !== key) {
      group = { key, label: formatDayLabel(n.createdAt), items: [] }
      groups.push(group)
    }
    group.items.push(n)
  }
  return groups
})

// The filter's kind list comes from the table, so a new kind cannot be
// rendered without also being filterable. FilterSelect prepends the "all" row
// from `all-label`, so it is not listed here.
const kindOptions = computed<MenuSelectOption[]>(() =>
  NOTIFICATION_KINDS.map(kind => ({ value: kind.id, label: t(kind.labelKey) })),
)

// No "all" row and no caption baked into the labels any more: FilterSelect
// prepends the "all" row from `all-label` and prints the caption itself, so
// the same strings drive both the trigger and the menu.
const rangeOptions = computed<MenuSelectOption[]>(() => [
  { value: 'today', label: t('notifications.range.today') },
  { value: '7d', label: t('notifications.range.7d') },
  { value: '30d', label: t('notifications.range.30d') },
])

function onKindChange(v: string | number) {
  void setKind(v === '' ? '' : (v as NotificationKind))
}
function onRangeChange(v: string | number) {
  void setRange(v === '' ? '' : (v as NotificationRange))
}
function onProjectChange(v: MenuSelectValue) {
  void setProject(String(v))
}

/** Load when the tab becomes visible; the panel is v-show'd, so watch `active`. */
watch(
  () => props.active,
  (now) => {
    if (!now) return
    void loadProjects()
    void load()
  },
  { immediate: true },
)

// 页签开着时一轮 AI 结束可能产生新的通知（AI 用工具发通知 / 任务完成）：重取。
useDataRefresh(['project'], () => {
  if (!props.active) return
  void load()
})

function refresh() {
  void load()
}

async function onClear() {
  if (!await dialog.confirm(t('notifications.clearConfirm'), { dangerous: true })) return
  try {
    await clear()
    toast.show(t('notifications.cleared'), { icon: 'delete', type: 'success' })
  } catch {
    toast.show(t('common.operationFailed'), { type: 'error' })
  }
}

function onLoadMore() {
  void loadMore()
}

/** Infinite scroll: fetch the next page when near the bottom. */
function onScroll(e: Event) {
  const el = e.target as HTMLElement
  if (el.scrollTop + el.clientHeight >= el.scrollHeight - 200) onLoadMore()
}

// ── Row rendering ───────────────────────────────────────────────────────────

/** The table entry for a row, or undefined for a kind this build does not know. */
function specOf(n: NotificationItem): NotificationKindSpec | undefined {
  return notificationKindSpec(n.kind)
}

function kindIcon(n: NotificationItem) {
  // Unknown kinds get the neutral inbox glyph, not a concrete kind's icon.
  return specOf(n)?.icon ?? Inbox
}

/** Semantic tone for the event chip, from the kind table. */
function eventTone(n: NotificationItem): string {
  const spec = specOf(n)
  if (!spec) return 'info'
  return spec.toneByEvent?.[n.eventType] ?? spec.tone
}

function eventIcon(n: NotificationItem) {
  const spec = specOf(n)
  if (!spec) return AlertCircle
  return spec.eventIconByEvent?.[n.eventType] ?? spec.eventIcon
}

function eventLabel(n: NotificationItem): string {
  const key = specOf(n)?.eventLabels[n.eventType]
  // Fall back to the raw event type rather than an empty chip: an unknown event
  // must still be readable.
  return key ? t(key) : n.eventType
}

/** Last path segment, for the project chip. */
function projectName(path: string): string {
  const parts = path.replace(/[\\/]+$/, '').split(/[\\/]/)
  return parts[parts.length - 1] || path
}

/**
 * True when the row belongs to a project other than the active one.
 *
 * The log is global (all projects), so most rows on a fresh install belong to
 * somewhere else — and clicking one tears down and rebuilds the whole project
 * subtree. The row has to say so before the click, not after. Rows with no
 * attribution (projectId 0 sentinel, e.g. an unattributable share) are NOT
 * marked: "external" would be a claim about a project we cannot name.
 *
 * The comparison MUST be canonical, not `===`. The two sides come from
 * different producers with different normalization:
 *   - `n.projectPath` is read from the `projects` table, which stores
 *     `model.NormalizeProjectPath` output (filepath.Abs + EvalSymlinks +
 *     Clean) — no trailing slash, symlinks resolved;
 *   - `store.projectRoot` is whatever the last `/api/project` response said,
 *     and the POST branch returns the REQUEST path un-normalized. A path the
 *     user pasted with a trailing slash ("…/clawbench/") or a "./" segment is
 *     stored verbatim, so `===` reports the user's OWN project as external and
 *     labels every one of its rows.
 * `toProjectRelative` is the repo's canonical path comparator (case-insensitive
 * drive letters, either separator style); an empty result means "this IS the
 * root". Fall back to a normalized comparison when the row's path is not under
 * the root.
 */
function isSameProject(rowPath: string, root: string): boolean {
  if (!rowPath || !root) return false
  const normRow = normalizeSlashes(rowPath)
  const normRoot = normalizeSlashes(root)
  // Under the root (or identical) => toProjectRelative returns ''.
  if (toProjectRelative(normRow, normRoot) === '') return true
  // Not under the root: compare normalized forms so a trailing slash or a
  // differing separator still matches ("…/clawbench/" vs "…/clawbench").
  return stripTrailingSlash(normRow).toLowerCase() === stripTrailingSlash(normRoot).toLowerCase()
}

function stripTrailingSlash(p: string): string {
  return p.replace(/\/+$/, '')
}

function isExternalProject(n: NotificationItem): boolean {
  if (!n.projectPath) return false
  return !isSameProject(n.projectPath, activeProject.value)
}

/** Fallback title when the row has none: the localized kind name, never the raw id. */
function fallbackTitle(n: NotificationItem): string {
  const spec = specOf(n)
  if (!spec) return t('notifications.kind.other')
  return spec.fallbackTitle?.(n) || t(spec.labelKey)
}

/**
 * Open a notification's source.
 *
 * The destination itself lives in the kind table (utils/notificationKinds.ts);
 * this function applies the rules that are the same for every kind:
 *
 *   - an unknown kind (a row from a newer build) explains itself instead of
 *     doing nothing;
 *   - a kind whose feature is switched off says so — its tab is gone with it;
 *   - a row whose source is gone must NOT dispatch a navigation event: a
 *     deleted session's own fallback silently redirects to the newest session,
 *     which would drop the user somewhere unrelated;
 *   - a row from ANOTHER project is confirmed first, because that jump tears
 *     the whole project subtree down and rebuilds it, and it is the one case
 *     that cannot offer a Back target.
 *
 * EVERY row jump goes through `jumpTo`, which stamps `fromNotificationCenter`
 * so App.vue records the log as the jump origin and Back returns here. That is
 * why the table receives the dispatcher instead of dispatching on its own (see
 * the wiring test's per-kind guard).
 */
async function onOpen(n: NotificationItem) {
  const spec = specOf(n)
  if (!spec) {
    // A row from a newer build. Saying nothing would read as a broken panel,
    // and guessing a destination would send the user somewhere unrelated.
    toast.show(t('notifications.unknownKindHint'), { icon: 'info', type: 'info' })
    return
  }

  // The feature is off, so the destination tab is gone with it. Checked before
  // the cross-project confirm: asking "switch project?" for a jump that will
  // not happen is worse than the plain refusal.
  if (spec.feature && !isFeatureEnabled(spec.feature)) {
    notifyFeatureDisabled()
    return
  }

  if (n.sourceMissing) {
    toast.show(t('notifications.sourceDeletedHint'), { icon: 'warning', type: 'info' })
    return
  }

  // Rows that are not tied to a project skip the cross-project gate entirely
  // (usage is instance-wide; mail is per-person). Checked before the gate so a
  // future change that starts attributing a project to such a row cannot make
  // it ask "switch to project X?" for an action that never switches.
  if (!spec.instanceWide) {
    // Same canonical comparison as isExternalProject — a raw-vs-canonical path
    // pair must not pop a "switch project?" dialog for the project you are in.
    const crossProject = isExternalProject(n)
    if (crossProject) {
      const ok = await dialog.confirm(
        t('notifications.crossProjectConfirm', { name: projectName(n.projectPath) }),
        {
          title: t('notifications.crossProjectConfirmTitle'),
          confirmText: t('notifications.crossProjectConfirmOk'),
        },
      )
      if (!ok) return
    }
  }

  // A known kind that cannot name its destination (a malformed row, or a kind
  // declared without an opener) must say so rather than swallow the press.
  if (!spec.open || !spec.open(n, jumpTo)) {
    toast.show(t('notifications.noDestinationHint'), { icon: 'info', type: 'info' })
  }
}

/**
 * Dispatch a row jump, always flagged as coming from the log.
 *
 * This is the ONLY place the panel may dispatch a `clawbench-open-*` event.
 * It exists so the origin flag cannot be forgotten per kind: Back has to return
 * to the notification center for every destination the log can open, and the
 * flag is what tells App.vue to record that origin.
 */
function jumpTo(event: string, detail: Record<string, unknown>) {
  window.dispatchEvent(new CustomEvent(event, {
    detail: { ...detail, fromNotificationCenter: true },
  }))
}
</script>

<style scoped>
.notif-panel {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--panel-page-bg);
}

/* Header — unified with the task/forge panel headers. */
.list-header {
  display: flex;
  align-items: center;
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
  gap: var(--space-3);
}
.notif-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
  overflow: hidden;
}
/* Header buttons take their size, radius, colour and hover from the shared
   ActionBar rules (size="header"); only what is genuinely theirs lives here. */
.header-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}
.header-btn:disabled { opacity: var(--opacity-muted); cursor: not-allowed; }

/* Filter row — three dropdowns + the count.
 *
 * Must survive the left panel's 320px minimum width (the splitter can be
 * dragged that narrow) and small phones. Three content-sized triggers plus gaps
 * exceed that, so the row WRAPS instead of overflowing: with the old
 * non-wrapping row the third dropdown was clipped and the count was pushed
 * entirely off-screen (measured scrollWidth 355 vs clientWidth 320).
 *
 * Wrapping (not shrinking) is deliberate: a shrink would ellipsise the labels
 * ("项目: 全…"), which is worse than moving the count to a second line. This is
 * a container-relative fix — a viewport @media query would be wrong, since on
 * wide screens the panel's width comes from the split ratio, not the viewport. */
.notif-filters {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-6);
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
  flex-wrap: wrap;
}
/* Keep each trigger at its natural width so wrapping is chosen over ellipsis. */
.notif-filters :deep(.menu-select) { flex-shrink: 0; }
/* FilterSelect's face is the trigger's whole content; pin it to natural width
   for the same reason (its own `.menu-select` rule is scoped to the child). */
.notif-filters :deep(.filter-select) { flex-shrink: 0; }
/* Pushed right on the dropdowns' line; wraps to its own line when they fill it. */
.filter-count {
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  white-space: nowrap;
  margin-left: auto;
}

/* Body */
.notif-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  /* No top padding: the sticky day header would stick BELOW it, leaving an
     unpainted band above through which the previous card scrolls into view.
     The first header's own top padding provides the inset instead. */
  padding: 0 var(--panel-body-pad, var(--space-5, 10px)) var(--space-9);
  display: flex;
  flex-direction: column;
  /* The panel can be dragged narrow (the splitter goes to 320px) and is the
     whole screen on a phone. The narrow fallback below is CONTAINER-relative
     on purpose: on a wide screen the panel is still narrow, so a viewport
     @media query would answer the wrong question. */
  container-type: inline-size;
}

.notif-state {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-6);
  color: var(--text-muted);
  font-size: var(--font-size-lg);
  text-align: center;
}
.notif-error { color: var(--color-red); }

/* First load: preview the row shape in place of a lone spinner. */
.notif-skeleton {
  /* `.notif-body` already pads 12dp; 10dp more matches the card's `.nc-main`
     text edge (22dp total), so the grey lines do not jump when cards arrive. */
  --panel-skeleton-inset: calc(10 * var(--dp));
  padding: var(--space-2) 0;
}

/* ── Day bucket ──────────────────────────────────────────────────────────
 * The date is spelled out ONCE per bucket, in a sticky header, and rows carry
 * only a clock. That is the whole point of the grouping: a flat list repeating
 * "10-19 14:32" on every row cannot be scanned vertically. */
.day-group {
  display: flex;
  flex-direction: column;
  /* Same flex-item trap as the cards (see .notif-card): without this a long
     log compresses the buckets instead of scrolling the body. */
  flex-shrink: 0;
}
.day-group + .day-group { margin-top: var(--space-2); }

.day-head {
  position: sticky;
  top: 0;
  z-index: 2;
  display: flex;
  align-items: center;
  gap: var(--space-4);
  /* The body has no top padding (see .notif-body): this header's own padding is
     what separates it from the header bar above, and its opaque background has
     to reach the very top of the scrollport or the row it is covering would
     peek through as it scrolls under. */
  padding: var(--space-4) 0 var(--space-3);
  background: var(--bg-primary);
}
.day-label {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
  letter-spacing: .04em;
  white-space: nowrap;
}
.day-rule {
  flex: 1;
  height: 1px;
  background: var(--border-color);
}
.day-count {
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

/* ── Timeline row ──────────────────────────────────────────────────────────
 * [clock] [rail + node] [card]. The card box is `.nc-main`, NOT the row: the
 * row also owns the gutter, and a border around the gutter would draw the
 * clock inside the card. */
.notif-card {
  position: relative;
  display: grid;
  /* gutter (auto) then card (1fr) — the gutter sizes to its content so the
     clock column can shrink away at the narrow breakpoint. */
  grid-template-columns: auto 1fr;
  column-gap: 0;
  align-items: start;
  padding-bottom: var(--space-4);
  cursor: pointer;
  flex-shrink: 0;
}

/* Gutter = clock over rail. `align-self: stretch` makes the rail run the full
 * height of the row so consecutive rows form one continuous line. */
.nc-gutter {
  display: flex;
  align-items: flex-start;
  align-self: stretch;
  min-height: 0;
}
.nc-time {
  width: calc(38 * var(--dp));
  flex-shrink: 0;
  padding-top: calc(9 * var(--dp));
  font-size: var(--font-size-2xs);
  line-height: 1;
  /* NOT --text-hint: at 10px on a white card that is ~2.6:1. The clock is
     load-bearing information, so it clears the muted tier. */
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
  letter-spacing: .02em;
  text-align: right;
  white-space: nowrap;
}
.nc-rail {
  position: relative;
  width: calc(26 * var(--dp));
  flex-shrink: 0;
  align-self: stretch;
  display: flex;
  justify-content: center;
}
/* Drawn per row (not once per bucket) so a hovered row can light up its own
   segment without touching its neighbours. `bottom` reaches into the row's
   padding so the line stays continuous across the gap. */
.nc-rail::before {
  content: '';
  position: absolute;
  top: 0;
  bottom: calc(-1 * var(--space-4));
  width: 1px;
  background: var(--border-color);
  transition: background var(--duration-base) ease;
}
/* Start at the first node, stop at the last: a bucket's rail must not run off
   into the header above or the next bucket below. */
.day-head + .notif-card .nc-rail::before { top: 16px; }
.day-group > .notif-card:last-child .nc-rail::before { bottom: auto; height: 16px; }
/* A single-event day has nothing to connect — no rail at all. */
.day-head + .notif-card:last-child .nc-rail::before { display: none; }

.nc-node {
  position: relative;
  z-index: 1;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  margin-top: calc(6 * var(--dp));
  border-radius: var(--radius-full);
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--tone);
  background: color-mix(in srgb, var(--tone) 13%, var(--bg-primary));
  border: 1px solid color-mix(in srgb, var(--tone) 45%, transparent);
  transition: transform var(--duration-base) ease, box-shadow var(--duration-base) ease;
}
@media (hover: hover) {
  .notif-card:hover .nc-node {
    transform: scale(1.14);
    box-shadow: 0 0 0 calc(4 * var(--dp)) color-mix(in srgb, var(--tone) 12%, transparent);
  }
  .notif-card:hover .nc-rail::before {
    background: color-mix(in srgb, var(--tone) 40%, var(--border-color));
  }
}

/* One variable feeds the node, the rail and the hovered card edge. The tones
   mirror the `.evt.*` status colours below so a row reads as one colour. */
.notif-card.tone-success { --tone: var(--color-green); }
.notif-card.tone-danger { --tone: var(--color-red); }
.notif-card.tone-warning { --tone: var(--color-orange); }
.notif-card.tone-info { --tone: var(--color-info); }
.notif-card.tone-purple { --tone: var(--color-purple); }

/* ── Card ──────────────────────────────────────────────────────────────── */
.nc-main {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5) var(--space-5) var(--space-4);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  min-width: 0;
  transition: background var(--duration-base) ease, border-color var(--duration-base) ease,
    box-shadow var(--duration-base) ease;
}
@media (hover: hover) {
  .notif-card:hover .nc-main {
    border-color: color-mix(in srgb, var(--tone) 55%, var(--border-color));
    background: color-mix(in srgb, var(--tone) 4%, var(--bg-secondary));
  }
}
.notif-card:active .nc-main { background: var(--bg-tertiary); }
/* A row whose source is gone is still readable, just dimmed. */
.notif-card.is-missing .nc-main { opacity: var(--opacity-soft); }

.nc-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}
/* The kind glyph moved to the timeline node; it comes back here only when the
   gutter is dropped (narrow panel). */
.nc-kind { display: none; color: var(--text-muted); flex-shrink: 0; }
.nc-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  line-height: 1.35;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
}
/* The clock in the card header — only rendered when the gutter is dropped. */
.nc-time-inline {
  display: none;
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}
.nc-body {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: var(--line-height-normal);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.nc-meta {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  flex-wrap: wrap;
}

/* Narrow panel: the clock would leave ~210px for the text at the splitter's
   320px minimum, so the gutter collapses and the clock returns to the card
   header. Container query, not @media — see .notif-body. */
@container (max-width: 380px) {
  .nc-time { display: none; }
  .nc-rail { width: 20px; }
  .nc-time-inline { display: inline; }
  .nc-kind { display: inline-flex; }
}
/* The project name on an OTHER-project row.
 *
 * Deliberately plain: no tint, no border, no badge. Naming the project IS the
 * distinction — a row with no name is one from the project you are in, and
 * that is the whole signal. An earlier version added an orange rail plus an
 * "Other project" pill, which read as a status/severity and outweighed the
 * event chip that owns that role. The name is muted like the rest of the meta
 * row; the tooltip carries the "clicking switches projects" consequence. */
.nc-proj {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  /* Pinned to the right edge of the meta row. The project is context about the
   * ROW, not another event attribute, so it reads better as a right-aligned
   * affordance than as one more chip in the left-hand run. `margin-left: auto`
   * (not `justify-content`) so it works whatever else the row holds — the
   * source-deleted chip, when present, stays next to the event chip. */
  margin-left: auto;
}
.nc-proj > svg { flex-shrink: 0; }
.nc-gone {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--text-hint);
}

/* Event chip — icon + label, tinted from the status tokens. */
.evt {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  padding: 1px var(--space-4);
  border-radius: var(--radius-full);
  border: 1px solid transparent;
  line-height: var(--line-height-normal);
  white-space: nowrap;
}
.evt.success {
  color: var(--color-green);
  background: color-mix(in srgb, var(--color-green) 16%, transparent);
  border-color: color-mix(in srgb, var(--color-green) 40%, transparent);
}
.evt.danger {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 16%, transparent);
  border-color: color-mix(in srgb, var(--color-red) 40%, transparent);
}
.evt.warning {
  color: var(--color-orange);
  background: color-mix(in srgb, var(--color-orange) 16%, transparent);
  border-color: color-mix(in srgb, var(--color-orange) 40%, transparent);
}
.evt.info {
  color: var(--color-info);
  background: color-mix(in srgb, var(--color-info) 16%, transparent);
  border-color: color-mix(in srgb, var(--color-info) 40%, transparent);
}
.evt.purple {
  color: var(--color-purple);
  background: color-mix(in srgb, var(--color-purple) 16%, transparent);
  border-color: color-mix(in srgb, var(--color-purple) 40%, transparent);
}

.load-more {
  align-self: center;
  /* Same flex-item trap as .notif-card: without this the button is squashed
     when the list overflows. */
  flex-shrink: 0;
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  font-family: inherit;
  padding: var(--space-4) var(--space-7);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background var(--duration-base);
}
@media (hover: hover) {
  .load-more:hover:not(:disabled) { background: var(--bg-tertiary); }
}
.load-more:disabled { opacity: var(--opacity-muted); cursor: not-allowed; }
</style>
