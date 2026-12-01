// @vitest-environment node
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { Engine } from "./engine.js";
import { EngineError } from "./errors.js";
import { isRunEvent, type RunEvent } from "./events.js";
import { DEFAULT_RUN_SCRIPT, FakeEngine, refusal } from "./test/fake-engine.js";

function setup() {
  const fake = new FakeEngine();
  const engine = new Engine({ apiKey: "rlat_app", fetch: fake.fetch, retry: { initialDelayMs: 1, maxDelayMs: 2 } });
  return { fake, engine };
}

async function collect(it: AsyncIterable<RunEvent>): Promise<RunEvent[]> {
  const out: RunEvent[] = [];
  for await (const ev of it) out.push(ev);
  return out;
}

const ALL_TYPES = DEFAULT_RUN_SCRIPT.map((e) => e.type);

describe("runs.events", () => {
  it("yields the run's events in seq order and ends after the terminal one", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a");
    const stream = engine.runs.events("run_a");
    const events = await collect(stream);
    expect(events.map((e) => e.type)).toEqual(ALL_TYPES);
    expect(events.map((e) => e.seq)).toEqual([1, 2, 3, 4, 5, 6]);
    expect(stream.lastSeq).toBe(6);
    expect(fake.connections.get("run_a")).toBe(1);
    const last = events.at(-1)!;
    expect(last).toMatchObject({ runId: "run_a", version: 1, workflowId: "run_a", payload: { outcome: "success" } });
    expect(last.occurredAt).toBeInstanceOf(Date);
  });

  it("resumes after the last seq when the server ends the stream early, and misses nothing", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a", undefined, { cuts: [{ after: 2, how: "end" }, { after: 1, how: "end" }] });
    const reconnects: number[] = [];
    const events = await collect(
      engine.runs.events("run_a", { onReconnect: ({ afterSeq }) => reconnects.push(afterSeq) }),
    );
    expect(events.map((e) => e.seq)).toEqual([1, 2, 3, 4, 5, 6]);
    expect(reconnects).toEqual([2, 3]);
    expect(fake.connections.get("run_a")).toBe(3);
  });

  it("reconnects through a dropped connection with backoff", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a", undefined, { cuts: [{ after: 3, how: "error" }], heartbeats: true });
    const errors: (string | undefined)[] = [];
    const events = await collect(
      engine.runs.events("run_a", { onReconnect: ({ error }) => errors.push(error?.code) }),
    );
    expect(events.map((e) => e.seq)).toEqual([1, 2, 3, 4, 5, 6]);
    expect(errors).toEqual(["unavailable"]);
  });

  it("starts after afterSeq", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a");
    const events = await collect(engine.runs.events("run_a", { afterSeq: 4 }));
    expect(events.map((e) => e.seq)).toEqual([5, 6]);
  });

  it("never yields an event twice, even when the server repeats one", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a");
    const log = fake.events.get("run_a")!;
    // A server that replays from too early: seq 2 arrives again after 3.
    log.splice(3, 0, log[1]!);
    const events = await collect(engine.runs.events("run_a"));
    expect(events.map((e) => e.seq)).toEqual([1, 2, 3, 4, 5, 6]);
  });

  it("treats a silent stream as dead and resumes", async () => {
    const { fake } = setup();
    fake.addRun("run_a");
    // The first connection stalls after two events, as a half-open TCP
    // connection does: nothing more ever arrives on it.
    const realFetch = fake.fetch;
    let first = true;
    const stallingFetch: typeof fetch = async (input, init) => {
      const res = await realFetch(input, init);
      if (!first || !String(input).endsWith("/StreamRunEvents")) return res;
      first = false;
      const reader = res.body!.getReader();
      let frames = 0;
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          // As a real fetch body does: an abort of the request errors it.
          init?.signal?.addEventListener("abort", () => controller.error(new DOMException("aborted", "AbortError")));
        },
        async pull(controller) {
          if (frames === 2) return new Promise<void>(() => {}); // stall forever
          const { done, value } = await reader.read();
          if (done) return controller.close();
          frames++;
          controller.enqueue(value);
        },
      });
      return new Response(body, { status: res.status, headers: res.headers });
    };
    const engine = new Engine({ apiKey: "rlat_app", fetch: stallingFetch });
    const reconnects: number[] = [];
    const events = await collect(
      engine.runs.events("run_a", { idleTimeoutMs: 50, onReconnect: ({ afterSeq }) => reconnects.push(afterSeq) }),
    );
    expect(events.map((e) => e.seq)).toEqual([1, 2, 3, 4, 5, 6]);
    expect(reconnects.length).toBe(1);
  });

  it("throws a refusal that reconnecting cannot fix", async () => {
    const { engine } = setup();
    const err = await collect(engine.runs.events("run_missing")).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(EngineError);
    expect((err as EngineError).code).toBe("not_found");
  });

  it("gives up after maxReconnects failures in a row", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a");
    fake.failNext("StreamRunEvents", new ConnectError("down", Code.Unavailable), 10);
    const err = await collect(engine.runs.events("run_a", { maxReconnects: 2 })).catch((e: unknown) => e);
    expect((err as EngineError).code).toBe("unavailable");
    expect(fake.calls("StreamRunEvents")).toHaveLength(3);
  });

  it("stops when the signal aborts, closing the connection", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a", [{ type: "run.started" }]); // no terminal event: it would run forever
    const ctrl = new AbortController();
    const seen: number[] = [];
    const err = await (async () => {
      for await (const ev of engine.runs.events("run_a", { signal: ctrl.signal, idleTimeoutMs: 20 })) {
        seen.push(ev.seq);
        ctrl.abort();
      }
    })().catch((e: unknown) => e);
    expect(seen).toEqual([1]);
    expect((err as EngineError).code).toBe("canceled");
  });

  it("closes the connection when the consumer breaks out", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a");
    for await (const ev of engine.runs.events("run_a")) {
      if (ev.seq === 2) break;
    }
    expect(fake.connections.get("run_a")).toBe(1);
  });

  it("types each known payload", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a");
    for await (const ev of engine.runs.events("run_a")) {
      if (isRunEvent(ev, "approval.requested")) {
        const id: string = ev.payload.approval_id;
        expect(id).toBe("appr_1");
      }
    }
  });
});

describe("runs", () => {
  it("starts a run with its inputs, end user, metadata and compute", async () => {
    const { fake, engine } = setup();
    const run = await engine.runs.start({
      workflow: "triage@prod",
      endUser: "cust_8812",
      inputs: { ticket: "Refund?", priority: 2, tags: ["billing"] },
      metadata: { ticket_id: "4411" },
      compute: { noMachine: true },
    });
    expect(run).toMatchObject({ workflow: "triage@prod", endUser: "cust_8812", status: "running" });
    expect(run.metadata).toEqual({ ticket_id: "4411" });
    expect(run.createdAt).toBeInstanceOf(Date);
    expect(fake.runs.get(run.id)?.metadata).toEqual({ ticket_id: "4411" });
  });

  it("returns the same run for a repeated idempotency key", async () => {
    const { engine } = setup();
    const a = await engine.runs.start({ workflow: "triage", idempotencyKey: "ticket-4411" });
    const b = await engine.runs.start({ workflow: "triage", idempotencyKey: "ticket-4411" });
    expect(b.id).toBe(a.id);
  });

  it("gets, lists and cancels", async () => {
    const { engine } = setup();
    const run = await engine.runs.start({ workflow: "triage" });
    expect((await engine.runs.get(run.id)).id).toBe(run.id);
    expect((await engine.runs.list()).runs.map((r) => r.id)).toEqual([run.id]);
    const all: string[] = [];
    for await (const r of engine.runs.listAll()) all.push(r.id);
    expect(all).toEqual([run.id]);
    expect((await engine.runs.cancel(run.id)).status).toBe("canceled");
  });

  it("does not retry a cancel", async () => {
    const { fake, engine } = setup();
    const run = await engine.runs.start({ workflow: "triage" });
    fake.failNext("CancelRun", refusal(Code.Unavailable, "down"));
    await expect(engine.runs.cancel(run.id)).rejects.toMatchObject({ code: "unavailable" });
    expect(fake.calls("CancelRun")).toHaveLength(1);
  });
});
