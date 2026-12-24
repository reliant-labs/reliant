/**
 * Connectors, the products that use the Google account (Drive, Docs…): under
 * Google's opened row, each with whether the grant covers it and the fix that
 * starts OAuth with the product's own id.
 */
import { connection, mocks, openRow, renderPage, resetMocks, serve } from "./harness";

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { create } from "@bufbuild/protobuf";

import { ConnectionAuthKind, ConnectionStatus, ListConnectionsResponseSchema, type Connection } from "@/gen/reliant/v1/connection_pb";

const oauthFlow = vi.hoisted(() => ({
  desktop: false,
  connect: vi.fn(),
  listConnections: vi.fn(),
}));

vi.mock("@/lib/connection-oauth", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/connection-oauth")>()),
  connectWithOAuth: oauthFlow.connect,
  connectsThroughSystemBrowser: () => oauthFlow.desktop,
}));

const DRIVE = "https://www.googleapis.com/auth/drive";
const DOCS = "https://www.googleapis.com/auth/documents";
const oauth = { kind: ConnectionAuthKind.OAUTH2, available: true, unavailableReason: "", fieldLabels: {} };
const googleIntegration = { id: "google", displayName: "Google", methods: [oauth], connectionParams: [] };
let integrations: unknown[] = [];

const googleConnection = (scopes: string[], status = ConnectionStatus.ACTIVE) =>
  connection({
    id: "c-google",
    integrationId: "google",
    name: "Google",
    accountLabel: "ada@acme.test",
    status,
    isDefault: true,
    scopes: ["openid", "https://www.googleapis.com/auth/userinfo.email", ...scopes],
  });

function renderWith(connections: Connection[]) {
  oauthFlow.listConnections.mockImplementation(() => create(ListConnectionsResponseSchema, { connections }));
  serve({ integrations, handlers: { "ConnectionService.ListConnections": () => oauthFlow.listConnections() } });
  return renderPage();
}

/** Google's row, opened, and one product in it. */
async function product(id: string) {
  const google = await openRow("google");
  return within(google).getByTestId(`product-${id}`);
}

beforeEach(() => {
  resetMocks();
  oauthFlow.connect.mockReset();
  oauthFlow.connect.mockResolvedValue({ kind: "redirecting" });
  oauthFlow.listConnections.mockReset();
  oauthFlow.desktop = false;
  integrations = [
    { id: "attio", displayName: "Attio", methods: [oauth], connectionParams: [] },
    googleIntegration,
    { id: "google_drive", displayName: "Google Drive", methods: [], connectionParams: [], connectsThrough: "google", requiredScopes: [DRIVE] },
    { id: "google_docs", displayName: "Google Docs", methods: [], connectionParams: [], connectsThrough: "google", requiredScopes: [DOCS] },
  ];
});

describe("Connectors: products of the Google account", () => {
  it("never offers a product as a connector of its own, and finds it under Google", async () => {
    renderWith([]);
    await screen.findByTestId("add-account:google");
    expect(screen.queryByTestId("add-account:google_docs")).not.toBeInTheDocument();
    await userEvent.type(screen.getByRole("searchbox"), "docs");
    const google = screen.getByTestId("add-account:google");
    expect(google).toHaveTextContent("Drive and Docs, with one Google sign-in");
    await userEvent.click(within(google).getByRole("button", { name: "Connect Google" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Connect Google");
  });

  it("shows Needs access for a product whose scopes the grant lacks, and asks for them", async () => {
    renderWith([googleConnection([DRIVE])]);
    const docs = await product("google_docs");
    const drive = screen.getByTestId("product-google_drive");
    expect(drive).toHaveAttribute("data-access", "enabled");
    expect(within(drive).getByText("Enabled")).toBeInTheDocument();
    expect(within(drive).queryByRole("button")).not.toBeInTheDocument();
    // The account is named once, for the group, not on every row.
    const products = screen.getByTestId("products-google");
    expect(within(products).getByTestId("products-google-uses")).toHaveTextContent("Uses your Google account (ada@acme.test)");
    expect(within(products).getAllByText(/Uses your Google account/)).toHaveLength(1);
    expect(docs).toHaveAttribute("data-access", "needs_access");
    expect(within(docs).getByText("Needs access")).toBeInTheDocument();
    expect(docs).toHaveTextContent("Your Google account hasn't been given Google Docs access yet.");
    expect(screen.getByRole("link", { name: /permissions/ })).toHaveAttribute("href", "https://myaccount.google.com/permissions");

    const allow = within(docs).getByRole("button", { name: "Allow access for Google Docs" });
    // The external-link icon sits in the button's own icon slot, beside the
    // label, never inside the truncating label span where it wraps out.
    expect(within(allow).getByText("Allow access").querySelector("svg")).toBeNull();
    expect(allow.querySelector(":scope > span[aria-hidden='true'] > svg")).not.toBeNull();
    await userEvent.click(allow);
    await waitFor(() =>
      expect(oauthFlow.connect).toHaveBeenCalledWith({ integrationId: "google_docs", redirectAfter: "/connectors" }, expect.any(AbortSignal)),
    );
    expect(oauthFlow.connect).toHaveBeenCalledTimes(1);
  });

  it("enables every product once the grant covers them", async () => {
    renderWith([googleConnection([DRIVE, DOCS])]);
    expect(await product("google_docs")).toHaveAttribute("data-access", "enabled");
    expect(screen.getByTestId("product-google_drive")).toHaveAttribute("data-access", "enabled");
    expect(within(screen.getByTestId("products-google")).queryByRole("button")).not.toBeInTheDocument();
  });

  it("asks to sign in again when the Google account needs it", async () => {
    renderWith([googleConnection([DRIVE], ConnectionStatus.NEEDS_REAUTH)]);
    const drive = await product("google_drive");
    expect(drive).toHaveAttribute("data-access", "reauth");
    await userEvent.click(within(drive).getByRole("button", { name: "Sign in again for Google Drive" }));
    await waitFor(() =>
      expect(oauthFlow.connect).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "google_drive" }), expect.any(AbortSignal)),
    );
  });

  it("desktop: waits for the system browser, then refreshes the connections", async () => {
    oauthFlow.desktop = true;
    let finish: (outcome: unknown) => void = () => {};
    oauthFlow.connect.mockImplementation(() => new Promise((resolve) => (finish = resolve)));
    renderWith([googleConnection([DRIVE])]);
    const docs = await product("google_docs");
    await userEvent.click(within(docs).getByRole("button", { name: "Allow access for Google Docs" }));
    expect(await within(docs).findByRole("status")).toHaveTextContent("Finish signing in to Google in your browser.");
    expect(within(docs).getByRole("button", { name: "Allow access for Google Docs" })).toBeDisabled();
    expect(within(docs).getByRole("button", { name: "Cancel" })).toBeInTheDocument();

    const reads = oauthFlow.listConnections.mock.calls.length;
    finish({ kind: "connected", connection: {} });
    await waitFor(() => expect(mocks.toast.success).toHaveBeenCalledWith("Google Docs can use your Google account"));
    await waitFor(() => expect(oauthFlow.listConnections.mock.calls.length).toBeGreaterThan(reads));
    expect(within(docs).queryByRole("status")).not.toBeInTheDocument();
  });

  it("desktop: Cancel releases the waiting flow", async () => {
    oauthFlow.desktop = true;
    let signal: AbortSignal | undefined;
    oauthFlow.connect.mockImplementation((_input: unknown, s: AbortSignal) => {
      signal = s;
      return new Promise(() => {});
    });
    renderWith([googleConnection([DRIVE])]);
    const docs = await product("google_docs");
    await userEvent.click(within(docs).getByRole("button", { name: "Allow access for Google Docs" }));
    await userEvent.click(await within(docs).findByRole("button", { name: "Cancel" }));
    expect(signal?.aborted).toBe(true);
    expect(within(docs).getByRole("button", { name: "Allow access for Google Docs" })).toBeEnabled();
  });

  it("says Google is unavailable when its sign-in isn't set up here", async () => {
    integrations[1] = { ...googleIntegration, methods: [{ ...oauth, available: false, unavailableReason: "not set" }] };
    renderWith([]);
    await screen.findByTestId("add-account:attio");
    expect(screen.queryByTestId("add-account:google")).not.toBeInTheDocument();
    await userEvent.type(screen.getByRole("searchbox"), "docs");
    expect(screen.getByTestId("unavailable-account:google")).toHaveTextContent("Not available on this deployment yet.");
    expect(screen.queryByRole("button", { name: /Google/ })).not.toBeInTheDocument();
  });
});

describe("Connectors: Attio (mcp_oauth)", () => {
  it("signs in to Attio with the same StartOAuth flow as any OAuth integration", async () => {
    renderWith([]);
    await userEvent.click(await screen.findByRole("button", { name: "Connect Attio" }));
    await userEvent.click(await screen.findByRole("button", { name: /Continue to Attio/ }));
    await waitFor(() =>
      expect(oauthFlow.connect).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "attio" }), expect.any(AbortSignal)),
    );
  });

  it("shows the workspace the identity probe names", async () => {
    renderWith([
      connection({
        id: "c-attio",
        integrationId: "attio",
        name: "Attio",
        accountLabel: "Acme (ada@acme.test)",
        status: ConnectionStatus.ACTIVE,
        isDefault: true,
      }),
    ]);
    const attio = await openRow("attio");
    expect(within(attio).getByTestId("connection-c-attio")).toHaveTextContent("Acts as Acme (ada@acme.test)");
  });
});
