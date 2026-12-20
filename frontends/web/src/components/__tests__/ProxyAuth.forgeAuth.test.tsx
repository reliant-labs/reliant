/**
 * The workspace-proxy sign-in bounce (`/auth/proxy?return=…`).
 *
 * Pins who counts as signed in, and what the mint is given, under each
 * provider: Supabase hands its session's bearer to the mint; forge sign-in
 * (AUTH_PROVIDER "forge") reads the broker's session from the auth store and
 * hands the mint no token — the cookie is the credential (lib/proxy-session).
 */
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const navigate = vi.hoisted(() => vi.fn());
const mint = vi.hoisted(() => vi.fn());
const getSession = vi.hoisted(() => vi.fn());
const forge = vi.hoisted(() => ({ on: false }));
const search = vi.hoisted(() => ({
  current: { return: "https://5173-d1.workspaces.example.com/app" } as { return?: string; callback?: string },
}));

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  useSearch: () => search.current,
}));
vi.mock("@/lib/proxy-session", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/proxy-session")>()),
  mintProxySessionCallbackUrl: mint,
}));
vi.mock("@/lib/supabase", () => ({ supabase: { auth: { getSession } } }));
vi.mock("@/lib/auth/forge-api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/forge-api")>()),
  isForgeAuth: () => forge.on,
}));

import { useAuthStore } from "@/store/authStore";
import { forgeUserOf } from "@/lib/auth/forge-session";
import { ProxyAuth } from "../ProxyAuth";

const RETURN = "https://5173-d1.workspaces.example.com/app";

beforeEach(() => {
  navigate.mockReset();
  getSession.mockReset();
  // A refused mint shows the error screen instead of navigating this page.
  mint.mockReset().mockRejectedValue(new Error("mint refused"));
});

afterEach(() => {
  forge.on = false;
  search.current = { return: RETURN };
  useAuthStore.setState({ user: null, initialized: false });
});

describe("ProxyAuth", () => {
  it("supabase: mints with the session's bearer", async () => {
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } }, error: null });
    render(<ProxyAuth />);
    await waitFor(() => expect(mint).toHaveBeenCalledWith(RETURN, "jwt-1", "/__proxy/callback"));
    expect(await screen.findByText("mint refused")).toBeTruthy();
  });

  it("forge sign-in: mints with no token for a broker session, never reading Supabase", async () => {
    forge.on = true;
    useAuthStore.setState({ user: forgeUserOf({ authenticated: true, subject: "alice" }), initialized: true });
    render(<ProxyAuth />);
    await waitFor(() => expect(mint).toHaveBeenCalledWith(RETURN, null, "/__proxy/callback"));
    expect(getSession).not.toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
  });

  it("forge sign-in: sends a person with no broker session to sign in and back", async () => {
    forge.on = true;
    useAuthStore.setState({ user: null, initialized: true });
    render(<ProxyAuth />);
    await waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({
        to: "/auth",
        search: { redirect: `/auth/proxy?return=${encodeURIComponent(RETURN)}` },
      }),
    );
    expect(mint).not.toHaveBeenCalled();
  });

  describe("callback parameter", () => {
    const PROTECT = "/__reliant/protect/callback";

    it("mints for an allowed callback path", async () => {
      search.current = { return: RETURN, callback: PROTECT };
      getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } }, error: null });
      render(<ProxyAuth />);
      await waitFor(() => expect(mint).toHaveBeenCalledWith(RETURN, "jwt-1", PROTECT));
    });

    it.each([
      "https://evil.example.com/__proxy/callback",
      "//evil.example.com/__proxy/callback",
      "/__reliant/protect/callback?x=1",
      "/__reliant/protect/callback/",
      "/somewhere/else",
    ])("refuses %s without minting or navigating", async (callback) => {
      search.current = { return: RETURN, callback };
      getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } }, error: null });
      render(<ProxyAuth />);
      expect(await screen.findByText("Invalid callback.")).toBeTruthy();
      expect(mint).not.toHaveBeenCalled();
      expect(navigate).not.toHaveBeenCalled();
    });

    it("keeps the callback across the sign-in detour", async () => {
      search.current = { return: RETURN, callback: PROTECT };
      forge.on = true;
      useAuthStore.setState({ user: null, initialized: true });
      render(<ProxyAuth />);
      await waitFor(() =>
        expect(navigate).toHaveBeenCalledWith({
          to: "/auth",
          search: {
            redirect: `/auth/proxy?return=${encodeURIComponent(RETURN)}&callback=${encodeURIComponent(PROTECT)}`,
          },
        }),
      );
      expect(mint).not.toHaveBeenCalled();
    });
  });
});
