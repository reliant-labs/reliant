// Copyright (c) 2026 Reliant Labs

/**
 * An access request's card among a chat's pending approvals: rendered as the
 * request's card (ConnectionGrantCard), decided only through its review, and
 * never by Approve all, the shortcut, or a plain ApprovalService.Approve.
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { SurfaceProvider } from "../../../lib/surfaceContext";
import { approvalServiceKeys } from "../../../hooks/approval-service-hooks_gen";
import { ApprovalStatus, ApprovalType, ConnectionGrantCardStatus, type Approval } from "../../../gen/reliant/v1/approval_pb";
import type { MyOrg } from "../../../services/controlPlane/orgs";

const mocks = vi.hoisted(() => ({ pending: [] as Approval[], approve: vi.fn(), batchApprove: vi.fn() }));

vi.mock("../../../store/chatStoreHooks", () => ({ useActiveChatId: () => "chat-1" }));
vi.mock("../../../hooks/approval-queries", () => ({
  usePendingApprovals: () => ({ data: { approvals: mocks.pending } }),
  useApproveToolRequest: () => ({ mutate: (req: unknown) => mocks.approve(req) }),
  useDenyToolRequest: () => ({ mutate: vi.fn() }),
  useBatchApproveInChat: () => ({ mutate: (req: unknown) => mocks.batchApprove(req) }),
  useBatchDenyInChat: () => ({ mutate: vi.fn() }),
}));
vi.mock("../../../hooks/useOrgs", async (importOriginal) => {
  const org = (): MyOrg => ({ id: "org-acme", name: "Acme", slug: "acme", role: "admin", isOwner: false, isDefault: true });
  return { ...(await importOriginal<typeof import("../../../hooks/useOrgs")>()), useActiveOrg: () => ({ active: org(), orgs: [org()], activeOrgId: "org-acme" }) };
});
vi.mock("../../../hooks/sharing-queries", () => ({ useOrgMemberNames: () => new Map() }));
vi.mock("../../../lib/auth/use-auth", () => ({ useAuthIdentity: () => ({ id: "u-alex", isApiKey: false }) }));

import { PermissionsPanel } from "../PermissionsPanel";

const now = new Date().toISOString();
const step: Approval = {
  $typeName: "reliant.v1.Approval", id: "appr-step", chatId: "chat-1", entityId: "wf:2", approvalType: ApprovalType.WORKFLOW_STEP,
  title: "Deploy to production?", status: ApprovalStatus.PENDING, createdAt: now, options: [],
};
const other: Approval = { ...step, id: "appr-other", title: "Run tests?" };
const grant: Approval = {
  ...step,
  id: "appr-grant",
  entityId: "connection_grant_request:req-1",
  approvalType: ApprovalType.TOOL_CALL,
  title: "Waiting for an org admin to grant Attio to Enrich new leads.",
  connectionGrant: {
    $typeName: "reliant.v1.ConnectionGrantCard", requestId: "req-1", connectionId: "conn-attio", connectionName: "Attio", orgId: "org-acme", ownerUserId: "",
    workflow: { $typeName: "reliant.v1.ConnectionGrantWorkflow", source: "account", workflowId: "wfd-1", projectId: "", path: "", definitionDigest: "wfc1:9c4e2b6a17f0", displayName: "Enrich new leads" },
    requestedBy: "u-maya", runId: "run-7", requestedAt: now, status: ConnectionGrantCardStatus.PENDING,
  },
};

function renderPanel(queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return render(
    <QueryClientProvider client={queryClient}>
      <SurfaceProvider surface="desktop">
        <PermissionsPanel chatId="chat-1" />
      </SurfaceProvider>
    </QueryClientProvider>,
  );
}

describe("PermissionsPanel: a connection's access request", () => {
  beforeEach(() => {
    mocks.approve.mockReset();
    mocks.batchApprove.mockReset();
  });

  it("is the request's card, with Approve through its review", () => {
    mocks.pending = [grant];
    renderPanel();
    expect(screen.getByTestId("connection-grant-card-req-1")).toHaveTextContent("Waiting for an org admin to grant Attio to this workflow.");
    expect(screen.getByRole("button", { name: "Review and approve" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Approve/ })).toBeNull();
  });

  it("is never in Approve all", () => {
    mocks.pending = [step, other, grant];
    renderPanel();
    fireEvent.click(screen.getByRole("button", { name: /approve all 2/i }));
    expect(mocks.batchApprove).toHaveBeenCalledWith({ requestIds: ["appr-step", "appr-other"] });
    expect(mocks.approve).not.toHaveBeenCalled();
  });

  it("is recognised by its entity id when the stream brought no card fields: a placeholder, never a plain Approve, read again once", () => {
    // What an older server's ApprovalCreate leaves in the cache: the entity id, the title and the type.
    const streamed: Approval = { ...step, id: "appr-streamed", entityId: "connection_grant_request:req-1", approvalType: ApprovalType.TOOL_CALL, title: grant.title };
    mocks.pending = [step, other, streamed];
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    const view = renderPanel(queryClient);

    // The server's sentence, which names who decides.
    expect(screen.getByTestId("connection-grant-placeholder-appr-streamed")).toHaveTextContent("Waiting for an org admin to grant Attio to Enrich new leads.");
    expect(screen.getByTestId("approval-appr-streamed").querySelector("button")).toBeNull();
    expect(invalidate).toHaveBeenCalledTimes(1);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: approvalServiceKeys.listApprovalsByChat({ chatId: "chat-1" }) });

    view.rerender(
      <QueryClientProvider client={queryClient}>
        <SurfaceProvider surface="desktop">
          <PermissionsPanel chatId="chat-1" />
        </SurfaceProvider>
      </QueryClientProvider>,
    );
    expect(invalidate).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole("button", { name: /approve all 2/i }));
    expect(mocks.batchApprove).toHaveBeenCalledWith({ requestIds: ["appr-step", "appr-other"] });
    expect(mocks.approve).not.toHaveBeenCalled();
  });

  it("names a personal connection's owner in the placeholder, as the server's title does, and says no more without one", () => {
    const personal: Approval = {
      ...step,
      id: "appr-personal",
      entityId: "connection_grant_request:req-2",
      approvalType: ApprovalType.TOOL_CALL,
      title: "Waiting for the connection's owner to let the workflow \"Sync\" use the connection \"Attio\".\nConnection: Attio",
    };
    const untitled: Approval = { ...personal, id: "appr-untitled", entityId: "connection_grant_request:req-3", title: "" };
    mocks.pending = [personal, untitled];
    renderPanel();
    const placeholder = screen.getByTestId("connection-grant-placeholder-appr-personal");
    expect(placeholder).toHaveTextContent('Waiting for the connection\'s owner to let the workflow "Sync" use the connection "Attio".');
    expect(placeholder).not.toHaveTextContent(/org admin|Connection: Attio/);
    expect(screen.getByTestId("connection-grant-placeholder-appr-untitled")).toHaveTextContent("An access request is waiting for a decision.");
  });
});
