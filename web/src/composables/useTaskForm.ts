import { ref, type Ref } from 'vue'
import { apiPost, apiPut } from '@/utils/api'

interface UseTaskFormOptions {
  mode: Ref<string>
  onSuccess: (taskId: number) => void
}

/** Map a server error message to the correct form field, or return '' for formError */
function mapServerError(error: string): { field?: string; message: string } {
  const lower = error.toLowerCase()
  if (lower.includes('cron') || lower.includes('frequency') || lower.includes('schedule')) {
    return { field: 'cronExpr', message: error }
  }
  if (lower.includes('agent')) {
    return { field: 'agentId', message: error }
  }
  if (lower.includes('name')) {
    return { field: 'name', message: error }
  }
  if (lower.includes('prompt')) {
    return { field: 'prompt', message: error }
  }
  return { message: error }
}

export function useTaskForm(options: UseTaskFormOptions) {
  const { mode, onSuccess } = options

  const saving = ref(false)
  const formError = ref('')

  const form = ref({
    id: 0,
    name: '',
    cronExpr: '',
    agentId: '',
    prompt: '',
    repeatMode: 'unlimited',
    maxRuns: 0,
    // Trigger mode: 'cron' (default), 'event', 'email' or 'webhook'.
    triggerMode: 'cron',
    // The per-task webhook token (webhook mode). Read-only here: the server
    // generates it on create and the regenerate action rotates it.
    webhookToken: '',
    // Comma-separated forge event subscription (event mode). The watched
    // repository is always the project's binding, so it is not form state.
    eventTypes: '',
    // Email trigger (email mode): the watched mailbox and the substring gates.
    // Every non-empty gate must match; empty means "do not constrain".
    mailAccountId: 0,
    mailFolder: '',
    mailFrom: '',
    mailSubject: '',
    mailBody: '',
    mailHasAttachment: false,
    // Optional gating shell script (every trigger kind). Runs before the AI
    // call as a gate: exit 0 runs the AI, anything else skips the run. Its
    // result is available to the prompt as {{code}} / {{stdout}} / {{stderr}} /
    // {{output}}, and the trigger's fields are exposed to the script as
    // CLAWBENCH_* environment variables.
    script: '',
    // Script timeout in seconds. Kept as '' so the input renders empty (the
    // 300s default is shown as a placeholder instead, mirroring how maxRuns
    // treats "unset"); '' coerces to 0 in submit(), the backend's "use the
    // default" sentinel.
    scriptTimeout: '' as number | string,
    // In-chat mode: run inside this existing conversation instead of creating
    // a "⏰ <task name>" session per run. Empty = standalone (the default).
    targetSessionId: '',
    // 执行内容（规格 7.4 / 12.9）：'prompt' 沿用现有路径，'workflow' 交给工作流
    // 引擎。工作流任务不填智能体、也不绑会话——由流程的节点自己决定。
    targetKind: 'prompt' as 'prompt' | 'workflow',
    workflowId: '',
  })

  const errors = ref<Record<string, string>>({})

  /** Initialize form from task data (called on mount or when task changes) */
  function init(taskData?: Record<string, unknown>) {
    errors.value = {}
    formError.value = ''

    if (taskData) {
      form.value = {
        id: (taskData.id as number) || 0,
        name: (taskData.name as string) || '',
        cronExpr: (taskData.cronExpr as string) || '',
        agentId: (taskData.agentId as string) || '',
        prompt: (taskData.prompt as string) || '',
        repeatMode: (taskData.repeatMode as string) || 'unlimited',
        maxRuns: (taskData.maxRuns as number) || 0,
        triggerMode: (taskData.triggerMode as string) || 'cron',
        webhookToken: (taskData.webhookToken as string) || '',
        eventTypes: (taskData.eventTypes as string) || '',
        mailAccountId: (taskData.mailAccountId as number) || 0,
        mailFolder: (taskData.mailFolder as string) || '',
        mailFrom: (taskData.mailFrom as string) || '',
        mailSubject: (taskData.mailSubject as string) || '',
        mailBody: (taskData.mailBody as string) || '',
        mailHasAttachment: (taskData.mailHasAttachment as boolean) || false,
        script: (taskData.script as string) || '',
        // A stored 0 is the backend default, so it is shown as an empty field
        // (with the 300s placeholder) rather than a literal "0".
        scriptTimeout: (taskData.scriptTimeout as number) || '',
        targetSessionId: (taskData.targetSessionId as string) || '',
        targetKind: (taskData.targetKind as string) === 'workflow' ? 'workflow' : 'prompt',
        workflowId: (taskData.workflowId as string) || '',
      }
    } else {
      form.value = {
        id: 0,
        name: '',
        cronExpr: '',
        agentId: '',
        prompt: '',
        repeatMode: 'unlimited',
        maxRuns: 0,
        triggerMode: 'cron',
        webhookToken: '',
        eventTypes: '',
        mailAccountId: 0,
        mailFolder: '',
        mailFrom: '',
        mailSubject: '',
        mailBody: '',
        mailHasAttachment: false,
        script: '',
        scriptTimeout: '',
        targetSessionId: '',
        targetKind: 'prompt',
        workflowId: '',
      }
    }
  }

  function validate(): boolean {
    const e: Record<string, string> = {}
    if (!form.value.name.trim()) e.name = 'task.form.nameRequired'
    if (form.value.targetKind === 'workflow') {
      // A workflow task has no agent; it must name an existing flow instead.
      if (!form.value.workflowId) e.workflowId = 'task.form.workflowRequired'
    } else if (!form.value.agentId) {
      e.agentId = 'task.form.agentRequired'
    }
    // For a workflow task the prompt is the run's {{input}} and may be empty.
    if (form.value.targetKind !== 'workflow' && !form.value.prompt.trim()) e.prompt = 'task.form.promptRequired'
    // A timeout is only meaningful as a non-negative whole number of seconds;
    // a negative or fractional value would be rejected (or silently truncated)
    // by the backend, so catch it here instead. An empty input coerces to 0,
    // which is valid and means "use the backend default". The script (and so
    // this field) is available for every trigger kind.
    const timeout = Number(form.value.scriptTimeout)
    if (!Number.isInteger(timeout) || timeout < 0) {
      e.scriptTimeout = 'task.form.scriptTimeoutInvalid'
    }
    errors.value = e
    return Object.keys(e).length === 0
  }

  async function submit(): Promise<void> {
    if (!validate()) return
    if (saving.value) return
    saving.value = true
    formError.value = ''

    const isEvent = form.value.triggerMode === 'event'
    const isEmail = form.value.triggerMode === 'email'
    const isWebhook = form.value.triggerMode === 'webhook'
    const payload = {
      name: form.value.name,
      // An event task has no cron schedule; send an empty expression so the
      // server does not synthesize a meaningless one.
      cron_expr: isEvent || isEmail || isWebhook ? '' : (form.value.cronExpr || '0 9 * * *'),
      agent_id: form.value.targetKind === 'workflow' ? '' : form.value.agentId,
      prompt: form.value.prompt,
      target_kind: form.value.targetKind,
      workflow_id: form.value.targetKind === 'workflow' ? form.value.workflowId : '',
      repeat_mode: form.value.repeatMode,
      max_runs: form.value.maxRuns,
      trigger_mode: form.value.triggerMode,
      event_types: isEvent ? form.value.eventTypes : '',
      // A gating script is available for every trigger kind: cron runs it when
      // the schedule fires, an email task after its mailbox conditions pass, an
      // event task after the subscription matches.
      script: form.value.script,
      // 0 means "use the backend default" (300s); an empty input coerces to 0.
      script_timeout: Number(form.value.scriptTimeout) || 0,
      // Mail fields are only meaningful in email mode; sending them in other
      // modes would leave stale gates behind after switching back.
      mail_account_id: isEmail ? form.value.mailAccountId : 0,
      mail_folder: isEmail ? form.value.mailFolder : '',
      mail_from: isEmail ? form.value.mailFrom.trim() : '',
      mail_subject: isEmail ? form.value.mailSubject.trim() : '',
      mail_body: isEmail ? form.value.mailBody.trim() : '',
      mail_has_attachment: isEmail ? form.value.mailHasAttachment : false,
      // In-chat binding. Empty is sent explicitly so clearing the field on an
      // edit switches the task back to standalone execution.
      target_session_id: form.value.targetSessionId || '',
    }

    try {
      let result: Record<string, unknown>
      if (mode.value === 'create') {
        result = await apiPost('/api/tasks', payload)
      } else {
        result = await apiPut(`/api/tasks/${form.value.id}`, payload)
      }
      const res = result as unknown as Record<string, unknown>
      const task = res.task as Record<string, unknown> | undefined
      onSuccess(task?.id as number)
    } catch (err: unknown) {
      const message = (err as { message?: string })?.message || 'common.networkError'
      const mapped = mapServerError(message)
      if (mapped.field) {
        errors.value = { ...errors.value, [mapped.field]: mapped.message }
      } else {
        formError.value = mapped.message
      }
    } finally {
      saving.value = false
    }
  }

  return { form, errors, formError, saving, validate, submit, init }
}
