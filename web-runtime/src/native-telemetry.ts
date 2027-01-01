// A standalone OTLP/HTTP log sender for native JavaScript runtimes. No browser
// SDK or React Native dependency is imported: the app owns lifecycle wiring.
export interface NativeTelemetryOptions {
  /** Full logs URL printed by `forge obs client-key`, including /v1/logs. */
  endpoint: string;
  serviceName: string;
  version: string;
  build: string;
  environment?: string;
  /** Supply a launch-wide id when another native layer also reports sessions. */
  sessionId?: string;
  /** Inject expo/fetch (or another fetch-compatible transport). Must honor the abort signal. No auth headers are sent. */
  transport?: (
    url: string,
    init: {
      method: string;
      headers: Record<string, string>;
      body: string;
      credentials: "omit";
      redirect: "error";
      signal: AbortSignal;
    },
  ) => Promise<{ ok: boolean; status: number }>;
  scheduler?: {
    set(callback: () => void, delayMs: number): unknown;
    clear(handle: unknown): void;
  };
  /** Exception messages and stacks can contain personal data; opt in deliberately. */
  includeExceptionDetails?: boolean;
}

type Attribute = { key: string; value: { stringValue: string } };
type RecordEntry = {
  timeUnixNano: string;
  severityNumber: number;
  severityText: string;
  body: { stringValue: string };
  attributes: Attribute[];
};
type Pending = { record: RecordEntry; attempts: number };
const attribute = (key: string, value: string): Attribute => ({
  key,
  value: { stringValue: value.slice(0, 8192) },
});
const MAX_QUEUE = 1000;
const BATCH_SIZE = 100;
// The client-key proxy accepts at most 512 KiB as sent. Leave headroom.
const MAX_BODY_BYTES = 500 * 1024;
const MAX_ATTEMPTS = 3;
const INTERVAL = 15000;
const REQUEST_TIMEOUT = 10000;

/**
 * Starts one in-memory session. Call flush on background and reportFatal from
 * the app's global handler before invoking the previous handler. Fatal delivery
 * is best effort; the process may terminate before the request finishes. Call
 * flush immediately after creation to send session.start without waiting for
 * the batching interval. The transport must honor its abort signal and settle
 * when aborted; the sender cancels each request after ten seconds.
 */
export function createNativeTelemetry(options: NativeTelemetryOptions) {
  const sessionId =
    options.sessionId ??
    `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}${Math.random().toString(36).slice(2)}`;
  const resource = [
    attribute("service.name", options.serviceName.slice(0, 1024)),
    attribute(
      "service.version",
      `${options.version}+${options.build}`.slice(0, 1024),
    ),
    attribute("app.build", options.build.slice(0, 1024)),
    attribute("session.id", sessionId.slice(0, 1024)),
  ];
  if (options.environment)
    resource.push(
      attribute(
        "deployment.environment.name",
        options.environment.slice(0, 1024),
      ),
    );
  const scheduler = options.scheduler ?? {
    set: (fn: () => void, ms: number) => setTimeout(fn, ms),
    clear: (id: unknown) => clearTimeout(id as ReturnType<typeof setTimeout>),
  };
  const transport = options.transport ?? ((url, init) => fetch(url, init));
  let queue: Pending[] = [];
  let timer: unknown;
  let active: Promise<void> | undefined;
  let stopped = false;

  function schedule() {
    if (!stopped && options.endpoint && timer === undefined && queue.length) {
      timer = scheduler.set(() => {
        timer = undefined;
        void flush();
      }, INTERVAL);
    }
  }
  function add(
    severity: "INFO" | "ERROR" | "FATAL",
    body: string,
    attrs: Attribute[],
  ) {
    if (stopped || !options.endpoint) return;
    if (queue.length >= MAX_QUEUE) queue.shift();
    const entry = {
      attempts: 0,
      record: {
        timeUnixNano: `${Date.now()}000000`,
        severityNumber: { INFO: 9, ERROR: 17, FATAL: 21 }[severity],
        severityText: severity,
        body: { stringValue: body },
        attributes: attrs,
      },
    };
    if (severity === "FATAL") queue.unshift(entry);
    else queue.push(entry);
    schedule();
  }
  function report(error: unknown, fatal: boolean, group?: string) {
    const e =
      error instanceof Error
        ? error
        : new Error(typeof error === "string" ? error : "Unknown error");
    // A caller-supplied stable group is preferred. Never use the message as a
    // fallback: messages and arbitrary rejection values can contain user data.
    const frame = e.stack
      ?.split("\n")
      .slice(1)
      .find(
        (line) =>
          /(?:src\/|app\/|index\.android\.bundle|main\.jsbundle)/.test(line) &&
          !/node_modules\/|telemetry\./.test(line),
      );
    // Retain only a conservative bundle/source location, not the function or
    // arbitrary stack text. Callers should supply a stable group if no frame
    // matches; otherwise errors of the same type fall into the unknown group.
    const safeFrame = frame
      ?.match(
        /(?:src\/|app\/|index\.android\.bundle|main\.jsbundle)[a-zA-Z0-9_./-]*(?::\d+){1,2}/,
      )?.[0]
      .slice(0, 200);
    const type = (e.name || "Error")
      .replace(/[^a-zA-Z0-9_.-]/g, "_")
      .slice(0, 100);
    const attrs = [
      attribute("exception.type", type),
      attribute(
        "error.group",
        (group ?? `mobile.js:${type}:${safeFrame ?? "unknown"}`).slice(0, 300),
      ),
    ];
    if (options.includeExceptionDetails) {
      attrs.push(attribute("exception.message", e.message.slice(0, 2048)));
      if (e.stack)
        attrs.push(attribute("exception.stacktrace", e.stack.slice(0, 8192)));
    }
    add(
      fatal ? "FATAL" : "ERROR",
      fatal ? "fatal js error" : "js error",
      attrs,
    );
  }
  function flush(): Promise<void> {
    if (active) return active;
    if (timer !== undefined) {
      scheduler.clear(timer);
      timer = undefined;
    }
    if (!queue.length || !options.endpoint) return Promise.resolve();
    const batch: Pending[] = [];
    // Six bytes per UTF-16 code unit bounds both UTF-8 and JSON escaping,
    // without relying on TextEncoder being present on the native runtime.
    let remainingBytes =
      MAX_BODY_BYTES - 6 * JSON.stringify(resource).length - 1024;
    while (queue.length && batch.length < BATCH_SIZE) {
      const next = queue[0]!;
      const bytes = 6 * JSON.stringify(next.record).length + 1;
      if (bytes > remainingBytes) {
        if (batch.length) break;
        // A record too large for an empty batch must not block the queue.
        queue.shift();
        continue;
      }
      batch.push(queue.shift()!);
      remainingBytes -= bytes;
    }
    if (!batch.length) return Promise.resolve();
    active = (async () => {
      let retry = false;
      const controller = new AbortController();
      const deadline = scheduler.set(() => controller.abort(), REQUEST_TIMEOUT);
      try {
        const response = await transport(options.endpoint, {
          method: "POST",
          signal: controller.signal,
          credentials: "omit",
          redirect: "error",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({
            resourceLogs: [
              {
                resource: { attributes: resource },
                scopeLogs: [
                  {
                    scope: { name: "forge.native" },
                    logRecords: batch.map((item) => item.record),
                  },
                ],
              },
            ],
          }),
        });
        retry =
          !response.ok && (response.status === 429 || response.status >= 500);
      } catch {
        retry = true;
      } finally {
        scheduler.clear(deadline);
      }
      if (retry) {
        const remaining = batch.filter(
          (item) => ++item.attempts < MAX_ATTEMPTS,
        );
        queue = [...remaining, ...queue].slice(-MAX_QUEUE);
      }
    })().finally(() => {
      active = undefined;
      schedule();
    });
    return active;
  }
  add("INFO", "session start", [attribute("event.name", "session.start")]);
  return {
    sessionId,
    reportError: (error: unknown, group?: string) =>
      report(error, false, group),
    reportRejection: (reason: unknown, group?: string) =>
      report(reason, false, group),
    reportFatal: (error: unknown, group?: string) => {
      report(error, true, group);
      // A send already in flight cannot contain this new record.
      if (active) void active.then(() => flush());
      else void flush();
    },
    flush,
    /** Stop scheduled work; call flush first if pending records should be sent. */
    stop: () => {
      stopped = true;
      if (timer !== undefined) scheduler.clear(timer);
      timer = undefined;
    },
  };
}
