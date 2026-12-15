import { describe, expect, it } from "vitest";
import { chatRouteAction, onboardingGateDecision } from "../onboardingGatePolicy";

const user = { onboardingCompleted: false };
describe("general chat onboarding bypass", () => {
  it.each(["/new?general=1", "/m/new?general=1", "/o/acme/new?general=1", "/new?general=%221%22"])("allows %s", (href) => {
    const pathname = href.split("?")[0];
    expect(onboardingGateDecision({ pathname, href, userLoading: false, user })).toBe("allow");
    expect(chatRouteAction({ pathname, href, chatIntent: false, userLoading: false, user, setup: "onboard", forgeBrand: false })).toEqual({ kind: "stay" });
  });
  it("keeps the legacy new-chat gate", () => {
    expect(onboardingGateDecision({ pathname: "/new", href: "/new", userLoading: false, user })).toBe("onboard");
  });
  it("waits for chat identity before bypassing a deep link", () => {
    const state = { pathname: "/c/one", href: "/c/one", chatIntent: false, userLoading: false, user, setup: "onboard" as const, forgeBrand: false };
    expect(chatRouteAction({ ...state, chatLoading: true })).toEqual({ kind: "wait" });
    expect(chatRouteAction({ ...state, generalChat: true })).toEqual({ kind: "stay" });
    expect(chatRouteAction({ ...state, continuedInProject: true })).toEqual({ kind: "stay" });
    expect(chatRouteAction(state).kind).toBe("go");
  });
});
