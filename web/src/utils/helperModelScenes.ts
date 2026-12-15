/**
 * 辅助模型的 10 个场景（前端清单）。
 *
 * 与后端 internal/model/summary_task.go 的 summaryTasks 一一对应：id 是配置键
 * （helper_model.tasks.<id>），label/hint 是页面上那一行的中英文案。
 *
 * 为什么前端也要有一份：设置页要按顺序渲染每一行，而配置里没配的场景根本不
 * 会在 /api/config 里出现（缺省 = 跟随通用辅助模型）。没有这份清单，页面就
 * 只能显示"已经配过的"那些，用户看不到还能配什么。
 *
 * 两侧一致性由 web/src/utils/__tests__/helperModelScenes.test.ts 钉住。
 */
export interface HelperModelScene {
  id: string
  labelKey: string
  hintKey: string
}

export const HELPER_MODEL_SCENES: HelperModelScene[] = [
  { id: 'tts_summary', labelKey: 'settings.items.helperSceneTtsSummary', hintKey: 'settings.items.helperSceneTtsSummaryDesc' },
  { id: 'next_step', labelKey: 'settings.items.helperSceneNextStep', hintKey: 'settings.items.helperSceneNextStepDesc' },
  { id: 'session_title', labelKey: 'settings.items.helperSceneSessionTitle', hintKey: 'settings.items.helperSceneSessionTitleDesc' },
  { id: 'app_ask', labelKey: 'settings.items.helperSceneAppAsk', hintKey: 'settings.items.helperSceneAppAskDesc' },
  { id: 'meeting_proofread', labelKey: 'settings.items.helperSceneMeetingProofread', hintKey: 'settings.items.helperSceneMeetingProofreadDesc' },
  { id: 'meeting_minutes', labelKey: 'settings.items.helperSceneMeetingMinutes', hintKey: 'settings.items.helperSceneMeetingMinutesDesc' },
  { id: 'meeting_title', labelKey: 'settings.items.helperSceneMeetingTitle', hintKey: 'settings.items.helperSceneMeetingTitleDesc' },
  { id: 'stt_enhance', labelKey: 'settings.items.helperSceneSttEnhance', hintKey: 'settings.items.helperSceneSttEnhanceDesc' },
  { id: 'text_translate', labelKey: 'settings.items.helperSceneTextTranslate', hintKey: 'settings.items.helperSceneTextTranslateDesc' },
  { id: 'mail_translate', labelKey: 'settings.items.helperSceneMailTranslate', hintKey: 'settings.items.helperSceneMailTranslateDesc' },
]
