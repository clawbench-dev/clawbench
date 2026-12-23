import type { CategoryEntry } from '@/components/settings/settingsFieldMap'

/**
 * Settings fields for the workflow feature's own settings page (`workflow`).
 *
 * Everything here is server-side because it caps what the ENGINE does, not
 * what one device displays: a per-device copy would let two browsers disagree
 * about how many tokens a run is allowed to burn.
 */
export default [
  { type: 'item', spec: { labelKey: 'settings.items.workflowConcurrency', descriptionKey: 'settings.items.workflowConcurrencyDesc', key: 'workflow.concurrency', type: 'number', source: 'server', min: 1, max: 10, sectionHeader: 'settings.items.workflowLimitsSection' } },
  { type: 'item', spec: { labelKey: 'settings.items.workflowRunTimeout', descriptionKey: 'settings.items.workflowRunTimeoutDesc', key: 'workflow.run_timeout_min', type: 'number', source: 'server', min: 5, max: 1440, sectionHeader: 'settings.items.workflowLimitsSection' } },
  { type: 'item', spec: { labelKey: 'settings.items.workflowCronWaitTimeout', descriptionKey: 'settings.items.workflowCronWaitTimeoutDesc', key: 'workflow.cron_wait_timeout_min', type: 'number', source: 'server', min: 1, max: 1440, sectionHeader: 'settings.items.workflowLimitsSection' } },
] satisfies CategoryEntry[]
