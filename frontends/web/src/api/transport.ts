/**
 * The interceptor chain every Connect transport in the app runs.
 *
 * The transports themselves — one per backend route — are built in
 * `src/lib/connect.ts`, and every one of them calls `buildInterceptors(...)`.
 * They used to be built in three places with three inline chains, and they
 * drifted: the control-plane one attached only auth + upgrade, so the project
 * picker's "Resume daemon" failure surfaced as a raw toast instead of the
 * UpgradeRequiredModal. One factory makes that drift mechanically impossible.
 *
 * The chain composes forge's web runtime (`@reliantlabs/forge-web-runtime`)
 * with reliant's own interceptors. The order is:
 *   error-normalize → release → org-snapshot → observability reads → timeout → auth
 *     → missing-token → client-version → daemon-last-seen → trace
 *     → error-logging → upgrade-modal → machine-wake → 401-signout → write-owner
 * (error-normalize and auth are the runtime's; client-version and
 * daemon-last-seen only on reliant api-server transports, observability reads
 * only on control-plane ones — see TransportBackend; trace is the runtime's).
 *
 * Why this order:
 *   - error-normalize outermost so EVERY failure a caller sees — a server
 *     error, the deadline's own DeadlineExceeded, an abort — is the runtime's
 *     `ConnectClientError`, the type the generated hooks declare. It is a
 *     ConnectError subclass with the numeric `.code`, metadata and details
 *     intact, so the `instanceof ConnectError` call sites keep working; it adds
 *     `.reason` / `.codeName` / `.status` / `.retryable` / `.traceId`, and its
 *     `.message` drops connect's "[code] " prefix (`rawMessage` is unchanged).
 *     Being a runtime interceptor, it also records the open interaction (or
 *     the caller's span) at call entry, before auth's await, so a call held
 *     there while the user opens something else stays in the interaction it
 *     started under (lib/chatOpenInteraction). An app interceptor that awaits
 *     must never go above it without `interactionContextInterceptor()` first;
 *   - org snapshots synchronously before any auth await or timeout replacement:
 *     an operation started in A cannot become a write in B after a switch.
 *     Explicit caller orgs win; no selection stays unset across retries.
 *     Authed routes only, since an unauthenticated call has no org;
 *   - the observability read stage (obsInterceptors.ts: quota guard, read
 *     queue, Forge-Poll) holds a ClickHouse read until the page's read queue
 *     gives it a slot. Inside error-normalize, so a quota refusal reaches
 *     callers typed; after the org snapshot, so the read names the org it was
 *     asked in and an org page still resolving holds no slot; ahead of the
 *     deadline, the token and the trace, so the wait for a slot is not counted
 *     against the read's timeout or in its span;
 *   - timeout bounds the remaining lifecycle (incl. retries through inner
 *     interceptors) without recapturing the operation's org;
 *   - auth attaches the bearer before the trace stage;
 *   - daemon-last-seen header is independent of auth ordering but cheap to
 *     leave just after auth;
 *   - trace stamps the W3C traceparent; the span it names is the HyperDX
 *     SDK's fetch span, opened below this chain, so it covers network time;
 *   - errorInterceptor logs/reports the failure (lib/errorReporting) — sees
 *     the real failure the inner stages raise;
 *   - upgradeInterceptor opens the modal on ResourceExhausted + reason header
 *     before propagating;
 *   - machineWakeInterceptor records a machine the server woke for the request
 *     (DaemonWaking detail) so every machine wait says "Waking up…", then
 *     propagates;
 *   - unauthInterceptor (401 → one refresh, else one sign-out) lives innermost so it doesn't gobble
 *     the timeout's DeadlineExceeded or the upgrade's ResourceExhausted.
 *   - writeOwnerInterceptor (writeOwner.ts) is innermost of all, so a write
 *     bound to an account is checked against the credential on the request
 *     that actually leaves, including unauthInterceptor's re-sends.
 *
 * Setting `withAuth: false` skips the auth stages, `unauthInterceptor`
 * (a 401 with no session would loop) and the write-owner check. All other
 * interceptors stay on so the unauth transport still gets timeouts, tracing,
 * error reporting, and the upgrade modal — drift gone.
 */

import { ConnectError, Code, createContextKey, createContextValues } from "@connectrpc/connect";
import type { ContextValues, Interceptor } from "@connectrpc/connect";
import {
  authInterceptor as runtimeAuthInterceptor,
  errorNormalizeInterceptor,
  releaseInterceptor,
  traceInterceptor,
} from "@reliantlabs/forge-web-runtime/interceptors";
import { reportError, reportFailure, reportTypedFailure } from "../lib/errorReporting";
import { noteRpcFailureDecided } from "../lib/handledRpcFailures";
import { logger } from "../lib/logger";
import { getAuthTokenProvider } from "./authProvider";
import { isForgeAuth } from "../lib/auth/forge-api";
import { upgradeInterceptor } from "./upgradeInterceptor";
import { orgInterceptor } from "./orgInterceptor";
import { signupAttributionInterceptor } from "./signupAttribution";
import { machineWakeInterceptor } from "./machineWakeInterceptor";
import { createDeadlineInterceptor, type StalledCalls } from "./rpcDeadline";
import { waitsOnUpstream } from "./upstreamCalls";
import { writeOwnerInterceptor } from "./writeOwner";
import { isReadSlotProcedure } from "../services/controlPlane/observability/readSlots";
import { obsReadInterceptor } from "../services/controlPlane/observability/obsInterceptors";
import { classifyRpcFailure } from "./rpcErrorPolicy";
import { optionalReadKey } from "./optionalRead";
import { noteUpgradeRequired, noteVersionSkew } from "./versionSkew";
import { clientHeaderValue, upgradeRequiredInfo } from "../lib/clientVersion";
import { pageActivity } from "../lib/pageActivity";
import {
  DEFAULT_GRPC_TIMEOUT_MS,
  CHAT_OPERATION_TIMEOUT_MS,
  MCP_OPERATION_TIMEOUT_MS,
  UPLOAD_TIMEOUT_MS,
  WORKTREE_OPERATION_TIMEOUT_MS,
  OAUTH_TIMEOUT_MS,
  OAUTH_EXCHANGE_TIMEOUT_MS,
  PROVIDER_VALIDATION_TIMEOUT_MS,
} from "../lib/constants";
import { authPath } from "@/lib/paths";

// Re-export the upgrade interceptor through this module so tests / callers
// have one obvious place to look.
export { upgradeInterceptor };

// ─── Daemon last-seen header ─────────────────────────────────────────
// Module-level state set by globalUpdatesStore to avoid circular imports.
let _daemonLastSeen: number | null = null;
/** Called by globalUpdatesStore when a DAEMON_HEARTBEAT event arrives. */
export function setDaemonLastSeen(unixSeconds: number): void {
  _daemonLastSeen = unixSeconds;
}

// ─── Current base URL (for error logging context) ────────────────────
let _currentBaseURL: string | null = null;
export function setCurrentBaseURL(url: string | null): void {
  _currentBaseURL = url;
}

// Attaches x-daemon-last-seen header so the server can skip the
// IsDaemonOnline DB query when the daemon was recently seen.
//
// Only the reliant api-server reads it (internal/grpc/interceptors/auth.go),
// so only its transports carry it — see TransportBackend. Its CORS allow-list
// must name it; internal/grpc/cors_web_client_test.go enforces that.
const daemonLastSeenInterceptor: Interceptor = (next) => async (req) => {
  if (_daemonLastSeen !== null) {
    req.header.set("x-daemon-last-seen", String(_daemonLastSeen));
  }
  return await next(req);
};

// Reliant-Client names this build to the reliant api-server (lib/clientVersion):
// `web/<version>` or `desktop/<version>`. The server refuses a build older
// than its minimum with `upgrade_required`, and can refuse a call that names
// no build at all, so every reliant.v1 call carries it, streams included.
// Only reliant api-server transports: the control-plane platform-api's CORS
// allow-list does not name it, and a header the preflight does not allow
// fails every call that carries it. The reliant api-server's list must name
// it (internal/grpc/cors_web_client_test.go enforces that; it reads this
// same-file const).
export const RELIANT_CLIENT_HEADER = "Reliant-Client";

// Reliant-Time-Zone is the browser's IANA zone: how the server learns a
// person's time zone when they have not set one (the `timezone` setting, which
// a `timezone: owner` schedule runs in). Only reliant api-server transports,
// like Reliant-Client, whose CORS allow-list names it.
export const TIME_ZONE_HEADER = "Reliant-Time-Zone";

function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}

const clientVersionInterceptor: Interceptor = (next) => async (req) => {
  req.header.set(RELIANT_CLIENT_HEADER, clientHeaderValue());
  const timeZone = browserTimeZone();
  if (timeZone) req.header.set(TIME_ZONE_HEADER, timeZone);
  return await next(req);
};

// Forge-Via names this client to the control plane's activity stream
// (forge/pkg/activity): a change made here reads "sean promoted v1.7.44 via
// Console", where the same change from `reliant forge` reads "via CLI". The
// control-plane platform-api admits it cross-origin (forge's default CORS
// allow list, forge >= #966); the reliant api-server does not read it, so it
// is never sent there.
export const FORGE_VIA_HEADER = "Forge-Via";

const forgeViaInterceptor: Interceptor = (next) => async (req) => {
  req.header.set(FORGE_VIA_HEADER, "console");
  return await next(req);
};

// Bearer token: the runtime's auth interceptor, fed by reliant's token source.
//
// The token source is pluggable — see `api/authProvider.ts`. The default
// provider reproduces the historical inline behavior (API key from
// localStorage first, then the Supabase session, with Supabase imported
// lazily to break the `supabase → devAuth (grpc-unauth) → connect → transport`
// cycle). Native shells and embedders swap in their own provider at bootstrap.
// It is read on every request, so a provider swapped after the transports were
// built still applies.
const authInterceptor: Interceptor = runtimeAuthInterceptor({
  getToken: () => getAuthTokenProvider().getToken(),
});

// The runtime attaches the token silently. A request that goes out with NO
// token is the one worth a line — it names the attach miss that precedes a
// spurious 401 (see unauthInterceptor) — so reliant keeps it, right after.
const missingTokenInterceptor: Interceptor = (next) => async (req) => {
  // forge mode sends no token by design: the session cookie is the credential.
  if (!req.header.has("Authorization") && !isForgeAuth()) {
    logger.warn("[gRPC Client] No auth token available for request:", {
      method: req.method.name,
      isElectron: typeof window !== "undefined" ? !!window.electronAPI : false,
    });
  }
  return await next(req);
};

// Every failure leaves the chain as the runtime's typed ConnectClientError —
// see the module comment for why this is outermost.
const normalizeInterceptor: Interceptor = errorNormalizeInterceptor({});

/**
 * The release handshake (the forge runtime's releaseInterceptor): sends the
 * release this page loaded (config.js FORGE_RELEASE, x-forge-release) to a
 * forge service, so the environment's Live client releases card counts it,
 * and reloads once when a service refuses it as older than its floor
 * (client_outdated). Directly inside error-normalize, where the runtime's own
 * chain puts it, so it reads the service's raw error metadata.
 *
 * reload "off": a release mismatch is only recorded. NewBuildPrompt and the
 * out-of-date modal (api/versionSkew.ts) already own "a newer Reliant is
 * out"; a second prompt would say it twice. Same-origin only (the runtime's
 * default): a production build calls both servers cross-origin, and a header
 * a server's CORS preflight does not admit blocks every RPC
 * (x-daemon-last-seen did, transport.test.ts). Sending it cross-origin waits
 * on every server this page calls admitting X-Forge-Release.
 * Exported for the chain-shape test.
 */
export const releaseStage: Interceptor = releaseInterceptor({ reload: "off" });

/** The observability read stage (obsInterceptors.ts), on control-plane transports only. Exported for the chain-shape test. */
export const obsReadStage: Interceptor = obsReadInterceptor();

// Methods that need longer timeouts (0 = no timeout, handled by streaming layer).
// Keys are bare method names and must name a real rpc: a key that matches
// nothing silently leaves the method on the 10s default (transport.test.ts
// fails on one). Exported for that test.
export const LONG_TIMEOUT_METHODS: Record<string, number> = {
  // Chat operations that involve workflows - initial setup can take time
  StartChat: CHAT_OPERATION_TIMEOUT_MS,
  SendMessage: CHAT_OPERATION_TIMEOUT_MS,
  // MCP operations - external process startup can be slow
  InstallServer: MCP_OPERATION_TIMEOUT_MS,
  RestartServer: MCP_OPERATION_TIMEOUT_MS,
  UpdateServerConfig: MCP_OPERATION_TIMEOUT_MS,
  UninstallServer: MCP_OPERATION_TIMEOUT_MS,
  // Attachments - the whole file rides in one unary body (base64 in JSON), so
  // the time is the link's upload/download speed, not the server's. This was
  // keyed `Upload`, which no rpc is named, so UploadAttachment ran on the 10s
  // default: on 2026-11-27 four photo uploads from an iPhone were aborted at
  // ~10s with no request ever reaching the api-server.
  UploadAttachment: UPLOAD_TIMEOUT_MS,
  GetAttachment: UPLOAD_TIMEOUT_MS,
  // Worktree operations - involve git commands and copied files that can exceed 30s
  CreateWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  DeleteWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  ArchiveWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  UnarchiveWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  ImportWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  DiscoverWorktrees: WORKTREE_OPERATION_TIMEOUT_MS,
  RecreateWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  GetWorktreeChanges: WORKTREE_OPERATION_TIMEOUT_MS,
  GetWorktreeGitStatus: WORKTREE_OPERATION_TIMEOUT_MS,
  GetWorktreeCommits: WORKTREE_OPERATION_TIMEOUT_MS,
  ListWorktreeRepoStatuses: WORKTREE_OPERATION_TIMEOUT_MS,
  StageFiles: WORKTREE_OPERATION_TIMEOUT_MS,
  UnstageFiles: WORKTREE_OPERATION_TIMEOUT_MS,
  CommitWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  PushWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  PullWorktree: WORKTREE_OPERATION_TIMEOUT_MS,
  GetWorktreePR: WORKTREE_OPERATION_TIMEOUT_MS,
  CreateWorktreePR: WORKTREE_OPERATION_TIMEOUT_MS,
  RevertFiles: WORKTREE_OPERATION_TIMEOUT_MS,
  // OAuth flows — no timeout, user can take as long as needed (cancelled via AbortController)
  StartOAuthFlow: OAUTH_TIMEOUT_MS,
  // StartOAuthSignIn blocks on the SAME thing: the backend opens the system
  // browser and waits for the user to finish signing in with the provider. It
  // was missing here, so it inherited the 10s default and aborted while the
  // user was still on the provider's consent screen.
  StartOAuthSignIn: OAUTH_TIMEOUT_MS,
  // OAuth token exchange - external network call
  CompleteClaudeOAuth: OAUTH_EXCHANGE_TIMEOUT_MS,
  CompleteCodexOAuth: OAUTH_EXCHANGE_TIMEOUT_MS,
  CompleteAntigravityOAuth: OAUTH_EXCHANGE_TIMEOUT_MS,
  // Provider API key validation - external network call
  ValidateProviderAPIKey: PROVIDER_VALIDATION_TIMEOUT_MS,
  AddProviderAPIKey: PROVIDER_VALIDATION_TIMEOUT_MS,
  // Control-plane CloneRepo: NATS request/reply to the daemon with a 60s
  // server-side timeout (gitcredential.svc.Clone), then a real `git clone`
  // subprocess on large repos. WORKTREE_OPERATION_TIMEOUT_MS gives headroom
  // above that 60s floor rather than introducing a third "git op" constant.
  CloneRepo: WORKTREE_OPERATION_TIMEOUT_MS,

  // Streaming methods should not have client-side timeout
  // These are server-streaming RPCs that manage their own lifecycle via AbortController
  StreamUserUpdates: 0,
  StreamChatUpdates: 0,
  StreamProcessOutput: 0,
  StreamOrgUpdates: 0,
};

/**
 * Budgets keyed by FULLY-QUALIFIED procedure (`<service typeName>/<method>`).
 *
 * Separate from LONG_TIMEOUT_METHODS because that map is keyed by the bare
 * method name, and forge's names are not unique: `PlanDeploy` is also a
 * control-plane DeployService read that should stay on the short default.
 *
 * WHY FORGE NEEDS THESE. Each ForgeService call runs a `forge` subprocess on the
 * user's daemon with its own 15–110s budget (internal/handlers/forge/forge.go).
 * Without an entry here this transport aborted them at 10s — `forge env status`
 * on control-plane takes about 5s cold and more under load — and the
 * api-server, seeing the request cancelled, answered with an empty UNREACHABLE
 * reply that the UI then rendered as "this project has no forge.yaml". These
 * mirror the server's ForgeRPCDeadlines: dispatch budget plus the 5s headroom.
 */
const FORGE = "reliant.v1.ForgeService";
const PROCEDURE_TIMEOUTS: Record<string, number> = {
  [`${FORGE}/GetTopology`]: 115_000,
  [`${FORGE}/VerifyEnv`]: 80_000,
  [`${FORGE}/ListSecrets`]: 35_000,
  [`${FORGE}/GetEnvStatus`]: 80_000,
  [`${FORGE}/GetEnvShape`]: 80_000,
  [`${FORGE}/PlanPromote`]: 25_000,
  [`${FORGE}/ApplyPromote`]: 50_000,
  [`${FORGE}/PlanDeploy`]: 105_000,
  [`${FORGE}/StartDeployPlan`]: 115_000,
  [`${FORGE}/StartDeploy`]: 115_000,
  [`${FORGE}/GetDeployStatus`]: 20_000,
  // A replay page is up to 16 MiB of events (the console asks for 4 MiB),
  // base64 inside JSON: on a slow link the 10s default aborts it mid-body.
  "controlplane.v1.RumService/GetSessionReplay": 60_000,
  // Every environment row carries its whole declared shape (alert rules'
  // SQL included) and, on Live, its current bundle: control-plane's two prod
  // environments are ~1 MB of JSON. The server answers in ~0.3s, but with a
  // few console tabs loading at once the 10s default aborted the body
  // (2026-11-01), and the roster then read as "no environments".
  "controlplane.v1.DeployService/GetLiveView": 30_000,
  "controlplane.v1.DeployService/ListEnvironments": 30_000,
  // Ordinary file commands on the user's machine. Each is the server's
  // deadline (file_system.FileSystemRPCDeadlines) plus 5s, so its classified
  // answer arrives first. At the 10s default a busy machine's file tree was
  // aborted here with 25s of the server's budget left (prod, 2026-12-15..22).
  "reliant.v1.FileSystemService/GetFileTree": 40_000,
  "reliant.v1.FileSystemService/GetFileContent": 50_000,
  "reliant.v1.FileSystemService/SaveFileContent": 40_000,
  "reliant.v1.FileSystemService/GetFileMetadata": 50_000,
  "reliant.v1.FileSystemService/GetFilePreviewInfo": 50_000,
  "reliant.v1.FileSystemService/GetFilePreview": 110_000,
  "reliant.v1.FileSystemService/CreateFileOrFolder": 40_000,
  "reliant.v1.FileSystemService/DeleteFileOrFolder": 40_000,
  "reliant.v1.FileSystemService/CopyFile": 40_000,
  "reliant.v1.FileSystemService/SearchFiles": 70_000,
  "reliant.v1.FileSystemService/ReplaceInFiles": 70_000,
  "reliant.v1.FileSystemService/DownloadFile": 110_000,
  // Files tab uploads (api/fileUpload.ts). A chunk is up to 1 MiB of request
  // body on the user's uplink, and a commit can copy a 2 GiB file across
  // filesystems on the machine: at the 10s default a slow link or a big
  // commit was aborted here while the server was still working. These mirror
  // the server's deadlines (file_system.FileSystemRPCDeadlines) plus 5s; the
  // server's all fit the gateway's 110s FileSystemService route
  // (control-plane#3731).
  "reliant.v1.FileSystemService/BeginFileUpload": 45_000,
  "reliant.v1.FileSystemService/UploadFileChunk": 65_000,
  "reliant.v1.FileSystemService/CommitFileUpload": 110_000,
  "reliant.v1.FileSystemService/AbortFileUpload": 35_000,
  "reliant.v1.FileSystemService/GetFileUploadStatus": 35_000,
  // Files tab downloads (api/fileDownload.ts). A piece is up to 1 MiB of
  // response body on the user's downlink, and preparing a folder archive
  // walks the whole folder on the machine first: at the 10s default a slow
  // link or a big folder was aborted here while the server was still
  // working. These mirror the server's budgets plus 5s, as the uploads do.
  "reliant.v1.FileSystemService/ReadFileRange": 50_000,
  "reliant.v1.FileSystemService/PrepareFolderArchive": 65_000,
  "reliant.v1.FileSystemService/GetFolderArchiveStatus": 20_000,
  "reliant.v1.FileSystemService/ReleaseFolderArchive": 35_000,
  // The Files tab's Machine view (MachineBrowser): one directory read plus a
  // stat of each entry, anywhere on the machine (a network mount, a 5000-entry
  // folder). The server allows 20s (file_system.FileSystemRPCDeadlines); this
  // is that plus 5s, so the server's classified answer arrives first.
  "reliant.v1.FileSystemService/ListMachineDirectory": 25_000,
  // The quick file open's candidates (api/fileSystem.ts listFilePaths): a walk
  // of the whole workspace, up to 100k paths back. The server allows 65s
  // (file_system.FileSystemRPCDeadlines); this is that plus 5s.
  "reliant.v1.FileSystemService/ListFilePaths": 70_000,
};

/**
 * What a console ClickHouse read (readSlots.ts) waits for. The server lets
 * one run up to the gateway's 15s (the prod route has no timeout policy, so
 * Envoy's default ends it at 15.0s), and the 10s default threw away reads
 * that were about to answer: on 2026-11-03 the Overview's ListWorkloads was
 * cut at 10.0s while platform-api finished in 9.4-11.0s, so Services, Jobs
 * and "Needs attention" never loaded. Just under the gateway, so a read that
 * cannot answer in time ends here, as a timeout the page explains and does not
 * retry, rather than as a dropped connection that is retried once.
 */
export const OBS_READ_TIMEOUT_MS = 14_000;

/**
 * A budget one caller sets for one call, in its `contextValues`, over the
 * tables above. For a call whose time is its payload's size on the user's
 * link, which no per-method constant fits: a 60s upload budget is a 300 KB
 * photo on a weak phone link and a 50 MB file only on a fast one
 * (hooks/attachment-queries.ts uploadBudgetMs).
 */
export const rpcBudgetKey = createContextKey<number | undefined>(undefined, {
  description: "this call's client-side budget in ms, over the per-method table",
});

/** Set one call's client-side budget (see rpcBudgetKey). */
export function withRpcBudget(values: ContextValues | undefined, budgetMs: number): ContextValues {
  const next = values ?? createContextValues();
  next.set(rpcBudgetKey, budgetMs);
  return next;
}

/** The client-side budget for one RPC. Exported for the transport tests. */
export function timeoutForProcedure(
  serviceTypeName: string,
  methodName: string,
  contextValues?: ContextValues,
): number {
  const callBudget = contextValues?.get(rpcBudgetKey);
  if (callBudget !== undefined && callBudget > 0) return callBudget;
  return (
    PROCEDURE_TIMEOUTS[`${serviceTypeName}/${methodName}`] ??
    (isReadSlotProcedure(serviceTypeName, methodName) ? OBS_READ_TIMEOUT_MS : undefined) ??
    LONG_TIMEOUT_METHODS[methodName] ??
    DEFAULT_GRPC_TIMEOUT_MS
  );
}

// ─── Deadlines (active time) and stranded-request recovery ───────────
// See rpcDeadline.ts. In short: a call's budget is measured in time the page
// was visible and running, a read stranded across a sleep / network change /
// dead connection is replaced with a fresh request instead of waiting out its
// timer, and a fast read with no answer by STALL_RETRY_MS is hedged with a
// second request (the first answer wins).
//
// During the 2026-07-09 incident a hung daemon command (worktree.git_changes)
// left GetWorktreeChanges pending and every later unary RPC queued behind it
// with nothing in the console until the first timeout. The timeout handler
// therefore prints a snapshot of every in-flight unary RPC, so a single
// console line identifies the wedge.

export { formatInFlight } from "./rpcDeadline";

// Rate-limit rpc-timeout reports: a wedged connection times out many
// queued RPCs in a burst, and each event would carry the same diagnostic
// snapshot — one event per minute captures the incident without flooding.
// This warning is the ONE report of a client timeout; errorInterceptor does
// not also capture each timed-out call as an exception (ELECTRON-8X was one
// incident reported thirteen times).
const RPC_TIMEOUT_REPORT_INTERVAL_MS = 60_000;
let _lastRpcTimeoutReportAt = 0;

function reportRpcTimeout(
  method: string,
  timeoutMs: number,
  diagnostics: string,
): void {
  logger.error(
    `[gRPC Client] ${method} timed out after ${timeoutMs}ms of active time — ${diagnostics}`,
  );
  const now = Date.now();
  if (now - _lastRpcTimeoutReportAt < RPC_TIMEOUT_REPORT_INTERVAL_MS) return;
  _lastRpcTimeoutReportAt = now;
  // A no-op until browser telemetry is running, and it never starts in dev
  // (lib/errorReporting.ts), so this only reports from deployed builds.
  //
  // THE MESSAGE IS THE ISSUE'S IDENTITY: the pipeline groups a handled failure
  // by it, so it names only the method and its budget. The in-flight snapshot
  // differs on every timeout (which calls, in which order, how old), and in
  // the message it opened a new issue, and fired NewIssue, for each variant:
  // control-plane prod, 2026-11-03..05, one slow ListWorkloads/GetServiceOverview
  // read was seven issues and seven NewIssue alerts, four firing at once. It
  // travels as an attribute on the event, where the console still shows it.
  //
  // THE TYPE IS THE CLASS: RpcTimeout tells the control plane this is a
  // client-side timeout, whose issue pages only once a second browser session
  // has hit it (owner decision, 2026-11-18). One slow tab is latency the
  // server already records, or a dead connection.
  reportTypedFailure(RPC_TIMEOUT_TYPE, `rpc-timeout: ${method} after ${timeoutMs}ms`, {
    "rpc.method": method,
    "rpc.timeout_ms": timeoutMs,
    "rpc.in_flight": diagnostics,
    "rpc.classification": "client_timeout",
  });
}

// Exception types of the client-side timeouts: the control plane recognises
// them by these names (control-plane internal/alerting/issues_client_timeout.go).
export const RPC_TIMEOUT_TYPE = "RpcTimeout";
export const RPC_STALL_TYPE = "RpcStall";
/** A stall's message, and so its issue's identity: no method, count or age in it. */
export const RPC_STALL_MESSAGE = "connection stalled";

// Stalls are rate-limited like timeouts, separately: a stall is a different
// incident from a lone slow call a moment before it.
let _lastRpcStallReportAt = 0;

/**
 * One report for calls that hung together (rpcDeadline's stall grouping):
 * the connection under them stalled, so no one method is to blame. Prod,
 * 2026-11-18: four calls of one tab hung together and the first to run out of
 * budget, ListDeployAttempts, was blamed though the server answered it in 22ms.
 *
 * A stall that began as the page came back from being hidden, asleep or
 * offline is logged and not reported: the connection died while the page was
 * away, which is nobody's defect. If the server really stopped answering, the
 * calls that follow stall too, and those are reported.
 */
function reportRpcStall(stall: StalledCalls): void {
  if (stall.afterResume) {
    logger.warn(
      `[gRPC Client] connection was dead when the page came back: ${stall.methods.length} calls hung together ` +
        `(${stall.methods.join(", ")}) — ${stall.diagnostics}`,
    );
    return;
  }
  logger.error(
    `[gRPC Client] connection stalled: ${stall.methods.length} calls hung together (${stall.methods.join(", ")}); ` +
      `${stall.method} ran out of its ${stall.budgetMs}ms first — ${stall.diagnostics}`,
  );
  const now = Date.now();
  if (now - _lastRpcStallReportAt < RPC_TIMEOUT_REPORT_INTERVAL_MS) return;
  _lastRpcStallReportAt = now;
  // One issue for every stall, whichever calls it caught: the methods are the
  // event's attributes, never its message.
  reportTypedFailure(RPC_STALL_TYPE, RPC_STALL_MESSAGE, {
    "rpc.stalled_methods": stall.methods.join(","),
    "rpc.stalled_count": stall.methods.length,
    "rpc.first_timeout_method": stall.method,
    "rpc.timeout_ms": stall.budgetMs,
    "rpc.longest_silent_ms": Math.round(stall.longestSilentMs),
    "rpc.in_flight": stall.diagnostics,
    "rpc.classification": "client_stall",
  });
}

const deadline = createDeadlineInterceptor({
  timeoutFor: timeoutForProcedure,
  activity: pageActivity,
  onTimeout: reportRpcTimeout,
  onStall: reportRpcStall,
  waitsOnUpstream,
  onReplace: (method, why, diagnostics) => {
    logger.warn(
      `[gRPC Client] ${method} replaced with a fresh request (${why}) — ${diagnostics}`,
    );
  },
});

/** Snapshot of currently in-flight unary RPCs, oldest first. */
export function describeInFlight(): string {
  return deadline.describeInFlight();
}

const timeoutInterceptor: Interceptor = deadline.interceptor;

// Trace propagation is the forge web runtime's: it writes a valid W3C
// `traceparent` on every request (waiting, bounded, for browser telemetry to
// finish starting so the call goes through the SDK's patched fetch). The span
// itself is the HyperDX SDK's fetch span, so one RPC is one browser span whose
// context the interceptor and the SDK agree on.
export const traceStage: Interceptor = traceInterceptor();

// Warn when a unary RPC takes at least this long. Streams are excluded —
// their duration is the lifetime of the subscription, not a latency.
//
// No method is exempted: a survey of 40k logged durations found none that is
// slow BY DESIGN (no unary long-polls). The slowest, GetWorkflowExecutions,
// exceeded this on 127 of 148 calls with a p50 of 1.9s — that is a real
// latency problem worth surfacing, not a poll to filter out. If a genuine
// unary long-poll is added later, exempt it here by name and say why.
const SLOW_REQUEST_THRESHOLD_MS = 1000;

// Error logging interceptor. What counts as a reportable failure is decided in
// rpcErrorPolicy.ts; this only acts on the verdict.
const errorInterceptor: Interceptor = (next) => async (req) => {
  const startTime = Date.now();
  try {
    const result = await next(req);
    const duration = Date.now() - startTime;
    if (!req.stream && duration >= SLOW_REQUEST_THRESHOLD_MS) {
      logger.warn("[gRPC Client] Slow request", {
        service: req.service.typeName,
        method: req.method.name,
        durationMs: duration,
      });
    }
    return result;
  } catch (error) {
    // Decided here, once: whatever a caller logs about it later is a log line
    // (lib/handledRpcFailures.ts), not a second report.
    noteRpcFailureDecided(error);
    const duration = Date.now() - startTime;
    const kind = classifyRpcFailure(error, {
      serviceTypeName: req.service.typeName,
      methodName: req.method.name,
      signalAborted: req.signal.aborted,
      // Hand-built requests in tests carry no contextValues at all.
      optionalRead: req.contextValues?.get(optionalReadKey),
    });
    const context = {
      service: req.service.typeName,
      method: req.method.name,
      durationMs: duration,
      errorMessage: error instanceof Error ? error.message : String(error),
      errorCode: (error as { code?: unknown })?.code,
    };

    if (kind === "aborted") {
      // Not a failure: the abort is the cause, and its owner (the caller, a
      // superseding reconnect, the deadline) already knows. Surface it as the
      // cancellation it is — connect-web can throw a bare string here.
      logger.debug("[gRPC Client] Request aborted", context);
      throw error instanceof ConnectError ? error : ConnectError.from(req.signal.reason ?? error);
    }
    if (kind === "account-required") {
      logger.info("[gRPC Client] Account required", context);
      throw error;
    }
    if (kind === "upgrade-required") {
      // This build is below the server's minimum: the forced reload/update
      // prompt is the remedy, reported once per session by versionSkew.
      logger.warn("[gRPC Client] Server requires a newer app version", context);
      noteUpgradeRequired("refused", upgradeRequiredInfo(error));
      throw error;
    }
    if (kind === "already-absent") {
      // An idempotent delete found nothing to delete: the caller's goal
      // holds. Still thrown, so a caller that cares can tell.
      logger.debug("[gRPC Client] Delete target already absent", context);
      throw error;
    }
    if (kind === "machine-wait") {
      logger.info("[gRPC Client] Machine not serving yet", context);
      throw error;
    }
    if (kind === "machine-busy") {
      // The machine refused for a moment and nothing ran; the caller's next
      // poll or retry is the remedy.
      logger.info("[gRPC Client] Machine refused work for a moment", context);
      throw error;
    }
    if (kind === "network") {
      // No server answered; the SDK's fetch span records the failed request.
      logger.warn("[gRPC Client] Network failure", context);
      throw error;
    }
    if (kind === "deadline") {
      // Retryable, and the server already logged it at WARN. Visible here
      // too, but not an exception: the caller's retry is the remedy.
      logger.warn("[gRPC Client] Server deadline exceeded", context);
      throw error;
    }

    if (
      error instanceof ConnectError &&
      error.code === Code.Unauthenticated &&
      !req.header.has(AUTH_HEADER)
    ) {
      // Sent with no credentials (a signed-out page): the 401 is the answer,
      // and missingTokenInterceptor already warned. A 401 that carried a
      // token still falls through to the error log below.
      logger.debug("[gRPC Client] Unauthenticated request without a token", context);
      throw error;
    }

    logger.error("[gRPC Client] Request failed:", {
      ...context,
      baseUrl: _currentBaseURL,
      isElectron: typeof window !== "undefined" ? !!window.electronAPI : false,
      protocol:
        typeof window !== "undefined" ? window.location.protocol : undefined,
      error,
      errorName: (error as { name?: unknown })?.name,
      errorCause: (error as { cause?: unknown })?.cause,
    });

    if (kind === "version-skew") {
      noteVersionSkew(req.service.typeName, req.method.name);
    } else if (kind === "report") {
      reportError(error, {
        grpc_service: req.service.typeName,
        grpc_method: req.method.name,
        grpc_code: error instanceof ConnectError ? Code[error.code] : "unknown",
        base_url: _currentBaseURL ?? undefined,
        duration_ms: duration,
      });
    }

    throw error;
  }
};

// Recovery from a token the backend rejected.
//
// When a token expires (or was minted by a different Supabase project, or the
// user was deleted, or signing keys rotated), EVERY request in flight carries
// it, so a burst of 401s arrives together: measured in a dev log, ~75 failures
// each of ListModels, ListSettings, ListProjects, DeleteSetting and
// GetPrivacySettings, plus `SettingsSync failed after retries` x76. Each was
// handled on its own, and the guard against concurrent sign-outs was checked
// BEFORE an await and set after it, so every 401 in the burst got through it.
//
// Now the burst is one event:
//   - The first rejected-token 401 starts ONE recovery; every other 401 that
//     arrives while it runs awaits the same promise instead of deciding alone.
//   - Recovery refreshes the session once. If that yields a token different
//     from the rejected one, each waiting request is retried once with it —
//     an expired access token is the common case and the user never notices.
//   - Only if the refresh fails is the user signed out, exactly once, and
//     sent to /auth.
//
// The outcome is remembered per rejected token for a short window, so a 401
// that lands just after recovery finished (a request that was already on the
// wire) joins its result instead of starting a second recovery.
//
// Safety guards kept from the previous handler:
// - Only acts when a session/API key is believed active (no sign-in→sign-out
//   loops on the auth screen).
// - Skipped on /auth so a 401 there doesn't redirect to itself.
// - The redirect guard re-arms on a timer: if Electron's will-navigate handler
//   cancels the navigation, the page survives, and a latched flag would wedge
//   it while an unlatched one would loop. A bounded retry does neither.
const SIGN_OUT_RETRY_MS = 10_000;
const RECOVERY_REUSE_MS = 5_000;

type RecoveryOutcome =
  | { kind: "refreshed"; token: string }
  | { kind: "signed-out" }
  | { kind: "no-session" }
  | { kind: "kept" };

// ─── Is the API key itself still accepted? ───────────────────────────
//
// An API key cannot be refreshed, so a 401 on one RPC leaves one question:
// was the KEY rejected, or did this RPC refuse a valid key? Handlers that
// serve people only answer the second with a 401 too — control-plane's
// billing ("a signed-in person is required"), UserService.GetCurrentUser ("no
// user ID in context") — and signing out over those threw an agent's or a
// self-hoster's key session out of the app whenever a page asked who "me" is
// or opened Settings › Billing (#1831).
//
// The message cannot answer it: every backend words its refusals its own way,
// and a list of known wordings signed the key out on the first one it did not
// know. The one authority on whether a credential is accepted is the reliant
// api-server's auth interceptor, which answers 401 for a credential it
// rejects and nothing else (a credential it accepts but does not admit to a
// procedure is PermissionDenied). So the key is put to it once, on an
// ordinary authenticated read, as the cookie path puts the session to the
// login broker (recoverFromRejectedCookie):
//
//   rejected  the api-server answered 401: the key is dead; sign out.
//   live      any answer past authentication (success, PermissionDenied,
//             NotFound, …): the 401 was that RPC's own refusal; stay.
//   unknown   no verdict (offline, the server or its token store down):
//             stay, and let the next 401 ask again — an outage never signs
//             anyone out.

export type CredentialVerdict = "live" | "rejected" | "unknown";

/** Marks the probe's own request, so its 401 is an answer, not a new recovery. */
const credentialProbeKey = createContextKey<boolean>(false, {
  description: "this request is the API-key liveness probe",
});

const CREDENTIAL_PROBE_TIMEOUT_MS = 10_000;

/** What the api-server's answer to the probe says about the credential it carried. */
export function verdictOf(error: unknown): CredentialVerdict {
  if (!(error instanceof ConnectError)) return "unknown";
  switch (error.code) {
    case Code.Unauthenticated:
      return "rejected";
    case Code.Unavailable:
    case Code.DeadlineExceeded:
    case Code.Canceled:
    case Code.Unknown:
    case Code.Internal:
      return "unknown";
    default:
      return "live";
  }
}

async function probeCredential(): Promise<CredentialVerdict> {
  try {
    const [{ connectClient }, { SettingsService }] = await Promise.all([
      import("../lib/connect"),
      import("../gen/reliant/v1/settings_pb"),
    ]);
    // The session's current key, attached by the auth stage like any call.
    await connectClient(SettingsService).getPreferences(
      {},
      {
        timeoutMs: CREDENTIAL_PROBE_TIMEOUT_MS,
        contextValues: createContextValues().set(credentialProbeKey, true),
      },
    );
    return "live";
  } catch (error) {
    return verdictOf(error);
  }
}

let _probe: () => Promise<CredentialVerdict> = probeCredential;

/** Test seam: answer the API-key probe with `probe` (null restores the real one). */
export function setCredentialProbeForTests(probe: (() => Promise<CredentialVerdict>) | null): void {
  _probe = probe ?? probeCredential;
}

/** Test seam: the context values that mark a request as the probe's own. */
export function credentialProbeContextForTests(): ContextValues {
  return createContextValues().set(credentialProbeKey, true);
}

interface Recovery {
  rejectedToken: string;
  outcome: Promise<RecoveryOutcome>;
  settledAt?: number;
}

let _recovery: Recovery | null = null;

const AUTH_HEADER = "Authorization";

function bearer(token: string): string {
  return `Bearer ${token}`;
}

/**
 * Recover from a rejected credential: refresh once, else sign out once.
 * Concurrent callers presenting the same rejected credential share one
 * recovery. Synchronous up to the point the recovery is recorded, so two 401s
 * in the same tick cannot both start one.
 */
function recoverFromRejectedToken(
  req: { service: { typeName: string }; method: { name: string } },
  error: ConnectError,
  presented: string,
): Promise<RecoveryOutcome> {
  const current = _recovery;
  if (current) {
    const fresh =
      current.settledAt === undefined ||
      Date.now() - current.settledAt < RECOVERY_REUSE_MS;
    // Join the recovery in flight, or one that just finished for this same
    // credential. A DIFFERENT credential rejected after recovery settled is a
    // new event (e.g. the refreshed token was itself rejected).
    if (current.settledAt === undefined || (fresh && current.rejectedToken === presented)) {
      return current.outcome;
    }
  }

  const recovery: Recovery = {
    rejectedToken: presented,
    outcome: runRecovery(req, error, presented),
  };
  _recovery = recovery;
  void recovery.outcome.finally(() => {
    recovery.settledAt = Date.now();
  });
  return recovery.outcome;
}

async function runRecovery(
  req: { service: { typeName: string }; method: { name: string } },
  error: ConnectError,
  presented: string,
): Promise<RecoveryOutcome> {
  const provider = getAuthTokenProvider();
  // Deliberately `hasSession()` rather than `getToken()`: this only needs to
  // know whether a session is believed active.
  if (!(await provider.hasSession())) return { kind: "no-session" };

  const refreshed = await provider.refresh().catch(() => null);
  if (refreshed && bearer(refreshed) !== presented) {
    logger.warn("[gRPC Client] token rejected by backend; refreshed the session", {
      service: req.service.typeName,
      method: req.method.name,
    });
    return { kind: "refreshed", token: refreshed };
  }

  // An API key is valid until the api-server rejects the key itself. A
  // person-only RPC refusing it (GetCurrentUser, billing) is that call's
  // failure, which its page shows, not the key's (#1831): see probeCredential.
  if (provider.isApiKey?.()) {
    const verdict = await _probe();
    if (verdict !== "rejected") {
      logger.warn("[gRPC Client] 401 for an API key the api-server still accepts; staying signed in", {
        service: req.service.typeName,
        method: req.method.name,
        message: error.message,
        verdict,
      });
      return { kind: "kept" };
    }
  }

  logger.warn(
    "[gRPC Client] token rejected by backend and the session could not be refreshed; signing out",
    {
      service: req.service.typeName,
      method: req.method.name,
      message: error.message,
    },
  );
  reportFailure("Auto sign-out on 401 with active session", {
    grpc_service: req.service.typeName,
    grpc_method: req.method.name,
  });

  try {
    const { useAuthStore } = await import("../store/authStore");
    await useAuthStore.getState().signOut();
  } catch (signOutErr) {
    logger.error("[gRPC Client] Auto sign-out failed", signOutErr);
  }

  // Hard redirect clears React Query caches and any in-flight retries that
  // would otherwise keep firing 401s against the dead session.
  if (
    typeof window !== "undefined" &&
    !window.location.pathname.startsWith("/auth")
  ) {
    window.location.href = authPath();
    // If the navigation lands, this page (and timer) are gone. If something
    // cancels it, forget this recovery after a while so a later 401 can try
    // again, at a bounded rate.
    window.setTimeout(() => {
      _recovery = null;
    }, SIGN_OUT_RETRY_MS);
  }
  return { kind: "signed-out" };
}

/**
 * forge mode's recovery from a 401 that carried the session cookie.
 *
 * Only the login broker can say whether the cookie still names a session, so
 * it is asked (GET /auth/session, through the store so a different subject is
 * a transition like any other). Still signed in: the 401 was this RPC's own
 * refusal, and the user stays signed in ("kept"). A server that does
 * not read the cookie yet (a control plane before cp R3) also lands here, and
 * must never sign anyone out. Signed out: the session ended (expired, revoked,
 * signed out elsewhere) and the page follows it to the sign-in screen, as the
 * bearer path does. Concurrent 401s share one question.
 */
let _cookieRecovery: Promise<RecoveryOutcome> | null = null;

function recoverFromRejectedCookie(
  req: { service: { typeName: string }; method: { name: string } },
): Promise<RecoveryOutcome> {
  _cookieRecovery ??= (async (): Promise<RecoveryOutcome> => {
    const { useAuthStore } = await import("../store/authStore");
    const wasSignedIn = useAuthStore.getState().identity !== null;
    await useAuthStore.getState().refreshSession();
    if (useAuthStore.getState().identity !== null) return { kind: "kept" };
    if (!wasSignedIn) return { kind: "no-session" };
    logger.warn("[gRPC Client] the sign-in session ended; signing out", {
      service: req.service.typeName,
      method: req.method.name,
    });
    if (typeof window !== "undefined" && !window.location.pathname.startsWith("/auth")) {
      window.location.href = authPath();
    }
    return { kind: "signed-out" };
  })().finally(() => {
    window.setTimeout(() => {
      _cookieRecovery = null;
    }, RECOVERY_REUSE_MS);
  });
  return _cookieRecovery;
}

/** Test seam: forget any recovery in progress or remembered. */
export function resetAuthRecoveryForTests(): void {
  _recovery = null;
  _cookieRecovery = null;
}

// A 401 proves our SESSION is bad only if we actually presented a credential.
//
// When no Authorization header made it onto the request, the server's auth
// interceptor rejects it before any handler runs and reports exactly
// "missing authorization token" (internal/grpc/interceptors/auth.go:182 — the
// empty-header branch; a token that is expired or malformed takes a different
// branch and says "invalid or expired token"). So a bare 401 on a tokenless
// request is a CLIENT-side attach miss, not a backend rejection, and tearing
// down the session over it signs out a user whose credentials are fine.
//
// That miss is real and transient. Measured 2026-08-26: three ListDaemons went
// out with no token at 16:10:45–52 while the session was live and 25 seconds
// before any sign-out — `getToken()` resolved null (Supabase mid-refresh /
// daemon restart) while `hasSession()` still said true, which is precisely the
// window the old handler read as proof of a bad token.
//
// Retrying is safe here *because* no token was sent: the request was refused
// at the auth interceptor before reaching a handler, so even a mutation like
// UpdateSetting had no server-side effect that a retry could duplicate.
const unauthInterceptor: Interceptor = (next) => async (req) => {
  try {
    return await next(req);
  } catch (error) {
    if (
      !(error instanceof ConnectError) ||
      error.code !== Code.Unauthenticated
    ) {
      throw error;
    }

    // The API-key probe's 401 is the verdict its recovery is waiting for.
    if (req.contextValues.get(credentialProbeKey)) throw error;

    const presented = req.header.get(AUTH_HEADER);

    // forge mode: the request carried the session cookie, not a token.
    // The server refreshes the tokens behind the cookie itself (forge session
    // refresh-on-use), so there is nothing to retry with: this only decides
    // whether the session ended.
    if (!presented && isForgeAuth()) {
      await recoverFromRejectedCookie(req);
      throw error;
    }

    // The auth interceptor logs nothing on the happy path (it ran per-RPC and
    // dominated the dev log), so this is the only place that records whether a
    // token was attached. Warn, not info: `createLogFunction` no-ops info in
    // packaged builds, which is exactly where these incidents get reported.
    // Fires only on a 401, so it costs nothing on the happy path.
    logger.warn("[gRPC Client] 401 received", {
      service: req.service.typeName,
      method: req.method.name,
      tokenAttached: !!presented,
      tokenLength: presented?.length ?? 0,
      message: error.message,
    });

    if (presented) {
      const outcome = await recoverFromRejectedToken(req, error, presented);
      // Streams are not replayed: their owner reconnects, and the reconnect
      // picks up the refreshed token through authInterceptor.
      if (outcome.kind !== "refreshed" || req.stream) throw error;
      req.header.set(AUTH_HEADER, bearer(outcome.token));
      return await next(req);
    }

    // Nothing was presented. Re-resolve through the provider and retry once;
    // if the token is still unavailable there is nothing to retry with.
    const refreshed = await getAuthTokenProvider()
      .getToken()
      .catch(() => null);
    if (!refreshed || req.stream) throw error;

    logger.warn(
      "[gRPC Client] retrying tokenless request with a freshly resolved token",
      { service: req.service.typeName, method: req.method.name },
    );
    req.header.set(AUTH_HEADER, bearer(refreshed));
    try {
      return await next(req);
    } catch (retryError) {
      // The retry DID present a credential, so a 401 now is a genuine
      // rejection and must still sign the user out.
      if (
        retryError instanceof ConnectError &&
        retryError.code === Code.Unauthenticated
      ) {
        await recoverFromRejectedToken(req, retryError, bearer(refreshed));
      }
      throw retryError;
    }
  }
};

// Discard server-controlled payloads before ANY interceptor can log, report,
// or render them. A value-carrying decision can echo a credential in its
// message, metadata, details or cause; replacing just the message is not safe.
// Keep only the closed set of reasons needed for step-up and reconciliation.
const sensitiveSecretErrorInterceptor: Interceptor = (next) => async (req) => {
  if (
    req.service.typeName !== "controlplane.v1.SecretStoreService" ||
    req.method.name !== "DecideCredentialRequest" ||
    !(req.message as { value?: string }).value
  ) {
    return next(req);
  }
  try {
    return await next(req);
  } catch (error) {
    const metadata = new Headers();
    if (error instanceof ConnectError) {
      const reason = error.metadata.get("x-forge-error-reason");
      if (reason && ["step_up_required", "credential_request_stale", "credential_request_not_pending"].includes(reason)) {
        metadata.set("x-forge-error-reason", reason);
      }
    }
    throw new ConnectError(
      "control-plane refused the value.",
      error instanceof ConnectError ? error.code : Code.Unknown,
      metadata,
    );
  }
};

/**
 * Which server a transport dials.
 *
 * It decides the backend-specific headers: Reliant-Client and
 * x-daemon-last-seen, which only the reliant api-server reads, and Forge-Via,
 * which only the control plane's activity stream reads. In a production build the web app calls both
 * servers CROSS-ORIGIN (api.reliantapi.com and admin.reliantapi.com), so every
 * header it sends must be in that server's CORS preflight allow-list or the
 * browser refuses to send the RPC at all. The control-plane platform-api does
 * not read this header and does not allow it, so sending it there blocked
 * every controlplane.v1 RPC once a machine heartbeated.
 */
export type TransportBackend = "reliant-api" | "control-plane";

/**
 * Build the canonical Connect interceptor chain.
 *
 * `withAuth: true` (default) attaches the bearer-token interceptor and the
 * 401-auto-signout interceptor — every authenticated transport in the app
 * gets the full stack. `withAuth: false` is for the pre-auth DevAuth
 * bootstrap transport in `grpc-unauth.ts`; it skips both auth-coupled
 * interceptors but still gets timeouts, tracing, error reporting, and
 * the upgrade-modal interceptor so a quota-exhausted DevAuth call still
 * pops the modal.
 *
 * `backend` (default `"reliant-api"`) names the server the transport dials:
 * `"reliant-api"` sends Reliant-Client and daemon-last-seen, `"control-plane"` sends
 * Forge-Via instead. See TransportBackend.
 *
 * Order is intentional — see the module-level comment. Do NOT reorder
 * without thinking through the timeout/upgrade/unauth interaction.
 */
export function buildInterceptors(
  options: { withAuth?: boolean; backend?: TransportBackend } = {},
): Interceptor[] {
  const { withAuth = true, backend = "reliant-api" } = options;

  const chain: Interceptor[] = [
    normalizeInterceptor,
    releaseStage,
    ...(withAuth ? [orgInterceptor] : []),
    ...(backend === "control-plane" ? [obsReadStage] : []),
    timeoutInterceptor,
    ...(withAuth ? [authInterceptor, missingTokenInterceptor] : []),
    ...(backend === "reliant-api"
      ? [clientVersionInterceptor, daemonLastSeenInterceptor]
      : [forgeViaInterceptor]),
    traceStage,
    errorInterceptor,
    upgradeInterceptor,
    machineWakeInterceptor,
    ...(withAuth ? [unauthInterceptor, writeOwnerInterceptor] : []),
    // The landing handoff on signed-in control-plane requests until one
    // succeeds: the request that creates the account stores it (signupAttribution.ts).
    ...(withAuth && backend === "control-plane" ? [signupAttributionInterceptor] : []),
    // Innermost: everything above (the token above all) is settled.
    requestSentInterceptor,
    sensitiveSecretErrorInterceptor,
  ];
  return chain;
}

// ─── Request sent ────────────────────────────────────────────────────

/**
 * A callback a caller attaches to one RPC (`contextValues`) to learn when its
 * request is handed to the network: after every interceptor above has run,
 * the bearer token's lookup included, and right before the transport calls
 * fetch. The chat stream marks its open's `stream_requested` phase with it
 * (api/chat-streaming-grpc.ts), which separates time spent before the
 * request left the browser from time waiting on the server.
 */
export const requestSentKey = createContextKey<(() => void) | undefined>(undefined, {
  description: "called when the request is handed to fetch",
});

/** Attach `onSent` to an RPC's context values (see requestSentKey). */
export function withRequestSent(values: ContextValues | undefined, onSent: () => void): ContextValues {
  const next = values ?? createContextValues();
  next.set(requestSentKey, onSent);
  return next;
}

// Not async, so it adds no promise hop before fetch.
const requestSentInterceptor: Interceptor = (next) => (req) => {
  try {
    req.contextValues.get(requestSentKey)?.();
  } catch {
    // An observer never fails the request it observes.
  }
  return next(req);
};
