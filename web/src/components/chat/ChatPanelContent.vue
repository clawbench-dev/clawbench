<template>
  <div
    class="chat-panel-content"
    :class="{ 'chat-readonly-shell': isReadOnlySession }"
    :data-readonly-mode="isReadOnlySession ? readOnlyMode : null"
    ref="panelEl"
  >
    <!-- Long-action feedback. Absolute at the panel's top edge so it is visible
         regardless of scroll position or viewport width — the button that was
         clicked may be scrolled out of the horizontally-scrollable action bar.
         Also mirrored by a sticky toast (startBusy) for the elapsed counter. -->
    <BusyBar :visible="busy !== null" :label="busyLabel" />

    <!-- Messages -->
    <!-- Workflow runs: the run panel (status bar + structure view + footer hint)
         wraps the SAME message list, so node speakers render through the ordinary
         pipeline. The run panel hides the composer's job — see the input bar's
         `v-else-if` below — because answers to a workflow go on the cards. -->
    <!-- 这次运行的只读快照：直接摆在会话界面里（复用工作流编辑画布的快照模式），
         顶掉运行面板与消息列表；返回回到运行总览。 -->
    <WorkflowCanvas
      v-if="workflowSnapshotOpen"
      class="chat-wf-snapshot"
      :key="`snap-${workflowSnapshotRunId}`"
      :workflow-id="workflowSnapshotWorkflowId"
      :snapshot-run-id="workflowSnapshotRunId"
      :snapshot-run="workflowRun"
      :snapshot-run-error="workflowResolveError || (!workflowResolving && !workflowRunId && !workflowRun)"
      @back="closeWorkflowSnapshot"
      @open-exec="openWorkflowExecution"
    />
    <WorkflowRunPanel
      v-else
      :enabled="isWorkflowSession"
      :run="workflowRun"
      :run-loading="workflowResolving || workflowRunLoading"
      :resolve-error="workflowResolveError"
      :node-chat="workflowNode"
      @open-node="openWorkflowNode"
      @close-node="closeWorkflowNode"
      @refresh-run="onWorkflowFooterRefresh"
      @open-snapshot="openWorkflowSnapshot"
      @swipe-touchstart="swipeSession.onTouchStart"
      @swipe-touchend="swipeSession.onTouchEnd"
    >
    <ChatMessageList
      ref="messageListRef"
      :messages="visibleMessages"
      :expandedTools="render.expandedTools.value"
      :blockTasks="render.blockTasks"
      :staticBlockCache="render.staticBlockCache"
      :agents="agentsList"
      :currentAgent="currentAgent"
      :isGroupSession="isGroupSession"
      :hideSessionActions="isWorkflowSession || isReadOnlySession"
      :readOnly="isReadOnlySession"
      :allowLocalActions="isReadOnlySession"
      :allowQuote="nodeViewActive"
      :allowFork="nodeViewActive"
      :groupMembers="props.groupMembers"
      :groupMode="props.groupMode"
      :resolveSpeaker="resolveSpeakerForSession"
      :resolveSpeakerByName="resolveSpeakerByNameForSession"
      :hostMemberId="props.groupHostMemberId"
      :userNickname="userNickname"
      :currentSessionId="composerSessionId"
      :hasMore="nodeViewActive ? nodeHistoryHasMore.value : session.hasMore.value"
      :loadingMore="nodeViewActive ? nodeHistoryLoadingMore.value : session.loadingMore.value"
      :switching="session.switching.value"
      :generating="nodeViewActive ? nodeSessionRunning : session.authoritativeRunning.value"
      :totalMessages="nodeViewActive ? nodeViewTotalMessages : session.totalMessages.value"
      :active="props.active"
      :btwAnchors="btwAnchors"
      :forkingMessageId="forkingMessageId"
      @open-btw="openBtwDrawer"
      @touchstart.passive="swipeSession.onTouchStart"
      @touchend="swipeSession.onTouchEnd"
      @toggle-tool="render.toggleToolDetail"
      @show-tool-detail="handleShowToolDetail"
      @show-metadata="showMetadata"
      @file-tag-click="handleFileTagClick"
      @quote-message="handleQuoteMessage"
      @load-more="handleLoadMore"
      @task-card-click="(taskId) => $emit('task-card-click', taskId)"
      @open-app="(appId) => $emit('open-app', appId)"
      @open-session="openWorkflowNodeSession"
      @send-message="handleToolSendMessage"
      @render-flush="handleRenderFlush"
      @resume-session="handleResumeSession"
      @reset-session="handleResetSession"
      @fork-from-message="handleForkFromMessage"
      @rewind-from-message="handleRewindFromMessage"
      @open-agent-config="(agentId) => $emit('open-agent-config', agentId)"
    />
    </WorkflowRunPanel>

    <!-- Session swipe indicator — floats above the message area -->
    <Transition name="session-indicator">
      <div v-if="swipeSession.indicatorText.value && showPositionIndicator" class="session-switch-indicator" :class="swipeSession.indicatorDirection.value">
        <div v-if="showPositionIndicator" class="session-indicator-position">
          <div v-if="swipeSession.sessionTotal.value <= 15" class="session-dots">
            <span v-for="i in swipeSession.sessionTotal.value" :key="i"
                  class="session-dot" :class="{ active: i - 1 === swipeSession.sessionIndex.value }" />
          </div>
          <div v-else class="session-capsule">
            <div class="session-capsule-track">
              <div class="session-capsule-slider" :style="capsuleSliderStyle" />
            </div>
          </div>
          <span class="session-position-count">{{ swipeSession.sessionIndex.value + 1 }}/{{ swipeSession.sessionTotal.value }}</span>
        </div>
      </div>
    </Transition>

    <!-- Plan progress panel. 工作流运行会话不显示：运行有自己的进度条与状态条，
         节点自己的计划 chip 挤在运行底部提示下面，看着像输入框。 -->
    <PlanPanel
      v-if="!isWorkflowSession && !isReadOnlySession"
      :entries="planEntries"
      :collapsed="planCollapsed"
      :has-update="planHasUpdate"
      @toggle-collapse="togglePlanCollapse"
    />

    <!-- Agent Team roster (CodeBuddy teams) -->
    <TeamPanel v-if="!isReadOnlySession" />

    <!-- Group member panel: who is speaking RIGHT NOW, who already answered, and
         a one-tap jump to any member's latest reply. Same collapse pattern as
         the plan / team cards; the chip's leading slot carries the speakers'
         avatars instead of an icon (the team card already uses a people glyph).
         Statuses are derived from the rendered messages — no extra backend
         field, so it can never disagree with the bubbles on screen. -->
    <GroupMemberPanel
      v-if="isGroupSession && !isReadOnlySession"
      :session-id="identity.currentSessionId.value"
      :members="props.groupMembers"
      :messages="messages"
      :host-member-id="props.groupHostMemberId"
      :running="loading"
      @stop-member="handleStopMember"
      @jump-message="handleJumpToMember"
      @open-settings="$emit('open-group-settings')"
      @changed="$emit('refresh-group-members')"
    />

    <!-- First-handshake wait — an OVERLAY, drawn on top of the untouched chat
         surface.

         Deliberately not an empty state and not a notice strip inside the
         layout: the conversation underneath is real (its header, its history,
         its composer) and must keep its geometry. Replacing or hiding any of it
         would make the pane jump when the wait ends and would change how the
         same session looks before and after its first handshake. A mask that
         covers the pane in place says "you cannot act yet" without altering
         what lies under it.

         The lock itself is `effectiveInputDisabled`; this only explains it. -->
    <div
      v-if="modelInitPending"
      class="model-init-mask"
      data-role="model-init-pending"
      role="status"
      aria-live="polite"
    >
      <div class="model-init-card">
        <LoadingIndicator size="md" inline />
        <div class="model-init-title">{{ t('chat.modelInit.pendingTitle') }}</div>
        <div v-if="t('chat.modelInit.pendingDesc')" class="model-init-desc">
          {{ t('chat.modelInit.pendingDesc') }}
        </div>
      </div>
    </div>

    <!-- Sync failure. The wait ended without a model list, and this says WHY.
         Deliberately NOT the mask: by the time this appears the composer is
         usable again, so covering the pane would repeat exactly the "stuck"
         feeling the wait itself must avoid. It sits in the notice slot above the
         queue, carries the agent's OWN words (many name the login command to
         run), and withdraws itself.

         The reason is not re-worded or summarised: it is the only part the user
         can act on. -->
    <div
      v-if="modelInitFailure"
      class="model-init-error"
      data-role="model-init-error"
      role="alert"
    >
      <span class="model-init-error-mark" aria-hidden="true">!</span>
      <div class="model-init-error-body">
        <div class="model-init-error-title">
          {{ modelInitFailureNeedsLogin
            ? t('chat.modelInit.failedNeedsLogin', { agent: getAgentName(identity.currentAgentId.value) })
            : t('chat.modelInit.failedTitle') }}
        </div>
        <!-- The agent's own words stay visible even in the sign-in case: they
             usually name the exact command to run, which is the part the user
             needs. The title only adds the "what to do about it". -->
        <div class="model-init-error-desc">{{ modelInitFailure }}</div>
        <!-- Backend-declared sign-in instruction. It comes from the backend
             spec, not a client-side backend-id table, so adding a backend
             automatically gets its own login hint. -->
        <div
          v-if="modelInitFailureNeedsLogin && agentLoginHint(identity.currentAgentId.value)"
          class="model-init-login-hint"
        >
          {{ t('chat.modelInit.loginHint', { hint: agentLoginHint(identity.currentAgentId.value) }) }}
        </div>
        <!-- Sign-in actions. The agent's prose names a terminal command, but on
             a device without a terminal (phone, tablet) the QR is the only
             action the user can complete — and for doubao it is the ONLY way in
             at all. Both buttons are the same components as the auth_required
             error card, so the two entry points cannot drift. -->
        <div
          v-if="modelInitFailureNeedsLogin && (agentLoginCmd(identity.currentAgentId.value) || supportsQRLogin(identity.currentAgentId.value))"
          class="model-init-error-actions"
        >
          <LoginCommandButton
            v-if="agentLoginCmd(identity.currentAgentId.value)"
            :command="agentLoginCmd(identity.currentAgentId.value)"
          />
          <LoginQRButton
            v-if="supportsQRLogin(identity.currentAgentId.value)"
            :backend="currentAgent?.backend || ''"
            @success="onQRLoginSuccess"
          />
        </div>
      </div>
      <button
        type="button"
        class="model-init-error-close"
        :title="t('common.close')"
        :aria-label="t('common.close')"
        @click="dismissModelInitFailure"
      >×</button>
    </div>

    <!-- Upstream retry notice — transient, never part of the transcript. Sits
         above the queue so a long silent retry explains itself. -->
    <RetryNotice :sessionId="identity.currentSessionId.value" :active="loading" />

    <!-- Queued messages — kept OUT of the conversation list; shown and managed
         here, directly above the input. 只读壳下不渲染：归档会话 / 任务执行会话
         没有可发消息的入口。 -->
    <ScheduledMessageBar
      v-if="!isReadOnlySession"
      :messages="scheduledPending"
      :busy="scheduledBusy"
      @cancel="handleScheduledCancel"
      @reschedule="handleScheduledReschedule"
      @edit="handleScheduledEdit"
    />

    <QueuedMessageBar
      v-if="!isReadOnlySession"
      :messages="queuedMessages"
      :midTurnSupported="midTurnSupported"
      :busy="pendingActionBusy"
      :editBusy="editBusy"
      :mergeBusy="mergeBusy"
      @remove="handleRemovePending"
      @action="handlePendingAction"
      @edit="handleEditPending"
      @merge="handleMergeQueue"
      @reorder="handleReorderQueue"
    />

    <!-- Unified input container — hidden when no agents configured -->
    <ChatInputBar
      v-if="agentsList.length > 0 && (!isWorkflowSession || workflowNode) && !isReadOnlySession"
      ref="inputBarRef"
      :inputDisabled="effectiveInputDisabled"
      :loading="nodeViewActive ? nodeSessionRunning : loading"
      :currentFile="currentFile"
      :currentDir="currentDir"
      :attachedFiles="attachedFiles"
      :quotes="stagedQuotes"
      :mentions="stagedMentions"
      :messages="visibleMessages"
      :autoSpeechEnabled="autoSpeech.enabled.value"
      :freeDialogPhase="freeDialog.phase.value"
      :freeDialogTranscript="freeDialog.liveTranscript.value"
      :freeDialogCanInterrupt="freeDialog.canInterrupt.value"
      :freeDialogCapturedMs="freeDialog.capturedMs.value"
      :refreshingSession="refreshingSession"
      :currentSessionId="identity.currentSessionId.value"
      :targetSessionId="nodeViewActive ? (workflowNode.sessionId || '') : ''"
      :targetSessionRunning="nodeSessionRunning"
      :targetModelName="nodeSessionState.modelName"
      :targetModeName="nodeSessionState.modeName"
      :targetModelUnlisted="nodeSessionState.modelUnlisted"
      :targetAutoApprove="nodeSessionState.autoApprove"
      :targetAgentId="nodeSessionState.agentId"
      :targetCommands="nodeSessionState.commands"
      :targetModes="nodeSessionState.modes"
      :targetEfforts="nodeSessionState.efforts"
      :targetEffortId="nodeSessionState.effortId"
      :targetUsage="nodeSessionState.usage"
      :chatUnreadCount="store.state.chatUnreadCount"
      :chatRunning="identity.runningSessions.value.size > 0"
      :currentSessionRunning="identity.runningSessions.value.has(identity.currentSessionId.value)"
      :currentModelId="identity.currentModelId.value"
      :currentModelName="identity.currentModelName.value"
      :currentModelUnlisted="currentModelUnlisted"
      :currentModeName="identity.currentModeName.value"
      :currentAgentId="identity.currentAgentId.value"
      :acpSyncing="acpSyncing"
      :busyKind="busy"
      :active="props.active"
      :isGroupSession="isGroupSession"
      :isWorkflowSession="isWorkflowSession"
      :stopTargets="stopTargets"
      :groupMembers="props.groupMembers"
      :groupCruise="props.groupCruise"
      :groupParallelDefault="props.groupParallelDefault"
      :groupMode="props.groupMode"
      :placeholderOverride="isWorkflowSession ? (workflowNodeLocked ? t('workflow.run.lockedAfterHandoff') : workflowInputPlaceholder) : ''"
      @send="onComposerSend"
      @schedule-send="scheduleMessage"
      @btw="handleBtw"
      @cancel="handleComposerCancel"
      @stop-member="handleStopMember"
      @add-attached="addAttachedFile"
      @remove-attached="removeAttachedFile"
      @remove-attached-by-path="handleRemoveAttachedEntry"
      @add-mention="handleAddMention"
      @remove-mention="removeStagedMention"
      @mention-click="handleMentionClick"
      @remove-quote="removeStagedQuote($event)"
      @quote-click="handleQuoteClick"
      @open-session-tab="identity.openSessionTab"
      @open-session-search="$emit('open-session-search')"
      @file-tag-click="handleFileTagClick"
      @toggle-auto-speech="autoSpeech.toggle"
      @toggle-free-dialog="toggleFreeDialog"
      @create-session="() => manager.createSession()"
      @show-agent-selector="handleShowAgentSelector"
      @archive-session="() => manager.archiveCurrentSession((draftId) => inputBarRef.value?.deleteDraft(draftId))"
      @destroy-session="() => manager.destroyCurrentSession((draftId) => inputBarRef.value?.deleteDraft(draftId))"
      @share-session="handleOpenSessionShare"
      @open-user-msg-index="handleOpenUserMsgIndex"
      @refresh-session="handleRefreshSession"
      @switch-model="handleSwitchModel"
      @switch-thinking-effort="handleSwitchThinkingEffort"
      @switch-mode="handleSwitchMode"
      @switch-config-option="handleSwitchConfigOption"
      @sync-acp-session="handleSyncAcpSession"
      @open-group-settings="$emit('open-group-settings')"
      @toggle-group-cruise="$emit('toggle-group-cruise', $event)"
      @toggle-group-parallel="$emit('toggle-group-parallel', $event)"
      @node-session-changed="reloadNodeSessionState"
      @node-session-config="patchNodeSessionSettings"
    />

    <!-- 工作流运行概览的底部条：整块面板的最底部（节点会话的输入栏在上面）。
         左边是会话列表入口，右边是对整条运行的命令（继续 / 暂停 / 中止）和
         最右端的交互式·无人值守开关；流程快照入口在头部 WorkflowStageHeader。 -->
    <WorkflowRunFooter
      v-if="isWorkflowSession && !isReadOnlySession && !workflowSnapshotOpen"
      :run="workflowRun"
      :node-chat="workflowNode"
      :chat-unread-count="store.state.chatUnreadCount"
      :chat-running="identity.runningSessions.value.size > 0"
      @open-session-list="identity.openSessionTab()"
      @refresh="onWorkflowFooterRefresh"
      @archive-session="() => manager.archiveCurrentSession((draftId) => inputBarRef.value?.deleteDraft(draftId))"
      @destroy-session="() => manager.destroyCurrentSession((draftId) => inputBarRef.value?.deleteDraft(draftId))"
    />

    <!-- 只读壳的底部命令栏：整块面板最底部，照 WorkflowRunFooter 同一套布局。
         左边会话列表胶囊（窄屏上这就是唯一的会话列表入口），右边是命令
         （继续对话 / 返回任务 / 恢复会话）。输入栏只读时不渲染。 -->
    <ChatReadOnlyFooter
      v-if="isReadOnlySession && !workflowSnapshotOpen"
      :mode="readOnlyMode"
      :task-id="identity.currentSessionTask.value?.taskId || 0"
      :can-continue="canContinueFromReadOnly"
      :continuing="continuingFromReadOnly"
      :resuming="resumingArchived"
      :destroying="destroyingArchived"
      :chat-unread-count="store.state.chatUnreadCount"
      :chat-running="identity.runningSessions.value.size > 0"
      @continue="continueFromReadOnly"
      @back-to-task="backToTaskFromReadOnly"
      @resume="resumeArchivedSession"
      @destroy="destroyArchivedSession"
      @open-session-list="identity.openSessionTab()"
    />

    <!-- Conversation index as an always-visible numbered rail.
         Mounted HERE rather than inside ChatMessageList: it has to run the full
         height of the pane (not just the message scroller) so the axis still
         reads as one continuous thing. The rows come from the message list's own
         composable, so it can never disagree with the index drawer. -->
    <ChatMessageRail
      v-if="messageListRef && (!isWorkflowSession || nodeViewActive)"
      :messages="messageListRef.userMsgIndexList"
      :active-id="messageListRef.railActiveId"
      :resolve-speaker="messageListRef.getRailSpeakerResolver()"
      :has-btw="messageListRef.getBtwAnchorLookup()"
      :get-scroller="messageListRef.getMessagesEl"
      :bottom-inset="railBottomInset"
      :generating="railGenerating"
      :pending-active="railPendingActive"
      @select="handleRailSelect"
      @select-pending="handleRailSelectPending"
    />

  </div>

  <!-- Quote detail drawer — a SINGLETON, opened for whichever quote card was
       clicked (input chip or sent bubble). Not mounted per message: the drawer
       shows one quote at a time, and ChatMessageItem already mounts two drawers
       per message. -->
  <QuoteDetailDrawer
    :open="quoteDetail.open.value"
    :quote="quoteDetail.quote.value"
    :mode="quoteDetail.mode.value"
    :saving="quoteNoteSaving"
    @close="quoteDetail.close()"
    @save="saveQuoteNote"
    @jump="jumpToQuoteSource"
  />

  <!-- Metadata Modal -->
  <ChatMetadataModal
    :show="metadataDrawer.effectiveOpen.value"
    :data="metadataModal.data"
    :backend="metadataModal.backend"
    :createdAt="metadataModal.createdAt"
    :relatedFile="metadataModal.relatedFile"
    :messageId="metadataModal.messageId"
    :sessionId="metadataModal.sessionId"
    :ftsIndexed="metadataModal.ftsIndexed"
    :vecIndexed="metadataModal.vecIndexed"
    :formatDetailTime="render.formatDetailTime"
    @close="metadataDrawer.close()"
  />

  <!-- Tool Detail Overlay -->
  <ToolDetailDrawer
    :show="toolDetailDrawer.effectiveOpen.value"
    :toolName="toolDetailOverlay.name"
    :toolSubagentType="toolDetailOverlay.subagentType"
    :toolSummary="toolDetailOverlay.summary"
    :toolInputHtml="toolDetailOverlay.inputHtml"
    :toolOutputHtml="toolDetailOverlay.outputHtml"
    :toolStatus="toolDetailOverlay.status"
    :toolDone="toolDetailOverlay.done"
    :toolDuration="toolDetailOverlay.duration"
    :displayNameOverride="toolDetailOverlay.displayNameOverride"
    :toolStale="toolDetailOverlay.stale"
    :toolInput="toolDetailOverlay.input"
    :toolOutput="toolDetailOverlay.output"
    :toolCallId="toolDetailOverlay.toolCallId"
    :activeCard="toolDetailOverlay.card"
    :readOnly="isReadOnlySession"
    @close="closeToolDetailOverlay()"
    @file-open="handleFileOpenInOverlay"
    @send-message="handleToolSendMessage"
    @task-card-click="(taskId) => $emit('task-card-click', taskId)"
    @open-app="(appId) => $emit('open-app', appId)"
    @click="handleOverlayRetryClick"
  />

  <!-- Fork target picker: a single agent, or a whole new group. Reuses the
       create-page picker (segmented single/group switch + instance stepper +
       inline host dot) so forking into a group behaves exactly like creating
       one. -->
  <AgentSelectorDrawer
    :open="forkAgentSelectorDrawer.effectiveOpen.value"
    :modelValue="forkModelValue"
    :multiple="forkCreatingGroup"
    :group-mode="forkCreatingGroup"
    :allow-instances="forkCreatingGroup"
    :max-instances="forkCreatingGroup ? store.state.groupMaxMembers : 0"
    :show-mode-switch="true"
    :host-id="forkHostAgentId"
    :host-label="t('group.hostLabel')"
    :host-active-label="t('group.hostActiveLabel')"
    :host-badge="t('group.host')"
    :confirm-label="forkCreatingGroup ? t('group.createGroup') : t('chat.session.selectAgentForFork')"
    :title="forkCreatingGroup ? t('group.selectMembers') : t('chat.session.selectAgentForFork')"
    :show-agent-actions="!forkCreatingGroup"
    :default-badge="t('chat.sessionSetting.defaultBadge')"
    :set-default-title="t('session.setAsDefaultAgent')"
    :config-title="t('session.configAgent')"
    @update:open="onForkPickerOpenChange"
    @switch-mode="onForkModeSwitch"
    @update:host-id="v => forkHostAgentId = v"
    @select="handleForkAgentSelect"
  />

  <!-- Conversation share (opened from the input action bar) -->
  <SessionShareDialog
    :open="sessionShareOpen"
    :session-id="sessionShareId"
    @close="sessionShareOpen = false"
  />

  <!-- /btw side-question answer. Mounted here (not in ChatInputBar) so it
       inherits this component's chatRender/chatSession/chatUI/autoSpeech
       provides, and the answer renders through the exact same pipeline as a
       chat message. -->
  <BtwAnswerDrawer
    ref="btwDrawerRef"
    :records="btwDrawerRecords"
    :expanded-tools="render.expandedTools"
    :block-tasks="render.blockTasks"
    :static-block-cache="render.staticBlockCache"
  />

  <!-- Queued-message editor: text plus attachments, saved in place. -->
  <QueuedMessageEditSheet
    :open="editEntry !== null"
    :entry="editEntry ? editEntry.entry : null"
    :saving="editBusy !== ''"
    @close="closeEditPending"
    @save="handleEditSave"
  />

  <!-- The same sheet, retitled, for a scheduled message: editing text and
       attachments is the same job in both cases, and a second copy of the
       editor would drift. -->
  <QueuedMessageEditSheet
    :open="scheduledEdit !== null"
    :entry="scheduledEdit ? scheduledEdit.entry : null"
    :saving="scheduledEditBusy"
    :title="t('chat.schedule.editTitle')"
    :hint="t('chat.schedule.editPrompt')"
    @close="closeScheduledEdit"
    @save="handleScheduledEditSave"
  />

  <!-- 需确认卡的弹出层：只弹在所属会话里（关闭不等于拒绝，卡片还在等）。 -->
  <CardDialogOverlay v-if="identity.currentSessionId.value && !isReadOnlySession" :session-id="identity.currentSessionId.value" />
</template>

<script setup>
import { ref, computed, watch, onUnmounted, onMounted, inject, provide, toRef, nextTick, defineAsyncComponent } from 'vue'
import { takeChatHydration } from '@/composables/useProjectSwitchCache'
import CardDialogOverlay from '@/components/chat/CardDialogOverlay.vue'
import { useI18n } from 'vue-i18n'
import { appLog } from '@/utils/appLog'
import { looksLikeAgentAuthError } from '@/utils/agentAuthError'
import { decideModelInitFailure, modelInitFailureKey } from '@/utils/modelInitNotice'
import { NEAR_BOTTOM_PX } from '@/utils/scrollState'
import { groupBtwRecords, currentAnchorKey } from '@/utils/btwAnchors.ts'
import { resolveMentionDisplayName, GROUP_USER_TARGET_NAME } from '@/utils/groupRouting.ts'
import { apiGet, apiPost, apiPatch } from '@/utils/api'
import { gt } from '@/composables/useLocale'
import { useTabDrawer } from '@/composables/useTabDrawer'
import { buildAsyncComponentOptions } from '@/composables/useAsyncComponent'

import ChatMetadataModal from './ChatMetadataModal.vue'

import ToolDetailDrawer from './ToolDetailDrawer.vue'
import QuoteDetailDrawer from './QuoteDetailDrawer.vue'
import BtwAnswerDrawer from './BtwAnswerDrawer.vue'
import ChatInputBar from './ChatInputBar.vue'
import ChatMessageList from './ChatMessageList.vue'
import ChatReadOnlyFooter from './ChatReadOnlyFooter.vue'
import ChatMessageRail from './ChatMessageRail.vue'
import QueuedMessageBar from './QueuedMessageBar.vue'
import ScheduledMessageBar from './ScheduledMessageBar.vue'
import { useScheduledMessages } from '@/composables/useScheduledMessages'
import RetryNotice from './RetryNotice.vue'
import LoginQRButton from './LoginQRButton.vue'
import LoginCommandButton from './LoginCommandButton.vue'
import QueuedMessageEditSheet from './QueuedMessageEditSheet.vue'
import PlanPanel from './PlanPanel.vue'
import TeamPanel from './TeamPanel.vue'
import GroupMemberPanel from './GroupMemberPanel.vue'
import BusyBar from '@/components/common/BusyBar.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
/**
 * The workflow run panel is lazy: it is only rendered for `session_type ===
 * 'workflow'`, and almost every chat is not a workflow. A static import would put
 * the run poller in the first-screen graph for everyone.
 */
import { resolveWorkflowAskTarget, normalizeAskAnswer } from '@/components/workflow/askRouting'
import { advanceNodeFollow, filterMessagesForNode, mergeNodeMessages, nodeExecutions, oldestDbMessageId, viewedExecOfRun } from '@/components/workflow/nodeChat'
import { waitingAnswerTargetOf, waitingNodes } from '@/components/workflow/runStages'
import { playNodeFollowSlideIn } from '@/components/workflow/nodeFollowMotion'
import { setWorkflowHandoffTargets } from '@/components/workflow/handoffTargets'
import { setWorkflowSpeakerRuns } from '@/components/workflow/speakers'
import { useRunPolling } from '@/components/workflow/useRunPolling'
import { answerQuestion, chatWithNode, getRunBySession, stopNode } from '@/components/workflow/api'
import { openWorkflowNodeRequest } from '@/components/workflow/nodeRequest'
import { usePanelBack } from '@/composables/useBackHandler'

const WorkflowRunPanel = defineAsyncComponent(
  buildAsyncComponentOptions({ loader: () => import('@/components/workflow/WorkflowRunPanel.vue') }),
)
// 同属运行会话专用：底部操作栏跟面板一样懒加载，非工作流会话不进首屏包。
const WorkflowRunFooter = defineAsyncComponent(
  buildAsyncComponentOptions({ loader: () => import('@/components/workflow/WorkflowRunFooter.vue') }),
)
// 快照视图复用工作流编辑画布（只读快照模式）；同样是懒加载，别把 Vue Flow 拉进首屏包。
const WorkflowCanvas = defineAsyncComponent(
  buildAsyncComponentOptions({ loader: () => import('@/components/workflow/WorkflowCanvas.vue') }),
)
import { usePlanProgress } from '@/composables/usePlanProgress'
import { useChatRender } from '@/composables/useChatRender.ts'
import { formatToolOutput } from '@/utils/renderToolDetail.ts'
import { useChatStream } from '@/composables/useChatStream.ts'
import { useChatSession, loadSessionsOnce } from '@/composables/useChatSession.ts'
import { useSessionIdentity, getSessionId, reconcileModelSelection } from '@/composables/useSessionIdentity.ts'
import { useTaskTab } from '@/composables/useTaskTab.ts'
import { useSessionManager } from '@/composables/useSessionManager.ts'
import { createChatMessageStore } from '@/composables/useChatMessageStore.ts'
import { useAcpSession } from '@/composables/useAcpSession'
import { queuedMessages, setActiveQueueSession, addQueued, clearQueue, getQueue, markSendCommitted } from '@/composables/useMessageQueue.ts'

import { useAgents, populateACPStateFromCache } from '@/composables/useAgents'
import { isModelUnlisted } from '@/utils/modelSelection'
import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'
import { useToast } from '@/composables/useToast.ts'
import { useFeatureFlags, useShareKindAllowed, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { stopGroupMember } from '@/composables/useGroupChat'
import { collectStopTargets } from '@/utils/chatStopTargets'
import { useFilePathAnnotation } from '@/composables/useFilePathAnnotation.ts'
import { useNotification } from '@/composables/useNotification.ts'
import { resolveMidTurnSupported, parseMessages } from '@/utils/chatSessionUtils.ts'
import { serverConfig, patchAgentPref, localConfig } from '@/composables/useSettingsConfig'
import { nextClientSeq } from '@/utils/chatStreamUtils.ts'
import { useFileUpload } from '@/composables/useFileUpload.ts'
import { useChatContext } from '@/composables/useChatContext.ts'
import { relativizeProjectPath } from '@/utils/quoteQuestionUtils.ts'
import { resetQuotePin, useQuoteQuestion } from '@/composables/useQuoteQuestion.ts'
import { fromStagedQuote, fromFileEntry, materializeQuotes, buildMessageQuote, quotableMessageText } from '@/utils/quoteItem.ts'
import { jumpToQuoteSource as jumpToQuoteSourceImpl } from '@/utils/quoteJump'
import { stripGroupProtocolTags, stripGoalSatisfiedTag, serializeMentionCards } from '@/utils/groupRouting.ts'
import { useQuoteDetail } from '@/composables/useQuoteDetail.ts'
import { pendingMessageNavigation, consumePendingMessageNavigation, setPendingMessageNavigation } from '@/composables/useMessageNavigation.ts'
import { openExternalUrl } from '@/utils/externalLink.ts'
import { buildSendPayload, buildRetryPayload, fileEntryKey, isItemEntry, normalizeFileEntry } from '@/utils/fileAttachmentUtils.ts'
import { enqueueAndMaybeStart } from '@/utils/chatQueueSend.ts'
import { trackInFlightSend, untrackInFlightSend } from '@/utils/chatStreamUtils.ts'
import { refreshCurrentFile } from '@/composables/useFileRefresh.ts'
import { sameFilePath } from '@/utils/path.ts'
import { decidePendingNavigation, jumpFailureMessageKey } from '@/utils/pendingNavigation.ts'
import { playNotificationSound } from '@/composables/useNotificationSound.ts'
import { useAutoSpeech, extractSpeakableText } from '@/composables/useAutoSpeech.ts'
import { pickUnspokenReply } from '@/utils/speakableReply.ts'
import { StreamSpeechSegmenter } from '@/utils/streamSpeech.ts'
import { useFreeDialog, freeDialogSessionId } from '@/composables/useFreeDialog.ts'
import { useSwipeSession } from '@/composables/useSwipeSession.ts'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import { store } from '@/stores/app.ts'

import { useDialog } from '@/composables/useDialog'

import AgentSelectorDrawer from '@/components/common/AgentSelectorDrawer.vue'
import SessionShareDialog from '@/components/session/SessionShareDialog.vue'

import { useToolDetailDrawer } from '@/composables/useToolDetailDrawer.ts'
import { getToolCallDetail } from '@/composables/useToolCallDetail.ts'

const { t } = useI18n()
const TAG = 'ChatPanel'

const props = defineProps({
    active: Boolean,
    // Focus-aware keyboard gating: global chat shortcuts (Ctrl+←/→, Ctrl+Delete)
    // fire only when the chat pane is the one the user is working in.
    keyboardActive: { type: Boolean, default: true },
    currentFile: Object,
    currentDir: String,
    // Group roster, owned by App.vue (the header avatar stack lives there).
    // Passed down so the roster is fetched once, not once per consumer.
    groupMembers: { type: Array, default: () => [] },
    /** Group mode ("host" | "free"). Selects the group empty-state copy in
     *  ChatMessageList: the two modes route completely differently, so a single
     *  hint would describe one mode and mislead in the other. */
    groupMode: { type: String, default: 'host' },
    groupHostMemberId: { type: String, default: '' },
    resolveGroupSpeaker: { type: Function, default: null },
    resolveGroupSpeakerByName: { type: Function, default: null },
    /** 工作流运行会话的节点发言人解析（节点会话 id → 节点名 + 智能体），由
     *  App.vue 按 run 的节点记录构造。工作流不是群聊，群那套 resolver 查不到
     *  节点会话，所以单独一个口子。 */
    resolveWorkflowSpeaker: { type: Function, default: null },
    resolveWorkflowSpeakerByName: { type: Function, default: null },
    /** The group's auto-cruise switch value (owned by App's useGroupMembers).
     *  Forwarded to ChatInputBar's session-info bar chip; the toggle is emitted
     *  back up so App owns the PATCH + roster refresh. */
    groupCruise: { type: Boolean, default: false },
    /** The group's free-mode concurrency switch value (owned by App's
     *  useGroupMembers). Forwarded to ChatInputBar's session-info bar chip; the
     *  toggle is emitted back up so App owns the PATCH + roster refresh. */
    groupParallelDefault: { type: Boolean, default: false },
})
const emit = defineEmits(['open', 'message', 'task-card-click', 'open-app', 'open-session-search', 'open-group-settings', 'open-agent-config', 'toggle-group-cruise', 'toggle-group-parallel', 'refresh-group-members'])

// ── Singletons ──
const identity = useSessionIdentity()
const agentsComposable = useAgents()
const { agents: agentsList, getAgent, getAgentBackend, getAgentName, getAgentAvatar, isAgentModelInitPending, agentModelSyncError, agentModelSyncAttempt, supportsQRLogin, agentLoginHint, agentLoginCmd } = agentsComposable

/** Whether the current agent's backend can join a running turn. Drives the
 *  queued bubble's single action: "insert into the current reply" vs
 *  "interrupt and send".
 *
 *  The rule lives in resolveMidTurnSupported (chatSessionUtils) so it is unit
 *  tested. The capability is the agent's own (supportsMidTurn), which now covers
 *  both transports: ACP backends inject over their connection, and the in-process
 *  built-in agent injects through its own turn loop. A GROUP session is forced to
 *  interrupt: it has no single running reply to join and the inject endpoint can
 *  never find a connection under the group id. */
const midTurnSupported = computed(() =>
  resolveMidTurnSupported(
    isGroupSession.value,
    agentsComposable.supportsMidTurn(identity.currentAgentId.value || ''),
  ),
)
/**
 * Whether the chip shows a model the agent's current list does not offer.
 *
 * The choice is kept on purpose (enterprise catalogues and BYOK are configured
 * out of band — see modelSelection.ts), but presenting it with no marker reads
 * as "this model is still available". The chip adds a warning glyph instead of
 * moving the user off their explicit choice.
 */
const currentModelUnlisted = computed(() =>
  isModelUnlisted(
    getAgent(identity.currentAgentId.value || '')?.models || [],
    identity.currentModelId.value,
  ),
)
/** queueId (or id) of the queued bubble whose action request is in flight. */
const pendingActionBusy = ref('')
/** Whether the queue-wide merge request is in flight. */
const mergeBusy = ref(false)
/**
 * queueId of the queued message whose EDIT save is in flight.
 *
 * Deliberately separate from pendingActionBusy/mergeBusy: the three act on
 * different buttons, and sharing one ref would disable every other row's
 * controls while one row is saving — a silent UI regression with no error.
 */
const editBusy = ref('')
/**
 * The queue entry currently open in the edit sheet (null = closed).
 *
 * Holds `{ sessionId, entry }`, not just the entry: the sheet seeds its draft
 * from the text and attachments on open, the diff on save compares against this
 * snapshot, and the PATCH is addressed by the session the entry was QUEUED IN.
 * Capturing that session here (rather than re-reading the active one on save)
 * keeps a draft bound to its own queue: a programmatic session switch (deep
 * link, notification) must not retarget the request at whatever is on screen.
 */
const editEntry = ref(null)
const scheduledEdit = ref(null)
const scheduledEditBusy = ref(false)
const messages = ref([])
const messageStore = createChatMessageStore(messages)
/** Rendered messages = persisted messages (pending messages already in messages.value with pending: true) */
const renderedMessages = computed(() => messages.value)
const inputDisabled = ref(false)
const loading = ref(false)
const currentAgent = computed(() => getAgent(identity.currentAgentId.value) || null)

/**
 * The current session is waiting for its FIRST handshake.
 *
 * Creating a session is what makes an ACP runtime speak, so between "session
 * created" and "model list arrived" the surface must not accept work: a turn
 * sent now would ride on a guessed model. This is derived from the server's
 * `modelsSyncing` (a probe is running RIGHT NOW), not from "never asked" — see
 * isAgentModelInitPending. Kept separate from `inputDisabled` because they are
 * different facts: that one is transient UI state owned by switching/replay,
 * this one is server-derived and lifts when agents_updated replaces the record.
 */
/**
 * How long the mask may stay up before the UI stops waiting on its own.
 *
 * The server's AUTOMATIC probe budget is 180s because a first run may be an
 * `npx -y …@latest` download (measured ~113s for the claude adapter), but that
 * is not the true worst case: after the deadline the probe still runs its
 * closing session/delete step under a further 10s bound, so an in-flight probe
 * can outlive this timer. That is why this is a fallback rather than a mirror —
 * the mask may lift slightly before the server has finished, and the probe then
 * completes in the background (its `agents_updated` still refreshes the record).
 *
 * It exists because the mask otherwise has NO exit of its own: it lifts only
 * when an `agents_updated` arrives, and that event can be dropped (a closed
 * WebSocket, a reload racing the broadcast). Without this the user would sit
 * behind a mask that never clears, with no way out.
 *
 * On expiry the input opens and the probe keeps running in the background — a
 * late answer still fills the picker, it just no longer blocks the user.
 */
const MODEL_INIT_MAX_WAIT_MS = 180_000

/** Set once the local budget expires for this agent; cleared when it changes. */
const modelInitTimedOut = ref(false)
let modelInitTimer = null

function clearModelInitTimer() {
  if (modelInitTimer !== null) {
    clearTimeout(modelInitTimer)
    modelInitTimer = null
  }
}

/** True while the server says this agent has not been initialized yet. */
const modelInitServerPending = computed(() => {
  const aid = identity.currentAgentId.value
  if (!aid) return false
  return isAgentModelInitPending(aid)
})

const modelInitPending = computed(() => modelInitServerPending.value && !modelInitTimedOut.value)

// Arm/clear the local budget as the state flips. A new agent (or a fresh
// pending episode for the same one) starts its own 30s window.
watch(
  () => `${identity.currentAgentId.value}|${modelInitServerPending.value}`,
  () => {
    clearModelInitTimer()
    modelInitTimedOut.value = false
    if (!modelInitServerPending.value) return
    modelInitTimer = setTimeout(() => {
      modelInitTimer = null
      modelInitTimedOut.value = true
    }, MODEL_INIT_MAX_WAIT_MS)
  },
  { immediate: true },
)

onUnmounted(clearModelInitTimer)

/**
 * The failure to report after a sync ends badly; '' when there is nothing to
 * say.
 *
 * A separate piece of state from the mask on purpose. The mask means "you
 * cannot act yet" and locks the composer; this means "it tried, it failed, here
 * is what the agent said" and must NOT lock anything — the user can already
 * type by then. Collapsing the two would either keep the box locked for an
 * error, or let the error vanish with the mask.
 */
const modelInitFailure = ref('')
/** Whether that failure is really "sign this agent in", so the title can say so. */
const modelInitFailureNeedsLogin = computed(() => looksLikeAgentAuthError(modelInitFailure.value))
/** `<agent>|<attempt>|<reason>` the user already closed. */
const modelInitFailureDismissed = ref('')

function currentModelInitFailureKey() {
  const aid = identity.currentAgentId.value
  return modelInitFailureKey(aid, agentModelSyncError(aid), agentModelSyncAttempt(aid))
}

// No timer: a sync failure is something the user has to act on (sign in, fix
// the binary), so it stays until they close it. Auto-withdrawing it after a few
// seconds is how the old version managed to hide the only explanation.
function dismissModelInitFailure() {
  // Remember WHICH verdict was dismissed. Without this the derived watch below
  // would immediately re-show it, since "settled with an error" stays true.
  modelInitFailureDismissed.value = currentModelInitFailureKey()
  modelInitFailure.value = ''
}

/**
 * The QR sign-in completed. The banner's "not signed in" verdict describes the
 * probe that ran BEFORE the scan, so leaving it up would tell the user to do
 * something they just did. The next probe (next session) refreshes the real
 * state.
 */
function onQRLoginSuccess() {
  dismissModelInitFailure()
}

// Report the reason whenever a sync is SETTLED with an error — deliberately not
// on the falling edge of the syncing flag.
//
// A probe that fails on a missing binary finishes in milliseconds, often before
// the client's first /api/agents response lands. The falling edge is then never
// observed (the first sight is already `false`), and edge-driven reporting
// skipped the one case this notice exists for: a picker that is empty with no
// explanation of any kind.
watch(
  () => `${identity.currentAgentId.value}|${modelInitServerPending.value}|${agentModelSyncError(identity.currentAgentId.value) || ''}|${agentModelSyncAttempt(identity.currentAgentId.value)}`,
  () => {
    // The decision rules (including "a new attempt forgets the old dismissal")
    // live in utils/modelInitNotice.ts so they are testable without mounting
    // this panel.
    const decision = decideModelInitFailure({
      agentId: identity.currentAgentId.value,
      pending: modelInitServerPending.value,
      reason: agentModelSyncError(identity.currentAgentId.value),
      attempt: agentModelSyncAttempt(identity.currentAgentId.value),
      dismissedKey: modelInitFailureDismissed.value,
    })
    modelInitFailureDismissed.value = decision.dismissedKey
    modelInitFailure.value = decision.show
  },
  { immediate: true },
)

// (Switching agents is handled inside the watch above: its key includes the
// agent id, and an agent with nothing to report clears the text. A separate
// dismiss-on-switch handler would mark the NEW agent's failure as dismissed
// before it could ever be shown.)

/** 节点视图里「这一步已经交接」：会话锁住，要改只能重新运行。 */
const workflowNodeLocked = computed(() => {
  const node = nodeViewActive.value ? workflowNode.value : null
  if (!node) return false
  const execs = nodeExecutions(workflowRun.value, node.nodeId)
  const hit = node.execId ? execs.find((e) => e.execId === node.execId) : execs[execs.length - 1]
  return hit?.status === 'succeeded'
})

/** What ChatInputBar binds: either reason locks the box. */
const effectiveInputDisabled = computed(() => inputDisabled.value || modelInitPending.value || workflowNodeLocked.value)

/** A group-chat session (multiple agents). Derived from the session's stored
 *  TYPE, not the member roster: useGroupMembers clears the roster on any fetch
 *  failure, so a network blip used to make a group render as a single chat
 *  (fork/rewind/model chrome reappearing, avatar strip vanishing). The roster
 *  is only used to render members. Drives the suppression of single-agent-only
 *  controls in the message list and input bar. */
const isGroupSession = computed(() => identity.currentSessionType.value === 'group')

/** A workflow RUN session (`session_type = 'workflow'`). It renders the run panel
 *  instead of the composer: the only way to interact is the cards in the stream,
 *  so a text box would be a box that cannot send (spec 7.5 / 12.6). */
const isWorkflowSession = computed(() => identity.currentSessionType.value === 'workflow' || identity.currentSessionType.value === 'workflow_cron')

/** 只读壳：归档会话，或定时任务的一次执行（session_type='scheduled'，不在会话
 *  列表里）。两种都只读：不渲染输入栏、队列/计划/群面板与会话菜单，消息气泡
 *  走 readOnly（复制/查看详情保留）。见 docs/plans/2026-12-27-session-readonly-shell-design.md。 */
const isReadOnlySession = computed(() => identity.currentSessionReadOnly.value)
/** 只读壳的两种模式：归档会话 = archived，定时任务执行（含定时触发的工作流
 *  运行会话）= scheduled。 */
const readOnlyMode = computed(() => (identity.currentSessionArchived.value ? 'archived' : 'scheduled'))
/** 恢复归档会话的请求进行中（按钮禁用）。 */
const resumingArchived = ref(false)
/** 删除归档会话的请求进行中（按钮禁用）。 */
const destroyingArchived = ref(false)
/** 续接请求进行中（按钮禁用 + 显示「继续中…」）。 */
const continuingFromReadOnly = ref(false)

/** 定时任务执行会话能否「继续对话」：有执行行且它已结束（执行中没什么可续接
 *  的，服务端也会拒绝）。 */
const canContinueFromReadOnly = computed(() => {
  const task = identity.currentSessionTask.value
  if (!task?.taskId || !task.executionId) return false
  return !identity.runningSessions.value.has(identity.currentSessionId.value)
})

/**
 * 只读壳「继续对话」：把这次执行续接成一条普通会话，然后切过去。
 *
 * 走现成的 continueFromExecution：GET 查重（已续接过就打开那条）→ POST 新建
 * （复制源会话的消息与 external_session_id，标题「⏰ [MM-DD HH:MM] 任务名」）→
 * switchSession + 切 chat 页签。定时触发的工作流运行会话也走这条——它是一条
 * 独立的运行会话，续接出来的是普通 chat 会话（复制它的时间线）。
 */
async function continueFromReadOnly() {
  const task = identity.currentSessionTask.value
  if (!task?.taskId || !task.executionId || continuingFromReadOnly.value) return
  continuingFromReadOnly.value = true
  try {
    await identity.continueFromExecution(task.taskId, task.executionId, switchTab)
  } finally {
    continuingFromReadOnly.value = false
  }
}

/** 只读壳「返回任务」：切到任务页签并打开这条任务。 */
function backToTaskFromReadOnly() {
  const task = identity.currentSessionTask.value
  if (!task?.taskId) return
  const { navigateToTaskSettings } = useTaskTab()
  navigateToTaskSettings(task.taskId)
  switchTab('tasks')
}

/**
 * 只读壳「恢复会话」：POST /api/ai/session/resume，成功后重载这条会话。
 *
 * 重载是关键：`switchSession(同 id)` 会让历史响应带回 archived=false，
 * 顶部条随之消失、输入栏回来（同步状态全从同一个响应写）。恢复失败（会话数
 * 上限 409 等）只提示，不改界面。
 */
async function resumeArchivedSession() {
  const sid = identity.currentSessionId.value
  if (!sid || resumingArchived.value) return
  resumingArchived.value = true
  try {
    await apiPost('/api/ai/session/resume', { session_id: sid })
    // 重载这条会话：历史响应带回 archived=false，顶部条消失、输入栏回来。
    await identity.switchSession(sid, undefined, { includeArchived: false })
    loadSessionsOnce()
  } catch (err) {
    appLog.w(TAG, 'resume archived session failed', err)
    const msg = err instanceof Error ? err.message : ''
    toast.show(msg || t('sessionSearch.resumeFailed'), { type: 'warning' })
  } finally {
    resumingArchived.value = false
  }
}
/**
 * 只读壳「删除」（仅归档会话）：确认后 DELETE /api/ai/session/destroy。
 *
 * 与会话检索里归档会话的「删除」走同一条路（identity.destroySession →
 * useChatSession.destroySession）：409「被定时任务占用」时它自己会再弹一次
 * 确认；删完如果删的是当前会话，leaveGoneSession 会切到替换会话或列表里下一条。
 */
async function destroyArchivedSession() {
  const sid = identity.currentSessionId.value
  if (!sid || destroyingArchived.value) return
  const title = identity.currentSessionTitle.value || t('sessionSearch.untitledSession')
  const confirmed = await dialog.confirm(
    t('sessionSearch.destroyConfirm', { title }),
    { dangerous: true, title: t('sessionSearch.destroy'), confirmText: t('common.confirm') },
  )
  if (!confirmed) return
  destroyingArchived.value = true
  try {
    await identity.destroySession(sid)
  } finally {
    destroyingArchived.value = false
  }
}
// 当前查看的运行详情与选中的节点会话（为空 = 看整条运行）。
//
// 运行详情在这里统一持有（按会话查运行 id + useRunPolling 跟着
// workflow_run_update 事件刷新）：运行面板、节点视图、快照视图都读同一份，
// 不再各自拉取/订阅。快照视图打开时运行面板被顶掉，这份数据照样在刷新。
const workflowRunId = ref(null)
const workflowResolveError = ref(false)
const workflowResolving = ref(false)

async function resolveWorkflowRun(sessionId) {
  workflowRunId.value = null
  workflowResolveError.value = false
  workflowResolving.value = false
  if (!isWorkflowSession.value || !sessionId) return
  workflowResolving.value = true
  try {
    const found = await getRunBySession(sessionId)
    if (identity.currentSessionId.value !== sessionId) return
    workflowRunId.value = found?.id ?? null
  } catch (err) {
    appLog.w(TAG, 'resolve run by session failed', err)
    if (identity.currentSessionId.value === sessionId) workflowResolveError.value = true
  } finally {
    if (identity.currentSessionId.value === sessionId) workflowResolving.value = false
  }
}

watch(
  [() => identity.currentSessionId.value, () => isWorkflowSession.value],
  ([sid]) => {
    void resolveWorkflowRun(sid)
  },
  { immediate: true },
)

// 只在面板可见 + 拿到运行 id 时刷新。
const workflowRunPollingEnabled = computed(() => props.active !== false && !!workflowRunId.value)
const { run: workflowRun, loading: workflowRunLoading, reload: reloadWorkflowRun } =
  useRunPolling(workflowRunId, workflowRunPollingEnabled)

// 节点记录交给发言人缓存（消息的 speaker 是节点会话 id，见 speakers.ts）。
watch(
  workflowRun,
  (r) => {
    if (r && identity.currentSessionId.value) setWorkflowSpeakerRuns(identity.currentSessionId.value, r)
  },
  { immediate: true },
)

// 运行状态一变就让会话列表行刷新进度；等待态与终态还要重放一次消息（刚切过来时
// 订阅可能还没建好，卡片/节点气泡的 WS 事件会被丢掉）。
watch(
  () => [workflowRun.value?.status, workflowRun.value?.pausedCount ?? 0],
  ([status], prev) => {
    // 运行详情被清空（切会话时 workflowRun = null）不是状态变化：不 bump、不重放。
    // 否则切到一条正在跑的运行会话会先触发一次 status=undefined 的重放，
    // 把刚接上的实时气泡换成历史快照。
    if (!status) return
    if (prev && status === prev[0] && (workflowRun.value?.pausedCount ?? 0) === prev[1]) return
    store.state.sessionListVersion++
    if (status === 'running') return
    onWorkflowRunStatusChanged()
  },
)

const workflowNode = ref(null)

// ── 节点视图自己的历史（按节点会话拉，不借运行聚合的分页）──
//
// 以前节点视图是把运行聚合出来的消息过滤一遍，可顶部「还有 N 条更早消息」
// 用的仍是整条运行的 total——数字把别的节点也算进去了。现在节点视图按
// 当前那次执行的节点会话单独拉历史与分页，实时消息仍来自运行聚合。
const nodeHistory = ref([])
const nodeHistoryTotal = ref(0)
const nodeHistoryLoadingMore = ref(false)
const nodeHistoryNoMore = ref(false)
const nodeHistoryOldestId = ref(null)
let nodeHistorySeq = 0

const nodeViewActive = computed(() => isWorkflowSession.value && !!workflowNode.value)

// ── 节点视图的会话级状态（节点会话自己的，不是运行会话的）──
//
// 节点视图要长得跟普通单聊一样：模型 / 模式 / 思考强度 / 上下文用量 / 命令
// 都得来自那条节点会话。这里按节点会话 id 拉一次 settings 快照，喂给
// ChatInputBar 的 target* props；没有快照时给空值（不回落成运行会话的）。
const EMPTY_NODE_SESSION_STATE = {
  agentId: '',
  modelId: '',
  modelName: '',
  modelUnlisted: false,
  autoApprove: false,
  modeName: '',
  modeId: '',
  efforts: null,
  effortId: '',
  modes: null,
  commands: null,
  usage: null,
}
const nodeSessionState = ref({ ...EMPTY_NODE_SESSION_STATE })
let nodeSessionSeq = 0

/**
 * 节点视图下这条节点会话是否正在跑（停止按钮按它出现）。
 *
 * 看的是运行详情里那次执行的状态，不是 runningSessions：节点轮不走
 * session_update 的 completed 广播，runningSessions 里会一直留着「运行中」。
 * 运行详情跟着后端的 workflow_run_update 事件刷新，状态是准的。
 */
/** 节点视图里一次追问请求正在进行中（ChatWithNode 同步等回复）。 */
const nodeChatBusy = ref(false)
const nodeSessionRunning = computed(() => {
  const node = workflowNode.value
  if (!nodeViewActive.value || !node?.sessionId) return false
  // 本地正在发追问（ChatWithNode 是同步阻塞请求，运行详情里的节点状态不会
  // 变成 running），也要显示停止按钮。
  if (nodeChatBusy.value) return true
  const row = (workflowRun.value?.nodes ?? []).find((n) => n.sessionId === node.sessionId)
  return row?.status === 'running'
})

/** 拉一次节点会话的状态快照（模型 / 模式 / 强度 / 用量 / 命令）。
 *
 * 这里只做字段搬运，不决定「当前用的是哪个」：服务端已经把空值按
 * 「下一轮实际会用的值」补齐了（`modelId` / `thinkingEffortState.currentId` /
 * `modeState.currentModeId`，与 BuildChatRequest 同一份解析），所以单聊、节点
 * 视图、设置抽屉看到的是同一个答案。以前服务端返回的是行里的裸列值，模型空就
 * 显示「默认」、档位空就整个标签不渲染，跟真正跑的东西对不上。 */
async function loadNodeSessionState(sessionId) {
  if (!sessionId) {
    nodeSessionSeq++
    nodeSessionState.value = { ...EMPTY_NODE_SESSION_STATE }
    return
  }
  const seq = ++nodeSessionSeq
  try {
    const data = await apiGet(`/api/ai/session/settings?session_id=${encodeURIComponent(sessionId)}`)
    if (seq !== nodeSessionSeq) return
    const agentId = data?.agentId || ''
    const modelId = data?.modelId || ''
    const agent = getAgent(agentId)
    const modelName = agentsComposable.getAgentModel(agentId, modelId)?.name || modelId || ''
    const modes = data?.modeState?.availableModes || []
    const modeId = data?.modeState?.currentModeId || ''
    const levels = data?.thinkingEffortState?.availableLevels || []
    const effortId = data?.thinkingEffortState?.currentId || ''
    nodeSessionState.value = {
      agentId,
      modelId,
      modelName,
      modelUnlisted: isModelUnlisted(agent?.models || [], modelId),
      autoApprove: data?.autoApprove === true,
      modeName: modeDisplayName(modes.find((m) => m.id === modeId) || { id: modeId }),
      modeId,
      efforts: levels,
      effortId,
      modes,
      commands: data?.commands || [],
      usage: data?.usageState || null,
    }
  } catch (err) {
    appLog.w(TAG, 'load node session state failed', err)
    if (seq === nodeSessionSeq) nodeSessionState.value = { ...EMPTY_NODE_SESSION_STATE }
  }
}

// 节点视图打开 / 换执行 / 节点会话变了：重拉状态；退出节点视图清空。
watch(
  () => (nodeViewActive.value ? workflowNode.value?.sessionId : ''),
  (sid) => {
    void loadNodeSessionState(sid || '')
  },
  { immediate: true },
)

/** 节点会话的设置被抽屉改过：重拉一次状态快照。 */
function reloadNodeSessionState() {
  if (nodeViewActive.value && workflowNode.value?.sessionId) {
    void loadNodeSessionState(workflowNode.value.sessionId)
  }
}

const nodeHistoryHasMore = computed(() => {
  if (nodeHistoryNoMore.value) return false
  if (nodeHistoryOldestId.value === null) return false
  return nodeHistory.value.length < nodeHistoryTotal.value
})

/** 节点会话自己拉一次首页历史（节点视图打开 / 切执行 / 运行状态变化时）。 */
async function loadNodeHistory() {
  const node = workflowNode.value
  const sessionId = node?.sessionId
  if (!sessionId) {
    nodeHistory.value = []
    nodeHistoryTotal.value = 0
    nodeHistoryOldestId.value = null
    nodeHistoryNoMore.value = false
    return
  }
  const seq = ++nodeHistorySeq
  const limit = store.state.chatInitialMessages
  try {
    const resp = await fetch(`/api/ai/chat?session_id=${encodeURIComponent(sessionId)}&limit=${limit}&view=summary`)
    if (seq !== nodeHistorySeq) return
    if (!resp.ok) {
      appLog.w(TAG, 'load node history failed', resp.status)
      return
    }
    const data = await resp.json()
    if (seq !== nodeHistorySeq) return
    const rawMsgs = data.messages || []
    const parsed = parseMessages(rawMsgs, (content, opts) => render.parseAssistantContent(content, opts), !!data.running)
    nodeHistory.value = parsed
    nodeHistoryTotal.value = typeof data.total === 'number' ? data.total : parsed.length
    nodeHistoryOldestId.value = oldestDbMessageId(parsed)
    nodeHistoryNoMore.value = false
    if (nodeHistoryTotal.value <= parsed.length) nodeHistoryNoMore.value = true
  } catch (err) {
    appLog.w(TAG, 'load node history failed', err)
  }
}

/** 节点视图向上滚动：拉这条节点会话更早的一页。 */
async function loadMoreNodeHistory() {
  const sessionId = workflowNode.value?.sessionId
  if (!sessionId || nodeHistoryLoadingMore.value || !nodeHistoryHasMore.value) return
  const beforeId = nodeHistoryOldestId.value
  if (beforeId === null) return
  nodeHistoryLoadingMore.value = true
  const seq = nodeHistorySeq
  try {
    const pageSize = store.state.chatPageSize
    const resp = await fetch(`/api/ai/chat?session_id=${encodeURIComponent(sessionId)}&limit=${pageSize}&before_id=${beforeId}&view=summary`)
    if (!resp.ok) return
    const data = await resp.json()
    if (seq !== nodeHistorySeq) return
    const older = parseMessages(data.messages || [], (content, opts) => render.parseAssistantContent(content, opts), !!data.running)
    if (older.length > 0) {
      const seen = new Set(nodeHistory.value.map((m) => String(m.id)))
      const fresh = older.filter((m) => !seen.has(String(m.id)))
      nodeHistory.value = [...fresh, ...nodeHistory.value]
      const oldest = oldestDbMessageId(older)
      if (oldest !== null) nodeHistoryOldestId.value = oldest
      if (typeof data.total === 'number') nodeHistoryTotal.value = data.total
    } else {
      nodeHistoryNoMore.value = true
      if (typeof data.total === 'number') nodeHistoryTotal.value = data.total
    }
  } catch (err) {
    appLog.w(TAG, 'load more node history failed', err)
  } finally {
    nodeHistoryLoadingMore.value = false
  }
}

/** 节点视图只显示**那一次执行**的对话；整条运行视图显示全部消息。 */
const visibleMessages = computed(() => {
  if (!nodeViewActive.value) return renderedMessages.value
  const live = filterMessagesForNode(renderedMessages.value, workflowNode.value)
  return mergeNodeMessages(nodeHistory.value, live)
})

/**
 * 节点视图的「总数」：这条节点会话自己的历史总数，加上只在运行聚合里出现、
 * 不在节点历史里的那几条（实时气泡）——这样「还有 N 条更早消息」
 * 只数这条节点会话，不会把整条运行的消息都算进来。
 */
const nodeViewTotalMessages = computed(() => {
  const extra = Math.max(0, visibleMessages.value.length - nodeHistory.value.length)
  return nodeHistoryTotal.value + extra
})

// 节点视图打开 / 换执行时，按该节点会话拉一次它自己的历史。
watch(
  () => workflowNode.value?.sessionId,
  (sid) => {
    if (!sid) {
      nodeHistorySeq++
      nodeHistory.value = []
      nodeHistoryTotal.value = 0
      nodeHistoryOldestId.value = null
      nodeHistoryNoMore.value = false
      return
    }
    void loadNodeHistory()
  },
)

/**
 * 运行停在提问上的那次执行（可能属于别的节点：比如打回后重做的上游步骤）。
 * 没在等回答时为空。
 */
const workflowWaitingRow = computed(() => {
  const run = workflowRun.value
  // 停着（paused）或还在跑但有节点停住等你处理（部分暂停）都算在等你。
  // cancelled 不算（已取消不再催你，isWaitingNode 也一律 false）。
  if (!run || !(run.status === 'paused' || run.status === 'running')) return null
  // 以账本 nodeStatuses 为准（waitingNodes 内部按 isWaitingNode 判，同一步只取最新一次）。
  return waitingNodes(run)
    .sort((a, b) => b.iteration - a.iteration || b.execSeq - a.execSeq)[0] ?? null
})

/**
 * 输入框里的文字是不是在回答这次等待：节点视图正看着**同一次**执行，或者
 * 没在看任何节点（整条运行视图）。看别的节点/别的执行时，输入框是在追问
 * 当前那一步，不能抢去当提问的答案。
 */
const viewingWorkflowWaitingNode = computed(() => {
  const row = workflowWaitingRow.value
  if (!row) return false
  const node = workflowNode.value
  return !node || (node.nodeId === row.nodeId && (!node.execId || node.execId === row.id))
})

const workflowInputPlaceholder = computed(() => {
  if (viewingWorkflowWaitingNode.value) return t('workflow.run.clarifyPlaceholder')
  return t('workflow.run.chatPlaceholder')
})

/** 把某节点的一次执行变成节点视图的目标（execId 空 = 取它最近一次执行）。 */
function selectWorkflowExecution(nodeId, name, execId) {
  const execs = nodeExecutions(workflowRun.value, nodeId)
  // execId 找不到时退回该节点最近一次执行：列表子行点进来的那次执行可能已经
  // 被重跑替换（详情还没跟上），静默什么都不发生比落到最近一次更糟。
  const pick = (execId && execs.find((e) => e.execId === execId)) || execs[execs.length - 1]
  if (!pick || !pick.sessionId) return false
  workflowNode.value = {
    nodeId,
    name: name || nodeId,
    execId: pick.execId,
    sessionId: pick.sessionId,
  }
  return true
}

function openWorkflowNode(payload) {
  if (!selectWorkflowExecution(payload.nodeId, payload.name, payload.execId || '')) return false
  resetNodeFollow()
  // 用当前已知的运行详情给跟随状态起个头：点进来时它正在跑，之后那次刷新
  // 里变成成功才算「刚交接走」（点进来已经是成功的是回看历史，不跟随）。
  lastViewedExecStatus = viewedExecOfRun(workflowRun.value, workflowNode.value)?.status ?? ''
  void nextTick(() => scrollBottom(true))
  return true
}

// ── 节点视图自动跟随：这一步交接到下一步之后，自动跳到下一步的节点界面 ──
//
// 状态机在 nodeChat.ts 的 advanceNodeFollow（纯函数、有单测）：正在看的这次
// 执行从「运行中 / 等你回答」变成「成功」、且它的出边目标已经有了新的执行
// 记录，就跳到那一步；下一步连着跑完几步就一路跟到底。用户自己点了别的节点
// / 返回全景时清掉跟随状态，手动回看历史节点不会被拽走。
//
// followCompletedExecId 是「刚交接走、还在等下一步开跑」的那次执行 id。
let followCompletedExecId = ''
let lastViewedExecStatus = ''

function resetNodeFollow() {
  followCompletedExecId = ''
  lastViewedExecStatus = ''
}

function applyNodeFollow(run) {
  const node = workflowNode.value
  if (!run || !node) {
    resetNodeFollow()
    return
  }
  const res = advanceNodeFollow(run, node, {
    armedExecId: followCompletedExecId,
    lastStatus: lastViewedExecStatus,
  })
  followCompletedExecId = res.state.armedExecId
  lastViewedExecStatus = res.state.lastStatus
  if (!res.next) return
  workflowNode.value = res.next
  // 自动跳转的反馈：一句 toast 说明「内容为什么换了」+ 消息区从右滑入。
  toast.show(t('workflow.run.stageFollowed', { node: res.next.name }), { type: 'info', icon: 'shuffle' })
  void nextTick(() => {
    scrollBottom(true)
    playNodeFollowSlideIn(messageListRef.value?.getMessagesEl?.())
  })
}

watch(workflowRun, applyNodeFollow)

/**
 * 会话列表里的工作流行点了一个「正在执行的节点」子行：切到那条运行会话并
 * 直接打开该节点那一次执行的会话页（跟结构视图的「进入会话」同一条路）。
 *
 * 切会话后运行详情是异步拉回来的，所以这里先把请求挂起来，等 workflowRun
 * 落到对应那条运行上再执行（见下面的 watch）。
 */
const pendingOpenWorkflowNode = ref(null)
// 挂着的请求最多等这么久：切会话失败 / 详情一直没到就作废，免得用户之后
// 手动点进那条运行会话时被自动打开节点视图。
const PENDING_OPEN_NODE_TTL_MS = 10000
let pendingOpenWorkflowNodeTimer = null

function clearPendingOpenWorkflowNode() {
  pendingOpenWorkflowNode.value = null
  if (pendingOpenWorkflowNodeTimer) {
    clearTimeout(pendingOpenWorkflowNodeTimer)
    pendingOpenWorkflowNodeTimer = null
  }
}

function tryConsumePendingWorkflowNode() {
  const req = pendingOpenWorkflowNode.value
  if (!req) return
  const run = workflowRun.value
  if (!run || run.sessionId !== req.sessionId) return
  // 节点会话 id 还没写回来（节点刚开跑）时打不开：留着请求，等下一次详情
  // 刷新（watch workflowRun）再试，不静默吞掉。
  if (!openWorkflowNode({ nodeId: req.nodeId, name: req.name, execId: req.execId })) return
  clearPendingOpenWorkflowNode()
}

function handleOpenWorkflowNodeRequest(req) {
  if (!req?.sessionId || !req?.nodeId) return
  clearPendingOpenWorkflowNode()
  pendingOpenWorkflowNode.value = req
  pendingOpenWorkflowNodeTimer = setTimeout(() => {
    pendingOpenWorkflowNodeTimer = null
    pendingOpenWorkflowNode.value = null
  }, PENDING_OPEN_NODE_TTL_MS)
  // 切会话由会话列表的 select 事件（App.handleSessionSelect）负责；这里不再
  // 调一次 switchSession（它会在首屏把 currentSessionId 同步设成目标，重复
  // 调用会并发两次 loadHistory）。当前已经是这条会话就直接尝试打开。
  if (identity.currentSessionId.value === req.sessionId) tryConsumePendingWorkflowNode()
}

watch(
  openWorkflowNodeRequest,
  (req) => {
    if (!req) return
    openWorkflowNodeRequest.value = null
    handleOpenWorkflowNodeRequest(req)
  },
  { immediate: true },
)

// 挂着待打开的节点请求：运行详情一到（且是那条运行的）就打开它。每次详情
// 刷新都重试（节点会话 id 晚到的话下一次就能打开）。
watch(
  workflowRun,
  () => tryConsumePendingWorkflowNode(),
)

// 切到别的会话：挂着的节点请求作废。
watch(
  () => identity.currentSessionId.value,
  (sid) => {
    if (pendingOpenWorkflowNode.value && pendingOpenWorkflowNode.value.sessionId !== sid) {
      clearPendingOpenWorkflowNode()
    }
  },
)

onUnmounted(clearPendingOpenWorkflowNode)

/**
 * 交接卡上的「进入会话」：按会话 id 找到这一步的那次执行，切到它的会话视图。
 * 走的还是运行总览那行「进入会话」的同一条路（openWorkflowNode）。
 */
function openWorkflowNodeSession(sessionId) {
  if (!sessionId) return
  const run = workflowRun.value
  const row = (run?.nodes ?? []).find((n) => n.sessionId === sessionId)
  if (!row) return
  const graphName = (run?.graph?.nodes ?? []).find((gn) => gn.id === row.nodeId)?.name
  openWorkflowNode({ nodeId: row.nodeId, name: row.nodeName || graphName || row.nodeId, execId: row.id })
}

/**
 * 这次运行的只读快照：在会话界面里展示（复用工作流编辑画布的快照模式），
 * 顶掉运行面板与消息列表；返回回到运行总览。运行详情仍是上面那一份。
 */
const workflowSnapshotRunId = ref(null)
const workflowSnapshotWorkflowId = ref('')
const workflowSnapshotOpen = computed(() => isWorkflowSession.value && !!workflowSnapshotRunId.value)

function openWorkflowSnapshot(payload) {
  if (!payload?.runId) return
  workflowSnapshotWorkflowId.value = payload.workflowId || workflowRun.value?.workflowId || ''
  workflowSnapshotRunId.value = payload.runId
  workflowNode.value = null
}

function closeWorkflowSnapshot() {
  workflowSnapshotRunId.value = null
  onWorkflowRunStatusChanged()
}

/** 快照页的节点面板点了某次执行：就在这条运行会话里进那次执行的节点视图。 */
function openWorkflowExecution(payload) {
  if (!payload?.nodeId) return
  // 先试着打开节点视图：那次执行还没有会话 id（找不到）时不静默丢掉快照页。
  if (!openWorkflowNode({ nodeId: payload.nodeId, name: payload.name, execId: payload.execId || '' })) return
  workflowSnapshotRunId.value = null
}

// 快照视图也是下钻页：内滑 / 安卓返回退回运行总览。
usePanelBack('workflow-snapshot', {
  active: () => props.keyboardActive,
  canGoBack: () => workflowSnapshotOpen.value,
  goBack: () => closeWorkflowSnapshot(),
})

function closeWorkflowNode() {
  resetNodeFollow()
  workflowNode.value = null
  void nextTick(() => scrollBottom(true))
}

// 节点会话是全景图的下钻页：内滑 / 安卓返回退回全景。只在聊天栏是当前在用的栏
// 时拦（宽屏左侧也能返回时，谁的栏在前谁先响应），并有节点视图才拦。
usePanelBack('workflow-node', {
  active: () => props.keyboardActive,
  canGoBack: () => isWorkflowSession.value && !!workflowNode.value,
  goBack: () => closeWorkflowNode(),
})

// 切换会话时清掉节点视图与运行缓存。
watch(
  () => identity.currentSessionId.value,
  () => {
    workflowNode.value = null
    workflowSnapshotRunId.value = null
    workflowRun.value = null
  },
)

/**
 * 按会话类型选解析器，不能 `||` 串联：App 对群聊也总是传 resolveGroupSpeaker，
 * 串联时工作流会话永远走群聊那一份——节点会话不在群成员名单里，返回 null，
 * 气泡就退回 sessionSpeaker（运行会话自己，空的）⇒ 节点发言没有名字/头像。
 */
const resolveSpeakerForSession = computed(() =>
  isWorkflowSession.value ? props.resolveWorkflowSpeaker : props.resolveGroupSpeaker,
)
const resolveSpeakerByNameForSession = computed(() =>
  isWorkflowSession.value ? props.resolveWorkflowSpeakerByName : props.resolveGroupSpeakerByName,
)

/**
 * Who is speaking RIGHT NOW — the stop menu's list. The derivation (streaming
 * messages only, host excluded, roster name first) lives in a pure helper so it
 * is unit tested; see utils/chatStopTargets.
 */
const stopTargets = computed(() => collectStopTargets(messages.value, {
  isGroupSession: isGroupSession.value,
  hostMemberId: props.groupHostMemberId,
  roster: props.groupMembers,
  resolveSpeaker: props.resolveGroupSpeaker,
  fallbackName: t('chat.input.stopUnknownMember'),
}))

/** Stop ONE member's speech: the round, the other members and the queue all
 *  continue. `stopped: false` means it had already finished — say nothing rather
 *  than claim a stop that did not happen. */
async function handleStopMember(memberId) {
  const groupId = identity.currentSessionId.value
  if (!groupId || !memberId) return
  const name = stopTargets.value.find((x) => x.id === memberId)?.name || ''
  try {
    if (!(await stopGroupMember(groupId, memberId))) return
    // Optimistic badge: the DB row only carries `stopped` once the backend has
    // finalized that member's message, and a group turn reloads history at the
    // very END of the round — without this the cut-short bubble would look like a
    // normal (half) reply for the rest of the discussion.
    const stopped = messages.value.find((m) => m.role === 'assistant' && m.streaming && String(m.agentId) === memberId)
    if (stopped) stopped.stopped = true
    toast.show(t('chat.input.stoppedMemberToast', { name }), { type: 'info', icon: 'stop' })
  } catch {
    toast.show(t('chat.input.stopMemberFailed'), { type: 'error', icon: 'error' })
  }
}

/** Jump to a member's latest reply from the member panel. The message list owns
 *  the scroll + flash, and pages older history in when the target predates the
 *  loaded window (the same path a session-search hit uses). */
async function handleJumpToMember(messageId) {
  if (messageId === null || messageId === undefined || messageId === '') return
  await messageListRef.value?.jumpToUserMessage?.({ id: messageId })
}

const inputBarRef = ref(null)
const messageListRef = ref(null)
const metadataModal = ref({
  data: {},
  backend: '',
  createdAt: '',
  relatedFile: '',
  messageId: null,
  sessionId: '',
  ftsIndexed: false,
  vecIndexed: false
})
const metadataDrawer = useTabDrawer('chat')
const forkAgentSelectorDrawer = useTabDrawer('chat', { autoRestore: false })
/** Pending fork: the source session/message plus what the picker has to
 *  pre-select. `sourceIsGroup` drives the prefill and the initial tab. */
const forkPending = ref(null) // { sessionId, beforeMessageId, sourceIsGroup }
/** The fork picker's single/group segmented state. Seeded from the SOURCE
 *  shape so a group fork opens on the group tab with the original roster
 *  pre-selected, and a chat fork opens on the single tab. */
const forkCreatingGroup = ref(false)
/** Host agent chosen inline in the fork picker (group tab only). */
const forkHostAgentId = ref('')
/** Pre-selected agent ids for the picker's multi-select buffer. */
const forkMemberAgentIds = ref([])
/** modelValue handed to the picker: an array in group mode (the multi-select
 *  buffer) and the current agent id in single mode. 节点视图里默认高亮的是那条
 *  节点会话的智能体（运行会话自己没有智能体）。 */
const forkModelValue = computed(() => (forkCreatingGroup.value
  ? forkMemberAgentIds.value
  : (nodeViewActive.value ? nodeSessionState.value.agentId : identity.currentAgentId.value)))
/** Message id whose fork button is mid-flight — drives its in-place spinner.
 *  Null when no fork is running. */
const forkingMessageId = ref(null)
/** Conversation-share dialog state. The id is captured on open so the dialog
 *  keeps targeting that session even if the user switches away. */
const sessionShareOpen = ref(false)
const sessionShareId = ref('')
const toast = useToast()

// 任务 / 分享 master switches. A quoted task and a finished conversation stay
// readable history; only the jump / publish entries they gate are refused while
// the feature is off.
const { tasksEnabled, todosEnabled, forgeEnabled } = useFeatureFlags()
// Conversation links only: the per-kind share switches for files/meetings must
// not block sharing a session.
const sessionShareAllowed = useShareKindAllowed('sessions')
const acpSyncing = ref(false)
const acpSession = useAcpSession({ currentAgentId: identity.currentAgentId })

/**
 * Long-action feedback (fork / ACP sync).
 *
 * Both actions POST and only touch the message area once the response lands,
 * which can take many seconds — forking copies the whole history and ACP sync
 * closes the agent process and replays the session. Without feedback the click
 * reads as a no-op. Two channels carry the same fact:
 *   - `BusyBar` at the panel's top edge: always visible, independent of scroll.
 *   - a sticky toast (`duration: 0`) showing the elapsed seconds, so "still
 *     working" is distinguishable from "hung".
 *
 * ONE action at a time, and the claim is explicit (`startBusy` returns false
 * when another action already owns the indicator). The toast is a singleton, so
 * two concurrent tickers would overwrite each other's text and whichever
 * finished first would dismiss the other's toast. Both entry points are also
 * disabled while busy (see `busyKind` / `forkingMessageId`), so the losing
 * claim is a belt-and-braces guard rather than a path the user can reach.
 *
 * `stopBusy` deliberately shows NO completion toast: each caller already has a
 * specific success/failure toast, and emitting a generic one here would double
 * up (and could overwrite the specific message).
 */
const busy = ref(null)
const busyElapsed = ref(0)
let busyTimer = null

const busyLabel = computed(() => (busy.value === 'sync' ? t('chat.busy.syncing') : t('chat.busy.forking')))

function busyToastText() {
  return `${busyLabel.value} ${t('chat.busy.elapsed', { elapsed: busyElapsed.value })}`
}

/** Claim the indicator for `kind`. Returns false if another action holds it. */
function startBusy(kind) {
  if (busy.value !== null) return false
  busy.value = kind
  busyElapsed.value = 0
  toast.show(busyToastText(), { type: 'loading', duration: 0 })
  // 1Hz is enough to show progress without churning the toast DOM; the counter
  // exists to answer "is this still alive", not to be a stopwatch.
  busyTimer = setInterval(() => {
    busyElapsed.value++
    toast.show(busyToastText(), { type: 'loading', duration: 0 })
  }, 1000)
  return true
}

/** Release the indicator. Pass `kind` so a late `finally` from one action can
 *  never clear another action's state (they are serialised, but the guard keeps
 *  that invariant local instead of implied by call-site ordering). */
function stopBusy(kind) {
  if (kind && busy.value !== kind) return
  if (busyTimer) { clearInterval(busyTimer); busyTimer = null }
  busy.value = null
  // Only clear the sticky toast; a result toast from the caller replaces it
  // anyway (show() overwrites), but on failure paths nothing else would.
  if (toast.type.value === 'loading') toast.dismiss()
}

async function handleSyncAcpSession() {
  const sid = composerSessionId.value
  if (!sid) return

  // 同步会重写历史记录，可能与现有消息有出入，需用户确认后才执行。
  const confirmed = await dialog.confirm(t('chat.acpSession.syncConfirm'), {
    title: t('chat.acpSession.syncConfirmTitle'),
    dangerous: true,
  })
  if (!confirmed) return

  acpSyncing.value = true
  const claimed = startBusy('sync')
  // 同步期间禁用输入：避免用户在 LoadSession 回放窗口内发消息，导致回复通知被
  // 改路由进回放缓冲（而非实时流）。
  const prevInputDisabled = inputDisabled.value
  inputDisabled.value = true
  try {
    const res = await acpSession.acpSyncSession(sid)
    if (res) {
      if (nodeViewActive.value) await loadNodeHistory()
      else await session.loadHistory(false, true, true)
      toast.show(t('chat.acpSession.synced', { count: res.added }), {
        type: res.added > 0 ? 'success' : 'info',
        icon: 'sync',
      })
    }
  } finally {
    inputDisabled.value = prevInputDisabled
    acpSyncing.value = false
    if (claimed) stopBusy('sync')
  }
}

const dialog = useDialog()
const notification = useNotification()
const autoSpeech = useAutoSpeech()
const freeDialog = useFreeDialog()
const theme = inject('theme', ref('light'))
// 只读壳的「返回任务」：切到任务页签并打开该任务详情（任务详情页里的执行行
// 会再跳回会话）。switchTab 由 App.vue provide。
const switchTab = inject('switchTab', () => {})
const { openFilePath } = useFilePathAnnotation()
const quoteDetail = useQuoteDetail()
// The message meta bar's 引用问答 button opens the floating quote bar in
// composer mode (see handleQuoteMessage) — the same surface a text selection
// uses, so the destination row and the question input come for free.
const quoteQuestion = useQuoteQuestion()

async function handleFileTagClick(fileEntry) {
    // A quote card routes here through the shared file-tag-click event (the
    // quote branch is taken first so a quote never reaches path resolution).
    if (typeof fileEntry !== 'string' && fileEntry?.kind === 'quote') {
        handleSentQuoteClick(fileEntry)
        return
    }
    // An item card (a todo / task dragged out of a hosted app) has no file
    // behind it: the only thing to open is the app it came from. Routed through
    // the existing open-app chain so the jump records the chat origin and Back
    // returns here, exactly like a task card.
    if (typeof fileEntry !== 'string' && isItemEntry(normalizeFileEntry(fileEntry))) {
        const appId = fileEntry?.appId
        if (appId) emit('open-app', appId)
        return
    }
    // AttachmentTags emits the full FileEntry; history file cards may pass a path string.
    const filePath = typeof fileEntry === 'string' ? fileEntry : fileEntry?.path
    const startLine = typeof fileEntry === 'string' ? undefined : fileEntry?.startLine
    const endLine = typeof fileEntry === 'string' ? undefined : fileEntry?.endLine
    if (filePath) {
        // Attachment paths from backend are absolute; strip projectRoot prefix
        // so openFilePath doesn't treat in-project files as external.
        const relPath = relativizeProjectPath(filePath, store.state.projectRoot)
        // openFilePath decides the destination tab itself (file → view, dir → browse).
        await openFilePath(relPath, startLine, endLine, 'chat')
    }
}

/**
 * Quote a whole chat message (the meta bar's 引用问答 button).
 *
 * The captured text is what the user reads: for an assistant reply that is
 * extractSpeakableText (which skips tool/thinking noise), for a user message its
 * content. It becomes a quote card on the exact same path as a selection quote,
 * clickable into the detail drawer.
 *
 * The payload comes from buildMessageQuote, the same builder the selection path
 * uses, so both entries produce an identical kind of quote (session label, id
 * and message id included). They were built separately before and had drifted:
 * this one carried no session id at all, which made the quote unopenable.
 *
 * The button OPENS the floating quote bar (composer mode) instead of staging the
 * card silently: quoting a message is almost always "I want to ask something
 * about this", so the user gets the question input immediately, plus the
 * destination row — which is the only way to send it to a DIFFERENT
 * conversation (the bar's 发送到 row). Staging straight into the active session
 * (the previous behaviour) forced a session switch to reach any other chat.
 *
 * Composer mode is deliberately opened with a pre-built payload rather than by
 * staging a card: nothing enters the chat draft until the user commits, so
 * dismissing the bar leaves the input untouched.
 */
function handleQuoteMessage(msg, anchorEl) {
    if (!msg) return
    // Shared with ChatMessageItem: strips the host's private notes (bcc) — a
    // quote becomes an attachment that is rendered into every member's injected
    // context, so a note must never ride along. Gated on the group session type:
    // a single chat has no protocol to strip.
    const text = quotableMessageText(msg.role, msg.blocks, msg.content, isGroupSession.value)
    if (!text) return

    const id = msg.id !== undefined && msg.id !== null ? Number(msg.id) : NaN
    const quote = buildMessageQuote(
        text,
        // 聚合视图（工作流）里的消息自带所属会话（节点会话），引用的归属跟着
        // 那条消息走；普通会话仍用当前会话。
        { id: msg.sessionId || composerSessionId.value, title: identity.currentSessionTitle.value },
        // Optimistic/local messages have no DB id; the quote is still valid, it
        // just cannot be addressed later (and the drawer hides the jump action).
        Number.isFinite(id) && id > 0 ? id : undefined,
    )

    // This button means "the WHOLE message", so a live text selection must not
    // be adopted as the quote — openComposer would otherwise prefer it (the
    // select-then-click habit from the selection flow).
    const sel = window.getSelection()
    if (sel) sel.removeAllRanges()

    quoteQuestion.openComposer({
        quote,
        label: quote.filePath
            ? `${t('quoteBar.messageQuote')} · ${quote.filePath}`
            : t('quoteBar.messageQuote'),
        // Show WHAT is being quoted: a chat message has no path/address the
        // label could point at, so the snippet is the only identification.
        previewText: text,
    }, { anchorEl })
}

/** Remove an attached reference entry (from AttachmentTags cards or AttachDrawer
 *  whole-file toggles). Ranged references remove only their own range. */
function handleRemoveAttachedEntry(entry) {
    // Items carry no path: their identity is the whole payload, so the
    // path-keyed removal below would match the first pathless entry instead of
    // the one whose "×" was clicked.
    if (typeof entry !== 'string' && isItemEntry(normalizeFileEntry(entry))) {
        removeAttachedEntry(normalizeFileEntry(entry))
        return
    }
    const path = typeof entry === 'string' ? entry : entry?.path
    if (!path) return
    const startLine = typeof entry === 'string' ? undefined : entry?.startLine
    const endLine = typeof entry === 'string' ? undefined : entry?.endLine
    removeAttachedFileByPath(path, startLine, endLine)
    // A drag-drop / clipboard-paste upload also has a mirror entry in
    // pendingFiles (upload lifecycle) that feeds the send payload. Removing
    // only the attached card left the file in the message and kept the
    // now-empty tags row mounted. Whole-file removals clear that mirror too;
    // a ranged removal of a project file has no pending mirror to clear.
    if (startLine === undefined) removePendingByPath(path)
}

/**
 * Open the quote detail drawer for a staged (un-sent) quote card.
 *
 * The drawer shows the quoted content plus the annotation (editable), and a
 * jump-to-source button for file/forge quotes. It replaces the old behaviour of
 * navigating straight to the file, which gave no way to read or edit the note.
 */
function handleQuoteClick(q) {
    if (!q) return
    quoteDetail.openQuoteDetail(fromStagedQuote(q), { mode: 'staged' })
}

/**
 * Open the quote detail drawer for a quote that was already sent.
 *
 * The annotation is persisted on the message, so saving goes through the PATCH
 * endpoint (saveQuoteNote).
 */
function handleSentQuoteClick(entry) {
    if (!entry) return
    quoteDetail.openQuoteDetail(fromFileEntry(entry), { mode: 'sent' })
}

/**
 * Add a group member card (@ card). Payload comes from the input's @ menu: the
 * member row id (the tag target), the display name and the agent identity plus
 * the resolved member avatar for the card. The card lives in useChatContext so
 * it survives a session switch.
 */
function handleAddMention(payload) {
    if (!payload?.memberId) return
    addStagedMention({
        memberId: payload.memberId,
        name: payload.name || '',
        agentId: payload.agentId || undefined,
        // Preserve the empty string (not `|| undefined`): a re-pick whose avatar
        // resolves to '' must CLEAR a previously staged avatar, and mintMention
        // only overwrites on a defined value.
        memberAvatar: payload.memberAvatar ?? '',
        backend: payload.backend || undefined,
    })
}

/**
 * Open the private-note (密送) editor for a member card.
 *
 * A member card's annotation is a PRIVATE note to that member — the same
 * "attach a note" interaction as the quote card, but the note travels as a
 * `private` mention tag on send (only the target may see it). Uses the shared
 * prompt dialog so there is no second bespoke editor to maintain.
 */
async function handleMentionClick(mention) {
    if (!mention) return
    const note = await dialog.prompt(
        t('group.mentionCard.notePrompt', { name: mention.name }),
        { value: mention.note || '', placeholder: t('group.mentionCard.notePlaceholder'), title: t('group.mentionCard.noteTitle') },
    )
    // null = cancelled; keep the existing note.
    if (note === null) return
    updateStagedMentionNote(mention.id, note)
}

/** True while the annotation save request is in flight (disables the button). */
const quoteNoteSaving = ref(false)

/**
 * Persist an edited annotation.
 *
 * Staged quotes are edited locally — they have not been sent, so there is
 * nothing in the DB yet.
 *
 * The sent branch below is currently DORMANT: the drawer only offers editing
 * for a staged quote (a sent quote's annotation is part of the conversation
 * record and is shown read-only), so `save` is never emitted with mode 'sent'.
 * It is kept, together with the PATCH endpoint it calls, so that re-enabling
 * post-send editing later does not require rebuilding either side.
 */
async function saveQuoteNote(note) {
    const q = quoteDetail.quote.value
    if (!q) return

    if (quoteDetail.mode.value === 'staged') {
        updateStagedQuoteNote(q.id, note)
        quoteDetail.close()
        return
    }

    if (!q.messageId || !q.id) return
    quoteNoteSaving.value = true
    try {
        await apiPatch('/api/ai/chat/quote', {
            sessionId: identity.currentSessionId.value,
            messageId: q.messageId,
            quoteId: q.id,
            note,
        })
        // Keep the open drawer in sync so `dirty` resets and a second edit
        // starts from the saved value.
        quoteDetail.quote.value = { ...q, note }
        // Reflect the change in the rendered message without a full reload.
        const msg = messages.value.find(m => String(m.id) === String(q.messageId))
        if (msg && Array.isArray(msg.files)) {
            const entry = msg.files.find(f => f?.kind === 'quote' && f.id === q.id)
            if (entry) entry.note = note
        }
    } catch (err) {
        appLog.w(TAG, 'save quote note failed', err)
        toast.show(t('quoteBar.sendFailed', { error: err?.message || String(err) }), { type: 'warning' })
    } finally {
        quoteNoteSaving.value = false
    }
}

/**
 * Jump from the drawer to the quote's source.
 *
 * The DECISION lives in `utils/quoteJump.ts` — a registry of one jumper per
 * locator, ordered most-specific-first. This component only supplies the
 * navigation primitives (open a file, open a URL, switch session, fire a
 * cross-panel event), because those are the things it actually owns.
 *
 * It used to be a seven-branch `if` chain HERE, kept aligned with the drawer's
 * `canJumpToSource` by a test that compared the two files as text. One registry
 * now answers both "is there somewhere to go" and "where", so a button that
 * appears and does nothing is no longer expressible.
 *
 * The primitives reuse EXISTING navigation channels rather than inventing new
 * ones: `navigate-to-commit` and `clawbench-open-task` are already handled by
 * App.vue, and the session jump goes through the same session-open event the
 * notification taps use.
 */
async function jumpToQuoteSource(q) {
    if (!q) return
    await jumpToQuoteSourceImpl(q, {
        openFile: async (path, startLine, endLine) => {
            const relPath = relativizeProjectPath(path, store.state.projectRoot)
            await openFilePath(relPath, startLine, endLine, 'chat')
        },
        openUrl: (url) => openExternalUrl(url),
        forgeEnabled: () => forgeEnabled.value,
        tasksEnabled: () => tasksEnabled.value,
        todosEnabled: () => todosEnabled.value,
        notifyDisabled: () => notifyFeatureDisabled(),
        openSession: (sessionId, messageId) => {
            // Parked in module state because the session may still have to load,
            // and may belong to another project.
            if (messageId) setPendingMessageNavigation(sessionId, messageId)
            window.dispatchEvent(new CustomEvent('clawbench-open-session', {
                detail: { sessionId },
            }))
        },
        dispatch: (event, detail) => {
            window.dispatchEvent(new CustomEvent(event, { detail }))
        },
    })
}

const { planEntries, planCollapsed, planHasUpdate, togglePlanCollapse } = usePlanProgress()

// The configured user nickname (user.nickname, default "User"). Server-side and
// global, so it is read from the shared serverConfig singleton rather than
// threaded through props. Falls back to the built-in reserved name before config
// loads so @-chips never render blank.
const userNickname = computed(() => {
  const user = serverConfig.value?.user
  const v = user && typeof user === 'object' ? user.nickname : undefined
  return typeof v === 'string' && v !== '' ? v : GROUP_USER_TARGET_NAME
})

// resolveMentionTarget maps a mention target to a display name for the inline
// chip. A target is either a member ROW id (a user's @ carries the id) or a
// display name (an agent writes the name): try the speaker resolver first, then
// the by-name resolver, and fall back to the raw target. The reserved human
// target renders as the configured nickname.
//
// mentionScope changes when the roster OR the nickname changes: the chip HTML is
// baked into the rendered-block cache, whose key does NOT include either, so a
// chip rendered before the roster loaded would otherwise keep showing "@<uuid>"
// and a chip rendered before a rename would keep the old name.
const mentionScope = computed(() =>
  (props.groupMembers || []).map(m => `${m.id}:${m.name}`).join(',') + '|' + userNickname.value,
)
const render = useChatRender({
  messages,
  theme,
  currentSessionId: identity.currentSessionId,
  mentionScope,
  resolveMentionTarget: (target) =>
    resolveMentionDisplayName(
      target,
      props.resolveGroupSpeaker,
      props.resolveGroupSpeakerByName,
      userNickname.value,
      userNickname.value,
    ),
})

/** Look up the tool_use block from the live messages array by msgId + blockIdx */
function findToolBlock({ msgId, blockIdx }) {
  const msg = messages.value.find(m => String(m.id) === msgId)
  if (!msg || !msg.blocks) return null
  const block = msg.blocks[blockIdx]
  return (block && block.type === 'tool_use') ? block : null
}

const {
  drawer: toolDetailDrawer,
  isOpen: toolDetailIsOpen,
  toolDetailData,
  toolDetailOverlay,
  activeToolOverlay,
  handleShowToolDetail,
  handleOverlayRetryClick,
  fetchToolCallDetail,
  handleFileOpenInOverlay,
  closeOverlay: closeToolDetailOverlay,
} = useToolDetailDrawer({
  chatRender: render,
  tabId: 'chat',
  onFileOpen: async (path, lineStart, lineEnd, lineRanges) => {
    // openFilePath decides the destination tab itself (file → view, dir → browse).
    await openFilePath(path, lineStart, lineEnd, 'chat', lineRanges)
  },
  findLiveBlock: (ids) => findToolBlock(ids),
  // Ask cards are keyed per (session, card) so an answer typed in the drawer and
  // one typed in the list are the SAME answer. Without this the drawer falls back
  // to the 'no-session' key and the two views would keep divergent copies.
  sessionId: () => identity.currentSessionId.value,
})

// Thinking overlay removed — thinking blocks now expand/collapse inline
// Debounce map for onToolUpdate fetches — max one fetch per 3s per tool
const toolUpdateFetchDebounce = new Map()

const session = useChatSession({
  currentSessionId: identity.currentSessionId,
  messages,
  dispatch: messageStore.dispatch,
  loading,
  inputDisabled,
  blockTasks: render.blockTasks,
  expandedTools: render.expandedTools,
  onParseAssistantContent: (content, opts) => render.parseAssistantContent(content, opts),
  onExtractScheduledTasks: (msgs) => render.extractScheduledTasks(msgs),
  onRenderUpdate: (forceFull) => render.updateRenderedContents(forceFull),
  onScrollBottom: (force) => scrollBottom(force),
  onDisconnectStream: () => stream.disconnectStream(),
  onOpen: () => emit('open'),
  onStreamDone: playNotificationSound,
  onEnsureStreamingPlaceholder: () => stream.ensureStreamingPlaceholder({ reuseExistingStreaming: true }),
  onResubscribeStream: (sid) => stream.resubscribe(sid),
  // A rebuild of the current session (resume return, refresh button) keeps the
  // session id, so the list's own save — which only runs on a session change —
  // would miss it. Hand it the reading position while the old list is still
  // mounted; it saves it and arms the restore for the refetched history.
  onBeforeRebuild: () => messageListRef.value?.savePositionNow(),
})

// Snapshot hydration from a project switch: the previous project's chat was
// cached; show it immediately and let the mount loadHistory refresh it without
// an overlay. Only used when the cached session matches the restored identity.
let hydratedFromSnapshot = false
{
  const snap = takeChatHydration()
  if (snap && snap.sessionId && snap.sessionId === identity.currentSessionId.value) {
    messages.value = snap.messages
    session.hasMore.value = snap.hasMore
    session.oldestLoadedId.value = snap.oldestLoadedId
    hydratedFromSnapshot = true
  }
}

// onTurnBoundary: a producer turn just ended for the current session, which
// means that turn's reply just finalized and stamped its completed_at. For a
// normal session the unread query compares COALESCE(completed_at, created_at) >
// last_read_at, so the reply now counts as unread until the session is
// re-anchored. Two sources:
//   - queue_drain: a queued message started its own turn (the PREVIOUS turn's
//     reply finalized);
//   - stream_finalize: one GROUP member turn finalized. A group's badge is NOT
//     derived from member messages (it is the single "waiting on you" flag set
//     when the whole turn ends), so this does not affect the badge — it still
//     fires so the read watermark keeps up with the reply the user is watching,
//     which the group's own completion path then relies on.
//
// The backend cannot fix this itself: a queued message may come from another
// device or an IM push, so "a turn boundary happened" is not evidence that
// anyone is looking. Only the client knows, so the gate lives here — same
// condition as the completion path (foreground, current session).
function handleTurnBoundary(sessionId) {
  if (!sessionId) return
  if (sessionId !== identity.currentSessionId.value) return
  // Idempotent: UpdateLastRead anchors to MAX(now, newest completed_at), so
  // this can never pull the watermark backwards. The foreground + visibility
  // gate lives in sessionReadGate (shared with the completion, resume, landing
  // and reconnect paths) — see its header for why it is stated once.
  session.markVisibleSessionRead(sessionId).catch(() => {})
}

// onMemberFinalize: fires per producer turn (group chats: one member) when the
// backend emits its `stream_finalize`. Auto-speech is triggered HERE for group
// runs — the terminal `done` fires only once after every member has spoken, so
// speaking there would read just the last speaker. Each speaker's reply is
// enqueued (useAutoSpeech plays them in order) and tagged with the speaker's
// name so the backend can prefix the audio with "<name>说：".
function handleMemberFinalize(messageId) {
  if (!isGroupSession.value) return
  if (!messageId) return
  const key = String(messageId)
  const msg = messages.value.find(m => String(m.id) === key)
  // 用户手动点了「输出完毕后朗读」：这位成员刚说完，现在整篇读出去。
  if (pendingAfterIds.value.has(key)) {
    const next = new Set(pendingAfterIds.value)
    next.delete(key)
    pendingAfterIds.value = next
    if (msg && msg.role === 'assistant') {
      const fullText = stripGroupProtocolTags(extractSpeakableText(msg.blocks || []))
      if (fullText) {
        spokenReplyIds.add(key)
        const speaker = typeof props.resolveGroupSpeaker === 'function'
          ? props.resolveGroupSpeaker(msg.agentId)
          : null
        // 用 speakQueued：自动朗读可能关着（手动点的不该被挡）；带发言人名让服务端
        // 给音频加「xxx说：」前缀，与自动朗读同一口径。
        autoSpeech.speakQueued(msg.id, fullText, speaker?.name || '')
      }
    }
    return
  }
  if (!autoSpeech.enabled.value) return
  // 「输出过程中朗读」已经边输出边读过这位成员了，别再整篇读一遍。
  if (streamSpokenIds.has(key)) return
  if (!msg || msg.role !== 'assistant') return
  const raw = extractSpeakableText(msg.blocks || [])
  const fullText = stripGroupProtocolTags(raw)
  if (!fullText) return
  const speaker = typeof props.resolveGroupSpeaker === 'function'
    ? props.resolveGroupSpeaker(msg.agentId)
    : null
  autoSpeech.speakMessage(msg.id, fullText, speaker?.name || '')
}

// ── 输出过程中朗读（新模式） ─────────────────────────────
//
// 老模式（输出完毕后朗读）读的是整篇回复的 AI 摘要，所以只能等 `done`；新模式
// 不做摘要，只要把读不出来的东西（代码块、表格、公式）跳掉就能念，因此可以在
// 回复还在流式输出时就按句切段读出去。两种模式由设置里的「朗读时机」选择
// （localConfig.speechMode）。
//
// 两个入口都受「朗读时机」约束：
//   1. 自动朗读开着时，边输出边自动开始；
//   2. 自动朗读关着时，用户在回复还没写完时点朗读按钮 —— 「输出过程中朗读」
//      立刻开始按句读，「输出完毕后朗读」记下这条回复、等这轮结束再读。
//
// 分工：`useChatStream` 把每个文本增量交到 `handleStreamContent`，这里用
// `StreamSpeechSegmenter` 攒成段，每段作为一次独立的朗读请求发给 TTS —— 带
// `skipSummary`，不带 messageId（带的话服务端会用数据库里的整篇最终结论覆盖掉
// 这一小段，而且这轮还没落库）。
//
// 段共用同一个消息 id：消息气泡上的朗读按钮因此能反映「这条回复正在被念」，
// 点它一下仍然能停。段按 FIFO 排队，不会互相抢占。

/** 流式朗读的分段器，按消息 id 各一个（群聊里多位成员可能同时输出）。 */
const streamSpeech = new Map()
/** 已因新模式读过话的消息 id，避免 `done` / `stream_finalize` 时再整篇读一遍。 */
const streamSpokenIds = new Set()
/** 自动朗读关着、用户手动点朗读按钮开始流式朗读的消息 id。 */
const manualStreamIds = new Set()
/** 「输出完毕后朗读」下用户已点朗读、等这轮结束再读的消息 id（响应式：按钮要显示待读图标）。 */
const pendingAfterIds = ref(new Set())

/** 当前是否走「输出过程中朗读」。 */
function isStreamingSpeechMode() {
  return localConfig.speechMode === 'during'
}

/**
 * 一个文本增量到达。
 *
 * 自动朗读开着，或用户手动点了这条回复的朗读按钮（自动朗读关着也能点），且选了
 * 「输出过程中朗读」时才干活；每段立刻入队，所以听众听到的延迟大约是「一句话
 * 写完」的时间，而不是整篇写完。
 */
function handleStreamContent(delta, messageId) {
  if (!delta) return
  if (!isStreamingSpeechMode()) return
  const id = messageId != null ? String(messageId) : ''
  if (!id) return
  if (!autoSpeech.enabled.value && !manualStreamIds.has(id)) return
  let seg = streamSpeech.get(id)
  if (!seg) {
    seg = new StreamSpeechSegmenter()
    streamSpeech.set(id, seg)
  }
  // 这条回复已交给新模式处理：即使它整篇都是代码（一段都没念），`done` 时也不
  // 该回落到老模式把整篇重读一遍 —— 那会把用户明确选择跳过的内容念出来。
  streamSpokenIds.add(id)
  // 边输出边读的状态从现在起就成立（按钮据此保持高亮）：即使这一段还在攒句子、
  // 一个字都没送出去，用户点了朗读就该看到它是「在读」而不是「没点过」。
  autoSpeech.markStreamingRead(id)
  for (const part of seg.feed(delta)) speakStreamSegment(id, part)
}

/** 把一个切好的段落交给朗读（不摘要）。 */
function speakStreamSegment(id, seg) {
  // 用户已经对这条回复按了停止（流式输出还在继续）：不再出声，也不要再排队。
  if (autoSpeech.isStreamSpeechMuted(id)) return
  const text = cleanStreamSegment(seg)
  if (!text) return
  // 群聊：与整篇朗读同一口径，带上发言人名让服务端给音频加「xxx说：」前缀。
  // 用 speakQueued 而不是 speakMessage：手动点朗读时自动朗读可能关着，不能被挡。
  autoSpeech.speakQueued(id, text, resolveSpeakerName(id), true)
}

/** 消息 id → 发言人显示名（单聊返回空串，服务端不加前缀）。 */
function resolveSpeakerName(id) {
  if (!isGroupSession.value) return ''
  const msg = messages.value.find(m => String(m.id) === id)
  if (!msg || typeof props.resolveGroupSpeaker !== 'function') return ''
  return props.resolveGroupSpeaker(msg.agentId)?.name || ''
}

/**
 * 段落出队前的最后一道清理：群聊的协议标签 / 无人值守结束标记。
 *
 * 与整篇朗读同一口径（见 ChatMessageItem 的 speakableText）：群聊里私聊标签
 * 绝不能念出来，单聊只剥掉那个无正文的结束标记。代码块、表格、公式在分段器里
 * 已经挡掉，这里不重复做。
 */
function cleanStreamSegment(seg) {
  const stripped = isGroupSession.value ? stripGroupProtocolTags(seg) : stripGoalSatisfiedTag(seg)
  return stripped.trim()
}

/**
 * 这一轮结束了：把每个分段器里还没读出去的尾巴交出去，然后收摊。
 *
 * 尾巴通常是一句话的后半截（没等到句末标点）；不 flush 它就永远不会被念。
 */
function finishStreamSpeech() {
  for (const [id, seg] of streamSpeech) {
    for (const tail of seg.flush()) speakStreamSegment(id, tail)
  }
  streamSpeech.clear()
  // 这一轮写完了：「边输出边读」到此结束（尾巴已交出去，接下来是普通的播放状态）。
  autoSpeech.clearStreamingRead()
}

/** 回复被重置（重试）：丢掉已攒的半段，别把两次尝试接起来念。 */
function resetStreamSpeech() {
  streamSpeech.clear()
  // 「边输出边读」的高亮跟着分段器一起作废：没有分段器了，也就没有在读。
  autoSpeech.clearStreamingRead()
}

/** 这条回复是否已排上「输出完毕后朗读」（按钮据此显示待读图标）。 */
function isSpeechPending(id) {
  return id != null && pendingAfterIds.value.has(String(id))
}

/**
 * 用户回复还没写完时点了朗读按钮 —— 按「朗读时机」决定怎么读。
 *
 * 「输出过程中朗读」：立刻从已经输出的部分开始按句读（之后的新文字由
 * `handleStreamContent` 接着送）。再点一下取消并静音。
 * 「输出完毕后朗读」：记下这条回复，等这轮结束再整篇读（再点一下取消）。
 */
function toggleStreamingSpeech(id) {
  const key = String(id)
  if (isStreamingSpeechMode()) {
    if (manualStreamIds.has(key)) {
      manualStreamIds.delete(key)
      autoSpeech.muteStreamSpeech(key)
      autoSpeech.stopAudio()
      return
    }
    // 重新开始：之前可能被用户按停过，先解除静音。
    autoSpeech.clearStreamSpeechMute(key)
    manualStreamIds.add(key)
    streamSpokenIds.add(key)
    // 点了朗读就开始「边输出边读」：按钮保持高亮，直到这轮结束或用户按停。
    autoSpeech.markStreamingRead(key)
    const seg = new StreamSpeechSegmenter()
    streamSpeech.set(key, seg)
    // 已经把输出的部分喂进去：点击那一刻之前的文字也要念。
    const msg = messages.value.find(m => String(m.id) === key)
    const existing = msg ? extractSpeakableText(msg.blocks || []) : ''
    for (const part of seg.feed(cleanStreamSegment(existing))) speakStreamSegment(key, part)
    return
  }
  // 「输出完毕后朗读」：待读集合增删。
  const next = new Set(pendingAfterIds.value)
  if (next.has(key)) {
    next.delete(key)
    toast.show(t('chat.speech.afterCancelled'), { type: 'info', icon: 'mute' })
  } else {
    next.add(key)
    // 记进 streamSpokenIds：自动朗读开着时，`done`/成员收尾的自动朗读不要再读一遍。
    streamSpokenIds.add(key)
    // 按钮只有一个闹钟图标，光看图形猜不出「点了会等这轮写完再读」——
    // 点下去时把这句话明说出来，用户才知道刚才那一下算不算生效。
    toast.show(t('chat.speech.afterPending'), { type: 'info', icon: 'pending' })
  }
  pendingAfterIds.value = next
}

/**
 * 这一轮结束时，把「输出完毕后朗读」里待读的回复读出去（单聊）。
 *
 * 群聊里每位成员在 `stream_finalize` 时各自收尾（见 handleMemberFinalize），
 * 这里只处理单聊，避免同一回复读两遍。
 *
 * 返回是否读了，让调用方跳过「自动朗读」那条分支。
 */
function speakPendingAfter() {
  if (isGroupSession.value) return false
  if (pendingAfterIds.value.size === 0) return false
  const ids = [...pendingAfterIds.value]
  pendingAfterIds.value = new Set()
  let spoke = false
  for (const id of ids) {
    const msg = messages.value.find(m => String(m.id) === id)
    if (!msg || msg.role !== 'assistant') continue
    const text = stripGoalSatisfiedTag(extractSpeakableText(msg.blocks || []))
    if (!text.trim()) continue
    spokenReplyIds.add(id)
    autoSpeech.speakText(id, text)
    spoke = true
  }
  return spoke
}

// ── Reading the reply out loud ─────────────────────────
// Auto-speech is triggered from the terminal `done` event, which is the only
// place that knows a turn just finished. That event is not guaranteed to reach
// us: a WS reconnect mid-turn (a mobile-network hiccup is enough — screen on,
// app in the foreground) leaves the hub with no subscriber, so it drops the
// frame and the turn ends through the session-state update / history reload
// instead. Continuous conversation therefore re-asks once its turn has settled
// with nothing playing (see `onSpeakPendingReply` in useFreeDialog) — this set
// is what makes that safe: a reply that was already handed to TTS is never read
// twice.
const spokenReplyIds = new Set()

/**
 * Hands the newest unspoken assistant reply to auto-speech.
 *
 * Returns whether playback was started, so the caller can fall back to
 * "nothing to say" handling (screen lock, reopening the microphone).
 */
function speakReplyIfPending() {
  if (!autoSpeech.enabled.value) return false
  // Group runs read each member's reply at stream_finalize; the terminal `done`
  // carries only the last member, so speaking here would duplicate or replace it.
  if (isGroupSession.value) return false
  const pending = pickUnspokenReply(messages.value, spokenReplyIds)
  if (!pending) return false
  // 新模式已经边输出边读过这条回复了：`done` 时再按老模式读一遍整篇就是重读。
  if (streamSpokenIds.has(pending.id)) {
    spokenReplyIds.add(pending.id)
    return false
  }
  spokenReplyIds.add(pending.id)
  autoSpeech.speakMessage(pending.id, pending.text)
  return true
}

// ── Free-dialog mode (UI name: 语音对话) ────────────────
// The loop itself lives in useFreeDialog (a module singleton); this is the
// panel-side wiring: what to send, when a turn has finished, and when the user
// switched sessions out from under it.

function toggleFreeDialog() {
  if (freeDialog.phase.value !== 'idle') {
    freeDialog.stop()
    return
  }
  // The lock covers EVERY send path, not just the composer. Free dialog starts
  // a microphone session that POSTs on its own, so opening it here would let a
  // spoken sentence deliver a turn for an agent whose model is still unknown.
  if (effectiveInputDisabled.value) return
  if (!composerSessionId.value) return
  void freeDialog.start({
    sessionId: composerSessionId.value,
    // A turn that is already running changes what the microphone is for: the
    // user is waiting for this answer, so speaking should cut in rather than
    // queue a second message behind it.
    busy: nodeViewActive.value ? nodeSessionRunning.value : loading.value,
    onInterrupt: () => { handleComposerCancel() },
    onSend: (text) => {
      // A send that never reached the server leaves `loading` untouched, so the
      // watcher below would never fire and the loop would sit in 'thinking'
      // forever with the microphone closed. Release it explicitly.
      void sendVoiceMessage(text).then((ok) => {
        if (!ok) freeDialog.setThinking(false)
      })
    },
    // A reply whose `done` never arrived (WS reconnect mid-turn, lost
    // subscription) is still in the history; without this the loop would go
    // back to listening and the user would never hear the answer.
    onSpeakPendingReply: speakReplyIfPending,
    // The turn-end edge is not guaranteed (`loading` can be cleared by a
    // mid-turn history sync and set false again by the terminal handler, so no
    // true→false edge reaches the loop). Let the loop observe the state
    // instead. A live streaming bubble means the reply is still being
    // generated, so it counts as running even when `loading` is wrong.
    isTurnRunning: () => (nodeViewActive.value ? nodeSessionRunning.value : loading.value) || messages.value.some((m) => m.role === 'assistant' && m.streaming),
  })
}

/**
 * Sends a spoken message WITHOUT touching the composer.
 *
 * `sendMessage` is the composer's send: it consumes the staged quotes, mention
 * cards, attachments and pending uploads, and clears the textarea. That is
 * right for every entry point that starts from the composer, and wrong for the
 * voice loop — the user may well have a half-typed message or a staged file
 * while talking, and having "发送" swallow it (or ship the attachment with a
 * spoken sentence) is data loss they did not ask for.
 */
async function sendVoiceMessage(text) {
  const clean = text.trim()
  if (!clean) return false
  // Same reason as toggleFreeDialog: the voice path bypasses the composer, so
  // the lock has to be re-checked at the moment of sending (a dialog already
  // open when the session switched to a model-locked agent stays open).
  if (effectiveInputDisabled.value) return false
  // 节点视图：语音说出的句子同样送进那条节点会话（走节点追问的通道）。
  if (nodeViewActive.value) {
    try {
      await sendWorkflowAnswer(clean)
      return true
    } catch (err) {
      appLog.w(TAG, 'voice node send failed', err)
      return false
    }
  }
  if (loading.value) {
    // Session busy: queue it, same as the composer path, but leave the composer
    // alone. The queue panel is the feedback.
    try {
      await enqueueAndMaybeStart({
        sessionId: identity.currentSessionId.value,
        text: clean,
        attachedFiles: [],
        pendingFiles: [],
        onPendingRendered: () => { render.updateRenderedContents(); scrollBottom(true) },
        enqueue: (sid, msg, attached, pending, qid) => manager.enqueueMessage(sid, msg, attached, pending, qid),
      })
      return true
    } catch (err) {
      appLog.w(TAG, 'voice enqueue failed', err)
      return false
    }
  }
  try {
    // false = nothing was sent (the model-init lock came up). Reporting success
    // would leave the voice loop in 'thinking' with the sentence dropped.
    return await sendMessageNow(clean, [], []) !== false
  } catch (err) {
    appLog.w(TAG, 'voice send failed', err)
    return false
  }
}

/**
 * Tells the loop the turn it started is over.
 *
 * `loading` is the authority: a turn ends on done, cancel or error, and the loop
 * only needs to know that the microphone may be reopened. When auto-speech is on
 * the loop stays in 'speaking' until playback ends — it decides that itself.
 */
watch(loading, (now, before) => {
  if (!before || now) return
  if (freeDialog.phase.value === 'idle') return
  freeDialog.setThinking(false)
})

// Switching sessions ends the loop: the trigger words and the reply belong to
// the conversation the user was talking to, and sending into a different one
// would be worse than stopping.
//
// (Read-aloud of the session being left is stopped by useAutoSpeech itself, at
// module scope — it owns the playback singleton and must do that whether or not
// this panel is mounted.)
watch(() => identity.currentSessionId.value, (sid) => {
  // Message ids are per session's history; carrying the set over would only
  // grow it. (A same-session reload keeps it, which is the point.)
  spokenReplyIds.clear()
  // 流式朗读的分段器属于被离开的那个会话：带着它的半段文字去读新会话是错的。
  streamSpokenIds.clear()
  manualStreamIds.clear()
  pendingAfterIds.value = new Set()
  resetStreamSpeech()
  if (freeDialog.phase.value === 'idle') return
  if (sid === freeDialogSessionId()) return
  freeDialog.stop()
})

// onStreamEnd: fires when current session stream completes with a reason
// - 'done': normal completion → play sound, auto-speech; queue sync handled by
//   useSessionManager's watch(loading) safety net (loading true→false triggers fetchQueue)
// - 'cancelled': user cancelled → clear locally for immediate UI response
// - 'error': error occurred → don't touch pending messages; backend preserves queue
async function onStreamEnd(reason, opts) {
  // `replayed` = the server replayed this terminal frame from its reconnect
  // buffer, so the turn ended while this client was disconnected. Finalize as
  // usual, but do not ANNOUNCE it: no chime, no read-aloud, no toast, and no
  // mark-read (the badge rule in sessionReadGate). #728 deferred the chime while
  // the page was hidden, but on mobile the replay arrives right AFTER the app
  // becomes visible, so that deferral never applied — the chime then played the
  // moment the client was opened.
  const replayed = opts?.replayed === true
  if (reason === 'done') {
    // 流式朗读：这一轮结束了，把分段器里还没读完的尾巴交出去（通常是一句还没等到
    // 句末标点的话）。重放的 done 不 flush：那些增量本来就没进分段器。
    if (!replayed) finishStreamSpeech()
    if (!replayed) playNotificationSound()
    // 用户手动点了「输出完毕后朗读」的回复：现在读出去，跳过下面的自动朗读分支。
    const spokePending = replayed ? false : speakPendingAfter()
    if (spokePending) {
      // 已由待读队列读过，不再走自动朗读 / 成员收尾那条路。
    } else if (isGroupSession.value || replayed) {
      // Group runs are read per speaker at stream_finalize
      // (handleMemberFinalize). The terminal `done` carries only the LAST
      // member's reply, so speaking here would duplicate/replace it.
      // A replayed `done` is catch-up (see above) — no read-aloud either.
      // onOutputEndNoSpeech is still called so the screen lock is released
      // when nothing is queued or playing.
      autoSpeech.onOutputEndNoSpeech()
    } else if (!speakReplyIfPending()) {
      // Nothing speakable (auto-speech off, or a reply with only tool calls) —
      // restore the screen lock since no TTS will play.
      autoSpeech.onOutputEndNoSpeech()
    }
    // Recalculate chatUnread after stream completes — mark the current session
    // read first so the session list reflects the cleared unread state, then
    // refresh so chatUnread is false if no other sessions have unread messages.
    // The foreground + visibility gate is the shared one (sessionReadGate): a
    // turn finishing while the app is backgrounded, or while the user is on a
    // panel that is not the chat, must keep its badge.
    const sid = identity.currentSessionId.value
    if (sid) {
      await session.markVisibleSessionRead(sid, { replaying: replayed }).catch(() => {})
    }
    loadSessionsOnce()
    // Refresh git branch — AI agent may have checked out a different branch
    store.loadGitBranch().catch(() => {})
  } else if (reason === 'cancelled') {
    // Backend already cleared queue; clear locally for immediate UI response
    clearQueue(identity.currentSessionId.value)
    // 取消就是「别再念了」：分段器里攒着的半段不该再交出去，待读的也一起丢掉。
    resetStreamSpeech()
    pendingAfterIds.value = new Set()
    manualStreamIds.clear()
    // Restore screen lock — output was cancelled, no TTS will play
    autoSpeech.onOutputEndNoSpeech()
    // User was viewing this session while cancelling — clear its unread badge.
    // Same shared gate as the completion branch above.
    const sid = identity.currentSessionId.value
    if (sid) {
      session.markVisibleSessionRead(sid, { replaying: replayed }).catch(() => {})
    }
    // Refresh git state — agent may have modified files before cancellation
    store.loadGitBranch().catch(() => {})
  }
  // 'error': don't touch pending messages — backend preserves queue
  if (reason === 'error') {
    // 出错就停：没读完的半段文字交出去也没意义，待读的也一样。
    resetStreamSpeech()
    pendingAfterIds.value = new Set()
    manualStreamIds.clear()
    // Restore screen lock — output errored, no TTS will play
    autoSpeech.onOutputEndNoSpeech()
    // Refresh git state — agent may have modified files before error
    store.loadGitBranch().catch(() => {})
  }
}

// Suppress screen lock when AI output starts with auto-speech enabled.
// Using watch instead of calling onOutputStart() at each loading=true site
// ensures all output entry points are covered (sendMessage, switchSession,
// loadHistory for running session, etc.).
watch(loading, (newVal, oldVal) => {
  if (newVal && !oldVal) {
    autoSpeech.onOutputStart()
    // 新一轮开始：上一轮被用户按停的「静音」不该延续到这一轮，上一轮的分段器和
    // 「已按新模式读过」的记录也都过期了（上一轮的 done 已经用过它们）。
    autoSpeech.clearStreamSpeechMute()
    resetStreamSpeech()
    streamSpokenIds.clear()
    manualStreamIds.clear()
    pendingAfterIds.value = new Set()
  }
})

// ── Scheduled ("send at 12:30") messages ───────────────
//
// The list is per session and refreshed whenever the panel points at a new one.
// A separate bar above the queue bar (not inside it) because the two mean
// different things: the queue is about to run, a scheduled message may wait
// hours.
const {
  pending: scheduledPending,
  refresh: refreshScheduled,
  cancel: cancelScheduled,
  reschedule: rescheduleScheduled,
} = useScheduledMessages()
const scheduledBusy = ref(false)

async function handleScheduledCancel(id) {
  scheduledBusy.value = true
  try {
    const ok = await cancelScheduled(id)
    if (ok) toast.show(t('chat.schedule.cancelled'), { type: 'info' })
    else toast.show(t('chat.schedule.cancelFailed'), { icon: 'warning', type: 'info' })
  } finally {
    scheduledBusy.value = false
  }
}

async function handleScheduledReschedule(id, sendAtISO) {
  scheduledBusy.value = true
  try {
    const ok = await rescheduleScheduled(id, sendAtISO)
    if (ok) toast.show(t('chat.schedule.rescheduled'), { type: 'info' })
    else toast.show(t('chat.schedule.rescheduleFailed'), { icon: 'warning', type: 'info' })
  } finally {
    scheduledBusy.value = false
  }
}

/** Open the shared editor on a scheduled entry. The session travels with the
 *  entry so a session switch cannot misaddress the save. */
function handleScheduledEdit(id) {
    if (!id || scheduledEditBusy.value) return
    // 节点视图里定时消息属于那条节点会话（scheduledPending 也是按它刷的）。
    const sessionId = composerSessionId.value
    const entry = scheduledPending.value.find(m => m.id === id)
    if (!entry) return
    scheduledEdit.value = { sessionId, entry }
}

function closeScheduledEdit() {
    if (scheduledEditBusy.value) return
    scheduledEdit.value = null
}

/** Save text and (when changed) attachments through the same PATCH the time
 *  control uses — only the fields the user touched are sent. */
async function handleScheduledEditSave({ text, files }) {
    const target = scheduledEdit.value
    if (!target || scheduledEditBusy.value) return
    const { sessionId, entry } = target
    const textChanged = text !== (entry.text || '')
    const currentFiles = entry.files || []
    const filesChanged = files.length !== currentFiles.length
        || files.some((f, i) => fileEntryKey(f) !== fileEntryKey(currentFiles[i]))
    if (!textChanged && !filesChanged) {
        scheduledEdit.value = null
        return
    }
    scheduledEditBusy.value = true
    try {
        const body = { message: text }
        if (filesChanged) {
            const { allFiles, filePaths } = buildSendPayload([], files)
            body.filePaths = filePaths
            body.files = allFiles
        }
        await apiPatch(`/api/ai/scheduled?session_id=${encodeURIComponent(sessionId)}&id=${entry.id}`, body)
        scheduledEdit.value = null
        toast.show(t('chat.schedule.edited'), { type: 'info' })
        if (sessionId === composerSessionId.value) await refreshScheduled(sessionId)
    } catch (err) {
        appLog.w(TAG, 'scheduled edit failed', err)
        toast.show(t('chat.schedule.editFailed'), { icon: 'warning', type: 'info' })
    } finally {
        scheduledEditBusy.value = false
    }
}


// The queue panel reads from a module-level store keyed by session; point it at
// the session this panel is showing. Immediate so a remount (project switch,
// drawer reopen) restores the right queue without waiting for a change.
//
// The edit draft is dropped on the same edge: it belongs to the queue it was
// opened from, and the sheet is a modal over a view that can switch sessions
// underneath it (deep link, notification — the BottomSheet only blocks
// pointers). Leaving it open would show session A's draft while the save is
// addressed at B, where the queueId does not exist.
// 节点视图里队列 / 定时消息都属于那条节点会话（不是运行会话）。
const composerSessionId = computed(() => (nodeViewActive.value ? (workflowNode.value?.sessionId || '') : (identity.currentSessionId.value || '')))
watch(
  composerSessionId,
  (sid) => {
    setActiveQueueSession(sid || '')
    void refreshScheduled(sid || '')
    editEntry.value = null
    editBusy.value = ''
    mergeBusy.value = false
  },
  { immediate: true },
)

const stream = useChatStream({
  messages,
  dispatch: messageStore.dispatch,
  currentSessionId: identity.currentSessionId,
  currentBackend: identity.currentBackend,
  loading,
  onRenderNeeded: (forceFull) => render.updateRenderedContents(forceFull),
  onScrollBottom: (force) => scrollBottom(force),
  // `silent` = converge only if the DB snapshot actually differs. The timer-based
  // recovery paths pass it, so a silently-running turn no longer re-renders the
  // whole conversation every 30 seconds.
  onLoadHistory: (opts) => session.loadHistory(false, false, opts?.silent === true),
  onMessage: () => emit('message'),
  onOpen: () => emit('open'),
  isOpen: toRef(props, 'active'),
  onParseAssistantContent: (content, opts) => render.parseAssistantContent(content, opts),
  onToast: (msg, opts) => toast.show(msg, opts),
  onNotification: (title, opts) => notification.show(title, opts),
  onStreamEnd,
  onTurnBoundary: handleTurnBoundary,
  onMemberFinalize: handleMemberFinalize,
  onStreamContent: handleStreamContent,
  onStreamContentReset: resetStreamSpeech,
  onReplayDone: () => { inputDisabled.value = false },
  onFileModified: (filePath) => {
    // Chat-driven file refresh: when AI's Write/Edit tool completes,
    // refresh the file preview if the modified file is currently being viewed.
    // This is a defense-in-depth mechanism alongside the fsnotify-based file watcher.
    const currentFilePath = store.state.currentFile?.path

    // Path matching: tool paths may be relative, absolute (project-internal or
    // external), or have "./" prefixes. sameFilePath normalizes separators,
    // relativizes project paths under the project root, then suffix-matches
    // on "/" boundaries (bare basenames match only by full equality).
    const isMatch = sameFilePath(filePath, currentFilePath || '', store.state.projectRoot)

    if (isMatch && currentFilePath) {
      // refreshCurrentFile handles both file content and directory listing
      refreshCurrentFile({ loadDir: true, clearOnError: true })
    } else {
      // File not currently viewed, but still refresh directory listing
      const currentDir = store.state.currentDir
      if (currentDir !== undefined) {
        store.loadFiles(currentDir, false, 0, true)
      }
    }
  },
  onToolResult: (toolId) => {
    // Tool finished — if overlay is showing this tool, fetch final output immediately
    if (activeToolOverlay.value) {
      const block = findToolBlock(activeToolOverlay.value)
      if (block && block.id === toolId) {
        // force: the cached copy was fetched while the tool was still running.
        fetchToolCallDetail(block.id, activeToolOverlay.value.msgId, block, { force: true })
      }
    }
  },
  onToolUpdate: (toolId) => {
    // Tool status/summary changed during streaming — fetch interim output
    if (!activeToolOverlay.value) return
    const block = findToolBlock(activeToolOverlay.value)
    if (!block || block.id !== toolId || block.done) return
    // Debounce: max once per 3s per tool
    if (toolUpdateFetchDebounce.has(toolId)) return
    toolUpdateFetchDebounce.set(toolId, setTimeout(() => {
      toolUpdateFetchDebounce.delete(toolId)
      if (!activeToolOverlay.value) return
      const currentBlock = findToolBlock(activeToolOverlay.value)
      if (currentBlock && currentBlock.id === toolId && !currentBlock.done) {
        fetchToolCallDetail(toolId, activeToolOverlay.value.msgId, currentBlock, { force: true })
      }
    }, 3000))
  },
})

const { pendingFiles, attachedFiles, addAttachedFile, removeAttachedFile, removePendingByPath, cleanupPreviewUrls, clearPendingFiles, leaveInputDraft } = useFileUpload()
const { stagedQuotes, removeStagedQuote, updateStagedQuoteNote, clearAll, removeAttachedFileByPath, removeAttachedEntry, restoreAttachments, discardAttachmentDraft, stagedMentions, addStagedMention, removeStagedMention, updateStagedMentionNote, restoreStagedCards } = useChatContext()

const manager = useSessionManager({
  messages,
  dispatch: messageStore.dispatch,
  loading,
  switchSessionCore: session.switchSession,
  createSessionCore: session.createSession,
  archiveSessionCore: session.archiveSession,
  destroySessionCore: session.destroySession,
  leaveGoneSessionCore: session.leaveGoneSession,
  continueFromExecutionCore: session.continueFromExecution,
  forkSessionCore: session.forkSession,
  rewindSessionCore: session.rewindSession,
  checkContinueSessionCore: session.checkContinueSession,
  disconnectStream: stream.disconnectStream,
  updateRenderedContents: (forceFull) => render.updateRenderedContents(forceFull),
  clearInputState: () => {
    // Save the typed text (per-session draftCache) before clearing.
    inputBarRef.value?.saveDraft()
    // Snapshot attachments + staged quotes under the session we're leaving so
    // they can be restored when the user switches back, then drop the live
    // refs (see leaveInputDraft). Shared with the project-switch path in
    // App.vue so the two cannot drift.
    leaveInputDraft(getSessionId())
    inputBarRef.value?.clearInputPreserveDraft()
  },
  // Restore attachments/quotes after the switch completes (currentSessionId
  // now points at the target session). Also carries cleanupDraft so
  // archived/destroyed sessions drop their attachment snapshot.
  restoreInputState: Object.assign(() => {
    restoreAttachments(getSessionId())
  }, {
    cleanupDraft: (sessionId) => discardAttachmentDraft(sessionId),
  }),
  scrollBottom: (force) => scrollBottom(force),
})

// Register identity actions — all paths now go through manager
manager.registerIdentityActions({
  sendMessage: (text) => sendMessage(text),
  // Send into ANOTHER session without switching. The registered sendMessage
  // above is bound to the session on screen (it reads the live input's staged
  // quotes and the current session id), so the session picker routes through
  // the shared enqueue path instead: the backend starts a turn for an idle
  // session or hands the message to the running drain loop.
  //
  // Goes through `enqueueAndMaybeStart` rather than a bare `manager.enqueueMessage`
  // POST. This path routinely targets the session already on screen (the quote
  // bar's 讨论 button delivers to the active conversation by default), and the
  // backend's `queue_added` broadcast for it is suppressed here — the event names
  // our own clientId so other devices render it and this one does not echo it.
  // Without the optimistic entry the queue panel therefore stayed EMPTY while the
  // turn kept running, and the entry only appeared after a session switch
  // reloaded the queue snapshot. The optimistic push is what makes the send
  // visible the moment it happens, for the active session and for any other.
  enqueueToSession: (sessionId, text, entries, queueId) =>
    enqueueAndMaybeStart({
      sessionId,
      text,
      attachedFiles: entries,
      pendingFiles: [],
      queueId,
      onPendingRendered: () => { render.updateRenderedContents(); scrollBottom(true) },
      enqueue: (sid, msg, attached, pending, qid) => manager.enqueueMessage(sid, msg, attached, pending, qid),
    }).then(() => true, () => false),
  openChatPanel: () => emit('open'),
})

const swipeSession = useSwipeSession({
  currentSessionId: identity.currentSessionId,
  switchSession: manager.switchSession,
})

const showPositionIndicator = computed(() =>
  swipeSession.sessionIndex.value >= 0 && swipeSession.sessionTotal.value > 1
)

const capsuleSliderStyle = computed(() => {
  const total = swipeSession.sessionTotal.value
  const idx = swipeSession.sessionIndex.value
  if (total <= 1 || idx < 0) return {}
  const trackWidth = 100
  const sliderWidth = Math.max(6, trackWidth / total)
  const maxOffset = trackWidth - sliderWidth
  const left = total > 1 ? (idx / (total - 1)) * maxOffset : 0
  return {
    width: `${sliderWidth}px`,
    left: `${left}px`,
  }
})

provide('chatRender', {
  renderTextBlock: render.renderTextBlock,
  toolCallSummary: render.toolCallSummary,
  formatToolInput: render.formatToolInput,
  truncate: render.truncate,
  hasImagesInContent: render.hasImagesInContent,
})
provide('chatSession', { getAgentBackend, getAgentName, getAgentAvatar, sessionId: () => composerSessionId.value })
// 交接卡底部「下一步」链接与「查看下一步」：按节点会话 id 查它后面接哪几步。
// 卡片是内置卡、由 CardHost 用 render() 单独挂载，宿主的 provide 它拿不到，
// 所以走模块级表（与 speakers.ts 同一套路），运行详情一变就灌进去。
watch(
  workflowRun,
  (run) => setWorkflowHandoffTargets(run),
  { immediate: true },
)
// openFilePath (via open-file-overlay / open-file-manager events) already routes to
// the correct tab (file → view, dir → browse), so this is a no-op to avoid overriding.
provide('chatUI', { navigateToFileViewer: () => {} })
provide('autoSpeech', autoSpeech)
// 回复还在输出时的朗读按钮要按「朗读时机」分流（等结束 / 立刻边输出边读），
// 这个决定只有面板能做 —— 交给消息气泡。
provide('chatSpeech', {
  isPending: isSpeechPending,
  toggleWhileStreaming: toggleStreamingSpeech,
})

// 子抽屉的视觉隐藏由 useTabDrawer.effectiveOpen 自动处理（切换 tab 时
// effectiveOpen 变 false，openRef 保留原值），不需要在 active 变化时
// 手动清 openRef，否则切回 chat tab 后抽屉不会恢复。
// 面板打开时刷新渲染（修复 display:none 期间的过时布局状态）
// immediate: true 确保首次挂载时（active 已为 true）也会加载历史记录
//
// 首次打开（应用启动 / 首次进入 chat tab）: forceScrollBottom=true ——
// 此时没有既有滚动位置（DOM 是新建的，scrollTop=0），若用 false 会停在
// 消息列表顶部。历史版本首次加载强制滚到底部，tab 重构时被统一改成 false
// （为 tab 重开保留位置），漏掉了首次打开路径。
// tab 重开（active false→true，已加载过）: forceScrollBottom=false ——
// 保留用户上次的滚动位置（DOM 用 v-show 保留），仅在用户本来就靠近底部时
// 跟随新内容滚到底部。
let hasLoadedOnce = false
watch(() => props.active, async (val) => {
  if (val) {
    const isFirstOpen = !hasLoadedOnce
    // Open/Re-open: load history (with overlay, skip if unchanged) and fix stale layout state from v-show display:none
    // skipIfUnchanged=true preserves scroll position when no new messages arrived while tab was hidden
    // Hydrated from a project-switch snapshot: skip the overlay for this first
    // pass so the cached messages stay on screen while the refresh runs.
    const fromSnapshot = hydratedFromSnapshot
    hydratedFromSnapshot = false
    await session.loadHistory(isFirstOpen, !fromSnapshot, true)
    hasLoadedOnce = true
  }
}, { immediate: true })

// Reactively update tool overlay content as block.output/done/status changes during streaming
watch(
  () => {
    if (!activeToolOverlay.value) return null
    const block = findToolBlock(activeToolOverlay.value)
    if (!block) return null
    // Blocks are slim: the tool call's output comes from the shared detail
    // loader when the block itself carries none.
    const detail = getToolCallDetail(activeToolOverlay.value.msgId, String(block.id ?? ''))
    const detailOutput = detail && detail.state === 'ready' ? detail.output : ''
    return { output: block.output || detailOutput, done: block.done, status: block.status, input: block.input, name: block.name, summary: block.summary, display_name: block.display_name }
  },
  (data) => {
    if (data === null || !toolDetailIsOpen.value) return
    const { formatToolInput } = render
    const hasInput = data.input && Object.keys(data.input).length > 0
    toolDetailData.value.outputHtml = data.output ? formatToolOutput(data.output, data.name, { annotate: !!data.done, input: data.input }) : toolDetailData.value.outputHtml
    toolDetailData.value.status = data.status || ''
    toolDetailData.value.done = !!data.done
    toolDetailData.value.inputHtml = hasInput ? formatToolInput(data.input, data.name, { done: data.done, status: data.status, output: data.output }) : toolDetailData.value.inputHtml
    toolDetailData.value.summary = data.summary || toolDetailData.value.summary
  }
)

// Clean up overlay state when overlay closes
watch(() => toolDetailIsOpen.value, (show) => {
  if (!show) {
    activeToolOverlay.value = null
    // Clear tool update debounce timers
    for (const timer of toolUpdateFetchDebounce.values()) clearTimeout(timer)
    toolUpdateFetchDebounce.clear()
  }
})

async function handleShowAgentSelector() {
  await agentsComposable.loadAgents()
  // Always open the selector, even with a single agent — a direct create
  // here would be a one-tap action that is easy to mis-tap on mobile,
  // creating an empty session. Requiring an explicit selection prevents it.
  // 始终打开选择器（哪怕只有一个专家）——直接创建是一键动作，
  // 移动端容易误触生成空会话；强制选择可避免误建。
  identity.openAgentSelector()
}

// Apply the model switch at CLICK time (not deferred to the next message), so
// the user standing in the picker gets an answer now.
//
// The chip is updated optimistically and the server persists the choice
// immediately, so the selection is never lost:
//   - a transient rejection (agent busy / slow / dropped connection) is NOT an
//     error here — the server keeps the choice and re-applies it at the next
//     prompt, which is how every other agent's model switch has always worked;
//   - a hard rejection (e.g. the provider is not connected) fails identically on
//     every retry, so it is toasted right away.
const MODEL_SWITCH_TIMEOUT_MS = 45_000

async function handleSwitchModel(model) {
  if (!model?.id) return
  if (nodeViewActive.value) {
    if (model.id === nodeSessionState.value.modelId) return
    void patchNodeSessionSettings({ modelId: model.id })
    return
  }
  identity.currentModelId.value = model.id
  identity.currentModelName.value = model.name

  const sid = identity.currentSessionId.value
  if (!sid) {
    // No session yet — nothing to push, but the pick must not evaporate: the
    // first message carries it, and the session it creates inherits it. Without
    // recording it on the AGENT, the next new session resolved its model from
    // the agent's preference alone and silently landed back on the old default
    // (the reported symptom: pick a model, open a new chat, it is "Default"
    // again). Persisting here is what makes the pick stick across sessions.
    await persistAgentModelPref(identity.currentAgentId.value, model.id)
    return
  }

  // Immediate feedback: the agent-side switch can take ~10s cold (Hermes
  // rebuilds its session agent and may probe the network), which without a
  // spinner reads as "the click did nothing".
  toast.show(t('chat.modelSwitcher.switching'), { type: 'loading', duration: 0 })
  // Effort is model-scoped: capture the level in force BEFORE the switch so we
  // can tell the user when it changes under them (issue #552). Without this the
  // level silently moves (OpenCode reports "low" for most models) and the user
  // only notices mid-task.
  const effortBefore = identity.currentThinkingEffort.value
  try {
    const res = await apiPatch(
      `/api/ai/session/update?session_id=${encodeURIComponent(sid)}`,
      { modelId: model.id },
      { timeoutMs: MODEL_SWITCH_TIMEOUT_MS },
    )
    // The result belongs to a session the user already left: drop the sticky
    // spinner (nothing else will) and don't touch the new session's chip.
    if (identity.currentSessionId.value !== sid) return dismissSwitchingToast()
    // The agent was busy, so the server kept the choice and will re-apply it at
    // the next prompt. Say so rather than implying the switch already took
    // effect (this is the "remember and defer" path).
    if (res?.modelSwitchDeferred) {
      toast.show(t('chat.modelSwitcher.deferred'), { icon: 'pending', type: 'info' })
    } else {
      dismissSwitchingToast()
    }
    // Thinking levels are per MODEL: apply the new list BEFORE resolving the
    // level's display name, or the drawer keeps offering the previous model's
    // options (and may not find a name for a level only the new model has).
    if (res?.thinkingEffortState?.availableLevels?.length > 0) {
      identity.updateAvailableThinkingEfforts(res.thinkingEffortState.availableLevels)
    }
    if (agentsComposable.supportsACP(identity.currentAgentId.value)) {
      // Mirror what the server persisted for the new model: ACP clears or
      // re-derives the pick on a model switch, and the response carries that
      // level. Clearing unconditionally would drop a pick the server kept
      // (deferred switch) and let the next agent report overwrite the chip.
      identity.setThinkingEffortPick(res?.thinkingEffort || '')
    }
    applyEffortAfterModelSwitch(res, effortBefore)
    // The new model may not support every agent-declared option (codex only
    // advertises Fast mode for models with a fast tier). The server returns the
    // refreshed list after a switch, so drop or keep the toggle immediately
    // instead of leaving a dead choice on screen until the next turn.
    if (Array.isArray(res?.configOptions)) identity.setConfigOptions(res.configOptions)
  } catch (err) {
    // Same stale-session guard on the failure path — and the spinner must go,
    // or it hangs on screen for a switch the user has already navigated away from.
    if (identity.currentSessionId.value !== sid) return dismissSwitchingToast()
    const detail = err?.detail?.Detail
    // The server sends the bare key when the agent gave no explanation, and the
    // *Detail key when it did. Either way its `error` text is already localized,
    // so prefer that and only rebuild the message when we have a detail to fold in.
    const msg = detail
      ? t('chat.modelSwitcher.switchFailedDetail', { detail })
      : err?.message || t('chat.modelSwitcher.switchFailed')
    toast.show(msg, { type: 'warning' })
    // The server rejected the switch outright and did not keep it, so the
    // optimistic chip would lie. Restore the previous model.
    restoreModelSelection(sid)
  }
}

/**
 * Record a model pick as the agent's preferred model, for a pick made where
 * there is no session row to store it on.
 *
 * Same field the drawer's star writes (preferred_model), so the two entry
 * points cannot disagree about what "the agent's model" means. Failures are
 * logged and swallowed: the pick still rides along on the first message, so
 * the user's immediate turn is correct either way — only "it also becomes the
 * default" is lost, which is not worth an error toast mid-composition.
 */
async function persistAgentModelPref(agentId, modelId) {
  if (!agentId) return
  try {
    await patchAgentPref(agentId, 'preferred_model', modelId)
  } catch (err) {
    appLog.w(TAG, 'failed to persist model preference', agentId, modelId, err)
  }
}

/** Clear the sticky "switching…" toast, leaving a result toast in place. */
function dismissSwitchingToast() {
  if (toast.type.value === 'loading') toast.dismiss()
}

/**
 * Reflect the effort the new model will actually run, and say so when it
 * differs from what the user had (issue #552).
 *
 * The server resolves the level (remembered per-model pick > agent default) and
 * returns it as `thinkingEffort`. ABSENT means "no preference for this model —
 * the agent decides": the previous model's level must be cleared, because it is
 * no longer in force (the server cleared the stored pick for exactly that
 * reason). Keeping it would show "max" while the agent runs its own default —
 * the same lie, mirrored.
 *
 * The notice matters because the change is otherwise invisible: the effort is
 * not part of the model chip, so a switch that quietly drops "max" to "low"
 * only surfaces when the user opens the settings drawer — often mid-task.
 */
function applyEffortAfterModelSwitch(res, effortBefore) {
  const next = res?.thinkingEffort || ''
  if (next === effortBefore) return
  if (!next) {
    // Unknown until the agent reports; show nothing rather than a stale level.
    identity.thinkingEffortState.currentId.value = ''
    identity.thinkingEffortState.currentName.value = ''
    return
  }
  const levelObj = identity.thinkingEffortState.available.value.find(l => l.id === next)
  const nextName = effortDisplayName(levelObj || { id: next })
  identity.thinkingEffortState.currentId.value = next
  identity.thinkingEffortState.currentName.value = nextName
  toast.show(
    t('chat.modelSwitcher.effortChanged', { effort: nextName }),
    { icon: 'info', type: 'info', duration: 3000 },
  )
}

/** Re-read the session's authoritative model after a rejected switch. */
function restoreModelSelection(sid) {
  apiGet(`/api/ai/chat?limit=1&session_id=${encodeURIComponent(sid)}`)
    .then((data) => {
      if (identity.currentSessionId.value !== sid) return
      if (data?.modelId) {
        identity.currentModelId.value = data.modelId
        const m = agentsComposable.getAgentModel(identity.currentAgentId.value, data.modelId)
        identity.currentModelName.value = m?.name || data.modelId
        // The persisted id may itself be a model the agent no longer offers
        // (the list was refreshed while this switch was failing) — resolve it
        // like every other entry point instead of restoring a dead id.
        reconcileModelSelection(identity.currentAgentId.value)
        return
      }
      // A session created via POST /api/ai/sessions deliberately has model=''
      // (the agent default is not pre-filled), so the chip's pre-click value came
      // from the agent, not the DB. Falling back to the agent default is what
      // actually reverts the rejected model on that path.
      const fallback = agentsComposable.syncModelFromAgent(identity.currentAgentId.value)
      identity.currentModelId.value = fallback.modelId
      identity.currentModelName.value = fallback.modelName
    })
    .catch(() => { /* best effort — the next loadHistory reconciles */ })
}

/**
 * Flip an agent-declared generic option (issue #634, codex "fast-mode").
 *
 * Optimistic: the row updates immediately. The server validates the id against
 * what the agent advertised for this model, persists the pick (session
 * context_state + the per-model default) and forwards it to the agent — so a
 * pick made while the agent is busy is applied on the next turn instead of
 * being lost (issue #746).
 */
function handleSwitchConfigOption(payload) {
  const configId = payload?.configId
  const value = payload?.value
  if (!configId || !value) return
  if (nodeViewActive.value) {
    void patchNodeSessionSettings({ configOptions: { [configId]: value } })
    return
  }
  identity.setConfigOptionValue(configId, value)
  persistSessionUpdate({ configOptions: { [configId]: value } }).then((res) => {
    if (res?.saveFailed) {
      toast.show(t('chat.sessionSetting.configOptionSaveFailed'), { type: 'warning' })
    }
  })
}

function handleSwitchThinkingEffort(level) {
  if (!level) return
  if (nodeViewActive.value) {
    // 与当前值相同就不重复写（普通会话分支同样有这个早返回）。
    if (level === nodeSessionState.value.effortId) return
    void patchNodeSessionSettings({ thinkingEffort: level })
    return
  }
  if (level === identity.thinkingEffortState.currentId.value) return
  const sessionId = identity.currentSessionId.value
  const modelId = identity.currentModelId.value
  const previousPick = identity.getThinkingEffortPick()
  const previous = identity.thinkingEffortState.currentId.value
  const previousName = identity.thinkingEffortState.currentName.value
  identity.setThinkingEffortPick(level)
  identity.thinkingEffortState.currentId.value = level
  // Resolve and set the friendly name for display
  const levelObj = identity.thinkingEffortState.available.value.find(l => l.id === level)
  const levelName = effortDisplayName(levelObj || { id: level })
  identity.thinkingEffortState.currentName.value = levelName
  // Persist thinking effort selection immediately so it survives page reload.
  // It is stored for THIS session only — the agent's default (Settings) is a
  // separate thing and is never touched from here, or every other conversation
  // on the same model would pick this level up.
  persistSessionUpdate({ thinkingEffort: level }).then((res) => {
    if (res?.saveFailed) {
      toast.show(t('chat.thinkingEffortSwitcher.saveFailed', { effort: levelName }), { type: 'warning' })
      return
    }
    if (!res?.thinkingEffortRejected) return
    // The agent does not offer this level, so the server discarded it. Undo the
    // optimistic update — otherwise the chip keeps showing a level the next
    // turn will not run, and the chip would disagree with the agent for the
    // rest of the session.
    if (identity.currentSessionId.value !== sessionId || identity.currentModelId.value !== modelId ||
        identity.getThinkingEffortPick() !== level) return // user already moved on
    identity.setThinkingEffortPick(previousPick)
    identity.thinkingEffortState.currentId.value = previous
    identity.thinkingEffortState.currentName.value = previousName
    toast.show(
      t('chat.thinkingEffortSwitcher.rejected', { effort: levelName }),
      { type: 'warning' },
    )
  })
}

function handleSwitchMode(mode) {
  if (!mode?.id) return
  if (nodeViewActive.value) {
    if (mode.id === nodeSessionState.value.modeId) return
    void patchNodeSessionSettings({ modeId: mode.id })
    return
  }
  if (mode.id === identity.modeState.currentId.value) return
  const previous = identity.modeState.currentId.value
  const previousName = identity.modeState.currentName.value
  identity.modeState.currentId.value = mode.id
  identity.modeState.currentName.value = modeDisplayName(mode)
  // Persist mode selection immediately so it survives page reload.
  //
  // Mode has no column of its own (it lives in context_state), so this PATCH is
  // the only write that makes the choice survive a reload — and the chip above
  // was already moved optimistically. If the write did not land, put the chip
  // back instead of leaving it showing a mode the session will not run.
  persistSessionUpdate({ modeId: mode.id }).then((res) => {
    if (!res?.saveFailed) return
    if (identity.modeState.currentId.value !== mode.id) return // user already moved on
    identity.modeState.currentId.value = previous
    identity.modeState.currentName.value = previousName
    toast.show(t('chat.modeSwitcher.saveFailed', { mode: modeDisplayName(mode) }), { type: 'warning' })
  })
}

function handleOpenUserMsgIndex() {
  messageListRef.value?.toggleUserMsgIndex()
}

/**
 * How much of the panel's foot the rail must leave free, in px.
 *
 * The axis, its hover card and its scroll range all stop here. They have to be
 * one box: the numbers are the card's left column, so a number outside the card
 * would be an orphan with no row beside it. Stopping above the composer also
 * keeps the card off the input box.
 *
 * Measured through a ref a ResizeObserver refreshes: the composer block grows
 * with attachments, the queued-message banner and the plan card, and a stale
 * value would let the card cover the input.
 */
const panelEl = ref(null)
const railBottomInset = ref(0)
let composerObserver = null

function syncRailBottomInset() {
  const panel = panelEl.value
  const el = inputBarRef.value?.$el
  if (!panel || !el) return
  const inset = Math.max(0, panel.getBoundingClientRect().bottom - el.getBoundingClientRect().top)
  if (Math.abs(inset - railBottomInset.value) > 0.5) railBottomInset.value = inset
}

function observeComposer() {
  composerObserver?.disconnect()
  composerObserver = null
  syncRailBottomInset()
  if (typeof ResizeObserver === 'undefined') return
  composerObserver = new ResizeObserver(() => syncRailBottomInset())
  const panel = panelEl.value
  const el = inputBarRef.value?.$el
  if (panel) composerObserver.observe(panel)
  if (el) composerObserver.observe(el)
}

function handleRailSelect(msg) {
  messageListRef.value?.jumpToUserMessage(msg)
}

/**
 * The pending node has no index row, so `select` cannot carry it: the host
 * answers "show me the reply being written" instead. This is the ONLY consumer
 * of `scrollToGenerating` — without the binding the click emitted into nothing
 * and the node looked dead.
 */
function handleRailSelectPending() {
  messageListRef.value?.scrollToGenerating()
}

/**
 * Whether THIS session has a turn in flight.
 *
 * The index only contains finalized messages, so the rail needs this separately
 * to show a pending node — otherwise it looks complete while a reply is still
 * being written. Keyed on the current session only: another session running in
 * the background must not put a spinner on this thread's axis.
 */
const railGenerating = computed(() =>
  identity.runningSessions.value.has(identity.currentSessionId.value),
)

/**
 * Whether the in-flight slot owns the rail's "you are here" mark.
 *
 * Only while the reader is actually watching the reply: a real turn can stream
 * for minutes, and pinning the mark to the tail meant scrolling up to read
 * history left the highlight stuck at the bottom — it looked frozen. Once they
 * scroll away the mark follows the reading position like it does when idle.
 */
const railPendingActive = computed(() =>
  railGenerating.value && messageListRef.value?.railAtBottom === true,
)

/**
 * Open the conversation-share dialog for the current session. The id is
 * snapshotted into a ref so the dialog keeps its target if the user switches
 * sessions while it is open (the dialog loads its data on open, not per render).
 */
function handleOpenSessionShare() {
  if (!sessionShareAllowed.value) { notifyFeatureDisabled(); return }
  // 节点视图里分享的是那条节点会话（它是一条普通会话）。
  const sid = composerSessionId.value
  if (!sid) return
  sessionShareId.value = sid
  sessionShareOpen.value = true
}

async function handleForkFromMessage(msg) {
  // 节点视图里分叉的是那条节点会话（它是一条普通会话），不是运行会话——
  // 运行会话是聚合视图，后端会拒绝；基于某个节点接着干别的就从这里分。
  const sid = composerSessionId.value
  if (!sid) return
  const sourceIsGroup = isGroupSession.value
  const confirmKey = sourceIsGroup
    ? 'chat.session.forkFromGroupConfirm'
    : (nodeViewActive.value ? 'chat.session.forkFromNodeConfirm' : 'chat.session.forkFromMessageConfirm')
  if (await dialog.confirm(t(confirmKey))) {
    messageListRef.value?.closeUserMsgIndex()
    await agentsComposable.loadAgents()
    // A single chat with one available agent has nothing to choose: fork
    // straight into the same agent (legacy shortcut). A GROUP source always
    // opens the picker — it is the only place to pick the target shape, and a
    // group fork's roster is not implied by the agent list.
    // 节点视图里可选「分叉成新群聊」（后端按背景注入处理），所以不能因为
    // 只有一个专家就跳过选择器直接分叉。
    if (!sourceIsGroup && !nodeViewActive.value && agentsList.value.length <= 1) {
      await runFork(sid, msg.id)
      return
    }
    seedForkPicker(sourceIsGroup)
    forkPending.value = { sessionId: sid, beforeMessageId: msg.id, sourceIsGroup }
    forkAgentSelectorDrawer.open()
  }
}

/**
 * Pre-fill the fork picker from the SOURCE shape.
 *
 * A group source opens on the group tab with the original roster (duplicate
 * instances included, since each member is an independent instance) and the
 * original host pre-selected; a single-chat source opens on the single tab with
 * the current agent, which the picker already highlights via modelValue.
 *
 * DISABLED members are left out on purpose: the picker creates a brand-new group,
 * and a new group has no disable state — pre-selecting a disabled member would bring it
 * back as a speaker, silently undoing the user's decision. Their speech is still
 * carried into the new group as fork context, so nothing they said is lost.
 */
function seedForkPicker(sourceIsGroup) {
  forkHostAgentId.value = ''
  forkMemberAgentIds.value = []
  forkCreatingGroup.value = false
  if (!sourceIsGroup) return
  forkCreatingGroup.value = true
  const members = props.groupMembers || []
  forkMemberAgentIds.value = members.filter(m => !m.disabled).map(m => m.agentId)
  const host = members.find(m => m.isHost && !m.disabled)
  forkHostAgentId.value = host?.agentId || ''
}

/** The picker's segmented switch: leaving group mode drops the host (a host only
 *  exists for a group), mirroring SessionDrawer's create flow. */
function onForkModeSwitch(mode) {
  forkCreatingGroup.value = mode === 'group'
  forkHostAgentId.value = ''
}

/** Closing the picker (cancel or confirm) resets its transient state so the next
 *  fork does not inherit the previous mode. */
function onForkPickerOpenChange(open) {
  if (open) {
    forkAgentSelectorDrawer.open()
    return
  }
  forkAgentSelectorDrawer.close()
  forkPending.value = null
  forkCreatingGroup.value = false
  forkHostAgentId.value = ''
  forkMemberAgentIds.value = []
}

function handleForkAgentSelect(agentId) {
  const pending = forkPending.value
  const asGroup = forkCreatingGroup.value
  const hostAgentId = forkHostAgentId.value
  forkAgentSelectorDrawer.close()
  forkPending.value = null
  forkCreatingGroup.value = false
  forkHostAgentId.value = ''
  forkMemberAgentIds.value = []
  if (!pending) return
  if (asGroup) {
    const memberAgentIds = Array.isArray(agentId) ? agentId : [agentId]
    // Same validity rule as group creation: a host must be one of the members;
    // without a host the group is free mode and needs at least two members.
    if (memberAgentIds.length === 0) return
    if (hostAgentId && !memberAgentIds.includes(hostAgentId)) return
    if (!hostAgentId && memberAgentIds.length < 2) return
    runFork(pending.sessionId, pending.beforeMessageId, { kind: 'group', hostAgentId, memberAgentIds })
    return
  }
  runFork(pending.sessionId, pending.beforeMessageId, { kind: 'chat', agentId })
}

/**
 * Run a fork with the shared busy feedback. The message id drives the in-place
 * spinner on that message's fork button; the BusyBar/toast cover the rest of
 * the wait (the POST itself has no other visible progress).
 */
async function runFork(sessionId, beforeMessageId, target) {
  if (!startBusy('fork')) return
  forkingMessageId.value = beforeMessageId ?? null
  try {
    await manager.forkSession(sessionId, beforeMessageId, target)
  } finally {
    forkingMessageId.value = null
    stopBusy('fork')
  }
}

// Rewind/回溯: truncate the current session at this assistant message and reset
// the AI-side session so the conversation restarts here. The removed question is
// NOT put back into the input box (the user edits/sends their own next message),
// and nothing is auto-sent.
async function handleRewindFromMessage(msg) {
  const sid = identity.currentSessionId.value
  if (!sid) return
  const ok = await dialog.confirm(t('chat.session.rewindFromMessageConfirm'), { dangerous: true })
  if (!ok) return
  messageListRef.value?.closeUserMsgIndex()
  await manager.rewindSession(sid, msg.id)
}

/** Persist session-scoped settings (mode, thinkingEffort, model, transport)
 *  immediately via PATCH so they survive page reload without sending a message.
 *
 *  ALWAYS returns a Promise, resolving to the parsed response or null. It used
 *  to `return` undefined when there was no session, and callers chain `.then()`
 *  on the result — so the no-session case threw a TypeError instead of being a
 *  no-op. Returning `Promise.resolve(null)` keeps every caller total.
 *
 *  A failed request resolves to `{ saveFailed: true }` rather than null. The
 *  optimistic UI update has already happened by then, so swallowing the error
 *  left the chip showing a value the server never recorded: after a restart (or
 *  once the ACP connection is recycled and the session state is re-read) the
 *  setting silently reverted, with nothing to explain it. Callers that need to
 *  undo their optimistic change check this flag.
 *
 *  The response carries the server's verdict: `thinkingEffortRejected` (the
 *  level is not offered, nothing persisted). */
/**
 * 节点视图里改会话设置：写到节点会话（PATCH /api/ai/session/settings），
 * 不是运行会话。只记在这条节点会话里，下次重跑仍按画布配置。
 */
async function patchNodeSessionSettings(fields) {
  const sid = workflowNode.value?.sessionId
  if (!sid) return
  try {
    await apiPatch('/api/ai/session/settings', { sessionId: sid, ...fields })
    await loadNodeSessionState(sid)
  } catch (err) {
    appLog.w(TAG, 'node session settings patch failed', err)
    toast.show(t('settings.saveFailed'), { type: 'warning' })
  }
}

function persistSessionUpdate(fields) {
  const sid = identity.currentSessionId.value
  if (!sid) return Promise.resolve(null)
  const url = `/api/ai/session/update?session_id=${encodeURIComponent(sid)}`
  return fetch(url, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(fields),
  }).then((res) => (res.ok ? res.json().catch(() => ({})) : { saveFailed: true }))
    .catch(() => ({ saveFailed: true }))
}

// ── /btw side question ──
// The question is answered by the summary model from a compressed snapshot of
// this session. It is deliberately NOT routed through sendMessage: it must not
// be queued, must not start the agent, and must not touch the session's
// loading state (a /btw question is useful precisely while the agent is busy).
//
// Records are persisted server-side and anchored to the message that was last
// when the question was asked, so the chat list can draw a marker at that
// position — including while the reply is still streaming (the streaming
// assistant row already has its stable numeric id).
const btwDrawerRef = ref(null)
/** All /btw records for the current session, oldest first. */
const btwRecords = ref([])
/** Records currently shown in the drawer (the ones for the clicked anchor). */
const btwDrawerRecords = ref([])

// A /btw question makes the server call the summary model synchronously, which
// routinely takes ~10s (compressing the history + one full LLM round-trip). The
// default 10s API timeout therefore aborts the request right as the answer
// arrives, surfacing as a bare "signal is aborted without reason" while the
// server actually returned 200. Keep this above the server's own 120s LLM
// budget is unnecessary (the server bounds it), but it must comfortably exceed
// a slow model, so it matches that budget.
const BTW_REQUEST_TIMEOUT_MS = 120_000

/**
 * Records grouped by anchor message id. ChatMessageList looks up a message's
 * anchor count here; anchor 0 ("asked before any message") is included like any
 * other key. The grouping rule lives in utils/btwAnchors so it is unit-testable.
 */
const btwAnchors = computed(() => groupBtwRecords(btwRecords.value))

/** Load this session's /btw records (best effort: anchors are decoration). */
async function loadBtwRecords(sessionId) {
  if (!sessionId) {
    btwRecords.value = []
    return
  }
  // Optimistic entries are not in the server list yet, so a plain replace would
  // make a still-unanswered question's anchor vanish whenever another question
  // resolves. Carry them over.
  const stillPending = btwRecords.value.filter(r => r.pending === true)
  try {
    const data = await apiGet(`/api/ai/session/btw?session_id=${encodeURIComponent(sessionId)}`)
    btwRecords.value = [...(data?.questions || []), ...stillPending]
  } catch (err) {
    // A failed list is not worth surfacing — the anchors simply do not render.
    appLog.w(TAG, 'failed to load btw records', err)
    btwRecords.value = stillPending
  }
}

/** Open the drawer for one anchor position (all questions asked there). */
function openBtwDrawer(anchorKey) {
  const records = btwAnchors.value[anchorKey] || []
  if (records.length === 0) return
  btwDrawerRecords.value = records
  btwDrawerRef.value?.open()
}

async function handleBtw(question) {
  // 节点视图里旁路提问挂在那条节点会话上（它不是运行会话，服务端会放行）。
  const sid = composerSessionId.value
  if (!sid) {
    toast.show(t('chat.btw.failed'), { type: 'warning' })
    return
  }

  // Clear the composer up front: the question is consumed by this request.
  // The composer is otherwise untouched — no loading state, no disabling — so
  // the user can keep typing or ask another question while this one is answered.
  inputBarRef.value?.clearInput()

  // Show the anchor immediately, in its pending state, so the question has a
  // visible home from the moment it is asked. The anchor key mirrors the
  // backend's "last persisted message" rule, so the pending anchor lands exactly
  // where the stored record will and does not jump when the answer arrives.
  const anchorKey = currentAnchorKey(messages.value)
  const pendingId = `btw-pending-${Date.now()}`
  const pendingRec = {
    id: pendingId,
    anchorMessageId: Number(anchorKey) || 0,
    question,
    answer: '',
    error: '',
    createdAt: new Date().toISOString(),
    pending: true,
  }
  btwRecords.value = [...btwRecords.value, pendingRec]
  // The anchor renders after the last message, i.e. at the bottom of the list.
  // Asking a side question is explicit intent to see where it landed, so pin to
  // the bottom with force — the "user scrolled away" latch must not drop it
  // (same rule as sending a message).
  scrollBottom(true)

  try {
    const data = await apiPost('/api/ai/session/btw', { sessionId: sid, question }, { timeoutMs: BTW_REQUEST_TIMEOUT_MS })
    const rec = data?.record
    if (!rec) {
      removePendingBtw(pendingId)
      toast.show(t('chat.btw.failed'), { type: 'warning' })
      return
    }
    // A model failure still returns a record (with `error` set) so the anchor
    // appears; the drawer opens below and renders it as a chat-style error card.
    // No toast: the drawer is already on screen with the same message, and the
    // request-level failures that DO need a toast never reach here.
    // Re-read the list so the new anchor (and its count) is authoritative; the
    // pending entry is dropped first so it cannot double the marker.
    removePendingBtw(pendingId)
    await loadBtwRecords(sid)
    btwDrawerRecords.value = [rec]
    btwDrawerRef.value?.open()
  } catch (err) {
    // Errors that produced no record (no session, empty question, model not
    // configured) surface as a toast — there is nothing to anchor.
    removePendingBtw(pendingId)
    appLog.w(TAG, 'btw question failed', err)
    const msg = err?.message || t('chat.btw.failed')
    toast.show(msg, { type: 'warning' })
  }
}

/** Drop one optimistic /btw entry by its local id. */
function removePendingBtw(pendingId) {
  btwRecords.value = btwRecords.value.filter(r => r.id !== pendingId)
}

// Anchors must be reloaded whenever the session changes (and on first mount).
watch(composerSessionId, (sid) => { loadBtwRecords(sid) }, { immediate: true })

/**
 * Schedule the composer's current content instead of sending it.
 *
 * The assembly is the same as a manual send (quotes materialised into entries,
 * @ cards serialized into the text, uploads resolved to absolute paths) — the
 * server stores the finished payload and hands it to the ordinary send path
 * hours later, so anything dropped here would be dropped at delivery time with
 * no way for the user to notice.
 */
async function scheduleMessage(sendAtISO) {
  const rawText = inputBarRef.value?.inputText?.trim() || ''

  const quoteEntries = materializeQuotes(stagedQuotes.value)
  const mentionText = serializeMentionCards(stagedMentions.value)
  // 换行拼接：调度块的围栏必须独占一行才会被解析（blockfence 围栏规则）。
  const inputText = mentionText
    ? (rawText ? rawText + '\n' + mentionText : mentionText)
    : rawText

  const hasFiles = pendingFiles.value.length > 0 || attachedFiles.value.length > 0 || quoteEntries.length > 0
  if ((!inputText && !hasFiles) || effectiveInputDisabled.value) return false

  if (pendingFiles.value.some(file => file.uploading)) {
    toast.show(t('chat.attach.uploading'), { icon: 'warning', type: 'info' })
    return false
  }

  const sid = nodeViewActive.value ? (workflowNode.value?.sessionId || '') : identity.currentSessionId.value
  if (!sid) return false

  const { allFiles, filePaths } = buildSendPayload(pendingFiles.value, [...attachedFiles.value, ...quoteEntries])
  try {
    await apiPost(`/api/ai/scheduled?session_id=${encodeURIComponent(sid)}`, {
      message: inputText,
      filePaths,
      files: allFiles,
      sendAt: sendAtISO,
    })
  } catch (err) {
    // Nothing was cleared yet, so the user's draft is intact — they can retry
    // or send immediately.
    appLog.w(TAG, 'schedule failed', err)
    toast.show(t('chat.schedule.createFailed'), { icon: 'warning', type: 'info' })
    return false
  }

  clearComposerState()
  discardAttachmentDraft(sid)
  toast.show(t('chat.schedule.created'), { type: 'info' })
  await refreshScheduled(sid)
  return true
}

/**
 * 发送前清空输入框：正文、引用卡片、@ 卡片、待上传文件。
 *
 * 单聊、工作流、定时发送共用这一份——两边各写一遍的时候，工作流那次就把清空
 * 写在等回复之后，用户发的字一直挂在输入框里（单聊是先清再等）。
 */
function clearComposerState() {
  clearAll()
  resetQuotePin()
  inputBarRef.value?.clearInput()
  clearPendingFiles()
}

/** 快照 clearAll() 要丢掉的卡片。失败恢复时只放回用户原文 + 这些卡片（不放序列化后的协议串）。 */
function snapshotStagedCards() {
  return {
    mentions: stagedMentions.value.map(m => ({ ...m })),
    quotes: stagedQuotes.value.map(q => ({ ...q })),
  }
}

/** 发送失败：把用户原文与刚才被清掉的卡片放回输入框。 */
function restoreComposerState(rawText, captured) {
  try {
    inputBarRef.value?.restoreInput(rawText)
    restoreStagedCards(captured.mentions, captured.quotes)
  } catch (e) {
    appLog.e(TAG, 'restoreInput failed', e)
  }
}

/**
 * 输入栏发送的唯一入口：工作流运行会话里的文字是在回答澄清，不是聊天消息。
 * 普通会话照旧走 sendMessage。
 */
function onComposerSend(text) {
  if (isWorkflowSession.value) {
    void sendWorkflowAnswer(text)
    return
  }
  void sendMessage(text)
}

/**
 * 输入栏的停止：节点视图里只停这一轮节点追问（节点会话自己那一轮），不影响
 * 别的节点、也不影响整条运行；普通会话照旧取消当前会话。
 */
function handleComposerCancel() {
  const node = nodeViewActive.value ? workflowNode.value : null
  if (node?.sessionId) {
    // 单节点暂停：中断这条节点会话当前轮，引擎把它记成「用户手动暂停」；
    // 别的节点 / 分支不受影响（整条运行暂停走状态条上的「暂停」）。
    const run = workflowRun.value
    if (run) {
      void stopNode(run.id, node.nodeId, node.execId || '')
        .catch((err) => appLog.w(TAG, 'stop node failed', err))
    }
    return
  }
  stream.cancelStream()
}

/**
 * 把输入框里的回答送回引擎那一轮。
 *
 * 复用卡片答案走的同一个接口（POST /answer）：消息由服务端写进运行会话，
 * 节点续跑；失败时只提示，不清空输入框，用户能直接重发。
 */
async function sendWorkflowAnswer(text) {
  const raw = String(text ?? '').trim()
  // 与单聊同一套前置检查：模型初始化锁、附件还在上传时不许发（path 为空会发出
  // 空附件）。
  if (effectiveInputDisabled.value) return
  if (pendingFiles.value.some(file => file.uploading)) {
    toast.show(t('chat.attach.uploading'), { icon: 'warning', type: 'info' })
    return
  }
  // 附件与引用与单聊同一套（quote 卡片 / 上传文件 / 引用消息）。
  const quoteEntries = materializeQuotes(stagedQuotes.value)
  const hasFiles = pendingFiles.value.length > 0 || attachedFiles.value.length > 0 || quoteEntries.length > 0
  if (!raw && !hasFiles) return
  const { allFiles } = buildSendPayload(pendingFiles.value, [...attachedFiles.value, ...quoteEntries])
  // 和单聊一样：发送前就把输入框清掉（用户立刻看到反馈），失败再原样放回去。
  // 这两条工作流接口都是同步阻塞到这一轮结束才返回的，清空放在 await 之后会让
  // 用户发的字在输入框里一直挂到回复结束。
  const captured = snapshotStagedCards()
  const run = workflowRun.value
  // 运行停在提问上：仍走 answer 接口续跑那一轮（节点会话视图/整条运行视图都一样）。
  const waiting = currentWorkflowAnswerTarget()
  // 停在提问上的那次执行：节点视图正看着**同一次**执行、或者没在看任何节点时才走
  // answer。看的是别的节点/另一次执行时不抢：那次追问走节点会话自己的 chat。
  if (run && (run.status === 'paused' || run.status === 'running') && waiting && viewingWorkflowWaitingNode.value) {
    // answer 接口只收文字：带附件时提示用户，别把附件静默丢掉。
    if (allFiles.length > 0) {
      toast.show(t('workflow.run.answerNoAttachments'), { icon: 'warning', type: 'info' })
      return
    }
    nodeChatBusy.value = true
    clearComposerState()
    try {
      await answerQuestion(waiting.runId, waiting.nodeId, raw)
      scrollBottom(true)
    } catch (err) {
      appLog.w('ChatPanel', 'workflow answer failed', err)
      restoreComposerState(raw, captured)
      toast.show(t('workflow.ask.submitFailed'), { type: 'error', icon: 'error' })
    } finally {
      nodeChatBusy.value = false
    }
    return
  }
  if (!run) return
  // 节点视图：像单聊一样追问该步骤的智能体（发给它最近一次执行的那个会话）；
  // 未选节点时默认找当前在跑 / 最近有会话的节点。
  let targetNode = workflowNode.value
  if (!targetNode) {
    const latest = new Map()
    for (const n of run.nodes ?? []) {
      if (!n.sessionId) continue
      const prev = latest.get(n.nodeId)
      if (!prev || n.iteration > prev.iteration || (n.iteration === prev.iteration && n.execSeq >= prev.execSeq)) {
        latest.set(n.nodeId, { nodeId: n.nodeId, name: n.nodeName || n.nodeId, sessionId: n.sessionId, status: n.status, iteration: n.iteration, execId: n.id })
      }
    }
    targetNode = [...latest.values()].find((n) => ['running', 'paused'].includes(n.status))
      ?? [...latest.values()][0]
      ?? null
  }
  if (!targetNode) {
    toast.show(t('workflow.run.noNodeToChat'), { type: 'error', icon: 'error' })
    return
  }
  nodeChatBusy.value = true
  clearComposerState()
  try {
    await chatWithNode(run.id, targetNode.nodeId, raw, allFiles, targetNode.execId || '')
    await session.loadHistory(false, false, true)
    if (nodeViewActive.value) void loadNodeHistory()
    if (nodeViewActive.value && targetNode.sessionId) void loadNodeSessionState(targetNode.sessionId)
    scrollBottom(true)
  } catch (err) {
    appLog.w('ChatPanel', 'workflow node chat failed', err)
    restoreComposerState(raw, captured)
    toast.show(t('workflow.ask.submitFailed'), { type: 'error', icon: 'error' })
  } finally {
    nodeChatBusy.value = false
  }
}

async function sendMessage(text) {
    const rawText = text !== undefined ? text : (inputBarRef.value?.inputText?.trim() || '')

     // Quotes ride as structured attachment cards, not as text baked into the
     // message. Materialise the staged quotes into FileEntry form here (the one
     // conversion point) so both the direct and the enqueue path carry them —
     // the enqueue path used to rely on the quotes already being in `inputText`,
     // which silently dropped them whenever the session was busy.
     const quoteEntries = materializeQuotes(stagedQuotes.value)

     // Group member cards (@ cards) ARE baked into the text: the protocol is a
     // cb-schedule block and the backend parser only reads text. Serialize them
     // here — the ONE conversion point — so the direct and enqueue paths agree.
     // A card with a note also emits a `"private":true` (密送) block. Joined with
     // a NEWLINE: the fence must stand on its own line or nothing parses it.
     const mentionText = serializeMentionCards(stagedMentions.value)
     const inputText = mentionText
       ? (rawText ? rawText + '\n' + mentionText : mentionText)
       : rawText

     // Snapshot the cards that clearAll() is about to drop. On a send failure the
     // restored text is the user's RAW text (no protocol tags), so without this
     // the @ intent and any private note would be lost silently.
     const captured = snapshotStagedCards()

     const hasFiles = pendingFiles.value.length > 0 || attachedFiles.value.length > 0 || quoteEntries.length > 0

     if ((!inputText && !hasFiles) || effectiveInputDisabled.value) return false

     // A pending upload has no server path yet. Sending it would silently submit
     // an empty attachment and let the request complete against the next draft.
     if (pendingFiles.value.some(file => file.uploading)) {
       toast.show(t('chat.attach.uploading'), { icon: 'warning', type: 'info' })
       return false
     }

     // The user is moving on: sending a new message means the reply being read
     // out loud has been heard (or no longer wants to be). Without this the old
     // reply keeps talking while the new turn runs, and the new reply is queued
     // BEHIND it — the user hears two rounds overlapping. stopAudio drops the
     // pending queue too, so only the forthcoming reply is spoken. Placed after
     // the validation guards: a rejected send (empty text, uploading file) is
     // not the user moving on and must not cut the current playback.
     autoSpeech.stopAudio()

     // If AI is generating, enqueue the message instead of sending immediately
     if (loading.value) {
       // Capture file arrays before clearing (they're passed by reference)
       const capturedAttached = [...attachedFiles.value, ...quoteEntries]
       const capturedPending = pendingFiles.value.filter(f => f.path).map(f => ({ path: f.path, isDir: false }))
       // Clear input state synchronously so user sees immediate feedback
       clearComposerState()
       // Push an optimistic queue entry and enqueue it. The backend handles the
       // "session not running" race internally (self-heal), so no
       // needs_start/resubmit round-trip is needed here. Shared with the
       // AskUserQuestion-card path for identical enqueue behavior.
       try {
         await enqueueAndMaybeStart({
           sessionId: identity.currentSessionId.value,
           text: inputText || '',
           attachedFiles: capturedAttached,
           pendingFiles: capturedPending,
           onPendingRendered: () => { render.updateRenderedContents(); scrollBottom(true) },
           enqueue: (sid, text, attached, pending, qid) => manager.enqueueMessage(sid, text, attached, pending, qid),
         })
         // The attachments were queued with the message — drop the snapshot.
         discardAttachmentDraft(identity.currentSessionId.value)
       } catch (err) {
         // Enqueue failed (network down / 5xx) — the message was not delivered.
         // enqueueMessage already toasted queueFailed; here we just restore the
         // input so the user's text isn't lost.
         appLog.w(TAG, 'enqueue path failed, restoring input', err)
         restoreComposerState(rawText, captured)
         return false
       }
       return true
     }

    // Build file paths and entries from attachedFiles + the materialised quote
    // cards (unified channel). buildSendPayload preserves kind/url on URL
    // attachments and routes line-range and quote entries through the entries
    // channel only (never filePaths) or the backend would strip their ranges or
    // reject an empty path.
    const { allFiles, filePaths } = buildSendPayload(pendingFiles.value, [...attachedFiles.value, ...quoteEntries])

    // Clear input state before async request
    clearComposerState()

    try {
      // A false return means nothing was sent (the model-init lock came up
      // between the check above and here). The input was already cleared just
      // above, so this must take the SAME restore path as a delivery failure —
      // otherwise the user's text vanishes with no message and no explanation.
      if (await sendMessageNow(inputText, filePaths, allFiles) === false) {
        restoreComposerState(rawText, captured)
        return false
      }
      // The attachment/quotes were consumed by this message — drop the
      // snapshot so switching away and back doesn't resurrect them
      // (mirrors clearInput() deleting the text draft on send).
      discardAttachmentDraft(getSessionId())
    } catch (err) {
      // Send failed (network down / 5xx) — the message was not delivered.
      // Restore the input so the user's text isn't lost. sendMessageNow's
      // catch has already toasted the failure; this catch only decides
      // whether the typed text comes back.
      appLog.w(TAG, 'sendMessage failed, restoring input', err)
      restoreComposerState(rawText, captured)
      // Report the failure to the caller. Returning rather than throwing keeps
      // the fire-and-forget call sites (@send, the registered identity action)
      // free of unhandled rejections, while still letting an ask-card answer
      // learn that it must become answerable again.
      return false
    }
    return true
}

/** Actually send a message to the backend (no queue check).
 *
 *  Returns false when the message was NOT sent (the model-init lock was up), and
 *  throws on a delivery failure. Callers must treat false as "nothing happened":
 *  the input has already been cleared by then, so a caller that ignores it loses
 *  the user's text without a word. */
async function sendMessageNow(text, filePaths, files) {
    // The single exit for every send path (composer, voice, free dialog, task
    // continue). Guarding here too makes the lock independent of which caller
    // forgot it — a turn carrying an unknown model is the one thing the lock
    // exists to prevent.
    if (effectiveInputDisabled.value) return false
    // Pre-generate a pending- ID in case the session is already running and
    // the message gets enqueued. This avoids in-place ID mutation (v-for key
    // instability) and ensures the backend receives queueId for precise matching.
    const pendingId = `pending-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const optimisticMsg = {
      role: 'user',
      id: pendingId,
      queueId: pendingId,
      content: text || '',
      blocks: text ? [{ type: 'text', text: text || '' }] : [],
      filePath: filePaths.length > 0 ? filePaths[0] : '',
      files: (files || []).map(f => typeof f === 'string' ? { path: f, isDir: false } : f),
      createdAt: new Date().toISOString(),
      seq: nextClientSeq(),
    }
    // Guard this optimistic bubble against a stale loadHistory snapshot that
    // was fetched before the POST committed its row (see trackInFlightSend in
    // chatStreamUtils). rebuildFromDb keeps the bubble while the queueId is
    // tracked; the registry clears itself once a db_load contains the row.
    trackInFlightSend(pendingId)
    messageStore.dispatch({ type: 'optimistic_push', msg: optimisticMsg })

    render.updateRenderedContents()
    loading.value = true
    scrollBottom(true)

    try {
        const effectiveAgentId = identity.currentAgentId.value

        if (!identity.currentSessionId.value) {
            // No session yet — the user hasn't loaded a session. This shouldn't
            // happen during normal operation (loadHistory always sets currentSessionId).
            // Instead of letting the backend auto-create a ghost session, recover first.
            try { await session.loadHistory(true, false) } catch { /* best effort */ }
            if (!identity.currentSessionId.value) {
                throw new Error(gt('chat.session.requestFailed', { status: 'No session' }))
            }
        }
        const safeUrl = `/api/ai/chat?session_id=${encodeURIComponent(identity.currentSessionId.value)}`
        const resp = await fetch(safeUrl, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ message: text, queueId: pendingId, filePaths, files: files || [], agentId: effectiveAgentId, modelId: identity.currentModelId.value || undefined, thinkingEffort: identity.currentThinkingEffort.value || undefined, modeId: identity.currentModeId.value || undefined, clientId: localStorage.getItem('clawbench_client_id') || undefined }),
        })
        const data = await resp.json()
        if (!resp.ok) {
            const err = new Error(data.error || gt('chat.metadata.unknownError'))
            err.msgKey = data.msgKey
            throw err
        }
        // Update session ID if backend created a new one
        if (data.sessionId && !identity.currentSessionId.value) {
            identity.currentSessionId.value = data.sessionId
        }
        // Direct-send path: adopt the DB id immediately so this bubble sorts
        // with DB-backed messages instead of staying transient (huge sort
        // value) until the next loadHistory.
        if (data.msgId && !data.running) {
            messageStore.dispatch({ type: 'optimistic_adopt_id', id: pendingId, dbId: data.msgId })
        }
        // Session already running — another request is in progress
        if (data.running) {
            // The message was queued for the next turn (sending never joins the
            // running turn). It is NOT part of the conversation yet, so move the
            // optimistic bubble out of the message list and into the queue
            // panel. The in-flight guard keeps it across a stale loadHistory
            // snapshot taken before the backend committed the queue row.
            messageStore.dispatch({ type: 'optimistic_remove', id: pendingId })
            addQueued(identity.currentSessionId.value, {
                queueId: pendingId,
                text: text || '',
                files: (files || []).map(f => typeof f === 'string' ? { path: f, isDir: false } : f),
                createdAt: new Date().toISOString(),
            })
            // The POST resolved with the row committed (queued=true), so from
            // this generation onward a queue snapshot that lacks this entry is
            // authoritative — its row drained/cancelled — and must drop it
            // rather than preserving it as an un-acked optimistic entry.
            markSendCommitted(pendingId)
            render.updateRenderedContents()
            stream.connectStream(identity.currentSessionId.value, { reuseExistingStreaming: true })
            // Proactively sync ACP state for the running session
            if (effectiveAgentId && agentsComposable.supportsACP(effectiveAgentId)) {
                populateACPStateFromCache(effectiveAgentId)
            }
            return
        }
        stream.connectStream(identity.currentSessionId.value)
        // After connecting stream, proactively sync ACP state (mode, thinking, commands)
        // from the server cache. For ACP agents, the backend caches mode state after
        // the first prompt, but the frontend's clearModeState() during session switch
        // may have cleared availableModes before the SSE mode_update event arrives.
        // This ensures mode/thinking chips appear immediately.
        if (effectiveAgentId && agentsComposable.supportsACP(effectiveAgentId)) {
            populateACPStateFromCache(effectiveAgentId)
        }
    } catch (err) {
        // Surface the failure FIRST so no later cleanup step can swallow the
        // user-visible toast. dispatch/disconnectStream/autoSpeech below are
        // best-effort; if any of them throws, the error would otherwise skip
        // straight to sendMessage's catch (which restores the input text) and
        // the "发送失败" toast would never appear.
        toast.show(t('toast.sendFailed'), { type: 'warning' })
        appLog.e(TAG, 'sendMessageNow failed', err)
        // Remove the optimistically pushed user message on failure — its POST
        // never committed, so the in-flight guard must also be released.
        untrackInFlightSend(pendingId)
        messageStore.dispatch({ type: 'optimistic_remove', id: pendingId })
        stream.disconnectStream()
        loading.value = false
        // Restore screen lock on send failure — output won't proceed
        autoSpeech.onOutputEndNoSpeech()
        // Clear session ID on error to prevent using invalid session
        if (err.msgKey === 'SessionBackendNotFound' || err.msgKey === 'SessionNotFound') {
            identity.currentSessionId.value = ''
        }
        // Re-throw so callers (sendMessage) can restore the input box — a
        // failed send must not silently swallow the user's typed text.
        throw err
    }
    return true
}

/**
 * 运行状态变化时重放一次消息：刚切到运行会话时订阅可能还没建好，卡片/节点
 * 气泡的 WS 事件会被丢掉。运行详情刷新是可靠信号，用它兜底（见本文件 workflowRun watch）。
 */
function onWorkflowRunStatusChanged() {
    void session.loadHistory(false, false, true)
    if (nodeViewActive.value) void loadNodeHistory()
}

/** 头部命令组点了暂停 / 继续 / 取消：立刻重拉一次运行详情（不等下一次推送）。 */
function onWorkflowFooterRefresh() {
    void reloadWorkflowRun(true)
    onWorkflowRunStatusChanged()
}

/**
 * 当前运行在等回答的节点：提问卡片的答案要喂回它（见 handleToolSendMessage）。
 * 口径与 workflowWaitingRow 同一份（runStages.waitingAnswerTargetOf）。
 */
function currentWorkflowAnswerTarget() {
    return waitingAnswerTargetOf(workflowRun.value)
}

/** Handle a tool-triggered message send (a tool renderer's action emits one).
 *  If the AI stream is still running, enqueues the message for delivery after stream ends. */
async function handleToolSendMessage(text) {
    if (!text) return
    // 只读壳（归档会话 / 任务执行会话）：没有输入栏也没有可写的会话，卡片里的
    // 「发送」不能真的落到队列里（scheduled 会话是 active 行，后端会放行）。
    if (isReadOnlySession.value) return
    // 工作流运行会话：提问卡片的答案不是聊天消息，必须送回引擎那一轮。
    // 返回 false 表示不是卡片答案，照常走下面的聊天发送。
    if (await routeWorkflowAskAnswer(text)) return
    if (loading.value) {
      // Shared with the normal input path: push an optimistic queue entry and
      // enqueue it. The backend's self-heal handles the session-ended race.
      // On failure, enqueueMessage already shows the toast and rolls back.
      try {
        await enqueueAndMaybeStart({
          sessionId: identity.currentSessionId.value,
          text,
          attachedFiles: [],
          pendingFiles: [],
          onPendingRendered: () => { render.updateRenderedContents(); scrollBottom(true) },
          enqueue: (sid, msg, attached, pending, qid) => manager.enqueueMessage(sid, msg, attached, pending, qid),
        })
      } catch {
        /* failure already surfaced by enqueueMessage */
      }
    } else {
      await sendMessage(text)
    }
}

/**
 * 工作流会话里把卡片答案送回引擎。返回 true 表示已由这条路径处理。
 *
 * 失败时把卡片恢复成可再答（同普通发送失败的处理），并提示一句——否则卡片
 * 已经锁死、用户不知道为什么运行还停在「等你回答」。
 */
async function routeWorkflowAskAnswer(text) {
    const target = resolveWorkflowAskTarget(isWorkflowSession.value, currentWorkflowAnswerTarget(), text)
    if (!target) return false
    try {
        await answerQuestion(target.runId, target.nodeId, normalizeAskAnswer(text))
        return true
    } catch (err) {
        appLog.w('ChatPanel', 'workflow answer failed', err)
        toast.show(t('workflow.ask.submitFailed'), { type: 'error', icon: 'error' })
        return false
    }
}

function scrollBottom(force = false) {
    messageListRef.value?.scrollToBottom(force)
}

/**
 * Consume a pending "open this message" request once its session is loaded.
 *
 * A quote's jump (or a session-search hit) may target a session that is not on
 * screen yet (and may be in another project), so the request is parked in
 * module state by the dispatcher and picked up here. It waits for the CURRENT
 * session to be the requested one before scrolling: acting earlier would search
 * the wrong session's message list and silently do nothing.
 *
 * The target is reached via `jumpToUserMessage`, NOT `scrollToMessage`: only the
 * former pages older history in until the message exists. A search hit routinely
 * points at a message far older than the loaded window (20 messages), where
 * `scrollToMessage` finds nothing and silently returns.
 *
 * `pendingMessageNavigation` is itself a watch source. The session may already
 * be open with the SAME message count when the request arrives (searching the
 * current session), so neither `currentSessionId` nor `messages.length` would
 * change and the request would sit parked until some unrelated arrival happened
 * to satisfy it — the reader's tap appearing to do nothing, then the view
 * jumping on its own later.
 */
watch(
    [
        () => identity.currentSessionId.value,
        () => messages.value.length,
        () => session.switching.value,
        () => (nodeViewActive.value ? (workflowNode.value?.sessionId || '') : ''),
        () => visibleMessages.value.length,
        pendingMessageNavigation,
    ],
    ([sid]) => {
        // 节点视图里当前看的是那条节点会话（隐藏行），不是运行会话：搜索命中
        // 节点会话里的消息时，pending 里挂的是节点会话 id，只有按它匹配才跳得
        // 过去。不在节点视图时退回运行会话 id（普通会话的路径不变）。
        const effectiveSid = nodeViewActive.value
            ? (workflowNode.value?.sessionId || '')
            : sid
        const decision = decidePendingNavigation(
            pendingMessageNavigation.value,
            effectiveSid,
            session.switching.value,
        )
        // Only the session identity gates consumption — the target message may
        // not be loaded yet, and jumpToUserMessage pages it in. A request that
        // still cannot be satisfied is reported so the reader is not left
        // staring at an unchanged view.
        if (decision.kind !== 'jump') return
        const req = { messageId: decision.messageId, source: decision.source }
        consumePendingMessageNavigation()
        // The list renders on the next tick; scroll after it exists.
        nextTick(async () => {
            let found
            try {
                found = await messageListRef.value?.jumpToUserMessage?.({ id: req.messageId })
            } catch (err) {
                // A throw inside the paging loop must not become an unhandled
                // rejection; treat it as "could not reach the target".
                appLog.w('ChatPanel', 'jump to message failed', err)
                found = false
            }
            if (found === false) {
                // The message is gone from the session (deleted, or the search
                // index is stale). Land at the bottom — the most recent content
                // — and say why, instead of leaving the viewport wherever it was.
                messageListRef.value?.scrollToBottom(true)
                // Quote and notification jumps share this channel, so the copy
                // must not claim a search happened for those sources.
                toast.show(
                    gt(jumpFailureMessageKey(req.source)),
                    { type: 'warning' },
                )
            }
        })
    },
    { immediate: true },
)

// Async render flush (throttled 300ms + rAF) grows the content height AFTER
// the initial scroll-to-bottom already ran. If the user has not scrolled away
// (shouldStayPinned — e.g. just switched into this session), re-pin so the list
// stays glued to the bottom. If the user scrolled away, nothing happens.
//
// NON-force on purpose: this is content growth, not a user action, so it must
// obey the same rules as the other streamed pins — in particular it must not
// cancel a wheel gesture that is still in flight (issue #632). `force` here
// bypassed the wheel/mouse gate and put the viewport back at the bottom
// mid-notch, so the "locked scroll" survived even after the gate was added.
function handleRenderFlush() {
    if (messageListRef.value?.shouldStayPinned?.()) scrollBottom(false)
}

async function handleLoadMore() {
    if (nodeViewActive.value) {
      await loadMoreNodeHistory()
      return
    }
    const el = messageListRef.value?.messagesRef
    if (!el) return
    const oldScrollHeight = el.scrollHeight
    const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight
    const wasAtBottom = distFromBottom < NEAR_BOTTOM_PX
    // When not at the bottom, anchor the viewport to the first visible message
    // instead of relying on the pure scrollHeight delta — prepended content plus
    // async growth (Mermaid, lazy original text) can shift the delta and drift
    // the view. Same anchoring idea as ChatMessageList's array-replacement watch.
    let anchorKey = ''
    let anchorOffset = 0
    if (!wasAtBottom) {
      const items = el.querySelectorAll('.chat-messages-list > .chat-message')
      const containerRect = el.getBoundingClientRect()
      for (const item of items) {
        const rect = item.getBoundingClientRect()
        if (rect.bottom > containerRect.top && rect.top < containerRect.bottom) {
          anchorKey = item.getAttribute('data-msg-key') || ''
          anchorOffset = rect.top - containerRect.top
          break
        }
      }
    }
    await session.loadMoreMessages()
    // Wait for DOM update + one frame for async rendering (Mermaid, KaTeX)
    await nextTick()
    await new Promise(resolve => requestAnimationFrame(resolve))
    if (wasAtBottom) {
      el.scrollTop = el.scrollHeight
      return
    }
    if (anchorKey) {
      const items = el.querySelectorAll('.chat-messages-list > .chat-message')
      for (const item of items) {
        if (item.getAttribute('data-msg-key') === anchorKey) {
          const rect = item.getBoundingClientRect()
          const containerRect = el.getBoundingClientRect()
          const desiredTop = containerRect.top + anchorOffset
          el.scrollTop += rect.top - desiredTop
          return
        }
      }
    }
    // Fallback: anchor message gone — scrollHeight delta
    const newScrollHeight = el.scrollHeight
    el.scrollTop = newScrollHeight - oldScrollHeight
}

/** Remove a queued message from the queue panel (backend DELETE + local drop). */
function handleRemovePending(queueId) {
    manager.handleRemovePending(queueId)
}

/** Single adaptive action on a queued entry. The backend capability decides
 *  what it does; the button label already told the user which, so here we only
 *  route to the matching endpoint. */
async function handlePendingAction(queueId, mode) {
    if (!queueId || pendingActionBusy.value) return
    pendingActionBusy.value = String(queueId)
    try {
        await manager.handlePendingAction(
            String(queueId),
            mode || (midTurnSupported.value ? 'insert' : 'interrupt'),
        )
    } finally {
        pendingActionBusy.value = ''
    }
}

/**
 * Open the edit sheet for a queued message.
 *
 * In-place editing (not "recall into the input box and resend"): the row keeps
 * its queue position, so a message that has been waiting fifteen minutes is
 * still next in line after the edit. The sheet is primed with the current text
 * and attachments; it saves through PATCH /api/ai/queue.
 */
function handleEditPending(queueId) {
    if (!queueId || editBusy.value) return
    const sessionId = identity.currentSessionId.value
    const entry = getQueue(sessionId).find(m => m.queueId === queueId)
    if (!entry) return
    // The session travels WITH the entry: it is what addresses the save, and it
    // is the only thing that keeps a draft valid if the view switches sessions.
    editEntry.value = { sessionId, entry }
}

/** Close the sheet. Ignored while a save is in flight (the draft must not be
 *  discarded mid-request; the caller closes it when the request settles). */
function closeEditPending() {
    if (editBusy.value) return
    editEntry.value = null
}

/**
 * Save the sheet's draft in place: text and, when it changed, attachments.
 *
 * `files` is only sent when the user actually changed the list. The endpoint
 * reads an absent key as "keep the stored attachments", so sending an unchanged
 * list would re-validate paths for no reason — and a file deleted from disk in
 * the meantime would then fail a text-only edit.
 */
async function handleEditSave({ text, files }) {
    const target = editEntry.value
    if (!target || editBusy.value) return
    // The session captured when the sheet opened, NOT the active one: the
    // queueId only exists in that session's queue, so re-reading the active
    // session after a switch would 409 and silently drop the edit.
    const { sessionId, entry } = target
    const textChanged = text !== entry.text.trim()
    // Compare by attachment IDENTITY, the same notion the send path dedupes by.
    // A structural (JSON) comparison reports a change for lists the backend
    // considers identical, which would re-send — and re-validate — attachments
    // the user never touched.
    const currentFiles = entry.files || []
    const filesChanged = files.length !== currentFiles.length
        || files.some((f, i) => fileEntryKey(f) !== fileEntryKey(currentFiles[i]))
    // Nothing to send: the sheet only allows an empty text when attachments
    // remain, and an unchanged draft is not an edit at all.
    if (!textChanged && !filesChanged) {
        editEntry.value = null
        return
    }

    editBusy.value = entry.queueId
    try {
        const ok = await manager.editQueuedMessage(entry.queueId, text, filesChanged ? files : undefined, sessionId)
        // Close on success. On failure, close only when the entry is gone (the
        // 409 path drops it and explains why); otherwise keep the sheet open
        // with the draft so the user can retry.
        if (ok || !getQueue(sessionId).some(m => m.queueId === entry.queueId)) {
            editEntry.value = null
        }
    } finally {
        // Guarded: a session switch clears editBusy while this request is in
        // flight, and an unconditional reset could clobber a newer save's state.
        if (editBusy.value === entry.queueId) editBusy.value = ''
    }
}

/** Merge every queued message of this session into one (queue-wide action). */
async function handleMergeQueue() {
    if (mergeBusy.value) return
    mergeBusy.value = true
    try {
        await manager.handleMergeQueue()
    } finally {
        mergeBusy.value = false
    }
}

/**
 * Apply the order the user dropped in the queue panel.
 *
 * The bar emits the WHOLE id list, so the request always describes a complete
 * order. The manager applies it locally right away (the card already shows it)
 * and rolls back if the server refuses because the queue changed mid-drag.
 */
function handleReorderQueue(orderedIds) {
    const sessionId = identity.currentSessionId.value
    if (!sessionId || !Array.isArray(orderedIds) || orderedIds.length < 2) return
    void manager.reorderQueuedMessages(sessionId, orderedIds.map(String))
}

function showMetadata(msg) {
    metadataModal.value.data = msg.metadata || {}
    metadataModal.value.backend = msg.backend || ''
    metadataModal.value.createdAt = msg.createdAt || ''
    metadataModal.value.relatedFile = (msg.files && msg.files.length > 0) ? msg.files[0].path || msg.files[0] : ''
    metadataModal.value.messageId = msg.id || null
    // Streaming/finalized placeholders don't carry a sessionId (created
    // client-side). Fall back to the current session so the detail modal
    // always shows one.
    metadataModal.value.sessionId = msg.sessionId || identity.currentSessionId.value || ''
    metadataModal.value.ftsIndexed = false
    metadataModal.value.vecIndexed = false
    metadataDrawer.open()

    // Async: fetch FTS/Vec index status from RAG store
    if (msg.id) {
      apiGet(`/api/rag/message-index-status?id=${msg.id}`).then((data) => {
        metadataModal.value.ftsIndexed = !!data.fts_indexed
        metadataModal.value.vecIndexed = !!data.vec_indexed
      }).catch(() => {
        // RAG not configured or message not found — leave as false
      })
    }
}

// Wire up WS event handler for session_update
const { onEvent } = useGlobalEvents()
const removeEventHandler = onEvent((event, data) => {
    if (event === 'session_update') {
        session.onSessionEvent(data)
    }
})

// Reload/reopen the current session from the ActionBar refresh button.
// Delegates to session.handleManualRefresh, which re-opens the current session:
// it CLEARS the message list and rebuilds it from the authoritative server
// state, then re-establishes the WS stream subscription — the same flow as
// switching to the session. Clearing first is what discards state the DB does
// not know about (a stale thinking block left by a dropped terminal event);
// an in-place reload merged the DB rows and kept it.
const refreshingSession = ref(false)
async function handleRefreshSession() {
  // 节点视图：刷新的是这条节点会话（重拉它自己的历史与状态）。
  if (nodeViewActive.value && workflowNode.value?.sessionId) {
    if (refreshingSession.value) return
    refreshingSession.value = true
    try {
      await loadNodeHistory()
      await loadNodeSessionState(workflowNode.value.sessionId)
    } finally {
      refreshingSession.value = false
    }
    return
  }
  if (refreshingSession.value || !identity.currentSessionId.value) return
  refreshingSession.value = true
  try {
    await session.handleManualRefresh()
  } catch (err) {
    appLog.w(TAG, 'failed to refresh session', err)
  } finally {
    refreshingSession.value = false
  }
}

// Reset a stuck ACP agent session: kill the connection so the next prompt
// starts a fresh agent session, then re-send the last user message to recover.
async function handleResetSession() {
    const sid = identity.currentSessionId.value
    if (!sid) return
    try {
        await apiPost('/api/ai/session/reset', { sessionId: sid })
        // Re-send the last persisted user message so the conversation continues
        // in the freshly-reset agent session.
        const lastUserMsg = [...messages.value].reverse().find(m => m.role === 'user')
        if (!lastUserMsg) return

        // Replay its ATTACHMENTS too, not just its text — see buildRetryPayload.
        // It reuses the normal send builder, so URL/quote/line-range routing is
        // identical to a first send. Returns null when there is nothing to send.
        const retry = buildRetryPayload(lastUserMsg.content, lastUserMsg.files)
        if (!retry) return
        // The session has ALREADY been reset by the POST above, so a silent
        // no-op here would leave the user with a killed session and no message
        // on screen, wondering what happened.
        if (await sendMessageNow(retry.text, retry.filePaths, retry.allFiles) === false) {
          toast.show(t('chat.contentBlocks.resetSessionBlocked'), { icon: 'warning', type: 'info' })
        }
    } catch {
        toast.show(t('chat.contentBlocks.resetSessionFailed'), { type: 'warning' })
    }
}

// Resume a session from RAG search results (direct event, no detail drawer)
async function handleResumeSession({ sessionId, sessionTitle }) {
    if (!sessionId) return
    const confirmed = await dialog.confirm(
        t('chat.contentBlocks.ragResumeConfirm', { title: sessionTitle || t('chat.contentBlocks.ragUntitled') }),
        { title: t('chat.contentBlocks.ragResume'), confirmText: t('common.confirm') }
    )
    if (!confirmed) return
    try {
        const resp = await fetch('/api/ai/session/resume', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ session_id: sessionId }),
        })
        if (!resp.ok) {
            const data = await resp.json().catch(() => ({}))
            toast.show(data.error || t('chat.contentBlocks.ragResumeFailed'), { type: 'warning' })
            return
        }
        await session.switchSession(sessionId)
    } catch {
        toast.show(t('chat.contentBlocks.ragResumeFailed'), { type: 'warning' })
    }
}

// Desktop: Ctrl+Left/Right to switch sessions (always enabled, independent of
// swipeSession toggle). The mapping is "→ = next row down the session list,
// ← = previous row", matching the swipe gesture and the list's own order.
function handleCtrlArrowSessionSwitch(e) {
  if (!props.keyboardActive) return
  const tag = e.target?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  if (e.target?.closest?.('.terminal-panel')) return
  if (!(e.ctrlKey || e.metaKey)) return
  if (e.key === 'ArrowLeft') {
    e.preventDefault()
    swipeSession.swipeToPrev()
  } else if (e.key === 'ArrowRight') {
    e.preventDefault()
    swipeSession.swipeToNext()
  }
}

// Desktop: Ctrl+U/Cmd+U to jump to the next unread session
function handleJumpUnread(e) {
  if (!props.keyboardActive) return
  const tag = e.target?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  if (e.target?.closest?.('.terminal-panel')) return
  if (!(e.ctrlKey || e.metaKey)) return
  if (e.key !== 'u' && e.key !== 'U') return
  e.preventDefault()
  swipeSession.jumpToNextUnread().then(target => {
    if (!target) toast.show(t('chat.shortcutJumpUnread.none'), { icon: 'inbox', type: 'info', duration: 2500 })
  })
}

// Desktop: Ctrl+K/Cmd+K to open the global session list drawer
function handleOpenSessionList(e) {
  if (!props.keyboardActive) return
  const tag = e.target?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  if (e.target?.closest?.('.terminal-panel')) return
  if (!(e.ctrlKey || e.metaKey)) return
  if (e.key !== 'k' && e.key !== 'K') return
  e.preventDefault()
  identity.openSessionTab()
}

// Desktop: Ctrl+Delete to archive current session
function handleDeleteKey(e) {
  if (!props.keyboardActive) return
  if (e.key !== 'Delete' || !(e.ctrlKey || e.metaKey)) return
  inputBarRef.value?.handleArchive()
}

// Start one-time session load when component mounts
onMounted(() => {
    // Request notification permission on mount
    notification.requestPermission().catch(err => {
        appLog.w(TAG, 'Failed to request notification permission:', err)
    })

    session.loadSessionsOnce()
    window.addEventListener('clawbench-reconnect', session.handleWsReconnect)
    document.addEventListener('keydown', handleCtrlArrowSessionSwitch)
    document.addEventListener('keydown', handleJumpUnread)
    document.addEventListener('keydown', handleOpenSessionList)
    document.addEventListener('keydown', handleDeleteKey)
    nextTick(() => observeComposer())
})

// Cleanup preview URLs on unmount
onUnmounted(() => {
    removeEventHandler()
    cleanupPreviewUrls()
    stream.disconnectStream()
    // A fork/sync in flight outlives this component (the request keeps running),
    // so stop the ticker and drop the sticky toast rather than leaving an
    // orphaned interval updating a toast that no longer belongs to a panel.
    stopBusy()
    // Clear tool update debounce timers
    for (const timer of toolUpdateFetchDebounce.values()) clearTimeout(timer)
    toolUpdateFetchDebounce.clear()
    window.removeEventListener('clawbench-reconnect', session.handleWsReconnect)
    document.removeEventListener('keydown', handleCtrlArrowSessionSwitch)
    document.removeEventListener('keydown', handleJumpUnread)
    document.removeEventListener('keydown', handleOpenSessionList)
    document.removeEventListener('keydown', handleDeleteKey)
    session.removeForegroundReadListener()
    notification.closeAll()
    composerObserver?.disconnect()
    composerObserver = null
})

// Forward ChatMessageList's savePositionNow so App.vue can save the current
// session's reading position BEFORE resetIdentity() clears currentSessionId
// during a hot project switch (after the clear neither the session-switch
// watcher nor onBeforeUnmount can read the id anymore).
defineExpose({
    savePositionNow: () => messageListRef.value?.savePositionNow(),
    getChatSnapshot: () => ({
      sessionId: identity.currentSessionId.value,
      messages: messages.value,
      hasMore: session.hasMore.value,
      oldestLoadedId: session.oldestLoadedId.value,
    }),
})
</script>

<style scoped>
.chat-panel-content {
  position: relative;
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  /* ── The chat pane is a size query container ──
     The wide layout is not a breakpoint on the VIEWPORT: it depends on how much
     room the CHAT PANE got, which the split view hands out independently of the
     window. Everything that changes shape when the pane outgrows the reading
     measure (the assistant bubble gains corners, the composer becomes a dock
     island) is therefore written as `@container chat-pane (…)` in the component
     that owns the box, with the threshold `calc(60rem + 1px)` — 60rem IS
     `--chat-content-max-width` (900 design px, since `--dp` is 1rem/15), so the
     shape flips exactly when the gutter stops being zero. A px threshold would
     stop tracking the UI scale.
     Guarded by __tests__/chatContentMeasure.css.test.ts.

     `inline-size` (not `size`): the panel's HEIGHT must stay driven by its flex
     parent, and size containment would zero it out.

     Interplay with the app-mode `contain: paint` below, measured in all three
     engines: `container-type` on its own does NOT make an element the
     containing block for `position: fixed` descendants, and adding it next to
     `contain: paint` changes nothing (the paint containment already did that).
     So the table copy menu's placement is exactly as before — and it is placed
     by runtime measurement anyway (utils/fixedPosition.ts). */
  container-type: inline-size;
  container-name: chat-pane;
}

/* ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
   ⚠️  THE ONLY COMPOSITING BOUNDARY IN THE CHAT TREE (native hosts)
   ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
   Android WebView's compositor has a bug: when a composited LAYER changes
   size, it redraws the old texture stretched into the delta instead of
   repainting that strip. Every ghost this project has chased for weeks —
   phantom metadata text on another message, the dock's orange disc in the
   gap above the composer, a 9px `--bg-tertiary` band and a 4px squashed
   copy of the meta bar under a finished reply's action bar — was the same
   failure: some element that resizes at turn end had been promoted to its
   own layer by a `will-change`/`backdrop-filter` fix.

   The durable fix is structural, not another per-element patch:
   **exactly one layer boundary per stable-size container, zero inside it.**

   This panel is that boundary. Its height is the pane's height and does not
   change when a reply finishes, the meta bar appears, a tool card expands or
   the "all messages loaded" hint leaves — so its layer never resizes on the
   code path that triggers the bug. Everything inside it (message rows, meta
   bars, tool cards, the scroller) must stay uncomposited: their heights are
   exactly what changes at turn end, and a composited one reproduces the bug.

   `contain: paint` additionally bounds the panel's painting to its own box,
   so nothing inside can bleed into the dock/composer area.

   Scoped to [data-webview-mode], which is set on the Android WebView ONLY
   (`isAppMode` also covers the Electron desktop shell — see WEBVIEW_MODE_ATTR
   in composables/useAppMode.ts). Desktop engines have no such compositor bug,
   and a permanent layer there costs subpixel text antialiasing while turning
   the whole scroller into one giant composited layer whose paint chunks can be
   reused at the wrong offset.

   Guarded by web/src/components/chat/__tests__/chatCompositingBoundary.css.test.ts
   ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ */
:root[data-webview-mode] .chat-panel-content {
  will-change: transform;
  contain: paint;
}

/* ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
   Breathing room above the stacked cards (plan / team / queued)

   The scroller's own bottom padding is --space-6 (12px) while two messages
   are separated by the list's --space-8 (20px) gap, so the first card ended
   up CLOSER to the last bubble than two bubbles are to each other — it read
   as glued to the message area. --space-4 on top restores the 20px rhythm
   (12 + 8) without touching the scroller, whose padding is symmetric with
   its top edge.

   Only the FIRST visible card gets it. The cards carry a bottom margin
   (`margin: 0 var(--chat-content-card-gutter) var(--space-4)`, guarded by
   chatContentMeasure.css.test.ts) and this column is a flex container, so
   margins never collapse — giving every card a top margin would double the
   gap between two stacked cards from 8px to 16px.

   `div.` is load-bearing: the child's own scoped `.plan-panel` rule has the
   same class-level weight, so without the extra type selector which rule
   wins would depend on stylesheet order.
   ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ */
/* 聊天栏里的运行快照视图：复用工作流画布的整块壳，撑满聊天面板（画布自己
   管头部 / 画布 / 右侧面板，这里只给它一份可伸缩的高度）。 */
.chat-wf-snapshot {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.chat-panel-content > div.plan-panel,
.chat-panel-content > div.team-panel,
.chat-panel-content > div.member-panel,
.chat-panel-content > div.queued-bar {
  margin-top: var(--space-4);
}

.chat-panel-content > .plan-panel ~ div.team-panel,
.chat-panel-content > .plan-panel ~ div.member-panel,
.chat-panel-content > .plan-panel ~ div.queued-bar,
.chat-panel-content > .team-panel ~ div.member-panel,
.chat-panel-content > .team-panel ~ div.queued-bar,
.chat-panel-content > .member-panel ~ div.queued-bar {
  margin-top: 0;
}

/* Session swipe indicator — floats at top of message area */
.session-switch-indicator {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-5) var(--space-8) var(--space-4);
  background: var(--bg-primary);
  color: var(--text-primary);
  border-radius: calc(24 * var(--dp));
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  letter-spacing: calc(0.3 * var(--dp));
  position: absolute;
  top: calc(48 * var(--dp));
  left: 0;
  right: 0;
  width: fit-content;
  justify-content: center;
  z-index: 10;
  max-width: calc(260 * var(--dp));
  margin: 0 auto;
  border: 1px solid var(--border-color);
  box-shadow: var(--shadow-md);
}

/* Position indicator — row 2 */
.session-indicator-position {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}

/* Dots bar (<=15 sessions) */
.session-dots {
  display: flex;
  align-items: center;
  gap: calc(6 * var(--dp));
}

.session-dot {
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: var(--text-hint);
  transition: all var(--duration-base) ease-out;
}

.session-dot.active {
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  background: var(--accent-color);
}

/* Capsule progress bar (>15 sessions) */
.session-capsule {
  display: flex;
  align-items: center;
}

.session-capsule-track {
  width: calc(100 * var(--dp));
  height: calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: var(--text-hint);
  position: relative;
}

.session-capsule-slider {
  position: absolute;
  top: 0;
  height: calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: var(--accent-color);
  transition: left var(--duration-slow) ease-out;
}

/* Numeric label */
.session-position-count {
  font-size: var(--font-size-xs);
  color: var(--text-hint);
  white-space: nowrap;
  min-width: calc(24 * var(--dp));
  text-align: center;
}

.session-switch-indicator.left {
  animation: indicator-slide-left 0.3s cubic-bezier(0.34, 1.56, 0.64, 1);
}

.session-switch-indicator.right {
  animation: indicator-slide-right 0.3s cubic-bezier(0.34, 1.56, 0.64, 1);
}

@keyframes indicator-slide-left {
  from {
    opacity: 0;
    transform: translateX(calc(30 * var(--dp))) scale(0.9);
  }
  to {
    opacity: 1;
    transform: scale(1);
  }
}

@keyframes indicator-slide-right {
  from {
    opacity: 0;
    transform: translateX(calc(-30 * var(--dp))) scale(0.9);
  }
  to {
    opacity: 1;
    transform: scale(1);
  }
}

.session-indicator-enter-active {
  transition: opacity var(--duration-base) ease-out;
}

.session-indicator-leave-active {
  transition: opacity var(--duration-slow) ease-in, transform var(--duration-slow) ease-in;
}

.session-indicator-enter-from {
  opacity: 0;
}

.session-indicator-leave-to {
  opacity: 0;
  transform: scale(0.95);
}

/* ── First-handshake wait ──
   A MASK over the pane, not a replacement inside it.

   Everything under it keeps its exact geometry: the transcript, the header, the
   composer. That matters because the wait ends seconds later — if the waiting
   state had its own layout, the pane would reflow the moment it lifted, and the
   same session would look different before and after its first handshake.

   It blocks POINTER events too, so the lock is not merely advisory: the masked
   area cannot be clicked through to a composer, a queue row or a message
   action while the model list is still unknown. `effectiveInputDisabled` remains
   the source of truth for keyboard/voice paths, which a mask cannot reach. */
.model-init-mask {
  position: absolute;
  inset: 0;
  z-index: 30;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: calc(24 * var(--dp));
  /* Tinted rather than fully opaque: the conversation underneath stays legible,
     so the user can read where they are while they wait.
     NO backdrop-filter here — the chat pane is the app's one compositing
     boundary, and a blur inside it produces GPU ghosting on Android WebView
     (guarded by chatCompositingBoundary.css.test.ts). A denser tint does the
     same job without leaving the boundary. */
  background: color-mix(in srgb, var(--bg-primary) 88%, transparent);
}

.model-init-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: calc(14 * var(--dp));
  max-width: calc(320 * var(--dp));
  padding: calc(24 * var(--dp)) calc(28 * var(--dp));
  border-radius: calc(14 * var(--dp));
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  box-shadow: var(--shadow-lg, 0 8px 24px rgba(0, 0, 0, 0.12));
  text-align: center;
}

.model-init-title {
  font-size: var(--font-size-md);
  font-weight: 600;
  color: var(--text-primary);
}

.model-init-desc {
  font-size: var(--font-size-sm);
  line-height: 1.55;
  color: var(--text-secondary);
}

/* The ring is the shared .li-spinner INSIDE LoadingIndicator, so a plain
   descendant selector would compile to `.li-spinner[data-v-…]` and never match
   (the child's inner node carries only the child's scope id). :deep is required. */
.model-init-card :deep(.li-spinner) {
  --li-track-color: var(--border-color);
}

/* No reduced-motion opt-out here, on purpose.

   This used to freeze the ring under `prefers-reduced-motion: reduce` ("an
   endless rotation is exactly what that preference exists to stop"), which made
   this the ONE ring in the app that stopped: the shared .li-spinner has no such
   branch, RefreshButton and the running comet are WAAPI-driven (the API never
   consults the preference), so everywhere else it keeps turning. The result was
   a ring that read as frozen — reported as "this one doesn't move".

   The rotation is not decoration: it is the only channel that separates "the
   agent is still starting" from "it hung", which is the entire point of this
   mask. That is the design guide's stated exception (opt out only where the
   motion carries no information), and the same conclusion the session status
   slot reached — see the long comment in SessionList.vue. The wait is still
   bounded by MODEL_INIT_MAX_WAIT_MS, so a moving ring cannot strand anyone
   either. */

/* ── Sync failure notice ──
   Sits in the same slot as RetryNotice (above the queue, never inside the
   transcript). A banner rather than a mask: the composer is usable by the time
   this appears, so it must not cover the pane. The agent's own words are the
   only line the user can act on, so they get the readable text colour while the
   heading stays muted. */
.model-init-error {
  display: flex;
  align-items: flex-start;
  gap: calc(10 * var(--dp));
  /* Same slot and same centring as RetryNotice: the shared card gutter keeps
     the banner's edges on the message column's vertical lines in the wide
     layout instead of running the full pane width. */
  margin: calc(8 * var(--dp)) var(--chat-content-card-gutter) var(--space-3);
  padding: calc(11 * var(--dp)) calc(12 * var(--dp)) calc(11 * var(--dp)) calc(13 * var(--dp));
  border-radius: calc(10 * var(--dp));
  border: 1px solid color-mix(in srgb, var(--color-yellow) 35%, var(--border-color));
  background: color-mix(in srgb, var(--color-yellow) 8%, var(--bg-secondary));
  flex: 0 0 auto;
}

.model-init-error-mark {
  flex: 0 0 auto;
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  margin-top: calc(1 * var(--dp));
  border-radius: 50%;
  background: color-mix(in srgb, var(--color-yellow) 18%, transparent);
  color: var(--color-yellow);
  font-size: var(--font-size-2xs);
  font-weight: 700;
  line-height: calc(16 * var(--dp));
  text-align: center;
}

.model-init-error-body {
  min-width: 0;
  flex: 1 1 auto;
}

.model-init-error-title {
  font-size: var(--font-size-sm);
  font-weight: 600;
  color: var(--text-primary);
}

/* The agent's verbatim reason: monospaced-free, but selectable and allowed to
   wrap — it often contains a command the user needs to copy.
   `overflow-wrap` rather than `word-break: break-word`, which stylelint reports
   as deprecated and which also breaks CJK wrapping rules. */
.model-init-error-desc {
  margin-top: calc(3 * var(--dp));
  font-size: var(--font-size-sm);
  line-height: 1.5;
  color: var(--text-secondary);
  overflow-wrap: anywhere;
  user-select: text;
}

/* The backend-declared sign-in instruction. Primary text, because this is the
   line the user can act on; the raw agent error above stays secondary. */
.model-init-login-hint {
  margin-top: calc(6 * var(--dp));
  font-size: var(--font-size-sm);
  line-height: 1.5;
  color: var(--text-primary);
  overflow-wrap: anywhere;
  user-select: text;
}

.model-init-error-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin-top: calc(8 * var(--dp));
}

/* The shared buttons' margins are for a horizontal error card; here they sit
   under the text, so drop the indent without restyling the buttons themselves. */
.model-init-error-actions :deep(.warning-qr-btn),
.model-init-error-actions :deep(.warning-login-actions) {
  margin-left: 0;
}

.model-init-error-close {
  flex: 0 0 auto;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  padding: 0;
  border: none;
  border-radius: calc(6 * var(--dp));
  background: transparent;
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: 1;
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base);
}

@media (hover: hover) {
  .model-init-error-close:hover {
    background: var(--bg-hover, rgba(0, 0, 0, 0.06));
    color: var(--text-primary);
  }
}

.model-init-error-close:active {
  opacity: 0.7;
}

</style>

<style>
/* Tool call empty state — unscoped so it works inside v-html */
.tool-call-loading {
  display: flex;
  justify-content: center;
  padding: calc(24 * var(--dp));
}
/* The spinner is the shared global .li-spinner (css/components.css) at the
   component's md tier. It has to be a real element rather than an ::after here
   because the ring is one implementation shared with the injected mermaid /
   code-preview / localhost callers. */
.tool-call-loading .li-spinner {
  --li-size: calc(20 * var(--dp));
  /* Kept from the pre-unification implementation, which spun at 0.6s. */
  --li-duration: 0.6s;
}
.tool-call-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-8) var(--space-6);
  color: var(--text-muted, #9ca3af);
}
.tool-call-empty-msg {
  font-size: var(--font-size-md);
  font-style: italic;
}
.tool-call-retry-btn {
  font-size: var(--font-size-sm);
  padding: var(--space-2) var(--space-6);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color, #e5e7eb);
  background: var(--bg-secondary, #f3f4f6);
  color: var(--text-secondary, #6b7280);
  cursor: pointer;
  transition: all var(--duration-base);
}
@media (hover: hover) {
  .tool-call-retry-btn:hover {
    background: var(--bg-tertiary, #e5e7eb);
    color: var(--text-primary, #111827);
  }
}
</style>
