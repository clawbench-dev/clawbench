import { useI18n } from 'vue-i18n'
import { useDialog } from '@/composables/useDialog'

/** How to get off a dirty worktree before switching. */
export type DirtyCheckoutMode = 'stash' | 'force'

/**
 * The "worktree has uncommitted changes" question, asked through the shared
 * confirm dialog.
 *
 * It is asked from two places (the header's branch dropdown and the git
 * manager's branch/tag tabs) and used to be a hand-drawn modal in each — two
 * copies of the same three buttons in two different visual languages. The
 * mapping onto `useDialog().confirm` is:
 *
 *   确认（主按钮）  → 暂存并切换
 *   危险附加键      → 强制切换（内置两步：先变色、再点一次才生效）
 *   取消            → 什么都不做
 *
 * The force path is deliberately the two-step extra action rather than a plain
 * second dialog: it discards uncommitted work, so it should never be one click
 * away from "switch branch".
 */
export function useDirtyCheckoutConfirm() {
  const { t } = useI18n()
  const dialog = useDialog()

  async function askDirtyCheckout(count: number): Promise<DirtyCheckoutMode | null> {
    let force = false
    const ok = await dialog.confirm(t('git.manage.dirty', { count }), {
      title: t('git.manage.switchBranch'),
      confirmText: t('git.manage.stashSwitch'),
      cancelText: t('common.cancel'),
      extraText: t('git.manage.forceSwitch'),
      extraPrimedText: t('common.confirm'),
      onExtraAction: () => { force = true },
    })
    if (force) return 'force'
    return ok ? 'stash' : null
  }

  return { askDirtyCheckout }
}
