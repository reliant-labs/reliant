/**
 * Settings › Members › Permissions over the real generated AccessTokenService
 * client on a mock transport, so what is asserted is the wire request the
 * control plane receives.
 *
 * Pinned:
 *   - one ListOrgMemberGrants renders the people and the selected person's
 *     extra access, each environment named by its app (four apps each have a
 *     `dev`), protected ones marked, local ones folded, an environment with no
 *     app (or from a server that sends none) under "No app recorded";
 *   - every save sends the member's COMPLETE environment_grants set, also when
 *     only an org-wide permission moved and also when it is empty (unset means
 *     "leave environments alone", which a client showing them must never say);
 *   - a level swaps its scopes for another's and keeps the extras, says what
 *     a change takes away before saving it, and is not offered when it holds
 *     a scope the caller cannot grant;
 *   - what the caller cannot grant (org-wide or on that environment) is
 *     disabled and says why; owners and admins are read-only, and an owner
 *     missing some of the role's permissions is told which;
 *   - a refusal is rolled back and explained in words;
 *   - someone holding only environment-bound grants is told they also need an
 *     org-wide read to use them from forge.
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { DeployEnvironmentKind } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import type { UpdateOrgMemberGrantsRequest } from "@/gen/controlplane/services/access_token/v1/access_token_pb";

import { MemberPermissions } from "../MemberPermissions";

const ENV_SCOPES = ["deploy:write", "secret:write", "db:query", "storage:read", "deploy:config:read", "changes:read"];
const ADMIN_SET = [
  "deploy:read", "deploy:write", "deploy:config:read", "secret:read", "secret:write",
  "domain:read", "domain:write", "db:query", "storage:read", "obs:write", "billing:read",
  "cluster:manage", "token:read", "token:write", "identity:read", "identity:manage",
  "events:read", "admin:read", "runbooks:review", "status:write", "vuln:read", "sbom:write",
  "tests:read", "changes:read", "changes:write",
];
const DEVELOPER = [
  "deploy:read", "deploy:write", "domain:read", "obs:write", "events:read", "admin:read", "runbooks:review",
  "status:write", "vuln:read", "sbom:write", "tests:read", "changes:read", "changes:write",
];

type Member = { userId: string; email: string; role: string; scopes: string[]; environmentGrants: { environmentId: string; scopes: string[] }[] };

function grants(overrides: { grantable?: string[]; prodGrantable?: string[]; members?: Member[] } = {}) {
  const env = (id: string, project: string, name: string, extra: Record<string, unknown> = {}) => ({
    id, project, name, protected: false, kind: DeployEnvironmentKind.PERSISTENT, grantable: ENV_SCOPES, ...extra,
  });
  return {
    members: overrides.members ?? [
      { userId: "u-admin", email: "admin@example.test", role: "admin", scopes: ADMIN_SET, environmentGrants: [] },
      {
        userId: "u-dev",
        email: "dev@example.test",
        role: "member",
        scopes: ["deploy:read"],
        environmentGrants: [{ environmentId: "env-prod", scopes: ["deploy:write"] }],
      },
      {
        userId: "u-rm",
        email: "rm@example.test",
        role: "member",
        scopes: [],
        environmentGrants: [{ environmentId: "env-prod", scopes: ["deploy:write"] }],
      },
    ],
    grantable: overrides.grantable ?? ADMIN_SET,
    environments: [
      env("env-cp-dev", "control-plane", "dev"),
      env("env-prod", "shop", "prod", { protected: true, grantable: overrides.prodGrantable ?? ENV_SCOPES }),
      env("env-staging", "shop", "staging"),
      env("env-shop-dev", "shop", "dev"),
      env("env-laptop", "shop", "alex-laptop", { kind: DeployEnvironmentKind.LOCAL }),
      // Recorded before environments carried their app.
      env("env-legacy", "", "dev", { kind: DeployEnvironmentKind.UNSPECIFIED }),
    ],
    environmentScopes: ENV_SCOPES,
  };
}

type Update = (req: UpdateOrgMemberGrantsRequest) => unknown;

function setup(list = grants(), update?: Update) {
  const calls: UpdateOrgMemberGrantsRequest[] = [];
  const echo: Update = (req) => ({
    member: {
      userId: req.userId,
      email: `${req.userId}@echo`,
      role: "member",
      scopes: req.scopes,
      environmentGrants: req.environmentGrants?.environments ?? [],
    },
  });
  setTransport(
    mockTransport({
      "AccessTokenService.ListOrgMemberGrants": { response: list },
      "AccessTokenService.UpdateOrgMemberGrants": (req: unknown) => {
        calls.push(req as UpdateOrgMemberGrantsRequest);
        return (update ?? echo)(req as UpdateOrgMemberGrantsRequest);
      },
    }),
  );
  render(<MemberPermissions embedded />);
  return { calls };
}

const box = (name: string) => screen.getByRole("checkbox", { name });
// A disabled box cannot take focus, so the tooltip describes its wrapper.
const reasonFor = (el: HTMLElement) => el.closest("[aria-describedby]") as HTMLElement;
const envGrantsOf = (req: UpdateOrgMemberGrantsRequest) =>
  Object.fromEntries((req.environmentGrants?.environments ?? []).map((e) => [e.environmentId, [...e.scopes].sort()]));
const pick = (userId: string) => fireEvent.click(screen.getByTestId(`permissions-row-${userId}`));
const openAccess = (envLabel: string, email = "dev@example.test") =>
  fireEvent.click(screen.getByRole("button", { name: new RegExp(`^Access on ${envLabel} for ${email}`) }));
const showIndividual = () => fireEvent.click(screen.getByRole("button", { name: /Show individual permissions/ }));
/** "Add app or environment", search, and pick the option named `name` in group `app`. */
async function addEnvironment(search: string, app: string, name: string) {
  fireEvent.click(screen.getByRole("button", { name: "Add app or environment" }));
  const input = await screen.findByRole("combobox", { name: "Search apps and environments" });
  fireEvent.change(input, { target: { value: search } });
  const group = screen.getByRole("group", { name: app });
  fireEvent.click(within(group).getByRole("option", { name }));
}
const levelSelect = (email = "dev@example.test") => screen.getByRole("combobox", { name: `Org-wide level for ${email}` });

beforeEach(() => {
  setTransport(null);
  useActiveOrgStore.setState({ userId: "u-admin", chosenId: "org-a", effectiveId: "org-a" });
});

describe("MemberPermissions: people and their extra access", () => {
  it("renders the selected member's extra access by app and environment from one load", async () => {
    setup();
    await screen.findByTestId("permissions-member-u-dev");

    // dev holds something beyond org-wide in one app.
    expect(screen.getByTestId("permissions-row-u-dev")).toHaveTextContent("extra access in 1 app");
    const prod = screen.getByTestId("permissions-env-env-prod");
    expect(prod).toHaveTextContent("shop");
    expect(prod).toHaveTextContent("prod");
    expect(prod).toHaveTextContent("Deploy and promote");
    expect(within(prod).getByText("protected")).toBeInTheDocument();
    // Only the environments with a grant get a row.
    expect(screen.queryByTestId("permissions-env-env-staging")).toBeNull();

    openAccess("shop/prod");
    expect(box("dev@example.test on shop/prod: deploy:write")).toBeChecked();
    expect(box("dev@example.test on shop/prod: secret:write")).not.toBeChecked();
    // Only the bindable scopes get an environment box.
    expect(screen.queryByRole("checkbox", { name: "dev@example.test on shop/prod: token:write" })).toBeNull();
    // Org-wide boxes read from their own field.
    showIndividual();
    expect(box("dev@example.test deploy:read")).toBeChecked();
    expect(box("dev@example.test deploy:write")).not.toBeChecked();
  });

  it("names every environment by its app, folds local ones, and puts one with no app under No app recorded", async () => {
    setup(grants({
      members: [{
        userId: "u-dev",
        email: "dev@example.test",
        role: "member",
        scopes: ["deploy:read"],
        environmentGrants: ["env-cp-dev", "env-shop-dev", "env-legacy", "env-laptop"].map((environmentId) => ({ environmentId, scopes: ["db:query"] })),
      }],
    }));
    await screen.findByTestId("permissions-member-u-dev");

    // Three environments called `dev`, each told apart by its app.
    expect(screen.getByTestId("permissions-env-env-cp-dev")).toHaveTextContent(/control-plane\s*dev/);
    expect(screen.getByTestId("permissions-env-env-shop-dev")).toHaveTextContent(/shop\s*dev/);
    expect(screen.getByTestId("permissions-env-env-legacy")).toHaveTextContent("No app recorded");
    // Sensitive scopes say so where they are granted.
    expect(within(screen.getByTestId("permissions-env-env-cp-dev")).getByText("sensitive")).toBeInTheDocument();
    // The local environment is folded away until asked for.
    expect(screen.queryByTestId("permissions-env-env-laptop")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Local dev environments (1)" }));
    expect(screen.getByTestId("permissions-env-env-laptop")).toHaveTextContent("alex-laptop");
    // control-plane, shop and the unrecorded app (local shop counts as shop).
    expect(screen.getByTestId("permissions-row-u-dev")).toHaveTextContent("extra access in 3 apps");
  });

  it("reads an older server's environments, with no app or kind, as No app recorded", async () => {
    const list = grants();
    list.environments = list.environments.map(({ project: _project, kind: _kind, ...rest }) => rest) as never;
    setup(list);
    await screen.findByTestId("permissions-member-u-dev");
    const prod = screen.getByTestId("permissions-env-env-prod");
    expect(prod).toHaveTextContent("No app recorded");
    openAccess("prod");
    expect(box("dev@example.test on prod: deploy:write")).toBeChecked();
  });

  it("adds an app or environment found by its app's name, saving it once a permission is ticked", async () => {
    const { calls } = setup();
    await screen.findByTestId("permissions-member-u-dev");

    fireEvent.click(screen.getByRole("button", { name: "Add app or environment" }));
    const input = await screen.findByRole("combobox", { name: "Search apps and environments" });
    fireEvent.change(input, { target: { value: "control" } });
    expect(screen.getByRole("group", { name: "control-plane" })).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "shop" })).toBeNull();
    fireEvent.click(within(screen.getByRole("group", { name: "control-plane" })).getByRole("option", { name: "dev" }));

    // The row is there, open, and nothing is saved until something is ticked.
    expect(screen.getByTestId("permissions-env-env-cp-dev")).toHaveTextContent("Same as org-wide");
    expect(calls).toHaveLength(0);
    fireEvent.click(box("dev@example.test on control-plane/dev: db:query"));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect(envGrantsOf(calls[0])).toEqual({ "env-prod": ["deploy:write"], "env-cp-dev": ["db:query"] });
  });

  it("saves an environment toggle with the member's complete set", async () => {
    const { calls } = setup();
    await screen.findByTestId("permissions-member-u-dev");

    await addEnvironment("staging", "shop", "staging");
    fireEvent.click(box("dev@example.test on shop/staging: secret:write"));

    await waitFor(() => expect(calls).toHaveLength(1));
    const req = calls[0];
    expect(req.orgId).toBe("org-a");
    expect(req.userId).toBe("u-dev");
    expect(req.scopes).toEqual(["deploy:read"]);
    // The untouched prod grant travels with the new staging one.
    expect(envGrantsOf(req)).toEqual({ "env-prod": ["deploy:write"], "env-staging": ["secret:write"] });
    expect(box("dev@example.test on shop/staging: secret:write")).toBeChecked();
  });

  it("sends environment_grants on an org-wide change too, so nothing bound is dropped", async () => {
    const { calls } = setup();
    await screen.findByTestId("permissions-member-u-dev");

    showIndividual();
    fireEvent.click(box("dev@example.test secret:read"));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect([...calls[0].scopes].sort()).toEqual(["deploy:read", "secret:read"]);
    expect(envGrantsOf(calls[0])).toEqual({ "env-prod": ["deploy:write"] });
  });

  it("revoking the last environment grant sends an empty set, never an unset one", async () => {
    const { calls } = setup();
    await screen.findByTestId("permissions-member-u-dev");

    openAccess("shop/prod");
    fireEvent.click(box("dev@example.test on shop/prod: deploy:write"));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].environmentGrants).toBeDefined();
    expect(calls[0].environmentGrants?.environments).toEqual([]);
    await waitFor(() => expect(box("dev@example.test on shop/prod: deploy:write")).not.toBeChecked());
  });

  it("removes an environment's extra access with its row", async () => {
    const { calls } = setup();
    await screen.findByTestId("permissions-member-u-dev");

    fireEvent.click(screen.getByRole("button", { name: "Remove extra access on shop/prod for dev@example.test" }));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].scopes).toEqual(["deploy:read"]);
    expect(calls[0].environmentGrants?.environments).toEqual([]);
    await waitFor(() => expect(screen.queryByTestId("permissions-env-env-prod")).toBeNull());
  });

  it("shows a permission held org-wide as covering the environment", async () => {
    setup(grants({
      members: [{
        userId: "u-dev", email: "dev@example.test", role: "member", scopes: ["deploy:read", "deploy:write"],
        environmentGrants: [{ environmentId: "env-prod", scopes: ["deploy:write"] }],
      }],
    }));
    await screen.findByTestId("permissions-member-u-dev");
    // The stored grant stays visible: an org-wide change could make it matter.
    expect(screen.getByTestId("permissions-env-env-prod")).toHaveTextContent("Same as org-wide");
    openAccess("shop/prod");
    const held = box("dev@example.test on shop/prod: deploy:write");
    expect(held).toBeChecked();
    expect(held).toBeDisabled();
    expect(reasonFor(held)).toHaveAccessibleDescription(/Held org-wide, which covers shop\/prod/);
  });

  it("disables what the caller cannot grant, org-wide or on one environment, and says why", async () => {
    setup(grants({
      grantable: ADMIN_SET.filter((s) => s !== "cluster:manage" && s !== "secret:write"),
      prodGrantable: ["deploy:write"],
    }));
    await screen.findByTestId("permissions-member-u-dev");

    showIndividual();
    const orgWide = box("dev@example.test cluster:manage");
    expect(orgWide).toBeDisabled();
    expect(reasonFor(orgWide)).toHaveAccessibleDescription(/can't grant cluster:manage: you can only grant what you hold yourself/);

    openAccess("shop/prod");
    const onProd = box("dev@example.test on shop/prod: secret:write");
    expect(onProd).toBeDisabled();
    expect(reasonFor(onProd)).toHaveAccessibleDescription(/can't grant secret:write on shop\/prod: you hold it neither org-wide nor on shop\/prod/);
    expect(box("dev@example.test on shop/prod: deploy:write")).not.toBeDisabled();

    // The same scope stays grantable where the caller holds it.
    await addEnvironment("staging", "shop", "staging");
    expect(box("dev@example.test on shop/staging: secret:write")).not.toBeDisabled();
  });

  it("shows owners and admins read-only: their set follows the role", async () => {
    setup();
    await screen.findByTestId("permissions-member-u-dev");
    pick("u-admin");
    const panel = screen.getByTestId("permissions-member-u-admin");
    expect(within(panel).getByTestId("permissions-role-card")).toHaveTextContent(/Admin: permissions follow the role/);
    expect(within(panel).queryByRole("combobox", { name: /Org-wide level/ })).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Add app or environment" })).toBeNull();
    showIndividual();
    const boxes = within(panel).getAllByRole("checkbox");
    expect(boxes.length).toBeGreaterThan(0);
    for (const b of boxes) expect(b).toBeDisabled();
    expect(reasonFor(box("admin@example.test token:write"))).toHaveAccessibleDescription(/Admins' permissions follow their role/);
  });

  it("says what an owner is missing instead of claiming every permission", async () => {
    const all = [...ADMIN_SET, "secret:use", "obs:content:read", "admin:invoke", "status:publish", "changes:launch"];
    setup(grants({
      members: [
        { userId: "u-owner", email: "owner@example.test", role: "owner", scopes: all.filter((s) => !["admin:read", "admin:invoke", "events:read"].includes(s)), environmentGrants: [] },
        { userId: "u-whole", email: "whole@example.test", role: "owner", scopes: all, environmentGrants: [] },
      ],
    }));
    await screen.findByTestId("permissions-member-u-owner");
    expect(screen.getByTestId("permissions-row-u-owner")).toHaveTextContent("Owner · missing 3 permissions");
    expect(screen.getByTestId("permissions-row-u-whole")).toHaveTextContent("Owner · every permission");
    const missing = screen.getByTestId("permissions-role-missing");
    for (const scope of ["admin:read", "admin:invoke", "events:read"]) expect(missing).toHaveTextContent(scope);
    expect(missing).toHaveTextContent("Read admin actions");
    expect(missing).not.toHaveTextContent("deploy:write");
  });

  it("disables everything for a caller without token:write", async () => {
    setup(grants({ grantable: ["deploy:read"] }));
    await screen.findByTestId("permissions-member-u-dev");
    expect(screen.queryByRole("button", { name: "Add app or environment" })).toBeNull();
    openAccess("shop/prod");
    const b = box("dev@example.test on shop/prod: deploy:write");
    expect(b).toBeDisabled();
    expect(reasonFor(b)).toHaveAccessibleDescription(/needs token:write/);
    expect(screen.getByText(/only.*view/i)).toBeInTheDocument();
  });

  it("rolls back a refused grant and names the permission the caller lacks", async () => {
    const { calls } = setup(grants(), () => {
      throw new ConnectError(
        "your organization permissions do not include secret:write; ask an organization admin to grant it",
        Code.PermissionDenied,
        { "x-forge-error-reason": "scope_missing", "x-forge-error-scopes": "secret:write" },
      );
    });
    await screen.findByTestId("permissions-member-u-dev");

    await addEnvironment("staging", "shop", "staging");
    fireEvent.click(box("dev@example.test on shop/staging: secret:write"));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not update dev@example.test's permissions: you can only grant what you hold yourself, org-wide or on that environment, and you don't hold secret:write.",
    );
    await waitFor(() => expect(box("dev@example.test on shop/staging: secret:write")).not.toBeChecked());
    openAccess("shop/prod");
    expect(box("dev@example.test on shop/prod: deploy:write")).toBeChecked();
  });

  it("shows the server's words for an invalid environment grant", async () => {
    setup(grants(), () => {
      throw new ConnectError(
        "environment_grants names an environment that is not in this organization",
        Code.InvalidArgument,
      );
    });
    await screen.findByTestId("permissions-member-u-dev");

    await addEnvironment("staging", "shop", "staging");
    fireEvent.click(box("dev@example.test on shop/staging: db:query"));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not update dev@example.test's permissions: environment_grants names an environment that is not in this organization",
    );
    await waitFor(() => expect(box("dev@example.test on shop/staging: db:query")).not.toBeChecked());
  });

  it("warns when someone holds only environment-bound grants, and offers the org-wide read", async () => {
    const { calls } = setup();
    await screen.findByTestId("permissions-member-u-dev");

    // dev holds deploy:read org-wide, so their prod grant works from forge.
    expect(screen.queryByTestId("permissions-hint-u-dev")).toBeNull();
    pick("u-rm");
    const hint = screen.getByTestId("permissions-hint-u-rm");
    expect(hint).toHaveTextContent(/also needs one permission held org-wide; deploy:read is enough/);
    expect(hint).toHaveTextContent(/refused when it is minted/);

    fireEvent.click(within(hint).getByRole("button", { name: "Grant deploy:read org-wide" }));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].userId).toBe("u-rm");
    expect(calls[0].scopes).toEqual(["deploy:read"]);
    expect(envGrantsOf(calls[0])).toEqual({ "env-prod": ["deploy:write"] });
    await waitFor(() => expect(screen.queryByTestId("permissions-hint-u-rm")).toBeNull());
  });
});

describe("MemberPermissions: levels", () => {
  const developerWithQuery = () =>
    grants({
      members: [{
        userId: "u-dev", email: "dev@example.test", role: "member", scopes: [...DEVELOPER, "db:query"],
        environmentGrants: [{ environmentId: "env-prod", scopes: ["secret:write"] }],
      }],
    });

  it("reads a level and what is held beyond it", async () => {
    setup(developerWithQuery());
    await screen.findByTestId("permissions-member-u-dev");
    expect(levelSelect()).toHaveValue("developer");
    expect(screen.getByTestId("permissions-row-u-dev")).toHaveTextContent("Member · Developer + 1");
    const also = screen.getByTestId("permissions-also-allowed");
    expect(also).toHaveTextContent("Query databases");
    expect(within(also).getByText("sensitive")).toBeInTheDocument();
  });

  it("says what a level change takes away, and saves only when confirmed, keeping the extras", async () => {
    const { calls } = setup(developerWithQuery());
    await screen.findByTestId("permissions-member-u-dev");

    fireEvent.change(levelSelect(), { target: { value: "viewer" } });
    const confirm = screen.getByTestId("permissions-level-confirm");
    expect(confirm).toHaveTextContent("Change dev@example.test from Developer to Viewer?");
    expect(confirm).toHaveTextContent("deploy:write");
    expect(confirm).not.toHaveTextContent("db:query");
    expect(calls).toHaveLength(0);

    fireEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByTestId("permissions-level-confirm")).toBeNull();
    expect(levelSelect()).toHaveValue("developer");

    fireEvent.change(levelSelect(), { target: { value: "viewer" } });
    fireEvent.click(within(screen.getByTestId("permissions-level-confirm")).getByRole("button", { name: "Change level" }));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect([...calls[0].scopes].sort()).toEqual(
      ["changes:read", "db:query", "deploy:read", "domain:read", "events:read", "tests:read", "vuln:read"],
    );
    expect(envGrantsOf(calls[0])).toEqual({ "env-prod": ["secret:write"] });
    await waitFor(() => expect(levelSelect()).toHaveValue("viewer"));
  });

  it.each(["chip", "checkbox"])("invalidates a downgrade confirmation when an extra is revoked by %s", async (control) => {
    const { calls } = setup(developerWithQuery(), (req) => ({
      member: {
        userId: req.userId, email: "dev@example.test", role: "member", scopes: req.scopes,
        environmentGrants: req.environmentGrants?.environments ?? [],
      },
    }));
    await screen.findByTestId("permissions-member-u-dev");

    fireEvent.change(levelSelect(), { target: { value: "viewer" } });
    expect(screen.getByTestId("permissions-level-confirm")).toBeInTheDocument();
    if (control === "chip") {
      fireEvent.click(screen.getByRole("button", { name: "Remove Query databases (db:query) from dev@example.test" }));
    } else {
      showIndividual();
      fireEvent.click(box("dev@example.test db:query"));
    }

    await waitFor(() => expect(calls).toHaveLength(1));
    await waitFor(() => expect(levelSelect()).not.toBeDisabled());
    expect(calls[0].scopes).not.toContain("db:query");
    expect(screen.queryByTestId("permissions-level-confirm")).toBeNull();
    expect(screen.queryByRole("button", { name: "Change level" })).toBeNull();
    expect(levelSelect()).toHaveValue("developer");

    // The downgrade must be picked and confirmed again against the revoked set.
    fireEvent.change(levelSelect(), { target: { value: "viewer" } });
    fireEvent.click(within(screen.getByTestId("permissions-level-confirm")).getByRole("button", { name: "Change level" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect([...calls[1].scopes].sort()).toEqual(
      ["changes:read", "deploy:read", "domain:read", "events:read", "tests:read", "vuln:read"],
    );
    expect(envGrantsOf(calls[1])).toEqual({ "env-prod": ["secret:write"] });
    await waitFor(() => expect(levelSelect()).toHaveValue("viewer"));
  });

  it("saves a change that only adds at once", async () => {
    const { calls } = setup();
    await screen.findByTestId("permissions-member-u-dev");
    // dev holds deploy:read alone: no whole level.
    expect(levelSelect()).toHaveValue("custom");

    fireEvent.change(levelSelect(), { target: { value: "viewer" } });

    await waitFor(() => expect(calls).toHaveLength(1));
    expect([...calls[0].scopes].sort()).toEqual(["changes:read", "deploy:read", "domain:read", "events:read", "tests:read", "vuln:read"]);
    expect(screen.queryByTestId("permissions-level-confirm")).toBeNull();
  });

  it("does not offer a level holding a scope the caller cannot grant", async () => {
    setup(grants({ grantable: ADMIN_SET.filter((s) => s !== "sbom:write") }));
    await screen.findByTestId("permissions-member-u-dev");
    const options = within(levelSelect()).getAllByRole("option").map((o) => o.textContent);
    expect(options).toContain("Viewer");
    expect(options).not.toContain("Developer");
  });

  it("says which permission keeps a level out of the picker, and still offers the rest one at a time", async () => {
    // An owner whose grant rows lack events:read (before control-plane #5889's
    // backfill): Viewer and Developer both hold it, so neither can be granted.
    const { calls } = setup(grants({ grantable: ADMIN_SET.filter((s) => s !== "events:read") }));
    await screen.findByTestId("permissions-member-u-dev");
    const options = within(levelSelect()).getAllByRole("option").map((o) => o.textContent);
    expect(options).not.toContain("Viewer");
    expect(options).not.toContain("Developer");
    const why = screen.getByTestId("permissions-level-withheld");
    expect(why).toHaveTextContent("Viewer and Developer aren't offered");
    expect(why).toHaveTextContent("you don't hold Read platform events (events:read)");
    expect(why).not.toHaveTextContent("deploy:read");

    showIndividual();
    fireEvent.click(box("dev@example.test vuln:read"));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect([...calls[0].scopes].sort()).toEqual(["deploy:read", "vuln:read"]);
  });

  it("says nothing about levels when every one is offered", async () => {
    setup();
    await screen.findByTestId("permissions-member-u-dev");
    expect(screen.queryByTestId("permissions-level-withheld")).toBeNull();
  });

  it("removes an extra with its chip and adds one from Add", async () => {
    const { calls } = setup(developerWithQuery());
    await screen.findByTestId("permissions-member-u-dev");

    fireEvent.click(screen.getByRole("button", { name: "Remove Query databases (db:query) from dev@example.test" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].scopes).not.toContain("db:query");
    expect(calls[0].scopes).toEqual(expect.arrayContaining(DEVELOPER));
    expect(envGrantsOf(calls[0])).toEqual({ "env-prod": ["secret:write"] });

    fireEvent.click(within(screen.getByTestId("permissions-also-allowed")).getByRole("button", { name: /Add/ }));
    const input = await screen.findByRole("combobox", { name: "Find a permission" });
    fireEvent.change(input, { target: { value: "secret names" } });
    fireEvent.click(screen.getByRole("option", { name: /Read secret names/ }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1].scopes).toContain("secret:read");
  });
});
