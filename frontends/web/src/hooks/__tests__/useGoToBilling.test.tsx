/**
 * useGoToBilling — where "View plans" actually sends people.
 *
 * This hook used to fork on anonymity and route anonymous sessions through
 * /upgrade first. That guarantee (no subscription against a browser-session
 * identity) has NOT been dropped — it moved into the checkout mutation, which
 * is the only call that spends money and therefore the only chokepoint that
 * cannot be bypassed by adding a sixth navigation call site. See
 * `useCloudBillingQueries.identity.test.tsx`, which pins it there.
 *
 * What is left here is navigation, and it is the same for everyone: straight to
 * billing, on the Plans tab, because that is what the user asked for.
 */
import { renderHook, act } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const mockNavigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => mockNavigate,
}));

import { useGoToBilling } from "../useGoToBilling";

beforeEach(() => {
  vi.clearAllMocks();
});

describe("useGoToBilling", () => {
  it("sends an anonymous user straight to billing, no identity detour", () => {
    window.history.pushState({}, "", "/chat/c1");
    const { result } = renderHook(() => useGoToBilling("chat"));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith({
      to: "/settings/billing",
      search: { tab: "plans", from: "chat", returnTo: "/chat/c1" },
    });
    // The /upgrade interstitial is gone: the ask now happens at purchase.
    expect(mockNavigate).not.toHaveBeenCalledWith(
      expect.objectContaining({ to: "/upgrade" }),
    );
  });

  it("deep-links to the Plans tab, not the Overview dashboard", () => {
    const { result } = renderHook(() => useGoToBilling("machines"));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({ search: expect.objectContaining({ tab: "plans" }) }),
    );
  });

  it("carries the originating surface so billing can offer a route back", () => {
    // Without this, a user who detoured from the compute step landed on billing
    // with no way back into the wizard.
    const { result } = renderHook(() => useGoToBilling("onboarding"));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({
        to: "/settings/billing",
        search: expect.objectContaining({ tab: "plans", from: "onboarding" }),
      }),
    );
  });

  it("captures the FULL onboarding URL, so the detour is resumable", () => {
    // The regression this pins is the one that made the billing detour feel
    // punitive. Onboarding's entire state — every answer the user has given —
    // lives in the `plan` search param (useOnboardingPlan). A route back that
    // knows only "/onboarding" therefore lands on an EMPTY plan, and
    // deriveStep's first line (`if (!plan.compute) return 'compute'`) restarts
    // the wizard at step one. The user is punished for a detour the flow
    // required of them.
    //
    // Asserting on the exact query string rather than just "returnTo is set" is
    // the point: dropping the `search` half would still satisfy a truthiness
    // check and would still lose every answer.
    window.history.pushState(
      {},
      "",
      "/onboarding?plan=%7B%22compute%22%3A%22cloud_free_trial%22%7D",
    );

    const { result } = renderHook(() => useGoToBilling("onboarding"));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({
        search: expect.objectContaining({
          returnTo: "/onboarding?plan=%7B%22compute%22%3A%22cloud_free_trial%22%7D",
        }),
      }),
    );
  });

  it("captures an environment page with its project, for a deploy queued on billing", () => {
    // The way back is the page where the queued release can be watched going
    // out; without its search the page would not know which project it is.
    window.history.pushState({}, "", "/forge/env/prod?project=proj-1");

    const { result } = renderHook(() => useGoToBilling("forge"));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({
        search: expect.objectContaining({ tab: "hosting", from: "forge", returnTo: "/forge/env/prod?project=proj-1" }),
      }),
    );
  });

  it("sends a queued deploy to the hosting tab's agreement card, for the env's org", () => {
    // A deploy queued on billing is waiting on Reliant Cloud billing, which is
    // the org's: the link names the org the environment was read in, so
    // billing asks before acting in any other (BillingOrgGate).
    window.history.pushState({}, "", "/forge/p/shop/environments/prod");

    const { result } = renderHook(() => useGoToBilling("forge", { orgId: "org-b" }));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith({
      to: "/settings/billing",
      search: { tab: "hosting", from: "forge", returnTo: "/forge/p/shop/environments/prod", org: "org-b" },
      hash: "app-hosting",
    });
  });

  it("carries an explicit tab and org from any surface", () => {
    window.history.pushState({}, "", "/chat/c1");

    const { result } = renderHook(() => useGoToBilling("chat", { tab: "hosting", orgId: "org-a" }));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith({
      to: "/settings/billing",
      search: { tab: "hosting", from: "chat", returnTo: "/chat/c1", org: "org-a" },
      hash: "app-hosting",
    });
  });

  it("names no org when it does not know one", () => {
    // The org scope is null before it resolves (or with no control plane):
    // a link that names none acts in the active org, as before.
    const { result } = renderHook(() => useGoToBilling("forge", { orgId: null }));
    act(() => result.current());

    const call = mockNavigate.mock.calls.at(-1)?.[0] as { search: Record<string, unknown> };
    expect(call.search).not.toHaveProperty("org");
  });

  it("always carries the way back, from every surface", () => {
    // Every trip to billing is a detour from something: a machine, a chat, a
    // run. Billing offers "Back to where you were" for each (it validates the
    // path as same-origin before navigating to it).
    window.history.pushState({}, "", "/settings/machines/d-1");

    const { result } = renderHook(() => useGoToBilling("machines"));
    act(() => result.current());

    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({
        search: expect.objectContaining({ from: "machines", returnTo: "/settings/machines/d-1" }),
      }),
    );
  });
});
