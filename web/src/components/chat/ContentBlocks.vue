<template>
  <div class="content-blocks" :class="{ 'content-blocks-nested': nested }" ref="contentRootRef">
    <!-- Original content mode -->
    <template v-for="{ block, bi, kind, group, liveThinking, itemKey } in renderItems" :key="itemKey">
      <!-- Compact tool calls: one row replaces a whole run of tool pills.
           Clicking it unfolds the run in place — the member blocks then render
           through the exact same branches as before, so nothing else changes. -->
      <div
        v-if="kind === 'group' && group"
        class="chat-tool-group chat-run-group"
        :class="{ 'is-open': isToolGroupOpen(group), 'is-thinking-live': !isToolGroupOpen(group) && !!liveThinking }"
        data-tool-group="1"
        :data-tool-count="group.toolCount"
        :data-thinking-count="group.thinkingCount"
        :data-tool-failed="group.failedCount"
      >
        <!-- The row IS the control that unfolds the run, so it has to be one to
             a keyboard and a screen reader, not only to a mouse. Same recipe as
             the sub-agent pill's toggle: a real role, a tab stop, an
             `aria-expanded` that follows the body, and Enter/Space. Without a
             focusable row, a run left folded by the "收起工具调用" preference could
             not be opened at all without a pointer (the bottom collapse button
             only exists once the body is already mounted). -->
        <div
          class="chat-tool-call chat-tool-group-strip chat-run-head"
          :class="{ done: !isGroupRunning(group) }"
          :data-category="groupHead(group).category"
          role="button"
          tabindex="0"
          :aria-expanded="isToolGroupOpen(group)"
          :aria-label="toolGroupAriaLabel(group)"
          @click.stop="toggleToolGroup(group)"
          @keydown.enter.space.prevent="toggleToolGroup(group)"
        >
          <!-- Two shapes share this row.
               While a tool runs the row IS that tool's pill: its glyph, its name,
               its summary — plus "第 N 步" in the tail, so a long run still says
               where it is. Between steps only a thought is live, and the row IS
               that chip (brain + 深度思考).
               Once settled (or unfolded) the header is a static summary: the
               generic stack glyph (the run mixes categories) and "已完成 N 步",
               like a sub-agent row. Thoughts are not counted — they are not
               steps the reader tracks, and the chips themselves are one click
               away in the body. -->
          <component :is="groupHead(group).icon" :size="12" class="tool-icon" />
          <!-- One rolling label for both shapes, so the switch from the last
               step's name to "N 步" rolls instead of snapping. -->
          <RollingText class="tool-name" :text="groupHead(group).title" />
          <!-- The running step's own summary; once the run settles, the last
               step's — a folded run must still say WHAT it did, otherwise the
               row is a bare count. Nothing while unfolded (the body lists every
               step) or while only a thought runs (it has no summary). -->
          <RollingText v-if="groupHead(group).detail" class="tool-summary" :text="groupHead(group).detail" />
          <!-- Everything from the cancelled marker to the chevron is one block
               pinned to the right edge. Grouping it is what keeps the row
               aligned in every state: while only a thinking chip runs there is
               no summary and no status icon, and a flat row left the chevron
               stranded next to the text. -->
          <span class="chat-tool-group-tail">
            <!-- The run swallowed the message's last block, and that block is a
                 thinking chip: its own cancelled/stopped marker is not rendered,
                 so this row has to carry it or the turn looks like it just ended.
                 Only while folded — the opened body renders the chip's own one. -->
            <span v-if="!isToolGroupOpen(group) && groupHidesTailThinking(group) && cancelled" class="chat-cancelled-mark-inline">{{ t('chat.contentBlocks.cancelled') }}</span>
            <span v-else-if="!isToolGroupOpen(group) && groupHidesTailThinking(group) && stopped && !cancelled" class="chat-cancelled-mark-inline">{{ t('chat.contentBlocks.stopped') }}</span>
            <!-- Where the run is: left of the ring, so the two read as one
               status ("第 3 步 · 转圈"). Only while a TOOL runs — a live thought
               has no step number. -->
            <span v-if="group.runningIndex" class="tool-group-step">{{ t('chat.contentBlocks.toolGroupStepIndex', { count: group.runningIndex }) }}</span>
            <!-- Failure / interruption first, then the ring: a step that already
                 failed does not become "running again" just because later steps
                 are still in flight, and while the run is live the verdict was
                 previously swallowed by the spinner branch — the number vanished
                 exactly when the user was watching the run. Both can be true at
                 once (2 failures so far, step 4 spinning), so they sit side by
                 side instead of in one v-if/v-else chain.
                 A failure or an interruption carries its own count instead of a
                 sentence ("2 次失败"): the glyph already says what happened, so
                 the number is all that is missing.
                 The count is ALWAYS shown, "×1" included: the badge counts what
                 failed inside the run, so a bare glyph left "1 个失败" and
                 "全跑了但都失败" looking identical. The single-count case drops the
                 × 's left margin instead, so the glyph + "×1" still read as one
                 compact badge rather than two separate marks. -->
            <span
              v-if="group.failedCount > 0"
              class="tool-group-verdict tool-group-failed"
              :title="t('chat.contentBlocks.toolGroupFailed', { count: group.failedCount })"
            >
              <XCircle :size="14" color="#ef4444" class="tool-error-icon" />
              <span class="verdict-x" :class="{ 'verdict-x-one': group.failedCount === 1 }">×</span>
              <span class="verdict-n">{{ group.failedCount }}</span>
            </span>
            <span
              v-else-if="(group.interruptedCount || 0) > 0"
              class="tool-group-verdict tool-group-interrupted"
              :title="t('chat.contentBlocks.toolGroupInterrupted', { count: group.interruptedCount })"
            >
              <CircleSlash :size="14" color="#f59e0b" class="tool-warn" />
              <span class="verdict-x" :class="{ 'verdict-x-one': group.interruptedCount === 1 }">×</span>
              <span class="verdict-n">{{ group.interruptedCount }}</span>
            </span>
            <!-- Running: the ring sits in the same right-hand slot as every
                 other verdict, so the row's left and right edges stay put as it
                 moves between running and settled. -->
            <LoadingIndicator v-if="isGroupRunning(group) && !group.runningQueued" class="tool-spinner" size="sm" inline />
            <!-- Waiting its turn in a sequential batch: same slot, no ring. -->
            <Clock v-else-if="isGroupRunning(group)" :size="14" class="tool-queued-icon" :title="t('chat.contentBlocks.toolQueued')" />
            <CheckCircle2 v-else-if="group.failedCount === 0 && !(group.interruptedCount || 0)" :size="14" color="#22c55e" class="tool-check" />
            <!-- The chevron is always there, running or settled: the row is
                 unfoldable at any time, so the affordance must not flicker in
                 and out as steps start and finish. -->
            <ChevronUp v-if="isToolGroupOpen(group)" :size="12" class="tool-group-chevron" />
            <ChevronDown v-else :size="12" class="tool-group-chevron" />
          </span>
        </div>
        <!-- A live thought inside a folded run streams its reasoning right
             under the row. The row already IS that chip's header (brain +
             深度思考 + ring), so only the content is added here — reusing the
             chip's own content wrapper/scroll so it looks and follows exactly
             like a standalone streaming thought. The chevron above still
             unfolds the WHOLE run (the tools too). -->
        <div
          v-if="!isToolGroupOpen(group) && liveThinking"
          class="chat-thinking thinking-streaming chat-tool-group-live-thinking"
        >
          <div class="thinking-content-wrapper thinking-content-open">
            <div
              class="thinking-inline-content"
              :ref="(el) => setThinkingInlineRef('tg-live-' + liveThinking!.bi, el)"
              @scroll="handleThinkingInlineScroll('tg-live-' + liveThinking!.bi, $event)"
              v-html="getThinkingHtml(liveThinking!.bi, liveThinking!.block)"
            ></div>
          </div>
        </div>
        <!-- The run's content is rendered by a nested ContentBlocks instance,
             exactly like a sub-agent group: one real container, so the rail is a
             single border instead of per-row segments stitched together. -->
        <!-- The wrapper is always in the DOM and the body folds with a grid
             0fr↔1fr transition, exactly like a sub-agent group — so opening AND
             closing both animate. The members themselves are mounted on first
             open and kept: unmounting on collapse would make the body vanish
             instantly instead of folding. A never-opened run pays nothing. -->
        <div class="chat-run-body-wrapper" :class="{ 'chat-run-body-open': isToolGroupOpen(group) }">
          <div class="chat-run-body">
            <template v-if="isToolGroupMounted(group)">
              <ContentBlocks
                :blocks="groupMembers(group)"
                :root-blocks="rootBlocksResolved"
                :nested="true"
                :disable-tool-groups="true"
                :msg-id="props.msgId"
                :msg-index="props.msgIndex"
                :session-id="props.sessionId"
                :expanded-tools="props.expandedTools"
                :block-tasks="props.blockTasks"
                :block-ask-questions="props.blockAskQuestions"
                :streaming="props.streaming"
                :started-at="props.startedAt"
                :cancelled="props.cancelled"
                :render-text-block="props.renderTextBlock"
                :format-tool-input="props.formatToolInput"
                :tool-call-summary="props.toolCallSummary"
                :truncate="props.truncate"
                :get-agent-backend="props.getAgentBackend"
                :get-agent-name="props.getAgentName"
                :get-agent-avatar="props.getAgentAvatar"
                :static-block-cache="props.staticBlockCache"
                :active="props.active"
                :read-only="props.readOnly"
                :role="props.role"
                @toggle-tool="$emit('toggle-tool', $event)"
                @show-tool-detail="$emit('show-tool-detail', $event)"
                @task-card-click="$emit('task-card-click', $event)"
                @send-message="(text, cardKey) => $emit('send-message', text, cardKey)"
                @render-flush="$emit('render-flush')"
                @resume-session="$emit('resume-session', $event)"
                @reset-session="$emit('reset-session', $event)"
              />
              <button
                v-if="isToolGroupOpen(group)"
                type="button"
                class="chat-run-footer"
                :aria-label="t('chat.contentBlocks.toolGroupCollapse')"
                @click.stop="toggleToolGroup(group)"
              >
                <ChevronUp :size="12" />
                <span>{{ t('chat.contentBlocks.toolGroupCollapse') }}</span>
              </button>
            </template>
          </div>
        </div>
      </div>
      <!-- Sub-agent child blocks are rendered nested under their parent Agent
           block below; skip them in the flat stream. Children always arrive
           AFTER their parent (the parent id is known when they are emitted), so
           this branch never flips mid-stream for a live block. -->
      <template v-else-if="isChildBlock(block)"></template>
      <!-- Member fallback group: this block's parent Agent card is not in this
           message, so the member's output groups under a synthetic header at
           its first block instead of interleaving with the lead's. -->
      <div v-else-if="memberGroupNameForAnchor(block)" class="subagent-group member-group" :class="{ 'subagent-group-open': isMemberGroupOpen(memberGroupNameForAnchor(block)) }" :style="memberGroupAccentStyle(memberGroupNameForAnchor(block))">
        <div :ref="(el) => setMemberPillRef(memberGroupKey(memberGroupNameForAnchor(block)), el)" class="chat-tool-call chat-run-head" :class="{ done: !memberGroupStreaming(memberGroupNameForAnchor(block)), 'chat-tool-call-group': true, 'chat-tool-call-group-open': isMemberGroupOpen(memberGroupNameForAnchor(block)) }" data-category="agent" :data-member-name="memberGroupNameForAnchor(block)" :style="memberGroupPillStyle(memberGroupNameForAnchor(block))" @click.stop="toggleMemberGroup(memberGroupNameForAnchor(block))">
          <Users :size="12" class="tool-icon" />
          <span class="tool-name">{{ memberGroupNameForAnchor(block) }}</span>
          <RollingText v-if="memberFallbackStepCount(memberGroupNameForAnchor(block)) > 0" class="subagent-group-count" :text="t('chat.contentBlocks.subagentSteps', { count: memberFallbackStepCount(memberGroupNameForAnchor(block)) })" />
          <LoadingIndicator v-if="memberGroupStreaming(memberGroupNameForAnchor(block))" class="tool-spinner" size="sm" inline />
          <CheckCircle2 v-else :size="14" color="#22c55e" class="tool-check" />
          <button
            type="button"
            class="subagent-group-toggle"
            :aria-expanded="isMemberGroupOpen(memberGroupNameForAnchor(block))"
            :aria-label="isMemberGroupOpen(memberGroupNameForAnchor(block)) ? t('chat.contentBlocks.subagentCollapse') : t('chat.contentBlocks.subagentExpand')"
            :title="isMemberGroupOpen(memberGroupNameForAnchor(block)) ? t('chat.contentBlocks.subagentCollapse') : t('chat.contentBlocks.subagentExpand')"
            @click.stop="toggleMemberGroup(memberGroupNameForAnchor(block))"
          >
            <ChevronUp v-if="isMemberGroupOpen(memberGroupNameForAnchor(block))" :size="12" />
            <ChevronDown v-else :size="12" />
          </button>
        </div>
        <div class="subagent-group-body-wrapper" :class="{ 'subagent-group-body-open': isMemberGroupOpen(memberGroupNameForAnchor(block)) }">
          <div class="subagent-group-body">
            <ContentBlocks
              v-if="isMemberGroupMounted(memberGroupNameForAnchor(block))"
              :blocks="memberFallbackBlocks[memberGroupNameForAnchor(block)] || []"
              :root-blocks="rootBlocksResolved"
              :nested="true"
              :msg-id="props.msgId"
              :msg-index="props.msgIndex"
              :session-id="props.sessionId"
              :expanded-tools="props.expandedTools"
              :block-tasks="props.blockTasks"
              :block-ask-questions="props.blockAskQuestions"
              :streaming="props.streaming"
              :started-at="props.startedAt"
              :cancelled="props.cancelled"
              :render-text-block="props.renderTextBlock"
              :format-tool-input="props.formatToolInput"
              :tool-call-summary="props.toolCallSummary"
              :truncate="props.truncate"
              :get-agent-backend="props.getAgentBackend"
              :get-agent-name="props.getAgentName"
              :get-agent-avatar="props.getAgentAvatar"
              :static-block-cache="props.staticBlockCache"
              :active="props.active"
              :read-only="props.readOnly"
              :role="props.role"
              @toggle-tool="$emit('toggle-tool', $event)"
              @show-tool-detail="forwardSubagentToolDetail"
              @task-card-click="$emit('task-card-click', $event)"
              @send-message="(text, cardKey) => $emit('send-message', text, cardKey)"
              @render-flush="$emit('render-flush')"
              @resume-session="$emit('resume-session', $event)"
              @reset-session="$emit('reset-session', $event)"
            />
            <button
              v-if="isMemberGroupOpen(memberGroupNameForAnchor(block))"
              type="button"
              class="subagent-group-footer"
              @click.stop="toggleMemberGroup(memberGroupNameForAnchor(block))"
            >
              <ChevronUp :size="12" />
              <span>{{ t('chat.contentBlocks.subagentCollapse') }}</span>
            </button>
          </div>
        </div>
      </div>
      <template v-else-if="isMemberGroupChild(block)"></template>
      <!-- Thinking block: streaming or expanded shows inline content, collapsed shows clickable chip -->
      <div v-else-if="block.type === 'thinking'"
        :ref="(el) => setThinkingRef(stableBlockKey(bi, block), el)"
        class="chat-thinking"
        :class="{
          'thinking-streaming': isThinkingStreaming(block),
          'thinking-expanded-done': isThinkingExpandedDone(block, bi),
          'thinking-collapsed': isThinkingCollapsed(block, bi),
          'thinking-collapsing': !!collapsingThinking[stableBlockKey(bi, block)],
          'thinking-expanding': !!expandingThinking[stableBlockKey(bi, block)],
        }"
      >
        <div class="thinking-header" @click.stop="handleThinkingClick(block, bi)">
          <Brain :size="12" class="thinking-icon" />
          <span class="thinking-label">{{ t('chat.message.deepThinking') }}</span>
          <!-- Status indicators: right-aligned, same pattern as tool_use -->
          <LoadingIndicator v-if="isThinkingStreaming(block)" class="thinking-spinner" size="sm" inline />
          <!-- Cancelled marker: show inline in thinking header when this is the last block and message was cancelled.
               Prevents the cancelled mark from being visually hidden/trapped under the collapsed thinking chip. -->
          <span v-else-if="isLastBlock(bi) && cancelled" class="chat-cancelled-mark-inline">{{ t('chat.contentBlocks.cancelled') }}</span>
          <ChevronUp v-else-if="isThinkingExpandedDone(block, bi) || expandingThinking[stableBlockKey(bi, block)]" :size="12" class="thinking-chevron" />
          <ChevronDown v-else :size="12" class="thinking-chevron" />
        </div>
        <!-- Content wrapper: CSS grid 0fr/1fr transition for smooth expand/collapse -->
        <div class="thinking-content-wrapper"
          :class="{
            'thinking-content-open': isThinkingStreaming(block) || isThinkingExpandedDone(block, bi) || !!expandingThinking[stableBlockKey(bi, block)],
          }"
        >
          <div
            class="thinking-inline-content"
            :ref="(el) => setThinkingInlineRef(stableBlockKey(bi, block), el)"
            @scroll="handleThinkingInlineScroll(stableBlockKey(bi, block), $event)"
            v-html="getThinkingHtml(bi, block)"
          ></div>
        </div>
      </div>
      <!-- Card block: a card the model wrote as a `cb-card` fence, rendered by
           the app that declared it — or by the platform's own built-in card.
           Either the inline host (title bar + body) or, when the declaration
           asks for `expand`, one pill whose body opens in the detail drawer —
           the same two shapes a tool call has. -->
      <template v-else-if="block.type === 'card'">
        <div v-if="isExpandCard(block)" class="chat-tool-call chat-run-head" :data-category="getToolIcon(block.name).category" :data-card-tag="block.name" :data-session-id="sessionId" @click.stop="openCardDetail(block, bi)">
          <component :is="cardPillIcon(block)" :size="12" class="tool-icon" />
          <span class="tool-name">{{ cardPillTitle(block) }}</span>
          <span v-if="cardPillSummary(block)" class="tool-summary">{{ cardPillSummary(block) }}</span>
          <CheckCircle2 :size="14" color="#22c55e" class="tool-check" />
        </div>
        <CardHost v-else :block="block" :session-id="sessionId" :read-only="readOnly" :task-entry="cardTaskEntry(bi)" :get-agent-backend="getAgentBackend" :get-agent-name="getAgentName" :get-agent-avatar="getAgentAvatar" @task-card-click="$emit('task-card-click', $event)" @open-app="$emit('open-app', $event)" />
      </template>
      <!-- Tool use block -->
      <template v-else-if="block.type === 'tool_use'">
        <!-- Ask card absorbed into the merged card rendered at the anchor block -->
        <template v-if="isSuppressedAskCard(bi)"></template>
        <!-- Inline-declared tools: unified interactive card (status strip + body
             in one box). Either a built-in declaration (AskUserQuestion /
             PermissionApproval — drawn as HTML) or an app's `toolRenderers[]`
             entry that asked for `inline` (its body is the app's module). A
             permission request that has already been answered (approved or
             denied) drops to the normal pill below — it needs no buttons and
             should read like any other tool call.

             `inline` is the DECLARATION's presentation, not a name list: the
             single resolution entry in utils/renderers.ts is the only place
             that says how a tool appears (design: 「呈现方式」「解析与优先级」). -->
        <div v-else-if="isInlinePresentationTool(block.name) && !isPermissionResolved(block)" class="tool-detail chat-inline-card" :class="!block.done ? 'is-pending' : ''" :data-tool-name="block.name" :data-category="getToolIcon(block.name).category" :data-session-id="sessionId" :data-tool-call-id="block.id" @click="handleToolDetailClick" @input="handleToolDetailInput" @keydown="handleToolDetailKeydown">
          <div class="chat-card-strip" @click.stop="handleToolClick(block, key(bi), absIdx(bi))">
            <component :is="getToolIcon(block.name).icon" :size="12" class="tool-icon" />
            <span class="tool-name">{{ unifiedCardTitle(block.name, block.input, block.display_name) }}</span>
            <!-- 来源可见（设计：界面第 2 条）：应用声明的渲染标明出处，内置的不加。 -->
            <span v-if="appToolRender(block)" class="tool-render-source-badge">{{ t('chat.cards.fromApp', { app: appToolRender(block)!.app }) }}</span>
            <span v-if="cardSummary(block)" class="tool-summary">{{ cardSummary(block) }}</span>
            <!-- Pending spinner: only meaningful when the tool is actually answerable.
                 Malformed AskUserQuestion input (no valid questions) can never be answered,
                 so it renders as a done card with an invalid-format notice instead. -->
            <LoadingIndicator v-if="askCardPending(bi, block)" class="tool-spinner" size="sm" inline />
            <!-- Done with error: red X -->
            <XCircle v-else-if="block.status === 'error'" :size="14" color="#ef4444" class="tool-error-icon" />
            <!-- Done (success or unknown): green check -->
            <CheckCircle2 v-else :size="14" color="#22c55e" class="tool-check" />
          </div>
          <div class="chat-card-body">
            <!-- Built-in declarations and app modules both mount through the
                 one host. A merged ask card feeds its synthetic question list
                 through the same path. Read-only share pages keep the string
                 fallback (they mount no modules). -->
            <ToolRenderHost
              v-if="!readOnly && toolBodyRender(block)"
              :key="toolBodyRender(block)!.binding"
              :render="toolBodyRender(block)!"
              :item="toolRenderItem(block, bi)"
              :fallback-html="inlineToolFallbackHtml(block, bi)"
              @open-app="$emit('open-app', $event)"
            />
            <div v-else v-html="inlineToolFallbackHtml(block, bi)"></div>
          </div>
        </div>
        <template v-else>
          <div :ref="(el) => setSubagentPillRef(subagentGroupKey(bi, block), el)" class="chat-tool-call chat-run-head" :class="{ done: block.done, 'chat-tool-call-group': hasSubagentGroup(block), 'chat-tool-call-group-open': hasSubagentGroup(block) && isSubagentGroupOpen(bi, block) }" :data-category="getToolIcon(block.name).category" :data-permission-result="permissionResult(block) || undefined" :style="memberPillStyle(block)" @click.stop="handleToolClick(block, key(bi), absIdx(bi))">
            <!-- A team member's card wears the team glyph, exactly like the
                 member fallback group header below. Two paths render the same
                 member, so they must look identical: before this, the card
                 showed the generic Agent/Bot icon while the post-interruption
                 group showed Users, and the same member changed face depending
                 on whether its parent card was still resolvable. -->
            <Users v-if="isAgentCardWithMembers(block)" :size="12" class="tool-icon" />
            <component v-else :is="getToolIcon(block.name).icon" :size="12" class="tool-icon" />
            <span class="tool-name">{{ isAgentCardWithMembers(block) ? agentPillTitle(block) : toolDisplayName(block.name, block.input, block.display_name) }}</span>
            <!-- 来源可见：这一行的正文由某个应用的模块画，标明出处（内置的不加）。 -->
            <span v-if="appToolRender(block)" class="tool-render-source-badge">{{ t('chat.cards.fromApp', { app: appToolRender(block)!.app }) }}</span>
            <span v-if="pillSummary(block)" class="tool-summary">{{ pillSummary(block) }}</span>
            <!-- Answered permission: an explicit allowed / rejected badge, so the
                 two read differently at a glance and without relying on hue. -->
            <span v-if="permissionResultLabel(block)" class="permission-pill-result" :class="'is-' + permissionResult(block)">{{ permissionResultLabel(block) }}</span>
            <!-- Sub-agent: step count + expand/collapse toggle live IN the pill,
                 so the Agent call and its sub-agent work are one row instead of
                 two stacked bars showing the same name. -->
            <template v-if="hasSubagentGroup(block)">
              <RollingText v-if="subagentStepCount(block.id) > 0" class="subagent-group-count" :text="t('chat.contentBlocks.subagentSteps', { count: subagentStepCount(block.id) })" />
              <LoadingIndicator v-if="isSubagentStreaming(block)" class="tool-spinner" size="sm" inline />
              <XCircle v-else-if="block.status === 'error'" :size="14" color="#ef4444" class="tool-error-icon" />
              <CircleSlash v-else-if="isToolInterrupted(block)" :size="14" color="#f59e0b" class="tool-interrupted-icon" :title="t('chat.contentBlocks.toolInterrupted')" />
              <CheckCircle2 v-else :size="14" color="#22c55e" class="tool-check" />
              <button
                type="button"
                class="subagent-group-toggle"
                :aria-expanded="isSubagentGroupOpen(bi, block)"
                :aria-label="isSubagentGroupOpen(bi, block) ? t('chat.contentBlocks.subagentCollapse') : t('chat.contentBlocks.subagentExpand')"
                :title="isSubagentGroupOpen(bi, block) ? t('chat.contentBlocks.subagentCollapse') : t('chat.contentBlocks.subagentExpand')"
                @click.stop="toggleSubagentGroup(bi, block)"
              >
                <ChevronUp v-if="isSubagentGroupOpen(bi, block)" :size="12" />
                <ChevronDown v-else :size="12" />
              </button>
            </template>
            <template v-else>
              <!-- Loading: spinner — unless the call is only QUEUED (announced,
                   waiting for an earlier call of the same batch). A ring there
                   claimed it was running, so a sequential batch showed several
                   rings while one command ran. -->
              <LoadingIndicator v-if="!block.done && !block.queued" class="tool-spinner" size="sm" inline />
              <Clock v-else-if="!block.done" :size="14" class="tool-queued-icon" :title="t('chat.contentBlocks.toolQueued')" />
              <!-- Done with error: red X -->
              <XCircle v-else-if="block.status === 'error'" :size="14" color="#ef4444" class="tool-error-icon" />
              <!-- Closed without a result (turn cancelled / agent crash / stall):
                   neither success nor error. -->
              <CircleSlash v-else-if="isToolInterrupted(block)" :size="14" color="#f59e0b" class="tool-interrupted-icon" :title="t('chat.contentBlocks.toolInterrupted')" />
              <!-- Done (success or unknown): green check -->
              <CheckCircle2 v-else :size="14" color="#22c55e" class="tool-check" />
            </template>
          </div>
          <!-- All auto-expand tools render as unified cards above, so this
               branch only sees click-to-open pills (opens the detail drawer). -->
        </template>
        <!-- Sub-agent group body: nested thinking/text/tool_use produced by the
             sub-agent this Agent call spawned, rendered by a recursive
             ContentBlocks instance so they get the exact same styles (thinking
             callout/pill, tool pills) as top-level content. The recursive
             subtree is mounted lazily on first open: a never-opened group (e.g.
             a collapsed 4558-block sub-agent) pays no component/index cost. -->
        <!-- The accent is set on the GROUP, not only on the pill: the expanded
             body is a child of this element, so a pill-only custom property
             never reaches it and the body keeps .subagent-group's default
             pink. The member fallback group below sets it here for exactly that
             reason — both paths must paint the same member the same colour. -->
        <div v-if="hasSubagentGroup(block)" class="subagent-group" :class="{ 'subagent-group-open': isSubagentGroupOpen(bi, block) }" :style="memberAccentStyle(block)">
          <div class="subagent-group-body-wrapper" :class="{ 'subagent-group-body-open': isSubagentGroupOpen(bi, block) }">
            <div class="subagent-group-body">
              <ContentBlocks
                v-if="isSubagentGroupMounted(bi, block)"
                :blocks="childBlocksOf(block.id)"
                :root-blocks="rootBlocksResolved"
                :nested="true"
                :msg-id="props.msgId"
                :msg-index="props.msgIndex"
                :session-id="props.sessionId"
                :expanded-tools="props.expandedTools"
                :block-tasks="props.blockTasks"
                :block-ask-questions="props.blockAskQuestions"
                :streaming="props.streaming"
                :started-at="props.startedAt"
                :cancelled="props.cancelled"
                :render-text-block="props.renderTextBlock"
                :format-tool-input="props.formatToolInput"
                :tool-call-summary="props.toolCallSummary"
                :truncate="props.truncate"
                :get-agent-backend="props.getAgentBackend"
                :get-agent-name="props.getAgentName"
                :get-agent-avatar="props.getAgentAvatar"
                :static-block-cache="props.staticBlockCache"
                :active="props.active"
                :read-only="props.readOnly"
                :role="props.role"
                @toggle-tool="$emit('toggle-tool', $event)"
                @show-tool-detail="forwardSubagentToolDetail"
                @task-card-click="$emit('task-card-click', $event)"
                @send-message="(text, cardKey) => $emit('send-message', text, cardKey)"
                @render-flush="$emit('render-flush')"
                @resume-session="$emit('resume-session', $event)"
                @reset-session="$emit('reset-session', $event)"
              />
              <!-- Footer: a bottom affordance to collapse the group (the pill
                   chevron also toggles, but after scrolling a long sub-agent
                   trace the bottom is the natural place to close it). -->
              <button
                v-if="isSubagentGroupOpen(bi, block)"
                type="button"
                class="subagent-group-footer"
                @click.stop="toggleSubagentGroup(bi, block)"
              >
                <ChevronUp :size="12" />
                <span>{{ t('chat.contentBlocks.subagentCollapse') }}</span>
              </button>
            </div>
          </div>
        </div>
      </template>
      <!-- Error block -->
      <div v-else-if="block.type === 'error'" class="chat-error-card">
        <AlertTriangle :size="14" class="error-icon" />
        <span class="error-text">{{ getWarningText(block) }}<span v-if="block.login_hint" class="error-login-hint">{{ block.login_hint }}</span></span>
        <span v-if="errorSourceLabel(block)" class="error-source-chip" :class="'src-' + (block.error_source || '')">{{ errorSourceLabel(block) }}</span>
        <LoginCommandButton v-if="block.login_cmd" :command="block.login_cmd" :read-only="readOnly" />
        <LoginQRButton v-if="block.login_qr && block.backend && !readOnly" :backend="block.backend" />
        <!-- 同上：只读宿主没有 reset-session 监听者，按钮必须一起藏掉 -->
        <button v-else-if="isResetableReason(block.reason) && !isGroupSession && !readOnly" class="warning-reset-btn" @click.stop="$emit('reset-session', { reason: block.reason })">
          {{ t('chat.contentBlocks.resetSession') }}
        </button>
      </div>
      <!-- Warning block: severe (disconnect/timeout/restart) renders as error-level red -->
      <div v-else-if="block.type === 'warning' && isSevereWarning(block)" class="chat-error-card">
        <AlertTriangle :size="14" class="error-icon" />
        <span class="error-text">{{ getWarningText(block) }}<span v-if="block.login_hint" class="error-login-hint">{{ block.login_hint }}</span></span>
        <span v-if="errorSourceLabel(block)" class="error-source-chip" :class="'src-' + (block.error_source || '')">{{ errorSourceLabel(block) }}</span>
        <LoginCommandButton v-if="block.login_cmd" :command="block.login_cmd" :read-only="readOnly" />
        <LoginQRButton v-if="block.login_qr && block.backend && !readOnly" :backend="block.backend" />
        <!-- 同上：只读宿主没有 reset-session 监听者，按钮必须一起藏掉 -->
        <button v-else-if="isResetableReason(block.reason) && !isGroupSession && !readOnly" class="warning-reset-btn" @click.stop="$emit('reset-session', { reason: block.reason })">
          {{ t('chat.contentBlocks.resetSession') }}
        </button>
      </div>
      <!-- Warning block: normal (parse errors, stderr) renders as amber -->
      <div v-else-if="block.type === 'warning'" class="chat-warning-card">
        <AlertCircle :size="14" class="warning-icon" />
        <span class="warning-text">{{ getWarningText(block) }}<span v-if="block.login_hint" class="error-login-hint">{{ block.login_hint }}</span></span>
        <span v-if="errorSourceLabel(block)" class="error-source-chip" :class="'src-' + (block.error_source || '')">{{ errorSourceLabel(block) }}</span>
        <button v-if="block.reason === 'restart' && !readOnly" class="warning-continue-btn" @click.stop="$emit('send-message', t('chat.contentBlocks.continue'))">
          {{ t('chat.contentBlocks.continue') }}
        </button>
        <LoginCommandButton v-if="block.login_cmd" :command="block.login_cmd" :read-only="readOnly" />
        <LoginQRButton v-if="block.login_qr && block.backend && !readOnly" :backend="block.backend" />
        <!-- 同上：只读宿主没有 reset-session 监听者，按钮必须一起藏掉 -->
        <button v-else-if="isResetableReason(block.reason) && !isGroupSession && !readOnly" class="warning-reset-btn" @click.stop="$emit('reset-session', { reason: block.reason })">
          {{ t('chat.contentBlocks.resetSession') }}
        </button>
      </div>
      <!-- Task cards used to be a text branch here (a regex over the block text).
           They are `card` blocks now, rendered by CardHost above. Old
           `<scheduled-task id="42" />` tags left in stored messages get no
           special treatment: they stay plain text (and the sanitizer strips the
           unknown tag), see the plan's 「老消息：一律不管」. -->
      <!-- Ask question card (from <clawbench-ask-question> tag in text) — must come before generic text block.
           The card renders whenever the block's own text parses into questions,
           so it does not depend on the blockAskQuestions side table (which
           loadHistory clears and a static-cache hit never refills). -->
      <template v-else-if="block.type === 'text' && (textAskQuestions(bi, block).length > 0 || detectAskQuestionInText(block))">
        <!-- Surrounding text (with ask-question tag stripped) -->
        <div v-if="getBlockHtml(bi, block)" v-html="getBlockHtml(bi, block)"></div>
        <template v-if="textAskQuestions(bi, block).length > 0 && !isSuppressedAskCard(bi)">
          <div class="tool-detail chat-inline-card done" data-category="ask" data-tool-name="AskUserQuestion" @click="handleToolDetailClick" @input="handleToolDetailInput" @keydown="handleToolDetailKeydown">
            <div class="chat-card-strip" @click.stop="$emit('toggle-tool', key(bi))">
              <component :is="getToolIcon('AskUserQuestion').icon" :size="12" class="tool-icon" />
              <span class="tool-name">{{ t('tool.askUser.name') }}</span>
              <span class="tool-summary">{{ askQuestionSummary({ questions: textAskQuestions(bi, block) }) }}</span>
              <CheckCircle2 :size="14" color="#f59e0b" class="tool-warn" />
            </div>
            <div class="chat-card-body">
              <!-- Merged card: one body holding every question in the message. -->
              <div v-if="isMergedAskAnchor(bi)" v-html="formatToolInput({ questions: mergedAskQuestions }, 'AskUserQuestion', { askKey: mergedAskKey(bi) })"></div>
              <div v-else v-html="formatToolInput({ questions: textAskQuestions(bi, block) }, 'AskUserQuestion', { askKey: askKeyForTextBlock(bi) })"></div>
            </div>
          </div>
        </template>
      </template>

      <!-- Text block with slash command badge (agent /command).
           USER MESSAGES ONLY: the badge means "this is what the user sent as a
           command". An assistant reply starting with "/tmp 已 100% 满…" (a
           sentence beginning with a path) or "#1 …" would otherwise lose its
           Markdown rendering and show a bogus "/tmp" / "#1" command chip. -->
      <template v-else-if="block.type === 'text' && isUserMessage && extractSlashCommand(block.text || '')">
        <span class="slash-command-badge">
          <Bot :size="12" class="command-badge-icon" />
          {{ extractSlashCommand(block.text)!.command }}
        </span>
        <span v-if="extractSlashCommand(block.text)!.rest.trim()" class="at-command-rest">{{ extractSlashCommand(block.text)!.rest.trim() }}</span>
      </template>
      <!-- Text block with an explicit "#skill" reference badge. Same shape as the
           slash badge; the Sparkles icon distinguishes it. User messages only —
           same reason as the slash badge (a reply starting with "#1" or "## 结论"
           is prose, not a skill reference). -->
      <template v-else-if="block.type === 'text' && isUserMessage && extractSkillCommand(block.text || '')">
        <span class="slash-command-badge skill-command-badge">
          <Sparkles :size="12" class="command-badge-icon" />
          {{ '#' + extractSkillCommand(block.text)!.name }}
        </span>
        <span v-if="extractSkillCommand(block.text)!.rest.trim()" class="at-command-rest">{{ extractSkillCommand(block.text)!.rest.trim() }}</span>
      </template>
      <!-- Text block: streaming uses throttled render to avoid UI freeze -->
      <!-- 数字表换成 DataTable（和 CSV 预览同一个控件），其余 HTML 原样渲染 -->
      <RichTextBlock v-else-if="block.type === 'text'" :html="getBlockHtml(bi, block)" :streaming="streaming" />
    </template>
    <!-- Loading dots while AI is still streaming (not when cancelled) -->
    <div v-if="!nested && streaming && !cancelled" class="streaming-status">
      <div class="placeholder-dots"><span></span><span></span><span></span></div>
      <span class="streaming-elapsed" role="timer">{{ elapsedLabel }}</span>
    </div>

  </div>
</template>

<script setup lang="ts">
/* eslint-disable @typescript-eslint/no-explicit-any -- defineProps runtime declarations require any for complex prop types */
import { ref, shallowRef, watch, onUnmounted, computed, onMounted, onUpdated, reactive, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import i18n from '@/i18n'
import { handleToolAction, updateAskSubmitState, classifyAskQuestionsInput, restoreAskStatesInContainer, handleAskSupplementaryInput, handleAskSubmitShortcut } from '@/utils/renderToolDetail.ts'
import { askCardKey } from '@/utils/askQuestionState.ts'
import { detectAskQuestion } from '@/utils/streamPerf.ts'
import { askItemsToInputMap } from '@/utils/askQuestion.ts'
import { cardIconFor, getToolIcon, toolDisplayName } from '@/utils/icons'
import { loadRenderers, renderersEpoch, renderersLoaded, resolveCardDecl, resolveToolRender } from '@/utils/renderers'
import type { ToolRenderCtx } from '@/utils/renderModuleTypes'
import { backgroundTaskLabels } from '@/utils/backgroundTaskLabels'
import { toolCardSummary } from '@/utils/toolCardSummary'
import { teamMemberColorVar } from '@/utils/teamMemberColor'
import { Brain, ChevronDown, ChevronUp, AlertCircle, AlertTriangle, XCircle, CheckCircle2, CircleSlash, Bot, Sparkles, Users, Layers, Clock } from 'lucide-vue-next'
import RichTextBlock from '@/components/chat/RichTextBlock.vue'
import CardHost from '@/components/chat/CardHost.vue'
import ToolRenderHost from '@/components/chat/ToolRenderHost.vue'
import LoginCommandButton from '@/components/chat/LoginCommandButton.vue'
import LoginQRButton from '@/components/chat/LoginQRButton.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import RollingText from '@/components/common/RollingText.vue'
import { renderMarkdownHtml, renderMermaidInElement } from '@/composables/useMarkdownRenderer.ts'
import { store } from '@/stores/app.ts'
import { ensureToolCallDetail, getToolCallDetail, toolCallDetailKey } from '@/composables/useToolCallDetail.ts'
import { appLog } from '@/utils/appLog'
import { StreamFrameScheduler } from '@/utils/streamFrameScheduler'
import { useThinkingContent } from '@/composables/useThinkingContent.ts'
import { thinkingRenderSource } from '@/utils/chatStreamUtils.ts'
import { thinkingAutoLoadIds, type ThinkingAutoLoadBlock } from '@/utils/thinkingAutoLoad'
import { isThinkingUserAwayFromBottom } from '@/utils/thinkingScroll'
import { verifyFilePaths, invalidateNegativePathCache } from '@/composables/useFilePathAnnotation.ts'
import { verifyCommitHashes } from '@/composables/useCommitHashAnnotation.ts'
import { blockWrapVersion } from '@/utils/blockWrapPref.ts'
import { buildToolCallGroups, type ToolCallGroup } from '@/utils/toolCallGroups'
import { isToolInterrupted } from '@/utils/toolStatus'
import { localConfig } from '@/composables/useSettingsConfig'
import { recordSlowOp } from '@/utils/jankMonitor.ts'
// Footer pill buttons (.fbtn) — the PermissionApproval card buttons share this
// language, so the styles must be present wherever the chat surfaces render.
import '@/assets/modal-footer-btn.css'
import {
  isSevereWarning,
  getWarningText as getWarningTextUtil,
  getErrorSourceLabel,
  askQuestionSummary as askQuestionSummaryUtil,
  extractAskQuestions,
  blockKey,
  blockTaskKey as blockTaskKeyUtil,
  extractSlashCommand,
  extractSkillCommand,
} from '@/utils/contentBlocks.ts'

const TAG = 'ContentBlocks'

const { t } = useI18n()

/** Card summary with the background-task label applied (see toolCardSummary). */
function cardSummary(block: any): string {
  return toolCardSummary(block, props.toolCallSummary, backgroundTaskLabelByCallId.value)
}

/**
 * The pill's one-line summary.
 *
 * While a tool is still running its latest output line rides along after the
 * usual summary, so a three-minute build shows movement instead of a frozen
 * row. One span (not two) keeps the existing ellipsis behaviour: on a narrow
 * screen the tail is what gets cut, and the command — the stable part — stays
 * readable. The full log is one click away in the drawer.
 */
function pillSummary(block: any): string {
  const base = cardSummary(block)
  const tail = runningTail(block)
  if (!tail) return base
  return base ? `${base} · ${tail}` : tail
}

/** Last non-empty line of a running tool's output, or '' when there is none. */
function runningTail(block: any): string {
  if (!block || block.done !== false) return ''
  const output = String(block.output || '').replace(/\s+$/, '')
  if (!output) return ''
  const lines = output.split('\n')
  const last = (lines[lines.length - 1] || '').trim()
  return last.length > 120 ? `${last.slice(0, 120)}…` : last
}

const thinkingContent = useThinkingContent()

/**
 * Current UI locale, read from the global i18n instance rather than
 * `useI18n()`'s `locale` ref.
 *
 * The annotators bake translated labels into the cached HTML via `gt()`, which
 * resolves against `i18n.global.locale` — so that is the value the cache key
 * must track. Taking `locale` out of `useI18n()` instead would add a separate
 * reactivity subscription on this component and measurably perturb the
 * streaming render path (two streaming-cost tests regressed).
 */
function i18nGlobalLocale(): string {
  return String(i18n.global.locale.value)
}

/**
 * Rendering inputs that are NOT captured by (msgId, blockIdx, text) but DO
 * change the rendered HTML, and so must participate in the cache key:
 *
 *   - `projectRoot`: the path annotators resolve every detected path relative
 *     to it, so the same block renders a different `data-file-path` under a
 *     different project (or worktree) root.
 *   - `locale`: the annotators bake translated labels into the HTML
 *     (`gt('chat.attach.openFile')` in useFilePathAnnotation, `gt('common.copy')`
 *     in useCodeBlockHeader), and switching language is live — no reload.
 *
 * This is read inside `getBlockHtml`, i.e. during render, which is what makes
 * it a reactive dependency: when either input changes, Vue re-runs the render
 * and the lookup below misses (the key changed) instead of serving stale HTML.
 * Merely clearing the cache on change is NOT enough — a cache hit returns
 * before `renderTextBlock` runs, so the render effect would hold no dependency
 * on the input and the DOM would keep the previous project's annotations.
 */
const cacheScope = computed(() =>
  `${store.state.projectRoot}\u0000${i18nGlobalLocale()}\u0000${blockWrapVersion.value}`,
)

// Inline-presented tools: the body is drawn by the tool call's renderer (a
// built-in declaration such as AskUserQuestion / PermissionApproval, or an app's
// `toolRenderers[]` module that asked for `inline`), and the module reads the
// call's input/output from `ctx.item`. Content blocks in the browser are slim —
// they carry identity/status only — so the detail comes from the ONE loader
// (useToolCallDetail), which the platform asks for at the two moments that
// matter: when the block appears without its input, and (forced) the moment it
// turns done.
//
// Why the moment matters: asking only when a component happened to mount left
// an inline tool card showing its "no output" empty state for the rest of the
// turn, and the detail only appeared after the next message rebuilt the list.
const inlineWasRunning = new Set<string>()
/**
 * Whether this inline tool block still needs its detail record.
 *
 * Interactive platform cards keep their whole payload on the block by contract
 * (AskUserQuestion / PermissionApproval survive slim serialization with `input`
 * inline, and their outcome — "Approved" / "Cancelled" — is settled locally), so
 * they never need the record. Everything else does when the block carries no
 * input, which is exactly the slim shape.
 */
function needsToolDetail(block: any): boolean {
  const name = String(block?.name || '')
  if (isAskQuestion(name) || isPermissionApproval(name)) return false
  const input = block?.input
  return !(input && typeof input === 'object' && Object.keys(input).length > 0)
}
function ensureInlineToolDetails(): void {
  if (props.readOnly) return
  const msgId = props.msgId
  if (msgId === '' || msgId === undefined || msgId === null) return
  for (const block of props.blocks) {
    if (!block || block.type !== 'tool_use' || !block.id) continue
    if (!isInlinePresentationTool(block.name || '')) continue
    if (!needsToolDetail(block)) continue
    const key = toolCallDetailKey(msgId, block.id)
    if (!block.done) {
      // Still running: a first load may return partial output; remember that so
      // the completion below refreshes it instead of trusting the half copy.
      inlineWasRunning.add(key)
      void ensureToolCallDetail({ msgId, toolId: block.id, sessionId: props.sessionId })
      continue
    }
    const stale = inlineWasRunning.delete(key)
    void ensureToolCallDetail({ msgId, toolId: block.id, sessionId: props.sessionId, force: stale })
  }
}
onMounted(() => {
  // The card declarations say how a card appears; without them an `expand`
  // card cannot even be recognised as one (its host is not mounted in the
  // pill case, so nothing else would fetch the list).
  if (!renderersLoaded()) loadRendererDecls()
  ensureInlineToolDetails()
})
// Installing or removing an app changes the declarations: reload them so a card
// that just became `expand` (or lost its module) re-renders in place.
watch(renderersEpoch, () => {
  loadRendererDecls()
  ensureInlineToolDetails()
})

// Re-export utility functions with i18n context bound
function getWarningText(block: any) { return getWarningTextUtil(block, t) }
function errorSourceLabel(block: any) { return getErrorSourceLabel(block, t) }

/** Reasons that indicate a stuck/broken agent session — showing a "reset session"
 *  button lets the user recycle the agent connection and recover.
 *  User-initiated cancels (user_cancel/context_cancel) are excluded. */
// `auth_required` is deliberately absent. The agent refused because nobody is
// signed in; recycling the connection (what this button does) cannot sign the
// user in, and the backend excludes it from the retryable reasons for the same
// reason. That banner gets a "copy the login command" action instead (see
// LoginCommandButton), driven by the structured `login_cmd` field.
// `stalled` is included: the watchdog ended the turn early with the turn budget
// untouched, so recycling the connection and retrying is exactly the fix.
const RESETABLE_REASONS = new Set(['empty', 'agent_no_run', 'agent_init_timeout', 'request_failed', 'refused', 'backend_exit', 'timeout', 'stalled', 'parse_error', 'panic', 'disconnect'])
function isResetableReason(reason: string | undefined): boolean {
  return !!reason && RESETABLE_REASONS.has(reason)
}
function askQuestionSummary(input: any) { return askQuestionSummaryUtil(input) }

// A card's declaration decides how it appears (`inline` body vs. `expand` pill)
// and what its shell says (icon, title). That list is runtime data — installing
// or removing an app changes it — so reading the cache is not reactive on its
// own; this tick is bumped when the list arrives or is reloaded.
const renderersTick = ref(0)
function loadRendererDecls(): void {
  void loadRenderers().then(() => {
    renderersTick.value++
    // The declarations decide which tools are `inline` at all: until they land
    // an app-declared inline tool is indistinguishable from a plain pill, so
    // the detail trigger has to run again now that it knows.
    ensureInlineToolDetails()
  })
}

/** The card declaration in force for this block (an app's, else the platform's). */
function cardDeclFor(block: any) {
  void renderersTick.value
  return resolveCardDecl(String(block?.name || ''))
}

/**
 * Whether this card is declared to appear as a pill whose body opens in the
 * detail drawer. A share page mounts no modules and has no session to act
 * against, so there the stored fallback text stays — exactly as before.
 */
function isExpandCard(block: any): boolean {
  if (props.readOnly) return false
  return cardDeclFor(block)?.presentation === 'expand'
}

function cardPillTitle(block: any): string {
  return cardDeclFor(block)?.title || String(block?.name || '')
}

function cardPillIcon(block: any) {
  return cardIconFor(cardDeclFor(block)?.icon)
}

/** The card's one line: the text every card block already carries. */
function cardPillSummary(block: any): string {
  return String(block?.summary || block?.text || '')
}

/**
 * Open the drawer for a card declared `expand`. The drawer's body mounts the
 * card module (CardHost in body-only mode) and its header draws the shell, so
 * nothing but the block and the chat helpers it may need travels with it.
 */
function openCardDetail(block: any, bi: number): void {
  emit('show-tool-detail', {
    name: block.name,
    summary: cardPillSummary(block),
    display_name: cardDeclFor(block)?.title || '',
    done: true,
    status: '',
    msgId: props.msgId,
    blockIdx: absIdx(bi),
    card: {
      block,
      sessionId: props.sessionId,
      taskEntry: cardTaskEntry(bi),
      icon: cardDeclFor(block)?.icon || '',
      getAgentBackend: props.getAgentBackend,
      getAgentName: props.getAgentName,
      getAgentAvatar: props.getAgentAvatar,
    },
  })
}

/** True when the tool is AskUserQuestion (case-insensitive). */
function isAskQuestion(name: string) {
  return (name || '').toLowerCase() === 'askuserquestion'
}

/** True when this ask block is a LIVE ACP elicitation (the agent is blocked on
 *  the answer). Such a card posts its selection back instead of sending a chat
 *  message, so it must never be merged with other ask cards. */
function isLiveElicitationAsk(block: any) {
  return block?.type === 'tool_use' && isAskQuestion(block.name || '') && !!block?.input?.elicitationId
}

/** True when the tool is PermissionApproval (case-insensitive). */
function isPermissionApproval(name: string) {
  return (name || '').toLowerCase() === 'permissionapproval'
}

/**
 * Whether a PermissionApproval request has already been answered — approved,
 * auto-approved, or denied — so it can collapse into a normal tool pill and
 * fold into the compact tool run. Only a request still waiting for the user
 * keeps the standalone card with its buttons.
 *
 * `done` alone is not enough: cleanup/timeout marks a block done without a real
 * answer, and that must stay a card (it still shows its options). A real answer
 * always carries `output` ("Approved" / "Cancelled"), and auto-approve is the
 * other settled shape (no user answer will ever arrive).
 */
function isPermissionResolved(block: any): boolean {
  if (block?.type !== 'tool_use' || !isPermissionApproval(block.name || '')) return false
  if (block.input?.autoApproved === true) return true
  return !!(block.done && block.output)
}

/**
 * Whether a PermissionApproval was DENIED (the user rejected it).
 *
 * Denied requests collapse like approved ones, but they are not a tool
 * FAILURE: the command never ran because the user said no. They must be kept
 * out of the compact run's "N failed" count, or the row would claim a failure
 * that never happened.
 */
function isDeniedPermission(block: any): boolean {
  if (block?.type !== 'tool_use' || !isPermissionApproval(block.name || '')) return false
  return !!(block.done && block.output && block.status === 'error')
}

/**
 * Result of an answered permission request, for the collapsed pill's badge:
 * `'approved'` (including auto-approved) or `'denied'`; `''` while it still
 * needs an answer (the card, not a pill, is shown then).
 */
function permissionResult(block: any): 'approved' | 'denied' | '' {
  if (!isPermissionResolved(block)) return ''
  return isDeniedPermission(block) ? 'denied' : 'approved'
}

/** Localized badge text for a resolved permission, so an allowed request and a
 *  rejected one read differently even for someone who cannot use hue. */
function permissionResultLabel(block: any): string {
  const result = permissionResult(block)
  if (result === 'denied') return t('tool.permission.denied')
  if (result === 'approved') {
    return block.input?.autoApproved === true ? t('tool.permission.autoApproved') : t('tool.permission.approved')
  }
  return ''
}

/**
 * The resolution in force for a tool call: an app's declared renderer, a
 * built-in declaration, or null. ONE entry point (design: 「解析与优先级」) —
 * the inline/expand decision, the body, the drawer and the source badge all
 * read it instead of comparing tool names themselves.
 *
 * Reading the cache is not reactive on its own (the list arrives
 * asynchronously and changes when an app is installed or a renderer switched
 * off), so this ticks on `renderersTick` to make the reads tracked.
 */
function toolRenderFor(name: string) {
  void renderersTick.value
  return resolveToolRender(name)
}

/**
 * Whether a tool call's declaration asks for an INLINE body (title bar + body
 * right in the message stream) instead of a pill that opens the drawer.
 *
 * Asked of the resolution, never of a list of names: the declaration is the
 * only place that says how something appears (design: 「呈现方式」). A `tool:`
 * binding defaults to `expand`, so only a declaration that says `inline` lands
 * here — today AskUserQuestion and PermissionApproval, plus any app that
 * declared `presentation: "inline"` for one of its own MCP tools.
 */
function isInlinePresentationTool(name: string): boolean {
  return toolRenderFor(name)?.presentation === 'inline'
}

/**
 * The app-declared module that draws this tool call's body, or null.
 *
 * Used only for the "from app" source badge / pill metadata now; actual body
 * mounting goes through ToolRenderHost.
 */
function appToolRender(block: any) {
  if (props.readOnly) return null
  const resolved = toolRenderFor(String(block?.name || ''))
  return resolved && resolved.source !== 'builtin' ? resolved : null
}

/**
 * The declaration that draws this tool call's body, or null.
 *
 * App modules and platform built-in declarations resolve to a `mount`; the
 * host mounts both. A host that injected a custom string formatter through
 * the existing `formatToolInput` prop (tests / compatibility seam) gets that
 * formatter wrapped as a mount instead. Read-only share pages never mount
 * modules, so the template checks `readOnly` before calling this.
 */
function toolBodyRender(block: any) {
  const resolved = toolRenderFor(String(block?.name || ''))
  if (!resolved || typeof resolved.mount !== 'function') return null
  if (resolved.source !== 'builtin') return resolved
  const formatter = props.formatToolInput as { platformDeclarationFormatter?: boolean } | undefined
  if (formatter?.platformDeclarationFormatter) return resolved
  // Injected formatter seam: the string renderer already delegates to the
  // declaration's `.html` builder in production and stays the single seam in
  // hosts that replace it.
  return {
    ...resolved,
    mount: (el: HTMLElement, ctx: ToolRenderCtx) => {
      const input = ctx.item.hasInput === false ? undefined : ctx.item.data
      el.innerHTML = props.formatToolInput(input, ctx.item.name, {
        done: ctx.item.done,
        status: ctx.item.status,
        output: ctx.item.output,
        askKey: ctx.item.askKey,
      })
    },
  }
}

/**
 * The tool call's data as the UI draws it: the cached detail (which holds the
 * input/output the API knows) layered on whatever the block already carries
 * (live stream frames, share snapshots, interactive cards whose input rides
 * inline on the block). Blocks are slim, so the detail is usually the only
 * source of `output` — reading it here is reactive: the entry landing
 * re-renders and remounts the render module.
 */
function resolvedToolData(block: any) {
  const detail = props.readOnly ? undefined : getToolCallDetail(props.msgId, String(block?.id ?? ''))
  const blockInput = block?.input && typeof block.input === 'object' ? (block.input as Record<string, unknown>) : undefined
  const blockOutput = block?.output != null ? String(block.output) : ''
  const detailOutput = detail && detail.state === 'ready' ? detail.output : ''
  return {
    input: detail?.input ?? blockInput,
    output: blockOutput || detailOutput,
    status: block?.status || detail?.status || '',
    done: !!block?.done || !!detail?.done,
    durationMs: Number(block?.duration_ms || detail?.durationMs || 0),
  }
}

/** Fallback HTML for a tool card whose body cannot be mounted (share page / no declaration). */
function inlineToolFallbackHtml(block: any, bi: number): string {
  if (isMergedAskAnchor(bi)) {
    return props.formatToolInput(
      { questions: mergedAskQuestions.value },
      'AskUserQuestion',
      { askKey: mergedAskKey(bi) },
    )
  }
  const d = resolvedToolData(block)
  return props.formatToolInput(d.input, block.name, {
    done: d.done,
    status: d.status,
    output: d.output,
    askKey: askKeyForBlock(bi, block),
  })
}

/** The tool call as a render module sees it (`ctx.item`). */
function toolRenderItem(block: any, bi?: number) {
  const merged = bi !== undefined && isMergedAskAnchor(bi)
  const d = resolvedToolData(block)
  const data = merged
    ? { questions: mergedAskQuestions.value }
    : ((d.input || {}) as Record<string, unknown>)
  const hasInput = merged || !!d.input
  return {
    kind: 'tool' as const,
    name: String(block?.name || ''),
    title: unifiedCardTitle(block?.name, d.input, block?.display_name),
    summary: cardSummary(block),
    data,
    hasInput,
    askKey: bi !== undefined ? (merged ? mergedAskKey(bi) : askKeyForBlock(bi, block)) : undefined,
    output: d.output,
    status: d.status,
    done: d.done,
    durationMs: d.durationMs,
    toolCallId: String(block?.id ?? ''),
  }
}
/** Card strip label. AskUserQuestion shows its own tool label; the permission
 *  card strip announces the request ("Permission Request") while the body
 *  details the requesting tool + target command/file. */
function unifiedCardTitle(name: string, input: any, displayName?: string) {
  if (isPermissionApproval(name)) return t('tool.permission.title')
  return toolDisplayName(name, input, displayName)
}

/**
 * Label for an Agent-family tool pill.
 *
 * An Agent Team member's card is titled with the MEMBER's name, not the
 * subagent TYPE. Every member of a CodeBuddy team is spawned as
 * `subagent_type: "general-purpose"`, so the type alone renders a column of
 * identical "General-purpose" cards that say nothing about who did the work.
 *
 * The member name is the more specific attribution whenever it is present, so
 * it wins over `display_name`. It arrives on a later frame of the same tool
 * call, which is why the block's attribution is filled in incrementally (see
 * AccumulateBlock) — before that frame lands the card briefly shows the type,
 * which is the best information available at that moment.
 *
 * `member_name` on the block is the primary source. Messages persisted before
 * the block learned to keep it have an empty value, but their CHILDREN still
 * carry the attribution, so the name is derived from them — that makes old
 * history render correctly without a data migration.
 */
function agentPillTitle(block: any): string {
  const own = block?.member_name
  if (own) return String(own)
  for (const child of childBlocksOf(block?.id)) {
    if (child?.member_name) return String(child.member_name)
  }
  return toolDisplayName(block?.name, block?.input, block?.display_name)
}

/** Whether this block is an Agent/Task tool call — the only cards that can
 *  stand in for a team member (SendMessage/TeamCreate share the `agent` icon
 *  category but are never member cards). */
function isAgentToolBlock(block: any): boolean {
  if (block?.type !== 'tool_use') return false
  const name = String(block?.name || '').toLowerCase()
  return name === 'agent' || name === 'task'
}

/** Whether this tool pill IS an Agent card hosting a member timeline — i.e. the
 *  member-name titling applies.
 *
 *  Keyed on the block hosting children rather than on the tool name or the
 *  `agent` icon category: SendMessage/TeamCreate/ComputerUse share that
 *  category and must keep their own labels, and a member's OWN Bash/Read cards
 *  carry `member_name` too — titling those with the member name would turn a
 *  tool trace into a wall of identical names. */
function isAgentCardWithMembers(block: any): boolean {
  if (!isAgentToolBlock(block)) return false
  // Any member evidence counts: the card's own attribution, a child's, or a
  // colour. Colour alone is enough because it is written by the same member
  // frames — and requiring the NAME would leave a card that has only the colour
  // with the generic Agent glyph and no accent.
  return (
    !!block?.member_name ||
    childBlocksOf(block?.id).some((c) => c?.member_name || c?.member_color)
  )
}

/**
 * Whether an AskUserQuestion tool card should show its pending spinner.
 * A not-done AskUserQuestion whose input is MALFORMED (no renderable question —
 * e.g. a leftover XML fragment or junk entries) can never be answered, so it
 * renders as a done card with an invalid-format notice instead of an endless
 * spinner over an empty card. Input that is merely empty (slim/skeleton block,
 * content not yet written) keeps the spinner.
 */
function showAskPending(block: any) {
  if (!block || block.done) return false
  const name = (block.name || '').toLowerCase()
  if (name === 'askuserquestion' && classifyAskQuestionsInput(block.input) === 'malformed') return false
  return true
}

/** Handle tool call bar click: open overlay for regular tools, toggle inline for an inline-declared one. */
function handleToolClick(block: any, blockKeyStr: string, blockIdx: number) {
  // An inline-declared tool stays in the stream — toggle expand state. An
  // answered permission pill is a normal tool pill now, so clicking it opens
  // the detail drawer instead (a pending request keeps the card and its no-op
  // toggle).
  if (isInlinePresentationTool(block?.name || '') && !isPermissionResolved(block)) {
    emit('toggle-tool', blockKeyStr)
    return
  }
  // All other tools: open the overlay with block data
  // Slim format: input/output may be absent — overlay will fetch from API if needed
  emit('show-tool-detail', {
    name: block.name,
    input: block.input,
    output: block.output,
    status: block.status,
    done: block.done,
    display_name: block.display_name,
    summary: block.summary,
    tool_id: block.id,
    // The drawer renders the elapsed time from this field. Omitting it made the
    // time vanish on every host that has no live-block watcher (the share page):
    // the chat panel masked the gap by re-reading duration from the live block
    // once the overlay opened, so only the share page showed nothing.
    duration_ms: block.duration_ms,
    msgId: props.msgId,
    blockIdx,
  })
}

const props = defineProps({
  blocks: { type: Array as () => any[], default: () => [] },
  msgId: { type: [String, Number], default: '' },
  msgIndex: { type: Number, default: 0 },
  sessionId: { type: String, default: '' },
  expandedTools: { type: Object as () => Record<string, any>, default: () => ({}) },
  blockTasks: { type: Object as () => Record<string, any>, default: () => ({}) },
  blockAskQuestions: { type: Object as () => Record<string, any>, default: () => ({}) },
  streaming: { type: Boolean, default: false },
  startedAt: { type: String, default: '' },
  cancelled: { type: Boolean, default: false },
  // A group-chat member's speech was stopped on purpose (distinct from a
  // cancelled turn). Only used when the tail block is folded into a run.
  stopped: { type: Boolean, default: false },
  // Render functions
  renderTextBlock: { type: Function as any, required: true },
  formatToolInput: { type: Function as any, required: true },
  toolCallSummary: { type: Function as any, required: true },
  truncate: { type: Function as any, default: (s: string) => s },
  getAgentBackend: { type: Function as any, default: () => '' },
  getAgentName: { type: Function as any, default: () => '' },
  getAgentAvatar: { type: Function as any, default: () => '' },
  // Performance: static block cache from useChatRender (Problem 6)
  staticBlockCache: { type: Object as () => any, default: null },
  active: { type: Boolean, default: true },
  // Recursive rendering: a nested instance renders one sub-agent group's child
  // blocks. `nested` suppresses the footer/summary chrome; `rootBlocks` is the
  // top-level blocks array so absolute indices (for caches + the detail drawer)
  // resolve correctly at any depth.
  nested: { type: Boolean, default: false },
  rootBlocks: { type: Array as () => any[], default: null },
  // A nested instance that renders one compact tool run's members. Grouping is
  // disabled there — otherwise the run would fold itself again.
  disableToolGroups: { type: Boolean, default: false },
  // Read-only rendering (public share page): interactive tool actions that POST
  // back to the server (permission approval, ask-question submit, session reset,
  // "continue" = sending a message) are suppressed — those hosts bind no
  // `reset-session` / `send-message` listener, so rendering the button would give
  // the reader a control that does nothing. Display-only affordances (expanding a
  // tool, copying, opening the detail drawer, copying the login command) keep
  // working.
  readOnly: { type: Boolean, default: false },
  // Group-chat session: the reset-session button recycles ONE agent's connection,
  // which has no meaning on a multi-agent timeline (which member would it reset?).
  // The group orchestrator owns member lifecycle. Hides the reset button only;
  // the "continue" button (a plain message into the group) stays.
  isGroupSession: { type: Boolean, default: false },
  // Message role ('user' | 'assistant' | ...). Only user messages get the
  // slash / #skill command badges: those badges replace the whole text block
  // with "chip + rest", which is only truthful for a message the user actually
  // sent as a command. Assistant prose frequently STARTS with a path or a
  // numbered item ("/tmp 已 100% 满…", "#1 …", "## 结论"), and batching it as a
  // command also loses its Markdown rendering.
  role: { type: String, default: '' },
})

const emit = defineEmits(['toggle-tool', 'show-tool-detail', 'task-card-click', 'open-app', 'send-message', 'render-flush', 'resume-session', 'reset-session'])

// A live tool turns done later (the component is already mounted, so onMounted
// never fires again): re-run the inline-detail trigger whenever the set of
// inline tool calls or their done state changes. Sits after defineProps because
// the getter reads `props` immediately during setup.
watch(
  () => props.blocks.map((b) => (b?.type === 'tool_use' && b.id ? `${b.id}:${b.done ? 1 : 0}` : '')).join('|'),
  () => ensureInlineToolDetails(),
)

/** Command badges are a user-message affordance only (see the `role` prop). */
const isUserMessage = computed(() => props.role === 'user')

const elapsedSeconds = ref(0)
let elapsedTimer: ReturnType<typeof setInterval> | null = null
let fallbackStartedAt = Date.now()

function updateElapsed() {
  const parsedStartedAt = Date.parse(props.startedAt)
  const startedAt = Number.isFinite(parsedStartedAt) ? parsedStartedAt : fallbackStartedAt
  elapsedSeconds.value = Math.max(0, Math.floor((Date.now() - startedAt) / 1000))
}

function stopElapsedTimer() {
  if (elapsedTimer) {
    clearInterval(elapsedTimer)
    elapsedTimer = null
  }
}

watch([() => props.streaming, () => props.startedAt], ([streaming]) => {
  stopElapsedTimer()
  if (!streaming) return
  fallbackStartedAt = Date.now()
  updateElapsed()
  elapsedTimer = setInterval(updateElapsed, 1000)
}, { immediate: true })

// Deliberately NOT formatDuration(): this is a live counter that ticks every
// second, so it needs second-level precision to visibly move. formatDuration
// caps at the largest unit (a 1h20m turn would read "1.3h" and appear frozen
// for ~6 minutes at a time). Every *static* duration in the app goes through
// formatDuration instead.
const elapsedLabel = computed(() => {
  if (elapsedSeconds.value < 60) return `${elapsedSeconds.value}s`
  const minutes = Math.floor(elapsedSeconds.value / 60)
  const seconds = String(elapsedSeconds.value % 60).padStart(2, '0')
  if (minutes >= 60) {
    const hours = Math.floor(minutes / 60)
    const remainingMinutes = String(minutes % 60).padStart(2, '0')
    return `${hours}h ${remainingMinutes}m ${seconds}s`
  }
  return `${minutes}m ${seconds}s`
})

// ── Absolute index resolution (recursive rendering) ──
// A nested instance (sub-agent group) renders its own child blocks with local
// indices 0..n-1, but every per-block cache key and the detail drawer's live
// lookup are keyed by the ABSOLUTE index in the root blocks array. Resolve by
// object identity so nested instances stay correctly keyed at any depth.
// A single identity Map per root array keeps lookups O(1) — absIdx is called
// several times per block per render, and a sub-agent can have thousands of
// child blocks (a naive indexOf would be O(n) each time).
const rootBlocksResolved = computed(() => props.rootBlocks || props.blocks)
const rootIndexByIdentity = computed(() => {
  const map = new Map<any, number>()
  const arr = rootBlocksResolved.value
  for (let i = 0; i < arr.length; i++) map.set(arr[i], i)
  return map
})
function absIdx(bi: number): number {
  if (!props.nested || !props.rootBlocks) return bi
  const idx = rootIndexByIdentity.value.get(props.blocks[bi])
  return idx !== undefined ? idx : bi
}

// Key helper: use msgId if available, otherwise msgIndex
function key(bi: number) {
  return blockKey(props.msgId, absIdx(bi))
}

// Key for blockTasks/blockAskQuestions lookup — prefix format used in useChatRender.ts
function blockTaskKey(bi: number) {
  return blockTaskKeyUtil(props.msgId, absIdx(bi))
}

/**
 * The task data behind a `card` block (`name: "scheduled-task"`).
 *
 * `useChatRender.extractScheduledTasks` batch-fetches every task card block and
 * stores it under `${msgId}-${blockIdx}-0` — the trailing index is kept from
 * the days when one text block could carry several tags; a card block holds
 * exactly one card, so it is always 0.
 */
function cardTaskEntry(bi: number): Record<string, any> | null {
  return props.blockTasks[`${blockTaskKey(bi)}-0`] || null
}

// Quick check if block text contains the tag — used in v-else-if condition
// to enter the clawbench-ask-question branch (which triggers renderTextBlock to fill blockAskQuestions).
// The actual card UI is gated by the parsed questions being non-empty, so false
// positives from this simple check are harmless — they just trigger a
// renderTextBlock call that won't produce a card for non-question content.
function detectAskQuestionInText(block: any) {
  return block.text && block.text.includes('<clawbench-ask-question')
}

/**
 * Questions a TEXT block carries, parsed from the block's own text.
 *
 * `blockAskQuestions` (the shared side table in useChatRender) is filled by
 * renderTextBlock and is therefore only populated when the full pipeline ran
 * for this block. Two things break that:
 *
 *  - `syncSessionState` deletes every entry on each loadHistory — which the
 *    terminal `done` handler triggers immediately after a turn.
 *  - A `StaticBlockCache` hit returns the rendered HTML BEFORE renderTextBlock
 *    runs, so the table is never refilled for that block.
 *
 * A LIVE finalized bubble keeps the raw `<clawbench-ask-question>` tag in its
 * text: the backend only converts the tag into an AskUserQuestion tool block at
 * Finalize, and the converted blocks are never re-sent over the WS stream. (A
 * row loaded from the DB is already converted, which is why switching sessions
 * "fixed" the missing card — that path renders a tool block and needs no side
 * table.) So after the post-done loadHistory the live bubble had a tag, no side
 * table entry and a warm HTML cache: no card at all, until a session switch
 * replaced the live object with the converted DB row.
 *
 * Parsing from the text makes the card a function of the block itself, so no
 * side table can invalidate it. Memoized by text (a message can re-render
 * hundreds of times while streaming) and skipped while streaming, where a
 * half-written payload must not surface a card.
 */
const textAskCache = new Map<string, Array<Record<string, unknown>>>()
const TEXT_ASK_CACHE_MAX = 200
function parseAskQuestionsFromText(text: unknown): Array<Record<string, unknown>> {
  if (props.streaming) return []
  if (typeof text !== 'string' || !text.includes('<clawbench-ask-question')) return []
  const cached = textAskCache.get(text)
  if (cached) return cached
  const result = detectAskQuestion(text)
  const questions = result.items.length > 0
    ? extractAskQuestions(askItemsToInputMap(result.items))
    : []
  if (textAskCache.size >= TEXT_ASK_CACHE_MAX) textAskCache.clear()
  textAskCache.set(text, questions)
  return questions
}

/** Identity of one question, used to recognise the SAME card in two shapes. */
function askQuestionSignature(q: Record<string, unknown>): string {
  const options = Array.isArray(q.options)
    ? (q.options as Array<Record<string, unknown>>).map(o => String(o?.label ?? '')).join('\u0001')
    : ''
  return `${q.header ?? ''}\u0000${q.question ?? ''}\u0000${options}`
}

/** Signatures of every question carried by a CONVERTED AskUserQuestion tool
 *  block in this message (the persisted shape the backend produces at
 *  Finalize). */
const convertedAskSignatures = computed(() => {
  const out = new Set<string>()
  for (const b of props.blocks || []) {
    if (b?.type !== 'tool_use' || !isAskQuestion(b.name || '')) continue
    for (const q of extractAskQuestions(b.input)) out.add(askQuestionSignature(q))
  }
  return out
})

/**
 * Questions a TEXT block renders as a card, from either source: the shared
 * side table (when the full pipeline has run for this block) or the block's own
 * text. Template-facing — a single call site keeps the two sources in sync.
 *
 * Questions already present in a converted AskUserQuestion tool block of the
 * same message are dropped. Finalize converts a `<clawbench-ask-question>` text
 * block into that tool block, but the live bubble keeps the ORIGINAL text (the
 * converted blocks are never re-sent over the WS stream) — and `mergeStreamBlocks`
 * then appends the DB's tool block next to it. Both shapes describe the same
 * card, so the merged card listed every question twice until the next
 * loadHistory replaced the live bubble with the DB row. Filtering here keeps the
 * card a function of the blocks alone, so no reload is needed to dedupe.
 */
function textAskQuestions(bi: number, block: any): Array<Record<string, unknown>> {
  const parsed = props.blockAskQuestions[blockTaskKey(bi)]
  let questions: Array<Record<string, unknown>> = []
  if (parsed && Array.isArray(parsed.questions)) {
    questions = extractAskQuestions(parsed)
  }
  if (questions.length === 0) questions = parseAskQuestionsFromText(block?.text)
  if (questions.length === 0) return questions
  const converted = convertedAskSignatures.value
  if (converted.size === 0) return questions
  return questions.filter(q => !converted.has(askQuestionSignature(q)))
}

// ── Multi ask-card merging ──
// One assistant message can carry several question cards (e.g. two
// AskUserQuestion tool calls, or a tool call plus a text <clawbench-ask-question> tag).
// Rendered separately, each card has its own Submit that fires a message
// immediately — answering one leaves the others stranded with no way to reply.
// When a message has MORE THAN ONE answerable ask card we render a single merged
// card (at the first card's position) holding every question, so the user
// selects all answers and submits once. A message with a single ask card is
// untouched.

/** Renderable questions contributed by one block (empty when it has no ask card). */
function askQuestionsOfBlock(bi: number, block: any): Array<Record<string, unknown>> {
  if (block?.type === 'tool_use' && isAskQuestion(block.name || '')) {
    return extractAskQuestions(block.input)
  }
  if (block?.type === 'text') {
    return textAskQuestions(bi, block)
  }
  return []
}

/** True when this block's ask card is actually rendered by the template branch
 *  chain. A text block always renders its own ask card now: the branch that used
 *  to claim a whole text block for a task card is gone (task cards are `card`
 *  blocks rendered by CardHost). AskUserQuestion tool blocks always render. */
function rendersAskCard(_bi: number, block: any): boolean {
  if (block?.type === 'tool_use') return isAskQuestion(block.name || '')
  return block?.type === 'text'
}

/** Local indices of blocks contributing renderable questions in THIS flat
 *  stream. Blocks rendered under a sibling sub-agent group are excluded: they
 *  render nested in a recursive instance, which performs its own merge among its
 *  own children — merging here would pull a sub-agent's question into the main
 *  agent's card. Orphans (parent id absent from this array) render flat in this
 *  stream, so they merge here like any other flat card. */
const answerableAskIndices = computed(() => {
  const out: number[] = []
  const blocks = props.blocks || []
  for (let bi = 0; bi < blocks.length; bi++) {
    const block = blocks[bi]
    if (isChildBlock(block)) continue
    // A live ACP elicitation card is not mergeable: the agent is BLOCKED on its
    // own request, and the merged card's single Submit sends one chat message
    // for every question in it — which would leave the elicitation unanswered
    // (and the turn hung) while also answering the other cards out of band.
    // It always renders as its own card.
    if (isLiveElicitationAsk(block)) continue
    if (askQuestionsOfBlock(bi, block).length > 0) out.push(bi)
  }
  return out
})

/** Answerable blocks that actually render an ask card — the only valid homes for
 *  the merged card. */
const renderableAskIndices = computed(() =>
  answerableAskIndices.value.filter(bi => rendersAskCard(bi, props.blocks[bi])),
)

/** Merge when more than one ask card is answerable AND at least one of them
 *  actually renders (otherwise there is nowhere to host the merged card, and
 *  suppressing the rest would silently drop every question). */
const shouldMergeAskCards = computed(() =>
  answerableAskIndices.value.length > 1 && renderableAskIndices.value.length > 0,
)

/** Block index hosting the merged card (first renderable ask card); -1 when not merging. */
const mergedAskAnchorIdx = computed(() =>
  shouldMergeAskCards.value ? renderableAskIndices.value[0] : -1,
)

/** Every question across the message's ask cards, in order. */
const mergedAskQuestions = computed(() => {
  const out: Array<Record<string, unknown>> = []
  for (const bi of answerableAskIndices.value) {
    out.push(...askQuestionsOfBlock(bi, props.blocks[bi]))
  }
  return out
})

/** True when this block's ask card is absorbed into the merged card (render nothing). */
function isSuppressedAskCard(bi: number): boolean {
  return shouldMergeAskCards.value && bi !== mergedAskAnchorIdx.value && answerableAskIndices.value.includes(bi)
}

/** True when this block hosts the merged multi-question card. */
function isMergedAskAnchor(bi: number): boolean {
  return shouldMergeAskCards.value && bi === mergedAskAnchorIdx.value
}

/**
 * Pending spinner for an ask card. The merged card stays pending while ANY
 * contributing tool_use ask block is still awaiting an answer (text-mode
 * <clawbench-ask-question> cards are already resolved when they render, so they never keep
 * it pending). Every other card mirrors its own showAskPending — a malformed or
 * still-loading ask block keeps its own spinner/notice instead of inheriting the
 * merged card's state.
 */
function askCardPending(bi: number, block: any): boolean {
  if (isMergedAskAnchor(bi)) {
    return answerableAskIndices.value.some(i => {
      const b = props.blocks[i]
      return b?.type === 'tool_use' && showAskPending(b)
    })
  }
  return showAskPending(block)
}

/**
 * TaskOutput / TaskStop summaries, borrowed from the Bash block of THIS message
 * that launched the same background task (issue #682). The lookup blocks carry
 * nothing but a random task id, so their card would otherwise read "oAVlC6"
 * while the launcher card right above it says "跑全量测试落盘并取汇总行".
 *
 * Searched over the ROOT blocks: a nested (sub-agent) instance only holds the
 * sub-agent's own blocks, while the launcher may sit anywhere in the message.
 *
 * KNOWN GAP (deliberate): it almost never fires in practice, because the two
 * things it needs are exactly what persistence drops. A reloaded Bash block is
 * slim — no `input` (so no description) and no `output` (so no `task_id`); the
 * launch announcement lives only in chat_tool_calls, which this render path
 * never loads. Measured on a real library: 0 of 1274 lookups paired. The live
 * turn is the one case left (a streaming Bash block still holds its output).
 * Closing the gap needs a bulk "tool input by message" load — a separate
 * change, not a render-side guess.
 */
const backgroundTaskLabelByCallId = computed(() => backgroundTaskLabels(rootBlocksResolved.value))
// ── Ask-card identity for the answer-state store ──
//
// The card body is rendered through `v-html`, so its selection / note /
// submitted flag would otherwise live only in the DOM and be lost on any
// re-render (see askQuestionState.ts). Each card therefore carries a stable
// `data-ask-key`, and the update hook below writes the stored state back after
// every re-render.
//
// The key must survive a reload. Tool cards use `block.id` — the backend's
// `ask-<uuid>`, persisted to chat_tool_calls — which is stable. Text-mode
// cards have no such id before the backend converts them at Finalize, so they
// are keyed by position and, by design, do not carry answers across that
// conversion (a re-answer of the converted card is a fresh card).
function askKeyForBlock(bi: number, block: any): string {
  return askCardKey(props.sessionId, 'tool', String(block?.id || `idx-${absIdx(bi)}`))
}
function mergedAskKey(bi: number): string {
  // One merged card per message, anchored at its first contributing block.
  return askCardKey(props.sessionId, 'msg', String(props.msgId || absIdx(bi)))
}
function askKeyForTextBlock(bi: number): string {
  return askCardKey(props.sessionId, 'text', String(blockTaskKey(bi)))
}

// ── Sub-agent grouping (recursive) ──
// Blocks carrying a `parent_tool_call_id` were produced by a sub-agent spawned
// by that Agent tool call; they render nested under the Agent block instead of
// in the flat stream. Grouping is computed from the ROOT blocks array so it is
// identical at every recursion depth (a depth-2 sub-agent's children group under
// its own id).
//
// Orphans — a child whose parent id matches no block in the message (e.g. the
// Agent block was rejected/removed) — would otherwise be skipped by the flat
// loop AND never rendered by any group, silently losing content. They are
// rendered flat as a fallback instead.
const childBlocksByParent = computed(() => {
  const map: Record<string, any[]> = {}
  for (const b of rootBlocksResolved.value) {
    const pid = b?.parent_tool_call_id
    if (pid) {
      if (!map[pid]) map[pid] = []
      map[pid].push(b)
    }
  }
  return map
})

/** Child blocks of the Agent tool call with the given id (empty when none). */
function childBlocksOf(agentToolId: string | undefined): any[] {
  if (!agentToolId) return []
  return childBlocksByParent.value[agentToolId] || []
}

// ── Agent Team member grouping (fallback) ──
// Agent Team members normally reach the frontend with a backfilled
// `parent_tool_call_id` (backend joins member name → spawning Agent card), so
// they group under that Agent card like any sub-agent.
//
// That join is only valid WITHIN the message that contains the Agent card:
//   - the Agent card lives in the message that spawned it; a later message
//     (same live connection, or after "continue") carries member content whose
//     parent id points at a block in an EARLIER message, which this component
//     never sees (each message renders its own ContentBlocks instance), and
//   - a respawned connection loses the in-memory member → tool-call map
//     entirely, so member frames arrive with no parent at all.
// In both cases every member's output would render flat in one interleaved
// stream, indistinguishable from the lead's.
//
// The fallback: member content whose parent is NOT resolvable in this message
// groups by MEMBER NAME instead, into one synthetic group per member. Member
// name is the wire's own attribution key (`_meta["codebuddy.ai/memberEvent"]`)
// and survives both failures. Resolvable member content keeps using the real
// Agent card, so a healthy message is unchanged.

/** True when this block belongs under a parent that is not rendered in this
 *  message — i.e. it belongs to a member fallback group.
 *
 *  Top-level instances only. A nested instance renders ONE group's children,
 *  where the parent link is intentionally absent from the local array (the
 *  hosting Agent card lives in the parent instance), so re-evaluating the
 *  fallback there would either recurse forever (member group body) or steal
 *  sub-agent children into a bogus member group. */
function needsMemberFallback(block: any): boolean {
  if (props.nested) return false
  // A block that HOSTS other blocks is an Agent card, not member content — even
  // though it now carries the member name (the backend attributes the spawn
  // frame to its member so the card can be titled and coloured). Folding it
  // into the member's own fallback group would nest the timeline inside itself
  // and lose the card's expand/collapse affordance.
  if (block?.id && hostBlockIds.value.has(block.id)) return false
  const pid = block?.parent_tool_call_id
  return !pid || !currentBlockIds.value.has(pid)
}

/** Member name per parent tool-call id, learned from the sibling blocks that do
 *  carry one. A resumed session's replayed member frames can keep the parent
 *  link while losing the member name; the link still identifies which member's
 *  Agent card owns them, so those blocks fold into the same group instead of
 *  rendering flat in the lead's timeline. */
const memberNameByParent = computed(() => {
  const map: Record<string, string> = {}
  for (const b of props.blocks) {
    const pid = b?.parent_tool_call_id
    if (pid && b?.member_name && !map[pid]) map[pid] = String(b.member_name)
  }
  return map
})

/** Ids of blocks in this array that are the PARENT of some other block — i.e.
 *  Agent cards hosting a timeline. Computed from `props.blocks` so it describes
 *  exactly what this instance renders. */
const hostBlockIds = computed(() => {
  const ids = new Set<string>()
  for (const b of props.blocks) {
    const pid = b?.parent_tool_call_id
    if (pid) ids.add(pid)
  }
  return ids
})

/** Member name of the fallback group a block belongs to ('' when none). */
function memberGroupNameOf(block: any): string {
  if (!needsMemberFallback(block)) return ''
  if (block?.member_name) return String(block.member_name)
  const pid = block?.parent_tool_call_id
  return (pid && memberNameByParent.value[pid]) || ''
}

/** Blocks belonging to a member's fallback group, in stream order. Scoped to
 *  THIS instance's array so a nested instance renders only its own subset —
 *  the group then replaces exactly the blocks the flat loop would have shown. */
const memberFallbackBlocks = computed(() => {
  const map: Record<string, any[]> = {}
  for (const b of props.blocks) {
    const name = memberGroupNameOf(b)
    if (!name) continue
    if (!map[name]) map[name] = []
    map[name].push(b)
  }
  return map
})

/** Member color for a fallback group header (from any of its blocks). */
function memberFallbackColor(name: string): string | undefined {
  const blocks = memberFallbackBlocks.value[name]
  if (!blocks) return undefined
  for (const b of blocks) {
    if (b?.member_color) return b.member_color
  }
  return undefined
}

/** Number of tool calls in a member's fallback group. */
function memberFallbackStepCount(name: string): number {
  const blocks = memberFallbackBlocks.value[name]
  if (!blocks) return 0
  return blocks.filter((b) => b.type === 'tool_use').length
}

/** Expand key for a member fallback group (stable across reloads: keyed by
 *  message + member name, not by block position). */
function memberGroupKey(name: string): string {
  return `member-group-${props.msgId ?? props.msgIndex ?? 0}-${name}`
}

function isMemberGroupOpen(name: string): boolean {
  return !!props.expandedTools[memberGroupKey(name)]
}

/**
 * CSS custom properties that paint a team member's accent.
 *
 * Two properties carry the same colour on purpose:
 *   - `--subagent-accent` paints the group rail and the open pill's left border;
 *   - `--tool-accent` paints the pill body itself (tint, border, icon, title,
 *     spinner). The category rules pin `--tool-accent` to the agent pink, so
 *     without the second property every team member's card stayed pink while
 *     the rail under it already wore the roster colour.
 */
function memberAccentVars(color?: string | null): Record<string, string> | undefined {
  if (!color) return undefined
  const accent = teamMemberColorVar(color)
  return { '--subagent-accent': accent, '--tool-accent': accent }
}

/** Accent style for a member fallback group (rail + open header border). */
function memberGroupAccentStyle(name: string): Record<string, string> | undefined {
  const color = memberFallbackColor(name)
  if (!color) return undefined
  return { '--subagent-accent': teamMemberColorVar(color) }
}

/** Accent style for a member fallback group's header pill (see memberAccentVars). */
function memberGroupPillStyle(name: string): Record<string, string> | undefined {
  return memberAccentVars(memberFallbackColor(name))
}

// Pill elements by group key, so collapsing can anchor the pill to the top of
// the scroll viewport (same treatment as sub-agent groups).
const memberPillEls = new Map<string, HTMLElement>()
function setMemberPillRef(key: string, el: any) {
  if (el) memberPillEls.set(key, el as HTMLElement)
  else memberPillEls.delete(key)
}

/**
 * Anchor a run's pill to the top of the chat scroller just before it folds
 * shut, so a collapse that removes a thousand pixels does not drag everything
 * below it up by that much.
 *
 * The body folds to zero height, so the post-collapse max scroll is known up
 * front (current scroll height minus the body's height). That lets the anchor
 * be applied BEFORE the fold: the animation runs afterwards, and the scroll
 * position never has to be corrected mid-transition.
 */
function anchorCollapsingRun(pill: HTMLElement | undefined, body: HTMLElement | null) {
  const scroller = pill?.closest('.chat-messages') as HTMLElement | null
  if (!pill || !scroller || !body) return
  const pillTopInContent = scroller.scrollTop + (pill.getBoundingClientRect().top - scroller.getBoundingClientRect().top)
  const maxScrollAfter = Math.max(0, scroller.scrollHeight - body.offsetHeight - scroller.clientHeight)
  const target = Math.max(0, Math.min(pillTopInContent, maxScrollAfter))
  if (Math.abs(target - scroller.scrollTop) > 1) scroller.scrollTop = target
}

/**
 * Toggle a member fallback group. Mirrors toggleSubagentGroup: collapsing
 * shrinks a potentially huge group, so the pill is anchored to the top of the
 * scroll container before it folds shut.
 */
function toggleMemberGroup(name: string) {
  const key = memberGroupKey(name)
  if (isMemberGroupOpen(name)) {
    const pill = memberPillEls.get(key)
    anchorCollapsingRun(pill, pill?.nextElementSibling as HTMLElement | null)
  }
  emit('toggle-tool', key)
}

/** Groups whose recursive body has been mounted at least once. */
const mountedMemberGroups = reactive<Record<string, boolean>>({})

function isMemberGroupMounted(name: string): boolean {
  const k = memberGroupKey(name)
  if (isMemberGroupOpen(name)) mountedMemberGroups[k] = true
  return !!mountedMemberGroups[k]
}

/** Whether the member's fallback group is still producing output (drives the
 *  header spinner). A member is "running" while any of its tool calls is
 *  unfinished; a group with no tool calls yet counts as running while the
 *  message streams. */
function memberGroupStreaming(name: string): boolean {
  if (!props.streaming) return false
  const blocks = memberFallbackBlocks.value[name]
  if (!blocks) return false
  const tools = blocks.filter((b) => b.type === 'tool_use')
  if (tools.length === 0) return true
  return tools.some((b) => !b.done)
}

/** Ids of blocks present in the CURRENT blocks array (not the root). A block is
 *  skipped in this iteration iff its parent is rendered in this same array —
 *  i.e. the parent hosts a group right here. In a nested instance the array is
 *  already a group's children, so they are not skipped (and a depth-2 child
 *  whose parent is a sibling in this array is skipped, rendering under that
 *  parent's own recursive group). */
const currentBlockIds = computed(() => {
  const ids = new Set<string>()
  for (const b of props.blocks) {
    if (b?.id) ids.add(b.id)
  }
  return ids
})

/** True when this block is rendered under a sibling parent's group (so it is
 *  skipped in this flat loop). Orphans — whose parent id matches no block — and
 *  blocks whose parent is not in this array render flat as a fallback. */
function isChildBlock(block: any): boolean {
  const pid = block?.parent_tool_call_id
  if (!pid) return false
  return currentBlockIds.value.has(pid)
}

/** True when this block belongs to a member fallback group AND is not that
 *  group's anchor — i.e. it is rendered inside the group body, so the flat loop
 *  must skip it. */
function isMemberGroupChild(block: any): boolean {
  const name = memberGroupNameOf(block)
  if (!name) return false
  return memberFallbackAnchor.value[name] !== block
}

/** The block that hosts each member fallback group: the member's FIRST block in
 *  this message. Rendering the group there keeps the member's output at the
 *  point in the conversation where it actually arrived. */
/** The block that hosts each member fallback group, in this message.
 *
 *  Rendering the group at the member's first block keeps its output at the
 *  point in the conversation where it actually arrived.
 *
 *  Preference is a NON-tool block (text/thinking) over a tool_use block: the
 *  anchor block is replaced by the group header pill, so anchoring on a tool
 *  call would HIDE that tool call's own card (its name, status, output) behind
 *  a pill that only shows the member name. A member whose only output is one
 *  tool call is common, and in that case the tool must stay visible.
 *  When every block is a tool call the first one anchors, which is the only
 *  choice left — the group still needs a header. */
const memberFallbackAnchor = computed(() => {
  const firstAny: Record<string, any> = {}
  const firstNonTool: Record<string, any> = {}
  for (const b of props.blocks) {
    const name = memberGroupNameOf(b)
    if (!name) continue
    if (!firstAny[name]) firstAny[name] = b
    if (!firstNonTool[name] && b?.type !== 'tool_use') firstNonTool[name] = b
  }
  const map: Record<string, any> = {}
  for (const name of Object.keys(firstAny)) {
    map[name] = firstNonTool[name] || firstAny[name]
  }
  return map
})

/** Whether this block is the anchor (header pill) of a member fallback group. */
function memberGroupNameForAnchor(block: any): string {
  const name = memberGroupNameOf(block)
  if (!name) return ''
  return memberFallbackAnchor.value[name] === block ? name : ''
}

/** Expand key for a sub-agent group: reuses the Agent block's stable key. */
function subagentGroupKey(bi: number, block: any): string {
  return `subagent-${stableBlockKey(bi, block)}`
}

/** Whether the sub-agent group under this Agent block is expanded. */
function isSubagentGroupOpen(bi: number, block: any): boolean {
  return !!props.expandedTools[subagentGroupKey(bi, block)]
}

// Pill elements by group key, so collapsing can anchor the pill to the top of
// the scroll viewport (see toggleSubagentGroup).
const subagentPillEls = new Map<string, HTMLElement>()
function setSubagentPillRef(key: string, el: any) {
  if (el) subagentPillEls.set(key, el as HTMLElement)
  else subagentPillEls.delete(key)
}

/**
 * Toggle a sub-agent group. Collapsing shrinks the group by potentially
 * thousands of pixels, which would violently shift everything below the
 * viewport. Before it folds shut we anchor the Agent pill to the top of its
 * scroll container so the pill (and the following content) stay put.
 */
function toggleSubagentGroup(bi: number, block: any) {
  const key = subagentGroupKey(bi, block)
  if (isSubagentGroupOpen(bi, block)) {
    const pill = subagentPillEls.get(key)
    anchorCollapsingRun(pill, pill?.nextElementSibling?.querySelector<HTMLElement>('.subagent-group-body-wrapper') || null)
  }
  emit('toggle-tool', key)
}

// Groups whose recursive body has been mounted at least once. Once mounted it
// stays mounted so the collapse animation works on subsequent toggles; an
// unopened group never instantiates its (possibly huge) child subtree.
const mountedSubagentGroups = reactive<Record<string, boolean>>({})

/** Whether to mount the recursive body for this group (first open or later). */
function isSubagentGroupMounted(bi: number, block: any): boolean {
  const k = subagentGroupKey(bi, block)
  if (isSubagentGroupOpen(bi, block)) mountedSubagentGroups[k] = true
  return !!mountedSubagentGroups[k]
}

/** Whether the parent Agent tool is still running (drives the group spinner). */
function isSubagentStreaming(block: any): boolean {
  return !block?.done
}

/** Step count for a group: number of child tool calls (the meaningful unit of
 *  sub-agent progress). */
function subagentStepCount(agentToolId: string | undefined): number {
  return childBlocksOf(agentToolId).filter((b) => b.type === 'tool_use').length
}

/** Whether the Agent block has a sub-agent group to render. */
function hasSubagentGroup(block: any): boolean {
  return !!block?.id && childBlocksOf(block.id).length > 0
}

/**
 * Per-block accent style for the expanded group of an Agent Team member.
 *
 * An Agent card that hosts a team member's timeline is attributed to that member
 * (member_name/member_color on the block, see codebuddy_team_bridge.go). Setting
 * --subagent-accent on the group makes its rail match the member's colour in the
 * roster; a block without attribution keeps the default accent.
 */
function memberAccentStyle(block: any): Record<string, string> | undefined {
  const color = memberColorOf(block)
  if (!color) return undefined
  return { '--subagent-accent': teamMemberColorVar(color) }
}

/**
 * Accent style for the member's Agent card pill (see memberAccentVars).
 *
 * Only the Agent/Task card wears the roster colour: the member's own Read/Bash
 * cards carry `member_color` too, and tinting those would erase the tool-category
 * cue the whole pill language is built on.
 */
function memberPillStyle(block: any): Record<string, string> | undefined {
  if (!isAgentToolBlock(block)) return undefined
  return memberAccentVars(memberColorOf(block))
}

/**
 * The member colour for an Agent card.
 *
 * The card's own `member_color` is the primary source, but persisted history
 * routinely has it EMPTY while its CHILDREN carry it (verified on real rows:
 * every Agent card had member_color null, while the member's own blocks had
 * green/yellow/red/…). Without the fallback the card loses its accent on every
 * reload, which is exactly the "pre-interruption members have no colour" bug —
 * the live stream attributed the colour to the card, but the reload did not.
 *
 * Children are the same source the fallback group header uses
 * (memberFallbackColor), so both paths agree by construction.
 */
function memberColorOf(block: any): string | undefined {
  if (block?.member_color) return String(block.member_color)
  const id = block?.id
  if (!id) return undefined
  for (const child of childBlocksOf(String(id))) {
    if (child?.member_color) return String(child.member_color)
  }
  return undefined
}

/** Forward a child block's tool-detail event with its real root index. */
function forwardSubagentToolDetail(payload: any) {
  emit('show-tool-detail', payload)
}



/** Generate a stable key for a block, used for v-for :key and animation state.
 *  tool_use: block.id (unique tool call ID from backend)
 *  thinking: block.think_id (the identity the backend mints when the block
 *            opens and sends on the WS event), falling back to block._key for a
 *            live block built from a payload that carried no think_id (a server
 *            older than that field, e.g. the disk-served frontend running
 *            against an un-restarted binary).
 *  text: text-${bi} (text blocks merge so index is stable)
 *  other: type-bi (fallback)
 *  The index fallback uses the ABSOLUTE root index (absIdx) so a nested
 *  instance's keys never collide with the parent's. */
function computeStableBlockKey(bi: number, block: any) {
  if (block.type === 'tool_use' && block.id) return block.id
  if (block.type === 'thinking') {
    if (block.think_id) return block.think_id
    if (block._key) return block._key
  }
  return `${block.type || 'other'}-${absIdx(bi)}`
}

// Per-render memo for `stableBlockKey`. The template calls it roughly a dozen
// times per thinking block per render pass (v-for :key, both :ref closures, the
// scroll closure, four class bindings, and again inside each of the three
// thinking-state helpers) and every call re-derived it from `absIdx`. At 83
// thinking blocks re-rendering on each of ~290 streaming frames that was
// hundreds of thousands of calls in the 2026-09-20 freeze trace, showing up as
// 101ms of self time in `stableBlockKey` plus a share of the 555ms spent in the
// :ref closures and the 182ms in the thinking-state helpers that call it.
//
// Validated on the inputs that actually determine the key, not on a watcher:
//   * `block` — `props.blocks` is mutated in place while streaming (blocks are
//     appended, text grows, a tool block's id can be adopted), so the array
//     reference alone does not change. Comparing the block object catches every
//     replacement, including a reordered array.
//   * the two arrays — the index fallback embeds `absIdx(bi)`, which resolves
//     through the parent's root array, so a replaced array can change the key
//     for an otherwise unchanged (index, block) pair.
const _blockKeyCache = new Map<number, { block: any; blocks: any; root: any; key: string }>()

function stableBlockKey(bi: number, block: any) {
  const hit = _blockKeyCache.get(bi)
  if (hit && hit.block === block && hit.blocks === props.blocks && hit.root === props.rootBlocks) {
    return hit.key
  }
  const key = computeStableBlockKey(bi, block)
  _blockKeyCache.set(bi, { block, blocks: props.blocks, root: props.rootBlocks, key })
  return key
}

// ── Compact tool calls (设置 → 聊天 → 消息 → 收起工具调用) ──────────────
//
// A turn that runs 20 tools renders 20 full-width pills. When the option is on,
// a run of tool calls (plus the collapsed thinking chips between them) folds
// into ONE row that reports the count; clicking it unfolds the run in place.
//
// What must never fold:
//  * an UNANSWERED interactive card (AskUserQuestion / PermissionApproval) —
//    the user has to answer it;
//  * an Agent card hosting a sub-agent group — it already has its own fold and
//    its step count is the only sign of what the sub-agent did;
//  * anything the member fallback group replaced with its own header.
//
// A PermissionApproval that has already been answered (approved or denied) is
// NOT in that list: it is settled work like any other tool call, so it folds
// into the run. Only requests still waiting for an answer stay standalone.
function isFoldableTool(block: any, bi: number): boolean {
  // A card is content the model wrote, not a tool call: never fold it into
  // the "N steps" run.
  if (block?.type === 'card') return false
  if (block?.type !== 'tool_use') return false
  if (isChildBlock(block)) return false
  if (memberGroupNameOf(block)) return false
  if (isSuppressedAskCard(bi)) return false
  if (isInlinePresentationTool(block.name) && !isPermissionResolved(block)) return false
  if (hasSubagentGroup(block)) return false
  if (getToolIcon(block.name).category === 'agent') return false
  return true
}

/** A thinking chip is folded like a tool call: leaving it outside splits the
 *  transcript into pill / chip / pill for the same stretch of work. */
function isFoldableThinking(block: any): boolean {
  if (block?.type !== 'thinking') return false
  if (isChildBlock(block)) return false
  if (memberGroupNameOf(block)) return false
  return true
}

const toolGroups = computed(() => {
  if (props.disableToolGroups) return { groups: [], byIndex: new Map<number, ToolCallGroup>() }
  if (!localConfig.compactToolCalls) return { groups: [], byIndex: new Map<number, ToolCallGroup>() }
  return buildToolCallGroups(props.blocks, {
    isTool: isFoldableTool,
    isThinking: isFoldableThinking,
    describe: (block) => ({
      name: toolDisplayName(block.name, block.input, block.display_name),
      // cardSummary, not toolCallSummary: a folded TaskOutput/TaskStop row must
      // describe the background task exactly like the unfolded pill does,
      // otherwise folding (on by default) brings the bare id back (issue #682).
      summary: cardSummary(block),
      category: getToolIcon(block.name).category,
      toolName: block.name || '',
    }),
    // The settled row's "last step" line. Resolved here, once per rebuild,
    // instead of in the row on every streamed frame.
    displayName: (block) => toolDisplayName(block.name, block.input, block.display_name),
    summarize: (block) => cardSummary(block),
    // A denied permission carries status 'error' but is not a failure — the
    // user rejected it, the command never ran. Keep it out of "N failed".
    isFailure: (block) => block?.status === 'error' && !isDeniedPermission(block),
  })
})

/** What a screen reader announces for the row.
 *
 *  The row IS the unfold control, so the label has to say what it unfolds
 *  ("已完成 12 步 · 2 次失败") AND what pressing it does. It used to claim
 *  "已完成 N 步" while N steps were still in flight — the visible text said
 *  "第 2 步" — so the reader was told the run had finished. A live run now says
 *  where it is instead, and keeps its failed / interrupted counts: those are
 *  facts, not a verdict. Thoughts are not counted, so they are not mentioned
 *  either. */
function toolGroupAriaLabel(group: ToolCallGroup): string {
  const parts: string[] = []
  const head = groupHead(group)
  if (isGroupHeaderSummary(isToolGroupOpen(group), isGroupRunning(group))) parts.push(head.title)
  else if (group.runningIndex && group.runningQueued) parts.push(t('chat.contentBlocks.toolGroupQueued', { count: group.runningIndex, name: head.title }))
  else if (group.runningIndex) parts.push(t('chat.contentBlocks.toolGroupRunning', { count: group.runningIndex, name: head.title }))
  else parts.push(head.title)
  if (group.failedCount > 0) {
    parts.push(t('chat.contentBlocks.toolGroupFailed', { count: group.failedCount }))
  } else if ((group.interruptedCount || 0) > 0) {
    parts.push(t('chat.contentBlocks.toolGroupInterrupted', { count: group.interruptedCount }))
  }
  parts.push(
    isToolGroupOpen(group)
      ? t('chat.contentBlocks.toolGroupCollapse')
      : t('chat.contentBlocks.toolGroupExpand'),
  )
  return parts.join(' · ')
}

/** How many steps the run took — "已完成 12 步", the same shape a sub-agent row
 *  uses. A run made only of thinking chips has no steps; it falls back to the
 *  chip's own name rather than claiming "已完成 0 步". */
function toolGroupStepLabel(group: ToolCallGroup): string {
  if (group.toolCount <= 0) return t('chat.message.deepThinking')
  return t('chat.contentBlocks.toolGroupSteps', group.toolCount, { named: { count: group.toolCount } })
}

/** Whether the header is a static summary (step count) instead of a live mirror
 *  of the step that is running: always once the run settles, and always while it
 *  is unfolded. Takes the two flags (rather than the group) so the row's single
 *  `groupHead()` evaluation can pass the ones it already resolved. */
function isGroupHeaderSummary(open: boolean, running: boolean): boolean {
  return open || !running
}

/** The line under the label: the running tool's own summary, or — once the run
 *  has settled — the last step's, so a folded run still says WHAT it did
 *  ("Run command · rebuild the frontend") instead of leaving only a count.
 *  Nothing while unfolded: the body underneath shows every step. */
function toolGroupDetailFor(group: ToolCallGroup, summaryHeader: boolean): string {
  if (isToolGroupOpen(group)) return ''
  if (group.runningIndex) return group.runningSummary
  // Between steps only a thought is live — that chip has no summary of its own,
  // and the previous step's line under it would read as the thought's.
  if (!summaryHeader) return ''
  // Folded away in `buildToolCallGroups` (it rescans the run once, there)
  // instead of here: this row is re-rendered on every streamed frame, and
  // walking the run from its end each time meant the same scan twice per frame
  // (once for the `v-if`, once for the text).
  return group.lastStepDetail
}

/** A run is still running while a tool OR a thinking chip in it is unfinished.
 *  The thinking half is gated on the live message: a finished turn can leave a
 *  tail thinking block that never got its done event. */
function isGroupRunning(group: ToolCallGroup): boolean {
  return !!group.runningIndex || (group.runningThinking && props.streaming)
}

/** Accent of the row: the running tool's category; the deep-thinking purple
 *  while only a thinking chip runs (so the bar matches that chip's colour);
 *  none (neutral) once the header is a summary — a summary must not keep
 *  changing colour as steps come and go underneath it. */
function groupAccentCategoryFor(group: ToolCallGroup, summaryHeader: boolean): string | undefined {
  if (summaryHeader) return undefined
  if (group.runningIndex) return group.runningCategory || undefined
  return 'thinking'
}

/** Leading glyph: the running tool's own icon; the deep-thinking brain while
 *  only a thinking chip runs (the row then IS that chip); the generic stack
 *  glyph once the header is a summary — a finished run mixes categories, so no
 *  single tool's icon can stand for it.
 *
 *  A run with NO tools is all thoughts: its summary is "深度思考", so the stack
 *  glyph (which says "a run of steps") would contradict the label. */
function groupLeadingIconFor(group: ToolCallGroup, summaryHeader: boolean, running: boolean) {
  if (group.toolCount <= 0) return Brain
  if (summaryHeader) return Layers
  // A live thought between steps: the row IS that chip.
  if (!running) return Brain
  if (group.runningToolName) return getToolIcon(group.runningToolName).icon
  return Brain
}

/** Everything the header row derives, resolved ONCE per render.
 *
 *  The four branches all start from the same question — "is this header a
 *  summary or the live step?" — and each used to ask it again (and the detail
 *  scan twice more), on a row that re-renders per streamed frame. Template code
 *  has no local variables, so callers read the fields off one object instead of
 *  calling four functions: `v-if="groupHead(g).detail"` and
 *  `:text="groupHead(g).detail"` are the same computed value, not two calls. */
interface ToolGroupHeadParts {
  title: string
  detail: string
  icon: unknown
  category: string | undefined
}

const toolGroupHeadCache = new WeakMap<ToolCallGroup, { open: boolean; running: boolean; parts: ToolGroupHeadParts }>()

function groupHead(group: ToolCallGroup): ToolGroupHeadParts {
  const open = isToolGroupOpen(group)
  const running = isGroupRunning(group)
  const cached = toolGroupHeadCache.get(group)
  // Cache only what the group itself cannot change (its members are rebuilt by
  // buildToolCallGroups on every change). The open flag lives on this component
  // and the streaming flag on the props, so both are part of the key.
  if (cached && cached.open === open && cached.running === running) return cached.parts
  const summaryHeader = isGroupHeaderSummary(open, running)
  const parts: ToolGroupHeadParts = {
    title: summaryHeader
      ? toolGroupStepLabel(group)
      : group.runningIndex
        ? group.runningName
        : t('chat.message.deepThinking'),
    detail: toolGroupDetailFor(group, summaryHeader),
    icon: groupLeadingIconFor(group, summaryHeader, running),
    category: groupAccentCategoryFor(group, summaryHeader),
  }
  toolGroupHeadCache.set(group, { open, running, parts })
  return parts
}

/**
 * Whether this run swallowed the message's LAST block and that block is a
 * thinking chip. `ChatMessageItem` suppresses its own cancelled/stopped marker
 * when the tail block is thinking (the chip renders one inline instead), so in
 * this shape the row has to carry it — otherwise neither one shows.
 */
function groupHidesTailThinking(group: ToolCallGroup): boolean {
  return group.end === props.blocks.length - 1 && props.blocks[group.end]?.type === 'thinking'
}

/** The thinking chip inside this run that is streaming right now, if any.
 *
 *  A folded run hides its body, so a live thought would leave nothing but the
 *  row's ring — the reasoning disappears exactly while it is being produced.
 *  The row therefore streams that chip's content underneath itself (the row
 *  already IS the chip's header), and the chevron still unfolds the whole run.
 *
 *  Only when NO tool runs: a live thought between steps is the run's current
 *  step, but once a tool takes over the row is that tool's pill and the
 *  reasoning is no longer what the reader is watching. */
function liveThinkingOf(group: ToolCallGroup): { bi: number; block: any } | null {
  if (!props.streaming) return null
  if (group.runningIndex) return null
  for (let bi = group.end; bi >= group.start; bi--) {
    const block = props.blocks[bi]
    if (block?.type === 'thinking' && !block.done) return { bi, block }
  }
  return null
}

// Open state lives on the component, not in `expandedTools`: it is a reading
// preference for this transcript, and it must not collide with tool-detail keys.
const openToolGroups = ref<Record<string, boolean>>({})
function toolGroupKeyOf(group: ToolCallGroup): string {
  return 'tg-' + stableBlockKey(group.start, props.blocks[group.start])
}
function isToolGroupOpen(group: ToolCallGroup): boolean {
  return !!openToolGroups.value[toolGroupKeyOf(group)]
}

/** Runs whose body has been mounted at least once. Kept mounted afterwards so
 *  the fold animation has something to fold on the way out — unmounting on
 *  collapse would make the body vanish instead of closing. A run the user never
 *  opened instantiates nothing. */
const mountedToolGroups = reactive<Record<string, boolean>>({})
function isToolGroupMounted(group: ToolCallGroup): boolean {
  const k = toolGroupKeyOf(group)
  if (isToolGroupOpen(group)) mountedToolGroups[k] = true
  return !!mountedToolGroups[k]
}

function toggleToolGroup(group: ToolCallGroup) {
  const key = toolGroupKeyOf(group)
  if (openToolGroups.value[key]) delete openToolGroups.value[key]
  else openToolGroups.value[key] = true
}

/**
 * The loop source. A folded run yields ONE `group` item; unfolding it also
 * yields a `block` item per member so they render exactly as before.
 *
 * `bi` is always the ORIGINAL index into props.blocks — every consumer of it
 * (`key()`, `absIdx()`, `askKeyForBlock()`, the tool-detail drawer) keeps
 * pointing at the right block.
 */
const renderItems = computed(() => {
  const out: Array<{
    kind: 'group' | 'block'
    block: any
    bi: number
    group?: ToolCallGroup
    liveThinking?: { bi: number; block: any } | null
    itemKey: string
  }> = []
  const { byIndex } = toolGroups.value
  for (let bi = 0; bi < props.blocks.length; bi++) {
    const block = props.blocks[bi]
    const group = byIndex.get(bi)
    if (!group) {
      out.push({ kind: 'block', block, bi, itemKey: stableBlockKey(bi, block) })
      continue
    }
    if (group.start === bi) {
      out.push({
        kind: 'group',
        block,
        bi,
        group,
        // Resolved here, once per rebuild, for the same reason as the head
        // parts: the row re-renders per streamed frame and the template has no
        // local to hold it.
        liveThinking: liveThinkingOf(group),
        itemKey: 'tg-' + stableBlockKey(bi, block),
      })
    }
  }
  return out
})

/** The blocks of one folded run, in order. Kept as a function (not a field on
 *  the render item) so the nested instance always sees the current slice. */
function groupMembers(group: ToolCallGroup): any[] {
  return props.blocks.slice(group.start, group.end + 1)
}

function handleThinkingClick(block: any, bi: number) {
  const blockKey = stableBlockKey(bi, block)
  if (isThinkingCollapsed(block, bi)) {
    // Expand inline with animation
    expandingThinking.value[blockKey] = true
    thinkingExpanded.value[blockKey] = true
    invalidateBlockHtml()
    // Slim block (think_id, no text): lazy-load the thinking text on expand.
    // Provisional while the turn runs: a block can be `done` and still grow (the
    // accumulator has no done check), so reading now may only get a prefix —
    // flagged so the auto-load refetches the final text once the turn ends.
    if (!block.text && block.think_id) {
      thinkingContent.loadThinking(block.think_id, props.msgId, props.sessionId, props.streaming)
        .catch(() => { /* error surfaced via errors ref */ })
    }
    // Clean up expanding state after animation
    const t = setTimeout(() => {
      delete expandingThinking.value[blockKey]
    }, EXPAND_TRANSITION_MS)
    _collapseTimers.push(t)
  } else if (isThinkingExpandedDone(block, bi)) {
    // Retry failed lazy-load when clicking an error-state slim block;
    // otherwise collapse.
    if (!block.text && block.think_id && thinkingContent.errors.value[block.think_id]) {
      thinkingContent.loadThinking(block.think_id, props.msgId, props.sessionId, props.streaming)
        .catch(() => { /* error surfaced via errors ref */ })
    } else {
      triggerThinkingCollapse(blockKey)
    }
  }
}

/** Whether a thinking block should show inline streaming content.
 *  Thinking blocks can be marked as done via the `thinking_done` SSE event
 *  (ACP backend), which sets `block.done = true`. When explicitly done, the
 *  spinner and inline content should hide immediately. Otherwise, fall back
 *  to the message-level `streaming` prop. */
function isThinkingStreaming(block: any) {
  if (block.done) return false
  return props.streaming
}

/** Whether a thinking block is done (not streaming) but still expanded with inline content visible. */
function isThinkingExpandedDone(block: any, bi: number) {
  if (isThinkingStreaming(block)) return false
  if (collapsingThinking.value[stableBlockKey(bi, block)]) return false
  return !!thinkingExpanded.value[stableBlockKey(bi, block)]
}

/** Whether a thinking block is collapsed to a chip (done, not streaming, not expanded, not collapsing). */
function isThinkingCollapsed(block: any, bi: number) {
  if (isThinkingStreaming(block)) return false
  if (collapsingThinking.value[stableBlockKey(bi, block)]) return false
  if (thinkingExpanded.value[stableBlockKey(bi, block)]) return false
  return !props.streaming || block.done // block is done
}

/** Whether the given block index is the last block in the blocks array. */
function isLastBlock(bi: number) {
  return bi === (props.blocks?.length || 0) - 1
}

// ── Thinking block collapse/expand animation state ──
const collapsingThinking = ref<Record<string, any>>({})   // { [blockKey]: true } for blocks mid-collapse
const expandingThinking = ref<Record<string, any>>({})    // { [blockKey]: true } for blocks mid-expand
const thinkingExpanded = ref<Record<string, any>>({})     // { [blockKey]: true } — completed blocks that are still expanded (only collapses on manual click)
let _collapseElKeys = new Set<string>()       // blockKeys of thinking blocks tracked during streaming
let _collapseTimers: ReturnType<typeof setTimeout>[] = []             // setTimeout IDs for collapse animation (cleaned up on unmount)

// Animation constants
const EXPAND_TRANSITION_MS = 300     // ms — expand animation duration
const COLLAPSE_TRANSITION_MS = 350   // ms — collapse animation duration

/** Trigger the collapse animation for a completed thinking block. */
function triggerThinkingCollapse(blockKey: string) {
  // Mark as collapsing — this removes thinking-content-open from the wrapper,
  // triggering the CSS grid 0fr transition. We also clear thinkingExpanded so
  // the wrapper transitions from 1fr→0fr immediately.
  collapsingThinking.value[blockKey] = true
  delete thinkingExpanded.value[blockKey]
  invalidateBlockHtml()
  // After transition completes, clean up collapsing state
  const t = setTimeout(() => {
    delete collapsingThinking.value[blockKey]
  }, COLLAPSE_TRANSITION_MS)
  _collapseTimers.push(t)
}

/** Track thinking block keys during streaming for collapse animation. */
function setThinkingRef(key: string, el: any) {
  if (el) {
    _collapseElKeys.add(key)
  } else {
    _collapseElKeys.delete(key)
  }
}

// ── Thinking inline-content scroll follow ──
// The streaming thinking box is a fixed-height (`max-height` + `overflow-y`)
// scroll container. Each streaming render batch rewrites its innerHTML and the
// browser keeps the old scrollTop, so new reasoning lines accumulate below the
// viewport unless we re-pin the box to the bottom. Follow is per-block: the box
// follows the live stream while the user is at its bottom, and stops as soon as
// they scroll away to read earlier reasoning.
const thinkingInlineEls = new Map<string, HTMLElement>()
let thinkingScrollLeft: Record<string, boolean> = {}

function setThinkingInlineRef(key: string, el: any) {
  if (el) {
    thinkingInlineEls.set(key, el as HTMLElement)
  } else {
    thinkingInlineEls.delete(key)
    delete thinkingScrollLeft[key]
  }
}

/** User scrolled inside a thinking box: re-sample the per-block follow latch
 *  from the distance to the bottom. Distance-only (no direction test) for the
 *  same reason as the outer chat list — a 1px layout nudge during streaming
 *  must not be mistaken for a deliberate scroll up. */
function handleThinkingInlineScroll(key: string, event: Event) {
  const el = event.currentTarget as HTMLElement
  const dist = el.scrollHeight - el.scrollTop - el.clientHeight
  thinkingScrollLeft[key] = isThinkingUserAwayFromBottom(dist)
}

/** After a streaming content update, pin each live thinking box to its bottom
 *  unless the user is reading earlier reasoning in that box. Only boxes still
 *  mid-stream follow — finished boxes that merely remain in the DOM (collapsed
 *  or user-expanded) must keep their manual position. */
function followThinkingScrollToBottom() {
  nextTick(() => {
    for (const [key, el] of thinkingInlineEls) {
      if (!el) continue
      const isStreamingLive = !!el.closest('.chat-thinking')?.classList.contains('thinking-streaming')
      if (!isStreamingLive) continue
      if (thinkingScrollLeft[key]) continue
      // Only follow boxes whose content is actually overflowing (a short box
      // with no scrollbar must not be forced — scrollTop is 0 either way).
      if (el.scrollHeight <= el.clientHeight) continue
      el.scrollTop = el.scrollHeight
    }
  })
}

/** Click inside expanded tool-detail: dispatch to tool action handlers first, then fall through to generic behavior. */
function handleToolDetailClick(event: Event) {
  // Read-only (share) mode: never dispatch a tool action. handleToolAction can
  // POST to the server (permission respond, ask-question submit), which an
  // anonymous viewer must not do and which would fail anyway.
  if (props.readOnly) return

  // Try tool-specific action handler first (via data-tool-name on the .tool-detail container)
  const el = event.currentTarget as HTMLElement | null
  const toolName = el?.dataset?.toolName
  if (toolName && handleToolAction(toolName, event as any, emit as any)) {
    if (isPermissionApproval(toolName)) settlePermissionFromClick(el, event)
    return
  }
  // Allow file-open buttons, file-path spans, commit-hash elements, and table rows to bubble
  const target = event.target as HTMLElement
  if (target.closest('.chat-file-open-btn') || target.closest('.chat-file-path') || target.closest('a[href]') || target.closest('.chat-commit-hash, .chat-commit-open-btn') || target.closest('.chat-worktree-btn') || target.closest('tbody tr[data-row-idx]')) {
    return
  }
  event.stopPropagation()
}

/**
 * Settle the permission block the moment the user answers it, so the card
 * collapses into its pill immediately (approved → green badge, denied → red).
 *
 * The server's tool_result frame carries no `output` (toolResultPayload omits
 * it for every tool), so the live block would only ever learn `done = true` and
 * `isPermissionResolved` would stay false — the card would sit there until a
 * reload re-read the DB block, which DOES carry the output. The action handler
 * only paints the DOM, so the block itself has to be updated here.
 *
 * A failed POST leaves this optimistic state; that matches the existing
 * optimistic button text, and the next reload reconciles with the server.
 */
function settlePermissionFromClick(cardEl: HTMLElement | null, event: Event) {
  const btn = (event.target as HTMLElement | null)?.closest?.('.permission-btn') as HTMLElement | null
  if (!btn) return
  const id = cardEl?.dataset?.toolCallId
  if (!id) return
  const block = props.blocks.find((b) => b?.type === 'tool_use' && b.id === id)
  if (!block) return
  const kind = btn.dataset?.kind || ''
  const denied = kind === 'reject_once' || kind === 'reject_always'
  block.done = true
  block.status = denied ? 'error' : 'success'
  block.output = denied ? 'Cancelled' : 'Approved'
}

function handleToolDetailInput(event: Event) {
  // Typing in the supplementary field also persists the note, so it survives a
  // re-render (the field itself is part of the v-html body).
  if (handleAskSupplementaryInput(event)) return
  const target = event.target as HTMLElement
  const askView = target.closest('.ask-question-view')
  if (askView) {
    updateAskSubmitState(askView)
  }
}

/**
 * Ctrl/Cmd+Enter inside an ask card submits it, so the answer needs no reach for
 * the button. Bound on the same container as the click handler, which is what
 * scopes it to "the card the keystroke happened in" — several cards (chat list,
 * tool-detail drawer) can be on screen at once.
 *
 * Read-only (share) mode never dispatches, for the same reason
 * handleToolDetailClick bails: the emit would try to POST to an auth-protected
 * endpoint from an anonymous viewer.
 */
function handleToolDetailKeydown(event: KeyboardEvent) {
  if (props.readOnly) return
  handleAskSubmitShortcut(event, emit as any)
}

// The ask-card body is rebuilt from an HTML string whenever the rendered
// content changes (a loadHistory reload after switching tabs or backgrounding,
// a merged-card branch flip) OR the component is remounted wholesale.
//
// Both paths must be covered. ChatMessageList binds :key="listKey"
// (sessionId|msgs.length|first|last), so a message arriving — e.g. a reply that
// landed while the app was backgrounded — remounts the entire list. onUpdated
// does NOT fire on initial mount, and an AskUserQuestion card carries its input
// inline (interactive tool) so nothing triggers a later update: an update-only
// hook silently left the restored answer unapplied. Found via end-to-end
// testing in a real browser after the update-only version passed every test.
//
// `restoreAskStatesInContainer` returns immediately when the subtree holds no
// keyed card, so the streaming-frame cost is a single querySelectorAll.
const contentRootRef = ref<HTMLElement | null>(null)
function restoreAskStates() {
  const root = contentRootRef.value
  if (root) restoreAskStatesInContainer(root)
}
onMounted(() => nextTick(restoreAskStates))
onUpdated(restoreAskStates)

/**
 * Re-verify path/commit annotations in this component's own subtree.
 *
 * `data-path-type` is applied ONLY by `verifyFilePaths` mutating the live DOM —
 * it is never part of the HTML string that `StaticBlockCache` stores. The
 * pipeline schedules verification from `renderMarkdown`, which runs inside
 * `renderTextBlock`; on a cache hit `getBlockHtml` returns the stored string
 * before `renderTextBlock` is reached, so nothing re-schedules it.
 *
 * Every rebuild of the DOM from cached HTML therefore used to leave spans that
 * look annotated but do nothing when clicked. That happens on any `listKey`
 * change — a new message arriving remounts the whole list, as do `loadMore`
 * and session switches — which is why a hard refresh (empty cache → full
 * pipeline) appeared to fix it.
 *
 * Scoped to this component's root so the batch-exists request only covers
 * paths this subtree actually renders, and gated on the absence of
 * `data-path-type` so an already-verified span is not re-requested on every
 * streaming frame.
 */
function reverifyAnnotations() {
  const root = contentRootRef.value
  if (!root) return
  const paths: string[] = []
  const shas: string[] = []
  for (const el of root.querySelectorAll('.chat-file-path[data-file-path]:not([data-path-type])')) {
    const p = el.getAttribute('data-file-path')
    if (p) paths.push(p)
  }
  for (const el of root.querySelectorAll('.chat-commit-hash-pending[data-commit-sha]')) {
    const s = el.getAttribute('data-commit-sha')
    if (s) shas.push(s)
  }
  if (paths.length > 0) void verifyFilePaths([...new Set(paths)], root)
  if (shas.length > 0) void verifyCommitHashes([...new Set(shas)], root)
}
// A cache hit skips renderTextBlock, so this hook is the only thing that can
// re-verify on the update path. onMounted covers the list-remount path, where
// onUpdated never fires (same reason the ask-state hook above needs both).
onMounted(() => nextTick(reverifyAnnotations))
onUpdated(() => nextTick(reverifyAnnotations))

/**
 * Render any Mermaid blocks this component still holds as raw source.
 *
 * The chat Mermaid pass is a ONE-SHOT render: `updateRenderedContents(true)`
 * schedules a single `renderMermaidInElement` on a `nextTick`
 * (useChatRender.ts), and that function only picks up
 * `pre.mermaid:not([data-rendered])`. Any `<pre class="mermaid">` written into
 * the DOM AFTER that pass is therefore never rendered and stays visible as raw
 * source. Two writers reliably land late:
 *
 *  - `listKey` embeds `messages.length` (ChatMessageList.vue), so a new message
 *    remounts the whole list, recreating every `pre.mermaid` from cached HTML.
 *  - The newest message's text block is re-patched by a late `v-html` write
 *    (throttled flush / cache upgrade), inserting its block after the pass.
 *
 * Measured on a real session: every cold load ended with exactly ONE leftover
 * `pre.mermaid`, always in the LAST assistant message — i.e. the diagram the
 * user had just asked for. Any later render pass converted it (which is why a
 * theme switch or session re-open appeared to "fix" it).
 *
 * Same shape as `reverifyAnnotations` above: scoped to this component's subtree
 * (so concurrent instances never race for the same element) and idempotent.
 * `onMounted` covers the list-remount path, where `onUpdated` never fires.
 *
 * Deliberately skipped while `streaming`: the fence is still incomplete
 * mid-stream, and the post-streaming pass owns that first render. The
 * synchronous guard keeps the lazy 608KB Mermaid import out of the update path
 * when there is nothing to do.
 */
function renderPendingMermaid() {
  if (props.streaming) return
  const root = contentRootRef.value
  if (!root || !root.querySelector('pre.mermaid:not([data-rendered])')) return
  void renderMermaidInElement(root, 'chat-mermaid-block')
}
onMounted(() => nextTick(renderPendingMermaid))
onUpdated(() => nextTick(renderPendingMermaid))

// ── Throttled streaming render ──
// Rendered-HTML cache for streaming text/thinking blocks, keyed by stable block
// key. Deliberately a `shallowRef<Map>` rather than a `ref<Record>`:
//
//  * A deep `ref` proxies the whole record, so every `cache.value[key]` read in
//    the template went through Vue's reactive `get` trap — and each write
//    replaced the object (`{ ...cache, [k]: v }`), re-proxying all entries. On
//    the message that produced the 2026-09-20 freeze trace (241 blocks, ~180
//    stream events/s) that was tens of thousands of proxy allocations per
//    second, showing up as reactive-`get` self time plus GC.
//  * `shallowRef` still triggers on `.value = newMap`, so the template
//    re-renders after a throttled flush exactly as before — it just does not
//    pay per-key proxy cost, because the Map it hands back is raw.
//
// Always assign a NEW Map (never mutate in place): `shallowRef` only tracks
// `.value` assignment.
const blockHtmlCache = shallowRef<Map<string, string>>(new Map())
// Source text behind each cache entry. The flush reuses the cached HTML when the
// source is unchanged instead of re-running marked + DOMPurify for every block
// every 300ms — in a long turn with concurrent sub-agents that was thousands of
// sanitize passes per flush, freezing the main thread for seconds.
// Kept non-reactive (a Map) so it never triggers the blockHtmlCache watcher.
const _blockHtmlSource = new Map<string, string>()
let _throttleTimer: ReturnType<typeof setTimeout> | null = null
let _throttlePending = false
const THROTTLE_MS = 300
// How many trailing blocks count as "currently visible" while streaming, for
// the done-block auto-load. The live path keeps the newest reasoning rendered
// open, so those must load without a click; anything further back is a
// collapsed chip and loads on expand instead. Keeps a long turn from firing one
// request per finished block on every render.
const DONE_AUTOLOAD_TAIL = 6
const _blockFlushScheduler = new StreamFrameScheduler()

/**
 * Options for rendering a thinking block WHILE streaming.
 *
 * Deliberately identical to the text-block streaming path (`renderTextBlock`
 * with streaming=true): both enhancements are skipped. The two paths used to
 * diverge — text skipped path annotation, thinking kept it — and that
 * asymmetry was not a decision, just two independently-evolved call sites.
 *
 * What the divergence cost: a turn routinely names a file BEFORE writing it.
 * The thinking block annotated that path mid-stream, verified it against a
 * not-yet-created file and cached 'none'; when the turn's final text then
 * reported the same path, verification hit the cached 'none' and STRIPPED the
 * annotation — the file existed, the path stayed dead until a hard refresh.
 * The turn-end `invalidateNegativePathCache()` below only papered over it.
 *
 * Nothing is lost: once streaming ends the block takes the non-streaming
 * branch and is annotated in full, and `reverifyAnnotations` covers the
 * paths `renderMarkdownHtml` discards.
 */
const THINKING_STREAMING_OPTS = { skipEnhancements: true, skipKatex: true, unresolvedLocalImages: true } as const

/**
 * The text a thinking block should render during streaming.
 *
 * Thin wrapper over the shared `thinkingRenderSource` that supplies the
 * lazy-loaded prefix from the thinking-text cache. Both render paths (this
 * component's `getThinkingHtml` and the throttled `flushBlockHtml`) go through
 * it so they can never disagree about a block's content — see the helper's doc
 * for what that divergence cost.
 */
function thinkingSource(block: any): string {
  return thinkingRenderSource(block, block?.think_id ? thinkingContent.cachedText(block.think_id) : undefined)
}

/** Drop every cached block's HTML and its source, forcing a full re-render.
 *  Use this instead of assigning `blockHtmlCache.value = new Map()` directly —
 *  clearing only the HTML would leave the source map matching, and the next
 *  flush would treat the (now empty) cache as up to date and render nothing. */
function invalidateBlockHtml() {
  blockHtmlCache.value = new Map()
  _blockHtmlSource.clear()
}

function flushBlockHtml() {
  _throttleTimer = null
  if (!_throttlePending) return
  // Skip rendering when panel not visible
  if (!props.active) {
    _throttlePending = false
    return
  }
  _throttlePending = false
  // Schedule the actual work in the next rAF to coalesce with
  // other streaming updates (debouncedRender, scrollTick).
  _blockFlushScheduler.schedule('flush', () => {
    const flushStartedAt = performance.now()
    const prevCache = blockHtmlCache.value
    const newCache = new Map<string, string>()
    // Rebuilt in the same pass so entries for blocks that disappeared
    // (content_reset, merge, rewind) don't linger and wrongly mark a future
    // same-keyed block as already rendered.
    const newSources = new Map<string, string>()
    for (let i = 0; i < (props.blocks?.length || 0); i++) {
      const block = props.blocks[i]
      // Sub-agent children are not rendered in this flat loop (the template
      // skips them via isChildBlock and mounts them inside their parent's
      // recursive group). Rendering their markdown here would compute HTML
      // that never reaches the DOM — measured at 98.4% of all text/thinking
      // blocks in a concurrent-subagent turn, i.e. the bulk of the freeze.
      if (isChildBlock(block)) continue
      if (block.type === 'text') {
        const key = stableBlockKey(i, block)
        const src = block.text ?? ''
        // Unchanged source → reuse the existing HTML (no marked/DOMPurify).
        const cached = prevCache.get(key)
        if (_blockHtmlSource.get(key) === src && cached !== undefined) {
          newCache.set(key, cached)
        } else {
          // streaming=true: deferred rendering — pure markdown only
          newCache.set(key, props.renderTextBlock(block.text, props.msgId, i, true))
        }
        newSources.set(key, src)
      } else if (block.type === 'thinking') {
        const key = `t-${stableBlockKey(i, block)}`
        // The SOURCE must match what getThinkingHtml renders, not just block.text.
        // A thinking block can carry a lazy-loaded prefix (think_id → chat_thinking)
        // that is stitched onto its live deltas — so its rendered text is
        // mergeThinkingPrefix(cachedText, block.text), not block.text. Using
        // block.text here made this throttled flush render the block WITHOUT its
        // prefix, while the normal render path (getThinkingHtml) rendered it WITH
        // the prefix. The two alternate every ~300ms, so the block visibly
        // blanked and refilled on a loop — the reported "flashes every few
        // seconds, looks like it clears and reloads, no new text appears".
        const src = thinkingSource(block)
        const cached = prevCache.get(key)
        if (_blockHtmlSource.get(key) === src && cached !== undefined) {
          newCache.set(key, cached)
        } else {
          // Thinking blocks use renderMarkdownHtml during streaming. Same
          // options as a streaming text block — see THINKING_STREAMING_OPTS.
          newCache.set(key, renderMarkdownHtml(src, THINKING_STREAMING_OPTS))
        }
        newSources.set(key, src)
      }
    }
    blockHtmlCache.value = newCache
    _blockHtmlSource.clear()
    for (const [k, v] of newSources) _blockHtmlSource.set(k, v)
    // Throttled render flush can change content height (paragraph wrapping, code blocks, etc.)
    // without a corresponding onScrollBottom call from the stream handler. Notify the parent
    // so it can re-sync the scroll position if the user is at the bottom.
    emit('render-flush')
    // A streaming turn re-runs this every ~300ms; if each pass is expensive the
    // throttle never gets a quiet frame and the thread stays blocked. Naming it
    // separates "the stream is heavy" from "one huge block was rendered".
    recordSlowOp('streamFlush', performance.now() - flushStartedAt, `blocks=${newCache.size}`)
  })
}

function getBlockHtml(bi: number, block: any) {
  const ai = absIdx(bi)
  // A text block persisted with empty content has no `text` key at all
  // (ContentBlock.Text is `omitempty` on the Go side), so block.text is
  // undefined here. Normalize once: every path below (cache key, markdown
  // pipeline) expects a string, and an undefined used to throw inside the
  // cache key builder and blank the entire message.
  const text: string = block.text ?? ''
  if (!props.streaming) {
    // Non-streaming: full pipeline with cache
    if (props.staticBlockCache) {
      // Read the scope before the lookup: this both keys the entry correctly
      // and registers the render-time dependency on projectRoot/locale.
      const scope = cacheScope.value
      const cached = props.staticBlockCache.get(props.msgId, ai, text, scope)
      if (cached !== undefined) {
        return cached
      }
      // First render: use full pipeline directly — no deferred rendering.
      // Deferred rendering (skipEnhancements=true → scheduleUpgrade) causes
      // scrollHeight to change after initial paint, creating a visible "snap"
      // when scrollToBottom corrects for the height difference.
      const fullHtml = props.renderTextBlock(text, props.msgId, ai, false, false)
      props.staticBlockCache.set(props.msgId, ai, text, fullHtml, false, scope)
      return fullHtml
    }
    return props.renderTextBlock(text, props.msgId, ai, false)
  }
  // Streaming + panel not visible: skip expensive markdown parsing
  if (!props.active) {
    return ''
  }
  // Streaming: deferred rendering with throttling
  const key = stableBlockKey(bi, block)
  const src = text
  const cache = blockHtmlCache.value
  const cached = cache.get(key)
  if (cached !== undefined) {
    // Only re-render when the source actually changed. Re-rendering on every
    // template pass (which the flush itself triggers by replacing the cache)
    // re-armed the 300ms timer forever, so a long turn never stopped
    // re-running marked + DOMPurify. An unchanged block just serves its HTML.
    if (_blockHtmlSource.get(key) === src) {
      return cached
    }
    if (!_throttleTimer) {
      // Copy-on-write: the flush reads the previous Map, and the template may
      // read the new one mid-pass, so never mutate the Map in place.
      const newCache = new Map(cache)
      newCache.set(key, props.renderTextBlock(text, props.msgId, ai, true))
      blockHtmlCache.value = newCache
      // The write above is fresh for this text — record it so the next flush
      // does not re-render (and so it is not treated as stale).
      _blockHtmlSource.set(key, src)
      _throttleTimer = setTimeout(flushBlockHtml, THROTTLE_MS)
    } else {
      _throttlePending = true
    }
    return blockHtmlCache.value.get(key) ?? ''
  }
  const html = props.renderTextBlock(text, props.msgId, ai, true)
  const withHtml = new Map(cache)
  withHtml.set(key, html)
  blockHtmlCache.value = withHtml
  _blockHtmlSource.set(key, src)
  return html
}

/** Get HTML for thinking block content.
 *
 *  A block can hold BOTH a lazy-loaded prefix (think_id → chat_thinking) and
 *  live deltas (text). That happens when a block's think_id is adopted from the
 *  DB marker on a session switch: the prefix is everything flushed before the
 *  switch, `text` is what arrived after. Rendering only `text` dropped the
 *  prefix — the reported "same block, front half gone, continues from the
 *  middle". mergeThinkingPrefix stitches them (trimming any overlap).
 *
 *  Slim blocks with no live text render purely from the lazy-load cache. */
function getThinkingHtml(bi: number, block: any) {
  // Read-only hosts (the public share page) render a settled snapshot: every
  // thinking block starts collapsed and is hidden by CSS, yet `v-html` would
  // still run full markdown + DOMPurify rendering for text nobody can see. A
  // shared conversation routinely carries megabytes of reasoning across
  // hundreds of blocks (measured: 4.4 MB / 134k DOM nodes on a 49-message
  // thread = ~7s of blocked main thread), so here a collapsed block renders
  // nothing and materializes only when the user expands it.
  //
  // Scoped to readOnly on purpose: the interactive app's streaming path calls
  // this every frame and its collapse animation repaints the content for the
  // 350ms grid transition, so that path is left exactly as it was.
  if (props.readOnly && isThinkingCollapsed(block, bi)) return ''

  const src = thinkingSource(block)
  if (src) {
    return getThinkingTextHtml(src, bi, block)
  }
  if (block.think_id) {
    if (thinkingContent.errors.value[block.think_id]) {
      return `<div class="thinking-load-error"><span>${t('chat.contentBlocks.thinkingLoadFailed')}</span><button class="thinking-retry-btn" onclick="this.closest('.chat-thinking').querySelector('.thinking-header').click()">${t('chat.contentBlocks.retry')}</button></div>`
    }
    return '<div class="placeholder-dots"><span></span><span></span><span></span></div>'
  }
  return ''
}

/** Existing throttled streaming/inline render path (unchanged behavior). */
function getThinkingTextHtml(text: string, bi: number, block: any) {
  if (!props.streaming || !props.active) {
    return renderMarkdownHtml(text)
  }
  // Streaming: skip KaTeX and path annotation (formulas incomplete, and the
  // file a turn names may not be written yet — see THINKING_STREAMING_OPTS).
  const streamingOpts = THINKING_STREAMING_OPTS
  const cacheKey = `t-${stableBlockKey(bi, block)}`
  // Streaming: deferred rendering with throttling (same pattern as text blocks)
  const cache = blockHtmlCache.value
  const cached = cache.get(cacheKey)
  if (cached !== undefined) {
    // Unchanged source → serve the cached HTML instead of re-rendering (and
    // re-arming the timer) on every template pass. See getBlockHtml.
    if (_blockHtmlSource.get(cacheKey) === text) {
      return cached
    }
    if (!_throttleTimer) {
      const newCache = new Map(cache)
      newCache.set(cacheKey, renderMarkdownHtml(text, streamingOpts))
      blockHtmlCache.value = newCache
      _blockHtmlSource.set(cacheKey, text ?? '')
      _throttleTimer = setTimeout(flushBlockHtml, THROTTLE_MS)
    } else {
      _throttlePending = true
    }
    return blockHtmlCache.value.get(cacheKey) ?? ''
  }
  const html = renderMarkdownHtml(text, streamingOpts)
  const withHtml = new Map(cache)
  withHtml.set(cacheKey, html)
  blockHtmlCache.value = withHtml
  _blockHtmlSource.set(cacheKey, text ?? '')
  return html
}

watch(() => props.streaming, (streaming, wasStreaming) => {
  if (wasStreaming && !streaming) {
    if (_throttleTimer) { clearTimeout(_throttleTimer); _throttleTimer = null }
    _throttlePending = false
    _blockFlushScheduler.cancelAll()
    // A turn routinely names a file BEFORE writing it. Whichever pass verifies
    // such a path while it does not exist yet caches 'none', and a cached
    // 'none' is never re-checked — so a later turn that creates the file and
    // reports it would hit the stale negative and have its annotation
    // stripped (only a hard refresh recovered it). Thinking blocks used to be
    // the mid-stream trigger; now that streaming skips enhancements, the
    // remaining ones are the post-streaming pass of an earlier turn and any
    // tool-detail markdown the user expanded before the file existed.
    //
    // Drop the negative entries before the post-streaming re-render below
    // re-verifies every span, so this turn's newly created files resolve.
    // Verified 'file'/'dir' entries are kept — a turn cannot invalidate them.
    invalidateNegativePathCache()
    // Collapse all completed thinking blocks when message ends
    for (const blockKey of _collapseElKeys) {
      delete thinkingExpanded.value[blockKey]
      delete expandingThinking.value[blockKey]
      delete collapsingThinking.value[blockKey]
    }
    // Streaming ended: release the inner-scroll follow latches so the next
    // streamed deep-think starts pinned to the bottom again.
    thinkingScrollLeft = {}
    // Clear throttle cache and force a full re-render of thinking HTML
    invalidateBlockHtml()
  }
})

// Watch for thinking blocks that become "done" mid-stream (via thinking_done SSE event).
// Only the block currently being streamed stays expanded — when its output
// completes it collapses immediately. Blocks the user manually expanded are kept open.
let _prevDoneKeys = new Set<string>()
// The watched value is a joined STRING, not a fresh array: a watcher returning an
// array is never `Object.is`-equal to its previous value, so it fired on every
// blocks mutation — invalidating the whole HTML cache on each streaming tick and
// defeating the incremental cache. A string compares by value, so this only runs
// on a real done-set change. Building it with map/filter/join also avoids the
// indexOf-per-thinking-block (O(n²) on a message with thousands of blocks).
watch(
  () => props.blocks.map((b: any, i: number) => (b?.type === 'thinking' && b.done ? stableBlockKey(i, b) : '')).filter(Boolean).join('|'),
  (joined: string) => {
    const doneKeys = joined ? joined.split('|') : []
    if (!props.streaming) {
      // Not streaming: nothing to collapse live; remember the done set for later.
      _prevDoneKeys = new Set(doneKeys)
      return
    }
    const doneSet = new Set(doneKeys)
    for (const key of doneKeys) {
      // Collapse only the blocks that JUST finished streaming (newly done),
      // skipping ones already collapsed/collapsing or manually expanded.
      if (_prevDoneKeys.has(key)) continue
      if (thinkingExpanded.value[key] || collapsingThinking.value[key]) continue
      triggerThinkingCollapse(key)
    }
    _prevDoneKeys = doneSet
    // Clear throttle cache so DOM re-renders with complete thinking content
    invalidateBlockHtml()
  },
)

// Reset cache when panel becomes active — allows re-render with fresh markdown
watch(() => props.active, (active) => {
  if (active) {
    invalidateBlockHtml()
    if (_throttleTimer) { clearTimeout(_throttleTimer); _throttleTimer = null }
    _throttlePending = false
  }
})

// Load the text of thinking blocks that must be visible NOW, without a click.
//
// A thinking block's reasoning lives in chat_thinking, and the content row only
// carries a slim {think_id} marker. getThinkingHtml renders that marker's block
// from the lazy-load cache; with no cache entry it falls through to
// placeholder-dots (three pulsing dots) — which the user reads as "this thinking
// block is stuck and never finishes".
//
// Three shapes need a load, and all three were previously unhandled or handled
// by a separate watcher:
//
//   in_progress  — the block is still streaming. Its already-emitted prefix must
//                  be fetched immediately or the block "continues from the
//                  middle". The snapshot may be incomplete, so it is cached as
//                  PROVISIONAL (see useThinkingContent) and replaced later.
//   done + provisional — the block finished while holding a provisional
//                  snapshot. That snapshot is a prefix of the finished
//                  reasoning, so it must be refetched; nothing else would ever
//                  replace it (the render path serves the cache whenever an
//                  entry exists). Reported case: a 25131-char reasoning frozen
//                  at its first 10175 chars.
//   done + never loaded — the block finished before this client looked at it.
//                  Every other path excluded it (in_progress does not match,
//                  provisional does not apply) and a chip showing only dots
//                  gives no reason to click. Observed 40120 times in one
//                  session's client.log as
//                  done=true cached=none loading=false err=none.
//
// Scoped to the blocks the live view actually renders open — an expanded block,
// or (while streaming) the tail — so a finished conversation does not bulk-load
// hundreds of collapsed blocks, and so the auto-load does not preempt the click
// path (a user expanding a FAILED block to retry must not silently receive the
// cached failure). Everything else keeps lazy-load-on-click.
watch(
  () => thinkingAutoLoadIds(props.blocks as ThinkingAutoLoadBlock[] | undefined, {
    streaming: props.streaming,
    cachedText: (id) => thinkingContent.cachedText(id),
    isProvisional: (id) => thinkingContent.isProvisional(id),
    hasError: (id) => !!thinkingContent.errors.value[id],
    tailCount: DONE_AUTOLOAD_TAIL,
  }).join('|'),
  (joined: string) => {
    if (!joined) return
    for (const entry of joined.split('|')) {
      // `p:` — the block is still streaming, so the result is provisional.
      const provisional = entry.startsWith('p:')
      const thinkId = entry.slice(2)
      thinkingContent.loadThinking(thinkId, props.msgId, props.sessionId, provisional)
        .then(() => {
          invalidateBlockHtml()
        })
        .catch((e) => { appLog.w(TAG, `thinking auto-load failed: msgId=${props.msgId} think_id=${thinkId}`, e) })
    }
  },
  { immediate: true },
)

// Follow the live stream inside each thinking box. The thinking HTML is served
// through v-html from blockHtmlCache; whenever the cache is rewritten during
// streaming the browser keeps the box's old scrollTop, so re-pin any live box
// to its bottom (unless the user scrolled up to read earlier reasoning there).
// flush:'post' runs after the v-html DOM update lands, so scrollTop assignment
// targets the freshly-rendered content.
watch(blockHtmlCache, () => {
  if (!props.streaming) return
  followThinkingScrollToBottom()
}, { flush: 'post' })

onUnmounted(() => {
  stopElapsedTimer()
  if (_throttleTimer) { clearTimeout(_throttleTimer); _throttleTimer = null }
  _blockFlushScheduler.cancelAll()
  _collapseTimers.forEach(t => clearTimeout(t))
  _collapseTimers = []
})
</script>

<style scoped>
.streaming-status {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}

.streaming-elapsed {
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
  font-variant-numeric: tabular-nums;
  line-height: 1;
}

.placeholder-dots {
  display: flex;
  gap: var(--space-2);
  align-items: center;
  padding: var(--space-4) 0 var(--space-2);
}
.placeholder-dots span {
  width: calc(7 * var(--dp)); height: 7px;
  border-radius: 50%;
  background: var(--text-muted, #999);
  animation: dot-bounce 1.2s infinite ease-in-out;
}
.placeholder-dots span:nth-child(1) { animation-delay: 0s; }
.placeholder-dots span:nth-child(2) { animation-delay: 0.2s; }
.placeholder-dots span:nth-child(3) { animation-delay: 0.4s; }

@keyframes dot-bounce {
  0%, 80%, 100% { transform: scale(0.6); opacity: var(--opacity-disabled); }
  40% { transform: scale(1); opacity: 1; }
}

/* Slim thinking block lazy-load error state */
.thinking-load-error {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-2) 0;
  font-size: var(--font-size-sm);
  color: #dc2626;
}

.thinking-retry-btn {
  border: 1px solid color-mix(in srgb, #ef4444 40%, var(--border-color));
  background: transparent;
  color: #dc2626;
  font-size: var(--font-size-xs);
  padding: 1px var(--space-4);
  border-radius: var(--radius-xs);
  cursor: pointer;
}

@media (hover: hover) {
  .thinking-retry-btn:hover {
    background: rgba(239, 68, 68, 0.08);
  }
}

/* Inline cancelled marker inside thinking header — always visible even when thinking is collapsed */
.chat-cancelled-mark-inline {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  background: var(--bg-tertiary, #f0f0f0);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  margin-left: auto;
}





.chat-error-card {
  display: flex;
  /* On a phone the text, the source chip and two buttons cannot share one row:
     the buttons refuse to shrink, so the text used to collapse to a one-character
     column. Wrapping puts the text on its own row and the actions below it. */
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-5);
  margin: var(--space-1) 0;
  border-left: 3px solid var(--color-red, #ef4444);
  background: color-mix(in srgb, var(--color-red, #ef4444) 8%, transparent);
}

.chat-error-card .error-icon {
  flex-shrink: 0;
  color: var(--color-red, #ef4444);
}

.chat-error-card .error-text {
  /* 12em is the point where a readable line no longer fits beside the actions;
     below it the text takes the whole row instead of shrinking to nothing. */
  flex: 1 1 12em;
  min-width: 0;
  overflow-wrap: anywhere;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--color-red, #dc2626);
}

/* The backend-declared sign-in instruction sits under the raw error, on its own
   line, in normal text colour: the error says what broke, this says what to do. */
.chat-error-card .error-login-hint,
.chat-warning-card .error-login-hint {
  display: block;
  margin-top: calc(3 * var(--dp));
  color: var(--text-primary);
  font-weight: var(--font-weight-normal);
  user-select: text;
}

:root[data-theme-base="dark"] .chat-error-card {
  border-left-color: var(--color-red, #f87171);
  background: color-mix(in srgb, var(--color-red, #f87171) 10%, transparent);
}

:root[data-theme-base="dark"] .chat-error-card .error-icon {
  color: var(--color-red, #f87171);
}

:root[data-theme-base="dark"] .chat-error-card .error-text {
  color: var(--color-red, #fca5a5);
}

.chat-warning-card {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-5);
  margin: var(--space-1) 0;
  border-left: 3px solid var(--color-yellow, #f59e0b);
  background: color-mix(in srgb, var(--color-yellow, #f59e0b) 8%, transparent);
}

.chat-warning-card .warning-icon {
  flex-shrink: 0;
  color: var(--color-yellow, #f59e0b);
}

.chat-warning-card .warning-text {
  flex: 1 1 12em;
  min-width: 0;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--color-yellow, #d97706);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

:root[data-theme-base="dark"] .chat-warning-card {
  border-left-color: var(--color-yellow, #fbbf24);
  background: color-mix(in srgb, var(--color-yellow, #fbbf24) 10%, transparent);
}

:root[data-theme-base="dark"] .chat-warning-card .warning-icon {
  color: var(--color-yellow, #fbbf24);
}

:root[data-theme-base="dark"] .chat-warning-card .warning-text {
  color: var(--color-yellow, #fcd34d);
}

.error-source-chip {
  flex-shrink: 0;
  margin-left: var(--space-4);
  padding: 1px var(--space-4);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  border-radius: var(--radius-full);
  line-height: var(--line-height-relaxed);
  white-space: nowrap;
}

/* Source-specific chip colors: agent = amber, clawbench = red, network = blue */
.error-source-chip.src-agent {
  color: var(--color-yellow, #d97706);
  background: color-mix(in srgb, var(--color-yellow, #f59e0b) 14%, transparent);
}

.error-source-chip.src-clawbench {
  color: var(--color-red, #dc2626);
  background: color-mix(in srgb, var(--color-red, #ef4444) 12%, transparent);
}

.error-source-chip.src-network {
  color: var(--color-info);
  background: color-mix(in srgb, var(--color-info) 12%, transparent);
}

:root[data-theme-base="dark"] .error-source-chip.src-agent {
  color: var(--color-yellow, #fcd34d);
}

:root[data-theme-base="dark"] .error-source-chip.src-clawbench {
  color: var(--color-red, #fca5a5);
}

:root[data-theme-base="dark"] .error-source-chip.src-network {
  color: var(--color-info);
}

.chat-warning-card .warning-continue-btn {
  flex-shrink: 0;
  margin-left: auto;
  padding: var(--space-1) var(--space-5);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: #fff;
  background: #f59e0b;
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
  transition: background var(--duration-slow);
}

@media (hover: hover) {
  .chat-warning-card .warning-continue-btn:hover {
    background: #d97706;
  }
}

/* Reset-session button — same amber styling as the continue button, matching
   the warning banner color scheme. */
.warning-reset-btn {
  flex-shrink: 0;
  margin-left: auto;
  padding: var(--space-1) var(--space-5);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: #fff;
  background: #f59e0b;
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
  transition: background var(--duration-slow);
}

@media (hover: hover) {
  .warning-reset-btn:hover {
    background: #d97706;
  }
}

/* Thinking block — callout style distinct from tool calls */
.chat-thinking {
  --thinking-accent: #8b5cf6;
  --thinking-transition: 300ms ease;
  background: color-mix(in srgb, var(--thinking-accent) 4%, transparent);
  border: none;
  border-left: 3px solid color-mix(in srgb, var(--thinking-accent) 50%, transparent);
  border-radius: 0 var(--radius-sm) var(--radius-sm) 0;
  margin: var(--space-3) 0;
  width: 100%;
}

:root[data-theme-base="dark"] .chat-thinking {
  --thinking-accent: #a78bfa;
}

/* Collapsed state: pill-shaped clickable chip */
.chat-thinking.thinking-collapsed {
  border-radius: var(--radius-lg);
  border-left: none;
  border: 1px solid color-mix(in srgb, var(--thinking-accent) 20%, var(--border-color));
  background: color-mix(in srgb, var(--thinking-accent) 6%, var(--bg-secondary));
}

.chat-thinking.thinking-collapsed .thinking-header {
  cursor: pointer;
}

@media (hover: hover) {
  .chat-thinking.thinking-collapsed:hover {
    background: color-mix(in srgb, var(--thinking-accent) 12%, var(--bg-secondary));
    border-color: color-mix(in srgb, var(--thinking-accent) 35%, var(--border-color));
  }
}

/* Expanded-done state: callout style, header is clickable to collapse */
.chat-thinking.thinking-expanded-done .thinking-header {
  cursor: pointer;
}

@media (hover: hover) {
  .chat-thinking.thinking-expanded-done:hover {
    background: color-mix(in srgb, var(--thinking-accent) 7%, transparent);
    border-left-color: color-mix(in srgb, var(--thinking-accent) 65%, transparent);
  }
}

/* Streaming state: callout style */
.chat-thinking.thinking-streaming {
  /* no extra rules needed — base callout style applies */
}

/* Collapse animation state: transitioning border from callout to pill */
.chat-thinking.thinking-collapsing {
  border-radius: var(--radius-lg);
  border-left: none;
  border: 1px solid color-mix(in srgb, var(--thinking-accent) 20%, var(--border-color));
  background: color-mix(in srgb, var(--thinking-accent) 6%, var(--bg-secondary));
}

.chat-thinking.thinking-collapsing .thinking-header {
  cursor: pointer;
}

/* Expand animation state: transitioning border from pill to callout */
.chat-thinking.thinking-expanding {
  /* Uses base callout style — border transition handled by content wrapper */
}

/* Content wrapper: CSS grid 0fr↔1fr transition for buttery smooth expand/collapse.
   Non-streaming ("done") states cap the expanded content at a generous viewport
   fraction with inner scrolling — the box never blows past ~half the screen even
   for very long reasoning, matching how tool-detail text is capped (500px). The
   cap lives on .thinking-inline-content (not this wrapper) because the grid
   transition must stay height-unconstrained to animate 0fr↔1fr correctly. */
.thinking-content-wrapper {
  display: grid;
  grid-template-rows: 0fr;
  opacity: 0;
  transition: grid-template-rows var(--thinking-transition), opacity var(--duration-slow) ease, padding var(--duration-slow) ease;
}

.thinking-content-wrapper.thinking-content-open {
  grid-template-rows: 1fr;
  opacity: 1;
  padding: 0 var(--space-5) calc(3 * var(--dp));
}

.thinking-inline-content {
  overflow: hidden;
  min-height: 0;
  font-size: var(--font-size-sm);
  line-height: 1.65;
  color: var(--text-secondary);
  overflow-wrap: break-word;
}

/* Height governance across the block lifecycle:
   - While streaming the block is expanded live; cap the *expanded* content so a
     runaway deep-think never keeps stretching the message. Short content (a few
     lines) renders at natural height, so there is no awkward empty box.
   - The moment streaming ends the block auto-collapses to a chip (existing
     behavior); a user-expanded block re-opens under the large non-streaming cap.
   - Slim blocks (think_id, content fetched on demand) sit under the same large
     cap as expanded-done content.
   The two caps apply only when the grid wrapper is OPEN — while the 0fr→1fr
   expand/collapse animation runs the box animates freely between 0 and its
   content/cap height, and a closed block never leaves a stray scrollbar. */
.thinking-content-wrapper.thinking-content-open .thinking-inline-content {
  /* ~10 lines at the 12px/1.65 typography above; caps long reasoning while
     streaming without growing the message unbounded. */
  max-height: calc(220 * var(--dp));
  overflow-y: auto;
  overscroll-behavior: contain;
}

/* Large cap for *finished* content (block.done reached via thinking_done, or a
   message that stopped streaming): a generous viewport fraction — reasoning is
   usually several hundred lines, so ~half a viewport of scrollable depth keeps
   it inspectable without dominating the conversation. Only the user-expanded
   done state shows inline content at rest (finished blocks otherwise
   auto-collapse to a chip); the 0fr↔1fr expand animation stays smooth because
   the transition is not height-gated. */
.chat-thinking.thinking-expanded-done .thinking-content-wrapper.thinking-content-open .thinking-inline-content {
  max-height: min(50vh, calc(520 * var(--dp)));
}

.thinking-header {
  display: flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  padding: calc(3 * var(--dp)) var(--space-5);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.thinking-icon {
  color: color-mix(in srgb, var(--thinking-accent) 80%, transparent);
  flex-shrink: 0;
}

.thinking-label {
  font-weight: var(--font-weight-semibold);
  color: var(--thinking-accent);
  font-size: var(--font-size-xs);
  letter-spacing: 0.02em;
}

/* Spinner (unified LoadingIndicator) — right-aligned, tinted by the local accent */
.thinking-spinner {
  --li-color: var(--thinking-accent);
  margin-left: auto;
}

.thinking-chevron {
  flex-shrink: 0;
  margin-left: auto;
  color: var(--text-hint);
  transition: color var(--duration-base);
}

@media (hover: hover) {
  .chat-thinking.thinking-expanded-done:hover .thinking-chevron,
  .chat-thinking.thinking-collapsed:hover .thinking-chevron {
    color: var(--thinking-accent);
  }
}

/* Markdown styles inside thinking inline content */
.thinking-inline-content p { margin: 0 0 0.5em; }
.thinking-inline-content p:last-child { margin-bottom: 0; }
.thinking-inline-content pre {
  margin: 0.5em 0;
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-xs);
  overflow-x: auto;
  font-size: var(--font-size-xs);
}
.thinking-inline-content code {
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
}
.thinking-inline-content pre code {
  padding: 0;
  background: none;
}
.thinking-inline-content blockquote {
  margin: 0.5em 0;
  padding: var(--space-2) var(--space-4);
  border-left: 2px solid var(--text-hint);
}
.thinking-inline-content h1,
.thinking-inline-content h2,
.thinking-inline-content h3 {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  margin: 0.5em 0 0.3em;
}
.thinking-inline-content ul,
.thinking-inline-content ol {
  margin: 0.3em 0;
  padding-left: 1.5em;
}
.thinking-inline-content table {
  border-collapse: collapse;
  margin: 0.5em 0;
  font-size: var(--font-size-xs);
}
.thinking-inline-content th,
.thinking-inline-content td {
  border: 1px solid var(--border-color);
  padding: var(--space-1) var(--space-3);
}
.thinking-inline-content th {
  background: color-mix(in srgb, var(--text-secondary) 8%, transparent);
  font-weight: var(--font-weight-semibold);
}
.thinking-inline-content strong {
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.thinking-inline-content em {
  font-style: italic;
}
.thinking-inline-content mark {
  background: rgba(245, 158, 11, 0.2);
  color: inherit;
  padding: 1px var(--space-1);
  border-radius: var(--radius-xs);
}

/* Tool calls display */
.chat-tool-call {
  --tool-accent: var(--text-muted);
  /* Ink for the tool NAME. The raw accent is a categorical hue, not body ink:
     on the light themes bash measured ≈2.5:1 and task/interrupt ≈2.1:1 against
     the row's own tint, and the saturated child read as a stronger layer than
     the neutral parent it sits in. A flat --text-secondary fixed the contrast
     but threw the category colour away, so the ink is the category hue mixed
     toward black — same hue, darkened just enough to clear WCAG AA (4.5:1) on
     the row's 6% tint and its 12% hover tint. Each category keeps its own
     ratio (a yellow needs more than a purple); the values are the measured
     minimum over all 37 themes, see
     __tests__/toolNameContrast.css.test.ts. Dark themes mix toward white
     instead, in the non-scoped block below. */
  --tool-ink-anchor: #000;
  --tool-ink-keep: 51%;
  --tool-ink: color-mix(in srgb, var(--tool-accent) var(--tool-ink-keep), var(--tool-ink-anchor));
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: calc(5 * var(--dp));
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  background: color-mix(in srgb, var(--tool-accent) 6%, var(--bg-secondary));
  border: 1px solid color-mix(in srgb, var(--tool-accent) 15%, var(--border-color));
  padding: calc(3 * var(--dp)) var(--space-4);
  border-radius: var(--radius-full);
  cursor: pointer;
  width: 100%;
  margin-top: var(--space-2);
  overflow: hidden;
}

.chat-tool-call[data-category="file"]     { --tool-accent: var(--accent-color); --tool-ink-keep: 57%; }
.chat-tool-call[data-category="bash"]     { --tool-accent: #10b981; --tool-ink-keep: 57%; }
.chat-tool-call[data-category="search"]   { --tool-accent: #8b5cf6; --tool-ink-keep: 74%; }
.chat-tool-call[data-category="task"]     { --tool-accent: #f59e0b; --tool-ink-keep: 53%; }
.chat-tool-call[data-category="plan"]     { --tool-accent: var(--accent-color); --tool-ink-keep: 57%; }
.chat-tool-call[data-category="agent"]    { --tool-accent: #ec4899; --tool-ink-keep: 67%; }
.chat-tool-call[data-category="skill"]    { --tool-accent: #06b6d4; --tool-ink-keep: 56%; }
.chat-tool-call[data-category="ask"]      { --tool-accent: #f97316; --tool-ink-keep: 60%; }
.chat-tool-call[data-category="permission"] { --tool-accent: #eab308; --tool-ink-keep: 51%; }
/* Not a tool category: a folded run wears it while its thinking chip streams,
   so the row takes the deep-thinking chip's own purple. */
.chat-tool-call[data-category="thinking"] { --tool-accent: #8b5cf6; --tool-ink-keep: 74%; }
/* No real category: --text-muted is already a quiet grey and mixing it darker
   would only produce a muddy one. Plain secondary text is the honest choice. */
.chat-tool-call[data-category="fallback"] { --tool-accent: var(--text-muted); --tool-ink: var(--text-secondary); }

@media (hover: hover) {
  .chat-tool-call:hover {
    background: color-mix(in srgb, var(--tool-accent) 12%, var(--bg-secondary));
  }
}

.chat-tool-call .tool-icon {
    color: color-mix(in srgb, var(--tool-accent) 80%, transparent);
    flex-shrink: 0;
}

.chat-tool-call .tool-name {
  font-weight: var(--font-weight-semibold);
  /* Category hue, darkened to a readable ink — see --tool-ink above. The icon
     keeps the raw accent and the row keeps its 6% tint / 15% outline, so the
     category reads in colour and in shape. */
  color: var(--tool-ink);
  font-size: var(--font-size-xs);
}

.chat-tool-call .tool-summary {
  color: var(--text-hint);
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Answered permission pill: a small badge saying approved / denied. The two
   outcomes must be distinguishable at a glance, so each wears its own theme
   token (success / red) instead of the shared permission accent. */
.chat-tool-call .permission-pill-result {
  flex-shrink: 0;
  padding: 0 calc(5 * var(--dp));
  border-radius: var(--radius-full);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  line-height: 1.5;
  white-space: nowrap;
  border: 1px solid transparent;
}
.chat-tool-call .permission-pill-result.is-approved {
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 14%, transparent);
  border-color: color-mix(in srgb, var(--color-success) 32%, transparent);
}
.chat-tool-call .permission-pill-result.is-denied {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 14%, transparent);
  border-color: color-mix(in srgb, var(--color-red) 32%, transparent);
}

/* ── 渲染来源徽标 ──
   和 MCP 设置页的「来自应用」同一个视觉：accent 淡底 + 小字，不抢名字与摘要。
   只在渲染由应用带来时出现（内置的渲染是平台自带的，不加）。 */
.content-blocks .tool-render-source-badge {
  flex-shrink: 0;
  padding: 0 var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-2xs, 11px);
  font-weight: normal;
  line-height: var(--line-height-normal);
  white-space: nowrap;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 15%, transparent);
}

/* Compact tool calls: the row that replaces a whole run of tool pills. It
   reuses the pill shell so it reads as "a tool". At rest it stays neutral —
   a finished run mixes categories (file / bash / search), so no single accent
   applies. While a tool runs the row wears THAT tool's accent (`data-category`
   comes from the running block), so it reads as the pill it stands in for; the
   colour cross-fades as the run moves on to the next tool. */
.chat-tool-group-strip {
  /* Background / border / text all move together — a run can hop file → bash →
     search within a second, and a hard cut would read as a flicker. */
  transition:
    background-color var(--duration-slow) ease,
    border-color var(--duration-slow) ease,
    color var(--duration-slow) ease;
}

/* The row is a real button now (role="button" + tabindex), so it needs a focus
   ring a keyboard user can see. Drawn as an outline on the row itself: the row
   is full-width, so an inset ring would overlap the text, and `outline` neither
   shifts layout nor fights the running-tool accent the row wears. */
.chat-tool-group-strip:focus-visible {
  outline: 2px solid var(--accent-color, var(--tool-accent, var(--text-secondary)));
  outline-offset: calc(1 * var(--dp));
}

/* At rest the row is a CONTAINER, one step further back than a single tool
   pill, so it does not compete with the pills it summarises. While a tool runs
   it must be indistinguishable from that tool's own pill, so this muted look is
   only applied when there is no accent to wear — with `data-category` present
   the shared `.chat-tool-call` rules already paint exactly what a pill gets. */
.chat-tool-group-strip:not([data-category]) {
  background: color-mix(in srgb, var(--text-muted) 3%, var(--bg-secondary));
  border-color: color-mix(in srgb, var(--text-muted) 10%, var(--border-color));
}

@media (hover: hover) {
  /* The shared `.chat-tool-call:hover` rule is neutral and sits before this
     block, so a tinted running row needs its own hover to keep responding. */
  .chat-tool-group-strip[data-category]:hover {
    background: color-mix(in srgb, var(--tool-accent) 12%, var(--bg-secondary));
  }
}

/* While a tool runs the name takes that tool's accent, exactly like the
   standalone pill. (A settled header's name is "已完成 N 步" and has no accent.) */
.chat-tool-group-strip:not([data-category]) .tool-name {
  color: var(--text-secondary);
  transition: color var(--duration-slow) ease;
}

/* Same ink as the standalone pill (it carries the same --tool-accent), so a
   running strip and the pill it stands in for read identically. */
.chat-tool-group-strip[data-category] .tool-name {
  color: var(--tool-ink);
}

/* The ring is painted by the global .li-spinner and tinted by --li-color, which
   .tool-spinner already points at --tool-accent — so it follows the row, and
   this keeps it from snapping to the new colour ahead of the background. */
.chat-tool-group-strip :deep(.li-spinner) {
  transition: border-top-color var(--duration-slow) ease;
}

/* Where the run is, left of the ring: "第 3 步" reads as the ring's caption.
   Quiet — it is a position, not a verdict — and only a tool step has one. */
.tool-group-step {
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  flex-shrink: 0;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

/* Failure / interruption: the glyph already says what happened, so the number
   is all that is missing. It replaces the old "N 次失败" sentence AND the bare
   status icon — two red marks for one fact was one too many. */
.tool-group-verdict {
  display: inline-flex;
  align-items: center;
  gap: calc(2 * var(--dp));
  line-height: 1;
  flex-shrink: 0;
  font-weight: var(--font-weight-semibold);
  font-variant-numeric: tabular-nums;
}

.tool-group-verdict .verdict-n {
  font-size: var(--font-size-xs);
  color: inherit;
}

/* The × belongs to the verdict's colour, just a step back from the number. */
.tool-group-verdict .verdict-x {
  font-size: var(--font-size-2xs, 10px);
  line-height: 1;
  color: inherit;
  opacity: 0.8;
  margin-left: calc(1 * var(--dp));
  transform: translateY(calc(0.4 * var(--dp)));
}

/* "×1" only: one failure stays a single compact unit, so the glyph and the
   count read as one badge instead of two. Must follow `.verdict-x` — same
   specificity, so source order decides the cascade. */
.tool-group-verdict .verdict-x.verdict-x-one {
  margin-left: 0;
}

.chat-tool-group-strip .tool-group-failed {
  color: #ef4444;
}

/* Same slot, but amber: nothing failed here, the turn stopped waiting. */
.chat-tool-group-strip .tool-group-interrupted {
  color: #f59e0b;
}

/* Everything from the cancelled marker to the chevron is one block pinned to the
   right edge. Pinning the CONTAINER (not one child) is what keeps the row
   aligned in every state: while only a thinking chip runs there is no summary
   and no status icon, and a flat row left the chevron stranded next to the text. */
.chat-tool-group-tail {
  display: inline-flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  flex-shrink: 0;
  margin-left: auto;
}

.chat-tool-group-strip .tool-group-chevron {
  color: var(--text-muted);
}

/* Unfolded members belong to the row above them.
   Without this the row and the pills under it look like unrelated tools: every
   pill is a full-width rounded box of its own. Indenting them and hanging them
   off one rail that drops from the row's left edge makes the run read as the
   row's contents instead of a new list.

   The rail colour is declared ONCE here — on the container, which is the common
   ancestor of the head and the body — and consumed by both. It must be OPAQUE:
   a translucent line composites against whatever sits behind it, and the head
   and the body do NOT share a backdrop (the head carries the strip's own tint,
   the body shows the message bubble through). On the theme in the bug report
   the same `35% --text-muted / transparent` line lands on rgb(82,75,76) under
   the head and rgb(94,87,82) under the body — a visible step exactly at the
   seam. Mixing against an explicit backdrop makes both halves the same pixel
   value. */
.chat-tool-group {
  --run-rail: color-mix(in srgb, var(--text-muted) 35%, var(--bg-secondary));
}

.chat-tool-group.is-open > .chat-tool-group-strip {
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
  margin-bottom: 0;
  /* See .chat-tool-call-group-open: the head's bottom border would cut the rail,
     and its 1px left border would leave a step against the body's 2px rail. */
  border-bottom-color: transparent;
  border-left-width: 2px;
  border-left-color: var(--run-rail);
}

/* A live thought inside a FOLDED run: the row already IS that chip's header
   (brain + 深度思考 + ring), so it squares its bottom and the reasoning streams
   directly under it, reading as ONE callout — exactly like a standalone
   streaming thinking chip. The chevron stays in the row's tail: that is the
   "unfold the whole run" affordance, not a per-chip collapse. */
.chat-tool-group.is-thinking-live > .chat-tool-group-strip {
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
  margin-bottom: 0;
  border-bottom-color: transparent;
}

.chat-tool-group-live-thinking {
  /* The row already paints the violet tint/border for the thinking category
     (`data-category="thinking"` → 6% / 15% of #8b5cf6), so this is the SAME
     box continued: same accent, no second top border, bottom corners only.
     Literal #8b5cf6 (not --thinking-accent) on purpose — the seam has to match
     the row above, which uses that fixed hue in every theme. */
  margin: 0 0 var(--space-3);
  background: color-mix(in srgb, #8b5cf6 6%, var(--bg-secondary));
  border: 1px solid color-mix(in srgb, #8b5cf6 15%, var(--border-color));
  border-top: none;
  border-radius: 0 0 var(--radius-sm) var(--radius-sm);
}

/* The shared wrapper's own top spacing would leave a gap under the row. */
.chat-tool-group-live-thinking .thinking-content-wrapper.thinking-content-open {
  padding-top: calc(1 * var(--dp));
}

/* ── A "run": a foldable sequence of steps ──
   Shared by the compact tool-call row and the sub-agent group so both read the
   same way: one head row, then a real container indented under a single rail,
   then a bottom collapse affordance. Only the rail colour differs — tool runs
   use the neutral one, sub-agents their member colour.

   The rail is the container's own left BORDER, not a pseudo-element per row:
   one unbroken line for the whole run, and it grows/shrinks with the container
   instead of being stitched together from segments. */
/* Fold/unfold animation — the same grid 0fr↔1fr trick as the sub-agent body
   and the thinking chip, so a run opens AND closes instead of snapping. */
.chat-run-body-wrapper {
  display: grid;
  grid-template-rows: 0fr;
  opacity: 0;
  transition: grid-template-rows var(--duration-slow) ease, opacity var(--duration-slow) ease;
}

.chat-run-body-wrapper.chat-run-body-open {
  grid-template-rows: 1fr;
  opacity: 1;
}

/* The rail described above. Colour comes from --run-rail so the head above and
   this body are the same pixel value (see .chat-tool-group). */
.chat-run-body {
  /* `flow-root` keeps the first member's top margin INSIDE the box. Without it
     that margin collapses through the container's top edge, the border starts
     below it, and the rail visibly detaches from the head above. */
  display: flow-root;
  /* Grid children default to min-height:auto, which would refuse to shrink the
     row below its content; `overflow: hidden` is what clips it while the row
     animates shut. */
  min-height: 0;
  overflow: hidden;
  border-left: 2px solid var(--run-rail, color-mix(in srgb, var(--text-muted) 35%, var(--bg-secondary)));
  padding-left: calc(8 * var(--dp));
}
.chat-run-footer {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  width: 100%;
  margin-top: var(--space-2);
  padding: var(--space-2) 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  background: none;
  border: none;
  border-top: 1px solid color-mix(in srgb, var(--text-muted) 32%, var(--border-color));
  cursor: pointer;
  transition: color var(--duration-base);
}

.chat-run-footer:hover {
  color: var(--text-secondary);
}

/* Inside a run the thinking chip's own violet bar would be a second, differently
   coloured line next to the rail, and its 3px width would also offset the rail
   by 2px. One 1px transparent border keeps every member's rail on the same x. */
.chat-run-member.chat-thinking {
  border-left: 1px solid transparent;
}

.chat-tool-call .tool-check {
  flex-shrink: 0;
  margin-left: auto;
}

/* Closed without a result — same slot as the check, amber so it never reads as
   a success. */
.chat-tool-call .tool-interrupted-icon {
  flex-shrink: 0;
  margin-left: auto;
}

.chat-tool-call .tool-warn {
  flex-shrink: 0;
  margin-left: auto;
}

.chat-tool-call .tool-error-icon {
  flex-shrink: 0;
  margin-left: auto;
}

/* Announced but not started — same slot as the ring, muted so it never reads as
   progress. */
.chat-tool-call .tool-queued-icon {
  flex-shrink: 0;
  margin-left: auto;
  color: var(--text-muted);
}

/* Inside the tail the shared `margin-left: auto` (meant for a pill's trailing
   status icon) has nothing left to distribute — the tail itself owns the free
   space. Two `auto` margins would split it and park an icon in the middle. */
.chat-tool-group-tail .tool-spinner,
.chat-tool-group-tail .tool-check,
.chat-tool-group-tail .tool-warn,
.chat-tool-group-tail .tool-queued-icon,
.chat-tool-group-tail .tool-error-icon,
.chat-tool-group-tail .tool-group-chevron,
.chat-tool-group-tail .chat-cancelled-mark-inline {
  margin-left: 0;
  flex-shrink: 0;
}

/* ── Sub-agent group ──
   Collapsed: the Agent pill is IDENTICAL to every other tool pill (no special
   shape). Expanded: the pill becomes the rounded-rectangle top half and the
   body below joins it as a matching rounded-rectangle bottom half (2px pink
   accent border, small radius). The body holds a recursive ContentBlocks
   instance, so child thinking/tool blocks keep their normal callout/pill
   styling. */
/* The default accent lives HERE and is repeated as the pill's fallback (see
   .chat-tool-call-group-open). It cannot be declared on a common ancestor
   instead: nested ContentBlocks instances would then re-declare it and a
   member's colour would stop reaching its own deep children. The two literals
   are pinned to each other by subagentRailAccent.css.test.ts. */
.subagent-group {
  --subagent-accent: #ec4899;
  margin: 0 0 var(--space-2);
}

/* Only when expanded does the pill's shape change: it becomes the head of the
   run (small radius, not a pill). The bottom edge keeps its width (so the body
   does not shift up) but loses its colour — otherwise that horizontal border
   cuts the rail exactly where the head meets the body. Left border matches the
   body rail's width and colour so the two meet flush.
   The fallback is mandatory: the head pill and the group are SIBLINGS, so the
   group's accent never reaches a pill that carries no attribution of its own.
   Bare `var(--subagent-accent)` resolved to nothing there, `color-mix()` became
   invalid-at-computed-value-time, the declaration was dropped, and the border
   fell back to currentColor — a near-white sliver on dark themes. Member cards
   set --subagent-accent inline on the pill too, so they keep their roster
   colour and still meet the rail flush. */
.chat-tool-call-group-open {
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
  border-bottom-color: transparent;
  border-left-width: 2px;
  border-left-color: color-mix(in srgb, var(--subagent-accent, #ec4899) 45%, transparent);
}

/* Same rail as a tool run — a single border on the container — tinted with the
   member's colour so the sub-agent is still identifiable at a glance. Applied
   unconditionally: adding it only while open makes the body jump sideways the
   instant the grid animation starts. */
.subagent-group > .subagent-group-body-wrapper {
  border-left: 2px solid color-mix(in srgb, var(--subagent-accent) 45%, transparent);
  padding-left: calc(8 * var(--dp));
}

.subagent-group-count {
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  flex-shrink: 0;
}

/* In-pill expand/collapse chevron button. */
.subagent-group-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  padding: 0;
  margin-left: var(--space-1);
  border: none;
  background: none;
  cursor: pointer;
  color: var(--text-hint);
  transition: color var(--duration-base);
}

.subagent-group-toggle:hover {
  color: var(--tool-accent, var(--subagent-accent));
}

/* Body: grid 0fr↔1fr transition (same technique as thinking). */
.subagent-group-body-wrapper {
  display: grid;
  grid-template-rows: 0fr;
  opacity: 0;
  transition: grid-template-rows var(--duration-slow) ease, opacity var(--duration-slow) ease;
}

.subagent-group-body-wrapper.subagent-group-body-open {
  grid-template-rows: 1fr;
  opacity: 1;
}

.subagent-group-body {
  overflow: hidden;
  min-height: 0;
}

.subagent-group-body-open .subagent-group-body {
  padding: var(--space-2) 0 var(--space-2);
}

/* Bottom "collapse" affordance shown only while the group is open. */
.subagent-group-footer {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  width: 100%;
  margin-top: var(--space-3);
  padding: var(--space-2) 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  background: none;
  border: none;
  border-top: 1px solid color-mix(in srgb, var(--subagent-accent) 20%, var(--border-color));
  cursor: pointer;
  transition: color var(--duration-base);
}

.subagent-group-footer:hover {
  color: var(--subagent-accent);
}

/* Inline tool detail — only used by AskUserQuestion (other tools use ToolDetailDrawer) */
.tool-detail {
  margin: var(--space-1) 0 var(--space-2) 0;
  padding: var(--space-3) var(--space-4);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-snug);
  background: var(--bg-primary);
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-color);
  white-space: normal;
  overflow-x: clip;
  overflow-y: auto;
  max-height: calc(500 * var(--dp));
  cursor: default;
}

/* Spinner (unified LoadingIndicator) — right-aligned, tinted by the local tool accent */
.tool-spinner {
  --li-color: var(--tool-accent);
  margin-left: auto;
}

/* The task preview card lives in TaskChatCard.vue, which owns its own styles. */

/* Command badge in user messages (agent /command, ClawBench /cb-*, #skill).
   inline-flex so the leading icon and the text sit on one baseline. */
.slash-command-badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: 1px var(--space-4);
  border-radius: var(--radius-md);
  background: color-mix(in srgb, #0ea5e9 15%, transparent);
  color: #0ea5e9;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  margin-right: var(--space-2);
  vertical-align: baseline;
  line-height: var(--line-height-relaxed);
}

/* The icon is the primary differentiator between the three badge kinds, so it
   must never be squeezed out by a long command name. */
.command-badge-icon {
  flex-shrink: 0;
}

:root[data-theme-base="dark"] .slash-command-badge {
  background: color-mix(in srgb, #38bdf8 15%, transparent);
  color: #38bdf8;
}

/* Inside user bubble: use white-based palette for contrast against colored background */
.chat-message.user .slash-command-badge {
  background: rgba(255, 255, 255, 0.2);
  color: rgba(255, 255, 255, 0.95);
}

/* Skill reference badge (#name) — teal tint, matching the completion menu's
   skill accent (completionSources.ts). Told apart from the slash badges by its
   Sparkles icon, not by colour alone. */
.slash-command-badge.skill-command-badge {
  background: color-mix(in srgb, #14b8a6 15%, transparent);
  color: #14b8a6;
  border-radius: var(--radius-full);
}

:root[data-theme-base="dark"] .slash-command-badge.skill-command-badge {
  background: color-mix(in srgb, #2dd4bf 15%, transparent);
  color: #2dd4bf;
}

/* Inside the user bubble all badges share the same translucent-white recipe;
   the icon carries the distinction (a solid fill looked heavy here). */
.chat-message.user .slash-command-badge.skill-command-badge {
  background: rgba(255, 255, 255, 0.2);
  color: rgba(255, 255, 255, 0.95);
}

.at-command-rest {
  /* Rest of the message text after the badge */
}
</style>

<style>
/* Non-scoped styles for v-html penetration — tool detail rendering */


:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="bash"]   { --tool-accent: #34d399; }
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="search"] { --tool-accent: #a78bfa; }
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="task"]   { --tool-accent: #fbbf24; }
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="agent"]  { --tool-accent: #f472b6; }
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="skill"]  { --tool-accent: #22d3ee; }
/* Dark themes: the accent is already light, so the ink mixes toward WHITE.
   87% is the measured floor over every dark theme and every category; file /
   plan ride the user's accent, which can be much dimmer (solarized-dark,
   monokai), so they keep more white. */
:root[data-theme-base="dark"] .content-blocks .chat-tool-call {
  --tool-ink-anchor: #fff;
  --tool-ink-keep: 87%;
}
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="file"],
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="plan"] {
  --tool-ink-keep: 64%;
}
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="thinking"] { --tool-accent: #a78bfa; }

/* Light themes only: the summary beside the title was painted with
   --text-hint, which measures 1.7–2.6:1 on the pill's own 6% tint — present but
   barely legible. Secondary text dimmed 15% toward the surface keeps the
   "quieter than the title" step while landing around 4:1 on most light themes
   (the grey-tinted ones stay a little softer, like the rest of their palette).
   Dark themes keep the hint grey: on their surfaces it already reads fine. */
:root[data-theme-base="light"] .content-blocks .chat-tool-call .tool-summary {
  color: color-mix(in srgb, var(--text-secondary) 85%, var(--bg-secondary));
}

/* Tool output section — the header (label + ok/error chip) and its styles live
   in ToolDetailDrawer: the inline card renders tool INPUT only (clicking it
   opens the drawer), so no .tool-output-header / -label / -status node can ever
   appear under .content-blocks. Only the body wrappers below are shared. */

.content-blocks .tool-detail .tool-output-body {
  max-height: calc(200 * var(--dp));
  overflow-y: auto;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .tool-output-body pre {
  margin: 0;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.content-blocks .tool-detail .tool-output-content pre {
  background: var(--bg-tertiary);
  border-radius: var(--radius-xs);
  padding: var(--space-3) var(--space-4);
}

.content-blocks .tool-detail .tool-file-header {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  margin-bottom: var(--space-2);
  padding-bottom: var(--space-2);
  padding-right: calc(22 * var(--dp));
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
}

.content-blocks .tool-detail .tool-file-header .chat-file-open-btn {
  position: absolute;
  top: 0;
  right: 0;
  flex-shrink: 0;
}

.content-blocks .tool-detail .tool-file-path {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--accent-color);
  word-break: break-all;
  flex: 1;
  min-width: 0;
}

.content-blocks .tool-detail .edit-diff-view {
  display: flex;
  flex-direction: column;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .edit-diff-replace-all {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(245, 158, 11, 0.12);
  color: #d97706;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}

.content-blocks .tool-detail .edit-diff-scroll {
  overflow-x: auto;
}

.content-blocks .tool-detail .edit-diff-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  min-width: max-content;
}

.content-blocks .tool-detail .edit-diff-del {
  color: #dc2626;
  white-space: pre;
}

.content-blocks .tool-detail .edit-diff-add {
  color: #16a34a;
  white-space: pre;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .edit-diff-del {
  color: #fca5a5;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .edit-diff-add {
  color: #86efac;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .edit-diff-replace-all {
  background: rgba(251, 191, 36, 0.15);
  color: #fbbf24;
}

.content-blocks .tool-detail .file-preview-view {
  display: flex;
  flex-direction: column;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .file-preview-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  overflow-x: auto;
}

.content-blocks .tool-detail .file-preview-line {
  white-space: pre;
  color: var(--text-primary);
}

.content-blocks .tool-detail .file-write-view {
  display: flex;
  flex-direction: column;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .file-write-badge {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(59, 130, 246, 0.12);
  color: #2563eb;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .file-write-badge {
  background: rgba(96, 165, 250, 0.15);
  color: #93c5fd;
}

.content-blocks .tool-detail .file-write-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  overflow-x: auto;
}

.content-blocks .tool-detail .file-write-line {
  white-space: pre;
  color: var(--text-primary);
}

.content-blocks .tool-detail .tool-json-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  overflow-x: auto;
}

.content-blocks .tool-detail .tool-json-body code {
  font-family: inherit;
}

.content-blocks .tool-detail .bash-terminal-view {
  white-space: normal;
}

.content-blocks .tool-detail .bash-terminal-desc {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  margin-bottom: var(--space-2);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.content-blocks .tool-detail .bash-terminal-body {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  background: var(--bg-tertiary);
  border-radius: var(--radius-xs);
  padding: var(--space-3) var(--space-4);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.content-blocks .tool-detail .bash-prompt {
  color: #16a34a;
  font-weight: var(--font-weight-bold);
  margin-right: var(--space-2);
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .bash-prompt {
  color: #4ade80;
}

.content-blocks .tool-detail .bash-command {
  color: var(--text-primary);
}

/* ── Unified AskUserQuestion card ──
   Combines the old pill bar (.chat-tool-call) and the detached content box
   (.tool-detail) into ONE bordered card: a header strip (icon + name + status)
   sits directly above the question body inside the same container. */
.content-blocks .tool-detail.chat-inline-card {
  display: flex;
  flex-direction: column;
  gap: 0;
  margin: var(--space-3) 0 var(--space-1);
  padding: 0;
  border: 1px solid color-mix(in srgb, var(--tool-accent) 25%, var(--border-color));
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  overflow: hidden;
  max-height: none;
}

.content-blocks .tool-detail.chat-inline-card .chat-card-strip {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: calc(5 * var(--dp));
  padding: calc(5 * var(--dp)) var(--space-4);
  background: color-mix(in srgb, var(--tool-accent) 6%, var(--bg-secondary));
  border-bottom: 1px solid color-mix(in srgb, var(--tool-accent) 12%, var(--border-color));
  cursor: pointer;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  flex-shrink: 0;
  overflow: hidden;
}

@media (hover: hover) {
  .content-blocks .tool-detail.chat-inline-card .chat-card-strip:hover {
    background: color-mix(in srgb, var(--tool-accent) 11%, var(--bg-secondary));
  }
}

.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-icon {
  color: color-mix(in srgb, var(--tool-accent) 80%, transparent);
  flex-shrink: 0;
}

.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-name {
  font-weight: var(--font-weight-semibold);
  color: var(--tool-accent);
  font-size: var(--font-size-xs);
  flex-shrink: 0;
}

.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-summary {
  color: var(--text-hint);
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-check,
.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-warn,
.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-error-icon,
.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-spinner {
  flex-shrink: 0;
  margin-left: auto;
}

/* An app card is NOT wrapped by the platform: the module draws the whole card
   (its own border and header). `.card-host` is only a mount point now, so no
   accent/border/strip rules live here. */
.content-blocks .tool-detail.chat-inline-card .chat-card-body {
  padding: var(--space-4) var(--space-5);
  overflow-y: auto;
  max-height: calc(500 * var(--dp));
}

.content-blocks .tool-detail.chat-inline-card.is-pending .chat-card-strip {
  cursor: default;
}

.content-blocks .tool-detail.chat-inline-card[data-category="ask"] { --tool-accent: #f97316; }
:root[data-theme-base="dark"] .content-blocks .tool-detail.chat-inline-card[data-category="ask"] { --tool-accent: #fb923c; }
.content-blocks .tool-detail.chat-inline-card[data-category="permission"] { --tool-accent: #eab308; }
:root[data-theme-base="dark"] .content-blocks .tool-detail.chat-inline-card[data-category="permission"] { --tool-accent: #fbbf24; }

/* ── AskUserQuestion card ── */
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="ask"] { --tool-accent: #fb923c; }
:root[data-theme-base="dark"] .content-blocks .chat-tool-call[data-category="permission"] { --tool-accent: #fbbf24; }

.content-blocks .tool-detail .ask-question-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.content-blocks .tool-detail .ask-question-empty {
  color: var(--text-muted, #999);
  font-style: italic;
  font-size: var(--font-size-xs);
}

.content-blocks .tool-detail .ask-question-view.ask-invalid {
  padding: var(--space-1) 0;
}

.content-blocks .tool-detail .ask-question-view.ask-invalid .ask-question-empty {
  color: #b45309;
  font-style: normal;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-view.ask-invalid .ask-question-empty {
  color: #fbbf24;
}

.content-blocks .tool-detail .ask-question-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.content-blocks .tool-detail .ask-question-header {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: #f97316;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-header {
  color: #fb923c;
}

.content-blocks .tool-detail .ask-question-text {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  line-height: var(--line-height-normal);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.content-blocks .tool-detail .ask-question-options {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.content-blocks .tool-detail .ask-question-option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background var(--duration-base), border-color var(--duration-base);
}

@media (hover: hover) {
  .content-blocks .tool-detail .ask-question-option:hover {
    background: color-mix(in srgb, #f97316 6%, var(--bg-secondary));
    border-color: color-mix(in srgb, #f97316 30%, var(--border-color));
  }
}

.content-blocks .tool-detail .ask-question-option.selected {
  background: color-mix(in srgb, #f97316 10%, var(--bg-secondary));
  border-color: #f97316;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-option.selected {
  background: color-mix(in srgb, #fb923c 12%, var(--bg-secondary));
  border-color: #fb923c;
}

/* The indicator's shape/geometry (size, ring, dot, check) is GLOBAL — see
   .ask-option-indicator in web/css/components.css. Only colour is per-call-site,
   consumed by the global rule through `currentColor`. Do NOT re-declare size,
   border or radius here: a scoped selector outranks the global class and would
   silently desync the two states again. */
.content-blocks .tool-detail .ask-option-indicator {
  color: var(--text-muted, #999);
}

.content-blocks .tool-detail .ask-question-option.selected .ask-option-indicator {
  color: #f97316;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-option.selected .ask-option-indicator {
  color: #fb923c;
}

.content-blocks .tool-detail .ask-option-content {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  flex: 1;
}

.content-blocks .tool-detail .ask-option-label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.content-blocks .tool-detail .ask-option-desc {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  line-height: var(--line-height-snug);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.content-blocks .tool-detail .ask-question-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-4);
}

.content-blocks .tool-detail .ask-question-recommend {
  padding: calc(5 * var(--dp)) var(--space-7);
  border: 1px solid #8b5cf6;
  border-radius: var(--radius-sm);
  background: transparent;
  color: #8b5cf6;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  cursor: pointer;
  transition: background var(--duration-base), border-color var(--duration-base);
}

@media (hover: hover) {
  .content-blocks .tool-detail .ask-question-recommend:hover {
    background: color-mix(in srgb, #8b5cf6 10%, var(--bg-secondary));
  }
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-recommend {
  border-color: #a78bfa;
  color: #a78bfa;
}

@media (hover: hover) {
  :root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-recommend:hover {
    background: color-mix(in srgb, #a78bfa 12%, var(--bg-secondary));
  }
}

.content-blocks .tool-detail .ask-question-view.ask-submitted .ask-question-recommend {
  background: #8b5cf6;
  color: white;
  border-color: #8b5cf6;
  cursor: default;
  opacity: 1;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-view.ask-submitted .ask-question-recommend {
  background: #a78bfa;
  border-color: #a78bfa;
}

.content-blocks .tool-detail .ask-question-submit {
  align-self: flex-end;
  padding: calc(5 * var(--dp)) var(--space-7);
  border: 1px solid #f97316;
  border-radius: var(--radius-sm);
  background: #f97316;
  color: white;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  cursor: pointer;
  transition: opacity var(--duration-base), background var(--duration-base);
}

@media (hover: hover) {
  .content-blocks .tool-detail .ask-question-submit:hover:not(:disabled) {
    background: #ea580c;
  }
}

.content-blocks .tool-detail .ask-question-submit:disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}

.content-blocks .tool-detail .ask-question-view.ask-submitted .ask-question-submit {
  background: #16a34a;
  border-color: #16a34a;
  cursor: default;
  opacity: 1;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-submit {
  background: #fb923c;
  border-color: #fb923c;
}

@media (hover: hover) {
  :root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-submit:hover:not(:disabled) {
    background: #f97316;
  }
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-question-view.ask-submitted .ask-question-submit {
  background: #22c55e;
  border-color: #22c55e;
}

.content-blocks .tool-detail .ask-question-supplementary {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
}

.content-blocks .tool-detail .ask-supplementary-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
}

.content-blocks .tool-detail .ask-supplementary-input {
  /* Local copy of the vertical padding so the min/max height caps below stay in
     sync with it; the caps are 6 line boxes + padding (the auto-grow cap in
     renderToolDetail.ts uses the same 6, and the browser clamps `height` at
     max-height, which is what turns on the internal scrollbar past 6 lines). */
  --ask-supp-pad-y: calc(5 * var(--dp));
  width: 100%;
  padding: var(--ask-supp-pad-y) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  /* Integer line box, matching the other single-line controls (see
     --input-line-height) — a unitless ratio rounds differently per line in
     WebView, which would make the auto-grown height drift. */
  line-height: var(--input-line-height);
  font-family: inherit;
  outline: none;
  /* Multi-line note: Enter inserts a newline, so the box must wrap and scroll
     internally rather than being resized by the user. */
  resize: none;
  overflow-y: auto;
  min-height: calc(var(--input-line-height) + var(--ask-supp-pad-y) * 2);
  max-height: calc(var(--input-line-height) * 6 + var(--ask-supp-pad-y) * 2);
  transition: border-color var(--duration-base);
  box-sizing: border-box;
}

.content-blocks .tool-detail .ask-supplementary-input::placeholder {
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
}

.content-blocks .tool-detail .ask-supplementary-input:focus {
  border-color: #f97316;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .ask-supplementary-input:focus {
  border-color: #fb923c;
}

/* ── Grep search view ── */
.content-blocks .tool-detail .grep-search-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .grep-pattern-row,
.content-blocks .tool-detail .grep-path-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
}

.content-blocks .tool-detail .grep-label {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(139, 92, 246, 0.12);
  color: #7c3aed;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
  flex-shrink: 0;
  line-height: var(--line-height-normal);
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .grep-label {
  background: rgba(167, 139, 250, 0.15);
  color: #a78bfa;
}

.content-blocks .tool-detail .grep-pattern-text,
.content-blocks .tool-detail .grep-path-text {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  color: var(--text-primary);
}

.content-blocks .tool-detail .grep-tags-row,
.content-blocks .tool-detail .bash-tags-row,
.content-blocks .tool-detail .web-search-tags-row,
.content-blocks .tool-detail .web-fetch-tags-row,
.content-blocks .tool-detail .glob-tags-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-1);
}

.content-blocks .tool-detail .grep-mode-tag {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(139, 92, 246, 0.08);
  color: #8b5cf6;
  font-weight: var(--font-weight-medium);
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .grep-mode-tag {
  background: rgba(167, 139, 250, 0.12);
  color: #a78bfa;
}

/* ── Glob pattern view ── */
.content-blocks .tool-detail .glob-pattern-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .glob-pattern-row,
.content-blocks .tool-detail .glob-path-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
}

.content-blocks .tool-detail .glob-label {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(139, 92, 246, 0.12);
  color: #7c3aed;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
  flex-shrink: 0;
  line-height: var(--line-height-normal);
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .glob-label {
  background: rgba(167, 139, 250, 0.15);
  color: #a78bfa;
}

.content-blocks .tool-detail .glob-pattern-text,
.content-blocks .tool-detail .glob-path-text {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  color: var(--text-primary);
}

/* ── WebSearch view ── */
.content-blocks .tool-detail .web-search-view {
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .web-search-query {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  color: var(--text-primary);
}

.content-blocks .tool-detail .web-search-icon {
  flex-shrink: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-snug);
}

.content-blocks .tool-detail .web-search-text {
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* ── WebFetch view ── */
.content-blocks .tool-detail .web-fetch-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .web-fetch-url-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
}

.content-blocks .tool-detail .web-fetch-label {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(139, 92, 246, 0.12);
  color: #7c3aed;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
  flex-shrink: 0;
  line-height: var(--line-height-normal);
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .web-fetch-label {
  background: rgba(167, 139, 250, 0.15);
  color: #a78bfa;
}

.content-blocks .tool-detail .web-fetch-link {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--accent-color);
  text-decoration: none;
  word-break: break-all;
}

.content-blocks .tool-detail .web-fetch-link:hover {
  text-decoration: underline;
}

.content-blocks .tool-detail .web-fetch-text {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  color: var(--text-primary);
}

.content-blocks .tool-detail .web-fetch-prompt {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* ── Agent call view ── */
.content-blocks .tool-detail .agent-call-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .agent-call-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.content-blocks .tool-detail .agent-type-badge {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(236, 72, 153, 0.12);
  color: #db2777;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .agent-type-badge {
  background: rgba(244, 114, 182, 0.15);
  color: #f472b6;
}

.content-blocks .tool-detail .agent-call-desc {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.content-blocks .tool-detail .agent-call-prompt {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  white-space: normal;
  overflow-wrap: break-word;
  padding: var(--space-3) var(--space-4);
  background: var(--bg-tertiary);
  border-radius: var(--radius-xs);
  font-family: inherit;
  line-height: var(--line-height-relaxed);
}
.content-blocks .tool-detail .agent-call-prompt p:first-child {
  margin-top: 0;
}
.content-blocks .tool-detail .agent-call-prompt p:last-child {
  margin-bottom: 0;
}
.content-blocks .tool-detail .agent-call-prompt h1,
.content-blocks .tool-detail .agent-call-prompt h2,
.content-blocks .tool-detail .agent-call-prompt h3,
.content-blocks .tool-detail .agent-call-prompt h4 {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  margin: var(--space-4) 0 var(--space-2);
  color: var(--text-primary);
}
.content-blocks .tool-detail .agent-call-prompt ul,
.content-blocks .tool-detail .agent-call-prompt ol {
  margin: var(--space-2) 0;
  padding-left: var(--space-8);
}
.content-blocks .tool-detail .agent-call-prompt li {
  margin: var(--space-1) 0;
}
.content-blocks .tool-detail .agent-call-prompt code {
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs);
  background: color-mix(in srgb, var(--text-secondary) 8%, transparent);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
}
.content-blocks .tool-detail .agent-call-prompt pre {
  margin: var(--space-2) 0;
  padding: var(--space-3) var(--space-4);
  background: var(--bg-secondary);
  border-radius: var(--radius-xs);
  overflow-x: auto;
}
.content-blocks .tool-detail .agent-call-prompt pre code {
  background: none;
  padding: 0;
  font-size: var(--font-size-xs);
}
.content-blocks .tool-detail .agent-call-prompt strong {
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.content-blocks .tool-detail .agent-call-prompt hr {
  border: none;
  border-top: 1px solid var(--border-color);
  margin: var(--space-3) 0;
}

/* ── Skill call view ── */
.content-blocks .tool-detail .skill-call-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
}

.content-blocks .tool-detail .skill-call-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.content-blocks .tool-detail .skill-call-icon {
  font-size: var(--font-size-sm);
  flex-shrink: 0;
}

.content-blocks .tool-detail .skill-call-name {
  font-weight: var(--font-weight-semibold);
  color: #0891b2;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .skill-call-name {
  color: #22d3ee;
}

.content-blocks .tool-detail .skill-call-args {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  padding: var(--space-2) var(--space-4);
  background: var(--bg-tertiary);
  border-radius: var(--radius-xs);
  font-family: var(--font-mono);
  line-height: var(--line-height-normal);
}

/* ── PermissionApproval card (body inside the unified inline card) ── */
.content-blocks .tool-detail .permission-approval-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.content-blocks .tool-detail .permission-team-member {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
  margin-bottom: var(--space-2);
}

.content-blocks .tool-detail .permission-team-member__dot {
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  flex-shrink: 0;
}

.content-blocks .tool-detail .permission-tool-name {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
  font-family: var(--font-mono);
  letter-spacing: calc(0.2 * var(--dp));
  text-transform: uppercase;
}

.content-blocks .tool-detail .permission-tool-detail {
  display: flex;
  flex-direction: column;
  /* No gap: the label is a TAB sitting directly on top of the command box.
     A gap here would detach it from the box's top border. */
  gap: 0;
  min-width: 0;
}

/* The label is a TAB, not a free-floating chip: it sits directly on top of the
   command box, flush with its left edge, rounded on top and SQUARE on the
   bottom. It deliberately has NO bottom border — the command box's own top
   border is its bottom edge, so all four sides of the box stay intact and the
   label's left border lines up with the box's as one continuous line.
   The background must be an OPAQUE mix against the surface behind the label
   (--bg-primary is the inline card's background) — `transparent` would let the
   card show through and break the "attached" read. */
.content-blocks .tool-detail .permission-detail-label {
  align-self: flex-start;
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs) var(--radius-xs) 0 0;
  /* Must match the command box's border exactly (same mix) so the two left
     borders read as one line. */
  border: 1px solid color-mix(in srgb, var(--tool-accent, #eab308) 14%, var(--border-color));
  border-bottom: none;
  background: color-mix(in srgb, var(--tool-accent, #eab308) 16%, var(--bg-primary));
  color: #b45309;
  font-weight: var(--font-weight-semibold);
  letter-spacing: calc(0.4 * var(--dp));
  text-transform: uppercase;
  white-space: nowrap;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .permission-detail-label {
  background: color-mix(in srgb, #fbbf24 18%, var(--bg-primary));
  color: #fbbf24;
}

.content-blocks .tool-detail .permission-tool-detail code {
  display: block;
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid color-mix(in srgb, var(--tool-accent, #eab308) 14%, var(--border-color));
  /* Sharp, hard corners — terminal-like command block. */
  border-radius: 0;
  padding: calc(5 * var(--dp)) var(--space-4);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.content-blocks .tool-detail .permission-options {
  display: flex;
  gap: var(--space-4);
  flex-wrap: wrap;
}

/* Permission buttons reuse the shared footer pill colour language (.fbtn /
   .fbtn-success / .fbtn-danger from modal-footer-btn.css) but drop the pill
   shape for a plain rounded-rect (radius matches the ask-question option
   blocks in the same card). Only the interaction-state keep-alive stays here. */
.content-blocks .tool-detail .permission-options .permission-btn {
  padding: 0 calc(14 * var(--dp));
  border-radius: var(--radius-sm);
}

/* ── Integrated button group (opt-in via .permission-btn-group) ──
   The default .permission-options above stays as-is for any other caller; the
   renderer adds .permission-btn-group for the permission card. One container
   owns the frame and the outer radius; the cells own nothing, so the only lines
   inside are the 1px dividers. The group hugs its labels (inline-flex, cells
   sized to content) and only truncates once it would exceed the card.

   MUST stay AFTER the base .permission-options .permission-btn rule above:
   that rule sets padding + border-radius at the SAME specificity (0,4,0), so
   only source order decides — placed earlier, the cells would silently keep a
   6px radius and 14px padding and the group would not read as one control. */
.content-blocks .tool-detail .permission-btn-group {
  display: inline-flex;
  /* Same trap as .permission-result: this is a child of the column-flex
     .permission-approval-view, so without align-self it inherits
     align-items: stretch, blockifies and spans the full card width — the
     cells stay content-sized but the frame around them does not hug. */
  align-self: flex-start;
  /* Natural width: each cell sizes to its own label, so a short row of short
     labels does not stretch across the whole card. `max-width: 100%` is the
     ceiling — past it the cells shrink and truncate instead of overflowing. */
  max-width: 100%;
  gap: 0;
  flex-wrap: nowrap;
  overflow: hidden;
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--text-secondary) 40%, transparent);
}

/* Cells: no border, no radius, no background of their own — the container and
   the .fbtn-* colour rules supply all three. */
.content-blocks .tool-detail .permission-btn-group .permission-btn {
  /* Size to the label, but allow shrinking (and therefore truncating) when the
     row would exceed the container. `min-width: 0` is MANDATORY: a flex item
     defaults to `min-width: auto`, which refuses to shrink below its content —
     without it text-overflow never triggers and the group overflows the card. */
  flex: 0 1 auto;
  min-width: 0;
  /* `display: block` (not inline-flex) + line-height is what lets
     text-overflow: ellipsis actually apply to the label. */
  display: block;
  height: calc(24 * var(--dp));
  line-height: calc(24 * var(--dp));
  padding: 0 var(--space-5);
  text-align: center;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  /* Smaller than the .fbtn default (--font-size-md): three labels share one
     row here, so the row reads better a step down. */
  font-size: var(--font-size-sm);
  border: none;
  border-radius: 0;
}

/* 1px divider drawn with box-shadow rather than border-left: a real border
   would take layout space, so each cell's share of the row would differ by 1px
   and the cells would no longer be visually even. */
.content-blocks .tool-detail .permission-btn-group > * + * {
  box-shadow: -1px 0 0 0 color-mix(in srgb, var(--text-secondary) 28%, transparent);
}

/* Buttons keep their normal shape; disabled buttons get the shared .fbtn
   opacity treatment only (the JS no longer forces an extra inline opacity). */
.content-blocks .tool-detail .permission-options .fbtn:disabled {
  opacity: var(--opacity-muted);
}

/* After a user responds (before the SSE result re-renders the badge), the
   picked button stays in the SAME soft-tint family as the idle interactive
   button (baseline for alignment) — it only saturates its border, deepens its
   tint and swaps to the Approved/Denied label. No solid fill / white text /
   shape flip, so the picked state reads as the same button, not a different
   one. opacity: 1 keeps it from being dimmed by the shared .fbtn:disabled
   rule that fades the unselected siblings. */
.content-blocks .tool-detail .permission-approval-view.permission-responded .permission-btn-allow {
  background: color-mix(in srgb, #16a34a 28%, var(--bg-tertiary));
  border-color: #16a34a;
  color: #15803d;
  opacity: 1;
}

.content-blocks .tool-detail .permission-approval-view.permission-responded .permission-btn-reject {
  background: color-mix(in srgb, #ef4444 24%, var(--bg-tertiary));
  border-color: #ef4444;
  color: #b91c1c;
  opacity: 1;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .permission-approval-view.permission-responded .permission-btn-allow {
  background: color-mix(in srgb, #22c55e 30%, var(--bg-tertiary));
  border-color: #22c55e;
  color: #86efac;
}

:root[data-theme-base="dark"] .content-blocks .tool-detail .permission-approval-view.permission-responded .permission-btn-reject {
  background: color-mix(in srgb, #f87171 26%, var(--bg-tertiary));
  border-color: #f87171;
  color: #fca5a5;
}

/* Settled-permission status chip. Sized to MATCH the option buttons above it —
   same 30px height, same --font-size-md / --font-weight-medium as .fbtn — so the
   settled state reads as the same control family rather than a small badge. */
.content-blocks .tool-detail .permission-result {
  /* This is a child of the column-flex .permission-approval-view. Without
     align-self it inherits align-items: stretch, the chip blockifies and
     stretches into a FULL-WIDTH bar (measured 600px of a 602px card) instead of
     hugging its label. */
  align-self: flex-start;
  display: inline-flex;
  /* The glyph and the label are two children, so they need an explicit gap. */
  align-items: center;
  gap: var(--space-4);
  height: calc(24 * var(--dp));
  padding: 0 var(--space-5);
  border-radius: var(--radius-sm);
  /* Same step down as the option cells above (they use --font-size-sm too), so
     the settled chip and the buttons it replaced stay on one type scale. */
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  border: 1px solid transparent;
}

/* The icon must not shrink or the label would squash it. */
.content-blocks .tool-detail .permission-result svg {
  flex-shrink: 0;
}

.content-blocks .tool-detail .permission-result-approved {
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-success) 35%, transparent);
}

.content-blocks .tool-detail .permission-result-denied {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-red) 35%, transparent);
}

/* Auto-approved renders IDENTICALLY to -approved. This reverses an earlier
   deliberate choice (a neutral tint, so it would not read as a human decision):
   the outcome is the same either way, and the distinct look read as a different
   result rather than the same one. */
.content-blocks .tool-detail .permission-result-auto-approved {
  /* Same as -approved: the user asked for one consistent "allowed" look, and
     the outcome is the same either way. */
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-success) 35%, transparent);
}
</style>
