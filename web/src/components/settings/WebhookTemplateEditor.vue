<template>
  <div class="webhook-template" :data-settings-key="keyName">
    <div class="wt-head">
      <span class="wt-label">{{ t('settings.items.webhookBody') }}</span>
    </div>

    <!-- The editor holds the real template, not a grey placeholder: the whole
         point is that the default is visible and editable from the start. An
         empty saved body still means "default" on the server. -->
    <TaskScriptEditor
      :model-value="effectiveTemplate"
      :language="editorLanguage"
      wrap
      @update:model-value="(v: string) => emit('update:modelValue', v)"
    />

    <!-- Every placeholder with its meaning, spelled out. A row of bare chips
         makes the user guess what {{project_name}} contains. -->
    <ul class="wt-ph-list">
      <li v-for="p in placeholderDocs" :key="p.name" class="wt-ph-row">
        <code class="wt-code">{{ p.name }}</code>
        <span class="wt-ph-desc">{{ p.desc }}</span>
      </li>
    </ul>

    <div class="wt-preview">
      <div class="wt-preview-head">
        <span class="wt-preview-title">
          {{ isGet ? t('settings.items.webhookPreviewUrl') : t('settings.items.webhookPreview') }}
        </span>
        <span class="wt-preview-type">{{ isGet ? 'GET' : contentType }}</span>
      </div>
      <!-- Read-only editor, not a <pre>: the preview gets the same syntax
           highlighting as the template, and JSON is pretty-printed so the
           structure (and its line breaks) is visible. -->
      <TaskScriptEditor
        :model-value="previewText"
        :language="previewLanguage"
        disabled
        wrap
      />
    </div>

    <!-- GET carries no body, so a template that only lives in Body sends
         nothing. Say it here rather than letting the preview imply otherwise. -->
    <div v-if="isGet && !urlHasPlaceholder" class="wt-note">
      {{ t('settings.items.webhookGetNoPlaceholder') }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import TaskScriptEditor from '@/components/task/TaskScriptEditor.vue'
import {
  defaultWebhookTemplate,
  renderWebhookTemplate,
  renderWebhookURL,
  webhookContentType,
  type WebhookTemplateValues,
} from '@/utils/webhookTemplate'

/**
 * Template editor for the Webhook channel: a highlighted editor on top and the
 * exact request it would produce on the bottom, filled with a sample
 * notification. Without the preview a user has no way to tell whether their
 * `{{title}}` landed inside the quotes or next to them.
 */
const props = defineProps({
  modelValue: { type: String, default: '' },
  format: { type: String, default: 'json' },
  method: { type: String, default: 'POST' },
  url: { type: String, default: '' },
  keyName: { type: String, default: 'webhook.body' },
})
const emit = defineEmits(['update:modelValue'])

const { t } = useI18n()

// An empty body means "use the default", so the editor shows the same template
// the server would send. Typing replaces it through the normal update path.
const defaultTemplate = computed(() => defaultWebhookTemplate(props.format))
const effectiveTemplate = computed(() => props.modelValue || defaultTemplate.value)

// Switching the body format swaps the default template along with it, but only
// while the user has not written one: once there is a real template, changing
// the format must not silently overwrite their work. An empty body is left
// empty so it keeps following the format.
watch(
  () => props.format,
  (next, prev) => {
    if (!props.modelValue) return
    if (props.modelValue === defaultWebhookTemplate(prev)) {
      emit('update:modelValue', defaultWebhookTemplate(next))
    }
  },
)

// Only JSON has a grammar that matters here; form/text are plain text.
const editorLanguage = computed(() => (props.format === 'json' ? 'json' : 'plaintext'))

const contentType = computed(() => webhookContentType(props.format))

const isGet = computed(() => props.method.toUpperCase() === 'GET')
const urlHasPlaceholder = computed(() =>
  /\{\{\s*(title|body|sms_summary|project_name|project_path)\s*\}\}/.test(props.url),
)

// Kept out of the template: a literal "{{title}}" inside an interpolation
// closes the mustache early and fails to parse.
const placeholderDocs = computed(() => [
  { name: '{{title}}', desc: t('settings.items.webhookPhTitle') },
  { name: '{{body}}', desc: t('settings.items.webhookPhBody') },
  { name: '{{sms_summary}}', desc: t('settings.items.webhookPhSmsSummary') },
  { name: '{{project_name}}', desc: t('settings.items.webhookPhProjectName') },
  { name: '{{project_path}}', desc: t('settings.items.webhookPhProjectPath') },
])

const sampleValues = computed<WebhookTemplateValues>(() => ({
  title: t('settings.items.webhookPreviewTitle'),
  body: t('settings.items.webhookPreviewBody'),
  sms_summary: t('settings.items.webhookPreviewSmsSummary'),
  project_name: t('settings.items.webhookPreviewProjectName'),
  project_path: t('settings.items.webhookPreviewProjectPath'),
}))

// Shown only while the URL is still empty, so the GET preview is not blank.
const defaultUrlHint = computed(() => t('settings.items.webhookUrlExample'))

const wireText = computed(() => {
  if (isGet.value) {
    // What actually goes on the wire: the rendered URL, since GET sends no body.
    return renderWebhookURL(props.url || defaultUrlHint.value, sampleValues.value)
  }
  return renderWebhookTemplate(effectiveTemplate.value, sampleValues.value, props.format)
})

const previewText = computed(() => {
  if (isGet.value || props.format !== 'json') return wireText.value
  try {
    return JSON.stringify(JSON.parse(wireText.value), null, 2)
  } catch {
    // An unfinished template is a normal state while typing; show it as is.
    return wireText.value
  }
})

const previewLanguage = computed(() =>
  !isGet.value && props.format === 'json' ? 'json' : 'plaintext',
)
</script>

<style scoped>
.webhook-template {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  /* Left/right match a plain settings row (`--space-7`, see the card's
     `.settings-item`), because this block sits in the same card and its two
     editors are full-width boxes. With no horizontal padding they ran edge to
     edge while every row above them was inset, so on a phone the template box
     and the preview box visibly hung off the card. The editor content adds no
     inset of its own — that would stack a second one. */
  padding: var(--space-3) var(--space-7);
  border-bottom: 1px solid var(--border-color);
}

/* A template is a few lines: line numbers only add an indent (and width on a
   phone) without helping. Hiding them keeps the code flush with the block's
   own inset. */
.webhook-template :deep(.cm-gutters) {
  display: none;
}

.webhook-template :deep(.cm-content) {
  padding: var(--space-4) 0;
}

.wt-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.wt-label {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.wt-ph-list {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-1) var(--space-3);
  /* No left padding: the block already carries the row inset. */
  margin: 0;
  padding: 0;
  list-style: none;
}

.wt-ph-row {
  display: contents;
}

.wt-code {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  padding: 0 4px;
  border-radius: var(--radius-xs, 3px);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--text-primary);
  align-self: center;
  justify-self: start;
}

.wt-ph-desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  align-self: center;
  min-width: 0;
  overflow-wrap: anywhere;
}

.wt-preview {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--code-bg);
  overflow: hidden;
}

.wt-preview-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-bottom: 1px solid var(--border-color);
}

.wt-preview-title {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wt-preview-type {
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  opacity: var(--opacity-muted);
}

.wt-preview :deep(.cm-editor) {
  border: none;
  border-radius: 0;
}

.wt-preview :deep(.cm-content) {
  padding: var(--space-4) 0;
  min-height: 0;
}

/* Wrapped preview lines must not be cut off at the card edge. */
.wt-preview :deep(.cm-scroller) {
  overflow-x: hidden;
}

.wt-note {
  font-size: var(--font-size-xs);
  color: var(--color-yellow);
}
</style>
