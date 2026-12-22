<template>
  <!-- SSH 连接管理：列表 + 新建 / 编辑 / 测试 / 删除 / 导入。
       一处组件两处用 —— 终端面板的「SSH 连接管理」抽屉（主入口），以及设置 › 终端 里的一节。
       保存过的 SSH 目标是安装实例全局的（换项目也都在）。 -->
  <div class="sshconn-panel">

    <div class="sshconn-toolbar">
      <button
        type="button"
        class="sshconn-btn sshconn-btn--primary"
        data-action="sshconn-add"
        @click="openCreate"
      >
        <Plus :size="14" />
        <span>{{ t('settings.items.sshConnAdd') }}</span>
      </button>
      <button
        type="button"
        class="sshconn-btn"
        data-action="sshconn-import"
        :disabled="importBusy"
        @click="openImport"
      >
        <Download :size="14" />
        <span>{{ t('settings.items.sshConnImport') }}</span>
      </button>
    </div>

    <div v-if="loadError" class="sshconn-error" role="alert">{{ loadError }}</div>

    <div v-if="!loading && connections.length === 0" class="sshconn-empty" data-role="empty">
      <p>{{ t('settings.items.sshConnEmpty') }}</p>
    </div>

    <ul v-else class="sshconn-list">
      <li v-for="c in connections" :key="c.id" class="sshconn-row" :data-id="c.id">
        <div class="sshconn-row-main">
          <span class="sshconn-row-name">{{ c.name }}</span>
          <span class="sshconn-row-target">{{ c.username }}@{{ c.host }}:{{ c.port }}</span>
          <span class="sshconn-row-tags">
            <span class="sshconn-tag">{{ c.auth === 'key' ? t('settings.items.sshConnAuthKey') : t('settings.items.sshConnAuthPassword') }}</span>
            <span v-if="c.has_secret" class="sshconn-tag sshconn-tag--ok">{{ t('settings.items.sshConnHasCredential') }}</span>
            <span v-if="c.identity_file" class="sshconn-tag">{{ c.identity_file }}</span>
            <span v-if="c.host_key" class="sshconn-tag sshconn-tag--ok" :title="c.host_key">{{ t('settings.items.sshConnHostKeyRecorded') }}</span>
            <span v-if="c.last_connected_at" class="sshconn-tag">{{ t('settings.items.sshConnLastConnected', { when: c.last_connected_at }) }}</span>
          </span>
        </div>
        <div class="sshconn-row-actions">
          <button
            type="button"
            class="sshconn-icon-btn"
            data-action="sshconn-test"
            :title="t('settings.items.sshConnTest')"
            :aria-label="t('settings.items.sshConnTest')"
            :disabled="testingId === c.id"
            @click="testConnection(c)"
          >
            <Wifi :size="14" />
          </button>
          <button
            type="button"
            class="sshconn-icon-btn"
            data-action="sshconn-edit"
            :title="t('common.edit')"
            :aria-label="t('common.edit')"
            @click="openEdit(c)"
          >
            <Pencil :size="14" />
          </button>
          <button
            type="button"
            class="sshconn-icon-btn sshconn-icon-btn--danger"
            data-action="sshconn-delete"
            :title="t('common.delete')"
            :aria-label="t('common.delete')"
            @click="removeConnection(c)"
          >
            <Trash2 :size="14" />
          </button>
        </div>
        <div v-if="testResult[c.id]" class="sshconn-row-result" :class="{ 'sshconn-row-result--err': !testResult[c.id].ok }">
          {{ testResult[c.id].message }}
          <!-- Host-key mismatch: show both fingerprints and let the user accept
               the new one (the same confirmation the terminal dialog offers). -->
          <template v-if="testResult[c.id].hostKeyMismatch">
            <div class="sshconn-row-fp">{{ t('settings.items.sshConnHostKeyRecorded') }}: <code>{{ testResult[c.id].hostKeyMismatch!.recorded }}</code></div>
            <div class="sshconn-row-fp">{{ t('settings.items.sshConnHostKeySeen') }}: <code>{{ testResult[c.id].hostKeyMismatch!.seen }}</code></div>
            <button
              type="button"
              class="sshconn-btn sshconn-btn--danger"
              data-action="sshconn-trust-host-key"
              :disabled="trustingId === c.id"
              @click="trustNewHostKey(c)"
            >
              {{ t('terminal.sshHostKeyAccept') }}
            </button>
          </template>
        </div>
      </li>
    </ul>

    <!-- 新建 / 编辑对话框 -->
    <ModalDialog :open="editorOpen" :title="editing ? t('settings.items.sshConnEditTitle') : t('settings.items.sshConnAddTitle')" @close="closeEditor">
      <template #header>
        <span class="modal-header-icon"><ArrowLeftRight :size="16" /></span>
        <span class="modal-title">{{ editing ? t('settings.items.sshConnEditTitle') : t('settings.items.sshConnAddTitle') }}</span>
      </template>

      <div class="sshconn-form">
        <div class="form-group">
          <label class="form-label" for="sshconn-name">{{ t('settings.items.sshConnName') }}</label>
          <input id="sshconn-name" v-model.trim="draft.name" class="form-input" data-role="name" :disabled="saving" />
        </div>
        <div class="sshconn-form-row">
          <div class="form-group sshconn-grow">
            <label class="form-label" for="sshconn-host">{{ t('settings.items.sshConnHost') }}</label>
            <input id="sshconn-host" v-model.trim="draft.host" class="form-input" data-role="host" :disabled="saving" />
          </div>
          <div class="form-group sshconn-port">
            <label class="form-label" for="sshconn-port">{{ t('settings.items.sshConnPort') }}</label>
            <input id="sshconn-port" v-model="draft.port" type="number" min="1" max="65535" class="form-input" data-role="port" :disabled="saving" />
          </div>
        </div>
        <div class="form-group">
          <label class="form-label" for="sshconn-user">{{ t('settings.items.sshConnUser') }}</label>
          <input id="sshconn-user" v-model.trim="draft.username" class="form-input" data-role="username" :disabled="saving" />
        </div>
        <div class="form-group">
          <span class="form-label">{{ t('settings.items.sshConnAuth') }}</span>
          <div class="sshconn-auth-toggle" role="radiogroup">
            <button type="button" class="sshconn-auth-btn" :class="{ active: draft.auth === 'password' }" data-auth="password" :disabled="saving" @click="draft.auth = 'password'">{{ t('settings.items.sshConnAuthPassword') }}</button>
            <button type="button" class="sshconn-auth-btn" :class="{ active: draft.auth === 'key' }" data-auth="key" :disabled="saving" @click="draft.auth = 'key'">{{ t('settings.items.sshConnAuthKey') }}</button>
          </div>
        </div>
        <div v-if="draft.auth === 'password'" class="form-group">
          <label class="form-label" for="sshconn-password">{{ t('settings.items.sshConnPassword') }}</label>
          <input id="sshconn-password" v-model="draft.password" type="password" class="form-input" data-role="password" autocomplete="off" :disabled="saving" />
          <div v-if="editing && editing.has_secret" class="sshconn-form-hint">{{ t('settings.items.sshConnCredentialKeptHint') }}</div>
        </div>
        <div v-else class="form-group">
          <label class="form-label" for="sshconn-privkey">{{ t('settings.items.sshConnPrivateKey') }}</label>
          <textarea id="sshconn-privkey" v-model="draft.privateKey" class="form-input form-textarea sshconn-keyarea" rows="4" data-role="private-key" spellcheck="false" :disabled="saving" />
          <div v-if="editing && editing.has_secret" class="sshconn-form-hint">{{ t('settings.items.sshConnCredentialKeptHint') }}</div>
        </div>
        <div class="form-group">
          <label class="form-label" for="sshconn-identity-file">{{ t('settings.items.sshConnIdentityFile') }}</label>
          <input id="sshconn-identity-file" v-model.trim="draft.identityFile" class="form-input" data-role="identity-file" :placeholder="t('settings.items.sshConnIdentityFilePlaceholder')" :disabled="saving" />
        </div>

        <!-- 出口：经哪台设备拨（P3）。空 = 服务端直连。
             选了设备就必须再选它上面登记过的服务 —— 设备只拨已登记的端点。 -->
        <div class="form-group">
          <label class="form-label" for="sshconn-via">{{ t('settings.items.sshConnVia') }}</label>
          <select id="sshconn-via" v-model="draft.via" class="form-input" data-role="via" :disabled="saving">
            <option value="">{{ t('settings.items.sshConnViaNone') }}</option>
            <option v-for="d in devices" :key="d.id" :value="d.id">
              {{ d.name }}{{ d.online ? '' : ' — ' + t('settings.items.sshConnViaOffline') }}
            </option>
          </select>
          <div class="sshconn-form-hint">{{ t('settings.items.sshConnViaHint') }}</div>
        </div>
        <div v-if="draft.via" class="form-group">
          <label class="form-label" for="sshconn-via-service">{{ t('settings.items.sshConnViaService') }}</label>
          <select id="sshconn-via-service" v-model="draft.viaServiceId" class="form-input" data-role="via-service" :disabled="saving">
            <option value="">{{ t('settings.items.sshConnViaServiceNone') }}</option>
            <option v-for="s in viaServices" :key="s.id" :value="s.id">
              {{ s.name }} ({{ s.host }}:{{ s.port }})
            </option>
          </select>
        </div>
        <div v-if="formError" class="guest-form-error form-error" role="alert" data-role="form-error">{{ formError }}</div>
      </div>

      <template #footer>
        <button class="fbtn" :disabled="saving" @click="closeEditor">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-primary" data-action="sshconn-save" :disabled="saving" @click="save">
          <LoadingIndicator v-if="saving" size="sm" inline />
          <span v-else>{{ t('common.save') }}</span>
        </button>
      </template>
    </ModalDialog>

    <!-- 导入对话框 -->
    <ModalDialog :open="importOpen" :title="t('settings.items.sshConnImportTitle')" @close="closeImport">
      <template #header>
        <span class="modal-header-icon"><Download :size="16" /></span>
        <span class="modal-title">{{ t('settings.items.sshConnImportTitle') }}</span>
      </template>

      <div class="sshconn-import">
        <p class="sshconn-import-hint">{{ t('settings.items.sshConnImportHint', { path: importPath || '~/.ssh/config' }) }}</p>
        <div v-if="importError" class="form-error" role="alert">{{ importError }}</div>
        <div v-if="importBusy" class="sshconn-import-loading"><LoadingIndicator size="sm" inline /> {{ t('settings.items.sshConnImportLoading') }}</div>
        <div v-else-if="importItems.length === 0" class="sshconn-empty">{{ t('settings.items.sshConnImportEmpty') }}</div>
        <ul v-else class="sshconn-import-list">
          <li v-for="(it, idx) in importItems" :key="idx" class="sshconn-import-row">
            <label class="sshconn-import-label">
              <input type="checkbox" class="settings-item__choice" v-model="importPick[idx]" :data-import="it.host" />
              <span class="sshconn-import-name">{{ it.host }}</span>
            </label>
            <span class="sshconn-import-meta">{{ it.user || '?' }}@{{ it.hostname || it.host }}:{{ it.port || 22 }}</span>
          </li>
        </ul>
      </div>

      <template #footer>
        <button class="fbtn" :disabled="importBusy" @click="closeImport">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-primary" data-action="sshconn-import-confirm" :disabled="importBusy || pickedCount === 0" @click="confirmImport">
          {{ t('settings.items.sshConnImportConfirm', { n: pickedCount }) }}
        </button>
      </template>
    </ModalDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { apiDelete, apiGet, apiPatch, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { ArrowLeftRight, Download, Pencil, Plus, Trash2, Wifi } from 'lucide-vue-next'
import '@/assets/item-edit-form.css'
import '@/assets/modal-footer-btn.css'

interface Connection {
  id: string
  name: string
  host: string
  port: number
  username: string
  auth: 'password' | 'key'
  has_secret: boolean
  identity_file?: string
  host_key?: string
  via?: string
  via_service_id?: string
  last_connected_at?: string
  created_at?: string
}

interface ImportItem {
  host: string
  hostname?: string
  port?: number
  user?: string
  identity_file?: string
}

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()

const emit = defineEmits<{
  /** The list changed (create / edit / delete / import) — the host may re-read it. */
  changed: [items: Connection[]]
}>()

const connections = ref<Connection[]>([])
const loading = ref(true)
const loadError = ref('')

const editorOpen = ref(false)
const editing = ref<Connection | null>(null)
const saving = ref(false)
const formError = ref('')
const draft = reactive({
  name: '',
  host: '',
  port: 22 as number | string,
  username: '',
  auth: 'password' as 'password' | 'key',
  password: '',
  privateKey: '',
  identityFile: '',
  via: '',
  viaServiceId: '',
})

interface DeviceItem {
  id: string
  name: string
  online: boolean
}
interface ServiceItem {
  id: string
  name: string
  host: string
  port: number
  enabled: boolean
}

const devices = ref<DeviceItem[]>([])
const viaServices = ref<ServiceItem[]>([])

const testingId = ref<string | null>(null)
const deletingId = ref<string | null>(null)
const testResult = reactive<Record<string, {
  ok: boolean
  message: string
  hostKeyMismatch?: { seen: string; recorded: string }
}>>({})
const trustingId = ref<string | null>(null)

const importOpen = ref(false)
const importBusy = ref(false)
const importError = ref('')
const importItems = ref<ImportItem[]>([])
const importPick = ref<Record<number, boolean>>({})
const importPath = ref('')

const pickedCount = computed(() => Object.values(importPick.value).filter(Boolean).length)

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const res = await apiGet<{ items: Connection[] }>('/api/ssh-connections')
    connections.value = res.items ?? []
    emit('changed', connections.value)
  } catch (e) {
    loadError.value = e instanceof Error ? e.message : String(e)
    appLog.w('SshConnectionsPanel', 'load failed', e)
  } finally {
    loading.value = false
  }
}

// The device list for the "exit" picker. A failure is not fatal: the field
// simply stays on "direct" (a connection with no exit keeps working).
async function loadDevices() {
  try {
    const res = await apiGet<{ devices: DeviceItem[] }>('/api/connections/devices')
    devices.value = res.devices ?? []
  } catch (e) {
    appLog.w('SshConnectionsPanel', 'loading devices failed', e)
    devices.value = []
  }
}

// The services registered on the picked device (in this project).
async function loadViaServices(deviceId: string) {
  if (!deviceId) {
    viaServices.value = []
    return
  }
  try {
    const res = await apiGet<{ services: ServiceItem[] }>(
      `/api/connections/services?device_id=${encodeURIComponent(deviceId)}`,
    )
    viaServices.value = (res.services ?? []).filter((sv) => sv.enabled)
  } catch (e) {
    appLog.w('SshConnectionsPanel', 'loading services failed', e)
    viaServices.value = []
  }
}

watch(() => draft.via, (via) => {
  // Switching the exit invalidates the picked service (it belongs to the old
  // device), so clear it and reload the list for the new one.
  draft.viaServiceId = ''
  void loadViaServices(via)
})

function openCreate() {
  editing.value = null
  Object.assign(draft, {
    name: '', host: '', port: 22, username: '', auth: 'password',
    password: '', privateKey: '', identityFile: '', via: '', viaServiceId: '',
  })
  formError.value = ''
  editorOpen.value = true
  void loadDevices()
}

function openEdit(c: Connection) {
  editing.value = c
  Object.assign(draft, {
    name: c.name, host: c.host, port: c.port, username: c.username, auth: c.auth,
    password: '', privateKey: '', identityFile: c.identity_file ?? '',
    via: c.via ?? '', viaServiceId: c.via_service_id ?? '',
  })
  formError.value = ''
  editorOpen.value = true
  void loadDevices()
}

function closeEditor() {
  if (saving.value) return
  editorOpen.value = false
}

function validateDraft(): string {
  if (!draft.name) return t('settings.items.sshConnErrName')
  if (!draft.host) return t('settings.items.sshConnErrHost')
  const port = Number(draft.port)
  if (!Number.isFinite(port) || port < 1 || port > 65535) return t('settings.items.sshConnErrPort')
  if (!draft.username) return t('settings.items.sshConnErrUser')
  // An exit needs its registered service: the device only dials registered
  // endpoints, never a raw host:port.
  if (draft.via && !draft.viaServiceId) return t('settings.items.sshConnErrViaService')
  if (!editing.value || editing.value.has_secret === false) {
    // A new connection needs somewhere to get a credential from.
    const cred = draft.auth === 'key' ? draft.privateKey.trim() : draft.password
    if (!cred && !draft.identityFile.trim()) {
      return t('settings.items.sshConnErrCredential')
    }
  }
  return ''
}

async function save() {
  if (saving.value) return
  const invalid = validateDraft()
  if (invalid) {
    formError.value = invalid
    return
  }
  formError.value = ''
  saving.value = true
  try {
    const body: Record<string, unknown> = {
      name: draft.name,
      host: draft.host,
      port: Number(draft.port),
      username: draft.username,
      auth: draft.auth,
      identity_file: draft.identityFile.trim(),
      via: draft.via,
      via_service_id: draft.via ? draft.viaServiceId : '',
    }
    if (draft.auth === 'key') {
      if (draft.privateKey.trim()) body.private_key = draft.privateKey
    } else if (draft.password) {
      body.password = draft.password
    }
    if (editing.value) {
      await apiPatch(`/api/ssh-connections/${editing.value.id}`, body)
    } else {
      await apiPost('/api/ssh-connections', body)
    }
    editorOpen.value = false
    await load()
    toast.show(t('settings.items.sshConnSaved'), { icon: 'success', type: 'success' })
  } catch (e) {
    formError.value = e instanceof Error ? e.message : String(e)
  } finally {
    saving.value = false
  }
}

async function removeConnection(c: Connection) {
  if (deletingId.value) return
  const ok = await confirmDelete(c)
  if (!ok) return
  deletingId.value = c.id
  try {
    await apiDelete(`/api/ssh-connections/${c.id}`)
    await load()
    toast.show(t('settings.items.sshConnDeleted'), { icon: 'info', type: 'info' })
  } catch (e) {
    toast.show(e instanceof Error ? e.message : String(e), { icon: 'warning', type: 'error' })
  } finally {
    deletingId.value = null
  }
}

// The shared confirm dialog (never window.confirm: it is not mobile friendly,
// and docs/spec/client/frontend-architecture.md says so).
function confirmDelete(c: Connection): Promise<boolean> {
  return dialog.confirm(t('settings.items.sshConnDeleteConfirm', { name: c.name }), {
    title: t('settings.items.sshConnDeleteConfirmTitle'),
    confirmText: t('common.delete'),
    cancelText: t('common.cancel'),
    dangerous: true,
  })
}

async function testConnection(c: Connection) {
  if (testingId.value) return
  testingId.value = c.id
  try {
    // The server has its own endpoint that dials + authenticates and closes.
    const res = await apiPost<{ ok: boolean; errcode?: string; error?: string; seen_host_key?: string; recorded_host_key?: string }>(
      `/api/ssh-connections/${c.id}/test`, {},
    )
    if (res.ok) {
      testResult[c.id] = { ok: true, message: t('settings.items.sshConnTestOk') }
    } else if (res.errcode === 'ssh_host_key_changed') {
      // The server reports both fingerprints so the user can decide; the row
      // then offers the "accept" button (POST .../trust-new-host-key).
      testResult[c.id] = {
        ok: false,
        message: t('terminal.sshHostKeyChanged'),
        hostKeyMismatch: {
          seen: res.seen_host_key || '',
          recorded: res.recorded_host_key || '',
        },
      }
    } else {
      testResult[c.id] = { ok: false, message: testMessage(res.errcode, res.error) }
    }
  } catch (e) {
    testResult[c.id] = { ok: false, message: e instanceof Error ? e.message : String(e) }
  } finally {
    testingId.value = null
  }
}

// Accept the fingerprint the server presents now (the "确认无误" branch).
// The request carries the fingerprint the user saw, so a stale confirmation
// cannot overwrite a fingerprint recorded meanwhile.
async function trustNewHostKey(c: Connection) {
  if (trustingId.value) return
  const mismatch = testResult[c.id]?.hostKeyMismatch
  if (!mismatch?.seen) return
  trustingId.value = c.id
  try {
    await apiPost(`/api/ssh-connections/${c.id}/trust-new-host-key`, { fingerprint: mismatch.seen })
    await load()
    testResult[c.id] = { ok: true, message: t('settings.items.sshConnHostKeyTrusted') }
  } catch (e) {
    testResult[c.id] = { ok: false, message: e instanceof Error ? e.message : String(e) }
  } finally {
    trustingId.value = null
  }
}

function testMessage(code: string | undefined, fallback: string | undefined): string {
  switch (code) {
    case 'ssh_unreachable': return t('terminal.sshUnreachable')
    case 'ssh_auth_failed': return t('terminal.sshAuthFailed')
    case 'ssh_key_invalid': return t('terminal.sshKeyInvalid')
    case 'ssh_handshake_failed': return t('terminal.sshHandshakeFailed')
    case 'ssh_host_key_changed': return t('terminal.sshHostKeyChanged')
    default: return fallback || t('terminal.sshSessionFailed')
  }
}

async function openImport() {
  importError.value = ''
  importBusy.value = true
  importOpen.value = true
  try {
    const res = await apiGet<{ items: ImportItem[]; path?: string }>('/api/ssh-connections/import-preview')
    importItems.value = res.items ?? []
    importPath.value = res.path ?? ''
    const pick: Record<number, boolean> = {}
    importItems.value.forEach((_, i) => { pick[i] = false })
    importPick.value = pick
  } catch (e) {
    importError.value = e instanceof Error ? e.message : String(e)
  } finally {
    importBusy.value = false
  }
}

function closeImport() {
  if (importBusy.value) return
  importOpen.value = false
}

async function confirmImport() {
  if (importBusy.value) return
  const items = importItems.value.filter((_, i) => importPick.value[i])
  if (items.length === 0) return
  importBusy.value = true
  try {
    const res = await apiPost<{ ok: boolean; imported: number; skipped: number }>('/api/ssh-connections/import', { items })
    importOpen.value = false
    await load()
    toast.show(t('settings.items.sshConnImported', { imported: res.imported, skipped: res.skipped }), { icon: 'info', type: 'info' })
  } catch (e) {
    importError.value = e instanceof Error ? e.message : String(e)
  } finally {
    importBusy.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.sshconn-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  /* Card-body / drawer inset: 16dp on the sides (settingsCardInset.css.test.ts
     requires --space-7 for every cardBody root; the drawer body has no padding
     of its own either). */
  padding: var(--space-4) var(--space-7);
}

.sshconn-hint {
  margin: 0;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: 1.5;
}

.sshconn-toolbar {
  display: flex;
  gap: var(--space-2);
}

.sshconn-btn {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  padding: var(--space-2) var(--space-4);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.sshconn-btn:disabled { opacity: .5; cursor: not-allowed; }
.sshconn-btn--primary {
  background: var(--accent-color);
  border-color: var(--accent-color);
  color: #fff;
}

.sshconn-empty {
  padding: var(--space-6) var(--space-4);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.sshconn-error {
  color: #e53e3e;
  font-size: var(--font-size-sm);
}

.sshconn-list {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.sshconn-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border-color);
}
.sshconn-row:last-child { border-bottom: 0; }

.sshconn-row-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.sshconn-row-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.sshconn-row-target {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.sshconn-row-tags {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  margin-top: 2px;
}

.sshconn-tag {
  font-size: var(--font-size-2xs);
  padding: 1px 6px;
  border-radius: var(--radius-full);
  background: var(--bg-tertiary, rgba(0, 0, 0, 0.06));
  color: var(--text-secondary);
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sshconn-tag--ok {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}

.sshconn-row-actions {
  display: flex;
  gap: 2px;
  flex-shrink: 0;
}

.sshconn-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
.sshconn-icon-btn:hover { background: var(--bg-tertiary, rgba(0, 0, 0, 0.06)); }
.sshconn-icon-btn:disabled { opacity: .4; cursor: not-allowed; }
.sshconn-icon-btn--danger:hover { color: #e53e3e; }

.sshconn-row-result {
  flex-basis: 100%;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}
.sshconn-row-result--err { color: #e53e3e; }

.sshconn-form {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
}
.sshconn-form-row { display: flex; gap: var(--space-3); align-items: flex-start; }
.sshconn-grow { flex: 1; min-width: 0; }
.sshconn-port { width: 96px; flex: none; }
.sshconn-keyarea { font-family: var(--font-mono); font-size: var(--font-size-xs); resize: vertical; }
.sshconn-form-hint { font-size: var(--font-size-xs); color: var(--text-muted); }
.sshconn-auth-toggle { display: flex; gap: var(--space-2); }
.sshconn-auth-btn {
  flex: 1;
  height: 34px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.sshconn-auth-btn.active {
  border-color: var(--accent-color);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}

.sshconn-import { padding: var(--space-4); display: flex; flex-direction: column; gap: var(--space-3); }
.sshconn-import-hint { margin: 0; font-size: var(--font-size-sm); color: var(--text-secondary); line-height: 1.5; }
.sshconn-import-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-2); }
.sshconn-import-row { display: flex; flex-direction: column; gap: 2px; padding: var(--space-2) 0; border-bottom: 1px solid var(--border-color); }
.sshconn-import-label { display: flex; gap: var(--space-2); align-items: center; cursor: pointer; }
.sshconn-import-name { font-size: var(--font-size-md); color: var(--text-primary); }
.sshconn-import-meta { font-family: var(--font-mono); font-size: var(--font-size-xs); color: var(--text-secondary); }
.sshconn-import-loading { display: flex; gap: var(--space-2); align-items: center; font-size: var(--font-size-sm); color: var(--text-muted); }
</style>
