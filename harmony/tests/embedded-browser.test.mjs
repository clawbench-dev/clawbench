import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { runInNewContext } from 'node:vm';
import { JSDOM } from 'jsdom';
import { browserFrame, browserUrl, hiddenFrame, loopbackUrl } from '../entry/src/main/ets/models/BrowserPolicy.ts';
import { BrowserLogBuffer, SANDBOX_ERROR_SCRIPT } from '../entry/src/main/ets/models/BrowserConsole.ts';

const read = path => readFileSync(new URL('../entry/src/main/ets/' + path, import.meta.url), 'utf8');
function execute(path, globals, expression) {
  const source = read(path).replace(/^import .*;\r?\n/gm, '').replace(/^export /gm, '');
  return runInNewContext(stripTypeScriptTypes(source, { mode: 'strip' }) + '\n' + expression, globals);
}

function host() {
  const events = [];
  const frames = [];
  let tabs = [];
  const views = [];
  class Controller {
    history = ['initial'];
    index = 0;
    matches = [];
    searches = [];
    searchNextCalls = [];
    constructor() { views.push(this); }
    loadUrl(url) { this.history = this.history.slice(0, ++this.index); this.history.push(url); }
    accessBackward() { return this.index > 0; }
    accessForward() { return this.index < this.history.length - 1; }
    backward() { this.index--; }
    forward() { this.index++; }
    searchAllAsync(query) { this.searches.push(query); }
    searchNext(forward) { this.searchNextCalls.push(forward); this.matches.push(forward); }    clearMatches() { this.matches = []; }
    runJavaScript(code) { return Promise.resolve(JSON.stringify(code)); }
    refresh() { this.refreshed = true; }
    stop() { this.stopped = true; }
    onActive() { this.active = true; }
    onInactive() { this.active = false; }
  }
  const { EmbeddedBrowser } = execute('services/EmbeddedBrowser.ets', {
    webview: { WebviewController: Controller }, browserFrame, browserUrl, hiddenFrame
  }, '({ EmbeddedBrowser })');
  const browser = new EmbeddedBrowser(value => tabs = value, frame => frames.push(frame),
    json => events.push(JSON.parse(json)), () => { throw Error('No snapshot'); });
  return { browser, views, frames, events, tabs: () => tabs };
}

test('browser layout validates coordinates and normalizes URL schemes', () => {
  assert.deepEqual(browserFrame('tab-1', JSON.stringify({ x: 2, y: 3, w: 100, h: 90, dpr: 2 })),
    { id: 'tab-1', x: 4, y: 6, w: 200, h: 180 });
  for (const value of ['null', '{}', '{', '{"x":-1,"y":0,"w":2,"h":2,"dpr":2}']) {
    assert.deepEqual(browserFrame('tab-1', value), hiddenFrame());
  }
  for (const url of ['javascript:alert(1)', 'file:///private', 'https://user:pass@example.com', 'https://example.com/\\x']) {
    assert.equal(browserUrl(url), '');
  }
  assert.equal(loopbackUrl('http://[::1]:8080/path'), true);
  assert.equal(loopbackUrl('http://localhost.example/'), false);
});

test('tabs preserve controllers across show/hide and close the final view', async () => {
  const h = host();
  await h.browser.invoke('browserLoad', 'tab-1', 'http://localhost/one');
  const first = h.tabs()[0];
  first.attached = true;
  await h.browser.invoke('browserLoad', 'tab-2', 'http://localhost/two');
  h.tabs()[1].attached = true;
  const rect = '{"x":0,"y":0,"w":100,"h":100,"dpr":1}';
  await h.browser.invoke('browserShow', 'tab-1', rect);
  await h.browser.invoke('browserLoad', 'tab-1', 'http://localhost/next');
  assert.equal(h.browser.back(), true);
  await h.browser.invoke('browserHide');
  assert.equal(h.browser.back(), false);
  await h.browser.invoke('browserShow', 'tab-1', rect);
  assert.equal(h.tabs()[0], first);
  await h.browser.invoke('browserCloseTab', 'tab-1');
  await h.browser.invoke('browserCloseTab', 'tab-2');
  assert.equal(h.tabs().length, 0);
  assert.equal(h.frames.at(-1).id, '');
  const count = h.events.length;
  h.browser.publish(first);
  assert.equal(h.events.length, count);
});

test('find, navigation, evaluation and capture stay bound to the requested guest', async () => {
  const h = host();
  assert.equal(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'code')).error, 'notReady');
  await h.browser.invoke('browserLoad', 'tab-1', 'http://localhost/');
  h.tabs()[0].attached = true;
  await h.browser.invoke('browserFind', 'tab-1', 'match');
  assert.deepEqual(h.views[0].searches, ['match']);
  // The first press of "next" right after a new query starts a fresh search
  // (searchAllAsync report=true), it does not step an empty match list.
  await h.browser.invoke('browserFind', 'tab-1', 'match', false);
  assert.deepEqual(h.views[0].searches, ['match', 'match']);
  assert.deepEqual(h.views[0].searchNextCalls, []);
  // A repeat of the same query steps to the next match; backwards=true steps
  // to the previous one.
  await h.browser.invoke('browserFind', 'tab-1', 'match', false, true);
  assert.deepEqual(h.views[0].searchNextCalls, [true]);
  await h.browser.invoke('browserFind', 'tab-1', 'match', true, true);
  assert.deepEqual(h.views[0].searchNextCalls, [true, false]);
  // A new query starts a fresh search rather than stepping.
  await h.browser.invoke('browserFind', 'tab-1', 'other');
  assert.equal(h.views[0].searches.at(-1), 'other');
  await h.browser.invoke('browserFind', 'tab-1', '');
  assert.deepEqual(h.views[0].matches, []);
  assert.deepEqual(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'guest-only')), { ok: true, value: 'guest-only' });
  assert.equal(JSON.parse(await h.browser.invoke('browserCapture', 'tab-1')).error, 'notVisible');
  await assert.rejects(h.browser.invoke('browserLoad', 'host', 'http://localhost/'), /Invalid browser tab/);
});

test('browserEval normalizes non-JSON results and script errors to the Android bridge contract', async () => {
  const h = host();
  await h.browser.invoke('browserLoad', 'tab-1', 'http://localhost/');
  h.tabs()[0].attached = true;
  const view = h.views[0];

  // Quoted JSON and primitives pass through as values.
  view.runJavaScript = async () => '{"a":1}';
  assert.deepEqual(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'x')), { ok: true, value: { a: 1 } });
  view.runJavaScript = async () => '42';
  assert.deepEqual(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'x')), { ok: true, value: 42 });
  view.runJavaScript = async () => 'true';
  assert.deepEqual(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'x')), { ok: true, value: true });
  view.runJavaScript = async () => 'null';
  assert.deepEqual(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'x')), { ok: true, value: null });

  // An unquoted plain string is returned as the value instead of throwing a parse error.
  view.runJavaScript = async () => 'plain-text';
  assert.deepEqual(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'x')), { ok: true, value: 'plain-text' });
  view.runJavaScript = async () => undefined;
  assert.deepEqual(JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'x')), { ok: true, value: null });

  // A throwing script resolves to {ok:false,error} rather than rejecting invoke.
  view.runJavaScript = async () => { throw new Error('boom'); };
  const failed = JSON.parse(await h.browser.invoke('browserEval', 'tab-1', 'x'));
  assert.equal(failed.ok, false);
  assert.match(failed.error, /boom/);
  assert.equal('value' in failed, false);

  // A tab closed while the script was running still reports notReady.
  let release;
  view.runJavaScript = () => new Promise(resolve => { release = resolve; });
  const pending = h.browser.invoke('browserEval', 'tab-1', 'x');
  await h.browser.invoke('browserCloseTab', 'tab-1');
  release('"late"');
  assert.deepEqual(JSON.parse(await pending), { ok: false, error: 'notReady' });
});

test('invalid loads and resource limits report errors without creating guest views', async () => {
  const h = host();
  await h.browser.invoke('browserLoad', 'tab-1', 'javascript:alert(1)');
  assert.equal(h.tabs().length, 0);
  assert.equal(h.events.at(-1).error, 'schemeNotAllowed');
  for (let id = 1; id <= 9; id++) await h.browser.invoke('browserLoad', 'tab-' + id, 'http://localhost/');
  assert.equal(h.tabs().length, 8);
  assert.equal(h.events.at(-1).error, 'loadFailed');
});

test('console retains bounded entries with stable identities and sends only selected visible logs', () => {
  const logs = new BrowserLogBuffer();
  for (let i = 0; i < 510; i++) logs.add(i % 2 ? 'E' : 'W', 'message ' + i, '');
  assert.equal(logs.list('').length, 500);
  const errors = logs.list('E');
  assert.equal(errors.length, 250);
  const message = logs.message('E', [errors[0].id], 'Investigate');
  assert.match(message, /Investigate/);
  assert.match(message, /message 11\n/);
  assert.doesNotMatch(message, /message 13/);
  assert.equal(logs.message('', [], 'x'.repeat(12000)).length, 10000);
  logs.clear();
  logs.add('D', 'new entry', '');
  assert.ok(logs.list('')[0].id > 510);
});

test('sandbox captures uncaught errors and rejections without installing a native bridge', () => {
  const dom = new JSDOM('<body>', { runScripts: 'outside-only' });
  const messages = [];
  dom.window.console.error = value => messages.push(value);
  dom.window.eval(SANDBOX_ERROR_SCRIPT);
  dom.window.eval(SANDBOX_ERROR_SCRIPT);
  dom.window.dispatchEvent(new dom.window.ErrorEvent('error', { message: 'failure', filename: '/test.js', lineno: 3 }));
  const rejection = new dom.window.Event('unhandledrejection');
  rejection.reason = new Error('rejected');
  dom.window.dispatchEvent(rejection);
  assert.equal(messages.length, 2);
  assert.match(messages[0], /failure.*test.js:3/);
  assert.match(messages[1], /rejected/);
  assert.equal(dom.window.ClawBenchHarmony, undefined);
  dom.window.close();
});

test('sandbox data clearing is scoped to privacy storage while tabs share the normal profile', () => {
  const sandbox = read('pages/SandboxView.ets');
  const index = read('pages/Index.ets');
  assert.match(sandbox, /incognitoMode: true/);
  // The process-wide cookie/storage wipes take out the default profile too
  // (the flag only widens them), so they would sign the workbench out and
  // drop the shared tabs' logins. Only the guest cache/history may be cleared.
  assert.doesNotMatch(sandbox, /clearAllCookiesSync/);
  assert.doesNotMatch(sandbox, /deleteAllData/);
  assert.doesNotMatch(sandbox, /WebCookieManager\.|WebStorage\./);
  assert.match(sandbox, /removeCache\(true\)/);
  assert.match(sandbox, /clearHistory\(\)/);
  assert.doesNotMatch(index.slice(index.indexOf('ForEach(this.browserTabs')), /incognitoMode: true/);
  assert.doesNotMatch(sandbox, /javaScriptProxy|createWebMessagePorts/);
  assert.doesNotMatch(sandbox, /isRequestGesture/);
});

test('console APIs pin authentication to the server and reject stale or redirected requests', async () => {
  const calls = [];
  let current = true;
  let response = { responseCode: 200, result: '{"sessions":[{"id":"session","title":"Fixture","running":false}]}' };
  let destroyed = 0;
  const { BrowserSessionApi } = execute('services/BrowserSessionApi.ets', {
    http: { RequestMethod: { POST: 'POST', GET: 'GET' }, HttpDataType: { STRING: 'STRING' },
      createHttp: () => ({ request: async (url, options) => { calls.push({ url, options }); return response; },
        destroy: () => destroyed++ }) },
    webview: { WebCookieManager: { fetchCookieSync: () => 'untrusted=guest' } },
    nativeCookieHeader: origin => { assert.equal(origin, 'https://host.example'); return 'pinned=session'; }
  }, '({ BrowserSessionApi })');
  const api = new BrowserSessionApi('https://host.example', () => current);
  assert.equal((await api.sessions())[0].id, 'session');
  await api.send('session/?', 'Selected log');
  assert.equal(calls[1].url, 'https://host.example/api/ai/chat?session_id=session%2F%3F');
  assert.equal(calls[1].options.extraData, '{"message":"Selected log"}');
  assert.equal(calls[1].options.header.Cookie, 'pinned=session');
  assert.equal(calls[1].options.maxRedirects, 0);
  response = { responseCode: 302, result: '' };
  await assert.rejects(api.sessions(), /HTTP 302/);
  current = false;
  await assert.rejects(api.send('session', 'late'), /Session changed/);
  assert.equal(calls.length, 3);
  assert.equal(destroyed, 3);
});
