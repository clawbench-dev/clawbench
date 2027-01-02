# 出厂自带技能（shipped skills）

这个目录里的内容会随 ClawBench 二进制一起发布，启动时解到
`{数据目录}/shipped-skills/`（目录名固定、不带版本号；版本写在目录里的
`.version` 文件），在「设置 → 技能」里以「出厂自带」列出。

## 这里有什么

- `README.md`：本说明（会被一起解出来，但不是一个技能）。
- `clawbench-user-guide/`：**生成物，不入库**（见 `.gitignore`）。它由
  `internal/cmd/genshippedskills` 在编译前从 `docs/user-guide/` 生成，
  `build.sh` 与 `.github/workflows/release.yml` 的每个 Go 编译点都会跑一次。
- `workflow-authoring/`：仓库里直接维护的工作流编写技能。
- `hosted-app-authoring/`：仓库里直接维护的托管应用开发技能（清单、能力、页面 SDK、
  后端约定、卡片、常见坑；细读的源文档在 `hosted-apps-dev/`）。
- `usage-monitor-authoring/`：用量监控接数据技能（自定义命令输出 JSON 契约、配置与调试、
  新增内置提供商的改法与常见坑）。

用户手册的**唯一标准是 `docs/user-guide/`**（官网 `web/docs/build.mjs` 也用它
生成在线手册）。仓库里不放第二份手册副本，只在编译时把它变成出厂技能。

## 加一个出厂技能

1. 在这个目录下建一个技能目录，例如 `shipped/quick-start/`；
2. 放一个 `SKILL.md`（YAML frontmatter 里写 `name` 和 `description`，与其他技能一样）；
3. 重新编译 —— 下次启动就会出现在设置页和每个专家的技能清单里。

生成物（`clawbench-user-guide/`）不用手动建，也别提交。

## 规则

- 只读：自我提升只能改托管技能（全局 `{数据目录}/self-improve/skills/global/`、项目级 `<项目>/.clawbench/skills/`），碰不到这里。
- 默认勾上（属「ClawBench 自带」），用户可以在某个专家的技能清单里取消。
- 同名时**用户自己的技能赢**（出厂技能在去重优先级里排最后）。
