# 设置页下钻详情统一改抽屉 Implementation Plan

> **For agentic workers:** Execute task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把设置页里“列表点一条进整页详情”的下钻内容统一改成抽屉：语音引擎、项目详情、应用详情、智能体详情、智能体会话列表、邮件账号新增/编辑；其余分类页和页内小表单保持整页/内联。

**Architecture:** 保留现有导航栈与深链接 ID（`agents:<id>`、`agentSessions:<id>`、`project:<id>`、`appcenter:<id>`）作为“对应列表页 + 打开详情抽屉”的路径；`SettingsCategory` 在详情路由上同时渲染背后的列表组件和一个 `BottomSheet`，抽屉关闭时向 `SettingsPage` 发 `dismiss` 事件弹栈。语音引擎在 `tts` 分类页内用本地状态开 `BottomSheet`；邮件账号在 `MailSetting` 内用 `BottomSheet` 包住现有表单。

**Tech Stack:** Vue 3 `<script setup lang="ts">`、Vitest + @vue/test-utils、现有 `BottomSheet` 组件。

**Spec:** 本轮对话中用户确认的方案。

## Global Constraints

- 不提交、不推送，除非用户明确要求。
- 保留工作区里其他人的未提交改动（`docs/user-guide/settings.md` 的识别增强/声纹识别/修改密码弹窗段落，以及 `docs/user-guide/settings-index.md` 的对应链接变化）。
- 所有抽屉自动受 `TabPanel` 页签作用域管理，切走页签自动关闭。
- 功能和 bug 修复必须带单元测试；纯前端改完要构建 `npm run build`。
- 运行测试/构建前检查无并发 `vitest` / `go test` / `npm run build`。

## Review Focus

- 详情路由对应的抽屉关闭后应回到原来列表，且不影响列表滚动位置。
- 深链接 ID（`agents:<id>` 等）仍应能打开对应列表并显示详情抽屉。
- 切页签时抽屉被作用域自动关闭，不应留下悬空路由或重复弹出。
- 邮件表单在抽屉内保存/取消后应正确关闭并刷新列表。
- TTS 引擎抽屉内保存/重启提示事件仍应转发到设置页。

---
