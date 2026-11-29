<template>
  <div class="task-overview">
    <!-- Scrollable content -->
    <div class="overview-scroll">
      <!-- Header section -->
      <div class="task-header">
        <div class="task-title-row">
          <AgentIcon class="agent-icon" :backend="taskBackend" :name="getAgentName(taskAgentId)" :avatar="taskAvatar" size="md" />
          <h2 class="task-name">{{ taskName }}</h2>
          <span class="status-badge" :class="taskStatus">
            <span v-if="taskRunningCount > 0" class="status-dot running"></span>
            <span v-else class="status-dot" :class="taskStatus"></span>
            {{ statusText }}
          </span>
        </div>
        <div class="task-meta-row">
          <span class="task-id-value" @click="copyId" :title="t('common.copy')">#{{ taskId }}</span>
          <span class="agent-name">{{ getAgentName(taskAgentId) }}</span>
          <span v-if="targetSessionId" class="target-session-name">
            {{ t('task.overview.inChat', { name: targetSessionTitle || targetSessionId }) }}
          </span>
          <span v-else class="target-session-name">{{ t('task.overview.standalone') }}</span>
        </div>
      </div>

      <!-- Trigger card: a cron task shows its schedule, an event task shows the
           forge events it listens for plus the context block injected at
           runtime. They are separate components because almost no field is
           shared — rendering one card for both produced a blank cron line and a
           meaningless "next run: none" on event tasks. -->
      <TaskScheduleCard v-if="!isEventTriggered && !isEmailTriggered" :task="task" />
      <TaskEventCard v-else-if="isEventTriggered" :task="task" />
      <TaskMailCard v-else :task="task" />

      <!-- Gating script card (collapsible). Shown only when the task has a
           script configured: an empty card would document a feature the task
           does not use. Cron tasks only, matching the backend, which ignores a
           script on an event task. -->
      <TaskScriptCard v-if="taskHasScript" :task="task" />

      <!-- Prompt preview card (collapsible) -->
      <div class="overview-card">
        <h3 class="card-title is-collapsible" @click="promptCollapsed = !promptCollapsed">
          <MessageSquare class="card-icon" :size="14" />
          <span class="card-title-text">{{ t('task.form.prompt') }}</span>
          <button class="card-toggle-btn" :title="promptCollapsed ? t('task.overview.showPrompt') : t('task.overview.hidePrompt')">
            <ChevronDown :size="14" :class="{ 'is-collapsed': promptCollapsed }" class="card-chevron" />
          </button>
        </h3>
        <div v-show="!promptCollapsed" class="prompt-body markdown-body" ref="promptBodyRef" @click="handlePromptClick"><RichTextBlock :html="renderedPrompt" /></div>
      </div>
    </div>

    <!-- Code link preview for annotated file paths in the task prompt -->
    <CodeLinkPreview v-if="codeLinkPreview.enabled.value" :preview="codeLinkPreview" />
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, nextTick, inject } from 'vue'
import { ChevronDown, MessageSquare } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { renderMarkdown } from '@/composables/useMarkdownRenderer'
import { useAgents } from '@/composables/useAgents'
import AgentIcon from '@/components/common/AgentIcon.vue'
import TaskScheduleCard from '@/components/task/TaskScheduleCard.vue'
import TaskEventCard from '@/components/task/TaskEventCard.vue'
import TaskMailCard from '@/components/task/TaskMailCard.vue'
import TaskScriptCard from '@/components/task/TaskScriptCard.vue'
import { useFilePathAnnotation } from '@/composables/useFilePathAnnotation.ts'
import { useCodeLinkPreview, handleVerifiedFilePathClick } from '@/composables/useCodeLinkPreview.ts'
import { verifyCommitHashes } from '@/composables/useCommitHashAnnotation.ts'
import { useLocalhostUrlClickHandler } from '@/composables/useLocalhostAnnotation.ts'
import { handleCodeBlockClick, handleTableBlockClick } from '@/composables/useCodeBlockHeader.ts'
import CodeLinkPreview from '@/components/file/CodeLinkPreview.vue'
import { copyText } from '@/utils/clipboard.ts'
import { apiGet } from '@/utils/api'
import { store } from '@/stores/app.ts'
import '@/assets/task-overview-card.css'
import RichTextBlock from '@/components/chat/RichTextBlock.vue'

const { t } = useI18n()
const { getAgentBackend, getAgentName, getAgentAvatar } = useAgents()
const { verifyFilePaths, openFilePath, readLineTargetFromEl } = useFilePathAnnotation()
const { handleLocalhostUrlClick } = useLocalhostUrlClickHandler()

const props = defineProps<{
  task: Record<string, unknown>
}>()

// Typed accessors for task Record<string, unknown>
const task = computed(() => props.task)
const taskId = computed(() => task.value.id as number)
const taskName = computed(() => task.value.name as string)
const taskAgentId = computed(() => task.value.agentId as string)
const taskBackend = computed(() => getAgentBackend(taskAgentId.value))
const taskAvatar = computed(() => getAgentAvatar(taskAgentId.value))
const taskStatus = computed(() => task.value.status as string)
const taskRunningCount = computed(() => task.value.runningCount as number)
const taskPrompt = computed(() => task.value.prompt as string)
// A task with no script (or a whitespace-only one) has no gate to show.
const taskHasScript = computed(() => !!((task.value.script as string) || '').trim())

// Trigger mode selects which card renders above the prompt. Absent means cron
// (the pre-event-task default the backend also assumes).
const isEventTriggered = computed(() => (task.value.triggerMode as string) === 'event')
const isEmailTriggered = computed(() => (task.value.triggerMode as string) === 'email')

// In-chat mode: show which conversation the runs land in, so the task page
// answers "where will the result appear" without opening the form.
const targetSessionId = computed(() => (task.value.targetSessionId as string) || '')
const targetSessionTitle = ref('')
watch(targetSessionId, async (id) => {
  if (!id) {
    targetSessionTitle.value = ''
    return
  }
  try {
    const data = (await apiGet('/api/ai/sessions')) as {
      sessions?: Array<{ id: string; title?: string }>
    }
    const found = (data.sessions || []).find((s) => s.id === id)
    targetSessionTitle.value = found?.title || ''
  } catch {
    targetSessionTitle.value = ''
  }
}, { immediate: true })

const promptCollapsed = ref(true)

const promptBodyRef = ref<HTMLElement | null>(null)
const renderedPrompt = ref('')
let promptRenderId = 0

// Code link preview for annotated file paths in the prompt body.
const codeLinkPreview = useCodeLinkPreview({ containerRef: promptBodyRef, source: 'task' })

// Switching to a worktree is a PROJECT switch. Route it through the injected
// hotSwitchProject (provided by App.vue) rather than calling store.setProject
// directly: the direct call skips the keyed subtree rebuild AND the staged-input
// clear, so a quote/attachment staged in the previous project would leak into
// the new one. Falls back to setProject only when the provider is absent (e.g.
// a shallow mount).
const hotSwitchProject = inject('hotSwitchProject', null) as ((path: string) => Promise<void>) | null

// Clickable task id. This is TEXT, not a button, so it keeps its own affordance
// rather than gaining a check glyph (the copy-button unification covers
// buttons). Routed through copyText so the non-secure-context fallback applies
// — the previous direct `navigator.clipboard` call silently did nothing there.
function copyId() {
  if (taskId.value) copyText(String(taskId.value))
}

const statusText = computed(() => {
  if (taskRunningCount.value > 0) return t('chat.contentBlocks.statusRunning')
  const map: Record<string, string> = {
    active: t('chat.contentBlocks.statusActive'),
    paused: t('chat.contentBlocks.statusPaused'),
    completed: t('chat.contentBlocks.statusCompleted'),
  }
  return map[taskStatus.value] || taskStatus.value
})

watch(
  () => [taskPrompt.value, store.state.projectRoot, store.state.homeDir] as const,
  ([prompt]) => {
    const renderId = ++promptRenderId
    // Unified pipeline: renderMarkdown handles KaTeX, DOMPurify, code/table headers,
    // path/commit/localhost annotations, image/audio conversion, and the media
    // figure wrapping (lightbox activation via .image-block-wrapper) automatically.
    const { html, detectedPaths, detectedSHAs } = renderMarkdown(prompt || '', { sanitize: true })

    renderedPrompt.value = html

    // Async verify file paths after DOM update
    if (detectedPaths.length > 0) {
      const uniquePaths = [...new Set(detectedPaths)]
      nextTick(() => {
        if (renderId !== promptRenderId) return
        if (promptBodyRef.value) {
          verifyFilePaths(uniquePaths, promptBodyRef.value)
        }
      })
    }
    // Async verify commit hashes after DOM update
    if (detectedSHAs.length > 0) {
      const uniqueSHAs = [...new Set(detectedSHAs)]
      nextTick(() => {
        if (renderId !== promptRenderId) return
        if (promptBodyRef.value) {
          verifyCommitHashes(uniqueSHAs, promptBodyRef.value)
        }
      })
    }
  },
  { immediate: true }
)

async function handlePromptClick(event: MouseEvent) {
  // Handle localhost URL clicks
  if (handleLocalhostUrlClick(event)) return

  // Code block header buttons (copy/wrap)
  if (handleCodeBlockClick(event)) return

  // Table block header buttons (copy/wrap)
  if (handleTableBlockClick(event)) return

  // Annotated *verified* file paths open the code link preview (same behaviour
  // as chat messages). Only data-path-type="file" elements are intercepted —
  // directories / unverified paths fall through to the handlers below.
  if (handleVerifiedFilePathClick(event, codeLinkPreview)) return

  const target = event.target as HTMLElement | null
  // Handle commit-hash clicks
  const commitEl = target?.closest('.chat-commit-hash, .chat-commit-open-btn')
  if (commitEl) {
    event.preventDefault()
    event.stopPropagation()
    const sha = commitEl.getAttribute('data-commit-sha')
    if (sha) {
      window.dispatchEvent(new CustomEvent('navigate-to-commit', { detail: { sha } }))
    }
    return
  }
  // Handle worktree action buttons
  const wtBtn = target?.closest('.chat-worktree-btn')
  if (wtBtn) {
    event.preventDefault()
    event.stopPropagation()
    codeLinkPreview.close()
    const wtPath = wtBtn.getAttribute('data-worktree-path')
    if (wtPath) {
      if (hotSwitchProject) await hotSwitchProject(wtPath)
      else await store.setProject(wtPath)
    }
    return
  }
  // Handle file-open buttons or directory path text
  const btn = target?.closest('.chat-file-open-btn[data-file-path]')
  const dirEl = target?.closest('.chat-file-path[data-file-path][data-path-type="dir"]')
  const linkOrBtn = btn || dirEl
  if (linkOrBtn) {
    event.preventDefault()
    event.stopPropagation()
    codeLinkPreview.close()
    const { filePath, lineStart, lineEnd, lineRanges } = readLineTargetFromEl(linkOrBtn)
    if (filePath) {
      if (lineRanges) openFilePath(filePath, lineStart, lineEnd, 'task', lineRanges)
      else openFilePath(filePath, lineStart, lineEnd, 'task')
    }
    return
  }
}

</script>

<style scoped>
.task-overview {
  display: flex;
  flex-direction: column;
  background: var(--panel-page-bg);
}

/* Flows as a plain block inside the parent scroll container (TaskDetailPage.detail-scroll).
   No own scrolling — otherwise we'd get nested scroll containers. */
.overview-scroll {
  padding: var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

/* Header section */
.task-header {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding-bottom: var(--space-1);
}

.task-title-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.agent-icon {
  flex-shrink: 0;
  vertical-align: middle;
}

.task-name {
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
  margin: 0;
  flex: 1;
  word-break: break-word;
}

.status-badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-4);
  border-radius: var(--radius-lg);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  text-transform: uppercase;
  letter-spacing: 0.02em;
}

.status-badge.active {
  background: rgba(34, 197, 94, 0.12);
  color: #16a34a;
}

.status-badge.paused {
  background: rgba(234, 179, 8, 0.12);
  color: #ca8a04;
}

.status-badge.completed {
  background: rgba(156, 163, 175, 0.15);
  color: #6b7280;
}

.status-dot {
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
}

.status-dot.active { background: #16a34a; }
.status-dot.paused { background: #ca8a04; }
.status-dot.completed { background: #6b7280; }
.status-dot.running {
  background: #16a34a;
  animation: task-running-pulse 0.8s ease-in-out infinite;
}

@keyframes task-running-pulse {
  0%, 100% { opacity: 1; box-shadow: 0 0 0 0 rgba(34, 197, 94, 0.5); }
  50% { opacity: var(--opacity-soft); box-shadow: 0 0 8px 3px rgba(34, 197, 94, 0.3); }
}

.task-meta-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #666);
}

.task-id-value {
  font-family: var(--font-mono);
  cursor: pointer;
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  background: var(--bg-tertiary, #f1f3f5);
  transition: background var(--duration-slow);
}

@media (hover: hover) {
  .task-id-value:hover {
    background: var(--border-color, #e5e5e5);
  }
}

.task-id-value:active {
  background: var(--bg-tertiary, rgba(0, 0, 0, 0.06));
}

/* Where an in-chat task runs. Truncates instead of widening the header: a
   conversation title can be arbitrarily long. */
.target-session-name {
  max-width: 40%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Card chrome (.overview-card / .card-title / .card-toggle-btn / .card-chevron)
   is global — see assets/task-overview-card.css. */

.overview-divider {
  height: 1px;
  background: var(--border-color, #e5e5e5);
  margin: var(--space-1) 0;
}

.overview-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
}

.overview-row.highlight {
  background: rgba(0, 102, 204, 0.05);
  padding: var(--space-3);
  border-radius: var(--radius-sm);
  margin: calc(-2 * var(--dp)) calc(-6 * var(--dp));
}

.overview-row.highlight .overview-value {
  color: var(--accent-color, #0066cc);
  font-weight: var(--font-weight-medium);
}

.overview-label {
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #666);
  flex-shrink: 0;
}

.overview-value {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  text-align: right;
  word-break: break-word;
}

.overview-value.font-mono {
  font-family: var(--font-mono);
  background: var(--bg-primary, #fff);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-color, #e5e5e5);
  font-size: var(--font-size-sm);
}

.overview-subtext {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
}

/* Prompt card */
/* Use global .markdown-body styles */
.prompt-body.markdown-body {
  overflow-y: visible;
  max-width: 100%;
  padding: var(--space-3) 0 0;
  margin: 0;
  background: transparent;
  font-size: var(--font-size-sm);
}

</style>
