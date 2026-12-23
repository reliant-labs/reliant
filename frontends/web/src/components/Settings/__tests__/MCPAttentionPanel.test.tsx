import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { ConfigScope } from "@/gen/reliant/v1/common_pb";
import { MCPAttentionFix, MCPAttentionSeverity, MCPServerStatus, type MCPServer } from "@/hooks/mcp-queries";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { MCPAttentionPanel } from "../MCPAttentionPanel";
import { MCPInstalledTab } from "../MCPInstalledTab";
import { MCPSettings } from "../MCPSettings";
import { MASKED_SECRET_PREFIX } from "../MCPSecretInput";

vi.mock("../../../store/projectStore", () => ({
  useProjectStore: (selector: (state: { currentProject: { id: string } | null }) => unknown) =>
    selector({ currentProject: { id: "project-test" } }),
}));

vi.mock("../../../hooks/settings-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/settings-queries")>()),
  useScopePreferences: () => ({ data: { defaultMcpScope: 2 }, isPending: false }),
  useUpdateScopePreferences: () => ({ isPending: false, mutateAsync: vi.fn() }),
}));

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() } }));

const REPLACE = MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE;
const REMOVE = MCPAttentionFix.MCP_ATTENTION_FIX_REMOVE;
const CRITICAL = MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_CRITICAL;
const WARNING = MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_WARNING;
const maskedKey = `${MASKED_SECRET_PREFIX}WXYZ`;

function server(name: string, overrides: Partial<MCPServer> = {}): MCPServer {
  return {
    name,
    status: MCPServerStatus.MCP_SERVER_STATUS_HEALTHY,
    connected: true,
    healthy: true,
    enabled: true,
    scope: ConfigScope.PROJECT,
    config: { command: "npx", type: "stdio" },
    toolCount: 1,
    resourcesEnabled: false,
    promptsEnabled: false,
    ...overrides,
  };
}

// As ListServers words them (internal/config/mcp_attention.go).
const postgres = server("postgres", {
  config: { command: "bash", type: "stdio", env: [`POSTGRES_CONNECTION_STRING=${maskedKey}`] },
  attention: {
    severity: CRITICAL,
    rank: 0,
    reason: "Its read-only mode can be bypassed",
    detail: "This server is meant to only read, but a query can get past that and change or delete your data.",
    fix: REPLACE,
    fixNote: "opens setup for a stricter server. You enter your connection string there.",
    replacement: "postgres",
    needsSetup: true,
    setupNote: "The new server, DBHub, runs on your machine in read-only mode. It needs Node.js 22.5 or later.",
  },
});
const linear = server("linear", {
  scope: ConfigScope.PROJECT_LOCAL,
  config: { command: "npx", args: ["-y", "linear-mcp-server"], type: "stdio", env: [`LINEAR_API_KEY=${maskedKey}`] },
  attention: {
    severity: WARNING,
    rank: 1,
    reason: "Searches hang",
    detail: "When a search finds an issue, this server never answers and your agent is left waiting.",
    fix: REPLACE,
    fixNote: "switches to Linear's own server. Your saved key is kept.",
    replacement: "linear",
    needsSetup: false,
  },
});
const zen = server("zen", {
  connected: false,
  status: MCPServerStatus.MCP_SERVER_STATUS_DISCONNECTED,
  attention: {
    severity: WARNING,
    rank: 2,
    reason: "Crashes when it starts",
    detail: "A library it depends on changed, and a fresh copy of it now crashes as it starts. We have no replacement for it.",
    fix: REMOVE,
    fixNote: "deletes it from Global, so your other projects lose it too.",
    needsSetup: false,
  },
});
const context7 = server("context7");

const recommended = [
  {
    name: "linear",
    displayName: "Linear",
    description: "Linear",
    category: "pm",
    setupRequired: true,
    configFields: [{ key: "LINEAR_API_KEY", label: "Linear API Key", type: "password", required: true }],
    config: {
      command: "",
      type: "http",
      url: "https://mcp.linear.app/mcp",
      env: ["LINEAR_API_KEY="],
      headers: { Authorization: "Bearer ${LINEAR_API_KEY}" },
    },
    installed: true,
  },
  {
    name: "postgres",
    displayName: "PostgreSQL",
    description: "Postgres",
    category: "db",
    setupRequired: true,
    setupInstructions: "Runs DBHub on your machine in read-only mode.",
    configFields: [
      {
        key: "DSN",
        label: "PostgreSQL Connection String",
        type: "password",
        required: true,
        helpText: "Use a read-only database user. Write $ in a password as %24.",
      },
    ],
    config: { command: "bash", args: ["-lc", "exec npx -y @bytebase/dbhub@2.4.0"], type: "stdio", env: ["DSN="] },
    installed: true,
  },
];

describe("MCPAttentionPanel", () => {
  it("lists the servers that need attention worst first, and nothing else", () => {
    render(<MCPAttentionPanel servers={[zen, context7, linear, postgres]} onReplace={vi.fn()} onRemove={vi.fn()} />);

    const panel = screen.getByRole("region", { name: "3 servers need attention" });
    expect(within(panel).getByText("Nothing changes until you click a button.")).toBeInTheDocument();
    const rows = within(panel).getAllByRole("listitem");
    expect(rows.map((row) => row.getAttribute("aria-label"))).toEqual([
      "postgres: Its read-only mode can be bypassed",
      "linear: Searches hang",
      "zen: Crashes when it starts",
    ]);
    expect(within(rows[0]).getByRole("button", { name: "Replace" })).toBeInTheDocument();
    expect(within(rows[2]).getByRole("button", { name: "Remove" })).toBeInTheDocument();
    expect(rows[2]).toHaveTextContent("Remove deletes it from Global, so your other projects lose it too.");
    expect(within(panel).queryByText("context7")).not.toBeInTheDocument();
  });

  it("renders nothing when no server needs attention", () => {
    const { container } = render(
      <MCPAttentionPanel servers={[context7, server("shop-docs")]} onReplace={vi.fn()} onRemove={vi.fn()} />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("tags only the flagged servers' cards", () => {
    render(
      <MCPInstalledTab
        installedServers={[linear, context7]}
        recommendedServers={[]}
        onConfigure={vi.fn()}
        onRestart={vi.fn()}
        onToggleEnabled={vi.fn()}
        onMoveScope={vi.fn()}
        onViewTools={vi.fn()}
        onRemove={vi.fn()}
        onGoToDiscover={vi.fn()}
      />,
    );
    // The tag is on linear's card only; context7's has none.
    expect(screen.getAllByText("Needs attention")).toHaveLength(1);
    expect(screen.getByRole("region", { name: "1 server needs attention" })).toBeInTheDocument();
  });
});

describe("MCPSettings fixes", () => {
  const listServers = vi.fn();
  const installServer = vi.fn();
  const uninstallServer = vi.fn();
  let queryClient: QueryClient;

  function renderSettings() {
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );
    return render(<MCPSettings />, { wrapper });
  }

  beforeEach(() => {
    vi.clearAllMocks();
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    listServers.mockResolvedValue({ servers: [postgres, linear, zen, context7] });
    installServer.mockResolvedValue({ success: true, name: "x" });
    uninstallServer.mockResolvedValue({ success: true, name: "zen" });
    setTransport(
      mockTransport({
        "MCPService.ListServers": (req) => listServers(req),
        "MCPService.ListRecommended": () => ({ recommended }),
        "MCPService.InstallServer": (req) => installServer(req),
        "MCPService.UninstallServer": (req) => uninstallServer(req),
      }),
    );
  });

  afterEach(() => setTransport(null));

  async function row(name: RegExp) {
    return screen.findByRole("listitem", { name });
  }

  it("Replace installs the replacement in one click, under the same name and scope, the key sent back masked", async () => {
    const user = userEvent.setup();
    renderSettings();
    await user.click(within(await row(/^linear:/)).getByRole("button", { name: "Replace" }));

    await waitFor(() => expect(installServer).toHaveBeenCalledTimes(1));
    const req = installServer.mock.calls[0][0];
    expect(req.name).toBe("linear");
    expect(req.scope).toBe(ConfigScope.PROJECT_LOCAL);
    expect(req.config.url).toBe("https://mcp.linear.app/mcp");
    expect(req.config.headers).toEqual({ Authorization: "Bearer ${LINEAR_API_KEY}" });
    expect(req.config.env).toEqual([`LINEAR_API_KEY=${maskedKey}`]);
  });

  it("Replace on postgres opens setup with an empty DSN; Cancel changes nothing", async () => {
    const user = userEvent.setup();
    renderSettings();
    await user.click(within(await row(/^postgres:/)).getByRole("button", { name: "Replace" }));

    const dialog = await screen.findByRole("dialog", { name: "Replace postgres" });
    expect(within(dialog).getByText(/DBHub, runs on your machine in read-only mode/)).toBeInTheDocument();
    expect(within(dialog).getByText("DSN")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("PostgreSQL Connection String")).toHaveValue("");
    expect(within(dialog).getByRole("button", { name: "Replace server" })).toBeDisabled();

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(installServer).not.toHaveBeenCalled();
  });

  it("Replace on postgres installs DBHub with the DSN entered", async () => {
    const user = userEvent.setup();
    renderSettings();
    await user.click(within(await row(/^postgres:/)).getByRole("button", { name: "Replace" }));
    const dialog = await screen.findByRole("dialog", { name: "Replace postgres" });
    await user.type(within(dialog).getByLabelText("PostgreSQL Connection String"), "postgresql://ro:pw@db/app");
    await user.click(within(dialog).getByRole("button", { name: "Replace server" }));

    await waitFor(() => expect(installServer).toHaveBeenCalledTimes(1));
    const req = installServer.mock.calls[0][0];
    expect(req.name).toBe("postgres");
    expect(req.scope).toBe(ConfigScope.PROJECT);
    expect(req.config.env).toEqual(["DSN=postgresql://ro:pw@db/app"]);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("a Replace the server refuses keeps the setup window open with its message", async () => {
    installServer.mockResolvedValue({ success: false, message: "The new server did not start, so the old one was put back as it was." });
    const user = userEvent.setup();
    renderSettings();
    await user.click(within(await row(/^postgres:/)).getByRole("button", { name: "Replace" }));
    const dialog = await screen.findByRole("dialog", { name: "Replace postgres" });
    await user.type(within(dialog).getByLabelText("PostgreSQL Connection String"), "postgresql://ro:pw@db/app");
    await user.click(within(dialog).getByRole("button", { name: "Replace server" }));

    expect(await within(dialog).findByText(/the old one was put back/)).toBeInTheDocument();
  });

  it("Remove uninstalls the server", async () => {
    const user = userEvent.setup();
    renderSettings();
    await user.click(within(await row(/^zen:/)).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(uninstallServer).toHaveBeenCalledWith(expect.objectContaining({ name: "zen", projectId: "project-test" })));
  });
});
