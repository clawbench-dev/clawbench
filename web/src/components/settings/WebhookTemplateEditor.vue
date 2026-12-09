<template>
  <div class="webhook-template" :data-settings-key="keyName">
    <div class="wt-head">
      <span class="wt-label">{{ t('settings.items.webhookBody') }}</span>
      <span class="wt-hint">
        {{ t('settings.items.webhookBodyHint') }}
        <code v-for="name in placeholderNames" :key="name" class="wt-code">{{ name }}</code>
      </span>
    </div>

    <!-- The editor holds the real template, not a grey placeholder: the whole
         point is that the default is visible and editable from the start. An
         empty saved body still means "default" on the server. -->
    <TaskScriptEditor
      :model-value="effectiveTemplate"
      :language="editorLanguage"
      @update:model-value="(v: string) => emit('update:modelValue', v)"
    />

    <div class="wt-preview">
      <div class="wt-preview-head">
        <span class="wt-preview-title">
          {{ isGet ? t('settings.items.webhookPreviewUrl') : t('settings.items.webhookPreview') }}
        </span>
        <span class="wt-preview-type">{{ isGet ? 'GET' : contentType }}</span>
      </div>
      <pre class="wt-preview-body">{{ rendered }}</pre>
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

// Kept out of the template: a literal "{{title}}" inside an interpolation
// closes the mustache early and fails to parse.
const placeholderNames = ['{{title}}', '{{body}}']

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
const urlHasPlaceholder = computed(() => /\{\{\s*(title|body)\s*\}\}/.test(props.url))

// Shown only while the URL is still empty, so the GET preview is not blank.
const defaultUrlHint = computed(() => t('settings.items.webhookUrlExample'))

const rendered = computed(() => {
  const title = t('settings.items.webhookPreviewTitle')
  const body = t('settings.items.webhookPreviewBody')
  if (isGet.value) {
    // What actually goes on the wire: the rendered URL, since GET sends no body.
    return renderWebhookURL(props.url || defaultUrlHint.value, title, body)
  }
  return renderWebhookTemplate(effectiveTemplate.value, title, body, props.format)
})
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
     and the preview box visibly hung off the card. */
  padding: var(--space-3) var(--space-7);
  border-bottom: 1px solid var(--border-color);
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

.wt-hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wt-code {
  font-family: var(--font-mono);
  padding: 0 4px;
  border-radius: var(--radius-xs, 3px);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--text-primary);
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

.wt-preview-body {
  margin: 0;
  padding: var(--space-3);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: 1.6;
  color: var(--text-primary);
  white-space: pre-wrap;
  word-break: break-all;
  max-height: 240px;
  overflow: auto;
}

.wt-note {
  font-size: var(--font-size-xs);
  color: var(--warning-color, var(--text-muted));
}
</style>
