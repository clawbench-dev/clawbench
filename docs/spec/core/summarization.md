# 摘要与推荐

聊天阅读摘要（把回复折叠成一段可切换的“摘要视图”）已经移除：界面永远展示完整正文，历史接口也不再剥掉消息内容。仍保留两条独立的管线：

- **TTS 语音摘要**：为朗读做纯文本压缩，缓存在 `tts_summaries` 表。
- **推荐回复**：会话完成后生成下一步建议，走共享的「辅助模型」（`helper_model`）LLM 配置。

两者与已移除的阅读摘要无关，互不影响。

## TTS 摘要流程

```mermaid
flowchart LR
    A[TTS 请求] --> B{有 messageId?}
    B -->|否| C[使用前端传入文本]
    B -->|是| D[加载消息 + ExtractLastAnswer]
    D --> E[提取 AskUserQuestion 块]
    E --> F[合并结论+问题文本]
    C --> G{tts_summaries 缓存?}
    F --> G
    G -->|命中| H[跳过摘要]
    G -->|未命中| I[TTS 摘要管线<br/>PreserveMarkdown=false]
    I --> J[StripMarkdown 清理]
    J --> K[语音合成]
```

## 功能与设计要点

- **TTS 语音摘要**：按需生成语音专用摘要。提取 AI 结论和 AskUserQuestion 内容，合并为可朗读文本，结果缓存到 `tts_summaries` 表。后端可配置：`simple`（提取结论）、`api`（LLM 二次压缩）或 `auto`（按内容杂质比例自动分流）。
- **多 pass 压缩**：摘要结果超过 4KB 时自动触发二次摘要，最多两轮，防止超长中间结果传给 TTS。
- **Block 提取算法**：`ExtractLastAnswerFromBlocks` 跳过中间推理，提取最后一个 tool_use 之后的文本作为结论。若工具调用之后没有文本（AI 说完结论就直接调了终结型工具，如 AskUserQuestion），回退到该工具**之前最后一段非空文本**——不是最长的那个块：中间推理常常比结论长得多，按长度取会把推理当成摘要。完全没有工具调用时取最长文本块。纯空白块一律跳过。
- **Markdown 清理**：`StripMarkdown` 多阶段清理：代码块移除、行内代码按长度保留或删除、粗体/标题/列表/表格/脚注剥离、AskUserQuestion 块转为自然语言朗读格式。
- **热重载**：语音摘要配置（`summarize.tts_backend`）通过 PATCH 端点即时生效，进行中的调用继续使用旧实例。
- **推荐回复**：会话完成后可选生成下一步建议（`chat.recommend_enabled`），由 `RecommendNextStep` 调用 LLM 生成。Payload 分为 stable（项目上下文 + 快捷指令，可缓存）和 rolling（对话 + 结论，每轮变化）两部分，支持 prompt caching。结果通过 `chat_recommendation` WS 事件推送，持久化到 `chat_recommendations` 表。详见 [推荐回复](../features/chat-recommendation.md)。

## 设计要点

- **只保留朗读压缩**：界面展示完整正文，TTS 仍需要短文本，因此压缩只发生在朗读链路上，且结果单独缓存，不影响聊天记录。
- **HelperModelConfig 共享**：语音摘要（`api` 模式）和推荐回复共享 `helper_model` 配置（通用辅助模型）。**每个场景也能在 `helper_model.tasks` 里单独配** —— 单独配了的优先，没配的跟随通用那个。
- **AskUserQuestion 保留**：TTS 清理时专门解析结构化问题块，转为自然语言（“问题：...选项：A, B, C”），确保能朗读问题和选项。
