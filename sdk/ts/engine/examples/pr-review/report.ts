// The two-week review: per end user (per repository), how often a review
// failed, how long it took, and what it cost per node.
//
// Runs come from runs.list (status, timestamps, outcome); cost from
// usage.get grouped by end user. A `github:` end user runs only pr-review, so
// its usage is pr-review's. Costs stay exact bigint USD nanos until the
// per-node division.

import { pathToFileURL } from "node:url";
import { Engine, type Run } from "@reliantlabs/engine";

export interface ReportParams {
  /** Inclusive. */
  start: Date;
  /** Exclusive. */
  end: Date;
  /** The workflow's name ("pr-review"): runs of any of its versions or labels count. */
  workflow: string;
}

export interface EndUserReport {
  /** The end user (`github:<owner>/<repo>`); "" for spend with none. */
  endUser: string;
  runs: number;
  /** Ended `completed`. */
  completed: number;
  /** Ended `failed`. */
  failed: number;
  /** Ended `completed` with the workflow's `failure` outcome (it could not read or post). */
  failedOutcome: number;
  canceled: number;
  /** Not ended yet. */
  inFlight: number;
  /** (failed + failedOutcome) / ended runs; null with none ended. */
  failureRate: number | null;
  /** Over completed runs, completedAt - createdAt in ms (nearest rank); null with none. */
  p50LatencyMs: number | null;
  p95LatencyMs: number | null;
  llmCostUsdNanos: bigint;
  llmCalls: number;
  nodeExecutions: number;
  nodeExecutionCostUsdNanos: bigint;
  totalCostUsdNanos: bigint;
  /** LLM spend per node execution, USD; null with no nodes. */
  llmCostPerNodeUsd: number | null;
  /** What Engine billed per node execution (node execution cost / nodes), USD; null with no nodes. */
  billedPerNodeUsd: number | null;
  /** Everything (LLM and node executions) per node execution, USD; null with no nodes. */
  totalPerNodeUsd: number | null;
}

export interface Report {
  start: Date;
  end: Date;
  workflow: string;
  /** By end user, in id order. */
  endUsers: EndUserReport[];
  /** Every end user together. */
  total: EndUserReport;
}

interface Tally {
  runs: Run[];
  llmCostUsdNanos: bigint;
  llmCalls: number;
  nodeExecutions: number;
  nodeExecutionCostUsdNanos: bigint;
  totalCostUsdNanos: bigint;
}

const emptyTally = (): Tally => ({
  runs: [],
  llmCostUsdNanos: 0n,
  llmCalls: 0,
  nodeExecutions: 0,
  nodeExecutionCostUsdNanos: 0n,
  totalCostUsdNanos: 0n,
});

/** The nearest-rank percentile of ascending `sorted`; null when empty. */
function percentile(sorted: number[], p: number): number | null {
  if (sorted.length === 0) return null;
  return sorted[Math.max(0, Math.ceil(p * sorted.length) - 1)]!;
}

function perNode(nanos: bigint, nodes: number): number | null {
  return nodes === 0 ? null : Number(nanos) / nodes / 1e9;
}

function summarize(endUser: string, t: Tally): EndUserReport {
  const count = (pred: (r: Run) => boolean) => t.runs.filter(pred).length;
  const completed = count((r) => r.status === "completed");
  const failed = count((r) => r.status === "failed");
  const failedOutcome = count((r) => r.status === "completed" && r.outcome === "failure");
  const canceled = count((r) => r.status === "canceled");
  const ended = completed + failed + canceled;
  const latencies = t.runs
    .filter((r) => r.status === "completed" && r.createdAt && r.completedAt)
    .map((r) => r.completedAt!.getTime() - r.createdAt!.getTime())
    .sort((a, b) => a - b);
  return {
    endUser,
    runs: t.runs.length,
    completed,
    failed,
    failedOutcome,
    canceled,
    inFlight: t.runs.length - ended,
    failureRate: ended === 0 ? null : (failed + failedOutcome) / ended,
    p50LatencyMs: percentile(latencies, 0.5),
    p95LatencyMs: percentile(latencies, 0.95),
    llmCostUsdNanos: t.llmCostUsdNanos,
    llmCalls: t.llmCalls,
    nodeExecutions: t.nodeExecutions,
    nodeExecutionCostUsdNanos: t.nodeExecutionCostUsdNanos,
    totalCostUsdNanos: t.totalCostUsdNanos,
    llmCostPerNodeUsd: perNode(t.llmCostUsdNanos, t.nodeExecutions),
    billedPerNodeUsd: perNode(t.nodeExecutionCostUsdNanos, t.nodeExecutions),
    totalPerNodeUsd: perNode(t.totalCostUsdNanos, t.nodeExecutions),
  };
}

export async function report(engine: Engine, params: ReportParams): Promise<Report> {
  const { start, end, workflow } = params;
  const byUser = new Map<string, Tally>();
  const tally = (endUser: string) => {
    let t = byUser.get(endUser);
    if (!t) byUser.set(endUser, (t = emptyTally()));
    return t;
  };

  // Every run of the workflow started in [start, end). Filtered here rather
  // than by the server's workflow filter, which names one exact
  // "name[@version|label]" where a run may have started under any of them.
  for await (const run of engine.runs.listAll()) {
    const name = run.workflow.split("@")[0];
    const at = run.createdAt?.getTime();
    if (name !== workflow || at === undefined || at < start.getTime() || at >= end.getTime()) continue;
    tally(run.endUser).runs.push(run);
  }

  let pageToken = "";
  do {
    const page = await engine.usage.get({ groupBy: ["end_user"], start, end, pageToken });
    for (const row of page.rows) {
      const t = tally(row.endUser);
      t.llmCostUsdNanos += row.llmCostUsdNanos;
      t.llmCalls += row.llmCalls;
      t.nodeExecutions += row.nodeExecutions;
      t.nodeExecutionCostUsdNanos += row.nodeExecutionCostUsdNanos;
      t.totalCostUsdNanos += row.totalCostUsdNanos;
    }
    pageToken = page.nextPageToken;
  } while (pageToken);

  const all = emptyTally();
  for (const t of byUser.values()) {
    all.runs.push(...t.runs);
    all.llmCostUsdNanos += t.llmCostUsdNanos;
    all.llmCalls += t.llmCalls;
    all.nodeExecutions += t.nodeExecutions;
    all.nodeExecutionCostUsdNanos += t.nodeExecutionCostUsdNanos;
    all.totalCostUsdNanos += t.totalCostUsdNanos;
  }
  return {
    start,
    end,
    workflow,
    endUsers: [...byUser.entries()]
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      .map(([endUser, t]) => summarize(endUser, t)),
    total: summarize("total", all),
  };
}

const usd = (nanos: bigint) => `$${(Number(nanos) / 1e9).toFixed(4)}`;
const perNodeUsd = (v: number | null) => (v === null ? "-" : `$${v.toFixed(6)}`);
const ms = (v: number | null) => (v === null ? "-" : `${(v / 1000).toFixed(1)}s`);
const pct = (v: number | null) => (v === null ? "-" : `${(v * 100).toFixed(1)}%`);

/** The report as a markdown table, one row per end user and a total. */
export function formatReport(r: Report): string {
  const head = [
    "End user",
    "Runs",
    "Completed",
    "Failed",
    "Canceled",
    "Failure rate",
    "p50",
    "p95",
    "LLM cost",
    "Nodes",
    "Node cost",
    "Total cost",
    "LLM/node",
    "Billed/node",
  ];
  const row = (e: EndUserReport, name: string) =>
    [
      name,
      e.runs,
      e.completed,
      e.failedOutcome > 0 ? `${e.failed} (+${e.failedOutcome} outcome)` : e.failed,
      e.canceled,
      pct(e.failureRate),
      ms(e.p50LatencyMs),
      ms(e.p95LatencyMs),
      usd(e.llmCostUsdNanos),
      e.nodeExecutions,
      usd(e.nodeExecutionCostUsdNanos),
      usd(e.totalCostUsdNanos),
      perNodeUsd(e.llmCostPerNodeUsd),
      perNodeUsd(e.billedPerNodeUsd),
    ].join(" | ");
  return [
    `## ${r.workflow}: ${r.start.toISOString().slice(0, 10)} to ${r.end.toISOString().slice(0, 10)}`,
    "",
    `| ${head.join(" | ")} |`,
    `|${head.map(() => " --- ").join("|")}|`,
    ...r.endUsers.map((e) => `| ${row(e, e.endUser ? `\`${e.endUser}\`` : "(none)")} |`),
    `| ${row(r.total, "**total**")} |`,
    "",
  ].join("\n");
}

// Run as a script: the last 14 days, printed as markdown.
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const end = new Date();
  const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY, baseUrl: process.env.RELIANT_ENGINE_URL || undefined });
  const r = await report(engine, {
    start: new Date(end.getTime() - 14 * 24 * 3600_000),
    end,
    workflow: (process.env.PR_REVIEW_WORKFLOW || "pr-review").split("@")[0]!,
  });
  console.log(formatReport(r));
}
