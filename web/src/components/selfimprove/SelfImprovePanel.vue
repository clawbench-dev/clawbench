<template>
  <div class="si-panel">
    <!-- The header row is NOT the ActionBar: the breadcrumb is inert text and the
         bar only manages its own direct children (folding into "more" sees
         nothing through a wrapper). Same split as ForgePanelContent's header —
         title on the left, an end-aligned ActionBar on the right. -->
    <div class="list-header">
      <div class="si-breadcrumb">
        <span class="panel-header-icon" aria-hidden="true"><Lightbulb :size="16" /></span>
        <span class="panel-header-title">{{ t('nav.selfImprove') }}</span>
      </div>
      <!-- 整理进度：header 只有 36dp 高，放「已整理 x / y」+ 一小段细条；
           完整说明在悬停提示里。读不到计数时整块不画。 -->
      <WorkProgress
        v-if="statusLoaded && !statusError"
        :pending="status.pending ?? 0"
        :improved="status.improved ?? 0"
        :counts-known="status.countsKnown === true"
        :progress="status.progress ?? null"
      />
      <!-- The bar takes the room the breadcrumb leaves and pushes its button to
           the trailing edge (same arrangement as TaskListPage's header). -->
      <ActionBar class="si-header-actions" mode="menu" align="end" size="header" v-tip>
        <RefreshButton
          :size="16"
          :loading="loading"
          :disabled="loading"
          :title="t('selfImprove.refresh')"
          @click="refreshAll"
        />
      </ActionBar>
    </div>

    <div class="si-body">
      <!-- Disabled: the panel still has an entry, so it must say why it is empty
           and offer the one action that fixes it. -->
      <div v-if="!statusLoaded && loading" class="si-skeleton">
        <PanelSkeleton variant="list" :rows="6" :meta="true" :label="t('selfImprove.loading')" />
      </div>

      <template v-else>
        <div v-if="loadError" class="si-banner is-error">
          <AlertCircle :size="14" />
          <span class="si-banner__text">{{ loadError }}</span>
          <button class="fbtn si-banner__action" type="button" @click="refreshAll">
            {{ t('selfImprove.retry') }}
          </button>
        </div>

        <!-- Status read failed: never show "not enabled" as if it were the answer. -->
        <div v-if="statusError && !loadError" class="si-banner is-error" data-status-error>
          <AlertCircle :size="14" />
          <span class="si-banner__text">{{ t('selfImprove.statusFailed') }}</span>
          <button class="fbtn si-banner__action" type="button" @click="refreshAll">
            {{ t('selfImprove.retry') }}
          </button>
        </div>

        <div v-if="statusLoaded && !statusError && !status.enabled" class="si-banner">
          <Lightbulb :size="14" />
          <span class="si-banner__text">{{ t('selfImprove.disabledHint') }}</span>
          <button class="fbtn si-banner__action" type="button" data-open-settings @click="openSettings">
            {{ t('selfImprove.goSettings') }}
          </button>
        </div>

        <LastRunLine v-if="statusLoaded && !statusError" :run="status.lastRun" />

        <!-- 整理进度：已整理 / 总数 + 短条，塞进 header（见上）。
             这里只留本轮细节（跑着时才有）——「还有 N 个会话待整理」
             那句文案已删。读不到计数时整块不画，不要显示一个假的 0。 -->
        <p
          v-if="statusLoaded && !statusError && progressPass"
          class="si-passline"
          data-work-progress-pass
        >
          <span class="si-passline__dot" aria-hidden="true"></span>
          <span>{{ t('selfImprove.progress.passLine', { done: progressPass.done, total: progressPass.total }) }}</span>
        </p>

        <!-- Five status capsules. `.seg` is the shared segmented control, the
             same one the drawer toolbars use — no bespoke button row. -->
        <div class="si-tabs" role="tablist">
          <div class="seg si-seg">
            <button
              v-for="tab in tabs"
              :key="tab.id"
              type="button"
              class="seg-btn"
              :class="{ active: activeTab === tab.id }"
              role="tab"
              :aria-selected="activeTab === tab.id"
              :data-tab="tab.id"
              :aria-controls="`si-tabpanel-${tab.id}`"
              @click="activeTab = tab.id"
            >{{ tab.label }}</button>
          </div>
        </div>

        <!-- ── 记忆 ── -->
        <section v-if="activeTab === 'memory'" id="si-tabpanel-memory" class="si-section" role="tabpanel">
          <div class="si-membar">
            <div class="si-membar__text">
              <span class="si-membar__count">{{ t('selfImprove.memory.count', { n: memoryList.length }) }}</span>
              <span class="si-membar__split">{{ memorySplit }}</span>
              <span v-if="memoryList.length" class="si-membar__size" data-memory-inject-size>{{ memoryInjectSizeText }}</span>
              <span class="si-membar__hint">{{ t('selfImprove.memory.hint') }}</span>
            </div>
            <!-- 排序方式：默认顺序（服务端给的写入顺序）⇄ 最近添加（新建的在最上面）。
                 共享分段控件 .seg，和页签那条同一副样子。 -->
            <FilterSelect
              class="si-scope-filter"
              data-role="selfimprove-memory-filter-scope"
              :model-value="memoryScopeFilter"
              :options="scopeFilterOptions"
              :caption="t('common.scopeFilterLabel')"
              :all-label="t('selfImprove.filterAll')"
              all-value=""
              @update:model-value="(v) => (memoryScopeFilter = String(v) as '' | 'project' | 'global')"
            />
            <div class="seg si-sort" role="group" :aria-label="t('selfImprove.sort.label')">
              <button
                v-for="opt in memorySortOptions"
                :key="opt.id"
                type="button"
                class="seg-btn"
                :class="{ active: memorySort === opt.id }"
                :aria-pressed="memorySort === opt.id"
                :data-memory-sort="opt.id"
                @click="memorySort = opt.id"
              >{{ opt.label }}</button>
            </div>
          </div>

          <EmptyState
            v-if="!memoryList.length && !(loading && !statusLoaded)"
            :icon="Brain"
            :title="t('selfImprove.memory.empty')"
            :desc="t('selfImprove.memory.emptyHint')"
          />

          <template v-else>
            <div v-for="group in memoryGroups" :key="group.scope" class="si-memgroup" :data-memory-scope="group.scope">
              <h3 class="si-memgroup__title">
                <button
                  class="si-memgroup__toggle"
                  type="button"
                  :aria-expanded="!isCollapsed(`memory:${group.scope}`)"
                  @click="toggleGroup(`memory:${group.scope}`)"
                >
                  <component :is="group.scope === 'global' ? Globe : Folder" :size="12" />
                  {{ t(memoryScopeKey(group.scope)) }}
                  <span class="si-memgroup__count">{{ group.items.length }}</span>
                  <ChevronDown
                    :size="12"
                    class="si-memgroup__chevron"
                    :class="{ 'is-collapsed': isCollapsed(`memory:${group.scope}`) }"
                  />
                </button>
                <span class="si-memgroup__rule" aria-hidden="true"></span>
              </h3>
              <ul v-show="!isCollapsed(`memory:${group.scope}`)" class="si-list">
                <li
                  v-for="m in group.items"
                  :key="m.id"
                  class="si-card si-card--click si-memory"
                  :data-memory-id="m.id"
                  @click="beginEditMemory(m)"
                >
                  <div class="si-card__head is-static">
                    <span class="si-badge si-badge--action">{{ t(memoryKindKey(m.kind)) }}</span>
                    <span class="si-card__skill">{{ m.subject }}</span>
                    <span
                      v-if="m.pinned"
                      class="si-badge si-badge--pinned"
                      data-memory-pinned
                      :title="t('selfImprove.memory.pinnedHint')"
                    >
                      <Pin :size="11" />
                      {{ t('selfImprove.memory.pinned') }}
                    </span>
                    <span v-if="isStale(m)" class="si-badge is-warn" :title="t('selfImprove.memory.staleHint')">
                      {{ t('selfImprove.memory.stale') }}
                    </span>
                  </div>
                  <p v-if="editingMemory !== m.id" class="si-card__body">{{ m.content }}</p>
                  <div v-if="editingMemory === m.id" class="si-memory__edit" @click.stop>
                    <textarea
                      v-model="editDraft"
                      class="si-memory__input"
                      rows="2"
                      :maxlength="200"
                      data-memory-edit-input
                    ></textarea>
                    <div class="si-card__actions">
                      <button
                        class="fbtn fbtn-primary"
                        type="button"
                        :disabled="savingMemory || !editDraft.trim() || editDraft.trim() === m.content"
                        data-action="save-memory"
                        @click.stop="saveMemory(m)"
                      >{{ t('common.save') }}</button>
                      <button
                        class="fbtn"
                        type="button"
                        data-action="cancel-edit-memory"
                        @click.stop="cancelEditMemory"
                      >
                        {{ t('common.cancel') }}
                      </button>
                    </div>
                  </div>
                  <div v-else class="si-card__foot">
                    <div class="si-memory__meta">
                      <ScopeBadge
                        class="si-scope-toggle"
                        :scope="m.scope === 'global' ? 'global' : 'project'"
                        :hint="m.scope === 'global' ? t('selfImprove.memory.demoteHint') : t('selfImprove.memory.promoteHint')"
                        interactive
                        :disabled="savingMemory"
                        data-action="move-memory-scope"
                        :data-target-scope="m.scope === 'global' ? 'project' : 'global'"
                        @click.stop="toggleMemoryScope(m)"
                      />
                      <span>{{ t('selfImprove.memory.confirmed', { n: m.confirmed_count }) }}</span>
                      <span>·</span>
                      <span>
                        {{ t('selfImprove.memory.lastConfirmed', {
                          at: formatRelativeTime(m.last_confirmed_at || m.applied_at || m.created_at),
                        }) }}
                      </span>
                      <span>·</span>
                      <span>{{ t('selfImprove.memory.sources', { n: m.sources?.length ?? 0 }) }}</span>
                    </div>
                    <div class="si-card__actions">
                      <button
                        class="icon-btn"
                        type="button"
                        :disabled="savingMemory"
                        :title="t('selfImprove.memory.edit')"
                        :aria-label="t('selfImprove.memory.edit')"
                        data-action="edit-memory"
                        @click.stop="startEditMemory(m)"
                      >
                        <Pencil :size="14" />
                      </button>
                      <button
                        class="icon-btn si-memory__pin"
                        :class="{ 'is-on': m.pinned }"
                        type="button"
                        :disabled="savingMemory"
                        :title="m.pinned ? t('selfImprove.memory.unpin') : t('selfImprove.memory.pin')"
                        :aria-label="m.pinned ? t('selfImprove.memory.unpin') : t('selfImprove.memory.pin')"
                        :aria-pressed="!!m.pinned"
                        data-action="pin-memory"
                        @click.stop="toggleMemoryPinned(m)"
                      >
                        <component :is="m.pinned ? PinOff : Pin" :size="14" />
                      </button>
                      <button
                        class="icon-btn icon-btn--danger"
                        type="button"
                        :disabled="savingMemory"
                        :title="t('selfImprove.memory.delete')"
                        :aria-label="t('selfImprove.memory.delete')"
                        data-action="delete-memory"
                        @click.stop="removeMemory(m)"
                      >
                        <Trash2 :size="14" />
                      </button>
                    </div>
                  </div>
                </li>
              </ul>
            </div>
          </template>

          <!-- 回收站：离开生效的那批记忆，不管是自己删的还是 AI 查出来删的，
               都摆在这里，带一个标签说是谁删的。到期（默认 7 天）才会真删。
               样式上和生效中的卡片明显区分：虚线框、斜纹底、删除线、整体压暗。 -->
          <div v-if="deletedMemories.length" class="si-trash" data-deleted-memories>
            <h3 class="si-trash__title">
              <button
                class="si-memgroup__toggle"
                type="button"
                :aria-expanded="!isCollapsed('memory:deleted')"
                @click="toggleGroup('memory:deleted')"
              >
                <Trash2 :size="12" />
                {{ t('selfImprove.memory.deletedSection.title') }}
                <span class="si-memgroup__count">{{ deletedMemories.length }}</span>
                <ChevronDown
                  :size="12"
                  class="si-memgroup__chevron"
                  :class="{ 'is-collapsed': isCollapsed('memory:deleted') }"
                />
              </button>
              <span class="si-memgroup__rule" aria-hidden="true"></span>
              <button
                class="icon-btn icon-btn--danger si-memgroup__clear"
                type="button"
                :disabled="clearingDeleted"
                :title="t('selfImprove.deleted.clear')"
                :aria-label="t('selfImprove.deleted.clear')"
                data-action="clear-deleted-memory"
                @click="clearDeletedMemoryRows"
              >
                <Trash2 :size="14" />
              </button>
            </h3>
            <ul v-show="!isCollapsed('memory:deleted')" class="si-list">
              <li
                v-for="m in deletedMemories"
                :key="m.id"
                class="si-card si-card--trash si-memory"
                :data-deleted-id="m.id"
              >
                <div class="si-card__head is-static">
                  <span class="si-badge si-badge--action">{{ t(memoryKindKey(m.kind)) }}</span>
                  <span class="si-card__skill">{{ m.subject }}</span>
                  <span class="si-badge is-warn" :data-deleted-by="m.deleted_by || 'unknown'">
                    {{ t(deletedByKey(m.deleted_by)) }}
                  </span>
                </div>
                <p class="si-card__body">{{ m.content }}</p>
                <p v-if="m.deleted_reason" class="si-memory__reason">{{ m.deleted_reason }}</p>
                <div class="si-card__foot">
                  <div class="si-card__actions">
                    <button
                      class="icon-btn"
                      type="button"
                      :disabled="savingMemory"
                      :title="t('selfImprove.deleted.restore')"
                      :aria-label="t('selfImprove.deleted.restore')"
                      data-action="restore-memory"
                      @click="restoreMemoryRow(m)"
                    >
                      <RotateCcw :size="14" />
                    </button>
                    <button
                      class="icon-btn icon-btn--danger"
                      type="button"
                      :disabled="savingMemory"
                      :title="t('selfImprove.deleted.purge')"
                      :aria-label="t('selfImprove.deleted.purge')"
                      data-action="purge-memory"
                      @click="purgeMemoryRow(m)"
                    >
                      <Trash2 :size="14" />
                    </button>
                  </div>
                </div>
              </li>
            </ul>
          </div>

          <p class="si-note si-note--foot">{{ t('selfImprove.memory.privacy') }}</p>
        </section>

        <!-- ── 技能 ── -->
        <section v-else id="si-tabpanel-skill" class="si-section" role="tabpanel">
          <div class="si-membar">
            <div class="si-membar__text">
              <span class="si-membar__count">{{ t('selfImprove.skill.count', { n: skillGroups.length }) }}</span>
              <span class="si-membar__hint">{{ t('selfImprove.skill.hint') }}</span>
            </div>
            <FilterSelect
              class="si-scope-filter"
              data-role="selfimprove-skill-filter-scope"
              :model-value="skillScopeFilter"
              :options="scopeFilterOptions"
              :caption="t('common.scopeFilterLabel')"
              :all-label="t('selfImprove.filterAll')"
              all-value=""
              @update:model-value="(v) => (skillScopeFilter = String(v) as '' | 'project' | 'global')"
            />
            <div class="seg si-sort" role="group" :aria-label="t('selfImprove.sort.label')">
              <button
                v-for="opt in skillSortOptions"
                :key="opt.id"
                type="button"
                class="seg-btn"
                :class="{ active: skillSort === opt.id }"
                :aria-pressed="skillSort === opt.id"
                :data-skill-sort="opt.id"
                @click="skillSort = opt.id"
              >{{ opt.label }}</button>
            </div>
          </div>

          <EmptyState
            v-if="!skillGroups.length && !(loading && !statusLoaded)"
            :icon="Sparkles"
            :title="t('selfImprove.skill.empty')"
            :desc="t('selfImprove.skill.emptyHint')"
          />

          <template v-else>
            <div v-for="group in skillScopeGroups" :key="group.scope" class="si-memgroup" :data-skill-scope="group.scope">
              <h3 class="si-memgroup__title">
                <button
                  class="si-memgroup__toggle"
                  type="button"
                  :aria-expanded="!isCollapsed(`skill:${group.scope}`)"
                  @click="toggleGroup(`skill:${group.scope}`)"
                >
                  <component :is="group.scope === 'global' ? Globe : Folder" :size="12" />
                  {{ t(memoryScopeKey(group.scope)) }}
                  <span class="si-memgroup__count">{{ group.items.length }}</span>
                  <ChevronDown
                    :size="12"
                    class="si-memgroup__chevron"
                    :class="{ 'is-collapsed': isCollapsed(`skill:${group.scope}`) }"
                  />
                </button>
                <span class="si-memgroup__rule" aria-hidden="true"></span>
              </h3>
              <ul v-show="!isCollapsed(`skill:${group.scope}`)" class="si-list">
                <li
                  v-for="s in group.items"
                  :key="s.name"
                  class="si-card si-card--click si-skill"
                  :data-skill="s.name"
                  @click="openSkill(s)"
                >
                  <div class="si-card__head is-static">
                    <span class="si-card__skill">{{ s.name }}</span>
                  </div>
                  <p class="si-card__body">{{ s.description || '—' }}</p>
                  <div class="si-card__foot">
                    <div class="si-memory__meta">
                      <ScopeBadge
                        class="si-scope-toggle"
                        :scope="s.scope === 'global' ? 'global' : 'project'"
                        :hint="s.scope === 'global' ? t('selfImprove.skill.demoteHint') : t('selfImprove.skill.promoteHint')"
                        interactive
                        :disabled="savingSkill"
                        data-action="move-skill-scope"
                        :data-target-scope="s.scope === 'global' ? 'project' : 'global'"
                        @click.stop="toggleSkillScope(s)"
                      />
                      <span v-if="s.updatedAt">{{ formatRelativeTime(s.updatedAt) }}</span>
                    </div>
                    <div class="si-card__actions">
                      <button
                        class="icon-btn"
                        type="button"
                        :title="t('selfImprove.skill.openHint')"
                        :aria-label="t('selfImprove.skill.open')"
                        data-action="open-skill"
                        @click.stop="openSkill(s)"
                      >
                        <FileText :size="14" />
                      </button>
                      <button
                        class="icon-btn icon-btn--danger"
                        type="button"
                        :disabled="savingSkill"
                        :title="t('selfImprove.skill.delete')"
                        :aria-label="t('selfImprove.skill.delete')"
                        data-action="delete-skill"
                        @click.stop="removeSkill(s)"
                      >
                        <Trash2 :size="14" />
                      </button>
                    </div>
                  </div>
                </li>
              </ul>
            </div>
          </template>

          <!-- 回收站里的技能：和记忆那边同一套规矩——离开列表、带「谁删的」标签，
               到期（默认 7 天）才真删，期间的可以恢复。样式也和生效中的区分。 -->
          <div v-if="deletedSkills.length" class="si-trash" data-deleted-skills>
            <h3 class="si-trash__title">
              <button
                class="si-memgroup__toggle"
                type="button"
                :aria-expanded="!isCollapsed('skill:deleted')"
                @click="toggleGroup('skill:deleted')"
              >
                <Trash2 :size="12" />
                {{ t('selfImprove.skill.deletedSection.title') }}
                <span class="si-memgroup__count">{{ deletedSkills.length }}</span>
                <ChevronDown
                  :size="12"
                  class="si-memgroup__chevron"
                  :class="{ 'is-collapsed': isCollapsed('skill:deleted') }"
                />
              </button>
              <span class="si-memgroup__rule" aria-hidden="true"></span>
              <button
                class="icon-btn icon-btn--danger si-memgroup__clear"
                type="button"
                :disabled="clearingDeleted"
                :title="t('selfImprove.deleted.clear')"
                :aria-label="t('selfImprove.deleted.clear')"
                data-action="clear-deleted-skill"
                @click="clearDeletedSkillRows"
              >
                <Trash2 :size="14" />
              </button>
            </h3>
            <ul v-show="!isCollapsed('skill:deleted')" class="si-list">
              <li
                v-for="s in deletedSkills"
                :key="`${s.scope}-${s.projectId}-${s.name}`"
                class="si-card si-card--trash si-skill"
                :data-deleted-skill="s.name"
              >
                <div class="si-card__head is-static">
                  <span class="si-card__skill">{{ s.name }}</span>
                  <span class="si-badge is-warn" :data-deleted-by="s.deletedBy || 'unknown'">
                    {{ t(deletedByKey(s.deletedBy)) }}
                  </span>
                </div>
                <p class="si-card__body">{{ s.description || '—' }}</p>
                <p v-if="s.reason" class="si-memory__reason">{{ s.reason }}</p>
                <div class="si-card__foot">
                  <div class="si-card__actions">
                    <button
                      class="icon-btn"
                      type="button"
                      :disabled="savingSkill"
                      :title="t('selfImprove.deleted.restore')"
                      :aria-label="t('selfImprove.deleted.restore')"
                      data-action="restore-skill"
                      @click="restoreSkillRow(s)"
                    >
                      <RotateCcw :size="14" />
                    </button>
                    <button
                      class="icon-btn icon-btn--danger"
                      type="button"
                      :disabled="savingSkill"
                      :title="t('selfImprove.deleted.purge')"
                      :aria-label="t('selfImprove.deleted.purge')"
                      data-action="purge-skill"
                      @click="purgeSkillRow(s)"
                    >
                      <Trash2 :size="14" />
                    </button>
                  </div>
                </div>
              </li>
            </ul>
          </div>

        </section>
      </template>
    </div>

    <!-- Footer 固定在面板底部（不随 .si-body 滚动）：手动触发一次整理
         (design 10)。点下去先弹一个框让用户选这次处理多少个会话（默认是设置里
         的那个量，可以改大）；跑起来之后这个按钮变成「停止」，随时可以打断。
         结束后在按钮旁给出这次的结果（新增 N 条 / 没有新建议 / 失败原因 /
         手动停止），而不是只让「上次整理」那行悄悄变一下。 -->
    <footer class="si-footer">
      <div class="si-runbar">
        <!-- The notice comes first: the footer pushes its content to the
             trailing edge, so the primary button has to stay last. -->
        <span v-if="runNotice" class="si-runbar__notice" :class="`is-${runNotice.tone}`" data-run-notice>
          <AlertCircle v-if="runNotice.tone === 'error'" :size="12" />
          <CheckCircle2 v-else :size="12" />
          {{ runNotice.text }}
        </span>
        <button
          v-if="running"
          class="fbtn fbtn--lg fbtn-danger si-runbar__btn"
          type="button"
          :disabled="stopping || !canStopRun"
          :title="canStopRun ? t('selfImprove.run.stop') : t('selfImprove.run.stopOtherProject')"
          data-action="stop-run"
          @click="stopCurrentRun"
        >
          <Square :size="12" />
          <span class="si-runbar__label" data-run-elapsed>
            {{ stopping ? t('selfImprove.run.stopping') : `${t('selfImprove.run.stop')} ${runElapsed}` }}
          </span>
        </button>
        <button
          v-else
          class="fbtn fbtn--lg si-runbar__btn"
          type="button"
          :disabled="!statusLoaded || statusError || !status.enabled || !status.modelConfigured"
          :title="statusLoaded && !status.modelConfigured ? t('selfImprove.run.modelMissing') : ''"
          data-action="run-now"
          @click="openRunDialog"
        >
          <Play :size="13" />
          <span class="si-runbar__label">{{ t('selfImprove.run.button') }}</span>
        </button>
      </div>
    </footer>

    <!-- 手动执行的量级选择框：默认填设置里的那个量，用户可以改大一次多跑一些，
         上限就是待整理的总数。 -->
    <ModalDialog
      :open="runDialogOpen"
      :title="t('selfImprove.run.dialog.title')"
      :z-index="2600"
      @close="closeRunDialog"
    >
      <div class="si-rundlg">
        <p class="si-rundlg__desc">
          {{ runDialogDesc }}
        </p>
        <div class="si-rundlg__field">
          <label class="si-rundlg__label" for="si-run-limit">{{ t('selfImprove.run.dialog.label') }}</label>
          <input
            id="si-run-limit"
            v-model.number="runLimitDraft"
            class="si-rundlg__input"
            type="number"
            min="1"
            :max="maxLimit"
            step="1"
            data-run-limit-input
          />
          <span class="si-rundlg__unit">{{ t('selfImprove.run.dialog.unit') }}</span>
        </div>
        <div class="si-rundlg__quick">
          <button
            v-for="opt in quickLimits"
            :key="opt"
            type="button"
            class="fbtn"
            :class="{ 'fbtn-primary': runLimitDraft === opt }"
            @click="runLimitDraft = opt"
          >{{ opt === maxLimit ? t('selfImprove.run.dialog.all', { n: opt }) : opt }}</button>
        </div>
        <p class="si-rundlg__estimate" data-run-estimate>{{ estimateText }}</p>
      </div>
      <template #footer>
        <button class="fbtn fbtn--lg" type="button" @click="closeRunDialog">{{ t('common.cancel') }}</button>
        <button
          class="fbtn fbtn--lg fbtn-primary"
          type="button"
          :disabled="!runLimitValid"
          data-action="confirm-run"
          @click="confirmRun"
        >{{ t('selfImprove.run.dialog.start') }}</button>
      </template>
    </ModalDialog>

  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Lightbulb, CheckCircle2, Trash2,
  Folder, Globe, AlertCircle,
  Brain, Play, Pencil, Sparkles, RotateCcw, ChevronDown, Square, FileText, Pin, PinOff,
} from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
// 卡片行里的按钮用共享的 .fbtn 药丸（不只弹窗页脚用），样式表要自己导入。
import '@/assets/modal-footer-btn.css'
import LastRunLine from './LastRunLine.vue'
import WorkProgress from './WorkProgress.vue'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { useDataRefresh } from '@/composables/useDataRevision'
import { openFilePath } from '@/composables/useFilePathAnnotation'
import { store } from '@/stores/app'
import { appLog } from '@/utils/appLog'
import { formatRelativeTime } from '@/utils/format'
import {
  deleteMemory,
  fetchDeletedSkills,
  fetchMemories,
  fetchSkills,
  deleteSkill,
  clearDeletedMemory,
  clearDeletedSkills,
  purgeDeletedMemory,
  purgeDeletedSkill,
  restoreDeletedSkill,
  restoreMemory,
  moveMemoryScope,
  setMemoryPinned,
  moveSkillScope,
  fetchStatusStrict,
  runNow,
  stopRun,
  setSelfImproveProjectRoot,
  updateMemory,
  useMemoryInjectSize,
  useSelfImprove,
} from '@/plugins/selfimprove/store'
import type {
  DeletedSkill,
  ManagedSkill,
  MemoryEntry,
  RunNowResult,
} from '@/plugins/selfimprove/types'
import { isLiveMemory } from '@/plugins/selfimprove/types'
import {
  groupMemories,
  sortMemories,
  sortSkills,
  deletedByKey,
  isStale,
  memoryKindKey,
  memoryScopeKey,
  type PanelTab,
  type SortMode,
} from '@/plugins/selfimprove/helpers'

const props = defineProps<{ active?: boolean }>()
const emit = defineEmits<{ 'open-settings': [] }>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const { status, statusLoaded, running } = useSelfImprove()
const memoryInjectSize = useMemoryInjectSize()
const TAG = 'SelfImprove'

const activeTab = ref<PanelTab>('memory')
const loading = ref(false)
const loadError = ref('')
/** Status could not be read: the panel says so instead of "not enabled". */
const statusError = ref(false)

/**
 * 折叠的分组（键是 `tab:scope`，记忆和技能各自记，互不影响）。
 *
 * 面板只在内存里记这两个状态，**不落盘**：这是「看列表时的临时整理」，
 * 不该在下次打开时变成一个静默记住的偏好。默认全部展开——第一次进来
 * 的人要能看见所有内容，而不是先看到四个折叠起来的标题。
 */
const collapsedGroups = ref<Record<string, boolean>>({})

function toggleGroup(key: string): void {
  collapsedGroups.value = { ...collapsedGroups.value, [key]: !collapsedGroups.value[key] }
}

function isCollapsed(key: string): boolean {
  return !!collapsedGroups.value[key]
}

// The two lists the panel still shows: what is injected (记忆) and what the
// loop may edit (技能). There is no review queue any more — the learning agent
// writes as it goes — so there is nothing to list "pending".
const skillList = ref<ManagedSkill[]>([])
/** Skills already deleted but still inside their retention window. */
const deletedSkills = ref<DeletedSkill[]>([])
const memoryRaw = ref<MemoryEntry[]>([])

// ── Manual run ─────────────────────────────────────────────────────────────
const runElapsed = ref('')
const runNotice = ref<{ text: string; tone: 'ok' | 'error' } | null>(null)
let runTicker: ReturnType<typeof setInterval> | null = null
/** 正在等停止请求回来（按钮上显示「正在停止…」并禁用）。 */
const stopping = ref(false)
/** 手动执行的量级弹框。 */
const runDialogOpen = ref(false)
const runLimitDraft = ref(20)

/** 正在跑的这一轮（total 为 0 的「跑着」等于没进度可讲）。 */
const progressPass = computed(() => {
  const p = status.value.progress
  return p && p.total > 0 ? p : null
})

/** 待整理的总数：弹框的上限，也是「全部」那个快捷项的数字。 */
const pendingCount = computed(() => Math.max(0, status.value.pending ?? 0))
/**
 * 服务端是否真的读到了这个计数。读不到时 `pending` 就是 0 —— 那不代表
 * 「没有待整理」，只代表「不知道」，不能拿它当门把用户挡回去。
 */
const countsKnown = computed(() => status.value.countsKnown === true)
/** 默认量级 = 设置里的「每轮最多处理几个」。服务端没给时退回 20（后端默认）。 */
const defaultLimit = computed(() => {
  const n = status.value.maxSessions
  return typeof n === 'number' && n > 0 ? n : 20
})
/**
 * 弹框输入的上限：待整理总数。计数未知时不设上限（按一个宽松的数放开，
 * 真正的判断交给服务端的 ListPending —— 它知道得比这里清楚）。
 */
const maxLimit = computed(() => (countsKnown.value ? Math.max(1, pendingCount.value) : 1000))
/** 弹框里默认填的数字：设置里的量，但不超过待整理总数。 */
const initialLimit = computed(() => Math.min(defaultLimit.value, maxLimit.value))
const runLimitValid = computed(() => {
  const n = Number(runLimitDraft.value)
  return Number.isFinite(n) && n >= 1 && n <= maxLimit.value
})
/** 快捷选项：设置里的默认量、常用的两档、以及「全部」。去重并过滤掉超过上限的。 */
const quickLimits = computed(() => {
  const max = maxLimit.value
  const out = new Set<number>()
  const def = defaultLimit.value
  if (def >= 1 && def <= max) out.add(def)
  for (const n of [50, 100]) if (n <= max && n !== def) out.add(n)
  out.add(max)
  return [...out].sort((a, b) => a - b)
})
/**
 * 这个项目能不能停掉正在跑的那一轮（服务端算的）。运行标志是全进程一个：
 * 定时那趟或别的项目的手动轮次也会让本面板显示「停止」，但停掉的是别人的
 * 活——这种时候按钮禁用并说明原因。
 *
 * 服务端现在总是返回这个字段（`false` 是有效答案），所以只认 `true`。
 */
const canStopRun = computed(() => status.value.canStop === true)

const estimateText = computed(() => {
  const n = Number(runLimitDraft.value) || 0
  if (n <= 0) return ''
  // 上次那一轮每个会话平均多久（毫秒）；没有上一次就按 8 秒估。
  const run = status.value.lastRun
  const perSession = run?.durationMs && run?.sessions
    ? run.durationMs / run.sessions
    : 8000
  const minutes = Math.round((n * perSession) / 60_000)
  return minutes < 1
    ? t('selfImprove.run.dialog.estimateShort', { n })
    : t('selfImprove.run.dialog.estimate', { n, m: minutes })
})

/**
 * 弹框顶部那句：说的默认值必须和输入框里预填的那个数一致（待整理只有 10
 * 个、设置里是 20 时，不能一边说「默认 20」一边填 10）。计数读不到时干脆
 * 不说数字，免得把「不知道」说成一个具体的量。
 */
const runDialogDesc = computed(() => {
  if (!countsKnown.value) return t('selfImprove.run.dialog.descUnknown')
  const n = initialLimit.value
  const head = t('selfImprove.run.dialog.desc', { pending: pendingCount.value, n })
  // 被待整理总数压小了：补一句为什么填的不是设置里的那个数。
  if (n < defaultLimit.value) {
    return `${head} ${t('selfImprove.run.dialog.capped', { pending: pendingCount.value, n })}`
  }
  return head
})

// ── Memory tab ─────────────────────────────────────────────────────────────
const editingMemory = ref('')
const editDraft = ref('')
const savingMemory = ref(false)
/** 正在清空回收站（记忆和技能共用这一个忙碌标记） */
const clearingDeleted = ref(false)

/**
 * 排序方式：默认（服务端给的顺序）⇄ 最近添加 / 最近改动。
 *
 * 只记在面板内存里，不落盘——和分组折叠一样，是「看列表时的临时整理」，
 * 不该在下次打开时变成一个静默记住的偏好。两个页签各记各的。
 */
const memorySort = ref<SortMode>('default')
const skillSort = ref<SortMode>('default')
/** 作用域筛选：'' = 不限，project / global。两个页签各记各的。 */
const memoryScopeFilter = ref<'' | 'project' | 'global'>('')
const skillScopeFilter = ref<'' | 'project' | 'global'>('')
const scopeFilterOptions = computed(() => [
  { value: 'project', label: t('common.scopeProject') },
  { value: 'global', label: t('common.scopeGlobal') },
])
// 记忆按新建时间排（「最近添加」），技能只有文件改动时间（「最近改动」）——
// 一个技能新建、被整理改过、被手改过都会往前排，所以那一侧叫「最近改动」。
const memorySortOptions = computed(() => [
  { id: 'default' as const, label: t('selfImprove.sort.default') },
  { id: 'recent' as const, label: t('selfImprove.sort.recent') },
])
const skillSortOptions = computed(() => [
  { id: 'default' as const, label: t('selfImprove.sort.default') },
  { id: 'recent' as const, label: t('selfImprove.sort.recentSkill') },
])

/** The memory tab shows what is injected; archived/merged rows stay stored but hidden. */
const liveMemories = computed(() => memoryRaw.value.filter(isLiveMemory))
/**
 * Deleted memories: everything that left injection, whoever deleted it. The
 * row says who (this file's label) and, for an AI deletion, why.
 */
const deletedMemories = computed(() =>
  memoryRaw.value.filter((e) => !!e.archived_at),
)
const memoryGroups = computed(() => {
  const g = groupMemories(sortMemories(liveMemories.value, memorySort.value))
  return [
    ...(g.global.length && memoryScopeFilter.value !== 'project' ? [{ scope: 'global' as const, items: g.global }] : []),
    ...(g.project.length && memoryScopeFilter.value !== 'global' ? [{ scope: 'project' as const, items: g.project }] : []),
  ]
})
const memoryList = computed(() => liveMemories.value)

/**
 * 数量的拆分：「共 N 条」旁边补一句「全局 g 条 · 本项目 p 条」。
 * 项目切换后总数和列表永远对得上（全局的在哪都看得见，本项目的只在这个
 * 项目显示），这句话把两个数字说清楚，消除「明明显示有 67 条却看不到」的
 * 割裂感。只有全局真的有条目时才显示拆分，否则就是一句废话。
 */
const memorySplit = computed(() => {
  const g = liveMemories.value.filter((m) => m.scope === 'global').length
  if (g === 0) return ''
  return t('selfImprove.memory.split', { g, p: liveMemories.value.length - g })
})

/**
 * 注入后的占用大小：服务端按真正拼进提示词的那段文本算好（字数 + 估算 token），
 * 面板只负责显示。没有字数上限了，这一行让用户看到记忆每轮到底占多少。
 */
const memoryInjectSizeText = computed(() =>
  t('selfImprove.memory.injectSize', {
    chars: memoryInjectSize.value.chars,
    tokens: memoryInjectSize.value.tokens,
  }),
)



// 技能历史现在是弹窗（和记忆那边的历史弹窗对等）；面板只留「打开哪个技能」。

// 两个胶囊：记忆 / 技能。原来是五个（待审 / 已同意 / 已拒绝 / 记忆 / 技能），
// 那条审核队列没了——学习专家边读边写，没有「待审」可言——所以这里只剩两个
// （设计 2026-12-15 §6）。
const tabs = computed<{ id: PanelTab; label: string }[]>(() => [
  // Same source as `si-membar__count` below the tabs: archived / merged entries
  // stay in `memoryRaw` (the API returns them all) but are not injected, so
  // counting the raw list showed 「记忆 8」 on a tab whose own header said
  // 「共 0 条生效中的记忆」.
  { id: 'memory', label: t('selfImprove.tab.memory', { n: memoryList.value.length }) },
  { id: 'skill', label: t('selfImprove.tab.skill', { n: skillList.value.length }) },
])


/**
 * The 技能 tab lists the managed skills (the same set the memory tab lists
 * memories for), grouped by scope the same way the memory tab groups entries:
 * 「全局」 and 「本项目」 each get their own heading with a count.
 */
const skillGroups = computed<ManagedSkill[]>(() => skillList.value)
const skillScopeGroups = computed(() => {
  const ordered = sortSkills(skillList.value, skillSort.value)
  const g = {
    global: ordered.filter((s) => s.scope === 'global'),
    project: ordered.filter((s) => s.scope !== 'global'),
  }
  return [
    ...(g.global.length && skillScopeFilter.value !== 'project' ? [{ scope: 'global' as const, items: g.global }] : []),
    ...(g.project.length && skillScopeFilter.value !== 'global' ? [{ scope: 'project' as const, items: g.project }] : []),
  ]
})

// ── 技能：打开 / 删除 ─────────────────────────────────────────
// 技能是一个 markdown 文件（内容多、有步骤），不做内联编辑：点卡片或「打开」
// 直接把 SKILL.md 交给文件查看器（markdown 预览），在文件里改。
const savingSkill = ref(false)

function openSkill(s: ManagedSkill): void {
  if (!s.path) return
  void openFilePath(s.path, undefined, undefined, 'selfimprove')
}

/**
 * 切换作用域胶囊（技能卡上的那枚，和记忆卡同一个规矩）。
 *
 * 方向由技能现在的作用域决定：项目级 → 全局级，全局级 → 项目级。技能目录整个搬过去，
 * 目标作用域已有同名技能时服务端 409 拒绝，不覆盖。
 */
async function toggleSkillScope(s: ManagedSkill): Promise<void> {
  const target = s.scope === 'global' ? 'project' : 'global'
  if (target === 'project' && !store.state.projectRoot) {
    toast.show(t('selfImprove.skill.demoteNoProject'), { type: 'error' })
    return
  }
  savingSkill.value = true
  try {
    await moveSkillScope(s.name, target)
    toast.show(
      t(target === 'global' ? 'selfImprove.skill.promoted' : 'selfImprove.skill.demoted'),
      { icon: 'success', type: 'success' },
    )
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'move skill scope failed', e)
    const base = t(target === 'global' ? 'selfImprove.skill.promoteFailed' : 'selfImprove.skill.demoteFailed')
    const detail = e instanceof Error ? e.message.trim() : ''
    toast.show(detail ? t('selfImprove.skill.withDetail', { base, detail }) : base, { type: 'error' })
  } finally {
    savingSkill.value = false
  }
}

async function removeSkill(s: ManagedSkill): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.skill.deleteConfirm', { name: s.name }), {
    title: t('selfImprove.skill.delete'),
    confirmText: t('selfImprove.skill.delete'),
    dangerous: true,
  })
  if (!ok) return
  savingSkill.value = true
  try {
    await deleteSkill(s.name)
    toast.show(t('selfImprove.skill.deleted'), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'skill delete failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingSkill.value = false
  }
}

/** Bring a deleted skill back, while its retention window is still open. */
async function restoreSkillRow(s: DeletedSkill): Promise<void> {
  savingSkill.value = true
  try {
    await restoreDeletedSkill(s.name)
    toast.show(t('selfImprove.deleted.restored'), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'restore skill failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingSkill.value = false
  }
}

/**
 * 彻底删掉回收站里的一个技能（卡片上的删除图标）。
 *
 * 和「清空」不同，这只删这一条；和「删除技能」也不同，那个只是移进回收站。
 * 不可恢复，所以先二次确认，并把名字说清楚——用户要知道自己删的是哪个。
 */
async function purgeSkillRow(s: DeletedSkill): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.deleted.purgeSkillConfirm', { name: s.name }), {
    title: t('selfImprove.deleted.purge'),
    confirmText: t('selfImprove.deleted.purge'),
    dangerous: true,
  })
  if (!ok) return
  savingSkill.value = true
  try {
    await purgeDeletedSkill(s.name)
    toast.show(t('selfImprove.deleted.purged'), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'purge skill failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingSkill.value = false
  }
}

/** 清空回收站里的全部记忆——不用等保留期，立刻扔掉。 */
async function clearDeletedMemoryRows(): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.deleted.clearConfirm'), {
    title: t('selfImprove.deleted.clear'),
    confirmText: t('selfImprove.deleted.clear'),
    dangerous: true,
  })
  if (!ok) return
  clearingDeleted.value = true
  try {
    await clearDeletedMemory()
    toast.show(t('selfImprove.deleted.cleared'), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'clear deleted memory failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    clearingDeleted.value = false
  }
}

/** 清空回收站里的全部技能。 */
async function clearDeletedSkillRows(): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.deleted.clearConfirm'), {
    title: t('selfImprove.deleted.clear'),
    confirmText: t('selfImprove.deleted.clear'),
    dangerous: true,
  })
  if (!ok) return
  clearingDeleted.value = true
  try {
    await clearDeletedSkills()
    toast.show(t('selfImprove.deleted.cleared'), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'clear deleted skills failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    clearingDeleted.value = false
  }
}

/** Bring a deleted memory back, while its retention window is still open. */
async function restoreMemoryRow(m: MemoryEntry): Promise<void> {
  savingMemory.value = true
  try {
    await restoreMemory(m.id)
    toast.show(t('selfImprove.deleted.restored'), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'restore memory failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingMemory.value = false
  }
}

/**
 * 彻底删掉回收站里的一条记忆（卡片上的删除图标）。
 *
 * 不可恢复：和「删除记忆」不同（那是归档、保留期内能恢复），这条直接扔掉。
 * 先二次确认，确认文案带上主题——用户要知道自己删的是哪一条。
 */
async function purgeMemoryRow(m: MemoryEntry): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.deleted.purgeMemoryConfirm', { subject: m.subject }), {
    title: t('selfImprove.deleted.purge'),
    confirmText: t('selfImprove.deleted.purge'),
    dangerous: true,
  })
  if (!ok) return
  savingMemory.value = true
  try {
    await purgeDeletedMemory(m.id)
    toast.show(t('selfImprove.deleted.purged'), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'purge memory failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingMemory.value = false
  }
}

/**
 * 切换作用域胶囊（卡片上的那枚）。
 *
 * 方向由条目现在的作用域决定：项目级 → 全局级，全局级 → 项目级。目标作用域里
 * 已有同主题的记忆、或目标已满，服务端会 409 拒绝——那不是「失败」这种
 * 模糊说法，而是要说清楚为什么没动。
 */
async function toggleMemoryScope(m: MemoryEntry): Promise<void> {
  const target = m.scope === 'global' ? 'project' : 'global'
  if (target === 'project' && !store.state.projectRoot) {
    toast.show(t('selfImprove.memory.demoteNoProject'), { type: 'error' })
    return
  }
  savingMemory.value = true
  try {
    await moveMemoryScope(m.id, target)
    toast.show(
      t(target === 'global' ? 'selfImprove.memory.promoted' : 'selfImprove.memory.demoted'),
      { icon: 'success', type: 'success' },
    )
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'move memory scope failed', e)
    // 服务端那句是有信息量的（「记忆已满（20 条）：请先归档「X」再应用」/
    // 「目标作用域里已有一条同主题的记忆」）——用户要知道该先删哪条。
    // 自己的 i18n 当主句（语言跟着界面走），服务端那句作为细节带上。
    const base = t(target === 'global' ? 'selfImprove.memory.promoteFailed' : 'selfImprove.memory.demoteFailed')
    const detail = e instanceof Error ? e.message.trim() : ''
    toast.show(detail ? t('selfImprove.memory.withDetail', { base, detail }) : base, { type: 'error' })
  } finally {
    savingMemory.value = false
  }
}

/**
 * Fetch one status + all four lists. `silent` keeps the skeleton out of a
 * background refresh (the panel polls status, but a list refresh should not
 * blank the pane the user is reading).
 */
let loadSeq = 0

async function loadAll(silent = false): Promise<void> {
  const seq = ++loadSeq
  if (!silent) loading.value = true
  loadError.value = ''
  try {
    if (!statusLoaded.value) {
      const read = await fetchStatusStrict()
      if (seq !== loadSeq) return
      statusError.value = !read.ok
    }
    const [m, sk, ds] = await Promise.all([fetchMemories(), fetchSkills(), fetchDeletedSkills()])
    // A newer load (project switch, refresh) started while this was in
    // flight: its answer is the current one — drop this stale response.
    if (seq !== loadSeq) return
    memoryRaw.value = m
    skillList.value = sk
    deletedSkills.value = ds
    reconcileEdits()
  } catch (e) {
    if (seq !== loadSeq) return
    appLog.w(TAG, 'load failed', e)
    loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

/**
 * A refresh can remove the row being edited (renamed/deleted elsewhere). If
 * the item is still there, keep the draft; if it is gone, end the edit so the
 * draft does not vanish silently.
 */
function reconcileEdits(): void {
  if (editingMemory.value && !memoryRaw.value.some((m) => m.id === editingMemory.value)) {
    cancelEditMemory()
    toast.show(t('selfImprove.editTargetGone'), { type: 'warning' })
  }
}

function refreshAll(): void {
  void loadAll()
}

function openSettings(): void {
  emit('open-settings')
}

// ── Manual run ─────────────────────────────────────────────────────────────

/**
 * 「现在处理一遍」→ 先弹框选这次处理多少（默认是设置里的量，可以改大），
 * 确认后才真正开始。
 */
function openRunDialog(): void {
  if (running.value) return
  // 只有「确实读到了计数、且真的是 0」才说没有待整理的会话。计数读不到时
  // 不要拿 0 当答案——那是把一次读失败说成「没什么可做的」，交给服务端判断。
  if (countsKnown.value && pendingCount.value <= 0) {
    runNotice.value = { tone: 'ok', text: t('selfImprove.run.dialog.noPending') }
    return
  }
  runLimitDraft.value = initialLimit.value
  runDialogOpen.value = true
  // 弹框打开后把焦点放到数字输入框：键盘用户不用先 Tab 才能改量级。
  // ModalDialog 自己在 watch(open) 里也排了一个 nextTick（把焦点放到遮罩上），
  // 同一个 tick 里谁后注册谁生效——所以这里再延一拍，保证排在它后面。
  void nextTick(() => {
    setTimeout(() => {
      const el = document.getElementById('si-run-limit') as HTMLInputElement | null
      el?.focus()
      el?.select()
    }, 0)
  })
}

function closeRunDialog(): void {
  runDialogOpen.value = false
}

/** 弹框里点了「开始整理」。 */
function confirmRun(): void {
  if (!runLimitValid.value) return
  const limit = Math.max(1, Math.trunc(Number(runLimitDraft.value)))
  closeRunDialog()
  void startRun(limit)
}

/**
 * 真正开始一轮。`limit` 是弹框里选的量；store 立刻把 `running` 翻成 true，
 * 底部按钮随之变成「停止」。结束时给出这一轮的结果——失败要说原因，
 * 手动停止要说明「剩下的留到下次」，不能和「没有新建议」混在一起。
 */
async function startRun(limit: number): Promise<void> {
  if (running.value) return
  runNotice.value = null
  // 秒表由下面那个 `watch(running)` 负责起停：store 在请求发出前就把
  // `running` 翻成 true，这里再调一次会跟 watch 抢同一个定时器。
  try {
    const result: RunNowResult = await runNow(limit)
    const run = result.run
    if (run.status === 'failed') {
      runNotice.value = {
        tone: 'error',
        text: t('selfImprove.run.failed', { error: run.error || t('selfImprove.lastRun.unknownError') }),
      }
    } else if (run.stopped) {
      runNotice.value = { tone: 'ok', text: t('selfImprove.run.stopped') }
    } else if (result.added > 0) {
      runNotice.value = { tone: 'ok', text: t('selfImprove.run.added', { n: result.added }) }
    } else {
      runNotice.value = { tone: 'ok', text: t('selfImprove.run.none') }
    }
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'manual run failed', e)
    runNotice.value = {
      tone: 'error',
      text: t('selfImprove.run.failed', { error: e instanceof Error ? e.message : String(e) }),
    }
  }
}

/**
 * 底部那个「停止」：请服务端取消这一轮。已经处理完的会话保留进度，剩下的
 * 留到下一轮。请求本身失败时也要把「没停下来」说出来——不能让用户以为
 * 点了就停了。
 */
async function stopCurrentRun(): Promise<void> {
  if (!running.value || stopping.value) return
  stopping.value = true
  try {
    const r = await stopRun()
    if (!r.stopped) {
      // 服务端说「没停到任何一轮」= 点的时候那一轮已经自己结束了。这时说
      // 「已停止，剩下的留到下次」是反过来的话：没有「剩下的」，那一轮
      // 是跑完的。只说这一轮已经结束，结果交给「上次整理」那行。
      runNotice.value = { tone: 'ok', text: t('selfImprove.run.alreadyFinished') }
    }
  } catch (e) {
    appLog.w(TAG, 'stop run failed', e)
    runNotice.value = {
      tone: 'error',
      text: t('selfImprove.run.failed', { error: e instanceof Error ? e.message : String(e) }),
    }
  } finally {
    stopping.value = false
  }
}

/**
 * 秒表。`startedAt` 是服务端给的这一轮开始时刻（`progress.startedAt`）——
 * 面板中途打开或刷新时用它接上真实已跑时长，而不是从 0:00 重新数。
 * 没给（刚点下去那一刻还没拿到 status）就从现在开始数。
 */
function startTicker(startedAt?: string | number): void {
  const parsed = typeof startedAt === 'number'
    ? startedAt
    : startedAt ? Date.parse(startedAt) : NaN
  const t0 = Number.isFinite(parsed) && parsed > 0 ? Math.min(parsed, Date.now()) : Date.now()
  const tick = (): void => {
    const sec = Math.max(0, Math.floor((Date.now() - t0) / 1000))
    runElapsed.value = `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`
  }
  tick()
  stopTicker()
  runTicker = setInterval(tick, 500)
}

function stopTicker(): void {
  if (runTicker !== null) {
    clearInterval(runTicker)
    runTicker = null
  }
}

/**
 * 只要 `running` 是 true 就一定有秒表在走：定时那趟在跑、或者面板是中途
 * 打开的，都不经过 `startRun()`，所以在这里兜底（否则按钮上会是空的
 * 「停止 」）。停了就收掉定时器，并把最后那次读数留着。
 */
watch(
  running,
  (on) => {
    if (!on) {
      stopTicker()
      return
    }
    startTicker(status.value.progress?.startedAt ?? undefined)
  },
  { immediate: true },
)

// ── Memory tab ─────────────────────────────────────────────────────────────

function startEditMemory(m: MemoryEntry): void {
  editingMemory.value = m.id
  editDraft.value = m.content
}

/** 点整张卡片也能进编辑（正在编辑时不再重置草稿）。 */
function beginEditMemory(m: MemoryEntry): void {
  if (editingMemory.value === m.id) return
  startEditMemory(m)
}

function cancelEditMemory(): void {
  editingMemory.value = ''
  editDraft.value = ''
}

async function saveMemory(m: MemoryEntry): Promise<void> {
  const content = editDraft.value.trim()
  if (!content || content === m.content) return
  savingMemory.value = true
  try {
    await updateMemory(m.id, { content })
    toast.show(t('selfImprove.memory.saved'), { icon: 'success', type: 'success' })
    cancelEditMemory()
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'update memory failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingMemory.value = false
  }
}

/**
 * 钉住 / 取消钉住一条记忆。钉住后 AI 整理不能删它、不能改它的内容；
 * 用户自己仍然可以改内容、删除或取消钉住。
 */
async function toggleMemoryPinned(m: MemoryEntry): Promise<void> {
  savingMemory.value = true
  try {
    await setMemoryPinned(m.id, !m.pinned)
    toast.show(m.pinned ? t('selfImprove.memory.unpinned') : t('selfImprove.memory.pinnedToast'), {
      icon: 'success', type: 'success',
    })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'toggle memory pin failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingMemory.value = false
  }
}

/** Delete is an archive and the confirmation says so (design 8.6). */
async function removeMemory(m: MemoryEntry): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.memory.deleteConfirm', { subject: m.subject }), {
    title: t('selfImprove.memory.delete'),
    confirmText: t('selfImprove.memory.delete'),
    dangerous: true,
  })
  if (!ok) return
  savingMemory.value = true
  try {
    await deleteMemory(m.id)
    toast.show(t('selfImprove.memory.deleted'), { icon: 'success', type: 'success' })
    if (editingMemory.value === m.id) cancelEditMemory()
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'delete memory failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    savingMemory.value = false
  }
}


// ── Lifecycle ──────────────────────────────────────────────────────────────

// The active project root scopes every request (`project_path=`), and tells
// the store to re-poll the badge when the project changes.
function syncProject(): void {
  setSelfImproveProjectRoot(store.state.projectRoot || '')
}

function loadForCurrent(): void {
  syncProject()
  void loadAll()
}

watch(
  () => props.active,
  (now) => {
    if (now) loadForCurrent()
  },
  { immediate: true },
)

// A project switch while the panel is open re-scopes the lists.
watch(
  () => store.state.projectRoot,
  () => {
    if (props.active !== false) loadForCurrent()
  },
)

// "总结经验" in the chat Action Bar turns one conversation into queue records
// on the server. The panel holds its own copies of the four lists, so without
// this it keeps showing the queue it read before the click — and the freshly
// added pending suggestion is exactly what the user came here to look at.
//
// Only while the panel is on screen: a refetch nobody can see is wasted, and
// the `active` watch above already covers re-entry (it reloads on the way in).
useDataRefresh(['selfimprove'], () => {
  if (props.active === false) return
  void loadAll(true)
})

onMounted(() => {
  if (props.active === undefined) loadForCurrent()
})

onBeforeUnmount(stopTicker)
</script>

<style scoped>
.si-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

/* Header row — unified with the task / notifications panel headers. */
.list-header {
  display: flex;
  align-items: center;
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
  gap: var(--space-3);
}

.si-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  /* The panel header's title tier — same as every other panel header
     (.kb-title / .share-breadcrumb / .forge-header-title / .settings-page__title).
     Without this it inherited body's --font-size-xl and read as a heading
     competing with the page title. */
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  white-space: nowrap;
}

/* Takes the room the breadcrumb leaves, so its buttons sit on the trailing
   edge (same arrangement as TaskListPage's .list-header-actions). */
.si-header-actions {
  flex: 1 1 auto;
}

/* 本轮整理进度（正文里、两个页签上面那行）：只在跑着时出现。 */
.si-passline {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: 0;
  padding: 0 var(--space-1);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}

.si-passline__dot {
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--accent-color);
  flex-shrink: 0;
  animation: si-passline-breathe 1.2s ease-in-out infinite;
}

@keyframes si-passline-breathe {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

@media (prefers-reduced-motion: reduce) {
  .si-passline__dot { animation: none; opacity: 1; }
}

.si-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-3) var(--space-4) var(--space-6);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.si-skeleton {
  /* 真实卡片（.si-card__head）左右内边距 --space-4（8dp），外层的横向留白
     不能叠加，否则骨架比真实内容多缩进 4dp。 */
  padding: var(--space-2) 0;
}

/* ── Banners ─────────────────────────────────────────────── */
.si-banner {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.si-banner.is-error {
  border-color: color-mix(in srgb, var(--color-red) 45%, transparent);
  background: color-mix(in srgb, var(--color-red) 10%, transparent);
  color: var(--color-red);
}

.si-banner__text {
  flex: 1;
  min-width: 0;
}

.si-banner__action {
  flex-shrink: 0;
}

/* ── Segmented capsules ──────────────────────────────────── */
.si-tabs {
  display: flex;
}

.si-seg {
  width: 100%;
}

.si-seg .seg-btn {
  flex: 1 1 0;
  min-width: 0;
}

/* ── List / cards ────────────────────────────────────────── */
.si-section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.si-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.si-card {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  overflow: hidden;
  transition: border-color var(--duration-base) ease, box-shadow var(--duration-base) ease;
}

/* The resting card is separated by a hairline border only — a shadow on every
   row turns a list of 20 into a stack of tiles. Hover is where depth appears,
   the same recipe TaskListPage's `.task-item` uses. */
@media (hover: hover) {
  .si-card:hover {
    border-color: color-mix(in srgb, var(--accent-color) 40%, var(--border-color));
    box-shadow: var(--shadow-sm);
  }
}

.si-card.is-open {
  border-color: var(--accent-color);
}

.si-card__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  cursor: pointer;
  min-height: calc(40 * var(--dp));
}

.si-card__head.is-static {
  cursor: default;
  flex-wrap: wrap;
  padding-bottom: var(--space-2);
}

/* The whole card is the edit target on the two live lists, so the head must
   read as clickable again — `.is-static` above dropped the pointer. */
.si-card--click {
  cursor: pointer;
}

.si-card--click .si-card__head.is-static {
  cursor: pointer;
}

.si-card__skill {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

/* The entry's sentence: it was squeezed into the one-line `.si-card__brief`
   next to the subject, so every memory on screen read as an ellipsis. It is
   the thing the user came to read — give it the body slot and let it wrap. */
.si-card__body {
  margin: 0;
  padding: 0 var(--space-4) var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: var(--line-height-normal);
  overflow-wrap: anywhere;
}

/* 行内操作一律靠右对齐：同一列卡片上，编辑/删除/恢复落在同一条竖线上，
   不会一张在左一张在右。编辑框里的保存/取消同理——表单按钮靠右是惯例。 */
.si-card__actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-3);
  margin-top: var(--space-3);
  padding: 0 var(--space-4) var(--space-3);
}

/* Inside the inline editor the box already has its own 8dp inset, so the
   action row must not indent a second time — the buttons would sit 8dp deeper
   than the textarea right above them. */
.si-memory__edit .si-card__actions {
  padding: 0;
}

/* Footer row: 通栏细线隔开（和待办卡 / 工作流卡同一配方），线上面是内容，
   线下面是元信息（作用域胶囊 + 时间等）靠左、纯图标操作按钮靠右。 */
.si-card__foot {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-4);
  border-top: 1px solid var(--border-color);
}

.si-card__foot .si-memory__meta {
  flex: 1;
  min-width: 0;
  padding: 0;
  align-items: center;
}

/* 作用域胶囊和右边的元信息文字之间多留一点空：同一个 gap（2dp）是给
   文字之间的「·」用的，贴在胶囊上太挤（待办卡那边是 8dp）。 */
.si-card__foot .si-memory__meta .si-scope-toggle {
  margin-right: var(--space-3);
}

.si-card__foot .si-card__actions {
  margin-top: 0;
  margin-left: auto;
  padding: 0;
  gap: var(--space-1);
  flex-shrink: 0;
  flex-wrap: nowrap;
}

/* 行内操作按钮用全站共享的 `.icon-btn`（web/css/components.css）：无边框无底色
   的 24dp 方形图标按钮，悬停才出淡底，破坏性加 `.icon-btn--danger`——和待办卡、
   工作流卡同一套按钮语言。作用域切换仍是共享的 ScopeBadge 胶囊（改的是作用域，
   比编辑删除重一档）。 */

/* ── Badges ──────────────────────────────────────────────── */
.si-badge {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1.5;
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  white-space: nowrap;
}

.si-badge.is-warn {
  background: color-mix(in srgb, var(--color-yellow) 16%, transparent);
  color: var(--color-yellow);
}

/* 徽标：类型（偏好 / 事实 / 环境）。它和「久未确认」原来长得一模一样（都是
   中性灰药丸），两种含义在屏幕上分不出来。给它一层主题色淡底做区分，但
   **文字仍用中性色**——15 套主题里主题色作正文色对比度不足 4.5:1，徽标
   里的字也要能读。 */
.si-badge--action {
  background: color-mix(in srgb, var(--accent-color) 16%, transparent);
  color: var(--text-secondary);
}

/* 「已钉住」徽标：和类型徽标同一个形状，用主题色淡底 + 主题色文字区分出来。 */
.si-badge--pinned {
  background: color-mix(in srgb, var(--accent-color) 16%, transparent);
  color: var(--accent-color);
}

/* 图钉按钮：钉住时点亮成主题色，一眼看出这条被 AI 钉住保护了。 */
.si-memory__pin.is-on {
  color: var(--accent-color);
}

.si-note {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.5;
}

.si-note--foot {
  margin-top: var(--space-2);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color);
}

/* ── Manual run ──────────────────────────────────────────── */
/* Footer: pinned under the scrolling body. Same recipe as the task form's
   `.form-footer` (TaskFormPage): --bg-primary surface with a top divider,
   space-3/space-4 padding, contents pushed to the trailing edge and allowed to
   scroll sideways rather than wrap when the panel gets narrow. */
.si-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  background: var(--bg-primary, #ffffff);
  border-top: 1px solid var(--border-color, #e5e5e5);
  flex-shrink: 0;
  overflow-x: auto;
  overflow-y: hidden;
}

/* The runbar IS the footer's content: one row, no wrapping of its own (the
   footer scrolls instead), and the notice sits BEFORE the button's own flow so
   the primary action stays flush against the trailing edge. */
.si-runbar {
  display: flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: var(--space-2);
  flex-shrink: 0;
}

.si-runbar__btn {
  flex-shrink: 0;
}

/* The stopwatch must not make the button jump every second. */
.si-runbar__label {
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.si-runbar__notice {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  overflow-wrap: anywhere;
}

.si-runbar__notice.is-error {
  color: var(--color-red);
}

/* ── Memory tab ──────────────────────────────────────────── */
/* The count line under the tabs is text, not another card: a boxed strip on
   top of a card list stacked two surfaces of the same weight. Inline text is
   quieter and leaves the cards as the only surface in the section. */
.si-membar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-1) var(--space-1) 0;
  /* 窄屏上计数文字和排序控件并排放不下：让排序控件整体折到下一行，
     而不是把计数挤成每行一个字。 */
  flex-wrap: wrap;
}

.si-membar__text {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.si-membar__count {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-membar__hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* 排序切换：计数条右端那枚分段控件。和页签那条同一副样子（.seg），只是
   不撑满宽度——它只有两个字，拉满会把注意力抢过计数文字。 */
.si-sort {
  flex-shrink: 0;
}

/* 分组标题：一个可折叠的按钮 + 一条把标题和下面列表连起来的发丝线。
   之前它只有 11px 灰字，一屏十几张卡时看不出「这一组从哪开始、到哪结束」。
   线用 `flex: 1` 吃掉剩余宽度，所以它自动跟着标题长度伸缩，也自动在窄屏
   换行时落到标题后面而不是顶在文字上。 */
.si-memgroup__title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted);
}

.si-memgroup__toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  min-height: calc(24 * var(--dp));
  padding: 0 var(--space-2);
  margin-left: calc(var(--space-2) * -1);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
  transition: background-color var(--duration-base) ease, color var(--duration-base) ease;
}

.si-memgroup__toggle:hover {
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
  color: var(--text-primary);
}

.si-memgroup__toggle:focus-visible {
  outline: calc(2 * var(--dp)) solid var(--accent-color);
  outline-offset: calc(1 * var(--dp));
}

.si-memgroup__chevron {
  flex-shrink: 0;
  transition: transform var(--duration-base) ease;
}

.si-memgroup__chevron.is-collapsed {
  transform: rotate(-90deg);
}

.si-memgroup__rule {
  flex: 1;
  min-width: var(--space-4);
  height: 1px;
  background: var(--border-color);
}

/* 清空按钮：跟标题同一行，贴着右边放 */
.si-memgroup__clear {
  margin-left: auto;
}

.si-memgroup__count {
  padding: 0 var(--space-1);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
}

/* ── 回收站：和生效中的卡片明显区分 ───────────────────────────
   生效中的卡片是实线框、正常底色；回收站是虚线框 + 斜纹底 + 整体压暗 +
   标题上的删除线。一眼就能看出「这些已经不在生效列表里了」，
   而不是和上面的卡片长得一模一样让人误以为还能用。 */
.si-trash {
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-md);
  padding: var(--space-3);
  background: repeating-linear-gradient(
    135deg,
    color-mix(in srgb, var(--text-primary) 3%, transparent) 0 10px,
    transparent 10px 20px
  );
}

.si-trash__title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted);
}

.si-card--trash {
  border-style: dashed;
  background: color-mix(in srgb, var(--bg-secondary) 60%, transparent);
  opacity: 0.78;
}

@media (hover: hover) {
  .si-card--trash:hover {
    border-color: var(--border-color);
    box-shadow: none;
  }
}

.si-card--trash .si-card__skill {
  color: var(--text-secondary);
  font-weight: var(--font-weight-normal);
  text-decoration: line-through;
  text-decoration-color: color-mix(in srgb, var(--text-primary) 28%, transparent);
}

.si-card--trash .si-card__body {
  color: var(--text-muted);
}

/* ── 数量拆分：「全局 g 条 · 本项目 p 条」 ─────────────────── */
.si-membar__split {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  white-space: nowrap;
}

.si-membar__size {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.si-memory__meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  padding: 0 var(--space-4);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* Why an entry was deleted: a short explanatory line under the body, in the
   muted tone (not a badge — it is a sentence, and a sentence in a pill reads as
   a status). */
.si-memory__reason {
  margin: 0;
  padding: 0 var(--space-4) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: var(--line-height-snug);
  overflow-wrap: anywhere;
}

.si-memory__edit {
  padding: var(--space-2) var(--space-4) var(--space-3);
}

.si-memory__input {
  width: 100%;
  box-sizing: border-box;
  resize: vertical;
  padding: var(--space-2);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font: inherit;
  font-size: var(--font-size-sm);
}

.si-memory__input:focus {
  outline: none;
  border-color: var(--accent-color);
}

/* ── 手动执行的量级弹框 ─────────────────────────────────── */
.si-rundlg {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-6) var(--space-7);
}

.si-rundlg__desc {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: 1.55;
}

.si-rundlg__field {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.si-rundlg__label {
  flex-shrink: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.si-rundlg__input {
  width: calc(110 * var(--dp));
  height: calc(32 * var(--dp));
  padding: 0 var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-variant-numeric: tabular-nums;
  outline: none;
}

.si-rundlg__input:focus {
  border-color: var(--accent-color);
}

.si-rundlg__unit {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-rundlg__quick {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
}

/* 快捷数量也是共享药丸：选中项用实心强调色（和 .seg-btn.active 同一套
   「选中即实心」的约定），未选中的是普通 .fbtn。原来那份本地小方块
   （.si-rundlg__qbtn）是又一套形状，已删除。 */

.si-rundlg__estimate {
  margin: 0;
  padding: var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  line-height: 1.55;
}

</style>
