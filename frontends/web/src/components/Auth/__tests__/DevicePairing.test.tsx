/**
 * The page `reliant daemon start` links to (`/oauth/device?user_code=…`).
 *
 * Pins: a signed-out person is sent to sign in and back with the code kept;
 * the code in the link is looked up and the prompt names the machine; the
 * answer goes to the control plane with the session JWT.
 */
import { act, screen, waitFor } from "@testing-library/react";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useAuthStore } from "@/store/authStore";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const getSession = vi.fn();
vi.mock("@/lib/supabase", () => ({
  supabase: { auth: { getSession: () => getSession() } },
}));
vi.mock("@/lib/constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/constants")>()),
  getControlPlaneURL: () => "https://admin.example.test",
}));

// forge sign-in is switched per test; everything else in forge-api is real.
const forge = vi.hoisted(() => ({ on: false }));
vi.mock("@/lib/auth/forge-api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/forge-api")>()),
  isForgeAuth: () => forge.on,
}));

const askForAccountEmail = vi.hoisted(() => vi.fn());
vi.mock("@/api/upgradeInterceptor", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/upgradeInterceptor")>()),
  askForAccountEmail,
}));

import { renderWithQuery } from "@/test/renderWithQuery";
import { forgeUserOf } from "@/lib/auth/forge-session";
import { DevicePairing } from "../DevicePairing";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { myOrgsHandlers } from "@/test/orgsTransport";

beforeEach(() => setTransport(mockTransport(myOrgsHandlers({ listMyOrganizations: () => listMyOrganizations() }))));
afterEach(() => setTransport(null));

const listMyOrganizations = vi.fn();
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://admin.example.test", hasControlPlane: true }));

const org = (id: string, name: string, isDefault = false) => ({ id, name, slug: id, role: "owner", isOwner: true, isDefault });
const TWO_ORGS = { orgs: [org("org-a", "Acme", true), org("org-b", "Side Project")], defaultOrgId: "org-a" };

let href = "";
const fetchMock = vi.fn();
beforeEach(() => {
  // AuthInitializer (App root) installs the session's user on every route,
  // and useMyOrgs fetches only for a signed-in user (#2669).
  useAuthStore.setState({ user: { id: "alice" } as never });
  href = "";
  Object.defineProperty(window, "location", {
    configurable: true,
    value: {
      search: "?user_code=BDFG-HJKL",
      get href() {
        return href;
      },
      set href(v: string) {
        href = v;
      },
    },
  });
  vi.stubGlobal("fetch", fetchMock);
  fetchMock.mockReset();
  listMyOrganizations.mockResolvedValue({ orgs: [org("org-a", "Acme", true)], defaultOrgId: "org-a" });
});
afterEach(() => {
  forge.on = false;
  askForAccountEmail.mockClear();
  useAuthStore.setState({ initialized: false });
  vi.unstubAllGlobals();
});

const ok = (body: unknown) => ({ ok: true, status: 200, json: async () => body });

describe("DevicePairing", () => {
  it("keeps the confirmed machine org across deferred session authentication", async () => {
    listMyOrganizations.mockResolvedValue(TWO_ORGS);
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt" } } });
    fetchMock.mockResolvedValueOnce(ok({ user_code: "BDFG-HJKL", hostname: "box", scopes: [] }))
      .mockResolvedValueOnce(ok({ approved: true }));
    renderWithQuery(<DevicePairing />);
    await screen.findByText("Approve machine box?");
    let finish!: (value: unknown) => void;
    getSession.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    await userEvent.click(screen.getByRole("button", { name: "Approve" }));
    act(() => useActiveOrgStore.setState({ effectiveId: "org-b" }));
    await act(async () => finish({ data: { session: { access_token: "jwt" } } }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
    expect(JSON.parse(fetchMock.mock.calls[1][1].body).org_id).toBe("org-a");
  });

  it("sends a signed-out person to sign in and back with the code", async () => {
    getSession.mockResolvedValue({ data: { session: null } });
    renderWithQuery(<DevicePairing />);
    await waitFor(() => expect(href).toBe(`/auth?redirect=${encodeURIComponent("/oauth/device?user_code=BDFG-HJKL")}`));
  });

  it("asks to approve the machine the code names, and records the answer with the session", async () => {
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } } });
    fetchMock
      .mockResolvedValueOnce(
        ok({ user_code: "BDFG-HJKL", hostname: "build-box", platform: "linux/amd64", client_id: "reliant-cli", scopes: [], expires_at: "" }),
      )
      .mockResolvedValueOnce(ok({ approved: true, hostname: "build-box" }));

    renderWithQuery(<DevicePairing />);
    expect(await screen.findByText("Approve machine build-box?")).toBeInTheDocument();
    expect(fetchMock.mock.calls[0][0]).toBe("https://admin.example.test/oauth/device/lookup");
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ user_code: "BDFGHJKL" });

    await userEvent.setup().click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText("Machine approved")).toBeInTheDocument();
    const [url, init] = fetchMock.mock.calls[1];
    expect(url).toBe("https://admin.example.test/oauth/device/approve");
    expect(init.headers.Authorization).toBe("Bearer jwt-1");
    expect(JSON.parse(init.body)).toEqual({ user_code: "BDFGHJKL", approved: true, org_id: "org-a" });
  });

  it("asks which org the machine will act in, and approves into the one picked", async () => {
    listMyOrganizations.mockResolvedValue(TWO_ORGS);
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } } });
    fetchMock
      .mockResolvedValueOnce(
        ok({ user_code: "BDFG-HJKL", hostname: "build-box", platform: "linux/amd64", client_id: "reliant-cli", scopes: [], expires_at: "" }),
      )
      .mockResolvedValueOnce(ok({ approved: true }));

    renderWithQuery(<DevicePairing />);
    expect(await screen.findByTestId("authorize-org")).toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("radio", { name: /Side Project/ }));
    await userEvent.setup().click(screen.getByRole("button", { name: "Approve" }));
    await screen.findByText("Machine approved");
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual({ user_code: "BDFGHJKL", approved: true, org_id: "org-b" });
  });

  it("asks to sign in the CLI, not to approve a machine, for a `reliant auth login` code", async () => {
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } } });
    fetchMock
      .mockResolvedValueOnce(
        ok({ user_code: "BDFG-HJKL", kind: "cli_login", hostname: "cloud-box", platform: "linux/amd64", client_id: "reliant-cli", scopes: ["reliant:api"], expires_at: "" }),
      )
      .mockResolvedValueOnce(ok({ approved: true, kind: "cli_login", hostname: "cloud-box" }));

    renderWithQuery(<DevicePairing />);
    expect(await screen.findByText("Sign in the Reliant CLI on cloud-box?")).toBeInTheDocument();
    expect(screen.queryByText(/Approve machine/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Not me" })).toBeInTheDocument();

    await userEvent.setup().click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText("CLI signed in")).toBeInTheDocument();
    expect(screen.getByText(/The Reliant CLI on cloud-box is signed in/)).toBeInTheDocument();
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual({ user_code: "BDFGHJKL", approved: true, org_id: "org-a" });
  });

  it("declines a CLI sign-in in its own words", async () => {
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } } });
    fetchMock
      .mockResolvedValueOnce(ok({ user_code: "BDFG-HJKL", kind: "cli_login", hostname: "cloud-box", scopes: [] }))
      .mockResolvedValueOnce(ok({}));
    renderWithQuery(<DevicePairing />);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Not me" }));
    expect(await screen.findByText("Sign-in declined")).toBeInTheDocument();
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual({ user_code: "BDFGHJKL", approved: false });
  });

  const refused = (error: string, text: string) => ({ ok: false, status: 403, json: async () => ({ error, error_description: text }) });

  it("returns to the question with the text when the account needs an email, and the next press can succeed", async () => {
    const text = "Add an email address to your account before you create a token.";
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } } });
    fetchMock
      .mockResolvedValueOnce(ok({ user_code: "BDFG-HJKL", hostname: "box", scopes: [] }))
      .mockResolvedValueOnce(refused("account_required", text))
      .mockResolvedValueOnce(ok({}));
    renderWithQuery(<DevicePairing />);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Approve" }));

    expect(await screen.findByTestId("device-refusal")).toHaveTextContent(text);
    expect(askForAccountEmail).toHaveBeenCalledExactlyOnceWith(text);
    expect(fetchMock).toHaveBeenCalledTimes(2);

    await user.click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText("Machine approved")).toBeInTheDocument();
  });

  it("ends on the refusal's text for any other", async () => {
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } } });
    fetchMock
      .mockResolvedValueOnce(ok({ user_code: "BDFG-HJKL", hostname: "box", scopes: [] }))
      .mockResolvedValueOnce(refused("access_denied", "not in this organization"));
    renderWithQuery(<DevicePairing />);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Approve" }));
    expect(await screen.findByText("Approval failed")).toBeInTheDocument();
    expect(screen.getByText("not in this organization")).toBeInTheDocument();
    expect(askForAccountEmail).not.toHaveBeenCalled();
  });

  it("names no org when declining", async () => {
    listMyOrganizations.mockResolvedValue(TWO_ORGS);
    getSession.mockResolvedValue({ data: { session: { access_token: "jwt-1" } } });
    fetchMock
      .mockResolvedValueOnce(
        ok({ user_code: "BDFG-HJKL", hostname: "build-box", platform: "linux/amd64", client_id: "reliant-cli", scopes: [], expires_at: "" }),
      )
      .mockResolvedValueOnce(ok({}));
    renderWithQuery(<DevicePairing />);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Not my machine" }));
    await screen.findByText("Machine declined");
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual({ user_code: "BDFGHJKL", approved: false });
  });
});

// AUTH_PROVIDER "forge": the broker's session cookie is the credential, read
// by the control plane only on a same-origin request with no Authorization.
describe("DevicePairing with forge sign-in", () => {
  const ORIGIN = "https://app.example.test";
  beforeEach(() => {
    forge.on = true;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: {
        origin: ORIGIN,
        search: "?user_code=BDFG-HJKL",
        get href() {
          return href;
        },
        set href(v: string) {
          href = v;
        },
      },
    });
  });

  it("looks up and approves same-origin with the session cookie and no Authorization header", async () => {
    useAuthStore.setState({ user: forgeUserOf({ authenticated: true, subject: "alice" }), initialized: true });
    fetchMock
      .mockResolvedValueOnce(ok({ user_code: "BDFG-HJKL", hostname: "build-box", scopes: [] }))
      .mockResolvedValueOnce(ok({ approved: true }));
    renderWithQuery(<DevicePairing />);
    expect(await screen.findByText("Approve machine build-box?")).toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText("Machine approved")).toBeInTheDocument();

    const calls = fetchMock.mock.calls as [string, RequestInit][];
    expect(calls.map(([url]) => url)).toEqual([
      `${ORIGIN}/_api/@cp/oauth/device/lookup`,
      `${ORIGIN}/_api/@cp/oauth/device/approve`,
    ]);
    for (const [, init] of calls) {
      expect(init.credentials).toBe("include");
      expect(new Headers(init.headers).has("Authorization")).toBe(false);
    }
    expect(JSON.parse(calls[1][1].body as string)).toEqual({ user_code: "BDFGHJKL", approved: true, org_id: "org-a" });
    expect(getSession).not.toHaveBeenCalled();
  });

  it("sends a person with no broker session to sign in and back with the code", async () => {
    useAuthStore.setState({ user: null, initialized: true });
    renderWithQuery(<DevicePairing />);
    await waitFor(() => expect(href).toBe(`/auth?redirect=${encodeURIComponent("/oauth/device?user_code=BDFG-HJKL")}`));
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
