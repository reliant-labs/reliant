// The check for a leftover daemon is a COLD-START concern, and it is not free:
// it blocks the Electron main process on a `ps`.
//
// It looks for a daemon a PREVIOUS app run abandoned: a crash, a force-quit, a
// failed update. On a restart we have just watched our own daemon exit, in this
// process, so there is nothing to find. The exception is a daemon that CRASHED:
// its exit re-arms the check.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const BackendManager = require('../src/backend-manager');

/**
 * A BackendManager wired so start() reaches the check and then stops, without
 * spawning a real daemon: RELIANT_EXTERNAL_BACKEND makes start() adopt an
 * "already running" backend and return right after it. `checks` counts them.
 */
function manager(checks) {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'orphan-sweep-once-'));
  const instance = new BackendManager({ instanceWorkspace: dataDir });
  instance.daemonDataDir = () => dataDir;
  instance.cleanupLeftoverDaemon = async () => void checks.push(instance);
  return instance;
}

/** Run start() in external-backend mode so it returns without spawning. */
async function startOnce(instance) {
  const prevExternal = process.env.RELIANT_EXTERNAL_BACKEND;
  const prevPort = process.env.TOOLS_DAEMON_PORT;
  process.env.RELIANT_EXTERNAL_BACKEND = '1';
  process.env.TOOLS_DAEMON_PORT = '9190';
  try {
    await instance.start();
  } finally {
    if (prevExternal === undefined) delete process.env.RELIANT_EXTERNAL_BACKEND;
    else process.env.RELIANT_EXTERNAL_BACKEND = prevExternal;
    if (prevPort === undefined) delete process.env.TOOLS_DAEMON_PORT;
    else process.env.TOOLS_DAEMON_PORT = prevPort;
  }
}

test('the first start looks for a leftover daemon', async () => {
  const checks = [];
  await startOnce(manager(checks));
  assert.equal(checks.length, 1);
});

test('a restart does NOT look again', async () => {
  const checks = [];
  const instance = manager(checks);
  await startOnce(instance);
  await startOnce(instance);
  await startOnce(instance);
  assert.equal(checks.length, 1, 'only the cold start should look; the sign-in restart must not pay for it');
});

test('a crashed daemon re-arms the check', async () => {
  const checks = [];
  const instance = manager(checks);
  await startOnce(instance);
  // What the exit handler does on an unclean exit before handleCrash().
  instance.hasSweptOrphans = false;
  await startOnce(instance);
  assert.equal(checks.length, 2);
});

test('each BackendManager looks on its own first start', async () => {
  // The flag is per-instance, not module state.
  const checks = [];
  await startOnce(manager(checks));
  await startOnce(manager(checks));
  assert.equal(checks.length, 2);
});
