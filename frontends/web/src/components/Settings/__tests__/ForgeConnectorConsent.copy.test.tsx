/**
 * The Reliant Cloud connector's consent names the product the console sells,
 * Reliant Cloud (owner, 2026-12-18), never "Reliant Forge": "Forge" is the
 * framework and CLI. Only the copy moved; the connector is still kind FORGE
 * on the wire.
 */

import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectorKind } from "../../../gen/reliant/v1/connector_pb";
import { setTransport } from "../../../lib/connect";
import { mockTransport, renderWithTransport } from "../../../lib/test-utils";
import { serviceHandlers } from "../../../test/serviceTransport";
import { ForgeConnectorConsent } from "../ForgeConnectorConsent";

const listConnectors = vi.fn();
const listAvailableTools = vi.fn();
const authorizeClient = vi.fn();

vi.mock("../../../hooks/useOrgs", () => ({
  useActiveOrg: () => ({
    orgs: [{ id: "org-a", name: "Acme" }],
    activeOrgId: "org-a",
    isLoading: false,
  }),
}));

function render(ui: ReactElement) {
  return renderWithTransport(ui, {
    transport: mockTransport({
      ...serviceHandlers("ConnectorService", {
        listConnectors: (req) => listConnectors(req),
        listAvailableTools: (req) => listAvailableTools(req),
        authorizeClient: (req) => authorizeClient(req),
      }),
    }),
  });
}

beforeEach(() => {
  listConnectors.mockResolvedValue({ connectors: [] });
  listAvailableTools.mockResolvedValue({
    tools: [{ name: "obs_status", description: "What is wrong now.", mutating: false }],
  });
  authorizeClient.mockResolvedValue({});
});

afterEach(() => {
  setTransport(null);
  vi.clearAllMocks();
});

describe("ForgeConnectorConsent copy", () => {
  it("asks to use Reliant Cloud and creates the connector as kind FORGE", async () => {
    render(<ForgeConnectorConsent clientId="mcp_abc" clientName="Claude" />);

    expect(await screen.findByRole("heading", { level: 1 })).toHaveTextContent("Allow Claude to use Reliant Cloud?");
    expect(screen.getByRole("heading", { name: "New Reliant Cloud connector" })).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("Claude (Reliant Cloud)");
    expect(document.body.textContent).not.toMatch(/Reliant Forge|Forge connector/);

    await userEvent.click(screen.getByRole("button", { name: "Allow Claude" }));
    await waitFor(() => expect(authorizeClient).toHaveBeenCalledTimes(1));
    const req = authorizeClient.mock.calls[0][0];
    expect(req.newConnector.kind).toBe(ConnectorKind.FORGE);
    expect(req.newConnector.name).toBe("Claude (Reliant Cloud)");

    expect(await screen.findByRole("heading", { level: 2 })).toHaveTextContent("Claude is connected to Reliant Cloud");
    expect(document.body.textContent).toContain("Settings → Access tokens (Reliant Cloud connectors)");
  });
});

describe("ForgeConnectorConsent tools", () => {
  beforeEach(() => {
    listAvailableTools.mockResolvedValue({
      tools: [
        { name: "obs_status", description: "What is wrong now.", mutating: false },
        { name: "release_record", description: "Record a deploy.", mutating: true },
      ],
    });
  });

  it("grants a tool that changes things only when the person ticks it", async () => {
    render(<ForgeConnectorConsent clientId="mcp_abc" clientName="Claude" />);

    expect(await screen.findByRole("checkbox", { name: /obs_status/ })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: /release_record/ })).not.toBeChecked();
    expect(document.body.textContent).toContain("Tools that change things start unticked.");

    await userEvent.click(screen.getByRole("button", { name: "Allow Claude" }));
    await waitFor(() => expect(authorizeClient).toHaveBeenCalledTimes(1));
    expect(authorizeClient.mock.calls[0][0].newConnector.allowedTools).toEqual(["obs_status"]);
  });

  it("grants it once ticked", async () => {
    render(<ForgeConnectorConsent clientId="mcp_abc" clientName="Claude" />);

    await userEvent.click(await screen.findByRole("checkbox", { name: /release_record/ }));
    await userEvent.click(screen.getByRole("button", { name: "Allow Claude" }));
    await waitFor(() => expect(authorizeClient).toHaveBeenCalledTimes(1));
    expect(authorizeClient.mock.calls[0][0].newConnector.allowedTools).toEqual(["obs_status", "release_record"]);
  });
});
