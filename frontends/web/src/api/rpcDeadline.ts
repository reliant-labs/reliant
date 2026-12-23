/**
 * Deadlines for unary RPCs, measured in time the user actually waited, and
 * recovery from requests stranded on a dead connection.
 *
 * ── What the prod evidence says ────────────────────────────────────────────
 *
 * Sentry (ELECTRON-8X, B0, B2, B5, B6, BA, 2026-10-07/08) recorded client
 * timeouts on reads the server answers in milliseconds — ListChats p99 0.23s,
 * ListDaemons p99 0.08s, GetChat p99 0.31s — and the api-server log shows the
 * server answering most of those very requests in 10–300ms. The answers were
 * lost between the server and the page:
 *
 *   - B2: an iOS tab was frozen with ListChats in flight; the server answered
 *     in 14ms; the page resumed ten minutes later and waited out its timer.
 *   - B0: an iOS page lost the ListMessages response (served in 319ms) on a
 *     connection that died under it; the retry eleven seconds later took 326ms.
 *   - BA: fourteen reads, all stuck behind one dead HTTP/2 connection after a
 *     laptop slept, all timing out at once.
 *
 * Every request multiplexed onto a dead HTTP/2 connection hangs together, and
 * the only thing that ended the wait was a 10s timer — which read wall-clock
 * time, so a request that spanned a phone lock was "619s old" the moment the
 * page woke.
 *
 * ── What this does instead ─────────────────────────────────────────────────
 *
 *  1. The budget is ACTIVE time (lib/pageActivity): a request is timed only
 *     while the page is visible and running.
 *  2. When the page resumes (visible after an absence, back online, thawed, or
 *     a wall-clock jump from a sleep), a read that was in flight across the
 *     absence is replaced at once with a fresh request instead of waiting.
 *  3. A read the server reliably answers in well under a second, that has had
 *     no answer after STALL_RETRY_MS, is HEDGED once: a second request goes
 *     out and the first answer from either wins. That turns "lost response,
 *     wait 10s, retry" into "lost response, retry at 4s" — without throwing
 *     away a request that was merely slow. Replacing it instead (abort, then
 *     resend) restarted a slow read from zero: prod, 2026-11-01, chat
 *     9fbaace8's GetWorkflowExecutions was aborted at 3.94s and its resend
 *     took another 3.6s, 7.7s for an answer the first request was ~0.1s from.
 *
 * Replacement is limited to reads: a request that may have changed something
 * on the server is never sent twice. Writes keep their full active-time budget.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import type { ContextValues, Interceptor, UnaryRequest, UnaryResponse } from "@connectrpc/connect";
import type { PageActivity, ResumeEvent } from "../lib/pageActivity";
import { noteRpcFailureDecided } from "../lib/handledRpcFailures";

/** A read with no answer after this long is hedged (see FAST_READS). */
export const STALL_RETRY_MS = 4_000;

/** At most one extra request per call: two answers lost in a row is an outage. */
export const MAX_ATTEMPTS = 2;

/**
 * Reads the server answers fast enough that silence means a lost response,
 * not a slow one. Measured from the prod api-server `rpc completed` log over
 * 24h (2026-10-07/08); the slowest of these never exceeded 1.4s and most stay
 * under 0.8s, so STALL_RETRY_MS leaves ~3x headroom.
 *
 * Deliberately absent: reads the server is genuinely slow on (ListWorkflows,
 * MCP ListServers, ListPresetsForWorkflow — p99 2–10s), where replacing the
 * request would only restart the wait; and reads served by the user's machine
 * (GetFileTree, ListProcesses), whose latency is the machine's, not ours.
 *
 * ListMessages left this list on 2026-11-18: its server p99 is 6.1s (7d), all
 * of it the chat's message COUNT, which is O(chat) and slowest on the biggest,
 * busiest chats. A hedge there is a second copy of the same slow count: prod
 * obs 16122d5e, chat 2ee014da at 12:00Z, two ListMessages each hedged at 4s
 * put four 4-10s counts on the database during a load spike, and the call
 * still timed out.
 *
 * ListInbox, ListChats and ListArchivedChats left it the same day for the
 * same reason. Under one heavy account's load (2026-11-17 20:00–23:00Z) the
 * server took ListInbox p50 1.6s / p95 3.6s (24h p95 2.9s), ListChats up to
 * 2.25s in a single trace (its chats_with_activity scan alone 1.4s), and
 * ListArchivedChats p50 0.46-0.56s (105-280ms when quiet). A hedge at 4s is a second
 * copy of that work on the database exactly when it is slowest, and
 * browser-only ListInbox spans of 6.00s (the hedge, aborted at the 10s
 * budget) showed the hedges were firing.
 *
 * ListRuns left it on 2026-12-01: server p95 1.5s / p99 3.6s (24h), with
 * traces of 8-10s, all one query over a heavy account's chats (prod obs
 * f0bf5f96, the side nav's live-run count). A hedge at 4s doubled that
 * query's load exactly when it was slowest.
 */
const FAST_READS: ReadonlySet<string> = new Set([
  "reliant.v1.DaemonRegistryService/ListDaemons",
  "reliant.v1.ChatService/GetChat",
  "reliant.v1.ChatService/GetContentBlockBodies",
  "reliant.v1.ChatService/GetWorkflowExecutions",
  "reliant.v1.ChatService/ListQueuedAgentMessages",
  "reliant.v1.ChatService/GetThreadWorkflowInputs",
  "reliant.v1.ApprovalService/ListApprovalsByChat",
  "reliant.v1.QuestionService/ListPendingQuestions",
  "reliant.v1.PlanService/GetPlanByChatId",
  "reliant.v1.TaskService/ListTasks",
  "reliant.v1.WorkflowService/GetWorkflow",
  "reliant.v1.ProjectService/ListProjects",
  "reliant.v1.SettingsService/GetProviderStatuses",
  "reliant.v1.SettingsService/ListSettings",
  "reliant.v1.SettingsService/GetPrivacySettings",
  "reliant.v1.SettingsService/GetPreferences",
  "reliant.v1.SettingsService/GetShortcuts",
  "reliant.v1.SettingsService/GetConfigHealth",
]);

/**
 * Method names that are reads by this API's naming convention. None of the
 * reliant.v1 protos declare `idempotency_level`, so the declared level is
 * honoured when present and the name is the fallback.
 */
const READ_METHOD_NAME = /^(Get|List|Search)[A-Z]/;

// google.protobuf.MethodOptions.IdempotencyLevel. Spelled out rather than
// imported: the well-known-types barrel is large, and the transport is on
// every page's critical path.
const IDEMPOTENCY_NO_SIDE_EFFECTS = 1;
const IDEMPOTENCY_IDEMPOTENT = 2;

interface MethodLike {
  name: string;
  idempotency?: number;
}

/** True when sending this call twice cannot change anything on the server. */
export function isReplaceableRead(method: MethodLike): boolean {
  if (
    method.idempotency === IDEMPOTENCY_NO_SIDE_EFFECTS ||
    method.idempotency === IDEMPOTENCY_IDEMPOTENT
  ) {
    return true;
  }
  return READ_METHOD_NAME.test(method.name);
}

/** The stall deadline for a procedure, or undefined when it has none. */
export function stallDeadlineFor(serviceTypeName: string, methodName: string): number | undefined {
  return FAST_READS.has(`${serviceTypeName}/${methodName}`) ? STALL_RETRY_MS : undefined;
}

// ─── Client-initiated aborts ────────────────────────────────────────────────
// Errors this module aborts a request with. The error-reporting interceptor
// inside the chain sees them as the failure of the attempt it wrapped; they are
// not failures of the server, and the one real one (a timeout) is reported here.

const clientAborts = new WeakSet<object>();

function clientAbort(message: string, code: Code): ConnectError {
  const error = new ConnectError(message, code);
  clientAborts.add(error);
  // Its one report, a timeout's, is onTimeout's; a caller's console line
  // about it must not be another (lib/handledRpcFailures.ts).
  noteRpcFailureDecided(error);
  return error;
}

/** True for an abort reason this module created. */
export function isClientInitiatedAbort(reason: unknown): boolean {
  return typeof reason === "object" && reason !== null && clientAborts.has(reason);
}

// ─── In-flight registry (starvation diagnostics) ────────────────────────────

export interface InFlightEntry {
  method: string;
  /** Wall-clock start. */
  startedAt: number;
  /** Active-clock start, when known. */
  startedActive?: number;
  /** The server the call went to ("" when unknown): calls share a connection per origin. */
  origin?: string;
  /** The answer waits on something behind the server (waitsOnUpstream). */
  upstream?: boolean;
}

const IN_FLIGHT_DESCRIBE_CAP = 8;
/** Show the wall age beside the active age once they differ by this much. */
const WALL_AGE_NOTE_MS = 5_000;

/**
 * Pure formatter for the in-flight diagnostic line, e.g.
 * "7 in flight, oldest: GetWorktreeChanges 43s [GetWorktreeChanges:43s, ListApprovalsByChat:9s, +1 more]"
 *
 * Ages are active time when `activeNow` is given; an entry whose wall age is
 * far larger (it spanned a sleep) shows both, e.g. "ListChats:10s (619s wall)",
 * so a frozen tab is never again mistaken for a ten-minute request.
 */
export function formatInFlight(
  entries: ReadonlyArray<InFlightEntry>,
  now: number,
  activeNow?: number,
): string {
  if (entries.length === 0) return "0 in flight";
  const oldestFirst = [...entries].sort((a, b) => a.startedAt - b.startedAt);
  const age = (e: InFlightEntry) => {
    const wallMs = now - e.startedAt;
    if (activeNow === undefined || e.startedActive === undefined) {
      return `${Math.round(wallMs / 1000)}s`;
    }
    const activeMs = activeNow - e.startedActive;
    const active = `${Math.round(activeMs / 1000)}s`;
    return wallMs - activeMs >= WALL_AGE_NOTE_MS
      ? `${active} (${Math.round(wallMs / 1000)}s wall)`
      : active;
  };
  const shown = oldestFirst
    .slice(0, IN_FLIGHT_DESCRIBE_CAP)
    .map((e) => `${e.method}:${age(e)}`);
  const overflow =
    oldestFirst.length > IN_FLIGHT_DESCRIBE_CAP
      ? `, +${oldestFirst.length - IN_FLIGHT_DESCRIBE_CAP} more`
      : "";
  const oldest = oldestFirst[0];
  return `${oldestFirst.length} in flight, oldest: ${oldest.method} ${age(oldest)} [${shown.join(", ")}${overflow}]`;
}

// ─── The interceptor ────────────────────────────────────────────────────────

export interface DeadlineInterceptorOptions {
  /**
   * Active-time budget for a call; 0 means "no client deadline". The call's
   * context values are passed so a caller can size one call's budget (an
   * upload's, by its byte count).
   */
  timeoutFor: (serviceTypeName: string, methodName: string, contextValues?: ContextValues) => number;
  activity: () => PageActivity;
  /**
   * Called once per call whose budget ran out, before it is aborted — unless
   * the call was part of a stall reported to onStall instead.
   */
  onTimeout?: (method: string, budgetMs: number, diagnostics: string) => void;
  /**
   * Called once for a stall: when a call's budget runs out while other calls
   * that started with it have also gone unanswered (stallGrouping), the
   * connection under them all stalled, and this is its one report. None of
   * the calls in it is then reported to onTimeout, now or when its own budget
   * runs out. Without it every timeout goes to onTimeout.
   *
   * Calls that are silent together are a stall only when nothing else explains
   * the silence (connectionStalled); otherwise each is a timeout of its own.
   */
  onStall?: (stall: StalledCalls) => void;
  /**
   * True for a call whose answer waits on something behind the server. Its
   * silence alone is not evidence of a dead connection. None by default.
   */
  waitsOnUpstream?: (serviceTypeName: string, methodName: string) => boolean;
  /** Which calls make one stall; false reports every timeout alone. On by default. */
  stallGrouping?: StallGrouping | false;
  /** Called when a stranded or stalled read is replaced. */
  onReplace?: (method: string, why: ReplaceReason, diagnostics: string) => void;
}

/**
 * Which in-flight calls share a timed-out call's stall: those that started at
 * most skewMs (active time) after it — a call queued behind the same dead
 * connection a moment later — and have had no answer for at least
 * minSilentMs. Prod, 2026-11-18: four calls of one tab hung together and the
 * first to run out of budget, ListDeployAttempts, was blamed though the server
 * had answered it in 22ms.
 */
export interface StallGrouping {
  /** Default 2s. */
  skewMs?: number;
  /** Default STALL_RETRY_MS: unanswered past the fast-read stall mark. */
  minSilentMs?: number;
}

export const DEFAULT_STALL_SKEW_MS = 2_000;

/**
 * Calls started this soon (active time) after the page came back went out on
 * the connection the page had before it left. The browser finds out that the
 * connection died only by using it: prod, 2026-12-16..22, every stall of a
 * whole tab began within a second of the tab waking.
 */
export const RESUME_STALL_WINDOW_MS = 2_000;

/** One stall: two or more calls that hung together. */
export interface StalledCalls {
  /** The call whose budget ran out first, and that budget. */
  method: string;
  budgetMs: number;
  /** Every call of the stall, the timed-out one included, sorted (a method twice in flight is listed twice). */
  methods: string[];
  /** The longest any of them has gone unanswered, in active time. */
  longestSilentMs: number;
  /** The in-flight snapshot, taken before the timed-out call is aborted. */
  diagnostics: string;
  /**
   * The calls were on the wire when the page came back from being hidden,
   * asleep or offline, or started right after: the connection died with the
   * absence, and the server is not suspected.
   */
  afterResume: boolean;
}

export type ReplaceReason = "stalled" | `resumed:${ResumeEvent["reason"]}`;

type AttemptOutcome =
  | { kind: "done"; response: UnaryResponse }
  | { kind: "replace"; why: ReplaceReason }
  | { kind: "superseded" };

/** One request on the wire, and a way to withdraw it once another answered. */
interface Attempt {
  outcome: Promise<AttemptOutcome>;
  cancel(): void;
}

export interface DeadlineInterceptor {
  interceptor: Interceptor;
  describeInFlight(): string;
  /** Stalls reported whose calls have not all settled yet (diagnostics, tests). */
  openStallIncidents(): number;
}

/**
 * One reported stall. It outlives each member's own settle: the incident, and
 * every id in it, is released only once all of them have settled, so no
 * member's later deadline can report it again whatever order they settle in.
 */
interface StallIncident {
  ids: ReadonlySet<number>;
  pending: number;
}

export function createDeadlineInterceptor(options: DeadlineInterceptorOptions): DeadlineInterceptor {
  let nextId = 0;
  const inFlight = new Map<number, InFlightEntry>();
  // The reported stall each call belongs to, until every call of that stall
  // has settled: their own timeouts are not reported again, and no new stall
  // takes them in.
  const incidentOf = new Map<number, StallIncident>();
  const openIncidents = new Set<StallIncident>();
  const grouping = options.stallGrouping === false ? undefined : (options.stallGrouping ?? {});
  // Active time of the last answer from each origin, errors it sent included.
  const lastAnswer = new Map<string, number>();

  const describeInFlight = (): string =>
    formatInFlight([...inFlight.values()], Date.now(), options.activity().activeNow());

  /** The calls of the stall call `id` ran out of budget in, itself first. */
  const stallOf = (id: number): number[] => {
    const self = inFlight.get(id);
    if (!grouping || self?.startedActive === undefined) return [id];
    const skewMs = grouping.skewMs ?? DEFAULT_STALL_SKEW_MS;
    const minSilentMs = grouping.minSilentMs ?? STALL_RETRY_MS;
    const activeNow = options.activity().activeNow();
    const group = [id];
    for (const [other, entry] of inFlight) {
      if (other === id || incidentOf.has(other) || entry.startedActive === undefined) continue;
      if (entry.origin !== self.origin) continue;
      if (entry.startedActive > self.startedActive + skewMs) continue;
      if (activeNow - entry.startedActive < minSilentMs) continue;
      group.push(other);
    }
    return group;
  };

  /**
   * Whether the silence of `group`, the calls stallOf found for call `id`,
   * means that the connection under them is dead:
   *
   *   - at least two of them are calls the server answers by itself. Several
   *     requests to one busy machine are slow together on a healthy
   *     connection: prod e44d6bea, 2026-12-15..22, was mostly the Files and
   *     Changes panels' reads, reported as a dead connection;
   *   - and the server answered nothing else once they had been silent for
   *     minSilentMs. A connection that still carries answers is not dead.
   */
  const connectionStalled = (id: number, group: number[]): boolean => {
    const self = inFlight.get(id);
    if (!grouping || self?.startedActive === undefined) return false;
    if (group.filter((member) => !inFlight.get(member)?.upstream).length < 2) return false;
    const answered = lastAnswer.get(self.origin ?? "");
    return answered === undefined || answered < self.startedActive + (grouping.minSilentMs ?? STALL_RETRY_MS);
  };

  /** Whether call `id` was on the wire when the page last came back, or started right after. */
  const startedByResume = (id: number): boolean => {
    const started = inFlight.get(id)?.startedActive;
    const resumed = options.activity().lastResumeActive();
    return started !== undefined && resumed !== null && started <= resumed + RESUME_STALL_WINDOW_MS;
  };

  /**
   * Report call `id`'s timeout: as a stall when calls that started with it
   * hang too, else alone. A call already reported in a stall is not reported.
   */
  const reportTimeout = (id: number, methodName: string, budgetMs: number, attemptNumber: number) => {
    if (incidentOf.has(id)) return;
    // Snapshot BEFORE aborting so the line still includes this call and
    // everything queued behind the same connection.
    const diagnostics = describeInFlight();
    const group = options.onStall ? stallOf(id) : [id];
    if (options.onStall && connectionStalled(id, group)) {
      const activeNow = options.activity().activeNow();
      let longestSilentMs = 0;
      const incident: StallIncident = { ids: new Set(group), pending: group.length };
      openIncidents.add(incident);
      for (const member of group) {
        incidentOf.set(member, incident);
        const started = inFlight.get(member)?.startedActive;
        if (started !== undefined) longestSilentMs = Math.max(longestSilentMs, activeNow - started);
      }
      options.onStall({
        method: methodName,
        budgetMs,
        methods: group.map((member) => inFlight.get(member)?.method ?? "").sort(),
        longestSilentMs,
        diagnostics: `attempt ${attemptNumber}; ${diagnostics}`,
        afterResume: startedByResume(id),
      });
      return;
    }
    options.onTimeout?.(methodName, budgetMs, `attempt ${attemptNumber}; ${diagnostics}`);
  };

  const interceptor: Interceptor = (next) => async (req) => {
    const methodName = req.method.name;
    const budgetMs = options.timeoutFor(req.service.typeName, methodName, req.contextValues);
    if (budgetMs === 0) return next(req);
    if (req.stream) return raceStreamHeaders(next, req, budgetMs, methodName);

    if (req.signal.aborted) throw ConnectError.from(req.signal.reason);

    const activity = options.activity();
    const replaceable = isReplaceableRead(req.method);
    const startedActive = activity.activeNow();
    const id = nextId++;
    const origin = originOf(req.url);
    const upstream = options.waitsOnUpstream?.(req.service.typeName, methodName) ?? false;
    inFlight.set(id, { method: methodName, startedAt: Date.now(), startedActive, origin, upstream });
    const onAnswer = () => lastAnswer.set(origin, activity.activeNow());

    try {
      return await new Promise<UnaryResponse>((resolve, reject) => {
        // Every attempt of this call still on the wire. A stalled attempt is
        // not withdrawn when its hedge goes out: whichever answers first is
        // the call's answer, and the other is cancelled then.
        const live = new Set<Attempt>();
        let attempts = 0;
        let settled = false;
        let timeoutReported = false;
        const stallMs = replaceable ? stallDeadlineFor(req.service.typeName, methodName) : undefined;
        const canStartAnother = () => replaceable && attempts < MAX_ATTEMPTS;

        const finish = (settle: () => void) => {
          settled = true;
          for (const other of live) other.cancel();
          live.clear();
          settle();
        };

        const launch = () => {
          attempts++;
          const attemptNumber = attempts;
          const attempt = runAttempt(next as UnaryNext, req, {
            activity,
            budgetMs,
            startedActive,
            stallMs: canStartAnother() ? stallMs : undefined,
            canReplace: canStartAnother,
            onAnswer,
            onStall: () => {
              if (settled || !canStartAnother()) return;
              options.onReplace?.(methodName, "stalled", describeInFlight());
              launch();
            },
            onTimeout: () => {
              // Every attempt shares the call's budget, so they run out
              // together; it is one timeout.
              if (timeoutReported) return;
              timeoutReported = true;
              reportTimeout(id, methodName, budgetMs, attemptNumber);
            },
          });
          live.add(attempt);
          attempt.outcome.then(
            (outcome) => {
              live.delete(attempt);
              if (settled) return;
              if (outcome.kind === "done") {
                finish(() => resolve(outcome.response));
              } else if (outcome.kind === "replace") {
                options.onReplace?.(methodName, outcome.why, describeInFlight());
                launch();
              }
            },
            (error: unknown) => {
              live.delete(attempt);
              if (settled) return;
              // A sibling still on the wire may yet answer.
              if (live.size === 0) finish(() => reject(error));
            },
          );
        };

        launch();
      });
    } finally {
      inFlight.delete(id);
      settleIncidentMember(id);
    }
  };

  /** Call `id` settled: release its stall once that was the last call of it. */
  const settleIncidentMember = (id: number) => {
    const incident = incidentOf.get(id);
    if (!incident) return;
    incident.pending--;
    if (incident.pending > 0) return;
    for (const member of incident.ids) incidentOf.delete(member);
    openIncidents.delete(incident);
  };

  return { interceptor, describeInFlight, openStallIncidents: () => openIncidents.size };
}

type UnaryNext = (req: UnaryRequest) => Promise<UnaryResponse>;

interface AttemptOptions {
  activity: PageActivity;
  budgetMs: number;
  startedActive: number;
  stallMs: number | undefined;
  /** Asked when the page resumes: may this attempt be abandoned for a fresh one? */
  canReplace: () => boolean;
  /** The stall deadline passed unanswered. The attempt stays on the wire. */
  onStall: () => void;
  onTimeout: () => void;
  /** The server answered this attempt, with a response or an error of its own. */
  onAnswer: () => void;
}

/** The origin of a request's URL, "" when it has none to read. */
function originOf(url: string): string {
  try {
    return new URL(url).origin;
  } catch {
    return "";
  }
}

/**
 * True for an error the server sent: connect gives it the response's headers
 * as metadata, which a request that got no response does not have.
 */
function isServerAnswer(error: unknown): boolean {
  return error instanceof ConnectError && !error.metadata.keys().next().done;
}

/**
 * One request on the wire. Its outcome resolves with the response, resolves
 * "replace" when this attempt was abandoned for a fresh one, "superseded" when
 * it was cancelled because another attempt answered, and rejects with the
 * call's failure (including its timeout).
 */
function runAttempt(
  next: UnaryNext,
  req: UnaryRequest,
  opts: AttemptOptions,
): Attempt {
  const { activity } = opts;
  const controller = new AbortController();
  const attemptStartedAt = Date.now();
  const attemptStartedActive = activity.activeNow();

  let cancel = () => {};
  const outcome = new Promise<AttemptOutcome>((resolve, reject) => {
    let settled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;

    const cleanup = () => {
      settled = true;
      if (timer !== null) clearTimeout(timer);
      timer = null;
      req.signal.removeEventListener("abort", onUpstreamAbort);
      unsubscribeResume();
    };

    const abandon = (why: ReplaceReason) => {
      if (settled) return;
      cleanup();
      controller.abort(
        clientAbort(`${req.method.name} replaced with a fresh request (${why})`, Code.Canceled),
      );
      resolve({ kind: "replace", why });
    };

    cancel = () => {
      if (settled) return;
      cleanup();
      controller.abort(
        clientAbort(`${req.method.name} answered by another attempt`, Code.Canceled),
      );
      resolve({ kind: "superseded" });
    };

    const onUpstreamAbort = () => {
      if (settled) return;
      cleanup();
      controller.abort(req.signal.reason);
      reject(ConnectError.from(req.signal.reason));
    };

    // A request that was on the wire before the page went away rode a
    // connection that may be gone; its answer may never come.
    const unsubscribeResume = activity.onResume((event) => {
      if (!opts.canReplace()) return;
      const absenceBegan = event.at - event.inactiveMs;
      if (attemptStartedAt > absenceBegan) return;
      abandon(`resumed:${event.reason}`);
    });

    // The deadline is checked on the active clock, so a timer that fires late
    // (or "on time" after a sleep) re-arms for whatever active time is left.
    let stallMs = opts.stallMs;
    const arm = () => {
      const active = activity.activeNow();
      const budgetLeft = opts.budgetMs - (active - opts.startedActive);
      const stallLeft = stallMs === undefined ? Infinity : stallMs - (active - attemptStartedActive);
      if (budgetLeft <= 0) {
        opts.onTimeout();
        const error = clientAbort(
          `${req.method.name} timed out after ${opts.budgetMs}ms`,
          Code.DeadlineExceeded,
        );
        cleanup();
        controller.abort(error);
        reject(error);
        return;
      }
      if (stallLeft <= 0) {
        // Hedge, never abandon: a stalled read may only be slow, and its
        // answer may be moments away.
        stallMs = undefined;
        opts.onStall();
      }
      timer = setTimeout(arm, Math.max(1, Math.min(budgetLeft, stallLeft)));
    };

    if (req.signal.aborted) {
      onUpstreamAbort();
      return;
    }
    req.signal.addEventListener("abort", onUpstreamAbort);
    arm();

    next({ ...req, signal: controller.signal }).then(
      (response) => {
        if (settled) return;
        opts.onAnswer();
        cleanup();
        resolve({ kind: "done", response });
      },
      (error: unknown) => {
        if (settled) return;
        if (isServerAnswer(error)) opts.onAnswer();
        cleanup();
        reject(error);
      },
    );
  });
  return { outcome, cancel: () => cancel() };
}

/**
 * Streams are bounded only until their response headers arrive; after that
 * their lifetime is the subscription's, which its owner manages. A stream
 * whose headers never come is aborted, not merely abandoned.
 */
async function raceStreamHeaders<T>(
  next: (req: never) => Promise<T>,
  req: { signal: AbortSignal },
  budgetMs: number,
  methodName: string,
): Promise<T> {
  const controller = new AbortController();
  const onUpstreamAbort = () => controller.abort(req.signal.reason);
  if (req.signal.aborted) onUpstreamAbort();
  else req.signal.addEventListener("abort", onUpstreamAbort);
  const timer = setTimeout(() => {
    controller.abort(clientAbort(`${methodName} timed out after ${budgetMs}ms`, Code.DeadlineExceeded));
  }, budgetMs);
  try {
    return await Promise.race([
      next({ ...req, signal: controller.signal } as never),
      new Promise<never>((_, reject) => {
        const fail = () => reject(ConnectError.from(controller.signal.reason));
        if (controller.signal.aborted) fail();
        else controller.signal.addEventListener("abort", fail);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}
