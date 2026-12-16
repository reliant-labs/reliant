// Copyright (c) 2026 Reliant Labs

/**
 * WHICH APPS A GROUP IS (reliant#4623 review: blocker 1, should-fix 7 and 8,
 * missing tests 3 and 6). A project brings its app into the set only when
 * the app is really its own in this org (shellProject.ts setAppOf): deployed
 * from its code (`link: SOURCE`) or owned by it. Never a same-named app of
 * another repository (`link: NAME`), never a name alone (a code-only
 * project), never an app the org's list no longer has (retired by an org
 * move: the catalog sends it NOT_HOSTED, no `hosted`). (A catalog of
 * another org: hooks/__tests__/appSet.test.ts, admitSeveral.) The projects left out are named; an app beyond the cap is
 * said and can be opened alone; a member the live view could not read, or is
 * still reading, is said, and the page shows the rest.
 *
 * An app in its deletion window is still the org's (ListDeployApps lists it)
 * and is kept as a member, as its own console keeps showing it with the
 * "scheduled for deletion" banner (Overview/AppDeletion.tsx, per member).
 */

import { Code, ConnectError, type Interceptor } from "@connectrpc/connect";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { groupWorldPack, worldCatalogRow, worldHostedApp, type WorldCatalogJson } from "@/fixtures/shop/groupWorld";

import { openConsole, recordRequests, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));

const WAIT = { timeout: 30_000 };

type Row = WorldCatalogJson["projects"][number];

/** A world project's row with its one app chip replaced (`app`), or none (`null`). */
function rowWith(name: string, app: Record<string, unknown> | null, project: Record<string, unknown> = {}): Row {
  const row = worldCatalogRow({ name, tags: ["team:storefront"], deployedAgo: 1 });
  return { ...row, project: { ...row.project, ...project }, apps: app ? [{ name, repoId: `r-${name}`, subpath: "", ...app }] : [] };
}

/**
 * The Storefront group grown by every kind of row:
 *   payments  its forge.yaml names `payments`, which this org has, deployed from ANOTHER repository (NAME)
 *   notes     code only: no forge.yaml, no app
 *   partner   shared with me (viewer), its app's name matches this org's `partner-api` by name only
 *   wiki      shared with me, its app deployed from its code in THIS org (SOURCE): admitted
 *   archive   its app was moved to another org: the org's list no longer has it (NOT_HOSTED)
 *   sunset    its app is in its deletion window: still the org's, deployed from its code
 */
const grown = (json: WorldCatalogJson): WorldCatalogJson => ({
  ...json,
  projects: [
    ...json.projects,
    rowWith("payments", { link: "PROJECT_APP_LINK_NAME", hosted: worldHostedApp("payments", 2) }),
    rowWith("notes", null, { isForge: false, forgeProjectName: "" }),
    rowWith("partner", { name: "partner-api", link: "PROJECT_APP_LINK_NAME", hosted: worldHostedApp("partner-api", 2) }, { forgeProjectName: "partner-api", viewerAccess: true }),
    rowWith("wiki", { link: "PROJECT_APP_LINK_SOURCE", hosted: worldHostedApp("wiki", 3) }, { viewerAccess: true }),
    rowWith("archive", { link: "PROJECT_APP_LINK_NOT_HOSTED" }),
    rowWith("sunset", { link: "PROJECT_APP_LINK_SOURCE", hosted: worldHostedApp("sunset", 30) }),
  ],
});

/** Whether a request body names `name` as a value (a project, an app), not as a key. */
const names = (body: string, name: string) => new RegExp(`[:\\[,]"${name}"`).test(body);

async function deletePickerOptions(): Promise<string[]> {
  fireEvent.click(await screen.findByTestId("delete-app-open", {}, WAIT));
  const dialog = await screen.findByTestId("delete-app-dialog", {}, WAIT);
  const picker = within(dialog).getByLabelText("App") as HTMLSelectElement;
  return [...picker.options].map((option) => option.value);
}

describe("a group's apps are its projects' own apps in this org", () => {
  beforeAll(stubResizeObserver);

  it("leaves out a same-named app, a code-only project, a name-only shared project and a moved app, names them, and never reads them", async () => {
    const { interceptor, requests } = recordRequests();
    const group = openConsole("environments", "group", { pack: groupWorldPack({ split: true, catalog: grown }), interceptors: [interceptor] });
    const skipped = await screen.findByTestId("app-set-skipped", {}, WAIT);
    expect(skipped).toHaveTextContent("4 projects have no app in this org");
    expect(skipped.getAttribute("title")?.split(", ")).toEqual(["payments", "notes", "partner", "archive"]);

    // The Delete-app picker lists the admitted members only: the undeployed ledger, the shared but
    // source-linked wiki and sunset (in its deletion window) included.
    expect(await deletePickerOptions()).toEqual(["shop", "billing", "search", "ledger", "wiki", "sunset"]);

    // Nothing the set left out is ever asked about; sunset, a member, is.
    await waitFor(() => expect(requests.some((r) => r.method.endsWith("/GetLiveView") && names(r.body, "sunset"))).toBe(true), WAIT);
    for (const name of ["payments", "notes", "partner", "partner-api", "archive"]) {
      expect(requests.filter((r) => names(r.body, name)).map((r) => r.method)).toEqual([]);
    }
    group.unmount();
  }, 120_000);
});

describe("the cap is said, never silent", () => {
  beforeAll(stubResizeObserver);

  it("past 12 apps: the 12 most recently deployed (ties by name), the rest named and openable alone", async () => {
    // 14 apps: shop, billing, search, ledger (never deployed) and app-01…app-10 (10h…19h ago).
    const group = openConsole("environments", "group", { pack: groupWorldPack({ split: true, extraApps: 10 }) });
    const capped = await screen.findByTestId("app-set-capped", {}, WAIT);
    expect(capped).toHaveTextContent("Showing the 12 most recently deployed of 14 apps");
    expect(capped).toHaveTextContent("every figure on this page is theirs");
    // Left out: the oldest deploy and the app never deployed.
    expect(within(capped).getAllByRole("link").map((link) => link.textContent)).toEqual(["ledger", "app-10"]);
    expect(within(capped).getByTestId("app-set-capped-open-app-10").getAttribute("href")).toContain("only=app-10");
    const options = await deletePickerOptions();
    expect(options).toHaveLength(12);
    expect(options).not.toContain("app-10");
    expect(options).not.toContain("ledger");
    group.unmount();
  }, 120_000);

  it("12 apps or fewer: no cap line", async () => {
    const group = openConsole("environments", "group");
    await screen.findByTestId("env-row-prod", {}, WAIT);
    expect(screen.queryByTestId("app-set-capped")).toBeNull();
    group.unmount();
  }, 120_000);
});

describe("a member the set could not read is said, and the page shows the rest", () => {
  beforeAll(stubResizeObserver);

  /** GetLiveView for `app` answered by `answer` (a refusal, or a call that never answers) while `active()` holds. */
  function liveView(app: string, answer: (signal: AbortSignal) => Promise<never>, active: () => boolean = () => true): Interceptor {
    return (next) => async (req) => {
      const project = (req.message as { project?: string }).project;
      if (req.method.name === "GetLiveView" && project === app && active()) return answer(req.signal);
      return next(req);
    };
  }
  const refuse = (code: Code) => async () => {
    throw new ConnectError(`fixture: ${Code[code]}`, code);
  };
  const never = (signal: AbortSignal) => new Promise<never>((_, reject) => signal.addEventListener("abort", () => reject(new ConnectError("aborted", Code.Canceled)), { once: true }));

  it("denied, failed and still loading are told apart; Retry reads the failed ones again", async () => {
    let failing = true;
    const group = openConsole("environments", "group", {
      interceptors: [liveView("billing", refuse(Code.PermissionDenied), () => failing), liveView("search", refuse(Code.Unavailable), () => failing), liveView("ledger", never)],
    });
    // shop's environments are on the page.
    await screen.findByTestId("env-row-prod", {}, WAIT);
    const unread = await screen.findByTestId("app-set-unread", {}, WAIT);
    expect(unread).toHaveTextContent("2 of 4 apps couldn't be read");
    expect(unread).toHaveTextContent("billing (no access), search");
    expect(await screen.findByTestId("app-set-pending", {}, WAIT)).toHaveTextContent("1 of 4 apps is still loading: ledger");

    failing = false;
    fireEvent.click(within(unread).getByTestId("app-set-unread-retry"));
    await waitFor(() => expect(screen.queryByTestId("app-set-unread")).toBeNull(), WAIT);
    expect(screen.getByTestId("app-set-pending")).toHaveTextContent("ledger");
    group.unmount();
  }, 120_000);
});
