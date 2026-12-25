// Copyright (c) 2026 Reliant Labs

/**
 * The Configure and runtime pages across several apps, blended
 * (dev-docs/design/group-console.md): Services and Storage (which blend
 * themselves), Environments, Data, Secrets, Domains and Auth. Each shows
 * every shown app's items in one list, each tagged with its app; `?only=`
 * narrows; an app left out is named in the notes; nothing asks the reader to
 * select one project.
 */

import type { ReactNode } from "react";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { AppEnv, AppSummary } from "@/services/forge/apps";

const state = vi.hoisted(() => ({ search: {} as Record<string, unknown>, navigate: vi.fn() }));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useSearch: () => state.search,
  useNavigate: () => state.navigate,
  useParams: () => ({}),
}));
// The Data cards draw CPU and memory with UPlotChart; uPlot needs a canvas jsdom lacks.
vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: ReactNode }) => <>{children}</> }));
vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (s: { set: (key: string) => void }) => unknown) => select({ set: () => {} }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test",
  hasControlPlane: true,
}));

const env = (app: string, name: string, extra: Partial<AppEnv> = {}): AppEnv => ({
  id: `${app}-${name}`,
  name,
  preview: false,
  verdict: "converged",
  release: "v1.2.0",
  deployedAt: "2026-12-01T10:00:00Z",
  links: [],
  loading: false,
  unread: false,
  ...extra,
});

// shop: prod and staging; blog: prod (degraded); lab: staging only; docs: never deployed.
const SUMMARIES: AppSummary[] = [
  { name: "shop", envs: [env("shop", "prod"), env("shop", "staging")], previews: 1, lastDeployedAt: "2026-12-01T10:00:00Z" },
  { name: "blog", envs: [env("blog", "prod", { verdict: "degraded", release: "v3.0.0" })], previews: 0, lastDeployedAt: "2026-12-02T10:00:00Z" },
  { name: "lab", envs: [env("lab", "staging")], previews: 0, lastDeployedAt: "2026-11-01T10:00:00Z" },
];
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: SUMMARIES, loading: false }) }));
// Each app's releases, newest first (Environments counts the newer ones waiting for each environment).
const RELEASE_LISTS = new Map([
  ["shop", { data: [{ version: "v1.3.0" }, { version: "v1.2.0" }] }],
  ["blog", { data: [{ version: "v3.0.0" }] }],
  ["lab", { data: [{ version: "v1.2.0" }] }],
]);
vi.mock("@/hooks/release-queries", () => ({ useProjectReleases: (app: string) => RELEASE_LISTS.get(app) ?? { data: undefined } }));
// The promote plan's dialog, as the console's promote flow opens it.
vi.mock("../../Promote/PromoteDialog", () => ({
  PromoteDialog: ({ title, projectId }: { title: string; projectId: string }) => <div data-testid="plan-dialog">{`${title} in ${projectId}`}</div>,
}));

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Lab", app: "lab", deployed: true },
  { key: "p4", name: "Docs", app: "docs", deployed: false },
];

// ── The per-app reads each page makes, answered per app (stable objects: probes compare results by identity) ──

const roster = (app: string) => ({
  isLoading: false,
  resolvingName: false,
  topology: { isLoading: false },
  live: { data: { availability: "available" } },
  envs: [
    { name: "prod", lifecycle: "deployed", source: "backend", live: { id: `${app}-prod` } },
    ...(app === "shop" ? [{ name: "qa", lifecycle: "deployed", source: "checkout", live: null }] : []),
  ],
});
const ROSTERS = new Map(APPS.map((candidate) => [candidate.app, roster(candidate.app)]));
vi.mock("../../Console/consoleHost", () => ({
  useConsoleReliantProject: (app: string) => ({ listed: true, projectId: `pid-${app}`, candidates: null }),
}));

const SECRET_LISTINGS: Record<string, { name: string; currentVersion: number; updatedAt?: string }[]> = {
  "shop-prod": [{ name: "SHOP_TOKEN", currentVersion: 2, updatedAt: "2026-12-01T10:00:00Z" }],
  "blog-prod": [{ name: "BLOG_TOKEN", currentVersion: 1 }],
};
const SHAPES = new Map([["shop-prod", { shape: { secrets: [{ name: "STRIPE_KEY", provider: "hosted" }] }, isLoading: false, error: null }]]);
vi.mock("@/hooks/forge-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/forge-queries")>()),
  useForgeRoster: (_projectId: string | null, app: string) => ROSTERS.get(app),
  managedSecretsQueryOptions: (envName: string | null | undefined, target: { kind: string; environmentId?: string } | null) => {
    const id = target?.kind === "lookup" ? target.environmentId! : "";
    return { queryKey: ["blend-secrets", id, envName], queryFn: async () => ({ secrets: SECRET_LISTINGS[id] ?? [], protected: false }), retry: false };
  },
  useEnvironmentShapes: (ids: readonly string[]) => new Map(ids.flatMap((id) => (SHAPES.has(id) ? [[id, SHAPES.get(id)!]] : []))),
}));

// Services and Data read each app's live state.
const serviceRow = (name: string, tone: "success" | "danger", envName = "prod") => ({
  type: "database" as const,
  key: `${envName}/${name}`,
  name,
  envName,
  kindLabel: "Managed Postgres",
  tone,
  status: tone === "danger" ? "Degraded" : "Live",
  release: "",
});
const hosted = (app: string) =>
  new Map([["prod", new Map([[`${app}-db`, { name: `${app}-db`, tier: "database", verdict: app === "blog" ? "degraded" : "converged" }]])]]);
const LIVE = new Map(
  APPS.map((candidate) => [
    candidate.app,
    {
      rows: candidate.app === "blog" ? [serviceRow("blog-api", "danger")] : [serviceRow(`${candidate.app}-api`, "success")],
      envs: [{ id: `${candidate.app}-prod`, name: "prod" }],
      envsLoading: false,
      hosted: hosted(candidate.app),
      hostedLoading: false,
      listed: { isLoading: false, data: { workloads: [], jobs: [] } },
      red: { isLoading: false },
      orgId: "org-1",
    },
  ]),
);
vi.mock("../../LiveState/useAppLiveState", () => ({ useAppLiveState: (app: string) => LIVE.get(app) }));
vi.mock("../../Data/useManagedDatabase", () => ({ useManagedDatabase: () => ({ state: "unavailable" }) }));

const BUCKETS = new Map(
  ["shop-prod", "blog-prod", "shop-staging", "lab-staging"].map((id) => [
    id,
    { isLoading: false, error: null, data: { buckets: [{ name: `${id}-uploads`, runtime: "hosted", publicRead: false, reachable: id !== "blog-prod", unreachableReason: "" }] } },
  ]),
);
vi.mock("../../Storage/useStorageBrowser", () => ({
  useBrowsableBucketLists: (ids: readonly string[]) => ids.map((id) => BUCKETS.get(id)),
  useBrowsableBuckets: (id: string) => BUCKETS.get(id),
}));

const binding = (environmentId: string, target: string) => ({ id: `b-${environmentId}`, domainId: "", environmentId, target, redirectTo: "" });
const DOMAINS = {
  availability: "available",
  detail: "",
  domains: [
    { id: "d1", hostname: "shop.example.com", state: "live", origin: "external", requiredRecords: [], lastError: "", binding: binding("shop-prod", "web") },
    { id: "d2", hostname: "blog.example.com", state: "failed", origin: "external", requiredRecords: [], lastError: "DNS mismatch", binding: binding("blog-prod", "site") },
    { id: "d3", hostname: "spare.example.com", state: "pending-dns", origin: "external", requiredRecords: [], lastError: "", binding: null },
  ],
};
const MUTATION = { mutate: vi.fn(), isPending: false, error: null, variables: undefined };
vi.mock("@/hooks/forge-domain-queries", () => ({
  useForgeDomains: () => ({ data: DOMAINS, isLoading: false }),
  useUnbindDomain: () => MUTATION,
  useRemoveDomain: () => MUTATION,
  useVerifyDomain: () => MUTATION,
  useBindDomain: () => MUTATION,
  useAddDomain: () => MUTATION,
}));

const identityStatus = (hasInstance: boolean) => ({
  hasInstance,
  state: "ready",
  issuer: "https://id.example.com",
  apps: [{ name: "web", clientId: "c1", brokerExpiresAtMs: null }],
  mailDelivery: "smtp",
  refused: "",
  notEnabledReason: hasInstance ? "unknown" : "not-declared",
  notEnabledMessage: "",
});
const STATUS = new Map([
  ["shop-prod", { data: identityStatus(true), error: null, isLoading: false }],
  ["blog-prod", { data: identityStatus(true), error: null, isLoading: false }],
]);
const user = (id: string, email: string, lastSignInAtMs: number | null) => ({ userId: id, email, displayName: "", state: "active", roles: ["admin"], createdAtMs: null, lastSignInAtMs });
const USERS = new Map([
  ["shop-prod", { data: { pages: [{ users: [user("u1", "ana@shop.test", 1_000)], totalSize: 1 }] }, isLoading: false, hasNextPage: false }],
  ["blog-prod", { data: { pages: [{ users: [user("u2", "ben@blog.test", 2_000)], totalSize: 3 }] }, isLoading: false, hasNextPage: true }],
]);
vi.mock("@/hooks/identity-queries", () => ({
  useIdentityOrg: () => ({ orgId: "org-1", isLoading: false, error: null }),
  useIdentityStatus: (_org: string, envId: string) => STATUS.get(envId),
  useIdentityUsers: (_org: string, envId: string) => USERS.get(envId),
}));

const { ServicesAcrossProjects } = await import("../../Services/ServicesPages");
const { StorageAcrossProjects } = await import("../../Storage/StorageOverview");
const { EnvironmentsBlendedPage } = await import("../EnvironmentsBlendedPage");
const { DataBlendedPage } = await import("../../Data/DataBlendedPage");
const { SecretsBlendedPage } = await import("../../Secrets/SecretsBlendedPage");
const { DomainsBlendedPage } = await import("../../Domains/DomainsBlendedPage");
const { AuthBlendedPage } = await import("../../Users/AuthBlendedPage");

function renderPage(node: ReactNode) {
  return render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>{node}</QueryClientProvider>);
}

/** The rows of `testId`-prefixed items, in order, by their test id. */
const rowIds = (prefix: string) => screen.queryAllByTestId(new RegExp(`^${prefix}`)).map((row) => row.getAttribute("data-testid"));

function expectNoPickOne() {
  expect(screen.queryByText(/select one project/i)).toBeNull();
}

beforeEach(() => {
  state.search = { env: "prod" };
  state.navigate.mockClear();
});
afterEach(cleanup);

describe("Services across several apps", () => {
  it("lists every shown app's rows in one table, tagged, attention first, strict on the environment", () => {
    renderPage(<ServicesAcrossProjects apps={APPS} mode="many" />);
    // blog's degraded row leads; lab (no prod) and docs (not deployed) are not read.
    expect(rowIds("services-row-")).toEqual(["services-row-blog-blog-api", "services-row-shop-shop-api"]);
    expect(within(screen.getByTestId("services-row-shop-shop-api")).getByTestId("app-tag-shop")).toHaveAttribute("href", "/forge/p/shop/services");
    expect(within(screen.getByTestId("services-row-blog-blog-api")).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(screen.getByTestId("blend-notes")).toHaveTextContent("No prod: Lab · Not deployed: Docs");
    expect(screen.getByTestId("blend-facts")).toHaveTextContent("2 of 4 apps in prod");
    expectNoPickOne();
  });

  it("narrows to the app `?only=` names", () => {
    state.search = { env: "prod", only: "shop" };
    renderPage(<ServicesAcrossProjects apps={APPS} mode="many" />);
    expect(rowIds("services-row-")).toEqual(["services-row-shop-shop-api"]);
    // One app shown: no App column.
    expect(screen.queryByTestId(/^app-tag-/)).toBeNull();
    expect(screen.queryByRole("columnheader", { name: "App" })).toBeNull();
  });
});

describe("Storage across several apps", () => {
  it("lists every shown app's buckets in the chosen environment, tagged, the unreachable first", () => {
    renderPage(<StorageAcrossProjects apps={APPS} mode="many" />);
    expect(rowIds("storage-bucket-")).toEqual(["storage-bucket-blog-prod-blog-prod-uploads", "storage-bucket-shop-prod-shop-prod-uploads"]);
    expect(within(screen.getByTestId("storage-bucket-shop-prod-shop-prod-uploads")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(screen.getByTestId("blend-notes")).toHaveTextContent("Not deployed: Docs");
    expectNoPickOne();
  });

  it("narrows with `?only=`", () => {
    state.search = { env: "staging", only: "lab" };
    renderPage(<StorageAcrossProjects apps={APPS} mode="many" />);
    expect(rowIds("storage-bucket-")).toEqual(["storage-bucket-lab-staging-lab-staging-uploads"]);
  });
});

describe("EnvironmentsBlendedPage", () => {
  it("draws apps × environments, worst first, each cell opening that environment in its app", async () => {
    renderPage(<EnvironmentsBlendedPage page={{ kind: "environments" }} apps={APPS} mode="many" />);
    // Not narrowed by the top bar's prod: lab (staging only) is a row too.
    expect(rowIds("environments-grid-row-")).toEqual(["environments-grid-row-blog", "environments-grid-row-shop", "environments-grid-row-lab"]);
    const cell = screen.getByTestId("environments-grid-cell-blog-prod");
    expect(cell).toHaveAttribute("href", "/forge/p/blog/environments/prod");
    expect(cell).toHaveTextContent("v3.0.0");
    expect(within(screen.getByTestId("environments-grid-row-shop")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(screen.getByTestId("environments-grid-row-lab")).queryByTestId("environments-grid-cell-lab-prod")).toBeNull();
    // Columns in the console's order (by name: nothing declares a pipeline), the top bar's prod tinted.
    const heads = within(screen.getByTestId("environments-grid")).getAllByRole("columnheader");
    expect(heads.map((th) => th.textContent)).toEqual(["App", "prod", "staging", "Previews"]);
    expect(heads[1]).toHaveAttribute("aria-current", "true");
    // shop's prod runs v1.2.0 and v1.3.0 waits: one click promotes it, in shop's console.
    const shopProd = screen.getByTestId("environments-grid-cell-shop-prod").closest("td")!;
    expect(shopProd).toHaveTextContent("1 newer waiting");
    expect(within(screen.getByTestId("environments-grid-row-blog")).queryByText(/newer waiting/)).toBeNull();
    // Docs's pill says it is not deployed (Console/severalProjects.tsx ProjectFilter): no notes line repeats it.
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(screen.getByTestId("project-filter-docs")).toHaveAttribute("data-deployed", "false");
    // The matrix's footer: what shop's code declares that Reliant does not record.
    const unrecorded = await screen.findByTestId("environments-unrecorded-shop-qa");
    expect(screen.getByTestId("environments-grid").querySelector("tfoot")).toContainElement(unrecorded);
    expect(within(unrecorded).getByTestId("app-tag-shop")).toBeInTheDocument();
    await userEvent.setup().click(await screen.findByTestId("environments-grid-promote-shop-prod"));
    expect(await screen.findByTestId("plan-dialog")).toHaveTextContent("Promote v1.3.0 to prod in pid-shop");
    expectNoPickOne();
  });

  it("narrows with `?only=`", () => {
    state.search = { only: "lab" };
    renderPage(<EnvironmentsBlendedPage page={{ kind: "environments" }} apps={APPS} mode="many" />);
    expect(rowIds("environments-grid-row-")).toEqual(["environments-grid-row-lab"]);
  });
});

describe("DataBlendedPage", () => {
  it("lists every shown app's databases, tagged, each opening its app's Data page on it", () => {
    renderPage(<DataBlendedPage page={{ kind: "data" }} apps={APPS} mode="many" />);
    expect(rowIds("data-database-(shop|blog|lab)")).toEqual(["data-database-blog-prod-blog-db", "data-database-shop-prod-shop-db"]);
    const shop = screen.getByTestId("data-database-shop-prod-shop-db");
    expect(within(shop).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(shop).getByRole("link", { name: /Browse tables/ })).toHaveAttribute("href", "/forge/p/shop/data?env=prod&db=shop-db");
    expect(screen.getByTestId("blend-notes")).toHaveTextContent("No prod: Lab · Not deployed: Docs");
    expectNoPickOne();
  });

  it("narrows with `?only=`", () => {
    state.search = { env: "prod", only: "shop" };
    renderPage(<DataBlendedPage page={{ kind: "data" }} apps={APPS} mode="many" />);
    expect(rowIds("data-database-(shop|blog|lab)")).toEqual(["data-database-shop-prod-shop-db"]);
  });
});

describe("SecretsBlendedPage", () => {
  it("lists every shown app's secrets in the environment, tagged, declared-and-unset first; Add asks which app", async () => {
    renderPage(<SecretsBlendedPage page={{ kind: "secrets" }} apps={APPS} mode="many" />);
    await screen.findByTestId("secrets-row-blog-prod-BLOG_TOKEN");
    expect(rowIds("secrets-row-")).toEqual(["secrets-row-shop-prod-STRIPE_KEY", "secrets-row-shop-prod-SHOP_TOKEN", "secrets-row-blog-prod-BLOG_TOKEN"]);
    const unset = screen.getByTestId("secrets-row-shop-prod-STRIPE_KEY");
    expect(unset).toHaveTextContent("Not set");
    expect(within(unset).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(unset).getByRole("link", { name: "STRIPE_KEY" })).toHaveAttribute("href", "/forge/p/shop/secrets?env=prod&secret=STRIPE_KEY");
    expect(screen.getByTestId("blend-notes")).toHaveTextContent("No prod: Lab · Not deployed: Docs");
    expect(screen.getByTestId("secrets-blended-add")).toHaveTextContent("Add secret");
    expectNoPickOne();
  });

  it("narrows with `?only=`", async () => {
    state.search = { env: "prod", only: "blog" };
    renderPage(<SecretsBlendedPage page={{ kind: "secrets" }} apps={APPS} mode="many" />);
    await screen.findByTestId("secrets-row-blog-prod-BLOG_TOKEN");
    expect(rowIds("secrets-row-")).toEqual(["secrets-row-blog-prod-BLOG_TOKEN"]);
  });
});

describe("DomainsBlendedPage", () => {
  it("lists the org's domains that serve a shown app, tagged with it, the failed first", () => {
    renderPage(<DomainsBlendedPage page={{ kind: "domains" }} apps={APPS} mode="many" />);
    expect(rowIds("domain-row-")).toEqual(["domain-row-blog-blog.example.com", "domain-row-shop-shop.example.com"]);
    const shop = screen.getByTestId("domain-row-shop-shop.example.com");
    expect(within(shop).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(shop).toHaveTextContent("web in prod");
    expect(screen.getByTestId("domains-blended-unbound")).toHaveTextContent("spare.example.com");
    // Docs's pill says it is not deployed (Console/severalProjects.tsx ProjectFilter): no notes line repeats it.
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(screen.getByTestId("project-filter-docs")).toHaveAttribute("data-deployed", "false");
    expectNoPickOne();
  });

  it("narrows with `?only=`", () => {
    state.search = { only: "shop" };
    renderPage(<DomainsBlendedPage page={{ kind: "domains" }} apps={APPS} mode="many" />);
    expect(rowIds("domain-row-")).toEqual(["domain-row-shop-shop.example.com"]);
  });
});

describe("AuthBlendedPage", () => {
  it("lists the people of every shown app's sign-in service, tagged, newest sign-in first", () => {
    renderPage(<AuthBlendedPage page={{ kind: "auth" }} apps={APPS} mode="many" />);
    expect(rowIds("auth-user-")).toEqual(["auth-user-blog-u2", "auth-user-shop-u1"]);
    const ana = screen.getByTestId("auth-user-shop-u1");
    expect(within(ana).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(ana).getByRole("link", { name: "ana@shop.test" })).toHaveAttribute("href", "/forge/p/shop/auth?env=prod&user=u1");
    expect(screen.getByTestId("auth-blended-more")).toHaveTextContent("2 more in Blog");
    expect(screen.getByTestId("blend-notes")).toHaveTextContent("No prod: Lab · Not deployed: Docs");
    expectNoPickOne();
  });

  it("shows one row per app's sign-in service on the Sign-in tab", () => {
    renderPage(<AuthBlendedPage page={{ kind: "auth", tab: "sign-in" }} apps={APPS} mode="many" />);
    expect(rowIds("auth-sign-in-")).toEqual(["auth-sign-in-shop", "auth-sign-in-blog"]);
    expect(within(screen.getByTestId("auth-sign-in-blog")).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(screen.getByTestId("auth-sign-in-shop")).toHaveTextContent("Ready");
  });

  it("narrows with `?only=`, and asks for one environment under all", () => {
    state.search = { env: "prod", only: "blog" };
    renderPage(<AuthBlendedPage page={{ kind: "users" }} apps={APPS} mode="many" />);
    expect(rowIds("auth-user-")).toEqual(["auth-user-blog-u2"]);
    cleanup();
    state.search = { env: "all" };
    renderPage(<AuthBlendedPage page={{ kind: "users" }} apps={APPS} mode="many" />);
    expect(screen.getByTestId("auth-blended-choose-env")).toBeInTheDocument();
    expect(screen.getByTestId("auth-blended-env-prod")).toBeInTheDocument();
  });
});
