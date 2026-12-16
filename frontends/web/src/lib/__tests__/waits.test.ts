/**
 * The wait model's words: every condition in plain language, the countdown,
 * and a result message's outcome read from its body.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import {
  GitHubPullRequestCondition_Until,
  WaitConditionSchema,
  WaitMode,
  WaitOutcome,
  WaitSchema,
  WaitState,
} from "@/gen/reliant/v1/wait_pb";

import {
  conditionFromToolInput,
  conditionGoal,
  conditionLabel,
  deadlineLine,
  degradedCopy,
  formatTimeLeft,
  resumeNoteFromBody,
  waitFromProto,
  waitFromToolCall,
  waitHeadline,
  waitResultStatusFromBody,
  waitResultSummary,
} from "../waits";

const HOUR = 3_600_000;
const MINUTE = 60_000;

describe("formatTimeLeft", () => {
  it("is coarse: days and hours, whole hours past ten, minutes under an hour", () => {
    expect(formatTimeLeft(2 * 24 * HOUR + 4 * HOUR + 12 * MINUTE)).toBe("2d 4h");
    expect(formatTimeLeft(3 * 24 * HOUR)).toBe("3d");
    expect(formatTimeLeft(23 * HOUR + 40 * MINUTE)).toBe("23h");
    expect(formatTimeLeft(4 * HOUR + 12 * MINUTE)).toBe("4h 12m");
    expect(formatTimeLeft(2 * HOUR)).toBe("2h");
    expect(formatTimeLeft(12 * MINUTE + 30_000)).toBe("12m");
    expect(formatTimeLeft(20_000)).toBe("under a minute");
    expect(formatTimeLeft(-5)).toBe("under a minute");
  });

  it("says when the deadline is unknown or past", () => {
    const now = 1_000_000;
    expect(deadlineLine({ deadline: now + 23 * HOUR, timeout: "1d" }, now)).toBe("times out in 23h");
    expect(deadlineLine({ deadline: undefined, timeout: "3d" }, now)).toBe("times out after 3d");
    expect(deadlineLine({ deadline: now - 1 }, now)).toBe("deadline reached, checking once more");
  });
});

describe("conditions in plain words", () => {
  it("reads every tool kind", () => {
    const pr = conditionFromToolInput({ kind: "github.pr", repo: "reliant-labs/reliant", number: 5180, until: "merged" });
    expect(conditionGoal(pr)).toBe("PR #5180 to merge");
    expect(conditionLabel(pr)).toBe("PR reliant-labs/reliant#5180 merged");

    const label = conditionFromToolInput({ kind: "github.pr", repo: "o/r", number: 2, until: "labeled", label: "release:asap" });
    expect(conditionGoal(label)).toBe("PR #2 to get the label release:asap");

    const review = conditionFromToolInput({ kind: "github.pr", repo: "o/r", number: 3, until: "review", review_state: "approved" });
    expect(conditionGoal(review)).toBe("an approving review on PR #3");

    const tag = conditionFromToolInput({ kind: "github.push", repo: "o/r", ref: "refs/tags/v1.*" });
    expect(conditionGoal(tag)).toBe("a tag matching v1.*");
    expect(conditionLabel(tag)).toBe("a tag matching v1.* pushed in o/r");

    const checks = conditionFromToolInput({ kind: "github.checks", repo: "o/r", sha: "abcdef0123456", conclusion: "success" });
    expect(conditionGoal(checks)).toBe("checks to pass on commit abcdef0");

    const contains = conditionFromToolInput({ kind: "github.tag_contains", repo: "o/r", pr: 9, tag: "v*" });
    expect(conditionGoal(contains)).toBe("a v* tag containing PR #9");

    const after = conditionFromToolInput({ kind: "time.after", duration: "6h" });
    expect(conditionGoal(after)).toBe("6h to pass");
  });

  it("names a kind it does not know instead of dropping it", () => {
    const c = conditionFromToolInput({ kind: "k8s.object", name: "web" });
    expect(c).toEqual({ kind: "unknown", name: "k8s.object" });
    expect(conditionLabel(c)).toContain("k8s.object");
  });

  it("headlines one condition, any-of several, and all-of several", () => {
    const pr = conditionFromToolInput({ kind: "github.pr", repo: "o/r", number: 5180, until: "merged" });
    const time = conditionFromToolInput({ kind: "time.after", duration: "6h" });
    expect(waitHeadline({ conditions: [pr], mode: "any", title: "" })).toBe("Waiting for PR #5180 to merge");
    expect(waitHeadline({ conditions: [pr, time], mode: "any", title: "" })).toBe(
      "Waiting for PR #5180 to merge or 1 other",
    );
    expect(waitHeadline({ conditions: [pr, time], mode: "all", title: "" })).toBe("Waiting for 2 conditions");
  });
});

describe("waitFromToolCall", () => {
  const input = JSON.stringify({
    conditions: [{ kind: "github.pr", repo: "o/r", number: 7, until: "merged" }],
    timeout: "3d",
    resume_note: "Rebase #8.",
  });

  it("is registering until the call answers, then open with the result's deadline", () => {
    expect(waitFromToolCall("tc", input, undefined).phase).toBe("registering");
    const open = waitFromToolCall(
      "tc",
      input,
      JSON.stringify({ wait_id: "w_1", state: "open", deadline: "2026-12-19T09:00:00Z" }),
    );
    expect(open).toMatchObject({ id: "w_1", phase: "open", timeout: "3d", resumeNote: "Rebase #8.", live: false });
    expect(open.deadline).toBe(Date.parse("2026-12-19T09:00:00Z"));
  });

  it("reads an already-met registration as met", () => {
    expect(waitFromToolCall("tc", input, JSON.stringify({ state: "met" })).phase).toBe("met");
  });

  it("survives unreadable input and result", () => {
    const view = waitFromToolCall("tc", "{not json", "also not json");
    expect(view.conditions).toEqual([]);
    expect(waitHeadline(view)).toBe("Waiting");
  });
});

describe("waitFromProto", () => {
  it("maps state and outcome to a phase, and per-condition ticks", () => {
    const base = {
      id: "w_1",
      mode: WaitMode.ALL,
      deadline: timestampFromMs(Date.parse("2026-12-19T09:00:00Z")),
      conditions: [
        create(WaitConditionSchema, {
          kind: { case: "githubPullRequest", value: { repository: "o/r", number: 1, until: GitHubPullRequestCondition_Until.MERGED } },
        }),
        create(WaitConditionSchema, { kind: { case: "timeAt", value: { at: timestampFromMs(0) } } }),
      ],
      leafStatus: [{ index: 1, met: true }],
    };
    const open = waitFromProto(create(WaitSchema, { ...base, state: WaitState.OPEN }));
    expect(open).toMatchObject({ phase: "open", mode: "all", met: [false, true], live: true });
    expect(waitFromProto(create(WaitSchema, { ...base, state: WaitState.RESOLVED, outcome: WaitOutcome.MET })).phase).toBe(
      "delivering",
    );
    expect(
      waitFromProto(create(WaitSchema, { ...base, state: WaitState.DELIVERED, outcome: WaitOutcome.TIMED_OUT })).phase,
    ).toBe("timed_out");
    expect(waitFromProto(create(WaitSchema, { ...base, state: WaitState.CANCELLED })).phase).toBe("cancelled");
  });
});

describe("degraded copy", () => {
  it("asks for a GitHub reconnect when GitHub access lapsed", () => {
    expect(degradedCopy("github_reconnect_needed")).toBe("Reconnect GitHub to keep checking");
    expect(degradedCopy("github_not_connected")).toBe("Reconnect GitHub to keep checking");
    expect(degradedCopy("control_plane_unreachable")).toBe("Checking is paused: control plane unreachable");
    expect(degradedCopy("")).toBe("");
  });
});

describe("result bodies", () => {
  const met = [
    "Wait resolved: PR reliant-labs/reliant#1234 merged (merge commit 3f9c2ab, 2026-12-17 10:02Z) — waited 1d 3h.",
    "Condition (any): github.pr #1234 merged · time.at 2026-12-19 09:00Z",
    "Your note: Rebase #1240 onto main and re-run the migration test.",
  ].join("\n");

  it("reads the outcome, the summary and the note", () => {
    expect(waitResultStatusFromBody(met)).toBe("met");
    expect(waitResultSummary(met)).toBe(
      "PR reliant-labs/reliant#1234 merged (merge commit 3f9c2ab, 2026-12-17 10:02Z) — waited 1d 3h.",
    );
    expect(resumeNoteFromBody(met)).toBe("Rebase #1240 onto main and re-run the migration test.");
    expect(waitResultStatusFromBody("Wait timed out after 3d: PR #1234 still open")).toBe("timed_out");
    expect(waitResultStatusFromBody("Wait failed: repository deleted")).toBe("failed");
    expect(waitResultStatusFromBody("Something new")).toBe("unknown");
  });
});
