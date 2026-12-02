// @vitest-environment node
import { BinaryWriter } from "@bufbuild/protobuf/wire";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { Engine } from "./engine.js";
import {
  EngineError,
  EngineNotEnabledError,
  IdempotencyKeyReusedError,
  RateLimitedError,
  isEngineError,
} from "./errors.js";
import { backoffMs, isTransient, resolveRetry } from "./retry.js";
import { FakeEngine, refusal } from "./test/fake-engine.js";

function setup(retry?: Parameters<typeof resolveRetry>[0]) {
  const fake = new FakeEngine();
  const engine = new Engine({ apiKey: "rlat_app", fetch: fake.fetch, retry: retry ?? { initialDelayMs: 1, maxDelayMs: 2 } });
  return { fake, engine };
}

// google.rpc.RetryInfo { retry_delay: Duration { seconds, nanos } }.
function retryInfo(seconds: number, nanos: number): Uint8Array {
  const duration = new BinaryWriter().uint32((1 << 3) | 0).int64(seconds).uint32((2 << 3) | 0).int32(nanos).finish();
  return new BinaryWriter().uint32((1 << 3) | 2).bytes(duration).finish();
}

describe("error mapping", () => {
  it("carries the code, the reason and the metadata over the wire", async () => {
    const { fake, engine } = setup(false);
    fake.failNext("StartRun", refusal(Code.PermissionDenied, "engine_not_enabled"));
    const err = await engine.runs.start({ workflow: "triage" }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(EngineNotEnabledError);
    expect(err).toBeInstanceOf(EngineError);
    expect(err).toMatchObject({ code: "permission_denied", reason: "engine_not_enabled" });
    expect(isEngineError(err, "engine_not_enabled")).toBe(true);
    expect(isEngineError(err, "rate_limited")).toBe(false);
  });

  it("names the original run of a reused idempotency key", async () => {
    const { engine } = setup();
    const first = await engine.runs.start({ workflow: "triage", idempotencyKey: "k1" });
    const err = await engine.runs
      .start({ workflow: "other", idempotencyKey: "k1" })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(IdempotencyKeyReusedError);
    expect(err).toMatchObject({ code: "already_exists", reason: "idempotency_key_reused", originalRunId: first.id });
  });

  it("reads rate_limited's wait from Retry-After, over the wire", async () => {
    const { fake, engine } = setup(false);
    fake.failNext("StartRun", refusal(Code.ResourceExhausted, "rate_limited", { "Retry-After": "7" }));
    const err = await engine.runs.start({ workflow: "triage" }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(RateLimitedError);
    expect((err as RateLimitedError).retryAfterMs).toBe(7000);
  });

  it("reads rate_limited's wait from a RetryInfo detail when there is no header", () => {
    const ce = new ConnectError("slow down", Code.ResourceExhausted);
    ce.metadata.set("x-forge-error-reason", "rate_limited");
    ce.details.push({ type: "google.rpc.RetryInfo", value: retryInfo(2, 500_000_000) });
    const err = EngineError.from(ce);
    expect(err).toBeInstanceOf(RateLimitedError);
    expect((err as RateLimitedError).retryAfterMs).toBe(2500);
  });

  it("keeps an unknown reason, and maps a non-Connect failure", () => {
    const ce = new ConnectError("no", Code.FailedPrecondition);
    ce.metadata.set("x-forge-error-reason", "some_future_reason");
    expect(EngineError.from(ce)).toMatchObject({ code: "failed_precondition", reason: "some_future_reason" });
    expect(EngineError.from(new TypeError("fetch failed"))).toMatchObject({ code: "unknown", reason: undefined });
  });

  it("classifies what is worth retrying", () => {
    const err = (code: Code, reason?: string) => {
      const ce = new ConnectError("x", code);
      if (reason) ce.metadata.set("x-forge-error-reason", reason);
      return EngineError.from(ce);
    };
    expect(isTransient(err(Code.Unavailable))).toBe(true);
    expect(isTransient(err(Code.Unknown))).toBe(true);
    expect(isTransient(err(Code.Aborted, "idempotency_key_in_flight"))).toBe(true);
    expect(isTransient(err(Code.ResourceExhausted, "rate_limited"))).toBe(true);
    expect(isTransient(err(Code.ResourceExhausted, "org_spend_cap_reached"))).toBe(false);
    expect(isTransient(err(Code.InvalidArgument))).toBe(false);
    expect(isTransient(err(Code.PermissionDenied, "engine_not_enabled"))).toBe(false);
    expect(isTransient(err(Code.Internal))).toBe(false);
  });

  it("waits what the server asked, and refuses to wait longer than the policy allows", () => {
    const policy = resolveRetry({ maxRetryAfterMs: 10_000 });
    if (policy === false) throw new Error("unreachable");
    const limited = (secs: string) => {
      const ce = new ConnectError("x", Code.ResourceExhausted);
      ce.metadata.set("x-forge-error-reason", "rate_limited");
      ce.metadata.set("retry-after", secs);
      return EngineError.from(ce);
    };
    expect(backoffMs(policy, 1, limited("3"))).toBe(3000);
    expect(backoffMs(policy, 1, limited("30"))).toBeUndefined();
    const unavailable = EngineError.from(new ConnectError("x", Code.Unavailable));
    for (let attempt = 1; attempt <= 10; attempt++) {
      const ceiling = Math.min(policy.maxDelayMs, policy.initialDelayMs * 2 ** (attempt - 1));
      const ms = backoffMs(policy, attempt, unavailable)!;
      expect(ms).toBeGreaterThanOrEqual(ceiling / 2);
      expect(ms).toBeLessThanOrEqual(ceiling);
    }
  });
});

describe("automatic retry", () => {
  it("retries a start that carries an idempotency key", async () => {
    const { fake, engine } = setup();
    fake.failNext("StartRun", refusal(Code.Unavailable, "down"), 2);
    const run = await engine.runs.start({ workflow: "triage", idempotencyKey: "ticket-1" });
    expect(run.id).toBeTruthy();
    expect(fake.calls("StartRun")).toHaveLength(3);
  });

  it("never retries a start without one", async () => {
    const { fake, engine } = setup();
    fake.failNext("StartRun", refusal(Code.Unavailable, "down"));
    await expect(engine.runs.start({ workflow: "triage" })).rejects.toMatchObject({ code: "unavailable" });
    expect(fake.calls("StartRun")).toHaveLength(1);
  });

  it("waits out rate_limited's Retry-After before retrying", async () => {
    const { fake, engine } = setup();
    fake.failNext("StartRun", refusal(Code.ResourceExhausted, "rate_limited", { "Retry-After": "0.05" }));
    const t0 = Date.now();
    await engine.runs.start({ workflow: "triage", idempotencyKey: "ticket-2" });
    expect(Date.now() - t0).toBeGreaterThanOrEqual(45);
    expect(fake.calls("StartRun")).toHaveLength(2);
  });

  it("retries idempotency_key_in_flight", async () => {
    const { fake, engine } = setup();
    fake.failNext("StartRun", refusal(Code.Aborted, "idempotency_key_in_flight"));
    await engine.runs.start({ workflow: "triage", idempotencyKey: "ticket-3" });
    expect(fake.calls("StartRun")).toHaveLength(2);
  });

  it("retries reads and idempotent writes, which need no key", async () => {
    const { fake, engine } = setup();
    fake.addRun("run_a");
    fake.failNext("GetRun", refusal(Code.Unavailable, "down"));
    fake.failNext("UpsertEndUser", refusal(Code.Unavailable, "down"));
    await engine.runs.get("run_a");
    await engine.endUsers.upsert("cust_1");
    expect(fake.calls("GetRun")).toHaveLength(2);
    expect(fake.calls("UpsertEndUser")).toHaveLength(2);
  });

  it("never retries minting a session token", async () => {
    const { fake, engine } = setup();
    fake.failNext("CreateSessionToken", refusal(Code.Unavailable, "down"));
    await expect(engine.endUsers.createSessionToken("cust_1", { scopes: ["runs:read"] })).rejects.toMatchObject({
      code: "unavailable",
    });
    expect(fake.calls("CreateSessionToken")).toHaveLength(1);
  });

  it("gives up after maxAttempts and throws the last failure", async () => {
    const { fake, engine } = setup({ maxAttempts: 3, initialDelayMs: 1, maxDelayMs: 2 });
    fake.failNext("StartRun", refusal(Code.Unavailable, "down"), 5);
    await expect(engine.runs.start({ workflow: "triage", idempotencyKey: "k" })).rejects.toMatchObject({
      code: "unavailable",
    });
    expect(fake.calls("StartRun")).toHaveLength(3);
  });

  it("does not retry a refusal no retry can fix", async () => {
    const { fake, engine } = setup();
    fake.failNext("StartRun", refusal(Code.ResourceExhausted, "org_spend_cap_reached"));
    await expect(engine.runs.start({ workflow: "triage", idempotencyKey: "k" })).rejects.toMatchObject({
      reason: "org_spend_cap_reached",
    });
    expect(fake.calls("StartRun")).toHaveLength(1);
  });

  it("does nothing more with retry: false", async () => {
    const { fake, engine } = setup(false);
    fake.failNext("StartRun", refusal(Code.Unavailable, "down"));
    await expect(engine.runs.start({ workflow: "triage", idempotencyKey: "k" })).rejects.toBeInstanceOf(EngineError);
    expect(fake.calls("StartRun")).toHaveLength(1);
  });

  it("stops waiting when the call's signal aborts", async () => {
    const { fake, engine } = setup({ initialDelayMs: 10_000, maxDelayMs: 10_000 });
    fake.failNext("StartRun", refusal(Code.Unavailable, "down"));
    const ctrl = new AbortController();
    const p = engine.runs.start({ workflow: "triage", idempotencyKey: "k" }, { signal: ctrl.signal });
    setTimeout(() => ctrl.abort(), 10);
    await expect(p).rejects.toMatchObject({ code: "canceled" });
  });
});
