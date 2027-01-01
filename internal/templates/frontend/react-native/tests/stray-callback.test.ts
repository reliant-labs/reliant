// Scaffolded by forge. Yours to own — forge will not overwrite this file.
// A link to the sign-in callback with no sign-in waiting on it: the route
// exists and only gets out of the way, and an unknown link shows a way home.
// The route components run with their hooks replaced, since the tests need no
// renderer: what matters is where they send the person.
import { beforeEach, describe, expect, it, jest } from "@jest/globals";

import { callbackDestination, guardDecision } from "../src/lib/auth/guard";

const mockRouter = { back: jest.fn(), replace: jest.fn(), canGoBack: jest.fn(() => false) };
const mockAuth = { isLoading: false, isAuthenticated: false };
const mockRedeem = jest.fn();

jest.mock("expo-router", () => ({
  useRouter: () => mockRouter,
  Link: "Link",
  Stack: { Screen: "Screen" },
}));
jest.mock("../src/lib/auth/use-auth", () => ({ useAuth: () => mockAuth }));
jest.mock("../src/lib/auth/handoff", () => ({
  signInWithHandoff: (...args: unknown[]) => mockRedeem(...args),
}));
// The route's effect runs at once, in place of a render.
jest.mock("react", () => ({
  ...jest.requireActual<object>("react"),
  useEffect: (fn: () => void) => fn(),
}));

// eslint-disable-next-line @typescript-eslint/no-require-imports -- after jest.mock
const SignInCallback = require("../app/auth/handoff/callback").default as () => null;
// eslint-disable-next-line @typescript-eslint/no-require-imports -- after jest.mock
const NotFound = require("../app/+not-found").default as () => {
  props: { children: { props: { children: unknown[] } }[] };
};

describe("callbackDestination", () => {
  const settled = { isLoading: false, isAuthenticated: false, canGoBack: false };
  it("sends a cold-start link home or to sign-in, never to an unmatched route", () => {
    expect(callbackDestination({ ...settled, isAuthenticated: true })).toBe("/");
    expect(callbackDestination(settled)).toBe("/sign-in");
    expect(callbackDestination({ ...settled, isLoading: true })).toBe("wait");
  });
  it("returns to the sign-in screen that is waiting during a live sign-in", () => {
    expect(callbackDestination({ ...settled, canGoBack: true })).toBe("back");
    expect(callbackDestination({ isLoading: true, isAuthenticated: false, canGoBack: true })).toBe(
      "back",
    );
  });
});

describe("the guard around the callback route", () => {
  it("leaves /auth/handoff/callback to the route, signed in or out", () => {
    const segments = ["auth", "handoff", "callback"];
    expect(guardDecision(segments, { isLoading: false, isAuthenticated: false })).toBe("stay");
    expect(guardDecision(segments, { isLoading: false, isAuthenticated: true })).toBe("stay");
  });
});

describe("app/auth/handoff/callback", () => {
  beforeEach(() => {
    jest.clearAllMocks();
    mockRouter.canGoBack.mockReturnValue(false);
    Object.assign(mockAuth, { isLoading: false, isAuthenticated: false });
  });

  it("sends a signed-out stray link to sign-in without spending a code", () => {
    expect(SignInCallback()).toBeNull();
    expect(mockRouter.replace).toHaveBeenCalledWith("/sign-in");
    expect(mockRouter.back).not.toHaveBeenCalled();
    expect(mockRedeem).not.toHaveBeenCalled();
  });

  it("sends a signed-in stray link home", () => {
    mockAuth.isAuthenticated = true;
    SignInCallback();
    expect(mockRouter.replace).toHaveBeenCalledWith("/");
  });

  it("waits for the session to load before choosing", () => {
    mockAuth.isLoading = true;
    SignInCallback();
    expect(mockRouter.replace).not.toHaveBeenCalled();
    expect(mockRouter.back).not.toHaveBeenCalled();
  });

  it("goes back to the waiting sign-in screen while a sign-in is live", () => {
    mockRouter.canGoBack.mockReturnValue(true);
    SignInCallback();
    expect(mockRouter.back).toHaveBeenCalledTimes(1);
    expect(mockRouter.replace).not.toHaveBeenCalled();
    expect(mockRedeem).not.toHaveBeenCalled();
  });
});

describe("app/+not-found", () => {
  it("offers a way home", () => {
    const screen = NotFound();
    const link = JSON.stringify(screen, (_key, value: unknown) =>
      typeof value === "function" ? undefined : value,
    );
    expect(link).toContain('"href":"/"');
  });
});
