// Scaffolded by forge. Yours to own — forge will not overwrite this file.
// What the handoff client actually hands the system browser.
import { beforeEach, describe, expect, it, jest } from "@jest/globals";

import { openAuthSession } from "../src/lib/auth/browser";

type OpenOptions = Record<string, unknown>;

// jest.mock is hoisted above the imports, so the factory forwards to the mock
// lazily, at call time.
const mockOpenAuthSessionAsync = jest.fn(
  async (_url: string, _redirect: string, _options: OpenOptions) => ({ type: "dismiss" }),
);
jest.mock("expo-web-browser", () => ({
  openAuthSessionAsync: (url: string, redirect: string, options: OpenOptions) =>
    mockOpenAuthSessionAsync(url, redirect, options),
}));

describe("openAuthSession", () => {
  beforeEach(() => {
    mockOpenAuthSessionAsync.mockClear();
  });

  it("passes the authorize URL and the redirect through and returns the result", async () => {
    mockOpenAuthSessionAsync.mockResolvedValueOnce({
      type: "success",
      url: "com.demo.mobile:/auth/handoff/callback?code=c",
    } as never);
    const out = await openAuthSession(
      "http://192.168.1.20:8080/auth/handoff?req=x",
      "com.demo.mobile:/auth/handoff/callback",
    );
    expect(mockOpenAuthSessionAsync).toHaveBeenCalledTimes(1);
    const [url, redirect] = mockOpenAuthSessionAsync.mock.calls[0];
    expect(url).toBe("http://192.168.1.20:8080/auth/handoff?req=x");
    expect(redirect).toBe("com.demo.mobile:/auth/handoff/callback");
    expect(out.type).toBe("success");
  });

  // Android: in a separate task (expo-web-browser's default) an abandoned tab
  // outlives the sign-in and the next one resurfaces it, so the person finishes
  // a stale request and every retry fails with a state mismatch.
  it("opens the Custom Tab in the app's own task on Android", async () => {
    await openAuthSession(
      "http://192.168.1.20:8080/auth/handoff?req=x",
      "com.demo.mobile:/auth/handoff/callback",
    );
    expect(mockOpenAuthSessionAsync.mock.calls[0][2].createTask).toBe(false);
  });

  // iOS 17.4+ completes an https redirect through the session itself, not by
  // opening the page, but only when asked (preferUniversalLinks).
  it("asks for universal links for an https redirect, and keeps the Android task option", async () => {
    await openAuthSession(
      "https://api.demo.dev/auth/handoff?req=x",
      "https://links.demo.dev/auth/handoff/callback",
    );
    const [, redirect, options] = mockOpenAuthSessionAsync.mock.calls[0];
    expect(redirect).toBe("https://links.demo.dev/auth/handoff/callback");
    expect(options.preferUniversalLinks).toBe(true);
    expect(options.createTask).toBe(false);
  });

  it("does not ask for universal links for the private-use scheme", async () => {
    await openAuthSession(
      "http://192.168.1.20:8080/auth/handoff?req=x",
      "com.demo.mobile:/auth/handoff/callback",
    );
    const [, , options] = mockOpenAuthSessionAsync.mock.calls[0];
    expect(options.preferUniversalLinks).toBe(false);
    expect(options.createTask).toBe(false);
  });
});
