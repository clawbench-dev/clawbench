<template>
  <EmptyState :title="agent.name">
    <!-- The glyph is the entry point to this agent's config page (same target
         as the speaker avatar on a bubble and the header icon). Only when the
         agent carries a real id: without one the page has nothing to open, and
         a button that does nothing is worse than a plain icon. -->
    <template #icon>
      <button
        v-if="agent.id"
        type="button"
        class="agent-welcome-icon agent-welcome-icon-btn"
        :title="t('session.configAgent')"
        :aria-label="t('session.configAgent')"
        @click="$emit('open-agent-config', agent.id)"
      >
        <AgentIcon :backend="agent.backend" :name="agent.name" :avatar="agent.avatar" size="xxl" />
      </button>
      <span v-else class="agent-welcome-icon">
        <AgentIcon :backend="agent.backend" :name="agent.name" :avatar="agent.avatar" size="xxl" />
      </span>
    </template>
    <template #desc>
      <span class="agent-welcome-specialty">{{ agent.specialty }}</span>
      <div class="agent-welcome-tags">
        <!-- The bare backend id ("opencode", "claude") reads as an
             unexplained word, so the tag says what the value is. -->
        <span class="agent-welcome-tag agent-welcome-backend">
          <span class="agent-welcome-tag-label">{{ t('chat.messageList.backendTag') }}</span>{{ agent.backend }}
        </span>
        <span v-if="agent.model" class="agent-welcome-tag agent-welcome-model"><ProviderIcon :model-name="agent.model" :size="11" />{{ agent.model }}</span>
      </div>
      <div class="agent-welcome-hint">{{ t('chat.messageList.startConversation') }}</div>
    </template>
  </EmptyState>
</template>

<script setup>
/**
 * The platform's default empty state for a single-agent chat.
 *
 * Split out of ChatMessageList because it is also the fallback slot of
 * AppWelcomeHost: an app may replace this card with its own page, and when the
 * module is missing or broken the same card must come back. Keeping one
 * component means the two paths cannot drift visually.
 */
import { useI18n } from 'vue-i18n'
import AgentIcon from '@/components/common/AgentIcon.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import ProviderIcon from '@/components/common/ProviderIcon.vue'

defineProps({
  agent: { type: Object, required: true },
})

defineEmits(['open-agent-config'])

const { t } = useI18n()
</script>

<style scoped>
/* Same size as every other empty-state glyph (see --empty-icon-size): the
   group welcome, the "no agents" welcome and this one are the same block, so a
   smaller tile here would read as a different kind of thing. */
.agent-welcome-icon {
  flex-shrink: 0;
  width: var(--empty-icon-size);
  height: var(--empty-icon-size);
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-tertiary);
  border-radius: var(--radius-md);
}

/* Same tile, made a button (opens the agent's config page). The tile keeps its
   geometry — only the affordances are added, so the empty state looks identical
   whether or not the agent id can be resolved. */
.agent-welcome-icon-btn {
  padding: 0;
  border: none;
  cursor: pointer;
  transition: background var(--duration-base);
}
@media (hover: hover) {
  .agent-welcome-icon-btn:hover {
    background: var(--bg-hover, rgba(0, 0, 0, 0.06));
  }
}
.agent-welcome-icon-btn:active {
  opacity: 0.7;
}

.agent-welcome-specialty {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  line-height: var(--line-height-snug);
  text-align: center;
  overflow: hidden;
  text-overflow: ellipsis;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.agent-welcome-tags {
  display: flex;
  justify-content: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-3);
}

.agent-welcome-tag {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-medium);
  flex-shrink: 0;
}

/* "后端" in front of the id: the value alone does not say what it is. Muted so
   the id stays the thing you read. */
.agent-welcome-tag-label {
  opacity: var(--opacity-soft);
  font-weight: var(--font-weight-normal);
}

.agent-welcome-backend {
  background: rgba(0, 102, 204, 0.1);
  color: var(--accent-color);
}

.agent-welcome-model {
  background: rgba(100, 100, 100, 0.08);
  color: var(--text-muted);
  max-width: calc(120 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The closing line ("send a message to start") is a different kind of statement
   from the facts above it, so it gets its own air instead of stacking into the
   same block — that density is what made the bottom half read as cramped. */
.agent-welcome-hint {
  margin-top: var(--space-6);
  font-size: var(--font-size-sm);
  color: color-mix(in srgb, var(--text-muted) 70%, transparent);
}
</style>
