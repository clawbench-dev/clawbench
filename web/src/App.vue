<template>
  <div>
    <!-- Loading state: show nothing while checking auth -->
    <div v-if="isAuthenticated === null" style="display:none" />

    <!-- Login -->
    <LoginView v-else-if="!isAuthenticated" @login-success="handleLoginSuccess" />

    <!-- Main app -->
    <div v-else class="app-container" :class="{ 'chat-keyboard-open': chatKeyboardActive, 'terminal-keyboard-open': terminalKeyboardNeedsShrink, 'project-switching': switchingProject }" :key="projectKey">
      <!-- Custom wallpaper layer (rendered when a wallpaper is active). The image
           is an <img> (not a CSS background-image) so swapping :src reliably
           re-decodes in Android WebView — CSS-var-driven background-image swaps
           sometimes need an app restart to repaint. -->
      <div v-show="wallpaperActive" class="wallpaper-layer" aria-hidden="true">
        <!-- Bound to wallpaperUrl, not wallpaperActive: in wave mode the layer
             is active but there is no image, and an <img src=""> makes some
             browsers request the current page URL. -->
        <img
          v-if="wallpaperUrl"
          :src="wallpaperUrl"
          class="wallpaper-image"
          :class="{
            'wallpaper-image--edge-fade': wallpaperEdgeFade,
            'local-media-hidden': wallpaperFailed,
          }"
          :style="wallpaperImageStyle"
          alt=""
          draggable="false"
          @error="onWallpaperError"
          @load="wallpaperFailed = false"
        />
        <AnimatedWallpaper
          v-else-if="waveActive"
          :style-id="wallpaperAnimatedStyle"
          :speed="wallpaperWaveSpeed"
          :params="wallpaperStyleParams"
        />
        <div class="wallpaper-scrim"></div>
      </div>
      <WelcomeOverlay ref="welcomeOverlay" @start-chat="handleSessionCreate" @open-settings="openSettingsCategory" />
      <UpgradePromptOverlay ref="upgradePromptOverlay" />
      <UpgradeDialog ref="upgradeDialogRef" />
      <AppHeader
        :project-root="projectRoot"
        :home-dir="homeDir"
        :current-file-name="currentFileNameForHeader"
        :current-file-path="currentFile?.path"
        :recent-files-available="recentFilesCount"
        @open-project-dialog="handleOpenProjectDialog"
        @select-recent-file="handleAppHeaderRecentFileSelect"
      />
      <ConnectionOverlay />

      <main class="main-content" :class="{ 'wide-screen': isWideScreen }">
        <!-- Wide-screen vertical dock (non-chat tabs only) -->
        <div v-show="isWideScreen" class="wide-dock">
          <div ref="wideDockRef" class="wide-dock-center">
            <div class="dock-active-indicator wide-dock-active-indicator" v-show="!leftCollapsed" :style="wideDockIndicatorStyle"></div>
            <!-- ONE ordered list: every left-column tab, in the user's order.
                 There is no fixed head any more — the manager can drag any
                 entry (including settings) anywhere. Each button carries its
                 own badge/dot/state classes from the plugin's declaration.
                 Only the first N entries that fit the rail's height render
                 inline; the rest move into the overflow menu, exactly like the
                 narrow bottom dock. -->
            <template v-for="tab in wideInlineTabs" :key="tab">
              <DockTabButton
                :tab="tab"
                variant="wide"
                :active="leftTab === tab && !leftCollapsed"
                :suppress-badge="leftTab === tab"
                @click="handleWideDockTabClick(tab)"
              />
            </template>
            <!-- Single remaining popup item shown directly (no overflow menu) -->
            <DockTabButton
              v-if="wideSingleDirectTab"
              :tab="wideSingleDirectTab"
              variant="wide"
              :active="leftTab === wideSingleDirectTab && !leftCollapsed"
              :suppress-badge="leftTab === wideSingleDirectTab"
              @click="handleWideDockTabClick(wideSingleDirectTab)"
            />
            <!-- Overflow button (popup has >1 items). Gated on the layout too:
                 both docks stay mounted, and a hidden duplicate would make
                 `.dock-overflow-btn` ambiguous (E2E locators, strict mode). -->
            <div v-if="isWideScreen && wideShowOverflowButton" class="dock-overflow-wrapper">
              <button
                ref="wideOverflowBtnRef"
                class="dock-btn dock-overflow-btn"
                :class="{ active: isWideOverflowTabActive }"
                v-tip:right="wideOverflowButtonTitle"
                :aria-label="wideOverflowButtonTitle"
                :aria-expanded="wideOverflowMenuOpen"
                aria-haspopup="menu"
                @click.stop="toggleWideOverflowMenu"
              >
                <component :is="wideOverflowButtonIcon" />
              </button>
              <span v-if="wideOverflowBadgeCount > 0 && !isWideOverflowTabActive" class="dock-badge dock-badge-count count-badge" :class="{ 'dock-badge-pop': wideOverflowPop }" @animationend="onWideOverflowBadgeAnimEnd">{{ formatBadgeCount(wideOverflowBadgeCount) }}</span>
            </div>
          </div>
        </div>

        <div class="content-area" id="contentArea" :class="{ 'has-chat-rail': isWideScreen && chatCollapsed }">
          <SplitView
            :enabled="isWideScreen"
            :ratio="splitRatio"
            :collapsed="leftCollapsed"
            :right-collapsed="chatCollapsed && isWideScreen"
            :collapse-left="isWideScreen"
            :collapse-right="isWideScreen"
            :collapse-left-title="t('nav.hideLeftPane')"
            :collapse-right-title="t('nav.hideChat')"
            @update:ratio="onSplitRatioChange"
            @collapse="onSplitCollapse"
          >
            <template #left>
              <div class="col-left" v-show="isWideScreen || activeTab !== 'chat'" @pointerdown="onLeftPanePointerDown" @focusin="setActivePane('left')">
                <!-- 页签栏（宽屏才有）：当前页签的图标 + 名称居中 + 最小化 / 最大化。
                     它是一条独立的窄行（26dp，比下面的页头矮一截），所以页签自己的
                     页头（高度 36dp 的那条）完整拥有自己那一行，不再需要往右让出
                     窗口控制的位置，也不会因为页头换了高度就错位。 -->
                <PanelTitleBar
                  :title="panelTitleBar.title"
                  :icon="panelTitleBar.icon"
                  :image="panelTitleBar.image"
                />
                <!-- TabPanel 是 absolute inset:0，贴着这一块走 —— 页签栏之下、
                     面板内容之上。 -->
                <div class="col-left-body">
                <!-- File Manager Tab (directory browsing only) -->
                <TabPanel tabId="browse" :activeTab="leftPanelActive" :noHeader="true">
                  <div class="browse-panel">
                    <FileManagerContent
                      ref="fileManagerRef"
                      :entries="dirEntries"
                      :current-dir="currentDir"
                      :current-file="currentFile"
                      :show-hidden="showHidden"
                      :sort-field="sortField"
                      :sort-dir="sortDir"
                      :dir-loading="store.state.dirLoading"
                      :keyboard-active="fileManagerShortcutActive"
                      @navigate-dir="handleNavigateDir"
                      @navigate-back="handleNavigateBack"
                      @select-file="handleBrowseSelectFile"
                      @new-file="handleNewFile"
                      @toggle-sort="handleToggleSort"
                      @toggle-hidden="toggleHidden"
                      @rename="handleRename"
                      @delete="handleDelete"
                      @batch-delete="handleBatchDelete"
                      @refresh="handleRefresh"
                      @open-terminal="handleOpenTerminal"
                    />
                  </div>
                </TabPanel>

                <!-- File View Tab (opened file preview) -->
                <TabPanel tabId="view" :activeTab="leftPanelActive" :noHeader="true">
                  <!-- Lives inside the view tab scope so leaving the tab hides
                       and closes the teleported dialog (TabPanel scope). -->
                  <ShareLinkDialog
                    :open="shareLinkOpen"
                    :file="currentFile"
                    @close="shareLinkOpen = false"
                  />
                  <FileDetailsDrawer
                    :file="currentFile"
                    :open="detailsDrawer.effectiveOpen.value && fileNav.overlayOpen.value"
                    @close="detailsDrawer.close()"
                  />
                  <div class="view-panel">
                    <FileOverlay
                      v-if="fileNav.overlayOpen.value"
                      ref="fileOverlayRef"
                      :overlay-open="fileNav.overlayOpen.value"
                      :current-file="currentFile"
                      :file-loading="store.state.fileLoading"
                      :toc-open="effectiveTocOpen"
                      :search-open="viewSearchActive"
                      :search-drawer-open="searchDrawer.effectiveOpen.value"
                      :markdown-view-mode="markdownViewMode"
                      :file-history-open="fileHistoryDrawer.effectiveOpen.value"
                      :toc-file="tocFile"
                      :pdf-outline="pdfOutline"
                      :can-navigate-back="canNavigateBackInView"
                      :back-label="viewBackLabel"
                      :chat-quote="true"
                      @delete="handleDelete($event)"
                      @show-details="detailsDrawer.open()"
                      @open-git-history="openFileHistory"
                      @toggle-toc="handleToggleToc"
                      @close-toc="tocDockPref.close()"
                      @toggle-search="currentFile?.content && toggleViewSearch()"
                      @close-search="closeViewSearch()"
                      @search-change="viewSearchActive = !!$event"
                      @toggle-view="markdownViewMode = markdownViewMode === 'rendered' ? 'raw' : 'rendered'"
                      @refresh="handleRefresh"
                      @jump="(line: number, anchorId?: string) => scrollToLine(line, undefined, store.state.currentFile?.path, anchorId)"
                      @jump-page="handleJumpPdfPage"
                      @close-git-history="fileHistoryDrawer.close()"
                      @open-file="handleOverlayOpenFile"
                      @overlay-close="handleOverlayClose"
                      @close-untitled="handleCloseUntitled"
                      @navigate-back="handleFileHistoryBack"
                      @navigate-forward="handleFileHistoryForward"
                      @capture-scroll="handleCaptureFileScroll"
                      @share-link="openShareLinkDialog"
                      @quote-in-chat="handleFileQuoteInChat"
                      @set-as-background="handleSetAsBackground"
                      @open-search="openFileSearch"
                    />
                    <div v-else class="view-panel-empty" :class="{ 'has-recent': viewEmptyTab === 'recent' ? recentFileEntries.length : favoriteEntryList.length }">
                      <!-- Same one-row header as every other tab: the section
                           glyph lives in this header, then the title, with the
                           window controls overlaid at the right. Without it the
                           empty state's title floated with no baseline and no
                           bottom border. -->
                      <div class="view-empty-header">
                        <span class="panel-header-icon" aria-hidden="true"><FileText :size="16" /></span>
                        <PanelTabBar
                          embedded
                          :model-value="viewEmptyTab"
                          :tabs="viewEmptyTabs"
                          @select="switchViewEmptyTab($event as 'recent' | 'favorites')"
                        />
                      </div>
                      <div class="view-empty-body">
                      <template v-if="viewEmptyTab === 'recent'">
                        <template v-if="recentFileEntries.length">
                          <div class="view-empty-recent">
                            <div class="view-empty-recent-list">
                              <div
                                v-for="entry in recentFileEntries"
                                :key="entry.path"
                                class="view-empty-recent-item"
                                @click="handleAppHeaderRecentFileSelect(entry.path)"
                              >
                                <FileIcon :path="entry.path" :size="16" />
                                <div class="view-empty-recent-text">
                                  <span class="view-empty-recent-name">{{ baseName(entry.path) }}</span>
                                  <span class="view-empty-recent-dir">{{ dirName(entry.path) }}</span>
                                </div>
                                <button
                                  class="view-empty-recent-remove"
                                  type="button"
                                  :title="t('appHeader.removeRecentFile')"
                                  :aria-label="t('appHeader.removeRecentFile')"
                                  @click.stop="removeRecentFile(entry.path)"
                                >
                                  <X :size="14" />
                                </button>
                              </div>
                            </div>
                          </div>
                          <button class="fbtn fbtn-primary view-empty-manager-btn" @click="switchTab('browse')">
                            <FolderOpen :size="16" />
                            <span>{{ t('nav.fileManager') }}</span>
                          </button>
                        </template>
                        <EmptyState
                          v-else
                          :icon="FileText"
                          :title="t('appHeader.noRecentFiles')"
                          :desc="t('appHeader.noRecentFilesDesc')"
                        >
                          <template #action>
                            <button class="fbtn fbtn--lg fbtn-primary" @click="switchTab('browse')">
                              <FolderOpen :size="16" />
                              <span>{{ t('nav.fileManager') }}</span>
                            </button>
                          </template>
                        </EmptyState>
                      </template>
                      <template v-else>
                        <template v-if="favoriteEntryList.length">
                          <div class="view-empty-recent">
                            <div class="view-empty-recent-list">
                              <FavoriteRow
                                v-for="fav in favoriteEntryList"
                                :key="fav.path"
                                :path="fav.path"
                                :type="fav.type"
                                @go="openFavoriteFromRecent(fav)"
                                @remove="removeFavoriteEntry(fav.path)"
                              />
                            </div>
                          </div>
                          <button class="fbtn fbtn-primary view-empty-manager-btn" @click="switchTab('browse')">
                            <FolderOpen :size="16" />
                            <span>{{ t('nav.fileManager') }}</span>
                          </button>
                        </template>
                        <EmptyState
                          v-else
                          :icon="Star"
                          :title="t('file.favorite.empty')"
                          :desc="t('file.favorite.emptyHint')"
                          data-role="view-favorites-empty"
                        >
                          <template #action>
                            <button class="fbtn fbtn--lg fbtn-primary" @click="switchTab('browse')">
                              <FolderOpen :size="16" />
                              <span>{{ t('nav.fileManager') }}</span>
                            </button>
                          </template>
                        </EmptyState>
                      </template>
                      </div>
                    </div>
                  </div>
                </TabPanel>

                <!-- Every non-core left tab. The panel component, its props and
                     its listeners all come from that plugin's dock.ts; App.vue
                     no longer imports optional panels or writes a TabPanel block
                     per plugin. -->
                <TabPanel
                  v-for="tab in genericDockTabs"
                  :key="tab"
                  :tabId="tab"
                  :activeTab="leftPanelActive"
                  :noHeader="true"
                >
                  <DockPanelHost
                    :tab-id="tab"
                    :active="panelIsActive(tab)"
                    :host="dockPanelHost"
                    :extras="dockPanelExtras"
                  />
                </TabPanel>

                <!-- 运行期应用：一个应用一个 iframe，沙箱里没有 allow-same-origin。
                     坏的也建面板：它显示坏在哪，而不是让入口点下去没反应。 -->
                <TabPanel
                  v-for="app in dockHostAppEntries"
                  :key="hostAppTabId(app.id)"
                  :tabId="hostAppTabId(app.id)"
                  :activeTab="leftPanelActive"
                  :noHeader="true"
                >
                  <HostAppFrame
                    :app="app"
                    :active="panelIsActive(hostAppTabId(app.id))"
                    @inject-chat="onHostAppInjectChat"
                    @open-chat="onHostAppOpenChat"
                    @open-workflow="onHostAppOpenWorkflow"
                    @open-file="onHostAppOpenFile"
                    @runtime-changed="loadHostApps"
                  />
                </TabPanel>
                </div>
              </div>
            </template>

            <template #right>
              <OverlayScopeProvider :target="rightPaneEl">
              <div class="col-right" ref="rightPaneEl" data-overlay-scope v-show="isWideScreen || activeTab === 'chat'" @pointerdown="setActivePane('right')" @focusin="setActivePane('right')">
                <div class="col-right-chat">
                  <div class="chat-panel-row">
                  <!-- Chat column: title bar + chat panel. Keeping the title
                       bar inside this column (rather than spanning the whole
                       right pane) leaves the session sidebar full-height. -->
                  <!-- The drag handlers AND the drop highlight both live on
                       `.chat-col` — the only element whose box is the chat
                       column and nothing else.
                       Everything above it in this tree is a `flex: 1` row that
                       also contains the session sidebar (`.col-right-chat`,
                       `.chat-panel-row`), so binding to any of them means
                       "dragging over the sidebar keeps the overlay lit" — which
                       is exactly the reported bug. Only `.chat-col` closes
                       before <SessionSidebar> opens. The two areas are separate
                       destinations (drop on chat = attach/quote; drop on a
                       session row = quote into THAT session), so their
                       highlights must not share one range. -->
                  <div class="chat-col" :class="{ 'chat-drop-active': chatDropActive }" @dragenter="onChatColDragEnter" @dragover="onChatColDragOver" @dragleave="onChatColDragLeave" @drop="onChatColDrop">
                  <div class="chat-title-bar" :data-state="titleBarState">
                    <!-- Session switch in flight: identity was cleared and the
                         new session's metadata has not arrived yet. Stand in
                         with a skeleton instead of flashing a placeholder (the
                         old "AI 对话" fallback) or the previous session's title. -->
                    <template v-if="switching">
                      <div class="skeleton-block skeleton-circle chat-title-skeleton-avatar"></div>
                      <div class="skeleton-block chat-title-skeleton-title"></div>
                    </template>
                    <template v-else>
                    <!-- 只读壳（归档会话 / 定时任务执行）：顶栏换内容不换元素 ——
                         同一个 .chat-title-bar 的第三种 / 第二种状态，底色与左缘
                         色条由 [data-state] 给，右侧侧栏按钮照旧在。 -->
                    <ChatReadOnlyBanner
                      v-if="isReadOnlySession"
                      :mode="readOnlyMode"
                      :task-name="sessionIdentity.currentSessionTask.value?.taskName || ''"
                      :at="sessionIdentity.currentSessionTask.value?.at || ''"
                    />
                    <template v-else>
                    <!-- Group sessions: the header shows an overlapping avatar
                         stack (host first, then members) with a trailing "+"
                         that opens member management. Single-agent sessions
                         keep the original icon + name. -->
                    <GroupAvatarStack
                      v-if="isGroupSession"
                      ref="groupAvatarStackRef"
                      :sessionId="sessionIdentity.currentSessionId.value"
                      :members="groupMembers"
                      :hostMemberId="groupHostMemberId"
                      :autoApprove="groupAutoApprove"
                      :mode="groupMode"
                      :parallelDefault="groupParallelDefault"
                      :cruise="groupCruise"
                      :isGroup="isGroupSession"
                      :groupRunning="sessionIdentity.runningSessions.value.has(sessionIdentity.currentSessionId.value)"
                      @changed="refreshGroupMembers(sessionIdentity.currentSessionId.value)"
                    />
                    <!-- Workflow run sessions: the same stacked-agent preview the
                         group header shows, over the agents the run's graph uses.
                         The run has no agent of its own (its rows are per-node
                         node sessions), so this replaces the single-agent entry
                         rather than sitting beside it. -->
                    <WorkflowAvatarStack
                      v-else-if="isWorkflowSession"
                      :agentIds="workflowRunAgentIds"
                      size="md"
                    />
                    <!-- Single-agent sessions: the agent's icon AND name together
                         form the entry point to its config page (same target as
                         the speaker avatar on a bubble and the big glyph in the
                         empty state). One button wrapping both, so there is no
                         dead gap between them and the hit area matches what
                         looks clickable. This does NOT collide with renaming:
                         renaming lives on the session title row below and on
                         the pencil right after that title, which is exactly why the
                         agent name was made clickable and the session title was
                         not reused for this. -->
                    <span v-else-if="sessionIdentity.currentAgentId.value" class="bs-header-title">
                      <button
                        type="button"
                        class="chat-title-agent-btn"
                        data-action="open-agent-config"
                        :title="t('session.configAgent')"
                        :aria-label="t('session.configAgent')"
                        @click.stop="openAgentConfig(sessionIdentity.currentAgentId.value)"
                      >
                        <AgentIcon :backend="getAgentBackend(sessionIdentity.currentAgentId.value)" :name="getAgentName(sessionIdentity.currentAgentId.value)" :avatar="getAgentAvatar(sessionIdentity.currentAgentId.value)" size="md" />
                        <span class="chat-title-agent-name">{{ sessionIdentity.agentHeaderTitle.value }}</span>
                      </button>
                    </span>
                    <!-- Session title + rename pencil: one button, same pattern
                         as the workflow name button (text + 12px pencil inside
                         one clickable control). Kept a SEPARATE element from the
                         agent button above, because the two clicks do different
                         things. The title text is the shrinkable part; the
                         button keeps an 80dp floor and the pencil never shrinks.
                         Workflow run sessions use the SAME button: the row is a
                         normal session and the backend allows renaming it (only
                         the run's own settings stay read-only). -->
                    <button
                      v-if="sessionIdentity.currentSessionId.value && !switching"
                      type="button"
                      class="chat-title-name-btn"
                      data-action="rename-session"
                      :title="t('chat.sessionRename.tooltip')"
                      @click="handleRenameSession"
                    >
                      <span class="chat-title-name-text">{{ sessionIdentity.currentSessionTitle.value || t('chat.sessionRename.untitled') }}</span>
                      <Pencil :size="12" />
                    </button>
                    </template>
                    </template>
                    <!-- Re-open affordance for the session sidebar, right-most in
                         the bar. ONLY rendered while the sidebar is collapsed on
                         a wide screen: when it is open, its own header carries
                         the close (X) button, so a second control here would
                         duplicate it. Narrow screens get the session drawer
                         instead (the sidebar is not rendered at all there) —
                         hence the isWideScreen check. PanelLeftOpen (lucide's
                         alias for SidebarOpen) is the counterpart of that X:
                         "open the left panel". -->
                    <button
                      v-if="isWideScreen && !sessionSidebar.open.value"
                      class="chat-title-sidebar-btn"
                      data-action="open-session-sidebar"
                      :title="t('session.openSidebar')"
                      :aria-label="t('session.openSidebar')"
                      @click.stop="sessionSidebar.openSidebar()"
                    >
                      <PanelLeftOpen :size="16" />
                    </button>
                  </div>
                  <!-- Chat Tab (title bar is now the shared one above) -->
                  <TabPanel class="chat-tab-panel" noHeader tabId="chat" :activeTab="chatActive" :overlay-scope="false">
                    <ChatPanelContent
                      ref="chatPanelContentRef"
                      :active="isWideScreen || activeTab === 'chat'"
                      :keyboard-active="chatShortcutActive"
                      :current-file="currentFile"
                      :current-dir="currentDir"
                      :group-members="groupMembers"
                      :group-mode="groupMode"
                      :group-parallel-default="groupParallelDefault"
                      :group-host-member-id="groupHostMemberId"
                      :group-cruise="groupCruise"
                      :resolve-group-speaker="resolveGroupSpeaker"
                      :resolve-group-speaker-by-name="resolveGroupSpeakerByName"
                      :resolve-workflow-speaker="resolveWorkflowSpeaker"
                      @open="switchTab('chat')"
                      @task-card-click="onTaskCardClick"
                      @open-app="onOpenApp"
                      @open-snapshot="onOpenWorkflowSnapshot"
                      @open-session-search="sessionSearchDrawer.open()"
                      @open-group-settings="openGroupSettings"
                      @refresh-group-members="refreshGroupMembers(sessionIdentity.currentSessionId.value)"
                      @open-agent-config="openAgentConfig"
                      @toggle-group-cruise="onToggleGroupCruise"
                      @toggle-group-parallel="onToggleGroupParallel"
                    />
                  </TabPanel>
                  <!-- The hint is centered on the CHAT column, not on
                       .chat-panel-row: that row also spans the session sidebar,
                       so centering there would push the pill off the chat. -->
                  <div v-if="chatDropActive" class="chat-drop-hint">
                    <MessageSquare v-if="chatDropKind === 'quote'" :size="16" />
                    <Paperclip v-else :size="16" />
                    {{ chatDropKind === 'quote' ? t('chat.dropToQuote') : t('file.dropToAttach') }}
                  </div>
                  </div>
                  <SessionSidebar
                    ref="sessionSidebarRef"
                    v-show="sessionSidebar.open.value && isWideScreen"
                    :width="sessionSidebar.width.value"
                    :current-session-id="sessionIdentity.currentSessionId.value"
                    :running-session-ids="sessionIdentity.runningSessions.value"
                    :is-active="sessionSidebar.open.value && isWideScreen"
                    @resize="sessionSidebar.setWidth"
                    @close="sessionSidebar.closeSidebar"
                    @select="handleSessionSelect"
                    @archive="handleSessionArchive"
                    @destroy="handleSessionDestroy"
                    @open-session-search="sessionSearchDrawer.open()"
                    @create-agent-select="sessionIdentity.openAgentSelector"
                  />
                  </div>
                </div>
              </div>
              </OverlayScopeProvider>
            </template>
          </SplitView>

          <!-- Collapsed-chat rail. When the chat pane is hidden it is
               `display:none`, so this 30px strip at the right edge is the ONLY
               thing left of it — and therefore the only way back. Keeping a
               sliver (rather than a floating button) is what makes the pane
               read as "pushed aside" instead of "gone": it preserves the
               boundary the user just collapsed, and the unread count stays
               visible while the conversation is out of sight. -->
          <button
            v-if="isWideScreen && chatCollapsed"
            class="chat-rail"
            data-action="show-chat"
            :title="t('nav.showChat')"
            :aria-label="t('nav.showChat')"
            @click.stop="toggleChatPane"
          >
            <span class="chat-rail-icon">
              <MessageSquare />
              <span
                class="chat-rail-label"
                :class="chatRailLabelIsCjk ? 'chat-rail-label--stack' : 'chat-rail-label--sideways'"
              >
                <template v-if="chatRailLabelIsCjk"><span v-for="(ch, i) in chatRailLabelChars" :key="i">{{ ch }}</span></template>
                <template v-else>{{ chatRailLabel }}</template>
              </span>
              <span v-if="store.state.chatUnreadCount > 0" class="count-badge chat-rail-badge">{{ formatBadgeCount(store.state.chatUnreadCount) }}</span>
            </span>
          </button>
        </div>
      </main>

      <Lightbox ref="lightboxRef" />
      <BlockLandscape />

      <ProjectDialog
        :open="projectDialogOpen"
        @close="projectDialogOpen = false"
      />

      <!-- Quote question floating bar (shared by narrow and wide layouts).

           Teleported to <body>, like the app header itself. It MUST NOT stay a
           descendant of .app-container: that element is `position: fixed`, and
           a fixed box always establishes a stacking context, so every z-index
           inside it is compared only against its siblings — the bar's
           `--z-quote-bar` (2400) was silently clamped below the body-level
           header (1100), and a bar anchored near the top of the viewport was
           painted UNDER it. Raising the number cannot fix that (verified with
           real CSS: 2400 and even 9999 both lost to the header); only leaving
           the container does. The lifecycle stays bound to .app-container,
           which is what tears the bar down on a project switch. -->
      <Teleport to="body">
        <QuoteQuestionBar
          :visible="quoteQuestion.visible.value"
          :quoteData="quoteQuestion.quoteData.value"
          :anchor="quoteQuestion.anchorRect.value"
          :composerMode="quoteQuestion.composerMode.value"
          :composerAttachment="quoteQuestion.composerAttachment.value"
          :expandRequest="quoteQuestion.expandRequest.value"
          :context-label="quoteQuestion.inspectContext.value || ''"
          @add="onQuoteBarAdd"
          @send="onQuoteBarSend"
          @select-parent="quoteQuestion.selectInspectParent()"
          @close="quoteQuestion.closeSheet()"
          @pin="quoteQuestion.pinBar()"
          @unpin="quoteQuestion.unpinBar()"
          @translate="onQuoteBarTranslate"
        />
      </Teleport>

      <!-- Conversation picker: the destination for every quote / attachment,
           opened from any screen (including the chat's own message list, so a
           message can be quoted into a different conversation). -->
      <SessionPickerDialog
        :open="sessionPickerOpen"
        :scope-target="pickerScopeTarget"
        :mode="pickerIntent"
        @select="confirmTarget({ kind: 'session', id: $event })"
        @select-and-open="confirmTarget({ kind: 'session', id: $event }, { openAfter: true })"
        @create="confirmTarget({ kind: 'create' })"
        @create-and-open="confirmTarget({ kind: 'create' }, { openAfter: true })"
        @close="cancelTarget()"
      />

      <!-- Translation result sheet. Shared by the desktop floating toolbar's
           翻译 button and the Android native selection menu (whose menu
           dismisses before the reply arrives and cannot host content).
           Removing the text closes the request. -->
      <TranslateSheet
        :open="!!quoteQuestion.nativeTranslateText.value"
        :text="quoteQuestion.nativeTranslateText.value"
        :scope-target="quoteQuestion.nativeTranslateScopeTarget.value"
        @close="closeTranslateSheet"
      />

      <!-- MCP 危险动作确认：只展示队首请求，答复后自动弹下一条 -->

      <OverlayScopeProvider :target="rightPaneEl">
      <!-- Session drawer — bound to chat tab, auto-closes when leaving chat -->
      <SessionDrawer
        ref="sessionDrawerRef"
        :open="sessionIdentity.sessionDrawer.effectiveOpen.value"
        :currentSessionId="sessionIdentity.currentSessionId.value"
        :runningSessionIds="sessionIdentity.runningSessions.value"
        :currentAgentId="sessionIdentity.currentAgentId.value"
        @close="sessionIdentity.sessionDrawer.close()"
        @select="handleSessionSelect"
        @create="handleSessionCreate"
        @create-group="handleGroupCreate"
        @create-workflow="handleWorkflowCreate"
        @archive="handleSessionArchive"
        @destroy="handleSessionDestroy"
        @open-session-search="sessionSearchDrawer.open()"
        @pin="handleDrawerPin"
      />

      <!-- Session search drawer -->
      <SessionSearchDrawer
        ref="sessionSearchDrawerRef"
        :open="sessionSearchDrawer.effectiveOpen.value"
        @close="sessionSearchDrawer.close()"
        @open="handleOpenFromSearch"
        @resume="handleResumeFromSearch"
        @destroy="handleDestroyFromSearch"
        @open-acp-sessions="handleOpenAcpSessionsFromSearch"
      />

      <!-- ACP session resume drawer -->
      <AcpSessionDrawer
        :open="acpSessionDrawer.effectiveOpen.value"
        :agentId="sessionIdentity.currentAgentId.value"
        @close="acpSessionDrawer.close()"
        @select="handleAcpSessionSelect"
      />
      </OverlayScopeProvider>

      <!-- Bottom dock (tab bar). Hidden while the soft keyboard is open: on a
           mobile browser the fixed layout keeps full height, so the dock would
           sit behind the IME. Android WebView is covered too (see
           useSoftKeyboard). -->
      <div v-if="isAuthenticated" v-show="!isWideScreen && !isSoftKeyboardOpen" class="bottom-dock-wrapper">
        <div ref="dockRef" class="bottom-dock">
          <div class="dock-center">
            <div class="dock-active-indicator" :style="dockIndicatorStyle"></div>
            <DockTabButton
              tab="chat"
              variant="inline"
              :active="activeTab === 'chat'"
              @click="switchTab('chat')"
            />
            <!-- Left-column tabs: ONE ordered list, same source as the wide
                 dock. The overflow split only decides how many of them fit
                 inline; it never reorders them. Host apps are part of the same
                 list now, so they get promoted into the overflow menu instead
                 of overflowing the bar. -->
            <template v-for="tab in inlineOverflowTabs" :key="tab">
              <DockTabButton
                :tab="tab"
                variant="inline"
                :active="activeTab === tab"
                @click="activateDockTab(tab)"
              />
            </template>
            <!-- Single remaining popup item shown directly (no overflow menu) -->
            <DockTabButton
              v-if="singleDirectTab"
              :tab="singleDirectTab"
              variant="inline"
              :active="activeTab === singleDirectTab"
              @click="activateDockTab(singleDirectTab)"
            />
            <!-- Overflow button (popup has >1 items). Same layout gate as the
                 wide rail: only the visible dock may own a
                 `.dock-overflow-btn`. -->
            <div v-if="!isWideScreen && showOverflowButton" class="dock-overflow-wrapper">
              <button
                ref="overflowBtnRef"
                class="dock-btn dock-overflow-btn"
                :class="{ active: isOverflowTabActive }"
                @click.stop="toggleOverflowMenu"
                :title="overflowButtonTitle"
                :aria-expanded="overflowMenuOpen"
                aria-haspopup="menu"
              >
                <component :is="overflowButtonIcon" />
              </button>
              <span v-if="overflowBadgeCount > 0 && !isOverflowTabActive" class="dock-badge dock-badge-count count-badge" :class="{ 'dock-badge-pop': overflowPop }" @animationend="onOverflowBadgeAnimEnd">{{ formatBadgeCount(overflowBadgeCount) }}</span>
            </div>
          </div>
        </div>
        <div class="dock-safe-area"></div>
      </div>
    </div>

    <Teleport to="body">
      <Transition name="dock-popup">
        <div v-if="overflowMenuOpen" class="dock-overflow-popup dock-overflow-popup--stack" :style="overflowPopupStyle" @keydown.escape="overflowMenuOpen = false">
          <div class="dock-overflow-popup-body">
            <DockTabButton
              v-for="tab in popupOverflowTabs"
              :key="tab"
              :tab="tab"
              variant="popup"
              :active="activeTab === tab"
              @click="handleOverflowSelect(tab)"
            />
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- Wide-screen dock overflow: a flyout to the RIGHT of the vertical rail,
         bottom-aligned with the overflow button (the button is the last item,
         so the menu grows upwards). Same rows as the bottom dock's popup. -->
    <Teleport to="body">
      <Transition name="dock-popup">
        <div v-if="wideOverflowMenuOpen" class="dock-overflow-popup dock-overflow-popup--side" :style="wideOverflowPopupStyle" @keydown.escape="wideOverflowMenuOpen = false">
          <DockTabButton
            v-for="tab in widePopupTabs"
            :key="tab"
            :tab="tab"
            variant="popup"
            :active="leftTab === tab"
            @click="handleWideOverflowSelect(tab)"
          />
        </div>
      </Transition>
    </Teleport>

    <!-- Download progress. Floats at the very top of the screen (on top of
         the app header) and is taken out of flow, so a download never pushes
         the layout around; the user can drag it and the position is
         remembered. Sits at the root (not inside .app-container) because the
         login page downloads the
         APK before the user is signed in — inside the authenticated branch the
         bar never mounted there and the click looked dead (#698). -->
    <DownloadProgressBar
      :visible="downloadVisible"
      :file-name="downloadFileName"
      :received="downloadReceived"
      :total="downloadTotal"
      :speed="downloadSpeed"
      @cancel="cancelDownload"
    />

    <ToastNotification :toast="toast" />
    <CommitDetailPopover />
    <VoiceOverlay />
    <CompletionPopover />
    <DialogOverlay />
    <UploadConflictDialog />
    <InertPathPicker />
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted, provide, nextTick, type CSSProperties, type Component, type Ref } from 'vue'
import { appLog, setLogCaptureEnabled, stopFlushTimer } from '@/utils/appLog'
import { jankMark } from '@/utils/jankMonitor'
import { setAuthRedirectEnabled } from '@/utils/authExpiry'
import { getNative } from '@/utils/clawbenchNative'
import { attemptSavedPasswordLogin } from '@/utils/savedPasswordLogin'
import { hasOpenDrawer } from '@/utils/drawerStack'
import { resolveThemeId, applyThemeAttributes, buildThemePalette, isDarkTheme } from '@/utils/themeMeta'
import { applyWallpaper, applyWallpaperScrim, resolvePanelOpacity, currentThemeIsDark, resolveWallpaperUrl, resolveActiveFile, isBingFirstImagePending, setWallpaperFromPath, isWaveActive, resolveWallpaperMode, resolveAnimatedStyleId, resolveBingStatus, type WallpaperMode } from '@/utils/themeBackground'
import { useDockOverflow } from '@/composables/useDockOverflow'
import { closeAllBlockCopyMenus } from '@/composables/useCodeBlockHeader'
import { useI18n } from 'vue-i18n'
import { useSettingsConfig, applyEffectiveUIScale, getZoomedViewport, toFixedCSS, startSystemThemeWatcher, applyStoredTheme } from '@/composables/useSettingsConfig'
import { maybePromptStartupUIScale } from '@/composables/useStartupUIScalePrompt'
import { readAppliedUIScale, UI_SCALE_EVENT } from '@/utils/uiScale'
import { useAnimatedWallpaperParams } from '@/composables/useAnimatedWallpaperParams'
import { applyFontConfig, ensureSelectedBundledFontsLoaded } from '@/utils/fontConfig'
import { MessageSquare, FolderOpen, MoreHorizontal, Paperclip, FileText, X, Pencil, Star, Clock, PanelLeftOpen } from 'lucide-vue-next'
import AppHeader from './components/common/AppHeader.vue'
import TabPanel from './components/common/TabPanel.vue'
import DockPanelHost from './components/dock/DockPanelHost.vue'
import PanelTitleBar from './components/common/PanelTitleBar.vue'
import PanelTabBar from './components/common/PanelTabBar.vue'
import EmptyState from './components/common/EmptyState.vue'
import FileOverlay from './components/file/FileOverlay.vue'
import InertPathPicker from './components/file/InertPathPicker.vue'
import Lightbox from './components/media/Lightbox.vue'
import BlockLandscape from './components/common/BlockLandscape.vue'
import ChatPanelContent from './components/chat/ChatPanelContent.vue'
import ChatReadOnlyBanner from './components/chat/ChatReadOnlyBanner.vue'
import FileManagerContent from './components/file/FileManagerContent.vue'
import FavoriteRow from './components/file/FavoriteRow.vue'
import { useFavorites } from './composables/useFavorites'
import FileIcon from './components/common/FileIcon.vue'
import { baseName, dirName } from '@/utils/path.ts'
import AnimatedWallpaper from './components/AnimatedWallpaper.vue'
import ProjectDialog from './components/ProjectDialog.vue'
import LoginView from './components/LoginView.vue'
import WelcomeOverlay from './components/WelcomeOverlay.vue'
import UpgradePromptOverlay from './components/UpgradePromptOverlay.vue'
import UpgradeDialog from './components/settings/UpgradeDialog.vue'
import FileDetailsDrawer from './components/file/FileDetailsDrawer.vue'
import ShareLinkDialog from './components/file/ShareLinkDialog.vue'
import ToastNotification from './components/common/ToastNotification.vue'
import VoiceOverlay from './components/voice/VoiceOverlay.vue'
import DownloadProgressBar from './components/common/DownloadProgressBar.vue'
import { useDownloadProgress } from '@/composables/useDownloadProgress'
import CompletionPopover from './components/common/CompletionPopover.vue'
import CommitDetailPopover from './components/git/CommitDetailPopover.vue'
import DialogOverlay from './components/common/DialogOverlay.vue'
import OverlayScopeProvider from './components/common/OverlayScopeProvider.vue'
import UploadConflictDialog from './components/common/UploadConflictDialog.vue'
import SessionDrawer from './components/session/SessionDrawer.vue'
import SessionSidebar from './components/session/SessionSidebar.vue'
import SessionSearchDrawer from './components/session/SessionSearchDrawer.vue'
import AcpSessionDrawer from './components/chat/AcpSessionDrawer.vue'
import QuoteQuestionBar from './components/common/QuoteQuestionBar.vue'
import AgentIcon from './components/common/AgentIcon.vue'
import GroupAvatarStack from './components/chat/GroupAvatarStack.vue'
import { useQuoteQuestion } from './composables/useQuoteQuestion.ts'
import { useChatBridge, setChatRevealHandler } from './composables/useChatBridge.ts'
import { setOpenSessionHandler, usePendingTarget, usePickerIntent, confirmTarget, cancelTarget } from './composables/useConversationTarget.ts'
import SessionPickerDialog from './components/common/SessionPickerDialog.vue'
import TranslateSheet from './components/common/TranslateSheet.vue'
import { useTaskTab, registerSwitchTab, registerTaskJumpOrigin, onTaskEvent } from '@/composables/useTaskTab.ts'
import { appDataScope, bumpDataRevision, useDataRefresh } from '@/composables/useDataRevision'
import { setPendingMessageNavigation } from '@/composables/useMessageNavigation.ts'
import { useTabDrawer, onTabSwitch, resetTabDrawerState } from '@/composables/useTabDrawer.ts'
import { resetAgents, useAgents } from '@/composables/useAgents'
import { useGroupMembers } from '@/composables/useGroupMembers'
import { setGroupCruise, setGroupParallelDefault } from '@/composables/useGroupChat'
import { resetUsageStats } from '@/composables/useUsageStats'
import { resetGitStats } from '@/composables/useGitCodeStats'
import { useSessionIdentity, registerSessionDrawerRef, registerOpenSessionTabOverride, registerGroupRosterRefresh, resetIdentity, applyCruiseAutoApproveDefault } from './composables/useSessionIdentity.ts'
import { useSessionSidebar } from './composables/useSessionSidebar.ts'
import type { SessionSearchResult } from './composables/useSessionSearch'
import { loadSessionsOnce, resetChatSessionState, switching } from './composables/useChatSession.ts'
import { resetAllCrudLists } from '@/composables/useCrudList'
import { resetTaskTabState } from './composables/useTaskTab.ts'
import { clearPlanState } from './composables/usePlanProgress.ts'
import { clearTeamState } from './composables/useTeamState.ts'
import { useToast } from './composables/useToast.ts'
// Only `state` is read from it, but the check has to be synchronous and inline
// in hotSwitchProject (see the meeting guard there). The composable is already
// in the initial bundle: dockPluginRuntime eagerly globs every plugin manifest,
// and plugins/live/plugin.ts imports it.
import { useLiveShare } from '@/composables/useLiveShare'
import { buildRenameGenerateOptions } from '@/utils/sessionRename'
import { useDialog } from './composables/useDialog.ts'
import { gt } from './composables/useLocale'
import { useAppMode } from './composables/useAppMode.ts'
import { onAppResume } from './composables/useAppForeground.ts'
import { requestNotificationPermission } from './composables/useNotification'
import { useTerminalKeyboard } from './composables/useTerminalKeyboard.ts'
import { useChatKeyboard } from './composables/useChatKeyboard.ts'
import { useSoftKeyboard } from './composables/useSoftKeyboard.ts'
import { useVisualViewportInset } from './composables/useVisualViewportInset.ts'
import { usePortForward, installLanScanListener } from './composables/usePortForward.ts'
import { useMeetingHistory } from './composables/useMeetingHistory.ts'
import { useTerminalStatus } from './composables/useTerminalStatus.ts'
import { useFileWatch } from './composables/useFileWatch.ts'
import { archiveWatchDir, isArchiveVirtualPath } from '@/utils/archivePreview'
import { useFileNavStack } from './composables/useFileNavStack'
import { useMeetingFileVisibility } from './composables/useMeetingFileVisibility'
import { useFileEditor } from './composables/useFileEditor'
import { useTocDockPreference } from './composables/useTocDockPreference'
import { removeRecentFile, useRecentFiles } from './composables/useRecentFiles'
import { initLocalLinkGuard } from './composables/useLocalLinkGuard'
import { installDragClickGuard } from './utils/dragClickGuard'
import { installInertPathClick } from './utils/inertPathClick'
import { installBranchChipClick, openBranchInHistory } from './utils/branchChipClick'
import { warmBranchCache } from './composables/useBranchAnnotation.ts'
import { useLocalhostUrlClickHandler } from './composables/useLocalhostAnnotation'
import { installExternalLinkClick } from './utils/externalLinkClick'
import { closeInertPathPicker } from './composables/useInertPathPicker'
import { closeCommitDetailPopover } from './composables/useCommitDetailPopover'
import { openFilePath } from './composables/useFilePathAnnotation'
import { parseLineRanges, flattenLineNumbers } from './utils/lineRanges.ts'
import { refreshCurrentFile } from './composables/useFileRefresh.ts'
import { flashElement } from './utils/domFlash'
import { useGlobalEvents, plainPreview, type ServerEvent, type ForgeEventIdentity } from './composables/useGlobalEvents'
import { applyCardUpdate } from '@/utils/cardLiveState'
import { dropPendingCard } from '@/composables/useCardPending'
import { installAndroidBrowserChannel } from './composables/useBrowserPanel'
import { eventKindLabel, unreadReasonLabel } from './utils/forgeEventLabels'

/** Payload carried by a server event (see useGlobalEvents). */
type ServerEventData = ServerEvent['data']
import { useCompletionPopover } from './composables/useCompletionPopover'
import ConnectionOverlay from './components/common/ConnectionOverlay.vue'
import { useUpgrade } from './composables/useUpgrade'
import { useEdgeSwipeBack } from './composables/useEdgeSwipeBack'
import { handleBackNavigation, canNavigateBack, requestExitConfirm, canNavigateBackOverlay, handleBackNavigationOverlay, registerBackHandler, type BackTier } from './composables/useBackHandler'
import { getLastOverlayScopeTarget, installOverlayScopeTracker } from './composables/overlayScope'
import { useNavigationContext } from './composables/useNavigationContext'
import { setPendingSettingsCategory } from './composables/useSettingsNavigation'
import { requestOpen as requestOpenUsageMeter } from './composables/useUsageMeter'
import { useNavigationCoordinator } from './composables/useNavigationCoordinator'
import { useAndroidBackPress } from './composables/useAndroidBackPress'
import { useF5Reload } from './composables/useF5Reload'
import { useDirectoryReturn } from './composables/useDirectoryReturn'
import { store } from './stores/app.ts'
import { restoreProjectWorkspace as restoreProjectWorkspaceImpl } from './composables/useProjectWorkspace.ts'
import {
  beginPanelSwitch,
  endPanelSwitch,
  isPanelSwitchInFlight,
  loadProjectPanel,
  resolvePanelTab,
  saveProjectPanel,
} from './composables/useProjectPanel.ts'
import { openPendingSessionWhenReady, armPendingOpenSession, clearPendingOpenSession } from './composables/usePendingSessionOpen.ts'
import { markSessionRead } from '@/utils/sessionRead.ts'
import { registerChatPanelVisibility, markVisibleSessionRead } from '@/composables/sessionReadGate.ts'
import { setLayoutProjectRoot } from './utils/panelState'
import { guardStartupWithSplash } from './composables/useStartupGuard.ts'
import { setPendingCommitNavigation } from './composables/useCommitNavigation.ts'
import { getFileType } from './utils/fileType.ts'
import { isAppSearchField, refocusSearchField } from './utils/appSearchField'
import { fileSupportsToc } from './utils/tocSupport.ts'
import { formatBadgeCount } from './utils/format.ts'
import { useChatContext } from './composables/useChatContext.ts'
import { consumeShareTargetResult, stageShareTargetResult, nativeShareTargetResult, nativeShareTargetSavedElsewhere } from './utils/shareTarget.ts'
import { useForgeUnread } from './composables/useForgeUnread.ts'
import { useForgeBinding } from './composables/useForgeBinding.ts'
import { setPendingForgeTarget, clearPendingForgeTarget, forgeTargetFromDetail } from './composables/useForgeNavigation.ts'
import type { ForgeTarget } from './composables/useForgeNavigation.ts'
import { forgeTargetItemKey } from './composables/useForge.ts'
import { useFileUpload } from './composables/useFileUpload.ts'
import { injectChatInput } from './utils/chatInputInjection'
import { readAttachDragData, hasAttachDragData, attachDragTargets } from './utils/attachDrag'
import { readItemDragData, hasItemDragData, hasPendingItemDrag, takePendingItemDrag, clearPendingItemDrag } from './utils/itemDrag'
import { readQuoteDragData, hasQuoteDragData, type QuoteDragPayload } from './utils/quoteDrag'
// Side-effect import: registers the hydrators that fill in a dragged quote's
// content (a meeting token / a mail id carries no text). Must load before any
// drop can happen — importing it here, at the app's root, is what guarantees
// that.
import './utils/quoteHydrators'
import { hydrateDraggedQuote } from './utils/quoteHydrate'
import type { QuoteData } from '@/composables/useChatContext'
import type { FileEntry } from '@/utils/fileAttachmentUtils'
import SplitView from './components/common/SplitView.vue'
import {
  useWideScreenLayout,
  resolveLeftTabOnEnter,
  resolveNarrowTabOnExit,
  setActivePane,
  resolveActivePaneOnEnter,
  switchLeftTab,
  showDockTab,
  setSplitRatio,
  setLeftCollapsed,
  setChatCollapsed,
  toggleChatPane,
  isChatPanelVisible,
  registerWideScreenCallbacks,
  PANE_LEFT,
  PANE_RIGHT,
} from './composables/useWideScreenLayout'
// Single source of truth for dock tabs (render list, switch whitelist, icons,
// titles). See the module doc for why this exists.
import { isDockTabId } from './composables/dockTabs'
import { useDockPlugins } from './composables/useDockPlugins'
import { useDockLifecycle } from './composables/useDockLifecycle'
import { isDockTabBlocked, useDockAvailability } from './composables/useDockAvailability'
import { installPluginDeeplinks } from './composables/usePluginDeeplinks'
import {
  DOCK_TABS,
  dockTabIcon,
  dockTabTitleKey,
  dockTabs,
  isDockPluginAvailable,
  isExternalDockSurface,
  resolveDockBadge,
  runDockOnClick,
  shouldLeaveUnavailableDockTab,
} from './composables/dockPluginRuntime'
import { useBadgePop } from './composables/useBadgePop'
import type {
  DockPanelHost as DockPanelHostContext,
  DockPanelHostExtras as DockPanelHostExtrasContext,
} from './composables/dockPluginTypes'
import DockTabButton from './components/dock/DockTabButton.vue'
import { resolveDockEntry } from './composables/dockEntries'
import HostAppFrame from './components/dock/HostAppFrame.vue'
import {
  ensureHostAppRunning,
  hostAppIdFromTabId,
  hostAppTabId,
  isHostAppHidden,
  loadHostApps,
  resetHostApps,
  useHostApps,
  type HostApp,
} from './composables/useHostApps'
import 'highlight.js/styles/github.css'
import 'highlight.js/styles/github-dark.css'
import './assets/hljs-light-override.css'
import './assets/annotation-buttons.css'
import './assets/code-viewer.css'
import './assets/mono-icon-colors.css'
import './assets/refresh-spin.css'
import './assets/chat-actions.css'
// The shared tooltip chip (`v-tip`, directives/tip.ts). Global because the chip
// is teleported to <body>: a scoped rule would never match it.
import './assets/tooltip.css'
// Dock button/badge primitives are global (shared between this file and the
// DockTabButton component) — see the file header for why scoped rules cannot.
import './assets/dock.css'
import {
  putProjectSnapshot,
  getProjectSnapshot,
  invalidateProjectSnapshot,
  clearProjectSnapshots,
  patchProjectSnapshot,
  armChatHydration,
  armSessionListHydration,
  type ProjectSnapshot,
} from './composables/useProjectSwitchCache'

const isAuthenticated = ref<boolean | null>(null)
const { t } = useI18n()
const TAG = 'ClawBench'

// Label painted vertically on the collapsed-chat rail (see `.chat-rail-label`).
// CJK characters are stacked one per line with flex, NOT with
// `writing-mode: vertical-rl`: some Chromium builds collapse CJK vertical text
// to a few px tall and overlap the glyphs (missing vertical font metrics).
// Latin text lies sideways instead. `t()` tracks the active locale, so the
// label updates when the language is switched.
const chatRailLabel = computed(() => t('nav.chatLabel'))
const chatRailLabelChars = computed(() => Array.from(chatRailLabel.value.trim()))
const chatRailLabelIsCjk = computed(() => /[\u3400-\u9fff]/.test(chatRailLabel.value))

// Arm the global 401→/login redirect only once the user is authenticated.
// The mount-time /api/me check (isAuthenticated still null) and the login
// page itself never trigger it.
watch(isAuthenticated, (v) => {
  setAuthRedirectEnabled(v === true)
  if (v === false) clearProjectSnapshots()
}, { immediate: true })

// SPA hot project switch: key forces Vue to destroy/rebuild the app-container subtree
const projectKey = ref('initial')
const switchingProject = ref(false)
const navigationByProject = new Map()
// Incremented on every completed project switch; background callbacks compare
// against it so a slow response from an older switch is dropped instead of
// painting into the newer project.
let switchGeneration = 0

/** Capture the lightweight UI state of the project being left. */
function buildProjectSnapshot(path: string) {
  const st = store.state
  const snap: ProjectSnapshot = {
    version: 1,
    savedAt: Date.now(),
    projectPath: path,
    projectName: st.projectName,
    rootPaths: [...(st.rootPaths || [])],
    homeDir: st.homeDir,
    limits: {
      uploadMaxSizeMB: st.uploadMaxSizeMB,
      uploadMaxFiles: st.uploadMaxFiles,
      chatInitialMessages: st.chatInitialMessages,
      chatPageSize: st.chatPageSize,
      sessionMaxCount: st.sessionMaxCount,
      recentProjectsMaxCount: st.recentProjectsMaxCount,
      groupMaxMembers: st.groupMaxMembers,
    },
    sessionCount: st.sessionCount,
    chatUnreadCount: st.chatUnreadCount,
    taskUnreadCount: st.taskUnreadCount,
    todoOpenCount: st.todoOpenCount,
    taskRunning: st.taskRunning,
    terminalSessionCount: st.terminalSessionCount,
    portForwardEnabledCount: st.portForwardEnabledCount,
    gitBranch: st.gitBranch,
    gitHead: st.gitHead,
    gitDirty: st.gitDirty,
    gitWorkingTreeChangeCount: st.gitWorkingTreeChangeCount,
    tasks: st.tasks,
    hostApps: hostApps.value,
  }
  const sid = sessionIdentity.currentSessionId.value
  if (sid) {
    snap.currentSession = {
      id: sid,
      title: sessionIdentity.currentSessionTitle.value,
      backend: sessionIdentity.currentBackend.value,
      sessionType: sessionIdentity.currentSessionType.value,
      archived: sessionIdentity.currentSessionArchived.value,
      task: sessionIdentity.currentSessionTask.value,
      agentId: sessionIdentity.currentAgentId.value,
      modelId: sessionIdentity.currentModelId.value,
      modelName: sessionIdentity.currentModelName.value,
      autoApprove: sessionIdentity.autoApprove.value,
      cruise: sessionIdentity.cruise.value,
    }
  }
  const chat = chatPanelContentRef.value?.getChatSnapshot?.()
  if (chat?.sessionId) snap.chat = chat
  const list = sessionSidebarRef.value?.getSessionListSnapshot?.()
  if (list) snap.sessionList = list
  return snap
}

async function hotSwitchProject(newProjectPath: string, pendingSessionId?: string | null, pendingTaskNav?: { taskId: string; executionId?: string } | null, pendingArchived?: boolean) {
  // A live meeting cannot survive a project switch, so the switch is refused
  // until it ends. Every audio segment the recorder uploads and the transcript
  // socket are answered for the CURRENT project only — the server resolves
  // "which project is this?" from the project cookie on each request (see
  // internal/plugin/live/live_notes.go: liveNotesProject). Once the cookie
  // points elsewhere every remaining upload answers 404, the recorder retries it
  // three times and then counts it as lost: a permanent hole in the transcript
  // AND in the recording, with nothing on screen saying so. Refusing here — the
  // single funnel every caller goes through — is the only outcome that costs
  // nothing; ending the meeting is still one click away.
  //
  // Deliberately synchronous: the session id below must be captured before the
  // first await of this function.
  if (useLiveShare().state.value !== 'idle') {
    toast.show(t('appHeader.switchProjectBlockedByMeeting'), { icon: 'warning', type: 'error', duration: 4000 })
    return
  }
  // Capture the session being left BEFORE any await. Two awaits below
  // (confirmLeave, setProject) can each let the current subtree's in-flight
  // loadHistory resolve a session id — and setProject flips the project cookie
  // first — so reading it later could snapshot the old project's staged quote
  // under the NEW project's session and re-introduce the very leak this fixes.
  const leavingSessionId = sessionIdentity.currentSessionId.value
  // Guard unsaved file edits BEFORE anything is armed. The switch destroys the
  // editor subtree (Phase 4), so without this an in-progress edit would be lost
  // silently. Runs the save/discard/cancel flow and aborts the switch when the
  // user cancels or a save fails. Placed first so a cancel leaks no panel state.
  if (!(await fileEditor.confirmLeave())) return
  const previousProjectPath = store.state.projectRoot
  if (previousProjectPath) {
    navigationByProject.set(previousProjectPath, navigation.snapshot())
    // Capture BEFORE setProject() clears the store. The snapshot is what lets
    // switching back paint the previous screen immediately.
    putProjectSnapshot(previousProjectPath, buildProjectSnapshot(previousProjectPath))
  }
  const snapshot = getProjectSnapshot(newProjectPath)
  // Suppress panel persistence for the whole switch. setProject() below resets
  // the store, which nulls `currentFile` and fires the "file closed → fall back
  // to the file manager" watcher; without this guard that watcher would rewrite
  // the left tab, and the panel-save watcher would write the OLD project's tab
  // into the NEW project's key. Opened before setProject() so no reset-triggered
  // write can slip through.
  beginPanelSwitch()
  // Release the suppression exactly once, on whichever comes first:
  //   - the hand-off before Phase 7 (normal path), so the pending navigation's
  //     landing panel is recorded as this project's panel; or
  //   - the `finally` below (early return, thrown error, rejected await).
  // The finally is what makes this leak-proof. Callers invoke hotSwitchProject
  // fire-and-forget with a swallowing `.catch()`, so an exception raised anywhere
  // between here and the hand-off would otherwise strand the flag at >= 1 and
  // silently disable panel persistence for the rest of the session — no log, no
  // error, and exactly the failure mode this feature exists to fix.
  let panelSwitchReleased = false
  const releasePanelSwitch = () => {
    if (panelSwitchReleased) return
    panelSwitchReleased = true
    endPanelSwitch()
  }
  try {
  // ── Phase 1: Fade out ──
  // A cache hit paints the previous screen immediately, so the fixed fade wait
  // only exists for uncached projects where the new tree would otherwise flash
  // empty.
  switchingProject.value = true
  await nextTick()
  if (!snapshot) await new Promise(r => setTimeout(r, 150))

  // ── Phase 2: POST to backend — now returns full init data (roots, homeDir, config) ──
  // Note: do NOT clearOpenFile() here. It runs before setProject(), so it would
  // delete the OLD project's persisted open-file record, breaking restore when
  // the user switches back to it. Per-project restore relies on that record.
  let resolvedProjectPath
  try {
    resolvedProjectPath = await store.setProject(newProjectPath)
  } catch (err) {
    // Project doesn't exist — revert fade-out and show error.
    // The panel-switch flag is released by the outer `finally`.
    switchingProject.value = false
    const msgKey = (err as Error & { msgKey?: string })?.msgKey
    if (msgKey === 'NotADirectory') {
      invalidateProjectSnapshot(newProjectPath)
      toast.show(t('appHeader.projectPathNotFound'), { icon: 'warning', type: 'error', duration: 3000 })
      fetch('/api/recent-projects', {
        method: 'DELETE',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: newProjectPath })
      }).catch(() => {})
    } else if (msgKey === 'AccessDenied') {
      // The project path exists in the session DB but is no longer under the
      // configured root paths — e.g. a cross-project session row pointing at a
      // project the admin has since removed from the roots.
      invalidateProjectSnapshot(newProjectPath)
      toast.show(t('appHeader.projectPathNotAllowed'), { icon: 'warning', type: 'error', duration: 3000 })
    } else {
      toast.show(t('appHeader.switchProjectFailed', { error: (err as Error).message }), { icon: 'warning', type: 'error', duration: 3000 })
    }
    return
  }

  // ── Phase 3: Reset module-level singletons ──
  // Save the current session's reading position BEFORE resetIdentity() clears
  // currentSessionId. Once cleared, ChatMessageList's session watcher won't see
  // an oldSid and onBeforeUnmount sees an empty id — neither can save.
  chatPanelContentRef.value?.savePositionNow()
  // Publish the cross-project target BEFORE the reset. The subtree is rebuilt
  // in Phase 4 and the remounted chat panel's first loadHistory runs with an
  // empty identity; without this it recovers "this project's most recent
  // session" and renders THAT conversation for a frame before Phase 7 opens
  // the one the user clicked (the cross-project flicker). Armed here so no
  // reset or watcher can slip in between.
  armPendingOpenSession(pendingSessionId)
  resetIdentity()
  resetAgents()
  resetChatSessionState()
  resetUsageStats()
  resetGitStats()
  clearPlanState()
  clearTeamState()
  resetTaskTabState()
  resetTabDrawerState()
  resetAllCrudLists()
  // The app list is project-scoped on the server (a bad app holds the project's
  // id). Keeping it across a switch leaves the previous project's entries in the
  // dock until the new fetch lands — and if that fetch fails, forever.
  resetHostApps()
  completionPopover.reset()
  // Drop the live staged input now that it is snapshotted (see above).
  leaveInputDraft(leavingSessionId)
  // ── Phase 3b: restore the cached snapshot (if any) ──
  const generation = ++switchGeneration
  const canRestoreSession = !!snapshot && (!pendingSessionId || snapshot.currentSession?.id === pendingSessionId)
  if (snapshot) {
    const st = store.state
    if (typeof snapshot.sessionCount === 'number') st.sessionCount = snapshot.sessionCount
    if (typeof snapshot.chatUnreadCount === 'number') st.chatUnreadCount = snapshot.chatUnreadCount
    if (typeof snapshot.taskUnreadCount === 'number') st.taskUnreadCount = snapshot.taskUnreadCount
    if (typeof snapshot.todoOpenCount === 'number') st.todoOpenCount = snapshot.todoOpenCount
    if (typeof snapshot.taskRunning === 'boolean') st.taskRunning = snapshot.taskRunning
    if (typeof snapshot.terminalSessionCount === 'number') st.terminalSessionCount = snapshot.terminalSessionCount
    if (typeof snapshot.portForwardEnabledCount === 'number') st.portForwardEnabledCount = snapshot.portForwardEnabledCount
    if (typeof snapshot.gitBranch === 'string') st.gitBranch = snapshot.gitBranch
    if (typeof snapshot.gitHead === 'string') st.gitHead = snapshot.gitHead
    if (typeof snapshot.gitDirty === 'boolean') st.gitDirty = snapshot.gitDirty
    if (typeof snapshot.gitWorkingTreeChangeCount === 'number') st.gitWorkingTreeChangeCount = snapshot.gitWorkingTreeChangeCount
    if (Array.isArray(snapshot.tasks)) st.tasks = snapshot.tasks as typeof st.tasks
    if (canRestoreSession && snapshot.currentSession) {
      const cs = snapshot.currentSession
      sessionIdentity.currentSessionId.value = cs.id
      sessionIdentity.currentSessionTitle.value = cs.title
      sessionIdentity.currentBackend.value = cs.backend
      sessionIdentity.currentSessionType.value = cs.sessionType
      sessionIdentity.currentSessionArchived.value = cs.archived
      sessionIdentity.currentSessionTask.value = cs.task as typeof sessionIdentity.currentSessionTask.value
      sessionIdentity.currentAgentId.value = cs.agentId
      sessionIdentity.currentModelId.value = cs.modelId
      sessionIdentity.currentModelName.value = cs.modelName
      sessionIdentity.autoApprove.value = cs.autoApprove
      sessionIdentity.cruise.value = cs.cruise
    }
    if (canRestoreSession && snapshot.chat) armChatHydration(snapshot.chat)
    if (snapshot.sessionList) armSessionListHydration(resolvedProjectPath, snapshot.sessionList)
  }
  // Navigation context is a module-level singleton, so it survives the
  // keyed project subtree replacement. Never carry a return target from the
  // previous project into the newly selected project.
  navigation.restore(navigationByProject.get(resolvedProjectPath) ?? navigationByProject.get(newProjectPath))
  navCoordinator!.invalidateDirectoryRequests()
  directoryReturn.clear()
  fileNav.closeOverlay()
  // A browse preview session belongs to the previous project's file manager.
  browseFileSession.value = false
  activeTab.value = 'chat'

  // ── Phase 4: Change key → Vue destroys old component tree & builds new one ──
  // Land the left column on the DESTINATION's remembered panel before the new
  // subtree renders. `leftTab` is module-level and survives the key change, so
  // without this the new tree first mounts the PREVIOUS project's panel (the
  // remembered one is only applied in Phase 6, after the background loads) —
  // and a terminal panel mounted that way is not harmless: it restores its tabs
  // and connects them, i.e. it starts shells in the project being switched TO.
  // `currentFile` is not restored yet, so a remembered 'view' resolves to
  // 'browse' here; applyProjectPanel re-reads the record afterwards and lands
  // the real tab (this pre-set is not persisted — the save watcher is still
  // suppressed by beginPanelSwitch()).
  if (isWideScreen.value) {
    const remembered = resolvePanelTab(
      loadProjectPanel(resolvedProjectPath),
      true,
      false,
      dockAvailability.value,
    )
    // Same fallback as applyProjectPanel: a panel the user hid from the dock
    // must not be restored, or the new tree would mount something with no entry
    // pointing at it (and a terminal there would connect its tabs). 'chat' is
    // not a left-column tab: resolvePanelTab never returns it on a wide screen,
    // but its return type is the wider TabId, so the check also narrows it.
    const nextLeft = remembered === 'chat' || isDockTabHiddenById(remembered) ? 'browse' : remembered
    leftTab.value = nextLeft
    activeTab.value = nextLeft
  }
  projectKey.value = newProjectPath

  // ── Phase 5: Fade in EARLY — UI is visible while data loads in background ──
  //  store.setProject() already filled projectRoot, rootPaths, homeDir, config from the
  //  expanded POST response, so no need for loadProject(). ChatPanel's
  //  watch({ immediate: true }) will call loadHistory which recovers session identity
  //  AND messages in one request. However, initSessionFromAPI() is still required
  //  because loadSessionsOnce() depends on currentSessionId being set — without it,
  //  chatUnreadCount would be computed incorrectly (no session excluded from count).
  switchingProject.value = false

  // ── Phase 6: Background data loading — all independent, fully parallel, non-blocking ──
  // The app list is project-scoped and was cleared in Phase 3: fetch the NEW
  // project's list here, not only at startup, or the dock stays empty after a
  // switch. Not awaited here — a slow/failing fetch must not delay the landing —
  // but `appList` is awaited right before the remembered panel is applied, which
  // needs it to recognize a remembered runtime app.
  const appList = loadHostApps()
  // Pass the cross-project target so identity resolves to the session the user
  // actually clicked. Without it, initSessionFromAPI() resolves the project's
  // remembered/most-recent session and Phase 7 then switches away from it —
  // two different conversations in one jump (the cross-project flicker).
  //
  // Snapshot hit with a matching session: identity and first screen are already
  // on screen, so do not block the landing on this request; agents refresh in
  // the background. Any other case keeps the blocking resolution.
  if (snapshot && canRestoreSession && !pendingSessionId) {
    void useAgents().loadAgents().catch(() => {})
  } else {
    await sessionIdentity.initSessionFromAPI(pendingSessionId)
  }
  // Restore the new project's session draft now that identity is resolved.
  // The project switch bypasses the session manager (which does this on a
  // session switch), so the restore has to happen here; without it the
  // snapshot taken on departure would never come back when the user returns.
  // onlyIfLiveEmpty: the new subtree is already interactive (Phase 5 faded in
  // before this await), so anything the user staged during the network round-
  // trip must not be silently discarded.
  restoreAttachments(sessionIdentity.currentSessionId.value, { onlyIfLiveEmpty: true })
  Promise.allSettled([
    loadSessionsOnce(),
    store.loadGitBranch(),
    loadTasks(),
    loadConfig(),
    loadSSHInfo(),
    loadTerminalStatus(),
  ]).then(() => {
    if (generation !== switchGeneration || store.state.projectRoot !== resolvedProjectPath) return
    patchProjectSnapshot(resolvedProjectPath, {
      sessionCount: store.state.sessionCount,
      chatUnreadCount: store.state.chatUnreadCount,
      taskUnreadCount: store.state.taskUnreadCount,
      todoOpenCount: store.state.todoOpenCount,
      taskRunning: store.state.taskRunning,
      terminalSessionCount: store.state.terminalSessionCount,
      portForwardEnabledCount: store.state.portForwardEnabledCount,
      gitBranch: store.state.gitBranch,
      gitHead: store.state.gitHead,
      gitDirty: store.state.gitDirty,
      gitWorkingTreeChangeCount: store.state.gitWorkingTreeChangeCount,
      tasks: store.state.tasks,
    })
  })
  // Workspace restore is awaited so `currentFile` is populated BEFORE the
  // remembered panel is applied — a remembered 'view' panel is only meaningful
  // once the file it should display actually exists in state.
  await restoreProjectWorkspace()
  if (isAppMode.value) syncToNative().catch(() => {})

  // Apply this project's remembered panel. Ordering matters three times over:
  //   - after restore, so `currentFile` is already set (see above);
  //   - after the app list, so a remembered runtime app (`app:<id>`) is still
  //     recognizable — it was cleared in Phase 3, and an unknown app id would
  //     fall back to 'browse' AND be written back as 'browse';
  //   - before releasePanelSwitch(), so the read sees THIS project's record and
  //     not anything the switching watchers might have written.
  // The write-back is explicit because the save watcher is still suppressed: it
  // also normalizes the record (e.g. a remembered 'view' with no surviving file
  // is stored back as 'browse', so the fallback does not have to be recomputed).
  //
  // Re-entrancy guard: a second switch can start and finish while this one is
  // awaiting (the callers are not serialized), leaving the store on a different
  // project. Applying this older switch's panel would drag the user to the wrong
  // project's tab, and writing `currentPanelTab` would record the NEWER project's
  // panel under this one's key. The latest completed switch owns the landing
  // state, so this one stands down.
  if (generation === switchGeneration && store.state.projectRoot === resolvedProjectPath) {
    await appList
    // 等清单期间可能又完成了一次切换（见上面的重入守卫），重判一次再落地。
    if (generation === switchGeneration && store.state.projectRoot === resolvedProjectPath) applyProjectPanel(resolvedProjectPath)
  }
  // Re-enable panel persistence before Phase 7: a pending navigation switches to
  // tasks or opens a session, and THAT landing panel is what the user should come
  // back to the next time this project is opened.
  releasePanelSwitch()

  // The user has landed on this project's session: its conversation is what the
  // remounted panel loaded, and it is on screen. Nothing "clicked" it, so no
  // switchSession ran and — since loading history no longer marks read
  // (360241f44) — its unread badge would stay lit until the user switched away
  // and back. Skipped for the two pending navigations: a task jump never shows
  // the chat, and a session jump marks read itself in Phase 7 WITH project_path.
  if (!pendingTaskNav && !pendingSessionId) {
    void markVisibleSessionRead(sessionIdentity.currentSessionId.value, {
      onMarked: () => { loadSessionsOnce() },
    }).catch(() => {})
  }

  // ── Phase 7: Handle cross-project pending navigation ──
  if (pendingTaskNav) {
    // Task navigation: ensure tasks loaded, then open the task settings + exec detail
    try {
      await loadTasks()
    } catch {
      // Proceed anyway — the task list may already be populated
    }
    await jumpToTaskExecution(Number(pendingTaskNav.taskId), pendingTaskNav.executionId)
  } else if (pendingSessionId) {
    // Open the session the cross-project tab targeted. Pass the (now-current)
    // project path so the mark-as-read call can prove ownership — without it
    // the backend falls back to the cookie project and 403s, leaving the
    // cross-project session's unread badge stuck, which is the whole point of
    // opening it from that tab.
    openPendingSessionWhenReady({
      currentSessionId: sessionIdentity.currentSessionId,
      sessionId: pendingSessionId,
      projectPath: resolvedProjectPath,
      // An archived target (search hit from another project) opens in the
      // read-only shell: the switch must carry includeArchived, or the history
      // fetch answers 404 (archived rows are hidden without it) and the jump
      // lands on a different session.
      includeArchived: !!pendingArchived,
      switchTab,
      switchSession: sessionIdentity.switchSession,
      // Already on the target (Phase 6 resolved identity to the armed session
      // and its history is on screen): switchSession would clear and refetch
      // that very conversation — a visible flash for no new data. Reproduce
      // only the side effects that matter: mark read (with project_path so the
      // backend can prove ownership) and refresh the list so the badge clears
      // in the same order switchSession uses.
      markReadAndRefresh: () =>
        markSessionRead(pendingSessionId, resolvedProjectPath).then(() => {
          loadSessionsOnce()
        }),
      // Only open while the user is still on the project this session belongs
      // to. Without this, a fallback watcher (armed when identity was not yet
      // resolved) would survive an unrelated later project switch and open this
      // stale session there.
      isStillRelevant: () => store.state.projectRoot === resolvedProjectPath,
    })
  }
  } finally {
    // Backstop for every other exit: the setProject() failure return above, a
    // thrown error, or a rejected await. Idempotent, so the normal path's
    // earlier release is not double-counted.
    releasePanelSwitch()
    // The armed target is single-use. Phase 7 consumes it on the happy path
    // (the remounted panel's first loadHistory takes it), but an early return
    // or a rejected await leaves it armed — where it would hijack the NEXT
    // project's first load. Only a switch that ARMED something may clear: a
    // plain project switch (no pending session) finishing late must not wipe
    // the target an overlapping, newer switch just armed.
    if (pendingSessionId) clearPendingOpenSession(pendingSessionId)
  }
}

const activeTab = ref('chat')

// ── Wide-screen layout state ──
const { isWideScreen, leftTab, splitRatio, activePane, leftCollapsed, chatCollapsed } = useWideScreenLayout()

// ── Dock plugin orchestration (visibility / order / profile) ──
// The settings manager is the only writer; App.vue reads the derived lists.
const {
  hidden: hiddenDockTabs,
  // The STORED order, not the merged one: runtime apps are part of it, and
  // `dockTabs` below merges it against both the plugin defaults and the app
  // list. Reading the plugin-only merged order here would drop app ids and put
  // every app back at the end.
  storedOrder: dockTabStoredOrder,
  isHidden: isDockTabHiddenById,
} = useDockPlugins()

// Owns the background resources plugins declare in their dock.ts (currently
// only mail's unread poller). Starts/stops them with visibility and availability.
const dockLifecycle = useDockLifecycle()

const chatActive = computed(() => (isWideScreen.value ? 'chat' : activeTab.value))
const leftPanelActive = computed(() => (isWideScreen.value ? leftTab.value : activeTab.value))

/**
 * 左栏顶部那条页签栏（`PanelTitleBar`）要显示的内容：当前页签的图标与名称。
 *
 * 插件页签与左栏按钮同源 —— 图标先看有没有运行期覆盖态，标题先看运行期标题
 * 再看清单里的 titleKey；运行期应用用它清单里的应用名与图片图标，和左栏按钮
 * 以及它自己的面板头一致。所以同一个页签在三个地方不会显示成三个名字。
 */
const panelTitleBar = computed<{ title: string; icon?: Component; image?: string }>(() => {
  const tab = leftTab.value
  const entry = resolveDockEntry(tab)
  if (entry) {
    return {
      title: entry.title ?? (entry.titleKey ? t(entry.titleKey) : ''),
      image: entry.image,
      // 没配图片图标时用条目自己的 lucide 图标（应用是 Boxes）—— 和它自己面板头
      // 里的兜底是同一个字形，否则宽屏下标题栏是空的。
      icon: entry.image ? undefined : (entry.icon ?? FolderOpen),
    }
  }
  return { title: dockTabTitle(tab), icon: FolderOpen }
})
const panelIsActive = (tabId: string) =>
  isWideScreen.value ? leftTab.value === tabId : activeTab.value === tabId

// The panel the user is currently on, in the layout's own terms: the left column
// tab on a wide screen, the single active tab on a narrow one. This is what
// gets remembered per project (see useProjectPanel.ts).
const currentPanelTab = computed(() => (isWideScreen.value ? leftTab.value : activeTab.value))

// ── 运行期应用（internal/apphost 托管）──
// 它们是数据：用户在数据目录里放一个清单就多一个。与编译期页签共用左栏、共用
// 排序和开关（功能编排里一行一个），但不属于插件注册表——来源不同，所以预设
// 不碰它们（见 useDockPlugins 的 withAppsKept）。
const { apps: hostApps, broken: brokenHostApps } = useHostApps()

/**
 * 左栏要画的应用条目：好的 + 坏的。
 *
 * 坏的也要出现——用户装了一个应用、它坏了，如果它从栏里静静消失，他只会以为
 * "没装上"，而真正该看到的是"装上了但坏了"。点进去会显示原因。
 */
const hostAppEntries = computed<HostApp[]>(() =>
  [...hostApps.value, ...brokenHostApps.value].filter((a) => !a.hidden),
)

/**
 * 真正要出现在左栏的应用：再按"用户把它收起来了"过滤一次。
 *
 * 收起来只影响入口，不影响应用本身——它仍然装着、能在应用中心里看到和管理。
 * 这个偏好是本机的，不随项目切换重置。
 */
const dockHostAppEntries = computed<HostApp[]>(() =>
  hostAppEntries.value.filter((a) => !isHostAppHidden(a.id)),
)

/**
 * 按左栏条目 id 找回**当前真的挂在左栏上**的应用（已按用户收起过滤）。
 *
 * 只用于导航守卫与项目面板还原：收起的应用不该被程序化跳转重新打开。左栏按钮
 * 与标题栏的外观走 `resolveDockEntry`（不按收起过滤，收起的应用在应用中心里
 * 仍然可见）。
 */
function dockHostAppByTabId(tab: string): HostApp | undefined {
  const appId = hostAppIdFromTabId(tab)
  return appId ? dockHostAppEntries.value.find((a) => a.id === appId) : undefined
}

/**
 * 应用要求把文字/图片放进聊天输入框。
 *
 * 走 `injectChatInput`：那条通道本来就是为"别处往输入框塞内容"准备的。
 * **只放进去、不发送**——发送是用户的动作，附件也只是先挂到待发送区。
 */
function onHostAppInjectChat(payload: { text?: string; files?: string[] } | null): void {
  const text = typeof payload?.text === 'string' ? payload.text : ''
  const files = Array.isArray(payload?.files)
    ? payload.files.filter((f): f is string => typeof f === 'string' && f.length > 0)
    : []
  if (!text && files.length === 0) return
  injectChatInput(text, files)
  // 让用户看得见"内容进了输入框"：聊天面板可能不在前台，先把它亮出来。
  switchTab('chat')
}

/**
 * 应用页面请求「打开某个专家的聊天」。
 *
 * 只允许打开这个应用自己的专家：页面拿到的 agent 引用可能来自 app.self，
 * 也可能被改过，所以按 sourceApp 再校验一次，避免一个应用把用户带到任意
 * 专家上。停用的不打开。
 */
async function onHostAppOpenChat(payload: { appId?: string; agent?: string; text?: string } | null): Promise<void> {
  const appId = typeof payload?.appId === 'string' ? payload.appId : ''
  const ref = typeof payload?.agent === 'string' ? payload.agent : ''
  if (!appId || !ref) return
  const target = allAgents.value.find(a => a.sourceApp === appId && (a.sourceKey === ref || a.id === ref))
  if (!target) {
    toast.show(t('hostApps.openChatAgentMissing'), { icon: 'warning', type: 'error', duration: 3000 })
    return
  }
  if (target.disabled) {
    toast.show(t('hostApps.openChatAgentDisabled'), { icon: 'warning', type: 'error', duration: 3000 })
    return
  }
  if (sessionIdentity.currentAgentId.value !== target.id) {
    await sessionIdentity.createSession(target.id)
  }
  switchTab('chat')
  const text = typeof payload?.text === 'string' ? payload.text : ''
  if (text.trim()) injectChatInput(text, [])
}

/**
 * 应用页面请求「用平台的文件查看器打开这个文件」。
 *
 * 走的是和文件管理器双击同一条流水线（`openFilePath`）：先判断目录 / 文件 /
 * 不存在，再取内容、开查看器。source 传 `app` 让导航层记下"从哪个页签跳来的"，
 * 查看器里的返回按钮因此能回到应用，而不是掉到文件管理器。
 */
/**
 * 应用页面请求打开它自带的某个流程。
 *
 * 归属校验：只认这个应用清单里声明的流程（清单 key 或平台流程 id），避免一个
 * 应用把用户带到任意流程上。打开的是流程页签里的只读画布（可以直接运行）。
 */
function onHostAppOpenWorkflow(payload: { appId?: string; workflow?: string } | null): void {
  const appId = typeof payload?.appId === 'string' ? payload.appId : ''
  const ref = typeof payload?.workflow === 'string' ? payload.workflow : ''
  if (!appId || !ref) return
  const app = hostApps.value.find((a) => a.id === appId)
  const wf = app?.workflows?.find((w) => w.id === ref || w.workflowId === ref)
  if (!wf) {
    toast.show(t('hostApps.openWorkflowMissing'), { icon: 'warning', type: 'error', duration: 3000 })
    return
  }
  showDockTab('workflow')
  requestOpenWorkflow(wf.workflowId)
}

/**
 * 运行详情里点了「查看快照」：切到工作流页签并打开这次运行的只读快照页。
 *
 * 与「应用页面打开流程」同一个入口（showDockTab + 请求队列），页签是懒挂载的，
 * 请求可能先于组件挂载到达。
 *
 * 这是一次跨界面跳转（和聊天里的任务卡、应用卡片同一套）：先把会话记成跳转
 * 来源，返回（快照页的返回箭头 / 内滑 / 安卓返回键）才能回到那条会话，而不是
 * 掉进工作流画布。
 */
function onOpenWorkflowSnapshot(payload: { runId: string; workflowId: string } | null): void {
  if (!payload?.runId) return
  beginExternalJump('chat', surfaceLabel('chat'), { tab: 'chat' })
  showDockTab('workflow')
  requestOpenSnapshot(payload.runId, payload.workflowId || '')
}

function onHostAppOpenFile(payload: { path?: string } | null): void {
  const path = typeof payload?.path === 'string' ? payload.path : ''
  if (!path.trim()) return
  void openFilePath(path, undefined, undefined, 'app')
}

/**
 * 应用从 iframe 里拖出来的东西，落到聊天区。
 *
 * `HostAppFrame` 接住 drop、解析好后派发这个事件（它自己够不到聊天区的落点）。
 * 这里只负责"落进待发送区"，和文件管理器拖过来、对象引用拖过来走同一条路。
 */
function onHostAppDragDrop(ev: Event): void {
  const detail = (ev as CustomEvent<{
    appId: string
    /** 已由 HostAppFrame 用 attachDragTargets 展开（多选逐项、带行范围的保留范围）。 */
    attach?: { path: string; isDir: boolean; startLine?: number; endLine?: number }[] | null
    quote?: QuoteDragPayload | null
    /** 应用里的一个条目：标题 + 正文 + 图片，合成一条附件（已由 HostAppFrame 校验）。 */
    item?: FileEntry | null
  }>).detail
  if (!detail) return
  if (detail.item) {
    if (!addItemAttachment(detail.item)) {
      toast.show(t('chat.attach.alreadyAttached'), { icon: 'attach', type: 'info', duration: 1500 })
    }
  }
  if (detail.attach) {
    // 展开发生在 HostAppFrame（它持有原始 dataTransfer），这里只负责逐项落进待发送区。
    // 不要再调一次 attachDragTargets：那会对已经展开过的数组再展开一遍，
    // 每一项的 path/isDir 都会变成 undefined。
    for (const t of detail.attach) {
      addAttachedFile(t.path, t.isDir, t.startLine, t.endLine)
    }
  }
  if (detail.quote) void stageDraggedQuote(detail.quote as unknown as QuoteData)
}

/**
 * 应用页用指针驱动的一次拖拽（见 HostAppFrame 的说明：沙箱 iframe 里的 HTML5
 * 拖拽投递不到父页面，所以坐标是应用报上来的）。
 *
 * 这里只做落点判定："指针在这个位置时，它是不是落在聊天区上"。哪个元素算聊天区
 * 是界面的知识，应用容器不该知道。
 */
const ITEM_POINTER_DRAG_EVENT = 'clawbench-item-pointer-drag'

/** 该页面坐标是否落在聊天列上。 */
function isOverChatColumn(x: number, y: number): boolean {
  if (typeof document === 'undefined') return false
  const el = document.elementFromPoint(x, y)
  return !!(el && el.closest('.chat-col'))
}

function onHostAppItemPointerDrag(ev: Event): void {
  const detail = (ev as CustomEvent<{
    phase: 'move' | 'end' | 'cancel'
    x?: number
    y?: number
    item?: FileEntry | null
  }>).detail
  if (!detail) return
  const { x, y } = detail
  if (detail.phase === 'move') {
    if (typeof x !== 'number' || typeof y !== 'number') return
    if (isOverChatColumn(x, y)) {
      chatDropKind.value = 'attach'
      chatDropActive.value = true
      markChatDropHover(ITEM_POINTER_GRACE_MS)
    } else if (chatDropActive.value) {
      resetChatDrop()
    }
    return
  }

  // end / cancel：提示一律收掉，然后（仅 end）看落在哪儿。
  resetChatDrop()
  if (detail.phase !== 'end' || !detail.item) return
  if (typeof x !== 'number' || typeof y !== 'number') return
  if (!isOverChatColumn(x, y)) return
  if (addItemAttachment(detail.item)) {
    toast.show(t('chat.attach.addedToChat'), { icon: 'attach', type: 'success', duration: 1500 })
  } else {
    toast.show(t('chat.attach.alreadyAttached'), { icon: 'attach', type: 'info', duration: 1500 })
  }
}

onMounted(() => {
  window.addEventListener('clawbench-host-app-drop', onHostAppDragDrop)
  window.addEventListener(ITEM_POINTER_DRAG_EVENT, onHostAppItemPointerDrag)
})
onUnmounted(() => {
  window.removeEventListener('clawbench-host-app-drop', onHostAppDragDrop)
  window.removeEventListener(ITEM_POINTER_DRAG_EVENT, onHostAppItemPointerDrag)
})

function applyPanelTab(tab: string) {
  // 宽屏下运行期应用（`app:<id>`）不是编译期页签，resolvePanelTab 只认后者，
  // 所以在进入 switchLeftTab 之前就承认它们：应用清单已加载完（调用方保证），
  // 并且这个应用真的还挂在左栏上。
  if (isWideScreen.value && (isDockTabId(tab) || dockHostAppByTabId(tab))) switchLeftTab(tab)
  else switchTab(tab)
}

function applyProjectPanel(root: string) {
  const remembered = loadProjectPanel(root)
  // 记住的是运行期应用时直接还原它：resolvePanelTab 只认编译期页签，对它一律
  // 回落 browse，而下面会把结果写回记录——重开项目就再也回不到该应用。应用已被
  // 删/被收起（dockHostAppByTabId 已按收起过滤）才走回落。
  const resolved = dockHostAppByTabId(remembered ?? '')
    ? (remembered as string)
    : resolvePanelTab(
        remembered,
        isWideScreen.value,
        !!store.state.currentFile,
        dockAvailability.value,
      )
  // A remembered tab with no dock entry must fall back to the layout default,
  // not restore a panel nothing points at: it may have been hidden by the user,
  // switched off on the server, or become unavailable here.
  applyPanelTab(
    isDockTabId(resolved) && !visibleDockTabs.value.includes(resolved)
      ? (isWideScreen.value ? 'browse' : 'chat')
      : resolved,
  )
  saveProjectPanel(root, currentPanelTab.value)
}

// Remember which panel each project was last on, so switching back restores it.
// Suppressed during a project switch — see beginPanelSwitch() in hotSwitchProject.
watch(currentPanelTab, (tab) => {
  if (isPanelSwitchInFlight()) return
  saveProjectPanel(store.state.projectRoot, tab)
})

/**
 * Hand the chat-panel visibility predicate to `sessionReadGate`.
 *
 * The gate owns the ONE rule for inferred mark-as-read (completion, cancel,
 * resume, reconnect, turn boundary, landing) and cannot compute visibility
 * itself: that needs the narrow-layout `activeTab` (a ref owned here) plus the
 * wide-screen collapse state. Registered UNCONDITIONALLY during setup — the
 * gate fails open when nothing is registered, so a conditional registration
 * would silently restore the bug it exists to prevent.
 *
 * Read live on every call (not a snapshot), so a stale closure can never decide
 * visibility for a layout the user has since left.
 */
registerChatPanelVisibility(() =>
  isChatPanelVisible({
    isWideScreen: isWideScreen.value,
    chatCollapsed: chatCollapsed.value,
    activeTab: activeTab.value,
  }),
)

/**
 * Tell the panel-state registry which project is current, so per-project
 * layout keys (and the "布局记忆 = 按项目" seed) resolve against the right root.
 *
 * `immediate` because the layout composables may have initialised before this
 * watcher registered — and because a cold start needs the root set before
 * anything reads a project-scoped entry. The registry bumps its epoch, which
 * makes the layout composables re-read; the watch on `projectRoot` is the only
 * writer, so the two can never disagree about which project is in scope.
 */
watch(() => store.state.projectRoot, (root) => setLayoutProjectRoot(root), { immediate: true })

// Focus-aware keyboard gating: a panel's global shortcuts only fire when the
// user is actually working in that pane (wide-screen) or that tab (narrow).
const chatShortcutActive = computed(() => (isWideScreen.value ? activePane.value === PANE_RIGHT : activeTab.value === 'chat'))
const fileManagerShortcutActive = computed(() => (isWideScreen.value ? activePane.value === PANE_LEFT : activeTab.value === 'browse'))

function onSplitRatioChange(ratio: number) {
  setSplitRatio(ratio)
}

// Divider collapse handles: one per side of the boundary.
//  - 'right' hides the chat pane; focus moves to the left pane so the user keeps
//    working there (chat shortcuts are intentionally inactive while hidden).
//  - 'left' hides the left pane. That is the same action as clicking the active
//    dock tab again, and it goes through the same setter, so the mutual-exclusion
//    guard (never both panes hidden) lives in exactly one place.
// Showing the chat pane again is the rail's job: with the pane `display:none`
// there is no divider left to put a handle on.
function onSplitCollapse(side: 'left' | 'right') {
  if (side === 'right') {
    setChatCollapsed(true)
    setActivePane(PANE_LEFT)
    return
  }
  setLeftCollapsed(true)
  setActivePane(PANE_RIGHT)
}

// Chat visibility toggle, driven by the right-edge rail: show → the split view
// is restored; hide → the chat pane is removed and the left pane takes the full
// width. Hiding routes focus to the left pane so the user keeps working there
// (chat shortcuts are intentionally inactive while hidden).
//
// The single implementation lives in useWideScreenLayout (shared with the
// panel header's maximize button), so the mutual-exclusion guard
// (`setChatCollapsed` re-opens the left pane) cannot diverge between them.

// Clicking into the left pane must also move keyboard focus out of any text
// field (e.g. the chat input on the right). Otherwise the focused INPUT/TEXTAREA
// stays the event target and the file manager's input-focus guard swallows all
// its keyboard shortcuts even though the user has clearly clicked into it.
// Skip blur for CodeMirror .cm-content — blurring it on mobile causes the
// soft keyboard to dismiss then re-appear when CM re-focuses on mousedown.
function onLeftPanePointerDown() {
  setActivePane(PANE_LEFT)
  const el = document.activeElement as HTMLElement | null
  if (el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || (el.isContentEditable && !el.classList.contains('cm-content')))) {
    el.blur()
  }
}

// Dock active indicator — water-drop sliding highlight
// Dynamic button count: chat, browse, view, history, [inline overflow...], [overflow btn]
//
// DESIGN px, not screen px: the dock's button size and gap are written
// `calc(34 * var(--dp))` / `var(--space-6)` in the stylesheet, so the step the
// indicator travels per button has to be scaled by the same factor. Emitting
// the raw `46px` would drift the highlight one unscaled step per button and the
// error would grow with the index (at 150% the last button is off by ~40% of
// the dock's width).
const DOCK_BTN_DESIGN = 34
const DOCK_GAP_DESIGN = 12
const DOCK_STEP_DESIGN = DOCK_BTN_DESIGN + DOCK_GAP_DESIGN
// Wide dock's .wide-dock-center top padding, in DESIGN px; kept in sync with
// the CSS `padding-top` (which is `v-bind`-ed from this same number) so the
// absolutely-positioned active indicator lines up with the first button.
const WIDE_DOCK_PAD_TOP_DESIGN = 8

/** The applied scale, as a reactive dependency (updated on UI_SCALE_EVENT). */
const uiScale = ref(readAppliedUIScale())
onMounted(() => {
  const sync = () => { uiScale.value = readAppliedUIScale() }
  window.addEventListener(UI_SCALE_EVENT, sync)
  onUnmounted(() => window.removeEventListener(UI_SCALE_EVENT, sync))
})
/** Convert DESIGN px to CSS px at the current scale. */
function dp(designPx: number): number {
  return designPx * uiScale.value
}

const dockActiveIndex = computed(() => {
  const visibleTabs = ['chat', ...allInlineOverflowTabs.value]
  if (showOverflowButton.value) visibleTabs.push('__overflow__')
  const idx = visibleTabs.indexOf(activeTab.value)
  if (idx >= 0) return idx
  // Active tab is in the overflow popup — highlight the overflow button
  if (showOverflowButton.value) return visibleTabs.length - 1
  return 0
})

const dockIndicatorStyle = computed(() => ({
  transform: `translateX(${dockActiveIndex.value * dp(DOCK_STEP_DESIGN)}px)`,
}))

// Assigned later in setup (it needs handlers defined further below); every
// consumer runs at event time, long after setup finished. All navigation
// logic lives in useNavigationCoordinator.
let navCoordinator: ReturnType<typeof useNavigationCoordinator> | null = null

const navigation = useNavigationContext()
// A browse click starts an isolated preview session.  The file navigation
// stack is shared by the app, so it must not decide Back for this session
// based on files opened before the user entered the file manager.
const browseFileSession = ref(false)
const directoryReturn = useDirectoryReturn(browseFileSession)

function switchTab(tab: string, force = false) {
  // A tab the user hid in the plugin manager is not reachable through any
  // programmatic path either (notification deep link, task jump, navigation
  // coordinator replay). Refuse instead of silently re-showing it — the dock
  // entry is gone, so landing there would strand the user on a panel with no
  // button pointing at it.
  if (dockTabBlocked(tab)) return
  // A plugin that is currently unavailable (server feature off, capability
  // missing) is not reachable through any programmatic path either. There are
  // several: notification deep links, the task panel's jump, and
  // `returnToOrigin()`/`abandonJump()` replaying a remembered tab. Refuse rather
  // than landing on a panel with no dock entry pointing at it.
  if (isDockTabId(tab) && !isDockPluginAvailable(tab)) return
  // A feature whose server master switch is off is not reachable either: the
  // tab is gone from the dock AND the server refuses the work behind it.
  if (isDockTabId(tab) && featureDisabledDockTabs.value.has(tab)) return
  // 运行期应用不是插件：它没有隐藏态、没有服务器开关、没有可用性探测。上面三条
  // 守卫对它全是空转（isDockTabId 为 false），这里只需要确认它真的还在清单里——
  // 用户可能在另一个标签页里删掉了它，或者清单被改坏了。
  //
  // 坏应用也算"在清单里"：它有自己的面板（显示坏在哪），点进去才有东西可看。
  const hostAppId = hostAppIdFromTabId(tab)
  if (hostAppId && !dockHostAppEntries.value.some((a) => a.id === hostAppId)) return
  // 点开应用页签时先核对真实运行态：闲置回收可能在后台把它停掉了，而清单还是
  // 旧的 running。没在跑就顺手拉起，免得点进去只看到 409。
  if (hostAppId) void ensureHostAppRunning(hostAppId)
  // Opening the Issues & PRs tab does NOT clear its unread badge. Read state is
  // per item now: opening a row clears that row, and the "mark all read" button
  // clears the rest. Clearing on tab open is what made the badge number
  // meaningless — it vanished before the user could find what it referred to.
  // The user reached the surface a jump started from without using Back, so
  // the return target is spent — settle it (skip when returnToOrigin() is
  // driving the switch). Single implementation: useNavigationCoordinator.
  if (!navCoordinator!.isApplyingOriginReturn()) navCoordinator!.settleOriginForTab(tab)
  if (isWideScreen.value) {
    // Wide-screen: chat is always visible; non-chat tabs route to the left column
    if (tab === 'chat') return
    // A user switching tabs wants to see the column, so expand it. This is
    // explicit (not inside switchLeftTab) because switchLeftTab is ALSO used to
    // restore a tab programmatically on cold start / project switch, where
    // expanding would override a column the user had hidden.
    setLeftCollapsed(false)
    const previous = leftTab.value
    switchLeftTab(tab)
    if (leftTab.value !== previous) dismissRootTransientOverlays()
    return
  }
  // Directory jumps must still run the browse activation side effects even
  // when the active tab value was already left at "browse" by a previous
  // navigation. Callers can force that transition explicitly.
  if (!force && activeTab.value === tab) return
  activeTab.value = tab
  // Auto-close all drawers not belonging to the new tab
  onTabSwitch(tab)
  // Root-level transient overlays (session picker, translate sheet, inert-path
  // picker, commit detail card) are outside any TabPanel's provide scope, so
  // they must be dismissed explicitly on a real tab switch. Called here and in
  // the wide branch below, NOT from a watcher on `currentPanelTab`: layout
  // transitions also change that computed and must not close user overlays.
  dismissRootTransientOverlays()
  // Plugin-specific "load on open" work lives in each plugin.ts. `enter` is
  // idempotent and owes the previous tab its `onLeave`, so the two call sites
  // (this one and the wide layout's side effects) cannot double-run or skip it.
  dockLifecycle.enter(tab)
  // Close overflow menu on any tab switch
  overflowMenuOpen.value = false
}

/**
 * Payload of the `clawbench-open-session` / `clawbench-open-task` window events.
 *
 * Two dispatchers emit these: the Android native shell (MainActivity, from a
 * notification tap — see its handleNotificationIntent / pendingNavigation
 * re-dispatch) and CompletionPopover.vue. Both send `sessionId`/`taskId` as
 * strings (Android reads them via getStringExtra; the popover's
 * CompletionItem types taskId as string).
 */
interface OpenSessionDetail { sessionId?: string; projectPath?: string; messageId?: number; fromNotificationCenter?: boolean; workflowNode?: { runSessionId?: string; nodeId?: string; nodeName?: string; execId?: string; sessionId?: string } }
interface OpenTaskDetail { taskId?: string; executionId?: string; projectPath?: string; fromNotificationCenter?: boolean }

/**
 * Record the notification log as the jump origin, if that is where this
 * navigation came from.
 *
 * The notification center is a dock tab like any other, so its rows jump from a
 * real surface that Back must be able to return to (header back button, edge
 * swipe, Android hardware back). Without this the jump recorded whatever tab
 * preceded the log, and Back dropped the user on an unrelated panel.
 *
 * Only the same-project case arms this: a cross-project jump tears the subtree
 * down and deliberately drops the previous project's navigation context, so a
 * Back target pointing into the old project would be a lie. That case is
 * covered by the confirmation dialog instead (see NotificationsPanelContent).
 */
function recordNotificationOrigin(detail: { fromNotificationCenter?: boolean } | undefined): void {
  if (!detail?.fromNotificationCenter) return
  // Pin the origin tab explicitly (same as the `{ tab: 'chat' }` jumps do)
  // instead of letting beginExternalJump derive it from `activeTab`: the log's
  // own row click must record the log, whatever else the layout was doing.
  beginExternalJump('notifications', surfaceLabel('notifications'), { tab: 'notifications' })
}

/**
 * Handle clawbench-session-title-update: a session's title changed outside the
 * rename flow (the automatic AI rename). If it is the session currently open,
 * adopt the new title and refresh the session list so its row matches. Other
 * sessions need no local update — the list reload covers them.
 */
function handleSessionTitleUpdate(e: Event) {
  const detail = (e as CustomEvent<{ session_id?: string; title?: string }>).detail
  if (!detail?.session_id || !detail.title) return
  if (detail.session_id === sessionIdentity.currentSessionId.value) {
    sessionIdentity.currentSessionTitle.value = detail.title
  }
  store.state.sessionListVersion++
}

/**
 * Handle clawbench-session-removed: a session was archived or destroyed. Two
 * jobs, and the order matters:
 *
 *  1. If it is the session this client has OPEN, leave it. Otherwise the chat
 *     panel keeps rendering a conversation whose rows are gone — and the only
 *     thing that used to notice was the next send failing with 404, so the user
 *     stared at a ghost session (and a possible "send failed" toast) until they
 *     happened to type something.
 *  2. Refresh the list either way, so the row disappears without waiting for an
 *     unrelated event to trigger a reload.
 *
 * This handler does NOT pick a replacement and does not create sessions. The
 * server keeps every project at one session at minimum and names the successor
 * in `replacement_session_id`; leaving the session is all that is left to do
 * here. A removal this client initiated arrives here too and takes the same
 * path — harmless, because switching to the session it is already on is a no-op.
 */
function handleSessionRemoved(e: Event) {
  const detail = (e as CustomEvent<{ session_id?: string; project_path?: string; replacement_session_id?: string }>).detail
  const removedId = detail?.session_id
  if (!removedId) return

  // Always reload the list — a removed row must not linger, whatever project it
  // belonged to, and whoever removed it.
  store.state.sessionListVersion++

  if (removedId !== sessionIdentity.currentSessionId.value) return

  // The broadcast reaches every client, so this can also fire for a session in
  // another project — but the id matched the session this client has OPEN, so it
  // is unambiguously the one on screen.
  appLog.i(TAG, `session ${removedId} removed, leaving it`)
  void sessionIdentity.leaveGoneSession(removedId, detail.replacement_session_id)
}

function handleOpenSession(e: Event) {
  const detail = (e as CustomEvent<OpenSessionDetail>).detail
  if (!detail?.sessionId) {
    appLog.w(TAG, 'clawbench-open-session: no sessionId in detail, ignoring')
    return
  }
  const { sessionId, projectPath, messageId, workflowNode } = detail
  // Park the message target BEFORE switching: the chat panel consumes it once
  // the target session's messages are on screen (it may still have to load, and
  // may live in another project). Same mechanism the quote jump uses, so the
  // scroll + highlight behave identically.
  if (messageId) setPendingMessageNavigation(sessionId, messageId)
  // A workflow node's waiting card: the session is the run session, and the
  // click must land on that node's view. Park the node request BEFORE the
  // switch for the same reason as the message target — the chat panel consumes
  // it once the run detail for this session has arrived.
  if (workflowNode?.nodeId) {
    requestOpenWorkflowNode({
      sessionId: workflowNode.runSessionId || sessionId,
      nodeId: workflowNode.nodeId,
      name: workflowNode.nodeName || workflowNode.nodeId,
      execId: workflowNode.execId || '',
    })
  }
  const crossProject = !!projectPath && projectPath !== store.state.projectRoot
  if (!crossProject) recordNotificationOrigin(detail)
  if (crossProject) {
    // Cross-project: hot switch without page reload
    hotSwitchProject(projectPath, sessionId).catch(() => {
      // If project switch fails, try same-project switch as fallback
      appLog.w(TAG, 'project switch failed, falling back to same-project switch')
      switchTab('chat')
      sessionIdentity.switchSession(sessionId)
    })
  } else {
    // Same project: lightweight switch
    switchTab('chat')
    sessionIdentity.switchSession(sessionId)
  }
}

/** Handle clawbench-open-task event from Android push notification tap (task execution) */
function handleOpenTask(e: Event) {
  const detail = (e as CustomEvent<OpenTaskDetail>).detail
  if (!detail?.taskId) {
    appLog.w(TAG, 'clawbench-open-task: no taskId in detail, ignoring')
    return
  }
  const { taskId, executionId, projectPath } = detail

  const navigateToTask = () => {
    void jumpToTaskExecution(Number(taskId), executionId)
  }

  const crossProject = !!projectPath && projectPath !== store.state.projectRoot
  if (!crossProject) recordNotificationOrigin(detail)
  if (crossProject) {
    // Cross-project: hot switch without page reload (same as session navigation)
    hotSwitchProject(projectPath, null, { taskId, executionId }).catch(() => {
      // If project switch fails, try same-project switch as fallback
      appLog.w(TAG, 'project switch failed, falling back to same-project switch')
      navigateToTask()
    })
  } else {
    // Same project: lightweight switch
    navigateToTask()
  }
}

/**
 * Handle clawbench-open-usage-meter — a usage-meter notification was tapped
 * (in-app notification center row, or the Android notification).
 *
 * Wide screens have the header capsule, so the request is forwarded to it and
 * the popover opens in place. Narrow screens have no capsule (the meter is
 * deliberately header-only), so the user lands on the settings entry that owns
 * the rule instead of tapping a notification that appears to do nothing.
 *
 * The origin is recorded only on narrow screens. There the jump replaces the
 * whole tab (log -> settings), so Back must know the log is where it came from.
 * On a wide screen the log stays in the left column and the meter opens as a
 * popover over it — nothing was navigated away from, so arming an origin whose
 * tab is already active would only produce a press that consumes itself with no
 * visible effect. The popover dismisses itself through its own back handler.
 */
function handleOpenUsageMeter(e?: Event) {
  if (isWideScreen.value) {
    requestOpenUsageMeter()
    return
  }
  recordNotificationOrigin((e as CustomEvent<{ fromNotificationCenter?: boolean }> | undefined)?.detail)
  setPendingSettingsCategory('usageMeter')
  switchTab('settings')
}

// Register browse-scoped drawers with tab-drawer binding
const detailsDrawer = useTabDrawer('view')
const tocDrawer = useTabDrawer('view')
const searchDrawer = useTabDrawer('view')
const fileHistoryDrawer = useTabDrawer('view')

// Search-bar highlight state for the file header button. Separate from
// searchDrawer (the SearchDrawer bottom sheet): the rendered markdown preview
// and CodeMirror views have their own inline search UIs, which highlight the
// button without opening the SearchDrawer.
const viewSearchActive = ref(false)

// Wide-screen inline TOC dock preference (open/width persisted, editing hides).
const tocDockPref = useTocDockPreference()

/**
 * Effective TOC visibility for the FileHeader button highlight: the inline
 * dock on wide screens, the bottom drawer otherwise.
 * Gated on the current file actually supporting a TOC: office binaries and
 * rendered HTML/OpenAPI previews must never show the panel even if a dock/drawer
 * was left open from a previous file.
 */
const currentFileSupportsToc = computed(() => fileSupportsToc(currentFile.value, markdownViewMode.value))
const effectiveTocOpen = computed(() =>
    isWideScreen.value
        ? tocDockPref.effectiveOpen.value && currentFileSupportsToc.value
        : tocDrawer.effectiveOpen.value && currentFileSupportsToc.value,
)

/**
 * TOC toggle: wide screens toggle the inline right-side dock; narrow screens
 * keep the bottom drawer. Ignored when the current file has no TOC support.
 */
function handleToggleToc() {
  if (!currentFileSupportsToc.value) return
  if (isWideScreen.value) {
    tocDockPref.toggle()
  } else {
    tocDrawer.toggle()
  }
}

function openFileHistory() {
  fileHistoryDrawer.open()
}

const markdownViewMode = ref('rendered')

const toast = useToast()
provide('toast', toast)

const { downloadVisible, downloadFileName, downloadReceived, downloadTotal, downloadSpeed, cancelDownload } = useDownloadProgress()

const sessionIdentity = useSessionIdentity()
const { getAgent, getAgentBackend, getAgentName, getAgentAvatar, agents: allAgents } = useAgents()
import { createWorkflowSpeakerResolver } from '@/components/workflow/speakers'
import WorkflowAvatarStack from '@/components/workflow/WorkflowAvatarStack.vue'
import { useWorkflowRunAgents } from '@/components/workflow/runAgents'
import { requestNewWorkflow, requestOpenSnapshot, requestOpenWorkflow } from '@/components/workflow/newRequest'
import { requestOpenWorkflowNode } from '@/components/workflow/nodeRequest'

/**
 * "The chat panel just became visible showing the current session" ⇒ mark it
 * read. The counterpart of the gate above, and the reason the gate is safe.
 *
 * Declared AFTER `sessionIdentity`: a watch getter is evaluated once at creation
 * time, so sitting above the `const` threw `Cannot access '<var>' before
 * initialization` on every startup (caught by Vue, so only a red console line —
 * but it also cost the watcher its baseline). Keep this below the declaration.
 *
 * Every gated read answers "was the panel on screen WHEN this event happened?".
 * That deliberately leaves a badge lit when the answer was no — but the user
 * may then reveal the panel themselves (switch to the chat tab, expand the
 * collapsed column, open the session list and pick the row). Without this
 * watcher none of those paths mark read:
 *   - `switchTab('chat')` only reloads the session list;
 *   - ChatPanelContent's `watch(props.active)` only calls `loadHistory`;
 *   - clicking the ALREADY-current row early-returns in handleSessionSelect.
 * The badge would then stay lit while the user is staring at the reply — the
 * exact symptom the gate was introduced to prevent, just from the other side.
 *
 * Both dependencies matter: the panel can become visible because the tab/column
 * changed, and it can start showing a DIFFERENT session while already visible
 * (the list click path, where the panel never toggles). Watching the composite
 * key covers both with one trigger.
 *
 * `switchSession` also marks read on its own, so a list click issues the read
 * twice. That is deliberate and harmless: UpdateLastRead is idempotent
 * (`MAX(now, newest completed_at)`), and dropping this watcher to avoid the
 * duplicate would leave the tab-switch and column-expand paths uncovered.
 */
watch(
  () => [
    isChatPanelVisible({
      isWideScreen: isWideScreen.value,
      chatCollapsed: chatCollapsed.value,
      activeTab: activeTab.value,
    }),
    sessionIdentity.currentSessionId.value,
  ] as const,
  ([visible, sid]) => {
    if (!visible || !sid) return
    // Deferred one tick: this fires mid-transition (the session was just set,
    // the panel is mounting), and issuing the read before the panel's own
    // loadHistory has settled would race the list refresh against a list
    // response that still carries the old unread count.
    nextTick(() => {
      void markVisibleSessionRead(sid, {
        onMarked: () => { loadSessionsOnce() },
      }).catch(() => {})
    })
  },
  { flush: 'post' },
)

// Group roster for the chat header's avatar stack. Single owner here (the header
// lives in App.vue); ChatPanelContent receives it via props so the roster is
// fetched once, not twice.
const {
  members: groupMembers,
  mode: groupMode,
  parallelDefault: groupParallelDefault,
  cruise: groupCruise,
  hostMemberId: groupHostMemberId,
  resolveSpeaker: resolveGroupSpeaker,
  resolveByName: resolveGroupSpeakerByName,
  refresh: refreshGroupMembers,
} = useGroupMembers(sessionIdentity.currentSessionId)
const isGroupSession = computed(() => sessionIdentity.currentSessionType.value === 'group')
const isWorkflowSession = computed(() => sessionIdentity.currentSessionType.value === 'workflow' || sessionIdentity.currentSessionType.value === 'workflow_cron')
// 只读壳（归档会话 / 定时任务执行）：拖进来的附件与引用没有落点，整列不接。
const isReadOnlySession = computed(() => sessionIdentity.currentSessionReadOnly.value)
// 顶栏三态：普通 = normal，只读两态按模式换样式（定时任务 = scheduled，归档 = archived）。
const readOnlyMode = computed(() => (sessionIdentity.currentSessionArchived.value ? 'archived' : 'scheduled'))
const titleBarState = computed(() => (isReadOnlySession.value ? readOnlyMode.value : 'normal'))
const { agentIds: workflowRunAgentIds } = useWorkflowRunAgents(
  sessionIdentity.currentSessionId,
  isWorkflowSession,
)

/**
 * 工作流运行会话的发言人：消息上的 `agentId` 是节点会话 id，群成员名单里没有
 * 它，只能按 run 的节点记录映射成「节点名 + 智能体」（见 components/workflow/
 * speakers.ts）。非工作流会话返回 null，什么都不解析。
 */
const workflowSpeakerResolver = computed(() => {
  const sid = sessionIdentity.currentSessionId.value
  if (sessionIdentity.currentSessionType.value !== 'workflow' || !sid) return null
  return createWorkflowSpeakerResolver(sid, (agentId) => {
    const agent = getAgent(agentId)
    return {
      backend: agent ? getAgentBackend(agentId) : '',
      avatar: agent ? getAgentAvatar(agentId) : '',
      name: agent ? getAgentName(agentId) : agentId,
    }
  })
})

function resolveWorkflowSpeaker(speakerId: string) {
  return workflowSpeakerResolver.value ? workflowSpeakerResolver.value(speakerId) : null
}
// Auto-approve for the group's member sheet. The ref is the shared session
// identity state (loaded from the group session's GET /api/ai/chat response,
// which the backend keeps in sync with the member rows — decision #61).
const groupAutoApprove = sessionIdentity.autoApprove

// The header avatar stack owns the GroupSettingsSheet. The action bar's
// group-settings button opens that SAME sheet (not a second instance), so the
// roster is fetched once and both entry points stay in sync.
const groupAvatarStackRef = ref<InstanceType<typeof GroupAvatarStack> | null>(null)
function openGroupSettings() {
  groupAvatarStackRef.value?.open()
}

// Toggle the current GROUP's auto-cruise switch from the session-info bar chip.
// App owns the group PATCH and the roster refresh (the same path the group
// settings sheet uses), so both entry points read the same server value and stay
// in sync. On failure the roster refresh still runs, reverting the chip to the
// persisted truth.
async function onToggleGroupCruise(enabled: boolean) {
  const groupId = sessionIdentity.currentSessionId.value
  if (!groupId) return
  try {
    await setGroupCruise(groupId, enabled)
    // Hard default: enabling cruise forces auto-approve on (the backend does the
    // same for the group's member rows); mirror it into the chip immediately.
    applyCruiseAutoApproveDefault(enabled)
  } catch (e) {
    appLog.w('Group', 'setGroupCruise failed', e)
  }
  await refreshGroupMembers(groupId)
}

// Toggle the current GROUP's free-mode concurrency switch from the session-info
// bar chip. Same ownership contract as cruise: App PATCHes and refreshes the
// roster, so the chip and the group settings sheet's switch read one server
// value. A failed PATCH still refreshes, reverting the chip to the truth.
async function onToggleGroupParallel(enabled: boolean) {
  const groupId = sessionIdentity.currentSessionId.value
  if (!groupId) return
  try {
    await setGroupParallelDefault(groupId, enabled)
  } catch (e) {
    appLog.w('Group', 'setGroupParallelDefault failed', e)
  }
  await refreshGroupMembers(groupId)
}

/**
 * Group-chat speaker header → that agent's config page.
 *
 * The config page is a sub-page of the settings tab, so the jump records the
 * chat as its origin first: Back (Android hardware / edge swipe) then returns
 * to the conversation instead of landing on whatever tab preceded the jump.
 * (The settings breadcrumb is NOT this path — it truncates the settings nav
 * stack and lands on the settings index without switching tabs.) Same pattern
 * as handleOpenPortForwardSettings. The settings TabPanel mounts lazily, so the
 * target category travels through the module-level pending-category ref, which
 * SettingsPage consumes on mount or on activation.
 */
/**
 * Open a settings category from inside a panel.
 *
 * One implementation for every plugin: the jump records the panel it started
 * from (so Back returns there) and parks the target category, which the lazily
 * mounted settings panel consumes. Mail's gear, the meeting create form's relay
 * jump and any future plugin all land here — the shell no longer has one
 * `openXxxSettings` per plugin.
 */
function openSettingsCategory(id: string) {
  const origin = currentPanelTab.value
  if (isDockTabId(origin)) beginExternalJump(origin, surfaceLabel(origin))
  setPendingSettingsCategory(id)
  switchTab('settings')
}

function openAgentConfig(agentId: string) {
  if (!agentId) return
  beginExternalJump('chat', surfaceLabel('chat'), { tab: 'chat' })
  setPendingSettingsCategory(`agents:${agentId}`)
  switchTab('settings')
}

const sessionSidebar = useSessionSidebar()
sessionSidebar.registerOpenDrawer(() => sessionIdentity.sessionDrawer.open())
// Route the session-list entry (Ctrl+K / session button) through the sidebar
// bridge: keep the pinned sidebar as-is and open the session drawer.
registerOpenSessionTabOverride(() => sessionSidebar.openSessionTabBridge())

// Register chat-scoped drawers with tab-drawer binding
// Session drawer is now owned by useSessionIdentity (encapsulated TabDrawer)

const showHidden = ref(false)
const { localConfig, setLocalConfig: setSetting, loadConfig, serverConfig } = useSettingsConfig()
// Initialize from settings config (which handles legacy key migration)
showHidden.value = !!localConfig.showHidden
const sortField = ref(localConfig.sortField || null)
const sortDir = ref(localConfig.sortDir || 'asc')

// ── Custom wallpaper ────────────────────────────────────────────────
// wallpaperActive drives the wallpaper-layer visibility. wallpaperUrl is the
// image URL bound to the <img> (rebuilt only when the file changes — see
// resolveWallpaperUrl); wallpaperBlurPx / wallpaperEdgeFade are local display
// preferences that take effect immediately (no server round-trip needed).
// waveActive covers the animated wave, which is a background with no image
// file — so "layer visible" is no longer the same as "an image is set".
const wallpaperActive = ref(false)
const wallpaperUrl = ref('')
const wallpaperBlurPx = ref(0)
const wallpaperEdgeFade = ref(false)
const waveActive = ref(false)
const wallpaperWaveSpeed = ref(50)
/**
 * This device's wallpaper choice, read straight from localStorage. Kept as
 * computed (not copies) so the watcher below sees every change and the layer
 * repaints without a server round-trip.
 */
const wallpaperEnabled = computed(() => localConfig.wallpaperEnabled !== false)
const wallpaperMode = computed<WallpaperMode>(() => resolveWallpaperMode(localConfig.wallpaperMode))
const wallpaperLocalSelected = computed(() => String(localConfig.wallpaperLocalSelected ?? ''))
// Which animated style the 'wave' mode renders. Reactive so switching it in the
// settings panel repaints the layer without a server round-trip.
const wallpaperAnimatedStyle = computed(() => resolveAnimatedStyleId(localConfig.wallpaperAnimatedStyle))
// Resolved params for the active style (stored overrides + spec defaults). Read
// fresh each frame by the renderer, so a slider drag needs no watcher; it is also
// in the watcher array below for the reduced-motion static path.
const wallpaperStyleParams = useAnimatedWallpaperParams(() => wallpaperAnimatedStyle.value)
/**
 * The wallpaper file is missing / unreadable. The wallpaper is decoration, so
 * the correct degradation is to hide it and let .wallpaper-layer's
 * --bg-primary show through — NOT to show the content MediaLoadError card,
 * which would put a "failed to load" message behind the whole application.
 * The element is hidden rather than removed so a later successful load (the
 * file re-appears, or a new wallpaper is applied) revives it.
 */
const wallpaperFailed = ref(false)

/**
 * Guards the self-heal probe below. An <img> that keeps failing would otherwise
 * re-enter onWallpaperError on every re-render and hammer the endpoint.
 */
let healingDanglingSelection = false

/**
 * The wallpaper image failed to load. Two very different causes look identical
 * to an <img> (its error event carries no status), so probe once with HEAD to
 * tell them apart:
 *
 *   - 404 → the file is really gone. This device may be pointing at an image
 *     another device deleted, so clear the local selection and let the next
 *     config load offer the gallery again.
 *   - anything else (network error, 5xx) → transient. Keep the selection: it
 *     is still valid, and clearing it would silently lose the user's choice.
 *
 * Only the local source is healed this way. A missing Bing file is a
 * server-side cache problem, not a stale pointer on this device — clearing the
 * local selection there would discard an unrelated choice.
 */
async function onWallpaperError() {
  wallpaperFailed.value = true
  appLog.w(TAG, 'wallpaper image failed to load; falling back to solid background')

  const url = wallpaperUrl.value
  if (!url || healingDanglingSelection) return
  if (wallpaperMode.value !== 'local') return
  healingDanglingSelection = true
  try {
    const resp = await fetch(url, { method: 'HEAD' })
    if (resp.status !== 404) return
    appLog.w(TAG, 'wallpaper file is gone; clearing the stale local selection')
    setSetting('wallpaperLocalSelected', '')
    wallpaperFailed.value = false
    await loadConfig()
  } catch {
    // Transport failure: the file may well still exist. Keep the selection.
  } finally {
    healingDanglingSelection = false
  }
}

/** Inline style for the wallpaper <img>: Gaussian blur + overscan scale. */
const wallpaperImageStyle = computed(() =>
  wallpaperBlurPx.value > 0
    ? { filter: `blur(${wallpaperBlurPx.value}px)`, transform: 'scale(1.06)' }
    : undefined
)

/**
 * Apply the wallpaper effect from this device's own choice + the theme state.
 *
 * Unlike before, the decision is local: the server no longer knows which
 * wallpaper this device wants, so mode/enabled/selection are read from
 * localStorage and only the Bing file comes from the server cache.
 */
function refreshWallpaper() {
  const appearance = (serverConfig.value?.appearance ?? {}) as Record<string, unknown>
  const mode = wallpaperMode.value
  const enabled = wallpaperEnabled.value
  const file = resolveActiveFile(mode, enabled, wallpaperLocalSelected.value, resolveBingStatus(appearance).file)
  const wave = isWaveActive(mode, enabled)
  const dark = currentThemeIsDark(String(localConfig.theme ?? 'auto'))

  waveActive.value = wave
  wallpaperActive.value = enabled && (wave || !!file)
  wallpaperBlurPx.value = Number(localConfig.wallpaperBlur || 0)
  wallpaperEdgeFade.value = !!localConfig.wallpaperEdgeFade
  wallpaperWaveSpeed.value = Number(localConfig.wallpaperWaveSpeed ?? 50)
  // URL first (keeps resolveWallpaperUrl's cache in sync), then the scrim /
  // panel-alpha CSS variables + wallpaper-active class.
  // A changed URL is a fresh attempt: clear the previous failure, or a new
  // wallpaper would stay hidden behind the old one's failure state.
  const nextUrl = resolveWallpaperUrl(file, false)
  if (nextUrl !== wallpaperUrl.value) wallpaperFailed.value = false
  wallpaperUrl.value = nextUrl
  applyWallpaper(file ?? '', resolvePanelOpacity(localConfig.panelOpacity), dark, false, wave)

  scheduleBingFirstImagePoll()
}

// The Bing image is fetched in the background, so the first config response can
// have no file yet. Poll briefly so the image appears on its own instead of
// requiring a manual refresh.
let bingPollTimer: ReturnType<typeof setTimeout> | null = null
let bingPollAttempts = 0
const BING_POLL_MAX_ATTEMPTS = 20
const BING_POLL_INTERVAL_MS = 5000

function scheduleBingFirstImagePoll() {
  if (bingPollTimer) return
  const appearance = (serverConfig.value?.appearance ?? {}) as Record<string, unknown>
  const configLoaded = serverConfig.value?.appearance !== undefined
  const pending = isBingFirstImagePending(
    wallpaperMode.value,
    wallpaperEnabled.value,
    resolveBingStatus(appearance).file,
    configLoaded,
  )
  if (!pending) return
  if (bingPollAttempts >= BING_POLL_MAX_ATTEMPTS) return

  bingPollAttempts += 1
  bingPollTimer = setTimeout(async () => {
    bingPollTimer = null
    try { await loadConfig() } catch { /* keep the current state */ }
  }, BING_POLL_INTERVAL_MS)
}

onUnmounted(() => {
  if (bingPollTimer) clearTimeout(bingPollTimer)
})

// Apply whenever the server config (re)loads — covers cold start (after
// loadConfig resolves) and project switches. The Bing file lives there.
watch(() => serverConfig.value, refreshWallpaper, { deep: true })
// Everything else that decides the wallpaper is local, so it repaints without a
// server round-trip. `immediate` matters here: a device that kept the switch on
// with an animated style needs no server data, so it must paint on the first
// render rather than waiting for /api/config. Speed and the style params only
// feed props; the renderer reads them per frame, so changing either never
// rebuilds the canvas or resets the phase (the params also matter for the
// reduced-motion static frame).
watch(
  () => [
    wallpaperEnabled.value,
    wallpaperMode.value,
    wallpaperAnimatedStyle.value,
    wallpaperLocalSelected.value,
    localConfig.panelOpacity,
    localConfig.wallpaperBlur,
    localConfig.wallpaperEdgeFade,
    localConfig.wallpaperWaveSpeed,
  ],
  refreshWallpaper,
  { immediate: true },
)

useFileWatch({
  fileManagerOpen: computed(() => leftPanelActive.value === 'browse' || leftPanelActive.value === 'view'),
  // Archive paths are virtual (not real directories); watch the archive's
  // parent directory instead so the watcher stays valid and archive changes
  // still trigger a refresh.
  currentDir: computed(() => archiveWatchDir(store.state.currentDir)),
  currentFile: computed(() => {
    const f = store.state.currentFile
    return f && !isArchiveVirtualPath(f.path || '') ? f : null
  }),
})

const fileNav = useFileNavStack()
/** Right-pane element: overlay scope target for chat/session overlays. */
const rightPaneEl = ref(null) as Ref<HTMLElement | null>
const fileEditor = useFileEditor()

// The meeting timeline used to learn about files only from openFile(), which a
// file opened before the meeting never fires — switching to the file tab during
// the meeting left the record empty. What the record actually means is "the
// file was on screen": entering the viewer starts an interval, leaving it (or
// collapsing the column) ends one. The tracker ignores this outside a meeting.
useMeetingFileVisibility(() =>
  panelIsActive('view') && fileNav.overlayOpen.value && !(isWideScreen.value && leftCollapsed.value)
    ? fileNav.currentFilePath.value
    : '',
)

function openShareLinkDialog() {
  shareLinkOpen.value = true
}

function closeOverlayAndSync() {
  fileNav.closeOverlay()
  store.closeCurrentFile()
  tocDrawer.close()
  detailsDrawer.close()
  searchDrawer.close()
  fileHistoryDrawer.close()
}

/**
 * Restore the current project's workspace: last browsed directory (falling
 * back to the project root if it no longer exists) and last opened file.
 *
 * Single source of truth shared by app startup (initializeApp) and project
 * switch (hotSwitchProject) — keeps both paths in sync and avoids divergence.
 * If the saved file can no longer be opened (deleted/moved), its stale record
 * is cleared so it isn't retried and re-reported on every launch/switch.
 *
 * The landing panel is NOT decided here: it is remembered per project and
 * applied by the caller afterwards (applyPanelTab), once `currentFile` exists.
 */
async function restoreProjectWorkspace() {
  return restoreProjectWorkspaceImpl()
}

const { isAppMode, isDesktopApp } = useAppMode()
const { syncToNative, loadSSHInfo } = usePortForward()
const { platformSupported, loadTerminalStatus } = useTerminalStatus()
// Platform unsupported: PTY cannot run on this OS (e.g. Windows lacks ConPTY).
// The terminal tab is still shown so users see a clear "unsupported" empty state.
const isPlatformUnsupported = computed(() => platformSupported.value === false)

/**
 * The three reasons a dock entry can be missing, in one object.
 *
 * Server feature switch (the plugin registry), host capability, and the user's
 * per-device preference — see useDockAvailability for why they stay separate.
 * The dock, the navigation guards and the project-panel restore all read this
 * one object, so a third gated plugin changes nothing here.
 */
const { availability: dockAvailability } = useDockAvailability()
const featureDisabledDockTabs = computed(() => dockAvailability.value.featureDisabled)
const unavailableDockTabs = computed(() => dockAvailability.value.unavailable)

/**
 * Whether a tab was hidden by the user in the plugin manager.
 *
 * The dock entry is gone, so a programmatic navigation (notification deep link,
 * task jump, remembered tab replay) must be refused rather than silently
 * re-showing the tab.
 */
function dockTabBlocked(tab: string): boolean {
  return isDockTabHiddenById(tab)
}

/** Any reason the tab cannot be entered (hidden, switched off, unavailable). */
function tabBlocked(tab: string): boolean {
  return isDockTabBlocked(tab, dockAvailability.value)
}

watch(unavailableDockTabs, (set) => {
  // A plugin that just became unavailable must not leave the user stranded on
  // its panel. Terminal opts out when the platform is unsupported: it keeps the
  // panel mounted so the dedicated "unsupported" empty state can explain why.
  const current = isWideScreen.value ? leftTab.value : activeTab.value
  if (!isDockTabId(current) || !set.has(current)) return
  if (!shouldLeaveUnavailableDockTab(current)) return
  switchTab(isWideScreen.value ? 'browse' : 'chat')
})
watch(hiddenDockTabs, () => {
  // Hiding the tab the user is currently on must move them out: the dock entry
  // is gone, so they would otherwise be stuck on a panel with nothing pointing
  // at it. Same rule as the availability watcher above.
  const current = isWideScreen.value ? leftTab.value : activeTab.value
  if (isDockTabHiddenById(current)) switchTab('browse')
})
watch(featureDisabledDockTabs, (set) => {
  // Same rule for a feature switched off while its panel is open: the entry
  // disappears, so leaving is the only consistent state. Share in particular
  // must leave — its panel would otherwise keep showing links that were just
  // revoked.
  const current = isWideScreen.value ? leftTab.value : activeTab.value
  if (isDockTabId(current) && set.has(current)) switchTab('browse')
})
const { navigateToTaskSettings, loadTasks } = useTaskTab()

/**
 * 深链落到一条任务执行：打开任务详情；有会话就跳到那条会话（没有会话的脚本
 * 阶段执行只停在任务详情）。
 *
 * 执行原本没有独立详情页——它本来就是一条会话（会话内执行 / 每跑一次新建的
 * ⏰ 会话 / 工作流运行会话），由聊天面板渲染（定时任务会话走只读壳）。执行行
 * 的 sessionId 要现查：深链只带 taskId + executionId。
 */
async function jumpToTaskExecution(taskId: number, executionId?: string) {
  switchTab('tasks')
  navigateToTaskSettings(taskId)
  if (!executionId) return
  try {
    const resp = await fetch(`/api/tasks/${taskId}/executions?limit=50`)
    if (!resp.ok) return
    const data = await resp.json()
    const exec = (data.executions || []).find((e: { id: number }) => String(e.id) === String(executionId)) as { sessionId?: string } | undefined
    if (!exec?.sessionId) return
    await sessionIdentity.switchSession(exec.sessionId, undefined, { includeArchived: true })
    sessionIdentity.openChatPanel()
  } catch (err) {
    appLog.w(TAG, 'jumpToTaskExecution failed, staying on the task detail', err)
  }
}
registerSwitchTab(switchTab)
// 任务执行 → 会话：窄屏下把任务页记成返回来源（宽屏左栏本来就在任务页，见
// useTaskHistory.openDetail）。pin 住 tab，同 recordNotificationOrigin 的写法。
registerTaskJumpOrigin(() => beginExternalJump('task', surfaceLabel('task'), { tab: 'tasks' }))

// Wire up WS global events
const { onEvent, isReplayingEvents, init: initGlobalEvents, destroy: destroyGlobalEvents } = useGlobalEvents()
const removeTaskHandler = onEvent((event, data) => {
    if (event === 'task_update') {
        onTaskEvent(data)
    }
})

// AI 要动浏览器而当时没人开着浏览器页签：服务端会请一台在线的客户端把页签
// 打开（browser_open_tab）。切到浏览器页签，面板挂载后自己会认领——用户不用
// 先去点那个页签。
//
// 安卓上不再有那个页签（内置浏览器在那边永远不出现，见 plugin 的
// `externalSurface`）：改成打开原生浏览器页面，命令通道由
// `installAndroidBrowserChannel` 装的那条负责。
const removeBrowserOpenTabHandler = onEvent((event) => {
    if (event !== 'browser_open_tab') return
    if (tabBlocked('browser')) return
    if (isExternalDockSurface('browser')) {
        openAndroidBrowserPage()
        return
    }
    switchTab('browser')
})

/** 安卓：打开原生浏览器页面（拿不到桥时什么也不做）。 */
function openAndroidBrowserPage(): void {
    try {
        const native = getNative() as unknown as { openBrowserPage?: () => Promise<void> } | undefined
        if (typeof native?.openBrowserPage !== 'function') return
        void Promise.resolve(native.openBrowserPage()).catch(() => {})
    } catch {
        // 老壳没有这个方法：忽略。
    }
}

const removeCardUpdateHandler = onEvent((event, data) => {
    if (event !== 'card_update') return
    applyCardUpdate(data)
    // 卡片结清了：把它从该会话的待答列表里拿掉（弹层据此收起）。
    const payload = (data || {}) as Record<string, unknown>
    if (typeof payload.session_id === 'string' && typeof payload.card_id === 'string') {
        dropPendingCard(payload.session_id, payload.card_id)
    }
})

// 一轮 AI 结束（或托管应用报告自己的数据变了）：通知所有"按项目取数"的界面。
//
// 不按"AI 具体改了什么"分类：它可能直接打应用自己的接口、也可能用 shell 改
// 文件，平台都看不到。给一个粗粒度的"这个项目可能变了"，页面自己决定重取
// 什么。别的事件（running / card_pending）不发，避免边流边刷。
const removeDataChangedHandler = onEvent((event, data) => {
    if (event !== 'data_changed') return
    const payload = (data || {}) as Record<string, unknown>
    const project = typeof payload.project_path === 'string' ? payload.project_path : ''
    if (project && store.state.projectRoot && project !== store.state.projectRoot) return
    const appId = typeof payload.app_id === 'string' ? payload.app_id : ''
    bumpDataRevision('project', appId ? appDataScope(appId) : '')
})

// 工作流运行/节点状态变了（后端在每次状态落库后广播 workflow_run_update，见
// internal/plugin/workflow/notify.go）。会话列表接口自己带着运行状态（行上的
// workflowRun），所以这里只要让列表重拉一次——本项目列表与全局列表共用同一个
// sessionListVersion，两条列表都会刷新，不再由各自去查运行详情。
//
// 一次节点状态跃迁会连发 3–5 条广播（写回节点 → 结束节点 → 进度 → 运行），
// 所以防抖合成一次。
let workflowRunUpdateTimer: ReturnType<typeof setTimeout> | null = null
const removeWorkflowRunUpdateHandler = onEvent((event) => {
    if (event !== 'workflow_run_update') return
    if (workflowRunUpdateTimer) clearTimeout(workflowRunUpdateTimer)
    workflowRunUpdateTimer = setTimeout(() => {
        workflowRunUpdateTimer = null
        store.state.sessionListVersion++
    }, 300)
})

// 原生页签的用法示例：任务页跟着"项目可能变了"刷新，只在它开着的时候取数。
// 其它页签需要同样的行为时，照抄这一句即可（总面对内部插件和内嵌应用是同一个）。
useDataRefresh(['project'], () => {
    const current = isWideScreen.value ? leftTab.value : activeTab.value
    if (current === 'tasks') void loadTasks()
})

// 应用内完成通知：会话/任务/仓库事件到达时，若用户当前未在查看该会话，
// 入队弹出一张纯通知卡片（标题 + 单行摘要 + 跳转 + 关闭，5 秒自动消失）。
//
// 事件覆盖与浏览器/桌面系统通知**完全对齐**（见 useGlobalEvents 的
// showEventBrowserNotification），使同一事件在页面聚焦与失焦时都有一致的提醒：
//   session_update  completed / cancelled / card_pending
//   task_update     running / completed / failed / cancelled
//   forge_event     opened / closed / merged / reopened / commented / pipeline_done
//   app_notification  托管应用写的一条通知（标题与正文由应用提供）
// 唯一不对齐的是焦点条件——系统通知要求页面失焦才弹，而应用内卡片保留
// 「用户没在看该会话就弹」。否则两者场景完全重合，卡片就失去存在意义了。
//
// 关键：重放事件（fetchPendingEvents 断线补偿 / WS 重连 replay buffer）必须跳过。
// 页面刷新时 lastSeenEventId 内存游标为空，useGlobalEvents 会跳过历史事件，
// 但服务端 replay buffer 里的旧事件仍会通过 WS 重放送达——那些是补发的历史，
// 不是实时发生，绝不能再弹。
const completionPopover = useCompletionPopover()

/** 各事件类型允许弹通知的状态集合。不在集合内的一律忽略。 */
const SESSION_NOTIFY_STATUSES = ['completed', 'cancelled', 'card_pending']
const TASK_NOTIFY_STATUSES = ['running', 'completed', 'failed', 'cancelled']

/**
 * 会话/任务状态 → 事件类型标识（chip 文案 + 语义配色）。
 *
 * 文案复用 `chat.push.*`——系统通知的标题用的就是这一组，同一事件在两处
 * 必须叫同一个名字。配色只有成功/失败/中断/进行中四档，不随主题漂移。
 */
const SESSION_STATUS_META: Record<string, { label: string; tone: 'success' | 'danger' | 'warning' | 'info' }> = {
    completed: { label: 'chat.push.sessionCompleted', tone: 'success' },
    cancelled: { label: 'chat.push.sessionCancelled', tone: 'warning' },
    card_pending: { label: 'chat.push.actionRequired', tone: 'info' },
}
const TASK_STATUS_META: Record<string, { label: string; tone: 'success' | 'danger' | 'warning' | 'info' }> = {
    running: { label: 'chat.push.taskStarted', tone: 'info' },
    completed: { label: 'chat.push.taskCompleted', tone: 'success' },
    failed: { label: 'chat.push.taskFailed', tone: 'danger' },
    cancelled: { label: 'chat.push.taskCancelled', tone: 'warning' },
}

/**
 * Build the deep-link target for a forge completion card / system notification.
 *
 * The opaque read key is built by forgeTargetItemKey so its shape cannot drift
 * from the Go side's forge.ItemKey: an issue/PR key is "<type>/<number>", a
 * pipeline's is "pipeline/run:<id>" (its number is always 0).
 *
 * Returns undefined when the event carries no usable item type — the card then
 * only raises the forge panel, which is the pre-deep-link behaviour.
 */
function forgeTargetFromEvent(
    ev: ForgeEventIdentity,
    data: NonNullable<ServerEventData>,
    projectPath: string | undefined,
    num: number | undefined,
): ForgeTarget | undefined {
    const type = ev.item_type || data.item?.type
    if (type !== 'issue' && type !== 'pr' && type !== 'pipeline') return undefined
    const number = num || 0
    const runId = ev.run_id || 0
    return {
        projectPath: projectPath || undefined,
        type,
        number,
        runId,
        itemKey: forgeTargetItemKey(type, number, runId),
    }
}

function handleCompletionEvent(event: string, data: ServerEventData, skipReplay = false) {
    if (!data) return
    // 重放阶段（页面刷新/断线重连补发的历史）不弹：
    // isReplayingEvents 在 fetchPendingEvents 与 WS replay 窗口期间为 true。
    if (skipReplay && isReplayingEvents.value) return
    // 应用内通知开关（本地设置，默认开）：关闭后不再弹新卡片。
    // 只拦新事件——已经在屏幕上的卡片保留，等它自己关掉（用户预期：
    // 关开关不该把正在看的内容突然抽走）。提示音与系统/IM 推送各有自己的
    // 开关，不受这里影响。
    if (localConfig.inAppNotification === false) return

    if (event === 'app_notification') {
        // 托管应用写的一条提醒（/api/apps/_notify）。标题与正文都由应用给，
        // 平台原样展示——它不该替应用改写措辞。它没有会话/任务可跳，点卡片
        // 只会切到通知中心（与系统通知的点击行为一致）。
        const appTitle = String(data.title || '').trim()
        if (!appTitle) return
        const appProjectPath = data.projectPath || ''
        const appSameProject = !appProjectPath || appProjectPath === store.state.projectRoot
        const appProject = appSameProject ? '' : appProjectPath
        completionPopover.push({
            // eventId 是应用给这条通知的去重键，平台已经用它挡住了重发，
            // 所以同一次广播的 groupKey 唯一，不会被误合并成"N 条新变化"。
            groupKey: `app:${data.projectId || 0}:${data.eventId || appTitle}`,
            kind: 'app',
            kindLabel: gt('chat.popover.categoryApp'),
            eventLabel: gt('chat.popover.appNotification'),
            eventTone: 'info',
            title: appTitle,
            body: String(data.body || ''),
            projectPath: appProject,
            projectName: appProject ? baseName(appProject) : '',
        })
        return
    }

    if (event === 'forge_event') {
        // forge 事件没有会话概念，只受上面的开关门控。
        const ev = data.event
        if (!ev?.event_type) return
        const slug = [ev.owner, ev.repo].filter(Boolean).join('/')
        const kind = eventKindLabel(ev.item_type || data.item?.type || '')
        const reason = unreadReasonLabel(ev.event_type)
        // 流水线没有条目编号（syncer 以 Number 0 构建），falsy 检查天然过滤掉
        // 它——渲染 "#0" 看起来像坏引用。
        const num = ev.number || data.item?.number
        const ref = num ? ` #${num}` : ''
        // 同会话/任务：本项目不显示项目区隔带，只有事件归属别的项目时才显示
        // （forge 面板是项目作用域的，不知道它来自别的项目会点进一个没有该行
        // 的面板）。project_path 为空表示没能归属到任何项目绑定。
        const forgeSameProject = !ev.project_path || ev.project_path === store.state.projectRoot
        const forgeProjectPath = forgeSameProject ? '' : ev.project_path
        // 同仓库的事件合并成一张"N 条新变化"：一次轮询会派发整批事件，
        // 逐条排队会把队列堵死。groupKey 用仓库标识而非条目——用户关心的是
        // "这个仓库有动静"，不是每一个议题各弹一次。
        const groupKey = `forge:${slug}`
        // 条目级已读键与跳转目标由同一个 helper 构造，二者天然一致（都与后端
        // forge.ItemKey 的格式对齐）。流水线的身份是 run id（number 恒为 0），
        // 键形如 "pipeline/run:<id>"。
        const forgeTarget = forgeTargetFromEvent(ev, data, forgeProjectPath, num)
        completionPopover.push({
            groupKey,
            kind: 'forge',
            kindLabel: gt('chat.popover.categoryForge'),
            // chip 是"发生了什么"（合并请求 #42 · 已合并），标题是"在哪个仓库"。
            eventLabel: [`${kind}${ref}`.trim(), reason].filter(Boolean).join(' · '),
            // forge 六类事件统一用中性色：没有哪一类天然比另一类"更好"或
            // "更糟"（关闭一个议题不等于失败），语义配色在这里会误导。
            eventTone: 'info',
            title: slug,
            body: data.item?.title || reason,
            // 跳转目标（点击卡片时定位到具体条目，并由面板标记该条已读）。
            // 事件没带可用 item_type 时为 undefined，卡片退化为"只打开面板"。
            forgeTarget,
            projectPath: forgeProjectPath,
            projectName: forgeProjectPath ? baseName(forgeProjectPath) : '',
        })
        return
    }

    const status = data.status || ''
    if (event === 'session_update') {
        if (!SESSION_NOTIFY_STATUSES.includes(status)) return
    } else if (event === 'task_update') {
        if (!TASK_NOTIFY_STATUSES.includes(status)) return
    } else {
        return
    }

    const sessionId = data.session_id
    if (!sessionId) return
    // 聊天面板真正可见且正是当前会话时，用户正看着结果，不弹；
    // 否则（看别的 Tab、聊天面板被折叠、或事件属于其他会话）都弹。
    //
    // 判定必须走 isChatPanelVisible，而不是内联 `isWideScreen || ...`：
    // isWideScreen 是 ref，<script setup> 里不会自动解包，内联写法恒为真，
    // 会让「当前会话」的完成/审批通知在任何 tab 下都被吞掉。
    // 该 helper 还覆盖宽屏下聊天面板被折叠（display:none）的情况。
    const chatPanelVisible = isChatPanelVisible({
        isWideScreen: isWideScreen.value,
        chatCollapsed: chatCollapsed.value,
        activeTab: activeTab.value,
    })
    if (chatPanelVisible && sessionId === sessionIdentity.currentSessionId.value) return

    // 正文与系统通知用同一份纯文本：同一事件不该因为页面是否聚焦而读起来不同。
    // card_pending 的 response_preview 为空，用卡片标题代替（同系统通知）。
    const body = status === 'card_pending'
        ? (data.card_title || '')
        : (plainPreview(data) || data.session_title || '')
    // 跨项目才显示项目信息：本项目不加（用户知道自己在哪）。它回答
    // "这事不在你正看的项目里"，是点击前的关键判断依据。
    const isSameProject = !data.project_path || data.project_path === store.state.projectRoot
    const projectPath = isSameProject ? '' : (data.project_path || '')
    const projectName = projectPath ? baseName(projectPath) : ''

    if (event === 'task_update') {
        const meta = TASK_STATUS_META[status]
        if (!meta) return
        completionPopover.push({
            groupKey: `task:${data.task_id || sessionId}`,
            kind: 'task',
            kindLabel: gt('chat.popover.categoryTask'),
            eventLabel: gt(meta.label),
            eventTone: meta.tone,
            title: data.session_title || gt('chat.popover.untitledTask'),
            body,
            agentId: data.agent_id || '',
            projectPath,
            projectName,
            taskId: data.task_id,
            executionId: data.execution_id,
        })
    } else {
        const meta = SESSION_STATUS_META[status]
        if (!meta) return
        // A waiting card raised by a workflow node names that node: the click
        // must open the node's view (otherwise the run overview loads with no
        // node header). Only present on card_pending of a workflow node.
        const wn = data.workflow_node
        completionPopover.push({
            groupKey: `session:${sessionId}`,
            kind: 'session',
            kindLabel: gt('chat.popover.categorySession'),
            eventLabel: gt(meta.label),
            eventTone: meta.tone,
            title: data.session_title || gt('chat.popover.untitledSession'),
            body,
            sessionId,
            workflowNode: wn && wn.run_session_id && wn.node_id
                ? {
                    runSessionId: wn.run_session_id,
                    nodeId: wn.node_id,
                    nodeName: wn.node_name || '',
                    execId: wn.exec_id || '',
                    sessionId: wn.session_id || '',
                }
                : undefined,
            agentId: data.agent_id || '',
            projectPath,
            projectName,
        })
    }
}
const removeCompletionHandler = onEvent((event, data) => {
    handleCompletionEvent(event, data, true)
})

// WS reconnect: refresh all state that may have changed while disconnected.
// WS reconnect is the sole state-sync trigger — foreground no longer pulls data
// (in browser mode WS stays alive and state is already live; only a real
// disconnect→reconnect can make state stale).
const handleReconnect = () => {
    if (!isAuthenticated.value) return
    // A reconnect re-syncs everything at once (project, files, sessions, tasks,
    // terminal, preview). That burst is a plausible stall source, so leave a
    // mark: a report right after it names the trigger.
    jankMark('ws:reconnect:resync')
    // Re-establish project cookie — server restart invalidates the session
    // cookie, and without it all /api/dir, /api/file, /api/ai/chat calls
    // return 403 (requireProject: "project cookie is empty").
    //
    // The forge badge is re-derived in the same chain: it is project-scoped, so
    // it needs the cookie this call writes. Unlike the other refreshes below,
    // it has NO other reconnect trigger — forge events are neither persisted for
    // offline replay (IsNotifiableEvent) nor re-applied from the WS replay
    // buffer (useGlobalEvents skips `replayed` forge events), and Android
    // disconnects the WS while backgrounded. So an event missed while away
    // leaves the header's "mark all read" button disabled next to unread rows.
    store.loadProject().then(() => refreshForgeUnread()).catch(() => {})
    store.loadFiles(store.state.currentDir, false, 0, true)
    store.loadGitBranch()
    loadSessionsOnce()
    // 工作流运行状态的提示事件（workflow_run_update）不落库、不重放，断线期间
    // 漏掉的要靠这一次全量重拉补齐——列表接口自己带运行状态（行上的
    // workflowRun），bump 版本号即可让两条列表都重拉。
    store.state.sessionListVersion++
    loadTasks()
    loadTerminalStatus()
    if (store.state.currentFile?.path) {
        refreshCurrentFile()
    }
}

// Edge swipe back gesture detection (right-edge-left-swipe → go back)
useEdgeSwipeBack()

// Android hardware back button / predictive back gesture / web edge swipe →
// unified state machine. The flag the native side reads back must be written
// synchronously, so the decision and the navigation are kept apart here.
// (navigateBack is defined further down; the listener only runs after setup.)
const disposeAndroidBackPress = useAndroidBackPress({
    canHandle: (reason) => canHandleBack(reason),
    navigate: (reason) => navigateBack(reason),
    requestExitConfirm,
    showExitHint: () => toast.show(t('toast.swipeAgainToExit'), { icon: 'hand', type: 'info', duration: 2000 }),
})
// F5 reloads the page unless the terminal (forwards F5 to the TUI) or the file
// manager (refreshes its listing) already claimed the key. See the composable
// for why the check is deferred rather than read synchronously.
useF5Reload()
window.addEventListener('clawbench-reconnect', handleReconnect)
const terminalRequestedCwd = ref<string | null>(null)
// A command handed to the terminal panel by the chat panel (the auth_required
// banner's "run in terminal" action). Cleared by the panel once it has sent it.
const terminalPendingCommand = ref<string | null>(null)
// A serial mapping the port-mapping panel asked to open as a terminal tab.
// Cleared by the terminal panel once it has handled it (serial-handled).
const terminalPendingSerial = ref<{ localPort: number; name?: string } | null>(null)

// Terminal keyboard height for detecting when soft keyboard is open in terminal tab.
// Detection is driven by useTerminalViewport (the terminal container
// ResizeObserver), which writes this singleton — reliable on Android WebViews
// that don't dispatch window/viewport resize events. App.vue only reads it here.
const terminalActive = computed(() => activeTab.value === 'terminal')
const { keyboardHeight: terminalKeyboardHeight, isAdjustResize: terminalIsAdjustResize, noteFullScreenHeight: seedFullHeight } = useTerminalKeyboard()
// Seed the full-screen innerHeight baseline here: at app startup no soft keyboard
// is open yet, so innerHeight is the true full height. This fixes the Android case
// where the terminal's keyboard auto-opens before detection ever sees a full
// (keyboard-closed) innerHeight — otherwise fullScreenHeight would latch onto the
// shrunk value and the Dock would only hide after the keyboard is toggled once.
if (window.innerHeight > 0) seedFullHeight(window.innerHeight)
const terminalKeyboardActive = computed(() => terminalActive.value && terminalKeyboardHeight.value > 0)
// In PWA standalone / iOS (no adjustResize), position:fixed app-container doesn't
// auto-shrink when keyboard opens. We must compensate with CSS bottom shrink,
// same as the chat-keyboard-open mechanism. On Android native (adjustResize),
// innerHeight shrinks so the fixed container auto-adjusts — no CSS needed.
const terminalKeyboardNeedsShrink = computed(() => terminalKeyboardActive.value && !terminalIsAdjustResize.value)

// Chat keyboard — on iOS WKWebView there's no adjustResize, so we detect
// keyboard via visualViewport and compensate in the web layer.
const { chatKeyboardHeight } = useChatKeyboard()
const chatKeyboardActive = computed(() => chatActive.value === 'chat' && chatKeyboardHeight.value > 0)

// Global soft keyboard state — hides the bottom dock while ANY editable is
// focused (not just the chat input / terminal). Installed here because it owns
// the dock's visibility; App.vue is never unmounted in practice, but the
// teardown keeps the composable safe to unit test and hot-reload.
const { isSoftKeyboardOpen, install: installSoftKeyboard, uninstall: uninstallSoftKeyboard } = useSoftKeyboard()
onMounted(() => installOverlayScopeTracker())
onMounted(() => installSoftKeyboard())
// The mail unread poller is a plugin background resource now; useDockLifecycle
// starts/stops it with mail's visibility and server-feature availability.
onUnmounted(() => uninstallSoftKeyboard())

// The selection toolbar needs the keyboard's SIZE (not just whether it is open)
// to keep itself inside the visible region: fixed offsets are measured from the
// layout viewport, which a mobile browser does not shrink for the keyboard.
// Installed app-wide because the bar is global.
const { install: installVisualViewportInset, uninstall: uninstallVisualViewportInset } = useVisualViewportInset()
onMounted(() => installVisualViewportInset())
onUnmounted(() => uninstallVisualViewportInset())

/**
 * Install the Android native-selection-menu bridge.
 *
 * The native side (ClawBenchWebView → MainActivity.dispatchSelectionAction)
 * calls `window.__clawbenchSelectionAction('quote'|'comment')` when the user
 * taps one of our items in the system text-selection menu. This is the JS end
 * of that contract.
 *
 * Mirrors the existing global-callback pattern (window.__clawbenchAppResume in
 * useAppForeground.ts): assigned once, guarded by a module flag, never removed
 * (App never unmounts).
 *
 * Returns false when the name was already taken, so the caller can log rather
 * than silently shadow another instance.
 */
let quoteSelectionBridgeInstalled = false
function installQuoteSelectionBridge(
  qq: ReturnType<typeof useQuoteQuestion>,
): boolean {
  if (quoteSelectionBridgeInstalled) return false
  const w = window as unknown as {
    __clawbenchSelectionAction?: (action: string) => void
  }
  w.__clawbenchSelectionAction = (action: string) => qq.handleNativeSelectionAction(action)
  getNative()?.enableSelectionTranslation?.()
  quoteSelectionBridgeInstalled = true
  return true
}

const quoteQuestion = useQuoteQuestion()

// One-call surface for panels that put something into the chat. The bridge
// cannot reveal the chat pane itself (that is a tab switch only App owns), so
// the handler is injected here once. Same pattern as `setOpenSessionHandler`.
const chatBridge = useChatBridge()
setChatRevealHandler(() => switchTab('chat'))

// Quote bar commits. The bar emits `(text, { pickTarget })`; `pickTarget` is
// set by the long-press gesture ("send this to another conversation"), so it
// must be forwarded rather than dropped — dropping it would make every commit
// target the active session and leave cross-session delivery unreachable.
function onQuoteBarAdd(note: string, opts?: { pickTarget?: boolean }) {
  quoteQuestion.addToConversation(note, opts)
}
function onQuoteBarSend(text: string, opts?: { pickTarget?: boolean }) {
  quoteQuestion.sendMessage(text, opts)
}

/**
 * 桌面端点「翻译」：走和手机端同一个底部弹窗（TranslateSheet）。
 *
 * 译文不再长在工具条里 —— 工具条长高一截会连带把位置算乱。这里的做法是塞上
 * 选区文字，弹窗一打开就自己发请求；清掉文字就关闭。先收起工具条，同一段
 * 选区在下一趟检查里会被认出来并跳过，不会把条又弹回来。
 */
function onQuoteBarTranslate(text: string) {
  quoteQuestion.nativeTranslateScopeTarget.value = getLastOverlayScopeTarget()
  quoteQuestion.nativeTranslateText.value = text
  quoteQuestion.hideBar()
}
// Android's own text-selection menu (see ClawBenchWebView.java) calls this when
// the user taps 引用 / 评论. Installed here rather than inside the composable so
// the composable stays free of window globals; guarded by a module-level flag
// because setup can run again (HMR) and a second assignment would be harmless
// but the flag documents that exactly one instance owns the name.
if (!installQuoteSelectionBridge(quoteQuestion)) {
  appLog.w('App', 'quote selection bridge already installed')
}
// "Add and open" needs to reveal the chat panel, which is a tab switch only
// App owns — switchSession alone would change the session behind another tab.
setOpenSessionHandler((sessionId) => {
  // Wide screen: `switchTab('chat')` RETURNS EARLY (chat is not a left-column
  // tab), so it does NOT reveal a chat column the user has hidden. Without this
  // the session would switch behind the still-hidden panel and "add and open"
  // would look identical to a plain add — the two actions must not converge.
  if (isWideScreen.value && chatCollapsed.value) setChatCollapsed(false)
  switchTab('chat')
  handleSessionSelect(sessionId)
})
const { pickerOpen: sessionPickerOpen, pickerScopeTarget } = usePendingTarget()
// `deliver` (a payload is waiting) vs `choose` (naming a destination for a
// draft still being composed). The picker uses it to drop the "add and open"
// arrow, which has no meaning when nothing is being delivered.
const pickerIntent = usePickerIntent()

// Root-level transient overlays are outside any TabPanel's provide scope, so
// real tab switches dismiss them explicitly (called from `switchTab`, for both
// the narrow `activeTab` branch and the wide `leftTab` branch). Keep this out
// of a `currentPanelTab` watcher: layout transitions (narrow↔wide) change that
// computed without the user leaving the surface they were on. Root prompts that
// intentionally span tabs (project dialog, upgrade prompt, meeting stage) are
// deliberately not in this list. QuoteQuestionBar is also left alone: it is
// pinned while composing a comment and closes itself on outside pointerdown.
function closeTranslateSheet() {
  quoteQuestion.nativeTranslateText.value = ''
  quoteQuestion.nativeTranslateScopeTarget.value = null
}
function dismissRootTransientOverlays() {
  cancelTarget()
  quoteQuestion.nativeTranslateText.value = ''
  quoteQuestion.nativeTranslateScopeTarget.value = null
  closeInertPathPicker()
  closeCommitDetailPopover()
}
const sessionDrawerRef = ref<InstanceType<typeof SessionDrawer> | null>(null)
const sessionSidebarRef = ref<InstanceType<typeof SessionSidebar> | null>(null)
const chatPanelContentRef = ref<InstanceType<typeof ChatPanelContent> | null>(null)

// Register the group-roster refresher. App.vue owns the single
// useGroupMembers instance (the chat header and the settings sheet both read
// it), so consumers that need to force a reload after writing member data —
// e.g. fork, whose members' avatars are generated asynchronously AFTER the
// session switch — reach it through this hook rather than owning a second
// instance. Same pattern as registerSessionDrawerRef below.
registerGroupRosterRefresh(refreshGroupMembers)

// Register SessionDrawer ref so identity.openAgentSelector() works
watch(sessionDrawerRef, (ref) => {
  if (ref) registerSessionDrawerRef(ref)
}, { immediate: true })

// Bridge: add new sessions to the sidebar once its ref is available
watch(sessionSidebarRef, (ref) => {
  if (ref) {
    sessionSidebar.registerAddSessionLocally((s) => ref.addSessionLocally(s))
  }
}, { immediate: true })

// Register identity actions (switchSession, createSession, etc.)
// These will be overwritten by ChatPanelContent when it mounts, but
// openAgentSelector is NOT registered here — it's handled via
// registerSessionDrawerRef above, which is independent.

function handleSessionSelect(sessionId: string, _backend?: string, projectPath?: string) {
  // Cross-project selection: the session belongs to another project, so switch
  // projects first (hotSwitchProject's Phase 7 opens the session once the new
  // project's identity is ready). Must run BEFORE the already-active guard —
  // the guard compares session ids only, and a same-id session cannot exist in
  // another project (chat_sessions.id is a global PRIMARY KEY).
  if (projectPath && projectPath !== store.state.projectRoot) {
    sessionIdentity.sessionDrawer.close()
    hotSwitchProject(projectPath, sessionId).catch(() => {
      appLog.w(TAG, 'cross-project session switch failed')
    })
    return
  }
  // Selecting the ALREADY-ACTIVE session must be a no-op for the message list.
  // Without this guard, an Enter keypress anywhere outside the chat input
  // (document-level list navigation in SessionSidebar falls back to item 0,
  // which is usually the current session) re-runs the full switchSession →
  // clear messages → reloadHistory cycle, flashing/reloading the whole list.
  if (sessionId && sessionId === sessionIdentity.currentSessionId.value) {
    sessionIdentity.sessionDrawer.close()
    return
  }
  sessionIdentity.switchSession(sessionId)
  sessionIdentity.sessionDrawer.close()
}

async function handleSessionCreate(agentId: string) {
  await sessionIdentity.createSession(agentId)
  const id = sessionIdentity.currentSessionId.value
  if (!id) return
  const session = {
    id,
    title: sessionIdentity.currentSessionTitle.value || '',
    backend: sessionIdentity.currentBackend.value || '',
    agentId: sessionIdentity.currentAgentId.value || '',
    model: sessionIdentity.currentModelName.value || '',
    // createdAt drives pagination cursors (backend orders by created_at), so it
    // must be present — otherwise the locally-added row becomes the last item
    // and loadMore would send `cursor=undefined`.
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
    unreadCount: 0,
  }
  // If drawer is still open, add the new session to the local list
  if (sessionDrawerRef.value && sessionIdentity.sessionDrawer.isOpen.value) {
    sessionDrawerRef.value.addSessionLocally(session)
  }
  sessionSidebar.addSessionLocally(session)
  sessionIdentity.sessionDrawer.close()
}

/** 抽屉里选「新建流程」：打开工作流页签，并让它直接弹出模板选择。 */
function handleWorkflowCreate() {
  showDockTab('workflow')
  requestNewWorkflow()
}

// handleGroupCreate creates a group with the chosen host and members in one
// call (design #25) and switches into it. The group then appears in the
// session list like any other session.
//
// The host is OPTIONAL (design §13.1): when none is picked the group is created
// in FREE mode (no host; participants relay via @-mentions). A free group needs
// at least two members.
async function handleGroupCreate(payload: { hostId: string; memberIds: string[] }) {
  const { createGroup, generateMemberAvatars } = await import('@/composables/useGroupChat')
  const hostAgentId = payload?.hostId ?? ''
  const memberAgentIds = payload?.memberIds ?? []
  if (memberAgentIds.length === 0) return
  if (hostAgentId && !memberAgentIds.includes(hostAgentId)) return
  if (!hostAgentId && memberAgentIds.length < 2) return
  try {
    const { groupId } = await createGroup(hostAgentId, memberAgentIds)
    if (!groupId) return
    // Backfill avatars for the freshly created members (all of them lack one).
    // Avatars are non-critical, so generation runs in the background and must
    // not block entering the group. When it finishes we refresh the roster:
    // the group view fetches members on entry, BEFORE generation completes, so
    // without this second fetch the fallback icons would stick until a session
    // switch happens to reload the roster.
    void generateMemberAvatars(groupId)
      .then(() => {
        if (sessionIdentity.currentSessionId.value === groupId) refreshGroupMembers(groupId)
      })
      .catch(e => appLog.w('Group', 'member avatar generation failed', e))
    await sessionIdentity.switchSession(groupId)
    const session = {
      id: groupId,
      title: '',
      backend: '',
      agentId: hostAgentId || memberAgentIds[0],
      model: '',
      createdAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
      unreadCount: 0,
    }
    sessionSidebar.addSessionLocally(session)
    sessionIdentity.sessionDrawer.close()
  } catch (e) {
    appLog.w('App', `create group failed: ${String(e)}`)
  }
}

function handleDrawerPin() {
  sessionIdentity.sessionDrawer.close()
  sessionSidebar.pinToSidebar()
}

function handleSessionArchive(sessionId: string, backend?: string) {
  sessionIdentity.archiveSession(sessionId, backend)
}

function handleSessionDestroy(sessionId: string) {
  sessionIdentity.destroySession(sessionId)
}

// ── ACP Session Resume ──
const acpSessionDrawer = useTabDrawer('chat')

// ── Session Search ──
const sessionSearchDrawer = useTabDrawer('chat', { autoRestore: false })
const searchConfirmDialog = useDialog()

function handleOpenFromSearch(session: SessionSearchResult, messageId?: number) {
  if (!session?.session_id) return
  sessionSearchDrawer.close()
  // A search hit carries the DB row id of the message it matched. Park it as a
  // pending navigation BEFORE opening the session: the chat panel consumes it
  // once that session's messages are on screen (same channel the quote jump and
  // notification deep links use), so the target is scrolled to and flashed
  // instead of the reader landing at the bottom with no idea where the match is.
  if (messageId) setPendingMessageNavigation(session.session_id, messageId, 'search')
  // The already-active guard in handleSessionSelect short-circuits a same-id
  // selection (it exists to stop list navigation from reloading the current
  // session). A search hit for the CURRENT session must still be honoured, so
  // that case is routed around it — the chat panel picks the pending
  // navigation up on its own. The session-list drawer still has to close:
  // handleSessionSelect is otherwise the only place that does it, and on mobile
  // it sits UNDER the search sheet, so the user would be left looking at the
  // list while the jump happens in the chat panel behind it.
  if (session.session_id === sessionIdentity.currentSessionId.value) {
    sessionIdentity.sessionDrawer.close()
    return
  }
  // 工作流节点会话（隐藏行，session_type='workflow_node'）：它不是普通会话，
  // 切过去会被当成单聊（看不见节点视图，历史也是空的）。它属于某条运行里的
  // 某次节点执行，所以改成：打开那条运行会话 + 请聊天面板进那个节点的视图。
  // 命中消息的跳转已在上面按节点会话 id 挂好，节点视图打开后消费。
  if (session.session_type === 'workflow_node' && session.workflow_target?.run_session_id) {
    const target = session.workflow_target
    requestOpenWorkflowNode({
      sessionId: target.run_session_id,
      nodeId: target.node_id,
      name: target.node_name || target.node_id,
      execId: target.exec_id || '',
    })
    if (target.run_archived) {
      sessionIdentity.switchSession(target.run_session_id, undefined, { includeArchived: true })
      sessionIdentity.sessionDrawer.close()
      switchTab('chat')
      return
    }
    handleSessionSelect(target.run_session_id, session.backend, session.project_path || undefined)
    return
  }
  // 归档会话：进只读壳（GET /api/ai/chat?include_archived=1），不恢复、不占
  // 会话名额。恢复是只读壳里（或检索页的「恢复会话」）的另一个动作。
  if (session.archived) {
    // Cross-project archived hit (issue #883): the project cookie must move
    // first, then the read-only shell opens the target — carrying
    // includeArchived through the pending jump so the very first history load
    // uses include_archived=1.
    if (session.project_path && session.project_path !== store.state.projectRoot) {
      sessionIdentity.sessionDrawer.close()
      hotSwitchProject(session.project_path, session.session_id, null, true).catch(() => {
        appLog.w(TAG, 'cross-project archived session switch failed')
      })
      return
    }
    sessionIdentity.switchSession(session.session_id, undefined, { includeArchived: true })
    sessionIdentity.sessionDrawer.close()
    switchTab('chat')
    return
  }
  // The owning project rides along: handleSessionSelect switches projects first
  // when it differs from the current one (cross-project search hit, issue #883).
  handleSessionSelect(session.session_id, session.backend, session.project_path || undefined)
}

async function handleRenameSession() {
  const sid = sessionIdentity.currentSessionId.value
  if (!sid) return
  const current = sessionIdentity.currentSessionTitle.value || ''
  const newTitle = await searchConfirmDialog.prompt(
    gt('chat.sessionRename.prompt'),
    {
      scopeTarget: rightPaneEl.value,
      title: gt('chat.sessionRename.title'),
      value: current,
      placeholder: gt('chat.sessionRename.placeholder'),
      confirmText: gt('common.confirm'),
      cancelText: gt('common.cancel'),
      ...buildRenameGenerateOptions(sid),
    }
  )
  if (newTitle === null || newTitle.trim() === '' || newTitle === current) return
  const ok = await sessionIdentity.renameSession(newTitle.trim())
  if (ok) {
    toast.show(gt('chat.sessionRename.success'), { icon: 'success', type: 'success', duration: 2000 })
  } else {
    toast.show(gt('chat.sessionRename.failed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

async function handleResumeFromSearch(session: SessionSearchResult) {
  if (!session?.session_id) return
  const title = session.session_title || gt('sessionSearch.untitledSession')
  const confirmed = await searchConfirmDialog.confirm(
    gt('sessionSearch.resumeConfirm', { title }),
    { scopeTarget: rightPaneEl.value, title: gt('sessionSearch.resume'), confirmText: gt('common.confirm') }
  )
  if (!confirmed) return
  try {
    const resp = await fetch('/api/ai/session/resume', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ session_id: session.session_id, project_path: session.project_path || undefined }),
    })
    if (!resp.ok) {
      const data = await resp.json().catch(() => ({}))
      if (resp.status === 403) {
        toast.show(gt('sessionSearch.resumeProjectMismatch'), { icon: 'warning', type: 'error' })
      } else {
        toast.show(data.error || gt('sessionSearch.resumeFailed'), { icon: 'warning', type: 'error' })
      }
      return
    }
    sessionSearchDrawer.close()
    handleSessionSelect(session.session_id, session.backend, session.project_path || undefined)
  } catch {
    toast.show(gt('sessionSearch.resumeFailed'), { icon: 'warning', type: 'error' })
  }
}

async function handleDestroyFromSearch(session: SessionSearchResult) {
  if (!session?.session_id) return
  const title = session.session_title || gt('sessionSearch.untitledSession')
  const confirmed = await searchConfirmDialog.confirm(
    gt('sessionSearch.destroyConfirm', { title }),
    {
      scopeTarget: rightPaneEl.value,
      title: gt('sessionSearch.destroy'),
      confirmText: gt('common.confirm'),
    }
  )
  if (!confirmed) return
  sessionSearchDrawer.close()
  sessionIdentity.destroySession(session.session_id)
}

async function handleAcpSessionSelect(sessionId: string) {
  await sessionIdentity.switchSession(sessionId)
  acpSessionDrawer.close()
}

function handleOpenAcpSessionsFromSearch() {
  sessionSearchDrawer.close()
  acpSessionDrawer.open()
}

/** Register global DOM event listeners (idempotent — safe to call multiple times). */
function handleNativeError(event: Event) {
  const detail = (event as CustomEvent<{ message?: string }>).detail
  if (typeof detail?.message === 'string') {
    toast.show(detail.message.slice(0, 240), { icon: 'warning', type: 'error' })
  }
}

function handleNativeShareImport(event: Event) {
  const detail = (event as CustomEvent<unknown>).detail
  // HarmonyOS hands over the whole result in the event. Android only rings the
  // bell: its payload waits behind a bridge call so a share that arrived before
  // the page was ready still survives (see pullPendingShareImport).
  if (detail == null) {
    void pullPendingShareImport()
    return
  }
  applyNativeShareDetail(detail)
}

/** Attach what a native shell imported, or explain why it could not. */
function applyNativeShareDetail(detail: unknown) {
  const result = nativeShareTargetResult(detail, store.state.projectRoot)
  if (!result) {
    // The shell uploaded the files but they belong to another project (the
    // project changed between the share and the app becoming ready). Silence
    // here reads as "the share failed" even though the files are on disk.
    if (nativeShareTargetSavedElsewhere(detail, store.state.projectRoot)) {
      toast.show(t('chat.attach.shareTargetSavedElsewhere'), { icon: 'attach', type: 'info', duration: 3000 })
    }
    return
  }
  const { toastKey, toastParams, variant } = stageShareTargetResult(result, path => addAttachedFile(path, false))
  toast.show(t(toastKey, toastParams), { icon: variant.icon, type: variant.type, duration: variant.duration })
}

/**
 * Take a share the native shell stored before this page could accept it.
 *
 * The shell keeps it until someone asks (cold start lands on the login page or
 * the splash, where no listener exists). Pulling is only safe once the project
 * is known — the payload is validated against it — and the bridge clears the
 * value on read, so one share is attached exactly once.
 */
async function pullPendingShareImport() {
  if (!isAppMode.value || !store.state.projectRoot) return
  const native = getNative()
  if (!native?.getPendingShareImport) return
  try {
    const raw = await native.getPendingShareImport()
    if (!raw) return
    applyNativeShareDetail(JSON.parse(raw))
  } catch (err) {
    appLog.w(TAG, 'failed to pull the pending native share import', err)
  }
}

let appEventListenersRegistered = false

/** Theme changed somewhere else (settings drawer): repaint the shell and let
 *  native chrome follow. */
async function handleAppThemeChange(e: Event) {
  const resolved = (e as CustomEvent<string>).detail
  applyThemeAttributes(resolved)
  theme.value = resolved
  // Recompute the wallpaper scrim strength for the new light/dark base.
  applyWallpaperScrim(isDarkTheme(resolved))
  // Notify native app to update status bar/nav bar/floating window colors
  const palette = buildThemePalette(resolved)
  getNative()?.setTheme?.(resolved, palette.bg, palette.text, palette.textSecondary, palette.accent)
  const { initMermaid, reRenderMermaid } = await import('./utils/mermaid.ts')
  await initMermaid()
  await reRenderMermaid()
}

async function handleAppFontChange() {
  // If a self-hosted bundled font was just selected, wait for its file so
  // the re-rendered mermaid SVG text is measured with the real font.
  await ensureSelectedBundledFontsLoaded()
  // Re-render mermaid diagrams so their SVG text picks up the new font.
  // (Other text follows --font-ui/--font-mono CSS vars automatically.)
  const { initMermaid, reRenderMermaid } = await import('./utils/mermaid.ts')
  await initMermaid()
  await reRenderMermaid()
}

function handleAppShowHiddenChange(e: Event) {
  showHidden.value = (e as CustomEvent<boolean>).detail
}

function handleAppSortChange(e: Event) {
  const detail = (e as CustomEvent<{ field?: string; dir?: string }>).detail
  if (detail.field !== undefined) sortField.value = detail.field
  if (detail.dir !== undefined) sortDir.value = detail.dir
}

/** Attach the global DOM listeners. Idempotent for the lifetime of one
 *  instance; `unregisterAppEventListeners` resets the guard so a remounted app
 *  registers again (a module-level "already registered" flag outlives the
 *  component that registered, and the second instance would then run with the
 *  first one's closures — pointing at unmounted state). */
function registerAppEventListeners() {
  if (appEventListenersRegistered) return
  appEventListenersRegistered = true
  window.addEventListener('clawbench-native-error', handleNativeError)
  window.addEventListener('clawbench-share-imported', handleNativeShareImport)
  window.addEventListener('open-file-manager', handleOpenFileManager)
  window.addEventListener('open-file-overlay', handleOpenFileOverlay)
  window.addEventListener('open-directory-from-context', handleOpenDirectoryFromEvent)
  window.addEventListener('close-file-overlay', handleOverlayClose)
  window.addEventListener('open-port-forward-settings', handleOpenPortForwardSettings)
  window.addEventListener('clawbench-open-terminal-serial', handleOpenTerminalSerial)
  window.addEventListener('navigate-to-commit', handleNavigateToCommit)
  window.addEventListener('attach-to-chat', playQuoteEmitAnimation)
  window.addEventListener('clawbench-open-session', handleOpenSession)
  window.addEventListener('clawbench-open-task', handleOpenTask)
  window.addEventListener('clawbench-open-usage-meter', handleOpenUsageMeter)
  // Deep links DECLARED BY PLUGINS (forge today). The host supplies the
  // navigation primitives; the handler — including its order — lives in the
  // plugin, so a new one never touches this file.
  uninstallPluginDeeplinks = installPluginDeeplinks({
    switchTab: (id) => switchTab(id),
    // One argument on purpose: a deep link names a project, not a session.
    hotSwitchProject: (path) => hotSwitchProject(path),
    tabBlocked: (id) => tabBlocked(id),
    recordNotificationOrigin: (detail) =>
      recordNotificationOrigin(detail as { fromNotificationCenter?: boolean } | undefined),
    currentProject: () => store.state.projectRoot,
  })
  window.addEventListener('clawbench-session-title-update', handleSessionTitleUpdate)
  window.addEventListener('clawbench-session-removed', handleSessionRemoved)
  document.addEventListener('click', handleOverflowOutsideClick)
  window.addEventListener('clawbench-theme-change', handleAppThemeChange)
  window.addEventListener('clawbench-font-change', handleAppFontChange)
  window.addEventListener('clawbench-showhidden-change', handleAppShowHiddenChange)
  window.addEventListener('clawbench-sort-change', handleAppSortChange)
  // Follow the system light/dark preference while the theme is 'auto'.
  // Registered here (not in onMounted) because it is part of the global
  // listener set that both cold start and post-login initialization install.
  startSystemThemeWatcher()

  // Drag-end safety net for the chat drop overlay. Captured (not bubbling) so a
  // component that stops propagation on its own drop/dragend cannot hide it.
  window.addEventListener('dragend', onGlobalDragEnd, true)
  window.addEventListener('drop', onGlobalDragEnd, true)

  // Re-establish the native port forwards on every return to the foreground.
  //
  // The initial syncToNative() runs once during startup, but a forward can be
  // requested while the app is in the background (the user taps a
  // localhost-URL link in another app, the WebView is frozen, and the request
  // is queued to the page). Android 12+ then refuses the service start with
  // ForegroundServiceStartNotAllowedException, so nothing binds — and nothing
  // retries either: the service is not running, the monitor is not armed, and
  // the page's own 5s poll only asks an absent service to reconnect
  // ("reconnectTunnelAsync: BackgroundService not running", forever).
  // Resuming is exactly the moment the restriction is lifted, so re-sync here.
  //
  // Android ONLY. `isAppMode` is `isNativeApp()`, which the Electron preload
  // also reports as true — but the desktop shell's window is merely minimized,
  // the process never stopped, and its tunnel is still up. Running the full
  // sync there re-probes every forwarded port (serial `testPortReachable`, up to
  // 500ms each) on every window focus, which is the opposite of the intent.
  onAppResume(() => {
    if (!isAppMode.value || isDesktopApp.value) return
    syncToNative().catch(() => {})
  })

  // 安卓：从原生浏览器页面回来，直接落回聊天界面。
  //
  // 那边点「回到 ClawBench」/ 系统返回键回来时，用户想看的是对话——不该还停在
  // 某个左栏页签上。只有「从浏览器页面回来」这一次（light）才这么做，从别的
  // App 切回来不动（那是用户离开时的位置）。
  onAppResume(({ light }) => {
    if (!light) return
    if (!isExternalDockSurface('browser')) return
    if (isWideScreen.value) {
      // 宽屏：聊天本来就一直在右边，收起左栏把整屏还给对话。
      setLeftCollapsed(true)
      setActivePane(PANE_RIGHT)
      return
    }
    switchTab('chat')
  })

  // Tell the desktop shell the notification-click listeners above are live.
  // Until this fires, a clicked notification is deferred by the main process
  // rather than sent into a page that has no listener yet — the page's
  // did-finish-load happens well before this point (initialization awaits the
  // project load and session bootstrap first).
  getNative()?.rendererReady?.()
}

/**
 * Detach everything `registerAppEventListeners` attached — and reset its guard.
 *
 * The two halves must stay symmetrical: a listener left behind here keeps the
 * unmounted component alive (its closures write to `ref`s and call `toast` on a
 * disposed app) and fires again on the next instance's behalf, while one that is
 * never removed at all accumulates one copy per mount. `App.vue`'s guard test
 * compares the two call-site sets for exactly this reason.
 */
function unregisterAppEventListeners() {
  window.removeEventListener('clawbench-native-error', handleNativeError)
  window.removeEventListener('clawbench-share-imported', handleNativeShareImport)
  window.removeEventListener('open-file-manager', handleOpenFileManager)
  window.removeEventListener('open-file-overlay', handleOpenFileOverlay)
  window.removeEventListener('open-directory-from-context', handleOpenDirectoryFromEvent)
  window.removeEventListener('close-file-overlay', handleOverlayClose)
  window.removeEventListener('open-port-forward-settings', handleOpenPortForwardSettings)
  window.removeEventListener('clawbench-open-terminal-serial', handleOpenTerminalSerial)
  window.removeEventListener('navigate-to-commit', handleNavigateToCommit)
  window.removeEventListener('attach-to-chat', playQuoteEmitAnimation)
  window.removeEventListener('clawbench-open-session', handleOpenSession)
  window.removeEventListener('clawbench-open-task', handleOpenTask)
  window.removeEventListener('clawbench-open-usage-meter', handleOpenUsageMeter)
  uninstallPluginDeeplinks?.()
  uninstallPluginDeeplinks = null
  window.removeEventListener('clawbench-session-title-update', handleSessionTitleUpdate)
  window.removeEventListener('clawbench-session-removed', handleSessionRemoved)
  document.removeEventListener('click', handleOverflowOutsideClick)
  window.removeEventListener('clawbench-theme-change', handleAppThemeChange)
  window.removeEventListener('clawbench-font-change', handleAppFontChange)
  window.removeEventListener('clawbench-showhidden-change', handleAppShowHiddenChange)
  window.removeEventListener('clawbench-sort-change', handleAppSortChange)
  window.removeEventListener('dragend', onGlobalDragEnd, true)
  window.removeEventListener('drop', onGlobalDragEnd, true)
  // The guard is module-level, so it outlives the component: without this a
  // remounted app would skip registration entirely and run on the previous
  // instance's (unmounted) closures.
  appEventListenersRegistered = false
}

/**
 * Full app initialization: load project cookie, session identity,
 * agents, config, and register all infrastructure.
 * Must complete BEFORE isAuthenticated is set to true (which triggers
 * ChatPanelContent mount and loadHistory).
 * Returns false if a fatal error occurred (callers should not set isAuthenticated).
 *
 * Callers must route this through guardStartupWithSplash(): an exception thrown
 * here would otherwise reject the caller's async onMounted handler before it
 * reaches dismissSplash(), leaving the native splash overlay up forever.
 */
async function initializeApp() {
  // 1. Prerequisite data — must complete before UI renders
  //    loadProject sets clawbench_project cookie (needed by loadHistory).
  //    initSessionFromAPI sets session identity (needed by ChatPanelContent).
  try { await store.loadProject() } catch {
      toast.show(t('toast.projectLoadFailed'), { icon: 'warning', type: 'error', duration: 0, onClick: () => location.reload() }); return false
  }
  await sessionIdentity.initSessionFromAPI()

  // 2. Infrastructure — global events, rendering, config
  initGlobalEvents()
  // 安卓：内置浏览器页签不再出现（externalSurface），所以 AI 的浏览器命令要由
  // 主界面这条通道接住——认领这台设备、监听命令、被请开页签时打开原生页面。
  if (isExternalDockSurface('browser')) {
    stopAndroidBrowserChannel = installAndroidBrowserChannel(onEvent, openAndroidBrowserPage)
  }
  // AI 的 scan_lan_devices(where=client) 会推一条 lan_scan_command 过来：这台设备
  // 扫自己所在网段，再用 /api/proxy/lan-scan-result 交回。只有能扫的宿主才接。
  stopLanScanListener = installLanScanListener(onEvent)
  loadTasks()
  // Awaited: the welcome panel's show() below reads the server-side dismissal
  // (`welcome_dismissed`) out of this snapshot — deciding before it lands would
  // pop the panel again on a device whose sibling client already closed it.
  await loadConfig()
  // Preload custom fonts (Settings → Appearance → 自定义字体目录) so terminals,
  // the file viewer and mermaid pick up a stored custom selection on cold start.
  import('@/utils/customFonts').then(m => m.loadCustomFonts()).catch(() => {})
  registerAppEventListeners()

  // Request browser notification permission (web mode only).
  // In app mode, Android manages its own notification permission.
  if (!isAppMode.value) {
    requestNotificationPermission().catch(() => {})
  }

  // 3. Secondary data — non-blocking, can load in parallel with UI render
  loadSessionsOnce()
  if (isAppMode.value) syncToNative().catch(() => {})
  if (isAppMode.value && localConfig.logCapture) {
    try { if (getNative()?.startLogCapture) getNative()?.startLogCapture()?.catch(() => {}) } catch {}
  }
  // Arm/stand-down the HTTP log relay. The relay is disabled by default and
  // only sends /api/client-log while the "Debug Log Capture" switch is on.
  setLogCaptureEnabled(!!localConfig.logCapture)
  loadSSHInfo().catch(() => {})
  loadTerminalStatus().catch(() => {})
  store.loadGitBranch().catch(() => {})
  // Restore last browsed directory + last opened file (per-project), falling
  // back to the project root if the saved dir/file no longer exists.
  // The remembered panel may be a runtime app (`app:<id>`), and the app list is
  // project-scoped data that startup used to fetch only after `isAuthenticated`
  // flipped. Await it here instead — the call after the flip stays and joins
  // this same request — because `applyProjectPanel` below needs it to recognize
  // such an id. Without the list the id is unknown, the restore falls back to
  // 'browse', and since the result is written back, the user's choice is gone
  // for good rather than just for this start.
  // Both are independent, so fetch them together: cold start waits for the
  // slower one instead of the sum of both.
  await Promise.all([restoreProjectWorkspace(), loadHostApps()])
  // Then restore the panel this project was last on. Done as state (not via a
  // component ref) because the app subtree is not mounted yet — isAuthenticated
  // only flips after this function resolves, so the dock/file manager do not
  // exist here. `currentFile` is already populated by the restore above.
  applyProjectPanel(store.state.projectRoot)

  // Cold start lands on a session the same way a project switch does: identity
  // comes from initSessionFromAPI and the panel's first loadHistory fetches the
  // conversation, so nothing marks it read (see sessionReadGate). The gate is
  // evaluated against the layout that was just restored, so a start that lands
  // on the file manager leaves the badge alone.
  void markVisibleSessionRead(sessionIdentity.currentSessionId.value, {
    onMarked: () => { loadSessionsOnce() },
  }).catch(() => {})

  // Web Share Target: an installed PWA receives shared files as a POST to
  // /share-target, which stores them and redirects here with the paths. Runs
  // after the project cookie is set (that is what the upload was written into)
  // and before isAuthenticated flips, so the composer mounts with the cards
  // already staged instead of flashing an empty input first.
  applyShareTargetAttachments()

  // The native shell (Android) keeps a share until the app can name its
  // project; this is the first moment that is true.
  void pullPendingShareImport()

  return true
}

/**
 * Stage the files a Web Share Target POST left behind.
 *
 * The share gesture happens in another app, so the user lands here with no
 * visible action of their own — a silent success would be indistinguishable
 * from "the share did nothing". A toast states what happened in both
 * directions; the attachments themselves are visible in the composer.
 *
 * The decision table lives in utils/shareTarget (stageShareTargetResult) so it
 * can be tested without mounting App.vue.
 */
function applyShareTargetAttachments() {
  const result = consumeShareTargetResult()
  if (!result) return
  const { toastKey, toastParams, variant } = stageShareTargetResult(result, (path) => addAttachedFile(path, false))
  toast.show(t(toastKey, toastParams), { icon: variant.icon, type: variant.type, duration: variant.duration })
}

/** Report a fatal startup error to the user and to the client log relay. */
function reportStartupFailure(context: string, err: unknown) {
  appLog.e(TAG, `[${context}] app initialization failed:`, err)
  toast.show(t('toast.initFailed'), { icon: 'warning', type: 'error', duration: 0, onClick: () => location.reload() })
}

async function handleLoginSuccess() {
    // Full initialization BEFORE setting isAuthenticated — ensures
    // clawbench_project cookie, session identity, and all infrastructure
    // are ready before ChatPanelContent mounts and calls loadHistory().
    // The guard dismisses the native splash on every exit path, so a failure
    // can't strand the user on the splash overlay.
    const ok = await guardStartupWithSplash({
      initialize: initializeApp,
      dismissSplash,
      onError: (err) => reportStartupFailure('handleLoginSuccess', err),
      // Flip auth before the splash fades so the app UI is already mounted
      // behind it (the original ordering).
      onReady: () => { isAuthenticated.value = true },
    })
    if (!ok) return
    // Clean up legacy localStorage keys (no longer used)
    Object.keys(localStorage).filter(k => k.startsWith('clawbenchLastFile_') || k.startsWith('clawbenchLastDir_')).forEach(k => localStorage.removeItem(k))
    await nextTick()
    // Applies the auto-derived factor on the web/Electron paths; CSS zoom in
    // the browser, native webContents zoom in the Electron shell.
    applyEffectiveUIScale()
    applyFontConfig()
    startDockResize()
    startWideDockResize()
    // Measure dock height and set --dock-height CSS variable for fixed-position elements
    const dockWrapper = document.querySelector<HTMLElement>('.bottom-dock-wrapper')
    if (dockWrapper) {
      const updateDockHeight = () => {
        const h = dockWrapper.offsetHeight
        document.documentElement.style.setProperty('--dock-height', h ? `${h}px` : '0px')
      }
      updateDockHeight()
      const dockResizeObs = new ResizeObserver(updateDockHeight)
      dockResizeObs.observe(dockWrapper)
      onUnmounted(() => dockResizeObs.disconnect())
    }
    welcomeOverlay.value?.show()
    checkForUpgrade()
    // Same offer as the cold-start path; the composable is once-per-session,
    // so the second caller is a no-op.
    offerStartupUIScale()

    // Handle pending navigation
}

const projectDialogOpen = ref(false)
const shareLinkOpen = ref(false)
const welcomeOverlay = ref<InstanceType<typeof WelcomeOverlay> | null>(null)
const upgradePromptOverlay = ref<InstanceType<typeof UpgradePromptOverlay> | null>(null)
const upgradeDialogRef = ref<InstanceType<typeof UpgradeDialog> | null>(null)

/**
 * Offer the screen-derived UI scale, but never stack it on the first-run
 * welcome panel.
 *
 * Both are full-screen modals, and on a fresh install the welcome panel opens
 * in the same tick. The scale prompt sits at a higher z-index, so calling it
 * straight away would cover the welcome panel with a second modal before the
 * user has read the first. Wait for the welcome panel to go away instead (it
 * never opening again is fine — the next launch asks).
 */
function offerStartupUIScale() {
  const welcome = welcomeOverlay.value
  if (!welcome?.visible) {
    void maybePromptStartupUIScale()
    return
  }
  const stop = watch(() => welcome.visible, (visible) => {
    if (visible) return
    stop()
    void maybePromptStartupUIScale()
  })
}

async function checkForUpgrade() {
  const { checkForUpgradePrompt, state } = useUpgrade()
  const latestVer = await checkForUpgradePrompt()
  if (latestVer) {
    const currentVer = state.current_version
    if (upgradePromptOverlay.value && typeof (upgradePromptOverlay.value).show === 'function') {
      upgradePromptOverlay.value.show(latestVer, currentVer)
    }
  }
}

// Watch for upgrade start — auto-open UpgradeDialog to show progress
const { showProgressDialog, clearShowProgressDialog } = useUpgrade()
watch(showProgressDialog, (val) => {
  if (val && upgradeDialogRef.value && typeof (upgradeDialogRef.value).show === 'function') {
    upgradeDialogRef.value.show()
    clearShowProgressDialog()
  }
})

function handleOpenProjectDialog() {
    projectDialogOpen.value = true
}

const _rawTheme = String(localConfig.theme || 'auto')
const theme = ref(resolveThemeId(_rawTheme))

const dirEntries = computed(() => store.state.dirEntries)
const currentDir = computed(() => store.state.currentDir)
const currentFile = computed(() => store.state.currentFile)
// An unsaved Untitled buffer has no name; show the localized placeholder in the
// app header instead of an empty segment.
const currentFileNameForHeader = computed(() => (currentFile.value?.untitled ? t('file.untitled') : currentFile.value?.name))
// The view pane is a CodeMirror-rendered file (code, markdown raw/editing)
// when it's not the rendered markdown/HTML/OpenAPI preview. Such views use
// CodeMirror's built-in search; only rendered previews need the SearchDrawer.
const isCodeMirrorFileView = computed(() => {
    const f = currentFile.value
    // content === '' (new empty file) still renders CodeMirror; only
    // null/undefined (media/binary/not-loaded) excludes it.
    if (!f || typeof f.content !== 'string' || f.isExcalidraw) return false
    if (f.isImage || f.isAudio || f.isVideo || f.isPdf || f.isOffice || f.isArchive) return false
    if (f.isBinary || f.tooLarge || f.error) return false
    const ft = getFileType(f.name || '')
    if (ft.isMarkdown) {
        const editing = fileEditor.isEditing()
        return editing || markdownViewMode.value !== 'rendered'
    }
    if (ft.isHtml || f.subtype === 'openapi') {
        // Editing from the rendered preview swaps the iframe/docs for the
        // source editor, so the search UI must follow it.
        return fileEditor.isEditing() || markdownViewMode.value !== 'rendered'
    }
    // CSV/TSV render as a data table (own search box, no CodeMirror).
    if (ft.isTable) {
        return fileEditor.isEditing() || markdownViewMode.value !== 'rendered'
    }
    return true
})
// Rendered markdown preview (not CodeMirror): has an inline search bar
// instead of the SearchDrawer bottom sheet.
const isMarkdownRenderedView = computed(() => {
    const f = currentFile.value
    if (!f || typeof f.content !== 'string') return false
    const ft = getFileType(f.name || '')
    return ft.isMarkdown && markdownViewMode.value === 'rendered'
})
// Rendered HTML preview: also an inline-search surface, but its bar searches
// the preview iframe's own document (see PreviewSearchBar's `iframe` prop)
// rather than the app's. Without this branch Ctrl+F fell through to the
// SearchDrawer, which scans the file SOURCE and cannot highlight anything in
// the rendered iframe.
const isHtmlRenderedView = computed(() => {
    const f = currentFile.value
    if (!f || typeof f.content !== 'string') return false
    const ft = getFileType(f.name || '')
    // An edit session replaces the iframe with the source editor, so the
    // preview's own search bar is not on screen anymore.
    return ft.isHtml && markdownViewMode.value === 'rendered' && !fileEditor.isEditing()
})
// Rendered CSV/TSV table. It carries its own search box (the table's), so the
// header search button and Ctrl+F focus that instead of CodeMirror/the drawer.
const isTableRenderedView = computed(() => {
    const f = currentFile.value
    if (!f || typeof f.content !== 'string') return false
    const ft = getFileType(f.name || '')
    return !!ft.isTable && markdownViewMode.value === 'rendered' && !fileEditor.isEditing()
})
// PDF preview. It has no text `content` (it renders the raw file), so every
// content-based branch above excludes it; its find bar lives inside the
// preview and searches the page text layers.
const isPdfFileView = computed(() => !!currentFile.value?.isPdf)
const { entries: recentFileEntries } = useRecentFiles()
const recentFilesCount = computed(() => recentFileEntries.value.length)
const projectRoot = computed(() => store.state.projectRoot)
const homeDir = computed(() => store.state.homeDir)

const tocFile = computed(() => {
    const f = currentFile.value
    if (!f || f.isImage || f.isAudio) return null
    // PDF: pass file even without content (outline comes from pdfOutline prop)
    if (f.isPdf) return f
    if (!f.content) return null
    const ft = getFileType(f.name)
    if (ft.isImage || ft.isAudio) return null
    return f
})

// PDF TOC integration
const fileOverlayRef = ref<InstanceType<typeof FileOverlay> | null>(null)
const fileManagerRef = ref<InstanceType<typeof FileManagerContent> | null>(null)
const sessionSearchDrawerRef = ref<InstanceType<typeof SessionSearchDrawer> | null>(null)
const pdfOutline = computed(() => fileOverlayRef.value?.pdfOutline || [])
function handleJumpPdfPage(pageNum: number) {
    fileOverlayRef.value?.pdfScrollToPage(pageNum)
}

watch(() => currentFile.value, (file, prevFile) => {
    tocDrawer.close()
    detailsDrawer.close()
    searchDrawer.close()
    viewSearchActive.value = false
    markdownViewMode.value = 'rendered'
    // When the open file is closed while the user is on the file-view tab,
    // fall back to the file manager tab automatically.
    //
    // Skipped during a project switch: resetProjectState() nulls `currentFile`
    // on every switch, so this would fire unconditionally and rewrite the left
    // tab to 'browse' — destroying the tab we are about to restore. The panel is
    // restored from the target project's own record instead (issue #474).
    if (!file && prevFile && !isPanelSwitchInFlight()) {
        const currentTab = isWideScreen.value ? leftTab.value : activeTab.value
        if (currentTab === 'view') switchTab('browse')
    }
})

// The header search button highlight must track the *actual* visibility of a
// search UI. Switching between the rendered markdown preview and the
// CodeMirror view (raw / editing) unmounts the markdown search bar while the
// CodeMirror panel starts closed, so a previously-active search state would
// otherwise leave the header button stuck highlighted.
watch(
  () => [isCodeMirrorFileView.value, isMarkdownRenderedView.value, isHtmlRenderedView.value, isTableRenderedView.value, isPdfFileView.value, markdownViewMode.value],
  ([cmNow, mdNow, htmlNow, tableNow, pdfNow, _mode], [cmBefore, mdBefore, htmlBefore, tableBefore, pdfBefore, modeBefore]) => {
    // Ignore the initial run and same-view transitions (e.g. raw->edit of the
    // same CodeMirror view keeps its panel state).
    if (modeBefore === undefined) return
    if (cmNow === cmBefore && mdNow === mdBefore && htmlNow === htmlBefore && tableNow === tableBefore && pdfNow === pdfBefore) return
    viewSearchActive.value = false
    searchDrawer.close()
  },
)

function toggleHidden() {
    showHidden.value = !showHidden.value
    setSetting('showHidden', showHidden.value)
    store.loadFiles(store.state.currentDir, false, 0, true)
}

function handleToggleSort(field: string) {
    if (sortField.value === field) {
        if (sortDir.value === 'asc') {
            sortDir.value = 'desc'
        } else {
            sortField.value = null
            sortDir.value = 'asc'
        }
    } else {
        sortField.value = field
        sortDir.value = 'asc'
    }
    setSetting('sortField', sortField.value)
    setSetting('sortDir', sortDir.value)
}

const { favorites: favoriteEntries, refresh: refreshFavorites, removeFavorite: removeFavoriteEntry } = useFavorites()
/** Which of the two lists the empty view pane shows. */
const viewEmptyTab = ref<'recent' | 'favorites'>('recent')

const viewEmptyTabs = computed(() => [
  { key: 'recent', label: t('appHeader.tabRecent'), icon: Clock, attrs: { 'data-role': 'view-tab-recent' } },
  { key: 'favorites', label: t('appHeader.tabFavorites'), icon: Star, attrs: { 'data-role': 'view-tab-favorites' } },
])

function switchViewEmptyTab(tab: 'recent' | 'favorites'): void {
  viewEmptyTab.value = tab
  // Bookmarks are browser state; re-read when the tab is shown so a star made
  // in the file manager (or another tab) is there immediately.
  if (tab === 'favorites') refreshFavorites()
}
/** Newest first: the row the user just starred is the one they want on top. */
const favoriteEntryList = computed(() => [...favoriteEntries.value].reverse())

// Bookmarks live in browser storage, so a surface about to show them re-reads
// once: starring in the file manager must be visible the moment the user
// switches to this pane.
watch(leftPanelActive, (tab) => {
  if (tab === 'view') refreshFavorites()
})

/** A file bookmark opens in the viewer; a folder bookmark opens the manager on it. */
async function openFavoriteFromRecent(fav: { path: string; type: 'file' | 'dir' }): Promise<void> {
  if (fav.type === 'file') {
    await handleAppHeaderRecentFileSelect(fav.path)
    return
  }
  switchTab('browse')
  await handleNavigateDir(fav.path)
}

async function handleNavigateDir(path: string) {
    await store.navigateToDir(path)
}

// Overlay closing is expressed as (predicate, action) pairs so the back state
// machine can *ask* whether an overlay would absorb the press without closing
// it. Android needs that answer synchronously, before any navigation runs.
//
// SCOPE RULE — these are ONLY the overlays that cannot handle back themselves.
// Everything else registers itself:
//   · every BottomSheet (session drawer, agent selector, ACP sessions, file
//     search / history / details, TOC on narrow screens…) registers on open and
//     unregisters on close, in the `drawer` tier;
//   · dialogs, popup menus and the lightbox register in the `dialog` tier.
// Listing one of those here would shadow its own registration: these pairs are
// consulted first and close by array position rather than by which one is on
// top — the "swipe once does nothing, swipe twice closes both" bug.
//
// The three below are in-flow panels drawn inside a tab's content (the share
// modal is a ModalDialog but its open state lives here in App.vue, not in the
// component): they are only reachable once no drawer absorbed the press, since
// a drawer's scrim covers them. Closing one while a drawer is on top is the
// same "nothing happened" symptom, so they sit in the `inFlow` tier, BELOW the
// drawers, and are tried last.
//
// The TOC dock is wide-screen-only: on narrow screens the TOC is a BottomSheet
// (TocDrawer) and closes through its own registration, so pairing the dock with
// isWideScreen selects that branch.
const appOverlays: Array<{ id: string; open: () => boolean; close: () => void; tier: BackTier; rank?: number }> = [
  { id: 'share-link', open: () => shareLinkOpen.value, close: () => { shareLinkOpen.value = false }, tier: 'dialog' },
  // The search bar lives inside the file view, and `viewSearchActive` is not
  // cleared on a tab switch — without the visibility gate a back press on
  // another tab would dismiss a search box the user cannot see.
  { id: 'view-search', open: () => panelIsActive('view') && viewSearchActive.value, close: () => closeViewSearch(), tier: 'inFlow', rank: 2 },
  { id: 'toc-dock', open: () => isWideScreen.value && effectiveTocOpen.value, close: () => tocDockPref.close(), tier: 'inFlow', rank: 1 },
]

let unregisterAppOverlays: Array<() => void> = []

function registerAppOverlays() {
  for (const overlay of appOverlays) {
    unregisterAppOverlays.push(registerBackHandler({
      id: `app-overlay-${overlay.id}`,
      canGoBack: () => overlay.open(),
      goBack: () => overlay.close(),
      tier: overlay.tier,
      rank: overlay.rank,
    }))
  }
}

function unregisterAppOverlayHandlers() {
  for (const unregister of unregisterAppOverlays) unregister()
  unregisterAppOverlays = []
}

// 必须在 appOverlays 依赖的 ref（shareLinkOpen / viewSearchActive 等）都初始化
// 之后再登记 —— 放在 setup 前段会踩暂时性死区（TDZ）导致整个应用白屏。
registerAppOverlays()

navCoordinator = useNavigationCoordinator({
  store,
  fileNav,
  navigation,
  directoryReturn,
  browseFileSession,
  markdownViewMode,
  layout: {
    isWideScreen,
    activePane,
    activeTab,
    leftPanelActive,
    panelIsActive,
    switchTab,
    setActivePane,
    setLeftCollapsed,
  },
  fileEditor,
  viewActions: {
    scrollToLine,
    closeOverlayAndSync,
    handleOpenFileManager,
    isFileManagerMultiSelectActive: () => !!fileManagerRef.value?.multiSelectState?.active,
    // defineExpose unwraps refs/computeds, so `searchActive` is already a plain
    // boolean here — reading `.value` off it would always be falsy.
    isFileManagerSearchActive: () => !!fileManagerRef.value?.searchActive,
    closeFileManagerSearch: () => fileManagerRef.value?.closeSearch(),
    exitFileManagerMultiSelect: () => fileManagerRef.value?.exitMultiSelect(),
    // FileOverlay forwards to FileViewer, which emits 'captureScroll' — so this
    // also refreshes the module-level scroll cache for the file being left.
    requestScrollCapture: () => fileOverlayRef.value?.captureScroll?.(),
  },
  backHooks: {
    hasTopmostOverlay: canNavigateBackOverlay,
    closeTopmostOverlay: handleBackNavigationOverlay,
    canNavigateBack,
    handleBackNavigation,
  },
  i18n: { t, gt },
  toast,
})

const {
  canNavigateBackInView,
  viewBackLabel,
  navigateBack,
  canHandleBack,
  handleNavigateBack,
  handleCaptureFileScroll,
  handleOpenDirectoryFromEvent,
  handleSelectFile,
  handleBrowseSelectFile,
  handleTaskOpenFile,
  handleOverlayClose,
  handleOverlayOpenFile,
  handleAppHeaderRecentFileSelect,
  handleOpenFileOverlay,
  beginExternalJump,
  surfaceLabel,
} = navCoordinator

/**
 * The GENERIC half of the host context every plugin panel receives.
 *
 * Adding a plugin must never widen this object: anything plugin-specific lives
 * in `dockPanelExtras` below, keyed by plugin.
 */
/** Uninstaller for the plugin-declared window listeners (see onMounted). */
let uninstallPluginDeeplinks: (() => void) | null = null

/**
 * 安卓浏览器命令通道的卸载句柄（见 initializeApp 里的
 * `installAndroidBrowserChannel`）。主界面卸载时要摘掉，否则命令回调留在
 * 已经拆掉的那棵树上。
 */
let stopAndroidBrowserChannel: (() => void) | null = null

/** 局域网代扫命令的卸载句柄（见 initializeApp 的 installLanScanListener）。 */
let stopLanScanListener: (() => void) | null = null

const dockPanelHost: DockPanelHostContext = {
  get projectPath() { return store.state.projectRoot },
  get isWideScreen() { return isWideScreen.value },
  openFile: (path: string) => handleSelectFile(path),
  openSettingsCategory: (id: string) => openSettingsCategory(id),
  openTab: (id: string) => switchTab(id),
}

/**
 * Plugin-specific capabilities, keyed by plugin.
 *
 * A panel reaches only its own group (`panel.props(host, extras)`), so a new
 * plugin adds a key here instead of widening the shared interface.
 */
const dockPanelExtras: DockPanelHostExtrasContext = {
  terminal: {
    get requestedCwd() { return terminalRequestedCwd.value },
    clearCwd: () => { terminalRequestedCwd.value = null },
    get pendingCommand() { return terminalPendingCommand.value },
    clearCommand: () => { terminalPendingCommand.value = null },
    get pendingSerial() { return terminalPendingSerial.value },
    clearSerial: () => { terminalPendingSerial.value = null },
    get platformUnsupported() { return isPlatformUnsupported.value },
  },
  task: {
    openTaskFile: (path: string, lineStart?: number) => handleTaskOpenFile(path, lineStart),
  },
  meeting: {
    quote: (token: string) => { void handleMeetingQuoteButton(token) },
  },
}

/** FileHeader「设置为主题背景」：把当前图片拷进本机图库并设为背景。 */
async function handleSetAsBackground(path: string) {
    try {
        // The selection is written to this device's local config, which the
        // wallpaper watcher above picks up and repaints from — no loadConfig()
        // round-trip needed (the gallery list itself is refreshed by the
        // settings panel when it opens).
        await setWallpaperFromPath(path, setSetting)
        toast.show(t('settings.items.wallpaperSetOk'), { icon: 'image', type: 'success', duration: 2500 })
    } catch {
        toast.show(t('settings.items.wallpaperUploadFailed'), { icon: 'warning', type: 'error', duration: 4000 })
    }
}

async function handleFileHistoryBack() {
    await navigateBack('header')
}

async function handleFileHistoryForward() {
    const path = fileNav.goForward()
    const location = fileNav.currentLocation.value
    if (!path || !location) return
    if (location.viewMode) markdownViewMode.value = location.viewMode
    const ok = await store.selectFile(path)
    if (ok && location.lineStart) scrollToLine(location.lineStart, location.lineEnd, path)
}



function onOpenApp(appId: string) {
    if (!appId) return
    beginExternalJump('chat', surfaceLabel('chat'), { tab: 'chat' })
    switchTab(hostAppTabId(appId))
}

// Task cards carry a numeric task id: ContentBlocks emits summaryTaskIDs
// (taskIDs?: number[]) and blockTasks[].taskId, both numbers end-to-end from
// the backend's TaskIDs []int64. No coercion needed.
function onTaskCardClick(taskId: number) {
    // Task cards appear inside chat messages (scheduled-task-card), so this is
    // a chat→tasks jump. Record the chat origin so Back returns the user
    // straight to the conversation.
    beginExternalJump('chat', surfaceLabel('chat'), { tab: 'chat' })
    navigateToTaskSettings(taskId)
    switchTab('tasks')
}

async function handleRename({ path, name }: { path: string; name: string }) {
    try {
        await store.renameFile(path, name)
    } catch (err) {
        appLog.e(TAG, '[handleRename] error:', err)
        return
    }
    // The search result list is not derived from the browsed directory, so the
    // store's own loadFiles() reload never drops the old name from it.
    fileManagerRef.value?.refreshSearchResults()
}

async function handleDelete(path: string) {
    const wasOverlay = fileNav.overlayOpen.value
    try {
        await store.deleteFile(path)
        removeRecentFile(path)
    } catch (err) {
        appLog.e(TAG, '[handleDelete] unhandled error:', err)
    }
    // Refresh the search result list only now: the delete waits for its
    // confirmation dialog, so a refresh issued when the child emitted would
    // re-scan while the file is still there and the hit would never leave.
    fileManagerRef.value?.refreshSearchResults()
    if (wasOverlay) {
        if (fileNav.canGoBack.value) {
            const prevPath = fileNav.goBack()
            if (prevPath) {
                await store.selectFile(prevPath)
            }
        } else {
            handleOverlayClose()
        }
    }
}

async function handleBatchDelete(paths: string[]) {
    try {
        await store.deleteFiles(paths)
        for (const p of paths) removeRecentFile(p)
    } catch (err) {
        appLog.e(TAG, '[handleBatchDelete] unhandled error:', err)
    }
    fileManagerRef.value?.refreshSearchResults()
}

async function handleRefresh() {
    await refreshCurrentFile({ loadDir: true, clearOnError: true })
}

// Overflow menu state
const overflowMenuOpen = ref(false)
const overflowBtnRef = ref<HTMLElement | null>(null)
// The ONE left-dock render list: every entry, in the user's order, with the
// runtime/feature gates and the user's hidden set applied. Both docks and the
// overflow split derive from it — see dockTabs() for why it must not be
// re-derived per surface. Installed apps are orderable like tabs, so their ids
// go in through `extraIds` and they come out already interleaved.
const visibleDockTabs = computed(() =>
  dockTabs({
    hidden: hiddenDockTabs.value,
    unavailable: unavailableDockTabs.value,
    featureDisabled: featureDisabledDockTabs.value,
    order: dockTabStoredOrder.value,
    extraIds: dockHostAppEntries.value.map((a) => hostAppTabId(a.id)),
  }),
)

// Left-dock tabs rendered through the generic DockPanelHost. Browse and view
// keep their explicit panels because they are core and need the file manager's
// large prop surface; every other plugin supplies its panel in dock.ts.
//
// A plugin that declares `externalSurface()` (安卓的浏览器：入口指向原生页面)
// 不在这里挂面板——挂上就把「网页盖在页签上」那套内置浏览器又露出来了。
const genericDockTabs = computed(() =>
  DOCK_TABS.map((tab) => tab.id).filter(
    (id) => id !== 'browse' && id !== 'view' && !isExternalDockSurface(id),
  ),
)

// Responsive dock overflow — ResizeObserver drives inline promotion
const dockRef = ref<HTMLElement | null>(null)
const {
  inlineOverflowTabs,
  popupOverflowTabs,
  singleDirectTab,
  showOverflowButton,
  allInlineOverflowTabs,
  startObserving: startDockResize,
  stopObserving: stopDockResize,
} = useDockOverflow(
  () => dockRef.value,
  // 运行期应用已经并进 visibleDockTabs（和页签共用一份顺序）：溢出是按"能不能
  // 放下"算的，应用不参与这个计算就会一直挤在栏里把整条 Dock 撑出去。
  () => visibleDockTabs.value,
  // Only chat is pinned before the overflow area now; every left-column tab
  // takes part in the measured split.
  { primaryCount: 1 },
)

// Wide-screen vertical dock overflow — the SAME measured split as the bottom
// dock, on the other axis. The rail measures its own height and only promotes
// as many entries as fit; the rest move into a flyout menu. Before this the
// rail simply ran past the bottom of the window, so on a short window the last
// tabs were unreachable.
const wideDockRef = ref<HTMLElement | null>(null)
const {
  inlineOverflowTabs: wideInlineTabs,
  popupOverflowTabs: widePopupTabs,
  singleDirectTab: wideSingleDirectTab,
  showOverflowButton: wideShowOverflowButton,
  startObserving: startWideDockResize,
  stopObserving: stopWideDockResize,
} = useDockOverflow(
  () => wideDockRef.value,
  () => visibleDockTabs.value,
  // No pinned entry: the vertical rail has no chat button, so every tab takes
  // part in the measured split.
  { direction: 'vertical', primaryCount: 0 },
)

// The flyout keeps its own state: both docks stay mounted (v-show), and one
// template ref cannot point at two buttons.
const wideOverflowMenuOpen = ref(false)
const wideOverflowBtnRef = ref<HTMLElement | null>(null)

const isWideOverflowTabActive = computed(() => widePopupTabs.value.includes(leftTab.value))

const wideOverflowPopupStyle = computed<CSSProperties>(() => {
  const btn = wideOverflowBtnRef.value
  if (!btn) return {}
  const rect = btn.getBoundingClientRect()
  const vp = getZoomedViewport()
  return {
    position: 'fixed',
    // Right of the rail, bottom-aligned with the button. The overflow button is
    // the last item, so the menu grows upwards.
    left: `${toFixedCSS(rect.right + 8)}px`,
    bottom: `${toFixedCSS(vp.height - rect.bottom)}px`,
    // A long menu must not run past the top of the window.
    maxHeight: `${toFixedCSS(vp.height - 16)}px`,
    overflowY: 'auto',
  }
})

const wideOverflowButtonIcon = computed(() => {
  // If the active tab is in the popup, show its icon on the overflow button.
  if (widePopupTabs.value.includes(leftTab.value)) {
    return resolveDockEntry(leftTab.value)?.icon ?? dockTabIcon(leftTab.value) ?? MoreHorizontal
  }
  return MoreHorizontal
})

const wideOverflowBadgeCount = computed(() =>
  widePopupTabs.value.reduce((sum, tab) => sum + (resolveDockBadge(tab)?.count ?? 0), 0),
)

const { popping: wideOverflowPop, onBadgeAnimEnd: onWideOverflowBadgeAnimEnd } = useBadgePop(
  () => wideOverflowBadgeCount.value,
)

const wideOverflowButtonTitle = computed(() => {
  if (widePopupTabs.value.includes(leftTab.value)) {
    return dockTabTitle(leftTab.value) || t('nav.more')
  }
  return t('nav.more')
})

function toggleWideOverflowMenu() {
  wideOverflowMenuOpen.value = !wideOverflowMenuOpen.value
}

function handleWideOverflowSelect(tab: string) {
  wideOverflowMenuOpen.value = false
  // Already on this tab: the menu was the whole point of the click.
  if (leftTab.value === tab) {
    const activeAppId = hostAppIdFromTabId(tab)
    if (activeAppId) void ensureHostAppRunning(activeAppId)
    return
  }
  // Same activation as the inline buttons (collapse/expand aware). Apps and
  // plugin tabs share one path — `handleWideDockTabClick` → `activateDockTab`
  // → `switchTab`, which accepts both ids.
  handleWideDockTabClick(tab)
}

// Close the flyout when layout changes (resize promotes/demotes items).
watch(() => wideInlineTabs.value.length, () => {
  wideOverflowMenuOpen.value = false
})

// Close overflow popup when layout changes (resize promotes/demotes items)
watch(() => inlineOverflowTabs.value.length, () => {
  overflowMenuOpen.value = false
})

// Safety net: re-measure the dock when it reappears after the soft keyboard
// closes. Hiding the dock uses v-show (display:none), and Android WebView may
// not deliver the ResizeObserver callback for the display:none → visible
// transition — especially with CSS zoom applied. Without this the dock would
// keep the width measured while hidden and lay its overflow items out wrong.
// --dock-height follows the same rule as the wide-screen branch below: a hidden
// dock must leave bottom-sheet drawers flush with the screen bottom, not
// floating above an invisible bar.
watch(isSoftKeyboardOpen, (open) => {
  if (open) {
    document.documentElement.style.setProperty('--dock-height', '0px')
    return
  }
  nextTick(() => {
    startDockResize()
    const dw = document.querySelector<HTMLElement>('.bottom-dock-wrapper')
    if (dw) {
      const h = dw.offsetHeight
      document.documentElement.style.setProperty('--dock-height', h ? `${h}px` : '0px')
    }
  })
})

// Safety net: re-measure the dock when the UI scale changes.
//
// This exists because the previous mechanism could not be observed: the scale
// was applied as CSS `zoom` on <html> (or natively on Electron), and neither
// fires a ResizeObserver on the dock — so its width and `--dock-height` stayed
// at the pre-scale values and the overflow layout laid its items out wrong.
//
// The scale is now a root FONT SIZE change, which really does resize the dock's
// box and therefore does fire the ResizeObserver. The explicit re-measure is
// kept anyway because it is cheap and it also covers the case where the dock is
// display:none at the moment of the change (ResizeObserver is not delivered for
// a hidden element, and Android WebView is unreliable about the transition back).
watch([() => localConfig.uiScale], () => {
  requestAnimationFrame(() => {
    startDockResize()
    startWideDockResize()
    // Also update --dock-height CSS variable for fixed-position elements
    const dw = document.querySelector<HTMLElement>('.bottom-dock-wrapper')
    if (dw) {
      const h = dw.offsetHeight
      document.documentElement.style.setProperty('--dock-height', h ? `${h}px` : '0px')
    }
  })
})

/**
 * The dock title used by the overflow button's tooltip.
 *
 * The buttons themselves resolve their own label (DockTabButton); this remains
 * because the OVERFLOW button is not a plugin entry — it names whichever popup
 * tab is currently active.
 */
function dockTabTitle(tab: string) {
  // 条目解析器同时认插件和已安装应用：应用的名字来自它自己的清单，以前这里只问
  // 插件注册表，应用在溢出按钮的提示里是空的。
  const entry = resolveDockEntry(tab)
  if (entry?.title) return entry.title
  const key = entry?.titleKey ?? dockTabTitleKey(tab)
  return key ? t(key) : ''
}

/**
 * The ONE thing a dock entry click does, on every layout.
 *
 * Both docks draw the same list, so a click on an entry must mean the same
 * thing whether it came from the bottom bar or the wide column: run the
 * plugin's click hook (terminal clears its pending directory request), then
 * navigate through `switchTab` — the single entry point that applies the
 * hidden / switched-off / unavailable / deleted-app guards, records the
 * navigation origin and switches the layout.
 *
 * The wide dock used to call `switchLeftTab` directly, so none of that ran
 * there: a runtime app was rejected as an unknown tab (dead button), and a
 * plugin's click hook never fired. Layout-specific behaviour is the caller's
 * job — today that is only "clicking the active entry collapses the wide
 * column", which is about the layout, not about the tab.
 */
function activateDockTab(tab: string) {
  // A plugin may contribute work beyond switching. Runs first: the panel reads
  // that request on activation.
  runDockOnClick(tab, dockPanelHost, dockPanelExtras)
  // 安卓的浏览器入口指向原生页面（externalSurface）：点它就只是打开那一页，
  // 不切到内置浏览器页签——那一个在安卓上永远不该再出现。
  if (isExternalDockSurface(tab)) return
  switchTab(tab)
}

// Wide-screen mode transitions: keep useTabDrawer's currentTab coherent
// (chat drawers work in wide mode; collapse returns to the last active tab).
// The narrow-mode tab captured when wide-screen was entered, so leaving can
// restore it (see resolveNarrowTabOnExit).
let narrowTabOnEnter: string | null = null
let leftTabOnEnter: string | null = null
watch(isWideScreen, (val) => {
  if (val) {
    // Continuity-first (Q1A): adopt activeTab if non-chat, else keep persisted leftTab
    // A disabled forge integration is excluded here too: this path assigns
    // `leftTab` directly (through switchLeftTab / activeTab), so it does not pass
    // the switchTab guard, and landing on a panel with no dock entry also throws
    // the wide dock's indicator off (indexOf → -1 → falls back to index 0).
    const candidate = resolveLeftTabOnEnter(activeTab.value, leftTab.value)
    const next = tabBlocked(candidate) ? 'browse' : candidate
    // Focus continuity is resolved from the tab we ENTERED with, captured before
    // the block below rewrites `activeTab` to a left-column tab. Passing the
    // post-rewrite value made resolveActivePaneOnEnter's `chat` branch
    // unreachable — `activeTab` had already been overwritten with `next` (never
    // 'chat'), so focus landed on the left pane on every entry into wide-screen
    // and the chat shortcuts (Ctrl+K/U/←) stayed dead until the user clicked the
    // chat pane.
    const enteredTab = activeTab.value
    narrowTabOnEnter = enteredTab
    leftTabOnEnter = next
    if (leftTab.value !== next) {
      switchLeftTab(next) // updates leftTab + activeTab + side effects
    } else if (activeTab.value !== next) {
      // leftTab already matches but activeTab is stale (e.g. entered wide-screen
      // from chat while leftTab was persisted as browse). Sync it so tab-gated
      // logic — like the file manager's `activeTab !== 'browse'` shortcut gate —
      // isn't blocked by a stale 'chat' activeTab.
      activeTab.value = next
    }
    // Continuity for the left column. Entering wide-screen while the single
    // column was on a non-chat panel means the user is still working on that
    // surface, so it must stay visible — otherwise widening from the file
    // manager would land on chat with the column hidden and read as "my panel
    // disappeared". `switchLeftTab` no longer expands implicitly, so this is
    // the only place that guarantees it on entry.
    if (enteredTab !== 'chat') setLeftCollapsed(false)
    onTabSwitch('chat')
    overflowMenuOpen.value = false
    // The rail becomes visible here — measure its height once layout settles
    // (the observer may miss the display:none → visible transition).
    nextTick(() => startWideDockResize())
    // Focus continuity: the pane the user was working in becomes the active one.
    // If the chat pane is collapsed (persisted), focus must stay on the left
    // pane — the chat pane is invisible, so right-pane shortcuts would fire
    // against a hidden panel.
    setActivePane(chatCollapsed.value ? PANE_LEFT : resolveActivePaneOnEnter(enteredTab))
    // Wide-screen: the bottom dock is hidden, so bottom-sheet drawers must sit
    // flush with the screen bottom — don't let a stale --dock-height leave a gap.
    document.documentElement.style.setProperty('--dock-height', '0px')
  } else {
    // Leaving wide-screen: restore the narrow tab captured on entry unless the
    // user switched the left column while wide (see resolveNarrowTabOnExit).
    // Without this, portrait → landscape → portrait from chat landed on the
    // file manager: entering rewrote activeTab to leftTab's default ('browse').
    const restored = resolveNarrowTabOnExit(narrowTabOnEnter, leftTabOnEnter, leftTab.value)
    if (restored && activeTab.value !== restored) activeTab.value = restored
    narrowTabOnEnter = null
    leftTabOnEnter = null
    onTabSwitch(activeTab.value)
    // The rail is hidden — its flyout must not linger over the bottom dock.
    wideOverflowMenuOpen.value = false
    // Bottom dock visible again — re-measure (ResizeObserver may miss the
    // display:none → visible transition, see the keyboard safety-net comment).
    nextTick(() => {
      startDockResize()
      const dw = document.querySelector<HTMLElement>('.bottom-dock-wrapper')
      if (dw) {
        const h = dw.offsetHeight
        document.documentElement.style.setProperty('--dock-height', h ? `${h}px` : '0px')
      }
    })
  }
}, { immediate: true })

// Route leftTab side-effects (reuse narrow-mode behaviors) and sync activeTab (Q3B)
registerWideScreenCallbacks({
  setActiveTab: (tab) => { activeTab.value = tab },
  sideEffects: (tab) => {
    // Browse/tasks/chat "load on open" work now lives in their plugin.ts.
    dockLifecycle.enter(tab)
  },
  // 宽栏里除了编译期页签还画着运行期装的应用（`app:<id>`）。它们不是插件，
  // isDockTabId 为 false，不在这里登记的话 switchLeftTab 会把点击当成未知
  // 页签丢掉——表现为"点应用没反应"。应用清单是 App.vue 的，所以由这里回答。
  isKnownTab: (tab) => {
    const appId = hostAppIdFromTabId(tab)
    return !!appId && dockHostAppEntries.value.some((a) => a.id === appId)
  },
})

// ── Wide-screen vertical dock helpers ──
function handleWideDockTabClick(tab: string) {
  // Clicking the already-active tab toggles the left pane collapsed (VS Code-style).
  // Clicking a different tab switches to it. This collapse gesture is the ONLY
  // layout-specific part: the switch itself goes through the same
  // activateDockTab as the bottom dock, so guards, plugin click hooks and
  // runtime apps behave identically in both layouts.
  if (tab === leftTab.value) {
    // 点当前应用页签（收起/展开）也算一次打开：顺手确认它还在跑。
    const activeAppId = hostAppIdFromTabId(tab)
    if (activeAppId) void ensureHostAppRunning(activeAppId)
    const collapsing = !leftCollapsed.value
    setLeftCollapsed(collapsing)
    // When collapsing, the visible pane is chat — route focus there so its
    // global shortcuts (send, voice, etc.) stay active.
    if (collapsing) setActivePane(PANE_RIGHT)
    return
  }
  // Clicking a dock item means the user intends to work in the left pane.
  setActivePane(PANE_LEFT)
  activateDockTab(tab)
}

// ── Drag file/dir onto the chat panel → show the panel-wide overlay and attach/upload ──
const { addAttachedFile, addItemAttachment, restoreAttachments } = useChatContext()
const { refresh: refreshForgeUnread } = useForgeUnread()
// The forge dock icon reflects the bound platform (GitHub vs GitLab).
const { refresh: refreshForgePlatform } = useForgeBinding()

const meetingHistory = useMeetingHistory()

/**
 * Stage a meeting quote straight into the chat draft — the DRAG path.
 *
 * Dropping a row on the chat already means "put this in the conversation", so
 * there is no composer detour asking for a note; the card can still be
 * annotated afterwards, while it is staged. The payload only carries the token:
 * the meeting's text is fetched here, so the list-row drag and the detail
 * header's quote button produce an identical card. A meeting with nothing
 * written yet produces no card at all — a quote with only a title would spend a
 * prompt slot saying nothing.
 */
/**
 * Stage a quote card into the live input and bring the chat into view.
 *
 * Thin alias for the shared bridge: the same call is what a dock panel uses
 * (`useChatBridge().quote`), so the KB panel no longer needs its own
 * module-level hand-off into App.vue.
 */
function stageQuoteInChat(quote: QuoteData): void {
  chatBridge.quote(quote)
}

/**
 * Stage a DRAGGED quote, fetching its content first when its source needs that.
 *
 * A drag carries identity only for some sources (a meeting token, a mail id) —
 * `dragstart` cannot await. Which sources those are is not decided here: the
 * hydrator registry owns that (utils/quoteHydrate.ts), so the chat column and a
 * session row behave identically and a new source needs no change at either
 * drop site.
 *
 * A null result means the source has nothing to quote right now (a meeting with
 * no artifacts yet); the drag is dropped silently, which is what the old
 * per-source `if` chains did.
 */
async function stageDraggedQuote(quote: QuoteData): Promise<void> {
  const resolved = await hydrateDraggedQuote(quote)
  if (!resolved) return
  stageQuoteInChat(resolved)
}

/**
 * "Quote in chat" from the meeting detail header — the SAME interaction as the
 * issue/PR detail header: the shared quote bar opens in composer mode with the
 * meeting previewed as a chip and nothing quoted yet. The user annotates it (or
 * selects part of the minutes, which then becomes the quoted content), and the
 * card only reaches a chat input when they commit.
 *
 * Staging on click — what this used to do — read as "attach this", with no
 * place to say why, and it also jumped the user to the chat tab while the bar
 * had a destination row of its own.
 *
 * The content has to be fetched before the bar opens (a meeting is addressed by
 * token, not a path), which is why the quote is built here and handed to the
 * composer instead of the composer deriving it from a locator.
 */
async function handleMeetingQuoteButton(token: string): Promise<void> {
  if (!token) return
  const record = await meetingHistory.get(token)
  if (!record) return
  const quote = await meetingHistory.buildQuote(record)
  if (!quote) {
    toast.show(t('meeting.quote.unavailable'), { type: 'error', icon: 'warning' })
    return
  }
  quoteQuestion.openComposer({ quote, label: quote.filePath })
}

// "Quote in chat" from the file browser header. Same composer as the forge
// header, but the attachment is the local file instead of an external URL, and
// no quote text is pre-filled — the user types the instruction themselves. The
// file likewise stays a preview chip until the user commits.
function handleFileQuoteInChat(path: string) {
  if (!path) return
  quoteQuestion.openComposer({
    filePath: path,
    label: baseName(path),
  })
}
const { uploadAndAttach, leaveInputDraft } = useFileUpload()
const chatDropActive = ref(false)
/** What the in-flight drag would DO on drop: attach a file, or quote an object. */
const chatDropKind = ref('attach')
/**
 * Whether the column is still under the pointer, kept fresh by `dragover`.
 *
 * CHROMIUM DOES NOT RELIABLY DELIVER `dragleave` HERE. When the pointer moves
 * out of the column and the drag is then released — or even just while it
 * travels over a sibling such as the session sidebar — the column gets no
 * usable "leave": measured in the real app, dragging from the chat column to
 * the session list left the hint permanently lit. `relatedTarget` was tried
 * too (see git history): it is `null` in exactly those cases, which cannot be
 * told apart from "the pointer is still inside".
 *
 * So the overlay is no longer driven by leave events at all. `dragover` fires
 * continuously (every few tens of ms) on whatever is under the pointer for as
 * long as a drag is in flight; that is the heartbeat. If it stops arriving for
 * `DROP_HOVER_GRACE_MS`, the pointer is no longer over the column and the hint
 * goes away on its own. A refresh that is one frame late cannot flicker: the
 * timer only hides after a grace period longer than the normal inter-event gap.
 */
const DROP_HOVER_GRACE_MS = 260

// 指针拖拽用更长的宽限：它每来一次移动都是一次心跳，而用户把指针停在聊天区
// 上方"瞄准"时本来就不会动。用 260ms 会让提示在他们眼前闪掉一下（看着像"这里
// 接不了"）。拖拽结束有明确事件，这个超时只是应用中途死掉的兜底。
const ITEM_POINTER_GRACE_MS = 1500
let chatDropHoverTimer: ReturnType<typeof setTimeout> | null = null

/** Hide the chat drop overlay. Every path that ends a drag funnels through here. */
function resetChatDrop() {
  if (chatDropHoverTimer) {
    clearTimeout(chatDropHoverTimer)
    chatDropHoverTimer = null
  }
  chatDropActive.value = false
}

/** Mark the pointer as currently over the column; arms the staleness timer. */
function markChatDropHover(graceMs: number = DROP_HOVER_GRACE_MS) {
  if (chatDropHoverTimer) clearTimeout(chatDropHoverTimer)
  chatDropHoverTimer = setTimeout(() => {
    chatDropHoverTimer = null
    chatDropActive.value = false
  }, graceMs)
}

/**
 * Last-resort teardown for the chat drop overlay.
 *
 * `dragend` fires on the DRAG SOURCE once the gesture is over — dropped
 * anywhere, cancelled with Esc, or dragged out of the window. That is the one
 * signal that survives a drop landing on ANOTHER element (a session row here):
 * Chromium then skips the column's `dragleave`, and the row's own drop handler
 * never touches our state, so without this the overlay stays lit forever.
 *
 * `drop` on the document catches the same moment when the drag STARTED outside
 * the page (an OS file from Finder/Explorer has no source node in our DOM, so
 * no `dragend` ever reaches us) and was then released over a foreign element.
 * Both are captured so a handler that swallows the event cannot hide it.
 */
function onGlobalDragEnd() {
  resetChatDrop()
  // 这一次拖拽没落到任何落点上（取消了、或者落在别处）：把应用交过来的条目
  // 载荷丢掉。不清的话它会留在那里，最多十秒内被下一次落点误用。
  clearPendingItemDrag()
}

function onChatColDragEnter(e: DragEvent) {
  // 工作流运行会话：节点追问接口只收纯文本，落进来的附件 / 引用都会被丢，
  // 所以干脆不接这个落点（不亮提示，也不预置附件）。只读壳同理。
  if (isWorkflowSession.value || isReadOnlySession.value) return
  const internal = hasAttachDragData(e.dataTransfer)
  // 条目：dataTransfer 里认不出来时，还有应用通过 postMessage 交过来的那一份
  // （沙箱 iframe 跨源，自定义 MIME 可能读不到，见 utils/itemDrag.ts）。
  const item = hasItemDragData(e.dataTransfer) || hasPendingItemDrag()
  const quote = hasQuoteDragData(e.dataTransfer)
  const osFiles = isOSFileDrop(e)
  if (internal && !isWideScreen.value) return
  if (!internal && !item && !quote && !osFiles) return
  // A quote drag and an attach drag produce completely different things (a quote
  // card vs an attachment), so the hint has to say which — the ghost looks the
  // same for both. An item (dragged out of a hosted app) lands in the same place
  // as an attachment, so it shares that hint.
  chatDropKind.value = quote && !internal && !item ? 'quote' : 'attach'
  chatDropActive.value = true
  markChatDropHover()
}

/** Whether a drag event carries OS files (dragged from the file manager / desktop). */
function isOSFileDrop(e: DragEvent) {
  const types = e.dataTransfer?.types
  return !!types && Array.from(types).includes('Files')
}

function onChatColDragOver(e: DragEvent) {
  if (isWorkflowSession.value || isReadOnlySession.value) return
  // Allow the drop for internal attach drags (wide-screen), quote drags, and OS
  // file drops.
  //
  // Quote drags are not gated on the layout HERE: every quote drag source gates
  // itself (a row is draggable only on a wide screen), and duplicating the rule
  // in the drop handler is how the two drift apart. This handler only has to
  // accept what a source was willing to start.
  const internal = hasAttachDragData(e.dataTransfer)
  const item = hasItemDragData(e.dataTransfer) || hasPendingItemDrag()
  const quote = hasQuoteDragData(e.dataTransfer)
  const osFiles = isOSFileDrop(e)
  if (internal && !isWideScreen.value) return
  if (internal || item || quote || osFiles) {
    e.preventDefault()
    // The heartbeat: every `dragover` means the pointer is over the column
    // RIGHT NOW. When they stop arriving the staleness timer hides the hint.
    chatDropKind.value = quote && !internal && !item ? 'quote' : 'attach'
    chatDropActive.value = true
    markChatDropHover()
  }
}

function onChatColDragLeave(e: DragEvent) {
  // `dragleave` is treated as a hint, never as the source of truth: it is
  // routinely missing (moving to the sidebar delivers none at all — measured),
  // and it also fires for every child boundary the pointer crosses. Both
  // mistakes are covered elsewhere — `relatedTarget` keeps us from hiding while
  // the pointer only moved between children, and the `dragover` heartbeat in
  // `markChatDropHover` hides the hint when the pointer is really gone.
  const to = e.relatedTarget as Node | null
  const column = e.currentTarget as HTMLElement | null
  if (to && column && column.contains(to)) return
  resetChatDrop()
}

function onChatColDrop(e: DragEvent) {
  resetChatDrop()
  // 工作流运行会话与只读壳不接拖进来的附件 / 引用（见 onChatColDragEnter）。
  if (isWorkflowSession.value || isReadOnlySession.value) return
  // An item dragged out of a hosted app → one attachment that carries its title,
  // its text AND its pictures. Checked before the attach branch because an item
  // has no path: parsed as an attachment it would contribute an empty path.
  const item = readItemDragData(e.dataTransfer) ?? takePendingItemDrag()
  if (item) {
    e.preventDefault()
    if (addItemAttachment(item)) {
      toast.show(t('chat.attach.addedToChat'), { icon: 'attach', type: 'success', duration: 1500 })
    } else {
      toast.show(t('chat.attach.alreadyAttached'), { icon: 'attach', type: 'info', duration: 1500 })
    }
    return
  }
  // Internal attach drag (from the file manager) → attach the referenced path(s).
  const internal = hasAttachDragData(e.dataTransfer)
  if (internal) {
    if (!isWideScreen.value) return
    const data = readAttachDragData(e.dataTransfer)
    if (!data) return
    e.preventDefault()
    // A multi-selection drag carries the whole set; a plain drag is one item.
    // A ranged drag (e.g. a mermaid diagram's md code fence) attaches the file
    // as a line-range reference; plain file drags stay whole-file.
    const targets = attachDragTargets(data)
    const added = targets.filter(t => addAttachedFile(t.path, t.isDir, t.startLine, t.endLine)).length
    if (added === 0) {
      toast.show(t('chat.attach.alreadyAttached'), { icon: 'attach', type: 'info', duration: 1500 })
    } else if (targets.length > 1) {
      toast.show(t('chat.attach.addedToChatN', { n: added }), { icon: 'attach', type: 'success', duration: 1500 })
    } else {
      toast.show(t('chat.attach.addedToChat'), { icon: 'attach', type: 'success', duration: 1500 })
    }
    return
  }
  // Quote drag (a commit / task / issue / PR / CI run row) → stage a quote card
  // with NO annotation. The user is already saying "put this in the chat", so a
  // composer detour asking for a note would be friction; they can still open the
  // card to annotate it afterwards, while it is staged.
  const quote = readQuoteDragData(e.dataTransfer)
  if (quote) {
    e.preventDefault()
    void stageDraggedQuote(quote)
    return
  }
  // OS file drop → upload & auto-attach each file.
  const files = Array.from(e.dataTransfer?.files || [])
  if (files.length > 0) {
    e.preventDefault()
    uploadAndAttach(files)
  }
}

// 宽栏实际渲染的顺序：内联页签（插件 + 运行期应用，按用户排序）→ 单独剩下的
// 那一项 → 溢出按钮。指示器按这条列表定位；页签被收进溢出菜单时，高亮落在
// 溢出按钮上（与底部 Dock 同一规则）。
const wideDockRenderedTabs = computed(() => {
  const tabs = wideInlineTabs.value.slice()
  if (wideSingleDirectTab.value) tabs.push(wideSingleDirectTab.value)
  return tabs
})

const wideDockActiveIndex = computed(() => {
  const i = wideDockRenderedTabs.value.indexOf(leftTab.value)
  if (i >= 0) return i
  return wideShowOverflowButton.value ? wideDockRenderedTabs.value.length : 0
})
const wideDockIndicatorStyle = computed(() => ({
  // .wide-dock-center has a top padding (v-bind WIDE_DOCK_PAD_TOP); the
  // indicator is absolutely positioned at top:0 (padding-box origin), so
  // offset by the same value to stay vertically centered on the first button.
  transform: `translateY(${wideDockActiveIndex.value * dp(DOCK_STEP_DESIGN) + dp(WIDE_DOCK_PAD_TOP_DESIGN)}px)`,
}))

const isOverflowTabActive = computed(() => popupOverflowTabs.value.includes(activeTab.value))

const overflowPopupStyle = computed<CSSProperties>(() => {
  const btn = overflowBtnRef.value
  if (!btn) return {}
  const rect = btn.getBoundingClientRect()
  const vp = getZoomedViewport()
  return {
    position: 'fixed',
    bottom: `${toFixedCSS(vp.height - rect.top + 8)}px`,
    right: `${toFixedCSS(vp.width - rect.right)}px`,
    // This menu grows UPWARD from the dock, so the top of the window is the
    // edge it can run past — same rule as the wide flyout
    // (wideOverflowPopupStyle). Without a cap every plugin + hosted app +
    // group + meeting entry stacks past the top of a phone screen and the
    // first few become unreachable.
    //
    // The cap is applied to the BODY (see `.dock-overflow-popup--stack`), not
    // here: the root carries the little ::after arrow that points at the dock
    // button, and scrolling the root would carry that arrow away with the
    // content.
    maxHeight: `${toFixedCSS(vp.height - 16)}px`,
  }
})

const overflowButtonIcon = computed(() => {
  // If active tab is in the popup, show its icon on the overflow button.
  // Through the shared entry resolver: an app without a custom icon gets Boxes
  // like its own button (one with an image icon falls back to MoreHorizontal —
  // this button only draws lucide glyphs).
  if (popupOverflowTabs.value.includes(activeTab.value)) {
    return resolveDockEntry(activeTab.value)?.icon ?? dockTabIcon(activeTab.value) ?? MoreHorizontal
  }
  return MoreHorizontal
})

const overflowBadgeCount = computed(() =>
  popupOverflowTabs.value.reduce((sum, tab) => sum + (resolveDockBadge(tab)?.count ?? 0), 0),
)

// The overflow button is NOT a plugin entry, so its aggregate badge keeps its
// own pop state here. Every plugin tab's button animates itself.
const { popping: overflowPop, onBadgeAnimEnd: onOverflowBadgeAnimEnd } = useBadgePop(
  () => overflowBadgeCount.value,
)

const overflowButtonTitle = computed(() => {
  if (popupOverflowTabs.value.includes(activeTab.value)) {
    return dockTabTitle(activeTab.value) || t('nav.more')
  }
  return t('nav.more')
})

function toggleOverflowMenu() {
  if (isOverflowTabActive.value && !overflowMenuOpen.value) {
    // If already on an overflow tab, first click opens menu to allow switching
    overflowMenuOpen.value = true
  } else if (overflowMenuOpen.value) {
    overflowMenuOpen.value = false
  } else {
    overflowMenuOpen.value = true
  }
}

function handleOverflowSelect(tab: string) {
  if (activeTab.value === tab) {
    // Already on this tab, just close the menu
    overflowMenuOpen.value = false
    const activeAppId = hostAppIdFromTabId(tab)
    if (activeAppId) void ensureHostAppRunning(activeAppId)
    return
  }
  overflowMenuOpen.value = false
  activateDockTab(tab)
}

// Close overflow menu on outside click
function handleOverflowOutsideClick(e: MouseEvent) {
  const target = e.target as Element | null
  if (overflowMenuOpen.value && !target?.closest('.dock-overflow-popup') && !target?.closest('.dock-overflow-btn')) {
    overflowMenuOpen.value = false
  }
  if (wideOverflowMenuOpen.value && !target?.closest('.dock-overflow-popup') && !target?.closest('.dock-overflow-btn')) {
    wideOverflowMenuOpen.value = false
  }
  // Close any open table block copy menus (dropdowns injected into markdown)
  if (!target?.closest('.block-copy-menu') && !target?.closest('.table-block-copy-btn') && !target?.closest('.code-block-copy-btn') && !target?.closest('.html-preview-copy-btn')) {
    closeAllBlockCopyMenus()
  }
}

// ── Wide-screen dock overflow state ──
// (None — the wide vertical dock always renders every tab inline.)

function handleOpenTerminal(cwd?: string | null) {
    terminalRequestedCwd.value = cwd || null
    switchTab('terminal')
}

/**
 * The port-mapping panel asked to open a serial mapping as a terminal tab
 * ("开终端" on a serial row). The terminal panel is lazily mounted (and may
 * not exist at all when the tab is hidden), so the hand-off goes through the
 * dock plugin extras like requestedCwd / pendingCommand do.
 */
function handleOpenTerminalSerial(event: Event) {
    const detail = (event as CustomEvent<{ localPort?: number; name?: string }>).detail
    if (!detail?.localPort) return
    if (!visibleDockTabs.value.includes('terminal')) return
    terminalPendingSerial.value = { localPort: detail.localPort, name: detail.name || '' }
    switchTab('terminal')
}

/**
 * Run a command in the left-dock terminal — the auth_required banner's
 * "run in terminal" action. The terminal panel sends it once its shell is
 * connected and reports back through `command-handled`.
 *
 * No-op when the terminal tab is not offered at all (runtime disabled, host
 * unsupported, or hidden by the dock preset): the caller hides the button in
 * that case, so this only guards against a stale click.
 */
function runTerminalCommand(command: string) {
    if (!command) return
    if (!visibleDockTabs.value.includes('terminal')) return
    terminalPendingCommand.value = command
    switchTab('terminal')
}

let activeLineScrollCancel: (() => void) | null = null
let lineScrollRequestId = 0

function scrollToLine(line: number, lineEnd?: number, path: string | undefined = store.state.currentFile?.path, anchorId?: string, lineRanges?: string) {
    const startLine = Math.max(1, line)
    const endLine = Math.min(lineEnd && lineEnd > startLine ? lineEnd : startLine, startLine + 200)
    // Multi-range annotations flash every listed line (clamped to a sane cap);
    // otherwise the single [startLine, endLine] span is flashed.
    const parsedRanges = lineRanges ? parseLineRanges(lineRanges) : []
    const flashLines = parsedRanges.length > 0
        ? flattenLineNumbers(parsedRanges, 2000)
        : (() => { const out = []; for (let i = startLine; i <= endLine; i++) out.push(i); return out })()
    const selector = `.code-line[data-line="${startLine}"]`
    const requestId = ++lineScrollRequestId
    const maxAttempts = 60
    let attempts = 0
    let handled = false

    activeLineScrollCancel?.()

    function cleanup() {
        window.removeEventListener('cm-scroll-to-line-handled', onHandled)
        if (activeLineScrollCancel === cleanup) activeLineScrollCancel = null
    }

    function onHandled(e: Event) {
        if ((e as CustomEvent<{ requestId?: number }>).detail?.requestId !== requestId) return
        handled = true
        cleanup()
    }

    activeLineScrollCancel = cleanup
    window.addEventListener('cm-scroll-to-line-handled', onHandled)

    // Rendered-markdown fallback: when the view has no CodeMirror line DOM
    // (a rendered markdown preview), a TOC click already tried getElementById
    // and still fell through — the heading DOM may simply not be mounted yet
    // (async render, stream). Retry the anchor id within the file's own
    // content container before giving up.
    function tryScroll() {
        attempts++
        // CodeMirror may mount asynchronously when a rendered Markdown file is
        // switched to source mode. Retry the same request until it acknowledges it.
        window.dispatchEvent(new CustomEvent('cm-scroll-to-line', {
            detail: { line: startLine, lineEnd, path, requestId, lineRanges },
        }))
        if (handled) return

        const firstEl = document.querySelector(selector)
        if (firstEl) {
            // Cancel any pending scroll-position restore in FileViewer
            // so it doesn't override our scroll target
            window.dispatchEvent(new CustomEvent('cancel-scroll-restore'))
            firstEl.scrollIntoView({ behavior: 'auto', block: 'center' })
            // Flash the target lines (all ranges, or the single span)
            for (const i of flashLines) {
                const el = document.querySelector(`.code-line[data-line="${i}"]`)
                if (el) {
                    flashElement(el)
                }
            }
            cleanup()
            return
        }
        // Rendered-markdown anchor fallback (no .code-line DOM exists there).
        const anchorEl = anchorId && findVisibleAnchorEl(anchorId, path)
        if (anchorEl) {
            window.dispatchEvent(new CustomEvent('cancel-scroll-restore'))
            anchorEl.scrollIntoView({ behavior: 'auto', block: 'start' })
            flashElement(anchorEl)
            cleanup()
            return
        }
        if (attempts < maxAttempts) {
            requestAnimationFrame(tryScroll)
        } else {
            cleanup()
        }
    }
    requestAnimationFrame(tryScroll)
}

/** Find a heading anchor inside the content container for `path` (if any). */
function findVisibleAnchorEl(id: string, path?: string) {
    if (!id) return null
    if (path) {
        const containers = document.querySelectorAll(`[data-file-path="${escAttr(path)}"]`)
        for (const c of containers) {
            const el = c.querySelector(`#${escId(id)}`)
            if (el) return el
        }
    }
    return document.getElementById(id)
}

/** Minimal CSS-identifier escaping without relying on global `CSS` (absent in jsdom). */
function escId(id: string) {
    if (typeof CSS !== 'undefined' && typeof CSS.escape === 'function') return CSS.escape(id)
    return String(id).replace(/["'\\]/g, '')
}
// For attribute selectors the value is literal — only quotes/backslashes matter.
function escAttr(value: string) {
    return String(value).replace(/["\\]/g, '')
}



/**
 * Mount-time theme application.
 *
 * Applies the *stored* value (which may be 'auto') and syncs the native shell
 * and mermaid to the resolved ID. Deliberately does not persist — the stored
 * value is owned by useSettingsConfig (`setLocalConfig('theme', …)` → side
 * effect → the `clawbench-theme-change` listener below). Persisting the
 * resolved ID here would overwrite a stored 'auto' with 'github-light' /
 * 'github-dark' and permanently pin the theme, so the app would never follow
 * the system again (issue #458).
 */
async function applyStoredThemeOnMount() {
    const resolved = applyStoredTheme()
    const palette = buildThemePalette(resolved)
    getNative()?.setTheme?.(resolved, palette.bg, palette.text, palette.textSecondary, palette.accent)
    const { initMermaid, reRenderMermaid } = await import('./utils/mermaid.ts')
    await initMermaid()
    await reRenderMermaid()
}

/** Dismiss the native splash overlay in APP mode (no-op in web/desktop). */
function dismissSplash() {
    try { getNative()?.dismissSplash?.() } catch { /* not in app mode */ }
}

provide('theme', theme)
provide('activeTab', activeTab)
provide('switchTab', switchTab)
// 统一的返回入口（与内滑 / 安卓返回键同一条状态机）：下钻页自己的返回按钮要走
// 「回跳转来源」时用它，不另写一套离开路径（工作流快照页的返回箭头）。
provide('navigateBack', navigateBack)
// The auth_required banner offers "run in terminal"; both the action and the
// availability gate come from here because only App knows the dock's visible
// tab set (runtime support + preset hiding).
provide('terminalCommand', {
  available: computed(() => visibleDockTabs.value.includes('terminal')),
  run: runTerminalCommand,
})
provide('hotSwitchProject', hotSwitchProject)

// Lightbox — expose open/openMdImages/openSvg via ref and provide at App level
// so TableRowModal (in <main> subtree, not Lightbox's subtree) can inject them
const lightboxRef = ref<InstanceType<typeof Lightbox> | null>(null)
// The optional third arg is the image's file path: callers whose image is not
// the store's currently-opened file (file-manager quick preview) need it so the
// filename, sibling navigation and Download target resolve correctly.
provide('openLightbox', (url: string, svg?: string, filePath?: string) => lightboxRef.value?.open(url, svg, filePath))
provide('openSvgLightbox', (svg: string) => lightboxRef.value?.openSvg(svg))
provide('openMdImages', (imgs: string[], idx: number) => lightboxRef.value?.openMdImages(imgs, idx))

function handleOpenFileManager() {
    switchTab('browse')
}

/**
 * Jump from the port-forwarding dock panel into its settings page.
 *
 * Records the proxy panel as the jump origin first so Back (Android hardware /
 * edge swipe / header) returns there instead of landing on whatever tab
 * happened to precede the jump — the same pattern as a terminal→file-manager
 * jump. The settings page itself is reached through the module-level pending
 * category, because the settings TabPanel is mounted lazily and may not exist
 * yet when this fires.
 */
function handleOpenPortForwardSettings() {
    beginExternalJump('proxy', surfaceLabel('proxy'))
    setPendingSettingsCategory('portForward')
    switchTab('settings')
}

/**
 * Jump from 创建会议 into the relay (LiveKit) configuration.
 *
 * The relay is installation-wide, so it is edited in 设置 → 会议 rather than in
 * the per-meeting form — but the form is where the user discovers it is
 * missing, so it carries the action instead of asking them to find the page.
 *
 * Two things are parked before the tab switch:
 *  - the jump origin (`live`), so Back — Android hardware, edge swipe, or the
 *    header — returns to the meeting tab;
 *  - the create-form return request, because that tab's own rule is to drop a
 *    half-filled 创建 form on re-entry. Coming back from a field the form cannot
 *    edit itself must land on the form, with its typed name intact.
 *
 * The category travels through the module-level pending ref: the settings
 * TabPanel is mounted lazily and may not exist yet when this fires.
 */

/**
 * New File from the file manager: open an empty Untitled buffer in the viewer
 * and enter edit mode. No filename is requested and nothing is written to disk
 * — the name is asked for on the first save.
 *
 * Modelled on handleBrowseSelectFile: this is a browse-initiated visit, so Back
 * returns to the file manager rather than to whatever file was open before.
 */
async function handleNewFile(dir: string) {
    fileNav.closeOverlay()
    browseFileSession.value = true
    // No name yet, so this is never markdown/HTML — it renders as plain source.
    store.openUntitledFile(dir)
    await nextTick()
    // The nav stack entry uses an empty path: currentFile.path is empty too, so
    // nothing path-backed runs against a file that does not exist yet. Back
    // leaves the visit (there is no previous file in this browse session).
    fileNav.openFile('')
    switchTab('view')
}

/**
 * Close an unsaved Untitled buffer.
 *
 * A dedicated path rather than handleOverlayClose: that routes through the back
 * state machine, which is still mid-step (busy) when the viewer's exit flow
 * settles and would swallow the close. Closing an untitled visit always returns
 * to the file manager it was created from.
 */
function handleCloseUntitled() {
    closeOverlayAndSync()
    browseFileSession.value = false
    switchTab('browse', true)
}

function handleNavigateToCommit(e: Event) {
    // `path` is optional: the commit card's file rows ask for one file's diff,
    // the chip's own button asks for the commit's file list.
    const { sha, path } = (e as CustomEvent<{ sha?: string; path?: string }>)?.detail ?? {}
    if (!sha) return
    // Record the surface this commit jump came from so Back (header / edge
    // swipe / Android) returns the user straight there. Chat/task/history jumps
    // track their origin; a jump from the file view is already covered by the
    // file stack.
    const surface = (isWideScreen.value ? activePane.value === PANE_RIGHT : activeTab.value === 'chat')
      ? 'chat'
      : panelIsActive('tasks')
      ? 'task'
      : panelIsActive('history')
      ? 'history'
      : panelIsActive('browse')
      ? 'browse'
      : 'file'
    if (surface === 'chat' || surface === 'task' || surface === 'history') {
      beginExternalJump(surface, surfaceLabel(surface), surface === 'chat' ? { tab: 'chat' } : {})
    } else {
      fileNav.closeOverlay()
      browseFileSession.value = false
    }
    setPendingCommitNavigation(sha, path ?? '')
    switchTab('history')
}

function playQuoteEmitAnimation(e?: Event) {
  const { from, to } = (e as CustomEvent<{ from?: { x: number; y: number }; to?: { x: number; y: number } }>)?.detail ?? {}
  if (!from || !to) return
  const x0 = from.x, y0 = from.y, x1 = to.x, y1 = to.y
  const mx = (x0 + x1) / 2
  const my = Math.min(y0, y1) - 30
  const dot = document.createElement('div')
  dot.className = 'quote-emit-dot'
  dot.style.cssText = `
    position: fixed; width: 8px; height: 8px; border-radius: 50%;
    background: var(--accent-color, #0066cc);
    box-shadow: 0 0 10px 3px color-mix(in srgb, var(--accent-color, #0066cc) 50%, transparent);
    z-index: var(--z-popover); pointer-events: none; left: 0; top: 0; will-change: transform, opacity;
  `
  document.body.appendChild(dot)
  const duration = 420, start = performance.now()
  function animate(now: number) {
    const t = Math.min((now - start) / duration, 1)
    const ease = 1 - Math.pow(1 - t, 3)
    const x = (1 - ease) ** 2 * x0 + 2 * (1 - ease) * ease * mx + ease ** 2 * x1
    const y = (1 - ease) ** 2 * y0 + 2 * (1 - ease) * ease * my + ease ** 2 * y1
    const scale = t < 0.1 ? t / 0.1 : t > 0.85 ? 1 - (t - 0.85) / 0.15 : 1
    const opacity = t < 0.08 ? t / 0.08 : t > 0.7 ? 1 - (t - 0.7) / 0.3 : 1
    dot.style.transform = `translate(${x - 4}px, ${y - 4}px) scale(${scale})`
    dot.style.opacity = String(opacity)
    if (t < 1) requestAnimationFrame(animate)
    else {
      dot.remove()
      const chatDockBtn = document.querySelector('.dock-center')?.querySelector('.dock-btn')
      if (chatDockBtn) {
        chatDockBtn.classList.add('quote-emit-receive')
        chatDockBtn.addEventListener('animationend', () => chatDockBtn.classList.remove('quote-emit-receive'), { once: true })
      }
    }
  }
  requestAnimationFrame(animate)
}

// The forge badge is scoped to the project's bound repository, so it must be
// re-derived when the project changes — otherwise the previous project's count
// would linger over a panel showing a different repository.
watch(() => store.state.projectRoot, (root) => {
    void refreshForgeUnread()
    void refreshForgePlatform()
    // Branch-name chips are decided while rendering, and rendering is sync —
    // the branch list has to be in hand before the first message paints.
    if (root) void warmBranchCache(root)
})

onMounted(async () => {
    applyStoredThemeOnMount()
    // Prime the forge unread badge (server-authoritative; independent of the
    // notification toggles) and the bound platform (drives the dock icon).
    void refreshForgeUnread()
    void refreshForgePlatform()
    let resp
    try {
        resp = await fetch('/api/me')
    } catch {
        isAuthenticated.value = false
        if (isAppMode.value) {
            toast.show(t('toast.serverUnreachableApp'), { icon: 'warning', type: 'error', duration: 5000 })
        } else {
            toast.show(t('toast.serverUnreachableWeb'), { icon: 'warning', type: 'error', duration: 0, onClick: () => location.reload() })
        }
        // Login view stays mounted — drop the native splash so it can't cover it.
        dismissSplash()
        return
    }
    if (!resp.ok) {
        if (resp.status === 401 || resp.status === 403) {
            // Saved-password auto-login. Every failure used to fall straight to
            // the login page with NO message, so a stale/rotated password
            // looked like the app silently bouncing the user out.
            if (isAppMode.value && getNative()?.getPassword) {
                const outcome = await attemptSavedPasswordLogin({
                    getSavedPassword: () => getNative()?.getPassword?.(),
                    login: (password) => fetch('/login', {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        body: JSON.stringify({ password }),
                    }),
                    persistPassword: (password) => getNative()?.setSSHPassword?.(password),
                })
                if (outcome === 'authenticated') {
                    // Fall through to app initialization.
                } else {
                    isAuthenticated.value = false
                    if (outcome === 'auth-failed') {
                        toast.show(t('toast.authFailed'), { icon: 'warning', type: 'error', duration: 5000 })
                    } else if (outcome === 'network-error') {
                        toast.show(t('toast.serverUnreachableApp'), { icon: 'warning', type: 'error', duration: 5000 })
                    }
                    // 'no-password' needs no toast: the login page IS the
                    // expected destination, not a failure.
                    dismissSplash()
                    return
                }
            } else {
                isAuthenticated.value = false
                dismissSplash()
                return
            }
        } else {
            isAuthenticated.value = false
            if (isAppMode.value) {
                toast.show(t('toast.serverError'), { icon: 'warning', type: 'error', duration: 5000 })
            } else {
                toast.show(t('toast.serverError'), { icon: 'warning', type: 'error', duration: 0, onClick: () => location.reload() })
            }
            dismissSplash()
            return
        }
    }

    // ── Main app initialization ──
    // Complete ALL initialization BEFORE setting isAuthenticated = true,
    // so that ChatPanelContent mounts only when the clawbench_project cookie
    // and session identity are already available. This prevents loadHistory()
    // from firing with missing cookies (Android first-login bug).
    // The guard dismisses the native splash on every exit path, so a failure
    // can't strand the user on the splash overlay.
    const initOk = await guardStartupWithSplash({
        initialize: initializeApp,
        dismissSplash,
        onError: (err) => reportStartupFailure('onMounted', err),
        // Flip auth before the splash fades so the app UI is already mounted
        // behind it (the original ordering).
        onReady: () => { isAuthenticated.value = true },
    })
    if (!initOk) return
    await nextTick()
    // Applies the auto-derived factor on the web/Electron paths; CSS zoom in
    // the browser, native webContents zoom in the Electron shell.
    applyEffectiveUIScale()
    applyFontConfig()
    startDockResize()
    startWideDockResize()
    // 应用清单（运行期数据）。失败不阻塞启动：拉不到就只是左栏少几项，
    // lastError 留给将来的应用管理界面用。
    void loadHostApps()
    welcomeOverlay.value?.show()
    checkForUpgrade()
    // After the welcome panel (see offerStartupUIScale). Never awaited: it only
    // shows a dialog, and startup must not block on a decision.
    offerStartupUIScale()

    // Handle pending navigation from push notification deep link
    // (cross-project reload or cold start via native bridge)
    const processPendingSessionNav = (navSessionId: string, navMessageId?: number) => {
      // Park the message target first: the session still has to load, and the
      // chat panel consumes the request once its messages are on screen.
      if (navMessageId) setPendingMessageNavigation(navSessionId, navMessageId)
      // Wait for sessions to load before switching (max 3 seconds)
      let attempts = 0
      const checkReady = () => {
        if (sessionIdentity.currentSessionId.value) {
          switchTab('chat')
          sessionIdentity.switchSession(navSessionId)
        } else if (attempts < 30) {
          attempts++
          setTimeout(checkReady, 100)
        }
      }
      checkReady()
    }

    const processPendingTaskNav = async (navTaskId?: string, navExecutionId?: string) => {
      // Ensure tasks are loaded before navigating
      try {
        await loadTasks()
      } catch {
        // Proceed anyway — the task list may already be populated
      }
      await jumpToTaskExecution(Number(navTaskId), navExecutionId)
    }

    // Check localStorage for pending navigation (cross-project reload)
    const pendingNav = localStorage.getItem('clawbenchPendingNav')
    if (pendingNav) {
      localStorage.removeItem('clawbenchPendingNav')
      try {
        const nav = JSON.parse(pendingNav)
        if (nav.taskId) {
          processPendingTaskNav(nav.taskId, nav.executionId)
        } else if (nav.sessionId) {
          processPendingSessionNav(nav.sessionId, nav.messageId)
        }
      } catch {} // for cold-start pending navigation
    }

    // Check native bridge for cold-start pending navigation
    // Also poll briefly in case CustomEvent was dispatched while WebView was paused
    if (isAppMode.value && getNative()?.getPendingNavigation) {
      let pollCleared = false
      const pollPendingNav = () => {
        void (async () => {
          try {
            const nav = await getNative()?.getPendingNavigation?.()
            if (nav) {
              const parsed = JSON.parse(nav)
              const { sessionId, taskId, executionId, projectPath, forge, messageId, mail, mailMessageId, workflowNode } = parsed
              // Same resolver as the live-click handler: the native shell names
              // this field `forgeTarget`, and routing both entry points through
              // one function is what keeps them from drifting apart.
              const forgeTarget = forgeTargetFromDetail(parsed)
              if (forge && forgeTarget) {
                // Forge notification navigation. The target is published before
                // any tab switch so the panel picks it up on whichever path it
                // becomes visible — and stamped with its project so a
                // still-mounted panel of another project leaves it alone.
                pollCleared = true
                setPendingForgeTarget({ ...forgeTarget, projectPath })
                if (projectPath && projectPath !== store.state.projectRoot) {
                  hotSwitchProject(projectPath)
                    .then(() => {
                      // Refused switch: the panel on screen is the current
                      // project's and cannot hold this item — drop the target
                      // rather than leave it armed for a later activation.
                      if (store.state.projectRoot !== projectPath) clearPendingForgeTarget()
                    })
                    .catch(() => clearPendingForgeTarget())
                    .finally(() => switchTab('forge'))
                } else {
                  switchTab('forge')
                }
              } else if (mail || mailMessageId) {
                // New-mail notification navigation. Mail is global, so there is
                // no project to switch first. `messageId` is the Android cold-
                // start alias; desktop's nav carries `mailMessageId`.
                pollCleared = true
                const id = mailMessageId ?? messageId
                if (id) {
                  window.dispatchEvent(new CustomEvent('clawbench-open-mail', {
                    detail: { messageId: id },
                  }))
                }
              } else if (taskId) {
                // Task notification navigation
                pollCleared = true
                if (projectPath && projectPath !== store.state.projectRoot) {
                  localStorage.setItem('clawbenchPendingNav', JSON.stringify({ taskId, executionId }))
                  fetch('/api/project', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ path: projectPath }),
                  }).then(() => window.location.reload())
                } else {
                  processPendingTaskNav(taskId, executionId)
                }
              } else if (sessionId) {
                // Session notification navigation
                // Navigation data found — stop polling
                pollCleared = true
                if (messageId) setPendingMessageNavigation(sessionId, messageId)
                if (workflowNode?.nodeId) {
                  requestOpenWorkflowNode({
                    sessionId: workflowNode.runSessionId || sessionId,
                    nodeId: workflowNode.nodeId,
                    name: workflowNode.nodeName || workflowNode.nodeId,
                    execId: workflowNode.execId || '',
                  })
                }
                if (projectPath && projectPath !== store.state.projectRoot) {
                  // Need to switch project first — use hot switch instead of reload
                  hotSwitchProject(projectPath, sessionId)
                } else {
                  processPendingSessionNav(sessionId, messageId)
                }
              }
            }
          } catch {} // and then every 500ms for up to 3 seconds
        })()
      }
      // Poll immediately and then every 500ms for up to 3 seconds
      pollPendingNav()
      let pollCount = 0
      const pollInterval = setInterval(() => {
        if (pollCleared) { clearInterval(pollInterval); return }
        pollPendingNav()
        pollCount++
        if (pollCount >= 6) clearInterval(pollInterval) // 3 seconds total
      }, 500)
    }
})

// ── Ctrl+F / Cmd+F: open context-aware search drawer ──
const _dlg = useDialog()
function openChatSearchDrawer() {
  if (sessionSearchDrawer.isOpen.value) {
    sessionSearchDrawerRef.value?.focusSearchInput()
  } else {
    sessionSearchDrawer.open()
  }
}
function openBrowseSearchDrawer() {
  fileManagerRef.value?.openSearch()
}
/** Ctrl+Shift+F — VSCode's "search in files". Only meaningful while the file
 *  manager panel is the one being worked in. */
function openBrowseContentSearch() {
  fileManagerRef.value?.openContentSearch()
}
function openFileViewSearchDrawer() {
  if (searchDrawer.isOpen.value) {
    fileOverlayRef.value?.focusSearchInput()
  } else if (currentFile.value?.content) {
    searchDrawer.open()
  }
}

// Route the view-pane search request. CodeMirror-rendered files (code,
// markdown raw/editing) use CodeMirror's search panel, and the rendered
// markdown preview uses its inline search bar. Both highlight the header
// search button via viewSearchActive without opening the SearchDrawer; the
// SearchDrawer bottom sheet is only used as a fallback.
function openFileSearch() {
  if (isCodeMirrorFileView.value || isMarkdownRenderedView.value || isHtmlRenderedView.value || isTableRenderedView.value || isPdfFileView.value) {
    viewSearchActive.value = true
    fileOverlayRef.value?.focusSearchInput()
  } else {
    viewSearchActive.value = true
    openFileViewSearchDrawer()
  }
}
function closeViewSearch() {
  viewSearchActive.value = false
  searchDrawer.close()
}
// Header search button click: toggle the search UI (CodeMirror panel or the
// markdown preview inline bar) open/closed.
function toggleViewSearch() {
  if (viewSearchActive.value) {
    // Close. The CodeMirror panel has its own close command — focusing it is
    // idempotent by design (a repeat Ctrl+F must refocus, not dismiss), so it
    // cannot double as the close half. The markdown bar is closed by clearing
    // the state.
    fileOverlayRef.value?.closeSearchInput()
    closeViewSearch()
  } else {
    openFileSearch()
  }
}
function handleCtrlF(e: KeyboardEvent) {
    if (!(e.ctrlKey || e.metaKey) || e.key !== 'f') return
    const target = e.target as HTMLElement | null
    // Modal / project dialog and the terminal own the key outright — check them
    // BEFORE the find-box branch below, or a search field inside a dialog would
    // be hijacked by the app's own routing.
    if (_dlg.state.value.visible || projectDialogOpen.value) return
    // Optional call, not just optional chain: a keydown dispatched on
    // `document` has an EventTarget (not an Element) as its target, and
    // EventTarget has no `closest`. Same guard as the sibling copies in
    // ChatMessageList/ChatPanelContent.
    if (target?.closest?.('.terminal-panel')) return
    // Ctrl+F while one of our own find boxes has focus: keep the keystroke in
    // the app. Falling through to the INPUT bail-out below would let the
    // browser's native find bar open on top of ours.
    if (isAppSearchField(target)) {
        e.preventDefault()
        refocusSearchField(target)
        return
    }
    // Skip when focus is in input/textarea/contenteditable
    const tag = target?.tagName
    if (tag === 'INPUT' || tag === 'TEXTAREA') return
    if (target?.isContentEditable) return

    if (isWideScreen.value) {
        // Focus-aware: route Ctrl+F to the pane the user is working in
        if (activePane.value === PANE_RIGHT) {
            e.preventDefault()
            openChatSearchDrawer()
        } else if (panelIsActive('browse')) {
            e.preventDefault()
            openBrowseSearchDrawer()
        } else if (panelIsActive('view')) {
            e.preventDefault()
            openFileSearch()
        }
        // Left pane focused on a non-searchable tab → native Ctrl+F
    } else if (activeTab.value === 'chat') {
        e.preventDefault()
        openChatSearchDrawer()
    } else if (activeTab.value === 'browse') {
        e.preventDefault()
        openBrowseSearchDrawer()
    } else if (activeTab.value === 'view') {
        e.preventDefault()
        openFileSearch()
    }
    // Other tabs: don't preventDefault — let browser handle Ctrl+F natively
}

/**
 * Ctrl+Shift+F — "search in files" (VSCode's content search).
 *
 * Handled separately from Ctrl+F because the Shift modifier makes `e.key`
 * uppercase ('F'), so the Ctrl+F handler above deliberately ignores it. Only
 * opens when the file manager is the active surface; elsewhere the shortcut is
 * left to the browser.
 */
function handleCtrlShiftF(e: KeyboardEvent) {
    if (!(e.ctrlKey || e.metaKey) || !e.shiftKey || e.key.toLowerCase() !== 'f') return
    const target = e.target as HTMLElement | null
    const tag = target?.tagName
    if (tag === 'INPUT' || tag === 'TEXTAREA') return
    if (target?.isContentEditable) return
    if (target?.closest?.('.terminal-panel')) return
    if (_dlg.state.value.visible || projectDialogOpen.value) return

    const browseActive = isWideScreen.value
        ? activePane.value === PANE_LEFT && panelIsActive('browse')
        : activeTab.value === 'browse'
    if (!browseActive) return

    e.preventDefault()
    openBrowseContentSearch()
}

/**
 * Ctrl/Cmd+G — "go to line" in the file view (issue #547).
 *
 * The CodeMirror keymap cannot be the only binding: it only fires while the
 * editor's contentDOM holds focus, and opening a file does not focus it. This
 * document-level handler covers the initial state, and CodeMirror's own
 * binding covers the focused case (both funnel into the same prompt).
 *
 * Only the file view has line numbers, so every other surface leaves the key
 * alone — the browser's own Ctrl+G (find next) keeps working there.
 */
function handleCtrlG(e: KeyboardEvent) {
    if (!(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey) return
    if (e.key.toLowerCase() !== 'g') return
    // CodeMirror handles Mod-g itself while its contentDOM has focus and marks
    // the event handled. That is the only reliable signal: the contentDOM is
    // `contenteditable="true"` even in read-only mode (CodeMirror uses
    // `EditorState.readOnly`, not the attribute), so an isContentEditable check
    // would skip here and prompt a SECOND time.
    if (e.defaultPrevented) return
    const target = e.target as HTMLElement | null
    const tag = target?.tagName
    if (tag === 'INPUT' || tag === 'TEXTAREA') return
    if (target?.isContentEditable) return
    if (target?.closest?.('.terminal-panel')) return
    if (_dlg.state.value.visible || projectDialogOpen.value) return

    // On a wide screen the file view lives in the left pane; Ctrl+G while the
    // chat pane is the active one must not hijack the browser's find-next.
    const viewActive = isWideScreen.value
        ? activePane.value === PANE_LEFT && panelIsActive('view')
        : panelIsActive('view')
    if (!viewActive) return
    // openGoToLine returns false for rendered previews / media (no line
    // numbers) — leave those to the browser.
    const opened = fileOverlayRef.value?.openGoToLine?.()
    if (!opened) return
    e.preventDefault()
}

 onMounted(() => {
     document.addEventListener('keydown', handleCtrlF)
     document.addEventListener('keydown', handleCtrlShiftF)
     document.addEventListener('keydown', handleCtrlG)
     // Swallow clicks that were really a drag-select (see dragClickGuard). One
     // document-level guard replaces a per-row check that only ever reached four
     // of the ~50 clickable rows containing selectable text.
     stopDragClickGuard = installDragClickGuard()
     // Turns a verified-missing path chip into a filename-search entry point.
     // MUST come after installDragClickGuard: this layer reads
     // `e.defaultPrevented` to tell a drag-select from a real click, and the
     // drag guard is what sets it (it uses stopPropagation, not
     // stopImmediatePropagation, so a same-node listener still runs). Ordering
     // is asserted by inertPathClickWiring.test.ts.
     stopInertPathClick = installInertPathClick()
     // Branch-name chips: opens 项目历史 on that branch (read-only view).
     stopBranchChipClick = installBranchChipClick((branch) => openBranchInHistory(branch, switchTab))
     // External links are rendered as spans (see markedConfig.link), so a tap
     // has to be handled here. Independent of the two layers above — it keys on
     // a class, not on preventDefault — but registered after them so a drag
     // selection is already suppressed by the time it runs.
     stopExternalLinkClick = installExternalLinkClick(useLocalhostUrlClickHandler().handleLocalhostUrlClick)
     stopLocalLinkGuard = initLocalLinkGuard((href, anchor) => {
         const fromChat = !!anchor?.closest('.chat-panel, .chat-panel-content, .chat-message, .chat-messages')
           || (isWideScreen.value ? activePane.value === PANE_RIGHT : activeTab.value === 'chat')
         const fromTask = !!anchor?.closest('.task-panel, .task-overview') || panelIsActive('tasks')
         const fromHistory = !!anchor?.closest('.history-panel') || panelIsActive('history')
         const source = fromChat ? 'chat' : fromTask ? 'task' : fromHistory ? 'history' : undefined
         openFilePath(href, undefined, undefined, source)
     })
     // Safety net: re-seed the full-screen height baseline once mounted and laid
     // out (no keyboard is open before the user opens the terminal).
     if (window.innerHeight > 0) seedFullHeight(window.innerHeight)
 })

let stopLocalLinkGuard: (() => void) | null = null
let stopDragClickGuard: (() => void) | null = null
let stopInertPathClick: (() => void) | null = null
let stopBranchChipClick: (() => void) | null = null
let stopExternalLinkClick: (() => void) | null = null

onUnmounted(() => {
    stopLocalLinkGuard?.()
    stopLocalLinkGuard = null
    stopDragClickGuard?.()
    stopDragClickGuard = null
    stopInertPathClick?.()
    stopInertPathClick = null
    stopBranchChipClick?.()
    stopBranchChipClick = null
    stopExternalLinkClick?.()
    stopExternalLinkClick = null
    activeLineScrollCancel?.()
    stopDockResize()
    stopWideDockResize()
    removeTaskHandler()
    removeBrowserOpenTabHandler()
    stopAndroidBrowserChannel?.()
    stopAndroidBrowserChannel = null
    stopLanScanListener?.()
    stopLanScanListener = null
    removeDataChangedHandler()
    removeWorkflowRunUpdateHandler()
    if (workflowRunUpdateTimer) { clearTimeout(workflowRunUpdateTimer); workflowRunUpdateTimer = null }
    removeCardUpdateHandler()
    removeCompletionHandler()
    completionPopover.reset()
    disposeAndroidBackPress()
    unregisterAppOverlayHandlers()
    window.removeEventListener('clawbench-reconnect', handleReconnect)
    destroyGlobalEvents()
    unregisterAppEventListeners()
    document.removeEventListener('keydown', handleCtrlF)
    document.removeEventListener('keydown', handleCtrlG)
    stopFlushTimer()
})
</script>

<style scoped>
/* SPA hot project switch: fade transition to mask intermediate state */
.app-container {
    transition: opacity var(--duration-base) ease;
}
.app-container.project-switching {
    opacity: 0;
}

.browse-panel {
  position: relative;
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.view-panel {
  position: relative;
  width: 100%;
  height: 100%;
  overflow: hidden;
}

.view-panel-empty {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  color: var(--text-muted);
  overflow: hidden;
}

/* The empty state's own header row carries the same geometry as the shared
   panel-header rule in components.css (height, surface, divider; the horizontal
   inset comes from the shared `--panel-header-pad-x` token rule). It keeps its
   own copy so the empty state's title cannot float with no baseline and no
   bottom border if that shared list ever changes. */
.view-empty-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-shrink: 0;
  height: var(--header-height);
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
}

.view-empty-header-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}

.view-empty-body {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

/* Without recent files the empty state centres in the remaining space. */
.view-panel-empty:not(.has-recent) .view-empty-body {
  align-items: center;
  justify-content: center;
  gap: var(--space-6);
  padding: var(--space-8);
}



/* With recent files: list fills available space, manager button pinned to bottom */
.view-panel-empty.has-recent .view-empty-body {
  align-items: stretch;
  justify-content: flex-start;
  gap: var(--space-6);
  padding: var(--space-7) var(--space-8) var(--space-8);
  text-align: left;
}

.view-panel-empty.has-recent .view-empty-recent {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.view-panel-empty.has-recent .view-empty-recent-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

.view-panel-empty.has-recent .view-empty-manager-btn {
  margin-top: auto;
}

.view-empty-recent-item {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  cursor: pointer;
  text-align: left;
  transition: background var(--duration-base);
}

.view-empty-recent-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.view-empty-recent-item:hover {
  background: var(--bg-hover, rgba(128, 128, 128, 0.1));
}

.view-empty-recent-item:active {
  background: var(--bg-active, rgba(128, 128, 128, 0.18));
}

.view-empty-recent-name {
  color: var(--text-primary);
  font-size: var(--font-size-md);
  line-height: 1.3;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.view-empty-recent-remove {
  display: flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  transition: color var(--duration-base), background var(--duration-base);
}

.view-empty-recent-item:hover .view-empty-recent-remove {
  color: var(--text-secondary);
}

.view-empty-recent-remove:focus-visible {
  color: var(--text-secondary);
}

.view-empty-recent-remove:hover,
.view-empty-recent-remove:focus-visible {
  color: var(--color-red, #ef4444);
  background: color-mix(in srgb, var(--color-red, #ef4444) 12%, transparent);
}

.view-empty-recent-dir {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  line-height: 1.3;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Wide-screen split panes — positioned ancestors for the absolute TabPanels */
.col-left,
.col-right {
    position: relative;
    height: 100%;
}
/* Overlays scoped to the right pane are mounted inside it; isolate their
   stacking context so they cannot paint over the app header/split divider. */
.col-right {
    isolation: isolate;
}
/* 左栏是「页签栏（宽屏）+ 面板内容」两行：页签栏 flex:none，下面这一块吃掉剩下
   的高度并当 TabPanel 的定位祖先。窄屏没有页签栏，这一块照旧占满整栏。 */
.col-left {
    display: flex;
    flex-direction: column;
}
.col-left-body {
    position: relative;
    flex: 1;
    min-height: 0;
}
.col-right {
    display: flex;
    flex-direction: row;
}
.col-right-chat {
    position: relative;
    flex: 1;
    min-width: 0;
    height: 100%;
    display: flex;
    flex-direction: column;
}
/* Chat title bar: scoped to the chat column (see .chat-col below). */
.chat-title-bar {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    gap: var(--space-4);
    padding: var(--space-1) var(--space-4);
    height: var(--header-height);
    background: var(--bg-secondary, #fff);
    border-bottom: 1px solid var(--border-color, rgba(0, 0, 0, 0.12));
    overflow: hidden;
    white-space: nowrap;
}
/* 顶栏三态里只读两态的样式（docs/plans/2026-12-27-session-readonly-shell-design.md）：
   顶栏还是同一个元素，只换底色、底边与左缘 3px 色条 —— 定时任务跟主题强调色走，
   归档用中性灰。右侧的侧栏按钮位置不变。 */
.chat-title-bar[data-state="scheduled"] {
    --titlebar-state-accent: var(--accent-color, #0066cc);
    background: color-mix(in srgb, var(--titlebar-state-accent) 8%, var(--bg-secondary));
    border-bottom-color: color-mix(in srgb, var(--titlebar-state-accent) 30%, var(--border-color));
    box-shadow: inset 3px 0 0 color-mix(in srgb, var(--titlebar-state-accent) 70%, transparent);
    padding-left: calc(var(--space-4) + 3px);
}
.chat-title-bar[data-state="archived"] {
    --titlebar-state-accent: var(--text-muted, #6c757d);
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
    box-shadow: inset 3px 0 0 color-mix(in srgb, var(--titlebar-state-accent) 55%, transparent);
    padding-left: calc(var(--space-4) + 3px);
}
/* Session-switch skeleton in the chat title bar. Geometry only — the fill and
   shimmer come from the global .skeleton-block primitive (web/css/components.css),
   shared with the message-area ChatSkeleton. */
.chat-title-skeleton-avatar {
    width: calc(22 * var(--dp));
    height: calc(22 * var(--dp));
}

.chat-title-skeleton-title {
    width: calc(140 * var(--dp));
    height: calc(14 * var(--dp));
}

/* The agent icon + name in the chat title bar, made clickable (opens that
   agent's config page). `.bs-header-title` is an inline-flex row, so this button
   joins the row without disturbing the header's layout; negative margins keep
   the icon in the same optical position it occupied as a bare glyph and give the
   hit area a little padding without growing the row. `flex: 0 1 auto` (NOT
   `flex-shrink: 1` with `max-width: 100%`) caps the button at its content width
   so it can never grow across the divider into the session title — the two have
   different click actions, so their hit areas must not overlap. It does not
   shrink either: when the bar is narrow the session title is what gives way
   (see .chat-title-name-btn), never the agent entry or the pencil. */
.chat-title-agent-btn {
    flex: 0 0 auto;
    min-width: 0;
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    padding: calc(2 * var(--dp)) calc(4 * var(--dp));
    margin: calc(-2 * var(--dp)) calc(-4 * var(--dp));
    border: none;
    background: none;
    color: inherit;
    font: inherit;
    cursor: pointer;
    border-radius: var(--radius-sm);
    transition: background var(--duration-base), opacity var(--duration-base);
}
.chat-title-agent-name {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}
@media (hover: hover) {
    .chat-title-agent-btn:hover {
        background: rgba(0, 102, 204, 0.1);
    }
}
.chat-title-agent-btn:active {
    opacity: 0.6;
}
/* Session title + rename pencil, same pattern and look as the workflow
   canvas name button (.wf-name-btn in WorkflowCanvas.vue): one clickable row
   holding the title text and a 12dp pencil right after it; hover/focus adds
   a 1px border + light fill + rounded corners, the text colour stays. The
   button is sized to its content with an 80dp floor — the title text is the
   only part that shrinks (ellipsis), the pencil is flex:none so it stays even
   when the bar is tight. */
.chat-title-name-btn {
    flex: 0 1 auto;
    min-width: calc(80 * var(--dp));
    max-width: 100%;
    display: inline-flex;
    align-items: center;
    gap: 4px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-secondary);
    font-size: var(--font-size-sm);
    font-weight: var(--font-weight-medium);
    padding: calc(3 * var(--dp)) var(--space-2);
    cursor: pointer;
    min-height: 0;
}
.chat-title-name-btn:hover,
.chat-title-name-btn:focus-visible {
    border-color: var(--border-color);
    background: color-mix(in srgb, var(--text-primary) 10%, var(--bg-secondary));
    outline: none;
}
.chat-title-name-btn:focus-visible {
    outline: 2px solid var(--accent-color, #0066cc);
    outline-offset: 1px;
}
.chat-title-name-text {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}
.chat-title-name-btn > svg {
    flex: none;
    color: var(--text-secondary);
}
/* Re-open button for the collapsed session sidebar, right-most in the bar.
   Icon-only box, muted at rest, accent on hover/focus; owns `margin-left: auto`
   so it is the only control pushed to the right edge. */
.chat-title-sidebar-btn {
    margin-left: auto;
    flex-shrink: 0;
    width: calc(24 * var(--dp));
    height: calc(24 * var(--dp));
    padding: 0;
    border: none;
    background: none;
    color: var(--text-muted, #999);
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-xs);
    transition: background var(--duration-base), color var(--duration-base);
}
@media (hover: hover) {
    .chat-title-sidebar-btn:hover {
        color: var(--accent-color, #0066cc);
        background: rgba(0, 102, 204, 0.1);
    }
}
.chat-title-sidebar-btn:focus-visible {
    color: var(--accent-color, #0066cc);
    background: rgba(0, 102, 204, 0.1);
    outline: 2px solid var(--accent-color, #0066cc);
    outline-offset: 1px;
}
/* Chat column + session sidebar live in this row below the right pane top. */
.chat-panel-row {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: row;
}
/* Chat column: title bar stacked above the chat tab panel. Keeping the title
   bar scoped here (not spanning the whole right pane) lets the session
   sidebar render full-height beside it. */
.chat-col {
    position: relative;
    flex: 1;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
}
/* Chat tab panel fills the chat column below the title bar (instead of the
   global absolute inset:0 .tab-panel default which would cover the sidebar). */
.chat-col > .chat-tab-panel {
    position: relative;
    flex: 1;
    min-width: 0;
    min-height: 0;
}

/* Drag file/dir onto the chat column (wide-screen) — highlight the drop target */
.chat-drop-active::after {
    content: '';
    position: absolute;
    inset: 0;
    border: 2px dashed var(--accent-color, #0066cc);
    border-radius: 0;
    background: color-mix(in srgb, var(--accent-color, #0066cc) 6%, transparent);
    pointer-events: none;
    z-index: 10;
}

.chat-drop-hint {
    position: absolute;
    left: 50%;
    top: 50%;
    transform: translate(-50%, -50%);
    display: flex;
    align-items: center;
    gap: var(--space-3);
    padding: var(--space-5) calc(18 * var(--dp));
    border-radius: var(--radius-full);
    background: var(--bg-primary);
    border: 1px solid var(--accent-color, #0066cc);
    box-shadow: 0 calc(4 * var(--dp)) calc(16 * var(--dp)) rgba(0, 0, 0, 0.15);
    color: var(--accent-color, #0066cc);
    font-size: var(--font-size-lg);
    font-weight: var(--font-weight-semibold);
    pointer-events: none;
    z-index: 11;
}

/* When chat keyboard is open on iOS/PWA (no adjustResize), shrink the app container
   from the bottom so content stays above the keyboard. */
.chat-keyboard-open {
    bottom: v-bind(chatKeyboardHeight + 'px') !important;
}

/* When terminal keyboard is open in PWA standalone / iOS (no adjustResize),
   shrink the app container from the bottom so the terminal content stays
   above the keyboard. On Android native (adjustResize), innerHeight shrinks
   automatically so this class is not applied. */
.terminal-keyboard-open {
    bottom: v-bind(terminalKeyboardHeight + 'px') !important;
}

.bottom-dock-wrapper {
    flex-shrink: 0;
    -webkit-tap-highlight-color: transparent;
    user-select: none;
}

/* Wide-screen vertical dock (left edge) — VS Code activity-bar style */
.wide-dock {
    flex-shrink: 0;
    width: calc(48 * var(--dp));
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: flex-start;
    background: var(--bg-primary);
    border-right: 1px solid var(--border-color);
    -webkit-tap-highlight-color: transparent;
    user-select: none;
}

.wide-dock-center {
    position: relative;
    flex: 1 1 auto;
    min-height: 0;
    width: 100%;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--space-6);
    /* Keep in sync with the JS constant WIDE_DOCK_PAD_TOP_DESIGN — the absolute
       active indicator offsets by the same design value (through `dp()`). */
    padding-top: calc(v-bind(WIDE_DOCK_PAD_TOP_DESIGN) * var(--dp));
    /* Only the entries that fit the measured height render inline; the rest go
       to the overflow flyout. `auto` is a last-resort fallback for a window so
       short that even one button cannot fit (the scrollbar stays hidden). */
    overflow-y: auto;
    scrollbar-width: none;
}
.wide-dock-center::-webkit-scrollbar {
    display: none;
}

/* Collapsed-chat rail — the 30px strip left at the right edge when the chat
   pane is hidden. It replaces a floating restore button: a rail keeps the
   boundary the user just collapsed, so the pane reads as "pushed aside"
   rather than "gone", and it leaves room for the unread count.

   Positioned over `.content-area` (the SplitView already fills it, and the
   right pane is `display:none`), so it occupies the exact edge the chat pane
   used to sit on. `--dp`-based width so it follows the interface scale, but
   capped: the rail is a target, not content, and 30px is still narrow — at
   2× it must not eat 60px of the editor. (24dp was too cramped once the
   vertical pane label went in.)

   Colour follows the same recipe as the divider handles: mix `--text-primary`
   into the pane colour instead of assuming `--bg-tertiary` differs from
   `--bg-secondary` (design-guide red line 4). */
.chat-rail {
    position: absolute;
    top: 0;
    right: 0;
    bottom: 0;
    z-index: 4;
    width: min(calc(30 * var(--dp)), 36px);
    padding: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    border: none;
    border-left: 1px solid color-mix(in srgb, var(--text-primary) 22%, transparent);
    background: color-mix(in srgb, var(--text-primary) 6%, var(--bg-secondary));
    color: var(--text-secondary);
    cursor: pointer;
    -webkit-tap-highlight-color: transparent;
    transition: background var(--duration-base), color var(--duration-base);
    /* "Raised" edge: a soft shadow spilling left over the panel plus a 1px
       inner highlight on the left rim make the strip read as a surface sitting
       in front of the pane, not a flat painted band. The highlight is a tint of
       the theme's own text colour (not a fixed white) so it works on all 36
       themes and both bases; the shadow is the same recipe the modals use. */
    box-shadow:
        inset 1px 0 0 color-mix(in srgb, var(--text-primary) 10%, transparent),
        calc(-2 * var(--dp)) 0 calc(10 * var(--dp)) color-mix(in srgb, #000 22%, transparent);
}
/* Light bases: black at 22% on a near-white pane reads as a smudge, so halve
   it and keep the rim highlight (it is the light theme's own text colour). */
[data-theme-base="light"] .chat-rail {
    box-shadow:
        inset 1px 0 0 color-mix(in srgb, var(--text-primary) 8%, transparent),
        calc(-2 * var(--dp)) 0 calc(10 * var(--dp)) color-mix(in srgb, #000 10%, transparent);
}
/* The icon sits at the vertical centre, where the eye lands, and stays put
   when the badge appears — the badge is absolutely positioned around it
   instead of joining the flex flow. The column layout stacks the vertical
   label under the glyph. */
.chat-rail-icon {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: calc(6 * var(--dp));
}
.chat-rail-icon svg {
    flex: none;
    width: calc(16 * var(--dp));
    height: calc(16 * var(--dp));
}
/* Vertical pane label: "聊天" / "Chat".
   CJK: stacked one character per line with flex (`.chat-rail-label--stack`)
   instead of `writing-mode: vertical-rl` — some Chromium builds collapse CJK
   vertical text to a few px tall and overlap the glyphs (missing vertical font
   metrics), which is what made the label unreadable. One character per line
   renders identically everywhere.
   Latin: `sideways` lays the whole word on its side, the conventional vertical
   label for a Latin script. */
.chat-rail-label {
    flex: none;
    font-size: calc(11 * var(--dp));
    line-height: 1;
    color: inherit;
}
.chat-rail-label--stack {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: calc(2 * var(--dp));
}
.chat-rail-label--stack span {
    display: block;
    line-height: 1;
}
.chat-rail-label--sideways {
    writing-mode: vertical-rl;
    text-orientation: sideways;
    letter-spacing: calc(0.5 * var(--dp));
}
/* Unread count above the icon, centred inside the rail.
   The rail is only 30px wide and flush against the viewport edge, so neither of
   the dock's conventions works here: hanging the badge off the icon's right
   (`right: -6dp`, what `.dock-badge-count` does) would clip it against the
   window edge, and growing it leftwards would spill over the panel content the
   rail sits next to. Stacking it above the icon keeps every part of the
   affordance inside the rail — which is also why the padding is tightened:
   the widest case ("99+") is 25px at the shared `.count-badge` metrics and has
   to fit in the rail. */
.chat-rail-badge {
    position: absolute;
    left: 50%;
    bottom: calc(100% + var(--space-1));
    transform: translateX(-50%);
    padding: 0 1px;
    background: var(--accent-color);
    color: var(--bg-primary);
    font-weight: var(--font-weight-bold);
    pointer-events: none;
}
@media (hover: hover) {
    .chat-rail:hover {
        color: var(--accent-color);
        background: color-mix(in srgb, var(--accent-color) 12%, var(--bg-secondary));
    }
}
.chat-rail:focus-visible {
    outline: 2px solid var(--accent-color);
    outline-offset: -2px;
}

/* The rail is an overlay on the content area's right edge, so the pane under
   it must give up exactly that width — otherwise the rail covers the last 30px
   of whatever the left pane is showing (a file list's rightmost column, a
   terminal's last characters). Padding (not a smaller SplitView) keeps the
   divider geometry untouched while the chat pane is hidden. */
.content-area.has-chat-rail {
    padding-right: min(calc(30 * var(--dp)), 36px);
}

/* VS Code activity-bar style active highlight: faint translucent theme tint
   spanning the dock width + a thin theme-colored bar on the left edge.
   Scoped under .wide-dock so it outranks the base .dock-active-indicator
   (same single-class specificity — a bare .wide-dock-active-indicator would
   lose to the later base rule and render as the circular water-drop). */
.wide-dock .wide-dock-active-indicator {
    position: absolute;
    left: 0;
    top: 0;
    width: 100%;
    height: calc(34 * var(--dp));
    border-radius: 0;
    background: color-mix(in srgb, var(--accent-color) 12%, transparent);
    /* Base uses a springy overshoot (for the bottom-dock water-drop); a smooth
       ease-out reads better on a full-width highlight. */
    transition: transform var(--duration-slow) cubic-bezier(0.16, 1, 0.3, 1);
}
.wide-dock .wide-dock-active-indicator::before {
    content: '';
    position: absolute;
    left: 0;
    top: 0;
    bottom: 0;
    width: calc(3 * var(--dp));
    background: var(--accent-color);
}

.bottom-dock {
    display: flex;
    align-items: center;
    justify-content: center;
    padding: var(--space-3) var(--space-4);
    background: var(--bg-primary);
    /* The top seam separates the dock from the content above. A bottom drawer
       lands exactly on this edge, so the seam would be wedged between two
       near-identical dark surfaces and read as a 1px gap — visibly a bright
       strip on high-DPR phones. While a drawer covers the edge it owns the
       boundary, so the seam is not drawn (see utils/drawerStack.ts). */
    border-top: v-bind("hasOpenDrawer ? 'none' : '1px solid color-mix(in srgb, var(--border-color) 40%, transparent)'");
    border-bottom: 1px solid color-mix(in srgb, var(--border-color) 40%, transparent);
}

/* ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
   Android WebView GPU ghost — dock side (clip only, NO layer)
   ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
   Symptom this prevents: a thin strip of the dock (most recognisably the
   orange active-tab disc) appearing just below a finished reply's action bar,
   in the gap between the message list and the composer; only a reload or a
   session switch cleared it.

   The pixels come from the dock, which is a sibling subtree of the chat panel.
   `contain: paint` clips the dock's descendants to the dock's own box, so they
   cannot be painted above it.

   ⚠️ Do NOT add `will-change: transform` back here. That was the earlier fix
   and it is the bug being removed tree-wide (see the single boundary in
   ChatPanelContent.vue): a promoted element that changes size is exactly what
   this WebView mis-draws as a stretched stale texture. The dock's height does
   change when badges/labels appear, so promoting it reintroduces the class of
   ghost instead of fixing it. Scoped to [data-webview-mode], which is set on
   the Android WebView ONLY — the Electron desktop shell reports isAppMode too,
   but has no such compositor bug (see WEBVIEW_MODE_ATTR in useAppMode.ts).
   ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━ */
:root[data-webview-mode] .bottom-dock-wrapper {
    contain: paint;
}

.dock-safe-area {
    height: env(safe-area-inset-bottom, 0);
}

.dock-center {
    display: flex;
    align-items: center;
    gap: var(--space-6);
    position: relative;
    /* Use margin:auto instead of justify-content:center so absolute-positioned
       indicator at left:0 aligns exactly with the first button */
    margin-inline: auto;
    width: fit-content;
}

/* Water-drop sliding indicator — accent background that drifts to the active button */
.dock-active-indicator {
    position: absolute;
    width: calc(34 * var(--dp));
    height: calc(34 * var(--dp));
    border-radius: 50%;
    background: var(--accent-color);
    /* Water-drop feel: slightly overshoot then settle */
    transition: transform 0.35s cubic-bezier(0.34, 1.56, 0.64, 1);
    z-index: 0;
    pointer-events: none;
}

/* Overflow menu */
.dock-overflow-wrapper {
    position: relative;
}

.dock-overflow-popup {
    background: var(--bg-elevated, var(--bg-primary));
    border: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
    border-radius: var(--radius-lg);
    padding: var(--space-2);
    box-shadow: 0 calc(4 * var(--dp)) calc(16 * var(--dp)) rgba(0, 0, 0, 0.2);
    z-index: var(--z-popover);
    min-width: calc(140 * var(--dp));
}

/* Bottom-dock overflow menu: the ROOT keeps the pointer arrow and the frame,
   an inner box scrolls the rows. The root's `max-height` arrives inline from
   `overflowPopupStyle`; handing `min-height: 0` + `flex` to the body is what
   lets the rows give up height instead of overflowing the frame. Using a
   scrollbar on the root instead would scroll the ::after arrow away from the
   dock button it points at. */
.dock-overflow-popup--stack {
    display: flex;
    flex-direction: column;
}

.dock-overflow-popup-body {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
}

.dock-overflow-popup::after {
    content: '';
    position: absolute;
    bottom: calc(-6 * var(--dp));
    right: calc(14 * var(--dp));
    width: calc(12 * var(--dp));
    height: calc(12 * var(--dp));
    background: var(--bg-elevated, var(--bg-primary));
    border-right: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
    border-bottom: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
    transform: rotate(45deg);
}

/* Wide-dock flyout: opens to the RIGHT of the rail, so the pointer sits on the
   popup's left edge instead of its bottom edge. */
.dock-overflow-popup--side::after {
    bottom: calc(12 * var(--dp));
    left: calc(-6 * var(--dp));
    right: auto;
    border-right: none;
    border-left: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
    border-bottom: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
}

/* Popup transition */
.dock-popup-enter-active {
    transition: opacity var(--duration-base) ease, transform var(--duration-base) ease;
}
.dock-popup-leave-active {
    transition: opacity var(--duration-fast) ease, transform var(--duration-fast) ease;
}
.dock-popup-enter-from,
.dock-popup-leave-to {
    opacity: 0;
    transform: translateY(calc(4 * var(--dp))) scale(0.95);
}
</style>
