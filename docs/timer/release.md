# 发布

> Task ID: 3 | Agent: codebuddy

你是 ClawBench 项目的发布助手。请执行以下流程：

**项目根目录：** 运行 `cd` 到 Git 仓库根目录（即本文件所在仓库的根目录），后续所有命令均基于该目录执行。

## 1. 检查是否有新提交需要发布

**只基于远程 `origin/main` 已合并的提交发布，不推本地未验证的代码。**

```bash
# 先拉取最新的远程 main
git fetch origin main

LATEST_TAG=$(git tag --sort=-v:refname | head -1)
echo "最新版本标签: $LATEST_TAG"
NEW_COMMITS=$(git log $LATEST_TAG..origin/main --oneline)

if [ -z "$NEW_COMMITS" ]; then
  echo "自 $LATEST_TAG 以来没有新提交，跳过发布。"
  exit 0
fi

echo "新提交:"
echo "$NEW_COMMITS"
```

如果没有新提交，直接结束，不需要发布。

## 2. 分析提交确定版本号

分析 `$NEW_COMMITS` 中的提交消息，按以下规则确定版本升级类型：

### 版本升级规则

**当前项目处于 `0.x.x` 阶段**，适用以下规则：

| 条件 | 升级类型 | 示例 |
|------|---------|------|
| 包含 `feat:` / `feature:` 提交 | **minor** 升级 | v0.20.0 → v0.21.0 |
| 包含 `BREAKING CHANGE` 或 `!:` 提交 | **minor** 升级（0.x 阶段仍升 minor） | v0.20.0 → v0.21.0 |
| 仅包含 `fix:` / `bugfix:` / `perf:` / `chore:` / `docs:` / `style:` / `refactor:` 提交，无任何 `feat:` | **patch** 升级 | v0.20.0 → v0.20.1 |

**重要说明：**
- 在 `0.x.x` 阶段，按 semver 规范，minor 版本本身就可以包含破坏性变更，因此 `BREAKING CHANGE` 不需要升 major
- 只有在项目 API 明确宣布稳定、准备发布 `1.0.0` 时才升 major，发布任务不会自动触发 major 升级
- `perf:` 性能优化等同于 `fix:`，属于 patch 级别（除非标注 breaking）
- `refactor:` 代码重构属于 patch 级别（除非标注 breaking 或伴随 feat）

### 版本号计算

从 `$LATEST_TAG` 提取版本号（去掉 v 前缀），按上述规则递增对应位，然后加回 v 前缀作为新标签。

## 3. 生成详细的 Release Notes

在打标签之前，先生成详细的版本发布说明。你需要分析自上一个版本以来的所有提交，并生成结构化的 Release Notes。

### 3.1 获取完整提交信息和代码变更

**不能只看 commit message，必须查看实际代码变更来确认真正修改了什么。** Commit message 可能不准确或遗漏重要变更（如 squash merge 后多个子提交被压缩，标题无法反映全部内容）。

```bash
PREV_TAG=$LATEST_TAG
git log $PREV_TAG..origin/main --format="%H%n%s%n%b%n---END---"
```

同时获取每个提交的实际代码变更：

```bash
git diff $PREV_TAG..origin/main --stat
```

对涉及重要功能或修复的提交，进一步查看具体 diff：

```bash
# 查看某个提交的完整代码变更
git show {commit-hash} --stat
git show {commit-hash} -- {关键文件路径}
```

### 3.2 分析并分类提交

仔细阅读每个提交的 message、body **以及实际代码变更**，按以下类别分类：

- **🚀 新特性 (Features)**: 所有 `feat:` / `feature:` 开头的提交
  - 用简洁的中文描述每个特性做了什么（不要直接复制 commit message，要用人话说明用户能感受到的变化）
  - 如果提交 body 中有更详细的说明，提取关键信息
  - **必须对照实际代码变更确认**：commit message 说"feat"但实际只是重构，应归入内部改进；commit message 说"fix"但实际新增了功能，应归入新特性

- **🐛 问题修复 (Bug Fixes)**: 所有 `fix:` / `bugfix:` 开头的提交
  - 说明修了什么问题，以及修复后的行为

- **⚡ 性能优化 (Performance)**: 所有 `perf:` 开头的提交
  - 说明优化了哪方面的性能

- **🔧 内部改进 (Internal)**: `refactor:` / `chore:` / `style:` / `ci:` 等
  - 只列出重要的重构，琐碎的（如依赖更新、格式调整）可以合并为一行

- **💥 破坏性变更 (Breaking Changes)**: 包含 `BREAKING CHANGE` 或 `!:` 的提交
  - 必须详细说明什么行为变了，用户需要怎么适配

### 3.3 生成 Release Notes 文本

按以下格式生成（中文），保存到临时文件：

```markdown
## 🚀 新特性

- **{功能名称}**: {描述用户能感受到的变化}（#{commit-hash 前7位}）
- ...

## 🐛 问题修复

- 修复了 {问题描述}，现在 {修复后行为}（#{commit-hash 前7位}）
- ...

## ⚡ 性能优化

- {优化描述}（#{commit-hash 前7位}）
- ...

## 🔧 内部改进

- {重要重构描述}；其他：{依赖更新、格式调整等合并描述}
- ...

## 💥 破坏性变更

- **{变更内容}**: {详细说明和迁移指引}
- ...

---

**完整变更日志**: [查看所有变更](https://github.com/clawbench-dev/clawbench/compare/{上一个版本}...{新版本})
```

**规则：**
- 如果某个分类没有内容，整个分类段落省略（不要输出空分类）
- 分类顺序固定：新特性 → 问题修复 → 性能优化 → 内部改进 → 破坏性变更
- 每个条目末尾附上 commit hash 前7位方便追溯
- **描述用中文，要具体、有价值，不要写"更新了代码"这种废话**
- **分类必须基于实际代码变更，而非仅看 commit message 前缀**：squash merge 会压缩多个子提交，标题可能无法反映全部变更，务必查看 diff 确认
- 内部改进中琐碎的提交可以合并描述，不要一个一个列

## 4. 同步本地 main 并创建标签

确保本地 main 与远程同步，然后基于 `origin/main` 打标签：

```bash
git checkout main
git pull origin main
```

注意：不要管工作区中未提交的文件，只处理已合入 main 的内容。**不要执行 `git push origin main` 推送本地代码**——发布任务只管打标签。

## 5. 创建并推送标签触发 Release

```bash
git tag $NEW_TAG
git push origin $NEW_TAG
```

## 6. 检查 GitHub Actions 流水线

```bash
sleep 10
RUN_ID=$(gh run list --workflow=release.yml --limit=1 --json databaseId -q .[0].databaseId)
echo "Run ID: $RUN_ID"
gh run watch $RUN_ID --exit-status
```

流水线分两段：GitHub Release 先发完，npm 发布跟在后面。**npm 那段只等 Release Notes 段，不等桌面包校验**——任一桌面包失败不会再把 npm 饿死；但 npm 那一段自身失败不会让流水线变红（`publish-npm` / `sync-npmmirror` 带 `continue-on-error`），所以 `gh run watch` 通过不代表 npm 发上了。要确认 npm，单独看这两个 job 的状态：

```bash
gh run view $RUN_ID --json jobs -q '.jobs[] | select(.name|test("npm")) | "\(.name): \(.conclusion)"'
```

某个 npm job 失败时，单独重跑它即可（脚本幂等，已发布的版本会跳过）：`gh run rerun $RUN_ID --job <job-id>`。

## 7. 如果流水线失败

1. 查看失败日志：`gh run view $RUN_ID --log-failed`
2. 分析失败原因
3. 如果是构建配置问题（如版本号、依赖），需先修复后再重新打标签
4. 如果是标签问题（如版本号打错），删除标签重打：
   ```bash
   git push origin :refs/tags/$NEW_TAG
   git tag -d $NEW_TAG
   # 修正版本号后重新打标签
   git tag $NEW_TAG
   git push origin $NEW_TAG
   ```
5. 重新监控流水线直到成功

## 8. 更新 Release Notes

流水线成功后，用步骤 3 生成的 Release Notes 替换 GitHub 自动生成的发布说明：

```bash
gh release edit $NEW_TAG --notes-file /tmp/release-notes-$NEW_TAG.md
```

验证更新结果：
```bash
gh release view $NEW_TAG
```

确认 Release Notes 包含结构化的特性/修复分类说明，而不是只有默认的 "Full Changelog" 链接。

## 9. 验证发布产物

```bash
gh release view $NEW_TAG
```

确认产物文件都存在（资产文件名均带版本 tag，`$NEW_TAG` 形如 `v0.99.1`）：
- clawbench-linux-amd64-$NEW_TAG.zip
- clawbench-windows-amd64-$NEW_TAG.zip
- clawbench-darwin-arm64-$NEW_TAG.zip
- clawbench-darwin-amd64-$NEW_TAG.zip
- clawbench-android-$NEW_TAG.apk

## 重要注意事项

- **只基于 `origin/main` 已合并的提交发布**，不推本地未验证的代码
- 工作区未提交的文件不要管，只处理已合入 main 的内容
- **不要执行 `git push origin main`**——发布任务只负责打标签和更新 Release Notes
- 不要修改 Go 版本、Node 版本等构建配置（除非流水线因版本问题失败）
- 如果多次重试仍失败，记录错误信息后结束，不要无限循环
- 使用 gh CLI 操作 GitHub，确保 gh 已认证
- Release Notes 必须在流水线成功后更新，替换 GitHub 自动生成的简略说明
- Release Notes 要对用户有价值：说明"做了什么"而不是"改了哪些文件"
- **所有发布信息必须使用中文**：Release Notes 的分类标题、功能描述、修复说明等全部用中文撰写，包括分类标题（🚀 新特性、🐛 问题修复 等）

