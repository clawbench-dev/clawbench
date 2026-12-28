# ClawBench Safecode Kit

This is a personal build based on the [ClawBench upstream repository](https://github.com/clawbench-dev/clawbench). It keeps upstream updates while carrying the delegation mode, Kimi Code support, and family-edition deployment changes used by this setup.

## Changes from upstream

- Synced upstream `main`, including the context-compaction state fix. Compaction is no longer rendered as an endless “deep thinking” spinner.
- Added delegation mode. The lead agent can assign work by member role, with independent member sessions, parallel worktrees, cross-project group copy and import, member chat, pause, stop, takeover, approvals, and result delivery.
- Added delegation routes, scheduling, session guards, queue isolation, MCP tools, database migrations, unit tests, and end-to-end tests.
- Restored the native ClawBench visual language for delegation pickers. The implementation reuses the existing panels, tabs, rows, icons, spacing, and interactions.
- Updated Kimi Code 2.x configuration handling to use `KIMI_CODE_HOME` and `.kimi-code`, with per-agent configuration and the user’s login and session state preserved.
- Removed temporary deployment scripts and test logs created during this work while keeping tests used by the feature, CI, and regression checks.

## Kimi Code

This build uses Kimi Code through `kimi acp`. ClawBench has been verified to initialize ACP, create sessions, read modes, thinking levels, model lists, and commands, and receive content streams. Kimi Code 2.11.1 uses `KIMI_CODE_HOME` as its configuration root. In the current HTTPS certificate setup, the Windows user environment must retain `NODE_OPTIONS=--use-system-ca`. With that setting, a real `session/new → session/prompt` delegation probe completed with `end_turn` and streamed text.

## Repositories

- Upstream: [clawbench-dev/clawbench](https://github.com/clawbench-dev/clawbench)
- Personal repository: [fredqin2006-X/clawbench](https://github.com/fredqin2006-X/clawbench)
- Family build target: [fredqin2006-X/clawbench-safecode-kit](https://github.com/fredqin2006-X/clawbench-safecode-kit)

## Development

```powershell
go test ./internal/plugin/delegate
npm run test -- --run web/src/components/delegate
```

The upstream user guide and development documentation remain under `docs/`.
