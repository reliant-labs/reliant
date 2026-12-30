// Copyright (c) 2025 Reliant Labs
//
// Which daemon may this app stop at launch?
//
// Only one it can PROVE it started. A run that crashed leaves its daemon
// behind, holding the data directory's lock, so the next launch has to stop
// it. But a daemon is also what people run themselves, as a systemd or launchd
// service or with nohup, and stopping one of those kills everything running on
// it. Nothing about a process says which it is: "its parent is pid 1" is true
// of a crashed app's leftover AND of every system service, and its command line
// says `reliant daemon start` either way.
//
// So the app writes down what it spawns (RECORD_FILE, in that daemon's own data
// directory): the daemon's pid and start time, and its own. At launch it stops
// the recorded daemon only if that very process is still running and the app
// that recorded it is not. A pid is reused, a pid with its start time is not.
//
// There is no scan for other daemons. With no proof, the daemon is left
// running: every "could not tell" below answers "not ours".

const fs = require('fs');
const path = require('path');
const { execFile, execFileSync } = require('child_process');
const { promisify } = require('util');

const RECORD_FILE = 'desktop-daemon.json';

// `ps` prints whole seconds, and Linux derives them from a boot time that can
// move by one.
const START_TOLERANCE_MS = 2000;

const PROBE_TIMEOUT_MS = 5000;

/** The command that prints a process's parent, start time and command line. */
function probeCommand(pid) {
  if (process.platform === 'win32') {
    return {
      file: 'powershell',
      args: [
        '-NoProfile',
        '-Command',
        `$p = Get-CimInstance Win32_Process -Filter "ProcessId=${pid}"; ` +
          `if ($p) { "$($p.ParentProcessId) $($p.CreationDate.ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')) $($p.CommandLine)" }`,
      ],
      options: { encoding: 'utf8', timeout: PROBE_TIMEOUT_MS, windowsHide: true },
    };
  }
  return {
    file: 'ps',
    // One -o per column: BSD ps (macOS) reads everything after the first `=` of
    // a -o argument as that column's header.
    args: ['-ww', '-o', 'ppid=', '-o', 'lstart=', '-o', 'args=', '-p', String(pid)],
    options: {
      encoding: 'utf8',
      timeout: PROBE_TIMEOUT_MS,
      env: { ...process.env, LC_ALL: 'C', TZ: 'UTC' },
    },
  };
}

/** @returns {{status: 'ok', ppid: number, startedAt: number, command: string} | {status: 'gone' | 'unknown'}} */
function parseProbe(output) {
  const text = output.trim();
  if (!text) return { status: 'gone' };
  const unix = /^(\d+)\s+(\w{3}\s+\w{3}\s+\d+\s+[\d:]+\s+\d{4})\s*(.*)$/s.exec(text);
  const windows = /^(\d+)\s+(\d{4}-\d\d-\d\dT[\d:]+Z)\s*(.*)$/s.exec(text);
  const match = unix ?? windows;
  const startedAt = match ? Date.parse(unix ? `${match[2]} UTC` : match[2]) : NaN;
  if (Number.isNaN(startedAt)) return { status: 'unknown' };
  return { status: 'ok', ppid: Number(match[1]), startedAt, command: match[3] };
}

/** ps exits 1, printing nothing, when the process does not exist. Any other failure is no answer. */
function parseProbeError(error) {
  const nothing = !String(error.stdout ?? '').trim() && !String(error.stderr ?? '').trim();
  return { status: process.platform !== 'win32' && (error.status ?? error.code) === 1 && nothing ? 'gone' : 'unknown' };
}

const systemProcesses = {
  probe(pid) {
    const { file, args, options } = probeCommand(pid);
    try {
      return parseProbe(execFileSync(file, args, { ...options, stdio: ['ignore', 'pipe', 'pipe'] }));
    } catch (error) {
      return parseProbeError(error);
    }
  },
  async probeAsync(pid) {
    const { file, args, options } = probeCommand(pid);
    try {
      return parseProbe((await promisify(execFile)(file, args, options)).stdout);
    } catch (error) {
      return parseProbeError(error);
    }
  },
  // SIGTERM only: the daemon ends the commands it runs on it, and its next
  // start answers their calls as interrupted. SIGKILL leaves them running.
  terminate(pid) {
    process.kill(pid, 'SIGTERM');
  },
};

const isPid = (value) => Number.isInteger(value) && value > 1;
const sameStart = (a, b) => Math.abs(a - b) <= START_TOLERANCE_MS;

function readRecord(dataDir) {
  try {
    const record = JSON.parse(fs.readFileSync(path.join(dataDir, RECORD_FILE), 'utf8'));
    const { pid, startedAt, appPid, appStartedAt } = record ?? {};
    return isPid(pid) && isPid(appPid) && Number.isFinite(startedAt) && Number.isFinite(appStartedAt) ? record : null;
  } catch {
    return null;
  }
}

/**
 * Write down that this app started daemon `pid` on `dataDir`. A daemon whose
 * start time cannot be read is not recorded, and so never stopped by a later
 * launch.
 */
async function recordSpawnedDaemon(dataDir, pid, processes = systemProcesses) {
  const [daemon, app] = await Promise.all([processes.probeAsync(pid), processes.probeAsync(process.pid)]);
  if (daemon.status !== 'ok' || app.status !== 'ok' || daemon.ppid !== process.pid) return false;
  const file = path.join(dataDir, RECORD_FILE);
  const record = { pid, startedAt: daemon.startedAt, appPid: process.pid, appStartedAt: app.startedAt };
  fs.mkdirSync(dataDir, { recursive: true });
  fs.writeFileSync(`${file}.tmp`, JSON.stringify(record));
  fs.renameSync(`${file}.tmp`, file);
  return true;
}

/** A leftover daemon was told to stop and is still running: starting again later works. */
class LeftoverStillRunningError extends Error {
  constructor(pid) {
    super(`Leftover daemon PID ${pid} is still draining or its exit could not be verified. Please retry startup shortly.`);
    this.name = 'LeftoverStillRunningError';
    this.canTryAgain = true;
  }
}

/**
 * `start()`, asked again for as long as it fails on something that passes by
 * itself (`canTryAgain`: a leftover daemon still running) and `tryAgain(error)`
 * resolves true. Any other failure is thrown at once.
 */
async function startPastLeftover(start, tryAgain) {
  for (;;) {
    try {
      return await start();
    } catch (error) {
      if (!error.canTryAgain || !(await tryAgain(error))) throw error;
    }
  }
}

/** `ask`, but a call while its question is still open gets that question's answer. */
function askOnce(ask) {
  let open = null;
  return (...args) => {
    open ??= ask(...args).finally(() => {
      open = null;
    });
    return open;
  };
}

/** Wait for the identified process, not just its pid, to release its locks. */
async function waitForDaemonExit(pid, startedAt, processes = systemProcesses, timeoutMs = 30000) {
  const deadline = performance.now() + timeoutMs;
  while (performance.now() < deadline) {
    const daemon = await processes.probeAsync(pid);
    if (daemon.status === 'gone' || (daemon.status === 'ok' && !sameStart(startedAt, daemon.startedAt))) return;
    // An unknown probe is not proof of exit. Keep the records and retry until
    // the deadline, without ever escalating to SIGKILL.
    await new Promise((resolve) => setTimeout(resolve, Math.min(100, Math.max(0, deadline - performance.now()))));
  }
  throw new LeftoverStillRunningError(pid);
}

/** Drop the record of a daemon that has exited. Another daemon's record stays. */
function forgetDaemon(dataDir, pid) {
  if (readRecord(dataDir)?.pid === pid) fs.rmSync(path.join(dataDir, RECORD_FILE), { force: true });
}

/**
 * Did an earlier run of this app start daemon `pid` on `dataDir`, and is that
 * run gone?
 *
 * `state` is the daemon's own runtime record (daemon-state.json), already
 * checked to be this app's instance. It is the proof for a daemon left behind
 * by an app older than RECORD_FILE: see startedByOlderApp.
 *
 * @returns {{leftover: boolean, exited?: boolean, startedAt?: number, reason: string}}
 */
function classifyDaemon({ dataDir, pid, state, isDevelopment }, processes = systemProcesses) {
  const leave = (reason) => ({ leftover: false, reason });
  if (!isPid(pid)) return leave(`not a pid: ${pid}`);
  if (pid === process.pid) return leave('this app');

  const daemon = processes.probe(pid);
  if (daemon.status === 'gone') return { leftover: false, exited: true, reason: 'already exited' };
  if (daemon.status !== 'ok') return leave('could not read the process');

  const record = readRecord(dataDir);
  if (record?.pid !== pid) return startedByOlderApp({ daemon, pid, state, isDevelopment });
  if (!sameStart(record.startedAt, daemon.startedAt)) return leave('another process now has the recorded pid');
  if (record.appPid === process.pid) return leave('started by this run of the app');

  const app = processes.probe(record.appPid);
  if (app.status === 'gone') return { leftover: true, startedAt: daemon.startedAt, reason: `the app that started it (pid ${record.appPid}) is gone` };
  if (app.status !== 'ok') return leave('could not tell whether its app is running');
  if (sameStart(record.appStartedAt, app.startedAt)) return leave(`its app (pid ${record.appPid}) is running`);
  return { leftover: true, startedAt: daemon.startedAt, reason: `the app that started it is gone (pid ${record.appPid} is another process now)` };
}

/**
 * The same question for a daemon with no RECORD_FILE. The installed app's
 * daemon says so itself: it runs the app's own `reliant-backend`, its runtime
 * record is in the app's own data directory, and names the app as its
 * supervisor. A daemon someone runs as a service says "systemd:<unit>" or
 * nothing. And that app must be gone: it is its daemon's parent while it runs,
 * so another running copy of the app keeps its own. Without this, updating the
 * app after a crash would leave a daemon holding the lock the new one needs.
 *
 * Not in development, where the app and a CLI daemon share a data directory.
 */
function startedByOlderApp({ daemon, pid, state, isDevelopment }) {
  const leave = (reason) => ({ leftover: false, reason });
  if (isDevelopment) return leave('no record that this app started it');
  if (state?.pid !== pid || state.supervisor !== 'electron' || !/\breliant-backend\b/.test(daemon.command)) {
    return leave('no record that this app started it');
  }
  // started_at is written once the daemon is up, so its process is older.
  const recordedAt = Date.parse(state.started_at);
  if (!(daemon.startedAt <= recordedAt + START_TOLERANCE_MS)) return leave('another process now has the recorded pid');
  if (daemon.ppid > 1) return leave(`its parent (pid ${daemon.ppid}) may be running`);
  return { leftover: true, startedAt: daemon.startedAt, reason: 'started by an older version of this app, which is gone' };
}

module.exports = {
  LeftoverStillRunningError,
  RECORD_FILE,
  askOnce,
  classifyDaemon,
  forgetDaemon,
  parseProbe,
  recordSpawnedDaemon,
  startPastLeftover,
  systemProcesses,
  waitForDaemonExit,
};
