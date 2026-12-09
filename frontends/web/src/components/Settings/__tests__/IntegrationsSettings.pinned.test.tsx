/**
 * Settings → Integrations for HTTP keys: a pinned key lists its hosts, one
 * made before pinning is marked "Unpinned" with the date it stops working,
 * and "Duplicate with new hosts" opens the connect dialog named like it, with
 * the key to paste again.
 */
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import {
  ConnectionAccessMode,
  ConnectionAuthKind,
  ConnectionSchema,
  ConnectionStatus,
  ListConnectionsResponseSchema,
} from "@/gen/reliant/v1/connection_pb";

vi.mock("@/hooks/trigger-queries", () => ({ useTriggers: () => ({ data: [] }) }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { IntegrationsSettings } from "../IntegrationsSettings";
import { unpinnedDeadlineLabel } from "@/lib/allowedHosts";

const apiKey = { kind: ConnectionAuthKind.API_KEY, available: true, unavailableReason: "", fieldLabels: {} };
const integrations = [{ id: "http", displayName: "HTTP", methods: [apiKey], connectionParams: [], requiresAllowedHosts: true }];
const connections = [
  create(ConnectionSchema, {
    id: "c-attio",
    integrationId: "http",
    authKind: ConnectionAuthKind.API_KEY,
    name: "Attio",
    status: ConnectionStatus.ACTIVE,
    allowedHosts: ["api.attio.com", "files.attio.com"],
    accessMode: ConnectionAccessMode.GRANTS,
  }),
  create(ConnectionSchema, { id: "c-legacy", integrationId: "http", authKind: ConnectionAuthKind.API_KEY, name: "Old webhook key", status: ConnectionStatus.ACTIVE }),
];

function renderPage() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <IntegrationsSettings />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  setTransport(
    mockTransport({
      "ConnectionService.ListConnections": () => create(ListConnectionsResponseSchema, { connections }),
      "ConnectionService.ListIntegrations": () => ({ integrations }),
    }),
  );
});

describe("IntegrationsSettings, HTTP keys pinned to hosts", () => {
  it("lists a pinned key's hosts, and marks one without hosts Unpinned with the deadline", async () => {
    renderPage();
    const pinned = await screen.findByTestId("connection-c-attio");
    expect(within(pinned).getByTestId("connection-hosts-c-attio")).toHaveTextContent("Only sent to api.attio.com, files.attio.com");
    expect(within(pinned).queryByText("Unpinned")).toBeNull();

    const legacy = screen.getByTestId("connection-c-legacy");
    expect(within(legacy).getByText("Unpinned")).toBeInTheDocument();
    expect(legacy).toHaveTextContent(`Unpinned — add allowed hosts by ${unpinnedDeadlineLabel()}`);
    expect(unpinnedDeadlineLabel()).toBe("20 Jan 2027");
  });

  it("Duplicate with new hosts opens the dialog named like the connection, with the key to paste again", async () => {
    renderPage();
    const legacy = await screen.findByTestId("connection-c-legacy");
    await userEvent.click(within(legacy).getByRole("button", { name: "More actions for Old webhook key" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Duplicate with new hosts" }));

    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Duplicate with new hosts");
    expect(dialog).toHaveTextContent("A new connection like Old webhook key");
    expect(within(dialog).getByLabelText("Name")).toHaveValue("Old webhook key");
    expect(within(dialog).getByLabelText("API key")).toHaveValue("");
    expect(within(dialog).getByLabelText("Allowed hosts", { selector: "input" })).toBeInTheDocument();
  });
});
