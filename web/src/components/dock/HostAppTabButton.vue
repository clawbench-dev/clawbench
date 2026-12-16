<template>
  <!-- 与 DockTabButton 的外观一致（同一套 dock-btn 样式），但图标和标题来自
       应用清单而不是编译期插件声明。 -->
  <div v-if="variant !== 'popup'" class="dock-btn-wrap">
    <button
      class="dock-btn"
      :data-tab="tab"
      :class="{ active }"
      v-tip:right="variant === 'wide' ? title : ''"
      :aria-label="title"
      :title="variant === 'wide' ? undefined : title"
      @click.stop="emit('click', $event as MouseEvent)"
    >
      <img v-if="icon" class="dock-app-icon" :src="icon" alt="" aria-hidden="true" />
      <Boxes v-else />
    </button>
    <!-- 起不来的应用要有个一眼可见的标记：入口点进去只会看到一个错误页，
         先说"它坏了"比让用户自己去试要省事。 -->
    <span v-if="bad" class="dock-badge dock-badge--live app-badge-bad" :title="bad" />
  </div>

  <button
    v-else
    class="dock-overflow-item"
    :data-tab="tab"
    :class="{ active }"
    @click.stop="emit('click', $event as MouseEvent)"
  >
    <img v-if="icon" class="dock-app-icon" :src="icon" alt="" aria-hidden="true" />
    <Boxes v-else :size="16" />
    <span>{{ title }}</span>
    <span v-if="bad" class="app-badge-bad-text" :title="bad">!</span>
  </button>
</template>

<script setup lang="ts">
import { Boxes } from 'lucide-vue-next'

/**
 * 运行期应用在左栏的入口按钮。
 *
 * 单独一个组件而不是复用 `DockTabButton`：那个组件的图标、标题、徽标全都从
 * 编译期插件声明里查（`dockTabIcon` 等），而应用是运行期数据，查不到。硬塞
 * 进去就得让插件运行时认识"应用"这个第二来源，等于把两条来源混成一条。
 *
 * 外观刻意沿用同一套 `dock-btn` 类，所以两者在栏里看起来是同一类东西。
 */
withDefaults(
  defineProps<{
    tab: string
    title: string
    variant: 'wide' | 'inline' | 'popup'
    active?: boolean
    /** 非空表示这个应用现在打不开，内容是原因（清单坏了 / 进程起不来）。 */
    bad?: string
    /** 应用自定义图标（data URL）。空则用默认图标。 */
    icon?: string
  }>(),
  { active: false, bad: '', icon: '' },
)

const emit = defineEmits<{ (e: 'click', ev: MouseEvent): void }>()
</script>

<style scoped>
/* 自定义图标要和默认的 lucide 图标占同样大。尺寸由 dock.css 统一给
   （16dp，宽栏 20dp）——那里和 `.dock-btn svg` 的规则放在一起，避免两套尺寸
   各改各的。这里只负责缩放方式和形状。 */
.dock-app-icon {
  object-fit: contain;
  display: block;
  border-radius: 3px;
}
</style>
