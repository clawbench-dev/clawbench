<template>
  <!-- Simulated conversation shown while a session switch is in flight: the
       previous messages were cleared and the new history has not arrived yet.
       It stands in the message area so the layout does not collapse to a lone
       spinner — the alternating rows preview the shape of what is coming.

       Purely decorative: `aria-hidden` keeps it out of the accessibility tree,
       and the live region on the panel announces the load. -->
  <div class="chat-skeleton" aria-hidden="true">
    <div
      v-for="(row, i) in rows"
      :key="i"
      class="chat-skeleton-row"
      :class="row.role"
    >
      <div v-if="row.role === 'assistant'" class="skeleton-block skeleton-circle chat-skeleton-avatar"></div>
      <div class="chat-skeleton-body">
        <!-- Assistant turns lead with a short "name" line; user turns are just
             a bubble, matching the real layout. -->
        <div v-if="row.role === 'assistant'" class="skeleton-block chat-skeleton-name"></div>
        <div
          v-for="(w, j) in row.lines"
          :key="j"
          class="skeleton-block chat-skeleton-line"
          :style="{ width: w }"
        ></div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * Static skeleton for the message area during a session switch. The rows are
 * fixed (not randomized) so the placeholder is stable across re-renders — a
 * shimmer already conveys "loading"; a shifting layout would read as content
 * arriving and then changing.
 *
 * Widths are percentages so the placeholder adapts to any panel width.
 */
const rows = [
  { role: 'assistant', lines: ['88%', '72%', '54%'] },
  { role: 'user', lines: ['62%'] },
  { role: 'assistant', lines: ['80%', '64%', '76%', '40%'] },
] as const
</script>

<style scoped>
.chat-skeleton {
  display: flex;
  flex-direction: column;
  gap: var(--space-8);
  /* 左右留白对齐真实消息：消息气泡里的正文离边 --space-6（msg-card 的横向
     padding），骨架屏之前没有留白，灰条直接贴在面板边上。 */
  padding: var(--space-2) var(--space-6);
}

.chat-skeleton-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  min-width: 0;
}

/* Assistant rows hug the left edge, user rows the right — mirroring the real
   .chat-message.user / .chat-message.assistant alignment. */
.chat-skeleton-row.user {
  justify-content: flex-end;
}

.chat-skeleton-avatar {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  margin-top: var(--space-1);
}

.chat-skeleton-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
  flex: 1;
}

.chat-skeleton-row.user .chat-skeleton-body {
  flex: 0 1 auto;
  align-items: flex-end;
  /* Cap the user bubble so it reads as a short message, not a full-width bar. */
  max-width: 60%;
}

.chat-skeleton-name {
  width: calc(96 * var(--dp));
  height: calc(12 * var(--dp));
}

.chat-skeleton-line {
  height: calc(14 * var(--dp));
}

.chat-skeleton-row.user .chat-skeleton-line {
  --skeleton-radius: var(--radius-lg);
  height: calc(20 * var(--dp));
}
</style>
