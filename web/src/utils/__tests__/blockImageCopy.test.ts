import { beforeEach, describe, expect, it, vi } from 'vitest'

const { captureElementToPng, logSnapshotFailure, writeImageToClipboard, show, gt } = vi.hoisted(() => ({
  captureElementToPng: vi.fn(),
  logSnapshotFailure: vi.fn(),
  writeImageToClipboard: vi.fn(),
  show: vi.fn(),
  gt: vi.fn((k: string) => k),
}))

vi.mock('@/utils/snapshotCapture', () => ({ captureElementToPng, logSnapshotFailure }))
vi.mock('@/utils/imageClipboard', () => ({ writeImageToClipboard }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show }) }))
vi.mock('@/composables/useLocale', () => ({ gt }))

import { copyElementAsImage } from '../blockImageCopy'

const blob = new Blob(['png'], { type: 'image/png' })

beforeEach(() => {
  vi.clearAllMocks()
  captureElementToPng.mockResolvedValue({ blob })
})

describe('copyElementAsImage', () => {
  it('passes footer and placeholder options, and uses the kind prefix in the filename', async () => {
    writeImageToClipboard.mockResolvedValue('copied')
    const el = document.createElement('div')
    await expect(copyElementAsImage(el, 'code')).resolves.toBe('copied')

    const opts = captureElementToPng.mock.calls[0][1]
    expect(opts.footer.label).toBe('ClawBench')
    expect(opts.footer.logoDataUri).toBeTruthy()
    expect(opts.imagePlaceholder).toBe('common.imageUnavailable')
    const name = writeImageToClipboard.mock.calls[0][1] as string
    expect(name).toMatch(/^clawbench-code-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}\.png$/)
    expect(show).toHaveBeenCalledWith('common.copiedImage', expect.objectContaining({ type: 'success' }))
  })

  it('uses table/message prefixes and shows saved toasts', async () => {
    writeImageToClipboard.mockResolvedValueOnce('saved')
    await copyElementAsImage(document.createElement('div'), 'table')
    expect(writeImageToClipboard.mock.calls[0][1]).toMatch(/^clawbench-table-/)
    expect(show).toHaveBeenCalledWith('common.imageSaved', expect.objectContaining({ type: 'success' }))

    writeImageToClipboard.mockResolvedValueOnce('saved-insecure')
    await copyElementAsImage(document.createElement('div'), 'message')
    expect(writeImageToClipboard.mock.calls[1][1]).toMatch(/^clawbench-message-/)
    expect(show).toHaveBeenCalledWith('common.imageSavedInsecure', expect.objectContaining({ type: 'success' }))
  })

  it('shows too-large error when capture fails with code too-large', async () => {
    captureElementToPng.mockRejectedValue({ code: 'too-large' })
    writeImageToClipboard.mockImplementation(async (p: Promise<Blob>) => {
      try {
        await p
        return 'failed'
      } catch {
        return 'failed'
      }
    })
    await expect(copyElementAsImage(document.createElement('div'), 'message')).resolves.toBe('failed')
    expect(logSnapshotFailure).toHaveBeenCalled()
    expect(show).toHaveBeenCalledWith('common.imageTooLarge', expect.objectContaining({ type: 'warning' }))
  })

  it('shows generic failure for other capture errors', async () => {
    captureElementToPng.mockRejectedValue(new Error('boom'))
    writeImageToClipboard.mockImplementation(async (p: Promise<Blob>) => {
      try {
        await p
        return 'failed'
      } catch {
        return 'failed'
      }
    })
    await copyElementAsImage(document.createElement('div'), 'message')
    expect(show).toHaveBeenCalledWith('common.operationFailed', expect.objectContaining({ type: 'warning' }))
  })
})
