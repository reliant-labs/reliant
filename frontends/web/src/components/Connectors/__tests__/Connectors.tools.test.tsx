/**
 * Connectors, tools: MCP servers in the list with where they work and how
 * they are doing; on and off, where it works, restart, tools, settings,
 * remove; adding a recommended or custom one; and each half's loading, error
 * and empty states.
 */
import { mocks, newClient, openRow, renderPage, resetMocks, row, serve } from "./harness";

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ConfigScope } from "@/gen/reliant/v1/common_pb";
import { MCPServerStatus } from "@/gen/reliant/v1/mcp_pb";

import { MASKED_SECRET_PREFIX } from "../../Settings/MCPSecretInput";

const rpc = vi.hoisted(() => ({
  list: vi.fn(),
  recommended: vi.fn(),
  restart: vi.fn(),
  install: vi.fn(),
  uninstall: vi.fn(),
  enable: vi.fn(),
  move: vi.fn(),
  update: vi.fn(),
  tools: vi.fn(),
  daemons: vi.fn(),
}));

const handlers = {
  "MCPService.ListServers": (req: unknown) => rpc.list(req),
  "MCPService.ListRecommended": (req: unknown) => rpc.recommended(req),
  "MCPService.RestartServer": (req: unknown) => rpc.restart(req),
  "MCPService.InstallServer": (req: unknown) => rpc.install(req),
  "MCPService.UninstallServer": (req: unknown) => rpc.uninstall(req),
  "MCPService.SetServerEnabled": (req: unknown) => rpc.enable(req),
  "MCPService.MoveServerScope": (req: unknown) => rpc.move(req),
  "MCPService.UpdateServerConfig": (req: unknown) => rpc.update(req),
  "MCPService.GetServerTools": (req: unknown) => rpc.tools(req),
  "DaemonRegistryService.ListDaemons": (req: unknown) => rpc.daemons(req),
};

const healthy = { status: MCPServerStatus.MCP_SERVER_STATUS_HEALTHY, connected: true, healthy: true, enabled: true };

const github = {
  ...healthy,
  name: "github",
  scope: ConfigScope.PROJECT,
  toolCount: 1,
  recommendedName: "github",
  serverInfo: { name: "GitHub", version: "1.0.0" },
  config: { type: "http", command: "", url: "https://api.githubcopilot.com/mcp/" },
};

const playwright = {
  ...healthy,
  name: "playwright",
  scope: ConfigScope.GLOBAL,
  toolCount: 24,
  recommendedName: "playwright",
  daemonId: "d-laptop",
  config: { type: "stdio", command: "npx", args: ["-y", "@playwright/mcp"] },
};

const recommended = [
  { name: "playwright", displayName: "Playwright", description: "Browser", category: "dev", config: { type: "stdio", command: "npx" } },
  { name: "serena", displayName: "Serena", description: "Code", category: "dev", config: { type: "stdio", command: "uvx" } },
];

beforeEach(() => {
  resetMocks();
  for (const fn of Object.values(rpc)) fn.mockReset();
  rpc.list.mockResolvedValue({ servers: [playwright] });
  rpc.recommended.mockResolvedValue({ recommended });
  rpc.restart.mockResolvedValue({ success: true, name: "playwright" });
  rpc.install.mockResolvedValue({ success: true, name: "x" });
  rpc.uninstall.mockResolvedValue({ success: true, name: "playwright" });
  rpc.enable.mockResolvedValue({ success: true });
  rpc.move.mockResolvedValue({ success: true });
  rpc.update.mockResolvedValue({ success: true, name: "postgres" });
  rpc.tools.mockResolvedValue({ tools: [{ name: "browser_click", description: "Click an element" }] });
  rpc.daemons.mockResolvedValue({ daemons: [{ daemonId: "d-laptop", name: "alex-laptop" }] });
  serve({ handlers });
});

async function openPlaywright() {
  const item = await openRow("mcp:playwright");
  return within(item).getByTestId("tool-playwright");
}

describe("Connectors: a tool in the list", () => {
  it("says its status, its tools, the machine it is on and that it needs one", async () => {
    renderPage();
    const item = await row("mcp:playwright");
    expect(item).toHaveTextContent("Playwright");
    expect(item).toHaveTextContent("Connected");
    expect(item).toHaveTextContent("24 tools");
    expect(await within(item).findByText("All projects on alex-laptop")).toBeInTheDocument();
    expect(item).toHaveTextContent("Needs a machine");
    expect(rpc.list).toHaveBeenCalledWith(expect.objectContaining({ projectId: "project-test" }));
  });

  it("never guesses the machine when the server does not name it", async () => {
    rpc.list.mockResolvedValue({ servers: [{ ...playwright, daemonId: undefined }] });
    renderPage();
    expect(await row("mcp:playwright")).toHaveTextContent("All projects on this machine");
    expect(rpc.daemons).not.toHaveBeenCalled();
  });

  it("says the machine is not answering, never connected or disconnected", async () => {
    rpc.list.mockResolvedValue({
      servers: [{ ...playwright, status: MCPServerStatus.MCP_SERVER_STATUS_UNSPECIFIED, connected: false, healthy: false }],
    });
    renderPage();
    const item = await row("mcp:playwright");
    expect(item).toHaveTextContent("Machine not answering");
    expect(await within(item).findByText("Works again when alex-laptop is back")).toBeInTheDocument();
    expect(item).not.toHaveTextContent("Connected");
    expect(item).not.toHaveTextContent("Disconnected");
  });

  it("tells off and disconnected apart", async () => {
    rpc.list.mockResolvedValue({
      servers: [
        { ...github, name: "off", recommendedName: undefined, enabled: false, connected: false, status: MCPServerStatus.MCP_SERVER_STATUS_DISABLED },
        { ...github, name: "down", recommendedName: undefined, connected: false, status: MCPServerStatus.MCP_SERVER_STATUS_DISCONNECTED },
      ],
    });
    renderPage();
    expect(await row("mcp:off")).toHaveAttribute("data-status", "off");
    expect(await row("mcp:down")).toHaveAttribute("data-status", "disconnected");
    expect(await row("mcp:down")).toHaveTextContent("Disconnected");
  });

  it("is a disclosure button that says whether it is open", async () => {
    renderPage();
    const item = await row("mcp:playwright");
    const button = within(item).getByRole("button", { name: /Playwright/ });
    expect(button).toHaveAttribute("aria-expanded", "false");
    button.focus();
    await userEvent.keyboard("{Enter}");
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("region", { name: /Playwright/ })).toBeInTheDocument();
    expect(button).toHaveFocus();
  });
});

describe("Connectors: an opened tool", () => {
  it("refetches the server list after a restart, so the status shown is the server's", async () => {
    let connected = false;
    rpc.list.mockImplementation(async () => ({ servers: [{ ...playwright, connected }] }));
    rpc.restart.mockImplementation(async () => {
      connected = true;
      return { success: true, name: "playwright" };
    });
    renderPage();
    const tool = await openPlaywright();
    expect(rpc.list).toHaveBeenCalledTimes(1);
    await userEvent.click(within(tool).getByRole("button", { name: "Restart playwright" }));
    await waitFor(() => expect(rpc.restart).toHaveBeenCalledWith(expect.objectContaining({ projectId: "project-test", name: "playwright" })));
    await waitFor(() => expect(rpc.list).toHaveBeenCalledTimes(2));
  });

  it("turns a server off", async () => {
    renderPage();
    const tool = await openPlaywright();
    const toggle = within(tool).getByRole("switch", { name: "On" });
    expect(toggle).toBeChecked();
    await userEvent.click(toggle);
    await waitFor(() => expect(rpc.enable).toHaveBeenCalledWith(expect.objectContaining({ name: "playwright", enabled: false })));
  });

  it("moves it only once the new place is confirmed", async () => {
    renderPage();
    const tool = await openPlaywright();
    expect(within(tool).getByRole("radio", { name: /All projects on alex-laptop/ })).toBeChecked();
    await userEvent.click(within(tool).getByRole("radio", { name: /Only in shop, for the team/ }));
    expect(rpc.move).not.toHaveBeenCalled();
    await userEvent.click(within(tool).getByRole("button", { name: "Change where it works" }));
    await waitFor(() => expect(rpc.move).toHaveBeenCalledWith(expect.objectContaining({ name: "playwright", scope: ConfigScope.PROJECT })));
  });

  it("lists its tools", async () => {
    renderPage();
    const tool = await openPlaywright();
    await userEvent.click(within(tool).getByRole("button", { name: "See 24 tools" }));
    const dialog = await screen.findByRole("dialog", { name: "playwright tools" });
    expect(dialog).toHaveTextContent("browser_click");
    expect(dialog).toHaveTextContent("Click an element");
  });

  it("removes it only after a confirmation that says what loses it", async () => {
    renderPage();
    const tool = await openPlaywright();
    const remove = within(tool).getByRole("button", { name: "Remove playwright" });
    await userEvent.click(remove);
    let dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("removed from every project on alex-laptop");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(rpc.uninstall).not.toHaveBeenCalled();
    await waitFor(() => expect(remove).toHaveFocus());

    await userEvent.click(remove);
    dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Remove server" }));
    await waitFor(() => expect(rpc.uninstall).toHaveBeenCalledWith(expect.objectContaining({ name: "playwright" })));
  });

  // UninstallServer deletes the name from every scope, and the list shows only the winning one.
  it("says a project's server is also removed from the whole machine if it is saved there", async () => {
    rpc.list.mockResolvedValue({ servers: [{ ...playwright, scope: ConfigScope.PROJECT }] });
    renderPage();
    const tool = await openPlaywright();
    await userEvent.click(within(tool).getByRole("button", { name: "Remove playwright" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("removed from shop, with the settings saved for it.");
    expect(dialog).toHaveTextContent("also saved for all projects on alex-laptop, it is removed there too");
  });
});

describe("Connectors: settings edit what the installed server really reads", () => {
  // The catalog's postgres entry runs DBHub and reads DSN.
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

  async function openSettings(server: Record<string, unknown>, button: RegExp) {
    rpc.list.mockResolvedValue({ servers: [server] });
    rpc.recommended.mockResolvedValue({ recommended: [postgresEntry] });
    renderPage();
    const item = await openRow("mcp:postgres");
    await userEvent.click(within(item).getByRole("button", { name: button }));
  }

  it("edits an old postgres install's POSTGRES_CONNECTION_STRING and never sends DSN", async () => {
    // Installed from the previous catalog entry: its command reads
    // POSTGRES_CONNECTION_STRING, so the server does not name it as running
    // the postgres entry (no recommendedName).
    await openSettings(
      {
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
      },
      /^Settings for postgres$/,
    );

    expect(screen.queryByText("PostgreSQL Connection String")).not.toBeInTheDocument();
    expect(screen.getByLabelText("POSTGRES_CONNECTION_STRING (stored, hidden)")).toHaveValue(storedConnection);

    await userEvent.click(screen.getByRole("button", { name: "Replace" }));
    await userEvent.type(screen.getByLabelText("POSTGRES_CONNECTION_STRING"), "postgresql://new@db/app");
    await userEvent.click(screen.getByRole("button", { name: "Update" }));

    await waitFor(() => expect(rpc.update).toHaveBeenCalledTimes(1));
    const req = rpc.update.mock.calls[0]![0];
    expect(req.name).toBe("postgres");
    expect(req.env).toEqual({ POSTGRES_CONNECTION_STRING: "postgresql://new@db/app" });
    expect(req.env).not.toHaveProperty("DSN");
  });

  it("offers the entry's guided fields to an install that runs the entry", async () => {
    await openSettings(
      {
        name: "postgres",
        connected: true,
        enabled: true,
        scope: ConfigScope.PROJECT,
        toolCount: 2,
        recommendedName: "postgres",
        config: { ...postgresEntry.config, env: [`DSN=${storedConnection}`] },
      },
      /^Settings for postgres$/,
    );
    expect(screen.getByText("PostgreSQL Connection String")).toBeInTheDocument();
    expect(screen.queryByText("POSTGRES_CONNECTION_STRING")).not.toBeInTheDocument();
  });

  it("asks an install of the entry that is down to complete setup", async () => {
    rpc.list.mockResolvedValue({
      servers: [{ name: "postgres", connected: false, enabled: true, scope: ConfigScope.PROJECT, recommendedName: "postgres", status: MCPServerStatus.MCP_SERVER_STATUS_DISCONNECTED, config: postgresEntry.config }],
    });
    rpc.recommended.mockResolvedValue({ recommended: [postgresEntry] });
    renderPage();
    const item = await openRow("mcp:postgres");
    expect(item).toHaveTextContent("Needs setup");
    expect(within(item).getByRole("button", { name: "Complete setup of postgres" })).toBeInTheDocument();
  });

  it("does not ask a custom server that only shares a recommended name to set up", async () => {
    rpc.list.mockResolvedValue({
      servers: [
        {
          name: "postgres",
          connected: false,
          enabled: true,
          scope: ConfigScope.PROJECT,
          toolCount: 0,
          status: MCPServerStatus.MCP_SERVER_STATUS_DISCONNECTED,
          config: { command: "my-postgres-mcp", type: "stdio" },
        },
      ],
    });
    rpc.recommended.mockResolvedValue({ recommended: [postgresEntry] });
    renderPage();
    const item = await openRow("mcp:postgres");
    expect(item).toHaveTextContent("Custom");
    expect(item).not.toHaveTextContent("Needs setup");
    expect(within(item).queryByRole("button", { name: /Complete setup/ })).not.toBeInTheDocument();
  });
});

describe("Connectors: adding a tool", () => {
  it("offers the recommended servers that are not set up, and adds one through the wizard", async () => {
    renderPage();
    const add = await screen.findByTestId("add-tool:serena");
    expect(screen.queryByTestId("add-tool:playwright")).not.toBeInTheDocument();
    await userEvent.click(within(add).getByRole("button", { name: "Add Serena" }));
    const dialog = await screen.findByRole("dialog", { name: "Install Serena" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Install" }));
    await waitFor(() =>
      expect(rpc.install).toHaveBeenCalledWith(expect.objectContaining({ name: "serena", scope: ConfigScope.PROJECT, projectId: "project-test" })),
    );
  });

  it("adds a custom server", async () => {
    renderPage();
    // The header's button, and the phone's at the foot of the page (CSS shows one).
    const buttons = await screen.findAllByRole("button", { name: "Add custom MCP server" });
    await userEvent.click(buttons[0]!);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByPlaceholderText("my-custom-mcp")).toBeInTheDocument();
    expect(dialog).toHaveTextContent("Where it works");
  });

  it("opens GitHub's server from the account's card", async () => {
    rpc.list.mockResolvedValue({ servers: [] });
    rpc.recommended.mockResolvedValue({
      recommended: [{ name: "github", displayName: "GitHub", description: "GitHub tools", category: "dev", config: { type: "http", url: "https://api.githubcopilot.com/mcp/" } }],
    });
    serve({
      integrations: [{ id: "github", displayName: "GitHub", methods: [{ kind: 1, available: true }], connectionParams: [] }],
      handlers,
    });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Other ways to connect GitHub" }));
    const dialog = await screen.findByRole("dialog", { name: "Other ways to connect GitHub" });
    expect(dialog).toHaveTextContent("its actions don’t get the same approval checks");
    await userEvent.click(within(dialog).getByRole("button", { name: "Set up the GitHub MCP server" }));
    expect(await screen.findByRole("dialog", { name: "Install GitHub" })).toBeInTheDocument();
  });
});

describe("Connectors: loading, errors and no project", () => {
  it("reuses cached data on a repeat visit", async () => {
    const client = newClient();
    const first = renderPage(client);
    await row("mcp:playwright");
    first.unmount();
    renderPage(client);
    expect(screen.getByTestId("connector-mcp:playwright")).toBeInTheDocument();
    expect(rpc.list).toHaveBeenCalledTimes(1);
    expect(rpc.recommended).toHaveBeenCalledTimes(1);
  });

  it("keeps the accounts when the tools fail to load, and retries only on request", async () => {
    rpc.list.mockRejectedValue(new Error("machine exploded"));
    serve({
      connections: [],
      integrations: [{ id: "slack", displayName: "Slack", methods: [{ kind: 1, available: true }], connectionParams: [] }],
      handlers,
    });
    renderPage();
    expect(await screen.findByText("Couldn’t load the tools for shop.")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Connect Slack" })).toBeInTheDocument();
    expect(screen.queryByText("Couldn’t load your accounts.")).not.toBeInTheDocument();
    rpc.list.mockResolvedValue({ servers: [playwright] });
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await row("mcp:playwright")).toBeInTheDocument();
    expect(screen.queryByText("Couldn’t load the tools for shop.")).not.toBeInTheDocument();
  });

  it("keeps the tools when the accounts fail to load", async () => {
    serve({
      handlers: {
        ...handlers,
        "ConnectionService.ListConnections": () => {
          throw new Error("vault is down");
        },
      },
    });
    renderPage();
    expect(await screen.findByText("Couldn’t load your accounts.")).toBeInTheDocument();
    expect(await row("mcp:playwright")).toBeInTheDocument();
  });

  it("without a project, lists accounts, says to pick one, and blocks adding tools", async () => {
    mocks.project = null;
    renderPage();
    expect(await screen.findByText("Pick a project to see and add its tools.")).toBeInTheDocument();
    for (const button of screen.getAllByRole("button", { name: "Add custom MCP server" })) expect(button).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Project" })).toBeInTheDocument();
    expect(rpc.list).not.toHaveBeenCalled();
  });

  it("switches the project, which switches the tools", async () => {
    renderPage();
    await row("mcp:playwright");
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Project" }), "project-docs");
    expect(mocks.selectProject).toHaveBeenCalledWith({ id: "project-docs", name: "docs" });
  });
});

describe("Connectors: search", () => {
  it("covers what you have and what you can add, announces the count, and clears", async () => {
    renderPage();
    await row("mcp:playwright");
    const search = screen.getByRole("searchbox");
    await userEvent.type(search, "se");
    expect(screen.getByTestId("add-tool:serena")).toBeInTheDocument();
    expect(screen.queryByTestId("connector-mcp:playwright")).not.toBeInTheDocument();
    expect(screen.getByTestId("connectors-search-news")).toHaveTextContent("1 result for se");
    await userEvent.click(screen.getByRole("button", { name: "Clear search" }));
    expect(search).toHaveValue("");
    expect(search).toHaveFocus();
    expect(screen.getByTestId("connector-mcp:playwright")).toBeInTheDocument();
  });

  it("says when nothing is found, with the two ways to add it anyway", async () => {
    renderPage();
    await row("mcp:playwright");
    await userEvent.type(screen.getByRole("searchbox"), "notion");
    expect(screen.getByText("Nothing found for “notion”")).toBeInTheDocument();
    expect(screen.getByTestId("connectors-search-news")).toHaveTextContent("Nothing found for notion");
    expect(screen.getAllByRole("button", { name: "Add custom MCP server" }).length).toBeGreaterThan(0);
  });

  it("never matches a server's URL or settings", async () => {
    rpc.list.mockResolvedValue({
      servers: [{ ...github, name: "docs", recommendedName: undefined, config: { type: "http", url: "https://hidden.example", env: ["TOKEN=hunter2"] } }],
    });
    renderPage();
    await row("mcp:docs");
    for (const query of ["hunter2", "hidden.example", "TOKEN"]) {
      await userEvent.clear(screen.getByRole("searchbox"));
      await userEvent.type(screen.getByRole("searchbox"), query);
      expect(screen.getByTestId("connectors-search-news")).toHaveTextContent(`Nothing found for ${query}`);
    }
  });
});
