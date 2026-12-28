<template>
  <div class="delegate-picker">
    <template v-if="mode === 'list'">
      <button class="delegate-pick delegate-pick-create" type="button" :disabled="busy" @click="edit(null)">
        <span class="delegate-pick-icon is-create"><Plus :size="15" /></span>
        <span class="delegate-pick-main">
          <span class="delegate-pick-name">{{ t('delegate.newGroup') }}</span>
        </span>
        <ChevronRight :size="14" class="delegate-pick-arrow" />
      </button>
      <button type="button" class="delegate-pick import-groups" :disabled="busy || loading" @click="browse(null)">
        <span class="delegate-pick-icon"><FolderInput :size="15" /></span>
        <span class="delegate-pick-main">
          <span class="delegate-pick-name">{{ t('delegate.importGroup') }}</span>
        </span>
        <ChevronRight :size="14" class="delegate-pick-arrow" />
      </button>
      <span v-if="notice" class="transfer-notice" role="status">{{ notice }}</span>
      <PanelSkeleton v-if="loading && !groups.length" variant="list" :rows="4" :label="t('common.loading')" />
      <WarningBanner v-if="error" :title="t('delegate.operationFailed')" :text="error" />
      <div v-for="group in groups" :key="group.id" class="delegate-pick-row">
        <button class="delegate-pick" type="button" :disabled="busy || !!group.issues.length" @click="pick(group)">
          <span class="delegate-pick-icon"><Network :size="15" /></span>
          <span class="delegate-pick-main">
            <span class="delegate-pick-name">{{ group.name }}</span>
            <span class="delegate-pick-desc">{{ t('delegate.memberCount', { count: group.members.length }) }}</span>
            <span v-if="group.issues.length" class="delegate-pick-meta delegate-pick-issue">{{ group.issues[0] }}</span>
          </span>
          <ChevronRight :size="14" class="delegate-pick-arrow" />
        </button>
        <div class="delegate-pick-actions">
          <button type="button" class="icon-btn" :title="t('delegate.editGroup')" :disabled="busy" @click="edit(group)">
            <Pencil :size="14" />
          </button>
          <button type="button" class="icon-btn copy-group" :title="t('delegate.copyGroup')" :aria-label="t('delegate.copyGroup')" :disabled="busy" @click="browse(group)">
            <Copy :size="15" />
          </button>
        </div>
      </div>
      <DelegateGroupEditor v-if="editing" :group="selected" @close="editing = false" @changed="onChanged" />
    </template>
    <template v-else>
      <button type="button" class="delegate-pick transfer-back" :disabled="saving" @click="back">
        <span class="delegate-pick-icon is-create"><ChevronLeft :size="15" /></span>
        <span class="delegate-pick-main">
          <span class="delegate-pick-name">{{ mode === 'import' ? t('delegate.importGroup') : t('delegate.copyTo', { name: selected?.name }) }}</span>
        </span>
      </button>
      <input v-model="search" class="meeting-input transfer-search" type="search" :placeholder="t('delegate.searchGroups')" :aria-label="t('delegate.searchGroups')" />
      <WarningBanner v-if="error" :title="t('delegate.operationFailed')" :text="error" />
      <template v-if="mode === 'copy'">
        <button type="button" class="delegate-pick local-copy" :disabled="saving" @click="transfer(0)">
          <span class="delegate-pick-icon"><Copy :size="15" /></span>
          <span class="delegate-pick-main"><span class="delegate-pick-name">{{ t('delegate.copyHere') }}</span></span>
        </button>
        <button v-for="project in filteredTargets" :key="project.id" type="button" class="delegate-pick remote-copy"
          :disabled="saving" @click="transfer(project.id)">
          <span class="delegate-pick-icon"><Folder :size="15" /></span>
          <span class="delegate-pick-main"><span class="delegate-pick-name">{{ project.path }}</span></span>
        </button>
      </template>
      <template v-else>
        <button v-for="item in filteredSources" :key="item.id" type="button" class="delegate-pick import-item"
          :disabled="saving || !!item.issues.length" @click="transfer(item)">
          <span class="delegate-pick-icon"><Network :size="15" /></span>
          <span class="delegate-pick-main">
            <span class="delegate-pick-name">{{ item.name }} · {{ t('delegate.memberCount', { count: item.count }) }}</span>
            <span class="delegate-pick-desc">{{ item.projectPath }}</span>
            <span v-if="item.issues.length" class="delegate-pick-meta delegate-pick-issue">{{ item.issues[0] }}</span>
          </span>
          <FolderInput :size="15" class="delegate-pick-arrow" />
        </button>
        <div v-if="!loading && !error && !filteredSources.length" class="delegate-pick-empty">
          <p class="delegate-pick-empty-title">{{ t('delegate.noImports') }}</p>
        </div>
      </template>
      <PanelSkeleton v-if="loading" variant="list" :rows="3" :label="t('common.loading')" />
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronLeft, ChevronRight, Copy, Folder, FolderInput, Network, Pencil, Plus } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import WarningBanner from '@/components/common/WarningBanner.vue'
import DelegateGroupEditor from './DelegateGroupEditor.vue'
import { copyGroup, importGroup, listCopyTargets, listGroups, listImportableGroups, type CopyTarget, type Group, type ImportableGroup } from './api'
import '@/assets/meeting-form.css'

defineProps<{ busy?: boolean }>()
const emit = defineEmits<{ pick: [id: string] }>()
const { t } = useI18n()
const groups = ref<Group[]>([])
const loading = ref(false)
const error = ref('')
const editing = ref(false)
const selected = ref<Group | null>(null)
const mode = ref<'list' | 'copy' | 'import'>('list')
const saving = ref(false)
const notice = ref('')
const search = ref('')
const sources = ref<ImportableGroup[]>([])
const targets = ref<CopyTarget[]>([])
const matches = (text: string) => text.toLowerCase().includes(search.value.trim().toLowerCase())
const filteredTargets = computed(() => targets.value.filter(p => matches(p.path)))
const filteredSources = computed(() => sources.value.filter(g => matches(`${g.name} ${g.projectPath}`)))
let projectId = 0
let generation = 0

function back() {
  generation++
  loading.value = false
  error.value = ''
  mode.value = 'list'
}

async function browse(group: Group | null) {
  const current = ++generation
  selected.value = group
  mode.value = group ? 'copy' : 'import'
  targets.value = []
  sources.value = []
  search.value = error.value = notice.value = ''
  loading.value = true
  try {
    if (group) {
      const data = await listCopyTargets(projectId)
      if (current === generation) targets.value = data
    } else {
      const data = await listImportableGroups()
      if (current === generation) sources.value = data
    }
  } catch (err) {
    if (current === generation) error.value = err instanceof Error ? err.message : String(err)
  } finally {
    if (current === generation) loading.value = false
  }
}

async function transfer(target: number | ImportableGroup) {
  if (saving.value) return
  saving.value = true
  try {
    const group = typeof target === 'number' ? await copyGroup(selected.value!.id, target) : await importGroup(target)
    notice.value = t(typeof target === 'number' ? 'delegate.copied' : 'delegate.imported', { name: group.name })
    back()
    if (typeof target !== 'number' || !target) await load()
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
  } finally {
    saving.value = false
  }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    groups.value = await listGroups(id => { projectId = id })
  } catch (err) {
    error.value = String(err instanceof Error ? err.message : err)
  } finally {
    loading.value = false
  }
}

function pick(group: Group) {
  if (!group.issues.length) emit('pick', group.id)
}

function edit(group: Group | null) {
  notice.value = ''
  selected.value = group
  editing.value = true
}

function onChanged() {
  editing.value = false
  void load()
}

onMounted(load)
</script>

<style scoped>
.delegate-picker {
  display: flex;
  flex-direction: column;
  overflow-y: auto;
}
.delegate-pick-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding-right: var(--space-3);
  border-bottom: 1px solid var(--border-color);
}
.delegate-pick {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-3) var(--space-4);
  border: 0;
  background: transparent;
  color: var(--text-secondary);
  text-align: left;
  font: inherit;
  cursor: pointer;
}
.delegate-picker > .delegate-pick,
.delegate-pick-row > .delegate-pick {
  flex: 1;
}
.delegate-pick:not(:disabled):hover {
  background: var(--bg-secondary);
}
.delegate-pick:disabled {
  cursor: default;
}
.delegate-pick-icon {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: calc(30 * var(--dp));
  height: calc(30 * var(--dp));
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}
.delegate-pick-icon.is-create {
  background: var(--bg-secondary);
  border: 1px dashed var(--border-color);
  color: var(--text-secondary);
}
.delegate-pick-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.delegate-pick-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.delegate-pick-desc,
.delegate-pick-meta {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.delegate-pick-issue {
  color: var(--color-orange);
}
.delegate-pick-arrow {
  flex: none;
  color: var(--text-muted);
  opacity: 0.6;
}
.delegate-pick-actions {
  display: flex;
  flex: none;
  align-items: center;
  gap: var(--space-1);
}
.delegate-pick-actions .icon-btn {
  flex: none;
}
.transfer-search {
  width: auto;
  flex: none;
  margin: var(--space-3) var(--space-4);
}
.transfer-notice {
  padding: var(--space-3) var(--space-4);
  overflow-wrap: anywhere;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}
.transfer-back,
.local-copy {
  color: var(--accent-color);
}
.remote-copy,
.import-item {
  border-top: 1px solid var(--border-color);
}
.delegate-pick-empty {
  padding: var(--space-4);
  text-align: center;
}
.delegate-pick-empty-title {
  margin: 0;
  color: var(--text-primary);
  font-size: var(--font-size-sm);
}
</style>
