# 专家工作室（纯前端样例）

一个不带后台的应用，演示**一个应用自带多个智能体**：每个专家有自己的提示词、
技能和工具权限，页面上点一下就在聊天里打开它。

| 看什么 | 在哪里 |
|---|---|
| 清单里定义多个专家 | `manifest.json` 的 `agents` 两条：`copywriter`（提示词内联）和 `reviewer`（提示词在 `prompts/reviewer.md`） |
| 每个专家自己的技能 | `skills/expert-voice/`，只有 `copywriter` 在 `agents[].skills` 里点了它 |
| 每个专家自己的工具权限 | `copywriter` 只开 `read`；`reviewer` 三个开关都写了（`exec` 关） |
| 页面渲染专家卡片 | `index.html` 调 `app.self` 拿到 `agents` 摘要，据此画卡片 |
| 点卡片打开聊天 | `clawbench.openChat({ agent, text })`，`text` 只放进输入框、不自动发送 |

`agents` 每个字段的含义（`prompt` / `promptFile` 二选一、`skills`、`mcp`、`tools`、
上限 20 个）见 [`docs/manifest.md`](../docs/manifest.md) 的「应用带的智能体」一节。

## 怎么用

把整个目录放到 `{数据目录}/apps/expert-app/`，刷新应用列表，左栏就会出现「专家工作室」。

```bash
cd hosted-apps-dev
cp -r expert-app ~/.clawbench/apps/
```

装应用时平台会把两个专家写成真智能体（用当前默认 AI 的后端和模型，之后可以在
智能体详情页换）。点卡片会在聊天里打开对应专家的会话。

## 文件

- `manifest.json`：应用名、能力（只有 `app.self`）、两个专家
- `index.html`：页面，拉 `app.self` 画专家卡片
- `prompts/reviewer.md`：审稿专家的提示词（演示 `promptFile`）
- `skills/expert-voice/SKILL.md`：文案专家用的技能
- `avatars/copywriter.svg`、`avatars/reviewer.svg`：专家头像
- `icon.svg`：左栏图标

## 注意

- **没有后端**：只有页面，页面代码就是全部逻辑。
- **`tools` 三个开关只对内置智能体生效**。外部 CLI（CodeBuddy、Claude Code 等）
  的工具是 CLI 自己带的，平台给不了也收不回，这三个开关静默忽略——不提示、不报错。
- 专家是**装应用时**写成的真智能体。之后在智能体详情页改过的设置：`skills` / `mcp`
  两张清单下次应用同步（安装 / 升级 / 列表刷新）按清单覆盖；`tools` 三个开关只在
  用户没改过时才跟随清单。
