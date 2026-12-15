/**
 * Settings → Integrations: products of another integration's connection
 * (Google Drive and Google Docs through the one Google connection), and an
 * mcp_oauth integration (Attio), which the server lists as oauth2.
 *
 * The OAuth client flow itself (navigating away, the desktop loopback) is
 * lib/connection-oauth.ts's, tested there; here it is mocked, so this file
 * runs in the vm pool and checks only what each row asks it to start.
 */
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { ConnectionAuthKind, ConnectionSchema, ConnectionStatus, ListConnectionsResponseSchema, type Connection } from "@/gen/reliant/v1/connection_pb";

const mocks = vi.hoisted(() => ({ connect: vi.fn(), desktop: false, listConnections: vi.fn(), toastSuccess: vi.fn() }));

vi.mock("@/hooks/trigger-queries", () => ({ useTriggers: () => ({ data: [] }) }));
vi.mock("sonner", () => ({ toast: { success: mocks.toastSuccess, error: vi.fn() } }));
vi.mock("@/lib/connection-oauth", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/connection-oauth")>()),
  connectWithOAuth: mocks.connect,
  connectsThroughSystemBrowser: () => mocks.desktop,
}));

import { IntegrationsSettings } from "../IntegrationsSettings";

const DRIVE = "https://www.googleapis.com/auth/drive";
const DOCS = "https://www.googleapis.com/auth/documents";
const oauth = { kind: ConnectionAuthKind.OAUTH2, available: true, unavailableReason: "", fieldLabels: {} };
const googleIntegration = { id: "google", displayName: "Google", methods: [oauth], connectionParams: [] };
let integrations: unknown[] = [];

const googleConnection = (scopes: string[], status = ConnectionStatus.ACTIVE) =>
  create(ConnectionSchema, {
    id: "c-google",
    integrationId: "google",
    name: "Google",
    accountLabel: "ada@acme.test",
    status,
    isDefault: true,
    scopes: ["openid", "https://www.googleapis.com/auth/userinfo.email", ...scopes],
  });

function renderPage(connections: Connection[]) {
  mocks.listConnections.mockImplementation(() => create(ListConnectionsResponseSchema, { connections }));
  setTransport(
    mockTransport({
      "ConnectionService.ListConnections": () => mocks.listConnections(),
      "ConnectionService.ListIntegrations": () => ({ integrations }),
    }),
  );
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <IntegrationsSettings />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  mocks.connect.mockReset();
  mocks.connect.mockResolvedValue({ kind: "redirecting" });
  mocks.listConnections.mockReset();
  mocks.toastSuccess.mockReset();
  mocks.desktop = false;
  integrations = [
    { id: "attio", displayName: "Attio", methods: [oauth], connectionParams: [] },
    googleIntegration,
    { id: "google_drive", displayName: "Google Drive", methods: [], connectionParams: [], connectsThrough: "google", requiredScopes: [DRIVE] },
    { id: "google_docs", displayName: "Google Docs", methods: [], connectionParams: [], connectsThrough: "google", requiredScopes: [DOCS] },
  ];
});

describe("IntegrationsSettings: products of the Google connection", () => {
  it("offers Connect Google for each product when Google isn't connected, and starts with the product's id", async () => {
    renderPage([]);
    const products = await screen.findByTestId("products-google");
    expect(products).toHaveTextContent("Uses your Google connection");
    expect(within(products).getByTestId("product-google_drive")).toHaveAttribute("data-access", "connect");
    expect(within(products).getByTestId("product-google_docs")).toHaveAttribute("data-access", "connect");
    expect(within(products).getAllByText(/Uses your Google connection/)).toHaveLength(1);
    expect(within(products).queryByRole("link", { name: /permissions/ })).not.toBeInTheDocument();
    // The external-link icon sits in the button's own icon slot, beside the
    // label, never inside the truncating label span where it wraps out.
    const connectDocs = within(products).getByRole("button", { name: "Connect Google for Google Docs" });
    const label = within(connectDocs).getByText("Connect Google");
    expect(label.querySelector("svg")).toBeNull();
    expect(connectDocs.querySelector(":scope > span[aria-hidden='true'] > svg")).not.toBeNull();

    await userEvent.click(within(products).getByRole("button", { name: "Connect Google for Google Docs" }));
    await waitFor(() => expect(mocks.connect).toHaveBeenCalledTimes(1));
    expect(mocks.connect).toHaveBeenCalledWith({ integrationId: "google_docs", redirectAfter: "/settings/integrations" }, expect.any(AbortSignal));
  });

  it("never offers a product as an integration of its own", async () => {
    renderPage([]);
    await userEvent.click(await screen.findByRole("button", { name: "Connect" }));
    const picker = await screen.findByRole("list", { name: "Integrations" });
    expect(within(picker).getAllByRole("button").map((b) => b.textContent)).toEqual(["Attio", "Google"]);
  });

  it("shows Needs access for a product whose scopes the Google grant lacks, under the Google connection", async () => {
    renderPage([googleConnection([DRIVE])]);
    await screen.findByRole("list", { name: "Google connections" });
    const drive = await screen.findByTestId("product-google_drive");
    const docs = screen.getByTestId("product-google_docs");
    expect(drive).toHaveAttribute("data-access", "enabled");
    expect(within(drive).getByText("Enabled")).toBeInTheDocument();
    expect(within(drive).queryByRole("button")).not.toBeInTheDocument();
    // The connection is named once, for the group, not on every row.
    const products = screen.getByTestId("products-google");
    expect(within(products).getByTestId("products-google-uses")).toHaveTextContent("Uses your Google connection (ada@acme.test)");
    expect(within(products).getAllByText(/Uses your Google connection/)).toHaveLength(1);
    expect(drive).not.toHaveTextContent("Uses your Google connection");
    expect(docs).toHaveAttribute("data-access", "needs_access");
    expect(within(docs).getByText("Needs access")).toBeInTheDocument();
    expect(docs).toHaveTextContent("Your Google connection hasn't been given Google Docs access yet.");
    expect(screen.getByRole("link", { name: /permissions/ })).toHaveAttribute("href", "https://myaccount.google.com/permissions");

    await userEvent.click(within(docs).getByRole("button", { name: "Allow access for Google Docs" }));
    await waitFor(() => expect(mocks.connect).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "google_docs" }), expect.any(AbortSignal)));
    expect(mocks.connect).toHaveBeenCalledTimes(1);
  });

  it("enables every product once the grant covers them", async () => {
    renderPage([googleConnection([DRIVE, DOCS])]);
    expect(await screen.findByTestId("product-google_docs")).toHaveAttribute("data-access", "enabled");
    expect(screen.getByTestId("product-google_drive")).toHaveAttribute("data-access", "enabled");
    expect(within(screen.getByTestId("products-google")).queryByRole("button")).not.toBeInTheDocument();
  });

  it("asks to sign in again when the Google connection needs it", async () => {
    renderPage([googleConnection([DRIVE], ConnectionStatus.NEEDS_REAUTH)]);
    const drive = await screen.findByTestId("product-google_drive");
    expect(drive).toHaveAttribute("data-access", "reauth");
    await userEvent.click(within(drive).getByRole("button", { name: "Sign in again for Google Drive" }));
    await waitFor(() => expect(mocks.connect).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "google_drive" }), expect.any(AbortSignal)));
  });

  it("desktop: waits for the system browser, then refreshes the connections", async () => {
    mocks.desktop = true;
    let finish: (outcome: unknown) => void = () => {};
    mocks.connect.mockImplementation(() => new Promise((resolve) => (finish = resolve)));
    renderPage([googleConnection([DRIVE])]);
    const docs = await screen.findByTestId("product-google_docs");
    await userEvent.click(within(docs).getByRole("button", { name: "Allow access for Google Docs" }));
    expect(await within(docs).findByRole("status")).toHaveTextContent("Finish signing in to Google in your browser.");
    expect(within(docs).getByRole("button", { name: "Allow access for Google Docs" })).toBeDisabled();
    expect(within(docs).getByRole("button", { name: "Cancel" })).toBeInTheDocument();

    const reads = mocks.listConnections.mock.calls.length;
    finish({ kind: "connected", connection: {} });
    await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledWith("Google Docs can use your Google connection"));
    await waitFor(() => expect(mocks.listConnections.mock.calls.length).toBeGreaterThan(reads));
    expect(within(docs).queryByRole("status")).not.toBeInTheDocument();
  });

  it("desktop: Cancel releases the waiting flow", async () => {
    mocks.desktop = true;
    let signal: AbortSignal | undefined;
    mocks.connect.mockImplementation((_input: unknown, s: AbortSignal) => {
      signal = s;
      return new Promise(() => {});
    });
    renderPage([googleConnection([DRIVE])]);
    const docs = await screen.findByTestId("product-google_docs");
    await userEvent.click(within(docs).getByRole("button", { name: "Allow access for Google Docs" }));
    await userEvent.click(await within(docs).findByRole("button", { name: "Cancel" }));
    expect(signal?.aborted).toBe(true);
    expect(within(docs).getByRole("button", { name: "Allow access for Google Docs" })).toBeEnabled();
  });

  it("says a product is unavailable when Google sign-in isn't set up here", async () => {
    integrations[1] = { ...googleIntegration, methods: [{ ...oauth, available: false, unavailableReason: "not set" }] };
    renderPage([]);
    const drive = await screen.findByTestId("product-google_drive");
    expect(drive).toHaveAttribute("data-access", "unavailable");
    expect(drive).toHaveTextContent("Google sign-in isn't available on this deployment yet.");
    expect(within(drive).queryByRole("button")).not.toBeInTheDocument();
  });
});

describe("IntegrationsSettings: Attio (mcp_oauth)", () => {
  it("signs in to Attio with the same StartOAuth flow as any OAuth integration", async () => {
    renderPage([]);
    await userEvent.click(await screen.findByRole("button", { name: "Connect Attio" }));
    await userEvent.click(await screen.findByRole("button", { name: /Continue to Attio/ }));
    await waitFor(() => expect(mocks.connect).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "attio" }), expect.any(AbortSignal)));
  });

  it("shows the workspace the identity probe names", async () => {
    renderPage([
      create(ConnectionSchema, {
        id: "c-attio",
        integrationId: "attio",
        name: "Attio",
        accountLabel: "Acme (ada@acme.test)",
        status: ConnectionStatus.ACTIVE,
        isDefault: true,
      }),
    ]);
    const row = await screen.findByTestId("connection-c-attio");
    expect(row).toHaveTextContent("Acts as Acme (ada@acme.test)");
  });
});
