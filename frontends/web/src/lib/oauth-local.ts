/**
 * Local OAuth helper server used in web mode.
 *
 * Served by `reliant daemon start` when the daemon runs on THIS machine, or by
 * `reliant auth serve` standalone (the remote-daemon case).
 *
 * Reaching it is also how the app knows the helper is co-located with the
 * browser. Nothing on the server side can establish that: a daemon knows its
 * own hostname and instance id, but nothing in its connection says which
 * machine rendered this page, and behind NAT many machines share one address.
 * "localhost" means the same machine to the browser and to whoever answers, so
 * a successful probe IS the proof.
 */

import { Code, ConnectError } from '@connectrpc/connect'

import { DAEMON_CONNECTING_REASONS, hasErrorReason } from '@/lib/errorReasons'
import {
  startOAuthViaNavigation,
  type OAuthHelperWindow,
} from '@/lib/oauth-helper-navigation'
import { recordOAuthHelperProbe } from '@/lib/oauthHelperProbeTelemetry'

export const OAUTH_LOCAL_SERVER_PORT = 19284
export const OAUTH_LOCAL_SERVER_URL = `http://127.0.0.1:${OAUTH_LOCAL_SERVER_PORT}`

/** The `service` value reliant's helper reports on /health. */
export const OAUTH_HELPER_SERVICE = 'reliant'

/** The /health document (internal/auth/oauthhelper.HealthResponse). */
export interface OAuthHelperHealth {
  status: string
  service: string
  ready: boolean
  version: string
  /** Which command is serving: 'daemon' | 'auth-serve'. Diagnostic only. */
  source: string
}

/**
 * How one probe of the helper ended. Each is a different story for whoever is
 * debugging a user's "Connect is greyed out":
 *
 *  - `ok`: reliant answered, with its version and which command serves it.
 *  - `network_error`: the fetch itself failed. The browser deliberately reports
 *    a refused connection (nothing listening), a CORS refusal (a helper that
 *    does not admit this origin) and a Private Network Access block (Chrome /
 *    Brave refusing a public page's request to loopback, or a helper too old to
 *    answer that preflight) as the SAME opaque TypeError. They cannot be told
 *    apart from here; the helper's own request log can (no line at all means
 *    the browser never reached it).
 *  - `wrong_service`: something answered, but not reliant (another process on
 *    the port, or a body that is not the /health document).
 *  - `timeout`: no answer within the probe's budget.
 *  - `http_error`: an HTTP error status from whatever holds the port.
 */
export type OAuthHelperProbeResult =
  | { outcome: 'ok'; health: OAuthHelperHealth }
  | { outcome: 'network_error' }
  | { outcome: 'wrong_service'; detail: 'not_json' | 'other_service' }
  | { outcome: 'timeout' }
  | { outcome: 'http_error'; status: number }

export type OAuthHelperProbeOutcome = OAuthHelperProbeResult['outcome']

/** AbortSignal.timeout rejects with a DOMException named TimeoutError. */
function isTimeout(err: unknown): boolean {
  return (err as { name?: unknown } | null)?.name === 'TimeoutError'
}

/**
 * Probe the helper and classify the answer. `probeOAuthHelper` is this plus
 * the telemetry record, reduced to "the identity, or null".
 */
export async function classifyOAuthHelperProbe(
  timeoutMs = 2000,
): Promise<OAuthHelperProbeResult> {
  let resp: Response
  try {
    resp = await fetch(`${OAUTH_LOCAL_SERVER_URL}/health`, {
      signal: AbortSignal.timeout(timeoutMs),
    })
  } catch (err) {
    return isTimeout(err) ? { outcome: 'timeout' } : { outcome: 'network_error' }
  }
  if (!resp.ok) return { outcome: 'http_error', status: resp.status }
  let body: Partial<OAuthHelperHealth> | null
  try {
    body = (await resp.json()) as Partial<OAuthHelperHealth> | null
  } catch (err) {
    // The budget also covers reading the body.
    if (isTimeout(err)) return { outcome: 'timeout' }
    return { outcome: 'wrong_service', detail: 'not_json' }
  }
  if (body?.service !== OAUTH_HELPER_SERVICE) {
    return { outcome: 'wrong_service', detail: 'other_service' }
  }
  return {
    outcome: 'ok',
    health: {
      status: body.status ?? 'unknown',
      service: body.service,
      ready: body.ready ?? false,
      version: body.version ?? 'unknown',
      source: body.source ?? 'unknown',
    },
  }
}

/**
 * Probe the helper and return its identity, or null when nothing reliant is
 * there.
 *
 * Checking the `service` marker is the point. A bare 200 proves only that
 * SOMETHING holds port 19284 — any other dev server on that port answers a
 * health probe too, and the UI would then offer an OAuth flow that silently
 * fails. Requiring `service === 'reliant'` distinguishes "reliant is here"
 * from "a port is here".
 *
 * Every probe's outcome is recorded (recordOAuthHelperProbe), once per change
 * rather than once per poll, so "why can this user's browser not reach the
 * helper" has an answer without asking them for screenshots.
 */
export async function probeOAuthHelper(
  timeoutMs = 2000,
): Promise<OAuthHelperHealth | null> {
  const result = await classifyOAuthHelperProbe(timeoutMs)
  recordOAuthHelperProbe(result)
  return result.outcome === 'ok' ? result.health : null
}

/** What a provider sign-in's callback receiver hands back. */
export interface OAuthStartResult {
  code: string
  state: string
  redirectUri: string
}

/**
 * Why the helper is not usable from this page. Each has a different next
 * action, which is why they are told apart rather than folded into one
 * "unavailable":
 *
 *  - `no_machine`: the account has no machine at all (OpenOAuthHelper 400,
 *    reason `no_daemon`). Waiting cannot fix it; the user has to install the
 *    desktop app or CLI.
 *  - `machine_offline`: a machine exists but is not answering (503 / reason
 *    `daemon_not_connected`, or the RPC timed out).
 *  - `not_colocated`: the daemon opened its port, but not on THIS computer.
 *  - `not_running`: nothing answered, and no daemon refused either.
 */
export type OAuthHelperProblemReason =
  | 'no_machine'
  | 'machine_offline'
  | 'not_colocated'
  | 'not_running'

export type OAuthHelperOutcome =
  | { ready: true; health: OAuthHelperHealth }
  | { ready: false; reason: OAuthHelperProblemReason }

function classifyOpenFailure(err: unknown): OAuthHelperProblemReason {
  if (hasErrorReason(err, 'no_daemon')) return 'no_machine'
  if (
    hasErrorReason(err, DAEMON_CONNECTING_REASONS) ||
    (err instanceof ConnectError &&
      (err.code === Code.Unavailable || err.code === Code.DeadlineExceeded))
  ) {
    return 'machine_offline'
  }
  return 'not_running'
}

/**
 * Ask the daemon to open its helper port, then confirm it is reachable HERE.
 *
 * This two-step is the co-location test, and neither half works alone. The
 * request goes over the connection the daemon already holds — so it reaches
 * the daemon wherever it is — and the probe is a plain localhost fetch from
 * the browser. If the probe succeeds, the daemon that just opened the port is
 * demonstrably on this machine. If it fails, the daemon is remote: the port it
 * opened is on the wrong host, and an OAuth redirect to `localhost` would
 * never reach it.
 *
 * Returns the helper's identity on success, or the reason it is unusable.
 * Callers that get a failure should fall back to `reliant auth serve` and say
 * which of the reasons it was.
 *
 * On a failed probe the port opened on the remote daemon is released, so a
 * failed probe does not leave a listener behind on someone else's machine.
 */
export async function requestOAuthHelper(
  signal?: AbortSignal,
): Promise<OAuthHelperOutcome> {
  try {
    await openOAuthHelper(window.location.origin, signal)
  } catch (err) {
    // The daemon is unreachable, too old to know the RPC, or refused. Fall
    // back to probing in case a standalone `auth serve` is already running.
    const health = await probeOAuthHelper()
    return health?.ready
      ? { ready: true, health }
      : { ready: false, reason: classifyOpenFailure(err) }
  }

  // The daemon reports success as soon as its listener is bound, but that
  // listener may be on another machine — only this probe can tell.
  const health = await probeOAuthHelper()
  if (!health) {
    void closeOAuthHelper()
    return { ready: false, reason: 'not_colocated' }
  }
  return health.ready
    ? { ready: true, health }
    : { ready: false, reason: 'not_running' }
}

/**
 * Ask the daemon to open its helper port WITHOUT the confirming probe, for a
 * browser that cannot probe (lib/oauth-helper-navigation.ts). Whether the
 * port is on this computer is then settled by the sign-in tab reaching it or
 * not. Returns whether the daemon opened it (so the caller releases it).
 */
export async function openOAuthHelperUnprobed(signal?: AbortSignal): Promise<boolean> {
  try {
    await openOAuthHelper(window.location.origin, signal)
    return true
  } catch {
    // No daemon, or a remote one that cannot help: a `reliant auth serve`
    // on this computer still can.
    return false
  }
}

/** Release the helper port. Safe to call when nothing is open. */
export async function releaseOAuthHelper(): Promise<void> {
  await closeOAuthHelper()
}

/**
 * Start an OAuth flow via the local helper HTTP server.
 * Returns the same shape as the desktop receiver (lib/oauth-desktop.ts) so
 * callers don't need to care which path was used.
 *
 * `helperWindow` is the tab openOAuthHelperWindow opened in the click, where
 * this browser cannot fetch the helper (Safari): the flow then runs as
 * navigations in that tab instead (lib/oauth-helper-navigation.ts). null or
 * absent is the fetch path.
 */
export async function startOAuthViaLocalServer(
  authorizeUrlTemplate: string,
  signal?: AbortSignal,
  helperWindow?: OAuthHelperWindow | null,
): Promise<OAuthStartResult> {
  if (helperWindow) {
    // The panel may have outlived the daemon helper's idle timeout. Renew it
    // for EVERY attempt, after the click opened the tab but before navigation.
    // A refused open still permits a standalone `reliant auth serve`.
    if (helperWindow.window && !signal?.aborted) {
      await openOAuthHelperUnprobed(signal)
    }
    return startOAuthViaNavigation(OAUTH_LOCAL_SERVER_URL, authorizeUrlTemplate, helperWindow, signal)
  }

  let resp: Response
  try {
    resp = await fetch(`${OAUTH_LOCAL_SERVER_URL}/oauth/start`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        authorize_url_template: authorizeUrlTemplate,
      }),
      signal,
    })
  } catch (err) {
    // A user-initiated cancel is not a failure — let it through untouched so
    // callers can tell "I stopped this" from "the helper is gone".
    if (err instanceof DOMException && err.name === 'AbortError') throw err

    // Everything else here is the helper being unreachable: `reliant auth
    // serve` was stopped, or never started. The browser reports that as a bare
    // "Failed to fetch", which tells the user nothing and names no remedy.
    throw new Error(
      'The local OAuth helper is no longer running. Start the daemon on this ' +
        'machine with `reliant daemon start` (it serves the helper), or run ' +
        '`reliant auth serve` on its own, then retry.',
    )
  }

  if (!resp.ok) {
    const body = await resp.json().catch(() => ({ error: 'Unknown error' }))
    throw new Error(body.error || `OAuth start failed (${resp.status})`)
  }

  const body = await resp.json()

  // Normalize snake_case JSON from Go server to camelCase matching the daemon proto
  return {
    code: body.code,
    state: body.state,
    redirectUri: body.redirect_uri,
  }
}

// ─── DaemonService: the daemon's side of the helper ───────────────────────

/**
 * DaemonService on the app's routed transport. Loaded lazily, so importing
 * this module (useOAuthAvailability does, at startup) does not pull in the
 * Connect client graph before a flow actually asks the daemon for something.
 */
async function daemonClient() {
  const [{ connectClient }, { DaemonService }] = await Promise.all([
    import('@/lib/connect'),
    import('@/gen/reliant/v1/daemon_pb'),
  ])
  return connectClient(DaemonService)
}

/**
 * Ask the daemon to open its localhost OAuth helper port for ONE linking
 * session.
 *
 * Returns immediately: it does not block on a human at a consent screen,
 * which is what made the old StartOAuthFlow RPC fail at ~15s in the packaged
 * app.
 *
 * Pair every call with `closeOAuthHelper`. The daemon also closes the port
 * after an idle timeout, but that is the backstop for a UI that never got to
 * ask (a closed tab, a crash) — not the normal path.
 */
async function openOAuthHelper(webOrigin: string, signal?: AbortSignal): Promise<void> {
  const client = await daemonClient()
  await client.openOAuthHelper({ webOrigin }, { signal })
}

/**
 * Release the helper port. Best-effort by design: the caller is usually in a
 * `finally`, and a failure here must not mask the outcome of the flow itself.
 * The daemon's idle timeout covers a missed close.
 */
async function closeOAuthHelper(): Promise<void> {
  try {
    const client = await daemonClient()
    await client.closeOAuthHelper({})
  } catch {
    // Ignored: the idle timeout is the backstop.
  }
}