// Code generated from the plugin manifests. DO NOT EDIT.
//
// Regenerate (from the repo root) after adding, removing or reordering a
// plugin:
//
//   UPDATE_DOCK_REGISTRY=1 npx vitest run web/src/composables/__tests__/dockPluginManifest.test.ts
//
// WHY A CHECKED-IN LIST AT ALL: `test-setup.ts` imports this module, and it
// runs before any spec's `vi.mock` factories resolve. Globbing the plugin
// modules there would evaluate the plugin graph too early and break specs
// that mock something a plugin imports (`useWideScreenLayout`, the store, …)
// with "Cannot access 'X' before initialization". Plain data has no such
// ordering problem.
//
// WHY IT CANNOT DRIFT: `dockPluginManifest.test.ts` ("test registry helper")
// re-derives both lists from the manifests and fails when this file differs,
// in either direction. Only `web/src/test-setup.ts` should import it.
export const TEST_DOCK_TAB_IDS: readonly string[] = [
  'browse',
  'view',
  'history',
  'forge',
  'browser',
  'tasks',
  'todo',
  'workflow',
  'terminal',
  'stats',
  'mail',
  'kb',
  'selfimprove',
  'live',
  'share',
  'proxy',
  'notifications',
  'settings',
]

/**
 * The server master switches the plugins declare.
 *
 * Needed by tests that APPLY a preset: a preset writes exactly this list, so
 * an empty one makes "turn every feature off" a no-op that still passes a
 * shallow assertion. Includes backend-only plugins (webdav) that own no tab.
 */
export const TEST_DOCK_FEATURES: readonly string[] = [
  'forge.enabled',
  'browser.enabled',
  'tasks.enabled',
  'todo.enabled',
  'terminal.enabled',
  'mail.enabled',
  'kb.enabled',
  'share.enabled',
  'webdav.enabled',
  'pdftrans.enabled',
]
