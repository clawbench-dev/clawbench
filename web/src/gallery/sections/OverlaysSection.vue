<template>
  <div class="overlays">
    <DemoCard
      title="ModalDialog 模态对话框"
      file="web/src/components/common/ModalDialog.vue"
      desc="弹窗唯一外壳。宽度只有两档：size=narrow（表单、确认）与 size=wide（diff、表格、长文），不允许调用方自定宽度。内容区不带内边距，需要调用方自己加。"
      code="<ModalDialog :open=&quot;open&quot; title=&quot;重命名&quot; size=&quot;narrow&quot; @close=&quot;open = false&quot;>
  <div class=&quot;my-body&quot;>…</div>
  <template #footer>
    <button class=&quot;fbtn fbtn--lg&quot; @click=&quot;open = false&quot;>取消</button>
    <button class=&quot;fbtn fbtn--lg fbtn-primary&quot;>确认</button>
  </template>
</ModalDialog>"
    >
      <div class="btn-row">
        <button class="fbtn" @click="modal = 'narrow'">打开 narrow</button>
        <button class="fbtn" @click="modal = 'wide'">打开 wide</button>
      </div>
      <ModalDialog
        :open="modal !== ''"
        :title="modal === 'wide' ? '较宽的对话框' : '较窄的对话框'"
        :size="modal === 'wide' ? 'wide' : 'narrow'"
        @close="modal = ''"
      >
        <div class="modal-body-pad">
          <p>内容区不带内边距（见注释），调用方要自己加。</p>
          <p v-if="modal === 'wide'">这一档用于 diff、代码、表格等需要更多横向空间的内容。</p>
        </div>
        <template #footer>
          <button class="fbtn fbtn--lg" @click="modal = ''">取消</button>
          <button class="fbtn fbtn--lg fbtn-primary" @click="modal = ''">确认</button>
        </template>
      </ModalDialog>
    </DemoCard>

    <DemoCard
      title="BottomSheet 底部抽屉 / 宽屏居中卡片"
      file="web/src/components/common/BottomSheet.vue"
      desc="手机上是底部上滑抽屉，宽屏下自动变成居中卡片。auto 按内容自适应高度，fullscreen 铺满。同样只有 narrow / wide 两档宽度。"
      code="<BottomSheet :open=&quot;open&quot; title=&quot;选择主题&quot; auto @close=&quot;open = false&quot;>
  内容
  <template #footer>
    <button class=&quot;fbtn fbtn--lg fbtn-primary&quot;>完成</button>
  </template>
</BottomSheet>"
    >
      <div class="btn-row">
        <button class="fbtn" @click="sheet = true">打开抽屉（auto）</button>
        <button class="fbtn" @click="sheetWide = true">打开宽抽屉（wide）</button>
      </div>
      <BottomSheet :open="sheet" title="选择主题" auto @close="sheet = false">
        <div class="modal-body-pad">
          <p>抽屉内容区同样不带内边距。</p>
        </div>
        <template #footer>
          <button class="fbtn fbtn--lg" @click="sheet = false">取消</button>
          <button class="fbtn fbtn--lg fbtn-primary" @click="sheet = false">完成</button>
        </template>
      </BottomSheet>
      <BottomSheet :open="sheetWide" title="宽抽屉" size="wide" auto @close="sheetWide = false">
        <div class="modal-body-pad">
          <p>宽屏下它是居中的卡片，窄屏下仍是底部抽屉。</p>
        </div>
      </BottomSheet>
    </DemoCard>

    <DemoCard
      title="PopupMenu 弹出菜单"
      file="web/src/components/common/PopupMenu.vue"
      desc="锚在某个元素上的浮层：自动避让视口、溢出滚动、点外面关闭。菜单项用全局的 .context-menu-item / .context-menu-divider，不要写在组件 scoped 样式里（条目在 Teleport 里，scoped 匹配不上）。"
      code="<button ref=&quot;btn&quot; @click=&quot;show = true&quot;>打开菜单</button>
<PopupMenu v-model:show=&quot;show&quot; :target-element=&quot;btn&quot;>
  <div class=&quot;context-menu-item&quot;>重命名</div>
  <div class=&quot;context-menu-divider&quot; />
  <div class=&quot;context-menu-item danger&quot;>删除</div>
</PopupMenu>"
    >
      <div class="btn-row">
        <button ref="menuBtn" class="fbtn" @click="menu = !menu">打开菜单</button>
        <button ref="appMenuBtn" class="fbtn" @click="appMenu = !appMenu">appSurface 菜单</button>
      </div>
      <PopupMenu v-model:show="menu" :target-element="menuBtn">
        <div class="context-menu-item"><Pencil :size="14" /> 重命名</div>
        <div class="context-menu-item"><Copy :size="14" /> 复制</div>
        <div class="context-menu-item active"><Share2 :size="14" /> 已分享 <span class="wrap-check">✓</span></div>
        <div class="context-menu-divider" />
        <div class="context-menu-item danger"><Trash2 :size="14" /> 删除</div>
      </PopupMenu>
      <PopupMenu v-model:show="appMenu" :target-element="appMenuBtn" app-surface :max-width="240">
        <div class="app-menu-title">快捷操作</div>
        <div class="app-menu-scroll">
          <div class="app-menu-item">新建会话</div>
          <div class="app-menu-item">打开设置</div>
        </div>
      </PopupMenu>
    </DemoCard>

    <DemoCard
      title="DialogOverlay / useDialog 确认与输入弹窗"
      file="web/src/components/common/DialogOverlay.vue"
      desc="全站共用的 confirm / prompt / alert。DialogOverlay 在根上挂一次，调用方用 useDialog() 打开，返回 Promise。"
      code="const dlg = useDialog()
const ok = await dlg.confirm('确定删除吗？', { title: '删除', dangerous: true })
const name = await dlg.prompt('输入新名称', { placeholder: '名称' })
await dlg.alert('已完成')"
    >
      <div class="btn-row">
        <button class="fbtn" @click="askConfirm">confirm</button>
        <button class="fbtn" @click="askPrompt">prompt</button>
        <button class="fbtn" @click="askAlert">alert</button>
      </div>
      <div class="muted">上次结果：{{ lastDialog || '（还没弹过）' }}</div>
      <DialogOverlay />
    </DemoCard>

    <DemoCard
      title="ToastNotification / useToast"
      file="web/src/components/common/ToastNotification.vue"
      desc="顶部结果提示，五种类型（success / warning / error / info / loading）。成功/提示/进行中是胶囊，警告/错误是带左竖条的圆角矩形。ToastNotification 在根上挂一次，调用方用 useToast().show/success/warning/error/info。"
      code="const toast = useToast()
toast.success('已保存')
toast.warning('当前连接不稳定，操作可能中断')
toast.error('保存失败')
toast.show('正在导出…', { type: 'loading', duration: 0 })"
    >
      <div class="btn-row">
        <button class="fbtn" @click="toast.success('已保存')">success</button>
        <button class="fbtn" @click="toast.warning('当前连接不稳定，操作可能中断')">warning</button>
        <button class="fbtn" @click="toast.error('保存失败')">error</button>
        <button class="fbtn" @click="toast.info('已复制到剪贴板')">info</button>
        <button class="fbtn" @click="toast.show('正在导出…', { type: 'loading', duration: 0 })">loading</button>
      </div>
      <ToastNotification :toast="toast" />
    </DemoCard>

    <DemoCard
      title="UploadConflictDialog 上传冲突"
      file="web/src/components/common/UploadConflictDialog.vue"
      desc="拖入文件与现有文件重名时询问：覆盖 / 自动重命名 / 取消。根上挂一次，调用 askUploadConflict 拿 Promise。"
      code="const choice = await askUploadConflict([{ name: 'a.txt', relpath: '', path: 'a.txt' }])"
    >
      <div class="btn-row">
        <button class="fbtn" @click="showConflict">弹出上传冲突</button>
      </div>
      <div class="muted">上次选择：{{ conflictChoice || '（还没选过）' }}</div>
      <UploadConflictDialog />
    </DemoCard>

    <DemoCard
      title="TableRowModal 表格单行查看"
      file="web/src/components/common/TableRowModal.vue"
      desc="表格里点一行时弹出的纵向字段视图（headers / rows / currentIndex），带上一行 / 下一行。"
      code="<TableRowModal :data=&quot;{ headers, rows, currentIndex: 0 }&quot; @close=&quot;row = null&quot; @prev=&quot;…&quot; @next=&quot;…&quot; />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="rowData = { headers: ['名称', '大小', '修改时间'], rows: [['a.txt', '1.2 KB', '2026-12-27'], ['b.zip', '4.8 MB', '2026-12-26']], currentIndex: 0 }">打开表格行</button>
      </div>
      <TableRowModal
        :data="rowData"
        @close="rowData = null"
        @prev="rowData && (rowData = { ...rowData, currentIndex: Math.max(0, rowData.currentIndex - 1) })"
        @next="rowData && (rowData = { ...rowData, currentIndex: Math.min(rowData.rows.length - 1, rowData.currentIndex + 1) })"
      />
    </DemoCard>

    <DemoCard
      title="CodeEditorModal 代码编辑弹窗"
      file="web/src/components/common/CodeEditorModal.vue"
      desc="在抽屉里编辑一段脚本 / 文本（CodeMirror），保存时 emit save。"
      code="<CodeEditorModal :open=&quot;open&quot; title=&quot;编辑脚本&quot; language=&quot;shell&quot; v-model=&quot;code&quot; @close=&quot;open = false&quot; @save=&quot;save&quot; />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="codeOpen = true">打开代码编辑</button>
      </div>
      <div class="muted">已保存内容：{{ savedCode || '（还没保存）' }}</div>
      <CodeEditorModal :open="codeOpen" title="编辑脚本" language="shell" v-model="codeDraft" @close="codeOpen = false" @save="onCodeSave" />
    </DemoCard>

    <DemoCard
      title="TranslateSheet 翻译抽屉"
      file="web/src/components/common/TranslateSheet.vue"
      desc="选中文本后的翻译结果抽屉：源文、语言切换、译文与复制。"
      code="<TranslateSheet :open=&quot;open&quot; text=&quot;Hello&quot; @close=&quot;open = false&quot; />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="translateOpen = true">打开翻译抽屉</button>
      </div>
      <TranslateSheet :open="translateOpen" text="Hello, ClawBench" @close="translateOpen = false" />
    </DemoCard>

    <DemoCard
      title="ServerSwitchDialog / SessionPickerDialog / AgentSelectorDrawer"
      file="web/src/components/common/AgentSelectorDrawer.vue"
      desc="三个业务抽屉：切换服务器、选会话、选专家（支持单选 / 多选 / 群聊主持人 / 工作流）。"
      code="<AgentSelectorDrawer :open=&quot;open&quot; v-model=&quot;agentId&quot; title=&quot;选择专家&quot; @update:open=&quot;open = $event&quot; />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="serverOpen = true">切换服务器</button>
        <button class="fbtn" @click="sessionOpen = true">选择会话</button>
        <button class="fbtn" @click="agentOpen = true">选择专家</button>
      </div>
      <ServerSwitchDialog :open="serverOpen" @close="serverOpen = false" />
      <SessionPickerDialog :open="sessionOpen" @close="sessionOpen = false" />
      <AgentSelectorDrawer :open="agentOpen" v-model="agentId" title="选择专家" @update:open="agentOpen = $event" />
    </DemoCard>

    <DemoCard
      title="IosInstallDrawer / ShortcutTipsDialog / SearchDrawer"
      file="web/src/components/common/SearchDrawer.vue"
      desc="iOS 安装引导抽屉、快捷键提示表、文件内搜索抽屉。"
      code="<IosInstallDrawer :open=&quot;open&quot; @close=&quot;open = false&quot; />
<ShortcutTipsDialog :open=&quot;open&quot; @close=&quot;open = false&quot; />
<SearchDrawer :open=&quot;open&quot; :file=&quot;file&quot; view-mode=&quot;raw&quot; @close=&quot;open = false&quot; />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="iosOpen = true">iOS 安装引导</button>
        <button class="fbtn" @click="tipsOpen = true">快捷键提示</button>
        <button class="fbtn" @click="searchOpen = true">文件内搜索</button>
      </div>
      <IosInstallDrawer :open="iosOpen" @close="iosOpen = false" />
      <ShortcutTipsDialog :open="tipsOpen" @close="tipsOpen = false" />
      <SearchDrawer :open="searchOpen" :file="searchFile" view-mode="raw" @close="searchOpen = false" />
    </DemoCard>

    <DemoCard
      title="QuoteQuestionBar 引用条"
      file="web/src/components/common/QuoteQuestionBar.vue"
      desc="选中文本后浮出的引用 / 评论工具条，可展开成输入框。它会监听全局点击与 Esc，点外面或按 Esc 就 emit close。"
      code="<QuoteQuestionBar :visible=&quot;visible&quot; :quote-data=&quot;{ text: '选中的文本' }&quot; @close=&quot;visible = false&quot; />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="quoteVisible = true">显示引用条</button>
      </div>
      <QuoteQuestionBar
        :visible="quoteVisible"
        :quote-data="{ text: '这是选中的一段文本，用来演示引用条。' }"
        @close="quoteVisible = false"
      />
    </DemoCard>

    <DemoCard
      title="CompletionMenu / CompletionPopover"
      file="web/src/components/common/CompletionMenu.vue"
      desc="CompletionMenu 是 @ / # 补全的候选菜单；CompletionPopover 是任务 / 会话完成时右下角（手机顶部）的完成提示卡片。"
      code="<CompletionMenu :items=&quot;items&quot; :active-index=&quot;0&quot; :show=&quot;show&quot; :target-element=&quot;btn&quot; />
useCompletionPopover().push({ groupKey: 'k', eventLabel: '已完成', eventTone: 'success', title: '会话', body: '…', kind: 'session' })"
    >
      <div class="btn-row">
        <button ref="completionBtn" class="fbtn" @click="completion = !completion">打开补全菜单</button>
        <button class="fbtn" @click="pushCompletion">弹完成提示</button>
      </div>
      <CompletionMenu
        :items="completionItems"
        :active-index="0"
        :show="completion"
        :target-element="completionBtn"
        @update:show="completion = $event"
      />
      <CompletionPopover />
    </DemoCard>

    <DemoCard
      title="ConnectionOverlay 重连遮罩"
      file="web/src/components/common/ConnectionOverlay.vue"
      desc="全屏连接状态遮罩：服务重启时立刻出现，断线超过 5 秒才出现（避免闪一下）。点下面按钮会显示 2.5 秒后自动收起（示例用）。"
      code="// 由 useConnectionOverlay 的 mode 驱动，根上挂一次即可
<ConnectionOverlay />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="flashConnectionOverlay">显示重连遮罩（2.5 秒）</button>
      </div>
      <ConnectionOverlay />
    </DemoCard>

    <DemoCard
      title="BlockLandscape 块级横屏查看"
      file="web/src/components/common/BlockLandscape.vue"
      desc="表格 / 代码块的全屏查看层。由块头部的横屏按钮经 openBlockLandscape(wrapper) 打开；DataTable 走实时渲染，其余是克隆。"
      code="openBlockLandscape(wrapperEl, triggerEl)
closeBlockLandscape()"
    >
      <div class="btn-row">
        <button class="fbtn" @click="openLandscape">全屏查看下面的表格</button>
      </div>
      <div ref="landscapeWrapper" class="table-block-wrapper landscape-demo">
        <table>
          <thead><tr><th>列 A</th><th>列 B</th><th>列 C</th></tr></thead>
          <tbody>
            <tr><td>1</td><td>2</td><td>3</td></tr>
            <tr><td>4</td><td>5</td><td>6</td></tr>
          </tbody>
        </table>
        <button class="table-block-landscape-btn" type="button" title="横屏查看" @click="openLandscape">横屏</button>
      </div>
      <BlockLandscape />
    </DemoCard>

    <DemoCard
      title="UsageMeterPopover / SystemResourcesPanel"
      file="web/src/components/common/UsageMeterPopover.vue"
      desc="用量胶囊（带浮层）与系统资源面板。两者都读全局状态，样例里传入固定数据。"
      code="<UsageMeterPopover :status=&quot;meterStatus&quot; state=&quot;ok&quot; :fill-percent=&quot;42&quot; :expected-percent=&quot;38&quot; />
<SystemResourcesPanel ws-status=&quot;connected&quot; />"
    >
      <div class="meter-row">
        <UsageMeterPopover :status="meterStatus" state="ok" :fill-percent="42" :expected-percent="38" />
        <UsageMeterPopover :status="{ enabled: false, dayInCycle: 0, actual: 0, expected: 0, remainingDays: 0, projectedExhaustDay: 0 }" state="off" :fill-percent="0" :expected-percent="0" />
      </div>
      <div class="resources-frame">
        <SystemResourcesPanel ws-status="connected" />
      </div>
    </DemoCard>

    <DemoCard
      title="SingleTabBlocked 单标签页拦截"
      file="web/src/components/common/SingleTabBlocked.vue"
      desc="同一时刻只允许一个标签页跑应用，第二个标签页整页显示它。"
      code="<SingleTabBlocked />"
    >
      <div class="blocked-frame">
        <SingleTabBlocked />
      </div>
    </DemoCard>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { Pencil, Copy, Share2, Trash2 } from 'lucide-vue-next'
import DemoCard from '../DemoCard.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import DialogOverlay from '@/components/common/DialogOverlay.vue'
import ToastNotification from '@/components/common/ToastNotification.vue'
import UploadConflictDialog from '@/components/common/UploadConflictDialog.vue'
import TableRowModal from '@/components/common/TableRowModal.vue'
import CodeEditorModal from '@/components/common/CodeEditorModal.vue'
import TranslateSheet from '@/components/common/TranslateSheet.vue'
import ServerSwitchDialog from '@/components/common/ServerSwitchDialog.vue'
import SessionPickerDialog from '@/components/common/SessionPickerDialog.vue'
import AgentSelectorDrawer from '@/components/common/AgentSelectorDrawer.vue'
import IosInstallDrawer from '@/components/common/IosInstallDrawer.vue'
import ShortcutTipsDialog from '@/components/common/ShortcutTipsDialog.vue'
import SearchDrawer from '@/components/common/SearchDrawer.vue'
import QuoteQuestionBar from '@/components/common/QuoteQuestionBar.vue'
import CompletionMenu from '@/components/common/CompletionMenu.vue'
import CompletionPopover from '@/components/common/CompletionPopover.vue'
import ConnectionOverlay from '@/components/common/ConnectionOverlay.vue'
import BlockLandscape from '@/components/common/BlockLandscape.vue'
import UsageMeterPopover from '@/components/common/UsageMeterPopover.vue'
import SystemResourcesPanel from '@/components/common/SystemResourcesPanel.vue'
import SingleTabBlocked from '@/components/common/SingleTabBlocked.vue'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { askUploadConflict } from '@/composables/useUploadConflict'
import { useCompletionPopover } from '@/composables/useCompletionPopover'
import { restartingOverlay } from '@/composables/useSettingsNavigation'
import { openBlockLandscape } from '@/composables/useBlockLandscape'
import type { UsageMeterStatus } from '@/composables/useUsageMeter'
import type { CompletionItem } from '@/utils/completionMatch'

const modal = ref('')
const sheet = ref(false)
const sheetWide = ref(false)
const menu = ref(false)
const appMenu = ref(false)
const menuBtn = ref<HTMLElement | null>(null)
const appMenuBtn = ref<HTMLElement | null>(null)
const toast = useToast()
const dialog = useDialog()
const lastDialog = ref('')
const conflictChoice = ref('')
const rowData = ref<{ headers: string[]; rows: string[][]; currentIndex: number } | null>(null)
const codeOpen = ref(false)
const codeDraft = ref('#!/bin/sh\necho "hello"\n')
const savedCode = ref('')
const translateOpen = ref(false)
const serverOpen = ref(false)
const sessionOpen = ref(false)
const agentOpen = ref(false)
const agentId = ref('')
const iosOpen = ref(false)
const tipsOpen = ref(false)
const searchOpen = ref(false)
const searchFile = {
  name: 'main.ts',
  path: 'web/src/main.ts',
  content: 'import { createApp } from "vue"\nconst app = createApp(App)\napp.mount("#app")\n',
}
const quoteVisible = ref(false)
const completion = ref(false)
const completionBtn = ref<HTMLElement | null>(null)
const completionItems: CompletionItem[] = [
  { key: 'src/main.ts', label: 'main.ts', description: 'src/main.ts', source: 'recent-open' },
  { key: 'src/App.vue', label: 'App.vue', description: 'src/App.vue', source: 'current-dir' },
  { key: 'chat.session.rename', label: '/rename', description: '重命名当前会话', source: 'clawbench' },
]
const landscapeWrapper = ref<HTMLElement | null>(null)
const meterStatus: UsageMeterStatus = {
  enabled: true,
  metric: 'cost',
  periodDays: 30,
  quota: 20,
  cycleStart: '2026-12-01T00:00:00Z',
  cycleEnd: '2026-12-31T00:00:00Z',
  dayInCycle: 27,
  actual: 8.4,
  expected: 7.6,
  remainingDays: 4,
  projectedExhaustDay: 29,
  series: [
    { day: '1', actual: 0.4, expected: 0.28 },
    { day: '10', actual: 3.2, expected: 2.8 },
    { day: '20', actual: 6.1, expected: 5.6 },
    { day: '27', actual: 8.4, expected: 7.6 },
  ],
}

async function askConfirm() {
  const ok = await dialog.confirm('确定删除这个会话吗？', { title: '删除会话', dangerous: true })
  lastDialog.value = `confirm → ${ok}`
}
async function askPrompt() {
  const v = await dialog.prompt('输入新的名称', { placeholder: '名称' })
  lastDialog.value = `prompt → ${v === null ? '取消' : v}`
}
async function askAlert() {
  await dialog.alert('操作已完成')
  lastDialog.value = 'alert → 关闭'
}
async function showConflict() {
  const choice = await askUploadConflict([{ name: 'a.txt', relpath: '', path: 'a.txt' }])
  conflictChoice.value = choice
}
function onCodeSave(value: string) {
  savedCode.value = value
  codeOpen.value = false
}
function pushCompletion() {
  useCompletionPopover().push({
    groupKey: 'demo-' + Date.now(),
    eventLabel: '会话已完成',
    eventTone: 'success',
    title: '演示会话',
    body: '这是一条完成提示卡片，点它会跳到对应会话。',
    kind: 'session',
    kindLabel: '会话',
  })
}
function flashConnectionOverlay() {
  restartingOverlay.value = true
  window.setTimeout(() => { restartingOverlay.value = false }, 2500)
}
function openLandscape() {
  if (landscapeWrapper.value) openBlockLandscape(landscapeWrapper.value)
}
</script>

<style scoped>
.overlays {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.btn-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-5);
}

.modal-body-pad {
  padding: var(--space-6) var(--space-7);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  font-size: var(--font-size-md);
  color: var(--text-secondary);
}

.muted {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.landscape-demo {
  position: relative;
  max-width: calc(360 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.meter-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-6);
  align-items: center;
}

.resources-frame {
  max-width: calc(320 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-5);
}

.blocked-frame {
  position: relative;
  height: calc(220 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
  transform: translateZ(0);
}

.blocked-frame :deep(.single-tab-block) {
  position: absolute;
}
</style>
