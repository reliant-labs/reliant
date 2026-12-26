/**
 * `onboarding_flow_abandoned` means the person left without finishing.
 *
 * The returning-user heal ends the flow by completing it (CompleteOnboarding,
 * then leaveOnboarding("returning_user_heal")), and the unmount that followed
 * still reported an abandonment: prod's 30-day funnel showed the same user's
 * `onboarding_completed` (returning_user_with_daemon) a moment after an
 * `onboarding_flow_abandoned` at the model step. An exit to the app is not an
 * abandonment; closing the tab or signing out still is.
 */
import { render } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const { mockTrackEvent } = vi.hoisted(() => ({ mockTrackEvent: vi.fn() }));
vi.mock("@/lib/analytics", () => ({ trackEvent: mockTrackEvent }));
vi.mock("@/lib/logger", () => ({ logger: { info: vi.fn(), warn: vi.fn(), error: vi.fn() } }));

import { useOnboardingTracking } from "../analytics";
import { leaveOnboarding, type OnboardingExitReason } from "../leaveOnboarding";

function Tracked({ step }: { step: string }) {
  useOnboardingTracking(step);
  return null;
}

const abandoned = () => mockTrackEvent.mock.calls.filter(([name]) => name === "onboarding_flow_abandoned");

beforeEach(() => mockTrackEvent.mockClear());

describe("onboarding_flow_abandoned", () => {
  it.each<OnboardingExitReason>(["returning_user_heal", "already_complete", "completed_cloud_gate_continue", "completed_local"])(
    "is not reported when the flow leaves for the app (%s)",
    async (reason) => {
      const view = render(<Tracked step="model" />);
      await leaveOnboarding(reason, vi.fn());
      view.unmount();
      expect(abandoned()).toHaveLength(0);
    },
  );

  it("is still reported when the person signs out", async () => {
    const view = render(<Tracked step="compute" />);
    await leaveOnboarding("signed_out", vi.fn());
    view.unmount();
    expect(abandoned()).toHaveLength(1);
    expect(abandoned()[0][1]).toMatchObject({ last_step: "compute" });
  });

  it("is still reported when the flow just goes away", () => {
    const view = render(<Tracked step="compute" />);
    view.unmount();
    expect(abandoned()).toHaveLength(1);
  });

  it("is reported when the tab closes, told apart from leaving in the app", () => {
    const view = render(<Tracked step="compute" />);
    window.dispatchEvent(new Event("pagehide"));
    expect(abandoned()).toHaveLength(1);
    expect(abandoned()[0][1]).toMatchObject({ last_step: "compute", via: "page_left" });

    view.unmount();
    expect(abandoned()[1][1]).toMatchObject({ via: "navigated" });
    window.dispatchEvent(new Event("pagehide"));
    expect(abandoned()).toHaveLength(2);
  });

  it("is not reported when the tab closes on the way into the app", async () => {
    render(<Tracked step="model" />);
    await leaveOnboarding("completed_local", vi.fn());
    window.dispatchEvent(new Event("pagehide"));
    expect(abandoned()).toHaveLength(0);
  });

  it("a later flow starts clean after an exit to the app", async () => {
    const first = render(<Tracked step="model" />);
    await leaveOnboarding("returning_user_heal", vi.fn());
    first.unmount();
    const second = render(<Tracked step="compute" />);
    second.unmount();
    expect(abandoned()).toHaveLength(1);
  });
});
