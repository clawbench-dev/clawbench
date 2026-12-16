<template>
  <!-- Per-agent MCP enable policy: which of the GLOBAL servers (configured in
       Settings → MCP) this agent may use. Only the policy lives here; the
       definitions are global so a key is edited in one place.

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
      <template v-if="!isAppAgent && !unsupported">
        <div class="seg" role="group" :aria-label="t('settings.items.mcpAgentSection')">
          <button
            v-for="opt in modeOptions"
            :key="opt.value"
            type="button"
            class="seg-btn"
            :class="{ active: mode === opt.value }"
            :aria-pressed="mode === opt.value"
            :data-mode="opt.value"
            :disabled="saving"
            @click="setMode(opt.value)"
          >{{ opt.label }}</button>
        </div>
        <div class="cap-drawer__search">
          <SearchInput v-model="query" :placeholder="t('settings.items.mcpAgentSearchPlaceholder')" />
        </div>
      </template>
    </template>

    <template #banner>
      <div v-if="unsupported" class="mcp-drawer__banner mcp-drawer__banner--warn">
        <AlertCircle :size="13" />
        <span>{{ t('settings.items.mcpAgentUnsupported') }}</span>
      </div>
      <div v-else-if="isAppAgent" class="mcp-drawer__banner">
        {{ t('settings.items.agentAppManaged', { app: appName }) }}
      </div>
      <div v-else-if="modeBanner" class="mcp-drawer__banner">{{ modeBanner }}</div>

      <div v-if="!unsupported && !isAppAgent" class="mcp-drawer__hint">
        {{ t('settings.items.mcpAgentBuiltInHint') }}
      </div>
      <div v-if="showsSlowStartHint" class="mcp-drawer__hint mcp-drawer__hint--warn">
        {{ t('settings.items.mcpAgentSlowStart') }}
      </div>
      <div v-if="error" class="mcp-drawer__error">
        <AlertCircle :size="13" />
        <span>{{ error }}</span>
      </div>
    </template>

    <!-- App-provided agent: the MCP servers come from the app's manifest and
         are fixed by it. Showing the global checklist would imply the user can
         change them; the sync would overwrite the change on the next scan. -->
    <template v-if="isAppAgent">
      <div v-if="appMcp.length === 0" class="mcp-drawer__empty">
        {{ t('settings.items.agentAppNoMcp') }}
      </div>
      <div v-for="s in appMcp" :key="s.name" class="mcp-drawer__row mcp-drawer__row--static">
        <span class="mcp-drawer__mark">
          <Lock :size="13" />
        </span>
        <span class="mcp-drawer__body">
          <span class="mcp-drawer__name-line">
            <span class="mcp-drawer__name">{{ s.name }}</span>
            <span class="mcp-drawer__badge">{{ t('settings.items.agentCapabilityFromApp') }}</span>
          </span>
        </span>
        <span class="mcp-drawer__transport">{{ s.transport }}</span>
      </div>
    </template>

    <template v-else-if="!unsupported">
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
            :disabled="rowDisabled(srv) || saving"
            @change="toggle(srv, ($event.target as HTMLInputElement).checked)"
          />
        </span>
        <span class="mcp-drawer__body">
          <span class="mcp-drawer__name-line">
            <span class="mcp-drawer__name">{{ srv.name }}</span>
            <!-- 内置服务不落库、只在本组件里补出来，不能编辑/删除。 -->
            <span v-if="srv.builtin" class="mcp-drawer__badge">{{ t('settings.items.mcpBuiltIn') }}</span>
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
import { AlertCircle, Lock, Plug } from 'lucide-vue-next'
import AgentCapabilityDrawer from './AgentCapabilityDrawer.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useHostApps } from '@/composables/useHostApps'
import {
  enabledMcpCount,
  isMcpServerEnabled,
  isMcpTransportSupported,
  mcpServerRows,
  normalizeMcpMode,
  type McpPolicyAgent,
  type McpPolicyMode,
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

/** PATCH 出去的策略形状（与后端 mcp_servers 一致）。 */
type McpPolicyPayload = { mode: string; names: string[]; builtinDisabled?: boolean }

const isAppAgent = computed(() => !!props.agent?.sourceApp)

/** 内置 clawbench 服务是否被用户取消（默认没取消）。 */
const builtinDisabled = computed(() => props.agent?.mcpServers?.builtinDisabled === true)

const appName = computed(() => {
  const id = props.agent?.sourceApp
  if (!id) return ''
  return hostApps.apps.value.find((a) => a.id === id)?.name || id
})

/** The MCP servers the app's manifest gives this agent (read-only here). */
const appMcp = computed(() => {
  const id = props.agent?.sourceApp
  if (!id) return []
  return hostApps.apps.value.find((a) => a.id === id)?.mcp ?? []
})

const servers = computed<McpServerRow[]>(() => mcpServerRows(getServerValue('mcp.servers')))

const unsupported = computed(() => props.agent?.mcpUnsupportedBackend === true)

const mode = computed<McpPolicyMode>(() => normalizeMcpMode(props.agent?.mcpServers?.mode))

const modeOptions = computed<{ value: McpPolicyMode; label: string }[]>(() => [
  { value: 'all', label: t('settings.items.mcpAgentAll') },
  { value: 'none', label: t('settings.items.mcpAgentNone') },
  { value: 'selected', label: t('settings.items.mcpAgentSelected') },
])

const modeBanner = computed(() => {
  if (mode.value === 'all') return t('settings.items.mcpAgentModeAllBanner')
  if (mode.value === 'none') return t('settings.items.mcpAgentModeNoneBanner')
  return ''
})

const subtitle = computed(() =>
  isAppAgent.value
    ? t('settings.items.mcpAgentAppDrawerDesc')
    : t('settings.items.mcpAgentDrawerDesc'),
)

const countText = computed(() => {
  if (unsupported.value) return ''
  if (isAppAgent.value) return t('settings.items.mcpAgentAppCount', { count: appMcp.value.length })
  return t('settings.items.mcpAgentCount', {
    enabled: enabledMcpCount(props.agent, servers.value),
    total: servers.value.length,
  })
})

const showsSlowStartHint = computed(
  () => props.agent?.mcpAttachesAsync === true && mode.value !== 'none' && !unsupported.value,
)

const filteredServers = computed(() => {
  const needle = query.value.trim().toLowerCase()
  if (!needle) return servers.value
  return servers.value.filter((s) => s.name.toLowerCase().includes(needle))
})

function transportSupported(transport: string): boolean {
  return isMcpTransportSupported(props.agent, transport)
}

/**
 * 内置 clawbench 那一行的勾选框：默认开着，由 builtinDisabled 单独控制，
 * 所以在「全部启用」模式下也能直接取消（其余服务的勾选只在 selected 模式
 * 可用）。策略为「全部禁用」时整行都关，先切回别的模式才能勾。
 */
function rowDisabled(srv: McpServerRow): boolean {
  if (srv.builtin) return mode.value === 'none'
  return mode.value !== 'selected' || !transportSupported(srv.transport)
}

async function save(policy: McpPolicyPayload) {
  if (!props.agent || saving.value) return
  saving.value = true
  error.value = ''
  try {
    await patchAgentField(props.agent.id, 'mcp_servers', policy)
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('AgentMCPDrawer', 'save failed', error.value)
  } finally {
    saving.value = false
  }
}

function setMode(next: McpPolicyMode) {
  // 从「全部启用」切到「只选这几个」时，把当前全部服务预勾上：否则一按就变成
  // 「一个都不选」，等于把所有 MCP 一起关掉。从「关闭」切过来则保持空选——
  // 本来就是全关。
  // 预勾只收这个后端真能用的：SSE 服务在勾选框上是灰的，写进 names 等于留下
  // 一条看不见却生效的配置，只能先切回「关闭」才删得掉。
  // 内置服务不在 names 里（它由 builtinDisabled 单独控制），所以不算进预勾。
  const names = next === 'selected' && mode.value === 'all'
    ? servers.value
      .filter((s) => !s.builtin && transportSupported(s.transport))
      .map((s) => s.name)
    : (props.agent?.mcpServers?.names ?? [])
  void save({ mode: next, names, builtinDisabled: builtinDisabled.value })
}

function toggle(srv: McpServerRow, checked: boolean) {
  if (srv.builtin) {
    void save({ mode: mode.value, names: props.agent?.mcpServers?.names ?? [], builtinDisabled: !checked })
    return
  }
  const current = props.agent?.mcpServers?.names ?? []
  const next = checked ? [...current, srv.name] : current.filter((n) => n !== srv.name)
  void save({ mode: 'selected', names: next, builtinDisabled: builtinDisabled.value })
}

// A policy change re-fetches the agent list (patchAgentField does that for
// mcp_servers), so props.agent is replaced and the computeds above follow. No
// local mirror is kept on purpose: mirroring would let the UI show a mode the
// server normalized differently.
watch(() => props.open, (open) => {
  if (!open) return
  error.value = ''
  query.value = ''
})
</script>

<style scoped>
/* Takes the remaining width next to the mode control. Declared here, not in
   the shell: the wrapper is this component's own element. */
.cap-drawer__search {
  flex: 1;
  min-width: calc(140 * var(--dp));
}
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
.mcp-drawer__row--static {
  cursor: default;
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
