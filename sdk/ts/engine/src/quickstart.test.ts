// @vitest-environment node
//
// The quickstart (docs/sdk/engine.mdx), run: each of its snippets is a file in
// examples/quickstart/, executed here exactly as a user runs it (the global
// fetch is an in-process Engine server, the key comes from the environment),
// and the page must quote each file verbatim. A snippet that stops working, or
// a page that drifts from the files, fails this test.

import { readFileSync, readdirSync } from "node:fs";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { signWebhook } from "./webhooks.js";
import { FakeEngine, type ScriptedEvent } from "./test/fake-engine.js";

const EXAMPLES = new URL("../examples/quickstart/", import.meta.url);
const DOC = new URL("../../../../docs/sdk/engine.mdx", import.meta.url);
const KEY = "rlat_quickstart_app_key";

const TRIAGE_RUN: ScriptedEvent[] = [
  { type: "run.started", payload: { workflow_name: "triage", status: "started" } },
  { type: "node.started", payload: { node_id: "ticket", node_type: "save_message", status: "running" } },
  { type: "node.completed", payload: { node_id: "ticket", node_type: "save_message", status: "completed" } },
  { type: "node.started", payload: { node_id: "draft", node_type: "call_llm", status: "running" } },
  { type: "message.completed", payload: { message_id: "msg_1", role: "assistant", node_id: "draft" } },
  { type: "node.completed", payload: { node_id: "draft", node_type: "call_llm", status: "completed" } },
  { type: "node.started", payload: { node_id: "approve", node_type: "approval", status: "running" } },
  {
    type: "approval.requested",
    payload: {
      approval_id: "appr_1",
      approval_type: "approval",
      title: "Send this reply to the customer?",
      status: "pending",
      thread_id: "thr_1",
    },
    // The run waits here until the end user decides (approve.ts).
    waits: true,
  },
  // The fake writes approval.decided here, once approve.ts has decided.
  { type: "node.completed", payload: { node_id: "approve", node_type: "approval", status: "completed" } },
  { type: "node.started", payload: { node_id: "approved", node_type: "save_message", status: "running" } },
  { type: "node.completed", payload: { node_id: "approved", node_type: "save_message", status: "completed" } },
  { type: "run.completed", payload: { workflow_name: "triage", status: "completed", outcome: "success" } },
];
/** What the run's log holds once it is decided. */
const TRIAGE_LOG = [
  ...TRIAGE_RUN.slice(0, 8).map((e) => e.type),
  "approval.decided",
  ...TRIAGE_RUN.slice(8).map((e) => e.type),
];

let fake: FakeEngine;
let log: string[];

beforeAll(() => {
  fake = new FakeEngine();
  fake.runScript = TRIAGE_RUN;
  // The quickstart's stream drops once mid-run: run.ts must resume through it.
  fake.defaultStreamScript = { cuts: [{ after: 3, how: "error" }], heartbeats: true };
  vi.stubGlobal("fetch", fake.fetch);
  vi.stubEnv("RELIANT_ENGINE_KEY", KEY);
  log = [];
  vi.spyOn(console, "log").mockImplementation((...args: unknown[]) => {
    log.push(args.map((a) => (typeof a === "string" ? a : JSON.stringify(a))).join(" "));
  });
});

afterAll(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

describe("the quickstart", () => {
  it("2. publishes the workflow", async () => {
    await import("../examples/quickstart/publish.js");
    expect(log).toEqual(["published triage@v1"]);
    const sent = fake.versions.get("triage");
    expect(sent).toHaveLength(1);
    expect(fake.calls("PublishWorkflow")[0]?.headers.get("authorization")).toBe(`Bearer ${KEY}`);
  });

  it("3. starts a run for an end user and streams its events through a dropped connection, and 4. the end user approves it", async () => {
    log.length = 0;
    // run.ts follows the run to its end, so it is still streaming, the run
    // waiting on the approval, when the end user approves (step 4).
    const ran = import("../examples/quickstart/run.js");
    await vi.waitFor(() => expect(fake.approvals.get("appr_1")).toBeDefined());
    const [run] = [...fake.runs.values()];
    expect(run).toMatchObject({ workflow: "triage", endUser: "cust_8812" });
    await vi.waitFor(() => expect(log).toContain("8 approval.requested"), { timeout: 5_000 });

    const { approveReply } = await import("../examples/quickstart/approve.js");
    await approveReply("cust_8812", run!.id);
    await ran;
    const approved = "approve: Send this reply to the customer?";
    expect(log.filter((l) => l === approved)).toHaveLength(1);
    expect(log.filter((l) => l !== approved)).toEqual([
      ...TRIAGE_LOG.map((type, i) => `${i + 1} ${type}`),
      "outcome: success",
    ]);
    expect(fake.calls("StreamRunEvents")).toHaveLength(2);
    expect(fake.calls("StartRun")[0]?.headers.get("authorization")).toBe(`Bearer ${KEY}`);

    // The decision was the end user's, on a session token bound to them.
    const issued = fake.sessionTokens.at(-1)!;
    expect(issued.scopes).toEqual(["runs:read", "approvals:decide"]);
    expect(issued.endUserId).toBe(fake.endUsers.get("cust_8812")?.id);
    expect(fake.calls("Decide").at(-1)?.headers.get("authorization")).toBe(`Bearer ${issued.token}`);
    expect(fake.approvals.get("appr_1")?.decision).toMatchObject({ comment: "Reviewed in the support inbox" });
  });

  it("5. mints a session token on the backend, and the browser follows the run with it", async () => {
    const { sessionTokenFor } = await import("../examples/quickstart/session-token.js");
    const { followRun } = await import("../examples/quickstart/follow-run.js");
    const [run] = [...fake.runs.values()];
    const types: string[] = [];
    let minted = 0;
    await followRun(
      run!.id,
      async () => {
        minted++;
        return sessionTokenFor("cust_8812");
      },
      (event) => types.push(event.type),
    );
    expect(types).toEqual(TRIAGE_LOG);
    const issued = fake.sessionTokens.at(-1)!;
    expect(issued.scopes).toEqual(["runs:read"]);
    expect(issued.endUserId).toBe(fake.endUsers.get("cust_8812")?.id);
    // The stream ran on the session token, never on the app key.
    const stream = fake.calls("StreamRunEvents").at(-1)!;
    expect(stream.headers.get("authorization")).toBe(`Bearer ${issued.token}`);
    expect(minted).toBeGreaterThan(0);
  });

  it("6. registers a webhook endpoint, and the handler verifies a delivery", async () => {
    log.length = 0;
    await import("../examples/quickstart/webhook-endpoint.js");
    const [endpoint] = [...fake.endpoints.values()];
    expect(endpoint?.url).toBe("https://acme.example/hooks/reliant");
    const secret = /RELIANT_WEBHOOK_SECRET=(\S+)$/.exec(log[0] ?? "")?.[1];
    expect(secret).toMatch(/^whsec_/);
    vi.stubEnv("RELIANT_WEBHOOK_SECRET", secret!);

    const { POST } = await import("../examples/quickstart/webhook.js");
    const body = JSON.stringify({
      type: "run.completed",
      timestamp: new Date().toISOString(),
      data: { run_id: "run_1", seq: 7, event_version: 1, workflow_id: "run_1", payload: { outcome: "success" } },
    });
    const headers = await signWebhook(body, secret!, { webhookId: "whd-whe_1-run_1-7" });
    const deliver = (b: string) =>
      POST(new Request("https://acme.example/hooks/reliant", { method: "POST", body: b, headers }));

    log.length = 0;
    expect((await deliver(body)).status).toBe(204);
    expect(log).toEqual([`whd-whe_1-run_1-7: run run_1 run.completed {"outcome":"success"}`]);
    const forged = await deliver(body.replace("success", "failure"));
    expect(forged.status).toBe(400);
    expect(await forged.text()).toBe("no_matching_signature");
  });
});

describe("docs/sdk/engine.mdx", () => {
  // Every fenced block titled with a file name: ```ts run.ts
  const fences = new Map<string, string>();
  const doc = readFileSync(DOC, "utf8");
  for (const m of doc.matchAll(/^```(\w+) ([\w.-]+)\n([\s\S]*?)^```$/gm)) fences.set(m[2]!, m[3]!);

  for (const file of readdirSync(EXAMPLES)) {
    it(`quotes examples/quickstart/${file} verbatim`, () => {
      expect(fences.get(file), `docs/sdk/engine.mdx has no block titled ${file}`).toBeDefined();
      expect(fences.get(file)).toBe(readFileSync(new URL(file, EXAMPLES), "utf8"));
    });
  }

  it("quotes no file that is not an example", () => {
    expect([...fences.keys()].sort()).toEqual(readdirSync(EXAMPLES).sort());
  });
});
