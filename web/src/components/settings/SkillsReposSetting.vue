<template>
  <!-- Remote git skill sources, split by scope. A repo is either global (every
       project sees it) or scoped to the project selected in the workspace; the
       two lists are written through different endpoints because only the
       project one can be scoped by the project cookie. -->
  <div class="skills-repos-setting">
    <section class="skills-repos-group">
      <div class="skills-repos-group-head">
        <span class="skills-repos-group-title">{{ t('settings.items.skillsReposGlobal') }}</span>
        <span class="skills-repos-group-desc">{{ t('settings.items.skillsReposGlobalDesc') }}</span>
      </div>

      <div v-for="(repo, idx) in repos" :key="repo.url + idx" class="skills-repo">
        <div class="skills-repo-head">
          <span class="skills-repo-url">{{ repo.url }}</span>
          <span v-if="repo.has_token" class="skills-repo-badge">
            <KeyRound :size="12" />
            {{ t('settings.items.skillsRepoTokenSet') }}
          </span>
          <button class="fbtn" @click="removeRepo(idx)">
            <Trash2 :size="13" />
            {{ t('settings.items.skillsRepoRemove') }}
          </button>
        </div>
        <div v-if="repo.last_error" class="skills-repo-error">
          <AlertCircle :size="13" />
          <span>{{ repo.last_error }}</span>
        </div>
        <!-- Token is write-only: the server reports only has_token, so this
             field starts empty and means "replace the stored token". -->
        <input
          v-model="repoTokens[idx]"
          class="skills-input"
          type="password"
          autocomplete="off"
          :placeholder="t('settings.items.skillsRepoTokenPlaceholder')"
        />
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
        <button class="fbtn fbtn-primary" :disabled="!newRepoUrl.trim() || reposSaving" @click="addRepo">
          {{ t('settings.items.skillsRepoAdd') }}
        </button>
      </div>

      <!-- Manual sync + status. The button belongs to THIS section: it pulls
           the global remotes only, so a broken repo in some project cannot
           show up here. -->
      <div class="skills-sync">
        <button class="fbtn" :disabled="refreshing" @click="refresh">
          <LoadingIndicator v-if="refreshing" size="sm" inline class="skills-spin" />
          <RefreshCw v-else :size="13" />
          {{ refreshing ? t('settings.items.skillsRefreshing') : t('settings.items.skillsRefresh') }}
        </button>
        <span v-if="lastSyncText" class="skills-sync-meta">{{ lastSyncText }}</span>
      </div>

      <div v-if="reposError" class="skills-error">
        <AlertCircle :size="13" />
        <span>{{ reposError }}</span>
      </div>
      <div v-if="syncError" class="skills-error">
        <AlertCircle :size="13" />
        <span>{{ syncError }}</span>
      </div>
    </section>

    <section class="skills-repos-group">
      <div class="skills-repos-group-head">
        <span class="skills-repos-group-title">{{ t('settings.items.skillsReposProject') }}</span>
        <span class="skills-repos-group-desc">{{ t('settings.items.skillsReposProjectDesc') }}</span>
      </div>

      <div v-if="!projectID" class="skills-repos-hint">
        {{ t('settings.items.skillsReposProjectHint') }}
      </div>

      <template v-else>
        <div class="skills-repos-project-name">
          {{ t('settings.items.skillsReposProjectName', { path: projectName }) }}
        </div>

        <div v-for="(repo, idx) in projectRepos" :key="repo.url + idx" class="skills-repo">
          <div class="skills-repo-head">
            <span class="skills-repo-url">{{ repo.url }}</span>
            <span v-if="repo.has_token" class="skills-repo-badge">
              <KeyRound :size="12" />
              {{ t('settings.items.skillsRepoTokenSet') }}
            </span>
            <button class="fbtn" @click="removeProjectRepo(idx)">
              <Trash2 :size="13" />
              {{ t('settings.items.skillsRepoRemove') }}
            </button>
          </div>
          <div v-if="repo.last_error" class="skills-repo-error">
            <AlertCircle :size="13" />
            <span>{{ repo.last_error }}</span>
          </div>
          <input
            v-model="projectRepoTokens[idx]"
            class="skills-input"
            type="password"
            autocomplete="off"
            :placeholder="t('settings.items.skillsRepoTokenPlaceholder')"
          />
        </div>

        <div class="skills-repo-add">
          <input
            v-model="newProjectRepoUrl"
            class="skills-input"
            :placeholder="t('settings.items.skillsRepoUrlPlaceholder')"
          />
          <input
            v-model="newProjectRepoToken"
            class="skills-input"
            type="password"
            autocomplete="off"
            :placeholder="t('settings.items.skillsRepoTokenPlaceholder')"
          />
          <button
            class="fbtn fbtn-primary"
            :disabled="!newProjectRepoUrl.trim() || projectReposSaving"
            @click="addProjectRepo"
          >
            {{ t('settings.items.skillsRepoAdd') }}
          </button>
        </div>

        <div class="skills-sync">
          <button class="fbtn" :disabled="projectRefreshing" @click="refreshProject">
            <LoadingIndicator v-if="projectRefreshing" size="sm" inline class="skills-spin" />
            <RefreshCw v-else :size="13" />
            {{
              projectRefreshing
                ? t('settings.items.skillsRefreshing')
                : t('settings.items.skillsRefresh')
            }}
          </button>
        </div>

        <div v-if="projectReposError" class="skills-error">
          <AlertCircle :size="13" />
          <span>{{ projectReposError }}</span>
        </div>
        <div v-if="projectSyncError" class="skills-error">
          <AlertCircle :size="13" />
          <span>{{ projectSyncError }}</span>
        </div>
      </template>
    </section>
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

const repoTokens = ref<Record<number, string>>({})
const projectRepoTokens = ref<Record<number, string>>({})
const newRepoUrl = ref('')
const newRepoToken = ref('')
const newProjectRepoUrl = ref('')
const newProjectRepoToken = ref('')

/** Last path segment, for the "current project" line. */
const projectName = computed(() => {
  const parts = projectPath.value.split(/[\\/]/).filter(Boolean)
  return parts.length ? parts[parts.length - 1] : projectPath.value
})

const lastSyncText = computed(() => {
  if (!lastSyncAt.value) return ''
  const d = new Date(lastSyncAt.value * 1000)
  return t('settings.items.skillsLastSync', { time: d.toLocaleString() })
})

function load() {
  repoTokens.value = {}
  projectRepoTokens.value = {}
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
async function saveRepos(next: RepoRow[], tokens: Record<number, string>): Promise<boolean> {
  reposSaving.value = true
  reposError.value = ''
  try {
    const payload = next.map((r, idx) => ({
      url: r.url,
      slug: r.slug,
      // Empty means "keep the stored token" (the field never round-trips one).
      token: tokens[idx] || '',
    }))
    await setServerValue('skills.repos', payload)
    newRepoUrl.value = ''
    newRepoToken.value = ''
    await load()
    return true
  } catch (err) {
    reposError.value = err instanceof Error ? err.message : String(err)
    return false
  } finally {
    reposSaving.value = false
  }
}

async function addRepo() {
  const url = newRepoUrl.value.trim()
  if (!url) return
  // A new repo's token is taken from the add-row field; per-row tokens are
  // keyed by index and would not line up with the appended entry.
  const next = [...repos.value, { url, slug: '', has_token: newRepoToken.value !== '' }]
  const tokens = { ...repoTokens.value, [next.length - 1]: newRepoToken.value }
  repoTokens.value = tokens
  const saved = await saveRepos(next, tokens)
  if (!saved) return
  // A newly added repo has no local checkout yet: the config PATCH only
  // persists it (the server deliberately does not clone during a PATCH, which
  // would put network IO behind the config write lock). Sync now so the new
  // remote is cloned and scanned immediately — same path as the manual button,
  // so the user gets the spinner and any per-repo error inline.
  await refresh()
}

async function removeRepo(idx: number) {
  await saveRepos(repos.value.filter((_, i) => i !== idx), repoTokens.value)
}

async function refresh() {
  await refreshSkills()
  // Reload even on a per-repo failure: a partial sync still updated whatever
  // remotes did succeed, and the discovered list must show that.
  await load()
}

/** Same flow as the global card, but scoped to the current project. */
async function saveCurrentProjectRepos(next: RepoRow[], tokens: Record<number, string>): Promise<boolean> {
  const saved = await saveProjectRepos(next, tokens)
  if (saved) await load()
  return saved
}

async function addProjectRepo() {
  const url = newProjectRepoUrl.value.trim()
  if (!url) return
  const next = [...projectRepos.value, { url, slug: '', has_token: newProjectRepoToken.value !== '' }]
  const tokens = { ...projectRepoTokens.value, [next.length - 1]: newProjectRepoToken.value }
  projectRepoTokens.value = tokens
  const saved = await saveCurrentProjectRepos(next, tokens)
  if (!saved) return
  newProjectRepoUrl.value = ''
  newProjectRepoToken.value = ''
  await refreshProject()
}

async function removeProjectRepo(idx: number) {
  await saveCurrentProjectRepos(
    projectRepos.value.filter((_, i) => i !== idx),
    projectRepoTokens.value,
  )
}

async function refreshProject() {
  await refreshSkills('project')
  await load()
}

onMounted(load)
</script>

<style scoped>
.skills-repos-setting {
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}
.skills-repos-group {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.skills-repos-group-head {
  display: flex;
  align-items: baseline;
  gap: var(--space-5);
  flex-wrap: wrap;
}
.skills-repos-group-title {
  font-weight: var(--font-weight-semibold);
  font-size: var(--font-size-md);
  color: var(--text-primary);
}
.skills-repos-group-desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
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
}
.skills-repo-url {
  flex: 1;
  min-width: 0;
  font-family: var(--font-mono);
  font-size: var(--font-size-md);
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
