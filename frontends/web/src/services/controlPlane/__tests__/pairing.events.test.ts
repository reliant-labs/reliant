/**
 * Pairing reports how far a person got connecting a computer: a code typed,
 * what went wrong, and the answer. The reason is from a fixed list, because the
 * server's own sentence is for the person and can name their machine.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const { trackEvent, session } = vi.hoisted(() => ({ trackEvent: vi.fn(), session: { current: { access_token: "t" } as unknown } }));
vi.mock("@/lib/analytics", () => ({ trackEvent }));
vi.mock("@/lib/supabase", () => ({ supabase: { auth: { getSession: async () => ({ data: { session: session.current } }) } } }));
vi.mock("@/lib/constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/constants")>()),
  getControlPlaneURL: () => "https://cp.example.test",
}));
vi.mock("@/lib/auth/forge-api", () => ({ isForgeAuth: () => false, controlPlaneForgeBase: () => "", credentialedFetch: vi.fn() }));

import { decidePendingMachine, lookupPendingMachine } from "../pairing";

const answer = (status: number, body: unknown) => vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(body), { status })));

beforeEach(() => {
  trackEvent.mockClear();
  session.current = { access_token: "t" };
});
afterEach(() => vi.unstubAllGlobals());

describe("pairing events", () => {
  it("reports a code submitted and the answer given", async () => {
    answer(200, { user_code: "BDFG-HJKL", hostname: "build-box", platform: "linux/amd64", client_id: "cli", scopes: [], expires_at: "" });
    await lookupPendingMachine("BDFG-HJKL");
    await decidePendingMachine("BDFG-HJKL", true);
    expect(trackEvent.mock.calls).toEqual([["machine_pairing_submitted"], ["machine_pairing_decided", { approved: true }]]);
  });

  it.each([
    [404, "code_not_found"],
    [403, "refused"],
  ])("names a %s lookup failure without the server's words", async (status, reason) => {
    answer(status, { error_description: "build-box belongs to someone" });
    await expect(lookupPendingMachine("BDFG-HJKL")).rejects.toThrow("build-box belongs to someone");
    expect(trackEvent).toHaveBeenLastCalledWith("machine_pairing_failed", { step: "lookup", reason });
  });

  it("tells an ended session from a server that did not answer", async () => {
    session.current = null;
    await expect(decidePendingMachine("BDFG-HJKL", true)).rejects.toThrow();
    expect(trackEvent).toHaveBeenLastCalledWith("machine_pairing_failed", { step: "approve", reason: "session_ended" });

    session.current = { access_token: "t" };
    vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new TypeError("Failed to fetch"))));
    await expect(decidePendingMachine("BDFG-HJKL", true)).rejects.toThrow();
    expect(trackEvent).toHaveBeenLastCalledWith("machine_pairing_failed", { step: "approve", reason: "unreachable" });
    expect(trackEvent.mock.calls.some(([name]) => name === "machine_pairing_decided")).toBe(false);
  });
});
