// Copyright (c) 2025 Reliant Labs

/**
 * Env teardown in the env header (control-plane unified-shell-and-projects.md,
 * Lifecycle, L1): the data choice on delete (explicit, never downgraded), a
 * bound domain sending the person to the Domains page (no combined unbind),
 * the storage note on Stop, and who may do what (D19).
 * Every wait is on an event (a call, an element), never a fixed sleep.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { IdentityNotEnabledReason } from "@/gen/controlplane/controlplane/v1/identity_pb";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import type { ForgeDomain } from "@/services/forge/domains";
import { serviceHandlers } from "@/test/serviceTransport";

const setEnvironmentRunState = vi.fn();
const deleteEnvironment = vi.fn();
const listDomains = vi.fn();
const unbindDomain = vi.fn();
const listRetainedDatabases = vi.fn();
const listIdentities = vi.fn();
const getIdentityStatus = vi.fn();
const beginEnvironmentDeletionStepUp = vi.fn();
const completeEnvironmentDeletionStepUp = vi.fn();
let role: string | null = "admin";

vi.mock("@/services/forge/cloudEnvs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/services/forge/cloudEnvs")>();
  return {
    ...actual,
    setEnvironmentRunState: (_transport: unknown, ...args: unknown[]) => setEnvironmentRunState(...args),
    deleteEnvironment: (_transport: unknown, ...args: unknown[]) => deleteEnvironment(...args),
    hasCloudControlPlane: () => true,
    listRetainedDatabases: (_transport: unknown, ...args: unknown[]) => listRetainedDatabases(...args),
  };
});

vi.mock("@/services/forge/domains", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/services/forge/domains")>();
  return {
    ...actual,
    hasControlPlane: () => true,
    listDomains: (_transport: unknown, ...args: unknown[]) => listDomains(...args),
    unbindDomain: (_transport: unknown, ...args: unknown[]) => unbindDomain(...args),
  };
});

vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => "org_1",
}));

vi.mock("@/hooks/useOrgs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/hooks/useOrgs")>();
  return {
    ...actual,
    useActiveOrg: () => ({
      orgs: [],
      active: role ? { id: "org_1", name: "Acme", slug: "acme", role, isOwner: role === "owner", isDefault: true } : null,
      activeOrgId: role ? "org_1" : null,
      defaultOrgId: "org_1",
      canSwitch: false,
      isLoading: false,
      error: null,
      select: () => {},
    }),
  };
});

import { EnvLifecycleControls } from "../EnvPage/EnvLifecycleControls";
import { useKeptDataChecks } from "../Overview/keptDataChecks";
import { forgeCloudKeys } from "@/hooks/forge-queries";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";

const STATUS: CloudEnvStatus = {
  verdict: "converged",
  currentPromotion: null,
  workloads: [
    { name: "api", tier: "backend", deployment_id: "dep_1", declared_run_state: "running", observed_state: "ready", verdict: "converged" },
    { name: "web", tier: "static", deployment_id: "dep_2", declared_run_state: "running", observed_state: "ready", verdict: "converged" },
    { name: "db", tier: "database", deployment_id: "dep_3", declared_run_state: "running", observed_state: "ready", verdict: "converged" },
  ],
};

function domain(id: string, hostname: string, environmentId: string | null): ForgeDomain {
  return {
    id,
    hostname,
    state: "live",
    origin: "external",
    requiredRecords: [],
    lastError: "",
    binding: environmentId ? { id: `b_${id}`, domainId: id, environmentId, target: "web", redirectTo: "" } : null,
  };
}

const DOMAIN_REFUSAL = new ConnectError(
  "that environment is still the target of custom domain(s) app.acme.dev; rebind or unbind them first (force does not override this)",
  Code.FailedPrecondition
);

let client: QueryClient;
let rerenderWith: (status: CloudEnvStatus) => void;
const onManageDomains = vi.fn();

function wrap(onDeleted = vi.fn(), status: CloudEnvStatus = STATUS) {
  client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const transport = mockTransport({
    ...serviceHandlers("IdentityService", { listIdentities, getIdentityStatus }),
    ...serviceHandlers("DeployService", { beginEnvironmentDeletionStepUp, completeEnvironmentDeletionStepUp }),
  });
  const scope = createTransportScope({ id: "env-teardown", transport, queryClient: client });
  const ui = (s: CloudEnvStatus) => (
    <TransportScopeProvider scope={scope}>
      <QueryClientProvider client={client}>
        <EnvLifecycleControls
          environmentId="env_1"
          envName="prod"
          project="shop"
          status={s}
          onDeleted={onDeleted}
          onManageDomains={onManageDomains}
        />
      </QueryClientProvider>
    </TransportScopeProvider>
  );
  const view = render(ui(status));
  rerenderWith = (next) => view.rerender(ui(next));
  return onDeleted;
}

/** Re-reads the kept-databases list, as a focus or an invalidation would. */
async function refetchRetained() {
  await act(async () => {
    await client.refetchQueries({ queryKey: forgeCloudKeys.retainedDatabases.all });
  });
}

function withDatabases(...names: string[]): CloudEnvStatus {
  return {
    ...STATUS,
    workloads: [
      ...STATUS.workloads.filter((w) => w.tier !== "database"),
      ...names.map((name, i) => ({
        name,
        tier: "database",
        deployment_id: `dep_db${i}`,
        declared_run_state: "running" as const,
        observed_state: "ready",
        verdict: "converged",
      })),
    ],
  };
}

function confirmButton() {
  return screen.getByTestId("delete-environment-confirm") as HTMLButtonElement;
}

/** No destructive or domain write was sent. */
function expectNoWrites() {
  expect(deleteEnvironment).not.toHaveBeenCalled();
  expect(unbindDomain).not.toHaveBeenCalled();
}

async function openDelete() {
  await userEvent.click(screen.getByTestId("env-danger-menu"));
  await userEvent.click(await screen.findByTestId("env-action-delete"));
  return screen.findByTestId("delete-environment-dialog");
}

async function typeName() {
  await userEvent.type(screen.getByTestId("delete-environment-confirm-input"), "prod");
}

beforeEach(() => {
  role = "admin";
  setEnvironmentRunState.mockReset().mockResolvedValue(undefined);
  deleteEnvironment.mockReset().mockResolvedValue(undefined);
  listDomains.mockReset().mockResolvedValue([domain("d_other", "other.acme.dev", "env_2")]);
  unbindDomain.mockReset().mockResolvedValue(undefined);
  onManageDomains.mockReset();
  listRetainedDatabases.mockReset().mockResolvedValue([]);
  listIdentities.mockReset().mockResolvedValue({ identities: [{ name: "identity", hasInstance: true }] });
  getIdentityStatus.mockReset().mockResolvedValue({ hasInstance: true, ownerEnvironmentId: "env_1" });
  beginEnvironmentDeletionStepUp.mockReset().mockResolvedValue({ sentTo: "a***@acme.dev", expiresAt: timestampFromMs(Date.now() + 10 * 60_000) });
  completeEnvironmentDeletionStepUp.mockReset().mockResolvedValue({ validUntil: timestampFromMs(Date.now() + 15 * 60_000) });
  useKeptDataChecks.setState({ checks: [] });
});

/** The Keep data option is enabled once the control plane is known to list kept databases. */
async function keepOffered() {
  await waitFor(() => expect((screen.getByTestId("delete-environment-data-keep") as HTMLInputElement).disabled).toBe(false));
}

describe("delete: what goes, what stays, and Keep data", () => {
  it("names what is deleted and what is kept", async () => {
    wrap(vi.fn(), {
      ...STATUS,
      workloads: STATUS.workloads.map((w) => (w.name === "web" ? { ...w, url: "https://shop-acme.reliantapps.dev" } : w)),
    });
    await openDelete();
    const removed = screen.getByTestId("delete-environment-removed").textContent ?? "";
    expect(removed).toContain("api, web, db");
    expect(removed).toContain("namespace");
    expect(removed).toContain("generated hostnames");
    expect(removed).toContain("https://shop-acme.reliantapps.dev");
    expect(removed).toContain("charges stop once the teardown finishes");
    const kept = screen.getByTestId("delete-environment-kept").textContent ?? "";
    expect(kept).toContain("Releases and their images");
    expect(kept).toContain("Custom domains");
  });

  // L3: a re-created environment does NOT get the old secrets back (design §11.3).
  it("says secrets must be set again, and never that a new environment gets them back", async () => {
    wrap();
    const dialog = await openDelete();
    expect(screen.getByTestId("delete-environment-removed").textContent).toContain(
      "A new prod does not get its secrets back: they have to be set again."
    );
    expect(screen.getByTestId("delete-environment-kept").textContent).not.toMatch(/secret/i);
    expect(dialog.textContent).not.toContain("gets them back");
  });

  it("destroys data only on an explicit Delete: nothing is preselected", async () => {
    const onDeleted = wrap();
    await openDelete();
    await keepOffered();
    expect((screen.getByTestId("delete-environment-data-delete") as HTMLInputElement).checked).toBe(false);
    expect((screen.getByTestId("delete-environment-data-keep") as HTMLInputElement).checked).toBe(false);
    await typeName();
    expect(confirmButton().disabled).toBe(true);
    await userEvent.click(confirmButton());
    expectNoWrites();

    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    expect(confirmButton().disabled).toBe(false);
    await userEvent.click(confirmButton());
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: false }));
    await waitFor(() => expect(onDeleted).toHaveBeenCalled());
  });

  it("Keep data sends keep_data and says the databases keep billing", async () => {
    wrap();
    await openDelete();
    const note = screen.getByTestId("delete-environment-data-note").textContent ?? "";
    expect(note).toContain("keep billing as storage");
    expect(note).toContain("Kept databases");
    await keepOffered();
    await userEvent.click(screen.getByTestId("delete-environment-data-keep"));
    await typeName();
    await userEvent.click(screen.getByTestId("delete-environment-confirm"));
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: true }));
    // Not trusted: the delete leaves a check that the databases get listed as kept.
    await waitFor(() =>
      expect(useKeptDataChecks.getState().checks).toEqual([
        expect.objectContaining({ environmentId: "env_1", envName: "prod", project: "shop", databases: ["db"] }),
      ])
    );
  });

  it("offers no Keep data when the control plane does not serve kept databases, and says why", async () => {
    listRetainedDatabases.mockRejectedValue(new ConnectError("not configured", Code.Unimplemented));
    wrap();
    await openDelete();
    const note = await screen.findByTestId("delete-environment-keep-unavailable");
    expect(note.getAttribute("data-reason")).toBe("unsupported");
    expect(note.textContent).toContain("Keep data isn't offered");
    expect(screen.getByTestId("delete-environment-data-note").textContent).toContain("deleted with it, data included");
    expect((screen.getByTestId("delete-environment-data-keep") as HTMLInputElement).disabled).toBe(true);
    await typeName();
    expect(confirmButton().disabled).toBe(true);
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await userEvent.click(screen.getByTestId("delete-environment-confirm"));
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: false }));
    expect(useKeptDataChecks.getState().checks).toEqual([]);
  });

  // Any failed read hides Keep data, not only a missing rpc: a kept database
  // this person cannot list could be neither confirmed nor purged here.
  it.each([
    ["PermissionDenied", Code.PermissionDenied, "no-access", "You can't view kept databases here."],
    ["Unauthenticated", Code.Unauthenticated, "no-access", "You can't view kept databases here."],
    ["Unavailable", Code.Unavailable, "unavailable", "Reliant couldn't check the kept databases. Try again."],
  ])("offers no Keep data when the kept-databases read fails with %s", async (_name, code, reason, copy) => {
    listRetainedDatabases.mockRejectedValue(new ConnectError("refused", code));
    wrap();
    await openDelete();
    // Unavailable is asked again a bounded number of times first.
    const note = await screen.findByTestId("delete-environment-keep-unavailable", {}, { timeout: 10_000 });
    expect(note.getAttribute("data-reason")).toBe(reason);
    expect(note.textContent).toContain("Keep data isn't offered");
    expect(note.textContent).toContain(copy);
    expect((screen.getByTestId("delete-environment-data-keep") as HTMLInputElement).disabled).toBe(true);
    // A refusal is the same answer on a retry: asked once. A transient failure: three times.
    expect(listRetainedDatabases).toHaveBeenCalledTimes(reason === "unavailable" ? 3 : 1);
    expect(!!screen.queryByTestId("delete-environment-keep-retry")).toBe(reason === "unavailable");

    await typeName();
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await userEvent.click(screen.getByTestId("delete-environment-confirm"));
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: false }));
    expect(useKeptDataChecks.getState().checks).toEqual([]);
  });

  it("offers Keep data again once an unavailable read succeeds on Check again", async () => {
    listRetainedDatabases.mockRejectedValue(new ConnectError("busy", Code.Unavailable));
    wrap();
    await openDelete();
    const note = await screen.findByTestId("delete-environment-keep-unavailable", {}, { timeout: 10_000 });
    expect(note.textContent).toContain("(busy)");
    listRetainedDatabases.mockResolvedValue([]);
    await userEvent.click(screen.getByTestId("delete-environment-keep-retry"));
    await keepOffered();
    expect(screen.queryByTestId("delete-environment-keep-unavailable")).toBeNull();
  });

  it("keeps Keep data disabled while the kept-databases read is loading", async () => {
    listRetainedDatabases.mockReturnValue(new Promise(() => {}));
    wrap();
    await openDelete();
    await waitFor(() => expect(listRetainedDatabases).toHaveBeenCalled());
    const keep = screen.getByTestId("delete-environment-data-keep") as HTMLInputElement;
    expect(keep.disabled).toBe(true);
    expect(screen.getByTestId("delete-environment-data-note").textContent).toContain("Checking whether");
  });

  it("asks nothing about data for an environment that runs no database", async () => {
    wrap(vi.fn(), { ...STATUS, workloads: STATUS.workloads.filter((w) => w.tier !== "database") });
    await openDelete();
    expect(screen.getByTestId("delete-environment-no-databases")).toBeTruthy();
    expect(screen.queryByTestId("delete-environment-data-keep")).toBeNull();
    await typeName();
    await userEvent.click(confirmButton());
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: false }));
  });
});

// L1: a selected Keep is never turned into a Delete. When what it was chosen
// against changes, the choice is void: nothing is sent until the person
// chooses again, and destroying data needs a fresh, explicit Delete.
describe("a chosen Keep is never downgraded", () => {
  async function chooseKeep() {
    await openDelete();
    await keepOffered();
    await userEvent.click(screen.getByTestId("delete-environment-data-keep"));
    await typeName();
    expect(confirmButton().disabled).toBe(false);
  }

  it.each([
    ["PermissionDenied", Code.PermissionDenied, "You can't view kept databases here."],
    ["Unavailable", Code.Unavailable, "Reliant couldn't check the kept databases."],
  ])("voids Keep when the kept-databases read then fails with %s", async (_name, code, copy) => {
    wrap();
    await chooseKeep();
    listRetainedDatabases.mockRejectedValue(new ConnectError("refused", code));
    await refetchRetained();

    const stale = await screen.findByTestId("delete-environment-choice-stale", {}, { timeout: 10_000 });
    expect(stale.getAttribute("data-kind")).toBe("keep");
    expect(stale.textContent).toContain("can't be honoured now");
    expect(stale.textContent).toContain(copy);
    expect(stale.textContent).toContain("Nothing has been deleted. Choose again.");
    expect(confirmButton().disabled).toBe(true);
    await userEvent.click(confirmButton());
    expect((screen.getByTestId("delete-environment-data-keep") as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByTestId("delete-environment-data-delete") as HTMLInputElement).checked).toBe(false);
    expectNoWrites();

    // Only a fresh, explicit Delete destroys the data.
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await userEvent.click(confirmButton());
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: false }));
  });

  it("voids Keep when the database inventory changes, and keeps it when chosen again", async () => {
    wrap();
    await chooseKeep();
    rerenderWith(withDatabases("db", "cache"));

    const stale = await screen.findByTestId("delete-environment-choice-stale");
    expect(stale.textContent).toContain("the databases this environment runs changed since you chose");
    expect(confirmButton().disabled).toBe(true);
    await userEvent.click(confirmButton());
    expectNoWrites();

    await userEvent.click(screen.getByTestId("delete-environment-data-keep"));
    await userEvent.click(confirmButton());
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: true }));
    expect(deleteEnvironment).not.toHaveBeenCalledWith("env_1", { keepData: false });
  });

  it("voids Keep when the inventory then shows no databases, rather than deleting", async () => {
    wrap();
    await chooseKeep();
    rerenderWith(withDatabases());
    expect(await screen.findByTestId("delete-environment-choice-stale")).toBeTruthy();
    // The choice stays on screen to be made again; it does not collapse to "no database to keep".
    expect(screen.queryByTestId("delete-environment-no-databases")).toBeNull();
    expect(confirmButton().disabled).toBe(true);
    await userEvent.click(confirmButton());
    expectNoWrites();
  });

  it("voids a Delete too when the inventory changes after it was chosen", async () => {
    wrap();
    await openDelete();
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await typeName();
    rerenderWith(withDatabases("db", "cache"));
    const stale = await screen.findByTestId("delete-environment-choice-stale");
    expect(stale.getAttribute("data-kind")).toBe("delete");
    await userEvent.click(confirmButton());
    expectNoWrites();
  });

  // The retry after a delete refused for a bound domain, once the person has
  // unbound some domains elsewhere ("partial unbind").
  it("retries a domain-refused delete with Keep still sent", async () => {
    deleteEnvironment.mockRejectedValueOnce(DOMAIN_REFUSAL);
    const onDeleted = wrap();
    await chooseKeep();
    await userEvent.click(confirmButton());
    await screen.findByTestId("delete-environment-domain-refusal");
    await userEvent.click(confirmButton());
    await waitFor(() => expect(onDeleted).toHaveBeenCalled());
    expect(deleteEnvironment.mock.calls).toEqual([
      ["env_1", { keepData: true }],
      ["env_1", { keepData: true }],
    ]);
    expect(unbindDomain).not.toHaveBeenCalled();
  });

  it("sends no retry of a domain-refused Keep delete once Keep can no longer be honoured", async () => {
    deleteEnvironment.mockRejectedValueOnce(DOMAIN_REFUSAL);
    wrap();
    await chooseKeep();
    await userEvent.click(confirmButton());
    await screen.findByTestId("delete-environment-domain-refusal");
    expect(deleteEnvironment).toHaveBeenCalledTimes(1);

    listRetainedDatabases.mockRejectedValue(new ConnectError("refused", Code.PermissionDenied));
    await refetchRetained();
    await screen.findByTestId("delete-environment-choice-stale");
    await userEvent.click(confirmButton());
    // Still only the first, refused, Keep request: no Delete was sent, no domain touched.
    expect(deleteEnvironment.mock.calls).toEqual([["env_1", { keepData: true }]]);
    expect(unbindDomain).not.toHaveBeenCalled();
  });
});

// L2: there is no combined "unbind domains and delete". The backend unbinds
// by domain id and a rebind updates the binding in place, so unbinding from
// here could take down a domain since rebound to another environment.
describe("delete with a custom domain bound", () => {
  it("lists the bound domains and sends the person to the Domains page; it never unbinds", async () => {
    listDomains.mockResolvedValue([
      domain("d_www", "www.acme.dev", "env_1"),
      domain("d_app", "app.acme.dev", "env_1"),
      domain("d_other", "other.acme.dev", "env_2"),
    ]);
    wrap();
    await openDelete();
    const bound = await screen.findByTestId("delete-environment-bound-domains");
    expect(bound.textContent).toContain("app.acme.dev");
    expect(bound.textContent).toContain("www.acme.dev");
    expect(bound.textContent).not.toContain("other.acme.dev");
    expect(bound.textContent).toContain("Unbind these domains on the Domains page");

    expect(screen.queryByText(/Unbind domains and delete/)).toBeNull();
    expect(confirmButton().textContent).toBe("Delete environment");
    await userEvent.click(screen.getByTestId("delete-environment-open-domains"));
    expect(onManageDomains).toHaveBeenCalledTimes(1);
    expect(unbindDomain).not.toHaveBeenCalled();
  });

  it("on a domain refusal, says to unbind on the Domains page and offers no combined action", async () => {
    // The dialog's own read missed the binding: the server's refusal reveals it.
    deleteEnvironment.mockRejectedValueOnce(DOMAIN_REFUSAL);
    const onDeleted = wrap();
    await openDelete();
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await typeName();
    await userEvent.click(confirmButton());

    const refusal = await screen.findByTestId("delete-environment-domain-refusal");
    expect(refusal.textContent).toContain("app.acme.dev");
    expect(refusal.textContent).toContain("Unbind these domains on the Domains page");
    expect(confirmButton().textContent).toBe("Delete environment");
    expect(screen.queryByText(/Unbind domains and delete/)).toBeNull();
    expect(screen.queryByTestId("delete-environment-progress")).toBeNull();
    expect(unbindDomain).not.toHaveBeenCalled();
    expect(onDeleted).not.toHaveBeenCalled();
  });
});

describe("who may do what", () => {
  it("disables Delete for a member, saying who can", async () => {
    role = "member";
    wrap();
    await userEvent.click(screen.getByTestId("env-danger-menu"));
    const item = await screen.findByTestId("env-action-delete");
    expect(item.getAttribute("aria-disabled")).toBe("true");
    expect(item.textContent).toContain("Owner or admin");
    await userEvent.click(item);
    expect(screen.queryByTestId("delete-environment-dialog")).toBeNull();
    // Stop stays: a member may hold deploy:write bound to this environment.
    expect((screen.getByTestId("env-action-stop") as HTMLButtonElement).disabled).toBe(false);
  });

  it("leaves Delete enabled while the role is unknown, and words a PermissionDenied", async () => {
    role = null;
    deleteEnvironment.mockRejectedValue(new ConnectError("insufficient role", Code.PermissionDenied));
    wrap();
    await openDelete();
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await typeName();
    await userEvent.click(screen.getByTestId("delete-environment-confirm"));
    const error = await screen.findByTestId("delete-environment-error");
    expect(error.textContent).toContain("Deleting an environment needs an org owner or admin.");
    expect(error.textContent).toContain("insufficient role");
  });

  it("words a refused Stop with the permission it needs", async () => {
    setEnvironmentRunState.mockRejectedValue(new ConnectError("missing deploy:write in target organization", Code.PermissionDenied));
    wrap();
    await userEvent.click(screen.getByTestId("env-action-stop"));
    await userEvent.click(screen.getByTestId("stop-environment-confirm"));
    const error = await screen.findByTestId("stop-environment-error");
    expect(error.textContent).toContain("Stopping or starting prod needs deploy:write on it.");
  });
});

describe("stop", () => {
  it("says storage keeps billing, without inventing an amount", async () => {
    wrap();
    await userEvent.click(screen.getByTestId("env-action-stop"));
    const note = screen.getByTestId("stop-environment-storage-note").textContent ?? "";
    expect(note).toContain("Storage keeps billing while it is stopped");
    expect(note).toContain("can't show that amount");
    expect(note).not.toMatch(/\$\d/);
  });
});

describe("delete: the users' sign-in accounts", () => {
  const MAY = "If this environment has sign-in, its users' accounts go too. They can be deleted 30 days from now, or earlier if the app is deleted. A new environment doesn't get them back.";
  const OWN = "The sign-in accounts of this app's users go too. They can be deleted 30 days from now, or earlier if the app is deleted. A new environment doesn't get them back.";
  const SHARED = "Other environments share this environment's sign-in accounts. The accounts stay while one of them does.";
  const NOT_KEPT = "Sign-in accounts are not kept with them.";
  const accounts = () => screen.queryByTestId("delete-environment-accounts")?.textContent ?? null;
  const dataNote = () => screen.getByTestId("delete-environment-data-note").textContent ?? "";

  it("names them first, and that Keep data does not keep them", async () => {
    wrap();
    await openDelete();
    await waitFor(() => expect(accounts()).toBe(OWN));
    expect(screen.getByTestId("delete-environment-removed").querySelector("li")?.textContent).toBe(OWN);
    await keepOffered();
    expect(dataNote()).toContain(NOT_KEPT);
  });

  it("gives the date once their period runs", async () => {
    const until = Date.parse("2026-12-30T10:15:00Z");
    getIdentityStatus.mockResolvedValue({ hasInstance: true, ownerEnvironmentId: "env_1", graceUntil: timestampFromMs(until) });
    wrap();
    await openDelete();
    await waitFor(() => expect(accounts()).toContain(`can be deleted from ${new Date(until).toLocaleString()}, or earlier`));
  });

  it("says they stay while another environment shares them", async () => {
    getIdentityStatus.mockResolvedValue({ hasInstance: true, ownerEnvironmentId: "env_1", sharerEnvironmentIds: ["env_2"] });
    wrap();
    await openDelete();
    await waitFor(() => expect(accounts()).toBe(SHARED));
    await keepOffered();
    expect(dataNote()).not.toContain(NOT_KEPT);
  });

  it.each([
    ["it declares no sign-in", { hasInstance: false, notEnabledReason: IdentityNotEnabledReason.NOT_DECLARED }],
    ["it uses another environment's", { hasInstance: true, ownerEnvironmentId: "env_2" }],
  ])("says nothing when %s", async (_, answer) => {
    getIdentityStatus.mockResolvedValue(answer);
    wrap();
    await openDelete();
    await waitFor(() => expect(accounts()).toBeNull());
    await keepOffered();
    expect(dataNote()).not.toContain(NOT_KEPT);
  });

  it.each([
    ["the list is refused", () => listIdentities.mockRejectedValue(new ConnectError("no", Code.PermissionDenied))],
    ["the status fails", () => getIdentityStatus.mockRejectedValue(new ConnectError("no", Code.Unavailable))],
    ["it has several identities", () => listIdentities.mockResolvedValue({ identities: [{ name: "a" }, { name: "b" }] })],
    ["no deployed shape says", () => getIdentityStatus.mockResolvedValue({ hasInstance: false, notEnabledReason: IdentityNotEnabledReason.NO_SHAPE })],
  ])("keeps the sentence that is true either way when %s", async (_, arrange) => {
    arrange();
    wrap();
    await openDelete();
    await waitFor(() => expect(client.isFetching({ predicate: (q) => JSON.stringify(q.queryKey).includes("IdentityService") })).toBe(0));
    expect(getIdentityStatus).toHaveBeenCalled();
    expect(accounts()).toBe(MAY);
  });

  it("deletes while the read is still out", async () => {
    listIdentities.mockReturnValue(new Promise(() => {}));
    getIdentityStatus.mockReturnValue(new Promise(() => {}));
    wrap();
    await openDelete();
    expect(accounts()).toBe(MAY);
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await typeName();
    expect(confirmButton().disabled).toBe(false);
    await userEvent.click(confirmButton());
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: false }));
  });
});

describe("delete: a protected environment asks for a code", () => {
  const refusal = (reason: string, message: string) =>
    new ConnectError(message, Code.FailedPrecondition, new Headers({ "x-forge-error-reason": reason }));
  const CODE_REQUIRED = refusal("environment_deletion_step_up_required", 'environment "prod" is protected');

  /** Asks to delete prod, data included unless `data` is "keep". */
  async function askToDelete(data: "delete" | "keep" = "delete") {
    await openDelete();
    if (data === "keep") await keepOffered();
    await userEvent.click(screen.getByTestId(`delete-environment-data-${data}`));
    await typeName();
    await userEvent.click(confirmButton());
  }

  async function typeCode() {
    await userEvent.click(await screen.findByTestId("step-up-send"));
    await userEvent.type(await screen.findByTestId("step-up-code"), "abcde-fghjk");
  }

  it("emails a code only when asked, then sends the same delete again", async () => {
    deleteEnvironment.mockRejectedValueOnce(CODE_REQUIRED);
    const onDeleted = wrap();
    await askToDelete("keep");

    expect(await screen.findByTestId("step-up-intro")).toHaveTextContent("prod is protected. Deleting it needs a one-time code");
    expect(screen.queryByTestId("delete-environment-error")).toBeNull();
    expect(beginEnvironmentDeletionStepUp).not.toHaveBeenCalled();

    await typeCode();
    expect(screen.getByTestId("step-up-sent")).toHaveTextContent("prod is deleted as soon as the code is confirmed.");
    expect(deleteEnvironment).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByTestId("step-up-confirm"));

    await waitFor(() => expect(onDeleted).toHaveBeenCalledTimes(1));
    expect(beginEnvironmentDeletionStepUp.mock.calls[0]![0]).toMatchObject({ environmentId: "env_1" });
    expect(completeEnvironmentDeletionStepUp.mock.calls[0]![0]).toMatchObject({ environmentId: "env_1", code: "abcde-fghjk" });
    expect(deleteEnvironment.mock.calls).toEqual([
      ["env_1", { keepData: true }],
      ["env_1", { keepData: true }],
    ]);
  });

  it("goes back to the filled-in dialog on Cancel, with nothing deleted", async () => {
    deleteEnvironment.mockRejectedValue(CODE_REQUIRED);
    const onDeleted = wrap();
    await askToDelete();
    await userEvent.click(await screen.findByTestId("step-up-cancel"));

    await waitFor(() => expect(screen.queryByTestId("step-up")).toBeNull());
    expect((screen.getByTestId("delete-environment-confirm-input") as HTMLInputElement).value).toBe("prod");
    expect(screen.queryByTestId("delete-environment-error")).toBeNull();
    expect(screen.queryByTestId("delete-environment-code-lapsed")).toBeNull();
    expect(deleteEnvironment).toHaveBeenCalledTimes(1);
    expect(onDeleted).not.toHaveBeenCalled();
  });

  it("says so when the delete is refused again after the code, and asks for a new one on the next delete", async () => {
    deleteEnvironment.mockRejectedValue(CODE_REQUIRED);
    const onDeleted = wrap();
    await askToDelete();
    await typeCode();
    await userEvent.click(screen.getByTestId("step-up-confirm"));

    expect(await screen.findByTestId("delete-environment-code-lapsed")).toHaveTextContent(
      "The code was no longer valid for this delete. Nothing was deleted. Delete again to get a new code."
    );
    await waitFor(() => expect(screen.queryByTestId("step-up")).toBeNull());
    expect(deleteEnvironment).toHaveBeenCalledTimes(2);
    expect(onDeleted).not.toHaveBeenCalled();

    await userEvent.click(confirmButton());
    expect(await screen.findByTestId("step-up-intro")).toBeInTheDocument();
    await userEvent.click(screen.getByTestId("step-up-cancel"));
    await waitFor(() => expect(screen.queryByTestId("step-up")).toBeNull());
    expect(screen.queryByTestId("delete-environment-code-lapsed")).toBeNull();
    expect(deleteEnvironment).toHaveBeenCalledTimes(3);
  });

  it("sends nothing after the code when the databases changed meanwhile, and asks again", async () => {
    deleteEnvironment.mockRejectedValueOnce(CODE_REQUIRED);
    const onDeleted = wrap();
    await askToDelete();
    await typeCode();
    rerenderWith(withDatabases("db", "orders"));
    await userEvent.click(screen.getByTestId("step-up-confirm"));

    expect(await screen.findByTestId("delete-environment-choice-stale")).toHaveTextContent("Nothing has been deleted. Choose again.");
    await waitFor(() => expect(screen.queryByTestId("step-up")).toBeNull());
    expect(deleteEnvironment).toHaveBeenCalledTimes(1);
    expect(onDeleted).not.toHaveBeenCalled();
  });

  it("says who can delete it when the person can't be sent a code", async () => {
    deleteEnvironment.mockRejectedValue(CODE_REQUIRED);
    beginEnvironmentDeletionStepUp.mockRejectedValue(new ConnectError("not an admin", Code.PermissionDenied));
    wrap();
    await askToDelete();
    await userEvent.click(await screen.findByTestId("step-up-send"));

    expect(await screen.findByTestId("step-up-failed")).toHaveTextContent("only an organization owner or admin can delete it. Nothing was deleted.");
  });

  it("asks for no code when another step-up is missing, and shows the refusal", async () => {
    deleteEnvironment.mockRejectedValue(refusal("step_up_required", "a step-up is needed"));
    wrap();
    await askToDelete();

    expect(await screen.findByTestId("delete-environment-error")).toHaveTextContent("a step-up is needed");
    expect(screen.queryByTestId("step-up")).toBeNull();
  });

  it("deletes with one call, and no other, when the control plane asks for no code", async () => {
    const onDeleted = wrap();
    await askToDelete();

    await waitFor(() => expect(onDeleted).toHaveBeenCalledTimes(1));
    expect(deleteEnvironment.mock.calls).toEqual([["env_1", { keepData: false }]]);
    expect(beginEnvironmentDeletionStepUp).not.toHaveBeenCalled();
    expect(completeEnvironmentDeletionStepUp).not.toHaveBeenCalled();
  });

  // A workload that states no tier: what runs there is not known yet.
  const LOADING: CloudEnvStatus = { ...STATUS, workloads: [{ ...STATUS.workloads[0]!, tier: "" }] };

  it.each([
    ["changed", STATUS, withDatabases("db", "orders"), "changed since you chose"],
    ["were only loaded", LOADING, STATUS, "have only been loaded now"],
  ])("asks for the choice again, and for no code, when the databases %s while the delete was on its way", async (_name, before, after, why) => {
    let refuse: (err: unknown) => void = () => {};
    deleteEnvironment.mockImplementationOnce(() => new Promise((_, reject) => (refuse = reject)));
    wrap(vi.fn(), before);
    await askToDelete("keep");
    rerenderWith(after);
    await act(async () => refuse(CODE_REQUIRED));

    await waitFor(() => expect(screen.getByTestId("delete-environment-confirm-input")).toBeEnabled());
    expect(screen.queryByTestId("step-up")).toBeNull();
    expect(screen.getByTestId("delete-environment-choice-stale")).toHaveTextContent(
      `You chose Keep data, but the databases this environment runs ${why}. Nothing has been deleted. Choose again.`
    );
  });

  it("doesn't claim that nothing was deleted while the delete is on its way, or once it timed out", async () => {
    let fail: (err: unknown) => void = () => {};
    deleteEnvironment.mockImplementationOnce(() => new Promise((_, reject) => (fail = reject)));
    wrap(vi.fn(), LOADING);
    await askToDelete();
    rerenderWith(STATUS);
    expect(screen.queryByTestId("delete-environment-choice-stale")).toBeNull();

    await act(async () => fail(new ConnectError("DeleteEnvironment timed out", Code.DeadlineExceeded)));
    const stale = await screen.findByTestId("delete-environment-choice-stale");
    expect(stale).toHaveTextContent("have only been loaded now. Choose again.");
    expect(stale).not.toHaveTextContent("Nothing has been deleted");
    expect(screen.getByTestId("delete-environment-error")).toHaveTextContent("timed out");
  });

  it("leaves the code panel when the databases are loaded while it is open, and deletes once chosen again", async () => {
    deleteEnvironment.mockRejectedValueOnce(CODE_REQUIRED);
    const onDeleted = wrap(vi.fn(), LOADING);
    await askToDelete();
    await screen.findByTestId("step-up-intro");
    rerenderWith(STATUS);

    await waitFor(() => expect(screen.queryByTestId("step-up")).toBeNull());
    expect(screen.getByTestId("delete-environment-choice-stale")).toHaveTextContent(
      "You chose Delete the data, but the databases this environment runs have only been loaded now. Nothing has been deleted. Choose again."
    );
    expect(beginEnvironmentDeletionStepUp).not.toHaveBeenCalled();
    expect(deleteEnvironment).toHaveBeenCalledTimes(1);
    expect(confirmButton().disabled).toBe(true);

    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    await userEvent.click(confirmButton());
    await waitFor(() => expect(onDeleted).toHaveBeenCalledTimes(1));
  });
});
