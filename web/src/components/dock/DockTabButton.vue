<template>
  <!-- Wide dock and the narrow bottom dock share one shape: a round icon button
       with a live dot and/or a count badge hanging off its corner. -->
  <div v-if="variant !== 'popup'" class="dock-btn-wrap">
    <button
      class="dock-btn"
      :data-tab="tab"
      :class="buttonClass"
      v-tip:right="variant === 'wide' ? title : ''"
      :aria-label="bad ? `${title} — ${bad}` : title"
      :title="variant === 'wide' ? undefined : (bad ? `${title} — ${bad}` : title)"
      @click.stop="emit('click', $event as MouseEvent)"
    >
      <img v-if="image" class="dock-app-icon" :src="image" alt="" aria-hidden="true" />
      <component :is="icon" v-else />
    </button>
    <span v-if="showLiveDot" class="dock-badge dock-badge--live" />
    <span
      v-if="showCount"
      class="dock-badge dock-badge-count count-badge"
      :class="{ 'dock-badge-pop': popping }"
      @animationend="onBadgeAnimEnd"
    >{{ formattedCount }}</span>
    <!-- 打不开的条目（应用清单坏了 / 进程起不来）要有个一眼可见的标记：入口点进去
         只会看到一个错误页，先说"它坏了"比让用户自己去试要省事。 -->
    <span v-if="bad" class="dock-badge app-badge-bad" :title="bad" />
  </div>

  <!-- The narrow dock's overflow popup renders a labelled row instead; its
       count sits INSIDE the row and is shown even while the tab is active. -->
  <button
    v-else
    class="dock-overflow-item"
    :data-tab="tab"
    :class="{ active }"
    @click.stop="emit('click', $event as MouseEvent)"
  >
    <img v-if="image" class="dock-app-icon" :src="image" alt="" aria-hidden="true" />
    <component :is="icon" v-else :size="16" />
    <span>{{ title }}</span>
    <span
      v-if="count > 0"
      class="dock-overflow-count count-badge count-badge--md"
      :class="{ 'dock-badge-pop': popping }"
      @animationend="onBadgeAnimEnd"
    >{{ formattedCount }}</span>
    <span v-if="bad" class="app-badge-bad-text" :title="bad">!</span>
  </button>
</template>

<script setup lang="ts">
import { computed, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { Clock, FolderOpen } from 'lucide-vue-next'
import {
  dockTabTitleKey,
  resolveDockBadge,
  resolveDockPlugin,
} from '@/composables/dockPluginRuntime'
import { resolveDockEntry } from '@/composables/dockEntries'
import { formatBadgeCount } from '@/utils/format'
import { useBadgePop } from '@/composables/useBadgePop'

/**
 * ONE dock tab button for every surface: the wide vertical dock, the narrow
 * bottom dock's inline row and the overflow popup.
 *
 * It draws BOTH sources of left-column entries — compile-time plugins and
 * runtime-installed apps — through `resolveDockEntry`, which is the single
 * answer to "what does this entry look like" (title, icon or app image, bad
 * reason). Icon, title, badge, live dot, count-change animation and the state
 * classes all come from that one shape, so an app gets the same button as a
 * plugin instead of a lookalike component that silently lacks badges.
 *
 * What the button LOOKS like stays in `assets/dock.css` (global: scoped rules
 * cannot reach a child component's inner elements); this component decides only
 * WHICH class is present.
 */
const props = withDefaults(
  defineProps<{
    tab: string
    variant: 'wide' | 'inline' | 'popup'
    /** Whether the tab is the active one on this surface (drives the class). */
    active?: boolean
    /**
     * Whether the user is looking at this tab on this surface, even if the pane
     * is collapsed — a badge on the tab you are reading carries no information,
     * so the unread/running/dot states hide. Defaults to `active`. The wide
     * dock passes it separately: a collapsed pane still means "not looking at
     * the left column", so the badge stays hidden.
     */
    suppressBadge?: boolean
  }>(),
  { active: false, suppressBadge: undefined },
)

const emit = defineEmits<{ click: [event: MouseEvent] }>()

const { t } = useI18n()

const plugin = computed(() => resolveDockPlugin(props.tab))
const entry = computed(() => resolveDockEntry(props.tab))
const appearance = computed(() => plugin.value?.appearance)

// entry.icon already carries resolveDockIcon / the manifest icon (and Boxes for
// an app without a custom icon); the fallback only answers an unknown id.
const icon = computed<Component>(() => entry.value?.icon ?? fallbackIcon())

/** 应用自己的图片图标（data URL）。没配就是空，退回 lucide 图标。 */
const image = computed(() => entry.value?.image ?? '')

/** 打不开的原因（应用坏了 / 起不来）；有它时按钮上加红色标记与提示。 */
const bad = computed(() => entry.value?.bad ?? '')

/** The wide dock's fallback matches its own head icon; the bottom dock's is Clock. */
function fallbackIcon(): Component {
  return props.variant === 'wide' ? FolderOpen : Clock
}

const title = computed(() => {
  const e = entry.value
  if (e?.title) return e.title
  const key = e?.titleKey ?? dockTabTitleKey(props.tab)
  return key ? t(key) : ''
})

// Reactive reads: the badge source touches the store, so this computed is what
// makes the badge (and its animation) track the plugin's data.
const badge = computed(() => resolveDockBadge(props.tab))
const count = computed(() => badge.value?.count ?? 0)
const formattedCount = computed(() => formatBadgeCount(count.value))

/** The user is reading this tab on this surface: badges and dots say nothing. */
const suppressed = computed(() => props.suppressBadge ?? props.active)

const showLiveDot = computed(
  () => props.variant !== 'popup' && !!appearance.value?.liveDot?.() && !suppressed.value,
)
const showCount = computed(() =>
  props.variant === 'popup' ? count.value > 0 : count.value > 0 && !suppressed.value,
)

const buttonClass = computed(() => ({
  active: props.active,
  'has-unread': !!appearance.value?.unread?.() && !suppressed.value,
  'just-completed': !!appearance.value?.justCompleted?.() && !suppressed.value,
  'has-running': !!appearance.value?.running?.() && !suppressed.value,
}))

const { popping, onBadgeAnimEnd } = useBadgePop(() => count.value)
</script>
