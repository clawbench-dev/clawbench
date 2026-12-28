// 样例库的通用外壳：一个带标题、说明和代码片段的展示卡片。
//
// 所有样例都放在 DemoCard 里，标题写组件名，说明写「什么时候用它 / 容易踩的坑」，
// 代码片段写最小用法——这是开发者查样例时最需要的三样东西。
<template>
  <section class="demo-card" :id="anchor">
    <header class="demo-card__head">
      <h3 class="demo-card__title">
        {{ title }}
        <code v-if="file" class="demo-card__file">{{ file }}</code>
      </h3>
      <p v-if="desc" class="demo-card__desc">{{ desc }}</p>
    </header>
    <div class="demo-card__body">
      <slot />
    </div>
    <details v-if="$slots.code" class="demo-card__code">
      <summary>用法</summary>
      <pre><code>{{ code }}</code></pre>
    </details>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  title: string
  desc?: string
  file?: string
  code?: string
}>()

const anchor = computed(() => 'demo-' + props.title.replace(/[^\w\u4e00-\u9fff]+/g, '-'))
</script>

<style scoped>
.demo-card {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  min-width: 0;
}

.demo-card__head {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.demo-card__title {
  margin: 0;
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--space-4);
}

.demo-card__file {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-normal);
  color: var(--text-muted);
}

.demo-card__desc {
  margin: 0;
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}

.demo-card__body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  min-width: 0;
}

.demo-card__code {
  border-top: 1px solid var(--border-color);
  padding-top: var(--space-5);
}

.demo-card__code summary {
  cursor: pointer;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  user-select: none;
}

.demo-card__code pre {
  margin: var(--space-5) 0 0;
  padding: var(--space-6);
  background: var(--code-bg, var(--bg-tertiary));
  border-radius: var(--radius-sm);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-primary);
  overflow-x: auto;
  white-space: pre;
}
</style>
