// Copyright (c) 2026 Reliant Labs

/**
 * Configure › Secrets over the group Storefront WRITES to the secret's owner
 * (review of reliant#4623, findings 3–6 and 8, missing tests 1): every write
 * is asserted on the request the transport received (groupWrites.ts), and no
 * request may carry a synthetic `appset:` environment id.
 *
 * The split world: shop, billing and search each have dev / staging / prod
 * (prod protected) and declare the same secrets, so every declared name is
 * shown qualified (`shop/DATABASE_URL`). A test that needs a name only some
 * members hold answers ListSecrets itself.
 */

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useRouterState } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import type { ReactNode } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { SHOP_SERVE } from "@/fixtures/shop";
import { GROUP_WORLD_GROUP_ID, groupWorldProjectId } from "@/fixtures/shop/groupWorld";
import { shopProject } from "@/fixtures/shop/workspace";
import { secretStoreServiceKeys } from "@/hooks/controlplane/secret-store-service-hooks_gen";
import { usePublishShellScope, useShellProject } from "@/components/Layout/sidebar/shellProject";

import { ConsoleFixturePreview } from "../../__preview__/ConsoleFixturePreview";
import { SPLIT, harnessUrl, openConsole, stubResizeObserver } from "./groupHarness";
import { answer, expectNoSyntheticIds, resetWire, sentTo } from "./groupWrites";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o<typeof import("@/lib/connect")>()));

const WAIT = { timeout: 20_000 };
const LIST = "SecretStoreService/ListSecrets";
const SET = "SecretStoreService/SetSecret";

/** A ListSecrets answer: `names` at version `version` each. */
const listing = (names: readonly string[], version = 1, protectedEnv = false) => ({
  protected: protectedEnv,
  secrets: names.map((name) => ({ name, currentVersion: version, oldestVersion: 1, maxVersions: 10 })),
});

const envOf = (body: Record<string, unknown>) => String(body.environmentId ?? "");

function stepUpRequired(): ConnectError {
  return new ConnectError("this environment is protected: confirm with a step-up code first", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "step_up_required" }));
}

/** The shell's scope from the URL, as groupHarness.tsx's frame publishes it. */
function ScopeFrame({ children }: { children: ReactNode }) {
  const { pathname, search } = useRouterState({ select: (state) => ({ pathname: state.location.pathname, search: state.location.search as Record<string, unknown> }) });
  usePublishShellScope(useShellProject(pathname, search), search);
  return <>{children}</>;
}

/** openConsole over the group, handing back the console's QueryClient (to refresh a read mid-test). */
function openWithClient(env: string, search = ""): { unmount: () => void; client: () => QueryClient } {
  let client: QueryClient | null = null;
  function Grab() {
    client = useQueryClient();
    return null;
  }
  const path = `/forge/p/shop/secrets?group=${GROUP_WORLD_GROUP_ID}&env=${env}${search ? `&${search}` : ""}`;
  const project = { ...shopProject(), id: groupWorldProjectId("shop") };
  const view = render(
    <ConsoleFixturePreview
      path={path}
      pack={SPLIT}
      serve={SHOP_SERVE}
      project={project}
      frame={ScopeFrame}
      wrap={(console) => (
        <>
          <Grab />
          {console}
        </>
      )}
    />,
  );
  return { unmount: view.unmount, client: () => client! };
}

async function openRow(name: string) {
  await storeRead();
  // The row's target is the button over it (forge-ui DataTable).
  fireEvent.click(within(await screen.findByTestId(`secret-row-${name}`, {}, WAIT)).getAllByRole("button")[0]!);
  return screen.findByTestId("secret-detail", {}, WAIT);
}

/** Every member's store has answered: the list (not the not-built state's form) shows the last member's row. */
async function storeRead(row = "search/DATABASE_URL") {
  await screen.findByTestId(`secret-row-${row}`, {}, WAIT);
}

async function typeValueAndSave(value: string) {
  const form = await screen.findByTestId("set-secret-form", {}, WAIT);
  fireEvent.change(within(form).getByLabelText("Value"), { target: { value } });
  const submit = within(form).getByTestId("set-secret-submit");
  await waitFor(() => expect(submit).toBeEnabled(), WAIT);
  fireEvent.click(submit);
}

describe("Secrets over a group write to the secret's owner", () => {
  beforeAll(stubResizeObserver);
  beforeEach(resetWire);
  afterEach(() => {
    cleanup();
    expectNoSyntheticIds();
  });

  it("a collision-qualified secret's update saves, to its member's env under its bare name", async () => {
    answer(SET, () => ({ version: 4 }));
    const group = openConsole("secrets", "group", { env: "dev" });
    await openRow("billing/DATABASE_URL");
    fireEvent.click(await screen.findByTestId("set-new-version", {}, WAIT));
    expect(screen.queryByTestId("set-secret-name-error")).toBeNull();
    await typeValueAndSave("postgres://billing");
    await waitFor(() => expect(sentTo(SET)).toHaveLength(1), WAIT);
    expect(sentTo(SET)[0]).toMatchObject({ environmentId: "billing_env-dev", name: "DATABASE_URL", cas: 3 });
    group.unmount();
  }, 90_000);

  it("create: the picked app's own env, the bare name, cas 0", async () => {
    answer(SET, () => ({ version: 1 }));
    const group = openConsole("secrets", "group", { env: "dev" });
    await storeRead();
    fireEvent.click(await screen.findByTestId("add-secret", {}, WAIT));
    const form = await screen.findByTestId("set-secret-form", {}, WAIT);
    fireEvent.change(within(form).getByLabelText("App"), { target: { value: "search" } });
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "NEW_KEY" } });
    await typeValueAndSave("v");
    await waitFor(() => expect(sentTo(SET)).toHaveLength(1), WAIT);
    expect(sentTo(SET)[0]).toMatchObject({ environmentId: "search_env-dev", name: "NEW_KEY", cas: 0 });
    group.unmount();
  }, 90_000);

  it("a protected write steps up on the member's real env id, and the retry goes there too", async () => {
    let refused = false;
    answer(SET, () => {
      if (refused) return { version: 1 };
      refused = true;
      return stepUpRequired();
    });
    answer("SecretStoreService/BeginStepUp", () => ({ sentTo: "a•••@example.com" }));
    answer("SecretStoreService/CompleteStepUp", () => ({}));
    const group = openConsole("secrets", "group", { env: "prod" });
    await storeRead();
    fireEvent.click(await screen.findByTestId("add-secret", {}, WAIT));
    const form = await screen.findByTestId("set-secret-form", {}, WAIT);
    fireEvent.change(within(form).getByLabelText("App"), { target: { value: "billing" } });
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "NEW_KEY" } });
    await typeValueAndSave("v");
    fireEvent.click(await screen.findByTestId("step-up-send", {}, WAIT));
    await waitFor(() => expect(sentTo("SecretStoreService/BeginStepUp")).toEqual([{ environmentId: "billing_env-prod" }]), WAIT);
    fireEvent.change(await screen.findByTestId("step-up-code", {}, WAIT), { target: { value: "abcde-fghjk" } });
    fireEvent.click(screen.getByTestId("step-up-confirm"));
    await waitFor(() => expect(sentTo(SET)).toHaveLength(2), WAIT);
    expect(sentTo("SecretStoreService/CompleteStepUp")).toEqual([expect.objectContaining({ environmentId: "billing_env-prod" })]);
    expect(sentTo(SET).map(envOf)).toEqual(["billing_env-prod", "billing_env-prod"]);
    group.unmount();
  }, 90_000);

  it("Confirm now picks the member first, then steps up on its env", async () => {
    answer("SecretStoreService/BeginStepUp", () => ({ sentTo: "a•••@example.com" }));
    const group = openConsole("secrets", "group", { env: "prod" });
    await storeRead();
    fireEvent.click(await screen.findByTestId("secrets-unlock", {}, WAIT));
    fireEvent.click(await screen.findByTestId("step-up-app-search", {}, WAIT));
    fireEvent.click(await screen.findByTestId("step-up-send", {}, WAIT));
    await waitFor(() => expect(sentTo("SecretStoreService/BeginStepUp")).toEqual([{ environmentId: "search_env-prod" }]), WAIT);
    group.unmount();
  }, 90_000);

  it("an open update stays bound to its owner when the listing moves the name to another member", async () => {
    // The review's scenario (finding 3): TOKEN is shop's alone (an orphan: no member declares it, so it is
    // shown bare), at version 1. While its update form is open, shop's TOKEN goes and billing gains a TOKEN
    // at the SAME version, and a metadata refresh succeeds: billing is now the name's sole owner, and a write
    // that re-resolved the shown name would go there with a cas (1) billing's store would accept.
    let owner = "shop";
    answer(LIST, (body) => listing(envOf(body) === `${owner}_env-dev` ? ["TOKEN"] : []));
    answer(SET, () => ({ version: 2 }));
    const view = openWithClient("dev");
    await openRow("TOKEN");
    fireEvent.click(await screen.findByTestId("set-new-version", {}, WAIT));
    await screen.findByTestId("set-secret-form", {}, WAIT);
    // While the form is open, shop's TOKEN goes and billing gains one: a refresh makes billing its sole owner.
    owner = "billing";
    const before = sentTo(LIST).length;
    await act(async () => {
      await view.client().invalidateQueries({ queryKey: secretStoreServiceKeys.all });
    });
    await waitFor(() => expect(sentTo(LIST).slice(before).map(envOf)).toEqual(expect.arrayContaining(["shop_env-dev", "billing_env-dev"])), WAIT);
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 100));
    });
    // The form is still the one opened on shop's TOKEN, unchanged.
    expect(screen.getByTestId("set-secret-form")).toBeInTheDocument();
    await typeValueAndSave("rotated");
    // Sent to shop's env, or refused (shown on the form) — never to billing's.
    await waitFor(() => expect(sentTo(SET).length > 0 || !!screen.queryByTestId("set-secret-error")).toBe(true), WAIT);
    const writes = sentTo(SET).map(envOf);
    expect(writes).not.toContain("billing_env-dev");
    expect(writes).toEqual(["shop_env-dev"]);
    expect(sentTo(SET)[0]).toMatchObject({ name: "TOKEN", cas: 1 });
    view.unmount();
  }, 90_000);

  it("restore goes to the detail's owner", async () => {
    // search's DATABASE_URL in dev with its latest version soft-deleted.
    answer("SecretStoreService/GetSecretVersions", () => ({
      versions: [
        { version: 3, createdTime: { seconds: 1_700_000_000n }, deletionTime: { seconds: 1_700_100_000n } },
        { version: 2, createdTime: { seconds: 1_690_000_000n } },
      ],
    }));
    answer("SecretStoreService/UndeleteSecret", () => ({}));
    const group = openConsole("secrets", "group", { env: "dev" });
    const detail = await openRow("search/DATABASE_URL");
    const deleted = await within(detail).findByTestId("version-row-3", {}, WAIT);
    fireEvent.click(within(deleted).getByRole("button", { name: /Restore version 3/ }));
    await waitFor(() => expect(sentTo("SecretStoreService/UndeleteSecret")).toHaveLength(1), WAIT);
    expect(sentTo("SecretStoreService/UndeleteSecret")[0]).toMatchObject({ environmentId: "search_env-dev", name: "DATABASE_URL", versions: [3] });
    // Its history is read (and re-read after the restore) from search's env alone.
    expect(new Set(sentTo("SecretStoreService/GetSecretVersions").filter((body) => envOf(body) !== "shop_env-dev").map(envOf))).toEqual(new Set(["search_env-dev"]));
    group.unmount();
  }, 90_000);

  it("delete and destroy go to the detail's owner", async () => {
    answer("SecretStoreService/DeleteSecret", () => ({}));
    answer("SecretStoreService/DestroySecret", () => ({}));
    const group = openConsole("secrets", "group", { env: "dev" });
    const detail = await openRow("search/DATABASE_URL");
    const live = await within(detail).findByTestId("version-row-3", {}, WAIT);
    fireEvent.click(within(live).getByRole("button", { name: /Soft-delete version 3/ }));
    await waitFor(() => expect(sentTo("SecretStoreService/DeleteSecret")).toHaveLength(1), WAIT);
    fireEvent.click(within(within(detail).getByTestId("version-row-2")).getByRole("button", { name: /Permanently destroy version 2/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Destroy permanently" }, WAIT));
    await waitFor(() => expect(sentTo("SecretStoreService/DestroySecret")).toHaveLength(1), WAIT);
    expect(sentTo("SecretStoreService/DeleteSecret")[0]).toMatchObject({ environmentId: "search_env-dev", name: "DATABASE_URL", versions: [3] });
    expect(sentTo("SecretStoreService/DestroySecret")[0]).toMatchObject({ environmentId: "search_env-dev", name: "DATABASE_URL", versions: [2] });
    group.unmount();
  }, 90_000);

  it("a member whose store failed shows its declared secrets as couldn't be read, with no set offered", async () => {
    answer(LIST, (body) => (envOf(body) === "billing_env-dev" ? new ConnectError("denied", Code.PermissionDenied) : listing(["DATABASE_URL"], 3)));
    const group = openConsole("secrets", "group", { env: "dev" });
    const billing = await screen.findByTestId("secret-row-billing/DATABASE_URL", {}, WAIT);
    expect(billing).toHaveTextContent("Couldn't be read");
    expect(billing).not.toHaveTextContent("Not set");
    expect(screen.getByTestId("secret-row-shop/DATABASE_URL")).toHaveTextContent("Set");
    const detail = await openRow("billing/DATABASE_URL");
    expect(within(detail).queryByTestId("set-new-version")).toBeNull();
    expect(within(detail).getByTestId("version-history-unavailable")).toBeInTheDocument();
    group.unmount();
  }, 90_000);

  it("a matrix link opens the detail in prod for a name another member uses in another env", async () => {
    // shop's prod and billing's staging hold TOKEN: the matrix qualifies it across envs; prod alone does not.
    answer(LIST, (body) => listing(["shop_env-prod", "billing_env-staging"].includes(envOf(body)) ? ["TOKEN"] : []));
    const matrix = openConsole("secrets", "group", { env: "all" });
    const cell = await screen.findByRole("link", { name: /^shop\/TOKEN in prod: Set/ }, WAIT);
    const target = new URL(cell.getAttribute("href")!, "http://harness.invalid");
    matrix.unmount();
    expect(target.searchParams.get("env")).toBe("prod");
    const search = [...target.searchParams].filter(([key]) => key.startsWith("secret")).map(([key, value]) => `${key}=${encodeURIComponent(value)}`).join("&");
    const page = openConsole("secrets", "group", { env: "prod", search });
    const detail = await screen.findByTestId("secret-detail", {}, WAIT);
    expect(within(detail).getByRole("heading", { level: 2 })).toHaveTextContent(/^TOKEN$/);
    await waitFor(() => expect(sentTo("SecretStoreService/GetSecretVersions")).toContainEqual({ environmentId: "shop_env-prod", name: "TOKEN" }), WAIT);
    page.unmount();
  }, 90_000);

  it("a legacy bare-name link several members share opens no one's detail", async () => {
    const group = openConsole("secrets", "group", { env: "dev", search: "secret=DATABASE_URL" });
    await storeRead();
    expect(screen.queryByTestId("secret-detail")).toBeNull();
    // Until the shell's scope resolves to the group the console is shop's alone, which reads the link as
    // shop's own; once it is the group's, no member's history is read for it.
    expect(sentTo("SecretStoreService/GetSecretVersions").filter((body) => envOf(body) !== "shop_env-dev")).toEqual([]);
    group.unmount();
  }, 90_000);

  it("a link whose owner is not in the set fails closed: no detail, no member's history read", async () => {
    const group = openConsole("secrets", "group", { env: "dev", search: "secret=DATABASE_URL&secretEnv=gone_env-dev" });
    await storeRead();
    expect(screen.queryByTestId("secret-detail")).toBeNull();
    expect(sentTo("SecretStoreService/GetSecretVersions").filter((body) => envOf(body) !== "shop_env-dev")).toEqual([]);
    group.unmount();
  }, 90_000);

  it("a legacy qualified link opens its app's secret, pinned to that member's env", async () => {
    const group = openConsole("secrets", "group", { env: "dev", search: "secret=billing/DATABASE_URL" });
    const detail = await screen.findByTestId("secret-detail", {}, WAIT);
    expect(within(detail).getByRole("heading", { level: 2 })).toHaveTextContent(/^billing\/DATABASE_URL$/);
    await waitFor(() => expect(sentTo("SecretStoreService/GetSecretVersions")).toContainEqual({ environmentId: "billing_env-dev", name: "DATABASE_URL" }), WAIT);
    // (shop's own read of the link, before the scope is the group's: see the bare-name test.)
    expect(sentTo("SecretStoreService/GetSecretVersions").filter((body) => !["billing_env-dev", "shop_env-dev"].includes(envOf(body)))).toEqual([]);
    expect(harnessUrl().searchParams.get("secretEnv")).toBe("billing_env-dev");
    expect(harnessUrl().searchParams.get("secret")).toBe("DATABASE_URL");
    group.unmount();
  }, 90_000);
});
