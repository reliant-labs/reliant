// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Releases (ReleasesAggregatePage): one newest-first timeline
 * for the projects in scope over ListReleases.projects, paged by the
 * server's cursor, a Project column with the pre-project releases as
 * "(no project)", the drill-down hint, and the read's failure states.
 */

import type { ReactNode } from "react";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, describe, expect, it, vi } from "vitest";

const nav = vi.hoisted(() => ({ navigateWithShellScope: vi.fn(), setLastPick: vi.fn() }));

vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: nav.navigateWithShellScope }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: nav.setLastPick }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => ({ ready: true, orgId: "org-1", error: null, retry: () => {} }),
}));

import type { ListDeployReleasesRequest } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";

import type { SeveralApp } from "../../Console/severalProjects";
import { ReleasesAggregatePage } from "../ReleasesAggregatePage";

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
];

// A fixed moment: the rows are ordered by the server, and no assertion reads a relative time.
const NOW = Date.UTC(2026, 10, 18, 15, 30);

function release(id: string, project: string, version: string, hoursAgo: number, subject: string) {
  return {
    id,
    project,
    version,
    gitCommit: `${id}0123456789abcdef`,
    createdAt: timestampFromMs(NOW - hoursAgo * 3_600_000),
    provenance: { commitSubject: subject, commitAuthor: "Ada", branch: "main" },
  };
}

const PAGE_1 = {
  releases: [release("rel-3", "shop", "v1.3.0", 1, "Faster checkout"), release("rel-legacy", "", "v0.9.0", 2, "Before projects"), release("rel-2", "blog", "v2.0.0", 3, "New feed")],
  nextBeforeReleaseId: "rel-2",
};
const PAGE_2 = { releases: [release("rel-1", "shop", "v1.2.0", 30, "Older shop release")], nextBeforeReleaseId: "" };

function renderPage(list: (req: ListDeployReleasesRequest) => unknown, mode: "many" | "all" = "many", apps: readonly SeveralApp[] = APPS) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const scope = createTransportScope({ id: "releases-aggregate-test", queryClient: client, transport: mockTransport({ "DeployService.ListReleases": list as never }) });
  const wrapper = ({ children }: { children: ReactNode }) => <TransportScopeProvider scope={scope}>{children}</TransportScopeProvider>;
  return render(<ReleasesAggregatePage page={{ kind: "releases" }} apps={apps} mode={mode} />, { wrapper });
}

afterEach(() => {
  cleanup();
  nav.navigateWithShellScope.mockClear();
  nav.setLastPick.mockClear();
});

describe("the aggregate Releases", () => {
  it("reads one timeline for the projects, newest first as the server merged it, with the pre-project releases once", async () => {
    const list = vi.fn((req: ListDeployReleasesRequest) => (req.beforeReleaseId ? PAGE_2 : PAGE_1));
    renderPage(list);
    const timeline = await screen.findByTestId("releases-aggregate-list");
    expect(list).toHaveBeenCalledTimes(1);
    expect(list.mock.calls[0]![0].projects).toEqual(["blog", "shop"]);
    expect(list.mock.calls[0]![0].project).toBeUndefined();
    expect(list.mock.calls[0]![0].orgId).toBe("org-1");
    const rows = within(timeline).getAllByRole("listitem");
    expect(rows.map((row) => within(row).getByTestId("merged-row-project").textContent)).toEqual(["Shop", "(no project)", "Blog"]);
    expect(within(rows[0]!).getByText("Faster checkout")).toBeInTheDocument();
    // A release opens in its project alone; a pre-project one belongs to no project's page.
    expect(rows[0]).toHaveAttribute("href", "/forge/p/shop/releases/v1.3.0");
    expect(rows[1]!.tagName).toBe("DIV");
    expect(screen.queryByRole("note")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page shows where each release is live across its environments, and promotes one.");
  });

  it("pages on with the server's cursor until it gives none", async () => {
    const user = userEvent.setup();
    const list = vi.fn((req: ListDeployReleasesRequest) => (req.beforeReleaseId ? PAGE_2 : PAGE_1));
    renderPage(list);
    await user.click(await screen.findByTestId("releases-aggregate-more"));
    expect(await screen.findByText("Older shop release")).toBeInTheDocument();
    expect(list.mock.calls[1]![0]).toMatchObject({ beforeReleaseId: "rel-2", projects: ["blog", "shop"] });
    expect(screen.queryByTestId("releases-aggregate-more")).toBeNull();
  });

  it("asks for the org's timeline for every project", async () => {
    const list = vi.fn((_req: ListDeployReleasesRequest) => PAGE_2);
    renderPage(list, "all");
    await screen.findByTestId("releases-aggregate-list");
    expect(list.mock.calls[0]![0].projects).toEqual([]);
    expect(list.mock.calls[0]![0].project).toBeUndefined();
  });

  it("holds an older server's answer, which ignores the projects, to the projects named", async () => {
    // A server from before ListReleases.projects lists every project's releases, with no cursor.
    renderPage(() => ({ releases: [release("rel-x", "other", "v9.0.0", 1, "Not ours"), release("rel-3", "shop", "v1.3.0", 2, "Faster checkout")] }));
    const timeline = await screen.findByTestId("releases-aggregate-list");
    expect(within(timeline).getAllByRole("listitem")).toHaveLength(1);
    expect(screen.queryByText("Not ours")).toBeNull();
    expect(screen.queryByTestId("releases-aggregate-more")).toBeNull();
    expect(screen.getByTestId("releases-aggregate-incomplete")).toHaveTextContent("Older selected-project releases may be missing");
  });

  it("does not claim an empty timeline when a bounded legacy page has only unrelated releases", async () => {
    const list = vi.fn(() => ({
      releases: Array.from({ length: 50 }, (_, i) => release(`other-${i}`, "other", `v${i}`, 1, "Not ours")),
    }));
    renderPage(list);
    expect(await screen.findByTestId("releases-aggregate-incomplete")).toHaveTextContent("update the server");
    expect(screen.queryByTestId("releases-aggregate-empty")).toBeNull();
    expect(screen.queryByTestId("releases-aggregate-more")).toBeNull();
    expect(list).toHaveBeenCalledTimes(1);
  });

  it("skips unrelated cursor pages before showing a selected release", async () => {
    const list = vi.fn((req: ListDeployReleasesRequest) => req.beforeReleaseId ? PAGE_2 : {
      releases: [release("other-1", "other", "v9", 1, "Not ours")], nextBeforeReleaseId: "other-1",
    });
    renderPage(list);
    expect(await screen.findByText("Older shop release")).toBeInTheDocument();
    expect(list).toHaveBeenCalledTimes(2);
    expect(screen.queryByTestId("releases-aggregate-empty")).toBeNull();
  });

  it("bounds empty-page scans and lets the reader continue instead of claiming there are no releases", async () => {
    let count = 0;
    const list = vi.fn(() => ++count <= 10 ? {
      releases: [release(`other-${count}`, "other", "v9", 1, "Not ours")], nextBeforeReleaseId: `other-${count}`,
    } : PAGE_2);
    renderPage(list);
    expect(await screen.findByTestId("releases-aggregate-searching")).toHaveTextContent("Continue");
    expect(list).toHaveBeenCalledTimes(10);
    expect(screen.queryByTestId("releases-aggregate-empty")).toBeNull();
    await userEvent.setup().click(screen.getByTestId("releases-aggregate-more"));
    expect(await screen.findByText("Older shop release")).toBeInTheDocument();
    expect(list).toHaveBeenCalledTimes(11);
  });

  it("drills into the release's project alone", async () => {
    const user = userEvent.setup();
    renderPage(() => PAGE_1);
    await user.click(await screen.findByTestId("releases-aggregate-row-rel-2"));
    expect(nav.setLastPick).toHaveBeenCalledWith("p2");
    expect(nav.navigateWithShellScope).toHaveBeenCalledWith(undefined, { to: "/forge/p/blog/releases/v2.0.0" });
  });

  it("says when the reader may not read these releases", async () => {
    renderPage(() => {
      throw new ConnectError("denied", Code.PermissionDenied);
    });
    expect(await screen.findByTestId("releases-aggregate-failed-denied")).toHaveTextContent("You can't read these projects' releases");
    expect(screen.queryByTestId("releases-aggregate-list")).toBeNull();
  });

  it("asks the reader to narrow a selection larger than one read, and reads nothing", () => {
    const list = vi.fn(() => PAGE_1);
    const many = Array.from({ length: 51 }, (_, i) => ({ key: `k${i}`, name: `App ${i}`, app: `app-${i}` }));
    renderPage(list, "many", many);
    expect(screen.getByTestId("aggregate-too-many")).toHaveTextContent("One timeline covers at most 50 projects.");
    expect(list).not.toHaveBeenCalled();
  });
});
