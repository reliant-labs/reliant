/**
 * /oauth/consent under forge sign-in (AUTH_PROVIDER "forge").
 *
 * Only Supabase's OAuth server sends anyone to this page, and the pending
 * authorization belongs to a Supabase session this browser never holds in
 * forge mode. Sending the person to sign in would bring them back to the same
 * question forever, so the page says to reconnect the app instead.
 */

import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const getUser = vi.fn(() => Promise.resolve({ data: { user: null } }));
const getAuthorizationDetails = vi.fn();

vi.mock("../../../lib/supabase", () => ({
  supabase: {
    auth: {
      getUser: () => getUser(),
      oauth: {
        getAuthorizationDetails: (...a: unknown[]) => getAuthorizationDetails(...a),
        approveAuthorization: vi.fn(),
        denyAuthorization: vi.fn(),
      },
    },
  },
}));

const forgeAuth = { on: true };
vi.mock("@/lib/auth/forge-api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/forge-api")>()),
  isForgeAuth: () => forgeAuth.on,
}));

import { OAuthConsent } from "../OAuthConsent";

beforeEach(() => {
  forgeAuth.on = true;
  getUser.mockClear();
  getAuthorizationDetails.mockReset();
  window.history.replaceState({}, "", "/oauth/consent?authorization_id=auth-1");
});

describe("OAuthConsent with forge sign-in", () => {
  it("says to reconnect the app, and never sends the person to sign in", async () => {
    render(<OAuthConsent />);

    expect(await screen.findByRole("heading", { name: "Reconnect this app" })).toBeInTheDocument();
    expect(screen.getByTestId("oauth-consent-reconnect")).toHaveTextContent(/remove the Reliant connector and add it again/i);
    // Give any effect a chance to run: none may ask Supabase for a session,
    // whose absence is what sent the old page to sign-in.
    await new Promise((r) => setTimeout(r, 20));
    expect(getUser).not.toHaveBeenCalled();
    expect(getAuthorizationDetails).not.toHaveBeenCalled();
  });

  it("Supabase sign-in is unchanged: the page reads the Supabase session as before", async () => {
    forgeAuth.on = false;
    getUser.mockImplementationOnce(() => Promise.resolve({ data: { user: { id: "user-1" } } }) as never);
    getAuthorizationDetails.mockResolvedValue({ data: null, error: { message: "expired" } });
    render(<OAuthConsent />);

    expect(await screen.findByRole("heading", { name: "Authorization failed" })).toBeInTheDocument();
    expect(getUser).toHaveBeenCalledTimes(1);
    expect(getAuthorizationDetails).toHaveBeenCalledWith("auth-1");
    expect(screen.queryByTestId("oauth-consent-reconnect")).toBeNull();
  });
});
