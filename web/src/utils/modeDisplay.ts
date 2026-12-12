/**
 * 模式名的统一显示规则。
 *
 * 各家 CLI 给自己模式起的名字彼此对不上：同一个「改文件前问你」的授权，
 * 这家叫 Manual、那家叫 Always Ask、另一家叫 Standard。所以先看服务端给的
 * 档位（`tier`），有档位就用该档共用的中文名——用户看到两个智能体都写
 * 「改前确认」，就知道是同一回事。
 *
 * 没有被归档位的模式（`Auto review`、`Guarded`、`Compose`、`Ask`…），
 * 按 **agent 上报的名字** 查一张小表。按名字而不是按内部编号，是因为名字
 * 才是给人看的那层：Codex 的 `agent` 上报名字是 "Auto review"、Cursor 的
 * `agent` 上报名字是 "Agent"，两者不存在撞车。
 *
 * 查不到就显示原名。这是刻意的兜底，覆盖两种情况：
 *   - 全新的、还没人命名的模式；
 *   - Pi 上报的 "Thinking: low/high/…" —— 那是思考档位串进了模式列表，
 *     不属于权限模式，按"未知"处理，不翻译。
 * 显示原文至少诚实；猜一个中文名会让人以为它属于某一档。
 *
 * 三个展示位置共用这一份：会话抽屉的模式页签、输入栏上方的模式小标签、
 * 设置页的「首选模式」下拉。各写一遍必然会漂移。
 */
import { gt } from '@/composables/useLocale'

/** 档位号 → 语言文件里的键。 */
const TIER_LABEL_KEYS: Record<number, string> = {
  1: 'chat.modeSwitcher.tiers.readOnly',
  2: 'chat.modeSwitcher.tiers.askFirst',
  3: 'chat.modeSwitcher.tiers.autoEdit',
  4: 'chat.modeSwitcher.tiers.fullAccess',
}

/**
 * 归不进四档的模式：**上报的名字**（小写、去空白）→ 语言文件的键。
 *
 * 只用名字，不用内部编号：名字是给人看的那一层，也是唯一能区分
 * 「Codex 的 Auto review」和「Cursor 的 Agent」的东西。
 */
const SPECIAL_LABEL_BY_NAME: Record<string, string> = {
  auto: 'chat.modeSwitcher.special.auto',
  'auto review': 'chat.modeSwitcher.special.autoReview',
  guarded: 'chat.modeSwitcher.special.guarded',
  compose: 'chat.modeSwitcher.special.compose',
  ask: 'chat.modeSwitcher.special.ask',
  // 这三个都在"基本不拦"那一档里，但松紧不同，必须各有名字：
  // 不问会拒绝越界动作，跳过审批不会，完全放开连边界都不管。
  // 它们因此排在档位之前判定——否则同一个智能体里会出现三个"全部放行"。
  "don't ask": 'chat.modeSwitcher.special.dontAsk',
  'bypass permissions': 'chat.modeSwitcher.special.bypass',
  'bypass approvals': 'chat.modeSwitcher.special.bypass',
  'full access': 'chat.modeSwitcher.special.fullAccess',
}

/**
 * 名字优先于档位的模式：同一档里的几个模式松紧不同，合并成一个名字会让
 * 同一个智能体的下拉里出现重复选项。
 *
 * 只有"全部放行"这一档有这个问题——其他三档每个智能体最多一个模式。
 */
const NAME_BEFORE_TIER = new Set(['bypasspermissions', 'bypassapprovals', 'bypass', 'fullaccess', 'dontask'])

/** 名字比较用的折叠：小写、去首尾空白、压掉中间多余空白。 */
function normalizeName(name: string): string {
  return name.trim().toLowerCase().replace(/\s+/g, ' ')
}

/**
 * 一个模式在界面上该叫什么。
 *
 * @param mode 服务端给的模式（`name` 是 agent 自己的叫法，`tier` 是档位号）
 * @returns 有档位时是四档之一的名字；没有档位时按名字查特殊名；
 *          都查不到就是原名（任何情况下都不返回空字符串）
 */
export function modeDisplayName(mode: { id: string; name?: string; tier?: number } | null | undefined): string {
  if (!mode) return ''
  const reported = mode.name || ''
  const folded = reported ? normalizeName(reported) : ''
  const specialKey = folded ? SPECIAL_LABEL_BY_NAME[folded] : undefined

  // An explicitly distinct name wins over the tier: see NAME_BEFORE_TIER.
  if (specialKey && folded && NAME_BEFORE_TIER.has(folded.replace(/[\s'_-]/g, ''))) {
    return gt(specialKey)
  }

  const tierKey = mode.tier ? TIER_LABEL_KEYS[mode.tier] : undefined
  if (tierKey) return gt(tierKey)
  if (specialKey) return gt(specialKey)
  return reported || mode.id
}
