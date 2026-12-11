<template>
  <div v-if="layers.length" class="wf-shape" :data-size="size" aria-hidden="true">
    <template v-for="(layer, i) in layers" :key="i">
      <span v-if="i > 0" class="wf-shape-link" />
      <span class="wf-shape-layer">
        <span
          v-for="(n, j) in layer.shown"
          :key="j"
          class="wf-shape-node"
          :data-type="n.type"
        />
        <span v-if="layer.more" class="wf-shape-more">+{{ layer.more }}</span>
      </span>
    </template>
  </div>
</template>

<script setup lang="ts">
/**
 * 流程形状：按「第几层」把节点压成一串小方块，层与层之间一根短线。
 *
 * 刻意不按画布坐标缩放——图一大，缩略图就缩成一片看不清的碎点。这里每个
 * 方块都是固定大小：串行是一排，分叉是一层里几个方块并排，汇聚再收回来；
 * 层数多时自动换行，复杂图也只是变成几行扁平方块。
 */
import { computed } from 'vue'
import type { WorkflowPreviewEdge, WorkflowPreviewNode } from './api'

const props = defineProps<{
  nodes: WorkflowPreviewNode[]
  edges: WorkflowPreviewEdge[]
  /** `sm` 用在列表卡片，`md` 用在新建流程的模板卡。 */
  size?: 'sm' | 'md'
}>()

/** 一层里最多画几个方块，多出来的折成 +N。 */
const MAX_PER_LAYER = 4

interface Layer {
  shown: WorkflowPreviewNode[]
  more: number
}

/**
 * 按最长路径算层号（Kahn 拓扑）。回边会让一部分节点进不了队列，那些节点
 * 挂在「已知前驱的下一层」，至少不会整块消失。
 */
function layerize(nodes: WorkflowPreviewNode[], edges: WorkflowPreviewEdge[]): Layer[] {
  const index = new Map(nodes.map((n, i) => [n.id, i]))
  const next: number[][] = nodes.map(() => [])
  const indeg = nodes.map(() => 0)
  for (const e of edges) {
    const a = index.get(e.from)
    const b = index.get(e.to)
    if (a === undefined || b === undefined || a === b) continue
    next[a].push(b)
    indeg[b] += 1
  }

  const depth = nodes.map(() => 0)
  const queue = nodes.map((_, i) => i).filter((i) => indeg[i] === 0)
  const settled = new Set(queue)
  while (queue.length) {
    const i = queue.shift() as number
    for (const j of next[i]) {
      depth[j] = Math.max(depth[j], depth[i] + 1)
      indeg[j] -= 1
      if (indeg[j] === 0) {
        queue.push(j)
        settled.add(j)
      }
    }
  }

  // 环里的节点：跟着已知前驱往下排，没有已知前驱就留在第一层。
  for (let i = 0; i < nodes.length; i += 1) {
    if (settled.has(i)) continue
    let d = 0
    for (let j = 0; j < nodes.length; j += 1) {
      if (next[j].includes(i) && settled.has(j)) d = Math.max(d, depth[j] + 1)
    }
    depth[i] = d
  }

  const byDepth = new Map<number, WorkflowPreviewNode[]>()
  nodes.forEach((n, i) => {
    const list = byDepth.get(depth[i]) ?? []
    list.push(n)
    byDepth.set(depth[i], list)
  })
  return [...byDepth.keys()]
    .sort((a, b) => a - b)
    .map((d) => {
      const all = byDepth.get(d) ?? []
      return { shown: all.slice(0, MAX_PER_LAYER), more: Math.max(0, all.length - MAX_PER_LAYER) }
    })
}

const layers = computed(() => layerize(props.nodes, props.edges))
</script>

<style scoped>
.wf-shape {
  --chip: calc(15 * var(--dp));
  --chip-gap: calc(3 * var(--dp));
  --layer-gap: calc(4 * var(--dp));
  --link-w: calc(9 * var(--dp));

  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: calc(4 * var(--dp)) 0;
}

.wf-shape[data-size='md'] {
  --chip: calc(19 * var(--dp));
  --chip-gap: calc(3 * var(--dp));
  --layer-gap: calc(5 * var(--dp));
  --link-w: calc(11 * var(--dp));
}

.wf-shape-layer {
  display: inline-flex;
  align-items: center;
  gap: var(--chip-gap);
}

.wf-shape-node {
  flex: none;
  width: var(--chip);
  height: calc(var(--chip) * 0.55);
  border-radius: calc(2.5 * var(--dp));
  background: color-mix(in srgb, var(--accent-color) 55%, transparent);
}

.wf-shape-node[data-type='script'] {
  background: transparent;
  box-shadow: inset 0 0 0 1.2px color-mix(in srgb, var(--text-muted) 60%, transparent);
}

/* 层与层之间的连线。换行时它留在上一行末尾，正好是「接下一层」的意思。 */
.wf-shape-link {
  flex: none;
  width: var(--link-w);
  height: 1px;
  margin: 0 var(--layer-gap);
  background: color-mix(in srgb, var(--text-muted) 45%, transparent);
}

.wf-shape-more {
  flex: none;
  font-size: calc(9 * var(--dp));
  line-height: var(--chip);
  color: var(--text-muted);
}
</style>
