// A daemon whose credential the gateway refuses (a revoked token) keeps
// retrying and never connects. The app used to wait out the whole startup
// timeout for it and then report a failed start. It now settles as soon as the
// daemon has recorded a few refusals in a row, leaves the daemon running, and
// tells the window, which says to sign out and in again.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');

const BackendManager = require('../src/backend-manager');
const {
  DAEMON_STATE_REJECTED_FIELD,
  DAEMON_REJECTED_COUNT_FIELD,
  DAEMON_REFUSED_AFTER,
} = require('../src/daemon-contract');

const DAEMON_PID = 4242;

function harness(t) {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'sign-in-refused-'));
  t.after(() => fs.rmSync(dataDir, { recursive: true, force: true }));
  const ticks = [];
  const manager = new BackendManager({
    credRepairClock: { now: () => 0, setInterval: (fn) => ticks.push(fn), clearInterval: () => {} },
  });
  manager.daemonDataDir = () => dataDir;
  manager.process = { pid: DAEMON_PID, killed: false };
  manager.instanceWorkspaceOverride = dataDir;
  manager.startupTimeout = 300;
  t.after(() => manager.stopWatchingDaemonConnection());

  const changes = [];
  manager.onSignInRefusedChange((refused) => changes.push(refused));
  return {
    manager,
    changes,
    tick: () => ticks.forEach((fn) => fn()),
    writeState: (state) =>
      fs.writeFileSync(
        path.join(dataDir, 'daemon-state.json'),
        JSON.stringify({ instance: manager.daemonInstanceSlug(), pid: DAEMON_PID, stream: 'disconnected', ...state }),
      ),
  };
}

const refusals = (count) => ({ rejected: { count, code: 'unauthenticated' } });

test('a refused sign-in settles the start before its timeout, as not ready', async (t) => {
  const { manager, writeState } = harness(t);
  manager.startupTimeout = 60_000;
  writeState(refusals(DAEMON_REFUSED_AFTER));

  assert.equal(await manager.waitForReady(), false);
  assert.equal(manager.isSignInRefused(), true);
});

test('fewer refusals than that are not enough: the daemon may still connect', async (t) => {
  const { manager, writeState } = harness(t);
  writeState(refusals(DAEMON_REFUSED_AFTER - 1));

  assert.equal(manager.isSignInRefused(), false);
  await assert.rejects(() => manager.waitForReady(), /failed to become ready/);
});

test('a server that cannot be reached is no refusal, and still fails the start', async (t) => {
  const { manager, writeState } = harness(t);
  writeState({ stream_detail: 'unavailable: connection refused' });

  assert.equal(manager.isSignInRefused(), false);
  await assert.rejects(() => manager.waitForReady(), /failed to become ready/);
});

test('a record left by another daemon process is not read as ours', (t) => {
  const { manager, writeState } = harness(t);
  writeState({ ...refusals(DAEMON_REFUSED_AFTER), pid: DAEMON_PID + 1 });
  assert.equal(manager.isSignInRefused(), false);
});

test('the window hears of a refusal while the app runs once, and again when it is over', (t) => {
  const { manager, changes, tick, writeState } = harness(t);
  writeState({ stream: 'connected' });
  manager.watchDaemonConnection(() => {});
  tick();
  assert.deepEqual(changes, []);

  writeState(refusals(DAEMON_REFUSED_AFTER));
  tick();
  writeState(refusals(DAEMON_REFUSED_AFTER + 1));
  tick();
  assert.deepEqual(changes, [true]);

  writeState({ stream: 'connected' });
  tick();
  assert.deepEqual(changes, [true, false]);
});

test('the field names are the ones the Go daemon writes', () => {
  const go = fs.readFileSync(path.join(__dirname, '../../internal/toolexec/daemonstate/state.go'), 'utf8');
  assert.match(go, new RegExp(`Rejected \\*Rejection \`json:"${DAEMON_STATE_REJECTED_FIELD},omitempty"\``));
  assert.match(go, new RegExp(`Count int\\s+\`json:"${DAEMON_REJECTED_COUNT_FIELD}"\``));
});
