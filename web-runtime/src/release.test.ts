// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// The release handshake (release.ts) over Connect's in-memory router, so the
// interceptor runs exactly as it does over HTTP and the "server" answers with
// real headers and error metadata. No jsdom: the page-level globals it reads
// (location, sessionStorage, history, addEventListener, __FORGE_CONFIG__)
// are stubbed per test.
import {
  create,
  createFileRegistry,
  type DescService,
} from "@bufbuild/protobuf";
import { FileDescriptorProtoSchema } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Interceptor,
} from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectClientError } from "./errors.js";
import { buildRuntimeInterceptors } from "./interceptors.js";
import {
  CHUNK_RELOAD_STORAGE_KEY,
  installChunkRecovery,
  isChunkLoadError,
  onUpdateAvailable,
  OUTDATED_RELOAD_STORAGE_KEY,
  releaseInterceptor,
  resetReleaseHandshakeForTest,
  resolveReleaseHandshake,
  type ReleaseHandshakeConfig,
  type UpdateAvailable,
} from "./release.js";

function pingService(): DescService {
  const registry = createFileRegistry(
    create(FileDescriptorProtoSchema, {
      name: "release_test.proto",
      package: "rel.v1",
      syntax: "proto3",
      messageType: [{ name: "Req" }, { name: "Res" }],
      service: [
        {
          name: "PingService",
          method: [
            {
              name: "Ping",
              inputType: ".rel.v1.Req",
              outputType: ".rel.v1.Res",
            },
            {
              name: "Watch",
              inputType: ".rel.v1.Req",
              outputType: ".rel.v1.Res",
              serverStreaming: true,
            },
          ],
        },
      ],
    }),
    () => undefined,
  );
  const svc = registry.getService("rel.v1.PingService");
  if (!svc) throw new Error("test service did not register");
  return svc;
}
const ping = pingService();

interface ServerReply {
  /** The service's release, stamped on the reply. */
  release?: string;
  seq?: string;
  /** Refuse the call as client_outdated. */
  outdated?: boolean;
}

/** A client whose server answers per `reply`, recording request headers. */
function harness(interceptors: Interceptor[], reply: () => ServerReply) {
  const seen: Headers[] = [];
  const transport = createRouterTransport(
    (router) => {
      router.service(ping, {
        ping: (
          _req: unknown,
          ctx: { requestHeader: Headers; responseHeader: Headers },
        ) => {
          seen.push(ctx.requestHeader);
          const r = reply();
          // As serverkit does: the release on the response headers, which
          // a refusal's error metadata carries too.
          if (r.release) {
            ctx.responseHeader.set("x-forge-release", r.release);
          }
          if (r.seq) {
            ctx.responseHeader.set("x-forge-release-seq", r.seq);
          }
          if (r.outdated) {
            const meta = new Headers();
            meta.set("x-forge-error-reason", "client_outdated");
            throw new ConnectError("too old", Code.FailedPrecondition, meta);
          }
          return {};
        },
      } as never);
    },
    { transport: { interceptors } },
  );
  const client = createClient(ping, transport) as unknown as {
    ping(req: object): Promise<unknown>;
  };
  return { seen, call: () => client.ping({}) };
}

/** An in-memory sessionStorage. */
function memoryStorage(): Storage {
  const m = new Map<string, string>();
  return {
    get length() {
      return m.size;
    },
    clear: () => m.clear(),
    getItem: (k) => m.get(k) ?? null,
    key: (i) => [...m.keys()][i] ?? null,
    removeItem: (k) => void m.delete(k),
    setItem: (k, v) => void m.set(k, String(v)),
  };
}

let storage: Storage;

beforeEach(() => {
  resetReleaseHandshakeForTest();
  storage = memoryStorage();
  vi.stubGlobal("sessionStorage", storage);
  // The router transport's own origin: the calls below are same-origin.
  vi.stubGlobal("location", {
    href: "https://in-memory/orders",
    origin: "https://in-memory",
    reload: vi.fn(),
  });
});

afterEach(() => {
  resetReleaseHandshakeForTest();
  vi.unstubAllGlobals();
});

function updates(): UpdateAvailable[] {
  const got: UpdateAvailable[] = [];
  onUpdateAvailable((u) => got.push(u));
  return got;
}

describe("resolveReleaseHandshake", () => {
  it("reads the runtime config forge renders, and the config wins over it", () => {
    vi.stubGlobal("__FORGE_CONFIG__", {
      FORGE_RELEASE: "r30",
      FORGE_RELEASE_SEQ: "300",
      SKEW_RELOAD: "navigation",
      SKEW_CHUNK_RELOAD: "false",
    });
    const r = resolveReleaseHandshake();
    expect(r).toMatchObject({
      release: "r30",
      seq: "300",
      handshake: true,
      reload: "navigation",
      reloadOnChunkError: false,
      crossOrigin: false,
    });
    expect(
      resolveReleaseHandshake({ release: "mine", reload: "off" }),
    ).toMatchObject({
      release: "mine",
      reload: "off",
    });
  });

  it("defaults to the handshake on, prompt, chunk recovery on — and no release", () => {
    expect(resolveReleaseHandshake()).toMatchObject({
      release: "",
      seq: "",
      handshake: true,
      reload: "prompt",
      reloadOnChunkError: true,
    });
  });

  it("turns the reload policy off with the handshake, and ignores junk", () => {
    vi.stubGlobal("__FORGE_CONFIG__", {
      SKEW_HANDSHAKE: "false",
      SKEW_RELOAD: "navigation",
      FORGE_RELEASE_SEQ: "not-a-number",
    });
    expect(resolveReleaseHandshake()).toMatchObject({
      handshake: false,
      reload: "off",
      seq: "",
    });
    vi.stubGlobal("__FORGE_CONFIG__", { SKEW_RELOAD: "sometimes" });
    expect(resolveReleaseHandshake().reload).toBe("prompt");
  });
});

describe("releaseInterceptor", () => {
  const base: ReleaseHandshakeConfig = { release: "r30", seq: "300" };

  it("sends the tab's release and sequence on a same-origin call", async () => {
    const h = harness([releaseInterceptor(base)], () => ({ release: "r30" }));
    await h.call();
    expect(h.seen[0]?.get("x-forge-release")).toBe("r30");
    expect(h.seen[0]?.get("x-forge-release-seq")).toBe("300");
  });

  it("sends nothing cross-origin unless asked, nothing without a release", async () => {
    vi.stubGlobal("location", {
      href: "https://www.example.com/",
      origin: "https://www.example.com",
      reload: vi.fn(),
    });
    // The router transport's base URL is not this page's origin.
    const off = harness([releaseInterceptor(base)], () => ({}));
    await off.call();
    expect(off.seen[0]?.get("x-forge-release")).toBeNull();

    const on = harness(
      [releaseInterceptor({ ...base, crossOrigin: true })],
      () => ({}),
    );
    await on.call();
    expect(on.seen[0]?.get("x-forge-release")).toBe("r30");

    const none = harness(
      [releaseInterceptor({ crossOrigin: true })],
      () => ({}),
    );
    await none.call();
    expect(none.seen[0]?.get("x-forge-release")).toBeNull();
  });

  it("prompts once per release when the service runs a newer one", async () => {
    const got = updates();
    const reloadPage = vi.fn();
    let server: ServerReply = { release: "r30", seq: "300" };
    const h = harness(
      [releaseInterceptor({ ...base, crossOrigin: true, reloadPage })],
      () => server,
    );

    await h.call();
    expect(got).toEqual([]);

    server = { release: "r31", seq: "310" };
    await h.call();
    await h.call();
    expect(got).toEqual([{ current: "r30", available: "r31", reason: "skew" }]);
    // prompt never reloads on its own: a half-filled form survives.
    expect(reloadPage).not.toHaveBeenCalled();
  });

  it("stays quiet for a pod the rollout has not replaced yet", async () => {
    const got = updates();
    const h = harness(
      [releaseInterceptor({ ...base, crossOrigin: true })],
      () => ({
        release: "r29",
        seq: "290",
      }),
    );
    await h.call();
    expect(got).toEqual([]);
  });

  it("replays the last announcement to a listener that subscribes late", async () => {
    const h = harness(
      [releaseInterceptor({ ...base, crossOrigin: true })],
      () => ({
        release: "r31",
      }),
    );
    await h.call();
    const late = updates();
    expect(late).toEqual([
      { current: "r30", available: "r31", reason: "skew" },
    ]);
  });

  it("records nothing with reload off or the handshake off", async () => {
    const got = updates();
    const off = harness(
      [releaseInterceptor({ ...base, reload: "off", crossOrigin: true })],
      () => ({
        release: "r31",
      }),
    );
    await off.call();
    const no = harness(
      [releaseInterceptor({ ...base, handshake: false, crossOrigin: true })],
      () => ({
        release: "r31",
      }),
    );
    await no.call();
    expect(no.seen[0]?.get("x-forge-release")).toBeNull();
    expect(got).toEqual([]);
  });

  it.each(["pushState", "replaceState", "popstate", "navigation"] as const)(
    "navigation: reloads once on a %s route change, never a state-only update",
    async (kind) => {
      const events = new EventTarget();
      const add = vi.fn(events.addEventListener.bind(events));
      const remove = vi.fn(events.removeEventListener.bind(events));
      vi.stubGlobal(
        "navigation",
        kind === "navigation"
          ? {
              addEventListener: add,
              removeEventListener: remove,
            }
          : undefined,
      );
      vi.stubGlobal("addEventListener", add);
      vi.stubGlobal("removeEventListener", remove);
      const changeURL = (
        _state: unknown,
        _title: string,
        url?: string | URL | null,
      ) => {
        if (url != null) location.href = new URL(url, location.href).href;
      };
      const pushState = vi.fn(changeURL);
      const replaceState = vi.fn(changeURL);
      const history = { pushState, replaceState } as unknown as History;
      vi.stubGlobal("history", history);
      const reloadPage = vi.fn();
      const h = harness(
        [
          releaseInterceptor({
            ...base,
            reload: "navigation",
            crossOrigin: true,
            reloadPage,
          }),
        ],
        () => ({ release: "r31" }),
      );
      await h.call();
      history.pushState({ draft: true }, "");
      history.replaceState({ draft: false }, "", "/orders");
      const event = kind === "navigation" ? "currententrychange" : "popstate";
      events.dispatchEvent(new Event(event));
      expect(reloadPage).not.toHaveBeenCalled();

      if (kind === "pushState" || kind === "replaceState") {
        history[kind]({}, "", "/orders/2");
      } else {
        location.href = "https://in-memory/orders/2";
        events.dispatchEvent(new Event(event));
      }
      expect(reloadPage).toHaveBeenCalledTimes(1);
      expect(history.pushState).toBe(pushState);
      expect(history.replaceState).toBe(replaceState);
      location.href = "https://in-memory/orders/3";
      history.pushState({}, "", "/orders/4");
      events.dispatchEvent(new Event(event));
      expect(reloadPage).toHaveBeenCalledTimes(1);
      expect(remove).toHaveBeenCalled();
    },
  );

  it("client_outdated reloads once, then announces instead of looping", async () => {
    const got = updates();
    const reloadPage = vi.fn();
    const h = harness(
      [releaseInterceptor({ ...base, crossOrigin: true, reloadPage })],
      () => ({
        release: "r40",
        outdated: true,
      }),
    );

    await expect(h.call()).rejects.toMatchObject({
      code: Code.FailedPrecondition,
    });
    expect(reloadPage).toHaveBeenCalledTimes(1);
    expect(storage.getItem(OUTDATED_RELOAD_STORAGE_KEY)).toBe("r30");

    // The reload landed on the same stale release (a cached entry document):
    // the guard holds, and the tab is told instead.
    await expect(h.call()).rejects.toBeInstanceOf(ConnectError);
    expect(reloadPage).toHaveBeenCalledTimes(1);
    expect(got).toEqual([
      { current: "r30", available: "r40", reason: "client_outdated" },
    ]);
  });

  it.each(["client_outdated", "skew", "cancel"] as const)(
    "handles streaming %s during iteration and closes the iterator",
    async (reason) => {
      const got = updates();
      const reloadPage = vi.fn();
      const closed = vi.fn();
      const metadata = new Headers({
        "x-forge-release": "r40",
        "x-forge-release-seq": "400",
      });
      if (reason === "client_outdated") {
        metadata.set("x-forge-error-reason", reason);
      }
      const failure = new ConnectError(
        "stream failed",
        Code.FailedPrecondition,
        metadata,
      );
      const transport = createRouterTransport(
        (router) =>
          router.service(ping, {
            watch: async function* () {
              yield {};
              throw failure;
            },
          } as never),
        {
          transport: {
            interceptors: [
              releaseInterceptor({ ...base, crossOrigin: true, reloadPage }),
              (next) => async (req) => {
                const res = await next(req);
                if (!res.stream) return res;
                const messages = res.message;
                return {
                  ...res,
                  message: (async function* () {
                    try {
                      yield* messages;
                    } finally {
                      closed();
                    }
                  })(),
                };
              },
            ],
          },
        },
      );
      const client = createClient(ping, transport) as unknown as {
        watch(
          req: object,
          options?: { signal: AbortSignal },
        ): AsyncIterable<unknown>;
      };
      const abort = new AbortController();
      const iterator = client
        .watch({}, { signal: abort.signal })
        [Symbol.asyncIterator]();
      expect((await iterator.next()).done).toBe(false);
      expect(reloadPage).not.toHaveBeenCalled();
      expect(got).toEqual([]);
      if (reason === "cancel") {
        abort.abort();
        await iterator.return?.();
        expect(reloadPage).not.toHaveBeenCalled();
        expect(got).toEqual([]);
      } else {
        await expect(iterator.next()).rejects.toMatchObject({
          code: Code.FailedPrecondition,
        });
        if (reason === "client_outdated") {
          expect(reloadPage).toHaveBeenCalledTimes(1);
          expect(storage.getItem(OUTDATED_RELOAD_STORAGE_KEY)).toBe("r30");
          const again = client.watch({})[Symbol.asyncIterator]();
          await again.next();
          await expect(again.next()).rejects.toMatchObject({
            code: Code.FailedPrecondition,
          });
          expect(reloadPage).toHaveBeenCalledTimes(1);
          expect(got).toEqual([
            { current: "r30", available: "r40", reason: "client_outdated" },
          ]);
        } else {
          expect(reloadPage).not.toHaveBeenCalled();
          expect(got).toEqual([
            { current: "r30", available: "r40", reason: "skew" },
          ]);
        }
      }
      expect(closed).toHaveBeenCalled();
    },
  );

  it("does not reload on client_outdated without sessionStorage to guard it", async () => {
    vi.stubGlobal("sessionStorage", undefined);
    const reloadPage = vi.fn();
    const h = harness(
      [releaseInterceptor({ ...base, crossOrigin: true, reloadPage })],
      () => ({
        outdated: true,
      }),
    );
    await expect(h.call()).rejects.toBeInstanceOf(ConnectError);
    expect(reloadPage).not.toHaveBeenCalled();
  });
});

describe("buildRuntimeInterceptors and the release stage", () => {
  it("runs it inside error-normalize: the caller gets a typed client_outdated", async () => {
    vi.stubGlobal("__FORGE_CONFIG__", { FORGE_RELEASE: "r30" });
    const h = harness(
      buildRuntimeInterceptors({
        rpcSpans: false,
        release: { crossOrigin: true, reloadPage: () => {} },
      }),
      () => ({ outdated: true }),
    );
    const err = await h.call().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ConnectClientError);
    expect((err as ConnectClientError).reason).toBe("client_outdated");
    expect(h.seen[0]?.get("x-forge-release")).toBe("r30");
  });

  it("leaves the stage out with release: false", async () => {
    vi.stubGlobal("__FORGE_CONFIG__", { FORGE_RELEASE: "r30" });
    const withStage = buildRuntimeInterceptors({ rpcSpans: false });
    const without = buildRuntimeInterceptors({
      rpcSpans: false,
      release: false,
    });
    expect(without).toHaveLength(withStage.length - 1);
  });
});

describe("chunk-load recovery", () => {
  function eventTarget() {
    const handlers = new Map<string, Array<(e: Event) => void>>();
    vi.stubGlobal("addEventListener", (t: string, fn: (e: Event) => void) => {
      handlers.set(t, [...(handlers.get(t) ?? []), fn]);
    });
    vi.stubGlobal(
      "removeEventListener",
      (t: string, fn: (e: Event) => void) => {
        handlers.set(
          t,
          (handlers.get(t) ?? []).filter((f) => f !== fn),
        );
      },
    );
    return (type: string, init: Record<string, unknown>) => {
      const e = {
        type,
        preventDefault: vi.fn(),
        ...init,
      } as unknown as Event & {
        preventDefault: ReturnType<typeof vi.fn>;
      };
      for (const fn of handlers.get(type) ?? []) fn(e);
      return e;
    };
  }

  it("recognises the bundlers' and browsers' chunk failures", () => {
    for (const err of [
      Object.assign(new Error("Loading chunk 412 failed."), {
        name: "ChunkLoadError",
      }),
      new Error("Loading CSS chunk app-layout failed"),
      new TypeError(
        "Failed to fetch dynamically imported module: https://x/assets/a-1.js",
      ),
      new TypeError("error loading dynamically imported module"),
      new TypeError("Importing a module script failed."),
    ]) {
      expect(isChunkLoadError(err)).toBe(true);
    }
    expect(isChunkLoadError(new Error("network down"))).toBe(false);
    expect(isChunkLoadError(undefined)).toBe(false);
  });

  it("reloads once per release on vite:preloadError, then lets it through", () => {
    vi.stubGlobal("__FORGE_CONFIG__", { FORGE_RELEASE: "r30" });
    const fire = eventTarget();
    const reloadPage = vi.fn();
    installChunkRecovery({ reloadPage });

    const first = fire("vite:preloadError", {
      payload: new Error("Failed to fetch dynamically imported module: x"),
    });
    expect(reloadPage).toHaveBeenCalledTimes(1);
    expect(first.preventDefault).toHaveBeenCalled();
    expect(storage.getItem(CHUNK_RELOAD_STORAGE_KEY)).toBe("r30");

    const second = fire("vite:preloadError", {
      payload: new Error("Failed to fetch dynamically imported module: x"),
    });
    expect(reloadPage).toHaveBeenCalledTimes(1);
    expect(second.preventDefault).not.toHaveBeenCalled();
  });

  it("reloads on an unhandled ChunkLoadError, never on another rejection", () => {
    const fire = eventTarget();
    const reloadPage = vi.fn();
    installChunkRecovery({ reloadPage });
    fire("unhandledrejection", { reason: new Error("boom") });
    expect(reloadPage).not.toHaveBeenCalled();
    fire("unhandledrejection", {
      reason: Object.assign(new Error("Loading chunk 7 failed"), {
        name: "ChunkLoadError",
      }),
    });
    expect(reloadPage).toHaveBeenCalledTimes(1);
  });

  it("does nothing when the frontend switched it off", () => {
    vi.stubGlobal("__FORGE_CONFIG__", { SKEW_CHUNK_RELOAD: "false" });
    const fire = eventTarget();
    const reloadPage = vi.fn();
    installChunkRecovery({ reloadPage });
    fire("vite:preloadError", {
      payload: new Error("Failed to fetch dynamically imported module: x"),
    });
    expect(reloadPage).not.toHaveBeenCalled();
  });
});
