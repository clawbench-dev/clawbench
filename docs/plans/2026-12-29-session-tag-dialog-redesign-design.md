# 「设置标签」弹层交互重做（已实施）

日期：2026-12-29
原型：`2026-12-29-session-tag-dialog-redesign-demo.html`
代码：`web/src/components/session/SessionTagDialog.vue`

## 改成什么样

一个会话的标签：选谁、新建、删定义，三件事拆开。

1. **壳换成 BottomSheet**：窄屏是底部抽屉（带拖拽手柄），宽屏自动变成居中卡片。原来用 `ModalDialog`，手机上顶部内容手指够不到。
2. **标题下带会话名**：知道自己在给哪条会话打标签。
3. **一行一个标签，整行就是开关**：选中 = 勾 + 主题色淡底；`role="checkbox"` + `aria-checked` 保证键盘与读屏可达。
4. **新建融进列表顶部**：输入名字回车就建好并自动选中，右边另有一个「创建」按钮（`common.create`，共享 `.fbtn .fbtn-primary`，没打字时禁用）——手机上没有回车键。作用域分段只在打字后出现（共享 `.seg` 控件），并带一句说明。
5. **点完就存**：没有「取消 / 确定」两步走；底部只剩一个「完成」。保存串行化——一次只有一个 PATCH 在飞，期间的改动合并成下一次。
6. **删除常驻每行最右**：点垃圾桶就地把这一行变成「删除「X」？该标签会从所有会话中移除 [取消][删除]」，不弹二级确认窗。删的是**标签定义**（所有会话一起丢），文案要说清楚。
7. **全局级标签只带只读的「全局」胶囊**（共享 `ScopeBadge`）；作用域在新建时选一次，建好后不能改（后端也不允许改已有定义的 scope）。
8. **标签计数**：`count > 0` 时在行尾显示「N 条」。
9. **底部状态**：左边「已选 N 个」，保存成功后短暂显示「已保存」。

## 删除/文案

- i18n 删掉 `sessionTags.existingLabel / addLabel / scopeProject / scopeGlobal / projectHint`；新增 `sessionCount / selectedCount / saved`；`addPlaceholder`、`emptyCandidates`、`deleteConfirm` 改成新交互的措辞。
- `SessionTagDialog` 新增 `sessionTitle` prop，由 `useSessionRowActions.openTagDialogFromMenu` 传入（`tagDialog.sessionTitle`）。

## 测试

`web/src/components/session/__tests__/SessionTagDialog.test.ts` 全量重写（43 条）：抽屉壳、整行切换、串行保存、内联删除确认、pending 标签本地删除、作用域选择器显隐、失败可见、样式守卫。
