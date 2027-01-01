<template>
  <div class="data">
    <DemoCard
      title="DataTable 数据表"
      file="web/src/components/common/DataTable.vue"
      desc="表格的唯一实现：表头栏（简单表 / 数据表切换、换行、复制、横屏查看）、排序、筛选、分页、合计行。样式规则集中在 web/css/table.css。"
      code="<DataTable :headers=&quot;['名称', '大小', '修改时间']&quot; :rows=&quot;rows&quot; :page-size=&quot;5&quot; />
<DataTable :headers=&quot;headers&quot; :rows=&quot;rows&quot; initial-mode=&quot;data&quot; />"
    >
      <DataTable :headers="headers" :rows="rows" :page-size="5" />
      <div class="muted">数据表模式（带工具栏与筛选行）：</div>
      <DataTable :headers="headers" :rows="rows" initial-mode="data" :page-size="5" />
    </DemoCard>

    <DemoCard
      title="ShareAddressList 分享地址列表"
      file="web/src/components/common/ShareAddressList.vue"
      desc="一个主地址 + 可展开的全部可达地址（服务端枚举网卡），带复制按钮。"
      code="<ShareAddressList :links=&quot;links&quot; leading-icon copy-label=&quot;复制&quot; />"
    >
      <ShareAddressList :links="links" leading-icon copy-label="复制" />
    </DemoCard>

    <DemoCard
      title="ShortcutTipTicker 快捷键提示轮播"
      file="web/src/components/common/ShortcutTipTicker.vue"
      desc="顶栏中间那条循环滚动的快捷键提示，文案来自 config/shortcutTips.ts 与 i18n。"
      code="<ShortcutTipTicker context=&quot;chat&quot; />"
    >
      <div class="ticker-frame">
        <ShortcutTipTicker context="chat" />
      </div>
    </DemoCard>

    <DemoCard
      title="SplitDivider 分隔条"
      file="web/src/components/common/SplitDivider.vue"
      desc="可拖拽的分隔条，SplitView 内部使用；也可以单独放在两个自定义面板之间。collapseLeft / collapseRight 显示折叠把手。"
      code="<SplitDivider orientation=&quot;horizontal&quot; title=&quot;拖动调整宽度&quot; collapse-left collapse-right />"
    >
      <div class="divider-frame">
        <div class="divider-pane">左侧</div>
        <SplitDivider orientation="horizontal" title="拖动调整宽度" collapse-left collapse-right />
        <div class="divider-pane">右侧</div>
      </div>
    </DemoCard>

    <DemoCard
      title="AppHeader 顶栏"
      file="web/src/components/common/AppHeader.vue"
      desc="应用顶栏：Logo、项目 / 分支 / 当前文件徽标、快捷键提示、主题选择、资源按钮与用量胶囊。它 teleport 到 body 并固定在最顶部——和主应用里一样，显示后会盖住本页页头，所以默认不挂载。"
      code="<AppHeader :project-root=&quot;projectRoot&quot; :home-dir=&quot;homeDir&quot; :current-file-name=&quot;fileName&quot; :recent-files-available=&quot;3&quot; />"
    >
      <div class="btn-row">
        <button class="fbtn" @click="headerOpen = !headerOpen">{{ headerOpen ? '隐藏顶栏' : '显示顶栏' }}</button>
      </div>
      <AppHeader
        v-if="headerOpen"
        project-root="/home/loadmin/clawbench"
        home-dir="/home/loadmin"
        current-file-name="main.ts"
        current-file-path="/home/loadmin/clawbench/web/src/main.ts"
        :recent-files-available="3"
      />
    </DemoCard>

    <DemoCard
      title="AppMenuPanel 顶栏下拉面板"
      file="web/src/components/common/AppMenuPanel.vue"
      desc="顶栏下拉（项目切换 / 最近文件 / 分支）共用的 teleport 面板外壳，内容由宿主通过插槽提供。"
      code="<AppMenuPanel :open=&quot;open&quot; :panel-style=&quot;panelStyle&quot; :register-panel=&quot;setPanelRef&quot;>
  <div class=&quot;app-menu-title&quot;>最近文件</div>
  <div class=&quot;app-menu-scroll&quot;>…</div>
</AppMenuPanel>"
    >
      <div class="btn-row">
        <button ref="panelBtn" class="fbtn" @click="togglePanel">打开顶栏下拉</button>
      </div>
      <AppMenuPanel :open="panelOpen" :panel-style="panelStyle" :register-panel="setPanelRef">
        <div class="app-menu-title">最近文件</div>
        <div class="app-menu-scroll">
          <div class="app-menu-item">main.ts</div>
          <div class="app-menu-item">App.vue</div>
        </div>
      </AppMenuPanel>
    </DemoCard>

    <DemoCard
      title="PanelWindowControls 面板窗口控制"
      file="web/src/components/common/PanelWindowControls.vue"
      desc="宽屏左栏标题栏右端的两个按钮：最小化面板、最大化 / 还原。只在宽屏显示。"
      code="<PanelTitleBar title=&quot;统计&quot; :icon=&quot;BarChart3&quot; />  <!-- 内部已包含 PanelWindowControls -->"
    >
      <div class="controls-frame">
        <PanelWindowControls />
      </div>
      <div class="muted">当前窗口是宽屏时才会显示；窄屏下这两个按钮不渲染。</div>
    </DemoCard>

    <DemoCard
      title="OverlayScopeProvider 弹层作用域"
      file="web/src/components/common/OverlayScopeProvider.vue"
      desc="不产生额外 DOM：把子树里的弹层（ModalDialog / BottomSheet）限制在某个元素内，遮罩只覆盖这一块而不是整页。"
      code="<div ref=&quot;paneEl&quot; class=&quot;pane&quot;>
  <OverlayScopeProvider :target=&quot;paneEl&quot;>
    <ModalDialog :open=&quot;open&quot; title=&quot;局部弹窗&quot;&gt;…</ModalDialog>
  </OverlayScopeProvider>
</div>"
    >
      <div ref="scopePane" class="scope-pane">
        <div class="scope-pane__text">这个区域是一个 overlay scope：里面的弹窗只盖住这一块。</div>
        <button class="fbtn" @click="scopeModal = true">打开局部弹窗</button>
        <OverlayScopeProvider :target="scopePane">
          <ModalDialog :open="scopeModal" title="局部弹窗" size="narrow" @close="scopeModal = false">
            <div class="modal-body-pad">
              <p>遮罩只覆盖这个框，而不是整页。</p>
            </div>
            <template #footer>
              <button class="fbtn fbtn--lg fbtn-primary" @click="scopeModal = false">知道了</button>
            </template>
          </ModalDialog>
        </OverlayScopeProvider>
      </div>
    </DemoCard>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import DemoCard from '../DemoCard.vue'
import DataTable from '@/components/common/DataTable.vue'
import ShareAddressList from '@/components/common/ShareAddressList.vue'
import ShortcutTipTicker from '@/components/common/ShortcutTipTicker.vue'
import SplitDivider from '@/components/common/SplitDivider.vue'
import AppHeader from '@/components/common/AppHeader.vue'
import AppMenuPanel from '@/components/common/AppMenuPanel.vue'
import PanelWindowControls from '@/components/common/PanelWindowControls.vue'
import OverlayScopeProvider from '@/components/common/OverlayScopeProvider.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'

const headers = ['名称', '大小', '修改时间', '类型']
const rows = [
  ['main.go', '12.4 KB', '2026-12-27 09:10', 'Go'],
  ['App.vue', '8.1 KB', '2026-12-26 18:22', 'Vue'],
  ['README.md', '2.3 KB', '2026-12-20 11:05', 'Markdown'],
  ['go.mod', '1.2 KB', '2026-12-18 08:40', 'Go'],
  ['package.json', '3.4 KB', '2026-12-27 09:02', 'JSON'],
  ['index.html', '6.0 KB', '2026-12-15 14:31', 'HTML'],
  ['vite.config.ts', '9.8 KB', '2026-12-24 10:12', 'TS'],
]

const links = [
  { url: 'http://192.168.1.10:20000/share/abc123', address: { ip: '192.168.1.10', interface: 'wlp1s0', kind: 'lan' } },
  { url: 'http://127.0.0.1:20000/share/abc123', address: { ip: '127.0.0.1', interface: 'lo', kind: 'virtual' } },
  { url: 'http://10.0.0.5:20000/share/abc123', address: { ip: '10.0.0.5', interface: 'docker0', kind: 'virtual' } },
]

const headerOpen = ref(false)
const panelOpen = ref(false)
const panelBtn = ref<HTMLElement | null>(null)
const panelStyle = ref<Record<string, string>>({})
let panelEl: HTMLElement | null = null

function setPanelRef(el: HTMLElement | null) {
  panelEl = el
}

function togglePanel() {
  panelOpen.value = !panelOpen.value
  if (panelOpen.value && panelBtn.value) {
    const rect = panelBtn.value.getBoundingClientRect()
    panelStyle.value = { left: `${rect.left}px`, top: `${rect.bottom + 6}px` }
  }
  void panelEl
}

const scopePane = ref<HTMLElement | null>(null)
const scopeModal = ref(false)
</script>

<style scoped>
.data {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.btn-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-5);
}

.muted {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.ticker-frame {
  width: calc(360 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-5);
}

.divider-frame {
  display: flex;
  align-items: stretch;
  height: calc(80 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.divider-pane {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.header-frame {
  position: relative;
  height: calc(44 * var(--dp));
  transform: translateZ(0);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.controls-frame {
  height: calc(32 * var(--dp));
  display: flex;
  align-items: center;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: 0 var(--space-4);
}

.scope-pane {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-5);
  padding: var(--space-7);
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
}

.scope-pane__text {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.modal-body-pad {
  padding: var(--space-6) var(--space-7);
  font-size: var(--font-size-md);
  color: var(--text-secondary);
}
</style>
