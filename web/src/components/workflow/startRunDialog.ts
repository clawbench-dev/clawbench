/**
 * 点「运行」时的初始输入弹窗（画布「运行」与新建会话里选流程共用一处）。
 *
 * 初始输入是节点里 `{{input}}` 的来源。流程里没有节点用到 input（usesInput
 * 为 false）时不弹窗——填了也没处去，直接开跑。弹窗留空也允许（空串 = 不填，
 * 直接开始），所以用 useDialog().prompt 的 allowEmpty；返回 null 表示取消。
 */
import i18n from '@/i18n'
import { useDialog } from '@/composables/useDialog'

export async function askWorkflowRunInput(usesInput: boolean): Promise<string | null> {
  if (!usesInput) return ''
  const t = i18n.global.t
  const dialog = useDialog()
  const input = await dialog.prompt(t('workflow.run.startCardTitle'), {
    placeholder: t('workflow.run.inputPlaceholder'),
    confirmText: t('workflow.run.startRun'),
    cancelText: t('common.cancel'),
    enterInsertsNewline: true,
    allowEmpty: true,
    hint: t('workflow.run.startDialogHint'),
  })
  if (input === null) return null
  return input.trim()
}
