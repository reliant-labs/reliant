import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { ConfigScope } from "@/gen/reliant/v1/common_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { MCPSettings } from "../MCPSettings";
import { MASKED_SECRET_PREFIX } from "../MCPSecretInput";

const listServersMock = vi.fn();
const listRecommendedMock = vi.fn();
const restartServerMock = vi.fn();
const updateServerConfigMock = vi.fn();
const updatePreferencesMock = vi.fn();

vi.mock("../../../store/projectStore", () => ({
  useProjectStore: (
    selector: (state: { currentProject: { id: string } | null }) => unknown,
  ) => selector({ currentProject: { id: "project-test" } }),
}));

const scopePrefs = vi.hoisted(() => ({ data: { defaultMcpScope: 2 /* ConfigScope.PROJECT */ }, isPending: false }));
vi.mock("../../../hooks/settings-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/settings-queries")>()),
  useScopePreferences: () => scopePrefs,
  useUpdateScopePreferences: () => ({ isPending: false, mutateAsync: updatePreferencesMock }),
}));

vi.mock("sonner", () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    info: vi.fn(),
  },
}));

const baseRecommended = [
  {
    name: "github",
    displayName: "GitHub",
    description: "GitHub tools",
    category: "dev",
    config: {
      command: "npx",
      args: ["-y", "@modelcontextprotocol/server-github"],
      type: "stdio",
    },
    installed: false,
  },
];

const installedServer = {
  name: "github",
  connected: true,
  enabled: true,
  scope: ConfigScope.PROJECT,
  toolCount: 1,
  serverInfo: { name: "GitHub", version: "1.0.0" },
  config: {
    command: "npx",
    args: ["-y", "@modelcontextprotocol/server-github"],
    type: "stdio",
  },
};

let queryClient: QueryClient;

function renderSettings() {
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
  return render(<MCPSettings />, { wrapper });
}

describe("MCPSettings", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    // MCPService is on its generated hooks, so it is answered at the transport.
    setTransport(
      mockTransport({
        "MCPService.ListServers": (req) => listServersMock(req),
        "MCPService.ListRecommended": (req) => listRecommendedMock(req),
        "MCPService.RestartServer": (req) => restartServerMock(req),
        "MCPService.UpdateServerConfig": (req) => updateServerConfigMock(req),
      }),
    );
  });

  afterEach(() => setTransport(null));

  it("defaults to Discover tab when no MCP servers are installed", async () => {
    listServersMock.mockResolvedValue({ servers: [] });
    listRecommendedMock.mockResolvedValue({ recommended: baseRecommended });

    renderSettings();

    const discoverTab = await screen.findByRole("tab", { name: /^Discover/i });

    await waitFor(() => {
      expect(discoverTab).toHaveAttribute("aria-selected", "true");
    });

    expect(screen.getByText("GitHub")).toBeInTheDocument();
  });

  it("keeps Installed tab selected when at least one MCP server is installed", async () => {
    listServersMock.mockResolvedValue({ servers: [installedServer] });
    listRecommendedMock.mockResolvedValue({ recommended: baseRecommended });

    renderSettings();

    const installedTab = await screen.findByRole("tab", { name: /^Installed/i });

    await waitFor(() => {
      expect(installedTab).toHaveAttribute("aria-selected", "true");
    });

    expect(await screen.findByRole("button", { name: "1 tools" })).toBeInTheDocument();
    expect(listServersMock).toHaveBeenCalledWith(expect.objectContaining({ projectId: "project-test" }));
  });

  it("reuses cached MCP data on repeat visits", async () => {
    listServersMock.mockResolvedValue({ servers: [installedServer] });
    listRecommendedMock.mockResolvedValue({ recommended: baseRecommended });

    const { unmount } = renderSettings();

    expect(
      await screen.findByRole("button", { name: "1 tools" }),
    ).toBeInTheDocument();
    unmount();

    renderSettings();

    expect(
      screen.getByRole("button", { name: "1 tools" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(listServersMock).toHaveBeenCalledTimes(1);
    expect(listRecommendedMock).toHaveBeenCalledTimes(1);
  });

  it("refetches the server list after a restart, so the status shown is the server's", async () => {
    let connected = false;
    listServersMock.mockImplementation(async () => ({ servers: [{ ...installedServer, connected }] }));
    listRecommendedMock.mockResolvedValue({ recommended: baseRecommended });
    restartServerMock.mockImplementation(async () => {
      connected = true;
      return { success: true, name: "github" };
    });

    renderSettings();
    await screen.findByRole("button", { name: "1 tools" });
    expect(listServersMock).toHaveBeenCalledTimes(1);

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: /^Server settings for/ }));
    await user.click(screen.getByRole("button", { name: /^Restart/ }));

    await waitFor(() => expect(restartServerMock).toHaveBeenCalledWith(expect.objectContaining({ projectId: "project-test", name: "github" })));
    await waitFor(() => expect(listServersMock).toHaveBeenCalledTimes(2));
  });

  describe("Configure edits the settings the installed server really reads", () => {
    // The catalog's postgres entry now runs DBHub and reads DSN.
    const postgresEntry = {
      name: "postgres",
      displayName: "PostgreSQL",
      description: "Read-only SQL",
      category: "Database",
      setupRequired: true,
      configFields: [{ key: "DSN", label: "PostgreSQL Connection String", type: "password", required: true }],
      config: { command: "bash", args: ["-lc", "exec npx -y @bytebase/dbhub@2.4.0 --transport stdio"], env: ["DSN="], type: "stdio" },
      installed: true,
    };
    const storedConnection = `${MASKED_SECRET_PREFIX}/old`;

    async function openConfigure(server: Record<string, unknown>) {
      listServersMock.mockResolvedValue({ servers: [server] });
      listRecommendedMock.mockResolvedValue({ recommended: [postgresEntry] });
      updateServerConfigMock.mockResolvedValue({ success: true, name: "postgres" });
      renderSettings();
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: /^Server settings for/ }));
      await user.click(screen.getByRole("button", { name: /^(Configure|Complete Setup)$/ }));
      return user;
    }

    it("edits an old postgres install's POSTGRES_CONNECTION_STRING and never sends DSN", async () => {
      // Installed from the previous catalog entry: its command reads
      // POSTGRES_CONNECTION_STRING, so the server does not name it as running
      // the postgres entry (no recommendedName).
      const user = await openConfigure({
        name: "postgres",
        connected: false,
        enabled: true,
        scope: ConfigScope.PROJECT,
        toolCount: 0,
        config: {
          command: "bash",
          args: ["-lc", 'npx -y @modelcontextprotocol/server-postgres "$POSTGRES_CONNECTION_STRING"'],
          env: [`POSTGRES_CONNECTION_STRING=${storedConnection}`],
          type: "stdio",
        },
      });

      expect(screen.queryByText("PostgreSQL Connection String")).not.toBeInTheDocument();
      expect(screen.getByLabelText("POSTGRES_CONNECTION_STRING (stored, hidden)")).toHaveValue(storedConnection);

      await user.click(screen.getByRole("button", { name: "Replace" }));
      await user.type(screen.getByLabelText("POSTGRES_CONNECTION_STRING"), "postgresql://new@db/app");
      await user.click(screen.getByRole("button", { name: "Update" }));

      await waitFor(() => expect(updateServerConfigMock).toHaveBeenCalledTimes(1));
      const req = updateServerConfigMock.mock.calls[0][0];
      expect(req.name).toBe("postgres");
      expect(req.env).toEqual({ POSTGRES_CONNECTION_STRING: "postgresql://new@db/app" });
      expect(req.env).not.toHaveProperty("DSN");
    });

    it("offers the entry's guided fields to an install that runs the entry", async () => {
      await openConfigure({
        name: "postgres",
        connected: true,
        enabled: true,
        scope: ConfigScope.PROJECT,
        toolCount: 2,
        recommendedName: "postgres",
        config: { ...postgresEntry.config, env: [`DSN=${storedConnection}`] },
      });

      expect(screen.getByText("PostgreSQL Connection String")).toBeInTheDocument();
      expect(screen.queryByText("POSTGRES_CONNECTION_STRING")).not.toBeInTheDocument();
    });

    it("does not mark a custom server that only shares a recommended name as needing setup", async () => {
      listServersMock.mockResolvedValue({
        servers: [
          {
            name: "postgres",
            connected: false,
            enabled: true,
            scope: ConfigScope.PROJECT,
            toolCount: 0,
            config: { command: "my-postgres-mcp", type: "stdio" },
          },
        ],
      });
      listRecommendedMock.mockResolvedValue({ recommended: [postgresEntry] });
      renderSettings();
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: /^Server settings for/ }));
      expect(screen.getByRole("button", { name: "Configure" })).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Complete Setup" })).not.toBeInTheDocument();
    });
  });
});
