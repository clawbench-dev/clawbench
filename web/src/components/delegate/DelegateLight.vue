<template>
  <span :class="frame ? 'delegate-standby-frame' : 'delegate-light'"
    role="img" :aria-label="t('delegate.standby')" :title="t('delegate.standby')" />
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
defineProps<{ frame?: boolean }>()
const { t } = useI18n()
</script>

<style scoped>
/* Animate a separate layer so selection, text and the menu stay steady. */
.delegate-standby-frame {
  --standby-color: color-mix(in srgb, var(--color-green) 78%, var(--accent-color));
  position: absolute;
  inset: 0;
  pointer-events: none;
  border-radius: inherit;
  background: color-mix(in srgb, var(--standby-color) 12%, transparent);
  box-shadow:
    inset 0 0 0 1px color-mix(in srgb, var(--standby-color) 70%, transparent),
    inset 0 0 calc(18 * var(--dp)) color-mix(in srgb, var(--standby-color) 26%, transparent);
  animation: delegate-frame-breathe 3.2s ease-in-out infinite;
}
@keyframes delegate-frame-breathe {
  0%, 100% { opacity: .22; }
  45%, 52% { opacity: 1; }
}
.delegate-light {
  display: inline-block;
  flex: none;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  margin: 0 var(--space-2);
  border-radius: 50%;
  background: var(--color-green);
  animation: delegate-breathe 3.2s ease-in-out infinite;
}
@keyframes delegate-breathe {
  0%, 100% { opacity: .48; transform: scale(.85); }
  50% {
    opacity: 1;
    transform: scale(1.08);
    box-shadow: 0 0 0 calc(4 * var(--dp)) color-mix(in srgb, var(--color-green) 18%, transparent);
  }
}
@media (prefers-reduced-motion: reduce) {
  .delegate-light { animation: none; }
  .delegate-standby-frame { animation: none; opacity: .65; }
}
</style>
