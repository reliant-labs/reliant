/**
 * What a failed RPC means — and so whether it is a bug report.
 *
 * The transport's error interceptor used to report every ConnectError outside
 * a short list of codes as an exception (to Sentry, then). Three classes of failure
 * reached Sentry that are not defects in the request that failed:
 *
 *  - ABORTED (ELECTRON-74, "missing request message", and every client
 *    timeout in ELECTRON-8X). Once the request's own signal is aborted —
 *    the caller cancelled, a reconnect superseded a stream, the transport's
 *    deadline fired — whatever error the transport produces afterwards is the
 *    abort. connect-web even throws a bare STRING for one of them: aborting a
 *    server stream while an earlier interceptor is still awaiting (the auth
 *    token) makes connect close the request iterable, and the fetch layer then
 *    finds it empty and throws "missing request message". A client timeout is
 *    reported once, as the rate-limited `rpc-timeout` warning, not once per
 *    call it cut off.
 *
 *  - MACHINE WAIT (ELECTRON-AV, 162 events/day from one user). A file, process
 *    or terminal read made while the user's machine is still starting, waking
 *    or suspended fails as Unavailable carrying a daemon-connecting reason
 *    (lib/errorReasons.ts DAEMON_CONNECTING_REASONS). That is a state the UI
 *    renders and retries (useDaemonWait), not a failure; the file tree
 *    reported it on every 2s retry.
 *
 *  - WORKTREE RECOVERING (reliant-web 1ada7020, 591b1445, 2026-11-20). The
 *    machine refused a process list or file read for a moment, while it
 *    finalizes a worktree's recovery (a remove or reclone), and said so with
 *    Unavailable and the worktree_recovering reason. Nothing ran, and the
 *    poll that asked asks again; one finalization reported every poll.
 *
 *  - CONNECTION DROPPED (reliant-web b1cb3d3b, e92e95f3, 2026-12-22). The
 *    machine's connection closed with the request in flight (it slept, or it or
 *    its gateway restarted): Unavailable and the daemon_interrupted reason.
 *
 *  - DEADLINE (2026-10-10, the "[gRPC] Request error" page). The server ran
 *    out of time — most often a daemon command a busy machine did not answer
 *    before the rpc's deadline — and said so with DeadlineExceeded. The server
 *    logs that at WARN, never as a page, because a deadline says "try again";
 *    reporting it here put one exception per poll back into Sentry for a
 *    saturated cloud machine's file tree. The transport's OWN deadline is an
 *    abort, above.
 *
 *  - VERSION SKEW (ELECTRON-B3). A route the reliant API does not serve answers
 *    with a bare HTTP 404, which connect maps to Unimplemented with the message
 *    "HTTP 404". That is an app older than the server (desktop 1.7.16 calling
 *    the retired ChatService/CreateChat) — the fix is an update prompt.
 *
 *  - UPGRADE REQUIRED. The server compared this build's `Reliant-Client`
 *    header with its minimum and refused it: FailedPrecondition with the
 *    reason `upgrade_required`. Not a defect either; the fix is the forced
 *    reload or update (api/versionSkew.ts noteUpgradeRequired).
 *
 *  - NETWORK (reliant-web "TypeError: Failed to fetch", 2026-11-02..06, 64
 *    events across three issues). fetch itself rejected — the device went
 *    offline or to sleep, DNS failed, the connection dropped — so no server
 *    answered at all. That is the user's network, not a defect in the app,
 *    and the SDK's own fetch span already records the failed request. Matched
 *    by the browsers' fetch-rejection messages, not by TypeError alone: a
 *    TypeError an interceptor's own bug throws is still a report.
 *
 *  - OPTIONAL READ (reliant-web 974daf96, 538c6a04, 2026-12-17..22). The call
 *    site marked the read as one it can do without (api/optionalRead.ts), and
 *    the server does not implement it. Only that call, and only Unimplemented.
 *
 * Classification is by code AND reason, never by message alone, so a real
 * Unavailable (server down) or a real Unimplemented sent by a handler still
 * reports.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { isDaemonConnectingError } from "../lib/daemon-errors";
import { ACCOUNT_REQUIRED_REASON } from "../lib/accountRequired";
import { hasErrorReason } from "../lib/errorReasons";

export type RpcFailureKind =
  /** The request was cancelled; the error is a consequence of that. */
  | "aborted"
  /** The account needs a real identity first; the UI asks for one. */
  | "account-required"
  /** A code that describes the caller's input or state, not a defect. */
  | "expected"
  /** A delete whose target was already gone: the state the caller asked for. */
  | "already-absent"
  /** The user's machine is not serving yet; the UI waits on it. */
  | "machine-wait"
  /** The machine refused work for a moment (a worktree's recovery); retryable. */
  | "machine-busy"
  /** The server's deadline passed (a busy machine); retryable, not a defect. */
  | "deadline"
  /** This app calls an RPC the server does not route: the app is out of date. */
  | "version-skew"
  /** The server refused this build as older than its minimum (`upgrade_required`). */
  | "upgrade-required"
  /** fetch rejected before any server answered: the user's network. */
  | "network"
  /** Anything else: worth a report. */
  | "report";

// Connect error codes that are client-side / expected and should NOT be
// reported as errors.
const EXPECTED_CODES: ReadonlySet<Code> = new Set([
  Code.Canceled,
  Code.InvalidArgument,
  Code.NotFound,
  Code.AlreadyExists,
  Code.PermissionDenied,
  Code.Unauthenticated,
  Code.FailedPrecondition,
  Code.Aborted,
  Code.OutOfRange,
  Code.ResourceExhausted,
]);

/**
 * Services whose RPCs a server may legitimately not serve yet, and whose
 * caller probes them and falls back (Settings → Providers asks
 * ProviderAccountService and keeps the single-credential view on
 * Unimplemented). For these ANY Unimplemented is the answer the caller is
 * waiting for, not a defect: the route may be unmounted (the app is newer than
 * the server, so not version skew) or mounted as forge's scaffold stub.
 *
 * control-plane's TestsService and VulnerabilityService answer Unimplemented
 * ("test runs are not configured on this deployment") when the deployment
 * runs without their stores (internal/handlers/tests requireReads). The Tests
 * and Security pages render that as "this control plane doesn't store test
 * runs / report vulnerabilities yet", and the Overview and release surfaces
 * hide their tiles (tests/errors.ts, vulnerabilities/errors.ts
 * "not-configured"). Reported, every visit to a project on such a deployment
 * was an error issue (reliant-web 49ea1812, fbb60d59, f0caae13, fb613140,
 * 366f42eb, 2026-11-23..24).
 */
const PROBED_SERVICES: ReadonlySet<string> = new Set([
  "reliant.v1.ProviderAccountService",
  // A server without project groups: a new chat offers projects only (hooks/project-group-queries).
  "reliant.v1.ProjectGroupService",
  "controlplane.v1.TestsService",
  "controlplane.v1.VulnerabilityService",
]);

/**
 * The same, per procedure, on a service the server does serve: the chat's
 * attached projects (hooks/useChatProjects.ts). An older server answers them
 * with Unimplemented, and the composer then shows the primary project only.
 * That is not an app older than the server, so no update prompt.
 */
const PROBED_PROCEDURES: ReadonlySet<string> = new Set([
  "reliant.v1.ChatService/ListChatProjects",
  "reliant.v1.ChatService/AttachProjectToChat",
  "reliant.v1.ChatService/DetachProjectFromChat",
  // The new chat's machine (hooks/useNewChatMachine): the picker then offers no Automatic.
  "reliant.v1.ChatService/GetNewChatMachine",
]);

/**
 * Deletes for which NotFound means "already gone" — the state the caller asked
 * for, so a success in all but status code. Every startup deleted a retired
 * tour key (`onboarding.current_step`) that most users no longer had, and each
 * NotFound was logged as "[gRPC Client] Request failed" at error level.
 *
 * Listed per procedure, never as a blanket rule for NotFound: a missing row on
 * a read or an update is still news to whoever asked. The error is still
 * thrown — a caller that wants to know the row was absent still can.
 */
const IDEMPOTENT_DELETES: ReadonlySet<string> = new Set([
  "reliant.v1.SettingsService/DeleteSetting",
]);

/** The services this app's own API serves. Other backends version separately. */
const RELIANT_API_SERVICE_PREFIX = "reliant.v1.";

export interface RpcFailureContext {
  serviceTypeName: string;
  /** The rpc's method name (`DeleteSetting`); per-procedure rules need it. */
  methodName?: string;
  /** Whether the request's own abort signal had fired when it failed. */
  signalAborted: boolean;
  /** Whether the call site marked the read optional (api/optionalRead.ts). */
  optionalRead?: boolean;
}

/**
 * True when the server answered a route it does not serve: a bare HTTP 404
 * (connect's message is exactly "HTTP 404" when the body was not a Connect
 * error), as opposed to a handler that deliberately returned Unimplemented.
 */
export function isUnroutedProcedure(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    error.code === Code.Unimplemented &&
    error.rawMessage === "HTTP 404"
  );
}

/**
 * What each browser's fetch rejects with when the request never got an
 * answer: Chromium, Firefox, Safari. fetch rejects with a TypeError for these
 * and for nothing a server can say. Newer Chromium names the host after the
 * message ("Failed to fetch (dash.reliantlabs.io)").
 */
const FETCH_NETWORK_FAILURE_MESSAGES: readonly string[] = [
  "Failed to fetch",
  "NetworkError when attempting to fetch resource.",
  "Load failed",
  "Network request failed",
];

/** True when fetch rejected because the network did not deliver the request. */
export function isFetchNetworkFailure(error: unknown): boolean {
  if (!(error instanceof TypeError)) return false;
  const { message } = error;
  return FETCH_NETWORK_FAILURE_MESSAGES.some(
    (known) => message === known || message.startsWith(`${known} (`),
  );
}

export function classifyRpcFailure(error: unknown, ctx: RpcFailureContext): RpcFailureKind {
  if (ctx.signalAborted) return "aborted";
  if (isFetchNetworkFailure(error)) return "network";
  if (!(error instanceof ConnectError)) return "report";
  // By reason, whatever the code: it is a state the UI renders (the identity
  // modal), and must not depend on the server's choice of status code.
  if (hasErrorReason(error, ACCOUNT_REQUIRED_REASON)) {
    return "account-required";
  }
  // By reason too, and before the expected codes: the refusal is a
  // FailedPrecondition, which on its own would read as the caller's state.
  if (hasErrorReason(error, "upgrade_required")) {
    return "upgrade-required";
  }
  if (
    error.code === Code.NotFound &&
    IDEMPOTENT_DELETES.has(`${ctx.serviceTypeName}/${ctx.methodName ?? ""}`)
  ) {
    return "already-absent";
  }
  if (EXPECTED_CODES.has(error.code)) return "expected";
  if (error.code === Code.Unimplemented && ctx.optionalRead) return "expected";
  if (error.code === Code.Unimplemented && PROBED_SERVICES.has(ctx.serviceTypeName)) {
    return "expected";
  }
  if (
    error.code === Code.Unimplemented &&
    PROBED_PROCEDURES.has(`${ctx.serviceTypeName}/${ctx.methodName ?? ""}`)
  ) {
    return "expected";
  }
  if (
    error.code === Code.Unavailable &&
    (isDaemonConnectingError(error) || hasErrorReason(error, "daemon_interrupted"))
  ) {
    return "machine-wait";
  }
  if (error.code === Code.Unavailable && hasErrorReason(error, "worktree_recovering")) {
    return "machine-busy";
  }
  if (error.code === Code.DeadlineExceeded) return "deadline";
  if (
    ctx.serviceTypeName.startsWith(RELIANT_API_SERVICE_PREFIX) &&
    isUnroutedProcedure(error)
  ) {
    return "version-skew";
  }
  return "report";
}
