<template>
  <!-- 工具 / 翻译：一个模型，文本（议题/合并请求/表格/网页预览）、邮件正文、
       PDF 译文都用它。不拆成两个 —— 它们要的是同一件事（把一段文字完整换一种
       语言），拆开只会让用户配两遍、还可能配成两个不一样的。 -->
  <div class="tools-translate">
    <div
      v-for="scene in scenes"
      :key="scene.id"
      class="tools-translate-row"
      :data-scene="scene.id"
    >
      <div class="tools-translate-body">
        <div class="tools-translate-title">{{ t(scene.labelKey) }}</div>
        <div class="tools-translate-desc">{{ t(scene.hintKey) }}</div>
      </div>
      <button
        type="button"
        class="tools-pick"
        :class="{ 'tools-pick--own': hasOwn(scene.id) }"
        :data-action="`pick-${scene.id}`"
        @click="openPicker(scene.id)"
      >
        <span class="tools-pick-text">{{ sceneLabel(scene.id) }}</span>
      </button>
    </div>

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
import HelperModelPicker from './HelperModelPicker.vue'
import { apiPatch } from '@/utils/api'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { providerNameOf } from '@/utils/providerNames'
import { appLog } from '@/utils/appLog'
import { HELPER_MODEL_SCENES } from '@/utils/helperModelScenes'

defineProps<{ description?: string }>()

const { t } = useI18n()
const { serverConfig, loadConfig } = useSettingsConfig()
const toast = useToast()

/** 这一页只管「翻译」这一个场景，其它场景在「辅助模型」那一页。 */
const scenes = HELPER_MODEL_SCENES.filter((s) => s.id === 'translate')

const pickerOpen = ref(false)
const pickerScene = ref<string | null>(null)

const cfg = computed(() => {
  return (serverConfig.value.helper_model ?? {}) as {
    tasks?: Record<string, { provider_id?: number; model?: string }>
  }
})

function hasOwn(id: string): boolean {
  return ((cfg.value.tasks ?? {})[id]?.provider_id ?? 0) > 0
}

function sceneLabel(id: string): string {
  const entry = (cfg.value.tasks ?? {})[id]
  if (!entry?.provider_id) return t('settings.items.helperModelFollowGeneral')
  const provider = providerNameOf(entry.provider_id)
  const model = entry.model ?? ''
  if (!model) return provider ?? ''
  return provider ? `${provider} · ${model}` : model
}

const pickerSceneLabel = computed(() => {
  const meta = scenes.find((s) => s.id === pickerScene.value)
  return meta ? t(meta.labelKey) : ''
})

function openPicker(scene: string) {
  pickerScene.value = scene
  pickerOpen.value = true
}

async function onPicked(payload: { providerId: number | null; model: string }) {
  const scene = pickerScene.value
  if (!scene) return
  try {
    await apiPatch('/api/config', {
      helper_model: {
        tasks: payload.providerId === null
          ? { [scene]: null }
          : { [scene]: { provider_id: payload.providerId, model: payload.model } },
      },
    })
    await loadConfig()
  } catch (err) {
    appLog.w('ToolsTranslateSetting', 'save failed', err)
    toast.show(err instanceof Error ? err.message : String(err), { type: 'error', icon: 'error' })
  }
}
</script>

<style scoped>
.tools-translate {
  display: flex;
  flex-direction: column;
  /* 卡片内容块：留白见 HelperModelSetting 同款说明（卡片自身不给内边距）。 */
  padding: var(--space-6) var(--space-7);
}
.tools-translate-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) 0;
  border-bottom: 1px solid var(--table-border);
}
.tools-translate-row:last-child {
  border-bottom: none;
}
.tools-translate-body {
  min-width: 0;
  flex: 1;
}
.tools-translate-title {
  font-size: var(--font-size-md);
}
.tools-translate-desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  margin-top: 2px;
  line-height: 1.45;
}
.tools-pick {
  display: inline-flex;
  align-items: center;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  border-radius: var(--radius-md);
  padding: 6px 10px;
  font-size: var(--font-size-sm);
  font-family: inherit;
  color: inherit;
  cursor: pointer;
  max-width: 240px;
}
.tools-pick:hover {
  background: var(--bg-hover);
}
.tools-pick--own {
  color: var(--accent-color);
  border-color: var(--accent-color);
  background: var(--bg-secondary);
}
.tools-pick-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
