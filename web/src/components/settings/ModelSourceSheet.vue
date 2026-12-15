<template>
  <BottomSheet :open="open" auto @close="emit('close')">
    <template #header>
      <button
        v-if="view !== 'options'"
        type="button"
        class="ms-back"
        :aria-label="t('common.back')"
        :title="t('common.back')"
        @click.stop="back"
      >
        ←
      </button>
      <span class="bs-header-title">{{ headerTitle }}</span>
    </template>

    <div class="ms-body">
      <!-- ── 三个来源 ─────────────────────────────────────────────────── -->
      <template v-if="view === 'options'">
        <button
          v-for="opt in options"
          :key="opt.key"
          type="button"
          class="ms-option"
          :class="{ 'ms-option--active': opt.key === current }"
          :disabled="!opt.enabled || saving"
          :data-source="opt.key"
          @click="choose(opt.key)"
        >
          <span class="ms-radio">{{ opt.key === current ? '✓' : '' }}</span>
          <span class="ms-text">
            <span class="ms-title">{{ opt.title }}</span>
            <span class="ms-desc">{{ opt.desc }}</span>
            <span v-if="!opt.enabled" class="ms-reason">{{ opt.reason }}</span>
          </span>
        </button>
      </template>

      <!-- ── 智能体侧登录：先教怎么登录 ────────────────────────────────── -->
      <template v-else-if="view === 'login'">
        <p class="ms-lead">{{ t('settings.items.agentModelSourceLoginDesc') }}</p>
        <div class="ms-block">
          <div class="ms-block-label">{{ t('settings.items.agentModelSourceHowToLogin') }}</div>
          <div class="ms-block-text">{{ agent?.loginHint }}</div>
          <div v-if="agent?.loginCmd" class="ms-cmd-row">
            <span class="ms-cmd">{{ agent.loginCmd }}</span>
            <button type="button" class="ms-copy" @click="copyCommand">{{ copied ? t('chat.contentBlocks.loginCmdCopied') : t('chat.contentBlocks.copyLoginCmd') }}</button>
            <LoginQRButton v-if="agent?.supportsQRLogin" :backend="agent.backend" @success="useLogin" />
          </div>
        </div>
        <div class="ms-actions">
          <button type="button" class="ms-btn" data-role="ms-back" @click="view = 'options'">{{ t('common.back') }}</button>
          <button type="button" class="ms-btn ms-btn--primary" data-role="ms-use-login" :disabled="saving" @click="useLogin">
            {{ t('settings.items.agentModelSourceUseLogin') }}
          </button>
        </div>
      </template>

      <!-- ── 自定义提供商：列表 ──────────────────────────────────────── -->
      <template v-else-if="view === 'custom'">
        <p v-if="customProviders.length === 0" class="ms-empty">{{ t('settings.items.agentModelSourceNoProviders') }}</p>
        <button
          v-for="p in customProviders"
          :key="p.id"
          type="button"
          class="ms-option"
          :class="{ 'ms-option--active': agent?.providerId === p.id }"
          :data-provider="p.id"
          :disabled="saving"
          @click="apply(p.id)"
        >
          <span class="ms-radio">{{ agent?.providerId === p.id ? '✓' : '' }}</span>
          <span class="ms-text">
            <span class="ms-title">{{ p.name }}</span>
            <span class="ms-desc">{{ p.protocol }} · {{ p.baseUrl }}<template v-if="p.hasKey === false"> · {{ t('settings.items.providerNoKey') }}</template></span>
          </span>
        </button>
        <button type="button" class="ms-add" data-role="ms-add-provider" @click="openCustomForm">{{ t('settings.items.agentModelSourceNewProvider') }}</button>
      </template>

      <!-- ── 自定义提供商：内联新建 ──────────────────────────────────── -->
      <template v-else-if="view === 'custom-form'">
        <label class="ms-field">
          <span class="ms-label">{{ t('settings.items.providerName') }}</span>
          <input v-model="form.name" class="ms-input" data-role="ms-provider-name" :placeholder="t('settings.items.providerNamePlaceholder')" />
        </label>
        <label class="ms-field">
          <span class="ms-label">{{ t('settings.items.providerProtocol') }}</span>
          <select v-model="form.protocol" class="ms-input ms-select" data-role="ms-provider-protocol">
            <option v-for="p in customProtocols" :key="p" :value="p">{{ p }}</option>
          </select>
        </label>
        <label class="ms-field">
          <span class="ms-label">{{ t('settings.items.providerBaseUrl') }}</span>
          <input v-model="form.baseUrl" class="ms-input" data-role="ms-provider-url" inputmode="url" spellcheck="false" :placeholder="t('settings.items.providerBaseUrlPlaceholder')" />
        </label>
        <label class="ms-field">
          <span class="ms-label">{{ t('settings.items.providerKey') }}</span>
          <input v-model="form.apiKey" class="ms-input" data-role="ms-provider-key" type="password" autocomplete="off" placeholder="sk-..." />
        </label>
        <p v-if="error" class="ms-error" data-role="ms-error">{{ error }}</p>
        <div class="ms-actions">
          <!-- Back to the provider list when there is one, otherwise to the
               three options: the list would be empty and only offer "new". -->
          <button type="button" class="ms-btn" :disabled="saving" @click="back()">{{ t('common.cancel') }}</button>
          <button type="button" class="ms-btn ms-btn--primary" :disabled="saving || !customFormValid" data-role="ms-provider-save" @click="saveCustom">
            {{ t('settings.items.agentModelSourceSaveUse') }}
          </button>
        </div>
      </template>

      <!-- ── 官方 Token：内联填写 ────────────────────────────────────── -->
      <template v-else-if="view === 'official'">
        <p class="ms-lead">{{ t('settings.items.agentModelSourceOfficialDesc', { name: officialBaseName }) }}</p>
        <label v-if="isCodeBuddy" class="ms-field">
          <span class="ms-label">{{ t('settings.items.agentModelSourceDeployment') }}</span>
          <select v-model="deployment" class="ms-input ms-select" data-role="ms-official-deployment">
            <option value="">{{ t('settings.items.codebuddyDeploymentPublic') }}</option>
            <option value="internal">{{ t('settings.items.codebuddyDeploymentInternal') }}</option>
            <option value="ioa">{{ t('settings.items.codebuddyDeploymentIOA') }}</option>
            <option value="cloudhosted">{{ t('settings.items.codebuddyDeploymentDedicated') }}</option>
            <option value="selfhosted">{{ t('settings.items.codebuddyDeploymentSelfHosted') }}</option>
          </select>
        </label>
        <label v-if="isCodeBuddy && needsDomain" class="ms-field">
          <span class="ms-label">{{ t('settings.items.agentModelSourceDomain') }}</span>
          <input v-model="domain" class="ms-input" data-role="ms-official-domain" inputmode="url" spellcheck="false" :placeholder="t('settings.items.codebuddyDomainPlaceholder')" />
        </label>
        <label class="ms-field">
          <span class="ms-label">{{ t('settings.items.agentModelSourceToken') }}</span>
          <input v-model="token" class="ms-input" data-role="ms-official-token" type="password" autocomplete="off" :placeholder="officialHasKey ? t('settings.items.agentModelSourceTokenKeep') : t('settings.items.agentModelSourceTokenPlaceholder')" />
        </label>
        <p v-if="error" class="ms-error" data-role="ms-error">{{ error }}</p>
        <div class="ms-actions">
          <button type="button" class="ms-btn" :disabled="saving" @click="view = 'options'">{{ t('common.back') }}</button>
          <button type="button" class="ms-btn ms-btn--primary" :disabled="saving || !officialFormValid" data-role="ms-official-save" @click="saveOfficial">
            {{ t('settings.items.agentModelSourceSaveUse') }}
          </button>
        </div>
      </template>
    </div>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { maybeRemindHelperModel } from '@/utils/helperModelReminderFlow'
import BottomSheet from '@/components/common/BottomSheet.vue'
import LoginQRButton from '@/components/chat/LoginQRButton.vue'
import { apiPost, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { copyText } from '@/utils/clipboard'
import type { AgentRecord } from '@/composables/useAgents'

/** The provider fields this sheet needs. Kept local so the sheet does not
 *  import the settings page (and its item types) back. */
export interface ModelSourceProvider {
  id: number
  name: string
  protocol: string
  baseUrl: string
  hasKey?: boolean
  kind?: string
  backend?: string
  deployment?: string
}

const props = defineProps<{
  open: boolean
  agent: AgentRecord | null
  providers: ModelSourceProvider[]
  /** Parent-owned binding path (consent + PATCH + reloads). Resolves true on
   *  success; the sheet only closes after it succeeds. */
  bindProvider: (providerId: number | null) => Promise<boolean>
}>()

const emit = defineEmits<{ close: []; changed: [] }>()

const { t } = useI18n()
const { serverConfig } = useSettingsConfig()

type View = 'options' | 'login' | 'custom' | 'custom-form' | 'official'
const view = ref<View>('options')
const saving = ref(false)
const error = ref('')
const copied = ref(false)

const form = reactive({ name: '', protocol: '', baseUrl: '', apiKey: '' })
const token = ref('')
const deployment = ref('')
const domain = ref('')

const sources = computed(() => props.agent?.modelSources ?? { login: false, custom: false, official: false })
const officialBaseName = computed(() => props.agent?.officialTokenName || props.agent?.backend || '')
const officialLabel = computed(() =>
  t('settings.items.agentModelSourceOfficial', { name: officialBaseName.value }),
)
const isCodeBuddy = computed(() => props.agent?.backend === 'codebuddy')

const current = computed<'login' | 'custom' | 'official' | 'none'>(() => {
  const a = props.agent
  if (!a) return 'none'
  if (!sources.value.login && !sources.value.custom && !sources.value.official) return 'none'
  if (a.providerId == null) {
    return sources.value.login ? 'login' : sources.value.custom ? 'custom' : 'official'
  }
  const bound = props.providers.find((p) => p.id === a.providerId)
  return bound?.kind === 'official' ? 'official' : 'custom'
})

const customProtocols = computed(() =>
  (props.agent?.providerProtocols ?? []).filter((p) => p !== 'private'),
)

const customProviders = computed(() =>
  props.providers.filter((p) =>
    p.kind !== 'official'
    && p.protocol !== 'private'
    && customProtocols.value.includes(p.protocol),
  ),
)

const officialRow = computed(() => {
  const a = props.agent
  if (!a) return undefined
  const bound = props.providers.find((p) => p.id === a.providerId)
  if (bound?.kind === 'official') return bound
  return props.providers.find((p) =>
    p.kind === 'official'
    && (p.backend === a.backend || (!p.backend && p.protocol === a.officialTokenProtocol)),
  )
})
const officialHasKey = computed(() => officialRow.value?.hasKey === true)
const needsDomain = computed(() => deployment.value === 'cloudhosted' || deployment.value === 'selfhosted')

const headerTitle = computed(() => {
  switch (view.value) {
    case 'login': return t('settings.items.agentModelSourceLogin')
    case 'custom': return t('settings.items.agentModelSourcePickProvider')
    case 'custom-form': return t('settings.items.agentModelSourceCustomForm')
    case 'official': return officialLabel.value
    default: return t('settings.items.agentModelSource')
  }
})

const options = computed(() => [
  {
    key: 'login' as const,
    title: t('settings.items.agentModelSourceLogin'),
    desc: t('settings.items.agentModelSourceLoginDesc'),
    enabled: sources.value.login,
    reason: t('settings.items.agentModelSourceUnsupportedLogin'),
  },
  {
    key: 'custom' as const,
    title: t('settings.items.agentModelSourceCustom'),
    desc: t('settings.items.agentModelSourceCustomDesc'),
    enabled: sources.value.custom,
    reason: props.agent?.providerKeyOnly
      ? t('settings.items.agentModelSourceUnsupportedCustom')
      : t('settings.items.agentModelSourceUnsupportedCustomLogin'),
  },
  {
    key: 'official' as const,
    title: officialLabel.value,
    desc: t('settings.items.agentModelSourceOfficialDesc', { name: officialBaseName.value }),
    enabled: sources.value.official,
    reason: t('settings.items.agentModelSourceUnsupportedOfficial'),
  },
])

const customFormValid = computed(() =>
  form.name.trim() !== '' && form.protocol !== '' && form.baseUrl.trim() !== '',
)

const officialFormValid = computed(() => {
  if (isCodeBuddy.value && needsDomain.value && domain.value.trim() === '') return false
  if (!officialHasKey.value && token.value.trim() === '') return false
  return true
})

function reset() {
  view.value = 'options'
  error.value = ''
  saving.value = false
  token.value = ''
  copied.value = false
  form.name = ''
  form.protocol = customProtocols.value[0] ?? ''
  form.baseUrl = ''
  form.apiKey = ''
  const row = officialRow.value
  deployment.value = row?.deployment ?? ''
  domain.value = row?.baseUrl ?? ''
}

watch(() => props.open, (open) => { if (open) reset() })
watch(() => props.agent?.id, () => { if (props.open) reset() })

function back() {
  if (view.value === 'custom-form') {
    view.value = customProviders.value.length > 0 ? 'custom' : 'options'
    return
  }
  view.value = 'options'
}

function choose(key: 'login' | 'custom' | 'official') {
  error.value = ''
  if (key === 'login') { view.value = 'login'; return }
  if (key === 'official') { view.value = 'official'; return }
  view.value = customProviders.value.length > 0 ? 'custom' : 'custom-form'
  if (view.value === 'custom-form') openCustomForm()
}

function openCustomForm() {
  form.name = ''
  form.protocol = customProtocols.value[0] ?? ''
  form.baseUrl = ''
  form.apiKey = ''
  error.value = ''
  view.value = 'custom-form'
}

function copyCommand() {
  const cmd = props.agent?.loginCmd
  if (!cmd) return
  copyText(cmd, () => {
    copied.value = true
    setTimeout(() => { copied.value = false }, 1500)
  })
}

async function apply(providerId: number | null) {
  saving.value = true
  error.value = ''
  try {
    const ok = await props.bindProvider(providerId)
    if (!ok) return
    emit('changed')
    emit('close')
  } catch (err) {
    error.value = err instanceof Error && err.message ? err.message : String(err)
  } finally {
    saving.value = false
  }
}

function useLogin() {
  void apply(null)
}

async function saveCustom() {
  if (!customFormValid.value || saving.value) return
  saving.value = true
  error.value = ''
  try {
    const created = await apiPost<{ id: number }>('/api/providers', {
      name: form.name.trim(),
      protocol: form.protocol,
      baseUrl: form.baseUrl.trim(),
      apiKey: form.apiKey,
      authMode: 'auto',
      kind: 'custom',
    })
    await apply(created.id)
    // 刚加完一个提供商：通用辅助模型若还空着就提醒一次（说清它是什么、
    // 影响哪些功能、每个场景都能单独配）。这条路径（设置 → 智能体 → 智能体
    // 详情 → 添加模型来源）是新用户最常走的，不能只有 ProviderSetting 那一页弹。
    maybeRemindHelperModel(serverConfig, t, () => emit('changed'))
  } catch (err) {
    error.value = err instanceof Error && err.message ? err.message : String(err)
    appLog.w('ModelSourceSheet', 'create provider failed', error.value)
  } finally {
    saving.value = false
  }
}

async function saveOfficial() {
  if (!officialFormValid.value || saving.value) return
  saving.value = true
  error.value = ''
  try {
    const row = officialRow.value
    const protocol = row?.protocol || props.agent?.officialTokenProtocol || ''
    if (!protocol) throw new Error(t('settings.items.agentModelSourceUnsupportedOfficial'))
    // The token belongs to the agent's backend even when it keeps that
    // backend's native protocol: the server uses the owner to refuse binding it
    // to a different backend.
    const backend = row?.backend || props.agent?.backend || ''
    const payload = {
      name: row?.name || officialLabel.value,
      protocol,
      kind: 'official',
      backend,
      deployment: isCodeBuddy.value ? deployment.value : '',
      baseUrl: isCodeBuddy.value && needsDomain.value ? domain.value.trim() : '',
      apiKey: token.value.trim(),
    }
    let id: number
    if (row) {
      const updated = await apiPut<{ id: number }>(`/api/providers/${row.id}`, payload)
      id = updated.id
    } else {
      const created = await apiPost<{ id: number }>('/api/providers', { ...payload, authMode: 'auto' })
      id = created.id
    }
    await apply(id)
    maybeRemindHelperModel(serverConfig, t, () => emit('changed'))
  } catch (err) {
    error.value = err instanceof Error && err.message ? err.message : String(err)
    appLog.w('ModelSourceSheet', 'save official token failed', error.value)
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.ms-body {
  padding: var(--space-4) var(--space-5) var(--space-6);
}
.ms-back {
  display: grid;
  place-items: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  flex-shrink: 0;
  border: none;
  border-radius: 50%;
  background: transparent;
  color: var(--text-muted);
  font-size: var(--font-size-lg);
  cursor: pointer;
}
.ms-back:hover { background: var(--bg-hover); color: var(--text-primary); }

.ms-option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4);
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
}
.ms-option + .ms-option { margin-top: var(--space-1); }
.ms-option:hover:not(:disabled) { background: var(--bg-hover); }
.ms-option--active { background: color-mix(in srgb, var(--accent-color) 8%, transparent); }
.ms-option:disabled { cursor: not-allowed; opacity: 0.55; }
.ms-radio {
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  flex-shrink: 0;
  margin-top: calc(1 * var(--dp));
  border: 1.5px solid var(--border-color);
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: #fff;
  font-size: var(--font-size-xs);
}
.ms-option--active .ms-radio {
  border-color: var(--accent-color);
  background: var(--accent-color);
}
.ms-text { min-width: 0; }
.ms-title { display: block; font-size: var(--font-size-md); color: var(--text-primary); }
.ms-option--active .ms-title { font-weight: var(--font-weight-semibold); }
.ms-desc {
  display: block;
  margin-top: calc(1 * var(--dp));
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
  overflow-wrap: break-word;
}
.ms-reason {
  display: block;
  margin-top: var(--space-1);
  font-size: var(--font-size-xs);
  color: var(--color-red);
}

.ms-lead {
  margin: 0 0 var(--space-5);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}
.ms-block {
  padding: var(--space-4);
  margin-bottom: var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
}
.ms-block-label {
  font-size: var(--font-size-2xs);
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
  font-weight: var(--font-weight-medium);
  margin-bottom: var(--space-2);
}
.ms-block-text {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: var(--line-height-normal);
  margin-bottom: var(--space-3);
}
.ms-cmd-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}
.ms-cmd {
  display: inline-block;
  white-space: nowrap;
  padding: 0 var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  background: var(--code-bg);
  color: var(--text-secondary);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--font-size-xs);
  line-height: calc(20 * var(--dp));
}
.ms-copy {
  padding: 0 var(--space-3);
  height: calc(22 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-xs);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  cursor: pointer;
}
.ms-copy:hover { background: var(--bg-hover); color: var(--text-primary); }

.ms-empty {
  margin: var(--space-4) 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.ms-add {
  width: 100%;
  margin-top: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
}
.ms-add:hover { background: var(--bg-hover); }

.ms-field { display: flex; flex-direction: column; gap: var(--space-2); margin-bottom: var(--space-5); }
.ms-label { font-size: var(--font-size-sm); color: var(--text-secondary); }
.ms-input {
  height: calc(32 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
  font-family: inherit;
  min-width: 0;
}
.ms-input:focus { outline: none; border-color: var(--accent-color); box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring); }
.ms-select { cursor: pointer; }
.ms-error { margin: 0 0 var(--space-4); font-size: var(--font-size-sm); color: var(--color-red); }
.ms-actions { display: flex; justify-content: flex-end; gap: var(--space-3); margin-top: var(--space-5); }
.ms-btn {
  height: calc(32 * var(--dp));
  padding: 0 var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.ms-btn--primary {
  border-color: var(--accent-color);
  background: var(--accent-color);
  color: #fff;
}
.ms-btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
