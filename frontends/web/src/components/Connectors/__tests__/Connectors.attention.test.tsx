/**
 * Connectors, the "needs attention" panel for MCP servers: worst first, the
 * server's own words, and Replace or Remove, neither of which happens until
 * clicked.
 */
import { mocks, openRow, renderPage, resetMocks, serve } from "./harness";

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ConfigScope } from "@/gen/reliant/v1/common_pb";
import { MCPAttentionFix, MCPAttentionSeverity, MCPServerStatus, type MCPServer } from "@/hooks/mcp-queries";

import { MASKED_SECRET_PREFIX } from "../../Settings/MCPSecretInput";

const REPLACE = MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE;
const REMOVE = MCPAttentionFix.MCP_ATTENTION_FIX_REMOVE;
const CRITICAL = MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_CRITICAL;
const WARNING = MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_WARNING;
const maskedKey = `${MASKED_SECRET_PREFIX}WXYZ`;

function server(name: string, overrides: Partial<MCPServer> = {}) {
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

// As ListServers words them (internal/projectconfig/mcp_attention.go).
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

const listServers = vi.fn();
const installServer = vi.fn();
const uninstallServer = vi.fn();

beforeEach(() => {
  resetMocks();
  for (const fn of [listServers, installServer, uninstallServer]) fn.mockReset();
  listServers.mockResolvedValue({ servers: [zen, context7, linear, postgres] });
  installServer.mockResolvedValue({ success: true, name: "x" });
  uninstallServer.mockResolvedValue({ success: true, name: "zen" });
  serve({
    recommended,
    handlers: {
      "MCPService.ListServers": (req) => listServers(req),
      "MCPService.InstallServer": (req) => installServer(req),
      "MCPService.UninstallServer": (req) => uninstallServer(req),
    },
  });
});

const panel = () => screen.findByRole("region", { name: "3 connectors need attention" });
const item = async (name: string) => within(await panel()).getByTestId(`attention-server:${name}`);

describe("Connectors: servers that need attention", () => {
  it("lists them worst first, and nothing else", async () => {
    renderPage();
    const region = await panel();
    expect(within(region).getByText("Nothing changes until you click a button.")).toBeInTheDocument();
    const rows = within(region).getAllByRole("listitem");
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual([
      "attention-server:postgres",
      "attention-server:linear",
      "attention-server:zen",
    ]);
    expect(rows[0]).toHaveTextContent("Its read-only mode can be bypassed");
    expect(within(rows[0]!).getByRole("button", { name: "Replace postgres" })).toBeInTheDocument();
    expect(within(rows[2]!).getByRole("button", { name: "Remove zen" })).toBeInTheDocument();
    expect(rows[2]).toHaveTextContent("Remove deletes it from Global, so your other projects lose it too.");
    expect(within(region).queryByText("context7")).not.toBeInTheDocument();
  });

  it("renders no panel when no server needs attention", async () => {
    listServers.mockResolvedValue({ servers: [context7, server("shop-docs")] });
    renderPage();
    await screen.findByTestId("connector-mcp:shop-docs");
    expect(screen.queryByRole("region", { name: /need attention|needs attention/ })).not.toBeInTheDocument();
  });

  it("marks only the flagged servers' rows", async () => {
    listServers.mockResolvedValue({ servers: [linear, context7] });
    renderPage();
    await screen.findByRole("region", { name: "1 connector needs attention" });
    expect(screen.getByTestId("connector-mcp:linear")).toHaveAttribute("data-status", "needs_attention");
    expect(screen.getByTestId("connector-mcp:context7")).toHaveAttribute("data-status", "connected");
    expect(screen.getAllByText("Needs attention")).toHaveLength(1);
  });

  it("Replace installs the replacement in one click, under the same name and scope, the key sent back masked", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(within(await item("linear")).getByRole("button", { name: "Replace linear" }));

    await waitFor(() => expect(installServer).toHaveBeenCalledTimes(1));
    const req = installServer.mock.calls[0]![0];
    expect(req.name).toBe("linear");
    expect(req.scope).toBe(ConfigScope.PROJECT_LOCAL);
    expect(req.config.url).toBe("https://mcp.linear.app/mcp");
    expect(req.config.headers).toEqual({ Authorization: "Bearer ${LINEAR_API_KEY}" });
    expect(req.config.env).toEqual([`LINEAR_API_KEY=${maskedKey}`]);
  });

  it("Replace on postgres opens setup with an empty DSN; Cancel changes nothing", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(within(await item("postgres")).getByRole("button", { name: "Replace postgres" }));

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
    renderPage();
    await user.click(within(await item("postgres")).getByRole("button", { name: "Replace postgres" }));
    const dialog = await screen.findByRole("dialog", { name: "Replace postgres" });
    await user.type(within(dialog).getByLabelText("PostgreSQL Connection String"), "postgresql://ro:pw@db/app");
    await user.click(within(dialog).getByRole("button", { name: "Replace server" }));

    await waitFor(() => expect(installServer).toHaveBeenCalledTimes(1));
    const req = installServer.mock.calls[0]![0];
    expect(req.name).toBe("postgres");
    expect(req.scope).toBe(ConfigScope.PROJECT);
    expect(req.config.env).toEqual(["DSN=postgresql://ro:pw@db/app"]);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("a Replace the server refuses keeps the setup window open with its message", async () => {
    installServer.mockResolvedValue({ success: false, message: "The new server did not start, so the old one was put back as it was." });
    const user = userEvent.setup();
    renderPage();
    await user.click(within(await item("postgres")).getByRole("button", { name: "Replace postgres" }));
    const dialog = await screen.findByRole("dialog", { name: "Replace postgres" });
    await user.type(within(dialog).getByLabelText("PostgreSQL Connection String"), "postgresql://ro:pw@db/app");
    await user.click(within(dialog).getByRole("button", { name: "Replace server" }));

    expect(await within(dialog).findByText(/the old one was put back/)).toBeInTheDocument();
  });

  it("Remove uninstalls the server", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(within(await item("zen")).getByRole("button", { name: "Remove zen" }));
    await waitFor(() => expect(uninstallServer).toHaveBeenCalledWith(expect.objectContaining({ name: "zen", projectId: "project-test" })));
    await waitFor(() => expect(mocks.toast.success).toHaveBeenCalledWith("Server removed successfully"));
  });

  it("never shows a stored value, masked or not, on the page or in a name", async () => {
    renderPage();
    await openRow("mcp:linear");
    expect(document.body.innerHTML).not.toContain("WXYZ");
  });
});
