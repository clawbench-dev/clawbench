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
      <label
        v-for="srv in filteredServers"
        :key="srv.name"
        class="mcp-drawer__row"
        :class="{ 'mcp-drawer__row--off': !transportSupported(srv.transport) }"
      >
        <span class="mcp-drawer__mark">
          <input
            type="checkbox"
            class="settings-item__choice"
            :checked="isMcpServerEnabled(agent, srv.name)"
            :disabled="!transportSupported(srv.transport) || saving"
            @change="toggle(srv, ($event.target as HTMLInputElement).checked)"
          />
        </span>
        <span class="mcp-drawer__body">
          <span class="mcp-drawer__name-line">
            <span class="mcp-drawer__name">{{ srv.name }}</span>
            <span v-if="srv.builtin" class="mcp-drawer__badge">{{ t('settings.items.mcpBuiltIn') }}</span>
            <span v-else-if="srv.appId" class="mcp-drawer__badge mcp-drawer__badge--app">
              {{ t('settings.items.agentCapabilityFromApp') }}
            </span>
            <span
              v-if="!transportSupported(srv.transport)"
              class="mcp-drawer__note"
            >{{ t('settings.items.mcpAgentTransportUnsupported', { transport: srv.transport }) }}</span>
          </span>
        </span>
        <span class="mcp-drawer__transport">{{ srv.transport }}</span>
      </label>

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
import CapabilityFilterBar, { type CapFilterChip } from './CapabilityFilterBar.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { useAgents } from '@/composables/useAgents'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useHostApps } from '@/composables/useHostApps'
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

const query = ref('')
const error = ref('')
const saving = ref(false)
/** Filter chip id: 'all' | 'builtin' | 'app' | 'mine'. */
const filter = ref('all')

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
function kindOf(srv: McpServerRow): 'builtin' | 'app' | 'mine' {
  if (srv.builtin || srv.name === BUILTIN_MCP_NAME) return 'builtin'
  if (srv.appId) return 'app'
  return 'mine'
}

const chips = computed<CapFilterChip[]>(() => {
  const list = servers.value
  const count = (id: string) => (id === 'all' ? list.length : list.filter((s) => kindOf(s) === id).length)
  return [
    { id: 'all', label: t('settings.items.capFilterAll'), count: count('all') },
    { id: 'builtin', label: t('settings.items.capFilterBuiltin'), count: count('builtin') },
    { id: 'app', label: t('settings.items.capFilterApp'), count: count('app') },
    { id: 'mine', label: t('settings.items.capFilterMineMcp'), count: count('mine') },
  ]
})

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

const filteredServers = computed(() => {
  const needle = query.value.trim().toLowerCase()
  return servers.value.filter((s) => {
    if (filter.value !== 'all' && kindOf(s) !== filter.value) return false
    if (needle && !s.name.toLowerCase().includes(needle)) return false
    return true
  })
})

function transportSupported(transport: string): boolean {
  return isMcpTransportSupported(props.agent, transport)
}

/** 全选按钮实际能动的行数：不支持的传输方式会被跳过，不能算进「N 项」。 */
const selectableServers = computed(() =>
  filteredServers.value.filter((s) => transportSupported(s.transport)),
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
  query.value = ''
  filter.value = 'all'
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
.mcp-drawer__row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
  cursor: pointer;
  position: relative;
}
.mcp-drawer__row + .mcp-drawer__row::before {
  content: '';
  position: absolute;
  top: 0;
  left: calc(42 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}
/* Grayed AND disabled: a tick that cannot work is worse than no tick. */
.mcp-drawer__row--off {
  opacity: 0.55;
  cursor: not-allowed;
}
.mcp-drawer__mark {
  display: flex;
  justify-content: center;
  width: calc(18 * var(--dp));
  flex: none;
  padding-top: calc(1 * var(--dp));
  color: var(--text-muted);
}
.mcp-drawer__body {
  flex: 1;
  min-width: 0;
}
.mcp-drawer__name-line {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}
.mcp-drawer__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.mcp-drawer__badge {
  font-size: var(--font-size-xs);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  border-radius: var(--radius-full);
  padding: 0 var(--space-3);
}
.mcp-drawer__badge--app {
  color: var(--color-green);
  background: color-mix(in srgb, var(--color-green) 14%, transparent);
}
.mcp-drawer__transport {
  flex: none;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  padding: 0 var(--space-2);
  margin-top: calc(2 * var(--dp));
}
.mcp-drawer__note {
  font-size: var(--font-size-xs);
  color: var(--color-orange);
}
.mcp-drawer__empty {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  font-size: var(--font-size-md);
  color: var(--text-muted);
}
</style>
