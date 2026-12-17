import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import ShareSecurityFields from '@/components/share/ShareSecurityFields.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      shareSecurity: {
        password: 'Access password',
        passwordOptional: 'Leave empty',
        passwordKeepSet: 'Set',
        passwordKeepUnset: 'Not set',
        passwordHint: '4-64 chars',
        clear: 'Clear password',
        undoClear: 'Undo',
        willClear: 'Will clear',
        ttl: 'Expires after (days)',
        ttlKeep: 'Keep',
        ttlDefaultDays: 'Default ({days} days)',
        ttlDefaultNever: 'Default (never)',
        ttlHint: 'Hint',
      },
    },
  },
})

function mountFields(props: Record<string, unknown> = {}) {
  return mount(ShareSecurityFields, {
    props: { password: '', ttlDays: '', mode: 'create', ...props },
    global: { plugins: [i18n] },
  })
}

describe('ShareSecurityFields', () => {
  it('emits password and ttl updates from its inputs', async () => {
    const wrapper = mountFields()
    await wrapper.find('[data-role="share-password-input"]').setValue('secret')
    await wrapper.find('[data-role="share-ttl-input"]').setValue('7')
    expect(wrapper.emitted('update:password')?.[0]).toEqual(['secret'])
    expect(wrapper.emitted('update:ttlDays')?.[0]).toEqual(['7'])
  })

  it('offers clearing an existing password in edit mode', async () => {
    const wrapper = mountFields({ mode: 'edit', hasPassword: true, password: 'abc' })
    await wrapper.find('[data-action="clear-share-password"]').trigger('click')
    expect(wrapper.emitted('update:clearPassword')?.[0]).toEqual([true])
  })

  it('disables the password input once clearing is chosen and allows undo', async () => {
    const wrapper = mountFields({
      mode: 'edit',
      hasPassword: true,
      clearPassword: true,
      password: 'abc',
    })
    expect(
      (wrapper.find('[data-role="share-password-input"]').element as HTMLInputElement).disabled,
    ).toBe(true)
    await wrapper.find('.share-security-clear').trigger('click')
    expect(wrapper.emitted('update:clearPassword')?.[0]).toEqual([false])
  })
})
