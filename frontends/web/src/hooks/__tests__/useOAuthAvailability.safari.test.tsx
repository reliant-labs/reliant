import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useOAuthAvailability } from "../useOAuthAvailability";

/**
 * Safari blocks this page's fetch to http://127.0.0.1, so the helper probe
 * fails however the helper is. Probing there left Login disabled forever with
 * "the sign-in helper is not running" on screen while `reliant auth serve`
 * ran — and the co-location check then released the port a local daemon had
 * just opened. In Safari the hook asks the daemon to open its port, makes no
 * probe, and reports the helper available but unverified.
 */
const mocks = vi.hoisted(() => ({
  blocked: true,
  openUnprobed: vi.fn(),
  probe: vi.fn(),
  request: vi.fn(),
  release: vi.fn(),
}));

vi.mock("@/lib/oauth-helper-navigation", () => ({
  loopbackFetchBlocked: () => mocks.blocked,
}));

vi.mock("@/lib/oauth-local", () => ({
  openOAuthHelperUnprobed: () => mocks.openUnprobed(),
  probeOAuthHelper: () => mocks.probe(),
  requestOAuthHelper: () => mocks.request(),
  releaseOAuthHelper: () => mocks.release(),
}));

const settle = () => act(async () => {});

describe("useOAuthAvailability — a browser that cannot fetch loopback", () => {
  beforeEach(() => {
    (window as unknown as { electronAPI?: unknown }).electronAPI = undefined;
    mocks.blocked = true;
    mocks.openUnprobed.mockReset().mockResolvedValue(true);
    mocks.probe.mockReset().mockResolvedValue(null);
    mocks.request.mockReset().mockResolvedValue({ ready: false, reason: "not_colocated" });
    mocks.release.mockReset().mockResolvedValue(undefined);
  });
  afterEach(() => vi.clearAllMocks());

  it("offers sign-in, unverified, without probing", async () => {
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await settle();

    expect(result.current).toMatchObject({ available: true, unverified: true, loading: false, problem: null });
    expect(mocks.openUnprobed).toHaveBeenCalledTimes(1);
    expect(mocks.probe).not.toHaveBeenCalled();
    expect(mocks.request).not.toHaveBeenCalled();
  });

  it("keeps the daemon's port open while the panel is up, and releases it on unmount", async () => {
    const { unmount } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await settle();
    expect(mocks.release).not.toHaveBeenCalled();

    unmount();
    expect(mocks.release).toHaveBeenCalledTimes(1);
  });

  it("releases nothing when no daemon opened a port (a standalone `reliant auth serve`)", async () => {
    mocks.openUnprobed.mockResolvedValue(false);
    const { result, unmount } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await settle();
    expect(result.current.available).toBe(true);

    unmount();
    expect(mocks.release).not.toHaveBeenCalled();
  });

  it("does nothing until enabled", async () => {
    const { result } = renderHook(() => useOAuthAvailability({ enabled: false }));
    await settle();
    expect(result.current).toMatchObject({ available: false, unverified: false });
    expect(mocks.openUnprobed).not.toHaveBeenCalled();
  });

  it("a browser that can fetch loopback still probes, and is never unverified", async () => {
    mocks.blocked = false;
    const { result } = renderHook(() => useOAuthAvailability({ enabled: true }));
    await settle();
    expect(mocks.openUnprobed).not.toHaveBeenCalled();
    expect(mocks.request).toHaveBeenCalled();
    expect(result.current.unverified).toBe(false);
  });
});
