// @vitest-environment node
import { beforeEach, afterEach, describe, expect, it } from "vitest";
import { ApprovalStatus, ConnectionProposalScope, SecretRequestCardStatus, type ListApprovalsByChatResponse } from "../../gen/reliant/v1/approval_pb";
import { queryClient } from "../../lib/query-client";
import { applyApprovalUpdate, approvalStatusFromFeed, patchApprovalsCache, upsertApprovalInCache, type ApprovalFields } from "../approval-queries";
import { approvalServiceKeys } from "../approval-service-hooks_gen";
import { create } from "@bufbuild/protobuf";
import { ApprovalSchema } from "../../gen/reliant/v1/approval_pb";

const now = "2026-01-01T00:00:00.000Z";

function approval(overrides: ApprovalFields & { id?: string }): ApprovalFields & { id: string } {
  return {
    id: "a1",
    chatId: "c1",
    entityId: "cb1",
    status: ApprovalStatus.PENDING,
    createdAt: now,
    ...overrides,
  };
}

// The stream patches the entry the generated useListApprovalsByChat reads.
const list = (chatId: string) =>
  queryClient.getQueryData<ListApprovalsByChatResponse>(approvalServiceKeys.listApprovalsByChat({ chatId }))
    ?.approvals;

// queryClient is a module singleton — clear between tests to avoid bleed.
beforeEach(() => queryClient.clear());
afterEach(() => queryClient.clear());

describe("approval cache patching", () => {
  it("upserts a new approval into an empty cache", () => {
    upsertApprovalInCache("c1", approval({ id: "a1" }));
    expect(list("c1")?.map((a) => a.id)).toEqual(["a1"]);
  });

  it("replaces an existing approval by id (no duplicate)", () => {
    upsertApprovalInCache("c1", approval({ id: "a1", status: ApprovalStatus.PENDING }));
    upsertApprovalInCache("c1", approval({ id: "a1", status: ApprovalStatus.APPROVED }));
    expect(list("c1")).toHaveLength(1);
    expect(list("c1")?.[0].status).toBe(ApprovalStatus.APPROVED);
  });

  it("keeps what an approval asked about when a resolution event lands", () => {
    upsertApprovalInCache("c1", approval({ id: "a1", title: "Post message in #general?", description: "to #general" }));
    upsertApprovalInCache("c1", { id: "a1", status: ApprovalStatus.APPROVED, createdAt: undefined, title: undefined });
    const [merged] = list("c1") ?? [];
    expect(merged.status).toBe(ApprovalStatus.APPROVED);
    expect(merged.title).toBe("Post message in #general?");
    expect(merged.description).toBe("to #general");
    expect(merged.createdAt).toBe(now);
  });

  it("a streamed Forge Change card carries what to grant, and its resolution keeps it", () => {
    const base = { update_type: "approval" as const, id: "a1", chat_id: "c1", approval_type: "tool_call" as const, entity_id: "e1", sequence_number: 1, created_at: now };
    applyApprovalUpdate("c1", {
      ...base,
      title: "Launch?",
      status: "pending",
      change_approval: { change_id: "chg-1", action: "roll_out", expected_revision: 7, percent_bp: 0, variant: "treatment", everyone: true, environment: "prod" },
    });
    applyApprovalUpdate("c1", { ...base, title: "", status: "approved" });
    const [card] = list("c1") ?? [];
    expect(card.status).toBe(ApprovalStatus.APPROVED);
    expect(card.changeApproval).toMatchObject({ changeId: "chg-1", action: "roll_out", expectedRevision: 7n, variant: "treatment", everyone: true, environment: "prod" });
  });

  describe("a streamed connection proposal", () => {
    const event = {
      update_type: "approval" as const,
      id: "a1",
      chat_id: "c1",
      approval_type: "tool_call" as const,
      entity_id: "e1",
      sequence_number: 1,
      created_at: now,
      status: "pending",
      title: "The agent asks you to connect Slack.\nReason: Post the report\n\nTechnical details\nOperation: propose_connection\nIntegration: slack",
    };
    const stale = () => queryClient.getQueryState(approvalServiceKeys.listApprovalsByChat({ chatId: "c1" }))?.isInvalidated;

    it("carries what to connect, so its card offers Connect", () => {
      applyApprovalUpdate("c1", {
        ...event,
        connection_proposal: { integration_id: "slack", integration_name: "Slack", scope: "org", org_id: "org-1", reason: "Post the report" },
      });
      expect(list("c1")?.[0].connectionProposal).toMatchObject({
        integrationId: "slack",
        integrationName: "Slack",
        scope: ConnectionProposalScope.ORG,
        orgId: "org-1",
        reason: "Post the report",
      });
      expect(stale()).toBe(false);
    });

    it("reads the list again when the event does not carry the proposal", () => {
      applyApprovalUpdate("c1", event);
      expect(stale()).toBe(true);
    });
  });

  it("a streamed secret request carries its card, so an owner or admin decides it there", () => {
    applyApprovalUpdate("c1", {
      update_type: "approval", id: "a1", chat_id: "c1", approval_type: "tool_call", entity_id: "e1", sequence_number: 1, created_at: now,
      title: "ATTIO_SECRET for crm-sync", status: "pending",
      secret_request: { request_id: "req-1", status: "SECRET_REQUEST_CARD_STATUS_PENDING", a_newer_field: 1 },
    });
    expect(list("c1")?.[0].secretRequest).toMatchObject({ requestId: "req-1", status: SecretRequestCardStatus.PENDING });
  });

  it("a streamed approval names the run and thread that raised it, and its resolution keeps them", () => {
    const base = { update_type: "approval" as const, id: "a1", chat_id: "c1", approval_type: "workflow_step" as const, entity_id: "e1", sequence_number: 1, created_at: now };
    applyApprovalUpdate("c1", { ...base, title: "Approve tool execution?", status: "pending", workflow_id: "wf-agent", thread_id: "th-agent" });
    applyApprovalUpdate("c1", { ...base, title: "", status: "approved" });
    expect(list("c1")?.[0]).toMatchObject({ workflowId: "wf-agent", threadId: "th-agent", status: ApprovalStatus.APPROVED });
  });

  it("patchApprovalsCache seeds an absent cache rather than dropping the event", () => {
    patchApprovalsCache("c1", (prev) => [...prev, create(ApprovalSchema, approval({ id: "a2" }))]);
    expect(list("c1")?.map((a) => a.id)).toEqual(["a2"]);
  });

  it("keeps separate chats' approval lists independent", () => {
    upsertApprovalInCache("c1", approval({ id: "a1", chatId: "c1" }));
    upsertApprovalInCache("c2", approval({ id: "b1", chatId: "c2" }));
    expect(list("c1")).toHaveLength(1);
    expect(list("c2")).toHaveLength(1);
  });
});

describe("approvalStatusFromFeed", () => {
  it("reads only \"pending\" as pending", () => {
    expect(approvalStatusFromFeed("pending")).toBe(ApprovalStatus.PENDING);
    expect(approvalStatusFromFeed("approved")).toBe(ApprovalStatus.APPROVED);
    expect(approvalStatusFromFeed("denied")).toBe(ApprovalStatus.DENIED);
    expect(approvalStatusFromFeed("expired")).toBe(ApprovalStatus.EXPIRED);
    // The run-end cleanup has always sent "cancelled"; it once read as pending.
    expect(approvalStatusFromFeed("cancelled")).toBe(ApprovalStatus.CANCELLED);
    expect(approvalStatusFromFeed("something-newer")).toBe(ApprovalStatus.CANCELLED);
    expect(approvalStatusFromFeed(undefined)).toBe(ApprovalStatus.CANCELLED);
  });
});
