// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Engine apps: an admin of an org holding `service_accounts`
 * creates an app, gives it a key with scopes from the server's grantable set,
 * sees the secret once (copy, "you won't see it again"), and revokes, rotates
 * and deletes, each behind a confirmation. Anyone else, and an org without
 * the entitlement, gets a page that says why and offers nothing to manage.
 *
 * The page runs on the in-memory ServiceAccountService (the seam the real
 * client will plug into once control-plane's proto is vendored); the gate
 * runs on the real OrganizationService hooks over a mock transport.
 */

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { organizationServiceKeys } from "@/hooks/controlplane/organization-service-hooks_gen";
import { useEngineAppsAccess } from "@/hooks/useEngineAppsAccess";
import { getVisibleSettingsSectionIds } from "../../../SettingsNavigation";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import {
  createMemoryServiceAccountsApi,
  type ServiceAccountsApi,
  SERVICE_ACCOUNT_GRANTABLE_SCOPES,
} from "@/services/controlPlane/serviceAccounts";

const mocks = vi.hoisted(() => ({
  role: "admin",
  entitled: true,
  entitlementCalls: 0,
  membershipError: null as ConnectError | null,
  entitlementError: null as ConnectError | null,
}));

vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("@/lib/auth/use-auth", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/use-auth")>()),
  useAuthIdentity: () => ({ isApiKey: false }),
}));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => ({ ready: true, orgId: "org-a", error: null, retry: () => {} }),
}));

import { EngineAppsPage } from "../EngineAppsPage";
import { ServiceAccountsApiProvider } from "../serviceAccountsApiContext";

const DAY = 86_400_000;
const now = Date.now();

function seededApi(grantableScopes: string[] = [...SERVICE_ACCOUNT_GRANTABLE_SCOPES]): ServiceAccountsApi {
  return createMemoryServiceAccountsApi({
    grantableScopes,
    apps: [{ id: "app-1", orgId: "org-a", name: "support-bot", description: "Answers tickets", createdAt: new Date(now - 10 * DAY) }],
    keys: [
      {
        id: "key-live",
        appId: "app-1",
        name: "production",
        displayPrefix: "rlat_Live1234",
        scopes: ["runs:start", "runs:read"],
        createdAt: new Date(now - 5 * DAY),
        expiresAt: new Date(now + 300 * DAY),
        lastUsedAt: new Date(now - 2 * 3_600_000),
      },
      {
        id: "key-old",
        appId: "app-1",
        name: "staging",
        displayPrefix: "rlat_Old12345",
        scopes: ["inbox:read"],
        createdAt: new Date(now - 9 * DAY),
        revokedAt: new Date(now - 1 * DAY),
      },
    ],
  });
}

function AccessNavigation() {
  const engineApps = useEngineAppsAccess().enabled;
  return <nav>{getVisibleSettingsSectionIds({ engineApps }).includes("engine-apps") && <a href="/settings/engine-apps">Engine apps</a>}</nav>;
}

function renderPage(api: ServiceAccountsApi | null = seededApi()) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const page = (
    <>
      <AccessNavigation />
      <EngineAppsPage />
    </>
  );
  return {
    ...render(
      <QueryClientProvider client={qc}>{api ? <ServiceAccountsApiProvider api={api}>{page}</ServiceAccountsApiProvider> : page}</QueryClientProvider>,
    ),
    qc,
  };
}

const writeText = vi.fn(async (_: string) => {});

beforeEach(() => {
  mocks.role = "admin";
  mocks.entitled = true;
  mocks.entitlementCalls = 0;
  mocks.membershipError = null;
  mocks.entitlementError = null;
  writeText.mockClear();
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  setTransport(
    mockTransport({
      "OrganizationService.ListMyOrganizations": () => {
        if (mocks.membershipError) throw mocks.membershipError;
        return {
          organizations: [{ id: "org-a", name: "Acme", slug: "acme", role: mocks.role, isOwner: mocks.role === "owner", isDefault: true }],
          defaultOrgId: "org-a",
        };
      },
      "OrganizationService.GetMyOrgEntitlements": () => {
        mocks.entitlementCalls++;
        if (mocks.entitlementError) throw mocks.entitlementError;
        return { features: [{ feature: "ml", enabled: true }, { feature: "service_accounts", enabled: mocks.entitled }] };
      },
    }),
  );
});

describe("EngineAppsPage gate", () => {
  it.each([
    ["membership", Code.PermissionDenied],
    ["membership", Code.Unavailable],
    ["entitlement", Code.PermissionDenied],
    ["entitlement", Code.Unavailable],
  ] as const)("withdraws page and navigation access after a %s refetch fails with code %s", async (query, code) => {
    const { qc } = renderPage();
    await screen.findByTestId("engine-apps-page");
    expect(screen.getByRole("link", { name: "Engine apps" })).toBeInTheDocument();
    const queryKey = query === "membership"
      ? organizationServiceKeys.listMyOrganizations({})
      : organizationServiceKeys.getMyOrgEntitlements({ orgId: "org-a" });
    const cached = qc.getQueryData(queryKey);
    expect(cached).toBeDefined();
    if (query === "membership") mocks.membershipError = new ConnectError("denied", code);
    else mocks.entitlementError = new ConnectError("denied", code);

    await act(async () => {
      await qc.refetchQueries({ queryKey, exact: true });
    });

    expect(qc.getQueryState(queryKey)?.status).toBe("error");
    expect(qc.getQueryData(queryKey)).toBe(cached);
    await waitFor(() => {
      expect(screen.queryByTestId("engine-apps-page")).not.toBeInTheDocument();
      expect(screen.queryByRole("link", { name: "Engine apps" })).not.toBeInTheDocument();
    });
    expect(screen.queryByRole("button", { name: /Create app/ })).not.toBeInTheDocument();
    if (query === "membership") {
      const calls = mocks.entitlementCalls;
      await act(async () => {
        await qc.refetchQueries({ queryKey: organizationServiceKeys.getMyOrgEntitlements({ orgId: "org-a" }), exact: true });
      });
      expect(mocks.entitlementCalls).toBe(calls);
    }
  });

  it("tells a member that only an admin or owner manages apps, and never asks for the entitlement", async () => {
    mocks.role = "member";
    renderPage();
    expect(await screen.findByText(/Only an admin or owner/)).toBeInTheDocument();
    expect(screen.queryByTestId("engine-apps-page")).not.toBeInTheDocument();
    expect(mocks.entitlementCalls).toBe(0);
  });

  it("tells an admin of an org without the entitlement that it is not enabled", async () => {
    mocks.entitled = false;
    renderPage();
    expect(await screen.findByText(/Engine apps are not enabled for Acme/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Create app/ })).not.toBeInTheDocument();
  });

  it("says this build cannot manage apps yet while ServiceAccountService has no client", async () => {
    renderPage(null);
    expect(await screen.findByText(/cannot manage Engine apps yet/)).toBeInTheDocument();
  });

  it("lets an owner in too", async () => {
    mocks.role = "owner";
    renderPage();
    expect(await screen.findByTestId("engine-apps-page")).toBeInTheDocument();
  });
});

describe("EngineAppsPage", () => {
  it("lists each app with its keys: name, prefix, scopes, created, last used, expiry and revoked", async () => {
    renderPage();
    const app = await screen.findByTestId("engine-app-app-1");
    expect(within(app).getByRole("heading", { name: "support-bot" })).toBeInTheDocument();
    expect(within(app).getByText(/Answers tickets/)).toBeInTheDocument();

    const live = await within(app).findByTestId("engine-key-key-live");
    expect(within(live).getByText("production")).toBeInTheDocument();
    expect(within(live).getByText("rlat_Live1234…")).toBeInTheDocument();
    expect(within(live).getByText("runs:start, runs:read")).toBeInTheDocument();
    expect(within(live).getByTestId("engine-key-key-live-meta")).toHaveTextContent(/Created .* · Last used 2 hours ago · Expires /);
    expect(within(live).getByRole("button", { name: "Rotate key production" })).toBeInTheDocument();

    const revoked = within(app).getByTestId("engine-key-key-old");
    expect(within(revoked).getByTestId("engine-key-key-old-meta")).toHaveTextContent(/Never used · Revoked /);
    expect(within(revoked).queryByRole("button")).not.toBeInTheDocument();
  });

  it("creates an app", async () => {
    renderPage();
    await screen.findByTestId("engine-app-app-1");
    fireEvent.change(screen.getByTestId("engine-app-name"), { target: { value: "billing-sync" } });
    fireEvent.change(screen.getByTestId("engine-app-description"), { target: { value: "Nightly invoices" } });
    fireEvent.click(screen.getByRole("button", { name: /Create app/ }));
    expect(await screen.findByRole("heading", { name: "billing-sync" })).toBeInTheDocument();
    expect(screen.getByTestId("engine-app-name")).toHaveValue("");
  });

  it("says why an app could not be created", async () => {
    const api = seededApi();
    api.createApp = () => Promise.reject(new ConnectError("dup", Code.AlreadyExists));
    renderPage(api);
    await screen.findByTestId("engine-app-app-1");
    fireEvent.change(screen.getByTestId("engine-app-name"), { target: { value: "support-bot" } });
    fireEvent.click(screen.getByRole("button", { name: /Create app/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/already exists/);
  });

  it("offers only the server's grantable app-key scopes, never a person's", async () => {
    renderPage(seededApi([...SERVICE_ACCOUNT_GRANTABLE_SCOPES, "billing:read", "approvals:decide", "reliant:api"]));
    const app = await screen.findByTestId("engine-app-app-1");
    fireEvent.click(within(app).getByRole("button", { name: /New key/ }));
    const form = within(app).getByRole("form", { name: "New key for support-bot" });
    const offered = within(form)
      .getAllByRole("checkbox")
      .map((c) => c.getAttribute("aria-label"));
    expect(offered).toEqual([...SERVICE_ACCOUNT_GRANTABLE_SCOPES, "billing:read"]);
    expect(within(form).getByRole("checkbox", { name: "runs:start" })).toBeChecked();
    expect(within(form).getByRole("checkbox", { name: "runs:read" })).toBeChecked();
    expect(within(form).getByRole("checkbox", { name: "inbox:read" })).not.toBeChecked();
  });

  it("creates a key and shows its secret once, with a copy button and a warning", async () => {
    renderPage();
    const app = await screen.findByTestId("engine-app-app-1");
    fireEvent.click(within(app).getByRole("button", { name: /New key/ }));
    const form = within(app).getByRole("form", { name: "New key for support-bot" });
    fireEvent.change(within(form).getByTestId("engine-key-name"), { target: { value: "ci" } });
    fireEvent.click(within(form).getByRole("checkbox", { name: "triggers:fire" }));
    fireEvent.click(within(form).getByRole("button", { name: "Create key" }));

    const notice = await within(app).findByTestId("engine-key-secret");
    expect(notice).toHaveTextContent(/You won't see this key again/);
    const secret = within(notice).getByTestId("engine-key-secret-value").textContent ?? "";
    expect(secret).toMatch(/^rlat_/);

    fireEvent.click(within(notice).getByRole("button", { name: "Copy key" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(secret));
    expect(await within(notice).findByRole("button", { name: "Copied" })).toBeInTheDocument();

    // The new key is listed by its prefix and scopes, never its secret.
    const rows = within(app).getAllByRole("listitem");
    const created = rows.find((r) => within(r).queryByText("ci"));
    expect(created).toBeDefined();
    expect(within(created!).getByText("runs:start, runs:read, triggers:fire")).toBeInTheDocument();
    expect(within(app).getByRole("list")).not.toHaveTextContent(secret);

    fireEvent.click(within(notice).getByRole("button", { name: /copied it/ }));
    expect(within(app).queryByTestId("engine-key-secret")).not.toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(secret);
  });

  it("revokes a key only once confirmed", async () => {
    renderPage();
    const live = await screen.findByTestId("engine-key-key-live");
    fireEvent.click(within(live).getByRole("button", { name: "Revoke key production" }));
    const dialog = screen.getByRole("dialog", { name: 'Revoke the key "production"?' });
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(within(live).getByTestId("engine-key-key-live-meta")).toHaveTextContent(/Expires/);

    fireEvent.click(within(live).getByRole("button", { name: "Revoke key production" }));
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Revoke key" }));
    await waitFor(() => expect(screen.getByTestId("engine-key-key-live-meta")).toHaveTextContent(/Revoked/));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("rotates a key once confirmed: the new secret is shown, and the old key is revoked", async () => {
    renderPage();
    const live = await screen.findByTestId("engine-key-key-live");
    fireEvent.click(within(live).getByRole("button", { name: "Rotate key production" }));
    const dialog = screen.getByRole("dialog", { name: 'Rotate the key "production"?' });
    expect(dialog).toHaveTextContent(/same name, scopes and expiry/);
    fireEvent.click(within(dialog).getByRole("button", { name: "Rotate key" }));

    const notice = await screen.findByTestId("engine-key-secret");
    expect(notice).toHaveTextContent(/rotated\. Copy the new key now/);
    await waitFor(() => expect(screen.getByTestId("engine-key-key-live-meta")).toHaveTextContent(/Revoked/));
    const rows = within(screen.getByTestId("engine-app-app-1")).getAllByRole("listitem");
    // The new key leads the list, with the old one's name and scopes.
    expect(rows[0]).toHaveTextContent("production");
    expect(rows[0]).toHaveTextContent("runs:start, runs:read");
    expect(rows[0]).not.toHaveTextContent("Revoked");
  });

  it("deletes an app once confirmed, naming how many live keys it revokes", async () => {
    renderPage();
    const app = await screen.findByTestId("engine-app-app-1");
    fireEvent.click(within(app).getByRole("button", { name: "Delete app support-bot" }));
    const dialog = screen.getByRole("dialog", { name: 'Delete the app "support-bot"?' });
    expect(dialog).toHaveTextContent(/revokes its 1 live key at once/);
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Delete app" }));
    });
    await waitFor(() => expect(screen.queryByTestId("engine-app-app-1")).not.toBeInTheDocument());
    expect(screen.getByTestId("engine-apps-empty")).toBeInTheDocument();
  });
});
