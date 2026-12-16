<template>
  <div class="si-panel">
    <ActionBar class="list-header" mode="menu" size="header" v-tip>
      <div class="si-breadcrumb">
        <Lightbulb :size="14" class="panel-header-icon" />
        <span>{{ t('nav.selfImprove') }}</span>
      </div>
      <!-- The bar takes the room the breadcrumb leaves and pushes its button to
           the trailing edge (same arrangement as TaskListPage's header). -->
      <ActionBar class="si-header-actions" mode="menu" align="end" size="header" v-tip>
        <RefreshButton
          :size="16"
          class="header-btn"
          :loading="loading"
          :disabled="loading"
          :title="t('selfImprove.refresh')"
          @click="refreshAll"
        />
      </ActionBar>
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

        <!-- 整理进度：一共多少会话、整理了多少、还剩多少。读不到计数时
             整块不画（组件里判断），不要显示一个假的 0。 -->
        <WorkProgress
          v-if="statusLoaded && !statusError"
          :pending="status.pending ?? 0"
          :improved="status.improved ?? 0"
          :counts-known="status.countsKnown === true"
          :progress="status.progress ?? null"
        />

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
              <span class="si-membar__hint">{{ t('selfImprove.memory.hint') }}</span>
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
                        class="si-litebtn is-primary"
                        type="button"
                        :disabled="savingMemory || !editDraft.trim() || editDraft.trim() === m.content"
                        data-action="save-memory"
                        @click.stop="saveMemory(m)"
                      >{{ t('common.save') }}</button>
                      <button
                        class="si-litebtn"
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
                        class="icon-btn is-danger"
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
               都摆在这里，带一个标签说是谁删的。到期（默认 7 天）才会真删。 -->
          <div v-if="deletedMemories.length" class="si-memgroup si-memgroup--deleted" data-deleted-memories>
            <h3 class="si-memgroup__title">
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
                class="icon-btn is-danger si-memgroup__clear"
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
                class="si-card si-memory"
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
                  @click="beginEditSkill(s)"
                >
                  <div class="si-card__head is-static">
                    <span class="si-card__skill">{{ s.name }}</span>
                  </div>
                  <p v-if="editingSkill !== s.name" class="si-card__body">{{ s.description || '—' }}</p>

                  <div v-if="editingSkill === s.name" class="si-memory__edit" @click.stop>
                    <label class="si-skill__edit-row">
                      <span class="si-skill__edit-label">{{ t('selfImprove.skill.editDescLabel') }}</span>
                      <textarea
                        v-model="skillDescDraft"
                        class="si-memory__input"
                        rows="2"
                        :maxlength="300"
                        data-skill-desc-input
                      ></textarea>
                    </label>
                    <label class="si-skill__edit-row">
                      <span class="si-skill__edit-label">{{ t('selfImprove.skill.editNameLabel') }}</span>
                      <input
                        v-model="skillNameDraft"
                        class="si-skill__input"
                        type="text"
                        :maxlength="64"
                        data-skill-name-input
                      />
                    </label>
                    <div class="si-card__actions">
                      <button
                        class="si-litebtn is-primary"
                        type="button"
                        :disabled="savingSkill || !skillDescDraft.trim()"
                        data-action="save-skill"
                        @click.stop="saveSkill(s)"
                      >{{ t('common.save') }}</button>
                      <button
                        class="si-litebtn"
                        type="button"
                        data-action="cancel-edit-skill"
                        @click.stop="cancelEditSkill"
                      >
                        {{ t('common.cancel') }}
                      </button>
                    </div>
                  </div>
                  <div v-else class="si-card__foot">
                    <div class="si-card__actions">
                      <button
                        class="icon-btn"
                        type="button"
                        :disabled="savingSkill"
                        :title="t('selfImprove.skill.edit')"
                        :aria-label="t('selfImprove.skill.edit')"
                        data-action="edit-skill"
                        @click.stop="startEditSkill(s)"
                      >
                        <Pencil :size="14" />
                      </button>
                      <button
                        class="icon-btn is-danger"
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
               到期（默认 7 天）才真删，期间的可以恢复。 -->
          <div v-if="deletedSkills.length" class="si-memgroup si-memgroup--deleted" data-deleted-skills>
            <h3 class="si-memgroup__title">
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
                class="icon-btn is-danger si-memgroup__clear"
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
                class="si-card si-skill"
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
                </div>
              </li>
            </ul>
          </div>

        </section>
      </template>
    </div>

    <!-- Footer 固定在面板底部（不随 .si-body 滚动）：手动触发一次整理
         (design 10)。运行中显示秒表并禁用；结束后在按钮旁给出这次的结果
         （新增 N 条 / 没有新建议 / 失败原因），而不是只让「上次整理」那行
         悄悄变一下。 -->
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
          class="fbtn si-runbar__btn"
          type="button"
          :disabled="!statusLoaded || statusError || !status.enabled || !status.modelConfigured || running"
          :title="statusLoaded && !status.modelConfigured ? t('selfImprove.run.modelMissing') : ''"
          data-action="run-now"
          @click="startRun"
        >
          <component :is="running ? LoaderCircle : Play" :size="13" :class="{ 'si-spin': running }" />
          <span v-if="running" class="si-runbar__label" data-run-elapsed>
            {{ t('selfImprove.run.running', { s: runElapsed }) }}
          </span>
          <span v-else class="si-runbar__label">{{ t('selfImprove.run.button') }}</span>
        </button>
      </div>
    </footer>

  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Lightbulb, CheckCircle2, Trash2,
  Folder, Globe, LoaderCircle, AlertCircle,
  Brain, Play, Pencil, Sparkles, RotateCcw, ChevronDown,
} from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LastRunLine from './LastRunLine.vue'
import WorkProgress from './WorkProgress.vue'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { useDataRefresh } from '@/composables/useDataRevision'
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
  restoreDeletedSkill,
  restoreMemory,
  updateSkill,
  fetchStatusStrict,
  runNow,
  setSelfImproveProjectRoot,
  updateMemory,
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
  deletedByKey,
  isStale,
  memoryKindKey,
  memoryScopeKey,
  type PanelTab,
} from '@/plugins/selfimprove/helpers'

const props = defineProps<{ active?: boolean }>()
const emit = defineEmits<{ 'open-settings': [] }>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const { status, statusLoaded, running } = useSelfImprove()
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

// ── Memory tab ─────────────────────────────────────────────────────────────
const editingMemory = ref('')
const editDraft = ref('')
const savingMemory = ref(false)
/** 正在清空回收站（记忆和技能共用这一个忙碌标记） */
const clearingDeleted = ref(false)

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
  const g = groupMemories(liveMemories.value)
  return [
    ...(g.global.length ? [{ scope: 'global' as const, items: g.global }] : []),
    ...(g.project.length ? [{ scope: 'project' as const, items: g.project }] : []),
  ]
})
const memoryList = computed(() => liveMemories.value)



// 技能历史现在是弹窗（和记忆那边的历史弹窗对等）；面板只留「打开哪个技能」。

// 两个胶囊：记忆 / 技能。原来是五个（待审 / 已同意 / 已拒绝 / 记忆 / 技能），
// 那条审核队列没了——学习智能体边读边写，没有「待审」可言——所以这里只剩两个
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
  const g = {
    global: skillList.value.filter((s) => s.scope === 'global'),
    project: skillList.value.filter((s) => s.scope !== 'global'),
  }
  return [
    ...(g.global.length ? [{ scope: 'global' as const, items: g.global }] : []),
    ...(g.project.length ? [{ scope: 'project' as const, items: g.project }] : []),
  ]
})

// ── 技能改名 / 改简介 / 删除 ─────────────────────────────────
const editingSkill = ref('')
const skillDescDraft = ref('')
const skillNameDraft = ref('')
const savingSkill = ref(false)

function startEditSkill(s: ManagedSkill): void {
  editingSkill.value = s.name
  skillDescDraft.value = s.description
  skillNameDraft.value = s.name
}

/**
 * 点整张卡片也能进编辑。正在编辑的那张卡再点一次什么都不做——否则刚敲了
 * 一半的草稿会被「重新开始编辑」冲掉。
 */
function beginEditSkill(s: ManagedSkill): void {
  if (editingSkill.value === s.name) return
  startEditSkill(s)
}

function cancelEditSkill(): void {
  editingSkill.value = ''
  skillDescDraft.value = ''
  skillNameDraft.value = ''
}

async function saveSkill(s: ManagedSkill): Promise<void> {
  const desc = skillDescDraft.value.trim()
  if (!desc) return
  const nextName = skillNameDraft.value.trim()
  savingSkill.value = true
  try {
    await updateSkill(s.name, {
      description: desc,
      // Only send a name when it actually changed: the server treats a name as
      // "rename to this", and echoing the unchanged one would be a no-op move.
      ...(nextName && nextName !== s.name ? { name: nextName } : {}),
    })
    toast.show(t('selfImprove.skill.saved'), { icon: 'success', type: 'success' })
    cancelEditSkill()
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'skill update failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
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
    if (editingSkill.value === s.name) cancelEditSkill()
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
    toast.show(t('selfImprove.editTargetGone'), { icon: 'warning', type: 'error' })
  }
  if (editingSkill.value && !skillList.value.some((s) => s.name === editingSkill.value)) {
    cancelEditSkill()
    toast.show(t('selfImprove.editTargetGone'), { icon: 'warning', type: 'error' })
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

/** 点整张卡片也能进编辑（同 `beginEditSkill`：正在编辑时不再重置草稿）。 */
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

/* Takes the room the breadcrumb leaves, so its buttons sit on the trailing
   edge (same arrangement as TaskListPage's .list-header-actions). */
.si-header-actions {
  flex: 1 1 auto;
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
  gap: var(--space-2);
  margin-top: var(--space-3);
  padding: 0 var(--space-4) var(--space-3);
}

/* Inside the inline editor the box already has its own 8dp inset, so the
   action row must not indent a second time — the buttons would sit 8dp deeper
   than the textarea right above them. */
.si-memory__edit .si-card__actions {
  padding: 0;
}

/* Footer row: the meta text on the left, the row's icon actions flush right on
   the same line. The meta used to sit above a second full-width button row,
   which is what made every card read as three stacked bands. */
.si-card__foot {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0 var(--space-4) var(--space-3);
}

.si-card__foot .si-memory__meta {
  flex: 1;
  min-width: 0;
  padding: 0;
}

.si-card__foot .si-card__actions {
  margin-top: 0;
  margin-left: auto;
  padding: 0;
  gap: var(--space-1);
  flex-shrink: 0;
  flex-wrap: nowrap;
}

/* ── 轻量按钮 ───────────────────────────────────────────────
   卡片里的操作按钮（采纳/丢掉、编辑/删除、看历史…）用这一档：
   没有底色、没有描边，只有文字 + 图标，悬停才浮出一层浅底。
   原来它们和页脚的主操作一样是实心胶囊（.fbtn），一张卡片上摆两个
   灰块，读起来比卡片正文还重——**同一屏里主次分不开**是问题所在。
   页脚的主操作（现在处理一遍 / 应用）仍然是 .fbtn，那里该重。 */
.si-litebtn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  height: calc(22 * var(--dp));
  padding: 0 var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  box-sizing: border-box;
  user-select: none;
  transition: background-color var(--duration-base) ease, color var(--duration-base) ease;
}

.si-litebtn svg {
  flex-shrink: 0;
}

.si-litebtn:hover {
  background: var(--bg-tertiary);
  color: var(--text-primary);
}

/* 主操作也用同一档：只换文字色，不换形状。卡片里「采纳」比「丢掉」重一档
   就够了——实心色块留在页脚那类真正的主动作上。 */
.si-litebtn.is-primary {
  color: var(--accent-color);
}

.si-litebtn.is-primary:hover {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}

.si-litebtn:active {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}

.si-litebtn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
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
  align-items: baseline;
  gap: var(--space-3);
  padding: var(--space-1) var(--space-1) 0;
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

/* ── 技能卡 ──────────────────────────────────────────────── */
/* 编辑区里的两行（简介 / 名字）：标签在上、输入在下，和记忆那边「改一句话」
   的一行文本框同一个位置、同一副样子。 */
.si-skill__edit-row {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.si-skill__edit-label {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-skill__input {
  width: 100%;
  height: calc(24 * var(--dp));
  padding: 0 var(--space-4);
  font-size: var(--font-size-sm);
  font-family: var(--font-mono);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  outline: none;
}

.si-skill__input:focus {
  border-color: var(--accent-color);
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

</style>
