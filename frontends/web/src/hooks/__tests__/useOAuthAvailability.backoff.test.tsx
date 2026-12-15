import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  OAUTH_HELPER_MAX_POLL_INTERVAL_MS,
  OAUTH_HELPER_NO_MACHINE_STOP_AFTER,
  OAUTH_HELPER_POLL_INTERVAL_MS,
  OAUTH_HELPER_PROBE_MAX_POLL_INTERVAL_MS,
  useOAuthAvailability,
} from "../useOAuthAvailability";

/**
 * THE REPORTED BUG: a browser user with no machine on their account sat on the
 * model step's sign-in panel while the app asked the daemon to open its helper
 * every 2 seconds, was refused every time (`no machine is connected to your
 * account yet`, 400), and told them nothing. Up to ~250 refused calls in one
 * session, and one user stayed 30 minutes.
 *
 * The refusal is about the ACCOUNT, not about timing, so the hook must (a) back
 * off while failures last, (b) stop asking the server once the same "no
 * machine" answer repeats — while still probing localhost, because that user
 * is about to run `reliant auth serve` — (c) say WHY, and (d) start again when
 * the user presses Retry.
 */

const mocks = vi.hoisted(() => ({
  open: vi.fn(),
  close: vi.fn(),
}));

// The two daemon RPCs are the only network the hook reaches besides the
// localhost probe; answering them here keeps the test on the hook's own logic.
vi.mock("@/lib/connect", () => ({
  connectClient: () => ({
    openOAuthHelper: mocks.open,
    closeOAuthHelper: mocks.close,
  }),
}));

const refusedNoMachine = () =>
  new ConnectError(
    "no daemon available: no machine is connected to your account yet",
    Code.FailedPrecondition,
    new Headers({ "x-forge-error-reason": "no_daemon" }),
  );

const refusedOffline = () =>
  new ConnectError(
    "no daemon connected for user",
    Code.Unavailable,
    new Headers({ "x-forge-error-reason": "daemon_not_connected" }),
  );

const advance = async (ms: number) => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
};

describe("useOAuthAvailability — a refused helper does not poll forever", () => {
  const originalFetch = global.fetch;

  beforeAll(async () => {
    // The hook reaches the daemon client through lazy imports; load them before
    // any fake clock starts so they are cache hits and nothing is real-time.
    await Promise.all([import("@/lib/connect"), import("@/gen/reliant/v1/daemon_pb")]);
  });

  beforeEach(() => {
    vi.useFakeTimers();
    (window as unknown as { electronAPI?: unknown }).electronAPI = undefined;
    mocks.open.mockReset();
    mocks.close.mockReset().mockResolvedValue({});
    // Nothing answers on localhost.
    global.fetch = vi.fn().mockRejectedValue(new TypeError("Failed to fetch")) as unknown as typeof fetch;
  });

  afterEach(() => {
    vi.useRealTimers();
    global.fetch = originalFetch;
  });

  it("stops asking after the same 'no machine' answer repeats, and says why", async () => {
    mocks.open.mockRejectedValue(refusedNoMachine());

    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(0);
    expect(result.current.available).toBe(false);
    expect(result.current.problem).toBe("no_machine");
    expect(result.current.stopped).toBe(false);

    // The one allowed re-check (the stop threshold is two answers)…
    await advance(OAUTH_HELPER_POLL_INTERVAL_MS);
    expect(result.current.stopped).toBe(true);
    const callsWhenStopped = mocks.open.mock.calls.length;
    expect(callsWhenStopped).toBe(OAUTH_HELPER_NO_MACHINE_STOP_AFTER);

    // …and then no more server calls, however long the user stays.
    await advance(10 * 60_000);
    expect(mocks.open).toHaveBeenCalledTimes(callsWhenStopped);
  });

  // THE SECOND REPORTED BUG: the stop above also stopped probing localhost, so
  // a user who opened the panel, then installed the CLI and ran `reliant auth
  // serve` (minutes, not 2 seconds), was never noticed until they found Retry.
  it("still detects a `reliant auth serve` started after the server said 'no machine', without Retry", async () => {
    mocks.open.mockRejectedValue(refusedNoMachine());
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(OAUTH_HELPER_POLL_INTERVAL_MS);
    expect(result.current.stopped).toBe(true);
    const serverCalls = mocks.open.mock.calls.length;

    // Minutes later the helper comes up on this computer.
    await advance(3 * 60_000);
    expect(result.current.available).toBe(false);
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ status: "ok", service: "reliant", ready: true, version: "t", source: "auth-serve" }),
    }) as unknown as typeof fetch;

    await advance(OAUTH_HELPER_PROBE_MAX_POLL_INTERVAL_MS);
    expect(result.current.available).toBe(true);
    expect(result.current.problem).toBeNull();
    expect(result.current.stopped).toBe(false);
    // Found by the localhost probe alone: the server was not asked again.
    expect(mocks.open).toHaveBeenCalledTimes(serverCalls);
  });

  it("probes localhost on a bounded backoff while the server has given up", async () => {
    mocks.open.mockRejectedValue(refusedNoMachine());
    renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(OAUTH_HELPER_POLL_INTERVAL_MS);
    const probesAtStop = vi.mocked(global.fetch).mock.calls.length;

    // Five minutes at a 10s ceiling is ~30 probes; never one every 2s (150).
    await advance(5 * 60_000);
    const probes = vi.mocked(global.fetch).mock.calls.length - probesAtStop;
    expect(probes).toBeGreaterThan(20);
    expect(probes).toBeLessThanOrEqual(5 * 60_000 / OAUTH_HELPER_PROBE_MAX_POLL_INTERVAL_MS + 3);
  });

  it("pauses while the tab is hidden, and checks at once (server included) when it comes back", async () => {
    mocks.open.mockRejectedValue(refusedNoMachine());
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(OAUTH_HELPER_POLL_INTERVAL_MS);
    expect(result.current.stopped).toBe(true);

    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    try {
      await advance(OAUTH_HELPER_PROBE_MAX_POLL_INTERVAL_MS);
      const probesWhileHidden = vi.mocked(global.fetch).mock.calls.length;
      await advance(10 * 60_000);
      expect(vi.mocked(global.fetch).mock.calls.length).toBe(probesWhileHidden);

      // Back from the terminal, where a daemon was started: it opens its helper
      // only when asked, so the return asks the server once.
      mocks.open.mockResolvedValue({});
      global.fetch = vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ status: "ok", service: "reliant", ready: true, version: "t", source: "daemon" }),
      }) as unknown as typeof fetch;
      visibility.mockReturnValue("visible");
      await act(async () => {
        document.dispatchEvent(new Event("visibilitychange"));
      });
      await advance(0);
      expect(result.current.available).toBe(true);
      expect(result.current.stopped).toBe(false);
    } finally {
      visibility.mockRestore();
    }
  });

  it("Retry starts it again from a clean slate", async () => {
    mocks.open.mockRejectedValue(refusedNoMachine());
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(OAUTH_HELPER_POLL_INTERVAL_MS);
    expect(result.current.stopped).toBe(true);
    const before = mocks.open.mock.calls.length;

    act(() => result.current.recheck());
    await advance(0);

    expect(result.current.stopped).toBe(false);
    expect(mocks.open.mock.calls.length).toBeGreaterThan(before);
  });

  it("a machine that exists but is not answering backs off instead of hammering every 2s", async () => {
    mocks.open.mockRejectedValue(refusedOffline());
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(0);
    expect(result.current.problem).toBe("machine_offline");

    // Five minutes. At a fixed 2s cadence this was 150 attempts; doubling to a
    // 30s ceiling is a dozen at most.
    await advance(5 * 60_000);
    expect(mocks.open.mock.calls.length).toBeLessThanOrEqual(15);
    expect(mocks.open.mock.calls.length).toBeGreaterThan(3);
    // It keeps trying (a machine that is merely restarting will come back), but
    // never faster than the first interval and never slower than the ceiling.
    expect(result.current.stopped).toBe(false);
    expect(OAUTH_HELPER_MAX_POLL_INTERVAL_MS).toBeGreaterThan(OAUTH_HELPER_POLL_INTERVAL_MS);
  });

  it("recovers on its own when the machine comes back", async () => {
    mocks.open.mockRejectedValue(refusedOffline());
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(0);
    expect(result.current.available).toBe(false);

    mocks.open.mockResolvedValue({});
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ status: "ok", service: "reliant", ready: true, version: "t", source: "daemon" }),
    }) as unknown as typeof fetch;

    await advance(OAUTH_HELPER_MAX_POLL_INTERVAL_MS);
    expect(result.current.available).toBe(true);
    expect(result.current.problem).toBeNull();
  });

  it("a daemon on another computer is reported as such, not as 'not running'", async () => {
    mocks.open.mockResolvedValue({});
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(0);

    expect(result.current.problem).toBe("not_colocated");
  });

  it("releases the port only if one was opened", async () => {
    mocks.open.mockRejectedValue(refusedNoMachine());
    const refused = renderHook(() => useOAuthAvailability({ enabled: true }));
    await advance(0);
    refused.unmount();
    await advance(0);
    expect(mocks.close).not.toHaveBeenCalled();
  });
});
