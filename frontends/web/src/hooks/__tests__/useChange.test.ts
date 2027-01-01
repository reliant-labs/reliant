import { act, renderHook } from "@testing-library/react";
import { changePreviewHash, loadChanges, type ChangeEvalContext, type ChangesStore } from "@reliantlabs/forge-web-runtime";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { AuthIdentity } from "@/lib/auth/identity";

const mocks = vi.hoisted(() => ({ identity: null as AuthIdentity | null }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => mocks.identity }));
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import { CHANGES_LOAD_TIMEOUT_MS, setChangesStoreForTests } from "@/lib/changesStore";
import { commitRouteOrgScope, useRouteOrgScope } from "@/lib/routeOrg";
import { useActiveOrgStore } from "@/store/activeOrgStore";

import { useChange } from "../useChange";

const person = (over: Partial<AuthIdentity> = {}): AuthIdentity => ({
  id: "u_1",
  email: "u@example.com",
  name: null,
  avatarUrl: null,
  isAnonymous: false,
  emailVerified: true,
  createdAtMs: null,
  isApiKey: false,
  provider: "supabase",
  ...over,
});

/** A change that only org_a sees: unit `account`, org_a on the preview list. */
async function orgAStore(): Promise<ChangesStore> {
  const snapshot = {
    schema: "forge.changes/v1",
    revision: 1,
    changes: {
      workspace: {
        variants: { current: "current", next: "next" },
        default_variant: "current",
        delivery: { mode: "preview", unit: "account", preview: [{ unit_hash: changePreviewHash("workspace", "org_a"), variant: "next" }] },
      },
    },
  };
  return loadChanges({ fetch: async () => new Response(JSON.stringify(snapshot)) });
}

const read = vi.fn((store: ChangesStore, ctx: ChangeEvalContext) => String(store.evaluate("workspace", ctx).value));
const answer = () => renderHook(() => useChange(read, "fallback", true));

/** The membership list's answer, as ActiveOrgBinding writes it. */
const resolveOrg = (orgId: string | null) => act(() => useActiveOrgStore.setState({ effectiveId: orgId, resolved: true }));

beforeEach(async () => {
  vi.clearAllMocks();
  mocks.identity = person();
  useRouteOrgScope.setState({ scope: { kind: "legacy" } });
  useActiveOrgStore.setState({ userId: "u_1", chosenId: null, effectiveId: null, resolved: false, failure: null });
  setChangesStoreForTests(await orgAStore());
});

afterEach(() => {
  vi.useRealTimers();
  setChangesStoreForTests(null);
});

describe("useChange — a change for one org", () => {
  it("waits for the org, then answers for it", () => {
    const { result } = answer();
    expect(result.current).toBeUndefined();
    expect(read).not.toHaveBeenCalled();

    resolveOrg("org_a");

    expect(result.current).toBe("next");
    expect(read).toHaveBeenLastCalledWith(expect.anything(), { targetingKey: "u_1", attributes: { account: "org_a" } });
  });

  it("does not answer for a saved choice the membership list has not confirmed", () => {
    useActiveOrgStore.setState({ chosenId: "org_a", effectiveId: "org_a" });
    const { result } = answer();
    expect(result.current).toBeUndefined();

    resolveOrg("org_b");

    expect(result.current).toBe("current");
    expect(read).toHaveBeenCalledTimes(1);
  });

  it("evaluates again on an org switch, so one org's answer is never shown in another", () => {
    useActiveOrgStore.setState({ effectiveId: "org_a", resolved: true });
    const seen: (string | undefined)[] = [];
    renderHook(() => seen.push(useChange(read, "fallback", true)));
    expect(seen.at(-1)).toBe("next");

    seen.length = 0;
    act(() => useActiveOrgStore.setState({ chosenId: "org_b", effectiveId: "org_b" }));

    // No render in org_b carries org_a's answer.
    expect(seen.length).toBeGreaterThan(0);
    expect(new Set(seen)).toEqual(new Set(["current"]));
  });

  it("follows an org page's org, and shows nothing of the last one while the next is unresolved", () => {
    useActiveOrgStore.setState({ effectiveId: "org_a", resolved: true });
    const { result } = answer();
    expect(result.current).toBe("next");

    act(() => commitRouteOrgScope({ kind: "pending", segment: "other" }));
    expect(result.current).toBeUndefined();

    act(() => commitRouteOrgScope({ kind: "member", org: { id: "org_b", slug: "other" } }));
    expect(result.current).toBe("current");
  });

  it("settles on the default when the org does not arrive in time, and keeps it", async () => {
    vi.useFakeTimers();
    const { result } = answer();

    await act(() => vi.advanceTimersByTimeAsync(CHANGES_LOAD_TIMEOUT_MS - 1));
    expect(result.current).toBeUndefined();
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(result.current).toBe("current");

    resolveOrg("org_a");

    expect(result.current).toBe("current");
    expect(read).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["a guest", person({ isAnonymous: true })],
    ["an API-key session", person({ isApiKey: true })],
  ])("never enrolls %s, and does not wait", (_who, identity) => {
    mocks.identity = identity;
    useActiveOrgStore.setState({ effectiveId: "org_a" });

    const { result } = answer();

    expect(result.current).toBe("current");
    expect(read).toHaveBeenCalledWith(expect.anything(), {});
  });

  it("asks nothing until the surface is about to show", () => {
    useActiveOrgStore.setState({ effectiveId: "org_a", resolved: true });

    const { result } = renderHook(() => useChange(read, "fallback", false));

    expect(result.current).toBeUndefined();
    expect(read).not.toHaveBeenCalled();
  });
});
