const test = require("node:test");
const assert = require("node:assert");
const http = require("node:http");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const loopback = require("../src/oauth-loopback");

// Run the actual main-process IPC handler, with Electron windows stubbed but
// the real HTTP receiver. Rendering a callback directly would miss misrouting.
function redirectHandler() {
  const source = fs.readFileSync(path.join(__dirname, "../src/main.js"), "utf8");
  const start = source.indexOf('ipcMain.handle("oauth:start-redirect",');
  const end = source.indexOf('// Provider sign-in (Claude Code / Codex)', start);
  assert.ok(start >= 0 && end > start);
  const windows = new Map();
  function makeWindow() {
    const sender = { id: windows.size + 1 };
    const calls = [];
    const window = {
      destroyed: false,
      isDestroyed() { return this.destroyed; },
      isMinimized: () => true,
      restore: () => calls.push("restore"),
      show: () => calls.push("show"),
      focus: () => calls.push("focus"),
      loadURL: async (url) => { calls.push(url); },
    };
    windows.set(sender, window);
    return { sender, window, calls };
  }
  const main = makeWindow();
  const secondary = makeWindow();
  let handler;
  vm.runInNewContext(source.slice(start, end), {
    ipcMain: { handle(channel, callback) {
      assert.strictEqual(channel, "oauth:start-redirect");
      handler = callback;
    } },
    BrowserWindow: { fromWebContents: (sender) => windows.get(sender) },
    mainWindow: main.window,
    app: { isPackaged: true },
    APP_ORIGIN: "app://bundle",
    DEV_URL: "http://localhost:3000",
    oauthLoopback: loopback,
    log: { info() {}, warn() {}, error() {} },
  });
  return { handler, main, secondary };
}

/** GET a URL and resolve once the response completes. */
function get(url) {
  return new Promise((resolve, reject) => {
    http
      .get(url, (res) => {
        res.resume();
        res.on("end", () => resolve(res.statusCode));
      })
      .on("error", reject);
  });
}

test.afterEach(() => {
  loopback.closeActive("test cleanup");
});

test("secondary-window linking delivers through IPC to its own renderer, not main", async () => {
  const { handler, main, secondary } = redirectHandler();
  const result = await handler({ sender: secondary.sender });
  assert.strictEqual(result.success, true);

  await get(`${result.redirectUri}?code=link-account`);

  assert.deepStrictEqual(secondary.calls, [
    "restore", "show", "focus", "app://bundle/auth/callback?code=link-account",
  ]);
  assert.deepStrictEqual(main.calls, []);
  assert.strictEqual(loopback.__activeCount(), 0);
});

test("a callback for a closed secondary window is discarded, never sent to main", async () => {
  const { handler, main, secondary } = redirectHandler();
  const result = await handler({ sender: secondary.sender });
  assert.strictEqual(result.success, true);
  secondary.window.destroyed = true;

  assert.strictEqual(await get(`${result.redirectUri}?code=link-account`), 200);

  assert.deepStrictEqual(secondary.calls, []);
  assert.deepStrictEqual(main.calls, []);
  assert.strictEqual(loopback.__activeCount(), 0);
});

test("redirect IPC rejects a missing or already closed initiating window", async () => {
  const { handler, main, secondary } = redirectHandler();
  secondary.window.destroyed = true;
  for (const sender of [secondary.sender, {}]) {
    const result = await handler({ sender });
    assert.strictEqual(result.success, false);
    assert.strictEqual(result.error, "OAuth initiating window is closed");
  }
  assert.strictEqual(loopback.__activeCount(), 0);
  assert.deepStrictEqual(main.calls, []);
});

test("two windows signing in at once each receive their own callback", async () => {
  const { handler, main, secondary } = redirectHandler();
  const first = await handler({ sender: main.sender });
  const second = await handler({ sender: secondary.sender });
  assert.notStrictEqual(first.redirectUri, second.redirectUri);

  await get(`${second.redirectUri}?code=secondary`);
  assert.deepStrictEqual(main.calls, []);
  await get(`${first.redirectUri}?code=main`);
  assert.strictEqual(secondary.calls.at(-1), "app://bundle/auth/callback?code=secondary");
  assert.strictEqual(main.calls.at(-1), "app://bundle/auth/callback?code=main");
});

test("hands back a loopback redirect URI on an OS-assigned port", async () => {
  const { redirectUri } = await loopback.startOAuthRedirect("app://bundle", () => {});

  const url = new URL(redirectUri);
  assert.strictEqual(url.hostname, "127.0.0.1");
  assert.strictEqual(url.pathname, loopback.CALLBACK_PATH);
  // Port 0 => OS-assigned, so it must be a real bound port, never a fixed one
  // that could collide with another instance or another worktree's stack.
  assert.ok(Number(url.port) > 0, `expected a bound port, got ${url.port}`);
});

test("delivers the callback query string into the app origin, unparsed", async () => {
  let delivered = null;
  const { redirectUri } = await loopback.startOAuthRedirect("app://bundle", (url) => {
    delivered = url;
  });

  await get(`${redirectUri}?code=abc123&state=xyz`);

  // The code must arrive at the app's OWN /auth/callback route, so the
  // renderer that holds the PKCE verifier can exchange it with the same
  // component the browser build uses. This process must not exchange anything.
  assert.strictEqual(delivered, "app://bundle/auth/callback?code=abc123&state=xyz");
});

test("passes provider errors through rather than swallowing them", async () => {
  let delivered = null;
  const { redirectUri } = await loopback.startOAuthRedirect("app://bundle", (url) => {
    delivered = url;
  });

  await get(`${redirectUri}?error=access_denied&error_description=User%20cancelled`);

  // A denied consent has to reach the renderer too: /auth/callback renders the
  // error. Dropping it would leave the UI spinning forever.
  assert.ok(delivered.includes("error=access_denied"), delivered);
  assert.ok(delivered.includes("error_description=User%20cancelled"), delivered);
});

test("closes the listener after one callback", async () => {
  const { redirectUri } = await loopback.startOAuthRedirect("app://bundle", () => {});

  await get(`${redirectUri}?code=abc123`);

  // Single-use: leaving the port open would let a later stray redirect land on
  // a flow nobody is waiting for.
  assert.strictEqual(loopback.__activeCount(), 0);
});

test("ignores paths other than the callback path", async () => {
  let delivered = null;
  const { redirectUri } = await loopback.startOAuthRedirect("app://bundle", (url) => {
    delivered = url;
  });
  const base = new URL(redirectUri).origin;

  assert.strictEqual(await get(`${base}/favicon.ico`), 404);
  assert.strictEqual(delivered, null);
  // Still listening: a stray request must not consume the pending flow.
  assert.strictEqual(loopback.__activeCount(), 1);
});

test("reuses the in-flight listener rather than opening a second port", async () => {
  const first = await loopback.startOAuthRedirect("app://bundle", () => {});
  let secondDelivered = null;
  const second = await loopback.startOAuthRedirect("app://bundle", (url) => {
    secondDelivered = url;
  });

  // A user who starts Google, changes their mind and clicks GitHub would
  // otherwise strand the first port until it timed out, and whichever redirect
  // arrived first would resolve against the wrong listener.
  assert.strictEqual(second.redirectUri, first.redirectUri);

  await get(`${first.redirectUri}?code=second-flow`);
  // The most recent caller is the one waiting, so it must receive the code.
  assert.ok(secondDelivered.includes("code=second-flow"), secondDelivered);
});

test("redirects into the dev server origin when not packaged", async () => {
  let delivered = null;
  const { redirectUri } = await loopback.startOAuthRedirect("http://localhost:3000", (url) => {
    delivered = url;
  });

  await get(`${redirectUri}?code=abc123`);

  assert.strictEqual(delivered, "http://localhost:3000/auth/callback?code=abc123");
});
