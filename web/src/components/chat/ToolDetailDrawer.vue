<template>
  <BottomSheet :open="show" auto size="wide" panel-class="tool-detail-sheet" @close="$emit('close')">
    <template #header>
      <div class="tool-detail-header" :data-category="category">
        <component :is="headerIcon" :size="16" class="tool-detail-header-icon" />
        <span class="tool-detail-header-name">{{ displayName }}</span>
        <span v-if="toolSummary" class="tool-detail-header-summary">{{ toolSummary }}</span>
        <span v-if="toolDone && toolDuration > 0" class="tool-detail-duration">{{ formatDuration(toolDuration) }}</span>
        <LoadingIndicator v-if="!toolDone" size="sm" inline />
        <XCircle v-else-if="toolStatus === 'error'" :size="14" color="#ef4444" class="tool-detail-status" />
        <!-- Closed without a result: the turn ended (or the tool went silent)
             while it was running. Not a success, not an error. -->
        <span v-else-if="toolStatus === 'interrupted'" class="tool-detail-interrupted">
          {{ $t('chat.contentBlocks.toolInterrupted') }}
          <CircleSlash :size="14" color="#f59e0b" />
        </span>
        <CheckCircle2 v-else :size="14" color="#22c55e" class="tool-detail-status" />
      </div>
    </template>
    <div class="tool-detail-body" ref="bodyRef" @click="handleBodyClick" @input="handleBodyInput" @keydown="handleBodyKeydown" @mousedown="onTableMouseDown" @touchstart.passive="onTableTouchStart">
      <!-- 来源可见：正文由某个应用的模块画时，先说明是谁的渲染。
           内置工具的渲染是平台自带的，不显示这一行。 -->
      <div v-if="show && appRender" class="tool-render-source" data-tool-render-source>
        {{ $t('chat.cards.rendererSource', { app: appRender.app }) }}
      </div>
      <!-- A card declared `expand`: the body is the card module, mounted here
           through the same host the chat uses (CardHost in body-only mode), so
           the theme / locale remount, the capability bridge and the fallback
           behave exactly as they do inline. The shell — icon, name, summary,
           duration, status — is the header above, drawn by the platform. -->
      <CardHost
        v-if="show && activeCard"
        :key="cardKey"
        :block="activeCard.block"
        :session-id="activeCard.sessionId"
        :task-entry="activeCard.taskEntry"
        :get-agent-backend="activeCard.getAgentBackend"
        :get-agent-name="activeCard.getAgentName"
        :get-agent-avatar="activeCard.getAgentAvatar"
        body-only
        @task-card-click="$emit('task-card-click', $event)"
        @open-app="$emit('open-app', $event)"
      />
      <!-- A tool body is drawn through the ONE host: a built-in declaration's
           mount adapter and an app's `toolRenderers[]` module follow the same
           path. The shell — icon, name, summary, duration, status — is the
           header above, drawn by the platform. No declaration / no mount /
           share mode / not-yet-fetched input keeps the string fallback. -->
      <ToolRenderHost
        v-else-if="show && toolBodyRender"
        :key="'input-' + toolBodyRender.binding"
        :render="toolBodyRender"
        :item="toolRenderItem"
        part="input"
        :fallback-html="toolInputHtml"
        @open-app="$emit('open-app', $event)"
      />
      <div v-else v-html="toolInputHtml"></div>
      <!-- Tool output section. An app module draws the whole body (it gets the
           output in `ctx.item.output`), so the platform's output section would
           just duplicate it. A declared tool's result body also mounts through
           the host (`mountOutput`), keeping the annotation flow intact. -->
      <div v-if="toolOutputHtml && !appRender" class="tool-output-section tool-content-wrap word-wrap">
        <div class="tool-output-header">
          <span class="tool-output-label">output</span>
          <span v-if="toolStatus === 'error'" class="tool-output-status tool-output-error">error</span>
          <!-- Partial output from a tool the turn stopped waiting for is not an
               "ok" result either. -->
          <span v-else-if="toolStatus === 'interrupted'" class="tool-output-status tool-output-interrupted">{{ $t('chat.contentBlocks.toolInterrupted') }}</span>
          <span v-else class="tool-output-status tool-output-success">ok</span>
          <span class="tool-output-header-actions">
            <button class="tool-content-copy-btn" data-action="copy" data-content-selector=".tool-output-body" type="button" :title="$t('common.copy')" :aria-label="$t('common.copy')" v-html="COPY_ICON_SVG" />
            <button class="tool-content-wrap-btn is-wrapped" data-action="wrap" data-content-selector=".tool-output-body" type="button" :title="$t('toolDetailBlock.wrapOn')" :aria-label="$t('toolDetailBlock.wrapOn')" v-html="WRAP_ICON_SVG" />
          </span>
        </div>
        <div class="tool-output-body">
          <ToolRenderHost
            v-if="toolOutputRender"
            :key="'output-' + toolOutputRender.binding"
            :render="toolOutputRender"
            :item="toolRenderItem"
            part="output"
            :fallback-html="toolOutputHtml"
            @open-app="$emit('open-app', $event)"
          />
          <div v-else v-html="toolOutputHtml"></div>
        </div>
      </div>
    </div>
  </BottomSheet>

  <!-- Table row expand modal -->
  <TableRowModal
    :data="tableRowModal"
    @close="closeTableRowModal"
    @prev="tableRowPrev"
    @next="tableRowNext"
  />
</template>

<script setup>
import { computed, ref, onMounted, onUpdated, nextTick, inject, watch } from 'vue'
import { CheckCircle2, CircleSlash, XCircle } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import TableRowModal from '@/components/common/TableRowModal.vue'
import CardHost from '@/components/chat/CardHost.vue'
import ToolRenderHost from '@/components/chat/ToolRenderHost.vue'
import { cardIconFor, getToolIcon, toolDisplayName } from '@/utils/icons'
import { formatDuration } from '@/utils/format.ts'
import { loadRenderers, renderersEpoch, renderersLoaded, resolveToolRender } from '@/utils/renderers'
import { isShareMode } from '@/share/shareMode'
import { handleToolAction, handleToolContentHeaderClick, COPY_ICON_SVG, WRAP_ICON_SVG, updateAskSubmitState, restoreAskStatesInContainer, handleAskSupplementaryInput, handleAskSubmitShortcut } from '@/utils/renderToolDetail.ts'
import { useLocalhostUrlClickHandler } from '@/composables/useLocalhostAnnotation.ts'
import { store } from '@/stores/app.ts'
import { useTableRowExpand } from '@/composables/useTableRowExpand.ts'
import { handleCommitAnnotationClick } from '@/composables/useCommitDetailPopover.ts'
import { readLineTargetFromEl } from '@/composables/useFilePathAnnotation.ts'

const props = defineProps({
  show: { type: Boolean, default: false },
  toolName: { type: String, default: '' },
  toolSubagentType: { type: String, default: '' },
  toolSummary: { type: String, default: '' },
  toolInputHtml: { type: String, default: '' },
  toolOutputHtml: { type: String, default: '' },
  toolStatus: { type: String, default: '' },
  toolDone: { type: Boolean, default: true },
  toolDuration: { type: Number, default: 0 },
  displayNameOverride: { type: String, default: '' },
  // Set when the body is a card module rather than rendered HTML: a card block
  // whose declaration says `expand` opens here (see useToolDetailDrawer).
  activeCard: { type: Object, default: null },
  // What a tool renderer needs to build `ctx.item`: the input object, the raw
  // output text, the ask-card key (the drawer only holds the rendered HTML too).
  toolInput: { type: Object, default: () => ({}) },
  toolOutput: { type: String, default: '' },
  toolCallId: { type: String, default: '' },
  toolAskKey: { type: String, default: '' },
})

const emit = defineEmits(['close', 'file-open', 'send-message', 'task-card-click', 'open-app'])

const category = computed(() => getToolIcon(props.toolName).category)
// A card's icon is named in its declaration (`clock` / the generic card glyph),
// not looked up by tool name — the same source the inline card uses.
const headerIcon = computed(() =>
  props.activeCard ? cardIconFor(props.activeCard.icon) : getToolIcon(props.toolName).icon,
)
// Opening a DIFFERENT card while the drawer stays open must mount the new
// module: the host keeps an already-mounted body (it only mounts on fold/unfold),
// so the identity of the card has to reach it as a key.
const cardKey = computed(() => {
  const block = props.activeCard?.block
  return String(block?.id ?? block?.name ?? '')
})
const displayName = computed(() => {
  if (props.displayNameOverride) return props.displayNameOverride
  if (props.toolSubagentType) {
    const raw = props.toolSubagentType
    return raw.charAt(0).toUpperCase() + raw.slice(1)
  }
  // OpenCode 2.x stores the delegation tool as "subagent"; show the localized
  // Agent label instead of the raw wire name when no sub-agent type is available.
  // (toolDisplayName applies the same agent-family rule as the card strip.)
  return toolDisplayName(props.toolName)
})

// ── App-declared tool renderers ──
// The declaration list is runtime data (it arrives asynchronously and changes
// when an app is installed or a renderer switched off), so the reads below are
// tracked through this tick and re-evaluated when it moves.
const renderersTick = ref(0)
function reloadRendererDecls() {
  void loadRenderers().then(() => {
    renderersTick.value++
  })
}
onMounted(() => {
  if (!renderersLoaded()) reloadRendererDecls()
})
watch(renderersEpoch, reloadRendererDecls)

/**
 * The resolution in force for this tool (built-in or app module), or null.
 *
 * Share pages mount no modules at all, exactly like the card host: they keep
 * the platform-rendered string fallback.
 */
const resolvedRender = computed(() => {
  void renderersTick.value
  if (isShareMode()) return null
  return resolveToolRender(props.toolName)
})

/** The app-declared module, when the declaration comes from an app. */
const appRender = computed(() => {
  const resolved = resolvedRender.value
  return resolved && resolved.source !== 'builtin' ? resolved : null
})

const hasToolInput = computed(() => {
  const input = props.toolInput
  return !!input && typeof input === 'object' && Object.keys(input).length > 0
})
const hasToolOutput = computed(() => props.toolOutput !== '')

/** The declaration whose body should mount, or null for the string fallback. */
const toolBodyRender = computed(() => {
  const resolved = resolvedRender.value
  if (!resolved || typeof resolved.mount !== 'function') return null
  // Built-in tools need real input before mounting (loading / empty states
  // keep the platform string computed by useToolDetailDrawer); an app module
  // keeps its previous behaviour of mounting even before the lazy fetch lands.
  if (!appRender.value && !hasToolInput.value) return null
  return resolved
})

const toolOutputRender = computed(() => {
  const resolved = resolvedRender.value
  if (!resolved || typeof resolved.mountOutput !== 'function') return null
  if (!appRender.value && !hasToolOutput.value) return null
  return resolved
})

/** The tool call as the module sees it (`ctx.item`). */
const toolRenderItem = computed(() => ({
  kind: 'tool',
  name: props.toolName,
  title: displayName.value,
  summary: props.toolSummary,
  data: props.toolInput || {},
  hasInput: hasToolInput.value,
  askKey: props.toolAskKey,
  // Lazy: the drawer fetches the result after opening, so this starts empty and
  // the host remounts the module once it lands.
  output: props.toolOutput,
  status: props.toolStatus,
  done: props.toolDone,
  durationMs: props.toolDuration,
  toolCallId: props.toolCallId,
}))

const { handleLocalhostUrlClick } = useLocalhostUrlClickHandler()
const { tableRowModal, closeTableRowModal, tableRowPrev, tableRowNext, handleTableRowClick, onTableMouseDown, onTableTouchStart } = useTableRowExpand()

// Switching to a worktree is a PROJECT switch — route it through the injected
// hotSwitchProject (provided by App.vue) instead of a direct store.setProject,
// which would skip the keyed subtree rebuild and the staged-input clear (a
// quote staged in the previous project would then leak into the new one).
// Falls back to setProject when the provider is absent (shallow mounts).
const hotSwitchProject = inject('hotSwitchProject', null)

async function handleBodyClick(event) {
  // Handle tool content header clicks (copy + wrap toggle) — highest priority
  if (handleToolContentHeaderClick(event)) return

  if (props.toolName && handleToolAction(props.toolName, event, emit)) return

  // Handle localhost URL open buttons — bottom sheet is teleported to <body>,
  // ChatMessageList's handleChatClick won't see these clicks.
  if (handleLocalhostUrlClick(event)) return

  // Handle table row click — open row-form modal
  if (handleTableRowClick(event)) return

  // Commit annotation (chip → detail card, git button → commit files) — the
  // bottom sheet is teleported to <body>, so ChatMessageList's handleChatClick
  // never sees these clicks.
  if (handleCommitAnnotationClick(event)) return
  // Handle file-open buttons or path
  const fileBtn = event.target.closest('.chat-file-open-btn, .chat-file-path')
  if (fileBtn) {
    const { filePath, lineStart, lineEnd, lineRanges } = readLineTargetFromEl(fileBtn)
    if (filePath) {
      const payload = { path: filePath, lineStart, lineEnd }
      emit('file-open', lineRanges ? { ...payload, lineRanges } : payload)
    }
    return
  }
  // Handle worktree action buttons
  const wtBtn = event.target.closest('.chat-worktree-btn')
  if (wtBtn) {
    const wtPath = wtBtn.getAttribute('data-worktree-path')
    if (wtPath) {
      if (hotSwitchProject) await hotSwitchProject(wtPath)
      else await store.setProject(wtPath)
    }
    return
  }
  event.stopPropagation()
}

function handleBodyInput(event) {
  // Typing in the supplementary field also persists the note, so it survives a
  // re-render (the field itself is part of the v-html body).
  if (handleAskSupplementaryInput(event)) return
  const askView = event.target.closest('.ask-question-view')
  if (askView) updateAskSubmitState(askView)
}

/**
 * Ctrl/Cmd+Enter submits the ask card the keystroke happened in. Scoped to the
 * card (not "the open drawer") so it stays correct when the chat list shows the
 * same card behind the sheet.
 */
function handleBodyKeydown(event) {
  handleAskSubmitShortcut(event, emit)
}

// The ask-card body is rebuilt from an HTML string whenever toolInputHtml
// changes, which discards the user's selection / note / submitted flag. Re-apply
// the stored answer after every update — and on mount too, since the drawer is
// mounted fresh each time it is opened (onUpdated does not fire on initial
// mount). The helper returns immediately when the body holds no keyed card.
const bodyRef = ref(null)
function restoreAskStates() {
  if (bodyRef.value) restoreAskStatesInContainer(bodyRef.value)
}
onMounted(() => nextTick(restoreAskStates))
onUpdated(restoreAskStates)

</script>

<style scoped>
/* Header — tool-specific accent colors */
.tool-detail-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  flex: 1;
  --tool-accent: var(--text-muted);
}

.tool-detail-header[data-category="file"]     { --tool-accent: var(--accent-color); }
.tool-detail-header[data-category="bash"]     { --tool-accent: #10b981; }
.tool-detail-header[data-category="search"]   { --tool-accent: #8b5cf6; }
.tool-detail-header[data-category="task"]     { --tool-accent: #f59e0b; }
.tool-detail-header[data-category="plan"]     { --tool-accent: var(--accent-color); }
.tool-detail-header[data-category="agent"]    { --tool-accent: #ec4899; }
.tool-detail-header[data-category="skill"]    { --tool-accent: #06b6d4; }
.tool-detail-header[data-category="ask"]      { --tool-accent: #f97316; }
.tool-detail-header[data-category="fallback"] { --tool-accent: var(--text-muted); }

:root[data-theme-base="dark"] .tool-detail-header[data-category="bash"]   { --tool-accent: #34d399; }
:root[data-theme-base="dark"] .tool-detail-header[data-category="search"] { --tool-accent: #a78bfa; }
:root[data-theme-base="dark"] .tool-detail-header[data-category="task"]   { --tool-accent: #fbbf24; }
:root[data-theme-base="dark"] .tool-detail-header[data-category="agent"]  { --tool-accent: #f472b6; }
:root[data-theme-base="dark"] .tool-detail-header[data-category="skill"]  { --tool-accent: #22d3ee; }
:root[data-theme-base="dark"] .tool-detail-header[data-category="ask"]    { --tool-accent: #fb923c; }

.tool-detail-header-icon {
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-sm);
  color: color-mix(in srgb, var(--tool-accent) 80%, transparent);
  background: color-mix(in srgb, var(--tool-accent) 14%, transparent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.tool-detail-header-name {
  font-weight: var(--font-weight-semibold);
  color: var(--tool-accent);
  font-size: var(--font-size-md);
  flex-shrink: 0;
}

.tool-detail-header-summary {
  color: var(--text-hint);
  font-size: var(--font-size-sm);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
}

.tool-detail-status {
  flex-shrink: 0;
  margin-left: auto;
}

/* Interrupted is a verdict of its own, so it gets the text label the other two
   verdicts only carry as an icon: nothing failed, and the reader would otherwise
   read a bare amber glyph as a warning. */
.tool-detail-interrupted {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  margin-left: auto;
  flex-shrink: 0;
  color: #f59e0b;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
}

.tool-detail-duration {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-medium);
  background: color-mix(in srgb, var(--tool-accent) 12%, transparent);
  color: color-mix(in srgb, var(--tool-accent) 90%, transparent);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

/* Body */
.tool-detail-body {
  padding: var(--space-6) var(--space-5);
  overflow-y: auto;
  overflow-x: clip;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  flex: 1;
  cursor: default;
}

/* 来源行：正文（含结果）由某个应用的模块画时，正文上方一行出处。
   与 MCP 设置页「来自应用」同一档调子：muted 小字，不抢内容。 */
.tool-render-source {
  margin-bottom: var(--space-4);
  padding-bottom: var(--space-3);
  border-bottom: 1px solid var(--border-color);
  font-size: var(--font-size-2xs, 11px);
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Tint the bottom sheet header with tool accent color */
:deep(.bs-header) {
  --tool-accent: var(--text-muted);
  background: color-mix(in srgb, var(--tool-accent) 5%, transparent);
  border-bottom-color: color-mix(in srgb, var(--tool-accent) 15%, var(--border-color));
}
</style>

<style>
/* Non-scoped styles for v-html penetration — tool detail rendering in bottom sheet.
   Content blocks (output code, terminal bodies, prompt cards, message bodies) are
   deliberately square; only tags, badges and icon buttons keep a small radius. */
.tool-detail-body .tool-output-section {
  margin-top: var(--space-4);
  border-top: 1px solid var(--border-color);
  padding-top: var(--space-4);
}

.tool-detail-body .tool-output-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-bottom: var(--space-3);
}

.tool-detail-body .tool-output-header-actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  margin-left: auto;
}

/* "output" names the block below — it is a SECTION LABEL, not a result. It used
   to wear the exact same green pill as the ok/error chip beside it, so the row
   read as two equal statuses and the label looked like a second "success"
   badge. Give it the typographic label tier (muted, uppercase, letter-spaced,
   no pill) and leave the pill to the status chip, which is the only thing in
   this row that carries a verdict. */
.tool-detail-body .tool-output-label {
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  font-weight: var(--font-weight-semibold);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.tool-detail-body .tool-output-status {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-semibold);
}

.tool-detail-body .tool-output-success {
  background: rgba(34, 197, 94, 0.12);
  color: #16a34a;
}

:root[data-theme-base="dark"] .tool-detail-body .tool-output-success {
  background: rgba(74, 222, 128, 0.15);
  color: #4ade80;
}

.tool-detail-body .tool-output-error {
  background: rgba(239, 68, 68, 0.12);
  color: #dc2626;
}

:root[data-theme-base="dark"] .tool-detail-body .tool-output-error {
  background: rgba(248, 113, 113, 0.15);
  color: #fca5a5;
}

.tool-detail-body .tool-output-interrupted {
  background: rgba(245, 158, 11, 0.14);
  color: #b45309;
}

:root[data-theme-base="dark"] .tool-detail-body .tool-output-interrupted {
  background: rgba(251, 191, 36, 0.16);
  color: #fbbf24;
}

.tool-detail-body .tool-output-body {
  overflow-y: auto;
  overflow-x: hidden;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  min-width: 0;
}

/* Markdown output in tool output body — reuse agent-call-prompt styling.
   Font sizes are 1px larger than ContentBlocks (11px) to match the
   BottomSheet's 12px base font-size for better readability. */
.tool-detail-body .tool-output-body .agent-call-prompt {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: normal;
  overflow-wrap: break-word;
  padding: var(--space-3) var(--space-4);
  background: var(--bg-tertiary);
  border-radius: 0;
  font-family: inherit;
  line-height: var(--line-height-relaxed);
}
.tool-detail-body .tool-output-body .agent-call-prompt p:first-child {
  margin-top: 0;
}
.tool-detail-body .tool-output-body .agent-call-prompt p:last-child {
  margin-bottom: 0;
}
.tool-detail-body .tool-output-body .agent-call-prompt h1,
.tool-detail-body .tool-output-body .agent-call-prompt h2,
.tool-detail-body .tool-output-body .agent-call-prompt h3,
.tool-detail-body .tool-output-body .agent-call-prompt h4 {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  margin: var(--space-4) 0 var(--space-2);
  color: var(--text-primary);
}
.tool-detail-body .tool-output-body .agent-call-prompt ul,
.tool-detail-body .tool-output-body .agent-call-prompt ol {
  margin: var(--space-2) 0;
  padding-left: var(--space-8);
}
.tool-detail-body .tool-output-body .agent-call-prompt li {
  margin: var(--space-1) 0;
}
.tool-detail-body .tool-output-body .agent-call-prompt code {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  background: color-mix(in srgb, var(--text-secondary) 8%, transparent);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
}
.tool-detail-body .tool-output-body .agent-call-prompt pre {
  margin: var(--space-2) 0;
  padding: var(--space-3) var(--space-4);
  background: var(--bg-secondary);
  border-radius: 0;
  overflow-x: auto;
}
.tool-detail-body .tool-output-body .agent-call-prompt pre code {
  background: none;
  padding: 0;
  font-size: var(--font-size-sm);
}
.tool-detail-body .tool-output-body .agent-call-prompt strong {
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.tool-detail-body .tool-output-body .agent-call-prompt hr {
  border: none;
  border-top: 1px solid var(--border-color);
  margin: var(--space-3) 0;
}

/* Agent call view — shared (Agent/Task) and codex sub-agent lifecycle frames.
   Mirrors .content-blocks .agent-call-* so the bottom-sheet detail shows the
   same layout for claude-style delegations and codex control frames. */
.tool-detail-body .agent-call-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .agent-call-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.tool-detail-body .agent-type-badge {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(236, 72, 153, 0.12);
  color: #db2777;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}
:root[data-theme-base="dark"] .tool-detail-body .agent-type-badge {
  background: rgba(244, 114, 182, 0.15);
  color: #f472b6;
}
.tool-detail-body .agent-call-desc {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

/* Codex sub-agent lifecycle activity frame */
.tool-detail-body .codex-activity-badge {
  background: rgba(59, 130, 246, 0.12);
  color: #2563eb;
}
:root[data-theme-base="dark"] .tool-detail-body .codex-activity-badge {
  background: rgba(96, 165, 250, 0.15);
  color: #60a5fa;
}
.tool-detail-body .codex-agent-path,
.tool-detail-body .codex-agent-thread,
.tool-detail-body .wait-call-sender {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-xs);
}
.tool-detail-body .codex-agent-path code,
.tool-detail-body .codex-agent-thread code,
.tool-detail-body .wait-call-sender code {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  word-break: break-all;
}
.tool-detail-body .codex-agent-path-label {
  color: var(--text-muted);
  font-size: var(--font-size-2xs);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  flex-shrink: 0;
}

/* Codex collaboration wait */
.tool-detail-body .wait-call-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.tool-detail-body .wait-call-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.tool-detail-body .wait-call-label {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(107, 114, 128, 0.12);
  color: var(--text-secondary);
  font-weight: var(--font-weight-semibold);
}
.tool-detail-body .wait-call-status {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.tool-detail-body .wait-call-agents {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
}

.tool-detail-body .tool-output-section.tool-content-wrap:not(.word-wrap) .tool-output-body {
  overflow-x: auto;
}

.tool-detail-body .tool-output-section.tool-content-wrap:not(.word-wrap) .tool-output-content {
  display: inline-block;
  min-width: 100%;
}

.tool-detail-body .tool-output-section.tool-content-wrap:not(.word-wrap) .tool-output-body pre {
  white-space: pre;
  word-break: normal;
  overflow-wrap: normal;
}

.tool-detail-body .tool-output-body pre {
  margin: 0;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.tool-detail-body .tool-output-content pre {
  background: var(--bg-tertiary);
  border-radius: 0;
  padding: var(--space-4) var(--space-5);
}

/* File header */
.tool-detail-body .tool-file-header {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  margin-bottom: var(--space-3);
  padding-bottom: var(--space-3);
  padding-right: calc(22 * var(--dp));
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
}

.tool-detail-body .tool-file-header .chat-file-open-btn {
  position: absolute;
  top: 0;
  right: 0;
  flex-shrink: 0;
}

.tool-detail-body .tool-file-path {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--accent-color);
  word-break: break-all;
  flex: 1;
  min-width: 0;
}

/* Edit diff */
.tool-detail-body .edit-diff-view {
  display: flex;
  flex-direction: column;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}

.tool-detail-body .edit-diff-replace-all {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(245, 158, 11, 0.12);
  color: #d97706;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}

.tool-detail-body .edit-diff-scroll {
  overflow-x: auto;
  min-width: 0;
}

/* ─── Tool content header (copy + wrap toggle) ─── */
.tool-detail-body .tool-content-header {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-1);
  padding: var(--space-1) 0;
  user-select: none;
  flex-shrink: 0;
}

.tool-detail-body .tool-content-header-actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
}

.tool-detail-body .tool-content-copy-btn,
.tool-detail-body .tool-content-wrap-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  padding: 0;
  opacity: var(--opacity-muted);
  transition: opacity var(--duration-base), color var(--duration-base), background var(--duration-base);
  outline: none;
  box-shadow: none;
}

@media (hover: hover) {
  .tool-detail-body .tool-content-copy-btn:hover,
  .tool-detail-body .tool-content-wrap-btn:hover {
    opacity: 1;
    color: var(--text-secondary, #555);
    background: var(--bg-secondary, #e9ecef);
  }
}

.tool-detail-body .tool-content-copy-btn:active,
.tool-detail-body .tool-content-wrap-btn:active {
  background: var(--border-color, #dee2e6);
}

/* Copied state: the glyph swap and tint are shared (css/copy-button.css).
   Nothing to restate here — the old rule forced `width: auto` for a text label
   that no longer exists. */

.tool-detail-body .tool-content-wrap-btn.is-wrapped {
  opacity: var(--opacity-hover);
  color: var(--accent-color, #4a90d9);
}

@media (hover: hover) {
  .tool-detail-body .tool-content-wrap-btn.is-wrapped:hover {
    opacity: 1;
  }
}

/* ─── Wrap toggle: word-wrap on (default) ─── */
.tool-detail-body .tool-content-wrap.word-wrap .edit-diff-scroll,
.tool-detail-body .tool-content-wrap.word-wrap .file-write-body,
.tool-detail-body .tool-content-wrap.word-wrap .file-preview-body {
  overflow-x: hidden;
}

.tool-detail-body .tool-content-wrap.word-wrap .edit-diff-body,
.tool-detail-body .tool-content-wrap.word-wrap .file-write-body,
.tool-detail-body .tool-content-wrap.word-wrap .file-preview-body,
.tool-detail-body .tool-content-wrap.word-wrap .file-write-line,
.tool-detail-body .tool-content-wrap.word-wrap .file-preview-line,
.tool-detail-body .tool-content-wrap.word-wrap .edit-diff-del,
.tool-detail-body .tool-content-wrap.word-wrap .edit-diff-add {
  white-space: pre-wrap;
  word-break: break-all;
  overflow-wrap: break-word;
  min-width: 0;
}

/* ─── Wrap toggle: no-wrap ─── */
.tool-detail-body .tool-content-wrap:not(.word-wrap) .edit-diff-body,
.tool-detail-body .tool-content-wrap:not(.word-wrap) .edit-diff-del,
.tool-detail-body .tool-content-wrap:not(.word-wrap) .edit-diff-add,
.tool-detail-body .tool-content-wrap:not(.word-wrap) .file-write-line,
.tool-detail-body .tool-content-wrap:not(.word-wrap) .file-preview-line {
  min-width: max-content;
}

.tool-detail-body .tool-content-wrap:not(.word-wrap) .file-write-body,
.tool-detail-body .tool-content-wrap:not(.word-wrap) .file-preview-body {
  min-width: 0;
}

.tool-detail-body .edit-diff-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}

/* Edit diffs.
   Row tint + leading rail come from the shared diff-row stylesheet
   (css/diff-rows.css); only the text colour is local. Kept as one rule per
   surface because the wrap/no-wrap geometry above must not be overridden. */
.tool-detail-body .edit-diff-del {
  color: #dc2626;
  white-space: pre;
}

.tool-detail-body .edit-diff-add {
  color: #16a34a;
  white-space: pre;
}

:root[data-theme-base="dark"] .tool-detail-body .edit-diff-del {
  color: #fca5a5;
}

:root[data-theme-base="dark"] .tool-detail-body .edit-diff-add {
  color: #86efac;
}

:root[data-theme-base="dark"] .tool-detail-body .edit-diff-replace-all {
  background: rgba(251, 191, 36, 0.15);
  color: #fbbf24;
}

/* File preview */
.tool-detail-body .file-preview-view {
  display: flex;
  flex-direction: column;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}

.tool-detail-body .file-preview-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
  overflow-x: auto;
  min-width: 0;
}

.tool-detail-body .file-preview-line {
  white-space: pre;
  color: var(--text-primary);
}

/* File write */
.tool-detail-body .file-write-view {
  display: flex;
  flex-direction: column;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}

.tool-detail-body .file-write-badge {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(59, 130, 246, 0.12);
  color: #2563eb;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}

:root[data-theme-base="dark"] .tool-detail-body .file-write-badge {
  background: rgba(96, 165, 250, 0.15);
  color: #93c5fd;
}

.tool-detail-body .file-write-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
  overflow-x: auto;
  min-width: 0;
}

.tool-detail-body .file-write-line {
  white-space: pre;
  color: var(--text-primary);
}

/* JSON fallback */
.tool-detail-body .tool-json-body {
  white-space: pre;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  overflow-x: auto;
}

.tool-detail-body .tool-json-body.tool-content-wrap.word-wrap {
  white-space: pre-wrap;
  word-break: break-all;
  overflow-wrap: break-word;
  overflow-x: hidden;
}

.tool-detail-body .tool-json-body code {
  font-family: inherit;
}

/* Bash terminal */
.tool-detail-body .bash-terminal-view {
  white-space: normal;
}

.tool-detail-body .bash-terminal-desc {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  margin-bottom: var(--space-3);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.tool-detail-body .bash-terminal-body {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
  background: var(--bg-tertiary);
  border-radius: 0;
  padding: var(--space-4) var(--space-5);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.tool-detail-body .bash-prompt {
  color: #16a34a;
  font-weight: var(--font-weight-bold);
  margin-right: var(--space-2);
}

:root[data-theme-base="dark"] .tool-detail-body .bash-prompt {
  color: #4ade80;
}

.tool-detail-body .bash-command {
  color: var(--text-primary);
}

/* Wrap toggle: no-wrap mode → horizontal scroll for the command line.
   word-wrap mode uses bash-terminal-body's pre-wrap + break-word (default). */
.tool-detail-body .tool-content-wrap:not(.word-wrap) .bash-terminal-body {
  white-space: pre;
  overflow-x: auto;
  min-width: max-content;
}

/* Grep search */
.tool-detail-body .grep-search-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.tool-detail-body .grep-pattern-row,
.tool-detail-body .grep-path-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
}

.tool-detail-body .grep-label {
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

:root[data-theme-base="dark"] .tool-detail-body .grep-label {
  background: rgba(167, 139, 250, 0.15);
  color: #a78bfa;
}

.tool-detail-body .grep-pattern-text,
.tool-detail-body .grep-path-text {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  color: var(--text-primary);
}

.tool-detail-body .grep-tags-row,
.tool-detail-body .bash-tags-row,
.tool-detail-body .web-search-tags-row,
.tool-detail-body .web-fetch-tags-row,
.tool-detail-body .glob-tags-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-1);
}

.tool-detail-body .grep-mode-tag {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(139, 92, 246, 0.08);
  color: #8b5cf6;
  font-weight: var(--font-weight-medium);
}

:root[data-theme-base="dark"] .tool-detail-body .grep-mode-tag {
  background: rgba(167, 139, 250, 0.12);
  color: #a78bfa;
}

/* Glob pattern */
.tool-detail-body .glob-pattern-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.tool-detail-body .glob-pattern-row,
.tool-detail-body .glob-path-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
}

.tool-detail-body .glob-label {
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

:root[data-theme-base="dark"] .tool-detail-body .glob-label {
  background: rgba(167, 139, 250, 0.15);
  color: #a78bfa;
}

.tool-detail-body .glob-pattern-text,
.tool-detail-body .glob-path-text {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  color: var(--text-primary);
}

/* WebSearch */
.tool-detail-body .web-search-view {
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.tool-detail-body .web-search-query {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  color: var(--text-primary);
}

.tool-detail-body .web-search-icon {
  flex-shrink: 0;
  font-size: var(--font-size-lg);
  line-height: var(--line-height-snug);
}

.tool-detail-body .web-search-text {
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* WebFetch */
.tool-detail-body .web-fetch-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.tool-detail-body .web-fetch-url-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
}

.tool-detail-body .web-fetch-label {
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

:root[data-theme-base="dark"] .tool-detail-body .web-fetch-label {
  background: rgba(167, 139, 250, 0.15);
  color: #a78bfa;
}

.tool-detail-body .web-fetch-link {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--accent-color);
  text-decoration: none;
  word-break: break-all;
}

.tool-detail-body .web-fetch-link:hover {
  text-decoration: underline;
}

.tool-detail-body .web-fetch-text {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  color: var(--text-primary);
}

.tool-detail-body .web-fetch-prompt {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* Agent call */
.tool-detail-body .agent-call-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.tool-detail-body .agent-call-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.tool-detail-body .agent-type-badge {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(236, 72, 153, 0.12);
  color: #db2777;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}

:root[data-theme-base="dark"] .tool-detail-body .agent-type-badge {
  background: rgba(244, 114, 182, 0.15);
  color: #f472b6;
}

.tool-detail-body .agent-call-desc {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.tool-detail-body .agent-call-prompt {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: normal;
  overflow-wrap: break-word;
  padding: var(--space-3) var(--space-5);
  background: var(--bg-tertiary);
  border-radius: 0;
  font-family: inherit;
  line-height: var(--line-height-relaxed);
}
.tool-detail-body .agent-call-prompt p:first-child {
  margin-top: 0;
}
.tool-detail-body .agent-call-prompt p:last-child {
  margin-bottom: 0;
}
.tool-detail-body .agent-call-prompt h1,
.tool-detail-body .agent-call-prompt h2,
.tool-detail-body .agent-call-prompt h3,
.tool-detail-body .agent-call-prompt h4 {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  margin: var(--space-4) 0 var(--space-2);
  color: var(--text-primary);
}
.tool-detail-body .agent-call-prompt ul,
.tool-detail-body .agent-call-prompt ol {
  margin: var(--space-2) 0;
  padding-left: var(--space-8);
}
.tool-detail-body .agent-call-prompt li {
  margin: var(--space-1) 0;
}
.tool-detail-body .agent-call-prompt code {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  background: color-mix(in srgb, var(--text-secondary) 8%, transparent);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
}
.tool-detail-body .agent-call-prompt pre {
  margin: var(--space-2) 0;
  padding: var(--space-3) var(--space-4);
  background: var(--bg-secondary);
  border-radius: 0;
  overflow-x: auto;
}
.tool-detail-body .agent-call-prompt pre code {
  background: none;
  padding: 0;
  font-size: var(--font-size-sm);
}
.tool-detail-body .agent-call-prompt strong {
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.tool-detail-body .agent-call-prompt hr {
  border: none;
  border-top: 1px solid var(--border-color);
  margin: var(--space-3) 0;
}

/* Skill call */
.tool-detail-body .skill-call-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.tool-detail-body .skill-call-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.tool-detail-body .skill-call-icon {
  font-size: var(--font-size-lg);
  flex-shrink: 0;
}

.tool-detail-body .skill-call-name {
  font-weight: var(--font-weight-semibold);
  color: #0891b2;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
}

:root[data-theme-base="dark"] .tool-detail-body .skill-call-name {
  color: #22d3ee;
}

.tool-detail-body .skill-call-args {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  padding: var(--space-3) var(--space-5);
  background: var(--bg-tertiary);
  border-radius: 0;
  font-family: var(--font-mono);
  line-height: var(--line-height-normal);
}

/* Localhost <a> links in tool output pre blocks */
.tool-detail-body pre a[href] {
  color: var(--accent-color, #4a90d9);
  text-decoration: none;
}

.tool-detail-body pre a[href]:hover {
  text-decoration: underline;
}

/* ── New tool renderer styles ── */

/* LS directory view */
.tool-detail-body .ls-dir-view {
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .ls-dir-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.tool-detail-body .ls-dir-icon {
  font-size: var(--font-size-lg);
  flex-shrink: 0;
}
.tool-detail-body .ls-dir-path {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--accent-color);
  word-break: break-all;
}

/* Todo write */
.tool-detail-body .todo-write-view {
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}
.tool-detail-body .todo-write-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.tool-detail-body .todo-item {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding: var(--space-1) 0;
}
.tool-detail-body .todo-icon {
  flex-shrink: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}
.tool-detail-body .todo-content {
  overflow-wrap: break-word;
  color: var(--text-primary);
}
.tool-detail-body .todo-done .todo-icon { color: #16a34a; }
.tool-detail-body .todo-active .todo-icon { color: #f59e0b; }
.tool-detail-body .todo-pending .todo-icon { color: var(--text-muted); }
.tool-detail-body .todo-done .todo-content { text-decoration: line-through; color: var(--text-muted); }
.tool-detail-body .todo-active .todo-content { font-weight: var(--font-weight-medium); }

/* Todo read */
.tool-detail-body .todo-read-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.tool-detail-body .todo-read-icon { font-size: var(--font-size-lg); }
.tool-detail-body .todo-read-label {
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
}

/* Task tool */
.tool-detail-body .task-tool-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .task-tool-field {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
}
.tool-detail-body .task-field-label {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(245, 158, 11, 0.12);
  color: #d97706;
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
  flex-shrink: 0;
  line-height: var(--line-height-normal);
}
:root[data-theme-base="dark"] .tool-detail-body .task-field-label {
  background: rgba(251, 191, 36, 0.15);
  color: #fbbf24;
}
.tool-detail-body .task-field-value {
  color: var(--text-primary);
  overflow-wrap: break-word;
}
.tool-detail-body .task-tool-empty {
  color: var(--text-muted);
  font-style: italic;
}

/* Mode switch */
.tool-detail-body .mode-switch-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.tool-detail-body .mode-switch-icon { display: inline-flex; align-items: center; font-size: var(--font-size-lg); }
.tool-detail-body .mode-switch-mode {
  font-weight: var(--font-weight-semibold);
  color: var(--accent-color);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
}

/* Worktree switch */
.tool-detail-body .worktree-switch-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.tool-detail-body .worktree-switch-icon { font-size: var(--font-size-lg); }
.tool-detail-body .worktree-switch-path {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--accent-color);
  word-break: break-all;
}

/* Send message */
.tool-detail-body .send-message-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .send-message-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.tool-detail-body .send-message-icon { font-size: var(--font-size-lg); }
.tool-detail-body .send-message-recipient {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.tool-detail-body .send-message-content {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  padding: var(--space-3) var(--space-5);
  background: var(--bg-tertiary);
  border-radius: 0;
}

/* Computer use */
.tool-detail-body .computer-use-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .computer-use-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.tool-detail-body .computer-use-icon { font-size: var(--font-size-lg); }
.tool-detail-body .computer-use-action {
  font-weight: var(--font-weight-semibold);
  text-transform: uppercase;
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(236, 72, 153, 0.12);
  color: #db2777;
}
.tool-detail-body .computer-use-desc {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* Team tool */
.tool-detail-body .team-tool-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.tool-detail-body .team-tool-icon { font-size: var(--font-size-lg); }
.tool-detail-body .team-tool-name {
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

/* Chat reply */
.tool-detail-body .chat-reply-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .chat-reply-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.tool-detail-body .chat-reply-icon { font-size: var(--font-size-lg); }
.tool-detail-body .chat-reply-recipient {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.tool-detail-body .chat-reply-message {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  padding: var(--space-3) var(--space-5);
  background: var(--bg-tertiary);
  border-radius: 0;
}

/* Save memory */
.tool-detail-body .save-memory-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .save-memory-icon { font-size: var(--font-size-lg); }
.tool-detail-body .save-memory-key {
  font-weight: var(--font-weight-semibold);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: #0891b2;
}
:root[data-theme-base="dark"] .tool-detail-body .save-memory-key {
  color: #22d3ee;
}
.tool-detail-body .save-memory-value {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  padding: var(--space-3) var(--space-5);
  background: var(--bg-tertiary);
  border-radius: 0;
}

/* Deep think */
.tool-detail-body .deep-think-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .deep-think-thinking {
  color: var(--text-muted);
  font-style: italic;
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

/* Structured output */
.tool-detail-body .structured-output-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.tool-detail-body .structured-output-icon { font-size: var(--font-size-lg); }
.tool-detail-body .structured-output-prompt {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  overflow-wrap: break-word;
}

/* Skill manage */
.tool-detail-body .skill-manage-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.tool-detail-body .skill-manage-icon { font-size: var(--font-size-lg); }
.tool-detail-body .skill-manage-action {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(6, 182, 212, 0.12);
  color: #0891b2;
  font-weight: var(--font-weight-semibold);
}
:root[data-theme-base="dark"] .tool-detail-body .skill-manage-action {
  background: rgba(34, 211, 238, 0.15);
  color: #22d3ee;
}
.tool-detail-body .skill-manage-name {
  font-weight: var(--font-weight-semibold);
  color: #0891b2;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
}
:root[data-theme-base="dark"] .tool-detail-body .skill-manage-name {
  color: #22d3ee;
}

/* Monitor */
.tool-detail-body .monitor-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .monitor-icon { font-size: var(--font-size-lg); }
.tool-detail-body .monitor-target {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.tool-detail-body .monitor-command-body {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
  background: var(--bg-tertiary);
  border-radius: 0;
  padding: var(--space-4) var(--space-5);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* ViewImage — the picture the model looked at, plus the question about it.
   The preview is a plain <img> (no lightbox marker): a click opens the file
   viewer, which is where zooming lives. */
.tool-detail-body .image-view-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}

.tool-detail-body .image-view-preview {
  display: flex;
  justify-content: center;
  padding: var(--space-3);
  background: var(--bg-tertiary);
}

.tool-detail-body .image-view-img {
  display: block;
  max-width: 100%;
  /* Half the sheet, so the query below stays reachable without scrolling on a
     phone while a tall screenshot still reads as a screenshot. */
  max-height: calc(360 * var(--dp));
  object-fit: contain;
  cursor: zoom-in;
}

.tool-detail-body .image-view-query {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.tool-detail-body .image-view-label {
  align-self: flex-start;
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(139, 92, 246, 0.12);
  color: #7c3aed;
  font-weight: var(--font-weight-semibold);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

:root[data-theme-base="dark"] .tool-detail-body .image-view-label {
  background: rgba(167, 139, 250, 0.15);
  color: #a78bfa;
}

.tool-detail-body .image-view-query-text {
  color: var(--text-primary);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

/* Image gen */
.tool-detail-body .image-gen-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  flex-wrap: wrap;
}
.tool-detail-body .image-gen-icon { font-size: var(--font-size-lg); }
.tool-detail-body .image-gen-prompt {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  overflow-wrap: break-word;
}
.tool-detail-body .image-gen-size {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(6, 182, 212, 0.12);
  color: #0891b2;
  font-weight: var(--font-weight-semibold);
}
:root[data-theme-base="dark"] .tool-detail-body .image-gen-size {
  background: rgba(34, 211, 238, 0.15);
  color: #22d3ee;
}

/* LSP */
.tool-detail-body .lsp-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  flex-wrap: wrap;
}
.tool-detail-body .lsp-icon { font-size: var(--font-size-lg); }
.tool-detail-body .lsp-method {
  font-weight: var(--font-weight-semibold);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: #0891b2;
}
:root[data-theme-base="dark"] .tool-detail-body .lsp-method {
  color: #22d3ee;
}
.tool-detail-body .lsp-file-path {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--accent-color);
  word-break: break-all;
}

/* Git tool */
.tool-detail-body .git-tool-view {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.tool-detail-body .git-tool-icon { font-size: var(--font-size-lg); }
.tool-detail-body .git-tool-body {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
  background: var(--bg-tertiary);
  border-radius: 0;
  padding: var(--space-4) var(--space-5);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  flex: 1;
  min-width: 0;
}

/* AskUserQuestion */
.tool-detail-body .ask-question-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .ask-question-empty {
  color: var(--text-muted);
  font-style: italic;
}
.tool-detail-body .ask-question-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  background: var(--bg-tertiary);
  border-radius: 0;
}
.tool-detail-body .ask-question-header {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
}
.tool-detail-body .ask-question-text {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}
.tool-detail-body .ask-question-options {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.tool-detail-body .ask-question-option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-xs);
  cursor: pointer;
  border: 1px solid var(--border-color);
  transition: background var(--duration-base), border-color var(--duration-base);
}
@media (hover: hover) {
  .tool-detail-body .ask-question-option:hover {
    background: color-mix(in srgb, var(--accent-color) 5%, transparent);
    border-color: color-mix(in srgb, var(--accent-color) 30%, var(--border-color));
  }
}
.tool-detail-body .ask-question-option.selected {
  background: color-mix(in srgb, var(--accent-color) 8%, transparent);
  border-color: var(--accent-color);
}
/* Shape/geometry is GLOBAL — see .ask-option-indicator in web/css/components.css.
   Only colour lives here, consumed by the global rule via `currentColor`. Do not
   re-declare size/border/radius: a scoped selector outranks the global class. */
.tool-detail-body .ask-option-indicator {
  color: var(--text-muted);
}
.tool-detail-body .ask-question-option.selected .ask-option-indicator {
  color: var(--accent-color);
}
.tool-detail-body .ask-option-content {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}
.tool-detail-body .ask-option-label {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.tool-detail-body .ask-option-desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.tool-detail-body .ask-question-supplementary {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding-top: var(--space-2);
}
.tool-detail-body .ask-supplementary-label {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
}
.tool-detail-body .ask-supplementary-input {
  /* Local copy of the vertical padding so the min/max height caps below stay in
     sync with it; the caps are 6 line boxes + padding (the auto-grow cap in
     renderToolDetail.ts uses the same 6, and the browser clamps `height` at
     max-height, which is what turns on the internal scrollbar past 6 lines). */
  --ask-supp-pad-y: var(--space-3);
  width: 100%;
  padding: var(--ask-supp-pad-y) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  background: var(--bg-secondary);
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
.tool-detail-body .ask-supplementary-input:focus {
  border-color: var(--accent-color);
}
.tool-detail-body .ask-supplementary-input::placeholder {
  color: var(--text-muted);
}
.tool-detail-body .ask-question-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-4);
}

.tool-detail-body .ask-question-recommend {
  padding: var(--space-3) var(--space-7);
  border-radius: var(--radius-xs);
  border: 1px solid var(--accent-color);
  background: transparent;
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  cursor: pointer;
  transition: opacity var(--duration-base), background var(--duration-base);
}

@media (hover: hover) {
  .tool-detail-body .ask-question-recommend:hover {
    background: color-mix(in srgb, var(--accent-color) 8%, transparent);
  }
}

.tool-detail-body .ask-question-view.ask-submitted .ask-question-recommend {
  background: var(--accent-color);
  color: white;
  border-color: var(--accent-color);
  cursor: default;
  opacity: 1;
}

.tool-detail-body .ask-question-submit {
  align-self: flex-end;
  padding: var(--space-3) var(--space-7);
  border-radius: var(--radius-xs);
  border: 1px solid var(--accent-color);
  background: var(--accent-color);
  color: white;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  cursor: pointer;
  transition: opacity var(--duration-base);
}
.tool-detail-body .ask-question-submit:disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}
@media (hover: hover) {
  .tool-detail-body .ask-question-submit:not(:disabled):hover {
    opacity: var(--opacity-hover);
  }
}

/* PermissionApproval */
.tool-detail-body .permission-approval-view {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.tool-detail-body .permission-tool-name {
  font-weight: var(--font-weight-semibold);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  letter-spacing: calc(0.2 * var(--dp));
  text-transform: uppercase;
}
.tool-detail-body .permission-tool-detail {
  display: flex;
  flex-direction: column;
  /* No gap: the label is a TAB sitting directly on top of the command box. */
  gap: 0;
  min-width: 0;
}
/* The label is a TAB, not a free-floating chip: flush with the box's left edge,
   rounded on top, SQUARE on the bottom, and with NO bottom border — the command
   box's own top border is its bottom edge, so all four sides of the box stay
   intact. The background is an opaque mix against the sheet surface
   (--bg-secondary) so the "attached" read survives; `transparent` would not. */
.tool-detail-body .permission-detail-label {
  align-self: flex-start;
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs) var(--radius-xs) 0 0;
  /* Literal red, not var(--tool-accent): the accent is set on
     .tool-detail-header, which is a separate slot and does NOT inherit into the
     body. Must match the command box's border exactly so the two left borders
     read as one continuous line. */
  border: 1px solid color-mix(in srgb, #ef4444 14%, var(--border-color));
  border-bottom: none;
  background: color-mix(in srgb, #ef4444 12%, var(--bg-secondary));
  color: #dc2626;
  font-weight: var(--font-weight-semibold);
  letter-spacing: calc(0.4 * var(--dp));
  text-transform: uppercase;
  white-space: nowrap;
  line-height: var(--line-height-normal);
}
:root[data-theme-base="dark"] .tool-detail-body .permission-detail-label {
  background: color-mix(in srgb, #f87171 14%, var(--bg-secondary));
  color: #fca5a5;
}
.tool-detail-body .permission-tool-detail code {
  display: block;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid color-mix(in srgb, var(--tool-accent, #ef4444) 14%, var(--border-color));
  /* Sharp, hard corners — terminal-like command block. */
  border-radius: 0;
  padding: calc(5 * var(--dp)) var(--space-4);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}
.tool-detail-body .permission-options {
  display: flex;
  gap: var(--space-4);
  flex-wrap: wrap;
}
/* Buttons reuse the .fbtn colour language from modal-footer-btn.css but drop
   the pill shape for a plain rounded-rect (same 6px as the card's ask-question
   blocks). Only the interaction-state keep-alive stays here. */
.tool-detail-body .permission-options .permission-btn {
  padding: 0 calc(14 * var(--dp));
  border-radius: var(--radius-sm);
}

/* ── Integrated button group (opt-in via .permission-btn-group) ──
   MUST stay AFTER the base .permission-options .permission-btn rule above:
   that rule sets padding + border-radius at the SAME specificity (0,3,0), so
   only source order decides. One container owns the frame and the outer
   radius; the cells own nothing, so the only lines inside are the dividers. */
.tool-detail-body .permission-btn-group {
  display: inline-flex;
  /* Same trap as .permission-result: this is a child of the column-flex
     .permission-approval-view, so without align-self it inherits
     align-items: stretch, blockifies and spans the full card width — the
     cells stay content-sized but the frame around them does not hug. */
  align-self: flex-start;
  /* Natural width: each cell sizes to its own label. `max-width: 100%` is the
     ceiling — past it the cells shrink and truncate instead of overflowing. */
  max-width: 100%;
  gap: 0;
  flex-wrap: nowrap;
  overflow: hidden;
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--text-secondary) 40%, transparent);
}
.tool-detail-body .permission-btn-group .permission-btn {
  /* Size to the label, but allow shrinking (and therefore truncating) when the
     row would exceed the container. `min-width: 0` is MANDATORY: a flex item
     defaults to `min-width: auto`, which refuses to shrink below its content —
     without it text-overflow never triggers and the group overflows the panel. */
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
/* 1px divider via box-shadow rather than border-left: a real border would take
   layout space, so each cell's share of the row would differ by 1px and the
   cells would no longer be visually even. */
.tool-detail-body .permission-btn-group > * + * {
  box-shadow: -1px 0 0 0 color-mix(in srgb, var(--text-secondary) 28%, transparent);
}
.tool-detail-body .permission-options .fbtn:disabled {
  opacity: var(--opacity-muted);
}
/* Picked button stays in the same soft-tint family as the idle interactive
   button (baseline for alignment) — border saturates, tint deepens, label
   swaps to Approved/Denied. opacity: 1 keeps it from being dimmed by the
   shared .fbtn:disabled rule that fades the unselected siblings. */
.tool-detail-body .permission-approval-view.permission-responded .permission-btn-allow {
  background: color-mix(in srgb, #16a34a 28%, var(--bg-tertiary));
  border-color: #16a34a;
  color: #15803d;
  opacity: 1;
}
.tool-detail-body .permission-approval-view.permission-responded .permission-btn-reject {
  background: color-mix(in srgb, #ef4444 24%, var(--bg-tertiary));
  border-color: #ef4444;
  color: #b91c1c;
  opacity: 1;
}
:root[data-theme-base="dark"] .tool-detail-body .permission-approval-view.permission-responded .permission-btn-allow {
  background: color-mix(in srgb, #22c55e 30%, var(--bg-tertiary));
  border-color: #22c55e;
  color: #86efac;
}
:root[data-theme-base="dark"] .tool-detail-body .permission-approval-view.permission-responded .permission-btn-reject {
  background: color-mix(in srgb, #f87171 26%, var(--bg-tertiary));
  border-color: #f87171;
  color: #fca5a5;
}

/* Permission/ask question categories for overlay header */
.tool-detail-header[data-category="permission"] { --tool-accent: #ef4444; }
:root[data-theme-base="dark"] .tool-detail-header[data-category="permission"] { --tool-accent: #f87171; }

/* Settled-permission status chip. Sized to MATCH the option buttons above it —
   same 24px height, same --font-size-sm / --font-weight-medium as .fbtn. */
.tool-detail-body .permission-result {
  /* Child of the column-flex .permission-approval-view: without align-self it
     inherits align-items: stretch, blockifies and becomes a full-width bar. */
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
.tool-detail-body .permission-result svg {
  flex-shrink: 0;
}

.tool-detail-body .permission-result-approved {
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-success) 35%, transparent);
}

.tool-detail-body .permission-result-denied {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-red) 35%, transparent);
}

/* Auto-approved renders IDENTICALLY to -approved — this reverses an earlier
   deliberate neutral tint. See ContentBlocks.vue for why. */
.tool-detail-body .permission-result-auto-approved {
  /* Same as -approved: the user asked for one consistent "allowed" look, and
     the outcome is the same either way. */
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
  border-color: color-mix(in srgb, var(--color-success) 35%, transparent);
}

/* Tool output status badge (for Write/Edit etc. that return short status) */
.tool-detail-body .tool-output-status-msg {
  padding: var(--space-3) 0;
}
.tool-detail-body .tool-output-ok-badge {
  display: inline-block;
  padding: var(--space-1) var(--space-4);
  border-radius: var(--radius-xs);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  background: rgba(34, 197, 94, 0.12);
  color: #16a34a;
}
:root[data-theme-base="dark"] .tool-detail-body .tool-output-ok-badge {
  background: rgba(74, 222, 128, 0.15);
  color: #4ade80;
}
</style>
