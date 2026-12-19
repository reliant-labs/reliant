// Copyright (c) 2026 Reliant Labs

/**
 * The blended Data, Storage and Domains pages with nothing to show (console
 * revamp U16): the empty state with the agent action, then one line per app
 * saying what it has and linking to its own page. No dashed box.
 */

import type { ReactNode } from "react";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { AppEnv, AppSummary } from "@/services/forge/apps";

const state = vi.hoisted(() => ({ search: {} as Record<string, unknown>, navigate: vi.fn() }));
const asked = vi.hoisted(() => ({ ask: vi.fn(async () => true), forgeProjects: [] as (string | undefined)[] }));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useSearch: () => state.search,
  useNavigate: () => state.navigate,
  useParams: () => ({}),
}));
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
// The agent action's chat: recorded, never started.
vi.mock("../../Observability/AskReliant/AskReliant", () => ({
  useAskReliant: ({ forgeProject }: { forgeProject?: string }) => {
    asked.forgeProjects.push(forgeProject);
    return { ask: asked.ask, busy: false, dialog: null, mode: "chat" };
  },
}));

const env = (app: string, name: string): AppEnv => ({
  id: `${app}-${name}`,
  name,
  preview: false,
  verdict: "converged",
  release: "v1.2.0",
  deployedAt: "2026-12-01T10:00:00Z",
  links: [],
  loading: false,
  unread: false,
});

// shop: prod and staging; blog: prod; docs: never deployed.
const SUMMARIES: AppSummary[] = [
  { name: "shop", envs: [env("shop", "prod"), env("shop", "staging")], previews: 0, lastDeployedAt: "2026-12-01T10:00:00Z" },
  { name: "blog", envs: [env("blog", "prod")], previews: 0, lastDeployedAt: "2026-12-02T10:00:00Z" },
];
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => ({ apps: SUMMARIES, loading: false }) }));

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

// No managed database anywhere; blog has a key-value store in prod.
const hosted = (app: string) => new Map(app === "blog" ? [["prod", new Map([["blog-cache", { name: "blog-cache", tier: "key_value_store", verdict: "converged" }]])]] : []);
const LIVE = new Map(
  APPS.map((candidate) => [
    candidate.app,
    {
      rows: [],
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

const NO_BUCKETS = { isLoading: false, error: null, data: { buckets: [] } };
vi.mock("../../Storage/useStorageBrowser", () => ({
  useBrowsableBucketLists: (ids: readonly string[]) => ids.map(() => NO_BUCKETS),
  useBrowsableBuckets: () => NO_BUCKETS,
}));

const MUTATION = { mutate: vi.fn(), isPending: false, error: null, variables: undefined };
vi.mock("@/hooks/forge-domain-queries", () => ({
  useForgeDomains: () => ({ data: { availability: "available", detail: "", domains: [] }, isLoading: false }),
  useUnbindDomain: () => MUTATION,
  useRemoveDomain: () => MUTATION,
  useVerifyDomain: () => MUTATION,
}));

const { DataBlendedPage } = await import("../../Data/DataBlendedPage");
const { StorageAcrossProjects } = await import("../../Storage/StorageOverview");
const { DomainsBlendedPage } = await import("../../Domains/DomainsBlendedPage");

function renderPage(node: ReactNode) {
  return render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>{node}</QueryClientProvider>);
}

/** No dashed box: the empty state is the designed one, never a placeholder over a blank page. */
function expectNoDashedBox(container: HTMLElement) {
  expect(container.querySelector(".border-dashed")).toBeNull();
}

beforeEach(() => {
  state.search = { env: "prod" };
  asked.ask.mockClear();
  asked.forgeProjects = [];
});
afterEach(cleanup);

describe("Data with no managed database", () => {
  it("leads with the agent action, then says what each app has, linking to its Data page", async () => {
    const { container } = renderPage(<DataBlendedPage page={{ kind: "data" }} apps={APPS} mode="many" />);
    const empty = screen.getByTestId("data-blended-none");
    expect(empty).toHaveTextContent("No managed database in prod");
    expect(within(empty).getByTestId("add-with-agent-database")).toHaveTextContent("Add a database with an agent");
    expect(within(screen.getByTestId("data-blended-apps-shop")).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(screen.getByTestId("data-blended-apps-shop")).toHaveTextContent("No managed database or key-value store in prod");
    expect(screen.getByTestId("data-blended-apps-blog")).toHaveTextContent("1 key-value store in prod, no managed database");
    expect(screen.getByTestId("data-blended-apps-link-blog")).toHaveAttribute("href", "/forge/p/blog/data");
    expectNoDashedBox(container);

    // Across several apps the agent asks which app first, and the chat is that app's.
    const user = userEvent.setup();
    await user.click(screen.getByTestId("add-with-agent-database"));
    await user.click(await screen.findByTestId("add-with-agent-database-blog"));
    await vi.waitFor(() => expect(asked.ask).toHaveBeenCalledWith({ kind: "add", resource: "database", env: "prod" }));
    expect(asked.forgeProjects.at(-1)).toBe("blog");
  });

  it("is one button and one line with one app shown", async () => {
    state.search = { env: "prod", only: "shop" };
    renderPage(<DataBlendedPage page={{ kind: "data" }} apps={APPS} mode="many" />);
    expect(screen.queryByTestId("app-tag-shop")).toBeNull();
    expect(screen.getByTestId("data-blended-apps")).toHaveTextContent("No managed database or key-value store in prod");
    await userEvent.setup().click(screen.getByTestId("add-with-agent-database"));
    expect(asked.ask).toHaveBeenCalledWith({ kind: "add", resource: "database", env: "prod" });
    expect(asked.forgeProjects.at(-1)).toBe("shop");
  });
});

describe("Storage with no bucket", () => {
  it("leads with the agent action, then names each app's environments read, linking to its Storage page", () => {
    state.search = { env: "all" };
    const { container } = renderPage(<StorageAcrossProjects apps={APPS} mode="many" />);
    const empty = screen.getByTestId("storage-blended-none");
    expect(empty).toHaveTextContent("No bucket");
    expect(within(empty).getByTestId("add-with-agent-bucket")).toHaveTextContent("Add a bucket with an agent");
    expect(screen.getByTestId("storage-blended-apps-shop")).toHaveTextContent("No bucket in prod or staging");
    expect(screen.getByTestId("storage-blended-apps-link-shop")).toHaveAttribute("href", "/forge/p/shop/storage");
    expectNoDashedBox(container);
  });
});

describe("Domains with none", () => {
  it("offers the agent beside the header's Add domain, and each app's Domains page", () => {
    const { container } = renderPage(<DomainsBlendedPage page={{ kind: "domains" }} apps={APPS} mode="many" />);
    const empty = screen.getByTestId("domains-blended-empty");
    expect(empty).toHaveTextContent("No custom domain serves these apps yet");
    expect(within(empty).getByTestId("add-with-agent-domain")).toHaveTextContent("Add a domain with an agent");
    expect(screen.getByTestId("domains-blended-add")).toHaveTextContent("Add domain");
    expect(screen.getByTestId("domains-blended-apps-shop")).toHaveTextContent("No custom domain on prod or staging");
    expect(screen.getByTestId("domains-blended-apps-link-blog")).toHaveAttribute("href", "/forge/p/blog/domains");
    expectNoDashedBox(container);
  });
});
