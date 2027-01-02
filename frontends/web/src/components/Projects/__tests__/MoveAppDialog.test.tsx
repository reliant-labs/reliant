/**
 * Giving an app to another project. Pinned here: the picker lists only the
 * person's own other projects; the words say nothing changes about who sees the
 * app; the request carries the project the person saw it in; and a server that
 * predates the rpc hides the menu.
 */
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { HostedAppsState, ProjectAppLink } from "@/gen/reliant/v1/project_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";
import { catalogFromResponse, type ProjectCatalog, type ProjectCatalogRow, type WireProjectWithApps } from "@/services/projects/catalog";
import { serviceHandlers } from "@/test/serviceTransport";

const mocks = vi.hoisted(() => ({
  move: vi.fn(),
  notify: vi.fn(),
  error: vi.fn(),
  catalog: undefined as ProjectCatalog | undefined,
}));

vi.mock("@/hooks/project-catalog-queries", () => ({
  useProjectCatalog: () => ({ catalog: mocks.catalog, isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock("@/lib/toast-manager", () => ({ toast: { notify: mocks.notify, error: mocks.error, success: vi.fn() } }));
vi.mock("@/lib/logger", () => ({ logger: { error: vi.fn(), warn: vi.fn(), info: vi.fn(), debug: vi.fn() } }));
vi.mock("../AppChip", () => ({ AppChip: ({ app }: { app: { name: string } }) => <span>{app.name}</span> }));

import { useAppMoveSupport } from "../appMove";
import { ProjectAppsSection } from "../ProjectApps";

function project(id: string, over: { viewerAccess?: boolean; apps?: WireProjectWithApps["apps"] } = {}): WireProjectWithApps {
  return {
    project: {
      id,
      name: id,
      path: `/home/me/${id}`,
      lastActive: "2026-01-01T00:00:00Z",
      createdAt: "2025-01-01T00:00:00Z",
      updatedAt: "2025-01-01T00:00:00Z",
      viewerAccess: over.viewerAccess ?? false,
    } as never,
    repos: [],
    apps: over.apps ?? [],
    checkouts: [],
  };
}

const hosted = (name: string) => ({
  name,
  createdAt: "2026-01-01T00:00:00Z",
  environments: ["prod"],
  hasStaticSite: false,
  sources: [],
  warning: "",
});
const app = (name: string, owns: boolean) => ({ name, repoId: "", subpath: "", link: ProjectAppLink.NAME, hosted: hosted(name), owns });

const rowOf = (id: string) => mocks.catalog!.rows.find((r) => r.key === id) as ProjectCatalogRow;

function renderSection() {
  renderWithTransport(<ProjectAppsSection row={rowOf("web")} />, {
    transport: mockTransport(serviceHandlers("ProjectService", { setAppProject: (req) => mocks.move(req) })),
  });
}

async function openDialog(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole("button", { name: "Actions for shop" }));
  await user.click(screen.getByRole("menuitem", { name: "Move to another project" }));
  return screen.getByRole("dialog", { name: "Move shop to another project" });
}

afterEach(() => setTransport(null));

beforeEach(() => {
  vi.clearAllMocks();
  useAppMoveSupport.setState({ unsupported: false });
  mocks.move.mockResolvedValue({});
  mocks.catalog = catalogFromResponse({
    orgId: "acme",
    hostedAppsState: HostedAppsState.OK,
    projects: [
      project("web", { apps: [app("shop", true), app("named-only", false)] }),
      project("api"),
      project("docs"),
      project("theirs", { viewerAccess: true }),
    ],
    unlinkedApps: [],
  });
});

describe("moving an app to another project", () => {
  it("offers it for the apps the project holds, not the ones its code only names", () => {
    renderSection();
    expect(screen.getByText("Project sharing doesn’t limit who sees these apps.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Actions for shop" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Actions for named-only" })).not.toBeInTheDocument();
  });

  it("lists only your own other projects and moves from the one you saw it in", async () => {
    const user = userEvent.setup();
    renderSection();
    const dialog = await openDialog(user);
    expect(dialog).toHaveTextContent(
      "Moves the app and its environments to this project. Nothing is redeployed. Project sharing doesn’t limit who sees the app.",
    );
    const picker = within(dialog).getByLabelText("Move to");
    expect(within(picker).getAllByRole("option").map((o) => o.textContent)).toEqual(["Choose a project", "api", "docs"]);
    expect(within(dialog).getByRole("button", { name: "Move app" })).toBeDisabled();
    await user.selectOptions(picker, "docs");
    await user.click(within(dialog).getByRole("button", { name: "Move app" }));
    await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith("Moved shop to docs"));
    expect(mocks.move.mock.calls[0][0]).toMatchObject({ appName: "shop", projectId: "docs", expectedProjectId: "web" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("shows the server's refusal and stays open", async () => {
    const user = userEvent.setup();
    mocks.move.mockRejectedValue(new ConnectError("the app is no longer in the project you moved it from", Code.Aborted));
    renderSection();
    const dialog = await openDialog(user);
    await user.selectOptions(within(dialog).getByLabelText("Move to"), "api");
    await user.click(within(dialog).getByRole("button", { name: "Move app" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("no longer in the project");
  });

  it("hides the menu once the server says it cannot move apps", async () => {
    const user = userEvent.setup();
    mocks.move.mockRejectedValue(new ConnectError("unimplemented", Code.Unimplemented));
    renderSection();
    const dialog = await openDialog(user);
    await user.selectOptions(within(dialog).getByLabelText("Move to"), "api");
    await user.click(within(dialog).getByRole("button", { name: "Move app" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Actions for shop" })).not.toBeInTheDocument());
    expect(mocks.error).toHaveBeenCalledWith("This server can’t move apps between projects yet.");
  });
});
