/**
 * The first-run welcome on Projects and the card a finished claim lands on:
 * who sees each, what it replaces, and what its actions do.
 */

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";

import { HostedAppsState } from "@/gen/reliant/v1/project_pb";
import { catalogFromResponse, type ProjectCatalog, type WireHostedApp } from "@/services/projects/catalog";
import { resetShellForTests } from "@/lib/shell";
import type { AppSummary } from "@/services/forge/apps";
import type { CloudEnv } from "@/services/forge/cloudEnvs";

const state = vi.hoisted(() => ({
  catalog: undefined as ProjectCatalog | undefined,
  isLoading: false,
  error: null as Error | null,
  search: {} as Record<string, unknown>,
  setup: "ready" as string,
  user: { id: "u1" } as { id: string } | null,
  apps: [] as AppSummary[],
  appsLoading: false,
  envs: [] as CloudEnv[],
  setting: { status: "missing" } as { status: string; value?: string },
  readSetting: vi.fn(),
  writeSetting: vi.fn(),
  navigate: vi.fn(),
  trackEvent: vi.fn(),
  openAddProject: vi.fn(),
  startBuilding: vi.fn(),
  startChat: vi.fn(),
  goToBilling: vi.fn(),
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => state.navigate,
  useSearch: () => state.search,
  useParams: () => ({}),
  useLocation: () => ({ pathname: "/projects" }),
  Link: ({ to, children, ...rest }: { to: string; children: ReactNode }) => (
    <a href={to} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/lib/settingsPersistence", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/settingsPersistence")>()),
  readSetting: (key: string) => state.readSetting(key),
  upsertStringSetting: (key: string, value: string) => state.writeSetting(key, value),
}));
vi.mock("@/lib/analytics", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/analytics")>()),
  trackEvent: state.trackEvent,
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useDeletedProjects: () => ({ projects: [], failed: false, refetch: vi.fn() }),
}));
vi.mock("@/hooks/project-catalog-queries", () => ({
  useProjectCatalog: () => ({ catalog: state.catalog, isLoading: state.isLoading, error: state.error, refetch: vi.fn() }),
}));
vi.mock("@/hooks/sidebar-project-queries", () => ({
  useSidebarProjectPrefs: () => ({
    prefs: { pinned: new Set(), hidden: new Set(), showAll: false },
    writable: true,
    setPinned: vi.fn(),
    setHidden: vi.fn(),
    setHiddenMany: vi.fn(),
  }),
}));
vi.mock("@/hooks/apps-queries", () => ({
  useApps: () => ({ apps: state.apps, loading: state.appsLoading }),
  useOrgEnvironments: () => ({ data: { envs: state.envs } }),
}));
vi.mock("@/hooks/controlplane/billing-service-hooks_gen", () => ({ useGetCurrentUserUsageBilling: () => ({ data: undefined }) }));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => ({ daemons: [] }) }));
vi.mock("@/hooks/useOnboardingQueries", () => ({ useDaemonList: () => ({ data: [] }) }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [], active: null }) }));
vi.mock("@/hooks/useGoToBilling", () => ({ useGoToBilling: (from: string) => () => state.goToBilling(from) }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => state.user }));
vi.mock("@/store/addProjectDialogStore", () => ({ openAddProject: state.openAddProject }));
vi.mock("../../Forge/Console/AppCodeCard", () => ({ useStartAppChat: () => ({ start: state.startChat, starting: null }) }));
vi.mock("../../Forge/orgAuthority", () => ({ useOrgAuthority: () => "admin" }));
vi.mock("../../Forge/Console/ProjectsOverview", () => ({ ProjectsOverview: () => null }));
vi.mock("../../ForgeShell/ForgeFirstRun", () => ({ ForgeFirstRun: ({ testId }: { testId: string }) => <div data-testid={testId} /> }));
vi.mock("../../Layout/AreaShell", () => ({ AreaShell: ({ children }: { children: ReactNode }) => <>{children}</> }));
vi.mock("../../Layout/sidebar/shellProject", () => ({ useShellSeveral: () => ({ mode: null, rows: [] }) }));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => state.setup }));
vi.mock("../../Apps/startBuilding", () => ({ useStartBuildingApp: () => state.startBuilding }));

import { ClaimedBanner } from "../../Apps/ClaimedBanner";
import { ProjectsBody } from "../../Projects/ProjectsPage";
import { memoryTourStorage, setTourStorage } from "../tourShell";
import { useWelcomeOnScreen } from "../welcomeOnScreen";
import { WELCOME_DISMISSED_SETTING, welcomeDismissedLocalKey } from "../welcomeState";
import { useOnboardingChecklistStore } from "@/store/onboardingChecklistStore";
import { useTourStore } from "@/store/tourStore";

function hosted(name: string, over: Partial<WireHostedApp> = {}): WireHostedApp {
  return { name, createdAt: "2026-01-01T00:00:00Z", environments: ["prod"], hasStaticSite: true, sources: [], warning: "", ...over };
}

function catalog(unlinkedApps: WireHostedApp[] = [], hostedAppsState = HostedAppsState.OK): ProjectCatalog {
  return catalogFromResponse({ orgId: "org-1", hostedAppsState, projects: [], unlinkedApps });
}

function liveApp(name: string, over: Partial<AppSummary> = {}): AppSummary {
  return {
    name,
    previews: 0,
    envs: [
      {
        id: "e1",
        name: "prod",
        preview: false,
        verdict: "converged",
        release: "v1",
        links: [{ workload: "web", url: "https://shop.example.com", host: "shop.example.com", custom: false }],
        loading: false,
        unread: false,
      },
    ],
    ...over,
  } as AppSummary;
}

/** The project the wizard makes for a person who has none. */
function starterCatalog(over: Record<string, unknown> = {}): ProjectCatalog {
  const project = { id: "p1", name: "my-project", path: "/Users/alice/Projects/my-project", ...over };
  return catalogFromResponse({
    orgId: "org-1",
    hostedAppsState: HostedAppsState.OK,
    projects: [{ project, repos: [], apps: [], checkouts: [] }],
    unlinkedApps: [],
  } as never);
}

/** Render and let the dismissal read answer. */
async function renderPage() {
  const view = render(<ProjectsBody />);
  await act(async () => {});
  return view;
}

const events = () => state.trackEvent.mock.calls.map(([name]) => name);

beforeEach(async () => {
  vi.clearAllMocks();
  localStorage.clear();
  Element.prototype.scrollIntoView = vi.fn();
  state.catalog = catalog();
  state.isLoading = false;
  state.error = null;
  state.search = {};
  state.setup = "ready";
  state.user = { id: "u1" };
  state.apps = [];
  state.appsLoading = false;
  state.envs = [];
  state.setting = { status: "missing" };
  state.readSetting.mockImplementation(async () => state.setting);
  state.writeSetting.mockResolvedValue(undefined);
  useOnboardingChecklistStore.setState({ isInitialized: true, completedItems: new Set() });
  setTourStorage(memoryTourStorage());
  useTourStore.getState().reset();
  await useTourStore.getState().loadState();
});

describe("the welcome for a new account", () => {
  it("says what Reliant is, what Reliant Cloud gives and costs, and stands in for the other cards", async () => {
    state.setup = "onboard";
    await renderPage();
    const welcome = screen.getByTestId("welcome");
    expect(within(welcome).getByRole("heading", { name: "Build an app and put it online" })).toBeInTheDocument();
    for (const point of ["A live web address", "A database", "Logs, errors and rollback"]) expect(welcome).toHaveTextContent(point);
    expect(screen.getByTestId("welcome-free")).toHaveTextContent(/free:.*static sites.*needs billing/i);
    expect(screen.queryByTestId("set-up-chats-card")).toBeNull();
    expect(screen.queryByTestId("tour-offer")).toBeNull();
    expect(screen.queryByTestId("projects-empty")).toBeNull();
    // One place to start: the header offers nothing beside it.
    expect(screen.queryByRole("link", { name: "Connect a machine" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add project" })).toBeNull();
    expect(events()).toEqual(["welcome_shown"]);
  });

  it("greets a person who finished the wizard, with its project listed under the welcome", async () => {
    state.catalog = starterCatalog();
    await renderPage();
    expect(screen.getByTestId("welcome")).toBeInTheDocument();
    expect(screen.getByText("my-project")).toBeInTheDocument();
    expect(localStorage.getItem(welcomeDismissedLocalKey("u1"))).toBeNull();
  });

  it.each([
    ["they have chatted", () => useOnboardingChecklistStore.setState({ completedItems: new Set(["start-chat"]) })],
    ["it is a project of their own naming", () => { state.catalog = starterCatalog({ name: "shop" }); }],
    ["it has a repository", () => { state.catalog = starterCatalog({ remoteKey: "github.com/acme/my-project" }); }],
  ])("does not greet them once %s, now or after deleting it", async (_when, arrange) => {
    state.catalog = starterCatalog();
    arrange();
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(localStorage.getItem(welcomeDismissedLocalKey("u1"))).toBe("true");
  });

  it("decides nothing about the wizard's project until it is known whether they chatted", async () => {
    useOnboardingChecklistStore.setState({ isInitialized: false });
    state.catalog = starterCatalog();
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(localStorage.getItem(welcomeDismissedLocalKey("u1"))).toBeNull();
  });

  it("leads with Build an app, and offers existing code, a sample app and a chat", async () => {
    await renderPage();
    fireEvent.click(screen.getByTestId("welcome-build-app"));
    expect(state.startBuilding).toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("welcome-add-code"));
    expect(state.openAddProject).toHaveBeenCalledWith();
    fireEvent.click(screen.getByTestId("welcome-sample-app"));
    const { search } = state.navigate.mock.calls.at(-1)![0] as { search: (prev: object) => object };
    expect(search({})).toEqual({ tour: "pick:menu:forge" });
    const chat = screen.getByRole("link", { name: "Chat without a project" });
    expect(chat).toHaveAttribute("href", "/new?general=1");
    fireEvent.click(chat);
    expect(state.navigate).toHaveBeenLastCalledWith({ href: "/new?general=1" });
    expect(state.trackEvent.mock.calls.filter(([name]) => name === "welcome_action_chosen").map(([, props]) => props.action)).toEqual([
      "build_app",
      "add_code",
      "sample_app",
      "chat",
    ]);
  });

  it("keeps deploying with their own agent one click away for someone with no computer", async () => {
    state.setup = "connect-machine";
    await renderPage();
    expect(screen.queryByTestId("projects-deploy-first-app")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Or deploy with a coding agent you already use" }));
    expect(screen.getByTestId("projects-deploy-first-app")).toBeInTheDocument();
  });

  it("does not hide that apps cannot be read", async () => {
    state.catalog = catalog([], HostedAppsState.NO_ACCESS);
    await renderPage();
    expect(screen.getByTestId("welcome")).toBeInTheDocument();
    expect(screen.getByTestId("projects-apps-no-access")).toBeInTheDocument();
  });

  it("waits for the dismissal read, showing neither it nor what it replaces", async () => {
    state.setup = "onboard";
    state.readSetting.mockReturnValue(new Promise(() => {}));
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.queryByTestId("set-up-chats-card")).toBeNull();
    expect(screen.queryByTestId("tour-offer")).toBeNull();
    expect(screen.getByTestId("projects-loading")).toBeInTheDocument();
  });
});

describe("who does not get the welcome", () => {
  it("someone with an app, who is remembered as not new", async () => {
    state.catalog = catalog([hosted("shop")]);
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.getByRole("link", { name: "Open the shop app" })).toBeInTheDocument();
    expect(state.readSetting).not.toHaveBeenCalledWith(WELCOME_DISMISSED_SETTING);
    expect(localStorage.getItem(welcomeDismissedLocalKey("u1"))).toBe("true");
  });

  it("nobody, while the catalog is loading", async () => {
    state.catalog = undefined;
    state.isLoading = true;
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.queryByTestId("set-up-chats-card")).toBeNull();
    expect(screen.queryByTestId("tour-offer")).toBeNull();
    expect(events()).toEqual([]);
  });

  it("someone whose projects failed to load, who sees the error", async () => {
    state.catalog = undefined;
    state.error = new Error("boom");
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.getByTestId("projects-error")).toBeInTheDocument();
  });

  it("someone whose apps could not be reached, who may have some", async () => {
    state.catalog = catalog([], HostedAppsState.UNAVAILABLE);
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.getByTestId("projects-apps-unavailable")).toBeInTheDocument();
  });
});

describe("dismissing the welcome", () => {
  it("is saved for the account, and the usual page takes its place", async () => {
    state.setup = "onboard";
    const view = await renderPage();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss welcome" }));
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.getByTestId("set-up-chats-card")).toBeInTheDocument();
    expect(screen.getByTestId("projects-empty")).toBeInTheDocument();
    expect(state.writeSetting).toHaveBeenCalledWith(WELCOME_DISMISSED_SETTING, "true");
    expect(events()).toContain("welcome_dismissed");

    // This device remembers it even when the setting cannot be read.
    view.unmount();
    state.setting = { status: "error" };
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
  });

  it("stays dismissed from another device", async () => {
    state.setting = { status: "found", value: "true" };
    await renderPage();
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.getByTestId("projects-empty")).toBeInTheDocument();
  });

  it("is each account's own", async () => {
    localStorage.setItem(welcomeDismissedLocalKey("someone-else"), "true");
    await renderPage();
    expect(screen.getByTestId("welcome")).toBeInTheDocument();
  });
});

describe("what the page tells the Setup Guide", () => {
  const onScreen = () => useWelcomeOnScreen.getState().onScreen;

  it("the welcome has the page while the list first loads and while it shows, until dismissed", async () => {
    state.catalog = undefined;
    state.isLoading = true;
    const view = await renderPage();
    expect(onScreen()).toBe(true);
    state.catalog = catalog();
    state.isLoading = false;
    view.rerender(<ProjectsBody />);
    await act(async () => {});
    expect(screen.getByTestId("welcome")).toBeInTheDocument();
    expect(onScreen()).toBe(true);
    fireEvent.click(screen.getByTestId("welcome-dismiss"));
    expect(onScreen()).toBe(false);
  });

  it("is off for someone with an app", async () => {
    state.catalog = catalog([hosted("shop")]);
    await renderPage();
    expect(onScreen()).toBe(false);
  });
});

describe("the empty list after the welcome is dismissed", () => {
  beforeEach(() => {
    localStorage.setItem(welcomeDismissedLocalKey("u1"), "true");
  });

  it("leads with New project for someone with a computer, the one filled button", async () => {
    await renderPage();
    const empty = screen.getByTestId("projects-empty");
    expect(empty).toHaveTextContent("Start a new project, or clone a repository or open a folder");
    const buttons = within(empty).getAllByRole("button");
    expect(buttons.map((button) => button.textContent)).toEqual(["New project", "Clone a repository", "Open a folder"]);
    fireEvent.click(buttons[0]!);
    expect(state.openAddProject).toHaveBeenCalledWith("create");
    expect(screen.getByRole("button", { name: "Add project" }).className).not.toContain("bg-accent");
  });

  it("keeps Connect a machine first without one, and says a project without a repo stays chat-only", async () => {
    state.setup = "connect-machine";
    await renderPage();
    const empty = screen.getByTestId("projects-empty");
    expect(within(empty).getByRole("link", { name: "Connect a machine" })).toHaveAttribute("href", "/settings/machines");
    expect(within(empty).queryByRole("button", { name: "New project" })).toBeNull();
    const chatOnly = within(empty).getByRole("button", { name: "Start without a repo" });
    expect(chatOnly).toHaveAccessibleDescription(/stays chat-only/);
    fireEvent.click(chatOnly);
    expect(state.openAddProject).toHaveBeenCalledWith("new");
  });
});

describe("the card a finished claim lands on", () => {
  beforeEach(() => {
    state.search = { show: "apps", claimed: "shop" };
    state.catalog = catalog([hosted("shop")]);
    state.apps = [liveApp("shop", { projectId: "p1" })];
  });

  it("offers the next steps for that app", async () => {
    await renderPage();
    const card = screen.getByTestId("apps-claimed");
    expect(within(card).getByRole("heading", { name: "Your app is live and yours" })).toBeInTheDocument();
    expect(card).toHaveTextContent("shop is yours now");
    expect(screen.getByTestId("claimed-open")).toHaveAttribute("href", "https://shop.example.com");
    expect(screen.getByRole("link", { name: "Add a custom domain" })).toHaveAttribute("href", "/forge/p/shop/domains");
    expect(screen.getByRole("link", { name: "See visitors" })).toHaveAttribute("href", "/forge/p/shop/analytics");
    expect(screen.getByRole("link", { name: "See errors" })).toHaveAttribute("href", "/forge/p/shop/observability/errors");
    fireEvent.click(screen.getByTestId("claimed-change"));
    expect(state.startChat).toHaveBeenCalledWith("p1");
    expect(state.trackEvent).toHaveBeenCalledWith("claim_next_step_chosen", { step: "change" });
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.queryByTestId("tour-offer")).toBeNull();
  });

  it("asks for the code first when no project holds it", async () => {
    state.apps = [liveApp("shop")];
    await renderPage();
    expect(screen.getByTestId("apps-claimed")).toHaveTextContent("open its code here first");
    fireEvent.click(screen.getByTestId("claimed-change"));
    expect(state.openAddProject).toHaveBeenCalledWith();
  });

  it("sends someone with no computer to connect one, not to a project without files", async () => {
    state.setup = "connect-machine";
    state.apps = [liveApp("shop")];
    await renderPage();
    fireEvent.click(screen.getByTestId("claimed-change"));
    expect(state.navigate).toHaveBeenLastCalledWith({ href: "/settings/machines" });
    expect(state.openAddProject).not.toHaveBeenCalled();
  });

  it("is shown, not the welcome, while the app is not listed yet", async () => {
    state.catalog = catalog();
    state.apps = [];
    await renderPage();
    expect(screen.getByTestId("apps-claimed")).toHaveTextContent("It can take a moment to appear in this list.");
    expect(screen.queryByTestId("welcome")).toBeNull();
    expect(screen.queryByText("No projects yet")).toBeNull();
    expect(screen.getByTestId("projects-claim-pending")).toHaveTextContent("shop isn’t in this list yet.");
    expect(screen.getByRole("link", { name: "Open its console" })).toHaveAttribute("href", "/forge/p/shop");
  });

  it("holds the open button while the address is still being read", async () => {
    state.apps = [];
    state.appsLoading = true;
    await renderPage();
    expect(screen.getByTestId("claimed-open")).toBeDisabled();
  });

  const held = (project: string, callerCanResolve = true) =>
    ({ id: `held-${project}`, project, name: "prod", kind: "persistent", waitingOnBilling: { callerCanResolve } }) as CloudEnv;
  const offline = () => [liveApp("shop", { projectId: "p1", envs: [] })];

  it("says a held deploy waits for billing, not that it is live, and says it once", async () => {
    state.apps = offline();
    state.envs = [held("shop")];
    await renderPage();
    const card = screen.getByTestId("apps-claimed");
    expect(within(card).getByRole("heading", { name: "Your app is yours, and waiting for billing" })).toBeInTheDocument();
    expect(card).toHaveTextContent("goes online by itself once Reliant Cloud billing is on");
    expect(screen.queryByTestId("waiting-on-billing")).toBeNull();
    expect(screen.queryByTestId("claimed-visitors")).toBeNull();
    expect(screen.getByRole("link", { name: "See the deploy" })).toHaveAttribute("href", "/forge/p/shop/environments/prod");
    fireEvent.click(within(card).getByRole("button", { name: "Turn on billing" }));
    expect(state.goToBilling).toHaveBeenCalledWith("forge");
    expect(state.trackEvent).toHaveBeenCalledWith("claim_next_step_chosen", { step: "billing" });
  });

  it("tells someone who cannot turn billing on who can", async () => {
    state.apps = offline();
    state.envs = [held("shop", false)];
    await renderPage();
    expect(screen.getByTestId("apps-claimed")).toHaveTextContent("Only an organization owner or admin can turn billing on");
    expect(screen.queryByTestId("claimed-billing")).toBeNull();
  });

  it("keeps the billing card when other deploys are held too", async () => {
    state.apps = offline();
    state.envs = [held("shop"), held("blog")];
    await renderPage();
    expect(screen.getByTestId("waiting-on-billing")).toHaveTextContent("2 deploys are waiting for billing");
  });

  it("stays live while an older version serves and a newer deploy is held", async () => {
    state.envs = [held("shop")];
    await renderPage();
    expect(screen.getByRole("heading", { name: "Your app is live and yours" })).toBeInTheDocument();
    expect(screen.getByTestId("claimed-open")).toHaveAttribute("href", "https://shop.example.com");
    expect(screen.getByTestId("waiting-on-billing")).toBeInTheDocument();
  });

  it("does not call a paused site live", async () => {
    state.search = { show: "apps", claimed: "shop", pausedSite: "shop", kept: "existing" };
    await renderPage();
    const card = screen.getByTestId("apps-claimed");
    expect(within(card).getByRole("heading", { name: "Your app is yours, but paused" })).toBeInTheDocument();
    expect(screen.getByTestId("apps-claimed-paused")).toHaveTextContent("You kept free hosting where it was. shop is paused.");
    expect(screen.getByTestId("claimed-open")).toHaveAttribute("href", "/forge/p/shop");
    fireEvent.click(within(card).getByRole("button", { name: "Review billing" }));
    expect(state.goToBilling).toHaveBeenCalledWith("upgrade");
  });
});

describe("the same card in the forge shell, where a claim link opens", () => {
  beforeEach(() => resetShellForTests("forge"));
  afterEach(() => resetShellForTests());

  it("offers the site, a domain and how it is doing, and no agents or way to the console it is on", async () => {
    state.apps = [liveApp("shop")];
    render(<ClaimedBanner name="shop" listed loading={false} paused={null} inConsole />);
    await act(async () => {});
    expect(screen.getByTestId("claimed-open")).toHaveAttribute("href", "https://shop.example.com");
    expect(screen.getByRole("link", { name: "Add a custom domain" })).toBeInTheDocument();
    expect(screen.queryByTestId("claimed-change")).toBeNull();
    expect(screen.getByTestId("apps-claimed")).not.toHaveTextContent(/agent|code here/);
  });

  it("has no console button when the site has no address", async () => {
    state.apps = [liveApp("shop", { envs: [] })];
    render(<ClaimedBanner name="shop" listed loading={false} paused={null} inConsole />);
    await act(async () => {});
    expect(screen.queryByTestId("claimed-open")).toBeNull();
  });
});

