/**
 * What the recogniser would receive for the current project, as returned by
 * GET /api/stt/enhancement (and POST .../refresh).
 *
 * source tells the preview where the content came from:
 *   off     — auto mode is off (or this engine takes no list/context at all)
 *   manual  — the text the user typed in the settings
 *   extract — the document itself: the summary model has not run yet / is absent
 *   model   — the summary model's answer (context + terms)
 */
export interface STTEnhancementView {
  hotwords: string[]
  context: string
  source: 'off' | 'manual' | 'extract' | 'model'
  model_ready: boolean
  document: string
  hotword_mode: string
  context_mode: string
}
