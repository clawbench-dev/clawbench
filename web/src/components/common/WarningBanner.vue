<template>
  <div class="warning-banner" role="alert">
    <TriangleAlert :size="16" class="warning-banner__icon" aria-hidden="true" />
    <div class="warning-banner__body">
      <p class="warning-banner__title">{{ title }}</p>
      <p v-if="text" class="warning-banner__text">{{ text }}</p>
      <slot />
    </div>
  </div>
</template>

<script setup lang="ts">
import { TriangleAlert } from 'lucide-vue-next'

/**
 * 「这东西现在用不了，原因在下面」——一条警告横幅。
 *
 * 与 `EmptyState` 同一条理由：同一个事实被画成十来种样子之后，用户每到一个新
 * 面板都要重新认一遍。这条横幅原本只存在于会议页的 HTTPS 提示（`HttpsNotice`
 * 的橙色配方），托管应用的「起不来」和「清单坏了」当时各写了一套红色正文，
 * 结果同一个"应用没起来"在左栏是红字、在应用中心是另一种红字。
 *
 * 形状固定为「图标 → 标题 → 正文」：标题回答"是哪一类问题"（启动失败 / 装得
 * 不对），正文给原文（端口被占、清单哪个字段错了）。**只有正文可省略**——没有
 * 标题的横幅读起来就是"一坨红字"，那正是它要取代的东西。
 *
 * 橙色而不是红色：红色在这个项目里是终态色（已删除、已失败），横幅说的大多是
 * "没成，但能再试一次"。配色跟 `HttpsNotice` 一致，两处放一起看不出是两个人写的。
 *
 * `role="alert"` 挂在横幅本身：它常在异步失败之后才出现，读屏用户需要被主动
 * 通知；图标 `aria-hidden`，信息全在文字里。
 */
defineProps<{
  /** 一句话说清是哪类问题，例如「启动失败」。 */
  title: string
  /** 原因原文：服务端的报错、清单校验结果。可省略。 */
  text?: string
}>()
</script>

<style scoped>
.warning-banner {
  display: flex;
  gap: var(--space-4);
  max-width: calc(420 * var(--dp));
  padding: var(--space-4) var(--space-5);
  border: 1px solid color-mix(in srgb, var(--color-orange, #d18616) 45%, transparent);
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--color-orange, #d18616) 10%, transparent);
  /* 调用方大多在居中的空状态里（`EmptyState` 整块 text-align: center），
     正文必须回到左对齐，否则一段技术原因会居中排成金字塔。 */
  text-align: left;
}

.warning-banner__icon {
  flex: none;
  /* 图标和标题首行对齐：标题行高 1.45 × 12dp，图标 16dp，差 1dp 视觉上就是斜的。 */
  margin-top: 1px;
  color: var(--color-orange, #d18616);
}

.warning-banner__body {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

.warning-banner__title {
  margin: 0;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  line-height: 1.45;
}

/* 原因里常有完整 URL 和进程日志：任意位置可断，不然长串会把横幅顶出去。 */
.warning-banner__text {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: 1.6;
  overflow-wrap: anywhere;
}
</style>
