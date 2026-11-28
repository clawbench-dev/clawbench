<template>
  <div class="appcenter-setting">
    <SettingsCard :title="t('appCenter.settings.dockSection')">
      <p class="appcenter-note">{{ t('appCenter.settings.dockDesc') }}</p>

      <ul v-if="dockable.length" class="appcenter-toggle-list">
        <li v-for="app in dockable" :key="app.id" class="appcenter-toggle-row">
          <label class="appcenter-toggle-label">
            <input
              type="checkbox"
              :checked="!isHidden(app.id)"
              @change="onToggle(app.id, $event)"
            />
            <img v-if="app.icon" class="appcenter-toggle-icon" :src="app.icon" alt="" aria-hidden="true" />
            <span>{{ app.name }}</span>
          </label>
          <span class="appcenter-toggle-meta">{{ kindLabel(app) }}</span>
        </li>
      </ul>
      <p v-else class="appcenter-note">{{ t('hostApps.manageEmpty') }}</p>
    </SettingsCard>

    <SettingsCard :title="t('appCenter.settings.installSection')">
      <p class="appcenter-note">{{ t('hostApps.manageEmptyHint') }}</p>
      <p class="appcenter-note">{{ t('appCenter.settings.installNote') }}</p>
    </SettingsCard>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import SettingsCard from './SettingsCard.vue'
import { loadHostApps, useHostApps, type HostApp } from '@/composables/useHostApps'

/**
 * 应用中心的配置页。
 *
 * 它管的是"应用中心自己怎么表现"，不是某一个应用的清单——清单在数据目录里，
 * 那才是应用的唯一来源。这里目前只有一项真实配置：哪些应用出现在左栏。
 * 它是**本机偏好**，所以存本地，不写服务端。
 */
const { t } = useI18n()
const { apps, isHidden, setHidden } = useHostApps()

/** 坏应用没有"显不显示"的意义：它本来就是坏的，列在这里只会让人困惑。 */
const dockable = computed<HostApp[]>(() => apps.value.filter((a) => !a.broken))

function kindLabel(app: HostApp): string {
  return app.kind === 'hosted' ? t('hostApps.kindHosted') : t('hostApps.kindFrontend')
}

function onToggle(id: string, ev: Event): void {
  const checked = (ev.target as HTMLInputElement).checked
  setHidden(id, !checked)
}

onMounted(() => {
  // 直接打开设置页（没先点过应用中心）时也要有列表。
  void loadHostApps()
})
</script>

<style scoped>
.appcenter-setting {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.appcenter-note {
  margin: 0 0 8px;
  color: var(--color-text-secondary, #666);
  font-size: 0.8125rem;
  line-height: 1.6;
}

.appcenter-toggle-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.appcenter-toggle-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 6px 0;
  border-bottom: 1px solid var(--color-border, #eee);
}

.appcenter-toggle-row:last-child {
  border-bottom: 0;
}

.appcenter-toggle-label {
  display: flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
}

.appcenter-toggle-icon {
  width: 18px;
  height: 18px;
  object-fit: contain;
  border-radius: 3px;
}

.appcenter-toggle-meta {
  color: var(--color-text-secondary, #666);
  font-size: 0.75rem;
}
</style>
