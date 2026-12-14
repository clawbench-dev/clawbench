<template>
  <div class="si-panel">
    <ActionBar class="list-header" mode="menu" size="header">
      <div class="si-breadcrumb">
        <Lightbulb :size="14" class="panel-header-icon" />
        <span>{{ t('nav.selfImprove') }}</span>
      </div>
      <RefreshButton
        :size="16"
        class="header-btn"
        :loading="loading"
        :disabled="loading"
        :title="t('selfImprove.refresh')"
        @click="refreshAll"
      />
    </ActionBar>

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

        <div v-if="!status.enabled" class="si-banner">
          <Lightbulb :size="14" />
          <span class="si-banner__text">{{ t('selfImprove.disabledHint') }}</span>
          <button class="fbtn si-banner__action" type="button" data-open-settings @click="openSettings">
            {{ t('selfImprove.goSettings') }}
          </button>
        </div>

        <LastRunLine :run="status.lastRun" />

        <!-- 「现在处理一遍」：手动触发一次整理 (design 10)。运行中显示秒表并禁
             用；结束后面板顶部给出这次的结果（新增 N 条 / 没有新建议 / 失败原因），
             而不是只让「上次整理」那行悄悄变一下。 -->
        <div class="si-runbar">
          <button
            class="fbtn si-runbar__btn"
            type="button"
            :disabled="!status.enabled || !status.modelConfigured || running"
            :title="!status.modelConfigured ? t('selfImprove.run.modelMissing') : ''"
            data-action="run-now"
            @click="startRun"
          >
            <component :is="running ? LoaderCircle : Play" :size="13" :class="{ 'si-spin': running }" />
            <span v-if="running" class="si-runbar__label" data-run-elapsed>
              {{ t('selfImprove.run.running', { s: runElapsed }) }}
            </span>
            <span v-else class="si-runbar__label">{{ t('selfImprove.run.button') }}</span>
          </button>
          <span v-if="runNotice" class="si-runbar__notice" :class="`is-${runNotice.tone}`" data-run-notice>
            <AlertCircle v-if="runNotice.tone === 'error'" :size="12" />
            <CheckCircle2 v-else :size="12" />
            {{ runNotice.text }}
          </span>
        </div>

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
              @click="activeTab = tab.id"
            >{{ tab.label }}</button>
          </div>
        </div>

        <!-- 类型筛选：只作用于待审/已同意/已拒绝（记忆页签有自己的分组）。
             `.seg` 还是同一个共享控件，只是小一档。 -->
        <div
          v-if="showTypeFilter"
          class="seg si-typefilter"
          role="group"
          :aria-label="t('selfImprove.filter.label')"
        >
          <button
            v-for="f in typeFilters"
            :key="f.id"
            type="button"
            class="seg-btn"
            :class="{ active: typeFilter === f.id }"
            :data-filter="f.id"
            @click="typeFilter = f.id"
          >{{ f.label }}</button>
        </div>

        <!-- ── 待审 ── -->
        <section v-if="activeTab === 'pending'" class="si-section">
          <div v-if="visiblePending.length" class="si-bulkbar">
            <label class="si-check-all">
              <input
                type="checkbox"
                :checked="allBulkChecked"
                :indeterminate.prop="someBulkChecked"
                @change="toggleAll($event)"
              />
              <span>{{ t('selfImprove.pending.selectAll') }}</span>
            </label>
            <span class="si-bulkbar__count">{{ t('selfImprove.pending.selected', { n: checked.size }) }}</span>
            <button
              class="fbtn fbtn-primary si-bulkbar__action"
              type="button"
              :disabled="!status.enabled || checked.size === 0 || deciding.length > 0"
              data-action="accept-all"
              @click="acceptChecked"
            >
              <Check :size="14" />
              {{ t('selfImprove.pending.acceptAll') }}
            </button>
          </div>

          <PanelSkeleton v-if="loading && !visiblePending.length" variant="list" :rows="5" :meta="true" :label="t('selfImprove.loading')" />

          <EmptyState
            v-else-if="!visiblePending.length"
            :icon="CheckCircle2"
            :title="t('selfImprove.pending.empty')"
            :desc="t('selfImprove.pending.emptyHint')"
          />

          <ul v-else class="si-list">
            <li
              v-for="s in visiblePending"
              :key="s.id"
              class="si-card"
              :class="{ 'is-open': expanded.has(s.id) }"
              :data-suggestion-id="s.id"
              :data-suggestion-type="suggestionType(s)"
            >
              <div class="si-card__head" @click="toggleExpand(s.id)">
                <input
                  v-if="s.status === 'pending'"
                  type="checkbox"
                  class="si-card__check"
                  :checked="checked.has(s.id)"
                  @click.stop
                  @change="toggleCheck(s.id)"
                />
                <span v-else class="si-card__check-placeholder"></span>
                <TypeBadges :suggestion="s" />
                <span class="si-card__title">
                  <span class="si-card__skill">{{ cardTitle(s) }}</span>
                  <span class="si-card__brief">{{ cardBrief(s) }}</span>
                </span>
                <span v-if="s.confidence === 'guess'" class="si-badge is-warn" :title="t('selfImprove.guessHint')">
                  {{ t('selfImprove.guess') }}
                </span>
                <span class="si-badge si-badge--scope">
                  <component :is="s.scope === 'global' ? Globe : Folder" :size="11" />
                  {{ s.scope === 'global' ? t('selfImprove.scope.global') : t('selfImprove.scope.project') }}
                </span>
                <span class="si-card__date">{{ formatRelativeTime(s.createdAt) }}</span>
                <ChevronDown :size="14" class="si-card__chevron" />
              </div>

              <div v-if="expanded.has(s.id)" class="si-card__detail">
                <template v-if="suggestionType(s) === 'memory'">
                  <!-- 修订/合并必须把「旧 → 新」摆出来：不摆就会被当成新增，
                       用户采纳后才发现替换掉了原来那条 (design 8.3 / 8.10)。 -->
                  <div
                    v-if="actionShowsReplacement(suggestionAction(s)) && s.replaces"
                    class="si-replace"
                    data-replace-block
                  >
                    <div class="si-replace__row is-old">
                      <span class="si-replace__tag">{{ t('selfImprove.field.old') }}</span>
                      <span class="si-replace__text">{{ s.replaces.content }}</span>
                    </div>
                    <div class="si-replace__arrow">{{ t('selfImprove.field.replacedBy') }}</div>
                    <div class="si-replace__row is-new">
                      <span class="si-replace__tag">{{ t('selfImprove.field.new') }}</span>
                      <span class="si-replace__text">{{ memoryText(s) }}</span>
                    </div>
                  </div>

                  <dl class="si-detail">
                    <dt>{{ t('selfImprove.field.subject') }}</dt>
                    <dd>{{ cardTitle(s) || '—' }}</dd>
                    <dt>{{ t('selfImprove.field.kind') }}</dt>
                    <dd>{{ t(memoryKindKey(memoryKindOf(s))) }}</dd>
                    <dt v-if="!actionShowsReplacement(suggestionAction(s))">{{ t('selfImprove.field.content') }}</dt>
                    <dd v-if="!actionShowsReplacement(suggestionAction(s))">{{ memoryText(s) }}</dd>
                    <template v-if="s.problem">
                      <dt>{{ t('selfImprove.field.problem') }}</dt>
                      <dd>{{ s.problem }}</dd>
                    </template>
                  </dl>
                  <p class="si-detail__note">{{ t('selfImprove.memory.injectNote') }}</p>
                </template>

                <dl v-else class="si-detail">
                  <dt>{{ t('selfImprove.field.section') }}</dt>
                  <dd>{{ s.section }}</dd>
                  <dt>{{ t('selfImprove.field.problem') }}</dt>
                  <dd>{{ s.problem }}</dd>
                  <dt>{{ t('selfImprove.field.desired') }}</dt>
                  <dd>{{ s.desired }}</dd>
                </dl>
                <p v-if="suggestionType(s) !== 'memory'" class="si-detail__note">{{ t('selfImprove.field.writeNote') }}</p>

                <!-- 依据：原话摘录 + 来源会话；会话没了就标「会话已删除」，
                     不给跳转（点进去一无所获比不给入口更糟）。 -->
                <details v-if="s.evidence || suggestionSources(s).length" class="si-evidence" data-evidence>
                  <summary class="si-evidence__summary">{{ t('selfImprove.field.evidence') }}</summary>
                  <p v-if="s.evidence" class="si-evidence__quote">{{ s.evidence }}</p>
                  <ul v-if="suggestionSources(s).length" class="si-evidence__sources">
                    <li
                      v-for="(src, i) in suggestionSources(s)"
                      :key="src.session_id + '/' + src.message_id + '/' + i"
                      class="si-evidence__source"
                    >
                      <span v-if="src.sessionExists === false" class="si-badge" data-source-deleted>
                        {{ t('selfImprove.evidence.sessionDeleted') }}
                      </span>
                      <button
                        v-else
                        class="si-linkbtn"
                        type="button"
                        data-action="open-source"
                        @click="openSource(src.session_id)"
                      >{{ t('selfImprove.evidence.openSession') }}</button>
                      <span class="si-evidence__quote">{{ src.quote }}</span>
                    </li>
                  </ul>
                </details>
                <div v-if="s.error" class="si-error-line">{{ s.error }}</div>

                <div v-if="s.status === 'pending'" class="si-card__actions">
                  <button
                    class="fbtn fbtn-primary"
                    type="button"
                    :disabled="!status.enabled || deciding.includes(s.id)"
                    data-action="accept"
                    @click="decide(s, 'accept')"
                  >
                    <Check :size="13" /> {{ t('selfImprove.accept') }}
                  </button>
                  <button
                    class="fbtn"
                    type="button"
                    :disabled="!status.enabled || deciding.includes(s.id)"
                    data-action="reject"
                    @click="decide(s, 'reject')"
                  >
                    <X :size="13" /> {{ t('selfImprove.reject') }}
                  </button>
                </div>
              </div>
            </li>
          </ul>
        </section>

        <!-- ── 已同意 ── -->
        <section v-else-if="activeTab === 'agreed'" class="si-section">
          <div class="si-applybar">
            <div class="si-applybar__text">
              <span class="si-applybar__count">{{ t('selfImprove.agreed.count', { n: visibleAgreed.length }) }}</span>
              <span class="si-applybar__hint">{{ t('selfImprove.agreed.hint') }}</span>
            </div>
            <button
              class="fbtn fbtn-primary si-applybar__btn"
              type="button"
              :disabled="!status.enabled || applying || visibleAgreed.length === 0"
              data-action="apply"
              @click="applyNow"
            >
              <component :is="applying ? LoaderCircle : UploadCloud" :size="14" :class="{ 'si-spin': applying }" />
              {{ applying ? t('selfImprove.agreed.applying') : t('selfImprove.agreed.apply') }}
            </button>
          </div>

          <div v-if="applyResult && applyResult.failed?.length" class="si-banner is-error">
            <AlertCircle :size="14" />
            <span class="si-banner__text">{{ t('selfImprove.agreed.partialFailed', { n: applyResult.failed.length }) }}</span>
          </div>

          <EmptyState
            v-if="!visibleAgreed.length && !(loading && !statusLoaded)"
            :icon="Inbox"
            :title="t('selfImprove.agreed.empty')"
            :desc="t('selfImprove.agreed.emptyHint')"
          />

          <ul v-else class="si-list">
            <li
              v-for="s in visibleAgreed"
              :key="s.id"
              class="si-card is-flat"
              :data-suggestion-id="s.id"
              :data-suggestion-type="suggestionType(s)"
            >
              <div class="si-card__head is-static">
                <TypeBadges :suggestion="s" />
                <span class="si-card__title">
                  <span class="si-card__skill">{{ cardTitle(s) }}</span>
                  <span class="si-card__brief">{{ cardBrief(s) }}</span>
                </span>
                <span class="si-badge is-ok">
                  <Check :size="11" />
                  {{ s.status === 'writing' ? t('selfImprove.agreed.writing') : t('selfImprove.agreed.badge') }}
                </span>
                <button
                  class="fbtn si-card__inline-btn"
                  type="button"
                  :disabled="!status.enabled || s.status === 'writing' || deciding.includes(s.id)"
                  data-action="cancel"
                  @click="decide(s, 'cancel')"
                >
                  {{ t('selfImprove.agreed.cancel') }}
                </button>
              </div>
              <div v-if="s.error" class="si-error-line">{{ s.error }}</div>
              <div v-else-if="failedFor(s.id)" class="si-error-line">{{ failedFor(s.id) }}</div>
            </li>
          </ul>

          <!-- 应用结果逐条列出：只 toast 一句「N 条失败」，用户不知道是哪几条、
               为什么失败。失败条目仍留在「已同意」里（服务端已退回），这里把
               各自的错误贴出来，可稍后重试。 -->
          <div v-if="applyResult && applyResult.failed?.length" class="si-failed">
            <div class="si-failed__title">{{ t('selfImprove.agreed.failedTitle') }}</div>
            <ul class="si-failed__list">
              <li v-for="f in applyResult.failed" :key="f.id" :data-failed-id="f.id">
                <span class="si-failed__skill">{{ failedLabel(f.id) }}</span>
                <span class="si-failed__error">{{ f.error }}</span>
              </li>
            </ul>
          </div>
        </section>

        <!-- ── 已拒绝 ── -->
        <section v-else-if="activeTab === 'rejected'" class="si-section">
          <p class="si-note">{{ t('selfImprove.rejected.note') }}</p>

          <EmptyState
            v-if="!visibleRejected.length && !(loading && !statusLoaded)"
            :icon="Trash2"
            :title="t('selfImprove.rejected.empty')"
            :desc="t('selfImprove.rejected.emptyHint')"
          />

          <ul v-else class="si-list">
            <li
              v-for="s in visibleRejected"
              :key="s.id"
              class="si-card is-flat"
              :data-suggestion-id="s.id"
              :data-suggestion-type="suggestionType(s)"
            >
              <div class="si-card__head is-static">
                <TypeBadges :suggestion="s" />
                <span class="si-card__title">
                  <span class="si-card__skill">{{ cardTitle(s) }}</span>
                  <span class="si-card__brief">{{ cardBrief(s) }}</span>
                </span>
                <span class="si-card__date">{{ formatRelativeTime(s.createdAt) }}</span>
              </div>
              <div v-if="s.rejectReason" class="si-reason">{{ t('selfImprove.rejected.reason', { reason: s.rejectReason }) }}</div>
              <div class="si-card__actions">
                <button
                  class="fbtn"
                  type="button"
                  :disabled="!status.enabled || deciding.includes(s.id)"
                  data-action="unreject"
                  @click="decide(s, 'unreject')"
                >
                  <Undo2 :size="13" /> {{ t('selfImprove.rejected.unreject') }}
                </button>
                <button
                  class="fbtn"
                  type="button"
                  :disabled="!status.enabled || deciding.includes(s.id)"
                  data-action="delete"
                  @click="deleteForever(s)"
                >
                  <Trash2 :size="13" /> {{ t('selfImprove.rejected.delete') }}
                </button>
              </div>
            </li>
          </ul>
        </section>

        <!-- ── 记忆 ── -->
        <section v-else-if="activeTab === 'memory'" class="si-section">
          <div class="si-membar">
            <div class="si-membar__text">
              <span class="si-membar__count">{{ t('selfImprove.memory.count', { n: memoryList.length }) }}</span>
              <span class="si-membar__hint">{{ t('selfImprove.memory.hint') }}</span>
            </div>
            <button
              class="fbtn si-membar__btn"
              type="button"
              data-action="open-checkup"
              @click="openCheckup"
            >{{ t('selfImprove.memory.checkup.title') }}</button>
            <button
              class="fbtn si-membar__btn"
              type="button"
              data-action="open-memory-history"
              @click="memoryHistoryOpen = true"
            >{{ t('selfImprove.memory.history.title') }}</button>
          </div>

          <!-- 体检：久未确认 / 可合并 / 可升全局 三类提示 + 统计。
               只出提示，不改内容，所以入口是按钮不是开关。 -->
          <div v-if="checkupOpen" class="si-checkup" data-checkup>
            <div v-if="checkupLoading" class="si-version__loading">
              <LoaderCircle :size="14" class="si-spin" /> {{ t('selfImprove.loading') }}
            </div>
            <div v-else-if="checkupError" class="si-error-line">{{ checkupError }}</div>
            <template v-else-if="checkup">
              <p class="si-checkup__at">
                {{ checkup.at ? t('selfImprove.memory.checkup.at', { at: formatDateTime(checkup.at) }) : t('selfImprove.memory.checkup.never') }}
              </p>
              <!-- Counts are per scope on the wire; the card shows one line per
                   scope so "全局 30 / 本项目 12" reads without mental addition. -->
              <ul class="si-checkup__stats">
                <li>{{ t('selfImprove.memory.checkup.statGlobal', { n: checkup.global?.total ?? 0 }) }}</li>
                <li>{{ t('selfImprove.memory.checkup.statProject', { n: checkup.project?.total ?? 0 }) }}</li>
                <li>{{ t('selfImprove.memory.checkup.statStale', { n: (checkup.global?.stale ?? 0) + (checkup.project?.stale ?? 0) }) }}</li>
                <li>{{ t('selfImprove.memory.checkup.statArchived', { n: (checkup.global?.archived ?? 0) + (checkup.project?.archived ?? 0) }) }}</li>
              </ul>
              <p v-if="!checkupGroups.some((g) => g.rows.length)" class="si-note">{{ t('selfImprove.memory.checkup.none') }}</p>
              <div v-for="group in checkupGroups" v-else :key="group.type" class="si-checkup__group" :data-checkup-type="group.type">
                <div v-if="group.rows.length" class="si-checkup__group-head">
                  <span class="si-badge si-badge--action">{{ t(`selfImprove.memory.checkup.type.${group.type}`) }}</span>
                  <span class="si-checkup__group-n">{{ group.rows.length }}</span>
                </div>
                <ul v-if="group.rows.length" class="si-checkup__items">
                  <li v-for="(row, i) in group.rows" :key="i">{{ row }}</li>
                </ul>
              </div>
            </template>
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
                <component :is="group.scope === 'global' ? Globe : Folder" :size="12" />
                {{ t(memoryScopeKey(group.scope)) }}
                <span class="si-memgroup__count">{{ group.items.length }}</span>
              </h3>
              <ul class="si-list">
                <li v-for="m in group.items" :key="m.id" class="si-card si-memory" :data-memory-id="m.id">
                  <div class="si-card__head is-static">
                    <span class="si-badge si-badge--action">{{ t(memoryKindKey(m.kind)) }}</span>
                    <span class="si-card__title">
                      <span class="si-card__skill">{{ m.subject }}</span>
                      <span class="si-card__brief">{{ m.content }}</span>
                    </span>
                    <span v-if="isStale(m)" class="si-badge is-warn" :title="t('selfImprove.memory.staleHint')">
                      {{ t('selfImprove.memory.stale') }}
                    </span>
                  </div>
                  <div class="si-memory__meta">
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

                  <div v-if="editingMemory === m.id" class="si-memory__edit">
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
                        @click="saveMemory(m)"
                      >{{ t('common.save') }}</button>
                      <button class="fbtn" type="button" data-action="cancel-edit-memory" @click="cancelEditMemory">
                        {{ t('common.cancel') }}
                      </button>
                    </div>
                  </div>
                  <div v-else class="si-card__actions">
                    <button
                      class="fbtn"
                      type="button"
                      :disabled="savingMemory"
                      data-action="edit-memory"
                      @click="startEditMemory(m)"
                    >
                      <Pencil :size="13" /> {{ t('selfImprove.memory.edit') }}
                    </button>
                    <button
                      class="fbtn"
                      type="button"
                      :disabled="savingMemory"
                      data-action="delete-memory"
                      @click="removeMemory(m)"
                    >
                      <Trash2 :size="13" /> {{ t('selfImprove.memory.delete') }}
                    </button>
                  </div>
                </li>
              </ul>
            </div>
          </template>

          <p class="si-note si-note--foot">{{ t('selfImprove.memory.privacy') }}</p>
        </section>

        <!-- ── 历史 ── -->
        <section v-else class="si-section">
          <EmptyState
            v-if="!historyGroups.length && !(loading && !statusLoaded)"
            :icon="History"
            :title="t('selfImprove.history.empty')"
            :desc="t('selfImprove.history.emptyHint')"
          />

          <div v-else class="si-history">
            <article
              v-for="g in historyGroups"
              :key="g.key"
              class="si-hgroup"
              :data-skill="g.name"
            >
              <header class="si-hgroup__head">
                <span class="si-hgroup__name">{{ g.name }}</span>
                <span class="si-badge si-badge--scope">
                  <component :is="g.scope === 'global' ? Globe : Folder" :size="11" />
                  {{ g.scope === 'global' ? t('selfImprove.scope.global') : t('selfImprove.scope.project') }}
                </span>
                <span class="si-hgroup__at">{{ t('selfImprove.history.latest', { at: formatRelativeTime(g.latestAt) }) }}</span>
                <button
                  v-if="previousVersionOf(g.versions)"
                  class="fbtn si-hgroup__revert"
                  type="button"
                  :disabled="!status.enabled || reverting === g.name"
                  data-action="revert-latest"
                  @click="revertLatest(g)"
                >
                  <RotateCcw :size="13" :class="{ 'si-spin': reverting === g.name }" />
                  {{ t('selfImprove.history.revertLatest') }}
                </button>
              </header>

              <ul class="si-timeline">
                <li
                  v-for="v in g.versions"
                  :key="v.id"
                  class="si-timeline__row"
                  :data-version-id="v.id"
                >
                  <div class="si-timeline__line" @click="toggleVersion(g, v)">
                    <span class="si-timeline__dot" :class="`is-${v.kind}`"></span>
                    <span class="si-timeline__at">{{ formatRelativeTime(v.at) }}</span>
                    <span class="si-timeline__summary">{{ v.summary || '—' }}</span>
                    <span class="si-badge" :class="v.kind === 'revert' ? 'is-warn' : 'is-ok'">
                      {{ t(versionBadgeKey(v.kind)) }}
                    </span>
                    <span v-if="v.current" class="si-badge is-current">{{ t('selfImprove.history.current') }}</span>
                    <ChevronDown :size="13" class="si-card__chevron" :class="{ 'is-open': openVersion === g.name + '/' + v.id }" />
                  </div>

                  <div v-if="openVersion === g.name + '/' + v.id" class="si-version">
                    <div v-if="versionLoading && versionKey === g.name + '/' + v.id" class="si-version__loading">
                      <LoaderCircle :size="14" class="si-spin" /> {{ t('selfImprove.loading') }}
                    </div>
                    <template v-else-if="versionDetail && versionKey === g.name + '/' + v.id">
                      <div class="si-version__head">
                        <span class="si-version__title">
                          {{ versionDetail.previousVersion
                            ? t('selfImprove.history.compareTitle', { current: formatDateTime(v.at), previous: formatDateTime(versionDetail.previousVersion.at) })
                            : t('selfImprove.history.earliestTitle', { at: formatDateTime(v.at) }) }}
                        </span>
                        <div v-if="versionDetail.diff.length" class="seg si-version__toggle">
                          <button
                            type="button"
                            class="seg-btn"
                            :class="{ active: versionView === 'diff' }"
                            data-view="diff"
                            @click="versionView = 'diff'"
                          >{{ t('selfImprove.history.viewDiff') }}</button>
                          <button
                            type="button"
                            class="seg-btn"
                            :class="{ active: versionView === 'full' }"
                            data-view="full"
                            @click="versionView = 'full'"
                          >{{ t('selfImprove.history.viewFull') }}</button>
                        </div>
                      </div>

                      <p v-if="versionDetail.diff.length && versionView === 'diff'" class="si-version__legend">
                        {{ t('selfImprove.history.diffLegend') }}
                      </p>
                      <p v-else-if="!versionDetail.diff.length" class="si-version__legend">
                        {{ t('selfImprove.history.earliestHint') }}
                      </p>

                      <pre v-if="versionDetail.diff.length && versionView === 'diff'" class="si-diff"><code><span
                        v-for="(line, i) in versionDetail.diff"
                        :key="i"
                        :class="diffLineClass(line.type)"
                      >{{ line.type === 'add' ? '+ ' : line.type === 'del' ? '- ' : '  ' }}{{ line.text }}
</span></code></pre>
                      <pre v-else class="si-diff is-plain"><code>{{ versionDetail.content }}</code></pre>

                      <div class="si-version__actions">
                        <button
                          class="fbtn"
                          type="button"
                          :disabled="!status.enabled || reverting === g.name || v.current"
                          :title="v.current ? t('selfImprove.history.currentHint') : ''"
                          data-action="revert-version"
                          @click="revertTo(g, v)"
                        >
                          <RotateCcw :size="13" /> {{ t('selfImprove.history.revertThis') }}
                        </button>
                      </div>
                    </template>
                    <div v-else-if="versionError" class="si-error-line">{{ versionError }}</div>
                  </div>
                </li>
              </ul>
            </article>
          </div>

          <p class="si-note si-note--foot">{{ t('selfImprove.history.retention') }}</p>
        </section>
      </template>
    </div>

    <!-- 记忆历史：弹窗放在面板根部，切页签不会把它带走。 -->
    <MemoryHistoryDialog
      :open="memoryHistoryOpen"
      @close="memoryHistoryOpen = false"
      @reverted="onMemoryReverted"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Lightbulb, Check, X, CheckCircle2, Inbox, Trash2, Undo2, History, ChevronDown,
  Folder, Globe, RotateCcw, LoaderCircle, UploadCloud, AlertCircle,
  Brain, Play, Pencil,
} from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LastRunLine from './LastRunLine.vue'
import TypeBadges from './TypeBadges.vue'
import MemoryHistoryDialog from './MemoryHistoryDialog.vue'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { useDataRefresh } from '@/composables/useDataRevision'
import { store } from '@/stores/app'
import { appLog } from '@/utils/appLog'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import {
  applyAgreed,
  decideSuggestion,
  deleteMemory,
  fetchCheckup,
  fetchHistory,
  fetchMemories,
  fetchSuggestions,
  fetchVersion,
  refreshStatus,
  revertSkill,
  runNow,
  setSelfImproveProjectRoot,
  updateMemory,
  useSelfImprove,
} from '@/plugins/selfimprove/store'
import type {
  ApplyResult,
  DecisionKind,
  MemoryCheckup,
  MemoryEntry,
  RunNowResult,
  SkillHistory,
  Suggestion,
  VersionDetail,
} from '@/plugins/selfimprove/types'
import { isLiveMemory } from '@/plugins/selfimprove/types'
import {
  actionShowsReplacement,
  bulkAcceptIds,
  defaultChecked,
  diffLineClass,
  filterByType,
  groupMemories,
  isStale,
  memoryKindKey,
  memoryScopeKey,
  previousVersionOf,
  suggestionAction,
  suggestionSources,
  suggestionType,
  tabCounts,
  versionBadgeKey,
  type PanelTab,
  type RevertTarget,
  type TypeFilter,
} from '@/plugins/selfimprove/helpers'

const props = defineProps<{ active?: boolean }>()
const emit = defineEmits<{ 'open-settings': [] }>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const { status, statusLoaded, running } = useSelfImprove()
const TAG = 'SelfImprove'

const activeTab = ref<PanelTab>('pending')
const loading = ref(false)
const loadError = ref('')

// Three lists are kept side by side: the segmented tabs switch instantly and
// the badge/status counts come from the same response, so re-fetching on every
// tab click would make the panel flicker for no reason.
const pendingRaw = ref<Suggestion[]>([])
const agreedRaw = ref<Suggestion[]>([])
const rejectedRaw = ref<Suggestion[]>([])
const historyList = ref<SkillHistory[]>([])
const memoryRaw = ref<MemoryEntry[]>([])

// ── Manual run ─────────────────────────────────────────────────────────────
const runElapsed = ref('')
const runNotice = ref<{ text: string; tone: 'ok' | 'error' } | null>(null)
let runTicker: ReturnType<typeof setInterval> | null = null

// ── Memory tab ─────────────────────────────────────────────────────────────
const editingMemory = ref('')
const editDraft = ref('')
const savingMemory = ref(false)
const checkupOpen = ref(false)
const checkup = ref<MemoryCheckup | null>(null)
const checkupLoading = ref(false)
const checkupError = ref('')
const memoryHistoryOpen = ref(false)

/** 全部 / 只看记忆 / 只看技能 — only meaningful when both kinds exist. */
const typeFilter = ref<TypeFilter>('all')
const typeFilters = computed<{ id: TypeFilter; label: string }[]>(() => [
  { id: 'all', label: t('selfImprove.filter.all') },
  { id: 'memory', label: t('selfImprove.filter.memory') },
  { id: 'skill', label: t('selfImprove.filter.skill') },
])
// The type filter narrows what each status tab shows. `counts` is computed
// from the same filtered rows, so the capsule number and the list can never
// disagree.
const pendingItems = computed(() => filterByType(pendingRaw.value, typeFilter.value))
const agreedItems = computed(() => filterByType(agreedRaw.value, typeFilter.value))
const rejectedItems = computed(() => filterByType(rejectedRaw.value, typeFilter.value))
const allSuggestionRows = computed(() => [...pendingItems.value, ...agreedItems.value, ...rejectedItems.value])
const counts = computed(() => tabCounts(allSuggestionRows.value))
const hasBothTypes = computed(() => {
  let memory = false
  let skill = false
  for (const s of allSuggestionRows.value) {
    if (suggestionType(s) === 'memory') memory = true
    else skill = true
    if (memory && skill) return true
  }
  return false
})
const showTypeFilter = computed(
  () => hasBothTypes.value && activeTab.value !== 'memory' && activeTab.value !== 'history',
)

/** The memory tab shows what is injected; archived/merged rows stay stored but hidden. */
const liveMemories = computed(() => memoryRaw.value.filter(isLiveMemory))
const memoryGroups = computed(() => {
  const g = groupMemories(liveMemories.value)
  return [
    ...(g.global.length ? [{ scope: 'global' as const, items: g.global }] : []),
    ...(g.project.length ? [{ scope: 'project' as const, items: g.project }] : []),
  ]
})
const memoryList = computed(() => liveMemories.value)

/** The checkup's three hint groups, ready to render. */
const checkupGroups = computed(() => {
  const c = checkup.value
  if (!c) return []
  return [
    { type: 'stale', rows: (c.stale ?? []).map((e) => `${e.subject} — ${e.content}`) },
    {
      type: 'mergeable',
      rows: (c.mergeHints ?? []).map((h) => `${h.subject} × ${h.ids.length}${h.reason ? ' · ' + h.reason : ''}`),
    },
    {
      type: 'promotable',
      rows: (c.promoteHints ?? []).map((h) => `${h.subject}${h.reason ? ' · ' + h.reason : ''}`),
    },
  ]
})

const checked = reactive(new Set<string>())
const expanded = reactive(new Set<string>())
const deciding = ref<string[]>([])
const applying = ref(false)
const applyResult = ref<ApplyResult | null>(null)
const reverting = ref('')

const openVersion = ref('')
const versionKey = ref('')
const versionDetail = ref<VersionDetail | null>(null)
const versionLoading = ref(false)
const versionError = ref('')
const versionView = ref<'diff' | 'full'>('diff')

// 五个胶囊：待审 / 已同意 / 已拒绝 / 记忆 / 历史 (design 10). Counts follow the
// type filter so the number always matches the rows below it.
const tabs = computed<{ id: PanelTab; label: string }[]>(() => [
  { id: 'pending', label: t('selfImprove.tab.pending', { n: counts.value.pending }) },
  { id: 'agreed', label: t('selfImprove.tab.agreed', { n: counts.value.agreed }) },
  { id: 'rejected', label: t('selfImprove.tab.rejected', { n: counts.value.rejected }) },
  { id: 'memory', label: t('selfImprove.tab.memory', { n: memoryRaw.value.length }) },
  { id: 'history', label: t('selfImprove.tab.history') },
])

function cardTitle(s: Suggestion): string {
  if (suggestionType(s) === 'memory') {
    // A merge keeps one of several entries: name it by the subject that survives.
    return s.memory?.subject || s.replaces?.subject || memoryText(s)
  }
  return s.skill
}

function cardBrief(s: Suggestion): string {
  if (suggestionType(s) === 'memory') {
    return actionShowsReplacement(suggestionAction(s)) ? s.problem || memoryText(s) : memoryText(s)
  }
  return `${s.section} · ${s.problem}`
}

/** The one-sentence statement of a memory suggestion. */
function memoryText(s: Suggestion): string {
  return s.memory?.content || s.desired || ''
}

function memoryKindOf(s: Suggestion): MemoryEntry['kind'] {
  return s.memory?.kind || s.replaces?.kind || 'fact'
}

const pendingCount = computed(() => visiblePending.value.filter((s) => s.status === 'pending').length)
const identity = useSessionIdentity()
const visiblePending = pendingItems
const visibleAgreed = agreedItems
const visibleRejected = rejectedItems
const allBulkChecked = computed(
  () => pendingCount.value > 0 && bulkAcceptIds(visiblePending.value, checked).length === pendingCount.value,
)
const someBulkChecked = computed(
  () => !allBulkChecked.value && bulkAcceptIds(visiblePending.value, checked).length > 0,
)

interface HistoryGroup extends SkillHistory {
  key: string
}
const historyGroups = computed<HistoryGroup[]>(() =>
  historyList.value.map((g) => ({ ...g, key: g.name })),
)

/**
 * Fetch one status + all four lists. `silent` keeps the skeleton out of a
 * background refresh (the panel polls status, but a list refresh should not
 * blank the pane the user is reading).
 */
async function loadAll(silent = false): Promise<void> {
  if (!silent) loading.value = true
  loadError.value = ''
  try {
    if (!statusLoaded.value) await refreshStatus()
    const [p, a, r, h, m] = await Promise.all([
      fetchSuggestions('pending'),
      fetchSuggestions('agreed'),
      fetchSuggestions('rejected'),
      fetchHistory(),
      fetchMemories(),
    ])
    pendingRaw.value = p
    agreedRaw.value = a
    rejectedRaw.value = r
    historyList.value = h
    memoryRaw.value = m
    // New pending rows default to "fact ticked, guess not".
    checked.clear()
    for (const s of p) if (defaultChecked(s)) checked.add(s.id)
  } catch (e) {
    appLog.w(TAG, 'load failed', e)
    loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

function refreshAll(): void {
  void loadAll()
}

function openSettings(): void {
  emit('open-settings')
}

function toggleExpand(id: string): void {
  if (expanded.has(id)) expanded.delete(id)
  else expanded.add(id)
}

function toggleCheck(id: string): void {
  if (checked.has(id)) checked.delete(id)
  else checked.add(id)
}

function toggleAll(e: Event): void {
  const on = (e.target as HTMLInputElement).checked
  // "全选" means the rows on screen: with a type filter on, ticking rows the
  // filter hid would silently accept suggestions the user cannot see.
  checked.clear()
  if (on) {
    for (const s of visiblePending.value) if (defaultChecked(s)) checked.add(s.id)
  }
}

async function decide(s: Suggestion, decision: DecisionKind): Promise<void> {
  deciding.value = [...deciding.value, s.id]
  try {
    await decideSuggestion(s.id, decision)
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, `decision ${decision} failed`, e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    deciding.value = deciding.value.filter((x) => x !== s.id)
  }
}

async function acceptChecked(): Promise<void> {
  const ids = bulkAcceptIds(visiblePending.value, checked)
  if (!ids.length) return
  applying.value = true
  try {
    // Serial on purpose: each decision is an independent write and the server
    // applies them one at a time; firing them in parallel only races the
    // status refresh at the end.
    for (const id of ids) await decideSuggestion(id, 'accept')
    toast.show(t('selfImprove.pending.accepted', { n: ids.length }), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'bulk accept failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
    await loadAll(true)
  } finally {
    applying.value = false
  }
}

async function deleteForever(s: Suggestion): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.rejected.deleteConfirm'), {
    title: t('selfImprove.rejected.delete'),
    confirmText: t('selfImprove.rejected.delete'),
    dangerous: true,
  })
  if (!ok) return
  await decide(s, 'delete')
}

/** The apply error for a suggestion, if this is one of the rows that failed. */
function failedFor(id: string): string {
  return applyResult.value?.failed?.find((f) => f.id === id)?.error ?? ''
}

/** "skill · section" for a failed id, falling back to the id itself. */
function failedLabel(id: string): string {
  const row = agreedRaw.value.find((s) => s.id === id)
  return row ? `${row.skill} · ${row.section}` : id
}

async function applyNow(): Promise<void> {
  if (applying.value) return
  applying.value = true
  applyResult.value = null
  try {
    const result = await applyAgreed()
    applyResult.value = result
    if (result.failed?.length) {
      toast.show(t('selfImprove.agreed.partialFailed', { n: result.failed.length }), { type: 'error' })
    } else {
      toast.show(t('selfImprove.agreed.applied', { n: result.applied }), { icon: 'success', type: 'success' })
    }
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'apply failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    applying.value = false
  }
}

// ── Manual run ─────────────────────────────────────────────────────────────

/**
 * 「现在处理一遍」. The store flips `running` before the request leaves, so the
 * button turns into a stopwatch immediately; when it resolves the notice says
 * what the pass did — including "the pass failed and here is why", which must
 * not look like "nothing new to learn".
 */
async function startRun(): Promise<void> {
  if (running.value) return
  runNotice.value = null
  startTicker()
  try {
    const result: RunNowResult = await runNow()
    const run = result.run
    if (run.status === 'failed') {
      runNotice.value = {
        tone: 'error',
        text: t('selfImprove.run.failed', { error: run.error || t('selfImprove.lastRun.unknownError') }),
      }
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
  } finally {
    stopTicker()
  }
}

function startTicker(): void {
  const t0 = Date.now()
  runElapsed.value = '0:00'
  stopTicker()
  runTicker = setInterval(() => {
    const sec = Math.floor((Date.now() - t0) / 1000)
    runElapsed.value = `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`
  }, 500)
}

function stopTicker(): void {
  if (runTicker !== null) {
    clearInterval(runTicker)
    runTicker = null
  }
}

// ── Memory tab ─────────────────────────────────────────────────────────────

function startEditMemory(m: MemoryEntry): void {
  editingMemory.value = m.id
  editDraft.value = m.content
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

/** A whole-scope revert rewrote memory: reload the list and the badge counts. */
function onMemoryReverted(): void {
  void loadAll(true)
}

async function openCheckup(): Promise<void> {
  checkupOpen.value = !checkupOpen.value
  if (!checkupOpen.value || checkup.value) return
  checkupLoading.value = true
  checkupError.value = ''
  try {
    checkup.value = await fetchCheckup()
  } catch (e) {
    appLog.w(TAG, 'checkup failed', e)
    checkupError.value = e instanceof Error ? e.message : String(e)
  } finally {
    checkupLoading.value = false
  }
}

/** Jump to the session a piece of evidence came from. */
function openSource(sessionId: string): void {
  if (!sessionId) return
  void identity.switchSession(sessionId)
  identity.openChatPanel()
}

// ── History ────────────────────────────────────────────────────────────────

async function toggleVersion(g: SkillHistory, v: SkillHistory['versions'][number]): Promise<void> {
  const key = g.name + '/' + v.id
  if (openVersion.value === key) {
    openVersion.value = ''
    return
  }
  openVersion.value = key
  versionKey.value = key
  versionDetail.value = null
  versionError.value = ''
  versionView.value = 'diff'
  versionLoading.value = true
  try {
    const detail = await fetchVersion(g.name, v.id)
    // The user may have collapsed or opened another version while this was in
    // flight; drop the result rather than painting it under a different row.
    if (versionKey.value !== key) return
    versionDetail.value = detail
    // No previous version / nothing to diff ⇒ the full text is the only view.
    versionView.value = detail.diff.length ? 'diff' : 'full'
  } catch (e) {
    appLog.w(TAG, 'version fetch failed', e)
    if (versionKey.value === key) versionError.value = t('selfImprove.operationFailed')
  } finally {
    if (versionKey.value === key) versionLoading.value = false
  }
}

async function doRevert(skill: string, version: string, confirmMsg: string): Promise<void> {
  const ok = await dialog.confirm(confirmMsg, {
    title: t('selfImprove.history.revert'),
    confirmText: t('selfImprove.history.revert'),
    dangerous: true,
  })
  if (!ok) return
  reverting.value = skill
  try {
    await revertSkill(skill, version)
    toast.show(t('selfImprove.history.reverted'), { icon: 'success', type: 'success' })
    openVersion.value = ''
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'revert failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    reverting.value = ''
  }
}

function revertLatest(g: SkillHistory): void {
  const target: RevertTarget | null = previousVersionOf(g.versions)
  if (!target) return
  void doRevert(g.name, target.versionId, t('selfImprove.history.revertLatestConfirm', { skill: g.name }))
}

function revertTo(g: SkillHistory, v: SkillHistory['versions'][number]): void {
  void doRevert(g.name, v.id, t('selfImprove.history.revertConfirm', { skill: g.name, at: formatDateTime(v.at) }))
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
</script>

<style scoped>
.si-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.si-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-weight: var(--font-weight-medium);
  min-width: 0;
}

/* ActionBar (size="header") provides size / radius / hover; the UA default
   button border is what must be dropped here — without it the refresh button
   renders as a 2px outset white box that reads as an empty placeholder. */
.header-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}
.header-btn:disabled { opacity: var(--opacity-muted); cursor: not-allowed; }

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
  padding: var(--space-2);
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

.si-bulkbar,
.si-applybar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
}

.si-applybar__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.si-applybar__count {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-applybar__hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-check-all {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  cursor: pointer;
}

.si-bulkbar__count {
  flex: 1;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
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
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  overflow: hidden;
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
}

.si-card__check,
.si-card__check-placeholder {
  flex-shrink: 0;
  width: 16px;
  height: 16px;
}

/* Native checkboxes default to the browser's blue, which clashes with every
   theme accent here. One accent-color declaration covers both the row check
   and the select-all box. */
.si-card__check,
.si-check-all input {
  accent-color: var(--accent-color);
  cursor: pointer;
}

.si-card__title {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.si-card__skill {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-card__brief {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.si-card__date {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-card__chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: transform var(--duration-base);
}

.si-card__chevron.is-open {
  transform: rotate(180deg);
}

.si-card__detail {
  padding: 0 var(--space-4) var(--space-4);
  border-top: 1px solid var(--border-color);
  padding-top: var(--space-3);
}

.si-card__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-3);
  padding: 0 var(--space-4) var(--space-1);
}

.si-card.is-flat .si-card__actions {
  padding-bottom: var(--space-3);
}

.si-card__inline-btn {
  flex-shrink: 0;
}

/* ── Detail rows ─────────────────────────────────────────── */
.si-detail {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-2) var(--space-4);
  margin: 0;
  font-size: var(--font-size-sm);
}

.si-detail dt {
  color: var(--text-muted);
  white-space: nowrap;
}

.si-detail dd {
  margin: 0;
  color: var(--text-primary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.si-detail__evidence {
  color: var(--text-secondary);
}

.si-detail__note {
  margin: var(--space-3) 0 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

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

.si-badge.is-ok {
  background: color-mix(in srgb, var(--color-green) 14%, transparent);
  color: var(--color-green);
}

.si-badge.is-warn {
  background: color-mix(in srgb, var(--color-yellow) 16%, transparent);
  color: var(--color-yellow);
}

.si-badge.is-current {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.si-error-line {
  margin-top: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--color-red);
  padding: 0 var(--space-4);
}

.si-reason {
  padding: 0 var(--space-4) var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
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

.si-spin {
  animation: si-spin 1s linear infinite;
}

@keyframes si-spin {
  to { transform: rotate(360deg); }
}

.si-failed {
  margin-top: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--color-red) 45%, transparent);
  background: color-mix(in srgb, var(--color-red) 8%, transparent);
}

.si-failed__title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--color-red);
  margin-bottom: var(--space-2);
}

.si-failed__list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--font-size-xs);
}

.si-failed__list > li {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.si-failed__skill {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.si-failed__error {
  color: var(--color-red);
  overflow-wrap: anywhere;
}

/* ── Manual run ──────────────────────────────────────────── */
.si-runbar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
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

/* ── Type filter ─────────────────────────────────────────── */
.si-typefilter {
  align-self: flex-start;
  width: auto;
}

/* ── Replacement (旧 → 新) ───────────────────────────────── */
.si-replace {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin-bottom: var(--space-3);
}

.si-replace__row {
  display: flex;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-sm);
}

.si-replace__row.is-old {
  background: var(--diff-del-bg);
  box-shadow: inset 3px 0 0 var(--diff-del-accent);
  color: var(--text-secondary);
  text-decoration: line-through;
  text-decoration-color: color-mix(in srgb, var(--text-muted) 60%, transparent);
}

.si-replace__row.is-new {
  background: var(--diff-add-bg);
  box-shadow: inset 3px 0 0 var(--diff-add-accent);
  color: var(--text-primary);
}

.si-replace__tag {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-replace__text {
  min-width: 0;
  overflow-wrap: anywhere;
}

.si-replace__arrow {
  padding-left: var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* ── Evidence ────────────────────────────────────────────── */
.si-evidence {
  margin-top: var(--space-3);
  font-size: var(--font-size-sm);
}

.si-evidence__summary {
  cursor: pointer;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}

.si-evidence__quote {
  margin: var(--space-2) 0 0;
  padding-left: var(--space-3);
  border-left: 2px solid var(--border-color);
  color: var(--text-secondary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.si-evidence__sources {
  list-style: none;
  margin: var(--space-2) 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.si-evidence__source {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--space-2);
}

.si-evidence__source .si-evidence__quote {
  margin: 0;
  border-left: none;
  padding-left: 0;
}

.si-linkbtn {
  border: none;
  background: none;
  padding: 0;
  font-size: var(--font-size-xs);
  color: var(--accent-color);
  cursor: pointer;
  text-decoration: underline;
  text-underline-offset: 2px;
}

/* ── Memory tab ──────────────────────────────────────────── */
.si-membar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
}

.si-membar__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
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

.si-membar__btn {
  flex-shrink: 0;
}

.si-checkup {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
  background: var(--bg-tertiary);
  font-size: var(--font-size-sm);
}

.si-checkup__at {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-checkup__stats {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-4);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.si-checkup__items {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.si-checkup__group-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.si-checkup__group-n {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-memgroup__title {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted);
}

.si-memgroup__count {
  padding: 0 var(--space-1);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
}

.si-memory__meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  padding: 0 var(--space-4);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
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

/* ── History ─────────────────────────────────────────────── */
.si-history {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.si-hgroup {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  overflow: hidden;
}

.si-hgroup__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border-color);
}

.si-hgroup__name {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-hgroup__at {
  flex: 1;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-hgroup__revert {
  flex-shrink: 0;
}

.si-timeline {
  list-style: none;
  margin: 0;
  padding: 0;
}

.si-timeline__row + .si-timeline__row {
  border-top: 1px solid var(--border-color);
}

.si-timeline__line {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-4);
  cursor: pointer;
  min-height: calc(34 * var(--dp));
}

.si-timeline__line:hover {
  background: var(--bg-tertiary);
}

.si-timeline__dot {
  flex-shrink: 0;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-muted);
}

.si-timeline__dot.is-apply {
  background: var(--color-green);
}

.si-timeline__dot.is-revert {
  background: var(--color-yellow);
}

.si-timeline__at {
  flex-shrink: 0;
  /* A fixed 4.5em column wrapped English "3 days ago" onto two lines; grow to
     fit instead and keep the summary as the only flexible column. */
  min-width: 4.5em;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-timeline__summary {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.si-version {
  padding: var(--space-3) var(--space-4) var(--space-4);
  background: var(--bg-tertiary);
}

.si-version__loading {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.si-version__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
}

.si-version__title {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-version__legend {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-version__actions {
  margin-top: var(--space-3);
}

.si-diff {
  margin: 0;
  max-height: 360px;
  overflow: auto;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: 1.5;
}

.si-diff code {
  display: block;
  padding: var(--space-2) 0;
}

.si-diff.is-plain code {
  padding: var(--space-2) var(--space-3);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.diff-line {
  display: block;
  padding: 0 var(--space-3);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-secondary);
}

.diff-line--add {
  background: var(--diff-add-bg);
  box-shadow: inset 3px 0 0 var(--diff-add-accent);
  color: var(--text-primary);
}

.diff-line--del {
  background: var(--diff-del-bg);
  box-shadow: inset 3px 0 0 var(--diff-del-accent);
  color: var(--text-primary);
}

.diff-line--ctx {
  color: var(--text-muted);
}
</style>
