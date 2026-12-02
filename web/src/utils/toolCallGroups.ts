/* eslint-disable @typescript-eslint/no-explicit-any -- chat blocks are untyped wire payloads, exactly the shape ContentBlocks already passes around */
/**
 * Grouping for the "compact tool calls" chat mode (设置 → 聊天 → 消息).
 *
 * One assistant turn routinely runs a dozen tools, and every tool renders as a
 * full-width pill, so the transcript turns into a wall of bars. This folds a
 * run of tool calls into one summary row that reports how many ran.
 *
 * Thinking chips between two tool calls are part of the same run: real turns
 * arrive as `thinking, tool, tool, thinking, tool, tool, …`, so requiring
 * strictly adjacent tool blocks would leave the fold with almost nothing to
 * merge. A run therefore spans tool calls AND the thinking chips between them;
 * the whole run collapses into the single row, which reports both counts.
 *
 * Pure function on purpose — the grouping rules are testable without mounting
 * the (very large) ContentBlocks component.
 */

import { TOOL_STATUS_INTERRUPTED } from '@/utils/toolStatus'

export interface ToolCallGroup {
  /** Index of the first block of the run (a tool or a thinking chip). */
  start: number
  /** Index of the last block of the run. */
  end: number
  /** How many tool calls the run contains. */
  toolCount: number
  /** How many thinking chips the run contains. */
  thinkingCount: number
  /** How many of those tools finished with `status === 'error'`. */
  failedCount: number
  /** How many were closed without a result (turn cancelled / agent crash). */
  interruptedCount: number
  /**
   * 1-based position of the tool that is EXECUTING inside the run; 0 when none
   * runs.
   *
   * That is the first tool that has not finished, not the last: a round can
   * announce several calls at once, and they run in order, so every later call
   * also sits at `!done` until its turn comes.
   */
  runningIndex: number
  /**
   * Whether a thinking chip in the run has not reported done yet. The caller
   * still gates this on the message being live — a finished turn can leave a
   * tail thinking block without `done`.
   */
  runningThinking: boolean
  /**
   * Icon/colour category of the running tool (`file` / `bash` / `search` …), or
   * `''` when nothing runs. The summary row wears this category's accent while
   * a tool runs, so it looks like the pill it is standing in for.
   */
  runningCategory: string
  /**
   * Raw tool name of the running tool, e.g. `Bash`. The row's leading icon is
   * resolved from it, so the row shows the tool actually running rather than a
   * generic "a run of tools" glyph. `''` when nothing runs.
   */
  runningToolName: string
  /** Display name of the running tool, e.g. "Bash". */
  runningName: string
  /**
   * Whether the step the row is standing in for is only QUEUED (announced with
   * its arguments, still waiting for an earlier call of the same batch). The
   * row then shows a waiting glyph instead of a spinner: a sequential batch
   * would otherwise paint several rings at once, as if every call ran together.
   */
  runningQueued: boolean
  /** One-line summary of the running tool, e.g. "npm test". */
  runningSummary: string
  /**
   * Name + summary of the last tool in the run that has one, e.g.
   * "Bash · rebuild the frontend"; `''` when no step has a summary.
   *
   * Computed HERE (one reverse scan per run, when the run is built) rather than
   * by the row: the transcript row re-renders on every streamed frame, and it
   * used to walk the run from its end twice per frame — once for the `v-if` on
   * the summary line and once for its text.
   */
  lastStepDetail: string
}

export interface ToolCallGroupOptions {
  /** Whether this block is a tool call the user wants folded. */
  isTool: (block: any, index: number) => boolean
  /** Whether this block is a thinking chip that may sit inside a run. */
  isThinking: (block: any, index: number) => boolean
  /** Display name, summary, colour category and raw name of the running tool. */
  describe: (block: any) => { name: string; summary: string; category: string; toolName: string }
  /**
   * Display name of a block, used for the settled row's "last step" line. Falls
   * back to `describe`.name so a caller that only supplies one namer keeps
   * working.
   */
  displayName?: (block: any) => string
  /** One-line summary of an arbitrary tool block (the row's own summariser). */
  summarize?: (block: any) => string
  /**
   * Whether a block counts as a FAILED step. Defaults to `status === 'error'`.
   *
   * A denied PermissionApproval also carries `status: 'error'` (the command
   * never ran because the user said no), but it is a decision, not a failure —
   * folding it must not make the row claim "N failed". The caller overrides
   * this to keep those out of the count.
   */
  isFailure?: (block: any) => boolean
}

export interface ToolCallGroups {
  groups: ToolCallGroup[]
  /** Every index that belongs to a run → its run. */
  byIndex: Map<number, ToolCallGroup>
}

/**
 * A single step (one tool, or one thinking chip) is clearer left alone than
 * folded into "1 operation", so a run must hold at least this many steps before
 * it collapses. Thinking counts as a step: a run of "thinking → one tool" is a
 * run, and leaving the thinking chip outside would split the transcript again.
 */
export const MIN_GROUPED_STEPS = 2

export function buildToolCallGroups(blocks: any[], opts: ToolCallGroupOptions): ToolCallGroups {
  const groups: ToolCallGroup[] = []
  const byIndex = new Map<number, ToolCallGroup>()
  const list = Array.isArray(blocks) ? blocks : []

  let i = 0
  while (i < list.length) {
    const startsRun = opts.isTool(list[i], i) || opts.isThinking(list[i], i)
    if (!startsRun) {
      i++
      continue
    }

    const start = i
    const toolIndices: number[] = []
    const thinkingIndices: number[] = []
    while (i < list.length && (opts.isTool(list[i], i) || opts.isThinking(list[i], i))) {
      if (opts.isTool(list[i], i)) toolIndices.push(i)
      else thinkingIndices.push(i)
      i++
    }
    const end = i - 1

    if (toolIndices.length + thinkingIndices.length < MIN_GROUPED_STEPS) continue

    let failedCount = 0
    let interruptedCount = 0
    let runningIndex = 0
    let runningBlock: any = null
    toolIndices.forEach((idx, order) => {
      const block = list[idx]
      const failed = opts.isFailure ? opts.isFailure(block) : block?.status === 'error'
      if (failed) failedCount++
      if (block?.status === TOOL_STATUS_INTERRUPTED) interruptedCount++
      // The FIRST unfinished tool is the one executing. A round may announce
      // several calls at once and they run in order, so every later call is
      // also `!done` until its turn arrives. Taking the LAST one made the row
      // name the wrong step ("第 3 步" while step 1 ran) and read a summary that
      // did not exist yet — a call's arguments only arrive when it is about to
      // run — so the row sat there without its description for the whole time
      // the earlier calls were working.
      if (block && !block.done && !runningIndex) {
        runningIndex = order + 1
        runningBlock = block
      }
    })

    const described = runningBlock
      ? opts.describe(runningBlock)
      : { name: '', summary: '', category: '', toolName: '' }
    let lastStepDetail = ''
    for (let idx = end; idx >= start; idx--) {
      const block = list[idx]
      if (!opts.isTool(block, idx)) continue
      const summary = opts.summarize ? opts.summarize(block) : ''
      if (!summary) continue
      const name = opts.displayName ? opts.displayName(block) : opts.describe(block).name
      lastStepDetail = name ? `${name} · ${summary}` : summary
      break
    }
    const group: ToolCallGroup = {
      start,
      end,
      toolCount: toolIndices.length,
      thinkingCount: thinkingIndices.length,
      failedCount,
      interruptedCount,
      runningIndex,
      runningQueued: !!runningBlock?.queued,
      runningThinking: thinkingIndices.some((idx) => list[idx] && !list[idx].done),
      runningCategory: described.category,
      runningToolName: described.toolName,
      runningName: described.name,
      runningSummary: described.summary,
      lastStepDetail,
    }
    groups.push(group)
    for (let idx = start; idx <= end; idx++) byIndex.set(idx, group)
  }

  return { groups, byIndex }
}
