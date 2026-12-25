// engine.runs: start a published workflow for one of your end users, read and
// cancel runs, and follow a run's events.

import { create, type JsonValue } from "@bufbuild/protobuf";
import { createClient, type Client, type Transport } from "@connectrpc/connect";
import {
  EngineRunService,
  RunStatus as RunStatusPb,
  type Compute as ComputePb,
  type Run as RunPb,
  ComputeSchema,
} from "./gen/reliant/engine/v1/run_pb.js";
import { call, type CallContext, type CallOptions } from "./call.js";
import { jsonToValues, toDate } from "./convert.js";
import { EngineError, canceledError, missingField } from "./errors.js";
import { isTerminal, runEventFromProto, type RunEvent } from "./events.js";
import { isTransient, sleep } from "./retry.js";

/** Where a run is in its lifecycle. */
export type RunStatus = "pending" | "running" | "paused" | "completed" | "failed" | "canceled" | "unspecified";

/** One execution of a workflow. */
export interface Run {
  /** What get, cancel and events take. */
  id: string;
  /** The workflow it executes, as start named it ("triage", "triage@v3"). */
  workflow: string;
  status: RunStatus;
  /** The verdict the workflow declared ("success", "failure"); empty when none. */
  outcome: string;
  /** Your id of the end user it was started for; empty when none. */
  endUser: string;
  metadata: Record<string, string>;
  createdAt: Date | undefined;
  /** When it reached completed, failed or canceled. */
  completedAt: Date | undefined;
}

/** Where a run's tools execute. */
export type Compute = { noMachine: true } | { daemonId: string };

export interface StartRunParams {
  /** A workflow you published: "triage" (newest), "triage@v3", "triage@prod". */
  workflow: string;
  /** Your own id for the person this run is for. Created on first use. */
  endUser?: string;
  /** The workflow's inputs, as JSON. */
  inputs?: Record<string, JsonValue>;
  /** Your tags: at most 32. Never a secret: every reader of the run sees them. */
  metadata?: Record<string, string>;
  /**
   * Makes the start safe to retry for 24 hours: a repeat returns the run the
   * first call started. The SDK retries a start automatically only when it
   * carries one.
   */
  idempotencyKey?: string;
  compute?: Compute;
}

export interface ListRunsParams {
  pageSize?: number;
  pageToken?: string;
  endUser?: string;
  workflow?: string[];
  status?: Exclude<RunStatus, "unspecified">[];
  metadata?: Record<string, string>;
}

export interface RunPage {
  runs: Run[];
  /** Pass as pageToken for the next page; empty on the last. */
  nextPageToken: string;
}

/** Options for {@link RunsClient.events}. */
export interface RunEventsOptions {
  /** Start after this seq: 0 (the default) from the beginning, the last seq you saw to resume. */
  afterSeq?: number;
  /** Stops the stream; the iteration then throws an EngineError `canceled`. */
  signal?: AbortSignal;
  /**
   * How long the stream may be silent before the SDK treats the connection as
   * dead and reconnects. The server sends a heartbeat every 15s while a run is
   * quiet. Default 45s.
   */
  idleTimeoutMs?: number;
  /**
   * How many reconnects in a row, with no event or heartbeat between them, before
   * the iteration gives up and throws the last failure. Default 10.
   */
  maxReconnects?: number;
  /** Called before each reconnect, with the seq it resumes after. */
  onReconnect?: (info: { attempt: number; afterSeq: number; error: EngineError | undefined }) => void;
}

const STATUS_NAMES: Record<RunStatusPb, RunStatus> = {
  [RunStatusPb.UNSPECIFIED]: "unspecified",
  [RunStatusPb.PENDING]: "pending",
  [RunStatusPb.RUNNING]: "running",
  [RunStatusPb.PAUSED]: "paused",
  [RunStatusPb.COMPLETED]: "completed",
  [RunStatusPb.FAILED]: "failed",
  [RunStatusPb.CANCELED]: "canceled",
};
const STATUS_VALUES = Object.fromEntries(Object.entries(STATUS_NAMES).map(([k, v]) => [v, Number(k)])) as Record<
  RunStatus,
  RunStatusPb
>;

export function runFromProto(r: RunPb | undefined): Run {
  if (!r) throw missingField("run");
  return {
    id: r.id,
    workflow: r.workflow,
    status: STATUS_NAMES[r.status] ?? "unspecified",
    outcome: r.outcome,
    endUser: r.endUser,
    metadata: { ...r.metadata },
    createdAt: toDate(r.createTime),
    completedAt: toDate(r.completeTime),
  };
}

function computeToProto(c: Compute | undefined): ComputePb | undefined {
  if (!c) return undefined;
  return create(ComputeSchema, {
    target: "daemonId" in c ? { case: "daemonId", value: c.daemonId } : { case: "noMachine", value: true },
  });
}

const RECONNECT_INITIAL_MS = 500;
const RECONNECT_MAX_MS = 15_000;

export class RunsClient {
  private readonly client: Client<typeof EngineRunService>;

  constructor(
    transport: Transport,
    private readonly ctx: CallContext,
  ) {
    this.client = createClient(EngineRunService, transport);
  }

  /**
   * Start a run. It returns at once, with the run pending or running; follow
   * it with {@link events} or a webhook.
   */
  async start(params: StartRunParams, options?: CallOptions): Promise<Run> {
    const res = await call(
      this.ctx,
      EngineRunService.method.startRun,
      () =>
        this.client.startRun(
          {
            workflow: params.workflow,
            endUser: params.endUser ?? "",
            inputs: jsonToValues(params.inputs),
            metadata: params.metadata ?? {},
            idempotencyKey: params.idempotencyKey,
            compute: computeToProto(params.compute),
          },
          options,
        ),
      options,
      params.idempotencyKey,
    );
    return runFromProto(res.run);
  }

  /** One run as it is now. A run that is not yours is `not_found`. */
  async get(runId: string, options?: CallOptions): Promise<Run> {
    const res = await call(this.ctx, EngineRunService.method.getRun, () => this.client.getRun({ runId }, options), options);
    return runFromProto(res.run);
  }

  /** One page of your runs, newest first. */
  async list(params: ListRunsParams = {}, options?: CallOptions): Promise<RunPage> {
    const res = await call(
      this.ctx,
      EngineRunService.method.listRuns,
      () =>
        this.client.listRuns(
          {
            pageSize: params.pageSize ?? 0,
            pageToken: params.pageToken ?? "",
            endUser: params.endUser,
            workflow: params.workflow ?? [],
            status: (params.status ?? []).map((s) => STATUS_VALUES[s]),
            metadata: params.metadata ?? {},
          },
          options,
        ),
      options,
    );
    return { runs: res.runs.map(runFromProto), nextPageToken: res.nextPageToken };
  }

  /** Every run the filters select, page by page. */
  async *listAll(params: Omit<ListRunsParams, "pageToken"> = {}, options?: CallOptions): AsyncGenerator<Run> {
    let pageToken = "";
    do {
      const page = await this.list({ ...params, pageToken }, options);
      yield* page.runs;
      pageToken = page.nextPageToken;
    } while (pageToken);
  }

  /**
   * Hard-stop a run. A canceled run cannot be resumed; canceling one that has
   * ended changes nothing. Not retried automatically.
   */
  async cancel(runId: string, options?: CallOptions): Promise<Run> {
    const res = await call(
      this.ctx,
      EngineRunService.method.cancelRun,
      () => this.client.cancelRun({ runId }, options),
      options,
    );
    return runFromProto(res.run);
  }

  /**
   * A run's events, in seq order, as an async iterable that ends after the
   * run's terminal event (run.completed, run.failed or run.canceled).
   *
   * It reconnects by itself when the connection drops, the server ends the
   * stream early (a deploy, a time limit) or the stream goes silent past
   * `idleTimeoutMs`, resuming after the last seq it yielded: no event is
   * missed or yielded twice. `lastSeq` is that seq, to resume from later.
   */
  events(runId: string, options: RunEventsOptions = {}): RunEventStream {
    return new RunEventStream(this.client, runId, options);
  }
}

/** The async iterable {@link RunsClient.events} returns. */
export class RunEventStream implements AsyncIterable<RunEvent> {
  private seq: number;

  constructor(
    private readonly client: Client<typeof EngineRunService>,
    private readonly runId: string,
    private readonly options: RunEventsOptions,
  ) {
    this.seq = options.afterSeq ?? 0;
  }

  /** The seq of the last event yielded (afterSeq before the first). */
  get lastSeq(): number {
    return this.seq;
  }

  [Symbol.asyncIterator](): AsyncIterator<RunEvent> {
    return this.iterate();
  }

  private async *iterate(): AsyncGenerator<RunEvent> {
    const { signal: userSignal, onReconnect } = this.options;
    const idleTimeoutMs = this.options.idleTimeoutMs ?? 45_000;
    const maxReconnects = this.options.maxReconnects ?? 10;
    let failures = 0;
    for (;;) {
      if (userSignal?.aborted) throw canceledError(userSignal.reason);
      const ctrl = new AbortController();
      const onUserAbort = () => ctrl.abort(userSignal?.reason);
      userSignal?.addEventListener("abort", onUserAbort, { once: true });
      let idle: ReturnType<typeof setTimeout> | undefined;
      let idledOut = false;
      const arm = () => {
        clearTimeout(idle);
        idle = setTimeout(() => {
          idledOut = true;
          ctrl.abort();
        }, idleTimeoutMs);
      };
      let failure: EngineError | undefined;
      try {
        arm();
        const stream = this.client.streamRunEvents(
          { runId: this.runId, afterSeq: BigInt(this.seq) },
          { signal: ctrl.signal },
        );
        for await (const res of stream) {
          failures = 0;
          if (res.kind.case !== "event") {
            arm(); // a heartbeat: the connection is alive
            continue;
          }
          const event = runEventFromProto(res.kind.value);
          if (event.seq <= this.seq) {
            arm();
            continue;
          }
          this.seq = event.seq;
          // The consumer's time with the event is not the server's silence.
          clearTimeout(idle);
          yield event;
          if (isTerminal(event)) return;
          arm();
        }
        // The server ended the stream before the run ended: resume.
      } catch (e) {
        if (userSignal?.aborted) throw canceledError(userSignal.reason);
        if (!idledOut) {
          failure = EngineError.from(e);
          if (!streamTransient(failure)) throw failure;
        }
      } finally {
        clearTimeout(idle);
        userSignal?.removeEventListener("abort", onUserAbort);
        ctrl.abort();
      }
      failures++;
      if (failures > maxReconnects) {
        throw failure ?? EngineError.from(new Error(`run ${this.runId}: the event stream ended ${failures} times in a row with nothing received`));
      }
      onReconnect?.({ attempt: failures, afterSeq: this.seq, error: failure });
      // The first reconnect after a clean end or an idle timeout is immediate;
      // a failure, or a repeat, backs off.
      if (failure || failures > 1) {
        const ceiling = Math.min(RECONNECT_MAX_MS, RECONNECT_INITIAL_MS * 2 ** (failures - 1));
        await sleep(ceiling / 2 + Math.random() * (ceiling / 2), userSignal);
      }
    }
  }
}

// A stream failure worth reconnecting for: everything a call retries, plus the
// ways a long-lived connection is cut (a proxy's cancel, a server time limit,
// a reset stream).
function streamTransient(err: EngineError): boolean {
  switch (err.code) {
    case "canceled":
    case "deadline_exceeded":
    case "internal":
      return true;
  }
  return isTransient(err);
}
