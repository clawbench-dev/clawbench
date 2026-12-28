<template>
  <div class="settings-index">
    <!-- Search box (issue #691): settings live in ~20 categories, so the fast
         path is typing the setting's name here. Matches are shown in place of
         the category cards, grouped by category; clicking one opens that page
         with only the matching rows left. -->
    <div class="settings-index__search">
      <SearchInput v-model="query" :placeholder="t('settings.search.placeholder')" @enter="openFirst" />
    </div>
    <template v-if="searching">
      <div v-if="resultGroups.length === 0" class="settings-index__empty">
        {{ t('settings.search.noResults', { query: query.trim() }) }}
      </div>
      <SettingsCard
        v-for="group in resultGroups"
        :key="group.categoryId"
        :title="group.label"
      >
        <div
          v-for="hit in group.rows"
          :key="hit.id"
          class="settings-index__hit"
          :data-settings-hit="hit.id"
          @click="openHit(hit)"
        >
          <div class="settings-index__hit-text">
            <!-- The typed words are marked in both lines: a hit often matches
                 the description rather than the label, and the user needs to
                 see WHY a row is in the list. -->
            <SettingsHighlight
              class="settings-index__label"
              :text="hit.kind === 'category' ? hit.categoryLabel : hit.label"
              :query="query"
            />
            <SettingsHighlight
              v-if="hit.kind === 'item' && hit.description"
              class="settings-index__hit-desc"
              :text="hit.description"
              :query="query"
            />
          </div>
          <ChevronRight class="settings-index__arrow" :size="18" />
        </div>
      </SettingsCard>
    </template>
    <!-- The unfiltered category list; `v-else` chains onto the search template
         above, so only one of the two blocks is ever rendered. -->
    <template v-else>
      <SettingsCard
        v-for="group in groups"
        :key="group.id"
        :title="t(`settings.groups.${group.id}`)"
      >
        <div
          v-for="cat in group.items"
          :key="cat.id"
          class="settings-index__row"
          :data-category="cat.id"
          @click="$emit('navigate', cat.id)"
        >
          <div class="settings-index__left">
            <component :is="cat.icon" class="settings-index__icon" :size="18" />
            <span class="settings-index__label">{{ cat.label }}</span>
          </div>
          <ChevronRight class="settings-index__arrow" :size="18" />
        </div>
      </SettingsCard>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, type Component } from 'vue'
import {
  Palette,
  LayoutGrid,
  FolderGit2,
  MessageSquare,
  MessagesSquare,
  Bot,
  Cpu,
  Volume2,
  Mic,
  Brain,
  ScanText,
  Bell,
  Shield,
  Info,
  Gauge,
  Wand2,
  Plug,
  Boxes,
  ChevronRight,
  UserRound,
  Fingerprint,
  MonitorSmartphone,
  Sparkles,
  Wrench,
} from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import SettingsCard from './SettingsCard.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import SettingsHighlight from './SettingsHighlight.vue'
import { searchSettings, groupHitsByCategory, type SettingsHit } from './settingsSearch'
import { SETTINGS_GROUPS } from './settingsGroups'
import {
  DOCK_SETTINGS_PAGES,
  dockCategoryTitleKey,
  dockIdForSettingsCategory,
} from '@/composables/dockPluginRuntime'
import { isFeatureEnabled, type FeatureFlagKey } from '@/composables/useFeatureFlags'
import { isDockTabHidden } from '@/composables/useDockPlugins'
import { usePlatformDetect } from '@/composables/usePlatformDetect'

const emit = defineEmits<{
  navigate: [categoryId: string]
  /**
   * A search hit was picked: open `categoryId` narrowed to the row `key`, and
   * show `query` in the filter banner. The query travels with the hit because
   * the index (and its search box) is unmounted as soon as the page opens.
   */
  openSetting: [categoryId: string, key: string, query: string]
}>()

const { t } = useI18n()
// The client page only has rows inside a native shell (Electron or Android).
// A plain browser has none of those surfaces, so the row is omitted rather
// than leading to an empty page.
const { isNativeApp } = usePlatformDetect()

/**
 * Icons for the categories that are NOT dock features. Dock pages carry their
 * own icon on the plugin manifest (`DOCK_SETTINGS_PAGES`), which is also what
 * the manager row and the panel header show.
 */
const CATEGORY_ICONS: Record<string, Component> = {
  project: FolderGit2,
  appearance: Palette,
  identity: UserRound,
  // 智能体运行框架是「这台机器上可运行的 AI 套件」；设置里「换后端」那一行也用它。
  harnesses: Cpu,
  agents: Bot,
  skills: Wand2,
  mcp: Plug,
  providers: Boxes,
  helperModel: Sparkles,
  embedding: ScanText,
  tts: Volume2,
  stt: Mic,
  voiceprint: Fingerprint,
  dockPlugins: LayoutGrid,
  chat: MessageSquare,
  sessions: MessagesSquare,
  rag: Brain,
  notification: Bell,
  usageMeter: Gauge,
  client: MonitorSmartphone,
  tools: Wrench,
  security: Shield,
  about: Info,
}

const DOCK_PAGE_ICONS = new Map(DOCK_SETTINGS_PAGES.map((page) => [page.categoryId, page.icon]))

/**
 * Category → group layout for the settings home page. The grouping and order
 * live in `settingsGroups.ts` so the generated settings reference
 * (`scripts/gen-settings-index.mjs`) reads the same list instead of keeping a
 * second hand-written copy that would drift.
 */
const groupDefs = SETTINGS_GROUPS.map((group) => ({
  id: group.id,
  items: group.categoryIds.map((id) => ({
    id,
    icon: DOCK_PAGE_ICONS.get(id) ?? CATEGORY_ICONS[id],
  })),
}))

/**
 * A settings category whose master switch lives in 功能编排.
 *
 * Listed here instead of read off the plugin manifests because the switch key is
 * what decides the row and the manifest's `feature` field is optional: webdav
 * leaves it out while still owning `webdav.enabled`. Features WITHOUT a server
 * switch (stats, the notification log, app center) are deliberately absent —
 * there is nothing to switch off, so greying them would claim a state the server
 * never reports.
 *
 * Categories not in this table can never be disabled: appearance, providers,
 * the agent settings and the manager itself must stay reachable whatever is off.
 */
const CATEGORY_FEATURE: Record<string, FeatureFlagKey> = {
  forgeIntegration: 'forge.enabled',
  terminal: 'terminal.enabled',
  kb: 'kb.enabled',
  tasks: 'tasks.enabled',
  todo: 'todo.enabled',
  share: 'share.enabled',
  mail: 'mail.enabled',
  webdav: 'webdav.enabled',
}

/**
 * Whether `categoryId`'s row must not be listed.
 *
 * Two independent reasons, both owned by 功能编排:
 *  - the server master switch is off (the page configures work the server is
 *    not running), or
 *  - the user hid the feature's dock entry, which is how a feature with no
 *    server switch at all (notifications, stats, app center, meeting) gets
 *    turned off — the manager shows ONE switch per tab, so hiding it is the
 *    user's way of saying "I don't want this".
 *
 * Hiding is read reactively, so flipping the switch in the manager removes the
 * row without a reload. Nothing is deleted: showing the entry again brings the
 * row and every value back.
 */
function isOff(categoryId: string): boolean {
  const key = CATEGORY_FEATURE[categoryId]
  if (key && !isFeatureEnabled(key)) return true
  const dockId = dockIdForSettingsCategory(categoryId)
  return !!dockId && isDockTabHidden(dockId)
}

const groups = computed(() =>
  groupDefs
    .map(group => ({
      ...group,
      items: group.items
        // A switched-off feature has no entry here at all: the page it leads to
        // configures a feature the server is not running. The settings are kept
        // intact on the server, so switching it back on in 功能编排 brings the
        // row (and every value) back unchanged.
        .filter(cat => !isOff(cat.id))
        // Native-shell only: every row on the client page is appOnly or
        // androidOnly, so a browser would get an empty page.
        .filter(cat => cat.id !== 'client' || isNativeApp.value)
        .map(cat => ({
          ...cat,
          // Dock features take their name from the plugin manifest, so the
          // manager, the dock tab and this row can never disagree. Categories
          // without a dock plugin keep their own `settings.categories.*` label.
          label: t(dockCategoryTitleKey(cat.id) ?? `settings.categories.${cat.id}`),
        })),
    }))
    // Dropping the only item of a group would leave an empty titled card.
    .filter(group => group.items.length > 0)
)

// ── Search (issue #691) ──

const query = ref('')

/** Results for the current query, or null while the normal card list shows. */
const results = computed<SettingsHit[] | null>(() =>
  query.value.trim() ? searchSettings(query.value) : null,
)

const searching = computed(() => results.value !== null)

/**
 * One card per category, holding the rows that matched — so a hit's category
 * is the card title instead of a repeated trail on every row. A category hit
 * and its rows land in the same card; the category row is first (its own page
 * is the broader answer to the query) and its `rows` counts both.
 *
 * Hits of a switched-off feature are dropped for the same reason its row is
 * absent above: search must not become the back door to a page the home list
 * deliberately stopped offering. `results` stays unfiltered because "no
 * settings matched" and "the one match is off" need the same answer — nothing
 * to show.
 */
const resultGroups = computed(() => {
  const hits = results.value
  if (!hits) return []
  const groups: { categoryId: string; label: string; rows: SettingsHit[] }[] = []
  for (const [categoryId, rows] of groupHitsByCategory(hits)) {
    if (isOff(categoryId)) continue
    if (categoryId === 'client' && !isNativeApp.value) continue
    groups.push({ categoryId, label: rows[0].categoryLabel, rows })
  }
  return groups
})

/** Open a hit: the category page, narrowed to the matching rows. */
function openHit(hit: SettingsHit) {
  if (hit.kind === 'category') {
    // A page hit opens the page itself, unfiltered.
    query.value = ''
    emit('navigate', hit.categoryId)
    return
  }
  emit('openSetting', hit.categoryId, hit.id, query.value.trim())
}

/** Enter in the box opens the best match, so a confident query is one key away. */
function openFirst() {
  const first = resultGroups.value[0]?.rows[0]
  if (first) openHit(first)
}
</script>

<style scoped>
.settings-index {
  padding: var(--space-4);
  /* Same page surface as every other left-panel tab; the grouped cards below
     are the surface step on top of it. */
  background: var(--panel-page-bg);
  min-height: 100%;
}

/* The trailing gap after the last card is redundant page padding. */
.settings-index > :deep(.settings-card:last-child) {
  margin-bottom: 0;
}

/* Pinned to the top of the scrolling page body: the category list is long, and
   the search box is the fast path into it — scrolling away from it meant
   scrolling back up to search. The negative margins cancel the page padding so
   the opaque band reaches both edges of the scrollport (a card sliding under a
   band that stopped at the padding edge would peek through the 8dp gutter),
   while its own padding keeps the pill exactly where it sat before. */
.settings-index__search {
  position: sticky;
  top: 0;
  z-index: 2;
  margin: calc(-1 * var(--space-4)) calc(-1 * var(--space-4)) 0;
  padding: var(--space-4) var(--space-4);
  background: var(--panel-page-bg);
}

.settings-index__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}

/* Search results are records, not list rows: label on one line, the
   description wrapped under it, and no fixed row height (a clamped one-line
   description made the result unreadable). The separator is drawn between
   results instead of under each, so the card's own padding is the only margin. */
.settings-index__hit {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-6);
  padding: var(--space-4) var(--space-7);
  cursor: pointer;
  position: relative;
}

.settings-index__hit:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: var(--space-7);
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

@media (hover: hover) {
  .settings-index__hit:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
}

.settings-index__hit:active {
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
}

.settings-index__hit-text {
  display: flex;
  flex-direction: column;
  gap: calc(2 * var(--dp));
  min-width: 0;
  flex: 1;
}

.settings-index__hit-desc {
  font-size: var(--font-size-sm);
  line-height: var(--line-height-snug);
  color: var(--text-muted);
  overflow: hidden;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.settings-index__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: calc(42 * var(--dp));
  padding: 0 var(--space-7);
  cursor: pointer;
  gap: var(--space-6);
  background: transparent;
  position: relative;
}

/* Row separator (not on last) */
.settings-index__row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: calc(48 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

@media (hover: hover) {
  /* The row sits on a --bg-secondary card, so the old bg-secondary hover
     vanished into it. Mixed from the text colour: correct in every theme,
     unlike a fixed one-step background jump. */
  .settings-index__row:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
}

.settings-index__row:active {
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
}

.settings-index__left {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  min-width: 0;
}

.settings-index__icon {
  flex-shrink: 0;
  color: var(--text-secondary);
}

.settings-index__label {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.settings-index__arrow {
  flex-shrink: 0;
  color: var(--text-muted);
}
</style>
