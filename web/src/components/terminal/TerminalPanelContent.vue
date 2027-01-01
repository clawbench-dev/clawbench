<template>
  <div class="terminal-panel">

    <!-- Header row for the two states that have no tab bar to serve as one.
         Every other dock tab page keeps a header above its empty state; without
         this the terminal page is the only one whose top edge is bare (wide
         screens at least show the window controls up there, narrow screens
         show nothing at all). The tab bar takes over as the header as soon as a
         session exists — never both, so the one-row rule still holds. -->
    <div v-if="platformUnsupported || tabs.length === 0" class="terminal-empty-header">
      <span class="panel-header-icon" aria-hidden="true"><TerminalIcon :size="16" /></span>
      <span class="terminal-empty-title panel-header-title">{{ t('terminal.title') }}</span>
      <span class="terminal-empty-spacer"></span>
      <!-- Same two icons the tab bar carries (new tab + connection list), so
           the empty state's header is not missing the way to create a
           connection. Hidden on a platform without a terminal. -->
      <template v-if="!platformUnsupported">
        <button
          class="terminal-tab-add"
          data-action="new-tab"
          :disabled="!canCreateMore"
          @click="openAddMenu($event)"
          :title="canCreateMore ? t('terminal.newTab') : t('terminal.tabLimitReached')"
        >
          <PlusIcon :size="14" />
        </button>
        <button
          class="terminal-tab-conn"
          data-action="conn-list"
          @click="openConnList($event)"
          :title="t('terminal.connListButton')"
          :aria-label="t('terminal.connListButton')"
        >
          <ServerIcon :size="14" />
        </button>
      </template>
    </div>

    <!-- Platform unsupported state (top priority) -->
    <EmptyState
      v-if="platformUnsupported"
      :icon="TerminalIcon"
      :title="t('terminal.platformUnsupported')"
      :desc="t('terminal.platformUnsupportedDesc')"
    />

    <!-- Empty state when all tabs are closed -->
    <template v-else-if="tabs.length === 0">
    <EmptyState
      :icon="TerminalIcon"
      :title="t('terminal.noSessions')"
      :desc="t('terminal.noSessionsDesc')"
    >
      <template #action>
        <button class="fbtn fbtn--lg fbtn-primary" data-action="create-first-tab" @click="handleCreateTab">
          <PlusIcon :size="16" />
          <span>{{ t('terminal.createSession') }}</span>
        </button>
      </template>
    </EmptyState>

    <!-- Empty state extras: recent connections (one-click reconnect) + quick
         actions. Same state as the EmptyState above (no tabs, platform OK). -->
    <div class="terminal-empty-extras" data-role="empty-extras">
      <section class="terminal-empty-section">
        <h3 class="terminal-empty-heading">{{ t('terminal.emptyRecentTitle') }}</h3>
        <p v-if="recentConnections.length === 0" class="terminal-empty-hint">{{ t('terminal.emptyRecentEmpty') }}</p>
        <div v-else class="terminal-recent-list">
          <button
            v-for="r in recentConnections"
            :key="r.kind + ':' + r.id"
            type="button"
            class="terminal-recent-row"
            data-action="recent-connect"
            :data-id="r.id"
            :disabled="!!recentBusyId"
            @click="connectRecent(r)"
          >
            <span class="terminal-recent-icon" :class="'is-' + r.kind">
              <ArrowLeftRightIcon v-if="r.kind === 'ssh'" :size="14" />
              <CableIcon v-else :size="14" />
            </span>
            <span class="terminal-recent-text">
              <span class="terminal-recent-name">{{ r.name }}</span>
              <span class="terminal-recent-meta">{{ r.target }}</span>
            </span>
            <LoadingIndicator v-if="recentBusyId === r.kind + ':' + r.id" size="sm" inline />
          </button>
        </div>
      </section>

      <section class="terminal-empty-section">
        <h3 class="terminal-empty-heading">{{ t('terminal.emptyQuickTitle') }}</h3>
        <div class="terminal-quick-grid">
          <button type="button" class="terminal-quick-btn" data-action="quick-new-ssh" @click="openSshDialog">
            <ArrowLeftRightIcon :size="16" />
            <span>{{ t('terminal.emptyQuickSsh') }}</span>
          </button>
          <button type="button" class="terminal-quick-btn" data-action="quick-new-serial" @click="openSerialDialog">
            <CableIcon :size="16" />
            <span>{{ t('terminal.emptyQuickSerial') }}</span>
          </button>
          <button type="button" class="terminal-quick-btn" data-action="quick-manage-ssh" @click="openSshManage">
            <SettingsIcon :size="16" />
            <span>{{ t('terminal.emptyQuickManage') }}</span>
          </button>
          <button type="button" class="terminal-quick-btn" data-action="quick-local" @click="handleCreateTab">
            <TerminalIcon :size="16" />
            <span>{{ t('terminal.emptyQuickLocal') }}</span>
          </button>
        </div>
      </section>
    </div>
    </template>

    <template v-else>
    <!-- Tab bar (replaces old header) -->
    <div class="terminal-tab-bar" @mousedown="onBarMouseDown">
      <span class="panel-header-icon" aria-hidden="true"><TerminalIcon :size="16" /></span>
      <div class="terminal-tab-list">
        <div
          v-for="tab in tabs"
          :key="tab.id"
          class="terminal-tab"
          :class="{ active: tab.id === activeTabId }"
          :data-session-id="tab.sessionId || ''"
          @click="handleTabClick(tab.id)"
        >
          <span v-if="tab.kind === 'ssh'" class="terminal-tab-kind" :title="t('terminal.sshMenuLabel')">
            <ArrowLeftRightIcon :size="11" />
          </span>
          <span class="terminal-tab-title" :title="tab.cwd || tab.sshTarget">{{ tab.title }}</span>
          <span
            v-if="tab.hasUnread && tab.id !== activeTabId"
            class="terminal-tab-unread-dot"
            :title="t('terminal.unreadOutput')"
          ></span>
          <button class="terminal-tab-menu-btn" @click.stop="openTabMenu($event, tab)" :title="t('terminal.title')">
            <MoreVerticalIcon :size="12" />
          </button>
        </div>
      </div>
      <button
        class="terminal-tab-add"
        data-action="new-tab"
        :class="{ disabled: !canCreateMore }"
        :disabled="!canCreateMore"
        @click="openAddMenu($event)"
        :title="canCreateMore ? t('terminal.newTab') : t('terminal.tabLimitReached')"
      >
        <PlusIcon :size="14" />
      </button>
      <button
        class="terminal-tab-conn"
        data-action="conn-list"
        @click="openConnList($event)"
        :title="t('terminal.connListButton')"
        :aria-label="t('terminal.connListButton')"
      >
        <ServerIcon :size="14" />
      </button>
    </div>

    <!-- New-tab menu: a local shell on the server, or an SSH connection to any
         machine the server can reach. Anchored on the "+" button. -->
    <PopupMenu
      v-model:show="showAddMenu"
      :target-element="addMenuTarget"
      :max-width="220"
      :menu-items-count="3"
      anchor="right"
    >
      <button class="add-menu-item" data-action="new-local-tab" @click="handleCreateTab">
        <TerminalIcon :size="14" class="add-menu-icon" />
        <span class="add-menu-text">
          <span>{{ t('terminal.localMenuLabel') }}</span>
          <small>{{ t('terminal.localMenuHint') }}</small>
        </span>
      </button>
      <button class="add-menu-item" data-action="new-ssh-tab" @click="openSshDialog">
        <ArrowLeftRightIcon :size="14" class="add-menu-icon" />
        <span class="add-menu-text">
          <span>{{ t('terminal.sshMenuLabel') }}</span>
          <small>{{ t('terminal.sshMenuHint') }}</small>
        </span>
      </button>
      <button class="add-menu-item" data-action="new-serial-tab" @click="openSerialDialog">
        <CableIcon :size="14" class="add-menu-icon" />
        <span class="add-menu-text">
          <span>{{ t('terminal.serialMenuLabel') }}</span>
          <small>{{ t('terminal.serialMenuHint') }}</small>
        </span>
      </button>
    </PopupMenu>

    <!-- Upload progress for files dropped onto the terminal (shared state with
         the file manager, which is never visible at the same time). Renders
         through the same TransferProgressBar the download bar uses. -->
    <UploadProgressBar
      :visible="dirUploading"
      :progress="dirUploadProgress"
      :done="dirUploadDone"
      :total="dirUploadTotal"
      :speed="dirUploadSpeed"
      @cancel="cancelDirUpload"
    />

    <!-- Terminal viewport — one container per tab -->
    <div class="terminal-viewport" v-on="terminalDropHandlers">
      <div
        v-for="tab in tabs"
        :key="tab.id"
        v-show="tab.id === activeTabId"
        :ref="(el) => setTabContainer(tab.id, el as HTMLElement | null)"
        class="terminal-container"
        @click.self="onContainerSelfClick"
      >
        <!-- Rebuild overlay (per-tab) -->
        <div v-if="rebuildingTabId === tab.id" class="terminal-rebuild-overlay">
          <LoadingIndicator size="md" />
          <span>{{ t('terminal.rebuilding') }}</span>
        </div>

        <!-- Error overlay (per-tab). The shared EmptyState — glyph + title +
             reason + the shared pill, the same shape as the mail list's
             failure state — over an opaque panel surface. This used to be the
             one "broken" surface in the app that looked nothing like the
             others: a lone white line and a self-styled button on a black
             veil. -->
        <EmptyState
          v-if="tab.id === activeTabId && isTabError(tab)"
          class="terminal-error-overlay"
          :icon="UnplugIcon"
          :title="t('terminal.errorTitle')"
          :desc="getTabErrorMessage(tab)"
        >
          <template v-if="isTabCanReconnect(tab)" #action>
            <button class="fbtn fbtn-primary" data-action="terminal-reconnect" @click="handleReconnect(tab)">
              <RefreshCwIcon :size="14" />
              <span>{{ t('terminal.reconnect') }}</span>
            </button>
          </template>
        </EmptyState>

        <!-- Gesture hint overlay -->
        <Transition name="gesture-hint">
          <div v-if="gestureHint" class="gesture-hint">{{ gestureHint }}</div>
        </Transition>
      </div>

      <!-- Drop-to-upload overlay. Inside the viewport (not the panel) so it
           covers the terminal area only, and only exists when a tab is open.
           Uses `chat.attach.dropToUpload` ("Drop to upload"), NOT the file
           manager's `file.dropToUpload` ("Drop to upload to current folder"):
           the file manager drops into the browsed directory, while this one
           drops into the shell's live cwd — a target the user cannot see in the
           terminal, so naming a "current folder" would be misleading. -->
      <DropOverlay :visible="terminalFileDrop.dropActive.value" :label="t('chat.attach.dropToUpload')" />
    </div>

    <!-- Bottom toolbar. ONE row on both layouts: the function buttons are
         always here (desktop has no other place for them any more — the tab
         bar keeps only "+"), while the virtual-key strip is touch-only and
         takes the left end of the same row. -->
    <div class="terminal-toolbar" @mousedown="onBarMouseDown">
      <!-- Symbol bar (toggleable, above main toolbar; touch only) -->
      <Transition name="symbol-bar">
        <div v-if="isTouchPrimary && showSymbolBar" class="symbol-bar">
          <div class="scroll-wrapper" :class="{ 'scroll-fade-left': symbolBarScrollFade.left, 'scroll-fade-right': symbolBarScrollFade.right }">
            <div ref="symbolBarScrollRef" class="symbol-bar-scroll" @scroll="updateSymbolBarScrollFade">
              <button v-for="sym in selectedSymbols" :key="sym.id" class="toolbar-btn btn-symbol" @click="handleSymbolClick(sym.char!)">{{ sym.label }}</button>
            </div>
          </div>
        </div>
      </Transition>

      <!-- Main toolbar row -->
      <div class="main-toolbar-row">
        <!-- Touch-only: interaction mode + symbol bar toggle. On desktop there
             are no virtual keys for either of them to govern. -->
        <template v-if="isTouchPrimary">
          <button class="toolbar-btn modifier gesture-toggle btn-func" :class="{ active: gestures.mode.value === 'gesture', 'mode-selection': gestures.mode.value === 'selection' }" @click="handleModeCycle" @contextmenu.prevent :title="t('terminal.modes')">
            <EyeIcon v-if="gestures.mode.value === 'browse'" :size="14" />
            <HandIcon v-else-if="gestures.mode.value === 'gesture'" :size="14" />
            <TextCursorInputIcon v-else :size="14" />
          </button>
          <button class="toolbar-btn modifier gesture-toggle btn-func" :class="{ active: showSymbolBar }" @click="toggleSymbolBar()" @contextmenu.prevent :title="t('terminal.symbols')">
            <OmegaIcon :size="14" />
          </button>
        </template>
        <ActionBar ref="toolbarScrollRef" class="toolbar-scroll" mode="scroll" :gap="0" v-tip>
          <!-- Virtual keys: touch only (desktop types on the real keyboard). -->
          <template v-if="isTouchPrimary">
            <button
              v-for="def in visibleKeys"
              :key="def.id"
              class="toolbar-btn"
              :class="toolbarBtnClass(def)"
              @click="handleToolbarKeyClick(def)"
              @contextmenu.prevent
              :title="def.label"
            >
              <template v-if="def.id === 'shift_tab'"><span class="shift-tab-label">Shift</span><span class="shift-tab-label">Tab</span></template>
              <template v-else>{{ def.label }}</template>
            </button>
          </template>
          <!-- Function buttons: BOTH layouts (input / quick commands / open
               current directory / theme / help). Key config is touch-only —
               it edits the virtual-key strip, which desktop does not have. -->
          <div class="key-group btn-func-group">
            <button ref="clipboardBtnRef" class="toolbar-btn btn-action btn-func" data-action="input" @click="openInput" :title="t('terminal.input')">
              <PenLineIcon :size="14" />
            </button>
            <button ref="cmdBtnRef" class="toolbar-btn btn-action btn-func" data-action="quick-commands" @click="openCommands" :title="t('terminal.quickCommands')">
              <ZapIcon :size="14" />
            </button>
            <!-- The live cwd is a LOCAL PTY property: an SSH tab has no local
                 process to probe, so hide the button there too (the server-side
                 cwdProbeSupported capability is global, not per-tab). -->
            <template v-if="cwdProbeSupported === true && !isSshTab">
              <button v-if="!isSerialTab" class="toolbar-btn btn-action btn-func" data-action="open-current-dir" @click="openCurrentDirInFileManager" :title="t('terminal.openCurrentDir')">
                <FolderOpenIcon :size="14" />
              </button>
            </template>
            <button class="toolbar-btn btn-action btn-func" data-action="theme" @click="openThemeMenu" :title="t('terminal.theme')">
              <PaletteIcon :size="14" />
            </button>
            <!-- Settings button (touch only: configures the virtual keys) -->
            <button v-if="isTouchPrimary" class="toolbar-btn btn-action btn-func" data-action="key-config" @click="keyConfigDrawer.open()" :title="t('terminal.keyConfigTitle')">
              <KeyboardIcon :size="14" />
            </button>
            <!-- Help button -->
            <button class="toolbar-btn btn-action btn-func" data-action="help" @click="helpDrawer.open()" :title="t('terminal.helpTitle')">
              <CircleHelpIcon :size="14" />
            </button>
          </div>
        </ActionBar>
      </div>
    </div>
    </template>

    <!-- Connection-list menu (anchored on the tab bar's server button). Mounted
         OUTSIDE the v-else branch: the empty state's quick actions also open
         the connect dialogs / manager, so these must exist with or without a
         tab open. -->
    <ConnectionListMenu
      :show="showConnList"
      :target-element="connListTarget"
      @update:show="showConnList = $event"
      @connected="onConnectionListConnected"
      @new-ssh="openSshDialog"
      @new-serial="openSerialDialog"
      @manage-ssh="openSshManage"
    />

    <!-- SSH connect dialog (P1: connect only, nothing saved) -->
    <SshConnectDialog
      :open="showSshDialog"
      :cols="activeTab?.xterm?.cols ?? 80"
      :rows="activeTab?.xterm?.rows ?? 24"
      @close="showSshDialog = false"
      @connected="onSshConnected"
      @manage="openSshManage"
    />

    <!-- SSH connection manager drawer (list + create / edit / test / delete / import) -->
    <SshConnectionsDrawer
      :open="showSshManage"
      @close="showSshManage = false"
      @changed="onSshConnectionsChanged"
    />

    <!-- Serial connect dialog (a UART on a device, shown raw in a tab) -->
    <SerialConnectDialog
      :open="showSerialDialog"
      @close="showSerialDialog = false"
      @connected="onSerialConnected"
    />

    <!-- Quick commands popup -->
    <PopupMenu v-model:show="showCommands" :target-element="cmdBtnRef" :max-width="commandsMenuMaxWidth" :max-height="440" :menu-items-count="visibleCommands.length + 1">
      <div class="quick-send-title">{{ t('terminal.quickCommands') }}</div>
      <button v-for="cmd in visibleCommands" :key="cmd.id" class="quick-send-item" @click="executeCommand(cmd)">
        <span class="qs-label">{{ cmd.label }}</span>
        <span class="qs-cmd" :title="cmd.command">{{ cmd.command }}</span>
      </button>
      <div class="quick-send-divider" />
      <button class="quick-send-item" @click="openEditDialog">
        <SettingsIcon :size="14" /> {{ t('terminal.editCommands') }}
      </button>
    </PopupMenu>

    <!-- Terminal input drawer -->
    <TerminalInputDrawer :open="inputDrawer.effectiveOpen.value" @close="inputDrawer.close()" @input="inputToTerminal" />

    <!-- Terminal help drawer -->
    <TerminalHelpDrawer
      :open="helpDrawer.effectiveOpen.value"
      :gestures="isTouchPrimary"
      :app-mode="volumeKeysSupported"
      :mac="isMacDesktopUA"
      :copy-on-select="copyOnSelect"
      @close="helpDrawer.close()"
    />

    <!-- Tab three-dot menu -->
    <TerminalTabMenu
      v-model:show="showTabMenu"
      :target-element="tabMenuTarget"
      :cwd="tabMenuCwd"
      @close="handleTabMenuClose"
      @copy-path="handleTabMenuCopyPath"
      @close-all="handleTabMenuCloseAll"
    />

    <!-- Quick command edit dialog — only open when terminal tab is active -->
    <QuickCommandDrawer :open="quickCmdDrawer.effectiveOpen.value" @close="quickCmdDrawer.close()" @insert="insertCommand" />

    <!-- Key config drawer — only open when terminal tab is active -->
    <KeyConfigDrawer
      :open="keyConfigDrawer.effectiveOpen.value"
      @close="keyConfigDrawer.close()"
      @saved="onKeyConfigSaved"
    />

    <!-- Terminal theme picker -->
    <PopupMenu
      v-model:show="themeMenuOpen"
      :target-element="themeMenuTarget"
      :max-width="240"
      :max-height="440"
      :menu-items-count="6"
      anchor="right"
      app-surface
    >
      <div class="theme-picker app-menu-column" @click.stop>
        <div class="app-menu-title">{{ t('terminal.theme') }}</div>
        <div v-if="themeLoading" class="theme-picker-status">{{ t('terminal.themeLoading') }}</div>
        <div v-else-if="themeLoadError" class="theme-picker-status theme-picker-error">
          <span>{{ t('terminal.themeLoadFailed') }}</span>
          <button class="theme-retry-btn" @click="ensureThemesLoaded">{{ t('common.retry') }}</button>
        </div>
        <div v-else class="app-menu-scroll">
          <button
            class="theme-item"
            :class="{ active: themeSelection === TERMINAL_THEME_AUTO }"
            :style="autoThemePreviewStyle"
            @click="selectTheme(TERMINAL_THEME_AUTO)"
          >
            <span class="theme-swatch theme-swatch--auto" aria-hidden="true"></span>
            <span class="theme-item-name">{{ t('terminal.themeFollowApp') }}</span>
            <component :is="autoThemeIsDark ? Moon : Sun" :size="12" class="theme-item-base-icon" />
          </button>
          <button
            v-for="id in SORTED_THEME_IDS"
            :key="id"
            class="theme-item"
            :class="{ active: themeSelection === id }"
            :style="getTerminalThemePreviewStyle(id)"
            @click="selectTheme(id)"
          >
            <span class="theme-swatch" aria-hidden="true"></span>
            <span class="theme-item-name">{{ formatThemeName(id) }}</span>
            <component :is="isTerminalThemeDark(id) ? Moon : Sun" :size="12" class="theme-item-base-icon" />
          </button>
        </div>
      </div>
    </PopupMenu>

  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, reactive, onMounted, onBeforeUnmount, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import '@xterm/xterm/css/xterm.css'
// The empty-state and error-overlay actions are `.fbtn` pills; this panel
// draws them itself (the create-session and reconnect buttons), so it loads
// their stylesheet rather than relying on some other panel being mounted.
import '@/assets/modal-footer-btn.css'

import PopupMenu from '@/components/common/PopupMenu.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import DropOverlay from '@/components/common/DropOverlay.vue'
import UploadProgressBar from '@/components/common/UploadProgressBar.vue'
import QuickCommandDrawer from '@/components/terminal/QuickCommandDrawer.vue'
import KeyConfigDrawer from '@/components/terminal/KeyConfigDrawer.vue'
import TerminalInputDrawer from '@/components/terminal/TerminalInputDrawer.vue'
import TerminalHelpDrawer from '@/components/terminal/TerminalHelpDrawer.vue'
import TerminalTabMenu from '@/components/terminal/TerminalTabMenu.vue'
import SshConnectDialog from '@/components/terminal/SshConnectDialog.vue'
import SerialConnectDialog from '@/components/terminal/SerialConnectDialog.vue'
import SshConnectionsDrawer from '@/components/terminal/SshConnectionsDrawer.vue'
import ConnectionListMenu from '@/components/terminal/ConnectionListMenu.vue'
import { useTerminalTabs, type TerminalTab } from '@/composables/useTerminalTabs'
import { readTerminalTabs, saveTerminalTabs } from '@/utils/terminalProjectTabs'
import { readRecentConnections, rememberRecentConnection, type RecentConnection } from '@/utils/terminalRecentConnections'
import { connectSshById, connectSerialMapping } from '@/utils/terminalConnect'
import { detectDangerousCommand, type DangerKind } from '@/utils/dangerousCommand'
import type { Terminal as TerminalType, ITheme } from '@xterm/xterm'
import { copyText, readClipboardText } from '@/utils/clipboard.ts'
import { isCopySelectionShortcut, isPasteSelectionShortcut } from '@/utils/terminalClipboardUtils'
import { useTerminalCopyOnSelect } from '@/composables/useTerminalCopyOnSelect'
import ActionBar from '@/components/common/ActionBar.vue'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import { useTabDrawer } from '@/composables/useTabDrawer'
import { useTerminalViewport } from '@/composables/useTerminalViewport'
import { useTerminalKeys, type ModifierKey } from '@/composables/useTerminalKeys'
import { useTerminalFileDrop } from '@/composables/useTerminalFileDrop'
import { useTerminalStatus } from '@/composables/useTerminalStatus'
import { fetchTerminalCwd } from '@/utils/terminalCwd'
import { useFileUpload } from '@/composables/useFileUpload'
import { selectionCellsToSelect, shouldPreventTerminalContextMenu, useTerminalGestures } from '@/composables/useTerminalGestures'
import { terminalSelectionAnchor } from '@/utils/terminalSelectionAnchor'
import { useToast } from '@/composables/useToast'
import { useQuickCommands } from '@/composables/useQuickCommands'
import { usePlatformDetect, isMacDesktopUA } from '@/composables/usePlatformDetect'
import { useAppMode } from '@/composables/useAppMode'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { getNative, supportsNativeVolumeKeys } from '@/utils/clawbenchNative'
import { useKeyConfig } from '@/composables/useKeyConfig'
import { useDialog } from '@/composables/useDialog'
import { store } from '@/stores/app'
import {
  DEFAULT_FONT_SIZE,
  canReconnect as canReconnectUtil,
  errorDisplayMessage as errorDisplayMessageUtil,
  showErrorOverlay as showErrorOverlayUtil,
} from '@/utils/terminalFontUtils'
import { localConfig, setLocalConfig, useSettingsConfig } from '@/composables/useSettingsConfig'
import { buildDualFontStack, DEFAULT_TERMINAL_MONO_STACK, ensureFontLoaded, isBundledChoice, MONO_FONT_CHOICES } from '@/utils/fontConfig'
// xterm is canvas-rendered, so it cannot follow the root font size on its own —
// the UI scale has to be applied to its `fontSize` option explicitly.
import { readAppliedUIScale, UI_SCALE_EVENT } from '@/utils/uiScale'
import { shouldAutoRefocusTerminal, shouldInstallTerminalBlurRefocus } from '@/utils/terminalBlurUtils'
import type { KeyDef } from '@/utils/terminalKeyDefs'
import {
  TERMINAL_THEME_AUTO,
  TERMINAL_THEME_STORAGE_KEY,
  SORTED_THEME_IDS,
  formatThemeName,
  loadThemesModule,
  resolveTheme,
  resolveThemeSync,
  resolveAutoThemeSync,
  isAppDarkTheme,
  darkTheme,
  lightTheme,
} from '@/utils/terminalThemes'

import { Zap as ZapIcon, Hand as HandIcon, Omega as OmegaIcon, Plus as PlusIcon, MoreVertical as MoreVerticalIcon, SquareTerminal as TerminalIcon, Keyboard as KeyboardIcon, PenLine as PenLineIcon, Eye as EyeIcon, TextCursorInput as TextCursorInputIcon, Palette as PaletteIcon, CircleHelp as CircleHelpIcon, Settings as SettingsIcon, Sun, Moon, FolderOpen as FolderOpenIcon, Unplug as UnplugIcon, RefreshCw as RefreshCwIcon, ArrowLeftRight as ArrowLeftRightIcon, Cable as CableIcon, Server as ServerIcon } from 'lucide-vue-next'
const props = defineProps<{
  requestedCwd?: string | null
  active?: boolean
  platformUnsupported?: boolean
  /** A command to type + submit once a shell is connected (auth banner action). */
  pendingCommand?: string | null
  /** A serial mapping the port-mapping panel asked to open as a serial tab. */
  pendingSerial?: { localPort: number; name?: string } | null
}>()

const emit = defineEmits<{
  open: []
  'cwd-handled': []
  'command-handled': []
  'serial-handled': []
}>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
// The global quote bar. A terminal selection never reaches the global
// selectionchange handler (xterm sets user-select:none), so this component
// pushes its selection in explicitly — see updateSelectionFromTerm.
const quoteQuestion = useQuoteQuestion()
const { getServerValueWithDefault } = useSettingsConfig()
// Aggregate upload progress for files dropped onto the terminal. The state is a
// module-level singleton inside useFileUpload, so the file manager shares it.
const { dirUploading, dirUploadProgress, dirUploadSpeed, dirUploadDone, dirUploadTotal, cancelDirUpload } = useFileUpload()

// Font size, in DESIGN px: the stored value is the size at 100% UI scale.
//
// xterm renders to a canvas and cannot read CSS variables, so unlike every
// other element it does not follow the root font size on its own. Without this
// multiplication the terminal stayed physically tiny while the rest of the UI
// grew — the one surface the font-driven scaling missed.
//
// The stored value stays a design value on purpose: the Settings slider keeps
// meaning "12 at 100%", and the pinch/wheel zoom keeps stepping by whole design
// px, so both read the same at every scale.
const fontSizeDesign = ref<number>((localConfig.terminalFontSize as number) || DEFAULT_FONT_SIZE)

/** The applied UI scale, kept current through `UI_SCALE_EVENT`. */
const uiScale = ref(readAppliedUIScale())

/** Font size actually handed to xterm, in CSS px. */
const fontSize = computed(() => Math.max(1, fontSizeDesign.value * uiScale.value))

// Font family follows the Settings → Appearance mono font choice (+fallback).
// xterm is canvas-rendered and cannot read CSS vars, so resolve the stored
// choices to a concrete stack (default stack when both are 'default').
const fontFamily = computed(() => buildDualFontStack(
  localConfig.fontMono as string,
  localConfig.fontMonoFallback as string,
  DEFAULT_TERMINAL_MONO_STACK,
))

// Max sessions from server config
const maxSessions = computed(() => {
  const val = getServerValueWithDefault('terminal.max_sessions')
  return typeof val === 'number' ? val : 10
})

function applyFontSize(size: number) {
  const MIN = 8, MAX = 28
  const clamped = Math.max(MIN, Math.min(MAX, size))
  // `size` is a DESIGN size (the pinch/wheel step and the slider both speak in
  // design px), so it goes to the design ref; xterm gets the scaled value.
  fontSizeDesign.value = clamped
  setLocalConfig('terminalFontSize', clamped)
  tabManager.updateFontSize(fontSize.value)
  // Fit active terminal after font change
  const active = tabManager.activeTab.value
  if (active?.fitAddon) {
    requestAnimationFrame(() => {
      try { active.fitAddon?.fit() } catch { /* ignore */ }
    })
  }
}

// Refs
const gestureHint = ref('')
let gestureHintTimer: ReturnType<typeof setTimeout> | null = null
const showCommands = ref(false)
// 窗口够宽时 260 会把命令那一列挤成省略号；窄屏保持原值。门槛复用
// useWideScreenLayout 的 isWideScreen（与 ChatInputBar 一致）。
const { isWideScreen } = useWideScreenLayout()
const commandsMenuMaxWidth = computed(() => (isWideScreen.value ? 420 : 260))
const cmdBtnRef = ref<HTMLElement | null>(null)
const clipboardBtnRef = ref<HTMLElement | null>(null)
const showSymbolBar = ref(false)
const rebuildingTabId = ref<string | null>(null)

// Scroll fade state for toolbar and symbol bar

const symbolBarScrollFade = reactive({ left: false, right: false })

function computeScrollFade(el: HTMLElement): { left: boolean; right: boolean } {
  const { scrollLeft, scrollWidth, clientWidth } = el
  return {
    left: scrollLeft > 2,
    right: scrollLeft + clientWidth < scrollWidth - 2,
  }
}

function updateSymbolBarScrollFade(e: Event) {
  const el = e.currentTarget as HTMLElement
  const fade = computeScrollFade(el)
  symbolBarScrollFade.left = fade.left
  symbolBarScrollFade.right = fade.right
}

// Refs for scroll containers. The tool strip is an ActionBar: it owns its own
// scroller, drag-to-scroll, edge fades and the label decision.
const toolbarScrollRef = ref<{ measure: () => void } | null>(null)
const symbolBarScrollRef = ref<HTMLElement | null>(null)

function refreshToolbarFade() {
  toolbarScrollRef.value?.measure()
}

// Tab menu state
const showTabMenu = ref(false)
const tabMenuTarget = ref<HTMLElement | null>(null)
const tabMenuTabId = ref<string | null>(null)
const tabMenuCwd = ref('')

// New-tab menu + SSH connect dialog (SSH tabs, P1: connect only)
const showAddMenu = ref(false)
const addMenuTarget = ref<HTMLElement | null>(null)
const showConnList = ref(false)
const connListTarget = ref<HTMLElement | null>(null)
const showSshDialog = ref(false)
const showSshManage = ref(false)
const showSerialDialog = ref(false)
const recentConnections = ref<RecentConnection[]>(readRecentConnections())
const recentBusyId = ref('')

// Symbol bar — config-driven
const { selectedKeys, selectedSymbols, fetchConfig: fetchKeyConfig } = useKeyConfig()
const keyConfigDrawer = useTabDrawer('terminal')
const inputDrawer = useTabDrawer('terminal')
const helpDrawer = useTabDrawer('terminal')

/** Keys visible in the toolbar — always show all keys; gesture inputs display on-screen hints via onGestureHint. */
const visibleKeys = computed(() => selectedKeys.value)

function handleSymbolClick(sym: string) {
  activeTab.value?.session.sendInput(sym)
  focusTerminalOnDesktop()
}

function toggleSymbolBar() {
  showSymbolBar.value = !showSymbolBar.value
  focusTerminalOnDesktop()
}

function openCommands() {
  showCommands.value = !showCommands.value
}

function onKeyConfigSaved() {
  keyConfigDrawer.close()
}

async function openInput() {
  inputDrawer.open()
}

function inputToTerminal(text: string) {
  if (!text) return
  // The drawer bypasses the keystroke tracker, so the confirmation has to be
  // raised here; `onInputLine: false` tells the dialog the text has not been
  // sent yet.
  const danger = detectDangerousCommand(text)
  if (danger) {
    void askDangerConfirmation({
      tabId: activeTab.value?.id ?? '',
      command: text,
      reason: danger,
      onInputLine: false,
    })
    return
  }
  activeTab.value?.session.sendInput(text + '\r')
  toast.show(t('terminal.inputSent'), { icon: 'copy', type: 'success', duration: 1200 })
}

function handleModeCycle() {
  gestures.cycleMode()
  const m = gestures.mode.value
  const label = m === 'browse' ? t('terminal.modeBrowse') : m === 'gesture' ? t('terminal.modeGesture') : t('terminal.modeSelection')
  const icon = m === 'browse' ? 'eye' : m === 'gesture' ? 'hand' : 'cut'
  toast.show(label, { icon, type: 'info', duration: 1200 })
  // Do not focus the terminal here: toggling between browse/gesture/selection
  // modes is a toolbar UI toggle and must not pop up the soft keyboard.
}

// Build WS URL for a given CWD, with optional initial terminal dimensions.
// cols/rows are sent as query params so the PTY starts at the correct size
// instead of the default 80×24 — TUI apps (vim, claude, htop) then render
// full-size from the start without waiting for fit()+resize.
function getWsUrl(cwd?: string, cols?: number, rows?: number, kind?: 'local' | 'ssh' | 'serial') {
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
  const params: string[] = []
  if (cwd) params.push(`cwd=${encodeURIComponent(cwd)}`)
  if (cols && cols > 0) params.push(`cols=${cols}`)
  if (rows && rows > 0) params.push(`rows=${rows}`)
  // `kind=ssh` / `kind=serial` tells the server this tab is reattaching to a
  // remote session: if that session is gone, answer ssh_session_ended instead
  // of starting a local shell on the server. Omitted for local tabs.
  if (kind === 'ssh') params.push('kind=ssh')
  if (kind === 'serial') params.push('kind=serial')
  const query = params.length ? `?${params.join('&')}` : ''
  return `${proto}//${location.host}/api/terminal/ws${query}`
}

// Theme
// Every new session reads its theme from here. It must respect the user's
// selection (not just app dark/light), so newly created tabs inherit the
// chosen terminal theme instead of falling back to the app default.
// Auto 模式用模块级缓存同步匹配最接近 App 主题背景色的终端主题（不依赖
// allThemes ref — 该 ref 只在打开调色板菜单时赋值，applyTheme 不会回填，
// 否则第二个 tab 会落到默认主题）。固定主题由 resolveThemeSync 解析，
// 需 xterm-theme 已加载（onMounted applyTheme / 调色板菜单会预热）。
function getXtermTheme(): Record<string, unknown> {
  if (themeSelection.value === TERMINAL_THEME_AUTO) {
    return resolveAutoThemeSync(isAppDarkTheme()) as Record<string, unknown>
  }
  return resolveThemeSync(themeSelection.value, isAppDarkTheme()) as Record<string, unknown>
}

// Terminal theme state + selection (persisted to localConfig)
const themeSelection = ref<string>((localConfig.terminalTheme as string) || TERMINAL_THEME_AUTO)
const themeMenuOpen = ref(false)
const themeMenuTarget = ref<HTMLElement | null>(null)
const themeLoading = ref(false)
const themeLoadError = ref(false)
const allThemes = ref<Record<string, ITheme> | null>(null)

async function ensureThemesLoaded() {
  if (allThemes.value || themeLoading.value) return
  themeLoading.value = true
  themeLoadError.value = false
  try {
    allThemes.value = await loadThemesModule()
  } catch {
    themeLoadError.value = true
  } finally {
    themeLoading.value = false
  }
}

async function applyTheme(selection: string) {
  themeSelection.value = selection
  setLocalConfig(TERMINAL_THEME_STORAGE_KEY, selection)
  const theme = await resolveTheme(selection, isAppDarkTheme(), allThemes.value)
  tabManager.updateTheme(theme as Record<string, unknown>)
  document.documentElement.style.setProperty('--terminal-bg', theme.background || '')
}

function openThemeMenu(e: Event) {
  themeMenuTarget.value = e.currentTarget as HTMLElement
  themeMenuOpen.value = true
  ensureThemesLoaded()
}

function selectTheme(selection: string) {
  themeMenuOpen.value = false
  applyTheme(selection)
}

// React to terminal theme changes made from the Settings panel. The palette
// button routes through applyTheme() directly; the settings save only calls
// setLocalConfig('terminalTheme'), so this watcher keeps existing sessions in
// sync and keeps themeSelection current (which getXtermTheme reads for new
// sessions). applyTheme also warms the xterm-theme cache so freshly created
// sessions resolve the chosen fixed theme synchronously.
watch(() => localConfig.terminalTheme, (selection) => {
  if (typeof selection !== 'string') return
  if (selection === themeSelection.value) return
  applyTheme(selection).catch(() => {})
})

// Theme preview helpers. These feed assets/theme-picker.css, which renders a
// neutral row carrying only a colour swatch and the sun/moon tint — so the
// theme's foreground colour is not needed here.
const autoThemeIsDark = computed(() => isAppDarkTheme())

const autoThemePreviewStyle = computed(() => {
  const t = autoThemeIsDark.value ? darkTheme : lightTheme
  return {
    '--tterm-preview-bg': t.background,
    '--tterm-preview-accent': t.cursor || t.foreground,
  }
})

function isTerminalThemeDark(id: string): boolean {
  if (!allThemes.value) return true
  const t = allThemes.value[id]
  if (!t || !t.background) return true
  const bg = t.background as string
  // Parse hex color luminance
  const hex = bg.replace('#', '')
  if (hex.length !== 6) return true
  const r = parseInt(hex.substring(0, 2), 16)
  const g = parseInt(hex.substring(2, 4), 16)
  const b = parseInt(hex.substring(4, 6), 16)
  const luminance = (0.299 * r + 0.587 * g + 0.114 * b) / 255
  return luminance < 0.5
}

function getTerminalThemePreviewStyle(id: string): Record<string, string> | undefined {
  if (!allThemes.value) return undefined
  const t = allThemes.value[id] as { background?: string; foreground?: string; cursor?: string } | undefined
  if (!t || !t.background) return undefined
  return {
    '--tterm-preview-bg': t.background,
    '--tterm-preview-accent': t.cursor || t.foreground || (isTerminalThemeDark(id) ? '#89b4fa' : '#1e66f5'),
  }
}

// Tab manager
// Terminal keys — create early so processInput can be passed to tabManager.
// sendInput uses a wrapper that reads activeTab at call time (no cycle).
const terminalKeys = useTerminalKeys((data: string) => {
  activeTab.value?.session.sendInput(data)
})

/**
 * The project this component instance belongs to.
 *
 * Captured at setup because the value must not be re-read later: App.vue keys
 * the whole tree by project path, and `switchProject` calls `store.setProject()`
 * BEFORE changing that key — so by the time onBeforeUnmount runs, the store
 * already points at the project being switched TO. Reading it there would file
 * this project's shells under the wrong key.
 */
const projectPathAtMount = store.state.projectRoot || ''
// Tabs recorded for this project by a previous visit or an earlier page load.
const savedTabsAtMount = readTerminalTabs(projectPathAtMount)

/**
 * A command waiting for the user to confirm before it runs.
 *
 * `onInputLine` records WHERE it is parked: a command typed at the prompt is
 * already sitting on the shell's input line (only the newline was held back),
 * while one sent from the input drawer has not left the browser yet. Confirming
 * must resume from the right place, or the command either runs twice or not at
 * all.
 */
interface PendingDanger {
  tabId: string
  command: string
  reason: DangerKind
  onInputLine: boolean
}

/** i18n key per danger kind — the dialog explains WHY, not just "are you sure". */
const DANGER_REASON_KEY: Record<DangerKind, string> = {
  'recursive-delete': 'terminal.dangerRecursiveDelete',
  'disk-write': 'terminal.dangerDiskWrite',
  'mkfs': 'terminal.dangerMkfs',
  'fork-bomb': 'terminal.dangerForkBomb',
  'force-push': 'terminal.dangerForcePush',
  'power': 'terminal.dangerPower',
  'drop-data': 'terminal.dangerDropData',
}

/** True while the destructive-command guard is on screen. */
const dangerDialogOpen = ref(false)

/**
 * Ask about a destructive command through the shared confirm dialog.
 *
 * A speed bump, not a guard: the line is still on the shell's input line (or in
 * the drawer's textarea) and the user decides. Cancelling therefore needs no
 * undo — the tracker still holds the line, so pressing Enter again asks again.
 *
 * `confirmOnEnter: false` is the important part: the keystroke that opens this
 * dialog was Enter on the shell's input line, so if Enter also confirmed, two
 * taps of the same key would run `rm -rf` and the guard would be theatre.
 */
async function askDangerConfirmation(pending: PendingDanger) {
  if (dangerDialogOpen.value) return
  dangerDialogOpen.value = true
  const ok = await dialog.confirm(pending.command, {
    title: t('terminal.dangerTitle'),
    confirmText: t('terminal.dangerRun'),
    cancelText: t('common.cancel'),
    hint: t(DANGER_REASON_KEY[pending.reason]),
    dangerous: true,
    confirmOnEnter: false,
  })
  dangerDialogOpen.value = false
  if (!ok) {
    if (pending.onInputLine) focusTerminalOnDesktop()
    return
  }
  const tab = tabManager.getTab(pending.tabId)
  if (!tab) return
  // Recording is gated by the same setting as any other command.
  if (localConfig.terminalHistoryEnabled !== false) tab.session.sendCommand(pending.command)
  if (pending.onInputLine) {
    // The line is already on the shell's input line; only the newline is owed.
    tab.commandLine.reset()
    tab.session.sendInput('\r')
  } else {
    tab.session.sendInput(pending.command + '\r')
  }
  focusTerminalOnDesktop()
}

// 选中即复制 — read the setting at copy time so toggling it in Settings takes
// effect on already-open terminals without a remount.
const copyOnSelect = computed(() => localConfig.terminalCopyOnSelect !== false)

const autoCopy = useTerminalCopyOnSelect({
  isEnabled: () => copyOnSelect.value,
  // Deliberately silent on success, like every mainstream terminal: the paste
  // is the confirmation, and a toast on each selection would pop up over the
  // output the user is reading. Discoverability lives in the settings toggle,
  // the help drawer and the all-shortcuts dialog instead.
  //
  // The highlight is also kept: the user still needs to see what was copied,
  // and the right-click menu operates on the live selection.
  copy: (text: string) => {
    copyText(text)
  },
})

/**
 * Feed the terminal's selection to the global quote bar.
 *
 * xterm owns its selection: it sets `user-select: none` on `.xterm`, so the
 * browser selection there is always collapsed and the global `selectionchange`
 * handler never sees it. The terminal therefore has to push its selection into
 * the bar itself — adding a container class to the whitelist cannot work.
 *
 * `pinBar()` is required, not cosmetic: `showBar` does not pin, and the global
 * handler re-evaluates on pointerup (and on a 700ms safety timer) where it sees
 * a collapsed DOM selection and would hide the bar right after it appeared.
 * Pinning is what makes the terminal's bar survive those re-evaluations.
 *
 * The working directory is attached as the quote's label so the AI knows where
 * the quoted command ran. It is read from the tab record synchronously on
 * purpose: this runs on EVERY selection change (a touch drag calls it per
 * move), so an async `fetchTerminalCwd` here would fire a request per frame.
 * The tab's cwd is the launch directory, which is a good enough hint; the
 * precise live value is not worth a request storm.
 *
 * The `anchor` is computed HERE, not left to `showBar`: that fallback reads the
 * host document's selection, which is always collapsed inside xterm
 * (`user-select: none`), so the bar would pin to the top of the page instead of
 * floating next to the selected output.
 */
function updateSelectionFromTerm(term: TerminalType) {
  const text = term.getSelection() ?? ''
  if (!text) {
    quoteQuestion.hideBar('terminal')
  } else {
    quoteQuestion.pinBar()
    const cwd = activeTab.value?.cwd || ''
    quoteQuestion.showBar({
      text,
      filePath: cwd,
      language: '',
      startLine: 0,
      endLine: 0,
      // 'terminal', not 'selection': the two are the same shape (no path), but
      // the kind is what lets the card and drawer show a terminal icon/label
      // instead of a generic "selected text".
      sourceKind: 'terminal',
    }, { delay: 0, anchor: terminalAnchor(term), source: 'terminal' })
  }
  autoCopy.onSelectionChanged(text)
}

/** Screen rect of the terminal's selection, or null when it cannot be measured. */
function terminalAnchor(term: TerminalType): DOMRect | null {
  // `screenElement` exists on the runtime object but is not in xterm's public
  // typings; the class is the documented DOM contract (it is what xterm's own
  // mouse service measures against), so query it rather than reach into _core.
  const screen = term.element?.querySelector<HTMLElement>('.xterm-screen')
  if (!screen) return null
  return terminalSelectionAnchor({
    position: term.getSelectionPosition(),
    screenRect: screen.getBoundingClientRect(),
    cols: term.cols,
    rows: term.rows,
    viewportY: term.buffer.active.viewportY,
  })
}

/** Read the real CSS cell height from xterm's renderer, falling back to font-size×line-height. */
function getXtermCellHeight(term: TerminalType | null): number {
  if (!term) return 0
  const core = (term as unknown as { _core?: { _renderService?: { dimensions?: { css?: { cell?: { height?: number } } } } } })._core
  const h = core?._renderService?.dimensions?.css?.cell?.height
  if (h && h > 0) return h
  const lineHeight = typeof term.options.lineHeight === 'number' ? term.options.lineHeight : 1
  const fontSize = typeof term.options.fontSize === 'number' ? term.options.fontSize : 14
  return fontSize * lineHeight
}

/** Read the real CSS cell width from xterm's renderer, falling back to a font-size estimate. */
function getXtermCellWidth(term: TerminalType | null): number {
  if (!term) return 0
  const core = (term as unknown as { _core?: { _renderService?: { dimensions?: { css?: { cell?: { width?: number } } } } } })._core
  const w = core?._renderService?.dimensions?.css?.cell?.width
  if (w && w > 0) return w
  const fontSize = typeof term.options.fontSize === 'number' ? term.options.fontSize : 14
  return fontSize * 0.6
}

function handleSelectionExtend(anchorCol: number, anchorRow: number, currentCol: number, currentRow: number) {
  const term = activeTab.value?.xterm
  if (!term) return
  const sel = selectionCellsToSelect(anchorCol, anchorRow, currentCol, currentRow, term.buffer.active.viewportY, term.cols)
  term.select(sel.col, sel.row, sel.length)
  updateSelectionFromTerm(term)
}

/**
 * Paste into the terminal for the Shift+Insert / Ctrl+V chords.
 *
 * The terminal's own selection comes first: in a traditional terminal
 * Shift+Insert pastes the PRIMARY selection, i.e. "whatever is highlighted
 * right now". That is also what copy-on-select puts on the clipboard, so the
 * two agree in the normal case — but with the setting off, the highlighted text
 * is still unambiguously what the user meant to insert. With nothing selected
 * it falls back to the clipboard, which is the Windows Terminal behaviour.
 *
 * `term.paste()` — not `sendInput` — so xterm applies its normal paste path
 * (CRLF normalisation and bracketed-paste wrapping) and the text lands at the
 * cursor WITHOUT being executed.
 *
 * Three outcomes are kept distinct on purpose:
 * - selection present  → paste it (no clipboard access at all)
 * - clipboard is empty → silent no-op, as in every terminal
 * - clipboard read failed → toast, because "nothing happened" is indistinguishable
 *   from a broken paste and that is exactly what users reported
 */
async function pasteIntoTerminal(term: TerminalType) {
  const selected = term.getSelection() ?? ''
  if (selected) {
    term.paste(selected)
    return
  }
  let text: string
  try {
    text = await readClipboardText()
  } catch {
    // Includes the desktop shell refusing an untrusted sender, a WebView without
    // clipboard permission, and a page that is not a secure context.
    toast.show(t('terminal.clipboardReadFailed'), { icon: 'warning', type: 'error' })
    return
  }
  if (!text) {
    // Genuinely empty clipboard: reported once, quietly. A real failure above is
    // never routed here — that distinction is the whole point of the try/catch.
    toast.show(t('terminal.clipboardEmpty'), { icon: 'info', type: 'info' })
    return
  }
  term.paste(text)
}

// Quick commands
const {
  visibleCommands,
  autoExecCommand,
  fetchCommands,
  showEditDialog,
} = useQuickCommands()
const quickCmdDrawer = useTabDrawer('terminal', showEditDialog)

const tabManager = useTerminalTabs(getWsUrl, {
  fontSize,
  fontFamily,
  getXtermTheme,
  errorMessages: {
    shellStartFailed: t('terminal.shellStartFailed'),
    websocketFailed: t('terminal.websocketFailed'),
    platformUnsupported: t('terminal.platformUnsupported'),
  },
  onTermCreated: (term) => {
    term.onSelectionChange(() => updateSelectionFromTerm(term))
    // Ctrl+C in xterm.js sends ETX (\x03) to the PTY and calls preventDefault(),
    // which suppresses the browser's native copy. So with text selected there was
    // no keyboard way to copy — only the undiscoverable Ctrl+Insert worked.
    // Intercept the copy chord here and copy the selection ourselves; without a
    // selection we return true so Ctrl+C still interrupts (SIGINT).
    term.attachCustomKeyEventHandler((ev: KeyboardEvent) => {
      // Shift+Insert pastes at the cursor. Claimed explicitly because the
      // browser's own default for this chord is unreliable across the hosts we
      // run in (Safari, Android WebView, Electron with a menu accelerator) —
      // and preventing the default is also what stops a double paste where the
      // native path DOES fire.
      if (isPasteSelectionShortcut(ev, isMacDesktopUA)) {
        ev.preventDefault()
        void pasteIntoTerminal(term)
        return false
      }
      if (!isCopySelectionShortcut(ev, term.hasSelection(), isMacDesktopUA)) return true
      const text = term.getSelection()
      if (!text) return true
      ev.preventDefault()
      copyText(text, () => {
        term.clearSelection()
        updateSelectionFromTerm(term)
        toast.show(t('terminal.copied'), { icon: 'success', type: 'success' })
      }, () => {
        toast.show(t('terminal.copyFailed'), { icon: 'warning', type: 'error' })
      })
      return false
    })
  },
  onCloseSessionViaHttp: (sessionId: string) => {
    fetch(`/api/terminal/close?session=${encodeURIComponent(sessionId)}`, { method: 'POST' }).catch(() => {})
  },
  onExit: (_tabId) => {
    toast.show(t('terminal.ptyExited'), { icon: 'info', type: 'info' })
  },
  onError: () => {
    // Error displayed via overlay
  },
  autoExecCommand,
  onAutoExec: (tabId, command) => {
    tabManager.runCommandLine(tabId, command)
  },
  processInput: terminalKeys.processInput,
  // Read at submit time so flipping the setting takes effect without reopening
  // the terminal.
  shouldRecordHistory: () => localConfig.terminalHistoryEnabled !== false,
  detectDanger: detectDangerousCommand,
  onDangerousCommand: (tabId, command, reason) => {
    void askDangerConfirmation({ tabId, command, reason: reason as DangerKind, onInputLine: true })
  },
  restore: savedTabsAtMount,
})

const { tabs, activeTabId, activeTab } = tabManager

// An SSH tab has no local PTY, so the two toolbar actions that read the local
// process (open the shell's live cwd, drop-files-to-upload into it) do not
// apply. The server-side cwdProbeSupported capability says nothing about this:
// it is one value for the whole server, while kind is per tab.
const isSshTab = computed(() => activeTab.value?.kind === 'ssh')
// A serial tab has no local PTY either, so it degrades exactly like an SSH one
// (no live cwd probe, no drop-to-upload). Kept separate from isSshTab so the
// ssh-specific guards keep their own name and the tab-kind icon stays ssh-only.
const isSerialTab = computed(() => activeTab.value?.kind === 'serial')

/**
 * Record this project's tabs on every change that matters.
 *
 * Persisting on unmount alone is NOT enough: a page reload never unmounts the
 * component (the page just goes away), and surviving a reload is the whole
 * point of writing to storage. So this runs as the tabs change, synchronously,
 * and only depends on the fields worth remembering — a signature over them
 * keeps per-output updates (`hasUnread`) and connection-state churn from
 * touching storage at all.
 *
 * `flush: 'sync'` is required for the teardown order below: suspendAll clears
 * the tab list, and a deferred callback would record that empty list as the
 * project's tabs.
 */
const stopTabsPersistence = watch(
  // Both id copies are tracked: the session's own ref is the authoritative one
  // (it is what `snapshotTabs` prefers), while the tab's copy is what the
  // connect path syncs — watching only one would miss the other's updates.
  () => [tabs.value.map((t) => [t.id, t.sessionId, t.session.sessionId, t.cwd, t.title]), activeTabId.value],
  () => saveTerminalTabs(projectPathAtMount, tabManager.snapshotTabs()),
  { flush: 'sync' },
)

// ── Drag-and-drop upload into the shell's live cwd ──
// Dropped OS files are uploaded into whatever directory the shell is currently
// in (resolved live by the backend from the PTY's foreground process group).
// Only mounted when the server can actually resolve that directory — otherwise
// the drop would silently target the tab's launch directory instead.
const { cwdProbeSupported } = useTerminalStatus()

const terminalFileDrop = useTerminalFileDrop({
  getSessionId: () => activeTab.value?.sessionId || undefined,
  getFallbackDir: () => activeTab.value?.cwd || '',
})

/**
 * Bound with `v-on="…"` rather than `@drop`/`@dragover` so the whole listener
 * set can be omitted. On platforms without a live-cwd probe there is no correct
 * upload target, so we do not intercept the drop at all.
 */
const terminalDropHandlers = computed(() => {
  if (cwdProbeSupported.value !== true) return {}
  if (props.platformUnsupported) return {}
  if (isSshTab.value) return {}
  if (isSerialTab.value) return {}
  return {
    dragenter: terminalFileDrop.onDragEnter,
    dragover: terminalFileDrop.onDragOver,
    dragleave: terminalFileDrop.onDragLeave,
    drop: terminalFileDrop.onDrop,
  }
})

/**
 * Open the shell's current directory in the file manager.
 *
 * The mirror of the file manager's "open terminal here": that one emits
 * `openTerminal` upward to App, this one dispatches the same
 * `open-directory-from-context` event every other "reveal a directory" caller
 * uses, so the jump records `terminal` as its return origin and Back comes back
 * here. Going through the event (rather than a new emit) keeps this component
 * from needing to know how App wires navigation.
 *
 * `source: 'terminal'` is what makes the return label read "Back to Terminal"
 * instead of falling through to the generic "Back".
 */
async function openCurrentDirInFileManager() {
  // Resolve the cwd LIVE instead of reading tab.cwd. A tab's cwd is written once
  // from the one-shot WS `status` message at connect time, which carries the
  // LAUNCH directory — so after a `cd` it is stale, and for a tab created with no
  // explicit cwd it is the project root. That is why the button used to always
  // open the project root while drag-drop upload (which fetches live) worked.
  const live = await fetchTerminalCwd(activeTab.value?.sessionId)
  // Fall back to the launch directory: when the live probe is unavailable it is
  // still an honest target, and it matches what the tab title shows. Never fall
  // back to '': navigateToDir('') opens the project root, which is the bug.
  const dir = live || activeTab.value?.cwd
  if (!dir) {
    toast.show(t('terminal.cwdUnavailable'), { icon: 'warning', type: 'info', duration: 2000 })
    return
  }
  // The tab title comes from that same one-shot status message, so it is stale
  // too. We already have the live value — refresh cwd + title with it. This
  // happens on click only; there is no polling.
  if (live && activeTab.value) tabManager.updateTabCwd(activeTab.value.id, live)
  window.dispatchEvent(new CustomEvent('open-directory-from-context', {
    detail: { path: dir, source: 'terminal' },
  }))
}

// React to mono font changes from the Settings panel: when the chosen font is
// a self-hosted bundled webfont, wait for it to finish loading BEFORE setting
// the xterm fontFamily so glyph measurement uses the real font (xterm measures
// synchronously and never re-measures when a webfont arrives late). Then
// re-fit the active terminal because cell metrics may have changed.
async function applyMonoFontChange() {
  const primary = localConfig.fontMono as string | undefined
  const fallback = localConfig.fontMonoFallback as string | undefined
  if (isBundledChoice(primary, MONO_FONT_CHOICES) && primary) await ensureFontLoaded(primary)
  if (isBundledChoice(fallback, MONO_FONT_CHOICES) && fallback) await ensureFontLoaded(fallback)
  tabManager.updateFontFamily(fontFamily.value)
  const active = tabManager.activeTab.value
  requestAnimationFrame(() => {
    try { active?.fitAddon?.fit() } catch { /* ignore */ }
  })
}

watch(() => [localConfig.fontMono, localConfig.fontMonoFallback], () => {
  void applyMonoFontChange()
})

// Settings → Terminal → 字体大小.
//
// `fontSizeDesign` seeds from the stored value at setup and the Settings row
// writes through `setLocalConfig`, which has no side effect for this key — so
// without this watch a change in Settings only reached terminals opened
// afterwards, and an open one kept its old size until a reload.
watch(() => localConfig.terminalFontSize, (v) => {
  const n = Number(v)
  if (!Number.isFinite(n) || n <= 0) return
  // Compare against the design ref, not `fontSize`: the latter is scaled, so
  // every UI-scale change would look like a font-size change and re-enter here.
  if (Math.abs(n - fontSizeDesign.value) < 1e-6) return
  fontSizeDesign.value = n
  tabManager.updateFontSize(fontSize.value)
  for (const tab of tabManager.tabs.value) {
    if (!tab.fitAddon) continue
    requestAnimationFrame(() => {
      try { tab.fitAddon?.fit() } catch { /* ignore */ }
    })
  }
})

// Late-registered webfonts (custom fonts scanned after cold start) never
// re-measure inside xterm — re-apply the family on the global font-change
// event the custom-font loader dispatches after injecting @font-face.
function onGlobalFontChange() {
  void applyMonoFontChange()
}
window.addEventListener('clawbench-font-change', onGlobalFontChange)
onBeforeUnmount(() => {
  window.removeEventListener('clawbench-font-change', onGlobalFontChange)
  window.removeEventListener(UI_SCALE_EVENT, onUiScaleChange)
})

// Cold-start case: the user already picked a bundled font before opening the
// terminal (e.g. after a reload). Existing instances were created with a stack
// that may still be loading — re-run the ensure+set+fit sequence on mount.
onMounted(() => {
  void applyMonoFontChange()
})

// UI scale changed (Settings → Appearance → 缩放).
//
// Rem scaling resizes every element but fires no `resize` event, and xterm is
// canvas-rendered so it cannot follow the root font size on its own. Without
// this the terminal keeps the glyph size it was created with while the panel
// around it grows.
function onUiScaleChange() {
  uiScale.value = readAppliedUIScale()
  tabManager.updateFontSize(fontSize.value)
  // Cell metrics changed, so the column/row count the PTY was told about is
  // stale; refit every tab, not just the active one (hidden tabs are fitted
  // when they are shown, but their xterm options must already be correct).
  for (const tab of tabManager.tabs.value) {
    if (!tab.fitAddon) continue
    requestAnimationFrame(() => {
      try { tab.fitAddon?.fit() } catch { /* ignore */ }
    })
  }
}
window.addEventListener(UI_SCALE_EVENT, onUiScaleChange)

// Terminal viewport — uses the active tab's xterm and container
const viewport = useTerminalViewport(
  computed(() => activeTab.value?.xterm || null),
  computed(() => activeTab.value?.container || null),
)

let touchScrollRemainder = 0

function handleTerminalTouchScroll(deltaY: number) {
  const term = activeTab.value?.xterm
  if (!term) return

  const lineHeightOption = typeof term.options.lineHeight === 'number' ? term.options.lineHeight : 1
  const rowHeight = Math.max(1, fontSize.value * lineHeightOption)
  touchScrollRemainder += deltaY / rowHeight
  const lines = Math.trunc(touchScrollRemainder)
  if (lines === 0) return

  term.scrollLines(-lines)
  touchScrollRemainder -= lines
}

function hasOverlayOpen(): boolean {
  return (
    showCommands.value ||
    themeMenuOpen.value ||
    showTabMenu.value ||
    dangerDialogOpen.value ||
    inputDrawer.effectiveOpen.value ||
    helpDrawer.effectiveOpen.value ||
    quickCmdDrawer.effectiveOpen.value ||
    keyConfigDrawer.effectiveOpen.value
  )
}

function onBarMouseDown(e: MouseEvent) {
  if (isTouchPrimary.value) e.preventDefault()
}

function onContainerSelfClick() {
  if (isTouchPrimary.value && (gestures.mode.value === 'browse' || hasOverlayOpen())) return
  focusTerminal()
}

// Gestures
const gestures = useTerminalGestures(
  computed(() => activeTab.value?.container || null),
  {
    sendArrowUp: terminalKeys.sendArrowUp,
    sendArrowDown: terminalKeys.sendArrowDown,
    sendArrowLeft: terminalKeys.sendArrowLeft,
    sendArrowRight: terminalKeys.sendArrowRight,
    sendPageUp: terminalKeys.sendPageUp,
    sendPageDown: terminalKeys.sendPageDown,
    sendTab: terminalKeys.sendTab,
    // Step the DESIGN size: `applyFontSize` takes design px, so passing the
    // scaled value would multiply the scale into the stored setting on every
    // pinch (12 → 18 at 150%, then 27, …).
    onPinchZoom: (delta: number) => applyFontSize(fontSizeDesign.value + delta),
    onTouchScroll: handleTerminalTouchScroll,
    onBrowseTap: () => {
      if (isTouchPrimary.value && !hasOverlayOpen()) focusTerminal()
    },
    isOverlayOpen: () => hasOverlayOpen(),
    getCellHeight: () => getXtermCellHeight(activeTab.value?.xterm ?? null),
    getCellWidth: () => getXtermCellWidth(activeTab.value?.xterm ?? null),
    onSelectionExtend: handleSelectionExtend,
    onGestureHint: (symbol: string) => {
      gestureHint.value = symbol
      if (gestureHintTimer) clearTimeout(gestureHintTimer)
      gestureHintTimer = setTimeout(() => { gestureHint.value = '' }, 600)
    },
  },
)

// Re-evaluate fade when gesture toggle changes visible buttons
watch(() => gestures.mode.value, (m) => {
  nextTick(refreshToolbarFade)
  if (m !== 'selection') {
    activeTab.value?.xterm?.clearSelection()
    // Close the quote bar too: leaving selection mode drops the terminal's
    // selection, so a bar still showing that snippet would be orphaned.
    quoteQuestion.hideBar('terminal')
  }
})

// Re-bind gesture listeners when switching/creating tabs (container element changes).
// Use double nextTick to ensure mountTabToContainer has already run.
watch(activeTabId, () => {
  // Drop a copy still waiting to settle — it belongs to the previous tab.
  autoCopy.dispose()
  activeTab.value?.xterm?.clearSelection()
  // The bar belongs to the previous tab's selection; without this it would
  // linger over the new tab showing text that is no longer selected anywhere.
  quoteQuestion.hideBar('terminal')
  nextTick(() => nextTick(() => gestures.attach()))
})

const { isAndroidApp, isTouchPrimary } = usePlatformDetect()

;(window as unknown as { __onVolumeKey?: (direction: 'up' | 'down') => void }).__onVolumeKey = (direction: 'up' | 'down') => {
  if (direction === 'up') terminalKeys.sendArrowUp()
  else terminalKeys.sendArrowDown()
}

// Volume keys are available only on hosts that forward them.
const { isAppMode } = useAppMode()
const volumeKeysSupported = supportsNativeVolumeKeys()

function enableVolumeKeys() {
  if (!volumeKeysSupported) return
  getNative()?.setVolumeKeyMode?.(true)
}

function disableVolumeKeys() {
  if (!volumeKeysSupported) return
  getNative()?.setVolumeKeyMode?.(false)
}

// Computed
const canCreateMore = computed(() => tabs.value.length < maxSessions.value)

// Sync terminal session count to Android notification and store
watch(() => tabs.value.length, (count) => {
  store.state.terminalSessionCount = count
  if (isAppMode.value) {
    try {
      getNative()?.setTerminalSessionCount?.(count)
    } catch { /* ignore */ }
  }
}, { immediate: true })

// Per-tab error state helpers
// NOTE: tab is a reactive() proxy which auto-unwraps Refs, so we MUST
// access tab.session.connectionState directly (no .value). TypeScript
// doesn't model reactive() auto-unwrapping, but using .value would
// read the .value property of the already-unwrapped string (undefined).
function isTabError(tab: TerminalTab): boolean {
  return showErrorOverlayUtil(
    tab.session.connectionState as unknown as string,
    tab.session.hasConnectedOnce as unknown as boolean,
  )
}

function isTabCanReconnect(tab: TerminalTab): boolean {
  return canReconnectUtil(tab.session.errorCode as unknown as string)
}

// errcode → i18n key for SSH failures. Kept here (not in the pure util) because
// the strings live in the locale files. The connect dialog keeps its own copy
// for the pre-tab failures it shows inline.
const SSH_ERROR_KEYS: Record<string, string> = {
  ssh_unreachable: 'terminal.sshUnreachable',
  ssh_auth_failed: 'terminal.sshAuthFailed',
  ssh_key_invalid: 'terminal.sshKeyInvalid',
  ssh_handshake_failed: 'terminal.sshHandshakeFailed',
  ssh_session_ended: 'terminal.sshSessionEnded',
  ssh_session_failed: 'terminal.sshSessionFailed',
  session_limit: 'terminal.sshSessionLimit',
}

function getTabErrorMessage(tab: TerminalTab): string {
  const code = tab.session.errorCode as unknown as string
  // SSH failures arrive with a machine-readable code and an English Go error.
  // The tab shows its own localized sentence for those (the connect dialog has
  // the same mapping), falling back to the server text for anything unknown.
  const sshKey = SSH_ERROR_KEYS[code]
  if (sshKey) return t(sshKey)
  return errorDisplayMessageUtil(
    code,
    tab.session.errorMessage as unknown as string,
    t('terminal.websocketFailed'),
  )
}

// Tab container ref management
// We need to store container refs for each tab so xterm can mount
const tabContainerRefs = new Map<string, HTMLElement>()

function setTabContainer(tabId: string, el: HTMLElement | null) {
  if (el) {
    tabContainerRefs.set(tabId, el)
  } else {
    tabContainerRefs.delete(tabId)
  }
}

function mountTabToContainer(tab: TerminalTab, container: HTMLElement) {
  // Clean up previous handlers from a prior mount on the same container
  const oldWheel = (container as unknown as { __terminalWheelHandler?: ((e: Event) => void) | null }).__terminalWheelHandler
  if (oldWheel) {
    container.removeEventListener('wheel', oldWheel)
    delete (container as unknown as { __terminalWheelHandler?: ((e: Event) => void) | null }).__terminalWheelHandler
  }
  const oldCtx = (container as unknown as { __terminalContextMenuHandler?: ((e: Event) => void) | null }).__terminalContextMenuHandler
  if (oldCtx) {
    container.removeEventListener('contextmenu', oldCtx)
    delete (container as unknown as { __terminalContextMenuHandler?: ((e: Event) => void) | null }).__terminalContextMenuHandler
  }

  tabManager.mountTabXterm(tab, container)

  // Add Ctrl+Wheel zoom handler
  const wheelHandler = (e: WheelEvent) => {
    if (e.ctrlKey || e.metaKey) {
      e.preventDefault()
      const delta = e.deltaY < 0 ? 1 : -1
      // Design px, same reason as the pinch handler above.
      applyFontSize(fontSizeDesign.value + delta)
    }
  }
  container.addEventListener('wheel', wheelHandler, { passive: false })
  ;(container as unknown as { __terminalWheelHandler?: ((e: WheelEvent) => void) | null }).__terminalWheelHandler = wheelHandler

  // Context menu handler — suppress long-press context menu while gestures are enabled
  const contextMenuHandler = (e: Event) => {
    if (shouldPreventTerminalContextMenu(gestures.mode.value !== 'browse')) {
      e.preventDefault()
    }
  }
  container.addEventListener('contextmenu', contextMenuHandler)
  ;(container as unknown as { __terminalContextMenuHandler?: ((e: Event) => void) | null }).__terminalContextMenuHandler = contextMenuHandler

  // Mobile keyboard stability: on Android WebView, touching the terminal surface
  // blurs the focused xterm textarea BEFORE touchstart is dispatched, collapsing
  // the soft keyboard; xterm then re-focuses on the synthesized mousedown,
  // reopening it — a visible collapse-then-reopen on every tap. The blur happens
  // before the touch event so it can't be blocked with preventDefault(). Instead,
  // restore focus the moment the textarea blurs to body/document while the
  // terminal panel is still active, keeping the keyboard up. If a real control
  // (toolbar/dock button, input) takes focus, we leave it alone.
  //
  // NOTE: this is a deliberate workaround for a platform quirk (blur fires before
  // touchstart and is uncancellable). It re-acquires focus rather than preventing
  // the blur, so it is safe only while the terminal panel is active. Residual
  // risk: if the panel is active but the user genuinely intends to dismiss the
  // keyboard by tapping the surface (e.g. a future in-panel "collapse keyboard"
  // interaction), this guard will fight that intent by re-showing it. The
  // decision logic lives in shouldAutoRefocusTerminal() (utils/terminalBlurUtils.ts)
  // and is unit-tested; keep any new "should dismiss" exceptions gated there.
  //
  // Separate concern (mobile only): block xterm's own mousedown->focus() in
  // browse mode or while a popup/drawer/modal is open over the terminal.
  // Desktop is untouched.
  const xtermEl = tab.xterm?.element
  if (xtermEl && !(xtermEl as unknown as { __mobileMousedownGuard?: boolean }).__mobileMousedownGuard) {
    ;(xtermEl as unknown as { __mobileMousedownGuard?: boolean }).__mobileMousedownGuard = true
    xtermEl.addEventListener('mousedown', (e: MouseEvent) => {
      if (!isTouchPrimary.value) return
      if (gestures.mode.value === 'browse' || hasOverlayOpen()) {
        e.stopImmediatePropagation()
      }
    }, true)
  }

  const installBlurRefocus = () => {
    if (!shouldInstallTerminalBlurRefocus(isAndroidApp.value)) return
    const textareaEl = tab.xterm?.textarea
    if (!textareaEl || (textareaEl as unknown as { __blurRefocus?: boolean }).__blurRefocus) return
    ;(textareaEl as unknown as { __blurRefocus?: boolean }).__blurRefocus = true
    textareaEl.addEventListener('blur', () => {
      const next = document.activeElement
      const refocusCtx = () => ({
        isScrolling: gestures.isBrowseScrolling.value,
        hasOverlayOpen: hasOverlayOpen(),
      })
      if (!shouldAutoRefocusTerminal(!!props.active, next, refocusCtx())) return
      // Refocus as a microtask: runs after the current event (and the browser's
      // touch-down default that blurred us) but before the next paint, so the
      // keyboard never visibly collapses. Faster than requestAnimationFrame.
      // Re-validate here: by microtask time focus may have settled on a real
      // control (e.g. an input inside a modal/drawer), which must not be stolen.
      queueMicrotask(() => {
        const ta = tab.xterm?.textarea
        if (!ta || !props.active) return
        if (!shouldAutoRefocusTerminal(!!props.active, document.activeElement, refocusCtx())) return
        if (document.activeElement !== ta) {
          ta.focus()
        }
      })
    })
  }
  installBlurRefocus()

  // Fit the terminal after mounting
  requestAnimationFrame(() => {
    try { tab.fitAddon?.fit() } catch { /* ignore */ }
  })
}

function focusTerminal() {
  activeTab.value?.xterm?.focus()
}

function focusTerminalOnDesktop() {
  if (!isTouchPrimary.value) focusTerminal()
}

// Tab bar actions
function handleTabClick(tabId: string) {
  if (tabId === activeTabId.value) return
  tabManager.switchTab(tabId, { focus: !isTouchPrimary.value })

  // Connect the newly active tab if it's disconnected (e.g. after panel reactivation)
  const tab = tabManager.getTab(tabId)
  if (tab && (tab.session.connectionState as unknown as string) === 'disconnected') {
    // Fit before connect only for new sessions; reconnects get fit() in onReplay
    const isNewSession = !(tab.session.sessionId as unknown as string)
    if (isNewSession) {
      try { tab.fitAddon?.fit() } catch { /* ignore */ }
    }
    tab.session.connect().then(() => {
      tabManager.syncTabSessionId(tabId)
    }).catch(() => { /* error shown via overlay */ })
  }
}

function handleCreateTab() {
  showAddMenu.value = false
  if (props.platformUnsupported) return
  if (!canCreateMore.value) return
  // Default new tab uses project root (empty cwd), not current directory
  const tab = tabManager.createTab()
  // Mount the new tab's xterm after next tick (DOM needs to render the container)
  nextTick(() => {
    const container = tabContainerRefs.get(tab.id)
    if (container && !tab.container) {
      mountTabToContainer(tab, container)
    }
    // Fit before connect so cols/rows are correct for the WS URL
    try { tab.fitAddon?.fit() } catch { /* ignore */ }
    // Connect the new tab
    if (props.active && (tab.session.connectionState as unknown as string) === 'disconnected') {
      tab.session.connect().then(() => {
        tabManager.syncTabSessionId(tab.id)
      }).catch(() => { /* error shown via overlay */ })
    }
  })
}

// New-tab menu: anchored on the "+" button.
function openAddMenu(event: Event) {
  event.stopPropagation()
  if (props.platformUnsupported) return
  if (!canCreateMore.value) return
  addMenuTarget.value = (event.currentTarget as HTMLElement)
  showAddMenu.value = true
}

function openSerialDialog() {
  showAddMenu.value = false
  showConnList.value = false
  showSerialDialog.value = true
}

function openSshDialog() {
  showAddMenu.value = false
  showConnList.value = false
  showSshDialog.value = true
}

/** Open the SSH connection manager (list + create / edit / test / delete / import). */
function openSshManage() {
  showAddMenu.value = false
  showConnList.value = false
  showSshDialog.value = false
  showSshManage.value = true
}

/** Open the saved-connections menu (anchored on the tab bar's server button). */
function openConnList(event: Event) {
  event.stopPropagation()
  connListTarget.value = (event.currentTarget as HTMLElement)
  showConnList.value = true
}

/** Remember a successful connect so the empty state can offer one-click reconnect. */
function rememberRecent(recent?: Parameters<typeof rememberRecentConnection>[0]) {
  if (!recent) return
  recentConnections.value = rememberRecentConnection(recent)
}

// The saved list changed in the manager drawer: the connect dialog re-reads it
// the next time it opens (it loads on open), so nothing to do but remember it.
function onSshConnectionsChanged() {
  // no-op: SshConnectDialog.loadSaved() runs on every open
}

/**
 * A connect succeeded on the server and handed back a session id: open a tab
 * that attaches to it. The tab is an ordinary terminal tab from here on — it
 * just carries the session kind so a reconnect to a dead session is refused by
 * the server instead of opening a local shell, and so the PTY-only toolbar
 * actions are hidden for it.
 */
async function openConnectedSessionTab(
  kind: 'ssh' | 'serial',
  sessionId: string,
  title: string,
) {
  if (!canCreateMore.value) {
    // The server already dialed and registered this session; dropping it here
    // would leave an orphan shell nobody can reach (idle_timeout defaults to
    // 0 = never). Close it explicitly before telling the user.
    fetch(`/api/terminal/close?session=${encodeURIComponent(sessionId)}`, { method: 'POST' }).catch(() => {})
    toast.show(t('terminal.tabLimitReached'), { icon: 'warning', type: 'error', duration: 2500 })
    return
  }
  const tab = tabManager.createTab('', {
    sessionId,
    title,
    kind,
    ...(kind === 'ssh' ? { sshTarget: title } : {}),
  })
  await nextTick()
  const container = tabContainerRefs.get(tab.id)
  if (container && !tab.container) {
    mountTabToContainer(tab, container)
  }
  try { tab.fitAddon?.fit() } catch { /* ignore */ }
  if ((tab.session.connectionState as unknown as string) === 'disconnected') {
    tab.session.connect().then(() => {
      tabManager.syncTabSessionId(tab.id)
      focusTerminalOnDesktop()
    }).catch(() => { /* error shown via overlay */ })
  }
}

/** The server dialed the SSH host and gave us a session id. */
async function onSshConnected(payload: {
  sessionId: string
  title: string
  recent?: Parameters<typeof rememberRecentConnection>[0]
}) {
  showSshDialog.value = false
  rememberRecent(payload.recent)
  await openConnectedSessionTab('ssh', payload.sessionId, payload.title)
}

// A serial tab: the session is already open on the server (the dialog posted to
// /api/terminal/serial/connect), so this only creates the tab and attaches.
async function onSerialConnected(payload: {
  sessionId: string
  title: string
  recent?: Parameters<typeof rememberRecentConnection>[0]
}) {
  showSerialDialog.value = false
  rememberRecent(payload.recent)
  await openConnectedSessionTab('serial', payload.sessionId, payload.title)
}

/** A connection picked from the connection-list menu (already connected). */
async function onConnectionListConnected(payload: {
  kind: 'ssh' | 'serial'
  sessionId: string
  title: string
  recent: Parameters<typeof rememberRecentConnection>[0]
}) {
  rememberRecent(payload.recent)
  await openConnectedSessionTab(payload.kind, payload.sessionId, payload.title)
}

/** One-click reconnect from the empty state's recent list. */
async function connectRecent(r: RecentConnection) {
  if (recentBusyId.value) return
  recentBusyId.value = r.kind + ':' + r.id
  try {
    const res = r.kind === 'ssh'
      ? await connectSshById(r.id, r.target.split(':')[0] || r.name)
      : await connectSerialMapping(r.mappingLocalPort ?? 0, r.name)
    recentConnections.value = rememberRecentConnection({
      kind: r.kind,
      id: r.id,
      name: r.name,
      target: r.target,
      ...(r.kind === 'serial' ? { mappingLocalPort: r.mappingLocalPort } : {}),
    })
    await openConnectedSessionTab(r.kind, res.sessionId, res.title)
  } catch (e) {
    toast.show(e instanceof Error ? e.message : String(e), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    recentBusyId.value = ''
  }
}

// Tab three-dot menu
function openTabMenu(event: Event, tab: TerminalTab) {
  event.stopPropagation()
  tabMenuTabId.value = tab.id
  tabMenuCwd.value = tab.cwd
  tabMenuTarget.value = (event.currentTarget as HTMLElement)
  showTabMenu.value = true
}

function handleTabMenuClose() {
  const tabId = tabMenuTabId.value
  if (!tabId) return
  const result = tabManager.closeTab(tabId)
  if (result.switchToId) {
    nextTick(() => {
      const container = tabContainerRefs.get(result.switchToId!)
      const tab = tabManager.getTab(result.switchToId!)
      if (container && tab && !tab.container) {
        mountTabToContainer(tab, container)
      }
      if (props.active && tab && (tab.session.connectionState as unknown as string) === 'disconnected') {
        // Fit before connect so cols/rows are correct for the WS URL
        try { tab.fitAddon?.fit() } catch { /* ignore */ }
        tab.session.connect().then(() => {
          tabManager.syncTabSessionId(tab.id)
        }).catch(() => {})
      }
    })
  }
}

function handleTabMenuCopyPath() {
  // Already handled by TerminalTabMenu
}

async function handleTabMenuCloseAll() {
  const confirmed = await dialog.confirm(t('terminal.confirmCloseAll'), {
    title: t('terminal.closeAllTabs'),
    dangerous: true,
  })
  if (confirmed) tabManager.disposeAll()
}

// Reconnect for a specific tab
function handleReconnect(tab: TerminalTab) {
  tab.session.disconnect()
  tab.session.connect().then(() => {
    tabManager.syncTabSessionId(tab.id)
    focusTerminalOnDesktop()
  }).catch(() => { /* error shown via overlay */ })
}

// Rebuild (re-create) the active tab's session
function executeCommand(cmd: { id: number; label: string; command: string }) {
  if (activeTab.value) tabManager.runCommandLine(activeTab.value.id, cmd.command)
  showCommands.value = false
  focusTerminalOnDesktop()
}

/**
 * Put a remembered command on the input line without running it.
 *
 * Deliberately not `executeCommand`: a history entry may reference a directory
 * or a branch that no longer exists, so the user gets a chance to look at it
 * first. Pressing Enter from there submits it normally.
 */
function insertCommand(command: string) {
  if (activeTab.value) tabManager.insertCommandLine(activeTab.value.id, command)
  focusTerminalOnDesktop()
}

function openEditDialog() {
  showCommands.value = false
  quickCmdDrawer.open()
}

/** Map KeyDef properties to toolbar CSS classes */
function toolbarBtnClass(def: KeyDef): Record<string, boolean> {
  if (def.isModifier) {
    const key = def.id as ModifierKey
    const state = terminalKeys.activeModifiers.value[key]
    return {
      'btn-modifier': true,
      'modifier': true,
      'active': state !== 'inactive',
      'locked': state === 'locked',
    }
  }
  if (def.id === 'shift_tab') return { 'btn-modifier': true, 'btn-shift-tab': true }
  if (def.group === 'shortcut') return { 'btn-modifier': true, 'shortcut': true }
  if (def.group === 'navigation') return { 'btn-nav': true }
  if (def.group === 'arrow') return { 'btn-arrow': true }
  if (def.group === 'editing') return { 'btn-nav': true }
  if (def.group === 'function') return { 'btn-modifier': true, 'shortcut': true }
  return {}
}

// Gesture-backed keys map to the gesture method that produces the same input,
// so clicking them shows "how to do this with a gesture" as on-screen feedback.
const GESTURE_KEY_LABELS: Record<string, string> = {
  tab: 'gestureDoubleTap',
  pgup: 'gestureTwoFingerUp',
  pgdn: 'gestureTwoFingerDown',
  arrow_up: 'gestureSwipeUp',
  arrow_down: 'gestureSwipeDown',
  arrow_left: 'gestureSwipeLeft',
  arrow_right: 'gestureSwipeRight',
}

function showGestureHint(symbol: string) {
  gestureHint.value = symbol
  if (gestureHintTimer) clearTimeout(gestureHintTimer)
  gestureHintTimer = setTimeout(() => { gestureHint.value = '' }, 600)
}

/** Handle click on a config-driven toolbar key */
function handleToolbarKeyClick(def: KeyDef) {
  if (def.isModifier) {
    terminalKeys.toggleModifier(def.id as ModifierKey, false)
  } else {
    terminalKeys.send(def.id)
  }
  // In gesture mode, clicking a gesture-backed key shows which gesture can
  // produce the same input, so the user knows they can swipe/tap instead.
  if (gestures.mode.value === 'gesture') {
    const labelKey = GESTURE_KEY_LABELS[def.id]
    if (labelKey) showGestureHint(t('terminal.' + labelKey))
  }
  focusTerminalOnDesktop()
}

// Whether the component has been mounted (DOM is available)
const isMounted = ref(false)

// Lifecycle
watch(() => props.active, async (isActive) => {
  if (!isMounted.value) return // Defer to onMounted for initial activation
  if (props.platformUnsupported) return // No session management on unsupported platforms
   if (isActive) {
     emit('open')
     enableVolumeKeys()
     await nextTick()
    // Attach the visualViewport keyboard listener whenever the panel becomes
    // active — even if every session tab is closed (activeTab is null). Otherwise
    // re-opening the terminal with no sessions skips startWatching and the Dock
    // never hides when the soft keyboard opens on mobile.
    viewport.startWatching()
    const tab = activeTab.value
    if (tab) {
      const container = tabContainerRefs.get(tab.id)
      if (container && !tab.container) {
        mountTabToContainer(tab, container)
      }
      // Fit before connect ONLY for new sessions (no sessionId yet) so
      // the WS URL includes correct cols/rows for PTY initialization.
      // For reconnects, onReplay handles fit() — a premature fit() here
      // sends resize before the replay flow is ready, racing with SIGWINCH.
      const isNewSession = !(tab.session.sessionId as unknown as string)
      if (isNewSession) {
        try { tab.fitAddon?.fit() } catch { /* ignore */ }
      }
      if ((tab.session.connectionState as unknown as string) === 'disconnected') {
        try {
          await tab.session.connect()
          tabManager.syncTabSessionId(tab.id)
        } catch { /* error shown via overlay */ }
      }
      gestures.attach()
      focusTerminalOnDesktop()
    }
   } else {
     disableVolumeKeys()
     tabManager.disconnectAll()
     terminalKeys.reset()
     showCommands.value = false
     showTabMenu.value = false
     // The theme picker is a PopupMenu teleported to <body> with a fixed
     // z-index, and the dock buttons use @click.stop, so its document-level
     // outside-click handler never fires on a tab switch — it would stay open
     // over the panel that replaced the terminal. Same reason as the two above.
     themeMenuOpen.value = false
     viewport.stopWatching()
     gestures.detach()
   }
})

// Watch requestedCwd — when the file manager emits "open terminal here",
// create a new tab in the specified directory.
watch(() => props.requestedCwd, async (cwd) => {
  if (!cwd || !props.active || !isMounted.value) return
  if (!canCreateMore.value) return
  const tab = tabManager.createTab(cwd)
  await nextTick()
  const container = tabContainerRefs.get(tab.id)
  if (container && !tab.container) {
    mountTabToContainer(tab, container)
  }
  if ((tab.session.connectionState as unknown as string) === 'disconnected') {
    // Fit before connect so cols/rows are correct for the WS URL
    try { tab.fitAddon?.fit() } catch { /* ignore */ }
    tab.session.connect().then(() => {
      tabManager.syncTabSessionId(tab.id)
    }).catch(() => { /* error shown via overlay */ })
  }
  // Signal parent to clear requestedCwd so re-triggering the same directory works
  emit('cwd-handled')
})

// ── Command handed over by the chat panel (auth_required banner) ──────────────
//
// `sendInput` silently drops while the socket is not open, so the command must
// wait for a real connection instead of racing the activation watcher (which
// connects the tab when the panel becomes active). Sending it early would look
// like the button did nothing.
let runningPendingCommand = false

function waitForConnected(tab: TerminalTab): Promise<boolean> {
  const state = () => tab.session.connectionState as unknown as string
  if (state() === 'connected') return Promise.resolve(true)
  if (state() === 'disconnected' || state() === 'error') {
    return tab.session.connect().then(() => {
      tabManager.syncTabSessionId(tab.id)
      return true
    }).catch(() => false)
  }
  // Already connecting/reconnecting: wait for that attempt, do not open a
  // second socket.
  return new Promise<boolean>((resolve) => {
    const timer = setTimeout(() => { stop(); resolve(false) }, 15000)
    const stop = watch(() => tab.session.connectionState as unknown as string, (s) => {
      if (s === 'connected') {
        clearTimeout(timer)
        stop()
        resolve(true)
      } else if (s === 'error' || s === 'disconnected') {
        clearTimeout(timer)
        stop()
        resolve(false)
      }
    })
  })
}

async function runPendingCommand() {
  const command = props.pendingCommand
  if (!command || !props.active || !isMounted.value || props.platformUnsupported) return
  if (runningPendingCommand) return
  runningPendingCommand = true
  try {
    // Always a FRESH tab: the active tab may have a long-running foreground
    // process, and feeding the login command into it would send the text to
    // that process instead of a shell prompt. A new tab also guarantees the
    // shell starts at its prompt.
    if (!canCreateMore.value) {
      toast.show(t('terminal.tabLimitReached'), { icon: 'warning', type: 'error', duration: 2500 })
      return
    }
    const tab = tabManager.createTab()
    await nextTick()
    const container = tabContainerRefs.get(tab.id)
    if (container && !tab.container) mountTabToContainer(tab, container)
    // Fit before connect so the PTY starts at the right size.
    try { tab.fitAddon?.fit() } catch { /* ignore */ }
    if (await waitForConnected(tab)) inputToTerminal(command)
  } finally {
    runningPendingCommand = false
    // Whether it ran or not, the request is spent — leaving it set would replay
    // the command on the next activation.
    emit('command-handled')
  }
}

watch(
  [() => props.pendingCommand, () => props.active],
  () => { void runPendingCommand() },
)

// ── Serial mapping handed over by the port-mapping panel ─────────────────────
// The server already listens on the mapping's local port; opening the tab is
// the same handshake the serial dialog does (post /api/terminal/serial/connect
// for a session id, then attach a serial-kind tab).
let runningPendingSerial = false
async function openPendingSerial() {
  const req = props.pendingSerial
  if (!req || !req.localPort || runningPendingSerial || props.platformUnsupported) return
  runningPendingSerial = true
  try {
    await nextTick()
    const title = req.name || t('terminal.serialDialogTitle')
    const res = await connectSerialMapping(req.localPort, title)
    const recent: Omit<RecentConnection, 'ts'> = {
      kind: 'serial',
      id: String(req.localPort),
      name: title,
      target: `127.0.0.1:${req.localPort}`,
      mappingLocalPort: req.localPort,
    }
    rememberRecent(recent)
    await openConnectedSessionTab('serial', res.sessionId, res.title)
  } catch (e) {
    toast.show(e instanceof Error ? e.message : t('terminal.serialRefused'), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    runningPendingSerial = false
    emit('serial-handled')
  }
}

watch(
  () => props.pendingSerial,
  () => { void openPendingSerial() },
  { immediate: true },
)

// Theme observer
let themeObserver: MutationObserver | null = null

onMounted(async () => {
  isMounted.value = true

  applyTheme(themeSelection.value).catch(() => {})
  // Fetch quick commands before the initial connect so auto-execute commands
  // are available when the first 'status' message arrives.
  await fetchCommands().catch(() => { /* ignore */ })

  // Fetch key config in the background
  fetchKeyConfig().catch(() => { /* ignore */ })

  // Initialize scroll fade state
  nextTick(refreshToolbarFade)

  themeObserver = new MutationObserver(() => {
    if (themeSelection.value === TERMINAL_THEME_AUTO) {
      // App 主题变化时，auto 终端主题需重新匹配最接近的背景色主题。
      // applyTheme 内部懒加载主题模块（缓存命中则同步返回），完成后更新 xterm。
      applyTheme(TERMINAL_THEME_AUTO).catch(() => {})
    }
  })
  themeObserver.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['data-theme', 'data-theme-base'],
  })

  // Mount and connect the active tab (only if terminal panel is active)
  if (props.active && !props.platformUnsupported) {
    emit('open')
    enableVolumeKeys()
    // Wait for v-for :ref callbacks to populate tabContainerRefs
    await nextTick()
    viewport.startWatching()
    const tab = activeTab.value
    if (tab) {
      const container = tabContainerRefs.get(tab.id)
      if (container && !tab.container) {
        mountTabToContainer(tab, container)
      }
      // Fit BEFORE connect so term.cols/rows are correct when the WS URL
      // is built with initial dimensions for the PTY.
      try { tab.fitAddon?.fit() } catch { /* ignore */ }
      if ((tab.session.connectionState as unknown as string) === 'disconnected') {
        try {
          await tab.session.connect()
          tabManager.syncTabSessionId(tab.id)
        } catch { /* error shown via overlay */ }
      }
      gestures.attach()
      focusTerminalOnDesktop()
    }
  }

  // The panel may mount *because* the chat panel asked to run a login command
  // (the terminal tab is rendered lazily), so the pending request is already
  // set when the watcher is installed. Flush it after the connect above.
  void runPendingCommand()
})

onBeforeUnmount(() => {
  // Stop recording BEFORE the tab list is cleared: the record on disk is what
  // the next mount (or the next page load) reattaches to, so it must describe
  // the tabs as the user left them, not an empty list.
  stopTabsPersistence()
  // The gesture hint is a 600ms one-shot; unmounting mid-window would otherwise
  // fire its callback against a torn-down instance (ISS-169). Clearing the
  // pending timer also releases the ref it closes over.
  if (gestureHintTimer) {
    clearTimeout(gestureHintTimer)
    gestureHintTimer = null
  }
  themeObserver?.disconnect()
  autoCopy.dispose()
  viewport.stopWatching()
  gestures.detach()
  disableVolumeKeys()
  delete (window as unknown as { __onVolumeKey?: unknown }).__onVolumeKey
  // Project switch (the only reason this component is ever destroyed besides
  // app teardown) must NOT kill the shells: they keep running on the server.
  // Detach only — the next mount reattaches by id and the server replays
  // whatever the shell printed meanwhile.
  tabManager.suspendAll()
})

defineExpose({ activate: () => {}, deactivate: () => {} })
</script>

<style scoped>
.terminal-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
  position: relative;
}

/* Header row while there is no tab bar (no sessions yet / unsupported
   platform). Geometry matches every other panel header — same height, surface
   and divider — so the page does not lose its top row when the tab bar is
   absent. The surface and the horizontal inset come from the shared rules in
   `css/components.css` (`.terminal-empty-header` is registered there). */
.terminal-empty-header {
  display: flex;
  align-items: stretch;
  gap: var(--space-3);
  height: var(--header-height);
  flex-shrink: 0;
  border-bottom: 1px solid color-mix(in srgb, var(--text-primary) 8%, transparent);
}

/* Pushes the "new tab" / connection-list icons to the right end, the same
   place they sit in the tab bar. */
.terminal-empty-spacer {
  flex: 1;
  min-width: 0;
}

/* The two icons are shared with the tab bar, which keeps the glyph + title
   centred vertically via `align-items: center`. Here the row stretches, so
   centre the glyphs explicitly. */
.terminal-empty-header > .panel-header-icon,
.terminal-empty-header > .terminal-empty-title {
  align-self: center;
}

.terminal-empty-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}

/* Empty state extras: recent connections (one-click reconnect) + quick actions.
   Sits under the EmptyState block; the EmptyState itself takes the free height
   (is-fill), so this block is pinned to the bottom with its own inset. */
.terminal-empty-extras {
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-8) var(--space-8);
  border-top: 1px solid color-mix(in srgb, var(--text-primary) 8%, transparent);
  max-width: calc(520 * var(--dp));
  width: 100%;
  margin: 0 auto;
  box-sizing: border-box;
}

.terminal-empty-section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.terminal-empty-heading {
  margin: 0;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--text-muted);
}

.terminal-empty-hint {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: 1.6;
  color: var(--text-muted);
}

.terminal-recent-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.terminal-recent-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
  transition: background var(--duration-fast) ease, border-color var(--duration-fast) ease;
}

@media (hover: hover) {
  .terminal-recent-row:hover:not(:disabled) {
    background: var(--bg-tertiary);
    border-color: color-mix(in srgb, var(--accent-color) 40%, var(--border-color));
  }
}

.terminal-recent-row:disabled { cursor: default; opacity: 0.7; }

.terminal-recent-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}

.terminal-recent-icon.is-serial {
  background: color-mix(in srgb, var(--color-orange) 14%, transparent);
  color: var(--color-orange);
}

.terminal-recent-text {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}

.terminal-recent-name {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.terminal-recent-meta {
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.terminal-quick-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(calc(150 * var(--dp)), 1fr));
  gap: var(--space-3);
}

.terminal-quick-btn {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  cursor: pointer;
  text-align: left;
  transition: background var(--duration-fast) ease, border-color var(--duration-fast) ease, color var(--duration-fast) ease;
}

.terminal-quick-btn svg { flex-shrink: 0; color: var(--text-muted); }

@media (hover: hover) {
  .terminal-quick-btn:hover {
    background: color-mix(in srgb, var(--accent-color) 10%, transparent);
    border-color: color-mix(in srgb, var(--accent-color) 45%, var(--border-color));
  }
  .terminal-quick-btn:hover svg { color: var(--accent-color); }
}

/* Tab bar */
.terminal-tab-bar {
  display: flex;
  align-items: stretch;
  /* Panel-header row height, same token as every other page (the shared
     header rule enforces it in both layouts; declared here so the bar keeps a
     definite height on its own). */
  height: var(--header-height);
  padding: 0;
  flex-shrink: 0;
  background: var(--bg-secondary);
  border-bottom: 1px solid color-mix(in srgb, var(--text-primary) 8%, transparent);
  position: relative;
  z-index: 2;
  gap: 0;
}

/* The bar has no gap (the tabs are meant to start flush at its edge), so the
   section glyph carries its own spacing. */
.terminal-tab-bar > .panel-header-icon {
  margin-right: var(--space-3);
}

.terminal-tab-list {
  display: flex;
  align-items: stretch;
  gap: 0;
  flex: 1;
  min-width: 0;
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
  scrollbar-width: none;
  padding: 0;
}

.terminal-tab-list::-webkit-scrollbar {
  display: none;
}

.terminal-tab {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0 var(--space-3) 0 var(--space-5);
  /* Same shape as the stats / forge tab bars: air above, rounded top corners,
     bottom flush with the bar so the active accent stays on the bar's edge. */
  margin-top: var(--space-3);
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
  cursor: pointer;
  flex-shrink: 0;
  transition: background var(--duration-fast) ease;
  user-select: none;
  -webkit-user-select: none;
  max-width: calc(120 * var(--dp));
}

@media (hover: hover) {
  .terminal-tab:hover {
    /* Well below the active tint (12%), same recipe as the other tab bars. */
    background: color-mix(in srgb, var(--text-primary) 4%, transparent);
  }
}

.terminal-tab.active {
  background: color-mix(in srgb, var(--text-primary) 12%, transparent);
  box-shadow: inset 0 calc(-2 * var(--dp)) 0 var(--accent-color);
}

.terminal-tab-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
}

/* SSH tabs carry a small icon so they are told apart from local shells at a
   glance (the title is already user@host, but a long host can be clipped). */
.terminal-tab-kind {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  color: var(--text-muted);
}

.terminal-tab.active .terminal-tab-kind {
  color: var(--accent-color);
}

.terminal-tab.active .terminal-tab-title {
  color: var(--text-primary);
  font-weight: var(--font-weight-bold);
}

.terminal-tab-unread-dot {
  flex-shrink: 0;
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: var(--accent-color, #0066cc);
}

.terminal-tab-menu-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  border: none;
  border-radius: 0;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  flex-shrink: 0;
  padding: 0;
  opacity: 0;
  transition: opacity var(--duration-fast) ease, background var(--duration-fast) ease;
}

.terminal-tab.active .terminal-tab-menu-btn {
  opacity: 1;
}

@media (hover: hover) {
  .terminal-tab:hover .terminal-tab-menu-btn {
    opacity: 1;
  }
}

@media (hover: hover) {
  .terminal-tab-menu-btn:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }
}

.terminal-tab-add {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  /* The bar is a panel-header row (--header-height, 36dp, in BOTH layouts —
     see the shared rule in components.css) so the window-controls overlay
     lines up with every other page. With `align-items: stretch`, a child that
     keeps a definite height is aligned at the TOP of that taller bar — a
     `height: calc(28 * var(--dp))` here left the icons ~4dp above the row's
     centre. Fill the row instead (same as the window controls on the same
     bar). */
  align-self: stretch;
  border: none;
  border-radius: 0;
  background: transparent;
  color: var(--accent-color);
  cursor: pointer;
  flex-shrink: 0;
  margin: 0 var(--space-3) 0 0;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

@media (hover: hover) {
  .terminal-tab-add:hover:not(.disabled) {
    background: color-mix(in srgb, var(--accent-color) 12%, transparent);
    color: var(--accent-color);
  }
}

.terminal-tab-add:active:not(.disabled) {
  transform: scale(0.9);
}

.terminal-tab-add.disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}

/* Connection-list button: right of "+" in the tab bar. Same row geometry as
   the "+" (stretch to the bar height) so the two icons line up. The "+" keeps
   its right margin; this one takes the right margin instead so the pair sits
   flush and the bar ends with a single inset. */
.terminal-tab-conn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  align-self: stretch;
  border: none;
  border-radius: 0;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  flex-shrink: 0;
  margin: 0 var(--space-3) 0 0;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

@media (hover: hover) {
  .terminal-tab-conn:hover {
    background: color-mix(in srgb, var(--text-primary) 8%, transparent);
    color: var(--text-primary);
  }
}

.terminal-tab-conn:active { transform: scale(0.9); }

/* 冗余覆盖已移除：.terminal-tab-add 默认即主题色 */

/* Symbol bar transition */
.symbol-bar-enter-active {
  transition: all var(--duration-base) ease-out;
}
.symbol-bar-leave-active {
  transition: all var(--duration-base) ease-in;
}
.symbol-bar-enter-from,
.symbol-bar-leave-to {
  opacity: 0;
  max-height: 0;
  padding-top: 0;
  margin-top: 0;
  overflow: hidden;
}
.symbol-bar-enter-to,
.symbol-bar-leave-from {
  max-height: calc(44 * var(--dp));
}

/* Terminal viewport container */
.terminal-viewport {
  flex: 1;
  min-height: 0;
  overflow: hidden;
  position: relative;
}

.terminal-container {
  position: absolute;
  inset: 0;
  overflow: hidden;
  background: var(--terminal-bg, #1e1e2e);
}

/* xterm sizes itself from JS (rows × cell height) and can briefly be taller
   than the container when a refit lags behind a layout change (window
   maximize/restore, font swap, UI scale). Without a cap the extra rows draw
   past the container and read as "the bottom toolbar covers the terminal".
   Cap the host element so the overflow is clipped at the container edge. */
.terminal-container :deep(> .xterm) {
  max-height: 100%;
}

/* xterm paints its own bar inside the terminal (it is not a native scrollbar),
   so the app-wide `::-webkit-scrollbar` rules in css/scrollbar.css never reach
   it and the two width tiers have to be restated here. They must stay EQUAL to
   that file's — 10px for a mouse / trackpad, 4px for touch — and are likewise
   NOT scaled with `--dp` (scrollbar.css keeps the bar at browser-chrome size
   across UI scale, because a bar that grows with the UI eats content).
   Widening the bar is safe: FitAddon reserves 14px for it
   (`overviewRuler.width || 14`), so the text grid already ends ~7px short of
   the bar and nothing is covered. */
.terminal-container :deep(.xterm-scrollable-element > .scrollbar.vertical),
.terminal-container :deep(.xterm-scrollbar) {
  width: 10px !important;
  right: 1px !important;
  background: transparent !important;
}

.terminal-container :deep(.xterm-scrollable-element > .scrollbar > .slider) {
  width: 10px !important;
  left: 0 !important;
  border-radius: calc(999 * var(--dp)) !important;
}

/* Touch / pen: the original 4px bar, same tier as css/scrollbar.css. */
@media (pointer: coarse) {
  .terminal-container :deep(.xterm-scrollable-element > .scrollbar.vertical),
  .terminal-container :deep(.xterm-scrollbar),
  .terminal-container :deep(.xterm-scrollable-element > .scrollbar > .slider) {
    width: 4px !important;
  }
}

[data-theme-base="dark"] .terminal-container {
  background: var(--terminal-bg, #1e1e2e);
}

:root:not([data-theme-base="dark"]) .terminal-container {
  background: var(--terminal-bg, #eff1f5);
}

.terminal-rebuild-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  background: rgba(0, 0, 0, 0.6);
  color: rgba(255, 255, 255, 0.8);
  font-size: var(--font-size-md);
  z-index: 8;
  user-select: none;
  -webkit-user-select: none;
}


.gesture-hint {
  position: absolute;
  top: 50%;
  left: 50%;
  transform: translate(-50%, -50%);
  font-size: calc(48 * var(--dp));
  color: rgba(255, 255, 255, 0.7);
  text-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.5);
  pointer-events: none;
  z-index: 5;
  user-select: none;
  -webkit-user-select: none;
}

.gesture-hint-enter-active {
  transition: opacity var(--duration-fast) ease;
}
.gesture-hint-leave-active {
  transition: opacity 0.4s ease;
}
.gesture-hint-enter-from,
.gesture-hint-leave-to {
  opacity: 0;
}

/* Error overlay: the shared EmptyState over an opaque panel surface. The
   surface is `--panel-page-bg` — the same one every other tab's empty state
   sits on — not a dark veil: the copy is themed tokens, so a black backdrop
   would make light-theme text unreadable. `position: absolute` + inset fills
   the terminal container; the component's own flex centres the block. */
.terminal-error-overlay {
  position: absolute;
  inset: 0;
  z-index: 10;
  background: var(--panel-page-bg);
}

/* The glyph wears the error dialect of the empty-state glyph: red at full
   opacity — the subdued "nothing here yet" look would read as a placeholder,
   not a failure (same recipe as the proxy panel's `.port-scan-error`). */
.terminal-error-overlay :deep(.empty-state__icon) {
  color: var(--color-red);
  opacity: 1;
}

/* Server reasons carry URLs, paths and process output: break anywhere instead
   of pushing the block wider than the pane. */
.terminal-error-overlay :deep(.empty-state__desc) {
  overflow-wrap: anywhere;
}

/* Toolbar styles (unchanged) */
.terminal-toolbar {
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
  background: var(--bg-secondary);
  border-top: 1px solid color-mix(in srgb, var(--border-color) 40%, transparent);
  --toolbar-key-hover: color-mix(in srgb, var(--text-primary) 7%, transparent);
  --toolbar-key-active: color-mix(in srgb, var(--text-primary) 12%, transparent);
  --toolbar-key-text: color-mix(in srgb, var(--text-primary) 72%, transparent);
  --toolbar-key-muted: color-mix(in srgb, var(--text-muted) 72%, transparent);
  --toolbar-key-selected-bg: color-mix(in srgb, var(--text-primary) 14%, transparent);
  --toolbar-key-selected-text: var(--text-primary);
  --toolbar-divider: color-mix(in srgb, var(--border-color) 48%, transparent);
}

[data-theme-base="dark"] .terminal-toolbar {
  background: var(--bg-secondary);
  --toolbar-key-hover: color-mix(in srgb, var(--text-primary) 9%, transparent);
  --toolbar-key-active: color-mix(in srgb, var(--text-primary) 16%, transparent);
  --toolbar-key-text: color-mix(in srgb, var(--text-primary) 64%, transparent);
  --toolbar-key-muted: color-mix(in srgb, var(--text-muted) 64%, transparent);
  --toolbar-key-selected-bg: color-mix(in srgb, var(--text-primary) 18%, transparent);
  --toolbar-key-selected-text: var(--text-primary);
  --toolbar-divider: color-mix(in srgb, var(--border-color) 52%, transparent);
}

.symbol-bar {
  padding: calc(3 * var(--dp)) var(--space-3) calc(3 * var(--dp));
  background: color-mix(in srgb, var(--bg-primary) 60%, var(--bg-secondary));
  border-top: 1px solid color-mix(in srgb, var(--text-primary) 10%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--text-primary) 8%, transparent);
  border-radius: 0;
}

.symbol-bar-scroll {
  display: flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
  scrollbar-width: none;
}
.symbol-bar-scroll::-webkit-scrollbar { display: none; }

.scroll-wrapper {
  position: relative;
  overflow: hidden;
  flex: 1;
  min-width: 0;
}
.scroll-wrapper::before,
.scroll-wrapper::after {
  content: '';
  position: absolute;
  top: 0;
  bottom: 0;
  width: 0;
  pointer-events: none;
  z-index: 1;
  transition: width var(--duration-slow) ease;
}
.scroll-wrapper::before {
  left: 0;
  background: linear-gradient(to right, var(--bg-secondary) 25%, transparent);
}
.scroll-wrapper::after {
  right: 0;
  background: linear-gradient(to left, var(--bg-secondary) 25%, transparent);
}
.scroll-wrapper.scroll-fade-left::before { width: 36px; }
.scroll-wrapper.scroll-fade-right::after { width: 36px; }

/* Symbol bar scroll-wrapper uses a slightly different background for its gradient */
.symbol-bar .scroll-wrapper::before {
  background: linear-gradient(to right, color-mix(in srgb, var(--text-primary) 3%, var(--bg-secondary)) 25%, transparent);
}
.symbol-bar .scroll-wrapper::after {
  background: linear-gradient(to left, color-mix(in srgb, var(--text-primary) 3%, var(--bg-secondary)) 25%, transparent);
}

.main-toolbar-row {
  display: flex;
  align-items: center;
  padding: var(--space-2) var(--space-3);
  gap: var(--space-1);
}

.gesture-toggle { flex-shrink: 0; }

.gesture-toggle.mode-selection {
  outline: 2px solid var(--accent-color);
  outline-offset: calc(-2 * var(--dp));
  border-radius: var(--radius-sm);
}

.toolbar-scroll {
  display: flex;
  align-items: center;
  gap: 0;
  overflow-x: auto;
  -webkit-overflow-scrolling: touch;
  width: 100%;
  scrollbar-width: none;
}
.toolbar-scroll::-webkit-scrollbar { display: none; }
/* Labels for the tool group: shown only when the whole strip fits without
   scrolling, so they can never push a key off-screen. The two fixed mode
   toggles outside the strip stay icon-only. */


.key-group { display: flex; align-items: center; gap: 3px; }
.key-group + .key-group { position: relative; margin-left: var(--space-3); }
.key-group + .key-group::before {
  content: '';
  position: absolute;
  left: calc(-4 * var(--dp));
  width: 1px;
  height: calc(16 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--toolbar-divider);
}

.toolbar-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: calc(32 * var(--dp));
  height: calc(32 * var(--dp));
  padding: 0 calc(5 * var(--dp));
  border: none;
  border-radius: 0;
  background: transparent;
  color: var(--toolbar-key-text);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-bold);
  letter-spacing: 0.01em;
  cursor: pointer;
  flex-shrink: 0;
  user-select: none;
  -webkit-user-select: none;
  touch-action: manipulation;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}
@media (hover: hover) {
  .toolbar-btn:hover { background: var(--toolbar-key-hover); }
}
.toolbar-btn:active { background: var(--toolbar-key-active); }
.toolbar-btn:focus-visible { outline: 2px solid color-mix(in srgb, var(--text-primary) 36%, transparent); outline-offset: 2px; }
.toolbar-btn.modifier.active { background: var(--toolbar-key-selected-bg); color: var(--accent-color); box-shadow: inset 0 -2px 0 var(--accent-color); }
.toolbar-btn.modifier.locked { background: var(--toolbar-key-selected-bg); color: var(--accent-color); box-shadow: inset 0 -2px 0 var(--accent-color); }
.toolbar-btn.shortcut { background: transparent; color: var(--toolbar-key-text); font-weight: 800; font-size: var(--font-size-xs); }
.toolbar-btn.shortcut:active { background: var(--toolbar-key-active); }
.toolbar-btn.danger { color: var(--toolbar-key-text); opacity: var(--opacity-soft); }
@media (hover: hover) {
  .toolbar-btn.danger:hover { opacity: 1; background: var(--toolbar-key-hover); }
}
.toolbar-btn.gesture-toggle { min-width: 32px; border-radius: 0; }

.btn-shift-tab {
  display: flex !important;
  flex-direction: column !important;
  gap: 0;
  line-height: 1;
  padding: calc(3 * var(--dp)) calc(5 * var(--dp));
}
.shift-tab-label { font-size: var(--font-size-2xs); font-weight: var(--font-weight-bold); line-height: 1.3; }

@media (max-width: 768px) {
  .main-toolbar-row { padding-bottom:max(var(--space-2), env(safe-area-inset-bottom)); }
}

@media (hover: none) {
  .toolbar-btn:hover { background: transparent; }
  .toolbar-btn.shortcut:hover { background: transparent; }
  .toolbar-btn.modifier.active:hover, .toolbar-btn.modifier.locked:hover { background: var(--toolbar-key-selected-bg); }
  .toolbar-btn.btn-func:hover { background: transparent; }
  .toolbar-btn.btn-func.modifier.active:hover, .toolbar-btn.btn-func.modifier.locked:hover { background: color-mix(in srgb, var(--accent-color) 14%, transparent); }
  .toolbar-btn:active { background: var(--toolbar-key-active); }
  .toolbar-btn.btn-func:active { background: color-mix(in srgb, var(--accent-color) 18%, transparent); }
}

.toolbar-btn.btn-func {
  color: var(--accent-color);
  border-radius: var(--radius-sm);
}
@media (hover: hover) {
  .toolbar-btn.btn-func:hover { background: color-mix(in srgb, var(--accent-color) 10%, transparent); }
}
.toolbar-btn.btn-func:active { background: color-mix(in srgb, var(--accent-color) 18%, transparent); }
/* Mode-selection keeps its outline, override the gesture-toggle active style for btn-func */
.toolbar-btn.btn-func.modifier.active { background: color-mix(in srgb, var(--accent-color) 14%, transparent); color: var(--accent-color); box-shadow: none; }
.toolbar-btn.btn-func.modifier.locked { background: color-mix(in srgb, var(--accent-color) 14%, transparent); color: var(--accent-color); box-shadow: none; }
.btn-func-group + .key-group { position: relative; margin-left: var(--space-3); }
.btn-func-group + .key-group::before {
  content: '';
  position: absolute;
  left: calc(-4 * var(--dp));
  width: 1px;
  height: calc(16 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--toolbar-divider);
}

.toolbar-btn.btn-modifier, .toolbar-btn.btn-nav, .toolbar-btn.btn-arrow, .toolbar-btn.btn-symbol, .toolbar-btn.btn-action { background: transparent; }
.toolbar-btn.btn-symbol { color: var(--toolbar-key-text); font-family: var(--font-mono); font-size: var(--font-size-xl); font-weight: var(--font-weight-bold); }

/* WebView bold compensation — same mechanism as chat markdown bold
 * (markdown-common.css): font-weight alone renders lighter/softer in Android
 * WebView (bold synthesized by fattening outlines), so thicken glyphs with a
 * thin uniform -webkit-text-stroke under [data-webview-mode] only. Applies to all
 * virtual keys and symbol buttons; shift-tab labels inherit it from .toolbar-btn. */
[data-webview-mode] .toolbar-btn {
  -webkit-text-stroke: 0.12px currentColor;
}
[data-webview-mode] .toolbar-btn.shortcut {
  -webkit-text-stroke: 0.1px currentColor;
}
</style>

<style>
/* Quick commands popup divider (unscoped because PopupMenu teleports to body) */
.quick-send-divider {
  height: 1px;
  background: var(--border-color);
  margin: var(--space-2) 0;
}

/* Quick commands item: label (flex-shrink 0) + command (ellipsis), no trailing inject button */
.quick-send-item .qs-label {
  flex-shrink: 0;
  font-weight: var(--font-weight-medium);
  max-width: 45%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.quick-send-item .qs-cmd {
  flex: 1;
  min-width: 0;
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Terminal theme picker (unscoped because PopupMenu teleports to body).
   Container surface comes from PopupMenu appSurface; the column / title /
   min-width chrome is in css/components.css and the .theme-item row rules in
   assets/theme-picker.css — both shared with the app-header and public-share
   pickers (all of them are teleported to <body>). Only the load/error states
   are terminal-specific. */
.theme-picker-status { padding: var(--space-5) var(--space-6); text-align: center; color: var(--text-muted); font-size: var(--font-size-sm); }
.theme-picker-error { display: flex; flex-direction: column; gap: var(--space-4); align-items: center; }
.theme-retry-btn { padding: var(--space-2) var(--space-6); border: 1px solid var(--border-color); border-radius: var(--radius-xs); background: transparent; color: var(--text-primary); cursor: pointer; font-size: var(--font-size-sm); }

/* New-tab menu (unscoped: PopupMenu teleports to body). Two entries: a local
   shell or an SSH connection; each carries a one-line hint. */
.add-menu-item {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
  font-size: var(--font-size-sm);
}
.add-menu-item:hover { background: var(--bg-tertiary, rgba(0, 0, 0, 0.05)); }
.add-menu-icon { flex-shrink: 0; margin-top: 2px; color: var(--text-muted); }
.add-menu-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.add-menu-text small { color: var(--text-muted); font-size: var(--font-size-2xs); line-height: 1.4; }
</style>
