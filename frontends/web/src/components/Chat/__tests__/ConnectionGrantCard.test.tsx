// Copyright (c) 2026 Reliant Labs

/**
 * The chat card a run refused a connection leaves: informational for
 * everyone, with Approve and Deny only for those who may decide the request
 * (an admin of the connection's org, or a personal connection's owner).
 */
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import type { MyOrg } from "@/services/controlPlane/orgs";

const mocks = vi.hoisted(() => ({ role: "admin" as string, me: "u-alex", apiKey: false, decide: vi.fn() }));

vi.mock("@/hooks/useOrgs", async (importOriginal) => {
  const org = (): MyOrg => ({ id: "org-acme", name: "Acme", slug: "acme", role: mocks.role, isOwner: false, isDefault: true });
  return { ...(await importOriginal<typeof import("@/hooks/useOrgs")>()), useActiveOrg: () => ({ active: org(), orgs: [org()], activeOrgId: "org-acme" }) };
});
vi.mock("@/hooks/sharing-queries", () => ({ useOrgMemberNames: () => new Map([["u-maya", "Maya"]]) }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => ({ id: mocks.me, isApiKey: mocks.apiKey }) }));
vi.mock("@/components/runs/useOpenRun", () => ({ useOpenRun: () => vi.fn() }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { ConnectionGrantCard, type ConnectionGrantCardData } from "../ConnectionGrantCard";

const data = (extra: Partial<ConnectionGrantCardData> = {}): ConnectionGrantCardData => ({
  requestId: "req-1",
  connectionId: "conn-attio",
  connectionName: "Attio",
  orgId: "org-acme",
  ownerUserId: "",
  workflow: { source: "account", workflowId: "wfd-1", projectId: "", path: "", digest: "wfc1:9c4e2b6a17f0", displayName: "Enrich new leads" },
  requestedBy: "u-maya",
  runId: "run-7",
  requestedAt: "2026-12-09T21:35:00Z",
  status: "pending",
  ...extra,
});

const YAML = "nodes:\n  - id: find_company\n    uses: http/request@1\n    with:\n      connection: attio\n      url: https://api.attio.com/v2/x\n";

function renderCard(d: ConnectionGrantCardData) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ConnectionGrantCard data={d} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  mocks.role = "admin";
  mocks.me = "u-alex";
  mocks.apiKey = false;
  mocks.decide.mockReset();
  mocks.decide.mockResolvedValue({});
  setTransport(
    mockTransport({
      "ConnectionService.DecideConnectionGrantRequest": (req) => mocks.decide(req),
      "ConnectionService.GetConnection": () => ({ connection: { id: "conn-attio", allowedHosts: ["api.attio.com"] } }),
      "ConnectionService.PreviewWorkflowDigest": () => ({
        definitionDigest: "wfc1:9c4e2b6a17f0",
        yaml: YAML,
        displayName: "Enrich new leads",
        references: [{ workflowRef: "", nodeId: "find_company", nodeKind: "http/request@1", urlHosts: ["api.attio.com"], line: 2 }],
      }),
    }),
  );
});

describe("ConnectionGrantCard", () => {
  it("tells a member who decides, and offers no action", () => {
    mocks.role = "member";
    renderCard(data());
    const card = screen.getByTestId("connection-grant-card-req-1");
    expect(card).toHaveTextContent("Waiting for an org admin to grant Attio to this workflow.");
    expect(card).toHaveTextContent("wfc1:9c4e2b…");
    expect(card).toHaveTextContent("An owner or admin of Acme decides it");
    expect(within(card).queryByRole("button")).toBeNull();
  });

  it("gives an admin of the connection's org Approve, after the review, and Deny", async () => {
    renderCard(data());
    await userEvent.click(screen.getByRole("button", { name: "Review and approve" }));
    const dialog = await screen.findByRole("dialog", { name: "Approve Enrich new leads?" });
    expect(await within(dialog).findByTestId("digest-ref-find_company")).toHaveTextContent("api.attio.com");
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(mocks.decide).toHaveBeenCalledWith(expect.objectContaining({ id: "req-1", approve: true, ownerOrgId: "org-acme" })));
    expect(await screen.findByText("Attio is granted to this workflow. Its next run may use it.")).toBeInTheDocument();
  });

  it("denies at once", async () => {
    renderCard(data());
    await userEvent.click(screen.getByRole("button", { name: "Deny" }));
    await waitFor(() => expect(mocks.decide).toHaveBeenCalledWith(expect.objectContaining({ id: "req-1", approve: false })));
    expect(await screen.findByText("Access to Attio was denied for this workflow.")).toBeInTheDocument();
  });

  it("says the next run files a new request when the workflow changed since", async () => {
    mocks.decide.mockRejectedValue(new ConnectError("changed", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_request_stale" }));
    renderCard(data());
    await userEvent.click(screen.getByRole("button", { name: "Review and approve" }));
    const dialog = await screen.findByRole("dialog", { name: "Approve Enrich new leads?" });
    await within(dialog).findByTestId("digest-review");
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    expect(await within(dialog).findByTestId("approve-stale")).toBeInTheDocument();
    expect(screen.getByTestId("connection-grant-card-req-1")).toHaveTextContent("The next run of it files a new request.");
  });

  it("offers no decision in an API-key session, even an org admin's", () => {
    mocks.apiKey = true;
    renderCard(data());
    expect(screen.getByTestId("connection-grant-card-req-1")).toHaveTextContent("Waiting for an org admin to grant Attio to this workflow.");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("keeps Approve off when the connection's allowed hosts cannot be read", async () => {
    setTransport(
      mockTransport({
        "ConnectionService.GetConnection": () => Promise.reject(new ConnectError("backend down", Code.Unavailable)),
        "ConnectionService.PreviewWorkflowDigest": () => ({ definitionDigest: "wfc1:9c4e2b6a17f0", yaml: YAML, displayName: "Enrich new leads", references: [] }),
      }),
    );
    renderCard(data());
    await userEvent.click(screen.getByRole("button", { name: "Review and approve" }));
    const dialog = await screen.findByRole("dialog", { name: "Approve Enrich new leads?" });
    expect(await within(dialog).findByTestId("approve-hosts-error")).toHaveTextContent("backend down");
    expect(within(dialog).getByRole("button", { name: "Approve" })).toBeDisabled();
  });

  it("lets a personal connection's owner decide, and nobody else", () => {
    const personal = data({ orgId: "", ownerUserId: "u-alex" });
    const { unmount } = renderCard(personal);
    expect(screen.getByRole("button", { name: "Review and approve" })).toBeInTheDocument();
    expect(screen.getByTestId("connection-grant-card-req-1")).toHaveTextContent("Waiting for you, its owner, to grant Attio to this workflow.");
    expect(screen.getByTestId("connection-grant-card-req-1")).not.toHaveTextContent(/org admin/);
    unmount();
    mocks.me = "u-someone-else";
    renderCard(personal);
    expect(screen.queryByRole("button", { name: "Review and approve" })).toBeNull();
  });

  it("names a personal connection's owner, never an org admin, to everyone else", () => {
    mocks.me = "u-alex";
    const { unmount } = renderCard(data({ orgId: "", ownerUserId: "u-maya" }));
    const card = screen.getByTestId("connection-grant-card-req-1");
    expect(card).toHaveTextContent("Waiting for Maya, who owns Attio, to grant it to this workflow.");
    expect(card).toHaveTextContent("Maya, its owner, decides it");
    expect(card).not.toHaveTextContent(/org admin|admin of/);
    unmount();
    // An owner this viewer cannot name is still the owner.
    renderCard(data({ orgId: "", ownerUserId: "u-unknown" }));
    expect(screen.getByTestId("connection-grant-card-req-1")).toHaveTextContent("Waiting for the owner of Attio to grant it to this workflow.");
  });

  it("names the workflow version, project workflows included", () => {
    renderCard(data({ workflow: { source: "project", workflowId: "", projectId: "p", path: ".reliant/workflows/crm.yaml", digest: "", displayName: "" } }));
    expect(screen.getByTestId("connection-grant-card-req-1")).toHaveTextContent(".reliant/workflows/crm.yaml");
  });
});
