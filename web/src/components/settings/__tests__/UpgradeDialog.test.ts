import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref, reactive } from 'vue'
import { createI18n } from 'vue-i18n'
import UpgradeDialog from '@/components/settings/UpgradeDialog.vue'
import TabPanel from '@/components/common/TabPanel.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      upgrade: {
        title: '升级',
        checking: '检查中',
        alreadyLatest: '已是最新',
        downloading: '下载中',
        extracting: '解压中',
        backingUp: '备份中',
        replacing: '替换中',
        restarting: '重启中',
        completed: '完成',
        failed: '失败',
        retry: '重试',
        start: '开始升级',
        cancel: '取消',
        close: '关闭',
        releaseNotes: '发行说明 {version}',
        backupPath: '备份路径: {path}',
        installDirNotWritableTitle: '无法自动升级：安装目录不可写',
        installDirNotWritableBody: '当前用户对 {dir} 没有写权限。',
        installDirNotWritableHint: '请用 sudo 手动更新，或安装到用户可写目录。',
        selfPathUnresolvedTitle: '无法自动升级：找不到正在运行的程序',
        selfPathUnresolvedBody: '运行中的二进制文件已被外部替换或删除。',
        selfPathUnresolvedHint: '请重启 ClawBench 后再试。',
        restartFailedTitle: '新版本已就位，但服务未能重启',
        restartFailedBody: '磁盘上已是新版本，但运行中的进程无法重启。',
        restartFailedHint: '请手动重启 ClawBench 以完成升级。',
        dockerHintTitle: '当前运行在 Docker 中',
        dockerHintBody: '就地升级仍然可用，但用未更新的镜像重建容器会回退到旧版本。',
        dockerHintRestart: '容器必须使用 --restart always 或 --restart unless-stopped，否则就地升级后服务不会自动恢复。请勿使用 --restart on-failure：服务以退出码 0 结束，该策略不会触发重启。',
        verificationWarningTitle: '本次升级未能完全验证',
        verificationWarningHint: '上面的内容说明了哪些校验无法完成。',
        unverifiedNotConfirmedTitle: '升级已取消：未能确认校验风险',
        unverifiedNotConfirmedBody: '本次升级无法完全校验，而 registry 当前报告的情况与确认时不一致。',
        unverifiedNotConfirmedHint: '请重试：界面会重新检查并让你确认最新的情况。',
        integratedNote: '当前客户端自带服务端，升级会下载并安装整个整合包。',
        integratedInstalling: '正在下载并安装整合包…',
        integratedInstallFailed: '整合包下载或安装失败。',
      },
    },
  },
})

// Mock useUpgrade composable
const mockState = reactive({
  phase: '' as string,
  progress: 0,
  current_version: '1.0.0',
  latest_version: '1.1.0',
  message: '',
  error_code: '',
  error: '',
  backup_path: '',
})

const mockChecking = ref(false)
const mockHasUpgrade = ref(true)
const mockIsInProgress = ref(false)
const mockIsRestarting = ref(false)
const mockIsCompleted = ref(false)
const mockIsFailed = ref(false)
const mockReleaseNotesUrl = ref('https://example.com/releases')
const mockInstallWritable = ref(true)
const mockInstallDir = ref('')
const mockIsDocker = ref(false)
const mockVerificationWarning = ref('')
const mockManagedByEmbedder = ref(false)
const mockInstallingFused = ref(false)

const mockCheckUpgrade = vi.fn()
const mockStartUpgrade = vi.fn()

// The component imports both `useUpgrade` and the error-code constant from this
// module, so the mock must re-export the real constant alongside the stubs.
vi.mock('@/composables/useUpgrade', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useUpgrade')>()
  return {
    ERR_INSTALL_DIR_NOT_WRITABLE: actual.ERR_INSTALL_DIR_NOT_WRITABLE,
    ERR_SELF_PATH_UNRESOLVED: actual.ERR_SELF_PATH_UNRESOLVED,
    ERR_RESTART_FAILED: actual.ERR_RESTART_FAILED,
    ERR_UNVERIFIED_NOT_CONFIRMED: actual.ERR_UNVERIFIED_NOT_CONFIRMED,
    useUpgrade: () => ({
      state: mockState,
      checking: mockChecking,
      hasUpgrade: mockHasUpgrade,
      isInProgress: mockIsInProgress,
      isRestarting: mockIsRestarting,
      isCompleted: mockIsCompleted,
      isFailed: mockIsFailed,
      checkUpgrade: mockCheckUpgrade,
      startUpgrade: mockStartUpgrade,
      releaseNotesUrl: mockReleaseNotesUrl,
      installWritable: mockInstallWritable,
      installDir: mockInstallDir,
      isDocker: mockIsDocker,
      verificationWarning: mockVerificationWarning,
      managedByEmbedder: mockManagedByEmbedder,
      installingIntegrated: mockInstallingFused,
    }),
  }
})

vi.mock('@/composables/useBackHandler', () => ({
  registerBackHandler: vi.fn(() => vi.fn()),
  PRIORITY_OVERLAY: 1000,
}))

// UpgradeDialog Teleports its overlay to <body>, so DOM lookups must go
// through document.body — the dialog content is not part of the component's
// own wrapper tree.
function $(selector: string): HTMLElement | null {
  return document.body.querySelector(selector)
}

let wrapper: VueWrapper | null = null
let host: HTMLDivElement | null = null

afterEach(() => {
  vi.useRealTimers()
  if (wrapper) {
    wrapper.unmount()
    wrapper = null
  }
  if (host?.parentNode) host.parentNode.removeChild(host)
  host = null
  document.body.querySelectorAll('.ug-overlay').forEach((el) => el.remove())
})

function mountDialog() {
  host = document.createElement('div')
  document.body.appendChild(host)
  wrapper = mount(UpgradeDialog, {
    attachTo: host,
    global: { plugins: [i18n] },
  })
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  // Reset all mock state
  Object.assign(mockState, {
    phase: '',
    progress: 0,
    current_version: '1.0.0',
    latest_version: '1.1.0',
    message: '',
    error_code: '',
    error: '',
    backup_path: '',
  })
  mockChecking.value = false
  mockHasUpgrade.value = true
  mockIsInProgress.value = false
  mockIsRestarting.value = false
  mockIsCompleted.value = false
  mockIsFailed.value = false
  mockReleaseNotesUrl.value = 'https://example.com/releases'
  mockInstallWritable.value = true
  mockInstallDir.value = ''
  mockIsDocker.value = false
  mockVerificationWarning.value = ''
  mockManagedByEmbedder.value = false
  mockInstallingFused.value = false
})

describe('UpgradeDialog', () => {
  describe('show method', () => {
    it('shows dialog when show() is called', async () => {
      const wrapper = mountDialog()
      // Initially hidden
      expect($('.ug-overlay')).toBeFalsy()

      // Call show
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-overlay')).toBeTruthy()
    })

    it('calls checkUpgrade when phase is empty', async () => {
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(mockCheckUpgrade).toHaveBeenCalled()
    })

    it('does not call checkUpgrade when phase is already set', async () => {
      mockState.phase = 'downloading'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(mockCheckUpgrade).not.toHaveBeenCalled()
    })
  })

  describe('close method', () => {
    it('hides dialog when close is called', async () => {
      vi.useFakeTimers()
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-overlay')).toBeTruthy()

      // Click cancel button
      $('.ug-cancel')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      // The leave transition keeps the overlay mounted until it finishes
      vi.advanceTimersByTime(300)
      await nextTick()
      expect($('.ug-overlay')).toBeFalsy()
      vi.useRealTimers()
    })

    it('clicking close button hides dialog', async () => {
      vi.useFakeTimers()
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()

      // Click the X close button
      const closeBtn = $('.ug-close')!
      expect(closeBtn).toBeTruthy()
      closeBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      // The leave transition keeps the overlay mounted until it finishes
      vi.advanceTimersByTime(300)
      await nextTick()
      expect($('.ug-overlay')).toBeFalsy()
      vi.useRealTimers()
    })
  })

  describe('checking state', () => {
    it('shows loading indicator when checking', async () => {
      mockChecking.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-progress-area')).toBeTruthy()
    })
  })

  describe('version display', () => {
    it('shows version info when upgrade available', async () => {
      mockChecking.value = false
      mockHasUpgrade.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-versions')).toBeTruthy()
      expect($('.ug-ver-current')!.textContent).toBe('1.0.0')
      expect($('.ug-ver-latest')!.textContent).toBe('1.1.0')
    })

    it('shows no-upgrade message when no upgrade available', async () => {
      mockChecking.value = false
      mockHasUpgrade.value = false
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-no-upgrade')).toBeTruthy()
    })

    it('shows release notes link when available', async () => {
      mockChecking.value = false
      mockHasUpgrade.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-release-link')).toBeTruthy()
    })

    it('does not show release notes link when not available', async () => {
      mockChecking.value = false
      mockHasUpgrade.value = true
      mockReleaseNotesUrl.value = ''
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-release-link')).toBeFalsy()
    })
  })

  describe('phaseMessage computed', () => {
    it('shows checking message', async () => {
      mockState.phase = 'checking'
      mockChecking.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('检查中')
    })

    it('shows downloading message', async () => {
      mockState.phase = 'downloading'
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('下载中')
    })

    it('shows extracting message', async () => {
      mockState.phase = 'extracting'
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('解压中')
    })

    it('shows backing_up message', async () => {
      mockState.phase = 'backing_up'
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('备份中')
    })

    it('shows replacing message', async () => {
      mockState.phase = 'replacing'
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('替换中')
    })

    it('shows restarting message', async () => {
      mockState.phase = 'restarting'
      mockIsRestarting.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('重启中')
    })

    it('shows state.message for unknown phase', async () => {
      mockState.phase = 'unknown'
      mockState.message = 'Custom message'
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('Custom message')
    })
  })

  describe('progress bar', () => {
    it('shows progress bar during downloading phase', async () => {
      mockState.phase = 'downloading'
      mockState.progress = 60
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-progress-bar')).toBeTruthy()
      expect($('.ug-progress-fill')).toBeTruthy()
    })
  })

  describe('completed state', () => {
    it('shows completed message', async () => {
      mockIsCompleted.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-completed')).toBeTruthy()
      expect(document.body.textContent).toContain('完成')
    })

    it('shows backup path when available', async () => {
      mockIsCompleted.value = true
      mockState.backup_path = '/tmp/backup'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-backup-path')).toBeTruthy()
      expect(document.body.textContent).toContain('/tmp/backup')
    })
  })

  describe('failed state', () => {
    it('shows failed message', async () => {
      mockIsFailed.value = true
      mockState.error = 'Network error'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-failed')).toBeTruthy()
      expect(document.body.textContent).toContain('失败')
      expect(document.body.textContent).toContain('Network error')
    })

    it('shows actionable message for install-dir failure instead of raw error', async () => {
      mockIsFailed.value = true
      mockState.error_code = 'install_dir_not_writable'
      mockState.error = 'open /usr/local/bin/clawbench.bak: permission denied'
      mockInstallDir.value = '/usr/local/bin'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-failed')).toBeTruthy()
      expect(document.body.textContent).toContain('安装目录不可写')
      expect(document.body.textContent).toContain('/usr/local/bin')
      // Raw backend error must not leak through.
      expect(document.body.textContent).not.toContain('permission denied')
    })

    it('shows actionable message when the running binary cannot be located', async () => {
      mockIsFailed.value = true
      mockState.error_code = 'self_path_unresolved'
      mockState.error = 'running binary is not accessible at /opt/.clawbench-abc/bin/clawbench: no such file or directory'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-failed')).toBeTruthy()
      expect(document.body.textContent).toContain('找不到正在运行的程序')
      // Raw backend error must not leak through.
      expect(document.body.textContent).not.toContain('no such file or directory')
    })

    it('shows actionable message when the restart could not be triggered', async () => {
      mockIsFailed.value = true
      mockState.error_code = 'restart_failed'
      mockState.error = 'failed to launch sentinel process: fork/exec /opt/clawbench: no such file or directory'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-failed')).toBeTruthy()
      expect(document.body.textContent).toContain('服务未能重启')
      // Raw backend error must not leak through.
      expect(document.body.textContent).not.toContain('fork/exec')
    })

    // The service refuses an unverified install whose confirmation does not
    // match the registry. The user needs to know a retry will re-ask, not that
    // something is broken.
    it('shows an actionable message when the confirmation did not match', async () => {
      mockIsFailed.value = true
      mockState.error_code = 'unverified_not_confirmed'
      mockState.error = 'This release cannot be fully verified, and the confirmation did not match'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-failed')).toBeTruthy()
      expect(document.body.textContent).toContain('未能确认校验风险')
      expect(document.body.textContent).toContain('请重试')
      // The raw backend sentence must not be what the user reads.
      expect(document.body.textContent).not.toContain('did not match')
    })
  })

  describe('install directory warning', () => {
    it('warns before starting when install dir is not writable', async () => {
      mockInstallWritable.value = false
      mockInstallDir.value = '/usr/local/bin'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn')).toBeTruthy()
      expect(document.body.textContent).toContain('/usr/local/bin')
    })

    it('does not warn when install dir is writable', async () => {
      mockInstallWritable.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn')).toBeFalsy()
    })

    it('hides the warning while an upgrade is in progress', async () => {
      mockInstallWritable.value = false
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn')).toBeFalsy()
    })

    it('does not warn when no upgrade is available', async () => {
      mockInstallWritable.value = false
      mockHasUpgrade.value = false
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn')).toBeFalsy()
    })

    it('does not warn while the check is still running', async () => {
      mockInstallWritable.value = false
      mockChecking.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn')).toBeFalsy()
    })

    it('hides the warning after a generic failure (failure block takes over)', async () => {
      mockInstallWritable.value = false
      mockIsFailed.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn')).toBeFalsy()
    })
  })

  describe('integrated install', () => {
    it('explains that the whole package is installed', async () => {
      mockManagedByEmbedder.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-integrated-note')).toBeTruthy()
      expect(document.body.textContent).toContain('整合包')
    })

    it('hides server-only warnings: no install-directory or signature advice', async () => {
      // A package install does not touch the server binary in place and does
      // not come from npm, so both notices would be misleading.
      mockManagedByEmbedder.value = true
      mockInstallWritable.value = false
      mockInstallDir.value = '/usr/local/bin'
      mockVerificationWarning.value = 'signature missing'
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn')).toBeFalsy()
      expect($('.ug-warn-verification')).toBeFalsy()
    })

    it('shows an indeterminate spinner while the shell installs, with no start button', async () => {
      mockManagedByEmbedder.value = true
      mockInstallingFused.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect(document.body.textContent).toContain('正在下载并安装整合包')
      expect($('.ug-start')).toBeFalsy()
    })
  })

  describe('docker advisory hint', () => {
    it('shows the advisory when running in Docker', async () => {
      mockIsDocker.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-hint')).toBeTruthy()
      expect(document.body.textContent).toContain('当前运行在 Docker 中')
      expect($('.ug-hint-cmd')!.textContent).toContain('docker pull')
    })

    it('warns about the restart policy requirement', async () => {
      mockIsDocker.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-hint-warn')).toBeTruthy()
      expect(document.body.textContent).toContain('重启')
    })

    it('names the working policies and warns that on-failure does not restart', async () => {
      // The server exits with code 0 after a graceful shutdown, so only
      // `always` / `unless-stopped` bring it back; `on-failure` never fires.
      // The hint must say so explicitly or users pick the "safer" on-failure.
      mockIsDocker.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      const text = $('.ug-hint-warn')!.textContent ?? ''
      expect(text).toContain('--restart always')
      expect(text).toContain('--restart unless-stopped')
      expect(text).toContain('on-failure')
    })

    it('does not show the advisory outside Docker', async () => {
      mockIsDocker.value = false
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-hint')).toBeFalsy()
    })

    it('does not block the upgrade — start button stays enabled', async () => {
      mockIsDocker.value = true
      mockHasUpgrade.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-start')).toBeTruthy()
    })

    it('hides the advisory while an upgrade is in progress', async () => {
      mockIsDocker.value = true
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-hint')).toBeFalsy()
    })

    it('hides the advisory when no upgrade is available', async () => {
      mockIsDocker.value = true
      mockHasUpgrade.value = false
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-hint')).toBeFalsy()
    })
  })

  describe('signature warning', () => {
    const WARNING = "The release signature could not be verified because npm's signing keys were unreachable."

    it('shows the warning when the server reports one', async () => {
      mockVerificationWarning.value = WARNING
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn-verification')).toBeTruthy()
      expect(document.body.textContent).toContain('本次升级未能完全验证')
      expect(document.body.textContent).toContain('signing keys were unreachable')
    })

    it('does not show the warning for a verified release', async () => {
      mockVerificationWarning.value = ''
  mockManagedByEmbedder.value = false
  mockInstallingFused.value = false
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn-verification')).toBeFalsy()
    })

    it('does not block the upgrade — start button stays enabled', async () => {
      // The warning is advisory: the user may still proceed, having been told
      // the download is only integrity-checked.
      mockVerificationWarning.value = WARNING
      mockHasUpgrade.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-start')).toBeTruthy()
    })

    // Unlike the Docker and writability notices, this one must survive into the
    // download: the user should see, while it runs, that it is unauthenticated.
    it('stays visible while an upgrade is in progress', async () => {
      mockVerificationWarning.value = WARNING
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn-verification')).toBeTruthy()
    })

    it('is hidden after completion', async () => {
      mockVerificationWarning.value = WARNING
      mockIsCompleted.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-warn-verification')).toBeFalsy()
    })
  })

  describe('canClose computed', () => {
    it('can close when completed', async () => {
      mockIsCompleted.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-close')).toBeTruthy()
      expect($('.ug-cancel')).toBeTruthy()
    })

    it('can close when failed', async () => {
      mockIsFailed.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-close')).toBeTruthy()
    })

    it('can close when not in progress', async () => {
      mockIsInProgress.value = false
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-close')).toBeTruthy()
    })

    it('cannot close when in progress', async () => {
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-close')).toBeFalsy()
    })
  })

  describe('start upgrade button', () => {
    it('shows start button when upgrade available', async () => {
      mockHasUpgrade.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-start')).toBeTruthy()
    })

    it('shows retry text when failed', async () => {
      mockHasUpgrade.value = true
      mockIsFailed.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-start')!.textContent).toBe('重试')
    })

    it('calls startUpgrade on click', async () => {
      mockHasUpgrade.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      $('.ug-start')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      expect(mockStartUpgrade).toHaveBeenCalled()
    })

    it('does not show start button when no upgrade available', async () => {
      mockHasUpgrade.value = false
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-start')).toBeFalsy()
    })

    it('does not show start button when in progress', async () => {
      mockHasUpgrade.value = true
      mockIsInProgress.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-start')).toBeFalsy()
    })

    it('does not show start button when completed', async () => {
      mockHasUpgrade.value = true
      mockIsCompleted.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-start')).toBeFalsy()
    })
  })

  describe('cancel button text', () => {
    it('shows close text when completed', async () => {
      mockIsCompleted.value = true
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-cancel')!.textContent).toBe('关闭')
    })

    it('shows cancel text when not completed', async () => {
      const wrapper = mountDialog()
      ;(wrapper!.vm as any).show()
      await nextTick()
      expect($('.ug-cancel')!.textContent).toBe('取消')
    })
  })

  describe('tab panel scope', () => {
    it('hides and closes when its owning tab panel goes inactive', async () => {
      vi.useFakeTimers()
      const activeTab = ref('settings')
      const Host = defineComponent({
        setup() {
          return { activeTab }
        },
        render() {
          return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [
            h(UpgradeDialog),
          ])
        },
      })
      host = document.createElement('div')
      document.body.appendChild(host)
      wrapper = mount(Host, {
        attachTo: host,
        global: { plugins: [i18n] },
      })
      ;(wrapper.findComponent(UpgradeDialog).vm as any).show()
      await nextTick()
      expect($('.ug-overlay')).toBeTruthy()

      activeTab.value = 'chat'
      await nextTick()
      vi.advanceTimersByTime(300)
      await nextTick()
      expect($('.ug-overlay')).toBeFalsy()

      activeTab.value = 'settings'
      await nextTick()
      await nextTick()
      expect($('.ug-overlay')).toBeFalsy()
    })

    it('does not appear when show() is called while its owning tab is inactive', async () => {
      const activeTab = ref('settings')
      const Host = defineComponent({
        setup() {
          return { activeTab }
        },
        render() {
          return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [
            h(UpgradeDialog),
          ])
        },
      })
      host = document.createElement('div')
      document.body.appendChild(host)
      wrapper = mount(Host, {
        attachTo: host,
        global: { plugins: [i18n] },
      })
      await nextTick()
      activeTab.value = 'chat'
      await nextTick()
      ;(wrapper.findComponent(UpgradeDialog).vm as any).show()
      await nextTick()
      await nextTick()
      expect($('.ug-overlay')).toBeFalsy()

      activeTab.value = 'settings'
      await nextTick()
      await nextTick()
      expect($('.ug-overlay')).toBeFalsy()
    })
  })
})
