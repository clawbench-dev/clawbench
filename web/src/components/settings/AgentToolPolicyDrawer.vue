<template>
  <!-- The built-in agent's tool grant, one level down.

       It used to be a card of its own on the settings page — nine controls,
       two warning paragraphs and three number fields, which is what made that
       page several screens long. The panel itself is unchanged: it is the same
       AgentToolPolicySection the card rendered inline. -->
  <AgentCapabilityDrawer
    :open="open"
    :icon="ShieldCheck"
    :title="t('settings.items.toolPolicySection')"
    :subtitle="t('settings.items.agentToolPolicyRowDesc')"
    :count-text="countText"
    @close="emit('close')"
  >
    <AgentToolPolicySection :agent="agent" />
  </AgentCapabilityDrawer>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ShieldCheck } from 'lucide-vue-next'
import AgentCapabilityDrawer from './AgentCapabilityDrawer.vue'
import AgentToolPolicySection from './AgentToolPolicySection.vue'
import { grantedToolCaps } from '@/utils/agentCapabilities'
import type { ToolPolicy } from '@/composables/useAgents'

const props = defineProps<{
  open: boolean
  agent: { id: string; toolPolicy?: ToolPolicy; skipProjectContext?: boolean } | null
}>()

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()

/** The footer count reads the same closure the tick boxes do. */
const countText = computed(() =>
  t('settings.items.agentToolPolicyCount', {
    count: grantedToolCaps(props.agent?.toolPolicy).length,
  }),
)
</script>
