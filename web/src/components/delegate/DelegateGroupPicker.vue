<template>
  <div class="delegate-picker">
    <button class="delegate-pick" type="button" :disabled="busy" @click="edit(null)">
      <Plus :size="18" />
      <span>{{ t('delegate.newGroup') }}</span>
      <ChevronRight :size="14" />
    </button>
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
    </div>
    <DelegateGroupEditor v-if="editing" :group="selected" @close="editing = false" @changed="onChanged" />
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, Network, Pencil, Plus } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import WarningBanner from '@/components/common/WarningBanner.vue'
import DelegateGroupEditor from './DelegateGroupEditor.vue'
import { listGroups, type Group } from './api'

defineProps<{ busy?: boolean }>()
const emit = defineEmits<{ pick: [id: string] }>()
const { t } = useI18n()
const groups = ref<Group[]>([])
const loading = ref(false)
const error = ref('')
const editing = ref(false)
const selected = ref<Group | null>(null)

async function load() {
  loading.value = true
  error.value = ''
  try {
    groups.value = await listGroups()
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
}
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
