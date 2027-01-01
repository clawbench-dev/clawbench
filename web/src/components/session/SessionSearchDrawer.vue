<template>
  <BottomSheet
    :open="open"
    auto
    size="wide"
    panel-class="session-search-sheet"
    :back-event="selectedSession ? 'back' : undefined"
    @close="handleClose"
    @back="selectSession(null)"
  >
    <template #header>
      <!-- Search results list view -->
      <template v-if="!selectedSession">
        <Search :size="16" class="bs-header-icon" />
        <span class="bs-header-title">{{ t('sessionSearch.title') }}</span>
        <button class="acp-resume-header-btn" @click.stop="emit('open-acp-sessions')" :title="t('sessionSearch.loadExternalSession')">
          <Import :size="13" />
          <span>{{ t('sessionSearch.loadExternalSession') }}</span>
        </button>
      </template>
      <!-- Drilldown detail view -->
      <template v-else>
        <button class="detail-back-btn" @click.stop="selectSession(null)">
          <ChevronLeft :size="18" />
        </button>
        <span class="bs-header-title detail-header-title" v-html="titleHtml(selectedSession)" />
        <span v-if="selectedSession.archived" class="detail-archived-badge">{{ t('sessionSearch.archived') }}</span>
      </template>
    </template>

    <!-- ═══ Search results list ═══ -->
    <div v-if="!selectedSession" class="session-search-body">
      <div class="session-search-input-row">
        <SearchInput ref="inputRef" :model-value="searchState.query" :placeholder="t('sessionSearch.placeholder')" @update:model-value="search.setQuery" @enter="listNav.confirm" @down="listNav.down" @up="listNav.up" />
        <button
          ref="modeTriggerRef"
          type="button"
          class="filter-dropdown-btn"
          :title="t('sessionSearch.modeLabel')"
          @click.stop="toggleMenu('mode')"
        >
          <span class="filter-dropdown-label">{{ modeLabel }}</span>
          <ChevronDown :size="12" class="filter-dropdown-caret" />
        </button>
        <button
          ref="scopeTriggerRef"
          type="button"
          class="filter-dropdown-btn"
          :class="{ 'filter-active': searchState.scope !== 'project' }"
          :title="t('sessionSearch.scopeLabel')"
          data-role="search-scope-trigger"
          @click.stop="toggleMenu('scope')"
        >
          <span class="filter-dropdown-label">{{ scopeLabel }}</span>
          <ChevronDown :size="12" class="filter-dropdown-caret" />
        </button>
        <button
          ref="archiveTriggerRef"
          type="button"
          class="filter-dropdown-btn"
          :class="{ 'filter-active': searchState.archivedFilter !== 'all' }"
          :title="t('sessionSearch.filterArchive')"
          @click.stop="toggleMenu('archive')"
        >
          <span class="filter-dropdown-label">{{ archiveLabel }}</span>
          <ChevronDown :size="12" class="filter-dropdown-caret" />
        </button>
        <button
          ref="sortTriggerRef"
          type="button"
          class="filter-dropdown-btn"
          :class="{ 'filter-active': searchState.sortOrder !== 'relevance' }"
          :title="t('sessionSearch.sortLabel')"
          @click.stop="toggleMenu('sort')"
        >
          <span class="filter-dropdown-label">{{ sortLabel }}</span>
          <ChevronDown :size="12" class="filter-dropdown-caret" />
        </button>
        <button
          ref="typeTriggerRef"
          type="button"
          class="filter-dropdown-btn"
          :class="{ 'filter-active': searchState.typeFilter !== 'all' }"
          :title="t('sessionSearch.filterType')"
          @click.stop="toggleMenu('type')"
        >
          <span class="filter-dropdown-label">{{ typeLabel }}</span>
          <ChevronDown :size="12" class="filter-dropdown-caret" />
        </button>
      </div>

      <PopupMenu
        :show="openMenu === 'mode'"
        :target-element="modeTriggerRef"
        :max-width="150"
        :menu-items-count="2"
        anchor="right"
        @update:show="(v: boolean) => { if (!v) openMenu = null }"
      >
        <button
          v-for="opt in modeOptions"
          :key="opt.value"
          type="button"
          class="filter-menu-item"
          :class="{ selected: searchState.preferMode === opt.value }"
          @click="chooseMode(opt.value)"
        >
          <Check v-if="searchState.preferMode === opt.value" :size="13" class="filter-menu-check" />
          <span v-else class="filter-menu-check" />
          {{ opt.label }}
        </button>
      </PopupMenu>

      <PopupMenu
        :show="openMenu === 'scope'"
        :target-element="scopeTriggerRef"
        :max-width="150"
        :menu-items-count="2"
        anchor="right"
        @update:show="(v: boolean) => { if (!v) openMenu = null }"
      >
        <button
          v-for="opt in scopeOptions"
          :key="opt.value"
          type="button"
          class="filter-menu-item"
          :data-value="opt.value"
          :class="{ selected: searchState.scope === opt.value }"
          @click="chooseScope(opt.value)"
        >
          <Check v-if="searchState.scope === opt.value" :size="13" class="filter-menu-check" />
          <span v-else class="filter-menu-check" />
          {{ opt.label }}
        </button>
      </PopupMenu>

      <PopupMenu
        :show="openMenu === 'archive'"
        :target-element="archiveTriggerRef"
        :max-width="150"
        :menu-items-count="3"
        anchor="right"
        @update:show="(v: boolean) => { if (!v) openMenu = null }"
      >
        <button
          v-for="opt in archiveOptions"
          :key="opt.value"
          type="button"
          class="filter-menu-item"
          :data-value="opt.value"
          :class="{ selected: searchState.archivedFilter === opt.value }"
          @click="chooseArchive(opt.value)"
        >
          <Check v-if="searchState.archivedFilter === opt.value" :size="13" class="filter-menu-check" />
          <span v-else class="filter-menu-check" />
          {{ opt.label }}
        </button>
      </PopupMenu>

      <PopupMenu
        :show="openMenu === 'sort'"
        :target-element="sortTriggerRef"
        :max-width="150"
        :menu-items-count="3"
        anchor="right"
        @update:show="(v: boolean) => { if (!v) openMenu = null }"
      >
        <button
          v-for="opt in sortOptions"
          :key="opt.value"
          type="button"
          class="filter-menu-item"
          :class="{ selected: searchState.sortOrder === opt.value }"
          @click="chooseSort(opt.value)"
        >
          <Check v-if="searchState.sortOrder === opt.value" :size="13" class="filter-menu-check" />
          <span v-else class="filter-menu-check" />
          {{ opt.label }}
        </button>
      </PopupMenu>

      <PopupMenu
        :show="openMenu === 'type'"
        :target-element="typeTriggerRef"
        :max-width="150"
        :menu-items-count="5"
        anchor="right"
        @update:show="(v: boolean) => { if (!v) openMenu = null }"
      >
        <button
          v-for="opt in typeOptions"
          :key="opt.value"
          type="button"
          class="filter-menu-item"
          :class="{ selected: searchState.typeFilter === opt.value }"
          @click="chooseType(opt.value)"
        >
          <Check v-if="searchState.typeFilter === opt.value" :size="13" class="filter-menu-check" />
          <span v-else class="filter-menu-check" />
          {{ opt.label }}
        </button>
      </PopupMenu>

      <!-- Time-range presets. Horizontally scrollable so all chips stay
           reachable on narrow phones; "custom" reveals two date inputs. -->
      <div class="time-range-row">
        <button
          v-for="opt in timeOptions"
          :key="opt.value"
          type="button"
          class="time-chip"
          :class="{ active: searchState.timeRange === opt.value }"
          @click="chooseTimeRange(opt.value)"
        >
          {{ opt.label }}
        </button>
        <template v-if="searchState.timeRange === 'custom'">
          <span class="time-range-sep">·</span>
          <DateTimeField v-model="searchState.customFrom" type="date" :label="t('picker.start')" class="time-date-input" @change="applyCustomRange" />
          <span class="time-range-sep">→</span>
          <DateTimeField v-model="searchState.customTo" type="date" :label="t('picker.end')" class="time-date-input" @change="applyCustomRange" />
        </template>
      </div>

      <div class="session-search-content">
        <PanelSkeleton v-if="searchState.loading" class="session-search-skeleton" variant="list" :rows="8" :meta="true" :label="t('sessionSearch.searching')" />
        <div v-else-if="searchState.error" class="session-search-error">{{ searchState.error }}</div>
        <div v-else-if="searchState.results.length === 0" class="session-search-empty">{{ t('sessionSearch.noResults') }}</div>
        <div v-else class="session-search-results" ref="resultsRef">
          <div class="session-search-count">
            {{ t('sessionSearch.resultCount', { count: searchState.results.length }) }}
            <span v-if="!isBrowseMode && searchState.searchMode" class="session-search-mode">{{ searchModeLabel }}</span>
          </div>
          <div v-for="(session, idx) in searchState.results" :key="session.session_id" class="session-search-item" :class="{ 'session-search-item-active': listNav.activeIndex.value === idx }" @click="selectSession(session)">
            <div class="session-search-item-header">
              <span class="session-search-item-title" v-html="titleHtml(session)" />
              <span class="session-search-item-meta">{{ formatRelativeTime(session.created_at) }}</span>
            </div>
            <div v-if="session.chunks.length > 0" class="session-search-item-preview" v-html="getPreviewHtml(session)" />
            <div class="session-search-item-footer">
              <span v-if="session.title_match" class="session-search-item-titlematch">{{ t('sessionSearch.titleMatch') }}</span>
              <span v-if="session.session_type" class="session-search-item-type" :class="'session-search-item-type-' + session.session_type">{{ sessionTypeLabel(session.session_type) }}</span>
              <span v-if="session.session_type === 'group' && session.group_members && session.group_members.length" class="session-search-item-group">
                <GroupMemberStack :members="session.group_members" />
                <template v-if="groupModeLabel(session)">
                  <component :is="groupModeIcon(session)" :size="10" />
                  {{ groupModeLabel(session) }}
                </template>
              </span>
              <span v-if="session.archived" class="session-search-item-archived">{{ t('sessionSearch.archived') }}</span>
              <span v-if="session.backend" class="session-search-item-backend">{{ session.backend }}</span>
              <span v-if="!isBrowseMode && session.chunks.length > 0" class="session-search-item-chunks">{{ t('sessionSearch.chunks', { count: session.match_count }) }}</span>
              <!-- Cross-project hits carry their project's directory name, so
                   two same-titled sessions from different projects stay apart.
                   Only in "all" scope: in "project" scope every row is the same
                   project and the tag would just be noise. -->
              <span
                v-if="searchState.scope === 'all' && session.project_path"
                class="session-search-item-project"
                :class="{ 'is-current': session.project_path === store.state.projectRoot }"
                :style="projectTagStyle(session.project_path, session.project_path === store.state.projectRoot)"
                :title="session.project_path"
              >{{ baseName(session.project_path) }}</span>
            </div>
          </div>
          <!-- Infinite-scroll sentinel: loads the next browse page when visible. -->
          <div v-if="isBrowseMode" ref="sentinelRef" class="session-search-sentinel"></div>
          <LoadingIndicator v-if="searchState.loadingMore" size="sm" :label="t('sessionSearch.loadingMore')" />
          <div v-else-if="isBrowseMode && !searchState.hasMore && searchState.results.length > 0" class="session-search-end">{{ t('sessionSearch.noMore') }}</div>
        </div>
      </div>
    </div>

    <!-- ═══ Drilldown detail view ═══ -->
    <div v-else class="detail-page">
      <!-- Session meta bar -->
      <div class="detail-meta-bar">
        <span v-if="selectedSession.session_type" class="detail-meta-badge" :class="'detail-meta-type-' + selectedSession.session_type">{{ sessionTypeLabel(selectedSession.session_type) }}</span>
        <span v-if="selectedSession.backend" class="detail-meta-badge detail-meta-backend">{{ selectedSession.backend }}</span>
        <span v-if="!isBrowseMode && detailChunks.length > 0" class="detail-meta-badge detail-meta-count">{{ t('sessionSearch.chunks', { count: selectedSession.match_count }) }}</span>
        <span
          v-if="searchState.scope === 'all' && selectedSession.project_path"
          class="session-search-item-project detail-meta-project"
          :class="{ 'is-current': selectedSession.project_path === store.state.projectRoot }"
          :style="projectTagStyle(selectedSession.project_path, selectedSession.project_path === store.state.projectRoot)"
          :title="selectedSession.project_path"
        >{{ baseName(selectedSession.project_path) }}</span>
        <span class="detail-meta-time">{{ formatRelativeTime(selectedSession.created_at) }}</span>
      </div>

      <!-- Chunk list (scrollable via .bs-body). The placeholder previews a chunk
           row, so it sits on the row's own inset — the skeleton primitive has
           no horizontal padding of its own and `.detail-page` has none either,
           which would run the lines flush to both edges. -->
      <PanelSkeleton
        v-if="lazyLoading"
        class="detail-skeleton"
        variant="text"
        :rows="10"
        :label="t('sessionSearch.loadingPreview')"
      />
      <div v-else-if="detailChunks.length === 0" class="detail-empty">{{ t('sessionSearch.noPreview') }}</div>
      <div v-for="chunk in detailChunks" :key="chunk.chunk_id" class="detail-chunk">
        <div class="detail-chunk-head">
          <div class="detail-chunk-role" :class="'role-' + chunk.role">
            <User :size="11" v-if="chunk.role === 'user'" />
            <Bot :size="11" v-else />
            {{ chunkRoleLabel(chunk) }}
          </div>
          <!-- Jump to this exact message in the conversation. Only content
               matches carry a message_id; browse/title-only previews are the
               session's first message fetched for display, not a search hit, so
               offering the jump there would be misleading.
               Archived sessions are allowed: they open in the read-only chat
               shell (GET /api/ai/chat?include_archived=1), so jumping to a
               match works there too. -->
          <button
            v-if="!isBrowseMode && !selectedSession?.title_only && chunk.message_id"
            type="button"
            class="detail-chunk-jump"
            :title="t('sessionSearch.jumpToMatch')"
            :aria-label="t('sessionSearch.jumpToMatch')"
            @click.stop="emit('open', selectedSession, chunk.message_id)"
          >
            <CornerDownRight :size="12" />
            <span>{{ t('sessionSearch.jumpToMatch') }}</span>
          </button>        </div>
        <div
          :ref="el => setChunkRef(chunk.chunk_id, el)"
          class="detail-chunk-text markdown-body"
          v-html="renderedChunks[chunk.chunk_id] || ''"
        />
      </div>
    </div>

    <!-- Detail view footer (uses BottomSheet's footer slot — fixed at bottom) -->
    <template v-if="selectedSession" #footer>
      <div class="detail-footer-row">
        <!-- 归档会话：主按钮是「查看」（进只读壳，不恢复），「恢复会话」是次按钮。
             以前只有「恢复会话」——要看得先恢复，恢复又会占一个会话名额。 -->
        <button v-if="selectedSession.archived" class="fbtn fbtn--lg fbtn-primary detail-view-btn" data-action="session-search-view-archived" @click="emit('open', selectedSession)">
          <MessageSquare :size="14" />
          {{ t('sessionSearch.viewArchived') }}
        </button>
        <button v-else class="fbtn fbtn--lg fbtn-primary detail-resume-btn" @click="emit('open', selectedSession)">
          <MessageSquare :size="14" />
          {{ t('sessionSearch.openSession') }}
        </button>
        <button v-if="selectedSession.archived" class="fbtn fbtn--lg detail-resume-btn" data-action="session-search-resume" @click="emit('resume', selectedSession)">
          <RotateCcw :size="14" />
          {{ t('sessionSearch.resume') }}
        </button>
        <button v-if="selectedSession.archived" class="fbtn fbtn--lg fbtn-danger detail-destroy-btn" @click="emit('destroy', selectedSession)">
          <Trash2 :size="14" />
          {{ t('sessionSearch.destroy') }}
        </button>
      </div>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import DateTimeField from '@/components/common/DateTimeField.vue'
import { ref, computed, watch, nextTick, onBeforeUpdate, onBeforeUnmount, type ComponentPublicInstance } from 'vue'
import { useI18n } from 'vue-i18n'
import { Search, ChevronLeft, ChevronDown, Check, User, Bot, RotateCcw, Import, MessageSquare, Trash2, Crown, AtSign, CornerDownRight } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import GroupMemberStack from '@/components/session/GroupMemberStack.vue'
import { useSessionSearch, fetchSessionFirstMessage, type SessionSearchResult, type ChunkHit, type SessionArchiveFilter, type SessionSortOrder, type SessionTimeRange, type SessionTypeFilter, type SessionSearchScope } from '@/composables/useSessionSearch'
import { useListNav } from '@/composables/useListNav'
import { useInfiniteScroll } from '@/composables/useInfiniteScroll'
import { useListKeys } from '@/composables/useListKeys'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer.ts'
import { highlightTermsInElement, termsFromRunePositions } from '@/utils/searchHighlight'
import { highlightTextByPositions } from '@/utils/searchUtils'
import { escapeHtml } from '@/utils/html.ts'
import { formatRelativeTime } from '@/utils/format'
import { baseName } from '@/utils/path'
import { projectTagStyle } from '@/utils/projectTag'
import { store } from '@/stores/app'

const { t } = useI18n()

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{
  close: []
  resume: [session: SessionSearchResult]
  /** Open a session, optionally landing on a specific message (search hit). */
  open: [session: SessionSearchResult, messageId?: number]
  destroy: [session: SessionSearchResult]
  'open-acp-sessions': []
}>()

const { state: searchState, setQuery, browse, clear, setFilters, loadMore } = useSessionSearch()
const search = { state: searchState, setQuery, browse, clear, setFilters, loadMore }

const selectedSession = ref<SessionSearchResult | null>(null)
const inputRef = ref<InstanceType<typeof SearchInput> | null>(null)
const resultsRef = ref<HTMLElement | null>(null)
const sentinelRef = ref<HTMLElement | null>(null)
// sentinel at the list bottom becomes visible, append the next page. Re-observed
// whenever the list grows so the observer stays bound to the current sentinel node.
const { arm: observeSentinel, disarm: disconnectSentinel } = useInfiniteScroll({
  target: () => sentinelRef.value,
  root: () => resultsRef.value,
  rootMargin: '120px',
  canLoad: () => searchState.hasMore && !searchState.loadingMore && !searchState.loading,
  onLoad: () => { void loadMore() },
})

watch(
  () => [searchState.searchMode, searchState.results.length, searchState.hasMore, searchState.loadingMore] as const,
  () => {
    if (searchState.searchMode === 'recent') {
      nextTick(() => observeSentinel())
    } else {
      disconnectSentinel()
    }
  },
  { immediate: true },
)

// ── Search mode / filter / sort dropdowns ──
// All collapse into compact triggers on the search row, keeping the
// header to a single line. Their options live in PopupMenu popovers.
const openMenu = ref<'mode' | 'scope' | 'archive' | 'sort' | 'type' | null>(null)
const modeTriggerRef = ref<HTMLElement | null>(null)
const scopeTriggerRef = ref<HTMLElement | null>(null)
const archiveTriggerRef = ref<HTMLElement | null>(null)
const sortTriggerRef = ref<HTMLElement | null>(null)
const typeTriggerRef = ref<HTMLElement | null>(null)

function toggleMenu(menu: 'mode' | 'scope' | 'archive' | 'sort' | 'type') {
  openMenu.value = openMenu.value === menu ? null : menu
}

const modeOptions = computed(() => [
  { value: 'hybrid' as const, label: t('sessionSearch.modeHybrid') },
  { value: 'fts' as const, label: t('sessionSearch.modeFts') },
])

const modeLabel = computed(() =>
  modeOptions.value.find(o => o.value === searchState.preferMode)?.label ?? ''
)

function chooseMode(mode: 'hybrid' | 'fts') {
  openMenu.value = null
  setMode(mode)
}

const archiveOptions = computed(() => [
  { value: 'all' as SessionArchiveFilter, label: t('sessionSearch.archiveAll') },
  { value: 'active' as SessionArchiveFilter, label: t('sessionSearch.archiveActive') },
  { value: 'archived' as SessionArchiveFilter, label: t('sessionSearch.archiveArchived') },
])

const sortOptions = computed(() => [
  { value: 'relevance' as SessionSortOrder, label: t('sessionSearch.sortRelevance') },
  { value: 'newest' as SessionSortOrder, label: t('sessionSearch.sortNewest') },
  { value: 'oldest' as SessionSortOrder, label: t('sessionSearch.sortOldest') },
])

const typeOptions = computed(() => [
  { value: 'all' as SessionTypeFilter, label: t('sessionSearch.typeAll') },
  { value: 'chat' as SessionTypeFilter, label: t('sessionSearch.typeChat') },
  { value: 'group' as SessionTypeFilter, label: t('sessionSearch.typeGroup') },
  { value: 'workflow' as SessionTypeFilter, label: t('sessionSearch.typeWorkflow') },
  { value: 'task' as SessionTypeFilter, label: t('sessionSearch.typeTask') },
])

const scopeOptions = computed(() => [
  { value: 'project' as SessionSearchScope, label: t('sessionSearch.scopeProject') },
  { value: 'all' as SessionSearchScope, label: t('sessionSearch.scopeAll') },
])

const scopeLabel = computed(() =>
  scopeOptions.value.find(o => o.value === searchState.scope)?.label ?? ''
)

const timeOptions = computed(() => [
  { value: 'all' as SessionTimeRange, label: t('sessionSearch.timeAll') },
  { value: 'today' as SessionTimeRange, label: t('sessionSearch.timeToday') },
  { value: '7d' as SessionTimeRange, label: t('sessionSearch.time7d') },
  { value: '30d' as SessionTimeRange, label: t('sessionSearch.time30d') },
  { value: 'custom' as SessionTimeRange, label: t('sessionSearch.timeCustom') },
])

const archiveLabel = computed(() =>
  archiveOptions.value.find(o => o.value === searchState.archivedFilter)?.label ?? ''
)

const sortLabel = computed(() =>
  sortOptions.value.find(o => o.value === searchState.sortOrder)?.label ?? ''
)

const typeLabel = computed(() =>
  typeOptions.value.find(o => o.value === searchState.typeFilter)?.label ?? ''
)

function chooseArchive(filter: SessionArchiveFilter) {
  openMenu.value = null
  setArchiveFilter(filter)
}

function chooseSort(sort: SessionSortOrder) {
  openMenu.value = null
  setSortOrder(sort)
}

function chooseType(type: SessionTypeFilter) {
  openMenu.value = null
  setTypeFilter(type)
}

function chooseScope(scope: SessionSearchScope) {
  openMenu.value = null
  setScope(scope)
}

// sessionTypeLabel renders the badge text for a stored session_type.
// 'scheduled' is the DB value for a task execution, 'group' for a group chat,
// 'workflow_node' for a workflow node execution (stored as its own hidden
// session row); anything else (including the schema-default empty string) is a
// 1:1 chat.
function sessionTypeLabel(sessionType: string): string {
  if (sessionType === 'scheduled') return t('sessionSearch.typeTask')
  if (sessionType === 'group') return t('sessionSearch.typeGroup')
  if (sessionType === 'workflow_node') return t('sessionSearch.typeWorkflow')
  return t('sessionSearch.typeChat')
}

// ── Group row: mode chip (mirrors SessionList) ──
// The mode is inferred from the member preview: a roster carrying the host
// marker is host mode, a non-empty roster without it is free mode. An empty
// roster leaves it unknowable — the chip is then omitted rather than guessed.
function groupModeOf(session: SessionSearchResult): '' | 'host' | 'free' {
  const members = session.group_members || []
  if (members.length === 0) return ''
  return members.some(m => m.isHost) ? 'host' : 'free'
}

function groupModeLabel(session: SessionSearchResult): string {
  const mode = groupModeOf(session)
  if (mode === 'host') return t('group.hostMode')
  if (mode === 'free') return t('group.freeMode')
  return ''
}

function groupModeIcon(session: SessionSearchResult) {
  return groupModeOf(session) === 'host' ? Crown : AtSign
}

// chunkRoleLabel names the speaker of a detail chunk. For a group session an
// assistant chunk carries the speaker's member row id (agent_id), which is
// resolved against the session's roster; an unresolved or single-agent chunk
// falls back to the generic User/Assistant labels.
function chunkRoleLabel(chunk: ChunkHit): string {
  if (chunk.role === 'user') return t('sessionSearch.roleUser')
  const name = resolveMemberName(chunk.agent_id)
  return name || t('sessionSearch.roleAssistant')
}

// resolveMemberName maps a group member row id to its display name using the
// selected session's speaker roster (which includes members who have left, so
// their past speech still resolves). Returns '' when there is no id, no roster,
// or no matching member — the caller then shows the generic role label.
function resolveMemberName(agentId?: string): string {
  if (!agentId) return ''
  return selectedSession.value?.group_speakers?.[agentId] || ''
}

// ── Lazy first-message preview (browse mode only) ──
// Browse results carry no chunk content; fetch the session's first message on
// demand when its detail view is opened. Search results already have chunks.
const lazyChunks = ref<ChunkHit[]>([])
const lazyLoading = ref(false)
let lazyRequestId = 0

async function loadFirstMessage(session: SessionSearchResult) {
  const requestId = ++lazyRequestId
  lazyChunks.value = []
  lazyLoading.value = true
  const chunk = await fetchSessionFirstMessage(session.session_id, session.project_path || undefined)
  // Ignore stale responses if the user navigated away or picked another session.
  if (requestId !== lazyRequestId) return
  lazyLoading.value = false
  lazyChunks.value = chunk ? [chunk] : []
}

// Open a session's detail view. Browse results and title-only matches have no
// chunk content, so their first message is fetched lazily; content matches
// already carry their hits.
function selectSession(session: SessionSearchResult | null | undefined) {
  selectedSession.value = session ?? null
  if (!session) {
    lazyRequestId++
    lazyChunks.value = []
    lazyLoading.value = false
    return
  }
  if (isBrowseMode.value || session.title_only) {
    void loadFirstMessage(session)
  } else {
    lazyRequestId++
    lazyChunks.value = []
    lazyLoading.value = false
  }
}

// ── Search mode selector ──
function setMode(mode: 'hybrid' | 'fts') {
  searchState.preferMode = mode
  // Re-search with new mode if there's an active query
  if (searchState.query.trim()) {
    search.setQuery(searchState.query)
  }
}

// ── Type / archive filter / sort order ──
function setTypeFilter(type: SessionTypeFilter) {
  if (searchState.typeFilter === type) return
  search.setFilters({ type })
}

function setArchiveFilter(filter: SessionArchiveFilter) {
  if (searchState.archivedFilter === filter) return
  search.setFilters({ archived: filter })
}

function setSortOrder(sort: SessionSortOrder) {
  if (searchState.sortOrder === sort) return
  search.setFilters({ sort })
}

function setScope(scope: SessionSearchScope) {
  if (searchState.scope === scope) return
  search.setFilters({ scope })
}

// ── Time range ──
function chooseTimeRange(range: SessionTimeRange) {
  if (searchState.timeRange === range) return
  // Seed the custom inputs from the current preset so switching to "custom"
  // starts from the visible window instead of two blank fields.
  if (range === 'custom' && !searchState.customFrom && !searchState.customTo) {
    const now = new Date()
    const from = new Date(now)
    from.setDate(from.getDate() - 6)
    const fmt = (d: Date) =>
      `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
    searchState.customFrom = fmt(from)
    searchState.customTo = fmt(now)
  }
  search.setFilters({ timeRange: range })
}

// Re-run the search when either custom bound changes. Guard against firing on
// a half-filled range: wait until at least one side is set.
function applyCustomRange() {
  if (!searchState.customFrom && !searchState.customTo) return
  search.setFilters({})
}

// ── Keyboard ↑/↓ + Enter navigation over results ──
const listNav = useListNav({
  getCount: () => searchState.results.length,
  onConfirm: (idx) => {
    selectSession(searchState.results[idx])
  },
  scrollSelector: '.session-search-item',
})
// Document-level keys so navigation also works when focus leaves the search box
useListKeys({ isOpen: () => props.open, nav: listNav })


watch(() => searchState.results, () => listNav.reset())

const searchModeLabel = computed(() => {
  if (!searchState.searchMode) return ''
  if (searchState.searchMode === 'hybrid') return t('sessionSearch.modeHybrid')
  if (searchState.searchMode === 'title') return t('sessionSearch.modeTitle')
  return t('sessionSearch.modeFts')
})

// Browse mode (empty query) lists all sessions newest-first; its preview chunk
// is not a search hit, so the match count label is hidden.
const isBrowseMode = computed(() => searchState.searchMode === 'recent')

// Chunks shown in the detail view. Content matches carry their hits; browse
// results and title-only matches carry none, so their first message is lazily
// fetched on drilldown.
const detailChunks = computed<ChunkHit[]>(() =>
  isBrowseMode.value || selectedSession.value?.title_only
    ? lazyChunks.value
    : (selectedSession.value?.chunks ?? [])
)

// ── Chunk DOM refs for highlight application ──
const chunkRefs = new Map<number, HTMLElement>()
function setChunkRef(id: number, el: Element | ComponentPublicInstance | null) {
  const htmlEl = el instanceof HTMLElement ? el : null
  if (htmlEl) chunkRefs.set(id, htmlEl)
  else chunkRefs.delete(id)
}
onBeforeUpdate(() => chunkRefs.clear())
onBeforeUnmount(() => chunkRefs.clear())

// ── Markdown rendering ──
const renderedChunks = computed(() => {
  const map: Record<number, string> = {}
  for (const chunk of detailChunks.value) {
    map[chunk.chunk_id] = renderMarkdownHtml(chunk.chunk_text, {
      skipEnhancements: true,
      wrapTables: false,
    })
  }
  return map
})

// ── Apply highlights via DOM after rendering ──
watch([selectedSession, lazyChunks], () => {
  if (!selectedSession.value) return
  nextTick(() => applyHighlights())
})

function applyHighlights() {
  if (!selectedSession.value) return
  for (const chunk of detailChunks.value) {
    const el = chunkRefs.get(chunk.chunk_id)
    if (!el) continue
    // Clear previous highlights
    el.querySelectorAll('mark.search-hl').forEach(m => {
      const parent = m.parentNode
      if (parent) {
        parent.replaceChild(document.createTextNode(m.textContent || ''), m)
        parent.normalize()
      }
    })
    if (!chunk.match_positions || chunk.match_positions.length === 0) continue
    const terms = termsFromRunePositions(chunk.chunk_text, chunk.match_positions)
    if (terms.length === 0) continue
    highlightTermsInElement(el, terms)
  }
}

// ── Session title rendering ──
// A title match carries rune offsets into the stored title, so the matched
// words are highlighted the same way chunk text is. Untitled sessions fall back
// to the placeholder label, which has no offsets to apply.
function titleHtml(session: SessionSearchResult): string {
  const title = session.session_title || t('sessionSearch.untitledSession')
  const positions = session.title_match_positions
  if (!session.session_title || !positions || positions.length === 0) {
    return escapeHtml(title)
  }
  return highlightTextByPositions(title, positions)
}

// ── Search list preview ──
function getPreviewHtml(session: SessionSearchResult) {
  const firstChunk = session.chunks[0]
  if (!firstChunk) return ''
  const text = firstChunk.chunk_text || ''
  // Slice by rune count (150 runes, not 150 UTF-16 units) for CJK safety
  const runes = [...text]
  const maxRunes = 150
  const previewRunes = runes.slice(0, maxRunes)
  const preview = previewRunes.join('')
  if (firstChunk.match_positions && firstChunk.match_positions.length > 0) {
    // match_positions are rune-based; clamp to preview rune boundary
    const clamped = firstChunk.match_positions
      .filter(p => p.start < maxRunes)
      .map(p => ({ start: p.start, end: Math.min(p.end, maxRunes) }))
    return highlightTextByPositions(preview, clamped)
  }
  return escapeHtml(preview)
}

// ── Lifecycle ──
watch(() => props.open, async (val) => {
  if (val) {
    // Wait for BottomSheet slide-up animation (250ms) to complete before focusing
    await new Promise(r => setTimeout(r, 300))
    inputRef.value?.focus()
    // Default to browsing all sessions newest-first (no query entered)
    search.browse()
  } else {
    search.clear()
    selectSession(null)
  }
})

function handleClose() {
  emit('close')
}

function focusSearchInput() {
  inputRef.value?.focus()
}

defineExpose({ focusSearchInput })
</script>

<style scoped>
/* ── Search results list ── */
.session-search-body {
  flex: 1;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.session-search-input-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  /* Narrow phones: the five dropdown triggers no longer fit beside the search
     box on one line (it was squeezed to ~40px). Let the triggers wrap onto a
     second line instead of crushing the input. */
  flex-wrap: wrap;
  row-gap: var(--space-3);
  padding: var(--space-5) calc(14 * var(--dp));
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  background: var(--bg-secondary, #f8f9fa);
  flex-shrink: 0;
}

.session-search-input-row :deep(.search-pill) {
  /* Preferred width of the input when the row wraps; it still grows to fill
     the rest of the line when there is room. */
  flex: 1 1 calc(140 * var(--dp));
  min-width: 0;
}

/* ── Compact filter/sort dropdown triggers ──
   Kept on the search row so the header stays a single line. Each trigger shows
   the current value; a non-default selection is highlighted. */
.filter-dropdown-btn {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  flex-shrink: 0;
  max-width: calc(88 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0 var(--space-3);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  background: var(--bg-primary, #fff);
  color: var(--text-muted, #999);
  font-size: var(--font-size-2xs);
  cursor: pointer;
  transition: border-color var(--duration-base), color var(--duration-base), background var(--duration-base);
}

.filter-dropdown-btn.filter-active {
  border-color: var(--accent-color, #4a90d9);
  color: var(--accent-color, #4a90d9);
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 8%, transparent);
}

.filter-dropdown-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.filter-dropdown-caret {
  flex-shrink: 0;
  opacity: var(--opacity-soft);
}

@media (hover: hover) {
  .filter-dropdown-btn:hover {
    background: var(--bg-secondary, #f8f9fa);
    color: var(--text-secondary, #666);
  }
}

/* ── Time-range preset chips ──
   A separate, horizontally scrollable row so presets stay one tap away without
   crowding the search row. Scrollbar is hidden; the row pans on touch. */
.time-range-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) calc(14 * var(--dp));
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  background: var(--bg-secondary, #f8f9fa);
  flex-shrink: 0;
  overflow-x: auto;
  scrollbar-width: none;
  -webkit-overflow-scrolling: touch;
}

.time-range-row::-webkit-scrollbar {
  display: none;
}

.time-chip {
  flex-shrink: 0;
  height: calc(22 * var(--dp));
  padding: 0 calc(9 * var(--dp));
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-md);
  background: var(--bg-primary, #fff);
  color: var(--text-secondary, #666);
  font-size: var(--font-size-xs);
  white-space: nowrap;
  cursor: pointer;
  transition: border-color var(--duration-base), color var(--duration-base), background var(--duration-base);
}

.time-chip.active {
  border-color: var(--accent-color, #4a90d9);
  color: var(--accent-color, #4a90d9);
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 8%, transparent);
}

.time-range-sep {
  flex-shrink: 0;
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
}

:deep(.time-date-input) {
  flex-shrink: 0;
  background: var(--bg-primary, #fff);
  color: var(--text-primary);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  padding: var(--space-1) var(--space-3);
  font-size: var(--font-size-xs);
}

@media (hover: hover) {
  .time-chip:hover {
    color: var(--text-primary, #1a1a1a);
  }
}

/* ── Dropdown menu items (rendered inside PopupMenu, teleported to body) ── */
.filter-menu-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-4) var(--space-6);
  border: none;
  background: none;
  color: var(--text-primary, #1a1a1a);
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
  white-space: nowrap;
  transition: background var(--duration-base), color var(--duration-base);
}

.filter-menu-item.selected {
  color: var(--accent-color, #4a90d9);
  font-weight: var(--font-weight-medium);
}

.filter-menu-check {
  flex-shrink: 0;
  width: calc(13 * var(--dp));
  display: inline-flex;
  justify-content: center;
}

@media (hover: hover) {
  .filter-menu-item:hover {
    background: var(--bg-secondary, #f8f9fa);
  }
}

.session-search-content {
  flex: 1;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

/* Rows are inset 14dp (see `.session-search-item`); the skeleton has to land on
   the same edge or the results jump sideways when they arrive. */
.session-search-skeleton {
  --panel-skeleton-inset: calc(14 * var(--dp));
}

.session-search-empty {
  padding: calc(24 * var(--dp));
  text-align: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
  flex-shrink: 0;
}

.session-search-error {
  padding: calc(24 * var(--dp));
  text-align: center;
  color: var(--color-red);
  font-size: var(--font-size-md);
  flex-shrink: 0;
}

.session-search-results {
  flex: 1;
  overflow-y: auto;
}

/* Zero-height sentinel observed by IntersectionObserver to trigger the next
   browse page; rootMargin prefetches slightly before the true bottom. */
.session-search-sentinel {
  height: 1px;
}

.session-search-end {
  padding: var(--space-6);
  text-align: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
}

.session-search-count {
  padding: var(--space-3) calc(14 * var(--dp));
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  background: var(--bg-secondary, #f8f9fa);
  flex-shrink: 0;
}

.session-search-mode {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  background: rgba(124, 58, 237, 0.08);
  color: var(--color-purple, #7c3aed);
  margin-left: var(--space-3);
  font-weight: var(--font-weight-medium);
}

.session-search-item {
  padding: var(--space-5) calc(14 * var(--dp));
  border-bottom: 1px solid var(--border-color, #f0f0f0);
  cursor: pointer;
  transition: background var(--duration-fast);
}

@media (hover: hover) {
  .session-search-item:hover {
    background: var(--bg-secondary, #f8f9fa);
  }
}

.session-search-item-active {
  background: var(--bg-secondary, #f8f9fa);
  border-radius: 0;
}

.session-search-item-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  margin-bottom: var(--space-2);
}

.session-search-item-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary, #1a1a1a);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
}

/* Highlight for the matched words inside a session title. Same treatment as
   the chunk preview, so a name match and a content match read alike. */
.session-search-item-title :deep(mark),
.detail-header-title :deep(mark) {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 40%, transparent);
  color: inherit;
  border-radius: var(--radius-xs);
  padding: 0 1px;
}

.session-search-item-meta {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  flex-shrink: 0;
}

.session-search-item-preview {
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary, #666);
  margin-bottom: var(--space-2);
  overflow: hidden;
  text-overflow: ellipsis;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.session-search-item-preview :deep(mark) {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 40%, transparent);
  color: inherit;
  border-radius: var(--radius-xs);
  padding: 0 1px;
}

.session-search-item-footer {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
}

.session-search-item-archived {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(230, 162, 60, 0.12);
  color: var(--color-orange);
}

.session-search-item-backend {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: var(--bg-tertiary, #eee);
  color: var(--text-secondary, #666);
}

/* Group row: stacked member avatars + an inline mode chip, matching the
   session list's treatment. Kept off the pill background the plain badges use
   so the avatar rings read as a cluster rather than another label. */
.session-search-item-group {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
}

/* Title-match badge: the session was found by its name, not (only) by its
   message content. Accent-tinted so it reads as the stronger signal — title
   matches are ranked first in the list. */
.session-search-item-titlematch {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(74, 144, 217, 0.14);
  color: var(--accent-color, #4a90d9);
}

/* Session-type badge: distinguishes task executions (session_type='scheduled')
   from interactive conversations. Both types are badged, so the footer reads
   symmetrically instead of relying on the ⏰ title prefix — which continued
   sessions also carry. */
.session-search-item-type {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
}

.session-search-item-type-scheduled {
  background: rgba(230, 162, 60, 0.12);
  color: var(--color-orange);
}

.session-search-item-type-chat {
  background: var(--bg-tertiary, #eee);
  color: var(--text-secondary, #666);
}

/* Group chats get their own hue so they read apart from both a 1:1 chat
   (neutral) and a task execution (orange) at a glance in the result list. */
.session-search-item-type-group {
  background: color-mix(in srgb, var(--color-purple) 12%, transparent);
  color: var(--color-purple);
}

/* Workflow node sessions: green so they read apart from chat (neutral),
   group (purple) and task (orange). */
.session-search-item-type-workflow_node {
  background: color-mix(in srgb, var(--color-green) 12%, transparent);
  color: var(--color-green);
}

.session-search-item-chunks {
  font-size: var(--font-size-2xs);
}

/* Project tag for cross-project ("all" scope) hits. Same shape as the session
   list's row tag: directory name only, tinted by projectTagStyle; the current
   project's tag is filled solid. Pushed to the right end of the footer row. */
.session-search-item-project {
  display: inline-flex;
  flex-shrink: 1;
  min-width: 0;
  align-items: center;
  margin-left: auto;
  padding: 1px calc(6 * var(--dp));
  border-radius: var(--radius-xs, 5px);
  border: 1px solid transparent;
  font-size: var(--font-size-2xs);
  line-height: calc(16 * var(--dp));
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
/* WebView bold compensation — same mechanism as chat markdown bold
 * (web/css/markdown-common.css): thicken glyphs with a thin uniform
 * -webkit-text-stroke under [data-webview-mode] only. */
[data-webview-mode] .session-search-item-project.is-current {
  -webkit-text-stroke: 0.1px currentColor;
}

/* In the detail meta bar the tag sits inline with the badges; the timestamp's
   own margin-left: auto still owns the right edge. */
.detail-meta-project {
  margin-left: 0;
}

/* ── Drilldown detail view ── */
.detail-back-btn {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  background: none;
  color: var(--accent-color, #4a90d9);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-sm);
  transition: background var(--duration-base);
  flex-shrink: 0;
  margin-right: var(--space-1);
}

@media (hover: hover) {
  .detail-back-btn:hover {
    background: rgba(0, 102, 204, 0.1);
  }

  .acp-resume-header-btn:hover {
    background: rgba(0, 102, 204, 0.1);
    color: var(--accent-color, #4a90d9);
  }
}

/* ACP "load external session" button — right side of the search header */
.acp-resume-header-btn {
  height: calc(26 * var(--dp));
  padding: 0 var(--space-4);
  border: none;
  background: none;
  color: var(--text-secondary, #495057);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-sm);
  transition: background var(--duration-base), color var(--duration-base);
  margin-left: auto;
  flex-shrink: 0;
  white-space: nowrap;
}

/* Higher specificity than .bs-header-title so flex:1 reliably wins, keeping the
   title an independently shrinkable area (ellipsis) and the archived badge a
   separate, fixed right-aligned area instead of overlapping the title tail. */
.bs-header .detail-header-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1 1 0;
  min-width: 0;
  /* Override .bs-header-title's inline-flex, which breaks text-overflow */
  display: block;
}

.detail-archived-badge {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  background: rgba(230, 162, 60, 0.12);
  color: var(--color-orange);
  font-weight: var(--font-weight-medium);
  flex-shrink: 0;
  margin-left: var(--space-3);
}

.detail-page {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
}

.detail-meta-bar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) calc(14 * var(--dp));
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  background: var(--bg-secondary, #f8f9fa);
  flex-shrink: 0;
}

.detail-meta-badge {
  font-size: var(--font-size-2xs);
  padding: var(--space-1) calc(7 * var(--dp));
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-medium);
}

.detail-meta-backend {
  background: rgba(0, 102, 204, 0.08);
  color: var(--accent-color, #4a90d9);
}

.detail-meta-count {
  background: rgba(124, 58, 237, 0.08);
  color: var(--color-purple, #7c3aed);
}

/* Session-type badges. 'scheduled' is a task execution; anything else is a
   conversation. Colours mirror .session-search-item-type-* below. */
.detail-meta-type-scheduled {
  background: rgba(230, 162, 60, 0.12);
  color: var(--color-orange);
}

.detail-meta-type-chat {
  background: var(--bg-tertiary, #eee);
  color: var(--text-secondary, #666);
}

/* Mirrors .session-search-item-type-group so the drilldown badge keeps the
   same colour language as the result list it came from. */
.detail-meta-type-group {
  background: color-mix(in srgb, var(--color-purple) 12%, transparent);
  color: var(--color-purple);
}

.detail-meta-type-workflow_node {
  background: color-mix(in srgb, var(--color-green) 12%, transparent);
  color: var(--color-green);
}

.detail-meta-time {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  margin-left: auto;
}

.detail-chunk {
  padding: var(--space-5) calc(14 * var(--dp));
  border-bottom: 1px solid var(--border-color, rgba(0, 0, 0, 0.04));
}

/* The loading placeholder previews a chunk row, so it takes the same horizontal
   inset. Keep in sync with `.detail-chunk` below. */
.detail-skeleton {
  --panel-skeleton-inset: calc(14 * var(--dp));
  padding: var(--space-2) 0;
}

.detail-empty {
  padding: calc(24 * var(--dp));
  text-align: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

.detail-chunk-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.detail-chunk-role {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  padding: var(--space-1) 0;
  letter-spacing: calc(0.3 * var(--dp));
}

.detail-chunk-role.role-user {
  color: var(--accent-color, #4a90d9);
}

.detail-chunk-role.role-assistant {
  color: var(--color-purple, #7c3aed);
}

/* Jump-to-message affordance, pushed to the right end of the role row. Quiet by
   default (it must not compete with the chunk text) and only gains weight on
   hover/focus. */
.detail-chunk-jump {
  display: inline-flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  margin-left: auto;
  padding: calc(2 * var(--dp)) calc(8 * var(--dp));
  border: 1px solid var(--border-color, rgba(0, 0, 0, 0.08));
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--text-muted, #888);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  transition: color 0.15s, border-color 0.15s, background 0.15s;
}

.detail-chunk-jump:hover,
.detail-chunk-jump:focus-visible {
  color: var(--accent-color, #0066cc);
  border-color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 8%, transparent);
}

.detail-chunk-text {
  font-size: var(--font-size-md);
  line-height: var(--line-height-relaxed);
  padding: var(--space-2) 0 0;
  overflow-wrap: break-word;
}

.detail-chunk-text :deep(mark.search-hl) {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 40%, transparent);
  border-radius: var(--radius-xs);
  padding: 0 1px;
  color: inherit;
}

.detail-footer-row {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-end;
  justify-content: safe flex-end;
  gap: var(--space-3);
  width: 100%;
  flex-shrink: 0;
  overflow-x: auto;
  overflow-y: hidden;
}

/* Override BottomSheet's default footer padding/border to stay compact. */
:deep(.bs-footer) {
  padding: var(--space-3) var(--space-4);
  border-top: none;
  gap: var(--space-3);
}
</style>

<style>
/* Dark theme overrides — non-scoped for [data-theme] selector */
[data-theme-base="dark"] .session-search-item-preview mark {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 28%, transparent);
  color: inherit;
}

[data-theme-base="dark"] .session-search-item-title mark,
[data-theme-base="dark"] .detail-header-title mark {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 28%, transparent);
  color: inherit;
}

[data-theme-base="dark"] .detail-chunk-text mark.search-hl {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 28%, transparent);
  color: inherit;
}

[data-theme-base="dark"] .detail-chunk {
  border-color: rgba(255, 255, 255, 0.06);
}

[data-theme-base="dark"] .filter-dropdown-btn {
  background: transparent;
  border-color: rgba(255, 255, 255, 0.12);
  color: var(--text-muted, #999);
}

[data-theme-base="dark"] .filter-dropdown-btn.filter-active {
  border-color: var(--accent-color, #4a90d9);
  color: var(--accent-color, #4a90d9);
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 18%, transparent);
}

[data-theme-base="dark"] .time-chip {
  background: transparent;
  border-color: rgba(255, 255, 255, 0.12);
  color: var(--text-secondary, #999);
}

[data-theme-base="dark"] .time-chip.active {
  border-color: var(--accent-color, #4a90d9);
  color: var(--accent-color, #4a90d9);
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 18%, transparent);
}

[data-theme-base="dark"] .time-date-input {
  background: transparent;
  border-color: rgba(255, 255, 255, 0.12);
  color: var(--text-primary, #fff);
}

@media (hover: hover) {
  [data-theme-base="dark"] .filter-dropdown-btn:hover {
    background: rgba(255, 255, 255, 0.06);
    color: var(--text-primary, #fff);
  }

  [data-theme-base="dark"] .filter-menu-item:hover {
    background: rgba(255, 255, 255, 0.06);
  }
}
</style>
