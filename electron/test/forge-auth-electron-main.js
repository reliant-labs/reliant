// The Electron side of forge-auth-electron.test.js: the app's own scheme
// handler, proxy and marking in a real Electron, against a fake upstream.
// Prints one JSON line with what each page's calls got and what arrived.
const fs = require('fs');
const http = require('http');
const path = require('path');
const { app, BrowserWindow, protocol, session, WebContentsView } = require('electron');
const { APP_ORIGIN, registerAppProtocol, registerSchemePrivileges } = require('../src/app-protocol');
const { createApiProxy, markAppRequests } = require('../src/forge-auth');

registerSchemePrivileges(protocol);
const quiet = { debug() {}, info() {}, warn() {}, error() {} };

/** Serves `answer` on a free local port; resolves to its base URL. */
function serve(answer) {
  const server = http.createServer(answer);
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}`)));
}

/** What a page runs: a GET and a POST to each API, each path naming the caller. */
const calls = (who) => `(async () => {
  const got = [];
  for (const api of ['cp', 'reliant']) {
    for (const init of [{}, { method: 'POST', headers: { 'content-type': 'application/json' }, body: '{}' }]) {
      got.push(await fetch('${APP_ORIGIN}/_api/@' + api + '/${who}', init).then((r) => r.status, () => 0));
    }
  }
  return got;
})()`;

// Never outlives its test, which can only stop the xvfb-run around it.
setTimeout(() => {
  fs.writeSync(2, 'timed out\n');
  app.exit(1);
}, 45_000).unref();

app.whenReady().then(async () => {
  const webRoot = fs.mkdtempSync(path.join(app.getPath('temp'), 'forge-auth-'));
  // In a frame, the app's page makes its calls by itself and tells the page around it.
  fs.writeFileSync(path.join(webRoot, 'index.html'),
    `<!doctype html><body><script>if (parent !== window) ${calls('framed')}.then((got) => parent.postMessage(got, '*'))</script></body>`);
  const arrived = [];
  const api = await serve((req, res) => {
    arrived.push(`${req.method} ${req.url} ${req.headers.origin || '-'} ${req.headers.cookie || '-'}`);
    req.resume();
    res.end('{}');
  });
  const site = await serve((_req, res) => {
    res.setHeader('content-type', 'text/html');
    res.end('<!doctype html><body></body>');
  });
  registerAppProtocol(protocol, webRoot, quiet, {
    configScript: () => '',
    apiHandler: createApiProxy({
      upstreams: { cp: `${api}/cp`, reliant: `${api}/reliant` },
      appOrigin: APP_ORIGIN,
      logger: quiet,
      auth: { cookie: { header: () => 'session=s' }, applySetCookies: async () => {} },
    }),
  });
  markAppRequests({
    session: session.defaultSession,
    appOrigin: APP_ORIGIN,
    isAppWindow: (id) => BrowserWindow.getAllWindows().some((w) => w.webContents.id === id),
  });

  const got = {};
  const window = new BrowserWindow({ show: false });
  await window.loadURL(`${APP_ORIGIN}/`);
  got.app = await window.webContents.executeJavaScript(calls('app'));

  // A browser tab, as browser-manager.js makes one.
  const view = new WebContentsView({ webPreferences: { sandbox: true, contextIsolation: true } });
  window.contentView.addChildView(view);
  const tab = view.webContents;
  await tab.loadURL(`${site}/`);
  got.site = await tab.executeJavaScript(calls('site'));
  got.framed = await tab.executeJavaScript(`new Promise((done) => {
    addEventListener('message', (event) => done(event.data));
    const frame = document.createElement('iframe');
    frame.src = '${APP_ORIGIN}/';
    document.body.append(frame);
  })`);
  await tab.loadURL(`${APP_ORIGIN}/`);
  got.tab = await tab.executeJavaScript(calls('tab'));

  fs.rmSync(webRoot, { recursive: true, force: true });
  fs.writeSync(1, `${JSON.stringify({ got, arrived })}\n`);
  app.exit(0);
}).catch((err) => {
  fs.writeSync(2, `${err && err.stack}\n`);
  app.exit(1);
});
