import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import LoginQRButton from '@/components/chat/LoginQRButton.vue'

/**
 * The button is the only entry point to the QR flow from an auth_required
 * banner, so it must open the dialog with the *banner's* backend and close it
 * again when the dialog asks to.
 */

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      chat: { contentBlocks: { qrLogin: 'Sign in with QR code' } },
      agentQRLogin: { title: 'Sign in to {name}' },
    },
  },
})

const DialogStub = {
  name: 'AgentQRLoginDialog',
  props: ['backendId', 'backendName'],
  emits: ['close', 'success'],
  template: '<div class="dialog-stub" />',
}

function mountButton() {
  return mount(LoginQRButton, {
    props: { backend: 'doubao' },
    global: {
      plugins: [i18n],
      stubs: { AgentQRLoginDialog: DialogStub },
    },
  })
}

describe('LoginQRButton', () => {
  it('opens the dialog for its own backend when clicked', async () => {
    const w = mountButton()
    expect(w.find('.dialog-stub').exists()).toBe(false)

    await w.find('button').trigger('click')
    const dialog = w.findComponent(DialogStub)
    expect(dialog.exists()).toBe(true)
    expect(dialog.props('backendId')).toBe('doubao')
    expect(dialog.props('backendName')).toBeTruthy()
  })

  it('closes the dialog when it asks to', async () => {
    const w = mountButton()
    await w.find('button').trigger('click')
    await w.findComponent(DialogStub).vm.$emit('close')
    expect(w.find('.dialog-stub').exists()).toBe(false)
  })

  it('forwards a completed sign-in so the caller can clear its stale hint', async () => {
    const w = mountButton()
    await w.find('button').trigger('click')
    await w.findComponent(DialogStub).vm.$emit('success')
    expect(w.emitted('success')).toHaveLength(1)
  })
})
