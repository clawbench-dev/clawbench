<template>
  <ModalDialog
    :open="open"
    :title="t('serverSwitch.title')"
    :z-index="2500"
    size="narrow"
    @close="$emit('close')"
  >
    <div class="server-switch">
      <p class="server-switch__lead">{{ managing ? t('serverSwitch.manageLead') : t('serverSwitch.lead') }}</p>

      <div v-if="loading" class="server-switch__hint">{{ t('common.loading') }}</div>

      <!-- Managing lives inside this dialog. The shell's login page does the
           same job, but leaving the app for another page just to change a name
           or an address is a detour for something this list already owns. -->
      <div v-else-if="managing" class="server-switch__manage">
        <div v-if="savedRows.length === 0" class="server-switch__hint">{{ t('serverSwitch.empty') }}</div>
        <!-- Editing expands the row itself instead of drawing a second card
             under it: two stacked cards read as two servers, and the user has
             to work out which one the fields belong to. -->
        <template v-for="srv in savedRows" :key="srv.url">
          <form
            v-if="editingUrl === srv.url"
            class="server-switch__row server-switch__row--manage is-editing"
            @submit.prevent="saveEdit"
          >
            <span class="server-switch__body">
              <input
                ref="editNameRef"
                v-model="editName"
                class="server-switch__input"
                type="text"
                :placeholder="t('login.serverNamePlaceholder')"
                maxlength="40"
                autocomplete="off"
                :disabled="busy"
              />
              <input
                v-model="editUrl"
                class="server-switch__input"
                type="text"
                :placeholder="t('login.serverUrlPlaceholder')"
                autocorrect="off"
                autocapitalize="none"
                spellcheck="false"
                inputmode="url"
                autocomplete="off"
                :disabled="busy"
              />
              <input
                v-model="editPassword"
                class="server-switch__input"
                type="password"
                :placeholder="t('serverSwitch.keepPassword')"
                autocomplete="off"
                :disabled="busy"
              />
              <span class="server-switch__editor-actions">
                <button class="fbtn" type="button" :disabled="busy" @click="cancelEdit">{{ t('common.cancel') }}</button>
                <button class="fbtn fbtn-primary" type="submit" :disabled="busy">{{ t('common.save') }}</button>
              </span>
            </span>
          </form>

          <div v-else class="server-switch__row server-switch__row--manage">
            <span class="server-switch__body">
              <span v-if="srv.name" class="server-switch__name">{{ srv.name }}</span>
              <span class="server-switch__address">
                <span class="server-switch__url" :class="{ 'is-primary': !srv.name }">{{ srv.url }}</span>
              </span>
            </span>
            <button
              type="button"
              class="server-switch__action"
              :title="t('common.edit')"
              :aria-label="t('common.edit')"
              :disabled="busy"
              @click="startEdit(srv)"
            >
              <Pencil :size="14" />
            </button>
            <button
              type="button"
              class="server-switch__action is-danger"
              :title="t('common.delete')"
              :aria-label="t('common.delete')"
              :disabled="busy"
              @click="removeRow(srv)"
            >
              <Trash2 :size="14" />
            </button>
          </div>
        </template>

        <form
          v-if="adding"
          class="server-switch__row server-switch__row--manage is-editing"
          @submit.prevent="saveAdd"
        >
          <span class="server-switch__body">
            <span class="server-switch__row-title">{{ t('serverSwitch.addServer') }}</span>
            <input
              ref="addNameRef"
              v-model="addName"
              class="server-switch__input"
              type="text"
              :placeholder="t('login.serverNamePlaceholder')"
              maxlength="40"
              autocomplete="off"
              :disabled="busy"
            />
            <input
              v-model="addUrl"
              class="server-switch__input"
              type="text"
              :placeholder="t('login.serverUrlPlaceholder')"
              autocorrect="off"
              autocapitalize="none"
              spellcheck="false"
              inputmode="url"
              autocomplete="off"
              :disabled="busy"
            />
            <input
              v-model="addPassword"
              class="server-switch__input"
              type="password"
              :placeholder="t('login.serverPasswordPlaceholder')"
              autocomplete="off"
              :disabled="busy"
            />
            <span class="server-switch__editor-actions">
              <button class="fbtn" type="button" :disabled="busy" @click="cancelEdit">{{ t('common.cancel') }}</button>
              <button class="fbtn fbtn-primary" type="submit" :disabled="busy || !addUrl">{{ t('common.save') }}</button>
            </span>
          </span>
        </form>
        <button v-else type="button" class="server-switch__add" :disabled="busy" @click="startAdd">
          <Plus :size="14" />
          <span>{{ t('serverSwitch.addServer') }}</span>
        </button>
      </div>

      <div v-else-if="rows.length === 0" class="server-switch__hint">{{ t('serverSwitch.empty') }}</div>
      <div v-else class="server-switch__sections">
        <!-- The server this build ships with gets its own section, exactly as on
             the login page: it is not a saved server (the shell starts and stops
             it, and it cannot be renamed or deleted), so it must not read as one
             more row of the same list. -->
        <section v-if="embeddedRow" class="server-switch__section server-switch__section--embedded">
          <div class="server-switch__section-title">{{ t('serverSwitch.thisDeviceSection') }}</div>
          <!-- Rows are clickable blocks rather than <button>s: a button cannot
               hold selectable text, and the address has to be copyable by
               hand as well as by the copy button. -->
          <div
            role="button"
            tabindex="0"
            class="server-switch__row server-switch__row--embedded"
            :class="{ 'is-current': embeddedRow.url === currentUrl, 'is-pending': embeddedRow.url === pendingUrl }"
            :aria-current="embeddedRow.url === currentUrl ? 'true' : undefined"
            :aria-disabled="switching ? 'true' : undefined"
            :title="embeddedRow.url"
            @click="onRowClick(embeddedRow)"
            @keydown.enter.prevent="selectServer(embeddedRow)"
            @keydown.space.prevent="selectServer(embeddedRow)"
          >
            <span class="server-switch__icon">
              <MonitorSmartphone :size="16" />
            </span>
            <span class="server-switch__body">
              <span class="server-switch__name">{{ t('serverSwitch.thisDevice') }}</span>
              <span class="server-switch__address" @click.stop>
                <span class="server-switch__url">{{ embeddedRow.url }}</span>
                <button
                  type="button"
                  class="server-switch__copy"
                  :title="t('serverSwitch.copyAddress')"
                  :aria-label="t('serverSwitch.copyAddress')"
                  @click.stop="copyAddress(embeddedRow.url)"
                >
                  <Copy :size="12" />
                </button>
              </span>
            </span>
            <span v-if="embeddedRow.url === currentUrl" class="server-switch__current">
              {{ t('serverSwitch.current') }}
            </span>
            <span
              v-else
              class="server-switch__status"
              :class="{ 'is-stopped': !embeddedRow.running }"
            >
              <span class="server-switch__dot" aria-hidden="true" />
              {{ embeddedRow.running ? t('serverSwitch.running') : t('serverSwitch.stopped') }}
            </span>
          </div>
        </section>

        <section v-if="savedRows.length" class="server-switch__section">
          <hr v-if="embeddedRow" class="server-switch__divider" />
          <div class="server-switch__section-title">{{ t('serverSwitch.savedServers') }}</div>
          <div class="server-switch__list">
            <div
              v-for="srv in savedRows"
              :key="srv.url"
              role="button"
              tabindex="0"
              class="server-switch__row"
              :class="{ 'is-current': srv.url === currentUrl, 'is-pending': srv.url === pendingUrl }"
              :aria-current="srv.url === currentUrl ? 'true' : undefined"
              :aria-disabled="switching ? 'true' : undefined"
              :title="srv.url"
              @click="onRowClick(srv)"
              @keydown.enter.prevent="selectServer(srv)"
              @keydown.space.prevent="selectServer(srv)"
            >
              <span class="server-switch__icon">
                <Server :size="16" />
              </span>
              <span class="server-switch__body">
                <span v-if="srv.name" class="server-switch__name">{{ srv.name }}</span>
                <!-- The address is always drawn, named or not: it is the thing
                     the user came here to copy. The line swallows its own
                     clicks so aiming at the text never switches servers. -->
                <span class="server-switch__address" @click.stop>
                  <span class="server-switch__url" :class="{ 'is-primary': !srv.name }">{{ srv.url }}</span>
                  <button
                    type="button"
                    class="server-switch__copy"
                    :title="t('serverSwitch.copyAddress')"
                    :aria-label="t('serverSwitch.copyAddress')"
                    @click.stop="copyAddress(srv.url)"
                  >
                    <Copy :size="12" />
                  </button>
                </span>
              </span>
              <span v-if="srv.url === currentUrl" class="server-switch__current">
                {{ t('serverSwitch.current') }}
              </span>
              <ChevronRight v-else :size="15" class="server-switch__chevron" />
            </div>
          </div>
        </section>
      </div>

      <form v-if="!managing && pendingUrl" class="server-switch__password" @submit.prevent="confirmPassword">
        <div class="server-switch__password-head">
          {{ t('serverSwitch.passwordFor', { name: pendingLabel }) }}
        </div>
        <div class="server-switch__password-row">
          <input
            ref="passwordRef"
            v-model="password"
            class="server-switch__password-input"
            type="password"
            :placeholder="t('login.passwordPlaceholder')"
            autocomplete="current-password"
            :disabled="switching"
          />
          <button class="fbtn fbtn-primary server-switch__connect" type="submit" :disabled="!password || switching">
            {{ t('serverSwitch.connect') }}
          </button>
        </div>
      </form>

      <div v-if="error" class="server-switch__error">{{ error }}</div>
    </div>

    <template #footer>
      <template v-if="managing">
        <button class="fbtn fbtn-primary server-switch__done" type="button" @click="finishManage">
          {{ t('common.done') }}
        </button>
      </template>
      <template v-else>
        <button class="fbtn fbtn-danger server-switch__logout" type="button" @click="$emit('logout')">
          <LogOut :size="14" />
          <span>{{ t('login.logout') }}</span>
        </button>
        <button class="fbtn server-switch__configure" type="button" @click="startManage">
          <Settings :size="14" />
          <span>{{ t('serverSwitch.configure') }}</span>
        </button>
        <button class="fbtn" type="button" @click="$emit('close')">{{ t('common.cancel') }}</button>
      </template>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, Copy, LogOut, MonitorSmartphone, Pencil, Plus, Server, Settings, Trash2 } from 'lucide-vue-next'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { useServerList, findNameConflict, type ServerEntry } from '@/composables/useServerList'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { getNative } from '@/utils/clawbenchNative'
import { copyText } from '@/utils/clipboard'
import { normalizeServerUrl } from '@/utils/url'
import { appLog } from '@/utils/appLog'

const props = defineProps<{
  open: boolean
  /**
   * Open straight on the manage screen (rename / change address / add / delete)
   * instead of the switch list. Set by 设置 › 关于 › 服务器配置, where the user
   * came to configure a server, not to switch to one.
   */
  manageOnOpen?: boolean
}>()

defineEmits<{
  close: []
  logout: []
}>()

const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const { servers, load, save, remove, getLabel } = useServerList()

/**
 * The server this build ships with (desktop "integrated" builds), or null.
 *
 * It is not a saved server: the shell starts and stops it, and it cannot be
 * renamed or deleted. Kept in a section of its own above the user's list so
 * "go back to this machine" does not require leaving the app for the login
 * page, without it reading as one more saved entry.
 */
interface EmbeddedServer {
  url: string
  password: string
  running: boolean
}

type ServerRow = ServerEntry & { embedded?: boolean; running?: boolean }

const embedded = ref<EmbeddedServer | null>(null)

const embeddedRow = computed<ServerRow | null>(() => {
  if (!embedded.value) return null
  return {
    url: embedded.value.url,
    password: embedded.value.password,
    name: t('serverSwitch.thisDevice'),
    embedded: true,
    running: embedded.value.running,
  }
})

const savedRows = computed<ServerRow[]>(() => servers.value)

const rows = computed<ServerRow[]>(() => {
  const list: ServerRow[] = []
  if (embeddedRow.value) list.push(embeddedRow.value)
  list.push(...savedRows.value)
  return list
})

const loading = ref(false)
const switching = ref(false)
const error = ref('')
const pendingUrl = ref('')
const password = ref('')
const passwordRef = ref<HTMLInputElement | null>(null)
const currentUrl = window.location.origin

// ── Managing the saved list (rename / change password / add / delete) ──
// Everything here goes through useServerList(), so it works in the shells and
// in a plain browser alike — no native page needed.
const managing = ref(false)
const busy = ref(false)
const editingUrl = ref('')
const editName = ref('')
const editUrl = ref('')
const editPassword = ref('')
const editNameRef = ref<HTMLInputElement | HTMLInputElement[] | null>(null)
const adding = ref(false)
const addName = ref('')
const addUrl = ref('')
const addPassword = ref('')
const addNameRef = ref<HTMLInputElement | HTMLInputElement[] | null>(null)

const pendingLabel = computed(() => {
  const entry = rows.value.find(s => s.url === pendingUrl.value)
  return entry ? getLabel(entry) : pendingUrl.value
})

async function loadEmbedded() {
  const native = getNative()
  if (!native?.getEmbeddedServer) return null
  try {
    const json = await native.getEmbeddedServer()
    const info = JSON.parse(json)
    if (!info || typeof info.url !== 'string' || !info.url) return null
    return { url: info.url, password: info.password || '', running: info.running === true }
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to read the built-in server', err)
    return null
  }
}

async function refresh() {
  loading.value = true
  error.value = ''
  try {
    await load()
    embedded.value = await loadEmbedded()
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to load server list', err)
    error.value = t('serverSwitch.loadFailed')
  } finally {
    loading.value = false
  }
}

watch(() => props.open, (open) => {
  if (!open) return
  pendingUrl.value = ''
  password.value = ''
  switching.value = false
  managing.value = props.manageOnOpen === true
  resetEditor()
  void refresh()
}, { immediate: true })

function selectServer(srv: ServerRow) {
  if (switching.value || srv.url === currentUrl) return
  error.value = ''
  // The built-in server is started by the shell on demand, and its credential
  // is filled in there; an empty saved password is not a question for the user.
  if (srv.password || srv.embedded) {
    void connect(srv.url, srv.password || '')
    return
  }
  pendingUrl.value = srv.url
  password.value = ''
  void nextTick(() => passwordRef.value?.focus())
}

/**
 * A click on the row, where a drag that selected the address also ends in a
 * click. Switching servers there would throw away the selection the user just
 * made, so a live selection wins over the click.
 */
function onRowClick(srv: ServerRow) {
  const selection = window.getSelection?.()
  if (selection && !selection.isCollapsed && selection.toString().trim()) return
  selectServer(srv)
}

function copyAddress(url: string) {
  copyText(
    url,
    () => toast.show(t('common.copied'), { icon: 'copy', type: 'success', duration: 1500 }),
    () => {
      appLog.w('ServerSwitchDialog', 'Failed to copy the server address', { url })
      toast.show(t('serverSwitch.copyFailed'), { icon: 'warning', type: 'error' })
    },
  )
}

function startManage() {
  error.value = ''
  resetEditor()
  managing.value = true
}

/** Back to the switch list. Edits were already saved one by one. */
function finishManage() {
  error.value = ''
  resetEditor()
  managing.value = false
}

function resetEditor() {
  editingUrl.value = ''
  editName.value = ''
  editUrl.value = ''
  editPassword.value = ''
  adding.value = false
  addName.value = ''
  addUrl.value = ''
  addPassword.value = ''
}

function cancelEdit() {
  error.value = ''
  resetEditor()
}

function startEdit(srv: ServerEntry) {
  error.value = ''
  adding.value = false
  editingUrl.value = srv.url
  editName.value = srv.name || ''
  editUrl.value = srv.url
  editPassword.value = ''
  void nextTick(() => focusFirstInput(editNameRef.value))
}

function startAdd() {
  error.value = ''
  editingUrl.value = ''
  adding.value = true
  addName.value = ''
  addUrl.value = ''
  addPassword.value = ''
  void nextTick(() => focusFirstInput(addNameRef.value))
}

/** Refs arrive as an array for a ref inside a v-for; only one editor is open. */
function focusFirstInput(el: HTMLInputElement | HTMLInputElement[] | null) {
  const first = Array.isArray(el) ? el[0] : el
  first?.focus()
}

/**
 * Save a rename and/or a new password for one entry.
 *
 * A blank password field keeps the stored credential: the native saver always
 * writes whatever password it is handed, so an empty one would silently wipe a
 * working password just because the user came to change the name.
 */
/**
 * Save an edited entry: display name, address and/or password.
 *
 * The address is the entry's identity, so a changed one is a re-key rather than
 * an in-place write: the new entry is written first (carrying the name and
 * credential over), then the old address is dropped. Writing first means a failed
 * write leaves the original entry intact instead of stranding the user with
 * neither.
 *
 * When the entry being changed is the server this window is connected to, the
 * shell's active pointer has to move with it — otherwise every later launch
 * dials the address the user just told it to stop using. Connecting does that
 * in every host, and lands the app on the new address.
 *
 * A blank password field keeps the stored credential: the native saver always
 * writes whatever password it is handed, so an empty one would silently wipe a
 * working password just because the user came to change the name.
 */
async function saveEdit() {
  const srv = servers.value.find(s => s.url === editingUrl.value)
  if (!srv) return
  error.value = ''
  const name = editName.value.trim()
  if (findNameConflict(servers.value, name, srv.url)) {
    error.value = t('login.duplicateServerName')
    return
  }
  const nextUrl = normalizeServerUrl(editUrl.value)
  if (!nextUrl) {
    error.value = t('login.invalidServerAddress')
    return
  }
  const addressChanged = nextUrl !== srv.url
  if (addressChanged && servers.value.some(s => s.url === nextUrl && s.url !== srv.url)) {
    error.value = t('serverSwitch.addressExists')
    return
  }
  const pwd = editPassword.value || srv.password
  busy.value = true
  try {
    await save(nextUrl, pwd, name)
    if (addressChanged) await remove(srv.url)
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to save server settings', { url: srv.url, nextUrl, err })
    error.value = t('serverSwitch.saveFailed')
    return
  } finally {
    busy.value = false
  }
  resetEditor()
  if (addressChanged && srv.url === currentUrl) await connect(nextUrl, pwd)
}

async function saveAdd() {
  error.value = ''
  const name = addName.value.trim()
  if (findNameConflict(servers.value, name)) {
    error.value = t('login.duplicateServerName')
    return
  }
  const url = normalizeServerUrl(addUrl.value)
  if (!url) {
    error.value = t('login.invalidServerAddress')
    return
  }
  if (servers.value.some(s => s.url === url)) {
    error.value = t('serverSwitch.addressExists')
    return
  }
  busy.value = true
  try {
    await save(url, addPassword.value, name)
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to add a server', { url, err })
    error.value = t('serverSwitch.saveFailed')
    return
  } finally {
    busy.value = false
  }
  resetEditor()
}

async function removeRow(srv: ServerEntry) {
  const label = getLabel(srv)
  if (!await dialog.confirm(t('serverSwitch.deleteConfirm', { name: label }), { dangerous: true })) return
  busy.value = true
  error.value = ''
  try {
    await remove(srv.url)
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to remove a server', { url: srv.url, err })
    error.value = t('serverSwitch.deleteFailed')
    return
  } finally {
    busy.value = false
  }
  if (editingUrl.value === srv.url) resetEditor()
}

async function connect(url: string, pwd: string) {
  switching.value = true
  error.value = ''
  try {
    const native = getNative()
    if (native?.connectToServer) {
      await native.connectToServer(url, pwd)
      return
    }
    window.location.href = url + '/login'
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to switch server', { url, err })
    error.value = t('serverSwitch.switchFailed')
    switching.value = false
  }
}

async function confirmPassword() {
  const url = pendingUrl.value
  if (!url || !password.value) return
  const entry = rows.value.find(s => s.url === url)
  try {
    await save(url, password.value, entry?.name)
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to save server password', { url, err })
    error.value = t('serverSwitch.saveFailed')
    return
  }
  pendingUrl.value = ''
  await connect(url, password.value)
}
</script>

<style scoped>
.server-switch {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  width: 100%;
  padding: var(--space-6) var(--space-7);
  box-sizing: border-box;
}

.server-switch__lead {
  margin: 0;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: 1.5;
}

.server-switch__hint {
  padding: var(--space-8) 0;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  text-align: center;
}

.server-switch__sections {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  min-width: 0;
}

.server-switch__section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
}

.server-switch__section-title {
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  letter-spacing: 0.02em;
}

.server-switch__divider {
  width: 100%;
  margin: 0;
  border: none;
  border-top: 1px solid var(--border-color);
}

/* ── Managing the saved list ── */
.server-switch__manage {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
  max-height: min(calc(420 * var(--dp)), 60vh);
  overflow-y: auto;
}

.server-switch__action {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  transition: color var(--duration-base) ease, background var(--duration-base) ease;
}

@media (hover: hover) {
  .server-switch__action:hover {
    color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  }

  .server-switch__action.is-danger:hover {
    color: var(--color-red, #ef4444);
    background: color-mix(in srgb, var(--color-red, #ef4444) 12%, transparent);
  }
}

.server-switch__action:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.server-switch__input {
  width: 100%;
  height: calc(32 * var(--dp));
  padding: 0 var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
  box-sizing: border-box;
  transition: border-color var(--duration-base) ease, box-shadow var(--duration-base) ease;
}

.server-switch__input:focus {
  outline: none;
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(2 * var(--dp)) color-mix(in srgb, var(--accent-color) 18%, transparent);
}

.server-switch__editor-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-4);
}

.server-switch__add {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  height: calc(32 * var(--dp));
  border: 1px dashed color-mix(in srgb, var(--accent-color) 40%, var(--border-color));
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  transition: background var(--duration-base) ease, border-color var(--duration-base) ease;
}

@media (hover: hover) {
  .server-switch__add:hover {
    background: color-mix(in srgb, var(--accent-color) 8%, transparent);
    border-color: var(--accent-color);
  }
}

.server-switch__add:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.server-switch__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  max-height: min(calc(340 * var(--dp)), 50vh);
  overflow-y: auto;
}

.server-switch__row {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  width: 100%;
  padding: calc(10 * var(--dp)) var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-tertiary);
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
  box-sizing: border-box;
  transition:
    background var(--duration-base) ease,
    border-color var(--duration-base) ease,
    box-shadow var(--duration-base) ease,
    transform var(--duration-base) ease;
}

.server-switch__row:focus-visible {
  outline: calc(2 * var(--dp)) solid var(--accent-color);
  outline-offset: calc(1 * var(--dp));
}

/* The built-in server reads as a different kind of thing from the saved rows:
   it is owned by the app, not entered by the user. */
.server-switch__row--embedded {
  border-color: color-mix(in srgb, var(--accent-color) 30%, var(--border-color));
  background: color-mix(in srgb, var(--accent-color) 6%, var(--bg-tertiary));
}

.server-switch__row.is-current {
  border-color: color-mix(in srgb, var(--accent-color) 50%, transparent);
  background: color-mix(in srgb, var(--accent-color) 7%, var(--bg-tertiary));
  box-shadow: inset calc(2 * var(--dp)) 0 0 var(--accent-color);
  cursor: default;
}

.server-switch__row.is-pending {
  border-color: var(--accent-color);
}

@media (hover: hover) {
  .server-switch__row:not(.is-current):hover {
    border-color: color-mix(in srgb, var(--accent-color) 38%, var(--border-color));
    background: color-mix(in srgb, var(--accent-color) 5%, var(--bg-tertiary));
    box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.08);
    transform: translateY(calc(-1 * var(--dp)));
  }

  .server-switch__row:not(.is-current):hover .server-switch__chevron {
    color: var(--accent-color);
    transform: translateX(calc(2 * var(--dp)));
  }
}

/* A manage row is not clickable: the two icon buttons at its end are the only
   targets, so it keeps the list look without promising a switch. */
.server-switch__row--manage {
  gap: var(--space-4);
  padding: calc(8 * var(--dp)) var(--space-5);
  cursor: default;
}

/* The manage row hovers like the plain one: nothing. The :hover rule above the
   manage block would otherwise lift it like a switchable row. */
@media (hover: hover) {
  .server-switch__row--manage:not(.is-current):hover {
    border-color: var(--border-color);
    background: var(--bg-tertiary);
    box-shadow: none;
    transform: none;
  }
}

/* A row being edited keeps its card and grows its fields in place: the fields
   belong to THIS server, so a second card under it would read as another one. */
.server-switch__row--manage.is-editing {
  align-items: stretch;
  gap: var(--space-4);
  border-color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 5%, var(--bg-tertiary));
}

.server-switch__row--manage.is-editing .server-switch__body {
  gap: var(--space-4);
}

.server-switch__row-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}

.server-switch__row:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

/* The disabled state, kept explicit: this is a clickable block, not a
   <button>, so the host's own disabled handling does not apply to it. */
.server-switch__row[aria-disabled='true'] {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.server-switch__icon {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: calc(32 * var(--dp));
  height: calc(32 * var(--dp));
  border-radius: calc(9 * var(--dp));
  background: color-mix(in srgb, var(--accent-color) 13%, transparent);
  color: var(--accent-color);
}

.server-switch__body {
  display: flex;
  flex-direction: column;
  gap: calc(2 * var(--dp));
  min-width: 0;
  flex: 1;
}

.server-switch__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The address has to be draggable-selectable by hand — the whole reason the
   row stopped being a <button>. */
.server-switch__address {
  display: flex;
  align-items: center;
  gap: calc(4 * var(--dp));
  min-width: 0;
}

.server-switch__url {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  user-select: text;
  cursor: text;
}

/* A row with no name has only the address line, so it takes the name's weight
   instead of reading as a subtitle. */
.server-switch__url.is-primary {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.server-switch__copy {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  transition: color var(--duration-base) ease, background var(--duration-base) ease;
}

@media (hover: hover) {
  .server-switch__copy:hover {
    color: var(--accent-color);
    background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  }
}

.server-switch__current {
  flex-shrink: 0;
  padding: calc(2 * var(--dp)) var(--space-4);
  border-radius: var(--radius-full);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
}

/* The built-in server's state, where a saved row shows its chevron: it looks
   the same whether it is up or down, so the answer has to be stated. */
.server-switch__status {
  display: inline-flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  color: var(--accent-color);
  white-space: nowrap;
}

.server-switch__dot {
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: 50%;
  background: currentColor;
}

.server-switch__status.is-stopped {
  color: var(--text-secondary);
  opacity: 0.8;
}

.server-switch__chevron {
  flex-shrink: 0;
  color: var(--text-secondary);
  opacity: 0.6;
  transition: color var(--duration-base) ease, transform var(--duration-base) ease;
}

.server-switch__password {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5);
  border: 1px solid color-mix(in srgb, var(--accent-color) 26%, var(--border-color));
  border-radius: var(--radius-md);
  background: var(--bg-tertiary);
}

.server-switch__password-head {
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}

.server-switch__password-row {
  display: flex;
  gap: var(--space-4);
}

.server-switch__password-input {
  flex: 1;
  min-width: 0;
  height: calc(32 * var(--dp));
  padding: 0 var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
  box-sizing: border-box;
  transition: border-color var(--duration-base) ease, box-shadow var(--duration-base) ease;
}

.server-switch__password-input:focus {
  outline: none;
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(2 * var(--dp)) color-mix(in srgb, var(--accent-color) 18%, transparent);
}

.server-switch__connect {
  flex-shrink: 0;
  height: calc(32 * var(--dp));
}

.server-switch__error {
  padding: var(--space-3) var(--space-5);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--color-red, #ef4444) 10%, transparent);
  color: var(--color-red, #ef4444);
  font-size: var(--font-size-sm);
}

.server-switch__logout {
  margin-right: auto;
}
</style>
