import { describe, expect, it, vi, beforeEach } from 'vitest'
import { useDirtyCheckoutConfirm } from '@/composables/useDirtyCheckoutConfirm'

const mockConfirm = vi.fn()

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: (...args: unknown[]) => mockConfirm(...args) }),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

describe('useDirtyCheckoutConfirm', () => {
  beforeEach(() => {
    mockConfirm.mockReset()
  })

  it('asks with the shared confirm dialog: stash is the confirm, force is the extra action', async () => {
    mockConfirm.mockResolvedValue(true)
    const { askDirtyCheckout } = useDirtyCheckoutConfirm()

    const mode = await askDirtyCheckout(3)

    expect(mode).toBe('stash')
    const [message, opts] = mockConfirm.mock.calls[0]
    expect(message).toBe('git.manage.dirty')
    expect(opts).toEqual(expect.objectContaining({
      title: 'git.manage.switchBranch',
      confirmText: 'git.manage.stashSwitch',
      cancelText: 'common.cancel',
      extraText: 'git.manage.forceSwitch',
      extraPrimedText: 'common.confirm',
    }))
  })

  it('returns null when the user cancels', async () => {
    mockConfirm.mockResolvedValue(false)
    const { askDirtyCheckout } = useDirtyCheckoutConfirm()

    expect(await askDirtyCheckout(1)).toBeNull()
  })

  it('returns force when the extra action fired (the dialog resolves null on that path)', async () => {
    mockConfirm.mockImplementation(async (_message: string, opts: any) => {
      opts.onExtraAction()
      return null
    })
    const { askDirtyCheckout } = useDirtyCheckoutConfirm()

    expect(await askDirtyCheckout(2)).toBe('force')
  })
})
