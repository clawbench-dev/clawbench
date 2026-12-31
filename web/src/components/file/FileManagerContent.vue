<template>
  <div ref="rootEl" class="file-manager-content" @paste="onPaste">
    <!-- Dir nav -->
    <div id="dirNav" class="dir-nav">
      <!-- Top toolbar. Shows the browse toolbar, or the multi-select toolbar
           while multi-select is active (the resident search bar sits below). -->
      <div ref="dirToolbarRef" class="dir-toolbar">
        <span class="panel-header-icon" aria-hidden="true"><FolderOpen :size="16" /></span>
        <!-- Multi-select toolbar — replaces the browse toolbar while
             multi-select is active, reusing the exact top-toolbar chrome so the
             header never changes height. -->
        <div v-if="multiSelect.active" class="dir-toolbar-btns ms-toolbar-btns" v-tip>
          <button class="toolbar-btn" :title="t('file.multiSelect.exit')" @click="exitMultiSelect">
            <X :size="16" />
          </button>
          <span class="ms-toolbar-text">{{ multiSelect.selected.size > 0 ? t('file.multiSelect.selectedCount', { n: multiSelect.selected.size }) : t('file.multiSelect.tapToSelect') }}</span>
          <button class="ms-select-all-btn" @click="toggleSelectAll">
            {{ isAllSelected ? t('file.multiSelect.deselectAll') : t('file.multiSelect.selectAll') }}
          </button>
          <button class="toolbar-btn" :disabled="multiSelect.selected.size === 0" :title="t('file.context.copy')" @click="doBatchCopy">
            <Copy :size="16" />
          </button>
          <button class="toolbar-btn" :disabled="multiSelect.selected.size === 0" :title="t('file.context.cut')" @click="doBatchCut">
            <Scissors :size="16" />
          </button>
          <button class="toolbar-btn" :disabled="multiSelect.selected.size === 0" :title="t('file.multiSelect.archive')" @click="doBatchArchive">
            <Package :size="16" />
          </button>
          <button v-if="isNativeApp && allSelectedAreFiles" class="toolbar-btn" :disabled="multiSelect.selected.size === 0" :title="t('file.multiSelect.share')" @click="doBatchShare">
            <Share2 :size="16" />
          </button>
          <button class="toolbar-btn ms-toolbar-danger is-danger" :disabled="multiSelect.selected.size === 0" :title="t('common.delete')" @click="doBatchDelete">
            <Trash2 :size="16" />
          </button>
        </div>
        <ActionBar v-else ref="browseToolbarRef" class="dir-toolbar-btns" mode="menu" size="bar" v-tip>
          <!-- No `.active` tint: the sort choice is remembered across sessions, so
               an "on" look would leave this one button in the accent colour for
               good while the rest of the row stays neutral. Direction is already
               told by the icon, and the open menu marks the chosen field. -->
          <button ref="sortBtnRef" class="toolbar-btn" @click="sortMenuOpen = !sortMenuOpen" :title="t('file.sortDefault')">
            <ArrowDownAz v-if="!sortField || sortDir === 'asc'" :size="16" />
            <ArrowUpZa v-else :size="16" />
          </button>
          <Teleport to="body">
            <div v-if="sortMenuOpen" class="toolbar-dropdown" :style="sortMenuStyle" @click.stop>
            <button class="toolbar-dropdown-item" :class="{ active: sortField === 'name' }" @click="onSortSelect('name')">
              <ArrowDownAz :size="14" />
              <span>{{ t('file.sortByName') }}</span>
              <ChevronUp v-if="sortField === 'name' && sortDir === 'asc'" :size="12" class="sort-dir-icon" />
              <ChevronDown v-else-if="sortField === 'name' && sortDir === 'desc'" :size="12" class="sort-dir-icon" />
            </button>
            <button class="toolbar-dropdown-item" :class="{ active: sortField === 'time' }" @click="onSortSelect('time')">
              <Clock :size="14" />
              <span>{{ t('file.sortByTime') }}</span>
              <ChevronUp v-if="sortField === 'time' && sortDir === 'asc'" :size="12" class="sort-dir-icon" />
              <ChevronDown v-else-if="sortField === 'time' && sortDir === 'desc'" :size="12" class="sort-dir-icon" />
            </button>
            <button class="toolbar-dropdown-item" :class="{ active: sortField === 'type' }" @click="onSortSelect('type')">
              <FileText :size="14" />
              <span>{{ t('file.sortByType') }}</span>
              <ChevronUp v-if="sortField === 'type' && sortDir === 'asc'" :size="12" class="sort-dir-icon" />
              <ChevronDown v-else-if="sortField === 'type' && sortDir === 'desc'" :size="12" class="sort-dir-icon" />
            </button>
            <button class="toolbar-dropdown-item" :class="{ active: sortField === 'size' }" @click="onSortSelect('size')">
              <HardDrive :size="14" />
              <span>{{ t('file.sortBySize') }}</span>
              <ChevronUp v-if="sortField === 'size' && sortDir === 'asc'" :size="12" class="sort-dir-icon" />
              <ChevronDown v-else-if="sortField === 'size' && sortDir === 'desc'" :size="12" class="sort-dir-icon" />
            </button>
          </div>
          </Teleport>
          <RefreshButton icon="RotateCw" :size="16" class="toolbar-btn" :loading="dirRefreshing" :disabled="dirRefreshing" :title="t('nav.refresh')" @click="triggerRefresh()">
          </RefreshButton>
          <!-- Favorites sits beside refresh: both act on the directory that is
               currently open, not on a file row. -->
          <!-- Always a hollow star: a filled one would read as "this folder is
               bookmarked", but the button opens a list, it does not show the
               current state. -->
          <button class="toolbar-btn" data-action="favorites" :title="t('file.favorite.title')" @click="openFavorites">
            <Star :size="16" />
          </button>
          <button v-if="!inArchiveDir" class="toolbar-btn" @click="doNewFile()" :title="t('file.context.newFile')">
            <FilePlus :size="16" />
          </button>
          <button v-if="!inArchiveDir" class="toolbar-btn" @click="doNewFolder()" :title="t('file.context.newFolder')">
            <FolderPlus :size="16" />
          </button>
          <button v-if="!inArchiveDir" class="toolbar-btn" :disabled="dirUploading" @click="triggerUpload()" :title="t('file.uploadHere')">
            <Upload :size="16" />
          </button>
          <button v-if="!isAndroidApp && !inArchiveDir" class="toolbar-btn" :disabled="dirUploading" @click="triggerFolderUpload()" :title="t('file.uploadFolder')">
            <FolderUp :size="16" />
          </button>
          <button class="toolbar-btn" @click="openContentSearch()" :title="t('file.contentSearch.button')">
            <SearchCode :size="16" />
          </button>
          <!-- The glyph states which mode is ON (the same convention as the
               preview / multi-select toggles beside it); the title names the
               mode a click switches to. Showing the NEXT mode's glyph made the
               button look like it was describing a state it was not in. -->
          <button class="toolbar-btn" :data-view-mode="viewMode" @click="toggleViewMode" :title="viewSwitchTitle" :aria-label="viewSwitchTitle">
            <Network v-if="viewMode === 'tree'" :size="16" />
            <LayoutList v-else-if="viewMode === 'list'" :size="16" />
            <LayoutGrid v-else :size="16" />
          </button>
          <button v-if="viewMode === 'tree'" class="toolbar-btn" :disabled="treeExpandButtonDisabled" :title="treeExpandButtonTitle" @click="toggleTreeExpandAll">
            <LoadingIndicator v-if="treeExpandAllLoading" size="sm" inline />
            <ChevronsDownUp v-else-if="treeShowsCollapse" :size="16" />
            <ChevronsUpDown v-else :size="16" />
          </button>
          <button class="toolbar-btn" :class="{ active: filePreviewMode }" @click="togglePreviewMode()" :title="filePreviewMode ? t('file.previewModeOff') : t('file.previewModeOn')">
            <ScanEye :size="16" />
          </button>
          <button class="toolbar-btn" :class="{ active: multiSelect.active }" @click="toggleMultiSelectWithToast" :title="multiSelect.active ? t('file.multiSelect.exit') : t('file.multiSelect.enter')">
            <CheckSquare :size="16" />
          </button>
          <button class="toolbar-btn" @click="toggleHiddenWithToast" :title="showHidden ? t('file.hideHiddenFiles') : t('file.showHiddenFiles')">
            <EyeOff v-if="!showHidden" :size="16" />
            <Eye v-else :size="16" />
          </button>
        </ActionBar>
      </div>

      <!-- Breadcrumb (multi-select info is merged into the bottom bar so the
           directory context is never obscured). Shown at the project root too:
           the breadcrumb then carries the current location plus the copy-path
           button, which is the only place to grab the absolute root. -->
      <div v-if="showDirNav" class="dir-nav-bottom">
        <!-- Disabled at a filesystem root: dirName("/") is "/", so the walk-up
             is a no-op. Leaving it enabled there offers an affordance that
             silently does nothing. -->
        <button
          class="dir-up-btn"
          :disabled="!hasParentDir"
          :title="upTitle"
          @click="goToParentDir"
        >
          <ArrowLeft :size="14" />
        </button>
        <DirBreadcrumb :path="breadcrumbPath" @navigate="$emit('navigateDir', $event)" />
        <!-- "Go to a path" lives here, not in the toolbar: it acts on the location
             the breadcrumb states, and in the toolbar it was one more icon button
             competing for a slot that keeps folding it into the "more" menu.
             `CornerUpRight` because it reads as "leave here and land somewhere
             else"; the previous `FolderSearch` was read as a second search (the
             row already has content search and the filename filter). -->
        <button class="dir-jump-btn jump-btn" @click="jumpOpen = true" :title="t('jump.button')">
          <CornerUpRight :size="14" />
        </button>
        <!-- Explicit label beside the breadcrumb: the orange Home crumb alone
             is a colour cue, which is not enough to state "you are outside the
             project" (and is invisible to screen readers). -->
        <ExternalBadge v-if="isExternalDir" kind="dir" class="dir-nav-external" />
      </div>
    </div>

    <!-- Hidden file input for upload -->
    <input type="file" ref="uploadInputRef" @change="onUploadFileSelect" style="display:none" multiple />

    <!-- Hidden directory input for folder upload (Chromium only: web + Electron) -->
    <input v-if="!isAndroidApp" type="file" ref="folderInputRef" @change="onFolderUploadSelect" style="display:none" webkitdirectory multiple />

    <!-- Upload progress bar (byte-based bar + count progress below) -->
    <UploadProgressBar
      :visible="dirUploading"
      :progress="dirUploadProgress"
      :done="dirUploadDone"
      :total="dirUploadTotal"
      :speed="dirUploadSpeed"
      @cancel="cancelDirUpload"
    />

    <!-- File listing + (optional) docked preview pane. When the preview switch
         is on and something is previewed this becomes a draggable split. The
         axis is decided by the panel's WIDTH alone, for tree / list / grid and
         for a file preview alike: a wide panel puts the pane on the right (the
         same left-file / right-content arrangement as the project-history
         panel), a narrow one keeps it below so two cramped columns never
         show. When preview is off the wrappers are display:contents and the
         listing fills the panel as before. -->
    <SplitView
      class="fm-split"
      :class="{ 'fm-split--columns': previewColumnSplit }"
      :orientation="previewColumnSplit ? 'horizontal' : 'vertical'"
      :enabled="previewPaneEnabled"
      :ratio="previewSplitRatio"
      :min-left="previewColumnSplit ? listPaneMinWidth : previewPaneMinTop"
      :min-right="previewColumnSplit ? contentPaneMinWidth : previewPaneMinBottom"
      :title="t('file.previewPaneResize')"
      @update:ratio="onPreviewRatioChange"
    >
      <!-- Dynamic slot names: Vue 3.5 binds #[expr] at runtime, so one copy of
           each pane serves both axes — SplitView only renders #top/#bottom or
           #left/#right depending on orientation. Duplicating the ~400-line
           file list would drift the moment either view changed. -->
      <template #[firstPaneSlot]>
    <!-- File list / grid area wrapper — non-scrolling, so overlays (loading,
         paste) stay fixed over the visible viewport instead of scrolling away
         with the list content -->
    <div class="file-list-area">
    <!-- Search result count header (fixed above the scrollable list/grid) -->
    <!-- Hidden at zero: the empty state below already says nothing matched,
         and 「找到 0 个文件」 on top of it was a second, redundant headline. -->
    <div v-if="searchHasQuery && search.state.total > 0 && !(search.state.searching && search.state.results.length === 0)" class="fs-results-count">
      {{ search.state.truncated ? t('file.search.resultCountPlus', { limit: search.getDisplayLimit() }) : t('file.search.resultCount', { count: search.state.total }) }}
    </div>
    <!-- File tree (whole-directory tree, same skeleton as project history) -->
    <div v-if="effectiveView === 'tree'" class="file-tree" ref="fileTreeRef"
      @click="handleItemClick"
      @dblclick="handleItemDblClick"
      @contextmenu.prevent="handleCtxMenu"
      v-long-press="onContainerLongPress"
      @dragenter.prevent="onDragEnter"
      @dragover.prevent="onContainerDragOver"
      @dragleave="onDragLeave"
      @drop.prevent="onDrop"
      @dragend="onDragEnd"
    >
      <div v-if="activeTreeLoading" class="ft-loading">{{ t('common.loading') }}</div>
      <div v-else-if="activeTreeError" class="ft-error">
        <span>{{ t('file.treeLoadError') }}</span>
        <button class="fbtn" @click="fileTree.loadRoot(props.currentDir || '')">{{ t('common.retry') }}</button>
      </div>
      <EmptyState v-else-if="!activeTreeRoots.length" :icon="FolderOpen" :title="t('file.noFiles')" />
      <template v-else>
        <FileTreeView
          :nodes="activeTreeRoots"
          :root-dir="treeIsSearch ? '' : (props.currentDir || '')"
          :icon-size="28"
          :load-children="treeIsSearch ? null : fileTree.ensureLoaded"
          :drop-target-path="dropTargetPath || ''"
          :draggable="isWideScreen"
          :sort-field="sortField || ''"
          :sort-dir="sortDir || 'asc'"
          :search-mode="treeIsSearch"
          @dragstart="({ node, path }, ev) => onItemDragStart({ name: node.name, type: 'dir', path }, ev)"
          @dir-focus="treeFocusPath = $event"
          @expansion-change="treeAllExpanded = $event"
        >
          <template #leaf="{ node, path }">
            <div
              class="file-item ft-leaf"
              :draggable="isWideScreen"
              @dragstart="onItemDragStart({ name: node.name, type: node.file?.type === 'dir' ? 'dir' : 'file', path, size: node.file?.size }, $event)"
              :class="{
                active: multiSelect.active ? multiSelect.selected.has(path) : selectedPath === path,
                'ctx-highlight': ctxMenu.visible && ctxMenu.entry?.path === path,
                'cut-item': isCutItem(path),
              }"
              :data-action="node.file?.type === 'dir' ? 'dir' : 'file'"
              :data-path="path"
              :title="path"
            >
              <div class="file-icon-wrap">
                <FileIcon :path="node.path" :is-dir="node.file?.type === 'dir'" :size="28" class="file-icon" />
              </div>
              <div class="file-info">
                <span class="file-name" v-if="node.file?.matchedIndices" v-html="highlightName(node.name, node.file.matchedIndices)"></span>
                <span class="file-name" v-else>{{ node.name }}</span>
                <span v-if="showResultPath && node.file?.parentDir" class="file-parent-dir" :title="node.file.parentDir">{{ node.file.parentDir }}</span>
              </div>
              <span class="file-meta">{{ treeMetaText(node) }}</span>
              <button
                class="file-fav-btn"
                :class="{ active: isFavorited(path) }"
                :data-fav-path="path"
                :title="isFavorited(path)
                  ? t(node.file?.type === 'dir' ? 'file.favorite.removeTitle' : 'file.favorite.removeFile')
                  : t(node.file?.type === 'dir' ? 'file.favorite.add' : 'file.favorite.addFile')"
                @click.stop="toggleRowFavorite({ name: node.name, type: node.file?.type === 'dir' ? 'dir' : 'file', path })"
              >
                <Star :size="14" :fill="isFavorited(path) ? 'currentColor' : 'none'" />
              </button>
            </div>
          </template>
          <!-- Directory rows carry the same right-hand columns as the list view:
               last-modified time and the bookmark star. Without them a folder
               lost both affordances the moment the user switched to the tree. -->
          <template #dir-trailing="{ node, path }">
            <span v-if="node.modified" class="file-meta">{{ formatDate(node.modified) }}</span>
            <button
              class="file-fav-btn"
              :class="{ active: isFavorited(path) }"
              :data-fav-path="path"
              :title="isFavorited(path) ? t('file.favorite.removeTitle') : t('file.favorite.add')"
              @click.stop="toggleRowFavorite({ name: node.name, type: 'dir', path })"
            >
              <Star :size="14" :fill="isFavorited(path) ? 'currentColor' : 'none'" />
            </button>
          </template>
        </FileTreeView>
      </template>
    </div>
    <!-- File list -->
    <div v-else-if="effectiveView === 'list'" class="file-list" ref="fileListRef"
      @click="handleItemClick"
      @dblclick="handleItemDblClick"
      @contextmenu.prevent="handleCtxMenu"
      v-long-press="onContainerLongPress"
      @dragenter.prevent="onDragEnter"
      @dragover.prevent="onContainerDragOver"
      @dragleave="onDragLeave"
      @drop.prevent="onDrop"
      @dragend="onDragEnd"
    >
      <template v-if="searchHasQuery">
        <PanelSkeleton v-if="search.state.searching && search.state.results.length === 0" variant="list" :rows="8" :meta="false" :label="t('file.search.searching')" />
        <EmptyState
          v-else-if="search.state.results.length === 0 && !search.state.searching"
          :icon="FileX"
          :title="noResultsTitle"
          :desc="noResultsDesc"
          data-role="file-search-empty"
        >
          <template #action>
            <div class="fs-empty-actions">
              <button
                v-for="option in widerSearches"
                :key="option.key"
                class="fbtn fbtn-primary"
                :data-action="`widen-${option.key}`"
                @click="option.run()"
              >
                <component :is="option.icon" :size="14" />
                <span>{{ option.label }}</span>
              </button>
              <!-- Clearing is the way OUT, not another widening: as a third
                   pill it competed with the two real actions and (on a phone)
                   wrapped onto a line of its own, which read as a stray
                   button. A muted text button keeps the two actions a pair. -->
              <button class="fs-empty-clear" data-action="widen-reset" @click="exitSearch">
                {{ t('file.search.clearSearch') }}
              </button>
            </div>
          </template>
        </EmptyState>
      </template>
      <!-- First load of a directory: preview the row shape instead of covering
           an empty panel with a spinner. A refresh that already has rows on
           screen keeps the overlay below (the old rows must stay put, and
           swapping them for grey blocks would read as a navigation). -->
      <PanelSkeleton v-else-if="dirLoading && displayEntries.length === 0" variant="list" :rows="8" :meta="true" :label="t('common.loading')" />
      <div v-else-if="filteredEntries.length === 0 && !dirLoading" class="empty-shell">
        <EmptyState
          :icon="FolderOpen"
          :title="currentDir ? t('file.emptyDir') : t('file.noFiles')"
          :desc="currentDir ? t('file.emptyDirDesc') : t('file.noFilesDesc')"
          :fill="!favoriteEntryList.length"
        >
          <template #action v-if="!inArchiveDir">
            <div class="fs-empty-actions">
              <button class="fbtn fbtn-primary" @click="createFileInCurrentDir">
                <FilePlus :size="14" />
                <span>{{ t('file.context.newFile') }}</span>
              </button>
              <button class="fbtn" @click="createFolderInCurrentDir">
                <FolderPlus :size="14" />
                <span>{{ t('actionLabels.newFolder') }}</span>
              </button>
            </div>
          </template>
        </EmptyState>
        <!-- An empty folder is exactly where a bookmark is most useful: the
             listing offers nothing to click, so the shortcuts take over. -->
        <div v-if="favoriteEntryList.length" class="empty-favorites" data-role="empty-favorites">
          <div class="empty-favorites-title">{{ t('file.favorite.title') }}</div>
          <div class="empty-favorites-list">
            <FavoriteRow
              v-for="fav in favoriteEntryList"
              :key="fav.path"
              :path="fav.path"
              :type="fav.type"
              @go="goToFavorite(fav)"
              @remove="removeFavorite(fav.path)"
            />
          </div>
        </div>
      </div>

      <template v-for="entry in displayEntries" :key="keyOf(entry)">
        <div
          v-long-press="(e) => onLongPress(entry, e)"
          class="file-item"
          :draggable="isWideScreen"
          @dragstart="onItemDragStart(entry, $event)"
          :class="{
            'dir-item': entry.type === 'dir',
            active: (!multiSelect.active && selectedPath === pathOf(entry)) || (multiSelect.active && multiSelect.selected.has(pathOf(entry))),
            'ctx-highlight': ctxMenu.visible && ctxMenu.entry?.path === pathOf(entry),
            'cut-item': isCutItem(pathOf(entry)),
            'git-ignored': entry.ignored,
            'drag-target': dropTargetPath === pathOf(entry) && entry.type === 'dir'
          }"
          :data-action="entry.type === 'dir' ? 'dir' : 'file'"
          :data-path="pathOf(entry)"
          :title="entryTitle(entry)"
        >
          <div class="file-icon-wrap" :ref="(el) => thumbObserve(el, entry)">
            <img v-if="entry.type !== 'dir' && shouldMountThumb(entry)" class="file-thumb" :src="thumbUrlFor(entry)" :alt="entry.name" loading="lazy" @error="onThumbError(entry)" />
            <FileIcon v-else :path="searchHasQuery ? entry.path : entry.name" :is-dir="entry.type === 'dir' && !entry.archive" :size="28" class="file-icon" />
            <span v-if="entry.symlink" class="symlink-badge" :class="{ broken: entry.broken }" :title="entry.broken ? t('file.symlinkBroken') : t('file.symlink')">
              <Link2 :size="12" />
            </span>
          </div>
          <div class="file-info">
            <span class="file-name" v-if="searchHasQuery" v-html="highlightName(entry.name, entry.matchedIndices)"></span>
            <span class="file-name" v-else>{{ entry.name }}</span>
            <!-- Global / recursive search hits live outside the browsed
                 directory, so show the directory each hit came from. -->
            <span v-if="showResultPath && entry.parentDir" class="file-parent-dir">{{ entry.parentDir }}</span>
          </div>
          <span class="file-meta">{{ metaText(entry) }}</span>
          <!-- Star lives at the row's trailing edge: bookmarking is a per-row
               action, and hunting for the context menu to do it was the slow
               path. `stop` so the click never selects/navigates the row. -->
          <button
            class="file-fav-btn"
            :class="{ active: isFavorited(pathOf(entry)) }"
            :data-fav-path="pathOf(entry)"
            :title="isFavorited(pathOf(entry))
              ? t(entry.type === 'file' ? 'file.favorite.removeFile' : 'file.favorite.removeTitle')
              : t(entry.type === 'file' ? 'file.favorite.addFile' : 'file.favorite.add')"
            @click.stop="toggleRowFavorite(entry)"
          >
            <Star :size="14" :fill="isFavorited(pathOf(entry)) ? 'currentColor' : 'none'" />
          </button>
          <button
            v-if="searchHasQuery"
            class="fs-result-dir-btn"
            :title="t('chat.attach.openDirectory')"
            @click.stop="onSearchRevealInDir(pathOf(entry))"
          >
            <LocateFixed :size="15" />
          </button>
        </div>
      </template>
      <div v-if="!searchHasQuery && hasMoreEntries" class="truncate-hint">
        {{ t('file.truncateHint', { max: MAX_VISIBLE_ENTRIES, total: filteredEntries.length }) }}
      </div>
    </div>

    <!-- File grid -->
    <div v-else class="file-grid" :class="{ 'is-empty': gridIsEmpty }" ref="fileGridRef"
      @click="handleItemClick"
      @dblclick="handleItemDblClick"
      @contextmenu.prevent="handleCtxMenu"
      v-long-press="onContainerLongPress"
      @dragenter.prevent="onDragEnter"
      @dragover.prevent="onContainerDragOver"
      @dragleave="onDragLeave"
      @drop.prevent="onDrop"
      @dragend="onDragEnd"
    >
      <template v-if="searchHasQuery">
        <PanelSkeleton v-if="search.state.searching && search.state.results.length === 0" class="file-grid-skeleton" variant="grid" :rows="12" :label="t('file.search.searching')" />
        <EmptyState
          v-else-if="search.state.results.length === 0 && !search.state.searching"
          :icon="FileX"
          :title="noResultsTitle"
          :desc="noResultsDesc"
          data-role="file-search-empty"
        >
          <template #action>
            <div class="fs-empty-actions">
              <button
                v-for="option in widerSearches"
                :key="option.key"
                class="fbtn fbtn-primary"
                :data-action="`widen-${option.key}`"
                @click="option.run()"
              >
                <component :is="option.icon" :size="14" />
                <span>{{ option.label }}</span>
              </button>
              <!-- Clearing is the way OUT, not another widening: as a third
                   pill it competed with the two real actions and (on a phone)
                   wrapped onto a line of its own, which read as a stray
                   button. A muted text button keeps the two actions a pair. -->
              <button class="fs-empty-clear" data-action="widen-reset" @click="exitSearch">
                {{ t('file.search.clearSearch') }}
              </button>
            </div>
          </template>
        </EmptyState>
      </template>
      <PanelSkeleton v-else-if="dirLoading && displayEntries.length === 0" class="file-grid-skeleton" variant="grid" :rows="12" :label="t('common.loading')" />
      <div v-else-if="filteredEntries.length === 0 && !dirLoading" class="empty-shell">
        <EmptyState
          :icon="FolderOpen"
          :title="currentDir ? t('file.emptyDir') : t('file.noFiles')"
          :desc="currentDir ? t('file.emptyDirDesc') : t('file.noFilesDesc')"
          :fill="!favoriteEntryList.length"
        >
          <template #action v-if="!inArchiveDir">
            <div class="fs-empty-actions">
              <button class="fbtn fbtn-primary" @click="createFileInCurrentDir">
                <FilePlus :size="14" />
                <span>{{ t('file.context.newFile') }}</span>
              </button>
              <button class="fbtn" @click="createFolderInCurrentDir">
                <FolderPlus :size="14" />
                <span>{{ t('actionLabels.newFolder') }}</span>
              </button>
            </div>
          </template>
        </EmptyState>
        <div v-if="favoriteEntryList.length" class="empty-favorites" data-role="empty-favorites">
          <div class="empty-favorites-title">{{ t('file.favorite.title') }}</div>
          <div class="empty-favorites-list">
            <FavoriteRow
              v-for="fav in favoriteEntryList"
              :key="fav.path"
              :path="fav.path"
              :type="fav.type"
              @go="goToFavorite(fav)"
              @remove="removeFavorite(fav.path)"
            />
          </div>
        </div>
      </div>

      <div v-for="entry in displayEntries" :key="keyOf(entry)"
        v-long-press="(e) => onLongPress(entry, e)"
        class="grid-item"
        :draggable="isWideScreen"
        @dragstart="onItemDragStart(entry, $event)"
        :class="{
          'grid-dir': entry.type === 'dir',
          'grid-active': (!multiSelect.active && selectedPath === pathOf(entry)) || (multiSelect.active && multiSelect.selected.has(pathOf(entry))),
          'ctx-highlight': ctxMenu.visible && ctxMenu.entry?.path === pathOf(entry),
          'cut-item': isCutItem(pathOf(entry)),
          'git-ignored': entry.ignored,
          'drag-target': dropTargetPath === pathOf(entry) && entry.type === 'dir'
        }"
        :data-action="entry.type === 'dir' ? 'dir' : 'file'"
        :data-path="pathOf(entry)"
        :title="entryTitle(entry)"
      >
        <div class="grid-thumb" :ref="(el) => thumbObserve(el, entry)">
          <img v-if="shouldMountThumb(entry)" :src="thumbUrlFor(entry)" :alt="entry.name" loading="lazy" @error="onThumbError(entry)" />
          <FileIcon v-else :path="searchHasQuery ? entry.path : entry.name" :is-dir="entry.type === 'dir' && !entry.archive" :size="32" class="grid-icon" />
          <span v-if="entry.symlink" class="symlink-badge" :class="{ broken: entry.broken }" :title="entry.broken ? t('file.symlinkBroken') : t('file.symlink')">
            <Link2 :size="12" />
          </span>
        </div>
        <button
          class="grid-fav-btn"
          :class="{ active: isFavorited(pathOf(entry)) }"
          :data-fav-path="pathOf(entry)"
          :title="isFavorited(pathOf(entry))
            ? t(entry.type === 'file' ? 'file.favorite.removeFile' : 'file.favorite.removeTitle')
            : t(entry.type === 'file' ? 'file.favorite.addFile' : 'file.favorite.add')"
          @click.stop="toggleRowFavorite(entry)"
        >
          <Star :size="13" :fill="isFavorited(pathOf(entry)) ? 'currentColor' : 'none'" />
        </button>
        <div class="grid-name" v-if="searchHasQuery" v-html="highlightName(entry.name, entry.matchedIndices)"></div>
        <div class="grid-name" v-else>{{ entry.name }}</div>
        <div v-if="showResultPath && entry.parentDir" class="grid-parent-dir" :title="entry.parentDir">{{ entry.parentDir }}</div>
      </div>
      <div v-if="!searchHasQuery && hasMoreEntries" class="truncate-hint">
        {{ t('file.truncateHint', { max: MAX_VISIBLE_ENTRIES, total: filteredEntries.length }) }}
      </div>
    </div>

    <!-- Loading / paste overlays — siblings of the scrollable list/grid, so
         they stay fixed over the whole visible area even when scrolled -->
    <Transition name="paste-fade">
      <div v-if="isPasteOver" class="paste-overlay">
        <ClipboardPaste :size="32" :stroke-width="1.5" />
        <span>{{ t('file.pasteToUpload') }}</span>
      </div>
    </Transition>
    <Transition name="loading-fade">
      <!-- Only for refreshes of an already-populated listing; the first load of
           a directory is previewed in place by the skeleton above. -->
      <LoadingIndicator v-if="dirLoading && displayEntries.length > 0" overlay size="md" />
    </Transition>
    <div v-if="searchHasQuery && search.state.truncated" class="fs-truncated">
      {{ t('file.search.truncated') }}
    </div>
    </div>

    <!-- Resident search dock. It belongs to the listing, not to the panel: it
         sits directly under the list/grid and therefore above the docked
         preview pane, so opening a preview never pushes it around. The chrome
         is shared with the standalone file picker (FileSearchDock). -->
    <FileSearchDock
      ref="searchDockRef"
      :query="search.state.query"
      :placeholder="searchPlaceholder"
      :exact="search.state.exact"
      :recursive-active="isRecursiveEffective"
      :recursive-disabled="isGlobalScope"
      :global-active="isGlobalScope"
      @update:query="search.state.query = $event"
      @enter="confirmSelected"
      @down="moveSelection(1)"
      @up="moveSelection(-1)"
      @toggle-exact="toggleExact"
      @toggle-recursive="toggleRecursive"
      @toggle-global="toggleScope"
      @escape="onSearchDockEscape"
    />
      </template>

      <template #[secondPaneSlot]>
        <div v-if="previewPaneVisible" class="fm-preview-pane">
          <!-- Directory target: list its contents instead of previewing a file. -->
          <DirPreviewBody
            v-if="previewShowsDir"
            :entries="dirPreview.entries.value"
            :loading="dirPreview.loading.value"
            :error="dirPreview.error.value"
            :visible="dirPreview.visible"
            :dir-name="dirPreviewName"
            :dir-path="dirPreviewPath"
            @open-file="onDirPreviewOpenFile"
            @open-dir="onDirPreviewOpenDir"
            @open-self="onDirPreviewOpenSelf"
            @closed="collapsePreviewPane"
          />
          <CodeLinkPreview
            v-else
            :docked="true"
            :preview="codeLinkPreview"
            @closed="collapsePreviewPane"
          />
        </div>
      </template>
    </SplitView>

    <!-- Clipboard footer. A copy/cut has to stay visible while the user walks to
         the target folder, and the toolbar could not carry that: the button only
         existed when the clipboard was non-empty (so it appeared and vanished),
         and in a narrow panel it could fold into the "more" menu. This bar is
         the standing "you have N things in hand, drop them here" state — plus
         the X that abandons the copy, which otherwise needs another copy to
         clear. Hidden in search results: they come from many directories, so
         "here" would be a lie. -->
    <Transition name="paste-bar">
      <div
        v-if="clipboard.entries.length && !searchHasQuery"
        class="paste-bar"
        data-role="paste-bar"
      >
        <component :is="clipboard.isCut ? Scissors : ClipboardPaste" :size="15" class="paste-bar-icon" />
        <div class="paste-bar-text">
          <span class="paste-bar-summary">{{ clipboardSummary }}</span>
          <span class="paste-bar-dest">{{ pasteBarDest }}</span>
        </div>
        <button class="fbtn fbtn-primary paste-bar-go" data-action="paste" @click="doPaste(null)">
          {{ clipboard.isCut ? t('file.pasteBar.move') : t('file.pasteBar.paste') }}
        </button>
        <button
          class="paste-bar-close"
          data-action="paste-cancel"
          :title="clipboard.isCut ? t('file.pasteBar.cancelCut') : t('file.pasteBar.cancel')"
          @click="cancelClipboard"
        >
          <X :size="15" />
        </button>
      </div>
    </Transition>

    <!-- Favorites list. A centered dialog rather than a popover: the rows carry
         a full path (two files can share a name), and the list is worth scanning
         rather than glancing at. -->
    <ModalDialog
      :open="favoritesOpen"
      :title="t('file.favorite.title')"
      :z-index="2600"
      @close="favoritesOpen = false"
    >
      <template #header>
        <Star :size="16" class="modal-header-icon" />
        <span class="modal-title">{{ t('file.favorite.title') }}</span>
      </template>

      <div class="fav-dialog-body">
        <div v-if="favoriteEntryList.length" class="fav-list">
          <FavoriteRow
            v-for="fav in favoriteEntryList"
            :key="fav.path"
            :path="fav.path"
            :type="fav.type"
            @go="goToFavorite(fav)"
            @remove="removeFavorite(fav.path)"
          />
        </div>
        <div v-else class="fav-empty" data-role="fav-empty">
          <Star :size="28" :stroke-width="1.5" class="fav-empty-icon" />
          <span class="fav-empty-title">{{ t('file.favorite.empty') }}</span>
          <span class="fav-empty-hint">{{ t('file.favorite.emptyHint') }}</span>
        </div>
      </div>

      <template #footer>
        <button class="fbtn" data-menu-item="fav-toggle" @click="toggleCurrentFavorite">
          <Star :size="14" :fill="currentDirStarred ? 'currentColor' : 'none'" />
          {{ currentDirStarred ? t('file.favorite.removeCurrent') : t('file.favorite.addCurrent') }}
        </button>
        <button class="fbtn fbtn-primary" @click="favoritesOpen = false">{{ t('file.favorite.close') }}</button>
      </template>
    </ModalDialog>

    <!-- Context menu -->
    <Teleport to="body">
      <div v-if="ctxMenu.visible" class="context-menu visible" :style="{ left: ctxMenu.x + 'px', top: ctxMenu.y + 'px' }" @click.stop @contextmenu.prevent.stop>
        <!-- Multi-select: the selection is the operand of every action, so the
             menu offers only the batch-capable actions — not the actions of
             the row under the cursor. -->
        <template v-if="ctxMenuIsBatch">
          <div class="context-menu-item" data-menu-item="batch-copy" @click.stop="closeCtxMenu(); doBatchCopy()">
            <Copy :size="14" />
            {{ t('file.context.copy') }}
          </div>
          <div class="context-menu-item" data-menu-item="batch-cut" @click.stop="closeCtxMenu(); doBatchCut()">
            <Scissors :size="14" />
            {{ t('file.context.cut') }}
          </div>
          <div class="context-menu-divider" />
          <div class="context-menu-item" data-menu-item="batch-archive" @click.stop="closeCtxMenu(); doBatchArchive()">
            <Package :size="14" />
            {{ t('file.multiSelect.archive') }}
          </div>
          <div v-if="isNativeApp && allSelectedAreFiles" class="context-menu-item" data-menu-item="batch-share" @click.stop="closeCtxMenu(); doBatchShare()">
            <Share2 :size="14" />
            {{ t('file.multiSelect.share') }}
          </div>
          <div class="context-menu-item" @click.stop="doAttachToChat">
            <Paperclip :size="14" />
            {{ t('chat.actions.attachToChat') }}
          </div>
          <div class="context-menu-item" v-if="kbEnabled" data-menu-item="batch-add-kb" @click.stop="doAddToKB">
            <BookOpen :size="14" />
            {{ t('file.context.addToKB') }}
          </div>
          <div class="context-menu-item danger" data-menu-item="batch-delete" @click.stop="closeCtxMenu(); doBatchDelete()">
            <Trash2 :size="14" />
            {{ t('common.delete') }}
          </div>
        </template>
        <!-- Group 1: Clipboard operations -->
        <template v-if="ctxMenu.entry && !ctxMenuIsBatch">
          <div class="context-menu-item" v-if="!ctxMenu.entry.virtual" data-menu-item="copy" @click.stop="doCopy">
            <Copy :size="14" />
            {{ t('file.context.copy') }}
          </div>
          <div class="context-menu-item" v-if="!ctxMenu.entry.virtual" @click.stop="doCut">
            <Scissors :size="14" />
            {{ t('file.context.cut') }}
          </div>
          <div class="context-menu-item" @click.stop="doCopyPath">
            <Link2 :size="14" />
            {{ t('file.context.copyPath') }}
          </div>
          <!-- Files and folders alike: a file bookmark reveals the file in its
               folder, a folder bookmark opens it. -->
          <div
            class="context-menu-item"
            data-menu-item="favorite"
            :data-favorite-kind="ctxMenu.entry.type"
            @click.stop="toggleContextFavorite"
          >
            <Star :size="14" :fill="ctxMenuStarred ? 'currentColor' : 'none'" />
            {{ ctxMenuStarred
              ? t(ctxMenu.entry.type === 'file' ? 'file.favorite.removeFile' : 'file.favorite.removeTitle')
              : t(ctxMenu.entry.type === 'file' ? 'file.favorite.addFile' : 'file.favorite.add') }}
          </div>
        </template>
        <div v-if="!ctxMenu.entry?.virtual && !inArchiveDir && !ctxMenuIsBatch" class="context-menu-item" :class="{ disabled: !clipboard.entries.length }" data-menu-item="paste" @click.stop="clipboard.entries.length && doPaste()">
          <ClipboardPaste :size="14" />
          <span class="ctx-paste-label">{{ pasteMenuLabel }}</span>
        </div>
        <!-- New file/folder when no entry selected (empty area) — only in
             directory browsing; the search results view has no "current directory" -->
        <template v-if="!ctxMenu.entry && !ctxMenuIsBatch && !searchHasQuery && !inArchiveDir">
          <div class="context-menu-divider" />
          <div class="context-menu-item" @click.stop="doNewFile">
            <FilePlus :size="14" />
            {{ t('file.context.newFile') }}
          </div>
          <div class="context-menu-item" @click.stop="doNewFolder">
            <FolderPlus :size="14" />
            {{ t('file.context.newFolder') }}
          </div>
        </template>
        <!-- Group 2: Entry actions -->
        <template v-if="ctxMenu.entry && !ctxMenuIsBatch">
          <div class="context-menu-divider" />
          <div class="context-menu-item" v-if="!ctxMenu.entry.virtual" @click.stop="doRename">
            <Pencil :size="14" />
            {{ t('common.rename') }}
          </div>
          <div class="context-menu-item" v-if="ctxMenu.entry.type !== 'dir' || ctxMenu.entry.archive" @click.stop="doDownload">
            <Download :size="14" />
            {{ t('common.download') }}
          </div>
          <!-- A share link needs a real file on disk: the public reader stats
               the target, and an archive entry has no such path. Hidden for the
               same reason the file header hides it. -->
          <div v-if="shareAllowed && !ctxMenu.entry.virtual" class="context-menu-item" data-menu-item="share-link" @click.stop="doShareLink">
            <ScreenShare :size="14" />
            {{ t('file.context.shareLink') }}
          </div>
          <!-- One entry for both files and folders: a folder is packed into a
               single zip server-side, so "send by mail" means the same thing
               either way. -->
          <div v-if="mailEnabled" class="context-menu-item" data-menu-item="send-mail" @click.stop="doSendByMail">
            <Mail :size="14" />
            {{ t('file.context.sendByMail') }}
          </div>
          <div class="context-menu-item" v-if="isNativeApp && ctxMenu.entry.type !== 'dir'" @click.stop="doShareExternal">
            <Share2 :size="14" />
            {{ t('file.context.shareExternal') }}
          </div>
          <div class="context-menu-item" v-if="ctxMenu.entry.archive" data-menu-item="extract" @click.stop="doExtractArchive">
            <FolderOutput :size="14" />
            {{ t('file.context.extractArchive') }}
          </div>
          <div class="context-menu-item" v-if="ctxMenu.entry.type === 'dir' && !ctxMenu.entry.archive" @click.stop="doArchiveDir">
            <Package :size="14" />
            {{ t('file.context.archiveDir') }}
          </div>
          <div class="context-menu-item" v-if="ctxMenu.entry.type === 'dir' && !ctxMenu.entry.archive" @click.stop="doDownloadTree">
            <FolderDown :size="14" />
            {{ t('file.context.downloadTree') }}
          </div>
          <div class="context-menu-item" @click.stop="doAttachToChat">
            <Paperclip :size="14" />
            {{ t('chat.actions.attachToChat') }}
          </div>
          <div class="context-menu-item" v-if="kbEnabled" data-menu-item="add-kb" @click.stop="doAddToKB">
            <BookOpen :size="14" />
            {{ t('file.context.addToKB') }}
          </div>
          <div class="context-menu-item danger" v-if="!ctxMenu.entry.virtual" @click.stop="doDelete">
            <Trash2 :size="14" />
            {{ t('common.delete') }}
          </div>
          <div class="context-menu-item" v-if="ctxMenu.entry.type === 'dir' && !ctxMenu.entry.archive" @click.stop="doOpenAsProject">
            <FolderOpen :size="14" />
            {{ t('file.context.openAsProject') }}
          </div>
        </template>
        <!-- Group 4: Terminal -->
        <template v-if="!isTerminalDisabled && !ctxMenuIsBatch">
          <div class="context-menu-divider" />
          <div class="context-menu-item" @click.stop="doOpenTerminal">
            <TerminalIcon :size="14" />
            {{ t('file.context.openTerminal') }}
          </div>
        </template>
      </div>
      <div v-if="ctxMenu.visible" class="ctx-overlay" @click="closeCtxMenu" @contextmenu.prevent="handleCtxMenu" />
    </Teleport>
    <JumpDirDialog :open="jumpOpen" @close="jumpOpen = false" @confirm="handleJumpConfirm" />

    <!-- Independent content (grep) search dialog. Kept separate from the
         resident filename filter above: that one narrows the listing you are
         looking at, while this one searches inside file contents across the
         tree and jumps to a line. The dialog owns its own browse-tab binding,
         so it hides on tab switch and restores on return. -->
    <ContentSearchDialog
      ref="contentSearchDialogRef"
      :current-dir="currentDir"
      @open-file="onContentSearchOpenFile"
    />
    <!-- Shared-file management lives in the 分享 tab now, so this component no
         longer mounts a drawer; the toolbar button asks the host to switch. -->
    <!-- Public share link for the context-menu entry. Mounted here rather than
         in App.vue because the dialog is owned by the file manager's own menu:
         the target file is the menu entry, not necessarily the open file. -->
    <ShareLinkDialog
      :open="shareDialogOpen"
      :file="shareTarget"
      :is-dir="!!shareTarget?.isDir"
      @close="shareDialogOpen = false"
    />
    <!-- "Add to knowledge base" from the file manager: the destination is a
         collection, not a chat session, so it gets its own picker. -->
    <KBCollectionPickerDialog
      :open="kbPickerOpen"
      :initial-name="kbPickerInitialName"
      @close="kbPickerOpen = false"
      @confirm="onKBPicked"
    />

    <!-- Drop upload overlay — covers the whole file manager panel -->
    <DropOverlay :visible="isDragOver" :label="t('file.dropToUpload')" />
  </div>
</template>

<script setup>
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { ref, computed, reactive, inject, provide, nextTick, onMounted, onUnmounted, watch, toRef } from 'vue'
import { isRefreshing } from '@/composables/useFileRefresh'
import { useI18n } from 'vue-i18n'
import { appLog } from '@/utils/appLog'
import { copyText } from '@/utils/clipboard'
import { getNative } from '@/utils/clawbenchNative'
import { joinPath, normalizeSlashes, baseName, dirName, isAbsolutePath } from '@/utils/path'
import { skipReasonHint } from '@/utils/kbFormat'
import { readPanelState, writePanelState, layoutEpoch, DEFAULT_FM_PREVIEW_RATIO } from '@/utils/panelState'
import { useDirPreview } from '@/composables/useDirPreview'
import { mediaVersionFor } from '@/composables/useMediaWatch.ts'
import { FileText, ArrowDownAz, ArrowUpZa, ChevronDown, ChevronUp, Clock, HardDrive, Eye, EyeOff, Copy, Scissors, ClipboardPaste, FilePlus, FolderPlus, FolderUp, Pencil, Download, Trash2, FolderOpen, Terminal as TerminalIcon, CheckSquare, X, LayoutList, LayoutGrid, Network, ChevronsDownUp, ChevronsUpDown, Package, Upload, Paperclip, Share2, ScreenShare, FileX, LocateFixed, FolderDown, FolderSearch, Link2, ScanEye, ArrowLeft, SearchCode, Mail, BookOpen, Globe, CornerUpRight, Star, FolderOutput } from 'lucide-vue-next'
import FileTreeView from '@/components/file/FileTreeView.vue'
import { useLazyFileTree } from '@/composables/useLazyFileTree'
import { buildFilePathTree } from '@/utils/fileTree'
import KBCollectionPickerDialog from '@/components/kb/KBCollectionPickerDialog.vue'
import { kbAddByPath, kbImportDirectory, kbPreviewDirectory } from '@/composables/useKnowledgeBase'
import { startKBIndexWatch } from '@/composables/useKBIndexStatus'
import {
  buildThumbUrl,
  isThumbable as isThumbableEntry, isThumbableExt, formatSize as formatFileSize,
  createMultiSelect as _createMultiSelect, createClipboard as _createClipboard,
  numberedName,
} from '@/utils/fileManager.ts'
import { store } from '@/stores/app.ts'
import { navToFileInManager, openFilePath } from '@/composables/useFilePathAnnotation.ts'
import { localConfig, setLocalConfig, getZoomedViewport, toFixedCSS } from '@/composables/useSettingsConfig'
import { clampMenuToViewport, visibleContextMenu } from '@/utils/contextMenuClamp'
import { useDialog } from '@/composables/useDialog.ts'
import { useTerminalStatus } from '@/composables/useTerminalStatus.ts'
import { useFeatureFlags, useShareKindAllowed, notifyFeatureDisabled } from '@/composables/useFeatureFlags'
import { useFileUpload } from '@/composables/useFileUpload.ts'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { readAppliedUIScale, UI_SCALE_EVENT } from '@/utils/uiScale'
import { usePlatformDetect, isLinuxDesktopUA } from '@/composables/usePlatformDetect'
import { startAttachDrag, hasAttachDragData, cleanupDragGhost } from '@/utils/attachDrag'
import { buildDragOutUrl, setDownloadUrlDragData, dragOutMode } from '@/utils/dragOut'
import { downloadFileByPath, postForBlobWithProgress } from '@/utils/download.ts'
import { apiPost } from '@/utils/api'
import ActionBar from '@/components/common/ActionBar.vue'
import { useCodeLinkPreview } from '@/composables/useCodeLinkPreview.ts'
import SplitView from '@/components/common/SplitView.vue'
import DropOverlay from '@/components/common/DropOverlay.vue'
import UploadProgressBar from '@/components/common/UploadProgressBar.vue'
import DirBreadcrumb from './DirBreadcrumb.vue'
import ExternalBadge from './ExternalBadge.vue'
import FileIcon from '@/components/common/FileIcon.vue'
import JumpDirDialog from './JumpDirDialog.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import FavoriteRow from './FavoriteRow.vue'
import { useFavorites } from '@/composables/useFavorites.ts'
import FileSearchDock from './FileSearchDock.vue'
import ContentSearchDialog from './ContentSearchDialog.vue'
import ShareLinkDialog from './ShareLinkDialog.vue'
import CodeLinkPreview from './CodeLinkPreview.vue'
import DirPreviewBody from './DirPreviewBody.vue'
import { useFileSearch } from '@/composables/useFileSearch'
import { requestAttachmentTarget } from '@/composables/useConversationTarget.ts'
import { sendPathsByMail } from '@/utils/mailAttach'
import { toDisplayEntry, highlightName } from '@/utils/fileSearchMark'
import { isArchiveVirtualPath, isInsideArchive } from '@/utils/archivePreview'

const toast = inject('toast', null)
// Host axis (which shell) + input axis (touch vs mouse). See usePlatformDetect.
const { isAndroidApp, isNativeApp, isElectron, isTouchPrimary } = usePlatformDetect()
const { t, locale } = useI18n()
const TAG = 'FileManager'

// File upload to current directory
const { dirUploading, dirUploadProgress, dirUploadSpeed, dirUploadTotal, dirUploadDone, cancelDirUpload, handleFileSelectToDir, handleFileDropToDir, handleFolderSelect, handleFolderDropExpanded, downloadDirAsTree } = useFileUpload()
const uploadInputRef = ref(null)
const folderInputRef = ref(null)

// Refresh button spin feedback. The refresh request is delegated to the parent
// (App.vue handleRefresh → refreshCurrentFile) which deliberately runs with
// noLoading=true to avoid flicker, so dirLoading never lights up. Drive the
// button from the shared isRefreshing ref so the spin tracks the real load.
const dirRefreshing = computed(() => isRefreshing.value)
function triggerRefresh() {
  if (dirRefreshing.value) return
  emit('refresh')
}

// Drag-and-drop state (shared between file-list and file-grid)
const isDragOver = ref(false)
const dragCounter = ref(0)

// Internal file-manager move drag state
const dragSourcePaths = ref(null)   // source entry paths being dragged (null = no internal move drag)
const dropTargetPath = ref(null)    // directory item currently hovered as a drop target

// Paste overlay feedback
const isPasteOver = ref(false)
let pasteOverlayTimer = null

function triggerUpload() {
  uploadInputRef.value?.click()
}

function triggerFolderUpload() {
  folderInputRef.value?.click()
}

async function onUploadFileSelect(e) {
  await handleFileSelectToDir(e, props.currentDir || '.')
  // Refresh directory listing after uploads complete
  emit('refresh')
}

async function onFolderUploadSelect(e) {
  await handleFolderSelect(e, props.currentDir || '.')
  emit('refresh')
}

// ── Drag-and-drop handlers (file-list / file-grid) ──

function onDragEnter(e) {
  // Dropping files into the current directory is meaningless while showing
  // search results (the listing no longer represents the current directory)
  if (searchHasQuery.value) return
  // Internal drags (file → chat) must not trigger the OS "drop to upload" overlay
  if (hasAttachDragData(e.dataTransfer)) return
  dragCounter.value++
  isDragOver.value = true
}

function onDragLeave() {
  dragCounter.value--
  if (dragCounter.value <= 0) {
    dragCounter.value = 0
    isDragOver.value = false
  }
}

async function onDrop(e) {
    if (searchHasQuery.value) return
    dragCounter.value = 0
    isDragOver.value = false
    dropTargetPath.value = null
    // Internal file-manager move drag (source dragged from this same list)
    if (dragSourcePaths.value?.length) {
        e.preventDefault()
        await handleInternalMoveDrop(e)
        return
    }
    if (!e.dataTransfer) return
    await handleFolderDropExpanded(e, props.currentDir || '.')
    emit('refresh')
}

/** Highlight a directory as the move-drop target while dragging over it. */
function onContainerDragOver(e) {
    e.preventDefault()
    if (searchHasQuery.value) return
    if (!dragSourcePaths.value?.length) return
    const item = e.target.closest('.file-item, .grid-item')
    dropTargetPath.value = item && item.dataset.action === 'dir' ? item.dataset.path : null
}

/** Reset internal move-drag state when the drag ends (drop or cancel). */
function onDragEnd() {
    dragSourcePaths.value = null
    dropTargetPath.value = null
    dragCounter.value = 0
    isDragOver.value = false
    cleanupDragGhost()
}

/**
 * Resolve the set of paths being dragged: a full multi-selection if the dragged
 * item is selected.
 *
 * In SEARCH mode the multi-selection is NOT usable as-is. It is only cleared by
 * exiting multi-select, and the query watcher deliberately keeps it (see
 * `watch(() => search.state.query)`) — so a set built in browse mode survives
 * into the results listing, where those paths are no longer shown. Dragging a
 * hit then attached the invisible leftovers too.
 *
 * Browse mode keeps the raw set on purpose: a path can outlive the current
 * listing (the row is still the user's selection) and the payload builder
 * resolves its type through `metaForPath`, not the listing.
 */
function collectDraggedPaths(entry, path) {
    if (multiSelect.active && multiSelect.selected.has(path)) {
        const all = [...multiSelect.selected]
        if (!searchHasQuery.value) return all
        // Only paths the results listing actually shows. If the dragged row is
        // not among them (a stale selection), fall back to it alone.
        const visible = new Set(displayEntries.value.map(en => pathOf(en)))
        const picked = all.filter(p => visible.has(p))
        if (picked.includes(path)) return picked
    }
    return [path]
}

/** Move the internal drag source(s) into the directory under the cursor (or the current dir). */
async function handleInternalMoveDrop(e) {
    const srcPaths = dragSourcePaths.value || []
    dragSourcePaths.value = null
    dropTargetPath.value = null
    if (!srcPaths.length) return
    const target = e.target.closest('.file-item, .grid-item')
    // Drop into the target directory — for an escaping symlink that is its
    // resolved target (moving into the link's own path would 403).
    const targetDir = target && target.dataset.action === 'dir'
        ? enterTargetFor(target.dataset.path)
        : currentDirPath()
    const entries = srcPaths.map(p => ({ name: p.split('/').pop(), path: p }))
    const allOk = await transferEntries(entries, targetDir, true)
    emit('refresh')
    if (allOk) {
        if (toast) toast.show(t('file.toast.moved'), { icon: 'success', type: 'success', duration: 1500 })
    } else {
        if (toast) toast.show(t('common.operationFailed'), { icon: 'error', type: 'error', duration: 2000 })
    }
}

/** Start an internal drag of a file/dir so it can be dropped onto the chat column
 * or moved onto another directory in the file manager. */
function onItemDragStart(entry, e) {
    if (!isWideScreen.value) return
    const path = pathOf(entry)
    const paths = collectDraggedPaths(entry, path)
    const isDir = entry.type === 'dir'
    // Multi-selection: carry the whole set so dropping on the chat column
    // attaches all of it. isDir resolves through metaForPath (not
    // entryByPath) because the selection may outlive the current listing —
    // a stale path must not be silently downgraded to a file.
    const entries = paths.map(p => ({ path: p, isDir: metaForPath(p).type === 'dir' }))
    const mode = dragOutMode({ isElectron: isElectron.value, isLinux: isLinuxDesktopUA, altKey: e.altKey })
    // Linux desktop shell: Alt+drag asks the main process for a native file drag
    // (the only way out there — `DownloadURL` is a no-op on Linux). Directories
    // are not draggable out, so Alt+drag on one cancels instead of falling into
    // attach/move.
    if (mode === 'native') {
        e.preventDefault()
        dragSourcePaths.value = null
        if (!entries.some(en => en.isDir)) {
            const native = getNative()
            if (native?.dragFilesOut) void native.dragFilesOut(JSON.stringify(paths))
        }
        return
    }
    // Moving search results around the directory tree is ambiguous (the listing
    // no longer represents the current directory), so an internal MOVE drag is
    // only armed in browse mode. Attaching to chat stays available either way —
    // a search hit carries its own project-relative path.
    dragSourcePaths.value = searchHasQuery.value ? null : paths
    // One drag does both: the attach payload serves the in-app drop, and the
    // DownloadURL makes the same drag download the file when it lands on the OS
    // desktop (one file = raw URL, several = one zip). No separate gesture.
    const dragOut = mode === 'downloadurl'
        ? buildDragOutUrl(entries.map(en => ({ path: en.path, name: en.path.split('/').pop() || en.path, isDir: en.isDir })))
        : null
    // One helper for every attach drag source: it writes the payload (single,
    // ranged or multi-selection), sets effectAllowed and installs the ghost.
    // A search hit can only be attached to chat (copy); browse rows can also be
    // moved into another directory, which is what the move cursor advertises.
    startAttachDrag(e, path, {
        name: paths.length > 1 ? t('file.multiSelect.selectedCount', { n: paths.length }) : entry.name,
        isDir,
        entries,
        // Browser drag-out needs `copy` in the allowed set so the OS desktop
        // accepts the drop; browse rows keep `move` for the folder drop.
        effectAllowed: searchHasQuery.value ? 'copy' : (dragOut ? 'copyMove' : 'move'),
    })
    if (dragOut) setDownloadUrlDragData(e.dataTransfer, dragOut)
}

// ── Clipboard paste handler ──

function onPaste(e) {
  // Only handle paste when browse tab is active
  if (activeTab.value !== 'browse') return
  // Clipboard image paste targets the current directory — skip while showing
  // search results (the current directory is no longer what is listed)
  if (searchHasQuery.value) return
  // Skip if a dialog/prompt is open or focus is in an input field
  if (e.target.tagName === 'INPUT' || e.target.tagName === 'TEXTAREA') return
  // Skip if context menu or modal dialog is open
  if (ctxMenu.visible) return

  const items = e.clipboardData?.items
  if (!items) return

  const files = []
  for (const item of items) {
    if (item.kind === 'file') {
      const file = item.getAsFile()
      if (!file) continue
      // Clipboard images (e.g. screenshots) may have no name or empty name.
      // Backend requires non-empty extension, so give a default name with extension.
      if (!file.name || file.name === '' || !file.name.includes('.')) {
        const ext = file.type === 'image/png' ? '.png'
          : file.type === 'image/jpeg' ? '.jpg'
          : file.type === 'image/webp' ? '.webp'
          : file.type === 'image/gif' ? '.gif'
          : file.type === 'image/bmp' ? '.bmp'
          : '.png' // fallback
        const namedFile = new File([file], `clipboard_${Date.now()}${ext}`, { type: file.type })
        files.push(namedFile)
      } else {
        files.push(file)
      }
    }
  }

  if (files.length > 0) {
    e.preventDefault()
    handleFileDropToDir(files, props.currentDir || '.').then(() => emit('refresh'))
    // Show brief paste overlay feedback
    clearTimeout(pasteOverlayTimer)
    isPasteOver.value = true
    pasteOverlayTimer = setTimeout(() => { isPasteOver.value = false }, 1500)
  }
}
const dialog = useDialog()
const jumpOpen = ref(false)
async function handleJumpConfirm(path) {
  jumpOpen.value = false
  // Jump accepts files and directories, as an absolute path or a path relative
  // to the project root. In-project absolute paths are normalized to relative
  // and external ones stay absolute (browsed via /api/projects);
  // navToFileInManager handles normalization and the existence check.
  await navToFileInManager(path)
}

// Public share-link dialog, driven from the entry context menu.
const shareDialogOpen = ref(false)
const shareTarget = ref(null)
const { terminalRuntimeEnabled } = useTerminalStatus()
const isTerminalDisabled = computed(() => terminalRuntimeEnabled.value !== true)
// Master switches from 功能编排. Off removes the entry outright: both actions
// are server calls that would be refused, and a permanently-failing button is
// worse than no button. The share entry is gated per KIND (file links), so
// turning off conversation or meeting links leaves it alone.
const { mailEnabled, kbEnabled } = useFeatureFlags()
const shareAllowed = useShareKindAllowed('files')
const { isWideScreen } = useWideScreenLayout()

const activeTab = inject('activeTab', ref(''))

const props = defineProps({
    entries: Array,
    currentDir: String,
    currentFile: Object,
    showHidden: Boolean,
    sortField: String,
    sortDir: String,
    dirLoading: Boolean,
    keyboardActive: { type: Boolean, default: true }, // focus-aware gating for global file shortcuts
})

const emit = defineEmits(['navigateDir', 'navigateBack', 'selectFile', 'newFile', 'toggleSort', 'toggleHidden', 'rename', 'delete', 'refresh', 'openTerminal', 'batchDelete'])


const sortMenuOpen = ref(false)

// Dropdown positioning (same pattern as FileHeader.vue)
const sortBtnRef = ref(null)
const sortMenuStyle = ref({})

/**
 * Place the sort dropdown under its trigger, or above it when there is no room
 * below.
 *
 * The old version only ever wrote `top = rect.bottom + 4`. Both toolbars this
 * menu hangs from can sit near the bottom of the screen — the content-search
 * dialog's footer and SplitView's `#bottom` preview pane — where "below the
 * trigger" is off the window entirely, so the menu became unreachable. The flip
 * mirrors what PopupMenu does for every other dropdown in the app.
 *
 * The space test uses the menu's real height whenever it is still in the DOM:
 * a CLOSING menu stays mounted through its leave transition, which is exactly
 * the case where the caller can measure it. On a cold open nothing is mounted
 * yet, so it falls back to the height four rows need at the current scale —
 * and since four rows never exceed the CSS ceiling, that estimate is also the
 * largest the menu can ever be.
 */
function updateSortMenuStyle() {
  if (!sortBtnRef.value) return
  const rect = sortBtnRef.value.getBoundingClientRect()
  const vp = getZoomedViewport()
  const gap = 4
  const pad = 8
  const viewportH = toFixedCSS(vp.height)
  const mounted = document.querySelector('.toolbar-dropdown')
  // 4 rows (~34dp) + 2×space-2 padding + 2px border, in design px then scaled
  // the same way the trigger rect was.
  const estimated = toFixedCSS(4 * 34 + 2 * 8 + 2)
  const height = mounted?.offsetHeight || estimated
  const spaceBelow = viewportH - toFixedCSS(rect.bottom) - gap - pad
  const spaceAbove = toFixedCSS(rect.top) - gap - pad
  const openAbove = spaceBelow < height && spaceAbove > spaceBelow
  sortMenuStyle.value = openAbove
    ? {
        position: 'fixed',
        bottom: `${toFixedCSS(vp.height - rect.top + gap)}px`,
        left: `${toFixedCSS(rect.left)}px`,
        right: 'auto',
      }
    : {
        position: 'fixed',
        top: `${toFixedCSS(rect.bottom + gap)}px`,
        left: `${toFixedCSS(rect.left)}px`,
        right: 'auto',
      }
}

watch(sortMenuOpen, (open) => {
  if (open) nextTick(() => updateSortMenuStyle())
})

// Responsive toolbar overflow. The demotable list is the same on every
// platform — preview mode is available on mobile too, so it takes a slot like
// any other button and can collapse into the More dropdown.
//
// ORDER IS PRIORITY: ActionBar keeps a PREFIX inline and collapses the
// tail, so the first entries are the last to collapse. `contentSearch` sits
// early (right after the create/upload basics) because it is a primary action
// users look for in the toolbar — leaving it last made it the very first button
// to disappear into the More menu, which reads as "the feature is missing".
const dirToolbarRef = ref(null)
const browseToolbarRef = ref(null)

// ── View mode (tree / list / grid) from settings config ──
const VIEW_MODES = ['tree', 'list', 'grid']
const viewMode = ref(VIEW_MODES.includes(localConfig.fileView) ? localConfig.fileView : 'list')
watch(viewMode, v => setLocalConfig('fileView', v))
// Search results are now tree-shaped too (searchResultTree), so tree mode stays
// active while searching. The flat list/grid views still show results as-is.
const effectiveView = computed(() => viewMode.value)

/** Which tree the tree view renders: live search results or the browsed directory. */
const treeIsSearch = computed(() => viewMode.value === 'tree' && searchHasQuery.value)
const activeTreeRoots = computed(() => treeIsSearch.value ? searchResultTree.value : treeRoots.value)
const activeTreeLoading = computed(() => !treeIsSearch.value && treeLoading.value)
const activeTreeError = computed(() => !treeIsSearch.value ? treeError.value : '')

// Tree data for the tree view, loaded lazily one directory at a time: entering
// tree mode fetches only the first level, and expanding a folder fetches just
// that folder. Cleared when leaving tree mode so we never hold a stale tree.
const showHiddenRef = toRef(props, 'showHidden')
const fileTree = useLazyFileTree(showHiddenRef)
const { roots: treeRoots, loading: treeLoading, error: treeError } = fileTree
// Expand-all / collapse-all command shared with FileTreeView via provide/inject.
const treeCommand = ref(null)
provide('fileTreeCommand', treeCommand)
// Driven by the tree's own expansion state, not toggled optimistically here:
// manual folder toggles and data swaps can change the answer independently.
const treeAllExpanded = ref(false)
/**
 * "Expand all" was applied. Kept alongside the tree's own report so the button
 * flips the moment the action finishes, even before the expansion state has
 * been re-emitted; switching directory / view resets it.
 */
const treeExpandAllApplied = ref(false)
const treeShowsCollapse = computed(() => treeAllExpanded.value || treeExpandAllApplied.value)
const treeExpandAllLoading = ref(false)
/**
 * How many entries "expand all" may open. Past a few thousand rendered rows the
 * panel starts dropping frames, so the whole tree is fetched once in the
 * background: at or under the limit the click expands it in one go, above it
 * the button is simply not offered. The number is a setting (设置 → 文件 →
 * 全部展开上限), default 500; counting on the server keeps this from being a
 * walk of one request per folder.
 */
const DEFAULT_TREE_EXPAND_LIMIT = 500
const treeExpandLimit = computed(() => {
  const n = Number(localConfig.fileTreeExpandLimit)
  return Number.isFinite(n) && n >= 1 ? Math.floor(n) : DEFAULT_TREE_EXPAND_LIMIT
})
const treeBulk = ref(null)
const treeBulkLoading = ref(false)
let treeBulkSeq = 0
const treeExpandAllowed = computed(() => !!treeBulk.value && !treeBulk.value.truncated)
const treeExpandButtonTitle = computed(() => {
  if (treeExpandAllLoading.value) return t('file.treeExpanding')
  if (treeBulkLoading.value) return t('file.treeCounting')
  if (!treeShowsCollapse.value && !treeExpandAllowed.value) {
    return t('file.treeTooLarge', { limit: treeExpandLimit.value })
  }
  return treeShowsCollapse.value ? t('file.treeCollapseAll') : t('file.treeExpandAll')
})
const treeExpandButtonDisabled = computed(() =>
  treeExpandAllLoading.value || treeBulkLoading.value || (!treeShowsCollapse.value && !treeExpandAllowed.value),
)

/**
 * Fetch the whole subtree in the background so the button knows — before the
 * user clicks — whether expanding is affordable. The response doubles as the
 * expand-all payload, so the click itself does no walking.
 */
async function probeTreeSize() {
  const seq = ++treeBulkSeq
  treeBulk.value = null
  if (viewMode.value !== 'tree' || searchHasQuery.value) {
    treeBulkLoading.value = false
    return
  }
  treeBulkLoading.value = true
  try {
    const result = await fileTree.fetchFullTree(treeExpandLimit.value)
    if (seq === treeBulkSeq) treeBulk.value = { epoch: fileTree.currentEpoch(), ...result }
  } catch (e) {
    if (seq === treeBulkSeq) treeBulk.value = null
    appLog.w('fileManager', 'tree size probe failed', e)
  } finally {
    if (seq === treeBulkSeq) treeBulkLoading.value = false
  }
}

// The limit lives in Settings; changing it while the tree is open must re-count
// so the button's availability follows immediately (this component is kept
// alive across tab switches and never remounts).
watch(() => localConfig.fileTreeExpandLimit, () => {
  if (viewMode.value === 'tree') probeTreeSize()
})

async function toggleTreeExpandAll() {
  if (treeExpandButtonDisabled.value) return
  if (treeShowsCollapse.value) {
    treeExpandAllApplied.value = false
    treeCommand.value = { type: 'collapse', seq: Date.now() }
    return
  }
  const bulk = treeBulk.value
  if (!bulk || bulk.truncated) return
  treeExpandAllLoading.value = true
  try {
    // Search trees are already complete; only the browse tree is swapped.
    if (!treeIsSearch.value) {
      if (bulk.epoch !== fileTree.currentEpoch()) return
      fileTree.replaceRoots(bulk.nodes)
      // Let the tree's data-swap reset run first, then open everything: the
      // reset clears expansion, so expanding in the same tick would be undone.
      await nextTick()
    }
    treeCommand.value = { type: 'expand', seq: Date.now() }
    treeExpandAllApplied.value = true
  } finally {
    treeExpandAllLoading.value = false
  }
}

/**
 * All currently visible tree-leaf paths, in display order. Shift+click range
 * selection and anchor validation must use these in tree mode: `displayEntries`
 * only holds the current directory's flat listing, so a tree path like
 * `web/src/foo.ts` would never resolve against it and ranges would collapse
 * into single selections.
 */
function collectTreeLeafPaths(nodes, root, out = []) {
    for (const n of nodes) {
        if (n.isDir) collectTreeLeafPaths(n.children, root, out)
        else out.push(joinPath(root, n.path))
    }
    return out
}
const treeLeafPaths = computed(() =>
    collectTreeLeafPaths(activeTreeRoots.value, treeIsSearch.value ? '' : (props.currentDir || '').replace(/\/+$/, '')),
)
// ── Preview mode: single-click a file to open the quick preview card ──
// The card itself is the shared CodeLinkPreview surface, anchored at the row.
// Touch uses the same switch: first tap previews, tapping the selected row
// again enters it (viewer / navigate).
const filePreviewMode = ref(localConfig.filePreviewMode === true)
watch(filePreviewMode, v => setLocalConfig('filePreviewMode', v))
// FileManagerContent is kept alive (v-show) across tab switches, so it never
// remounts to pick up a change made from the Settings drawer. Mirror it.
watch(() => localConfig.filePreviewMode, v => { filePreviewMode.value = v === true })

/**
 * One gate for every view mode: the preview switch alone decides whether a
 * click previews. Tree / list / grid must behave identically — tree mode used
 * to preview regardless of the switch, which made the toolbar toggle a lie.
 */
const previewActive = computed(() => filePreviewMode.value)

function togglePreviewMode() {
    filePreviewMode.value = !filePreviewMode.value
    toast?.show(
        t(filePreviewMode.value ? 'file.toggleToast.on' : 'file.toggleToast.off', { name: t('file.toggleNames.previewMode') }),
        { icon: filePreviewMode.value ? 'eye' : 'blocked', type: 'info', duration: 1800 },
    )
}

/** Tree/list/grid cycle: the glyph shows the mode currently on, and the title
 *  says which one a click moves to — the glyph used to show the NEXT mode,
 *  which read as "the button is in a state the view is not". */
const nextViewMode = computed(
    () => VIEW_MODES[(VIEW_MODES.indexOf(viewMode.value) + 1) % VIEW_MODES.length],
)
const viewSwitchTitle = computed(() =>
    t('file.viewSwitchTo', { view: t(`file.toggleValues.${nextViewMode.value}`) }),
)
function toggleViewMode() {
    viewMode.value = nextViewMode.value
    toast?.show(
        t('file.toggleToast.onAlternate', {
            name: t('file.toggleNames.viewMode'),
            value: t(`file.toggleValues.${viewMode.value}`),
        }),
        { icon: 'eye', type: 'info', duration: 1800 },
    )
}

/**
 * Hidden files: the state lives in the parent (`showHidden`), so the toast is
 * reported BEFORE the emit, from the value that is about to be replaced.
 */
function toggleHiddenWithToast() {
    const next = !props.showHidden
    emit('toggleHidden')
    toast?.show(
        t('file.toggleToast.onAlternate', {
            name: t('file.toggleNames.hiddenFiles'),
            value: t(next ? 'file.toggleValues.hiddenShown' : 'file.toggleValues.hiddenHidden'),
        }),
        { icon: next ? 'eye' : 'blocked', type: 'info', duration: 1800 },
    )
}

const codeLinkPreview = useCodeLinkPreview({
    // Gates on the file manager's own preview switch, in every view mode.
    enabled: previewActive,
    outsideClickIgnoreSelector: '.file-item, .grid-item',
    source: 'browse',
})

// ── Docked preview pane (below on narrow panels, right on wide ones) ───────
// The pane is visible while preview mode is on AND a file is open; the close
// button collapses it without turning preview mode off, so the list fills the
// panel until the next single-click re-opens it.
const previewSplitRatio = ref(clampPreviewRatio(readPanelState('fmPreviewRatio')))
/**
 * Set false by the pane's close button; reset true on every new preview.
 *
 * Persisted (registry id `fmPreviewOpen`) so a collapsed pane stays collapsed
 * across reloads — it is part of the layout the user arranged. Only the two
 * EXPLICIT paths below persist: the close button and opening a preview. The
 * side effects that merely react to something else (preview mode switched off,
 * directory changed) clear the in-memory value without recording it, because
 * those are not the user saying "I want this pane collapsed from now on".
 */
const previewPaneOpen = ref(readPanelState('fmPreviewOpen'))

// Re-read when the layout-memory scope or project root changes (this component
// outlives a project switch only via the keyed subtree, but the scope switch
// happens in place, with the component mounted).
watch(layoutEpoch, () => {
    previewPaneOpen.value = readPanelState('fmPreviewOpen')
    previewSplitRatio.value = clampPreviewRatio(readPanelState('fmPreviewRatio'))
})

/** Keep the pane a genuine split — reject a degenerate 0 or 1 ratio. */
function clampPreviewRatio(ratio) {
    return ratio > 0 && ratio < 1 ? ratio : DEFAULT_FM_PREVIEW_RATIO
}

function onPreviewRatioChange(ratio) {
    previewSplitRatio.value = ratio
    writePanelState('fmPreviewRatio', ratio)
}

/** Split only when preview mode is on and something is previewed, and the pane
 *  isn't collapsed. A directory target counts (its listing is the preview). */
const previewPaneEnabled = computed(() =>
    previewActive.value && previewPaneOpen.value && previewTargetActive.value,
)

/** True when the pane has content to show — either a file preview or a
 *  directory listing. */
const previewTargetActive = computed(() =>
    codeLinkPreview.visible.value || dirPreviewPath.value !== '',
)

/** The directory whose contents the pane lists. Empty when previewing a file
 *  (or nothing). Set by a directory click; cleared by a file click. */
const dirPreviewPath = ref('')

const dirPreview = useDirPreview({
    active: computed(() => filePreviewMode.value && previewPaneOpen.value && dirPreviewPath.value !== ''),
    dirPath: dirPreviewPath,
    showHidden: computed(() => props.showHidden),
})

/** The pane (and the card inside it) exists only while the split is active. */
const previewPaneVisible = computed(() => previewPaneEnabled.value)

/** Which body the pane renders: a directory listing or a file preview. */
const previewShowsDir = computed(() => dirPreviewPath.value !== '')

/** Base name of the directory the pane lists, for the pane toolbar title. */
const dirPreviewName = computed(() => {
    const p = dirPreviewPath.value
    if (!p) return ''
    const base = p.replace(/\/+$/, '').split('/').pop()
    return base || p
})

// Minimum pane heights. Mobile viewports are short (a phone leaves ~500px for
// the panel), so the desktop minimums would leave almost no room to drag; use
// tighter floors there and keep the roomier desktop values on a PC.
const previewPaneMinTop = computed(() => (isTouchPrimary.value ? 120 : 160))
const previewPaneMinBottom = computed(() => (isTouchPrimary.value ? 140 : 200))

// ── Wide panel: files on the left / preview on the right ──────────────────
// The project-history panel switches to two columns when it is wide enough
// (container query at 40rem = list 16rem + content 24rem). SplitView's axis is
// a JS prop, so the same decision is made here from the panel's own measured
// width — NOT the viewport: in a docked layout the panel is only part of the
// window, and a viewport query would claim two columns fit when they do not.
// The axis depends on width alone, never on the file display mode.
// 16rem listing + 24rem content are the readable floors; the extra 10rem is
// deliberate breathing room, so the split only appears when the panel is
// genuinely wide instead of squeezing both columns to their minimum.
const PREVIEW_COLUMN_MIN_WIDTH = (16 + 24 + 10) * 16  // 50rem at the 16px design base
const LIST_PANE_MIN_WIDTH = 16 * 16       // 16rem, min readable width of the listing
const CONTENT_PANE_MIN_WIDTH = 24 * 16    // 24rem, min readable width of the content
const listPaneMinWidth = LIST_PANE_MIN_WIDTH
const contentPaneMinWidth = CONTENT_PANE_MIN_WIDTH

const rootEl = ref(null)
// Design px (CSS px divided by the applied UI scale), so the threshold means
// the same thing at every zoom level — matching how rem-based CSS sees it.
const panelWidthDesignPx = ref(0)
let panelResizeObserver = null

function measurePanelWidth() {
    const el = rootEl.value
    if (!el || typeof el.getBoundingClientRect !== 'function') return
    const cssWidth = el.getBoundingClientRect().width
    if (cssWidth > 0) panelWidthDesignPx.value = cssWidth / readAppliedUIScale()
}

function onPanelScaleChange() { measurePanelWidth() }

/** Two columns while the panel is wide enough for both readable minimums,
 *  whatever the pane shows — a file preview and a directory listing are the
 *  same pane, so they must sit on the same side. Narrow panels stack it below.
 *  View mode plays no part. */
const previewColumnSplit = computed(() =>
    previewPaneEnabled.value && panelWidthDesignPx.value >= PREVIEW_COLUMN_MIN_WIDTH,
)

// SplitView names its slots by axis: #top/#bottom stacked, #left/#right side
// by side. One copy of each pane serves both through these runtime names.
const firstPaneSlot = computed(() => previewColumnSplit.value ? 'left' : 'top')
const secondPaneSlot = computed(() => previewColumnSplit.value ? 'right' : 'bottom')

function collapsePreviewPane() {
    previewPaneOpen.value = false
    writePanelState('fmPreviewOpen', false)
}

/**
 * Whether a single click opens the docked preview instead of only selecting.
 *
 * The preview switch is the only gate, in every view mode. Directories are the
 * exception: a tree directory row expands in place (its own handler stops
 * propagation), and a list/grid directory click may preview its listing when
 * the switch is on.
 *
 * Keeping this as the single gate (rather than inlining a view-mode check in
 * every click path) means multi-select / shift-click / drag still take
 * precedence.
 */
function shouldPreviewOnClick(action, path) {
    if (!path) return false
    if (action === 'file') return previewActive.value
    return filePreviewMode.value && action === 'dir'
}

/** Show a directory's listing in the pane. Clears any file preview so the two
 *  bodies never fight over the same pane.
 *
 *  `dirPath` is the ROW's own path; an escaping symlink is listed through its
 *  resolved target instead (see enterPathOf), so the pane does not re-request
 *  the link's base-relative path and get "access denied". */
function showDirPreview(dirPath) {
    codeLinkPreview.close()
    dirPreviewPath.value = enterTargetFor(dirPath)
    previewPaneOpen.value = true
    writePanelState('fmPreviewOpen', true)
    // Opening the pane shrinks the list to the top half of the split, which can
    // push the just-clicked entry out of view — re-assert it once the split has
    // relaid out (`nearest` leaves an entry that is still visible untouched).
    scrollSelectedIntoView(selectedPath.value)
}

/** Show a file preview in the pane, dropping any directory listing. */
function showFilePreview(filePath, anchorEl) {
    dirPreviewPath.value = ''
    previewPaneOpen.value = true
    writePanelState('fmPreviewOpen', true)
    codeLinkPreview.showPreview({ filePath, anchorEl }, 'docked')
    scrollSelectedIntoView(selectedPath.value)
}

/** Pane clicked a directory: navigate the main list into it and collapse the
 *  pane. The listing the pane showed has become the main list, so keeping the
 *  pane open would just duplicate it — and the two must never disagree.
 *
 *  A child that is itself an escaping symlink is entered through its resolved
 *  target (reported on the pane entry), not the link's own path — the latter
 *  would be refused by the listing endpoint. */
function onDirPreviewOpenDir(name) {
    const entry = dirPreview.entries.value.find(e => e.name === name)
    const target = entry?.target || joinPath(dirPreviewPath.value || props.currentDir, name)
    dirPreviewPath.value = ''
    emit('navigateDir', target)
}

/** Pane clicked a file: open it in the full-screen viewer, matching a
 *  double-click in the main list. */
function onDirPreviewOpenFile(name) {
    emit('selectFile', joinPath(dirPreviewPath.value || props.currentDir, name))
}

/** Pane's "open directory" button: open the LISTED directory itself in the
 *  main list (not a child). Same destination as clicking a child would reach,
 *  just one level up — the listing becomes the main list, so the pane collapses
 *  to avoid showing it twice. */
function onDirPreviewOpenSelf() {
    const target = dirPreviewPath.value
    if (!target) return
    dirPreviewPath.value = ''
    emit('navigateDir', target)
}

/** Close the preview when the directory it was anchored in changes. Turning
 *  preview mode / desktop-ness off is handled by the composable's own
 *  enabled-watch. */
watch(() => props.currentDir, () => {
    codeLinkPreview.close()
    dirPreviewPath.value = ''
})

// Turning preview mode off collapses the pane too (the composable closes its
// own state via the enabled-watch; this drops the split back to a full list).
// No view-mode exception: the switch owns the pane in tree mode as well.
watch(filePreviewMode, on => {
    if (!on) {
        previewPaneOpen.value = false
        dirPreviewPath.value = ''
    }
})

// ── Unified selection for both files and directories ──
const selectedPath = ref('')
/**
 * Directory focused by a tree-row click. Kept separate from `selectedPath`:
 * expanding a directory must not change selection/preview state, but the
 * breadcrumb should point at the directory the user is looking at.
 */
const treeFocusPath = ref('')
watch(selectedPath, () => { treeFocusPath.value = '' })
watch([() => props.currentDir, viewMode], () => { treeFocusPath.value = '' })
/**
 * PC Shift+click anchor — the last plainly-clicked entry. Shift+click selects
 * the contiguous range from this anchor to the clicked entry (inclusive), in
 * the current display order.
 */
const rangeAnchorPath = ref('')
/** Selection snapshot taken when the anchor is set; the range rebuilds on it. */
let rangeBaseSelection = new Set()

/** Drop the range anchor + snapshot (used when the listing they refer to changes). */
function clearRangeAnchor() {
    rangeAnchorPath.value = ''
    rangeBaseSelection = new Set()
}
// Sync from external file selection (e.g. chat annotation, search).
// Only push a real path in: closing the viewed file nulls `currentFile`, and
// blanking the highlight then would drop the selection the user just had.
// Directory changes clear `selectedPath` on their own (see the currentDir
// watcher), so a null here never needs to clear it.
watch(() => props.currentFile?.path ?? '', p => { if (p) selectedPath.value = p })

/**
 * Breadcrumb location shown in the nav row.
 *
 * list/grid and search stay bound to the browsed directory (`currentDir`) —
 * that is the location those views represent. Tree mode instead follows the
 * focused item: clicking a file points the crumb trail at the file's parent,
 * clicking a directory points it at that directory. Crucially this is a
 * DISPLAY-only binding: it never writes `currentDir`, so the tree is not
 * reloaded and the user's expanded folders are preserved (the two-state model
 * shared with VS Code / JetBrains — focus vs. browse root stay separate).
 */
const breadcrumbPath = computed(() => {
    if (viewMode.value !== 'tree' || treeIsSearch.value) return props.currentDir
    // A directory click publishes treeFocusPath without touching selection.
    if (treeFocusPath.value) return treeFocusPath.value
    if (!selectedPath.value) return props.currentDir
    // Lazy tree: a deeply selected file may not be loaded yet, so we can't
    // check treeLeafPaths membership here. Showing its parent directory is
    // correct whether or not that folder is currently expanded.
    return dirName(selectedPath.value)
})

/**
 * Reveal a focused path inside the tree WITHOUT changing `currentDir`: expand
 * every ancestor directory (the recursive FileTreeView instances each open
 * the ones they own via the shared command), then scroll the target row into
 * view once it renders. This is the "focus vs. browse root" split — external
 * file opens scroll/highlight but never reload the tree.
 *
 * `paths` are node-relative (tree nodes are keyed relative to rootDir), while
 * `selectedPath` uses the host's absolute/project path shape. Strip rootDir
 * before feeding the command so the two path spaces line up.
 */
/** Find a node by its tree-relative path (used by reveal to load ancestors). */
function findTreeNode(nodes, path) {
    for (const n of nodes || []) {
        if (n.path === path) return n
        if (n.isDir && path.startsWith(n.path + '/')) {
            const found = findTreeNode(n.children, path)
            if (found) return found
        }
    }
    return null
}

let revealRetryTimer = null
async function revealInTree(path) {
    if (viewMode.value !== 'tree' || !path) return
    const root = (props.currentDir || '').replace(/\/+$/, '')
    let rel = path
    if (root && rel.startsWith(root + '/')) rel = rel.slice(root.length + 1)
    // Ancestor directory paths of the target, relative to the tree root.
    const parts = rel.split('/').filter(Boolean)
    const ancestors = []
    for (let i = 0; i < parts.length - 1; i++) ancestors.push(parts.slice(0, i + 1).join('/'))

    // Lazy tree: wait for the first level before resolving ancestors. On a
    // cold open the root fetch is still in flight, so findTreeNode would miss
    // every ancestor and the reveal would silently do nothing.
    if (!treeIsSearch.value) {
        if (!treeRoots.value.length && !treeLoading.value) {
            await fileTree.loadRoot(props.currentDir || '')
        } else {
            await fileTree.whenReady()
        }
    }

    // Lazy tree: load each ancestor level top-down so the target row can exist.
    // (Search results are pre-built, so ensureLoaded is a no-op there.)
    for (const anc of ancestors) {
        const node = findTreeNode(treeRoots.value, anc)
        if (node) await fileTree.ensureLoaded(node)
    }

    if (revealRetryTimer) { clearTimeout(revealRetryTimer); revealRetryTimer = null }
    const issue = () => {
        if (ancestors.length) {
            treeCommand.value = { type: 'reveal', paths: ancestors, seq: Date.now() }
        }
        nextTick(() => {
            const c = fileTreeRef.value
            if (!c) return
            for (const el of c.querySelectorAll('[data-path]')) {
                if (el.getAttribute('data-path') === path) {
                    if (typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest' })
                    return
                }
            }
            // The tree may still be loading; retry briefly until the row lands.
            if ((Date.now() - revealStart) < 2000) {
                revealRetryTimer = setTimeout(issue, 100)
            }
        })
    }
    const revealStart = Date.now()
    issue()
}

// ── Thumbnail loading errors ──
const thumbErrors = reactive(new Set())
function thumbKey(entry) {
    return searchHasQuery.value ? entry.path : entry.name
}
function thumbUrlFor(entry) {
    // Search results carry a project-relative path already (parent directory
    // may differ per result), so build the thumb URL straight from the path.
    if (searchHasQuery.value) {
        return appendThumbVersion(`/api/fs/thumb?target=${encodeURIComponent(entry.path)}&w=80`, entry.path)
    }
    return appendThumbVersion(buildThumbUrl(props.currentDir || '', entry.name), joinPath(props.currentDir || '', entry.name))
}

/**
 * Append the shared media version so a thumbnail whose source image was
 * rewritten in the background re-fetches instead of staying cached. The
 * thumbnail endpoint revalidates on the source file's ETag, but the browser
 * only revalidates when it makes a request at all — a versioned URL guarantees
 * one. Version 0 (never changed) leaves the URL untouched.
 */
function appendThumbVersion(url, path) {
    const v = mediaVersionFor(path)
    if (!v) return url
    return url + `&t=${v}`
}

/**
 * Thumbnails are only mounted once their row scrolls into view.
 *
 * The list renders every entry in the directory at once, so entering a folder
 * with dozens of images previously fired one /api/fs/thumb request per image
 * in the same tick. `loading="lazy"` does NOT prevent that: it defers the
 * browser's own fetch but still creates the <img>, and for the whole initial
 * viewport it fetches immediately — the request burst happens regardless.
 * Each request decodes the full-resolution source and rescales it, so the
 * fan-in saturated the server's CPU (measured: 32 parallel decodes → 638% CPU,
 * with the DB-free /api/dir slowing 16ms → 72ms).
 *
 * Gating on actual visibility keeps the burst proportional to what the user can
 * see. The FileIcon is the placeholder, so layout never shifts.
 */
const visibleThumbKeys = reactive(new Set())
let thumbVisibilityObserver = null
// Elements awaiting observation, keyed by thumb identity. Needed because a
// list re-render can hand us a new element for a key we already saw.
const pendingThumbEls = new Map()

/**
 * Lazily create the observer on first use rather than in onMounted.
 *
 * Template ref callbacks run BEFORE onMounted, so an onMounted-created observer
 * does not exist yet when the first rows register — those rows would take the
 * "no observer" fallback and mount their thumbnails eagerly, silently disabling
 * the gate for the entire first screenful (exactly the burst this exists to
 * prevent).
 */
function getThumbVisibilityObserver() {
  if (thumbVisibilityObserver) return thumbVisibilityObserver
  if (typeof IntersectionObserver === 'undefined') return null
  thumbVisibilityObserver = new IntersectionObserver((entries) => {
    for (const e of entries) {
      if (!e.isIntersecting) continue
      const key = e.target.dataset.thumbKey
      if (key) onThumbVisible(key)
    }
  }, {
    // Start loading slightly before the row is on screen so scrolling stays
    // ahead of the requests.
    rootMargin: '200px 0px',
  })
  return thumbVisibilityObserver
}

function thumbObserve(el, entry) {
    if (!el) return
    const key = thumbKey(entry)
    // Already known visible — the image is about to render; nothing to observe.
    if (visibleThumbKeys.has(key)) return
    const observer = getThumbVisibilityObserver()
    if (!observer) {
        // No IntersectionObserver (very old browser / jsdom without a polyfill):
        // fail open so thumbnails still work, just without the batching win.
        visibleThumbKeys.add(key)
        return
    }
    // The observer callback only receives the element, so carry the identity on
    // it. Set on every call because the same key can be rendered by a fresh
    // element after a list re-render.
    el.dataset.thumbKey = key
    pendingThumbEls.set(key, el)
    observer.observe(el)
}

function onThumbVisible(key) {
    visibleThumbKeys.add(key)
    const el = pendingThumbEls.get(key)
    if (el) {
        thumbVisibilityObserver?.unobserve(el)
        pendingThumbEls.delete(key)
    }
}

/**
 * Reset visibility tracking when the directory (or the search result set)
 * changes: keys are name/path-based, so without this a stale "visible" key
 * could show a thumbnail for an entry the user has not scrolled to yet.
 */
function resetThumbVisibility() {
    visibleThumbKeys.clear()
    pendingThumbEls.clear()
    // disconnect() drops all observations at once — cheaper and safer than
    // unobserving each element, and the next render re-observes what it needs.
    thumbVisibilityObserver?.disconnect()
    // Drop the observer too: the next render recreates it lazily. Keeping it
    // would work, but a fresh instance also clears any queued entries, which
    // matters when the reset races a pending callback.
    thumbVisibilityObserver = null
}

function onThumbError(entry) {
    thumbErrors.add(thumbKey(entry))
}
// Extensions that the backend thumbnail API can decode (Go stdlib: png, jpg, gif).
// SVG, WebP, AVIF, PDF, BMP, TIFF are excluded — they'll cause a 404 round-trip if attempted.

function isThumbable(entry) {
    if (searchHasQuery.value) return isThumbableExt(entry.path)
    return isThumbableEntry(entry)
}

function isThumbLoaded(entry) {
    if (entry.virtual) return false
    return isThumbable(entry) && !thumbErrors.has(thumbKey(entry))
}

/**
 * Whether to actually mount the <img> for this entry: it must be a decodable
 * image, must not have errored, and must have scrolled into view at least once.
 */
function shouldMountThumb(entry) {
    return isThumbLoaded(entry) && visibleThumbKeys.has(thumbKey(entry))
}
function onSortSelect(field) {
  emit('toggleSort', field)
  sortMenuOpen.value = false
}

function closeDropdowns(e) {
  const target = e.target
  // The trigger is a direct child of the toolbar now (no wrapper to match), and
  // this runs on the document AFTER the button's own click — without the guard
  // the menu would open and immediately close again.
  if (sortBtnRef.value?.contains(target)) return
  if (target?.closest('.toolbar-dropdown')) return
  sortMenuOpen.value = false
}

// ── Highlight file item (from navToFileInManager calls in FileHeader/highlight-file-item) ──

let highlightRetryTimer = null
const fileListRef = ref(null)
const fileGridRef = ref(null)
const fileTreeRef = ref(null)

// ── Resident search ──
// The search bar is always visible; typing filters the listing into search
// results. There is no search "mode" to enter or exit — an empty query simply
// shows the current directory listing (search acts as a filter over what you
// are already looking at).
const search = useFileSearch()
const searchDockRef = ref(null)

/** True while the search box has a non-empty query (results view). */
const searchHasQuery = computed(() => !!search.state.query.trim())

// Entering tree mode, changing directory and clearing a search query all need
// the tree's first level. searchHasQuery must be a watch dependency (and the
// watch must live after its declaration) or the tree stays empty after search.
watch(
    [viewMode, () => props.currentDir, showHiddenRef, searchHasQuery],
    ([mode, dir]) => {
        // A different tree is a different expansion state; the "expand all was
        // applied" flag must not leak into it.
        treeExpandAllApplied.value = false
        if (mode !== 'tree' || searchHasQuery.value) {
            fileTree.clear()
            probeTreeSize()
            return
        }
        fileTree.loadRoot(dir || '')
        // Count (and pre-fetch) the whole subtree in the background so the
        // expand-all button already knows whether it is affordable.
        probeTreeSize()
    },
)

/**
 * Search results (<=500, each with a full path) folded into the SAME tree
 * skeleton used by browse mode. Building 500 nodes is <1ms, so no virtual
 * scrolling or incremental construction is needed — just reuse the shared
 * builder. Kept separate from `displayEntries` so the flat list/grid views
 * are untouched.
 */
const searchResultTree = computed(() => {
    if (!searchHasQuery.value) return []
    return buildFilePathTree(
        search.state.results.map(r => ({
            path: r.path,
            name: r.name,
            type: r.type === 'dir' ? 'dir' : 'file',
            parentDir: r.path.includes('/') ? r.path.slice(0, r.path.lastIndexOf('/')) : '',
            matchedIndices: r.matchedIndices,
            size: r.size,
            modified: r.modified,
        })),
    )
})

/** Global scope searches from the project root and always recurses. */
const isGlobalScope = computed(() => search.state.scope === 'global')
const isRecursiveEffective = computed(() => search.effectiveRecursive.value)

/**
 * Search results are shown with their containing directory whenever the search
 * ranges beyond the browsed directory — i.e. recursive (including global)
 * search. A plain current-directory search already shows every hit's location,
 * so the extra path row would be redundant there.
 */
const showResultPath = computed(() => searchHasQuery.value && isRecursiveEffective.value)

/**
 * Copy for the no-results state, stating the search that just came back empty.
 *
 * "No files found" on its own is true and useless: the user cannot tell whether
 * the app looked at one folder or the whole project, so they cannot tell which
 * way to widen. The description names the effective scope (directory / this
 * directory and below / the whole project) and the scope line below offers the
 * wider searches that are still available as one-tap actions.
 *
 * The copy names the search root explicitly (`baseName` from utils/path) even
 * though the browsed directory is already in the header breadcrumb: the search
 * may be rooted anywhere by the time the results arrive.
 */
const noResultsTitle = computed(() => t('file.search.noResultsTitle', { q: search.state.query.trim() }))

const noResultsDesc = computed(() => {
    if (isGlobalScope.value) return t('file.search.noResultsProject')
    // At the project root `currentDir` is empty, so there is no folder name to
    // quote: filling the placeholder with a generic word produced
    // 「只在当前目录「在当前目录」里搜过了」. Those two scopes get their own copy.
    const dir = baseName(props.currentDir)
    if (isRecursiveEffective.value) {
        return dir ? t('file.search.noResultsDeep', { dir }) : t('file.search.noResultsDeepRoot')
    }
    return dir ? t('file.search.noResultsHere', { dir }) : t('file.search.noResultsHereRoot')
})

/**
 * The wider searches the empty state can offer, narrowest first. Each one is
 * rendered as a button; the ones that are already in effect are omitted, so
 * "no results" never shows a shortcut to the state the user is already in.
 *
 * Order is deliberate: "this directory and below" is one step wider than a flat
 * current-directory search, the whole project is the last resort. Inside a
 * global search there is nothing beyond the project, so the list is empty and
 * the state offers only the "clear search" affordance.
 */
const widerSearches = computed(() => {
    const out = []
    if (isGlobalScope.value) return out
    if (!isRecursiveEffective.value) {
        out.push({
            key: 'deep',
            icon: FolderSearch,
            label: t('file.search.widenRecursive', { dir: baseName(props.currentDir) || t('file.search.wordCurrent') }),
            run: () => { search.state.recursive = true; refreshSearchResults() },
        })
    }
    out.push({
        key: 'global',
        icon: Globe,
        label: t('file.search.widenGlobal'),
        run: () => { search.state.scope = 'global'; refreshSearchResults() },
    })
    return out
})

// Search-options description used as the search box placeholder (no separate
// prompt prefix). Word order and spacing follow the active locale, matching
// the pre-refactor FileSearchDrawer header wording.
const searchPlaceholder = computed(() => {
    const s = search.state
    const isEn = locale.value.toLowerCase().startsWith('en')
    const scope = isGlobalScope.value ? t('file.search.wordGlobal') : t('file.search.wordCurrent')
    const verb = t('file.search.wordVerb')
    const recursive = isRecursiveEffective.value

    if (isEn) {
        const words = []
        if (s.exact) words.push(t('file.search.wordExact'))
        if (recursive) {
            const w = t('file.search.wordRecursive')
            words.push(s.exact ? `${w.charAt(0).toLowerCase()}${w.slice(1)}` : w)
        }
        const hasMod = s.exact || recursive
        const verbText = hasMod ? verb : `${verb.charAt(0).toUpperCase()}${verb.slice(1)}`
        words.push(`${verbText} ${scope}`)
        return words.join(' ')
    }
    // zh: [scope][exact][recursive][verb] concatenated without spaces
    const parts = [scope]
    if (s.exact) parts.push(t('file.search.wordExact'))
    if (recursive) parts.push(t('file.search.wordRecursive'))
    parts.push(verb)
    return parts.join('')
})

/** Clear the search query/results. The search bar itself stays visible, so this
 * is the "dismiss the results layer" action used by back-navigation, directory
 * changes and reveal-in-directory. Multi-select is an independent layer and is
 * deliberately left untouched. */
function exitSearch() {
    if (!search.state.query.trim() && search.state.results.length === 0) return
    search.reset() // cancelSearch + clears query/results/total/truncated/searchBasePath
    selectedPath.value = ''
    thumbErrors.clear()
    resetThumbVisibility()
}

/**
 * Escape pressed inside the search dock. The bar is resident, so this must not
 * swallow the key: clear the query first, and fall through to exiting
 * multi-select when there is nothing to clear.
 */
function onSearchDockEscape() {
    if (search.state.query.trim()) {
        exitSearch()
        return
    }
    if (multiSelect.active) exitMultiSelect()
}

/** Focus the resident search box — used by App Ctrl+F. */
function openSearch() {
    nextTick(() => searchDockRef.value?.focus())
}

// ── Content (grep) search dialog ──
// A separate surface from the resident filename filter: this one searches
// inside file contents and jumps to a line. The dialog owns its open state and
// its browse-tab binding; the parent just forwards the two entry points, which
// are also exposed so App can bind a shortcut.
const contentSearchDialogRef = ref(null)

function openContentSearch() {
    contentSearchDialogRef.value?.open()
}

function closeContentSearch() {
    contentSearchDialogRef.value?.close()
}

/**
 * A content-search hit was chosen: open the file at that line.
 *
 * Delegates to the shared `openFilePath`, which owns the entire open pipeline
 * (existence check + toast, project-external handling, content fetch via
 * `store.selectFile`, then the overlay event carrying the line target that the
 * navigation coordinator turns into scroll + highlight). Dispatching
 * `open-file-overlay` directly would skip the content fetch and land on an
 * empty viewer.
 *
 * Source is 'browse' — the dialog lives in the file manager, so Back should
 * return to the browse tab rather than treating this as a chat/task jump.
 *
 * The dialog is deliberately NOT closed here: it is tab-bound, so switching to
 * the view tab hides it, and returning to browse restores the results the user
 * was working through.
 */
function onContentSearchOpenFile(path, line) {
    if (!path) return
    void openFilePath(path, line, undefined, 'browse')
}

/** Enter in the search box opens the highlighted result (files keep search).
 * With no arrow-key highlight yet, the first result is opened — matching the
 * pre-fusion drawer's Enter-on-first-result behavior. In multi-select mode it
 * toggles the highlighted result's selection instead of opening it. */
function confirmSelected() {
    let path = selectedPath.value
    if (!path || !entryByPath(path)) {
        // No (valid) highlighted entry: fall back to the first result.
        const first = displayEntries.value[0]
        if (!first) return
        path = pathOf(first)
    }
    const entry = entryByPath(path)
    if (!entry) return
    if (multiSelect.active) {
        selectedPath.value = path
        toggleSelect(path)
        return
    }
    openItem(entry.type === 'dir' ? 'dir' : 'file', path)
}

/**
 * Re-run the active search so stale results disappear.
 *
 * The result list is a listing of its own: the store's post-mutation
 * `loadFiles()` reloads the browsed directory and never touches it. Mutation
 * handlers therefore have to call this — but only once the mutation has
 * actually landed, which is why it is exposed for the parent (App.vue) rather
 * than called right after `emit()`. Emitting is synchronous while the handlers
 * are async (the single-file delete even blocks on its confirmation dialog),
 * so refreshing at emit time re-scans the tree while the target still exists
 * and the deleted hit stays in the list forever.
 */
function refreshSearchResults() {
    if (search.state.query.trim()) {
        search.startSearch(props.currentDir)
    }
}

/** Reveal a search result's containing directory in the file manager.
 * Clears the query and navigates to the result's parent dir (highlighting it). */
async function onSearchRevealInDir(path) {
    if (!path) return
    exitSearch()
    await navToFileInManager(path)
}

function toggleRecursive() {
    search.state.recursive = !search.state.recursive
    refreshSearchResults()
}

function toggleExact() {
    search.state.exact = !search.state.exact
    refreshSearchResults()
}

function toggleScope() {
    search.state.scope = search.state.scope === 'current' ? 'global' : 'current'
    refreshSearchResults()
}

// Debounced search while typing in the search box. The listing changes with
// every query, so any range anchor from the previous listing is dropped.
watch(() => search.state.query, () => {
    clearRangeAnchor()
    search.startSearch(props.currentDir)
})

// Drop the stale arrow-key highlight whenever the result set is replaced, so
// Enter never opens an entry that no longer belongs to the visible results.
// The result set is also a different listing, so thumbnail visibility restarts:
// keys are path/name based and would otherwise mark not-yet-scrolled results as
// already visible.
watch(() => search.state.results, () => {
    if (search.state.query.trim()) {
        selectedPath.value = ''
        resetThumbVisibility()
    }
})

/**
 * Select the entry at `path` and scroll it into view, retrying the scroll until
 * the entry is rendered (the dir listing may still be reloading after an async
 * refresh). Selection is applied immediately so it never depends on scroll/DOM
 * readiness. When `openFile` is true and the target is a file, it is also opened
 * in the viewer. Shared by the external highlight-file-item event and the
 * new-file/new-folder creation flow.
 */
function scrollToEntryAndSelect(path, { openFile = false } = {}) {
  if (!path) return

  // Select the item visually (directories and files) right away
  selectedPath.value = path
  // Optionally also select the file in the viewer
  const entry = props.entries?.find(en => joinPath(props.currentDir, en.name) === path)
  if (openFile && entry && entry.type !== 'dir') {
    store.selectFile(path)
  }

  if (highlightRetryTimer) { clearTimeout(highlightRetryTimer); highlightRetryTimer = null }

  // The listing container must already be rendered for a scroll to apply.
  // In tree mode the root is the tree wrapper, not fileListRef/fileGridRef.
  const container = fileTreeRef.value || fileListRef.value || fileGridRef.value
  if (!container) return

  // navigateToDir / the post-create refresh is async (API call + DOM render), so
  // retry until the item appears. The budget is time-based rather than a fixed
  // attempt count: a slow /api/dir (large directory, loaded machine, slow link)
  // can outlast a short count, and giving up early leaves the entry selected but
  // scrolled off-screen.
  //
  // "Still waiting for the listing" is detected by the entries prop identity —
  // the store assigns a fresh array on every load, so an unchanged reference
  // means the listing we are waiting for has not arrived yet. A load-in-flight
  // flag is deliberately NOT used: the post-create refresh is silent
  // (dirLoading stays false) and the shared isRefreshing flag clears as soon as
  // refreshCurrentFile returns, which is before loadFiles resolves.
  const initialEntries = props.entries
  const start = Date.now()
  const RETRY_INTERVAL_MS = 100
  const GRACE_MS = 2000      // window for the render tick after the listing lands
  const MAX_WAIT_MS = 15000  // cap on waiting for the listing itself
  const tryHighlight = () => {
    // Compare data-path directly instead of interpolating it into a selector:
    // CSS.escape is missing in jsdom (and old WebViews), and a path containing
    // a quote or bracket would break the selector.
    let item = null
    for (const el of container.querySelectorAll('.file-item, .grid-item')) {
      if (el.getAttribute('data-path') === path) { item = el; break }
    }
    if (!item) {
      const elapsed = Date.now() - start
      const listingArrived = props.entries !== initialEntries
      const budget = listingArrived ? GRACE_MS : MAX_WAIT_MS
      if (elapsed < budget) {
        highlightRetryTimer = setTimeout(tryHighlight, RETRY_INTERVAL_MS)
      }
      return
    }

    // jsdom (tests) may not implement scrollIntoView — guard it
    if (typeof item.scrollIntoView === 'function') {
      item.scrollIntoView({ block: 'center', behavior: 'smooth' })
    }
  }
  tryHighlight()
}

function handleHighlightFileItem(e) {
  // External highlight (e.g. open-file-in-directory) targets the directory
  // listing — clear any active search first so the entry can be shown.
  exitSearch()
  scrollToEntryAndSelect(e.detail?.path, { openFile: true })
  // In tree mode also expand + scroll to the focused row; this never touches
  // currentDir, so the browse root and the user's folded folders are intact.
  revealInTree(e.detail?.path)
}

onMounted(() => {
  document.addEventListener('click', closeDropdowns)
  document.addEventListener('keydown', handleKeydown)
  window.addEventListener('highlight-file-item', handleHighlightFileItem)
  // Initial load when the persisted view is already `tree` (no viewMode
  // change would fire the watcher in that case).
  if (viewMode.value === 'tree' && !searchHasQuery.value) {
    fileTree.loadRoot(props.currentDir || '')
    probeTreeSize()
  }

  // Track the panel's own width for the tree left/right column decision.
  measurePanelWidth()
  if (typeof ResizeObserver !== 'undefined' && rootEl.value) {
    panelResizeObserver = new ResizeObserver(measurePanelWidth)
    panelResizeObserver.observe(rootEl.value)
  }
  window.addEventListener(UI_SCALE_EVENT, onPanelScaleChange)
})
onUnmounted(() => {
  document.removeEventListener('click', closeDropdowns)
  document.removeEventListener('keydown', handleKeydown)
  window.removeEventListener('highlight-file-item', handleHighlightFileItem)
  window.removeEventListener(UI_SCALE_EVENT, onPanelScaleChange)
  panelResizeObserver?.disconnect()
  panelResizeObserver = null
  if (highlightRetryTimer) { clearTimeout(highlightRetryTimer); highlightRetryTimer = null }
  if (revealRetryTimer) { clearTimeout(revealRetryTimer); revealRetryTimer = null }
  if (pasteOverlayTimer) { clearTimeout(pasteOverlayTimer); pasteOverlayTimer = null }
  thumbVisibilityObserver?.disconnect()
  thumbVisibilityObserver = null
  pendingThumbEls.clear()
})

// ── Unified display source: directory entries or live search results ──
// All entry interactions (click/dblclick/ctx-menu/keyboard/multi-select) read
// from displayEntries and resolve paths via pathOf(), so the same handlers
// serve both browse and search views.
//
// With an empty query the current directory listing is shown as-is — searching
// acts as a filter over the files you are already looking at.
function browseToDisplay(entry) {
    return {
        name: entry.name,
        type: entry.type,
        path: joinPath(props.currentDir, entry.name),
        size: entry.size,
        modified: entry.modified,
        symlink: entry.symlink,
        broken: entry.broken,
        target: entry.target,
        ignored: entry.ignored,
        // Both flags the backend already sends must survive this projection:
        // `archive` is what makes the row offer "解压" and the archive icon,
        // `virtual` is what hides the mutating actions for an entry inside an
        // archive. Dropping them here is silent — the menu simply never shows.
        archive: entry.archive,
        virtual: entry.virtual,
    }
}

const displayEntries = computed(() => {
    if (search.state.query.trim()) {
        const list = search.state.results.map(toDisplayEntry)
        if (props.sortField) list.sort(compareEntries)
        return list
    }
    return visibleEntries.value.map(browseToDisplay)
})

/**
 * The browsed directory in the form the backend expects for row actions.
 *
 * Inside the project that is the project-relative path. When browsing a
 * project-EXTERNAL directory it is an absolute path, which must be passed
 * through untouched — stripping its leading "/" would silently retarget every
 * create/paste/upload at the project root instead.
 */
/**
 * True while the manager is browsing a directory OUTSIDE the project root.
 * loadFiles routes absolute paths through /api/projects (see utils/dirList.ts),
 * so the absolute form of currentDir is exactly the external signal.
 */
const isExternalDir = computed(() => isAbsolutePath(props.currentDir || ''))
const inArchiveDir = computed(() => isArchiveVirtualPath(props.currentDir || ''))

/**
 * Whether "up one level" can actually go anywhere. False at the project root
 * (empty currentDir) and at a filesystem root, where dirName is self-referential
 * — the same predicate the back state machine uses, so the button and Back
 * agree about when the action is a no-op.
 */
const hasParentDir = computed(() => {
  const dir = props.currentDir || ''
  if (dir === '') return false
  return dirName(dir) !== dir
})

/**
 * The nav row exists for the project root too (see the template), so the dead
 * up-button there needs its own explanation: "up one level" from the project
 * root goes nowhere, but that is not a filesystem root — saying so would be
 * wrong.
 */
const upTitle = computed(() => {
  if (hasParentDir.value) return t('file.nav.parentDir')
  return isExternalDir.value ? t('file.nav.fsRoot') : t('file.nav.projectRoot')
})

/**
 * The nav row is shown for every listed directory, including the project root
 * (empty `currentDir`), so the breadcrumb and its copy-path button stay
 * available there. It stays hidden when no project is loaded — there is no root
 * to name and nothing to copy.
 */
const showDirNav = computed(() => (props.currentDir || '') !== '' || !!store.state.projectRoot)

function currentDirPath() {
    const dir = props.currentDir || ''
    return isAbsolutePath(dir) ? dir : dir.replace(/^\/+/, '')
}

function pathOf(entry) {
    return entry.path != null ? entry.path : joinPath(props.currentDir, entry.name)
}

/**
 * The path to ENTER a directory through, which differs from pathOf() for a
 * symlink-to-directory whose target escapes the browsed base.
 *
 * Such a link's own path resolves outside the base, so the listing endpoint
 * refuses to follow it ("access denied"). The backend instead reports the
 * link's resolved absolute target (`entry.target`), and the client navigates
 * THERE — an ordinary directory served by the external-browsing endpoint.
 * Every other entry (including symlinks that stay inside the base) is entered
 * through its own path, so row identity and selection keep using pathOf().
 */
function enterPathOf(entry) {
    return entry.target || pathOf(entry)
}

function keyOf(entry) {
    return entry.path != null ? entry.path : entry.name
}

/**
 * Tooltip for a row. Search hits always show their full path (they may live
 * outside the browsed directory); a gitignored entry explains the dimming so the
 * faded look does not read as a bug.
 */
function entryTitle(entry) {
    const parts = []
    if (searchHasQuery.value) parts.push(pathOf(entry))
    if (entry.ignored) parts.push(t('file.gitIgnored'))
    return parts.length ? parts.join('\n') : undefined
}

function entryByPath(path) {
    return displayEntries.value.find(en => pathOf(en) === path) || null
}

/**
 * The archive flags for a path, from whichever view is on screen.
 *
 * The list/grid views resolve through `displayEntries`; the tree view renders
 * from its own node list, so `entryByPath` finds nothing there. Reading the
 * flags from the tree node as well is what keeps 解压 available (and the
 * mutating actions hidden) for an archive row in tree mode.
 */
function archiveFlagsFor(path) {
    const entry = entryByPath(path)
    if (entry?.archive || entry?.virtual) {
        return { archive: entry.archive, virtual: entry.virtual }
    }
    const root = (props.currentDir || '').replace(/\/+$/, '')
    let rel = path
    if (root && rel.startsWith(root + '/')) rel = rel.slice(root.length + 1)
    const node = findTreeNode(activeTreeRoots.value, rel)
    return { archive: node?.archive ?? node?.file?.archive, virtual: node?.virtual ?? node?.file?.virtual }
}

/**
 * Infer {name, type} for an arbitrary project-relative path (used by clipboard
 * shortcuts / batch ops where the source may be a directory entry OR a search
 * result that no longer matches the current dir listing).
 */
function metaForPath(path) {
    const name = path.split('/').pop() || ''
    // Exact path match wins: a search hit carries the authoritative type for
    // that path, while the browse lookup below only matches by NAME and would
    // pick the same-named entry of the browsed directory instead.
    const hit = search.state.results.find(r => r.path === path)
    if (hit) return { type: hit.type === 'dir' ? 'dir' : 'file', name }
    const browse = props.entries?.find(e => e.name === name)
    if (browse) return { type: browse.type, name }
    return { type: 'file', name }
}

// ── Multi-select ──
const { state: multiSelect, enterMultiSelect: _enterMultiSelect, enterMultiSelectKeepSelection, exitMultiSelect: _exitMultiSelect, toggleSelect } = _createMultiSelect()

/** Enter multi-select with a clean selection — the range anchor resets too. */
/** Multi-select: the row turns into a batch toolbar, but say so out loud too. */
function toggleMultiSelectWithToast() {
    const entering = !multiSelect.active
    if (entering) enterMultiSelect()
    else exitMultiSelect()
    toast?.show(
        t(entering ? 'file.toggleToast.on' : 'file.toggleToast.off', { name: t('file.toggleNames.multiSelect') }),
        { icon: 'eye', type: 'info', duration: 1800 },
    )
}

function enterMultiSelect() {
    _enterMultiSelect()
    clearRangeAnchor()
}

/** Exit multi-select and drop the range anchor along with the selection. */
function exitMultiSelect() {
    _exitMultiSelect()
    clearRangeAnchor()
}

defineExpose({
    multiSelectState: multiSelect,
    viewMode,
    // "Search active" now means the results layer is showing (non-empty query),
    // not a separate mode — back-navigation dismisses it by clearing the query.
    searchActive: searchHasQuery,
    _setViewMode(val) { viewMode.value = val },
    _setPanelWidth(val) { panelWidthDesignPx.value = val },
    previewColumnSplit,
    _setSelectedPath(val) { selectedPath.value = val },
    _setSearchQuery(val) { search.state.query = val },
    _getSelectedPath() { return selectedPath.value },
    _getFilteredEntries() { return filteredEntries.value },
    _setIsDragOver(val) { isDragOver.value = val },
    openSearch,
    closeSearch: exitSearch,
    openContentSearch,
    closeContentSearch,
    exitMultiSelect,
    focusSearchInput() { searchDockRef.value?.focus() },
    // Called by App.vue AFTER a rename/delete/move finished: the search result
    // list is not derived from the browsed directory, so the store's reload
    // does not refresh it (see the function's own comment).
    refreshSearchResults,
})

const isAllSelected = computed(() => {
    if (!multiSelect.active || displayEntries.value.length === 0) return false
    return displayEntries.value.every(e => multiSelect.selected.has(pathOf(e)))
})

function toggleSelectAll() {
    if (isAllSelected.value) {
        // Deselect all visible
        displayEntries.value.forEach(e => multiSelect.selected.delete(pathOf(e)))
    } else {
        // Select all visible
        displayEntries.value.forEach(e => multiSelect.selected.add(pathOf(e)))
    }
    // Refresh the range snapshot so a following Shift+click extends the
    // select-all result instead of silently discarding it.
    refreshRangeSnapshot()
}

/**
 * Re-snapshot the current selection without moving the anchor. Used by
 * selection changes that are not plain clicks (select-all, Space toggle) so the
 * next Shift+click builds on them rather than overwriting them.
 */
function refreshRangeSnapshot() {
    rangeBaseSelection = new Set(multiSelect.selected)
}

// Clear the active search and multi-selection on directory change — both layers
// refer to the entries of the directory being left. The range anchor is dropped
// too, since it points at an entry from the previous listing.
watch(() => props.currentDir, () => {
    exitSearch()
    if (multiSelect.active) exitMultiSelect()
    clearRangeAnchor()
    thumbErrors.clear()
    resetThumbVisibility()
    selectedPath.value = ''
})

/**
 * Directory the "up one level" button was just used to leave, so it can be
 * highlighted in its parent's listing once that listing arrives. Holds
 * `{ parent, path }`: `parent` is the directory we are navigating to and `path`
 * is the child entry to select there.
 */
let pendingParentSelect = null

/**
 * Up-one-level button: navigate to the parent directory and, once its listing
 * is rendered, select + scroll to the child we came from (Explorer/Finder
 * behavior). Emitting navigateDir directly — rather than reusing the back
 * state machine — keeps the button's meaning fixed: back-navigation could
 * resolve to a search/multi-select/origin step instead of walking up.
 */
function goToParentDir() {
    // navigateToDir silently no-ops while a load is in flight; setting a pending
    // selection now would fire against an unrelated listing later.
    if (props.dirLoading) return
    const child = baseName(props.currentDir)
    if (!child) return
    const parent = dirName(props.currentDir)
    // Already at a filesystem root ("/", "C:/") while browsing an external
    // tree: dirName returns the root itself, so there is nothing to walk up to.
    // (For a project-relative single segment dirName yields "" — the project
    // root — which IS a valid parent, so only the identity case is skipped.)
    if (parent === props.currentDir) return
    pendingParentSelect = { parent, path: props.currentDir }
    emit('navigateDir', parent)
}

// Post-flush so this runs after the watcher above has cleared the selection
// (pre-flush watchers on the same source run in creation order), and after the
// new listing has rendered — which is what scrollToEntryAndSelect retries on.
watch(() => props.currentDir, () => {
    const pending = pendingParentSelect
    if (!pending) return
    pendingParentSelect = null
    // A different directory means the user navigated elsewhere in the meantime;
    // the pending child no longer belongs to the visible listing.
    if (props.currentDir !== pending.parent) return
    scrollToEntryAndSelect(pending.path)
}, { flush: 'post' })

// ── Favorites (folders and files) ──
//
// The star button in the nav row opens a menu of bookmarked paths (newest on
// top) plus an add/remove row for the current directory. A file OR folder can
// also be starred from its context menu. Bookmarks store the path string the
// manager is navigating by (project-relative in-project, absolute when
// external) plus the kind, so a jump enters the same normalization + existence
// check as the jump dialog — for a file that means revealing it in its folder.
/**
 * The directory identity used for bookmarking. The project root itself has an
 * empty `currentDir`, which is a valid target (the backend resolves ""), but a
 * bare "" is a poor key — use the absolute project root so starring the root
 * yields a meaningful menu label and a path the jump dialog can re-enter.
 */
const favoriteTargetPath = computed(() => {
    const dir = props.currentDir || ''
    if (dir !== '') return dir
    return normalizeSlashes(store.state.projectRoot || '')
})

const { favorites: favoriteEntries, refresh: refreshFavorites, isFavorited, addFavorite, removeFavorite } = useFavorites()
/** Newest first: the row the user just starred is the one they want on top. */
const favoriteEntryList = computed(() => [...favoriteEntries.value].reverse())
const currentDirStarred = computed(() => isFavorited(favoriteTargetPath.value))

const favoritesOpen = ref(false)

function openFavorites() {
    // Re-read on every open: bookmarks are a browser-level list, so another tab
    // may have changed them.
    refreshFavorites()
    favoritesOpen.value = true
}

/** Star/unstar the entry the context menu was opened on (file or folder). */
function toggleContextFavorite() {
    const entry = ctxMenu.entry
    if (!entry) return
    const path = entry.path
    const starred = isFavorited(path)
    closeCtxMenu()
    if (starred) removeFavorite(path)
    else addFavorite(path, entry.type)
}

/** Star/unstar a row straight from the listing (file or folder). */
function toggleRowFavorite(entry) {
    const path = pathOf(entry)
    if (!path) return
    if (isFavorited(path)) removeFavorite(path)
    else addFavorite(path, entry.type)
}

function toggleCurrentFavorite() {
    const path = favoriteTargetPath.value
    if (!path) return
    if (isFavorited(path)) removeFavorite(path)
    else addFavorite(path, 'dir')
}

async function goToFavorite(entry) {
    favoritesOpen.value = false
    // A folder that is already on screen needs no jump; a file's target is its
    // parent directory, so it always goes through the reveal path.
    if (entry.type !== 'file' && (entry.path || '') === (props.currentDir || '')) return
    await navToFileInManager(entry.path)
}

const ctxMenu = reactive({ visible: false, x: 0, y: 0, entry: null })

/** Whether the entry the context menu was opened on is bookmarked. */
const ctxMenuStarred = computed(() => (
    !!ctxMenu.entry && isFavorited(ctxMenu.entry.path)
))

function closeCtxMenu() {
    ctxMenu.visible = false
    ctxMenu.entry = null
}

/**
 * While a multi-selection exists the context menu offers the batch actions
 * only: the selection is the operand, and the row under the cursor is just
 * where the menu was opened.
 */
const ctxMenuIsBatch = computed(() => multiSelect.active && multiSelect.selected.size > 0)

// ── Unified context menu trigger (right-click + long-press) ──

function onLongPress(entry, e) {
    const touch = e.touches[0]
    ctxMenu.x = toFixedCSS(touch.clientX)
    ctxMenu.y = toFixedCSS(touch.clientY + 10)
    // DirEntry from v-for has no .path — compute it via the mode-aware pathOf.
    // target is carried through for the same reason as in handleCtxMenu.
    ctxMenu.entry = { type: entry.type, name: entry.name, path: pathOf(entry), target: entry.target }
    if (entry.archive) ctxMenu.entry.archive = true
    if (entry.virtual) ctxMenu.entry.virtual = true
    ctxMenu.visible = true
    nextTick(() => clampCtxMenu())
}

function onContainerLongPress(e) {
    // Ignore if touch originated on a file/dir item — child v-long-press handles it
    if (e.target?.closest('.file-item, .grid-item')) return
    // Empty-area menu (paste, new file/folder, terminal) targets the current
    // directory — meaningless while search results are shown, so don't show it.
    if (searchHasQuery.value) return
    // Long-press on empty area — show menu without entry (paste, new file/folder, terminal)
    const touch = e.touches[0]
    ctxMenu.x = toFixedCSS(touch.clientX)
    ctxMenu.y = toFixedCSS(touch.clientY + 10)
    ctxMenu.entry = null
    ctxMenu.visible = true
    nextTick(() => clampCtxMenu())
}

// ── Context menu hit zone (Windows Explorer-like) ──
//
// Only the icon and the name are the entry's hit zone. Right-clicking the
// padding around a row, the size/date meta column or any other part of the row
// falls through to the empty-area menu (paste / new file / new folder /
// terminal), matching Explorer — where the background of the details view is
// background even when a row occupies that pixel.
//
// The name label is `width: 100%` inside the info column, so the blank stretch
// beside a short name is inside `.file-name` and therefore still part of the
// entry; only the strip of the info column outside the label (and everything
// else in the row) is background. Search results opt out of this split — see
// `resolveCtxEntry`.
// The tree view's directory row has its own class names (`ftdr-dir-icon`,
// `ftdr-dir-name`) — without them here, right-clicking a folder in tree mode
// fell through to the empty-area menu and no entry action (解压 included) was
// reachable there at all.
const CTX_ENTRY_ZONE_SELECTOR = '.file-icon-wrap, .grid-thumb, .file-name, .grid-name, .ftdr-dir-icon, .ftdr-dir-name'

/** The row/tile under `el`, or null when `el` is not in the entry's hit zone. */
function resolveCtxEntry(el) {
    const zone = el?.closest?.(CTX_ENTRY_ZONE_SELECTOR)
    if (zone) return zone.closest('.file-item, .grid-item') || null
    // The narrow hit zone exists so the rest of a row falls through to the
    // empty-area menu (paste / new file / new folder), matching Explorer. In
    // search results there is no such menu — it targets the browsed directory,
    // which the results view does not have — so a fall-through means the click
    // is swallowed and nothing happens. Search rows therefore belong to the
    // entry in full, including the parent-directory line, the size/meta column
    // and the "reveal in directory" button, none of which are in the zone.
    if (searchHasQuery.value) return el?.closest?.('.file-item, .grid-item') || null
    return null
}

function handleCtxMenu(e) {
    // When re-triggered from the ctx-overlay (second right-click while the menu
    // is open), e.target is the overlay itself. The overlay covers the whole
    // viewport, so elementFromPoint would return it — temporarily disable its
    // pointer events to reveal the element beneath the cursor.
    let item = resolveCtxEntry(e.target)
    const fromOverlay = !!e.target?.classList?.contains('ctx-overlay')
    if (!item && fromOverlay) {
        const overlay = e.target
        const prev = overlay.style.pointerEvents
        overlay.style.pointerEvents = 'none'
        try {
            const hit = document.elementFromPoint(e.clientX, e.clientY)
            item = resolveCtxEntry(hit)
        } finally {
            overlay.style.pointerEvents = prev
        }
    }
    ctxMenu.x = toFixedCSS(e.clientX)
    ctxMenu.y = toFixedCSS(e.clientY)
    if (!item) {
        // Empty-area menu targets the current directory — skip while showing
        // search results.
        if (searchHasQuery.value) { closeCtxMenu(); return }
        ctxMenu.entry = null
        ctxMenu.visible = true
        nextTick(() => clampCtxMenu())
        return
    }
    const action = item.dataset.action
    const path = item.dataset.path
    const name = item.querySelector('.file-name, .grid-name')?.textContent || ''
    // Carry the escaping-symlink target (if any) so directory-scoped actions
    // (archive, download-tree, open-terminal, paste/move destination) operate on
    // the resolved directory rather than the link's own unenterable path.
    const hit = entryByPath(path)
    const flags = archiveFlagsFor(path)
    ctxMenu.entry = { type: action === 'dir' ? 'dir' : 'file', name, path, target: hit?.target }
    if (flags.archive) ctxMenu.entry.archive = true
    if (flags.virtual) ctxMenu.entry.virtual = true
    ctxMenu.visible = true
    nextTick(() => clampCtxMenu())
}

// Clipboard now supports multiple entries
const { clipboard } = _createClipboard()

// Check if a given path is in clipboard as cut (for visual half-transparent effect)
const cutPaths = computed(() => {
  if (!clipboard.isCut || !clipboard.entries.length) return null
  return new Set(clipboard.entries.map(e => e.path))
})
function isCutItem(path) {
  return cutPaths.value?.has(path) ?? false
}

function getDestDir(entry) {
    if (!entry) return currentDirPath()
    // A directory destination is the directory itself — for an escaping symlink
    // that is its resolved target, since the link's own path cannot be entered
    // (paste/move into it would 403).
    if (entry.type === 'dir') return enterPathOf(entry)
    const idx = entry.path.lastIndexOf('/')
    return idx > 0 ? entry.path.slice(0, idx) : ''
}

/**
 * Name shown in the paste row: the directory the clipboard will land in.
 *
 * The row is anchored on whatever was right-clicked, but it never acts on that
 * item — a file's own menu pastes into the file's folder. Saying "paste" alone
 * there reads as "paste over this file", which is why a listing with no blank
 * background felt like it had nowhere to paste. Naming the destination removes
 * the guess; it also covers search results, where the target is the hit's own
 * folder rather than the directory being browsed.
 */
const pasteMenuLabel = computed(() => {
    const entry = ctxMenu.entry
    if (!entry) return t('file.context.paste')
    if (entry.type === 'dir') return t('file.context.pasteIntoDir', { name: entry.name })
    const parent = getDestDir(entry).replace(/\/+$/, '')
    const name = parent.split('/').pop()
    return name ? t('file.context.pasteIntoDir', { name }) : t('file.context.paste')
})

/** What the clipboard footer says is in hand: one name, or how many. */
const clipboardSummary = computed(() => {
    const entries = clipboard.entries
    if (entries.length === 1) return entries[0].name
    return t('file.pasteBar.count', { n: entries.length })
})

/** The footer's second line: where its button will drop the clipboard. */
const pasteBarDest = computed(() => {
    const dir = currentDirPath().replace(/\/+$/, '')
    const name = dir.split('/').pop() || t('file.pasteBar.currentDir')
    return clipboard.isCut
        ? t('file.pasteBar.moveTo', { name })
        : t('file.pasteBar.pasteTo', { name })
})

/** Abandon the copy/cut — the footer's close button. */
function cancelClipboard() {
    clipboard.entries = []
    clipboard.isCut = false
}

async function doCopy() {
    clipboard.entries = [ctxMenu.entry]
    clipboard.isCut = false
    closeCtxMenu()
    if (toast) toast.show(t('common.copied'), { icon: 'copy', type: 'success', duration: 1500 })
}

function doCopyPath() {
    const entry = ctxMenu.entry
    if (!entry?.path) return
    closeCtxMenu()
    const absPath = absPathForEntry(entry)
    copyText(absPath, () => {
        if (toast) toast.show(t('file.context.pathCopied'), { icon: 'copy', type: 'success', duration: 1500 })
    }, () => {
        if (toast) toast.show(t('common.operationFailed'), { icon: 'error', type: 'error', duration: 2000 })
    })
}

/**
 * Resolve the absolute filesystem path for a context-menu entry.
 * projectRoot is platform-native (E:\… on Windows), entry.path is always
 * "/"-separated — normalize both, then join without double/leading slashes.
 *
 * When the manager is browsing OUTSIDE the project, entry.path is already an
 * absolute path: it must be returned as-is, since prefixing the project root
 * would produce a nonsense "/project//etc/hosts".
 */
function absPathForEntry(entry) {
    const entryPath = normalizeSlashes(entry?.path || '')
    if (isAbsolutePath(entryPath)) return entryPath
    const root = normalizeSlashes(store.state.projectRoot || '')
    const rel = entryPath.replace(/^\/+/, '')
    return root ? root.replace(/\/+$/, '') + '/' + rel : rel
}

async function doCut() {
    clipboard.entries = [ctxMenu.entry]
    clipboard.isCut = true
    closeCtxMenu()
    if (toast) toast.show(t('file.toast.cutDone'), { icon: 'cut', type: 'success', duration: 1500 })
}

/**
 * Paste the clipboard into a directory.
 *
 * `target` is the entry the action was anchored on — a directory row means that
 * directory, a file row means its folder. Callers with no anchor (the toolbar
 * button, Ctrl+V) pass `null`, which means the directory being browsed.
 */
async function doPaste(target = ctxMenu.entry) {
    if (!clipboard.entries.length) return
    closeCtxMenu()
    const destDir = getDestDir(target)
    const allOk = await transferEntries(clipboard.entries, destDir, clipboard.isCut)
    // Only clear clipboard on successful cut-paste; on failure keep entries so user can retry
    if (clipboard.isCut && allOk) {
        // If the currently viewed file was moved, clear it to avoid
        // refreshCurrentFile hitting 404 and showing "file not found"
        const currentFilePath = store.state.currentFile?.path
        if (currentFilePath && clipboard.entries.some(e => e.path === currentFilePath)) {
            store.closeCurrentFile(currentFilePath)
        }
        clipboard.entries = []
    }
    emit('refresh')
    refreshSearchResults()
    if (allOk) {
        if (toast) toast.show(clipboard.isCut ? t('file.toast.moved') : t('common.copied'), { icon: 'success', type: 'success', duration: 1500 })
    } else {
        if (toast) toast.show(t('common.operationFailed'), { icon: 'error', type: 'error', duration: 2000 })
    }
}

/**
 * Move/copy a list of entries into a destination directory via the file API.
 * Shared by clipboard paste (doPaste) and drag-and-drop move.
 * Returns true if every transfer succeeded.
 */
async function transferEntries(entries, destDir, isMove) {
    const api = isMove ? '/api/file/move' : '/api/file/copy'
    let allOk = true
    for (const srcEntry of entries) {
        try {
            let destPath = (destDir ? destDir + '/' : '') + srcEntry.name
            // Move to the same location is a no-op — skip the API call
            if (isMove && srcEntry.path === destPath) {
                continue
            }
            // Copy to the same directory: the backend treats src==dest as a no-op (200),
            // so skip the original name and start with a numbered name directly.
            let attempt = 0
            if (!isMove && srcEntry.path === destPath) {
                attempt = 1
                destPath = (destDir ? destDir + '/' : '') + numberedName(srcEntry.name, attempt)
            }
            // Guard: don't move a directory into itself or one of its descendants
            if (isMove && (srcEntry.path === destDir || destDir.startsWith(srcEntry.path + '/'))) {
                continue
            }
            let resp
            while (true) {
                resp = await fetch(api, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ path: srcEntry.path, dest: destPath }),
                })
                // Same-name conflict: auto-append a numeric suffix and retry
                // (mirrors backend upload numbering), no naming dialog.
                if (resp.status === 409 && attempt < 9999) {
                    attempt++
                    const candidate = numberedName(srcEntry.name, attempt)
                    destPath = (destDir ? destDir + '/' : '') + candidate
                    continue
                }
                break
            }
            if (!resp.ok) {
                const errBody = await resp.text().catch(() => '')
                appLog.e(TAG, '[transfer] API error:', resp.status, errBody, 'src:', srcEntry.path, 'dest:', destPath)
                allOk = false
            }
        } catch (err) {
            appLog.e(TAG, '[transfer] exception:', err, 'src:', srcEntry.path)
            allOk = false
        }
    }
    return allOk
}

/**
 * New file — VSCode-style: no filename is requested up front. The parent opens
 * an empty "Untitled" editor in the target directory and asks for the name only
 * when the user saves. Nothing is written to disk here.
 */
function doNewFile() {
    const entry = ctxMenu.entry
    closeCtxMenu()
    emit('newFile', getDestDir(entry))
}

/** Create a folder inside `dir` (prompts for the name, then refreshes). */
async function createFolderIn(dir) {
    const name = await dialog.prompt(t('file.prompt.folderName'), { singleLine: true })
    if (!name || !name.trim()) return
    // The results layer cannot show the new entry, so collapse it before the
    // refresh + selection.
    exitSearch()
    try {
        const resp = await fetch('/api/dir/create', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: dir, name: name.trim() }),
        })
        if (resp.ok) {
            emit('refresh')
            // Scroll to the new folder and select it
            scrollToEntryAndSelect(joinPath(dir, name.trim()))
            if (toast) toast.show(t('file.toast.folderCreated'), { icon: 'folder', type: 'success', duration: 1500 })
        } else {
            const err = await resp.json()
            if (toast) toast.show(t('file.toast.createFailedDetail', { error: err.error || '' }), { icon: 'error', type: 'error', duration: 2000 })
        }
    } catch {
        if (toast) toast.show(t('file.toast.createFailed'), { icon: 'error', type: 'error', duration: 2000 })
    }
}

async function doNewFolder() {
    const entry = ctxMenu.entry
    closeCtxMenu()
    await createFolderIn(getDestDir(entry))
}

/**
 * Empty-state actions: create in the directory currently shown.
 *
 * They deliberately do not reuse the context-menu path: that one resolves its
 * destination from `ctxMenu.entry`, and the empty state has no row to anchor on
 * — a stale right-click target must not decide where the new entry lands.
 */
function createFileInCurrentDir() {
    emit('newFile', currentDirPath())
}

function createFolderInCurrentDir() {
    return createFolderIn(currentDirPath())
}

// ── Batch operations (multi-select) ──

/**
 * Whether a path is an archive entry rather than a real file on disk.
 *
 * A virtual entry (a file inside a zip) has no disk path of its own, so every
 * mutating batch action — copy, cut, delete, pack — would fail on it. The
 * single-item context menu hides those actions for the same reason; the batch
 * toolbar has to filter them out too, because "select all" puts virtual rows
 * in the selection.
 *
 * Detected from the PATH (an archive segment above the entry) rather than from
 * the entry object: `browseToDisplay` does not carry the backend's `virtual`
 * flag, and a selection can outlive the listing that produced it.
 */
function isVirtualEntry(path) {
    return isInsideArchive(path)
}

/** The selected paths that are real files/dirs on disk. */
function selectedRealPaths() {
    return [...multiSelect.selected].filter(p => !isVirtualEntry(p))
}

function doBatchCopy() {
    const entries = selectedRealPaths().map(path => {
        const meta = metaForPath(path)
        return { type: meta.type, name: meta.name, path }
    }).filter(Boolean)
    clipboard.entries = entries
    clipboard.isCut = false
    if (toast) toast.show(t('file.multiSelect.allCopied', { n: entries.length }), { icon: 'copy', type: 'success', duration: 1500 })
}

function doBatchCut() {
    const entries = selectedRealPaths().map(path => {
        const meta = metaForPath(path)
        return { type: meta.type, name: meta.name, path }
    }).filter(Boolean)
    clipboard.entries = entries
    clipboard.isCut = true
    if (toast) toast.show(t('file.multiSelect.allCut', { n: entries.length }), { icon: 'cut', type: 'success', duration: 1500 })
}

async function doBatchDelete() {
    // Archive entries cannot be deleted (they are not files on disk), so a
    // selection that mixes them with real files only deletes the real ones.
    const paths = selectedRealPaths()
    if (!paths.length) return
    const confirmed = await dialog.confirm(t('file.multiSelect.confirmDelete', { n: paths.length }), { dangerous: true })
    if (!confirmed) return
    emit('batchDelete', paths)
    exitMultiSelect()
}

const allSelectedAreFiles = computed(() => {
    for (const path of multiSelect.selected) {
        if (metaForPath(path).type === 'dir') return false
    }
    return true
})

function doBatchShare() {
    const native = getNative()
    if (!native || !native.shareFiles) return
    const paths = [...multiSelect.selected]
    if (!paths.length) return
    const mimeTypes = paths.map(path => {
        const ext = path.split('.').pop()?.toLowerCase()
        const imageExts = ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'svg']
        const videoExts = ['mp4', 'webm', 'mkv', 'avi', 'mov']
        const audioExts = ['mp3', 'wav', 'ogg', 'flac', 'aac', 'm4a']
        if (imageExts.includes(ext)) return 'image/*'
        if (videoExts.includes(ext)) return 'video/*'
        if (audioExts.includes(ext)) return 'audio/*'
        if (ext === 'pdf') return 'application/pdf'
        if (ext === 'zip' || ext === 'tar' || ext === 'gz') return 'application/zip'
        return '*/*'
    })
    native.shareFiles(JSON.stringify(paths), JSON.stringify(mimeTypes))?.catch(() => {})
}

const MAX_VISIBLE_ENTRIES = 1000

// Shared comparator: applies the active toolbar sort to a list of entries.
// Search results reuse this so the toolbar sort affects the result page too.
function compareEntries(a, b) {
    // When sorting by type, directories participate normally
    // When sorting by size, directories go to the end
    // When sorting by name/time, directories float to top
    if (props.sortField === 'size') {
        if (a.type === 'dir' && b.type !== 'dir') return 1
        if (a.type !== 'dir' && b.type === 'dir') return -1
    } else if (props.sortField !== 'type') {
        if (a.type === 'dir' && b.type !== 'dir') return -1
        if (a.type !== 'dir' && b.type === 'dir') return 1
    }
    let cmp = 0
    if (props.sortField === 'name') cmp = a.name.localeCompare(b.name)
    else if (props.sortField === 'time') cmp = new Date(a.modified) - new Date(b.modified)
    else if (props.sortField === 'size') {
        const sizeA = a.size ?? 0
        const sizeB = b.size ?? 0
        cmp = sizeA - sizeB
        if (cmp === 0) cmp = a.name.localeCompare(b.name)
    }
    else if (props.sortField === 'type') {
        const extA = a.name.includes('.') ? a.name.split('.').pop().toLowerCase() : ''
        const extB = b.name.includes('.') ? b.name.split('.').pop().toLowerCase() : ''
        cmp = extA < extB ? -1 : extA > extB ? 1 : 0
        if (cmp === 0) cmp = a.name < b.name ? -1 : a.name > b.name ? 1 : 0
    }
    return props.sortDir === 'asc' ? cmp : -cmp
}

const filteredEntries = computed(() => {
    let entries = [...props.entries]
    if (!props.showHidden) entries = entries.filter(e => !e.name.startsWith('.'))
    if (props.sortField) entries = entries.sort(compareEntries)
    return entries
})

const hasMoreEntries = computed(() => filteredEntries.value.length > MAX_VISIBLE_ENTRIES)
const visibleEntries = computed(() => filteredEntries.value.slice(0, MAX_VISIBLE_ENTRIES))

/**
 * True when the grid is drawing its empty state rather than tiles.
 *
 * The grid is a `display: grid` of 90dp tracks; a lone empty-state child would
 * land in the first track, 90dp wide and pinned to the top. When empty the
 * container switches to a centred flex box instead (see `.file-grid.is-empty`),
 * which is also what lets the shared `fill` empty state take the pane height.
 */
const gridIsEmpty = computed(() =>
    searchHasQuery.value
        ? search.state.results.length === 0 && !search.state.searching
        : filteredEntries.value.length === 0 && !props.dirLoading,
)

/** Paths participating in range selection for the active view. */
function rangePaths() {
    return viewMode.value === 'tree'
        ? treeLeafPaths.value
        : displayEntries.value.map(en => pathOf(en))
}

/** Add every entry between two paths (inclusive) to the multi-selection. */
function selectRange(fromPath, toPath) {
    const paths = rangePaths()
    const from = paths.indexOf(fromPath)
    const to = paths.indexOf(toPath)
    if (from === -1 || to === -1) return
    const lo = Math.min(from, to)
    const hi = Math.max(from, to)
    for (let i = lo; i <= hi; i++) {
        multiSelect.selected.add(paths[i])
    }
}

/**
 * Record the range anchor and snapshot the selection it extends from. Repeated
 * Shift+clicks then rebuild the range on top of this snapshot instead of
 * accumulating stale ranges, while selections made before the anchor survive.
 */
function setRangeAnchor(path) {
    rangeAnchorPath.value = path
    rangeBaseSelection = new Set(multiSelect.selected)
}

/** Shift+click: select the contiguous range from the anchor to `path`. */
function extendRangeTo(path) {
    // No anchor, or the anchor no longer resolves in the current listing (e.g.
    // the directory changed or the query replaced the entries) — re-anchor here
    // instead of silently selecting nothing.
    if (!rangeAnchorPath.value || !isRangeAnchorValid()) {
        multiSelect.selected.add(path)
        setRangeAnchor(path)
        selectedPath.value = path
        return
    }
    multiSelect.selected.clear()
    for (const p of rangeBaseSelection) multiSelect.selected.add(p)
    selectRange(rangeAnchorPath.value, path)
    selectedPath.value = path
}

/** True while the recorded anchor still exists in the active view's paths. */
function isRangeAnchorValid() {
    return rangePaths().includes(rangeAnchorPath.value)
}

function handleItemClick(e) {
    if (props.dirLoading) return
    const item = e.target.closest('.file-item, .grid-item')
    if (!item) return
    const action = item.dataset.action
    const path = item.dataset.path

    // PC Shift+click extends the selection over the contiguous range from the
    // anchor. It never opens the entry and does not move the anchor, so
    // repeated Shift+clicks re-extend from the same starting point.
    if (!isTouchPrimary.value && e.shiftKey) {
        if (!multiSelect.active) enterMultiSelectKeepSelection()
        extendRangeTo(path)
        return
    }

    // PC Ctrl/Cmd+click toggles multi-select without entering the explicit mode first.
    // Keep any previously selected paths: Ctrl+click accumulates a multi-selection.
    if (!isTouchPrimary.value && (e.ctrlKey || e.metaKey)) {
        if (!multiSelect.active) {
            // Seed the batch with the previously highlighted file so the
            // prior single selection is included in the multi-selection.
            enterMultiSelectKeepSelection()
            if (selectedPath.value && selectedPath.value !== path) {
                multiSelect.selected.add(selectedPath.value)
            }
        }
        selectedPath.value = path
        toggleSelect(path)
        setRangeAnchor(path)
        return
    }

    // Multi-select mode: toggle selection on click (also track last item for Space key)
    if (multiSelect.active) {
        selectedPath.value = path
        toggleSelect(path)
        setRangeAnchor(path)
        return
    }

    // Touch + preview mode: a tap selects the entry (and previews a file);
    // tapping the already-selected entry enters it (open viewer / navigate).
    // Deliberately NOT a timed double-tap: touch browsers don't reliably
    // synthesize `dblclick`, and a timing window silently fails slow tappers.
    // "Tap the selected item again" has no timing constraint and matches the
    // iOS Files / Google Drive convention.
    if (isTouchPrimary.value && previewActive.value) {
        const alreadySelected = selectedPath.value === path
        selectedPath.value = path
        setRangeAnchor(path)
        if (alreadySelected) {
            codeLinkPreview.close()
            dirPreviewPath.value = ''
            openItem(action, path)
            return
        }
        // First tap: both files and directories preview in the docked pane —
        // a file shows its contents, a directory shows its listing. Entering
        // (viewer / navigation) needs the second tap on the selected entry.
        if (shouldPreviewOnClick(action, path)) {
            if (action === 'dir') {
                showDirPreview(path)
            } else {
                showFilePreview(path, item)
            }
        }
        return
    }

    selectedPath.value = path
    setRangeAnchor(path)

    // Single click/tap: preview in the docked pane when preview mode is on.
    // Desktop keeps the native double-click to enter.
    if (shouldPreviewOnClick(action, path)) {
        if (action === 'dir') {
            showDirPreview(path)
        } else {
            showFilePreview(path, item)
        }
        return
    }
    if (!isTouchPrimary.value) return

    // Touch without preview mode: the original one-tap-to-enter behavior.
    openItem(action, path)
}

function handleItemDblClick(e) {
    if (props.dirLoading) return
    // Touch enters through the select-then-tap path in handleItemClick. Some
    // touch browsers still emit a native dblclick, which would enter twice —
    // ignore it here so exactly one open happens per gesture.
    if (isTouchPrimary.value) return
    const item = e.target.closest('.file-item, .grid-item')
    if (!item) return
    if (multiSelect.active) return
    const action = item.dataset.action
    const path = item.dataset.path
    // Double-click always opens the full viewer; drop any quick-preview the
    // preceding single click may have opened — a file preview OR a directory
    // listing, since a directory double-click navigates into it.
    codeLinkPreview.close()
    dirPreviewPath.value = ''
    selectedPath.value = path
    openItem(action, path)
}

function openItem(action, path) {
    if (searchHasQuery.value && action === 'dir') {
        // Opening a directory result clears the query and navigates into it.
        exitSearch()
        emit('navigateDir', enterTargetFor(path))
        return
    }
    if (action === 'dir') {
        emit('navigateDir', enterTargetFor(path))
    } else {
        // Files (and search-result files) preview in the viewer — the query
        // stays so the user can keep picking results.
        emit('selectFile', path)
    }
}

/**
 * Resolve the path to enter for a directory row identified by `path`. Returns
 * the row's escaping-symlink target when it has one (see enterPathOf), and
 * `path` itself otherwise — including for search results, which carry no
 * target and are entered through their own path.
 */
function enterTargetFor(path) {
    const entry = entryByPath(path)
    return entry ? enterPathOf(entry) : path
}

function formatDate(modified) {
    if (!modified) return ''
    const d = new Date(modified)
    const isToday = d.toDateString() === new Date().toDateString()
    const loc = locale.value === 'zh' ? 'zh-CN' : 'en-US'
    return isToday
        ? d.toLocaleTimeString(loc, { hour: '2-digit', minute: '2-digit' })
        : d.toLocaleDateString(loc, { month: '2-digit', day: '2-digit' })
}

/** Secondary text shown next to an entry — mirrors the directory listing for
 * both browse and search entries so results look identical to regular rows. */
function metaText(entry) {
    // An archive is a file on disk (it carries a real size) — show it like any
    // other file; only a plain directory shows the date alone.
    if (entry.type === 'dir' && !entry.archive) return formatDate(entry.modified)
    if (entry.size != null) return `${formatFileSize(entry.size)} · ${formatDate(entry.modified)}`
    return formatDate(entry.modified)
}

/** Same right-hand text as a list row, for a tree leaf node. Search results
 *  carry their metadata on `file`; lazily loaded nodes keep it on the node. */
function treeMetaText(node) {
    const size = node.file?.size ?? node.size
    const date = formatDate(node.modified || node.file?.modified)
    if (size == null) return date
    return date ? `${formatFileSize(size)} · ${date}` : formatFileSize(size)
}

// Clamp menu position to stay within viewport on all sides. Shared with the
// session list and workflow list (utils/contextMenuClamp.ts).
function clampCtxMenu() {
    const pos = clampMenuToViewport(ctxMenu, visibleContextMenu())
    ctxMenu.x = pos.x
    ctxMenu.y = pos.y
}

function doOpenAsProject() {
    const entry = ctxMenu.entry
    if (!entry || entry.type !== 'dir') return
    closeCtxMenu()
    const absPath = absPathForEntry(entry)
    fetch('/api/project', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: absPath }),
    }).then(resp => {
        if (resp.ok) {
            window.location.reload()
        } else {
            resp.text().then(text => {
                let msg = text
                try { msg = JSON.parse(text).error || msg } catch {}
                if (toast) toast.show(t('file.toast.switchProjectFailed', { error: msg }), { icon: 'error', type: 'error', duration: 2000 })
            })
        }
    }).catch(() => {
        if (toast) toast.show(t('file.toast.switchProjectFailedShort'), { icon: 'error', type: 'error', duration: 2000 })
    })
}

function doOpenTerminal() {
    // Open in the entry's directory — for an escaping symlink that is its
    // resolved target, since the terminal resolver rejects the link's own path.
    const targetCwd = ctxMenu.entry && ctxMenu.entry.type === 'dir'
        ? enterPathOf(ctxMenu.entry)
        : props.currentDir
    closeCtxMenu()
    emit('openTerminal', targetCwd || '')
}

async function doRename() {
    const entry = ctxMenu.entry
    const newName = await dialog.prompt(t('file.prompt.newName'), { value: entry.name, singleLine: true })
    if (!newName || newName === entry.name) { closeCtxMenu(); return }
    emit('rename', { path: entry.path, name: newName })
    closeCtxMenu()
}

function doDownload() {
    const path = ctxMenu.entry.path
    const name = ctxMenu.entry.name
    closeCtxMenu()
    downloadFileByPath(path, name)
}

function doShareLink() {
    // The menu was opened before the switch flipped (config reloads under an
    // open context menu), so the entry can still be pressed.
    if (!shareAllowed.value) { closeCtxMenu(); notifyFeatureDisabled(); return }
    const entry = ctxMenu.entry
    closeCtxMenu()
    if (!entry?.path) return
    // The dialog talks to /api/share with this exact path, so it must be the
    // same form the rest of the file API uses: project-relative entries stay
    // relative (resolved server-side against the project cookie), and entries
    // browsed outside the project are already absolute.
    shareTarget.value = {
        name: entry.name || entry.path.split('/').pop() || '',
        path: entry.path,
        // Folders are shareable too: the public link opens a read-only listing.
        isDir: entry.type === 'dir',
    }
    shareDialogOpen.value = true
}

/**
 * Send the right-clicked entry by mail.
 *
 * A folder is packed into one zip by the server, so both kinds take the same
 * path: stage the path, then open the composer with it attached. Nothing is
 * sent yet — the user still picks the recipient.
 */
async function doSendByMail() {
    if (!mailEnabled.value) { closeCtxMenu(); notifyFeatureDisabled(); return }
    const entry = ctxMenu.entry
    if (!entry) return
    const path = enterPathOf(entry)
    const name = entry.name || path.split('/').pop() || ''
    closeCtxMenu()
    const res = await sendPathsByMail([path], entry.type === 'dir' ? name + '.zip' : name)
    if (res.outcome === 'no-mailbox') {
        if (toast) toast.show(t('file.toast.mailNotConfigured'), { icon: 'warning', type: 'error', duration: 3000 })
    } else if (res.outcome === 'failed') {
        if (toast) toast.show(res.error || t('file.toast.mailSendFailed'), { icon: 'error', type: 'error', duration: 3000 })
    }
}

function doShareExternal() {
    const path = ctxMenu.entry?.path
    closeCtxMenu()
    const native = getNative()
    if (!native || !native.shareFile) return
    if (!path) return
    const ext = path.split('.').pop()?.toLowerCase()
    let mimeType = '*/*'
    const imageExts = ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'svg']
    const videoExts = ['mp4', 'webm', 'mkv', 'avi', 'mov']
    const audioExts = ['mp3', 'wav', 'ogg', 'flac', 'aac', 'm4a']
    if (imageExts.includes(ext)) mimeType = 'image/*'
    else if (videoExts.includes(ext)) mimeType = 'video/*'
    else if (audioExts.includes(ext)) mimeType = 'audio/*'
    else if (ext === 'pdf') mimeType = 'application/pdf'
    else if (ext === 'zip' || ext === 'tar' || ext === 'gz') mimeType = 'application/zip'
    native.shareFile(path, mimeType)?.catch(() => {})
}

// ── Archive download (zip) ──
async function doArchive(paths, zipName) {
    if (!paths.length) return
    if (toast) toast.show(t('file.toast.archiving', { n: paths.length }), { icon: 'archive', type: 'info', duration: 0 })
    try {
        // The archive is built and streamed on the fly, so the server sends no
        // Content-Length — the progress bar runs indeterminately while it
        // arrives, then the blob is handed to the platform's save path.
        const result = await postForBlobWithProgress('/api/file/archive', { paths }, zipName || 'archive.zip')
        if (result.cancelled) return
        if (!result.blob) {
            if (toast) {
                if (result.errorDetail) {
                    toast.show(t('file.toast.archiveFailedDetail', { error: result.errorDetail }), { icon: 'error', type: 'error', duration: 3000 })
                } else {
                    toast.show(t('file.toast.archiveFailed'), { icon: 'error', type: 'error', duration: 2000 })
                }
            }
            return
        }
        const blob = result.blob
        const native = getNative()
        if (isNativeApp.value && native && native.downloadBlob) {
            // Android native: convert blob to base64 and pass to native bridge
            const reader = new FileReader()
            reader.onload = () => {
                // reader.result is "data:application/zip;base64,XXXX..."
                const base64 = reader.result.split(',')[1]
                native.downloadBlob(base64, zipName || 'archive.zip')?.catch(() => {})
            }
            reader.onerror = () => {
                if (toast) toast.show(t('file.toast.archiveFailed'), { icon: 'error', type: 'error', duration: 2000 })
            }
            reader.readAsDataURL(blob)
        } else {
            // Web: standard blob download via <a> tag
            const url = URL.createObjectURL(blob)
            const a = document.createElement('a')
            a.href = url
            a.download = zipName || 'archive.zip'
            document.body.appendChild(a)
            a.click()
            document.body.removeChild(a)
            URL.revokeObjectURL(url)
        }
        if (toast) toast.show(t('file.toast.archiveDone'), { icon: 'success', type: 'success', duration: 1500 })
    } catch {
        if (toast) toast.show(t('file.toast.archiveFailed'), { icon: 'error', type: 'error', duration: 2000 })
    }
}

async function doExtractArchive() {
    const entry = ctxMenu.entry
    if (!entry || !entry.archive) return
    closeCtxMenu()
    try {
        const data = await apiPost('/api/file/archive/extract', { path: entry.path }, { timeoutMs: 120_000 })
        if (toast) {
            toast.show(t('file.archivePreview.extractDone', { name: data?.name || data?.dest || '' }), {
                icon: 'folder',
                type: 'success',
                duration: 4000,
                onClick: data?.dest
                    ? () => { window.dispatchEvent(new CustomEvent('open-directory-from-context', { detail: { path: data.dest } })) }
                    : undefined,
            })
        }
    } catch (err) {
        appLog.w(TAG, 'extract archive failed', { path: entry.path, error: err })
        const msgKey = err?.msgKey
        let key = 'file.archivePreview.extractFailed'
        if (msgKey === 'ArchiveExtractLimit') key = 'file.archivePreview.extractLimit'
        else if (msgKey === 'ArchiveUnsafeEntry') key = 'file.archivePreview.extractUnsafe'
        else if (msgKey === 'ArchiveEncrypted') key = 'file.archivePreview.encrypted'
        else if (msgKey === 'ArchiveUnsupported') key = 'file.archivePreview.unsupported'
        if (toast) toast.show(t(key), { icon: 'error', type: 'error', duration: 3000 })
    }
}

function doArchiveDir() {
    if (!ctxMenu.entry || ctxMenu.entry.type !== 'dir') return
    const entry = ctxMenu.entry
    closeCtxMenu()
    const zipName = entry.name + '.zip'
    doArchive([enterPathOf(entry)], zipName)
}

function doDownloadTree() {
    if (!ctxMenu.entry || ctxMenu.entry.type !== 'dir') return
    const path = enterPathOf(ctxMenu.entry)
    closeCtxMenu()
    downloadDirAsTree(path)
}

function doBatchArchive() {
    // Packing walks the filesystem, so archive entries (which have no disk
    // path) are left out of the batch.
    const paths = selectedRealPaths()
    if (!paths.length) return
    const zipName = paths.length === 1
        ? paths[0].split('/').pop() + '.zip'
        : 'archive.zip'
    doArchive(paths, zipName)
    exitMultiSelect()
}

function doAttachToChat() {
    // A multi-selection is the operand of every other context-menu action
    // (delete delegates to the batch flow), so attaching must cover the whole
    // selection — taking only the row under the cursor silently dropped every
    // other file the user had picked.
    const selected = multiSelect.active ? [...multiSelect.selected] : []
    const entries = selected.length
        ? selected.map(p => ({ path: p, isDir: metaForPath(p).type === 'dir' }))
        : [{ path: ctxMenu.entry.path, isDir: ctxMenu.entry.type === 'dir' }]
    closeCtxMenu()
    // Add-only: there is no per-file "attached" indicator any more (the target
    // session can be any session, so no single icon could represent it), hence
    // no toggle-to-remove branch here. Removal lives in the chat input's own
    // attachment strip, where the user can see which session holds it.
    //
    // The destination is always the user's choice (the picker), so nothing is
    // attached locally — confirmTarget attaches for the session they pick.
    requestAttachmentTarget(entries)

    // Fly-to-chat particle animation
    const dockChatBtn = document.querySelector('.dock-center')?.querySelector('.dock-btn')
    const animTo = dockChatBtn?.getBoundingClientRect() ?? null
    if (animTo && ctxMenu.x && ctxMenu.y) {
        window.dispatchEvent(new CustomEvent('attach-to-chat', {
            detail: {
                from: { x: ctxMenu.x, y: ctxMenu.y },
                to: { x: animTo.left + animTo.width / 2, y: animTo.top + animTo.height / 2 },
            }
        }))
    }
}

// ── Add to knowledge base ──
// The file manager is the natural place to put a document into a library: the
// file is already there. The destination is a collection, so the picker is the
// knowledge base's own, not the chat's target picker.
const kbPickerOpen = ref(false)
const kbPickerInitialName = ref('')
const kbTargets = ref([])

function doAddToKB() {
    const selected = multiSelect.active ? [...multiSelect.selected] : []
    const entries = selected.length
        ? selected.map(p => ({ path: p, isDir: metaForPath(p).type === 'dir' }))
        : [{ path: ctxMenu.entry.path, isDir: ctxMenu.entry.type === 'dir' }]
    closeCtxMenu()
    kbTargets.value = entries
    kbPickerInitialName.value = entries.length === 1 ? baseName(entries[0].path).replace(/\.[^.]+$/, '') : ''
    kbPickerOpen.value = true
}

async function onKBPicked(collection) {
    kbPickerOpen.value = false
    const entries = kbTargets.value
    kbTargets.value = []
    if (!entries.length) return

    const dirs = entries.filter(e => e.isDir)
    const files = entries.filter(e => !e.isDir)
    const totals = { added: 0, duplicates: 0, skipped: 0, failed: 0 }
    const failed = []
    const skipReasons = {}
    const kbT = (key, named) => t(key, named ?? {})
    const mergeInto = (target, src) => {
        for (const [code, count] of Object.entries(src || {})) {
            target[code] = (target[code] || 0) + count
        }
    }
    const mergeSkipReasons = (src) => mergeInto(skipReasons, src)

    if (dirs.length) {
        // Folders are previewed first, exactly like in the knowledge base
        // panel: a big import should not start without its numbers.
        const preview = { added: 0, duplicates: 0, skipped: 0, failed: 0, truncated: false, skip_reasons: {} }
        for (const dir of dirs) {
            try {
                const p = await kbPreviewDirectory(collection.id, dir.path)
                preview.added += p.added
                preview.duplicates += p.duplicates
                preview.skipped += p.skipped
                preview.failed += p.failed
                preview.truncated = preview.truncated || p.truncated
                mergeInto(preview.skip_reasons, p.skip_reasons)
            } catch {
                // The import below will surface the error with a real message.
                preview.failed++
            }
        }
        const hint = skipReasonHint(preview.skip_reasons, kbT)
        const message = [t('kb.importPreviewMessage', preview), hint].filter(Boolean).join('\n\n')
        const ok = await dialog.confirm(message, {
            title: t('kb.importPreviewTitle'),
            confirmText: t('kb.importContinue'),
        })
        if (!ok) return
    }

    for (const file of files) {
        try {
            await kbAddByPath(collection.id, file.path)
            totals.added++
        } catch (e) {
            totals.failed++
            // Keep the server's reason: "1 failed" hides that a legacy .doc
            // only needs saving as .docx.
            failed.push(`${baseName(file.path)}: ${e instanceof Error ? e.message : String(e)}`)
        }
    }
    for (const dir of dirs) {
        try {
            const res = await kbImportDirectory(collection.id, dir.path)
            totals.added += res.added
            totals.duplicates += res.duplicates
            totals.skipped += res.skipped
            totals.failed += res.failed
            mergeSkipReasons(res.skip_reasons)
        } catch (e) {
            totals.failed++
            failed.push(`${baseName(dir.path)}: ${e instanceof Error ? e.message : String(e)}`)
        }
    }

    if (totals.added > 0) startKBIndexWatch()
    if (toast) {
        const failureText = failed.length === 0
            ? ''
            : failed.length === 1
                ? failed[0]
                : t('kb.addPartial', { first: failed[0], count: failed.length - 1 })
        // Only failures: the server's reason is the whole story ("1 failed"
        // would hide that a legacy .doc just needs saving as .docx).
        if (failureText && totals.added === 0 && totals.skipped === 0 && totals.duplicates === 0) {
            toast.show(failureText, { icon: 'warning', type: 'error', duration: 4000 })
            return
        }
        if (totals.added === 0 && totals.failed === 0) {
            const hint = skipReasonHint(skipReasons, kbT)
            toast.show(hint || t('kb.dirImportEmpty'), { icon: 'warning', type: 'error', duration: 3000 })
            return
        }
        // One toast: show() replaces the visible message, so a second call
        // would silently drop the summary. A single successful file needs no
        // counts; a folder or a mixed batch does.
        const parts = []
        if (dirs.length > 0 || totals.added > 0) {
            parts.push(
                totals.failed > 0 || totals.skipped > 0 || totals.duplicates > 0
                    ? t('kb.dirImportSummary', totals)
                    : t('kb.added'),
            )
        }
        if (failureText) parts.push(failureText)
        if (totals.skipped > 0) {
            const hint = skipReasonHint(skipReasons, kbT)
            if (hint) parts.push(hint)
        }
        toast.show(parts.join('\n\n'), {
            icon: totals.failed > 0 || totals.skipped > 0 ? 'warning' : 'success',
            type: totals.failed > 0 ? 'error' : 'success',
            duration: 3200,
        })
    }
}

function doDelete() {
    // When a multi-selection exists (e.g. accumulated via PC Ctrl+click), the
    // context-menu delete should remove all selected files, not just the item
    // under the cursor. Delegate to doBatchDelete so the confirmation dialog
    // matches the explicit multi-select delete flow.
    if (multiSelect.active && multiSelect.selected.size > 0) {
        closeCtxMenu()
        doBatchDelete()
        return
    }
    const path = ctxMenu.entry.path
    closeCtxMenu()
    emit('delete', path)
}

// ── PC keyboard shortcuts (Ctrl+C/X/V, Delete) ──
async function handleKeydown(e) {
    // Only active when browse tab is focused
    if (activeTab.value !== 'browse') return
    // Focus-aware: in wide-screen mode also require the left pane to be focused
    if (props.keyboardActive === false) return
    // Skip in the Android WebView shell only. Naming the host directly (rather
    // than testing "is this native?") is what keeps the Electron shell's
    // physical keyboard working — see usePlatformDetect's HOST axis.
    if (isAndroidApp.value) return
    // Skip if a dialog/prompt is open (don't interfere with input fields)
    if (e.target.tagName === 'INPUT' || e.target.tagName === 'TEXTAREA') return

    const isCtrl = e.ctrlKey || e.metaKey

    // Ctrl+C — copy
    if (isCtrl && e.key === 'c') {
        // Allow native text copy when user has text selected in the file viewer
        const selection = window.getSelection()
        if (selection && selection.toString().length > 0) return
        if (multiSelect.active && multiSelect.selected.size > 0) {
            e.preventDefault()
            doBatchCopy()
        } else if (selectedPath.value) {
            e.preventDefault()
            const meta = metaForPath(selectedPath.value)
            clipboard.entries = [{ type: meta.type, name: meta.name, path: selectedPath.value }]
            clipboard.isCut = false
            if (toast) toast.show(t('common.copied'), { icon: 'copy', type: 'success', duration: 1500 })
        }
        return
    }

    // Ctrl+X — cut
    if (isCtrl && e.key === 'x') {
        const selection = window.getSelection()
        if (selection && selection.toString().length > 0) return
        if (multiSelect.active && multiSelect.selected.size > 0) {
            e.preventDefault()
            doBatchCut()
        } else if (selectedPath.value) {
            e.preventDefault()
            const meta = metaForPath(selectedPath.value)
            clipboard.entries = [{ type: meta.type, name: meta.name, path: selectedPath.value }]
            clipboard.isCut = true
            if (toast) toast.show(t('file.toast.cutDone'), { icon: 'cut', type: 'success', duration: 1500 })
        }
        return
    }

    // Ctrl+V — paste into the directory being browsed
    if (isCtrl && e.key === 'v') {
        if (clipboard.entries.length) {
            e.preventDefault()
            doPaste(null)
        }
        return
    }

    // Delete — delete (Shift+Delete handled separately as force delete)
    if (e.key === 'Delete' && !e.shiftKey) {
        if (multiSelect.active && multiSelect.selected.size > 0) {
            e.preventDefault()
            doBatchDelete()
        } else if (selectedPath.value) {
            e.preventDefault()
            emit('delete', selectedPath.value)
        } else if (props.currentFile?.path) {
            e.preventDefault()
            emit('delete', props.currentFile.path)
        }
        return
    }

    // Ctrl+A — select all
    if (isCtrl && e.key === 'a') {
        if (!multiSelect.active) {
            e.preventDefault()
            enterMultiSelect()
        }
        toggleSelectAll()
        return
    }

    // ── Additional file-manager shortcuts ──

    // Enter — open the currently selected entry (dir → navigate in, file → preview)
    if (e.key === 'Enter') {
        // Don't hijack Enter when an interactive element (button/link) is focused
        if (selectedPath.value && !e.target.closest?.('button, a, select')) {
            const entry = entryByPath(selectedPath.value)
            if (entry) {
                e.preventDefault()
                if (entry.type === 'dir') {
                    openItem('dir', selectedPath.value)
                } else {
                    emit('selectFile', selectedPath.value)
                }
            }
        }
        return
    }

    // Alt+↑ — parent directory
    if (e.altKey && e.key === 'ArrowUp') {
        e.preventDefault()
        emit('navigateBack')
        return
    }

    // F2 — rename the selected entry (falls back to the currently open file)
    if (e.key === 'F2') {
        const path = selectedPath.value || props.currentFile?.path
        if (path) {
            e.preventDefault()
            const oldName = path.split('/').pop() || path
            const newName = await dialog.prompt(t('file.prompt.newName'), { value: oldName, singleLine: true })
            if (!newName || newName === oldName) return
            emit('rename', { path, name: newName })
        }
        return
    }

    // Ctrl+R / F5 — refresh
    if ((isCtrl && e.key === 'r') || e.key === 'F5') {
        e.preventDefault()
        triggerRefresh()
        return
    }

    // Ctrl+Shift+H — toggle hidden files
    if (isCtrl && e.shiftKey && e.key.toLowerCase() === 'h') {
        e.preventDefault()
        emit('toggleHidden')
        return
    }

    // Ctrl+Shift+M — toggle multi-select mode
    if (isCtrl && e.shiftKey && e.key.toLowerCase() === 'm') {
        e.preventDefault()
        if (multiSelect.active) exitMultiSelect()
        else enterMultiSelect()
        return
    }

    // Space — toggle the selected item while in multi-select mode
    if (e.key === ' ' && multiSelect.active && selectedPath.value) {
        e.preventDefault()
        toggleSelect(selectedPath.value)
        // Keep the range snapshot in step so a later Shift+click keeps this pick.
        refreshRangeSnapshot()
        return
    }

    // Escape — clear the search results first (multi-select survives), then
    // exit multi-select mode
    if (e.key === 'Escape') {
        if (searchHasQuery.value) {
            e.preventDefault()
            exitSearch()
            return
        }
        if (multiSelect.active) {
            e.preventDefault()
            exitMultiSelect()
            return
        }
    }

    // ↑/↓/Home/End — move the highlighted selection (Windows Explorer / Finder style)
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Home' || e.key === 'End') {
        e.preventDefault()
        const delta = e.key === 'ArrowDown' ? 1 : e.key === 'ArrowUp' ? -1 : 0
        moveSelection(delta, e.key === 'Home', e.key === 'End')
        // Shift+Arrow extends multi-select to the moved item
        if (e.shiftKey && multiSelect.active && selectedPath.value) {
            if (!multiSelect.selected.has(selectedPath.value)) toggleSelect(selectedPath.value)
        }
        return
    }

    // Backspace — parent directory (only makes sense in directory browsing)
    if (e.key === 'Backspace' && !searchHasQuery.value) {
        e.preventDefault()
        emit('navigateBack')
        return
    }

    // Ctrl+N — new file; Ctrl+Shift+N — new folder (only in directory browsing)
    if (isCtrl && e.key === 'n' && !searchHasQuery.value) {
        e.preventDefault()
        if (e.shiftKey) doNewFolder()
        else doNewFile()
        return
    }

    // Ctrl+1 — list view; Ctrl+2 — grid view
    if (isCtrl && e.key === '1') {
        e.preventDefault()
        viewMode.value = 'list'
        return
    }
    if (isCtrl && e.key === '2') {
        e.preventDefault()
        viewMode.value = 'grid'
        return
    }

    // Shift+Delete — force delete without confirmation (permanent)
    if (e.shiftKey && e.key === 'Delete') {
        e.preventDefault()
        if (multiSelect.active && multiSelect.selected.size > 0) {
            emit('batchDelete', [...multiSelect.selected])
            exitMultiSelect()
        } else if (selectedPath.value) {
            emit('delete', selectedPath.value)
        } else if (props.currentFile?.path) {
            emit('delete', props.currentFile.path)
        }
        return
    }
}

/** Move the highlighted selection by delta (or to the start/end), scrolling it into view. */
function moveSelection(delta, toStart = false, toEnd = false) {
    const entries = displayEntries.value
    if (entries.length === 0) return
    let idx
    if (toStart) idx = 0
    else if (toEnd) idx = entries.length - 1
    else {
        const cur = entries.findIndex(x => pathOf(x) === selectedPath.value)
        idx = cur === -1 ? (delta > 0 ? 0 : entries.length - 1) : Math.min(entries.length - 1, Math.max(0, cur + delta))
    }
    const path = pathOf(entries[idx])
    selectedPath.value = path
    scrollSelectedIntoView(path)
    syncPreviewToSelection()
}

/**
 * Keep the docked pane in step with the keyboard-highlighted entry. Reuses the
 * click paths so a keypress opens/retargets the pane exactly as a click would —
 * a file shows its contents, a directory its listing.
 *
 * Skipped while multi-select is active, matching clicks: there the highlight is
 * a batch cursor, not a preview target.
 */
function syncPreviewToSelection() {
    if (!filePreviewMode.value || multiSelect.active) return
    const path = selectedPath.value
    const entry = entryByPath(path)
    if (!entry) return
    const action = entry.type === 'dir' ? 'dir' : 'file'
    if (!shouldPreviewOnClick(action, path)) return
    if (action === 'dir') {
        // Already listing this directory in an open pane — re-running the fetch
        // would only discard the pane's own scroll position. Compare against the
        // ENTER path: an escaping symlink lists its resolved target, not the
        // link's own path.
        if (previewPaneOpen.value && dirPreviewPath.value === enterPathOf(entry)) return
        showDirPreview(path)
        return
    }
    // Same file, pane still open: keep its scroll position and expanded context
    // (an arrow press clamped at either end lands here). A collapsed pane has to
    // fall through, or it could never be re-opened from the keyboard.
    if (previewPaneOpen.value && codeLinkPreview.target?.value?.filePath === path) return
    showFilePreview(path, itemElForPath(path))
}

/** The mounted row/grid element for a path, if it is currently rendered. */
function itemElForPath(path) {
    const container = viewMode.value === 'grid' ? fileGridRef.value : fileListRef.value
    if (!container) return null
    for (const it of container.querySelectorAll('[data-path]')) {
        if (it.getAttribute('data-path') === path) return it
    }
    return null
}

/** Scroll the given entry into view within the active list/grid container. */
function scrollSelectedIntoView(path) {
    nextTick(() => {
        const it = itemElForPath(path)
        // jsdom (tests) may not implement scrollIntoView — guard it
        if (it && typeof it.scrollIntoView === 'function') {
            it.scrollIntoView({ block: 'nearest' })
        }
    })
}

</script>

<style scoped>
/* ── File manager content ── */
.file-manager-content {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  position: relative;
}

/* Top/bottom split hosting the file list and the docked preview pane. It must
   grow with the panel and be the flex child that carries the remaining height,
   so the list's own flex:1 still resolves against a bounded parent.

   `display: flex` is set here UNCONDITIONALLY, not left to SplitView's active
   state: when the split is disabled (preview closed) SplitView's pane wrappers
   become `display: contents`, so the slot content's layout parent is this root.
   Without flex here the list's `flex: 1; min-height: 0` is inert and its height
   grows to the content height, overflowing the panel. */
.fm-split {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

/* Preview columns: override the base column direction with higher specificity
   than SplitView's scoped `.split-view--horizontal.split-view--active` rule
   (same specificity there, so load order alone would be fragile). The panes
   themselves are sized by SplitView via its inline width style. */
.fm-split.fm-split--columns {
  flex-direction: row;
}

/* The docked preview pane fills its half of the split. No top border: the
   SplitView divider directly above already draws the 1px separator, and both
   are shown/hidden by the same `previewPaneEnabled` — a border here stacked a
   second line right under the divider's. */
.fm-preview-pane {
  width: 100%;
  height: 100%;
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

/* First pane holds the listing AND its resident search dock.
   SplitView stretches its panes (`align-items: stretch`), which only makes the
   pane a full-height flex BOX — the slot content inside is still auto-height.
   Stacked, the pane is full-width so `.file-list-area`'s `flex: 1` gets the
   leftover height; side by side the pane is a column, and without this rule
   the listing would size to its own content and push the search dock below
   the visible area (the pane clips with `overflow: hidden`). Making the pane a
   definite-height column is what lets the listing scroll and keeps the dock
   pinned under it — the same arrangement as when the pane is stacked.
   The right pane gets the same treatment: it hosts the preview (file or
   directory grid), which relies on `flex: 1; min-height: 0` to scroll inside
   a definite-height column instead of growing past the viewport. */
.fm-split.fm-split--columns > :deep(.split-view__left),
.fm-split.fm-split--columns > :deep(.split-view__right) {
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
}

/* ── File manager specific ── */

.fm-header-row {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    flex: 1;
    min-width: 0;
}

.fm-project-path {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    font-size: var(--font-size-sm);
    color: var(--text-muted, #999);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex: 1;
    min-width: 0;
}

.fm-copy-icon {
    flex-shrink: 0;
    cursor: pointer;
    color: var(--text-muted, #999);
    transition: color var(--duration-base);
}
@media (hover: hover) {
    .fm-copy-icon:hover {
        color: var(--accent-color, #4a90d9);
    }
}

.dir-nav {
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0;
    min-height: calc(28 * var(--dp));
    border-bottom: 1px solid var(--border-color, #e5e5e5);
    flex-shrink: 0;
}

.dir-toolbar {
    display: flex;
    align-items: center;
    min-width: 0;
    background: transparent;
    /* Panel-header row height (same token as every other page, enforced by the
       shared rule in components.css), not `--toolbar-row-height`: this slot IS
       the page header, and the browse / multi-select toolbars swap inside it.
       The row must not size to its content either — it shrank by 8px the
       moment multi-select opened. */
    height: var(--header-height);
    padding: 0 var(--space-4);
    /* No overflow:hidden — Teleported dropdowns need unclipped ancestors */
}

/* The row has no gap of its own (its two toolbars are full-width flex items),
   so the section glyph carries its own spacing. */
.dir-toolbar > .panel-header-icon {
    margin-right: var(--space-3);
}

.dir-toolbar-btns {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    flex: 1;
    min-width: 0;
}

/* ── Breadcrumb / info bar bottom section ── */
.dir-nav-bottom {
    border-top: 1px solid var(--border-color, #e5e5e5);
    background: var(--bg-primary, #fff);
    padding: var(--space-1) var(--space-4);
    display: flex;
    align-items: center;
    gap: var(--space-2);
    min-width: 0;
}

/* Kept outside the breadcrumb's own horizontal scroll so the "you are outside
   the project" label does not scroll away with a long path. */
.dir-nav-external {
    flex-shrink: 0;
}

/* Pinned outside the breadcrumb's horizontal scroll area so it stays reachable
   when a deep path overflows. Same geometry as the up-one-level button on the
   left, so the two ends of the row read as a pair. */
.dir-up-btn,
.dir-jump-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: calc(3 * var(--dp)) var(--space-3);
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--text-muted, #999);
    cursor: pointer;
    flex-shrink: 0;
    transition: background var(--duration-base), color var(--duration-base);
}

/* The go-to-path button sits at the END of the row, and does so on every
   breadcrumb state — the external-badge swap happens mid-row, so it cannot be
   relied on to push this one over. */
.dir-jump-btn {
    margin-left: auto;
}

/* Favorites dialog body. The row itself lives in FavoriteRow.vue (shared with
   the empty-folder shortcut list). */
.fav-dialog-body {
    padding: var(--space-4) var(--space-5) var(--space-5);
}

.fav-list {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
}

.fav-empty {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--space-2);
    padding: calc(26 * var(--dp)) var(--space-4);
    text-align: center;
}

.fav-empty-icon {
    color: var(--text-muted);
    opacity: 0.4;
    margin-bottom: var(--space-2);
}

.fav-empty-title {
    font-size: var(--font-size-md);
    color: var(--text-primary);
}

.fav-empty-hint {
    font-size: var(--font-size-sm);
    color: var(--text-muted);
}

/* ── Empty folder: shortcuts under the empty state ──
   The listing has nothing to click, so the bookmarks take the space the rows
   would have used. Capped in height: a long list must not push the empty state
   (and its create buttons) off screen. */
.empty-shell {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--space-6);
    flex: 1;
    min-height: 0;
    width: 100%;
    padding: var(--space-5) 0;
    overflow-y: auto;
}

.empty-favorites {
    width: 100%;
    max-width: calc(420 * var(--dp));
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
}

.empty-favorites-title {
    font-size: var(--font-size-xs);
    color: var(--text-muted);
    padding: 0 var(--space-4) var(--space-1);
}

.empty-favorites-list {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
}

@media (hover: hover) {
    .dir-up-btn:hover,
    .dir-jump-btn:hover {
        background: var(--bg-secondary, #e0e0e0);
        color: var(--accent-color, #4a90d9);
    }
}

/* At a filesystem root there is nowhere to go up to; keep the button present so
   the bar's layout does not shift, but make the dead affordance read as dead. */
.dir-up-btn:disabled {
    cursor: default;
    opacity: 0.4;
}

@media (hover: hover) {
    .dir-up-btn:disabled:hover {
        background: transparent;
        color: var(--text-muted, #999);
    }
}

.dir-nav-bottom :deep(.dir-breadcrumb) {
    padding: 0;
    min-height: 0;
    flex: 1;
    min-width: 0;
}

/* ── Multi-select toolbar (replaces the browse toolbar in place) ── */
.ms-toolbar-btns {
    overflow-x: auto;
    scrollbar-width: none;
    -webkit-overflow-scrolling: touch;
}
.ms-toolbar-btns::-webkit-scrollbar { display: none; }

/* Same box as the ActionBar buttons they replace, so the icons sit on the same
   line and the row keeps its height (see --toolbar-btn-size). */
.ms-toolbar-btns .toolbar-btn {
    width: var(--toolbar-btn-size);
    height: var(--toolbar-btn-size);
}

/* Selection summary fills the free space so the action buttons stay right-aligned. */
.ms-toolbar-text {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--font-size-sm);
    color: var(--text-secondary, #666);
}

.ms-select-all-btn {
    width: auto;
    height: var(--toolbar-btn-size);
    display: inline-flex;
    align-items: center;
    padding: 0 var(--space-5);
    border: none;
    border-radius: var(--radius-md);
    font-size: var(--font-size-xs);
    background: var(--bg-secondary, #e0e0e0);
    color: var(--text-secondary, #666);
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
}

@media (hover: hover) {
    .ms-select-all-btn:hover {
        background: var(--bg-tertiary, #d8d8d8);
        color: var(--accent-color, #4a90d9);
    }
}

.file-item.ctx-highlight {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 12%, transparent);
}

/* ── Cut item half-transparent effect ── */
.file-item.cut-item,
.grid-item.cut-item {
    opacity: var(--opacity-muted);
}

/* ── Gitignored entry: dim the text and icon only ──
   The row stays fully interactive (open/rename/delete all still work), so only
   the label, meta and icon fade — dimming the whole row would read as disabled.
   Selection/active states below intentionally win, so a selected ignored entry
   still looks selected. */
.file-item.git-ignored .file-name,
.file-item.git-ignored .file-parent-dir,
.file-item.git-ignored .file-meta,
.file-item.git-ignored .file-icon,
.file-item.git-ignored .file-thumb,
.grid-item.git-ignored .grid-name,
.grid-item.git-ignored .grid-parent-dir,
.grid-item.git-ignored .grid-icon,
.grid-item.git-ignored .grid-thumb img {
    opacity: var(--opacity-muted);
}

.file-item.git-ignored.active .file-name,
.file-item.git-ignored.active .file-parent-dir,
.file-item.git-ignored.active .file-meta,
.file-item.git-ignored.active .file-icon,
.file-item.git-ignored.active .file-thumb,
.grid-item.git-ignored.grid-active .grid-name {
    opacity: 1;
}

/* ── File list area ── */
/* Non-scrolling wrapper: holds the scrollable list/grid plus the fixed overlays
   (loading/paste). Overlays must be siblings of the scroller, not children —
   an absolutely-positioned child of a scroll container scrolls with its
   content, leaving only a partial mask when the listing is scrolled. */
.file-list-area {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
}

.file-list {
    position: relative;
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: var(--space-2) var(--space-3);
    /* Column flex so the shared empty state can take the pane height and centre
       itself (it is a plain block container otherwise). Rows stretch to the full
       width, exactly as they did as block children. */
    display: flex;
    flex-direction: column;
}

/* ── Tree view ──
   Same container geometry as the list; the skeleton (directory rows + expansion
   state) is the shared FileTreeView, while leaves keep the `.file-item` hooks
   so the existing click/dblclick/context-menu/drag delegation works unchanged. */
.file-tree {
    position: relative;
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: var(--space-2) var(--space-3);
    display: flex;
    flex-direction: column;
}
.file-tree .ft-loading,
.file-tree .ft-error {
    padding: var(--space-4);
    color: var(--text-muted, #999);
    font-size: var(--font-size-md);
}
.file-tree .ft-error { display: flex; flex-direction: column; align-items: flex-start; gap: var(--space-3); }
.file-tree .ft-truncated {
    padding: var(--space-2) var(--space-3);
    color: var(--text-muted, #999);
    font-size: var(--font-size-xs);
}
/* Tree leaves are compact: a 28dp icon would dwarf the 14dp directory rows,
   so shrink it and tighten the padding while keeping all data-* hooks. */
.file-tree .ft-leaf {
    min-height: calc(30 * var(--dp));
    padding-top: calc(5 * var(--dp));
    padding-bottom: calc(5 * var(--dp));
    gap: var(--space-3);
    /* Same offscreen skip as the directory rows (see FileTreeDirRow). */
    content-visibility: auto;
    contain-intrinsic-size: auto calc(30 * var(--dp));
}
.file-tree .ft-leaf .file-icon-wrap :deep(.file-icon) {
    width: calc(18 * var(--dp));
    height: calc(18 * var(--dp));
}
.file-tree .ft-leaf .file-name { font-size: var(--font-size-md); }

/* Size, radius, colour and hover come from the shared ActionBar row rules
   (size="bar"); this block keeps only what is specific to this toolbar.
   Never transition `all`: the width must snap when the labels appear or
   disappear, otherwise the bar animates between two widths and looks like it is
   flickering. */
.toolbar-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    border: none;
    background: transparent;
    cursor: pointer;
    transition: background-color var(--duration-base), color var(--duration-base);
    flex-shrink: 0;
}
/* The "on" look (preview toggle, multi-select) comes from the shared
   `.ab button.active` rule. The radius is restated because the same class is
   also used by the multi-select row, which is not an ActionBar.
   The sort button is deliberately NOT one of them — see the template comment. */
.toolbar-btn {
    border-radius: var(--radius-sm);
}

.toolbar-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
}
@media (hover: hover) {
    .toolbar-btn:disabled:hover {
        background: transparent;
        color: var(--text-secondary, #666);
    }
}

.toolbar-btn svg {
    width: calc(16 * var(--dp));
    height: calc(16 * var(--dp));
    flex-shrink: 0;
}

/* Sort dropdown */

/* ── File Items ── */

.file-item + .file-item {
    border-top: 1px solid var(--border-color, #e5e5e5);
}

.file-item {
    display: flex;
    align-items: center;
    padding: var(--space-3) var(--space-4);
    border-radius: 0;
    min-height: calc(44 * var(--dp));
    cursor: pointer;
    transition: background var(--duration-base);
    gap: var(--space-4);
    color: var(--text-secondary, #666);
    font-size: var(--font-size-md);
    user-select: none;
    -webkit-user-select: none;
}

@media (hover: hover) {
    .file-item:hover {
        background: var(--bg-tertiary, #f0f0f0);
    }
}

.file-item.active {
    /* A tint, not a solid fill: the solid accent block competed with the
       starred row's filled orange star (and with any accent-coloured glyph).
       Same recipe as the grid tile's selected state, so list and grid agree. */
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 14%, transparent);
    color: var(--text-primary, #1a1a1a);
}
.file-item.dir-item {
    color: var(--text-primary, #1a1a1a);
    font-weight: var(--font-weight-medium);
}

.file-item.dir-item .file-icon {
    color: var(--accent-color, #4a90d9);
}

@media (hover: hover) {
    .file-item.dir-item:hover {
        background: var(--bg-tertiary, #f0f0f0);
    }
}

.file-item.dir-item.drag-target {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 18%, transparent);
    box-shadow: inset 0 0 0 calc(2 * var(--dp)) color-mix(in srgb, var(--accent-color, #4a90d9) 55%, transparent);
}

.file-item.dir-item.active {
    color: var(--text-primary, #1a1a1a);
}

.file-item.dir-item.active .file-icon {
    color: var(--accent-color, #4a90d9);
}

@media (hover: hover) {
    .file-item.dir-item.active:hover {
        background: color-mix(in srgb, var(--accent-color, #4a90d9) 20%, transparent);
    }
}

.file-item.dir-item .file-meta {
    margin-left: auto;
}

/* Row bookmark. Always present but muted until hovered or starred: a full-tone
   star on every row would compete with the file names, and the starred state
   is the only one worth emphasising. */
.file-fav-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: calc(24 * var(--dp));
    height: calc(24 * var(--dp));
    padding: 0;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--text-muted, #999);
    opacity: 0.4;
    cursor: pointer;
    flex-shrink: 0;
    transition: opacity var(--duration-base), color var(--duration-base), background var(--duration-base);
}

/* Hover only recolours the glyph — no tile behind it. A filled square made
   the star read as a button pressed into the row; the outline turning accent
   is enough of an affordance, and the fill stays empty until it is starred. */
@media (hover: hover) {
    .file-fav-btn:hover {
        opacity: 1;
        color: var(--accent-color, #4a90d9);
    }
}

/* Starred rows keep the star lit at rest — that is the whole point of the
   column. Touch devices never hover, so they show it at full strength too. */
.file-fav-btn.active {
    opacity: 1;
    color: var(--color-orange, #d9730d);
}

@media (hover: none) {
    .file-fav-btn {
        opacity: 1;
    }
}

/* Grid tile: the same star in the thumb's top-right corner. */
.grid-fav-btn {
    position: absolute;
    top: calc(2 * var(--dp));
    right: calc(2 * var(--dp));
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: calc(22 * var(--dp));
    height: calc(22 * var(--dp));
    padding: 0;
    border: none;
    border-radius: var(--radius-xs);
    background: transparent;
    color: var(--text-muted, #999);
    opacity: 0.4;
    cursor: pointer;
    z-index: 1;
    transition: opacity var(--duration-base), color var(--duration-base);
}

@media (hover: hover) {
    .grid-fav-btn:hover {
        opacity: 1;
        color: var(--accent-color, #4a90d9);
    }
}

.grid-fav-btn.active {
    opacity: 1;
    color: var(--color-orange, #d9730d);
}

@media (hover: none) {
    .grid-fav-btn {
        opacity: 1;
    }
}

.file-item.active .file-icon-wrap,
.file-item.ctx-highlight .file-icon-wrap {
    box-sizing: border-box;
    border-radius: var(--radius-sm);
    padding: var(--space-1);
    width: calc(28 * var(--dp));
    height: calc(28 * var(--dp));
    display: flex;
    align-items: center;
    justify-content: center;
}

.file-item.active .file-icon-wrap {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 10%, transparent);
}

.file-item.ctx-highlight .file-icon-wrap {
    background: color-mix(in srgb, white 50%, var(--accent-color, #4a90d9));
}

.file-item.active .file-icon-wrap .file-icon,
.file-item.ctx-highlight .file-icon-wrap .file-icon {
    width: calc(28 * var(--dp));
    height: calc(28 * var(--dp));
}

.file-icon {
    flex-shrink: 0;
    width: calc(28 * var(--dp));
    height: calc(28 * var(--dp));
    object-fit: contain;
}

.file-icon-wrap {
    position: relative;
    flex-shrink: 0;
    width: calc(28 * var(--dp));
    height: calc(28 * var(--dp));
}

.file-icon-wrap .file-icon {
    width: calc(28 * var(--dp));
    height: calc(28 * var(--dp));
}

.file-icon-wrap .file-thumb {
    width: calc(28 * var(--dp));
    height: calc(28 * var(--dp));
}

.symlink-badge {
    position: absolute;
    top: calc(-5 * var(--dp));
    right: calc(-5 * var(--dp));
    display: flex;
    align-items: center;
    justify-content: center;
    background: var(--accent-color, #4a90d9);
    color: #fff;
    border-radius: 50%;
    padding: var(--space-1);
    z-index: 2;
}

.symlink-badge.broken {
    background: #ef4444;
}

.grid-thumb .symlink-badge {
    top: calc(5 * var(--dp));
    right: calc(5 * var(--dp));
}

.file-thumb {
    flex-shrink: 0;
    width: calc(28 * var(--dp));
    height: calc(28 * var(--dp));
    border-radius: var(--radius-xs);
    object-fit: contain;
}

.file-info {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
}

.file-info .file-name {
    flex: none;
    width: 100%;
}

.file-name {
    flex: 1;
    overflow-x: auto;
    white-space: nowrap;
    scrollbar-width: none;
}
.file-name::-webkit-scrollbar {
    display: none;
}

/* Containing directory shown under a search hit (global / recursive search). */
.file-parent-dir {
    font-size: var(--font-size-xs);
    color: var(--text-muted, #999);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    max-width: 100%;
}

.file-item.active .file-parent-dir {
    color: var(--text-muted, #999);
}

.file-meta {
    font-size: var(--font-size-xs);
    color: var(--text-muted, #999);
    flex-shrink: 0;
}

.file-item.active .file-meta {
    color: var(--text-muted, #999);
}

/* Empty-state actions: two peer pills (new file / new folder). They wrap on a
   narrow pane instead of overflowing the centred block. */
.fs-empty-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: center;
    /* Same gap as the shared footer rows (`.bs-footer`), so a pair of pills
       here is spaced like a pair of pills anywhere else. */
    gap: var(--space-4);
}

/* Escape hatch in the search empty state: clearing the query is not one of the
   widening actions, so it stays a text button instead of a third pill. Muted
   and underlined, it reads as "or get out of here" rather than as another
   equally-weighted choice. */
.fs-empty-clear {
    /* Its own line, always: on a phone the two pills plus a third item filled
       the row edge to edge, and an inline link read as a leftover. */
    flex-basis: 100%;
    padding: var(--space-2) var(--space-3);
    border: none;
    background: none;
    color: var(--text-muted);
    font-size: var(--font-size-sm);
    text-decoration: underline;
    text-underline-offset: calc(2 * var(--dp));
    cursor: pointer;
}

.fs-empty-clear:hover {
    color: var(--text-secondary);
}

/* The paste row names the directory it will land in, and directory names have
   no length limit — truncate rather than letting one long folder stretch the
   menu across the window. */
.ctx-paste-label {
    min-width: 0;
    max-width: calc(220 * var(--dp));
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
}

/* ── Clipboard footer ──
   A status strip, not a dialog footer: two lines of text (what is in hand /
   where it goes) plus the action and the dismiss. The pills are shorter than
   the shared 30dp dialog pill so the bar reads as part of the panel edge. */
.paste-bar {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    flex-shrink: 0;
    padding: var(--space-3) var(--space-5);
    border-top: 1px solid var(--border-color, #e5e5e5);
    background: var(--bg-secondary, #fafafa);
}

.paste-bar-icon {
    flex-shrink: 0;
    color: var(--accent-color, #0066cc);
}

.paste-bar-text {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
    line-height: 1.35;
}

.paste-bar-summary {
    font-size: var(--font-size-md);
    color: var(--text-primary);
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
}

.paste-bar-dest {
    font-size: var(--font-size-xs);
    color: var(--text-muted, #999);
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
}

.paste-bar-go {
    height: calc(26 * var(--dp));
    padding: 0 var(--space-5);
    border-radius: calc(13 * var(--dp));
}

.paste-bar-close {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: calc(26 * var(--dp));
    height: calc(26 * var(--dp));
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--text-muted, #999);
    cursor: pointer;
    transition: background var(--duration-fast), color var(--duration-fast);
}

.paste-bar-close:hover {
    background: var(--bg-tertiary, #f1f3f5);
    color: var(--text-primary);
}

/* Slides out from under the list: the bar lives at the panel's bottom edge, so
   fading it in place would look like a paint glitch. */
.paste-bar-enter-active,
.paste-bar-leave-active {
    transition: opacity var(--duration-fast) ease, transform var(--duration-fast) ease;
}

.paste-bar-enter-from,
.paste-bar-leave-to {
    opacity: 0;
    transform: translateY(100%);
}

@media (prefers-reduced-motion: reduce) {
    .paste-bar-enter-active,
    .paste-bar-leave-active {
        transition: none;
    }
}

/* Truncate hint */
.truncate-hint {
    text-align: center;
    padding: var(--space-5) var(--space-7);
    font-size: var(--font-size-sm);
    color: var(--text-muted, #999);
    background: var(--bg-tertiary, #f5f5f5);
    border-top: 1px solid var(--border-color, #e5e5e5);
    flex-shrink: 0;
}

/* ── File Grid ── */
.file-grid {
    position: relative;
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: var(--space-4);
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(calc(90 * var(--dp)), 1fr));
    gap: var(--space-4);
    align-content: start;
}

/* Empty: a grid item would occupy the first 90dp track and hug the top, so the
   container stops being a grid and becomes a centred box. The empty state's own
   `fill` then takes the full height. */
.file-grid.is-empty {
    display: flex;
    align-items: center;
    justify-content: center;
}

/* The skeleton is a grid ITEM here, so `width: 100%` on its root (PanelSkeleton)
   resolves against a single 90px track, and its own inner grid then lays the
   tiles out one per row — a 99px-wide grey column 1388px tall, i.e. a fake
   scrollbar instead of a loading state. Span every track so the inner grid gets
   the real content width. */
.file-grid > .panel-skeleton {
    grid-column: 1 / -1;
}

/* `.file-grid` already supplies the 8dp gutter the real tiles sit on, so the
   placeholder's own inset would be a SECOND 8dp — the grey tiles landed one
   gutter inside the real ones. */
.file-grid > .file-grid-skeleton {
    --panel-skeleton-inset: 0;
}

.grid-item {
    display: flex;
    flex-direction: column;
    align-items: center;
    cursor: pointer;
    border-radius: var(--radius-sm);
    padding: var(--space-3);
    transition: background var(--duration-base), opacity var(--duration-base);
    position: relative;
    user-select: none;
    -webkit-user-select: none;
}

@media (hover: hover) {
    .grid-item:hover {
        background: var(--bg-tertiary, #f0f0f0);
    }
}

.grid-item.grid-active {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 12%, transparent);
}

.grid-item.ctx-highlight {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 12%, transparent);
}

.grid-item.grid-active .grid-thumb {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 15%, var(--bg-tertiary, #f5f5f5));
    box-shadow: 0 0 0 calc(2 * var(--dp)) color-mix(in srgb, var(--accent-color, #4a90d9) 40%, transparent);
}

.grid-item.ctx-highlight .grid-thumb {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 15%, var(--bg-tertiary, #f5f5f5));
    box-shadow: 0 0 0 calc(2 * var(--dp)) color-mix(in srgb, var(--accent-color, #4a90d9) 40%, transparent);
}

.grid-item.drag-target {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 18%, transparent);
    box-shadow: inset 0 0 0 calc(2 * var(--dp)) color-mix(in srgb, var(--accent-color, #4a90d9) 55%, transparent);
}

.grid-thumb {
    width: 100%;
    aspect-ratio: 1;
    border-radius: var(--radius-sm);
    overflow: hidden;
    display: flex;
    align-items: center;
    justify-content: center;
    background: var(--bg-tertiary, #f5f5f5);
    position: relative;
    transition: background var(--duration-base), box-shadow var(--duration-base);
}

.grid-thumb img {
    width: 100%;
    height: 100%;
    object-fit: contain;
    display: block;
}

.grid-item.grid-dir .grid-thumb {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 8%, var(--bg-tertiary, #f5f5f5));
}

.grid-icon {
    width: calc(32 * var(--dp));
    height: calc(32 * var(--dp));
    flex-shrink: 0;
    object-fit: contain;
}

.grid-name {
    margin-top: var(--space-2);
    font-size: var(--font-size-sm);
    text-align: center;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    width: 100%;
    color: var(--text-secondary, #666);
}

.grid-item.grid-dir .grid-name {
    color: var(--text-primary, #1a1a1a);
    font-weight: var(--font-weight-medium);
}

/* Containing directory shown under a search hit in grid view. */
.grid-parent-dir {
    margin-top: 1px;
    font-size: var(--font-size-2xs);
    line-height: var(--line-height-tight);
    text-align: center;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    width: 100%;
    color: var(--text-muted, #999);
}

.grid-item.grid-dir.grid-active .grid-name {
    color: var(--accent-color, #4a90d9);
    font-weight: var(--font-weight-semibold);
}

/* Grid multi-select check */
[data-theme-base="dark"] .grid-thumb {
    background: var(--bg-secondary, #2a2a2a);
}

[data-theme-base="dark"] .grid-item.grid-dir .grid-thumb {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 12%, var(--bg-secondary, #2a2a2a));
}

[data-theme-base="dark"] .grid-item.grid-active .grid-thumb,
[data-theme-base="dark"] .grid-item.ctx-highlight .grid-thumb {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 18%, var(--bg-secondary, #2a2a2a));
    box-shadow: 0 0 0 calc(2 * var(--dp)) color-mix(in srgb, var(--accent-color, #4a90d9) 50%, transparent);
}

[data-theme-base="dark"] .file-item.active .file-icon-wrap {
    background: color-mix(in srgb, var(--accent-color, #4a90d9) 12%, transparent);
}

[data-theme-base="dark"] .file-item.ctx-highlight .file-icon-wrap {
    background: color-mix(in srgb, white 30%, var(--accent-color, #4a90d9));
}

/* Upload progress bar and drop overlay styles live in their shared components
   (components/common/TransferProgressBar.vue via UploadProgressBar.vue, and
   DropOverlay.vue). */

/* ── Paste overlay ── */
.paste-overlay {
    position: absolute;
    inset: 0;
    z-index: 11;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-5);
    background: color-mix(in srgb, var(--color-green) 10%, var(--bg-primary, #fff));
    color: var(--color-green);
    font-size: var(--font-size-lg);
    font-weight: var(--font-weight-medium);
    pointer-events: none;
    border-radius: var(--radius-xs);
}

[data-theme-base="dark"] .paste-overlay {
    background: color-mix(in srgb, var(--color-green) 12%, var(--bg-primary, #1a1a1a));
}

.paste-fade-enter-active,
.paste-fade-leave-active {
    transition: opacity 0.3s ease;
}

.paste-fade-enter-from,
.paste-fade-leave-to {
    opacity: 0;
}

.fs-results-count {
    padding: var(--space-3) calc(14 * var(--dp));
    font-size: var(--font-size-xs);
    color: var(--text-muted, #999);
    border-bottom: 1px solid var(--border-color, #e5e5e5);
    background: var(--bg-secondary, #f8f9fa);
    flex-shrink: 0;
}

.fs-truncated {
    padding: var(--space-5) calc(14 * var(--dp));
    text-align: center;
    color: var(--text-muted, #999);
    font-size: var(--font-size-sm);
    background: var(--bg-secondary, #f8f9fa);
    border-top: 1px solid var(--border-color, #e5e5e5);
}

.fs-result-dir-btn {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    width: calc(26 * var(--dp));
    height: calc(26 * var(--dp));
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted, #999);
    cursor: pointer;
    padding: 0;
    transition: background var(--duration-base), color var(--duration-base);
    margin-left: var(--space-2);
}

@media (hover: hover) {
    .fs-result-dir-btn:hover {
        background: var(--bg-hover, rgba(0, 0, 0, 0.06));
        color: var(--accent-color, #4a90d9);
    }
}

.file-name mark,
.grid-name mark {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 40%, transparent);
    color: inherit;
    padding: 0 1px;
}

</style>

<!-- Unscoped styles for Teleported dropdown (rendered in body, outside scoped context) -->
<style>
.toolbar-dropdown {
    position: fixed;
    z-index: var(--z-popover);
    min-width: calc(140 * var(--dp));
    /* Ceiling + own scrollbar. Four rows fit anywhere, but the menu is placed by
       `updateSortMenuStyle` (top = anchor bottom, no flip), so in a short pane
       (the content-search dialog's footer toolbar, SplitView's bottom preview)
       it can be handed very little room. Capping makes that a scroll instead of
       rows hanging past the bottom edge. */
    max-height: min(calc(320 * var(--dp)), calc(100vh - 16 * var(--dp)));
    overflow-y: auto;
    overscroll-behavior: contain;
    background: var(--bg-primary);
    border: 1px solid var(--border-color);
    border-radius: var(--radius-sm);
    box-shadow: 0 calc(4 * var(--dp)) calc(16 * var(--dp)) rgba(0, 0, 0, 0.12);
    padding: var(--space-2);
}

.toolbar-dropdown .toolbar-dropdown-item {
    display: flex;
    align-items: center;
    gap: var(--space-4);
    width: 100%;
    padding: var(--space-3) var(--space-5);
    border: none;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-primary);
    font-size: var(--font-size-md);
    cursor: pointer;
    white-space: nowrap;
}

@media (hover: hover) {
    .toolbar-dropdown .toolbar-dropdown-item:hover {
        background: var(--bg-tertiary, #f0f0f0);
    }
}

.toolbar-dropdown .toolbar-dropdown-item.active {
    color: var(--accent-color, #4a90d9);
    font-weight: var(--font-weight-medium);
}

.toolbar-dropdown .toolbar-dropdown-item svg {
    flex-shrink: 0;
}

.toolbar-dropdown .toolbar-dropdown-item .sort-dir-icon {
    margin-left: auto;
}

.toolbar-dropdown .toolbar-dropdown-item:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
}

/* Dark theme for search name highlights — non-scoped for [data-theme] */
[data-theme-base="dark"] .file-name mark,
[data-theme-base="dark"] .grid-name mark {
    background: color-mix(in srgb, var(--accent-color, #0066cc) 28%, transparent);
    color: inherit;
}
</style>
