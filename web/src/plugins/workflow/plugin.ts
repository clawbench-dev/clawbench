import { Workflow } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'

/**
 * Workflow: a graph editor in the dock plus "runs" that live in the ordinary
 * session list (a run IS a chat session, `session_type = 'workflow'`).
 *
 * The dock panel only owns the flow library and the canvas; nothing here polls
 * a running workflow — the run's progress is drawn by the session list row and
 * the run panel, both driven by the session's own live stream.
 */
export default {
  id: 'workflow',
  order: 55,
  titleKey: 'nav.workflow',
  descriptionKey: 'settings.dockPlugins.desc.workflow',
  group: 'project',
  closable: true,
  settingsCategory: 'workflow',
  icon: Workflow,
  settingsPage: {
    group: 'dockModules',
    icon: Workflow,
    kind: 'flat',
  },
  panel: {
    load: () => import('@/components/workflow/WorkflowTab.vue'),
  },
} satisfies DockPlugin
