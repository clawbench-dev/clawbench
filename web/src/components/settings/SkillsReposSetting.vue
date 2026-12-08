<template>
  <!-- Remote git skill sources, one list with a per-row scope switch. A repo
       is either global (every project sees it) or scoped to the project
       selected in the workspace; the two scopes are written through different
       endpoints because only the project one can be scoped by the project
       cookie. There are deliberately no separate "global" / "project" cards:
       one list, one switch per row. -->
  <div class="skills-repos-setting">
    <div
      v-for="(row, idx) in rows"
      :key="row.repo.url + idx"
      class="skills-repo"
    >
      <div class="skills-repo-head">
        <!-- The host/path above the URL is what tells two repos apart. The
             URL itself is long and gets ellipsized on narrow screens, so the
             readable name is on its own line and is never truncated. -->
        <div class="skills-repo-id">
          <span class="skills-repo-name">{{ row.name }}</span>
          <span class="skills-repo-url" :title="row.repo.url" dir="auto">{{ row.repo.url }}</span>
        </div>
        <span v-if="row.repo.has_token" class="skills-repo-badge">
          <KeyRound :size="12" />
          {{ t('settings.items.skillsRepoTokenSet') }}
        </span>
        <!-- Scope switch. Both directions allowed: it is the only way to change
             a repo's scope (see onScopeChange). -->
        <label class="skills-scope" :title="t('settings.items.skillsRepoProjectOnlyDesc')">
          <span class="settings-item__switch">
            <input
              type="checkbox"
              class="settings-item__switch-input"
              :checked="row.projectOnly"
              :disabled="!canScopeToProject || reposSaving || projectReposSaving"
              @change="onScopeChange(row, ($event.target as HTMLInputElement).checked)"
            />
            <span class="settings-item__switch-track"></span>
          </span>
          <span class="skills-scope-label">{{ t('settings.items.skillsRepoProjectOnly') }}</span>
        </label>
        <button class="fbtn" @click="removeRow(row)">
          <Trash2 :size="13" />
          {{ t('settings.items.skillsRepoRemove') }}
        </button>
      </div>
      <div v-if="row.repo.last_error" class="skills-repo-error">
        <AlertCircle :size="13" />
        <span>{{ row.repo.last_error }}</span>
      </div>
      <!-- Token is write-only: the server reports only has_token, so this
           field starts empty and means "replace the stored token". -->
      <input
        v-model="rowTokens[keyOf(row)]"
        class="skills-input"
        type="password"
        autocomplete="off"
        :placeholder="t('settings.items.skillsRepoTokenPlaceholder')"
      />
    </div>

    <div v-if="rows.length === 0" class="skills-repos-hint">
      {{ t('settings.items.skillsReposEmpty') }}
    </div>

    <div v-if="!canScopeToProject" class="skills-repos-hint">
      {{ t('settings.items.skillsReposProjectHint') }}
    </div>

    <div v-if="currentProjectName" class="skills-repos-project-name">
      {{ t('settings.items.skillsReposProjectName', { path: currentProjectName }) }}
    </div>

    <div class="skills-repo-add">
      <input
        v-model="newRepoUrl"
        class="skills-input"
        :placeholder="t('settings.items.skillsRepoUrlPlaceholder')"
      />
      <input
        v-model="newRepoToken"
        class="skills-input"
        type="password"
        autocomplete="off"
        :placeholder="t('settings.items.skillsRepoTokenPlaceholder')"
      />
      <label
        class="skills-scope"
        :title="
          canScopeToProject
            ? t('settings.items.skillsRepoProjectOnlyDesc')
            : t('settings.items.skillsReposProjectHint')
        "
      >
        <span class="settings-item__switch">
          <input
            v-model="newRepoProjectOnly"
            type="checkbox"
            class="settings-item__switch-input"
            :disabled="!canScopeToProject"
          />
          <span class="settings-item__switch-track"></span>
        </span>
        <span class="skills-scope-label">{{ t('settings.items.skillsRepoProjectOnly') }}</span>
      </label>
      <button
        class="fbtn fbtn-primary"
        :disabled="!newRepoUrl.trim() || reposSaving || projectReposSaving"
        @click="addRepo"
      >
        {{ t('settings.items.skillsRepoAdd') }}
      </button>
    </div>

    <!-- Manual sync + status. The button syncs the scope the user is looking
         at: with a project selected it pulls that project's repos too (and
         reports only their failures); otherwise it pulls the global ones. -->
    <div class="skills-sync">
      <button class="fbtn" :disabled="refreshing" @click="refresh">
        <LoadingIndicator v-if="refreshing" size="sm" inline class="skills-spin" />
        <RefreshCw v-else :size="13" />
        {{ refreshing ? t('settings.items.skillsRefreshing') : t('settings.items.skillsRefresh') }}
      </button>
      <span v-if="lastSyncText" class="skills-sync-meta">{{ lastSyncText }}</span>
    </div>

    <div v-if="mergedError" class="skills-error">
      <AlertCircle :size="13" />
      <span>{{ mergedError }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, KeyRound, RefreshCw, Trash2 } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import '@/assets/modal-footer-btn.css'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import {
  useSkillsState,
  loadSkills,
  refreshSkills,
  saveProjectRepos,
  type RepoRow,
} from '@/composables/useSkillsState'

/** One row of the visible list: the repo plus its scope. */
interface RepoListRow {
  repo: RepoRow
  projectOnly: boolean
  /** Precomputed readable name; the URL is parsed once per row, not per render. */
  name: string
}

const { t } = useI18n()
const { getServerValueWithDefault, setServerValue } = useSettingsConfig()
const {
  repos,
  projectRepos,
  projectID,
  projectPath,
  lastSyncAt,
  refreshing,
  projectRefreshing,
  syncError,
  projectSyncError,
  reposError,
  reposSaving,
  projectReposError,
  projectReposSaving,
} = useSkillsState()

const rowTokens = ref<Record<string, string>>({})
const newRepoUrl = ref('')
const newRepoToken = ref('')
/** Scope chosen for the NEXT added repo (the add-row's switch). */
const newRepoProjectOnly = ref(false)

/** The list the user sees: global repos first, then this project's. */
const rows = computed<RepoListRow[]>(() => [
  ...repos.value.map((repo) => ({ repo, projectOnly: false, name: repoName(repo.url) })),
  ...projectRepos.value.map((repo) => ({ repo, projectOnly: true, name: repoName(repo.url) })),
])

/** Targeting a project needs a selected one: the server scopes by cookie. */
const canScopeToProject = computed(() => projectID.value > 0)

/** Last path segment, for the "current project" line. */
const currentProjectName = computed(() => {
  const parts = projectPath.value.split(/[\\/]/).filter(Boolean)
  return parts.length ? parts[parts.length - 1] : projectPath.value
})

/**
 * Readable repo name — the host plus every path segment ("github.com/org/skills"):
 * the last segment alone is ambiguous when several repos share a repo name
 * (org/skills vs team/skills). Handles https URLs, ssh URLs
 * (git@host:org/repo.git) and local bare paths alike; ".git" and any trailing
 * "/" are dropped. Used as the untruncated title line; the raw URL stays below.
 */
function repoName(url: string): string {
  let s = url.trim().replace(/\/+$/, '')
  s = s.replace(/\.git$/i, '')
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(s)) {
    s = s.replace(/^[a-z][a-z0-9+.-]*:\/\//i, '')
    const slash = s.indexOf('/')
    if (slash >= 0) s = s.slice(0, slash) + s.slice(slash).replace(':', '/')
  } else {
    // scp-like ssh separates host from path with ':' (git@host:org/repo).
    const at = s.indexOf('@')
    if (at >= 0 && (s.indexOf('/') < 0 || at < s.indexOf('/'))) s = s.slice(at + 1)
    s = s.replace(/^([^/]*):\/?/, '$1/')
  }
  return s.replace(/^\/+/, '').replace(/\/{2,}/g, '/')
}

const lastSyncText = computed(() => {
  if (!lastSyncAt.value) return ''
  const d = new Date(lastSyncAt.value * 1000)
  return t('settings.items.skillsLastSync', { time: d.toLocaleString() })
})

/**
 * Token fields are keyed by URL + scope. Index would break as soon as a row is
 * removed (the typed token would jump to its neighbour), and the URL alone
 * would collide when the same repo is configured globally and for the
 * project.
 */
function keyOf(row: RepoListRow): string {
  return (row.projectOnly ? 'p:' : 'g:') + row.repo.url
}

const mergedError = computed(
  () => reposError.value || projectReposError.value || syncError.value || projectSyncError.value,
)

function load() {
  rowTokens.value = {}
  return loadSkills(getServerValueWithDefault('skills.enabled') !== false)
}

/**
 * Persist the whole GLOBAL repo list. The endpoint replaces the array
 * wholesale, so every mutation sends the full list — including any tokens the
 * user typed in the per-row fields. The server keeps project-scoped entries
 * intact, so this cannot unscoped a project repo.
 *
 * Returns true when the server accepted the list. Callers that add a repo need
 * this to decide whether to kick a sync (a failed save must not).
 */
async function saveRepos(next: RepoRow[], tokens: Record<string, string>): Promise<boolean> {
  reposSaving.value = true
  reposError.value = ''
  const prev = repos.value
  try {
    const payload = next.map((r) => ({
      url: r.url,
      slug: r.slug,
      // Empty means "keep the stored token" (the field never round-trips one).
      token: tokens['g:' + r.url] || '',
    }))
    await setServerValue('skills.repos', payload)
    // Mirror only after the server accepted it: SkillsReposSetting tests drive
    // the global list through this patch, and a rejected list must leave the
    // rows exactly as they were.
    repos.value = next
    return true
  } catch (err) {
    repos.value = prev
    reposError.value = err instanceof Error ? err.message : String(err)
    return false
  } finally {
    reposSaving.value = false
  }
}

/** Same flow as the global list, but scoped to the current project. */
async function saveCurrentProjectRepos(
  next: RepoRow[],
  tokens: Record<string, string>,
): Promise<boolean> {
  const saved = await saveProjectRepos(
    next,
    Object.fromEntries(
      next.map((r, idx) => [idx, tokens['p:' + r.url] || ''] as const),
    ),
  )
  if (saved) await load()
  return saved
}

async function addRepo() {
  const url = newRepoUrl.value.trim()
  if (!url) return
  // A new repo's token is taken from the add-row field; per-row tokens are
  // keyed by URL and would not line up with the appended entry.
  const entry: RepoRow = { url, slug: '', has_token: newRepoToken.value !== '' }
  if (newRepoProjectOnly.value && canScopeToProject.value) {
    const tokens = { ...rowTokens.value, ['p:' + url]: newRepoToken.value }
    rowTokens.value = tokens
    if (!(await saveCurrentProjectRepos([...projectRepos.value, entry], tokens))) return
  } else {
    const tokens = { ...rowTokens.value, ['g:' + url]: newRepoToken.value }
    rowTokens.value = tokens
    if (!(await saveRepos([...repos.value, entry], tokens))) return
    await load()
  }
  newRepoUrl.value = ''
  newRepoToken.value = ''
  // A newly added repo has no local checkout yet: the config write only
  // persists it (the server deliberately does not clone during a save, which
  // would put network IO behind the config write lock). Sync now so the new
  // remote is cloned and scanned immediately — same path as the manual
  // button, so the user gets the spinner and any per-repo error inline.
  await refresh()
}

async function removeRow(row: RepoListRow) {
  if (row.projectOnly) {
    await saveCurrentProjectRepos(
      projectRepos.value.filter((r) => r.url !== row.repo.url),
      rowTokens.value,
    )
    return
  }
  if (await saveRepos(repos.value.filter((r) => r.url !== row.repo.url), rowTokens.value)) {
    await load()
  }
}

/**
 * Move a repo between the two lists. Both directions are supported: the switch
 * is the ONLY way to change a repo's scope, so a one-way switch would make a
 * wrong choice unfixable without removing and re-adding the row.
 *
 * The source list is written first, so a failed write leaves the repo listed
 * exactly once (in its old scope) rather than duplicated in both.
 */
async function onScopeChange(row: RepoListRow, projectOnly: boolean) {
  if (projectOnly === row.projectOnly) return
  if (!canScopeToProject.value) return
  const token = rowTokens.value[keyOf(row)] || ''
  if (projectOnly) {
    const saved = await saveRepos(
      repos.value.filter((r) => r.url !== row.repo.url),
      rowTokens.value,
    )
    if (!saved) return
    await saveCurrentProjectRepos(
      [...projectRepos.value.filter((r) => r.url !== row.repo.url), { ...row.repo, has_token: row.repo.has_token || !!token }],
      { ...rowTokens.value, ['p:' + row.repo.url]: token },
    )
    return
  }
  const saved = await saveCurrentProjectRepos(
    projectRepos.value.filter((r) => r.url !== row.repo.url),
    rowTokens.value,
  )
  if (!saved) return
  if (
    await saveRepos(
      [...repos.value.filter((r) => r.url !== row.repo.url), { ...row.repo, has_token: row.repo.has_token || !!token }],
      { ...rowTokens.value, ['g:' + row.repo.url]: token },
    )
  ) {
    await load()
  }
}

/**
 * Sync the scope the user is looking at: with a project selected the project's
 * repos are pulled too, otherwise only the global ones. Reload even on a
 * per-repo failure: a partial sync still updated whatever remotes succeeded,
 * and the list must show that.
 */
async function refresh() {
  const scope = canScopeToProject.value ? 'project' : undefined
  refreshing.value = true
  projectRefreshing.value = scope === 'project'
  try {
    await refreshSkills(scope)
  } finally {
    refreshing.value = false
    projectRefreshing.value = false
  }
  await load()
}

onMounted(load)
</script>

<style scoped>
.skills-repos-setting {
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.skills-repos-project-name {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.skills-repos-hint {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  padding: var(--space-4) var(--space-5);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
}
.skills-repo {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-5) var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
}
.skills-repo-head {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  flex-wrap: wrap;
}
.skills-repo-id {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: calc(2 * var(--dp));
}
/* The name is the identity of the row: never ellipsized, it wraps instead so
   the whole "host/org/repo" is readable even on a phone. */
.skills-repo-name {
  font-family: var(--font-mono);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  word-break: break-all;
}
.skills-repo-url {
  min-width: 0;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.skills-repo-badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  padding: var(--space-1) var(--space-4);
  border-radius: var(--radius-full);
  color: var(--color-success);
  background: color-mix(in srgb, var(--color-success) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--color-success) 35%, transparent);
}
/* Scope switch. Geometry comes from the shared .settings-item__switch input
   rules; this only lays the label beside it. */
.skills-scope {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  flex-shrink: 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.skills-scope-label {
  white-space: nowrap;
}
/* Same field geometry as the directory card (see SkillsDirsSetting). */
.skills-input {
  flex: 1;
  min-width: calc(150 * var(--dp));
  box-sizing: border-box;
  height: calc(30 * var(--dp));
  padding: 0 var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
}
.skills-input:focus {
  outline: none;
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring);
}
/* Keep the inline spinner the button's own colour. */
.skills-spin {
  --li-color: currentColor;
}
.skills-repo-error,
.skills-error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
.skills-repo-add {
  display: flex;
  gap: var(--space-4);
  flex-wrap: wrap;
  align-items: center;
}
.skills-sync {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  flex-wrap: wrap;
}
.skills-sync-meta {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
</style>
