// @vitest-environment node
// engine.approvals against the fake's EngineApprovalService, gated as the
// server gates it (D4): the app key lists, only an end user's session token
// decides or answers, and only its own end user's items.
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { Engine } from "./engine.js";
import { EndUserSessionRequiredError, IdempotencyKeyReusedError, NotPendingError, type EngineError } from "./errors.js";
import type { RunEvent } from "./events.js";
import { FakeEngine, type ScriptedEvent } from "./test/fake-engine.js";

const WAITS_FOR_APPROVAL: ScriptedEvent[] = [
  { type: "run.started", payload: { workflow_name: "triage", status: "started" } },
  {
    type: "approval.requested",
    payload: { approval_id: "appr_1", approval_type: "approval", title: "Send this reply?", status: "pending", thread_id: "thr_1" },
    waits: true,
  },
  { type: "run.completed", payload: { workflow_name: "triage", status: "completed", outcome: "success" } },
];

const WAITS_FOR_ANSWER: ScriptedEvent[] = [
  { type: "run.started", payload: { workflow_name: "triage", status: "started" } },
  {
    type: "question.asked",
    payload: {
      question_id: "q_1",
      status: "pending",
      thread_id: "thr_1",
      node_id: "ask",
      details: { type: "ask_user", questions: [{ question: "Which order?", options: ["#4411", "#4412"] }] },
    },
    waits: true,
  },
  { type: "run.completed", payload: { workflow_name: "triage", status: "completed", outcome: "success" } },
];

/** An app-key client, and a run for end user `cust_1` waiting on `script`. */
async function setup(script: ScriptedEvent[] = WAITS_FOR_APPROVAL) {
  const fake = new FakeEngine();
  fake.runScript = script;
  const app = new Engine({ apiKey: "rlat_app", fetch: fake.fetch });
  const run = await app.runs.start({ workflow: "triage", endUser: "cust_1" });
  return { fake, app, run };
}

/** A client acting as one end user, through a session token the app key minted. */
async function asEndUser(fake: FakeEngine, app: Engine, endUser: string, scopes = ["runs:read", "approvals:decide"]) {
  const { token } = await app.endUsers.createSessionToken(endUser, {
    scopes: scopes as ("runs:read" | "approvals:decide" | "questions:answer")[],
  });
  return new Engine({ sessionToken: token, fetch: fake.fetch });
}

describe("approvals", () => {
  it("lists what runs wait on, with the app key and with the end user's session token", async () => {
    const { fake, app, run } = await setup();
    const { items, nextPageToken } = await app.approvals.listPending();
    expect(nextPageToken).toBe("");
    expect(items).toEqual([
      expect.objectContaining({
        type: "approval",
        id: "appr_1",
        runId: run.id,
        endUser: "cust_1",
        title: "Send this reply?",
        kind: "workflow_step",
        decider: "end_user",
      }),
    ]);
    expect(items[0]!.createdAt).toBeInstanceOf(Date);
    expect((await app.approvals.listPending({ endUser: "cust_2" })).items).toEqual([]);
    expect((await app.approvals.listPending({ runId: run.id })).items).toHaveLength(1);

    const user = await asEndUser(fake, app, "cust_1");
    expect((await user.approvals.listPending()).items.map((i) => i.id)).toEqual(["appr_1"]);
    // Another end user's token sees none of it, whatever it filters by.
    const other = await asEndUser(fake, app, "cust_2");
    expect((await other.approvals.listPending({ endUser: "cust_1" })).items).toEqual([]);
  });

  it("refuses the app key's decision: only an end user's session token decides", async () => {
    const { fake, app } = await setup();
    const err = await app.approvals.decide("appr_1", { decision: "approve" }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(EndUserSessionRequiredError);
    expect(err).toMatchObject({ code: "permission_denied", reason: "end_user_session_required" });
    // A refusal no retry can fix: one call.
    expect(fake.calls("Decide")).toHaveLength(1);
    expect(fake.approvals.get("appr_1")?.decision).toBeUndefined();
  });

  it("decides as the end user, resumes the run, and replays an identical retry", async () => {
    const { fake, app, run } = await setup();
    const user = await asEndUser(fake, app, "cust_1");

    // The run's stream waits on the approval, open, until it is decided.
    const types: string[] = [];
    const followed = (async () => {
      for await (const ev of user.runs.events(run.id)) types.push((ev as RunEvent).type);
    })();
    await expect.poll(() => types).toEqual(["run.started", "approval.requested"]);

    const decided = await user.approvals.decide("appr_1", {
      decision: "approve",
      comment: "Looks right",
      idempotencyKey: "decide-appr_1",
    });
    expect(decided).toMatchObject({ approvalId: "appr_1", decision: "approve", comment: "Looks right", replayed: false });
    expect(decided.decidedAt).toBeInstanceOf(Date);
    await followed;
    expect(types).toEqual(["run.started", "approval.requested", "approval.decided", "run.completed"]);
    expect((await app.approvals.listPending()).items).toEqual([]);

    // The same decision again changes nothing and says so.
    const again = await user.approvals.decide("appr_1", {
      decision: "approve",
      comment: "Looks right",
      idempotencyKey: "decide-appr_1",
    });
    expect(again).toMatchObject({ decision: "approve", replayed: true, decidedAt: decided.decidedAt });

    // A different one is refused: the approval is no longer pending.
    const denied = await user.approvals.decide("appr_1", { decision: "deny" }).catch((e: unknown) => e);
    expect(denied).toBeInstanceOf(NotPendingError);
    expect(denied).toMatchObject({ code: "failed_precondition", reason: "approval_not_pending" });
    // So is the same key with a different request.
    const reused = await user.approvals
      .decide("appr_1", { decision: "deny", idempotencyKey: "decide-appr_1" })
      .catch((e: unknown) => e);
    expect(reused).toBeInstanceOf(IdempotencyKeyReusedError);
    expect((reused as EngineError).code).toBe("already_exists");
  });

  it("does not disclose another end user's approval: not_found", async () => {
    const { fake, app } = await setup();
    const other = await asEndUser(fake, app, "cust_2");
    await expect(other.approvals.decide("appr_1", { decision: "approve" })).rejects.toMatchObject({ code: "not_found" });
    expect(fake.approvals.get("appr_1")?.decision).toBeUndefined();
  });

  it("needs approvals:decide on the session token", async () => {
    const { fake, app } = await setup();
    const reader = await asEndUser(fake, app, "cust_1", ["runs:read"]);
    await expect(reader.approvals.decide("appr_1", { decision: "approve" })).rejects.toMatchObject({
      code: "permission_denied",
      reason: "scope_missing",
    });
  });

  it("retries a decision through a dropped connection: it is idempotent", async () => {
    const { fake, app } = await setup();
    const { token } = await app.endUsers.createSessionToken("cust_1", { scopes: ["approvals:decide"] });
    const user = new Engine({ sessionToken: token, fetch: fake.fetch, retry: { initialDelayMs: 1 } });
    fake.failNext("Decide", new ConnectError("connection reset", Code.Unavailable));
    const d = await user.approvals.decide("appr_1", { decision: "deny", comment: "Wrong order" });
    expect(d).toMatchObject({ decision: "deny", comment: "Wrong order", replayed: false });
    expect(fake.calls("Decide")).toHaveLength(2);
  });
});

describe("answer", () => {
  it("answers a question as the end user, and refuses the app key", async () => {
    const { fake, app, run } = await setup(WAITS_FOR_ANSWER);
    const [item] = (await app.approvals.listPending()).items;
    expect(item).toMatchObject({ type: "question", id: "q_1", runId: run.id, nodeId: "ask", async: false });
    expect(item?.type === "question" && item.details).toMatchObject({ type: "ask_user" });

    const response = { answers: [{ question: "Which order?", selected: ["#4411"] }] };
    await expect(app.approvals.answer("q_1", { response })).rejects.toBeInstanceOf(EndUserSessionRequiredError);

    const user = await asEndUser(fake, app, "cust_1", ["questions:answer"]);
    const answered = await user.approvals.answer("q_1", { response });
    expect(answered).toMatchObject({ questionId: "q_1", replayed: false });
    expect(answered.answeredAt).toBeInstanceOf(Date);
    expect((await user.approvals.answer("q_1", { response })).replayed).toBe(true);
    await expect(user.approvals.answer("q_1", { response: { reply: "the other one" } })).rejects.toMatchObject({
      reason: "question_not_pending",
    });
    expect(fake.events.get(run.id)!.map((e) => e.type)).toEqual([
      "run.started",
      "question.asked",
      "question.answered",
      "run.completed",
    ]);
  });
});
