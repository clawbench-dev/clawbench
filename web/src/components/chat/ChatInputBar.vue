<template>
  <div class="chat-input-wrapper" ref="rootRef">
    <!-- 工作流运行会话：只有「点进某个节点」的节点视图才当普通单聊用——那里
         的输入区与单聊一致（工具栏、模型/模式/思考强度/上下文用量、/ # @
         补全、附件、定时、语音、总结、分享、ACP 同步）；仍在整条运行全景时
         （nodeView=false）没有可对话的目标，整块动作区隐藏。
         节点视图里继续屏蔽的只有：归档 / 彻底删除（会结束运行）、巡航开关
         （节点轮用的是工作流自己的交互式/无人值守）、分叉/回退（消息级，见
         hideSessionActions）。 -->
    <div v-if="showComposerChrome" class="chat-composer-actions">
    <!-- Primary session actions: the two most-used buttons, lifted out of the
         icon row into labelled pills so they read at a glance (which one creates
         a session, which one lists them). On a coarse pointer the labels drop
         and the pills become squares — a phone row has no room for words.

         The session-list pill disappears while the pinned sidebar is open on a
         wide screen: the list is already on screen, so a button that opens it
         would be pointing at itself. Narrow screens have no sidebar (they use
         the drawer), so the pill always stays there. -->
    <div class="chat-primary-actions">
      <button
        v-if="!sessionListPinned"
        class="chat-action-btn chat-primary-pill"
        data-action="session"
        :class="{ 'has-unread': chatUnreadCount > 0, 'has-running': chatRunning }"
        @click="$emit('open-session-tab', 'sessions')"
        :title="t('chat.actions.actionSession')"
        :aria-label="t('chat.actions.actionSession')"
      >
        <List :size="14" />
        <span class="chat-primary-pill-label">{{ t('chat.actions.actionSession') }}</span>
      </button>
      <button
        class="chat-action-btn chat-primary-pill chat-primary-pill--create"
        data-action="create-session"
        @click="handleCreateClick"
        @contextmenu.prevent="emit('create-session')"
        :title="t('chat.actions.actionCreate')"
        :aria-label="t('chat.actions.actionCreate')"
      >
        <Plus :size="14" />
        <span class="chat-primary-pill-label">{{ t('chat.actions.actionCreate') }}</span>
      </button>
    </div>
    <!-- Top action bar (above input box) -->
    <ActionBar class="chat-top-actions" ref="actionBarRef" mode="menu" v-tip>
      <button class="chat-action-btn"
        data-action="session-search"
        @click="$emit('open-session-search')"
        :title="t('chat.actions.actionSearch')">
        <Search :size="14" />
      </button>
      <button class="chat-action-btn"
        data-action="jump-to-message"
        @click="$emit('open-user-msg-index')"
        :title="t('chat.actions.actionJump')">
        <MessagesSquare :size="14" />
      </button>
      <!-- "Ask by the way": a side question answered from this conversation's
           snapshot, without sending it to the agent or touching the transcript.
           It sits on the everyday action row (rather than only during a reply)
           because the question is just as useful after a finished answer ("what
           did that paragraph mean?"). Hidden on a workflow run session — its
           timeline is an aggregation of node sessions, so a side question has
           nowhere to belong (the API refuses it too). -->
      <button class="chat-action-btn btw-entry-btn"
        data-action="btw"
        :disabled="!effectiveSessionId"
        @click="askByTheWay"
        :title="effectiveSessionId ? t('chat.btw.quickEntry') : t('chat.btw.quickEntryNoSession')"
        :aria-label="t('chat.btw.quickEntry')">
        <MessageCircleQuestion :size="14" />
      </button>
      <!-- Archive is the destructive/terminal action on the session, so it is
           separated from the navigation buttons that precede it. Hidden on a
           workflow run session: archiving it ends the run behind the canvas's
           back (server refuses it too). -->
      <button v-if="showDestructiveActions" class="chat-action-btn chat-action-btn-archive" :class="{ disabled: !effectiveSessionId }"
        @click="handleArchive"
        :title="effectiveSessionId ? t('chat.actions.archiveCurrentSession') : t('chat.actions.noSessionToArchive')">
        <Archive :size="14" />
      </button>
      <button class="chat-action-btn auto-speech-btn" :class="{ active: autoSpeechEnabled }"
        @click="toggleAutoSpeechWithToast"
        :title="t('chat.actions.autoSpeech')">
        <Volume2 :size="14" />
      </button>
      <!-- Continuous conversation mode: keep the microphone open, send on a
           trigger word or a pause, and resume listening once the reply has been
           read out. Sits next to auto-speech because the two are used together
           (the loop waits for the read-aloud to finish).

           Idle icon is a conversation bubble, not a muted microphone: MicOff
           reads as "microphone is off", which is the opposite of what pressing
           this button does. Hidden on a workflow run session: it sends through
           the ordinary chat path, which a run session does not take. -->
      <button class="chat-action-btn free-dialog-btn" :class="['active-flag-' + freeDialogPhase, { active: freeDialogPhase !== 'idle' }]"
        data-action="free-dialog"
        :disabled="!effectiveSessionId"
        @click="$emit('toggle-free-dialog')"
        :title="freeDialogTitle">
        <LoadingIndicator v-if="freeDialogPhase === 'thinking'" size="sm" inline />
        <Mic v-else-if="freeDialogPhase === 'listening'" :size="14" class="free-dialog-mic" />
        <AudioLines v-else-if="freeDialogPhase === 'speaking'" :size="14" />
        <MessageCircleMore v-else :size="14" />
      </button>
      <RefreshButton v-if="effectiveSessionId" data-action="refresh-session" class="chat-action-btn" :loading="refreshingSession" :title="t('chat.actions.actionRefresh')" @click="$emit('refresh-session')">
      </RefreshButton>
      <!-- 总结经验 (summarize this conversation through the self-improvement
           loop). Hidden entirely when the feature is off or no model is bound:
           unlike the dock tab — which stays visible with a "not enabled, go to
           settings" banner — this is an action, and an action that can only
           fail has no business sitting on the everyday row.

           Allowed while the session is running: the pass reads the messages
           already stored, so a reply still streaming is simply not part of it.

           It does NOT page through this project's archived sessions — that is
           「现在处理一遍」 in the self-improvement panel, a different question. -->
      <button v-if="showSummarizeBtn" class="chat-action-btn summarize-btn"
        data-action="summarize-session"
        :disabled="!effectiveSessionId || summarizing"
        @click="summarizeCurrentSession"
        :title="effectiveSessionId ? t('chat.actions.summarizeSession') : t('chat.actions.summarizeNoSession')"
        :data-tip="effectiveSessionId ? t('chat.actions.summarizeSessionHint') : t('chat.actions.summarizeNoSession')"
        :aria-label="t('chat.actions.summarizeSession')">
        <LoadingIndicator v-if="summarizing" size="sm" inline />
        <Lightbulb v-else :size="14" />
      </button>
      <!-- Share and ACP sync are the two least-used actions here, so they sit at
           the tail: in menu mode these are the first to drop into the overflow
           menu when the row runs out of width. -->
      <button v-if="shareAllowed" data-action="share-session" class="chat-action-btn" :class="{ disabled: !effectiveSessionId }"
        @click="handleShare"
        :title="effectiveSessionId ? t('chat.actions.shareSession') : t('chat.actions.noSessionToShare')">
        <MessageSquareShare :size="14" />
      </button>
      <button
        v-if="isACP && !isGroupSession"
        class="chat-action-btn acp-sync-btn"
        :class="{ disabled: acpSyncDisabled }"
        :disabled="acpSyncDisabled"
        @click="!acpSyncDisabled && $emit('sync-acp-session')"
        :title="acpSyncTitle"
        :aria-label="t('chat.actions.actionSync')"
      >
        <LoadingIndicator v-if="props.acpSyncing" size="sm" inline />
        <ArrowRightLeft v-else :size="14" :stroke-width="1.5" />
      </button>
      <!-- Remove (彻底删除会话) closes the row: it is the one destructive button
           here, so it stays away from the everyday toggles and is the first to
           fold into the overflow menu on a narrow row. Only rendered when there
           is a session to remove — unlike archive, a disabled trash can has no
           meaning. `is-danger` paints it with `--color-red` from the shared
           recipe in css/components.css, so it cannot drift to another red. -->
      <button v-if="showDestructiveActions && effectiveSessionId" class="chat-action-btn is-danger"
        @click="handleDestroy"
        :title="t('chat.actions.destroyCurrentSession')"
        :aria-label="t('chat.actions.destroyCurrentSession')">
        <Trash2 :size="14" />
      </button>
    </ActionBar>
    </div>
    <!-- Free-dialog status strip: what the microphone is hearing right now.
         Without it the mode is a black box — the transcript was collected but
         never shown, so "did it hear me?" could only be answered by waiting to
         see whether a message went out. One line: the live transcript while
         listening, otherwise what the loop is doing. -->
    <div v-if="freeDialogPhase !== 'idle'" class="free-dialog-slot" data-role="free-dialog-strip">
      <div class="free-dialog-strip">
        <span class="free-dialog-dot" :class="'is-' + freeDialogPhase" aria-hidden="true"></span>
        <span class="free-dialog-text" :class="{ 'is-hint': !freeDialogTranscript }">
          {{ freeDialogTranscript || freeDialogHint }}
        </span>
        <!-- What this conversation has cost so far: how much audio the
             recogniser has actually been handed since the mode started. Shown
             next to the transcript rather than inside it, because the transcript
             is two scrolling lines and a counter at the end of it would be
             scrolled out of view exactly when the user looks for it. -->
        <span v-if="freeDialogCapturedLabel" class="free-dialog-usage" data-role="free-dialog-usage">
          <Timer :size="12" aria-hidden="true" />
          <span>{{ freeDialogCapturedLabel }}</span>
        </span>
      </div>
    </div>
    <!-- Conversation recommendation banner (推荐回复) — sits above the input box so it never steals input space.
         Two elements, two motions: the outer slot owns the height collapse (so retiring the banner doesn't
         jolt the message area) while the inner chip owns the accept flight into the input box. Putting both
         on one element would make the collapse pull up while the flight pushes down.
         Hidden on a workflow run session: it is generated for ordinary chat replies and would fill the box
         with a suggested message that the run's answer channel has no use for. -->
    <Transition name="recommend-slide">
      <div v-if="showRecommendationBanner && showComposerChrome" class="recommendation-slot">
        <div class="recommendation-chip" :class="{ accepted: recommendationAccepting }">
          <Sparkles :size="13" :stroke-width="1.5" class="recommendation-icon" />
          <span class="recommendation-text" :class="{ expanded: recommendationExpanded }" @click="toggleRecommendationExpand" :title="recommendationExpanded ? t('tool.askUser.recommendationCollapse') : t('tool.askUser.recommendationExpand')">{{ displayedRecommendation }}</span>
          <button class="recommendation-accept" :class="{ accepted: recommendationAccepting }" :disabled="recommendationAccepting" @click.stop="acceptRecommendation" :title="recommendationAccepting ? t('tool.askUser.recommendationFilled') : t('tool.askUser.recommendationFill')">
            <Check v-if="recommendationAccepting" :size="12" :stroke-width="3" class="recommendation-accept-check" />
            {{ recommendationAccepting ? t('tool.askUser.recommendationFilled') : t('tool.askUser.recommendationFill') }}
          </button>
        </div>
      </div>
    </Transition>
    <!-- Input container -->
    <div class="chat-input-container" :class="{ 'accept-pulse': recommendationAccepting }">
      <!-- Paste overlay (dynamic feedback while uploading pasted files from clipboard) -->
      <Transition name="paste-fade">
        <div v-if="isPasteOver" class="paste-overlay">
          <LoadingIndicator class="paste-spinner" size="sm" inline />
          <span>{{ t('chat.attach.uploading') }}</span>
        </div>
      </Transition>
      <!-- Attachment tags (horizontal scrollable cards — quote + pending uploads + attached file refs).
           Wheel scrolls it sideways on PC: the scrollbar is hidden, so without this a plain
           mouse wheel over the strip scrolls the page instead. -->
      <div v-if="hasAttachmentTags" class="chat-attachment-tags" @wheel="onHorizontalWheel">
        <!-- Group member cards (@ cards). Each names a member the user wants to
             speak; the card may carry a PRIVATE note (密送) for that member
             alone. Rendered by a dedicated component so it never looks like a
             file/quote attachment (round avatar + proportional name + neutral
             surface vs. square icon + mono label + accent tint). -->
        <MentionCard
          v-for="mention in mentionItems"
          :key="mention.id"
          :mention="mention"
          :avatar="mention.memberAvatar || (mention.agentId ? getAgentAvatar(mention.agentId) : '')"
          removable
          @click="$emit('mention-click', mention)"
          @remove="$emit('remove-mention', mention.id)"
        />
        <!-- Staged quote cards (shared component — same card as a sent message) -->
        <QuoteCard
          v-for="quote in quoteItems"
          :key="quote.id"
          :quote="fromStagedQuote(quote)"
          removable
          @click="$emit('quote-click', quote)"
          @remove="$emit('remove-quote', quote.id)"
        />
        <!-- Attached file reference cards (shared component, includes pending uploads with local Blob preview) -->
        <AttachmentTags :files="attachedFiles" :pending-files="visiblePendingFiles" preview-on-hover @file-click="$emit('file-tag-click', $event)" @remove="handleRemoveAttached" @remove-pending="removeFile" />
      </div>
      <!-- Input row: attach + clear + textarea + stop + send -->
      <div class="chat-input-row">
        <div class="attach-menu-wrapper" ref="attachMenuRef">
          <!-- Always the paperclip. Voice status now lives in the global pill
               above the composer; swapping this button for a waveform made the
               attach action vanish exactly when the user was mid-dictation.
               Hidden on a workflow run session: node chat only carries plain
               text, so an attachment would be dropped silently. -->
          <button v-if="showAttachBtn" class="chat-attach-btn" @click.stop="toggleAttachMenu" :disabled="inputDisabled" :title="t('chat.actions.attachment')">
            <Paperclip :size="15" />
          </button>
        </div>
        <!-- Schedule send: next to the paperclip, where DingTalk puts it. It
             needs content to schedule, so it stays disabled while the box is
             empty instead of opening a picker that cannot do anything.
             Hidden on a workflow run session: the run row has no agent, so a
             timed message delivered later would just fail (server refuses too). -->
        <button
          v-if="showScheduleBtn"
          class="chat-schedule-btn"
          ref="scheduleBtnRef"
          type="button"
          :disabled="inputDisabled || !hasInputContent"
          :title="t('chat.schedule.buttonHint')"
          @click.stop="showScheduleMenu = !showScheduleMenu"
        >
          <Clock :size="15" />
        </button>
        <textarea class="chat-textarea"
          :key="inputEpoch"
          ref="textareaRef"
          data-voice-chat-input
          v-model="inputText"
          :disabled="inputDisabled"
          :placeholder="dynamicPlaceholder"
          :enterkeyhint="mobileEnterInsertsNewline ? 'enter' : 'send'"
          rows="1"
          @keydown="onTextareaKeydown"
          @paste="onPaste"
          @focus="onTextareaFocus"
          @blur="onTextareaBlur"
          @beforeinput="onRecoveryBeforeInput"
          @input="onRecoveryInput"
          @touchstart.passive="onTextareaTouchStart"
          @touchend="onTextareaTouchEnd"
          @touchcancel="onTextareaTouchCancel"
          ></textarea>
        <button v-if="!stopPrimed" class="chat-send-btn" ref="sendBtnRef" :class="{ queued: loading, shortcut: !hasInputContent }" @click.stop="handleSendClick" @pointerdown="onSendPointerDown" @pointerup="onSendPointerUp" @pointerleave="onSendPointerUp" @pointercancel="onSendPointerUp" :title="!hasInputContent ? t('chat.input.quickMenu') : loading ? t('chat.input.enqueue') : t('chat.input.send')">
          <!-- Empty input: green lightning (quick-menu shortcut) -->
          <Zap v-if="!hasInputContent" :size="15" />
          <!-- Queue mode: inbox with down arrow (enqueue) -->
          <Inbox v-else-if="loading" :size="15" />
          <!-- Normal mode: paper plane (send) -->
          <Send v-else :size="15" />
        </button>
        <button v-if="showStopBtn" ref="stopBtnRef" class="chat-stop-btn" :class="{ primed: stopPrimed, cancelling: cancelling }" @click="handleStopClick" :title="stopTitle" :disabled="cancelling">
          <LoadingIndicator v-if="cancelling" class="stop-spinner" size="sm" inline />
          <Square v-else :size="15" fill="currentColor" />
        </button>
        <!-- Group chat: one click opens the "who is speaking" menu instead of the
             old two-click confirm. Choosing a member stops only that speech. -->
        <ChatStopMenu
          v-model:show="stopMenuOpen"
          :target-element="stopBtnRef"
          :targets="stopTargets"
          @stop-member="(id) => emit('stop-member', id)"
          @stop-all="handleStopAll"
        />
      </div>
      <!-- Attachment picker (BottomSheet). Shared with the mail composer, so
           it lives under components/attach/ rather than components/chat/. -->
      <AttachmentPicker
        ref="attachDrawerRef"
        :open="attachDrawer.effectiveOpen.value"
        :current-file="currentFile?.path"
        :current-dir="currentDir"
        :attached-files="attachedFiles"
        @close="attachDrawer.close()"
        @add-attached="handleAttachFile"
        @remove-attached="handleRemoveAttached"
        @file-open="(entry) => emit('file-tag-click', entry)"
      />
      <!-- Teleported quick-send menu -->
      <PopupMenu v-model:show="showQuickMenu" :target-element="sendBtnRef" :max-width="quickMenuMaxWidth" :max-height="440" :menu-items-count="quickSendItems.length + 1">
        <div class="quick-send-title">{{ t('chat.quickSend.title') }}</div>
        <button v-for="item in quickSendItems" :key="item.id"
          class="quick-send-item"
          @click="handleQuickSendClick(item)"
        >
          <span class="qs-label">{{ item.label }}</span>
          <span class="qs-cmd" :title="item.command">{{ item.command }}</span>
          <span class="qs-inject-btn" role="button" tabindex="-1"
            :title="t('chat.quickSend.injectToInput')"
            @click.stop="handleQuickSendInject(item)"
          >
            <TextCursorInput :size="14" />
          </span>
        </button>
        <div class="quick-send-divider" />
        <button class="quick-send-item" @click="showQuickMenu = false; quickSendDrawer.open()">
          <Settings :size="14" /> {{ t('chat.quickSend.edit') }}
        </button>
      </PopupMenu>
      <!-- Schedule-send picker. Anchored to the clock button in the input row. -->
      <ScheduleSendPopover
        v-model:show="showScheduleMenu"
        :target-element="scheduleBtnRef"
        @confirm="handleScheduleConfirm"
      />
      <!-- Session settings drawer -->
      <SessionDrawer
        :open="settingsDrawer.effectiveOpen.value"
        :agent-id="effectiveAgentId"
        :target-session-id="inNodeView ? targetSessionId : ''"
        :initial-tab="settingsDrawerInitialTab"
        :token-rate="latestRate"
        @close="settingsDrawer.close()"
        @changed="onNodeSessionChanged"
        @switch-model="handleSwitchModel"
        @switch-thinking-effort="handleSwitchThinkingEffort"
        @switch-mode="handleSwitchMode"
        @switch-config-option="handleSwitchConfigOption"
      />
      <QuickSendDrawer :open="quickSendDrawer.effectiveOpen.value" @close="quickSendDrawer.close()" />
      <!-- Unified completion menus (shared component).
           Slash commands ("/" prefix) and @ file references share the same
           interaction + rendering; only the trigger parser, data source and
           select behaviour differ. -->
      <CompletionMenu
        :items="commandMenuItems"
        :active-index="commandMenuIndex"
        :show="showCommandMenu"
        :target-element="textareaRef"
        @select="handleCommandSelect"
        @update:show="onCommandMenuShowChange"
      />
      <CompletionMenu
        :items="fileMenuItems"
        :active-index="fileMenuIndex"
        :show="showFileMenu"
        :target-element="textareaRef"
        @select="handleFileSelect"
        @update:show="onFileMenuShowChange"
      />
      <!-- Skill menu ("#" prefix): lists every discovered skill and inserts
           "#name ". Kept separate from the "/" menu because a skill is not an
           executable command — it is an explicit request for the agent to read
           a SKILL.md — and because a "#" trigger cannot collide with the
           agent-provided slash commands. -->
      <CompletionMenu
        :items="skillMenuItems"
        :active-index="skillMenuIndex"
        :show="showSkillMenu"
        :target-element="textareaRef"
        @select="handleSkillSelect"
        @update:show="onSkillMenuShowChange"
      />
      <!-- Context usage detail popup -->
      <PopupMenu v-if="showUsageInfo" :show="usageDrawer.effectiveOpen.value" @update:show="onUsagePopupUpdate" :target-element="usageElRef" :max-width="220" :max-height="320" :menu-items-count="10">
        <div class="usage-popup">
          <div class="usage-popup-header">
            <Activity :size="14" />
            <span>{{ t('chat.sessionInfo.contextUsage') }}</span>
          </div>
          <!-- Shared with the settings drawer's usage tab so both surfaces
               render identical rows, colours and thresholds.
               The built-in agent offers it too: "/compact" is handled by its
               engine (ai.ChatRequest.ForceCompact), which compacts the
               conversation before the turn's first model call. -->
          <ContextUsageDetail :usage="usageSnapshot" :token-rate="latestRate" :show-compact="true" @compact="handleCompact(); usageDrawer.close()" />
        </div>
      </PopupMenu>
    </div>
    <!-- Session info bar. Always rendered to reserve vertical space, preventing
         layout shift when async data loads after messages.
         Single chat shows model / mode+auto-approve / cruise / context-usage.
         A GROUP session shows ONLY the group-level switches (auto-cruise,
         free-mode concurrency, auto-approve) — model/mode/usage are per-agent
         settings with no owner on a multi-agent timeline, so they stay hidden.
         These chips are a second entry point for the same switches as the group
         settings sheet (which is unchanged); cruise and concurrency are driven
         by the group roster props, and auto-approve by the shared session
         identity (all server-authoritative). -->
    <div v-if="showComposerChrome" class="chat-session-info">
      <template v-if="!isGroupSession">
        <!-- Empty currentModelName is a real state, not a loading gap: an ACP
             agent that has not reported its models yet has no model to name, and
             the turn deliberately carries no modelId so the agent picks its own.
             Show "Default" rather than an empty chip. -->
        <span
          class="session-info-model"
          :class="{ 'session-info-model-unlisted': effectiveModelUnlisted }"
          :title="effectiveModelUnlisted ? t('chat.sessionInfo.modelUnlisted') : undefined"
          :data-model-unlisted="effectiveModelUnlisted ? 'true' : undefined"
          @click.stop="openSettingsDrawer('model')"
        ><ProviderIcon :model-name="effectiveModelName || ''" :size="11" /><AlertTriangle v-if="effectiveModelUnlisted" :size="10" class="session-info-model-warn" />{{ effectiveModelName || t('chat.sessionInfo.default') }}</span>
        <template v-if="showModeInfo">
          <span class="session-info-divider"></span>
          <span class="session-info-mode" :class="{ 'session-info-mode-auto': effectiveAutoApprove }" @click.stop="onModeClick" v-long-press="onModeLongPress" @mousedown.stop="onModeMouseDown" @mouseup.stop="onModeMouseUp"><ShieldAlert :size="11" />{{ effectiveModeName }}</span>
        </template>
        <template v-if="showEffortInfo">
          <span class="session-info-divider"></span>
          <span class="session-info-effort" @click.stop="openSettingsDrawer('thinking')"><Brain :size="11" />{{ effectiveEffortName }}</span>
        </template>
        <!-- Auto-cruise chip (single chat). Click toggles the session's cruise
             switch: the turn no longer hands the floor back when the reply
             finishes — the AI keeps confirming until it declares the goal met.
             A mode state, so it names the CURRENT mode: "Interactive" while
             off, highlighted "Cruising" while on (same language as the
             workflow run panel's mode chip). -->
        <template v-if="showCruiseChip">
          <span class="session-info-divider"></span>
          <span class="session-info-cruise" :class="{ 'session-info-cruise-on': cruise }" :title="t('chat.cruise.hint')" @click.stop="onCruiseClick"><Bot :size="11" />{{ cruise ? t('chat.cruise.active') : t('chat.cruise.interactive') }}</span>
        </template>
        <template v-if="showUsageInfo">
          <span class="session-info-divider"></span>
          <span ref="usageElRef" class="session-info-usage" @click.stop="usageDrawer.toggle()">
            <Activity :size="11" />
            <span class="usage-bar">
              <span class="usage-bar-fill" :style="{ width: Math.min(usagePct, 100) + '%', background: usageColor }"></span>
            </span>
          </span>
        </template>
      </template>
      <!-- Group session: the group-level switches (auto-cruise, free-mode
           concurrency, auto-approve) + the settings entry. Same chips/styling as
           the single-chat bar; toggling emits up (App owns the group PATCH +
           roster refresh) so the group settings sheet stays in sync. -->
      <template v-else>
        <span class="session-info-cruise" :class="{ 'session-info-cruise-on': groupCruise }" :title="groupCruiseHint" @click.stop="onGroupCruiseClick"><Bot :size="11" />{{ groupCruise ? t('chat.cruise.active') : t('chat.cruise.interactive') }}</span>
        <!-- Free-mode concurrency switch. Host mode has no owner for it (the
             host routes; the user never @-names speakers), so the chip is
             hidden there — same gate as the group settings sheet's row, which
             remains the second entry point for the same server value. -->
        <template v-if="groupMode === 'free'">
          <span class="session-info-divider"></span>
          <span class="session-info-parallel" :class="{ 'session-info-parallel-on': groupParallelDefault }" :title="t('group.parallelHint')" @click.stop="onGroupParallelClick"><Zap :size="11" />{{ t('group.parallelLabel') }}</span>
        </template>
        <span class="session-info-divider"></span>
        <span class="session-info-approve" :class="{ 'session-info-approve-on': effectiveAutoApprove }" :title="t('chat.autoApprove.title')" @click.stop="doToggleAutoApprove"><ShieldAlert :size="11" />{{ t('chat.autoApprove.title') }}</span>
        <!-- Group settings lives here rather than in the action bar: it is a
             group-wide setting (members + concurrency + cruise), which is what
             this bar already carries for a group. Same sheet as the header
             avatar stack — this only emits, App drives the one instance. -->
        <span class="session-info-divider"></span>
        <span class="session-info-settings" data-action="group-settings" :title="t('group.settings')" @click.stop="$emit('open-group-settings')"><Users :size="11" />{{ t('group.settings') }}</span>
      </template>
    </div>
  </div>
</template>

<script setup>
import { scrollElementIntoView } from '@/composables/useListNav'
import { ref, computed, nextTick, watch, onBeforeUnmount, onMounted, defineAsyncComponent } from 'vue'
import { pendingChatInput as pendingChatInputRef, consumePendingChatInput } from '@/utils/chatInputInjection'
import { useI18n } from 'vue-i18n'
import { List, Plus, Search, Archive, Trash2, Volume2, Paperclip, Inbox, Send, Square, Zap, Activity, MessagesSquare, Sparkles, ArrowRightLeft, Settings, TextCursorInput, MessageSquareShare, Check, Users, Bot, ShieldAlert, Brain, Mic, MessageCircleMore, AudioLines, Timer, Clock, AlertTriangle, MessageCircleQuestion, Lightbulb } from 'lucide-vue-next'
import { computeRecentReferencedFiles, isImeCompositionEvent } from '@/utils/chatInputUtils.ts'
import { measureCaretVisualRows } from '@/utils/textareaVisualRows.ts'
import { fuzzyMatch, parseAtQuery, parseHashQuery, parseSlashQuery, buildFileCandidates } from '@/utils/completionMatch.ts'
import { buildMemberCandidates } from '@/utils/groupRouting.ts'
import { normalizeFileEntry } from '@/utils/fileAttachmentUtils.ts'
import { joinPath } from '@/utils/path.ts'
import ProviderIcon from '@/components/common/ProviderIcon.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import CompletionMenu from '@/components/common/CompletionMenu.vue'
import FileIcon from '@/components/common/FileIcon.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import AttachmentPicker from '@/components/attach/AttachmentPicker.vue'
import AttachmentTags from '@/components/chat/AttachmentTags.vue'
import ContextUsageDetail from '@/components/chat/ContextUsageDetail.vue'
import { usagePct as usagePctOf, usageColor as usageColorOf, latestTokenRate } from '@/utils/usageDisplay'
import QuoteCard from '@/components/chat/QuoteCard.vue'
import ChatStopMenu from '@/components/chat/ChatStopMenu.vue'
import MentionCard from '@/components/chat/MentionCard.vue'
import { fromStagedQuote } from '@/utils/quoteItem'
import { onHorizontalWheel } from '@/utils/horizontalWheelScroll'
import { effortDisplayName } from '@/utils/optionDisplay'
import { useTabDrawer } from '@/composables/useTabDrawer'
import { buildAsyncComponentOptions } from '@/composables/useAsyncComponent'
const QuickSendDrawer = defineAsyncComponent(
  buildAsyncComponentOptions({ loader: () => import('@/components/chat/QuickSendDrawer.vue') }),
)
import SessionDrawer from '@/components/chat/SessionDrawer.vue'
import ScheduleSendPopover from '@/components/chat/ScheduleSendPopover.vue'
import { createStopButtonMachine } from '@/utils/stopButtonMachine.ts'
import { useDialog } from '@/composables/useDialog.ts'
import { useQuickSend } from '@/composables/useQuickSend'
import { useChatKeyboard } from '@/composables/useChatKeyboard'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { useAgents } from '@/composables/useAgents'
import { useToast } from '@/composables/useToast'
import { useFileUpload } from '@/composables/useFileUpload'
import { useVoiceInput } from '@/composables/useVoiceInput'
import { useChatRecommendation } from '@/composables/useChatRecommendation'
import { usePlatformDetect } from '@/composables/usePlatformDetect'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { useSessionSidebar } from '@/composables/useSessionSidebar'
import { localConfig } from '@/composables/useSettingsConfig'
import { useShareKindAllowed, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { ensureSkillsLoaded, skillMenuRows } from '@/composables/useSkillsState'
import { useSelfImprove, summarizeSession, setSelfImproveProjectRoot } from '@/plugins/selfimprove/store'
import { useChatContext } from '@/composables/useChatContext'
import { appLog } from '@/utils/appLog'
import { getNative } from '@/utils/clawbenchNative'
import { setChatDraft, getChatDraft, hasChatDraft, deleteChatDraft } from '@/utils/chatDraftStore.ts'
import { exceedsPasteLimit, pastedTextToFile } from '@/utils/pasteToAttach.ts'
import { useCompletionMenu } from '@/composables/useCompletionMenu'
import { useSelectAllDeleteRecovery } from '@/composables/useSelectAllDeleteRecovery'
import { useRecentFiles } from '@/composables/useRecentFiles'
import { useShareIn } from '@/composables/useShareIn'
import { useUploadRecent } from '@/composables/useUploadRecent'
import { useAtFileSearch } from '@/composables/useAtFileSearch'
import { formatSpanDuration } from '@/utils/format'
import { store } from '@/stores/app.ts'
import { apiGet } from '@/utils/api'
import ActionBar from '@/components/common/ActionBar.vue'

const { t } = useI18n()
const { availableCommands, availableModes, autoApprove, toggleAutoApprove, cruise, toggleCruise, availableThinkingEfforts, currentThinkingEffort, contextUsed, contextSize, contextInputTokens, contextOutputTokens, contextTotalTokens, contextCachedReadTokens, contextCachedWriteTokens, contextThoughtTokens, contextCost, contextCurrency, contextCacheCreationTokens, contextCacheHitTokens, contextCacheMissTokens, contextCredit, contextUsageByCategory } = useSessionIdentity()
const { supportsACP, hasPreferredMode, getAgentAvatar, isBuiltinAgent } = useAgents()
const toast = useToast()

// ── 工作流节点视图：把输入区当普通单聊用 ────────────────────────────────
//
// 节点视图里当前会话（identity 那一套）仍是运行会话，可节点会话才是要对话
// 的那一条（它有自己的 agent / 模型 / 模式 / 思考强度 / 上下文用量 / 命令）。
// 所以下面这些「会话级状态」在节点视图里换成 props 带进来的节点会话值，其它
// 地方一行不改——同一个模板、同一套交互。
const inNodeView = computed(() => !!props.targetSessionId)
/** 节点视图下当前 agent（= 节点会话的 agent），否则用当前会话的。 */
const effectiveAgentId = computed(() => (inNodeView.value ? props.targetAgentId : props.currentAgentId) || '')
const effectiveModelName = computed(() => (inNodeView.value ? props.targetModelName : props.currentModelName) || '')
const effectiveModelUnlisted = computed(() => (inNodeView.value ? props.targetModelUnlisted : !!props.currentModelUnlisted))
/** 节点视图里自动批准也看节点会话自己的开关。 */
const effectiveAutoApprove = computed(() => (inNodeView.value ? !!props.targetAutoApprove : autoApprove.value))
const effectiveModeName = computed(() => (inNodeView.value ? props.targetModeName : props.currentModeName) || '')
/** 节点视图的「正在跑」看节点会话自己（停止按钮只停这一轮节点追问）。 */
const effectiveRunning = computed(() => (inNodeView.value ? !!props.targetSessionRunning : !!props.currentSessionRunning))
/** 节点视图用的命令 / 模式 / 强度 / 用量（没有就退回共享 identity 的值）。 */
const effectiveCommands = computed(() => (inNodeView.value ? (props.targetCommands ?? []) : availableCommands.value))
const effectiveModes = computed(() => (inNodeView.value ? (props.targetModes ?? []) : availableModes.value))
const effectiveEfforts = computed(() => (inNodeView.value ? (props.targetEfforts ?? []) : availableThinkingEfforts.value))
const effectiveEffortId = computed(() => (inNodeView.value ? props.targetEffortId : currentThinkingEffort.value) || '')
const effectiveUsage = computed(() => props.targetUsage ?? null)
/** 节点视图下「当前会话」= 那条节点会话（用于禁用/空会话判断等）。 */
const effectiveSessionId = computed(() => (inNodeView.value ? props.targetSessionId : props.currentSessionId) || '')
/** 节点视图里巡航开关没有意义（节点轮用工作流自己的交互式/无人值守）。 */
const showCruiseChip = computed(() => !inNodeView.value)
/** 归档 / 彻底删除会结束运行：节点视图里继续隐藏。 */
const showDestructiveActions = computed(() => !inNodeView.value)
/** 输入栏上部动作区是否显示：节点视图或普通会话显示，整条运行全景不显示。 */
const showComposerChrome = computed(() => !props.isWorkflowSession || inNodeView.value)
const showAttachBtn = computed(() => showComposerChrome.value)
const showScheduleBtn = computed(() => showComposerChrome.value)
const showStopBtn = computed(() => !!props.loading && showComposerChrome.value)

/** Auto read-aloud: the button only tints when on, so the click says which. */
function toggleAutoSpeechWithToast() {
  const next = !props.autoSpeechEnabled
  emit('toggle-auto-speech')
  toast.show(
    t(next ? 'file.toggleToast.on' : 'file.toggleToast.off', { name: t('file.toggleNames.autoSpeech') }),
    { icon: next ? 'sound' : 'mute', type: 'info', duration: 1800 },
  )
}
const { uploadAndAttach, pendingFiles, removeFile } = useFileUpload()

// ── 总结经验 (self-improvement, on demand) ──────────────────────────────────
// The button is an ACTION, not an entry point: it only exists when the feature
// could actually run (switch on, model bound). The dock tab keeps its
// "not enabled, go to settings" banner — that surface is how the user
// discovers and fixes the setting; here it would just be a dead button in the
// way of the everyday row.
const si = useSelfImprove()
// The project root scopes the request (`project_path=`). The panel normally
// owns that, but the summary must also work when the panel has never been
// opened — and the project can be switched here while it stays closed.
watch(() => store.state.projectRoot, (root) => setSelfImproveProjectRoot(root || ''), { immediate: true })
// `statusLoaded` is part of the condition, not a nicety: `status` starts at
// DEFAULT_STATUS (`enabled: false`), so gating on `enabled` alone would hide
// the button on the first paint of a page where the feature IS on and then pop
// it in when the status lands. "We have an answer and it says on" is the only
// state that may show the button; "no answer yet" reads as off, which is the
// direction that cannot surprise anyone by offering an action with nothing
// behind it.
const showSummarizeBtn = computed(
  () => si.statusLoaded.value && si.status.value.enabled && si.status.value.modelConfigured,
)
// One summary at a time. The server refuses a second pass while one is in
// flight anyway; disabling here keeps that from being a click that errors.
const summarizing = ref(false)

/**
 * Run the self-improvement loop over THIS conversation.
 *
 * The button never navigates: you pressed it to record what this conversation
 * taught, not to walk away from it. The result is a toast (and the dock badge
 * moving); reviewing stays where it always was.
 */
async function summarizeCurrentSession() {
  const sid = effectiveSessionId.value
  if (!sid || summarizing.value) return
  summarizing.value = true
  try {
    const res = await summarizeSession(sid)
    if (res.suggestions > 0) {
      toast.show(t('chat.actions.summarizeAdded', { n: res.suggestions }), { icon: 'success', type: 'success' })
    } else {
      toast.show(t('chat.actions.summarizeNone'), { icon: 'info', type: 'info' })
    }
  } catch (e) {
    // The server classifies the refusal and returns a msgKey; the wording is
    // ours, because the server's Accept-Language is not necessarily the one the
    // interface is showing (a Chinese client on an English UI would otherwise
    // get a Chinese toast). The server's own sentence is the fallback for a
    // failure this switch does not know about.
    toast.show(summarizeErrorText(e, t), { icon: 'warning', type: 'error' })
  } finally {
    summarizing.value = false
  }
}

/**
 * Turn one summary failure into a sentence in the interface language.
 *
 * Keyed by msgKey (the server and the client agree on those identifiers); a
 * failure with no key — a dropped connection, a proxy's HTML — keeps the
 * generic line and, when the server did say something, that sentence.
 */
function summarizeErrorText(e) {
  const err = e
  const key = err?.msgKey
  if (key === 'SelfImproveBusy') return t('selfImprove.summarize.busy')
  if (key === 'SelfImproveNoSessionSource') return t('selfImprove.summarize.noSource')
  if (key === 'SelfImproveNoModel') return t('selfImprove.summarize.noModel')
  if (key === 'SelfImproveNothingToSummarize') return t('selfImprove.summarize.nothing')
  if (key === 'SelfImproveDisabled') return t('feature.disabled')
  if (key === 'SelfImproveSummaryFailed') {
    return t('selfImprove.summarize.failed', { error: err?.message || '' })
  }
  if (err?.message) return err.message
  return t('selfImprove.summarize.generic')
}

// isACP: true when the current agent supports ACP (has acpCommand). This is the
// ONE gate for every ACP-only affordance here — mode chips, the sync button and
// the agent's own slash commands. There is no per-session transport to consult:
// an agent with an ACP command always runs over ACP, and the in-process agent
// never does, so a session-level value could only ever agree or be stale.
const isACP = computed(() => supportsACP(effectiveAgentId.value || ''))
// The built-in agent defines its own modes even though it never speaks ACP, so
// the mode chip must not be gated on ACP alone.
const isBuiltin = computed(() => isBuiltinAgent(effectiveAgentId.value || ''))

// ACP 同步按钮的禁用状态与提示：空会话（无 ACP 会话）或当前会话运行中时不可同步。
const currentSessionRunning = computed(() => effectiveRunning.value)
const sessionEmpty = computed(() => !props.messages || props.messages.length === 0)
// A fork in flight also blocks syncing: the busy indicator (bar + sticky toast)
// is a singleton, so the two must not run at once. `busyKind` is 'fork' while
// the fork POST is pending.
const forkBusy = computed(() => props.busyKind === 'fork')
const acpSyncDisabled = computed(() => props.acpSyncing || currentSessionRunning.value || sessionEmpty.value || forkBusy.value)
const acpSyncTitle = computed(() => {
  if (props.acpSyncing) return t('chat.actions.acpSyncSyncing')
  if (forkBusy.value) return t('chat.busy.forking')
  if (currentSessionRunning.value) return t('chat.actions.acpSyncRunning')
  if (sessionEmpty.value) return t('chat.actions.acpSyncEmpty')
  return t('chat.actions.acpSync')
})

/** What the strip says when there is no transcript yet. */
const freeDialogHint = computed(() => {
  switch (props.freeDialogPhase) {
    case 'listening': return t('chat.actions.freeDialogListening')
    // The generation window is interruptible too, and "AI 正在思考…" would
    // leave the user believing they have to wait for it.
    case 'thinking': return t(props.freeDialogCanInterrupt
      ? 'chat.actions.freeDialogThinkingInterruptible'
      : 'chat.actions.freeDialogThinking')
    case 'speaking': return t('chat.actions.freeDialogSpeaking')
    default: return ''
  }
})

/**
 * The "X" beside the timer icon on the strip; empty until any audio has been
 * captured. Just the duration — the icon already says what it measures, and a
 * sentence-shaped label crowded the transcript out of a one-line strip.
 *
 * Counts up rather than down: this is what the conversation has used, and the
 * number only moves while the microphone is open.
 */
const freeDialogCapturedLabel = computed(() => (
  props.freeDialogCapturedMs > 0
    ? formatSpanDuration(props.freeDialogCapturedMs)
    : ''
))

const freeDialogTitle = computed(() => {
  switch (props.freeDialogPhase) {
    case 'listening': return t('chat.actions.freeDialogListening')
    case 'thinking': return t('chat.actions.freeDialogThinking')
    case 'speaking': return t('chat.actions.freeDialogSpeaking')
    default: return t('chat.actions.freeDialog')
  }
})

const showModeInfo = computed(() => (isACP.value || isBuiltin.value) && (effectiveModes.value.length > 0 || hasPreferredMode(effectiveAgentId.value || '')))

// 思考强度的小标签：有选中的强度才出现。没有强度可选的专家（例如只报模型、
// 从不报 thought_level 的）currentThinkingEffort 恒为空，这一项就不渲染——不会
// 出现一个空标签。名字走与抽屉同一份翻译（有档位用档位名，认不出显示原文）。
const effectiveEffortName = computed(() => effortDisplayName(
  effectiveEfforts.value.find(l => l.id === effectiveEffortId.value)
  || { id: effectiveEffortId.value },
))
const showEffortInfo = computed(() => !!effectiveEffortId.value)

function onModeClick() {
  if (modeMouseLongFired) {
    modeMouseLongFired = false
    return
  }
  openSettingsDrawer('mode')
}

// Long-press on mode chip → toggle auto-approve
let modeMouseTimer = null
let modeMouseLongFired = false

function onModeLongPress() {
  doToggleAutoApprove()
}

function onModeMouseDown() {
  modeMouseLongFired = false
  modeMouseTimer = setTimeout(() => {
    modeMouseLongFired = true
    doToggleAutoApprove()
  }, 500)
}

function onModeMouseUp() {
  if (modeMouseTimer) {
    clearTimeout(modeMouseTimer)
    modeMouseTimer = null
  }
}

function doToggleAutoApprove() {
  const next = !effectiveAutoApprove.value
  if (inNodeView.value) {
    // 节点视图：自动批准写这条节点会话（运行会话那边服务端会拒绝）。
    emit('node-session-config', { autoApprove: next })
    toast.show(next ? t('chat.autoApprove.enabled') : t('chat.autoApprove.disabled'), {
      icon: next ? '✅' : '🔒',
      type: next ? 'success' : 'info',
    })
    return
  }
  toggleAutoApprove(next)
  toast.show(next ? t('chat.autoApprove.enabled') : t('chat.autoApprove.disabled'), {
    icon: next ? '✅' : '🔒',
    type: next ? 'success' : 'info',
  })
}

// Toggle the session's auto-cruise switch for a SINGLE chat. Group sessions
// have their own chip (onGroupCruiseClick below) because their cruise value
// lives in the group roster, not in session identity.
function onCruiseClick() {
  const next = !cruise.value
  toggleCruise(next)
  toast.show(next ? t('chat.cruise.enabled') : t('chat.cruise.disabled'), {
    icon: next ? '🧭' : '⏹️',
    type: next ? 'success' : 'info',
  })
}

// Toggle a GROUP's auto-cruise switch. The group's cruise value is owned by the
// roster (useGroupMembers) and PATCHed by App, so this only emits the desired
// next value up; App writes it and refreshes the roster, which is what keeps
// this chip and the group settings sheet in sync (both read the same value).
function onGroupCruiseClick() {
  const next = !props.groupCruise
  emit('toggle-group-cruise', next)
  toast.show(next ? t('chat.cruise.enabled') : t('chat.cruise.disabled'), {
    icon: next ? '🧭' : '⏹️',
    type: next ? 'success' : 'info',
  })
}
// The group chip's tooltip is mode-aware: host mode ends when the host alone
// confirms, free mode needs at least half the members (>= ceil(n/2), i.e.
// votes*2 >= n). Reusing the single-chat hint (chat.cruise.hint) here would
// describe a rule the group does not follow.
const groupCruiseHint = computed(() =>
  props.groupMode === 'free' ? t('group.cruiseHintFree') : t('group.cruiseHintHost'))

// Toggle the group's free-mode concurrency switch from the session-info bar.
// Like the cruise chip, the value is owned by the roster (useGroupMembers) and
// written by App, so this only emits the desired next value; App PATCHes and
// refreshes the roster, which is what keeps this chip and the group settings
// sheet's switch in sync (both read the same server value).
function onGroupParallelClick() {
  const next = !props.groupParallelDefault
  emit('toggle-group-parallel', next)
  // Same feedback contract as the cruise chip next to it: the click is
  // optimistic (App PATCHes and the roster refresh is authoritative), so the
  // toast confirms what was requested, not what the server has stored yet.
  toast.show(next ? t('group.parallelEnabled') : t('group.parallelDisabled'), {
    icon: next ? 'success' : 'stop',
    type: next ? 'success' : 'info',
  })
}
// 节点视图用节点会话自己的用量快照（props.targetUsage，形状同 usageState）；
// 没有就给零值，绝不回落到运行会话的用量。
const effectiveUsageState = computed(() => {
  if (!inNodeView.value) return null
  const u = effectiveUsage.value || {}
  return {
    used: u.used ?? 0,
    size: u.size ?? 0,
    inputTokens: u.inputTokens ?? 0,
    outputTokens: u.outputTokens ?? 0,
    totalTokens: u.totalTokens ?? 0,
    cachedReadTokens: u.cachedReadTokens ?? 0,
    cachedWriteTokens: u.cachedWriteTokens ?? 0,
    thoughtTokens: u.thoughtTokens ?? 0,
    cost: u.cost ?? 0,
    currency: u.currency ?? '',
    cacheCreationTokens: u.cacheCreationTokens ?? 0,
    cacheHitTokens: u.cacheHitTokens ?? 0,
    cacheMissTokens: u.cacheMissTokens ?? 0,
    credit: u.credit ?? 0,
    usageByCategory: u.usageByCategory,
  }
})
const showUsageInfo = computed(() => isACP.value || (inNodeView.value ? effectiveUsageState.value.size > 0 : contextSize.value > 0))
// The panel body lives in ContextUsageDetail (shared with the group member
// panel). This snapshot is the only place the component's individual usage refs
// are assembled; the display rules (thresholds, cost formatting, category
// labels) live in utils/usageDisplay.ts.
const usageSnapshot = computed(() => effectiveUsageState.value ?? ({
  used: contextUsed.value,
  size: contextSize.value,
  inputTokens: contextInputTokens.value,
  outputTokens: contextOutputTokens.value,
  totalTokens: contextTotalTokens.value,
  cachedReadTokens: contextCachedReadTokens.value,
  cachedWriteTokens: contextCachedWriteTokens.value,
  thoughtTokens: contextThoughtTokens.value,
  cost: contextCost.value,
  currency: contextCurrency.value,
  cacheCreationTokens: contextCacheCreationTokens.value,
  cacheHitTokens: contextCacheHitTokens.value,
  cacheMissTokens: contextCacheMissTokens.value,
  credit: contextCredit.value,
  usageByCategory: contextUsageByCategory.value,
}))
const usagePct = computed(() => usagePctOf(usageSnapshot.value))
const usageColor = computed(() => usageColorOf(usagePct.value))
// Output speed of the latest completed reply, read from the message metadata the
// backend wrote (per-message `tokensPerSecond` / `genMs`). The usage snapshot
// itself is session-cumulative, so it cannot carry a per-turn speed; the drawer
// opened from this bar receives the same value by prop.
const latestRate = computed(() => latestTokenRate(props.messages))
const dialog = useDialog()
const quickSendStore = useQuickSend()
const { items: quickSendItems, fetchItems } = quickSendStore
const settingsDrawerInitialTab = ref('model')
const quickSendDrawer = useTabDrawer('chat', quickSendStore.showEditDialog)
const settingsDrawer = useTabDrawer('chat')

// ── Rotating placeholder ──
const placeholderIndex = ref(0)
let placeholderTimer = null

// A coarse primary pointer (touch) is exactly where the swipe-history gesture
// is available, so its hint is shown only there. Keyboard users get the
// ArrowUp/ArrowDown hint instead — the two gestures are mutually exclusive.
const { isTouchPrimary } = usePlatformDetect()
const mobileEnterInsertsNewline = computed(() => isTouchPrimary.value && !localConfig.mobileEnterToSend)
// 分享 switches (功能编排). Off revokes every public conversation link and
// refuses new ones, so the share entry disappears rather than opening a dialog
// that cannot publish. Gated per KIND: turning off file or meeting links leaves
// conversation sharing alone.
const shareAllowed = useShareKindAllowed('sessions')

// The candidate hints cycle when the textarea is empty, unfocused, and not in queue/upload mode.
// The plain "type a message" hint is omitted — it's implied by the empty input box.
// When quickSendItems exist, the cycle includes the quick-send tip; otherwise it's skipped.
const placeholderHints = computed(() => {
  const hints = []
  if (isTouchPrimary.value) {
    hints.push(t('chat.input.placeholderSwipeHistory'))
  } else {
    hints.push(t('chat.input.placeholderArrowHistory'))
  }
  if (quickSendItems.value.length > 0) {
    hints.push(t('chat.input.placeholderQuickSend'))
  }
  hints.push(t('chat.input.placeholderCommand'))
  hints.push(t('chat.input.placeholderSkill'))
  hints.push(t('chat.input.placeholderFileRef'))
  return hints
})

function startPlaceholderRotation() {
  stopPlaceholderRotation()
  if (placeholderHints.value.length <= 1) return
  placeholderTimer = setInterval(() => {
    placeholderIndex.value = (placeholderIndex.value + 1) % placeholderHints.value.length
  }, 4000)
}

function stopPlaceholderRotation() {
  if (placeholderTimer) {
    clearInterval(placeholderTimer)
    placeholderTimer = null
  }
}

// Reset index when hints change (e.g. quickSendItems loaded) so we don't go out of bounds
watch(placeholderHints, () => {
  if (placeholderIndex.value >= placeholderHints.value.length) {
    placeholderIndex.value = 0
  }
})

const isTextareaFocused = ref(false)

const dynamicPlaceholder = computed(() => {
  if (props.placeholderOverride) return props.placeholderOverride
  if (props.loading) return t('chat.input.placeholderQueue')
  if (isTextareaFocused.value) return t('chat.input.placeholder')
  // Unfocused & empty: cycle through hints
  return placeholderHints.value[placeholderIndex.value] || t('chat.input.placeholder')
})

const props = defineProps({
  inputDisabled: Boolean,
  /** 固定占位文案（工作流运行会话用它说明「这里是在回答澄清」）。空 = 用轮换提示。 */
  placeholderOverride: { type: String, default: '' },
  /**
   * 工作流运行会话（`session_type = workflow`）。
   *
   * 两种视图：
   *  - 整条运行全景（`workflowNodeView=false`）：输入区只留输入框——运行
   *    本身有顶部状态条和自己的会话列表入口，这里没有可对话的会话。
   *  - 节点视图（`workflowNodeView=true`，`targetSessionId` 是那条节点会话）：
   *    就是一条普通单聊——工具栏、模型/模式/思考强度/上下文用量、/ # @
   *    补全、附件、定时、语音、总结、分享、ACP 同步全部可用，全部指向节点
   *    会话自己。
   * 节点视图里继续屏蔽的：归档 / 彻底删除（会结束运行）、巡航开关（节点轮
   * 用工作流自己的交互式/无人值守）、分叉/回退（消息级 hideSessionActions）。
   */
  isWorkflowSession: { type: Boolean, default: false },
  /** 节点视图里正在看的那条节点会话 id（空 = 不在节点视图）。 */
  targetSessionId: { type: String, default: '' },
  /** 节点视图下这条节点会话是否正在跑（停止按钮按它出现）。 */
  targetSessionRunning: { type: Boolean, default: false },
  /** 节点视图下当前显示的模型名 / 模式名 / 思考强度名（来自节点会话，不是
   *  运行会话）。空串 = 不在节点视图，用共享 identity 的值。 */
  targetModelName: { type: String, default: '' },
  targetModeName: { type: String, default: '' },
  targetModelUnlisted: { type: Boolean, default: false },
  targetAutoApprove: { type: Boolean, default: false },
  targetAgentId: { type: String, default: '' },
  /** 节点视图下该节点会话自己的命令 / 模式 / 思考强度 / 用量快照（来自
   *  GET /api/ai/session/settings?session_id=<节点会话>）。空 = 不在节点视图。 */
  targetCommands: { type: Array, default: null },
  targetModes: { type: Array, default: null },
  targetEfforts: { type: Array, default: null },
  targetEffortId: { type: String, default: '' },
  targetUsage: { type: Object, default: null },
  loading: Boolean,
  currentFile: Object,
  currentDir: String,
  attachedFiles: Array,
  quotes: { type: Array, default: () => [] },
  // Backward-compatible single quote prop for isolated consumers/tests.
  quoteData: Object,
  messages: Array,
  autoSpeechEnabled: Boolean,
  refreshingSession: Boolean,
  currentSessionId: String,
  chatUnreadCount: Number,
  chatRunning: Boolean,
  acpSyncing: Boolean,
  /** Which long action currently owns the panel-wide busy indicator, if any.
   *  'fork' blocks the sync button (the indicator and its sticky toast are a
   *  singleton, so the two actions must not overlap). */
  busyKind: { type: String, default: null },
  currentModelId: String,
  currentModelName: String,
  /** The saved model is not in the agent's current list. It is kept (an
   *  enterprise catalogue or BYOK can be narrower than what the CLI runs), so
   *  the chip marks it instead of silently pretending it is still offered. */
  currentModelUnlisted: Boolean,
  currentModeName: String,
  currentAgentId: String,
  currentSessionRunning: Boolean,
  active: Boolean,
  /** Group-chat session. The per-AGENT chrome (model chip, mode chip, ACP sync
   *  button) is hidden here — those settings have no owner on a multi-agent
   *  timeline, and the model chip / sync button are also the only doors to
   *  SessionDrawer (all per-agent), so hiding them closes that drawer. The
   *  session-info bar still renders for a group, but shows ONLY the group-level
   *  switches (auto-cruise, free-mode concurrency, auto-approve). */
  isGroupSession: { type: Boolean, default: false },
  /** Group member roster ({ id, name, disabled }). Feeds the @ completion menu so a
   *  user can name a speaker in a group chat (design §13.4). */
  groupMembers: { type: Array, default: () => [] },
  /** Group members speaking RIGHT NOW ({ id, name, backend, avatar, startedAt }).
   *  Non-empty turns the stop button into a "who to stop" menu: one click opens
   *  it, choosing a member stops only that speech (the round goes on). Empty
   *  keeps the original two-click whole-turn cancel. */
  stopTargets: { type: Array, default: () => [] },
  /** The group's auto-cruise switch value (server-authoritative, owned by the
   *  group roster in useGroupMembers). Shown as a chip in the session-info bar
   *  for a group session; toggling emits `toggle-group-cruise` up to App, which
   *  PATCHes and refreshes the roster so the settings sheet stays in sync. */
  groupCruise: { type: Boolean, default: false },
  /** The group's free-mode concurrency switch (server-authoritative, owned by
   *  the group roster). Rendered as a chip only in free mode — in host mode the
   *  host routes, so the switch has no meaning. Toggling emits
   *  `toggle-group-parallel` up to App, which PATCHes and refreshes the roster
   *  so the group settings sheet's switch stays in sync. */
  groupParallelDefault: { type: Boolean, default: false },
  /** The group's mode ('host' | 'free'). Drives the group cruise chip's
   *  tooltip: host mode ends on the host's alone confirmation, free mode needs
   *  at least half the members (>= ceil(n/2)). Only meaningful when
   *  isGroupSession is true. */
  groupMode: { type: String, default: 'host' },
  /** Staged group member cards (@ cards) for the input's attachment strip. The
   *  cards themselves live in useChatContext so they survive a session switch
   *  alongside the file/quote drafts; this is just the render binding. */
  mentions: { type: Array, default: () => [] },
  /** Free-dialog mode phase ('idle' | 'listening' | 'thinking' | 'speaking'). */
  freeDialogPhase: { type: String, default: 'idle' },
  /** What the microphone has recognised so far in this utterance. */
  freeDialogTranscript: { type: String, default: '' },
  /** Whether speaking cuts the reply short (`stt.barge_in` is not 'off'). */
  freeDialogCanInterrupt: { type: Boolean, default: false },
  /** Audio captured by the recogniser during this conversation, in ms. */
  freeDialogCapturedMs: { type: Number, default: 0 },
})

/**
 * Keep the tail of the transcript in view.
 *
 * The strip is capped at two lines (see `.free-dialog-text`), so a long spoken
 * sentence overflows — and it overflows at the *bottom*, which is where the
 * words that just arrived are. Without this the user watches the oldest part
 * of the sentence and never sees what the microphone heard a moment ago.
 *
 * Looked up from the root element instead of holding a template ref: a ref
 * that only appears as a string `ref="…"` is not part of the setup state, so
 * `ref.value` would stay `null` forever (the element lands in `$refs` only).
 */
function scrollFreeDialogTextToEnd() {
  const el = rootRef.value?.querySelector('.free-dialog-text')
  if (el) el.scrollTop = el.scrollHeight
}
watch(() => props.freeDialogTranscript, () => {
  void nextTick(scrollFreeDialogTextToEnd)
})

const emit = defineEmits([
  'send',
  'schedule-send',
  'btw',
  'cancel',
  'stop-member',
  'add-attached',
  'remove-attached',
  'remove-attached-by-path',
  'add-mention',
  'remove-mention',
  'mention-click',
  'remove-quote',
  'quote-click',
  'open-session-tab',
  'open-session-search',
  'file-tag-click',
  'toggle-auto-speech',
  'toggle-free-dialog',
  'create-session',
  'show-agent-selector',
  'archive-session',
  'destroy-session',
  'share-session',
  'open-user-msg-index',
  'refresh-session',
  'switch-model',
  'switch-thinking-effort',
  'switch-mode',
  'switch-config-option',
  'sync-acp-session',
  'toggle-group-cruise',
  'toggle-group-parallel',
  'open-group-settings',
  'node-session-changed',
  'node-session-config',
])

const inputText = ref('')

// ── Conversation recommendation (推荐回复) ───────────────
// Recommendation state is bound per session via useChatRecommendation: the
// displayed value is derived from the currently active session's slot, so a
// recommendation from another session can never leak into the active view.
//
// Each recommendation is also bound to the assistant message it was generated
// for, and only surfaced when that message is the session's current last
// completed assistant message. This prevents briefly flashing a stale
// recommendation (from an earlier reply) while the current reply's
// recommendation is still being generated asynchronously.
//
// Only a non-streaming assistant message with a real numeric DB id is eligible:
// during streaming the placeholder message carries a temporary "drain-…" id (or
// a still-streaming row), which would never match the persisted recommendation's
// message_id and would silently hide every recommendation.
const lastAssistantMessageId = () => {
  const msgs = props.messages || []
  for (let i = msgs.length - 1; i >= 0; i--) {
    if (msgs[i].role !== 'assistant' || msgs[i].streaming) continue
    const id = Number(msgs[i].id)
    if (Number.isInteger(id) && id > 0) return id
  }
  return undefined
}

// Role of the last message that actually took a turn (user or assistant).
//
// System timeline rows are NOT turns: single-chat auto-cruise appends
// "无人值守：任务已确认完成，共 N 轮" AFTER the reply it confirmed, and group
// chats append "轮到用户发言" after the host's reply. Reading the raw last
// element therefore made a session that ended with a cruise/membership line
// look like "the user spoke last", hiding a recommendation that had been
// generated (and persisted) for the reply right above it.
const lastSpeakerRole = () => {
  const msgs = props.messages || []
  for (let i = msgs.length - 1; i >= 0; i--) {
    if (msgs[i].role === 'system') continue
    return msgs[i].role
  }
  return undefined
}

const rec = useChatRecommendation({
  activeSessionId: () => effectiveSessionId.value || undefined,
  loading: () => props.loading,
  isLastMessageAssistant: () => lastSpeakerRole() === 'assistant',
  lastAssistantMessageId,
  fetchRemote: async (sessionId, messageId) => {
    const data = await apiGet(`/api/chat/recommendation?session_id=${encodeURIComponent(sessionId)}&message_id=${encodeURIComponent(String(messageId))}`)
    return data?.recommendation || ''
  },
})
const { current: recommendation, show: showRecommendationChip } = rec

// Whether the recommendation banner is expanded to show its full text (default
// collapsed to a single line). Reset whenever a new recommendation arrives.
const recommendationExpanded = ref(false)

// ── Accept feedback (采纳确认动效) ─────────────────────────
// Accepting a recommendation is otherwise only observable as "the chip
// vanished" — the text appearing in the input box is easy to miss, especially
// on a narrow screen. `rec.accept()` also *immediately* marks the entry
// dismissed (so `recommendation` goes empty), which is exactly what makes the
// banner disappear before the user can register the click.
//
// So the banner is held for the length of a handoff flight: it turns green
// (confirming the click landed) and flies down into the input box while fading
// out, so the click reads as "the text moved into the box". The text itself is
// filled *immediately* (see acceptRecommendation), not on arrival — deferring
// the fill would leave a pending write that has to be dropped on session
// switch / streaming start, with no way to put the text back.
//
// `recommendationAcceptedText` is the snapshot that keeps the chip's text
// rendered while the underlying slot is already dismissed; without it the
// banner would blank out its own label mid-animation.
//
// Must stay in sync with the `.recommendation-chip.accepted` animation duration
// in the stylesheet (0.3s) — this timer is what retires the banner.
const ACCEPT_FLIGHT_MS = 300
const recommendationAccepting = ref(false)
const recommendationAcceptedText = ref('')
let recommendationAcceptTimer = null

/** Whether the banner is on screen — the live recommendation, or the held
 *  confirmation window after one was accepted. */
const showRecommendationBanner = computed(() =>
  recommendationAccepting.value || (showRecommendationChip.value && !!recommendation.value))

/** Banner text: the accepted snapshot while confirming, else the live value. */
const displayedRecommendation = computed(() =>
  recommendationAccepting.value ? recommendationAcceptedText.value : recommendation.value)

/** Leave the confirmation window (called by the timer, and by every path that
 *  supersedes the banner: a new recommendation, a session switch, streaming
 *  starting, unmount). */
function endAcceptFeedback() {
  if (recommendationAcceptTimer) {
    clearTimeout(recommendationAcceptTimer)
    recommendationAcceptTimer = null
  }
  recommendationAccepting.value = false
  recommendationAcceptedText.value = ''
}

function onRecommendationEvent(evt) {
  const detail = evt.detail || {}
  if (detail.session_id == null || detail.message_id == null) return
  // A fresh recommendation supersedes any in-flight confirmation.
  endAcceptFeedback()
  rec.upsert(detail.session_id, detail.recommendation, detail.message_id)
  recommendationExpanded.value = false
}

function toggleRecommendationExpand() {
  recommendationExpanded.value = !recommendationExpanded.value
}

function acceptRecommendation() {
  if (recommendationAccepting.value) return
  const text = rec.accept()
  if (!text) return
  inputText.value = text
  // Hold the banner through its handoff flight (green + flying into the input
  // box), then let the existing slide-out transition retire it.
  recommendationAcceptedText.value = text
  recommendationAccepting.value = true
  recommendationExpanded.value = false
  recommendationAcceptTimer = setTimeout(endAcceptFeedback, ACCEPT_FLIGHT_MS)
  // Land the caret at the end of the filled text so the user can keep typing
  // (or hit send) without repositioning. Focusing is also what makes the
  // handoff clean: the pulse ring animates box-shadow for its 0.6s, and when it
  // ends the container's own :focus-within ring (raised by this focus) takes
  // over seamlessly — so the input does not go dark the moment the pulse stops.
  nextTick(() => {
    const el = textareaRef.value
    if (!el) return
    el.focus()
    const end = el.value.length
    el.setSelectionRange(end, end)
  })
}

// Clear any currently surfaced recommendation (chip + stored text).
function clearRecommendation() {
  endAcceptFeedback()
  const id = effectiveSessionId.value
  if (id) rec.invalidate(id)
}

// ── Recommendation reconcile after a completed reply ──
// A device that missed the live chat_recommendation broadcast (e.g. a mobile
// WebView suspended while the backend generated the recommendation) still needs
// to surface it. The recommendation is persisted server-side and generated
// asynchronously *after* the reply's 'done' event. Once the reply is finalized
// (its placeholder becomes a real non-streaming DB message), we fetch the
// recommendation bound to that exact message. This fires both on session switch
// (history loads) and right after a reply completes, and is a no-op when the
// live broadcast already cached a value. ensureFetched() is idempotent — it
// no-ops when the slot is cached, when the session is streaming, or when the
// fetch returns empty.
const lastAssistantMsgId = computed(() => lastAssistantMessageId())
watch(lastAssistantMsgId, (mid) => {
  const sid = effectiveSessionId.value
  if (!sid || mid === undefined) return
  void rec.ensureFetched(sid, mid)
})

// ── Restore the recommendation when the accepted text is cleared ──
// Accepting moves the suggestion into the input box and dismisses the banner.
// If the user then empties the box the suggestion is no longer applied, so
// hiding it would silently lose it — bring it back.
//
// This only reacts to the input *becoming* empty, and the other clear paths are
// already safe: sending sets `loading` in the same tick (the loading watcher
// calls rec.invalidate, deleting the slot outright, so nothing can resurface),
// and a session switch re-derives the banner from the new session's slot.
// A cleared-but-empty slot no-ops in undismiss(), so this can't resurrect a
// stale recommendation.
watch(inputText, (text) => {
  if (text.trim()) return
  rec.undismiss()
})

// ── Voice input (ASR) ───────────────────────────────
const voiceInput = useVoiceInput()
const { startAt: startVoiceAt, stop: stopVoice } = voiceInput

const VOICE_LONG_PRESS_MS = 500
let voicePressTimer = null
let voicePointerDown = false
let voiceLongPressActive = false
// Set when a long-press starts recording so the synthetic click fired on release
// is suppressed in handleSendClick.
//
// Only an EMPTY input suppresses it. There the click has nothing to send and
// would open the quick-send menu instead, so swallowing it is what the user
// expects. With text present the click MUST still send: the long-press is also
// the "hold a little too long before letting go" case (hand tremor, a slow
// device), and eating the send there made the send button look unresponsive —
// the message only went out on a second tap.
let voiceJustRecorded = false

function onSendPointerDown() {
  voicePointerDown = true
  voiceLongPressActive = false
  voiceJustRecorded = false
  if (voicePressTimer) { clearTimeout(voicePressTimer) }
  voicePressTimer = setTimeout(() => {
    if (voicePointerDown) {
      voiceLongPressActive = true
      // Decided from the content at gesture start. `hasInputContent` is exactly
      // "the release click will do something" (send text / attachments) rather
      // than open the quick-send menu, so it is the right test: with text in
      // the box the click is a real send, and any transcript lands in the input
      // afterwards (see useVoiceInput.start's `prefix`).
      voiceJustRecorded = !hasInputContent.value
      // Long-press starts dictation into this textarea at the caret; whatever
      // is already typed around it is left alone.
      void startVoiceAt(textareaRef.value)
    }
  }, VOICE_LONG_PRESS_MS)
}

function onSendPointerUp() {
  voicePointerDown = false
  if (voicePressTimer) { clearTimeout(voicePressTimer); voicePressTimer = null }
  if (voiceLongPressActive) {
    voiceLongPressActive = false
    void stopVoice()
  }
}

// Sync recognized voice text into the input box (never auto-sends).
// The transcript is written straight into the textarea at the caret (see
// utils/voiceTarget), so v-model picks it up through the dispatched `input`
// event. Nothing to mirror here — a watch would fight the caret arithmetic.

const rootRef = ref(null)
const textareaRef = ref(null)
const actionBarRef = ref(null)
const isPasteOver = ref(false)
let pasteOverlayTimer = 0
const attachDrawer = useTabDrawer('chat')
const attachDrawerRef = ref(null)
const attachMenuRef = ref(null) // kept for ref stability, no longer used for PopupMenu
const showQuickMenu = ref(false)
// 快捷发送面板的宽度上限。窗口够宽、可用横向空间大时，260 会把「命令」那一列挤成
// 省略号；窄屏保持原值，本来就没有多余空间（computeMenuStyle 还会按视口再收一次，
// 所以这里加大不会溢出屏幕）。门槛直接复用 useWideScreenLayout 的 isWideScreen
// （760 设计像素，含 UI 缩放折算），不另造断点。
const { isWideScreen } = useWideScreenLayout()
// The pinned session sidebar's open state: while it is on screen (wide layout
// only — narrow screens use the drawer) the session-list pill is redundant and
// hides itself. Read from the same composable the sidebar owns, so the two can
// never disagree about whether the list is visible.
const sessionSidebar = useSessionSidebar()
const sessionListPinned = computed(() => isWideScreen.value && sessionSidebar.open.value)
const quickMenuMaxWidth = computed(() => (isWideScreen.value ? 420 : 260))
const sendBtnRef = ref(null)
// Schedule-send: the picker is anchored to the clock button and hands the
// chosen instant up to the panel, which owns the attachment/mention assembly
// and the request (exactly like `send`).
const showScheduleMenu = ref(false)
const scheduleBtnRef = ref(null)

function handleScheduleConfirm(sendAtISO) {
  showScheduleMenu.value = false
  emit('schedule-send', sendAtISO)
}

function openSettingsDrawer(tab) {
  settingsDrawerInitialTab.value = tab
  settingsDrawer.open()
}

// ── Context usage popup ──
// Registered as a tab-scoped drawer (autoRestore: false) so that switching
// away from the chat tab closes it. PopupMenu teleports to <body> with a fixed
// z-index, so it would otherwise stay visible over the settings page.
const usageDrawer = useTabDrawer('chat', { autoRestore: false })
const usageElRef = ref(null)

// PopupMenu closes itself (outside click / Escape / inner click) by emitting
// update:show=false; effectiveOpen is read-only so route the intent to the
// drawer. Only the closing direction is ever emitted (same contract as the
// completion menus' onXxxMenuShowChange), so there is no reopen branch.
function onUsagePopupUpdate(v) {
  if (!v) usageDrawer.close()
}
// ── Unified completion menus (slash commands + @ file references) ──
// Both menus share useCompletionMenu (state/keyboard/select) and
// CompletionMenu.vue (rendering); they differ only in trigger parsing, data
// source and select behaviour:
//   - slash: input starts with "/" and has no space; selecting writes the
//            command back and closes.
//   - at:    an "@" anywhere except straight after an ASCII word character
//            (so `a@b` stays prose, but `请@某人` triggers); selecting
//            attaches the file, removes the "@query" and keeps the menu open
//            for multi-select.
// ClawBench 自己实现的斜杠命令（现在只剩 /btw；其余已改成 MCP 工具）。
const clawbenchCommands = computed(() => [
  { key: '/btw', label: '/btw', description: t('chat.clawbenchCommand.btwDesc') },
])

// /compact for the built-in agent.
//
// It is NOT in clawbenchCommands: an ACP agent advertises its own /compact
// (with its own argument handling), and seeding ours would shadow it. The
// in-process agent has no command channel to advertise anything, so the entry
// has to come from here — without it the menu showed only /btw and the command
// the engine supports (ai.ChatRequest.ForceCompact) could not be discovered.
const builtinCompactCommand = computed(() =>
  isBuiltin.value
    ? [{ key: '/compact', label: '/compact', description: t('chat.clawbenchCommand.compactDesc') }]
    : [],
)

// ── /btw side question ──
// "/btw <question>" is answered by ClawBench's built-in agent from a compressed
// snapshot of the session — it never reaches the session's agent and is never
// queued, so it stays available while the agent is busy.
const BTW_PREFIX = '/btw'

/** Returns the question text when text is a /btw invocation, else null. */
function parseBtwCommand(text) {
  const trimmed = (text || '').trim()
  if (trimmed === BTW_PREFIX) return ''
  if (trimmed.startsWith(BTW_PREFIX + ' ')) return trimmed.slice(BTW_PREFIX.length).trim()
  return null
}

/**
 * Ask a side question from the toolbar button.
 *
 * The dialog collects the question; the result is handed to the SAME 'btw'
 * event the "/btw <question>" command emits, so both entries share one server
 * call, one anchor and one drawer. Available whether or not the agent is
 * replying — a finished answer is just as likely to raise a question about it.
 */
async function askByTheWay() {
  if (!effectiveSessionId.value) return
  const question = await dialog.prompt(t('chat.btw.quickEntryPrompt'), {
    title: t('chat.btw.title'),
    placeholder: t('chat.btw.quickEntryPlaceholder'),
    confirmText: t('chat.btw.quickEntryConfirm'),
    // A side question is free text and often more than one line, so Enter
    // inserts a newline and Ctrl/Cmd+Enter submits. A bare Enter used to submit,
    // which made a second line impossible to type.
    enterInsertsNewline: true,
    hint: t('chat.btw.quickEntryHint'),
  })
  if (!question || !question.trim()) return
  emit('btw', question.trim())
}

// The /btw request runs entirely in the background: the composer must stay
// usable (the user can keep typing or ask another question) and shows no
// loading state of its own. The wait is shown on the anchor in the message
// list instead — see ChatMessageList's /btw anchor and BtwAnswerDrawer.

// Slash candidates. Command names arrive inconsistently: CodeBuddy ACP reports
// skills slashless ("mmx-cli"), while pre-scanned names may keep a leading "/".
// Normalize for display and dedupe on the canonical (slash-stripped) name so
// the same command cannot appear twice.
const slashCandidates = computed(() => {
  const items = []
  // Canonical names ClawBench itself handles. Seeded BEFORE the agent commands
  // are scanned so an agent command with the same name is dropped: ClawBench
  // intercepts these before they can reach the agent, so showing the agent's
  // copy would offer the user a command that cannot run (e.g. CodeBuddy ACP
  // ships its own /btw, which must not shadow ClawBench's).
  const seen = new Set()
  for (const cmd of clawbenchCommands.value) {
    seen.add(cmd.key.startsWith('/') ? cmd.key.slice(1) : cmd.key)
    items.push({ key: cmd.key, label: cmd.label, description: cmd.description, source: 'clawbench' })
  }
  // The built-in agent's own command: it has no ACP channel to advertise one,
  // so the entry comes from the same place as ClawBench's own.
  for (const cmd of builtinCompactCommand.value) {
    seen.add(cmd.key.startsWith('/') ? cmd.key.slice(1) : cmd.key)
    items.push({ key: cmd.key, label: cmd.label, description: cmd.description, source: 'clawbench' })
  }
  if (isACP.value) {
    const toSlash = (name) => (name.startsWith('/') ? name : '/' + name)
    for (const cmd of effectiveCommands.value) {
      const canonical = cmd.name.startsWith('/') ? cmd.name.slice(1) : cmd.name
      if (!canonical || seen.has(canonical)) continue
      seen.add(canonical)
      items.push({ key: toSlash(cmd.name), label: toSlash(cmd.name), description: cmd.description, source: 'agent' })
    }
  }
  return items
})

// ── Shared completion-menu wiring ──
// Every menu (slash / skill / @) writes the edited text back to the same
// textarea and restores the caret. Both callbacks are identical across menus,
// so they live here once rather than being copy-pasted per menu — the third
// menu used to add a third verbatim copy.

/** Write the trigger-stripped text back and restore the caret after it. */
function applyCompletionText(value, caret) {
  inputText.value = value
  nextTick(() => {
    const el = textareaRef.value
    if (!el) return
    el.focus()
    el.setSelectionRange(caret, caret)
  })
}

/** Return focus to the textarea after a selection closed the menu. */
function focusTextareaAfterSelect() {
  nextTick(() => textareaRef.value?.focus())
}

const commandMenuItems = computed(() => {
  // Establish the reactive dependency on the caret position.
  void caretVersion.value
  const trigger = parseSlashQuery(inputText.value, currentCaret())
  const all = slashCandidates.value
  if (!trigger) return []
  if (!trigger.query) return all
  const matched = []
  for (const item of all) {
    const m = fuzzyMatch(trigger.query, item.label)
    if (!m) continue
    matched.push({ ...item, positions: m.positions, score: m.score })
  }
  matched.sort((a, b) => (b.score || 0) - (a.score || 0))
  return matched
})

const commandMenu = useCompletionMenu({
  items: commandMenuItems,
  getTrigger: () => parseSlashQuery(inputText.value, currentCaret()),
  getText: () => inputText.value,
  closeOnSelect: true,
  onSelect: focusTextareaAfterSelect,
  // Replace the typed "/query" token in place with "/command " so any text the
  // user already typed around the slash survives (mirrors the @ menu's
  // range-based edit; only the replacement differs).
  buildReplacement: (item) => item.key + ' ',
  applyText: applyCompletionText,
})

// ── Skill candidates ("#" prefix) ──
// Every discovered skill, referenced explicitly as "#name". Selecting inserts
// "#name " and the backend injects an instruction to read that SKILL.md (see
// internal/handler/skill_command.go). The list is fetched lazily the first time
// the trigger appears — the same pattern as the @ file sources.
//
// Unlike the "/" menu, the trigger may sit ANYWHERE a token starts: "#" is
// ClawBench's own protocol (the server scans the message for "#name" tokens),
// so the user can describe the problem first and name the skill afterwards.
//
// Also unlike "/", this is NOT gated on ACP transport: the injection is done
// server-side and works for CLI backends too. It is also NOT gated on the
// skills master switch, which only governs AUTOMATIC injection.
const skillMenuItems = computed(() => {
  // Establish the reactive dependency on the caret position.
  void caretVersion.value
  const trigger = parseHashQuery(inputText.value, currentCaret())
  if (!trigger) return []
  const all = skillMenuRows().map((s) => ({
    // key carries the "#" because it drives the inserted text ("#name "); the
    // label does not, so the row reads "pdf" rather than "#pdf".
    key: '#' + s.name,
    label: s.name,
    description: s.description,
    source: 'skill',
    // The owning AI backend(s), rendered as a suffix after the name so a skill
    // installed for one tool is recognizable at a glance. Empty for non-native
    // sources (user dir / git repo / shared dir), which have no single owner.
    skillBackends: s.backends,
  }))
  if (!trigger.query) return all
  const matched = []
  for (const item of all) {
    const m = fuzzyMatch(trigger.query, item.label)
    if (!m) continue
    matched.push({ ...item, positions: m.positions, score: m.score })
  }
  matched.sort((a, b) => (b.score || 0) - (a.score || 0))
  return matched
})

const skillMenu = useCompletionMenu({
  items: skillMenuItems,
  getTrigger: () => parseHashQuery(inputText.value, currentCaret()),
  getText: () => inputText.value,
  closeOnSelect: true,
  onSelect: focusTextareaAfterSelect,
  buildReplacement: (item) => item.key + ' ',
  applyText: applyCompletionText,
})

/**
 * Fetch the skill list on the first "#" trigger, then refresh the menu.
 *
 * The fetch is async, so the menu cannot open from the keystroke alone: at that
 * moment the candidate list is still empty and refresh() hides an empty menu.
 * Refreshing once the list arrives is what actually opens it — the same reason
 * ensureFileSourcesLoaded exists for the @ menu.
 *
 * The late refresh is gated on the textarea still being focused, so a fetch that
 * resolves after the user typed "#", clicked away (blur closed the menu) and
 * moved on does not resurrect a menu they already dismissed.
 */
function ensureSkillsMenuLoaded() {
  if (skillMenuRows().length > 0) return
  void ensureSkillsLoaded().then(() => {
    if (isTextareaFocused.value) skillMenu.refresh()
  })
}

// ── @ file reference candidates ──
const recentFiles = useRecentFiles()
const { recentShares, fetchRecentShares } = useShareIn()
const { recentUploads, fetchRecentUploads } = useUploadRecent()
const atSearch = useAtFileSearch()
const fileSourcesLoaded = ref(false)

/**
 * Caret position for @-trigger parsing. The textarea's selectionStart is only
 * meaningful while it is focused and its DOM value matches the bound text;
 * otherwise (programmatic draft restore, blurred input) treat the caret as the
 * end of the text so a trailing "@query" still resolves.
 */
function currentCaret() {
  const el = textareaRef.value
  if (!el || el.value !== inputText.value) return inputText.value.length
  if (typeof el.selectionStart === 'number') return el.selectionStart
  return inputText.value.length
}

// selectionStart is a plain DOM property — Vue cannot track it. This counter is
// bumped on every caret move so computeds that parse the caret re-evaluate
// (otherwise the candidate list would stay filtered by the previous query).
const caretVersion = ref(0)

/**
 * The live `@` query ('' when there is no trigger or the trigger is bare `@`).
 * Shared by the candidate list and the project-wide search watcher so both read
 * the same trigger — parsing twice invites them to disagree after a caret move.
 */
const atQueryText = computed(() => {
  void caretVersion.value
  return parseAtQuery(inputText.value, currentCaret())?.query ?? ''
})

const fileMenuItems = computed(() => {
  const query = atQueryText.value

  // Group members come FIRST: in a group chat an @ is usually about naming a
  // speaker, and the roster is short. Only active members are listed.
  const memberItems = props.isGroupSession
    ? buildMemberCandidates(props.groupMembers || [], query).map(item => ({
        key: item.key,
        label: item.label,
        description: item.description,
        source: 'agent',
        isMember: true,
        mentionMemberId: item.mentionMemberId,
        // Prefer the MEMBER's own avatar snapshot; only fall back to the
        // underlying AGENT's avatar when the member has none, so two instances
        // of the same agent keep distinct avatars (mirrors
        // useGroupMembers.resolveSpeaker).
        memberAgentId: item.agentId || '',
        memberBackend: item.backend || '',
        memberAvatar: item.avatar || (item.agentId ? getAgentAvatar(item.agentId) : ''),
        // The underlying real agent name (only set when the nickname was
        // auto-derived), so the row can disclose which agent it names.
        memberAgentName: item.agentName || '',
        // Same per-character highlight contract as file rows: the shared menu
        // marks `positions` inside the label. Without these a member name would
        // render unhighlighted while filenames highlight.
        positions: item.positions,
        score: item.score,
      }))
    : []

  const sources = {
    recentOpen: recentFiles.entries.value.map(e => ({ path: e.path })),
    // Every entry type the listing can return — files, images AND directories.
    // Filtering on `type === 'file'` silently dropped images/PDFs (the backend
    // tags them 'image') and directories. isDir rides along so the select
    // handler can attach a directory with the right flag.
    currentDir: store.state.dirEntries.map(e => ({
      path: joinPath(store.state.currentDir, e.name),
      isDir: e.type === 'dir',
    })),
    recentRef: recentReferencedFiles.value.map(r => ({ path: r.path, isDir: r.isDir })),
    recentUpload: recentUploads.value.map(u => ({ path: u.path })),
    recentShare: recentShares.value.map(s => ({ path: s.path })),
    // Project-wide search hits — only for the query they were fetched for, so a
    // fresh bare "@" (or a different query) never shows stale unrelated files.
    global: query && atSearch.hitsQuery.value === query
      ? atSearch.hits.value.map(h => ({ path: h.path, isDir: h.isDir }))
      : [],
  }
  const attached = props.attachedFiles.map(f => f.path)
  // Every file row shows its type icon (the shared menu renders it when present).
  // The project root lets absolute attachment paths match relative candidates.
  const fileItems = buildFileCandidates(sources, query, attached, store.state.projectRoot)
    .map(item => ({ ...item, icon: FileIcon }))
  return [...memberItems, ...fileItems]
})

const fileMenu = useCompletionMenu({
  items: fileMenuItems,
  getTrigger: () => parseAtQuery(inputText.value, currentCaret()),
  getText: () => inputText.value,
  closeOnSelect: false,
  stickyAfterSelect: true,
  // A member pick is a one-shot insertion (close); a file pick browses the list
  // (keep open). Without this, the member pick would re-arm sticky and the next
  // refresh would re-open the roster.
  closeOnSelectFor: (item) => item.isMember === true,
  onSelect: (item) => {
    // A member pick adds a CARD (rendered in the attachment strip), not text.
    // Writing the raw protocol tag into the textarea is what made the input
    // show the raw group-mention cb-schedule block; the card carries the same identity and is
    // serialized back to the tag only at send time.
    if (item.isMember) {
      emit('add-mention', {
        memberId: item.mentionMemberId,
        name: item.label,
        agentId: item.memberAgentId,
        memberAvatar: item.memberAvatar,
        backend: item.memberBackend,
      })
      return
    }
    emit('add-attached', item.key, item.isDir === true)
  },
  // A file selection just removes the trigger (the attach handler owns it); a
  // member selection ALSO just removes the trigger — the card is the payload.
  buildReplacement: () => '',
  applyText: applyCompletionText,
})

// Project-wide search follows the @ query. Typing replaces the pending search
// (debounced inside the composable); clearing the query drops the hits so a
// fresh bare "@" never shows results from an earlier word.
watch(atQueryText, (q) => {
  if (historyNavSuppressMenu) return
  if (q) atSearch.schedule(q)
  else atSearch.clear()
})

// Results land after the debounce. Refresh so the popup opens on them (or grows
// a list the local sources already opened). Gated on focus for the same reason
// as the share/upload fetch below: a late refresh would resurrect a menu the
// user dismissed by clicking away.
watch(atSearch.hits, () => {
  if (historyNavSuppressMenu) return
  if (isTextareaFocused.value) fileMenu.refresh()
})

// Lazily load the share/upload sources the first time an @ trigger appears,
// then merge them in. Menus elsewhere only fetch these when the attach drawer
// opens. After the fetch resolves the candidate list changes, so the menu is
// refreshed — otherwise an @ typed while both sources (and the current dir)
// were empty would leave the menu hidden until the next keystroke.
//
// The refresh is gated on the textarea still being focused: this fetch is slow
// enough that the user can type "@", click away (blur closes the menu) and only
// then have it resolve. Without the guard the late refresh would resurrect a
// menu the user had already dismissed — refresh() has no way to tell "the menu
// was never shown" from "the user just closed it".
let fileSourcesPromise = null
function ensureFileSourcesLoaded() {
  if (fileSourcesLoaded.value) return fileSourcesPromise
  fileSourcesLoaded.value = true
  fileSourcesPromise = Promise.all([fetchRecentShares(), fetchRecentUploads()])
    .then(() => {
      if (isTextareaFocused.value) fileMenu.refresh()
    })
    .catch(() => {
      // Allow a later attempt after a transient failure.
      fileSourcesLoaded.value = false
      fileSourcesPromise = null
    })
  return fileSourcesPromise
}

// Menu visibility: driven by the composables' refresh(), which reads the
// current trigger from the text/caret. Kept as refs so the rest of the
// component (and existing tests) can observe them.
const showCommandMenu = commandMenu.show
const commandMenuIndex = commandMenu.activeIndex
const showFileMenu = fileMenu.show
const fileMenuIndex = fileMenu.activeIndex
const showSkillMenu = skillMenu.show
const skillMenuIndex = skillMenu.activeIndex

function onCommandMenuShowChange(v) {
  if (!v) commandMenu.close()
}
function onFileMenuShowChange(v) {
  if (!v) fileMenu.close()
}
function onSkillMenuShowChange(v) {
  if (!v) skillMenu.close()
}

/**
 * Dismiss all completion popups together.
 *
 * The slash-command, @ file and # skill menus are the same kind of popup
 * anchored to the same textarea, so every dismissal site must close all of
 * them — otherwise one menu survives a lifecycle event that dismisses another
 * (the @ menu used to stay open after a blank click or a tab switch, because
 * only the command menu was closed on blur).
 */
function closeCompletionMenus() {
  commandMenu.close()
  fileMenu.close()
  skillMenu.close()
}

// Recompute every menu whenever the input text changes. A history entry loaded
// by ArrowUp/ArrowDown must not pop the menu. currentCaret() tolerates the
// textarea DOM lagging the ref (programmatic restore), so this stays sync.
// Share/upload sources are fetched as soon as an @ trigger appears — not only
// once the menu is visible, so an empty current dir does not suppress the
// merge from those two remote sources. The skill list is fetched lazily the
// same way, on the first "#" trigger.
watch(inputText, () => {
  if (historyNavSuppressMenu) return
  commandMenu.refresh()
  if (parseAtQuery(inputText.value, currentCaret())) ensureFileSourcesLoaded()
  fileMenu.refresh()
  if (parseHashQuery(inputText.value, currentCaret())) ensureSkillsMenuLoaded()
  skillMenu.refresh()
})

// Selection/caret moves (arrow keys inside the textarea, clicks) can enter or
// leave a trigger without changing the text — re-evaluate both menus on those
// events (both are caret-aware now).
// The counter is only bumped when the caret actually moved: applyText() calls
// setSelectionRange(), which synchronously fires selectionchange again, and an
// unconditional bump would loop forever.
let lastCaret = -1
function onTextareaSelectionChange() {
  if (historyNavSuppressMenu) return
  // selectionchange is a document-level event: it also fires when the user
  // selects text anywhere else — e.g. clicking a chat message to select a word.
  // The caret is only meaningful while the textarea owns focus. Refreshing on
  // an unfocused change reopens the menu that the blur just closed, so a click
  // on chat text appeared to "not close" the menu (it closed, then immediately
  // reopened) and needed several clicks to win.
  if (!isTextareaFocused.value) return
  const caret = currentCaret()
  if (caret !== lastCaret) {
    lastCaret = caret
    caretVersion.value++
  }
  if (parseAtQuery(inputText.value, caret)) ensureFileSourcesLoaded()
  commandMenu.refresh()
  fileMenu.refresh()
  if (parseHashQuery(inputText.value, caret)) ensureSkillsMenuLoaded()
  skillMenu.refresh()
}

// Default to first item when the command list changes (VSCode-style).
watch(commandMenuItems, () => {
  if (commandMenu.show.value && commandMenuIndex.value < 0) commandMenuIndex.value = 0
})
watch(skillMenuItems, () => {
  if (skillMenu.show.value && skillMenuIndex.value < 0) skillMenuIndex.value = 0
})

// Scroll the highlighted item into view. Menus are teleported to <body>, so
// query from document rather than the component root.
function scrollActiveIntoView(idx) {
  if (idx < 0) return
  nextTick(() => scrollElementIntoView(document, '[data-completion-idx]', idx))
}
watch(commandMenuIndex, scrollActiveIntoView)
watch(fileMenuIndex, scrollActiveIntoView)
watch(skillMenuIndex, scrollActiveIntoView)

function handleCommandSelect(cmd) {
  // Route through the composable so the trigger range is removed + menu closed
  // with the same code path as the keyboard. `source` disambiguates a built-in
  // and an agent command that share a name.
  commandMenu.selectByKey(cmd.key, cmd.source)
}

function handleSkillSelect(item) {
  skillMenu.selectByKey(item.key, item.source)
}

function handleFileSelect(item) {
  fileMenu.selectByKey(item.key)
}

// ── Input history navigation (ArrowUp/ArrowDown) ──────────
// Per-session, in-memory only. Derived from the session's persisted user
// messages (queued messages are not in this array at all), newest first. Each
// entry carries both the text and the attached files so a history restore can
// rebuild both.
const historyInputs = computed(() => {
  const msgs = props.messages || []
  const list = []
  for (let i = msgs.length - 1; i >= 0; i--) {
    const m = msgs[i]
    if (m.role !== 'user') continue
    const text = typeof m.content === 'string' ? m.content.trim() : ''
    const files = Array.isArray(m.files) ? m.files : []
    if (text) list.push({ text, files })
  }
  return list
})

// Navigation position. -1 = not navigating (fresh input). Valid positions walk
// the history from newest (0) to oldest (len-1).
const historyIndex = ref(-1)
// Input state captured when entering history navigation, so ArrowDown can return
// to what the user was typing (text + attachments) before they browsed history.
const historyDraft = ref({ text: '', files: [] })
// Suppress the @ / slash autocomplete menus while history navigation replaces
// the input programmatically (a history entry starting with @ or / must not
// pop the menu).
let historyNavSuppressMenu = false

function resetInputHistory() {
  historyIndex.value = -1
  historyDraft.value = { text: '', files: [] }
}

// Logical row of the caret: the count of explicit newlines before it. Only a
// fallback — a soft-wrapped line has one logical row but several visual ones,
// and the caret guard below is about visual rows. Used when the layout cannot
// be measured (see measureCaretVisualRows).
function textareaLogicalCursorRow(el) {
  const text = el.value
  const pos = el.selectionStart ?? text.length
  let row = 0
  for (let i = 0; i < pos; i++) {
    if (text[i] === '\n') row++
  }
  return row
}

// Shared history step used by both ArrowUp/ArrowDown and horizontal swipe on the
// textarea. `isUp` = newer → older (ArrowUp / swipe left), `false` = older →
// newer (ArrowDown / swipe right). `isGesture` skips the keyboard-only multiline
// caret guard (a swipe has no caret to protect). Returns true when the
// navigation consumed the event.
function stepHistory(isUp, isGesture = false) {
  const el = textareaRef.value
  if (!el) return false
  const text = inputText.value
  // In a multiline input, ArrowUp navigates history only from the first row and
  // ArrowDown only from the last row; elsewhere the arrows move the caret. A
  // swipe gesture has no caret conflict, so this guard applies to keyboard only.
  //
  // "Row" must mean VISUAL row, not logical: a long line with no `\n` wraps and
  // still has rows above the caret, so counting newlines would let ArrowUp jump
  // to history mid-draft. Measure the real wrapping, and only fall back to the
  // logical count when the layout is unmeasurable (jsdom, hidden textarea).
  if (!isGesture) {
    const measured = measureCaretVisualRows(el)
    const caretRow = measured ? measured.caretRow : textareaLogicalCursorRow(el)
    const lastRow = measured
      ? measured.totalRows - 1
      : (inputText.value.match(/\n/g) || []).length
    if (isUp && caretRow > 0) return false
    if (!isUp && caretRow < lastRow) return false
  }
  if (historyInputs.value.length === 0) return false

  const chatContext = useChatContext()
  const applyHistoryText = (entry) => {
    historyNavSuppressMenu = true
    inputText.value = entry.text
    // Restore the entry's attached files: replace the current attachments with
    // the history message's files (normalized, in case legacy string entries
    // are present).
    chatContext.attachedFiles.value = (entry.files || [])
      .map(f => normalizeFileEntry(f))
      .filter(f => f && f.path)
    // Reset the caret to the end so the multiline guard's cursor-row check
    // (selectionStart-based) never reads a stale position from the old text.
    const ta = textareaRef.value
    if (ta) {
      const end = entry.text.length
      ta.setSelectionRange(end, end)
    }
  }
  if (isUp) {
    // From fresh input (or while editing a history entry), capture the current
    // text and attachments once so ArrowDown can restore them.
    if (historyIndex.value === -1 && (text.trim() || chatContext.attachedFiles.value.length > 0)) {
      historyDraft.value = {
        text,
        files: chatContext.attachedFiles.value.slice(),
      }
    }
    historyIndex.value = Math.min(historyIndex.value + 1, historyInputs.value.length - 1)
    applyHistoryText(historyInputs.value[historyIndex.value])
  } else {
    if (historyIndex.value <= -1) {
      // Already at (or below) the draft position: a further ArrowDown must not
      // clear the input — the user's typed draft stays put so they can ArrowUp
      // back into history again.
      return false
    }
    historyIndex.value -= 1
    if (historyIndex.value < 0) {
      // Back to the fresh-input position: restore the captured draft. Keep the
      // draft intact (no reset) so the next ArrowDown stays here instead of
      // clearing the input.
      applyHistoryText(historyDraft.value)
    } else {
      applyHistoryText(historyInputs.value[historyIndex.value])
    }
  }
  nextTick(() => {
    historyNavSuppressMenu = false
  })
  return true
}

function handleHistoryKeydown(e) {
  if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return false
  // Shift+ArrowUp/Down extends or shrinks the selection, and that belongs to the
  // browser: letting the key through keeps the caret inside the draft, whereas
  // taking it would replace the whole input with a history entry the moment the
  // selection reaches the first row.
  if (e.shiftKey) return false
  // Vertical swipe style: single step per gesture, but keyboard arrows must not
  // accidentally trigger on a repeat-held key while navigating within a
  // multiline textarea — the multiline guard in stepHistory handles that.
  if (!stepHistory(e.key === 'ArrowUp')) return false
  e.preventDefault()
  return true
}

// ── Horizontal swipe history navigation (touch on the textarea, inactive only) ──
// When the textarea is NOT focused, left/right swipes step the input history
// (left = newer → older, right = older → newer). An inactive textarea has no
// caret/scroll conflicts, so horizontal swipe is a clean, low-conflict gesture.
// While focused, the keyboard ArrowUp/ArrowDown history navigation applies
// instead (swipes are left untouched so the input keeps native touch behavior).
const SWIPE_HISTORY_THRESHOLD = 60 // px horizontal
const SWIPE_HISTORY_MAX_DURATION = 400 // ms

let swipeStartX = 0
let swipeStartY = 0
let swipeStartTime = 0

function resetSwipeGesture() {
  swipeStartX = 0
  swipeStartY = 0
  swipeStartTime = 0
}

function onTextareaTouchStart(e) {
  if (props.inputDisabled) return
  // Only the inactive textarea is a swipe surface; while focused the input
  // keeps native touch behavior (caret placement, text scroll).
  if (isTextareaFocused.value) return
  const touch = e.touches[0]
  if (!touch) return
  if (e.touches.length !== 1) {
    resetSwipeGesture()
    return
  }
  swipeStartX = touch.clientX
  swipeStartY = touch.clientY
  swipeStartTime = Date.now()
}

function onTextareaTouchEnd(e) {
  const touch = e.changedTouches[0]
  if (!touch) return
  const deltaX = touch.clientX - swipeStartX
  const deltaY = touch.clientY - swipeStartY
  const duration = Date.now() - swipeStartTime
  resetSwipeGesture()
  if (duration > SWIPE_HISTORY_MAX_DURATION) return
  // Horizontal-dominant only: ignore vertical swipes (|deltaY| >= |deltaX|) so
  // scrolling the message list keeps working naturally.
  if (Math.abs(deltaY) >= Math.abs(deltaX)) return
  if (Math.abs(deltaX) < SWIPE_HISTORY_THRESHOLD) return
  // Swipe left = newer → older (deltaX < 0), swipe right = older → newer.
  // Gesture path skips the keyboard-only multiline caret guard.
  stepHistory(deltaX < 0, true)
}

function onTextareaTouchCancel() {
  resetSwipeGesture()
}

function onTextareaKeydown(e) {
  // IME composition (e.g. Chinese pinyin candidate selection): the browser/IME
  // owns the keystroke — Enter commits the candidate to the input instead of
  // submitting the message.
  if (isImeCompositionEvent(e)) return
  // Menu keyboard navigation takes priority (slash menu, then @ files, then # skills).
  if (commandMenu.handleKeydown(e)) return
  if (fileMenu.handleKeydown(e)) return
  if (skillMenu.handleKeydown(e)) return
  // Input history navigation (ArrowUp/ArrowDown), only when the input is active
  if (handleHistoryKeydown(e)) return
  // Touch devices with mobileEnterToSend off (default): let plain Enter insert
  // a newline natively; Ctrl+Enter / Cmd+Enter still submits for external keyboards.
  // Shift stays excluded so Ctrl/Cmd+Shift+Enter keeps meaning "newline" here,
  // matching the desktop branch below where any modifier blocks a plain send.
  if (mobileEnterInsertsNewline.value) {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey) {
      e.preventDefault()
      // Same rule as handleSendClick: an empty composer (no text) is not a
      // message. Swallow the keystroke rather than sending — a bare Ctrl/Cmd+Enter
      // has no native newline meaning to preserve here.
      if (inputText.value.trim()) dispatchSend(inputText.value.trim())
    }
    return
  }
  // Default: Enter (without modifier) sends
  if (e.key === 'Enter' && !e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey) {
    e.preventDefault()
    dispatchSend(inputText.value.trim())
  }
}

/**
 * The single send path for every entry point (send button, Enter, quick menu).
 *
 * "/btw <question>" is intercepted here and emitted as its own event instead of
 * 'send': the question is answered by ClawBench's summary model, not the
 * session's agent, so it must not reach the normal send/queue pipeline. Routing
 * every caller through this function keeps the three entry points from drifting
 * (a /btw typed then submitted with the send button must behave identically to
 * one submitted with Enter).
 */
function dispatchSend(text) {
  // 超量正文统一在这里拦：发送按钮、Enter、快捷菜单都汇到这一个函数，分散在
  // 各入口判断迟早会漏一条（Enter 就差点漏了）。
  // 快捷命令（/btw …）本来就走文本协议、不是消息正文，不拦。
  if (exceedsPasteLimit(text) && parseBtwCommand(text) === null) {
    void confirmSendTooLarge()
    return
  }
  const btwQuestion = parseBtwCommand(text)
  if (btwQuestion !== null) {
    // A bare "/btw" carries no question; leave it in the input so the user can
    // finish typing rather than firing an empty request.
    if (!btwQuestion) return
    emit('btw', btwQuestion)
    return
  }
  emit('send', text)
}

// Keyboard detection for iOS (no adjustResize) — activates visualViewport monitoring
// when textarea is focused so App.vue can compensate the layout.
const chatKeyboard = useChatKeyboard()

// Stop button state.
//
// Two behaviours, chosen per click:
//   - group chat WITH somebody speaking right now → the click opens the "who to
//     stop" menu (ChatStopMenu). Opening the menu IS the deliberate first step,
//     so picking a member needs no second confirm;
//   - everything else (single chat, or a group turn where nobody is streaming —
//     e.g. the host is routing between rounds) → the original two-click confirm,
//     because that one stops the WHOLE turn and drops the queue.
const stopPrimed = ref(false)
const cancelling = ref(false)
const stopMenuOpen = ref(false)
const stopBtnRef = ref(null)
const hasStopTargets = computed(() => props.isGroupSession && props.stopTargets.length > 0)
/** Only one voice → no menu: the button stops that member itself. A one-row
 *  menu would be an extra tap for the same outcome. The two-click confirm is
 *  KEPT on this path: without the menu there is no deliberate "I picked
 *  someone" step left, and a single stray tap must not cut a reply. */
const soleStopTarget = computed(() => (props.stopTargets.length === 1 ? props.stopTargets[0] : null))
/** The member captured when the button was armed. Confirming must stop THAT
 *  member: by the second click the speaker may have changed, and stopping
 *  whoever happens to be talking now is not what the user aimed at. */
const primedSoleTargetId = ref('')
const stopTitle = computed(() => {
  const sole = soleStopTarget.value
  if (sole) {
    return stopPrimed.value
      ? t('chat.input.confirmStopMember', { name: sole.name })
      : t('chat.input.stopThisMember', { name: sole.name })
  }
  if (hasStopTargets.value) return t('chat.input.stopMenuOpen')
  return stopPrimed.value ? t('chat.input.confirmStop') : t('chat.input.stopGenerating')
})
const stopMachine = createStopButtonMachine({
  onConfirm: () => {
    const memberId = primedSoleTargetId.value
    primedSoleTargetId.value = ''
    if (memberId) {
      // The member finished while the button was armed: say nothing rather than
      // stopping the next speaker or the whole turn.
      if (props.stopTargets.some((target) => target.id === memberId)) emit('stop-member', memberId)
      return
    }
    cancelling.value = true
    emit('cancel')
  },
  onPrimeReset: () => {
    stopPrimed.value = false
    primedSoleTargetId.value = ''
  },
})

function handleStopClick() {
  if (soleStopTarget.value) {
    // Arm (and remember WHO), or confirm that same member on the second click.
    if (!stopPrimed.value) primedSoleTargetId.value = soleStopTarget.value.id
  } else if (hasStopTargets.value) {
    // Drop any armed confirm: the send button is hidden while `stopPrimed` is
    // set, so a leftover prime would keep it hidden behind the menu.
    stopPrimed.value = false
    stopMachine.reset()
    stopMenuOpen.value = !stopMenuOpen.value
    return
  } else {
    // Nobody is speaking: the whole-turn cancel.
    primedSoleTargetId.value = ''
  }
  const result = stopMachine.click()
  stopPrimed.value = result.primed
  if (result.confirmed) {
    stopPrimed.value = false
  }
}

/** "Stop all" inside the menu = the original whole-turn cancel. */
function handleStopAll() {
  cancelling.value = true
  emit('cancel')
}

// The menu must not outlive what it lists: a turn that ended, or a roster of
// speakers that all finished, would leave clickable rows for nothing.
watch(() => props.loading, (running) => { if (!running) stopMenuOpen.value = false })
watch(() => props.stopTargets.length, (n) => { if (n === 0) stopMenuOpen.value = false })

// Per-session draft cache: save input text when switching away, restore when
// switching back. Backed by a module-level store (not component state) so the
// draft survives the component remount caused by an SPA project switch — see
// chatDraftStore.ts for why.

// Android WebView recovery. Deleting a non-collapsed selection in one go kills
// the IME's InputConnection, after which every keystroke is dropped silently —
// the chat input becomes unresponsive until its textarea is rebuilt.
// `inputEpoch` is the textarea's :key; the rebuild is what restores input.
//
// The rebuild removes the focused element, so the browser fires `blur` and
// `onTextareaBlur` runs: it closes both completion menus and calls
// chatKeyboard.debounceDeactivate(). Closing the menus is what we want anyway —
// the deleted selection took the `@query`/`/query` trigger with it. The
// debounced deactivate is cancelled by the focus() below, which lands in the
// same nextTick and well inside its 150ms window.
const {
  inputEpoch,
  onBeforeInput: onRecoveryBeforeInput,
  onInput: onRecoveryInput,
  reset: resetInputRecovery,
} = useSelectAllDeleteRecovery({
  getElement: () => textareaRef.value,
  onRebuilt: () => {
    // focus() re-fires onTextareaFocus, but not before this runs — set the flag
    // now so the selectionchange guard sees a focused textarea and refreshes
    // the menus' trigger state.
    isTextareaFocused.value = true
    // The inline height lived on the removed node; recompute it for the new one.
    autoResizeTextarea()
  },
})

watch(effectiveSessionId, (newId, oldId) => {
  // History navigation is per-session: a session switch must start fresh from
  // the new session's newest history entry.
  resetInputHistory()
  // A detection whose input event never arrived must not survive into the next
  // session's first keystroke.
  resetInputRecovery()
  // Save draft from the old session
  if (oldId) {
    const text = inputText.value
    if (text) {
      setChatDraft(oldId, text)
    }
    // Don't delete existing draft when inputText is empty — saveDraft() may have
    // already saved it before clearInputPreserveDraft() cleared the visible text.
    // Only clearInput() (called after message send) explicitly deletes the draft.
  }
  // Restore draft for the new session (or clear if none). This also runs on the
  // remount after a project switch: currentSessionId is reset to '' first, then
  // initSessionFromAPI() sets the restored session id, firing this watcher.
  inputText.value = newId ? getChatDraft(newId) : ''
  // autoResizeTextarea is called automatically by the inputText watcher
})

// On session switch, restore the persisted recommendation for that session into
// its own slot (immediate if already cached, otherwise fetched) — the displayed
// value is derived from the active session's slot, so no cross-session leakage.
watch(effectiveSessionId, () => {
  // A new conversation starts with a collapsed banner, and never inherits the
  // previous session's accept confirmation.
  recommendationExpanded.value = false
  endAcceptFeedback()
  // The recommendation for the new session is fetched once its last assistant
  // message is loaded (see the lastAssistantMsgId watcher), so we don't need to
  // fetch here with a possibly-unloaded message id.
})

const quoteItems = computed(() => props.quotes.length > 0
  ? props.quotes
  : props.quoteData ? [props.quoteData] : [])

/** Staged group member cards (@ cards) shown in the attachment strip. */
const mentionItems = computed(() => props.mentions || [])

// When a new assistant message starts streaming, any previously surfaced
// recommendation belongs to the last completed reply and is stale — invalidate
// the active session's slot so the in-flight value can't be reused.
watch(() => props.loading, (val) => {
  if (val && effectiveSessionId.value) {
    // A new turn supersedes both the recommendation and its accept confirmation.
    endAcceptFeedback()
    rec.invalidate(effectiveSessionId.value)
  }
})

const hasInputContent = computed(() => inputText.value.trim() || props.attachedFiles.length > 0 || quoteItems.value.length > 0 || mentionItems.value.length > 0)

// The tags row must render only when it has VISIBLE children. pendingFiles
// retains completed (non-uploading) entries as a mirror of attachedFiles, but
// AttachmentTags only draws in-flight ones — counting those mirrors here would
// mount a childless container whose padding shows as dead vertical space.
//
// While the attachment sheet is open the picker owns the progress display (its
// Uploads tab), and nothing it uploads may reach the composer before OK. Showing
// the in-flight cards here as well produced the reported #629 flash: the card
// unmounted the instant `uploading` flipped false, so the strip went from one
// card to none and the file looked lost.
const visiblePendingFiles = computed(() =>
  attachDrawer.effectiveOpen.value ? [] : pendingFiles.value,
)
const hasAttachmentTags = computed(() =>
  quoteItems.value.length > 0
  || mentionItems.value.length > 0
  || props.attachedFiles.length > 0
  || visiblePendingFiles.value.some(f => f.uploading),
)

// Recently referenced files, offered as candidates by the `@` file menu (NOT by
// the attachment sheet — that tab was removed as noise).
const recentReferencedFiles = computed(() => {
  return computeRecentReferencedFiles(props.messages, props.attachedFiles, props.currentFile?.path)
})

function handleCreateClick() {
  // Always open the agent selector, even with a single agent — a one-tap
  // "create" here is easy to mis-tap on mobile and would create an empty
  // session. Requiring an explicit agent selection prevents accidental
  // session creation. 始终弹专家选择器（哪怕只有一个专家）——
  // 一次误触即建空会话在移动端很容易发生，强制选择专家可避免误建。
  emit('show-agent-selector')
}

async function handleArchive() {
  if (!effectiveSessionId.value) return
  const confirmed = await dialog.confirm(t('chat.archive.confirm'), {
    confirmText: t('chat.actions.archiveSession'),
    extraText: t('chat.archive.destroyBtn'),
    extraPrimedText: t('chat.archive.destroyBtnPrimed'),
    onExtraAction: () => emit('destroy-session'),
  })
  if (confirmed) {
    emit('archive-session')
  }
}

/** Remove (彻底删除) the current conversation. Confirms first — this drops the
 *  history for good, unlike archive which only hides it. The copy has no title
 *  placeholder: the button acts on "the session you are looking at", which is
 *  what the user is already reading. Only the parent owns the draft bookkeeping,
 *  so the delete itself is emitted. */
async function handleDestroy() {
  if (!effectiveSessionId.value) return
  const key = props.chatRunning ? 'session.confirmDestroyCurrentRunning' : 'session.confirmDestroyCurrent'
  const confirmed = await dialog.confirm(t(key), {
    confirmText: t('chat.actions.destroySession'),
    title: t('chat.actions.destroySession'),
    dangerous: true,
  })
  if (confirmed) emit('destroy-session')
}

/** Share the current conversation. The parent owns the dialog and snapshots the
 *  session id, so switching sessions while it is open cannot retarget it. */
function handleShare() {
  if (!effectiveSessionId.value) return
  // Keyboard shortcut / stale render can still reach this after the switch was
  // flipped in settings.
  if (!shareAllowed.value) { notifyFeatureDisabled(); return }
  emit('share-session')
}

function autoResizeTextarea() {
  const el = textareaRef.value
  if (!el) return
  el.style.height = 'auto'
  const computed = getComputedStyle(el)
  // Line-height resolves to px (--input-line-height is a px value). Fall back to
  // that token's own 18px rather than a ratio, so the cap stays a whole number
  // if getComputedStyle ever comes back empty.
  const lineHeight = parseFloat(computed.lineHeight) || 18
  const paddingTop = parseFloat(computed.paddingTop) || 0
  const paddingBottom = parseFloat(computed.paddingBottom) || 0
  const maxContentHeight = lineHeight * 10
  const maxHeight = maxContentHeight + paddingTop + paddingBottom
  el.style.height = Math.min(el.scrollHeight, maxHeight) + 'px'
}

function onTextareaFocus() {
  chatKeyboard.activate()
  autoResizeTextarea()
  isTextareaFocused.value = true
  stopPlaceholderRotation()
}

function onTextareaBlur() {
  chatKeyboard.debounceDeactivate()
  autoResizeTextarea()
  isTextareaFocused.value = false
  // Start rotation when unfocused (only if empty input)
  if (!inputText.value.trim()) {
    startPlaceholderRotation()
  }
  // Close BOTH completion menus when the textarea loses focus (clicking menu
  // items uses @mousedown.prevent so blur won't fire for those interactions).
  // Both menus share one lifecycle: they are the same kind of popup anchored to
  // the same textarea, so a blur that dismisses one must dismiss the other.
  // Closing only the command menu left the @ file menu hovering after a click
  // on blank space or a switch to another tab.
  nextTick(() => {
    closeCompletionMenus()
  })
}

// Watch inputText changes (both user input and programmatic changes like draft restore)
// to ensure textarea height stays in sync with content
watch(inputText, () => nextTick(() => autoResizeTextarea()))

// Drain text and attachments queued by other features (e.g. "analyze this
// issue/PR", an app referencing a screenshot). The producer may run before this
// component is mounted, so the value is polled reactively rather than delivered
// via an event.
//
// Attachments go through the same pending-send list as pasted files: the user
// still sees the chips and presses send themselves. Paths are already validated
// by the platform (inside `.clawbench/uploads/`), so there is nothing to upload
// here.
watch(pendingChatInputRef, () => {
  const pending = consumePendingChatInput()
  if (!pending) return
  if (pending.text) injectToInput(pending.text)
  if (pending.files.length > 0) {
    const chatContext = useChatContext()
    for (const path of pending.files) chatContext.addAttachedFile(path, false)
  }
}, { immediate: true })

function onPaste(e) {
  const now = Date.now()
  if (now - lastPasteTimestamp < 300) {
    if (e.cancelable) e.preventDefault()
    if (typeof e.stopPropagation === 'function') e.stopPropagation()
    return
  }

  const clipboardData = e.clipboardData
  if (!clipboardData) return

  const files = []

  // 1. Process DataTransferItemList items (image files & screenshot blobs)
  if (clipboardData.items) {
    for (const item of clipboardData.items) {
      if (item.kind === 'file') {
        const raw = item.getAsFile()
        if (!raw) continue
        // Clipboard images (e.g. screenshots) may have no name or empty name.
        // Backend requires non-empty extension, so give a default name with extension.
        if (!raw.name || raw.name === '' || !raw.name.includes('.')) {
          const ext = raw.type === 'image/png' ? '.png'
            : raw.type === 'image/jpeg' ? '.jpg'
            : raw.type === 'image/webp' ? '.webp'
            : raw.type === 'image/gif' ? '.gif'
            : raw.type === 'image/bmp' ? '.bmp'
            : raw.type === 'image/svg+xml' ? '.svg'
            : '.png'
          files.push(new File([raw], `clipboard_${Date.now()}_${files.length}${ext}`, { type: raw.type || 'image/png' }))
        } else {
          files.push(raw)
        }
      }
    }
  }

  // 2. Fallback to clipboardData.files if items yielded no files
  if (files.length === 0 && clipboardData.files && clipboardData.files.length > 0) {
    for (let i = 0; i < clipboardData.files.length; i++) {
      const raw = clipboardData.files[i]
      if (raw.type.startsWith('image/') || raw.name.match(/\.(png|jpe?g|gif|webp|bmp|svg)$/i)) {
        if (!raw.name || raw.name === '' || !raw.name.includes('.')) {
          const ext = raw.type === 'image/png' ? '.png'
            : raw.type === 'image/jpeg' ? '.jpg'
            : raw.type === 'image/webp' ? '.webp'
            : raw.type === 'image/gif' ? '.gif'
            : raw.type === 'image/bmp' ? '.bmp'
            : raw.type === 'image/svg+xml' ? '.svg'
            : '.png'
          files.push(new File([raw], `clipboard_${Date.now()}_${i}${ext}`, { type: raw.type || 'image/png' }))
        } else {
          files.push(raw)
        }
      }
    }
  }

  // 3. Check plain text for data:image/... base64 string
  if (files.length === 0 && typeof clipboardData.getData === 'function') {
    const textData = clipboardData.getData('text/plain')
    if (textData && textData.trim().startsWith('data:image/')) {
      const file = dataUrlToFile(textData.trim(), `clipboard_${Date.now()}_0`)
      if (file) {
        files.push(file)
      }
    }
  }

  // 4. Check HTML for data:image/... base64 images (synchronous)
  if (files.length === 0 && typeof clipboardData.getData === 'function') {
    const htmlData = clipboardData.getData('text/html')
    if (htmlData) {
      const matches = htmlData.match(/src=["'](data:image\/[a-zA-Z0-9+/.-]+;base64,[^"']+)["']/gi)
      if (matches) {
        let count = 0
        for (const match of matches) {
          const src = match.replace(/^src=["']/i, '').replace(/["']$/i, '')
          const file = dataUrlToFile(src, `clipboard_${Date.now()}_${count++}`)
          if (file) files.push(file)
        }
      }
    }
  }

  if (files.length > 0) {
    // Android: a clipboard image is a content:// URI, and the WebView paste
    // hands us a zero-byte File it cannot read — uploading that saves an empty
    // file and the image never loads. Pull the real bytes through the native
    // bridge instead (readClipboardImage returns base64 PNG or '').
    const allEmpty = files.every((f) => f.size === 0)
    const native = getNative()
    if (allEmpty && native?.readClipboardImage) {
      lastPasteTimestamp = now
      if (e.cancelable) e.preventDefault()
      if (typeof e.stopPropagation === 'function') e.stopPropagation()
      if (typeof e.stopImmediatePropagation === 'function') e.stopImmediatePropagation()
      void pasteNativeClipboardImage(native, now)
      return
    }

    lastPasteTimestamp = now
    if (e.cancelable) e.preventDefault()
    if (typeof e.stopPropagation === 'function') e.stopPropagation()
    if (typeof e.stopImmediatePropagation === 'function') e.stopImmediatePropagation()

    const uniqueFiles = dedupePasteFiles(files)
    // Show dynamic paste uploading feedback tied to upload lifecycle
    const generation = ++pasteUploadGeneration
    clearTimeout(pasteOverlayTimer)
    isPasteOver.value = true
    uploadAndAttach(uniqueFiles).finally(() => {
      if (generation !== pasteUploadGeneration) return
      pasteOverlayTimer = setTimeout(() => {
        isPasteOver.value = false
      }, 200)
    })
    return
  }

  // 5. 纯文本超过阈值 → 询问是否转成附件。
  //
  // 「不拦截」不是选项：这条文本一旦成为消息正文，显示时会在整段上跑路径
  // 标注并往 DOM 里插大量可点击标签，实测 30 万字符要 7 秒、3MB 单行会把
  // 内存撑爆。附件走的是同一条上传通道，模型拿到的内容完全一样，只是不再
  // 需要把它当正文渲染。
  //
  // 放在图片/文件分支之后：从浏览器或编辑器复制时，剪贴板往往同时带着
  // text/html 和 text/plain 两份，先把真文件挑出去，再判文本。
  const plainText = typeof clipboardData.getData === 'function'
    ? clipboardData.getData('text/plain')
    : ''
  if (exceedsPasteLimit(plainText)) {
    lastPasteTimestamp = now
    if (e.cancelable) e.preventDefault()
    if (typeof e.stopPropagation === 'function') e.stopPropagation()
    if (typeof e.stopImmediatePropagation === 'function') e.stopImmediatePropagation()
    void confirmPasteToAttach(plainText)
  }
}

/**
 * 询问是否把一段超大文本转成附件，确认则直接上传。
 *
 * 取消就什么都不做：用户想直接发长文并在输入框里看到全文，是他的选择，
 * 强转会把正常内容变成他不认识的附件。这也是量级阈值宁可定得保守
 * （8 万字符）的原因——越界时先问，而不是先动手。
 */
async function confirmPasteToAttach(text) {
  const ok = await dialog.confirm(
    t('upload.pasteTooLargeMessage', { size: text.length.toLocaleString() }),
    {
      title: t('upload.pasteTooLargeTitle'),
      confirmText: t('upload.pasteTooLargeConfirm'),
      cancelText: t('upload.pasteTooLargeCancel'),
    },
  )
  if (!ok) return
  await uploadAndAttach([pastedTextToFile(text)])
}

function dataUrlToFile(dataUrl, filename) {
  try {
    const parts = dataUrl.split(',')
    if (parts.length < 2) return null
    const mimeMatch = parts[0].match(/:(.*?);/)
    const mime = mimeMatch ? mimeMatch[1] : 'image/png'
    const bstr = atob(parts[1])
    let n = bstr.length
    const u8arr = new Uint8Array(n)
    while (n--) {
      u8arr[n] = bstr.charCodeAt(n)
    }
    const ext = mime === 'image/png' ? '.png'
      : mime === 'image/jpeg' ? '.jpg'
      : mime === 'image/webp' ? '.webp'
      : mime === 'image/gif' ? '.gif'
      : '.png'
    const name = filename.includes('.') ? filename : `${filename}${ext}`
    return new File([u8arr], name, { type: mime })
  } catch {
    return null
  }
}

let lastPasteTimestamp = 0
let pasteUploadGeneration = 0

/** base64 (no data-URI prefix) → image File for the upload path. */
function base64ImageToFile(base64, name) {
  const binary = atob(base64)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
  return new File([bytes], name, { type: 'image/png' })
}

/**
 * Android clipboard image: the paste event only gave us an empty File, so ask
 * the native bridge for the real bytes (base64 PNG) and upload those.
 */
async function pasteNativeClipboardImage(native, now) {
  const generation = ++pasteUploadGeneration
  clearTimeout(pasteOverlayTimer)
  isPasteOver.value = true
  try {
    const base64 = await native.readClipboardImage()
    if (!base64) {
      toast.show(t('upload.unknownError'), { icon: 'warning', type: 'error' })
      return
    }
    const file = base64ImageToFile(base64, `clipboard_${now}.png`)
    await uploadAndAttach([file])
  } catch (err) {
    appLog.w('ChatInputBar', 'native clipboard image paste failed', err)
    toast.show(t('upload.unknownError'), { icon: 'warning', type: 'error' })
  } finally {
    if (generation === pasteUploadGeneration) {
      pasteOverlayTimer = setTimeout(() => {
        isPasteOver.value = false
      }, 200)
    }
  }
}

function dedupePasteFiles(files) {
  const seen = new Set()
  const result = []
  for (const f of files) {
    const key = `${f.name}_${f.size}_${f.type}_${f.lastModified}`
    if (!seen.has(key)) {
      seen.add(key)
      result.push(f)
    }
  }
  return result
}

function handleWindowPaste(e) {
  if (e.defaultPrevented) return

  const target = e.target
  const isChatTextarea = target === textareaRef.value
  if (isChatTextarea) return

  const isOtherInput = target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)
  if (isOtherInput) return

  onPaste(e)
}

function clearInput() {
  // A message just left the composer. End any dictation still writing into this
  // textarea first: the next partial would re-anchor onto the empty box and
  // splice the sent text back in, so the message the user just sent reappears
  // as a draft.
  voiceInput.consumeTarget(textareaRef.value)
  inputText.value = ''
  // Also clear the draft cache for current session so it doesn't linger
  if (effectiveSessionId.value) {
    deleteChatDraft(effectiveSessionId.value)
  }
  // A new message starts fresh history navigation from the newest entry.
  resetInputHistory()
}

/** Restore the input text after a failed send, including its draft entry.
 *  Used when a message could not be delivered (network down / 5xx) — the text
 *  must not silently disappear. */
function restoreInput(text) {
  inputText.value = text ?? ''
  // Same re-anchor rule as clearInput: the dictation's next partial sees the
  // restored value and continues from the caret instead of overwriting it.
  if (effectiveSessionId.value && text) {
    setChatDraft(effectiveSessionId.value, text)
  }
}

/** Save current input text to draft cache without clearing it (called before session switch). */
function saveDraft() {
  if (effectiveSessionId.value) {
    setChatDraft(effectiveSessionId.value, inputText.value)
  }
}

/** Clear visible input text but preserve the draft cache (used during session switch). */
function clearInputPreserveDraft() {
  inputText.value = ''
}

function handleAttachFile(filePath, isDir) {
  emit('add-attached', filePath, isDir)
}

/** Remove an attached reference card. Payload is either the full FileEntry
 *  (AttachmentTags cards — a line-range reference removes only its own range)
 *  or a bare path string (AttachDrawer whole-file toggles). */
function handleRemoveAttached(entryOrPath) {
  const entry = typeof entryOrPath === 'string' ? { path: entryOrPath } : entryOrPath
  emit('remove-attached-by-path', entry)
}

async function toggleAttachMenu() {
  attachDrawer.toggle()
}

function handleSendClick() {
  if (voiceJustRecorded) {
    voiceJustRecorded = false
    return
  }
  if (inputText.value.trim()) {
    dispatchSend(inputText.value.trim())
  } else if (props.attachedFiles.length > 0 || quoteItems.value.length > 0) {
    emit('send', '')
  } else {
    toggleQuickMenu()
  }
}

/**
 * 发送前发现正文超量：问一次，确认则把这段正文清空并转成附件再发。
 *
 * 走 dispatchSend 而不是直接 emit('send', '')：快捷命令（/btw）等文本协议
 * 分支必须与普通发送一致，否则「转附件」会绕开它们。
 */
async function confirmSendTooLarge() {
  const text = inputText.value.trim()
  const ok = await dialog.confirm(
    t('upload.pasteTooLargeMessage', { size: text.length.toLocaleString() }),
    {
      title: t('upload.pasteTooLargeTitle'),
      confirmText: t('upload.pasteTooLargeConfirm'),
      cancelText: t('upload.pasteTooLargeCancel'),
    },
  )
  if (!ok) return
  await uploadAndAttach([pastedTextToFile(text)])
  // 附件已经挂上去了，正文必须清掉——否则用户会发出「全文 + 附件」两份。
  // 草稿同清，不然重进会话这段巨文本又回来了。
  if (effectiveSessionId.value) deleteChatDraft(effectiveSessionId.value)
  inputText.value = ''
  emit('send', '')
}

// — Quick-send actions →
function handleQuickSendClick(item) {
  showQuickMenu.value = false
  dispatchSend(item.command)
}

function handleQuickSendInject(item) {
  injectToInput(item.command)
  showQuickMenu.value = false
}

function injectToInput(text) {
  const current = inputText.value.trim()
  inputText.value = current ? current + '\n' + text : text
  nextTick(() => {
    textareaRef.value?.focus()
  })
}

function toggleQuickMenu() {
  showQuickMenu.value = !showQuickMenu.value
}

function handleCompact() {
  emit('send', '/compact')
}

function handleSwitchModel(model) {
  emit('switch-model', model)
}

function handleSwitchThinkingEffort(level) {
  emit('switch-thinking-effort', level)
}

function handleSwitchMode(mode) {
  emit('switch-mode', mode)
}

function handleSwitchConfigOption(payload) {
  emit('switch-config-option', payload)
}

/** 设置抽屉在节点视图里改完（targeted 写入）后让宿主重拉一次节点会话状态。 */
function onNodeSessionChanged() {
  emit('node-session-changed')
}

// Menu mutual exclusion: opening one closes the others
watch(() => attachDrawer.isOpen.value, (v) => { if (v) { showQuickMenu.value = false; settingsDrawer.close(); closeCompletionMenus(); usageDrawer.close() } })
watch(showQuickMenu, (v) => { if (v) { attachDrawer.close(); settingsDrawer.close(); closeCompletionMenus(); usageDrawer.close(); showScheduleMenu.value = false } })
watch(showScheduleMenu, (v) => { if (v) { showQuickMenu.value = false; attachDrawer.close(); settingsDrawer.close(); closeCompletionMenus(); usageDrawer.close() } })
watch(() => settingsDrawer.isOpen.value, (v) => { if (v) { attachDrawer.close(); showQuickMenu.value = false; closeCompletionMenus(); usageDrawer.close() } })
watch(showCommandMenu, (v) => { if (v) { attachDrawer.close(); showQuickMenu.value = false; settingsDrawer.close(); usageDrawer.close(); fileMenu.close(); skillMenu.close() } })
watch(showFileMenu, (v) => { if (v) { attachDrawer.close(); showQuickMenu.value = false; settingsDrawer.close(); usageDrawer.close(); commandMenu.close(); skillMenu.close() } })
watch(showSkillMenu, (v) => { if (v) { attachDrawer.close(); showQuickMenu.value = false; settingsDrawer.close(); usageDrawer.close(); commandMenu.close(); fileMenu.close() } })
watch(() => usageDrawer.isOpen.value, (v) => { if (v) { attachDrawer.close(); showQuickMenu.value = false; settingsDrawer.close(); closeCompletionMenus() } })

// Leaving the chat tab dismisses the quick-send menu. It is a PopupMenu
// (teleported to <body>, fixed z-index) opened by the send button, and the dock
// buttons use @click.stop, so the document-level outside-click handler never
// fires on a tab switch — the menu would stay open over the newly shown tab.
// `active` is false only when the chat pane is actually hidden (narrow layout
// on another tab), so on a wide screen the menu correctly stays put.
watch(() => props.active, (active) => {
  if (!active) showQuickMenu.value = false
})

onMounted(() => {
  // 节点视图里 ChatInputBar 是「点进节点」时才挂载的，挂载时 effectiveSessionId
  // 已经是节点会话 id，watch 不会触发 → 之前存的草稿恢复不回来。这里补一次。
  // 已有内容（比如刚被注入的文本）就不覆盖。
  if (!inputText.value && effectiveSessionId.value) {
    inputText.value = getChatDraft(effectiveSessionId.value)
  }
  fetchItems()
  startPlaceholderRotation()
  window.addEventListener('paste', handleWindowPaste, true)
  window.addEventListener('clawbench-recommendation', onRecommendationEvent)
  // Caret moves (clicks / arrow keys) can enter or leave an @ trigger without
  // changing the text, so the @ menu must re-evaluate on selection changes.
  document.addEventListener('selectionchange', onTextareaSelectionChange)
})

onBeforeUnmount(() => {
  // The SPA project switch (App.vue hotSwitchProject) calls resetIdentity() and
  // changes :key="projectKey" in the SAME synchronous tick. Vue then replaces
  // the whole keyed subtree, so this component is unmounted with its props still
  // pointing at the OLD session — the currentSessionId watcher above never
  // observes the change and never saves. Persist the draft here so it survives
  // the remount and can be restored when the user switches back.
  // Only write when there is text: an empty input must not delete a draft that
  // saveDraft() already stored before clearInputPreserveDraft() hid the text.
  if (effectiveSessionId.value && inputText.value) {
    setChatDraft(effectiveSessionId.value, inputText.value)
  }
  pasteUploadGeneration++
  window.removeEventListener('paste', handleWindowPaste, true)
  window.removeEventListener('clawbench-recommendation', onRecommendationEvent)
  document.removeEventListener('selectionchange', onTextareaSelectionChange)
  stopMachine.destroy()
  if (voicePressTimer) {
    clearTimeout(voicePressTimer)
    voicePressTimer = null
  }
  voiceInput.cancel()
  endAcceptFeedback()
  clearTimeout(pasteOverlayTimer)
  stopPlaceholderRotation()
  atSearch.clear()
})

// Reset stop confirmation state when loading ends (AI finished or cancelled)
watch(() => props.loading, (val) => {
  if (!val) {
    stopPrimed.value = false
    cancelling.value = false
    stopMachine.reset()
  }
})

defineExpose({
  clearInput,
  restoreInput,
  saveDraft,
  clearInputPreserveDraft,
  clearRecommendation,
  inputText,
  deleteDraft: (sessionId) => { deleteChatDraft(sessionId) },
  hasDraft: (sessionId) => hasChatDraft(sessionId),
  getDraft: (sessionId) => (hasChatDraft(sessionId) ? getChatDraft(sessionId) : null),
  injectToInput,
  handleQuickSendClick,
  handleQuickSendInject,
  handleArchive,
  measureActionLabels: () => actionBarRef.value?.measure(),
})
</script>

<style scoped>
/* Outer wrapper: top actions + input box stacked vertically.
   The horizontal padding is --chat-content-gutter: it grows to half the pane's
   slack once the pane is wider than the chat reading measure, so the composer
   block — action bar, recommendation chip, input box, session info — stops
   stretching and lines up with the message column. Below the measure it
   collapses to the original 8px inset, so a phone is unchanged.
   The wrapper itself stays full width, which keeps the top hairline (the inset
   box-shadow) running edge to edge; a divider that stops mid-pane reads as a
   broken border. */
.chat-input-wrapper {
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
  margin: 0 0 var(--space-4);
  padding: var(--space-4) var(--chat-content-gutter) 0;
  box-shadow: inset 0 1px 0 var(--border-color, #e5e5e5);
}

/* ── Wide pane: the composer becomes a dock island ──
   Once the pane outgrows the chat reading measure the message column is inset
   from the pane on both sides, so a composer still spanning the full width
   reads as belonging to a different layout. The whole composer block — action
   bar, recommendation chip, input box, session info — is lifted onto its own
   surface instead: inset by the same gutter as the message column, docked to
   the pane's bottom edge, and rounded on its TOP two corners only (the bottom
   is the pane edge, so rounding it would leave the island floating with a
   visible gap under it).

   `60rem` IS `--chat-content-max-width` (`--dp` = 1rem/15, so 900 design px),
   and `+1px` flips exactly when the gutter stops being zero. In rem rather
   than px so the threshold follows the UI scale. The container is
   `.chat-panel-content` (container-name: chat-pane).

   Below the measure none of this applies: the composer stays the flat,
   full-width strip it has always been, separated from the messages by its
   hairline. */
@container chat-pane (min-width: calc(60rem + 1px)) {
  .chat-input-wrapper {
    margin: 0 var(--chat-content-gutter);
    padding: var(--space-4) var(--space-4) var(--space-3);
    /* Surface: a text-primary mix rather than a fixed `--bg-tertiary` step,
       because 15 of the 36 themes have a secondary↔tertiary contrast under
       1.12 and the island would vanish (see design-guide 红线 4).
       The outer mix applies --panel-alpha, which is 100% unless a wallpaper is
       active — then it goes translucent like every other card surface, instead
       of becoming an opaque block over the wallpaper. Nested color-mix is
       supported in Chromium, Firefox and WebKit (verified). */
    background: color-mix(
      in srgb,
      color-mix(in srgb, var(--text-primary) 4%, var(--bg-secondary)) var(--panel-alpha),
      transparent
    );
    border: 1px solid var(--border-color);
    /* No bottom border: that edge is the pane's own. */
    border-bottom: none;
    border-radius: var(--radius-lg) var(--radius-lg) 0 0;
    /* The island's top border replaces the hairline separator. */
    box-shadow: none;
  }
}

/* Session info bar (model + mode, below input box) */
.chat-session-info {
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-4) 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-snug);
  /* Metadata under the composer, not body copy: the chips are one tier below
     the text you type. The "off" states of the mode chips read as muted (see
     .session-info-cruise-on), which only holds while this stays muted. */
  color: var(--text-muted, #999);
  overflow: hidden;
  white-space: nowrap;
  min-width: 0;
}

.session-info-model,
.session-info-mode,
.session-info-effort,
.session-info-cruise,
.session-info-approve,
.session-info-parallel,
.session-info-settings {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  flex-shrink: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: calc(14 * var(--dp));
  cursor: pointer;
  transition: color var(--duration-base);
  user-select: none;
  -webkit-user-select: none;
}

.session-info-model:active {
  color: var(--accent-color, #0066cc);
}

/* The saved model is not in the agent's current list. Orange, not red: the
   choice is kept on purpose (BYOK / enterprise catalogues are narrower than
   what the CLI actually runs), the user just needs to know the picker will not
   show it. */
.session-info-model-unlisted {
  color: var(--color-orange, #d97706);
}

.session-info-model-warn {
  flex-shrink: 0;
}

.session-info-mode:active {
  color: var(--accent-color, #0066cc);
}

/* Thinking-effort chip. A plain chip like the model one: it opens the thinking
   tab of the session settings drawer, and it carries no on/off state. */
.session-info-effort:active {
  color: var(--accent-color, #0066cc);
}

/* Auto-approve ON uses the theme accent, not a fixed green: a hard-coded hue
   ignores all 36 themes (and clashes with the accent-coloured cruise chip
   sitting next to it). */
.session-info-mode-auto {
  color: var(--accent-color, #0066cc);
}

.session-info-mode-auto:active {
  opacity: 0.7;
}

/* Group auto-approve chip: accent when ON, matching the single-chat mode chip's
   auto-approve highlight (`.session-info-mode-auto`) so the same state reads the
   same way in both bars. */
.session-info-approve:active {
  color: var(--accent-color, #0066cc);
}

.session-info-approve-on {
  color: var(--accent-color, #0066cc);
}

.session-info-approve-on:active {
  opacity: 0.7;
}

/* Auto-cruise chip: accent-colored when ON so it reads as an active mode
   (mirrors the group header pill), muted when off. */
.session-info-cruise-on {
  color: var(--accent-color, #0066cc);
}

.session-info-cruise-on:active {
  opacity: 0.7;
}

/* Free-mode concurrency chip: accent when ON, same contract as the cruise and
   auto-approve chips next to it (a fixed hue would ignore all 36 themes). */
.session-info-parallel-on {
  color: var(--accent-color, #0066cc);
}

.session-info-parallel-on:active {
  opacity: 0.7;
}

/* Group settings entry: a plain chip like its neighbours (it opens a sheet, it
   does not toggle anything, so no "on" state). */
.session-info-settings:active {
  color: var(--accent-color, #0066cc);
}

.session-info-model svg,
.session-info-mode svg,
.session-info-effort svg,
.session-info-cruise svg,
.session-info-approve svg,
.session-info-parallel svg,
.session-info-settings svg,
.session-info-usage svg {
  flex-shrink: 0;
}

.session-info-divider {
  flex-shrink: 1;
  width: 1px;
  height: calc(10 * var(--dp));
  background: var(--border-color, #e5e5e5);
}

.session-info-usage {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  flex-shrink: 0;
  cursor: pointer;
}



.usage-bar {
  position: relative;
  width: calc(28 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-primary) 18%, transparent);
  overflow: hidden;
  flex-shrink: 0;
}

.usage-bar-fill {
  position: absolute;
  left: 0;
  top: 0;
  height: 100%;
  border-radius: var(--radius-xs);
  transition: width 0.3s ease, background 0.3s ease;
}

/* ── Primary session actions (geometry) ──────────────────────────────────
   The two most-used buttons on the composer (session list + create session)
   sit beside the icon row rather than inside it: they are pills with a visible
   label so "which one lists sessions, which one creates one" reads without
   hovering. The icon row itself stays icon-only (ActionBar's contract) — these
   are a sibling of the bar, like a toolbar's context switcher.

   The FILL/colour rules live right after `.chat-action-btn` below: these
   buttons carry that class for the row's geometry, so a rule placed before it
   would lose on source order at equal specificity. */
.chat-composer-actions {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-1) var(--space-2) var(--space-3);
  min-width: 0;
}
.chat-primary-actions {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  flex-shrink: 0;
}

/* Top action bar (above input box, compact) */
/* The strip is ActionBar (menu mode): it owns the layout, the "more" button and
   the label decision — buttons that do not fit are folded into that menu. Only
   the composer-specific chrome stays here. */
.chat-top-actions {
  flex: 1;
  min-width: 0;
  padding: 0;
}

/* Auto-speech toggle button */
.auto-speech-btn {
  flex-shrink: 0;
}

/* Free-dialog button: the active state comes from `.active`, but the phase
   adds a motion cue — a pulsing mic while listening, a breathing wave while the
   reply is being read. Colour alone is not enough here: 3 of the 36 themes have
   an accent identical to the running orange. */
.free-dialog-btn {
  flex-shrink: 0;
}
.free-dialog-btn.active-flag-listening .free-dialog-mic {
  animation: free-dialog-pulse 1.4s ease-in-out infinite;
}
@keyframes free-dialog-pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.55; transform: scale(0.88); }
}

.chat-action-btn {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-secondary);
  padding: calc(5 * var(--dp)) var(--space-4);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1;
  transition: color var(--duration-base), background var(--duration-base), transform var(--duration-fast);
  -webkit-tap-highlight-color: transparent;
  user-select: none;
}

@media (hover: hover) {
  /* Hover uses the same recipe as every other ActionBar: primary text on a
     neutral 12% tint. The accent is not usable as text (fails 4.5:1 in 15 of 36
     themes, worst 1.92) and `--bg-tertiary` is nearly the panel colour in many. */
  .chat-action-btn:hover {
    color: var(--text-primary);
    background: color-mix(in srgb, var(--text-primary) 12%, transparent);
  }
}

/* Pressed: the shared recipe (accent 14% tint, no colour change, no scale).
   Stated here because this row is `size="custom"` — it keeps the composer's
   own geometry, so the size-specific shared rules do not reach it. Keep these
   three declarations identical to the shared ones in components.css. */
.chat-action-btn:active {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}

/* ── Primary session pills (fill) ────────────────────────────────────────
   Declared after `.chat-action-btn` on purpose: these buttons carry that class
   for the row's geometry (padding, radius, font size, transitions), so an
   equally-specific rule placed earlier would lose on source order.

   Colour: the create pill is the accent one (accent text on a 12% accent tint)
   — the same recipe `.ab button.is-primary` uses for the create entry in every
   other header. The accent is unusable as body text in 15 of 36 themes, but
   this is an icon + a short label on a tinted surface, and it is the ONE
   accented control on the row. The session-list pill stays neutral (text colour
   on a text-primary tint) so the pair reads as "one primary, one secondary".

   Coarse pointers (phones/tablets): the label drops — a phone row has neither
   hover nor room for words. The tap target grows by growing the button itself
   (padding), NOT with a pseudo-element: `.has-unread::after` (dot) and
   `.has-running::before` (sweep) already own both pseudo-elements on the
   session pill. The shape is the same rounded rectangle as desktop. */
.chat-primary-pill {
  font-weight: var(--font-weight-semibold);
  /* Rounded rectangle on both input types (same shape on desktop and phone);
     a pill read as a different control from the square icon buttons beside it. */
  border-radius: var(--radius-sm);
  padding: calc(5 * var(--dp)) var(--space-5);
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
  color: var(--text-primary);
}
.chat-primary-pill--create {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}
@media (hover: hover) {
  /* Neutral pill: one step stronger than rest, still neutral. */
  .chat-action-btn.chat-primary-pill:hover {
    background: color-mix(in srgb, var(--text-primary) 14%, transparent);
    color: var(--text-primary);
  }
  .chat-action-btn.chat-primary-pill--create:hover {
    background: color-mix(in srgb, var(--accent-color) 20%, transparent);
    color: var(--accent-color);
  }
}
.chat-action-btn.chat-primary-pill:active,
.chat-action-btn.chat-primary-pill--create:active {
  background: color-mix(in srgb, var(--accent-color) 22%, transparent);
}
@media (pointer: coarse) {
  /* Phone / tablet: the label drops, but the button KEEPS the row's height.
     An earlier version squared these into 34dp tap targets — that grew the
     whole composer row from 30dp to 42dp and pushed the input down, which
     read as "the input bar got taller" rather than "the buttons got bigger".
     The recognisable half is the fill (accent vs neutral), not the size, so
     the geometry stays exactly as it was. The radius is the same rounded
     rectangle as desktop — declared once on the base rule, not overridden. */
  .chat-primary-pill {
    padding: calc(5 * var(--dp)) var(--space-4);
  }
  .chat-primary-pill-label {
    display: none;
  }
}


.chat-action-btn:disabled {
  cursor: not-allowed;
  opacity: var(--opacity-disabled);
  color: var(--text-secondary);
}

.chat-action-btn-archive:not(.disabled) {
  color: var(--text-secondary);
}

@media (hover: hover) {
  .chat-action-btn-archive:not(.disabled):hover {
    color: var(--color-orange);
    background: color-mix(in srgb, var(--color-orange) 10%, transparent);
  }
}

.chat-action-btn-archive:not(.disabled):active {
  color: var(--color-orange);
  background: color-mix(in srgb, var(--color-orange) 18%, transparent);
}

.chat-action-btn-archive.disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}

.acp-sync-btn.disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}

/* Unread session indicator — static accent dot only (no background tint, no flash animation).
 * The user is already on the chat tab, so flashing is unnecessary and distracting.
 * A small dot is enough to indicate other sessions have unread messages.
 * Can stack with .has-running sweep light: unread = dot, running = sweep. */
.chat-action-btn.has-unread {
    position: relative;
}

.chat-action-btn.has-unread::after {
    content: '';
    position: absolute;
    top: calc(2 * var(--dp));
    right: calc(2 * var(--dp));
    width: calc(6 * var(--dp));
    height: calc(6 * var(--dp));
    border-radius: 50%;
    background: var(--accent-color, #0066cc);
    z-index: 1;
}

/* Running session indicator — a sweep of light travelling across the button,
 * over a faint accent tint.
 *
 * The tint is what makes the rounded box work. At rest the button paints no
 * fill, so a radius only ever showed on hover/active; the sweep, however, is a
 * straight-edged band clipped by `overflow: hidden`, and in a rounded box its
 * leading and trailing corners get cut — it read as a truncated stripe. Giving
 * the running state a 10% accent fill (the same recipe .active already uses)
 * supplies a surface for the band to travel across, so the clipped corners now
 * read as "the light is entering/leaving the chip" instead of as damage.
 *
 * Deliberately not the session list's bottom band: this is a chip on the input
 * bar rather than a full-width list row, so a sweep reads well here without
 * the flooding problem that ruled it out for the rows (see --running-sweep in
 * variables.css).
 * Stacks with .has-unread: sweep (::before) + unread dot (::after) coexist. */
.chat-action-btn.has-running {
    position: relative;
    overflow: hidden;
    color: var(--accent-color, #0066cc);
    background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
}

.chat-action-btn.has-running:active {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 25%, transparent);
}

/* The running tint above outranks the generic `.chat-action-btn:hover` rule
   (same specificity, later in the sheet), so without this the button would
   stop responding to the pointer while a session is running — the one state
   where the user is most likely to reach for it. Deepen the tint on hover. */
@media (hover: hover) {
  .chat-action-btn.has-running:hover {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 18%, transparent);
  }
}

.chat-action-btn.has-running::before {
    content: '';
    position: absolute;
    top: 0;
    left: -60%;
    width: 60%;
    height: 100%;
    background: linear-gradient(90deg, transparent, var(--running-sweep), transparent);
    animation: sweep-light 2s ease-in-out infinite;
    pointer-events: none;
    z-index: 0;
}

@keyframes sweep-light {
    0% { left: -60%; }
    100% { left: 100%; }
}

.chat-action-btn svg {
  flex-shrink: 0;
}

/* Unified input container */
.chat-input-container {
  display: flex;
  flex-direction: column;
  background: var(--bg-tertiary, #f0f0f0);
  flex: none;
  min-width: 0;
  border: none;
  border-radius: calc(20 * var(--dp));
  overflow: hidden;
  position: relative;
  transition: background var(--duration-slow), box-shadow var(--duration-slow);
}

.chat-input-container:focus-within {
  background: var(--bg-primary, #fff);
  box-shadow: 0 0 0 1px var(--accent-color, #0066cc);
}

.paste-overlay {
  position: absolute;
  inset: 0;
  z-index: 11;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 8%, var(--bg-primary, #fff));
  color: var(--accent-color, #0066cc);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  border-radius: calc(20 * var(--dp));
  pointer-events: none;
}

/* Cancelling state of the stop button — spinner inside the danger-tinted pill */
.chat-stop-btn .stop-spinner {
  --li-color: currentColor;
}

/* /btw side question in flight — spinner replaces the send/queue glyph */
.chat-send-btn .send-btn-spinner {
  --li-color: currentColor;
}

.paste-fade-enter-active,
.paste-fade-leave-active {
  transition: opacity 0.3s ease;
}
.paste-fade-enter-from,
.paste-fade-leave-to {
  opacity: 0;
}

/* Attach button (inside input row).
   A square box the same size as the send/stop buttons, so the row's
   align-items: flex-end lines all three controls up on one baseline. Sizing it
   to the icon instead would leave the paperclip hanging below the text line.

   Resting tone is the MUTED tier, not --text-secondary: this is a quiet
   affordance beside the text, not a toolbar action, and the chat composer is a
   size="custom" ActionBar host that keeps its own colours (design-guide). The
   toolbar colour sweep (0de95d933) pushed it up a tier as collateral, which
   read as a near-white paperclip on dark themes (#e0e0e0 vs #a0a0a0 on pure
   black). Hover still steps up to the theme accent, so feedback is intact. */
.chat-attach-btn {
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-muted);
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-xs);
  transition: color var(--duration-base), background var(--duration-base);
  flex-shrink: 0;
}

@media (hover: hover) {
  .chat-attach-btn:hover:not(:disabled) {
    color: var(--accent-color, #0066cc);
    background: var(--bg-tertiary, #f0f0f0);
  }
}

.chat-attach-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

/* Schedule button — same square box and resting tone as the paperclip it sits
   next to, so the two read as one quiet group before the textarea. Disabled
   (not hidden) while the box is empty: a control that appears and disappears
   as you type makes the row jump. */
.chat-schedule-btn {
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-muted);
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-xs);
  transition: color var(--duration-base), background var(--duration-base);
  flex-shrink: 0;
}

@media (hover: hover) {
  .chat-schedule-btn:hover:not(:disabled) {
    color: var(--accent-color, #0066cc);
    background: var(--bg-tertiary, #f0f0f0);
  }
}

.chat-schedule-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

/* Attachment tags row — horizontal scroll, no wrap */
.chat-attachment-tags {
  display: flex;
  flex-wrap: nowrap;
  overflow-x: auto;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-3);
  scrollbar-width: none;
  -webkit-overflow-scrolling: touch;
}

.chat-attachment-tags::-webkit-scrollbar {
  display: none;
}

/* The nested container rendered by AttachmentTags adds its own 4px 6px padding,
   which would push normal attachment cards below the quote card. Zero it so the
   quote and file cards sit on the same horizontal line. */
.chat-attachment-tags :deep(.chat-attachment-tags) {
  padding: 0;
}

/* Conversation recommendation banner slide transition — animates height + opacity so the message area isn't jolted */
.recommend-slide-enter-active {
  transition: max-height 0.25s ease-out, opacity 0.25s ease-out, margin 0.25s ease-out, padding-top 0.25s ease-out, padding-bottom 0.25s ease-out, border-width 0.25s ease-out;
  overflow: hidden;
}
.recommend-slide-leave-active {
  transition: max-height 0.25s ease-in, opacity 0.25s ease-in, margin 0.25s ease-in, padding-top 0.25s ease-in, padding-bottom 0.25s ease-in, border-width 0.25s ease-in;
  overflow: hidden;
}
.recommend-slide-enter-from,
.recommend-slide-leave-to {
  max-height: 0;
  opacity: 0;
  margin-top: 0;
  margin-bottom: 0;
  padding-top: 0;
  padding-bottom: 0;
  border-width: 0;
}
.recommend-slide-enter-to,
.recommend-slide-leave-from {
  max-height: calc(600 * var(--dp));
}

/* Respect users who prefer reduced motion — snap the banner in/out instead of
   animating height/opacity. */
@media (prefers-reduced-motion: reduce) {
  .recommend-slide-enter-active,
  .recommend-slide-leave-active {
    transition: none;
  }
}

/* Free-dialog status strip.
   Neutral surface rather than the recommendation chip's accent tint: this is a
   status line, not something to act on, and an accent-tinted bar above the
   composer reads as a prompt. Background is a text-primary mix so it holds up
   on the translucent dock island and across all 36 themes (no fixed
   background step — see design-guide 红线 4). */
.free-dialog-slot {
  margin: 0 0 var(--space-3);
}
.free-dialog-strip {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-2) var(--space-5);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--text-primary) 6%, transparent);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-tight);
  color: var(--text-primary);
}
.free-dialog-dot {
  flex-shrink: 0;
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted, #999);
}
.free-dialog-dot.is-listening {
  background: var(--accent-color, #0066cc);
  animation: free-dialog-pulse 1.4s ease-in-out infinite;
}
.free-dialog-dot.is-thinking {
  background: var(--color-orange, #f59e0b);
  animation: free-dialog-pulse 1.4s ease-in-out infinite;
}
.free-dialog-dot.is-speaking {
  background: var(--color-success, #16a34a);
}
.free-dialog-text {
  flex: 1;
  min-width: 0;
  /* Two lines max, then scroll. A single ellipsised line would cut off exactly
     the words that just arrived; letting it grow unbounded would push the
     composer up by however long the sentence is. The script keeps the newest
     line at the bottom. */
  max-height: calc(2 * var(--font-size-sm) * var(--line-height-tight));
  overflow-y: auto;
  overflow-wrap: anywhere;
  scrollbar-width: none;
}
.free-dialog-text::-webkit-scrollbar {
  display: none;
}
/* Nothing recognised yet: this is a hint, not content — muted so it is not
   mistaken for what the microphone heard. */
.free-dialog-text.is-hint {
  color: var(--text-muted, #999);
}
/* What this conversation has cost so far. Muted and `nowrap`: it is a live
   counter, and a second line would make the strip grow on every tick. */
.free-dialog-usage {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
  color: var(--text-muted, #999);
}

@media (prefers-reduced-motion: reduce) {
  /* The dot's pulse is decoration here: the strip's own text already says
     whether it is listening, thinking or speaking. */
  .free-dialog-dot.is-listening,
  .free-dialog-dot.is-thinking {
    animation: none;
  }
}

/* Conversation recommendation banner (推荐回复) — rendered above the input box.
   Height-collapse wrapper: it owns the bottom margin so the chip can fly out of
   its layout box on accept without dragging the margin with it, and it is the
   element the `recommend-slide` Transition animates (see above).

   `position`/`z-index` are load-bearing, not decoration: `.chat-input-container`
   is `position: relative` (for `.paste-overlay`), and a positioned element paints
   after an in-flow non-positioned sibling — so without this the chip flies
   *behind* the input box instead of over it. Raising the wrapper lifts the whole
   banner, which is what the flight needs. */
.recommendation-slot {
  position: relative;
  z-index: 1;
  margin: 0 0 var(--space-3);
}

/* Shorter than the original (tight line box instead of the inherited 1.6 body
   leading) but still airy: the padding keeps a full 6px above and below, so the
   single line of text does not touch the border. */
.recommendation-chip {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  margin: 0;
  padding: var(--space-3) var(--space-5);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 35%, transparent);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-tight);
  color: var(--text-primary);
}

.recommendation-icon {
  flex-shrink: 0;
  color: var(--accent-color, #0066cc);
}

.recommendation-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
  overflow-wrap: break-word;
}

.recommendation-text.expanded {
  white-space: normal;
}

.recommendation-accept {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  border: none;
  background: var(--accent-color, #0066cc);
  color: #fff;
  border-radius: var(--radius-xs);
  padding: var(--space-1) var(--space-4);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-tight);
  cursor: pointer;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

/* Accept confirmation (采纳确认): the button turns green and pops once, so the
   click is acknowledged before the banner slides away. `animation` rather than
   `transition` — this is a one-shot acknowledgement, not a state change. */
.recommendation-accept.accepted {
  background: var(--color-success, #16a34a);
  cursor: default;
  /* Matches the chip flight below — a longer pop would be cut off when the
     banner is retired. */
  animation: recommendation-accept-pop 0.3s ease-out;
}

/* A disabled button must not inherit a global reduced-opacity rule — the
   confirmation state is deliberately full-strength. */
.recommendation-accept.accepted:disabled {
  opacity: 1;
}

.recommendation-accept-check {
  flex-shrink: 0;
}

@keyframes recommendation-accept-pop {
  0% { transform: scale(1); }
  45% { transform: scale(1.12); }
  100% { transform: scale(1); }
}

/* Accept handoff (采纳): the chip flies down into the input box while fading
   out, so the click reads as "the text moved into the box" rather than "the
   chip blinked". The downward offset is a fixed value, not a measured distance
   to the input box — the chip already sits directly above the input container,
   so clearing its own height plus the 6px gap lands it on the box's top edge,
   and a fixed value keeps this animation free of layout reads.
   `animation` (not `transition`) because this is a one-shot acknowledgement,
   and `forwards` holds the faded-out end state until the timer retires the
   element — without it the chip would snap back to full opacity for a frame. */
.recommendation-chip.accepted {
  /* The chip tints green alongside its button so the whole banner reads as
     "accepted" rather than just the button. */
  background: color-mix(in srgb, var(--color-success, #16a34a) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-success, #16a34a) 35%, transparent);
  animation: recommendation-chip-fly 0.3s ease-in forwards;
  pointer-events: none;
}

@keyframes recommendation-chip-fly {
  0% { transform: translateY(0) scale(1); opacity: 1; }
  100% { transform: translateY(34px) scale(0.94); opacity: 0; }
}

/* Retiring the banner drops the `.accepted` class, which would snap the chip
   back to full opacity for the whole collapse. Keep it invisible for the
   duration of the leave so the flight can never flash back into view. This also
   means a non-accept dismissal (sending a message, switching session) collapses
   the empty slot rather than fading the chip's text out with it. */
.recommend-slide-leave-active .recommendation-chip {
  opacity: 0;
}

.recommendation-chip.accepted .recommendation-icon {
  color: var(--color-success, #16a34a);
}

/* Input-box pulse: a short ring that draws the eye from the chip to where the
   text actually landed. Runs on the container (not the textarea) so it does not
   fight the :focus-within ring that focus() raises at the same moment.
   The ring starts already visible (1px at 70%) rather than at 0 spread — a
   shadow with no spread paints nothing, so starting at 0 would waste the first
   ~150ms on an invisible ramp instead of reading as an immediate ping. */
.chat-input-container.accept-pulse {
  animation: accept-pulse 0.6s ease-out;
}

@keyframes accept-pulse {
  0% { box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent-color, #0066cc) 70%, transparent); }
  100% { box-shadow: 0 0 0 9px transparent; }
}

/* Reduced motion: the button pop and the ring pulse are decorative, so they go.
   The chip's flight is deliberately NOT opted out (same precedent as the session
   row status slot): the flight IS the message. Its whole job is to say "the text
   moved into the box", and there is no other channel carrying that — the green
   button alone reads as "the chip was clicked", which is the ambiguity this
   animation was added to remove. Suppressing it also made the feature invisible
   to anyone with OS-level animations disabled, which is exactly how it was
   reported. Add a `.recommendation-chip.accepted { animation: none }` here only
   if the flight stops carrying information. */
@media (prefers-reduced-motion: reduce) {
  .recommendation-accept.accepted {
    animation: none;
  }
  .chat-input-container.accept-pulse {
    animation: none;
    box-shadow: 0 0 0 1px var(--accent-color, #0066cc);
  }
}

/* Base attachment card styles */
.chat-file-attachment {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  border-radius: var(--radius-lg);
  height: calc(40 * var(--dp));
  padding: 0 var(--space-4);
  padding-right: calc(24 * var(--dp));
  flex-shrink: 0;
  max-width: calc(150 * var(--dp));
  position: relative;
  font-size: var(--font-size-sm);
  text-decoration: none;
  cursor: pointer;
  transition: opacity var(--duration-base);
  box-sizing: border-box;
}

.attachment-file-icon {
  flex-shrink: 0;
}

.attachment-filename {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.attachment-filesize {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Image-only card: square thumbnail */
.chat-file-attachment.attachment-image-only {
  width: calc(40 * var(--dp));
  height: calc(40 * var(--dp));
  padding: 0;
  overflow: hidden;
  border-radius: var(--radius-md);
}

.attachment-thumb-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

/* Quote icon */
.attachment-quote-icon {
  flex-shrink: 0;
}

/* Close button — inside card top-right, small circle */
.attachment-close-btn {
  position: absolute;
  top: calc(4 * var(--dp));
  right: calc(4 * var(--dp));
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  border-radius: 50%;
  border: none;
  background: rgba(0, 0, 0, 0.5);
  color: #fff;
  font-size: var(--font-size-2xs);
  line-height: 1;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base);
  z-index: 1;
}

@media (hover: hover) {
  .attachment-close-btn:hover {
    background: var(--color-red);
  }
}

/* Input area attachment card style */
.chat-attachment-tags .attachment-ref {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 20%, transparent);
  color: var(--accent-color, #0066cc);
}

.chat-attachment-tags .attachment-ref .attachment-filename {
  color: var(--accent-color, #0066cc);
}

@media (hover: hover) {
  .chat-attachment-tags .attachment-ref:hover {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 18%, transparent);
  }
}

/* The quote card's own appearance (accent border, left spine, gradient) lives in
   the GLOBAL stylesheet (css/components.css), because the same card also renders
   in a sent bubble, which this component's scoped styles cannot reach. Styling it
   here too would leave the two surfaces free to drift apart — which is exactly
   what had happened (the sent bubble had no rule at all).

   Note the scoped attribute a <style scoped> rule carries would also OUT-SPECIFY
   the global rule and silently win, so the quote card must not be restyled here.
   Only the pieces unique to the input side (the close button) stay. */

/* Input row.
   The vertical padding is symmetric on purpose: the row is `align-items:
   flex-end`, so any top/bottom difference shows up directly as the buttons
   sitting off-centre against the textarea. It used to be 4px top / 6px bottom
   (an extra 2px of bottom breathing room from the original design), which went
   unnoticed while the controls were larger but became visible once the buttons
   shrank to 26px squares.

   5px is a literal rather than a token because the spacing scale steps 4px → 6px
   (--space-2 → --space-3) with nothing between; 5px keeps the row's total height
   at 36px while making the padding equal. */
.chat-input-row {
  display: flex;
  align-items: flex-end;
  gap: var(--space-1);
  padding: calc(5 * var(--dp)) var(--space-3);
}

.chat-textarea {
  flex: 1;
  padding: var(--space-2) var(--space-4);
  border: none;
  background: transparent;
  color: var(--text-primary);
  /* Same type scale as the message body (.chat-message) so what you type reads
     as part of the conversation rather than a separate, larger surface. The
     line box is the integer --input-line-height rather than the unitless
     --line-height-snug, and the caps derive from it, so a single line stays
     vertically centred in WebView (see the token's comment). */
  font-size: var(--font-size-md);
  line-height: var(--input-line-height);
  outline: none;
  resize: none;
  overflow-y: auto;
  min-height: calc(var(--input-line-height) + var(--space-2) * 2);
  max-height: calc(var(--input-line-height) * 10 + var(--space-2) * 2); /* 10 lines + padding-top + padding-bottom */
  font-family: inherit;
}

.chat-textarea::placeholder {
  /* The muted tier, not --text-secondary: a placeholder is a hint, not content.
     It was swept up by a bulk --text-muted → --text-secondary replacement during
     the toolbar-colour refactor and became the only placeholder in the app one
     step brighter than the rest, reading like already-typed text. */
  color: var(--text-muted, #999);
}

.chat-textarea:disabled {
  opacity: var(--opacity-muted);
}

.chat-send-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  background: var(--accent-color, #0066cc);
  color: #fff;
  border: none;
  border-radius: 50%;
  cursor: pointer;
  transition: background var(--duration-base), opacity var(--duration-base), transform var(--duration-base);
  flex-shrink: 0;
}
@media (hover: hover) {
  .chat-send-btn:hover { background: #0055aa; }
}
.chat-send-btn:disabled { opacity: var(--opacity-muted); cursor: not-allowed; }
.chat-send-btn.disabled { opacity: var(--opacity-muted); cursor: not-allowed; }

/* Send button in queue mode: orange to distinguish from normal send */
.chat-send-btn.queued {
  background: #e67e22;
}
@media (hover: hover) {
  .chat-send-btn.queued:hover { background: #d35400; }
}

/* Send button when input is empty: green lightning (quick-menu shortcut) */
.chat-send-btn.shortcut {
  background: #27ae60;
}
@media (hover: hover) {
  .chat-send-btn.shortcut:hover { background: #219a52; }
}

/* Stop button — default: dim red solid */
.chat-stop-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  background: color-mix(in srgb, var(--color-red) 40%, transparent);
  color: color-mix(in srgb, #fff 60%, var(--color-red));
  border: none;
  border-radius: 50%;
  cursor: pointer;
  transition: all 0.25s cubic-bezier(0.34, 1.56, 0.64, 1);
  flex-shrink: 0;
}
.chat-stop-btn:active { opacity: var(--opacity-soft); }

/* Light theme: boost stop button default visibility */
:not([data-theme-base="dark"]) .chat-stop-btn:not(.primed):not(.cancelling) {
  background: color-mix(in srgb, var(--color-red) 55%, transparent);
  color: color-mix(in srgb, #fff 75%, var(--color-red));
}

/* Stop button — primed (first click, awaiting confirmation): bright red + heartbeat */
.chat-stop-btn.primed {
  background: var(--color-red);
  color: #fff;
  transform: scale(1.15);
  animation: stop-heartbeat 0.8s ease-in-out infinite;
}

/* Stop button — cancelling (API request in flight): spinner, dimmed */
.chat-stop-btn.cancelling {
  background: color-mix(in srgb, var(--color-red) 25%, transparent);
  color: color-mix(in srgb, #fff 50%, var(--color-red));
  cursor: wait;
  animation: none;
  transform: none;
}

/* Pressed in primed state: scale feedback */
.chat-stop-btn.primed:active {
  transform: scale(1.0);
  animation: none;
}

@keyframes stop-heartbeat {
  0%, 100% { box-shadow: 0 0 0 0 rgba(220, 53, 69, 0.5); }
  50%      { box-shadow: 0 0 0 8px rgba(220, 53, 69, 0); }
}


</style>

<!-- Unscoped styles for teleported menu content (PopupMenu uses Teleport to body, scoped styles won't reach it) -->
<style>
/* Quick-send menu content styles.
   `.quick-send-title` (the pinned header) is shared with the terminal's
   quick-command popup, so it lives in css/components.css — see the note there.
   Only the chat-specific rows stay here. */
.quick-send-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-2) calc(14 * var(--dp));
  border: none;
  background: none;
  color: var(--text-primary);
  font-size: var(--font-size-md);
  cursor: pointer;
  text-align: left;
  transition: background var(--duration-base), color var(--duration-base);
  position: relative;
  overflow: hidden;
  /* Clicking the row sends directly; the trailing icon injects into the input box. */
  user-select: none;
  -webkit-user-select: none;
  -webkit-touch-callout: none;
}

@media (hover: hover) {
  .quick-send-item:hover {
    background: var(--accent-color, #0066cc);
    color: #fff;
  }
}

/* Label (flex-shrink 0) + command (ellipsis) + trailing inject icon */
/* The label cap is a percentage of the popup, not a fixed dp width: the popup is
   420 wide on desktop and 260 everywhere else, so a fixed cap would hand the
   whole extra width to the command column and keep truncating the label. */
.qs-label {
  flex-shrink: 0;
  font-weight: var(--font-weight-medium);
  max-width: 45%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qs-cmd {
  flex: 1;
  min-width: 0;
  color: var(--text-secondary);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Trailing "add to input box" icon button */
.qs-inject-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--text-secondary);
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base);
}

@media (hover: hover) {
  .qs-inject-btn:hover {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 18%, transparent);
    color: var(--accent-color, #0066cc);
  }
}

.quick-send-divider {
  height: 1px;
  background: var(--border-color, #e5e5e5);
  margin: calc(3 * var(--dp)) var(--space-3);
}

/* Unified command autocomplete menu styles moved to
   components/common/CompletionMenu.vue (shared with the @ file menu). */

/* Context usage detail popup (the body is ContextUsageDetail) */
.usage-popup {
  padding: var(--space-4) var(--space-6);
  min-width: calc(180 * var(--dp));
}

.usage-popup-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  margin-bottom: var(--space-4);
}

</style>
