<template>
  <ModalDialog
    :open="open"
    :title="t('serverSwitch.title')"
    :z-index="2500"
    size="narrow"
    @close="$emit('close')"
  >
    <div class="server-switch">
      <p class="server-switch__lead">{{ t('serverSwitch.lead') }}</p>

      <div v-if="loading" class="server-switch__hint">{{ t('common.loading') }}</div>

      <div v-else-if="rows.length === 0" class="server-switch__hint">{{ t('serverSwitch.empty') }}</div>
      <div v-else class="server-switch__sections">
        <!-- The server this build ships with gets its own section, exactly as on
             the login page: it is not a saved server (the shell starts and stops
             it, and it cannot be renamed or deleted), so it must not read as one
             more row of the same list. -->
        <section v-if="embeddedRow" class="server-switch__section server-switch__section--embedded">
          <div class="server-switch__section-title">{{ t('serverSwitch.thisDeviceSection') }}</div>
          <div
            role="button"
            tabindex="0"
            class="server-switch__row server-switch__row--embedded"
            :class="{ 'is-current': embeddedRow.url === currentUrl, 'is-pending': embeddedRow.url === pendingUrl }"
            :aria-current="embeddedRow.url === currentUrl ? 'true' : undefined"
            :aria-disabled="switching ? 'true' : undefined"
            :title="embeddedRow.url"
            @click="selectServer(embeddedRow)"
            @keydown.enter.prevent="selectServer(embeddedRow)"
            @keydown.space.prevent="selectServer(embeddedRow)"
          >
            <span class="server-switch__icon">
              <MonitorSmartphone :size="16" />
            </span>
            <span class="server-switch__body">
              <span class="server-switch__name">
                <span
                  class="server-switch__online"
                  :class="onlineClass(embeddedRow.url)"
                  :title="onlineLabel(embeddedRow.url)"
                  :aria-label="onlineLabel(embeddedRow.url)"
                />
                <span class="server-switch__name-text">{{ t('serverSwitch.thisDevice') }}</span>
                <span class="server-switch__badge">{{ t('serverSwitch.embeddedBadge') }}</span>
              </span>
              <span class="server-switch__address">
                <span class="server-switch__url">{{ embeddedRow.url }}</span>
              </span>
            </span>
            <span v-if="embeddedRow.url === currentUrl" class="server-switch__current">
              {{ t('serverSwitch.current') }}
            </span>
            <button
              type="button"
              class="server-switch__action"
              :title="t('serverSwitch.copyAddress')"
              :aria-label="t('serverSwitch.copyAddress')"
              @click.stop="copyAddress(embeddedRow.url)"
            >
              <Copy :size="14" />
            </button>
            <!-- Start / restart exist only for the built-in server: it is the
                 one server this shell owns and can bring back or cycle. -->
            <button
              type="button"
              class="fbtn server-switch__power"
              :disabled="busy || embeddedBusy || switching"
              @click.stop="powerEmbedded"
            >
              <RotateCw v-if="embeddedRunning" :size="13" />
              <Play v-else :size="13" />
              <span>{{ embeddedRunning ? t('serverSwitch.restart') : t('serverSwitch.start') }}</span>
            </button>
          </div>
        </section>

        <section v-if="savedRows.length || adding" class="server-switch__section">
          <hr v-if="embeddedRow" class="server-switch__divider" />
          <div class="server-switch__section-title">{{ t('serverSwitch.savedServers') }}</div>
          <div class="server-switch__list">
            <template v-for="srv in savedRows" :key="srv.url">
              <!-- Editing expands the row itself instead of drawing a second card
                   under it: two stacked cards read as two servers. -->
              <form
                v-if="editingUrl === srv.url"
                class="server-switch__row is-editing"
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
                    <button class="fbtn" type="button" :disabled="busy" @click="saveAndConnect">{{ t('serverSwitch.connect') }}</button>
                    <button class="fbtn fbtn-primary" type="submit" :disabled="busy">{{ t('common.save') }}</button>
                  </span>
                </span>
              </form>

              <!-- An entry without a stored password asks for it in place: the
                   row being connected is the row being asked about. -->
              <form
                v-else-if="pendingUrl === srv.url"
                class="server-switch__row is-editing server-switch__row--auth"
                @submit.prevent="confirmPassword"
              >
                <span class="server-switch__body">
                  <span class="server-switch__row-title">{{ t('serverSwitch.passwordFor', { name: srv.name || srv.url }) }}</span>
                  <span class="server-switch__password-row">
                    <input
                      ref="passwordRef"
                      v-model="password"
                      class="server-switch__input server-switch__password-input"
                      type="password"
                      :placeholder="t('login.passwordPlaceholder')"
                      autocomplete="current-password"
                      :disabled="switching"
                    />
                    <button class="fbtn" type="button" :disabled="switching" @click="cancelPassword">{{ t('common.cancel') }}</button>
                    <button class="fbtn fbtn-primary server-switch__connect" type="submit" :disabled="!password || switching">
                      {{ t('serverSwitch.connect') }}
                    </button>
                  </span>
                </span>
              </form>

              <div
                v-else
                role="button"
                tabindex="0"
                class="server-switch__row"
                :class="{ 'is-current': srv.url === currentUrl, 'is-pending': srv.url === pendingUrl }"
                :aria-current="srv.url === currentUrl ? 'true' : undefined"
                :aria-disabled="switching ? 'true' : undefined"
                :title="srv.url"
                @click="selectServer(srv)"
                @keydown.enter.prevent="selectServer(srv)"
                @keydown.space.prevent="selectServer(srv)"
              >
                <span class="server-switch__icon">
                  <Server :size="16" />
                </span>
                <span class="server-switch__body">
                  <!-- The online dot sits right in front of the name (or the
                       address, for an unnamed entry): the state belongs to this
                       server and reads with its text, not as a row action. -->
                  <span v-if="srv.name" class="server-switch__name">
                    <span
                      class="server-switch__online"
                      :class="onlineClass(srv.url)"
                      :title="onlineLabel(srv.url)"
                      :aria-label="onlineLabel(srv.url)"
                    />
                    <span class="server-switch__name-text">{{ srv.name }}</span>
                  </span>
                  <!-- The address is always drawn, named or not. It is plain
                       text: the copy button beside the edit pencil is the copy
                       path, and a click anywhere else on the row switches. -->
                  <span class="server-switch__address">
                    <span
                      v-if="!srv.name"
                      class="server-switch__online"
                      :class="onlineClass(srv.url)"
                      :title="onlineLabel(srv.url)"
                      :aria-label="onlineLabel(srv.url)"
                    />
                    <span class="server-switch__url" :class="{ 'is-primary': !srv.name }">{{ srv.url }}</span>
                  </span>
                </span>
                <span v-if="srv.url === currentUrl" class="server-switch__current">
                  {{ t('serverSwitch.current') }}
                </span>
                <button
                  type="button"
                  class="server-switch__action server-switch__copy"
                  :title="t('serverSwitch.copyAddress')"
                  :aria-label="t('serverSwitch.copyAddress')"
                  @click.stop="copyAddress(srv.url)"
                >
                  <Copy :size="14" />
                </button>
                <button
                  type="button"
                  class="server-switch__action server-switch__action--edit"
                  :title="t('common.edit')"
                  :aria-label="t('common.edit')"
                  :disabled="busy"
                  @click.stop="startEdit(srv)"
                >
                  <Pencil :size="14" />
                </button>
                <button
                  type="button"
                  class="server-switch__action server-switch__action--delete is-danger"
                  :title="t('common.delete')"
                  :aria-label="t('common.delete')"
                  :disabled="busy"
                  @click.stop="removeRow(srv)"
                >
                  <Trash2 :size="14" />
                </button>
              </div>
            </template>
          </div>

          <form
            v-if="adding"
            class="server-switch__row is-editing"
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
        </section>
      </div>

      <div v-if="error" class="server-switch__error">{{ error }}</div>
    </div>

    <template #footer>
      <button class="fbtn fbtn--lg fbtn-danger server-switch__logout" type="button" @click="$emit('logout')">
        <LogOut :size="14" />
        <span>{{ t('login.logout') }}</span>
      </button>
      <button class="fbtn fbtn--lg" type="button" @click="$emit('close')">{{ t('common.cancel') }}</button>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Copy, LogOut, MonitorSmartphone, Pencil, Play, Plus, RotateCw, Server, Trash2 } from 'lucide-vue-next'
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

const embeddedRunning = computed(() => embedded.value?.running === true)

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

// ── Online status ──
// One dot per row: green = the server answers, red = it does not. The probe
// lives in the desktop main process when there is one (the page itself cannot
// read another origin, and self-signed HTTPS would fail); a plain browser falls
// back to a no-cors fetch, which can still tell "answers" from "does not".
const onlineMap = ref<Record<string, boolean>>({})
const probing = ref(false)
let probeSeq = 0

function onlineLabel(url: string): string {
  return onlineMap.value[url] ? t('serverSwitch.online') : t('serverSwitch.offline')
}

function onlineClass(url: string): string {
  if (!(url in onlineMap.value)) return 'is-unknown'
  return onlineMap.value[url] ? 'is-online' : 'is-offline'
}

async function probeOne(url: string): Promise<boolean> {
  const native = getNative()
  if (native?.probeServerOnline) {
    try {
      return (await native.probeServerOnline(url)) === true
    } catch {
      return false
    }
  }
  try {
    const ctrl = new AbortController()
    const timer = setTimeout(() => ctrl.abort(), 2500)
    await fetch(url + '/api/health', { mode: 'no-cors', cache: 'no-store', signal: ctrl.signal })
    clearTimeout(timer)
    return true
  } catch {
    return false
  }
}

async function probeAll() {
  const seq = ++probeSeq
  const urls = rows.value.map(s => s.url)
  if (urls.length === 0) return
  probing.value = true
  const results = await Promise.all(urls.map(async url => [url, await probeOne(url)] as const))
  if (seq !== probeSeq) return
  const next: Record<string, boolean> = {}
  for (const [url, ok] of results) next[url] = ok
  onlineMap.value = next
  probing.value = false
}

// ── Editing the saved list (rename / change address / password / add / delete) ──
// Everything here goes through useServerList(), so it works in the shells and
// in a plain browser alike — no native page needed.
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
const embeddedBusy = ref(false)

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
  void probeAll()
}

watch(() => props.open, (open) => {
  if (!open) return
  pendingUrl.value = ''
  password.value = ''
  switching.value = false
  onlineMap.value = {}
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
  error.value = ''
  resetEditor()
  pendingUrl.value = srv.url
  password.value = ''
  void nextTick(() => passwordRef.value?.focus())
}

/**
 * A click on the row: any spot that is not one of the row's buttons switches.
 * The old text-selection guard is gone with the selectable address line — the
 * address is copied by its button now, so the row is one click target.
 */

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

/**
 * Start (when stopped) or restart the built-in server.
 *
 * Restarting the server this page is connected to kills the connection under
 * our feet, so after a successful start/restart on the current server the app
 * reconnects to the address the shell reports (the port may have moved).
 */
async function powerEmbedded() {
  const native = getNative()
  if (!native) return
  const wasRunning = embeddedRunning.value
  const fn = wasRunning ? native.restartEmbeddedServer : native.startEmbeddedServer
  if (!fn) return
  const wasCurrent = embedded.value?.url === currentUrl
  error.value = ''
  embeddedBusy.value = true
  let nextUrl: string
  try {
    const raw = await fn.call(native)
    const res = raw ? JSON.parse(raw) : { ok: true }
    if (!res.ok) {
      error.value = res.error || t('serverSwitch.startFailed')
      return
    }
    nextUrl = typeof res.url === 'string' ? res.url : ''
    embedded.value = await loadEmbedded()
    if (!embedded.value && nextUrl) {
      embedded.value = { url: nextUrl, password: '', running: true }
    }
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to start or restart the built-in server', err)
    error.value = t('serverSwitch.startFailed')
    return
  } finally {
    embeddedBusy.value = false
  }
  if (wasCurrent && nextUrl) {
    await connect(nextUrl, embedded.value?.password || '')
  } else {
    void probeAll()
  }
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

function cancelPassword() {
  error.value = ''
  pendingUrl.value = ''
  password.value = ''
}

function startEdit(srv: ServerEntry) {
  error.value = ''
  pendingUrl.value = ''
  password.value = ''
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
  pendingUrl.value = ''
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
async function performSaveEdit(): Promise<{ url: string; password: string; movedCurrent: boolean } | null> {
  const srv = servers.value.find(s => s.url === editingUrl.value)
  if (!srv) return null
  error.value = ''
  const name = editName.value.trim()
  if (findNameConflict(servers.value, name, srv.url)) {
    error.value = t('login.duplicateServerName')
    return null
  }
  const nextUrl = normalizeServerUrl(editUrl.value)
  if (!nextUrl) {
    error.value = t('login.invalidServerAddress')
    return null
  }
  const addressChanged = nextUrl !== srv.url
  if (addressChanged && servers.value.some(s => s.url === nextUrl && s.url !== srv.url)) {
    error.value = t('serverSwitch.addressExists')
    return null
  }
  const pwd = editPassword.value || srv.password
  busy.value = true
  try {
    await save(nextUrl, pwd, name)
    if (addressChanged) await remove(srv.url)
  } catch (err) {
    appLog.w('ServerSwitchDialog', 'Failed to save server settings', { url: srv.url, nextUrl, err })
    error.value = t('serverSwitch.saveFailed')
    return null
  } finally {
    busy.value = false
  }
  resetEditor()
  void probeAll()
  return { url: nextUrl, password: pwd, movedCurrent: addressChanged && srv.url === currentUrl }
}

async function saveEdit() {
  const done = await performSaveEdit()
  if (done?.movedCurrent) await connect(done.url, done.password)
}

/** Save the edited fields, then connect to the server they name. */
async function saveAndConnect() {
  const done = await performSaveEdit()
  if (!done) return
  if (done.url === currentUrl && !done.movedCurrent) return
  await connect(done.url, done.password)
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
  void probeAll()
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
  if (pendingUrl.value === srv.url) cancelPassword()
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

/* ── Row actions and editors ── */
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
  .server-switch__row:not(.is-current):not(.is-editing):hover {
    border-color: color-mix(in srgb, var(--accent-color) 38%, var(--border-color));
    background: color-mix(in srgb, var(--accent-color) 5%, var(--bg-tertiary));
    box-shadow: 0 calc(2 * var(--dp)) calc(8 * var(--dp)) rgba(0, 0, 0, 0.08);
    transform: translateY(calc(-1 * var(--dp)));
  }
}

/* A row being edited keeps its card and grows its fields in place: the fields
   belong to THIS server, so a second card under it would read as another one. */
.server-switch__row.is-editing {
  align-items: stretch;
  gap: var(--space-4);
  border-color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 5%, var(--bg-tertiary));
  cursor: default;
}

.server-switch__row.is-editing .server-switch__body {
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
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.server-switch__name-text {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Marks the server the app ships with: not added by the user, cannot be
   renamed or deleted. */
.server-switch__badge {
  flex-shrink: 0;
  padding: calc(1 * var(--dp)) var(--space-3);
  border: 1px solid color-mix(in srgb, var(--accent-color) 45%, transparent);
  border-radius: var(--radius-full);
  color: var(--accent-color);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  line-height: 1.4;
}

/* The address is a plain line inside the row: any click on it is a row click
   (switches). Copying goes through the copy button beside the edit pencil. */
.server-switch__address {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.server-switch__url {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  user-select: none;
  cursor: pointer;
}

/* A row with no name has only the address line, so it takes the name's weight
   instead of reading as a subtitle. */
.server-switch__url.is-primary {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

/* Online dot: green when the server answers its health probe, red when it
   does not. The exact wording is in the hover tooltip. */
.server-switch__online {
  flex-shrink: 0;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--text-secondary);
  opacity: 0.6;
}

.server-switch__online.is-online {
  background: var(--color-green, #22c55e);
  opacity: 1;
  box-shadow: 0 0 0 calc(3 * var(--dp)) color-mix(in srgb, var(--color-green, #22c55e) 18%, transparent);
}

.server-switch__online.is-offline {
  background: var(--color-red, #ef4444);
  opacity: 1;
  box-shadow: 0 0 0 calc(3 * var(--dp)) color-mix(in srgb, var(--color-red, #ef4444) 18%, transparent);
}

.server-switch__power {
  flex-shrink: 0;
  height: calc(28 * var(--dp));
  padding: 0 var(--space-4);
  gap: var(--space-2);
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

.server-switch__password-row {
  display: flex;
  gap: var(--space-4);
}

.server-switch__password-input {
  flex: 1;
  min-width: 0;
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
