# PDF 翻译：整篇译文 + 划选讨论

日期：2026-12-15
状态：**已实现**（文字页部分；图片页的多模态识别留待后续）
前置：`internal/texttrans`（翻译引擎）、`web/src/composables/useQuoteQuestion.ts`（划选菜单）、`docs/plugin-dev/`（功能开关）

## 目标

给 PDF 预览加一个「翻译」功能：**右侧一栏整篇中文译文**，按页排放；在译文里
划选文字，会弹出和聊天/文件预览里同一套的「讨论 / 引用」菜单。

**这是一个有总开关的功能，默认开启。**

不做的事：

- 不改 PDF 版面。公式、图、表格还是 PDF 页面上的矢量内容，原样渲染。
- 不做 OCR。整页是图片的 PDF 用多模态模型认字（见后文「图片页」一节）。

## 功能开关（默认开启）

按 [`docs/plugin-dev/`](../plugin-dev/README.md) 的规矩做成服务端功能插件，
**默认开**——用户不碰开关也能用，关掉才彻底不出现。

### 新增功能插件 `pdftrans`

| 项 | 值 |
|---|---|
| `ID` | `pdftrans` |
| `Section` | `pdftrans` |
| 配置项 | `pdftrans.enabled`（bool） |
| `DefaultOn` | `true` |
| `APIPrefixes` | `/api/fs/pdf-text`（新接口落在它下面就自动被门控） |

**默认开怎么落地**（两道，缺一不可）：

1. `internal/plugin/config/pdftrans.go` 的 `Defaults`：
   ```go
   func defaultPdfTrans(cfg *model.Config, present func(string) bool) {
       if !present("pdftrans.enabled") {
           cfg.PdfTrans.Enabled = true
       }
   }
   ```
   ——用 `present()` 判断「配置里写了没有」，而不是看零值。写了 `false`
   就是用户真想关；没写（老用户升级上来）就当开。
   （和 `mail.enabled`、`kb.enabled` 同一套写法。）
2. `internal/plugin/pdftrans/plugin.go` 里 `DefaultOn: true`
   —— 这是 `/api/features` 回给前端的 `defaultOn`，让界面知道
   「缺键时应该是开的」。

### 开关关掉时

- `APIPrefixes` 自动套上门控：`/api/fs/pdf-text` 返回 409（功能已关闭）。
- 前端 `useFeatureFlags()` 读 `/api/features`，关掉时：
  - 文件头的翻译按钮不显示；
  - 译文栏不出现（已经在开的栏要收起来）；
  - 已翻的译文缓存**不删**——重新开开关就还在。

### 前端在哪读这个开关

```ts
const { pdfTransEnabled } = useFeatureFlags()   // web/src/composables/useFeatureFlags
```

—— 这是前端读 `/api/features` 的统一入口，别的功能都这么用。

## 用户看到的样子

```
┌────────────────────────────┬──────────────────────┐
│                            │  PDF 整篇译文        │
│   PDF 原页（可滚动）        │  ── 第 1 页 ──       │
│                            │  注意力就是你所需要的一切 │
│                            │  在提供适当署名的情况…  │
│   ┌ 第 2 页 ┐               │  主流的序列转导模型…    │
│   │  …      │               │  ── 第 2 页 ──       │
│   └─────────┘               │  循环模型通常沿输入…    │
│                            │  我们提出一种全新…      │
└────────────────────────────┴──────────────────────┘
```

- 点右侧某一段 → 左侧跳到那一页，把对应的原文段落框出来（蓝框 + 一闪）。
- 点左侧某一段 → 右侧滚到对应的译文段。
- **在右侧译文里拖选一段文字 → 弹出「讨论 / 引用」菜单**（就是聊天里那个）。

## 后端

### 翻译本身不新增接口

翻译复用现有能力：

- `POST /api/ai/translate` —— 一段文字 → 一段译文。已有按内容哈希缓存。

要新增的**只有「把 PDF 拆成一页一页的段落」这一件事**（纯读文件），
下面写的就是它。

### 建议：新增 `POST /api/pdf/text`，返回按页的段落

```json
POST /api/fs/pdf-text
{ "path": "papers/attention.pdf" }

200 {
  "pages": [
    { "page": 1, "kind": "text",
      "blocks": [
        { "id": "p1-0", "text": "Attention Is All You Need", "y": 629.9, "y2": 647.2, "x": 211.5, "x2": 399.9 },
        ...
      ] },
    { "page": 12, "kind": "image" }
  ]
}
```

- `y/y2/x/x2` 是 PDF 坐标（点，y 朝上），前端自己换算成像素，用它画高亮框。
- `kind: "image"` 表示这一页抽不出文字 → 前端把整页当一块。

**为什么放后端**：

1. 分段要复用 `internal/kb/extract_pdf.go` 里已经落好的 PDF 解析
   （`github.com/ledongthuc/pdf`，有 panic 兜底、加密检测）。前端再写一遍
   是第二套实现，两边会漂。
2. `internal/archguard` 钉住了依赖方向；`kb` 能被 `handler` 引，不违反分层。
   注意：`kb` 的 `ExtractFile` 目前是「合并成一整页文本」，要新增一个
   **保留坐标**的函数（见下）。
3. 坐标只有解析器有。前端 pdf.js 也给坐标，但**两套坐标要能对齐**——
   与其让前端猜，不如一个地方出。

> 可选：先在前端做，等逻辑稳了再搬到后端。**方案按后端写**，前端那段
> 只做坐标换算和高亮。

### 分段算法

这次 Demo 跑出来的关键结论（照抄就行）：

1. **按基线（y）把文字块聚成行** —— 同一基线容差 2.5pt。
2. **行内按 x 排序**，相邻两块之间好补空格。（`needsSpace`：左边是字母数字
   且右边也是字母数字时才补）
3. **判定正文行**：这一行**有没有一个字高**达到「正文尺寸」。
   正文尺寸 = 这一页上**出现次数最多**的字号（不是最大的，也不是最小的）。
   - 例：正文 10pt，上下标 7pt → 7pt < 10 × 0.82，判为「公式碎片」。
4. **算行距节奏**：所有「正文行与正文行之间」的垂直差，**取出现次数最多的那个**
   （tie 取小的）。Demo 量出来是 10.9pt。
   - ⚠️ **踩过的坑**：一开始取的是「最小值」，结果公式页上下标只有 2.6pt 的间距，
     把阈值拉崩，整页每行都变成一段。改成「取最常出现」后正常。
5. **分段**：行距 > 节奏 × 1.25，或 x 跳变 > 节奏 × 4（换栏），开始新块。
6. **过掉噪声块**：
   - 去掉空白后 < 12 个字符（页码、公式碎片）
   - 纯邮箱、`arXiv:` 开头的编号行
   - 只有 `[∗]` 这类脚注标记
   - 字母少于 4 个

### 图片页

`kind: "image"` 的页**先要原文、再翻译**（这是用户定的）：

1. 把整页渲染成图片 → 交给能看图的模型 → 得到这一页的原文文字。
2. 再把原文交给现有 `/api/ai/translate` 翻成中文。

**图片怎么来的：前端截图，后端认字**（已定）。

服务端没有 pdf.js，渲染页面要另搭一套，所以不这么干。前端本来就用
canvas 画页面，顺手截一张就是了。

```
前端：page.render 到 canvas → canvas.toBlob() → POST 图片
后端：POST /api/fs/pdf-page-text  { page: 12, image: <PNG> }
      → 调多模态模型认字 → 返回 { text: "..." }
前端：把这个 text 当成这一页唯一的 block，走普通翻译
```

- **新接口** `POST /api/fs/pdf-page-text`，收一张图片，返回认出来的文字。
  落在 `/api/fs/pdf-text` 的同一前缀下，一起被功能门控。
- 认出来的文字**当成这一页唯一的 `block`**，和文字页的段落同形——
  后面翻译、显示、点高亮全走同一条路，不需要分叉。
- 需要**配一个能看图的模型**。没配 → 这一页在译文栏里显示
  「这一页是图片，需要配置一个能看图的模型」，不是静默失败。
- 截图尺寸：用当前渲染的 canvas 就够（页面本身的分辨率）。
  别为了认字把页面放大到 4K——一张 A4 页面 2000px 宽已经足够看清单字。
- 认字模型怎么选：优先用「摘要模型」里配的那个；它不能看图时，
  再去模型目录里找本机配置了的能力位（`ModelSupportsVision`）。
  都找不到 → 报「需要一个能看图的模型」。

### 缓存与「原文指纹」

**规则只有一条：译文跟着原文的文字走。**

- 缓存的键就是**这段原文的文字指纹**（`texttrans` 现有的 `contentHash`）。
  原文文字一变，指纹就变，旧缓存自动失效 → 重新翻译。
- 原文没变 → 命中缓存，不重复花钱。

这一点**今天就已经成立**（`text_translations` 表的主键就是内容指纹 + 语言），
PDF 翻译接过来就行，**不需要新增机制**。

明确不做的事：

- **不存文件指纹**（文件内容的哈希 / 修改时间）。要它只有两种用途：
  「文件改了但文字没变」时也重翻（其实译文没错，白花钱），
  或者告诉用户「这个译文是旧版文件翻的」。两种都不需要。
- 改排版、换字体、重排段落但文字一样 → 仍复用旧译文。**这是对的**：
  译文本来就没错。

所以落地时只有两个注意点：

1. PDF 的段落是**每次重新解析**出来的（`pdf-text` 缓存按 mtime 失效，
   见下）。解析出来的段落文字如果和上次一样，指纹一样 → 缓存命中；
   不一样 → 自然重翻。**不需要比对文件版本**。
2. 用户手动点「重新翻译」（`refresh=true`）时跳过缓存，这条已有。

### 其他缓存

- 分段结果缓存：`pdf-text` 的结果按「文件路径 + mtime」缓在内存里，
  文件没变就不重复解析。**这只影响要不要重新解析 PDF，不影响译文**。

## 前端

### 1. 入口

`FileHeader.vue` 的翻译按钮目前对 PDF 是关的（`canTranslate` 要求有
`file.content`）。打开条件加一条：`isPdf && 只读预览`。

### 2. 译文栏

- 新组件 `MediaTranslationPanel.vue`（放 `web/src/components/media/`），
  只做一件事：把 `blocks[]` 渲染成一列可划选的文字。
- 布局：桌面右侧 420px 的侧栏，窄屏改为底部抽屉。
- **懒翻**：`IntersectionObserver`，滚到哪一块翻哪一块。
  - 一打开就翻 225 段 = 225 次模型调用，既慢又费钱。
  - 翻过的进 `zhCache`，来回滚不重复要。
  - **不做「翻全部」按钮**（已定）：一直滚到底就自然全翻完了。
- 顶部给一句状态（「已翻 12 / 225 段」），因为它是一段一段出来的。

### 3. 划选 + 讨论菜单（这次新增的核心）

**好消息：这套机制已经现成，几乎不用改。**

`useQuoteQuestion.ts` 的 `quotableContainer()` 是个白名单：

```ts
closestElement(sel.anchorNode, '.raw-content-pre, .markdown-body,
  .office-preview-body, .chat-message .msg-content-wrapper,
  .git-diff-scroll, .transcript, .live-chat,
  .mail-reader__body-region, [data-quotable]:not([data-quotable="false"])')
```

`[data-quotable]` 就是「这块内容可以划」的开关。所以译文栏只要：

```html
<div class="pdf-translation-panel" data-quotable :data-file-path="file.path">
  <div v-for="block in blocks" class="pdf-translation-block">{{ block.zh }}</div>
</div>
```

即可 —— 划选会走 `evaluateSelection` → `deriveQuoteData` → 弹出
`QuoteQuestionBar`，和聊天里完全一样。**不需要新写任何菜单逻辑。**

还要做两件小事：

1. **`getFileInfo()` 认识这个容器**。`quoteQuestionUtils.ts` 里
   `getFileInfo` 现在认得 `.raw-content-pre` / `.markdown-body` /
   `.office-preview-body` / `.pdf-text-layer`，**要加一条** `.pdf-translation-panel`
   → 加 `data-file-path` 就够（引用卡片上的文件名由此而来）。
2. **行号 = 0**。译文不是源码，没有行号；`getLineInfo` 对没有
   `.code-line[data-line]` 的选区返回 `{0, 0}`，天然正确。

> ⚠️ 注意 `quotableContainer` 的白名单里 `.pdf-text-layer` **不在**——
> PDF 的文字层是靠 `data-quotable` 属性进的（`PdfPreview.vue:21`）。
> 译文栏走同一条路，保持一致。

### 4. 点译文 → 高亮原文

- 每个 `.pdf-translation-block` 带 `data-block-id="p2-3"`。
- 点它 → 查 `blocks` 里的坐标 → 换算成页面上的像素 → 在 `.page-wrap`
  里画一个绝对定位的框（复用 `PdfPreview.vue` 现有的高亮样式思路），
  并 `scrollIntoView`。
- 反向同理：点 PDF 上的可点热区 → 右侧对应译文段选中 + 滚过去。

### 5. 与现有「文本层划选」的关系

PDF 现在有 `data-quotable` 的文字层（`PdfPreview.vue:21`），**要继续保留**：
它是 PDF 自身文字的选区，坐标精确。译文栏是**另一块**可划选区域，两者
互不干扰 —— `closestElement` 只会命中选区实际所在的那个容器。

## 落点（文件清单）

| 文件 | 改什么 |
|---|---|
| `internal/kb/pdf_blocks.go`（新） | 保留坐标的 PDF 解析：按行聚块、分段、判噪声 |
| `internal/kb/pdf_blocks_test.go`（新） | 5 条算法不变量：行距取众数、正文尺寸取众数、噪声过滤… |
| `internal/handler/pdftext.go`（新） | `POST /api/fs/pdf-text` |
| `internal/handler/pdftranslate.go`（新） | `POST /api/fs/pdf-page-text`（收图片，调多模态模型认字） |
| `internal/handler/pdftext_test.go`（新） | 路由、鉴权、错误码 |
| `internal/api/openapi.yaml` | 新接口定义（字段从 handler 抄） |
| `internal/plugin/pdftrans/plugin.go`（新） | 功能声明：`ID/Section/Enabled/DefaultOn: true`/`APIPrefixes` |
| `internal/plugin/config/pdftrans.go`（新） | `Defaults`：缺键当开（`present()` 判存在性） |
| `internal/plugin/all/all.go` | 加一行 `pdftrans.Register()` |
| `internal/model/config.go` | 新增 `PdfTransConfig{ Enabled bool }` 配置段 |
| `web/src/components/media/MediaTranslationPanel.vue`（新） | 译文栏 + 划选 + 懒翻 |
| `web/src/components/media/PdfPreview.vue` | 译文栏挂载、块坐标高亮、点块联动 |
| `web/src/components/file/FileHeader.vue` | `canTranslate` 放开 PDF（并认开关） |
| `web/src/composables/useFeatureFlags.ts` | 补 `pdfTransEnabled` |
| `web/src/utils/quoteQuestionUtils.ts` | `getFileInfo` 多认一个容器 |
| `web/src/__tests__/…`（新） | 译文栏划选会走 `quotableContainer` 的测试 |
| `internal/plugin/config/defaults_test.go` | 缺键当开的测试（别把默认开弄丢） |

## 测试

- **Go**：`pdf_blocks_test.go` 用构造好的 PDF（或直接喂坐标数组）验证
  分段。**要写成能拿真论文跑一遍的** —— 这次 demo 证明「拿假的坐标
  数组测」测不出「公式碎片把阈值拉崩」这种坑。
- **Go**：开关的默认值——**配置里没写 `pdftrans.enabled` 时必须是开着的**
  （老用户升级上来不能功能消失）；写了 `false` 才是关。
- **Go**：关闭时 `/api/fs/pdf-text` 必须被门控挡住（409），不是 404。
- **前端**：译文栏带上 `data-quotable` 后，在栏里造选区，
  `useQuoteQuestion` 的 `quotableContainer` 必须返回它，
  `deriveQuoteData` 必须带出 `filePath`。
- **前端**：开关关掉时翻译按钮不显示、译文栏不出现。
- **E2E**：打开一个 PDF → 切翻译 → 在译文栏划选 → 菜单出现 → 点「讨论」。
  （`e2e/specs/`，只跑这一条，不跑全量。）

## 已知取舍

1. **段落是自动切的，会切歪**。双栏论文左右两栏可能被并成一段；跨页段被切开；
   标题、作者、脚注各自成一段。**切歪不影响内容齐全**，只是那一段的中文
   对应的英文范围有点错位。用户能点回去看原文，算兜住了。
2. **公式碎片会掺进正文段**。不识别公式，那一块里带的行内符号会一起送去翻。
   一般模型会原样保留（demo 验证过：`h [t]`、`d [k]`、`softmax` 都原样），
   偶尔会翻歪。**这是「不动公式」换来的代价。**
3. **作者/机构行照翻**（已定）。`University of Toronto` → `多伦多大学`，
   中英混排看着有点乱，但不额外加判断——一致处理，模型本来就会把人名原样保留。
4. **懒翻的代价**：滚得快时会看到「翻译中…」。好处是打开就能读。
5. **图片页要额外的模型**。没配就明说，不假装能用。
6. **默认开着**：不碰开关就能用。关掉是彻底不出现（按钮、译文栏、接口都关）。

## 已定的事

| 问题 | 决定 |
|---|---|
| 图片页多模态怎么做 | **前端把页面截图发给后端**，后端调多模态模型 |
| 作者/机构行要不要跳过 | **照翻**，不加判断 |
| 什么时候翻 | **滚到哪翻到哪**，不做「翻全部」按钮 |
| 原文指纹 | **只靠文字指纹**，不存文件指纹 |
