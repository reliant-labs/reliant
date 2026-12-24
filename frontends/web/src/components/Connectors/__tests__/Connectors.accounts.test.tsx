/**
 * Connectors, accounts: every connection, under its service, with what names
 * it; Test, Rename, Make default and Remove on the ConnectionService's own
 * writes; adding one; and the OAuth return.
 */
import { acme, connection, desktopBridge, mocks, openRow, renderPage, resetMocks, row, serve, trigger } from "./harness";

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiKeyConnectionKind, ConnectionAuthKind, ConnectionStatus } from "@/gen/reliant/v1/connection_pb";

const rpc = vi.hoisted(() => ({
  rename: vi.fn(),
  setDefault: vi.fn(),
  test: vi.fn(),
  remove: vi.fn(),
  startOAuth: vi.fn(),
  createKey: vi.fn(),
}));

const oauth = { kind: ConnectionAuthKind.OAUTH2, available: true, unavailableReason: "", fieldLabels: {} };
const integrations = [
  { id: "github", displayName: "GitHub", methods: [oauth], connectionParams: [] },
  { id: "slack", displayName: "Slack", methods: [oauth], connectionParams: [] },
  {
    id: "twilio",
    displayName: "Twilio",
    methods: [{ kind: ConnectionAuthKind.BASIC, available: true, unavailableReason: "", fieldLabels: { username: "Account SID", password: "Auth Token" } }],
    connectionParams: [],
  },
  {
    id: "gmail",
    displayName: "Gmail",
    methods: [{ kind: ConnectionAuthKind.OAUTH2, available: false, unavailableReason: "not set", fieldLabels: {} }],
    connectionParams: [],
  },
];

const connections = [
  connection({ id: "c-gh", integrationId: "github", name: "Work GitHub", accountLabel: "acme-bot", status: ConnectionStatus.ACTIVE, isDefault: true }),
  connection({ id: "c-gh2", integrationId: "github", name: "Personal", accountLabel: "octocat", status: ConnectionStatus.ACTIVE }),
  connection({
    id: "c-slack",
    integrationId: "slack",
    name: "Team Slack",
    authKind: ConnectionAuthKind.OAUTH2,
    status: ConnectionStatus.NEEDS_REAUTH,
    statusReason: "invalid_grant",
    lastUsedAt: new Date(Date.now() - 3 * 60 * 60_000).toISOString(),
  }),
];

const handlers = {
  "ConnectionService.StartOAuth": (req: unknown) => rpc.startOAuth(req).then((authorizeUrl: string) => ({ authorizeUrl })),
  "ConnectionService.CreateApiKeyConnection": (req: unknown) => rpc.createKey(req),
  "ConnectionService.RenameConnection": (req: unknown) => rpc.rename(req),
  "ConnectionService.SetDefaultConnection": (req: unknown) => rpc.setDefault(req),
  "ConnectionService.TestConnection": (req: unknown) => rpc.test(req),
  "ConnectionService.DeleteConnection": (req: unknown) => rpc.remove(req),
};

beforeEach(() => {
  resetMocks();
  for (const fn of Object.values(rpc)) fn.mockReset();
  rpc.startOAuth.mockResolvedValue("https://slack.com/oauth/v2/authorize?state=s");
  rpc.createKey.mockResolvedValue({});
  rpc.test.mockResolvedValue({ ok: true, probed: true, accountLabel: "acme-bot" });
  rpc.rename.mockResolvedValue({});
  rpc.setDefault.mockResolvedValue({});
  rpc.remove.mockResolvedValue({});
  mocks.triggers = [trigger("t1", "PR review", "c-gh"), trigger("t2", "Nightly triage", "c-gh"), trigger("t3", "Alerts")];
  serve({ connections, integrations, handlers });
});

afterEach(() => {
  (window as unknown as { electronAPI?: unknown }).electronAPI = undefined;
  vi.unstubAllGlobals();
});

describe("Connectors: accounts", () => {
  it("lists one row per service, and each account with its status and what names it", async () => {
    renderPage();
    const github = await openRow("github");
    expect(github).toHaveTextContent("2 accounts: acme-bot, octocat");
    const rows = within(within(github).getByRole("list", { name: "GitHub accounts" })).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("Work GitHub");
    expect(within(rows[0]!).getByText("Default")).toBeInTheDocument();
    expect(rows[0]).toHaveTextContent("Used by PR review and Nightly triage");
    expect(rows[1]).toHaveTextContent("No automation names it");

    const slack = await openRow("slack");
    const account = within(slack).getByTestId("connection-c-slack");
    expect(within(account).getByText("Needs sign-in again")).toBeInTheDocument();
    expect(account).toHaveTextContent("Slack stopped accepting the saved sign-in.");
    expect(account).toHaveTextContent("Last used 3 hours ago");
    // The provider's error code is never shown.
    expect(document.body).not.toHaveTextContent("invalid_grant");
  });

  it("says in words when an account needs signing in, and signs in to the same connection again", async () => {
    mocks.triggers = [trigger("t1", "Morning digest", "c-slack")];
    renderPage();
    const item = await screen.findByTestId("attention-account:c-slack");
    expect(screen.getByRole("heading", { name: "1 connector needs attention" })).toBeInTheDocument();
    expect(item).toHaveTextContent("Morning digest can’t use Slack until you sign in.");

    desktopBridge();
    await userEvent.click(within(item).getByRole("button", { name: "Sign in again to Slack (Team Slack)" }));
    await waitFor(() =>
      expect(rpc.startOAuth).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "slack", reconnectId: "c-slack" })),
    );
    expect((rpc.startOAuth.mock.calls[0]![0] as { ownerOrgId?: string }).ownerOrgId).toBeUndefined();
  });

  it("tests a connection against the live credential", async () => {
    renderPage();
    const github = await openRow("github");
    await userEvent.click(within(github).getByRole("button", { name: "Test Work GitHub" }));
    await waitFor(() => expect(rpc.test).toHaveBeenCalledWith(expect.objectContaining({ id: "c-gh" })));
  });

  it("says why a test failed without the server's error class", async () => {
    rpc.test.mockResolvedValue({ ok: false, probed: true, errorClass: "unauthorized" });
    renderPage();
    const github = await openRow("github");
    await userEvent.click(within(github).getByRole("button", { name: "Test Work GitHub" }));
    await waitFor(() =>
      expect(mocks.toast.error).toHaveBeenCalledWith("Work GitHub did not work", {
        description: "GitHub did not accept it. Sign in again, or remove it.",
      }),
    );
  });

  it("renames, and makes a connection the default", async () => {
    renderPage();
    const github = await openRow("github");
    const account = within(github).getByTestId("connection-c-gh2");
    await userEvent.click(within(account).getByRole("button", { name: "More actions for Personal" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Make default" }));
    await waitFor(() => expect(rpc.setDefault).toHaveBeenCalledWith(expect.objectContaining({ id: "c-gh2" })));

    await userEvent.click(within(account).getByRole("button", { name: "More actions for Personal" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const input = within(account).getByRole("textbox", { name: "Name" });
    await userEvent.clear(input);
    await userEvent.type(input, "Side projects{Enter}");
    await waitFor(() => expect(rpc.rename).toHaveBeenCalledWith(expect.objectContaining({ id: "c-gh2", name: "Side projects" })));
    // Focus comes back to the row's menu.
    await waitFor(() => expect(within(account).getByRole("button", { name: "More actions for Personal" })).toHaveFocus());
  });

  it("removes only after a confirmation that names the automations losing it", async () => {
    renderPage();
    const github = await openRow("github");
    const account = within(github).getByTestId("connection-c-gh");
    await userEvent.click(within(account).getByRole("button", { name: "More actions for Work GitHub" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Remove…" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("2 automations name it (PR review, Nightly triage)");
    expect(dialog).toHaveTextContent("Reliant revokes it at GitHub where it can");
    expect(rpc.remove).not.toHaveBeenCalled();
    await userEvent.click(within(dialog).getByRole("button", { name: "Remove account" }));
    await waitFor(() => expect(rpc.remove).toHaveBeenCalledWith(expect.objectContaining({ id: "c-gh" })));
  });
});

describe("Connectors: adding an account", () => {
  it("starts a first visit with accounts to connect", async () => {
    serve({ integrations, handlers });
    renderPage();
    expect(await screen.findByRole("heading", { name: "Nothing connected yet" })).toBeInTheDocument();
    for (const name of ["GitHub", "Slack", "Twilio"]) {
      expect(screen.getByRole("button", { name: `Connect ${name}` })).toBeInTheDocument();
    }
  });

  it.each([
    ["github", "GitHub"],
    ["linear", "Linear"],
  ])("can connect %s with only its recommended MCP server installed", async (id, displayName) => {
    const bridge = desktopBridge();
    serve({
      integrations: [{ id, displayName, methods: [oauth], connectionParams: [] }],
      servers: [{ name: `work-${id}`, recommendedName: id, enabled: true, connected: true, healthy: true }],
      handlers,
    });
    renderPage();
    expect(await row(id)).toBeInTheDocument();
    await userEvent.click(await screen.findByRole("button", { name: `Connect ${displayName}` }));
    await userEvent.click(await screen.findByRole("button", { name: `Continue to ${displayName}` }));

    await waitFor(() =>
      expect(rpc.startOAuth).toHaveBeenCalledWith(expect.objectContaining({ integrationId: id, redirectAfter: "/connectors" })),
    );
    expect(bridge.openExternal).toHaveBeenCalledWith("https://slack.com/oauth/v2/authorize?state=s");
  });

  it("offers no accounts when the deployment lists no integrations", async () => {
    serve({ handlers });
    renderPage();
    expect(await screen.findByRole("heading", { name: "Nothing connected yet" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Accounts" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Connect / })).not.toBeInTheDocument();
  });

  it("does not offer an integration this deployment cannot connect, and search says why", async () => {
    renderPage();
    await screen.findByTestId("add-account:twilio");
    expect(screen.queryByTestId("add-account:gmail")).not.toBeInTheDocument();
    await userEvent.type(screen.getByRole("searchbox"), "gmail");
    expect(screen.getByTestId("unavailable-account:gmail")).toHaveTextContent("Not available on this deployment yet.");
    expect(screen.queryByRole("button", { name: "Connect Gmail" })).not.toBeInTheDocument();
  });

  it("starts OAuth for a sign-in integration and returns to Connectors", async () => {
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    serve({ integrations, handlers });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Connect Slack" }));
    await userEvent.click(await screen.findByRole("button", { name: /Continue to Slack/ }));

    await waitFor(() => expect(assign).toHaveBeenCalledWith("https://slack.com/oauth/v2/authorize?state=s"));
    expect(rpc.startOAuth).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "slack", redirectAfter: "/connectors" }));
  });

  it("desktop: waits for the system browser with a loopback redirect instead of leaving the page", async () => {
    const bridge = desktopBridge();
    serve({ integrations, handlers });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Connect Slack" }));
    await userEvent.click(await screen.findByRole("button", { name: /Continue to Slack/ }));

    await waitFor(() => expect(bridge.openExternal).toHaveBeenCalledWith("https://slack.com/oauth/v2/authorize?state=s"));
    expect(rpc.startOAuth).toHaveBeenCalledWith(expect.objectContaining({ loopbackRedirect: "http://127.0.0.1:51000/callback" }));
  });

  it("opens the credential form for a key integration and saves it with CreateApiKeyConnection", async () => {
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Connect Twilio" }));

    const dialog = await screen.findByRole("dialog");
    await userEvent.type(within(dialog).getByLabelText("Account SID"), "AC123");
    await userEvent.type(within(dialog).getByLabelText("Auth Token"), "secret-token");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save connection" }));

    await waitFor(() =>
      expect(rpc.createKey).toHaveBeenCalledWith(
        expect.objectContaining({
          integrationId: "twilio",
          kind: ApiKeyConnectionKind.BASIC,
          fields: { username: "AC123", password: "secret-token" },
        }),
      ),
    );
    expect(rpc.startOAuth).not.toHaveBeenCalled();
  });

  it("adds another account to a service that already has one", async () => {
    renderPage();
    const slack = await openRow("slack");
    await userEvent.click(within(slack).getByRole("button", { name: "Add another Slack account" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Connect Slack");
    expect(screen.getByRole("button", { name: /Continue to Slack/ })).toBeInTheDocument();
  });
});

describe("Connectors: coming back from a provider", () => {
  it("opens the account that was connected, says so, and drops the parameter", async () => {
    mocks.search = { connection: "c-gh2" };
    renderPage();
    const github = await row("github");
    await waitFor(() => expect(within(github).getByTestId("connection-c-gh2")).toBeInTheDocument());
    expect(mocks.toast.success).toHaveBeenCalledWith("GitHub is connected");
    const [to] = mocks.navigate.mock.calls[0]! as [{ replace: boolean; search: (prev: object) => Record<string, unknown> }];
    expect(to.replace).toBe(true);
    expect(to.search({ connection: "c-gh2", projects: "p" })).toEqual({ connection: undefined, projects: "p" });
  });

  it("says when linking GitHub failed", async () => {
    mocks.search = { github_error: "access_denied", github_error_msg: "You declined access." };
    mocks.org = acme("member");
    renderPage();
    await waitFor(() =>
      expect(mocks.toast.error).toHaveBeenCalledWith("GitHub could not be linked", { id: "github-link", description: "You declined access." }),
    );
  });
});
