<template>
  <!-- 服务器列表：终端页签栏「+」右侧的按钮弹出这个菜单。
       列出所有已保存的连接（SSH + 串口），点一条就直接连上开一个页签；
       底部还放着新建 SSH / 打开串口 / 管理 SSH 连接（原「+」菜单里的
       「管理 SSH 连接…」挪到了这里）。 -->
  <PopupMenu
    :show="show"
    @update:show="onShowChange"
    :target-element="targetElement"
    :max-width="320"
    :max-height="440"
    :menu-items-count="10"
    anchor="right"
    app-surface
  >
    <div class="conn-menu app-menu-column">
      <div class="app-menu-title">{{ t('terminal.connListTitle') }}</div>
      <div v-if="errorText" class="conn-menu-msg conn-menu-error" role="alert">{{ errorText }}</div>
      <div class="app-menu-scroll">
        <div v-if="loading" class="conn-menu-msg">{{ t('common.loading') }}</div>
        <template v-else>
          <div class="conn-menu-section">{{ t('terminal.connListSshSection') }}</div>
          <div v-if="sshList.length === 0" class="conn-menu-empty">{{ t('terminal.connListSshEmpty') }}</div>
          <button
            v-for="c in sshList"
            :key="c.id"
            type="button"
            class="conn-menu-row"
            data-action="conn-ssh"
            :data-id="c.id"
            :disabled="!!busyId"
            @click="connectSsh(c)"
          >
            <span class="conn-menu-icon"><ArrowLeftRight :size="14" /></span>
            <span class="conn-menu-text">
              <span class="conn-menu-name">{{ c.name }}</span>
              <span class="conn-menu-meta">{{ c.username }}@{{ c.host }}:{{ c.port }}</span>
            </span>
            <LoadingIndicator v-if="busyId === 'ssh:' + c.id" size="sm" inline />
          </button>

          <div class="conn-menu-section">{{ t('terminal.connListSerialSection') }}</div>
          <div v-if="serialList.length === 0" class="conn-menu-empty">{{ t('terminal.connListSerialEmpty') }}</div>
          <button
            v-for="s in serialList"
            :key="s.deviceId + ':' + s.serviceId"
            type="button"
            class="conn-menu-row"
            data-action="conn-serial"
            :data-id="s.serviceId"
            :disabled="!!busyId"
            @click="connectSerial(s)"
          >
            <span class="conn-menu-icon"><Cable :size="14" /></span>
            <span class="conn-menu-text">
              <span class="conn-menu-name">{{ s.name }}</span>
              <span class="conn-menu-meta">{{ s.deviceName }}{{ s.target ? ' · ' + s.target : '' }}</span>
            </span>
            <LoadingIndicator v-if="busyId === 'serial:' + s.serviceId" size="sm" inline />
          </button>
        </template>
      </div>

      <div class="menu-divider"></div>
      <button type="button" class="conn-menu-action" data-action="conn-new-ssh" @click="emitAndClose('new-ssh')">
        <Plus :size="14" class="conn-menu-action-icon" />
        <span>{{ t('terminal.sshMenuLabel') }}</span>
      </button>
      <button type="button" class="conn-menu-action" data-action="conn-new-serial" @click="emitAndClose('new-serial')">
        <Cable :size="14" class="conn-menu-action-icon" />
        <span>{{ t('terminal.serialMenuLabel') }}</span>
      </button>
      <button type="button" class="conn-menu-action" data-action="conn-manage-ssh" @click="emitAndClose('manage-ssh')">
        <Settings :size="14" class="conn-menu-action-icon" />
        <span>{{ t('terminal.sshManageMenuLabel') }}</span>
      </button>
    </div>
  </PopupMenu>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import PopupMenu from '@/components/common/PopupMenu.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { ArrowLeftRight, Cable, Plus, Settings } from 'lucide-vue-next'
import {
  loadSavedSshConnections,
  loadSerialServices,
  type SavedSshConnection,
  type SerialServiceOption,
} from '@/utils/terminalConnections'
import { connectSshById, connectSerialService } from '@/utils/terminalConnect'
import type { RecentConnection } from '@/utils/terminalRecentConnections'

const props = defineProps<{
  show: boolean
  targetElement: HTMLElement | null
}>()

const emit = defineEmits<{
  'update:show': [value: boolean]
  connected: [payload: {
    kind: 'ssh' | 'serial'
    sessionId: string
    title: string
    recent: Omit<RecentConnection, 'ts'>
  }]
  'new-ssh': []
  'new-serial': []
  'manage-ssh': []
}>()

const { t } = useI18n()

const loading = ref(false)
const sshList = ref<SavedSshConnection[]>([])
const serialList = ref<SerialServiceOption[]>([])
const busyId = ref('')
const errorText = ref('')

async function load() {
  loading.value = true
  errorText.value = ''
  try {
    const [ssh, serial] = await Promise.all([loadSavedSshConnections(), loadSerialServices()])
    sshList.value = ssh
    serialList.value = serial
  } finally {
    loading.value = false
  }
}

watch(() => props.show, (isOpen) => {
  if (isOpen) {
    busyId.value = ''
    errorText.value = ''
    void load()
  }
}, { immediate: true })

function onShowChange(val: boolean) {
  emit('update:show', val)
}

function emitAndClose(action: 'new-ssh' | 'new-serial' | 'manage-ssh') {
  emit('update:show', false)
  if (action === 'new-ssh') emit('new-ssh')
  else if (action === 'new-serial') emit('new-serial')
  else emit('manage-ssh')
}

async function connectSsh(c: SavedSshConnection) {
  if (busyId.value) return
  busyId.value = 'ssh:' + c.id
  try {
    const res = await connectSshById(c.id, `${c.username}@${c.host}`)
    emit('update:show', false)
    emit('connected', {
      kind: 'ssh',
      sessionId: res.sessionId,
      title: res.title,
      recent: { kind: 'ssh', id: c.id, name: c.name, target: `${c.username}@${c.host}:${c.port}` },
    })
  } catch (e) {
    errorText.value = e instanceof Error ? e.message : t('terminal.sshSessionFailed')
  } finally {
    busyId.value = ''
  }
}

async function connectSerial(s: SerialServiceOption) {
  if (busyId.value) return
  busyId.value = 'serial:' + s.serviceId
  try {
    const res = await connectSerialService(s.deviceId, s.serviceId, s.name || t('terminal.serialDialogTitle'))
    emit('update:show', false)
    emit('connected', {
      kind: 'serial',
      sessionId: res.sessionId,
      title: res.title,
      recent: {
        kind: 'serial',
        id: s.deviceId + ':' + s.serviceId,
        name: s.name,
        target: s.target ? `${s.deviceName} · ${s.target}` : s.deviceName,
        deviceId: s.deviceId,
        serviceId: s.serviceId,
      },
    })
  } catch (e) {
    errorText.value = e instanceof Error ? e.message : t('terminal.serialRefused')
  } finally {
    busyId.value = ''
  }
}
</script>

<style>
/* Unscoped: PopupMenu teleports its content to <body>. */
.conn-menu { min-width: calc(220 * var(--dp)); }

.conn-menu-msg,
.conn-menu-empty {
  padding: var(--space-3) var(--space-5);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.conn-menu-error { color: #e53e3e; }

.conn-menu-section {
  padding: var(--space-3) var(--space-5) var(--space-1);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  color: var(--text-muted);
}

.conn-menu-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-2) var(--space-5);
  border: 0;
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
  font-size: var(--font-size-sm);
  transition: background var(--duration-fast) ease;
}
@media (hover: hover) {
  .conn-menu-row:hover:not(:disabled) { background: var(--bg-tertiary); }
}
.conn-menu-row:disabled { cursor: default; opacity: .7; }

.conn-menu-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}

.conn-menu-text {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}
.conn-menu-name {
  font-weight: var(--font-weight-medium);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.conn-menu-meta {
  font-family: var(--font-mono);
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.conn-menu-action {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: calc(7 * var(--dp)) var(--space-5);
  border: 0;
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
  font-size: var(--font-size-sm);
  transition: background var(--duration-fast) ease;
}
@media (hover: hover) {
  .conn-menu-action:hover { background: var(--bg-tertiary); }
}
.conn-menu-action-icon { flex-shrink: 0; color: var(--text-muted); }
</style>
