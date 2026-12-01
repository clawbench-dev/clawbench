#!/usr/bin/env node
import { spawn } from "child_process";
import { resolve, dirname } from "path";
import { fileURLToPath } from "url";
import { createRequire } from "module";
import os from "os";
import { resolvePlatformPackage, resolveBinName, resolveSpawnOptions } from "./platform.js";

const __dirname = dirname(fileURLToPath(import.meta.url));
const require = createRequire(import.meta.url);

const resolved = resolvePlatformPackage(process.platform, process.arch);

if (!resolved) {
  console.error(`clawbench: 不支持的平台 ${process.platform}-${process.arch}`);
  process.exit(1);
}

const { pkg } = resolved;
const binName = resolveBinName(process.platform);

let binPath;
if (process.env.CLAWBENCH_BINARY_PATH) {
  binPath = process.env.CLAWBENCH_BINARY_PATH;
} else {
  try {
    const platformPkgPath = require.resolve(`${pkg}/package.json`);
    const platformDir = dirname(platformPkgPath);
    binPath = resolve(platformDir, "bin", binName);
  } catch {
    console.error(`clawbench: 平台包 "${pkg}" 未安装`);
    console.error(`  请运行: npm install ${pkg}`);
    console.error(`  或设置环境变量: CLAWBENCH_BINARY_PATH=/path/to/clawbench`);
    process.exit(1);
  }
}

// The server sees only node as its parent process. When `clawbench service
// install` runs through this launcher it has to name the real binary in the
// systemd unit (not this shim — the server detects supervision by being the
// unit's MainPID, and a wrapper breaks that), so pass the resolved path down.
// Only when the caller did not set them: an explicit value wins.
const childEnv = { ...process.env };
if (!childEnv.CLAWBENCH_BINARY_PATH) {
  childEnv.CLAWBENCH_BINARY_PATH = binPath;
}
if (!childEnv.CLAWBENCH_PLATFORM_BIN_DIR) {
  childEnv.CLAWBENCH_PLATFORM_BIN_DIR = dirname(binPath);
}

// detached: true (POSIX only — see resolveSpawnOptions) makes the server a
// session leader in its own process group, so a terminal hangup cannot reach
// it. Windows deliberately opts out: there detached means DETACHED_PROCESS,
// which strips the console and silently swallowed all server output. Signals
// are forwarded explicitly below, so Ctrl+C still stops it.
const child = spawn(binPath, process.argv.slice(2), resolveSpawnOptions(childEnv));

// 转发信号到子进程
process.on("SIGINT", () => child.kill("SIGINT"));
process.on("SIGTERM", () => child.kill("SIGTERM"));

child.on("exit", (code, signal) => {
  if (signal) {
    const sigNum = os.constants.signals[signal] ?? 0;
    process.exit(128 + sigNum);
  }
  process.exit(code ?? 1);
});

child.on("error", (err) => {
  console.error(`clawbench: 启动失败: ${err.message}`);
  process.exit(1);
});
