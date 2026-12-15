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
        :label="t('settings.items.helperSceneSelfImprove')"
        setting-key="helperTask:self_improve"
        type="action"
        :model-value="modelLabel"
        :description="t('settings.items.helperSceneSelfImproveDesc')"
        @click="openModelPicker"
      />
      <p class="si-desc">{{ t('settings.items.selfImproveModelNote') }}</p>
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
      <!-- 删除的保留期：记忆和技能共用这一个窗口，到期才真删 -->
      <SettingsItem
        :label="t('settings.items.selfImproveDeleteRetentionDays')"
        setting-key="self_improve.delete_retention_days"
        type="number"
        :model-value="cfg.delete_retention_days"
        :min="1"
        :max="365"
        :disabled="saving"
        :description="t('settings.items.selfImproveDeleteRetentionDaysDesc')"
        @update:model-value="(v) => saveNumber('delete_retention_days', v)"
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

    <!-- 自我提升模型的场景选择器：写的是 helper_model.tasks.self_improve。 -->
    <HelperModelPicker
      :open="pickerOpen"
      scene="self_improve"
      :scene-label="t('settings.items.helperSceneSelfImprove')"
      @update:open="pickerOpen = $event"
      @picked="onModelPicked"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown } from 'lucide-vue-next'
import SettingsCard from './SettingsCard.vue'
import SettingsItem from './SettingsItem.vue'
import HelperModelPicker from './HelperModelPicker.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { appLog } from '@/utils/appLog'
import { apiPatch } from '@/utils/api'
import { providerNameOf } from '@/utils/providerNames'
import { refreshStatus } from '@/plugins/selfimprove/store'

/**
 * 自我提升的设置页。
 *
 * 所有配置项都在这里（设计 7.6），页签里不放设置。常用项露在外面，其余收进
 * 「高级」：开关太多，出问题时用户不知道该看哪个。
 *
 * 写入走 `PATCH /api/config` 的整块 `self_improve`（与后端 `SelfImproveConfig`
 * 的 yaml 标签一一对应），保存成功 toast，失败显示错误并保留原值。
 *
 * 「自我提升模型」不在这里存：它是辅助模型的一个场景
 * （`helper_model.tasks.self_improve`），所以这一页只给一行选择器，选完 PATCH
 * 的是 helper_model。两处（这里 + 辅助模型页）读写的是同一个配置项。
 */
const { t } = useI18n()
const toast = useToast()
const { serverConfig, loadConfig, patchConfig } = useSettingsConfig()

const TAG = 'SelfImproveSetting'

type Block = Record<string, unknown>

const DEFAULTS: Block = {
  enabled: false,
  interval: '24h',
  at: '03:00',
  max_duration: '30m',
  catch_up: true,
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
  history_keep_versions: 20,
  history_keep_days: 30,
  rejected_keep: 200,
  memory_inject_enabled: true,
  memory_inject_limit: 1500,
  memory_max_entries: 100,
  delete_retention_days: 7,
}


/** Local copy of the block; the row controls bind here, saves go back to the server. */
const cfg = reactive<Block>({ ...DEFAULTS })
const saving = ref(false)
const advancedOpen = ref(false)

const atInvalid = computed(() => typeof cfg.at === 'string' && cfg.at !== '' && !/^([01]\d|2[0-3]):[0-5]\d$/.test(cfg.at))

/** 自我提升模型这一行的当前值：没单独配就显示「跟随通用辅助模型」。 */
const modelLabel = computed(() => {
  const tasks = (serverConfig.value?.helper_model as
    | { tasks?: Record<string, { provider_id?: number; model?: string }> }
    | undefined)?.tasks
  const own = tasks?.self_improve
  if (!own?.provider_id) return t('settings.items.helperModelFollowGeneral')
  // A stale provider_id (deleted provider) has no name yet: fall back to the
  // id instead of an empty string, or the row reads blank.
  const provider =
    providerNameOf(own.provider_id) || t('settings.items.providerFallbackName', { id: own.provider_id })
  const model = own.model ?? ''
  return model ? `${provider} · ${model}` : provider
})

const pickerOpen = ref(false)

function openModelPicker(): void {
  pickerOpen.value = true
}

/** 选好了：写的是辅助模型的任务条目，不是 self_improve 块。 */
async function onModelPicked(payload: { providerId: number | null; model: string }): Promise<void> {
  try {
    await apiPatch('/api/config', {
      helper_model: {
        tasks: payload.providerId === null
          ? { self_improve: null }
          : { self_improve: { provider_id: payload.providerId, model: payload.model } },
      },
    })
    await loadConfig()
  } catch (e) {
    appLog.w(TAG, 'save scene model failed', e)
    toast.show(e instanceof Error ? e.message : String(e), { type: 'error', icon: 'error' })
  }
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
