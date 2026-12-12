<template>
  <!-- Per-agent MCP enable policy: which of the GLOBAL servers (configured in
       Settings → MCP) this agent may use. Only the policy lives here; the
       definitions are global so a key is edited in one place.

       Transport support is per backend and was measured, not assumed:
         - dsh / pi accept the field and ignore it entirely
         - codex and commandcode do not support SSE; sending one fails session/new
       Entries that cannot work are grayed out AND disabled rather than left
       tickable: a tick that silently does nothing is worse than a disabled one. -->
  <div class="agent-mcp">
    <!-- App-provided agent: the MCP servers come from the app's manifest and
         are fixed by it. Showing the global checklist would imply the user can
         change them; the sync would overwrite the change on the next scan. -->
    <template v-if="agent?.sourceApp">
      <div class="agent-mcp__app-note">
        {{ t('settings.items.agentAppManaged', { app: appName }) }}
      </div>
      <div v-if="appMcp.length === 0" class="agent-mcp__hint">
        {{ t('settings.items.agentAppNoMcp') }}
      </div>
      <div v-else class="agent-mcp__app-list">
        <div v-for="s in appMcp" :key="s.name" class="agent-mcp__app-row">
          <span class="agent-mcp__name">{{ s.name }}</span>
          <span class="agent-mcp__transport">{{ s.transport }}</span>
        </div>
      </div>
    </template>
    <template v-else>
    <div v-if="unsupportedBackend" class="agent-mcp__warn">
      <AlertCircle :size="13" />
      <span>{{ t('settings.items.mcpAgentUnsupported') }}</span>
    </div>

    <template v-else>
      <!-- 列表里始终至少有一条内置服务，`servers` 不会为空，这里不再需要空态提示。
           注意：这里**不能**再包一层裸 <template>——没有任何指令的 template 会被
           编译成 HTML 原生 template 元素，其内容是惰性的（浏览器不渲染），
           单选按钮和勾选列表会整块消失。单测按组件树找元素发现不了这个问题。 -->
      <div class="agent-mcp__modes">
        <label v-for="opt in modeOptions" :key="opt.value" class="agent-mcp__mode">
          <input
            type="radio"
            class="settings-item__choice"
            name="agent-mcp-mode"
            :value="opt.value"
            :checked="mode === opt.value"
            @change="setMode(opt.value)"
          />
          <span>{{ opt.label }}</span>
        </label>
      </div>

      <!-- The checklist only matters in `selected` mode; in `all` every entry
           is enabled and in `none` none is, so showing checkboxes would imply
           a control that does not exist. -->
      <div v-if="mode === 'selected'" class="agent-mcp__list settings-scroll-list">
        <label
          v-for="srv in servers"
          :key="srv.name"
          class="agent-mcp__row"
          :class="{ 'agent-mcp__row--off': !transportSupported(srv.transport) }"
        >
          <input
            type="checkbox"
            class="settings-item__choice"
            :checked="selectedNames.includes(srv.name)"
            :disabled="!transportSupported(srv.transport)"
            @change="toggle(srv.name, ($event.target as HTMLInputElement).checked)"
          />
          <span class="agent-mcp__name">{{ srv.name }}</span>
          <!-- 内置服务不落库、只在本组件里补出来，不能编辑/删除。 -->
          <span v-if="srv.builtin" class="agent-mcp__badge">{{ t('settings.items.mcpBuiltIn') }}</span>
          <span class="agent-mcp__transport">{{ srv.transport }}</span>
          <span
            v-if="!transportSupported(srv.transport)"
            class="agent-mcp__note"
          >{{ t('settings.items.mcpAgentTransportUnsupported', { transport: srv.transport }) }}</span>
        </label>
      </div>

      <div v-if="showsSlowStartHint" class="agent-mcp__hint agent-mcp__hint--warn">
        {{ t('settings.items.mcpAgentSlowStart') }}
      </div>

      <div v-if="error" class="agent-mcp__error">
        <AlertCircle :size="13" />
        <span>{{ error }}</span>
      </div>
    </template>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle } from 'lucide-vue-next'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useHostApps } from '@/composables/useHostApps'
import { appLog } from '@/utils/appLog'

interface AgentLike {
  id: string
  backend: string
  transport?: string
  mcpServers?: { mode?: string; names?: string[] }
  /** Installed app that owns this agent; empty for ordinary agents. */
  sourceApp?: string
  /**
   * Server-computed MCP facts for this agent's backend. They used to be three
   * hard-coded lists of backend ids here, which meant every new backend had to
   * be remembered in this Vue file as well as in its own Go spec.
   */
  mcpUnsupportedBackend?: boolean
  mcpRejectsSse?: boolean
  mcpAttachesAsync?: boolean
}

interface McpServerLike {
  name: string
  transport: string
  /** 内置服务（进程内实现，不落库），只用于在列表里补一条可选行。 */
  builtin?: boolean
}

/** 与后端 internal/mcpserver 的 BuiltinServerName 保持一致。 */
const BUILTIN_MCP_NAME = 'clawbench'

const props = defineProps<{ agent: AgentLike | null }>()
const { t } = useI18n()
const { getServerValue, patchAgentField } = useSettingsConfig()
const hostApps = useHostApps()

const appName = computed(() => {
  const id = props.agent?.sourceApp
  if (!id) return ''
  return hostApps.apps.value.find(a => a.id === id)?.name || id
})

/** The MCP servers the app's manifest gives this agent (read-only here). */
const appMcp = computed(() => {
  const id = props.agent?.sourceApp
  if (!id) return []
  return hostApps.apps.value.find(a => a.id === id)?.mcp ?? []
})

const error = ref('')
const saving = ref(false)

const servers = computed<McpServerLike[]>(() => {
  const raw = getServerValue('mcp.servers')
  const list = Array.isArray(raw) ? (raw as McpServerLike[]) : []
  // 内置服务不落库，这里补一条让用户能像普通服务一样勾选。
  // 用户若自己配了同名服务，则沿用用户那条（与后端「同名即覆盖」一致）。
  if (list.some((s) => s.name === BUILTIN_MCP_NAME)) return list
  return [...list, { name: BUILTIN_MCP_NAME, transport: 'stdio', builtin: true }]
})

/**
 * All three MCP facts come from the server (computed from the backend's own
 * spec when it loads), so no backend id appears in this component. An agent
 * record that predates them reports the fields absent, which reads as "plain
 * backend" — the same assumption the server makes for an unmeasured backend.
 */
const unsupportedBackend = computed(() => props.agent?.mcpUnsupportedBackend === true)

const mode = computed(() => {
  // Zero value means "all" — see model.MCPServerPolicy.Normalized. Reading it
  // as "none" here would show the wrong mode for an agent that never set one.
  const m = props.agent?.mcpServers?.mode
  return m === 'none' || m === 'selected' ? m : 'all'
})

const selectedNames = computed(() => props.agent?.mcpServers?.names ?? [])

const modeOptions = computed(() => [
  { value: 'all', label: t('settings.items.mcpAgentAll') },
  { value: 'none', label: t('settings.items.mcpAgentNone') },
  { value: 'selected', label: t('settings.items.mcpAgentSelected') },
])

const showsSlowStartHint = computed(
  () => props.agent?.mcpAttachesAsync === true && mode.value !== 'none',
)

function transportSupported(transport: string): boolean {
  if (transport === 'sse') return props.agent?.mcpRejectsSse !== true
  // stdio and http are supported everywhere the probe found MCP working; an
  // unsupported backend was already short-circuited above.
  return true
}

async function save(policy: { mode: string; names: string[] }) {
  if (!props.agent || saving.value) return
  saving.value = true
  error.value = ''
  try {
    await patchAgentField(props.agent.id, 'mcp_servers', policy)
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
    appLog.w('AgentMCPSection', 'save failed', error.value)
  } finally {
    saving.value = false
  }
}

function setMode(next: string) {
  // 从「全部启用」切到「只选这几个」时，把当前全部服务预勾上：否则一按就变成
  // 「一个都不选」，等于把所有 MCP（含内置那条）一起关掉。从「关闭」切过来
  // 则保持空选——本来就是全关。
  const names = next === 'selected' && mode.value === 'all'
    ? servers.value.map((s) => s.name)
    : selectedNames.value
  void save({ mode: next, names })
}

function toggle(name: string, checked: boolean) {
  const next = checked
    ? [...selectedNames.value, name]
    : selectedNames.value.filter((n) => n !== name)
  void save({ mode: 'selected', names: next })
}

// A policy change re-fetches the agent list (patchAgentField does that for
// mcp_servers), so props.agent is replaced and the computeds above follow. No
// local mirror is kept on purpose: mirroring would let the UI show a mode the
// server normalized differently.
watch(
  () => props.agent?.id,
  () => {
    error.value = ''
  },
)
</script>

<style scoped>
.agent-mcp {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-6) var(--space-7);
}
.agent-mcp__hint {
  color: var(--text-muted);
  font-size: var(--font-size-md);
  line-height: var(--line-height-normal);
}
.agent-mcp__hint--warn {
  color: var(--color-orange);
}
.agent-mcp__warn,
.agent-mcp__error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
}
.agent-mcp__warn {
  color: var(--color-orange);
}
.agent-mcp__app-note {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  margin-bottom: var(--space-2);
}
.agent-mcp__app-list {
  display: flex;
  flex-direction: column;
  gap: calc(4 * var(--dp));
}
.agent-mcp__app-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: calc(5 * var(--dp)) 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}
.agent-mcp__error {
  color: var(--color-red);
}
.agent-mcp__modes {
  display: flex;
  gap: var(--space-6);
  flex-wrap: wrap;
}
.agent-mcp__mode {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  cursor: pointer;
}
.agent-mcp__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.agent-mcp__row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  font-size: var(--font-size-md);
}
/* Grayed AND disabled: a tick that cannot work is worse than no tick. */
.agent-mcp__row--off {
  opacity: 0.55;
  cursor: not-allowed;
}
.agent-mcp__name {
  color: var(--text-primary);
}
.agent-mcp__badge {
  font-size: var(--font-size-sm);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 15%, transparent);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-2);
}
.agent-mcp__transport {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-2);
}
.agent-mcp__note {
  font-size: var(--font-size-sm);
  color: var(--color-orange);
}
</style>
