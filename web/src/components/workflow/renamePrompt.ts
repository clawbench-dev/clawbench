export interface WorkflowRenamePromptLabels {
  title: string
  placeholder: string
  confirmText: string
  cancelText: string
  generateText: string
}

export interface WorkflowRenamePromptOptions {
  title: string
  value: string
  placeholder: string
  confirmText: string
  cancelText: string
  singleLine: boolean
  generateText?: string
  onGenerate?: () => Promise<string | null>
}

/**
 * 流程库与画布共用的改名弹窗参数（与会话命名同一套 dialog.prompt）。
 * 只有配置了摘要模型才带「自动命名」；生成失败/空结果交给 onError 提示。
 */
export function buildWorkflowRenamePromptOptions(input: {
  currentName: string
  summaryConfigured: boolean
  labels: WorkflowRenamePromptLabels
  generate: () => Promise<string>
  onError: (err: unknown) => void
}): WorkflowRenamePromptOptions {
  const opts: WorkflowRenamePromptOptions = {
    title: input.labels.title,
    value: input.currentName,
    placeholder: input.labels.placeholder,
    confirmText: input.labels.confirmText,
    cancelText: input.labels.cancelText,
    singleLine: true,
  }
  if (!input.summaryConfigured) return opts
  opts.generateText = input.labels.generateText
  opts.onGenerate = async () => {
    try {
      const generated = await input.generate()
      if (!generated) {
        input.onError(null)
        return null
      }
      return generated
    } catch (err) {
      input.onError(err)
      return null
    }
  }
  return opts
}
