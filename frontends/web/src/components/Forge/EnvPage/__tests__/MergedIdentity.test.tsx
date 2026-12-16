// Copyright (c) 2026 Reliant Labs

/**
 * Sign-in over a SET of apps (hooks/appSet.tsx) whose members each run a
 * sign-in service: one Users list over every instance, totals summed, each
 * row's verbs on its own instance, and Invite asking which app.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { AppSetProvider, mergeLiveEnvs, type AppSetValue } from "@/hooks/appSet";
import { fakeCurrentOrgId, IdentityFakeScope, type IdentityFakes } from "@/test/identityTransport";
import type { IdentityStatus, IdentityUsersPage } from "@/services/controlPlane/identity/api";
import type { LiveEnv } from "@/services/forge/live";

import { rowItem } from "./identityRowMenu";
import { MergedIdentity } from "../IdentityTab";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn(), info: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: () => fakeCurrentOrgId(),
}));

const NOW = Date.now();

const status = (envId: string): IdentityStatus =>
  ({
    hasInstance: true,
    state: "ready",
    issuer: `https://${envId}.reliantidentity.com`,
    domain: `${envId}.reliantidentity.com`,
    public: false,
    adopted: false,
    apps: [],
    deliveries: [],
    ownerEnvironmentId: envId,
    sharerEnvironmentIds: [],
    lastReconciledAtMs: NOW,
    nextAttemptAtMs: null,
    lastError: "",
    failures: 0,
    graceUntilMs: null,
    exportUrlAvailable: false,
    refused: "",
    callerCanManage: true,
    exportEnabled: false,
    mailDelivery: "smtp",
    notEnabledReason: "unknown",
    notEnabledMessage: "",
    ownerEnvironment: null,
    sharerEnvironments: [],
  }) as unknown as IdentityStatus;

const page = (userId: string, email: string, createdAtMs: number, total: number): IdentityUsersPage => ({
  users: [{ userId, email, displayName: "", state: "active", roles: [], createdAtMs, lastSignInAtMs: null }],
  nextPageToken: "",
  totalSize: total,
  reportsSignIns: true,
  roles: [{ key: "viewer", displayName: "Viewer", group: "", declared: false }],
});

function fakeApi(): IdentityFakes {
  return {
    currentOrgId: vi.fn(async () => "org-a"),
    getStatus: vi.fn(async (_org: string, envId: string) => status(envId)),
    listUsers: vi.fn(async (_org: string, envId: string) => (envId === "shop-prod" ? page("u-alice", "alice@shop.test", NOW - 1000, 10) : page("u-bob", "bob@blog.test", NOW, 5))),
    inviteUser: vi.fn(async () => ({ userId: "u-new", created: true, code: null })),
    setUserRoles: vi.fn(async () => null),
    sendPasswordReset: vi.fn(async () => null),
    lockUser: vi.fn(async () => {}),
    unlockUser: vi.fn(async () => {}),
    deleteUser: vi.fn(async () => {}),
    revokeSessions: vi.fn(async () => 1),
    getExportURL: vi.fn(async () => ({ url: "https://signed.example/x", expiresAtMs: NOW })),
    requestExport: vi.fn(async () => ({ url: "https://signed.example/x", expiresAtMs: NOW })),
  };
}

const env = (project: string): LiveEnv => ({ id: `${project}-prod`, name: "prod", project, kind: "persistent", holds: [] }) as unknown as LiveEnv;

function setOf(apps: string[]): AppSetValue {
  const naming = { workloads: new Map(), versions: new Map() };
  const merged = mergeLiveEnvs("shop", apps.map((app) => ({ app, envs: [env(app)] })), naming);
  return {
    focus: "shop",
    members: apps.map((app) => ({ app, name: app, key: `p-${app}`, projectId: `p-${app}` })),
    beyondCap: 0,
    appOfEnv: merged.appOfEnv,
    membersOfEnv: merged.membersOfEnv,
    liveView: {} as never,
    naming,
  };
}

beforeEach(() => {
  for (const fn of Object.values(toasts)) fn.mockReset();
});

describe("MergedIdentity", () => {
  it("lists every instance's people as one list, and each row's verbs act on its own instance", async () => {
    const api = fakeApi();
    render(
      <IdentityFakeScope fakes={api}>
        <AppSetProvider value={setOf(["shop", "blog"])}>
          <MergedIdentity
            envName="prod"
            layout="users"
            instances={[
              { envId: "shop-prod", app: "shop", status: status("shop-prod") },
              { envId: "blog-prod", app: "blog", status: status("blog-prod") },
            ]}
          />
        </AppSetProvider>
      </IdentityFakeScope>
    );
    const bob = await screen.findByTestId("identity-user-blog-prod/u-bob");
    expect(screen.getByTestId("identity-user-shop-prod/u-alice")).toBeInTheDocument();
    expect(screen.getAllByTestId("identity-users-panel")).toHaveLength(1);
    expect(screen.getByTestId("identity-users-total")).toHaveTextContent("15 users");

    await userEvent.click(await rowItem(bob, "Lock"));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Lock user" }));
    await waitFor(() => expect(api.lockUser).toHaveBeenCalledWith("org-a", "blog-prod", "u-bob"));

    const invite = screen.getByTestId("identity-invite");
    await userEvent.selectOptions(within(invite).getByRole("combobox"), "blog");
    await userEvent.type(within(screen.getByTestId("identity-invite")).getByTestId("identity-invite-email"), "carol@blog.test");
    await userEvent.click(within(screen.getByTestId("identity-invite")).getByRole("button", { name: /Send invitation/ }));
    await waitFor(() => expect(api.inviteUser).toHaveBeenCalledWith("org-a", "blog-prod", expect.objectContaining({ email: "carol@blog.test" })));
  });
});
