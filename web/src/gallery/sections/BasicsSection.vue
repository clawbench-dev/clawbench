<template>
  <div class="basics">
    <DemoCard
      title="按钮 .fbtn"
      file="web/src/assets/modal-footer-btn.css"
      desc="圆角矩形按钮，两档：小档 .fbtn（24dp，设置行 / 列表行 / 卡片里跟别的控件并排）与大档 .fbtn--lg（28dp，弹窗与抽屉页脚、页面底部动作栏、空状态主按钮）。变体：.fbtn-primary 主操作、.fbtn-danger 危险、.fbtn-warn、.fbtn-success。纯图标按钮用 .icon-btn（见下一段）。"
      code="<button class=&quot;fbtn&quot;>取消</button>
<button class=&quot;fbtn fbtn-primary&quot;>确认</button>
<button class=&quot;fbtn fbtn-danger&quot;>删除</button>
<button class=&quot;fbtn fbtn--lg&quot;>取消（大档）</button>
<button class=&quot;fbtn fbtn--lg fbtn-primary&quot;>确认（大档）</button>"
    >
      <!-- 小档与大档分两行展示：同一个容器里不混用两档。 -->
      <div class="fbtn-row">
        <button class="fbtn">次要</button>
        <button class="fbtn fbtn-primary">主操作</button>
        <button class="fbtn fbtn-danger">危险</button>
        <button class="fbtn fbtn-warn">警告</button>
        <button class="fbtn fbtn-success">成功</button>
        <button class="fbtn" disabled>禁用</button>
      </div>
      <div class="fbtn-row">
        <button class="fbtn fbtn--lg">大档普通</button>
        <button class="fbtn fbtn--lg fbtn-primary">大档主操作</button>
        <button class="fbtn fbtn--lg fbtn-danger">大档危险</button>
        <button class="fbtn fbtn--lg" disabled>大档禁用</button>
      </div>
    </DemoCard>

    <DemoCard
      title="行内图标按钮 / 分段控件"
      file="web/css/components.css"
      desc="图标按钮只有两档：行内动作用 .icon-btn（24dp 见方），不在 ActionBar 里的独立按钮（页头、工具条、卡片底行）加 .icon-btn--lg（28dp）。悬停才出底，破坏性加 .icon-btn--danger。二选一 / 三选一用 .seg + .seg-btn，需要平分宽度加 .seg--fill。"
      code="<button class=&quot;icon-btn&quot; title=&quot;编辑&quot;><Pencil :size=&quot;14&quot; /></button>
<button class=&quot;icon-btn icon-btn--danger&quot; title=&quot;删除&quot;><Trash2 :size=&quot;14&quot; /></button>
<button class=&quot;icon-btn icon-btn--lg&quot; title=&quot;返回&quot;><ArrowLeft :size=&quot;14&quot; /></button>
<div class=&quot;seg&quot;>
  <button class=&quot;seg-btn active&quot;>全部</button>
  <button class=&quot;seg-btn&quot;>仅运行</button>
</div>"
    >
      <div class="fbtn-row">
        <button class="icon-btn" title="编辑"><Pencil :size="14" /></button>
        <button class="icon-btn" title="复制"><Copy :size="14" /></button>
        <button class="icon-btn icon-btn--danger" title="删除"><Trash2 :size="14" /></button>
        <button class="icon-btn" disabled title="禁用"><Pencil :size="14" /></button>
      </div>
      <div class="fbtn-row">
        <button class="icon-btn icon-btn--lg" title="返回（28dp 独立按钮）"><ArrowLeft :size="14" /></button>
        <button class="icon-btn icon-btn--lg icon-btn--danger" title="删除（28dp）"><Trash2 :size="14" /></button>
        <div class="seg" role="group" aria-label="分段控件示例">
          <button class="seg-btn" :class="{ active: seg === 'all' }" @click="seg = 'all'">全部</button>
          <button class="seg-btn" :class="{ active: seg === 'running' }" @click="seg = 'running'">仅运行</button>
          <button class="seg-btn" :class="{ active: seg === 'done' }" @click="seg = 'done'">已完成</button>
        </div>
      </div>
    </DemoCard>

    <DemoCard
      title="纯文字动作 .text-btn / .link-btn"
      file="web/css/components.css"
      desc="没有边框和底色的文字按钮，两种：.text-btn 是一行状态条里的词级动作（26dp 高、主题色字），--secondary 是灰字款；.link-btn 是设置行 / 列表行里的内联动作（下划线文字 + 可选图标）。药丸会喊的地方用它。"
      code="<button class=&quot;text-btn&quot;>重新识别</button>
<button class=&quot;text-btn text-btn--secondary&quot;>加载外部会话</button>
<button class=&quot;link-btn link-btn--primary&quot;>+ 添加</button>"
    >
      <div class="fbtn-row">
        <button class="text-btn">重新识别</button>
        <button class="text-btn" disabled>禁用</button>
        <button class="text-btn text-btn--secondary">加载外部会话</button>
        <button class="link-btn">移除</button>
        <button class="link-btn link-btn--primary">+ 添加</button>
      </div>
    </DemoCard>

    <DemoCard
      title="ActionBar 图标工具条"
      file="web/src/components/common/ActionBar.vue"
      desc="一排图标按钮的唯一实现：放不下就折叠进「更多」菜单（mode=menu）或横向滚动（mode=scroll）。每个按钮必须有 title；文字控件不要塞进条里，放在条外面。"
      code="<ActionBar class=&quot;demo-bar&quot; mode=&quot;menu&quot; :always-more=&quot;true&quot;>
  <button title=&quot;刷新&quot;><RefreshCw :size=&quot;16&quot; /></button>
  <button title=&quot;复制&quot;><Copy :size=&quot;16&quot; /></button>
</ActionBar>"
    >
      <div class="bar-frame">
        <ActionBar class="demo-bar" mode="menu" :always-more="true">
          <button title="刷新"><RefreshCw :size="16" /></button>
          <button title="复制"><Copy :size="16" /></button>
          <button title="下载"><Download :size="16" /></button>
          <button title="删除" class="is-danger"><Trash2 :size="16" /></button>
        </ActionBar>
      </div>
      <div class="bar-frame bar-frame--narrow">
        <ActionBar class="demo-bar" mode="scroll">
          <button title="刷新"><RefreshCw :size="16" /></button>
          <button title="复制"><Copy :size="16" /></button>
          <button title="下载"><Download :size="16" /></button>
          <button title="设置"><Settings :size="16" /></button>
          <button title="删除" class="is-danger"><Trash2 :size="16" /></button>
        </ActionBar>
      </div>
    </DemoCard>

    <DemoCard
      title="SegmentedTabs 分段页签"
      file="web/src/components/common/SegmentedTabs.vue"
      desc="页头里两段式视图切换（不是设置页那种 .seg 分段控件，也不是 PanelTabBar）。"
      code="<SegmentedTabs v-model=&quot;view&quot; :options=&quot;[
  { value: 'simple', label: '简单表' },
  { value: 'data', label: '数据表' },
]&quot; />"
    >
      <div class="inline-demo">
        <SegmentedTabs v-model="view" :options="viewOptions" />
      </div>
      <div class="muted">当前值：{{ view }}</div>
    </DemoCard>

    <DemoCard
      title="ModeSwitch 两档开关"
      file="web/src/components/common/ModeSwitch.vue"
      desc="左标签 / 方轨 / 右标签，点整块切换。语义是「开 / 关」，视图切换用 SegmentedTabs。"
      code="<ModeSwitch v-model=&quot;on&quot; left-label=&quot;简单表&quot; right-label=&quot;数据表&quot; />"
    >
      <div class="inline-demo">
        <ModeSwitch v-model="on" left-label="简单表" right-label="数据表" aria-label="简单表与数据表切换" />
      </div>
      <div class="muted">当前值：{{ on ? '右' : '左' }}</div>
    </DemoCard>

    <DemoCard
      title="ScopeBadge 作用域胶囊"
      file="web/src/components/common/ScopeBadge.vue"
      desc="全站「项目级 / 全局级」的唯一展示与切换形状。传 interactive 变成可点切换按钮。"
      code="<ScopeBadge scope=&quot;project&quot; />
<ScopeBadge scope=&quot;global&quot; interactive @click=&quot;toggle&quot; />"
    >
      <div class="fbtn-row">
        <ScopeBadge scope="project" />
        <ScopeBadge scope="global" />
        <ScopeBadge :scope="scope" interactive @click="scope = scope === 'project' ? 'global' : 'project'" />
      </div>
    </DemoCard>

    <DemoCard
      title="SearchInput 搜索输入框"
      file="web/src/components/common/SearchInput.vue"
      desc="带放大镜与清除按钮的胶囊输入框。"
      code="<SearchInput v-model=&quot;q&quot; placeholder=&quot;搜索会话…&quot; />"
    >
      <SearchInput v-model="q" placeholder="搜索会话…" />
    </DemoCard>

    <DemoCard
      title="SearchBar 查找替换条"
      file="web/src/components/common/SearchBar.vue"
      desc="代码 / 预览里的查找替换条，带区分大小写、全词、正则三个开关。labels 由宿主传本地化文案。"
      code="<SearchBar open :model-value=&quot;q&quot; :can-nav=&quot;true&quot; :show-replace=&quot;true&quot; :labels=&quot;searchLabels&quot; />"
    >
      <SearchBar
        open
        :model-value="q"
        :can-nav="true"
        :show-replace="true"
        :labels="searchLabels"
        @input="q = $event"
      />
    </DemoCard>

    <DemoCard
      title="MenuSelect 下拉选择"
      file="web/src/components/common/MenuSelect.vue"
      desc="非原生 select：触发器 + PopupMenu 浮层，支持多选、搜索、分组。block 用于表单字段，不传则按内容宽度。"
      code="<MenuSelect v-model=&quot;single&quot; :options=&quot;options&quot; block />
<MenuSelect v-model=&quot;multi&quot; :options=&quot;options&quot; multiple searchable />"
    >
      <div class="fbtn-row">
        <MenuSelect v-model="single" :options="options" block />
        <MenuSelect v-model="multi" :options="options" multiple searchable />
        <MenuSelect v-model="single" :options="options" disabled />
      </div>
    </DemoCard>

    <DemoCard
      title="FilterSelect 筛选下拉"
      file="web/src/components/common/FilterSelect.vue"
      desc="MenuSelect 的胶囊外观版，用于筛选条。caption 是值前面的说明文字，allLabel 是「不过滤」的文案。"
      code="<FilterSelect v-model=&quot;filter&quot; :options=&quot;options&quot; caption=&quot;状态&quot; all-label=&quot;全部状态&quot; />"
    >
      <div class="fbtn-row">
        <FilterSelect v-model="filter" :options="options" caption="状态" all-label="全部状态" />
        <FilterSelect v-model="filterMulti" :options="options" caption="类型" all-label="全部" multiple />
      </div>
    </DemoCard>

    <DemoCard
      title="DateTimeField / CalendarGrid / TimeDrums"
      file="web/src/components/common/DateTimeField.vue"
      desc="日期、时间、日期时间选择器（弹层里是 CalendarGrid 和 TimeDrums）。"
      code="<DateTimeField v-model=&quot;date&quot; type=&quot;date&quot; label=&quot;日期&quot; />
<DateTimeField v-model=&quot;time&quot; type=&quot;time&quot; label=&quot;时间&quot; />"
    >
      <div class="fbtn-row">
        <DateTimeField v-model="date" type="date" label="日期" />
        <DateTimeField v-model="time" type="time" label="时间" />
        <DateTimeField v-model="datetime" type="datetime-local" label="日期时间" />
      </div>
      <div class="picker-frame">
        <CalendarGrid v-model="day" />
      </div>
      <div class="picker-frame picker-frame--narrow">
        <TimeDrums v-model="drum" />
      </div>
    </DemoCard>

    <DemoCard
      title="CopyButton 复制按钮"
      file="web/src/components/common/CopyButton.vue"
      desc="全站唯一的复制按钮：反馈是对勾图标替换，不是文字、不弹 toast。传 text 自己复制，传 copied 由宿主控制状态。"
      code="<CopyButton :text=&quot;'hello'&quot; />
<CopyButton :text=&quot;'hello'&quot; label=&quot;复制链接&quot; />"
    >
      <div class="fbtn-row">
        <CopyButton text="hello world" />
        <CopyButton text="hello world" label="复制链接" />
        <CopyButton text="hello world" :copied="true" />
      </div>
    </DemoCard>

    <DemoCard
      title="RefreshButton 刷新按钮"
      file="web/src/components/common/RefreshButton.vue"
      desc="统一刷新 / 重扫按钮，loading 时旋转并禁用，完成后对勾反馈。"
      code="<RefreshButton :loading=&quot;busy&quot; title=&quot;刷新&quot; @click=&quot;busy = true&quot; />"
    >
      <div class="fbtn-row">
        <RefreshButton :loading="false" title="刷新" />
        <RefreshButton :loading="true" title="刷新中" />
        <RefreshButton icon="RotateCw" title="重扫" />
        <RefreshButton :disabled="true" title="禁用" />
      </div>
    </DemoCard>

    <DemoCard
      title="LoadingIndicator / PanelSkeleton / BusyBar"
      file="web/src/components/common/LoadingIndicator.vue"
      desc="加载环三档尺寸；面板首次加载用 PanelSkeleton 占位（list / grid / text）；不确定时长的操作在面板顶边用 BusyBar。"
      code="<LoadingIndicator size=&quot;md&quot; label=&quot;加载中…&quot; />
<PanelSkeleton variant=&quot;list&quot; :rows=&quot;4&quot; />
<BusyBar :visible=&quot;true&quot; label=&quot;同步中&quot; />"
    >
      <div class="fbtn-row">
        <LoadingIndicator size="sm" inline label="小" />
        <LoadingIndicator size="md" inline label="中" />
        <LoadingIndicator size="lg" inline label="大" />
      </div>
      <div class="skeleton-frame">
        <PanelSkeleton variant="list" :rows="4" label="列表加载占位" />
        <PanelSkeleton variant="grid" :rows="4" label="网格加载占位" />
        <PanelSkeleton variant="text" :rows="3" label="正文加载占位" />
      </div>
      <div class="busy-frame">
        <BusyBar :visible="true" label="示例进度" />
      </div>
    </DemoCard>

    <DemoCard
      title="EmptyState / WarningBanner / AsyncComponentLoader / AsyncComponentError"
      file="web/src/components/common/EmptyState.vue"
      desc="空状态只有一种形状（EmptyState），「出了什么事」也只有一种形状（WarningBanner，橙色，不是红色）。"
      code="<EmptyState :icon=&quot;Inbox&quot; title=&quot;还没有会话&quot; desc=&quot;点右上角新建一个&quot; />
<WarningBanner title=&quot;启动失败&quot; text=&quot;端口 8080 被占用&quot; />"
    >
      <div class="state-frame">
        <EmptyState :icon="Inbox" title="还没有会话" desc="点右上角新建一个" :fill="false" />
      </div>
      <WarningBanner title="启动失败" text="端口 8080 已被占用，换个端口再试" />
      <div class="state-frame state-frame--small">
        <AsyncComponentLoader label="正在加载面板…" minimal />
      </div>
      <AsyncComponentError label="面板加载失败" />
    </DemoCard>

    <DemoCard
      title="DropOverlay 拖放提示"
      file="web/src/components/common/DropOverlay.vue"
      desc="拖拽文件到区域上时的全幅提示，宿主需要 position: relative。"
      code="<div style=&quot;position: relative&quot;>
  <DropOverlay :visible=&quot;dragging&quot; label=&quot;松开上传&quot; />
</div>"
    >
      <div class="drop-frame">
        <DropOverlay :visible="true" label="松开上传" />
      </div>
    </DemoCard>

    <DemoCard
      title="TransferProgressBar / UploadProgressBar / DownloadProgressBar"
      file="web/src/components/common/TransferProgressBar.vue"
      desc="上传与下载共用同一条进度条（TransferProgressBar），Upload/Download 是薄适配。floating 时固定在顶部且可拖动。"
      code="<TransferProgressBar :visible=&quot;true&quot; label=&quot;a.zip&quot; value=&quot;45%&quot; :percent=&quot;45&quot; cancel-title=&quot;取消&quot; />
<UploadProgressBar :visible=&quot;true&quot; :progress=&quot;45&quot; :done=&quot;2&quot; :total=&quot;5&quot; :speed=&quot;1048576&quot; />"
    >
      <div class="progress-frame">
        <TransferProgressBar :visible="true" label="report.zip" value="45%" :percent="45" cancel-title="取消" />
        <TransferProgressBar :visible="true" label="archive.tar.gz" value="2.1 MB" :percent="0" indeterminate cancel-title="取消" />
        <UploadProgressBar :visible="true" :progress="60" :done="3" :total="5" :speed="1048576" />
        <DownloadProgressBar :visible="true" file-name="manual.pdf" :received="734003" :total="2097152" :speed="524288" :floating="false" />
      </div>
    </DemoCard>

    <DemoCard
      title="HeaderMarquee / RollingText"
      file="web/src/components/common/HeaderMarquee.vue"
      desc="HeaderMarquee：放不下时可横向拖动查看的标题；RollingText：值变化时像翻牌一样滚动切换。"
      code="<HeaderMarquee text=&quot;很长的文件路径…&quot;>{{ longPath }}</HeaderMarquee>
<RollingText :text=&quot;currentTask&quot; />"
    >
      <div class="marquee-frame">
        <HeaderMarquee :text="longPath">{{ longPath }}</HeaderMarquee>
      </div>
      <div class="rolling-frame">
        <RollingText :text="rolling" />
      </div>
      <div class="fbtn-row">
        <button class="fbtn" @click="rolling = rolling === '正在写入文件 a.ts' ? '正在运行测试' : '正在写入文件 a.ts'">切换文字</button>
      </div>
    </DemoCard>

    <DemoCard
      title="RealAgentNameTag / GroupModeHint"
      file="web/src/components/common/RealAgentNameTag.vue"
      desc="RealAgentNameTag：成员显示名与底层真实专家不同时露出真名；GroupModeHint：群聊模式说明胶囊（可悬停看说明）。"
      code="<RealAgentNameTag agent-name=&quot;Claude Code&quot; display-name=&quot;Claude 1&quot; />
<GroupModeHint mode=&quot;host&quot; />"
    >
      <div class="fbtn-row">
        <RealAgentNameTag agent-name="Claude Code" display-name="Claude 1" />
        <RealAgentNameTag agent-name="Codex" display-name="Codex" />
        <GroupModeHint mode="host" />
        <GroupModeHint mode="free" />
      </div>
    </DemoCard>

    <DemoCard
      title="SpeakerAvatar / AgentIcon / ProviderIcon / AvatarStack"
      file="web/src/components/common/AgentIcon.vue"
      desc="会议发言人头像按名字生成；AgentIcon 按后端取品牌图标；ProviderIcon 按模型名识别厂商；AvatarStack 是群聊成员堆叠。"
      code="<SpeakerAvatar name=&quot;张三&quot; />
<AgentIcon backend=&quot;claude&quot; size=&quot;md&quot; />
<ProviderIcon provider-id=&quot;openai&quot; :size=&quot;16&quot; tile />
<AvatarStack :members=&quot;members&quot; :max=&quot;3&quot; />"
    >
      <div class="fbtn-row">
        <SpeakerAvatar name="张三" />
        <SpeakerAvatar name="Alice" />
        <SpeakerAvatar name="王小明" />
      </div>
      <div class="icon-row">
        <AgentIcon v-for="b in backends" :key="b" :backend="b" :name="b" size="md" />
      </div>
      <div class="icon-row">
        <ProviderIcon v-for="p in providers" :key="p" :provider-id="p" :size="16" tile />
        <ProviderIcon provider-id="claude" :size="18" />
        <ProviderIcon provider-id="unknown-x" :size="16" />
      </div>
      <AvatarStack :members="members" :max="3" />
    </DemoCard>

    <DemoCard
      title="UsageProviderIcon"
      file="web/src/components/common/UsageProviderIcon.vue"
      desc="用量监控来源的图标：内置提供商按用量侧 id 映射到 AgentIcon 的品牌图标；command 来源画终端图标。"
      code="<UsageProviderIcon provider=&quot;claude&quot; :size=&quot;20&quot; />
<UsageProviderIcon provider=&quot;opencode-go&quot; :size=&quot;20&quot; />
<UsageProviderIcon provider=&quot;command&quot; :size=&quot;20&quot; />"
    >
      <div class="icon-row">
        <UsageProviderIcon v-for="p in usageProviders" :key="p" :provider="p" :size="20" />
      </div>
    </DemoCard>

    <DemoCard
      title="FileIcon / FileTreeDirRow / ModelRow / TerminalPreviewCard"
      file="web/src/components/common/FileIcon.vue"
      desc="FileIcon 按扩展名取文件图标（目录用 isDir）；FileTreeDirRow 是文件树目录行；ModelRow 是模型选择行的两行布局；TerminalPreviewCard 是终端主题预览。"
      code="<FileIcon path=&quot;src/main.go&quot; :size=&quot;16&quot; />
<FileIcon path=&quot;src&quot; is-dir :is-dir-open=&quot;true&quot; :size=&quot;16&quot; />
<FileTreeDirRow :node=&quot;node&quot; :depth=&quot;0&quot; @toggle=&quot;toggle&quot; />
<ModelRow name=&quot;Claude Sonnet&quot; model-id=&quot;claude-sonnet-4&quot; :price=&quot;{ input: 3, output: 15 }&quot; />"
    >
      <div class="icon-row">
        <FileIcon v-for="f in files" :key="f" :path="f" :size="18" />
        <FileIcon path="src" is-dir :is-dir-open="true" :size="18" />
      </div>
      <div class="tree-frame">
        <FileTreeDirRow :node="dirNode" :depth="0" :expanded="expanded" :icon-size="14" @toggle="expanded = !expanded" />
        <FileTreeDirRow :node="dirNode2" :depth="1" :expanded="false" :icon-size="14" />
      </div>
      <div class="model-frame">
        <ModelRow name="Claude Sonnet" model-id="claude-sonnet-4" :price="{ input: 3, output: 15 }" />
        <ModelRow name="GPT-4o" model-id="gpt-4o" active :price="{ input: 2.5, output: 10 }" />
        <ModelRow name="DeepSeek Chat" model-id="deepseek-chat" credits="x0.06 credits" />
      </div>
      <div class="term-row">
        <TerminalPreviewCard :theme="terminalTheme" />
        <TerminalPreviewCard auto />
      </div>
    </DemoCard>

    <DemoCard
      title="PanelTabBar / PanelTitleBar / PanelWindowControls"
      file="web/src/components/common/PanelTabBar.vue"
      desc="左栏面板的子页签条只有 PanelTabBar 一个实现；宽屏下页签栏用 PanelTitleBar（含两个窗口控制）。PanelWindowControls 仅在宽屏显示。"
      code="<PanelTabBar :model-value=&quot;tab&quot; :tabs=&quot;tabs&quot; @select=&quot;tab = $event&quot;>
  <template #icon><BarChart3 :size=&quot;16&quot; /></template>
  <template #actions><RefreshButton :title=&quot;'刷新'&quot; /></template>
</PanelTabBar>"
    >
      <div class="tabbar-frame">
        <PanelTabBar :model-value="tab" :tabs="tabs" @select="tab = $event">
          <template #icon><BarChart3 :size="16" /></template>
          <template #actions><RefreshButton :loading="false" title="刷新" /></template>
        </PanelTabBar>
      </div>
      <div class="tabbar-frame tabbar-frame--titlebar">
        <PanelTitleBar title="统计" :icon="BarChart3" />
      </div>
      <div class="muted">当前子页签：{{ tab }}</div>
    </DemoCard>

    <DemoCard
      title="SplitView / SplitDivider"
      file="web/src/components/common/SplitView.vue"
      desc="左右（或上下）可拖拽分栏，SplitDivider 是中间那条分隔条（带拖拽与折叠把手）。窄屏通常 enabled=false 退化成单栏。"
      code="<SplitView enabled :ratio=&quot;0.5&quot; collapse-left collapse-right>
  <template #left>左栏</template>
  <template #right>右栏</template>
</SplitView>"
    >
      <div class="split-frame">
        <SplitView :enabled="true" :ratio="splitRatio" @update:ratio="splitRatio = $event">
          <template #left>
            <div class="pane">左栏</div>
          </template>
          <template #right>
            <div class="pane">右栏</div>
          </template>
        </SplitView>
      </div>
    </DemoCard>

    <DemoCard
      title="TabPanel / ItemListShell / OverlayScopeProvider"
      file="web/src/components/common/TabPanel.vue"
      desc="TabPanel 是左栏页签的容器（v-show 保活、提供弹层作用域）；ItemListShell 是带拖拽手柄的可排序列表；OverlayScopeProvider 把弹层限制在某个元素内。"
      code="<TabPanel tab-id=&quot;demo&quot; :active-tab=&quot;'demo'&quot; title=&quot;示例页签&quot;>
  内容
</TabPanel>"
    >
      <div class="tabpanel-frame">
        <TabPanel tab-id="demo" active-tab="demo" title="示例页签">
          <div class="pane">TabPanel 内容区</div>
        </TabPanel>
      </div>
      <div class="shell-frame">
        <ItemListShell :items="items" @update:items="items = $event as ItemWithId[]">
          <div v-for="item in items" :key="item.id" class="shell-row">
            <span class="drag-handle">≡</span>
            <span>{{ item.label }}</span>
          </div>
        </ItemListShell>
      </div>
    </DemoCard>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import {
  Pencil, Copy, Trash2, RefreshCw, Download, Settings, Inbox, BarChart3, ArrowLeft,
} from 'lucide-vue-next'
import DemoCard from '../DemoCard.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import SegmentedTabs from '@/components/common/SegmentedTabs.vue'
import ModeSwitch from '@/components/common/ModeSwitch.vue'
import ScopeBadge from '@/components/common/ScopeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import SearchBar from '@/components/common/SearchBar.vue'
import MenuSelect from '@/components/common/MenuSelect.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import DateTimeField from '@/components/common/DateTimeField.vue'
import CalendarGrid from '@/components/common/CalendarGrid.vue'
import TimeDrums from '@/components/common/TimeDrums.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import BusyBar from '@/components/common/BusyBar.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import WarningBanner from '@/components/common/WarningBanner.vue'
import AsyncComponentLoader from '@/components/common/AsyncComponentLoader.vue'
import AsyncComponentError from '@/components/common/AsyncComponentError.vue'
import DropOverlay from '@/components/common/DropOverlay.vue'
import TransferProgressBar from '@/components/common/TransferProgressBar.vue'
import UploadProgressBar from '@/components/common/UploadProgressBar.vue'
import DownloadProgressBar from '@/components/common/DownloadProgressBar.vue'
import HeaderMarquee from '@/components/common/HeaderMarquee.vue'
import RollingText from '@/components/common/RollingText.vue'
import RealAgentNameTag from '@/components/common/RealAgentNameTag.vue'
import GroupModeHint from '@/components/common/GroupModeHint.vue'
import SpeakerAvatar from '@/components/common/SpeakerAvatar.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import ProviderIcon from '@/components/common/ProviderIcon.vue'
import AvatarStack from '@/components/common/AvatarStack.vue'
import UsageProviderIcon from '@/components/common/UsageProviderIcon.vue'
import FileIcon from '@/components/common/FileIcon.vue'
import FileTreeDirRow from '@/components/common/FileTreeDirRow.vue'
import ModelRow from '@/components/common/ModelRow.vue'
import TerminalPreviewCard from '@/components/common/TerminalPreviewCard.vue'
import PanelTabBar from '@/components/common/PanelTabBar.vue'
import PanelTitleBar from '@/components/common/PanelTitleBar.vue'
import SplitView from '@/components/common/SplitView.vue'
import TabPanel from '@/components/common/TabPanel.vue'
import ItemListShell from '@/components/common/ItemListShell.vue'
import { darkTheme } from '@/utils/terminalThemes'

interface ItemWithId { id: number; label: string }

const seg = ref('all')
const view = ref('simple')
const viewOptions = [
  { value: 'simple', label: '简单表' },
  { value: 'data', label: '数据表' },
]
const on = ref(false)
const scope = ref<'project' | 'global'>('project')
const q = ref('')
const searchLabels = {
  find: '查找',
  replace: '替换',
  previous: '上一个',
  next: '下一个',
  matchCase: '区分大小写',
  regexp: '正则',
  byWord: '全词匹配',
  replaceAction: '替换',
  replaceAll: '全部替换',
  close: '关闭',
}
const options = [
  { value: 'a', label: '选项 A' },
  { value: 'b', label: '选项 B' },
  { value: 'c', label: '选项 C' },
  { value: 'd', label: '选项 D' },
]
const single = ref<string | number | (string | number)[]>('a')
const multi = ref<string | number | (string | number)[]>(['a', 'b'])
const filter = ref<string | number | (string | number)[]>('')
const filterMulti = ref<string | number | (string | number)[]>([])
const date = ref('2026-12-27')
const time = ref('09:30')
const datetime = ref('2026-12-27T09:30')
const day = ref('2026-12-27')
const drum = ref('09:30')
const longPath = ref('/home/loadmin/clawbench/web/src/components/common/ActionBar.vue')
const rolling = ref('正在写入文件 a.ts')
const expanded = ref(true)
const dirNode = { path: 'src', name: 'src', isDir: true, count: 42 }
const dirNode2 = { path: 'src/components', name: 'components', isDir: true, count: 18 }
const files = ['main.go', 'app.vue', 'index.ts', 'styles.css', 'README.md', 'data.json', 'logo.png']
const backends = ['claude', 'codebuddy', 'codex', 'opencode', 'qwen', 'kimi', 'cursor', 'builtin']

const usageProviders = ['claude', 'codex', 'codebuddy', 'opencode-go', 'kimi', 'glm', 'minimax', 'command']
const providers = ['openai', 'anthropic', 'google', 'deepseek', 'qwen', 'claude']
const members = [
  { id: '1', agentId: 'a1', name: 'Claude', backend: 'claude', isHost: true },
  { id: '2', agentId: 'a2', name: 'Codex', backend: 'codex' },
  { id: '3', agentId: 'a3', name: 'Kimi', backend: 'kimi' },
  { id: '4', agentId: 'a4', name: 'Qwen', backend: 'qwen' },
  { id: '5', agentId: 'a5', name: 'OpenCode', backend: 'opencode' },
]
const terminalTheme = darkTheme
const tab = ref('usage')
const tabs = [
  { key: 'usage', label: '用量', icon: BarChart3, count: 3 },
  { key: 'cloc', label: '代码行数' },
  { key: 'git', label: 'Git' },
]
const splitRatio = ref(0.5)
const items = ref<ItemWithId[]>([
  { id: 1, label: '快捷发送 1' },
  { id: 2, label: '快捷发送 2' },
  { id: 3, label: '快捷发送 3' },
])
</script>

<style scoped>
.basics {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.inline-demo {
  align-self: flex-start;
}

.fbtn-row,
.icon-row {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-5);
  align-items: center;
}

.muted {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.bar-frame {
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-4);
  display: flex;
}

.bar-frame--narrow {
  max-width: calc(180 * var(--dp));
}

.demo-bar {
  flex: 1;
  min-width: 0;
}

.picker-frame {
  max-width: calc(320 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-5);
}

.picker-frame--narrow {
  max-width: calc(220 * var(--dp));
}

.skeleton-frame {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(calc(200 * var(--dp)), 1fr));
  gap: var(--space-6);
}

.skeleton-frame > * {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-5);
  min-height: calc(140 * var(--dp));
}

.busy-frame {
  position: relative;
  height: calc(24 * var(--dp));
  background: var(--bg-tertiary);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.state-frame {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-7);
}

.state-frame--small {
  padding: var(--space-4);
}

.drop-frame {
  position: relative;
  height: calc(96 * var(--dp));
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.progress-frame {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.marquee-frame {
  width: calc(220 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-4);
}

.rolling-frame {
  width: calc(220 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-4);
  position: relative;
  height: calc(28 * var(--dp));
}

.tree-frame {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-4);
}

.model-frame {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-4);
}

.term-row {
  display: flex;
  gap: var(--space-6);
  flex-wrap: wrap;
}

.tabbar-frame {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.tabbar-frame--titlebar {
  height: calc(40 * var(--dp));
  display: flex;
  flex-direction: column;
}

.split-frame {
  height: calc(140 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.pane {
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}

.tabpanel-frame {
  position: relative;
  height: calc(120 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.shell-frame {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  max-width: calc(300 * var(--dp));
  height: calc(140 * var(--dp));
  overflow: auto;
}

.shell-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  font-size: var(--font-size-md);
}

.drag-handle {
  cursor: grab;
  color: var(--text-muted);
}
</style>
