import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { ConfigScope, MCPServerStatus, type MCPServer } from "../../../hooks/mcp-queries";
import { MCPInstalledTab } from "../MCPInstalledTab";

function server(name: string, overrides: Partial<MCPServer>): MCPServer {
  return {
    name,
    status: MCPServerStatus.MCP_SERVER_STATUS_UNSPECIFIED,
    connected: false,
    healthy: false,
    enabled: true,
    scope: ConfigScope.PROJECT,
    config: { command: "npx", type: "stdio" },
    toolCount: 0,
    resourcesEnabled: false,
    promptsEnabled: false,
    ...overrides,
  };
}

const servers: MCPServer[] = [
  server("running", { status: MCPServerStatus.MCP_SERVER_STATUS_HEALTHY, connected: true, healthy: true }),
  server("stopped", { status: MCPServerStatus.MCP_SERVER_STATUS_DISCONNECTED, recommendedName: "stopped" }),
  // The machine gave no report: UNSPECIFIED, neither connected nor known to be down.
  server("unreported", { recommendedName: "unreported" }),
  server("turned-off", { status: MCPServerStatus.MCP_SERVER_STATUS_DISABLED, enabled: false }),
];

function renderTab() {
  render(
    <MCPInstalledTab
      installedServers={servers}
      // Setup-required servers count as Needs Setup only when known to be down.
      recommendedServers={["stopped", "unreported"].map((name) => ({
        name,
        displayName: name,
        description: "",
        category: "dev",
        setupRequired: true,
        config: { command: "npx", type: "stdio" },
        installed: true,
      }))}
      onConfigure={vi.fn()}
      onRestart={vi.fn()}
      onToggleEnabled={vi.fn()}
      onMoveScope={vi.fn()}
      onViewTools={vi.fn()}
      onRemove={vi.fn()}
      onGoToDiscover={vi.fn()}
    />,
  );
}

function rowOf(name: string): HTMLElement {
  const row = screen.getByText(name).closest(".group");
  if (!(row instanceof HTMLElement)) throw new Error(`no row for ${name}`);
  return row;
}

function tab(id: string): HTMLElement {
  const el = screen.getAllByRole("tab").find((t) => t.id === `mcp-tab-${id}`);
  if (!el) throw new Error(`no tab ${id}`);
  return el;
}

describe("MCPInstalledTab status", () => {
  it("shows a server the machine did not report on as status unknown, not disconnected", () => {
    renderTab();

    expect(within(rowOf("running")).getByText("Active")).toBeInTheDocument();
    expect(within(rowOf("stopped")).getByText("Disconnected")).toBeInTheDocument();
    expect(within(rowOf("unreported")).getByText("Status unknown")).toBeInTheDocument();
    expect(within(rowOf("unreported")).queryByText("Disconnected")).not.toBeInTheDocument();
    expect(within(rowOf("turned-off")).getByText("Inactive")).toBeInTheDocument();
  });

  it("counts an unknown status under All only", async () => {
    renderTab();

    expect(tab("all")).toHaveTextContent("4");
    expect(tab("active")).toHaveTextContent("1");
    expect(tab("inactive")).toHaveTextContent("1");
    expect(tab("disconnected")).toHaveTextContent("1");
    expect(tab("needs-setup")).toHaveTextContent("1");

    const user = userEvent.setup();
    await user.click(tab("disconnected"));
    expect(screen.getByText("stopped")).toBeInTheDocument();
    expect(screen.queryByText("unreported")).not.toBeInTheDocument();

    await user.click(tab("needs-setup"));
    expect(screen.getByText("stopped")).toBeInTheDocument();
    expect(screen.queryByText("unreported")).not.toBeInTheDocument();
  });
});
