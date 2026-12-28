<template>
  <!-- Same header/label idiom as the group chat header's GroupAvatarStack, but
       read-only: a flow has no member sheet to open, so this strip is purely a
       preview of the agents the flow's graph uses. -->
  <span v-if="members.length" class="wf-avatar-stack" :title="tooltip">
    <span class="wf-stack-badge" aria-hidden="true">
      <Network :size="12" />
    </span>
    <AvatarStack :members="members" :size="size" :max="max" />
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { Network } from 'lucide-vue-next'
import AvatarStack, { type StackMember } from '@/components/common/AvatarStack.vue'
import { useAgents } from '@/composables/useAgents'

const props = withDefaults(defineProps<{
  /** 流程的图里用到的智能体 id（去重顺序由服务端 / 画布现算保证）。 */
  agentIds: string[]
  /** AgentIcon size token; also drives the disc diameter. */
  size?: 'sm' | 'md' | 'lg' | 'xl'
  max?: number
}>(), {
  size: 'md',
  max: 4,
})

const { getAgent, getAgentBackend, getAgentName } = useAgents()

const members = computed((): StackMember[] =>
  props.agentIds.map((id) => ({
    id,
    agentId: id,
    name: getAgent(id) ? getAgentName(id) : id,
    backend: getAgentBackend(id),
  })),
)

const tooltip = computed(() => members.value.map((m) => m.name).join(', '))
</script>

<style scoped>
.wf-avatar-stack {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
}
/* Faint pill holding the workflow glyph — the same treatment as the group
   header's mode badge, so both session types read as one family. */
.wf-stack-badge {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-1) var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--bg-tertiary);
  color: var(--text-muted, #999);
  line-height: 0;
}
</style>
