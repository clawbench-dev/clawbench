# 安卓浏览器页：顶部页签条 + 工具条按参考图重排（地址栏内嵌收藏星标）

日期：2026-12-19
状态：已实现
关联：`docs/spec/features/client-browser.md`、`docs/plans/2026-12-18-android-browser-page-design.md`（安卓浏览器页的独立页面设计）、`.clawbench/generated/browser-top-tabs-demo.html`（**界面以它为准**）、`android/app/src/main/java/com/clawbench/app/BrowserActivity.java`、`android/app/src/main/res/layout/activity_browser.xml`

## 一句话

安卓浏览器页原来照 Chrome 移动版：**顶部只有一行工具条**，标签住在「标签数」打开的卡片切换器里。
现在照用户给的参考图（和 `browser-top-tabs-demo.html`）：**顶部两行**——第一行是可以横向滚的 **Tab 页签条**（末尾钉「+」），第二行是**工具条**（加了后退 / 前进 / 刷新，地址栏里嵌一颗**收藏星标**）。**不做宽窄屏分叉**：不管屏幕多宽都长这样。底部的「返回主应用」Footer 和标签切换器（带缩略图 + 搜索）都保留，切换器的入口在「标签数」和「更多」菜单里。

## 界面结构（自上而下）

```
┌─────────────────────────────────────────────┐
│ 页签条（面板色底，38dp）                      │
│  [图标 标题        ][图标 标题 ×][图标 标题] + │   ← 横向滚动，「+」钉在右边
├─────────────────────────────────────────────┤
│ 工具条（页面色底，50dp）                      │
│  ⌂  ←  →  ⟳  ( 🔍 域名        ★ )  🤖 [6] ⋮ │
├─────────────────────────────────────────────┤
│ 进度线（2dp，加载中才出现）                    │
│ 查找条（按需）                                │
│ 网页区 / 新标签页 / 加载失败页 / 地址栏搜索页    │
├─────────────────────────────────────────────┤
│ 底部 Footer：返回主应用（保留）                │
└─────────────────────────────────────────────┘
```

### 第一行：页签条（新加，参照桌面端的标签条 + 参考图）

- 底色是**面板色**（`bg-secondary`），比页面亮一档，高度 38dp。
- 每个标签：**站点图标（favicon，拿不到画地球）+ 标题（放不下省略）**；加载中在标题后面转一个小圈。
- **选中的那张**：底色换成**页面色**、上圆角（8dp）、文字主色，下沿和工具条连成一片；**只有选中的那张带关闭 ×**，× 的可点范围放大到 22dp（视觉仍是 12dp 的 lucide `x`）。
- 别的标签透明底、文字次色、没有 ×（与参考图一致；要关别的标签先在页签条上切过去，或从切换器里关）。
- 放不下就整条横向滚动（隐藏滚动条）；**「+」钉在滚动区外面**，标签再多也点得到。
- 切换标签、开关标签、标题 / 图标 / 加载状态变化时重画；选中的那张不在可见区时把它滚进来（已在可见区就不动，避免每次刷新都跳）。
- **永远显示**，不按屏宽隐藏——这一版起没有「窄屏回到 Chrome 移动版那套」的分支。

### 第二行：工具条（照参考图重排）

从左到右：

1. **首页**（房子，`ic_browser_home`）
2. **后退**（`ic_browser_back`，没有历史时置灰）
3. **前进**（`ic_browser_forward`，没有前进历史时置灰）
4. **刷新**（`ic_browser_refresh`）
5. **地址栏胶囊**（占满中间）：
   - 左边一颗放大镜图标（`ic_browser_find`，lucide `search`）
   - 中间是网址（只显示域名，`shortHost`，超长省略）——点它还是展开整页搜索页
   - **右边嵌一颗收藏星标**（新加）：**未收藏 = 空心星（次色）；已收藏 = 实心星（强调色）**，点一下只切换收藏，不展开搜索页；提示语 / 无障碍名在「收藏本页」与「取消收藏」之间切换
6. 弹性占位（新标签页上地址栏整条收起时，把右边那几个按钮顶到最右）
7. **AI 状态**（操作时才出现的小机器人，不变）
8. **标签数**（方框数字，点开标签切换器，不变）
9. **更多**（⋮，右上角弹出菜单；加载中换成「停止」，不变）

**「+」从工具条搬到了页签条上**。工具条底色从面板色改成**页面色**（与网页区同色），页签条是面板色——两层底色上下对调，照参考图。

### 其它不变 / 跟着改的

- **底部 Footer「返回主应用」保留**（参考图里没有，但少了它想回主界面只能按返回键一路退历史）。
- **标签切换器保留**（带缩略图的卡片网格 + 搜索标签页）：入口还是「标签数」那个方框数字，另外**「更多」菜单里新加一项「标签页」**（lucide `app-window` 图标），两处都进得去。
- **新标签页上地址栏整条收起**（那一页自己中间有搜索框）——原来「地址栏与 + 一起收起」现在只剩地址栏，「+」在页签条上一直在。
- **菜单里顶部那排圆形快捷按钮**（后退 / 前进 / 星标 / 刷新）保留，其中星标和地址栏里那颗**共用同一份收藏状态**，一起刷新。
- **每页的收藏状态按网址记**（`BrowserBookmarks`），切标签时星标跟着当前标签的网址变。
- 标签上限仍是 8 个；关掉最后一个补一个空白标签；会话恢复、历史、书签、桌面模式、清除数据、日志等都不动。

## 颜色（跟着主题走）

`applyThemeColors()` 里：

- 页签条 `topTabStrip` 划到**面板底**（`bg-secondary`）；工具条 `browserToolbar` 划到**页面底**（`bg-primary`）。
- 标签自身的底 / 文字 / 图标 / 关闭叉 / 加载圈在 `renderTopTabs()` 里按当前调色板现画（选中的底 = `bg-primary`，文字 = `text-primary`；没选中的文字 = `text-secondary`）。
- 地址栏胶囊的底刷在外框 `urlBarBox` 上（和四个输入框一样：底在外框、文字在框里），星标的 tint 由 `updateStarIcon()` 按「已收藏 / 未收藏」刷（`accent` / `textSecondary`）。
- 图标按钮统一 tint：`btnStripNewTab`、`btnBack`、`btnForward`、`btnReload`、`btnUrlStar`、`addrSearchIcon` 都进 `iconBtns` 列表。

## 改了哪些文件

| 文件 | 改动 |
|---|---|
| `android/app/src/main/res/layout/activity_browser.xml` | 新增页签条 `topTabStrip`（`topTabScroll` + `topTabRow` + `btnStripNewTab`）；工具条换成 首页/后退/前进/刷新/地址栏胶囊（`urlBarBox`：放大镜 + `urlBar` + `btnUrlStar`）/占位/AI/标签数/更多；删掉工具条上的 `btnNewTab`；菜单新增 `miSwitcher` |
| `android/app/src/main/java/com/clawbench/app/BrowserActivity.java` | 新增 `renderTopTabs()` / `tabStripBackground()`；`setupTopBar` 绑新按钮；`applyStateToChrome` 改为隐藏 `urlBarBox`、更新后退/前进可用态、重画页签条；`updateStarIcon` 同时刷两颗星；`onReceivedIcon` 重画页签条；`setupOverlays` 绑菜单「标签页」；`applyThemeColors` 调底色归属与 tint 清单 |
| `android/app/src/main/res/drawable/ic_browser_tabs.xml` | 新图标（lucide `app-window`），菜单里「标签页」那一项用 |
| `android/app/src/test/java/com/clawbench/app/BrowserActivityChromeMobileTest.java` | 反过来改旧的「工具条没有后退/前进/刷新」守卫；新增页签条、星标、菜单入口、地址栏收起的守卫 |
| `docs/spec/features/client-browser.md` | 安卓端布局描述改成两行 + 星标，删掉「工具条没有后退前进刷新」那段 |

## 守卫测试（`BrowserActivityChromeMobileTest`）

- 工具条**有**后退 / 前进 / 刷新，且都绑了点击（`canGoBack` / `canGoForward` / `reload`）；旧的「没有这三颗」守卫反过来。
- 页签条 `topTabStrip` 在工具条上面、永远不 `gone`；有 `topTabRow` 与 `btnStripNewTab`；`renderTopTabs()` 存在；选中的标签才加关闭叉；页签条底色是 `bg-secondary`、工具条是 `bg-primary`。
- 地址栏胶囊里 `urlBar` 后面是 `btnUrlStar`；`updateStarIcon` 同时管 `btnQuickStar` 与 `btnUrlStar`，按收藏状态换 `ic_browser_star_filled` / `ic_browser_star`。
- 地址栏收起改在 `urlBarBox` 上（`blank ? View.GONE : View.VISIBLE`）。
- 菜单里有 `miSwitcher` 且绑到 `showTabSwitcher()`。
- 图标仍全部来自 lucide（`ic_browser_tabs` 进那张清单）。

## 验证

- `cd android && ./gradlew :app:testDebugUnitTest --tests com.clawbench.app.BrowserActivityChromeMobileTest` 通过（全量安卓单测见交付说明）。
- 没有跑 APK 安装验证（界面改动，靠源码守卫 + 用户自测）。
