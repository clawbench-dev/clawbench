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
        <span class="um-glyph" :style="{ background: providerGlyph(m.provider).color }">{{ providerGlyph(m.provider).text }}</span>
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

    <!-- Add / edit drawer -->
    <Teleport to="body">
      <div v-if="drawerOpen" class="um-drawer-overlay" @click.self="closeDrawer">
        <div class="um-drawer" role="dialog" :aria-label="form.id ? t('usageMonitor.editMonitor') : t('usageMonitor.addMonitor')">
          <div class="um-drawer-head">
            <b>{{ form.id ? t('usageMonitor.editMonitor') : t('usageMonitor.addMonitor') }}</b>
            <button type="button" class="um-icon-btn" :aria-label="t('usageMonitor.cancel')" @click="closeDrawer">
              <X :size="16" />
            </button>
          </div>
          <div class="um-drawer-body">
            <div>
              <div class="um-field-label">{{ t('usageMonitor.provider') }}</div>
              <div class="um-provider-grid">
                <button
                  v-for="p in providers"
                  :key="p.id"
                  type="button"
                  class="um-provider-option"
                  :class="{ selected: form.provider === p.id }"
                  :data-provider="p.id"
                  @click="form.provider = p.id"
                >
                  <span class="um-glyph" :style="{ background: providerGlyph(p.id).color }">{{ providerGlyph(p.id).text }}</span>
                  <span class="um-provider-name">{{ providerName(p.id) }}</span>
                  <span v-if="p.id !== 'command'" class="um-provider-detect" :class="{ manual: !p.detected }">
                    {{ p.detected ? t('usageMonitor.detected') : t('usageMonitor.manual') }}
                  </span>
                </button>
              </div>
              <div v-if="currentProvider?.hint" class="um-field-hint">{{ currentProvider.hint }}</div>
            </div>

            <div v-if="form.provider === 'command'">
              <div class="um-field-label">{{ t('usageMonitor.command') }}</div>
              <textarea
                v-model="form.command"
                class="um-input um-textarea"
                rows="3"
                spellcheck="false"
                :placeholder="t('usageMonitor.commandPlaceholder')"
                data-field="command"
              ></textarea>
              <div class="um-field-hint">{{ t('usageMonitor.commandHint') }}</div>
            </div>

            <div>
              <div class="um-field-label">{{ t('usageMonitor.secret') }}</div>
              <input
                v-model="form.secret"
                class="um-input"
                type="password"
                autocomplete="off"
                :placeholder="form.hasSecret ? t('usageMonitor.secretPlaceholder') : (currentProvider?.requiresKey ? 'API Key' : t('usageMonitor.secret'))"
                data-field="secret"
              />
              <label v-if="form.hasSecret" class="um-checkbox-line">
                <input v-model="form.clearSecret" type="checkbox" />
                <span>{{ t('usageMonitor.secretClear') }}</span>
              </label>
              <div class="um-field-hint">{{ form.provider === 'command' ? t('usageMonitor.commandSecretHint') : currentProvider?.requiresKey ? t('usageMonitor.credentialKeyHint') : t('usageMonitor.credentialAutoHint') }}</div>
            </div>

            <div>
              <div class="um-field-label">{{ t('usageMonitor.name') }}</div>
              <input
                v-model="form.name"
                class="um-input"
                :placeholder="t('usageMonitor.namePlaceholder')"
                data-field="name"
              />
              <div class="um-field-hint">{{ t('usageMonitor.nameHint') }}</div>
            </div>

            <div class="um-field-row">
              <div>
                <div class="um-field-label">{{ t('usageMonitor.interval') }}</div>
                <input v-model.number="form.intervalSeconds" class="um-input" type="number" min="5" max="86400" />
              </div>
              <div>
                <div class="um-field-label">{{ t('usageMonitor.timeout') }}</div>
                <input v-model.number="form.timeoutSeconds" class="um-input" type="number" min="1" max="120" />
              </div>
            </div>

            <div>
              <div class="um-field-label">{{ t('usageMonitor.notifyThreshold') }}</div>
              <input v-model.number="form.notifyThreshold" class="um-input" type="number" min="0" max="100" />
              <label class="um-checkbox-line">
                <input v-model="form.notifyExhausted" type="checkbox" />
                <span>{{ t('usageMonitor.notifyExhausted') }}</span>
              </label>
              <div class="um-field-hint">{{ t('usageMonitor.notifyHint') }}</div>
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
          <div class="um-drawer-foot">
            <button type="button" class="um-ghost-btn" :disabled="testing || saving" @click="runTest">
              {{ testing ? t('usageMonitor.testing') : t('usageMonitor.test') }}
            </button>
            <button type="button" class="um-ghost-btn" @click="closeDrawer">{{ t('usageMonitor.cancel') }}</button>
            <button type="button" class="um-primary-btn" :disabled="saving" data-action="save-monitor" @click="save">
              {{ saving ? t('usageMonitor.saving') : t('usageMonitor.save') }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Pencil, Plus, Trash2, X } from 'lucide-vue-next'
import '@/assets/modal-footer-btn.css'
import {
  useUsageMonitors, type MonitorPayload, type TestResult, type UsageMonitor, type UsageWindow,
} from '@/composables/useUsageMonitors'
import { WINDOW_KINDS, formatPercent, providerGlyph, windowStatus, type WindowKind } from '@/utils/usageMonitor'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'

const { t } = useI18n()
const { target: panelFooterTarget } = useSettingsPanelFooter()
const {
  monitors, providers, loaded, load, createMonitor, updateMonitor, deleteMonitor, testMonitor,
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
  Object.assign(form, {
    id: 0, name: '', provider: providers.value[0]?.id ?? 'claude', command: '',
    secret: '', clearSecret: false, hasSecret: false,
    intervalSeconds: 60, timeoutSeconds: 10, enabled: true, notifyThreshold: 80, notifyExhausted: true,
  })
  testResult.value = null
  saveError.value = ''
  drawerOpen.value = true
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
  saving.value = true
  saveError.value = ''
  try {
    const p = payload()
    if (form.id) await updateMonitor(form.id, p)
    else await createMonitor(p)
    drawerOpen.value = false
  } catch (err) {
    saveError.value = err instanceof Error ? err.message : String(err)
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

async function removeMonitor(m: UsageMonitor) {
  if (!window.confirm(t('usageMonitor.deleteConfirm', { name: m.name }))) return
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
.um-glyph { width: 32px; height: 32px; border-radius: 9px; flex: none; display: inline-flex; align-items: center; justify-content: center; color: #fff; font-size: var(--font-size-md); font-weight: 700; }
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
.um-primary-btn { font: inherit; font-size: var(--font-size-sm); font-weight: 600; cursor: pointer; border: none; border-radius: var(--radius-sm); padding: 7px 12px; background: var(--accent-color); color: #fff; display: inline-flex; align-items: center; gap: 5px; }
.um-primary-btn:disabled { opacity: .6; cursor: default; }
.um-ghost-btn { font: inherit; font-size: var(--font-size-sm); cursor: pointer; border: 1px solid var(--border-color); background: var(--bg-primary); color: var(--text-secondary); padding: 6px 10px; border-radius: var(--radius-sm); display: inline-flex; align-items: center; gap: 5px; }
.um-ghost-btn:hover { border-color: var(--accent-color); color: var(--accent-color); }
.um-ghost-btn:disabled { opacity: .6; cursor: default; }

.um-drawer-overlay { position: fixed; inset: 0; background: rgba(15, 23, 42, .35); z-index: var(--z-overlay, 1000); display: flex; justify-content: flex-end; }
.um-drawer { width: min(420px, 100%); height: 100%; background: var(--bg-primary); border-left: 1px solid var(--border-color); box-shadow: -8px 0 28px rgba(15,23,42,.14); display: flex; flex-direction: column; }
.um-drawer-head { display: flex; align-items: center; gap: 8px; padding: 14px 16px; border-bottom: 1px solid var(--border-color); }
.um-drawer-head b { font-size: var(--font-size-lg); color: var(--text-primary); }
.um-drawer-head .um-icon-btn { margin-left: auto; }
.um-drawer-body { padding: 16px; overflow-y: auto; flex: 1; display: flex; flex-direction: column; gap: 16px; }
.um-field-label { font-size: var(--font-size-sm); color: var(--text-secondary); font-weight: 600; margin-bottom: 7px; }
.um-field-hint { font-size: var(--font-size-xs); color: var(--text-muted); margin-top: 5px; line-height: 1.6; }
.um-provider-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.um-provider-option { display: flex; align-items: center; gap: 8px; padding: 8px 9px; border: 1px solid var(--border-color); border-radius: var(--radius-sm); background: var(--bg-primary); cursor: pointer; font: inherit; font-size: var(--font-size-sm); color: var(--text-secondary); text-align: left; }
.um-provider-option:hover { background: color-mix(in srgb, var(--text-primary) 6%, transparent); }
.um-provider-option.selected { border-color: var(--accent-color); background: color-mix(in srgb, var(--accent-color) 12%, transparent); color: var(--text-primary); font-weight: 600; }
.um-provider-option .um-glyph { width: 22px; height: 22px; border-radius: 6px; font-size: var(--font-size-2xs); }
.um-provider-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.um-provider-detect { margin-left: auto; font-size: calc(9 * var(--dp)); color: var(--color-ok, #16a34a); flex: none; }
.um-provider-detect.manual { color: var(--text-muted); }
.um-input { width: 100%; font: inherit; font-size: var(--font-size-md); color: var(--text-primary); background: var(--bg-primary); border: 1px solid var(--border-color); border-radius: var(--radius-sm); padding: 8px 10px; outline: none; box-sizing: border-box; }
.um-input:focus { border-color: var(--accent-color); }
.um-textarea { resize: vertical; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: var(--font-size-sm); }
.um-field-row { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; }
.um-checkbox-line { display: flex; align-items: center; gap: 6px; margin-top: 7px; font-size: var(--font-size-sm); color: var(--text-secondary); }
.um-checkbox-line input { accent-color: var(--accent-color); }
.um-test-result { padding: 9px 10px; border-radius: var(--radius-sm); font-size: var(--font-size-xs); line-height: 1.6; }
.um-test-result.is-ok { background: color-mix(in srgb, var(--color-ok, #16a34a) 12%, transparent); color: var(--color-ok, #16a34a); }
.um-test-result.is-error { background: color-mix(in srgb, var(--color-bad, #dc2626) 12%, transparent); color: var(--color-bad, #dc2626); }
.um-test-windows { display: flex; gap: 6px; flex-wrap: wrap; margin-top: 5px; }
.um-drawer-foot { display: flex; gap: 8px; justify-content: flex-end; padding: 12px 16px; border-top: 1px solid var(--border-color); }
</style>
