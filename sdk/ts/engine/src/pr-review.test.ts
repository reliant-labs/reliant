// @vitest-environment node
//
// The pr-review design-partner backend (examples/pr-review/), run against the
// in-process Engine: GitHub deliveries in, the Engine calls a customer's
// backend makes out. Above all: an approval is decided with the repository's
// end-user session token, never the app key.

import { createHash, createHmac } from "node:crypto";
import { readFileSync } from "node:fs";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";
import { beforeEach, describe, expect, it } from "vitest";
import { createApp, sampleBucket, type App, type LogLine } from "../examples/pr-review/app.js";
import { configFromEnv, type PrReviewConfig } from "../examples/pr-review/config.js";
import { verifyGitHubSignature } from "../examples/pr-review/github.js";
import { formatReport, report } from "../examples/pr-review/report.js";
import { ENGINE_EVENT_TYPES, setup } from "../examples/pr-review/setup.js";
import { Engine } from "./engine.js";
import { Decision } from "./gen/reliant/engine/v1/approval_pb.js";
import { RunStatus } from "./gen/reliant/engine/v1/run_pb.js";
import { FakeEngine, refusal, type ScriptedEvent } from "./test/fake-engine.js";
import { signWebhook } from "./webhooks.js";

const KEY = "rlat_pr_review_app_key";
const GH_SECRET = "gh-hook-secret";
const WH_SECRET = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw";
const REPO = "reliant-labs/forge";
const OTHER_REPO = "reliant-labs/reliant";
const END_USER = `github:${REPO}`;
const SHA = "0123456789abcdef0123456789abcdef01234567";
const YAML = readFileSync(new URL("../examples/pr-review/pr-review.yaml", import.meta.url), "utf8");

const ENV = {
  RELIANT_ENGINE_KEY: KEY,
  GITHUB_WEBHOOK_SECRET: GH_SECRET,
  RELIANT_WEBHOOK_SECRETS: WH_SECRET,
  PR_REVIEW_REPOS: `${REPO}, ${OTHER_REPO}`,
  PR_REVIEW_GITHUB_CONNECTION: "controlplane:github-app:42",
  PR_REVIEW_GUIDANCE: "Mind the v1 compatibility rules.",
};

// A review that would request changes: the run waits on the maintainers. No
// approval_id, so each run's approval gets its own.
const REVIEW_RUN: ScriptedEvent[] = [
  { type: "run.started", payload: { workflow_name: "pr-review", status: "started" } },
  {
    type: "approval.requested",
    payload: {
      approval_type: "approval",
      title: `Request changes on ${REPO}#42 at ${SHA.slice(0, 12)}?`,
      status: "pending",
      thread_id: "thr_1",
    },
    waits: true,
  },
  { type: "run.completed", payload: { workflow_name: "pr-review", status: "completed", outcome: "success" } },
];

let fake: FakeEngine;
let config: PrReviewConfig;
let app: App;
let logs: LogLine[];
let bodies: { procedure: string; body: string }[];

/** The app under `env`, on fake.fetch, recording each request's body for the assertions on it. */
function build(env: Record<string, string>): void {
  const fetch: typeof globalThis.fetch = async (input, init) => {
    const req = new Request(input, init);
    bodies.push({ procedure: new URL(req.url).pathname, body: await req.clone().text() });
    return fake.fetch(req);
  };
  config = configFromEnv(env);
  logs = [];
  app = createApp({
    engine: new Engine({ apiKey: KEY, fetch }),
    config,
    sessionEngine: (token) => new Engine({ sessionToken: token, fetch }),
    log: (line) => logs.push(line),
  });
}

beforeEach(() => {
  fake = new FakeEngine();
  fake.runScript = REVIEW_RUN;
  bodies = [];
  build(ENV);
});

/** The JSON bodies of every call of `method`. */
function sent(method: string): Record<string, unknown>[] {
  return bodies.filter((b) => b.procedure.endsWith(`/${method}`)).map((b) => JSON.parse(b.body));
}

function deliver(event: string, payload: unknown, opts: { delivery?: string; secret?: string } = {}): Promise<Response> {
  const body = JSON.stringify(payload);
  const sig = createHmac("sha256", opts.secret ?? GH_SECRET)
    .update(body)
    .digest("hex");
  return app.github(
    new Request("https://pr-review.example/github", {
      method: "POST",
      body,
      headers: {
        "content-type": "application/json",
        "x-github-event": event,
        "x-github-delivery": opts.delivery ?? "d-1",
        "x-hub-signature-256": `sha256=${sig}`,
      },
    }),
  );
}

function pullRequest(
  action: string,
  opts: { repo?: string; n?: number; sha?: string; draft?: boolean; label?: string } = {},
): unknown {
  return {
    action,
    pull_request: { number: opts.n ?? 42, draft: opts.draft ?? false, state: "open", head: { sha: opts.sha ?? SHA } },
    ...(opts.label ? { label: { name: opts.label } } : {}),
    repository: { full_name: opts.repo ?? REPO },
  };
}

function comment(body: string, association: string, opts: { repo?: string; n?: number; id?: number } = {}): unknown {
  const id = opts.id ?? 9001;
  return {
    action: "created",
    issue: { number: opts.n ?? 42, pull_request: { url: "https://api.github.com/pulls/42" } },
    comment: {
      id,
      body,
      html_url: `https://github.com/${opts.repo ?? REPO}/pull/${opts.n ?? 42}#issuecomment-${id}`,
      author_association: association,
      user: { login: "maintainer", type: "User" },
    },
    repository: { full_name: opts.repo ?? REPO },
  };
}

/** The approval the run for `repo`#`n` waits on. */
function approvalOf(repo: string, n: number) {
  const run = [...fake.runs.values()].find((r) => r.endUser === `github:${repo}` && r.metadata.pr === String(n));
  return [...fake.approvals.values()].find((a) => a.runId === run?.id);
}

describe("config", () => {
  it("names every missing variable", () => {
    expect(() => configFromEnv({ PR_REVIEW_REPOS: REPO })).toThrow(
      "set RELIANT_ENGINE_KEY, GITHUB_WEBHOOK_SECRET, PR_REVIEW_GITHUB_CONNECTION",
    );
    expect(() => configFromEnv({ RELIANT_ENGINE_KEY: KEY }, "setup")).toThrow("set PR_REVIEW_REPOS, PR_REVIEW_PUBLIC_URL");
    expect(() => configFromEnv({ ...ENV, PR_REVIEW_REPOS: "forge" })).toThrow("must be owner/repo, not forge");
  });

  it("defaults the workflow and the deciders, and splits the lists", () => {
    expect(config).toMatchObject({
      repos: [REPO, OTHER_REPO],
      webhookSecrets: [WH_SECRET],
      workflow: "pr-review",
      deciders: ["OWNER", "MEMBER"],
      engineUrl: undefined,
    });
  });
});

describe("GitHub signatures", () => {
  it("accepts only the HMAC of the exact body", async () => {
    const body = '{"a":1}';
    const sig = `sha256=${createHmac("sha256", "s").update(body).digest("hex")}`;
    expect(await verifyGitHubSignature(body, sig, "s")).toBe(true);
    expect(await verifyGitHubSignature(body + " ", sig, "s")).toBe(false);
    expect(await verifyGitHubSignature(body, sig, "t")).toBe(false);
    expect(await verifyGitHubSignature(body, null, "s")).toBe(false);
    expect(await verifyGitHubSignature(body, "sha1=abc", "s")).toBe(false);
  });

  it("refuses a delivery with a bad signature, and starts nothing", async () => {
    const res = await deliver("pull_request", pullRequest("opened"), { secret: "wrong" });
    expect(res.status).toBe(401);
    expect(fake.calls("StartRun")).toHaveLength(0);
  });
});

describe("pull_request", () => {
  it("starts one run per head, for the repository's end user, on the app key", async () => {
    const res = await deliver("pull_request", pullRequest("opened"));
    expect(res.status).toBe(202);
    const { runId } = await res.json();
    expect(fake.runs.get(runId)).toMatchObject({ workflow: "pr-review", endUser: END_USER });

    expect(sent("StartRun")).toEqual([
      {
        workflow: "pr-review",
        endUser: END_USER,
        inputs: {
          repo: REPO,
          pr_number: 42,
          head_sha: SHA,
          reason: "opened",
          github_connection: "controlplane:github-app:42",
          review_guidance: "Mind the v1 compatibility rules.",
        },
        metadata: { repo: REPO, pr: "42", sha: SHA, reason: "opened", source: "github" },
        idempotencyKey: `pr-review:${REPO}#42@${SHA}`,
      },
    ]);
    expect(sent("StartRun")[0]).not.toHaveProperty("compute");
    expect(fake.calls("StartRun")[0]?.headers.get("authorization")).toBe(`Bearer ${KEY}`);

    // GitHub redelivers the same event: the same run.
    const again = await deliver("pull_request", pullRequest("opened"));
    expect(again.status).toBe(202);
    expect((await again.json()).runId).toBe(runId);
    expect(fake.runs.size).toBe(1);
  });

  it("ignores drafts, other repositories and other actions", async () => {
    for (const payload of [
      pullRequest("opened", { draft: true }),
      pullRequest("opened", { repo: "someone/else" }),
      pullRequest("closed"),
      pullRequest("synchronize"),
      pullRequest("labeled", { label: "bug" }),
    ]) {
      expect((await deliver("pull_request", payload)).status).toBe(204);
    }
    expect((await deliver("push", { ref: "refs/heads/main" })).status).toBe(204);
    expect(fake.calls("StartRun")).toHaveLength(0);
    expect(logs.filter((l) => l.kind === "github_ignored")).toHaveLength(6);
  });

  it("matches the allowlist case-insensitively, under the allowlist's spelling", async () => {
    await deliver("pull_request", pullRequest("opened", { repo: "Reliant-Labs/Forge" }));
    expect(sent("StartRun")[0]).toMatchObject({ endUser: END_USER, metadata: { repo: REPO } });
  });

  it("reviews the same head again for the re-review label, once per delivery", async () => {
    const first = await (await deliver("pull_request", pullRequest("opened"))).json();
    const res = await deliver("pull_request", pullRequest("labeled", { label: "agent:re-review" }), { delivery: "d-7" });
    expect(res.status).toBe(202);
    const { runId } = await res.json();
    expect(runId).not.toBe(first.runId);
    expect(sent("StartRun")[1]).toMatchObject({
      inputs: { reason: "re-review" },
      metadata: { reason: "re-review" },
      idempotencyKey: `pr-review:${REPO}#42@${SHA}:rereview:d-7`,
    });
  });

  it("keeps the first run when the same head asks again for another reason", async () => {
    const first = await (await deliver("pull_request", pullRequest("opened"))).json();
    const res = await deliver("pull_request", pullRequest("ready_for_review"), { delivery: "d-2" });
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ runId: first.runId, alreadyReviewed: true });
    expect(fake.runs.size).toBe(1);
  });

  it("answers 502 when Engine refuses, so GitHub can redeliver, and logs no secret", async () => {
    fake.failNext("StartRun", refusal(Code.PermissionDenied, "engine_not_enabled"));
    const res = await deliver("pull_request", pullRequest("opened"));
    expect(res.status).toBe(502);
    expect(logs.at(-1)).toMatchObject({ kind: "engine_error", code: "permission_denied", reason: "engine_not_enabled" });
    const all = JSON.stringify(logs);
    for (const secret of [KEY, GH_SECRET, WH_SECRET]) expect(all).not.toContain(secret);
  });
});

describe("sampling", () => {
  it("is SHA-256 of owner/repo#n, first 4 bytes big-endian, mod 100, the same every time", async () => {
    const want = createHash("sha256").update(`${REPO}#42`).digest().readUInt32BE(0) % 100;
    expect(await sampleBucket(REPO, 42)).toBe(want);
    expect(await sampleBucket(REPO, 42)).toBe(want);
  });

  it("disables ordinary reviews and re-reviews at 0%", async () => {
    build({ ...ENV, PR_REVIEW_SAMPLE_PERCENT: "0" });
    for (const n of [1, 2, 3, 42, 43]) {
      expect((await deliver("pull_request", pullRequest("opened", { n }))).status).toBe(204);
      expect((await deliver("pull_request", pullRequest("labeled", { n, label: "agent:re-review" }))).status).toBe(204);
    }
    expect(fake.calls("StartRun")).toHaveLength(0);
    expect(logs.filter((l) => l.kind === "github_ignored" && l.why === "disabled")).toHaveLength(10);
  });

  it("bypasses nonzero sampling for the re-review label: someone asked for the review", async () => {
    const bucket = await sampleBucket(REPO, 42);
    expect(bucket).toBeGreaterThan(1);
    build({ ...ENV, PR_REVIEW_SAMPLE_PERCENT: String(bucket - 1) });
    expect((await deliver("pull_request", pullRequest("opened"))).status).toBe(204);
    expect(logs.at(-1)).toMatchObject({ kind: "skipped", why: "not sampled" });
    expect(fake.calls("StartRun")).toHaveLength(0);
    const res = await deliver("pull_request", pullRequest("labeled", { label: "agent:re-review" }), { delivery: "d-9" });
    expect(res.status).toBe(202);
    expect(fake.calls("StartRun")).toHaveLength(1);
  });

  it("starts every pull request at 100%, the default", async () => {
    build({ ...ENV, PR_REVIEW_SAMPLE_PERCENT: "100" });
    for (const n of [1, 2, 3, 42, 43]) {
      expect((await deliver("pull_request", pullRequest("opened", { n }), { delivery: `d-${n}` })).status).toBe(202);
    }
    expect(fake.calls("StartRun")).toHaveLength(5);
    expect(config.samplePercent).toBe(100);
    expect(configFromEnv(ENV).samplePercent).toBe(100);
  });

  it("decides one pull request the same way on every event", async () => {
    const bucket = await sampleBucket(REPO, 42);
    // Just below the bucket: skipped, on every event of the PR.
    build({ ...ENV, PR_REVIEW_SAMPLE_PERCENT: String(bucket) });
    expect((await deliver("pull_request", pullRequest("opened"))).status).toBe(204);
    expect((await deliver("pull_request", pullRequest("ready_for_review"), { delivery: "d-2" })).status).toBe(204);
    expect(fake.calls("StartRun")).toHaveLength(0);
    // Just above it: reviewed.
    build({ ...ENV, PR_REVIEW_SAMPLE_PERCENT: String(bucket + 1) });
    expect((await deliver("pull_request", pullRequest("opened"))).status).toBe(202);
    expect((await deliver("pull_request", pullRequest("opened"))).status).toBe(202);
    expect(fake.calls("StartRun")).toHaveLength(2);
    expect(fake.runs.size).toBe(1);
  });

  it("refuses a percent that is not an integer from 0 to 100", () => {
    for (const bad of ["101", "-1", "12.5", "half"]) {
      expect(() => configFromEnv({ ...ENV, PR_REVIEW_SAMPLE_PERCENT: bad })).toThrow("PR_REVIEW_SAMPLE_PERCENT");
    }
  });
});

describe("/engine approve and /engine deny", () => {
  beforeEach(async () => {
    // Three runs waiting: the PR commented on, another PR of the same
    // repository, and the same PR number in another repository.
    await deliver("pull_request", pullRequest("opened"), { delivery: "d-1" });
    await deliver("pull_request", pullRequest("opened", { n: 43 }), { delivery: "d-2" });
    await deliver("pull_request", pullRequest("opened", { repo: OTHER_REPO }), { delivery: "d-3" });
    expect(fake.approvals.size).toBe(3);
  });

  it("decides a member's approve as the repository's end user, on a session token", async () => {
    const res = await deliver("issue_comment", comment("/engine approve", "MEMBER"), { delivery: "c-1" });
    expect(res.status).toBe(200);
    const approval = approvalOf(REPO, 42)!;
    expect(await res.json()).toEqual({ decided: [approval.id] });

    // One token, for the repository's end user, only to read and decide.
    expect(fake.calls("CreateSessionToken")).toHaveLength(1);
    expect(sent("CreateSessionToken")[0]).toEqual({
      externalId: END_USER,
      scopes: ["runs:read", "approvals:decide"],
      ttl: "60s",
    });
    const issued = fake.sessionTokens[0]!;
    expect(issued.scopes).toEqual(["runs:read", "approvals:decide"]);
    expect(issued.endUserId).toBe(fake.endUsers.get(END_USER)?.id);

    // The decision is the session token's: never the app key's.
    const decides = fake.calls("Decide");
    expect(decides).toHaveLength(1);
    expect(decides[0]?.headers.get("authorization")).toBe(`Bearer ${issued.token}`);
    expect(sent("Decide")[0]).toMatchObject({
      approvalId: approval.id,
      idempotencyKey: `gh-comment-9001-${approval.id}`,
      comment: `by @maintainer via https://github.com/${REPO}/pull/42#issuecomment-9001`,
    });
    expect(approval.decision?.decision).toBe(Decision.APPROVE);
    expect(approvalOf(REPO, 43)?.decision).toBeUndefined();
    expect(approvalOf(OTHER_REPO, 42)?.decision).toBeUndefined();
    // The run resumed.
    expect(fake.events.get(approval.runId)?.map((e) => e.type)).toEqual([
      "run.started",
      "approval.requested",
      "approval.decided",
      "run.completed",
    ]);
  });

  it("decides a deny", async () => {
    const res = await deliver("issue_comment", comment("/engine deny\nThe defect is a false positive.", "OWNER"));
    expect(res.status).toBe(200);
    expect(approvalOf(REPO, 42)?.decision?.decision).toBe(Decision.DENY);
    expect(fake.calls("Decide")[0]?.headers.get("authorization")).not.toBe(`Bearer ${KEY}`);
  });

  it("refuses anyone but the deciders without minting a token", async () => {
    for (const association of ["CONTRIBUTOR", "NONE", "COLLABORATOR"]) {
      const res = await deliver("issue_comment", comment("/engine approve", association));
      expect(res.status).toBe(204);
    }
    expect(fake.calls("CreateSessionToken")).toHaveLength(0);
    expect(fake.calls("Decide")).toHaveLength(0);
    expect(logs.filter((l) => l.kind === "decision_refused")).toHaveLength(3);
  });

  it("ignores comments that are not a command on the first line", async () => {
    for (const body of ["LGTM", "please run /engine approve", "/engine approved", "/engine merge"]) {
      expect((await deliver("issue_comment", comment(body, "MEMBER"))).status).toBe(204);
    }
    expect(fake.calls("CreateSessionToken")).toHaveLength(0);
  });

  it("answers 204 when the PR has nothing pending", async () => {
    await deliver("issue_comment", comment("/engine approve", "MEMBER"), { delivery: "c-1" });
    const res = await deliver("issue_comment", comment("/engine deny", "MEMBER", { id: 9002 }), { delivery: "c-2" });
    expect(res.status).toBe(204);
    expect(fake.calls("Decide")).toHaveLength(1);
    const none = await deliver("issue_comment", comment("/engine approve", "MEMBER", { n: 7 }));
    expect(none.status).toBe(204);
  });
});

describe("Engine webhooks", () => {
  const body = JSON.stringify({
    type: "approval.requested",
    timestamp: new Date().toISOString(),
    data: {
      run_id: "run_1",
      seq: 2,
      event_version: 1,
      workflow_id: "run_1",
      payload: { approval_id: "appr_1", status: "pending", title: "Request changes?" },
    },
  });
  const post = async (b: string) =>
    app.engineWebhook(
      new Request("https://pr-review.example/engine", {
        method: "POST",
        body: b,
        headers: await signWebhook(body, WH_SECRET, { webhookId: "whd-whe_1-run_1-2" }),
      }),
    );

  it("logs a verified delivery as one engine_event line", async () => {
    expect((await post(body)).status).toBe(204);
    expect(logs).toEqual([
      expect.objectContaining({
        kind: "engine_event",
        webhookId: "whd-whe_1-run_1-2",
        runId: "run_1",
        type: "approval.requested",
        seq: 2,
        status: "pending",
        approvalId: "appr_1",
      }),
    ]);
  });

  it("refuses a tampered delivery", async () => {
    const res = await post(body.replace("pending", "approved"));
    expect(res.status).toBe(400);
    expect(await res.text()).toBe("no_matching_signature");
    expect(logs.filter((l) => l.kind === "engine_event")).toHaveLength(0);
  });

  it("refuses every delivery, signed or not, until RELIANT_WEBHOOK_SECRETS is set", async () => {
    const { RELIANT_WEBHOOK_SECRETS: _, ...env } = ENV;
    build(env);
    expect(config.webhookSecrets).toEqual([]);
    const res = await post(body);
    expect(res.status).toBe(503);
    expect(logs.filter((l) => l.kind === "engine_event")).toHaveLength(0);
    expect(logs).toContainEqual(expect.objectContaining({ kind: "engine_webhook_refused" }));
  });
});

describe("report", () => {
  it("counts failures, latency and cost per node for each end user", async () => {
    const t0 = new Date("2026-11-01T00:00:00Z");
    const at = (minutes: number) => new Date(t0.getTime() + minutes * 60_000);
    const run = (
      id: string,
      endUser: string,
      status: RunStatus,
      opts: { start: number; tookMs?: number; outcome?: string; workflow?: string },
    ) => {
      const r = fake.addRun(id, []);
      r.workflow = opts.workflow ?? "pr-review";
      r.endUser = endUser;
      r.status = status;
      r.outcome = opts.outcome ?? "";
      r.createTime = timestampFromDate(at(opts.start));
      if (opts.tookMs !== undefined) r.completeTime = timestampFromDate(new Date(at(opts.start).getTime() + opts.tookMs));
    };
    const forge = `github:${REPO}`;
    const reliant = `github:${OTHER_REPO}`;
    run("r1", forge, RunStatus.COMPLETED, { start: 10, tookMs: 60_000, outcome: "success" });
    run("r2", forge, RunStatus.COMPLETED, { start: 20, tookMs: 120_000, outcome: "success" });
    run("r3", forge, RunStatus.COMPLETED, { start: 30, tookMs: 300_000, outcome: "failure", workflow: "pr-review@prod" });
    run("r4", forge, RunStatus.FAILED, { start: 40, tookMs: 5_000 });
    run("r5", reliant, RunStatus.COMPLETED, { start: 50, tookMs: 30_000, outcome: "success" });
    run("r6", reliant, RunStatus.RUNNING, { start: 60 });
    // Outside the report: another workflow, and a run before the window.
    run("r7", forge, RunStatus.FAILED, { start: 70, tookMs: 1_000, workflow: "triage" });
    run("r8", forge, RunStatus.FAILED, { start: -10, tookMs: 1_000 });
    fake.usageRows = [
      {
        endUser: forge,
        llmCalls: 4n,
        llmCostUsdNanos: 3_000_000_000n,
        nodeExecutions: 40n,
        nodeExecutionCostUsdNanos: 400_000_000n,
        totalCostUsdNanos: 3_400_000_000n,
      },
      {
        endUser: reliant,
        llmCalls: 1n,
        llmCostUsdNanos: 1_000_000_000n,
        nodeExecutions: 10n,
        nodeExecutionCostUsdNanos: 100_000_000n,
        totalCostUsdNanos: 1_100_000_000n,
      },
    ];

    const r = await report(new Engine({ apiKey: KEY, fetch: fake.fetch }), {
      start: t0,
      end: new Date(t0.getTime() + 14 * 24 * 3600_000),
      workflow: "pr-review",
    });
    expect(fake.calls("GetUsage")).toHaveLength(1);

    const [f, rl] = r.endUsers;
    expect(f).toMatchObject({
      endUser: forge,
      runs: 4,
      completed: 3,
      failed: 1,
      failedOutcome: 1,
      canceled: 0,
      inFlight: 0,
      failureRate: 0.5,
      p50LatencyMs: 120_000,
      p95LatencyMs: 300_000,
      llmCostUsdNanos: 3_000_000_000n,
      nodeExecutions: 40,
      totalCostUsdNanos: 3_400_000_000n,
    });
    expect(f!.llmCostPerNodeUsd).toBeCloseTo(0.075, 12);
    expect(f!.billedPerNodeUsd).toBeCloseTo(0.01, 12);
    expect(f!.totalPerNodeUsd).toBeCloseTo(0.085, 12);
    expect(rl).toMatchObject({ endUser: reliant, runs: 2, completed: 1, inFlight: 1, failureRate: 0, p50LatencyMs: 30_000 });
    expect(rl!.llmCostPerNodeUsd).toBeCloseTo(0.1, 12);
    expect(r.total).toMatchObject({
      runs: 6,
      completed: 4,
      failureRate: 0.4,
      nodeExecutions: 50,
      llmCostUsdNanos: 4_000_000_000n,
      totalCostUsdNanos: 4_500_000_000n,
    });
    expect(r.total.llmCostPerNodeUsd).toBeCloseTo(0.08, 12);

    const md = formatReport(r);
    expect(md).toContain("## pr-review: 2026-11-01 to 2026-11-15");
    expect(md).toContain(
      `| \`${forge}\` | 4 | 3 | 1 (+1 outcome) | 0 | 50.0% | 120.0s | 300.0s | $3.0000 | 40 | $0.4000 | $3.4000 | $0.075000 | $0.010000 |`,
    );
    expect(md).toContain("| **total** | 6 | 4 |");
  });

  it("pages through usage", async () => {
    fake.usageRows = Array.from({ length: 60 }, (_, i) => ({
      endUser: `github:org/repo${String(i).padStart(2, "0")}`,
      nodeExecutions: 1n,
      totalCostUsdNanos: 1_000n,
    }));
    const r = await report(new Engine({ apiKey: KEY, fetch: fake.fetch }), {
      start: new Date(0),
      end: new Date(),
      workflow: "pr-review",
    });
    expect(fake.calls("GetUsage")).toHaveLength(2);
    expect(r.endUsers).toHaveLength(60);
    expect(r.total.totalCostUsdNanos).toBe(60_000n);
  });
});

describe("setup", () => {
  it("publishes the workflow, names each repository's end user and registers the webhook endpoint, once", async () => {
    const engine = new Engine({ apiKey: KEY, fetch: fake.fetch });
    const opts = { workflowYaml: YAML, publicUrl: "https://pr-review.example/" };
    const r = await setup(engine, config, opts);

    expect(fake.versions.get("pr-review")).toHaveLength(1);
    expect(r.version).toMatchObject({ name: "pr-review", version: 1 });
    expect(r.endUsers).toEqual([`github:${REPO}`, `github:${OTHER_REPO}`]);
    expect(fake.endUsers.get(`github:${REPO}`)).toMatchObject({ displayName: REPO, metadata: { source: "github", repo: REPO } });
    expect(fake.endUsers.get(`github:${OTHER_REPO}`)?.displayName).toBe(OTHER_REPO);
    const [endpoint] = [...fake.endpoints.values()];
    expect(endpoint).toMatchObject({ url: "https://pr-review.example/engine", eventTypes: ENGINE_EVENT_TYPES });
    expect(r).toMatchObject({ endpointId: endpoint!.id, endpointUrl: "https://pr-review.example/engine" });
    expect(r.secret).toMatch(/^whsec_/);

    // Again: the endpoint is kept, and its secret is not shown again.
    const again = await setup(engine, config, opts);
    expect(fake.endpoints.size).toBe(1);
    expect(again.secret).toBeUndefined();
  });

  it("sends the workflow file as it is", async () => {
    const recorded: string[] = [];
    const engine = new Engine({
      apiKey: KEY,
      fetch: async (input, init) => {
        const req = new Request(input, init);
        if (req.url.endsWith("/PublishWorkflow")) recorded.push(await req.clone().text());
        return fake.fetch(req);
      },
    });
    await setup(engine, config, { workflowYaml: YAML, publicUrl: "https://pr-review.example" });
    expect(recorded).toHaveLength(1);
    expect(JSON.parse(recorded[0]!).bundle.workflows[0].content).toBe(YAML);
    expect(fake.calls("PublishWorkflow")[0]?.headers.get("authorization")).toBe(`Bearer ${KEY}`);
  });
});
