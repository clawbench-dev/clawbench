<template>
  <!--
    左栏的页签栏（宽屏才有）：当前页签的图标 + 名称居中 + 右端两个窗口控制。

    为什么它要独立成一行，而不是像以前那样把窗口控制浮在页签自己的页头上：
    页头是页面内容（工具按钮、面包屑、下钻页各有各的高度和宽度），窗口控制是
    窗口的东西。两样叠在一条线上，页头就必须一直往右让出一块、每个页头都得记着
    这件事，换个页头高度都会错位。现在页签栏永远只有这一条、永远同一高度，页头
    完整拥有自己那一行，两边互不相干。

    它是窗口 chrome，不是页面的工具栏，所以刻意比页头（36dp）矮一截：图标与名字
    也比页头里的小一号，让人一眼分清「上面这条是窗口的，下面才是页面的」。
  -->
  <div v-if="isWideScreen" class="panel-title-bar" data-role="panel-title-bar">
    <span class="panel-title-bar__icon" aria-hidden="true">
      <img v-if="image" class="panel-title-bar__image" :src="image" alt="" />
      <component :is="icon" v-else-if="icon" :size="12" />
    </span>
    <span class="panel-title-bar__title" :title="title">{{ title }}</span>
    <PanelWindowControls />
  </div>
</template>

<script setup lang="ts">
import type { Component } from 'vue'
import PanelWindowControls from './PanelWindowControls.vue'
import { getWideScreenState } from '@/composables/useWideScreenLayout'

/**
 * What this bar draws: the active tab's own glyph and name.
 *
 * Both come from the caller (App.vue) because only App.vue knows what the
 * active left tab is and where its icon lives — a plugin tab takes its icon and
 * label from the plugin registry, a hosted app takes the app's image icon and
 * name from its manifest. Nothing is resolved here, so the bar cannot show a
 * different name than the dock entry the user just clicked.
 */
defineProps<{
  /** Tab label, centred. Truncates with an ellipsis when it does not fit. */
  title: string
  /** Glyph for a plugin tab (lucide component). */
  icon?: Component
  /** Image icon for a hosted app (data URL / path). Wins over `icon`. */
  image?: string
}>()

const { isWideScreen } = getWideScreenState()
</script>

<style scoped>
/* ONE grid row: icon | centred name | controls. The two `1fr` side tracks are
   equal, which is what keeps the name optically centred whatever the icon and
   button widths are. `minmax(0, …)` lets the middle track shrink so a long name
   ellipsizes instead of pushing the controls out of the bar. */
.panel-title-bar {
  flex: none;
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, auto) minmax(0, 1fr);
  align-items: center;
  height: var(--panel-title-bar-height);
  padding: 0 calc(4 * var(--dp)) 0 var(--panel-header-pad-x);
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
  overflow: hidden;
  user-select: none;
}

.panel-title-bar__icon {
  justify-self: start;
  display: flex;
  align-items: center;
  justify-content: center;
  /* Same circular accent tile as the header's glyph (`panel-header-icon` in
     css/components.css): the wide-screen title bar and the narrow-screen
     header must read as the same tab mark. 26dp tile with a 16dp glyph. */
  box-sizing: border-box;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  border-radius: 50%;
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.panel-title-bar__icon svg {
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
}

/* Hosted apps supply a picture: 16dp picture inside the same tile. */
.panel-title-bar__image {
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  object-fit: contain;
  border-radius: 50%;
}

.panel-title-bar__title {
  justify-self: center;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}

/* Wallpaper themes make the panels translucent through `--panel-alpha` (see
   the wallpaper block in css/base.css). The title bar is chrome sitting beside
   the panel, so it takes the same translucency instead of painting a solid
   strip over the wallpaper. */
:global(html.wallpaper-active) .panel-title-bar {
  background: color-mix(in srgb, var(--bg-secondary) var(--panel-alpha), transparent);
}
</style>
