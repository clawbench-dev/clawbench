<template>
  <div class="tokens">
    <DemoCard
      title="颜色 token"
      file="web/css/variables.css"
      desc="全部颜色来自 CSS 变量，切换主题时整页一起变。不要写死十六进制色值——36 套主题里总会有一套被写死的颜色破坏。"
      code="background: var(--bg-secondary);
color: var(--text-primary);
border: 1px solid var(--border-color);"
    >
      <div class="swatches">
        <div v-for="t in colorTokens" :key="t.name" class="swatch">
          <span class="swatch__chip" :style="{ background: `var(${t.name})` }"></span>
          <code class="swatch__name">{{ t.name }}</code>
          <span class="swatch__use">{{ t.use }}</span>
        </div>
      </div>
    </DemoCard>

    <DemoCard
      title="字号与字体"
      file="web/css/variables.css"
      desc="七档字号 token，全部是 --dp 倍数，随根字号缩放。正文默认 --font-size-md。"
      code="font-size: var(--font-size-md);   /* 13 设计 px，默认 UI 文字 */
font-family: var(--font-mono);     /* 代码 */
font-weight: var(--font-weight-semibold);"
    >
      <div class="type-scale">
        <div v-for="s in fontSizes" :key="s.token" class="type-row">
          <span class="type-row__sample" :style="{ fontSize: `var(${s.token})` }">
            样式样例 Aa 123
          </span>
          <code class="type-row__token">{{ s.token }}</code>
          <span class="type-row__use">{{ s.use }}</span>
        </div>
      </div>
      <div class="mono-sample">monospace · var(--font-mono) · const x = 1</div>
    </DemoCard>

    <DemoCard
      title="间距 / 圆角 / 阴影 / 透明度 / 层级"
      file="web/css/variables.css"
      desc="间距 4px 基数（--space-1 … --space-10），圆角四档 + --radius-full。几何尺寸一律 calc(N * var(--dp))，不要写裸 px。"
      code="padding: var(--space-6);
gap: var(--space-4);
border-radius: var(--radius-md);
box-shadow: var(--shadow-md);"
    >
      <div class="space-row">
        <div v-for="s in spaces" :key="s.token" class="space-item">
          <span class="space-item__bar" :style="{ width: `var(${s.token})` }"></span>
          <code class="space-item__token">{{ s.token }}</code>
          <span class="space-item__use">{{ s.use }}</span>
        </div>
      </div>
      <div class="radius-row">
        <div v-for="r in radii" :key="r.token" class="radius-item">
          <span class="radius-item__box" :style="{ borderRadius: `var(${r.token})` }"></span>
          <code class="radius-item__token">{{ r.token }}</code>
        </div>
      </div>
      <div class="shadow-row">
        <div v-for="sh in shadows" :key="sh.token" class="shadow-item" :style="{ boxShadow: `var(${sh.token})` }">
          <code>{{ sh.token }}</code>
        </div>
      </div>
      <div class="opacity-row">
        <div v-for="o in opacities" :key="o.token" class="opacity-item" :style="{ opacity: `var(${o.token})` }">
          {{ o.use }}
        </div>
      </div>
      <div class="z-row">
        <div v-for="z in zLayers" :key="z.token" class="z-item">
          <code>{{ z.token }}</code>
          <span>{{ z.use }}</span>
        </div>
      </div>
    </DemoCard>

    <DemoCard
      title="主题与缩放"
      file="web/css/variables.css"
      desc="整套界面只由一个数字缩放：根字号。切换右上角主题与缩放，本页所有样例立刻跟着变——这就是为什么组件里不允许写死 px 和颜色。"
    >
      <div class="live-note">
        当前主题：<code>{{ currentTheme }}</code>（<code>data-theme-base={{ themeBase }}</code>），
        当前缩放：<code>{{ currentScale }}</code>
      </div>
    </DemoCard>
  </div>
</template>

<script setup lang="ts">
import DemoCard from '../DemoCard.vue'

defineProps<{
  currentTheme: string
  themeBase: string
  currentScale: number
}>()

const colorTokens = [
  { name: '--bg-primary', use: '页面 / 面板底' },
  { name: '--bg-secondary', use: '卡片 / 页头页脚底' },
  { name: '--bg-tertiary', use: '控件底 / 悬停底' },
  { name: '--bg-elevated', use: '浮层 / 弹层底' },
  { name: '--text-primary', use: '正文' },
  { name: '--text-secondary', use: '次要文字' },
  { name: '--text-muted', use: '弱化 / 占位' },
  { name: '--border-color', use: '发丝边框' },
  { name: '--accent-color', use: '主题色（仅图标与主操作）' },
  { name: '--color-green', use: '成功' },
  { name: '--color-yellow', use: '警告' },
  { name: '--color-red', use: '失败 / 危险' },
  { name: '--color-info', use: '信息' },
  { name: '--color-purple', use: '强调' },
]

const fontSizes = [
  { token: '--font-size-2xs', use: '角标、diff 行号槽' },
  { token: '--font-size-xs', use: '密集元信息、文件路径' },
  { token: '--font-size-sm', use: '紧凑正文、列表行' },
  { token: '--font-size-md', use: '默认 UI 文字' },
  { token: '--font-size-lg', use: '弹窗标题、主按钮' },
  { token: '--font-size-xl', use: '阅读文字（html/body 基准）' },
  { token: '--font-size-2xl', use: '标题；输入框 16 防缩放' },
]

const spaces = [
  { token: '--space-1', use: '2' },
  { token: '--space-2', use: '4' },
  { token: '--space-3', use: '6' },
  { token: '--space-4', use: '8' },
  { token: '--space-5', use: '10' },
  { token: '--space-6', use: '12' },
  { token: '--space-7', use: '16' },
  { token: '--space-8', use: '20' },
  { token: '--space-9', use: '24' },
  { token: '--space-10', use: '28' },
]

const radii = [
  { token: '--radius-xs' },
  { token: '--radius-sm' },
  { token: '--radius-md' },
  { token: '--radius-lg' },
  { token: '--radius-full' },
]

const shadows = [{ token: '--shadow-sm' }, { token: '--shadow-md' }, { token: '--shadow-lg' }]

const opacities = [
  { token: '--opacity-disabled', use: '禁用' },
  { token: '--opacity-muted', use: '弱化' },
  { token: '--opacity-soft', use: '半透明' },
  { token: '--opacity-hover', use: '悬停反馈' },
]

const zLayers = [
  { token: '--z-overlay', use: '遮罩 / 弹层底' },
  { token: '--z-header', use: '顶栏' },
  { token: '--z-sheet', use: '全屏面板' },
  { token: '--z-quote-bar', use: '引用条' },
  { token: '--z-context-menu', use: '右键菜单' },
  { token: '--z-modal', use: '模态对话框' },
  { token: '--z-popover', use: '菜单 / 提示气泡' },
  { token: '--z-lightbox', use: '图片灯箱' },
  { token: '--z-toast', use: '顶部结果提示（最高）' },
]
</script>

<style scoped>
.tokens {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.swatches {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(170 * var(--dp)), 1fr));
  gap: var(--space-5);
}

.swatch {
  display: grid;
  grid-template-columns: calc(28 * var(--dp)) minmax(0, 1fr);
  grid-template-rows: auto auto;
  column-gap: var(--space-4);
  align-items: center;
}

.swatch__chip {
  grid-row: 1 / span 2;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
}

.swatch__name {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-primary);
}

.swatch__use {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.type-scale {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.type-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
  gap: var(--space-5);
  align-items: baseline;
}

.type-row__sample {
  color: var(--text-primary);
}

.type-row__token {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.type-row__use {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.mono-sample {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  background: var(--code-bg, var(--bg-tertiary));
  padding: var(--space-5);
  border-radius: var(--radius-sm);
}

.space-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-6);
  align-items: flex-end;
}

.space-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.space-item__bar {
  height: calc(10 * var(--dp));
  background: var(--accent-color);
  border-radius: var(--radius-xs);
  opacity: var(--opacity-soft);
}

.space-item__token {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.space-item__use {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.radius-row,
.shadow-row,
.opacity-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-6);
  align-items: center;
}

.radius-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  align-items: center;
}

.radius-item__box {
  width: calc(44 * var(--dp));
  height: calc(44 * var(--dp));
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
}

.radius-item__token {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.shadow-item {
  padding: var(--space-6) var(--space-7);
  border-radius: var(--radius-md);
  background: var(--bg-primary);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.opacity-item {
  padding: var(--space-5) var(--space-6);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.z-row {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(190 * var(--dp)), 1fr));
  gap: var(--space-4);
}

.z-item {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.z-item code {
  font-family: var(--font-mono);
  color: var(--text-primary);
}

.live-note {
  font-size: var(--font-size-md);
  color: var(--text-secondary);
}

.live-note code {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  background: var(--code-bg, var(--bg-tertiary));
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
}
</style>
