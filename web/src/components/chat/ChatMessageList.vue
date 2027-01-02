<template>
  <div class="chat-messages-wrapper">
  <!-- Lazy load feedback — floating overlay pinned to top of the message area,
       outside the scroll container so it never scrolls with the message flow. -->
  <div class="chat-load-area">
    <Transition name="load-hint-fade">
      <div v-if="loadingMore" class="chat-load-more">
        <LoadingIndicator size="sm" inline />
        <span>{{ t('chat.messageList.loadingMore') }}</span>
      </div>
      <div v-else-if="showMoreHint" class="chat-load-hint" @click="emit('load-more')">
        <ChevronUp :size="14" />
        <span>{{ t('chat.messageList.moreOlderMessages', { count: remainingCount }) }}</span>
      </div>
      <div v-else-if="showAllLoaded" class="chat-load-done">
        <span>{{ t('chat.messageList.allMessagesLoaded') }}</span>
      </div>
    </Transition>
  </div>

  <div class="chat-messages" id="aiChatMessages" ref="messagesRef" @click="handleChatClick" @mousedown="onContainerMouseDown" @touchstart.passive="onScrollAndTableTouchStart" @touchend="onScrollTouchEnd" @touchcancel="onScrollTouchEnd" @wheel.passive="onWheelScroll" @scroll="handleScroll">
    <div
      class="chat-messages-list"
      :class="{ 'is-empty': messages.length === 0 && !props.switching }"
      :style="{ '--chat-font-scale': localConfig.chatFontScale }"
      :key="listKey"
    >
      <!-- Session switching in progress: the old messages were cleared but the
           new session's history is still loading — show simulated message
           bubbles in place of the empty state instead of a full-area overlay
           mask or a lone spinner. -->
      <ChatSkeleton
        v-if="props.switching && messages.length === 0"
        class="chat-switching-indicator"
      />
      <template v-else-if="messages.length === 0">
        <EmptyState
          v-if="agents && agents.length === 0"
          :icon="Bot"
          :title="t('chat.messageList.noAgentsTitle')"
          :desc="t('chat.messageList.noAgentsDesc')"
        >
          <template #action>
            <button class="fbtn fbtn--lg fbtn-primary" @click="openWelcome">
              <Settings :size="16" />
              <span>{{ t('chat.messageList.noAgentsAction') }}</span>
            </button>
          </template>
        </EmptyState>

        <!-- Group empty state. The card leads with the mode's glyph and name,
             then explains how that mode works — the two modes route completely
             differently (a host decides who speaks; free mode relays via
             @-mentions) and that difference is invisible from the roster alone.
             The group name and member list are already in the header, so they
             are not repeated here. -->
        <EmptyState v-else-if="isGroupSession" :icon="groupModeIcon" :title="groupModeTitle">
          <template #desc>
            <div class="group-welcome">
              <span class="group-welcome-hint">{{ groupModeDesc }}</span>
              <!-- A host group may legitimately have the host as its only member
                   (the backend allows it; only FREE groups require two). It routes
                   exactly like a single chat, so the user who built one needs to
                   know why nobody else is answering — and that the fix is adding a
                   member, not that the group is broken. -->
              <span v-if="isSoloGroup" class="group-welcome-solo">
                {{ hasOnlyDisabledPeers ? t('chat.messageList.groupSoloDisabledHint') : t('chat.messageList.groupSoloMemberHint') }}
              </span>
              <ul class="group-welcome-tips">
                <li v-for="(tip, i) in groupModeTips" :key="i">{{ tip }}</li>
              </ul>
            </div>
          </template>
        </EmptyState>

        <template v-else-if="currentAgent && !isGroupSession">
          <!-- An app may replace the default card with its own page for this
               agent. The card is also the fallback: AppWelcomeHost renders its
               slot until the module is ready, and keeps it when the module is
               missing or broken. -->
          <AppWelcomeHost
            v-if="agentWelcome"
            :welcome="agentWelcome"
            :agent="{ id: currentAgent.id, name: currentAgent.name, description: currentAgent.specialty || '' }"
            @open-app="emit('open-app', $event)"
          >
            <AgentWelcomeCard :agent="currentAgent" @open-agent-config="emit('open-agent-config', $event)" />
          </AppWelcomeHost>
          <AgentWelcomeCard
            v-else
            :agent="currentAgent"
            @open-agent-config="emit('open-agent-config', $event)"
          />
        </template>

        <EmptyState
          v-else
          :icon="Bot"
          :title="t('chat.messageList.startConversationAI')"
          :desc="t('chat.messageList.startConversationAIDesc')"
        />
      </template>

    <!-- Key strategy: ONE stable key per message row (`messageRowKey`) for its
         whole life — minted against the object of a transient bubble and
         aliased to the DB id it adopts, so an id change never replaces the DOM
         node. See utils/chatRowIdentity.ts. -->
    <!-- Anchor for questions asked before the session had any message
         (anchorMessageId 0): there is no message to sit after, so it leads the
         list. -->
    <button
      v-if="(btwAnchors?.['0']?.length || 0) > 0"
      class="btw-anchor btw-anchor-top"
      :class="{ 'btw-anchor--pending': anchorKeyPending(btwAnchors, '0') }"
      :title="anchorKeyPending(btwAnchors, '0') ? t('chat.btw.answering') : t('chat.btw.anchorTitle')"
      :aria-label="anchorKeyPending(btwAnchors, '0') ? t('chat.btw.answering') : t('chat.btw.anchorTitle')"
      :aria-busy="anchorKeyPending(btwAnchors, '0')"
      @click="$emit('open-btw', '0')"
    >
      <!-- The question icon stays put while pending — it is what the pill says
           it is. The wait is carried by a ring appended at the pill's tail (plus
           title/aria, which do not affect layout). -->
      <MessageCircleQuestion :size="14" />
      <span class="btw-anchor-label">{{ t('chat.btw.anchorLabel') }}</span>
      <span v-if="btwAnchors['0'].length > 1" class="btw-anchor-count">{{ btwAnchors['0'].length }}</span>
      <LoadingIndicator v-if="anchorKeyPending(btwAnchors, '0')" size="sm" inline class="btw-anchor-spinner" />
    </button>

    <template v-for="(msg, i) in messages" :key="messageRowKey(msg)">
      <ChatMessageItem
        :msg="msg"
        :index="i"
        :expandedTools="expandedTools"
        :blockTasks="blockTasks"
        :agents="agents"
        :staticBlockCache="staticBlockCache"
        :active="active"
        :isLastMessage="i === messages.length - 1"
        :forkingMessageId="forkingMessageId"
        :resolveSpeaker="resolveSpeaker"
        :resolveSpeakerByName="resolveSpeakerByName"
        :sessionSpeaker="sessionSpeaker"
        :hostMemberId="hostMemberId"
        :isGroupSession="isGroupSession"
        :hideSessionActions="hideSessionActions"
        :readOnly="readOnly"
        :allowLocalActions="allowLocalActions"
        :allowQuote="allowQuote"
        :allowFork="allowFork"
        :userNickname="userNickname"
        @toggle-tool="$emit('toggle-tool', $event)"
        @show-tool-detail="$emit('show-tool-detail', $event)"
        @show-metadata="$emit('show-metadata', $event)"
        @file-tag-click="$emit('file-tag-click', $event)"
        @quote-message="(msg, el) => $emit('quote-message', msg, el)"
        @task-card-click="$emit('task-card-click', $event)"
        @open-app="$emit('open-app', $event)"
        @open-session="$emit('open-session', $event)"
        @send-message="(text, cardKey) => $emit('send-message', text, cardKey)"
        @render-flush="emit('render-flush')"
        @resume-session="$emit('resume-session', $event)"
        @reset-session="$emit('reset-session', $event)"
        @fork-from-message="$emit('fork-from-message', $event)"
        @rewind-from-message="$emit('rewind-from-message', $event)"
        @open-agent-config="$emit('open-agent-config', $event)"
      />
      <!-- /btw anchor: marks where the user asked a side question. Sits AFTER
           its message so it reads as "here I asked something". One anchor per
           position even when several questions were asked there; the count says
           how many, and the drawer lists them all. -->
      <button
        v-if="anchorCountFor(msg) > 0"
        class="btw-anchor"
        :class="{ 'btw-anchor--pending': anchorPendingFor(msg) }"
        :title="anchorPendingFor(msg) ? t('chat.btw.answering') : t('chat.btw.anchorTitle')"
        :aria-label="anchorPendingFor(msg) ? t('chat.btw.answering') : t('chat.btw.anchorTitle')"
        :aria-busy="anchorPendingFor(msg)"
        @click="$emit('open-btw', anchorKeyFor(msg))"
      >
        <!-- Same resting markup as the settled state: the question icon stays
             visible, the spinner is appended at the pill's tail. -->
        <MessageCircleQuestion :size="14" />
        <span class="btw-anchor-label">{{ t('chat.btw.anchorLabel') }}</span>
        <span v-if="anchorCountFor(msg) > 1" class="btw-anchor-count">{{ anchorCountFor(msg) }}</span>
        <LoadingIndicator v-if="anchorPendingFor(msg)" size="sm" inline class="btw-anchor-spinner" />
      </button>
    </template>
    </div>
  </div>

  <!-- Bottom dock — the streaming pill and the direction FABs share ONE row.
       The pill sits in the centre grid column, so it never shifts sideways when
       the FABs appear; the FABs hang off its right edge (see .dock-row). -->
  <div class="chat-bottom-dock">
    <!-- has-pill lives HERE, on the row: the grid placement rules read it to
         decide whether the FABs sit beside the pill (col 3) or alone, centred
         (col 2). It was once bound on .chat-bottom-dock instead and the row
         never saw it — the FABs stacked under the pill. -->
    <div class="dock-row" :class="{ 'has-pill': pillInLayout }">
      <!-- "Still writing below" pill: persistent for the whole turn, unlike the
           FABs (which fade 3s after the last scroll). -->
      <Transition name="stream-pill" @after-leave="onPillLeft">
        <button
          v-if="showStreamPill"
          class="stream-pill"
          :aria-label="streamPillLabel"
          @click="onStreamPillClick"
        >
          <span class="stream-pill-eq" aria-hidden="true"><i></i><i></i><i></i></span>
          <span class="stream-pill-label">{{ streamPillLabel }}</span>
          <span class="stream-pill-chev" aria-hidden="true"><ChevronsDown :size="13" /></span>
        </button>
      </Transition>

      <Transition name="scroll-fab">
        <div v-if="(scrolledUp || scrolledDown) && !textSelecting" ref="scrollFabRef" class="scroll-fab-group">
          <Transition name="scroll-fab-swap" mode="out-in">
            <div v-if="scrolledUp" key="up" class="scroll-fab-dir">
              <button class="scroll-fab-round" @click="scrollToTop" :title="t('chat.messageList.scrollToTop')">
                <ChevronsUp :size="18" />
              </button>
              <button class="scroll-fab-round" @click="scrollToPreviousMessage" :title="t('chat.messageList.scrollToPrev')">
                <ArrowUp :size="18" />
              </button>
            </div>
            <div v-else key="down" class="scroll-fab-dir">
              <!-- While the pill is up it IS the "back to bottom" button; a
                   second control for the same action would just make the reader
                   choose between two identical buttons. -->
              <button v-if="!showStreamPill" class="scroll-fab-round" @click="scrollToBottomSmooth" :title="t('chat.messageList.scrollToBottom')">
                <ChevronsDown :size="18" />
              </button>
              <button class="scroll-fab-round" @click="scrollToNextMessage" :title="t('chat.messageList.scrollToNext')">
                <ArrowDown :size="18" />
              </button>
            </div>
          </Transition>
        </div>
      </Transition>
    </div>
  </div>

  <!-- Conversation index drawer -->
  <UserMsgIndexDrawer
    :open="userMsgIndexDrawer.effectiveOpen.value"
    :messages="userMsgIndexList"
    :active-id="nearestIndexMsgId"
    :loading="loadingIndex"
    :jumping="loadingTarget"
    :has-btw="hasBtwAnchor"
    :resolve-speaker="resolveIndexSpeaker"
    @close="closeUserMsgIndex"
    @select="jumpToUserMessage"
  />

  <!-- Table row expand modal -->
  <TableRowModal
    :data="tableRowModal"
    @close="closeTableRowModal"
    @prev="tableRowPrev"
    @next="tableRowNext"
  />

  <!-- Code link preview for chat messages -->
  <CodeLinkPreview
    v-if="codeLinkPreview.enabled.value"
    :preview="codeLinkPreview"
  />

  </div>
</template>

<script setup>
import { ref, nextTick, inject, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronUp, ChevronsUp, ArrowUp, ChevronsDown, ArrowDown, Bot, Settings, MessageCircleQuestion, Crown, AtSign } from 'lucide-vue-next'
import { localConfig } from '@/composables/useSettingsConfig'
import ChatMessageItem from './ChatMessageItem.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import ChatSkeleton from './ChatSkeleton.vue'
import AgentWelcomeCard from './AgentWelcomeCard.vue'
import AppWelcomeHost from './AppWelcomeHost.vue'
import UserMsgIndexDrawer from './UserMsgIndexDrawer.vue'
import { GROUP_USER_TARGET_NAME } from '@/utils/groupRouting.ts'
import { listNeedsRebuild } from '@/utils/chatListIdentity.ts'
import { messageRowKey, clearAdoptedRowKeys } from '@/utils/chatRowIdentity.ts'
import { jankMark } from '@/utils/jankMonitor.ts'
import TableRowModal from '@/components/common/TableRowModal.vue'
import CodeLinkPreview from '@/components/file/CodeLinkPreview.vue'
import { useCodeLinkPreview, handleVerifiedFilePathClick } from '@/composables/useCodeLinkPreview.ts'
import { handleCommitAnnotationClick } from '@/composables/useCommitDetailPopover.ts'
import { useChatMessageInteractions } from '@/composables/useChatMessageInteractions.ts'
import { useFilePathAnnotation } from '@/composables/useFilePathAnnotation.ts'
import { useLocalhostUrlClickHandler } from '@/composables/useLocalhostAnnotation.ts'
import { useDialog } from '@/composables/useDialog'
import { useUserMsgIndex } from '@/composables/useUserMsgIndex.ts'
import { anchorCount, anchorPending, anchorKeyPending, messageAnchorKey } from '@/utils/btwAnchors.ts'
import { store } from '@/stores/app.ts'
import { computeRemainingCount } from '@/utils/messageListUtils.ts'
import { railReadingIndex } from '@/utils/railReadingPosition.ts'
import { StreamFrameScheduler } from '@/utils/streamFrameScheduler'
import { isUserScrolling, shouldPin, isUserAwayFromBottom, shouldLoadOlderHistory, shouldShowStreamPill, SCROLL_STOP_MS, NEAR_BOTTOM_PX, RESUME_FOLLOW_PX, STREAM_PILL_FAREWELL_MS } from '@/utils/scrollState'
import { saveChatScrollPosition, clearChatScrollPosition, getChatScrollPosition, hasChatScrollPosition } from '@/utils/chatScrollMemory'
import { runningSessions } from '@/composables/useSessionIdentity'
import { onAppPause } from '@/composables/useAppForeground'
import { flashElement } from '@/utils/domFlash'
import { useHostApps } from '@/composables/useHostApps'
import { resolveAgentWelcome } from '@/utils/appWelcome'

const { t } = useI18n()

function openWelcome() {
  window.dispatchEvent(new CustomEvent('clawbench-show-welcome'))
}

const props = defineProps({
  messages: Array,
  expandedTools: Object,
  blockTasks: Object,
  agents: Array,
  currentAgent: Object,
  currentSessionId: String,
  hasMore: Boolean,
  loadingMore: Boolean,
  /** True while a session switch is in flight (old messages cleared, new history loading). */
  switching: { type: Boolean, default: false },
  /** Parent's authoritative "a turn is running" state (from the history
   *  response's `running`, NOT replayPending). Used when deciding whether an
   *  armed scroll restore may run: a session that is streaming must land at the
   *  bottom even if the session-list cache had not caught up when switchSession
   *  armed the restore (issue #870). */
  generating: { type: Boolean, default: false },
  totalMessages: { type: Number, default: 0 },
  staticBlockCache: Object,
  active: { type: Boolean, default: true },
  /** /btw records for this session, keyed by anchor message id. Each value is
   *  the list of questions asked after that message. Built by the parent from
   *  the /btw list endpoint; absent means no anchors to draw. */
  btwAnchors: { type: Object, default: () => ({}) },
  /** Message id whose fork button is mid-flight (spinner instead of the icon).
   *  Null when no fork is running. */
  forkingMessageId: { type: [Number, String], default: null },
  /** Group-chat: resolves a speaker member row id to { name, backend }. */
  resolveSpeaker: { type: Function, default: null },
  /** Group-chat: resolves a member display name (routing target) to
   *  { name, backend, avatar } for @-mention chips. */
  resolveSpeakerByName: { type: Function, default: null },
  /** Group-chat: the host member row id (for the host bubble style). */
  hostMemberId: { type: String, default: '' },
  /** Group-chat session: the single-agent welcome card and the per-message
   *  fork/rewind actions are suppressed (see ChatMessageItem). */
  isGroupSession: { type: Boolean, default: false },
  /** Workflow run session: hides the per-message fork/rewind/quote actions and
   *  the warning cards' reset / continue buttons. A run session is an
   *  aggregation of node sessions — branching or truncating it would break the
   *  run's node bookkeeping. */
  hideSessionActions: { type: Boolean, default: false },
  /** 只读壳（归档会话 / 定时任务执行）：消息气泡不带引用/分叉/回退/朗读，
   *  只留复制与查看详情（见 ChatMessageItem 的 allowLocalActions）。 */
  readOnly: { type: Boolean, default: false },
  /** 只读时仍保留「复制 / 查看详情」这类不需要会话的动作。 */
  allowLocalActions: { type: Boolean, default: false },
  /** 工作流节点视图：引用消息放行（回退仍按 hideSessionActions 隐藏）。 */
  allowQuote: { type: Boolean, default: false },
  /** 工作流节点视图：分叉单独放行（回退仍隐藏）。 */
  allowFork: { type: Boolean, default: false },
  /** Group-chat roster (active members, host flagged). Drives the empty-state
   *  avatar stack; empty for non-group sessions. */
  groupMembers: { type: Array, default: () => [] },
  /** Group mode ("host" | "free"). Selects which set of empty-state instructions
   *  to show: the two modes route completely differently, so a single hint would
   *  describe one mode and mislead in the other. */
  groupMode: { type: String, default: 'host' },
  /** The configured user nickname (user.nickname); forwarded to
   *  ChatMessageItem so @-chips render the human target correctly. Defaults to
   *  the built-in reserved name so the item's own default is never overridden
   *  with an empty string. */
  userNickname: { type: String, default: GROUP_USER_TARGET_NAME },
})

const emit = defineEmits(['toggle-tool', 'show-tool-detail', 'show-metadata', 'file-tag-click', 'quote-message', 'file-open', 'load-more', 'task-card-click', 'open-app', 'open-session', 'send-message', 'render-flush', 'resume-session', 'fork-from-message', 'rewind-from-message', 'reset-session', 'open-btw', 'open-agent-config'])

const messagesRef = ref(null)

// A custom empty state is declared by the app that owns the agent. The app list
// is shared and usually already loaded; fetch it on demand when the user opens
// an app agent first (for example from a deep link).
const hostApps = useHostApps()
const agentWelcome = computed(() => resolveAgentWelcome(props.currentAgent, hostApps.apps.value))
watch(
  // The key is the pair, not just the app: switching from app agent A to a
  // non-app agent and back to A must still get a chance to load the list if the
  // first attempt failed.
  () => `${props.currentAgent?.sourceApp || ''}|${props.currentAgent?.sourceKey || ''}`,
  () => {
    const appId = props.currentAgent?.sourceApp
    if (appId && !hostApps.loaded.value && !hostApps.loading.value) void hostApps.reload()
  },
  { immediate: true },
)

/** Stable accessor for consumers that only need the scroll container element
 *  (the message rail measures its gutter and forwards leftover wheel delta).
 *  A method reference rather than an inline arrow so a parent re-render cannot
 *  look like a prop change. */
function getMessagesEl() {
  return messagesRef.value
}

/**
 * The scrollbar's layout cost, mirrored onto `--chat-scrollbar-lane`.
 *
 * WHY MEASURE: the message column and the composer island must share both side
 * edges, but a classic scrollbar takes its width out of THIS element's layout
 * box, so the column's content box ends up one bar-width short on the end side
 * and the whole column drifts half of that off centre. The width cannot be
 * written in CSS — it is 0 wherever scrollbars overlay the content (macOS/iOS
 * default, most Android WebViews, headless Chromium), 10 for a classic bar, 4
 * on a coarse pointer — and WebKit's `scrollbar-gutter: stable` only reserves
 * it once the content actually overflows, so a short thread there reports a
 * lane of 0 while a long one reports 10. Measuring `offsetWidth - clientWidth`
 * is the one value that is correct on every engine and platform, and it is
 * exactly the amount the box lost.
 *
 * `scrollbar-gutter: stable` (in the stylesheet) keeps the lane from appearing
 * and disappearing as a thread grows, so this only has to run when the scroller
 * or its content resizes — not on every message.
 */
function syncScrollbarLane() {
  const el = messagesRef.value
  if (!el) return
  const lane = el.offsetWidth - el.clientWidth
  if (lane < 0) return
  el.style.setProperty('--chat-scrollbar-lane', `${lane}px`)
}

let scrollbarLaneObserver = null

function observeScrollbarLane() {
  scrollbarLaneObserver?.disconnect()
  scrollbarLaneObserver = null
  const el = messagesRef.value
  if (!el) return
  syncScrollbarLane()
  if (typeof ResizeObserver === 'undefined') return
  // Both axes matter: the lane depends on whether a bar is present, which can
  // flip on a width change (content re-wraps) as well as a height change.
  scrollbarLaneObserver = new ResizeObserver(() => syncScrollbarLane())
  scrollbarLaneObserver.observe(el)
}
const { openFilePath, readLineTargetFromEl } = useFilePathAnnotation()
const dialog = useDialog()
const { handleLocalhostUrlClick } = useLocalhostUrlClickHandler()
const codeLinkPreview = useCodeLinkPreview({ containerRef: messagesRef, source: 'chat' })

// Speaking group members shaped for AvatarStack (the host leads the stack).
// Disabled members are excluded — they are still in the group, but disabled.
const groupStackMembers = computed(() =>
  (props.groupMembers || [])
    .filter((m) => !m.disabled)
    .map((m) => ({ id: m.id, agentId: m.agentId, name: m.name, backend: m.backend, avatar: m.avatar, isHost: m.isHost })),
)

/**
 * A group with exactly ONE speaking member.
 *
 * Only host mode can be created this way (free mode requires two members
 * server-side), and it behaves like a single chat — nothing routes to a second
 * participant because there is none. The empty state says so instead of
 * leaving the user wondering why the group is silent.
 *
 * Derived from `groupStackMembers` rather than `props.groupMembers` so it uses
 * the SAME "speaking member" definition the avatar stack above renders: a disabled
 * member is not a participant right now, and counting them would hide the hint
 * from the group that most needs it.
 */
const isSoloGroup = computed(() => props.isGroupSession && groupStackMembers.value.length === 1)

/**
 * True when the only speaking member is the host BUT other member rows exist and
 * are all disabled. The hint then must not tell the user to "add members" — the
 * roster already has them; the actual fix is to enable (adding another instance
 * would just create a duplicate). Counted from the raw roster so it can see the
 * disabled rows the stack above filters out.
 */
const hasOnlyDisabledPeers = computed(() => {
  const all = props.groupMembers || []
  return props.isGroupSession && all.some(m => m.disabled) && all.every(m => m.isHost || m.disabled)
})

// Group empty-state copy, selected by mode. The two modes route completely
// differently — a host decides who speaks, free mode relays via @-mentions — so
// one shared hint would describe one mode and mislead in the other. The chip
// icon mirrors the session list's mode chip (Crown for host, AtSign for the
// free-mode relay) so the two surfaces read as the same vocabulary.
const groupModeIcon = computed(() => (props.groupMode === 'free' ? AtSign : Crown))
const groupModeTitle = computed(() =>
  props.groupMode === 'free' ? t('chat.messageList.groupModeFreeTitle') : t('chat.messageList.groupModeHostTitle'),
)
const groupModeDesc = computed(() =>
  props.groupMode === 'free' ? t('chat.messageList.groupModeFreeDesc') : t('chat.messageList.groupModeHostDesc'),
)
const groupModeTips = computed(() =>
  props.groupMode === 'free'
    ? [
        t('chat.messageList.groupModeFreeTip1'),
        t('chat.messageList.groupModeFreeTip2'),
        t('chat.messageList.groupModeFreeTip3'),
      ]
    : [
        t('chat.messageList.groupModeHostTip1'),
        t('chat.messageList.groupModeHostTip2'),
        t('chat.messageList.groupModeHostTip3'),
      ],
)

/** Number of /btw questions asked after this message (0 = no anchor). */
function anchorCountFor(msg) {
  return anchorCount(props.btwAnchors, msg)
}

/**
 * The /btw anchor key for a message — the id its records are grouped under.
 * Empty for a message with no settled numeric id (nothing can be anchored to
 * it). Delegates to the util so the rule has one definition.
 */
function anchorKeyFor(msg) {
  return messageAnchorKey(msg)
}

/** Whether any question anchored to this message is still being answered. */
function anchorPendingFor(msg) {
  return anchorPending(props.btwAnchors, msg)
}

// How many older messages are not yet loaded
const remainingCount = computed(() => {
  return computeRemainingCount(props.hasMore, props.totalMessages, props.messages.length)
})

/**
 * DOM reconciliation key for the message list container.
 *
 * The container is rebuilt from scratch only when a row was REPLACED
 * (loadHistory / rebuildFromDb drops a transient bubble, or a row's stable key
 * vanishes). That rebuild exists for a real defect: without it, Vue's keyed
 * patch can leave a stale DOM node behind in some WebView/compositor states,
 * rendering a duplicate bubble that survives a refresh.
 *
 * It deliberately does NOT change on an append, on a reorder, or when a bubble
 * adopts its DB id. An earlier version keyed on the message count and the last
 * id, so every new message rebuilt the whole list — 1–1.5s of blocked main
 * thread on Android landing exactly when the AI reply finished. Now rows are
 * compared by their stable keys (`messageRowKey`), so an append keeps every
 * previous row at its index and Vue patches incrementally.
 *
 * - First segment: session id (switches force a full rebuild).
 * - Second segment: a counter bumped by listNeedsRebuild on a shrink or a row
 *   replacement — never on an append, never on a reorder, never on a bubble
 *   adopting its DB id.
 *
 * The rows are compared by their stable row keys (`messageRowKey`), not by
 * `msg.id`: an optimistic `pending-xxx` bubble adopting its numeric DB id
 * keeps its key, so the row is patched in place. Keying on the id made the
 * key change on every send, and the rebuild that followed is what the user saw
 * as a flicker plus a scroll jump (the view was pinned against a list whose
 * height had not settled yet). Streaming text updates never reach here at all
 * (same array, same keys).
 */
const listRebuildSeq = ref(0)
let prevRowKeys = []

watch(
  () => (props.messages || []).map((m) => messageRowKey(m)),
  (rowKeys) => {
    if (listNeedsRebuild(prevRowKeys, rowKeys)) {
      listRebuildSeq.value++
      // Recorded so a stall that lands in the rebuild names it, instead of
      // looking like an unexplained freeze right after a session switch.
      jankMark('listRebuild', `msgs=${rowKeys.length}`)
    }
    prevRowKeys = rowKeys
  },
  { immediate: true },
)

const listKey = computed(() => `${props.currentSessionId || 'no-session'}|${listRebuildSeq.value}`)

// Re-observe the content-growth target when listKey rebuilds the DOM
// (.chat-messages-list is recreated). The watcher fires pre-flush; the new
// element exists after the next tick.
watch(listKey, () => {
  nextTick(() => observeContentGrowth())
})

// "More older messages" transient hint: whenever older messages remain, the
// pill briefly appears then auto-hides. `immediate: true` announces remaining
// history on first render (session opened with more to load) without keeping
// it resident; subsequent loads re-arm it via remainingCount change.
const showMoreHint = ref(false)
let moreHintTimer = null

watch(() => props.hasMore && remainingCount.value > 0, (hasRemaining) => {
  clearTimeout(moreHintTimer)
  if (hasRemaining) {
    showMoreHint.value = true
    moreHintTimer = setTimeout(() => { showMoreHint.value = false }, 2500)
  } else {
    // All history loaded — hide immediately so the "all loaded" hint can show.
    showMoreHint.value = false
  }
}, { immediate: true })

// "All loaded" brief hint: shown for 2s after a user-initiated load-more completes with no more.
// Only triggers when loadingMore was recently true (i.e. user explicitly loaded more),
// not when hasMore changes during initial session load.
const showAllLoaded = ref(false)
let allLoadedTimer = null
let hadRecentLoadMore = false

watch(() => props.loadingMore, (loading) => {
  if (loading) hadRecentLoadMore = true
})

watch(() => props.hasMore, (hasMore, prevHasMore) => {
  if (!hasMore && prevHasMore && props.messages.length > 0 && hadRecentLoadMore) {
    showAllLoaded.value = true
    clearTimeout(allLoadedTimer)
    allLoadedTimer = setTimeout(() => { showAllLoaded.value = false }, 2000)
  }
  // Reset when hasMore becomes false (session fully loaded or switched)
  if (!hasMore) hadRecentLoadMore = false
})

// Note: isAtBottom reset on session switch is handled by the currentSessionId watcher below.

// Clear user message index on session switch — handled by useUserMsgIndex

// Inject bottomSheetRef from parent for closing
const chatUI = inject('chatUI', {})
const hotSwitchProject = inject('hotSwitchProject', null)

// 容器级纯客户端交互（复制/换行按钮、表格行展开、双击复制）。与分享页共用同一
// 份实现——分享页没有文件查看器，故不传 onOpenFile；这里把文件打开链路接回去。
const {
  tableRowModal, closeTableRowModal, tableRowPrev, tableRowNext,
  handleBlockHeaderClick, handleTableRowClick, handleDblClick,
  onContainerMouseDown: recordTableDragStart, onContainerTouchStart: recordTableTouchStart, textSelecting,
} = useChatMessageInteractions({
  onOpenFile: async (href, lineStart, lineEnd, lineRanges) => {
    const ok = lineRanges
      ? await openFilePath(href, lineStart, lineEnd, 'chat', lineRanges)
      : await openFilePath(href, lineStart, lineEnd, 'chat')
    if (ok) chatUI.navigateToFileViewer?.()
  },
  beforeOpenFile: () => codeLinkPreview.close(),
})

async function handleChatClick(event) {
  // 0. Code block / table block header buttons (copy/wrap)
  if (handleBlockHeaderClick(event)) return

  // 1. Handle localhost URL clicks (icon button or <a> tag) — App mode only
  if (handleLocalhostUrlClick(event)) return

  // 2. Table row click — open row-form modal
  if (handleTableRowClick(event)) return

  // Code link preview: handle desktop clicks or touch taps on code link paths.
  // Only verified *file* paths are intercepted — directories and paths that have
  // not yet been verified (data-path-type unset) fall through to the original
  // handlers below (anchor navigation / open button), preserving the pre-feature
  // behavior for those cases.
  if (handleVerifiedFilePathClick(event, codeLinkPreview)) return

  // 3. Worktree action button — show modal with "Switch" or "Open directory"
  const wtBtn = (event.target).closest('.chat-worktree-btn')
  if (wtBtn) {
    event.preventDefault()
    event.stopPropagation()
    const wtPath = wtBtn.getAttribute('data-worktree-path')
    const filePath = wtBtn.getAttribute('data-file-path')
    if (wtPath) {
      const switchLabel = t('chat.attach.switchWorktree')
      const openLabel = t('chat.attach.openDirectory')
      // Use prompt dialog as a two-option chooser:
      // confirm → switch to worktree, cancel → open directory (if available)
      const result = await dialog.confirm(
        filePath ? `${switchLabel}\n${openLabel}` : switchLabel,
        {
          title: t('chat.attach.openWorktree'),
          confirmText: switchLabel,
          cancelText: filePath ? openLabel : t('common.cancel'),
        }
      )
      if (result) {
        // Switch to worktree
        if (hotSwitchProject) {
          await hotSwitchProject(wtPath)
        } else {
          await store.setProject(wtPath)
        }
      } else if (filePath) {
        // Open directory
        codeLinkPreview.close()
        const ok = await openFilePath(filePath, undefined, undefined, 'chat')
        if (ok) chatUI.navigateToFileViewer?.()
      }
    }
    return
  }

  // 4. Commit annotation (chip → detail card, git button → commit files).
  //    Checked before file-path so a 7-char hex hash is never read as a path.
  if (handleCommitAnnotationClick(event)) return

  // 5. File open button OR directory path text click
  const btn = (event.target).closest('.chat-file-open-btn')
  const dirEl = (event.target).closest('.chat-file-path[data-path-type="dir"]')
  const linkOrBtn = btn || dirEl
  if (linkOrBtn) {
    event.preventDefault()
    event.stopPropagation()
    codeLinkPreview.close()
    const { filePath, lineStart, lineEnd, lineRanges } = readLineTargetFromEl(linkOrBtn)
    if (filePath) {
      const ok = lineRanges
        ? await openFilePath(filePath, lineStart, lineEnd, 'chat', lineRanges)
        : await openFilePath(filePath, lineStart, lineEnd, 'chat')
      if (ok) chatUI.navigateToFileViewer?.()
    }
    return
  }

  handleDblClick(event)
}

let loadMorePending = false
// Re-arm guard for load-more: once fired at the top, stays armed until the
// async loadMore completes (loadingMore flips false). Prevents a scroll at the
// top from firing multiple overlapping load-more requests — previously the
// pending flag was cleared on the next tick, so several small scrolls in the
// top zone each fired a fresh request.
watch(() => props.loadingMore, (loading) => {
  if (!loading) {
    // Load finished (success or failure) — allow the next top scroll to fire.
    loadMorePending = false
  }
})
// Safety net: if hasMore re-appears without a loadingMore cycle (e.g. a
// loadHistory picked up new messages after a load-more was skipped by the
// hasMore guard), re-arm so the top scroll can trigger again.
watch(() => props.hasMore, (hasMore) => {
  if (hasMore) loadMorePending = false
})
// Prefetch older history as soon as the viewport enters the top band (see
// shouldLoadOlderHistory). Called from both scroll paths — manual and the
// programmatic scroll-to-top — so they can never disagree about when history
// loads. The pending flag keeps a band that stays occupied across many scroll
// events from firing overlapping requests.
function maybeLoadOlder() {
  if (loadMorePending) return
  if (!props.hasMore || props.loadingMore) return
  const el = messagesRef.value
  if (!el) return
  if (!shouldLoadOlderHistory(el.scrollTop, el.clientHeight)) return
  loadMorePending = true
  emit('load-more')
}

// Track whether the user is at the bottom of the chat.
// When the user scrolls back to the bottom during streaming, auto-scroll resumes.
// Kept as a ref for external consumers (useUserMsgIndex.setAtBottom,
// ChatPanelContent.handleSummaryUpdate); internal decisions read the container
// geometry live instead of this cached flag.
const isAtBottom = ref(true)

let scrollStopTimer = null
let removeAppPauseListener = null

// ── Follow latch ──
// Whether the user has deliberately scrolled away from the bottom. While set,
// non-force pins are suppressed — a user reading older content must never be
// yanked back. Recomputed ONLY from user input (see handleScroll): it is a
// snapshot of "how far from the bottom was the viewport when the user last
// drove it", NOT a reaction to every scroll event.
//
// Sampling it on content-driven scroll events is what produced the "stuck
// mid-conversation" bug: while streaming, the browser nudges scrollTop by a
// pixel (scroll anchoring / clamping) and the old direction test read that as
// "the user scrolled up", latching follow off while the user sat at the very
// bottom — after which every follow pin was rejected and the content kept
// growing below the viewport.
let userLeftBottom = false
// Temporary hold created only when a restored reading position lands away from
// the bottom (see applyRestore). It is NOT a user intent: it keeps async
// settling of the restored transcript from yanking the reader to the bottom,
// and is released by the next real output, a user gesture, or an explicit
// return-to-bottom action.
let restoreHold = false

// Whether user has scrolled up/down enough to show floating scroll buttons
// Only one group shows at a time — whichever direction the user last scrolled toward
const scrolledUp = ref(false)
const scrolledDown = ref(false)
const scrollFabRef = ref(null)

// Auto-hide timers for scroll buttons
let scrollUpTimer = null
let scrollDownTimer = null
let lastScrollTop = 0
const SCROLL_BUTTON_HIDE_DELAY = 3000

// "At the bottom" threshold — shared single source of truth with
// scrollState.ts (NEAR_BOTTOM_PX). The top-edge threshold stays separate:
// it only decides when the scroll-up FAB hides, which should not grow with
// the (deliberately generous) bottom threshold.
const NEAR_TOP_THRESHOLD = 100
// How far the user must scroll away from an edge before a FAB appears.
// Independently equal to NEAR_BOTTOM_PX (both 200) — keep in sync if the
// bottom threshold changes materially, but they serve different purposes:
// NEAR_BOTTOM_PX gates stream-follow, SCROLL_BUTTON_TRIGGER gates FAB display.
const SCROLL_BUTTON_TRIGGER = 200
const SCROLL_DELTA_THRESHOLD = 10

// Flag to suppress handleScroll button logic during programmatic smooth scroll
let programmaticScrolling = false

// ── User-input flags ──
// Each is bounded by its own end signal — touch by touchend/touchcancel, mouse
// by mouseup, wheel by a decay window — so none can latch on permanently.
// Critically, NONE is refreshed by scroll events: a streaming turn emits scroll
// events continuously, so a flag kept alive by them would stay true for the
// whole turn and starve every force pin (the "sent a message but the reply is
// never followed" bug).
let userTouching = false
let wheelActive = false
let mouseDownActive = false
let wheelDecayTimer = null

// Throttle scrollTick for nearestIndexMsgId recomputation
const scrollFrameScheduler = new StreamFrameScheduler()

// ── "Still writing below" pill ──
// The direction FABs are transient by design (they fade 3s after the last
// scroll), so a reader parked in the history during a long reply had no sign
// that content was still arriving and no persistent way back. The pill is that
// sign. It shares the bottom dock with the FABs — see the template — and the
// FABs' own "back to bottom" button steps aside while it is on screen, so the
// same action never has two buttons.
const pillFarewell = ref(false)
let pillFarewellTimer = null

/** Whether a turn is in flight for the session this list is showing. */
const isStreamingNow = computed(() => {
  const sid = props.currentSessionId
  if (sid && runningSessions.value.has(sid)) return true
  // Fallback for the window between "user pressed send" and the WS
  // session_update: the tail bubble already carries the streaming flag.
  const list = props.messages || []
  return !!list[list.length - 1]?.streaming
})

const showStreamPill = computed(() => !textSelecting.value && shouldShowStreamPill({
  awayFromBottom: !isAtBottom.value,
  streaming: isStreamingNow.value,
  farewell: pillFarewell.value,
}))

// The pill's grid slot must stay reserved for the length of its leave
// animation. Dropping `has-pill` on the same frame the v-if flips re-flowed the
// FABs into a second row underneath the still-fading pill — a two-row flash
// every time the reader reached the bottom.
const pillLeaving = ref(false)
let pillLeaveTimer = null
const pillInLayout = computed(() => showStreamPill.value || pillLeaving.value)

watch(showStreamPill, (now, was) => {
  if (now) {
    clearTimeout(pillLeaveTimer)
    pillLeaving.value = false
    return
  }
  if (!was) return
  pillLeaving.value = true
  // Safety net: if the leave transition never reports back (interrupted, or no
  // CSS transitions at all), the slot must still be released or the FABs would
  // sit off-centre for good.
  clearTimeout(pillLeaveTimer)
  pillLeaveTimer = setTimeout(() => { pillLeaving.value = false }, 400)
})

function onPillLeft() {
  clearTimeout(pillLeaveTimer)
  pillLeaving.value = false
}

const streamPillLabel = computed(() => (
  isStreamingNow.value
    ? t('chat.messageList.streamPillStreaming')
    : t('chat.messageList.streamPillBack')
))

function resumeFollowForNewTurn() {
  if (!userLeftBottom) return
  if (isUserScrolling(buildScrollState())) return
  userLeftBottom = false
  restoredAwayFromBottom = false
  nextTick(() => scrollToBottom(false))
}

watch(isStreamingNow, (now, was) => {
  if (now) {
    if (!was) resumeFollowForNewTurn()
    clearTimeout(pillFarewellTimer)
    pillFarewell.value = false
    return
  }
  // Turn just ended while the reader is up in the history: hand over on the
  // FABs' own beat instead of vanishing on this frame.
  if (was && !isAtBottom.value) {
    pillFarewell.value = true
    clearTimeout(pillFarewellTimer)
    pillFarewellTimer = setTimeout(() => { pillFarewell.value = false }, STREAM_PILL_FAREWELL_MS)
  }
})

watch(isAtBottom, (atBottom) => {
  if (!atBottom) return
  clearTimeout(pillFarewellTimer)
  pillFarewell.value = false
})

function onStreamPillClick() {
  pillFarewell.value = false
  // Same path as the "back to bottom" FAB: it also clears the follow latch, so
  // the rest of the turn streams into view instead of stopping at the bottom.
  scrollToBottomSmooth()
}

function handleScroll() {
  // A scroll event during a queued message jump means the smooth scroll is
  // actually moving — the flash must wait for onScrollStopped instead of the
  // no-scroll fallback.
  if (pendingMsgHighlight) sawScrollWhilePending = true
  if (!scrollFrameScheduler.has('tick')) {
    scrollFrameScheduler.schedule('tick', () => { scrollTick.value++ })
  }
  if (!messagesRef.value) return
  const el = messagesRef.value

  const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight
  // Generous band: drives the cached isAtBottom flag consumed by external
  // callers (load-more anchoring). The follow latch below uses
  // the tighter RESUME_FOLLOW_PX instead.
  const nearBottom = distFromBottom <= NEAR_BOTTOM_PX
  const nearTop = el.scrollTop < NEAR_TOP_THRESHOLD
  isAtBottom.value = nearBottom
  // Back at the latest reply → the "you are behind" state is over.
  if (nearBottom) restoredAwayFromBottom = false

  // Scroll-stop detection: restarts on every scroll event (a fling keeps them
  // coming, so the window auto-extends for its whole duration). Used ONLY for
  // the jump-highlight flush and for releasing programmatic ownership — the
  // follow latch deliberately does not depend on it.
  clearTimeout(scrollStopTimer)
  scrollStopTimer = setTimeout(onScrollStopped, SCROLL_STOP_MS)

  // Re-sample the follow latch, but ONLY while the user is actually driving the
  // scroll surface. Content-growth scroll events arrive here with no input flag
  // set and must leave the latch untouched — that is the whole point: only a
  // real gesture may decide the user "left the bottom".
  //
  // No direction test on purpose. Within a real gesture, distance is the only
  // question: a 1px tremor while the finger rests must not flip the latch, and
  // a genuine 300px drag must. A direction test cannot tell those apart, and
  // its unconditional "any upward pixel = left" branch is exactly what let a
  // layout nudge masquerade as a deliberate scroll.
  if (isUserScrolling(buildScrollState())) {
    userLeftBottom = isUserAwayFromBottom(distFromBottom)
    // A real gesture takes ownership from a restored-position hold: the
    // distance sampled above now decides whether follow is on or off.
    restoreHold = false
    // A real user gesture always takes the viewport back from an in-flight
    // programmatic scroll, so the FAB logic below runs normally instead of
    // returning early (which would leave scrolledUp/scrolledDown stale and the
    // jump buttons unable to appear while a session streams).
    if (programmaticScrolling) setProgrammatic(false)
  }

  // Direction tracking for the FAB needs the previous offset from EVERY event,
  // including programmatic pins (which return early below). Captured before any
  // branch so it can never freeze at a stale pre-stream value.
  const prevScrollTop = lastScrollTop
  lastScrollTop = el.scrollTop

  // When near edges during programmatic scroll, hide buttons immediately
  if (programmaticScrolling) {
    if (nearTop && scrolledUp.value) {
      scrolledUp.value = false
      clearTimeout(scrollUpTimer)
    }
    if (nearBottom) {
      // Both directions end at the bottom: nothing is below, and a lingering
      // up-group would be re-flowed next to a vanishing pill (the two-row
      // flash the reader saw on arrival).
      if (scrolledDown.value) {
        scrolledDown.value = false
        clearTimeout(scrollDownTimer)
      }
      if (scrolledUp.value) {
        scrolledUp.value = false
        clearTimeout(scrollUpTimer)
      }
    }
    // A programmatic jump to the top (FAB scroll-to-top) enters the prefetch
    // band just like a manual scroll — load older history the same way. This
    // check must run BEFORE the programmatic return below, otherwise the
    // top-FAB scroll never triggers load-more (only a subsequent manual scroll
    // does).
    maybeLoadOlder()
    return
  }

  // Hide scroll buttons when near the edges
  if (nearTop && scrolledUp.value) {
    scrolledUp.value = false
    clearTimeout(scrollUpTimer)
  }
  if (nearBottom) {
    if (scrolledDown.value) {
      scrolledDown.value = false
      clearTimeout(scrollDownTimer)
    }
    if (scrolledUp.value) {
      scrolledUp.value = false
      clearTimeout(scrollUpTimer)
    }
  }

  // Prefetch band, not "pinned to the top": waiting until scrollTop hits 0 means
  // every trip to the top ends in a visible stall (request round trip, then the
  // list jumps as content is prepended). Firing while the top edge is still
  // ~one viewport away lands the older page before the reader gets there.
  //
  // Runs BEFORE the scroll-delta gate below: that gate exists to keep finger
  // tremor from popping the FAB, but a slow drag emits many sub-threshold
  // deltas — gating the prefetch on it would mean history only starts loading
  // after the reader has already stopped at the top, which is the stall this
  // band exists to remove.
  maybeLoadOlder()

  // Determine scroll direction. lastScrollTop was already updated at the top
  // of handleScroll (before any branch), so `prevScrollTop` is the previous
  // position from the immediately-preceding event.
  const scrollDelta = el.scrollTop - prevScrollTop

  // Ignore tiny scroll movements (e.g. finger tremor on mobile) to prevent accidental FAB appearance
  if (Math.abs(scrollDelta) < SCROLL_DELTA_THRESHOLD) return

  // Scrolled up (toward top): show up buttons, hide down — but not if already near top
  const shouldShowUp = scrollDelta < 0 && distFromBottom > SCROLL_BUTTON_TRIGGER && !nearTop
  // Scrolled down (toward bottom): show down buttons, hide up — but not if already near bottom
  const shouldShowDown = scrollDelta > 0 && !nearBottom && distFromBottom > SCROLL_BUTTON_TRIGGER

  if (shouldShowUp) {
    scrolledDown.value = false
    clearTimeout(scrollDownTimer)
    scrolledUp.value = true
    clearTimeout(scrollUpTimer)
    scrollUpTimer = setTimeout(() => { scrolledUp.value = false }, SCROLL_BUTTON_HIDE_DELAY)
  } else if (shouldShowDown) {
    scrolledUp.value = false
    clearTimeout(scrollUpTimer)
    scrolledDown.value = true
    clearTimeout(scrollDownTimer)
    scrollDownTimer = setTimeout(() => { scrolledDown.value = false }, SCROLL_BUTTON_HIDE_DELAY)
  }
}

// Touch tracking: during an active touch drag, pause auto-scroll so it
// doesn't fight the user's scroll gesture (causing "sticky抖动").
//
// Bound with `.passive` in the template: this handler only records a flag and
// never calls preventDefault, so the browser must not wait for it before
// scrolling. See the guard test that pins this contract.
function onScrollAndTableTouchStart(e) {
  userTouching = true
  recordTableTouchStart(e)  // preserve table-row-expand handling
}

// PC: a mouse-wheel scroll is a deliberate user scroll just like a touch drag.
// Wheel has no explicit "end" event, so the flag decays on its own window —
// refreshed ONLY by wheel events, never by scroll events (see the flag docs).
//
// Bound with `.passive`: flag-only, no preventDefault. On the main scroll
// container this matters most — a non-passive wheel listener forces the browser
// to block every scroll on this handler while the streaming renderer is busy.
function onWheelScroll() {
  wheelActive = true
  clearTimeout(wheelDecayTimer)
  wheelDecayTimer = setTimeout(() => {
    wheelActive = false
    wheelDecayTimer = null
  }, SCROLL_STOP_MS)
}

// PC: mouse press inside the list may start a scrollbar drag — another
// deliberate user scroll with no touch/wheel event. Released by mouseup, which
// is listened on the document because the button is often released outside the
// container. (Without that listener the flag latched on forever and every
// later content-growth scroll was misread as a user gesture.)
function onContainerMouseDown(e) {
  mouseDownActive = true
  recordTableDragStart(e)  // preserve table-row-expand handling
}

function onDocumentMouseUp() {
  mouseDownActive = false
}

/**
 * Release the mouse-drag marker when the release cannot reach us: the button
 * was let go in another window (Cmd+Tab, a native menu), or the tab/window
 * lost focus mid-drag. `mouseup` on the document covers the ordinary case, but
 * a lost release would now do more than mis-sample the follow latch — while
 * the flag is set every non-force pin is refused (see shouldPin), so a stuck
 * flag stops the streaming follow entirely until the next click.
 */
function releaseMouseDrag() {
  mouseDownActive = false
}

function onDocumentVisibilityChange() {
  if (document.visibilityState === 'hidden') {
    releaseMouseDrag()
    // Persist the reading position before the WebView may be frozen/reloaded
    // (issue #877). No-op when the user is at the bottom.
    saveCurrentPosition(props.currentSessionId)
  }
}

function onPageHide() {
  saveCurrentPosition(props.currentSessionId)
}

function onScrollTouchEnd() {
  userTouching = false
}

/**
 * Called SCROLL_STOP_MS after the last scroll event. Flushes a queued jump
 * highlight and releases programmatic ownership. The follow latch is NOT
 * touched here beyond a distance-gated safety clear: a user who scrolled back
 * to within RESUME_FOLLOW_PX is at the bottom and follow may resume.
 */
function onScrollStopped() {
  // The scroll stream has settled — flash any message queued by a jump now
  // that its target is stationary (full animation visible to the user).
  flushMessageHighlight()
  // Any scroll stream stopped (user drag/wheel OR programmatic smooth scroll):
  // release programmatic ownership first so the next scroll events are read as
  // user scrolls again.
  if (programmaticScrolling) setProgrammatic(false)
  const el = messagesRef.value
  if (!el) return
  const dist = el.scrollHeight - el.scrollTop - el.clientHeight
  // Distance-gated safety clear: only when the viewport genuinely rests at the
  // bottom. Cannot misfire on a user reading history (they are far away).
  if (dist <= RESUME_FOLLOW_PX) {
    isAtBottom.value = true
    userLeftBottom = false
    restoreHold = false
  }
  // Flush the reading position once a gesture settles so an abrupt WebView
  // teardown while backgrounded still has a persisted anchor (issue #877).
  // Skip the write when at the bottom with nothing remembered yet.
  const sid = props.currentSessionId
  if (sid && (isUserAwayFromBottom(dist) || hasChatScrollPosition(sid))) {
    saveCurrentPosition(sid)
  }
}

// Hide scroll FAB on outside click
function hideScrollFab() {
  scrolledUp.value = false
  scrolledDown.value = false
  clearTimeout(scrollUpTimer)
  clearTimeout(scrollDownTimer)
}

function onDocumentClick(e) {
  // Table copy menus are dismissed by the shared interaction composable (it owns
  // that document listener so every host gets it); this handler only owns the
  // scroll FABs.
  if (!scrollFabRef.value) return
  if (!scrollFabRef.value.contains(e.target)) {
    hideScrollFab()
  }
}

// Desktop: Ctrl+Up/Down to jump between messages (user or assistant), matching
// the conversation index navigation (wraps around; same scroll+highlight path).
function handleCtrlArrowMsgJump(e) {
  if (!props.active) return
  const tag = e.target?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  if (e.target?.closest?.('.terminal-panel')) return
  if (!(e.ctrlKey || e.metaKey)) return
  if (e.key === 'ArrowUp') {
    e.preventDefault()
    jumpToAdjacentMessage('prev', getNearestMessageId())
  } else if (e.key === 'ArrowDown') {
    e.preventDefault()
    jumpToAdjacentMessage('next', getNearestMessageId())
  }
}

// ── Content-growth observer ──
// The chat list height can grow asynchronously from MANY sources: throttled
// render flush (300ms + rAF), deferred Mermaid rendering, lazy-loaded original
// text, task-card data fills. Any of these can push the viewport away from the
// bottom AFTER the initial scroll-to-bottom ran, and no single code path emits
// a follow-up scroll. This observer is the universal backstop: whenever the
// content height grows while the user has NOT deliberately scrolled away, we
// re-pin to the bottom. Guards mirror followToBottom (never fight an active
// user scroll, never pull back a user who scrolled away).
let contentResizeObserver = null
let contentGrownRaf = 0

function onContentGrown() {
  if (!messagesRef.value) return
  // Coalesce bursts (multiple blocks flushing in one frame) into one pass.
  cancelAnimationFrame(contentGrownRaf)
  contentGrownRaf = requestAnimationFrame(() => {
    const el = messagesRef.value
    if (!el) return
    // Unified pin decision: never fight an active user scroll, never pull
    // back a user who deliberately scrolled away (non-force).
    if (!shouldPin(buildScrollState(), false)) return
    // Skip when the content growth already kept the view glued to the bottom
    // (gap <= 0) — writing the same scrollTop would emit an unnecessary scroll
    // event that restarts the 250ms user-scroll window during streaming.
    if (el.scrollHeight - el.scrollTop - el.clientHeight <= 0) return
    el.scrollTop = el.scrollHeight
    isAtBottom.value = true
  })
}

function observeContentGrowth() {
  contentResizeObserver?.disconnect()
  contentResizeObserver = null
  const el = messagesRef.value
  if (!el || typeof ResizeObserver === 'undefined') return
  // Observe the content wrapper (.chat-messages-list) — its box size IS the
  // content height and grows when async content renders. It is recreated on
  // listKey change, so re-observe via the listKey watcher below.
  const inner = el.firstElementChild
  if (inner) {
    contentResizeObserver = new ResizeObserver(() => {
      onContentGrown()
      // Content growth can also be what makes the bar appear on engines whose
      // `scrollbar-gutter: stable` is a no-op until overflow (WebKit).
      syncScrollbarLane()
    })
    contentResizeObserver.observe(inner)
  }
}

onMounted(() => {
  document.addEventListener('click', onDocumentClick, true)
  document.addEventListener('keydown', handleCtrlArrowMsgJump)
  // mouseup on the document, not the container: a scrollbar drag routinely
  // ends outside the list, and a missed release would leave mouseDownActive
  // set — permanently suppressing the streamed pins.
  document.addEventListener('mouseup', onDocumentMouseUp)
  // …and the release paths mouseup cannot see (another window / hidden tab).
  window.addEventListener('blur', releaseMouseDrag)
  window.addEventListener('pagehide', onPageHide)
  document.addEventListener('visibilitychange', onDocumentVisibilityChange)
  removeAppPauseListener = onAppPause(() => {
    saveCurrentPosition(props.currentSessionId)
  })
  // A persisted position from before a page reload / WebView recreation (#877)
  // must be armed here too: the session-id watcher only fires when the id
  // CHANGES, and on reload the id may already be set when the list mounts.
  const initialSid = props.currentSessionId
  if (initialSid && hasChatScrollPosition(initialSid)) {
    if (props.messages?.length) {
      // The list mounted with history already present (no empty→full transition
      // for the messages watcher to catch) — consume the restore here.
      const entry = getChatScrollPosition(initialSid)
      if (entry) {
        if (isRestoreStale(entry)) {
          clearChatScrollPosition(initialSid)
          scrollToBottom(true)
        } else {
          nextTick(() => requestAnimationFrame(() => applyRestore(initialSid, entry)))
        }
      }
    } else {
      pendingRestoreSessionId = initialSid
    }
  }
  observeContentGrowth()
  observeScrollbarLane()
  // The navigation rail renders the conversation index permanently, so it has
  // to be loaded even if nobody ever opens the drawer. Idempotent, and skipped
  // when there is no session yet (the session watcher loads it on switch).
  void ensureIndexLoaded()
})
onBeforeUnmount(() => {
  // Teardown without a session switch (e.g. the whole panel unmounts) still
  // deserves a remembered position — read the geometry while the ref is alive.
  savePositionNow()
  document.removeEventListener('click', onDocumentClick, true)
  document.removeEventListener('keydown', handleCtrlArrowMsgJump)
  document.removeEventListener('mouseup', onDocumentMouseUp)
  window.removeEventListener('blur', releaseMouseDrag)
  window.removeEventListener('pagehide', onPageHide)
  document.removeEventListener('visibilitychange', onDocumentVisibilityChange)
  removeAppPauseListener?.()
  removeAppPauseListener = null
  contentResizeObserver?.disconnect()
  contentResizeObserver = null
  scrollbarLaneObserver?.disconnect()
  scrollbarLaneObserver = null
  cancelAnimationFrame(contentGrownRaf)
  scrollFrameScheduler.cancelAll()
  clearTimeout(scrollStopTimer)
  scrollStopTimer = null
  clearTimeout(wheelDecayTimer)
  wheelDecayTimer = null
  clearTimeout(programmaticFallbackTimer)
  programmaticFallbackTimer = null
})

function scrollToBottom(force = false) {
  nextTick(() => {
    if (!messagesRef.value) return
    // One decision point (shouldPin). It blocks on a held touch, on a live
    // wheel gesture / scrollbar drag (non-force only), or on the "user is away"
    // latch. The wheel/mouse gate is what keeps a streamed pin from cancelling
    // a scroll gesture mid-flight — see shouldPin's docblock. A force pin still
    // bypasses all of it, because a dropped force pin is precisely the "sent a
    // message but the reply is never followed" bug.
    if (shouldPin(buildScrollState(), force)) {
      followToBottom(force)
    }
  })
}

/** Current scroll-state snapshot fed into the follow decision. */
function buildScrollState() {
  return {
    userTouching,
    wheelActive,
    mouseDownActive,
    userLeftBottom,
    restoreHold,
  }
}

function followToBottom(force) {
  setProgrammatic(true)
  // A force pin (send message / answer card / session switch) is an explicit
  // intent to be at the bottom. Clear the "left the bottom" latch so the AI
  // reply streaming BELOW the just-sent message keeps following — otherwise
  // every subsequent non-force pin is rejected and the view stays stuck at the
  // user bubble (the "sends but the streamed reply is never followed" bug).
  if (force) userLeftBottom = false
  if (force) restoreHold = false
  const el = messagesRef.value
  el.scrollTop = el.scrollHeight
  // Verify the scroll actually reached the bottom — content may have grown
  // between the scrollToBottom call and this nextTick callback, or may grow
  // after this callback completes (streaming text, throttled render flush).
  // Re-check after the browser has laid out the DOM changes, and re-scroll if
  // still not at the bottom.
  requestAnimationFrame(() => {
    if (!messagesRef.value) return
    const el2 = messagesRef.value
    const gap = el2.scrollHeight - el2.scrollTop - el2.clientHeight
    // Sync the externally-consumed isAtBottom flag: a pin with zero gap
    // emits no scroll event, so handleScroll never runs.
    isAtBottom.value = gap <= NEAR_BOTTOM_PX
    // Already glued to the bottom → nothing to correct. Skipping the write
    // avoids the unconditional scroll event that would otherwise be emitted on
    // every streamed frame.
    if (gap <= 0) return
    if (shouldPin(buildScrollState(), force)) {
      el2.scrollTop = el2.scrollHeight
      isAtBottom.value = true
    }
  })
  // Async content growth that lands after this correction frame (Mermaid,
  // KaTeX, lazy original fetch, thinking collapse) is caught by the
  // content-growth observer (onContentGrown), which re-pins whenever the user
  // has not scrolled away.
}

function scrollToTop() {
  if (!messagesRef.value) return
  clearTimeout(scrollUpTimer)
  scrollUpTimer = setTimeout(() => { scrolledUp.value = false }, SCROLL_BUTTON_HIDE_DELAY)
  setProgrammatic(true)
  messagesRef.value.scrollTo({ top: 0, behavior: 'smooth' })
  // Ownership released by onScrollStopped when the smooth scroll settles.
}

// ── Message jump highlight: flash AFTER the smooth scroll settles ────────────
// Jumping to a message smooth-scrolls the container, which can take hundreds of
// ms for far-away messages. Firing the flash immediately on jump would play the
// whole 0.7s animation while the target is still travelling — by the time the
// scroll lands the user sees nothing. Instead the target is queued and flashed
// once the programmatic scroll stops (onScrollStopped). A fallback covers the
// "target already visible → smooth scroll produces no events" case: if no
// scroll event was seen during the queue window, flash right away.
let pendingMsgHighlight = null
let pendingMsgHighlightTimer = null
let sawScrollWhilePending = false

function flushMessageHighlight() {
  clearTimeout(pendingMsgHighlightTimer)
  pendingMsgHighlightTimer = null
  const el = pendingMsgHighlight
  pendingMsgHighlight = null
  if (el && el.isConnected) flashElement(el, { className: 'chat-message-highlight' })
}

function queueMessageHighlight(el) {
  if (!el) return
  // A newer jump supersedes the previous pending target (no double flash).
  clearTimeout(pendingMsgHighlightTimer)
  pendingMsgHighlight = el
  sawScrollWhilePending = false
  pendingMsgHighlightTimer = setTimeout(() => {
    // Fallback fired with no scroll-stop yet. If the smooth scroll never
    // emitted events (target already in view / container cannot scroll), the
    // element is settled — flash it. If scrolling is visibly in progress,
    // leave it to onScrollStopped (which always follows a scroll stream).
    if (!sawScrollWhilePending) flushMessageHighlight()
  }, SCROLL_STOP_MS + 50)
}

// Component-internal entry used by FAB prev/next jumps (scrollAndHighlight).
function highlightMessage(el) {
  queueMessageHighlight(el)
}

// Fallback timeout so programmatic ownership never gets stuck: if a smooth
// scroll produces no scroll events (e.g. target already in view), onScrollStopped
// never fires; this caps programmatic ownership and resets it.
let programmaticFallbackTimer = null
const PROGRAMMATIC_MAX_MS = 1500

/**
 * Programmatic-scroll flag setter. While set, handleScroll suppresses the FAB
 * logic and still runs load-more (a FAB scroll-to-top reaches scrollTop=0 just
 * like a manual scroll). It does NOT gate the follow latch: a real user gesture
 * always clears it first (see handleScroll), so the user can never be trapped
 * by a programmatic pin.
 *
 * Released by onScrollStopped (SCROLL_STOP_MS after the last scroll event of
 * the smooth scroll), with a fallback timer in case the scroll emits no events
 * (target already in view).
 */
function setProgrammatic(val) {
  programmaticScrolling = val
  clearTimeout(programmaticFallbackTimer)
  programmaticFallbackTimer = null
  if (val) {
    // Safety net in case the smooth scroll never emits a scroll event.
    programmaticFallbackTimer = setTimeout(() => {
      programmaticScrolling = false
      programmaticFallbackTimer = null
    }, PROGRAMMATIC_MAX_MS)
  }
}

/** Scroll a message element into view at the top of the viewport, with highlight animation. */
function scrollAndHighlight(itemEl) {
  setProgrammatic(true)
  highlightMessage(itemEl)
  itemEl.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

function scrollToPreviousMessage() {
  if (!messagesRef.value) return
  clearTimeout(scrollUpTimer)
  scrollUpTimer = setTimeout(() => { scrolledUp.value = false }, SCROLL_BUTTON_HIDE_DELAY)
  setProgrammatic(true)
  const el = messagesRef.value
  const items = el.querySelectorAll('.chat-messages-list > .chat-message')
  if (items.length === 0) { setProgrammatic(false); return }
  // Read the container rect ONCE — it is loop-invariant. Re-reading it inside
  // the loop forced a synchronous layout per message (layout thrashing).
  const containerRect = el.getBoundingClientRect()
  // Find the first message whose bottom is above the viewport top
  for (let i = items.length - 1; i >= 0; i--) {
    const rect = items[i].getBoundingClientRect()
    if (rect.bottom < containerRect.top + 8) {
      scrollAndHighlight(items[i])
      return
    }
  }
  // If no message is above, scroll to top
  el.scrollTo({ top: 0, behavior: 'smooth' })
}

function scrollToNextMessage() {
  if (!messagesRef.value) return
  clearTimeout(scrollDownTimer)
  scrollDownTimer = setTimeout(() => { scrolledDown.value = false }, SCROLL_BUTTON_HIDE_DELAY)
  setProgrammatic(true)
  const el = messagesRef.value
  const items = el.querySelectorAll('.chat-messages-list > .chat-message')
  if (items.length === 0) { setProgrammatic(false); return }
  // Loop-invariant: read once, not once per message.
  const containerRect = el.getBoundingClientRect()
  // Find the first message whose top is below the viewport bottom
  for (let i = 0; i < items.length; i++) {
    const rect = items[i].getBoundingClientRect()
    if (rect.top > containerRect.bottom - 8) {
      scrollAndHighlight(items[i])
      return
    }
  }
  // If no message is below, scroll to bottom
  setProgrammatic(false)
  scrollToBottomSmooth()
}

function scrollToBottomSmooth() {
  if (!messagesRef.value) return
  clearTimeout(scrollDownTimer)
  scrollDownTimer = setTimeout(() => { scrolledDown.value = false }, SCROLL_BUTTON_HIDE_DELAY)
  setProgrammatic(true)
  const el = messagesRef.value
  // The user explicitly asked to return to the bottom — clear the
  // "user left the bottom" latch so follow resumes once the smooth
  // scroll settles. Without this, a user who scrolled up earlier and then
  // tapped the bottom FAB would stay "latched" (userLeftBottom=true) and the
  // next streamed content would be rejected — the list would appear to stop
  // auto-scrolling despite the user being at the bottom.
  userLeftBottom = false
  restoreHold = false
  el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
  // Ownership released by onScrollStopped when the smooth scroll settles.
}

/**
 * Bring the in-flight reply into view.
 *
 * Falls back to the bottom when no streaming bubble is mounted (the turn ended
 * between the click and this call), so the control never does nothing.
 */
function scrollToStreamingMessage() {
  const el = messagesRef.value
  if (!el) return
  const target = el.querySelector('.chat-messages-list > .chat-message[data-streaming="true"]')
  if (!target) {
    scrollToBottomSmooth()
    return
  }
  hideScrollFab()
  // This control means "show me the reply being written", so it must not leave
  // the reader permanently parked: drop both holds so the following tokens
  // keep pulling the view along (the smooth scroll below owns the motion
  // until it lands).
  userLeftBottom = false
  restoreHold = false
  setProgrammatic(true)
  target.scrollIntoView({ behavior: 'smooth', block: 'end' })
  queueMessageHighlight(target)
  // Ownership released by onScrollStopped when the smooth scroll settles.
}

// ── User message index ──
const {
  userMsgIndexList,
  drawer: userMsgIndexDrawer,
  loadingTarget,
  loadingIndex,
  toggleUserMsgIndex,
  closeUserMsgIndex,
  ensureIndexLoaded,
  refreshIndexIfStale,
  jumpToUserMessage,
  jumpToAdjacentMessage,
  scrollToMessage: scrollToMessageUserMsg,
  hasBtw: hasBtwAnchor,
} = useUserMsgIndex({
  getMessages: () => props.messages,
  getCurrentSessionId: () => props.currentSessionId || '',
  getHasMore: () => props.hasMore,
  getLoadingMore: () => props.loadingMore,
  emitLoadMore: () => emit('load-more'),
  getMessagesRef: () => messagesRef.value,
  hideScrollFab,
  // Defer the flash until the smooth scroll settles (see queueMessageHighlight).
  highlightMessage: (el) => queueMessageHighlight(el),
  // The conversation index marks rows whose message has a /btw side question,
  // using the same anchor map (and id rule) as the chat-area markers.
  getBtwAnchors: () => props.btwAnchors || {},
  setProgrammaticScrolling: (val) => { setProgrammatic(val) },
  setAtBottom: (val) => {
    isAtBottom.value = val
    // Jumping to a mid-list message means the user deliberately left the
    // bottom — latch userLeftBottom so shouldStayPinned() turns false and
    // stream follow / render-flush re-pin do NOT yank them back.
    if (!val) {
      restoreHold = false
      userLeftBottom = true
    }
  },
})

/**
 * Keep the rail's index in step with the conversation.
 *
 * The index is a snapshot from the API. That was invisible while its only
 * consumer was a drawer that re-fetched on open; the always-visible rail would
 * otherwise freeze at whatever the session looked like when it was opened.
 *
 * Keyed on the TAIL message's id (not the array length): loading older history
 * prepends to the head, so length grows without any new message. Fires only
 * once the tail has stopped streaming, because the index excludes in-flight
 * rows by construction — refreshing mid-turn would store a snapshot that is
 * already missing the turn being written.
 */
watch(
  () => {
    const list = props.messages
    const tail = list && list.length > 0 ? list[list.length - 1] : null
    return `${tail?.id ?? ''}|${tail?.streaming ? 1 : 0}`
  },
  (key) => {
    const [id, streaming] = key.split('|')
    if (!id || streaming === '1') return
    void refreshIndexIfStale(id)
  },
  { immediate: true },
)

/**
 * Resolve the conversation-index row's speaker identity so the drawer shows the
 * real agent icon instead of a generic Bot.
 *
 * Precedence mirrors service.ResolveSessionSpeakers: a non-empty agentId is a
 * GROUP member row id → `resolveSpeaker` (the roster the parent already owns for
 * speaker attribution). An empty agentId is an ordinary message → the current
 * session's agent. An unknown member id yields null so the row falls back to
 * Bot rather than misattributing the speech to the host.
 */
function resolveIndexSpeaker(agentId) {
  if (agentId) {
    return typeof props.resolveSpeaker === 'function' ? props.resolveSpeaker(agentId) : null
  }
  const a = props.currentAgent
  if (!a || !a.backend) return null
  return { name: a.name, backend: a.backend, avatar: a.avatar }
}

/**
 * Speaker identity for the per-message header in a 1:1 session.
 *
 * Group sessions resolve a speaker per message (msg.agentId → member row), so
 * they pass nothing here; a 1:1 session has exactly ONE possible speaker, so
 * the message header renders the session's own agent through the very same
 * `msg-speaker` block. `agentId` is the REAL agent id (not a member row id), so
 * the avatar keeps opening the agent's config page, as it does in a group.
 * Same gate as resolveIndexSpeaker above, so the message index and the bubbles
 * can never name different speakers.
 */
const sessionSpeaker = computed(() => {
  const a = props.currentAgent
  if (!a || !a.backend) return null
  return { name: a.name, backend: a.backend, avatar: a.avatar, agentName: '', agentId: a.id || '' }
})

// Nearest user message to viewport center — used for activeId highlight in index
const scrollTick = ref(0)

/**
 * Geometry for every message, measured in ONE pass.
 *
 * Why this exists: the "nearest message" computeds below used to each walk
 * every message calling `getBoundingClientRect()`. Reading layout inside a loop
 * forces a synchronous re-layout on each read (layout thrashing), and every
 * consumer re-ran on each `scrollTick` bump — i.e. on every scroll frame.
 * A 130-message session meant ~260 forced full-document re-layouts per frame
 * (Chrome trace: `Layout dirty=668 total=668`, ~400ms of unattributable time
 * inside a single 578ms task, freezing the UI).
 *
 * Measuring all rects in one tight loop lets the browser batch the reads (one
 * layout flush for the whole loop instead of one per read), and every consumer
 * shares the result. This is a deliberate read-batching pass: do not add DOM
 * writes inside it, or the batching is lost.
 */
const messageGeometry = computed(() => {
  void scrollTick.value // dependency trigger
  // The message array is a dependency too, not just scrollTick. The arrays are
  // indexed in lockstep with `props.messages`, and the array can change WITHOUT
  // a scroll event: a prepend (loadMore) whose anchor delta happens to be zero
  // leaves scrollTop untouched, so handleScroll never fires. Without this, the
  // cached geometry keeps the old length while the DOM has already shifted,
  // and nearestMessageIndex would pair stale offsets with new messages.
  void props.messages.length
  const el = messagesRef.value
  if (!el) return null
  const items = el.querySelectorAll('.chat-messages-list > .chat-message')
  if (items.length === 0) return null

  // Read the container rect ONCE (it was previously re-read on every iteration).
  const containerRect = el.getBoundingClientRect()
  const center = containerRect.top + containerRect.height / 2
  // Where the reader's eye sits while they are not at either end: a third of
  // the way down. The centre is too low — half the visible messages sit above
  // it, so the cue lagged the message being read.
  const readingLine = containerRect.top + containerRect.height * 0.34

  // One batched read pass over all message rects.
  const centers = new Array(items.length)
  const tops = new Array(items.length)
  const bottoms = new Array(items.length)
  for (let i = 0; i < items.length; i++) {
    const rect = items[i].getBoundingClientRect()
    centers[i] = rect.top + rect.height / 2
    tops[i] = rect.top
    bottoms[i] = rect.bottom
  }
  const maxScroll = el.scrollHeight - el.clientHeight
  return {
    centers,
    tops,
    bottoms,
    center,
    readingLine,
    atTop: el.scrollTop <= 1,
    // `maxScroll <= 0` (everything fits) is handled by `atTop`: scrollTop is 0.
    atBottom: maxScroll > 0 && el.scrollTop >= maxScroll - 1,
  }
})

/** Index of the message whose centre is closest to the viewport centre. */
function nearestMessageIndex(role) {
  const data = messageGeometry.value
  if (!data) return null
  const { centers, center } = data
  let bestIdx = null
  let minDist = Infinity
  for (let i = 0; i < centers.length; i++) {
    if (role) {
      const msg = props.messages[i]
      if (!msg || msg.role !== role) continue
    }
    const dist = Math.abs(centers[i] - center)
    if (dist < minDist) {
      minDist = dist
      bestIdx = i
    }
  }
  return bestIdx
}

const nearestIndexMsgId = computed(() => {
  // Gate on the drawer being open. This computed's only consumer is the index
  // drawer's `active-id`, but it depends on scrollTick, which bumps on every
  // scroll frame — including the continuous auto-scroll during streaming. With
  // a long session that meant a full message walk (getBoundingClientRect per
  // message) on every frame while the drawer was closed and nobody was looking.
  if (!userMsgIndexDrawer.effectiveOpen.value) return null
  // The index lists both roles now, so the highlight tracks the nearest message
  // of any role rather than only the nearest user message.
  const idx = nearestMessageIndex()
  return idx === null ? null : (props.messages[idx]?.id ?? null)
})

/**
 * Active id for the always-visible rail.
 *
 * A separate computed from `nearestIndexMsgId` on purpose — sharing one would
 * force the drawer's per-frame walk to run whenever the rail is visible, which
 * is the exact cost that gate was added to avoid — and a different RULE:
 *
 * The drawer is a list, so "nearest to the centre" is a fine cursor for it. The
 * rail is a "you are here" marker, so it must name the message the reader is
 * actually looking at. Nearest-to-centre got both ends of the conversation
 * wrong (the first bubbles are scrolled past the centre line, a short final
 * reply sits below it), which read as "the highlight doesn't follow the
 * page". See `railReadingIndex`.
 */
const nearestRailMsgId = computed(() => {
  const idx = railReadingIndex(messageGeometry.value)
  return idx === null ? null : (props.messages[idx]?.id ?? null)
})

// Nearest message of any role to viewport center — anchor for Ctrl+↑/↓ jump.
// Read imperatively at jump time (see the keydown handler), so it is a plain
// function rather than a computed: no dependency tracking, no recompute on
// every scroll tick for a value nobody reads until a key is pressed.
function getNearestMessageId() {
  const idx = nearestMessageIndex()
  return idx === null ? null : (props.messages[idx]?.id ?? null)
}

// ── Session-switch scroll memory ──
// A session the user left mid-history reopens where they left it; one left at
// the bottom reopens at the bottom (the memory is cleared on the way out — see
// saveCurrentPosition). The restore target is carried by an explicit flag, NOT
// by comparing listKey old/new values: listKey is session id + a rebuild
// counter, so its oldValue is whatever the last flush saw (switchSession clears
// the array in between) and can never identify the session being left.
let pendingRestoreSessionId = null

/**
 * Tail message id of the session currently on screen, retained across the
 * switch's clear so saveCurrentPosition can record it. In the real switch the
 * store clears `messages` BEFORE `currentSessionId` changes, so by the time the
 * session watcher saves the old position `props.messages` is already empty —
 * reading the tail from props there would always record '' and disable the
 * "new messages arrived while away" check below.
 */
const tailIdBySession = new Map()
watch(
  () => tailIdOf(props.messages),
  (id) => {
    const sid = props.currentSessionId || ''
    if (!id || !sid) return
    // Keep the newest entry last so the cap evicts the oldest session.
    tailIdBySession.delete(sid)
    tailIdBySession.set(sid, id)
    if (tailIdBySession.size > 100) {
      const oldest = tailIdBySession.keys().next().value
      if (oldest !== undefined) tailIdBySession.delete(oldest)
    }
  },
  { immediate: true },
)

/** Tail id recorded for `sid`, preferring the snapshot captured while that
 *  session was on screen (props.messages may already hold the incoming
 *  session when the session-switch watcher runs). */
function knownTailIdFor(sid) {
  if (tailIdBySession.has(sid)) return tailIdBySession.get(sid)
  return props.currentSessionId === sid ? tailIdOf(props.messages) : ''
}

/**
 * Whether an armed restore is no longer valid and the session must land at the
 * bottom instead (issue #870):
 * - the session is running / streaming (its output is the point), or
 * - messages were appended while the user was away (tail id changed).
 */
function isRestoreStale(entry) {
  if (props.generating || isStreamingNow.value) return true
  const savedTail = entry.tailId || ''
  if (!savedTail) return false
  const currentTail = tailIdOf(props.messages)
  return currentTail !== '' && currentTail !== savedTail
}

/** rAF attempts for a restore that has not landed yet (content still growing). */
const MAX_RESTORE_TRIES = 60

/**
 * True while the user is sitting at a restored position that is away from the
 * bottom, together with the id of the newest message at restore time. New
 * messages arriving in this state are exactly "the session grew while you were
 * reading history" — the down FAB is then re-shown so the jump-to-bottom control
 * is there without a separate banner. Cleared as soon as the user reaches the
 * bottom (or switches sessions).
 *
 * Identity of the TAIL message, not the array LENGTH: loading older history
 * prepends to the head, so the length grows without a single new message
 * arriving. Length comparison therefore fired the "new messages" hint on every
 * load-more while the reader sat at a restored position. The tail id only
 * changes when something is actually appended.
 */
let restoredAwayFromBottom = false
let restoredTailId = ''

/**
 * Stable comparison key for a message id. Ids arrive as numbers (DB rows) and
 * as strings (transient pending/streaming bubbles), and `1 === '1'` is false —
 * so both sides go through String() or a type flip would read as "new message".
 */
function tailIdOf(list) {
  const tail = list && list.length ? list[list.length - 1] : null
  const id = tail?.id
  return id === undefined || id === null ? '' : String(id)
}

/**
 * Remember where the user is in `sid`, or forget it when they are at the
 * bottom. Called on session switch (with the OLD id, while the old DOM is
 * still mounted), on unmount, and from hotSwitchProject before resetIdentity()
 * clears the id.
 *
 * A RUNNING session is never remembered (its memory is dropped instead). That is
 * the same trade-off `shouldRestoreChatScroll(hasMemory, isRunning)` applies on
 * the way IN — it refuses to restore into a running session because "its output
 * is the point". Storing a position for one would leave an entry that is
 * guaranteed to be ignored, and if the turn finishes before the user comes back
 * it would silently restore a stale mid-history position instead of showing the
 * reply that just landed. Keeping the two sides on one rule also means the
 * entry can never describe a turn the user did not actually read.
 */
function saveCurrentPosition(sid) {
  const el = messagesRef.value
  if (!sid || !el) return
  // Running → drop any memory rather than write one: see the docblock above.
  if (runningSessions.value.has(sid)) {
    clearChatScrollPosition(sid)
    return
  }
  const max = el.scrollHeight - el.clientHeight
  const dist = max - el.scrollTop
  // At (or near) the bottom → no memory: returning should show the newest
  // content, which is what the user was watching.
  if (dist <= NEAR_BOTTOM_PX) {
    clearChatScrollPosition(sid)
    return
  }
  const anchor = captureAnchor(el)
  saveChatScrollPosition(sid, {
    scrollTop: el.scrollTop,
    anchorKey: anchor.key,
    anchorOffset: anchor.offset,
    ratio: max > 0 ? el.scrollTop / max : 0,
    tailId: knownTailIdFor(sid),
  })
}

/**
 * Save the current session's position now. Called before a teardown the
 * session watcher cannot see: the hot project switch (App.vue) and the
 * resume-driven rebuild (#805).
 *
 * Also ARMS the restore for the same id. The session watcher below is the only
 * other place that arms it, and it fires only when the id CHANGES — but a
 * resume rebuild (window switched away and back) and the refresh button both
 * clear the array and refetch it while the id stays the same. Without arming
 * here, the freshly fetched list was never restored and the reader was dropped
 * at the top of the conversation on every window switch: the browser clamps
 * scrollTop to 0 as soon as the cleared array takes the content away.
 */
function savePositionNow() {
  const sid = props.currentSessionId
  if (!sid) return
  saveCurrentPosition(sid)
  // Mirrors the watcher: nothing to restore when the position was forgotten
  // (at the bottom, or a running session), otherwise restore on the way back.
  pendingRestoreSessionId = hasChatScrollPosition(sid) ? sid : null
}

// Watch session switch to reset scroll state and user msg index.
watch(() => props.currentSessionId, (newSid, oldSid) => {
  // Save the position of the session being LEFT before the DOM is rebuilt.
  // This watcher is pre-flush and the old list is still mounted, so the
  // geometry here is the one the user was actually looking at.
  if (oldSid && oldSid !== newSid) {
    saveCurrentPosition(oldSid)
    // Message ids are globally unique: aliases remembered for the session we
    // are leaving can never match again. Dropping them here keeps the table
    // bounded without disturbing the session being entered.
    clearAdoptedRowKeys()
  }
  // Arm the restore for the incoming session; the messages watcher consumes it
  // once the new array arrives. A flag (not an oldKey comparison) because
  // listKey is session id + a rebuild counter and therefore never a stable
  // session identity.
  pendingRestoreSessionId = newSid && hasChatScrollPosition(newSid) ? newSid : null
  restoredAwayFromBottom = false
  restoredTailId = ''
  isAtBottom.value = true
  scrolledUp.value = false
  scrolledDown.value = false
  lastScrollTop = 0
  setProgrammatic(false)
  userLeftBottom = false
  restoreHold = false
  clearTimeout(scrollStopTimer)
  scrollStopTimer = null
  // Clear every user-input marker (touch / wheel / mouse-drag) so the freshly
  // rebuilt list starts from a clean state.
  userTouching = false
  wheelActive = false
  mouseDownActive = false
  clearTimeout(wheelDecayTimer)
  wheelDecayTimer = null
  clearTimeout(scrollUpTimer)
  clearTimeout(scrollDownTimer)
  scrollFrameScheduler.cancelAll()
  scrollTick.value = 0
  userMsgIndexDrawer.close()
  codeLinkPreview.close()
  userMsgIndexList.value = []
  // The rail renders this same list permanently, so it must be reloaded for the
  // incoming session rather than waiting for someone to open the drawer.
  void ensureIndexLoaded()
  // Reset "all loaded" hint and load-more tracking on session switch
  showAllLoaded.value = false
  hadRecentLoadMore = false
  clearTimeout(allLoadedTimer)
})

// ── Scroll anchoring on message array replacement ──
// loadHistory / session switch can replace the whole messages array. When the
// user is NOT at the bottom, keep the viewport anchored to the first visible
// message instead of letting the browser's scrollTop clamping jump the view.
// rebuildFromDb preserves object identity for matched rows (stable v-for keys,
// no DOM rebuild) so this watcher only fires on real array replacement.
let scrollAnchor = null

function captureAnchor(el) {
  const items = el.querySelectorAll('.chat-messages-list > .chat-message')
  const containerRect = el.getBoundingClientRect()
  for (const item of items) {
    const rect = item.getBoundingClientRect()
    if (rect.bottom > containerRect.top && rect.top < containerRect.bottom) {
      return { key: item.getAttribute('data-msg-key') || '', offset: rect.top - containerRect.top }
    }
  }
  // Fallback: no visible message — remember the container position itself
  return { key: '', offset: 0 }
}

function restoreAnchor(el, anchor) {
  if (anchor.key) {
    const items = el.querySelectorAll('.chat-messages-list > .chat-message')
    const containerRect = el.getBoundingClientRect() // loop-invariant: read once
    for (const item of items) {
      if (item.getAttribute('data-msg-key') === anchor.key) {
        const rect = item.getBoundingClientRect()
        const desiredTop = containerRect.top + anchor.offset
        el.scrollTop += rect.top - desiredTop
        return
      }
    }
  }
  // Fallback: anchor message gone — preserve relative position by restoring
  // the previous scrollTop-delta (same idea as handleLoadMore).
  if (el.__prevScrollHeight && el.__prevScrollTop != null) {
    const delta = el.scrollHeight - el.__prevScrollHeight
    el.scrollTop = Math.max(0, el.__prevScrollTop + delta)
  }
  delete el.__prevScrollHeight
  delete el.__prevScrollTop
}

/**
 * Put the viewport back where the user left `sid`.
 *
 * Deliberately does NOT clamp to the current maxScroll: a restored session may
 * still be loading older history / images / Mermaid, so the content is shorter
 * than it was and clamping would silently land at the top. Instead it retries
 * on the next frame (up to MAX_RESTORE_TRIES) until the content is tall enough,
 * then falls back to pixels, then to the saved ratio if the anchor message is
 * gone (truncated / deleted).
 */
function applyRestore(sid, entry) {
  const attempt = (tries) => {
    const el = messagesRef.value
    // The user switched away again mid-restore → abandon, they are elsewhere.
    if (!el || props.currentSessionId !== sid) return
    // The session started streaming, or new messages arrived while the restore
    // was retrying: the newest content is the point now — drop the stale
    // reading position and follow the bottom (issue #870).
    if (isRestoreStale(entry)) {
      clearChatScrollPosition(sid)
      scrollToBottom(true)
      return
    }
    // The user took the viewport back while the restore was still retrying
    // (the chain runs up to MAX_RESTORE_TRIES frames, ~1s of layout settling).
    // Writing scrollTop now would yank them from wherever they just scrolled
    // to back to the saved position. Their gesture is the newer intent.
    if (isUserScrolling(buildScrollState())) {
      return
    }
    const max = el.scrollHeight - el.clientHeight
    if (max <= 0 || (tries < MAX_RESTORE_TRIES && entry.scrollTop > max)) {
      if (tries < MAX_RESTORE_TRIES) {
        requestAnimationFrame(() => attempt(tries + 1))
        return
      }
    }
    let ok = false
    if (entry.anchorKey) {
      const items = el.querySelectorAll('.chat-messages-list > .chat-message')
      const rect0 = el.getBoundingClientRect()
      for (const it of items) {
        if (it.getAttribute('data-msg-key') === entry.anchorKey) {
          // Land on the saved pixel first, then nudge the anchor message back
          // to the offset it had in the viewport when the user left.
          el.scrollTop = Math.min(entry.scrollTop, Math.max(0, max))
          const rect = it.getBoundingClientRect()
          el.scrollTop += rect.top - (rect0.top + entry.anchorOffset)
          ok = true
          break
        }
      }
    }
    if (!ok) {
      // Anchor message gone → pixels, then the ratio when the content height
      // changed (lazy-loaded history).
      el.scrollTop = entry.scrollTop <= max ? entry.scrollTop : Math.round(entry.ratio * max)
    }
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight
    const away = dist > NEAR_BOTTOM_PX
    isAtBottom.value = !away
    // Restoring into the middle parks the viewport without declaring a user
    // intent. The hold blocks async settling / render-flush pins; the next real
    // output or a user gesture releases it (see the messages watcher and
    // handleScroll). Putting it on userLeftBottom would leave the reader
    // parked forever — the "restored then AI keeps writing but never follows"
    // defect.
    userLeftBottom = false
    restoreHold = away
    setProgrammatic(false)
    if (away) {
      // Surface the existing DOWN FAB group (jump-to-bottom + next message).
      // That group — not the up one — is the "you are not at the latest reply"
      // affordance, so a restored position already has the jump-to-bottom
      // control without any new UI.
      restoredAwayFromBottom = true
      restoredTailId = tailIdOf(props.messages)
      showDownFabHint()
    } else {
      restoredAwayFromBottom = false
      restoredTailId = ''
    }
  }
  attempt(0)
}

/**
 * Show the jump-to-bottom FAB for a while. Used when the viewport is knowingly
 * NOT at the latest reply (restore landed mid-list, or new messages arrived
 * while the user reads history) — the down group is the existing affordance for
 * exactly that, so no extra hint UI is needed.
 */
function showDownFabHint() {
  scrolledUp.value = false
  clearTimeout(scrollUpTimer)
  scrolledDown.value = true
  clearTimeout(scrollDownTimer)
  scrollDownTimer = setTimeout(() => { scrolledDown.value = false }, SCROLL_BUTTON_HIDE_DELAY)
}

watch(() => props.messages, (newMsgs, oldMsgs) => {
  const el = messagesRef.value
  if (!el || !newMsgs || newMsgs.length === 0) return

  // Session switch restore: the incoming history has just landed. Runs before
  // the "no previous messages" guard below because a switch always arrives as
  // an empty → full transition.
  if (pendingRestoreSessionId === props.currentSessionId) {
    const sid = pendingRestoreSessionId
    pendingRestoreSessionId = null
    const entry = getChatScrollPosition(sid)
    if (entry) {
      if (isRestoreStale(entry)) {
        clearChatScrollPosition(sid)
        scrollToBottom(true)
        return
      }
      nextTick(() => { requestAnimationFrame(() => applyRestore(sid, entry)) })
      return
    }
  }

  // A real new output row at the tail (not a prepend — the tail id stays the
  // same when older history is prepended) ends the temporary restore hold and
  // resumes follow. Once the user has taken over and scrolled away, the same
  // event instead re-shows the jump-to-bottom FAB (it auto-hides).
  //
  // An empty tail id means the newest row is a transient bubble with no
  // identity yet — comparing '' against the remembered id would fire, then fire
  // AGAIN when that bubble adopts its DB id. Wait for a real identity.
  const tailId = tailIdOf(newMsgs)
  const oldTail = oldMsgs && oldMsgs.length ? oldMsgs[oldMsgs.length - 1] : null
  const newTail = newMsgs[newMsgs.length - 1]
  if (tailId !== '' && tailId !== restoredTailId && (restoreHold || restoredAwayFromBottom)) {
    restoredTailId = tailId
    if (restoreHold) {
      restoreHold = false
      restoredAwayFromBottom = false
      nextTick(() => scrollToBottom(false))
    } else {
      showDownFabHint()
    }
  }

  // A new streaming turn does not inherit a "reading history" pause from the
  // previous turn — otherwise scrolling up once would stop follow forever.
  // Within the same turn the pause is preserved (tail streaming stays true).
  if (oldTail && newTail?.streaming === true && !oldTail.streaming) {
    resumeFollowForNewTurn()
  }

  // Session switches always force-scroll to the bottom; this watcher only
  // anchors the viewport when the message array is replaced (loadHistory /
  // prepend) while the user is NOT at the bottom — keep the first visible
  // message in place instead of letting the browser's scrollTop clamping jump.
  if (!oldMsgs || oldMsgs.length === 0) return
  // A programmatic scroll already owns the viewport, and compensating for the
  // prepend would FIGHT it: writing scrollTop cancels the in-flight smooth
  // animation. The concrete symptom was "scroll to top" stopping back where it
  // started — the top-band prefetch prepends a page while the animation runs,
  // and the anchor correction then pushes scrollTop down by exactly that page.
  // Nothing to preserve here either: the animation is heading for a known
  // offset, not trying to hold a message still.
  if (programmaticScrolling) return
  if (el.scrollHeight - el.scrollTop - el.clientHeight <= NEAR_BOTTOM_PX) return // at bottom → let scrollToBottom pin
  el.__prevScrollHeight = el.scrollHeight
  el.__prevScrollTop = el.scrollTop
  scrollAnchor = captureAnchor(el)
  nextTick(() => {
    if (!scrollAnchor || !messagesRef.value) return
    restoreAnchor(messagesRef.value, scrollAnchor)
    scrollAnchor = null
  })
})

defineExpose({
  scrollToBottom,
  scrollToTop,
  scrollToPreviousMessage,
  scrollToNextMessage,
  scrollToBottomSmooth,
  scrollToMessage: scrollToMessageUserMsg,
  // Paging variant: walks older history until the target message exists, and
  // reports whether it got there. External navigation (a session-search hit
  // whose message predates the loaded window) must use this — scrollToMessage
  // only searches what is already loaded and silently does nothing otherwise.
  jumpToUserMessage,
  messagesRef,
  savePositionNow,
  isAtBottom: () => isAtBottom.value,
  // Whether the view should stay pinned to the bottom: the user has NOT
  // deliberately scrolled away (userLeftBottom). Unlike isAtBottom — which is
  // a live-geometry flag that can briefly read false while content is still
  // rendering after a pin — this only reflects user intent, so async render
  // flush / lazy-load growth must keep re-pinning when it is true.
  shouldStayPinned: () => !userLeftBottom && !restoreHold,
  scrolledUp,
  scrolledDown,
  closeUserMsgIndex,
  toggleUserMsgIndex,
  closeCodePreview: () => codeLinkPreview.close(),
  // ── Navigation rail data ──
  // The rail lives in the PANEL, not here, because it must span the panel's
  // full height (down past the message scroller to the input island). These
  // accessors let the panel render it from the very same index rows, so the
  // rail and the conversation-index drawer can never disagree.
  userMsgIndexList,
  // A computed, not a getter: the panel renders this, so it must be a tracked
  // dependency. A plain function would freeze at whatever the id was when the
  // panel last rendered for an unrelated reason.
  railActiveId: nearestRailMsgId,
  // Whether the viewport is pinned to the latest reply. The rail needs it to
  // decide who owns the "you are here" mark while a turn is in flight: at the
  // bottom the reader is watching the reply being written (so the pending slot
  // is where they are), but as soon as they scroll up to read history the mark
  // must follow them instead of staying welded to the tail.
  railAtBottom: isAtBottom,
  getRailSpeakerResolver: () => resolveIndexSpeaker,
  getBtwAnchorLookup: () => hasBtwAnchor,
  getMessagesEl,
  // The rail's pending slot has no index row, so this targets the streaming
  // bubble by its own marker instead of "scroll to the bottom": while a reply is
  // growing, the bottom keeps moving and a smooth bottom-scroll can be overtaken
  // by the next chunk. Scrolling to the element itself lands where the reader
  // asked, and the follow-pin resumes on its own afterwards.
  scrollToGenerating: () => scrollToStreamingMessage(),
})
</script>

<style scoped>
/* Wrapper: positioning context for floating scroll buttons */
.chat-messages-wrapper {
  flex: 1;
  position: relative;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.chat-messages {
  flex: 1;
  overflow-y: auto;
  /* Vertical rhythm, plus the chat reading measure as horizontal PADDING.
     Padding, not margin: the scroll container itself must keep the pane's full
     width so its scrollbar is painted at the SESSION AREA's right edge. With
     `margin-inline` the whole box narrowed and the bar moved inwards, ending up
     glued to the message column — the bar belongs to the pane, not to the
     column.

     Percentage padding resolves against the containing block (the pane), so the
     START edge lands on the composer's. The END side additionally subtracts
     --chat-scrollbar-lane: a classic scrollbar takes its width out of this
     element's layout box, so without that the content box would end one
     bar-width short and the message column's right edge would sit 10px left of
     the composer island's (reported as "the messages and the input box are not
     aligned"). The token is 0 on engines whose bar takes no layout width, so
     Firefox is untouched. On a pane narrower than the measure the inset is 0
     and both sides collapse to 0 / the lane — the area stays flush as before. */
  padding: var(--space-6) max(0px, var(--chat-content-inset) - var(--chat-scrollbar-lane)) var(--space-6) var(--chat-content-inset);
  /* Reserve the bar's lane up front, so the column's right edge does not move
     when a conversation first grows past one screen. Chromium and Firefox both
     honour this; WebKit reports support but only reserves once the content
     actually overflows (measured), so a short thread there stays 10px wider —
     the one engine where the two columns can still disagree, and only until the
     first scrollbar appears. */
  scrollbar-gutter: stable;
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

/* 只读壳（定时任务执行）的消息区底色（docs/plans/2026-12-27-session-readonly-shell-design.md 第 7 节）：
   定时任务执行靠**纯色淡底**区分：主题强调色 8% 混底（12% 太浓，6% 看不出），不带纹理。
   归档会话不铺消息区背景——它的 45° 斜纹铺在消息气泡与系统行上（ChatMessageItem.vue）。 */
.chat-readonly-shell[data-readonly-mode="scheduled"] .chat-messages {
  background-color: color-mix(in srgb, var(--accent-color, #4a90d9) 8%, var(--bg-primary));
}

/* Message list container.
   No horizontal inset of its own: the reading measure comes from the
   scroller's padding above, so the list is exactly the 900 measure wide on a
   wide pane and stays flush to both edges on a narrower one. */
.chat-messages-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-8);
}

/* Only top-level message prose, not nested tool output, metadata, or other
   RichTextBlock consumers. Markdown headings and code set explicit sizes. */
.chat-messages-list :deep(.msg-content-wrapper > .content-blocks > :is(.md-seg, .at-command-rest)),
.chat-messages-list :deep(.msg-content-wrapper > .content-blocks > .md-seg :is(h3, code)) {
  font-size: calc(var(--font-size-md) * var(--chat-font-scale, 1));
}

.chat-messages-list :deep(.msg-content-wrapper > .content-blocks > .md-seg h1) {
  font-size: calc(var(--font-size-2xl) * var(--chat-font-scale, 1));
}

.chat-messages-list :deep(.msg-content-wrapper > .content-blocks > .md-seg h2) {
  font-size: calc(var(--font-size-lg) * var(--chat-font-scale, 1));
}

/* Empty transcript: the list has no rows, so it can take the scroll area's
   height and let the shared empty state centre itself. Without this the block
   is content-height and hugs the top of the pane (which is what it used to do).
   Only applied when there is nothing to show — with messages the list must stay
   content-sized or the scroll container would clip it. */
.chat-messages-list.is-empty {
  flex: 1;
}

/* ── /btw anchor ──
   A small pill marking "here I asked a side question". It is a sibling of the
   message rows (a direct child of .chat-messages-list), so it participates in
   the list's flex gap and inherits its own row. align-self keeps it hugging the
   start edge rather than stretching like the message rows. */
.btw-anchor {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  align-self: flex-start;
  /* The message list itself has no horizontal padding (messages carry their own
     inset inside .chat-message), so without this the pill would sit flush
     against the panel edge. Match the plan panel's scroll body inset
     (TaskListPage .task-list-body uses var(--space-4)) so the anchor lines up
     with that panel's content. */
  margin-left: var(--space-4);
  /* Pull up into the gap the list adds before the NEXT message, so the anchor
     reads as attached to the message above it rather than floating between. */
  margin-top: calc(var(--space-8) * -1 + var(--space-3));
  padding: var(--space-1) var(--space-4);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-full, 999px);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: 1.6;
  cursor: pointer;
  transition: color var(--duration-fast) ease, border-color var(--duration-fast) ease;
}

.btw-anchor:hover,
.btw-anchor:focus-visible {
  color: var(--accent-color, #0066cc);
  border-color: var(--accent-color, #0066cc);
}

/* The "asked before any message" anchor has no message above it, so it keeps
   the list's normal top gap. */
.btw-anchor-top {
  margin-top: 0;
}

/* RTL flips the reading edge: the inset must follow it. */
[dir='rtl'] .btw-anchor {
  margin-left: 0;
  margin-right: var(--space-4);
}

.btw-anchor-count {
  min-width: calc(16 * var(--dp));
  padding: 0 var(--space-1);
  border-radius: var(--radius-full, 999px);
  background: var(--accent-color, #0066cc);
  color: #fff;
  font-size: var(--font-size-xs);
  text-align: center;
}

/* In-progress: the question was just asked and is still being answered. The
   wait is shown HERE (not in the composer) so the input stays usable. A solid
   accent border reads as "active" next to the dashed resting state. */
.btw-anchor--pending {
  border-style: solid;
  border-color: var(--accent-color, #0066cc);
  color: var(--accent-color, #0066cc);
}

.btw-anchor-spinner {
  flex-shrink: 0;
}

/* The agent/group detail under the shared empty state's title. It is the
   description slot, so it is a plain centred stack — the card surface the old
   welcome used is gone (the empty state is one shape across the app now). */
.group-welcome {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-4);
}

.group-welcome-hint {
  font-size: var(--font-size-md);
  color: var(--text-secondary);
  line-height: var(--line-height-snug);
}

/* "You are the only member" — an advisory inside the group empty state, so it
   reads as a quieter sibling of the mode hint above it rather than as an error
   (the group is valid; it just has nobody else in it). */
.group-welcome-solo {
  font-size: var(--font-size-sm);
  color: var(--color-orange, #d97706);
  line-height: var(--line-height-snug);
}

.group-welcome-tips {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  /* The block above is centred; bullet text reads better left-aligned. */
  text-align: left;
  max-width: calc(300 * var(--dp));
}

.group-welcome-tips li {
  position: relative;
  padding-left: var(--space-6);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-snug);
}

.group-welcome-tips li::before {
  content: '';
  position: absolute;
  left: calc(3 * var(--dp));
  top: 0.55em;
  width: calc(3 * var(--dp));
  height: calc(3 * var(--dp));
  border-radius: 50%;
  background: currentColor;
  opacity: var(--opacity-muted);
}

/* No agents empty state: the action uses the shared `.fbtn` pill, so nothing
   local to declare here. */

/* Lazy load feedback area — floating pill pinned to the top of the message
   area. Sits above the scroll container (absolute, no layout footprint) so
   it never scrolls with the message flow and never pushes messages down. */
.chat-load-area {
  position: absolute;
  top: calc(8 * var(--dp));
  left: 0;
  right: 0;
  display: flex;
  justify-content: center;
  z-index: 5;
  pointer-events: none;
}

.chat-load-more,
.chat-load-hint,
.chat-load-done {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  padding: calc(5 * var(--dp)) var(--space-6);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  /* Nearly opaque instead of translucent+blurred: `backdrop-filter` forces
     this pill onto its own compositing layer, and the "all messages loaded"
     pill appears and disappears ~2s after opening a session while the list is
     being re-composited. That was the original trigger of the message-to-
     message phantom-text ghost. It lives inside the single chat-panel
     compositing boundary (ChatPanelContent.vue) and must NOT be a layer of its
     own. 96% is visually indistinguishable over the message background and
     costs no layer. Do not reintroduce `backdrop-filter` here. */
  background: color-mix(in srgb, var(--bg-primary) 96%, transparent);
  border: 1px solid var(--border-color, rgba(128, 128, 128, 0.35));
  border-radius: var(--radius-full);
  box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.12);
  pointer-events: auto;
}

.chat-load-hint {
  cursor: pointer;
  transition: color var(--duration-base), opacity var(--duration-base), background var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}

.chat-load-hint:active {
  opacity: var(--opacity-muted);
}

@media (hover: hover) {
  .chat-load-hint:hover {
    color: var(--text-primary);
  }
}

/* "All messages loaded" shares the exact same visual style as the
 * "N older messages" hint — only the content differs. */

/* Transition for load hint switching */
.load-hint-fade-enter-active {
  transition: opacity var(--duration-slow) ease-out;
}
.load-hint-fade-leave-active {
  transition: opacity var(--duration-base) ease-in;
}
.load-hint-fade-enter-from,
.load-hint-fade-leave-to {
  opacity: 0;
}


/* ── Bottom dock: streaming pill + direction FABs share one row ── */
.chat-bottom-dock {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 3;
  display: flex;
  justify-content: center;
  padding: var(--space-3) 0;
  pointer-events: none;
}

/* Middle column is `auto` with `1fr` on both sides, so the pill is exactly
   centred whatever its label width; the FABs start just right of it. */
.dock-row {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  column-gap: calc(10 * var(--dp));
  align-items: center;
  width: 100%;
}

.scroll-fab-group {
  grid-column: 3;
  justify-self: start;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  pointer-events: none;
}

/* No pill: the FABs are alone in the dock and must stay centred. */
.dock-row:not(.has-pill) .scroll-fab-group {
  grid-column: 2;
  justify-self: center;
}

/* ── "Still writing below" pill ── */
.stream-pill {
  grid-column: 2;
  justify-self: center;
  pointer-events: auto;
  display: inline-flex;
  align-items: center;
  gap: calc(9 * var(--dp));
  padding: calc(7 * var(--dp)) calc(9 * var(--dp)) calc(7 * var(--dp)) calc(13 * var(--dp));
  border: 1px solid var(--border-color, rgba(128, 128, 128, 0.35));
  border-radius: 999px;
  background: var(--bg-primary);
  color: var(--text-primary);
  font: inherit;
  font-size: var(--font-size-sm);
  line-height: 1;
  box-shadow: var(--shadow-md);
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
  transition: border-color var(--duration-base), background var(--duration-base);
}

.stream-pill-label {
  white-space: nowrap;
}

/* The animation only decorates the label: the text alone says "still writing",
   so the pill stays readable if the bars are stopped. */
.stream-pill-eq {
  display: inline-flex;
  align-items: flex-end;
  gap: calc(2 * var(--dp));
  height: calc(11 * var(--dp));
}

.stream-pill-eq i {
  display: block;
  width: calc(2.5 * var(--dp));
  height: 100%;
  border-radius: calc(2 * var(--dp));
  background: var(--accent-color);
  transform-origin: bottom;
  animation: stream-pill-eq 1.05s ease-in-out infinite;
}

.stream-pill-eq i:nth-child(2) { animation-delay: 0.16s; }
.stream-pill-eq i:nth-child(3) { animation-delay: 0.32s; }

@keyframes stream-pill-eq {
  0%, 100% { transform: scaleY(0.35); }
  50% { transform: scaleY(1); }
}

.stream-pill-chev {
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  border-radius: 50%;
  display: grid;
  place-items: center;
  flex: none;
  background: var(--bg-tertiary);
  color: var(--accent-color);
}

.stream-pill:focus-visible {
  outline: 2px solid var(--focus-ring, var(--accent-color));
  outline-offset: 2px;
}

.stream-pill:active {
  transform: scale(0.97);
}

@media (hover: hover) {
  .stream-pill:hover {
    border-color: var(--accent-color);
  }
}

.stream-pill-enter-active {
  transition: opacity 0.2s ease-out, transform 0.32s cubic-bezier(0.34, 1.56, 0.64, 1);
}

.stream-pill-leave-active {
  transition: opacity var(--duration-base) ease-in, transform var(--duration-base) ease-in;
}

.stream-pill-enter-from,
.stream-pill-leave-to {
  opacity: 0;
  transform: translateY(calc(14 * var(--dp))) scale(0.94);
}

.scroll-fab-dir {
  display: flex;
  align-items: center;
  gap: var(--space-6);
}

/* Direction swap transition (out-in) */
.scroll-fab-swap-enter-active {
  transition: opacity var(--duration-base) ease-out, transform var(--duration-base) ease-out;
}

.scroll-fab-swap-leave-active {
  transition: opacity var(--duration-fast) ease-in, transform var(--duration-fast) ease-in;
}

.scroll-fab-swap-enter-from {
  opacity: 0;
  transform: translateY(calc(6 * var(--dp)));
}

.scroll-fab-swap-leave-to {
  opacity: 0;
  transform: translateY(calc(-6 * var(--dp)));
}

.scroll-fab-round {
  pointer-events: auto;
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(30 * var(--dp));
  height: calc(30 * var(--dp));
  background: var(--bg-primary);
  color: var(--text-secondary);
  border: 1px solid var(--border-color, rgba(128, 128, 128, 0.35));
  border-radius: 50%;
  cursor: pointer;
  box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.18);
  opacity: 1;
  transition: background var(--duration-base), color var(--duration-base), transform var(--duration-base), border-color var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}

.scroll-fab-round:focus-visible {
  background: var(--bg-tertiary);
}

.scroll-fab-round:not(:disabled):active {
  transform: scale(0.94);
}

.scroll-fab-round:active {
  transform: scale(0.93);
}

@media (hover: hover) {
  .scroll-fab-round:hover {
    background: var(--bg-tertiary);
    color: var(--accent-color);
    border-color: var(--accent-color);
  }
}

.scroll-fab-enter-active {
  transition: opacity 0.25s ease-out, transform 0.25s cubic-bezier(0.34, 1.56, 0.64, 1);
}
.scroll-fab-leave-active {
  transition: opacity var(--duration-slow) ease-in, transform var(--duration-slow) ease-in;
}
.scroll-fab-group.scroll-fab-enter-from {
  opacity: 0;
  transform: translateY(calc(16 * var(--dp))) scale(0.9);
}
.scroll-fab-group.scroll-fab-leave-to {
  opacity: 0;
  transform: translateY(calc(10 * var(--dp))) scale(0.9);
}

/* ── Message highlight flash ──
   Message jumps (message index / prev / next / Ctrl+↑↓) flash the whole
   bubble's BACKGROUND with the theme accent tint — the text color is left
   untouched (only `background-color` animates, which always paints beneath
   the text, so user-bubble white text and assistant text never change). Each
   bubble role mixes the accent over its own resting theme background
   (user: --user-msg-color / assistant: --bg-tertiary); the animation pulses
   once and fades out, then the class removal restores the base rule.
   The highlight class lands on the .chat-message ROW, but the background now
   lives on the .msg-card bubble — so the animation is anchored there (and the
   row itself stays transparent).
   Timing mirrors the canonical `line-flash` (assets/code-viewer.css) via
   --flash-duration (0.7s) — keep in sync with LINE_FLASH_MS in
   web/src/utils/domFlash.ts. */
:deep(.chat-message.user.chat-message-highlight .msg-card) {
  --msg-base-bg: var(--user-msg-color);
  animation: msg-highlight-flash var(--flash-duration, 0.7s) ease-out 1;
}
:deep(.chat-message.assistant.chat-message-highlight .msg-card) {
  --msg-base-bg: var(--bg-tertiary);
  animation: msg-highlight-flash var(--flash-duration, 0.7s) ease-out 1;
}

@keyframes msg-highlight-flash {
  0%, 100% { background-color: var(--msg-base-bg); }
  14%      { background-color: color-mix(in srgb, var(--accent-color) 65%, var(--msg-base-bg)); }
  45%      { background-color: color-mix(in srgb, var(--accent-color) 35%, var(--msg-base-bg)); }
}

/* Reduced motion: no animation — show a brief static accent tint instead.
   The JS side (flashElement in domFlash) removes the class after
   REDUCED_FLASH_MS so the highlight never sticks. Each role mixes the accent
   over its own resting bubble background. */
@media (prefers-reduced-motion: reduce) {
  :deep(.chat-message.user.chat-message-highlight .msg-card) {
    animation: none !important;
    background-color: color-mix(in srgb, var(--accent-color) 65%, var(--user-msg-color));
  }
  :deep(.chat-message.assistant.chat-message-highlight .msg-card) {
    animation: none !important;
    background-color: color-mix(in srgb, var(--accent-color) 35%, var(--bg-tertiary));
  }
}
</style>
