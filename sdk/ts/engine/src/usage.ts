// engine.usage: what Reliant charged for your runs, by end user, workflow,
// run, model or day. Needs an app key holding `billing:read`.
//
// Built on reliant#4133 (EngineUsageService), still open when this SDK was
// written: the proto is the contract, but the server may refuse until it lands.

import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { createClient, type Client, type Transport } from "@connectrpc/connect";
import {
  EngineUsageService,
  UsageFormat,
  UsageGroupBy,
  type UsageRow as UsageRowPb,
} from "./gen/reliant/engine/v1/usage_pb.js";
import { call, retrySafe, type CallContext, type CallOptions } from "./call.js";
import { EngineError } from "./errors.js";
import { withRetry } from "./retry.js";

/** A dimension usage rows are keyed by. */
export type UsageDimension = "end_user" | "workflow" | "run" | "model" | "day" | "engine_app";

const DIMENSIONS: Record<UsageDimension, UsageGroupBy> = {
  end_user: UsageGroupBy.END_USER,
  workflow: UsageGroupBy.WORKFLOW,
  run: UsageGroupBy.RUN,
  model: UsageGroupBy.MODEL,
  day: UsageGroupBy.DAY,
  engine_app: UsageGroupBy.ENGINE_APP,
};

/**
 * One group's usage. Only the dimensions asked for are set; an empty one is
 * spend with no value for it (runs for no end user, node executions for
 * `model`). Costs are USD nanos (1e-9 USD), as bigint: sums can pass 2^53.
 */
export interface UsageRow {
  /** Reliant's id for the end user (`EndUser.id`), not yours. */
  endUser: string;
  workflow: string;
  runId: string;
  model: string;
  /** The UTC day, YYYY-MM-DD. */
  day: string;
  engineAppId: string;
  llmCostUsdNanos: bigint;
  llmCalls: number;
  inputTokens: number;
  outputTokens: number;
  nodeExecutions: number;
  nodeExecutionCostUsdNanos: bigint;
  totalCostUsdNanos: bigint;
}

export interface UsageQuery {
  /** 1 to 3 distinct dimensions, the rows' key in order. */
  groupBy: UsageDimension[];
  /** Inclusive. */
  start: Date;
  /** Exclusive; at most 400 days after start. */
  end: Date;
}

function rowFromProto(r: UsageRowPb): UsageRow {
  return {
    endUser: r.endUser,
    workflow: r.workflow,
    runId: r.runId,
    model: r.model,
    day: r.day,
    engineAppId: r.engineAppId,
    llmCostUsdNanos: r.llmCostUsdNanos,
    llmCalls: Number(r.llmCalls),
    inputTokens: Number(r.inputTokens),
    outputTokens: Number(r.outputTokens),
    nodeExecutions: Number(r.nodeExecutions),
    nodeExecutionCostUsdNanos: r.nodeExecutionCostUsdNanos,
    totalCostUsdNanos: r.totalCostUsdNanos,
  };
}

export class UsageClient {
  private readonly client: Client<typeof EngineUsageService>;

  constructor(
    transport: Transport,
    private readonly ctx: CallContext,
  ) {
    this.client = createClient(EngineUsageService, transport);
  }

  /** One page of usage rows over [start, end). */
  async get(
    query: UsageQuery & { pageSize?: number; pageToken?: string },
    options?: CallOptions,
  ): Promise<{ rows: UsageRow[]; nextPageToken: string }> {
    const res = await call(
      this.ctx,
      EngineUsageService.method.getUsage,
      () =>
        this.client.getUsage(
          {
            groupBy: query.groupBy.map((d) => DIMENSIONS[d]),
            startTime: timestampFromDate(query.start),
            endTime: timestampFromDate(query.end),
            pageSize: query.pageSize ?? 0,
            pageToken: query.pageToken ?? "",
          },
          options,
        ),
      options,
    );
    return { rows: res.rows.map(rowFromProto), nextPageToken: res.nextPageToken };
  }

  /**
   * Every row over [start, end) as one file, CSV or JSON, in chunks: write
   * each chunk in order. A failure after the first chunk means the file is
   * incomplete; the export is retried only before any chunk arrived.
   */
  async *export(
    query: UsageQuery & { format: "csv" | "json" },
    options?: CallOptions,
  ): AsyncGenerator<Uint8Array> {
    const req = {
      groupBy: query.groupBy.map((d) => DIMENSIONS[d]),
      startTime: timestampFromDate(query.start),
      endTime: timestampFromDate(query.end),
      format: query.format === "csv" ? UsageFormat.CSV : UsageFormat.JSON,
    };
    // The first chunk is where a refusal arrives; nothing has been handed out
    // before it, so opening the export is as safe to retry as a read.
    const open = async () => {
      const it = this.client.exportUsage(req, options)[Symbol.asyncIterator]();
      return { it, first: await it.next() };
    };
    const { it, first } = await withRetry(
      open,
      retrySafe(EngineUsageService.method.exportUsage, undefined),
      this.ctx.retry,
      options?.signal,
    );
    if (first.done) return;
    yield first.value.data;
    try {
      for (let r = await it.next(); !r.done; r = await it.next()) yield r.value.data;
    } catch (e) {
      throw EngineError.from(e);
    }
  }
}
