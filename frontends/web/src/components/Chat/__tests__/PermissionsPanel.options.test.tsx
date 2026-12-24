import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import { applyApprovalUpdate, approvalsFromCache } from "@reliantlabs/sdk/react";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { ApprovalStatus, ApprovalType } from "../../../gen/reliant/v1/approval_pb";
import type { Approval, ApprovalOption } from "../../../gen/reliant/v1/approval_pb";

const mocks = vi.hoisted(() => ({
  pending: [] as Approval[],
  approve: vi.fn(),
  deny: vi.fn(),
  batchApprove: vi.fn(),
  batchDeny: vi.fn(),
}));

// What an approval would run is read from the server (ApprovalCalls.test.tsx).
vi.mock("../ApprovalCalls", () => ({ ApprovalCalls: ({ chatId, approval }: { chatId: string; approval: { id: string } }) => <p>{`calls of ${approval.id} in ${chatId}`}</p> }));

vi.mock("../../../store/chatStoreHooks", () => ({
  useActiveChatId: () => "chat-1",
}));

vi.mock("../../../hooks/approval-queries", () => ({
  usePendingApprovals: () => ({ data: { approvals: mocks.pending } }),
  useApproveToolRequest: (chatId: string) => ({ mutate: (req: unknown) => mocks.approve(chatId, req) }),
  useDenyToolRequest: (chatId: string) => ({ mutate: (req: unknown) => mocks.deny(chatId, req) }),
  useBatchApproveInChat: (chatId: string) => ({ mutate: (req: unknown) => mocks.batchApprove(chatId, req) }),
  useBatchDenyInChat: (chatId: string) => ({ mutate: (req: unknown) => mocks.batchDeny(chatId, req) }),
}));

import { PermissionsPanel } from "../PermissionsPanel";

const now = new Date().toISOString();

function option(value: string, label: string, denies = false): ApprovalOption {
  return { $typeName: "reliant.v1.ApprovalOption", value, label, denies };
}

function approval(id: string, title: string, extra: Partial<Approval> = {}): Approval {
  return {
    $typeName: "reliant.v1.Approval",
    id,
    chatId: "chat-1",
    entityId: `wf:${id}`,
    approvalType: ApprovalType.TOOL_CALL,
    title,
    status: ApprovalStatus.PENDING,
    createdAt: now,
    options: [],
    ...extra,
  } as Approval;
}

// Reliant's confirmation of an Attio write (§5.3 of the integration MCP design).
const confirm = approval("appr-attio", "Attio: Create record", {
  bodyMarkdown: "```json\n{\"name\": \"Acme\"}\n```",
  options: [option("ALLOW_ONCE", "Allow once"), option("DENY_ONCE", "Don't allow", true)],
});

// Google's elicitation, with its standing choices (§5.2).
const google = approval("appr-drive", "Google Drive: Share a file?", {
  bodyMarkdown: "Share **Q3 plan** with *finance@acme.com*?",
  options: [
    option("ALLOW_ONCE", "Allow once"),
    option("ALLOW_TOOL_ALWAYS", "Always allow this tool"),
    option("ALLOW_AUDIENCE_ALWAYS", "Always allow for this audience"),
    option("DENY_ONCE", "Don't allow", true),
  ],
});

// An approval from before options: no options, no body.
const old = approval("appr-old", "Deploy to production?", { approvalType: ApprovalType.WORKFLOW_STEP });

function renderPanel() {
  return render(
    <SurfaceProvider surface="desktop">
      <PermissionsPanel chatId="chat-1" />
    </SurfaceProvider>,
  );
}

describe("PermissionsPanel: approvals with options", () => {
  beforeEach(() => {
    for (const fn of [mocks.approve, mocks.deny, mocks.batchApprove, mocks.batchDeny]) fn.mockReset();
  });

  it("renders a creation event's question and choices from the SDK cache", () => {
    const cache = new QueryClient();
    applyApprovalUpdate(cache, "chat-1", {
      update_type: "approval",
      id: "appr-live",
      chat_id: "chat-1",
      entity_id: "wf:live",
      approval_type: "tool_call",
      title: "Share a file?",
      status: "pending",
      created_at: "2026-12-03T12:00:00Z",
      sequence_number: 1,
      body_markdown: "Share **Q3 plan**?",
      options: [
        { value: "ALLOW_ONCE", label: "Share once" },
        { value: "DENY_ONCE", label: "Keep private", denies: true },
      ],
    });
    mocks.pending = approvalsFromCache(cache, "chat-1");
    renderPanel();
    const card = within(screen.getByTestId("approval-appr-live"));
    expect(card.getByText("Q3 plan").tagName).toBe("STRONG");
    fireEvent.click(card.getByRole("button", { name: "Share once: Share a file?" }));
    expect(mocks.approve).toHaveBeenCalledWith("chat-1", { requestId: "appr-live", actionTaken: "ALLOW_ONCE" });
    fireEvent.click(card.getByRole("button", { name: "Keep private: Share a file?" }));
    expect(mocks.deny).toHaveBeenCalledWith("chat-1", { requestId: "appr-live", actionTaken: "DENY_ONCE" });
    cache.clear();
  });

  it("offers a two-option approval's choices and answers with the chosen value", () => {
    mocks.pending = [confirm];
    renderPanel();
    const card = within(screen.getByTestId("approval-appr-attio"));
    expect(card.queryByRole("button", { name: /^Approve:/ })).not.toBeInTheDocument();
    // Nothing more to allow, so no menu.
    expect(card.queryByRole("button", { name: /^More ways to allow/ })).not.toBeInTheDocument();
    // The body is rendered as markdown: the fenced block is code, not text with backticks.
    expect(card.getByTestId("approval-body").querySelector("code")?.textContent).toContain('"name": "Acme"');

    fireEvent.click(card.getByRole("button", { name: "Allow once: Attio: Create record" }));
    expect(mocks.approve).toHaveBeenCalledWith("chat-1", { requestId: "appr-attio", actionTaken: "ALLOW_ONCE" });
    fireEvent.click(card.getByRole("button", { name: "Don't allow: Attio: Create record" }));
    expect(mocks.deny).toHaveBeenCalledWith("chat-1", { requestId: "appr-attio", actionTaken: "DENY_ONCE" });
  });

  it("puts a four-option approval's standing choices in the primary button's menu", () => {
    mocks.pending = [google];
    renderPanel();
    const card = within(screen.getByTestId("approval-appr-drive"));
    expect(card.getByText("Q3 plan").tagName).toBe("STRONG");

    // The primary button is the first allow option, with the shortcut.
    const primary = card.getByRole("button", { name: "Allow once: Google Drive: Share a file?" });
    expect(primary.textContent).toMatch(/\+↵/);

    fireEvent.click(card.getByRole("button", { name: "More ways to allow: Google Drive: Share a file?" }));
    const items = screen.getAllByRole("menuitem").map((item) => item.textContent);
    expect(items).toEqual(["Always allow this tool", "Always allow for this audience"]);
    fireEvent.click(screen.getByRole("menuitem", { name: "Always allow this tool" }));
    expect(mocks.approve).toHaveBeenCalledWith("chat-1", { requestId: "appr-drive", actionTaken: "ALLOW_TOOL_ALWAYS" });

    fireEvent.click(card.getByRole("button", { name: "Don't allow: Google Drive: Share a file?" }));
    expect(mocks.deny).toHaveBeenCalledWith("chat-1", { requestId: "appr-drive", actionTaken: "DENY_ONCE" });
  });

  it("keeps an old approval with no options on plain Approve / Deny", () => {
    mocks.pending = [old];
    renderPanel();
    const card = within(screen.getByTestId("approval-appr-old"));
    expect(card.queryByTestId("approval-options")).not.toBeInTheDocument();
    expect(card.queryByTestId("approval-body")).not.toBeInTheDocument();
    fireEvent.click(card.getByRole("button", { name: "Approve: Deploy to production?" }));
    expect(mocks.approve).toHaveBeenCalledWith("chat-1", { requestId: "appr-old" });
    fireEvent.click(card.getByRole("button", { name: "Deny: Deploy to production?" }));
    expect(mocks.deny).toHaveBeenCalledWith("chat-1", { requestId: "appr-old" });
  });

  it("still offers a plain Deny, with no value, when the options cannot deny", () => {
    mocks.pending = [approval("appr-yes", "Run it?", { options: [option("YES", "Yes")] })];
    renderPanel();
    fireEvent.click(screen.getByRole("button", { name: "Deny: Run it?" }));
    expect(mocks.deny).toHaveBeenCalledWith("chat-1", { requestId: "appr-yes" });
  });

  it("approves all with the common allow option, and the rest with no value", () => {
    mocks.pending = [old, confirm, google];
    renderPanel();
    fireEvent.click(screen.getByRole("button", { name: /approve all 3/i }));
    expect(mocks.batchApprove).toHaveBeenCalledTimes(2);
    expect(mocks.batchApprove).toHaveBeenCalledWith("chat-1", { requestIds: ["appr-old"] });
    expect(mocks.batchApprove).toHaveBeenCalledWith("chat-1", {
      requestIds: ["appr-attio", "appr-drive"],
      actionTaken: "ALLOW_ONCE",
    });
  });

  it("asks per card when the approvals with options share no allow option", () => {
    const odd = approval("appr-odd", "Other: Run?", { options: [option("YES", "Yes"), option("NO", "No", true)] });
    mocks.pending = [old, google, odd];
    renderPanel();
    // Only the old approval is left for a batch, so there is none.
    expect(screen.queryByRole("button", { name: /approve all/i })).not.toBeInTheDocument();
    for (const id of ["appr-drive", "appr-odd"]) {
      expect(within(screen.getByTestId(`approval-${id}`)).getByText(/^Not in Approve all: its choices/)).toBeInTheDocument();
    }
  });
});
