const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');
const { app } = require('electron');
const log = require('./logger');
const dotenv = require('dotenv');
const daemonCreds = require('./daemon-creds');
const daemonOwnership = require('./daemon-ownership');
const {
  DAEMON_NON_INTERACTIVE_FLAG,
  DAEMON_VERBOSE_FLAG,
  DAEMON_STATE_STREAM_FIELD,
  DAEMON_STREAM_AWAITING_CREDENTIALS,
  DAEMON_STATE_REJECTED_FIELD,
  DAEMON_REJECTED_COUNT_FIELD,
  DAEMON_REFUSED_AFTER,
  DAEMON_STATE_CONNECTED_AT_FIELD,
  DAEMON_STATE_PID_FIELD,
  DAEMON_STATE_INSTANCE_FIELD,
  DAEMON_STREAM_NOTICE_PREFIX,
  DAEMON_SUPERVISOR_ENV_VAR,
  DAEMON_SUPERVISOR_ELECTRON,
  DAEMON_UPGRADE_NOTICE_PREFIX,
  parseDaemonUpgradeNotice,
} = require('./daemon-contract');

// Default API URL — NEUTRAL (localhost) for the OSS build.
//
// The OSS app must ship NO Reliant-hosted-specific config. The packaged
// commercial build injects the hosted endpoint at build time via
// build-config.js (loadEnvironment() projects it into process.env.
// RELIANT_SERVER_URL before this default is ever consulted), exactly as the web
// build injects hosted VITE_*. An un-injected OSS build with no env therefore
// points at a local self-hosted stack instead of silently at Reliant's hosted
// API. resolveDaemonServerURL()'s precedence is env > this neutral default.
const DEFAULT_API_URL = 'http://localhost:8080';
const DEFAULT_GATEWAY_URL = ''; // Empty means the daemon will derive from the API URL

// Stands in for the instance of a record that carries no stamp, so
// describeDaemonState can tell "belongs to someone else" apart from "cannot be
// identified at all". Not a slug — no real instance can collide with it.
const DAEMON_INSTANCE_UNKNOWN = '(unstamped)';

/** A start that stop() called off before it had a daemon. Nothing failed. */
class StartCancelledError extends Error {
  constructor() {
    super('The daemon start was cancelled');
    this.name = 'StartCancelledError';
  }
}

/** A start gave up on ensureDaemonCreds(). Starting again later works. */
class CredentialsStillSettlingError extends Error {
  constructor(timeoutMs) {
    super(`The daemon's credentials did not settle within ${timeoutMs}ms`);
    this.name = 'CredentialsStillSettlingError';
    this.canTryAgain = true;
  }
}

class BackendManager {
  /**
   * @param {{ authStorage?: { loadStoredAuth: () => object|null } }} [opts]
   *   `authStorage` is the Electron-side encrypted Supabase session store
   *   (see auth-storage.js). When provided, `ensureDaemonCreds()` will
   *   auto-mint a daemon PAT before the daemon binary spawns so the daemon
   *   skips its own (headless-broken) interactive registration flow.
   *   When null, `ensureDaemonCreds()` is a no-op — leaves daemon to do
   *   whatever it would normally do.
   */
  constructor(opts) {
    this.process = null;
    this.daemonPort = null;
    // The port once the renderer may have it (waitForPort), and who is waiting.
    this.announcedPort = null;
    this.portWaiters = [];
    this.starting = null; // The start in flight; there is never a second (see start)
    this.stopping = null; // Settles when the stop in flight has finished
    this.crashTimer = null; // The next restart after a crash
    this.stoppedOnPurpose = new WeakSet(); // Children whose exit is not a crash
    this.leftoverCheck = null; // { dataDir, done }: a leftover daemon being stopped
    this.credentialRun = null; // The last ensureDaemonCreds() still to settle
    // Who may refresh the stored session: see handSessionToRenderer.
    this.rendererHasSession = false;
    this.sessionRefresh = null;
    this.useTLS = process.env.DISABLE_TLS !== 'true'; // TLS enabled by default unless DISABLE_TLS=true
    this.isRunning = false;
    this.isShuttingDown = false;
    this.startupTimeout = 30000; // 30 seconds - daemon startup is quick
    this.shutdownTimeout = 25000; // 25 seconds - must be longer than Go's total shutdown (15s)
    this.isDevelopment = process.env.NODE_ENV === 'development'; // Added for development mode
    this.restartAttempts = 0;
    this.maxRestartAttempts = 5;
    this.restartDelay = 1000; // Start with 1 second delay
    this.intentionalShutdown = false; // Track if shutdown was intentional
    this.instanceId = null; // Unique identifier for this instance (used in dev mode for process identification)
    this.devBinaryPath = null; // Resolved dev-mode binary path (set by resolveDevBinary / getBinaryPath)
    this.lastDaemonState = null; // Last runtime record checkHealth() read (see daemon-state.json)

    // Instance slug of the most recent record we REJECTED as belonging to
    // someone else, or null. Only ever read to explain a startup timeout —
    // "ignored a foreign record" and "no record at all" are different
    // failures and the message should say which happened.
    this.lastForeignInstance = null;

    // Explicit workspace component for the instance key, for tests and for a
    // caller that knows better than the git probe. Highest precedence; see
    // daemonInstanceWorkspace.
    this.instanceWorkspaceOverride = opts?.instanceWorkspace ?? null;
    this._instanceWorkspace = null;

    // Whether this process has already looked for a daemon an earlier run left
    // behind (cleanupLeftoverDaemon). That is a cold-start question: once we
    // have started and cleanly stopped our own daemon, no earlier run is left
    // to have abandoned one, and asking again blocks the sign-in restart on a
    // `ps`. Cleared by an UNCLEAN exit (see the exit handler).
    this.hasSweptOrphans = false;

    // How cleanupLeftoverDaemon reads and stops processes. A test hands in a
    // fake, so it can neither see nor signal a real one.
    this.processes = opts?.processes ?? daemonOwnership.systemProcesses;

    // Credential-repair state for a daemon that idles without credentials
    // while we hold a session. Driven by the daemon-state watcher, one
    // episode at a time — see maybeRepairDaemonCredentials.
    this.resetDaemonCredentialRepair();
    this._credRepairInFlight = false;
    this._credRepairTimer = null;
    this._signInRefused = false;
    // The repair's only source of time: `now` for the backoff deadlines and
    // setInterval/clearInterval for the tick. A test hands in a fake so the
    // attempt count never depends on how fast the machine runs.
    this.credRepairClock = opts?.credRepairClock ?? {
      now: () => Date.now(),
      setInterval: (fn, ms) => setInterval(fn, ms),
      clearInterval: (handle) => clearInterval(handle),
    };

    // Optional auth-session source for the pre-spawn PAT mint preflight.
    // Null is fine — ensureDaemonCreds() short-circuits silently in that case.
    this.authStorage = opts?.authStorage ?? null;

    // Hosted API configuration. There are TWO logical URLs here, and in
    // a packaged commercial build they collapse to the same hosted hostname
    // (injected via build-config.js), but in cloud-dev they're distinct
    // processes on different ports:
    //
    //   apiUrl         (RELIANT_SERVER_URL) — the daemon's --server target.
    //                    In cloud-dev this is platform-api. It keys
    //                    daemon.json; the daemon credential itself is minted
    //                    from rendererApiUrl (reliant.v1.TokenService).
    //
    //   rendererApiUrl (RELIANT_API_URL)    — the URL the renderer's MAIN
    //                    Connect transport hits for reliant.v1.* services
    //                    (ProjectService, ChatService, WorktreeService, …).
    //                    Those live on reliant api-server, not platform-api.
    //                    Conflating the two routes the renderer at platform-api
    //                    and every non-daemon-token reliant.v1 RPC 404s.
    //
    // Default rendererApiUrl to apiUrl so prod (single URL) stays unchanged.
    this.apiUrl = BackendManager.resolveDaemonServerURL();
    this.rendererApiUrl = process.env.RELIANT_API_URL || this.apiUrl;
    this.gatewayUrl = process.env.RELIANT_GATEWAY_URL || DEFAULT_GATEWAY_URL;
    this.controlPlaneUrl = process.env.RELIANT_CONTROL_PLANE_URL || '';

    // Load environment variables on initialization
    this.loadEnvironment();
  }

  loadEnvironment() {
    // Try to load root env files (.env first, then .env.local overrides)
    const envPath = path.join(__dirname, '../../.env');
    if (fs.existsSync(envPath)) {
      const result = dotenv.config({ path: envPath });
      if (result.parsed) {
        log.info('[BackendManager] Loaded environment from .env file');
        log.info('[BackendManager] Loaded vars:', Object.keys(result.parsed).join(', '));
      }
    }

    const envLocalPath = path.join(__dirname, '../../.env.local');
    if (fs.existsSync(envLocalPath)) {
      const result = dotenv.config({ path: envLocalPath, override: true });
      if (result.parsed) {
        log.info('[BackendManager] Loaded environment from .env.local file');
        log.info('[BackendManager] Loaded vars:', Object.keys(result.parsed).join(', '));
      }
    }

    // Load build-time config (generated by CI, contains runtime secrets for packaged app)
    try {
      const buildConfig = require('./build-config');
      let injected = [];
      for (const [key, value] of Object.entries(buildConfig)) {
        if (!process.env[key] && value) {
          process.env[key] = value;
          injected.push(key);
        }
      }
      if (injected.length > 0) {
        log.info('[BackendManager] Injected build config vars:', injected.join(', '));
      }
    } catch (e) {
      // build-config.js doesn't exist in development — this is expected
      log.debug('[BackendManager] No build-config.js found (expected in dev mode)');
    }

    // Re-read API/gateway URLs after environment is loaded (env files may set them)
    this.apiUrl = BackendManager.resolveDaemonServerURL();
    this.rendererApiUrl = process.env.RELIANT_API_URL || this.apiUrl;
    this.gatewayUrl = process.env.RELIANT_GATEWAY_URL || DEFAULT_GATEWAY_URL;
    // The platform-api origin, surfaced to the renderer as
    // window.RELIANT_CONFIG.controlPlaneURL. This read has to happen HERE,
    // after build-config.js has been projected into process.env above —
    // in a packaged app that file is the only source for it.
    this.controlPlaneUrl = process.env.RELIANT_CONTROL_PLANE_URL || '';
  }

  /**
   * Resolve the URL the daemon should connect to (--server).
   *
   * Reads RELIANT_SERVER_URL — the canonical name the daemon binary itself
   * reads via root.go and that dev-start.sh / dev-k3d.sh export with that
   * name. With no env set it falls back to DEFAULT_API_URL, which is NEUTRAL
   * localhost in the OSS build (the packaged commercial build injects the
   * hosted endpoint into RELIANT_SERVER_URL via build-config.js).
   *
   * Note: RELIANT_API_URL is a different concept — it's the URL of reliant's
   * api-server (where non-daemon reliant.v1.* services live). In production
   * the two collapse to the same hostname; in cloud-dev they're distinct.
   * `this.rendererApiUrl` is the field that uses RELIANT_API_URL.
   */
  static resolveDaemonServerURL() {
    if (process.env.RELIANT_SERVER_URL) {
      return process.env.RELIANT_SERVER_URL;
    }
    // Back-compat: older dev-electron.sh / shells may have only set
    // RELIANT_API_URL. Use it but flag once so we eventually migrate.
    if (process.env.RELIANT_API_URL) {
      if (!BackendManager._warnedLegacyAPIURL) {
        BackendManager._warnedLegacyAPIURL = true;
        log.warn(
          '[BackendManager] RELIANT_SERVER_URL unset; falling back to RELIANT_API_URL ' +
            'for the daemon --server URL. These are distinct in cloud-dev — set ' +
            'RELIANT_SERVER_URL explicitly to silence this warning.'
        );
      }
      return process.env.RELIANT_API_URL;
    }
    return DEFAULT_API_URL;
  }

  /**
   * The environment the daemon is spawned with: Electron's own environment,
   * then the paths and URLs this app sets on top. Anything else the user
   * exported (a RELIANT_* daemon setting, say) reaches the daemon unchanged;
   * this sets none of the daemon's guard settings, so it runs their defaults
   * unless the user chose otherwise. appPath is Electron's app.getPath,
   * injectable for tests.
   */
  buildDaemonEnv(appPath = (name) => app.getPath(name)) {
    const homeDir = require('os').homedir();
    let backendEnv = {
      ...process.env,
      TOOLS_DAEMON_PORT: this.daemonPort.toString(),
      // User config: ~/.reliant/ (user-editable, git-friendly)
      RELIANT_USER_CONFIG_DIR: path.join(homeDir, '.reliant'),
      // Internal app data: platform-specific (databases, analytics, auth, cache)
      RELIANT_APP_DATA_DIR: appPath('userData'),
      // Logs: platform-specific logs directory
      RELIANT_LOGS_PATH: appPath('logs'),
      // Temp: system temp directory
      RELIANT_TEMP_PATH: appPath('temp'),
      // CRITICAL: Set environment mode for the Go backend
      // In packaged apps, NODE_ENV is not set automatically, causing the backend to default to dev mode
      RELIANT_ENV: this.isDevelopment ? 'dev' : 'prod',
      // Pass hosted API URLs to the daemon process as env vars
      RELIANT_SERVER_URL: this.apiUrl,
      // This app supervises the daemon: it tells us of a requested upgrade on
      // stdout (daemon-contract.js DAEMON_UPGRADE_NOTICE_PREFIX).
      [DAEMON_SUPERVISOR_ENV_VAR]: DAEMON_SUPERVISOR_ELECTRON,
    };

    // Pass gateway URL if explicitly configured
    if (this.gatewayUrl) {
      backendEnv.RELIANT_GATEWAY_URL = this.gatewayUrl;
    }

    // CRITICAL: In production, ensure PATH includes common locations for MCP tools
    // MCP servers often use npx, uvx, python, etc. which aren't in Electron's default PATH
    if (!this.isDevelopment) {
      const isWindows = process.platform === 'win32';
      const pathSeparator = isWindows ? ';' : ':';

      let additionalPaths = [];

      if (isWindows) {
        // Windows-specific paths
        additionalPaths = [
          path.join(process.env.PROGRAMFILES || 'C:\\Program Files', 'nodejs'),
          path.join(process.env.APPDATA || path.join(homeDir, 'AppData', 'Roaming'), 'npm'),
          path.join(homeDir, 'AppData', 'Local', 'Programs', 'Python'),
          path.join(homeDir, '.local', 'bin'),
          path.join(homeDir, 'go', 'bin'),  // Go binaries on Windows
        ];
      } else {
        // Unix-specific paths (macOS/Linux)
        additionalPaths = [
          '/usr/local/bin',
          '/opt/homebrew/bin',  // macOS Apple Silicon Homebrew
          '/usr/bin',
          '/bin',
          path.join(homeDir, 'go', 'bin'),  // Go binaries (air, etc.)
          path.join(homeDir, '.local', 'bin'),  // Python user binaries (uvx, etc.)
          path.join(homeDir, '.npm-global', 'bin'),  // Global npm binaries
          '/opt/homebrew/opt/python/libexec/bin',  // Homebrew python
          '/usr/local/go/bin',  // System Go installation
        ];

        // Try to find nvm-managed node installations (Unix only)
        const nvmDir = path.join(homeDir, '.nvm', 'versions', 'node');
        if (fs.existsSync(nvmDir)) {
          try {
            const versions = fs.readdirSync(nvmDir);
            if (versions.length > 0) {
              // Use the latest version (or default)
              const latestVersion = versions.sort().reverse()[0];
              const nvmNodeBin = path.join(nvmDir, latestVersion, 'bin');
              if (fs.existsSync(nvmNodeBin)) {
                additionalPaths.push(nvmNodeBin);
                log.info('[BackendManager] Found nvm node installation:', nvmNodeBin);
              }
            }
          } catch (err) {
            log.warn('[BackendManager] Error scanning nvm directory:', err.message);
          }
        }
      }

      // Get existing PATH and deduplicate
      const existingPath = backendEnv.PATH || backendEnv.Path || '';
      const pathParts = existingPath.split(pathSeparator).filter(p => p);

      // Add additional paths if they exist and aren't already in PATH
      for (const dir of additionalPaths) {
        if (fs.existsSync(dir) && !pathParts.includes(dir)) {
          pathParts.push(dir);
        }
      }

      backendEnv.PATH = pathParts.join(pathSeparator);
      if (isWindows) {
        backendEnv.Path = backendEnv.PATH; // Windows uses both PATH and Path
      }
      log.debug('[BackendManager] Production PATH set', { entries: pathParts.length });

      // Ensure critical environment variables are set for MCP servers
      if (!isWindows) {
        if (!backendEnv.SHELL) {
          backendEnv.SHELL = '/bin/zsh';  // macOS default
        }
      }
      if (!backendEnv.HOME && !isWindows) {
        backendEnv.HOME = homeDir;
      }
      if (!backendEnv.USERPROFILE && isWindows) {
        backendEnv.USERPROFILE = homeDir;
      }
      // Some MCP servers need USER/USERNAME
      if (!backendEnv.USER && !isWindows) {
        backendEnv.USER = require('os').userInfo().username;
      }
      if (!backendEnv.USERNAME && isWindows) {
        backendEnv.USERNAME = require('os').userInfo().username;
      }
      // TERM is needed for scripts that use tput or terminal capabilities
      if (!backendEnv.TERM && !isWindows) {
        backendEnv.TERM = 'xterm-256color';
      }

      log.info('[BackendManager] Environment variables set:', {
        SHELL: backendEnv.SHELL,
        HOME: backendEnv.HOME,
        USERPROFILE: backendEnv.USERPROFILE,
        USER: backendEnv.USER,
        USERNAME: backendEnv.USERNAME,
        PATH_length: backendEnv.PATH.length
      });
    }

    return backendEnv;
  }

  /**
   * Build the daemon start args array with --server and --gateway flags.
   */
  buildDaemonArgs() {
    const args = ['daemon', 'start'];

    // Electron owns the whole sign-in flow (login page, ensureDaemonCreds
    // pre-mint, restart-on-sign-in). The daemon's own interactive
    // registration — opening a localhost browser tab — is broken under
    // headless Electron (no TTY) and must never run; this flag tells it to
    // idle and publish stream: "awaiting_credentials" instead. See
    // daemon-contract.js.
    args.push(DAEMON_NON_INTERACTIVE_FLAG);

    // --verbose selects MACHINE output on the daemon's stdout, which is what
    // this parent needs.
    //
    // Without it the daemon assumes a human is watching the terminal: it sends
    // its structured log to the rotating file only and prints a few short
    // status lines instead — and it SUPPRESSES the `@@RELIANT_STREAM <state>`
    // notices, because they are unreadable noise to a person. Those notices are
    // the push path that tells us a connect happened the moment it does.
    //
    // Dropping this flag does not break the app: watchDaemonConnection also
    // stat-polls daemon-state.json every 250ms, and that record stays
    // authoritative. It just makes every connect up to a poll interval later
    // (146ms in a measured dev sign-in) for news the daemon already had.
    // backend-manager-daemon-stream-notice.test.js pins the flag so that
    // regression fails a test rather than quietly costing latency.
    args.push(DAEMON_VERBOSE_FLAG);

    // Pass hosted API URL
    args.push('--server', this.apiUrl);

    // Pass gateway URL if explicitly configured
    if (this.gatewayUrl) {
      args.push('--gateway', this.gatewayUrl);
    }

    // Pass the daemon port
    if (this.daemonPort) {
      args.push('--port', this.daemonPort.toString());
    }

    // Pass data directory.
    //
    // Explicit rather than left to the daemon's own resolution even though the
    // two now agree: the daemon derives the same path from the same key, but
    // this parent READS that directory (the runtime record, leftover cleanup),
    // so it must state the value it is going to read rather than assume the
    // child picked it.
    args.push('--data-dir', this.daemonDataDir());

    // Pass the signed-in account, so the daemon reads THIS account's
    // credential from daemon.json.
    //
    // --data-dir already pins the instance, but the credential is looked up
    // separately, and with no --account the daemon takes the store's default:
    // the most recently registered account on this origin. One laptop can hold
    // several — `reliant daemon start --token` files a pasted token under its
    // owner and makes it the default — so without this, Electron signed in as
    // A could spawn a daemon running B's token inside A's instance, asserting
    // A's saved daemon id. Signed out there is no account to name, and the
    // daemon idles awaiting credentials as before.
    const account = this.daemonInstanceAccount();
    if (account) {
      args.push('--account', account);
    }

    return args;
  }

  /**
   * The account component of this app's instance key: the signed-in user's
   * id, or '' when signed out. The same value the Go daemon resolves its
   * instance and credential by (`--account`), so the two cannot disagree.
   */
  daemonInstanceAccount() {
    const sub = this.authStorage?.loadStoredAuth?.()?.user?.id;
    return typeof sub === 'string' ? sub.trim() : '';
  }

  /**
   * The workspace component of this app's instance key.
   *
   * Precedence, matching the Go CLI exactly so Electron and the daemon it
   * spawns resolve the SAME instance: explicit override, then
   * RELIANT_INSTANCE_WORKSPACE, then the git worktree root, then cwd.
   *
   * The git root is what makes this fix work at all. `reliant/` and
   * `reliant/electron/` are two directories in one worktree, and launching
   * from each used to produce two mutually-invisible daemons; `git rev-parse
   * --show-toplevel` answers the same repo root from both, collapsing them
   * into one instance. cwd is only the last resort, for a checkout that is not
   * a git repository at all.
   *
   * The probe runs against this file's own directory rather than cwd, so the
   * answer does not depend on where Electron was launched. In a packaged app
   * there is no repository and no meaningful worktree, so the workspace is the
   * per-installation userData directory — already absolute and already
   * cwd-independent.
   *
   * Cached: the record watcher calls this every 250ms and `git rev-parse` is a
   * blocking subprocess. The value cannot change during a run — cwd and the
   * source location are both fixed once the process is up.
   */
  daemonInstanceWorkspace() {
    if (this._instanceWorkspace) {
      return this._instanceWorkspace;
    }

    const explicit = this.instanceWorkspaceOverride || process.env[daemonCreds.ENV_INSTANCE_WORKSPACE];
    if (explicit && explicit.trim()) {
      this._instanceWorkspace = explicit.trim();
      return this._instanceWorkspace;
    }

    if (!this.isDevelopment) {
      this._instanceWorkspace = app.getPath('userData');
      return this._instanceWorkspace;
    }

    try {
      const { execSync } = require('child_process');
      const toplevel = execSync('git rev-parse --show-toplevel', {
        cwd: path.join(__dirname, '..'),
        encoding: 'utf8',
        timeout: 5000,
        stdio: ['ignore', 'pipe', 'ignore'],
      }).trim();
      if (toplevel) {
        this._instanceWorkspace = toplevel;
        return this._instanceWorkspace;
      }
    } catch (e) {
      // Not a git repository, or git is not installed. Fall through.
    }

    this._instanceWorkspace = process.cwd();
    return this._instanceWorkspace;
  }

  /**
   * This app's instance key: (server origin, account sub, workspace).
   *
   * The sub is read fresh from the auth store on every call rather than
   * cached, because signing in as a different user genuinely moves this app to
   * a different instance — and the post-sign-in daemon restart depends on the
   * new key being visible immediately.
   */
  daemonInstanceKey() {
    return daemonCreds.instanceKey({
      apiUrl: this.apiUrl,
      sub: this.daemonInstanceAccount(),
      workspace: this.daemonInstanceWorkspace(),
    });
  }

  /**
   * The instance slug the daemon stamps into its runtime record, e.g.
   * "http-localhost-8090-0bf46daa/_default/reliant-62553a34". Used to tell our
   * own daemon's record apart from a neighbour's.
   */
  daemonInstanceSlug() {
    return daemonCreds.instanceSlug(this.daemonInstanceKey());
  }

  /**
   * The daemon's data directory — the exact path handed to `--data-dir` above.
   * Single definition so every reader of what the daemon writes there (the
   * runtime record, leftover cleanup) is resolved from the same value the daemon
   * was told to write to, and cannot drift from it.
   *
   * Derived from the instance key, never from the working directory. It used
   * to be the literal './data' in dev, which meant WHICH daemon this app
   * managed depended on where it was launched from: one developer machine ran
   * two live daemons, under `reliant/data` and `reliant/electron/data`, each
   * invisible to the other and each answering `daemon stop` with "no daemon
   * running". Same inputs now give the same directory from any cwd.
   */
  daemonDataDir() {
    return daemonCreds.instanceDataDir(this.daemonInstanceKey());
  }

  /**
   * The registry id assigned to this instance, not the user's default daemon.
   * Resolve the account/server's data dir and read afresh on EVERY request:
   * sign-in, server changes and re-registration can all change the answer.
   * This file contains only an id; never consult the shared credential store.
   */
  getLocalDaemonId() {
    try {
      return fs.readFileSync(path.join(this.daemonDataDir(), 'daemon-id'), 'utf8').trim() || null;
    } catch {
      // Not registered yet, unreadable file, or no resolvable instance.
      return null;
    }
  }

  /**
   * Read the daemon's runtime record, <data-dir>/daemon-state.json, written by
   * internal/toolexec/daemonstate. Returns null when it is absent, truncated,
   * or unparseable — a record that cannot be read is simply not evidence of a
   * running daemon, and the caller polls again.
   *
   * It also returns null for any record we cannot positively identify as
   * ours. There are exactly three cases and only the first is trusted:
   *
   *   - `instance` present and EQUAL to our resolved key — ours.
   *   - `instance` present and different — another instance's daemon. Not weak
   *     evidence about ours; no evidence at all. Trusting one is how a pid
   *     belonging to a neighbouring stack was read as our daemon's health,
   *     and (via cleanupLeftoverDaemon) as a process we could signal.
   *   - `instance` ABSENT — unknown, so not ours.
   *
   * The absent case is a normal steady state, not a defect and not an upgrade
   * artifact, so it is not warned about. The Go side derives the field from
   * the data directory's own position under ~/.reliant/instances, and a
   * container that sets DAEMON_DATA_DIR to its mounted volume (the workspace
   * operator's pods do) has no such position, so it legitimately
   * writes no stamp at all. Deriving it from the path rather than the caller
   * is also what makes the field trustworthy here: a record cannot claim one
   * instance while sitting in another's directory.
   *
   * Treating unknown as foreign cannot wedge startup. Electron always passes
   * an instance-derived --data-dir, so its own daemon always writes a stamped
   * record; an unstamped one at that path means some other process wrote
   * there. If that ever did happen, it surfaces as a startup timeout that
   * names the reason (see describeDaemonState) and recovers on the next
   * spawn, rather than as a silent, permanent wrong answer.
   */
  readDaemonState() {
    let parsed;
    try {
      const raw = fs.readFileSync(
        path.join(this.daemonDataDir(), 'daemon-state.json'),
        'utf8'
      );
      parsed = JSON.parse(raw);
    } catch (error) {
      return null;
    }
    if (this.recordBelongsToThisInstance(parsed)) {
      this.lastForeignInstance = null;
      return parsed;
    }
    // Remembered so the startup-timeout message can name the real problem.
    // Without this, a rejected record is indistinguishable from no record at
    // all, and the operator is told "the daemon never started" about a daemon
    // that started fine and belongs to someone else. Recorded, not logged:
    // an unstamped record is a legitimate shape (see above), so it must not
    // produce a warning on a path that polls every 50ms.
    const stamp = parsed && typeof parsed === 'object'
      ? parsed[DAEMON_STATE_INSTANCE_FIELD]
      : null;
    this.lastForeignInstance = stamp || DAEMON_INSTANCE_UNKNOWN;
    return null;
  }

  /**
   * Does this runtime record describe OUR instance?
   *
   * Kept separate from readDaemonState so describeDaemonState can explain a
   * rejection rather than reporting the indistinguishable "no record".
   */
  recordBelongsToThisInstance(state) {
    if (!state || typeof state !== 'object') return false;
    // Absent stamp: unknown, which is never "mine". A daemon given an explicit
    // --data-dir outside ~/.reliant/instances (containers) writes no stamp,
    // so this is an ordinary case and not an error.
    if (!state[DAEMON_STATE_INSTANCE_FIELD]) return false;
    let expected;
    try {
      expected = this.daemonInstanceSlug();
    } catch (e) {
      // An unparseable --server URL names no instance, so nothing can match
      // it. Refusing here is the same contract the Go side has: never default
      // to "probably mine".
      return false;
    }
    return state[DAEMON_STATE_INSTANCE_FIELD] === expected;
  }

  /**
   * Watch the daemon's runtime record and invoke `onConnected` the moment it
   * reports a live stream.
   *
   * WHY A WATCHER AND NOT A POLL. The renderer's daemon list is a 5s
   * React Query poll with `refetchIntervalInBackground: false`, so it STOPS
   * while the window is backgrounded — which is exactly what OAuth does when
   * it hands consent to the system browser. Measured on a real prod sign-in:
   * the daemon registered at 02:20:11.2 and reported connected at 02:20:12.4,
   * but onboarding sat on the daemon step for roughly a minute, because
   * nothing told the renderer to look again.
   *
   * The daemon publishes `stream: "connected"` to daemon-state.json on the
   * LOCAL filesystem the instant its gateway stream is up, so a file watch
   * turns a ≤60s wait into a sub-second one with no new RPC, no streaming
   * endpoint, and no extra network traffic. The 1.1s gap measured between
   * "registered" (queryable via ListDaemons) and "connected" (this event) is
   * why the renderer still refetches on the event rather than trusting it as
   * data — the event is a TRIGGER, not a source of truth.
   *
   * fs.watchFile (stat polling) rather than fs.watch: the file is rewritten
   * by a separate process, and fs.watch's rename/atomic-replace semantics
   * differ per platform, which is precisely the kind of thing that works on
   * one developer's macOS and silently never fires on Windows.
   */
  watchDaemonConnection(onConnected) {
    const statePath = path.join(this.daemonDataDir(), 'daemon-state.json');
    this.stopWatchingDaemonConnection();

    // Dedupe on the IDENTITY of the connection, not on the stream string.
    //
    // Keying on `stream` alone silently drops the event that matters most.
    // The post-sign-in restart takes the daemon connected → awaiting_credentials
    // → connected, and that middle state is routinely shorter than the 250ms
    // stat interval below, so the watcher observes "connected" both times,
    // concludes nothing changed, and never announces the NEW daemon. Measured:
    // a restart whose intermediate state lasted 80ms produced exactly one event
    // — the one for the daemon that had already gone away.
    //
    // `connected_at` is restamped on every re-establishment and `pid` changes
    // on every respawn, so together they change whenever there is genuinely a
    // new connection to report, and stay put across the repeated writes the
    // daemon makes to the same record (session counts, heartbeats).
    // Held on the instance, not in a closure, because the stdout push path
    // (handleDaemonStreamNotice) dedupes against the same value. Two paths
    // reporting the same connection must produce ONE event.
    this._onDaemonConnected = onConnected;
    const check = () => {
      const state = this.readDaemonState();
      const stream = state ? state[DAEMON_STATE_STREAM_FIELD] : null;
      const identity = state
        ? `${stream}|${state[DAEMON_STATE_CONNECTED_AT_FIELD] || ''}|${
            state[DAEMON_STATE_PID_FIELD] || ''
          }`
        : null;
      if (identity === this._lastStreamIdentity) return;
      this._lastStreamIdentity = identity;
      // Anything that is not "awaiting credentials" means the daemon has a
      // credential and has reached the gateway. Matching on the negative
      // rather than a literal "connected" keeps this working if the daemon
      // gains further stream states later.
      if (stream && stream !== DAEMON_STREAM_AWAITING_CREDENTIALS) {
        log.info('[BackendManager] Daemon reported connected; notifying renderer', {
          atMs: Date.now(),
          stream,
        });
        onConnected(stream);
      }
    };

    // 250ms is well inside a human's perception of "instant" and costs one
    // stat() — cheap next to the 5s network poll it replaces.
    fs.watchFile(statePath, { interval: 250 }, check);
    this._daemonStateWatchPath = statePath;
    // Same file, same lifetime — but a genuinely different mechanism; see
    // startDaemonCredentialRepairLoop for why the watcher cannot drive it.
    this.startDaemonCredentialRepairLoop();
    // Fire once immediately: the daemon may already be connected by the time
    // a listener attaches, and a watcher that only reports future changes
    // would miss it and wait forever.
    check();
  }

  /**
   * Drive the credential repair on a clock of its own.
   *
   * WHY NOT OFF THE FILE WATCHER, which is already polling this exact file.
   * Because fs.watchFile is a CHANGE notifier, not a tick: its listener fires
   * only when the file's stat actually moves. And a daemon parked in
   * awaiting_credentials does not touch its record — `SetStream` is called
   * once, before the credential poll loop is entered
   * (waitForCredentialsNonInteractive), and that loop only ever READS
   * daemon.json. So the record sits byte-identical for as long as the fault
   * lasts, the watcher fires exactly once, and a repair hung off it would get
   * exactly one attempt: the same single-shot behaviour whose failure to
   * cover control-plane's boot window is the bug being fixed here.
   *
   * The repair therefore needs a real timer. It stays paired with the
   * watcher's lifecycle because the two observe the same thing and have
   * identical lifetimes, and the timer is unref'd so it can never be the
   * reason a process stays alive.
   */
  startDaemonCredentialRepairLoop() {
    this.stopDaemonCredentialRepairLoop();

    const tick = () => {
      this.reportSignInRefused();
      // isAwaitingCredentials, not a bare stream read: it also checks the
      // record belongs to OUR live daemon, so a stale record from a previous
      // process cannot trigger a mint.
      if (this.isAwaitingCredentials()) {
        // Fire and forget — the repair rate-limits itself, serializes itself,
        // and swallows its own failures.
        this.maybeRepairDaemonCredentials();
      } else {
        // Either connected or not ours. Re-arm for the next episode.
        this.resetDaemonCredentialRepair();
      }
    };

    this._credRepairTimer = this.credRepairClock.setInterval(tick, this.credRepairTickMs || BackendManager.CRED_REPAIR_TICK_MS);
    this._credRepairTimer.unref?.();
    tick();
  }

  stopDaemonCredentialRepairLoop() {
    if (this._credRepairTimer) {
      this.credRepairClock.clearInterval(this._credRepairTimer);
      this._credRepairTimer = null;
    }
  }

  /**
   * Repair a daemon that is idling without credentials while we hold a
   * session that can produce them.
   *
   * THE BUG THIS EXISTS FOR. On a cold `forge up` everything starts at once,
   * and the pre-spawn mint raced control-plane's boot and lost: ECONNREFUSED
   * on :8090, three attempts inside ~1s (the mint budget is deliberately
   * short because it blocks daemon spawn), while the API only began listening
   * ~3.2s later. Electron logged "falling back to daemon flow", the daemon
   * idled in awaiting_credentials — it cannot do interactive registration
   * under --non-interactive — and nothing ever tried again, because the mint
   * only ran pre-spawn. The user saw "no daemon connected" with the cause
   * 80,000 lines deep in a log.
   *
   * WHY HERE AND NOT IN waitForReady. Repairing from the startup promise
   * requires choosing how long to hold it open, and the thing being waited
   * for — another process finishing its boot — has no bound worth guessing.
   * A reconciler on its own clock has no such deadline: it repairs
   * whenever the condition is observed, which covers a control-plane that
   * comes up three seconds late, thirty seconds late, or is restarted an hour
   * later while Electron stays up. No respawn is needed for any of it,
   * because the daemon POLLS for credentials every 3s
   * (daemonCredentialPollInterval) and picks up a late write on its own.
   *
   * WHY IT DISTINGUISHES OUTCOMES. "It didn't work" is not actionable. A mint
   * that failed against an API that was not listening is worth retrying a
   * second later; a store that is already current cannot change no matter how
   * often it is retried, because ensureDaemonPATForOrigin short-circuits
   * before the RPC. So this switches on the reported outcome and only backs
   * off-and-retries the genuinely transient one. (A daemon still idling on an
   * already-current store is a different fault — wrong origin, wrong account,
   * a revoked PAT — and minting is not its cure, so this stops and says so
   * rather than spinning.)
   *
   * Called on every repair tick, so it is responsible for its own rate:
   * at most one attempt in flight, and an escalating gap between attempts
   * that settles at CRED_REPAIR_MAX_BACKOFF_MS. It does not give up, matching
   * the daemon's own indefinite poll — a signed-in user whose stack comes up
   * late should end up connected, not permanently broken with a log line
   * explaining why. The steady-state cost of the pathological case is one
   * RPC per 30s.
   */
  async maybeRepairDaemonCredentials() {
    if (this._credRepairInFlight) return;
    if (this._credRepairStopped) return;
    if (!this.authStorage) return;
    if (this.credRepairClock.now() < this._credRepairNextAt) return;

    this._credRepairInFlight = true;
    try {
      const outcome = await this.settleCredentials(); // never throws, by contract

      switch (outcome) {
        case daemonCreds.ENSURE_MINTED:
          // Written. The daemon's poll will notice within its interval; the
          // watcher will see the stream leave awaiting_credentials and clear
          // this episode. Keep the attempt schedule armed in case the write
          // turns out not to be enough.
          log.info(
            '[BackendManager] Minted daemon credentials for an idling daemon; ' +
              'waiting for it to pick them up'
          );
          this._credRepairAttempt += 1;
          this._credRepairNextAt = this.credRepairClock.now() + this.credRepairBackoffMs();
          return;

        case daemonCreds.ENSURE_NO_SESSION:
        case daemonCreds.ENSURE_UNAVAILABLE:
          // The daemon is correctly waiting for a human. Stay quiet, and keep
          // checking on the slow schedule rather than every tick — signing in
          // normally restarts the daemon (restartBackendForAuthPrincipalChange)
          // and resets this, but a session that appears any other way should
          // still be picked up without a restart.
          //
          // Deliberately does NOT consume an attempt: a long signed-out spell
          // must not leave a later genuine race with only the long tail of
          // the schedule to work with.
          this._credRepairNextAt = this.credRepairClock.now() + this.credRepairBackoffMs();
          return;

        case daemonCreds.ENSURE_ALREADY_CURRENT:
          log.warn(
            '[BackendManager] Daemon is idling without credentials, but the store already ' +
              'holds a current one for this user — minting again cannot help. Suspect an ' +
              'origin/account mismatch between Electron and the daemon, or a revoked PAT.'
          );
          this._credRepairStopped = true;
          return;

        default:
          // ENSURE_FAILED, or an outcome a future change adds without
          // teaching this switch about it. Treat the unknown as transient:
          // retrying costs one RPC, while wrongly giving up is the bug.
          this._credRepairAttempt += 1;
          this._credRepairNextAt = this.credRepairClock.now() + this.credRepairBackoffMs();
          log.warn(
            `[BackendManager] Could not mint credentials for the idling daemon ` +
              `(outcome: ${outcome}); retrying in ${this._credRepairNextAt - this.credRepairClock.now()}ms`
          );
          return;
      }
    } finally {
      this._credRepairInFlight = false;
    }
  }

  /**
   * Gap before the next repair attempt: the configured escalation, then flat
   * at its last value. Read off an instance field so tests can collapse it.
   */
  credRepairBackoffMs() {
    const schedule = this.credRepairBackoffsMs || BackendManager.CRED_REPAIR_BACKOFFS_MS;
    if (schedule.length === 0) return BackendManager.CRED_REPAIR_MAX_BACKOFF_MS;
    const i = Math.min(this._credRepairAttempt, schedule.length - 1);
    return schedule[i];
  }

  /**
   * Re-arm the repair for a fresh episode.
   *
   * Called on daemon start and whenever the daemon is observed to have left
   * awaiting_credentials. The budget is per-episode by design: the same fault
   * recurring after a successful connect deserves its own attempts, and a
   * lifetime cap would silently disarm the repair for the rest of the app's
   * run.
   */
  resetDaemonCredentialRepair() {
    this._credRepairAttempt = 0;
    this._credRepairNextAt = 0;
    this._credRepairStopped = false;
  }

  /**
   * Whether the daemon currently reports a live stream.
   *
   * Exists because an EVENT alone is not sufficient here. The renderer
   * RELOADS after the post-sign-in daemon restart, and watchDaemonConnection
   * de-duplicates on the stream value — so the "connected" event fires at the
   * outgoing renderer, and the freshly-mounted one that actually needs it
   * never receives anything. Measured: the daemon was listable at
   * 22:20:11.233 but the UI only learned at 22:20:15.289, on the next 5s
   * poll tick, with zero event deliveries in between.
   *
   * A renderer therefore ASKS on mount rather than relying on having been
   * listening at the right moment. The event stays as the fast path for a
   * renderer that is already up; this closes the reload gap.
   */
  isDaemonConnected() {
    const state = this.readDaemonState();
    const stream = state ? state[DAEMON_STATE_STREAM_FIELD] : null;
    return Boolean(stream && stream !== DAEMON_STREAM_AWAITING_CREDENTIALS);
  }

  /**
   * Parse a chunk of the daemon's stdout: surface stream notices immediately,
   * log the rest.
   *
   * Chunks are NOT lines. A pipe delivers whatever has been written when the
   * reader wakes, so a notice can arrive split across two chunks, or share a
   * chunk with several log lines. Buffering the tail until a newline is what
   * makes the prefix match reliable — matching on raw chunks drops any notice
   * unlucky enough to straddle a boundary, which would show up as an
   * occasional, unreproducible return of the slow path.
   */
  consumeDaemonStdout(chunk) {
    this._stdoutTail = (this._stdoutTail || '') + chunk;
    const lines = this._stdoutTail.split('\n');
    // Last element is the partial line (empty when the chunk ended cleanly).
    this._stdoutTail = lines.pop() ?? '';

    for (const line of lines) {
      const trimmed = line.trim();
      if (!trimmed) continue;

      if (trimmed.startsWith(DAEMON_STREAM_NOTICE_PREFIX)) {
        const stream = trimmed.slice(DAEMON_STREAM_NOTICE_PREFIX.length).trim();
        this.handleDaemonStreamNotice(stream);
        continue;
      }

      if (trimmed.startsWith(DAEMON_UPGRADE_NOTICE_PREFIX)) {
        const notice = parseDaemonUpgradeNotice(trimmed.slice(DAEMON_UPGRADE_NOTICE_PREFIX.length).trim());
        if (notice) {
          this.handleDaemonUpgradeNotice(notice);
          continue;
        }
        // Unreadable: log it like any daemon line rather than lose it.
      }

      // Every mode: dev no longer inherits the daemon's stdout fd (see the
      // stdio comment in start()), so this is the only path that surfaces it.
      log.info(`[Daemon]: ${trimmed}`);
    }
  }

  /**
   * Hands every upgrade notice the daemon prints to `onNotice`, the app's
   * updater (main.js). The daemon prints one per distinct request, so each
   * call is news; the updater still joins a check or download in flight.
   */
  onDaemonUpgradeNotice(onNotice) {
    this._onDaemonUpgradeNotice = onNotice;
  }

  /**
   * The platform asked the daemon to upgrade (daemon-contract.js
   * DAEMON_UPGRADE_NOTICE_PREFIX). The daemon keeps serving; this app's
   * updater is what upgrades it, so the notice goes there. Logged whether or
   * not anything listens, so the request is on record.
   */
  handleDaemonUpgradeNotice(notice) {
    log.info('[BackendManager] Daemon reports the platform asked for an upgrade', notice);
    if (!this._onDaemonUpgradeNotice) return;
    try {
      this._onDaemonUpgradeNotice(notice);
    } catch (error) {
      log.error('[BackendManager] Upgrade notice handler failed:', error);
    }
  }

  /**
   * A stream transition the daemon announced on stdout.
   *
   * Routed through the SAME callback and the same dedupe as the file watcher,
   * so the push path and the poll path cannot disagree or double-fire: whichever
   * observes a given connection first reports it, and the other sees the
   * identity unchanged and stays quiet.
   *
   * Deliberately does NOT synthesise a daemon for the renderer. Registration
   * (which makes the daemon listable via ListDaemons) and the connect notice
   * were measured 1.1s apart on prod, so the notice is a REFETCH TRIGGER, not
   * data — same contract the IPC event has always had.
   */
  handleDaemonStreamNotice(stream) {
    if (!stream || stream === DAEMON_STREAM_AWAITING_CREDENTIALS) return;
    if (!this._onDaemonConnected) return;

    // Build the SAME identity the file watcher builds, by reading the record
    // the daemon wrote immediately before printing this notice.
    //
    // The two paths must produce comparable strings or they do not dedupe
    // against each other, and every connection is announced twice — once by
    // whichever path is faster and again by the other. That is not harmful
    // (the renderer treats the event as a refetch trigger, and React Query
    // coalesces), but it doubles the RPCs and makes the logs lie about what
    // happened.
    //
    // If the record is not readable yet — the notice can win the race against
    // the rename — fall back to a process-keyed identity. That degrades to at
    // most one duplicate for that connection, never to a missed one.
    const state = this.readDaemonState();
    const identity =
      state && state[DAEMON_STATE_STREAM_FIELD] === stream
        ? `${stream}|${state[DAEMON_STATE_CONNECTED_AT_FIELD] || ''}|${
            state[DAEMON_STATE_PID_FIELD] || ''
          }`
        : `${stream}||${this.process ? this.process.pid : ''}`;
    if (identity === this._lastStreamIdentity) return;
    this._lastStreamIdentity = identity;

    log.info('[BackendManager] Daemon announced stream on stdout; notifying renderer', {
      atMs: Date.now(),
      stream,
    });
    this._onDaemonConnected(stream);
  }

  stopWatchingDaemonConnection() {
    if (this._daemonStateWatchPath) {
      fs.unwatchFile(this._daemonStateWatchPath);
      this._daemonStateWatchPath = null;
    }
    this.stopDaemonCredentialRepairLoop();
  }

  /**
   * Resolve dev-mode binary path and instanceId. Idempotent.
   *
   * Two modes:
   *   1. RELIANT_BACKEND_BIN env var set → use that absolute path directly.
   *      The full path already tells each cloud-dev / worktree instance
   *      apart in ps, without symlinks.
   *   2. Unset → fall back to ./dist/reliant + a per-worktree symlink named
   *      reliant-{instanceId} (legacy production-Electron behavior).
   */
  resolveDevBinary() {
    if (!this.isDevelopment || this.devBinaryPath) {
      return;
    }

    const envBin = process.env.RELIANT_BACKEND_BIN;
    if (envBin) {
      this.devBinaryPath = envBin;
      // Derive instanceId from the binary's enclosing dev state dir.
      // e.g. /…/control-plane/.cloud-dev-feat-foo/bin/reliant → .cloud-dev-feat-foo
      this.instanceId = path.basename(path.dirname(path.dirname(envBin)));
      return;
    }

    const binaryName = process.platform === 'win32' ? 'reliant.exe' : 'reliant';
    this.devBinaryPath = path.join(__dirname, '../../dist', binaryName);

    const projectRoot = path.join(__dirname, '../..');
    const worktreeMatch = projectRoot.match(/\.reliant\/worktrees\/([^/]+)/);
    this.instanceId = worktreeMatch ? worktreeMatch[1] : path.basename(projectRoot);
  }

  /**
   * At launch, stop the daemon an earlier run of this app left behind: a crash,
   * a force-quit, a failed update. It holds the data directory's lock, so ours
   * could not start beside it.
   *
   * Only the daemon named by OUR data directory's runtime record is looked at,
   * and it is stopped only on proof that this app started it and that run is
   * gone (daemon-ownership.js). This used to scan the machine for `reliant
   * daemon` and stop any whose parent was pid 1, which is every daemon run as a
   * system service: opening the app stopped them, and all work on them.
   */
  async cleanupLeftoverDaemon() {
    try {
      const dataDir = this.daemonDataDir();
      const statePath = path.join(dataDir, 'daemon-state.json');
      if (!fs.existsSync(statePath)) {
        return;
      }

      // Through the instance check: a record at our path that names another
      // instance is not evidence about our daemon, and its pid is not ours.
      // `daemon.lock` is never touched: unlinking it under a live daemon hands
      // the next one a fresh inode to lock.
      const state = this.readDaemonState();
      if (!state || !Number.isInteger(state.pid) || state.pid <= 0) {
        log.debug('[BackendManager] Removing a runtime record that is not ours to read');
        fs.unlinkSync(statePath);
        return;
      }

      const { leftover, exited, startedAt, reason } = daemonOwnership.classifyDaemon(
        { dataDir, pid: state.pid, state, isDevelopment: this.isDevelopment },
        this.processes
      );
      if (!leftover && !exited) {
        // The record stays too: it is how that daemon's own app sees it is ready.
        log.info(`[BackendManager] Leaving daemon PID ${state.pid} running (${reason})`);
        return;
      }
      if (leftover) {
        log.warn(`[BackendManager] Stopping leftover daemon PID ${state.pid} (${reason})`);
        try {
          this.processes.terminate(state.pid);
        } catch (error) {
          if (error.code !== 'ESRCH') throw error;
        }
        await daemonOwnership.waitForDaemonExit(state.pid, startedAt, this.processes, this.startupTimeout);
      }
      fs.rmSync(statePath, { force: true });
      daemonOwnership.forgetDaemon(dataDir, state.pid);
    } catch (error) {
      // Do not spawn over a daemon that may still hold the data-directory lock.
      // start() leaves the cold-start check armed so the caller can retry.
      log.error('[BackendManager] Leftover daemon cleanup failed:', error.message);
      throw error;
    }
  }

  getBinaryPath() {

    if (this.isDevelopment) {
      this.resolveDevBinary();
      const devBinaryPath = this.devBinaryPath;
      log.info('[BackendManager] Development mode - using binary:', devBinaryPath);

      if (!fs.existsSync(devBinaryPath)) {
        log.error('[BackendManager] ERROR: Development binary not found at:', devBinaryPath);
        const hint = process.env.RELIANT_BACKEND_BIN
          ? `RELIANT_BACKEND_BIN=${devBinaryPath} does not exist. Ensure cloud-dev / dev-up has built it.`
          : `Run 'npm run build:backend' first, or export RELIANT_BACKEND_BIN to point at a prebuilt binary.`;
        throw new Error(`Development backend binary not found: ${devBinaryPath}. ${hint}`);
      }

      // When the caller supplied an explicit binary path (cloud-dev / dev-up),
      // use it directly. The full path is unique per worktree, so it
      // needs no per-instance symlink to be told apart in ps.
      if (process.env.RELIANT_BACKEND_BIN) {
        log.info('[BackendManager] Using RELIANT_BACKEND_BIN; skipping symlink. Instance ID:', this.instanceId);
        return {
          command: devBinaryPath,
          args: this.buildDaemonArgs()
        };
      }

      // Legacy fallback: create a symlink with a unique name (reliant-{instanceId})
      // so multiple worktrees sharing the same dist/ stay distinguishable in ps.
      const binaryName = process.platform === 'win32' ? 'reliant.exe' : 'reliant';
      const uniqueBinaryName = process.platform === 'win32'
        ? `reliant-${this.instanceId}.exe`
        : `reliant-${this.instanceId}`;
      const symlinkPath = path.join(__dirname, '../../dist', uniqueBinaryName);

      try {
        if (fs.existsSync(symlinkPath)) {
          const existingTarget = fs.readlinkSync(symlinkPath);
          if (existingTarget !== devBinaryPath && existingTarget !== binaryName) {
            fs.unlinkSync(symlinkPath);
            fs.symlinkSync(binaryName, symlinkPath);
          }
        } else {
          fs.symlinkSync(binaryName, symlinkPath);
        }
        log.info(`[BackendManager] Using unique binary name: ${uniqueBinaryName}`);
      } catch (error) {
        // If symlink fails (e.g., Windows without admin), fall back to original binary
        log.warn(`[BackendManager] Could not create symlink, using original binary: ${error.message}`);
        return {
          command: devBinaryPath,
          args: this.buildDaemonArgs()
        };
      }

      log.info('[BackendManager] Starting daemon with command:', symlinkPath);
      log.info('[BackendManager] Instance ID:', this.instanceId);

      return {
        command: symlinkPath,
        args: this.buildDaemonArgs()
      };
    } else {
      // In production, use embedded binary
      const platform = process.platform;
      const arch = process.arch;

      // Map Node.js arch names to Go arch names
      const archMap = {
        'x64': 'amd64',
        'arm64': 'arm64',
        'ia32': '386'
      };

      const goArch = archMap[arch] || arch;
      const binaryName = platform === 'win32' ? 'reliant-backend.exe' : 'reliant-backend';

      // Use platform-specific binary paths
      if (platform === 'darwin') {
        // macOS: use architecture-specific binary (x64 or arm64)
        const macArch = arch === 'x64' ? 'x64' : 'arm64';
        const binaryPath = path.join(process.resourcesPath, 'server', `mac-${macArch}`, binaryName);

        log.info(`[BackendManager] Looking for macOS ${macArch} backend at: ${binaryPath}`);

        if (!fs.existsSync(binaryPath)) {
          throw new Error(`macOS ${macArch} backend binary not found: ${binaryPath}. Ensure the binary was built for ${macArch}.`);
        }

        // Ensure binary is executable on Unix systems
        try {
          fs.chmodSync(binaryPath, '755');
        } catch (error) {
          log.warn('Could not set binary permissions:', error.message);
        }

        return {
          command: binaryPath,
          args: this.buildDaemonArgs()
        };
      } else if (platform === 'win32') {
        // Windows: use win32-amd64 or win32-arm64 based on architecture
        const platformDir = arch === 'arm64' ? 'win32-arm64' : 'win32-amd64';
        const binaryPath = path.join(process.resourcesPath, 'server', platformDir, binaryName);

        log.info(`[BackendManager] Looking for Windows backend at: ${binaryPath}`);

        if (!fs.existsSync(binaryPath)) {
          throw new Error(`Windows backend binary not found: ${binaryPath}. Ensure the binary was built for platform ${platform}-${goArch}`);
        }

        return {
          command: binaryPath,
          args: this.buildDaemonArgs()
        };
      } else if (platform === 'linux') {
        // Linux: use linux-amd64 or linux-arm64 based on architecture
        const platformDir = arch === 'arm64' ? 'linux-arm64' : 'linux-amd64';
        const binaryPath = path.join(process.resourcesPath, 'server', platformDir, binaryName);

        log.info(`[BackendManager] Looking for Linux backend at: ${binaryPath}`);

        if (!fs.existsSync(binaryPath)) {
          throw new Error(`Linux backend binary not found: ${binaryPath}. Ensure the binary was built for platform ${platform}-${goArch}`);
        }

        // Ensure binary is executable on Unix systems
        try {
          fs.chmodSync(binaryPath, '755');
        } catch (error) {
          log.warn('Could not set binary permissions:', error.message);
        }

        return {
          command: binaryPath,
          args: this.buildDaemonArgs()
        };
      } else {
        throw new Error(`Unsupported platform: ${platform}`);
      }
    }
  }

  /**
   * The daemon's port, as soon as the renderer may have it: once this start's
   * credentials have settled, NOT once the daemon is connected.
   *
   * The renderer holds everything back, its loading screen included, until it
   * has this (preload.js injectReliantConfig). It never dials the daemon: every
   * RPC goes to the hosted API, which reaches the daemon over the gateway stream,
   * and a machine that is not connected yet is a state the UI already shows and
   * leaves on the `daemon-connected` event. Waiting for waitForReady() here
   * therefore cost every cold start the daemon's whole connect time.
   *
   * What it does wait for is ensureDaemonCreds(): that may refresh the stored
   * session, and a renderer that started from the same session meanwhile would
   * replay the refresh token it consumed.
   *
   * A daemon an earlier run left behind can take its whole drain to stop, and
   * the renderer does not wait for that either: see releaseRenderer.
   *
   * It has no timeout of its own: one would hand the port out in the middle of
   * that refresh. start() bounds each of its steps instead, and a start that
   * fails answers too, with the port it had chosen (null if it got none).
   * Never rejects.
   */
  waitForPort() {
    if (this.announcedPort) return Promise.resolve(this.announcedPort);
    return new Promise((resolve) => this.portWaiters.push(resolve));
  }

  announcePort(port) {
    this.announcedPort = port;
    for (const resolve of this.portWaiters.splice(0)) resolve(port);
  }

  /**
   * Let the renderer load before this start has a daemon to show for it. The
   * port is a stand-in, one nothing listens on now: start() chooses the
   * daemon's own once any leftover is gone, and announces it if it differs.
   */
  async releaseRenderer(attempt) {
    if (this.announcedPort || process.env.RELIANT_EXTERNAL_BACKEND) return;
    try {
      const port = await this.choosePort();
      if (!attempt.cancelled) this.announcePort(port);
    } catch (error) {
      log.warn('[BackendManager] No port to give the renderer yet:', error.message);
    }
  }

  /** A port for the daemon (or the one the dev script set). */
  async choosePort() {
    if (process.env.TOOLS_DAEMON_PORT) {
      const port = parseInt(process.env.TOOLS_DAEMON_PORT, 10);
      log.info(`[BackendManager] Using TOOLS_DAEMON_PORT from environment: ${port}`);
      return port;
    }
    const findFreePort = require('find-free-port');
    const [port] = await findFreePort(9190, 9290);
    log.info(`[BackendManager] ✓ Daemon port found: ${port}`);
    return port;
  }

  /**
   * Wait for the daemon to become ready. Resolves `true` once the gateway
   * stream is connected. Resolves `false` (does NOT reject) as soon as the
   * daemon reports it is idling under --non-interactive with no
   * credentials (isAwaitingCredentials()) — that is the expected steady
   * state until the user signs in, not a failure, and the Go daemon sits in
   * it indefinitely rather than exiting. Rejecting on a timeout here would
   * misclassify "waiting for sign-in" as "crashed": every caller of this
   * method either shows an error dialog or (in the child-process exit
   * handler's case) feeds handleCrash's 5-attempt restart loop, respawning
   * — and, pre-fix, browser-tab-opening — every attempt. Resolving `false`
   * promptly instead lets callers hand the port to the renderer (which
   * already shows the login page independent of daemon readiness) and stay
   * quiet, with no dialog and no restart loop, until sign-in triggers
   * restartBackendForAuthPrincipalChange.
   *
   * A genuine startup failure (never wrote a record, disconnected, wrong
   * pid — anything NOT "awaiting credentials") still rejects on timeout,
   * preserving the existing crash-detection contract callers rely on.
   *
   * `attempt` is the start that is waiting: once it is cancelled, the daemon it
   * waited for is no longer the one in `this.process`.
   */
  async waitForReady(timeout = null, attempt = null) {
    const actualTimeout = timeout || this.startupTimeout;

    return new Promise((resolve, reject) => {
      const startTime = Date.now();

      const checkReady = async () => {
        if (attempt?.cancelled) {
          reject(new StartCancelledError());
          return;
        }
        // Signed out while the daemon was connecting. It is left running (see
        // shouldRestartBackendForAuthChange), but its record is the previous
        // account's, which nothing here reads any more. Not a failed start.
        if (attempt && this.daemonDataDir() !== attempt.dataDir) {
          resolve(false);
          return;
        }

        // The daemon doesn't expose a local HTTP health endpoint; readiness is
        // read out of the runtime record it publishes. See checkHealth().
        try {
          const isReady = await this.checkHealth();
          if (isReady) {
            log.info(`[BackendManager] Daemon ready after ${Date.now() - startTime}ms`);
            resolve(true);
            return;
          }
        } catch (error) {
          // Daemon not ready yet, continue polling
        }

        // Waiting for the user to sign in is not a timeout condition —
        // settle immediately rather than either rejecting or blocking the
        // caller for the full startup timeout.
        if (this.isAwaitingCredentials()) {
          // Settle, do not repair. A credential-less daemon may well be a
          // repairable fault rather than a steady state — see
          // maybeRepairDaemonCredentials — but the repair does NOT belong on
          // this promise. This is a one-shot startup gate with a deadline,
          // and the window it would have to cover (control-plane finishing
          // its own boot) is open-ended. Trying to repair from here means
          // picking a timeout, and any timeout picked here is wrong: too
          // short and it reproduces the original bug, too long and every
          // genuinely-signed-out launch blocks the caller for it.
          //
          // So this resolves promptly either way and the reconciler, which
          // has no deadline to honour, owns the repair.
          log.info('[BackendManager] Daemon awaiting credentials — not ready, but not a crash');
          resolve(false);
          return;
        }

        // Refused is settled too: waiting longer cannot make the credential
        // valid. The daemon is left running, because it connects by itself if
        // the refusal was the gateway's mistake, and the window says what to do.
        if (this.isSignInRefused()) {
          log.warn('[BackendManager] Daemon sign-in refused — not ready, but not a crash');
          resolve(false);
          return;
        }

        // Check if we've exceeded timeout
        if (Date.now() - startTime > actualTimeout) {
          reject(new Error(
            `Daemon failed to become ready within ${actualTimeout}ms — ${this.describeDaemonState()}`
          ));
          return;
        }

        // Schedule next check - poll faster for quicker startup
        setTimeout(checkReady, 50);
      };

      // Start checking
      checkReady();
    });
  }

  /**
   * Check whether the spawned daemon is ready to serve tool calls.
   *
   * In dial-out mode the daemon binds no local port, so there is nothing to
   * probe over HTTP. It publishes its liveness in <data-dir>/daemon-state.json
   * instead (internal/toolexec/daemonstate), and two things must hold there:
   *
   *   1. the record's `pid` is OUR child — a record left behind by an earlier
   *      run must never read as this process being up; and
   *   2. the gateway stream is established (`connected`), the only state in
   *      which the daemon can actually serve a tool call.
   *
   * (2) is what a bare process-and-PID-file check could never give. The record
   * exists from startup onward carrying `stream: "connecting"`, so treating its
   * mere presence as readiness reports a daemon still stuck in registration as
   * ready — the false positive that used to hide a credential-less daemon
   * dropping into its interactive OAuth flow.
   *
   * Server mode is the exception: there the daemon accepts gateway dial-ins
   * rather than making one, so `listening` is its healthy steady state and
   * waiting for `connected` would never return.
   */
  checkHealth() {
    return new Promise((resolve) => {
      // If no process, not healthy
      if (!this.process || this.process.killed) {
        this.lastDaemonState = null;
        resolve(false);
        return;
      }

      const state = this.readDaemonState();
      this.lastDaemonState = state;

      // No record yet, or one belonging to some other (earlier) daemon.
      if (!state || state.pid !== this.process.pid) {
        resolve(false);
        return;
      }

      resolve(
        state.server_mode
          ? state.stream === 'listening' || state.stream === 'connected'
          : state.stream === 'connected'
      );
    });
  }

  /**
   * Is the running daemon idling under --non-interactive with no
   * credentials, per its own runtime record?
   *
   * This is the distinction the whole "make Electron patient" fix hinges
   * on: a daemon in this state is NOT crashed and NOT stuck — it is doing
   * exactly what --non-interactive tells it to do, and will sit here
   * indefinitely until Electron mints a PAT and respawns it after sign-in.
   * Callers (waitForReady, the whenReady startup path, handleCrash) must
   * treat it as distinct from every other non-ready state, which is exactly
   * "still starting up" or "actually broken".
   *
   * Reads the record fresh (like checkHealth) rather than reusing
   * lastDaemonState, since callers poll this independently of checkHealth.
   */
  isAwaitingCredentials() {
    if (!this.process || this.process.killed) {
      return false;
    }
    const state = this.readDaemonState();
    if (!state || state.pid !== this.process.pid) {
      return false;
    }
    return state[DAEMON_STATE_STREAM_FIELD] === DAEMON_STREAM_AWAITING_CREDENTIALS;
  }

  /**
   * Is the gateway refusing our daemon's credential (revoked, most likely)?
   *
   * The daemon keeps retrying, but nothing here gives it another credential:
   * the stored one is this user's and well-formed, so ensureDaemonCreds()
   * reuses it. Signing out drops it, and the next sign-in mints a new one.
   */
  isSignInRefused() {
    if (!this.process || this.process.killed) {
      return false;
    }
    const state = this.readDaemonState();
    if (!state || state.pid !== this.process.pid) {
      return false;
    }
    const count = state[DAEMON_STATE_REJECTED_FIELD]?.[DAEMON_REJECTED_COUNT_FIELD];
    return typeof count === 'number' && count >= DAEMON_REFUSED_AFTER;
  }

  /** Calls `onChange(refused)` whenever isSignInRefused() changes, while the daemon is watched. */
  onSignInRefusedChange(onChange) {
    this._onSignInRefusedChange = onChange;
  }

  reportSignInRefused() {
    const refused = this.isSignInRefused();
    if (refused === this._signInRefused) return;
    this._signInRefused = refused;
    if (refused) log.warn("[BackendManager] The gateway refuses this computer's sign-in; signing out and in again replaces it");
    this._onSignInRefusedChange?.(refused);
  }

  /**
   * One-line account of the last runtime record checkHealth() saw, for the
   * startup-timeout error. "Never wrote a record", "still connecting", and
   * "connected then dropped" are three different failures; the message should
   * name which one happened instead of making the reader go find the file.
   */
  describeDaemonState() {
    const state = this.lastDaemonState;
    if (!state) {
      if (this.lastForeignInstance === DAEMON_INSTANCE_UNKNOWN) {
        return (
          `the runtime record at this path carries no instance stamp, so it ` +
          `cannot be identified as ours ("${this.daemonInstanceSlug()}") — ` +
          `ignored it rather than assuming an unidentified daemon is ours`
        );
      }
      if (this.lastForeignInstance) {
        return (
          `the only runtime record at this path belongs to instance ` +
          `"${this.lastForeignInstance}", not ours ("${this.daemonInstanceSlug()}") — ` +
          `ignored it rather than treating another instance's daemon as ours`
        );
      }
      return 'no runtime record written — the daemon exited or never started';
    }
    if (this.process && state.pid !== this.process.pid) {
      return `runtime record belongs to pid ${state.pid}, not our daemon (pid ${this.process.pid})`;
    }
    const detail = state.stream_detail ? `: ${state.stream_detail}` : '';
    return `gateway stream is "${state.stream || 'unknown'}"${detail}`;
  }

  /**
   * Start the daemon. Resolves with its port.
   *
   * One start runs at a time, and a call while one is in flight joins it: two
   * would spawn two daemons for one data directory, and the first one's failure
   * would kill the second one's child. stop() cancels the one in flight, which
   * then never spawns. Its callers get the outcome of the start that replaced it
   * (restart), or StartCancelledError when none did.
   */
  start() {
    if (this.starting) {
      log.info('[BackendManager] start() called while one is in flight; joining it');
      return this.starting.done;
    }
    const attempt = { cancelled: false, childExited: false };
    attempt.cancellation = new Promise((_, reject) => {
      attempt.cancel = () => {
        attempt.cancelled = true;
        reject(new StartCancelledError());
      };
    });
    attempt.cancellation.catch(() => {}); // it may be cancelled between two steps
    this.starting = attempt;
    attempt.done = this.runStart(attempt).then(
      (port) => {
        if (this.starting === attempt) this.starting = null;
        return port;
      },
      (error) => {
        if (this.starting === attempt) this.starting = null;
        if (attempt.cancelled && this.starting) return this.starting.done;
        if (attempt.cancelled) this.releaseAfterFailure(); // no start will
        throw error;
      }
    );
    return attempt.done;
  }

  /** Call off the start in flight, if any: from here on it spawns nothing. */
  cancelStart() {
    const attempt = this.starting;
    if (!attempt) return;
    log.info('[BackendManager] Cancelling the start in flight');
    this.starting = null;
    attempt.cancel();
  }

  /** stop(), then start(), as one: a start in flight is replaced, not joined. */
  restart() {
    void this.stop();
    if (this.process) this.announcedPort = null; // waiters get the next start's port
    return this.start();
  }

  /**
   * cleanupLeftoverDaemon(), joined when a cancelled start left one running for
   * the same daemon: a second SIGTERM makes a draining daemon exit at once.
   */
  checkForLeftover() {
    const dataDir = this.daemonDataDir();
    if (this.leftoverCheck?.dataDir !== dataDir) {
      const check = { dataDir };
      const over = () => {
        if (this.leftoverCheck === check) this.leftoverCheck = null;
      };
      this.leftoverCheck = check;
      check.done = this.cleanupLeftoverDaemon();
      check.done.then(over, over);
    }
    return this.leftoverCheck.done;
  }

  /** start()'s body. Every wait in it goes through `step`, which ends when the start is cancelled. */
  async runStart(attempt) {
    const step = (work) => Promise.race([work, attempt.cancellation]);
    const startTime = Date.now();
    log.info('[BackendManager] start() called');

    if (this.stopping) {
      log.info('[BackendManager] Daemon is shutting down, waiting...');
      await step(this.stopping);
    }

    // Stop the daemon a crashed earlier run left on our data directory, or ours
    // could not take its lock. Cold start only: on a restart we just watched our
    // own daemon exit, and the check blocks the sign-in path on a `ps`.
    if (!this.hasSweptOrphans) {
      // The renderer does not wait for that daemon to stop, unless this start
      // has credentials to mint: the mint may refresh the stored session (see
      // waitForPort), and writes daemon.json, which that daemon still reads.
      if (this.daemonCredsAreSettled()) await step(this.releaseRenderer(attempt));
      try {
        await step(this.checkForLeftover());
      } catch (error) {
        // The app works without its machine, and nothing else will release it.
        if (!attempt.cancelled) await this.releaseRenderer(attempt);
        throw error;
      }
      this.hasSweptOrphans = true;
    } else {
      log.info('[BackendManager] Skipping the leftover daemon check (already done this session)');
    }

    // Check if external backend is already running (dev mode with Air)
    if (process.env.RELIANT_EXTERNAL_BACKEND) {
      const externalDaemonPort = parseInt(process.env.TOOLS_DAEMON_PORT, 10);
      
      log.info('[BackendManager] Using external backend (Air/dev mode)');
      log.info('[BackendManager] External daemon port:', externalDaemonPort);
      
      this.daemonPort = externalDaemonPort;
      this.isRunning = true;
      this.announcePort(this.daemonPort);
      
      log.info('[BackendManager] ✓ External backend is ready');
      return this.daemonPort;
    }

    log.info('[BackendManager] API URL:', this.apiUrl);
    log.info('[BackendManager] Gateway URL:', this.gatewayUrl || '(auto-derived from API URL)');

    if (this.isRunning) {
      log.info('[BackendManager] Daemon already running on port:', this.daemonPort);
      return this.daemonPort;
    }

    try {
      // Find available port for daemon (or use env var if set by dev script)
      this.daemonPort = await step(this.choosePort());

      // Get binary path
      const binaryPath = this.getBinaryPath();
      const dataDir = this.daemonDataDir(); // the one in its --data-dir
      attempt.dataDir = dataDir;
      const backendEnv = this.buildDaemonEnv();

      // Spawn daemon process.
      //
      // Pipe ALL THREE in every mode. stdout is read unconditionally below —
      // it carries the stream notice, which is the push path that reports
      // readiness without waiting on the 250ms stat poll. `inherit` makes Node
      // set child.stdout/child.stderr to null, so inheriting in dev threw
      // "Cannot read properties of null (reading 'on')" immediately after
      // spawn: the daemon was already running, but the error aborted start()
      // before the readiness wiring, orphaning it and surfacing 30s later as
      // "Daemon failed to become ready — no runtime record written".
      //
      // Dev used to rely on the inherited fd to show daemon output. It no
      // longer can, so consumeDaemonStdout and the stderr handler log in every
      // mode instead — same output, one path, and it lands in the forge log.
      //
      // CRITICAL: stdin (index 0) must stay piped so the daemon can detect when
      // the parent process dies (Suicide Pact pattern).
      const stdio = ['pipe', 'pipe', 'pipe'];

      log.info('[BackendManager] Spawning daemon:', binaryPath.command, binaryPath.args.join(' '));

      // Pre-flight: make sure ~/.reliant/daemon.json has a valid PAT for the
      // current --server origin. The daemon's own interactive registration
      // flow is broken under Electron (no TTY); we mint the PAT here so the
      // daemon finds existing creds and skips registration. Never throws —
      // every failure path inside ensureDaemonCreds is logged and swallowed.
      //
      // Swallowing is right HERE (a mint failure must not stop the app from
      // starting) but it is not sufficient: this attempt can lose a race with
      // control-plane's own boot, and on a cold `forge up` it reliably does.
      // maybeRepairDaemonCredentials retries for as long as the daemon idles
      // without credentials. Re-arm it so each start gets its own episode.
      this.resetDaemonCredentialRepair();
      await step(this.credentialsWithin(this.startupTimeout));
      if (attempt.cancelled) throw new StartCancelledError();

      // From here the renderer can load: see waitForPort.
      this.announcePort(this.daemonPort);

      const child = spawn(binaryPath.command, binaryPath.args, {
        cwd: process.cwd(),
        stdio: stdio,
        env: backendEnv,
        windowsHide: true  // Prevent console window from appearing on Windows
      });
      this.process = child;

      const daemonPid = child.pid;
      log.info('[BackendManager] Daemon process started with PID:', daemonPid);

      // The proof a later launch needs to stop this daemon if we crash. Without
      // it that daemon is left running, never the reverse.
      if (daemonPid) {
        daemonOwnership.recordSpawnedDaemon(dataDir, daemonPid, this.processes).catch((error) => {
          log.warn('[BackendManager] Could not record the daemon as ours:', error.message);
        });
      }

      // CRITICAL: Keep stdin stream alive for the "Suicide Pact" pattern to work correctly.
      // The Go backend monitors stdin for EOF to detect when the parent process dies.
      // If we don't keep this stream alive, Node.js may auto-close it, causing premature shutdown.
      if (child.stdin) {
        // Prevent errors from crashing the process
        child.stdin.on('error', (err) => {
          log.debug('[BackendManager] stdin stream error (expected on shutdown):', err.message);
        });
        // Keep the stream referenced to prevent garbage collection
        this.stdinStream = child.stdin;
      }

      // Read the daemon's stdout in EVERY mode.
      //
      // This used to be production-only, purely to avoid duplicating log lines
      // in dev. It now also carries the stream notice (see
      // consumeDaemonStdout), which is the push path that tells us the daemon
      // is up without waiting on the 250ms stat poll — and dev is where the
      // sign-in restart is exercised most, so skipping it there would leave the
      // fast path untested by everyday use.
      child.stdout.on('data', (data) => {
        this.consumeDaemonStdout(data.toString());
      });

      child.stderr.on('data', (data) => {
        const output = data.toString().trim();
        // Every mode, same reason as stdout: dev no longer inherits this fd.
        if (output) {
          log.error(`[Daemon Error]: ${output}`);
        }
      });

      child.on('error', (error) => {
        log.error('Failed to start daemon process:', error);
        this.isRunning = false;
      });

      child.on('exit', (code, signal) => {
        log.info(`[BackendManager] Daemon process exited (code: ${code}, signal: ${signal})`);
        daemonOwnership.forgetDaemon(dataDir, daemonPid);
        attempt.childExited = true;
        // An exit can be reported after the next daemon was started: that one
        // is not this one's to clear or restart.
        if (this.process && this.process !== child) return;
        this.isRunning = false;
        this.process = null;

        // Auto-restart on crash if not intentionally shutting down
        if (!this.stoppedOnPurpose.has(child) && !this.isShuttingDown && !this.intentionalShutdown && code !== 0) {
          log.error('Daemon crashed unexpectedly, attempting restart...');
          // Look again before the restart: a daemon that died badly leaves its
          // runtime record behind, and the check clears it.
          this.hasSweptOrphans = false;
          this.handleCrash();
        } else if (code === 0) {
          // Reset restart attempts on clean exit
          this.restartAttempts = 0;
        }
      });

      // Wait for daemon to be ready. Resolves `false` (does not throw) when
      // the daemon is legitimately idling under --non-interactive with no
      // credentials — the process is alive and spawned successfully, it is
      // just not yet able to serve tool calls. isRunning tracks "the daemon
      // process exists and did not crash"; isReady()/checkHealth() is the
      // separate, correct place to ask "can it serve a tool call right now".
      const readyStart = Date.now();
      const ready = await step(this.waitForReady(null, attempt));
      if (ready) {
        log.info(`[BackendManager] ✓ Daemon ready in ${Date.now() - readyStart}ms`);
      } else {
        log.info(`[BackendManager] Daemon spawned but has no valid credentials (not yet ready) after ${Date.now() - readyStart}ms`);
      }

      this.isRunning = true;

      log.info(`[BackendManager] ✓✓✓ Total daemon startup: ${Date.now() - startTime}ms`);
      return this.daemonPort;

    } catch (error) {
      // stop() deals with the daemon, and this.process may be the next start's.
      if (attempt.cancelled) throw error;
      log.error('[BackendManager] Failed to start daemon:', error);
      log.error('[BackendManager] Error stack:', error.stack);
      await this.cleanup();
      throw error;
    }
  }

  /**
   * Pre-spawn check: ensure ~/.reliant/daemon.json has a PAT entry for the
   * current `--server` origin. Delegates to daemon-creds.js — the seam stays
   * here so callers can mock at the BackendManager boundary and the
   * orchestration body stays unit-testable in isolation.
   *
   * Failure-mode contract (owned by daemon-creds): NEVER throws.
   */
  async ensureDaemonCreds() {
    return daemonCreds.ensureDaemonPATForOrigin({
      authStorage: this.authStorage,
      // daemon.json is keyed by the daemon's --server origin...
      apiUrl: this.apiUrl,
      // ...but the credential is minted by reliant.v1.TokenService, which only
      // reliant's api-server serves. In cloud-dev --server is platform-api,
      // which does not; in a packaged build the two are the same host.
      mintApiUrl: this.rendererApiUrl || this.apiUrl,
      gatewayUrl: this.gatewayUrl || process.env.RELIANT_GATEWAY_URL || '',
      // GoTrue provider for the pre-mint session refresh. Same precedence
      // family as the rest of the config: the daemon-side names
      // (RELIANT_AUTH_*, what `reliant daemon start` itself reads for its
      // OAuth flow) win over the renderer-side VITE_SUPABASE_* pair; both
      // come from the closed deploy config (dev-electron Taskfile env /
      // packaged build-config.js — loadEnvironment() has already projected
      // those into process.env by the time start() runs). When neither is
      // set (OSS build, no hosted config) the refresh is disabled and the
      // mint uses the stored token as before.
      authUrl: process.env.RELIANT_AUTH_URL || process.env.VITE_SUPABASE_URL || '',
      authAnonKey: process.env.RELIANT_AUTH_KEY || process.env.VITE_SUPABASE_ANON_KEY || '',
      refreshExclusively: (refresh) => this.refreshBeforeRenderer(refresh),
      logger: log,
    });
  }

  /**
   * ensureDaemonCreds(), after any run still going. A start that was cancelled
   * in the middle of one leaves it running, and two at once would both refresh
   * the stored session with the one refresh token.
   */
  settleCredentials() {
    const run = Promise.resolve(this.credentialRun).catch(() => {}).then(() => this.ensureDaemonCreds());
    this.credentialRun = run;
    const over = () => {
      if (this.credentialRun === run) this.credentialRun = null;
    };
    run.then(over, over);
    return run;
  }

  /** settleCredentials() for a start, which must end: its caller offers to try again. */
  async credentialsWithin(timeoutMs) {
    let timer;
    const late = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new CredentialsStillSettlingError(timeoutMs)), timeoutMs);
    });
    try {
      return await Promise.race([this.settleCredentials(), late]);
    } finally {
      clearTimeout(timer);
    }
  }

  /**
   * The renderer is about to read the stored session (`auth:load`).
   *
   * A refresh token works once, so only one side may refresh: this process
   * until the renderer has read the session, the renderer from then on. Holding
   * back the port does not ensure it, because the renderer stops waiting for one
   * after 25 seconds, and because a start can come after it loaded (Try Again,
   * a sign-in). So this waits for a refresh in flight, whose result the renderer
   * then reads, and allows none after it. A mint that needed one fails, and
   * maybeRepairDaemonCredentials retries it with the session the renderer saved.
   */
  async handSessionToRenderer() {
    this.rendererHasSession = true;
    await this.sessionRefresh?.catch(() => {});
  }

  /** Runs `refresh`, which stores its result, unless the renderer has the session. */
  async refreshBeforeRenderer(refresh) {
    if (this.rendererHasSession) throw new Error('the app window has this session and refreshes it');
    const run = refresh();
    this.sessionRefresh = run;
    try {
      return await run;
    } finally {
      this.sessionRefresh = null;
    }
  }

  /** Whether ensureDaemonCreds() has nothing to mint, refresh or remove. */
  daemonCredsAreSettled() {
    return daemonCreds.daemonPATIsSettled({ authStorage: this.authStorage, apiUrl: this.apiUrl, logger: log });
  }

  async cleanup() {
    // Clean up stdin stream reference
    if (this.stdinStream) {
      this.stdinStream = null;
    }
    if (this.process && !this.process.killed) {
      try {
        this.process.kill('SIGKILL');
      } catch (e) {
        log.error('Error killing process:', e);
      }
    }
    this.process = null;
    this.isRunning = false;
    this.releaseAfterFailure();
  }

  /**
   * A start that failed still releases the renderer: the app works without its
   * machine. One that gave up on its credentials does so once they settle.
   */
  releaseAfterFailure() {
    const port = this.daemonPort ?? this.announcedPort;
    this.daemonPort = null;
    if (!this.credentialRun) {
      this.announcePort(port);
      return;
    }
    const release = () => {
      if (!this.starting && !this.announcedPort) this.announcePort(port);
    };
    this.credentialRun.then(release, release);
  }

  async handleCrash() {
    // One failed restart is reported twice: by its start() and by its child's exit.
    if (this.crashTimer) return;
    if (this.restartAttempts >= this.maxRestartAttempts) {
      log.error(`[BackendManager] Max restart attempts (${this.maxRestartAttempts}) reached, giving up`);
      // Emit an event or notify the main window about the failure
      return;
    }

    this.restartAttempts++;
    const delay = Math.min(this.restartDelay * this.restartAttempts, 10000); // Max 10 seconds delay

    log.info(`[BackendManager] Restart attempt ${this.restartAttempts}/${this.maxRestartAttempts} in ${delay}ms...`);

    this.crashTimer = setTimeout(async () => {
      this.crashTimer = null;
      try {
        // A start whose daemon died is still waiting for it: replace that one.
        if (this.starting?.childExited) this.cancelStart();
        await this.start();
        log.info('[BackendManager] Daemon restarted successfully');
        // Reset attempts after successful restart
        this.restartAttempts = 0;
      } catch (error) {
        if (error instanceof StartCancelledError) return;
        log.error('[BackendManager] Failed to restart daemon:', error);
        // Will retry if attempts remaining
        this.handleCrash();
      }
    }, delay);
  }

  async stop() {
    // Skip stopping if using external backend
    if (process.env.RELIANT_EXTERNAL_BACKEND) {
      log.info('[BackendManager] External backend - skipping stop (managed externally)');
      this.isRunning = false;
      return;
    }

    // Nothing starts a daemon from here until start() is called again.
    clearTimeout(this.crashTimer);
    this.crashTimer = null;
    this.cancelStart();

    if (this.stopping) return this.stopping;
    if (!this.process) return;

    this.stopping = this.stopChild(this.process).finally(() => {
      this.stopping = null;
    });
    return this.stopping;
  }

  /** SIGTERM `child`, and SIGKILL it after shutdownTimeout. Resolves once it is gone. */
  stopChild(child) {
    this.stoppedOnPurpose.add(child);
    this.intentionalShutdown = true; // Mark as intentional shutdown
    this.isShuttingDown = true;
    log.info('[BackendManager] Stopping daemon gracefully...');

    return new Promise((resolve) => {
      let cleanupDone = false;

      const cleanup = () => {
        if (cleanupDone) return;
        cleanupDone = true;

        this.process = null;
        this.isRunning = false;
        this.daemonPort = null;
        this.isShuttingDown = false;
        this.intentionalShutdown = false; // Reset for next start
        resolve();
      };

      // Signal delivery is not exit confirmation, even for SIGKILL. If delivery
      // fails, keep the stop pending too: a replacement cannot safely take the
      // daemon's instance lock until this child actually exits.
      const forceKillTimeout = setTimeout(() => {
        log.warn('[BackendManager] Force killing daemon after timeout');
        try {
          if (!child.kill('SIGKILL')) {
            log.error('Failed to send SIGKILL; waiting for daemon exit');
          }
        } catch (e) {
          log.error('Error force killing; waiting for daemon exit:', e);
        }
      }, this.shutdownTimeout);

      // Listen for exit
      child.once('exit', (code, signal) => {
        log.info(`[BackendManager] Daemon exited gracefully (code: ${code}, signal: ${signal})`);
        clearTimeout(forceKillTimeout);
        cleanup();
      });

      // Try graceful shutdown with SIGTERM. A failed signal still needs the
      // forced-kill deadline and exit confirmation, not a successful stop.
      try {
        if (!child.kill('SIGTERM')) {
          log.error('Failed to send SIGTERM; waiting for daemon exit or forced kill');
        }
      } catch (error) {
        log.error('Error sending SIGTERM; waiting for daemon exit or forced kill:', error);
      }
    });
  }

  /**
   * Logout cleanup: drop one account's daemon.json entry at the current
   * --server origin, clearing the PAT and owner sub so the next login mints
   * fresh credentials. Logout may precede a user switch, so the prior user's
   * credential must not be left behind to be reused.
   *
   * WHICH account: the caller's `sub` when it knows one (auth:clear reads it
   * before it clears the session). Without one this falls through to the
   * store's own default resolution, which is Go's logout semantics ("an empty
   * sub deletes whatever the origin resolves to by default"): the account a
   * credential was last written for. A second account on the same origin keeps
   * its entry, which is the point of keying by account.
   *
   * The daemon's stable id is not cleared here because it is no longer in this
   * file — it lives in the instance's data dir and belongs to the daemon.
   *
   * Best-effort: swallows errors so it never blocks the logout path.
   *
   * @param {string} [sub] the account to clear, when the caller knows it
   * @returns {boolean} true if an entry was removed.
   */
  clearDaemonCredsForOrigin(sub) {
    try {
      const removed = daemonCreds.deleteEntry({
        apiUrl: this.apiUrl,
        sub: sub || this.authStorage?.loadStoredAuth?.()?.user?.id || '',
        logger: log,
      });
      if (removed) {
        log.info('[BackendManager] Cleared daemon.json entry for origin on logout:', this.apiUrl);
      }
      return removed;
    } catch (e) {
      log.warn('[BackendManager] Failed to clear daemon.json entry on logout:', e?.message || e);
      return false;
    }
  }

  getPort() {
    return this.daemonPort;
  }

  getStatus() {
    return {
      isRunning: this.isRunning,
      daemonPort: this.daemonPort,
      apiUrl: this.apiUrl,
      rendererApiUrl: this.rendererApiUrl,
      gatewayUrl: this.gatewayUrl,
      controlPlaneUrl: this.controlPlaneUrl,
      isShuttingDown: this.isShuttingDown,
    };
  }

  async isReady() {
    if (!this.isRunning) {
      return false;
    }

    try {
      return await this.checkHealth();
    } catch {
      return false;
    }
  }

  // Emergency cleanup - called on app crash
  emergencyStop() {
    this.cancelStart();
    if (this.process && !this.process.killed) {
      this.stoppedOnPurpose.add(this.process);
      try {
        this.process.kill('SIGKILL');
      } catch (e) {
        // Ignore errors during emergency stop
      }
    }
  }
}

// Cap on re-mint attempts for a credential-less daemon. Three is enough to
// ride out a control-plane cold boot (the observed race lost by ~3s and the
// daemon re-polls every 3s) without spinning for a user who is simply not
// signed in.
// Gap between credential-repair attempts for an idling daemon, escalating
// then flat at the last entry. The first is ~immediate because the common
// case is losing a startup race by a second or two; the tail is long because
// anything still failing after ~30s is not a race and should cost ~nothing to
// keep watching. See maybeRepairDaemonCredentials.
BackendManager.CRED_REPAIR_BACKOFFS_MS = [1_000, 2_000, 4_000, 8_000, 16_000, 30_000];
// Fallback for an empty schedule, so a misconfiguration cannot turn the
// repair into a hot loop against the API.
BackendManager.CRED_REPAIR_MAX_BACKOFF_MS = 30_000;
// How often the repair loop looks at the daemon's state. Only needs to be
// fine enough not to add noticeable latency on top of the backoff above,
// since maybeRepairDaemonCredentials decides for itself whether it is due.
BackendManager.CRED_REPAIR_TICK_MS = 1_000;

BackendManager.StartCancelledError = StartCancelledError;
BackendManager.CredentialsStillSettlingError = CredentialsStillSettlingError;

module.exports = BackendManager;
