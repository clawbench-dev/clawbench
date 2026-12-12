<template>
  <span class="warning-login-actions">
    <button
      v-if="canRunInTerminal"
      class="warning-run-btn"
      type="button"
      :title="command"
      @click.stop="runInTerminal"
    >
      {{ t('chat.contentBlocks.runLoginCmd') }}
    </button>
    <button class="warning-login-btn" type="button" :title="command" @click.stop="copy">
      {{ copied ? t('chat.contentBlocks.loginCmdCopied') : t('chat.contentBlocks.copyLoginCmd') }}
    </button>
  </span>
</template>

<script setup lang="ts">
/**
 * The actionable controls for an `auth_required` failure.
 *
 * Why not the shared "reset session" button: that action recycles the agent
 * connection and rebuilds the session, which is the right fix for a STUCK
 * session but can never succeed here — the agent is refusing because nobody is
 * signed in, and no number of retries signs the user in. Offering it made the
 * frontend contradict the backend (which deliberately excludes auth_required
 * from the retryable reasons).
 *
 * The real fix is running the backend's login command once in a terminal, so
 * the banner offers it two ways: "run in terminal" (opens the left-dock
 * terminal and submits it) and "copy" (for hosts where the terminal is not
 * offered — a disabled runtime, an unsupported OS, or a read-only share page).
 */
import { computed, inject, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { copyText } from '@/utils/clipboard'

const props = defineProps<{ command: string; readOnly?: boolean }>()
const { t } = useI18n()
const copied = ref(false)

/**
 * Injected by App.vue. Absent under the share-page root (a separate entry that
 * has no terminal panel); `readOnly` covers the in-app read-only hosts.
 */
const terminalCommand = inject<{
  available: { value: boolean }
  run: (command: string) => void
} | undefined>('terminalCommand', undefined)

const canRunInTerminal = computed(
  () => !props.readOnly && !!terminalCommand?.available.value,
)

function runInTerminal() {
  terminalCommand?.run(props.command)
}

function copy() {
  copyText(props.command, () => {
    copied.value = true
    setTimeout(() => { copied.value = false }, 1500)
  })
}
</script>

<style scoped>
/* Mirrors .warning-reset-btn (same slot, same weight) so the banner keeps one
   visual language: the actions sit at the right edge of the card. */
.warning-login-actions {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  margin-left: auto;
}

.warning-run-btn,
.warning-login-btn {
  padding: var(--space-1) var(--space-5);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  border-radius: var(--radius-xs);
  cursor: pointer;
  transition: background var(--duration-slow), border-color var(--duration-slow);
}

.warning-run-btn {
  color: #fff;
  background: #f59e0b;
  border: 1px solid #f59e0b;
}

.warning-login-btn {
  color: #b45309;
  background: transparent;
  border: 1px solid color-mix(in srgb, #f59e0b 55%, transparent);
}

@media (hover: hover) {
  .warning-run-btn:hover {
    background: #d97706;
    border-color: #d97706;
  }

  .warning-login-btn:hover {
    border-color: #d97706;
  }
}
</style>
