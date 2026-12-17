/**
 * 选项名的统一显示规则：权限模式（mode）和思考强度（effort）共用一套。
 *
 * 各家 CLI 给自己选项起的名字彼此对不上：同一个「改文件前问你」的授权，
 * 这家叫 Manual、那家叫 Always Ask、另一家叫 Standard；同一个强度，这家叫
 * xhigh、那家叫 extra-high、还有叫 none 和 off 的。所以服务端会把每一项归到
 * 一个「档位」（`level`）上，档位只在服务端算一次，措辞留在这里的语言文件
 * ——含义一份、措辞两份。
 *
 * 两层，逐层退让：
 *  1. 服务端给了 `level` → 用该档共用的名字（中英文各一份）；
 *  2. 服务端给不了（一个还没被归类的后端、一个用户自定义的 ACP 智能体），
 *     或这个列表是前端自己拼的（CLI 的静态档位）→ 查兜底表，按上报的**名字**
 *     或**编号**匹配；
 *  3. 都对不上 → 显示原文。
 *
 * 第 3 层是刻意的兜底。显示原文至少诚实；猜一个中文名会让人以为它属于某一档。
 *
 * 三个展示位置共用这一份：会话抽屉的列表、输入栏上方的模式小标签与底部信息条、
 * 设置页的「首选模式 / 首选思考强度」下拉。各写一遍必然会漂移。
 */
import { gt } from '@/composables/useLocale'

/** 模式档位 → 语言文件里的键。 */
const MODE_LEVEL_KEYS: Record<string, string> = {
  readOnly: 'chat.modeSwitcher.levels.readOnly',
  askFirst: 'chat.modeSwitcher.levels.askFirst',
  autoEdit: 'chat.modeSwitcher.levels.autoEdit',
  fullAccess: 'chat.modeSwitcher.levels.fullAccess',
  unrestricted: 'chat.modeSwitcher.levels.unrestricted',
  auto: 'chat.modeSwitcher.offScale.auto',
  autoReview: 'chat.modeSwitcher.offScale.autoReview',
  guarded: 'chat.modeSwitcher.offScale.guarded',
  compose: 'chat.modeSwitcher.offScale.compose',
  ask: 'chat.modeSwitcher.offScale.ask',
  dontAsk: 'chat.modeSwitcher.offScale.dontAsk',
  bypass: 'chat.modeSwitcher.offScale.bypass',
}

/** 思考强度档位 → 语言文件里的键。 */
const EFFORT_LEVEL_KEYS: Record<string, string> = {
  off: 'chat.thinkingEffortSwitcher.levels.off',
  on: 'chat.thinkingEffortSwitcher.levels.on',
  auto: 'chat.thinkingEffortSwitcher.levels.auto',
  adaptive: 'chat.thinkingEffortSwitcher.levels.adaptive',
  minimal: 'chat.thinkingEffortSwitcher.levels.minimal',
  low: 'chat.thinkingEffortSwitcher.levels.low',
  medium: 'chat.thinkingEffortSwitcher.levels.medium',
  high: 'chat.thinkingEffortSwitcher.levels.high',
  xhigh: 'chat.thinkingEffortSwitcher.levels.xhigh',
  max: 'chat.thinkingEffortSwitcher.levels.max',
}

/**
 * 兜底表：折叠后的名字或编号 → 语言文件里的键。
 *
 * 只在服务端给不出档位时才查它。它认得的是「大家都这么叫」的那几个说法，
 * 不是某一家的内部编号，所以同一行能覆盖多家：`none` / `off` 都是「关」，
 * `xhigh` / `extra high` 都是「很高」。
 */
const MODE_FALLBACK: Record<string, string> = {
  auto: 'chat.modeSwitcher.offScale.auto',
  autoreview: 'chat.modeSwitcher.offScale.autoReview',
  guarded: 'chat.modeSwitcher.offScale.guarded',
  compose: 'chat.modeSwitcher.offScale.compose',
  ask: 'chat.modeSwitcher.offScale.ask',
  dontask: 'chat.modeSwitcher.offScale.dontAsk',
  bypass: 'chat.modeSwitcher.offScale.bypass',
  bypasspermissions: 'chat.modeSwitcher.offScale.bypass',
  bypassapprovals: 'chat.modeSwitcher.offScale.bypass',
  fullaccess: 'chat.modeSwitcher.levels.unrestricted',
}

const EFFORT_FALLBACK: Record<string, string> = {
  off: 'chat.thinkingEffortSwitcher.levels.off',
  none: 'chat.thinkingEffortSwitcher.levels.off',
  on: 'chat.thinkingEffortSwitcher.levels.on',
  auto: 'chat.thinkingEffortSwitcher.levels.auto',
  adaptive: 'chat.thinkingEffortSwitcher.levels.adaptive',
  minimal: 'chat.thinkingEffortSwitcher.levels.minimal',
  low: 'chat.thinkingEffortSwitcher.levels.low',
  medium: 'chat.thinkingEffortSwitcher.levels.medium',
  high: 'chat.thinkingEffortSwitcher.levels.high',
  xhigh: 'chat.thinkingEffortSwitcher.levels.xhigh',
  extrahigh: 'chat.thinkingEffortSwitcher.levels.xhigh',
  max: 'chat.thinkingEffortSwitcher.levels.max',
}

/**
 * 名字比较用的折叠：小写、去首尾空白、压掉中间多余空白、去掉 `-` `_` 和撇号。
 *
 * 与后端 `normalizeOptionKey` 同源：`dontAsk` / `don't ask` / `dont-ask`
 * 必须折成同一个键，否则同一张兜底表在一侧命中、另一侧不命中。
 */
function fold(value: string): string {
  return value.trim().toLowerCase().replace(/[\s'_-]+/g, '')
}

/** 一层查找：先按上报的名字，再按内部编号。 */
function fallbackKey(table: Record<string, string>, name: string, id: string): string | undefined {
  if (name) {
    const hit = table[fold(name)]
    if (hit) return hit
  }
  if (id) {
    const hit = table[fold(id)]
    if (hit) return hit
  }
  return undefined
}

/**
 * 一个模式在界面上该叫什么。
 *
 * @param mode 服务端给的模式（`name` 是 agent 自己的叫法，`level` 是档位）
 * @returns 有档位时是共用的名字；没有档位时查兜底表；都查不到就是原名
 *          （任何情况下都不返回空字符串）
 */
export function modeDisplayName(mode: { id: string; name?: string; level?: string } | null | undefined): string {
  if (!mode) return ''
  const levelKey = mode.level ? MODE_LEVEL_KEYS[mode.level] : undefined
  if (levelKey) return gt(levelKey)

  const key = fallbackKey(MODE_FALLBACK, mode.name || '', mode.id || '')
  if (key) return gt(key)

  return mode.name || mode.id
}

/**
 * 一个思考强度在界面上该叫什么。
 *
 * 与模式同一套两层规则，只是没有「同一档要分开叫」那一族：强度的档位之间
 * 是同一个维度的粗细，不存在「都落在最高档但松紧不同」的情况。
 */
export function effortDisplayName(level: { id: string; name?: string; level?: string } | null | undefined): string {
  if (!level) return ''
  const levelKey = level.level ? EFFORT_LEVEL_KEYS[level.level] : undefined
  if (levelKey) return gt(levelKey)

  const key = fallbackKey(EFFORT_FALLBACK, level.name || '', level.id || '')
  if (key) return gt(key)

  return level.name || level.id
}
