import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'
import { resolve } from 'path'
import { realpathSync } from 'fs'

// In git worktrees, web/node_modules may be a symlink into the primary
// checkout's node_modules. Vite's fs.allow by default denies serving files
// whose realpath lies outside the project root, which breaks imports such as
// @lobehub/icons-static-svg SVG assets. Resolve the symlink's real target and
// add it to the allowlist so tests run identically in worktrees.
const webNodeModules = resolve(__dirname, 'web/node_modules')
let webNodeModulesReal: string | null = null
try {
  webNodeModulesReal = realpathSync(webNodeModules)
} catch {
  // web/node_modules missing or not a symlink — nothing extra to allow
}

// A git worktree created with `git worktree add` often has NO node_modules of
// its own: the checkout's root node_modules is a symlink into the primary
// checkout, and web/node_modules does not exist at all. Every package then
// resolves through that symlink, so the realpath lies outside `__dirname` and
// Vite denies it (e.g. @lobehub/icons-static-svg SVG assets). Allow the root
// node_modules realpath too — a no-op in the primary checkout, where it is
// already `__dirname/node_modules`.
const rootNodeModules = resolve(__dirname, 'node_modules')
let rootNodeModulesReal: string | null = null
try {
  rootNodeModulesReal = realpathSync(rootNodeModules)
} catch {
  // no node_modules installed — nothing extra to allow
}

// Vite plugin: resolve static asset references (e.g., /logo.png) to the
// actual file in the assets directory so they can be found during tests.
// In production Vite serves these from publicDir, but during unit tests
// the module resolver needs an explicit alias.
function staticAssetResolver(): import('vite').Plugin {
  return {
    name: 'static-asset-resolver',
    // NOT `enforce: 'pre'`: running before Vite's own resolution makes the
    // returned absolute path look like an imported asset, and Vite rewrites the
    // URL to `/assets/logo-128.png` — which the About page test pins as
    // `/logo-128.png`. Letting the publicDir (assets/) handle it keeps the URL.
    resolveId(source) {
      if (source === '/logo.png' || source === '/logo-128.png') {
        return resolve(__dirname, 'assets', source.slice(1))
      }
    },
  }
}

export default defineConfig({
  plugins: [
    // `webview` is Electron's page element, not a Vue component — see
    // vite.config.ts for the same setting.
    vue({
      template: {
        compilerOptions: {
          isCustomElement: (tag) => tag === 'webview',
        },
      },
    }),
    staticAssetResolver(),
  ],
  resolve: {
    alias: {
      '@': resolve(__dirname, 'web/src'),
      // The frontend lives in web/ with its own node_modules, but the root
      // also installs Vue. Without forcing a single copy, @vue/test-utils
      // (resolved from root) and SFC components (resolved from web/node_modules)
      // load two separate Vue reactivity instances — setup refs change but the
      // test-utils renderer never re-renders. Pin all Vue modules to the root
      // copy so reactivity connects (see pre-existing ShortcutTipTicker failure).
      vue: resolve(__dirname, 'node_modules/vue'),
      '@vue/reactivity': resolve(__dirname, 'node_modules/@vue/reactivity'),
      '@vue/runtime-core': resolve(__dirname, 'node_modules/@vue/runtime-core'),
      '@vue/runtime-dom': resolve(__dirname, 'node_modules/@vue/runtime-dom'),
      '@vue/shared': resolve(__dirname, 'node_modules/@vue/shared'),
      '@vue/server-renderer': resolve(__dirname, 'node_modules/@vue/server-renderer'),
    },
  },
  publicDir: resolve(__dirname, 'assets'),
  server: {
    fs: {
      allow: [
        __dirname,
        ...(webNodeModulesReal ? [webNodeModulesReal] : []),
        ...(rootNodeModulesReal ? [rootNodeModulesReal] : []),
      ],
    },
  },
  test: {
    environment: 'jsdom',
    css: true,
    // Detect async resource leaks (unclosed timers, sockets) in test files.
    // Helps identify which tests cause worker processes to hang on exit.
    detectAsyncLeaks: true,
    // Teardown timeout: vitest waits this long for workers to close after
    // tests finish. If workers have open handles (Vite server FILEHANDLEs,
    // vue-i18n enableDevTools promise), they can't exit cleanly.
    // Set to 5s (reduced from default 10s) so the globalSetup worker kill
    // timer fires sooner, unblocking pool.close() to write coverage data.
    teardownTimeout: 5_000,
    // Force-exit safety net for vitest 4.x pool cleanup hang bug.
    // See vitest-dev/vitest#8766, #9494, #8861, #9123.
    globalSetup: [resolve(__dirname, 'vitest-globalSetup.ts')],
    // 'hanging-process' reporter warns when tests leave open handles
    // (timers, sockets, etc.) that prevent worker processes from exiting.
    reporters: ['default', 'hanging-process'],
    // Use 'forks' pool. Vitest 4.x has a known bug where fork workers can
    // become zombies on pool cleanup (vitest-dev/vitest#8766). Mitigated by:
    // - vitest-globalSetup.ts: worker kill timer to unblock pool.close()
    // - scripts/vitest-run.sh: watchdog timeout + process tree kill
    // We use 'forks' (not 'threads') because with threads, open handles
    // (setInterval, addEventListener) in test components keep the shared
    // main process event loop alive, preventing globalSetup teardown() from
    // ever running. With forks, teardown() runs in the main process even if
    // worker child processes hang.
    pool: 'forks',
    // Vitest 4 migration: poolOptions removed, all options promoted to top-level.
    // Don't set maxWorkers — let vitest auto-detect (numCPUs-1).
    // The pool cleanup hang is mitigated by vitest-globalSetup.ts worker kill.
    exclude: [
      // These contracts use node:test and run in the dedicated HarmonyOS job
      // (`npm --prefix harmony test`). Vitest cannot load them: they read their
      // fixtures through `new URL(..., import.meta.url)`, which is not a file:
      // URL under vite-node, so every file fails at import with "The URL must
      // be of scheme file".
      '**/harmony/tests/**',
      // The app SDK ships its own node:test suite (`npm test` inside sdk/js,
      // run by the release job). Vitest cannot load it: the cases are
      // registered through node:test, so vitest reports "No test suite found".
      '**/sdk/js/**',
      '**/.worktrees/**',
      '**/.codebuddy/worktrees/**',
      '**/node_modules/**',
      '**/dist/**',
      '**/cypress/**',
      '**/e2e/**',
      '**/.{idea,git,cache,output,temp}/**',
      '**/test/path-annotation/**',
    ],
    coverage: {
      reporter: ['text', 'json', 'json-summary'],
      // Generate coverage reports even when tests fail. Without this,
      // onTestFailure() calls cleanAfterRun() which deletes .tmp coverage
      // files before generateCoverage() can read them.
      reportOnFailure: true,
    },
    setupFiles: [resolve(__dirname, 'web/src/test-setup.ts')],
  },
})
