// An in-process Engine server for tests: the real Connect protocol, served by
// @connectrpc/connect's router through a fetch function. A test hands
// `fake.fetch` to an Engine (or installs it as the global fetch, so the
// quickstart's examples run exactly as written), and the SDK's whole
// transport (headers, JSON, the event stream's envelopes, error metadata)
// runs as it does against the real API.

<<<<<<< HEAD
import { create, type JsonObject, type MessageInitShape } from "@bufbuild/protobuf";
=======
import { create, type JsonObject } from "@bufbuild/protobuf";
>>>>>>> refs/remotes/origin/main
import { timestampFromDate, timestampNow, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createConnectRouter, type ConnectRouter } from "@connectrpc/connect";
import { createFetchHandler } from "@connectrpc/connect/protocol";
import {
  EngineRunService,
  RunEventSchema,
  RunSchema,
  RunStatus,
  type Run,
  type RunEvent,
} from "../gen/reliant/engine/v1/run_pb.js";
import {
  EngineWorkflowService,
  WorkflowVersionSchema,
  type WorkflowVersion,
} from "../gen/reliant/engine/v1/workflow_pb.js";
import { EndUserSchema, EngineEndUserService, type EndUser } from "../gen/reliant/engine/v1/end_user_pb.js";
import {
  EngineWebhookEndpointService,
  WebhookEndpointSchema,
  type WebhookEndpoint,
} from "../gen/reliant/engine/v1/webhook_pb.js";
import { EngineUsageService, UsageRowSchema } from "../gen/reliant/engine/v1/usage_pb.js";
import {
  ApprovalKind,
  Decider,
  Decision,
  EngineApprovalService,
  PendingApprovalSchema,
  PendingItemSchema,
  PendingQuestionSchema,
  type PendingItem,
} from "../gen/reliant/engine/v1/approval_pb.js";

/** One event to script into a run's log (seq and run id are filled in). */
export interface ScriptedEvent {
  type: string;
  payload?: JsonObject;
  /**
   * On an `approval.requested` (its payload's approval_id) or a
   * `question.asked` (its question_id): the run waits here, as a real one
   * does. The item is pending in EngineApprovalService, an open stream waits
   * for more, and the events after this one are written only once it is
   * decided or answered, after the `approval.decided` or `question.answered`
   * the fake writes.
   */
  waits?: boolean;
}

/** An approval a scripted run raised (ScriptedEvent.waits). */
export interface FakeApproval {
  id: string;
  runId: string;
  title: string;
  kind: ApprovalKind;
  decider: Decider;
  createTime: Timestamp;
  decision?: { decision: Decision; comment: string; time: Timestamp };
}

/** A question a scripted run asked (ScriptedEvent.waits). */
export interface FakeQuestion {
  id: string;
  runId: string;
  nodeId: string;
  details?: JsonObject;
  createTime: Timestamp;
  answer?: { response: string; time: Timestamp };
}

/** How the stream of a run behaves, connection by connection. */
export interface StreamScript {
  /**
   * For each connection in turn, how many events it sends before it is cut,
   * and how: "end" closes the stream cleanly (a server deploy), "error" fails
   * it as unavailable (a dropped connection). Connections past the list send
   * everything.
   */
  cuts?: { after: number; how: "end" | "error" }[];
  /** Send a heartbeat before every event. */
  heartbeats?: boolean;
}

export interface RecordedRequest {
  procedure: string;
  headers: Headers;
}

/** The events a started run writes unless a test scripts others. */
export const DEFAULT_RUN_SCRIPT: ScriptedEvent[] = [
  { type: "run.started", payload: { workflow_name: "triage", status: "started" } },
  { type: "node.started", payload: { node_id: "classify", node_type: "call_llm", status: "running" } },
  { type: "node.completed", payload: { node_id: "classify", node_type: "call_llm", status: "completed", duration_ms: 812 } },
  {
    type: "approval.requested",
    payload: { approval_id: "appr_1", approval_type: "approval", title: "Send this reply?", status: "pending", thread_id: "thr_1" },
  },
  {
    type: "approval.decided",
    payload: { approval_id: "appr_1", approval_type: "approval", title: "Send this reply?", status: "approved", thread_id: "thr_1" },
  },
  { type: "run.completed", payload: { workflow_name: "triage", status: "completed", outcome: "success" } },
];

export class FakeEngine {
  readonly requests: RecordedRequest[] = [];
  readonly runs = new Map<string, Run>();
  readonly events = new Map<string, RunEvent[]>();
  readonly streamScripts = new Map<string, StreamScript>();
  readonly connections = new Map<string, number>();
  readonly versions = new Map<string, WorkflowVersion[]>();
  readonly endUsers = new Map<string, EndUser>();
  readonly endpoints = new Map<string, WebhookEndpoint>();
  readonly sessionTokens: { token: string; endUserId: string; scopes: string[] }[] = [];
  readonly approvals = new Map<string, FakeApproval>();
  readonly questions = new Map<string, FakeQuestion>();
  /** The script each new run gets. */
  runScript: ScriptedEvent[] = DEFAULT_RUN_SCRIPT;
  /** The stream script each new run gets. */
  defaultStreamScript: StreamScript = {};
<<<<<<< HEAD
  /** The rows GetUsage answers with (for any grouping), paged by its page_size. */
  usageRows: MessageInitShape<typeof UsageRowSchema>[] = [
    {
      endUser: "cust_8812",
      llmCalls: 3n,
      llmCostUsdNanos: 4_200_000n,
      nodeExecutions: 2n,
      nodeExecutionCostUsdNanos: 1_000_000n,
      totalCostUsdNanos: 5_200_000n,
    },
  ];
=======
>>>>>>> refs/remotes/origin/main
  private readonly failures = new Map<string, ConnectError[]>();
  private readonly runKeys = new Map<string, { body: string; runId: string }>();
  private readonly publishKeys = new Map<string, { body: string; version: WorkflowVersion }>();
  private readonly decisionKeys = new Map<string, string>();
  /** The rest of a run's script, held until the item it waits on is decided or answered. */
  private readonly held = new Map<string, { runId: string; rest: ScriptedEvent[] }>();
  private readonly appended = new Map<string, Set<() => void>>();
  private nextId = 1;

  /** The fetch the SDK calls: the Connect router, in process. */
  readonly fetch: typeof globalThis.fetch;

  constructor() {
    const router = createConnectRouter();
    this.routes(router);
    const handlers = new Map(router.handlers.map((h) => [h.requestPath, createFetchHandler(h)]));
    this.fetch = async (input, init) => {
      const req = new Request(input, init);
      const path = new URL(req.url).pathname;
      const handler = handlers.get(path);
      if (!handler) return new Response("not found", { status: 404 });
      this.requests.push({ procedure: path, headers: req.headers });
      return handler(req);
    };
  }

  /** The next `count` calls of `method` ("StartRun") fail with `err`. */
  failNext(method: string, err: ConnectError, count = 1): void {
    const q = this.failures.get(method) ?? [];
    for (let i = 0; i < count; i++) q.push(err);
    this.failures.set(method, q);
  }

  /** Calls of `method` so far. */
  calls(method: string): RecordedRequest[] {
    return this.requests.filter((r) => r.procedure.endsWith(`/${method}`));
  }

  /**
   * Append events to a run's log, up to the first that waits
   * (ScriptedEvent.waits): the rest is held until its item is decided.
   */
  append(runId: string, events: ScriptedEvent[]): void {
    const log = this.events.get(runId) ?? [];
    for (const [i, e] of events.entries()) {
      const ev = create(RunEventSchema, {
        runId,
        seq: BigInt(log.length + 1),
        type: e.type,
        version: 1,
        workflowId: runId,
        payload: e.payload ?? {},
        occurTime: timestampNow(),
      });
      log.push(ev);
      if (e.waits) {
        const id = this.raise(runId, e, ev.occurTime!);
        this.held.set(id, { runId, rest: events.slice(i + 1) });
        break;
      }
    }
    this.events.set(runId, log);
    for (const wake of this.appended.get(runId) ?? []) wake();
    this.appended.delete(runId);
  }

  /** Whether a run waits on an approval or a question, so more events are coming. */
  waiting(runId: string): boolean {
    return [...this.held.values()].some((h) => h.runId === runId);
  }

  /** The pending approval or question a waiting scripted event raises. */
  private raise(runId: string, e: ScriptedEvent, createTime: Timestamp): string {
    const p = e.payload ?? {};
    if (e.type === "approval.requested") {
      const id = String(p.approval_id ?? this.id("appr"));
      this.approvals.set(id, {
        id,
        runId,
        title: String(p.title ?? ""),
        kind: p.approval_type === "tool_call" ? ApprovalKind.TOOL_CALL : ApprovalKind.WORKFLOW_STEP,
        decider: p.decider === "org_member" ? Decider.ORG_MEMBER : Decider.END_USER,
        createTime,
      });
      return id;
    }
    if (e.type === "question.asked") {
      const id = String(p.question_id ?? this.id("q"));
      const details = p.details;
      this.questions.set(id, {
        id,
        runId,
        nodeId: String(p.node_id ?? ""),
        details: details && typeof details === "object" && !Array.isArray(details) ? details : undefined,
        createTime,
      });
      return id;
    }
    throw new Error(`fake-engine: only approval.requested and question.asked can wait, not ${e.type}`);
  }

  /** Resumes a run waiting on `itemId`: `first`, then the rest of its script. */
  private resume(itemId: string, first: ScriptedEvent): void {
    const h = this.held.get(itemId);
    if (!h) return;
    this.held.delete(itemId);
    this.append(h.runId, [first, ...h.rest]);
  }

  /** Resolves on the run's next append, or when `signal` aborts. */
  private nextAppend(runId: string, signal: AbortSignal): Promise<void> {
    return new Promise((resolve) => {
      const set = this.appended.get(runId) ?? new Set();
      const wake = () => {
        signal.removeEventListener("abort", wake);
        set.delete(wake);
        resolve();
      };
      set.add(wake);
      this.appended.set(runId, set);
      signal.addEventListener("abort", wake, { once: true });
    });
  }

  /**
   * Who called: the session token's end user and scopes, or undefined for any
   * other credential (the app key).
   */
  private sessionOf(headers: Headers): { endUserId: string; scopes: string[] } | undefined {
    const token = headers.get("authorization")?.replace(/^Bearer /, "");
    return this.sessionTokens.find((t) => t.token === token);
  }

  /** The Reliant id of a run's end user; undefined for none. */
  private runEndUserId(runId: string): string | undefined {
    const external = this.runs.get(runId)?.endUser;
    return external ? this.endUsers.get(external)?.id : undefined;
  }

  /** A run in the fake, with its log, as if StartRun had started it. */
  addRun(runId: string, script: ScriptedEvent[] = this.runScript, stream: StreamScript = this.defaultStreamScript): Run {
    const run = create(RunSchema, {
      id: runId,
      workflow: "triage",
      status: RunStatus.RUNNING,
      createTime: timestampNow(),
    });
    this.runs.set(runId, run);
    this.append(runId, script);
    this.streamScripts.set(runId, stream);
    return run;
  }

  private id(prefix: string): string {
    return `${prefix}_${this.nextId++}`;
  }

  private takeFailure(method: string): void {
    const err = this.failures.get(method)?.shift();
    if (err) throw err;
  }

  private routes(router: ConnectRouter): void {
    const fake = this;
    router.service(EngineRunService, {
      startRun(req) {
        fake.takeFailure("StartRun");
        const body = JSON.stringify({ w: req.workflow, e: req.endUser, i: req.inputs, m: req.metadata });
        if (req.idempotencyKey) {
          const prior = fake.runKeys.get(req.idempotencyKey);
          if (prior && prior.body !== body) {
            const err = new ConnectError("idempotency key reused", Code.AlreadyExists);
            err.metadata.set("x-forge-error-reason", "idempotency_key_reused");
            err.metadata.set("x-reliant-original-run-id", prior.runId);
            throw err;
          }
          if (prior) return { run: fake.runs.get(prior.runId) };
        }
        const run = fake.addRun(fake.id("run"));
        run.workflow = req.workflow;
        run.endUser = req.endUser;
        run.metadata = { ...req.metadata };
        if (req.idempotencyKey) fake.runKeys.set(req.idempotencyKey, { body, runId: run.id });
        return { run };
      },
      getRun(req) {
        fake.takeFailure("GetRun");
        const run = fake.runs.get(req.runId);
        if (!run) throw new ConnectError("run not found", Code.NotFound);
        return { run };
      },
      listRuns() {
        fake.takeFailure("ListRuns");
        return { runs: [...fake.runs.values()], nextPageToken: "" };
      },
      cancelRun(req) {
        fake.takeFailure("CancelRun");
        const run = fake.runs.get(req.runId);
        if (!run) throw new ConnectError("run not found", Code.NotFound);
        run.status = RunStatus.CANCELED;
        return { run };
      },
      async *streamRunEvents(req, ctx) {
        fake.takeFailure("StreamRunEvents");
        if (!fake.events.has(req.runId)) throw new ConnectError("run not found", Code.NotFound);
        const n = fake.connections.get(req.runId) ?? 0;
        fake.connections.set(req.runId, n + 1);
        const script = fake.streamScripts.get(req.runId) ?? {};
        const cut = script.cuts?.[n];
        let sent = 0;
        let after = req.afterSeq;
        for (;;) {
          for (const ev of fake.events.get(req.runId) ?? []) {
            if (ev.seq <= after) continue;
            if (cut && sent === cut.after) {
              if (cut.how === "error") throw new ConnectError("connection reset", Code.Unavailable);
              return;
            }
            if (script.heartbeats) yield { kind: { case: "heartbeat", value: { lastSeq: ev.seq - 1n } } };
            yield { kind: { case: "event", value: ev } };
            after = ev.seq;
            sent++;
          }
          // A run waiting on a person keeps the stream open, as the server's does.
          if (!fake.waiting(req.runId) || ctx.signal.aborted) return;
          await fake.nextAppend(req.runId, ctx.signal);
        }
      },
    });
    router.service(EngineWorkflowService, {
      publishWorkflow(req) {
        fake.takeFailure("PublishWorkflow");
        const body = JSON.stringify(req.bundle?.workflows.map((f) => [f.path, f.content]));
        if (req.idempotencyKey) {
          const prior = fake.publishKeys.get(req.idempotencyKey);
          if (prior && prior.body === body) return { version: prior.version, created: false };
          if (prior) {
            const err = new ConnectError("idempotency key reused", Code.AlreadyExists);
            err.metadata.set("x-forge-error-reason", "idempotency_key_reused");
            throw err;
          }
        }
        const root = req.bundle?.workflows[0]?.content ?? "";
        const name = req.name || /^name:\s*(\S+)/m.exec(root)?.[1] || "workflow";
        const list = fake.versions.get(name) ?? [];
        const version = create(WorkflowVersionSchema, {
          name,
          version: list.length + 1,
          versionId: fake.id("wfv"),
          labels: req.promote,
          description: req.description,
          createTime: timestampNow(),
        });
        list.push(version);
        fake.versions.set(name, list);
        if (req.idempotencyKey) fake.publishKeys.set(req.idempotencyKey, { body, version });
        return { version, created: true };
      },
      listWorkflows() {
        return { workflows: [], nextPageToken: "" };
      },
      getWorkflow(req) {
        const v = fake.versions.get(req.name)?.at(-1);
        if (!v) throw new ConnectError("workflow not found", Code.NotFound);
        return { version: v, latestVersion: v.version };
      },
      validateWorkflow(req) {
        return { valid: true, name: req.name };
      },
      deprecateWorkflowVersion(req) {
        const v = fake.versions.get(req.name)?.[req.version - 1];
        if (!v) throw new ConnectError("workflow not found", Code.NotFound);
        v.deprecated = true;
        return { version: v };
      },
      promoteWorkflowVersion(req) {
        const v = fake.versions.get(req.name)?.[req.version - 1];
        if (!v) throw new ConnectError("workflow not found", Code.NotFound);
        v.labels.push(req.label);
        return { version: v };
      },
    });
    const endUserByRef = (ref: { case: "endUserId" | "externalId" | undefined; value?: string }) => {
      const u =
        ref.case === "externalId"
          ? fake.endUsers.get(ref.value ?? "")
          : [...fake.endUsers.values()].find((x) => x.id === ref.value);
      if (!u) throw new ConnectError("end user not found", Code.NotFound);
      return u;
    };
    const upsert = (externalId: string) => {
      let u = fake.endUsers.get(externalId);
      const created = !u;
      if (!u) {
        u = create(EndUserSchema, { id: fake.id("eu"), externalId, createdAt: timestampNow(), updatedAt: timestampNow() });
        fake.endUsers.set(externalId, u);
      }
      return { endUser: u, created };
    };
    router.service(EngineEndUserService, {
      upsertEndUser(req) {
        fake.takeFailure("UpsertEndUser");
        const res = upsert(req.externalId);
        res.endUser.displayName = req.displayName;
        res.endUser.metadata = { ...req.metadata };
        return res;
      },
      getEndUser(req) {
        return { endUser: endUserByRef(req.endUser) };
      },
      listEndUsers() {
        return { endUsers: [...fake.endUsers.values()], nextPageToken: "" };
      },
      deleteEndUser(req) {
        const u = endUserByRef(req.endUser);
        fake.endUsers.delete(u.externalId);
        return { endUserId: u.id, revokedTokens: 0n };
      },
      createSessionToken(req) {
        fake.takeFailure("CreateSessionToken");
        // As the server does for a run naming a new end user.
        const u = req.endUser.case === "externalId" ? upsert(req.endUser.value).endUser : endUserByRef(req.endUser);
        const token = `rlat_eu_${fake.nextId++}`;
        fake.sessionTokens.push({ token, endUserId: u.id, scopes: [...req.scopes] });
        const ttl = req.ttl ? Number(req.ttl.seconds) * 1000 : 3_600_000;
        return {
          token,
          expiresAt: timestampFromDate(new Date(Date.now() + ttl)),
          scopes: req.scopes,
          endUserId: u.id,
          tokenId: fake.id("tok"),
        };
      },
    });
    router.service(EngineWebhookEndpointService, {
      createWebhookEndpoint(req) {
        const endpoint = create(WebhookEndpointSchema, {
          id: fake.id("whe"),
          url: req.url,
          description: req.description,
          eventTypes: req.eventTypes,
          enabled: !req.disabled,
          createTime: timestampNow(),
        });
        fake.endpoints.set(endpoint.id, endpoint);
        return { endpoint, secret: "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw" };
      },
      listWebhookEndpoints() {
        return { endpoints: [...fake.endpoints.values()] };
      },
      getWebhookEndpoint(req) {
        const e = fake.endpoints.get(req.endpointId);
        if (!e) throw new ConnectError("endpoint not found", Code.NotFound);
        return { endpoint: e };
      },
      updateWebhookEndpoint(req) {
        const e = fake.endpoints.get(req.endpointId);
        if (!e) throw new ConnectError("endpoint not found", Code.NotFound);
        if (req.url !== undefined) e.url = req.url;
        if (req.enabled !== undefined) e.enabled = req.enabled;
        if (req.eventTypes) e.eventTypes = [...req.eventTypes.eventTypes];
        return { endpoint: e };
      },
      deleteWebhookEndpoint(req) {
        fake.endpoints.delete(req.endpointId);
        return {};
      },
      rotateWebhookEndpointSecret() {
        return { secret: "whsec_c2Vjb25kLXNlY3JldC1mb3ItdGhlLWZha2UtZW5naW5l" };
      },
      listWebhookDeliveries() {
        return { deliveries: [], nextPageToken: "" };
      },
      redeliverWebhookDelivery() {
        throw new ConnectError("delivery not found", Code.NotFound);
      },
    });
    // EngineApprovalService as the server gates it (internal/grpc/interceptors
    // end_user_procedures.go, procedure_scopes.go; handlers/engine_approval):
    // Decide and Answer admit only an end-user session token, which needs its
    // scope and reaches only its own end user's runs (anything else is
    // not_found).
    const requireSession = (headers: Headers, procedure: string, scope: string) => {
      const session = fake.sessionOf(headers);
      if (!session) {
        throw refusal(
          Code.PermissionDenied,
          "end_user_session_required",
          {},
          `only an end-user session token can call reliant.engine.v1.EngineApprovalService/${procedure}; the app key never can`,
        );
      }
      requireScope(session, scope);
      return session;
    };
    const requireScope = (session: { scopes: string[] }, scope: string) => {
      if (!session.scopes.includes(scope)) {
        throw refusal(Code.PermissionDenied, "scope_missing", {}, `this credential lacks the ${scope} scope`);
      }
    };
    const checkKey = (key: string | undefined, body: string) => {
      if (!key) return;
      const prior = fake.decisionKeys.get(key);
      if (prior !== undefined && prior !== body) {
        throw refusal(Code.AlreadyExists, "idempotency_key_reused");
      }
      fake.decisionKeys.set(key, body);
    };
    router.service(EngineApprovalService, {
      listPending(req, ctx) {
        fake.takeFailure("ListPending");
        const session = fake.sessionOf(ctx.requestHeader);
        if (session) requireScope(session, "runs:read");
        const mine = (runId: string) =>
          (!session || fake.runEndUserId(runId) === session.endUserId) &&
          (req.runId === undefined || runId === req.runId) &&
          // A session token's list is pinned to its own end user, whatever end_user says.
          (session !== undefined || req.endUser === undefined || fake.runs.get(runId)?.endUser === req.endUser);
        const items: { at: Timestamp; item: PendingItem["item"] }[] = [];
        for (const a of fake.approvals.values()) {
          if (a.decision || !mine(a.runId)) continue;
          items.push({
            at: a.createTime,
            item: {
              case: "approval",
              value: create(PendingApprovalSchema, {
                approvalId: a.id,
                runId: a.runId,
                endUser: fake.runs.get(a.runId)?.endUser ?? "",
                title: a.title,
                kind: a.kind,
                decider: a.decider,
                createTime: a.createTime,
              }),
            },
          });
        }
        for (const q of fake.questions.values()) {
          if (q.answer || !mine(q.runId)) continue;
          items.push({
            at: q.createTime,
            item: {
              case: "question",
              value: create(PendingQuestionSchema, {
                questionId: q.id,
                runId: q.runId,
                endUser: fake.runs.get(q.runId)?.endUser ?? "",
                nodeId: q.nodeId,
                details: q.details,
                createTime: q.createTime,
              }),
            },
          });
        }
        items.sort((x, y) => Number(x.at.seconds - y.at.seconds) || x.at.nanos - y.at.nanos);
        const start = req.pageToken ? Number(req.pageToken) : 0;
        const size = req.pageSize || 50;
        const page = items.slice(start, start + size);
        return {
          items: page.map((p) => create(PendingItemSchema, { item: p.item })),
          nextPageToken: start + size < items.length ? String(start + size) : "",
        };
      },
      decide(req, ctx) {
        fake.takeFailure("Decide");
        const session = requireSession(ctx.requestHeader, "Decide", "approvals:decide");
        if (req.decision !== Decision.APPROVE && req.decision !== Decision.DENY) {
          throw new ConnectError("decision: value must be approve or deny", Code.InvalidArgument);
        }
        const a = fake.approvals.get(req.approvalId);
        if (!a || fake.runEndUserId(a.runId) !== session.endUserId) {
          throw new ConnectError("approval not found", Code.NotFound);
        }
        if (a.decider === Decider.ORG_MEMBER) {
          throw refusal(Code.FailedPrecondition, "org_member_decider_required");
        }
        const comment = req.comment ?? "";
        checkKey(req.idempotencyKey, JSON.stringify(["decide", a.id, req.decision, comment]));
        if (a.decision) {
          if (a.decision.decision !== req.decision || a.decision.comment !== comment) {
            throw refusal(Code.FailedPrecondition, "approval_not_pending");
          }
          return { decision: { approvalId: a.id, ...a.decision, decideTime: a.decision.time }, replayed: true };
        }
        a.decision = { decision: req.decision, comment, time: timestampNow() };
        fake.resume(a.id, {
          type: "approval.decided",
          payload: {
            approval_id: a.id,
            approval_type: "approval",
            title: a.title,
            status: req.decision === Decision.APPROVE ? "approved" : "denied",
          },
        });
        return { decision: { approvalId: a.id, ...a.decision, decideTime: a.decision.time }, replayed: false };
      },
      answer(req, ctx) {
        fake.takeFailure("Answer");
        const session = requireSession(ctx.requestHeader, "Answer", "questions:answer");
        if (!req.response) throw new ConnectError("response: value is required", Code.InvalidArgument);
        const q = fake.questions.get(req.questionId);
        if (!q || fake.runEndUserId(q.runId) !== session.endUserId) {
          throw new ConnectError("question not found", Code.NotFound);
        }
        const response = JSON.stringify(req.response);
        checkKey(req.idempotencyKey, JSON.stringify(["answer", q.id, response]));
        if (q.answer) {
          if (q.answer.response !== response) throw refusal(Code.FailedPrecondition, "question_not_pending");
          return { questionId: q.id, answerTime: q.answer.time, replayed: true };
        }
        q.answer = { response, time: timestampNow() };
        fake.resume(q.id, {
          type: "question.answered",
          payload: { question_id: q.id, status: "answered", node_id: q.nodeId },
        });
        return { questionId: q.id, answerTime: q.answer.time, replayed: false };
      },
    });
    router.service(EngineUsageService, {
      getUsage(req) {
        fake.takeFailure("GetUsage");
<<<<<<< HEAD
        if (req.groupBy.length === 0) return { rows: [], nextPageToken: "" };
        const start = req.pageToken ? Number(req.pageToken) : 0;
        const size = req.pageSize || 50;
        return {
          rows: fake.usageRows.slice(start, start + size).map((r) => create(UsageRowSchema, r)),
          nextPageToken: start + size < fake.usageRows.length ? String(start + size) : "",
=======
        return {
          rows: [
            create(UsageRowSchema, {
              endUser: "cust_8812",
              llmCalls: 3n,
              llmCostUsdNanos: 4_200_000n,
              nodeExecutions: 2n,
              nodeExecutionCostUsdNanos: 1_000_000n,
              totalCostUsdNanos: 5_200_000n,
            }),
          ].filter(() => req.groupBy.length > 0),
          nextPageToken: "",
>>>>>>> refs/remotes/origin/main
        };
      },
      async *exportUsage() {
        yield { data: new TextEncoder().encode("end_user,total_cost_usd_nanos\n"), contentType: "text/csv" };
        yield { data: new TextEncoder().encode("cust_8812,5200000\n") };
      },
    });
  }
}

/** A ConnectError as the server refuses with: a code, a reason, metadata. */
export function refusal(
  code: Code,
  reason: string,
  metadata: Record<string, string> = {},
  message: string = reason,
): ConnectError {
  const err = new ConnectError(message, code);
  err.metadata.set("x-forge-error-reason", reason);
  for (const [k, v] of Object.entries(metadata)) err.metadata.set(k, v);
  return err;
}
