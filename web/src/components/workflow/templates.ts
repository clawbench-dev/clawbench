/**
 * 模板：新建流程时预填的节点、提示词和位置（规格 12.2）。
 *
 * 模板只是预填，机制上仍是普通节点——不引入「模板类型」。
 */
import type { Component } from 'vue'
import { FilePlus2, GitFork, SquarePen } from 'lucide-vue-next'
import type { WorkflowGraph, WorkflowNode, WorkflowEdge } from './api'
import { SELF_CHECK_TEMPLATE, defaultAgentIdForNewNode } from './graphAdapter'

export type TemplateId = 'blank' | 'makerReviewer' | 'parallelReview'

export interface TemplateOption {
  id: TemplateId
  titleKey: string
  descKey: string
  /** 卡片左上角的图标（与形状对应：单线 / 分叉 / 空白）。 */
  icon: Component
  /** 形状标签（串行 / 并行 / 单步）。 */
  shapeKey: string
}

export const TEMPLATE_OPTIONS: TemplateOption[] = [
  {
    id: 'makerReviewer',
    titleKey: 'workflow.list.tplMakerReviewer',
    descKey: 'workflow.list.tplMakerReviewerDesc',
    icon: SquarePen,
    shapeKey: 'workflow.list.tplShapeLinear',
  },
  {
    id: 'parallelReview',
    titleKey: 'workflow.list.tplParallelReview',
    descKey: 'workflow.list.tplParallelReviewDesc',
    icon: GitFork,
    shapeKey: 'workflow.list.tplShapeParallel',
  },
  {
    id: 'blank',
    titleKey: 'workflow.list.tplBlank',
    descKey: 'workflow.list.tplBlankDesc',
    icon: FilePlus2,
    shapeKey: 'workflow.list.tplShapeSingle',
  },
]

let seq = 0
function nid(prefix: string): string {
  seq += 1
  return `${prefix}${Date.now().toString(36)}${seq}`
}

/** 入口节点的开场提示词：先问清楚，再给结论（靠「允许提问」连续追问，没有轮数上限）。 */
const CLARIFY_PROMPT = `先别动手，把这次要做的事问清楚再开工。
一次只问最关键的 2-3 个问题：目标、范围、验收标准、明确不做什么。
信息够了（或对方说可以开始了）就停止提问，给出结论（目标、范围、约束、不做什么），交给后面的步骤。`

function agentNode(id: string, name: string, x: number, y: number, prompt: string): WorkflowNode {
  return {
    id,
    type: 'agent',
    name,
    x,
    y,
    agentId: defaultAgentIdForNewNode(),
    model: '',
    prompt,
    allowQuestion: false,
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 1800,
    confirm: { enabled: false, rejectTo: '', maxReworks: 2 },
  }
}

function edge(from: string, to: string, label = ''): WorkflowEdge {
  return { id: nid('e'), from, to, when: 'success', condition: { type: 'none' }, default: false, label, maxLoops: 3 }
}

const REVIEW_PROMPT = `只挑问题，不要重写。逐条列出：问题是什么、为什么是问题、建议怎么改。

待评审内容：
{{prev}}

${SELF_CHECK_TEMPLATE}`

/** 按模板生成一张新图。 */
export function buildTemplateGraph(id: TemplateId): WorkflowGraph {
  switch (id) {
    case 'makerReviewer': {
      const c = nid('n')
      const a = nid('n')
      const b = nid('n')
      const clarify = agentNode(c, '澄清', 40, 60, CLARIFY_PROMPT)
      clarify.allowQuestion = true
      return {
        version: 1,
        nodes: [
          clarify,
          agentNode(a, '执行', 260, 60, `按上一步确认的目标和范围完成任务，给出完整产出。\n\n{{prev}}`),
          agentNode(b, '评审', 480, 60, REVIEW_PROMPT),
        ],
        edges: [edge(c, a), edge(a, b)],
      }
    }
    case 'parallelReview': {
      const c = nid('n')
      const prepare = nid('n')
      const r1 = nid('n')
      const r2 = nid('n')
      const r3 = nid('n')
      const sum = nid('n')
      const clarify = agentNode(c, '澄清', 40, 160, CLARIFY_PROMPT)
      clarify.allowQuestion = true
      return {
        version: 1,
        nodes: [
          clarify,
          agentNode(prepare, '准备', 220, 160, `按上一步确认的目标整理一份待评审的材料。\n\n{{prev}}`),
          agentNode(r1, '评审 · 正确性', 400, 20, REVIEW_PROMPT),
          agentNode(r2, '评审 · 完整性', 400, 160, REVIEW_PROMPT),
          agentNode(r3, '评审 · 可维护性', 400, 300, REVIEW_PROMPT),
          agentNode(sum, '汇总意见', 580, 160, `综合下面几路评审意见，给出最终结论和修改清单（按优先级排序）。\n\n{{prev}}`),
        ],
        edges: [
          edge(c, prepare),
          edge(prepare, r1), edge(prepare, r2), edge(prepare, r3),
          edge(r1, sum), edge(r2, sum), edge(r3, sum),
        ],
      }
    }
    case 'blank':
    default: {
      const a = nid('n')
      const clarify = agentNode(a, '澄清', 40, 60, CLARIFY_PROMPT)
      clarify.allowQuestion = true
      return {
        version: 1,
        nodes: [clarify],
        edges: [],
      }
    }
  }
}
