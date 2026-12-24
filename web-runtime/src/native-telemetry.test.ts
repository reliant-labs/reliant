import { describe, expect, it, vi } from "vitest";
import { createNativeTelemetry } from "./native-telemetry.js";

function setup(responses: Array<{ ok: boolean; status: number }> = []) {
  const callbacks: Array<() => void> = [];
  const scheduler = {
    set: vi.fn((cb: () => void) => {
      callbacks.push(cb);
      return cb;
    }),
    clear: vi.fn(),
  };
  const requests: Array<{
    url: string;
    init: { method: string; headers: Record<string, string>; body: string };
  }> = [];
  const transport = vi.fn(
    async (
      url: string,
      init: { method: string; headers: Record<string, string>; body: string },
    ) => {
      requests.push({ url, init });
      return responses.shift() ?? { ok: true, status: 200 };
    },
  );
  const client = createNativeTelemetry({
    endpoint: "https://collector/k/public/v1/logs",
    serviceName: "mobile",
    version: "1.2",
    build: "42",
    sessionId: "launch",
    scheduler,
    transport,
  });
  const payload = (index: number) =>
    JSON.parse(requests[index]!.init.body).resourceLogs[0];
  return { client, requests, payload, transport, scheduler, callbacks };
}

describe("native telemetry", () => {
  it("sends one session and error records with resource identity and no authorization", async () => {
    const { client, requests, payload } = setup();
    const error = new Error("private message");
    error.stack =
      "Error: private message\n    at checkout (app/checkout.ts:12:3)";
    client.reportError(error);
    client.reportRejection("private rejection", "checkout.rejection");
    await client.flush();
    expect(requests[0]!.url).toBe("https://collector/k/public/v1/logs");
    expect(requests[0]!.init.headers).toEqual({
      "content-type": "application/json",
    });
    expect(requests[0]!.init).toMatchObject({
      credentials: "omit",
      redirect: "error",
    });
    const logs = payload(0);
    expect(logs.resource.attributes).toContainEqual({
      key: "service.version",
      value: { stringValue: "1.2+42" },
    });
    expect(logs.resource.attributes).toContainEqual({
      key: "app.build",
      value: { stringValue: "42" },
    });
    expect(logs.resource.attributes).toContainEqual({
      key: "session.id",
      value: { stringValue: "launch" },
    });
    expect(logs.scopeLogs[0].logRecords).toHaveLength(3);
    expect(requests[0]!.init.body).toContain("session.start");
    expect(requests[0]!.init.body).toContain("checkout.ts");
    expect(requests[0]!.init.body).not.toContain("private message");
    expect(requests[0]!.init.body).not.toContain("private rejection");
    await client.flush();
    expect(requests).toHaveLength(1);
  });
  it("separates application frames without sending messages and bounds opted-in details", async () => {
    const { client, requests } = setup();
    const a = new Error("secret");
    a.stack = "Error: secret\n at f (app/a.ts:1:2)";
    const b = new Error("secret");
    b.stack = "Error: secret\n at f (app/b.ts:1:2)";
    client.reportError(a);
    client.reportError(b);
    await client.flush();
    expect(requests[0]!.init.body).toContain("app/a.ts:1:2");
    expect(requests[0]!.init.body).toContain("app/b.ts:1:2");
    expect(requests[0]!.init.body).not.toContain("secret");
    const transport = vi.fn(async () => ({ ok: true, status: 200 }));
    const details = createNativeTelemetry({
      endpoint: "https://example/v1/logs",
      serviceName: "app",
      version: "1",
      build: "1",
      transport,
      includeExceptionDetails: true,
    });
    const huge = new Error("x".repeat(50000));
    huge.stack = "y".repeat(50000);
    details.reportError(huge, "group");
    await details.flush();
    expect(JSON.stringify(transport.mock.calls).length).toBeLessThan(12000);
  });
  it("retries transient failures at most three times and drops permanent failures", async () => {
    const { client, requests } = setup([
      { ok: false, status: 503 },
      { ok: false, status: 429 },
      { ok: false, status: 503 },
    ]);
    await client.flush();
    await client.flush();
    await client.flush();
    await client.flush();
    expect(requests).toHaveLength(3);
    const permanent = setup([{ ok: false, status: 400 }]);
    await permanent.client.flush();
    await permanent.client.flush();
    expect(permanent.requests).toHaveLength(1);
  });
  it("bounds batches and flushes fatal reports immediately", async () => {
    const { client, requests, payload } = setup();
    for (let i = 0; i < 1001; i++) client.reportError(new Error("x"), "known");
    await client.flush();
    expect(payload(0).scopeLogs[0].logRecords).toHaveLength(100);
    for (let i = 0; i < 9; i++) await client.flush();
    expect(requests).toHaveLength(10);
    client.reportFatal(new Error("fatal"), "fatal.group");
    await client.flush();
    expect(payload(10).scopeLogs[0].logRecords[0].severityNumber).toBe(21);
  });
  it("disables all sending and scheduling when endpoint is empty", async () => {
    const scheduler = { set: vi.fn(), clear: vi.fn() };
    const transport = vi.fn();
    const client = createNativeTelemetry({
      endpoint: "",
      serviceName: "app",
      version: "1",
      build: "2",
      scheduler,
      transport,
    });
    client.reportError(new Error("x"));
    client.reportFatal(new Error("x"));
    await client.flush();
    expect(scheduler.set).not.toHaveBeenCalled();
    expect(transport).not.toHaveBeenCalled();
  });
  it("sends a fatal queued during an in-flight request immediately afterwards", async () => {
    let resolve!: (response: { ok: boolean; status: number }) => void;
    const transport = vi.fn(
      () =>
        new Promise<{ ok: boolean; status: number }>((r) => {
          resolve = r;
        }),
    );
    const client = createNativeTelemetry({
      endpoint: "https://example/v1/logs",
      serviceName: "app",
      version: "1",
      build: "2",
      transport,
    });
    const first = client.flush();
    client.reportFatal(new Error("fatal"), "fatal");
    resolve({ ok: true, status: 200 });
    await first;
    await Promise.resolve();
    expect(transport).toHaveBeenCalledTimes(2);
    resolve({ ok: true, status: 200 });
    await client.flush();
    client.stop();
  });
  it("aborts a hung default fetch after ten seconds and retries later", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(
      (_url: unknown, init: { signal: AbortSignal }) =>
        new Promise((_resolve, reject) => {
          init.signal.addEventListener("abort", () =>
            reject(new Error("aborted")),
          );
        }),
    );
    vi.stubGlobal("fetch", fetchMock);
    try {
      const client = createNativeTelemetry({
        endpoint: "https://example/v1/logs",
        serviceName: "app",
        version: "1",
        build: "2",
      });
      const first = client.flush();
      await vi.advanceTimersByTimeAsync(9999);
      expect(fetchMock.mock.calls[0]![1].signal.aborted).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      await first;
      expect(fetchMock.mock.calls[0]![1].signal.aborted).toBe(true);
      await vi.advanceTimersByTimeAsync(15000);
      expect(fetchMock).toHaveBeenCalledTimes(2);
      client.stop();
      await vi.advanceTimersByTimeAsync(10000);
    } finally {
      vi.unstubAllGlobals();
      vi.useRealTimers();
    }
  });
  it("schedules batching and cancels scheduled work on stop", async () => {
    vi.useFakeTimers();
    try {
      const transport = vi.fn(async () => ({ ok: true, status: 200 }));
      const client = createNativeTelemetry({
        endpoint: "https://example/v1/logs",
        serviceName: "app",
        version: "1",
        build: "2",
        transport,
      });
      await vi.advanceTimersByTimeAsync(14999);
      expect(transport).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(1);
      expect(transport).toHaveBeenCalledTimes(1);
      client.reportError(new Error("x"), "x");
      client.stop();
      await vi.advanceTimersByTimeAsync(15000);
      expect(transport).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });
  it("keeps worst-case JSON batches under the 512 KiB client-key proxy limit", async () => {
    const bodies: string[] = [];
    const transport = async (_url: string, init: { body: string }) => {
      bodies.push(init.body);
      return { ok: true, status: 200 };
    };
    const client = createNativeTelemetry({
      endpoint: "https://example/v1/logs",
      serviceName: "\u0000".repeat(8192),
      version: "\u0000".repeat(8192),
      build: "\u0000".repeat(8192),
      environment: "\u0000".repeat(8192),
      sessionId: "\u0000".repeat(8192),
      transport,
      includeExceptionDetails: true,
    });
    const error = new Error("\u0000".repeat(2048));
    error.stack = "\u0000".repeat(8192);
    for (let i = 0; i < 100; i++)
      client.reportError(error, "\u0000".repeat(300));
    // Small records behind oversized ones must still drain.
    const small = new Error("small");
    small.stack = "";
    for (let i = 0; i < 101; i++) client.reportError(small, `small.${i}`);
    for (let i = 0; i < 4; i++) await client.flush();
    expect(bodies).toHaveLength(3);
    let recordCount = 0;
    for (const body of bodies) {
      expect(new TextEncoder().encode(body).length).toBeLessThan(512 * 1024);
      const records = JSON.parse(body).resourceLogs[0].scopeLogs[0].logRecords;
      expect(records.length).toBeGreaterThan(0);
      expect(records.length).toBeLessThanOrEqual(100);
      recordCount += records.length;
    }
    expect(recordCount).toBe(102); // Session start and all 101 small errors.
    expect(bodies.join("")).toContain("small.100");
    // A queue containing only oversized records also drains without sending
    // an empty request or leaving work scheduled forever.
    client.reportError(error, "oversized");
    await client.flush();
    await client.flush();
    expect(bodies).toHaveLength(3);
    client.stop();
  });
  it("coalesces concurrent flushes and retains records added in flight", async () => {
    let resolve!: (response: { ok: boolean; status: number }) => void;
    const transport = vi.fn(
      () =>
        new Promise<{ ok: boolean; status: number }>((r) => {
          resolve = r;
        }),
    );
    const client = createNativeTelemetry({
      endpoint: "https://example/v1/logs",
      serviceName: "app",
      version: "1",
      build: "2",
      transport,
    });
    const first = client.flush();
    client.reportError(new Error("x"), "x");
    expect(client.flush()).toBe(first);
    resolve({ ok: true, status: 200 });
    await first;
    const second = client.flush();
    resolve({ ok: true, status: 200 });
    await second;
    expect(transport).toHaveBeenCalledTimes(2);
    client.stop();
  });
});
