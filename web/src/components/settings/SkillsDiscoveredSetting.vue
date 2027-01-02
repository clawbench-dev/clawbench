<template>
  <!-- Discovered skills, in its own card so the configuration above (switch,
       directories, git sources) is not visually glued to a read-only listing. -->
  <div class="skills-discovered">
    <div class="skills-discovered__head">
      <span class="skills-discovered__count">
        {{ t('settings.items.skillsDiscovered', { count: filteredSkills.length }) }}
      </span>
      <!-- Wrapper is required: a fallthrough class on SearchInput merges onto
           its root (.search-pill), so sizing it directly needs this element. -->
      <div class="skills-discovered__search">
        <SearchInput
          v-model="query"
          :placeholder="t('settings.items.skillsSearchPlaceholder')"
        />
      </div>
      <!-- Pure-local rescan (no git IO). The git card owns "sync now"; this
           card owns "re-read the filesystem" — they are different actions. -->
      <button
        class="fbtn refresh-spin skills-discovered__rescan"
        :class="{ 'refresh-spin--active': rescanning }"
        :disabled="rescanning"
        @click="rescan"
      >
        <RefreshCw :size="14" />
        {{ rescanning ? t('settings.items.skillsRescanning') : t('settings.items.skillsRescan') }}
      </button>
    </div>

    <!-- Source chips: the same vocabulary the per-agent drawer filters by, so
         the same skill is called the same thing in both places. -->
    <div class="skills-discovered__filters">
      <CapabilityChips v-model="filter" :chips="chips" />
    </div>

    <!-- The skills market's actions live in the settings footer (Teleport);
         this wrapper only holds the sheet and its bookkeeping. -->
    <MarketSection
      ref="market"
      kind="skills"
      :installed-names="installedNames"
      @installed="onMarketInstalled"
    />

    <div class="skills-discovered__list settings-scroll-list">
      <div v-if="!skills.length" class="skills-discovered__empty">
        {{ t('settings.items.skillsEmpty') }}
      </div>
      <div v-else-if="!filteredSkills.length" class="skills-discovered__empty">
        {{ t('settings.items.skillsNoMatch', { query }) }}
      </div>

      <div
        v-for="s in filteredSkills"
        :key="s.path"
        class="skills-item"
        :class="{ 'is-shadowed': s.shadowed_by }"
      >
        <div class="skills-item-head">
          <span class="skills-item-name">{{ s.name }}</span>
          <!-- Native skills name their AI backend(s) on their own line below
               (icon + name, one chip each); every other source keeps its text
               label here. -->
          <span v-if="!s.backends?.length" class="skills-item-source">{{ sourceLabel(s) }}</span>
          <!-- The spec requires the frontmatter name to match the directory name;
               an agent resolves a skill by directory, so a mismatch means this
               skill cannot be offered as a slash command. -->
          <span
            v-if="s.name_mismatch"
            class="skills-item-warn"
            :title="t('settings.items.skillsNameMismatchDesc')"
          >
            <AlertTriangle :size="12" />
            {{ t('settings.items.skillsNameMismatch') }}
          </span>
          <!-- Two skills can share a name; the listing shows both, but only the
               winner is what "#name" resolves to. Without this label the two rows
               look identical and the user cannot tell which one is live. -->
          <!-- Skills have no version: an update is "the source's content hash
               changed", so the badge says so without inventing a number. -->
          <span v-if="rowUpdate(s.name)" class="skills-item-update" data-skill-update>
            <CircleArrowUp :size="12" />
            {{ t('settings.items.marketUpdateAvailableNoVersion') }}
          </span>
          <span
            v-if="s.shadowed_by"
            class="skills-item-shadowed"
            :title="t('settings.items.skillsShadowedDesc', { path: s.shadowed_by })"
          >
            {{ t('settings.items.skillsShadowed') }}
          </span>
          <!-- Delete: only for copies that live on this machine and are not
               recreated by a sync (market installs, user directories). Icon
               only — the row already carries the name, source and path. -->
          <button
            v-if="s.deletable"
            type="button"
            class="icon-btn icon-btn--danger skills-item-delete"
            :disabled="deletingPath !== null"
            :title="t('settings.items.skillsDelete')"
            :aria-label="t('settings.items.skillsDelete')"
            data-skill-delete
            @click="removeSkill(s)"
          >
            <Trash2 :size="14" />
          </button>
        </div>
        <!-- One chip per backend, wrapping when the line runs out of width. No
             "agent"/"backend" prefix: the icon already says which tool it is. -->
        <div v-if="s.backends?.length" class="skills-item-backends">
          <span v-for="b in s.backends" :key="b" class="skills-backend-chip">
            <AgentIcon :backend="b" size="sm" />
            {{ getBackendDisplayName(b) }}
          </span>
        </div>
        <div class="skills-item-desc">{{ s.description }}</div>
        <div v-if="rowUpdate(s.name)" class="skills-item-update-action">
          <button
            type="button"
            class="fbtn"
            :disabled="updatingName !== null"
            data-skill-update-action
            @click="updateSkill(s.name)"
          >
            <component :is="updatingName === s.name ? LoaderCircle : CircleArrowUp" :size="13" :class="{ 'skills-spin': updatingName === s.name }" />
            {{ updatingName === s.name ? t('settings.items.marketUpdating') : t('settings.items.marketUpdate') }}
          </button>
        </div>
        <!-- Jump affordance, same contract as chat path annotations: the path
             verifies asynchronously, is clickable only when it exists, and the
             jump records a return origin so Back comes back to this page. -->
        <button
          class="skills-item-path"
          type="button"
          :disabled="!exists(s.path)"
          :title="exists(s.path) ? t('settings.items.skillsOpenPath') : t('settings.items.skillsPathMissing')"
          @click="openPath(s.path)"
        >
          <span class="skills-item-path__text">{{ s.path }}</span>
          <FolderOpen :size="12" class="skills-item-path__icon" />
        </button>
      </div>
    </div>

    <!-- Directories that look like a skill (they contain SKILL.md) but failed
         to load. Collapsed by default: it is a diagnostic, not the main list,
         but without it a broken skill just silently disappears. -->
    <div v-if="skipped.length" class="skills-skipped">
      <button class="skills-skipped__toggle" type="button" @click="showSkipped = !showSkipped">
        <ChevronRight :size="12" :class="{ 'is-open': showSkipped }" />
        {{ t('settings.items.skillsSkipped', { count: skipped.length }) }}
      </button>
      <ul v-if="showSkipped" class="skills-skipped__list">
        <li v-for="s in skipped" :key="s.path" class="skills-skipped__item">
          <span class="skills-skipped__path">{{ s.path }}</span>
          <span class="skills-skipped__reason">{{ skippedReason(s.reason) }}</span>
        </li>
      </ul>
    </div>

    <!-- 本地目录与 Git 仓库的维护收进各自独立的抽屉，入口放在设置页常驻底栏
         （与「从市场添加」「检查更新」同一条栏）。 -->
    <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
      <div class="skills-discovered__actions">
        <button
          type="button"
          class="fbtn fbtn--lg"
          data-skills-dirs-open
          @click="dirsDrawer.open()"
        >
          <FolderOpen :size="14" />
          {{ t('settings.items.skillsDirsAdd') }}
        </button>
        <button
          type="button"
          class="fbtn fbtn--lg"
          data-skills-repos-open
          @click="reposDrawer.open()"
        >
          <GitBranch :size="14" />
          {{ t('settings.items.skillsReposAdd') }}
        </button>
      </div>
    </Teleport>

    <BottomSheet :open="dirsDrawer.effectiveOpen.value" auto @close="dirsDrawer.close()">
      <template #header>
        <FolderOpen :size="16" class="bs-header-icon" />
        <span class="bs-header-title">{{ t('settings.items.skillsDirs') }}</span>
      </template>
      <SkillsDirsSetting />
    </BottomSheet>

    <BottomSheet :open="reposDrawer.effectiveOpen.value" auto @close="reposDrawer.close()">
      <template #header>
        <GitBranch :size="16" class="bs-header-icon" />
        <span class="bs-header-title">{{ t('settings.items.skillsRepos') }}</span>
      </template>
      <SkillsReposSetting />
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, ChevronRight, CircleArrowUp, FolderOpen, GitBranch, LoaderCircle, RefreshCw, Trash2 } from 'lucide-vue-next'
import SearchInput from '@/components/common/SearchInput.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import MarketSection from '@/components/settings/MarketSection.vue'
import CapabilityChips from '@/components/settings/CapabilityChips.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SkillsDirsSetting from '@/components/settings/SkillsDirsSetting.vue'
import SkillsReposSetting from '@/components/settings/SkillsReposSetting.vue'
import { useTabDrawer } from '@/composables/useTabDrawer'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import { updateMarketItem } from '@/composables/useMarkets'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { useCapabilityFilter, type CapabilityKind } from '@/composables/useCapabilityFilter'
import { appLog } from '@/utils/appLog'
import '@/assets/modal-footer-btn.css'
import {
  useSkillsState,
  loadSkills,
  rescanSkills,
  deleteSkill,
  skillSourceLabel,
  type SkillRow,
} from '@/composables/useSkillsState'
import { getBackendDisplayName } from '@/utils/backendNames'
import { revealInFileManager, verifyFilePaths } from '@/composables/useFilePathAnnotation'

const { t } = useI18n()
const { skills, skipped, rescanning } = useSkillsState()

// ── Market ──
//
// The sheet compares the market's skill names against what the scanner found;
// after an install it calls loadSkills, which is what this list renders. The
// bar / sheet / update bookkeeping lives in MarketSection; what stays here is
// how a row acts on an available update (toast, no confirm dialog).
const market = ref<InstanceType<typeof MarketSection> | null>(null)
const { target: panelFooterTarget } = useSettingsPanelFooter()
// 抽屉跟设置页签绑定：切走即关，切回来不自动弹（与其它设置抽屉一致）。
const dirsDrawer = useTabDrawer('settings', { autoRestore: false })
const reposDrawer = useTabDrawer('settings', { autoRestore: false })
const updatingName = ref<string | null>(null)
const deletingPath = ref<string | null>(null)
const toast = useToast()
const dialog = useDialog()

const installedNames = computed(() => skills.value.map((s) => s.name))

async function onMarketInstalled() {
  await loadSkills()
}

/** True when 检查更新 flagged this skill (ledger key = the skill's name). */
function rowUpdate(name: string): boolean {
  return market.value?.findUpdate(name) !== undefined
}

async function updateSkill(name: string) {
  if (updatingName.value !== null) return
  updatingName.value = name
  try {
    await updateMarketItem('skills', name)
    toast.show(t('settings.items.marketUpdatedToast', { name, version: '' }).trim(), {
      icon: 'success',
      type: 'success',
    })
    market.value?.markUpdated(name)
    await loadSkills()
  } catch (err) {
    // Verbatim: "gone from the source" and a network failure need different
    // fixes, and the server's text says which.
    toast.show(t('settings.items.marketUpdateFailed', { error: err instanceof Error ? err.message : String(err) }), {
      type: 'error',
      duration: 6000,
    })
    appLog.w('SkillsDiscoveredSetting', 'market update failed', err)
  } finally {
    updatingName.value = null
  }
}

const showSkipped = ref(false)

/**
 * Delete one skill from disk. Confirms first (the directory goes for good,
 * nothing is recoverable), then lets the server remove it and reload the list.
 * A refusal (read-only source, path gone) is shown verbatim: the server says
 * which.
 */
async function removeSkill(s: SkillRow) {
  if (deletingPath.value !== null) return
  const ok = await dialog.confirm(t('settings.items.skillsDeleteConfirm', { name: s.name, path: s.path }), {
    title: t('settings.items.skillsDelete'),
    confirmText: t('settings.items.skillsDelete'),
    dangerous: true,
  })
  if (!ok) return
  deletingPath.value = s.path
  try {
    await deleteSkill(s.path)
    toast.show(t('settings.items.skillsDeleted', { name: s.name }), { icon: 'success', type: 'success' })
  } catch (err) {
    toast.show(err instanceof Error ? err.message : String(err), { type: 'error', duration: 6000 })
    appLog.w('SkillsDiscoveredSetting', 'skill delete failed', err)
  } finally {
    deletingPath.value = null
  }
}

// Stable codes from the server, localized here so the wire format never
// depends on the server's language. An unknown code falls back to itself.
function skippedReason(code: string): string {
  const key = `settings.items.skillsSkipReason_${code}`
  const text = t(key)
  return text === key ? code : text
}

/**
 * Source bucket for one row — the same vocabulary the per-agent drawer filters
 * by. 「系统内置」(shipped, embedded in the binary) and 「自我提升」(managed by
 * the self-improvement loop) are two separate buckets: the former is read-only,
 * the latter is rewritten by the loop.
 */
function kindOf(s: SkillRow): string {
  if (s.source_kind === 'user' && s.source_label === 'self-improve') return 'selfimprove'
  if (s.source_kind === 'shipped') return 'builtin'
  if (s.source_kind === 'app') return 'app'
  if (s.source_kind === 'user') return 'dir'
  if (s.source_kind === 'git') return 'git'
  if (s.source_kind === 'market') return 'market'
  if (s.source_kind === 'project') return 'project'
  return 'other'
}

const kinds = computed<CapabilityKind[]>(() => [
  { id: 'selfimprove', label: t('settings.items.capFilterSelfImprove') },
  { id: 'builtin', label: t('settings.items.capFilterBuiltin') },
  { id: 'app', label: t('settings.items.capFilterApp') },
  { id: 'dir', label: t('settings.items.capFilterMyDir') },
  { id: 'git', label: t('settings.items.capFilterGit') },
  { id: 'market', label: t('settings.items.capFilterMarket') },
  { id: 'project', label: t('settings.items.capFilterProject') },
  { id: 'other', label: t('settings.items.capFilterOtherAgent') },
])

// Search matches the name AND the description, like the per-agent drawer: the
// description is the only thing a user can search by when they cannot remember
// what a skill was called.
const {
  query,
  filter,
  chips,
  filtered: filteredSkills,
} = useCapabilityFilter<SkillRow>({
  rows: () => skills.value,
  kindOf,
  kinds: () => kinds.value,
  allLabel: () => t('settings.items.capFilterAll'),
  searchText: (s) => `${s.name} ${s.description ?? ''}`,
})

function sourceLabel(s: SkillRow): string {
  return skillSourceLabel(s, t)
}

async function rescan() {
  await rescanSkills()
}

// ── Path jump ──
//
// The click target is only enabled once the path is confirmed to exist, so a
// dead entry can never look clickable (the chat annotation contract). Paths are
// absolute and usually OUTSIDE the project root (~/.agents/skills, ~/.claude/…);
// the server stats absolute paths without project scoping, and the file manager
// browses them as ordinary directories, so this works for both cases.
const pathStates = ref<Record<string, 'file' | 'dir' | 'none'>>({})

function exists(p: string): boolean {
  return pathStates.value[p] === 'file' || pathStates.value[p] === 'dir'
}

onMounted(async () => {
  await loadSkills()
  await verifyPaths()
})

// The configuration card can add a source (a local dir is rescanned by the
// server on PATCH; a new git repo is synced right after being added), which
// reloads the shared skills list. Without re-verifying, the new entries' path
// buttons stay disabled — they were never verified — until the page reopens.
// Re-run whenever the path set actually changes, not on every list reload.
watch(
  () => skills.value.map((s) => s.path).join('\n'),
  () => { void verifyPaths() },
)

async function verifyPaths() {
  const paths = skills.value.map((s) => s.path)
  if (!paths.length) return

  // verifyFilePaths needs a container to mutate; give it an off-DOM node so we
  // can reuse its batching, caching and fallback logic without annotating the
  // live DOM (this list renders from reactive state, not from annotated HTML).
  const scratch = document.createElement('div')
  for (const p of paths) {
    const el = document.createElement('span')
    el.className = 'chat-file-path'
    el.setAttribute('data-file-path', p)
    scratch.appendChild(el)
  }
  await verifyFilePaths(paths, scratch)

  const next: Record<string, 'file' | 'dir' | 'none'> = {}
  for (const el of scratch.querySelectorAll<HTMLElement>('[data-file-path]')) {
    const p = el.getAttribute('data-file-path')
    const type = el.getAttribute('data-path-type')
    if (p && (type === 'file' || type === 'dir' || type === 'none')) next[p] = type
  }
  pathStates.value = next
}

function openPath(p: string) {
  if (!exists(p)) return
  // revealInFileManager (not navToFileInManager) because it records a return
  // origin through the navigation coordinator, so Back returns here.
  void revealInFileManager(p, 'settings')
}
</script>

<style scoped>
.skills-discovered {
  display: flex;
  flex-direction: column;
  /* 撑满设置页剩下的高度（SettingsCategory 的 --fill 模式把卡片一路 flex 下来）。 */
  flex: 1 1 auto;
  min-height: 0;
}
.skills-discovered__head {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
  border-bottom: 1px solid var(--border-color);
}
.skills-discovered__count {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
  white-space: nowrap;
}
/* The search box takes the remaining width; the rescan button stays compact. */
.skills-discovered__search {
  flex: 1;
  min-width: 0;
}
.skills-discovered__rescan {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
}
/* The rows live in one scroll container (see .settings-scroll-list in
   components.css); this only supplies their stacking/spacing, so the head
   (count, search, rescan) stays visible while the list scrolls. */
/* The market strip sits between the head (count/search/rescan) and the list: it
   is about getting skills, the list is about what is already there. */
.skills-discovered__filters {
  padding: var(--space-3) var(--space-7) var(--space-4);
  border-bottom: 1px solid var(--border-color);
}
.skills-discovered__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-height: 0;
  /* 列表吃掉页面剩下的高度、自己滚动：屏幕多高就多高，不再写死上限。
     共享类 .settings-scroll-list 的 360dp 上限用 max-height: none 盖掉。
     每条技能不压缩（flex-shrink: 0），否则内容一多行会被压扁。 */
  flex: 1 1 auto;
  max-height: none;
}
.skills-discovered__list > * {
  flex-shrink: 0;
}
/* 列表以外的那几块（头部、筛选、跳过的诊断）不许被压缩，只有列表吃剩余高度。 */
.skills-discovered > *:not(.skills-discovered__list) {
  flex-shrink: 0;
}
.skills-discovered__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}
.skills-discovered__actions .fbtn {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}
.skills-discovered__empty {
  padding: var(--space-6) var(--space-7);
  color: var(--text-muted);
  font-size: var(--font-size-md);
}
.skills-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-5) var(--space-7);
  position: relative;
}
.skills-item + .skills-item::before {
  content: '';
  position: absolute;
  top: 0;
  left: calc(16 * var(--dp));
  right: 0;
  height: 1px;
  background: var(--border-color);
}
.skills-item-head {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-wrap: wrap;
}
.skills-item-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.skills-item-source {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
}
/* Backend chips sit on their own line and wrap when the row is narrow. Each
   chip is icon + name with no prefix — the icon identifies the tool. */
.skills-item-backends {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
}
.skills-backend-chip {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  padding: 1px var(--space-4);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
}
.skills-item-warn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-full);
  color: var(--color-yellow);
  background: color-mix(in srgb, var(--color-yellow) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--color-yellow) 35%, transparent);
}
.skills-item-desc {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: var(--line-height-normal);
}
/* The path is a button, not a chip: it carries the jump affordance. Its look
   matches the chat path annotation (mono, faint fill) so the two read alike. */
.skills-item-path {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  align-self: flex-start;
  max-width: 100%;
  padding: 1px var(--space-3);
  border: none;
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-muted) 8%, transparent);
  color: var(--text-secondary);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  text-align: left;
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base);
}
.skills-item-path__text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.skills-item-path:not(:disabled):hover {
  background: color-mix(in srgb, var(--text-muted) 18%, transparent);
  color: var(--text-primary);
}
/* A path that failed verification keeps its text (still readable/copyable) but
   must not look clickable — same rule as the chat inert path chip. */
.skills-item-path:disabled {
  cursor: not-allowed;
  opacity: var(--opacity-disabled);
}
.skills-item-path__icon {
  flex-shrink: 0;
}
/* Market-installed skills: the badge sits with the other row labels, the action
   under the description so the row keeps a single line of controls. */
.skills-item-update {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  font-size: var(--font-size-xs);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  color: var(--color-yellow);
  border: 1px solid color-mix(in srgb, var(--color-yellow) 35%, transparent);
}
.skills-item-update-action {
  display: flex;
  gap: var(--space-3);
}
.skills-item-update-action .fbtn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--color-yellow);
}
.skills-spin {
  animation: skills-spin 1s linear infinite;
}
@keyframes skills-spin {
  to {
    transform: rotate(360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .skills-spin {
    animation-duration: 3s;
  }
}
/* A shadowed row stays in the list (the user needs to see everything that is
   installed) but is dimmed: "#name" resolves to a different copy. */
.skills-item.is-shadowed {
  opacity: 0.55;
}
.skills-item-shadowed {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  border: 1px dashed var(--border-color);
  white-space: nowrap;
}
/* Delete sits at the trailing edge of the head row (icon only). */
.skills-item-delete {
  margin-left: auto;
}
/* Diagnostics block: collapsed by default, sits after the main list. */
.skills-skipped {
  border-top: 1px solid var(--border-color);
  padding: var(--space-4) var(--space-7);
}
.skills-skipped__toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0;
  border: none;
  background: none;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.skills-skipped__toggle:hover {
  color: var(--text-secondary);
}
.skills-skipped__toggle svg {
  transition: transform var(--duration-fast) ease;
}
.skills-skipped__toggle svg.is-open {
  transform: rotate(90deg);
}
.skills-skipped__list {
  list-style: none;
  margin: var(--space-3) 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.skills-skipped__item {
  display: flex;
  align-items: baseline;
  gap: var(--space-4);
  font-size: var(--font-size-xs);
}
.skills-skipped__path {
  font-family: var(--font-mono);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}
.skills-skipped__reason {
  flex-shrink: 0;
  color: var(--color-yellow);
}
</style>
