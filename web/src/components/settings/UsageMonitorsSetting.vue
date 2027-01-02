<template>
  <div class="um-settings">
    <p class="um-settings-hint">{{ t('usageMonitor.settingsHint') }}</p>

    <div class="um-settings-toolbar">
      <span class="um-settings-count">{{ t('usageMonitor.monitorCount', { n: monitors.length }) }}</span>
    </div>

    <div v-if="loaded && monitors.length === 0" class="um-settings-empty">
      {{ t('usageMonitor.noMonitors') }}
    </div>

    <div v-else class="um-settings-list">
      <div v-for="m in monitors" :key="m.id" class="um-settings-row" :data-monitor-id="m.id">
        <UsageProviderIcon :provider="m.provider" :name="m.name" :size="32" />
        <div class="um-row-main">
          <div class="um-row-name-line">
            <span class="um-row-name">{{ m.name }}</span>
            <span class="um-chip">{{ m.snapshot?.plan || providerName(m.provider) }}</span>
            <span v-if="!m.enabled" class="um-chip">{{ t('usageMonitor.disabled') }}</span>
          </div>
          <div class="um-row-sub">
            <template v-if="m.snapshot?.account">{{ m.snapshot.account }} · </template>
            {{ m.provider === 'command' ? t('usageMonitor.providers.command') : providerName(m.provider) }}
          </div>
          <div class="um-row-summary">
            <span
              v-for="kind in WINDOW_KINDS"
              :key="kind"
              class="um-mini-window"
              :class="miniClass(m, kind)"
            >
              {{ shortLabel(kind) }} {{ miniText(m, kind) }}
            </span>
          </div>
        </div>
        <div class="um-row-actions">
          <button
            type="button"
            class="um-switch"
            :class="{ on: m.enabled }"
            :title="m.enabled ? t('usageMonitor.enable') : t('usageMonitor.disabled')"
            :aria-label="m.enabled ? t('usageMonitor.enable') : t('usageMonitor.disabled')"
            :data-action="`toggle-monitor-${m.id}`"
            @click="toggleEnabled(m)"
          ></button>
          <button
            type="button"
            class="um-icon-btn um-star-btn"
            :class="{ active: m.isDefault }"
            :title="m.isDefault ? t('usageMonitor.unsetDefault') : t('usageMonitor.setDefault')"
            :aria-label="m.isDefault ? t('usageMonitor.unsetDefault') : t('usageMonitor.setDefault')"
            :aria-pressed="m.isDefault"
            :data-action="`default-monitor-${m.id}`"
            @click="toggleDefault(m)"
          >
            <Star :size="14" :fill="m.isDefault ? 'currentColor' : 'none'" />
          </button>
          <button
            type="button"
            class="um-icon-btn"
            :title="t('usageMonitor.edit')"
            :aria-label="t('usageMonitor.edit')"
            :data-action="`edit-monitor-${m.id}`"
            @click="openEdit(m)"
          >
            <Pencil :size="14" />
          </button>
          <button
            type="button"
            class="um-icon-btn"
            :title="t('usageMonitor.delete')"
            :aria-label="t('usageMonitor.delete')"
            :data-action="`delete-monitor-${m.id}`"
            @click="removeMonitor(m)"
          >
            <Trash2 :size="14" />
          </button>
        </div>
      </div>
    </div>

    <!-- Add button lives in the settings page's persistent footer, matching the
         other list pages; outside the settings shell it falls back inline. -->
    <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
      <div class="um-settings__footer-actions">
        <button type="button" class="fbtn fbtn--lg fbtn-primary" data-action="add-usage-monitor" @click="openCreate">
          <Plus :size="14" />
          {{ t('usageMonitor.addMonitor') }}
        </button>
      </div>
    </Teleport>

    <!-- Add / edit use the shared bottom sheet shell, same as the other
         settings list pages (connectors, mailboxes, providers). -->
    <BottomSheet
      :open="drawerOpen"
      :title="form.id ? t('usageMonitor.editMonitor') : t('usageMonitor.addMonitor')"
      auto
      @close="closeDrawer"
    >
      <div class="um-form">
        <div class="form-group">
          <span class="form-label">{{ t('usageMonitor.provider') }}</span>
          <div class="um-provider-grid">
            <button
              v-for="p in providers"
              :key="p.id"
              type="button"
              class="um-provider-option"
              :class="{ selected: form.provider === p.id }"
              :data-provider="p.id"
              @click="selectProvider(p.id)"
            >
              <UsageProviderIcon :provider="p.id" :name="providerName(p.id)" :size="22" />
              <span class="um-provider-name">{{ providerName(p.id) }}</span>
              <span v-if="p.id !== 'command'" class="um-provider-detect" :class="{ manual: !p.detected }">
                {{ p.detected ? t('usageMonitor.detected') : t('usageMonitor.manual') }}
              </span>
            </button>
          </div>
          <div v-if="currentProvider?.hint" class="form-hint">{{ currentProvider.hint }}</div>
        </div>

        <div v-if="form.provider === 'command'" class="form-group">
          <div class="um-skill-banner" role="note" data-role="command-skill-banner">
            <Sparkles :size="15" class="um-skill-banner__icon" aria-hidden="true" />
            <span>{{ t('usageMonitor.commandSkillBanner') }}</span>
          </div>
          <label class="form-label">{{ t('usageMonitor.command') }}</label>
          <textarea
            v-model="form.command"
            class="form-input form-textarea form-input--mono"
            rows="3"
            spellcheck="false"
            :placeholder="t('usageMonitor.commandPlaceholder')"
            data-field="command"
          ></textarea>
          <div class="form-hint">{{ t('usageMonitor.commandHint') }}</div>
        </div>

        <div class="form-group">
          <label class="form-label">{{ t('usageMonitor.secret') }}</label>
          <input
            v-model="form.secret"
            class="form-input"
            type="password"
            autocomplete="off"
            :placeholder="form.hasSecret ? t('usageMonitor.secretPlaceholder') : (currentProvider?.requiresKey ? 'API Key' : t('usageMonitor.secret'))"
            data-field="secret"
          />
          <label v-if="form.hasSecret" class="um-checkbox-line">
            <input v-model="form.clearSecret" class="settings-item__choice" type="checkbox" />
            <span>{{ t('usageMonitor.secretClear') }}</span>
          </label>
          <div class="form-hint">{{ form.provider === 'command' ? t('usageMonitor.commandSecretHint') : currentProvider?.requiresKey ? t('usageMonitor.credentialKeyHint') : t('usageMonitor.credentialAutoHint') }}</div>
        </div>

        <div class="form-group">
          <label class="form-label">{{ t('usageMonitor.name') }}</label>
          <input
            v-model="form.name"
            class="form-input"
            :placeholder="t('usageMonitor.namePlaceholder')"
            data-field="name"
          />
          <div class="form-hint">{{ t('usageMonitor.nameHint') }}</div>
        </div>

        <div class="um-field-row">
          <div class="form-group">
            <label class="form-label">{{ t('usageMonitor.interval') }}</label>
            <input v-model.number="form.intervalSeconds" class="form-input" type="number" min="5" max="86400" />
          </div>
          <div class="form-group">
            <label class="form-label">{{ t('usageMonitor.timeout') }}</label>
            <input v-model.number="form.timeoutSeconds" class="form-input" type="number" min="1" max="120" />
          </div>
        </div>

        <div class="form-group">
          <label class="form-label">{{ t('usageMonitor.notifyThreshold') }}</label>
          <input v-model.number="form.notifyThreshold" class="form-input" type="number" min="0" max="100" />
          <label class="um-checkbox-line">
            <input v-model="form.notifyExhausted" class="settings-item__choice" type="checkbox" />
            <span>{{ t('usageMonitor.notifyExhausted') }}</span>
          </label>
          <div class="form-hint">{{ t('usageMonitor.notifyHint') }}</div>
        </div>

        <div v-if="testResult" class="um-test-result" :class="{ 'is-ok': testResult.ok, 'is-error': !testResult.ok }">
          <template v-if="testResult.ok">
            <b>{{ t('usageMonitor.testOk') }}</b>
            <div class="um-test-windows">
              <span v-for="kind in WINDOW_KINDS" :key="kind" class="um-mini-window">
                {{ shortLabel(kind) }} {{ testWindowText(kind) }}
              </span>
            </div>
          </template>
          <template v-else>{{ t('usageMonitor.testFailed', { error: testResult.error || '' }) }}</template>
        </div>
        <div v-if="saveError" class="um-test-result is-error">{{ t('usageMonitor.createFailed', { error: saveError }) }}</div>
      </div>

      <template #footer>
        <button type="button" class="fbtn fbtn--lg" :disabled="testing || saving" @click="runTest">
          {{ testing ? t('usageMonitor.testing') : t('usageMonitor.test') }}
        </button>
        <button type="button" class="fbtn fbtn--lg" :disabled="saving" @click="closeDrawer">
          {{ t('common.cancel') }}
        </button>
        <button type="button" class="fbtn fbtn--lg fbtn-primary" :disabled="saving" data-action="save-monitor" @click="save">
          {{ saving ? t('usageMonitor.saving') : t('usageMonitor.save') }}
        </button>
      </template>
    </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Pencil, Plus, Sparkles, Star, Trash2 } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import UsageProviderIcon from '@/components/common/UsageProviderIcon.vue'
import '@/assets/modal-footer-btn.css'
import '@/assets/form-controls.css'
import {
  useUsageMonitors, type MonitorPayload, type TestResult, type UsageMonitor, type UsageWindow,
} from '@/composables/useUsageMonitors'
import { WINDOW_KINDS, formatPercent, windowStatus, type WindowKind } from '@/utils/usageMonitor'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import { useDialog } from '@/composables/useDialog'

const { t } = useI18n()
const { target: panelFooterTarget } = useSettingsPanelFooter()
const { confirm } = useDialog()
const {
  monitors, providers, loaded, load, createMonitor, updateMonitor, deleteMonitor, testMonitor,
  setDefaultMonitor,
} = useUsageMonitors()

const drawerOpen = ref(false)
const testing = ref(false)
const saving = ref(false)
const saveError = ref('')
const testResult = ref<TestResult | null>(null)

const form = reactive({
  id: 0,
  name: '',
  provider: 'claude',
  command: '',
  secret: '',
  clearSecret: false,
  hasSecret: false,
  intervalSeconds: 60,
  timeoutSeconds: 10,
  enabled: true,
  notifyThreshold: 80,
  notifyExhausted: true,
})

onMounted(() => {
  void load()
})

const currentProvider = computed(() => providers.value.find((p) => p.id === form.provider))

function providerName(id: string): string {
  const key = `usageMonitor.providers.${id}`
  const translated = t(key)
  return translated && translated !== key ? translated : id
}

function shortLabel(kind: WindowKind): string {
  return kind === '5h' ? t('usageMonitor.short5h') : kind === 'week' ? t('usageMonitor.shortWeek') : t('usageMonitor.shortMonth')
}

function miniText(m: UsageMonitor, kind: WindowKind): string {
  const w = m.snapshot?.windows?.[kind]
  if (!w) return '—'
  return formatPercent(w.usedPercent)
}

function miniClass(m: UsageMonitor, kind: WindowKind): Record<string, boolean> {
  const w = m.snapshot?.windows?.[kind]
  if (!w) return { missing: true }
  const st = windowStatus(w)
  return { warn: st === 'warning' || st === 'exhausted' }
}

function openCreate() {
  const provider = providers.value[0]?.id ?? 'claude'
  Object.assign(form, {
    id: 0, name: providerName(provider), provider, command: '',
    secret: '', clearSecret: false, hasSecret: false,
    intervalSeconds: 60, timeoutSeconds: 10, enabled: true, notifyThreshold: 80, notifyExhausted: true,
  })
  testResult.value = null
  saveError.value = ''
  drawerOpen.value = true
}

function selectProvider(id: string) {
  const previousDefault = providerName(form.provider)
  if (!form.name.trim() || form.name.trim() === previousDefault) {
    form.name = providerName(id)
  }
  form.provider = id
  saveError.value = ''
}

function saveErrorMessage(err: unknown): string {
  const e = err as { message?: string; detail?: unknown }
  const detail = typeof e?.detail === 'string' ? e.detail : ''
  if (detail === 'name_taken') return t('usageMonitor.nameTaken')
  if (detail.includes('name is required')) return t('usageMonitor.nameRequired')
  if (detail.includes('command is required')) return t('usageMonitor.commandRequired')
  if (detail.includes('command is too long')) return t('usageMonitor.commandTooLong')
  return e?.message || String(err)
}

function openEdit(m: UsageMonitor) {
  Object.assign(form, {
    id: m.id, name: m.name, provider: m.provider, command: m.command ?? '',
    secret: '', clearSecret: false, hasSecret: m.hasSecret,
    intervalSeconds: m.intervalSeconds, timeoutSeconds: m.timeoutSeconds,
    enabled: m.enabled, notifyThreshold: m.notifyThreshold, notifyExhausted: m.notifyExhausted,
  })
  testResult.value = null
  saveError.value = ''
  drawerOpen.value = true
}

function closeDrawer() {
  if (saving.value || testing.value) return
  drawerOpen.value = false
}

function payload(): MonitorPayload {
  const p: MonitorPayload = {
    name: form.name,
    provider: form.provider,
    command: form.provider === 'command' ? form.command : undefined,
    intervalSeconds: form.intervalSeconds,
    timeoutSeconds: form.timeoutSeconds,
    enabled: form.enabled,
    notifyThreshold: form.notifyThreshold,
    notifyExhausted: form.notifyExhausted,
  }
  if (form.clearSecret) p.clearSecret = true
  if (form.secret) p.secret = form.secret
  return p
}

async function runTest() {
  if (testing.value) return
  testing.value = true
  testResult.value = null
  try {
    testResult.value = await testMonitor(payload())
  } catch (err) {
    testResult.value = { ok: false, error: err instanceof Error ? err.message : String(err) }
  } finally {
    testing.value = false
  }
}

function testWindowText(kind: WindowKind): string {
  const w: UsageWindow | null = testResult.value?.snapshot?.windows?.[kind] ?? null
  if (!w) return t('usageMonitor.notProvided')
  return formatPercent(w.usedPercent)
}

async function save() {
  if (saving.value) return
  const name = form.name.trim()
  if (!name) {
    saveError.value = t('usageMonitor.nameRequired')
    return
  }
  if (form.provider === 'command' && !form.command.trim()) {
    saveError.value = t('usageMonitor.commandRequired')
    return
  }
  form.name = name
  saving.value = true
  saveError.value = ''
  try {
    const p = payload()
    if (form.id) await updateMonitor(form.id, p)
    else await createMonitor(p)
    drawerOpen.value = false
  } catch (err) {
    saveError.value = saveErrorMessage(err)
  } finally {
    saving.value = false
  }
}

async function toggleEnabled(m: UsageMonitor) {
  try {
    await updateMonitor(m.id, {
      name: m.name,
      provider: m.provider,
      command: m.provider === 'command' ? m.command : undefined,
      enabled: !m.enabled,
      intervalSeconds: m.intervalSeconds,
      timeoutSeconds: m.timeoutSeconds,
      notifyThreshold: m.notifyThreshold,
      notifyExhausted: m.notifyExhausted,
    })
  } catch {
    // keep the old state; the list still reflects the server
  }
}

async function toggleDefault(m: UsageMonitor) {
  try {
    await setDefaultMonitor(m.id, !m.isDefault)
  } catch {
    // keep the old state; the list still reflects the server
  }
}

async function removeMonitor(m: UsageMonitor) {
  const ok = await confirm(t('usageMonitor.deleteConfirm', { name: m.name }), { dangerous: true })
  if (!ok) return
  try {
    await deleteMonitor(m.id)
  } catch {
    // ignore, list reload on next open
  }
}
</script>

<style scoped>
.um-settings { padding: var(--space-6) var(--space-7); display: flex; flex-direction: column; gap: var(--space-4); }
.um-settings-hint { margin: 0; font-size: var(--font-size-sm); color: var(--text-muted); line-height: 1.7; }
.um-settings-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.um-settings__footer-actions { display: flex; align-items: center; gap: var(--space-4); }
.um-settings-count { font-size: var(--font-size-xs); color: var(--text-muted); }
.um-settings-empty { padding: 4px 0 8px; color: var(--text-muted); font-size: var(--font-size-sm); }
.um-settings-list { display: flex; flex-direction: column; }
.um-settings-row { display: flex; align-items: center; gap: 12px; padding: 12px 2px; border-top: 1px solid var(--border-color); }
.um-settings-row:first-child { border-top: none; }
.um-row-main { min-width: 0; flex: 1; }
.um-row-name-line { display: flex; align-items: center; gap: 7px; flex-wrap: wrap; }
.um-row-name { font-size: var(--font-size-md); font-weight: 600; color: var(--text-primary); }
.um-row-sub { color: var(--text-muted); font-size: var(--font-size-xs); margin-top: 2px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.um-row-summary { display: flex; gap: 6px; flex-wrap: wrap; margin-top: 5px; }
.um-chip { display: inline-flex; align-items: center; font-size: var(--font-size-2xs); padding: 1px 7px; border-radius: var(--radius-full); border: 1px solid var(--border-color); color: var(--text-muted); background: var(--bg-primary); }
.um-mini-window { font-size: var(--font-size-2xs); color: var(--text-secondary); background: var(--bg-secondary); border: 1px solid var(--border-color); border-radius: var(--radius-xs); padding: 1px 6px; font-variant-numeric: tabular-nums; }
.um-mini-window.warn { color: var(--color-warn, #d9730d); border-color: color-mix(in srgb, var(--color-warn, #d9730d) 35%, transparent); background: color-mix(in srgb, var(--color-warn, #d9730d) 13%, transparent); }
.um-mini-window.missing { color: var(--text-muted); }
.um-row-actions { display: flex; align-items: center; gap: 4px; flex: none; }
.um-switch { position: relative; width: 34px; height: 20px; border-radius: 99px; border: none; background: var(--border-color); cursor: pointer; padding: 0; flex: none; }
.um-switch::after { content: ''; position: absolute; top: 2px; left: 2px; width: 16px; height: 16px; border-radius: 50%; background: #fff; transition: transform .15s; box-shadow: 0 1px 2px rgba(0,0,0,.25); }
.um-switch.on { background: var(--accent-color); }
.um-switch.on::after { transform: translateX(14px); }
.um-icon-btn { border: 1px solid transparent; background: transparent; color: var(--text-muted); width: 28px; height: 28px; border-radius: var(--radius-sm); cursor: pointer; display: inline-flex; align-items: center; justify-content: center; }
.um-icon-btn:hover { background: color-mix(in srgb, var(--text-primary) 8%, transparent); color: var(--text-primary); }
.um-star-btn.active { color: var(--color-warn, #d9730d); }
.um-form { padding: var(--space-5) var(--space-7) var(--space-6); display: flex; flex-direction: column; gap: var(--space-4); }
.um-skill-banner { display: flex; align-items: center; gap: var(--space-2); padding: 9px 12px; border-radius: var(--radius-md); border: 1px solid color-mix(in srgb, var(--accent-color) 45%, transparent); background: color-mix(in srgb, var(--accent-color) 12%, transparent); color: var(--text-primary); font-size: var(--font-size-sm); line-height: 1.5; }
.um-skill-banner__icon { color: var(--accent-color); flex: none; }
.um-provider-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.um-provider-option { display: flex; align-items: center; gap: 8px; padding: 8px 9px; border: 1px solid var(--border-color); border-radius: var(--radius-sm); background: var(--bg-primary); cursor: pointer; font: inherit; font-size: var(--font-size-sm); color: var(--text-secondary); text-align: left; }
.um-provider-option:hover { background: color-mix(in srgb, var(--text-primary) 6%, transparent); }
.um-provider-option.selected { border-color: var(--accent-color); background: color-mix(in srgb, var(--accent-color) 12%, transparent); color: var(--text-primary); font-weight: 600; }
.um-provider-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.um-provider-detect { margin-left: auto; font-size: calc(9 * var(--dp)); color: var(--color-ok, #16a34a); flex: none; }
.um-provider-detect.manual { color: var(--text-muted); }
.um-field-row { display: grid; grid-template-columns: 1fr 1fr; gap: var(--space-4); }
.um-checkbox-line { display: flex; align-items: center; gap: 6px; font-size: var(--font-size-sm); color: var(--text-secondary); }
.um-checkbox-line input { accent-color: var(--accent-color); }
.um-test-result { padding: 9px 10px; border-radius: var(--radius-sm); font-size: var(--font-size-xs); line-height: 1.6; }
.um-test-result.is-ok { background: color-mix(in srgb, var(--color-ok, #16a34a) 12%, transparent); color: var(--color-ok, #16a34a); }
.um-test-result.is-error { background: color-mix(in srgb, var(--color-bad, #dc2626) 12%, transparent); color: var(--color-bad, #dc2626); }
.um-test-windows { display: flex; gap: 6px; flex-wrap: wrap; margin-top: 5px; }
</style>
