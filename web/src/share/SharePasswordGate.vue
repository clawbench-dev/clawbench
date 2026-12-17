<template>
  <div class="share-gate">
    <div class="share-topbar">
      <img class="share-logo" src="/logo-64.png" alt="ClawBench" />
      <h1 class="share-file-name share-gate__topbar-title">{{ t('share.password.title') }}</h1>
      <span class="share-spacer" />
      <ShareFitButton />
      <ShareThemeButton />
    </div>

    <div class="share-gate__body">
      <form class="share-gate__card" @submit.prevent="submit">
        <div class="share-gate__title">{{ t('share.password.title') }}</div>
        <div class="share-gate__sub">{{ t('share.password.desc') }}</div>

        <label class="share-gate__label" for="share-access-password">{{ t('share.password.label') }}</label>
        <input
          id="share-access-password"
          v-model="password"
          class="share-gate__input"
          type="password"
          autocomplete="current-password"
          data-role="share-password"
          :placeholder="t('share.password.placeholder')"
          :disabled="busy"
        />
        <div v-if="error" class="share-gate__error" role="alert" data-role="share-password-error">
          {{ error }}
        </div>

        <button
          class="share-gate__btn"
          type="submit"
          data-action="share-unlock"
          :disabled="busy || !password"
        >
          {{ busy ? t('share.password.submitting') : t('share.password.submit') }}
        </button>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { shareApiUrl } from './shareMode'
import ShareFitButton from './ShareFitButton.vue'
import ShareThemeButton from './ShareThemeButton.vue'

const emit = defineEmits<{ unlocked: [] }>()
const { t } = useI18n()

const password = ref('')
const busy = ref(false)
const error = ref('')

async function submit(): Promise<void> {
  if (busy.value || !password.value) return
  busy.value = true
  error.value = ''
  try {
    const resp = await fetch(shareApiUrl('unlock'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin',
      body: JSON.stringify({ password: password.value }),
    })
    if (resp.ok) {
      emit('unlocked')
      return
    }
    const data = await resp.json().catch(() => ({}))
    error.value =
      typeof data.error === 'string' && data.error
        ? data.error
        : resp.status === 429
          ? t('share.password.tooMany')
          : t('share.password.wrong')
  } catch {
    error.value = t('share.password.failed')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.share-gate {
  display: flex;
  flex-direction: column;
  min-height: 100vh;
  background: var(--bg-secondary);
}

.share-gate__body {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  justify-content: center;
  padding: var(--space-8, 20px);
}

.share-gate__topbar-title {
  margin: 0;
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.share-gate__card {
  display: flex;
  flex-direction: column;
  gap: var(--space-4, 8px);
  width: min(calc(340 * var(--dp)), 100%);
  padding: var(--space-8, 20px);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg, 14px);
  background: var(--bg-elevated, #fff);
  box-shadow: var(--shadow-md);
}

.share-gate__title { font-size: var(--font-size-lg); font-weight: 600; color: var(--text-primary); }
.share-gate__sub { font-size: var(--font-size-xs); line-height: 1.6; color: var(--text-muted); }
.share-gate__label { margin-top: var(--space-2, 4px); font-size: var(--font-size-sm); font-weight: 500; color: var(--text-primary); }
.share-gate__input {
  width: 100%;
  min-height: calc(44 * var(--dp));
  padding: 0 var(--space-5, 10px);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-family: inherit;
}
.share-gate__input:focus { outline: none; border-color: var(--accent-color); }
.share-gate__error {
  padding: var(--space-4, 8px) var(--space-5, 10px);
  border-radius: var(--radius-sm, 6px);
  background: color-mix(in srgb, var(--color-red) 10%, transparent);
  color: var(--color-red);
  font-size: var(--font-size-sm);
}
.share-gate__btn {
  margin-top: var(--space-3, 6px);
  min-height: calc(44 * var(--dp));
  border: 1px solid var(--accent-color);
  border-radius: var(--radius-sm, 6px);
  background: var(--accent-color);
  color: #fff;
  font-size: var(--font-size-sm);
  cursor: pointer;
}
.share-gate__btn:hover:not(:disabled) { background: var(--accent-hover); }
.share-gate__btn:disabled { opacity: 0.55; cursor: default; }
</style>
