import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'

const mocks = vi.hoisted(() => ({ copyText: vi.fn(), run: vi.fn() }))

vi.mock('@/utils/clipboard', () => ({ copyText: mocks.copyText }))

import LoginCommandButton from '@/components/chat/LoginCommandButton.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      chat: {
        contentBlocks: {
          runLoginCmd: 'Run in terminal',
          copyLoginCmd: 'Copy login command',
          loginCmdCopied: 'Copied',
        },
      },
    },
  },
})

function mountButton(props: Record<string, unknown>, available = true) {
  return mount(LoginCommandButton, {
    props: { command: 'cmdc login', ...props },
    global: {
      plugins: [i18n],
      provide: {
        terminalCommand: {
          available: { value: available },
          run: mocks.run,
        },
      },
    },
  })
}

describe('LoginCommandButton', () => {
  beforeEach(() => {
    mocks.copyText.mockClear()
    mocks.run.mockClear()
  })

  it('runs the command in the terminal when the dock offers one', async () => {
    const wrapper = mountButton({})
    const runBtn = wrapper.find('.warning-run-btn')
    expect(runBtn.exists()).toBe(true)
    expect(runBtn.text()).toBe('Run in terminal')

    await runBtn.trigger('click')

    expect(mocks.run).toHaveBeenCalledWith('cmdc login')
    // The run action must not also copy: the command goes to the terminal.
    expect(mocks.copyText).not.toHaveBeenCalled()
  })

  it('keeps copy as the only action when the terminal is not offered', () => {
    const wrapper = mountButton({}, false)
    expect(wrapper.find('.warning-run-btn').exists()).toBe(false)
    expect(wrapper.find('.warning-login-btn').text()).toBe('Copy login command')
  })

  // A share-page reader is not the machine's owner: running the login command
  // would start a process on the server, so only the informational copy stays.
  it('hides the terminal action in a read-only host', () => {
    const wrapper = mountButton({ readOnly: true })
    expect(wrapper.find('.warning-run-btn').exists()).toBe(false)
    expect(wrapper.find('.warning-login-btn').exists()).toBe(true)
  })

  it('copies the command from the copy button', async () => {
    const wrapper = mountButton({})
    await wrapper.find('.warning-login-btn').trigger('click')
    expect(mocks.copyText).toHaveBeenCalledWith('cmdc login', expect.any(Function))
    expect(mocks.run).not.toHaveBeenCalled()
  })
})
