/**
 * Connectors, hosted GitHub: the account linked to the Reliant account is no
 * saved connection (the delegated method stores none), so the page reads it
 * from control-plane and shows it as GitHub's account.
 */
import { acme, connection, mocks, openRow, renderPage, resetMocks, row, serve } from "./harness";

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectionAuthKind } from "@/gen/reliant/v1/connection_pb";

const credential = vi.hoisted(() => ({ current: {} as Record<string, unknown>, asked: vi.fn() }));
vi.mock("@/hooks/useGitHubCredential", () => ({
  GITHUB_CREDENTIAL_QUERY_KEY: ["gitCredential", "github"],
  useGitHubCredential: ({ enabled = true }: { enabled?: boolean } = {}) => {
    credential.asked(enabled);
    return {
      scopes: "",
      installations: [],
      isLoading: false,
      isError: false,
      refresh: vi.fn(),
      ...(enabled ? credential.current : { hasToken: false }),
    };
  },
}));

const method = (kind: ConnectionAuthKind) => ({ kind, available: true, unavailableReason: "", fieldLabels: {} });
const delegated = { id: "github", displayName: "GitHub", methods: [method(ConnectionAuthKind.DELEGATED), method(ConnectionAuthKind.API_KEY)], connectionParams: [] };
const installed = { hasToken: true, accountLogin: "octocat", kind: "github_app", health: "valid", installations: [{ accountLogin: "octocat" }] };

beforeEach(() => {
  resetMocks();
  credential.current = installed;
  credential.asked.mockClear();
  serve({ integrations: [delegated] });
});

describe("Connectors: the linked GitHub account", () => {
  it("is GitHub's account, works without a machine, and is managed in Settings", async () => {
    renderPage();
    const github = await openRow("github");
    expect(github).toHaveTextContent("octocat · Linked to your Reliant account");
    expect(github).toHaveTextContent("You, in all projects");
    expect(github).toHaveTextContent("Works without a machine");
    const account = within(github).getByTestId("linked-account");
    expect(within(account).getByRole("link", { name: "Manage in Settings → GitHub" })).toHaveAttribute("href", "/settings/git-connections");
    // Connected, so it is not offered again.
    expect(screen.queryByTestId("add-account:github")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Connect GitHub" })).not.toBeInTheDocument();
  });

  it("is offered to connect while none is linked, asking no one who it is for", async () => {
    credential.current = { hasToken: false };
    mocks.org = acme("owner");
    serve({ integrations: [{ ...delegated, methods: [method(ConnectionAuthKind.DELEGATED)] }] });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Connect GitHub" }));
    expect(await screen.findByText("Link your GitHub account")).toBeInTheDocument();
    expect(screen.queryByText("Who can use it?")).not.toBeInTheDocument();
    expect(screen.queryByTestId("connector-github")).not.toBeInTheDocument();
  });

  it("adds another account as a saved key, not the linked one again", async () => {
    renderPage();
    const github = await openRow("github");
    await userEvent.click(within(github).getByRole("button", { name: "Add another GitHub account" }));
    expect(await screen.findByLabelText(/api key/i)).toBeInTheDocument();
    expect(screen.queryByText("Provided by Reliant")).not.toBeInTheDocument();
  });

  it("asks for attention when the linked sign-in stopped working", async () => {
    credential.current = { ...installed, health: "needsReconnect" };
    renderPage();
    const item = await screen.findByTestId("attention-linked:github");
    expect(within(item).getByRole("link", { name: "Reconnect in Settings" })).toHaveAttribute("href", "/settings/git-connections");
    expect(await row("github")).toHaveTextContent("Needs sign-in again");
  });

  it("says setup is needed while the App is installed nowhere", async () => {
    credential.current = { ...installed, installations: [], installUrl: "https://github.com/apps/reliant/installations/new" };
    renderPage();
    const github = await openRow("github");
    expect(github).toHaveTextContent("Needs setup");
    expect(within(github).getByRole("link", { name: "Install it on GitHub" })).toHaveAttribute("href", "https://github.com/apps/reliant/installations/new");
  });

  it("says when the linked account could not be checked", async () => {
    credential.current = { hasToken: false, isError: true };
    renderPage();
    expect(await screen.findByText("Couldn’t check your GitHub account.")).toBeInTheDocument();
  });

  it("is not read where GitHub is not delegated", async () => {
    serve({
      integrations: [{ ...delegated, methods: [method(ConnectionAuthKind.OAUTH2)] }],
      connections: [connection({ id: "c-gh", integrationId: "github", name: "Work GitHub" })],
    });
    renderPage();
    await openRow("github");
    expect(screen.queryByTestId("linked-account")).not.toBeInTheDocument();
    await waitFor(() => expect(credential.asked).toHaveBeenCalled());
    expect(credential.asked).not.toHaveBeenCalledWith(true);
  });
});
