import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Wiring contract for the "show detected hotwords and context" row.
 *
 * The STT rows are rendered by SettingsGroupPanel, whose click handler is the
 * only one that sees them. The first version wired the row into
 * SettingsCategory's handler instead — that handler is for card-level rows, so
 * the click did nothing at all (no dialog, no error). A source guard rather than
 * a mount test: mounting the panel pulls in the whole settings tree, and the
 * failure is silent.
 */
const PANEL = readWebFile('src/components/settings/SettingsGroupPanel.vue')
const DIALOG = readWebFile('src/components/settings/STTEnhancementDialog.vue')

describe('STT enhancement preview', () => {
  it('opens from the row that the group panel renders', () => {
    expect(PANEL).toContain("field.key === 'sttEnhancePreview'")
    expect(PANEL).toContain('showSTTEnhancement.value = true')
    expect(PANEL).toContain('<STTEnhancementDialog')
  })

  it('reads the preview endpoint and can regenerate it', () => {
    expect(DIALOG).toContain("'/api/stt/enhancement'")
    expect(DIALOG).toContain("'/api/stt/enhancement/refresh'")
  })
})
