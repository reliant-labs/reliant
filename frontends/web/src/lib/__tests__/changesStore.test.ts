import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const env = vi.hoisted(() => ({ electron: false }));
vi.mock("@/lib/constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/constants")>()),
  isElectron: () => env.electron,
}));

import { changePreviewHash, loadChanges } from "@reliantlabs/forge-web-runtime";

import type { AuthIdentity } from "@/lib/auth/identity";
import { CHANGES_LOAD_TIMEOUT_MS, changeContext, changesStore, setChangesStoreForTests, startChanges, timedFetch } from "@/lib/changesStore";

const snapshot = { schema: "forge.changes/v1", revision: 9, changes: {} };

beforeEach(() => {
  env.electron = false;
  setChangesStoreForTests(null);
});

afterEach(() => {
  vi.unstubAllGlobals();
  setChangesStoreForTests(null);
});

describe("startChanges — the page's one snapshot load", () => {
  it("fetches /_forge/changes.json once and keeps the store", async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify(snapshot), { status: 200 }));
    vi.stubGlobal("fetch", fetch);

    expect(changesStore()).toBeNull();
    const [first, second] = await Promise.all([startChanges(), startChanges()]);

    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch).toHaveBeenCalledWith("/_forge/changes.json", expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(first).toBe(second);
    expect(changesStore()?.revision).toBe(9);
  });

  it("settles on an empty store when there is no snapshot (a dev server, a self-hosted build)", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("", { status: 404 })));

    await startChanges();

    expect(changesStore()?.revision).toBe(0);
    expect(changesStore()?.evaluate("pending-provider-copy", { targetingKey: "u_1" }).reason).toBe("unknown");
  });

  it("settles on defaults on timeout without AbortSignal.timeout", async () => {
    vi.useFakeTimers();
    const timeout = vi.spyOn(AbortSignal, "timeout").mockImplementation(() => { throw new Error("unsupported"); });
    vi.stubGlobal("fetch", vi.fn((_input, init) => new Promise((_resolve, reject) => {
      init.signal.addEventListener("abort", () => reject(new Error("aborted")), { once: true });
    })));
    try {
      const loading = startChanges();
      await vi.advanceTimersByTimeAsync(CHANGES_LOAD_TIMEOUT_MS);
      expect((await loading)?.revision).toBe(0);
      expect(timeout).not.toHaveBeenCalled();
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      timeout.mockRestore();
      vi.useRealTimers();
    }
  });

  it.each([false, true])("preserves caller cancellation (already aborted: %s)", async (alreadyAborted) => {
    const controller = new AbortController();
    if (alreadyAborted) controller.abort();
    vi.stubGlobal("fetch", vi.fn((_input, init) => new Promise((_resolve, reject) => {
      if (init.signal.aborted) reject(new Error("aborted"));
      else init.signal.addEventListener("abort", () => reject(new Error("aborted")), { once: true });
    })));
    const request = timedFetch("/_forge/changes.json", { signal: controller.signal });
    const rejected = expect(request).rejects.toThrow("aborted");
    controller.abort();
    await rejected;
  });

  it("never fetches in the desktop app, which has no snapshot origin", async () => {
    env.electron = true;
    const fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);

    expect(await startChanges()).toBeNull();
    expect(fetch).not.toHaveBeenCalled();
    expect(changesStore()).toBeNull();
  });
});

describe("changeContext — units `user` and `account`", () => {
  const person: AuthIdentity = {
    id: "u_1",
    email: "u@example.com",
    name: null,
    avatarUrl: null,
    isAnonymous: false,
    emailVerified: true,
    createdAtMs: null,
    isApiKey: false,
    provider: "supabase",
  };

  it("is the signed-in person's id, and the org they act in when there is one", () => {
    expect(changeContext(person, "org_a")).toEqual({ targetingKey: "u_1", attributes: { account: "org_a" } });
    expect(changeContext(person, null)).toEqual({ targetingKey: "u_1" });
  });

  it("is no unit for no one, a guest or an API-key session, even in an org", () => {
    expect(changeContext(null, "org_a")).toEqual({});
    expect(changeContext({ ...person, isAnonymous: true }, "org_a")).toEqual({});
    expect(changeContext({ ...person, isApiKey: true }, "org_a")).toEqual({});
  });

  it("leaves every user-unit answer as it was without the org", async () => {
    const delivery = (extra: Record<string, unknown>) => ({
      variants: { current: false, next: true },
      default_variant: "current",
      delivery: { unit: "user", run: "r_1", salt: "r_1", ...extra },
    });
    const split = [
      { variant: "current", weight_bp: 5000 },
      { variant: "next", weight_bp: 5000 },
    ];
    const changes = {
      experiment: delivery({ mode: "experiment", percent_bp: 6000, split }),
      rollout: delivery({ mode: "rollout", percent_bp: 3000, rollout_variant: "next" }),
      preview: delivery({ mode: "preview", preview: [{ unit_hash: changePreviewHash("preview", "u_7"), variant: "next" }] }),
      everyone: delivery({ mode: "everyone", variant: "next" }),
      off: delivery({ mode: "off" }),
    };
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ ...snapshot, changes }))));
    const store = await loadChanges();

    for (const key of Object.keys(changes)) {
      for (let i = 0; i < 200; i++) {
        const before = store.evaluate(key, { targetingKey: `u_${i}` });
        expect(store.evaluate(key, changeContext({ ...person, id: `u_${i}` }, "org_a"))).toEqual(before);
      }
    }
  });
});
