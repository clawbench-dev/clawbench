<template>
  <div class="session-list">
    <!-- Tag filter bar. Sits above the scroll area (not inside the pane) so it
         stays visible while the list scrolls, and is shared by both hosts
         (pinned sidebar and mobile drawer) since they both render SessionList.
         In tab mode it belongs to THIS project's tab only: the other projects'
         sessions are not described by this project's tags. -->
    <SessionTagFilterBar
      v-if="!tabsMode || activeTab === 'project'"
      :tags="filterTags"
      :active-tag="activeTag"
      @toggle="toggleTagFilter"
    />

    <!-- One scroll area per tab. In strip mode the other projects' cards are
         NOT a separate region: they sit after the project's own rows and
         scroll with them, so there is no height budget to negotiate and
         nothing can be squeezed. In tab mode each pane scrolls on its own. -->
    <div class="session-list-body">
    <!-- ── Project pane: one list, with derived sessions folded into groups ── -->
    <div v-show="!tabsMode || activeTab === 'project'" ref="listRef" class="session-list-pane">
      <!-- Only show the full-screen skeleton on first load / when the list is empty.
           On background refreshes the existing list stays visible so it can be
           swapped seamlessly to the new data (see loadSessions). -->
      <PanelSkeleton v-if="loading && sessions.length === 0" class="session-list-skeleton" variant="list" :rows="10" :meta="false" :label="t('common.loading')" />
      <div v-else-if="sessions.length === 0" class="session-empty">{{ t('session.noSessions') }}</div>
      <template v-else>
        <!-- Order is the backend's: pinned DESC first (a fixed block at the top),
             then the user's manual drag order (sort_order ASC).
             VueDraggable (SortableJS) owns the list root and reorders
             `sessions` in place via v-model. It replaces the former
             TransitionGroup: both drive the same DOM nodes, and running them
             together fights over the move animation. `animation` keeps the
             smooth slide.

             `sessions` holds only the TOP-LEVEL rows — a session that heads a
             fork group is one entry, and its group is rendered right after it.
             Dragging therefore moves the whole group as a unit, and a group can
             never be split by a drag. Two consequences that keep Sortable's
             index arithmetic honest: hidden rows are omitted from the DOM
             entirely (v-if, never v-show), and `draggable` admits only the
             top-level rows so a group member is never a drag source.

             Gesture: the drag starts ONLY from the row's ⋮ button (`handle`),
             identically on desktop and touch. Dragging the row body stays free
             for its normal jobs — selecting text on desktop, scrolling the list
             on touch — so no press delay is needed and the two can never fight.
             The button still opens the menu on a plain click; Sortable only
             takes over once the pointer moves PAST `fallbackTolerance` (see
             DRAG_FALLBACK_TOLERANCE — without it the tiniest finger wobble
             became a drag and ate the click).

             Menu entry point: the row's ⋮ button, on every device. There is
             deliberately no right-click and no long-press handler: a touch
             long-press synthesizes a `contextmenu` event on mobile (it is how
             the platform raises its selection menu), so a right-click binding
             would silently re-create a long-press menu there. The button is the
             single, identical gesture everywhere.

             Pinned rows are protected on the frontend, not just by the backend:
             `filter` keeps them from being dragged (with preventOnFilter off, so
             their ⋮ menu still opens), and the end-of-drag re-partition in
             pinPinnedRowsToTop is the hard guarantee that a plain row can never
             be left above them. onDragMove only smooths the interaction. -->
        <VueDraggable
          v-model="sessions"
          tag="div"
          class="session-rows"
          handle=".session-more-btn"
          filter=".session-row.pinned"
          draggable=".session-row.is-top"
          :prevent-on-filter="false"
          :fallback-tolerance="DRAG_FALLBACK_TOLERANCE"
          :animation="150"
          @move="onDragMove"
          @end="onDragEnd"
        >
          <template v-for="row in visibleRows" :key="row.session.id">
            <div
              :data-session-id="row.session.id"
              class="session-row"
              :class="[rowClasses(row), { 'is-quote-drop': quoteDropSessionId === row.session.id }]"
              @dragover="onRowDropOver($event, row.session.id)"
              @dragleave="onRowDragLeave(row.session.id)"
              @drop="onRowDrop($event, row.session.id)"
            >
              <!-- The edge carries exactly ONE signal. A running row gets the
                   travelling comet (driven by v-running-sweep); a blocked row
                   gets a full-width amber bar breathing in place instead.

                   These are two separate elements on purpose, not one element
                   restyled: the directive writes `transform` through the Web
                   Animations API, which outranks any plain CSS `transform`, so
                   a single element would keep travelling even when blocked. -->
              <span v-if="row.running" class="session-running-line" :class="{ 'is-blocked': row.blocked }">
                <i v-if="row.blocked" class="session-running-band"></i>
                <i v-else v-running-sweep class="session-running-band"></i>
              </span>
              <DelegateLight v-else-if="row.session.delegateStandby && !row.session.delegatePaused && row.status !== 'pending'" frame />
              <!-- 主行（会话格 + ⋮）单独包一层：.session-row 是竖排（主行 + 子行），
                   这一层负责把会话格与 ⋮ 横排。运行光带挂在整块 .session-row 的
                   底边，跟普通会话行一致（子行只是行里的一部分，不另画光带）。 -->
              <div class="session-row-main">
                <div
                  class="session-item"
                :class="{ active: row.session.id === currentSessionId }"
                @click="selectSession(row.session.id, row.session.backend)"
              >
                <div class="session-item-info">
                  <div class="session-item-header">
                    <Network v-if="row.session.delegateGroup" :size="14" class="delegate-glyph" :aria-label="t('delegate.title')" />
                    <span class="session-item-title">{{ row.session.title }}</span>
                    <CirclePause v-if="row.session.delegatePaused" :size="14" :aria-label="t('delegate.status.paused')" />
                    <!-- Workflow runs are sessions with a fixed icon + a tag: the
                         run's identity is the flow, not an agent, so the agent
                         chip below is skipped and this line carries the type. -->
                    <span v-if="row.session.sessionType === 'workflow'" class="session-item-workflow">
                      <Network :size="12" />
                      {{ t('session.workflowTag') }}
                    </span>
                    <!-- Generation chip, shown from the SECOND generation on.
                         A direct fork (depth 1) needs no label: the indent, the
                         tree rail and the anchor's "N forks" count already say
                         "this hangs off that row" three times over, and the chip
                         spends the title line's scarcest space repeating it. Only
                         a fork OF a fork carries a fact the structure cannot
                         express — that it is not a sibling of the rows above it. -->
                    <span v-if="row.depth > 1" class="session-fork-gen" :title="t('session.forkGenerationTitle', { n: row.depth })">{{ t('session.forkGeneration', { n: row.depth }) }}</span>
                  </div>
                  <div class="session-item-meta">
                    <span class="session-item-time">{{ formatRelativeTime(row.session.updatedAt) }}</span>
                    <!-- Workflow runs are sessions with the same stacked-agent preview a
                         group row uses: the agents its graph runs. The run's identity is
                         the flow, not an agent, so the single-agent chip below is skipped
                         for workflow rows. -->
                    <span v-if="row.session.sessionType === 'workflow'" class="session-item-group">
                      <Network :size="12" />
                      <AvatarStack v-if="workflowStackMembers(row.session.id).length" class="group-member-stack" :members="workflowStackMembers(row.session.id)" size="sm" :max="4" />
                    </span>
                    <!-- Group rows swap the single-agent chip for a group glyph
                         plus a stacked member preview: a group's agentId is its
                         HOST, so the agent chip would read as a 1:1 chat. -->
                    <span v-if="workflowRows[row.session.id] && workflowRowMetaVisible(row.session.id)" class="session-item-workflow-meta" :data-tone="runStatusTone(workflowRows[row.session.id].status)">
                      <template v-if="workflowRowShowsStatus(row.session.id)">
                        <span class="session-wf-dot"></span>
                        {{ workflowStatusLabel(row.session.id) }}
                      </template>
                      <template v-if="workflowRows[row.session.id].round > 0">
                        <span v-if="workflowRowShowsStatus(row.session.id)" class="session-wf-meta-sep">·</span>
                        {{ t('workflow.run.round', { n: workflowRows[row.session.id].round + 1 }) }}
                      </template>
                    </span>
                    <span v-if="row.session.delegateGroup" class="session-item-agent delegate-group" :title="row.session.delegateGroup">{{ t('delegate.groupLabel') }} · {{ row.session.delegateGroup }}</span>
                    <span v-else-if="row.session.sessionType === 'group'" class="session-item-group">
                      <Users :size="12" />
                      <GroupMemberStack :members="row.session.groupMembers || []" />
                    </span>
                    <span v-else-if="row.session.sessionType !== 'workflow'" class="session-item-agent"><AgentIcon :backend="sessionAgentBackend(row.session)" :name="sessionAgentName(row.session)" :avatar="sessionAgentAvatar(row.session)" size="sm" /> {{ sessionAgentName(row.session) }}</span>
                    <!-- Group mode: an independent tag with its own glyph, so it
                         reads as metadata about the group rather than a suffix
                         of the member stack. Omitted when the mode is unknowable
                         (empty roster) — never guessed. -->
                    <span v-if="row.session.sessionType === 'group' && groupModeLabel(row.session)" class="session-item-group-mode">
                      <component :is="groupModeIcon(row.session)" :size="10" />
                      {{ groupModeLabel(row.session) }}
                    </span>
                    <!-- A group's `model` is the HOST's model, not a property of
                         the group; showing it beside the member stack reads as
                         "the group runs on one model". Suppressed for groups. -->
                    <span v-if="row.session.model && row.session.sessionType !== 'group' && row.session.sessionType !== 'workflow'" class="session-item-model">{{ sessionModelLabel(row.session) }}</span>
                  </div>
                  <!-- Fork-group toggle, inlined on the anchor row itself.
                       A separate header row made the group read as "a session,
                       then an unrelated section"; putting the control inside the
                       row means the anchor IS the group, so there is only one
                       thing on screen in both states.

                       It is a real <button> so it can be tabbed to, and
                       @click.stop keeps it from also selecting the session
                       underneath (the row's own click handler). It deliberately
                       carries no `.session-item`, because keyboard navigation
                       maps its index onto querySelectorAll('.session-item') —
                       an extra match here would shift every row after it. -->
                  <button
                    v-if="row.isAnchor"
                    class="session-fork-toggle"
                    :class="{ collapsed: isForkCollapsed(row.session.id) }"
                    :aria-expanded="!isForkCollapsed(row.session.id)"
                    :title="t('session.forkGroupTitle')"
                    @click.stop="toggleForkCollapsed(row.session.id)"
                  >
                    <ChevronDown :size="11" class="fork-toggle-chevron" />
                    <Split :size="11" />
                    <span>{{ t('session.forkCount', { n: row.childCount }) }}</span>
                  </button>
                  <div v-if="row.session.tags && row.session.tags.length" class="session-item-tags">
                    <span
                      v-for="tag in row.session.tags"
                      :key="tag.name"
                      class="session-tag"
                      :style="tagAccentStyle(tag.name)"
                    >{{ tag.name }}</span>
                  </div>
                </div>
                <!-- Status slot. One element, two mutually exclusive states
                     (see rowStatus): pending outranks unread. They used to
                     share a single dot, which made "there is a reply" and "it
                     is blocked waiting for your approval" look identical.

                     A running row shows NOTHING here: the bottom-edge comet
                     already carries "work is progressing", so a second marker
                     in the slot would say the same thing twice. With no status
                     the element is not rendered at all, so the slot costs the
                     row no width. -->
                <span
                  v-if="row.status"
                  class="session-status"
                  :class="`is-${row.status}`"
                  :title="statusLabel(row.status)"
                  :aria-label="statusLabel(row.status)"
                  role="img"
                >
                  <ShieldAlert v-if="row.status === 'pending'" :size="14" />
                </span>
              </div>
                <!-- 工作流运行会话行跟普通会话一样给 ⋮ 菜单（置顶 / 重命名 / 标签 /
                     移动项目 / 归档 / 删除），只是「分享」对它不给（见下方菜单项）。 -->
                <button class="session-more-btn" :title="t('common.moreActions')" @click.stop="showMenuFromButton($event, row.session)">
                  <MoreVertical :size="15" />
                </button>
              </div>
              <!-- 工作流运行会话：正在执行的节点子行。只列「正在跑 / 等你回答
                   （含交接卡等你确认）」的节点，已结束与未开始的一律不列；并行
                   跑几个就列几行。点一行直接进那个节点那一次执行的会话页。 -->
              <div
                v-if="activeWorkflowNodes[row.session.id]?.length"
                class="session-wf-nodes"
                data-role="workflow-active-nodes"
              >
                <button
                  v-for="node in activeWorkflowNodes[row.session.id]"
                  :key="node.id"
                  type="button"
                  class="session-wf-child"
                  :class="{ 'is-running': node.status === 'running', 'is-waiting': node.status === 'waiting_input' }"
                  :data-node-id="node.nodeId"
                  @click.stop="openWorkflowNodeFromList(row.session, node)"
                >
                  <span class="session-wf-child-avatar">
                    <AgentIcon :backend="getAgentBackend(node.agentId)" :name="getAgentName(node.agentId)" :avatar="getAgentAvatar(node.agentId)" size="sm" />
                  </span>
                  <span class="session-wf-child-name">{{ node.nodeName || node.nodeId }}</span>
                  <span class="session-wf-child-status">
                    <span
                      class="li-spinner session-wf-child-ring"
                      :class="{ 'is-waiting': node.status === 'waiting_input' }"
                      aria-hidden="true"
                    ></span>
                    {{ t(`workflow.status.${runStatusKey(node.status)}`) }}
                  </span>
                </button>
              </div>
            </div>
          </template>
        </VueDraggable>
      </template>

      <!-- ── Other projects: sessions elsewhere, as cards ──
           Strip mode (the default): the cards sit directly under the project's
           own rows and scroll with them. Tab mode: the same cards fill their
           own pane below (see .session-list-pane--cross). One component, two
           placements — the card markup and its expand logic are identical. -->
      <OtherProjectCards
        v-if="!tabsMode && crossGroups.length > 0"
        :groups="crossGroups"
        @select="selectCrossSession"
      />
    </div><!-- /session-list-pane -->

    <!-- ── Other projects pane: tab mode only ──
         A separate scroll container, so switching tabs never carries the other
         pane's scroll position across (and the project pane's drag list is
         never mixed with rows it does not own). -->
    <div
      v-if="tabsMode"
      v-show="activeTab === 'cross'"
      class="session-list-pane session-list-pane--cross"
    >
      <OtherProjectCards v-if="crossGroups.length > 0" :groups="crossGroups" @select="selectCrossSession" />
      <div v-else class="session-empty">{{ t('session.crossEmpty') }}</div>
    </div>
    </div><!-- /session-list-body -->

    <!-- Session menu (pin/rename/tags/archive/remove), opened from the row's ⋮
         button or a right-click on the row. Reuses the shared file-manager
         context menu (.context-menu / .context-menu-item in css/components.css)
         so positioning, styling and viewport clamping stay in one place. -->
    <Teleport to="body">
      <div v-if="contextMenu.visible" class="context-menu visible" :style="{ left: contextMenu.x + 'px', top: contextMenu.y + 'px' }" @click.stop @contextmenu.prevent.stop>
        <div class="context-menu-item" @click.stop="togglePin(contextMenu.sessionId, contextMenu.pinned)">
          <component :is="contextMenu.pinned ? PinOff : Pin" :size="14" />
          {{ contextMenu.pinned ? t('common.unpin') : t('common.pin') }}
        </div>
        <div class="context-menu-item" @click.stop="renameSessionFromMenu(contextMenu.sessionId)">
          <PencilLine :size="14" />
          {{ t('common.rename') }}
        </div>
        <div class="context-menu-item" @click.stop="openTagDialogFromMenu(contextMenu.sessionId)">
          <Tags :size="14" />
          {{ t('common.setTags') }}
        </div>
        <!-- Re-bind the conversation to another existing project, history kept
             (issue #685). A group moves as a whole (timeline + all member rows);
             task executions belong to their task and do not get this entry. -->
        <div
          v-if="canMoveFromMenu"
          class="context-menu-item"
          data-menu-item="move-project"
          @click.stop="openMoveDialogFromMenu(contextMenu.sessionId)"
        >
          <FolderInput :size="14" />
          {{ t('sessionMove.title') }}
        </div>
        <!-- Doubles as the share-state indicator (mirrors the file header's
             "Share link" item): highlighted, with a trailing check, when this
             conversation already has a live public link. The label itself stays
             plain — the check is the same "this option is on" language the file
             menu uses for word wrap / line numbers.
             Gone entirely when the 分享 master switch is off: turning it off
             revokes every conversation link server-side, so the entry could
             only open a dialog that cannot publish. -->
        <div
          v-if="shareAllowed && canShareFromMenu"
          class="context-menu-item"
          :class="{ active: isSessionShared(contextMenu.sessionId) }"
          @click.stop="openShareDialogFromMenu(contextMenu.sessionId)"
        >
          <MessageSquareShare :size="14" />
          {{ t('sessionShare.button') }}
          <span v-if="isSessionShared(contextMenu.sessionId)" class="wrap-check">✓</span>
        </div>
        <div class="context-menu-item" @click.stop="archiveFromMenu(contextMenu.sessionId)">
          <Archive :size="14" />
          {{ t('common.archive') }}
        </div>
        <div class="context-menu-divider" />
        <div class="context-menu-item danger" @click.stop="destroyFromMenu(contextMenu.sessionId)">
          <Trash2 :size="14" />
          {{ t('chat.actions.destroySession') }}
        </div>
      </div>
      <!-- Full-viewport click-catcher: one tap/click anywhere dismisses the menu. -->
      <div v-if="contextMenu.visible" class="ctx-overlay" @click="closeContextMenu" />
    </Teleport>

    <SessionMoveDialog
      :open="moveDialog.open"
      :session-id="moveDialog.sessionId"
      :current-path="moveDialog.currentPath"
      @close="moveDialog.open = false"
      @moved="handleSessionMoved"
    />
    <SessionTagDialog
      :open="tagDialog.open"
      :session-id="tagDialog.sessionId"
      :initial-tags="tagDialog.initialTags"
      @close="tagDialog.open = false"
    />
    <SessionShareDialog
      :open="shareDialog.open"
      :session-id="shareDialog.sessionId"
      @close="shareDialog.open = false"
    />
  </div>
</template>

<script setup>
import { ref, reactive, watch, computed, nextTick, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueDraggable } from 'vue-draggable-plus'
import { Archive, ChevronDown, Pin, PinOff, PencilLine, MessageSquareShare, Tags, Trash2, MoreVertical, Split, Users, Crown, AtSign, ShieldAlert, FolderInput } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import SessionTagDialog from '@/components/session/SessionTagDialog.vue'
import SessionMoveDialog from '@/components/session/SessionMoveDialog.vue'
import SessionShareDialog from '@/components/session/SessionShareDialog.vue'
import SessionTagFilterBar from '@/components/session/SessionTagFilterBar.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { Network, CirclePause } from 'lucide-vue-next'
import DelegateLight from '@/components/delegate/DelegateLight.vue'
import { getRunBySession, runStatusKey, runStatusTone } from '@/components/workflow/api'
import { buildRunTrack } from '@/components/workflow/runTrack'
import AvatarStack from '@/components/common/AvatarStack.vue'
import { getRun, getRunBySession, isActiveRun, listWorkflows, runStatusKey, runStatusTone } from '@/components/workflow/api'
import { requestOpenWorkflowNode } from '@/components/workflow/nodeRequest'
import GroupMemberStack from '@/components/session/GroupMemberStack.vue'
import { tagAccentStyle } from '@/utils/tagColor.ts'
import { useAgents } from '@/composables/useAgents'
import { useSessionShare } from '@/composables/useSessionShare'
import { useListNav } from '@/composables/useListNav'
import { useListKeys } from '@/composables/useListKeys'
import { useDialog } from '@/composables/useDialog.ts'
import { useToast } from '@/composables/useToast'
import { useSessionIdentity, reconcileRunningSessions, renameSessionById } from '@/composables/useSessionIdentity.ts'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import { hasQuoteDragData, readQuoteDragData } from '@/utils/quoteDrag'
import { attachDragTargets, hasAttachDragData, readAttachDragData } from '@/utils/attachDrag'
import { hasItemDragData, hasPendingItemDrag, readItemDragData, takePendingItemDrag } from '@/utils/itemDrag'
import { hydrateDraggedQuote } from '@/utils/quoteHydrate'
import { dispatchToTarget, mintPendingQuoteId, requestTarget } from '@/composables/useConversationTarget'
import { useCrossProjectSessions } from '@/composables/useCrossProjectSessions.ts'
import { formatRelativeTime } from '@/utils/format.ts'
import { baseName } from '@/utils/path.ts'
import { apiPatch, apiPut } from '@/utils/api.ts'
import { coalescedJson } from '@/utils/inflightGet.ts'
import { buildSessionForkTree } from '@/utils/sessionForkTree.ts'
import { rowStatus, statusLabelKey } from '@/utils/sessionRowStatus'
import OtherProjectCards from '@/components/session/OtherProjectCards.vue'
import { toFixedCSS, localConfig } from '@/composables/useSettingsConfig'
import { clampMenuToViewport, visibleContextMenu } from '@/utils/contextMenuClamp'
import { useShareKindAllowed, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { store } from '@/stores/app.ts'
import { appLog } from '@/utils/appLog'
import { buildRenameGenerateOptions } from '@/utils/sessionRename'

const props = defineProps({
  currentSessionId: String,
  runningSessionIds: { type: Set, default: () => new Set() },
  isActive: { type: Boolean, default: true },
  /** Which pane the list shows in tab mode ('project' | 'cross'). Owned by the
   *  host because the tab bar lives outside the list's scroll area. */
  activeTab: { type: String, default: 'project' },
})

const emit = defineEmits(['select', 'archive', 'destroy', 'update:activeTab'])

/**
 * How far the pointer may travel before Sortable turns a press on the ⋮ button
 * into a drag.
 *
 * The button serves two gestures: a tap opens the row menu, a drag reorders.
 * Sortable's default (`0`) means the FIRST touchmove — however small — is
 * already a drag. A real finger always drifts 1–3px between touching down and
 * lifting, so on Android almost every tap became a drag: the row flashed
 * `.sortable-chosen`/`.sortable-ghost` and Sortable's global capture-phase
 * click handler swallowed the click, leaving the menu shut. Only a perfectly
 * still tap worked, which read as "tapping the dots does nothing, but tapping
 * slightly off to the right sometimes works".
 *
 * 12px is the smallest value that survived a ±6px random-walk wobble in a
 * reproduction against the real library, while staying far below the row's
 * ~44dp touch target — a deliberate drag crosses it within the first frame or
 * two, so reordering still feels immediate. Values ≥16 start to require a
 * visible lurch before the drag engages.
 */
const DRAG_FALLBACK_TOLERANCE = 12

const { t } = useI18n()
const { getAgentBackend, getAgentName, getAgentAvatar, getAgentModel } = useAgents()
const { isSessionShared, setSharedSessionIds, resetSessionShareState } = useSessionShare()
const dialog = useDialog()
const toast = useToast()
// 分享 switches (功能编排). Off revokes every conversation link, so the
// "已分享" badges must go too — a stale check would advertise a link that 404s.
// Gated per KIND: only conversation links are created from this menu, so a
// per-kind switch for files/meetings must not remove it.
const shareAllowed = useShareKindAllowed('sessions')
const { runningSessionsVersion } = useSessionIdentity()
const { groups: crossGroups } = useCrossProjectSessions()

/**
 * Where the other projects' sessions live (设置 → 聊天 → 其他项目卡片):
 *   strip — cards under this project's rows, one scroll (default)
 *   tabs  — a bottom bar switching between this project and the others
 * Read straight from the local config so flipping the setting re-lays-out an
 * already-mounted list (both hosts share this one reactive object).
 */
const tabsMode = computed(() => localConfig.sessionOtherProjectMode === 'tabs')

/**
 * In tab mode the "other projects" pane has nothing to switch to once the last
 * card goes away — the bar unmounts and the pane would be stranded. Snap back
 * to this project. Also runs when the user flips the setting back to 'strip'
 * while sitting on the cross tab.
 */
watch(
  [() => crossGroups.value.length, tabsMode],
  ([count, tabs]) => {
    if (props.activeTab === 'project') return
    if (!tabs || count === 0) emit('update:activeTab', 'project')
  },
)

// ── Dropping a quote onto a row ─────────────────────────────────────────────
// A quote dragged from a commit / task / issue / meeting can be dropped on the
// CHAT COLUMN (lands in the active conversation) or on a ROW here (lands in
// THAT session's draft). The row is the only way to pick a destination with the
// pointer, since a drag cannot open the session picker.
//
// The rows are also Sortable's drag handles, but only via `.session-more-btn`,
// and Sortable reacts only to drags it started — a quote payload passes through
// untouched. The handlers below return early for anything that is not a quote,
// so reordering is unaffected.
/**
 * Header comment for the two drop payloads a session row accepts.
 *
 * A row is a drop target for BOTH kinds of drag this app produces:
 *  - a QUOTE card (commit / task / mail / CI row) → staged as a quote;
 *  - an internal ATTACH drag (file manager entries) → attached to that
 *    session's draft.
 *
 * Both land in the same draft via `dispatchToTarget`, so a row behaves the
 * same whichever the user dragged. Keeping them in one handler matters for
 * `preventDefault`: the browser only allows the drop if the row itself accepts
 * it, and since the chat column's handlers no longer cover the sidebar, a
 * silent `return` here means the drag is cancelled outright.
 */

/** Row currently under a drop drag, for the drop highlight. '' when none. */
const quoteDropSessionId = ref('')

/** Whether this drag event is one a row can accept (quote card, internal file
 *  drag, or an item dragged out of a hosted app). */
function isRowDropPayload(dt) {
  // 条目还有一条备用通道：沙箱 iframe 跨源，自定义 MIME 可能在 dataTransfer 里
  // 读不到，载荷改为应用 postMessage 交过来（见 utils/itemDrag.ts）。
  return hasQuoteDragData(dt) || hasAttachDragData(dt) || hasItemDragData(dt) || hasPendingItemDrag()
}

function onRowDropOver(e, sessionId) {
  if (!isRowDropPayload(e.dataTransfer)) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy'
  quoteDropSessionId.value = sessionId
}

function onRowDragLeave(sessionId) {
  if (quoteDropSessionId.value === sessionId) quoteDropSessionId.value = ''
}

function onRowDrop(e, sessionId) {
  // Parsed in the same exclusivity order as the chat column's handler: a quote
  // is a label-only payload, an item carries its own text and pictures, and a
  // plain attach payload is a path. Reading an item as an attach payload would
  // contribute an empty path.
  const quote = readQuoteDragData(e.dataTransfer)
  const item = quote ? null : (readItemDragData(e.dataTransfer) ?? takePendingItemDrag())
  const attach = quote || item ? null : readAttachDragData(e.dataTransfer)
  quoteDropSessionId.value = ''
  if (!quote && !item && !attach) return
  e.preventDefault()
  // Sortable listens on the container; a drop it did not start must not reach
  // it, or the list would try to reorder around a foreign payload.
  e.stopPropagation()
  if (quote) {
    void deliverDraggedQuote(quote, sessionId)
    return
  }
  if (item) {
    // An item is ONE attachment: hand it over whole, never split into its
    // pictures plus a text entry.
    deliverDraggedAttachments([item], sessionId)
    return
  }
  deliverDraggedAttachments(attachDragTargets(attach), sessionId)
}

/**
 * Stage DRAGGED entries into one session's draft: file-manager rows, or an item
 * dragged out of a hosted app (which arrives as a single entry).
 *
 * The delivery is `dispatchToTarget` — the same path the session picker and
 * the quote drop use — so the file ends up looking identical however it got
 * there. `add` does NOT switch to the row's session: the file waits in that
 * session's stored draft until the user opens it, exactly as a dropped quote
 * card does.
 */
function deliverDraggedAttachments(entries, sessionId) {
  if (!entries || entries.length === 0) return
  const request = { mode: 'add', quotes: [], attachments: entries, text: '' }
  void dispatchToTarget({ kind: 'session', id: sessionId }, request).then(
    (ok) => { if (!ok) requestTarget(request) },
    () => requestTarget(request),
  )
}

/**
 * Stage a DRAGGED quote into one session's draft, fetching its content first
 * when its source needs that.
 *
 * Which sources need a fetch is NOT decided here: the hydrator registry owns it
 * (utils/quoteHydrate.ts). This used to be a second hand-written `if` chain that
 * only knew about meetings, so a mail row dragged onto a session row silently
 * did nothing — while the same drag onto the chat column worked. Both drop sites
 * now share one implementation.
 */
async function deliverDraggedQuote(payload, sessionId) {
  const resolved = await hydrateDraggedQuote(payload)
  if (!resolved) return
  deliverQuoteToSession(resolved, sessionId)
}

/**
 * Stage a quote into one session's draft.
 *
 * `dispatchToTarget` is the same delivery the session picker uses, so the card
 * looks and behaves identically however it got there. On failure (bridge
 * missing, network throw) it falls back to the picker — the payload must never
 * be silently dropped.
 */
function deliverQuoteToSession(payload, sessionId) {
  const request = {
    mode: 'add',
    quotes: [{ ...payload, note: '', id: mintPendingQuoteId() }],
    attachments: [],
    text: '',
  }
  void dispatchToTarget({ kind: 'session', id: sessionId }, request).then(
    (ok) => { if (!ok) requestTarget(request) },
    () => requestTarget(request),
  )
}

// The drag-bound array. It holds only TOP-LEVEL rows: a session that heads a
// fork group is one entry here, and its group members live in
// `membersByAnchor` and are rendered right after it. Dragging therefore moves
// the whole group, and a group can never be split by a drag.
const sessions = ref([])

// Workflow run rows (declared after `sessions`: refreshWorkflowRows reads it).
const workflowRows = ref({})
// workflowId → the agent ids its graph uses (from the workflow summaries), so a
// run row can show the same stacked-agent preview a group row does.
const workflowAgents = ref({})
let workflowFetchSeq = 0
let workflowRefreshTimer = null
// anchorId → its group members (shallowest generation first), and every session
// by id (members included). Both are rebuilt from the server response; the
// `byId` map is what the row menu resolves against, since a group member is not
// in `sessions`.
const membersByAnchor = ref(new Map())
const sessionsById = ref(new Map())
const loading = ref(false)
const refreshing = ref(false) // a reload (loadSessions) is in flight
// Tag filter. Single-select: '' means no filter. Sent to the server so the
// returned set matches what the chips promise.
const activeTag = ref('')
// Tags in use in the current project (with session counts), for the filter bar.
const filterTags = ref([])
const listRef = ref(null)
let reloadDebounce = null
let removeEventHandler = null

// Fork-group collapse state, keyed by anchor session id. In-memory only, same
// as the cross-project pane's: the pane is v-show'd (never unmounted) while the
// app runs, so it survives tab switches and list reloads, and resets on page
// reload. Default is EXPANDED — a freshly forked session is the one the user
// just created, so its group should be visible.
const collapsedAnchors = reactive(new Set())
function isForkCollapsed(anchorId) {
  return collapsedAnchors.has(anchorId)
}
function toggleForkCollapsed(anchorId) {
  if (collapsedAnchors.has(anchorId)) collapsedAnchors.delete(anchorId)
  else collapsedAnchors.add(anchorId)
}

/**
 * Expand the group holding `sessionId`, if any.
 *
 * A collapsed anchor must never hide the row the user is actually on: a
 * notification deep link or a cross-project jump can land on a group member
 * whose anchor was collapsed earlier. Auto-expanding (rather than overriding
 * the collapsed flag at render time) keeps the header's chevron truthful and
 * leaves the user free to collapse it again afterwards.
 */
function expandGroupOf(sessionId) {
  if (!sessionId) return
  for (const [anchorId, members] of membersByAnchor.value) {
    if (members.some(m => m.session.id === sessionId)) {
      collapsedAnchors.delete(anchorId)
      return
    }
  }
}


/**
 * The group's chat mode, derived from the member preview: the preview's
 * `isHost` is read straight from the group row's authoritative host pointer
 * (see service.GroupMembersForGroups), so a member carrying it means host mode
 * and a non-empty roster without one means free mode.
 *
 * Returns '' when the mode cannot be told apart — an empty roster (a preview
 * fetch that failed, or a free group whose members are all disabled). The chip is then
 * simply omitted rather than guessed: showing the wrong mode is worse than
 * showing none.
 */
function groupModeOf(session) {
  const members = session.groupMembers || []
  if (members.length === 0) return ''
  return members.some(m => m.isHost) ? 'host' : 'free'
}

/** Display label for a group row's mode chip ('' when unknown). */
function groupModeLabel(session) {
  const mode = groupModeOf(session)
  if (mode === 'host') return t('group.hostMode')
  if (mode === 'free') return t('group.freeMode')
  return ''
}

/** Icon for a group row's mode chip: a crown for the host, an @ for the
 *  free-mode relay (members @-mention each other to hand over the floor). */
function groupModeIcon(session) {
  return groupModeOf(session) === 'host' ? Crown : AtSign
}

/** Tooltip / aria label for a status slot (see utils/sessionRowStatus). */
function statusLabel(status) {
  return t(statusLabelKey(status))
}

/**
 * Agent display identity for a session row's chip.
 *
 * The local agent list is scoped to the CURRENT project, so a row from another
 * project may name an agent that is scoped to ITS project and absent from the
 * list — `getAgentName` then falls back to the raw id and `getAgentBackend`
 * returns '', which also degrades the icon to an initial letter. The server
 * therefore ships the identity on the session row itself.
 *
 * Order differs per field on purpose: the name prefers the server (it resolves
 * against the full registry, which the local list cannot), while the avatar
 * prefers the local agent (the server only ships an avatar for agents the
 * caller cannot resolve, so both orders agree — this one avoids shipping the
 * SVG twice when they overlap).
 *
 * `backend` prefers the agent too, so every row that resolves today renders
 * byte-identically; the row's own column is only the fallback for an agent the
 * local list does not know.
 */
function sessionAgentName(session) {
  return session?.agentName || getAgentName(session?.agentId) || ''
}

function sessionAgentBackend(session) {
  return getAgentBackend(session?.agentId) || session?.backend || ''
}

function sessionAgentAvatar(session) {
  return getAgentAvatar(session?.agentId) || session?.agentAvatar || ''
}

/**
 * Display name for a session row's model chip.
 *
 * `session.model` stores the model ID (it is what gets sent back to the agent),
 * which for ACP backends can be a variant string like cursor's "default[]" —
 * meaningless to the user. Resolve it against the agent's model list to show the
 * human name ("Auto"); fall back to the raw ID when the list has no match (the
 * model was retired, or the agents list has not loaded yet).
 */
function sessionModelLabel(session) {
  const id = session?.model
  if (!id) return ''
  const model = session.agentId ? getAgentModel(session.agentId, id) : undefined
  return model?.name || id
}

/**
 * The rows actually rendered, in order: each top-level row followed by its
 * group members when expanded. A collapsed group's members are omitted from
 * the DOM entirely (the template v-if's on `isForkCollapsed`), never merely
 * hidden — that keeps the draggable index arithmetic and the keyboard nav
 * index working on exactly the set of visible rows.
 */
// ── Workflow run rows ──
// A run IS a session (`session_type = 'workflow'`); its progress lives on the
// run, not the session, so the row asks the workflow API for it. Kept per-session
// and refreshed on the same debounced reload as the session list (runs only
// change while the list is being refreshed anyway).
//
// `onlySessionIds` 给了就只重拉这几条会话的运行（`workflow_run_update` 事件里
// 带的就是它那条会话），否则全量补拉（列表重建 / 重连 / 版本号 bump）。
async function refreshWorkflowRows(onlySessionIds) {
  const seq = ++workflowFetchSeq
  const only = onlySessionIds && onlySessionIds.length > 0 ? new Set(onlySessionIds) : null
  const ids = sessions.value
    .filter((s) => s.sessionType === 'workflow' && (!only || only.has(s.id)))
    .map((s) => s.id)
  // A run that finished (or vanished) must not keep a stale progress chip.
  const next = {}
  for (const id of ids) {
    if (workflowRows.value[id]) next[id] = workflowRows.value[id]
  }
  if (only) {
    // 只重拉一条会话：其余会话的行原样留着（否则一次事件就把整张表清空）。
    for (const [id, row] of Object.entries(workflowRows.value)) {
      if (!(id in next)) next[id] = row
    }
  }
  workflowRows.value = next
  if (ids.length === 0) {
    // 推进了 seq：之前还在飞的刷新回来看到 seq 不匹配，不会把旧数据写回来。
    if (!only) workflowAgents.value = {}
    return
  }
  const [results, summaries] = await Promise.all([
    Promise.all(ids.map((id) => getRunBySession(id).catch(() => null))),
    listWorkflows().catch(() => []),
  ])
  // A newer refresh started while this one was in flight: its result wins.
  if (seq !== workflowFetchSeq) return
  const merged = only ? { ...workflowRows.value } : {}
  results.forEach((run, i) => {
    if (!run) {
      // 只重拉一条时 merged 是从旧表拷来的：那条运行没了/查不到就得把旧行
      // 清掉，否则列表里会留着一个永远不会更新的进度芯片。
      if (only) delete merged[ids[i]]
      return
    }
    // 列表接口返回的运行摘要**不带节点记录**（nodes 只有详情接口才有）。直接
    // 换上它会让行下面的子行整段消失、等详情回来再长出来（刷一次闪一下）。
    // 所以摘要没带 nodes 时先沿用上一轮已知的节点记录，等详情到了再整体替换。
    // 但运行已经结束时不能沿用：那会把最后一次「运行中」的节点留成永远的子行。
    const prev = workflowRows.value[ids[i]]
    merged[ids[i]] = Array.isArray(run.nodes)
      ? run
      : { ...run, nodes: isActiveRun(run.status) ? (prev?.nodes || []) : [] }
  })
  workflowRows.value = merged
  // 还在跑的运行：再拉一次详情，拿到节点记录，供行下面的「正在执行的节点」用。
  const activeIds = Object.keys(merged)
    .filter((id) => (!only || only.has(id)) && isActiveRun(merged[id].status))
  if (activeIds.length > 0) {
    const details = await Promise.all(activeIds.map((id) => getRun(merged[id].id).catch(() => null)))
    if (seq !== workflowFetchSeq) return
    const withNodes = { ...merged }
    details.forEach((detail, i) => {
      if (detail && Array.isArray(detail.nodes)) withNodes[activeIds[i]] = detail
    })
    workflowRows.value = withNodes
  }
  const agentsByWorkflow = {}
  for (const s of summaries) {
    if (s.agents?.length) agentsByWorkflow[s.id] = s.agents
  }
  workflowAgents.value = agentsByWorkflow
}

/** 待刷新的会话 id：一次状态跃迁可能连发几条事件，防抖后合成一次。 */
let pendingWorkflowSessionIds = new Set()
/** 防抖窗口里是否攒到过「全量补拉」请求（重连 / 列表重建 / 版本号 bump）。 */
let pendingWorkflowFull = false

/**
 * 运行状态事件触发的防抖重拉。
 *
 * 给了 `sessionId` 就只重拉那一条会话的运行（事件载荷 `notify.go:34-39` 里带
 * 着它）；不给（重连 / 列表重建 / 版本号 bump）则全量补拉。期间攒了多条不同
 * 会话的 id 就一起拉；只要攒到过「全量」就整轮退回全量。
 */
function scheduleWorkflowRefresh(sessionId) {
  if (typeof sessionId === 'string' && sessionId) pendingWorkflowSessionIds.add(sessionId)
  else pendingWorkflowFull = true
  if (workflowRefreshTimer) clearTimeout(workflowRefreshTimer)
  workflowRefreshTimer = setTimeout(() => {
    workflowRefreshTimer = null
    const only = pendingWorkflowFull ? undefined : [...pendingWorkflowSessionIds]
    pendingWorkflowFull = false
    pendingWorkflowSessionIds = new Set()
    void refreshWorkflowRows(only)
  }, 300)
}

/** WS 重连：断线期间漏掉的状态事件靠这一次全量重拉补齐。 */
function onWorkflowReconnect() {
  scheduleWorkflowRefresh()
}

/** Stack preview for a workflow run row: the agents the flow's graph uses. */
function workflowStackMembers(sessionId) {
  const run = workflowRows.value[sessionId]
  const agentIds = run ? workflowAgents.value[run.workflowId] || [] : []
  return agentIds.map((agentId) => ({
    id: agentId,
    agentId,
    name: getAgentName(agentId),
    backend: getAgentBackend(agentId),
    avatar: getAgentAvatar(agentId),
  }))
}

function workflowStatusLabel(sessionId) {
  const run = workflowRows.value[sessionId]
  if (!run) return ''
  return t(`workflow.status.${runStatusKey(run.status)}`)
}

/**
 * 整体状态文字要不要显示：下面有节点子行时不重复写「运行中」（子行自己
 * 写了），只留轮次；没有子行时（待开始 / 暂停 / 已完成 / 失败 / 取消 / 中断）
 * 整体状态是唯一能说明这条运行怎么了的信息，照常显示。
 */
function workflowRowShowsStatus(sessionId) {
  return !activeWorkflowNodes.value[sessionId]?.length
}

/** 行上的状态/轮次信息有没有东西可显示（隐藏状态又没轮次时整个不渲染）。 */
function workflowRowMetaVisible(sessionId) {
  const run = workflowRows.value[sessionId]
  if (!run) return false
  return workflowRowShowsStatus(sessionId) || run.round > 0
}

/** 工作流运行行下面挂的「正在执行」节点：只认 running / waiting_input。
 *  按会话 id 预计算一次（模板 v-if 与 v-for 都读它，不每次渲染各 filter 一遍）。 */
const activeWorkflowNodes = computed(() => {
  const out = {}
  for (const [sessionId, run] of Object.entries(workflowRows.value)) {
    out[sessionId] = (run?.nodes || []).filter((n) => n.status === 'running' || n.status === 'waiting_input')
  }
  return out
})

/** 点工作流运行行下面的节点子行：切到那条运行会话并直接进这个节点的会话页。 */
function openWorkflowNodeFromList(session, node) {
  requestOpenWorkflowNode({
    sessionId: session.id,
    nodeId: node.nodeId,
    name: node.nodeName || node.nodeId,
    execId: node.id || '',
  })
  emit('select', session.id, session.backend)
}

const visibleRows = computed(() => {
  void runningSessionsVersion.value
  const out = []
  for (const top of sessions.value) {
    const members = membersByAnchor.value.get(top.id)
    const isAnchor = !!members && members.length > 0
    const wfState = workflowRowRunState(top.id)
    const running = props.runningSessionIds.has(top.id) || wfState.running
    out.push({
      session: top,
      depth: 0,
      childCount: isAnchor ? members.length : 0,
      isAnchor,
      running,
      blocked: blockedRow(top, wfState.waiting),
      status: rowStatus(top, props.runningSessionIds.has(top.id)),
    })
    if (!isAnchor || isForkCollapsed(top.id)) continue
    members.forEach((member, i) => {
      out.push({
        ...member,
        // The last member closes the tree rail (└─) instead of continuing it.
        // Explicit rather than CSS `:last-of-type`: the group's rows are
        // siblings of the rows around them, so the last member is not the last
        // child of its type.
        isLastInGroup: i === members.length - 1,
        running: props.runningSessionIds.has(member.session.id),
        blocked: blockedRow(member.session, false),
        status: rowStatus(member.session),
      })
    })
  }
  return out
})

/**
 * 工作流运行会话行的运行态，取自 run 本身（见 refreshWorkflowRows）。
 *
 * 运行会话这一行没有自己的回合——回合都记在它底下那些隐藏的节点会话上，
 * 所以 runningSessionIds 里永远没有它。列表行要靠 run 的状态自己给出：
 *   - running      → 扫光（正在推进）
 *   - waiting_input → 扫光位换成琥珀呼吸条（在等你回答，没在推进）
 * 其余（待开始 / 暂停 / 终态）一律按静止处理。
 */
function workflowRowRunState(sessionId) {
  const status = workflowRows.value[sessionId]?.status
  if (status === 'running') return { running: true, waiting: false }
  if (status === 'waiting_input') return { running: true, waiting: true }
  return { running: false, waiting: false }
}

/** 行底部那条「不推进」的琥珀条：等审批（普通会话）或等回答（工作流运行）。 */
function blockedRow(session, wfWaiting) {
  return !!session?.pendingCard || wfWaiting
}

/** Row modifiers, derived from the row plus the live running set. */
function rowClasses(row) {
  return {
    pinned: row.session.pinned,
    active: row.session.id === props.currentSessionId,
    running: row.running,
    'is-top': row.depth === 0,
    'is-fork-member': row.depth > 0,
    // Closes the tree rail on the last member of a fork group.
    'is-last-in-group': row.depth > 0 && row.isLastInGroup,
    // Heads a fork group. Shares its tint with the group header below it so the
    // two read as one block instead of "a session, then an unrelated section".
    'is-group-anchor': row.isAnchor,
    'session-row-active': visibleRows.value[listNav.activeIndex.value]?.session.id === row.session.id,
    'menu-open': contextMenu.visible && contextMenu.sessionId === row.session.id,
  }
}

/** Resolve a session by id across the whole list, group members included. */
function findSession(sessionId) {
  return sessionsById.value.get(sessionId)
}

async function loadSessions() {
  // Keep the existing list on screen during background refreshes — only show
  // the loading spinner when there is nothing to render yet. This prevents the
  // "clear then refill" flash when a WS-triggered reload fires.
  //
  // The whole list is fetched in one request (no pagination): a project has
  // few enough sessions that paging only added cursor bookkeeping, and it made
  // drag-reorder ambiguous (the client could not know about rows it had not
  // loaded). Omitting `limit` selects the backend's full-list path.
  loading.value = sessions.value.length === 0
  refreshing.value = true
  try {
    // Coalesced: this component is mounted twice (pinned sidebar + mobile
    // drawer), and both reload on the same signals, so without this the list is
    // fetched twice for identical data.
    const data = await coalescedJson(`/api/ai/sessions${buildTagQuery()}`)
    const fetched = data.sessions || []
    reconcileRunningSessions(fetched)
    // Group the server order into top-level rows + their groups. `sessions`
    // holds the top-level rows in server order; the members hang off the map.
    const grouping = buildSessionForkTree(fetched)
    sessions.value = grouping.topSessions
    membersByAnchor.value = grouping.membersByAnchor
    sessionsById.value = grouping.byId
    // A reload rebuilds the groups, so a member that is now the current session
    // (opened while the previous snapshot was on screen) needs its group open.
    expandGroupOf(props.currentSessionId)
    if (typeof data.totalCount === 'number') store.state.sessionCount = data.totalCount
  } catch (err) {
    appLog.e('SessionList', 'Failed to load sessions:', err)
    sessions.value = []
    membersByAnchor.value = new Map()
    sessionsById.value = new Map()
  } finally {
    loading.value = false
    refreshing.value = false
  }
}

/**
 * The tag filter query string, or '' when no filter is applied.
 *
 * Must start with '?' — the base URL (`/api/ai/sessions`) carries no query
 * string of its own, and a bare `&tag=…` gets glued onto the path, which the
 * router answers with 404 (the failed fetch then wipes the whole list).
 * Built via URLSearchParams so later params can be appended without repeating
 * the separator by hand.
 */
function buildTagQuery() {
  if (!activeTag.value) return ''
  return `?${new URLSearchParams({ tag: activeTag.value }).toString()}`
}

/**
 * Load the tags in use in the current project for the filter bar. Tags that no
 * session here uses are excluded server-side, so every chip yields a result.
 *
 * Also clears the applied filter when its tag is no longer in use (deleted, or
 * its last session dropped it) — otherwise the list stays constrained by a
 * condition whose chip no longer exists, which the user cannot clear. Callers
 * that may have already issued a request with the old tag must await this
 * before fetching (see the sessionListVersion watcher).
 */
async function loadFilterTags() {
  let tags
  try {
    // Coalesced: both SessionList instances (sidebar + drawer) load tags on
    // mount and on every sessionListVersion bump.
    const res = await coalescedJson('/api/ai/session/tags?inUse=1')
    tags = res.tags || []
  } catch (err) {
    // Keep the previous chips on failure. Treating an error as "no tags" would
    // both hide the bar and drop the user's filter, so a transient failure
    // would silently widen the list with no way back to the filter.
    appLog.e('SessionList', 'Failed to load project tags:', err)
    return
  }
  filterTags.value = tags
  if (activeTag.value && !tags.some(tg => tg.name === activeTag.value)) {
    activeTag.value = ''
  }
}

/** Apply/clear the tag filter from a chip click (single-select toggle). */
function toggleTagFilter(name) {
  activeTag.value = activeTag.value === name ? '' : name
  loadSessions()
}

function selectSession(sessionId, backend) {
  emit('select', sessionId, backend)
}

/**
 * Other-project row click. Emits the owning project path as a third argument so
 * App.vue can hot-switch projects before opening the session. The row's class is
 * deliberately `.pcard-row` (NOT `.session-item`): scrollActiveIntoView maps
 * useListNav's index onto `querySelectorAll('.session-item')`, and the nav count
 * only covers project rows — sharing the class would silently corrupt keyboard
 * navigation.
 */
function selectCrossSession(session, projectPath) {
  emit('select', session.id, session.backend, projectPath)
}

async function archiveSession(sessionId) {
  const isRunning = props.runningSessionIds.has(sessionId)
  const confirmMsg = isRunning ? t('session.confirmArchiveRunning') : t('session.confirmArchive')
  const confirmed = await dialog.confirm(confirmMsg, {
    confirmText: t('chat.actions.archiveSession'),
    extraText: t('chat.archive.destroyBtn'),
    extraPrimedText: t('chat.archive.destroyBtnPrimed'),
    onExtraAction: () => emit('destroy', sessionId),
  })
  if (confirmed) {
    const session = findSession(sessionId)
    emit('archive', sessionId, session?.backend)
  }
}

const contextMenu = reactive({ visible: false, x: 0, y: 0, sessionId: '', pinned: false })

/** Resolve a session by id, open the menu anchored at viewport coords. */
function openContextMenu(x, y, sessionId, pinned) {
  contextMenu.visible = true
  // Viewport (getBoundingClientRect) space → position:fixed CSS space: under
  // the app's CSS UI-zoom the raw clientX/clientY would be over-scaled and push
  // the menu past the right/bottom edge. toFixedCSS applies the inverse scale.
  contextMenu.x = toFixedCSS(x)
  contextMenu.y = toFixedCSS(y)
  contextMenu.sessionId = sessionId
  contextMenu.pinned = !!pinned
  nextTick(() => clampContextMenu())
}

/**
 * Open the session menu from the row's ⋮ button, anchored under its bottom-right
 * corner. This is the only menu entry point — see the template comment for why
 * there is no right-click / long-press binding.
 */
function showMenuFromButton(event, session) {
  const btn = event.currentTarget
  const rect = btn?.getBoundingClientRect?.()
  // Right-align the menu with the button and drop it just below.
  const x = rect ? rect.right : (event.clientX ?? 0)
  const y = rect ? rect.bottom : (event.clientY ?? 0)
  openContextMenu(x, y, session.id, session.pinned)
}

// ── Manual drag reordering (issue #492) ──
// SortableJS reorders `sessions` (the top-level rows) in place via v-model, so
// by the time `end` fires the array already holds the new order. We only
// persist it. A drag that ends where it started never reaches here as a
// meaningful change — oldIndex equals newIndex, and the server write is skipped.
//
// A group member is not a drag source: `draggable=".session-row.is-top"` admits
// only top-level rows, so dragging always moves a whole group (members are
// rendered from `membersByAnchor`, which follows the anchor's position).

/**
 * Force the pinned block back to the front of `sessions`.
 *
 * This is the frontend guarantee that a pinned row can never be pushed down —
 * it does NOT rely on Sortable's onMove, which is only advisory and is bypassed
 * whenever the drop lands on the list container rather than a row (the gap
 * above the first row resolves to the container, whose element carries no
 * `pinned` marker, so the live guard waves it through). Whatever order Sortable
 * left the array in, pinned rows are lifted back to the top in their existing
 * relative order, so the DOM can never show a plain row above a pinned one.
 *
 * Returns the same array instance when nothing needed moving, so the caller can
 * skip a redundant reactive write.
 */
function pinPinnedRowsToTop(list) {
  const pinnedCount = list.filter(s => s.pinned).length
  if (pinnedCount === 0 || pinnedCount === list.length) return list
  // Already partitioned? Then the drag stayed out of the pinned block.
  if (list.slice(0, pinnedCount).every(s => s.pinned)) return list
  const pinned = list.filter(s => s.pinned)
  const rest = list.filter(s => !s.pinned)
  return [...pinned, ...rest]
}

/**
 * Live guard: refuse a drop that would place the dragged row at an index inside
 * the pinned block, i.e. above a pinned row.
 *
 * Best-effort only — see pinPinnedRowsToTop for why the end-of-drag
 * re-partition is the actual guarantee. This one just keeps the row from
 * visibly jumping above the block and snapping back on release. It computes the
 * prospective index from the row Sortable would insert next to plus
 * `willInsertAfter`, rather than inspecting that row's class: the target can
 * also be the list container (the gap above the first row), which carries no
 * `pinned` marker and would otherwise be waved through.
 */
function onDragMove(evt) {
  const pinnedCount = sessions.value.filter(s => s.pinned).length
  if (pinnedCount === 0) return true
  const relatedId = evt.related?.dataset?.sessionId
  if (!relatedId) {
    // Container target: appending at the end is fine, inserting at the top is not.
    return evt.willInsertAfter === true
  }
  const idx = sessions.value.findIndex(s => s.id === relatedId)
  if (idx < 0) return true
  return idx + (evt.willInsertAfter ? 1 : 0) >= pinnedCount
}

async function onDragEnd(evt) {
  if (evt.oldIndex === evt.newIndex) return
  // Lift pinned rows back to the top before anything else: Sortable may have
  // inserted the dragged row above them (it only consults onMove when the drop
  // target is a row, so the container gap is unprotected).
  const ordered = pinPinnedRowsToTop(sessions.value)
  if (ordered !== sessions.value) sessions.value = ordered

  // Persist the order of every visible session, groups flattened in place.
  //
  // The server numbers `sort_order` per session, and a group's members must
  // keep travelling with their anchor. Posting only the top-level rows would
  // leave the members' sort_order untouched while their anchor moved, so the
  // next load would rebuild the group in a different spot — the drag would
  // appear to undo itself. Flattening the visible order (anchor, its members,
  // next anchor, ...) is exactly the sequence the DOM shows, so the group
  // reassembles around its anchor afterwards.
  //
  // A collapsed group's members are not rendered, so they are not in this
  // list; the server leaves them after the posted prefix in their previous
  // relative order (see service.ReorderSessions), which keeps them adjacent to
  // their anchor because they were already numbered there.
  const visibleUnpinned = visibleRows.value.filter(r => !r.session.pinned)
  visibleUnpinned.forEach((r, i) => { r.session.sortOrder = i })
  const ids = visibleUnpinned.map(r => r.session.id)
  try {
    await apiPut('/api/ai/sessions/reorder', { ids })
  } catch (err) {
    appLog.e('SessionList', 'Failed to persist session order:', err)
    toast.show(t('session.reorderFailed'), { icon: 'error', type: 'error' })
    // Roll back to the server's order rather than leaving the DOM diverged.
    loadSessions()
  }
}

function closeContextMenu() {
  contextMenu.visible = false
}

// Clamp menu position to stay within the viewport on all sides. Shared with the
// file manager and workflow list (utils/contextMenuClamp.ts) so a new menu
// cannot forget the clamping again.
function clampContextMenu() {
  const pos = clampMenuToViewport(contextMenu, visibleContextMenu())
  contextMenu.x = pos.x
  contextMenu.y = pos.y
}

async function togglePin(sessionId, currentPinned) {
  closeContextMenu()
  const newPinned = !currentPinned
  // Optimistic update
  const session = findSession(sessionId)
  if (session) session.pinned = newPinned
  try {
    await apiPatch(`/api/ai/session/update?session_id=${encodeURIComponent(sessionId)}`, { pinned: newPinned })
    // Refresh list to ensure correct sort order
    store.state.sessionListVersion++
  } catch (err) {
    // Rollback on failure
    if (session) session.pinned = currentPinned
    appLog.e('SessionList', 'Failed to toggle pin:', err)
  }
}

async function renameSessionFromMenu(sessionId) {
  closeContextMenu()
  const session = findSession(sessionId)
  if (!session) return
  const current = session.title || ''
  const newTitle = await dialog.prompt(
    t('chat.sessionRename.prompt'),
    {
      title: t('chat.sessionRename.title'),
      value: current,
      placeholder: t('chat.sessionRename.placeholder'),
      confirmText: t('common.confirm'),
      cancelText: t('common.cancel'),
      ...buildRenameGenerateOptions(sessionId),
    }
  )
  if (newTitle === null || newTitle.trim() === '' || newTitle.trim() === current) return
  // Shared commit path: it also syncs the OPEN session's header title when the
  // row being renamed is the one on screen. Patching here directly left the
  // header stale until the session was reopened.
  const ok = await renameSessionById(sessionId, newTitle)
  if (!ok) return
  // The list keeps its own optimistic copy so the row updates without waiting
  // for the reload the version bump triggers.
  session.title = newTitle.trim()
}

// Archive goes through archiveSession so the confirmation dialog is preserved.
// The standalone archive button used to be the only confirmed entry point;
// removing it in favour of this menu would otherwise drop the confirmation
// entirely (the menu's sibling "remove" item still confirms, so this keeps the
// two destructive actions consistent).
function archiveFromMenu(sessionId) {
  closeContextMenu()
  return archiveSession(sessionId)
}

async function destroyFromMenu(sessionId) {
  closeContextMenu()
  const session = findSession(sessionId)
  if (!session) return
  const title = session.title || t('session.unnamed')
  const isRunning = props.runningSessionIds.has(sessionId)
  const confirmed = await dialog.confirm(
    t(isRunning ? 'session.confirmDestroyRunning' : 'session.confirmDestroy', { title }),
    { confirmText: t('chat.actions.destroySession'), title: t('chat.actions.destroySession'), dangerous: true }
  )
  if (confirmed) emit('destroy', sessionId)
}

// Tag dialog state. `initialTags` seeds the checkboxes from the already-loaded
// list so the dialog paints instantly; the PATCH on save is authoritative.
const tagDialog = reactive({ open: false, sessionId: '', initialTags: [] })

function openTagDialogFromMenu(sessionId) {
  closeContextMenu()
  const session = findSession(sessionId)
  if (!session) return
  tagDialog.sessionId = sessionId
  tagDialog.initialTags = (session.tags || []).map(tag => tag.name)
  tagDialog.open = true
}

// Move-to-project dialog (issue #685). Both a single conversation and a whole
// group can move; task executions cannot, so the menu entry is hidden for
// anything else rather than opening a dialog that can only fail.
const moveDialog = reactive({ open: false, sessionId: '', currentPath: '' })

const canMoveFromMenu = computed(() => {
  const s = findSession(contextMenu.sessionId)
  const type = s?.sessionType || 'chat'
  return type === 'chat' || type === 'group' || type === 'workflow'
})

// 工作流运行会话不支持分享：它的时间线是跨会话聚合出来的，分享快照只读一条
// 会话的消息，导出的内容会缺节点产出。其余菜单项（置顶 / 重命名 / 标签 /
// 移动项目 / 归档 / 删除）对运行会话都成立，跟普通会话一样给。
const canShareFromMenu = computed(() => {
  const s = findSession(contextMenu.sessionId)
  return (s?.sessionType || 'chat') !== 'workflow'
})

function openMoveDialogFromMenu(sessionId) {
  closeContextMenu()
  const session = findSession(sessionId)
  if (!session) return
  moveDialog.sessionId = sessionId
  // The row already carries its project path; the dialog uses it to leave the
  // current project out of the target list.
  moveDialog.currentPath = session.projectPath || store.state.projectRoot || ''
  moveDialog.open = true
}

// The conversation now belongs to another project, so it must vanish from this
// project's list. Bumping sessionListVersion re-runs the list load, which is
// the same path every other mutation uses.
//
// The OPEN conversation is the exception: moving it also switches projects
// (every request from here carries the project cookie, so leaving it open in
// the OLD project would 403 on the next message), and that switch reloads the
// list itself — with the NEW project's cookie. Bumping here as well would start
// a second, older-cookie load that can resolve after the fresh one and put the
// moved row back; the row is gone either way once the switch lands, so the
// refresh is left to the switch.
function handleSessionMoved(targetPath) {
  const movedId = moveDialog.sessionId
  toast.show(t('sessionMove.success', { name: baseName(targetPath) }), {
    icon: 'folder',
    type: 'success',
    duration: 2000,
  })
  if (movedId && movedId === props.currentSessionId) {
    emit('select', movedId, undefined, targetPath)
    return
  }
  store.state.sessionListVersion++
}

// Conversation share dialog. Only the session id is needed: the dialog loads
// the message list and the existing share state itself.
const shareDialog = reactive({ open: false, sessionId: '' })

function openShareDialogFromMenu(sessionId) {
  closeContextMenu()
  if (!shareAllowed.value) { notifyFeatureDisabled(); return }
  shareDialog.sessionId = sessionId
  shareDialog.open = true
}
function addSessionLocally(session) {
  if (!session) return
  if (sessions.value.some(s => s.id === session.id)) return
  sessions.value = [session, ...sessions.value]
}

/** Debounced full reload so bursty WS events (running→completed etc.) coalesce. */
function scheduleReload() {
  if (reloadDebounce) clearTimeout(reloadDebounce)
  reloadDebounce = setTimeout(() => {
    reloadDebounce = null
    loadSessions()
  }, 400)
}

function reload() {
  if (reloadDebounce) clearTimeout(reloadDebounce)
  reloadDebounce = null
  loadSessions()
}

// Keyboard navigation indexes visibleRows, whose order is exactly the rendered
// DOM order: each top-level row, then its group members when the group is
// expanded. A collapsed group contributes only its anchor row, and the group
// headers carry no `.session-item`, so neither is reachable by arrow keys.
const listNav = useListNav({
  getCount: () => visibleRows.value.length,
  onConfirm: (idx) => {
    const row = visibleRows.value[idx]
    if (row) selectSession(row.session.id, row.session.backend)
  },
  scrollSelector: '.session-item',
  scrollContainer: () => listRef.value,
})
// Keyboard navigation covers the project rows only. The other-project strip is
// deliberately outside useListNav (click/tap only) — its rows are not part of
// the project's order, and mixing them in would make arrow keys jump between
// projects mid-list.
// In tab mode the project rows stay mounted (v-show) while the other pane is
// on screen, so `isActive` alone would let arrow keys walk a list the user
// cannot see.
useListKeys({
  isOpen: () => props.isActive && (!tabsMode.value || props.activeTab === 'project'),
  nav: listNav,
})

watch(visibleRows, () => listNav.reset())

// Workflow progress chips: refresh whenever the session list is (re)built, so a
// run's status and step count travel with the row instead of needing a timer.
// The list's own lifecycle (WS running/completed, periodic reload) is the only
// signal we need; a run cannot advance while its session is not being refreshed.
watch(
  () => sessions.value.map((s) => s.id + ':' + s.sessionType).join(','),
  () => {
    if (workflowRefreshTimer) clearTimeout(workflowRefreshTimer)
    workflowRefreshTimer = setTimeout(() => {
      workflowRefreshTimer = null
      void refreshWorkflowRows()
    }, 300)
  },
  { immediate: true },
)

// 运行推进不会改变会话列表的 id/type，但会改变这一行的进度与状态（运行面板在
// 每次状态跃迁时 bump 这个版本号）。只看 id/type 会让行永远停在「Running 0/2」，
// 哪怕状态条已经是 Completed。这里按同一个防抖再拉一次进度。
watch(
  () => store.state.sessionListVersion,
  () => {
    if (workflowRefreshTimer) clearTimeout(workflowRefreshTimer)
    workflowRefreshTimer = setTimeout(() => {
      workflowRefreshTimer = null
      void refreshWorkflowRows()
    }, 300)
  },
)

// Reset the project-scoped state whenever the current project changes: the
// session we just opened belongs to the (new) current project, and a tag filter
// or a share badge carried across the switch would describe the old one.
watch(() => store.state.projectRoot, () => {
  // Tags are per-project: a filter carried across a project switch would hide
  // the new project's sessions behind a tag it may not even have.
  activeTag.value = ''
  loadFilterTags()
  // Shares are project-scoped: the previous project's badges must go.
  void refreshSessionShares()
})

// Bring the active session into view after a cross-project jump. The row may
// not be loaded yet (pagination), so retry once after a reload settles.
watch(() => props.currentSessionId, async (id) => {
  if (!id) return
  // A group member can be hidden behind a collapsed anchor; expand first so the
  // scroll below has a row to find.
  expandGroupOf(id)
  await nextTick()
  if (scrollActiveRowIntoView()) return
  await nextTick()
  scrollActiveRowIntoView()
})

/** Scroll the row carrying .session-item.active into view. */
function scrollActiveRowIntoView() {
  const rows = listRef.value?.querySelectorAll('.session-row') || []
  for (const row of rows) {
    if (row.querySelector('.session-item.active')) {
      if (typeof row.scrollIntoView === 'function') row.scrollIntoView({ behavior: 'auto', block: 'nearest' })
      return true
    }
  }
  return false
}

// Real-time sync: reload when the global session list version bumps. This fires
// after create/archive/destroy/read/completion — including cases that don't emit
// a WS session_update event (e.g. mark-as-read, archive). Combined with the WS
// subscription below, the drawer/sidebar list stays fresh without manual refresh.
//
// Tag edits and archive/destroy also change which tags are still in use, so the
// chip set is refreshed FIRST and awaited. Order matters: if that refresh clears
// the applied filter (its tag was deleted, or its last session dropped it), the
// reload must observe the cleared value — reloading first would send the dead
// tag and leave the list showing nothing behind a filter bar that has already
// disappeared, with no chip left to clear it.
watch(() => store.state.sessionListVersion, async () => {
  await loadFilterTags()
  reload()
})

/**
 * Seed the shared-session set so row badges are correct without the user
 * having to open the shared-conversations drawer first. One list request;
 * failures are silent because a missing badge must never block the list.
 */
async function refreshSessionShares() {
  // With 分享 off there are no live links to badge: skip the request and make
  // sure nothing cached from before the switch survives on the rows.
  if (!shareAllowed.value) {
    resetSessionShareState()
    return
  }
  try {
    const resp = await fetch('/api/share/session/list')
    if (!resp.ok) return
    const data = await resp.json()
    setSharedSessionIds((data.shares || []).map((s) => s.sessionId))
  } catch (err) {
    appLog.w('SessionList', 'refresh session shares failed:', err)
  }
}

// Flipping 分享 off in settings must clear the badges already on screen, not
// only stop seeding new ones.
watch(shareAllowed, (enabled, wasEnabled) => {
  if (!enabled) resetSessionShareState()
  // Re-seed only on a real off → on transition: the config landing at startup
  // also flips this computed, and that must not add a second list request.
  else if (wasEnabled === false) void refreshSessionShares()
})

defineExpose({ loadSessions, addSessionLocally, reload })

/**
 * 应用页用指针驱动的一次拖拽（沙箱 iframe 里的 HTML5 拖拽投递不到父页面，
 * 见 HostAppFrame 的说明）。这里判定"指针是不是落在某一行上"。
 *
 * 与聊天列共用同一条事件：两边各判各的落点，谁命中谁处理，互不干扰。
 */
const ITEM_POINTER_DRAG_EVENT = 'clawbench-item-pointer-drag'

/** 页面坐标落在哪一行上？返回该行的 session id，没有就是空串。 */
function sessionRowAt(x, y) {
  if (typeof document === 'undefined') return ''
  const el = document.elementFromPoint(x, y)
  const row = el && el.closest('.session-row')
  return (row && row.dataset.sessionId) || ''
}

function onItemPointerDrag(ev) {
  const detail = ev.detail
  if (!detail) return
  const x = detail.x
  const y = detail.y
  if (detail.phase === 'move') {
    quoteDropSessionId.value = typeof x === 'number' && typeof y === 'number' ? sessionRowAt(x, y) : ''
    return
  }
  quoteDropSessionId.value = ''
  if (detail.phase !== 'end' || !detail.item) return
  if (typeof x !== 'number' || typeof y !== 'number') return
  const sessionId = sessionRowAt(x, y)
  if (!sessionId) return
  // 一条条目就是一条附件，整体交过去（与 HTML5 那条路同一个投递函数）。
  deliverDraggedAttachments([detail.item], sessionId)
}

onMounted(() => {
  window.addEventListener(ITEM_POINTER_DRAG_EVENT, onItemPointerDrag)
  loadSessions()
  loadFilterTags()
  // Seed the share badges for this project in one request.
  void refreshSessionShares()
  // The session opened before this list mounted (cold start, or a notification
  // deep link) may be a group member whose anchor was never expanded — there is
  // no currentSessionId *change* to observe, so expand once here too.
  expandGroupOf(props.currentSessionId)

  // Real-time: keep the list in sync with session lifecycle events (running,
  // completed, cancelled, permission, title updates). Debounced so a stream
  // of events (e.g. running→completed) triggers one refresh.
  const { onEvent } = useGlobalEvents()
  removeEventHandler = onEvent((event, data) => {
    if (event === 'session_update') scheduleReload()
    // 工作流运行/节点状态变了（后端广播的轻量提示）：只重拉那条会话对应的运行。
    // 载荷带 run_id / session_id（internal/plugin/workflow/notify.go），别对当前
    // 列表里每条工作流会话都发一次请求。
    if (event === 'workflow_run_update') {
      const sessionId = data && typeof data === 'object' ? data.session_id : undefined
      scheduleWorkflowRefresh(typeof sessionId === 'string' ? sessionId : undefined)
    }
  })
  // WS 断线期间漏掉的事件靠重连补一次（事件不落库、不重放）。
  window.addEventListener('clawbench-reconnect', onWorkflowReconnect)
})
onUnmounted(() => {
  if (workflowRefreshTimer) clearTimeout(workflowRefreshTimer)
  window.removeEventListener('clawbench-reconnect', onWorkflowReconnect)
  window.removeEventListener(ITEM_POINTER_DRAG_EVENT, onItemPointerDrag)
  removeEventHandler?.()
  removeEventHandler = null
  if (reloadDebounce) { clearTimeout(reloadDebounce); reloadDebounce = null }
  contextMenu.visible = false
})
</script>

<style scoped>
/* Root is a flex column: tag filter bar (fixed) + list area (fills the rest).
   The tab bar that used to live at the bottom of the host is gone — the other
   projects' sessions are now a strip inside the list area, always on screen. */
.session-list {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}

/* The list area: the scrollable project pane (its rows and the other-project
   cards share that one scroll) plus, when open, the read-only browse view. */
.session-list-body {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}

.session-list-pane {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

/* Tab mode only. The cards ARE the whole pane, so the first card's top border
   lands exactly on the pane's top edge — on top of the header's own divider —
   and reads as "the card has no top". The smallest step token is enough to
   pull the two lines apart; anything more just looks like a stray gap.
   Strip mode needs none of this: there the cards follow the project's rows,
   whose spacing already separates them. */
.session-list-pane--cross {
  padding-top: var(--space-1);
}

.session-rows {
  display: flex;
  flex-direction: column;
}

/* Drag feedback (SortableJS classes). `.sortable-ghost` is the placeholder left
   in the list at the drop position; `.sortable-chosen` is the row being held;
   `.sortable-drag` is the floating element under the pointer. The drag starts
   from the row's ⋮ button, so the grabbed cursor lives on the button. */
.session-row.sortable-ghost {
  opacity: 0.4;
  background-color: color-mix(in srgb, var(--accent-color, #0066cc) 8%, transparent);
}

.session-row.sortable-chosen .session-more-btn {
  cursor: grabbing;
}

.session-row.sortable-drag {
  opacity: 0.9;
  box-shadow: 0 calc(6 * var(--dp)) calc(18 * var(--dp)) rgba(0, 0, 0, 0.28);
  border-radius: var(--radius-sm, 6px);
}

/* ── Fork groups (issue #477) ──
   A derived-session group is its ANCHOR ROW plus the indented members under it.
   There is no separate group header: the anchor row carries the collapse control
   inline (see .session-fork-toggle), so the group is one row in both states —
   expanded it is a row followed by its members, collapsed it is just the row.
   An earlier version rendered a standalone header under the anchor, which made
   the pair read as "a session, then an unrelated section".

   Members are indented and joined to the anchor by a tree rail: a vertical line
   with a horizontal arm to each member, the last one closing it (`├─` / `└─`).
   See .session-row.is-fork-member for why it is drawn with backgrounds rather
   than borders. The indent zone is also tinted one step deeper.

   The indent lives on the row rather than .session-item so the running band and
   the selection tint — both painted on the row — are indented with it instead
   of bleeding back to the pane edge. */
.session-row.is-group-anchor {
  background-color: color-mix(in srgb, var(--text-primary) 4%, transparent);
}

/* The collapse control, inlined on the anchor row's third line.
   Reset from the browser's default button look so it sits in the row's text
   flow, but keep it a real button: it is focusable and reachable by keyboard.
   Accent-coloured so it reads as an affordance rather than more metadata. */
.session-fork-toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  align-self: flex-start;
  margin-top: 1px;
  padding: 0;
  font: inherit;
  font-size: var(--font-size-xs);
  color: var(--accent-color, #0066cc);
  background: none;
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
}
.session-fork-toggle:hover {
  text-decoration: underline;
}
.session-fork-toggle:focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: calc(2 * var(--dp));
}
/* Rotates to point right when collapsed, matching the chevron convention the
   cross-project headers use. */
.session-fork-toggle .fork-toggle-chevron {
  transition: transform var(--duration-slow) ease;
  flex-shrink: 0;
}
.session-fork-toggle.collapsed .fork-toggle-chevron {
  transform: rotate(-90deg);
}

/* Members span the FULL row width: the indent is `padding-left`, NOT
   `margin-left`. A margin sits outside the background box, so the indent zone
   was left unpainted and showed the pane's own background as a bright stripe
   down the left of every member row — and it made the members narrower than
   their anchor row.

   ── Tree rail (M1) ──
   Members are joined to their anchor by a tree: a vertical rail down the left,
   with a horizontal arm reaching each member (`├─`), and the last one closing
   the rail (`└─`). That arm on EVERY member is what makes it a tree rather than
   an elbow — an earlier version drew only the final corner, so the middle
   members were indented rows beside a stray vertical with nothing pointing at
   them.

   Drawn with ::before + background layers, NOT with a border. Two reasons:
     - A border always spans the full row height, so the last member's rail could
       not stop at its centre to turn; the corner then had to draw a second
       vertical alongside, producing two parallel lines.
     - ::after is taken by the pinned wedge (.session-row.pinned::after).
   Two background layers paint the rail (1px at x=0 of the box) and the arm (1px
   across the middle), so they meet exactly at the rail with no offset.

   The arm spans the full indent so it reaches the content; `padding-left` then
   starts the content just past the arm's tip. */
.session-row.is-fork-member {
  --tree-line: color-mix(in srgb, var(--text-primary) 22%, transparent);
  padding-left: calc(var(--space-6) + var(--space-4));
  /* `background-image` (not the shorthand) so background-color — set by the
     `active` / `session-row-active` / `menu-open` rules at the same specificity
     — is left alone. */
  background-image: linear-gradient(
    to right,
    color-mix(in srgb, var(--text-primary) 5%, transparent) 0 var(--space-6),
    color-mix(in srgb, var(--text-primary) 2%, transparent) var(--space-6) 100%
  );
}

/* The rail + arm. `left` is the arm's reach: it starts at the rail and stops
   where the content begins, so the corner lines up with the text. */
.session-row.is-fork-member::before {
  content: '';
  position: absolute;
  left: var(--space-6);
  top: 0;
  bottom: 0;
  width: var(--space-4);
  pointer-events: none;
  /* Layer 1: the arm, 1px tall at the row's vertical centre.
     Layer 2: the rail, 1px wide along the box's left edge, full height. */
  background-image: linear-gradient(var(--tree-line), var(--tree-line)),
    linear-gradient(var(--tree-line), var(--tree-line));
  background-size: 100% 1px, 1px 100%;
  background-position: 0 50%, 0 0;
  background-repeat: no-repeat;
}

/* Last member: the rail stops at the row's centre so the arm reads as └─
   rather than continuing past it. */
.session-row.is-fork-member.is-last-in-group::before {
  background-size: 100% 1px, 1px 50%;
}

/* Generation chip on a group member's title line ("Gen 2" / "第 2 代"). */
.session-fork-gen {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  line-height: calc(16 * var(--dp));
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  color: var(--text-muted, #999);
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
  white-space: nowrap;
}

.session-empty {
  min-height: 40vh;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

/* First-load placeholder: rows line up with the real .session-row geometry
   (44px min height) instead of a centred spinner in an empty pane. */
/* `.session-item` is inset 12dp on the left (and the trailing cell 8dp on the
   right). The primitive's own 8dp row padding is REPLACED by that number, not
   added to it: the wrapper used to carry 12dp on top of the row's 8dp, which
   put the placeholder 8dp further right than the real titles. */
.session-list-skeleton {
  --panel-skeleton-inset: calc(12 * var(--dp));
  padding: var(--space-2) 0;
}

.session-item {
  position: relative;
  display: flex;
  align-items: center;
  flex: 1;
  min-width: 0;
  min-height: calc(44 * var(--dp));
  /* The right inset is 8px, not the 12px the other three sides use: the status
     slot adds its own 8px `margin-left`, and the slot is the last thing before
     the trailing ⋮ cell. Measured on the live 1440px layout, 12px here put the
     slot's left edge exactly on the title's ellipsis boundary (0px gap) while
     leaving 10px unused on the ⋮ side — the dot read as crammed against the
     text for no reason. 8px + 8px balances the two gaps at ~11px each. */
  padding: var(--space-5) var(--space-4) var(--space-5) var(--space-6);
  cursor: pointer;
}

.session-row.session-row-active {
  background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
  border-radius: 0;
}

/* Selected-row tint. Declared on the row (not on .session-item) so it fills the
   trailing button cell as well — when it lived on .session-item the cell kept
   showing the row's own background (green for a running session) and the
   selection looked cut short. Painted as a background-image rather than a
   background-color so a running row's green fill still shows through beneath
   the translucent tint instead of being replaced.

   There is deliberately NO accent bar on the left edge. Selection is already
   carried four times over by this rule alone (the 10% fill, the 35% outline,
   the inset glow) plus the accent-coloured title — a 4px left bar was a fifth
   signal saying the same thing. It also cost more than it looked: a `border`
   displaces the content box, so it needed two matching `calc()` compensations
   (`padding-left` on `.session-item.active` for the text, and a `left` override
   on the fork-member tree rail) just to keep the row from shifting. Do not
   reintroduce a left border here — it brings that alignment coupling back. */
.session-row.active {
  background-image: linear-gradient(
    color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent),
    color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent)
  );
  border-right: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 35%, transparent);
  border-top: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 35%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 35%, transparent);
  box-shadow: inset 0 0 calc(8 * var(--dp)) color-mix(in srgb, var(--accent-color, #0066cc) 15%, transparent);
}

/* ── Running row: the bottom-edge COMET ──
   This replaced a two-layer design (a 14px masked glow spanning the row plus an
   80% band swept through it). Those two effects fought each other — the tall
   glow softened the band into a smear and made "running" read as ambient
   lighting instead of progress. There is now ONE layer on this edge: a flat 3px
   track with a 38% comet travelling across it.

   Do not reintroduce a second layer here (a base glow, a second band, a mask
   that bleeds upward). If the signal needs more presence, change the comet or
   the track — adding a layer is what made the old version read as two effects
   stacked on top of each other.

   No full-row fill either: an earlier design tinted the whole row, and on dark
   themes the accent sits far above the row background, so any usable alpha
   washed the row milky. Confining the signal to a 3px edge removes that
   trade-off — it carries real colour without touching the row's background. */
.session-row.running {
  overflow: hidden;
}

/* The track sits on the row's bottom edge. Shared by the local rows and the
   cross-project rows (same class). The chat input button uses its own
   `sweep-light` keyframes instead — it is a chip, not a full-width row, so the
   two are deliberately not the same animation. */
.session-running-line {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: calc(3 * var(--dp));
  overflow: hidden;
  pointer-events: none;
  z-index: 1;
}

/* The static track: a flat, faintly lit bar spanning the full row width. It is
   NOT a glow — it has no mask, no falloff and no height beyond the 3px edge. It
   exists so the edge stays legible between comet passes instead of blinking off
   and on. */
.session-running-line::before {
  content: '';
  position: absolute;
  inset: 0;
  background: var(--running-track);
}

/* Blocked on an approval: the session is still running, but nothing is
   progressing, so the comet stops travelling. This is the one state where the
   row must NOT look busy — see rowStatus(). The amber matches the pending dot
   in the status slot, so the two halves of the same message agree.

   The comet element becomes the full-width bar itself and breathes in place
   (recoloured to solid amber below), while the track turns to the amber
   under-bar. It is the same two layers as a running row, just behaving
   differently — so the edge is still ONE effect, not a second one appearing. */
.session-running-line.is-blocked::before {
  background: var(--pending-track);
}

.session-running-line.is-blocked .session-running-band {
  left: 0;
  width: 100%;
  background: var(--pending-comet);
  filter: none;
  transform: none;
  animation: session-comet-hold 1.7s ease-in-out infinite;
}

@keyframes session-comet-hold {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

/* The travelling comet. A real element (not `::after`) because its travel is
   driven by v-running-sweep through the Web Animations API, which can only
   target a real node.

   38% of the track wide — a long transparent lead-in, a translucent body and an
   opaque head at the leading (right) edge, so the travel reads as directed
   motion rather than a blob drifting past. */
.session-running-band {
  display: block;
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  width: 38%;
  background: linear-gradient(
    90deg,
    transparent,
    var(--running-comet) 72%,
    var(--running-head)
  );
  /* A short halo around the head. This is part of the comet (it travels with
     it), not a separate edge glow — the distinction matters, because a
     stationary glow underneath is what the old design had and it read as a
     second effect. */
  filter: drop-shadow(0 0 calc(4 * var(--dp)) var(--running-comet));
  /* The travel itself is driven by v-running-sweep (Web Animations API), NOT a
     CSS animation. A CSS animation starts when its element first matches the
     rule, so each row would run at its own phase and lose that phase whenever
     Vue's TransitionGroup reorders rows (which restarts the animation). The
     directive pins every comet to the shared document timeline instead, so all
     running sessions sweep in step. This base transform parks the comet off the
     left edge, where the directive's first keyframe also holds it.

     The travel is expressed as a % of the comet's OWN width (transform), not as
     a % of the track (`left`), so the compositor can drive it without a layout
     pass per frame. -105.26% puts the comet's left edge at -40% of the track and
     268.42% carries it to +102% — i.e. the same start and end points the design
     specifies, just measured from the comet instead of the track. */
  transform: translateX(-105.26%);
}

/* Hover must still work on a running row — there is no fill to preserve now,
   so the plain hover rule below covers it. */

@media (hover: hover) {
  .session-row:hover {
    background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
  }
  .session-row.active.running:hover {
    background-color: color-mix(in srgb, var(--text-primary) 8%, transparent);
  }
}

/* The row whose context menu is open keeps the hover tint it just lost.
   Opening the menu paints a full-viewport .ctx-overlay, which swallows :hover
   (measured: the row stops matching :hover while the menu is up), so without
   this the row goes plain at exactly the moment the user needs to see which row
   the menu targets — it read as worse than not right-clicking at all.
   Same 6% as :hover so the tint does not jump brighter on right-click; a
   stronger value would also blur the distinction from .active, which means
   "this is the open conversation", not "this is the row under the menu".
   Deliberately OUTSIDE the (hover: hover) block: touch has no hover to lose,
   and the ⋮ button opens this same menu there, so for touch this is the only
   cue. */
.session-row.menu-open {
  background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
}

.session-item-info {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  flex: 1;
}

.session-item-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1;
  min-width: 0;
}

.session-item-meta {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  flex-wrap: nowrap;
  overflow: hidden;
}


.session-item-title {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  font-weight: var(--font-weight-medium);
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── Tag row: the bottom line of each session entry ──
   Accent comes from --tag-accent-{light,dark}, set inline per tag by
   tagAccentStyle() (same palette as tool calls). --tag-accent resolves the
   theme-appropriate one; color-mix tints background/border from it.

   Wraps onto extra lines rather than the old nowrap + overflow:hidden, which
   silently clipped every tag past the row's width — invisible AND unclickable.
   The row is auto-height inside a scrolling list, so growing is safe; no cap is
   needed here because a session carries only its own handful of tags.

   The extra top margin is what separates the tag row from the meta line above.
   The parent's uniform gap is var(--space-1) (2px), which reads correctly
   between the title and the meta line because both are text with line-height
   half-leading padding them out — but the chips are bordered boxes with no such
   leading, so the same 2px put them visibly flush against the meta line and
   they read as a continuation of it rather than their own row. Adding
   var(--space-2) brings the visual gap to roughly the title→meta one, so all
   three lines share a rhythm. Whitespace alone: a divider here would double up
   with the row separator ~10px below it, and since tags are optional the list
   would alternate between one and two rules per row. */
.session-item-tags {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  flex-wrap: wrap;
  margin-top: var(--space-2);
}

.session-tag {
  --tag-accent: var(--tag-accent-light);
  /* shrink allowed so a very long name ellipsises on its own line instead of
     forcing the row wider than the pane */
  flex-shrink: 1;
  min-width: 0;
  max-width: 100%;
  padding: 0 var(--space-3);
  border-radius: calc(999 * var(--dp));
  font-size: var(--font-size-xs);
  line-height: calc(16 * var(--dp));
  color: var(--tag-accent);
  background: color-mix(in srgb, var(--tag-accent) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--tag-accent) 30%, transparent);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

:root[data-theme-base="dark"] .session-tag {
  --tag-accent: var(--tag-accent-dark);
}

.session-item.active .session-item-title {
  color: var(--accent-color, #0066cc);
}

/* ── Status slot: the row's right-hand signal ──
   Replaces `.session-item-badge`, which painted ONE blue dot for both "unread"
   and "pendingCard" — so "there is a reply" and "it is blocked waiting for
   your approval" were literally the same pixels. The two states are now
   separated by SHAPE and MOTION: pending is a shield glyph (approval/permission
   UI is unified on the shield — see icons.ts, the notification chip and the
   chat chips), unread stays a plain dot.

   Shape carries the distinction on its own, which matters because hue alone is
   not enough: a theme's accent and its orange may sit close together, and a
   colour-vision-deficient reader gets nothing from hue at all. The pulse stays
   as a second channel.

   See rowStatus() for why only one is ever shown, and why a RUNNING row shows
   nothing here at all (the bottom-edge comet already carries that message).

   A running row therefore renders no element, so the slot costs it no width.
   Sized at 14px so it stays visible without the row's meta line growing. It is
   a flex child rather than absolutely positioned (the old badge was
   `position:absolute` at top-right): a flex slot cannot collide with the pinned
   wedge in the row's top-right corner, and it gives the title a real boundary
   to ellipsise against.

   `margin-left` is the title↔slot gap. Without it the slot's left edge lands
   exactly on the title's ellipsis boundary (measured 0px on the live 1440px
   layout) — the slot was flush against the text while 10px sat unused on the
   other side of it. See the padding-right on .session-item for the other half
   of that move. */
.delegate-glyph { flex: none; color: var(--text-secondary); }
.session-item-agent.delegate-group {
  min-width: 0;
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.session-status {
  flex-shrink: 0;
  width: calc(14 * var(--dp));
  height: calc(14 * var(--dp));
  margin-left: var(--space-4);
  box-sizing: border-box;
}

/* Pending — the shield glyph, pulsing in place. currentColor lets the token
   drive the stroke, so the glyph tracks the theme exactly like the dot did. */
.session-status.is-pending {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--status-dot-pending);
  animation: session-status-pulse 1.6s ease-in-out infinite;
}

/* Unread — a plain dot, no animation. It is the quietest of the two, which is
   what keeps a list with many unread rows calm.

   The dot is 8px inside the 14px slot, NOT a 14px disc: a full-slot disc
   carries far more visual weight than the pending shield and the two would read
   as unrelated indicators.

   Drawn as a radial-gradient rather than a nested element so the slot keeps its
   14px footprint: shrinking the element itself would let the title run 6px
   further right on unread rows than on pending ones, which shows up as a
   ragged right edge when scanning the list. */
.session-status.is-unread {
  border-radius: 50%;
  background: radial-gradient(circle, var(--status-dot) 4px, transparent 4px);
}

@keyframes session-status-pulse {
  0%, 100% { transform: scale(1); opacity: 1; }
  50% { transform: scale(1.18); opacity: 0.45; }
}

/* ── Deliberately NO `prefers-reduced-motion` opt-out here ──────────────────
   This slot is an intentional exception to the project rule that animations
   should respect the preference (design guide). Do not "fix" it by adding the
   media query back without reading this.

   Motion is not decoration here — it is a second channel on top of shape, and
   freezing collapses part of the signal:

     "pending" (shield glyph, pulsing) and "unread" (still dot) already differ
     in SHAPE, which is the primary channel. The pulse is a second channel: it
     draws the eye to the row that is blocked on you. Freeze it and the shape
     still separates the two states — but the "act now" emphasis is lost, and a
     theme's accent and its orange are free to be the same value (3 of the 36
     themes), so hue alone would not carry the difference for a reader with a
     colour-vision deficiency on those themes.

   An earlier version did freeze them, on the reasoning that the states are
   duplicated in the row's title and aria-label; that reasoning is wrong,
   because the whole point of this slot is to be readable at a glance, without
   reading anything. A frozen slot is a slot that says less.

   This also matches the rest of the app, which is the consistency the user
   asked for: every other loading indicator (RefreshButton, the bottom-edge
   comet) is driven by the Web Animations API, and WAAPI does not consult the
   preference at all. Those indicators keep spinning under reduced motion, so
   opting out only here made this the single indicator that behaved
   differently — a bug report of "why does only this one stop?". */

/* The sweep's keyframes now live in v-running-sweep (directives/runningSweep.ts)
   rather than here: it drives them through the Web Animations API so every
   running session's band shares one phase (see the directive header for why a
   CSS animation could not do that). The geometry — -100% to 125% of the band's
   own width, `linear` so it flows instead of stuttering into each end — is
   unchanged; it just lives where it can be phase-locked. */

.session-row {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  position: relative;
  cursor: pointer;
  /* Row separator lives here (not on .session-item / .session-more-btn) so it
     spans the full row width. Drawn on the two cells it stopped short of the
     trailing button cell, leaving a gap. */
  border-top: 1px solid var(--border-color, #dee2e6);
}

/* 主行（会话格 + ⋮）横排；工作流节点子行另起一层挂在它下面。 */
.session-row-main {
  display: flex;
  align-items: stretch;
  min-width: 0;
}

/* 工作流运行行下面的「正在执行的节点」子行（只在有节点在跑 / 等你回答时出现）。
   作为 .session-row 的第二层挂在行内，不新增排序项——拖拽索引仍与
   visibleRows 一一对应。 */
.session-wf-nodes {
  display: flex;
  flex-direction: column;
  gap: 2px;
  /* 缩进写在 padding 里（不是 margin）：外框要正好贴着行宽。 */
  padding: 0 var(--space-4) var(--space-3) calc(var(--space-5) + var(--space-6) + var(--space-4));
  border-left: 2px solid var(--border-color, #dee2e6);
  box-sizing: border-box;
}

.session-wf-child {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-width: 0;
  padding: var(--space-1) var(--space-2);
  border: none;
  background: transparent;
  font: inherit;
  text-align: left;
  cursor: pointer;
  border-radius: var(--radius-xs);
}

@media (hover: hover) {
  .session-wf-child:hover {
    background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
  }
}

.session-wf-child-avatar {
  flex: none;
  display: inline-flex;
  align-items: center;
}

.session-wf-child-name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary, #1a1a1a);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.session-wf-child-status {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
}

.session-wf-child.is-running .session-wf-child-status,
.session-wf-child.is-waiting .session-wf-child-status {
  color: var(--color-warning, #e08a00);
}

/* 子行的状态指示器用全局环形（.li-spinner，见 css/components.css）：运行中 =
   转动的环，等你回答 = 停住的琥珀整环。 */
.session-wf-child-ring {
  --li-size: calc(12 * var(--dp));
  --li-color: var(--color-warning, #e08a00);
}

.session-wf-child-ring.is-waiting {
  animation: none;
  border-color: var(--color-warning, #e08a00);
}

/* Quote drag hovering this row: it is a drop target that will park the card in
   THIS session's draft. Drawn with an inset shadow rather than a border or an
   outline so the row's box does not change size mid-drag (which would make the
   rows under the pointer shift while the user is aiming). */
.session-row.is-quote-drop {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  box-shadow: inset 0 0 0 1px var(--accent-color, #0066cc);
}

/* Trailing action cell: opens the session menu (pin/rename/tags/archive/
   remove). It replaced the standalone archive button, which was the only
   confirmed entry point for archiving.
   Kept visually flush with the row's right edge (as it was originally) with
   just a small 6px inset — enough that the tap target no longer merges into the
   panel border on mobile, without the icon drifting away from the edge it has
   always sat on. */
.session-more-btn {
  flex-shrink: 0;
  width: calc(34 * var(--dp));
  margin-right: var(--space-3);
  border: none;
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base), color var(--duration-base);
}

@media (hover: hover) {
  .session-more-btn:hover {
    color: var(--accent-color, #0066cc);
  }
}

.session-more-btn:active {
  color: var(--accent-color, #0066cc);
}

.session-item-time {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.session-item-agent {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-medium);
  flex-shrink: 0;
  background: var(--bg-tertiary, #e9ecef);
  color: var(--text-secondary, #495057);
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Group rows: a group glyph + stacked member previews. Deliberately NOT the
   agent chip's pill background — the stack's own 2px rings already read as a
   cluster, and a pill behind them would double the visual weight. */
.session-item-group {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  color: var(--text-muted, #999);
}

/* The group's chat mode ("host mode" / "free mode") as an INDEPENDENT tag with
   its own glyph (crown / @), trailing the member stack. It carries a faint pill
   background so it reads as metadata about the group rather than a suffix of the
   stack; the muted tint keeps it subordinate to the title and the model chip. */
.session-item-group-mode {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(100, 100, 100, 0.08);
  color: var(--text-muted, #999);
  white-space: nowrap;
}


/* Run status line: dot + text, coloured by the run's state. Kept on its own
   line under the time so a long "4/5 步 · 第 2 轮 · 1 步跳过" never squeezes the
   title or the agent chips. */
.session-item-workflow-meta {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
  flex-shrink: 0;
}

.session-item-workflow-meta[data-tone='running'],
.session-item-workflow-meta[data-tone='waiting'] {
  color: var(--color-warning, #e08a00);
}

.session-item-workflow-meta[data-tone='ok'] {
  color: var(--color-success, #2f9e44);
}

.session-item-workflow-meta[data-tone='bad'] {
  color: var(--color-danger, #d33);
}

.session-wf-dot {
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: currentColor;
}

/* 状态与轮次同时显示时两者之间的分隔点。 */
.session-wf-meta-sep {
  margin: 0 2px;
}

.session-item-model {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-medium);
  flex-shrink: 1;
  background: rgba(100, 100, 100, 0.08);
  color: var(--text-muted, #999);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── Pinned marker ──
   Pinned sessions are no longer split into their own section; the only marker
   is a wedge in the row's top-right corner.

   Drawn as a clip-path triangle rather than the old border trick: a border
   triangle can only be one flat colour, while a real box supports the gradient
   + drop shadow that give the wedge its depth. The clip shape is exactly the
   triangle the border version produced — vertices at top-left, top-right and
   bottom-right.

   The gradient runs 225deg, i.e. from the outer tip (top-right) toward the
   hypotenuse, so the facet reads as lit from outside and darkening into the
   crease; the drop shadow lifts it off the row. Both shades are mixed from the
   theme accent, so the whole thing follows the user's colour. The shadow is
   offset inward (down-left) because the pane clips overflow at the right edge.
   `.session-row` is already position:relative, so the wedge anchors to it. */
.session-row.pinned::after {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  width: calc(12 * var(--dp));
  height: calc(12 * var(--dp));
  background: linear-gradient(
    225deg,
    color-mix(in srgb, var(--accent-color, #0066cc) 60%, #fff) 0%,
    var(--accent-color, #0066cc) 55%,
    color-mix(in srgb, var(--accent-color, #0066cc) 78%, #000) 100%
  );
  clip-path: polygon(0 0, 100% 0, 100% 100%);
  filter: drop-shadow(-1px 1px calc(1.5 * var(--dp)) rgba(0, 0, 0, 0.35));
  pointer-events: none;
  z-index: 1;
}

/* The unread badge lives at the top-right of `.session-item`, which ends where
   the trailing button cell begins — so it already sits clear of the wedge in
   the row's own top-right corner and needs no offset. */

/* The context menu itself uses the shared .context-menu / .context-menu-item
   styles from css/components.css (same as the file manager). */

</style>
