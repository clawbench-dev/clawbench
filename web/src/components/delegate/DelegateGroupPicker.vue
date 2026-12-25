<template>
  <div class="delegate-picker">
    <template v-if="mode === 'list'">
      <button class="delegate-pick new-group" type="button" :disabled="busy" @click="edit(null)">
        <Plus :size="18" />
        <span>{{ t('delegate.newGroup') }}</span>
        <ChevronRight :size="14" />
      </button>
      <button type="button" class="delegate-pick import-groups" :disabled="busy || loading" @click="browse(null)">
        <FolderInput :size="18" /><span>{{ t('delegate.importGroup') }}</span><ChevronRight :size="14" />
      </button>
      <span v-if="notice" class="transfer-notice" role="status">{{ notice }}</span>
      <PanelSkeleton v-if="loading && !groups.length" variant="list" :rows="4" :label="t('common.loading')" />
      <WarningBanner v-if="error" :title="t('delegate.operationFailed')" :text="error" />
      <div v-for="group in groups" :key="group.id" class="delegate-pick-row">
        <button class="delegate-pick" type="button" :disabled="busy || !!group.issues.length" @click="pick(group)">
          <Network :size="18" />
          <span class="delegate-pick-main">
            <span>{{ group.name }}</span>
            <span class="delegate-pick-meta">{{ t('delegate.memberCount', { count: group.members.length }) }}</span>
            <span v-if="group.issues.length" class="delegate-pick-issue">{{ group.issues[0] }}</span>
          </span>
          <ChevronRight :size="14" />
        </button>
        <button type="button" class="icon-btn" :title="t('delegate.editGroup')" :disabled="busy" @click="edit(group)">
          <Pencil :size="14" />
        </button>
        <button type="button" class="icon-btn copy-group" :title="t('delegate.copyGroup')" :aria-label="t('delegate.copyGroup')" :disabled="busy" @click="browse(group)">
          <Copy :size="15" />
        </button>
      </div>
      <DelegateGroupEditor v-if="editing" :group="selected" @close="editing = false" @changed="onChanged" />
    </template>
    <template v-else>
      <button type="button" class="delegate-pick transfer-back" :disabled="saving" @click="back">
        <ChevronLeft :size="18" /><span>{{ mode === 'import' ? t('delegate.importGroup') : t('delegate.copyTo', { name: selected?.name }) }}</span>
      </button>
      <input v-model="search" class="meeting-input transfer-search" type="search" :placeholder="t('delegate.searchGroups')" :aria-label="t('delegate.searchGroups')" />
      <WarningBanner v-if="error" :title="t('delegate.operationFailed')" :text="error" />
      <template v-if="mode === 'copy'">
        <button type="button" class="delegate-pick local-copy" :disabled="saving" @click="transfer(0)">
          <Copy :size="17" /><span>{{ t('delegate.copyHere') }}</span>
        </button>
        <button v-for="project in filteredTargets" :key="project.id" type="button" class="delegate-pick remote-copy"
          :disabled="saving" @click="transfer(project.id)">
          <Folder :size="17" /><span>{{ project.path }}</span>
        </button>
      </template>
      <template v-else>
        <button v-for="item in filteredSources" :key="item.id" type="button" class="delegate-pick import-item"
          :disabled="saving || !!item.issues.length" @click="transfer(item)">
          <Network :size="18" />
          <span class="delegate-pick-main">
            <span>{{ item.name }} · {{ t('delegate.memberCount', { count: item.count }) }}</span>
            <span class="delegate-pick-meta">{{ item.projectPath }}</span>
            <span v-if="item.issues.length" class="delegate-pick-issue">{{ item.issues[0] }}</span>
          </span>
          <FolderInput :size="16" />
        </button>
        <span v-if="!loading && !error && !filteredSources.length" class="transfer-notice">{{ t('delegate.noImports') }}</span>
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
  min-height: 0;
  overflow-y: auto;
}
.delegate-pick-row {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  padding-right: var(--space-4);
  border-top: 1px solid var(--border-color);
}
.delegate-pick {
  display: flex;
  flex: 1;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
  padding: var(--space-4);
  border: none;
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  font: inherit;
  cursor: pointer;
}
.delegate-picker > .delegate-pick {
  flex: 0 0 auto;
}
.delegate-pick > span {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
.transfer-search { margin: var(--space-3); width: auto; flex: none; }
.transfer-notice { padding: var(--space-4); font-size: var(--font-size-sm); overflow-wrap: anywhere; color: var(--text-secondary); }
.transfer-back, .local-copy { color: var(--accent-color); }
.remote-copy, .import-item { border-top: 1px solid var(--border-color); }
.delegate-pick > svg { flex: none; }
.delegate-pick-row .icon-btn { flex-shrink: 0; min-width: 34px; min-height: 38px; }
.delegate-pick:disabled {
  cursor: default;
}
.delegate-pick:not(:disabled):hover {
  background: var(--bg-secondary);
}
.delegate-pick-main {
  display: flex;
  flex-direction: column;
  overflow-wrap: anywhere;
}
.delegate-pick-meta, .delegate-pick-issue {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.delegate-pick-issue {
  color: var(--color-orange);
}
</style>
