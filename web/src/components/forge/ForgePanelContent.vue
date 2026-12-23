<template>
  <div class="forge-panel">
    <!-- 空状态（没选项目 / 还没绑定仓库）也保留页头行：窄屏时这一行是这个页签
         唯一的图标与名字来源；宽屏由面板上方的页签栏显示同一个图标与名字，页头里
         的图标会被全局规则隐藏（见 css/components.css 的 panel-header-icon）。 -->
    <div
      v-if="!projectPath || (!items.isBound.value && !items.loading.value)"
      class="forge-header forge-header--state"
      data-role="forge-state-header"
    >
      <span class="forge-header-title">
        <span class="panel-header-icon" aria-hidden="true"><component :is="forgeHeaderIcon" :size="16" /></span>
        <span>{{ t(forgeTabTitleKey(forgePlatform)) }}</span>
      </span>
    </div>

    <!-- Unbound / no-project states: the shared empty state, with the way out
         as its action. -->
    <div v-if="!projectPath" class="forge-state">
      <EmptyState
        :icon="Github"
        :title="t('forge.empty.noProjectHeader')"
        :desc="t('forge.empty.noProjectBody')"
        :fill="false"
      >
        <template #action>
          <button class="fbtn fbtn-primary" @click="emit('request-project')">
            {{ t('forge.empty.chooseProject') }}
          </button>
        </template>
      </EmptyState>
    </div>

    <!-- Fallback only. The backend auto-binds the highest-priority git remote
         when it points at github.com / gitlab.com, so this card appears only
         when nothing could be bound automatically: no usable remote, a
         self-hosted host that needs explicit confirmation, or the user having
         unbound the repository earlier. -->
    <div v-else-if="!items.isBound.value && !items.loading.value" class="forge-state">
      <EmptyState
        :icon="Github"
        :title="t('forge.empty.noBindingHeader')"
        :desc="t('forge.empty.noBindingBody')"
        :fill="false"
      >
        <template #action>
          <button class="fbtn fbtn-primary" @click="openBindDialog">
            {{ t('forge.empty.bindRepo') }}
          </button>
        </template>
      </EmptyState>
    </div>

    <template v-else>
      <!-- Detail view replaces the list in place (currentView pattern).
           A pipeline gets its own component: the issue/PR detail is
           title + markdown body + comment thread, none of which a CI run has —
           its shape is metadata + a job table. -->
      <ForgePipelineDetail
        v-if="detailOpen && activeTab === 'pipeline'"
        :run-id="pipelineDetailId"
        :header-icon="forgeHeaderIcon"
        @back="closeDetail"
        @quote="onPipelineQuote"
        @open-pr="onOpenLinkedPr"
      />

      <ForgeDetail
        v-else-if="detailOpen"
        :type="items.type.value"
        :number="detailNumber"
        :header-icon="forgeHeaderIcon"
        @back="closeDetail"
        @quote="onQuote"
        @open-pipeline="onOpenItemPipeline"
      />

      <template v-else>
        <!-- Standard panel header: matches every other list page
             (var(--header-height), bg-primary, bottom border). The repository
             badge is clickable — same "context badge + dropdown" affordance as
             the app header's project/branch switchers — and is the only place
             to change or clear the binding once one exists. -->
        <!-- The header row is NOT the ActionBar. The repo badge is a text
             control (a context switcher), and ActionBar's three behaviours —
             showing labels, folding into "more", scrolling — are all built
             around icon buttons. A text control inside it was measured as a
             fixed item and then squashed by the icon-button box; it also made
             the folding decision depend on how long the repo name happens to
             be. Same split as the git history toolbar, whose branch picker
             sits outside its ActionBar. -->
        <div class="forge-header">
          <span class="forge-header-title">
            <span class="panel-header-icon" aria-hidden="true"><component :is="forgeHeaderIcon" :size="16" /></span>
            <button
              v-if="items.binding.value"
              ref="repoBadgeRef"
              class="forge-repo-badge"
              :title="items.binding.value.slug"
              @click.stop="repoMenuOpen = !repoMenuOpen"
            >
              <span class="forge-repo-name">{{ items.binding.value.slug }}</span>
              <ChevronDown :size="12" />
            </button>
            <span v-else>{{ t(forgeTabTitleKey(forgePlatform)) }}</span>
          </span>
          <ActionBar class="forge-header-actions" mode="menu" align="end" size="header" v-tip>
            <button
              class="forge-header-btn clear-unread-btn"
              :class="{ active: forgeUnreadCount > 0 }"
              :disabled="forgeUnreadCount === 0"
              :title="t('forge.markAllRead')"
              :aria-label="t('forge.markAllRead')"
              @click="markAllRead"
            >
              <CheckCheck :size="14" />
            </button>
            <RefreshButton
              class="forge-header-btn"
              :loading="refreshing"
              :title="t('nav.refresh')"
              @click="onRefreshClick"
            >
            </RefreshButton>
          </ActionBar>
        </div>

        <PopupMenu v-model:show="repoMenuOpen" :target-element="repoBadgeRef" :menu-items-count="3">
          <button class="forge-repo-menu-item" @click="openRebindDialog">
            <Github :size="14" />
            <span>{{ t('forge.bind.change') }}</span>
          </button>
          <a
            v-if="repoWebUrl"
            class="forge-repo-menu-item"
            :href="repoWebUrl"
            target="_blank"
            rel="noopener noreferrer"
            :title="repoWebUrl"
          >
            <ExternalLink :size="14" />
            <span>{{ t('forge.bind.openRepo') }}</span>
          </a>
          <button class="forge-repo-menu-item danger" @click="unbindRepo">
            <Unlink :size="14" />
            <span>{{ t('forge.bind.unbind') }}</span>
          </button>
        </PopupMenu>

        <!-- Poll health. A repository whose polling is failing still serves
             live reads, so without this line the panel looks healthy while
             event tasks never fire — the failure is otherwise invisible. -->
        <div v-if="syncError" class="forge-sync-error" role="status">
          <AlertTriangle :size="14" />
          <span class="forge-sync-error-text">
            {{ t('forge.syncError.label', { time: syncErrorTime }) }}
            <span class="forge-sync-error-reason">{{ syncError }}</span>
          </span>
        </div>

        <!-- Type switch: page tabs, matching the stats panel tab bar
             (connected rectangular tabs with a bottom accent underline).
             State/mine below are independent filters, so they stay as chips.
             Pipelines is a peer tab: CI runs are neither issues nor PRs, and
             they need their own filters (a run has no open/closed state and no
             assignee). -->
        <div class="forge-tabs">
          <button
            v-for="tab in forgeTabs"
            :key="tab.key"
            class="forge-tab"
            :class="{ active: activeTab === tab.key }"
            @click="setActiveTab(tab.key)"
          >
            <component :is="tab.icon" :size="13" />
            <span class="forge-tab-label">{{ t(tab.labelKey) }}</span>
          </button>
        </div>

        <!-- Unread: every item with new activity, across all three categories.
             `active` is a composite: the dock tab must be showing AND this
             internal tab selected, or switching to Issues would leave it
             fetching in the background. -->
        <template v-if="activeTab === 'overview'">
          <ForgeOverviewList
            ref="overviewListRef"
            :active="active && activeTab === 'overview'"
            :project-path="projectPath"
            @open-item="onOverviewOpenItem"
          />
        </template>

        <!-- Pipelines: a repository-level view with its own filters and list. -->
        <template v-else-if="activeTab === 'pipeline'">
          <div class="forge-toolbar">
            <div class="forge-chips">
              <FilterSelect
                :model-value="pipelines.filter.value"
                :options="pipelineFilterOptions"
                :caption="t('forge.filter.read')"
                :all-label="t('forge.mine.all')"
                @update:model-value="onPipelineFilterChange"
              />
            </div>
          </div>

          <div v-if="pipelines.error.value" class="forge-error-card">
            <AlertCircle :size="18" class="forge-error-icon" />
            <div class="forge-error-text">
              <div class="forge-error-title">{{ pipelineErrorTitle(pipelines.error.value.code) }}</div>
              <div class="forge-error-body">{{ pipelines.error.value.message }}</div>
            </div>
            <button class="fbtn" @click="onRefreshClick">{{ t('forge.retry') }}</button>
          </div>

          <div v-else-if="pipelines.loading.value" class="forge-loading forge-loading--skeleton">
            <PanelSkeleton variant="list" :rows="8" :meta="true" :label="t('forge.loading')" />
          </div>

          <div v-else-if="pipelines.pipelines.value.length === 0" class="forge-state">
            <EmptyState
              :icon="tabIcon('pipeline')"
              :title="t('forge.pipeline.emptyList')"
              :desc="t('forge.pipeline.emptyListDesc')"
              :fill="false"
            />
          </div>

          <div v-else class="forge-list" @scroll="onPipelineScroll">
            <div
              v-for="run in pipelines.pipelines.value"
              :key="run.id"
              class="forge-row forge-pipeline-row"
              :class="{ unread: run.unread }"
              :draggable="isWideScreen"
              @dragstart="onPipelineDragStart(run, $event)"
              @dragend="cleanupDragGhost()"
              @click="openPipelineDetail(run)"
            >
              <span class="forge-state-dot" :class="`pipeline-${run.status}`"></span>
              <div class="forge-row-main">
                <div class="forge-row-title">
                  <span class="forge-row-number">#{{ run.number }}</span>
                  <span class="forge-row-text">{{ run.name }}</span>
                  <span
                    v-if="run.unread"
                    class="forge-unread-dot"
                    :title="t('forge.unreadItem')"
                    :aria-label="t('forge.unreadItem')"
                  ></span>
                </div>
                <div class="forge-row-meta">
                  <span class="forge-pipeline-ref">{{ run.ref }}</span>
                  <span v-if="run.sha" class="forge-pipeline-sha">{{ shortSha(run.sha) }}</span>
                  <span v-if="run.event" class="forge-pipeline-event">{{ run.event }}</span>
                  <span v-if="run.actor" class="forge-row-author">{{ run.actor }}</span>
                  <span class="forge-row-time">{{ formatTime(run.updatedAt) }}</span>
                </div>
              </div>
              <button
                class="forge-row-quote"
                :title="t('file.header.quoteInChat')"
                :aria-label="t('file.header.quoteInChat')"
                @click.stop="quotePipeline(run)"
              >
                <MessageSquare :size="14" />
              </button>
            </div>
            <div v-if="pipelines.loadingMore.value" class="forge-loading-more">
              <LoadingIndicator size="sm" />
            </div>
          </div>
        </template>

        <template v-else>
        <div class="forge-toolbar">
          <div class="forge-chips">
            <FilterSelect
              :model-value="items.state.value"
              :options="stateSelectOptions"
              :caption="t('forge.filter.state')"
              :all-label="t('forge.state.all')"
              @update:model-value="onStateChange"
            />
            <FilterSelect
              :model-value="items.mineFilter.value"
              :options="mineSelectOptions"
              :caption="t('forge.filter.mine')"
              :all-label="t('forge.mine.all')"
              @update:model-value="onMineChange"
            />
          </div>
        </div>

        <!-- Search: uses the shared search-pill affordance (icon + clear). -->
        <div class="forge-search">
          <SearchInput
            v-model="searchInput"
            :placeholder="searchPlaceholder"
            @enter="items.setQuery(searchInput)"
          />
        </div>

        <!-- Error card: distinguishes auth / rate-limit / network so the user
             knows what to do. -->
        <div v-if="items.error.value" class="forge-error-card">
          <AlertCircle :size="18" class="forge-error-icon" />
          <div class="forge-error-text">
            <div class="forge-error-title">{{ errorTitle(items.error.value.code) }}</div>
            <div class="forge-error-body">{{ items.error.value.message }}</div>
          </div>
          <button class="fbtn" @click="onRefreshClick">{{ t('forge.retry') }}</button>
        </div>

        <div v-else-if="items.loading.value" class="forge-loading forge-loading--skeleton">
          <PanelSkeleton variant="list" :rows="8" :meta="true" :label="t('forge.loading')" />
        </div>

        <div v-else-if="items.items.value.length === 0" class="forge-state">
          <EmptyState
            :icon="tabIcon(items.type.value)"
            :title="t('forge.emptyList')"
            :desc="t('forge.emptyListDesc')"
            :fill="false"
          />
        </div>

        <div v-else class="forge-list" @scroll="onListScroll">
          <div
            v-for="it in items.items.value"
            :key="`${it.type}-${it.number}`"
            class="forge-row"
            :class="{ unread: it.unread }"
            :draggable="isWideScreen"
            @dragstart="onForgeItemDragStart(it, $event)"
            @dragend="cleanupDragGhost()"
            @click="openDetail(it)"
          >
            <span class="forge-state-dot" :class="`state-${it.state}`"></span>
            <div class="forge-row-main">
              <div class="forge-row-title">
                <span class="forge-row-number">#{{ it.number }}</span>
                <span class="forge-row-text">{{ it.title }}</span>
                <span
                  v-if="it.unread"
                  class="forge-unread-dot"
                  :title="t('forge.unreadItem')"
                  :aria-label="t('forge.unreadItem')"
                ></span>
              </div>
              <div class="forge-row-meta">
                <span class="forge-row-author">{{ it.author }}</span>
                <span class="forge-row-time">{{ formatTime(it.updatedAt) }}</span>
                <span v-if="it.commentCount" class="forge-row-comments">
                  <MessageSquare :size="11" />
                  {{ it.commentCount }}
                </span>
              </div>
            </div>
            <button
              class="forge-row-quote"
              :title="t('file.header.quoteInChat')"
              :aria-label="t('file.header.quoteInChat')"
              @click.stop="quoteItem(it)"
            >
              <MessageSquare :size="14" />
            </button>
          </div>
          <div v-if="items.loadingMore.value" class="forge-loading-more">
            <LoadingIndicator size="sm" />
          </div>
        </div>
        </template>
      </template>
    </template>

    <!-- Binding dialog. ModalDialog renders on its own `everOpened` latch, which
         only flips inside its props.open watcher — so `open` MUST be passed. A
         bare v-if would leave the dialog permanently unrendered. -->
    <ModalDialog :open="bindDialogOpen" :title="t('forge.bind.title')" @close="bindDialogOpen = false">
      <div class="forge-bind-form">
        <!-- Which service the host runs. It sits above both bind paths because
             it is a property of the host, not of one row: a self-hosted
             Gitea/Forgejo (and GitHub Enterprise) address is indistinguishable
             from a self-hosted GitLab, so leaving this on "auto" would bind it
             as GitLab whichever way the user got here. -->
        <div class="forge-bind-section">
          <div class="forge-bind-label">{{ t('forge.bind.platform') }}</div>
          <select v-model="manualPlatform" class="forge-select">
            <option value="">{{ t('forge.bind.platformAuto') }}</option>
            <option value="github">GitHub</option>
            <option value="gitlab">GitLab</option>
            <option value="gitea">{{ t('forge.bind.platformGitea') }}</option>
          </select>
        </div>

        <div v-if="remotes.length" class="forge-bind-section">
          <div class="forge-bind-label">{{ t('forge.bind.fromRemote') }}</div>
          <div class="forge-bind-remotes">
            <button
              v-for="r in remotes"
              :key="r.name + r.url"
              class="forge-remote-row"
              :disabled="!r.slug"
              :title="r.slug || r.url"
              @click="bindFromRemote(r)"
            >
              <Github :size="15" class="forge-remote-icon" />
              <span class="forge-remote-text">
                <span class="forge-remote-name">
                  {{ r.name }}
                  <!-- The remote's own scheme, when it states one. An ssh remote
                       states none, so nothing is shown rather than guessing
                       https: the server resolves that case from the credential's
                       recorded hint. -->
                  <span v-if="r.scheme" class="forge-remote-scheme">{{ r.scheme }}</span>
                </span>
                <span class="forge-remote-url">{{ r.slug || r.url }}</span>
                <!-- Rows bind on click, so this hint is the only pre-submit
                     signal on this path. -->
                <span v-if="r.host && !isOfficialForgeHost(r.host)" class="forge-remote-warning">
                  {{ t('forge.bind.nonOfficialHost') }}
                </span>
              </span>
              <ChevronRight :size="15" class="forge-remote-chevron" />
            </button>
          </div>
        </div>

        <div v-if="remotes.length" class="forge-bind-divider" />

        <div class="forge-bind-section">
          <div class="forge-bind-label">{{ t('forge.bind.manual') }}</div>
          <input
            v-model="manualUrl"
            class="forge-input"
            :placeholder="t('forge.bind.urlPlaceholder')"
            @keyup.enter="manualUrl && bindFromUrl()"
          />
          <!-- Warn before submit, not after: the server accepts any host, so a
               self-hosted instance would otherwise bind with no indication that
               it will be sent the credential. -->
          <div v-if="manualUrlNonOfficial" class="forge-bind-warning">
            <AlertTriangle :size="14" />
            <span>{{ t('forge.bind.nonOfficialHost') }}</span>
          </div>
        </div>

        <div v-if="bindError" class="forge-bind-error">
          <AlertCircle :size="14" />
          <span>{{ bindError }}</span>
        </div>
      </div>
      <template #footer>
        <button class="fbtn" @click="bindDialogOpen = false">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-primary" :disabled="!manualUrl" @click="bindFromUrl">
          {{ t('forge.bind.submit') }}
        </button>
      </template>
    </ModalDialog>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Github, Rss, MessageSquare, CircleQuestionMark, GitPullRequest, Activity,
  ChevronRight, ChevronDown, AlertCircle, AlertTriangle, Unlink, CheckCheck,
  ExternalLink,
} from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import ForgeDetail from '@/components/forge/ForgeDetail.vue'
import ForgePipelineDetail from '@/components/forge/ForgePipelineDetail.vue'
import ForgeOverviewList from '@/components/forge/ForgeOverviewList.vue'
import { useForgeItems, useForgePipelines, type ForgePipelineFilter } from '@/composables/useForge'
import FilterSelect from '@/components/common/FilterSelect.vue'
import type { MenuSelectOption } from '@/components/common/MenuSelect.vue'
import { useForgeBinding, forgeDockIconKind, forgeTabTitleKey } from '@/composables/useForgeBinding'
import { forgeBrandIcon } from '@/components/forge/forgeBrandIcon'
import { useFeatureBackHandler, PRIORITY_PAGE } from '@/composables/useEdgeSwipeBack'
import { fetchForgeRemotes, setForgeBinding, deleteForgeBinding, markForgeRead, type ForgeRemote, type ForgePipelineRun, type ForgeItem, ForgeApiError } from '@/utils/forgeApi'
import { isOfficialForgeHost, isNonOfficialRemote, forgeRepoWebUrl, forgeSyncErrorText } from '@/utils/forgeHost'
import { useForgeUnread } from '@/composables/useForgeUnread'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import ActionBar from '@/components/common/ActionBar.vue'
import { consumePendingForgeTarget, pendingForgeTarget } from '@/composables/useForgeNavigation'
import { appLog } from '@/utils/appLog'
import { startQuoteDrag, forgeItemDragPayload, pipelineDragPayload } from '@/utils/quoteDrag'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { cleanupDragGhost } from '@/utils/attachDrag'

const TAG = 'ForgePanel'
const props = defineProps<{
  active: boolean
  projectPath: string
}>()
const emit = defineEmits<{
  (e: 'request-project'): void
}>()

const { t } = useI18n()

const { isWideScreen } = useWideScreenLayout()
const items = useForgeItems(() => props.projectPath)
const pipelines = useForgePipelines(() => props.projectPath)
// Same platform-aware brand as the dock tab: GitHub by default, GitLab or
// Gitea only when the project is actually bound to one.
const { platform: forgePlatform } = useForgeBinding()
const forgeHeaderIcon = computed(() => forgeBrandIcon(forgeDockIconKind(forgePlatform.value)))
// The same count the dock badge shows, so the "mark all read" button reflects
// the badge rather than a separately-tracked number that could disagree.
const { forgeUnreadCount } = useForgeUnread()
const quoteQuestion = useQuoteQuestion()

/**
 * The three peer tabs of the forge panel. Declared as data rather than three
 * hand-written buttons so adding a view cannot leave the tab bar and the
 * rendered branch out of step.
 */
const forgeTabs = [
  // First because it answers "what changed?" — the reason to open the panel —
  // and because it spans all three of the category tabs that follow.
  { key: 'overview' as const, labelKey: 'forge.overview.title', icon: Rss },
  { key: 'issue' as const, labelKey: 'forge.type.issues', icon: CircleQuestionMark },
  { key: 'pr' as const, labelKey: 'forge.type.prs', icon: GitPullRequest },
  { key: 'pipeline' as const, labelKey: 'forge.type.pipelines', icon: Activity },
]
type ForgeTabKey = typeof forgeTabs[number]['key']

/**
 * The tab's own glyph, for reuse in that tab's empty state.
 *
 * Derived from the registry rather than repeated, so an empty state cannot drift
 * from the tab it belongs to. `pipeline` is keyed explicitly because the issue
 * and PR lists share one empty state and it must not inherit the PR glyph for
 * issues.
 */
function tabIcon(key: ForgeTabKey) {
  return forgeTabs.find(t => t.key === key)?.icon
}

const activeTab = ref<ForgeTabKey>('overview')

/**
 * Values for the "state" filter, per item type.
 *
 * "merged" is offered only for change requests: GitLab issues have no merged
 * lifecycle and its API rejects state=merged on the issues endpoint, and GitHub
 * issues have no merge concept at all. Offering it on the issues tab would put
 * a permanently empty choice in the menu.
 *
 * The "all" row is dropped here on purpose: FilterSelect prepends it from
 * `all-label`, so this list holds real choices only.
 */
const stateSelectOptions = computed<MenuSelectOption[]>(() => {
  const values: Array<'open' | 'closed' | 'merged'> = items.type.value === 'pr'
    ? ['open', 'closed', 'merged']
    : ['open', 'closed']
  return values.map(v => ({ value: v, label: t(`forge.state.${v}`) }))
})

const mineSelectOptions = computed<MenuSelectOption[]>(() =>
  (['assigned', 'created', 'review'] as const)
    .map(v => ({ value: v, label: t(`forge.mine.${v}`) })),
)

const pipelineFilterOptions = computed<MenuSelectOption[]>(() =>
  (['failure', 'running'] as const)
    .map(v => ({ value: v, label: t(`forge.pipeline.filter.${v}`) })),
)

// FilterSelect hands back plain model values; resolve the one reset case here
// so the composable keeps its narrow union types.
function onStateChange(v: string | number) {
  items.setState(v === 'all' ? 'all' : v as 'open' | 'closed' | 'merged')
}
function onMineChange(v: string | number) {
  items.setMineFilter(v === 'all' ? 'all' : v as 'assigned' | 'created' | 'review')
}
function onPipelineFilterChange(v: string | number) {
  pipelines.setFilter(v as ForgePipelineFilter)
}

const searchInput = ref('')
/**
 * The search box speaks for the tab it sits in: "issues" on the issues tab,
 * "pull requests" on the PR tab. A shared "issues / PRs" string made it look
 * like one box searched both, while the request only ever covers one type.
 */
const searchPlaceholder = computed(() =>
  items.type.value === 'pr' ? t('forge.searchPrPlaceholder') : t('forge.searchIssuePlaceholder'),
)
const detailOpen = ref(false)
const detailNumber = ref(0)
const pipelineDetailId = ref(0)
const bindDialogOpen = ref(false)
const remotes = ref<ForgeRemote[]>([])
const manualUrl = ref('')
/**
 * The platform the typed URL points at, or '' to let the server infer it.
 *
 * Empty is the right default: github.com and gitlab.com are named by their host,
 * and the inference covers self-hosted GitLab too. It exists for the hosts the
 * inference cannot know — Gitea/Forgejo (always self-hosted) and GitHub
 * Enterprise — which would otherwise be bound as GitLab.
 */
const manualPlatform = ref('')
const bindError = ref('')

/**
 * Whether the typed URL points at a host the server will not vouch for.
 *
 * Derived rather than stored so the warning tracks the input live. Unparseable
 * input is not flagged here — submitting it produces the backend's own
 * invalid-URL error, which is the more accurate message.
 */
const manualUrlNonOfficial = computed(() => isNonOfficialRemote(manualUrl.value))
const repoMenuOpen = ref(false)
const repoBadgeRef = ref<HTMLElement | null>(null)

/**
 * Browser URL of the bound repository's home page, or '' when the binding is
 * incomplete. The dropdown renders "open repository" only when this resolves,
 * so the entry can never lead to a 404.
 */
const repoWebUrl = computed(() => forgeRepoWebUrl(items.binding.value))

/**
 * Last recorded poll failure for the bound repository, or null when its last
 * poll succeeded.
 *
 * Surfaced because a broken poll is invisible otherwise: the panel's lists come
 * from live reads and keep working, so the only symptom is that event-triggered
 * tasks never fire.
 */
const syncError = computed(() => forgeSyncErrorText(items.binding.value) || null)
const syncErrorTime = computed(() => {
  const at = items.binding.value?.syncError?.occurredAt
  if (!at) return ''
  const d = new Date(at)
  return Number.isNaN(d.getTime()) ? at : d.toLocaleString()
})

/** Switch tabs, loading the target view's data on first use. */
function setActiveTab(key: ForgeTabKey) {
  if (activeTab.value === key) return
  closeDetail()
  activeTab.value = key
  if (key === 'pipeline') {
    void pipelines.load()
  } else if (key === 'overview') {
    // Nothing to load here: the list remounts (its branch was just un-hidden)
    // and its own immediate watcher fetches on first activation. Calling
    // reload() now would be a no-op — the template ref is still null until the
    // DOM updates. Critically, it must NOT reach items.setType, which only
    // accepts an item type.
  } else {
    // The issue/PR list shares one composable. setType() only reloads when the
    // type actually changes, and the panel mounts on the Activity tab with the
    // list already defaulting to 'issue' — so the first switch to Issues would
    // change nothing and fetch nothing, leaving the list's untouched state on
    // screen with no request at all. Every other tab refreshes on entry
    // (Pipelines calls load() directly; Activity remounts and its own watcher
    // fetches), so this tab must too: load explicitly when setType had nothing
    // to change.
    const typeChanged = items.type.value !== key
    items.setType(key)
    if (!typeChanged) void items.load()
  }
}

/**
 * Refresh the binding and the active tab's list.
 *
 * `force` bypasses the shared binding cache. Post-write callers (bind/unbind)
 * must pass it: the server state is known to have changed, and a cached value
 * would show the repository the user just switched away from.
 */
async function refresh(force = false) {
  await items.loadBinding(force)
  if (!items.isBound.value) return
  // Only the visible tab has data worth reloading; the others load on switch.
  // The unread tab has its own composable, so it must be named explicitly —
  // otherwise the header button would reload an invisible list and appear dead.
  if (activeTab.value === 'pipeline') await pipelines.load()
  else if (activeTab.value === 'overview') overviewListRef.value?.reload()
  else await items.load()
}

/**
 * Click handler for the refresh affordances.
 *
 * Exists so a DOM click cannot pass its MouseEvent into `refresh(force)` — a
 * truthy event would bypass the binding cache on every click.
 */
function onRefreshClick() {
  void refresh()
}

onMounted(() => {
  // Deliberately NOT awaited: refresh() loads the visible list, and a failure
  // there must not abort the deep-link consumption below. Ordering does not
  // matter for the unbound-card flash either — onMounted runs after the first
  // paint, so that frame is already committed.
  void refresh()
  applyPendingForgeTarget()
})

// Reload when the project changes or the panel becomes active.
watch(() => props.projectPath, () => {
  closeDetail()
  void refresh()
})
watch(() => props.active, (isActive) => {
  if (!isActive) {
    // Leaving the tab must dismiss the repository menu: it teleports to <body>
    // with a fixed z-index, and the dock buttons use @click.stop, so the
    // document-level outside-click handler never fires on a tab switch and the
    // menu would stay open over the newly shown panel.
    repoMenuOpen.value = false
    return
  }
  // A deep-link that arrived while the panel was mounted but inactive: the tab
  // is becoming active now, so this is the first moment it is meaningful.
  applyPendingForgeTarget()
  if (!items.isBound.value) return
  if (activeTab.value === 'pipeline') {
    if (pipelines.pipelines.value.length === 0 && !pipelines.loading.value) void pipelines.load()
    return
  }
  if (items.items.value.length === 0 && !items.loading.value) void items.load()
})

/**
 * Open the item a notification click (or in-app completion card) deep-links to.
 *
 * Consumed from three places because the target can land while the panel is in
 * any of three states:
 *   - not mounted yet — its TabPanel mounts lazily on first visit -> onMounted;
 *   - mounted and already active — `switchTab('forge')` is a no-op, so the
 *     module-level ref change is the ONLY signal -> watch(pendingForgeTarget);
 *   - mounted but inactive — the tab is about to activate -> watch(active).
 *
 * The project gate matters for the instant the target is published: a
 * cross-project navigation sets it BEFORE switching (so the destination panel
 * cannot miss it), and the previous project's panel is still mounted at that
 * moment. That instance must leave the target alone — consuming it would open
 * the wrong project's repository and mark the wrong item read. The key is
 * opaque and passed through verbatim — a pipeline's is "pipeline/run:<id>", and
 * rebuilding it from (type, number) would send "pipeline/0" and mark nothing.
 */
function applyPendingForgeTarget() {
  const target = pendingForgeTarget.value
  if (!target) return
  if (target.projectPath && target.projectPath !== props.projectPath) return
  consumePendingForgeTarget()
  // Opening a deep-linked item marks it read, exactly as clicking its row does.
  // Not awaited: the detail opens immediately and the badge settles behind it.
  void markForgeRead(target.itemKey)
    .then(() => useForgeUnread().refresh())
    .catch((err) => appLog.w(TAG, 'deep-link mark read failed', err))
  openItemDetail(target.type, target.number, target.runId)
}

// A target that arrives while the forge tab is ALREADY the active one:
// switchTab() no-ops, so nothing else would ever look at it.
watch(pendingForgeTarget, () => {
  if (props.active) applyPendingForgeTarget()
})

function openDetail(it: ForgeItem) {
  // Opening the row is what marks it read. Deliberately not awaited: the view
  // opens immediately and the badge settles in the background.
  void items.markItemRead(it)
  items.type.value = it.type
  detailNumber.value = it.number
  detailOpen.value = true
}

function openPipelineDetail(run: ForgePipelineRun) {
  void pipelines.markItemRead(run)
  pipelineDetailId.value = run.id
  detailOpen.value = true
}

/** Mark every unread item in this repository read. */
function markAllRead() {
  // All three lists share one repo-level read state, so clear whichever is
  // loaded. The others re-read on their next load and come back already read.
  void items.markAllRead()
  void pipelines.markAllRead()
  // Without this the badge would drop to zero while the unread rows still showed
  // their dots — the list and the badge disagreeing, which is the bug this
  // feature exists to fix. No request: the writes above already covered it.
  overviewListRef.value?.clearLocal()
}
function closeDetail() {
  detailOpen.value = false
  detailNumber.value = 0
  pipelineDetailId.value = 0
}

/** The unread list, so the header's "mark all read" can clear its rows too. */
const overviewListRef = ref<{
  reload: () => void
  clearLocal: () => void
  loading: boolean
} | null>(null)

/**
 * Whether the header refresh button should spin.
 *
 * Every tab owns its own loader — the issue/PR list, the pipeline list and the
 * unread list each have a separate `loading` flag — so the button must read
 * whichever one is on screen. Binding it to `items.loading` alone made the
 * button look dead on the Pipelines and Activity tabs, where a refresh really
 * was running but nothing on screen reflected it.
 */
const refreshing = computed(() => {
  if (activeTab.value === 'pipeline') return pipelines.loading.value
  if (activeTab.value === 'overview') return overviewListRef.value?.loading ?? false
  return items.loading.value
})

/**
 * Open the item an unread row points at.
 *
 * In-component, so no cross-component seam is needed: the detail refs are right
 * here. Read state is NOT handled here — the list already marked the row read
 * server-side using the opaque itemKey, which is the only form that works for a
 * pipeline (its number is 0, so a rebuilt key would be "pipeline/0").
 */
function onOverviewOpenItem(payload: {
  type: 'issue' | 'pr' | 'pipeline'
  number: number
  runId: number
}) {
  openItemDetail(payload.type, payload.number, payload.runId)
}

/**
 * Point the panel at one item's detail, whichever tab it belongs to.
 *
 * The single implementation behind every way an item can be opened: a list row,
 * a pipeline's linked PR, a PR's CI run, and a notification deep-link. Each of
 * those used to spell out its own (activeTab, detailNumber, pipelineDetailId,
 * load-the-list-behind) sequence, which is four chances to forget the list load
 * — and forgetting it lands the user on an empty tab when they close the
 * detail.
 *
 * The backing list is always (re)loaded so closing the detail shows the item in
 * context rather than whatever the previous category left behind. `items.type`
 * is set directly rather than via setType, which would kick off a second load
 * for the wrong list.
 */
function openItemDetail(type: 'issue' | 'pr' | 'pipeline', number: number, runId: number) {
  if (type === 'pipeline') {
    activeTab.value = 'pipeline'
    detailNumber.value = 0
    pipelineDetailId.value = runId
    void pipelines.load()
  } else {
    activeTab.value = type
    items.type.value = type
    pipelineDetailId.value = 0
    detailNumber.value = number
    void items.load()
  }
  detailOpen.value = true
}

/**
 * Open a change request linked from a pipeline run.
 *
 * Reuses the issue/PR detail path rather than opening the browser: the linked PR
 * is a first-class item in this panel, so landing in its detail (with comments
 * and the quote action) is the useful destination. The run's own "open in
 * browser" button remains available for the platform page.
 */
function onOpenLinkedPr(number: number) {
  openItemDetail('pr', number, 0)
}

/**
 * Open one of a change request's CI runs, from the PR detail's CI section.
 *
 * The reverse of onOpenLinkedPr: switch to the Pipelines tab and point the
 * pipeline detail at that run.
 */
function onOpenItemPipeline(runId: number) {
  openItemDetail('pipeline', 0, runId)
}

// Register the drill-down back handler so the edge-swipe gesture and the Android
// hardware back button close the detail view (same contract as tasks/git).
// Gated on `active` so an inactive tab never intercepts a back press.
useFeatureBackHandler(
  'forge',
  () => props.active && detailOpen.value,
  () => closeDetail(),
  PRIORITY_PAGE,
)

function onListScroll(e: Event) {
  const el = e.target as HTMLElement
  if (!el) return
  if (el.scrollTop + el.clientHeight >= el.scrollHeight - 120) {
    void items.loadMore()
  }
}

function onPipelineScroll(e: Event) {
  const el = e.target as HTMLElement
  if (!el) return
  if (el.scrollTop + el.clientHeight >= el.scrollHeight - 120) {
    void pipelines.loadMore()
  }
}

/** First 7 characters of a commit hash, the conventional short form. */
function shortSha(sha: string): string {
  return sha.slice(0, 7)
}

/**
 * A platform without CI support is not an error to retry — it is a fact about
 * the platform, so it gets its own wording instead of the generic error title.
 */
function pipelineErrorTitle(code: string): string {
  if (code === 'ForgeNoPipelines') return t('forge.pipeline.noPlatform')
  return errorTitle(code)
}

async function openBindDialog() {
  bindDialogOpen.value = true
  bindError.value = ''
  // A cancelled dialog must not leak its platform/url into the next binding:
  // `bindFromRemote` prefers manualPlatform over the remote's own suggestion,
  // so a stale "gitea" would bind a github.com remote as Gitea.
  manualPlatform.value = ''
  manualUrl.value = ''
  try {
    const res = await fetchForgeRemotes()
    remotes.value = res.remotes ?? []
  } catch (err) {
    appLog.w(TAG, 'load remotes failed', err)
    remotes.value = []
  }
}

/** Header badge → "change repository": reopen the binding dialog. */
function openRebindDialog() {
  repoMenuOpen.value = false
  void openBindDialog()
}

/** Header badge → "unbind": clear the binding, then fall back to the unbound card. */
async function unbindRepo() {
  repoMenuOpen.value = false
  try {
    await deleteForgeBinding()
  } catch (err) {
    appLog.w(TAG, 'unbind failed', err)
  }
  closeDetail()
  await refresh(true)
}

async function bindFromRemote(r: ForgeRemote) {
  if (!r.slug) return
  // The remote's own scheme is forwarded so the binding persists how the
  // instance is actually reached. It is absent for an ssh remote, which is not
  // the same as https — the server resolves that from the credential hint.
  //
  // The platform picker wins over the remote's suggestion: for a self-hosted
  // host the suggestion is only an inference ("not github.com, so GitLab"), and
  // the user is the one who knows it is Gitea.
  await submitBinding({
    platform: manualPlatform.value || r.platform,
    host: r.host,
    scheme: r.scheme,
    owner: r.owner,
    repo: r.repo,
  })
}

async function bindFromUrl() {
  // Omitted when "auto": the server then infers the platform from the host, and
  // an explicit value would override that with a guess.
  await submitBinding({ url: manualUrl.value, platform: manualPlatform.value || undefined })
}

async function submitBinding(input: {
  url?: string
  platform?: string
  host?: string
  scheme?: string
  owner?: string
  repo?: string
}) {
  bindError.value = ''
  try {
    await setForgeBinding(input)
    bindDialogOpen.value = false
    manualUrl.value = ''
    manualPlatform.value = ''
    // The binding just changed server-side, so bypass the cache.
    await refresh(true)
  } catch (err) {
    // A refused binding carries the platform's classification (auth, rate
    // limit, network, ...), which is the half the binding dialog can still act
    // on: which repository settings to check. The server already sends both the
    // platform's own message and that code, so they are shown together rather
    // than dropping the classification on the floor.
    if (err instanceof ForgeApiError) {
      const hint = bindErrorHint(err.code)
      bindError.value = hint ? t('forge.error.withHint', { message: err.message, hint }) : err.message
    } else {
      bindError.value = String(err)
    }
  }
}

/** A short "what to do" for a refused binding, or '' when none applies. */
function bindErrorHint(code: string): string {
  switch (code) {
    case 'ForgeAuthFailed': return t('forge.error.auth')
    case 'ForgeRateLimited': return t('forge.error.rateLimit')
    case 'ForgeNoCredential': return t('forge.error.noCredential')
    case 'ForgeNotFound': return t('forge.error.bindNotFound')
    default: return ''
  }
}

/**
 * Quote from the issue/PR detail header.
 *
 * Deliberately the same payload builder as the list row: a generic `{url}` chip
 * rendered the same issue as a plain link, so quoting it from the detail and
 * from the row produced two different cards.
 */
function onQuote(payload: { item: { type: 'issue' | 'pr'; number: number; title: string; url: string; slug: string } }) {
  const quote = forgeItemDragPayload(payload.item)
  if (!quote) return
  quoteQuestion.openComposer({ quote, label: quote.filePath })
}

/**
 * Start dragging an issue/PR row into the chat: dropping it stages a quote card
 * for that object (no annotation). The URL is the locator and the jump target —
 * the object lives outside the app, so the card opens it in the browser.
 */
function onForgeItemDragStart(it: ForgeItem, e: DragEvent) {
  if (!startQuoteDrag(e, forgeItemDragPayload(it))) e.preventDefault()
}

/**
 * Quote a list row from its button: the same payload the drag produces, but
 * through the shared quote bar so the user can annotate it or send it to another
 * conversation. The bar is a global singleton, so nothing is plumbed through the
 * host — exactly how the scheduled-task list does it.
 */
function quoteItem(it: ForgeItem) {
  const payload = forgeItemDragPayload(it)
  if (!payload) return
  quoteQuestion.openComposer({ quote: payload, label: payload.filePath })
}

function quotePipeline(run: ForgePipelineRun) {
  const payload = pipelineDragPayload(run)
  if (!payload) return
  quoteQuestion.openComposer({ quote: payload, label: payload.filePath })
}

/**
 * Start dragging a CI run row into the chat. The payload carries both the run's
 * address and the commit it built, which is what distinguishes it from a plain
 * commit quote.
 */
function onPipelineDragStart(run: ForgePipelineRun, e: DragEvent) {
  if (!startQuoteDrag(e, pipelineDragPayload(run))) e.preventDefault()
}

/**
 * Quote a whole CI run from its detail header — the same payload builder the
 * row uses, so the card carries the pipeline marker and the commit it built in
 * both places.
 */
function onPipelineQuote(run: ForgePipelineRun) {
  const quote = pipelineDragPayload(run)
  if (!quote) return
  quoteQuestion.openComposer({ quote, label: quote.filePath })
}

function errorTitle(code: string): string {
  switch (code) {
    case 'ForgeAuthFailed': return t('forge.error.auth')
    case 'ForgeRateLimited': return t('forge.error.rateLimit')
    case 'ForgeNetworkError': return t('forge.error.network')
    // A not-found on a host with no token: the server cannot tell "private" from
    // "nonexistent" (private repos answer 404), so the title names the likelier
    // fix instead of letting the user hunt for a typo in the repository path.
    case 'ForgeNoCredential': return t('forge.error.noCredential')
    case 'NoForgeBinding': return t('forge.empty.noBindingHeader')
    default: return t('forge.error.generic')
  }
}

function formatTime(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleDateString()
}
</script>

<style scoped>
.forge-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
  /* Shared page surface for every left-panel tab (see --panel-page-bg). */
  background: var(--panel-page-bg);
}

/* ── Panel header — matches every other list page header ── */
.forge-header {
  display: flex;
  align-items: center;
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
  gap: var(--space-3);
}


/* Takes its natural width and shrinks only when the row runs out of room; the
   icon row beside it takes whatever is left (it needs a real width to decide
   how many buttons fit before folding the rest into "more"). */
.forge-header-title {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 0 1 auto;
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.forge-header-actions {
  flex: 1 1 auto;
}

/* Clickable repository badge — the context switcher for the bound remote,
   matching the app header's project/branch badges. */
.forge-repo-badge {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  padding: calc(3 * var(--dp)) calc(7 * var(--dp));
  border: none;
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}
.forge-repo-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
@media (hover: hover) {
  .forge-repo-badge:hover {
    background: var(--bg-tertiary);
  }
}
.forge-repo-menu-item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4) var(--space-6);
  border: none;
  background: transparent;
  color: var(--text-primary);
  font-size: var(--font-size-md);
  text-align: left;
  cursor: pointer;
  /* The "open repository" entry is an <a> so the browser handles the new tab
     natively; without this the UA underline would make it look unlike its
     sibling buttons. */
  text-decoration: none;
}
@media (hover: hover) {
  .forge-repo-menu-item:hover {
    background: var(--bg-secondary);
  }
}
/* Keyboard focus parity with the sibling buttons, which get the browser's
   default focus ring. The <a> would otherwise be indistinguishable. */
.forge-repo-menu-item:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: calc(-2 * var(--dp));
}
.forge-repo-menu-item.danger {
  color: var(--color-red);
}
/* Header buttons take their size, radius, colour and hover from the shared
   ActionBar rules (size="header"); only what is genuinely theirs lives here. */
.forge-header-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}

/* ── Sync-failure banner. Amber rather than red: the repository is reachable
   for live reads, only the background poll is failing, and the consequence is
   "tasks will not fire" rather than "the panel is broken". ── */
.forge-sync-error {
  display: flex;
  align-items: flex-start;
  gap: calc(6 * var(--dp));
  flex-shrink: 0;
  padding: calc(7 * var(--dp)) calc(12 * var(--dp));
  background: color-mix(in srgb, var(--color-yellow) 12%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--color-yellow) 30%, transparent);
  color: var(--color-yellow);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-snug);
}
.forge-sync-error > svg {
  flex-shrink: 0;
  margin-top: calc(2 * var(--dp));
}
.forge-sync-error-text {
  min-width: 0;
  overflow-wrap: anywhere;
}
.forge-sync-error-reason {
  font-family: var(--font-mono, monospace);
  opacity: 0.85;
}

/* ── Type tabs — same treatment as the stats panel tab bar (connected
   rectangular tabs, active gets a tinted background + bottom accent line) ── */
.forge-tabs {
  display: flex;
  align-items: stretch;
  height: calc(34 * var(--dp));
  flex-shrink: 0;
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
}
.forge-tab {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: calc(5 * var(--dp));
  flex: 1;
  min-width: 0;
  padding: 0 var(--space-7);
  border: none;
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  user-select: none;
  -webkit-tap-highlight-color: transparent;
  position: relative;
  /* Same shape as the stats tab bar: a little air above, rounded top corners,
     bottom flush with the bar so the active underline stays on its edge. */
  margin-top: var(--space-3);
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
}
/* The tab bar is a fixed-height strip, so a label that does not fit must be
   ellipsised rather than wrapped — wrapping would clip it mid-line. The icon
   keeps its size and only the text shrinks. */
.forge-tab-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.forge-tab > :deep(svg) {
  flex-shrink: 0;
}
@media (hover: hover) {
  .forge-tab:hover {
    /* Half the active tint (8%), same recipe as the stats tab bar: hover must
       sit clearly below the selected fill, not next to it. */
    background: color-mix(in srgb, var(--text-primary) 4%, transparent);
    color: var(--text-primary);
  }
}
.forge-tab.active {
  color: var(--text-primary);
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
}
.forge-tab.active::after {
  content: '';
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(2 * var(--dp));
  background: var(--accent-color);
}

/* Filter rows and chips are declared GLOBALLY (web/css/components.css): the
   activity tab renders its own toolbar from a child component, and a scoped rule
   only applies to the component that declares it. See the note there. */

/* ── Search ── */
.forge-search {
  padding: var(--space-4) var(--space-6);
  flex-shrink: 0;
}

/* ── Error card ──
   The card/loading chrome is shared (web/css/components.css). Only the margin
   differs here: the list card sits directly under the toolbar, so it wants less
   vertical breathing room than the detail page. */
.forge-error-card {
  margin: var(--space-4) var(--space-6);
}
.forge-error-title {
  color: var(--text-primary);
}


/* ── List ──
   .forge-row and .forge-row-text are declared GLOBALLY (web/css/components.css):
   the activity tab renders its own rows from a child component, so a scoped rule
   here would leave those rows with no flex layout, padding or ellipsis at all.
   Only the classes exclusive to this panel's two lists stay scoped. */
.forge-row-number {
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}
.forge-row-comments {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
}
.forge-loading-more {
  padding: var(--space-6);
  display: flex;
  justify-content: center;
}

/* ── Bind dialog ── */
.forge-bind-form {
  display: flex;
  flex-direction: column;
  gap: calc(14 * var(--dp));
  /* ModalDialog's .modal-body ships with no padding of its own, so the content
     supplies it — without this the form sits flush against the card edges. */
  padding: calc(14 * var(--dp)) var(--space-7) var(--space-7);
}
.forge-bind-section {
  display: flex;
  flex-direction: column;
}
.forge-bind-label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
  margin-bottom: var(--space-4);
}
.forge-bind-remotes {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
/* A remote row reads as one tappable object: brand mark, a two-line
   name/url stack, and a chevron signalling it commits a choice. */
.forge-remote-row {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  width: 100%;
  padding: calc(9 * var(--dp)) var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  /* Card step above the page surface: the row is one tappable object, not a
     piece of the page. */
  background: var(--bg-secondary);
  color: var(--text-primary);
  cursor: pointer;
  transition: border-color var(--duration-base) ease, background var(--duration-base) ease;
  text-align: left;
}
@media (hover: hover) {
  .forge-remote-row:hover:not(:disabled) {
    border-color: var(--accent-color);
    /* The row already sits on the card step, so the hover has to move past it
       (mixed from the text colour, which works in every theme). */
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
  .forge-remote-row:hover:not(:disabled) .forge-remote-chevron {
    color: var(--accent-color);
  }
}
.forge-remote-row:active:not(:disabled) {
  background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
}
.forge-remote-row:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}
.forge-remote-icon {
  flex-shrink: 0;
  color: var(--text-muted);
}
.forge-remote-text {
  display: flex;
  flex-direction: column;
  gap: 1px;
  flex: 1;
  min-width: 0;
}
.forge-remote-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
/* The remote's own API scheme, shown only when it states one. Muted and
   monospace: it is reference information about how the instance is reached, not
   a status or a warning. */
.forge-remote-scheme {
  margin-left: var(--space-3);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-normal);
  color: var(--text-muted);
  padding: 0 var(--space-2);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
}
.forge-remote-url {
  font-size: calc(11.5 * var(--dp));
  color: var(--text-muted);
  font-family: var(--font-mono);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* Non-official host hint inside a remote row. Amber, not red: binding is
   allowed, the user just has to know where the credential is going. */
.forge-remote-warning {
  font-size: var(--font-size-xs);
  color: var(--color-yellow);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.forge-remote-chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: color var(--duration-base) ease;
}
/* Separates the "pick a remote" shortcut from the manual URL fallback without
   another full-weight heading. */
.forge-bind-divider {
  height: 1px;
  background: var(--border-color);
  margin: calc(-2 * var(--dp)) 0;
}
/* The URL field and the platform picker share one box so the dialog reads as a
   single form. The picker keeps the native arrow: it is a choice, not free
   text. */
.forge-input,
.forge-select {
  width: 100%;
  box-sizing: border-box;
  padding: calc(9 * var(--dp)) var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
}
.forge-input::placeholder {
  color: var(--text-muted);
}
.forge-input:focus,
.forge-select:focus {
  outline: none;
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring);
}
.forge-select {
  font-family: inherit;
  cursor: pointer;
}
.forge-bind-error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--color-red) 8%, transparent);
  color: var(--color-red);
  font-size: calc(12.5 * var(--dp));
  line-height: var(--line-height-snug);
}
/* Pre-submit warning for a non-official host. Amber rather than red because it
   does not block: the bind is allowed, it just needs to be a knowing choice. */
.forge-bind-warning {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-4);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--color-yellow) 35%, transparent);
  background: color-mix(in srgb, var(--color-yellow) 12%, transparent);
  color: var(--color-yellow);
  font-size: calc(12.5 * var(--dp));
  line-height: var(--line-height-snug);
}
.forge-bind-warning svg {
  flex-shrink: 0;
}
</style>
