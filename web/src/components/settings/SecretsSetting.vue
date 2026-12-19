<template>
  <!-- 凭证库正文（列表 + 新增/编辑 + 主密钥轮换 + 说明）。
       它是 安全 › 凭证 抽屉的内容：抽屉外壳负责标题，这里负责全部交互。
       原先它是自带页面外壳（h2 标题 + 面板底色）的独立分类页。 -->
  <div class="secrets-body">
    <div class="secrets-head">
      <p class="secrets-head__desc">{{ t('settings.secrets.intro') }}</p>
      <button class="fbtn fbtn-primary" type="button" data-secrets-add @click="openAdd">
        <Plus :size="14" />
        {{ t('settings.secrets.add') }}
      </button>
    </div>

    <div class="secrets-list">
      <div v-if="loading && !loaded" class="secrets-empty">
        <span class="secrets-empty__desc">{{ t('common.loading') }}</span>
      </div>
      <div v-else-if="secrets.length === 0" class="secrets-empty">
        <span class="secrets-empty__icon"><KeyRound :size="22" /></span>
        <span class="secrets-empty__title">{{ t('settings.secrets.emptyTitle') }}</span>
        <span class="secrets-empty__desc">{{ t('settings.secrets.emptyDesc') }}</span>
        <button class="fbtn fbtn-primary" type="button" data-secrets-empty-add @click="openAdd">
          <Plus :size="14" />
          {{ t('settings.secrets.add') }}
        </button>
      </div>
      <template v-else>
        <div
          v-for="item in secrets"
          :key="item.name"
          class="secret-row"
          :data-secret-name="item.name"
          @click="openEdit(item)"
        >
          <span class="secret-row__icon"><KeyRound :size="15" /></span>
          <div class="secret-row__main">
            <span class="secret-row__name">{{ item.name }}</span>
            <span class="secret-row__desc">{{ item.description || t('settings.secrets.noDescription') }}</span>
          </div>
          <span class="secret-row__meta">{{ formatUpdated(item.updatedAt) }}</span>
          <div class="secret-row__actions">
            <button
              class="icon-btn"
              type="button"
              :aria-label="t('settings.secrets.editAction', { name: item.name })"
              :title="t('settings.secrets.edit')"
              data-secret-edit
              @click.stop="openEdit(item)"
            >
              <Pencil :size="14" />
            </button>
            <button
              class="icon-btn icon-btn--danger"
              type="button"
              :aria-label="t('settings.secrets.deleteAction', { name: item.name })"
              :title="t('settings.secrets.delete')"
              data-secret-delete
              @click.stop="openDelete(item.name)"
            >
              <Trash2 :size="14" />
            </button>
          </div>
        </div>
      </template>
    </div>

    <!-- 主密钥轮换：旧主密钥可能泄露时的处置动作。 -->
    <div class="secrets-list">
      <div class="secrets-key-row">
        <div class="secrets-key-row__text">
          <span class="secrets-key-row__label">{{ t('settings.secrets.rotate.label') }}</span>
          <span class="secrets-key-row__desc">{{ t('settings.secrets.rotate.desc') }}</span>
        </div>
        <button
          class="fbtn"
          type="button"
          :disabled="rotating"
          data-secrets-rotate-key
          @click="rotateKey"
        >
          <RefreshCw :size="14" />
          {{ t('settings.secrets.rotate.action') }}
        </button>
      </div>
    </div>

    <div class="secrets-info">
      <ShieldCheck :size="16" class="secrets-info__icon" />
      <div>
        <strong>{{ t('settings.secrets.infoTitle') }}</strong>{{ t('settings.secrets.infoBody') }}
      </div>
    </div>

    <ModalDialog :open="editorOpen" :title="editorMode === 'add' ? t('settings.secrets.addTitle') : t('settings.secrets.editTitle')" @close="closeEditor">
      <div class="secrets-modal">
        <div class="field" :class="{ 'field--invalid': !!errors.name }">
          <label class="field__label" for="secret-name-input">{{ t('settings.secrets.nameLabel') }}</label>
          <input
            id="secret-name-input"
            class="field__input field__input--mono"
            type="text"
            autocomplete="off"
            spellcheck="false"
            placeholder="OPENAI_API_KEY"
            :value="form.name"
            @input="onNameInput"
          />
          <span class="field__hint">
            {{ editorMode === 'add' ? t('settings.secrets.nameHintAdd') : t('settings.secrets.nameHintEdit') }}
          </span>
          <span v-if="errors.name" class="field__error">
            <AlertCircle :size="12" />
            <span>{{ errors.name }}</span>
          </span>
        </div>

        <div class="field">
          <label class="field__label" for="secret-desc-input">{{ t('settings.secrets.descLabel') }}</label>
          <input
            id="secret-desc-input"
            v-model="form.description"
            class="field__input"
            type="text"
            autocomplete="off"
            :placeholder="t('settings.secrets.descPlaceholder')"
          />
          <span v-if="editorMode === 'add'" class="field__hint">{{ t('settings.secrets.descHint') }}</span>
        </div>

        <template v-if="editorMode === 'edit'">
          <div class="divider"></div>
          <div class="section-label">{{ t('settings.secrets.resetValueSection') }}</div>
        </template>

        <div class="field" :class="{ 'field--invalid': !!errors.value }">
          <label v-if="editorMode === 'add'" class="field__label" for="secret-value-input">{{ t('settings.secrets.valueLabel') }}</label>
          <div class="secret-value-row">
            <input
              id="secret-value-input"
              v-model="form.value"
              class="field__input"
              :type="showValue ? 'text' : 'password'"
              autocomplete="new-password"
              :placeholder="editorMode === 'add' ? t('settings.secrets.valuePlaceholderAdd') : t('settings.secrets.valuePlaceholderEdit')"
              @keydown.enter="saveEditor"
            />
            <button
              class="icon-btn"
              type="button"
              :title="t('settings.secrets.toggleValue')"
              :aria-label="t('settings.secrets.toggleValue')"
              @click="showValue = !showValue"
            >
              <EyeOff v-if="showValue" :size="14" />
              <Eye v-else :size="14" />
            </button>
          </div>
          <span class="field__hint">
            {{ editorMode === 'add' ? t('settings.secrets.valueHintAdd') : t('settings.secrets.valueHintEdit') }}
          </span>
          <span v-if="errors.value" class="field__error">
            <AlertCircle :size="12" />
            <span>{{ errors.value }}</span>
          </span>
        </div>
      </div>
      <template #footer>
        <button class="fbtn" type="button" :disabled="saving" @click="closeEditor">{{ t('settings.secrets.cancel') }}</button>
        <button class="fbtn fbtn-primary" type="button" :disabled="saving" data-secrets-save @click="saveEditor">
          {{ t('settings.secrets.save') }}
        </button>
      </template>
    </ModalDialog>
  </div>
</template>

<script setup lang="ts">
import '@/assets/modal-footer-btn.css'
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertCircle, Eye, EyeOff, KeyRound, Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from 'lucide-vue-next'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { apiDelete, apiGet, apiPost, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'

const emit = defineEmits<{
  /** 清单变了（新增、改名、删除）——抽屉里的摘要行要重新取数。 */
  changed: []
}>()

interface SecretMeta {
  name: string
  description: string
  updatedAt: string
}

// Mirrors internal/secretstore reservedNames. Keep the two lists aligned so a
// reserved name is caught before the round trip; the server re-checks anyway.
const RESERVED_NAMES = new Set([
  'PATH', 'HOME', 'SHELL', 'PWD', 'OLDPWD', 'USER', 'LOGNAME', 'TMPDIR', 'IFS', 'ENV',
  'BASH_ENV', 'TERM', 'LD_PRELOAD', 'LD_LIBRARY_PATH', 'LD_AUDIT',
  'DYLD_INSERT_LIBRARIES', 'DYLD_LIBRARY_PATH', 'DYLD_FRAMEWORK_PATH',
  'NODE_OPTIONS', 'NODE_PATH', 'PYTHONPATH', 'PYTHONSTARTUP', 'PYTHONHOME',
  'PERL5OPT', 'PERL5LIB', 'RUBYOPT', 'RUBYLIB',
  'GIT_SSH_COMMAND', 'GIT_EXEC_PATH', 'GIT_ASKPASS', 'SSH_AUTH_SOCK',
  'JAVA_TOOL_OPTIONS', '_JAVA_OPTIONS', 'CLASSPATH',
  'SYSTEMROOT', 'COMSPEC', 'PATHEXT',
])

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()

const secrets = ref<SecretMeta[]>([])
const loading = ref(false)
const loaded = ref(false)

const editorOpen = ref(false)
const editorMode = ref<'add' | 'edit'>('add')
const originalName = ref('')
const form = reactive({ name: '', description: '', value: '' })
const errors = reactive({ name: '', value: '' })
const showValue = ref(false)
const saving = ref(false)

const deleting = ref(false)
const rotating = ref(false)

function errText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

async function load() {
  loading.value = true
  try {
    const resp = await apiGet<{ secrets: SecretMeta[] }>('/api/secrets')
    secrets.value = resp.secrets ?? []
    loaded.value = true
  } catch (err) {
    appLog.w('secrets: load failed', err)
    toast.show(t('settings.secrets.loadFailed', { error: errText(err) }), { type: 'error', duration: 4000 })
  } finally {
    loading.value = false
  }
}

function formatUpdated(raw: string): string {
  return raw ? raw.slice(0, 16) : ''
}

function resetErrors() {
  errors.name = ''
  errors.value = ''
}

function openAdd() {
  editorMode.value = 'add'
  originalName.value = ''
  form.name = ''
  form.description = ''
  form.value = ''
  showValue.value = false
  resetErrors()
  editorOpen.value = true
}

function openEdit(item: SecretMeta) {
  editorMode.value = 'edit'
  originalName.value = item.name
  form.name = item.name
  form.description = item.description
  form.value = ''
  showValue.value = false
  resetErrors()
  editorOpen.value = true
}

function closeEditor() {
  if (saving.value) return
  editorOpen.value = false
}

function onNameInput(e: Event) {
  const input = e.target as HTMLInputElement
  const upper = input.value.toUpperCase()
  form.name = upper
  input.value = upper
  errors.name = ''
}

function validateName(name: string): string {
  if (!name) return t('settings.secrets.errNameRequired')
  if (name.length > 128) return t('settings.secrets.errNameTooLong')
  if (!/^[A-Z_][A-Z0-9_]*$/.test(name)) return t('settings.secrets.errNameFormat')
  if (RESERVED_NAMES.has(name)) return t('settings.secrets.errNameReserved')
  if (editorMode.value === 'add' && secrets.value.some(s => s.name === name)) {
    return t('settings.secrets.errNameExists')
  }
  if (editorMode.value === 'edit' && name !== originalName.value && secrets.value.some(s => s.name === name)) {
    return t('settings.secrets.errNameExists')
  }
  return ''
}

function validateValue(value: string, required: boolean): string {
  if (required && !value) return t('settings.secrets.errValueRequired')
  if (value.includes('\u0000')) return t('settings.secrets.errValueNul')
  return ''
}

function applyServerError(err: unknown, name: string) {
  const msgKey = (err as { msgKey?: string })?.msgKey
  if (msgKey === 'SecretNameExists' || msgKey === 'InvalidSecretName' || msgKey === 'ReservedSecretName') {
    errors.name = errText(err)
    return true
  }
  if (msgKey === 'InvalidSecretValue') {
    errors.value = errText(err)
    return true
  }
  appLog.w('secrets: save failed', err, { name })
  toast.show(t('settings.secrets.saveFailed', { error: errText(err) }), { type: 'error', duration: 4000 })
  return false
}

async function saveEditor() {
  if (saving.value) return
  resetErrors()
  const name = form.name.trim()
  const description = form.description.trim()
  const value = form.value

  const nameErr = validateName(name)
  const valueErr = validateValue(value, editorMode.value === 'add')
  errors.name = nameErr
  errors.value = valueErr
  if (nameErr || valueErr) return

  saving.value = true
  try {
    if (editorMode.value === 'add') {
      await apiPost<SecretMeta>('/api/secrets', { name, description, value })
    } else {
      await apiPut<SecretMeta>(`/api/secrets/${encodeURIComponent(originalName.value)}`, {
        name,
        description,
        value,
      })
    }
    editorOpen.value = false
    await load()
    emit('changed')
    if (editorMode.value === 'add') {
      toast.show(t('settings.secrets.saved', { name }))
    } else {
      toast.show(t(value ? 'settings.secrets.savedValue' : 'settings.secrets.savedMeta'))
    }
  } catch (err) {
    applyServerError(err, name)
  } finally {
    saving.value = false
  }
}

/**
 * Deleting a credential is a plain yes/no question, so it asks through the
 * shared confirm dialog. It used to open a ModalDialog of its own — the same
 * question in the bigger card shell, with its own footer buttons.
 */
async function openDelete(name: string) {
  if (deleting.value) return
  const ok = await dialog.confirm(t('settings.secrets.deleteConfirm', { name }), {
    title: t('settings.secrets.deleteTitle'),
    confirmText: t('settings.secrets.delete'),
    cancelText: t('settings.secrets.cancel'),
    dangerous: true,
  })
  if (!ok) return
  deleting.value = true
  try {
    await apiDelete(`/api/secrets/${encodeURIComponent(name)}`)
    await load()
    emit('changed')
    toast.show(t('settings.secrets.deleted', { name }))
  } catch (err) {
    appLog.w('secrets: delete failed', err)
    toast.show(t('settings.secrets.deleteFailed', { error: errText(err) }), { type: 'error', duration: 4000 })
  } finally {
    deleting.value = false
  }
}

/**
 * 轮换主密钥：换一把新密钥并把全部凭证重新加密，旧密钥文件里不再留旧钥匙。
 * 是个不可撤销的动作，先弹确认框再调用后端，值本身全程不经过界面。
 */
async function rotateKey() {
  if (rotating.value) return
  const ok = await dialog.confirm(t('settings.secrets.rotate.confirm'), {
    title: t('settings.secrets.rotate.title'),
    confirmText: t('settings.secrets.rotate.action'),
    cancelText: t('settings.secrets.cancel'),
    dangerous: true,
  })
  if (!ok) return
  rotating.value = true
  try {
    const resp = await apiPost<{ rotated: number }>('/api/secrets/rotate-key', {})
    toast.show(t('settings.secrets.rotate.done', { count: resp.rotated ?? 0 }))
  } catch (err) {
    appLog.w('secrets: rotate key failed', err)
    toast.show(t('settings.secrets.rotate.failed', { error: errText(err) }), { type: 'error', duration: 4000 })
  } finally {
    rotating.value = false
  }
}

onMounted(() => {
  void load()
})
</script>

<style scoped>
.secrets-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  /* 抽屉正文自带的留白：bs-body 自己没有内边距（见 BottomSheet），
     这里对齐 AgentAboutDrawer 的内缩。 */
  padding: var(--space-6) var(--space-7);
}

/* 清单是一块带描边的行列表（抽屉里不用 SettingsCard：卡底和抽屉面板
   同为 --bg-secondary，会看不出边界）。 */
.secrets-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.secrets-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-6);
}
.secrets-head__desc {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-muted);
}

.secret-row {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-5) var(--space-7);
  position: relative;
  cursor: pointer;
}
.secret-row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: calc(16 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}
@media (hover: hover) {
  .secret-row:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
}
.secret-row__icon {
  width: calc(30 * var(--dp));
  height: calc(30 * var(--dp));
  border-radius: var(--radius-sm);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
  flex-shrink: 0;
}
.secret-row__main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.secret-row__name {
  font-family: var(--font-mono);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.secret-row__desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.secret-row__meta {
  font-size: var(--font-size-xs);
  color: var(--text-hint);
  white-space: nowrap;
  flex-shrink: 0;
}
.secret-row__actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
}

.secrets-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-9) var(--space-7);
  text-align: center;
  color: var(--text-muted);
}
.secrets-empty__icon {
  width: calc(48 * var(--dp));
  height: calc(48 * var(--dp));
  border-radius: var(--radius-full);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-tertiary);
  color: var(--text-muted);
}
.secrets-empty__title {
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.secrets-empty__desc {
  font-size: var(--font-size-sm);
  max-width: calc(300 * var(--dp));
  line-height: var(--line-height-normal);
}

.secrets-key-row {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-5) var(--space-7);
}
.secrets-key-row__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}
.secrets-key-row__label {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.secrets-key-row__desc {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}
.secrets-key-row .fbtn {
  flex-shrink: 0;
}

.secrets-info {
  display: flex;
  gap: var(--space-5);
  padding: var(--space-6) var(--space-7);
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--color-info) 7%, var(--bg-secondary));
  border: 1px solid color-mix(in srgb, var(--color-info) 22%, transparent);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  line-height: var(--line-height-normal);
}
.secrets-info__icon {
  color: var(--color-info);
  flex-shrink: 0;
  margin-top: calc(2 * var(--dp));
}
.secrets-info strong {
  color: var(--text-primary);
  font-weight: var(--font-weight-semibold);
}

.secrets-modal {
  display: flex;
  flex-direction: column;
  gap: var(--space-6);
  padding: var(--space-7);
  font-size: var(--font-size-md);
}
.field {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.field__label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.field__hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}
.field__input {
  width: 100%;
  height: calc(32 * var(--dp));
  padding: 0 var(--space-6);
  font-size: var(--font-size-md);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  outline: none;
}
.field__input:focus {
  border-color: var(--accent-color);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent-color) 20%, transparent);
}
.field__input--mono {
  font-family: var(--font-mono);
  text-transform: uppercase;
}
.field--invalid .field__input {
  border-color: var(--color-red);
}
.field__error {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--color-red);
}
.secret-value-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}
.secret-value-row .field__input {
  flex: 1;
}
.divider {
  height: 0.5px;
  background: var(--border-color);
  margin: var(--space-1) 0;
}
.section-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
}
</style>
