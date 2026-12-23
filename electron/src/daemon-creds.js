/**
 * daemon-creds — pure helpers for the Electron "auto-mint daemon PAT"
 * preflight that runs immediately before the daemon binary is spawned.
 *
 * Why this module exists
 * ----------------------
 * The Go daemon, when launched without credentials for its --server origin,
 * falls into an interactive registration flow (Supabase device login +
 * TokenService.CreateToken). That works on a TTY but is broken inside Electron
 * (no stdin, no browser handoff). In Electron we already have a live
 * Supabase session stored via auth-storage, so we can do the mint ourselves
 * (TokenService.CreateToken, kind DAEMON — an `rlat_` access token)
 * and drop a valid daemon.json on disk before the daemon ever starts. The
 * daemon then reads the existing entry for `endpointKey(--server)` and skips
 * its own registration flow entirely.
 *
 * Token freshness
 * ---------------
 * The stored session's access token is a short-lived JWT (~1h). This
 * preflight runs on COLD LAUNCH, typically hours-to-days after the session
 * was last persisted — so the disk token is usually EXPIRED and minting with
 * it verbatim 401s deterministically, dumping the daemon into the broken
 * interactive flow ("No machine connected"). We therefore refresh the
 * session against the GoTrue token endpoint (using the stored refresh_token)
 * before minting: proactively when `expires_at` says the token is stale, and
 * reactively — once — when the mint comes back 401 anyway. The refreshed
 * session is persisted back through authStorage so the renderer inherits the
 * ROTATED refresh token instead of burning the old one twice.
 *
 * Contract with the Go side
 * -------------------------
 * The on-disk format (`~/.reliant/daemon.json`) and the keying scheme
 * (origin = scheme://host[:port], lowercased, path/query/fragment stripped)
 * are owned by `internal/auth/daemon_file.go`. Anything in this module that
 * touches the file MUST match the Go semantics exactly — drift here causes
 * silent split-brain (Electron writes, daemon can't find it).
 *
 * That failure is not hypothetical and not loud. Go's readStore treats any
 * document with no top-level `origins` member as a stale format and returns an
 * EMPTY store, so a mirror still writing the old flat `{[origin]: creds}`
 * shape has every entry silently discarded on the daemon's next read — no
 * error, no warning, just a daemon that behaves as though it was never given a
 * PAT.
 *
 * The store is keyed by (origin, account), not origin alone: two accounts on
 * one machine against one origin used to overwrite each other's PAT. The
 * daemon's stable id is NOT in this file — it moved to a `daemon-id` file in
 * the instance's data directory, because identity is per INSTANCE (origin,
 * account, workspace) while a PAT is per ACCOUNT. That file is the daemon's
 * to write; BackendManager reads only its current instance's id for the
 * renderer's local-folder chooser.
 *
 * No Electron imports
 * -------------------
 * This module deliberately avoids requiring `electron` so it can be loaded
 * under plain `node --test`. The orchestrator in backend-manager.js is the
 * piece that knows about `authStorage`, `apiUrl`, `gatewayUrl`, etc.
 */

const fs = require('fs');
const os = require('os');
const path = require('path');
const https = require('https');
const crypto = require('crypto');

const DAEMON_DIR_NAME = '.reliant';
const DAEMON_FILE_NAME = 'daemon.json';
// reliant.v1.TokenService is the ONE machine-credential surface; a daemon's
// credential is an `rlat_` access token of kind DAEMON (daemon:connect).
const MINT_RPC_PATH = '/reliant.v1.TokenService/CreateToken';
const MINT_TOKEN_KIND = 'TOKEN_KIND_DAEMON';
// Exact shape of an `rlat_` access token — mirror of forge/pkg/accesstoken
// HasFormat (prefix + 32 base62 chars). A mint answering anything else (a
// stale server still issuing a retired family) is a schema mismatch, and
// writing it to daemon.json would hand the daemon a credential the gateway
// refuses on every connect.
const ACCESS_TOKEN_RE = /^rlat_[0-9A-Za-z]{32}$/;

// ─── ensureDaemonPATForOrigin outcomes ──────────────────────────────────────
//
// The function is "best effort and never throws", which used to mean it told
// callers nothing at all. That was fine while its only caller was the
// pre-spawn mint, which has no decision to make: it fires once and spawns the
// daemon regardless.
//
// It is not fine for the credential RECONCILER (BackendManager.
// maybeRepairDaemonCredentials), which must decide whether to try again. The
// distinction it needs is precisely the one an "it didn't work" boolean
// destroys: a mint that FAILED against an API that was not listening yet is
// worth retrying a second later, while a store that is ALREADY CURRENT can be
// retried a thousand times without ever changing, because this function
// short-circuits before the RPC. Inferring the difference from the store's
// mtime cannot work — both cases leave the file untouched.
const ENSURE_MINTED = 'minted';
// A credential for the current user is already on disk; no RPC was made.
// Re-calling cannot change anything.
const ENSURE_ALREADY_CURRENT = 'already-current';
// No stored session. The daemon is correctly waiting for a human to sign in.
const ENSURE_NO_SESSION = 'no-session';
// We are not in a position to mint at all (no auth storage injected, or a
// --server URL that names no origin). Also not retryable.
const ENSURE_UNAVAILABLE = 'unavailable';
// An attempt was made and did not produce a stored credential: the RPC
// failed, the post-401 refresh failed, or the write failed. THIS is the
// retryable one.
const ENSURE_FAILED = 'failed';
// Per-attempt timeout. mintDaemonPAT retries transient failures up to
// MINT_MAX_ATTEMPTS times with backoff (see MINT_RETRY_BACKOFFS_MS), so this
// is *one* attempt — not the budget for the whole mint. Kept short because
// we're inside BackendManager.start() and blocking daemon spawn.
const MINT_TIMEOUT_MS = 5_000;
// Total mint attempts (1 initial + 2 retries). Worst-case wall time bounded
// by MINT_MAX_ATTEMPTS * MINT_TIMEOUT_MS + sum(MINT_RETRY_BACKOFFS_MS).
const MINT_MAX_ATTEMPTS = 3;
// Wait between attempt N and attempt N+1. Length must equal
// MINT_MAX_ATTEMPTS - 1. Kept small (~1s total) because daemon spawn is hot.
const MINT_RETRY_BACKOFFS_MS = [200, 800];
// HTTP status codes that indicate the upstream may succeed on a retry.
// 502/503/504 are the classic transient-upstream codes. 4xx (including 401)
// are *not* retried — bad credentials/bad request won't fix themselves.
const MINT_RETRYABLE_STATUSES = new Set([502, 503, 504]);
// GoTrue session-refresh endpoint (relative to the Supabase project base
// URL). Same endpoint supabase-js uses under the hood.
const REFRESH_TOKEN_PATH = '/auth/v1/token?grant_type=refresh_token';
// Per-call timeout for the session refresh. One roundtrip to GoTrue; kept as
// short as the mint's because we're blocking daemon spawn.
const REFRESH_TIMEOUT_MS = 5_000;
// Proactive-refresh margin: treat the stored access token as stale when it
// expires within this window. Wide enough to absorb modest clock skew;
// narrow enough that a mid-session relaunch reuses the live token.
const TOKEN_EXPIRY_MARGIN_S = 60;
// Node error codes that mean "couldn't even reach the server" — almost
// always transient when `air` is mid-restart of the api-server.
const MINT_RETRYABLE_ERROR_CODES = new Set([
  'ECONNREFUSED',
  'ECONNRESET',
  'ETIMEDOUT',
  'EAI_AGAIN',
  'ENETUNREACH',
  'EHOSTUNREACH',
  'EPIPE',
]);

/**
 * Collapse a server URL to its origin key, matching the Go-side
 * `endpointKey` at internal/auth/daemon_file.go:56.
 *
 * Result: `scheme://host` where `host` already includes an explicit port
 * if one was given. Path/query/fragment dropped. Lowercased.
 * Returns "" for any input the URL parser rejects or that has no host —
 * callers must treat "" as "invalid, refuse to write".
 *
 * @param {string} serverURL
 * @returns {string}
 */
function endpointKey(serverURL) {
  const s = (serverURL ?? '').trim();
  if (!s) return '';
  let u;
  try {
    u = new URL(s);
  } catch {
    return '';
  }
  if (!u.host) return '';
  const scheme = (u.protocol || 'https:').replace(':', '').toLowerCase();
  return `${scheme}://${u.host.toLowerCase()}`;
}

/**
 * Mirror of Go's `shouldSkipTLSVerify` at cmd/reliant/cmd/daemon.go:255.
 * Localhost HTTPS targets in dev typically use self-signed certs; we mirror
 * the daemon's tolerance so the mint preflight doesn't fail where the daemon
 * itself would have succeeded.
 *
 * @param {string} serverURL
 * @returns {boolean}
 */
function shouldSkipTLSVerify(serverURL) {
  if (process.env.RELIANT_SKIP_TLS_VERIFY === '1') return true;
  const s = (serverURL ?? '').toLowerCase();
  return (
    s.startsWith('https://localhost') ||
    s.startsWith('https://127.0.0.1') ||
    s.startsWith('https://[::1]')
  );
}

/**
 * Absolute path to ~/.reliant/daemon.json. Exposed for tests via overrides
 * — see readDaemonStore / writeDaemonStore.
 *
 * @returns {{ dir: string, file: string }}
 */
function daemonStorePaths() {
  const dir = path.join(os.homedir(), DAEMON_DIR_NAME);
  return { dir, file: path.join(dir, DAEMON_FILE_NAME) };
}

/**
 * The account name an entry takes when there is no subject to name it by —
 * not signed in, or self-hosted with no accounts at all.
 *
 * A real key rather than "", so the store never holds an entry whose account
 * is indistinguishable from an absent one. Spelled exactly like Go's
 * auth.DefaultAccount, which is in turn spelled like
 * daemoninstance.DefaultSubSegment, so a credential and the instance directory
 * that consumes it agree about what "no account" is called.
 */
const DEFAULT_ACCOUNT = '_default';

/** Normalize an account name. Mirrors Go's accountKey. */
function accountKey(sub) {
  const s = String(sub ?? '').trim();
  return s || DEFAULT_ACCOUNT;
}

/** An empty, fully-initialized store. Both members present so callers can
 * write without a null check — same contract as Go's newStore. */
function emptyStore() {
  return { origins: {}, default_accounts: {} };
}

/**
 * Read the daemon credentials store from disk. Treats any of {missing file,
 * unreadable, unparseable JSON, non-object root, NO `origins` member} as
 * "empty store" rather than throwing.
 *
 * The last of those is the load-bearing one and it mirrors Go's readStore
 * exactly: a successfully-parsed document with no `origins` is an OLDER format
 * (the file has been through several pre-launch), not an empty new one, and
 * starting fresh is deliberate. We don't carry stale entries forward or write
 * migration code for a product that has not shipped — the next mint writes the
 * right key. Reading it the other way is worse than useless: Electron would
 * keep a flat entry the daemon discards on every read.
 *
 * @param {{ filePath?: string, logger?: { warn?: Function } }} [opts]
 * @returns {{ origins: Record<string, Record<string, object>>,
 *             default_accounts: Record<string, string> }}
 */
function readDaemonStore(opts = {}) {
  const file = opts.filePath ?? daemonStorePaths().file;
  const logger = opts.logger;
  let raw;
  try {
    raw = fs.readFileSync(file, 'utf8');
  } catch (e) {
    if (e.code !== 'ENOENT' && logger?.warn) {
      logger.warn('[daemon-creds] daemon.json unreadable, starting fresh:', e.message);
    }
    return emptyStore();
  }
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch (e) {
    if (logger?.warn) {
      logger.warn('[daemon-creds] daemon.json parse failed, starting fresh:', e.message);
    }
    return emptyStore();
  }
  const origins = parsed?.origins;
  if (!origins || typeof origins !== 'object' || Array.isArray(origins)) {
    return emptyStore();
  }
  const defaults = parsed.default_accounts;
  return {
    origins,
    default_accounts:
      defaults && typeof defaults === 'object' && !Array.isArray(defaults) ? defaults : {},
  };
}

/**
 * Which account's entry does a lookup mean, for one origin? Mirrors Go's
 * resolveAccount, and the ORDER matters as much as the cases:
 *
 *   - an explicitly named account is used verbatim, present or not. A caller
 *     that asked for an account and got someone else's credential is exactly
 *     the split-brain this nesting exists to prevent;
 *   - with no account named, the recorded default wins;
 *   - failing that, a lone entry is unambiguous and is used;
 *   - an origin holding several entries with no recorded default resolves to
 *     NOTHING. Never an arbitrary pick — that would resolve differently as
 *     iteration order changed.
 *
 * @returns {string} the account key, or '' when nothing resolves
 */
function resolveAccount(store, origin, sub) {
  if (String(sub ?? '').trim()) {
    return accountKey(sub);
  }
  const accounts = store.origins[origin];
  const recorded = store.default_accounts[origin];
  if (recorded && accounts && Object.prototype.hasOwnProperty.call(accounts, recorded)) {
    return recorded;
  }
  const names = accounts ? Object.keys(accounts) : [];
  if (names.length === 1) {
    return names[0];
  }
  if (accounts && Object.prototype.hasOwnProperty.call(accounts, DEFAULT_ACCOUNT)) {
    return DEFAULT_ACCOUNT;
  }
  return '';
}

/**
 * The credentials one (origin, account) resolves to, or null.
 *
 * @param {{ apiUrl: string, sub?: string, filePath?: string,
 *           logger?: { warn?: Function } }} args
 * @returns {object | null}
 */
function readEntry({ apiUrl, sub, filePath, logger }) {
  const origin = endpointKey(apiUrl);
  if (!origin) return null;
  const store = readDaemonStore({ filePath, logger });
  const account = resolveAccount(store, origin, sub);
  if (!account) return null;
  const entry = store.origins[origin]?.[account];
  return entry && typeof entry === 'object' ? entry : null;
}

/**
 * Atomically replace the daemon credentials store on disk. Mode 0700 on the
 * directory, 0600 on the file — matches Go's writeStore.
 *
 * Atomicity matters here: the Go daemon may be racing to read the same file
 * during regular operation. We write to a tmp sibling and rename so a reader
 * never observes a truncated/partial JSON.
 *
 * @param {Record<string, object>} store
 * @param {{ filePath?: string }} [opts]
 */
function writeDaemonStore(store, opts = {}) {
  const { dir, file } = (() => {
    if (opts.filePath) {
      return { dir: path.dirname(opts.filePath), file: opts.filePath };
    }
    return daemonStorePaths();
  })();

  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
  const tmp = `${file}.tmp.${process.pid}`;
  fs.writeFileSync(tmp, JSON.stringify(store, null, 2), { mode: 0o600 });
  fs.renameSync(tmp, file);
}

/**
 * Read-modify-write one account's entry into the daemon credentials store.
 * Snake_case keys (`pat`, `server_url`, `gateway_url`, `registered_at`, `sub`)
 * match the Go struct tags on DaemonCredentials.
 *
 * Writing also claims the origin's default account, exactly as Go's
 * WriteDaemonCredentials does, so the most recently registered account is the
 * one a no-account lookup resolves to. The alternative — leaving a stale
 * default pointing at an account the user has moved off — is the more
 * surprising of the two.
 *
 * Throws on an invalid apiUrl (empty endpoint key) — the caller in
 * backend-manager.js wraps everything in try/catch and swallows, so this
 * never blocks daemon spawn. Throwing here keeps the helper honest for
 * tests; the orchestrator decides whether a failure aborts startup.
 *
 * `sub` is the Supabase subject the PAT was minted for, and it is now part of
 * the KEY rather than a passenger field: two accounts against one origin each
 * keep their own PAT instead of overwriting each other. It is repeated inside
 * the entry so a credential carries its own identity when passed around
 * detached from the store. BackendManager reads it via `entryOwnerSub` to
 * decide whether a cached PAT belongs to the currently signed-in user —
 * without that check, sign-out-then-in-as-someone-else reuses the old user's
 * PAT, the daemon registers under the wrong owner, and the new user's
 * ListDaemons comes back empty.
 *
 * `account_id` and `account_email` name who the PAT acts as — Go's
 * DaemonCredentials.AccountID / AccountEmail, which `reliant auth login` and
 * `reliant daemon start` read to keep a machine's CLI login and daemon sign-in
 * to one account. The app mints for its signed-in user, whose `sub` IS the
 * account id (the IdP subject the gateway names a daemon credential's owner
 * by), so `account_id` is `sub`; `email` is the session user's email. Both
 * are omitted when unknown, and Go then asks the gateway.
 *
 * There is deliberately no `daemon_id` here. The stable server-assigned id
 * used to live in this entry, keyed by origin alone, which meant every
 * worktree on one machine read and re-asserted the SAME id and the gateway
 * evicted one of them on every registration. It now lives in a `daemon-id`
 * file inside the instance's own data dir, owned by the daemon — identity is
 * per instance, a PAT is per account. Go has a test asserting the key never
 * reappears on disk; do not reintroduce it here.
 *
 * @param {{ apiUrl: string, gatewayUrl?: string, pat: string, sub?: string,
 *           email?: string, filePath?: string, logger?: { warn?: Function } }} args
 */
function upsertEntry({ apiUrl, gatewayUrl, pat, sub, email, filePath, logger }) {
  const origin = endpointKey(apiUrl);
  if (!origin) {
    throw new Error(`invalid --server URL: ${apiUrl}`);
  }
  if (!pat) {
    throw new Error('refusing to write empty PAT to daemon.json');
  }
  const store = readDaemonStore({ filePath, logger });
  const account = accountKey(sub);

  if (!store.origins[origin]) {
    store.origins[origin] = {};
  }
  store.origins[origin][account] = {
    pat,
    server_url: apiUrl,
    gateway_url: gatewayUrl || '',
    registered_at: new Date().toISOString(),
    ...(sub ? { sub, account_id: sub } : {}),
    ...(email ? { account_email: email } : {}),
  };
  store.default_accounts[origin] = account;
  writeDaemonStore(store, { filePath });
}

/**
 * Remove one account's credentials at `apiUrl`'s origin. Mirrors Go's
 * DeleteDaemonCredentials — a no-op when nothing resolves.
 *
 * An empty `sub` deletes whatever the origin resolves to by default, which is
 * what logout means for the signed-in account. Dropping the entry clears the
 * PAT and the owner sub together; the daemon's stable id is not here to clear
 * (it lives in the instance data dir and is the daemon's to manage).
 *
 * Emptying an origin removes the origin itself rather than leaving an empty
 * map behind, so the file shrinks back to nothing when the last account logs
 * out. And if the removed account WAS the recorded default, the default is
 * repointed at a remaining entry rather than left dangling — a dangling
 * default makes every no-account lookup fall through to "several entries, no
 * default" and resolve to nothing, even though a perfectly good credential
 * remains.
 *
 * Returns true if an entry was removed, false if there was nothing to remove
 * (missing origin, invalid apiUrl). Never throws on a valid apiUrl.
 *
 * @param {{ apiUrl: string, sub?: string, filePath?: string,
 *           logger?: { warn?: Function } }} args
 * @returns {boolean}
 */
function deleteEntry({ apiUrl, sub, filePath, logger }) {
  const origin = endpointKey(apiUrl);
  if (!origin) return false;
  const store = readDaemonStore({ filePath, logger });
  const account = resolveAccount(store, origin, sub);
  if (!account || !store.origins[origin]?.[account]) {
    return false;
  }

  delete store.origins[origin][account];
  if (Object.keys(store.origins[origin]).length === 0) {
    delete store.origins[origin];
    delete store.default_accounts[origin];
  } else if (store.default_accounts[origin] === account) {
    const [remaining] = Object.keys(store.origins[origin]);
    store.default_accounts[origin] = remaining;
  }
  writeDaemonStore(store, { filePath });
  return true;
}

/**
 * Returns the `sub` of the cached entry `apiUrl` (+ optional account)
 * resolves to, or null when nothing resolves or the entry records no `sub`.
 *
 * @param {{ apiUrl: string, sub?: string, filePath?: string,
 *           logger?: { warn?: Function } }} args
 * @returns {string | null}
 */
function entryOwnerSub({ apiUrl, sub, filePath, logger }) {
  const entry = readEntry({ apiUrl, sub, filePath, logger });
  if (!entry) return null;
  return typeof entry.sub === 'string' ? entry.sub : null;
}

/**
 * POST <apiUrl>/reliant.v1.TokenService/CreateToken (kind DAEMON) using the
 * caller's Supabase JWT as bearer credentials. `apiUrl` here is the host that
 * SERVES TokenService — reliant's api-server — which is not necessarily the
 * daemon's --server origin (see `mintApiUrl` on ensureDaemonPATForOrigin). Uses raw HTTP+JSON (no
 * Connect SDK) so this module stays a thin pure-Node dependency.
 *
 * Retry contract
 * --------------
 * BackendManager calls this during daemon spawn, and `air` may be mid-restart
 * of `reliant server api` — leading to a transient ECONNREFUSED/502 even
 * though the next attempt 200ms later would have succeeded. We retry on
 * connection-level errors and 502/503/504 up to MINT_MAX_ATTEMPTS times with
 * MINT_RETRY_BACKOFFS_MS backoff. 4xx (including 401), 200-with-missing-token,
 * and missing-apiUrl/accessToken are terminal — retrying won't help. Sleeps
 * use the provided `sleep` (default real timers); tests pass a fake to make
 * retry behavior synchronous.
 *
 * On exhausted retries, we throw the LAST error so `ensureDaemonCreds` can
 * log+swallow as it does today.
 *
 * Localhost-HTTPS gets a self-signed-tolerant agent — same set of origins
 * the Go daemon already accepts (`shouldSkipTLSVerify`).
 *
 * `fetch` is taken off `globalThis` rather than the built-in so tests can
 * stub it. We deliberately do NOT pass a Node `Agent` via `dispatcher`
 * (that's undici-specific and unreliable across Node versions); instead,
 * for the rare localhost-HTTPS case we fall through to a `https.request`
 * implementation that accepts a classic `https.Agent`.
 *
 * @param {{ apiUrl: string, accessToken: string, name?: string,
 *           logger?: { debug?: Function, warn?: Function },
 *           sleep?: (ms: number) => Promise<void> }} args
 * @returns {Promise<{ token: string, tokenId?: string }>}
 */
async function mintDaemonPAT({ apiUrl, accessToken, cookie, name, logger, sleep }) {
  if (!apiUrl) throw new Error('mintDaemonPAT: missing apiUrl');
  if (!accessToken && !cookie) throw new Error('mintDaemonPAT: missing accessToken');

  const url = `${apiUrl.replace(/\/+$/, '')}${MINT_RPC_PATH}`;
  const body = JSON.stringify({ name: name || os.hostname(), kind: MINT_TOKEN_KIND });
  // Forge sign-in (forge-auth.js) holds a sign-in session, not a JWT: it is
  // presented exactly as the web app presents it, as the broker's cookie.
  const headers = cookie
    ? { 'Content-Type': 'application/json', Cookie: cookie }
    : { 'Content-Type': 'application/json', Authorization: `Bearer ${accessToken}` };
  const sleeper = typeof sleep === 'function'
    ? sleep
    : (ms) => new Promise((r) => setTimeout(r, ms));

  let lastErr;
  for (let attempt = 1; attempt <= MINT_MAX_ATTEMPTS; attempt++) {
    try {
      return await mintDaemonPATOnce({ url, headers, body, apiUrl, logger });
    } catch (err) {
      lastErr = err;
      const retryable = isRetryableMintError(err);
      if (!retryable || attempt === MINT_MAX_ATTEMPTS) {
        throw err;
      }
      const backoff = MINT_RETRY_BACKOFFS_MS[attempt - 1] ?? 0;
      if (logger?.warn) {
        const cause = err?.mintStatus
          ? `HTTP ${err.mintStatus}`
          : (err?.code || err?.cause?.code || err?.message || 'unknown');
        logger.warn(
          `[daemon-creds] mintDaemonPAT attempt ${attempt}/${MINT_MAX_ATTEMPTS} failed (${cause}); retrying in ${backoff}ms`
        );
      }
      if (backoff > 0) {
        await sleeper(backoff);
      }
    }
  }
  // Unreachable — the loop either returns or throws.
  throw lastErr;
}

/**
 * Single attempt of the mint RPC. Throws a tagged error on failure so
 * `mintDaemonPAT`'s retry loop can decide whether to retry. HTTP failures
 * carry `err.mintStatus`; network failures pass through Node's `err.code`
 * (or `err.cause.code` when wrapped by undici-fetch).
 *
 * Non-retryable terminal failures (missing token in 200, AbortSignal timeouts
 * caused by parent cancellation) are tagged with `err.mintTerminal = true`
 * so the loop doesn't waste backoff on them.
 */
async function mintDaemonPATOnce({ url, headers, body, apiUrl, logger }) {
  const skipTLS = shouldSkipTLSVerify(apiUrl);

  // For localhost-HTTPS with self-signed certs, drop down to https.request
  // so we can hand it a rejectUnauthorized:false agent — fetch on Node 20+
  // does not accept a classic Agent in any portable way.
  if (skipTLS && url.toLowerCase().startsWith('https://')) {
    return await mintViaHttpsRequest({ url, headers, body, logger });
  }

  const fetchImpl = globalThis.fetch;
  if (typeof fetchImpl !== 'function') {
    throw new Error('mintDaemonPAT: globalThis.fetch is not available');
  }

  const res = await fetchImpl(url, {
    method: 'POST',
    headers,
    body,
    signal: AbortSignal.timeout(MINT_TIMEOUT_MS),
  });

  if (!res.ok) {
    const text = await safeReadText(res);
    const e = new Error(
      `CreateToken failed: HTTP ${res.status}${text ? ` — ${text}` : ''}`
    );
    e.mintStatus = res.status;
    throw e;
  }

  return parseMintResponse(await res.json());
}

/**
 * Parse a CreateToken response body into `{ token, tokenId }`, refusing
 * anything that is not an `rlat_` access token. Failures are terminal: a
 * wrong-shaped answer will not fix itself on retry.
 */
function parseMintResponse(data) {
  if (!data || typeof data.token !== 'string' || !data.token) {
    const e = new Error('CreateToken response missing token');
    e.mintTerminal = true;
    throw e;
  }
  if (!ACCESS_TOKEN_RE.test(data.token)) {
    const e = new Error('CreateToken returned a token that is not an rlat_ access token');
    e.mintTerminal = true;
    throw e;
  }
  return { token: data.token, tokenId: data.info?.id || undefined };
}

/**
 * Decide whether a mintDaemonPATOnce failure is worth retrying. Per the
 * contract on mintDaemonPAT:
 *   - retry on 502/503/504 (transient upstream)
 *   - retry on connection-level Node error codes (ECONNREFUSED etc.)
 *   - do NOT retry on 4xx (401 means bad token; retrying won't help)
 *   - do NOT retry on schema mismatches (mintTerminal === true)
 *   - do NOT retry on AbortError caused by parent cancellation —
 *     AbortSignal.timeout() per-attempt timeouts are surfaced as TimeoutError
 *     (DOMException name "TimeoutError"), which IS treated as retryable
 *     because it means the call took too long, not that the caller cancelled.
 */
function isRetryableMintError(err) {
  if (!err) return false;
  if (err.mintTerminal) return false;
  if (typeof err.mintStatus === 'number') {
    return MINT_RETRYABLE_STATUSES.has(err.mintStatus);
  }
  // AbortError from a user/parent AbortController — don't paper over it.
  // (AbortSignal.timeout produces a TimeoutError, not an AbortError.)
  if (err.name === 'AbortError') return false;

  // Per-attempt timeout from AbortSignal.timeout(): retry it like a network
  // error — the upstream was just too slow, the next attempt may succeed.
  if (err.name === 'TimeoutError') return true;

  // Node fetch wraps the underlying network error under err.cause.
  const code = err.code || err.cause?.code;
  if (code && MINT_RETRYABLE_ERROR_CODES.has(code)) return true;

  // Fall back to message inspection for our stubbed-out tests that throw
  // a plain Error('ECONNREFUSED'). This is best-effort: if a message
  // contains a recognized code substring, treat it as retryable.
  const msg = String(err.message || '');
  for (const c of MINT_RETRYABLE_ERROR_CODES) {
    if (msg.includes(c)) return true;
  }
  return false;
}

/**
 * Localhost-HTTPS fallback path — see mintDaemonPAT.
 */
function mintViaHttpsRequest({ url, headers, body, logger }) {
  return new Promise((resolve, reject) => {
    const parsed = new URL(url);
    const req = https.request(
      {
        method: 'POST',
        hostname: parsed.hostname,
        port: parsed.port || 443,
        path: `${parsed.pathname}${parsed.search}`,
        headers: { ...headers, 'Content-Length': Buffer.byteLength(body) },
        rejectUnauthorized: false,
        timeout: MINT_TIMEOUT_MS,
      },
      (res) => {
        const chunks = [];
        res.on('data', (c) => chunks.push(c));
        res.on('end', () => {
          const text = Buffer.concat(chunks).toString('utf8');
          if (res.statusCode < 200 || res.statusCode >= 300) {
            const httpErr = new Error(
              `CreateToken failed: HTTP ${res.statusCode}${text ? ` — ${text}` : ''}`
            );
            httpErr.mintStatus = res.statusCode;
            reject(httpErr);
            return;
          }
          try {
            let data;
            try {
              data = JSON.parse(text);
            } catch (e) {
              const parseErr = new Error(`CreateToken response invalid JSON: ${e.message}`);
              parseErr.mintTerminal = true;
              reject(parseErr);
              return;
            }
            resolve(parseMintResponse(data));
          } catch (e) {
            reject(e);
          }
        });
      }
    );
    req.on('timeout', () => {
      const timeoutErr = new Error(`CreateToken timed out after ${MINT_TIMEOUT_MS}ms`);
      timeoutErr.name = 'TimeoutError';
      req.destroy(timeoutErr);
    });
    req.on('error', (err) => {
      if (logger?.debug) logger.debug('[daemon-creds] https.request error', err.message);
      reject(err);
    });
    req.write(body);
    req.end();
  });
}

async function safeReadText(res) {
  try {
    return await res.text();
  } catch {
    return '';
  }
}

/**
 * Whether the stored session's access token is expired or about to expire
 * (within TOKEN_EXPIRY_MARGIN_S). `expires_at` is unix SECONDS in Supabase
 * session objects. A session with no usable `expires_at` returns false —
 * we can't tell, so we let the mint's 401-triggered refresh path decide
 * instead of burning a refresh-token rotation on a guess.
 *
 * @param {{ expires_at?: number } | null | undefined} session
 * @param {number} [nowMs] injectable clock for tests
 * @returns {boolean}
 */
function sessionNeedsRefresh(session, nowMs = Date.now()) {
  const expiresAt = Number(session?.expires_at);
  if (!Number.isFinite(expiresAt) || expiresAt <= 0) return false;
  return expiresAt * 1000 <= nowMs + TOKEN_EXPIRY_MARGIN_S * 1000;
}

/**
 * Exchange the session's refresh_token for a fresh session at the GoTrue
 * token endpoint. Throws on any failure — the caller decides whether a
 * failed refresh is fatal (it isn't: we fall back to minting with the
 * stored token, which preserves the pre-refresh behavior exactly).
 *
 * Returns a NEW session object in the stored-session shape (auth-storage
 * requires access_token + refresh_token to persist): unspecified fields are
 * carried forward from the old session, `expires_at` is normalized from
 * `expires_in` when GoTrue omits it, and a missing rotated refresh_token
 * (shouldn't happen, but never brick the store on it) keeps the old one.
 *
 * `fetch` is taken off `globalThis` so tests can stub it, same as the mint.
 * No localhost-HTTPS fallback here: GoTrue is either a real-cert hosted
 * project or a plain-HTTP self-hosted dev stack, never self-signed HTTPS.
 *
 * @param {{ authUrl: string, anonKey: string, session: object,
 *           logger?: { debug?: Function } }} args
 * @returns {Promise<object>} the refreshed session
 */
async function refreshSupabaseSession({ authUrl, anonKey, session, logger }) {
  if (!authUrl || !anonKey) {
    throw new Error('refreshSupabaseSession: auth provider not configured');
  }
  const refreshToken = session?.refresh_token;
  if (!refreshToken) {
    throw new Error('refreshSupabaseSession: session has no refresh_token');
  }
  const fetchImpl = globalThis.fetch;
  if (typeof fetchImpl !== 'function') {
    throw new Error('refreshSupabaseSession: globalThis.fetch is not available');
  }

  const url = `${authUrl.replace(/\/+$/, '')}${REFRESH_TOKEN_PATH}`;
  if (logger?.debug) logger.debug('[daemon-creds] refreshing Supabase session via', url);
  const res = await fetchImpl(url, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      apikey: anonKey,
    },
    body: JSON.stringify({ refresh_token: refreshToken }),
    signal: AbortSignal.timeout(REFRESH_TIMEOUT_MS),
  });

  if (!res.ok) {
    const text = await safeReadText(res);
    throw new Error(
      `session refresh failed: HTTP ${res.status}${text ? ` — ${text}` : ''}`
    );
  }

  const data = await res.json();
  if (!data || typeof data.access_token !== 'string' || !data.access_token) {
    throw new Error('session refresh response missing access_token');
  }

  const expiresIn = Number(data.expires_in);
  const rawExpiresAt = Number(data.expires_at);
  const expiresAt =
    Number.isFinite(rawExpiresAt) && rawExpiresAt > 0
      ? rawExpiresAt
      : Number.isFinite(expiresIn) && expiresIn > 0
        ? Math.floor(Date.now() / 1000) + expiresIn
        : undefined;

  return {
    ...session,
    access_token: data.access_token,
    refresh_token:
      typeof data.refresh_token === 'string' && data.refresh_token
        ? data.refresh_token
        : session.refresh_token,
    ...(typeof data.token_type === 'string' && data.token_type
      ? { token_type: data.token_type }
      : {}),
    ...(Number.isFinite(expiresIn) && expiresIn > 0 ? { expires_in: expiresIn } : {}),
    ...(expiresAt ? { expires_at: expiresAt } : {}),
    user: data.user || session.user,
  };
}

// No-op logger used when the caller doesn't supply one. Keeps the orchestrator
// pure-function from the test's perspective (no console noise leaks out).
const NOOP_LOGGER = { debug() {}, info() {}, warn() {}, error() {} };

/**
 * Would ensureDaemonPATForOrigin leave everything as it is: no entry written
 * or removed in daemon.json, no session refreshed? True when the signed-in
 * user's PAT is already current, and when nobody is signed in. Reads only.
 *
 * @param {{ authStorage: { loadStoredAuth: () => object|null } | null, apiUrl: string,
 *           logger?: object }} args
 * @returns {boolean}
 */
function daemonPATIsSettled({ authStorage, apiUrl, logger }) {
  try {
    if (!authStorage || !endpointKey(apiUrl)) return true;
    const session = authStorage.loadStoredAuth();
    const sub = session?.user?.id;
    const existing = readEntry({ apiUrl, sub, logger });
    const pat = typeof existing?.pat === 'string' ? existing.pat : '';
    if (pat && !ACCESS_TOKEN_RE.test(pat)) return false; // a legacy PAT is removed
    if (!session?.access_token && typeof session?.cookie !== 'string') return true;
    return Boolean(pat && sub && existing.sub === sub);
  } catch {
    return false;
  }
}

/**
 * Pre-spawn orchestration: ensure ~/.reliant/daemon.json has a PAT entry for
 * the current `--server` origin that belongs to the currently signed-in user.
 *
 *   - If `authStorage` is null → no-op (caller wasn't given an auth source).
 *   - If no stored session → no-op (user hasn't signed in yet; daemon will
 *     fall into its own headless-broken flow, which is the pre-existing
 *     behavior).
 *   - If an existing `rlat_` entry matches the current session's `sub` →
 *     no-op (reuse). Legacy PAT formats are re-minted even for the same user.
 *   - Otherwise → mint a fresh credential via TokenService.CreateToken
 *     (kind DAEMON) against `mintApiUrl` and write it under `apiUrl`,
 *     refreshing the stored session first when its access token is stale
 *     (see "Token freshness" in the module doc). A 401 from the mint with a
 *     token that LOOKED fresh triggers one refresh + one retry — server-side
 *     clock skew or out-of-band revocation, both fixed by a new token.
 *
 * `apiUrl` is the daemon's --server origin: it KEYS daemon.json and must
 * match what the Go daemon looks up. `mintApiUrl` is where TokenService is
 * served — reliant's api-server. The two are the same host in a packaged
 * build, but distinct in cloud-dev, where --server is platform-api and
 * platform-api does not serve reliant.v1.TokenService. Defaults to `apiUrl`.
 *
 * `authUrl` + `authAnonKey` identify the GoTrue provider for the refresh.
 * When either is missing the refresh is disabled and behavior degrades to
 * the historical mint-with-stored-token (OSS builds with no hosted config).
 *
 * Failure-mode contract: this function NEVER throws. Every failure path is
 * logged and swallowed so the caller can spawn the daemon unconditionally.
 *
 * @param {{
 *   authStorage: { loadStoredAuth: () => object|null,
 *                  saveAuth?: (session: object) => boolean } | null,
 *   apiUrl: string,
 *   mintApiUrl?: string,
 *   gatewayUrl?: string,
 *   authUrl?: string,
 *   authAnonKey?: string,
 *   refreshExclusively?: (refresh: () => Promise<void>) => Promise<void>,
 *   logger?: { debug?: Function, info?: Function, warn?: Function, error?: Function },
 * }} args `refreshExclusively` runs the session refresh, its save included, or
 *   rejects when someone else now refreshes that session.
 */
async function ensureDaemonPATForOrigin({
  authStorage,
  apiUrl,
  mintApiUrl,
  gatewayUrl,
  authUrl,
  authAnonKey,
  refreshExclusively = (refresh) => refresh(),
  logger,
}) {
  const log = logger || NOOP_LOGGER;
  try {
    if (!authStorage) {
      log.debug?.('[daemon-creds] ensureDaemonPATForOrigin: no authStorage injected, skipping');
      return ENSURE_UNAVAILABLE;
    }

    const key = endpointKey(apiUrl);
    if (!key) {
      log.warn?.('[daemon-creds] ensureDaemonPATForOrigin: invalid --server URL, skipping:', apiUrl);
      return ENSURE_UNAVAILABLE;
    }

    // Read the current session BEFORE the idempotency check — we need its
    // sub to decide whether the cached PAT still belongs to the right user.
    // All three are mutable: a session refresh below swaps them wholesale.
    let session = authStorage.loadStoredAuth();
    let accessToken = session?.access_token;
    let currentSub = session?.user?.id;
    // Forge sign-in: the session cookie (forge-auth.js storage()). The server
    // renews its tokens, so there is nothing to refresh here.
    const sessionCookie = typeof session?.cookie === 'string' ? session.cookie : '';

    // Look the entry up under the CURRENT user's account, not under the
    // origin alone. With the store keyed by (origin, account), another
    // account's PAT on this origin is simply a different entry — the reuse
    // check below no longer has to defend against finding it.
    const existing = readEntry({ apiUrl, sub: currentSub, logger: log });
    const existingPat = existing && typeof existing.pat === 'string' ? existing.pat : '';
    const existingSub = existing && typeof existing.sub === 'string' ? existing.sub : '';

    // Reuse the cached PAT only when it belongs to the currently signed-in
    // user. Without this guard, sign-out + sign-in-as-different-user keeps
    // the prior user's PAT, the daemon re-registers under the wrong owner,
    // and ListDaemons for the new user comes back empty (the daemon row
    // belongs to the old internal_user_id). An entry written before we
    // tracked `sub` has existingSub === '' — treat that as unknown and
    // re-mint to be safe.
    const existingPatHasCurrentFormat = ACCESS_TOKEN_RE.test(existingPat);
    if (
      existingPatHasCurrentFormat &&
      existingSub &&
      currentSub &&
      existingSub === currentSub
    ) {
      log.debug?.('[daemon-creds] ensureDaemonPATForOrigin: existing PAT for origin matches current user, skipping mint:', key);
      return ENSURE_ALREADY_CURRENT;
    }

    // A legacy-format credential can never authenticate against the current
    // gateway. Remove it before minting so a transient mint failure (most
    // commonly the API still starting during `forge env up`) leaves the Go
    // daemon in awaiting_credentials. That state is intentionally watched by
    // BackendManager's long-running repair loop, which can mint once the API
    // is ready. Keeping the unusable token instead strands the daemon in
    // disconnected, outside that repair path.
    if (existingPat && !existingPatHasCurrentFormat) {
      log.info?.('[daemon-creds] ensureDaemonPATForOrigin: removing cached legacy PAT before re-minting');
      deleteEntry({ apiUrl, sub: currentSub, logger: log });
    }

    // Need to mint. If no session yet, the user hasn't signed in; the
    // daemon falls back to its own (headless-broken) flow, which is fine —
    // the renderer is about to surface the sign-in screen.
    if (!accessToken && !sessionCookie) {
      log.info?.('[daemon-creds] ensureDaemonPATForOrigin: no stored session, skipping mint (user not signed in yet)');
      return ENSURE_NO_SESSION;
    }

    if (existingPat && existingPatHasCurrentFormat && existingSub && currentSub && existingSub !== currentSub) {
      log.info?.('[daemon-creds] ensureDaemonPATForOrigin: cached PAT belongs to a different user — re-minting for current session');
    } else if (existingPat && !existingSub) {
      log.info?.('[daemon-creds] ensureDaemonPATForOrigin: cached PAT has no owner sub recorded — re-minting');
    }

    // ── Session freshness ────────────────────────────────────────────────
    // The disk session is from the PREVIOUS app run; on a cold launch its
    // access token has usually outlived its ~1h TTL and the mint would 401
    // deterministically. Refresh first when we can tell it's stale, and
    // persist the rotated session so the renderer (which reads the same
    // store at startup) doesn't replay the consumed refresh token later.
    const canRefresh = Boolean(!sessionCookie && authUrl && authAnonKey && session?.refresh_token);
    let refreshed = false;
    const applyRefreshedSession = (next) => {
      session = next;
      accessToken = next.access_token;
      currentSub = next.user?.id || currentSub;
      refreshed = true;
      try {
        if (typeof authStorage.saveAuth === 'function' && !authStorage.saveAuth(next)) {
          log.warn?.('[daemon-creds] ensureDaemonPATForOrigin: could not persist refreshed session (continuing with in-memory session)');
        }
      } catch (persistErr) {
        log.warn?.('[daemon-creds] ensureDaemonPATForOrigin: persisting refreshed session threw (continuing):', persistErr?.message || persistErr);
      }
    };

    if (canRefresh && sessionNeedsRefresh(session)) {
      log.info?.('[daemon-creds] ensureDaemonPATForOrigin: stored access token expired/expiring — refreshing session before mint');
      try {
        await refreshExclusively(async () =>
          applyRefreshedSession(
            await refreshSupabaseSession({ authUrl, anonKey: authAnonKey, session, logger: log })
          )
        );
      } catch (refreshErr) {
        // Not fatal: fall through and mint with the stored token — identical
        // to the pre-refresh behavior. The 401 path below can't retry
        // (refresh already failed once; a second attempt won't do better).
        log.warn?.('[daemon-creds] ensureDaemonPATForOrigin: pre-mint session refresh failed, minting with stored token:', refreshErr.message);
        refreshed = true; // consume the one refresh attempt
      }
    }

    log.info?.('[daemon-creds] ensureDaemonPATForOrigin: minting daemon PAT for origin', key);
    let minted;
    try {
      minted = await mintDaemonPAT({
        apiUrl: mintApiUrl || apiUrl,
        accessToken,
        cookie: sessionCookie,
        name: os.hostname(),
        logger: log,
      });
    } catch (mintErr) {
      // A 401 with a token we HAVEN'T refreshed yet means the token is stale
      // in a way expires_at didn't reveal (clock skew, revocation). One
      // refresh + one retry; anything else — 403/5xx/network — won't be
      // fixed by a new token, so log + skip (the pre-existing contract).
      const retriableAuthFailure = mintErr?.mintStatus === 401 && canRefresh && !refreshed;
      if (!retriableAuthFailure) {
        log.warn?.('[daemon-creds] ensureDaemonPATForOrigin: mint failed, falling back to daemon flow:', mintErr.message);
        return ENSURE_FAILED;
      }
      log.info?.('[daemon-creds] ensureDaemonPATForOrigin: mint got 401 — refreshing session and retrying once');
      try {
        await refreshExclusively(async () =>
          applyRefreshedSession(
            await refreshSupabaseSession({ authUrl, anonKey: authAnonKey, session, logger: log })
          )
        );
      } catch (refreshErr) {
        log.warn?.('[daemon-creds] ensureDaemonPATForOrigin: session refresh after 401 failed, falling back to daemon flow:', refreshErr.message);
        return ENSURE_FAILED;
      }
      try {
        minted = await mintDaemonPAT({
          apiUrl: mintApiUrl || apiUrl,
          accessToken,
          cookie: sessionCookie,
          name: os.hostname(),
          logger: log,
        });
      } catch (retryErr) {
        log.warn?.('[daemon-creds] ensureDaemonPATForOrigin: mint retry after refresh failed, falling back to daemon flow:', retryErr.message);
        return ENSURE_FAILED;
      }
    }

    // Signed out, or in as someone else, while the mint ran: sign-out has already
    // removed this account's entry, and writing it now would bring it back.
    if ((authStorage.loadStoredAuth()?.user?.id || '') !== (currentSub || '')) {
      log.info?.('[daemon-creds] ensureDaemonPATForOrigin: the account changed during the mint, not storing its PAT');
      return ENSURE_NO_SESSION;
    }

    try {
      const resolvedGatewayUrl = gatewayUrl || '';
      upsertEntry({
        apiUrl,
        gatewayUrl: resolvedGatewayUrl,
        pat: minted.token,
        sub: currentSub,
        email: typeof session?.user?.email === 'string' ? session.user.email : '',
        logger: log,
      });
      log.info?.(
        '[daemon-creds] ensureDaemonPATForOrigin: wrote PAT to daemon.json for origin',
        key,
        'gateway:', resolvedGatewayUrl || '(empty)',
        'sub:', currentSub || '(unknown)'
      );
      return ENSURE_MINTED;
    } catch (writeErr) {
      log.error?.('[daemon-creds] ensureDaemonPATForOrigin: failed to persist PAT:', writeErr.message);
      return ENSURE_FAILED;
    }
  } catch (e) {
    // Top-level safety net — nothing in the body should escape, but if
    // something does (e.g. logger blew up), don't let it block spawn.
    log.error?.('[daemon-creds] ensureDaemonPATForOrigin: unexpected error, swallowing:', e?.message || e);
    return ENSURE_FAILED;
  }
}

// ─── Instance keying ────────────────────────────────────────────────────────
//
// Hand-mirror of internal/daemoninstance (Go). An instance is named by three
// things — the server origin, the account sub, and the workspace — and that
// name is projected onto a directory:
//
//   ~/.reliant/instances/<origin-slug>/<sub-slug>/<workspace-slug>/
//
// It lives beside endpointKey because it REUSES endpointKey for the origin
// half: the credentials store and the instance directory must collapse a
// server URL identically, or the daemon reads its PAT from one key and writes
// its runtime record under another. Keeping the two in one module means the
// shared half cannot drift by accident.
//
// Every segment is "<readable>-<8 hex of sha256>". Both halves are
// load-bearing. The readable half is lossy by construction — it lowercases,
// drops "://", collapses runs of unsafe characters and truncates at 32 — so on
// its own it collides. The hash is taken over the FULL canonical value, never
// over the truncated prefix, so two inputs that differ only in a character the
// prefix dropped still differ here.
//
// daemoninstance_parity is asserted in daemon-creds.test.js against slugs
// captured from the real Go implementation. If a row there fails, the Go side
// is authoritative: fix this mirror, do not adjust the fixture.

const INSTANCES_DIR_NAME = 'instances';
// An absent account is an explicit segment, not an empty one — an empty
// segment would collapse the path and silently merge the signed-out instance
// into its parent directory.
const DEFAULT_SUB_SEGMENT = '_default';
// Pins the workspace component explicitly. Read by the Go daemon too
// (daemoninstance.EnvWorkspace), which is how Electron and the daemon it
// spawns agree on a workspace without needing a CLI flag on both sides.
const ENV_INSTANCE_WORKSPACE = 'RELIANT_INSTANCE_WORKSPACE';
const SLUG_HUMAN_MAX = 32;
const SLUG_HASH_LEN = 8;

/**
 * Strip every leading and trailing character that appears in `cutset`.
 * Mirrors Go's strings.Trim, which takes a character SET rather than a prefix.
 */
function trimCutset(value, cutset) {
  let start = 0;
  let end = value.length;
  while (start < end && cutset.includes(value[start])) start += 1;
  while (end > start && cutset.includes(value[end - 1])) end -= 1;
  return value.slice(start, end);
}

/**
 * Reduce a string to lowercase [a-z0-9._-], collapsing every run of anything
 * else to a single "-", and cap it at SLUG_HUMAN_MAX bytes.
 *
 * "." and "-" survive because they keep hostnames and worktree names legible.
 * The result is never empty: an input with nothing readable in it degrades to
 * "x" and leans entirely on the hash suffix, which is correct rather than
 * merely defensive.
 *
 * The length is counted in BYTES, not code points, because the Go original
 * breaks on strings.Builder.Len().
 */
function sanitizeSlugSegment(value) {
  const lowered = String(value ?? '').trim().toLowerCase();
  let out = '';
  let bytes = 0;
  let pendingDash = false;
  for (const ch of lowered) {
    if (/[a-z0-9._-]/.test(ch)) {
      if (pendingDash && bytes > 0) {
        out += '-';
        bytes += 1;
      }
      pendingDash = false;
      out += ch;
      bytes += Buffer.byteLength(ch, 'utf8');
    } else {
      pendingDash = bytes > 0;
    }
    if (bytes >= SLUG_HUMAN_MAX) break;
  }
  const trimmed = trimCutset(out, '-.');
  return trimmed || 'x';
}

/**
 * One path segment: "<readable>-<hash>". `canonical` is what identity is
 * derived from; `human` is only what a person reads in `ls`.
 */
function slugSegment(human, canonical) {
  const sum = crypto.createHash('sha256').update(String(canonical), 'utf8').digest('hex');
  return `${sanitizeSlugSegment(human)}-${sum.slice(0, SLUG_HASH_LEN)}`;
}

/**
 * Does this workspace name a directory, or is it a bare label like "ci"?
 * Anything containing a separator, or beginning with "." or "~", is a path.
 */
function workspaceLooksLikePath(workspace) {
  if (!workspace) return false;
  if (path.isAbsolute(workspace)) return true;
  if (workspace.startsWith('.') || workspace.startsWith('~')) return true;
  return workspace.includes('/') || workspace.includes(path.sep);
}

/**
 * Make a path workspace absolute and symlink-free, so that the several
 * spellings of one directory — a relative path, a trailing slash, macOS's
 * symlinked /var — resolve to a single instance. A bare label is returned
 * untouched.
 *
 * Symlink resolution is best-effort: a workspace that does not exist yet is
 * still a legitimate instance name, and failing here would refuse to start
 * over a directory the caller is about to create.
 */
function canonicalWorkspace(workspace) {
  const value = String(workspace ?? '').trim();
  if (!workspaceLooksLikePath(value)) return value;
  const absolute = path.resolve(value);
  try {
    return fs.realpathSync(absolute);
  } catch {
    return absolute;
  }
}

/**
 * Canonicalize the three components of an instance key. Throws on a server URL
 * with no parseable origin — the one thing worse than refusing to start is
 * starting against silently the wrong backend.
 *
 * @param {{ apiUrl: string, sub?: string, workspace: string }} args
 * @returns {{ origin: string, sub: string, workspace: string }}
 */
function instanceKey({ apiUrl, sub, workspace }) {
  const origin = endpointKey(apiUrl);
  if (!origin) {
    throw new Error(`invalid --server URL for instance key: ${apiUrl}`);
  }
  return {
    origin,
    sub: String(sub ?? '').trim(),
    workspace: canonicalWorkspace(workspace),
  };
}

/**
 * The instance's relative location, "<origin>/<sub>/<workspace>" — always
 * three non-empty segments, always "/"-separated regardless of OS so it is
 * stable as a log field, a map key, and the value the daemon stamps into its
 * runtime record.
 */
function instanceSlug(key) {
  const originSlug = slugSegment(key.origin, key.origin);
  const subSlug = key.sub ? slugSegment(key.sub, key.sub) : DEFAULT_SUB_SEGMENT;

  let human = key.workspace;
  if (workspaceLooksLikePath(key.workspace)) {
    human = path.basename(key.workspace);
    if (human === path.sep || human === '/' || human === '.' || human === '..' || human === '') {
      human = 'root';
    }
  }
  const workspaceSlug = slugSegment(human, key.workspace);

  return `${originSlug}/${subSlug}/${workspaceSlug}`;
}

/**
 * The absolute directory this instance owns. Does not create anything.
 *
 * @param {{ origin: string, sub: string, workspace: string }} key
 * @param {{ homeDir?: string }} [opts] injectable home for tests — a test must
 *   never touch the developer's real ~/.reliant.
 */
function instanceDataDir(key, opts = {}) {
  const home = opts.homeDir ?? os.homedir();
  return path.join(home, DAEMON_DIR_NAME, INSTANCES_DIR_NAME, ...instanceSlug(key).split('/'));
}

module.exports = {
  endpointKey,
  instanceKey,
  instanceSlug,
  instanceDataDir,
  canonicalWorkspace,
  sanitizeSlugSegment,
  INSTANCES_DIR_NAME,
  DEFAULT_SUB_SEGMENT,
  ENV_INSTANCE_WORKSPACE,
  shouldSkipTLSVerify,
  daemonStorePaths,
  readDaemonStore,
  writeDaemonStore,
  upsertEntry,
  deleteEntry,
  entryOwnerSub,
  readEntry,
  resolveAccount,
  accountKey,
  DEFAULT_ACCOUNT,
  mintDaemonPAT,
  sessionNeedsRefresh,
  refreshSupabaseSession,
  daemonPATIsSettled,
  ensureDaemonPATForOrigin,
  ENSURE_MINTED,
  ENSURE_ALREADY_CURRENT,
  ENSURE_NO_SESSION,
  ENSURE_UNAVAILABLE,
  ENSURE_FAILED,
  MINT_RPC_PATH,
  MINT_TOKEN_KIND,
  MINT_TIMEOUT_MS,
  MINT_MAX_ATTEMPTS,
  MINT_RETRY_BACKOFFS_MS,
  REFRESH_TOKEN_PATH,
  TOKEN_EXPIRY_MARGIN_S,
};
