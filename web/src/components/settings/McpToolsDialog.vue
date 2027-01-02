<template>
  <BottomSheet
    :open="open"
    size="narrow"
    maximized
    auto
    @close="emit('close')"
  >
    <!-- Header 走共享插槽：只传 :title 时外壳渲染的是 .bs-title，那一档样式
         只在宽屏居中卡片里存在，窄屏底部抽屉会退化成没有字号/字重的裸文本，
         跟其它抽屉的头不一样。图标 + .bs-header-title 才是全站统一的抽屉头。 -->
    <template #header>
      <ListChecks :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ t('settings.items.mcpToolsTitle') }}</span>
    </template>

    <div class="mcp-tools">
      <p class="mcp-tools__intro">{{ t('settings.items.mcpToolsIntro') }}</p>

      <!-- 顶部批量操作：全选 / 全不选 / 只选只读 -->
      <div class="mcp-tools__toolbar">
        <button class="fbtn" type="button" :disabled="busy" @click="selectAll">
          {{ t('settings.items.mcpToolsSelectAll') }}
        </button>
        <button class="fbtn" type="button" :disabled="busy" @click="selectNone">
          {{ t('settings.items.mcpToolsSelectNone') }}
        </button>
        <button class="fbtn" type="button" :disabled="busy" @click="selectReadOnly">
          {{ t('settings.items.mcpToolsSelectReadOnly') }}
        </button>
      </div>

      <div v-if="loading" class="mcp-tools__state">{{ t('common.loading') }}</div>
      <div v-else-if="loadError" class="mcp-tools__state mcp-tools__state--error">
        {{ t('settings.items.mcpToolsLoadFailed') }}
      </div>

      <div v-else class="mcp-tools__groups">
        <section v-for="g in groups" :key="g.key" class="mcp-tools__group">
          <!-- 组级勾选：点方框整组开关；点组名仍只折叠，互不干扰 -->
          <div class="mcp-tools__group-top">
            <input
              type="checkbox"
              class="settings-item__choice"
              :checked="allIn(g.items)"
              :indeterminate="someIn(g.items)"
              :disabled="busy"
              :aria-label="t('settings.items.mcpToolsToggleGroup')"
              @change="setGroup(g.items, ($event.target as HTMLInputElement).checked)"
            />
            <button
              type="button"
              class="mcp-tools__group-head"
              :aria-expanded="!collapsed[g.key]"
              @click="toggleGroup(g.key)"
            >
              <ChevronRight :size="14" class="mcp-tools__chevron" :class="{ 'mcp-tools__chevron--open': !collapsed[g.key] }" />
              <span class="mcp-tools__group-name">{{ t(`settings.items.mcpToolGroup.${g.key}`) }}</span>
              <span class="mcp-tools__group-count">{{ countIn(g.items) }}/{{ g.items.length }}</span>
            </button>
          </div>

          <div v-if="!collapsed[g.key]" class="mcp-tools__rows">
            <label v-for="tool in g.items" :key="tool.name" class="mcp-tools__row">
              <input
                type="checkbox"
                class="settings-item__choice"
                :checked="!!draft[tool.name]"
                :disabled="busy"
                @change="setTool(tool.name, ($event.target as HTMLInputElement).checked)"
              />
              <span class="mcp-tools__label">{{ tool.label }}</span>
              <code class="mcp-tools__code">{{ tool.name }}</code>
              <span v-if="tool.needsConfirm" class="mcp-tools__danger">
                {{ t('settings.items.mcpToolNeedsConfirm') }}
              </span>
            </label>
          </div>
        </section>
      </div>

      <div v-if="saveError" class="mcp-tools__state mcp-tools__state--error">
        {{ t('settings.items.mcpToolsSaveFailed', { reason: saveError }) }}
      </div>
    </div>

    <template #footer>
      <span class="mcp-tools__footer-count">
        {{ t('settings.items.mcpToolsSelected', { count: selectedCount }) }}
      </span>
      <button type="button" class="fbtn fbtn--lg" :disabled="busy" @click="emit('close')">
        {{ t('common.cancel') }}
      </button>
      <!-- 加载失败时禁保存：此时草稿可能不对应服务端状态，整份替换会误清空配置 -->
      <button type="button" class="fbtn fbtn--lg fbtn-primary" :disabled="busy || loading || !!loadError" @click="save">
        {{ t('common.save') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, ListChecks } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import { useMcpTools, type McpTool, type McpToolGroup } from '@/composables/useMcpTools'
import '@/assets/modal-footer-btn.css'

/**
 * ClawBench 内置 MCP 工具勾选弹窗。
 *
 * 不勾选的工具根本不会声明给模型（不占上下文）；取消勾选后正在进行的对话
 * 需要重连才生效——这两句写在副标题里，避免用户以为保存即对所有会话立即生效。
 */

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved'): void }>()

const { t } = useI18n()
const { tools, loading, loadError, load, save: saveTools } = useMcpTools()

/**
 * 分组展示顺序：与后端的 Groups() 一致，其他兜底组放最后。
 *
 * 这张表是手写的，后端 `Groups()` 里出现而这里没有的组会整组落进「其他」——
 * 所以 `McpToolsDialog.test.ts` 有一条测试逐个比对两边（顺序也要一致）。
 */
const GROUP_ORDER: McpToolGroup[] = [
    'history', 'session', 'kb', 'usage', 'task', 'todo', 'workflow', 'agent', 'skill', 'memory', 'mcp',
    'profile', 'secret', 'device', 'proxy', 'browser', 'other',
]

/** 本地草稿：工具名 → 是否勾选。保存前只改这里，不动服务端。 */
const draft = reactive<Record<string, boolean>>({})
const collapsed = reactive<Record<string, boolean>>({})
const busy = ref(false)
const saveError = ref('')

function resetDraft() {
    for (const key of Object.keys(draft)) delete draft[key]
    for (const tool of tools.value) draft[tool.name] = tool.enabled
}

const groups = computed(() => {
    const buckets = new Map<McpToolGroup, McpTool[]>()
    for (const tool of tools.value) {
        const g = (GROUP_ORDER.includes(tool.group) ? tool.group : 'other') as McpToolGroup
        const arr = buckets.get(g) ?? []
        arr.push(tool)
        buckets.set(g, arr)
    }
    return GROUP_ORDER.filter((g) => buckets.has(g)).map((key) => ({ key, items: buckets.get(key)! }))
})

const selectedCount = computed(() => tools.value.filter((t) => draft[t.name]).length)

function countIn(items: McpTool[]): number {
    return items.filter((t) => draft[t.name]).length
}

/** 整组都选中了没有。空组按未选中处理。 */
function allIn(items: McpTool[]): boolean {
    return items.length > 0 && items.every((t) => draft[t.name])
}

/** 部分选中：方框显示成半选，提示「这组还有没勾的」。 */
function someIn(items: McpTool[]): boolean {
    return !allIn(items) && items.some((t) => draft[t.name])
}

/** 组级开关：整组一次性选中或取消。 */
function setGroup(items: McpTool[], checked: boolean) {
    for (const tool of items) draft[tool.name] = checked
}

function toggleGroup(key: string) {
    collapsed[key] = !collapsed[key]
}

function setTool(name: string, checked: boolean) {
    draft[name] = checked
}

function selectAll() {
    for (const tool of tools.value) draft[tool.name] = true
}

function selectNone() {
    for (const tool of tools.value) draft[tool.name] = false
}

/** 只选只读：只看 readOnly，危险工具一律不选。 */
function selectReadOnly() {
    for (const tool of tools.value) draft[tool.name] = tool.readOnly && !tool.needsConfirm
}

async function save() {
    if (busy.value) return
    busy.value = true
    saveError.value = ''
    try {
        const enabled = tools.value.filter((t) => draft[t.name]).map((t) => t.name)
        await saveTools(enabled)
        emit('saved')
        emit('close')
    } catch (err) {
        // 保存失败必须让用户看见原因，弹窗保持打开以便重试
        saveError.value = err instanceof Error ? err.message : String(err)
    } finally {
        busy.value = false
    }
}

// 每次打开都重新拉一次（其它设备或 AI 可能刚改过），并用服务端状态重建草稿。
watch(
    () => props.open,
    async (val) => {
        if (!val) return
        saveError.value = ''
        // 拉取失败时 tools 是空或旧数据；据此重建草稿会变成「全不选」，
        // 用户随手点保存就会发出 enabled: [] 把配置全部关掉。所以只在成功后重建。
        const ok = await load()
        if (!ok) return
        resetDraft()
    },
)
</script>

<style scoped>
.mcp-tools {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: 0 var(--space-6) var(--space-4);
  min-height: 0;
}
.mcp-tools__intro {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}
.mcp-tools__toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
}
.mcp-tools__state {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.mcp-tools__state--error {
  color: var(--color-red);
}
.mcp-tools__groups {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  overflow-y: auto;
  min-height: 0;
}
.mcp-tools__group {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  padding: var(--space-3) var(--space-4);
}
.mcp-tools__group-top {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}
.mcp-tools__group-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
  color: var(--text-primary);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  flex: 1;
  text-align: left;
}
.mcp-tools__chevron {
  transition: transform var(--duration-base) ease;
  color: var(--text-muted);
}
.mcp-tools__chevron--open {
  transform: rotate(90deg);
}
.mcp-tools__group-name {
  flex: 1;
}
.mcp-tools__group-count {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}
.mcp-tools__rows {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.mcp-tools__row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  cursor: pointer;
}
.mcp-tools__label {
  flex: 1;
  min-width: 0;
}
.mcp-tools__code {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.mcp-tools__danger {
  font-size: var(--font-size-sm);
  color: var(--color-red);
  border: 1px solid color-mix(in srgb, var(--color-red) 45%, transparent);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-2);
  white-space: nowrap;
}
.mcp-tools__footer-count {
  margin-right: auto;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
</style>
