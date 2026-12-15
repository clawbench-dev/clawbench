<template>
  <!-- 工具 / 截图：全局截图快捷键。原来在「客户端」页里，和浮动窗口、关闭按钮、
       安卓实时更新混在一起 —— 那些是这个应用自身的行为，截图是工具，两回事。 -->
  <div class="tools-screenshot">
    <div
      v-for="row in rows"
      :key="row.key"
      class="tools-screenshot-row"
    >
      <div class="tools-screenshot-body">
        <div class="tools-screenshot-title">{{ t(row.labelKey) }}</div>
        <div class="tools-screenshot-desc">{{ t(row.descKey) }}</div>
      </div>
      <div class="tools-screenshot-ctl">
        <label v-if="row.key === 'screenshotHotkeyEnabled'" class="settings-item__switch">
          <input
            type="checkbox"
            class="settings-item__switch-input"
            :checked="!!localConfig.screenshotHotkeyEnabled"
            :data-setting-key="row.key"
            @change="onToggle(row.key, ($event.target as HTMLInputElement).checked)"
          />
          <span class="settings-item__switch-track"></span>
        </label>
        <input
          v-else
          type="text"
          class="tools-shortcut"
          :value="String(localConfig.screenshotHotkey ?? 'F1')"
          :data-setting-key="row.key"
          readonly
          @keydown="onShortcutKey"
        />
      </div>
    </div>
    <p v-if="!available" class="tools-screenshot-note">{{ t('settings.items.toolsScreenshotDesktopOnly') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { getNative } from '@/utils/clawbenchNative'

defineProps<{ description?: string }>()

const { t } = useI18n()
const { localConfig, setLocalConfig } = useSettingsConfig()

/** 截图是桌面壳的能力：桥接方法不在就说明这个环境没有截图工具，两行都不显示。 */
const available = computed(() => typeof getNative()?.getScreenshotHotkey === 'function')

const rows = computed(() =>
  available.value
    ? [
        {
          key: 'screenshotHotkeyEnabled',
          labelKey: 'settings.items.screenshotHotkeyEnabled',
          descKey: 'settings.items.screenshotHotkeyEnabledDesc',
        },
        {
          key: 'screenshotHotkey',
          labelKey: 'settings.items.screenshotHotkey',
          descKey: 'settings.items.screenshotHotkeyDesc',
        },
      ]
    : [],
)

function onToggle(key: string, value: boolean) {
  setLocalConfig(key, value)
}

function onShortcutKey(e: KeyboardEvent) {
  // 截图快捷键的录制由壳自己接管（设置页其它地方是同一个交互）；这里只挡住
  // 浏览器的默认行为，避免按 F1 弹帮助。
  e.preventDefault()
}
</script>

<style scoped>
.tools-screenshot {
  display: flex;
  flex-direction: column;
}
.tools-screenshot-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) 0;
  border-bottom: 1px solid var(--table-border);
}
.tools-screenshot-row:last-child {
  border-bottom: none;
}
.tools-screenshot-body {
  min-width: 0;
  flex: 1;
}
.tools-screenshot-title {
  font-size: var(--font-size-md);
}
.tools-screenshot-desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  margin-top: 2px;
  line-height: 1.45;
}
.tools-screenshot-ctl {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
}
.tools-shortcut {
  width: 110px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  padding: 5px 9px;
  font-size: var(--font-size-sm);
  font-family: inherit;
  text-align: center;
  color: inherit;
  background: var(--bg-primary);
}
.tools-screenshot-note {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
</style>
