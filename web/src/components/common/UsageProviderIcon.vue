<template>
  <span v-if="backend" class="usage-provider-icon" :style="{ '--usage-icon-size': `${size}px` }">
    <AgentIcon :backend="backend" :name="name" size="md" />
  </span>
  <span
    v-else
    class="usage-command-icon"
    :style="{ width: `${size}px`, height: `${size}px` }"
  >
    <Terminal :size="Math.max(10, Math.round(size * 0.5))" />
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { Terminal } from 'lucide-vue-next'

const props = withDefaults(defineProps<{
  provider: string
  name?: string
  size?: number
}>(), {
  name: '',
  size: 20,
})

/**
 * Usage monitors name the same vendors the harness list does, just with the
 * usage-side ids (`opencode-go`, `glm`). Resolve to the harness/backend id so
 * every surface wears the exact mark the harness pages show (same colours,
 * same theme-aware mono treatment) instead of a second icon implementation.
 */
const HARNESS_BACKEND: Record<string, string> = {
  claude: 'claude',
  codex: 'codex',
  codebuddy: 'codebuddy',
  'opencode-go': 'opencode',
  kimi: 'kimi',
  glm: 'zcode',
  minimax: 'minimax',
}

const backend = computed(() => HARNESS_BACKEND[props.provider] ?? '')
</script>

<style scoped>
.usage-provider-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: var(--usage-icon-size);
  height: var(--usage-icon-size);
}

/* AgentIcon sizes its box from a token class (its own scoped rule has the
   same weight as a single-class :deep here), so repeat the wrapper class to
   win the cascade and let the caller's pixel size apply. */
.usage-provider-icon.usage-provider-icon :deep(.agent-icon-svg),
.usage-provider-icon.usage-provider-icon :deep(.agent-icon-img),
.usage-provider-icon.usage-provider-icon :deep(.agent-icon-initial) {
  width: var(--usage-icon-size);
  height: var(--usage-icon-size);
}
.usage-provider-icon.usage-provider-icon :deep(.agent-icon-initial) {
  font-size: calc(var(--usage-icon-size) * 0.55);
}

.usage-command-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--text-secondary) 10%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--text-secondary) 10%, transparent);
  color: var(--text-secondary);
}
</style>
