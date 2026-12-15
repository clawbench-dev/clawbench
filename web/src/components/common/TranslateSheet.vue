<template>
  <!-- The Android native selection menu has nowhere to show a translation: the
       menu dismisses as soon as an item is tapped, so the answer would have to
       appear in a UI we do not draw. This sheet is that display place — the
       same bottom sheet the app uses for every other picker, carrying the
       toolbar's own translation panel inside it so the result reads exactly as
       it does on the desktop bar (language chips, translated text, copy). -->
  <BottomSheet
    :open="open"
    auto
    size="wide"
    :title="t('quoteBar.translate')"
    class="qts-overlay"
    @close="emit('close')"
  >
    <template #header>
      <Languages :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ t('quoteBar.translate') }}</span>
    </template>

    <div class="qts-body">
      <!-- The source snippet: the sheet is about one selection, and after the
           native menu closes this is the only place the words still appear. -->
      <div v-if="text" class="qts-source">{{ text }}</div>

      <!-- In flight: the panel is reserved before the reply arrives, the same
           treatment the toolbar got, so a press on 翻译 is visibly doing
           something during the multi-second model call. -->
      <div v-if="translating" class="qts-panel qts-panel--busy">
        <div class="qts-loading">
          <LoadingIndicator size="sm" inline />
          <span>{{ t('quoteBar.translating') }}</span>
        </div>
      </div>

      <div v-else-if="translations.length" class="qts-panel">
        <div v-if="translations.length > 1" class="qts-langs">
          <button
            v-for="tr in translations"
            :key="tr.code"
            type="button"
            class="qts-lang"
            :class="{ 'is-active': tr.code === activeLang }"
            @click="activeLang = tr.code"
          >{{ tr.label }}</button>
        </div>
        <span v-else class="qts-lang">{{ translations[0].label }}</span>
        <div class="qts-text">{{ activeTranslation?.text || '' }}</div>
        <CopyButton
          :text="activeTranslation?.text || ''"
          class="qts-copy"
          :title-key="'common.copy'"
        />
      </div>

      <div v-else-if="error" class="qts-empty">{{ error }}</div>
    </div>
  </BottomSheet>
</template>

<script setup lang="ts">
/**
 * Translation result sheet (mobile).
 *
 * The desktop flow shows the translation inline under the toolbar's actions;
 * here the entry point is the Android native text-selection menu, which cannot
 * host arbitrary content. This component performs the same request as the
 * toolbar (`onTranslateClick` in QuoteQuestionBar) so both paths agree on the
 * target languages, the busy state and the failure caption.
 */
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Languages } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { TRANSLATE_TIMEOUT_MS } from '@/utils/apiTimeouts'
import { translationTargets, NATIVE_LANG_LABELS } from '@/utils/textLanguage'

const props = defineProps({
  open: Boolean,
  text: { type: String, default: '' },
})
const emit = defineEmits(['close'])

const { t, locale } = useI18n()

interface SheetLang { code: string; label?: string }
interface SheetTranslation { code: string; label: string; text: string }

const translating = ref(false)
/** code → translation, in the order the languages were resolved. */
const translations = ref<SheetTranslation[]>([])
const activeLang = ref('')
/**
 * Why the last attempt failed (instead of a generic "translation failed"
 * caption): shown ONCE, in the panel — the toast is gone, since the panel is
 * already on screen and the old code showed both.
 */
const error = ref('')

const activeTranslation = computed(
  () => translations.value.find((tr: SheetTranslation) => tr.code === activeLang.value) ?? translations.value[0] ?? null,
)

/** Bumped whenever a request goes stale (sheet closed, text changed), so a
 *  late reply cannot overwrite the panel. */
let translateSeq = 0

/** Language codes the server accepts, cached for the session. */
const serverLangs = ref<SheetLang[]>([])
let langsPromise: Promise<SheetLang[]> | null = null

function loadServerLangs() {
  if (serverLangs.value.length) return Promise.resolve(serverLangs.value)
  if (!langsPromise) {
    langsPromise = apiGet<{ langs?: SheetLang[] }>('/api/ai/translate/langs')
      .then((res) => {
        const langs: SheetLang[] = Array.isArray(res?.langs) ? res.langs : []
        if (langs.length) serverLangs.value = langs
        return langs
      })
      .catch((e) => {
        appLog.w('TranslateSheet', 'load translate langs failed', e)
        return []
      })
  }
  return langsPromise
}

/** Native language name for a code — the same table the toolbar uses: a chip
 *  names a language inside a translation, so it must read in that language. */
function langLabelOf(code: string): string {
  return (NATIVE_LANG_LABELS as Record<string, string>)[code]
    ?? serverLangs.value.find((l: SheetLang) => l.code === code)?.label
    ?? code
}

async function runTranslate() {
  const text = props.text || ''
  if (!text || translating.value) return
  translations.value = []
  activeLang.value = ''
  error.value = ''
  translating.value = true
  const seq = ++translateSeq
  try {
    const langs = await loadServerLangs()
    const supported = langs.map((l: SheetLang) => l.code)
    const targets = supported.length
      ? translationTargets(text, String(locale.value || 'zh'), supported)
      : [String(locale.value || 'zh')]
    // Nothing the server supports can be a target (interface language not in
    // the list and the text already in it): say so, instead of falling into
    // the generic "translation failed" caption with no request sent.
    if (!targets.length) {
      if (seq === translateSeq) error.value = t('quoteBar.translateNoTarget')
      return
    }

    // allSettled, not all: one language failing must not hide the others that
    // did succeed (a 7-language round with one 429 is not a total failure).
    const settled = await Promise.allSettled(
      targets.map(async (code) => {
        const res = await apiPost<{ translation?: { text?: string } }>('/api/ai/translate', { text, targetLang: code }, { timeoutMs: TRANSLATE_TIMEOUT_MS })
        return { code, label: langLabelOf(code), text: String(res?.translation?.text || '') } as SheetTranslation
      }),
    )
    if (seq !== translateSeq) return
    const results: SheetTranslation[] = []
    let firstError: unknown = null
    for (const r of settled) {
      if (r.status === 'fulfilled') results.push(r.value)
      else if (!firstError) firstError = r.reason
    }
    const usable = results.filter((r: SheetTranslation) => r.text)
    if (!usable.length) throw firstError instanceof Error ? firstError : new Error(t('quoteBar.translateFailed'))
    translations.value = usable
    activeLang.value = usable[0].code
  } catch (e) {
    if (seq !== translateSeq) return
    appLog.w('TranslateSheet', 'translate failed', e)
    error.value = e instanceof Error && e.message ? e.message : t('quoteBar.translateFailed')
  } finally {
    if (seq === translateSeq) translating.value = false
  }
}

// Opening starts the request; closing drops whatever is in flight and frees the
// next open to start fresh. `immediate` so a sheet that mounts already open
// (App renders this v-if-style by clearing the text) still translates.
watch(
  () => [props.open, props.text],
  ([isOpen]) => {
    translateSeq++
    translations.value = []
    activeLang.value = ''
    error.value = ''
    translating.value = false
    if (isOpen) void runTranslate()
  },
  { immediate: true },
)
</script>

<style scoped>
.qts-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
}

/* Source snippet. Read-only and clipped: a long paragraph must not push the
   translation off screen — this is context, not the point of the sheet. */
.qts-source {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--text-primary) 5%, transparent);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  max-height: calc(72 * var(--dp));
  overflow-y: auto;
}

/* Mirrors the toolbar's translation panel: the same language chips, the same
   text treatment, so the result looks identical on both platforms. */
.qts-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  align-items: flex-start;
  width: 100%;
}

.qts-panel--busy {
  min-height: calc(44 * var(--dp));
  justify-content: center;
}

.qts-loading {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.qts-langs {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  width: 100%;
}

.qts-lang {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

button.qts-lang {
  padding: 0 var(--space-2);
  height: calc(20 * var(--dp));
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  cursor: pointer;
  font: inherit;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  transition: color var(--duration-base), background var(--duration-base);
  user-select: none;
  -webkit-user-select: none;
  -webkit-touch-callout: none;
}

button.qts-lang.is-active {
  color: var(--text-primary);
  background: color-mix(in srgb, var(--text-primary) 10%, transparent);
}

@media (hover: hover) {
  button.qts-lang:hover {
    color: var(--text-secondary);
  }
}

.qts-text {
  width: 100%;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-primary);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  overflow-y: auto;
  max-height: calc(240 * var(--dp));
}

.qts-copy {
  align-self: flex-end;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--text-muted);
}

.qts-empty {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
</style>
