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
            :disabled="!available"
            :data-setting-key="row.key"
            @change="onToggle(row.key, ($event.target as HTMLInputElement).checked)"
          />
          <span class="settings-item__switch-track"></span>
        </label>
        <!-- 浏览器里也能按：把按键记下来（和使用中显示的值一致），只是不生效。
             置灰而不是隐藏 —— 藏起来用户只会以为这功能没了。 -->
        <input
          v-else
          type="text"
          class="tools-shortcut"
          :class="{ 'tools-shortcut--inactive': !available }"
          :value="shortcutLabel"
          :disabled="!available"
          :data-setting-key="row.key"
          readonly
          @keydown="onShortcutKey"
        />
      </div>
    </div>
    <!-- 这两行在任何环境都显示。浏览器里全局快捷键不可能生效（网页抢不到
         页面之外的按键），但把它藏起来只会让人以为功能被删了 —— 所以照常
         显示已存的绑定，只置灰，并在下面说清「只在桌面客户端生效」。 -->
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

/** 截图是桌面壳的能力：桥接方法不在就说明这个环境没有截图工具 ——
 *  行照常显示，只是控件置灰，并带上一句「只在桌面客户端生效」。 */
const available = computed(() => typeof getNative()?.getScreenshotHotkey === 'function')

const rows = computed(() => [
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
])

/** 已存的绑定原样显示（`F1` / `Ctrl+Shift+A`）。它是壳自己存的
 *  同一种手写格式，不要拿语音快捷键的解析器去过一遍 —— 那套只认「能按住
 *  的组合」，解析不了就退回默认值，会把用户真正的设置显示成 F1。 */
const shortcutLabel = computed(() => String(localConfig.screenshotHotkey ?? 'F1'))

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
  /* 卡片内容块：留白见 HelperModelSetting 同款说明（卡片自身不给内边距）。 */
  padding: var(--space-6) var(--space-7);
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
/* 环境做不到（浏览器）时的样子：值照常显示，但一眼看得出按不动。 */
.tools-shortcut--inactive {
  opacity: var(--opacity-muted);
}
.tools-screenshot-ctl :deep(.settings-item__switch-input:disabled + .settings-item__switch-track) {
  opacity: var(--opacity-muted);
}
.tools-screenshot-note {
  margin: var(--space-2) 0 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
</style>
