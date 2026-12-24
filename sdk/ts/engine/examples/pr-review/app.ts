// The PR reviewer's backend: what an Engine customer's own server does.
//
// - A GitHub pull_request delivery starts one `pr-review` run, for the end
//   user the repository is (`github:<owner>/<repo>`).
// - A maintainer's `/engine approve` or `/engine deny` comment decides the
//   approval that run waits on. The app key never decides: the backend checks
//   the commenter, then mints a short session token for the repository's end
//   user and decides with that, as a customer's UI would for its signed-in user.
// - Engine's own webhooks are verified and logged, one NDJSON line per event,
//   for the two-week report.
//
// Pure over its dependencies (fetch Request in, Response out), so the test
// drives it against an in-process Engine and server.ts is only the plumbing.

import {
  Engine,
  IdempotencyKeyReusedError,
  NotPendingError,
  WebhookVerificationError,
  isEngineError,
  verifyWebhook,
  type Decision,
  type Run,
} from "@reliantlabs/engine";
import { endUserFor, type PrReviewConfig } from "./config.js";
import { verifyGitHubSignature, webCrypto, type IssueCommentEvent, type PullRequestEvent } from "./github.js";

/** A log line: one JSON object, never a secret. */
export type LogLine = Record<string, unknown>;

export interface Deps {
  /** The app key's Engine. */
  engine: Engine;
  config: PrReviewConfig;
  /** The Engine to decide with, given an end user's session token. Default: one at config.engineUrl. */
  sessionEngine?: (token: string) => Engine;
  /** Default: an NDJSON line on stdout. */
  log?: (line: LogLine) => void;
  now?: () => Date;
}

export interface App {
  /** POST /github: GitHub's webhook deliveries. */
  github(req: Request): Promise<Response>;
  /** POST /engine: Engine's webhook deliveries. */
  engineWebhook(req: Request): Promise<Response>;
}

/** The label that asks for another review of the same head. */
export const RE_REVIEW_LABEL = "agent:re-review";

const COMMAND = /^\/engine (approve|deny)\b/;

/**
 * A pull request's sampling bucket, 0 to 99: the first 4 bytes of
 * SHA-256("<owner>/<repo>#<n>") as a big-endian uint32, mod 100. The same for
 * every event of one pull request, so it is reviewed on all of them or none.
 */
export async function sampleBucket(repo: string, n: number): Promise<number> {
  const subtle = await webCrypto();
  const digest = await subtle.digest("SHA-256", new TextEncoder().encode(`${repo}#${n}`));
  return new DataView(digest).getUint32(0) % 100;
}

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
}

export function createApp(deps: Deps): App {
  const { engine, config } = deps;
  const now = deps.now ?? (() => new Date());
  const emit = deps.log ?? ((line: LogLine) => console.log(JSON.stringify(line)));
  const log = (line: LogLine) => emit({ at: now().toISOString(), ...line });
  const sessionEngine =
    deps.sessionEngine ?? ((token: string) => new Engine({ sessionToken: token, baseUrl: config.engineUrl }));

  /** The allowlist's spelling of `fullName`, or undefined when it is not allowlisted. */
  const allowlisted = (fullName: string | undefined) =>
    config.repos.find((r) => r.toLowerCase() === (fullName ?? "").toLowerCase());

  const ignored = (delivery: string, event: string, why: string) => {
    log({ kind: "github_ignored", delivery, event, why });
    return new Response(null, { status: 204 });
  };

  async function onPullRequest(p: PullRequestEvent, delivery: string): Promise<Response> {
    const reason =
      p.action === "opened" || p.action === "ready_for_review"
        ? p.action
        : p.action === "labeled" && p.label?.name === RE_REVIEW_LABEL
          ? "re-review"
          : undefined;
    if (!reason) return ignored(delivery, "pull_request", `action ${p.action}`);
    const repo = allowlisted(p.repository?.full_name);
    if (!repo) return ignored(delivery, "pull_request", `repository ${p.repository?.full_name} is not allowlisted`);
    if (p.pull_request.draft) return ignored(delivery, "pull_request", "draft");

    const n = p.pull_request.number;
    const sha = p.pull_request.head.sha;
    // Zero sampling disables every start path, including explicit re-reviews.
    // An /engine comment can still decide runs that already exist.
    if (config.samplePercent === 0) return ignored(delivery, "pull_request", "disabled");
    // At nonzero sampling, an explicit re-review bypasses the sampling bucket.
    if (reason !== "re-review" && (await sampleBucket(repo, n)) >= config.samplePercent) {
      log({ kind: "skipped", why: "not sampled", delivery, repo, pr: n, reason });
      return new Response(null, { status: 204 });
    }
    // One review per head: GitHub redelivering the event returns the same
    // run. A re-review asks again, once per delivery.
    let idempotencyKey = `pr-review:${repo}#${n}@${sha}`;
    if (reason === "re-review") idempotencyKey += `:rereview:${delivery}`;
    try {
      const run = await engine.runs.start({
        workflow: config.workflow,
        endUser: endUserFor(repo),
        inputs: {
          repo,
          pr_number: n,
          head_sha: sha,
          reason,
          github_connection: config.githubConnectionId,
          ...(config.reviewGuidance ? { review_guidance: config.reviewGuidance } : {}),
        },
        metadata: { repo, pr: String(n), sha, reason, source: "github" },
        idempotencyKey,
      });
      log({ kind: "run_started", delivery, runId: run.id, repo, pr: n, sha, reason });
      return json(202, { runId: run.id });
    } catch (err) {
      // This head was already reviewed for another reason (opened, then
      // back to draft and ready again): the first run stands.
      if (err instanceof IdempotencyKeyReusedError) {
        log({ kind: "already_reviewed", delivery, runId: err.originalRunId, repo, pr: n, sha, reason });
        return json(200, { runId: err.originalRunId, alreadyReviewed: true });
      }
      throw err;
    }
  }

  async function onComment(p: IssueCommentEvent, delivery: string): Promise<Response> {
    if (p.action !== "created") return ignored(delivery, "issue_comment", `action ${p.action}`);
    if (!p.issue.pull_request) return ignored(delivery, "issue_comment", "not a pull request");
    const repo = allowlisted(p.repository?.full_name);
    if (!repo) return ignored(delivery, "issue_comment", `repository ${p.repository?.full_name} is not allowlisted`);
    const command = COMMAND.exec((p.comment.body ?? "").split("\n")[0]!.trim());
    if (!command) return ignored(delivery, "issue_comment", "not an /engine command");
    const decision = command[1] as Decision;
    const login = p.comment.user?.login ?? "";
    const association = (p.comment.author_association ?? "").toUpperCase();
    if (p.comment.user?.type === "Bot" || !config.deciders.includes(association)) {
      log({ kind: "decision_refused", delivery, repo, pr: p.issue.number, login, association, decision });
      return new Response(null, { status: 204 });
    }

    const n = p.issue.number;
    const endUser = endUserFor(repo);
    // The filters narrow the list on the server; the checks below hold even
    // where a server ignores one.
    const runs: Run[] = [];
    for await (const run of engine.runs.listAll({ endUser, metadata: { pr: String(n) }, status: ["running", "paused"] })) {
      if (run.endUser !== endUser || run.metadata.pr !== String(n)) continue;
      if (run.status !== "running" && run.status !== "paused" && run.status !== "pending") continue;
      runs.push(run);
    }
    if (runs.length === 0) {
      log({ kind: "nothing_pending", delivery, repo, pr: n, login, decision });
      return new Response(null, { status: 204 });
    }

    // The maintainer acts as the repository's end user, for one minute.
    const { token } = await engine.endUsers.createSessionToken(endUser, {
      scopes: ["runs:read", "approvals:decide"],
      ttlMs: 60_000,
    });
    const asRepo = sessionEngine(token);
    const decided: string[] = [];
    for (const run of runs) {
      for await (const item of asRepo.approvals.listAllPending({ runId: run.id })) {
        if (item.type !== "approval") continue;
        try {
          await asRepo.approvals.decide(item.id, {
            decision,
            comment: `by @${login} via ${p.comment.html_url}`,
            idempotencyKey: `gh-comment-${p.comment.id}-${item.id}`,
          });
          decided.push(item.id);
          log({ kind: "decided", delivery, repo, pr: n, runId: run.id, approvalId: item.id, decision, login });
        } catch (err) {
          // Decided otherwise a moment ago, expired, or its run ended.
          if (!(err instanceof NotPendingError)) throw err;
          log({ kind: "not_pending", delivery, repo, pr: n, runId: run.id, approvalId: item.id, reason: err.reason });
        }
      }
    }
    if (decided.length === 0) {
      log({ kind: "nothing_pending", delivery, repo, pr: n, login, decision });
      return new Response(null, { status: 204 });
    }
    return json(200, { decided });
  }

  return {
    async github(req) {
      const raw = await req.text();
      const event = req.headers.get("x-github-event") ?? "";
      const delivery = req.headers.get("x-github-delivery") ?? "";
      if (!(await verifyGitHubSignature(raw, req.headers.get("x-hub-signature-256"), config.githubWebhookSecret))) {
        log({ kind: "github_rejected", delivery, event, why: "signature" });
        return new Response("bad signature", { status: 401 });
      }
      let payload: unknown;
      try {
        payload = JSON.parse(raw);
      } catch {
        // The webhook must be configured with content type application/json.
        log({ kind: "github_rejected", delivery, event, why: "not JSON" });
        return new Response("expected application/json", { status: 400 });
      }
      try {
        if (event === "pull_request") return await onPullRequest(payload as PullRequestEvent, delivery);
        if (event === "issue_comment") return await onComment(payload as IssueCommentEvent, delivery);
        return ignored(delivery, event, "event");
      } catch (err) {
        if (!isEngineError(err)) throw err;
        // A 5xx makes GitHub's redelivery possible; every call above is safe to repeat.
        log({ kind: "engine_error", delivery, event, code: err.code, reason: err.reason });
        return new Response("engine unavailable", { status: 502 });
      }
    },

    async engineWebhook(req) {
      const raw = await req.text();
      // Before setup.ts has registered the endpoint there is no secret to
      // verify with: refuse every delivery (Engine retries them) rather than
      // accept one unverified.
      if (config.webhookSecrets.length === 0) {
        log({ kind: "engine_webhook_refused", why: "RELIANT_WEBHOOK_SECRETS is not set" });
        return new Response("no webhook secret configured", { status: 503 });
      }
      try {
        const { webhookId, signedAt, event } = await verifyWebhook(raw, req.headers, config.webhookSecrets, { now });
        // Delivery is at least once: the report dedupes on webhookId.
        const p = event.payload;
        log({
          kind: "engine_event",
          webhookId,
          runId: event.runId,
          type: event.type,
          seq: event.seq,
          occurredAt: event.occurredAt?.toISOString(),
          signedAt: signedAt.toISOString(),
          ...(typeof p.status === "string" ? { status: p.status } : {}),
          ...(typeof p.outcome === "string" ? { outcome: p.outcome } : {}),
          ...(typeof p.approval_id === "string" ? { approvalId: p.approval_id } : {}),
        });
        return new Response(null, { status: 204 });
      } catch (err) {
        if (!(err instanceof WebhookVerificationError)) throw err;
        log({ kind: "engine_webhook_rejected", reason: err.reason });
        return new Response(err.reason, { status: 400 });
      }
    },
  };
}
