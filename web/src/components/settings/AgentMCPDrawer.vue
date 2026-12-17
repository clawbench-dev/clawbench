<template>
  <!-- Per-agent MCP checklist: which servers this agent gets. One list, ticked
       or not — no all/none/selected modes any more.

       Transport support is per backend and was measured, not assumed:
         - dsh / pi accept the field and ignore it entirely
         - codex and commandcode do not support SSE; sending one fails session/new
       Entries that cannot work are grayed out AND disabled rather than left
       tickable: a tick that silently does nothing is worse than a disabled one. -->
  <AgentCapabilityDrawer
    :open="open"
    :icon="Plug"
    :title="t('settings.items.mcpAgentSection')"
    :subtitle="subtitle"
    :count-text="countText"
    @close="emit('close')"
  >
    <template #toolbar>
      <CapabilityFilterBar
        v-if="!unsupported"
        v-model="filter"
        :chips="chips"
        :visible-count="selectableServers.length"
        :saving="saving"
        @select="setVisible"
      >
        <template #search>
          <SearchInput v-model="query" :placeholder="t('settings.items.mcpAgentSearchPlaceholder')" />
        </template>
      </CapabilityFilterBar>
    </template>

    <template #banner>
      <div v-if="unsupported" class="mcp-drawer__banner mcp-drawer__banner--warn">
        <AlertCircle :size="13" />
        <span>{{ t('settings.items.mcpAgentUnsupported') }}</span>
      </div>
      <div v-else-if="isAppAgent" class="mcp-drawer__banner">
        {{ t('settings.items.agentAppManaged', { app: appName }) }}
      </div>
      <div v-else-if="isLegacy" class="mcp-drawer__banner">
        {{ t('settings.items.mcpAgentLegacyModeHint') }}
      </div>

      <div v-if="isAppAgent" class="mcp-drawer__hint">
        {{ t('settings.items.mcpAgentAppOverwriteHint') }}
      </div>
      <div v-if="showsSlowStartHint" class="mcp-drawer__hint mcp-drawer__hint--warn">
        {{ t('settings.items.mcpAgentSlowStart') }}
      </div>
      <div v-if="error" class="mcp-drawer__error">
        <AlertCircle :size="13" />
        <span>{{ error }}</span>
      </div>
    </template>

    <template v-if="!unsupported">
      <CapabilityRow
        v-for="srv in filteredServers"
        :key="srv.name"
        :name="srv.name"
        :checked="isMcpServerEnabled(agent, srv.name)"
        :disabled="!transportSupported(srv.transport) || saving"
        :dimmed="!transportSupported(srv.transport)"
        :badge="badgeOf(srv)"
        :badge-tone="srv.appId ? 'app' : 'accent'"
        :note="transportSupported(srv.transport) ? '' : t('settings.items.mcpAgentTransportUnsupported', { transport: srv.transport })"
        :trailing="srv.transport"
        @toggle="toggle(srv, $event)"
      />

      <div v-if="filteredServers.length === 0" class="mcp-drawer__empty">
        {{ t('settings.items.mcpAgentNoneMatch', { query }) }}
      </div>
    </template>
  </AgentCapabilityDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, Plug } from 'lucide-vue-next'
import AgentCapabilityDrawer from './AgentCapabilityDrawer.vue'
import CapabilityFilterBar from './CapabilityFilterBar.vue'
import CapabilityRow from './CapabilityRow.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { useAgents } from '@/composables/useAgents'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useHostApps } from '@/composables/useHostApps'
import { useCapabilityFilter, type CapabilityKind } from '@/composables/useCapabilityFilter'
import {
  enabledMcpCount,
  isLegacyChecklist,
  isMcpServerEnabled,
  isMcpTransportSupported,
  mcpServersWithApps,
  BUILTIN_MCP_NAME,
  type McpPolicyAgent,
  type McpServerRow,
} from '@/utils/agentCapabilities'
import { appLog } from '@/utils/appLog'

const props = defineProps<{
  open: boolean
  agent: (McpPolicyAgent & { id: string; backend: string }) | null
}>()

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const { getServerValue, patchAgentField } = useSettingsConfig()
const hostApps = useHostApps()

const error = ref('')
const saving = ref(false)

/** PATCH 出去的清单形状（与后端 mcp_servers 一致）。 */
type McpChecklistPayload = { picked: string[]; unpicked: string[] }

const isAppAgent = computed(() => !!props.agent?.sourceApp)
const isLegacy = computed(() => isLegacyChecklist(props.agent?.mcpServers))

const appName = computed(() => {
  const id = props.agent?.sourceApp
  if (!id) return ''
  return hostApps.apps.value.find((a) => a.id === id)?.name || id
})

/** 全部候选：内置 + 全局 + 该智能体能看到的应用服务。 */
const servers = computed<McpServerRow[]>(() =>
  mcpServersWithApps(
    getServerValue('mcp.servers'),
    hostApps.apps.value ?? [],
    props.agent?.sourceApp,
  ),
)

const unsupported = computed(() => props.agent?.mcpUnsupportedBackend === true)

/** 来源分类（过滤用）。内置优先，其次是应用带来的，其余是用户自己配的。 */
function kindOf(srv: McpServerRow): string {
  if (srv.builtin || srv.name === BUILTIN_MCP_NAME) return 'builtin'
  if (srv.appId) return 'app'
  return 'mine'
}

const kinds = computed<CapabilityKind[]>(() => [
  { id: 'builtin', label: t('settings.items.capFilterBuiltin') },
  { id: 'app', label: t('settings.items.capFilterApp') },
  { id: 'mine', label: t('settings.items.capFilterMineMcp') },
])

function transportSupported(transport: string): boolean {
  return isMcpTransportSupported(props.agent, transport)
}

const {
  query,
  filter,
  chips,
  filtered: filteredServers,
  selectable: selectableServers,
  reset,
} = useCapabilityFilter<McpServerRow>({
  rows: () => servers.value,
  kindOf,
  kinds: () => kinds.value,
  allLabel: () => t('settings.items.capFilterAll'),
  searchText: (s) => s.name,
  selectable: (s) => transportSupported(s.transport),
})

/** 名字行里的小徽章：内置 / 应用带来的；都没有就不显示。
 *  只认 `builtin` 标记，不认名字——用户自己配一条叫 clawbench 的服务时，
 *  它不是内置服务（那一行已经由内置清单代表）。 */
function badgeOf(srv: McpServerRow): string {
  if (srv.builtin) return t('settings.items.mcpBuiltIn')
  if (srv.appId) return t('settings.items.agentCapabilityFromApp')
  return ''
}

const subtitle = computed(() =>
  isAppAgent.value
    ? t('settings.items.mcpAgentAppDrawerDesc')
    : t('settings.items.mcpAgentDrawerDesc'),
)

const countText = computed(() => {
  if (unsupported.value) return ''
  return t('settings.items.mcpAgentCount', {
    enabled: enabledMcpCount(props.agent, servers.value),
    total: servers.value.length,
  })
})

const showsSlowStartHint = computed(
  () => props.agent?.mcpAttachesAsync === true && !unsupported.value,
)

async function save(payload: McpChecklistPayload) {
  if (!props.agent || saving.value) return
  saving.value = true
  error.value = ''
  try {
    await patchAgentField(props.agent.id, 'mcp_servers', payload)
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('AgentMCPDrawer', 'save failed', error.value)
    // The checkbox has already flipped in the DOM (the browser owns its
    // checked state once clicked). Re-read the agent so the row goes back to
    // what the server actually stores instead of showing a tick that did not
    // save.
    await useAgents().loadAgents(true)
  } finally {
    saving.value = false
  }
}

/**
 * 把「我要改哪个服务」换算成新的两份名单。
 *
 * 规则跟后端 ServerPicked 一致：显式勾上 → picked；显式取消 → unpicked；
 * 两边都没写 → 按默认表。所以取消一个服务 = 放进 unpicked 并移出 picked；
 * 勾回来 = 放进 picked 并移出 unpicked（显式勾上要留在 picked 里，否则以后
 * 按默认表判定的扫描来源服务会被重新判成不勾）。
 */
function buildChecklist(mutate: (on: (name: string) => boolean, set: (name: string, on: boolean) => void) => void) {
  const picked = new Set(props.agent?.mcpServers?.picked ?? [])
  const unpicked = new Set(props.agent?.mcpServers?.unpicked ?? [])
  // 老格式（mode / names）没有 picked/unpicked：先把「现在开着的」换算成两份
  // 名单再改，否则一保存就把「只选这几个」里其余服务全按默认勾上了。
  if (isLegacy.value) {
    for (const s of servers.value) {
      if (isMcpServerEnabled(props.agent, s.name)) picked.add(s.name)
      else unpicked.add(s.name)
    }
    // names 里可能留着已经不在候选列表里的服务（被删过、或属于看不到的应用）。
    // 它们不在上面那一轮里，保存时不能静默丢掉——后端的换算会保留它们。
    for (const n of props.agent?.mcpServers?.names ?? []) {
      if (picked.has(n) || unpicked.has(n)) continue
      if (isMcpServerEnabled(props.agent, n)) picked.add(n)
      else unpicked.add(n)
    }
  }
  const on = (name: string) => isMcpServerEnabled(props.agent, name)
  const set = (name: string, value: boolean) => {
    if (value) {
      picked.add(name)
      unpicked.delete(name)
    } else {
      unpicked.add(name)
      picked.delete(name)
    }
  }
  mutate(on, set)
  return { picked: [...picked].sort(), unpicked: [...unpicked].sort() }
}

function toggle(srv: McpServerRow, checked: boolean) {
  void save(buildChecklist((_on, set) => set(srv.name, checked)))
}

/** 全选 / 取消全选：只对当前过滤出来的那批生效。 */
function setVisible(on: boolean) {
  void save(buildChecklist((_o, set) => {
    for (const s of selectableServers.value) {
      set(s.name, on)
    }
  }))
}

watch(() => props.open, (open) => {
  if (!open) return
  error.value = ''
  reset()
})
</script>

<style scoped>
.mcp-drawer__banner {
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  margin-top: var(--space-4);
  padding: var(--space-3) var(--space-5);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.mcp-drawer__banner--warn {
  background: color-mix(in srgb, var(--color-orange) 12%, transparent);
  color: var(--color-orange);
}
.mcp-drawer__banner svg {
  flex: none;
  margin-top: calc(2 * var(--dp));
}
.mcp-drawer__hint {
  margin-top: var(--space-4);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
}
.mcp-drawer__hint--warn {
  color: var(--color-orange);
}
.mcp-drawer__error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-4);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
.mcp-drawer__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
</style>
