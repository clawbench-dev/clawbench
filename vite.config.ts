import { defineConfig, Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import VueI18nPlugin from '@intlify/unplugin-vue-i18n/vite'
import { resolve, dirname, sep, extname } from 'path'
import { fileURLToPath } from 'url'
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, statSync } from 'fs'
import { precompress } from './scripts/vite-precompress'

const __dirname = dirname(fileURLToPath(import.meta.url))
// Build output dir. Deliberately NOT named "public": the server resolves it as a
// CWD-relative path for hot-swapping, and a generic name collides with unrelated
// directories (macOS ships ~/Public, and `os.Stat` on a case-insensitive APFS
// volume matches it — issue #461). A distinctive name also means leftover
// build output from older installs is simply never picked up again.
const outDir = resolve(__dirname, '.clawbench-web')
const srcAssets = resolve(__dirname, 'assets')

// Ensure the output dir exists
if (!existsSync(outDir)) mkdirSync(outDir, { recursive: true })

// Copy logo files to the output dir so they are served at /assets/*
if (existsSync(srcAssets)) {
  // Ensure .clawbench-web/assets directory exists
  const outAssets = resolve(outDir, 'assets')
  if (!existsSync(outAssets)) mkdirSync(outAssets, { recursive: true })

  for (const f of readdirSync(srcAssets)) {
    cpSync(resolve(srcAssets, f), resolve(outAssets, f), { force: true })
  }
}

// Copy the service worker to the build root.
//
// It must NOT live in publicDir (`assets/`): a worker's default scope is its own
// directory, so /assets/sw.js could only ever control /assets/* and would not
// satisfy the install criteria for a start_url of "/". It is also not imported
// from JS — the browser fetches and byte-compares it directly to detect updates,
// so it has to stay a plain script at a stable URL.
//
// manifest.json, by contrast, IS in publicDir (assets/manifest.json) and is
// copied by the loop above. Putting it in the Vite project root instead caused
// Vite to rewrite the <link rel="manifest"> href to a content-hashed filename,
// which breaks the install flow: the manifest URL is the app's identity, and it
// must be stable for the browser to associate an installed app with its scope.
const PWA_ROOT_FILES = ['sw.js']
for (const f of PWA_ROOT_FILES) {
  const src = resolve(__dirname, 'web', f)
  if (existsSync(src)) cpSync(src, resolve(outDir, f), { force: true })
}

// Vite plugin: copy material-icon-theme SVGs to .clawbench-web/material-icons/
// so they are served as static assets at /material-icons/<name>.svg.
//
// The icons are NOT part of the JS module graph: materialIcons.ts resolves
// them by URL at runtime. Keeping them as plain static files (instead of
// import.meta.glob over 1250 SVGs) avoids inflating rollup's module graph,
// which previously pushed peak build memory to ~3.4GB.
function materialIconsCopy(): Plugin {
  const srcDir = resolve(__dirname, 'node_modules/material-icon-theme/icons')
  const destDir = resolve(outDir, 'material-icons')

  function copy() {
    if (!existsSync(srcDir)) {
      console.warn('[materialIconsCopy] Source not found:', srcDir)
      return
    }
    mkdirSync(destDir, { recursive: true })
    for (const f of readdirSync(srcDir)) {
      if (f.endsWith('.svg')) {
        cpSync(resolve(srcDir, f), resolve(destDir, f), { force: true })
      }
    }
  }

  return {
    name: 'material-icons-copy',
    // Build: copy after bundle is written so `emptyOutDir: true` (if ever
    // enabled) cannot wipe the icons before they are emitted.
    closeBundle() { copy() },
    // Dev: the build output dir is NOT served by the dev server — only
    // publicDir is. Serve /material-icons/* straight from .clawbench-web/material-icons
    // so getIconUrl() works identically in dev and production.
    configureServer(server) {
      copy()
      server.middlewares.use('/material-icons', (req, res) => {
        const url = decodeURIComponent((req.url || '').replace(/^\//, ''))
        const file = resolve(destDir, url)
        // Prevent path traversal outside the icons directory.
        if (!file.startsWith(destDir + sep)) {
          res.statusCode = 403
          res.end('Forbidden')
          return
        }
        if (!existsSync(file)) {
          res.statusCode = 404
          res.end('Not Found')
          return
        }
        res.setHeader('Content-Type', 'image/svg+xml')
        res.end(readFileSync(file))
      })
    },
  }
}

// Vite plugin: wrap highlight.js theme CSS with attribute selectors
// so light/dark themes can coexist without conflict.
function hljsThemeWrapper(): Plugin {
  return {
    name: 'hljs-theme-wrapper',
    transform(code: string, id: string) {
      if (!id.includes('highlight.js/styles/')) return null
      const theme = id.endsWith('github-dark.css') ? 'dark' : 'light'
      // Wrap all top-level .hljs-* rules with [data-hljs-theme="..."]
      const wrapped = code.replace(
        /^(\.[a-z-]+\s*\{)/gm,
        `[data-hljs-theme="${theme}"] $1`
      )
      return { code: wrapped, map: null }
    },
  }
}

// Vite plugin: fix xterm.js v6 requestMode() enum declaration bug.
//
// Root cause: xterm.js v6.0.0 uses this enum declaration pattern in requestMode():
//
//   let r;(P=>(P[P.NOT_RECOGNIZED=0]="NOT_RECOGNIZED",...))(r||={})
//
// Rollup's tree-shaking (Vite 6.x / rollup 4.x) sees that `r` is only used
// inside the IIFE and removes the `let r` declaration. esbuild's minifier then
// transforms `r||={}` → `void 0||(i={})`, but `i` is never declared →
// `ReferenceError: i is not defined` at runtime.
//
// This crashes the xterm.js write() pipeline:
//   write() → _innerWrite() → _action() → parse() → requestMode() → 💥
// After the exception, all subsequent terminal output is lost and the terminal
// appears "frozen" (vim, OpenCode, htop all break).
//
// Note: Vite 8.x (used in the terminal-demo project) does NOT have this bug
// because its bundled rollup version preserves the `let r` declaration.
//
// Fix: replace `(void 0||(X={}))` with `({})` in the generated chunks.
// The enum object is only a temporary container for reverse-mapping values,
// so a fresh `{}` works just as well — the IIFE populates it inline.
//
// Safe to leave this plugin in place: if xterm.js or rollup fixes the bug,
// the regex won't match and the plugin becomes a no-op.
function xtermRequestModeFix(): Plugin {
  return {
    name: 'xterm-request-mode-fix',
    enforce: 'post',
    generateBundle(_options, bundle) {
      for (const chunk of Object.values(bundle)) {
        if (chunk.type === 'chunk' && chunk.code) {
          // Match: (void 0||(X={})) where X is an undeclared variable
          const broken = /\(void\s+0\s*\|\|\s*\(\s*(\w+)\s*=\s*\{\}\s*\)\s*\)/g
          if (broken.test(chunk.code)) {
            chunk.code = chunk.code.replace(broken, '({})')
          }
        }
      }
    },
  }
}

// Vite plugin: serve the isolated Excalidraw editor build during development.
// The React+Excalidraw bundle lives in .clawbench-web/vendor/excalidraw/ (built by
// build.sh step 1a) and is NOT part of the Vue module graph. The Vue dev server
// only serves publicDir (assets/), so this middleware exposes /vendor/excalidraw/*
// straight from .clawbench-web/vendor/excalidraw/ — mirroring the production path
// where the backend serves it at /vendor/excalidraw/index.html.
function excalidrawVendorServe(): Plugin {
  const destDir = resolve(__dirname, '.clawbench-web/vendor/excalidraw')
  return {
    name: 'excalidraw-vendor-serve',
    configureServer(server) {
      server.middlewares.use('/vendor/excalidraw', (req, res) => {
        const url = decodeURIComponent((req.url || '').replace(/^\//, ''))
        const file = resolve(destDir, url)
        // Prevent path traversal outside the excalidraw directory.
        if (!file.startsWith(destDir + sep)) {
          res.statusCode = 403
          res.end('Forbidden')
          return
        }
        const ext = extname(file)
        const mime: Record<string, string> = {
          '.html': 'text/html; charset=utf-8',
          '.js': 'text/javascript',
          '.mjs': 'text/javascript',
          '.css': 'text/css',
          '.json': 'application/json',
          '.svg': 'image/svg+xml',
          '.png': 'image/png',
          '.woff2': 'font/woff2',
          '.ttf': 'font/ttf',
        }
        if (!existsSync(file) || statSync(file).isDirectory()) {
          res.statusCode = 404
          res.end('Not Found')
          return
        }
        res.setHeader('Content-Type', mime[ext] || 'application/octet-stream')
        res.end(readFileSync(file))
      })
    },
  }
}

const backendPort = process.env.VITE_BACKEND_PORT || 20000
const backendProto = process.env.VITE_BACKEND_PROTO || 'https'
const frontendPort = parseInt(process.env.VITE_FRONTEND_PORT || '20001', 10)

export default defineConfig({
  plugins: [
    // `webview` is Electron's page element (the left dock's 「浏览器」 tab): a
    // real DOM tag, not a Vue component. Without this the compiler warns
    // "Failed to resolve component: webview" and tries to look one up.
    vue({
      template: {
        compilerOptions: {
          isCustomElement: (tag) => tag === 'webview',
        },
      },
    }),
    VueI18nPlugin({
      include: resolve(__dirname, 'web/src/i18n/locales/**'),
      strictMessage: false,
    }),
    hljsThemeWrapper(),
    xtermRequestModeFix(),
    materialIconsCopy(),
    excalidrawVendorServe(),
    precompress()
  ],
  root: 'web',
  publicDir: srcAssets,
  server: {
    host: process.env.VITE_HOST || '0.0.0.0',
    allowedHosts: ['xulongzhe.top', 'your-domain.com', 'localhost', '127.0.0.1'],
    port: frontendPort,
    proxy: {
      '/api/terminal/ws': {
        target: `${backendProto === 'https' ? 'wss' : 'ws'}://localhost:${backendPort}`,
        ws: true,
        secure: false,
      },
      '/api': {
        target: `${backendProto}://localhost:${backendPort}`,
        secure: false,
        // Don't buffer SSE responses - needed for streaming chat
        configure: (proxy) => {
          proxy.on('proxyRes', (proxyRes) => {
            if (proxyRes.headers['content-type'] === 'text/event-stream') {
              proxyRes.headers['cache-control'] = 'no-cache'
              proxyRes.headers['x-accel-buffering'] = 'no'
            }
          })
        },
      },
      '/login': `${backendProto}://localhost:${backendPort}`,
      '/dialog': `${backendProto}://localhost:${backendPort}`,
      '/share': `${backendProto}://localhost:${backendPort}`,
      '/assets': `${backendProto}://localhost:${backendPort}`,
      '/sw.js': `${backendProto}://localhost:${backendPort}`,
      '/manifest.json': `${backendProto}://localhost:${backendPort}`,
    },
  },
  build: {
    outDir,
    emptyOutDir: false,
    assetsDir: '.',
    rollupOptions: {
      // Cap concurrent module transforms to curb peak build memory. The default
      // (20 parallel file ops) plus the ECharts module graph can exceed the
      // Node default old-space heap during `vite build`; lowering the parallel
      // op count trades a little wall-clock time for a much lower peak.
      maxParallelFileOps: 10,
      input: {
        main: resolve(__dirname, 'web/index.html'),
        share: resolve(__dirname, 'web/share.html'),
        gallery: resolve(__dirname, 'web/gallery.html'),
      },
      output: {
        entryFileNames: '[name]-[hash].js',
        manualChunks: {
          'vendor-vue': ['vue', 'vue-i18n'],
          // Legacy subpath must be in the same chunk so the library stays
          // in one cacheable, separately-testable chunk.
          // legacy 子路径须落入同一 chunk，保持可缓存、可独立测试。
          'vendor-pdf': ['pdfjs-dist', 'pdfjs-dist/legacy/build/pdf.mjs'],
          'vendor-diff': ['diff'],
          'vendor-purify': ['dompurify'],
          'vendor-swagger-ui': ['swagger-ui-dist'],
          // The relay SDK (~2.6 MB) must stay in its own chunk: it is only
          // needed once a meeting joins a relay, never on first paint.
          'vendor-livekit': ['livekit-client'],
        },
      },
    },
  },
  resolve: {
    alias: {
      '@': resolve(__dirname, 'web/src'),
    },
  },
})
