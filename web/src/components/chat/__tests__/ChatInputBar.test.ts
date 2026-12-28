import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// Full-suite scheduling: this file contains voice-input / compact-popup / slash
// tests that depend on timers, async watchers, and DOM popup open/close cycles.
// In isolation each case finishes in <1s, but under the coverage-gate's
// full-suite run the worker pool is busy and a few cases occasionally hit the
// default 5s testTimeout, causing flaky `Test timed out in 5000ms` failures
// that drag down src/components coverage. Bump this file's timeout only.
vi.setConfig({ testTimeout: 30_000 })
import { nextTick, ref, defineComponent, h } from 'vue'
import { createI18n } from 'vue-i18n'
import ChatInputBar from '../ChatInputBar.vue'
import ChatStopMenu from '../ChatStopMenu.vue'
import ScheduleSendPopover from '../ScheduleSendPopover.vue'
import { apiGet, apiPost } from '@/utils/api'
import { _setPlatformForTest, _resetPlatformForTest } from '@/composables/usePlatformDetect'
import { localConfig } from '@/composables/useSettingsConfig'
import enLocale from '@/i18n/locales/en'
import zhLocale from '@/i18n/locales/zh'
import { _resetChatDraftsForTesting } from '@/utils/chatDraftStore.ts'
import { _setWideScreenForTest } from '@/composables/useWideScreenLayout'
import { syncFeatureConfig } from '@/composables/useFeatureFlags'
import { injectChatInput, _resetChatInputInjectionForTesting } from '@/utils/chatInputInjection'

// `isAndroidUA` is a module-level constant read from navigator.userAgent, so
// the real `_setPlatformForTest` hook cannot drive it. Override only that export
// (via a getter) and keep the rest of the module real, so the existing
// _setPlatformForTest-based cases keep working.
const platform = vi.hoisted(() => ({ isAndroid: false }))
vi.mock('@/composables/usePlatformDetect', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/composables/usePlatformDetect')>()),
  get isAndroidUA() { return platform.isAndroid },
}))

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn().mockResolvedValue(undefined),
  apiPost: vi.fn().mockResolvedValue({}),
  apiPatch: vi.fn().mockResolvedValue({}),
  apiDelete: vi.fn().mockResolvedValue({}),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      chat: {
        schedule: {
          buttonHint: 'Pick a time',
          title: 'Schedule send',
          presetHour: 'In 1 hour',
          presetNoon: 'Today 12:30',
          presetMorning: 'Tomorrow 9:00',
          confirm: 'Schedule',
          invalid: 'Invalid time',
          inPast: 'Must be later than now',
          tooFar: 'At most one month ahead',
        },
        actions: {
          session: 'Sessions',
          userMsgIndex: 'Index',
          archiveCurrentSession: 'Archive',
          noSessionToArchive: 'No session',
          autoSpeech: 'Read aloud',
          reloadSession: 'Reopen session',
          actionRefresh: 'Reload session',
          attachment: 'Attach',
        },
        create: { selectAgentOrLongPress: 'New' },
        input: {
          placeholder: 'Type a message...',
          placeholderCommand: 'Command',
          placeholderSkill: 'Skill',
          placeholderFileRef: 'File ref',
          placeholderQuickSend: 'Quick send',
          placeholderSwipeHistory: 'Swipe history',
          placeholderArrowHistory: 'Arrow history',
          placeholderQueue: 'Queue',
          clearInput: 'Clear',
          quickMenu: 'Quick',
          enqueue: 'Queue',
          send: 'Send',
          confirmStop: 'Confirm stop',
          stopGenerating: 'Stop',
          stopMenuOpen: 'Choose who to stop',
          stopThisMember: 'Stop {name}',
          confirmStopMember: 'Tap again to stop {name}',
          stopMenuTitle: 'Speaking now ({count})',
          stopMenuHint: 'Tap to stop',
          stopMember: 'Stop',
          stopMemberSpeaking: 'Speaking',
          stopMemberSpokenFor: '{seconds}s in',
          stopAll: 'Stop all',
          stopAllHint: 'Tap again to confirm',
          stopAllConfirm: 'Tap again to stop all',
          stoppedMemberToast: 'Stopped {name}',
          stopMemberFailed: 'Could not stop that member',
          stopUnknownMember: 'Member',
        },
        attach: {
          dropToUpload: 'Drop to upload',
          openFile: 'Open',
          uploadFile: 'Upload',
          currentFile: 'Current file',
          currentDir: 'Current dir',
          uploading: 'Uploading...',
          currentTab: 'Tab',
        },
        quickSend: {
          title: 'Quick send',
          edit: 'Edit',
        },
        archive: { confirm: 'Archive current session? You can restore archived sessions via session search.' },
        clawbenchCommand: { chatsearchDesc: 'Search', kbsearchDesc: 'Knowledge', taskDesc: 'Task', usageDesc: 'Usage', btwDesc: 'Side question' },
        btw: {
          title: 'By the way',
          answering: 'Answering…',
          failed: 'Failed',
          quickEntry: 'Ask by the way',
          quickEntryNoSession: 'Start a conversation first',
          quickEntryPrompt: 'What do you want to ask on the side?',
          quickEntryPlaceholder: 'For example: what does that mean?',
          quickEntryConfirm: 'Ask',
          quickEntryHint: 'You can also type /btw in the composer — same result.',
        },
        slashCommand: { title: 'Slash' },
        completion: {
          source: {
            recentOpen: 'Recent',
            currentDir: 'Current dir',
            recentRef: 'Referenced',
            recentUpload: 'Uploaded',
            recentShare: 'Shared',
            global: 'Global',
            clawbench: 'Built-in',
            agent: 'Agent',
          },
        },
        acpSession: { title: 'ACP Sessions' },
        sessionInfo: {
          contextUsage: 'Context',
          used: 'Used',
          size: 'Size',
          remaining: 'Remaining',
          inputTokens: 'Input',
          outputTokens: 'Output',
          tokenRate: 'Output speed',
          tokenRateHint: 'Latest reply generated for {seconds}s',
          tokenRateHintNoDuration: 'Latest reply speed',
          contextCost: 'Cost',
          compact: 'Compact context',
        },
        autoApprove: {
          enabled: 'Auto-approve enabled',
          disabled: 'Auto-approve disabled',
        },
        cruise: {
          label: 'Auto-cruise',
          active: 'Cruising',
          interactive: 'Interactive',
          hint: 'Cruise hint',
          enabled: 'Auto-cruise enabled',
          disabled: 'Auto-cruise disabled',
        },
      },
      common: { copy: 'Copy', remove: 'Remove', cancel: 'Cancel' },
      session: {
        confirmDestroyCurrent: 'Remove the current session?',
        confirmDestroyCurrentRunning: 'The current session is running. Remove it?',
      },
      group: {
        cruiseLabel: 'Auto-cruise',
        cruiseHintHost: 'When on, the discussion ends only once the host confirms the task is complete.',
        cruiseHintFree: 'When on, the discussion ends only once at least half the members confirm the task is complete.',
        parallelLabel: 'Run concurrently',
        parallelHint: "When on, the members you {'@'} speak at the same time.",
        parallelEnabled: 'Concurrent execution enabled',
        parallelDisabled: 'Concurrent execution disabled',
      },
      tool: {
        askUser: { recommendationFill: 'Fill' },
      },
      // Read by the free-dialog usage label (`time.*` is the shared duration
      // vocabulary, see utils/format.ts).
      time: { durationMs: '{n} ms', durationSec: '{n} s', durationMin: '{n} min', durationHour: '{n} h', durationDay: '{n} d' },
    },
  },
})

// Mock all composables
vi.mock('@/composables/useAppMode.ts', () => ({
  useAppMode: () => ({ isAppMode: { value: false }, isDesktopApp: { value: false } }),
}))

vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

const mockAttachedFilesValue = { value: [] }
const mockAddAttachedFile = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useChatContext.ts', () => ({
  useChatContext: () => ({
    attachedFiles: mockAttachedFilesValue,
    addAttachedFile: mockAddAttachedFile,
    removeAttachedFile: vi.fn(),
    hasAttachedFile: () => false,
  }),
}))

vi.mock('@/composables/useChatStream.ts', () => ({
  useChatStream: () => ({
    loading: { value: false },
    cancelling: { value: false },
    stopPrimed: { value: false },
  }),
}))

vi.mock('@/composables/useQuoteQuestion.ts', () => ({
  useQuoteQuestion: () => ({
    quoteData: { value: null },
  }),
}))

const mockUploadAndAttach = vi.fn()
// Shared mutable pendingFiles so tests can drive the tags-row gate (a completed
// upload is mirrored here while its visible card lives in attachedFiles).
const mockPendingFilesValue = ref<any[]>([])
vi.mock('@/composables/useFileUpload.ts', () => ({
  useFileUpload: () => ({
    pendingFiles: mockPendingFilesValue,
    attachedFiles: { value: [] },
    uploadingFiles: { value: [] },
    isDragOver: { value: false },
    uploadAndAttach: (...args: unknown[]) => {
      mockUploadAndAttach(...args)
      return Promise.resolve()
    },
    removeFile: vi.fn(),
    onDragEnter: vi.fn(),
    onDragOver: vi.fn(),
    onDragLeave: vi.fn(),
    onDrop: vi.fn(),
    onFileSelect: vi.fn(),
    handleFileDrop: vi.fn(),
    triggerUpload: vi.fn(),
    removePendingFile: vi.fn(),
  }),
}))

vi.mock('@/composables/useAutoSpeech.ts', () => ({
  useAutoSpeech: () => ({
    autoSpeechEnabled: { value: false },
  }),
}))

// Mock useQuickSend - must return items as a ref since component destructures it
const mockQuickSendItems = ref([])
const mockFetchItems = vi.fn()
vi.mock('@/composables/useQuickSend.ts', () => ({
  useQuickSend: () => ({
    items: mockQuickSendItems,
    loaded: { value: true },
    showEditDialog: { value: false },
    fetchItems: mockFetchItems,
    addItem: vi.fn(),
    updateItem: vi.fn(),
    deleteItem: vi.fn(),
    reorderItems: vi.fn(),
  }),
}))

vi.mock('@/composables/useLocale.ts', () => ({
  gt: (key: string) => key,
}))

const mockDrawerOpen = vi.fn()
const mockDrawerClose = vi.fn()
const mockDrawerToggle = vi.fn()
// Records every useTabDrawer(tabId, opts) call so tests can assert a popup was
// registered as tab-scoped (and with which options).
const mockUseTabDrawerCalls: any[][] = []
// Distinct refs so a test can prove which one a popup's `:show` is bound to.
// `effectiveOpen` is the tab-gated value (false while the owning tab is
// inactive); `isOpen` is the raw drawer state, which stays true across a tab
// switch. Binding to the wrong one silently reintroduces the "popup stays open
// over the new tab" bug, so the distinction must be observable here.
const mockEffectiveOpen = ref(false)
const mockIsOpen = ref(false)
vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: (...args: any[]) => {
    mockUseTabDrawerCalls.push(args)
    return {
      effectiveOpen: mockEffectiveOpen,
      isOpen: mockIsOpen,
      open: mockDrawerOpen,
      close: mockDrawerClose,
      toggle: mockDrawerToggle,
    }
  },
  onTabSwitch: vi.fn(),
  resetTabDrawerState: vi.fn(),
}))

vi.mock('@/stores/app.ts', async () => {
  const { reactive } = await import('vue')
  return {
    store: {
      state: reactive({
        currentFile: null,
        currentDir: '',
        dirEntries: [],
        projectRoot: '/project',
        chatUnreadCount: 0,
      }),
    },
  }
})

vi.mock('@/utils/path.ts', () => ({
  baseName: (p: string) => p.split('/').pop() || '',
  dirName: (p: string) => p.split('/').slice(0, -1).join('/'),
  joinPath: (dir: string, name: string) => (dir ? dir.replace(/\/+$/, '') + '/' + name : name),
  normalizeSlashes: (p: string) => p.replace(/\\/g, '/'),
  toProjectRelative: (p: string, root: string) => {
    if (!root) return p
    const norm = p.replace(/\\/g, '/').replace(/\/+$/, '')
    const normRoot = root.replace(/\\/g, '/').replace(/\/+$/, '')
    if (norm === normRoot) return ''
    return norm.startsWith(normRoot + '/') ? norm.slice(normRoot.length + 1) : norm
  },
}))

// @ file reference sources — empty by default; individual tests override.
const mockRecentFileEntries = ref([])
const mockRecentShares = ref([])
const mockRecentUploads = ref([])
const mockFetchRecentShares = vi.fn().mockResolvedValue(undefined)
const mockFetchRecentUploads = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useRecentFiles.ts', () => ({
  useRecentFiles: () => ({ entries: mockRecentFileEntries }),
}))
vi.mock('@/composables/useShareIn.ts', () => ({
  useShareIn: () => ({ recentShares: mockRecentShares, fetchRecentShares: mockFetchRecentShares }),
}))
vi.mock('@/composables/useUploadRecent.ts', () => ({
  useUploadRecent: () => ({ recentUploads: mockRecentUploads, fetchRecentUploads: mockFetchRecentUploads }),
}))

vi.mock('@/utils/fileAttachmentUtils.ts', async (importOriginal) => ({
  // Spread the real module first: a hand-written whitelist silently breaks
  // every test in this file the moment a component imports one more helper
  // (QuoteCard added isQuoteEntry). Only the two predicates whose real
  // behaviour would touch the DOM/filesystem are overridden.
  ...(await importOriginal<typeof import('@/utils/fileAttachmentUtils.ts')>()),
  isImageFile: () => false,
  isUploadPath: () => false,
}))

vi.mock('@/utils/fileManager.ts', () => ({
  isThumbableExt: () => false,
}))

vi.mock('@/utils/chatInputUtils.ts', () => ({
  computeRecentReferencedFiles: () => [],
  isImeCompositionEvent: (e: any) => !!(e && e.isComposing) || (e && e.keyCode === 229),
}))

// Visual-row measurement needs real layout, which jsdom has none of, so the
// default fake reports "unmeasurable" and the component falls back to counting
// newlines exactly as before. Cases that exercise the soft-wrap guard override
// the return value to model a wrapped draft.
const mockCaretVisualRows = vi.hoisted(() => vi.fn((): { caretRow: number; totalRows: number } | null => null))
vi.mock('@/utils/textareaVisualRows.ts', () => ({
  measureCaretVisualRows: mockCaretVisualRows,
}))

// Toast feedback is asserted for the group switches (cruise / concurrency):
// both are optimistic — the chip emits and App PATCHes — so the only thing the
// component itself can prove is that it told the user what it just requested.
const mockToastShow = vi.hoisted(() => vi.fn())

vi.mock('@/utils/fileIcon.ts', () => ({
  getFileIcon: () => 'FileText',
  getFileIconColor: () => '#999',
  buildPathThumbUrl: () => '/thumb',
}))

// Mock useDialog with controllable confirm/prompt
const mockDialogConfirm = vi.fn().mockResolvedValue(false)
const mockDialogPrompt = vi.fn().mockResolvedValue(null)
vi.mock('@/composables/useDialog.ts', () => ({
  useDialog: () => ({ confirm: mockDialogConfirm, prompt: mockDialogPrompt }),
}))

// Mock useChatKeyboard
const mockKeyboardActivate = vi.fn()
const mockKeyboardDeactivate = vi.fn()
vi.mock('@/composables/useChatKeyboard', () => ({
  useChatKeyboard: () => ({
    activate: mockKeyboardActivate,
    debounceDeactivate: mockKeyboardDeactivate,
  }),
}))

// Mock useSessionIdentity
const mockAvailableCommands = ref([])
const mockAvailableModes = ref([])
const mockAutoApprove = ref(false)
const mockToggleAutoApprove = vi.fn()
const mockCruise = ref(false)
const mockToggleCruise = vi.fn()
const mockContextUsed = ref(0)
const mockContextSize = ref(0)
const mockContextInputTokens = ref(0)
const mockContextOutputTokens = ref(0)
const mockContextTotalTokens = ref(0)
const mockContextCachedReadTokens = ref(0)
const mockContextCachedWriteTokens = ref(0)
const mockContextThoughtTokens = ref(0)
const mockContextCost = ref(0)
const mockContextCurrency = ref('USD')
const mockContextCacheCreationTokens = ref(0)
const mockContextCacheHitTokens = ref(0)
const mockContextCacheMissTokens = ref(0)
const mockContextCredit = ref(0)
const mockContextUsageByCategory = ref<Record<string, number> | undefined>(undefined)
const mockAvailableThinkingEfforts = ref<Array<{ id: string; name: string; level?: string }>>([])
const mockCurrentThinkingEffort = ref('')
vi.mock('@/composables/useSessionIdentity', () => ({
  useSessionIdentity: () => ({
    availableCommands: mockAvailableCommands,
    availableModes: mockAvailableModes,
    availableThinkingEfforts: mockAvailableThinkingEfforts,
    currentThinkingEffort: mockCurrentThinkingEffort,
    autoApprove: mockAutoApprove,
    toggleAutoApprove: mockToggleAutoApprove,
    cruise: mockCruise,
    toggleCruise: mockToggleCruise,
    contextUsed: mockContextUsed,
    contextSize: mockContextSize,
    contextInputTokens: mockContextInputTokens,
    contextOutputTokens: mockContextOutputTokens,
    contextTotalTokens: mockContextTotalTokens,
    contextCachedReadTokens: mockContextCachedReadTokens,
    contextCachedWriteTokens: mockContextCachedWriteTokens,
    contextThoughtTokens: mockContextThoughtTokens,
    contextCost: mockContextCost,
    contextCurrency: mockContextCurrency,
    contextCacheCreationTokens: mockContextCacheCreationTokens,
    contextCacheHitTokens: mockContextCacheHitTokens,
    contextCacheMissTokens: mockContextCacheMissTokens,
    contextCredit: mockContextCredit,
    contextUsageByCategory: mockContextUsageByCategory,
  }),
}))

// Mock useAgents — return enough functions to avoid TypeError
const mockSupportsACP = vi.fn().mockReturnValue(false)
const mockIsBuiltin = vi.fn().mockReturnValue(false)
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    agents: { value: [] },
    defaultAgentId: { value: '' },
    getAgent: () => null,
    getAgentBackend: () => '',
    getAgentName: () => '',
    getAgentAvatar: () => '',
    isDefaultAgent: () => false,
    getDefaultModelId: () => '',
    getAgentModels: () => [],
    isMultiModel: () => false,
    getAgentModel: () => null,
    getAgentDefaultModelName: () => '',
    agentHeaderTitle: () => '',
    syncModelFromAgent: vi.fn(),
    getEffectiveThinkingEffort: () => '',
    getEffectiveModeId: () => '',
    updateAgentField: vi.fn(),
    setDefaultAgent: vi.fn(),
    canRefreshModels: () => false,
    hasPreferredMode: () => false,
    supportsACP: mockSupportsACP,
    isBuiltinAgent: () => mockIsBuiltin(),
    invalidateACPStateCache: vi.fn(),
    updateACPModelList: vi.fn(),
    restoreOriginalModels: vi.fn(),
    populateACPStateFromCache: vi.fn().mockResolvedValue(undefined),
    duplicateAgent: vi.fn(),
    loadAgents: vi.fn().mockResolvedValue(undefined),
  }),
}))

vi.mock('@/utils/appLog.ts', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// Controllable skill source for the "#" menu. `importOriginal` keeps the real
// module's exports (useSkillsState, loadSkills, …) so a future import from the
// component does not become undefined here.
const mockSkillRows = ref<Array<Record<string, unknown>>>([])
const mockEnsureSkillsLoaded = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useSkillsState', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/composables/useSkillsState')>()),
  skillMenuRows: () => mockSkillRows.value,
  ensureSkillsLoaded: (...a: unknown[]) => mockEnsureSkillsLoaded(...a),
}))

// Mock useVoiceInput — the real surface, with the pieces this component
// actually touches kept controllable.
//
// The composer no longer owns the shortcut or the transcript: dictation writes
// into whatever field holds the caret (see utils/voiceTarget) and the global
// overlay renders the status. All this component does is offer its textarea as
// a target and show a local "recording" indicator when that textarea IS the
// target.
const mockVoiceStartAt = vi.fn()
const mockVoiceStop = vi.fn()
const mockVoiceState = ref('idle')
const mockVoiceTargetEl = ref<HTMLElement | null>(null)
const mockVoiceCancel = vi.fn()
const mockVoiceConsumeTarget = vi.fn()
vi.mock('@/composables/useVoiceInput', () => ({
  useVoiceInput: () => ({
    state: mockVoiceState,
    inputText: ref(''),
    error: ref(''),
    isRecording: ref(false),
    mode: ref('idle'),
    targetEl: mockVoiceTargetEl,
    draftPending: ref(false),
    toggle: vi.fn(),
    toggleAt: vi.fn(),
    start: vi.fn(),
    startAt: mockVoiceStartAt,
    startGlobal: vi.fn(),
    stop: mockVoiceStop,
    cancel: mockVoiceCancel,
    consumeTarget: mockVoiceConsumeTarget,
    reset: vi.fn(),
    appendText: vi.fn(),
    discardDraft: vi.fn(),
    setState: vi.fn(),
    setInputText: vi.fn(),
    shortcutKey: vi.fn(() => 'F9'),
  }),
}))

// ── Timer leak prevention ───────────────────────────────────
const pendingTimers: ReturnType<typeof setTimeout>[] = []
const _origSetTimeout = setTimeout
globalThis.setTimeout = ((fn: TimerHandler, ms?: number, ...args: any[]) => {
  const id = _origSetTimeout(fn, ms, ...args)
  pendingTimers.push(id)
  return id
}) as typeof setTimeout

const pendingIntervals: ReturnType<typeof setInterval>[] = []
const _origSetInterval = setInterval
globalThis.setInterval = ((fn: TimerHandler, ms?: number, ...args: any[]) => {
  const id = _origSetInterval(fn, ms, ...args)
  pendingIntervals.push(id)
  return id
}) as typeof setInterval

afterEach(() => {
  for (const id of pendingTimers) { clearTimeout(id) }
  pendingTimers.length = 0
  for (const id of pendingIntervals) { clearInterval(id) }
  pendingIntervals.length = 0
  mockPendingFilesValue.value = []
  // Module-level: without clearing, `find()`-style assertions below match a
  // registration left by an earlier mount and pass regardless of this test.
  mockUseTabDrawerCalls.length = 0
  // Same reason: these drive the `:show` binding, so a value left true by one
  // case would make the next case's popup render open.
  mockEffectiveOpen.value = false
  mockIsOpen.value = false
  // The text draft store is module-level (survives component remounts on
  // purpose), so drafts must be cleared between tests or they leak across cases.
  _resetChatDraftsForTesting()
  // Reset to the "unmeasurable" default: a `mockReturnValue` set by one case
  // would otherwise decide the caret row for every case after it.
  mockCaretVisualRows.mockReturnValue(null)
})

const stubs = {
  // `show` is declared so tests can assert which ref a popup's visibility is
  // bound to (an undeclared prop would fall through to $attrs instead).
  PopupMenu: { name: 'PopupMenu', props: ['show', 'maxWidth'], template: '<div><slot /></div>' },
  SessionDrawer: true,
  AttachmentPicker: true,
  QuickSendDrawer: true,
  List: true,
  Plus: true,
  Archive: true,
  Trash2: true,
  Search: true,
  Volume2: true,
  MessagesSquare: true,
  RotateCcw: true,
  Paperclip: true,
  XCircle: true,
  Send: true,
  Zap: true,
  Inbox: true,
  Square: true,
  Loader2: true,
  FileText: true,
  Folder: true,
  Upload: true,
  MessageSquare: true,
  Cpu: true,
  ShieldAlert: true,
  Activity: true,
  Minimize2: true,
  Mic: true,
  MessageCircleMore: true,
  AudioLines: true,
}

describe('ChatInputBar', () => {
  function mountBar(props = {}, { attachTo }: { attachTo?: Element } = {}) {
    return mount(ChatInputBar, {
      // jsdom only moves document.activeElement for an element that is actually
      // in the document, so focus assertions need attachTo.
      ...(attachTo ? { attachTo } : {}),
      props: {
        inputDisabled: false,
        currentSessionId: '',
        currentAgentId: '',
        attachedFiles: [],
        pendingFiles: [],
        ...props,
      },
      global: {
        plugins: [i18n],
        stubs,
        directives: {
          'long-press': {
            mounted: () => {},
            unmounted: () => {},
          },
        },
      },
    })
  }

  /**
   * The rendered "#" skill menu's visibility, read from the CompletionMenu's
   * `show` binding (the PopupMenu stub declares `show` so this is observable).
   * The skill menu is the one whose items are all "#"-prefixed.
   */
  function skillMenuVisible(wrapper: ReturnType<typeof mountBar>): boolean {
    const menu = wrapper
      .findAllComponents({ name: 'CompletionMenu' })
      .find((c) => (c.props('items') as Array<{ key: string }>).some((i) => i.key.startsWith('#')))
    return menu ? menu.props('show') === true : false
  }

  // 注入通道是模块级单值：同一时刻只能有一个 ChatInputBar 在监听（真实界面也
  // 只有一个）。所以这条必须排在最前——排在别的用例后面时，先前没卸载的实例
  // 会先消费掉待注入值，测到的就是"另一个输入框收到了"。
  it('drains injected text and attachments into the pending-send area', async () => {
    const wrapper = mountBar()
    mockAddAttachedFile.mockClear()
    injectChatInput('look at this', ['.clawbench/uploads/a.png', '.clawbench/uploads/b.png'])
    await nextTick()

    expect(mockAddAttachedFile).toHaveBeenCalledTimes(2)
    expect(mockAddAttachedFile).toHaveBeenNthCalledWith(1, '.clawbench/uploads/a.png', false)
    expect(mockAddAttachedFile).toHaveBeenNthCalledWith(2, '.clawbench/uploads/b.png', false)
    expect(wrapper.vm.inputText).toContain('look at this')
    wrapper.unmount()
    _resetChatInputInjectionForTesting()
  })

  it('renders the input wrapper', () => {
    const wrapper = mountBar()
    expect(wrapper.find('.chat-input-wrapper').exists()).toBe(true)
  })

  it('renders the textarea', () => {
    const wrapper = mountBar()
    expect(wrapper.find('.chat-textarea').exists()).toBe(true)
  })

  it('hides the whole composer action area on a workflow run OVERVIEW (no node view) — input box only', () => {
    // 整条运行全景：没有可对话的会话，只保留输入框。上面那一整条动作区与底部
    // 模型模式信息条都不出现——运行本身有顶部状态条和自己的会话列表入口。
    const run = mountBar({
      currentSessionId: 'wfr-1',
      currentAgentId: 'claude',
      isWorkflowSession: true,
    })
    for (const sel of [
      '.chat-composer-actions',
      '.chat-top-actions',
      '.chat-primary-actions',
      '[data-action="session"]',
      '[data-action="create-session"]',
      '[data-action="session-search"]',
      '[data-action="jump-to-message"]',
      '.chat-action-btn-archive',
      '[data-action="btw"]',
      '[data-action="free-dialog"]',
      '[data-action="share-session"]',
      '.acp-sync-btn',
      '.chat-action-btn.is-danger',
      '.chat-session-info',
      '.chat-attach-btn',
      '.chat-schedule-btn',
    ]) {
      expect(run.find(sel).exists(), `${sel} must be hidden on a run overview`).toBe(false)
    }
    // 输入框本身留着，发送按钮也在。
    expect(run.find('.chat-textarea').exists()).toBe(true)
    expect(run.find('.chat-send-btn').exists()).toBe(true)

    // 对照：普通会话里整条动作区都在。
    const chat = mountBar({ currentSessionId: 's1', currentAgentId: 'claude' })
    expect(chat.find('.chat-composer-actions').exists()).toBe(true)
    expect(chat.find('[data-action="session"]').exists()).toBe(true)
    expect(chat.find('.chat-action-btn-archive').exists()).toBe(true)
    expect(chat.find('.chat-action-btn.is-danger').exists()).toBe(true)
    expect(chat.find('.chat-attach-btn').exists()).toBe(true)
  })

  it('treats a workflow NODE view as an ordinary chat — chrome restored, only the destructive/cruise bits stay hidden', () => {
    // 节点视图 = 那条节点会话（一条普通单聊）：工具栏 / 模型模式强度用量 /
    // 附件 / 定时 / btw / 分享 / ACP 同步都回来；继续隐藏的只有归档、彻底删除
    // （会结束运行）与巡航开关（节点轮用工作流自己的交互式/无人值守）。
    mockSupportsACP.mockReturnValue(true)
    let node: ReturnType<typeof mountBar>
    try {
      node = mountBar({
        currentSessionId: 'wfr-1',
        targetSessionId: 'node-sess-1',
        targetAgentId: 'claude',
        targetModelName: 'Claude Sonnet',
        targetModeName: '默认',
        isWorkflowSession: true,
      })
    } finally {
      mockSupportsACP.mockReturnValue(false)
    }
    for (const sel of [
      '.chat-composer-actions',
      '[data-action="session"]',
      '[data-action="create-session"]',
      '[data-action="btw"]',
      '[data-action="share-session"]',
      '.acp-sync-btn',
      '.chat-session-info',
      '.chat-attach-btn',
      '.chat-schedule-btn',
    ]) {
      expect(node.find(sel).exists(), `${sel} must be shown in a node view`).toBe(true)
    }
    for (const sel of ['.chat-action-btn-archive', '.chat-action-btn.is-danger', '.session-info-cruise']) {
      expect(node.find(sel).exists(), `${sel} must stay hidden in a node view`).toBe(false)
    }
    expect(node.text()).toContain('Claude Sonnet')
  })

  it('does not fall back to the run session state in a node view (effort / usage)', () => {
    // 节点会话没有思考强度 / 用量时，不能回落到运行会话的值。
    const node = mountBar({
      currentSessionId: 'wfr-1',
      targetSessionId: 'node-sess-1',
      targetAgentId: 'claude',
      targetEffortId: '',
      targetUsage: null,
      isWorkflowSession: true,
    })
    expect(node.find('.session-info-effort').exists()).toBe(false)
    expect(node.find('.session-info-usage').exists()).toBe(false)
    node.unmount()
  })

  it('shows the stop button in a node view when the node session is running', () => {
    const node = mountBar({
      currentSessionId: 'wfr-1',
      targetSessionId: 'node-sess-1',
      targetSessionRunning: true,
      loading: true,
      isWorkflowSession: true,
    })
    expect(node.find('.chat-stop-btn').exists()).toBe(true)
    node.unmount()
  })

  it('drops the share-session button when 分享 is off', () => {
    const on = mountBar({ currentSessionId: 's1' })
    expect(on.find('[data-action="share-session"]').exists()).toBe(true)

    syncFeatureConfig({ share: { enabled: false } })
    try {
      const off = mountBar({ currentSessionId: 's1' })
      expect(off.find('[data-action="share-session"]').exists()).toBe(false)
      // The neighbouring session actions stay — the switch gates sharing only.
      expect(off.find('.chat-action-btn-archive').exists()).toBe(true)
    } finally {
      syncFeatureConfig({})
    }
  })

  it('keeps the share button when only file/meeting links are disallowed', () => {
    syncFeatureConfig({ share: { enabled: true, allow_files: false, allow_meetings: false } })
    try {
      const wrapper = mountBar({ currentSessionId: 's1' })
      expect(wrapper.find('[data-action="share-session"]').exists()).toBe(true)
    } finally {
      syncFeatureConfig({})
    }
  })

  it('drops the share-session button when CONVERSATION links are disallowed', () => {
    syncFeatureConfig({ share: { enabled: true, allow_sessions: false } })
    try {
      const wrapper = mountBar({ currentSessionId: 's1' })
      expect(wrapper.find('[data-action="share-session"]').exists()).toBe(false)
    } finally {
      syncFeatureConfig({})
    }
  })

  it('renders the attach button', () => {
    const wrapper = mountBar()
    expect(wrapper.find('.chat-attach-btn').exists()).toBe(true)
  })

  describe('delegate member composer', () => {
    it('keeps only the native input row even when extra strips have content', async () => {
      const wrapper = mountBar({
        isDelegateMember: true,
        currentSessionId: 's1',
        messages: ASSISTANT_LAST_MSG,
        freeDialogPhase: 'listening',
      })
      dispatchRecommendation('next step')
      await nextTick()
      expect(wrapper.find('.chat-composer-actions, .chat-top-actions, .chat-action-btn').exists()).toBe(false)
      expect(wrapper.find('.free-dialog-slot, .recommendation-slot, .chat-session-info').exists()).toBe(false)
      expect(wrapper.find('.chat-schedule-btn, .usage-popup').exists()).toBe(false)
      expect(wrapper.findComponent(ScheduleSendPopover).exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'SessionDrawer' }).exists()).toBe(false)
      const row = wrapper.get('.chat-input-row')
      expect(row.find('.chat-attach-btn').exists()).toBe(true)
      expect(row.find('.chat-stop-btn').exists()).toBe(false)
      await row.get('.chat-textarea').setValue('hello')
      await row.get('.chat-send-btn').trigger('click')
      expect(wrapper.emitted('send')).toEqual([['hello']])
      wrapper.unmount()
    })

    it('keeps queue and two-click stop available while busy', async () => {
      const wrapper = mountBar({ isDelegateMember: true, currentSessionId: 'member', loading: true })
      await wrapper.get('.chat-textarea').setValue('next')
      await wrapper.get('.chat-send-btn.queued').trigger('click')
      expect(wrapper.emitted('send')).toEqual([['next']])
      await wrapper.get('.chat-stop-btn').trigger('click')
      expect(wrapper.emitted('cancel')).toBeUndefined()
      await wrapper.get('.chat-stop-btn.primed').trigger('click')
      expect(wrapper.emitted('cancel')).toHaveLength(1)
      wrapper.unmount()
    })

    it('restores ordinary controls without reopening a previous schedule picker', async () => {
      const wrapper = mountBar({ currentSessionId: 'normal' })
      await wrapper.get('.chat-textarea').setValue('later')
      await wrapper.get('.chat-schedule-btn').trigger('click')
      expect(wrapper.getComponent(ScheduleSendPopover).props('show')).toBe(true)
      await wrapper.setProps({ currentSessionId: 'member', isDelegateMember: true })
      expect(wrapper.findComponent(ScheduleSendPopover).exists()).toBe(false)
      expect(wrapper.find('.chat-top-actions, .chat-session-info, .chat-schedule-btn').exists()).toBe(false)
      await wrapper.setProps({ currentSessionId: 'normal', isDelegateMember: false })
      expect(wrapper.find('.chat-top-actions').exists()).toBe(true)
      expect(wrapper.find('.chat-session-info').exists()).toBe(true)
      expect(wrapper.find('.chat-schedule-btn').exists()).toBe(true)
      expect(wrapper.getComponent(ScheduleSendPopover).props('show')).toBe(false)
      wrapper.unmount()
    })
  })

  it('drives the edge fade from a CSS mask, not an opaque gradient overlay', () => {
    // Source contract: the composer sits on a translucent island when a
    // wallpaper is active, so an overlay painted in the background colour would
    // show two differently-shaded panels. Only a mask works against every
    // background and all 36 themes.
    const fs = require('node:fs') as typeof import('node:fs')
    const path = require('node:path') as typeof import('node:path')
    const source = fs.readFileSync(path.resolve(__dirname, '..', 'ChatInputBar.vue'), 'utf8')
    // The scoped block only: the trailing non-scoped <style> is the quick-send menu.
    const scoped = source.slice(0, source.lastIndexOf('<style>'))
    const css = scoped.replace(/\/\*[\s\S]*?\*\//g, '')

    // The fade is ActionBar's now (it owns the scroller). The composer must not
    // re-declare it, or the two copies drift the way they already had.
    expect(css, 'the composer must not paint its own edge fade').not.toMatch(
      /\.chat-top-actions\.more-(left|right)/,
    )
    const bar = fs.readFileSync(
      path.resolve(__dirname, '..', '..', 'common', 'ActionBar.vue'),
      'utf8',
    )
    expect(bar, 'ActionBar must mask the trailing edge').toMatch(
      /\[data-fade-right='1'\][^{]*\{[^}]*mask-image:\s*linear-gradient/,
    )
  })

  it('renders the free-dialog button and emits its toggle', async () => {
    const wrapper = mountBar({ currentSessionId: 's1' })
    const btn = wrapper.find('[data-action="free-dialog"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(wrapper.emitted('toggle-free-dialog')).toHaveLength(1)
  })

  it('marks the free-dialog button active and phase-specific while running', () => {
    const idle = mountBar({ currentSessionId: 's1', freeDialogPhase: 'idle' })
    expect(idle.find('[data-action="free-dialog"]').classes()).not.toContain('active')
    const listening = mountBar({ currentSessionId: 's1', freeDialogPhase: 'listening' })
    const cls = listening.find('[data-action="free-dialog"]').classes()
    expect(cls).toContain('active')
    // The pulse class is what makes "listening" readable without relying on
    // colour alone (3 of the 36 themes have accent == running orange).
    expect(cls).toContain('active-flag-listening')
  })

  it('shows the live transcript while free-dialog mode is listening', () => {
    // The mode collects a transcript; without surfacing it, "did it hear me?"
    // can only be answered by waiting to see whether a message goes out.
    const wrapper = mountBar({
      currentSessionId: 's1',
      freeDialogPhase: 'listening',
      freeDialogTranscript: '帮我看下这个报错',
    })
    const strip = wrapper.find('[data-role="free-dialog-strip"]')
    expect(strip.exists()).toBe(true)
    expect(strip.text()).toContain('帮我看下这个报错')
  })

  it('keeps the newest words of the transcript in view as it grows', async () => {
    // The strip is capped at two lines, so a long sentence overflows at the
    // bottom — exactly where the words that just arrived are. Without the
    // auto-scroll the user reads the oldest part of the sentence forever.
    const wrapper = mountBar({
      currentSessionId: 's1',
      freeDialogPhase: 'listening',
      freeDialogTranscript: '帮我看',
    })
    const textEl = wrapper.find('.free-dialog-text').element as HTMLElement
    let top = 0
    // jsdom never lays anything out, so the scrollable geometry is faked the
    // same way the transcript-list tests do it.
    Object.defineProperty(textEl, 'scrollHeight', { value: 48, configurable: true })
    Object.defineProperty(textEl, 'scrollTop', {
      get: () => top,
      set: (v: number) => { top = v },
      configurable: true,
    })

    await wrapper.setProps({ freeDialogTranscript: '帮我看下这个报错，就是刚才那个' })
    await nextTick()

    expect(top).toBe(48)
  })

  it('falls back to the phase hint when nothing has been recognised yet', () => {
    const wrapper = mountBar({ currentSessionId: 's1', freeDialogPhase: 'thinking', freeDialogTranscript: '' })
    const strip = wrapper.find('[data-role="free-dialog-strip"]')
    expect(strip.exists()).toBe(true)
    // The hint is muted so it cannot be mistaken for recognised speech.
    expect(strip.find('.free-dialog-text').classes()).toContain('is-hint')
  })

  it('shows how much audio this conversation has used', () => {
    // What the recogniser was handed, next to the live transcript: the answer to
    // "how long have I been talking to it", which nothing else on screen shows.
    const wrapper = mountBar({
      currentSessionId: 's1',
      freeDialogPhase: 'listening',
      freeDialogCapturedMs: 12500,
    })
    const usage = wrapper.find('[data-role="free-dialog-usage"]')
    expect(usage.exists()).toBe(true)
    // The timer icon carries the meaning; the label is the bare duration, so a
    // sentence of explanatory text does not squeeze the transcript out.
    expect(usage.find('svg.lucide-timer').exists()).toBe(true)
    expect(usage.text()).toBe('12.5 s')
    // Before any audio arrives there is nothing to report.
    const fresh = mountBar({ currentSessionId: 's1', freeDialogPhase: 'listening', freeDialogCapturedMs: 0 })
    expect(fresh.find('[data-role="free-dialog-usage"]').exists()).toBe(false)
  })

  it('says the reply can be interrupted while it is being generated', () => {
    // Generation is interruptible too; a plain "thinking…" hint would leave
    // the user waiting for the answer to finish before speaking.
    const quiet = mountBar({ currentSessionId: 's1', freeDialogPhase: 'thinking', freeDialogCanInterrupt: false })
    const quietText = quiet.find('[data-role="free-dialog-strip"]').text()
    expect(quietText).toContain('chat.actions.freeDialogThinking')
    expect(quietText).not.toContain('Interruptible')

    const armed = mountBar({ currentSessionId: 's1', freeDialogPhase: 'thinking', freeDialogCanInterrupt: true })
    expect(armed.find('[data-role="free-dialog-strip"]').text())
      .toContain('chat.actions.freeDialogThinkingInterruptible')
  })

  it('renders no strip when the mode is off', () => {
    const wrapper = mountBar({ currentSessionId: 's1', freeDialogPhase: 'idle' })
    expect(wrapper.find('[data-role="free-dialog-strip"]').exists()).toBe(false)
  })

  it('disables the free-dialog button without a session', () => {
    const wrapper = mountBar({ currentSessionId: '' })
    expect(wrapper.find('[data-action="free-dialog"]').attributes('disabled')).toBeDefined()
  })

  describe('Android select-all delete recovery', () => {
    afterEach(() => { platform.isAndroid = false })

    /** Dispatch the signature: empty insert over a live selection. */
    function fireSignature(ta: HTMLTextAreaElement) {
      const ev = new InputEvent('beforeinput', { bubbles: true, cancelable: true, inputType: 'insertText', data: '' })
      ta.dispatchEvent(ev)
    }

    function applyEdit(ta: HTMLTextAreaElement, value: string) {
      ta.value = value
      ta.dispatchEvent(new Event('input', { bubbles: true }))
    }

    it('rebuilds the textarea so the field keeps accepting input', async () => {
      // The chat input hits the same WebView bug as the rename dialog: the IME
      // dies after an empty insert replaces a selection, so without a rebuild
      // the input is bricked until the app restarts.
      platform.isAndroid = true
      const wrapper = mountBar()
      await flushPromises()
      const before = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
      // The signature needs a non-collapsed selection, so give the field text.
      before.value = 'OLDNAME'
      before.focus()
      before.setSelectionRange(0, 7)

      fireSignature(before)
      applyEdit(before, '')
      await flushPromises()

      // A new element means a new InputConnection — the whole point, since the
      // old one is dead and cannot be revived in place.
      const after = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
      expect(after).not.toBe(before)
      // The caret is restored to where the replaced selection began.
      expect(after.selectionStart).toBe(0)
      expect(after.selectionStart).toBe(after.selectionEnd)
      wrapper.unmount()
    })

    it('does not rebuild on desktop', async () => {
      platform.isAndroid = false
      const wrapper = mountBar()
      await flushPromises()
      const before = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
      before.focus()

      fireSignature(before)
      applyEdit(before, '')
      await flushPromises()

      expect(wrapper.find('.chat-textarea').element).toBe(before)
      wrapper.unmount()
    })

    it('does not rebuild on a normal keystroke', async () => {
      platform.isAndroid = true
      const wrapper = mountBar()
      await flushPromises()
      const before = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
      before.focus()

      const ev = new InputEvent('beforeinput', { bubbles: true, cancelable: true, inputType: 'insertText', data: 'h' })
      before.dispatchEvent(ev)
      applyEdit(before, 'h')
      await flushPromises()

      expect(wrapper.find('.chat-textarea').element).toBe(before)
      wrapper.unmount()
    })
  })

  it('renders the send button', () => {
    const wrapper = mountBar()
    expect(wrapper.find('.chat-send-btn').exists()).toBe(true)
  })

  it('renders the top action bar', () => {
    const wrapper = mountBar()
    expect(wrapper.find('.chat-top-actions').exists()).toBe(true)
  })

  it('renders the session action button', () => {
    const wrapper = mountBar()
    expect(wrapper.find('.chat-action-btn').exists()).toBe(true)
  })

  it('exposes clearInput method', () => {
    const wrapper = mountBar()
    expect(typeof wrapper.vm.clearInput).toBe('function')
  })

  it('exposes inputText ref', () => {
    const wrapper = mountBar()
    expect(wrapper.vm.inputText).toBeDefined()
  })

  it('exposes injectToInput method', () => {
    const wrapper = mountBar()
    expect(typeof wrapper.vm.injectToInput).toBe('function')
  })

  it('renders multiple staged quote chips in order', async () => {
    const wrapper = mountBar({
      quotes: [
        { id: 'q1', text: 'one', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 2, note: '' },
        { id: 'q2', text: 'two', filePath: '/b.ts', language: 'ts', startLine: 8, endLine: 8, note: 'check this' },
      ],
    })
    await nextTick()

    const chips = wrapper.findAll('.attachment-quote')
    expect(chips).toHaveLength(2)
    expect(chips[0].text()).toContain('a.ts:1-2')
    expect(chips[1].text()).toContain('b.ts:8')
    expect(chips[1].attributes('title')).toBe('check this')
  })

  it('removes and navigates a specific staged quote', async () => {
    const quote = { id: 'q2', text: 'two', filePath: '/b.ts', language: 'ts', startLine: 8, endLine: 8, note: '' }
    const wrapper = mountBar({ quotes: [quote] })
    await nextTick()

    await wrapper.find('.attachment-quote').trigger('click')
    await wrapper.find('.attachment-close-btn').trigger('click')

    expect(wrapper.emitted('quote-click')![0]).toEqual([quote])
    expect(wrapper.emitted('remove-quote')![0]).toEqual(['q2'])
  })

  it('sends staged quotes without requiring input text', async () => {
    const wrapper = mountBar({
      quotes: [{ id: 'q1', text: 'one', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 1, note: '' }],
    })
    expect(wrapper.vm.hasInputContent).toBeTruthy()
    await wrapper.find('.chat-send-btn').trigger('click')
    expect(wrapper.emitted('send')![0]).toEqual([''])
  })

  it('clearInput resets inputText', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = 'hello world'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('hello world')
    wrapper.vm.clearInput()
    expect(wrapper.vm.inputText).toBe('')
  })

  it('clearInput deletes draft cache for current session', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    // Set input text then switch session to save draft
    wrapper.vm.inputText = 'draft text'
    await wrapper.vm.$nextTick()
    // clearInput should delete the draft
    wrapper.vm.clearInput()
    expect(wrapper.vm.inputText).toBe('')
  })

  it('saveDraft saves input text to draft cache', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.inputText = 'my draft'
    await wrapper.vm.$nextTick()
    // Save draft explicitly
    wrapper.vm.saveDraft()
    // Verify draft is stored
    expect(wrapper.vm.hasDraft('sess-1')).toBe(true)
    expect(wrapper.vm.getDraft('sess-1')).toBe('my draft')
    // clearInputPreserveDraft clears visible text but draft is preserved
    wrapper.vm.clearInputPreserveDraft()
    expect(wrapper.vm.inputText).toBe('')
    // Draft should still be in cache
    expect(wrapper.vm.hasDraft('sess-1')).toBe(true)
    expect(wrapper.vm.getDraft('sess-1')).toBe('my draft')
  })

  it('clearInputPreserveDraft clears text but keeps draft for session switch', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.inputText = 'typing something'
    await wrapper.vm.$nextTick()
    wrapper.vm.saveDraft()
    // clearInputPreserveDraft clears visible text but draft is in cache
    wrapper.vm.clearInputPreserveDraft()
    expect(wrapper.vm.inputText).toBe('')
    // Draft should still be in cache
    expect(wrapper.vm.hasDraft('sess-1')).toBe(true)
    expect(wrapper.vm.getDraft('sess-1')).toBe('typing something')
    // In contrast, clearInput() deletes the draft
    wrapper.vm.inputText = 'new text'
    await wrapper.vm.$nextTick()
    wrapper.vm.saveDraft()
    wrapper.vm.clearInput()
    expect(wrapper.vm.inputText).toBe('')
    expect(wrapper.vm.hasDraft('sess-1')).toBe(false)
  })

  it('restoreInput restores the cleared text after a failed send', async () => {
    // When a message send fails (network down / 5xx), the parent clears the
    // input before the request and must be able to put the text back.
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.inputText = 'hello world'
    await wrapper.vm.$nextTick()
    wrapper.vm.saveDraft()
    // Simulate a send: parent calls clearInput() (deletes draft too), then
    // the request fails and the parent calls restoreInput().
    wrapper.vm.clearInput()
    expect(wrapper.vm.inputText).toBe('')
    wrapper.vm.restoreInput('hello world')
    expect(wrapper.vm.inputText).toBe('hello world')
  })

  it('restoreInput also restores the draft cache entry', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.inputText = 'draft text'
    await wrapper.vm.$nextTick()
    wrapper.vm.clearInput()
    expect(wrapper.vm.hasDraft('sess-1')).toBe(false)
    wrapper.vm.restoreInput('draft text')
    // clearInput() deleted the draft; restoreInput must re-create it so a
    // session switch afterwards does not lose the recovered text.
    expect(wrapper.vm.getDraft('sess-1')).toBe('draft text')
  })

  it('restoreInput with empty text does not recreate a draft', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.restoreInput('')
    expect(wrapper.vm.inputText).toBe('')
    expect(wrapper.vm.hasDraft('sess-1')).toBe(false)
  })

  it('draft is preserved across session switches via watcher', async () => {
    // The real watcher on props.currentSessionId saves the old session's text
    // and restores the new session's. `setProps` DOES trigger watchers here
    // (the recommendation tests below rely on it), so drive the switch through
    // the prop instead of simulating the watcher body by hand.
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.inputText = 'hello from session 1'
    await wrapper.vm.$nextTick()

    // Switch away: the old session's draft is cached, the visible text clears.
    await wrapper.setProps({ currentSessionId: 'sess-2' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')
    expect(wrapper.vm.getDraft('sess-1')).toBe('hello from session 1')

    // Switch back: the draft is restored into the input box.
    await wrapper.setProps({ currentSessionId: 'sess-1' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('hello from session 1')
  })

  it('keeps an independent draft per session across repeated switches', async () => {
    // Two sessions must not overwrite each other's draft: typing in B and
    // switching back to A restores A's text, and B's draft survives too.
    const wrapper = mountBar({ currentSessionId: 'sess-A' })
    wrapper.vm.inputText = 'typed in A'
    await wrapper.vm.$nextTick()

    await wrapper.setProps({ currentSessionId: 'sess-B' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')
    wrapper.vm.inputText = 'typed in B'
    await wrapper.vm.$nextTick()

    await wrapper.setProps({ currentSessionId: 'sess-A' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('typed in A')
    expect(wrapper.vm.getDraft('sess-B')).toBe('typed in B')

    await wrapper.setProps({ currentSessionId: 'sess-B' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('typed in B')
  })

  it('switching to a session with no draft clears the input', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.inputText = 'draft for one'
    await wrapper.vm.$nextTick()

    // sess-2 has never been typed into — the input must be empty, not carry
    // sess-1's text over.
    await wrapper.setProps({ currentSessionId: 'sess-2' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')
  })

  it('restores the draft through the full manager switch sequence', async () => {
    // Production flow (useSessionManager.switchSession): clearInputState calls
    // saveDraft() then clearInputPreserveDraft(), the session id changes, and
    // restoreInputState runs. The draft must survive this exact ordering.
    const wrapper = mountBar({ currentSessionId: 'sess-A' })
    wrapper.vm.inputText = 'typed in A'
    await wrapper.vm.$nextTick()

    wrapper.vm.saveDraft()
    wrapper.vm.clearInputPreserveDraft()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')
    expect(wrapper.vm.getDraft('sess-A')).toBe('typed in A')

    await wrapper.setProps({ currentSessionId: 'sess-B' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')

    await wrapper.setProps({ currentSessionId: 'sess-A' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('typed in A')
  })

  it('does not resurrect a sent message as a draft after switching away and back', async () => {
    // clearInput() (called after a successful send) deletes the draft, so the
    // delivered text must not come back when the user switches sessions.
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    wrapper.vm.inputText = 'already sent'
    await wrapper.vm.$nextTick()
    wrapper.vm.saveDraft()
    wrapper.vm.clearInput()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.hasDraft('sess-1')).toBe(false)

    await wrapper.setProps({ currentSessionId: 'sess-2' })
    await wrapper.vm.$nextTick()
    await wrapper.setProps({ currentSessionId: 'sess-1' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')
  })

  it('survives an SPA project switch that resets the session and changes the key in one tick', async () => {
    // Faithful reproduction of App.vue hotSwitchProject(): resetIdentity() sets
    // currentSessionId to '' and projectKey changes in the SAME synchronous tick,
    // so Vue replaces the keyed subtree in one render. The old component is torn
    // down without its currentSessionId watcher ever observing the change — the
    // draft must be persisted at unmount time, not by the watcher.
    const sid = ref('sess-1')
    const projectKey = ref('project-A')
    const Parent = defineComponent({
      setup() {
        return () => h('div', { key: projectKey.value }, [
          h(ChatInputBar, {
            inputDisabled: false,
            currentSessionId: sid.value,
            currentAgentId: '',
            attachedFiles: [],
            pendingFiles: [],
          }),
        ])
      },
    })
    const wrapper = mount(Parent, {
      global: { plugins: [i18n], stubs, directives: { 'long-press': { mounted: () => {}, unmounted: () => {} } } },
    })
    const first = wrapper.findComponent(ChatInputBar)
    first.vm.inputText = 'unsent text in project A'
    await nextTick()

    // Both mutations with NO await in between — exactly as hotSwitchProject does.
    sid.value = ''
    projectKey.value = 'project-B'
    await nextTick()
    await nextTick()

    // The remounted component restores the session (initSessionFromAPI sets the
    // id) and must pull the draft back into the input box.
    sid.value = 'sess-1'
    await nextTick()
    await nextTick()
    const second = wrapper.findComponent(ChatInputBar)
    expect(second.vm).not.toBe(first.vm)
    expect(second.vm.inputText).toBe('unsent text in project A')
  })

  it('does not resurrect a sent message after a project switch', async () => {
    // Sending calls clearInput(), which drops the draft. A later project switch
    // must not bring the delivered text back.
    const sid = ref('sess-1')
    const projectKey = ref('project-A')
    const Parent = defineComponent({
      setup() {
        return () => h('div', { key: projectKey.value }, [
          h(ChatInputBar, {
            inputDisabled: false,
            currentSessionId: sid.value,
            currentAgentId: '',
            attachedFiles: [],
            pendingFiles: [],
          }),
        ])
      },
    })
    const wrapper = mount(Parent, {
      global: { plugins: [i18n], stubs, directives: { 'long-press': { mounted: () => {}, unmounted: () => {} } } },
    })
    const first = wrapper.findComponent(ChatInputBar)
    first.vm.inputText = 'already sent'
    await nextTick()
    first.vm.saveDraft()
    first.vm.clearInput()
    await nextTick()
    expect(first.vm.hasDraft('sess-1')).toBe(false)

    sid.value = ''
    projectKey.value = 'project-B'
    await nextTick()
    await nextTick()

    sid.value = 'sess-1'
    await nextTick()
    await nextTick()
    const second = wrapper.findComponent(ChatInputBar)
    expect(second.vm.inputText).toBe('')
  })

  it('drafts from the previous project do not leak into a different session after remount', async () => {
    const first = mountBar({ currentSessionId: 'sess-A' })
    first.vm.inputText = 'draft for A'
    await first.vm.$nextTick()
    first.vm.saveDraft()
    first.unmount()

    const second = mountBar({ currentSessionId: '' })
    await second.vm.$nextTick()
    // The new project opens a different session — it must not inherit A's text.
    await second.setProps({ currentSessionId: 'sess-B' })
    await second.vm.$nextTick()
    expect(second.vm.inputText).toBe('')
    expect(second.vm.getDraft('sess-B')).toBe(null)
  })

  it('injectToInput appends text on newline when existing content', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = 'existing'
    wrapper.vm.injectToInput('new command')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('existing\nnew command')
  })

  it('injectToInput sets text when input is empty', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = ''
    wrapper.vm.injectToInput('command')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('command')
  })

  it('emits send when Enter is pressed in textarea', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = 'hello'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('hello')
    const textarea = wrapper.find('.chat-textarea')
    await textarea.trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('send')).toBeTruthy()
    expect(wrapper.emitted('send')![0]).toEqual(['hello'])
  })

  it('archive button is disabled when no currentSessionId', () => {
    const wrapper = mountBar({ currentSessionId: '' })
    const archiveBtn = wrapper.find('.chat-action-btn-archive')
    expect(archiveBtn.classes()).toContain('disabled')
  })

  it('archive button is the LAST session action button in the action bar', () => {
    // Archive is the terminal/destructive action on the session, so it sits at
    // the far right of the session buttons (before the auto-speech / refresh
    // toggles) rather than between the navigation buttons.
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    const children = Array.from(wrapper.find('.chat-top-actions').element.children) as HTMLElement[]
    const archiveIdx = children.findIndex(el => el.classList.contains('chat-action-btn-archive'))
    const speakIdx = children.findIndex(el => el.classList.contains('auto-speech-btn'))
    expect(archiveIdx).toBeGreaterThan(-1)
    expect(speakIdx).toBeGreaterThan(archiveIdx)
    // The button right before archive is another action button (not a group label).
    expect(children[archiveIdx - 1].classList.contains('chat-action-btn')).toBe(true)
    // Remove (彻底删除) moved to the very end of the row — it is the one
    // destructive action, so it stays away from the everyday toggles.
    expect(children[children.length - 1].classList.contains('is-danger')).toBe(true)
  })

  it('archive button is enabled when currentSessionId exists', () => {
    const wrapper = mountBar({ currentSessionId: 'session-1' })
    const archiveBtn = wrapper.find('.chat-action-btn-archive')
    expect(archiveBtn.classes()).not.toContain('disabled')
  })

  it('exposes quick send handlers', () => {
    const wrapper = mountBar()
    expect(typeof wrapper.vm.handleQuickSendClick).toBe('function')
    expect(typeof wrapper.vm.handleQuickSendInject).toBe('function')
  })

  it('handleSendClick emits send with trimmed input text', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '  hello  '
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    expect(wrapper.emitted('send')).toBeTruthy()
    expect(wrapper.emitted('send')![0]).toEqual(['hello'])
  })

  it('handleSendClick emits send with empty string when attached files exist but no text', async () => {
    const wrapper = mountBar({ attachedFiles: [{ path: '/tmp/file.ts' }] })
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    expect(wrapper.emitted('send')).toBeTruthy()
    expect(wrapper.emitted('send')![0]).toEqual([''])
  })

  it('handleQuickSendClick emits send with item command', async () => {
    const wrapper = mountBar()
    const item = { id: '1', label: 'Test', command: '/test' }
    wrapper.vm.handleQuickSendClick(item)
    expect(wrapper.emitted('send')).toBeTruthy()
    expect(wrapper.emitted('send')![0]).toEqual(['/test'])
  })

  // ── /btw side question ──
  // Every send entry point must route /btw to its own event instead of 'send',
  // so the question never reaches the agent or the queue. The three cases below
  // cover the three entry points, because a /btw typed and then submitted with
  // the button must behave identically to one submitted with Enter.

  it('routes /btw through the send button to the btw event, not send', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw 为什么并发一高就慢'
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    expect(wrapper.emitted('send')).toBeFalsy()
    expect(wrapper.emitted('btw')).toBeTruthy()
    expect(wrapper.emitted('btw')![0]).toEqual(['为什么并发一高就慢'])
  })

  it('routes /btw entered with the Enter key to the btw event', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw 连接池是多大？'
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-textarea').trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('send')).toBeFalsy()
    expect(wrapper.emitted('btw')).toBeTruthy()
    expect(wrapper.emitted('btw')![0]).toEqual(['连接池是多大？'])
  })

  it('routes a /btw quick-send command to the btw event', () => {
    const wrapper = mountBar()
    wrapper.vm.handleQuickSendClick({ id: '1', label: 'Btw', command: '/btw 总结一下' })
    expect(wrapper.emitted('send')).toBeFalsy()
    expect(wrapper.emitted('btw')).toBeTruthy()
    expect(wrapper.emitted('btw')![0]).toEqual(['总结一下'])
  })

  it('does not fire a bare /btw with no question', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw'
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    // The incomplete command stays in the input for the user to finish.
    expect(wrapper.emitted('btw')).toBeFalsy()
    expect(wrapper.emitted('send')).toBeFalsy()
  })

  it('does not intercept a message that merely mentions btw', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = 'what does /btw do?'
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    expect(wrapper.emitted('btw')).toBeFalsy()
    expect(wrapper.emitted('send')![0]).toEqual(['what does /btw do?'])
  })

  it('offers /btw in the slash command menu', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw'
    await wrapper.vm.$nextTick()
    // The candidate list is what the completion menu renders from.
    const keys = wrapper.vm.commandMenuItems.map(i => i.key)
    expect(keys).toContain('/btw')
  })

  describe('# skill menu', () => {
    beforeEach(() => {
      mockSkillRows.value = [
        { name: 'pdf', description: 'PDF tools', path: '/p/pdf/SKILL.md', source_kind: 'user', source_label: 'user dir' },
        { name: 'web-search', description: 'Search', path: '/p/ws/SKILL.md', source_kind: 'git', source_label: 'repo' },
      ]
      mockEnsureSkillsLoaded.mockClear()
    })

    it('lists skills when the input starts with #', async () => {
      const wrapper = mountBar()
      wrapper.vm.inputText = '#'
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems.map(i => i.key)).toEqual(['#pdf', '#web-search'])
    })

    it('shows the bare name in the row but keeps "#" in the inserted key', async () => {
      // The label is what the row displays (no "#" clutter); the key drives the
      // inserted text and must keep the "#" so the backend reference is formed.
      const wrapper = mountBar()
      wrapper.vm.inputText = '#'
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems.map(i => i.label)).toEqual(['pdf', 'web-search'])
      expect(wrapper.vm.skillMenuItems.map(i => i.key)).toEqual(['#pdf', '#web-search'])
    })

    it('carries the owning AI backend(s) for the name suffix', async () => {
      mockSkillRows.value = [
        { name: 'native', description: '', path: '/p/n/SKILL.md', source_kind: 'own', source_label: 'native', backends: ['claude', 'codex'] },
        { name: 'plain', description: '', path: '/p/p/SKILL.md', source_kind: 'user', source_label: 'user dir' },
      ]
      const wrapper = mountBar()
      wrapper.vm.inputText = '#'
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems.map(i => i.skillBackends)).toEqual([['claude', 'codex'], undefined])
    })

    it('fetches the skill list on the first # when it is not loaded yet', async () => {
      mockSkillRows.value = []
      const wrapper = mountBar()
      wrapper.vm.inputText = '#'
      await wrapper.vm.$nextTick()
      expect(mockEnsureSkillsLoaded).toHaveBeenCalled()
    })

    it('filters by the typed query', async () => {
      const wrapper = mountBar()
      wrapper.vm.inputText = '#web'
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems.map(i => i.key)).toEqual(['#web-search'])
    })

    it('opens for a # that starts a token mid-message', async () => {
      // Issue #548: the user describes the problem first, then names the skill.
      const wrapper = mountBar()
      wrapper.vm.inputText = 'use #pdf'
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems.map(i => i.key)).toEqual(['#pdf'])
    })

    it('does not open for a # that does not start a token', async () => {
      const wrapper = mountBar()
      wrapper.vm.inputText = 'C#pdf'
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems).toEqual([])
    })

    it('inserts "#name " when a skill is selected', async () => {
      const wrapper = mountBar()
      wrapper.vm.inputText = '#pdf'
      await wrapper.vm.$nextTick()
      wrapper.vm.handleSkillSelect(wrapper.vm.skillMenuItems[0])
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('#pdf ')
    })

    it('includes the # hint in the rotating placeholder hints', () => {
      const wrapper = mountBar()
      expect(wrapper.vm.placeholderHints).toContain('Skill')
    })

    it('opens the menu after the async skill list arrives', async () => {
      // The list is fetched lazily on the first "#": at that instant the
      // candidates are still empty, so refresh() alone hides the menu. The
      // wrapper must refresh again once the fetch resolves, or the menu never
      // opens (the user sees nothing after typing "#").
      //
      // This asserts on the RENDERED menu's visibility, not just on the
      // candidate list: skillMenuItems is a computed that reacts to the mocked
      // rows directly, so asserting on it alone would pass even if the
      // post-load skillMenu.refresh() were deleted (verified by mutation).
      mockSkillRows.value = []
      let resolveLoad: () => void = () => {}
      mockEnsureSkillsLoaded.mockImplementationOnce(
        () => new Promise<void>((r) => { resolveLoad = () => { mockSkillRows.value = [
          { name: 'pdf', description: 'PDF', path: '/p/pdf/SKILL.md', source_kind: 'user', source_label: 'user dir' },
        ]; r() } }),
      )

      const wrapper = mountBar()
      await wrapper.find('.chat-textarea').trigger('focus')
      wrapper.vm.inputText = '#'
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems).toEqual([])
      expect(skillMenuVisible(wrapper)).toBe(false)

      resolveLoad()
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.skillMenuItems.map(i => i.key)).toEqual(['#pdf'])
      // The menu itself is now open — the behavior the test is named for.
      expect(skillMenuVisible(wrapper)).toBe(true)
    })
  })

  it('never shows a btw loading state and never disables the composer', async () => {
    // A /btw question runs in the background: the wait is shown on the message
    // anchor, not here. The composer must stay fully usable so the user can keep
    // typing or ask another question while the first is still being answered.
    const wrapper = mountBar()
    const textarea = wrapper.find('.chat-textarea')
    expect(textarea.attributes('disabled')).toBeUndefined()
    // No /btw spinner exists in the composer, and the send button is never
    // disabled by a background question.
    expect(wrapper.find('.send-btn-spinner').exists()).toBe(false)
    expect(wrapper.find('.chat-send-btn').attributes('disabled')).toBeUndefined()
    // The mechanism itself is gone: no setBtwLoading is exposed any more.
    expect((wrapper.vm as any).setBtwLoading).toBeUndefined()
  })

  // #780: the #772 fix gated the wider popup on `isDesktopApp`, which is true only
  // inside the Electron shell — a desktop BROWSER window (≥ 760px) still got 260.
  // Drive the shared wide-screen ref directly: that is the browser case, and it is
  // the only signal the popup reads now.
  it('quick-send popup widens to 420 on a wide (browser) window but stays 260 when narrow', async () => {
    mockQuickSendItems.value = []
    const wrapper = mountBar()
    await nextTick()
    const popup = wrapper
      .findAllComponents({ name: 'PopupMenu' })
      .find((c) => c.html().includes('quick-send-title'))
    expect(popup).toBeTruthy()

    _setWideScreenForTest(false)
    await nextTick()
    expect(popup!.props('maxWidth')).toBe(260)

    _setWideScreenForTest(true)
    await nextTick()
    expect(popup!.props('maxWidth')).toBe(420)

    _setWideScreenForTest(false)
    wrapper.unmount()
  })

  it('quick-send menu items disable text selection', async () => {
    // The quick-send row and its trailing "add to input" icon are UI controls,
    // not selectable text — user-select:none keeps clicks/long-presses from
    // being hijacked by native selection.
    mockQuickSendItems.value = [
      { id: '1', label: 'Git Status', command: 'git status' },
      { id: '2', label: 'Build', command: 'npm run build' },
    ]
    const wrapper = mountBar()
    await nextTick()
    const itemEl = wrapper.find('.quick-send-item').element as HTMLElement
    expect(itemEl).toBeTruthy()
    const styles = window.getComputedStyle(itemEl)
    expect(styles.userSelect).toBe('none')
    expect(styles.webkitUserSelect).toBe('none')
    wrapper.unmount()
  })

  it('handleQuickSendInject fills the input box and closes the menu', async () => {
    const wrapper = mountBar()
    const item = { id: '1', label: 'Test', command: '/test' }
    wrapper.vm.handleQuickSendInject(item)
    await nextTick()
    // Command is injected into input, not sent
    expect(wrapper.vm.inputText).toBe('/test')
    expect(wrapper.emitted('send')).toBeFalsy()
    expect(wrapper.vm.showQuickMenu).toBe(false)
  })

  it('handleQuickSendInject appends with newline when input has content', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = 'hello'
    const item = { id: '1', label: 'Test', command: '/test' }
    wrapper.vm.handleQuickSendInject(item)
    await nextTick()
    expect(wrapper.vm.inputText).toBe('hello\n/test')
    expect(wrapper.emitted('send')).toBeFalsy()
  })

  it('session button emits open-session-tab', async () => {
    const wrapper = mountBar()
    // Anchored on the data-action hook, not position: the create pill sits
    // before the session pill now, so `.chat-action-btn` first() is the wrong
    // button.
    const sessionBtn = wrapper.find('[data-action="session"]')
    await sessionBtn.trigger('click')
    expect(wrapper.emitted('open-session-tab')).toBeTruthy()
  })

  it('session button stays enabled', () => {
    const wrapper = mountBar()
    const btn = wrapper.find('[data-action="session"]')
    expect(btn.exists()).toBe(true)
    expect((btn.element as HTMLButtonElement).disabled).toBe(false)
  })

  it('auto-speech button emits toggle-auto-speech', async () => {
    const wrapper = mountBar()
    const autoSpeechBtn = wrapper.find('.auto-speech-btn')
    await autoSpeechBtn.trigger('click')
    expect(wrapper.emitted('toggle-auto-speech')).toBeTruthy()
  })

  it('refresh-session button renders next to auto-speech when a session exists', () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    const btn = wrapper.find('[data-action="refresh-session"]')
    expect(btn.exists()).toBe(true)
    // The button's title is `chat.actions.actionRefresh` now; `reloadSession`
    // is the leftover key of the older "Reopen session" label, and asserting it
    // meant this case could only ever pass by rendering the raw i18n key.
    expect(btn.attributes('title')).toBe('Reload session')
    const autoSpeechBtn = wrapper.find('.auto-speech-btn')
    // Refresh button sits after the auto-speech button in DOM order
    const doc = wrapper.element.ownerDocument
    const rel = btn.element.compareDocumentPosition(autoSpeechBtn.element)
    expect(rel & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
  })

  it('refresh-session button is hidden when no session is active', () => {
    const wrapper = mountBar({ currentSessionId: '' })
    expect(wrapper.find('[data-action="refresh-session"]').exists()).toBe(false)
  })

  it('refresh-session button emits refresh-session on click', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    await wrapper.find('[data-action="refresh-session"]').trigger('click')
    expect(wrapper.emitted('refresh-session')).toBeTruthy()
  })

  it('archive button does nothing when no currentSessionId', async () => {
    const wrapper = mountBar({ currentSessionId: '' })
    const archiveBtn = wrapper.find('.chat-action-btn-archive')
    await archiveBtn.trigger('click')
    // Should not call dialog.confirm or emit archive-session
    expect(mockDialogConfirm).not.toHaveBeenCalled()
    expect(wrapper.emitted('archive-session')).toBeFalsy()
  })

  it('archive button calls dialog.confirm when session exists', async () => {
    mockDialogConfirm.mockResolvedValueOnce(false)
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    const archiveBtn = wrapper.find('.chat-action-btn-archive')
    await archiveBtn.trigger('click')
    expect(mockDialogConfirm).toHaveBeenCalled()
  })

  it('archive button emits archive-session on confirm', async () => {
    mockDialogConfirm.mockResolvedValueOnce(true)
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    const archiveBtn = wrapper.find('.chat-action-btn-archive')
    await archiveBtn.trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('archive-session')).toBeTruthy()
  })

  it('remove button is hidden and the row ends with it when a session exists', async () => {
    const wrapper = mountBar({ currentSessionId: '' })
    // Nothing to remove → no trash can at all. A greyed-out one would just be
    // another disabled button in a row that already has some.
    expect(wrapper.find('.chat-top-actions .chat-action-btn.is-danger').exists()).toBe(false)
    expect(wrapper.emitted('destroy-session')).toBeFalsy()

    const withSession = mountBar({ currentSessionId: 'sess-1' })
    const children = Array.from(withSession.find('.chat-top-actions').element.children) as HTMLElement[]
    const last = children[children.length - 1]
    expect(last.classList.contains('is-danger')).toBe(true)
    expect(last.classList.contains('chat-action-btn')).toBe(true)
  })

  it('remove button confirms against the current session and emits destroy-session', async () => {
    mockDialogConfirm.mockResolvedValueOnce(true)
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    const removeBtn = wrapper.find('.chat-top-actions .chat-action-btn.is-danger')
    await removeBtn.trigger('click')
    await wrapper.vm.$nextTick()
    // The button acts on the session being viewed, so it confirms WITHOUT a
    // title placeholder (the list's context menu is the one that names it).
    const [message, opts] = mockDialogConfirm.mock.calls.at(-1)!
    expect(message).toBe('Remove the current session?')
    expect(opts).toMatchObject({ dangerous: true })
    expect(wrapper.emitted('destroy-session')).toBeTruthy()
  })

  it('remove button warns that a running session will be stopped', async () => {
    mockDialogConfirm.mockResolvedValueOnce(false)
    const wrapper = mountBar({ currentSessionId: 'sess-1', chatRunning: true })
    await wrapper.find('.chat-top-actions .chat-action-btn.is-danger').trigger('click')
    await wrapper.vm.$nextTick()
    expect(mockDialogConfirm.mock.calls.at(-1)![0]).toBe('The current session is running. Remove it?')
    // Dismissed → nothing emitted.
    expect(wrapper.emitted('destroy-session')).toBeFalsy()
  })

  it('create button contextmenu emits create-session', async () => {
    const wrapper = mountBar()
    const plusBtn = wrapper.find('[data-action="create-session"]')
    await plusBtn.trigger('contextmenu.prevent')
    expect(wrapper.emitted('create-session')).toBeTruthy()
  })

  it('stop button two-click confirmation triggers cancel', async () => {
    const wrapper = mountBar({ loading: true })
    await wrapper.vm.$nextTick()
    // First click: prime (no cancel yet)
    await wrapper.find('.chat-stop-btn').trigger('click')
    expect(wrapper.emitted('cancel')).toBeFalsy()
    // Second click: confirm → cancel
    await wrapper.find('.chat-stop-btn').trigger('click')
    expect(wrapper.emitted('cancel')).toBeTruthy()
  })

  it('stop button emits cancel on second click', async () => {
    const wrapper = mountBar({ loading: true })
    await wrapper.vm.$nextTick()
    const stopBtn = wrapper.find('.chat-stop-btn')
    // First click: prime
    await stopBtn.trigger('click')
    // Second click: confirm
    await stopBtn.trigger('click')
    expect(wrapper.emitted('cancel')).toBeTruthy()
  })

  // ── Group chat: per-member stop menu ─────────────────────────────────────
  // Replaces the old two-click confirm for group chats WITH somebody speaking:
  // the first click opens the menu (that IS the deliberate step), and picking a
  // member stops only that speech.
  const speakingTargets = [
    { id: 'm-1', name: '小北', backend: 'claude' },
    { id: 'm-2', name: '阿岚', backend: 'claude' },
  ]

  it('group chat: one click opens the stop menu instead of priming a confirm', async () => {
    const wrapper = mountBar({ loading: true, isGroupSession: true, stopTargets: speakingTargets })
    await nextTick()
    const menu = wrapper.findComponent(ChatStopMenu)
    expect(menu.props('show')).toBe(false)

    await wrapper.find('.chat-stop-btn').trigger('click')
    await nextTick()

    expect(menu.props('show')).toBe(true)
    expect(wrapper.emitted('cancel')).toBeFalsy()
  })

  it('group chat: choosing a member stops only that member', async () => {
    const wrapper = mountBar({ loading: true, isGroupSession: true, stopTargets: speakingTargets })
    await nextTick()
    await wrapper.find('.chat-stop-btn').trigger('click')
    await nextTick()

    const rows = wrapper.findAll('[data-action="stop-member"]')
    expect(rows.length).toBe(2)
    await rows[0].trigger('click')

    expect(wrapper.emitted('stop-member')?.[0]).toEqual(['m-1'])
    expect(wrapper.emitted('cancel')).toBeFalsy()
    expect(wrapper.findComponent(ChatStopMenu).props('show')).toBe(false)
  })

  // One voice needs no menu — but it KEEPS the two-click confirm: with no menu
  // there is no "I picked someone" step left, and one stray tap must not cut a
  // reply.
  it('group chat with exactly one speaker stops it on the SECOND click', async () => {
    const wrapper = mountBar({
      loading: true,
      isGroupSession: true,
      stopTargets: [{ id: 'm-1', name: '小北', backend: 'claude' }],
    })
    await nextTick()

    await wrapper.find('.chat-stop-btn').trigger('click')
    expect(wrapper.emitted('stop-member')).toBeFalsy()
    expect(wrapper.emitted('cancel')).toBeFalsy()

    await wrapper.find('.chat-stop-btn').trigger('click')
    expect(wrapper.emitted('stop-member')?.[0]).toEqual(['m-1'])
    expect(wrapper.findComponent(ChatStopMenu).props('show')).toBe(false)
    expect(wrapper.emitted('cancel')).toBeFalsy()
  })

  // The confirmed click must stop the member the button was armed for, even if
  // the speaker changed in between — and must never fall through to "cancel the
  // whole turn" because the list now looks different.
  it('group chat: a confirm aimed at a finished speaker does nothing', async () => {
    const wrapper = mountBar({
      loading: true,
      isGroupSession: true,
      stopTargets: [{ id: 'm-1', name: '小北', backend: 'claude' }],
    })
    await nextTick()
    await wrapper.find('.chat-stop-btn').trigger('click') // arm for m-1

    await wrapper.setProps({ stopTargets: [{ id: 'm-2', name: '阿岚', backend: 'claude' }] })
    await nextTick()
    await wrapper.find('.chat-stop-btn').trigger('click') // confirm

    expect(wrapper.emitted('stop-member')).toBeFalsy()
    expect(wrapper.emitted('cancel')).toBeFalsy()
  })

  it('group chat: "stop all" still needs a second click', async () => {
    const wrapper = mountBar({ loading: true, isGroupSession: true, stopTargets: speakingTargets })
    await nextTick()
    await wrapper.find('.chat-stop-btn').trigger('click')
    await nextTick()

    await wrapper.find('[data-action="stop-all"]').trigger('click')
    expect(wrapper.emitted('cancel')).toBeFalsy()

    await wrapper.find('[data-action="stop-all"]').trigger('click')
    expect(wrapper.emitted('cancel')).toBeTruthy()
  })

  it('group chat with nobody speaking keeps the two-click whole-turn cancel', async () => {
    const wrapper = mountBar({ loading: true, isGroupSession: true, stopTargets: [] })
    await nextTick()

    await wrapper.find('.chat-stop-btn').trigger('click')
    expect(wrapper.emitted('cancel')).toBeFalsy()
    expect(wrapper.findComponent(ChatStopMenu).props('show')).toBe(false)

    await wrapper.find('.chat-stop-btn').trigger('click')
    expect(wrapper.emitted('cancel')).toBeTruthy()
  })

  it('single chat never opens the stop menu', async () => {
    const wrapper = mountBar({ loading: true, isGroupSession: false, stopTargets: speakingTargets })
    await nextTick()

    await wrapper.find('.chat-stop-btn').trigger('click')
    expect(wrapper.findComponent(ChatStopMenu).props('show')).toBe(false)
    expect(wrapper.emitted('cancel')).toBeFalsy()
  })

  it('attach button click toggles attach drawer', async () => {
    const wrapper = mountBar()
    const attachBtn = wrapper.find('.chat-attach-btn')
    await attachBtn.trigger('click')
    expect(mockDrawerToggle).toHaveBeenCalled()
  })

  it('session info bar renders when currentModelName is provided', async () => {
    const wrapper = mountBar({ currentModelName: 'gpt-4' })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.chat-session-info').exists()).toBe(true)
    expect(wrapper.find('.session-info-model').exists()).toBe(true)
  })

  it('shows a Default placeholder when no model is selected', async () => {
    // An ACP agent that has not reported its models yet has no model to name,
    // and the turn deliberately carries no modelId. The chip must not render
    // blank. (This suite's i18n stub renders the raw key.)
    const wrapper = mountBar({ currentModelName: '' })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.session-info-model').text()).toContain('chat.sessionInfo.default')
  })

  it('marks a model the current list does not offer', async () => {
    // The saved choice is kept (BYOK / enterprise catalogues), but the chip
    // must not present it as still offered.
    const wrapper = mountBar({ currentModelName: 'retired-model', currentModelUnlisted: true })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.session-info-model').attributes('data-model-unlisted')).toBe('true')
    expect(wrapper.find('.session-info-model-warn').exists()).toBe(true)
  })

  it('does not mark a model that is in the current list', async () => {
    const wrapper = mountBar({ currentModelName: 'gpt-4' })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.session-info-model').attributes('data-model-unlisted')).toBeUndefined()
    expect(wrapper.find('.session-info-model-warn').exists()).toBe(false)
  })

  it('focus switches the placeholder to the plain hint and activates the keyboard; blur restores the rotating hints', async () => {
    const wrapper = mountBar()
    const textarea = wrapper.find('.chat-textarea')
    expect(textarea.attributes('placeholder')).not.toBe('Type a message...')

    mockKeyboardActivate.mockClear()
    mockKeyboardDeactivate.mockClear()
    await textarea.trigger('focus')
    expect(mockKeyboardActivate).toHaveBeenCalledTimes(1)
    expect(textarea.attributes('placeholder')).toBe('Type a message...')

    await textarea.trigger('blur')
    expect(mockKeyboardDeactivate).toHaveBeenCalledTimes(1)
    expect(textarea.attributes('placeholder')).not.toBe('Type a message...')
  })

  it('user-msg-index button emits open-user-msg-index', async () => {
    const wrapper = mountBar()
    const indexBtn = wrapper.find('[data-action="jump-to-message"]')
    await indexBtn.trigger('click')
    expect(wrapper.emitted('open-user-msg-index')).toBeTruthy()
  })

  it('session search button emits open-session-search', async () => {
    const wrapper = mountBar()
    const searchBtn = wrapper.find('[data-action="session-search"]')
    await searchBtn.trigger('click')
    expect(wrapper.emitted('open-session-search')).toBeTruthy()
  })

  it('exposes deleteDraft method that clears the persisted draft for the session', async () => {
    const wrapper = mountBar({ currentSessionId: 'sess-1' })
    // Write a draft by setting inputText and switching session
    wrapper.vm.inputText = 'my draft'
    await wrapper.vm.$nextTick()
    wrapper.vm.saveDraft()
    expect(wrapper.vm.hasDraft('sess-1')).toBe(true)
    wrapper.vm.deleteDraft('sess-1')
    expect(wrapper.vm.hasDraft('sess-1')).toBe(false)
  })

  it('toggleAttachMenu calls drawer toggle', async () => {
    mockDrawerToggle.mockClear()
    const wrapper = mountBar()
    await wrapper.find('.chat-attach-btn').trigger('click')
    expect(mockDrawerToggle).toHaveBeenCalledTimes(1)
  })

  it('handleSendClick opens quick menu when no input and no attachments', async () => {
    const wrapper = mountBar()
    // Input is empty and no attached files
    wrapper.vm.inputText = ''
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    // Quick menu should open (no 'send' emission)
    expect(wrapper.emitted('send')).toBeFalsy()
  })

  // The quick-send menu is a PopupMenu (teleported to <body>, fixed z-index) and
  // the dock buttons use @click.stop, so its document-level outside-click handler
  // never fires on a tab switch — it would hover over the newly shown tab.
  it('closes the quick-send menu when the chat pane becomes inactive', async () => {
    const wrapper = mountBar({ active: true })
    wrapper.vm.inputText = ''
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showQuickMenu).toBe(true)

    await wrapper.setProps({ active: false })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showQuickMenu).toBe(false)
  })

  it('leaves the quick-send menu open on a wide screen (chat pane stays visible)', async () => {
    // `active` is false only when the chat pane is actually hidden; on a wide
    // screen the pane remains visible while a left-column tab is active, so the
    // menu must not be dismissed by unrelated activity.
    const wrapper = mountBar({ active: true })
    wrapper.vm.inputText = ''
    await wrapper.vm.$nextTick()
    await wrapper.find('.chat-send-btn').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showQuickMenu).toBe(true)

    // A re-render that does not change `active` must not close it.
    await wrapper.setProps({ chatRunning: true })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showQuickMenu).toBe(true)
  })

  it('handleAttachFile emits add-attached', async () => {
    const wrapper = mountBar()
    wrapper.vm.handleAttachFile('/path/to/file.ts')
    expect(wrapper.emitted('add-attached')).toBeTruthy()
    expect(wrapper.emitted('add-attached')![0]).toEqual(['/path/to/file.ts', undefined])
  })

  it('handleRemoveAttached emits remove-attached-by-path with the entry', async () => {
    const wrapper = mountBar()
    wrapper.vm.handleRemoveAttached('/path/to/file.ts')
    expect(wrapper.emitted('remove-attached-by-path')).toBeTruthy()
    // A bare path is normalized to an entry; ranged entries pass through whole.
    expect(wrapper.emitted('remove-attached-by-path')![0]).toEqual([{ path: '/path/to/file.ts' }])
  })

  it('handleRemoveAttached passes a ranged entry through unchanged', async () => {
    const wrapper = mountBar()
    wrapper.vm.handleRemoveAttached({ path: 'md/guide.md', startLine: 5, endLine: 7 })
    expect(wrapper.emitted('remove-attached-by-path')![0]).toEqual([{ path: 'md/guide.md', startLine: 5, endLine: 7 }])
  })

  it('handleSwitchModel emits switch-model', async () => {
    const wrapper = mountBar()
    wrapper.vm.handleSwitchModel('gpt-4')
    expect(wrapper.emitted('switch-model')).toBeTruthy()
    expect(wrapper.emitted('switch-model')![0]).toEqual(['gpt-4'])
  })

  it('handleSwitchThinkingEffort emits switch-thinking-effort', async () => {
    const wrapper = mountBar()
    wrapper.vm.handleSwitchThinkingEffort('high')
    expect(wrapper.emitted('switch-thinking-effort')).toBeTruthy()
    expect(wrapper.emitted('switch-thinking-effort')![0]).toEqual(['high'])
  })

  it('handleSwitchMode emits switch-mode', async () => {
    const wrapper = mountBar()
    wrapper.vm.handleSwitchMode('plan')
    expect(wrapper.emitted('switch-mode')).toBeTruthy()
    expect(wrapper.emitted('switch-mode')![0]).toEqual(['plan'])
  })

  it('stop button appears when loading and disappears when not loading', async () => {
    const wrapper = mountBar({ loading: true })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.chat-stop-btn').exists()).toBe(true)
    // Change loading to false
    await wrapper.setProps({ loading: false })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.chat-stop-btn').exists()).toBe(false)
  })

  it('auto-speech button shows active class when enabled', async () => {
    const wrapper = mountBar({ autoSpeechEnabled: true })
    await wrapper.vm.$nextTick()
    const autoSpeechBtn = wrapper.find('.auto-speech-btn')
    expect(autoSpeechBtn.classes()).toContain('active')
  })

  it('session button has-unread class when chatUnreadCount > 0', async () => {
    const wrapper = mountBar({ chatUnreadCount: 5 })
    await wrapper.vm.$nextTick()
    const sessionBtn = wrapper.find('[data-action="session"]')
    expect(sessionBtn.classes()).toContain('has-unread')
  })

  it('session button has-running class when chatRunning', async () => {
    const wrapper = mountBar({ chatRunning: true })
    await wrapper.vm.$nextTick()
    const sessionBtn = wrapper.find('[data-action="session"]')
    expect(sessionBtn.classes()).toContain('has-running')
  })

  it('opening quick menu closes other menus (mutual exclusion)', async () => {
    const wrapper = mountBar()
    mockDrawerClose.mockClear()
    // The send button with empty input opens the quick menu
    await wrapper.find('.chat-send-btn').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showQuickMenu).toBe(true)
    // Opening it closes the attach / settings drawers (one popup at a time).
    expect(mockDrawerClose).toHaveBeenCalled()
  })

  it('command menu shows the /btw built-in when input starts with /', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/bt'
    await wrapper.vm.$nextTick()
    // The unified menu fuzzy-filters the remaining ClawBench built-in (/btw)
    const items = wrapper.findAll('.completion-item')
    expect(items.length).toBeGreaterThan(0)
    expect(items[0].find('.completion-label').text()).toContain('/btw')
  })

  it('command menu does NOT show for @ input (merged into / only)', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '@chat'
    await wrapper.vm.$nextTick()
    // @ opens the FILE menu, never the slash-command menu
    expect(wrapper.vm.showCommandMenu).toBe(false)
  })

  it('command menu shows agent commands when input starts with /', async () => {
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = [{ name: 'help', description: 'Show help', inputHint: '' }]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/hel'
    await wrapper.vm.$nextTick()
    // The agent command should be filtered into the unified menu
    const labels = wrapper.findAll('.completion-label').map(i => i.text())
    expect(labels.some(l => l.includes('/help'))).toBe(true)
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  it('handleCommandSelect sets input text and closes menu', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw'
    await wrapper.vm.$nextTick()
    // The menu item mousedown routes through the composable's select path
    await wrapper.findAll('.completion-item')[0].trigger('mousedown')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('/btw ')
    expect(wrapper.vm.showCommandMenu).toBe(false)
  })

  it('marks ClawBench vs agent commands with distinct source classes', async () => {
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = [{ name: 'help', description: 'Show help', inputHint: '' }]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    const clawbench = wrapper.find('.completion-item--clawbench')
    const agent = wrapper.find('.completion-item--agent')
    expect(clawbench.exists()).toBe(true)
    expect(agent.exists()).toBe(true)
    // Each row carries a source icon.
    expect(clawbench.find('.completion-source-icon').exists()).toBe(true)
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  it('hides an agent command that collides with a ClawBench built-in', async () => {
    mockSupportsACP.mockReturnValue(true)
    // An agent command literally named btw collides with the ClawBench /btw.
    // ClawBench intercepts /btw before it can reach the agent, so the agent's
    // copy could never run — only the ClawBench entry is shown.
    mockAvailableCommands.value = [{ name: 'btw', description: 'Agent side question', inputHint: '' }]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw'
    await wrapper.vm.$nextTick()
    const items = wrapper.findAll('.completion-item')
    expect(items).toHaveLength(1)
    expect(wrapper.findAll('.completion-item--clawbench')).toHaveLength(1)
    expect(wrapper.findAll('.completion-item--agent')).toHaveLength(0)
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  // CodeBuddy ACP ships its own /btw. ClawBench intercepts /btw before the
  // agent sees it, so the native copy must not appear in the menu.
  it('hides the AI backend native /btw in favour of the ClawBench one', async () => {
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = [{ name: 'btw', description: 'Native side question', inputHint: '' }]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw'
    await wrapper.vm.$nextTick()
    const items = wrapper.findAll('.completion-item')
    expect(items).toHaveLength(1)
    expect(items[0].find('.completion-label').text()).toContain('/btw')
    expect(wrapper.findAll('.completion-item--clawbench')).toHaveLength(1)
    expect(wrapper.findAll('.completion-item--agent')).toHaveLength(0)
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  it('hides a slash-prefixed native /btw too', async () => {
    // Names arrive either slashless or slash-prefixed depending on the source.
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = [{ name: '/btw', description: 'Native side question', inputHint: '' }]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/btw'
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('.completion-item--agent')).toHaveLength(0)
    expect(wrapper.findAll('.completion-item--clawbench')).toHaveLength(1)
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  it('no longer offers the removed built-in commands', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/cb-'
    await wrapper.vm.$nextTick()
    // The /cb-* built-ins became MCP tools; none may appear in the menu.
    expect(wrapper.findAll('.completion-item--clawbench')).toHaveLength(0)
    expect(wrapper.findAll('.completion-item')).toHaveLength(0)
  })

  it('still shows unrelated agent commands', async () => {
    // The dedupe must only drop the ClawBench-owned names, not everything.
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = [
      { name: 'btw', description: 'Native', inputHint: '' },
      { name: 'mmx-cli', description: 'MMX', inputHint: '' },
    ]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    const labels = wrapper.findAll('.completion-item .completion-label').map(i => i.text())
    expect(labels.some(l => l.includes('/mmx-cli'))).toBe(true)
    expect(wrapper.findAll('.completion-item--agent')).toHaveLength(1)
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  it('usage info shows when context size > 0', async () => {
    mockContextSize.value = 100000
    mockContextUsed.value = 5000
    const wrapper = mountBar({ currentModelName: 'gpt-4' })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.session-info-usage').exists()).toBe(true)
  })

  // Regression: the context usage popup teleports to <body> with a fixed
  // z-index, so a plain local ref kept it visible over the Settings tab after
  // switching away from chat. It must be a tab-scoped drawer with
  // autoRestore:false so useTabDrawer closes it on tab switch.
  it('registers the context usage popup as a tab-scoped drawer (autoRestore: false)', async () => {
    mountBar({ currentModelName: 'gpt-4' })
    await nextTick()
    const usageCall = mockUseTabDrawerCalls.find(
      ([, opts]) => opts && opts.autoRestore === false,
    )
    expect(usageCall).toBeTruthy()
    expect(usageCall![0]).toBe('chat')
  })

  // The tab-gating lives in `effectiveOpen`, not in `isOpen`. Binding the popup
  // to `isOpen` compiles and renders, but the raw drawer state survives a tab
  // switch — so the popup would once again hover over the newly shown tab.
  // Assert the wiring, since a same-valued stub cannot catch it by behaviour.
  it('binds the usage popup visibility to effectiveOpen (tab-gated), not isOpen', async () => {
    mockContextSize.value = 100000
    mockContextUsed.value = 50000
    const wrapper = mountBar({ currentModelName: 'gpt-4' })
    await nextTick()
    const popup = wrapper
      .findAllComponents({ name: 'PopupMenu' })
      .find((c) => c.html().includes('usage-popup'))
    expect(popup).toBeTruthy()

    // Raw state true while the tab-gated value is false: only a popup bound to
    // effectiveOpen reports hidden.
    mockIsOpen.value = true
    mockEffectiveOpen.value = false
    await nextTick()
    expect(popup!.props('show')).toBe(false)

    mockEffectiveOpen.value = true
    await nextTick()
    expect(popup!.props('show')).toBe(true)
  })

  it('clicking the usage chip toggles the usage drawer, not a local ref', async () => {
    mockContextSize.value = 100000
    mockContextUsed.value = 50000
    mockDrawerToggle.mockClear()
    const wrapper = mountBar({ currentModelName: 'gpt-4' })
    await wrapper.find('.session-info-usage').trigger('click')
    expect(mockDrawerToggle).toHaveBeenCalledTimes(1)
  })

  it('PopupMenu close intent (update:show=false) closes the usage drawer', async () => {
    mockContextSize.value = 100000
    mockContextUsed.value = 50000
    mockDrawerClose.mockClear()
    const wrapper = mountBar({ currentModelName: 'gpt-4' })
    await nextTick()
    // Several PopupMenus are mounted — pick the usage one by its slot content.
    const popup = wrapper
      .findAllComponents({ name: 'PopupMenu' })
      .find((c) => c.html().includes('usage-popup'))
    expect(popup).toBeTruthy()
    popup!.vm.$emit('update:show', false)
    await nextTick()
    expect(mockDrawerClose).toHaveBeenCalled()
  })

  it('compact button closes the usage drawer instead of mutating a local ref', async () => {
    mockContextUsed.value = 80000
    mockContextSize.value = 100000
    mockAvailableCommands.value = [{ name: '/compact', description: 'Compact' }]
    mockDrawerClose.mockClear()
    const wrapper = mountBar({ currentModelName: 'gpt-4' })
    await nextTick()
    await wrapper.find('.usage-popup-compact-btn').trigger('click')
    expect(mockDrawerClose).toHaveBeenCalled()

    mockContextUsed.value = 0
    mockContextSize.value = 0
    mockAvailableCommands.value = []
  })

  it('groups all token/cost rows under the Token Detail section header', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 29495
    mockContextInputTokens.value = 29495
    mockContextOutputTokens.value = 3
    mockContextCacheCreationTokens.value = 0
    mockContextCacheHitTokens.value = 0
    mockContextCacheMissTokens.value = 21303
    mockContextCredit.value = 1.48

    const wrapper = mountBar()
    // Open the usage popup.
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    // Token Detail section header present; input/output rows grouped under it.
    expect(wrapper.text()).toContain('chat.sessionInfo.tokenDetail')
    // inputTokens/outputTokens are translated by the test i18n mock ("Input"/"Output");
    // cacheMissTokens/credit fall back to raw keys.
    expect(wrapper.text()).toContain('29,495')
    expect(wrapper.text()).toContain('chat.sessionInfo.cacheMissTokens')
    expect(wrapper.text()).toContain('21,303')
    expect(wrapper.text()).toContain('chat.sessionInfo.credit')
    expect(wrapper.text()).toContain('1.4800')

    // Reset for other tests.
    mockContextInputTokens.value = 0
    mockContextOutputTokens.value = 0
    mockContextCacheMissTokens.value = 0
    mockContextCredit.value = 0
  })

  it('shows the latest reply\'s output speed in the usage popup', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 29495
    mockContextOutputTokens.value = 500

    const wrapper = mountBar({
      messages: [
        { id: 1, role: 'assistant', metadata: { outputTokens: 500, tokensPerSecond: 42.46, genMs: 11800 } },
      ],
    })
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('Output speed')
    expect(wrapper.text()).toContain('42.5 tok/s')

    // Reset for other tests.
    mockContextOutputTokens.value = 0
  })

  it('hides the output speed when the backend could not measure it', async () => {
    // A non-streaming backend leaves no window, so the row must not claim a
    // number (and must not fall back to an older message's speed).
    mockContextSize.value = 200000
    mockContextUsed.value = 29495
    mockContextOutputTokens.value = 500

    const wrapper = mountBar({
      messages: [
        { id: 1, role: 'assistant', metadata: { outputTokens: 500, tokensPerSecond: 30, genMs: 9000 } },
        { id: 2, role: 'assistant', metadata: { outputTokens: 500 } },
      ],
    })
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).not.toContain('Output speed')
    mockContextOutputTokens.value = 0
  })

  it('renders cache read and cache hit as separate rows (same value, distinct labels)', async () => {
    // CodeBuddy reports prompt_cache_hit_tokens once; cachedReadTokens and
    // cacheHitTokens both carry it. The UI deliberately shows both rows with
    // their distinct labels ("缓存读" vs "缓存命中") — user preference.
    mockContextSize.value = 200000
    mockContextUsed.value = 326400
    mockContextCachedReadTokens.value = 326400
    mockContextCacheHitTokens.value = 326400
    mockContextCacheMissTokens.value = 2984

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    // Both labels render, each with the value.
    expect(wrapper.text()).toContain('chat.sessionInfo.cachedReadTokens')
    expect(wrapper.text()).toContain('chat.sessionInfo.cacheHitTokens')
    expect(wrapper.text()).toContain('chat.sessionInfo.cacheMissTokens')
    expect(wrapper.text()).toContain('2,984')

    // Reset for other tests.
    mockContextCachedReadTokens.value = 0
    mockContextCacheHitTokens.value = 0
    mockContextCacheMissTokens.value = 0
  })

  it('cost row renders the reported currency, never a fabricated dollar sign', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 5000
    // Claude-style: real USD cost reported with a currency code.
    mockContextCost.value = 0.05126895
    mockContextCurrency.value = 'USD'

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('Cost')
    expect(wrapper.text()).toContain('$0.05')

    // Reset for other tests.
    mockContextCost.value = 0
    mockContextCurrency.value = 'USD'
  })

  it('cost row rounds sub-cent amounts to two decimals', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 5000
    // pi/opencode report genuinely tiny USD costs (e.g. $0.000036 per turn).
    // The row always uses two decimals now, so those render as $0.00 rather
    // than a higher-precision string.
    mockContextCost.value = 0.000036
    mockContextCurrency.value = 'USD'

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('Cost')
    expect(wrapper.text()).toContain('$0.00')
    expect(wrapper.text()).not.toContain('0.0000')

    // Reset for other tests.
    mockContextCost.value = 0
    mockContextCurrency.value = 'USD'
  })

  it('cost row shows the bare number when backend reports no currency', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 5000
    // CodeBuddy-style: cost.amount mirrors credit and ships with an empty
    // currency — the row must show the bare number, not a fabricated
    // "$1.43 USD" or any currency placeholder text.
    mockContextCost.value = 1.43
    mockContextCurrency.value = ''

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('Cost')
    expect(wrapper.text()).toContain('1.43')
    expect(wrapper.text()).not.toContain('$')
    expect(wrapper.text()).not.toContain('USD')
    expect(wrapper.text()).not.toContain('No currency')

    // Reset for other tests.
    mockContextCost.value = 0
    mockContextCurrency.value = 'USD'
  })

  it('shows cache hit rate as hit/(hit+miss) percentage', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 326400
    mockContextCacheHitTokens.value = 326400
    mockContextCacheMissTokens.value = 2984

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    // 326400 / (326400 + 2984) = 99.09%
    expect(wrapper.text()).toContain('chat.sessionInfo.cacheHitRate')
    expect(wrapper.text()).toContain('99.1%')

    // Reset for other tests.
    mockContextCacheHitTokens.value = 0
    mockContextCacheMissTokens.value = 0
  })

  it('hides cache hit rate when no cache stats are reported', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 5000
    mockContextCacheHitTokens.value = 0
    mockContextCacheMissTokens.value = 0

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).not.toContain('chat.sessionInfo.cacheHitRate')
  })

  it('token detail section hidden when only used/size present', async () => {
    // No token rows → no Token Detail header at all (only used/size/remaining).
    mockContextSize.value = 200000
    mockContextUsed.value = 5000
    mockContextInputTokens.value = 0
    mockContextOutputTokens.value = 0
    mockContextTotalTokens.value = 0
    mockContextCachedReadTokens.value = 0
    mockContextCachedWriteTokens.value = 0
    mockContextCacheCreationTokens.value = 0
    mockContextCacheHitTokens.value = 0
    mockContextCacheMissTokens.value = 0
    mockContextCredit.value = 0
    mockContextThoughtTokens.value = 0
    mockContextCost.value = 0

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).not.toContain('chat.sessionInfo.tokenDetail')
    expect(wrapper.text()).not.toContain('chat.sessionInfo.cacheMissTokens')
    expect(wrapper.text()).not.toContain('chat.sessionInfo.credit')
  })

  it('context breakdown section shows usageByCategory by value', async () => {
    mockContextSize.value = 200000
    mockContextUsed.value = 29495
    mockContextUsageByCategory.value = { tools: 22701, conversation: 3894 }

    const wrapper = mountBar()
    await wrapper.find('.session-info-usage').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('chat.sessionInfo.catTools')
    expect(wrapper.text()).toContain('22,701')
    expect(wrapper.text()).toContain('chat.sessionInfo.catConversation')
    expect(wrapper.text()).toContain('3,894')

    mockContextUsageByCategory.value = undefined
  })

  it('attached files render with file icon color', async () => {
    const wrapper = mountBar({ attachedFiles: [{ path: '/path/to/test.ts' }] })
    await wrapper.vm.$nextTick()
    // Should render attachment tags
    expect(wrapper.find('.chat-attachment-tags').exists()).toBe(true)
    expect(wrapper.find('.attachment-ref').exists()).toBe(true)
  })

  it('does not render the tags row for a completed pending mirror with no visible card', async () => {
    // Regression: pendingFiles retains completed (non-uploading) uploads as a
    // mirror. AttachmentTags only draws in-flight ones, so a lone mirror with
    // no attached card must NOT mount the container — otherwise its padding
    // shows as dead vertical space below the input.
    mockPendingFilesValue.value = [
      { path: '/tmp/done.png', previewUrl: null, isImage: true, uploading: false, progress: 100, size: 10 },
    ]
    const wrapper = mountBar({ attachedFiles: [] })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.chat-attachment-tags').exists()).toBe(false)
    mockPendingFilesValue.value = []
  })

  it('renders the tags row while an upload is in flight', async () => {
    mockPendingFilesValue.value = [
      { path: '', previewUrl: null, isImage: true, uploading: true, progress: 40, size: 10 },
    ]
    const wrapper = mountBar({ attachedFiles: [] })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.chat-attachment-tags').exists()).toBe(true)
    expect(wrapper.find('.attachment-pending').exists()).toBe(true)
    mockPendingFilesValue.value = []
  })

  it('hides in-flight cards while the attachment sheet is open', async () => {
    // The picker owns the progress display (its Uploads tab), and nothing it
    // uploads may reach the composer before OK. Drawing the card here as well
    // made the strip go from one card to none the instant the transfer
    // finished, which read as "the thumbnail flashed and the file was lost"
    // (#629).
    mockPendingFilesValue.value = [
      { path: '', previewUrl: null, isImage: true, uploading: true, progress: 40, size: 10 },
    ]
    mockEffectiveOpen.value = true
    const wrapper = mountBar({ attachedFiles: [] })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.attachment-pending').exists()).toBe(false)
    expect(wrapper.find('.chat-attachment-tags').exists()).toBe(false)

    // Closing the sheet brings them back: the strip is the only progress
    // display left once the picker is gone.
    mockEffectiveOpen.value = false
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.attachment-pending').exists()).toBe(true)
    mockPendingFilesValue.value = []
  })

  it('command menu input watcher opens on / and closes after a space', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    // The inputText watcher should open the unified command menu
    expect(wrapper.vm.showCommandMenu).toBe(true)
    // Type a space → the input is no longer a bare command token, menu closes
    wrapper.vm.inputText = '/btw '
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showCommandMenu).toBe(false)
  })

  it('opens the command menu when a slash is typed at the head of existing text', async () => {
    // Mirrors the @ interaction: with text already present, moving the caret to
    // the start and typing "/" must still offer commands, and the query runs
    // from the slash to the caret.
    const wrapper = mountBar()
    wrapper.vm.inputText = 'hello world'
    await wrapper.vm.$nextTick()
    wrapper.vm.inputText = '/hello world'
    await wrapper.vm.$nextTick()

    // Caret right after the slash (the user inserted it at position 0).
    await wrapper.find('.chat-textarea').trigger('focus')
    const ta = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
    ta.setSelectionRange(1, 1)
    document.dispatchEvent(new Event('selectionchange'))
    await wrapper.vm.$nextTick()

    expect(wrapper.vm.showCommandMenu).toBe(true)
    // Only "/hello" is the query — the trailing text stays out of the filter,
    // so the built-in commands are still listed.
    const labels = wrapper.findAll('.completion-label').map(i => i.text())
    expect(labels.some(l => l.includes('/btw'))).toBe(true)
  })

  it('selecting a command mid-text replaces only the typed token', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = 'hello world'
    await wrapper.vm.$nextTick()
    wrapper.vm.inputText = '/hello world'
    await wrapper.vm.$nextTick()

    await wrapper.find('.chat-textarea').trigger('focus')
    const ta = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
    ta.setSelectionRange(1, 1)
    document.dispatchEvent(new Event('selectionchange'))
    await wrapper.vm.$nextTick()

    await wrapper.findAll('.completion-item')[0].trigger('mousedown')
    await flushPromises()
    await wrapper.vm.$nextTick()
    // "/" → "/btw ", the trailing "hello world" preserved.
    expect(wrapper.vm.inputText).toBe('/btw hello world')
    expect(wrapper.vm.showCommandMenu).toBe(false)
  })

  // ── @ file reference menu ──
  it('@ opens the file menu listing current-dir entries', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [
      { name: 'main.ts', type: 'file' },
      { name: 'sub', type: 'dir' },
    ] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)
    const items = wrapper.findAll('.completion-item')
    // Directories are listed too (every entry type is offered).
    expect(items).toHaveLength(2)
    expect(items.map(i => i.find('.completion-label').text())).toEqual(['main.ts', 'sub'])
    expect(items[0].find('.completion-source').text()).toBe('Current dir')
    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('@ menu lists directories from the current dir and attaches them as dirs', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = ''
    store.state.dirEntries = [{ name: 'only-dir', type: 'dir' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)
    const items = wrapper.findAll('.completion-item')
    expect(items).toHaveLength(1)
    expect(items[0].find('.completion-label').text()).toBe('only-dir')

    await items[0].trigger('mousedown')
    await flushPromises()
    await wrapper.vm.$nextTick()
    // A directory must travel with isDir=true so the backend takes its dir path.
    expect(wrapper.emitted('add-attached')![0]).toEqual(['only-dir', true])
    store.state.dirEntries = [] as any
  })

  it('@ menu lists image-typed entries from the current dir', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'assets'
    store.state.dirEntries = [
      { name: 'logo.png', type: 'image' },
      { name: 'manual.pdf', type: 'image' },
    ] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    const labels = wrapper.findAll('.completion-label').map(i => i.text())
    expect(labels).toEqual(['logo.png', 'manual.pdf'])
    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('@ menu closes when the textarea loses focus, like the slash menu', async () => {
    // Regression: onTextareaBlur used to close only the command menu, so the @
    // menu stayed hovering after a blank click or a tab switch.
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)

    await wrapper.find('.chat-textarea').trigger('blur')
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)

    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('a stray document selectionchange after blur must not reopen the @ menu', async () => {
    // selectionchange is document-level: clicking chat message text to select a
    // word fires it. Refreshing then reopened the menu the blur had just closed,
    // which read as "clicking blank space does not close the menu".
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)

    // Blur closes it (as an outside click would).
    await wrapper.find('.chat-textarea').trigger('blur')
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)

    // A document-level selectionchange (text selected elsewhere) must not reopen.
    document.dispatchEvent(new Event('selectionchange'))
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)

    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('a stray document selectionchange after blur must not reopen the slash menu', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showCommandMenu).toBe(true)

    await wrapper.find('.chat-textarea').trigger('blur')
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showCommandMenu).toBe(false)

    document.dispatchEvent(new Event('selectionchange'))
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showCommandMenu).toBe(false)
  })

  it('blur closes both completion menus together', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()

    // Slash menu open
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showCommandMenu).toBe(true)
    await wrapper.find('.chat-textarea').trigger('blur')
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showCommandMenu).toBe(false)

    // @ menu open
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)
    await wrapper.find('.chat-textarea').trigger('blur')
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)

    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('@ menu fuzzy-filters by basename', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = ''
    store.state.dirEntries = [
      { name: 'main.ts', type: 'file' },
      { name: 'other.ts', type: 'file' },
    ] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@main'
    await wrapper.vm.$nextTick()
    const items = wrapper.findAll('.completion-item')
    expect(items).toHaveLength(1)
    expect(items[0].find('.completion-label').text()).toBe('main.ts')
    store.state.dirEntries = [] as any
  })

  it('@ menu merges ranked project-wide hits from the server', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = ''
    store.state.dirEntries = [] as any

    const apiGetMock = apiGet as ReturnType<typeof vi.fn>
    apiGetMock.mockImplementation((url: string) =>
      url.startsWith('/api/dir/search/top')
        ? Promise.resolve({
            items: [
              { name: 'ChatInputBar.vue', path: 'web/src/components/chat/ChatInputBar.vue', type: 'file' },
              { name: 'chat', path: 'web/src/components/chat', type: 'dir' },
            ],
            total: 2,
          })
        : Promise.resolve(undefined),
    )

    const wrapper = mountBar()
    // The late result refresh is gated on focus (a dismissed menu must not
    // resurrect), so the textarea has to own focus like it does while typing.
    await wrapper.find('.chat-textarea').trigger('focus')
    wrapper.vm.inputText = '@chat'
    await wrapper.vm.$nextTick()

    // Nothing local matches, so the popup only opens once the async hits land.
    // The search itself is debounced (250ms in useAtFileSearch), so the wait
    // budget has to clear that debounce with room for a loaded worker — the
    // default 1s leaves too little headroom and made this case flake when the
    // suite runs in parallel.
    await vi.waitFor(() => {
      expect(wrapper.findAll('.completion-label').map(i => i.text())).toContain('ChatInputBar.vue')
    }, { timeout: 5000 })

    const rows = wrapper.findAll('.completion-item')
    const fileRow = rows.find(r => r.find('.completion-label').text() === 'ChatInputBar.vue')!
    expect(fileRow.find('.completion-source').text()).toBe('Global')
    // The directory column disambiguates hits from the same basename.
    expect(fileRow.find('.completion-desc').text()).toBe('web/src/components/chat')

    // A directory hit must reach the attach handler with isDir=true.
    const dirRow = rows.find(r => r.find('.completion-label').text() === 'chat')!
    await dirRow.trigger('mousedown')
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('add-attached')![0]).toEqual(['web/src/components/chat', true])

    apiGetMock.mockReset()
    apiGetMock.mockResolvedValue(undefined)
  })

  it('@ menu does not trigger for an email-like @', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = 'a@b'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)
  })

  it('@ menu opens mid-sentence right after CJK text', async () => {
    // Chinese has no word separators, so requiring whitespace before "@" made
    // the menu look like it only worked at the head of the input.
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '看看这个@main'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)
    const items = wrapper.findAll('.completion-item')
    expect(items).toHaveLength(1)
    expect(items[0].find('.completion-label').text()).toBe('main.ts')

    // Selecting replaces only the trigger, keeping the leading Chinese prose.
    await items[0].trigger('mousedown')
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('add-attached')![0]).toEqual(['src/main.ts', false])
    expect(wrapper.vm.inputText).toBe('看看这个')

    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('selecting an @ candidate emits add-attached and removes the query', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = 'look @main'
    await wrapper.vm.$nextTick()
    await wrapper.findAll('.completion-item')[0].trigger('mousedown')
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('add-attached')).toBeTruthy()
    expect(wrapper.emitted('add-attached')![0]).toEqual(['src/main.ts', false])
    // the "@main" trigger is removed; surrounding text is preserved
    expect(wrapper.vm.inputText).toBe('look ')
    // the menu stays open for multi-select (browse mode)
    expect(wrapper.vm.showFileMenu).toBe(true)
    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('in a group session the @ menu lists members first and adds a card (no raw tag)', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = ''
    store.state.dirEntries = [] as any
    const wrapper = mountBar({
      isGroupSession: true,
      groupMembers: [
        { id: 'm-a', name: 'Alice', disabled: false },
        { id: 'm-b', name: 'Bob', disabled: false },
        { id: 'm-gone', name: 'Gone', disabled: true },
      ],
    })
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)
    const labels = wrapper.findAll('.completion-item .completion-label').map(i => i.text())
    // Speaking members are listed; the disabled member is not.
    expect(labels).toEqual(['Alice', 'Bob'])

    await wrapper.findAll('.completion-item')[1].trigger('mousedown')
    await wrapper.vm.$nextTick()
    // The pick ADDS A CARD (member row id carried in the payload) and leaves the
    // textarea alone — the raw protocol tag must never appear in the input.
    expect(wrapper.emitted('add-mention')![0]).toEqual([
      { memberId: 'm-b', name: 'Bob', agentId: '', memberAvatar: '', backend: '' },
    ])
    expect(wrapper.vm.inputText).toBe('')
    expect(wrapper.vm.inputText).not.toContain('cb-schedule')
    // Selecting a member is not an attachment.
    expect(wrapper.emitted('add-attached')).toBeFalsy()
    // A member pick is a one-shot insertion: the menu must CLOSE (a file pick
    // keeps it open to browse). Without this the sticky re-arm would re-open the
    // roster on the next refresh.
    expect(wrapper.vm.showFileMenu).toBe(false)
  })

  it('renders a staged member card in the attachment strip', async () => {
    const wrapper = mountBar({
      isGroupSession: true,
      mentions: [{ id: 'mt-1', memberId: 'm-a', name: 'Alice', agentId: 'a-1', backend: 'claude', note: '' }],
    })
    await wrapper.vm.$nextTick()
    const card = wrapper.find('.mention-card')
    expect(card.exists()).toBe(true)
    expect(card.find('.mention-card-name').text()).toBe('Alice')
  })

  it('marks a member card with a private note and emits remove', async () => {
    const wrapper = mountBar({
      isGroupSession: true,
      mentions: [{ id: 'mt-1', memberId: 'm-a', name: 'Alice', note: '机密' }],
    })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.mention-card').classes()).toContain('is-private')
    await wrapper.find('.mention-card-close').trigger('click')
    expect(wrapper.emitted('remove-mention')![0]).toEqual(['mt-1'])
  })

  it('a member card alone counts as input content (send button not in quick-menu mode)', async () => {
    const wrapper = mountBar({
      isGroupSession: true,
      mentions: [{ id: 'mt-1', memberId: 'm-a', name: 'Alice', note: '' }],
    })
    await wrapper.vm.$nextTick()
    expect((wrapper.vm as any).hasInputContent).toBeTruthy()
  })

  it('has no concurrency switch in the action bar (it lives in the session-info bar / settings sheet)', async () => {
    // The switch was briefly an action-bar button; it now belongs to the
    // session-info bar chip (see the "free-mode concurrency chip" suite) and the
    // group configuration sheet. Guard against the action-bar button creeping
    // back — the action bar is for per-turn actions, not group settings.
    const wrapper = mountBar({ isGroupSession: true })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-action="toggle-parallel"]').exists()).toBe(false)
  })

  it('shows the group-settings button only in a group session', async () => {
    const group = mountBar({ isGroupSession: true })
    await group.vm.$nextTick()
    expect(group.find('[data-action="group-settings"]').exists()).toBe(true)

    const single = mountBar({ isGroupSession: false })
    await single.vm.$nextTick()
    expect(single.find('[data-action="group-settings"]').exists()).toBe(false)
  })

  it('emits open-group-settings when the group-settings button is clicked', async () => {
    const wrapper = mountBar({ isGroupSession: true })
    await wrapper.vm.$nextTick()
    await wrapper.find('[data-action="group-settings"]').trigger('click')
    expect(wrapper.emitted('open-group-settings')).toBeTruthy()
  })

  it('carries the member avatar/backend into the @ menu items', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = ''
    store.state.dirEntries = [] as any
    const wrapper = mountBar({
      isGroupSession: true,
      groupMembers: [{ id: 'm-a', name: 'Alice', disabled: false, agentId: 'a-1', backend: 'claude' }],
    })
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    const items = (wrapper.vm as any).fileMenuItems as any[]
    const member = items.find(i => i.isMember)
    expect(member.memberBackend).toBe('claude')
    // getAgentAvatar is mocked to '' here, so the built-in backend icon shows.
    expect(member.memberAvatar).toBe('')
  })

  it('carries the real agent name into the @ menu item for an auto-named member', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = ''
    store.state.dirEntries = [] as any
    const wrapper = mountBar({
      isGroupSession: true,
      groupMembers: [{ id: 'm-a', name: 'Alice', disabled: false, agentId: 'a-1', agentName: 'Claude', backend: 'claude' }],
    })
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    const items = (wrapper.vm as any).fileMenuItems as any[]
    const member = items.find(i => i.isMember)
    expect(member.memberAgentName).toBe('Claude')
  })

  it('prefers the member avatar over the agent avatar, so same-agent members stay distinct', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = ''
    store.state.dirEntries = [] as any
    const wrapper = mountBar({
      isGroupSession: true,
      groupMembers: [
        { id: 'm-a', name: 'Alice', disabled: false, agentId: 'a-1', avatar: 'MEMBER_A', backend: 'claude' },
        { id: 'm-b', name: 'Alicia', disabled: false, agentId: 'a-1', avatar: 'MEMBER_B', backend: 'claude' },
      ],
    })
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    const items = (wrapper.vm as any).fileMenuItems as any[]
    const members = items.filter(i => i.isMember)
    expect(members).toHaveLength(2)
    // Same underlying agent, but each candidate carries its OWN member avatar.
    expect(members[0].memberAgentId).toBe('a-1')
    expect(members[1].memberAgentId).toBe('a-1')
    expect(members[0].memberAvatar).toBe('MEMBER_A')
    expect(members[1].memberAvatar).toBe('MEMBER_B')
  })

  it('does not list members in the @ menu outside a group session', async () => {
    const wrapper = mountBar({
      groupMembers: [{ id: 'm-a', name: 'Alice', disabled: false }],
    })
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)
  })

  it('Esc dismisses the @ menu and it stays closed while the query continues', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@main'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)
    await wrapper.find('.chat-textarea').trigger('keydown', { key: 'Escape' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)
    // typing more within the same query must not reopen it
    wrapper.vm.inputText = '@mainx'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)
    store.state.dirEntries = [] as any
  })

  it('an unmatched @ query closes the menu but keeps the text', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@zzz'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)
    expect(wrapper.vm.inputText).toBe('@zzz')
    store.state.dirEntries = [] as any
  })

  it('an already-attached file is filtered out of the @ menu', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar({ attachedFiles: [{ path: 'src/main.ts' }] })
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)
    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('@ menu merges recent-open and recent-share sources with source labels', async () => {
    mockRecentFileEntries.value = [{ path: 'lib/opened.go', accessedAt: 1 }]
    mockRecentShares.value = [{ name: 'shared.txt', path: '.clawbench/share-in/shared.txt' }]
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    const items = wrapper.findAll('.completion-item')
    const labels = items.map(i => i.find('.completion-label').text())
    expect(labels).toContain('opened.go')
    expect(labels).toContain('shared.txt')
    // source labels distinguish the two origins
    const sources = items.map(i => i.find('.completion-source').text())
    expect(sources).toContain('Recent')
    expect(sources).toContain('Shared')
    mockRecentFileEntries.value = []
    mockRecentShares.value = []
  })

  it('@ menu fetches share/upload sources on first open', async () => {
    mockFetchRecentShares.mockClear()
    mockFetchRecentUploads.mockClear()
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(mockFetchRecentShares).toHaveBeenCalled()
    expect(mockFetchRecentUploads).toHaveBeenCalled()
  })

  it('@ menu appears once async share/upload sources resolve with no local files', async () => {
    // Nothing in the current dir and no local history: the only candidates come
    // from the remote share source, which resolves after the first refresh.
    mockRecentShares.value = [{ name: 'late.txt', path: '.clawbench/share-in/late.txt' }]
    mockFetchRecentShares.mockImplementation(async () => { /* resolves immediately */ })
    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)
    const labels = wrapper.findAll('.completion-label').map(i => i.text())
    expect(labels).toContain('late.txt')
    mockRecentShares.value = []
  })

  it('a late share/upload resolve must not resurrect the @ menu after blur', async () => {
    // The first @ of the component's life starts the share/upload fetch. If the
    // user blurs before it resolves, the late fileMenu.refresh() used to reopen
    // the popup they had already dismissed.
    let resolveFetch: () => void = () => {}
    const gate = new Promise<void>(r => { resolveFetch = r })
    mockRecentShares.value = [{ name: 'late.txt', path: '.clawbench/share-in/late.txt' }]
    mockFetchRecentShares.mockImplementation(() => gate)
    mockFetchRecentUploads.mockImplementation(() => gate)

    const wrapper = mountBar()
    wrapper.vm.inputText = '@'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)

    // User clicks away -> blur closes the menu while the fetch is still pending.
    await wrapper.find('.chat-textarea').trigger('blur')
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)

    // The fetch now resolves; the dismissed menu must stay closed.
    resolveFetch()
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)

    mockRecentShares.value = []
    mockFetchRecentShares.mockImplementation(async () => {})
    mockFetchRecentUploads.mockImplementation(async () => {})
  })

  it('@ menu browse mode ends when the user types plain text', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    wrapper.vm.inputText = '@main'
    await wrapper.vm.$nextTick()
    await wrapper.findAll('.completion-item')[0].trigger('mousedown')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)

    // Typing a real message must dismiss the browse-mode menu.
    wrapper.vm.inputText = 'hello world'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(false)
    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('opening the slash menu closes the @ menu (no overlapping popups)', async () => {
    const { store } = await import('@/stores/app.ts')
    store.state.currentDir = 'src'
    store.state.dirEntries = [{ name: 'main.ts', type: 'file' }] as any
    const wrapper = mountBar()
    // Enter @ browse mode via a select, then type a slash command.
    wrapper.vm.inputText = '@main'
    await wrapper.vm.$nextTick()
    await wrapper.findAll('.completion-item')[0].trigger('mousedown')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showFileMenu).toBe(true)

    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showCommandMenu).toBe(true)
    expect(wrapper.vm.showFileMenu).toBe(false)
    store.state.dirEntries = [] as any
    store.state.currentDir = ''
  })

  it('Enter confirms the pre-selected first command item when menu opens', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    // First item is pre-selected at index 0 (ClawBench built-ins come first);
    // Enter should confirm it
    await wrapper.find('.chat-textarea').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('/btw ')
    expect(wrapper.vm.showCommandMenu).toBe(false)
  })

  it('Tab confirms the pre-selected first command item when menu opens', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    // First item is pre-selected at index 0; Tab should confirm it
    await wrapper.find('.chat-textarea').trigger('keydown', { key: 'Tab' })
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('/btw ')
    expect(wrapper.vm.showCommandMenu).toBe(false)
  })

  it('Enter confirms an agent command when it is selected', async () => {
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = [{ name: 'help', description: 'Show help', inputHint: '' }]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/help'
    await wrapper.vm.$nextTick()
    // Only the agent /help matches the query
    await wrapper.find('.chat-textarea').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('/help ')
    expect(wrapper.vm.showCommandMenu).toBe(false)
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  it('ArrowUp from pre-selected first command item wraps to last item', async () => {
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    // First item pre-selected at index 0; ArrowUp wraps to last
    await wrapper.find('.chat-textarea').trigger('keydown', { key: 'ArrowUp' })
    await flushPromises()
    await wrapper.vm.$nextTick()
    // Wraps to the LAST built-in. Derived from the candidate list rather than a
    // literal so adding a built-in command does not silently break this test.
    expect(wrapper.vm.commandMenuIndex).toBe(wrapper.vm.commandMenuItems.length - 1)
  })

  it('keyboard nav scrolls highlighted command item into view even when menu is teleported', async () => {
    // Production PopupMenu Teleports the slot to <body>, so menu items are NOT
    // descendants of the component root — the scroll watcher must query from
    // document instead of rootRef (regression: scrollbar didn't follow highlight).
    //
    // Only one ClawBench built-in (/btw) is left and the menu always
    // pre-selects index 0, so highlighting index 1 needs an agent command too.
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = [{ name: 'help', description: 'Show help', inputHint: '' }]
    const qs = vi.spyOn(document, 'querySelector')
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('.completion-item').length).toBeGreaterThan(1)
    qs.mockClear()
    // First item is pre-selected at index 0; ArrowDown moves to index 1
    await wrapper.find('.chat-textarea').trigger('keydown', { key: 'ArrowDown' })
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(qs).toHaveBeenCalledWith('[data-completion-idx="1"]')
    qs.mockRestore()
    wrapper.unmount()
    mockAvailableCommands.value = []
    mockSupportsACP.mockReturnValue(false)
  })

  // The built-in agent has no ACP channel to advertise commands, so "/compact"
  // has to come from the frontend's own list — without it the menu showed only
  // /btw and the command the engine supports could not be discovered.
  it('offers /compact in the slash menu for the built-in agent', async () => {
    mockIsBuiltin.mockReturnValue(true)
    mockSupportsACP.mockReturnValue(false)
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    try {
      const labels = wrapper.findAll('.completion-item').map(i => i.find('.completion-label').text())
      expect(labels.some(l => l === '/compact')).toBe(true)
    } finally {
      wrapper.unmount()
      mockIsBuiltin.mockReturnValue(false)
    }
  })

  // An ACP agent advertises its own /compact: seeding ours would shadow the
  // agent's copy (which may handle arguments differently).
  it('does not seed /compact for an ACP agent', async () => {
    mockIsBuiltin.mockReturnValue(false)
    mockSupportsACP.mockReturnValue(true)
    mockAvailableCommands.value = []
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    try {
      const labels = wrapper.findAll('.completion-item').map(i => i.find('.completion-label').text())
      expect(labels.some(l => l === '/compact')).toBe(false)
    } finally {
      wrapper.unmount()
      mockAvailableCommands.value = []
      mockSupportsACP.mockReturnValue(false)
    }
  })

  it('command menu dedupes agent commands that differ only by slash prefix', async () => {
    mockSupportsACP.mockReturnValue(true)
    // Same skill reported slashless by CodeBuddy ACP and slash-prefixed by the
    // pre-scan ("mmx-cli" vs "/mmx-cli"). Only one menu entry may render, with
    // exactly one leading slash — otherwise the user sees a "//mmx-cli".
    mockAvailableCommands.value = [
      { name: 'mmx-cli', description: 'MMX CLI', inputHint: '' },
      { name: '/mmx-cli', description: 'MMX CLI (pre-scan)', inputHint: '' },
      { name: '/buddy-sings', description: 'Buddy sings', inputHint: '' },
    ]
    const wrapper = mountBar()
    wrapper.vm.inputText = '/'
    await wrapper.vm.$nextTick()
    // Unmount even if an assertion below fails: a leaked component keeps its
    // watchers and mocks alive and corrupts the tests that follow.
    try {
      const items = wrapper.findAll('.completion-item')
      // All ClawBench built-ins + the 2 deduped agent commands (mmx-cli is
      // reported twice and must collapse to one entry). Derived from the
      // rendered candidate count so adding a built-in does not break this.
      const builtinCount = wrapper.vm.clawbenchCommands.length
      expect(items).toHaveLength(builtinCount + 2)
      const labels = items.map(i => i.find('.completion-label').text())
      expect(labels.some(l => l.startsWith('//'))).toBe(false)
      expect(labels.some(l => l.startsWith('/mmx-cli'))).toBe(true)
      expect(labels.some(l => l.startsWith('/buddy-sings'))).toBe(true)
    } finally {
      wrapper.unmount()
      mockAvailableCommands.value = []
      mockSupportsACP.mockReturnValue(false)
    }
  })

  it('clicking send again with empty input toggles the quick menu closed', async () => {
    const wrapper = mountBar()
    await wrapper.find('.chat-send-btn').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showQuickMenu).toBe(true)
    await wrapper.find('.chat-send-btn').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showQuickMenu).toBe(false)
    expect(wrapper.emitted('send')).toBeFalsy()
  })

  describe('session info bar (group gating)', () => {
    it('renders the model/mode/usage info bar for a normal session', () => {
      const wrapper = mountBar({ currentModelName: 'gpt-5', currentAgentId: 'agent1' })
      expect(wrapper.find('.chat-session-info').exists()).toBe(true)
      wrapper.unmount()
    })

    it('renders ONLY the group switches in the info bar for a group session', () => {
      // Model / mode / context-usage are per-agent settings with no owner on a
      // multi-agent timeline, so they stay hidden. The group-level auto-cruise
      // and auto-approve switches DO show (a second entry point to the same
      // switches as the group settings sheet).
      const wrapper = mountBar({ currentModelName: 'gpt-5', currentAgentId: 'agent1', isGroupSession: true })
      const bar = wrapper.find('.chat-session-info')
      expect(bar.exists()).toBe(true)
      // The two group switches are present.
      expect(bar.find('.session-info-cruise').exists()).toBe(true)
      expect(bar.find('.session-info-approve').exists()).toBe(true)
      // The per-agent chips are absent.
      expect(bar.find('.session-info-model').exists()).toBe(false)
      expect(bar.find('.session-info-mode').exists()).toBe(false)
      expect(bar.find('.session-info-usage').exists()).toBe(false)
      wrapper.unmount()
    })
  })

  // The sync button is gated on the AGENT's ACP command (supportsACP), not on a
  // session-level transport: an agent without a command can never have an ACP
  // session to re-establish.
  describe('ACP sync button', () => {
    afterEach(() => {
      mockSupportsACP.mockReturnValue(false)
    })

    it('shows sync button for an ACP agent and emits sync-acp-session', async () => {
      mockSupportsACP.mockReturnValue(true)
      const wrapper = mountBar({
        currentAgentId: 'agent1',
        currentSessionId: 'sid-1',
        currentSessionRunning: false,
        acpSyncing: false,
        messages: [{ id: 1, role: 'user', content: 'hi' }],
      })
      const btn = wrapper.find('.chat-action-btn.acp-sync-btn')
      expect(btn.exists()).toBe(true)
      await btn.trigger('click')
      expect(wrapper.emitted('sync-acp-session')).toBeTruthy()
      wrapper.unmount()
    })

    it('hides sync button for a non-ACP agent', () => {
      mockSupportsACP.mockReturnValue(false)
      const wrapper = mountBar({
        currentAgentId: 'agent1',
        currentSessionId: 'sid-1',
        currentSessionRunning: false,
        acpSyncing: false,
      })
      expect(wrapper.find('.chat-action-btn.acp-sync-btn').exists()).toBe(false)
      wrapper.unmount()
    })

    it('hides sync button in a group session', () => {
      // Syncing re-establishes ONE agent's ACP session; a group has several, so
      // the button is suppressed even for an ACP agent.
      mockSupportsACP.mockReturnValue(true)
      const wrapper = mountBar({
        currentAgentId: 'agent1',
        currentSessionId: 'sid-1',
        currentSessionRunning: false,
        acpSyncing: false,
        messages: [{ id: 1, role: 'user', content: 'hi' }],
        isGroupSession: true,
      })
      expect(wrapper.find('.chat-action-btn.acp-sync-btn').exists()).toBe(false)
      wrapper.unmount()
    })

    it('disables sync button for an empty session (no ACP session)', () => {
      mockSupportsACP.mockReturnValue(true)
      const wrapper = mountBar({
        currentAgentId: 'agent1',
        currentSessionId: 'sid-1',
        currentSessionRunning: false,
        acpSyncing: false,
        messages: [],
      })
      const btn = wrapper.find('.chat-action-btn.acp-sync-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.classes()).toContain('disabled')
      expect((btn.element as HTMLButtonElement).disabled).toBe(true)
      wrapper.unmount()
    })

    it('disables sync button while the current session is running', () => {
      mockSupportsACP.mockReturnValue(true)
      const wrapper = mountBar({
        currentAgentId: 'agent1',
        currentSessionId: 'sid-1',
        currentSessionRunning: true,
        acpSyncing: false,
        messages: [{ id: 1, role: 'user', content: 'hi' }],
      })
      const btn = wrapper.find('.chat-action-btn.acp-sync-btn')
      expect(btn.classes()).toContain('disabled')
      expect((btn.element as HTMLButtonElement).disabled).toBe(true)
      wrapper.unmount()
    })

    it('does not emit sync-acp-session when disabled (empty session)', async () => {
      mockSupportsACP.mockReturnValue(true)
      const wrapper = mountBar({
        currentAgentId: 'agent1',
        currentSessionId: 'sid-1',
        currentSessionRunning: false,
        acpSyncing: false,
        messages: [],
      })
      const btn = wrapper.find('.chat-action-btn.acp-sync-btn')
      await btn.trigger('click')
      expect(wrapper.emitted('sync-acp-session')).toBeFalsy()
      wrapper.unmount()
    })

    it('shows a loading indicator on the sync button while syncing', async () => {
      mockSupportsACP.mockReturnValue(true)
      const wrapper = mountBar({
        currentAgentId: 'agent1',
        currentSessionId: 'sid-1',
        currentSessionRunning: false,
        acpSyncing: true,
        messages: [{ id: 1, role: 'user', content: 'hi' }],
      })
      const btn = wrapper.find('.chat-action-btn.acp-sync-btn')
      expect(btn.exists()).toBe(true)
      // During sync the button shows a spinner instead of the sync icon.
      expect(btn.find('.li-spinner').exists()).toBe(true)
      wrapper.unmount()
    })
  })

  // 思考强度的小标签：放在模式后面、无人值守前面，点它开抽屉的「思考」页签。
  describe('thinking effort chip', () => {
    afterEach(() => {
      mockCurrentThinkingEffort.value = ''
      mockAvailableThinkingEfforts.value = []
      mockDrawerOpen.mockClear()
    })

    it('sits between the mode chip and the cruise chip', () => {
      mockCurrentThinkingEffort.value = 'high'
      mockAvailableThinkingEfforts.value = [{ id: 'high', name: 'High', level: 'high' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4', currentAgentId: 'claude' })
      const bar = wrapper.find('.chat-session-info')
      const order = Array.from(bar.element.children).map(el => el.className)
      const modeAt = order.findIndex(c => c.includes('session-info-mode'))
      const effortAt = order.findIndex(c => c.includes('session-info-effort'))
      const cruiseAt = order.findIndex(c => c.includes('session-info-cruise'))
      expect(effortAt).toBeGreaterThan(modeAt)
      expect(effortAt).toBeLessThan(cruiseAt)
      wrapper.unmount()
    })

    it('names the level in the UI language, not by the agent id', () => {
      mockCurrentThinkingEffort.value = 'xhigh'
      mockAvailableThinkingEfforts.value = [{ id: 'xhigh', name: 'XHigh', level: 'xhigh' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4', currentAgentId: 'claude' })
      const chip = wrapper.find('.session-info-effort')
      expect(chip.exists()).toBe(true)
      expect(chip.text()).not.toContain('XHigh')
      wrapper.unmount()
    })

    it('opens the thinking tab of the session settings drawer', async () => {
      mockCurrentThinkingEffort.value = 'high'
      mockAvailableThinkingEfforts.value = [{ id: 'high', name: 'High', level: 'high' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4', currentAgentId: 'claude' })
      await wrapper.find('.session-info-effort').trigger('click')
      expect(mockDrawerOpen).toHaveBeenCalled()
      expect(wrapper.findComponent({ name: 'SessionDrawer' }).props('initialTab')).toBe('thinking')
      wrapper.unmount()
    })

    it('stays hidden when the agent offers no levels and nothing is selected', () => {
      // 一个只有模型、没有强度选择的专家：这个标签不该凭空出现。
      const wrapper = mountBar({ currentModelName: 'gpt-4', currentAgentId: 'kimi' })
      expect(wrapper.find('.session-info-effort').exists()).toBe(false)
      wrapper.unmount()
    })

    it('is hidden for a group session, like the other per-agent chips', () => {
      mockCurrentThinkingEffort.value = 'high'
      mockAvailableThinkingEfforts.value = [{ id: 'high', name: 'High', level: 'high' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4', currentAgentId: 'claude', isGroupSession: true })
      expect(wrapper.find('.session-info-effort').exists()).toBe(false)
      wrapper.unmount()
    })
  })

  describe('mode chip click and long-press', () => {
    let wrapper: ReturnType<typeof mountBar>

    beforeEach(() => {
      mockAutoApprove.value = false
      mockToggleAutoApprove.mockReset()
      mockSupportsACP.mockReturnValue(true)
      mockAvailableModes.value = [{ name: 'code', description: 'Code mode' }]
      wrapper = mountBar({ currentModelName: 'gpt-4', currentAgentId: 'claude' })
    })

    afterEach(() => {
      mockSupportsACP.mockReturnValue(false)
    })

    it('clicking mode chip opens settings drawer', async () => {
      const modeChip = wrapper.find('.session-info-mode')
      expect(modeChip.exists()).toBe(true)
      // Normal click (no long-press) should open settings drawer
      await modeChip.trigger('click')
      expect(mockDrawerOpen).toHaveBeenCalled()
    })

    it('mousedown + mouseup (short press) opens settings drawer', async () => {
      vi.useFakeTimers()
      const modeChip = wrapper.find('.session-info-mode')
      await modeChip.trigger('mousedown')
      await modeChip.trigger('mouseup')
      vi.advanceTimersByTime(600)
      // Short press should not toggle auto-approve
      expect(mockToggleAutoApprove).not.toHaveBeenCalled()
      vi.useRealTimers()
    })

    it('long-press on mode chip toggles auto-approve', async () => {
      vi.useFakeTimers()
      const modeChip = wrapper.find('.session-info-mode')
      await modeChip.trigger('mousedown')
      vi.advanceTimersByTime(600)
      await modeChip.trigger('mouseup')
      expect(mockToggleAutoApprove).toHaveBeenCalledWith(true)
      vi.useRealTimers()
    })

    it('long-press toggles auto-approve off when already enabled', async () => {
      mockAutoApprove.value = true
      vi.useFakeTimers()
      const modeChip = wrapper.find('.session-info-mode')
      await modeChip.trigger('mousedown')
      vi.advanceTimersByTime(600)
      await modeChip.trigger('mouseup')
      expect(mockToggleAutoApprove).toHaveBeenCalledWith(false)
      vi.useRealTimers()
    })
  })

  describe('auto-cruise chip', () => {
    beforeEach(() => {
      mockCruise.value = false
      mockToggleCruise.mockReset()
      mockAutoApprove.value = false
      mockToggleAutoApprove.mockReset()
    })

    it('renders the cruise chip in the single-chat session info bar', () => {
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      expect(wrapper.find('.session-info-cruise').exists()).toBe(true)
      // OFF reads "Interactive", never "Unattended": the chip is a mode state, and
      // showing the switch's name while it is off reads as "this session is
      // unattended" (same wording as the workflow run panel's mode chip).
      expect(wrapper.find('.session-info-cruise').text()).toContain('Interactive')
      expect(wrapper.find('.session-info-cruise').text()).not.toContain('Auto-cruise')
      wrapper.unmount()
    })

    it('toggles cruise on click', async () => {
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-cruise').trigger('click')
      expect(mockToggleCruise).toHaveBeenCalledWith(true)
      wrapper.unmount()
    })

    it('labels the chip "Cruising" and highlights it when on', () => {
      mockCruise.value = true
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      const chip = wrapper.find('.session-info-cruise')
      expect(chip.text()).toContain('Cruising')
      expect(chip.classes()).toContain('session-info-cruise-on')
      wrapper.unmount()
    })

    it('renders the group cruise chip and emits toggle-group-cruise on click', async () => {
      const wrapper = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupCruise: false })
      const chip = wrapper.find('.session-info-cruise')
      expect(chip.exists()).toBe(true)
      expect(chip.text()).toContain('Interactive')
      await chip.trigger('click')
      // The group's cruise is owned by App (PATCH + roster refresh), so the
      // component emits the desired next value rather than calling toggleCruise.
      expect(wrapper.emitted('toggle-group-cruise')).toBeTruthy()
      expect(wrapper.emitted('toggle-group-cruise')![0]).toEqual([true])
      wrapper.unmount()
    })

    it('gives the group cruise chip a mode-aware hint, not the single-chat one', () => {
      // The group rule differs by mode (host alone vs. half the members), so the
      // chip must NOT reuse chat.cruise.hint (single-chat wording).
      const host = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'host' })
      expect(host.find('.session-info-cruise').attributes('title')).toContain('host confirms')
      host.unmount()
      const free = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'free' })
      expect(free.find('.session-info-cruise').attributes('title')).toContain('half the members')
      free.unmount()
    })

    it('labels the group chip "Cruising" and highlights it when on', () => {
      const wrapper = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupCruise: true })
      const chip = wrapper.find('.session-info-cruise')
      expect(chip.text()).toContain('Cruising')
      expect(chip.classes()).toContain('session-info-cruise-on')
      wrapper.unmount()
    })

    it('renders the group auto-approve chip and toggles via the shared handler', async () => {
      const wrapper = mountBar({ currentModelName: 'gpt-4', isGroupSession: true })
      const chip = wrapper.find('.session-info-approve')
      expect(chip.exists()).toBe(true)
      await chip.trigger('click')
      // Group auto-approve goes through the shared session-identity toggle
      // (backend fans the flag out to every member row).
      expect(mockToggleAutoApprove).toHaveBeenCalledWith(true)
      wrapper.unmount()
    })
  })

  describe('free-mode concurrency chip', () => {
    it('renders only in free mode, and never for a single chat', () => {
      const host = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'host' })
      expect(host.find('.session-info-parallel').exists()).toBe(false)
      host.unmount()

      const single = mountBar({ currentModelName: 'gpt-4' })
      expect(single.find('.session-info-parallel').exists()).toBe(false)
      single.unmount()

      const free = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'free' })
      expect(free.find('.session-info-parallel').exists()).toBe(true)
      expect(free.find('.session-info-parallel').text()).toContain('Run concurrently')
      free.unmount()
    })

    it('emits toggle-group-parallel with the inverted value on click', async () => {
      const off = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'free', groupParallelDefault: false })
      await off.find('.session-info-parallel').trigger('click')
      expect(off.emitted('toggle-group-parallel')![0]).toEqual([true])
      off.unmount()

      // The chip is server-authoritative: clicking an ON chip must emit false,
      // not toggle a local ref (App owns the PATCH).
      const on = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'free', groupParallelDefault: true })
      await on.find('.session-info-parallel').trigger('click')
      expect(on.emitted('toggle-group-parallel')![0]).toEqual([false])
      on.unmount()
    })

    it('shows an enabling / disabling toast, matching the direction of the click', async () => {
      // Both directions are asserted: a single direction would pass even if the
      // handler hard-coded one message (e.g. always "enabled").
      mockToastShow.mockReset()

      const off = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'free', groupParallelDefault: false })
      await off.find('.session-info-parallel').trigger('click')
      expect(mockToastShow).toHaveBeenCalledTimes(1)
      expect(mockToastShow.mock.calls[0][0]).toBe('Concurrent execution enabled')
      expect(mockToastShow.mock.calls[0][1]).toMatchObject({ type: 'success' })
      off.unmount()

      mockToastShow.mockReset()
      const on = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'free', groupParallelDefault: true })
      await on.find('.session-info-parallel').trigger('click')
      expect(mockToastShow).toHaveBeenCalledTimes(1)
      expect(mockToastShow.mock.calls[0][0]).toBe('Concurrent execution disabled')
      expect(mockToastShow.mock.calls[0][1]).toMatchObject({ type: 'info' })
      on.unmount()
    })

    it('highlights with the theme accent when on', () => {
      const wrapper = mountBar({ currentModelName: 'gpt-4', isGroupSession: true, groupMode: 'free', groupParallelDefault: true })
      expect(wrapper.find('.session-info-parallel').classes()).toContain('session-info-parallel-on')
      wrapper.unmount()
    })
  })

  describe('auto-approve highlight colour', () => {
    // jsdom has no CSS engine, so this is a source guard.
    //
    // Both auto-approve highlights (the single-chat mode chip and the group
    // chip) used to be a hard-coded #4caf50 / #388e3c green. That ignored every
    // theme in the app and made the chip clash with the accent-coloured cruise
    // chip next to it. They must now read the theme accent, like every other
    // active-mode highlight.
    it('uses the theme accent for both chips, never a fixed green', async () => {
      const mod = await import('../ChatInputBar.vue?raw')
      const source = String(mod.default)

      for (const cls of ['session-info-mode-auto', 'session-info-approve-on']) {
        const block = source.match(new RegExp(`\\.${cls}\\s*\\{([^}]*)\\}`))
        expect(block, `.${cls} must have its own rule`).toBeTruthy()
        expect(block![1]).toContain('var(--accent-color')
      }

      // Nothing in this component may reintroduce the hard-coded greens.
      expect(source).not.toMatch(/#4caf50/i)
      expect(source).not.toMatch(/#388e3c/i)
    })
  })

  describe('input history navigation', () => {
    const HISTORY = [
      { id: 1, role: 'user', content: 'first message' },
      { id: 2, role: 'assistant', content: 'reply 1' },
      { id: 3, role: 'user', content: 'second message' },
      { id: 4, role: 'user', content: '  padded message  ' },
    ]

    async function pressArrow(wrapper: ReturnType<typeof mountBar>, key: string) {
      await wrapper.find('.chat-textarea').trigger('keydown', { key })
      await flushPromises()
      await wrapper.vm.$nextTick()
    }

    it('skips delegate deliveries, approvals and resume notices without matching user text', async () => {
      const wrapper = mountBar({ currentSessionId: 'lead', messages: [
        { id: 1, role: 'user', content: 'first' },
        { id: 2, role: 'user', source: 'delegate', content: 'result' },
        { id: 3, role: 'user', content: '委派已继续' },
        { id: 4, role: 'user', source: 'delegate', content: '委派已继续' },
        { id: 5, role: 'user', source: 'delegate', content: 'approval' },
      ] })
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('委派已继续')
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('first')
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('委派已继续')
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('')
      wrapper.unmount()
    })

    it('ArrowUp walks history newest-first and ArrowDown walks back', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('padded message')
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('second message')
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('first message')
      // At the oldest entry, further ArrowUp stays put
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('first message')
      // ArrowDown walks back toward the newest
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('second message')
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('ArrowDown from the newest entry restores the original draft and stays there', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      wrapper.vm.inputText = 'draft in progress'
      await wrapper.vm.$nextTick()
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('padded message')
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('draft in progress')
      // A further ArrowDown must NOT clear the input — the draft stays put
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('draft in progress')
      // The next ArrowUp starts from the newest entry again
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('ArrowDown on fresh non-empty input does not clear it', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      wrapper.vm.inputText = 'typing'
      await wrapper.vm.$nextTick()
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('typing')
      wrapper.unmount()
    })

    it('ignores ArrowUp when there is no user history', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: [] })
      wrapper.vm.inputText = 'nothing before'
      await wrapper.vm.$nextTick()
      await pressArrow(wrapper, 'ArrowUp')
      // Text is untouched (no history to navigate)
      expect(wrapper.vm.inputText).toBe('nothing before')
      wrapper.unmount()
    })

    it('builds history from the messages array only (queued messages are not in it)', async () => {
      // The old test excluded rows carrying `pending`/`queued` flags. Those
      // fields no longer exist on a chat message: a queued message lives in the
      // queue store (useMessageQueue) and is never passed to ChatInputBar via
      // `messages`, so historyInputs has no queue filter at all — it is simply
      // every user row with text, newest first. Pin that source-of-truth
      // contract (and that assistant rows are skipped).
      const wrapper = mountBar({
        currentSessionId: 's1',
        messages: [
          { id: 1, role: 'user', content: 'confirmed message' },
          { id: 2, role: 'assistant', content: 'a reply' },
          { id: 3, role: 'user', content: 'later question' },
        ],
      })
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('later question')
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('confirmed message')
      wrapper.unmount()
    })

    it('clears input history navigation state after a send', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('padded message')
      // Simulate the send flow: clearInput is invoked by the parent after sending
      wrapper.vm.clearInput()
      await wrapper.vm.$nextTick()
      await pressArrow(wrapper, 'ArrowUp')
      // Navigation restarted from the newest history entry
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('does not navigate history while the command menu is open', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      // Open the command menu by typing / — menu keydown handles ArrowUp
      wrapper.vm.inputText = '/'
      await wrapper.vm.$nextTick()
      await pressArrow(wrapper, 'ArrowUp')
      // Input stays '/' (menu consumed the key, history did not run)
      expect(wrapper.vm.inputText).toBe('/')
      wrapper.unmount()
    })

    it('loading a history entry starting with a command does not pop the menu', async () => {
      const wrapper = mountBar({
        currentSessionId: 's1',
        messages: [{ id: 1, role: 'user', content: '/btw query' }],
      })
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('/btw query')
      expect(wrapper.vm.showCommandMenu).toBe(false)
      wrapper.unmount()
    })

    it('resets navigation state when switching sessions', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      await pressArrow(wrapper, 'ArrowUp')
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('second message')
      // Switch to another session — navigation must restart from its newest entry
      await wrapper.setProps({ currentSessionId: 's2' })
      await wrapper.setProps({ messages: [{ id: 1, role: 'user', content: 'other session msg' }] })
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('other session msg')
      wrapper.unmount()
    })

    it('navigates history from the first row only when the input is multiline', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      wrapper.vm.inputText = 'line one\nline two'
      await wrapper.vm.$nextTick()
      const ta = wrapper.find('.chat-textarea')
      // Cursor on the second row: ArrowUp must move the caret, not navigate history
      ta.element.setSelectionRange(9, 9) // after 'line two'
      await ta.trigger('keydown', { key: 'ArrowUp' })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('line one\nline two')
      // Cursor on the first row: ArrowUp navigates history
      ta.element.setSelectionRange(0, 0)
      await ta.trigger('keydown', { key: 'ArrowUp' })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('Shift+ArrowUp extends the selection instead of replacing the input with history', async () => {
      // Regression: with the selection collapsed at the very first row (e.g. after
      // Shift+Home on the top line), Shift+ArrowUp must keep extending the
      // selection. Taking the key for history navigation wiped the whole draft.
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const draft = 'line one\nline two'
      wrapper.vm.inputText = draft
      await wrapper.vm.$nextTick()
      const el = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
      el.setSelectionRange(0, 0)
      const ev = new KeyboardEvent('keydown', {
        key: 'ArrowUp',
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      })
      el.dispatchEvent(ev)
      await flushPromises()
      await wrapper.vm.$nextTick()
      // History must not run and the key must stay available to the browser, which
      // is what performs the selection extension.
      expect(wrapper.vm.inputText).toBe(draft)
      expect(ev.defaultPrevented).toBe(false)
      wrapper.unmount()
    })

    it('Shift+ArrowDown stays in the loaded history entry instead of stepping back out', async () => {
      // Same rule in the other direction: Shift+ArrowDown shrinks the selection,
      // so it must not be mistaken for "leave history".
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      wrapper.vm.inputText = 'draft in progress'
      await wrapper.vm.$nextTick()
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('padded message')
      const el = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
      el.setSelectionRange(0, 0)
      const ev = new KeyboardEvent('keydown', {
        key: 'ArrowDown',
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      })
      el.dispatchEvent(ev)
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('padded message')
      expect(ev.defaultPrevented).toBe(false)
      wrapper.unmount()
    })

    it('does not navigate history while the caret has soft-wrapped rows above it', async () => {
      // A long single line with NO newline still wraps onto several visual rows.
      // Counting newlines would call this a one-row draft and steal ArrowUp for
      // history; the measured caret row must keep the key for caret movement.
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const draft = 'a very long draft that soft wraps without any newline at all'
      wrapper.vm.inputText = draft
      await wrapper.vm.$nextTick()
      const ta = wrapper.find('.chat-textarea')
      ta.element.setSelectionRange(draft.length, draft.length)
      // Caret on the LAST visual row (row 2 of 3).
      mockCaretVisualRows.mockReturnValue({ caretRow: 2, totalRows: 3 })
      await ta.trigger('keydown', { key: 'ArrowUp' })
      await flushPromises()
      await wrapper.vm.$nextTick()
      // History must not have replaced the draft
      expect(wrapper.vm.inputText).toBe(draft)
      wrapper.unmount()
    })

    it('navigates history from the first visual row of a soft-wrapped draft', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const draft = 'a very long draft that soft wraps without any newline at all'
      wrapper.vm.inputText = draft
      await wrapper.vm.$nextTick()
      const ta = wrapper.find('.chat-textarea')
      ta.element.setSelectionRange(0, 0)
      // Caret on the FIRST visual row (row 0 of 3) — now history takes over.
      mockCaretVisualRows.mockReturnValue({ caretRow: 0, totalRows: 3 })
      await ta.trigger('keydown', { key: 'ArrowUp' })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('ArrowDown keeps the caret inside a soft-wrapped history entry instead of leaving it', async () => {
      // Regression shape: the user has stepped into history (so ArrowDown WOULD
      // normally step back out), the loaded entry soft-wraps, and the caret sits
      // mid-entry with rows below. ArrowDown must move the caret, not abandon the
      // entry. Counting newlines sees a one-row entry and leaves; the measured
      // caret row is what stops it.
      const longEntry = 'x'.repeat(120)
      const wrapper = mountBar({
        currentSessionId: 's1',
        messages: [{ id: 1, role: 'user', content: longEntry }],
      })
      const ta = wrapper.find('.chat-textarea')
      // Step into history from the first visual row.
      mockCaretVisualRows.mockReturnValue({ caretRow: 0, totalRows: 3 })
      await ta.trigger('keydown', { key: 'ArrowUp' })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe(longEntry)
      // Caret is now mid-entry (row 1 of 3) — there is a row below it.
      mockCaretVisualRows.mockReturnValue({ caretRow: 1, totalRows: 3 })
      await ta.trigger('keydown', { key: 'ArrowDown' })
      await flushPromises()
      await wrapper.vm.$nextTick()
      // History navigation must NOT have run: the entry stays loaded.
      expect(wrapper.vm.inputText).toBe(longEntry)
      wrapper.unmount()
    })

    it('falls back to logical rows when the visual row is unmeasurable', async () => {
      // jsdom has no layout, so this is the real default: measurement returns
      // null and the newline count decides. A multiline draft with the caret on
      // the second line must still protect the caret.
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      wrapper.vm.inputText = 'line one\nline two'
      await wrapper.vm.$nextTick()
      const ta = wrapper.find('.chat-textarea')
      ta.element.setSelectionRange(9, 9)
      expect(mockCaretVisualRows()).toBeNull()
      await ta.trigger('keydown', { key: 'ArrowUp' })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('line one\nline two')
      wrapper.unmount()
    })

    it('swipe left/right on the inactive textarea steps history one entry per gesture', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const ta = wrapper.find('.chat-textarea')
      const swipe = async (dir: 'left' | 'right') => {
        // Touch coordinates: start centered, end 100px left/right
        await ta.trigger('touchstart', {
          touches: [{ clientX: 200, clientY: 100 }],
        })
        await ta.trigger('touchend', {
          changedTouches: [{ clientX: dir === 'left' ? 100 : 300, clientY: 100 }],
        })
        await flushPromises()
        await wrapper.vm.$nextTick()
      }
      // Swipe left → newest history entry
      await swipe('left')
      expect(wrapper.vm.inputText).toBe('padded message')
      // Swipe left again → older
      await swipe('left')
      expect(wrapper.vm.inputText).toBe('second message')
      // Swipe right → back toward newest
      await swipe('right')
      expect(wrapper.vm.inputText).toBe('padded message')
      // Swipe right past the newest → restore the (empty) draft, navigation resets
      await swipe('right')
      expect(wrapper.vm.inputText).toBe('')
      // Next swipe left starts from the newest entry again
      await swipe('left')
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('ignores vertical or short swipes on the inactive textarea', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const ta = wrapper.find('.chat-textarea')
      // Vertical swipe (dominant y) must not navigate
      await ta.trigger('touchstart', { touches: [{ clientX: 100, clientY: 100 }] })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 100, clientY: 300 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('')
      // Too-short horizontal swipe must not navigate
      await ta.trigger('touchstart', { touches: [{ clientX: 100, clientY: 100 }] })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 130, clientY: 100 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('')
      wrapper.unmount()
    })

    it('swipe does nothing when there is no user history', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: [] })
      const ta = wrapper.find('.chat-textarea')
      wrapper.vm.inputText = 'fresh'
      await wrapper.vm.$nextTick()
      await ta.trigger('touchstart', { touches: [{ clientX: 200, clientY: 100 }] })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 80, clientY: 100 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('fresh')
      wrapper.unmount()
    })

    it('swipe navigates even with a multiline draft (no caret guard on gestures)', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const ta = wrapper.find('.chat-textarea')
      // Multiline draft + caret on the last row (a state that would block the
      // keyboard ArrowUp path but must not block the swipe path).
      wrapper.vm.inputText = 'line one\nline two'
      await wrapper.vm.$nextTick()
      ta.element.setSelectionRange(9, 9) // last row
      // Swipe left → history navigation must still fire
      await ta.trigger('touchstart', { touches: [{ clientX: 200, clientY: 100 }] })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 80, clientY: 100 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('shows the swipe-history hint in the placeholder only on mobile surfaces', async () => {
      // PC: swipe hint must NOT be in the rotating placeholder hints
      _setPlatformForTest({ isTouchPrimary: false })
      let wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      expect(wrapper.vm.placeholderHints).not.toContain('Swipe history')
      wrapper.unmount()
      // Mobile (non-PC): swipe hint must be present
      _setPlatformForTest({ isTouchPrimary: true })
      wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      expect(wrapper.vm.placeholderHints).toContain('Swipe history')
      wrapper.unmount()
    })

    it('shows the arrow-key history hint in the placeholder only on desktop surfaces', async () => {
      // Desktop: keyboard history hint present, swipe hint absent
      _setPlatformForTest({ isTouchPrimary: false })
      let wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      expect(wrapper.vm.placeholderHints).toContain('Arrow history')
      expect(wrapper.vm.placeholderHints).not.toContain('Swipe history')
      wrapper.unmount()
      // Touch: swipe hint present, keyboard hint absent
      _setPlatformForTest({ isTouchPrimary: true })
      wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      expect(wrapper.vm.placeholderHints).toContain('Swipe history')
      expect(wrapper.vm.placeholderHints).not.toContain('Arrow history')
      wrapper.unmount()
    })

    it('always includes the @ file-reference hint in the rotating placeholder hints', async () => {
      _setPlatformForTest({ isTouchPrimary: false })
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      expect(wrapper.vm.placeholderHints).toContain('File ref')
      wrapper.unmount()
    })

    it('restores the message attachments when navigating history', async () => {
      const withFiles = [
        { id: 1, role: 'user', content: 'msg with files', files: [
          { path: '/src/a.ts', isDir: false, startLine: 1, endLine: 10 },
          '/src/b.ts',
        ] },
        { id: 2, role: 'assistant', content: 'reply' },
        { id: 3, role: 'user', content: 'plain msg' },
      ]
      const wrapper = mountBar({ currentSessionId: 's1', messages: withFiles })
      // ArrowUp → newest user message (plain msg, no files) — attachments cleared
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('plain msg')
      expect(mockAttachedFilesValue.value).toEqual([])
      // ArrowUp → older message with files — attachments restored (normalized)
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('msg with files')
      expect(mockAttachedFilesValue.value).toEqual([
        { path: '/src/a.ts', isDir: false, startLine: 1, endLine: 10 },
        { path: '/src/b.ts', isDir: false },
      ])
      // ArrowDown back to the fresh input — attachments cleared again
      await pressArrow(wrapper, 'ArrowDown')
      await pressArrow(wrapper, 'ArrowDown')
      expect(mockAttachedFilesValue.value).toEqual([])
      wrapper.unmount()
    })

    it('restores the draft attachments when returning from history navigation', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      // User has text + attachments typed, then browses history
      wrapper.vm.inputText = 'draft text'
      mockAttachedFilesValue.value = [{ path: '/draft.ts', isDir: false }]
      await wrapper.vm.$nextTick()
      // ArrowUp → history entry replaces text + attachments
      await pressArrow(wrapper, 'ArrowUp')
      expect(wrapper.vm.inputText).toBe('padded message')
      expect(mockAttachedFilesValue.value).toEqual([])
      // ArrowDown back to the fresh input → draft text + attachments restored
      await pressArrow(wrapper, 'ArrowDown')
      expect(wrapper.vm.inputText).toBe('draft text')
      expect(mockAttachedFilesValue.value).toEqual([{ path: '/draft.ts', isDir: false }])
      wrapper.unmount()
    })

    it('does not swipe-navigate while the textarea is focused', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const ta = wrapper.find('.chat-textarea')
      // Focus the textarea (activated state)
      ta.element.dispatchEvent(new Event('focus'))
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.isTextareaFocused).toBe(true)
      // Swipe left on the focused input must not navigate history
      await ta.trigger('touchstart', { touches: [{ clientX: 200, clientY: 100 }] })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 80, clientY: 100 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('')
      // Blur back to inactive — swipe works again
      ta.element.dispatchEvent(new Event('blur'))
      await wrapper.vm.$nextTick()
      await ta.trigger('touchstart', { touches: [{ clientX: 200, clientY: 100 }] })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 80, clientY: 100 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('padded message')
      wrapper.unmount()
    })

    it('ignores multi-touch gestures on the textarea', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY })
      const ta = wrapper.find('.chat-textarea')
      await ta.trigger('touchstart', {
        touches: [
          { clientX: 100, clientY: 200 },
          { clientX: 140, clientY: 220 },
        ],
      })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 100, clientY: 80 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('')
      wrapper.unmount()
    })

    it('ignores swipes when the input is disabled', async () => {
      const wrapper = mountBar({ currentSessionId: 's1', messages: HISTORY, inputDisabled: true })
      const ta = wrapper.find('.chat-textarea')
      await ta.trigger('touchstart', { touches: [{ clientX: 200, clientY: 100 }] })
      await ta.trigger('touchend', { changedTouches: [{ clientX: 80, clientY: 100 }] })
      await flushPromises()
      await wrapper.vm.$nextTick()
      expect(wrapper.vm.inputText).toBe('')
      wrapper.unmount()
    })
  })

  describe('compact button', () => {
    afterEach(() => {
      mockContextUsed.value = 0
      mockContextSize.value = 0
      mockAvailableCommands.value = []
      mockIsBuiltin.mockReturnValue(false)
    })

    it('shows compact button when usage >= 75% and /compact command available in ACP transport', async () => {
      mockContextUsed.value = 80000
      mockContextSize.value = 100000
      mockAvailableCommands.value = [{ name: '/compact', description: 'Compact conversation' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-usage').trigger('click')
      await wrapper.vm.$nextTick()
      const btn = wrapper.find('.usage-popup-compact-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
      expect(btn.text()).toContain('Compact context')
    })

    it('shows compact button even when usage < 75%', async () => {
      mockContextUsed.value = 50000
      mockContextSize.value = 100000
      mockAvailableCommands.value = [{ name: '/compact', description: 'Compact conversation' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-usage').trigger('click')
      await wrapper.vm.$nextTick()
      const btn = wrapper.find('.usage-popup-compact-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
    })

    it('keeps compact button enabled even when /compact command not available', async () => {
      mockContextUsed.value = 80000
      mockContextSize.value = 100000
      mockAvailableCommands.value = [{ name: '/help', description: 'Show help' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-usage').trigger('click')
      await wrapper.vm.$nextTick()
      const btn = wrapper.find('.usage-popup-compact-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
    })

    it('shows compact button with command name without slash prefix', async () => {
      mockContextUsed.value = 80000
      mockContextSize.value = 100000
      mockAvailableCommands.value = [{ name: 'compact', description: 'Compact conversation' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-usage').trigger('click')
      await wrapper.vm.$nextTick()
      const btn = wrapper.find('.usage-popup-compact-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
    })

    it('keeps compact button enabled even when not ACP transport', async () => {
      mockContextUsed.value = 80000
      mockContextSize.value = 100000
      mockAvailableCommands.value = [{ name: '/compact', description: 'Compact conversation' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-usage').trigger('click')
      await wrapper.vm.$nextTick()
      const btn = wrapper.find('.usage-popup-compact-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
    })

    it('clicking compact button emits send with /compact', async () => {
      mockContextUsed.value = 80000
      mockContextSize.value = 100000
      mockAvailableCommands.value = [{ name: '/compact', description: 'Compact conversation' }]
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-usage').trigger('click')
      await wrapper.vm.$nextTick()
      const compactBtn = wrapper.find('.usage-popup-compact-btn')
      await compactBtn.trigger('click')
      expect(wrapper.emitted('send')).toBeTruthy()
      expect(wrapper.emitted('send')![0]).toEqual(['/compact'])
    })

    // The built-in agent handles "/compact" in its own engine now
    // (ai.ChatRequest.ForceCompact), so the action is offered for it too.
    it('offers the compact action for the built-in agent', async () => {
      mockContextUsed.value = 80000
      mockContextSize.value = 100000
      mockIsBuiltin.mockReturnValue(true)
      const wrapper = mountBar({ currentModelName: 'gpt-4' })
      await wrapper.find('.session-info-usage').trigger('click')
      await wrapper.vm.$nextTick()
      const btn = wrapper.find('.usage-popup-compact-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeUndefined()
    })
  })

  describe('Image pasting in textarea', () => {
    beforeEach(() => {
      mockUploadAndAttach.mockClear()
    })

    it('handles image pasting from clipboard items', async () => {
      const wrapper = mountBar()
      const textarea = wrapper.find('.chat-textarea')
      const preventDefault = vi.fn()

      const imageFile = new File(['dummy'], 'screenshot.png', { type: 'image/png' })
      const clipboardData = {
        items: [
          {
            kind: 'file',
            getAsFile: () => imageFile,
          },
        ],
        getData: vi.fn(),
      }

      const event = new Event('paste', { bubbles: true, cancelable: true })
      Object.assign(event, { clipboardData, preventDefault })
      textarea.element.dispatchEvent(event)

      expect(preventDefault).toHaveBeenCalled()
      expect(mockUploadAndAttach).toHaveBeenCalledTimes(1)
      expect(mockUploadAndAttach).toHaveBeenCalledWith(expect.arrayContaining([expect.objectContaining({ type: 'image/png' })]))
    })

    it('deduplicates duplicate image items in clipboard and uploads exactly once', async () => {
      const wrapper = mountBar()
      const textarea = wrapper.find('.chat-textarea')
      const preventDefault = vi.fn()
      const imageFile = new File(['dummy content'], 'test.png', { type: 'image/png' })
      // Use the exact same File reference so dedup key (name+size+type+lastModified)
      // collides and only one entry reaches uploadAndAttach.
      const dupImageFile = imageFile

      const clipboardData = {
        items: [
          { kind: 'file', getAsFile: () => imageFile },
          { kind: 'file', getAsFile: () => dupImageFile },
        ],
        getData: vi.fn(),
      }

      const event = new Event('paste', { bubbles: true, cancelable: true })
      Object.assign(event, { clipboardData, preventDefault })
      textarea.element.dispatchEvent(event)

      expect(preventDefault).toHaveBeenCalled()
      expect(mockUploadAndAttach).toHaveBeenCalledTimes(1)
      expect(mockUploadAndAttach.mock.calls[0][0]).toHaveLength(1)
    })

    it('handles data:image base64 text pasting', async () => {
      const wrapper = mountBar()
      const textarea = wrapper.find('.chat-textarea')
      const preventDefault = vi.fn()

      const base64Data = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='
      const clipboardData = {
        items: [],
        getData: (format: string) => (format === 'text/plain' ? base64Data : ''),
      }

      const event = new Event('paste', { bubbles: true, cancelable: true })
      Object.assign(event, { clipboardData, preventDefault })
      textarea.element.dispatchEvent(event)

      expect(preventDefault).toHaveBeenCalled()
      expect(mockUploadAndAttach).toHaveBeenCalledWith(expect.arrayContaining([expect.objectContaining({ type: 'image/png' })]))
    })

    it('reads the real bytes through the native bridge when a pasted image File is empty', async () => {
      // Android hands a content:// clipboard image to the page as a zero-byte
      // File; uploading it saves an empty png that never renders. The native
      // readClipboardImage bridge supplies the actual bytes.
      const wrapper = mountBar()
      const textarea = wrapper.find('.chat-textarea')
      const preventDefault = vi.fn()
      const emptyFile = new File([], 'image.png', { type: 'image/png' })
      const clipboardData = {
        items: [{ kind: 'file', getAsFile: () => emptyFile }],
        getData: vi.fn(),
      }
      const prevNative = (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
      ;(window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = {
        isNativeApp: () => true,
        readClipboardImage: () => 'iVBORw0KGgo=',
      }
      try {
        const event = new Event('paste', { bubbles: true, cancelable: true })
        Object.assign(event, { clipboardData, preventDefault })
        textarea.element.dispatchEvent(event)
        await flushPromises()

        expect(mockUploadAndAttach).toHaveBeenCalledTimes(1)
        const uploaded = mockUploadAndAttach.mock.calls[0][0][0] as File
        expect(uploaded.type).toBe('image/png')
        expect(uploaded.size).toBe(8)
      } finally {
        if (prevNative === undefined) delete (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
        else (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = prevNative
      }
    })
  })

  describe('voice input', () => {
    beforeEach(() => {
      mockVoiceStartAt.mockReset()
      mockVoiceStop.mockReset()
      mockVoiceConsumeTarget.mockReset()
      mockVoiceTargetEl.value = null
      mockVoiceState.value = 'idle'
    })

    const composerTextarea = (wrapper: ReturnType<typeof mountBar>) =>
      wrapper.find('textarea').element as HTMLTextAreaElement

    it('long-press on send starts dictation into the composer, not the quick menu', async () => {
      vi.useFakeTimers()
      const wrapper = mountBar()
      wrapper.vm.inputText = ''
      await wrapper.vm.$nextTick()
      const sendBtn = wrapper.find('.chat-send-btn')
      // Long-press starts recording into this textarea.
      await sendBtn.trigger('pointerdown')
      vi.advanceTimersByTime(600)
      expect(mockVoiceStartAt).toHaveBeenCalledWith(composerTextarea(wrapper))
      // Release + synthetic click must NOT pop the quick-send menu
      await sendBtn.trigger('pointerup')
      expect(mockVoiceStop).toHaveBeenCalledOnce()
      await sendBtn.trigger('click')
      expect(wrapper.vm.showQuickMenu).toBe(false)
      expect(wrapper.emitted('send')).toBeFalsy()
      wrapper.unmount()
      vi.useRealTimers()
    })

    // A slow tap with text in the box is still a send. Regression: the
    // long-press handler set `voiceJustRecorded` unconditionally, so holding
    // the send button ≥500ms (hand tremor, a slow device) started dictation and
    // then swallowed the release click — the message never went out and a
    // second tap was needed. Users read that as "the send button sometimes does
    // nothing".
    it('long-press with text present still sends on release', async () => {
      vi.useFakeTimers()
      const wrapper = mountBar()
      wrapper.vm.inputText = '请看一下这个改动'
      await wrapper.vm.$nextTick()
      const sendBtn = wrapper.find('.chat-send-btn')

      await sendBtn.trigger('pointerdown')
      vi.advanceTimersByTime(600)
      expect(mockVoiceStartAt).toHaveBeenCalledWith(composerTextarea(wrapper))

      await sendBtn.trigger('pointerup')
      await sendBtn.trigger('click')

      expect(wrapper.emitted('send')?.[0]).toEqual(['请看一下这个改动'])
      // Start then stop: the gesture must not leave the mic recording.
      expect(mockVoiceStartAt).toHaveBeenCalledOnce()
      expect(mockVoiceStop).toHaveBeenCalledOnce()

      wrapper.unmount()
      vi.useRealTimers()
    })

    // The voice status moved to the global pill above the composer. Swapping
    // the attach button for a waveform hid the paperclip exactly while the
    // user was dictating — and duplicated what the pill already says.
    it('keeps the paperclip while dictating into the composer', async () => {
      const wrapper = mountBar()
      mockVoiceState.value = 'recording'
      mockVoiceTargetEl.value = composerTextarea(wrapper)
      await wrapper.vm.$nextTick()
      expect(wrapper.find('.voice-rec-btn').exists()).toBe(false)
      expect(wrapper.find('.chat-attach-btn').exists()).toBe(true)
      wrapper.unmount()
    })

    it('shows the plain paperclip attach button when idle', async () => {
      mockVoiceState.value = 'idle'
      const wrapper = mountBar()
      await wrapper.vm.$nextTick()
      expect(wrapper.find('.voice-rec-btn').exists()).toBe(false)
      expect(wrapper.find('.chat-attach-btn').exists()).toBe(true)
      wrapper.unmount()
    })

    // Regression: sending while a dictation was still writing into the composer
    // left the take running. Its next partial re-anchored onto the cleared box,
    // so the message the user had just sent reappeared as a draft.
    it('ends the dictation when the composer clears after a send', async () => {
      const wrapper = mountBar()
      wrapper.vm.inputText = '请看一下这个改动'
      await wrapper.vm.$nextTick()
      wrapper.vm.clearInput()
      expect(mockVoiceConsumeTarget).toHaveBeenCalledWith(composerTextarea(wrapper))
      expect(wrapper.vm.inputText).toBe('')
      wrapper.unmount()
    })

    it('cleans up voice timer and recording on unmount', async () => {
      vi.useFakeTimers()
      const wrapper = mountBar()
      const sendBtn = wrapper.find('.chat-send-btn')
      await sendBtn.trigger('pointerdown')
      wrapper.unmount()
      expect(mockVoiceCancel).toHaveBeenCalled()
      // Firing the pending long-press timer after unmount must not throw
      vi.advanceTimersByTime(600)
      vi.useRealTimers()
    })
  })

  // ── Conversation recommendation (推荐回复) ─────────────────

  function dispatchRecommendation(recommendation: string, messageId = 1001) {
    window.dispatchEvent(new CustomEvent('clawbench-recommendation', { detail: { session_id: 's1', message_id: messageId, recommendation } }))
  }

  // A conversation ending on an assistant reply — the precondition for showing
  // the recommendation banner. The message carries the id the recommendation is
  // bound to.
  const ASSISTANT_LAST_MSG = [{ role: 'assistant', id: 1001, content: 'done' }]

  it('shows the recommendation chip without modifying empty input', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')
    dispatchRecommendation('继续实现功能')
    await wrapper.vm.$nextTick()
    // The input is left untouched; the recommendation is captured for the chip.
    expect(wrapper.vm.inputText).toBe('')
    expect(wrapper.vm.recommendation).toBe('继续实现功能')
    expect(wrapper.vm.showRecommendationChip).toBe(true)
    wrapper.unmount()
  })

  it('shows the recommendation chip with existing input preserved', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    wrapper.vm.inputText = 'existing draft'
    await wrapper.vm.$nextTick()
    dispatchRecommendation('下一步建议')
    await wrapper.vm.$nextTick()
    // Input is preserved, recommendation is captured for the chip.
    expect(wrapper.vm.inputText).toBe('existing draft')
    expect(wrapper.vm.recommendation).toBe('下一步建议')
    expect(wrapper.vm.showRecommendationChip).toBe(true)
    wrapper.unmount()
  })

  // System timeline rows are not turns. Single-chat auto-cruise appends
  // "无人值守：任务已确认完成，共 N 轮" AFTER the reply it confirmed, and group
  // chats append "轮到用户发言" after the host's reply. Treating the raw last
  // element as "who spoke last" made those sessions hide a recommendation that
  // had been generated for the reply right above the line.
  it('still shows the recommendation when a system line trails the reply', async () => {
    const wrapper = mountBar({
      currentSessionId: 's1',
      messages: [
        { role: 'user', id: 1000, content: 'do it' },
        { role: 'assistant', id: 1001, content: 'done' },
        { role: 'system', id: 1002, content: '无人值守：任务已确认完成，共 1 轮' },
      ],
    })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('提交这些修改')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendation).toBe('提交这些修改')
    expect(wrapper.vm.showRecommendationChip).toBe(true)
    expect(wrapper.vm.showRecommendationBanner).toBe(true)
    wrapper.unmount()
  })

  it('hides the recommendation when a user message trails the reply', async () => {
    // The other half of the same gate: a real user turn after the reply means
    // the recommendation is no longer the next step, so it must stay hidden.
    const wrapper = mountBar({
      currentSessionId: 's1',
      messages: [
        { role: 'assistant', id: 1001, content: 'done' },
        { role: 'user', id: 1002, content: 'next question' },
      ],
    })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('提交这些修改')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendation).toBe('提交这些修改')
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    expect(wrapper.vm.showRecommendationBanner).toBe(false)
    wrapper.unmount()
  })

  it('ignores a recommendation belonging to a different session', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    // A background session finishes a reply → its recommendation is dispatched
    // globally, but must not surface while the active session is s1.
    window.dispatchEvent(new CustomEvent('clawbench-recommendation', { detail: { session_id: 'other-session', message_id: 999, recommendation: 'B的建议' } }))
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendation).toBe('')
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    // A recommendation for the active session is shown.
    window.dispatchEvent(new CustomEvent('clawbench-recommendation', { detail: { session_id: 's1', message_id: 1001, recommendation: 'A的建议' } }))
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendation).toBe('A的建议')
    expect(wrapper.vm.showRecommendationChip).toBe(true)
    wrapper.unmount()
  })

  it('resolves the chip accept-button label under tool.askUser.recommendationFill in both locales', () => {
    // The chip's accept button must show a translated label, not the raw key.
    const en = createI18n({ legacy: false, locale: 'en', messages: { en: enLocale } })
    const zh = createI18n({ legacy: false, locale: 'zh', messages: { zh: zhLocale } })
    expect(en.global.t('tool.askUser.recommendationFill')).toBe('Fill')
    expect(zh.global.t('tool.askUser.recommendationFill')).toBe('填入')
  })

  it('does not resolve the stale chat.recommendationFill key (would render the raw key)', () => {
    const en = createI18n({ legacy: false, locale: 'en', messages: { en: enLocale } })
    // The previous template used this non-existent key, which rendered the raw
    // key string in the chip. A missing key must resolve to the key itself.
    expect(en.global.t('chat.recommendationFill')).toBe('chat.recommendationFill')
  })

  it('fills the input when the recommendation is accepted', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    wrapper.vm.inputText = 'existing draft'
    await wrapper.vm.$nextTick()
    dispatchRecommendation('采纳的建议')
    await wrapper.vm.$nextTick()
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('采纳的建议')
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    wrapper.unmount()
  })

  // ── Restore after the accepted text is cleared ──
  //
  // Accepting moves the suggestion into the input box and hides the banner. If
  // the user then empties the box, the suggestion is no longer applied — hiding
  // it would silently lose it, so it must come back.

  it('brings the recommendation back when the accepted text is cleared', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('继续实现功能')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationChip).toBe(true)

    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('继续实现功能')
    expect(wrapper.vm.showRecommendationChip).toBe(false)

    // Clear the box the way the user would.
    wrapper.vm.inputText = ''
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationChip).toBe(true)
    expect(wrapper.vm.recommendation).toBe('继续实现功能')

    wrapper.unmount()
  })

  it('keeps the recommendation hidden while the accepted text is still there', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('继续实现功能')
    await wrapper.vm.$nextTick()
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()

    // Editing the filled text must NOT resurrect the banner — only emptying it.
    wrapper.vm.inputText = '继续实现功能 并补充测试'
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationChip).toBe(false)

    wrapper.unmount()
  })

  it('does not resurrect the recommendation when the input is cleared after sending', async () => {
    // Sending empties the input too. `loading` flips true in the same tick,
    // which invalidates the session's slot outright, so nothing may resurface.
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('继续实现功能')
    await wrapper.vm.$nextTick()
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()

    // Send: text is cleared and streaming starts in the same tick.
    wrapper.vm.inputText = ''
    await wrapper.setProps({ loading: true })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    expect(wrapper.vm.recommendation).toBe('')

    wrapper.unmount()
  })

  // ── Accept handoff animation (采纳确认动效) ──────────
  //
  // Accepting used to be observable only as "the chip vanished": the text
  // landing in the input box is easy to miss, and rec.accept() dismisses the
  // entry synchronously, so the banner was already gone by the next paint. The
  // banner is now held through a handoff flight — green + flying down into the
  // input box — which the stylesheet drives; these tests pin the state machine
  // that holds it open for exactly that long.

  it('holds the banner through the accept flight, then retires it', async () => {
    vi.useFakeTimers()
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('采纳我')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationBanner).toBe(true)

    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()

    // Confirmation window: the underlying recommendation is already dismissed
    // (rec.accept()), yet the banner must still be on screen — this is the whole
    // point, so assert BOTH halves.
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    expect(wrapper.vm.showRecommendationBanner).toBe(true)
    expect(wrapper.vm.recommendationAccepting).toBe(true)
    // The snapshot keeps the label from blanking out mid-animation.
    expect(wrapper.vm.displayedRecommendation).toBe('采纳我')
    expect(wrapper.vm.inputText).toBe('采纳我')

    // The button reads as confirmed and the container pulses.
    const acceptBtn = wrapper.find('.recommendation-accept')
    expect(acceptBtn.classes()).toContain('accepted')
    expect(wrapper.find('.recommendation-chip').classes()).toContain('accepted')
    expect(wrapper.find('.chat-input-container').classes()).toContain('accept-pulse')
    // The checkmark replaces the plain label — that is the actual "confirm"
    // signal, so pin it rather than trusting the class alone.
    expect(acceptBtn.find('.recommendation-accept-check').exists()).toBe(true)
    // It cannot be accepted twice.
    expect(acceptBtn.attributes('disabled')).toBeDefined()

    vi.advanceTimersByTime(300)
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendationAccepting).toBe(false)
    expect(wrapper.vm.showRecommendationBanner).toBe(false)
    expect(wrapper.find('.chat-input-container').classes()).not.toContain('accept-pulse')

    wrapper.unmount()
    vi.useRealTimers()
  })

  it('focuses the textarea with the caret after the filled text on accept', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG }, { attachTo: document.body })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('落点')
    await wrapper.vm.$nextTick()
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()
    const ta = wrapper.find('.chat-textarea').element as HTMLTextAreaElement
    expect(document.activeElement).toBe(ta)
    expect(ta.selectionStart).toBe(2)
    wrapper.unmount()
  })

  it('a new recommendation supersedes an in-flight confirmation', async () => {
    vi.useFakeTimers()
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('第一条')
    await wrapper.vm.$nextTick()
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendationAccepting).toBe(true)

    dispatchRecommendation('第二条')
    await wrapper.vm.$nextTick()
    // The stale confirmation must not keep the banner showing the OLD text, and
    // the new recommendation must be visible immediately.
    expect(wrapper.vm.recommendationAccepting).toBe(false)
    expect(wrapper.vm.showRecommendationBanner).toBe(true)
    expect(wrapper.vm.displayedRecommendation).toBe('第二条')

    // The superseded timer must not fire later and tear the new banner down.
    vi.advanceTimersByTime(300)
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationBanner).toBe(true)
    expect(wrapper.vm.displayedRecommendation).toBe('第二条')

    wrapper.unmount()
    vi.useRealTimers()
  })

  it('a session switch clears an in-flight confirmation', async () => {
    vi.useFakeTimers()
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('采纳我')
    await wrapper.vm.$nextTick()
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendationAccepting).toBe(true)

    await wrapper.setProps({ currentSessionId: 's2', messages: [] })
    await wrapper.vm.$nextTick()
    // The confirmation is per-session feedback; s2 must not inherit s1's chip.
    expect(wrapper.vm.recommendationAccepting).toBe(false)
    expect(wrapper.vm.showRecommendationBanner).toBe(false)
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('streaming starting clears an in-flight confirmation', async () => {
    vi.useFakeTimers()
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('采纳我')
    await wrapper.vm.$nextTick()
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendationAccepting).toBe(true)

    await wrapper.setProps({ loading: true })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendationAccepting).toBe(false)
    expect(wrapper.vm.showRecommendationBanner).toBe(false)
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('cancels the accept confirmation timer on unmount', async () => {
    vi.useFakeTimers()
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('采纳我')
    await wrapper.vm.$nextTick()

    // The accept timer is identified by its delay (the confirmation window),
    // which is unique among the bar's timers. Asserting on a bare timer COUNT
    // would not work: onBeforeUnmount also clears unrelated timers (placeholder
    // rotation, paste overlay, action-bar measure), so the count drops either
    // way and the mutation survives.
    const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout')
    wrapper.vm.acceptRecommendation()
    await wrapper.vm.$nextTick()
    const acceptIds = setTimeoutSpy.mock.calls
      .map((c, i) => ({ ms: c[1], id: setTimeoutSpy.mock.results[i].value }))
      .filter(x => x.ms === 300)
    expect(acceptIds, 'accept must schedule exactly one confirmation timer').toHaveLength(1)

    const clearTimeoutSpy = vi.spyOn(globalThis, 'clearTimeout')
    wrapper.unmount()
    expect(
      clearTimeoutSpy.mock.calls.some(c => c[0] === acceptIds[0].id),
      'unmount must cancel the pending accept timer',
    ).toBe(true)
    // restoreMocks is not enabled for this suite, so these spies would otherwise
    // keep wrapping the globals for every later test in the file.
    setTimeoutSpy.mockRestore()
    clearTimeoutSpy.mockRestore()
    vi.useRealTimers()
  })

  it('resolves the confirmation label in both locales', () => {
    const en = createI18n({ legacy: false, locale: 'en', messages: { en: enLocale } })
    const zh = createI18n({ legacy: false, locale: 'zh', messages: { zh: zhLocale } })
    expect(en.global.t('tool.askUser.recommendationFilled')).toBe('Filled')
    expect(zh.global.t('tool.askUser.recommendationFilled')).toBe('已填入')
  })

  it('drops the decorative motion but keeps the chip flight under reduced motion', async () => {
    // jsdom has no CSS engine, so this is a source guard — the same pattern the
    // flash family uses.
    //
    // The button pop and the ring pulse are decorative and must be dropped. The
    // chip's flight must NOT be: the flight IS the information ("the text moved
    // into the box"), and there is no other channel carrying it. Opting it out
    // also made the whole feature invisible to anyone with OS-level animations
    // disabled — which is how it was reported (Windows, reduce=true).
    //
    // This assertion is INVERTED on purpose (same precedent as the session row
    // status slot, see sessionStatusSlot.css.test.ts). Do not "restore" it to
    // expecting `animation: none` without reading the stylesheet comment.
    const mod = await import('../ChatInputBar.vue?raw')
    const source = String(mod.default)
    // Slice from the LAST reduced-motion media query: an earlier one (the banner
    // slide transition) also exists, and a lazy match from the first would span
    // both — passing even with the accept rules absent.
    const start = source.lastIndexOf('@media (prefers-reduced-motion: reduce)')
    expect(start, 'a reduced-motion block must exist').toBeGreaterThan(-1)
    const block = source.slice(start)
    expect(block).toMatch(/\.recommendation-accept\.accepted\s*\{[^}]*animation: none/)
    expect(block).toMatch(/\.chat-input-container\.accept-pulse\s*\{[^}]*animation: none/)
    // The flight is deliberately exempt from the preference.
    expect(block, 'the chip flight must NOT be opted out of reduced motion')
      .not.toMatch(/\.recommendation-chip\.accepted\s*\{[^}]*animation: none/)
    // The static green confirmation is NOT disabled by the reduced-motion block.
    expect(source).toContain('.recommendation-accept.accepted {')
    expect(source).toContain('background: var(--color-success')
    // ...and the flight itself is still declared, so this cannot pass by the
    // animation having been deleted outright.
    expect(source).toContain('animation: recommendation-chip-fly')
  })

  it('flies the chip DOWN into the input box on accept (the handoff reads as a fill)', async () => {
    // jsdom has no CSS engine, so this is a source guard. The whole point of the
    // accept feedback is that the text reads as *moved into the input box*: the
    // chip must translate downward, and it must be the chip (not the slot) that
    // carries the motion — the slot owns the height collapse, and putting the
    // flight on the same element would make the collapse pull up against it.
    const mod = await import('../ChatInputBar.vue?raw')
    const source = String(mod.default)

    const flightRule = source.match(/\.recommendation-chip\.accepted\s*\{([^}]*)\}/)
    expect(flightRule, '.recommendation-chip.accepted must exist').not.toBeNull()
    expect(flightRule[1]).toMatch(/animation:\s*recommendation-chip-fly/)

    const keyframes = source.match(/@keyframes recommendation-chip-fly\s*\{([\s\S]*?)\n\}/)
    expect(keyframes, 'the flight keyframes must exist').not.toBeNull()
    // A positive translateY is downward (the input box sits below the chip).
    // Capture the sign explicitly so a reversed flight fails on the direction
    // assertion rather than on an unexpected non-match.
    const end = keyframes[1].match(/100%\s*\{[^}]*translateY\(\s*(-?\d+)px/)
    expect(end, 'the flight must end with a translateY offset').not.toBeNull()
    expect(Number(end[1]), 'the chip must fly DOWN into the input box').toBeGreaterThan(0)
    // It must also fade out, otherwise the chip would still be visible when the
    // height collapse retires it.
    expect(keyframes[1]).toMatch(/100%\s*\{[^}]*opacity:\s*0/)

    // The slot is the Transition target and must NOT carry the flight.
    expect(source).toContain('.recommendation-slot {')
    expect(source).not.toMatch(/\.recommendation-slot\s*\{[^}]*recommendation-chip-fly/)

    // The flight must be visible OVER the input box, not behind it.
    // `.chat-input-container` is `position: relative` (for `.paste-overlay`), and
    // a positioned element paints after an in-flow non-positioned sibling — so
    // the banner needs its own stacking position or the chip disappears behind
    // the input box mid-flight (reported from a real browser).
    const slotRule = source.match(/\.recommendation-slot\s*\{([^}]*)\}/)
    expect(slotRule, '.recommendation-slot must exist').not.toBeNull()
    expect(slotRule[1], 'the banner must be positioned to paint over the input box')
      .toMatch(/position:\s*relative/)
    expect(slotRule[1], 'the banner needs a stacking order above the input container')
      .toMatch(/z-index:\s*\d+/)
  })

  it('ignores recommendation with empty text', async () => {
    const wrapper = mountBar({ currentSessionId: 's1' })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('   ')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.inputText).toBe('')
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    wrapper.unmount()
  })

  it('does not surface a recommendation while the session is streaming', async () => {
    const wrapper = mountBar({ loading: true, currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('stale suggestion')
    await wrapper.vm.$nextTick()
    // While the assistant is still outputting, the previous reply's
    // recommendation must not be surfaced (the banner is gated on loading).
    expect(wrapper.vm.recommendation).toBe('stale suggestion')
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    wrapper.unmount()
  })

  it('clears the recommendation chip via clearRecommendation (used when streaming starts)', async () => {
    const wrapper = mountBar({ loading: false, currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('显示的建议')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationChip).toBe(true)
    wrapper.vm.clearRecommendation()
    await wrapper.vm.$nextTick()
    // Once a new assistant message begins streaming, the old recommendation is
    // no longer relevant and must be hidden.
    expect(wrapper.vm.recommendation).toBe('')
    expect(wrapper.vm.showRecommendationChip).toBe(false)
    wrapper.unmount()
  })

  it('toggles the recommendation banner expanded state on click', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('一个很长的推荐内容')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendationExpanded).toBe(false)
    wrapper.vm.toggleRecommendationExpand()
    expect(wrapper.vm.recommendationExpanded).toBe(true)
    wrapper.vm.toggleRecommendationExpand()
    expect(wrapper.vm.recommendationExpanded).toBe(false)
    wrapper.unmount()
  })

  it('starts collapsed when a new recommendation arrives', async () => {
    const wrapper = mountBar({ currentSessionId: 's1', messages: ASSISTANT_LAST_MSG })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('第一条')
    await wrapper.vm.$nextTick()
    wrapper.vm.toggleRecommendationExpand()
    expect(wrapper.vm.recommendationExpanded).toBe(true)
    dispatchRecommendation('第二条')
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.recommendationExpanded).toBe(false)
    wrapper.unmount()
  })

  it('cleans up recommendation listener on unmount', async () => {
    const wrapper = mountBar()
    const removeSpy = vi.spyOn(window, 'removeEventListener')
    wrapper.unmount()
    expect(removeSpy).toHaveBeenCalledWith('clawbench-recommendation', expect.any(Function))
  })

  it('reconciles the persisted recommendation after a completed reply when the live broadcast was missed', async () => {
    // A mobile WebView that was suspended while the backend generated the
    // recommendation misses the chat_recommendation broadcast. Once the reply is
    // finalized (last assistant message id becomes available), the input bar
    // re-fetches the persisted recommendation bound to that exact message.
    const apiGetMock = apiGet as ReturnType<typeof vi.fn>
    apiGetMock.mockResolvedValue({ recommendation: '离线补拉的建议' })
    const wrapper = mountBar({ loading: false, currentSessionId: 's1' })
    await wrapper.vm.$nextTick()
    expect(wrapper.vm.showRecommendationChip).toBe(false)

    // Finalize the assistant reply — this triggers the lastAssistantMsgId watcher.
    await wrapper.setProps({ messages: ASSISTANT_LAST_MSG })
    await flushPromises()
    await wrapper.vm.$nextTick()
    expect(apiGetMock).toHaveBeenCalledWith(expect.stringContaining('/api/chat/recommendation'))
    expect(wrapper.vm.recommendation).toBe('离线补拉的建议')
    expect(wrapper.vm.showRecommendationChip).toBe(true)

    wrapper.unmount()
  })

  it('does not re-fetch the recommendation when the live broadcast already delivered it', async () => {
    const apiGetMock = apiGet as ReturnType<typeof vi.fn>
    apiGetMock.mockClear()
    const wrapper = mountBar({ loading: false, currentSessionId: 's1' })
    await wrapper.vm.$nextTick()
    dispatchRecommendation('广播已送达')
    await wrapper.vm.$nextTick()

    // Finalize the reply: the lastAssistantMsgId watcher calls ensureFetched,
    // which is a no-op when the slot is already cached (live broadcast).
    await wrapper.setProps({ messages: ASSISTANT_LAST_MSG })
    await flushPromises()
    expect(apiGetMock).not.toHaveBeenCalledWith(expect.stringContaining('/api/chat/recommendation'))
    expect(wrapper.vm.recommendation).toBe('广播已送达')
    expect(wrapper.vm.showRecommendationChip).toBe(true)

    wrapper.unmount()
  })

  describe('mobile Enter newline behavior (#8)', () => {
    afterEach(() => {
      _resetPlatformForTest()
      ;(localConfig as Record<string, unknown>).mobileEnterToSend = false
    })

    it('does not hijack plain Enter on touch devices by default, sets enterkeyhint="enter", and allows Ctrl/Meta+Enter to send', async () => {
      _setPlatformForTest({ isTouchPrimary: true })
      ;(localConfig as Record<string, unknown>).mobileEnterToSend = false

      const wrapper = mountBar({ loading: false, currentSessionId: 's-mobile-1' })
      const textarea = wrapper.find('textarea.chat-textarea')
      expect(textarea.attributes('enterkeyhint')).toBe('enter')

      await textarea.setValue('line 1')
      const enterEvent = new KeyboardEvent('keydown', { key: 'Enter', cancelable: true })
      const preventSpy = vi.spyOn(enterEvent, 'preventDefault')
      textarea.element.dispatchEvent(enterEvent)
      await nextTick()

      expect(preventSpy).not.toHaveBeenCalled()
      expect(wrapper.emitted('send')).toBeFalsy()

      // Ctrl+Enter still sends for external keyboards
      const ctrlEnter = new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, cancelable: true })
      textarea.element.dispatchEvent(ctrlEnter)
      await nextTick()
      expect(wrapper.emitted('send')).toEqual([['line 1']])

      // Meta+Enter also sends
      await textarea.setValue('line 2')
      const metaEnter = new KeyboardEvent('keydown', { key: 'Enter', metaKey: true, cancelable: true })
      textarea.element.dispatchEvent(metaEnter)
      await nextTick()
      expect(wrapper.emitted('send')).toEqual([['line 1'], ['line 2']])

      wrapper.unmount()
    })

    it('sends on plain Enter on touch devices when mobileEnterToSend is enabled', async () => {
      _setPlatformForTest({ isTouchPrimary: true })
      ;(localConfig as Record<string, unknown>).mobileEnterToSend = true

      const wrapper = mountBar({ loading: false, currentSessionId: 's-mobile-2' })
      const textarea = wrapper.find('textarea.chat-textarea')
      expect(textarea.attributes('enterkeyhint')).toBe('send')

      await textarea.setValue('send me')
      const enterEvent = new KeyboardEvent('keydown', { key: 'Enter', cancelable: true })
      const preventSpy = vi.spyOn(enterEvent, 'preventDefault')
      textarea.element.dispatchEvent(enterEvent)
      await nextTick()

      expect(preventSpy).toHaveBeenCalled()
      expect(wrapper.emitted('send')).toEqual([['send me']])

      wrapper.unmount()
    })

    it('keeps plain Enter sending on desktop even when mobileEnterToSend is off', async () => {
      _setPlatformForTest({ isTouchPrimary: false })
      ;(localConfig as Record<string, unknown>).mobileEnterToSend = false

      const wrapper = mountBar({ loading: false, currentSessionId: 's-desktop-1' })
      const textarea = wrapper.find('textarea.chat-textarea')
      expect(textarea.attributes('enterkeyhint')).toBe('send')

      await textarea.setValue('desktop msg')
      const enterEvent = new KeyboardEvent('keydown', { key: 'Enter', cancelable: true })
      textarea.element.dispatchEvent(enterEvent)
      await nextTick()

      expect(wrapper.emitted('send')).toEqual([['desktop msg']])

      wrapper.unmount()
    })

    it('does not emit an empty send for Ctrl+Enter in newline mode, and leaves Ctrl+Shift+Enter to the browser', async () => {
      _setPlatformForTest({ isTouchPrimary: true })
      ;(localConfig as Record<string, unknown>).mobileEnterToSend = false

      const wrapper = mountBar({ loading: false, currentSessionId: 's-mobile-3' })
      const textarea = wrapper.find('textarea.chat-textarea')

      // Empty composer: Ctrl+Enter must not emit 'send' (handleSendClick's rule).
      const emptyCtrlEnter = new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, cancelable: true })
      textarea.element.dispatchEvent(emptyCtrlEnter)
      await nextTick()
      expect(wrapper.emitted('send')).toBeFalsy()

      // Whitespace-only counts as empty too.
      await textarea.setValue('   ')
      textarea.element.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, cancelable: true }))
      await nextTick()
      expect(wrapper.emitted('send')).toBeFalsy()

      // Ctrl+Shift+Enter stays a newline: no send, and the default is not cancelled.
      await textarea.setValue('keep me')
      const shiftCtrlEnter = new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, shiftKey: true, cancelable: true })
      const preventSpy = vi.spyOn(shiftCtrlEnter, 'preventDefault')
      textarea.element.dispatchEvent(shiftCtrlEnter)
      await nextTick()
      expect(preventSpy).not.toHaveBeenCalled()
      expect(wrapper.emitted('send')).toBeFalsy()

      wrapper.unmount()
    })
  })

  describe('schedule send', () => {
    it('is disabled while the composer is empty', () => {
      const wrapper = mountBar({ currentSessionId: 's1' })
      expect(wrapper.find('.chat-schedule-btn').attributes('disabled')).toBeDefined()
    })

    it('enables once there is text and opens the picker', async () => {
      const wrapper = mountBar({ currentSessionId: 's1' })
      await wrapper.find('.chat-textarea').setValue('do a review')

      const btn = wrapper.find('.chat-schedule-btn')
      expect(btn.attributes('disabled')).toBeUndefined()

      await btn.trigger('click')
      expect(wrapper.findComponent(ScheduleSendPopover).props('show')).toBe(true)
    })

    it('forwards the picked instant to the panel as schedule-send', async () => {
      const wrapper = mountBar({ currentSessionId: 's1' })
      await wrapper.find('.chat-textarea').setValue('do a review')
      await wrapper.find('.chat-schedule-btn').trigger('click')

      const iso = new Date(Date.now() + 60 * 60 * 1000).toISOString()
      wrapper.findComponent(ScheduleSendPopover).vm.$emit('confirm', iso)
      await nextTick()

      expect(wrapper.emitted('schedule-send')).toEqual([[iso]])
      // The picker closes as soon as a time is chosen; the panel owns the rest.
      expect(wrapper.findComponent(ScheduleSendPopover).props('show')).toBe(false)
    })

    it('keeps the clock disabled when only whitespace is typed', async () => {
      const wrapper = mountBar({ currentSessionId: 's1' })
      await wrapper.find('.chat-textarea').setValue('   ')
      expect(wrapper.find('.chat-schedule-btn').attributes('disabled')).toBeDefined()
    })
  })

  // The "ask by the way" toolbar entry. It lives on the everyday action row, so
  // unlike a mid-reply shortcut it has to work both while the agent is replying
  // and after a finished answer — a completed paragraph raises just as many
  // questions as one still being written.
  describe('ask-by-the-way button', () => {
    beforeEach(() => {
      mockDialogPrompt.mockReset()
    })

    it('is on the toolbar and opens the question dialog', async () => {
      mockDialogPrompt.mockResolvedValue(null)
      const wrapper = mountBar({ currentSessionId: 's1' })

      const btn = wrapper.find('[data-action="btw"]')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('title')).toBe('Ask by the way')

      await btn.trigger('click')
      await flushPromises()
      expect(mockDialogPrompt).toHaveBeenCalledTimes(1)
      wrapper.unmount()
    })

    it('asks for a multi-line question where Enter breaks the line', async () => {
      mockDialogPrompt.mockResolvedValue(null)
      const wrapper = mountBar({ currentSessionId: 's1' })

      await wrapper.find('[data-action="btw"]').trigger('click')
      await flushPromises()

      // A side question is free text: Enter must insert a newline (Ctrl/Cmd+Enter
      // submits), otherwise a second line is impossible to type.
      const opts = mockDialogPrompt.mock.calls[0][1] as { enterInsertsNewline?: boolean; singleLine?: boolean }
      expect(opts.enterInsertsNewline).toBe(true)
      expect(opts.singleLine).toBeFalsy()
      wrapper.unmount()
    })

    it('tells the user the /btw command does the same thing', async () => {
      mockDialogPrompt.mockResolvedValue(null)
      const wrapper = mountBar({ currentSessionId: 's1' })

      await wrapper.find('[data-action="btw"]').trigger('click')
      await flushPromises()

      // The hint rides on the prompt call, so it reaches the shared dialog
      // without that dialog having to know what /btw is.
      const opts = mockDialogPrompt.mock.calls[0][1]
      expect(opts.hint).toContain('/btw')
      wrapper.unmount()
    })

    it('emits the trimmed question on the same event the /btw command uses', async () => {
      mockDialogPrompt.mockResolvedValue('  what did that paragraph mean?  ')
      const wrapper = mountBar({ currentSessionId: 's1' })

      await wrapper.find('[data-action="btw"]').trigger('click')
      await flushPromises()

      expect(wrapper.emitted('btw')).toEqual([['what did that paragraph mean?']])
      wrapper.unmount()
    })

    it('sends nothing when the dialog is cancelled or left blank', async () => {
      const wrapper = mountBar({ currentSessionId: 's1' })

      mockDialogPrompt.mockResolvedValue(null)
      await wrapper.find('[data-action="btw"]').trigger('click')
      await flushPromises()

      mockDialogPrompt.mockResolvedValue('   ')
      await wrapper.find('[data-action="btw"]').trigger('click')
      await flushPromises()

      expect(wrapper.emitted('btw')).toBeUndefined()
      wrapper.unmount()
    })

    it('is disabled without a session, since there is nothing to ask about', async () => {
      const wrapper = mountBar({ currentSessionId: '' })

      const btn = wrapper.find('[data-action="btw"]')
      expect(btn.attributes('disabled')).toBeDefined()
      // Clicking a disabled button must not reach the dialog either.
      await btn.trigger('click')
      await flushPromises()
      expect(mockDialogPrompt).not.toHaveBeenCalled()
      wrapper.unmount()
    })
  })

  // ── 总结经验 (summarize this conversation) ──────────────────────────────────
  //
  // The button is gated on the feature being able to run at all: an action that
  // can only fail has no place on the everyday row (the dock TAB keeps its
  // "not enabled, go to settings" banner — different surface, different job).
  describe('ChatInputBar — 总结经验', () => {
    // The component reads the module-level self-improvement store, which owns the
    // only copy of the switch/model state. Drive it through the real store so the
    // gating rule is exercised as shipped, not as a mocked boolean.
    //
    // That store is a module singleton (`status`, `statusLoaded`, `projectRoot`,
    // `inFlight`), so every case here resets it first — otherwise a case that
    // runs while a previous `refreshStatus()` is still in flight joins THAT
    // in-flight promise and asserts against another case's answer.
    let si: typeof import('@/plugins/selfimprove/store')
    beforeEach(async () => {
      si = await import('@/plugins/selfimprove/store')
      si._resetSelfImproveStore()
    })

    it('hides the button when the feature is off or no model is bound', async () => {
      const apiMock = vi.mocked(apiGet)
      apiMock.mockReset()

      // Disabled.
      apiMock.mockResolvedValue({ enabled: false, modelConfigured: true })
      await si.refreshStatus()
      let wrapper = mountBar({ currentSessionId: 's1' })
      expect(wrapper.find('[data-action="summarize-session"]').exists()).toBe(false)
      wrapper.unmount()

      // Enabled but nothing to call it with.
      apiMock.mockResolvedValue({ enabled: true, modelConfigured: false })
      await si.refreshStatus()
      wrapper = mountBar({ currentSessionId: 's1' })
      expect(wrapper.find('[data-action="summarize-session"]').exists()).toBe(false)
      wrapper.unmount()

      // Able to run: visible.
      apiMock.mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()
      wrapper = mountBar({ currentSessionId: 's1' })
      expect(wrapper.find('[data-action="summarize-session"]').exists()).toBe(true)
      wrapper.unmount()
    })

    it('is disabled without a session but stays visible', async () => {
      vi.mocked(apiGet).mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()
      const wrapper = mountBar({ currentSessionId: '' })
      const btn = wrapper.find('[data-action="summarize-session"]')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('disabled')).toBeDefined()
    })

    it('separates the short label from the long hover explanation', async () => {
      // The button's own wording (`title` / `aria-label`) is what the ActionBar
      // prints when the row folds it into the "more" menu, so it has to stay
      // short; the sentence that explains the feature rides on `data-tip`,
      // which the shared tooltip chip shows on hover.
      vi.mocked(apiGet).mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()
      const wrapper = mountBar({ currentSessionId: 's1' })
      const btn = wrapper.find('[data-action="summarize-session"]')

      const label = btn.attributes('title') ?? ''
      const hint = btn.attributes('data-tip') ?? ''
      // This spec's i18n table carries no `chat.actions.summarize*` keys, so the
      // values are the raw key paths — assert WHICH keys were chosen, not the
      // sentence (the real wording lives in the locale files).
      expect(label).toBe('chat.actions.summarizeSession')
      expect(hint).toBe('chat.actions.summarizeSessionHint')
      // The short name is also the accessible name.
      expect(btn.attributes('aria-label')).toBe(label)
      expect(hint).not.toBe(label)
    })

    it('summarizes the CURRENT session and reports the count without navigating', async () => {
      const apiMock = vi.mocked(apiGet)
      apiMock.mockReset()
      apiMock.mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()

      const postMock = vi.fn().mockResolvedValue({ suggestions: 2, skills: 1, memory: 1, confirmed: 0 })
      vi.mocked(apiPost).mockImplementation(postMock as never)
      mockToastShow.mockClear()

      const wrapper = mountBar({ currentSessionId: 'sess-42' })
      await wrapper.find('[data-action="summarize-session"]').trigger('click')
      await flushPromises()

      expect(postMock).toHaveBeenCalledTimes(1)
      expect(postMock.mock.calls[0][0]).toBe('/api/self-improve/sessions/sess-42/summary')
      // The scope rides along as `projectPath`. The SERVER ignores it (it reads
      // the owning project off the session row), but every other self-improve
      // endpoint takes the scope this way and dropping it here would silently
      // make this call the odd one out.
      expect(postMock.mock.calls[0][1]).toMatchObject({ projectPath: expect.any(String) })
      // The toast is the only feedback — the button deliberately does not
      // switch tabs, so this is where the count has to show up. This file's
      // i18n table has no entry for it, so the message stays an i18n key; what
      // the assertion must pin is WHICH message was chosen (the counted one,
      // not "nothing new").
      expect(mockToastShow).toHaveBeenCalled()
      expect(String(mockToastShow.mock.calls[0][0])).toBe('chat.actions.summarizeAdded')
      expect(mockToastShow.mock.calls[0][1]).toMatchObject({ type: 'success' })
      // Nothing navigated away from the conversation.
      expect(wrapper.emitted('open-session-tab')).toBeUndefined()
    })

    it('picks its own wording from the server msgKey instead of echoing the server text', async () => {
      vi.mocked(apiGet).mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()
      // The server localizes too, but its Accept-Language is not necessarily the
      // one the interface is showing: what it ships must NOT be printed as-is.
      vi.mocked(apiPost).mockRejectedValue(
        Object.assign(new Error('这段对话还没有可总结的内容'), { msgKey: 'SelfImproveNothingToSummarize' }),
      )
      mockToastShow.mockClear()

      const wrapper = mountBar({ currentSessionId: 'sess-43' })
      await wrapper.find('[data-action="summarize-session"]').trigger('click')
      await flushPromises()

      expect(String(mockToastShow.mock.calls[0][0])).toBe('selfImprove.summarize.nothing')
      expect(String(mockToastShow.mock.calls[0][0])).not.toContain('这段对话还没有')
      // The button must be usable again after a refusal.
      expect(wrapper.find('[data-action="summarize-session"]').attributes('disabled')).toBeUndefined()
    })

    it('falls back to the server sentence when the failure carries no msgKey', async () => {
      vi.mocked(apiGet).mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()
      // A dropped connection / a proxy error page: nothing classified to key off.
      vi.mocked(apiPost).mockRejectedValue(new Error('Failed to fetch'))
      mockToastShow.mockClear()

      const wrapper = mountBar({ currentSessionId: 'sess-44' })
      await wrapper.find('[data-action="summarize-session"]').trigger('click')
      await flushPromises()

      expect(String(mockToastShow.mock.calls[0][0])).toBe('Failed to fetch')
    })

    it('总结进行中再点一次被忽略：只发一次请求，结束后按钮恢复', async () => {
      const apiMock = vi.mocked(apiGet)
      apiMock.mockReset()
      apiMock.mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()
      let release: (v: unknown) => void = () => {}
      const postMock = vi.fn(() => new Promise((r) => { release = r }))
      vi.mocked(apiPost).mockImplementation(postMock as never)
      mockToastShow.mockClear()

      const wrapper = mountBar({ currentSessionId: 'sess-45' })
      await wrapper.find('[data-action="summarize-session"]').trigger('click')
      // In flight: the button is disabled and a second click must not post again.
      expect(wrapper.find('[data-action="summarize-session"]').attributes('disabled')).toBeDefined()
      await wrapper.find('[data-action="summarize-session"]').trigger('click')
      await flushPromises()
      expect(postMock).toHaveBeenCalledTimes(1)

      release({ suggestions: 1, skills: 1, memory: 0, confirmed: 0 })
      await flushPromises()
      expect(postMock).toHaveBeenCalledTimes(1)
      expect(wrapper.find('[data-action="summarize-session"]').attributes('disabled')).toBeUndefined()
    })

    // statusLoaded is part of the gate: `status` starts at DEFAULT_STATUS with
    // `enabled: false`, so gating on `enabled` alone would leave the button out
    // of the first paint on a page where the feature IS on, and then pop it in.
    // Before any status has landed the button stays hidden — the direction that
    // cannot offer an action with nothing behind it.
    it('stays hidden until the status has actually landed', async () => {
      // No refreshStatus() here: the store is at its default, unloaded state.
      const wrapper = mountBar({ currentSessionId: 's1' })
      expect(wrapper.find('[data-action="summarize-session"]').exists()).toBe(false)

      vi.mocked(apiGet).mockResolvedValue({ enabled: true, modelConfigured: true })
      await si.refreshStatus()
      await flushPromises()
      expect(wrapper.find('[data-action="summarize-session"]').exists()).toBe(true)
    })
  })
})
