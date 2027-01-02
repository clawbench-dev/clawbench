# 企业配置中心与启动自动配置同步 · 第二轮独立审查计划

日期：2026-12-29
需求基线：
- `docs/plans/2026-12-29-enterprise-config-center-design.md`
- `docs/plans/2026-12-29-enterprise-config-center-dev-plan.md`
- `docs/plans/2026-12-29-enterprise-config-center-e2e.md`

## 审查范围

### ClawBench
- 仓库：`/home/loadmin/clawbench`
- 工作树：`.worktrees/config-center`（分支 `feat/enterprise-config-center`）
- 基线：`bec0d0ef8` → `23e281c2d`
- 提交：
  - `a55fbbda8` feat(config): pull enterprise config at startup and sync manually
  - `981fe75fe` fix(config): apply enterprise auth on sync and reset user overrides on switch
  - `01f5de918` fix(config-center): harden sync, startup pull and validation
  - `23e281c2d` fix(web): polish config center settings panel
- 规模：27 个文件，+2834/-3

### clawbench-fleet
- 仓库：`/home/loadmin/clawbench-fleet`
- 工作树：`.worktrees/config-center`（分支 `feat/enterprise-config-center`）
- 基线：`71ffe6119` → `1efedca`
- 提交：
  - `a83a2b6` feat(fleet): enterprise config center with publish, pull and user config
  - `de45f92` fix(fleet): fix config center page routing and unit rewrite context
  - `5e6c504` fix(config-center): validate nested config, harden lock and migration
  - `1efedca` fix(fleet-web): fix config center editor state and remove legacy config page
- 规模：32 个文件，+2524/-207

## 审查分组

| 组 | 范围 | 重点 |
|---|---|---|
| R1 | ClawBench 后端 | 启动拉取/手动同步/合并覆盖/本机字段保护/企业登录校验/用户级配置/文件锁/配置文档与守卫 |
| R2 | 机队后端 | 配置中心数据与版本/发布回滚/用户配置/校验/迁移/节点启动参数注入/锁与权限/公开与管理接口 |
| R3 | 两端前端 | ClawBench 设置面板与安全页、机队配置中心页面与设置分组/脏状态/交互/构建与测试 |
| R4 | 跨端契约与需求符合性 | 对照设计文档 3.1-7 节和 e2e 用例，核对覆盖规则、角色分离、旧功能迁移、市场注入、OIDC 参数下发、用户配置边界、安全约束 |

## 执行约定

- 子智能体只读审查，不修改主工作区文件；需要探针时在临时 worktree 或临时文件里验证并删除。
- 只跑相关包/单文件测试，不跑全量、不跑 npm build、不做远端写操作。
- 报告固定结构：范围 / 概述（白话）/ 严重 / 中等 / 轻微（每条 `文件:行号` + 理由与后果）/ 已核对确认没问题 / 实际跑过的测试（命令 → 结果）/ 未验证。
- 汇总 findings 文档并二次确认后再修复、按主题提交，不 push。
