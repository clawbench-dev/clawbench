// Only synthetic loopback pages are used. Record screenshot dimensions and a
// colour sample so a blank image cannot be mistaken for a working capture.
if (n.browserShow) {
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms));
  const states = new Map();
  window.addEventListener('browser_state', ({ detail }) => states.set(detail.tabId, detail));
  const state = id => states.get(id) || {};
  const until = async predicate => {
    for (let i = 0; i < 80; i++) {
      if (predicate()) return;
      await wait(100);
    }
    throw new Error('Timed out waiting for browser state');
  };
  const show = id => n.browserShow(id, JSON.stringify({
    x: 8, y: 120, w: document.documentElement.clientWidth - 16, h: document.documentElement.clientHeight - 132,
    dpr: devicePixelRatio
  }));
  const result = run => new Promise((resolve, reject) => {
    window.__clawbenchBrowserResult = (_, reply) => reply.ok ? resolve(reply) : reject(new Error(reply.error));
    run();
  });
  const first = 'tab-1';
  const second = 'tab-2';
  async function exerciseTabs() {
    states.clear();
    scrollTo(0, 0);
    localStorage.setItem('workbench-marker', 'host');
    document.cookie = 'browser-share-marker=host; Path=/; SameSite=Lax';
    n.browserLoad(first, location.origin + '/guest?first');
    show(first);
    await until(() => state(first).title?.includes('first') && !state(first).loading);
    await wait(500);
    const shot = await result(() => n.browserCapture(first, 'shot'));
    const img = new Image();
    img.src = 'data:' + 'image/jpeg;base64,' + shot.image;
    await img.decode();
    const ctx = document.createElement('canvas').getContext('2d');
    ctx.drawImage(img, img.width - 30, img.height - 30, 1, 1, 0, 0, 1, 1);
    record('capture', [img.width, img.height, ...ctx.getImageData(0, 0, 1, 1).data]);
    const data = await result(() => n.browserEval(first, 'write',
      `(() => {document.querySelector('input').value = 'kept'; return {shared, noBridge, width: innerWidth, height: innerHeight}})()`));
    record('eval', data.value);
    n.browserFind(first, 'Guest');
    await until(() => state(first).findCount);
    record('find', state(first).findCount);
    n.browserFind(first, '');
    show(second);
    n.browserLoad(second, location.origin + '/guest?second');
    await until(() => state(second).title?.includes('second') && !state(second).loading);
    n.browserHide();
    await wait(200);
    show(first);
    n.browserCloseTab(second);
    const read = await result(() => n.browserEval(first, 'read', `document.querySelector('input').value`));
    record('retained', read.value);
    n.browserLoad(first, location.origin + '/guest?next');
    await until(() => state(first).canGoBack && !state(first).loading);
    n.browserGoBack(first);
    await until(() => state(first).canGoForward && !state(first).loading);
    n.browserGoForward(first);
    await until(() => state(first).url?.endsWith('?next') && !state(first).loading);
    record('history', state(first).title);
  }
  act('Tabs', async () => {
    try {
      await exerciseTabs();
    } finally {
      n.browserHide();
      delete window.__clawbenchBrowserResult;
    }
  });
  act('Close tabs', () => {
    n.browserCloseTab(first);
    n.browserCloseTab(second);
    n.browserHide();
  });
  act('Sandbox', () => n.openInSandbox(17584, 'http', '', '/guest?sandbox', 'fixture-browser-session'));
  act('Host storage', () => record('host-storage', {
    cookie: document.cookie.includes('browser-share-marker=host'),
    local: localStorage.getItem('workbench-marker')
  }));
}
