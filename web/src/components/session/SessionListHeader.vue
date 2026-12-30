<template>
  <div class="session-list-header-content">
    <div class="session-header-leading">
      <List :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ t('session.title') }}</span>
    </div>
    <!-- Center slot. Hosts may drop a control here (the sidebar puts the
       project/global scope switch on this spot). It sits between two
       equal-flex groups (leading / actions), so it lands on the header's
       center line whenever both sides fit. Exact centering and non-overlap are
       mutually exclusive on a narrow sidebar: with 4–5 buttons the action row
       alone needs more than half the header, so a truly centered control would
       sit on top of the buttons. Hence the trailing group's
       `min-width: min-content`: when it cannot shrink any further the center
       slides left (still beside the actions) instead of overlapping them.
       Measured at 220/280/360/480px. -->
    <slot name="center" />
    <ActionBar class="session-header-actions" mode="menu" align="end" size="bar" v-tip>
      <slot name="actions" />
      <!-- Create is the row's primary action, so it leads the row: the buttons
           stay in DOM order and ActionBar folds from the tail, which means the
           first button is the one that survives when the header gets narrow. -->
      <button class="header-action-btn is-primary" data-action="create" @click.stop="$emit('create')" :title="t('session.newSession')">
        <Plus :size="16" />
      </button>
      <button class="header-action-btn" data-action="search" @click.stop="$emit('open-search')" :title="t('sessionSearch.title')">
        <Search :size="16" />
      </button>
      <template v-if="pinned">
        <RefreshButton :size="16" class="header-action-btn" data-action="refresh" :loading="refreshing" :disabled="refreshing" :title="t('session.refresh')" @click.stop="triggerRefresh">
        </RefreshButton>
      </template>
      <!-- Trailing slot: hosts put the sidebar pin/close toggle here so it is the
           right-most control in the header, after create/search/refresh. The
           leading #actions slot is rendered before the built-in buttons. -->
      <slot name="actions-end" />
    </ActionBar>
  </div>
</template>

<script setup>
import { useI18n } from 'vue-i18n'
import { List, Search, Plus } from 'lucide-vue-next'
import RefreshButton from '@/components/common/RefreshButton.vue'
import ActionBar from '@/components/common/ActionBar.vue'

const props = defineProps({
  // When pinned (fixed sidebar), additionally show a manual refresh button.
  pinned: { type: Boolean, default: false },
  // Drives the refresh-button spin for the real load duration; the parent
  // (SessionSidebar) tracks this while its loadSessions() is in flight.
  refreshing: { type: Boolean, default: false },
})

const emit = defineEmits(['open-search', 'create', 'refresh'])

function triggerRefresh() {
  if (props.refreshing) return
  emit('refresh')
}

const { t } = useI18n()
</script>

<style scoped>
/* Header content — a flex row: an equal-flex leading group (icon + title), the
   auto-width center slot, and an equal-flex actions group. Equal `flex: 1 1 0`
   on the two side groups gives them the same share of the free space, which is
   what puts the center slot on the header's center line. Used directly inside
   BottomSheet's own .bs-header (drawer) or a wrapper header provided by the
   sidebar, so it must be a self-contained flex container. */
.session-list-header-content {
  display: flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  flex: 1;
  min-width: 0;
  width: 100%;
  white-space: nowrap;
  flex-wrap: nowrap;
  overflow: hidden;
}
.session-header-leading {
  flex: 1 1 0;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  /* At the narrowest sidebar with every optional button present the header
     simply cannot fit title + center + actions, and this group is what gives
     (the actions floor at min-content). Clipping here keeps the losing content
     from painting underneath the center; without it the icon box spills over the
     center and reads as an overlap. */
  overflow: hidden;
}
.session-header-leading .bs-header-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* The center slot keeps its natural width; it is the side groups that absorb
   the slack, and centering depends on them being equal. */
.session-list-header-content > :not(.session-header-leading):not(.session-header-actions) {
  flex: 0 0 auto;
}
/* `min-width: min-content` floors the shrink at the buttons' own width: without
   it the group would keep shrinking and the center would overlap the buttons on
   a narrow sidebar. With it the center slides left instead.
   `max-width: 100%` caps the floor's effect when the labels are on: min-content
   then grows past the header, the bar spilled out and was clipped, and its own
   width kept reporting "the labels fit" — so they never came back off when the
   sidebar was dragged narrower. Capped, the bar reports the room it really has
   and ActionBar drops the labels again (it also clamps to the parent itself, as
   a second line of defence). */
.session-header-actions {
  flex: 1 1 0;
  min-width: min-content;
  max-width: 100%;
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
}

</style>

<style>
/* Shared session-list header action buttons — unscoped so the same styling
   applies to buttons injected into the #actions slot by parents (e.g. the
   sidebar's unpin/close buttons and the drawer's pin button), which are
   rendered by the parent component, not by this one. */
/* Size, radius, colour, hover AND the gap between buttons come from the shared
   ActionBar row rules (size="bar"). The row is a utility row (search / create /
   refresh / pin / close) and stays neutral, with one deliberate exception:
     - `is-primary` marks the single create entry (the "+"), the one action the
       row wants to stand out — the same marking the task and proxy headers use.
   Painting any other button of the row in the accent is what this rule forbids:
   the accent used to make one or two utilities read as a different kind of
   control. The sidebar's pin/close button used to carry an accent tint as a
   "toggled on" state; it is a plain utility action like refresh, so it stays
   neutral now.

   This block used to add `margin-left: var(--space-3)` as well, which stacked on
   top of the bar's own 8px gap: the row measured 14px between buttons, and it
   got worse when the labels appeared (each button also gained 8px of side
   padding, so the visual gap read as even wider). The bar owns the spacing —
   nothing here should repeat it. */
.header-action-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
}

</style>
