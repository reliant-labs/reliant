// The local daemon's start, stop, sign-in and sign-out, in the orders they can
// really happen, and what the renderer gets meanwhile: its port (waitForPort(),
// behind the `get-backend-port` IPC) and the stored session (`auth:load`).
//
// The renderer shows nothing but its loading screen until it has the port, and
// used to be held until the daemon's gateway stream was connected, about 3.5s
// of every cold start, for a port it never dials.
//
// No daemon is run: spawn() hands out made-up children, whose signals and exits
// the test decides. Nothing here sleeps. A test waits for the event it needs, or
// moves a mocked clock.

const test = require('node:test');
const assert = require('node:assert/strict');
const childProcess = require('node:child_process');
const { EventEmitter } = require('node:events');
const fs = require('fs');
const os = require('os');
const path = require('path');
const net = require('node:net');
const vm = require('node:vm');

/** Every child the current test's manager spawned, in order. */
let children = [];
let nextPid = 900_000;
const spawns = new EventEmitter();

class FakeChild extends EventEmitter {
  constructor() {
    super();
    this.pid = nextPid++;
    this.killed = false;
    this.signals = [];
    this.stdin = new EventEmitter();
    this.stdout = new EventEmitter();
    this.stderr = new EventEmitter();
  }

  kill(signal) {
    this.killed = true;
    this.signals.push(signal);
    this.emit('signal', signal);
    return true;
  }

  exit(code = 0, signal = null) {
    this.emit('exit', code, signal);
  }
}

// Before backend-manager.js takes its own reference to spawn.
childProcess.spawn = () => {
  const child = new FakeChild();
  children.push(child);
  setImmediate(() => spawns.emit('spawn', child));
  return child;
};
const BackendManager = require('../src/backend-manager');
const backendAuth = require('../src/backend-auth');
const ownership = require('../src/daemon-ownership');

const quiet = { debug() {}, info() {}, warn() {}, error() {} };
const spawned = async (count = 1) => {
  while (children.length < count) await EventEmitter.once(spawns, 'spawn');
  return children[count - 1];
};
/** Lets everything that is only waiting for its turn run: no timer, no I/O. */
const idle = async () => {
  for (let turn = 0; turn < 25; turn++) await new Promise((resolve) => setImmediate(resolve));
};
const assertPending = async (promise, message) => {
  let settled = false;
  const mark = () => (settled = true);
  promise.then(mark, mark);
  await idle();
  assert.equal(settled, false, message);
};
const held = () => {
  const gate = {};
  gate.promise = new Promise((resolve, reject) => Object.assign(gate, { resolve, reject }));
  gate.reached = new Promise((resolve) => (gate.reach = resolve));
  return gate;
};
/** Mocked setTimeout and Date. The tick runs timers one turn apart, as they would really fire. */
const fakeClock = (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: Date.now() });
  return async (ms) => {
    for (let passed = 0; passed < ms; passed += 500) {
      t.mock.timers.tick(Math.min(500, ms - passed));
      await new Promise((resolve) => setImmediate(resolve));
    }
    await idle();
  };
};

function setEnv(t, values) {
  for (const [name, value] of Object.entries(values)) {
    const previous = process.env[name];
    if (value === undefined) delete process.env[name];
    else process.env[name] = value;
    t.after(() => {
      if (previous === undefined) delete process.env[name];
      else process.env[name] = previous;
    });
  }
}

/** A BackendManager whose start() really runs. */
function harness(t, { command = process.execPath, authStorage } = {}) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'daemon-port-'));
  children = [];
  // HOME: daemon.json is written under it.
  setEnv(t, { HOME: home, USERPROFILE: home, TOOLS_DAEMON_PORT: '9234', RELIANT_EXTERNAL_BACKEND: undefined });
  const never = () => assert.fail('looked at, or signalled, a process of this machine');
  const processes = { probe: never, terminate: never, probeAsync: async () => ({ status: 'unknown' }) };
  const manager = new BackendManager({ processes, authStorage, instanceWorkspace: home });
  manager.apiUrl = 'https://api.example.com';
  manager.cleanupLeftoverDaemon = async () => {};
  manager.buildDaemonEnv = () => process.env;
  manager.getBinaryPath = () => {
    if (!command) throw new Error('binary not found');
    return { command, args: [] };
  };
  const creds = held();
  if (!authStorage) {
    manager.ensureDaemonCreds = () => {
      creds.reach();
      return creds.promise;
    };
    manager.daemonCredsAreSettled = () => false;
  }
  t.after(async () => {
    creds.resolve();
    // Calls off whatever is still starting. Nothing may be started after this.
    const stopped = manager.stop();
    for (const child of children) child.exit();
    await stopped;
    const before = children.length;
    await idle();
    assert.equal(children.length, before, 'a daemon was started after the test ended');
    fs.rmSync(home, { recursive: true, force: true });
  });
  /** The runtime record `child` writes once its stream is up. */
  const connect = (child) => {
    const dir = manager.daemonDataDir();
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(
      path.join(dir, 'daemon-state.json'),
      JSON.stringify({ instance: manager.daemonInstanceSlug(), pid: child.pid, stream: 'connected' })
    );
  };
  return { manager, creds, settleCreds: creds.resolve, connect };
}

/** Holds `manager`'s start behind an old daemon that has not stopped yet. */
function leftover(manager) {
  const old = { checks: 0 };
  const next = () => {
    const gate = held();
    old.waiting = gate.reached;
    old.stopped = gate.resolve;
    old.stillRunning = () => {
      next();
      gate.reject(new ownership.LeftoverStillRunningError(4000));
    };
    manager.cleanupLeftoverDaemon = () => {
      old.checks++;
      gate.reach();
      return gate.promise;
    };
  };
  next();
  manager.daemonCredsAreSettled = () => true;
  return old;
}

/** Listens on `port` until the test ends. */
async function occupy(t, port) {
  const server = net.createServer((socket) => socket.destroy());
  await new Promise((resolve, reject) => server.once('error', reject).listen(port, '127.0.0.1', resolve));
  t.after(() => new Promise((resolve) => server.close(resolve)));
}

/** Runs main.js from `from` up to `to`: it cannot be required outside Electron. */
function fromMain(from, to, context) {
  const main = read('main.js');
  const start = main.indexOf(from);
  const end = main.indexOf(to, start);
  assert.ok(start > 0 && end > start, `main.js still has ${from}`);
  return vm.runInNewContext(`${main.slice(start, end)}\n;(name) => eval(name)`, {
    log: quiet, process, setTimeout, dialog: { showErrorBox() {} }, isQuitting: false, ...context,
  });
}
const read = (file) => fs.readFileSync(path.join(__dirname, '../src', file), 'utf8');

/** What main.js does when `next` signs in (or out: null), while `previous` was signed in. */
function authChange(manager, previous, next) {
  const session = (id) => (id ? { user: { id } } : null);
  const main = fromMain('async function restartBackendForAuthPrincipalChange(', '// ── Forge sign-in', {
    ...backendAuth, backendManager: manager, BrowserWindow: { getAllWindows: () => [] },
    startPastLeftover: ownership.startPastLeftover, askToTryAgain: async () => false,
  });
  return main('restartBackendForAuthPrincipalChange')(session(previous), session(next), 'test');
}

/** main.js's `auth:load`: the renderer reading the stored session. */
function readSession(manager, authStorage) {
  let load;
  fromMain('ipcMain.handle("auth:load"', 'ipcMain.handle("auth:save"', {
    ipcMain: { handle: (_name, handler) => (load = handler) }, backendManager: manager,
    buildAuthLoadReply: backendAuth.buildAuthLoadReply, authStorage,
  });
  return load().then((reply) => reply.session?.refresh_token);
}

/** A stored session that has expired, and the sign-in service that renews it, once per refresh token. */
function expiredSession(t) {
  setEnv(t, { RELIANT_AUTH_URL: 'https://auth.example.com', RELIANT_AUTH_KEY: 'anon' });
  let session = { access_token: 'old', refresh_token: 'refresh-1', expires_at: 1, user: { id: 'ada' } };
  const service = { refreshes: [], refresh: held(), mint: { promise: Promise.resolve(), reach() {} } };
  t.mock.method(globalThis, 'fetch', async (url, { body }) => {
    const refreshing = String(url).includes('grant_type=refresh_token');
    if (refreshing) service.refreshes.push(JSON.parse(body).refresh_token);
    const gate = refreshing ? service.refresh : service.mint;
    gate.reach();
    await gate.promise;
    return Response.json(
      refreshing
        ? { access_token: 'new', refresh_token: 'refresh-2', expires_in: 3600, user: { id: 'ada' } }
        : { token: `rlat_${'a'.repeat(32)}` }
    );
  });
  const authStorage = {
    loadStoredAuth: () => session,
    readStoredAuth: () => ({ status: session ? 'ok' : 'empty', session }),
    takeLoadFailure: () => null,
    saveAuth: (next) => { session = next; return true; },
    clearAuth: () => { session = null; },
  };
  return { authStorage, service };
}

// ── The port ────────────────────────────────────────────────────────────────

test('the port is handed out once credentials settle, while the daemon is still connecting', async (t) => {
  const tick = fakeClock(t);
  const { manager, settleCreds } = harness(t);
  const started = manager.start().catch((error) => error.message);
  const port = manager.waitForPort();

  await assertPending(port, 'held while the stored session may still be refreshed');
  settleCreds();
  assert.equal(await port, 9234);
  assert.equal(await manager.isReady(), false, 'the daemon is not connected');
  await assertPending(started, 'start() itself still waits for the daemon');
  await tick(manager.startupTimeout + 1_000);
  assert.match(await started, /failed to become ready/);
});

test('a start that fails still releases the renderer', async (t) => {
  const { manager } = harness(t, { command: null });
  const port = manager.waitForPort();
  await assert.rejects(() => manager.start(), /binary not found/);
  assert.equal(await port, 9234);
});

test('the page does not wait for an old daemon to stop, and the new one does', async (t) => {
  const { manager, creds, settleCreds } = harness(t);
  const old = leftover(manager);
  let touched = false;
  void creds.reached.then(() => (touched = true));
  settleCreds();
  void manager.start().catch(() => {});
  assert.equal(await manager.waitForPort(), 9234);
  await idle();
  assert.equal(touched, false, 'credentials are not touched while the old daemon still reads them');
  assert.equal(children.length, 0, 'nothing is started beside it');
  old.stopped();
  await spawned();
  assert.equal(touched, true);
});

test('with credentials to mint, the page waits for the old daemon, until that fails', async (t) => {
  const { manager } = harness(t);
  const old = leftover(manager);
  manager.daemonCredsAreSettled = () => false;
  const started = manager.start().catch((error) => error);
  const port = manager.waitForPort();
  await assertPending(port);
  old.stillRunning();
  assert.ok((await started) instanceof ownership.LeftoverStillRunningError);
  assert.equal(await port, 9234);
});

test('after "Not Now" the page keeps its port, and starting again later works', async (t) => {
  const { manager, settleCreds } = harness(t);
  const old = leftover(manager);
  const declined = manager.start().catch((error) => error);
  assert.equal(await manager.waitForPort(), 9234);
  await old.waiting;
  old.stillRunning();
  assert.ok((await declined) instanceof ownership.LeftoverStillRunningError);
  assert.equal(await manager.waitForPort(), 9234, 'a window opened now loads too');

  void manager.start().catch(() => {});
  await old.waiting;
  settleCreds();
  old.stopped();
  await spawned();
});

test('a port taken while the old daemon stops is replaced, for the daemon and the page', async (t) => {
  const { manager, settleCreds } = harness(t);
  delete process.env.TOOLS_DAEMON_PORT;
  const old = leftover(manager);
  settleCreds();
  void manager.start().catch(() => {});
  const first = await manager.waitForPort();
  assert.ok(first >= 9190);
  await occupy(t, first);
  old.stopped();
  await spawned();
  assert.notEqual(manager.daemonPort, first);
  assert.equal(await manager.waitForPort(), manager.daemonPort, 'the page is told the daemon\'s own port');
});

test('a port the old daemon listens on is never handed out', async (t) => {
  const { manager } = harness(t);
  delete process.env.TOOLS_DAEMON_PORT;
  const taken = await manager.choosePort();
  await occupy(t, taken);
  leftover(manager);
  void manager.start().catch(() => {});
  assert.notEqual(await manager.waitForPort(), taken);
});

test('with no old daemon, the real check lets the start through and signals nothing', async (t) => {
  const { manager, settleCreds } = harness(t);
  delete manager.cleanupLeftoverDaemon;
  void manager.start().catch(() => {});
  await assertPending(manager.waitForPort(), 'credentials are still settling');
  settleCreds();
  assert.equal(await manager.waitForPort(), 9234);
  assert.equal(manager.hasSweptOrphans, true);
});

/**
 * The renderer's side of it: the real preload.js, its `get-backend-port`
 * answered by the real handler out of main.js (which cannot be required
 * outside Electron) over `manager`. Resolves with the config the page is posted.
 */
function configPostedBy(manager) {
  const handlers = {
    'get-app-info': () => ({ isPackaged: true, platform: 'darwin' }),
    'get-backend-status': () => manager.getStatus(),
  };
  fromMain('ipcMain.handle("get-backend-port"', '// Whether the daemon currently reports a live stream.', {
    ipcMain: { handle: (name, handler) => (handlers[name] = handler) }, backendManager: manager,
  });
  return new Promise((resolve) => {
    vm.runInNewContext(read('preload.js'), {
      require: () => ({
        contextBridge: { exposeInMainWorld() {} },
        ipcRenderer: { on() {}, once() {}, send() {}, invoke: async (name) => handlers[name]() },
      }),
      process: { platform: 'darwin', argv: [], versions: {} },
      window: {
        addEventListener() {},
        location: { origin: 'app://bundle' },
        postMessage: (message) => message.type === 'reliant-config-ready' && resolve(message.config),
      },
      document: {}, console: { ...quiet, log() {} }, setTimeout,
    });
  });
}

test('the page gets its config before the daemon connects, and not before credentials settle', async (t) => {
  const { manager, settleCreds } = harness(t);
  manager.rendererApiUrl = 'https://api.example.com';
  void manager.start().catch(() => {});
  const config = configPostedBy(manager);

  await assertPending(config, 'held while the stored session may still be refreshed');
  settleCreds();
  await spawned();
  await idle();
  const posted = await Promise.race([config, Promise.resolve(null)]);
  assert.ok(posted, 'the page is still waiting for a daemon that has not connected');
  // Everything the page's own waits look for: where RPCs go, and a port.
  assert.equal(posted.grpcUrl, 'https://api.example.com');
  assert.equal(posted.daemonPort, 9234);
  assert.equal(await manager.isReady(), false);
});

// ── Only one side refreshes the stored session ──────────────────────────────

test('an old daemon that used up the time does not put the page beside a refresh in flight', async (t) => {
  const tick = fakeClock(t);
  const { authStorage, service } = expiredSession(t);
  const { manager } = harness(t, { authStorage });
  const old = leftover(manager);
  delete manager.daemonCredsAreSettled;
  void manager.start().catch(() => {});
  const config = configPostedBy(manager);
  await tick(29_000); // of the 30 the old daemon may take
  old.stopped();
  await service.refresh.reached;
  await tick(2_000);
  await assertPending(config, 'the page would refresh the same session');

  service.refresh.resolve();
  assert.equal((await config).daemonPort, 9234);
  assert.equal(await readSession(manager, authStorage), 'refresh-2');
});

test('credentials that never settle end the start, which can be tried again', async (t) => {
  const tick = fakeClock(t);
  const { manager, creds, settleCreds } = harness(t);
  let asked = 0;
  const started = ownership.startPastLeftover(() => manager.start(), async () => ++asked < 2).catch((error) => error);
  const port = manager.waitForPort();
  await creds.reached;
  await tick(manager.startupTimeout);
  assert.equal(asked, 1, 'the person is asked, not left waiting');
  await tick(manager.startupTimeout);
  assert.ok((await started) instanceof BackendManager.CredentialsStillSettlingError);
  await assertPending(port, 'they may still be refreshing the session');
  settleCreds();
  assert.equal(await port, 9234, 'the app works without its machine');
  assert.equal(children.length, 0);
});

test('a page that gave up waiting for its port reads the session after the refresh, not during it', async (t) => {
  const { authStorage, service } = expiredSession(t);
  const { manager } = harness(t, { authStorage });
  void manager.start().catch(() => {});
  await service.refresh.reached;
  const session = readSession(manager, authStorage);
  await idle();
  service.refresh.resolve();
  assert.equal(await session, 'refresh-2', 'the page was given a refresh token that is already used');
});

test('a start after the page read the session leaves the refresh to the page', async (t) => {
  const { authStorage, service } = expiredSession(t);
  service.refresh.resolve();
  const { manager } = harness(t, { authStorage });
  assert.equal(await readSession(manager, authStorage), 'refresh-1');
  void manager.start().catch(() => {});
  await spawned();
  assert.deepEqual(service.refreshes, [], 'the page holds that token and will use it');
});

// ── One start at a time ─────────────────────────────────────────────────────

test('signing in while an old daemon is still stopping starts one daemon', async (t) => {
  const { manager, settleCreds, connect } = harness(t);
  const old = leftover(manager);
  settleCreds();
  const launch = manager.start();
  assert.equal(await manager.waitForPort(), 9234, 'the sign-in page is up');
  const signIn = authChange(manager, null, 'ada');
  await idle();
  old.stopped();
  const child = await spawned();
  await idle();
  assert.equal(children.length, 1, 'two daemons compete for one data directory');
  connect(child);
  assert.equal(await launch, 9234);
  assert.equal((await signIn).port, 9234);
  assert.equal(manager.process, child);
  assert.deepEqual(child.signals, []);
});

test('signing in while an old daemon is still stopping leaves the page its port', async (t) => {
  const { manager } = harness(t);
  leftover(manager);
  void manager.start().catch(() => {});
  assert.equal(await manager.waitForPort(), 9234);
  manager.daemonCredsAreSettled = () => false; // now there are credentials to mint
  void authChange(manager, null, 'ada').catch(() => {});
  assert.equal(await manager.waitForPort(), 9234, 'a reload after signing in waits out the old daemon');
});

test('an old daemon is told to stop once, however many starts wait for it', async (t) => {
  // Its second SIGTERM makes a daemon exit without finishing its work.
  const { manager } = harness(t);
  const old = leftover(manager);
  void manager.start().catch(() => {});
  void manager.restart().catch(() => {});
  void manager.restart().catch(() => {});
  await idle();
  assert.equal(old.checks, 1);
});

for (const [name, begin] of [
  ['while an old daemon is stopping', (manager) => leftover(manager)],
  ['while credentials settle', (manager, creds) => ({ stopped: creds.resolve })],
]) {
  test(`a start called off ${name} starts nothing later`, async (t) => {
    const { manager, creds, settleCreds } = harness(t);
    const waiting = begin(manager, creds);
    const started = manager.start().catch((error) => error);
    await idle();
    await manager.stop();
    settleCreds();
    waiting.stopped();
    await idle();
    assert.equal(children.length, 0, 'a daemon was started after stop()');
    assert.ok((await started) instanceof BackendManager.StartCancelledError);
  });
}

test('signing in while credentials settle starts one daemon, after one refresh at a time', async (t) => {
  const { manager, connect } = harness(t);
  let running = 0;
  let most = 0;
  const gates = [held(), held()];
  let run = 0;
  manager.ensureDaemonCreds = async () => {
    const gate = gates[run++];
    most = Math.max(most, ++running);
    gate.reach();
    await gate.promise;
    running--;
  };
  const launch = manager.start();
  await gates[0].reached;
  const signIn = authChange(manager, null, 'ada');
  await idle();
  gates[0].resolve();
  await gates[1].reached;
  assert.equal(children.length, 0, 'the first start was called off');
  gates[1].resolve();
  connect(await spawned());
  assert.equal(await launch, 9234);
  await signIn;
  assert.equal(most, 1, 'two at once would use the same refresh token');
  assert.equal(children.length, 1);
});

test('signing in while the first daemon connects replaces it, once it is gone', async (t) => {
  const { manager, settleCreds, connect } = harness(t);
  settleCreds();
  const launch = manager.start();
  const first = await spawned();
  const signIn = authChange(manager, null, 'ada');
  await idle();
  assert.deepEqual(first.signals, ['SIGTERM']);
  assert.equal(children.length, 1, 'the first one still holds the data directory');
  first.exit();
  const second = await spawned(2);
  connect(second);
  await signIn;
  assert.equal(await launch, 9234, 'the launch gets the daemon that replaced its own');
  assert.equal(manager.process, second);
  assert.deepEqual(second.signals, []);
});

test('two sign-ins in a row leave one daemon', async (t) => {
  const { manager, settleCreds, connect } = harness(t);
  settleCreds();
  const launch = manager.start();
  connect(await spawned());
  await launch;
  const signIns = [authChange(manager, 'ada', 'bob'), authChange(manager, 'bob', 'cleo')];
  await idle();
  children[0].exit();
  connect(await spawned(2));
  await Promise.all(signIns);
  assert.equal(children.length, 2);
  assert.deepEqual(children[0].signals, ['SIGTERM']);
  assert.deepEqual(children[1].signals, []);
});

test('signing out while the daemon connects keeps it, and is not a failed start', async (t) => {
  const { authStorage, service } = expiredSession(t);
  service.refresh.resolve();
  const { manager } = harness(t, { authStorage });
  const started = manager.start();
  const child = await spawned();
  authStorage.clearAuth();
  manager.clearDaemonCredsForOrigin('ada');
  await authChange(manager, 'ada', null);
  assert.equal(await started, 9234);
  assert.deepEqual(child.signals, []);
  assert.equal(manager.process, child);
});

test('signing out while credentials are minted does not store them', async (t) => {
  const { authStorage, service } = expiredSession(t);
  service.refresh.resolve();
  service.mint = held();
  const { manager } = harness(t, { authStorage });
  void manager.start().catch(() => {});
  await service.mint.reached;
  authStorage.clearAuth();
  manager.clearDaemonCredsForOrigin('ada');
  service.mint.resolve();
  await spawned();
  const store = path.join(process.env.HOME, '.reliant', 'daemon.json');
  assert.ok(!fs.existsSync(store) || !fs.readFileSync(store, 'utf8').includes('rlat_'), 'the signed-out account is back');
});

// ── Crashes ─────────────────────────────────────────────────────────────────

test('a daemon that dies while starting is replaced once, and the start gets the new one', async (t) => {
  const tick = fakeClock(t);
  const { manager, settleCreds, connect } = harness(t);
  settleCreds();
  const started = manager.start();
  (await spawned()).exit(1);
  await tick(manager.restartDelay);
  const second = await spawned(2);
  connect(second);
  await tick(500);
  assert.equal(await started, 9234);
  await tick(60_000);
  assert.equal(children.length, 2);
  assert.equal(manager.process, second);
});

test('a start that times out is retried once at a time', async (t) => {
  const tick = fakeClock(t);
  const { manager, settleCreds } = harness(t);
  settleCreds();
  const started = manager.start().catch(() => {});
  const first = await spawned();
  first.once('signal', () => setImmediate(() => first.exit(null, 'SIGKILL')));
  await tick(manager.startupTimeout + 1_000);
  await started;
  await tick(manager.restartDelay);
  assert.equal(children.length, 2);
  const second = children[1];
  second.once('signal', () => setImmediate(() => second.exit(null, 'SIGKILL')));
  await tick(manager.startupTimeout + 1_000);
  await tick(5 * manager.restartDelay);
  assert.equal(children.length, 3, 'its failed start and its exit each asked for a restart');
});

// A stop from outside the app (`reliant daemon stop`, a signal) ends with code 0
// even when the daemon ran out of time (cmd/reliant/cmd/daemon.go).
for (const [code, daemons, what] of [[0, 1, 'stays stopped'], [1, 2, 'is started again']]) {
  test(`a running daemon the app did not stop that exits with code ${code} ${what}`, async (t) => {
    const tick = fakeClock(t);
    const { manager, settleCreds, connect } = harness(t);
    settleCreds();
    const started = manager.start();
    const child = await spawned();
    connect(child);
    await tick(500);
    await started;
    child.exit(code);
    await tick(manager.restartDelay);
    assert.equal(children.length, daemons);
  });
}

test('quitting after a crash cancels the restart that was due', async (t) => {
  const tick = fakeClock(t);
  const { manager, settleCreds, connect } = harness(t);
  settleCreds();
  const started = manager.start();
  const child = await spawned();
  connect(child);
  await tick(500);
  await started;
  child.exit(1);
  await manager.stop();
  await tick(60_000);
  assert.equal(children.length, 1, 'a daemon was started after the app stopped it');
});

for (const failure of [null, 'SIGTERM false', 'SIGTERM throw', 'SIGKILL false', 'SIGKILL throw']) {
test(`a replacement waits for confirmed exit after forced kill (${failure || 'signals delivered'})`, async (t) => {
  const tick = fakeClock(t);
  const { manager, settleCreds, connect } = harness(t);
  settleCreds();
  const started = manager.start();
  const first = await spawned();
  connect(first);
  await tick(500);
  await started;
  const kill = first.kill.bind(first);
  first.kill = (signal) => {
    if (failure?.startsWith(signal)) {
      first.signals.push(signal);
      if (failure.endsWith('throw')) throw new Error('signal delivery failed');
      return false;
    }
    return kill(signal);
  };
  const restarted = authChange(manager, null, 'ada');
  await tick(manager.shutdownTimeout);
  assert.deepEqual(first.signals, ['SIGTERM', 'SIGKILL']);
  await assertPending(manager.stopping, 'stop completed before the daemon exited');
  await assertPending(restarted, 'restart completed before the daemon exited');
  assert.equal(children.length, 1, 'replacement spawned before exit confirmation');
  assert.equal(manager.process, first);
  assert.equal(manager.isShuttingDown, true);
  first.exit(null, 'SIGKILL');
  const second = await spawned(2);
  connect(second);
  await tick(500);
  await restarted;
  await tick(60_000);
  assert.equal(manager.process, second);
  assert.equal(manager.isRunning, true);
  assert.equal(children.length, 2);
});
}

test('the Try Again dialog says what is wrong, and quitting declines it', async () => {
  const shown = [];
  const context = {
    BackendManager, askOnce: ownership.askOnce,
    dialog: { showMessageBox: async (options) => { shown.push(options.message); return { response: 0 }; } },
  };
  const askIn = (extra) =>
    fromMain('const askToTryAgain = askOnce(', 'async function restartBackendForAuthPrincipalChange(', { ...context, ...extra })('askToTryAgain');
  const ask = askIn({});
  assert.equal(await ask(new BackendManager.CredentialsStillSettlingError(30_000)), true);
  assert.equal(await ask(new ownership.LeftoverStillRunningError(4000)), true);
  assert.deepEqual(shown, ["Reliant couldn't connect this computer yet", "Reliant's daemon from last time is still running"]);
  assert.equal(await askIn({ isQuitting: true })(new ownership.LeftoverStillRunningError(4000)), false);
});

test('the launch and a sign-in that wait for the same thing ask once', async () => {
  const answer = held();
  let asked = 0;
  const ask = ownership.askOnce(() => { asked++; return answer.promise; });
  const answers = [ask(), ask()];
  answer.resolve(true);
  assert.deepEqual(await Promise.all(answers), [true, true]);
  assert.equal(asked, 1);
  void ask();
  assert.equal(asked, 2, 'a later question is asked again');
});
