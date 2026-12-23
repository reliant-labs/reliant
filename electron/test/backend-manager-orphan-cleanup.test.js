// Which daemon may the app stop at launch? Only one it can prove it started.
//
// Opening the packaged app used to stop every `reliant daemon` whose parent was
// pid 1, which is how systemd and launchd run a service: on 2026-12-22 it took
// down the daemon of a build server, and every agent's work on it. "Its parent
// is init" is equally true of a crashed app's leftover, so it proves nothing.
//
// Every process here is made up and nothing is signalled: the fake below is the
// only way the code under test can see or stop a process.

const test = require('node:test');
const assert = require('node:assert/strict');
const childProcess = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const BackendManager = require('../src/backend-manager');
const { LeftoverStillRunningError, RECORD_FILE, parseProbe, recordSpawnedDaemon, startPastLeftover, systemProcesses } = require('../src/daemon-ownership');

const BOOT = Date.parse('2026-12-22T10:00:00Z');
const at = (minutes) => BOOT + minutes * 60_000;

const DAEMON = 5120;
const OLD_APP = 4000;
const APP_BINARY = '/opt/Reliant/resources/server/linux-amd64/reliant-backend daemon start --port 9190';
const CLI = '/usr/bin/reliant daemon start --non-interactive';

/** A process table. Any shell-out or real signal fails the test. */
function fakeProcesses(t, table) {
  const stopped = [];
  t.mock.method(process, 'kill', (pid, signal) => assert.fail(`real signal ${signal} to ${pid}`));
  for (const name of ['exec', 'execSync', 'execFile', 'execFileSync', 'spawn', 'spawnSync']) {
    t.mock.method(childProcess, name, (command) => assert.fail(`shelled out: ${command}`));
  }
  const probe = (pid) => (table[pid] ? { status: 'ok', ppid: 1, startedAt: at(0), command: CLI, ...table[pid] } : { status: 'gone' });
  return { stopped, probe, probeAsync: async (pid) => probe(pid), terminate: (pid) => { stopped.push(pid); delete table[pid]; } };
}

function setup(t, { table, state, record, isDevelopment = false }) {
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'daemon-ownership-'));
  t.after(() => fs.rmSync(dataDir, { recursive: true, force: true }));
  const processes = fakeProcesses(t, table);
  const instance = new BackendManager({ processes, instanceWorkspace: dataDir });
  instance.isDevelopment = isDevelopment;
  instance.daemonDataDir = () => dataDir;

  const statePath = path.join(dataDir, 'daemon-state.json');
  if (state) {
    fs.writeFileSync(
      statePath,
      JSON.stringify({ instance: instance.daemonInstanceSlug(), pid: DAEMON, started_at: new Date(at(0)).toISOString(), ...state })
    );
  }
  if (record) {
    fs.writeFileSync(
      path.join(dataDir, RECORD_FILE),
      JSON.stringify({ pid: DAEMON, startedAt: at(0), appPid: OLD_APP, appStartedAt: at(-1), ...record })
    );
  }
  return { instance, dataDir, statePath, stopped: processes.stopped };
}

// ── Daemons that are not ours ────────────────────────────────────────────────

for (const [name, state] of [
  ['a systemd service', { supervisor: 'systemd:reliant-daemon.service' }],
  ['a launchd service, or one started with nohup', { supervisor: '' }],
  ['a daemon with an unknown supervisor', { supervisor: 'runit' }],
  // An agent's shell inherits the desktop app's environment.
  ['a CLI daemon that inherited RELIANT_SUPERVISOR', { supervisor: 'electron' }],
]) {
  test(`${name}, with pid 1 as its parent, is left running`, async (t) => {
    const { instance, statePath, stopped } = setup(t, { table: { [DAEMON]: {} }, state });
    await instance.cleanupLeftoverDaemon();
    assert.deepEqual(stopped, []);
    assert.ok(fs.existsSync(statePath), 'its runtime record is how its own readers find it');
  });
}

test("another data directory's daemon is never looked at", async (t) => {
  // The scan this replaces found it by its command line, anywhere on the machine.
  const { instance, stopped } = setup(t, { table: { [DAEMON]: {} } });
  instance.processes.probe = (pid) => assert.fail(`looked at pid ${pid}`);
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, []);
});

test("another instance's record at our path names no process of ours", async (t) => {
  const { instance, stopped } = setup(t, {
    table: { [DAEMON]: { command: APP_BINARY } },
    state: { instance: 'http-localhost-9999-deadbeef/_default/other-12345678', supervisor: 'electron' },
    record: {},
  });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, []);
});

test('the daemon of an app that is still running is left running', async (t) => {
  const { instance, statePath, stopped } = setup(t, {
    table: { [DAEMON]: { ppid: OLD_APP, command: APP_BINARY }, [OLD_APP]: { startedAt: at(-1) } },
    state: { supervisor: 'electron' },
    record: {},
  });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, []);
  assert.ok(fs.existsSync(statePath), "deleted a live daemon's runtime record");
});

for (const [name, record] of [
  ['the recorded daemon', {}],
  ['a daemon only its runtime record names', undefined],
]) {
  test(`a reused pid is not ${name}`, async (t) => {
    // Same pid, and even the same command, but it started an hour later.
    const { instance, stopped } = setup(t, {
      table: { [DAEMON]: { startedAt: at(60), command: APP_BINARY } },
      state: { supervisor: 'electron' },
      record,
    });
    await instance.cleanupLeftoverDaemon();
    assert.deepEqual(stopped, []);
  });
}

test('a process that cannot be read is left running', async (t) => {
  const { instance, stopped } = setup(t, { table: {}, state: { supervisor: 'electron' }, record: {} });
  instance.processes.probe = () => ({ status: 'unknown' });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, []);
});

test('a second copy of the app leaves the daemon of a running older copy alone', async (t) => {
  // Two installed copies share a data directory, and an older one wrote no
  // record, so its live daemon shows every sign of ours. Its parent is the
  // running app: that is what a leftover never has.
  const { instance, statePath, stopped } = setup(t, {
    table: { [DAEMON]: { ppid: OLD_APP, command: APP_BINARY }, [OLD_APP]: { startedAt: at(-1) } },
    state: { supervisor: 'electron' },
  });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, []);
  assert.ok(fs.existsSync(statePath));
});

test('in development a daemon with no record is left running', async (t) => {
  // A dev app and a CLI daemon of the same checkout share a data directory.
  const { instance, stopped } = setup(t, {
    table: { [DAEMON]: { command: APP_BINARY } },
    state: { supervisor: 'electron' },
    isDevelopment: true,
  });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, []);
});

// ── Our own leftover ─────────────────────────────────────────────────────────

for (const isDevelopment of [false, true]) {
  test(`the daemon of a crashed run is stopped (${isDevelopment ? 'development' : 'installed app'})`, async (t) => {
    const { instance, dataDir, statePath, stopped } = setup(t, {
      table: { [DAEMON]: { command: APP_BINARY } },
      state: { supervisor: 'electron' },
      record: {},
      isDevelopment,
    });
    await instance.cleanupLeftoverDaemon();
    assert.deepEqual(stopped, [DAEMON]);
    assert.ok(!fs.existsSync(statePath));
    assert.ok(!fs.existsSync(path.join(dataDir, RECORD_FILE)));
  });
}

test('a crashed run counts as gone when its pid now belongs to another process', async (t) => {
  const { instance, stopped } = setup(t, {
    table: { [DAEMON]: { command: APP_BINARY }, [OLD_APP]: { startedAt: at(90) } },
    state: { supervisor: 'electron' },
    record: {},
  });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, [DAEMON]);
});

test('the daemon left by an app version without records is stopped', async (t) => {
  // It runs the app's own binary, in the app's own data directory, and names
  // the app as its supervisor.
  const { instance, stopped } = setup(t, { table: { [DAEMON]: { command: APP_BINARY } }, state: { supervisor: 'electron' } });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, [DAEMON]);
});

test('the record of a daemon that has exited is cleared', async (t) => {
  const { instance, statePath, stopped } = setup(t, { table: {}, state: { supervisor: 'electron' }, record: {} });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, []);
  assert.ok(!fs.existsSync(statePath));
});

for (const record of [{}, undefined]) {
  test(`replacement startup waits for delayed shutdown (${record ? 'recorded' : 'older app'})`, async (t) => {
    const { instance, dataDir, statePath, stopped } = setup(t, {
      table: { [DAEMON]: { command: APP_BINARY } }, state: { supervisor: 'electron' }, record,
    });
    const savedEnv = { ...process.env };
    t.after(() => { process.env = savedEnv; });
    delete process.env.RELIANT_EXTERNAL_BACKEND;
    process.env.TOOLS_DAEMON_PORT = '9190';
    let releaseLock;
    let probing;
    let locked = true;
    const draining = new Promise((resolve) => { probing = resolve; });
    const exited = new Promise((resolve) => { releaseLock = resolve; });
    instance.processes.terminate = (pid) => stopped.push(pid);
    instance.processes.probeAsync = async () => {
      probing();
      await exited;
      return { status: 'gone' };
    };
    const reachedReplacement = new Error('replacement reached');
    let replacement = false;
    instance.getBinaryPath = () => {
      assert.equal(locked, false, 'replacement must not contend for daemon.lock');
      replacement = true;
      throw reachedReplacement;
    };
    instance.cleanup = async () => {};
    const startup = assert.rejects(instance.start(), (error) => error === reachedReplacement);
    await draining;
    assert.deepEqual(stopped, [DAEMON]);
    assert.equal(replacement, false);
    assert.ok(fs.existsSync(statePath), 'keep the runtime record while draining');
    if (record) assert.ok(fs.existsSync(path.join(dataDir, RECORD_FILE)));
    locked = false;
    releaseLock();
    await startup;
    assert.equal(replacement, true);
    assert.ok(!fs.existsSync(statePath));
    assert.ok(!fs.existsSync(path.join(dataDir, RECORD_FILE)));
  });
}

for (const status of ['ok', 'unknown']) {
  test(`unverified shutdown (${status}) fails startup with evidence intact and can be retried`, async (t) => {
    const { instance, dataDir, statePath, stopped } = setup(t, {
      table: { [DAEMON]: { command: APP_BINARY } }, state: { supervisor: 'electron' }, record: {},
    });
    instance.startupTimeout = 5;
    instance.processes.terminate = (pid) => stopped.push(pid);
    instance.processes.probeAsync = async () => ({ status, startedAt: at(0) });
    instance.getBinaryPath = () => assert.fail('spawned before shutdown');
    await assert.rejects(instance.start(), LeftoverStillRunningError);
    assert.deepEqual(stopped, [DAEMON], 'only graceful termination is attempted');
    assert.equal(instance.hasSweptOrphans, false);
    assert.ok(fs.existsSync(statePath));
    assert.ok(fs.existsSync(path.join(dataDir, RECORD_FILE)));
    instance.processes.probe = () => ({ status: 'gone' });
    await instance.cleanupLeftoverDaemon();
    assert.ok(!fs.existsSync(statePath));
    assert.ok(!fs.existsSync(path.join(dataDir, RECORD_FILE)));
  });
}

test('the app offers to try again for as long as the leftover runs, and only then', async () => {
  const leftover = new LeftoverStillRunningError(DAEMON);
  const run = async (outcomes, answers) => {
    let asked = 0;
    const start = async () => {
      const outcome = outcomes.shift();
      if (outcome instanceof Error) throw outcome;
      return outcome;
    };
    const result = await startPastLeftover(start, async () => answers[asked++]).catch((error) => error);
    return { result, asked };
  };
  assert.deepEqual(await run([leftover, leftover, 9190], [true, true]), { result: 9190, asked: 2 });
  assert.deepEqual(await run([leftover], [false]), { result: leftover, asked: 1 });
  const broken = new Error('no such binary');
  assert.deepEqual(await run([broken], []), { result: broken, asked: 0 });
});

test('a reused pid during shutdown proves the original process exited', async (t) => {
  const { instance, statePath, stopped } = setup(t, {
    table: { [DAEMON]: { command: APP_BINARY } }, state: { supervisor: 'electron' }, record: {},
  });
  instance.processes.terminate = (pid) => stopped.push(pid);
  instance.processes.probeAsync = async () => ({ status: 'ok', startedAt: at(60) });
  await instance.cleanupLeftoverDaemon();
  assert.deepEqual(stopped, [DAEMON]);
  assert.ok(!fs.existsSync(statePath));
});

// ── The record, and how a process is read ────────────────────────────────────

test('only a child of this app is recorded as its daemon', async (t) => {
  const { instance, dataDir } = setup(t, { table: { [DAEMON]: { ppid: process.pid }, [process.pid]: { startedAt: at(-1) } } });
  assert.equal(await recordSpawnedDaemon(dataDir, DAEMON, instance.processes), true);
  assert.deepEqual(JSON.parse(fs.readFileSync(path.join(dataDir, RECORD_FILE), 'utf8')), {
    pid: DAEMON, startedAt: at(0), appPid: process.pid, appStartedAt: at(-1),
  });

  fs.rmSync(path.join(dataDir, RECORD_FILE));
  instance.processes.probeAsync = async () => ({ status: 'ok', ppid: 1, startedAt: at(0), command: CLI });
  assert.equal(await recordSpawnedDaemon(dataDir, DAEMON, instance.processes), false);
  assert.ok(!fs.existsSync(path.join(dataDir, RECORD_FILE)));
});

test('ps and PowerShell output are read, and anything else is no answer', () => {
  const expected = { status: 'ok', ppid: 1, startedAt: Date.parse('2026-12-02T21:06:28Z'), command: CLI };
  assert.deepEqual(parseProbe(`      1 Wed Dec  2 21:06:28 2026 ${CLI}\n`), expected);
  assert.deepEqual(parseProbe(`1 2026-12-02T21:06:28Z ${CLI}\r\n`), expected);
  assert.deepEqual(parseProbe('\n'), { status: 'gone' });
  assert.deepEqual(parseProbe('mer. 2 déc. 21:06:28 2026'), { status: 'unknown' });
});

test('this process is read by the real probe', async () => {
  // Read only: the one test that asks the operating system.
  const here = systemProcesses.probe(process.pid);
  assert.equal(here.status, 'ok');
  assert.equal(here.ppid, process.ppid);
  // Node's own start, a moment after the process's.
  assert.ok(Math.abs(performance.timeOrigin - here.startedAt) < 60_000, `read ${here.startedAt}, node started at ${performance.timeOrigin}`);
  assert.deepEqual(await systemProcesses.probeAsync(process.pid), here);
  const exited = childProcess.spawnSync(process.execPath, ['-e', '']).pid;
  assert.equal(systemProcesses.probe(exited).status, 'gone');
});
