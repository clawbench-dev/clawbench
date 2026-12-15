<template>
  <!-- 辅助模型：一个小模型干的活全在这一页 —— 顶部是通用辅助模型（兜底），
       下面 8 个场景各自可选。某个场景选了就用它自己的，没选就跟随通用。 -->
  <div class="helper-model-page">
    <p class="helper-hint">{{ t('settings.items.helperModelDesc') }}</p>

    <!-- 常驻提示：还没配通用辅助模型。弹窗被「以后再说」关掉之后靠它，用户仍然
         知道这里还差一件事。「不再提醒」也在这里 —— 弹窗的那个第三按钮是危险
         动作的二次确认控件（删会话那种），用在"不再提醒"上会让人按两下还
         不知道发生了什么，所以出口只给这一条。 -->
    <div v-if="!generalModel" class="helper-banner" role="status" data-role="unconfigured-banner">
      <span>{{ t('settings.items.helperModelBannerText') }}</span>
      <button
        type="button"
        class="helper-banner-dismiss"
        data-action="dismiss-reminder"
        @click="dismissReminder"
      >
        {{ t('settings.items.helperModelBannerDismiss') }}
      </button>
      <button type="button" class="helper-banner-go" @click="openPicker(null)">
        {{ t('settings.items.helperModelBannerGo') }}
      </button>
    </div>

    <!-- 通用辅助模型 -->
    <div class="helper-card helper-card--general">
      <div class="helper-card-head">
        <div class="helper-card-ic"><Sparkles :size="15" /></div>
        <div class="helper-card-body">
          <div class="helper-card-title">{{ t('settings.items.helperModelGeneral') }}</div>
          <div class="helper-card-desc">{{ t('settings.items.helperModelGeneralDesc') }}</div>
        </div>
      </div>
      <button
        type="button"
        class="helper-pick"
        :class="{ 'helper-pick--empty': !generalModel }"
        data-action="pick-general"
        @click="openPicker(null)"
      >
        <span class="helper-pick-text">{{ generalLabel || t('settings.items.helperModelNotPicked') }}</span>
        <ChevronDown :size="14" />
      </button>
    </div>

    <!-- 8 个场景 -->
    <div class="helper-toolbar">
      <span class="helper-toolbar-count">
        {{ t('settings.items.helperModelOwnCount', { own: ownCount, total: tasks.length }) }}
      </span>
      <button
        type="button"
        class="helper-clear-btn"
        :disabled="ownCount === 0"
        data-action="clear-all"
        @click="clearAll"
      >
        {{ t('settings.items.helperModelClearAll') }}
      </button>
    </div>

    <div class="helper-scenes">
      <div
        v-for="task in tasks"
        :key="task.id"
        class="helper-scene"
        :data-scene="task.id"
      >
        <div class="helper-scene-body">
          <div class="helper-scene-title">{{ t(task.labelKey) }}</div>
          <div class="helper-scene-desc">{{ t(task.hintKey) }}</div>
        </div>
        <button
          type="button"
          class="helper-pick helper-pick--scene"
          :class="{ 'helper-pick--own': hasOwn(task.id) }"
          :data-action="`pick-${task.id}`"
          @click="openPicker(task.id)"
        >
          <span class="helper-pick-text">{{ sceneLabel(task.id) }}</span>
          <ChevronDown :size="14" />
        </button>
      </div>
    </div>

    <!-- 选择器：通用辅助模型传 null，场景传 id -->
    <HelperModelPicker
      :open="pickerOpen"
      :scene="pickerScene"
      :scene-label="pickerSceneLabel"
      @update:open="pickerOpen = $event"
      @picked="onPicked"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, Sparkles } from 'lucide-vue-next'
import HelperModelPicker from './HelperModelPicker.vue'
import { apiPatch } from '@/utils/api'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { providerNameOf } from '@/utils/providerNames'
import { appLog } from '@/utils/appLog'
import { HELPER_MODEL_SCENES } from '@/utils/helperModelScenes'
import { dismissHelperModelReminder } from '@/utils/helperModelReminder'

defineProps<{ description?: string }>()

const { t } = useI18n()
const { serverConfig, loadConfig } = useSettingsConfig()
const toast = useToast()

const tasks = HELPER_MODEL_SCENES

const pickerOpen = ref(false)
/** null = 通用辅助模型；字符串 = 某个场景的 id。 */
const pickerScene = ref<string | null>(null)

const cfg = computed(() => {
  return (serverConfig.value.helper_model ?? {}) as {
    provider_id?: number
    model?: string
    tasks?: Record<string, { provider_id?: number; model?: string }>
  }
})

const generalModel = computed(() => cfg.value.model ?? '')
const generalLabel = computed(() => {
  const model = generalModel.value
  if (!model) return ''
  const provider =
    providerNameOf(cfg.value.provider_id) || t('settings.items.providerFallbackName', { id: cfg.value.provider_id })
  return provider ? `${provider} · ${model}` : model
})

const ownCount = computed(() => {
  const tasksCfg = cfg.value.tasks ?? {}
  return tasks.filter((s) => (tasksCfg[s.id]?.provider_id ?? 0) > 0).length
})

function hasOwn(id: string): boolean {
  return ((cfg.value.tasks ?? {})[id]?.provider_id ?? 0) > 0
}

function sceneLabel(id: string): string {
  const entry = (cfg.value.tasks ?? {})[id]
  if (!entry || !entry.provider_id) return t('settings.items.helperModelFollowGeneral')
  // A stale provider_id (deleted provider) has no name yet: fall back to the
  // id instead of an empty string, or the row reads blank.
  const provider =
    providerNameOf(entry.provider_id) || t('settings.items.providerFallbackName', { id: entry.provider_id })
  const model = entry.model ?? ''
  return model ? `${provider} · ${model}` : provider
}

const pickerSceneLabel = computed(() => {
  if (pickerScene.value === null) return t('settings.items.helperModelGeneral')
  const meta = tasks.find((s) => s.id === pickerScene.value)
  return meta ? t(meta.labelKey) : ''
})

function openPicker(scene: string | null) {
  pickerScene.value = scene
  pickerOpen.value = true
}

/** 「不再提醒」：记住这个选择，以后不再弹「还没配通用辅助模型」的对话框。
 *
 * 常驻提示仍然在（banner 不藏在 dismissed 后面）：用户说了"不再提醒"是别再
 * 打断他，不是"别告诉我还有件事没做"—— 他回到这一页时仍然应该看到状态。
 * 所以这里只关掉弹窗，banner 照旧显示，直到他真的配了通用辅助模型。 */
function dismissReminder() {
  // 只关掉"以后不再弹"这件事本身：弹窗不再出现
  // （shouldRemindHelperModelUnconfigured 读的是同一个标记），而这条常驻
  // 提示还留着 —— 用户说了"别再打断我"，不是"别告诉我这里还有件事没做"。
  dismissHelperModelReminder()
}

async function onPicked(payload: { providerId: number | null; model: string }) {
  const scene = pickerScene.value
  try {
    if (scene === null) {
      // 通用辅助模型
      await apiPatch('/api/config', {
        helper_model: payload.providerId
          ? { provider_id: payload.providerId, model: payload.model }
          : { provider_id: null, model: '' },
      })
    } else if (payload.providerId === null) {
      // 这个场景回到「跟随通用辅助模型」：清掉它自己的配置。
      await apiPatch('/api/config', { helper_model: { tasks: { [scene]: null } } })
    } else {
      await apiPatch('/api/config', {
        helper_model: { tasks: { [scene]: { provider_id: payload.providerId, model: payload.model } } },
      })
    }
    await loadConfig()
  } catch (err) {
    appLog.w('HelperModelSetting', 'save failed', err)
    toast.show(err instanceof Error ? err.message : String(err), { type: 'error', icon: 'error' })
  }
}

async function clearAll() {
  try {
    // 「全部用同一个」= 清掉每个场景自己的配置，全部回到通用辅助模型。
    await apiPatch('/api/config', { helper_model: { tasks_cleared: true } })
    await loadConfig()
  } catch (err) {
    appLog.w('HelperModelSetting', 'clear all failed', err)
    toast.show(err instanceof Error ? err.message : String(err), { type: 'error', icon: 'error' })
  }
}
</script>

<style scoped>
.helper-model-page {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  /* 这一块是设置卡片的内容（settingsFieldMap 的 cardBody）。卡片自身不给内边距
     （`.settings-card__body` 刻意是 0，好让 SettingsItem 行铺满卡片），所以
     整块内容的左右留白由这里给 —— 和同页的 SettingsItem 行对齐在同一个 16dp。
     忘了这句的后果就是条目顶着卡片左右边缘、和别的设置页对不齐。 */
  padding: var(--space-6) var(--space-7);
}
.helper-hint {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: 1.6;
}
.helper-card {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
  padding: var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.helper-card--general {
  background: var(--bg-secondary);
}
.helper-card-head {
  display: flex;
  gap: var(--space-3);
  align-items: flex-start;
}
.helper-card-ic {
  width: 28px;
  height: 28px;
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--accent-color);
  display: flex;
  align-items: center;
  justify-content: center;
  flex: none;
}
.helper-card-title {
  font-weight: 600;
}
.helper-card-desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: 1.5;
  margin-top: 2px;
}
.helper-pick {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  border-radius: var(--radius-md);
  padding: 6px 10px;
  font-size: var(--font-size-sm);
  font-family: inherit;
  color: inherit;
  cursor: pointer;
  max-width: 260px;
}
.helper-pick:hover {
  background: var(--bg-hover);
}
.helper-pick-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.helper-pick--empty {
  color: var(--text-muted);
  border-style: dashed;
}
.helper-pick--own {
  color: var(--accent-color);
  border-color: var(--accent-color);
  background: var(--bg-secondary);
}
.helper-banner {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  border-radius: var(--radius-md);
  padding: 9px 12px;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.helper-banner-go {
  margin-left: auto;
  border: none;
  background: transparent;
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  font-family: inherit;
  cursor: pointer;
  white-space: nowrap;
}
/* 「不再提醒」比「去配置」弱一档：不是主操作，也不该抢注意力。 */
.helper-banner-dismiss {
  border: none;
  background: transparent;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  font-family: inherit;
  cursor: pointer;
  white-space: nowrap;
}
.helper-toolbar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding-bottom: var(--space-2);
  border-bottom: 1px solid var(--table-border);
}
.helper-toolbar-count {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.helper-clear-btn {
  margin-left: auto;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  border-radius: var(--radius-md);
  padding: 5px 10px;
  font-size: var(--font-size-sm);
  font-family: inherit;
  color: inherit;
  cursor: pointer;
}
.helper-clear-btn:disabled {
  opacity: 0.45;
  cursor: default;
}
.helper-scenes {
  display: flex;
  flex-direction: column;
}
.helper-scene {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) 0;
  border-bottom: 1px solid var(--table-border);
}
.helper-scene:last-child {
  border-bottom: none;
}
.helper-scene-body {
  min-width: 0;
  flex: 1;
}
.helper-scene-title {
  font-size: var(--font-size-md);
}
.helper-scene-desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  margin-top: 2px;
  line-height: 1.45;
}
</style>
