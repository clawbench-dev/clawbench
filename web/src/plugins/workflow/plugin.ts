import { Network } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { useToast } from '@/composables/useToast'
import i18n from '@/i18n'
import { requestOpenWorkflow } from '@/components/workflow/newRequest'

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
  icon: Network,
  settingsPage: {
    group: 'dockModules',
    icon: Network,
    kind: 'flat',
  },
  panel: {
    load: () => import('@/components/workflow/WorkflowTab.vue'),
  },
  deeplinks: [
    {
      // 引用卡「跳转到来源」：切到工作流页签并打开那条流程的画布。
      // 页签懒挂载，先把打开请求 park 住（WorkflowTab 用 immediate watch 取走）。
      event: 'clawbench-open-workflow',
      handler: (detail, ctx) => {
        if (ctx.tabBlocked?.('workflow')) {
          useToast().show(i18n.global.t('workflow.tabHidden'), { type: 'info', duration: 3000 })
          return
        }
        const workflowId = String((detail as { workflowId?: unknown } | undefined)?.workflowId ?? '').trim()
        ctx.switchTab('workflow')
        if (workflowId) requestOpenWorkflow(workflowId)
      },
    },
  ],
} satisfies DockPlugin
