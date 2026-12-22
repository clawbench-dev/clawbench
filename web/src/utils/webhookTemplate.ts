/**
 * Webhook request-template helpers, mirroring internal/push/webhook.
 *
 * The template is plain text with `{{title}}` / `{{body}}` / `{{sms_summary}}` / `{{project_name}}`
 * / `{{project_path}}` placeholders. How a value is escaped depends on the body
 * format, so the same template stays valid JSON / form / plain text without the
 * user escaping anything by hand.
 *
 * Keep in sync with internal/push/webhook/push.go (render / escapeJSON /
 * escaper / DefaultWebhookBody). A drift here only affects the preview, never
 * what is actually sent — but a preview that disagrees with the wire is worse
 * than no preview, so the rules are deliberately identical.
 */
const PLACEHOLDER = /\{\{\s*(title|body|sms_summary|project_name|project_path)\s*\}\}/g

export interface WebhookTemplateValues {
  title: string
  body: string
  sms_summary: string
  project_name: string
  project_path: string
}

export function emptyWebhookValues(): WebhookTemplateValues {
  return { title: '', body: '', sms_summary: '', project_name: '', project_path: '' }
}

export function defaultWebhookTemplate(format: string): string {
  switch (format) {
    case 'form':
      return 'title={{title}}&body={{body}}'
    case 'text':
      return '{{title}}\n\n{{body}}'
    default:
      return '{"title":"{{title}}","body":"{{body}}"}'
  }
}

export function webhookContentType(format: string): string {
  switch (format) {
    case 'form':
      return 'application/x-www-form-urlencoded'
    case 'text':
      return 'text/plain; charset=utf-8'
    default:
      return 'application/json'
  }
}

/** JSON string escaping without the surrounding quotes (the template has those). */
function escapeJSON(value: string): string {
  return JSON.stringify(value).slice(1, -1)
}

/**
 * Form encoding: match Go's url.QueryEscape, which turns a space into "+" and
 * also escapes !'()* (encodeURIComponent leaves them). Semantically equal, but
 * the preview should show the same bytes the server will send.
 */
function escapeForm(value: string): string {
  return encodeURIComponent(value)
    .replace(/[!'()*]/g, (c) => '%' + c.charCodeAt(0).toString(16).toUpperCase())
    .replace(/%20/g, '+')
}

function escaper(format: string): (value: string) => string {
  if (format === 'form') return escapeForm
  if (format === 'text') return (value) => value
  return escapeJSON
}

function renderWith(
  template: string,
  values: WebhookTemplateValues,
  escape: (value: string) => string,
): string {
  return template.replace(PLACEHOLDER, (_match, name: string) =>
    escape(values[name as keyof WebhookTemplateValues] ?? ''),
  )
}

/**
 * Render the template with one sample notification. A single pass matters: a
 * title that itself contains "{{body}}" must not pull the body in.
 */
export function renderWebhookTemplate(
  template: string,
  values: WebhookTemplateValues,
  format: string,
): string {
  return renderWith(template, values, escaper(format))
}

/**
 * Substitute placeholders in the URL, escaping by position: a path segment and a
 * query value need different rules (an unescaped "&" or "#" would split or
 * truncate the query). Mirrors renderURL in internal/push/webhook.
 */
export function renderWebhookURL(url: string, values: WebhookTemplateValues): string {
  const queryAt = url.indexOf('?')
  if (queryAt >= 0) {
    return (
      renderWith(url.slice(0, queryAt), values, encodeURIComponent) +
      renderWith(url.slice(queryAt), values, escapeForm)
    )
  }
  return renderWith(url, values, encodeURIComponent)
}
