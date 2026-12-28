<template>
  <div class="gallery">
    <header class="gallery__top">
      <div class="gallery__brand">
        <img class="gallery__logo" src="/logo-64.png" alt="" />
        <div>
          <h1 class="gallery__title">ClawBench 组件样例库</h1>
          <p class="gallery__sub">
            页面里的样例都是 web/src/components 下的真实组件，用的是同一份全局样式与同一套主题。
            改完组件刷新本页即可看到效果。
          </p>
        </div>
      </div>
      <div class="gallery__controls">
        <label class="gallery__ctrl">
          <span>主题</span>
          <select v-model="theme" class="gallery__select" @change="applyTheme">
            <option value="auto">跟随系统</option>
            <option v-for="t in themes" :key="t.id" :value="t.id">{{ t.id }}</option>
          </select>
        </label>
        <label class="gallery__ctrl">
          <span>缩放</span>
          <input
            v-model.number="scale"
            type="range"
            min="0.5"
            max="2"
            step="0.05"
            @input="applyScale"
          />
          <code>{{ Math.round(scale * 100) }}%</code>
        </label>
      </div>
    </header>

    <nav class="gallery__nav">
      <a
        v-for="s in sections"
        :key="s.id"
        class="gallery__nav-link"
        :class="{ active: active === s.id }"
        :href="'#' + s.id"
        @click="active = s.id"
      >{{ s.label }}</a>
    </nav>

    <main class="gallery__main">
      <section id="tokens" class="gallery__section">
        <h2 class="gallery__h2">设计 token</h2>
        <TokensSection :current-theme="currentTheme" :theme-base="themeBase" :current-scale="scale" />
      </section>

      <section id="basics" class="gallery__section">
        <h2 class="gallery__h2">基础控件与展示</h2>
        <BasicsSection />
      </section>

      <section id="forms" class="gallery__section">
        <h2 class="gallery__h2">表单控件</h2>
        <FormsSection />
      </section>

      <section id="overlays" class="gallery__section">
        <h2 class="gallery__h2">弹层与浮层</h2>
        <OverlaysSection />
      </section>

      <section id="data" class="gallery__section">
        <h2 class="gallery__h2">数据展示与页面外壳</h2>
        <DataSection />
      </section>

      <section id="catalog" class="gallery__section">
        <h2 class="gallery__h2">全部组件清单（{{ catalog.length }} 个）</h2>
        <p class="gallery__hint">
          下面这份清单由构建期扫描 web/src/components 下所有 .vue 生成，永远与磁盘一致。
          带「样例」标记的是上面已经有可交互样例的公共组件；其余组件按目录列出路径，需要时按路径直接查看源码。
        </p>
        <div class="catalog">
          <div v-for="g in grouped" :key="g.group" class="catalog__group">
            <h3 class="catalog__group-title">
              {{ g.group }}
              <span class="catalog__count">{{ g.items.length }}</span>
            </h3>
            <ul class="catalog__list">
              <li v-for="item in g.items" :key="item.path" class="catalog__item">
                <code class="catalog__name">{{ item.name }}</code>
                <span v-if="item.live" class="catalog__tag">样例</span>
                <span class="catalog__path">{{ item.path }}</span>
              </li>
            </ul>
          </div>
        </div>
      </section>
    </main>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { THEMES, resolveThemeId, applyThemeAttributes } from '@/utils/themeMeta'
import { applyUIScale } from '@/utils/uiScale'
import TokensSection from './sections/TokensSection.vue'
import BasicsSection from './sections/BasicsSection.vue'
import FormsSection from './sections/FormsSection.vue'
import OverlaysSection from './sections/OverlaysSection.vue'
import DataSection from './sections/DataSection.vue'
import { buildCatalog, groupCatalog } from './catalog'
import { LIVE_COMMON_COMPONENTS } from './liveSamples'

const THEME_KEY = 'clawbench-settings-theme'
const SCALE_KEY = 'clawbench-settings-uiScale'

const sections = [
  { id: 'tokens', label: '设计 token' },
  { id: 'basics', label: '基础控件' },
  { id: 'forms', label: '表单控件' },
  { id: 'overlays', label: '弹层浮层' },
  { id: 'data', label: '数据与外壳' },
  { id: 'catalog', label: '全部清单' },
]
const active = ref('tokens')

const themes = THEMES
const theme = ref(readTheme())
const scale = ref(readScale())
const currentTheme = ref(document.documentElement.getAttribute('data-theme') || '')
const themeBase = ref(document.documentElement.getAttribute('data-theme-base') || 'light')

function readTheme(): string {
  try {
    const raw = localStorage.getItem(THEME_KEY)
    if (raw) {
      const v = JSON.parse(raw)
      if (typeof v === 'string' && v) return v
    }
  } catch {
    /* ignore */
  }
  return 'auto'
}

function readScale(): number {
  try {
    const raw = localStorage.getItem(SCALE_KEY)
    if (raw !== null) {
      const n = Number(JSON.parse(raw))
      if (isFinite(n) && n > 0) return Math.min(2, Math.max(0.5, n))
    }
  } catch {
    /* ignore */
  }
  return 1
}

function applyTheme() {
  const resolved = resolveThemeId(theme.value)
  applyThemeAttributes(resolved)
  try {
    localStorage.setItem(THEME_KEY, JSON.stringify(theme.value))
  } catch {
    /* ignore */
  }
  currentTheme.value = resolved
  themeBase.value = document.documentElement.getAttribute('data-theme-base') || 'light'
}

function applyScale() {
  applyUIScale(scale.value)
  try {
    localStorage.setItem(SCALE_KEY, JSON.stringify(scale.value))
  } catch {
    /* ignore */
  }
}

const catalog = computed(() => buildCatalog(LIVE_COMMON_COMPONENTS))
const grouped = computed(() => groupCatalog(catalog.value))
</script>

<style scoped>
.gallery {
  max-width: calc(1180 * var(--dp));
  margin: 0 auto;
  padding: var(--space-8) var(--space-7) var(--space-10);
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.gallery__top {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-6);
  align-items: flex-start;
  justify-content: space-between;
}

.gallery__brand {
  display: flex;
  gap: var(--space-5);
  align-items: flex-start;
  min-width: 0;
}

.gallery__logo {
  width: calc(36 * var(--dp));
  height: calc(36 * var(--dp));
  border-radius: var(--radius-sm);
}

.gallery__title {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.gallery__sub {
  margin: 0;
  max-width: calc(560 * var(--dp));
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}

.gallery__controls {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-6);
  align-items: center;
}

.gallery__ctrl {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.gallery__ctrl code {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.gallery__select {
  height: calc(24 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  padding: 0 var(--space-3);
}

.gallery__nav {
  position: sticky;
  top: 0;
  z-index: 10;
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: var(--space-3) 0;
  background: color-mix(in srgb, var(--bg-primary) 92%, transparent);
  backdrop-filter: blur(6px);
  border-bottom: 1px solid var(--border-color);
}

.gallery__nav-link {
  padding: var(--space-2) var(--space-5);
  border-radius: var(--radius-full);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  text-decoration: none;
  transition: background var(--duration-fast), color var(--duration-fast);
}

.gallery__nav-link:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
}

.gallery__nav-link.active {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.gallery__main {
  display: flex;
  flex-direction: column;
  gap: var(--space-9);
}

.gallery__section {
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
  scroll-margin-top: calc(48 * var(--dp));
}

.gallery__h2 {
  margin: 0;
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.gallery__hint {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}

.catalog {
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
}

.catalog__group {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  padding: var(--space-6);
  background: var(--bg-secondary);
}

.catalog__group-title {
  margin: 0 0 var(--space-4);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  display: flex;
  align-items: center;
  gap: var(--space-4);
}

.catalog__count {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-normal);
  color: var(--text-muted);
}

.catalog__list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(300 * var(--dp)), 1fr));
  gap: var(--space-3);
}

.catalog__item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
}

.catalog__name {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-primary);
  flex-shrink: 0;
}

.catalog__tag {
  font-size: var(--font-size-2xs);
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
  flex-shrink: 0;
}

.catalog__path {
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}
</style>
