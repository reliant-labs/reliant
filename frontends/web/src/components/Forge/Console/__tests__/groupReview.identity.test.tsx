// Copyright (c) 2026 Reliant Labs

/**
 * Auth › Users over a group (reliant#4623 review, blocker 2): every member's
 * sign-in service mints its own user ids, so two members can each hold a
 * user with the SAME id, and they are different people. The group's one list
 * must open the row that was clicked and send every write to that row's own
 * member environment, never to the first member that has the id; a link that
 * names only a user id must not pick one of several.
 *
 * World: the fixture group Storefront (fixtures/shop/group/auth.ts): shop,
 * billing and search each sign in the shop sample's population under the
 * prefixed ids, renamed, except prod's first customer (`sub_d4701c16`), whom
 * all three hold under one id (multiApp.ts GROUP_SHARED_USER_IDS); billing
 * sends no email and declares `refunds`.
 *
 * The transport refuses every write (SHOP_SERVE is read-only); the requests
 * are recorded before it does, so what each verb would change is asserted on
 * the wire.
 */

import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { Interceptor } from "@connectrpc/connect";
import { useRouterState } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { SHOP_SERVE } from "@/fixtures/shop";
import { GROUP_WORLD_GROUP_ID, groupWorldProjectId } from "@/fixtures/shop/groupWorld";
import { shopProject } from "@/fixtures/shop/workspace";
import { usePublishShellScope, useShellProject } from "@/components/Layout/sidebar/shellProject";

import { ConsoleFixturePreview } from "../../__preview__/ConsoleFixturePreview";
import { ONE_APP, SPLIT, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const WAIT = { timeout: 20_000 };
const WRITES = new Set(["LockUser", "UnlockUser", "DeleteUser", "SetUserRoles", "InviteUser", "SendPasswordReset", "RevokeSessions"]);

/** Every IdentityService write the console sent, before the read-only transport refused it. */
let writes: { method: string; message: Record<string, unknown> }[] = [];
const recorder: Interceptor = (next) => async (req) => {
  if (WRITES.has(req.method.name)) writes.push({ method: req.method.name, message: req.message as unknown as Record<string, unknown> });
  return next(req);
};
const writesOf = (method: string) => writes.filter((write) => write.method === method).map((write) => write.message);

/** The shell's scope from the URL, as groupHarness's frame publishes it, and the console's URL for urlOf(). */
function ScopeFrame({ children }: { children: ReactNode }) {
  const { pathname, search, href } = useRouterState({ select: (state) => ({ pathname: state.location.pathname, search: state.location.search as Record<string, unknown>, href: state.location.href }) });
  const shell = useShellProject(pathname, search);
  usePublishShellScope(shell, search);
  return (
    <>
      <output hidden data-testid="harness-url">
        {href}
      </output>
      {children}
    </>
  );
}
const urlOf = () => new URL(document.querySelector('[data-testid="harness-url"]')?.textContent ?? "/", "http://harness.invalid");

/** Auth › Users, over the group or shop alone, with the writes recorded (groupHarness openConsole, plus the recorder). */
function openAuth(scope: "group" | "one", search = "") {
  const shellScope = scope === "group" ? `group=${GROUP_WORLD_GROUP_ID}` : `projects=${groupWorldProjectId("shop")}`;
  return render(
    <ConsoleFixturePreview
      path={`/forge/p/shop/auth?${shellScope}&env=prod${search ? `&${search}` : ""}`}
      pack={scope === "group" ? SPLIT : ONE_APP}
      serve={{ ...SHOP_SERVE, interceptors: [recorder] }}
      project={{ ...shopProject(), id: groupWorldProjectId("shop") }}
      frame={ScopeFrame}
    />
  );
}

const ROW = /^identity-user-([a-z]+_env-prod)\/(.+)$/;

/** Every row of the list, with its member environment, user id and email. */
function rows() {
  return screen.getAllByTestId(ROW).map((row) => {
    const [, envId, userId] = ROW.exec(row.getAttribute("data-testid")!)!;
    const button = within(row).getByRole("button", { name: /^Open / });
    return { row, envId: envId!, userId: userId!, email: button.getAttribute("aria-label")!.replace(/^Open /, ""), button };
  });
}

/**
 * A user id two members hold, and the row of it that comes LATER in the list
 * (B): the one a lookup by id alone would get wrong. Its user holds no
 * declared role, so every verb (Delete too) is offered.
 */
async function duplicate() {
  let found: { a: ReturnType<typeof rows>[number]; b: ReturnType<typeof rows>[number] } | null = null;
  await waitFor(() => {
    const all = rows();
    found = null;
    for (const [i, b] of all.entries()) {
      const a = all.slice(0, i).find((row) => row.userId === b.userId && row.envId !== b.envId);
      if (a && !within(b.row).queryByLabelText("declared")) {
        found = { a, b };
        break;
      }
    }
    expect(found, [...document.querySelectorAll('tr[data-testid^="identity-user-"]')].slice(0, 6).map((row) => `${row.getAttribute("data-testid")} ${row.textContent}`).join("\n")).not.toBeNull();
  }, WAIT);
  return found!;
}

/** The detail drawer, once it shows a person. */
async function detail() {
  return screen.findByTestId("identity-user-detail", {}, WAIT);
}

describe("Auth › Users over a group: two members' users with the same id", () => {
  beforeAll(stubResizeObserver);
  beforeEach(() => {
    writes = [];
  });

  it("opens the clicked member's user, and its lock, role edit and delete name only that member's environment", async () => {
    const view = openAuth("group");
    await screen.findByTestId("identity-users", {}, WAIT);
    const { a, b } = await duplicate();
    expect(a.email).not.toBe(b.email);

    // Open B: B's person, and the URL names B's environment beside the id.
    fireEvent.click(b.button);
    let panel = await detail();
    await waitFor(() => expect(within(panel).getByText(b.userId)).toBeInTheDocument(), WAIT);
    expect(screen.getByRole("dialog", { name: b.email })).toBeInTheDocument();
    expect(screen.queryByRole("dialog", { name: a.email })).toBeNull();
    expect(urlOf().searchParams.get("user")).toBe(b.userId);
    expect(urlOf().searchParams.get("userEnv")).toBe(b.envId);

    // Lock, from the drawer: the confirmation, then the request names B's environment.
    fireEvent.click(within(panel).getByRole("button", { name: "Lock" }));
    fireEvent.click(await screen.findByRole("button", { name: "Lock user" }, WAIT));
    await waitFor(() => expect(writesOf("LockUser")).toHaveLength(1), WAIT);
    expect(writesOf("LockUser")[0]).toMatchObject({ environmentId: b.envId, userId: b.userId });

    // Edit roles, from the drawer.
    await waitFor(() => expect(screen.queryByRole("button", { name: "Lock user" })).toBeNull(), WAIT);
    fireEvent.click(rows().find((row) => row.envId === b.envId && row.userId === b.userId)!.button);
    panel = await detail();
    await waitFor(() => expect(screen.getByRole("dialog", { name: b.email })).toBeInTheDocument(), WAIT);
    fireEvent.click(within(panel).getByRole("button", { name: "Edit roles" }));
    const editor = await within(panel).findByTestId("identity-role-editor", {}, WAIT);
    fireEvent.click(within(within(editor).getByTestId("identity-role-support")).getByRole("checkbox"));
    fireEvent.click(within(editor).getByRole("button", { name: "Save roles" }));
    await waitFor(() => expect(writesOf("SetUserRoles")).toHaveLength(1), WAIT);
    expect(writesOf("SetUserRoles")[0]).toMatchObject({ environmentId: b.envId, userId: b.userId });

    // Delete, from the drawer.
    fireEvent.click(within(panel).getByRole("button", { name: "Delete" }));
    fireEvent.click(await screen.findByRole("button", { name: "Delete user" }, WAIT));
    await waitFor(() => expect(writesOf("DeleteUser")).toHaveLength(1), WAIT);
    expect(writesOf("DeleteUser")[0]).toMatchObject({ environmentId: b.envId, userId: b.userId });

    // Nothing reached A's environment, or a synthetic set id.
    for (const write of writes) expect(write.message.environmentId).toBe(b.envId);
    view.unmount();
  }, 120_000);

  it("a link naming only a user id several members hold opens nobody, says which apps have them, and opens the one picked", async () => {
    const first = openAuth("group");
    await screen.findByTestId("identity-users", {}, WAIT);
    const { a, b } = await duplicate();
    const holders = rows().filter((row) => row.userId === b.userId);
    first.unmount();

    const view = openAuth("group", `user=${encodeURIComponent(b.userId)}`);
    const panel = await detail();
    const ambiguous = await within(panel).findByTestId("identity-user-ambiguous", {}, WAIT);
    // No person is shown: neither A's nor B's.
    expect(screen.queryByRole("dialog", { name: a.email })).toBeNull();
    expect(screen.queryByRole("dialog", { name: b.email })).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Lock" })).toBeNull();
    const apps = holders.map((row) => row.envId.replace(/_env-prod$/, ""));
    for (const app of apps) expect(within(ambiguous).getByTestId(`identity-user-pick-${app}`)).toBeInTheDocument();

    fireEvent.click(within(ambiguous).getByTestId(`identity-user-pick-${b.envId.replace(/_env-prod$/, "")}`));
    await waitFor(() => expect(screen.getByRole("dialog", { name: b.email })).toBeInTheDocument(), WAIT);
    expect(urlOf().searchParams.get("userEnv")).toBe(b.envId);
    expect(writes).toEqual([]);
    view.unmount();
  }, 120_000);

  it("a link naming the member environment (Data › Open in Users over a set) opens that member's user, though every member holds the id", async () => {
    const view = openAuth("group", `user=sub_d4701c16&userEnv=billing_env-prod`);
    const row = await screen.findByTestId("identity-user-billing_env-prod/sub_d4701c16", {}, WAIT);
    const email = within(row).getByRole("button", { name: /^Open /, hidden: true }).getAttribute("aria-label")!.replace(/^Open /, "");
    // shop holds a different person under the same id.
    const shop = screen.getByTestId("identity-user-shop_env-prod/sub_d4701c16");
    expect(within(shop).getByRole("button", { name: /^Open /, hidden: true })).not.toHaveAttribute("aria-label", `Open ${email}`);
    await waitFor(() => expect(screen.getByRole("dialog", { name: email })).toBeInTheDocument(), WAIT);
    expect(screen.queryByTestId("identity-user-ambiguous")).toBeNull();
    view.unmount();
  }, 120_000);

  it("Invite sends to the picked app, with that app's roles and mail mode", async () => {
    const view = openAuth("group");
    await screen.findByTestId("identity-invite", {}, WAIT);
    const picker = () => within(screen.getByTestId("identity-invite")).getByTestId("app-picker-field").querySelector("select")!;
    fireEvent.change(picker(), { target: { value: "billing" } });
    // billing sends no email and declares `refunds`: the link is the only way, and its role is offered.
    const refunds = await within(screen.getByTestId("identity-invite")).findByTestId("identity-role-refunds", {}, WAIT);
    const panel = screen.getByTestId("identity-invite");
    expect(within(panel).queryByTestId("identity-invite-want-link")).toBeNull();
    fireEvent.change(within(panel).getByTestId("identity-invite-email"), { target: { value: "new.person@example.com" } });
    fireEvent.click(within(refunds).getByRole("checkbox"));
    fireEvent.click(within(panel).getByRole("button", { name: "Invite and get link" }));
    await waitFor(() => expect(writesOf("InviteUser")).toHaveLength(1), WAIT);
    expect(writesOf("InviteUser")[0]).toMatchObject({ environmentId: "billing_env-prod", email: "new.person@example.com", roles: ["refunds"], returnCode: true });

    // shop: mails its invitations, and has no `refunds`.
    // Close the link dialog the refused invitation opened, then pick shop.
    fireEvent.click(await screen.findByRole("button", { name: "Close" }, WAIT));
    fireEvent.change(picker(), { target: { value: "shop" } });
    await waitFor(() => expect(within(screen.getByTestId("identity-invite")).getByTestId("identity-invite-want-link")).toBeInTheDocument(), WAIT);
    expect(within(screen.getByTestId("identity-invite")).queryByTestId("identity-role-refunds")).toBeNull();
    expect(within(screen.getByTestId("identity-invite")).getByRole("button", { name: "Send invitation" })).toBeInTheDocument();
    view.unmount();
  }, 120_000);

  it("one app: a link naming only a user id opens that user, as before", async () => {
    const view = openAuth("one");
    await screen.findByTestId("identity-users", {}, WAIT);
    let target: { userId: string; email: string } | undefined;
    await waitFor(() => {
      const row = document.querySelector<HTMLElement>('tr[data-testid^="identity-user-"]');
      expect(row).not.toBeNull();
      const label = within(row!).getByRole("button", { name: /^Open / }).getAttribute("aria-label")!;
      target = { userId: row!.getAttribute("data-testid")!.replace(/^identity-user-/, ""), email: label.replace(/^Open /, "") };
    }, WAIT);
    view.unmount();

    const linked = openAuth("one", `user=${encodeURIComponent(target!.userId)}`);
    await waitFor(() => expect(screen.getByRole("dialog", { name: target!.email })).toBeInTheDocument(), WAIT);
    expect(screen.queryByTestId("identity-user-ambiguous")).toBeNull();
    linked.unmount();
  }, 120_000);
});
