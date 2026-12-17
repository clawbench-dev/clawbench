/**
 * The storage partition the in-app browser tab uses.
 *
 * One source, two consumers: the desktop shell's main process (which installs
 * that partition's permission and navigation rules — see
 * `desktop/src/main/browser.ts`) and the Vue panel that renders the `<webview>`
 * with `partition="..."`.
 *
 * Kept in its own tiny module so the panel can import it without pulling in the
 * desktop code, and so a test can assert the two sides agree.
 */
export const BROWSER_PARTITION = 'persist:clawbench-browser'
