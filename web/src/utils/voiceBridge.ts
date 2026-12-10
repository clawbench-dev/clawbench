/**
 * 页面里转发的语音快捷键。
 *
 * # 这里为什么只剩这么点
 *
 * 这个文件以前是"给 iframe 挂一条语音桥"：应用的输入框在 iframe 里，父文档的
 * `document.activeElement` 只看得到那个 `<iframe>` 元素本身，于是语音识别的结果
 * 进不了应用的输入框。做法是在父文档注册一个转发型宿主，用 postMessage 把
 * "读全文、读选区、替换"交给 iframe 里的页面（平台公开的 `/clawbench-voice.js`）。
 *
 * 2026-12-10 应用页面改成**同页渲染**之后，那道边界没有了：应用里的输入框就是
 * 当前文档里的元素，`voiceTarget.ts` 的 `findVoiceTarget()` 直接找得到它，识别结果
 * 直接写进去。所以整座桥连同 `/clawbench-voice.js` 一起删掉了。
 *
 * 留下的只有快捷键：焦点在应用的输入框里时，平台的窗口级监听器**本来就能收到
 * keydown**（同一个文档），不需要转发。`VOICE_SHORTCUT_EVENT` 保留是为了让
 * `VoiceOverlay` 那条"应用里按 F9 也能呼出语音"的处理继续成立——它现在由页面
 * 自己的快捷键处理触发，不再来自 postMessage。
 */

/**
 * 子页面转发上来的录音快捷键（已废弃的 postMessage 通道）。
 *
 * 保留常量是因为 `VoiceOverlay.vue` 仍在监听它；那条监听在同页之后收不到任何
 * 事件，属于可以一起删的残留。删它之前要确认"应用里按 F9 呼出语音"这条路径
 * 已经由同页的窗口级监听覆盖（`VoiceOverlay.vue` 的 `onKeyDown`，捕获阶段）。
 */
export const VOICE_SHORTCUT_EVENT = 'clawbench-voice-shortcut'

/** 一次快捷键按下/抬起。 */
export interface VoiceShortcutPress {
  phase: 'down' | 'up'
  key: string
  code: string
  ctrl: boolean
  alt: boolean
  shift: boolean
  meta: boolean
  repeat: boolean
}
