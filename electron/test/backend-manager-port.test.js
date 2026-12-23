// What the renderer waits for at startup: waitForPort(), behind the
// `get-backend-port` IPC. The renderer shows nothing but its loading screen
// until it answers, and used to be held until the daemon's gateway stream was
// connected, about 3.5s of every cold start, for a port it never dials.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const net = require('node:net');
const vm = require('node:vm');

const BackendManager = require('../src/backend-manager');

const PENDING = Symbol('pending');
const now = (promise) => Promise.race([promise, new Promise((resolve) => setTimeout(() => resolve(PENDING), 50))]);

/** A BackendManager whose start() really runs, over a daemon that never connects. */
function harness(t, { command = process.execPath } = {}) {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'daemon-port-'));
  const previousPort = process.env.TOOLS_DAEMON_PORT;
  process.env.TOOLS_DAEMON_PORT = '9234';
  const manager = new BackendManager();
  manager.instanceWorkspaceOverride = dataDir;
  manager.daemonDataDir = () => dataDir;
  // Never a real sweep, under either name: it signals processes this test did not start.
  manager.cleanupOrphanedProcesses = async () => {};
  manager.cleanupLeftoverDaemon = async () => {};
  manager.handleCrash = () => {};
  manager.buildDaemonEnv = () => process.env;
  manager.getBinaryPath = () => {
    if (!command) throw new Error('binary not found');
    return { command, args: ['-e', 'process.stdin.on("end", () => process.exit(0)).resume()'] };
  };
  let settleCreds;
  const creds = new Promise((resolve) => (settleCreds = resolve));
  manager.ensureDaemonCreds = () => creds;
  manager.daemonCredsAreSettled = () => false;
  t.after(async () => {
    settleCreds();
    manager.intentionalShutdown = true;
    await manager.cleanup();
    if (previousPort === undefined) delete process.env.TOOLS_DAEMON_PORT;
    else process.env.TOOLS_DAEMON_PORT = previousPort;
    fs.rmSync(dataDir, { recursive: true, force: true });
  });
  return { manager, settleCreds };
}

test('the port is handed out once credentials settle, while the daemon is still connecting', async (t) => {
  const { manager, settleCreds } = harness(t);
  manager.startupTimeout = 2_000;
  const started = manager.start().catch(() => 'never became ready');
  const port = manager.waitForPort();

  assert.equal(await now(port), PENDING, 'held while the stored session may still be refreshed');
  settleCreds();
  assert.equal(await port, 9234);
  assert.equal(await manager.isReady(), false, 'the daemon is not connected');
  assert.equal(await now(started), PENDING, 'start() itself still waits for the daemon');
  assert.equal(await started, 'never became ready');
});

test('a start that fails still releases the renderer', async (t) => {
  const { manager } = harness(t, { command: null });
  const port = manager.waitForPort();
  await assert.rejects(() => manager.start(), /binary not found/);
  assert.equal(await port, 9234);
});

test('a start that never settles is bounded', async (t) => {
  const { manager } = harness(t);
  void manager.start().catch(() => {});
  assert.equal(await manager.waitForPort(50), 9234);
});

/** Holds `manager`'s start behind an old daemon that has not stopped yet. */
function leftover(manager) {
  const old = {};
  manager.cleanupLeftoverDaemon = () => new Promise((resolve, reject) => Object.assign(old, { stopped: resolve, stillRunning: () => reject(new Error('still draining')) }));
  manager.daemonCredsAreSettled = () => true;
  return old;
}

/** Listens on `port` until the test ends. */
async function occupy(t, port) {
  const server = net.createServer((socket) => socket.destroy());
  await new Promise((resolve, reject) => server.once('error', reject).listen(port, '127.0.0.1', resolve));
  t.after(() => new Promise((resolve) => server.close(resolve)));
}

test('the page does not wait for an old daemon to stop, and the new one does', async (t) => {
  const { manager } = harness(t);
  const old = leftover(manager);
  let settled = false;
  manager.ensureDaemonCreds = async () => { settled = true; };
  void manager.start().catch(() => {});
  assert.equal(await now(manager.waitForPort()), 9234);
  assert.equal(settled, false, 'credentials are not touched while the old daemon still reads them');
  assert.equal(manager.process, null, 'nothing is started beside it');
  old.stopped();
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.ok(settled && manager.process, 'the new daemon starts once it is gone');
});

test('with credentials to mint, the page waits for the old daemon, until that fails', async (t) => {
  const { manager } = harness(t);
  const old = leftover(manager);
  manager.daemonCredsAreSettled = () => false;
  const started = manager.start().catch((error) => error.message);
  const port = manager.waitForPort();
  assert.equal(await now(port), PENDING);
  old.stillRunning();
  assert.equal(await started, 'still draining');
  assert.equal(await now(port), 9234);
});

test('after "Not Now" the page keeps its port, and starting again later works', async (t) => {
  const { manager, settleCreds } = harness(t);
  const old = leftover(manager);
  const declined = manager.start().catch((error) => error.message);
  assert.equal(await now(manager.waitForPort()), 9234);
  old.stillRunning();
  assert.equal(await declined, 'still draining');
  assert.equal(await now(manager.waitForPort()), 9234, 'a window opened now loads too');

  void manager.start().catch(() => {});
  await new Promise((resolve) => setTimeout(resolve, 20));
  settleCreds();
  old.stopped();
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.ok(manager.process, 'the second start reached the daemon');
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
  await new Promise((resolve) => setTimeout(resolve, 200));
  assert.ok(manager.process);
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
  const never = () => assert.fail('looked at a process');
  manager.processes = { probe: never, terminate: never, probeAsync: async () => ({ status: 'unknown' }) };
  void manager.start().catch(() => {});
  assert.equal(await now(manager.waitForPort()), PENDING, 'credentials are still settling');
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
  const read = (file) => fs.readFileSync(path.join(__dirname, '../src', file), 'utf8');
  const main = read('main.js');
  const start = main.indexOf('ipcMain.handle("get-backend-port"');
  const end = main.indexOf('// Whether the daemon currently reports a live stream.', start);
  assert.ok(start > 0 && end > start, 'main.js still registers get-backend-port');
  const quiet = { debug() {}, info() {}, warn() {}, error() {} };
  const handlers = {
    'get-app-info': () => ({ isPackaged: true, platform: 'darwin' }),
    'get-backend-status': () => manager.getStatus(),
  };
  vm.runInNewContext(main.slice(start, end), {
    ipcMain: { handle: (name, handler) => (handlers[name] = handler) },
    backendManager: manager, log: quiet, dialog: { showErrorBox() {} }, process, setTimeout,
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

  assert.equal(await now(config), PENDING, 'held while the stored session may still be refreshed');
  settleCreds();
  const posted = await Promise.race([config, new Promise((resolve) => setTimeout(() => resolve(PENDING), 1_000))]);
  assert.notEqual(posted, PENDING, 'the page is still waiting for a daemon that has not connected');
  // Everything the page's own waits look for: where RPCs go, and a port.
  assert.equal(posted.grpcUrl, 'https://api.example.com');
  assert.equal(posted.daemonPort, 9234);
  assert.equal(await manager.isReady(), false);
});
