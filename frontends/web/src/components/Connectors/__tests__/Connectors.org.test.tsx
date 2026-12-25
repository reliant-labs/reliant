/**
 * Connectors, the active organization's accounts: listed under their service
 * beside the caller's own, read-only for members, managed by admins as the
 * org's; and adding one for everyone, only where the server allows it.
 */
import { acme, connection, desktopBridge, mocks, openRow, renderPage, resetMocks, serve } from "./harness";

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiKeyConnectionKind, ConnectionAuthKind, ConnectionOwnerKind, ConnectionStatus } from "@/gen/reliant/v1/connection_pb";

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
  { id: "slack", displayName: "Slack", methods: [oauth], connectionParams: [] },
  {
    id: "twilio",
    displayName: "Twilio",
    methods: [{ kind: ConnectionAuthKind.BASIC, available: true, unavailableReason: "", fieldLabels: { username: "Account SID", password: "Auth Token" } }],
    connectionParams: [],
  },
];

const connections = [
  connection({ id: "c-mine", integrationId: "slack", name: "My Slack", status: ConnectionStatus.ACTIVE, isDefault: true }),
  connection({
    id: "c-acme",
    integrationId: "slack",
    name: "Acme bot",
    status: ConnectionStatus.ACTIVE,
    isDefault: true,
    ownerKind: ConnectionOwnerKind.ORG,
    orgId: "org-a",
  }),
  // Another org's: never shown.
  connection({ id: "c-other", integrationId: "slack", name: "Other org bot", status: ConnectionStatus.ACTIVE, ownerKind: ConnectionOwnerKind.ORG, orgId: "org-z" }),
];

const disabled = () =>
  new ConnectError("org connections are not enabled on this deployment", Code.FailedPrecondition, { "x-forge-error-reason": "org_connections_disabled" });

beforeEach(() => {
  resetMocks();
  for (const fn of Object.values(rpc)) fn.mockReset();
  mocks.org = acme("admin");
  rpc.startOAuth.mockResolvedValue("https://slack.com/oauth/v2/authorize?state=s");
  rpc.createKey.mockResolvedValue({});
  rpc.test.mockResolvedValue({ ok: true, probed: true, accountLabel: "acme-bot" });
  rpc.rename.mockResolvedValue({});
  rpc.setDefault.mockResolvedValue({});
  rpc.remove.mockResolvedValue({});
  serve({
    connections,
    integrations,
    handlers: {
      "ConnectionService.StartOAuth": (req) => rpc.startOAuth(req).then((authorizeUrl: string) => ({ authorizeUrl })),
      "ConnectionService.CreateApiKeyConnection": (req) => rpc.createKey(req),
      "ConnectionService.RenameConnection": (req) => rpc.rename(req),
      "ConnectionService.SetDefaultConnection": (req) => rpc.setDefault(req),
      "ConnectionService.TestConnection": (req) => rpc.test(req),
      "ConnectionService.DeleteConnection": (req) => rpc.remove(req),
    },
  });
});

afterEach(() => {
  (window as unknown as { electronAPI?: unknown }).electronAPI = undefined;
});

/** Twilio's card, then "who can use it?" answered for the org. */
async function addTwilioForAcme() {
  await userEvent.click(await screen.findByRole("button", { name: "Connect Twilio" }));
  const who = await screen.findByRole("dialog", { name: /Connect Twilio/ });
  await userEvent.click(within(who).getByRole("radio", { name: /Everyone at Acme/ }));
  await userEvent.click(within(who).getByRole("button", { name: "Continue" }));
  const dialog = await screen.findByRole("dialog", { name: /Connect Twilio for Acme/ });
  await userEvent.type(within(dialog).getByLabelText("Account SID"), "AC123");
  await userEvent.type(within(dialog).getByLabelText("Auth Token"), "secret-token");
  await userEvent.click(within(dialog).getByRole("button", { name: "Save connection" }));
  return dialog;
}

describe("Connectors: the active org's accounts", () => {
  it("lists them under their service beside the caller's own, and no other org's", async () => {
    renderPage();
    const slack = await openRow("slack");
    expect(slack).toHaveTextContent("You and everyone at Acme");
    expect(within(slack).getByTestId("connection-c-mine")).toHaveTextContent("You, in all projects");
    expect(within(slack).getByTestId("connection-c-acme")).toHaveTextContent("Everyone at Acme");
    expect(screen.queryByTestId("connection-c-other")).toBeNull();
  });

  it("is read-only for a member: no choice of owner, and no row action but Copy id", async () => {
    mocks.org = acme("member");
    renderPage();
    const slack = await openRow("slack");
    expect(slack).toHaveTextContent("Only its admins and owners add and manage them");
    const account = within(slack).getByTestId("connection-c-acme");
    expect(within(account).getAllByRole("button").map((b) => b.getAttribute("aria-label"))).toEqual(["More actions for Acme bot"]);
    await userEvent.click(within(account).getByRole("button", { name: "More actions for Acme bot" }));
    expect((await screen.findAllByRole("menuitem")).map((m) => m.textContent)).toEqual(["Copy id"]);
    // Their own accounts stay theirs to manage.
    expect(within(slack).getByRole("button", { name: "Test My Slack" })).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    // Adding goes straight to the dialog: there is no "who can use it?".
    await userEvent.click(screen.getByRole("button", { name: "Connect Twilio" }));
    expect(await screen.findByRole("dialog", { name: /Connect Twilio/ })).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: /Everyone at Acme/ })).not.toBeInTheDocument();
  });

  it("shows no org accounts and offers no org without an active org (no control plane, or no org)", async () => {
    mocks.org = null;
    renderPage();
    const slack = await openRow("slack");
    expect(within(slack).getByTestId("connection-c-mine")).toBeInTheDocument();
    expect(screen.queryByTestId("connection-c-acme")).toBeNull();
    expect(slack).not.toHaveTextContent("Acme");
    expect(document.body).not.toHaveTextContent("share it with everyone");
  });

  it("an admin adds a key account as the org's", async () => {
    renderPage();
    await addTwilioForAcme();
    await waitFor(() =>
      expect(rpc.createKey).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "twilio", kind: ApiKeyConnectionKind.BASIC, ownerOrgId: "org-a" })),
    );
  });

  it("an admin starts OAuth as the org's", async () => {
    // Desktop, so the flow waits on the system browser instead of navigating.
    const bridge = desktopBridge();
    renderPage();
    const slack = await openRow("slack");
    await userEvent.click(within(slack).getByRole("button", { name: "Add another Slack account" }));
    const who = await screen.findByRole("dialog", { name: /Connect Slack/ });
    await userEvent.click(within(who).getByRole("radio", { name: /Everyone at Acme/ }));
    await userEvent.click(within(who).getByRole("button", { name: "Continue" }));
    await userEvent.click(await screen.findByRole("button", { name: /Continue to Slack/ }));

    await waitFor(() => expect(bridge.openExternal).toHaveBeenCalledWith("https://slack.com/oauth/v2/authorize?state=s"));
    expect(rpc.startOAuth).toHaveBeenCalledWith(expect.objectContaining({ integrationId: "slack", ownerOrgId: "org-a" }));
  });

  it("a personal account names no org", async () => {
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Connect Twilio" }));
    const who = await screen.findByRole("dialog", { name: /Connect Twilio/ });
    expect(within(who).getByRole("radio", { name: /Just you/ })).toBeChecked();
    await userEvent.click(within(who).getByRole("button", { name: "Continue" }));
    const dialog = await screen.findByRole("dialog", { name: /Connect Twilio/ });
    await userEvent.type(within(dialog).getByLabelText("Account SID"), "AC123");
    await userEvent.type(within(dialog).getByLabelText("Auth Token"), "secret-token");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save connection" }));
    await waitFor(() => expect(rpc.createKey).toHaveBeenCalledTimes(1));
    expect((rpc.createKey.mock.calls[0]![0] as { ownerOrgId?: string }).ownerOrgId).toBeUndefined();
  });

  it("when the deployment refuses org accounts, stops offering the choice, says why, and keeps the list", async () => {
    rpc.createKey.mockRejectedValue(disabled());
    renderPage();
    const dialog = await addTwilioForAcme();
    expect(await within(dialog).findByText("Adding connections for Acme isn't enabled on this deployment yet.")).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));

    expect(screen.getByTestId("org-connections-disabled")).toHaveTextContent("isn’t enabled on this deployment yet");
    await userEvent.click(screen.getByRole("button", { name: "Connect Twilio" }));
    expect(screen.queryByRole("radio", { name: /Everyone at Acme/ })).not.toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    const slack = await openRow("slack");
    expect(within(slack).getByTestId("connection-c-acme")).toBeInTheDocument();
  });

  it("acts on an org account as the org's", async () => {
    renderPage();
    const slack = await openRow("slack");
    const account = within(slack).getByTestId("connection-c-acme");
    await userEvent.click(within(account).getByRole("button", { name: "Test Acme bot" }));
    await waitFor(() => expect(rpc.test).toHaveBeenCalledWith(expect.objectContaining({ id: "c-acme", ownerOrgId: "org-a" })));

    await userEvent.click(within(account).getByRole("button", { name: "More actions for Acme bot" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const input = within(account).getByRole("textbox", { name: "Name" });
    await userEvent.clear(input);
    await userEvent.type(input, "Acme alerts{Enter}");
    await waitFor(() => expect(rpc.rename).toHaveBeenCalledWith(expect.objectContaining({ id: "c-acme", name: "Acme alerts", ownerOrgId: "org-a" })));

    await userEvent.click(within(account).getByRole("button", { name: "More actions for Acme bot" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Remove…" }));
    const confirm = await screen.findByRole("dialog");
    expect(confirm).toHaveTextContent("Acme's default Slack account");
    await userEvent.click(within(confirm).getByRole("button", { name: "Remove account" }));
    await waitFor(() => expect(rpc.remove).toHaveBeenCalledWith(expect.objectContaining({ id: "c-acme", ownerOrgId: "org-a" })));
  });

  it("acts on a personal account naming no org", async () => {
    renderPage();
    const slack = await openRow("slack");
    await userEvent.click(within(slack).getByRole("button", { name: "Test My Slack" }));
    await waitFor(() => expect(rpc.test).toHaveBeenCalledTimes(1));
    expect((rpc.test.mock.calls[0]![0] as { ownerOrgId?: string }).ownerOrgId).toBeUndefined();
  });
});
