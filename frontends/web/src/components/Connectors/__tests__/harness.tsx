/**
 * The Connectors page under test: the real page and hooks, answered at the
 * transport; only what lives outside it (the router, the project, the org,
 * automations, preferences, toasts) is mocked. Import this before anything
 * under test, so its mocks apply.
 */
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { vi } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";
import { ConnectionSchema, ListConnectionsResponseSchema, type Connection } from "@/gen/reliant/v1/connection_pb";
import type { Trigger } from "@/hooks/trigger-model";
import type { MyOrg } from "@/services/controlPlane/orgs";

const hoisted = vi.hoisted(() => ({
  triggers: [] as unknown[],
  org: null as unknown,
  project: { id: "project-test", name: "shop" } as { id: string; name: string } | null,
  search: {} as Record<string, unknown>,
  navigate: vi.fn(),
  selectProject: vi.fn(),
  updatePreferences: vi.fn(),
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}));
export const mocks = hoisted;

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => hoisted.navigate,
  useSearch: () => hoisted.search,
  useRouter: () => ({ history: { back: vi.fn() } }),
}));
vi.mock("@/hooks/trigger-queries", () => ({ useTriggers: () => ({ data: hoisted.triggers }) }));
vi.mock("@/hooks/useOrgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/useOrgs")>()),
  useActiveOrg: () => ({ active: hoisted.org, orgs: hoisted.org ? [hoisted.org] : [] }),
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({
    projects: [
      { id: "project-test", name: "shop" },
      { id: "project-docs", name: "docs" },
    ],
    isLoading: false,
    error: null,
  }),
}));
vi.mock("@/store/projectStore", () => ({
  useProjectStore: (selector: (state: unknown) => unknown) =>
    selector({ currentProject: hoisted.project, selectProject: hoisted.selectProject, restoreLastProject: vi.fn() }),
}));
vi.mock("@/hooks/settings-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/settings-queries")>()),
  useScopePreferences: () => ({ data: { defaultMcpScope: 2 /* ConfigScope.PROJECT */ } }),
  useUpdateScopePreferences: () => ({ mutateAsync: hoisted.updatePreferences }),
}));
vi.mock("sonner", () => ({ toast: hoisted.toast }));

// After the mocks: the page reads them.
import { ConnectorsView } from "../ConnectorsPage";

export const acme = (role: string): MyOrg => ({ id: "org-a", name: "Acme", slug: "acme", role, isOwner: role === "owner", isDefault: true });

export const connection = (init: MessageInitShape<typeof ConnectionSchema>): Connection => create(ConnectionSchema, init);

export const trigger = (id: string, name: string, connectionId?: string) => ({ id, name, connectionId }) as Trigger;

export interface World {
  connections?: Connection[];
  integrations?: unknown[];
  servers?: unknown[];
  recommended?: unknown[];
  /** Extra or overriding RPC handlers. */
  handlers?: MockHandlers;
}

/** Point the transport at a world; anything not given answers empty. */
export function serve({ connections = [], integrations = [], servers = [], recommended = [], handlers = {} }: World = {}) {
  setTransport(
    mockTransport({
      "ConnectionService.ListConnections": () => create(ListConnectionsResponseSchema, { connections }),
      "ConnectionService.ListIntegrations": () => ({ integrations }),
      "MCPService.ListServers": () => ({ servers }),
      "MCPService.ListRecommended": () => ({ recommended }),
      ...handlers,
    }),
  );
}

export const newClient = () => new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });

export function renderPage(queryClient: QueryClient = newClient()) {
  return render(
    <QueryClientProvider client={queryClient}>
      <ConnectorsView />
    </QueryClientProvider>,
  );
}

export function resetMocks() {
  vi.clearAllMocks();
  mocks.triggers = [];
  mocks.org = null;
  mocks.project = { id: "project-test", name: "shop" };
  mocks.search = {};
}

/** A row of "Your connectors", by its key ("github", "mcp:shop-docs"). */
export const row = (key: string) => screen.findByTestId(`connector-${key}`);

/** Open a row (if it isn't) and return it. */
export async function openRow(key: string) {
  const item = await row(key);
  const button = within(item).getByRole("button", { expanded: false, name: (name) => name.length > 0 && !name.startsWith("Other ways") });
  await userEvent.click(button);
  return item;
}

export const desktopBridge = () => {
  const bridge = {
    startConnectionOAuthReceiver: vi.fn(async () => ({ flowId: "f1", redirectUri: "http://127.0.0.1:51000/callback" })),
    waitForProviderOAuth: vi.fn(() => new Promise(() => {})),
    cancelProviderOAuth: vi.fn(async () => undefined),
    openExternal: vi.fn(async () => undefined),
  };
  (window as unknown as { electronAPI?: unknown }).electronAPI = bridge;
  return bridge;
};
