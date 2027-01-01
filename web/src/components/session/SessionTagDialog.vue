<template>
  <!-- BottomSheet: on a phone it is a bottom drawer, on a wide screen the same
       content renders as a centred card — one implementation for both shells. -->
  <BottomSheet :open="open" auto @close="close">
    <template #header>
      <span class="bs-header-title">{{ t('sessionTags.title') }}</span>
      <div v-if="sessionTitle" class="bs-header-description st-header-sub">{{ sessionTitle }}</div>
    </template>

    <div class="st-body">
      <!-- Failures must be visible: a silent catch leaves the user staring at an
           unchanged list with no way to tell a failed save from a no-op. -->
      <div v-if="errorMsg" class="st-error">{{ errorMsg }}</div>

      <!-- Create a new tag: sits at the top of the list. The scope picker only
           appears once a name is being typed — it has nothing to say before. -->
      <div class="st-add" :class="{ typing: newTagName.trim().length > 0 }">
        <div class="st-add-field">
          <Plus :size="14" class="st-add-plus" aria-hidden="true" />
          <input
            v-model="newTagName"
            class="form-input st-input"
            type="text"
            maxlength="32"
            :placeholder="t('sessionTags.addPlaceholder')"
            :aria-label="t('sessionTags.addPlaceholder')"
            @keydown.enter.prevent="addNewTag"
          />
          <!-- 回车也能建，但手机上回车键不在手边（还要先收起键盘），
               所以右边给一个明确的按钮。没打字时禁用。 -->
          <button
            class="fbtn fbtn-primary st-add-btn"
            type="button"
            data-action="tag-add"
            :disabled="!newTagName.trim()"
            @click="addNewTag"
          >{{ t('common.create') }}</button>
        </div>
        <div v-if="newTagName.trim().length > 0" class="st-add-opts">
          <div class="seg" role="group" :aria-label="t('sessionTags.scopeLabel')">
            <button
              type="button"
              class="seg-btn"
              :class="{ active: newTagScope === 'project' }"
              data-role="tag-scope-project"
              @click="newTagScope = 'project'"
            >{{ t('common.scopeProject') }}</button>
            <button
              type="button"
              class="seg-btn"
              :class="{ active: newTagScope === 'global' }"
              data-role="tag-scope-global"
              @click="newTagScope = 'global'"
            >{{ t('common.scopeGlobal') }}</button>
          </div>
          <span class="st-add-hint">{{ newTagScope === 'global' ? t('common.scopeGlobalHint') : t('common.scopeProjectHint') }}</span>
        </div>
      </div>

      <PanelSkeleton v-if="loading" class="st-skeleton" variant="text" :rows="3" :label="t('common.loading')" />
      <div v-else-if="candidates.length === 0" class="st-empty">{{ t('sessionTags.emptyCandidates') }}</div>
      <div v-else class="st-list">
        <template v-for="tag in candidates" :key="tag.name">
          <!-- Deleting a tag definition affects every session, so it confirms
               in place on its own row instead of opening a second dialog. -->
          <div v-if="confirmingName === tag.name" class="st-confirm">
            <span class="st-confirm-text">{{ t('sessionTags.deleteConfirm', { name: tag.name }) }}</span>
            <button class="fbtn" type="button" data-action="tag-delete-cancel" @click="confirmingName = ''">{{ t('common.cancel') }}</button>
            <button class="fbtn fbtn-danger" type="button" data-action="tag-delete-confirm" @click="confirmDelete(tag)">{{ t('common.delete') }}</button>
          </div>
          <div
            v-else
            class="st-row"
            :class="{ selected: isSelected(tag.name), pending: tag.pending }"
          >
            <!-- The whole row is the toggle. The delete button is a SIBLING of
                 this button, never a child: nested <button> is invalid HTML. -->
            <button
              type="button"
              class="st-row-main"
              role="checkbox"
              :aria-checked="isSelected(tag.name)"
              :data-tag="tag.name"
              @click="toggleTag(tag.name)"
            >
              <span class="st-check" aria-hidden="true"><Check :size="12" /></span>
              <span class="st-name">{{ tag.name }}</span>
              <ScopeBadge
                v-if="tag.scope === 'global'"
                class="st-scope"
                scope="global"
                :hint="t('sessionTags.globalHint')"
              />
              <span v-if="tag.count > 0" class="st-count">{{ t('sessionTags.sessionCount', tag.count, { named: { count: tag.count } }) }}</span>
            </button>
            <button
              class="st-del"
              type="button"
              :title="t('sessionTags.deleteTag')"
              :aria-label="t('sessionTags.deleteTag')"
              :data-tag="tag.name"
              @click="askDelete(tag)"
            >
              <Trash2 :size="14" />
            </button>
          </div>
        </template>
      </div>
    </div>

    <template #footer>
      <span class="st-foot-status" data-role="tag-save-status">
        {{ savedFlash ? t('sessionTags.saved') : t('sessionTags.selectedCount', { count: selected.length }) }}
      </span>
      <button class="fbtn fbtn--lg fbtn-primary" type="button" data-action="tag-done" @click="close">{{ t('common.done') }}</button>
    </template>
  </BottomSheet>
</template>

<script setup>
import { onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Plus, Trash2 } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import '@/assets/form-controls.css'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import { apiGet, apiDelete, apiPatch } from '@/utils/api.ts'
import { appLog } from '@/utils/appLog'
import { store } from '@/stores/app.ts'

const props = defineProps({
  open: { type: Boolean, default: false },
  sessionId: { type: String, default: '' },
  projectPath: { type: String, default: '' },
  initialTags: { type: Array, default: () => [] },
  /** The conversation being tagged, shown under the title. */
  sessionTitle: { type: String, default: '' },
})

const emit = defineEmits(['close'])

const { t } = useI18n()

const candidates = ref([])      // selectable registry entries
const selected = ref([])        // names currently attached to the session
const loading = ref(false)
const saving = ref(false)
const errorMsg = ref('')
const newTagName = ref('')
const newTagScope = ref('project')
const confirmingName = ref('')  // the row showing its inline delete confirmation
const savedFlash = ref(false)

let savedTimer = null

/**
 * Normalize a tag name the same way the backend does (`strings.Fields` + join,
 * lowercased): trim, collapse whitespace runs, and lowercase. Without this a
 * name typed as "Needs  review" would render that way in the dialog but come
 * back as "needs review" after saving, i.e. the row would silently change.
 * Lowercasing matters because the backend treats tag identity as
 * case-insensitive, so "Bug" and "bug" are the SAME tag.
 */
function normalizeTagName(raw) {
  return String(raw ?? '').trim().split(/\s+/).filter(Boolean).join(' ').toLowerCase()
}

function isSelected(name) {
  return selected.value.includes(name)
}

/**
 * Scope of a name: an existing candidate keeps its own scope (the backend also
 * refuses to re-scope an existing tag), a brand-new name uses the picker.
 */
function scopeFor(name) {
  const existing = candidates.value.find(c => c.name === name)
  if (existing) return existing.scope
  return newTagScope.value
}

// ── Saving ────────────────────────────────────────────────────────────────────
//
// Every change is persisted immediately — there is no 确定 button to press.
// Rapid clicks must not race: one PATCH at a time, and anything that changed
// while it was in flight triggers exactly one more with the latest selection.
let saveInFlight = false
let saveDirty = false

async function persist() {
  if (!props.sessionId) return
  if (saveInFlight) { saveDirty = true; return }
  saveInFlight = true
  saving.value = true
  try {
    do {
      saveDirty = false
      const tags = selected.value.map(name => ({ name, scope: scopeFor(name) }))
      const projectQuery = props.projectPath ? `&project_path=${encodeURIComponent(props.projectPath)}` : ''
      await apiPatch(
        `/api/ai/session/update?session_id=${encodeURIComponent(props.sessionId)}${projectQuery}`,
        { tags }
      )
      // Anything just created now exists server-side, so it is no longer a
      // local-only ("pending") row and can be deleted through the server.
      candidates.value = candidates.value.map(c => (c.pending ? { ...c, pending: false } : c))
      errorMsg.value = ''
      store.state.sessionListVersion++
      flashSaved()
    } while (saveDirty)
  } catch (err) {
    appLog.e('SessionTagDialog', 'Failed to save tags:', err)
    errorMsg.value = t('sessionTags.saveFailed')
  } finally {
    saveInFlight = false
    saving.value = false
  }
}

function flashSaved() {
  savedFlash.value = true
  clearTimeout(savedTimer)
  savedTimer = setTimeout(() => { savedFlash.value = false }, 1600)
}

function toggleTag(name) {
  if (isSelected(name)) {
    selected.value = selected.value.filter(n => n !== name)
  } else {
    selected.value = [...selected.value, name]
  }
  persist()
}

function addNewTag() {
  const name = normalizeTagName(newTagName.value)
  if (!name) return
  // Adding a name that already exists in the candidate list must not create a
  // duplicate row — just select it.
  if (!candidates.value.some(c => c.name === name)) {
    // `pending: true` marks a tag that has no server-side definition yet.
    candidates.value = [...candidates.value, { name, scope: newTagScope.value, count: 0, pending: true }]
  }
  if (!isSelected(name)) selected.value = [...selected.value, name]
  newTagName.value = ''
  persist()
}

// ── Deleting a tag definition ────────────────────────────────────────────────

function askDelete(tag) {
  confirmingName.value = tag.name
}

/**
 * Deletes the tag DEFINITION (from every session). A tag created in this
 * dialog whose save has not landed yet has no server-side definition, so it is
 * simply dropped locally.
 */
async function confirmDelete(tag) {
  confirmingName.value = ''
  if (tag.pending) {
    candidates.value = candidates.value.filter(c => c.name !== tag.name)
    selected.value = selected.value.filter(n => n !== tag.name)
    return
  }
  errorMsg.value = ''
  try {
    const projectQuery = props.projectPath ? `&project_path=${encodeURIComponent(props.projectPath)}` : ''
    const query = `name=${encodeURIComponent(tag.name)}&scope=${encodeURIComponent(tag.scope || 'project')}${projectQuery}`
    await apiDelete(`/api/ai/session/tags?${query}`)
    candidates.value = candidates.value.filter(c => c.name !== tag.name)
    selected.value = selected.value.filter(n => n !== tag.name)
    // Other rows may carry this label too — refresh them.
    store.state.sessionListVersion++
  } catch (err) {
    appLog.e('SessionTagDialog', 'Failed to delete tag:', err)
    errorMsg.value = t('sessionTags.deleteFailed')
  }
}

// ── Loading ───────────────────────────────────────────────────────────────────

async function load() {
  if (!props.sessionId) return
  loading.value = true
  errorMsg.value = ''
  try {
    const tagsQuery = props.projectPath ? `?project_path=${encodeURIComponent(props.projectPath)}` : ''
    const res = await apiGet(`/api/ai/session/tags${tagsQuery}`)
    candidates.value = res?.tags || []
    // Seed the selection from the session list's already-loaded copy so the
    // sheet opens instantly; the save is authoritative either way.
    selected.value = [...(props.initialTags || [])]
  } catch (err) {
    appLog.e('SessionTagDialog', 'Failed to load tags:', err)
    candidates.value = []
    // Without this the sheet renders "no tags yet" while the session's real
    // tags are still selected but invisible — the user would think the session
    // has no tags at all.
    errorMsg.value = t('sessionTags.loadFailed')
  } finally {
    loading.value = false
  }
}

function close() {
  emit('close')
}

// Reset transient input and (re)load candidates each time the sheet opens.
//
// `immediate` matters: the parent may mount this component with `open` already
// true (or keep it mounted and flip the flag), and without it a sheet that is
// open at mount time would render an empty candidate list forever.
watch(() => props.open, (open) => {
  if (!open) return
  newTagName.value = ''
  newTagScope.value = 'project'
  confirmingName.value = ''
  errorMsg.value = ''
  selected.value = [...props.initialTags]
  load()
}, { immediate: true })

onBeforeUnmount(() => clearTimeout(savedTimer))
</script>

<style scoped>
/* .bs-body has no padding of its own (modal-card.css) — every consumer insets
   its content. Left/right 8dp + the row's own 8dp lines the tag names up with
   the header title at 16dp. */
.st-body {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
  padding: 0 var(--space-4) var(--space-4);
}

.st-header-sub {
  min-width: 0;
}

.st-error {
  font-size: var(--font-size-md);
  color: #e74c3c;
  padding: var(--space-4) var(--space-6);
  background: rgba(231, 76, 60, 0.1);
  border-radius: var(--radius-sm);
  margin-top: var(--space-4);
}

/* ── New tag ── */
.st-add {
  padding: var(--space-4) 0 var(--space-3);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.st-add-field {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.st-add-btn {
  flex-shrink: 0;
}

.st-add-plus {
  position: absolute;
  left: var(--space-5);
  color: var(--text-muted);
  pointer-events: none;
}

/* 外观走共享的 .form-input（assets/form-controls.css），这里只留布局。 */
.st-input {
  flex: 1;
  min-width: 0;
  padding-left: calc(var(--space-5) + 20 * var(--dp));
}

.st-add-opts {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-4);
  min-width: 0;
}

/* 分段控件不许被提示文字挤窄（390 宽下「全局级」会被切掉）。 */
.st-add-opts .seg {
  flex-shrink: 0;
}

.st-add-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── Tag rows ── */
.st-list {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
}

.st-skeleton {
  padding: var(--space-3) 0;
}

.st-empty {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  padding: var(--space-4) var(--space-4) var(--space-5);
}

.st-row {
  display: flex;
  align-items: center;
  border-radius: var(--radius-sm);
  transition: background var(--duration-fast, 120ms) ease;
}

.st-row:hover {
  background: var(--bg-hover);
}

.st-row.selected {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}

/* The row body is the toggle: a <button> so it is keyboard-reachable and
   announces checked state. Its own chrome is reset — the row paints the
   hover/selected surface. */
.st-row-main {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--space-5);
  height: calc(38 * var(--dp));
  padding: 0 var(--space-3) 0 var(--space-4);
  border: none;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.st-check {
  flex-shrink: 0;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: calc(6 * var(--dp));
  border: 1.5px solid var(--border-color);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: transparent;
  transition: background var(--duration-fast, 120ms) ease, border-color var(--duration-fast, 120ms) ease, color var(--duration-fast, 120ms) ease;
}

.st-row.selected .st-check {
  background: var(--accent-color);
  border-color: var(--accent-color);
  color: #fff;
}

.st-name {
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.st-row.selected .st-name {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

/* 全局级标记：共享的作用域胶囊（只读，不可点）。 */
.st-scope {
  flex-shrink: 0;
}

.st-count {
  margin-left: auto;
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}

/* Always visible (never hover-only): a hover reveal is undiscoverable and does
   not exist on touch at all. */
.st-del {
  flex-shrink: 0;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  margin-right: var(--space-2);
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: color var(--duration-fast, 120ms) ease, background var(--duration-fast, 120ms) ease;
}

.st-del:hover {
  color: var(--color-red, #ef4444);
  background: color-mix(in srgb, var(--color-red, #ef4444) 12%, transparent);
}

.st-row-main:focus-visible,
.st-del:focus-visible,
.st-add-opts :deep(.seg-btn):focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: 1px;
}

/* ── Inline delete confirmation ── */
.st-confirm {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-height: calc(38 * var(--dp));
  padding: 0 var(--space-2) 0 var(--space-4);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--color-red, #ef4444) 12%, transparent);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.st-confirm-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.st-confirm .fbtn {
  flex-shrink: 0;
}

/* ── Footer status ── */
.st-foot-status {
  margin-right: auto;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  white-space: nowrap;
}
</style>
