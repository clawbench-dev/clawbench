<template>
  <!-- The user's own skill directories. A list, because skills often live in
       several places (a personal collection plus a shared team checkout). Each
       row is an absolute path, like fonts.dir, plus a scope switch: OFF means
       every project sees it, ON means only the project selected in the
       workspace does. There is deliberately no separate global/project section
       — one list, one switch per row. -->
  <div class="skills-dirs-setting">
    <div class="skills-hint">{{ t('settings.items.skillsDirsDesc') }}</div>

    <div v-for="(row, idx) in rows" :key="row.dir + idx" class="skills-dir">
      <input
        class="skills-input"
        :value="row.dir"
        @change="onDirChange(row, ($event.target as HTMLInputElement).value)"
      />
      <!-- Scope switch. Both directions are allowed: it is the only way to
           change a row's scope, and a one-way switch turns a wrong choice into
           an unfixable one. -->
      <label class="skills-scope" :title="t('settings.items.skillsDirProjectOnlyDesc')">
        <span class="settings-item__switch">
          <input
            type="checkbox"
            class="settings-item__switch-input"
            :checked="row.projectOnly"
            :disabled="!canScopeToProject || dirsSaving || projectDirsSaving"
            @change="onScopeChange(row, ($event.target as HTMLInputElement).checked)"
          />
          <span class="settings-item__switch-track"></span>
        </span>
        <span class="skills-scope-label">{{ t('settings.items.skillsDirProjectOnly') }}</span>
      </label>
      <button class="fbtn" @click="removeRow(row)">
        <Trash2 :size="13" />
        {{ t('settings.items.skillsRepoRemove') }}
      </button>
    </div>

    <div v-if="!canScopeToProject" class="skills-hint">
      {{ t('settings.items.skillsDirProjectOnlyNoProject') }}
    </div>

    <div class="skills-dir-add">
      <input
        v-model="newDir"
        class="skills-input"
        :placeholder="t('settings.items.skillsDirPlaceholder')"
      />
      <label
        class="skills-scope"
        :title="
          canScopeToProject
            ? t('settings.items.skillsDirProjectOnlyDesc')
            : t('settings.items.skillsDirProjectOnlyNoProject')
        "
      >
        <span class="settings-item__switch">
          <input
            v-model="newDirProjectOnly"
            type="checkbox"
            class="settings-item__switch-input"
            :disabled="!canScopeToProject"
          />
          <span class="settings-item__switch-track"></span>
        </span>
        <span class="skills-scope-label">{{ t('settings.items.skillsDirProjectOnly') }}</span>
      </label>
      <button
        class="fbtn fbtn-primary"
        :disabled="!newDir.trim() || dirsSaving || projectDirsSaving"
        @click="addDir"
      >
        {{ t('settings.items.skillsRepoAdd') }}
      </button>
    </div>

    <div v-if="currentProjectName" class="skills-project-name">
      {{ t('settings.items.skillsReposProjectName', { path: currentProjectName }) }}
    </div>

    <!-- Errors stay in the list they belong to: a rejected project path must
         not be painted as a complaint about the global list. -->
    <div v-if="mergedError" class="skills-error">
      <AlertCircle :size="13" />
      <span>{{ mergedError }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, Trash2 } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import {
  useSkillsState,
  loadSkills,
  saveProjectDirs,
  type SkillDirRow,
} from '@/composables/useSkillsState'

const { t } = useI18n()
const { getServerValueWithDefault, setServerValue } = useSettingsConfig()
const {
  dirs,
  projectDirs,
  projectID,
  projectPath,
  dirsError,
  dirsSaving,
  projectDirsError,
  projectDirsSaving,
} = useSkillsState()

const newDir = ref('')
/** Scope chosen for the NEXT added directory (the add-row's switch). */
const newDirProjectOnly = ref(false)

/**
 * The list the user sees: global entries first, then this project's. Order
 * inside each group is the configured one.
 */
const rows = computed<SkillDirRow[]>(() => [
  ...dirs.value.map((dir) => ({ dir, projectOnly: false })),
  ...projectDirs.value.map((dir) => ({ dir, projectOnly: true })),
])

/** Targeting a project needs a selected one: the server scopes by cookie. */
const canScopeToProject = computed(() => projectID.value > 0)

const currentProjectName = computed(() => {
  const parts = projectPath.value.split(/[\\/]/).filter(Boolean)
  return parts.length ? parts[parts.length - 1] : projectPath.value
})

const mergedError = computed(() => dirsError.value || projectDirsError.value)

function load() {
  return loadSkills(getServerValueWithDefault('skills.enabled') !== false)
}

/**
 * Persist the whole GLOBAL directory list. The endpoint replaces the array
 * wholesale, so every mutation sends the full global list.
 *
 * Returns true when the server accepted it, so a caller that then writes the
 * project list does not half-apply a move.
 */
async function saveDirs(next: string[]): Promise<boolean> {
  dirsSaving.value = true
  dirsError.value = ''
  try {
    await setServerValue('skills.dirs', next)
    return true
  } catch (err) {
    dirsError.value = err instanceof Error ? err.message : String(err)
    return false
  } finally {
    dirsSaving.value = false
  }
}

/** Persist the whole PROJECT directory list (scoped by the project cookie). */
async function saveProjectList(next: string[]): Promise<boolean> {
  const saved = await saveProjectDirs(next)
  if (saved) await load()
  return saved
}

async function removeRow(row: SkillDirRow) {
  if (row.projectOnly) {
    await saveProjectList(projectDirs.value.filter((d) => d !== row.dir))
    return
  }
  await saveDirs(dirs.value.filter((d) => d !== row.dir))
  await load()
}

async function onDirChange(row: SkillDirRow, value: string) {
  const path = value.trim()
  if (row.projectOnly) {
    const next = projectDirs.value.map((d) => (d === row.dir ? path : d))
    await saveProjectList(next)
    return
  }
  const next = [...dirs.value]
  next[dirs.value.indexOf(row.dir)] = path
  if (await saveDirs(next)) await load()
}

/**
 * Move an entry between the two lists. Both directions are supported: the
 * switch is the ONLY way to change a row's scope, so disabling it on the
 * project side would make "I picked the wrong scope" unfixable without
 * deleting and re-adding the row.
 *
 * An entry moving INTO the current project could collide with one already
 * there; it is dropped from the source list and appended to the target, so the
 * lists never hold the same path twice.
 *
 * Order matters: the source list is written first, so a failure there leaves
 * the entry listed exactly once (in its old scope) instead of duplicating it.
 */
async function onScopeChange(row: SkillDirRow, projectOnly: boolean) {
  if (projectOnly === row.projectOnly) return
  if (!canScopeToProject.value) return
  if (projectOnly) {
    const saved = await saveDirs(dirs.value.filter((d) => d !== row.dir))
    if (!saved) return
    await saveProjectList([...projectDirs.value.filter((d) => d !== row.dir), row.dir])
    return
  }
  const saved = await saveProjectList(projectDirs.value.filter((d) => d !== row.dir))
  if (!saved) return
  const next = dirs.value.filter((d) => d !== row.dir)
  next.push(row.dir)
  if (await saveDirs(next)) await load()
}

async function addDir() {
  const dir = newDir.value.trim()
  if (!dir) return
  if (newDirProjectOnly.value && canScopeToProject.value) {
    if (!(await saveProjectList([...projectDirs.value, dir]))) return
  } else {
    if (!(await saveDirs([...dirs.value, dir]))) return
    await load()
  }
  newDir.value = ''
}

onMounted(load)
</script>

<style scoped>
.skills-dirs-setting {
  /* The card body already provides the row inset; custom blocks pad their own
     text to the same 16px so they line up with the SettingsItem rows. */
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.skills-hint {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.skills-dir,
.skills-dir-add {
  display: flex;
  gap: var(--space-4);
  align-items: center;
  flex-wrap: wrap;
}
/* Input geometry follows the settings-panel convention (30px control height,
   same as .fbtn / the switch row), matching ForgeCredentialsRow's field. */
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
.skills-project-name {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.skills-error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
</style>
