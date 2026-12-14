<template>
  <div class="selfimprove-setting">
    <!-- 基本：每天会不会跑 -->
    <SettingsCard
      :title="t('settings.items.selfImproveSection')"
    >
      <SettingsItem
        :label="t('settings.items.selfImproveEnabled')"
        setting-key="self_improve.enabled"
        type="switch"
        :model-value="cfg.enabled"
        :disabled="saving"
        @update:model-value="(v) => save('enabled', !!v)"
      />
      <p class="si-desc">{{ t('settings.items.selfImproveEnabledDesc') }}</p>

      <SettingsItem
        :label="t('settings.items.selfImproveInterval')"
        setting-key="self_improve.interval"
        type="text"
        :model-value="cfg.interval"
        placeholder="24h"
        :disabled="saving"
        :description="t('settings.items.selfImproveIntervalDesc')"
        @update:model-value="(v) => save('interval', String(v))"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveAt')"
        setting-key="self_improve.at"
        type="text"
        :model-value="cfg.at"
        placeholder="03:00"
        :disabled="saving"
        :description="t('settings.items.selfImproveAtDesc')"
        :warning="atInvalid ? t('settings.items.selfImproveAtInvalid') : ''"
        @update:model-value="(v) => save('at', String(v))"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveCatchUp')"
        setting-key="self_improve.catch_up"
        type="switch"
        :model-value="cfg.catch_up"
        :disabled="saving"
        :description="t('settings.items.selfImproveCatchUpDesc')"
        @update:model-value="(v) => save('catch_up', !!v)"
      />
    </SettingsCard>

    <!-- 模型与成本 -->
    <SettingsCard :title="t('settings.items.selfImproveCostSection')">
      <SettingsItem
        :label="t('settings.items.selfImproveProvider')"
        setting-key="self_improve.provider_id"
        type="select"
        :model-value="providerValue"
        :options="providerOptions"
        :disabled="saving"
        :description="t('settings.items.selfImproveProviderDesc')"
        @update:model-value="saveProvider"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveModel')"
        setting-key="self_improve.model"
        type="text"
        :model-value="cfg.model"
        :placeholder="t('settings.items.selfImproveModelPlaceholder')"
        :disabled="saving"
        :description="t('settings.items.selfImproveModelDesc')"
        @update:model-value="(v) => save('model', String(v))"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveMaxSkillWrites')"
        setting-key="self_improve.max_skill_writes"
        type="number"
        :model-value="cfg.max_skill_writes"
        :min="1"
        :max="50"
        :disabled="saving"
        :description="t('settings.items.selfImproveMaxSkillWritesDesc')"
        @update:model-value="(v) => saveNumber('max_skill_writes', v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveMaxSessions')"
        setting-key="self_improve.max_sessions_per_run"
        type="number"
        :model-value="cfg.max_sessions_per_run"
        :min="1"
        :max="200"
        :disabled="saving"
        :description="t('settings.items.selfImproveMaxSessionsDesc')"
        @update:model-value="(v) => saveNumber('max_sessions_per_run', v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveMaxDuration')"
        setting-key="self_improve.max_duration"
        type="text"
        :model-value="cfg.max_duration"
        placeholder="30m"
        :disabled="saving"
        :description="t('settings.items.selfImproveMaxDurationDesc')"
        @update:model-value="(v) => save('max_duration', String(v))"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveProjectContext')"
        setting-key="self_improve.project_context"
        type="switch"
        :model-value="cfg.project_context"
        :disabled="saving"
        :description="t('settings.items.selfImproveProjectContextDesc')"
        :note="t('settings.items.selfImproveProjectContextNote')"
        @update:model-value="(v) => save('project_context', !!v)"
      />
    </SettingsCard>

    <!-- 权限 -->
    <SettingsCard :title="t('settings.items.selfImprovePermSection')">
      <SettingsItem
        :label="t('settings.items.selfImproveAllowCreate')"
        setting-key="self_improve.allow_create_skill"
        type="switch"
        :model-value="cfg.allow_create_skill"
        :disabled="saving"
        :description="t('settings.items.selfImproveAllowCreateDesc')"
        @update:model-value="(v) => save('allow_create_skill', !!v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveAllowCross')"
        setting-key="self_improve.allow_cross_project"
        type="switch"
        :model-value="cfg.allow_cross_project"
        :disabled="saving"
        :description="t('settings.items.selfImproveAllowCrossDesc')"
        @update:model-value="(v) => save('allow_cross_project', !!v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveAllowPromote')"
        setting-key="self_improve.allow_promote_global"
        type="switch"
        :model-value="cfg.allow_promote_global"
        :disabled="saving"
        :description="t('settings.items.selfImproveAllowPromoteDesc')"
        @update:model-value="(v) => save('allow_promote_global', !!v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImprovePromoteMin')"
        setting-key="self_improve.promote_min_projects"
        type="number"
        :model-value="cfg.promote_min_projects"
        :min="1"
        :max="50"
        :disabled="saving"
        :description="t('settings.items.selfImprovePromoteMinDesc')"
        @update:model-value="(v) => saveNumber('promote_min_projects', v)"
      />
    </SettingsCard>

    <!-- 记忆：会随每轮提示词发给模型，注入上限是硬约束，写清楚 -->
    <SettingsCard :title="t('settings.items.selfImproveMemorySection')">
      <SettingsItem
        :label="t('settings.items.selfImproveMemoryInject')"
        setting-key="self_improve.memory_inject_enabled"
        type="switch"
        :model-value="cfg.memory_inject_enabled"
        :disabled="saving"
        :description="t('settings.items.selfImproveMemoryInjectDesc')"
        @update:model-value="(v) => save('memory_inject_enabled', !!v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveMemoryInjectLimit')"
        setting-key="self_improve.memory_inject_limit"
        type="number"
        :model-value="cfg.memory_inject_limit"
        :min="100"
        :max="20000"
        :disabled="saving"
        :description="t('settings.items.selfImproveMemoryInjectLimitDesc')"
        @update:model-value="(v) => saveNumber('memory_inject_limit', v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveMemoryMaxEntries')"
        setting-key="self_improve.memory_max_entries"
        type="number"
        :model-value="cfg.memory_max_entries"
        :min="10"
        :max="1000"
        :disabled="saving"
        :description="t('settings.items.selfImproveMemoryMaxEntriesDesc')"
        @update:model-value="(v) => saveNumber('memory_max_entries', v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveMemoryCheckupDays')"
        setting-key="self_improve.memory_checkup_days"
        type="number"
        :model-value="cfg.memory_checkup_days"
        :min="1"
        :max="90"
        :disabled="saving"
        :description="t('settings.items.selfImproveMemoryCheckupDaysDesc')"
        @update:model-value="(v) => saveNumber('memory_checkup_days', v)"
      />
      <p class="si-desc">{{ t('selfImprove.memory.privacy') }}</p>
    </SettingsCard>

    <!-- 保留 -->
    <SettingsCard :title="t('settings.items.selfImproveRetentionSection')">
      <SettingsItem
        :label="t('settings.items.selfImproveKeepVersions')"
        setting-key="self_improve.history_keep_versions"
        type="number"
        :model-value="cfg.history_keep_versions"
        :min="1"
        :max="200"
        :disabled="saving"
        :description="t('settings.items.selfImproveKeepVersionsDesc')"
        @update:model-value="(v) => saveNumber('history_keep_versions', v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveKeepDays')"
        setting-key="self_improve.history_keep_days"
        type="number"
        :model-value="cfg.history_keep_days"
        :min="1"
        :max="365"
        :disabled="saving"
        :description="t('settings.items.selfImproveKeepDaysDesc')"
        @update:model-value="(v) => saveNumber('history_keep_days', v)"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveRejectedKeep')"
        setting-key="self_improve.rejected_keep"
        type="number"
        :model-value="cfg.rejected_keep"
        :min="10"
        :max="10000"
        :disabled="saving"
        :description="t('settings.items.selfImproveRejectedKeepDesc')"
        @update:model-value="(v) => saveNumber('rejected_keep', v)"
      />
    </SettingsCard>

    <!-- 提示词：两段分开填——读对话时用一段，改技能文件时用一段。留空 = 用内置的 -->
    <SettingsCard :title="t('settings.items.selfImprovePromptSection')">
      <SettingsItem
        :label="t('settings.items.selfImproveAnalyzePrompt')"
        setting-key="self_improve.analyze_prompt"
        type="textarea"
        :model-value="cfg.analyze_prompt"
        :max-length="MAX_PROMPT"
        :placeholder="t('settings.items.selfImprovePromptPlaceholder')"
        :disabled="saving"
        :description="t('settings.items.selfImproveAnalyzePromptDesc')"
        :note="t('settings.items.selfImprovePromptNote')"
        :warning="t('settings.items.selfImproveAnalyzePromptWarning')"
        @update:model-value="(v) => save('analyze_prompt', String(v ?? ''))"
      />
      <SettingsItem
        :label="t('settings.items.selfImproveWritePrompt')"
        setting-key="self_improve.write_prompt"
        type="textarea"
        :model-value="cfg.write_prompt"
        :max-length="MAX_PROMPT"
        :placeholder="t('settings.items.selfImprovePromptPlaceholder')"
        :disabled="saving"
        :description="t('settings.items.selfImproveWritePromptDesc')"
        :note="t('settings.items.selfImprovePromptNote')"
        :warning="t('settings.items.selfImproveWritePromptWarning')"
        @update:model-value="(v) => save('write_prompt', String(v ?? ''))"
      />
    </SettingsCard>

    <!-- 高级：默认收起，开关太多时用户不知道该看哪个 -->
    <SettingsCard>
      <button
        class="si-advanced-toggle"
        type="button"
        :aria-expanded="advancedOpen"
        data-advanced-toggle
        @click="advancedOpen = !advancedOpen"
      >
        <ChevronDown :size="14" class="si-advanced-chevron" :class="{ 'is-open': advancedOpen }" />
        {{ t('settings.items.selfImproveAdvanced') }}
      </button>
      <template v-if="advancedOpen">
        <p class="si-desc">{{ t('settings.items.selfImproveAdvancedDesc') }}</p>
        <SettingsItem
          :label="t('settings.items.selfImproveInjectManagedOnly')"
          setting-key="self_improve.inject_managed_only"
          type="switch"
          :model-value="cfg.inject_managed_only"
          :disabled="saving"
          :description="t('settings.items.selfImproveInjectManagedOnlyDesc')"
          @update:model-value="(v) => save('inject_managed_only', !!v)"
        />
        <SettingsItem
          :label="t('settings.items.selfImproveInjectPinned')"
          setting-key="self_improve.inject_pinned"
          type="switch"
          :model-value="cfg.inject_pinned"
          :disabled="saving"
          :description="t('settings.items.selfImproveInjectPinnedDesc')"
          @update:model-value="(v) => save('inject_pinned', !!v)"
        />
        <SettingsItem
          :label="t('settings.items.selfImproveLogReads')"
          setting-key="self_improve.log_reads"
          type="switch"
          :model-value="cfg.log_reads"
          :disabled="saving"
          :description="t('settings.items.selfImproveLogReadsDesc')"
          @update:model-value="(v) => save('log_reads', !!v)"
        />
        <SettingsItem
          :label="t('settings.items.selfImproveApplyOnTimer')"
          setting-key="self_improve.apply_on_timer"
          type="switch"
          :model-value="cfg.apply_on_timer"
          :disabled="saving"
          :description="t('settings.items.selfImproveApplyOnTimerDesc')"
          @update:model-value="(v) => save('apply_on_timer', !!v)"
        />
        <SettingsItem
          :label="t('settings.items.selfImproveMaxInputTokens')"
          setting-key="self_improve.max_input_tokens"
          type="number"
          :model-value="cfg.max_input_tokens"
          :min="0"
          :max="2000000"
          :disabled="saving"
          :description="t('settings.items.selfImproveMaxInputTokensDesc')"
          @update:model-value="(v) => saveNumber('max_input_tokens', v)"
        />
      </template>
    </SettingsCard>

    <p class="si-footnote">{{ t('settings.items.selfImproveFootnote') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown } from 'lucide-vue-next'
import SettingsCard from './SettingsCard.vue'
import SettingsItem from './SettingsItem.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { appLog } from '@/utils/appLog'
import { apiGet } from '@/utils/api'
import { refreshStatus } from '@/plugins/selfimprove/store'

/**
 * 自我提升的设置页。
 *
 * 所有配置项都在这里（设计 7.6），页签里不放设置。常用项露在外面，其余收进
 * 「高级」：开关太多，出问题时用户不知道该看哪个。
 *
 * 写入走 `PATCH /api/config` 的整块 `self_improve`（与后端 `SelfImproveConfig`
 * 的 yaml 标签一一对应），保存成功 toast，失败显示错误并保留原值。
 */
const { t } = useI18n()
const toast = useToast()
const { serverConfig, loadConfig, patchConfig } = useSettingsConfig()

const TAG = 'SelfImproveSetting'

type Block = Record<string, unknown>

const DEFAULTS: Block = {
  enabled: false,
  provider_id: '',
  interval: '24h',
  at: '03:00',
  max_duration: '30m',
  catch_up: true,
  model: '',
  max_input_tokens: 0,
  max_skill_writes: 5,
  max_sessions_per_run: 20,
  project_context: true,
  allow_create_skill: false,
  allow_cross_project: false,
  allow_promote_global: false,
  promote_min_projects: 2,
  inject_managed_only: true,
  inject_pinned: true,
  log_reads: true,
  apply_on_timer: true,
  history_keep_versions: 20,
  history_keep_days: 30,
  rejected_keep: 200,
  memory_inject_enabled: true,
  memory_inject_limit: 1500,
  memory_max_entries: 100,
  memory_checkup_days: 7,
  analyze_prompt: '',
  write_prompt: '',
}

const MAX_PROMPT = 20000

/** Local copy of the block; the row controls bind here, saves go back to the server. */
const cfg = reactive<Block>({ ...DEFAULTS })
const saving = ref(false)
const advancedOpen = ref(false)

const atInvalid = computed(() => typeof cfg.at === 'string' && cfg.at !== '' && !/^([01]\d|2[0-3]):[0-5]\d$/.test(cfg.at))

interface ProviderOption {
  value: string
  label: string
}

const providers = ref<ProviderOption[]>([])

/** The block's provider_id is a number or null; the shared select speaks strings. */
const providerValue = computed(() => {
  const v = cfg.provider_id
  return v === null || v === undefined || v === '' ? '' : String(v)
})

const providerOptions = computed<ProviderOption[]>(() => [
  { value: '', label: t('settings.items.selfImproveProviderDefault') },
  ...providers.value,
])

async function loadProviders(): Promise<void> {
  try {
    const data = await apiGet<{ providers?: Array<{ id: number; name: string }> }>('/api/providers')
    providers.value = (data.providers ?? []).map((p) => ({ value: String(p.id), label: p.name }))
  } catch (e) {
    // A provider list that fails to load must not block the rest of the page:
    // the model field still works, and the row falls back to "default".
    appLog.d(TAG, 'provider list failed', e)
  }
}

function saveProvider(raw: unknown): void {
  const v = String(raw ?? '')
  void persist({ ...cfg, provider_id: v === '' ? null : Number(v) }, 'provider_id')
}

function readBlock(): void {
  const raw = (serverConfig.value as Record<string, unknown>)?.self_improve as Block | undefined
  Object.assign(cfg, DEFAULTS, raw ?? {})
}

onMounted(async () => {
  if (!serverConfig.value || !(serverConfig.value as Record<string, unknown>).self_improve) {
    await loadConfig()
  }
  readBlock()
  void loadProviders()
})

async function persist(next: Block, revertKey: string): Promise<void> {
  const previous = cfg[revertKey]
  Object.assign(cfg, next)
  saving.value = true
  try {
    await patchConfig({ self_improve: next })
    readBlock()
    toast.show(t('settings.items.selfImproveSaved'), { icon: 'success', type: 'success' })
    // `enabled` changes what the panel says and whether the badge matters.
    void refreshStatus()
  } catch (e) {
    appLog.w(TAG, 'save failed', e)
    cfg[revertKey] = previous
    toast.show(t('settings.items.selfImproveSaveFailed'), { icon: 'warning', type: 'error' })
  } finally {
    saving.value = false
  }
}

/** The whole block with one key replaced (PATCH is a partial merge). */
function withChange(key: string, value: unknown): Block {
  return { ...cfg, [key]: value }
}

function save(key: string, value: unknown): void {
  void persist(withChange(key, value), key)
}

function saveNumber(key: string, raw: unknown): void {
  const n = Number(raw)
  if (!Number.isFinite(n)) return
  save(key, Math.trunc(n))
}
</script>

<style scoped>
.selfimprove-setting {
  padding: var(--space-4);
  background: var(--panel-page-bg);
  min-height: 100%;
}

.selfimprove-setting > :deep(.settings-card:last-of-type) {
  margin-bottom: var(--space-3);
}

.si-desc {
  margin: 0;
  padding: 0 var(--space-7) var(--space-3);
  font-size: var(--font-size-sm);
  line-height: 1.5;
  color: var(--text-muted);
}

.si-advanced-toggle {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-4) var(--space-4);
  border: none;
  background: transparent;
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  text-align: left;
  cursor: pointer;
}

.si-advanced-chevron {
  color: var(--text-muted);
  transition: transform var(--duration-base);
}

.si-advanced-chevron.is-open {
  transform: rotate(180deg);
}

.si-footnote {
  margin: 0;
  padding: 0 var(--space-2);
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-muted);
}
</style>
