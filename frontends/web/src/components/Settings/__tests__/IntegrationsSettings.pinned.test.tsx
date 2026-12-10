/**
 * Settings → Integrations for HTTP keys: a pinned key lists its hosts, one
 * made before pinning is marked "Unpinned" with the date it stops working,
 * and "Duplicate with new hosts" opens the connect dialog named like it, with
 * the key to paste again.
 */
import { render, screen, waitFor, within } from "@testing-library/react";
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
// The scheduled refusal date, as the page reads it; null is "not scheduled" (today's value).
const deadline = vi.hoisted(() => ({ refusedFrom: null as string | null }));
vi.mock("@/lib/allowedHosts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/allowedHosts")>();
  return {
    ...actual,
    get UNPINNED_REFUSED_FROM() {
      return deadline.refusedFrom;
    },
  };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { toast } from "sonner";
import { IntegrationsSettings } from "../IntegrationsSettings";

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
    // A server that predates the rule may still report a pinned key as the default.
    isDefault: true,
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
  deadline.refusedFrom = null;
  vi.mocked(toast.success).mockReset();
  setTransport(
    mockTransport({
      "ConnectionService.ListConnections": () => create(ListConnectionsResponseSchema, { connections }),
      "ConnectionService.ListIntegrations": () => ({ integrations }),
    }),
  );
});

describe("IntegrationsSettings, HTTP keys pinned to hosts", () => {
  it("lists a pinned key's hosts, and marks one without hosts Unpinned (no date while none is scheduled)", async () => {
    renderPage();
    const pinned = await screen.findByTestId("connection-c-attio");
    expect(within(pinned).getByTestId("connection-hosts-c-attio")).toHaveTextContent("Only sent to api.attio.com, files.attio.com");
    expect(within(pinned).queryByText("Unpinned")).toBeNull();

    const legacy = screen.getByTestId("connection-c-legacy");
    expect(within(legacy).getByText("Unpinned")).toBeInTheDocument();
    expect(legacy).toHaveTextContent(
      "Unpinned — keys without allowed hosts will stop working in a future release. Use “Duplicate with new hosts”.",
    );
    expect(legacy).not.toHaveTextContent("add allowed hosts by");
  });

  it("dates the Unpinned line once a deadline is set", async () => {
    deadline.refusedFrom = "2027-01-20T00:00:00Z";
    renderPage();
    const legacy = await screen.findByTestId("connection-c-legacy");
    expect(legacy).toHaveTextContent(
      "Unpinned — add allowed hosts by 20 Jan 2027, when keys without them stop working. Use “Duplicate with new hosts”.",
    );
  });

  it("never presents a grants-only key as the default: no badge, no default copy, no Make default", async () => {
    renderPage();
    const pinned = await screen.findByTestId("connection-c-attio");
    expect(within(pinned).queryByText("Default")).toBeNull();
    expect(pinned).toHaveTextContent("Only workflows granted it can use it.");
    expect(pinned).not.toHaveTextContent("Steps that name only HTTP use it.");

    await userEvent.click(within(pinned).getByRole("button", { name: "More actions for Attio" }));
    expect(await screen.findByRole("menuitem", { name: "Duplicate with new hosts" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Make default for HTTP" })).toBeNull();
    await userEvent.click(screen.getByRole("menuitem", { name: "Remove…" }));
    const confirm = await screen.findByRole("dialog");
    expect(confirm).not.toHaveTextContent("default");
  });

  it("shows a pinned key's id, and not an unpinned one's", async () => {
    renderPage();
    const pinned = await screen.findByTestId("connection-c-attio");
    expect(within(pinned).getByTestId("connection-id-c-attio")).toHaveTextContent("id c-attio");
    expect(screen.queryByTestId("connection-id-c-legacy")).toBeNull();
  });

  it.each([
    ["c-attio", "Attio"],
    ["c-legacy", "Old webhook key"],
  ])("Copy id puts %s on the clipboard and says so", async (id, name) => {
    renderPage();
    const row = await screen.findByTestId(`connection-${id}`);
    await userEvent.click(within(row).getByRole("button", { name: `More actions for ${name}` }));
    const item = await screen.findByRole("menuitem", { name: "Copy id" });
    // jsdom has no clipboard; installed after the menu opens, so user-event's own stub can't replace it.
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    await userEvent.click(item);

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Connection id copied"));
    expect(writeText).toHaveBeenCalledWith(id);
  });

  it("still offers Make default for an unpinned key", async () => {
    renderPage();
    const legacy = await screen.findByTestId("connection-c-legacy");
    expect(legacy).not.toHaveTextContent("Only workflows granted it can use it.");
    await userEvent.click(within(legacy).getByRole("button", { name: "More actions for Old webhook key" }));
    expect(await screen.findByRole("menuitem", { name: "Make default for HTTP" })).toBeInTheDocument();
  });

  it("Duplicate with new hosts opens the dialog named like the connection, with the key to paste again", async () => {
    renderPage();
    const legacy = await screen.findByTestId("connection-c-legacy");
    await userEvent.click(within(legacy).getByRole("button", { name: "More actions for Old webhook key" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Duplicate with new hosts" }));

    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Duplicate with new hosts");
    expect(dialog).toHaveTextContent("A new connection like Old webhook key");
    expect(within(dialog).getByLabelText("Name")).toHaveValue("Old webhook key (new hosts)");
    expect(within(dialog).getByLabelText("API key")).toHaveValue("");
    expect(within(dialog).getByLabelText("Allowed hosts", { selector: "input" })).toBeInTheDocument();
  });
});
