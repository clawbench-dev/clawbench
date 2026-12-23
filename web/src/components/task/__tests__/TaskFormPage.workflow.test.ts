import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import TaskFormPage from '../TaskFormPage.vue'
import { resetForgeBindingState } from '@/composables/useForgeBinding'

// A workflow task has no agent and no prompt: it names a flow and that is the
// whole requirement. This page used to keep its own copy of the rules that
// checked agent + prompt unconditionally, so pressing Create did nothing (the
// hidden agent field could never be filled) — a silent dead end.
const formRef = ref({
  id: 0,
  name: '',
  prompt: '',
  agentId: '',
  cronExpr: '',
  triggerMode: 'cron',
  eventTypes: '',
  mailAccountId: 0,
  mailFolder: '',
  mailFrom: '',
  mailSubject: '',
  mailBody: '',
  mailHasAttachment: false,
  script: '',
  scriptTimeout: '',
  repeatMode: 'unlimited',
  maxRuns: 0,
  targetSessionId: '',
  targetKind: 'workflow',
  workflowId: '',
})

const mockSubmit = vi.fn()

vi.mock('@/composables/useTaskForm', () => ({
  useTaskForm: () => ({
    form: formRef,
    errors: ref({}),
    formError: ref(''),
    saving: ref(false),
    submit: mockSubmit,
    init: vi.fn(),
    validate: vi.fn(() => true),
  }),
}))

const { mockListWorkflows } = vi.hoisted(() => ({
  mockListWorkflows: vi.fn(),
}))

vi.mock('@/utils/forgeApi', async () => {
  const actual = await vi.importActual<Record<string, unknown>>('@/utils/forgeApi')
  return { ...actual, fetchForgeBinding: vi.fn().mockResolvedValue({ binding: null }) }
})

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { cancel: 'Cancel', save: 'Save', loading: 'Loading…', close: 'Close' },
      task: {
        form: {
          name: 'Name', prompt: 'Prompt', agent: 'Agent', triggerMode: 'Trigger',
          triggerCron: 'Schedule', triggerEvent: 'Event', triggerEmail: 'Email',
          repeatMode: 'Repeat', presets: {},
          targetKindLabel: 'Runs',
          targetKindPrompt: 'A prompt',
          targetKindPromptDesc: 'desc',
          targetKindWorkflow: 'A workflow',
          targetKindWorkflowDesc: 'desc',
          targetKindWorkflowEmpty: 'no flows yet',
          workflowSelect: 'Select flow',
          workflowRequired: 'pick a flow',
          workflowInputTitle: 'Input',
          workflowInputPlaceholder: 'input',
          workflowExecutionHint: 'hint',
          create: 'Create',
          save: 'Save',
          nameRequired: 'name required',
          agentRequired: 'agent required',
          promptRequired: 'prompt required',
          cronRequired: 'cron required',
          eventTypesRequired: 'pick one',
          mailAccountRequired: 'pick a mailbox',
        },
      },
    },
  },
})

describe('TaskFormPage workflow target', () => {
  beforeEach(() => {
    resetForgeBindingState()
    mockSubmit.mockReset()
    mockListWorkflows.mockReset()
    formRef.value.targetKind = 'workflow'
    formRef.value.workflowId = ''
    formRef.value.name = ''
  })

  it('creates a workflow task without an agent or prompt', async () => {
    formRef.value.name = 'nightly flow'
    formRef.value.workflowId = 'wf_1'
    const wrapper = mount(TaskFormPage, {
      props: { mode: 'create' },
      global: { plugins: [i18n], stubs: { RefreshButton: true } },
    })
    // No agent field is offered for a workflow task — it must not be required.
    const create = wrapper.findAll('button').find(b => b.text().trim() === 'Create')
    expect(create, 'Create button must exist').toBeTruthy()
    await create!.trigger('click')
    expect(mockSubmit).toHaveBeenCalledTimes(1)
  })

  it('still refuses when the flow is missing', async () => {
    formRef.value.name = 'nightly flow'
    formRef.value.workflowId = ''
    const wrapper = mount(TaskFormPage, {
      props: { mode: 'create' },
      global: { plugins: [i18n], stubs: { RefreshButton: true } },
    })
    const create = wrapper.findAll('button').find(b => b.text().trim() === 'Create')
    await create!.trigger('click')
    expect(mockSubmit).not.toHaveBeenCalled()
  })
})
