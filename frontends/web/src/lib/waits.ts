// Copyright (c) 2026 Reliant Labs

/**
 * What the chat says about a wait: an agent parked the chat on a condition
 * (the wait_for tool) and the chat resumes when it holds or at the deadline.
 * One model, read from whichever source the page has:
 *
 *   - the stored wait (WaitService.ListWaits), the authority once it answers;
 *   - the wait_for tool call's input and result, which the transcript always
 *     has — so a server that does not serve WaitService yet (or a viewer, or
 *     a page whose ListWaits failed) still shows what the agent waits for.
 *
 * Every condition reads in plain words: "PR #5180 to merge" after "Waiting
 * for", "PR reliant-labs/reliant#5180 merged" in a list. Pure: no React, no
 * RPCs.
 */

import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import {
  GitHubChecksCondition_Conclusion,
  GitHubPullRequestCondition_ReviewState,
  GitHubPullRequestCondition_Until,
  WaitMode,
  WaitOutcome,
  WaitState,
  type Wait,
  type WaitCondition,
} from "@/gen/reliant/v1/wait_pb";

/** The tool that registers a wait. */
export const WAIT_FOR_TOOL = "wait_for";

export function isWaitForTool(name: string | undefined): boolean {
  return name === WAIT_FOR_TOOL;
}

// ---------------------------------------------------------------------------
// Conditions
// ---------------------------------------------------------------------------

export type PullRequestUntil = "merged" | "closed" | "labeled" | "review";
export type ReviewWanted = "approved" | "changes_requested" | "any";
export type ChecksWanted = "success" | "failure" | "completed";

/** One condition, whichever source it came from. */
export type WaitConditionView =
  | { kind: "pr"; repo: string; number: number; until: PullRequestUntil; label?: string; review?: ReviewWanted }
  | { kind: "push"; repo: string; ref: string }
  | { kind: "checks"; repo: string; sha?: string; pr?: number; conclusion: ChecksWanted }
  | { kind: "tag_contains"; repo: string; commit?: string; pr?: number; tag: string }
  | { kind: "release_contains"; app: string; env: string; repo?: string; commit?: string; pr?: number }
  | { kind: "time_at"; at: number }
  | { kind: "time_after"; duration: string }
  /** A kind this page does not know (a newer server): named, never dropped. */
  | { kind: "unknown"; name: string };

const PR_UNTIL: Record<GitHubPullRequestCondition_Until, PullRequestUntil | undefined> = {
  [GitHubPullRequestCondition_Until.UNSPECIFIED]: undefined,
  [GitHubPullRequestCondition_Until.MERGED]: "merged",
  [GitHubPullRequestCondition_Until.CLOSED]: "closed",
  [GitHubPullRequestCondition_Until.LABELED]: "labeled",
  [GitHubPullRequestCondition_Until.REVIEW]: "review",
};

const REVIEW: Record<GitHubPullRequestCondition_ReviewState, ReviewWanted | undefined> = {
  [GitHubPullRequestCondition_ReviewState.UNSPECIFIED]: undefined,
  [GitHubPullRequestCondition_ReviewState.APPROVED]: "approved",
  [GitHubPullRequestCondition_ReviewState.CHANGES_REQUESTED]: "changes_requested",
  [GitHubPullRequestCondition_ReviewState.ANY]: "any",
};

const CONCLUSION: Record<GitHubChecksCondition_Conclusion, ChecksWanted | undefined> = {
  [GitHubChecksCondition_Conclusion.UNSPECIFIED]: undefined,
  [GitHubChecksCondition_Conclusion.SUCCESS]: "success",
  [GitHubChecksCondition_Conclusion.FAILURE]: "failure",
  [GitHubChecksCondition_Conclusion.COMPLETED]: "completed",
};

function epochOf(ts: Timestamp | undefined): number | undefined {
  if (!ts) return undefined;
  const ms = timestampDate(ts).getTime();
  return Number.isFinite(ms) ? ms : undefined;
}

/** A stored condition (WaitService) as the view. */
export function conditionFromProto(condition: WaitCondition): WaitConditionView {
  const c = condition.kind;
  switch (c.case) {
    case "githubPullRequest":
      return {
        kind: "pr",
        repo: c.value.repository,
        number: c.value.number,
        until: PR_UNTIL[c.value.until] ?? "merged",
        label: c.value.label || undefined,
        review: REVIEW[c.value.reviewState],
      };
    case "githubPush":
      return { kind: "push", repo: c.value.repository, ref: c.value.ref };
    case "githubChecks":
      return {
        kind: "checks",
        repo: c.value.repository,
        sha: c.value.target.case === "sha" ? c.value.target.value : undefined,
        pr: c.value.target.case === "pullNumber" ? c.value.target.value : undefined,
        conclusion: CONCLUSION[c.value.conclusion] ?? "completed",
      };
    case "githubTagContains":
      return {
        kind: "tag_contains",
        repo: c.value.repository,
        commit: c.value.target.case === "commit" ? c.value.target.value : undefined,
        pr: c.value.target.case === "pullNumber" ? c.value.target.value : undefined,
        tag: c.value.tag,
      };
    case "releaseContains":
      return {
        kind: "release_contains",
        app: c.value.app,
        env: c.value.env,
        repo: c.value.repository || undefined,
        commit: c.value.target.case === "commit" ? c.value.target.value : undefined,
        pr: c.value.target.case === "pullNumber" ? c.value.target.value : undefined,
      };
    case "timeAt": {
      const at = epochOf(c.value.at);
      return at === undefined ? { kind: "unknown", name: "time.at" } : { kind: "time_at", at };
    }
    default:
      return { kind: "unknown", name: "condition" };
  }
}

const str = (v: unknown): string | undefined => (typeof v === "string" && v.trim() ? v.trim() : undefined);
const num = (v: unknown): number | undefined => {
  const n = typeof v === "number" ? v : typeof v === "string" && v.trim() ? Number(v) : NaN;
  return Number.isFinite(n) ? n : undefined;
};

function oneOf<T extends string>(v: unknown, allowed: readonly T[], fallback: T): T {
  return typeof v === "string" && (allowed as readonly string[]).includes(v) ? (v as T) : fallback;
}

/** A condition as the wait_for tool takes it (and echoes it, normalized, in its result). */
export function conditionFromToolInput(raw: unknown): WaitConditionView {
  if (!raw || typeof raw !== "object") return { kind: "unknown", name: "condition" };
  const o = raw as Record<string, unknown>;
  const kind = str(o.kind) ?? "";
  const repo = str(o.repo) ?? str(o.repository) ?? "";
  switch (kind) {
    case "github.pr":
      return {
        kind: "pr",
        repo,
        number: num(o.number) ?? 0,
        until: oneOf(o.until, ["merged", "closed", "labeled", "review"] as const, "merged"),
        label: str(o.label),
        review: o.review_state === undefined ? undefined : oneOf(o.review_state, ["approved", "changes_requested", "any"] as const, "any"),
      };
    case "github.push":
      return { kind: "push", repo, ref: str(o.ref) ?? "" };
    case "github.checks":
      return {
        kind: "checks",
        repo,
        sha: str(o.sha),
        pr: num(o.pr),
        conclusion: oneOf(o.conclusion, ["success", "failure", "completed"] as const, "completed"),
      };
    case "github.tag_contains":
      return { kind: "tag_contains", repo, commit: str(o.commit), pr: num(o.pr), tag: str(o.tag) ?? "*" };
    case "release.contains":
      return {
        kind: "release_contains",
        app: str(o.app) ?? "",
        env: str(o.env) ?? "",
        repo: repo || undefined,
        commit: str(o.commit),
        pr: num(o.pr),
      };
    case "time.at": {
      const at = str(o.at) ? Date.parse(str(o.at)!) : NaN;
      return Number.isFinite(at) ? { kind: "time_at", at } : { kind: "unknown", name: kind };
    }
    case "time.after":
      return { kind: "time_after", duration: str(o.duration) ?? "" };
    default:
      return { kind: "unknown", name: kind || "condition" };
  }
}

const shortSha = (sha: string) => sha.slice(0, 7);

function prRef(repo: string | undefined, n: number, long: boolean): string {
  return long && repo ? `PR ${repo}#${n}` : `PR #${n}`;
}

/** What a commit-or-PR target is called. */
function targetRef(repo: string | undefined, pr: number | undefined, commit: string | undefined, long: boolean): string {
  if (pr) return prRef(repo, pr, long);
  if (commit) return `commit ${shortSha(commit)}`;
  return "the commit";
}

/** "v1.*" for "refs/tags/v1.*"; "main" for "refs/heads/main". */
function refName(ref: string): { tag: boolean; branch: boolean; name: string } {
  if (ref.startsWith("refs/tags/")) return { tag: true, branch: false, name: ref.slice("refs/tags/".length) };
  if (ref.startsWith("refs/heads/")) return { tag: false, branch: true, name: ref.slice("refs/heads/".length) };
  return { tag: false, branch: false, name: ref };
}

/** "Dec 18, 9:00 AM": a moment far enough out to need its date. */
export function formatMoment(at: number): string {
  return new Date(at).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}

/**
 * The condition as what is awaited, to follow "Waiting for": "PR #5180 to
 * merge", "checks to pass on PR #12", "Dec 18, 9:00 AM".
 */
export function conditionGoal(c: WaitConditionView): string {
  switch (c.kind) {
    case "pr": {
      const pr = prRef(c.repo, c.number, false);
      switch (c.until) {
        case "merged":
          return `${pr} to merge`;
        case "closed":
          return `${pr} to close`;
        case "labeled":
          return c.label ? `${pr} to get the label ${c.label}` : `${pr} to get a label`;
        case "review":
          return c.review === "approved"
            ? `an approving review on ${pr}`
            : c.review === "changes_requested"
              ? `a review requesting changes on ${pr}`
              : `a review on ${pr}`;
      }
      return pr;
    }
    case "push": {
      const ref = refName(c.ref);
      return ref.tag ? `a tag matching ${ref.name}` : ref.branch ? `a push to ${ref.name}` : `a push to ${c.ref}`;
    }
    case "checks": {
      const on = targetRef(c.repo, c.pr, c.sha, false);
      return c.conclusion === "success"
        ? `checks to pass on ${on}`
        : c.conclusion === "failure"
          ? `checks to fail on ${on}`
          : `checks to finish on ${on}`;
    }
    case "tag_contains":
      return `a ${c.tag} tag containing ${targetRef(c.repo, c.pr, c.commit, false)}`;
    case "release_contains":
      return `${c.app || "the app"}'s ${c.env || "current"} release to contain ${targetRef(c.repo, c.pr, c.commit, false)}`;
    case "time_at":
      return formatMoment(c.at);
    case "time_after":
      return c.duration ? `${c.duration} to pass` : "a while";
    case "unknown":
      return `a condition (${c.name})`;
  }
}

/**
 * The condition as a fact that will hold, for a list: "PR
 * reliant-labs/reliant#5180 merged", "a tag matching v1.* in o/r".
 */
export function conditionLabel(c: WaitConditionView): string {
  switch (c.kind) {
    case "pr": {
      const pr = prRef(c.repo, c.number, true);
      switch (c.until) {
        case "merged":
          return `${pr} merged`;
        case "closed":
          return `${pr} closed`;
        case "labeled":
          return c.label ? `${pr} labeled ${c.label}` : `${pr} labeled`;
        case "review":
          return c.review === "approved"
            ? `${pr} approved`
            : c.review === "changes_requested"
              ? `changes requested on ${pr}`
              : `a new review on ${pr}`;
      }
      return pr;
    }
    case "push": {
      const ref = refName(c.ref);
      const where = c.repo ? ` in ${c.repo}` : "";
      return ref.tag ? `a tag matching ${ref.name} pushed${where}` : `a push to ${ref.name}${where}`;
    }
    case "checks": {
      const on = targetRef(c.repo, c.pr, c.sha, true);
      return c.conclusion === "success"
        ? `checks passed on ${on}`
        : c.conclusion === "failure"
          ? `checks failed on ${on}`
          : `checks finished on ${on}`;
    }
    case "tag_contains":
      return `a ${c.tag} tag${c.repo && !c.pr ? ` in ${c.repo}` : ""} contains ${targetRef(c.repo, c.pr, c.commit, true)}`;
    case "release_contains":
      return `${c.app || "the app"}'s ${c.env || "current"} release contains ${targetRef(c.repo, c.pr, c.commit, true)}`;
    case "time_at":
      return `${formatMoment(c.at)} reached`;
    case "time_after":
      return c.duration ? `${c.duration} passed` : "time passed";
    case "unknown":
      return `a condition this app cannot show (${c.name})`;
  }
}

// ---------------------------------------------------------------------------
// A wait
// ---------------------------------------------------------------------------

/** Where a wait is, as the UI says it. */
export type WaitPhase =
  /** The tool call is still running: no wait exists yet. */
  | "registering"
  | "open"
  /** Decided; the result is on its way into the chat. */
  | "delivering"
  | "met"
  | "timed_out"
  | "cancelled"
  | "failed";

export interface WaitView {
  /** Empty until the wait exists. */
  id: string;
  /** The wait_for call that registered it. */
  toolCallId: string;
  /** The chat message its result was delivered as; empty until then. */
  deliveredMessageId: string;
  title: string;
  mode: "any" | "all";
  conditions: WaitConditionView[];
  /** Per condition, from the stored wait only: whether it holds as last checked. */
  met?: boolean[];
  phase: WaitPhase;
  /** For "delivering": the outcome being delivered. */
  outcome?: "met" | "timed_out" | "failed";
  /** Epoch ms; undefined when unknown (the call has not answered). */
  deadline?: number;
  /** The tool input's timeout ("3d") while the deadline is not known. */
  timeout?: string;
  resumeNote: string;
  /** Why checking is impaired ("github_reconnect_needed"); empty when it works. */
  degraded: string;
  /** "agent", "user" or "chat_archived" for a cancelled wait. */
  cancelledBy: string;
  /** A failure's or a cancel's reason. */
  reason: string;
  resolvedAt?: number;
  /** True when this view comes from the stored wait (WaitService answered). */
  live: boolean;
}

const OUTCOME: Record<WaitOutcome, WaitView["outcome"]> = {
  [WaitOutcome.UNSPECIFIED]: undefined,
  [WaitOutcome.MET]: "met",
  [WaitOutcome.TIMED_OUT]: "timed_out",
  [WaitOutcome.CANCELLED]: undefined,
  [WaitOutcome.FAILED]: "failed",
};

/** The stored wait as the view. */
export function waitFromProto(wait: Wait): WaitView {
  const outcome = OUTCOME[wait.outcome];
  const phase: WaitPhase =
    wait.state === WaitState.OPEN
      ? "open"
      : wait.state === WaitState.RESOLVED
        ? "delivering"
        : wait.state === WaitState.CANCELLED || wait.outcome === WaitOutcome.CANCELLED
          ? "cancelled"
          : (outcome ?? "met");
  const met: boolean[] = wait.conditions.map(() => false);
  for (const leaf of wait.leafStatus) {
    if (leaf.index >= 0 && leaf.index < met.length) met[leaf.index] = leaf.met;
  }
  return {
    id: wait.id,
    toolCallId: wait.toolCallId,
    deliveredMessageId: wait.deliveredMessageId,
    title: wait.title,
    mode: wait.mode === WaitMode.ALL ? "all" : "any",
    conditions: wait.conditions.map(conditionFromProto),
    met,
    phase,
    outcome,
    deadline: epochOf(wait.deadline),
    resumeNote: wait.resumeNote,
    degraded: wait.degraded,
    cancelledBy: wait.cancelledBy,
    reason: wait.outcomeReason,
    resolvedAt: epochOf(wait.resolvedAt),
    live: true,
  };
}

function parseJSON(raw: unknown): Record<string, unknown> | undefined {
  if (raw && typeof raw === "object") return raw as Record<string, unknown>;
  if (typeof raw !== "string" || !raw.trim()) return undefined;
  try {
    const parsed: unknown = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? (parsed as Record<string, unknown>) : undefined;
  } catch {
    return undefined;
  }
}

/**
 * The wait as the transcript has it: the wait_for call's input, and its
 * result once the call answered (`result`: the tool result's content). The
 * result's normalized conditions win over the input's.
 */
export function waitFromToolCall(toolCallId: string, input: unknown, result: string | undefined): WaitView {
  const args = parseJSON(input) ?? {};
  const res = result === undefined ? undefined : parseJSON(result);
  const rawConditions = Array.isArray(res?.conditions)
    ? res.conditions
    : Array.isArray(args.conditions)
      ? args.conditions
      : [];
  const state = str(res?.state);
  const deadline = str(res?.deadline) ? Date.parse(str(res?.deadline)!) : NaN;
  return {
    id: str(res?.wait_id) ?? "",
    toolCallId,
    deliveredMessageId: "",
    title: str(args.title) ?? "",
    mode: args.mode === "all" ? "all" : "any",
    conditions: rawConditions.map(conditionFromToolInput),
    phase: result === undefined ? "registering" : state === "met" ? "met" : "open",
    outcome: state === "met" ? "met" : undefined,
    deadline: Number.isFinite(deadline) ? deadline : undefined,
    timeout: str(args.timeout),
    resumeNote: str(args.resume_note) ?? "",
    degraded: "",
    cancelledBy: "",
    reason: "",
    live: false,
  };
}

/**
 * "Waiting for PR #5180 to merge"; "Waiting for PR #5180 to merge or 1
 * other"; "Waiting for 3 conditions" (mode all). The title the agent chose
 * stands in when no condition can be read.
 */
export function waitHeadline(wait: Pick<WaitView, "conditions" | "mode" | "title">): string {
  const n = wait.conditions.length;
  if (n === 0) return wait.title ? `Waiting for ${wait.title}` : "Waiting";
  if (n === 1) return `Waiting for ${conditionGoal(wait.conditions[0])}`;
  if (wait.mode === "all") return `Waiting for ${n} conditions`;
  const others = n - 1;
  return `Waiting for ${conditionGoal(wait.conditions[0])} or ${others} other${others === 1 ? "" : "s"}`;
}

/**
 * Time left, coarse enough to read at a glance: "2d 4h", "23h", "4h 12m",
 * "12m", "under a minute".
 */
export function formatTimeLeft(ms: number): string {
  const minutesTotal = Math.floor(Math.max(0, ms) / 60_000);
  const days = Math.floor(minutesTotal / 1440);
  const hours = Math.floor((minutesTotal % 1440) / 60);
  const minutes = minutesTotal % 60;
  if (days > 0) return hours > 0 ? `${days}d ${hours}h` : `${days}d`;
  if (hours >= 10) return `${hours}h`;
  if (hours > 0) return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`;
  if (minutes > 0) return `${minutes}m`;
  return "under a minute";
}

/** "times out in 23h", or what is known about the deadline. */
export function deadlineLine(wait: Pick<WaitView, "deadline" | "timeout">, now: number): string {
  if (wait.deadline === undefined) return wait.timeout ? `times out after ${wait.timeout}` : "";
  const left = wait.deadline - now;
  return left > 0 ? `times out in ${formatTimeLeft(left)}` : "deadline reached, checking once more";
}

/** What a degraded wait asks of the person: "Reconnect GitHub to keep checking". */
export function degradedCopy(degraded: string): string {
  if (!degraded) return "";
  if (degraded.startsWith("github_")) return "Reconnect GitHub to keep checking";
  return `Checking is paused: ${degraded.replace(/_/g, " ")}`;
}

/** Whether the degraded state is one a GitHub reconnect clears. */
export function degradedNeedsGitHub(degraded: string): boolean {
  return degraded.startsWith("github_");
}

/** "Cancelled by you" / "by the agent" / "when the chat was archived". */
export function cancelledByLine(cancelledBy: string): string {
  switch (cancelledBy) {
    case "user":
      return "Cancelled by you";
    case "agent":
      return "Cancelled by the agent";
    case "chat_archived":
      return "Cancelled when the chat was archived";
    default:
      return "Cancelled";
  }
}

// ---------------------------------------------------------------------------
// The result message (AgentMessageKind.WAIT_RESULT)
// ---------------------------------------------------------------------------

export type WaitResultStatus = "met" | "timed_out" | "failed" | "cancelled" | "unknown";

/**
 * A WAIT_RESULT message's outcome, from its visible body when no stored wait
 * says (the server writes "Wait resolved: …", "Wait timed out after …",
 * "Wait failed: …").
 */
export function waitResultStatusFromBody(body: string): WaitResultStatus {
  const first = body.trimStart().toLowerCase();
  if (first.startsWith("wait resolved") || first.startsWith("wait met")) return "met";
  if (first.startsWith("wait timed out")) return "timed_out";
  if (first.startsWith("wait failed")) return "failed";
  if (first.startsWith("wait cancelled") || first.startsWith("wait canceled")) return "cancelled";
  return "unknown";
}

/** The note the agent left itself, from the body's "Your note:" line. */
export function resumeNoteFromBody(body: string): string {
  const match = /^\s*your note:\s*(.+)$/im.exec(body);
  return match ? match[1].trim() : "";
}

/** The body's first line, without the "Wait resolved:" lead the notice already says. */
export function waitResultSummary(body: string): string {
  const first = body.trim().split("\n")[0] ?? "";
  return first.replace(/^wait (resolved|met|timed out|failed|cancelled|canceled)\s*:?\s*/i, "").trim();
}
