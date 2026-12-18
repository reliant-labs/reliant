// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Memory: facts grouped by namespace then scope, with provenance,
 * status, expiry and confidence; each action calls the rpc it names; the
 * review queue resolves through ResolveReview; the switches update the
 * person's mode and, for an admin, the org's sharing setting.
 */

import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import {
  MemoryAuthorKind,
  MemoryMode,
  MemoryReviewAction,
  MemoryReviewKind,
  MemoryScope,
  MemorySchema,
  MemorySourceSchema,
  MemoryStatus,
  ReviseMemoryAction,
  type Memory,
} from "@/gen/reliant/v1/memory_pb";

const mocks = vi.hoisted(() => ({
  facts: [] as unknown[],
  nextOffset: 0,
  laterFacts: [] as unknown[],
  review: [] as unknown[],
  canEdit: true,
  listReq: vi.fn(),
  revise: vi.fn(),
  del: vi.fn(),
  forget: vi.fn(),
  resolve: vi.fn(),
  updateSettings: vi.fn(),
  updateOrg: vi.fn(),
}));

vi.mock("@/hooks/memories-service-hooks_gen", () => ({
  useListMemoryNamespaces: () => ({
    data: {
      namespaces: [
        { name: "general", displayName: "General", count: 3 },
        { name: "gtm", displayName: "GTM", count: 0 },
      ],
    },
  }),
  useListMemories: (req: { offset?: number }) => {
    mocks.listReq(req);
    return {
      data: { memories: req.offset ? mocks.laterFacts : mocks.facts, nextOffset: req.offset ? 0 : mocks.nextOffset },
      isLoading: false, isError: false,
    };
  },
  useListReviewCandidates: () => ({ data: { items: mocks.review }, isLoading: false }),
  useGetMemorySettings: () => ({ data: { settings: { mode: 1 /* MemoryMode.ON */ } }, isLoading: false }),
  useGetOrgMemorySettings: () => ({
    data: { settings: { orgId: "org-a", shareLearnedFacts: true, canEdit: mocks.canEdit } },
    isLoading: false,
    isError: false,
  }),
  useRevise: () => ({ mutate: mocks.revise, isPending: false }),
  useDeleteMemory: () => ({ mutate: mocks.del, isPending: false }),
  useForgetChatMemories: () => ({ mutate: mocks.forget, isPending: false }),
  useResolveReview: () => ({ mutate: mocks.resolve, isPending: false }),
  useUpdateMemorySettings: () => ({ mutate: mocks.updateSettings, isPending: false }),
  useUpdateOrgMemorySettings: () => ({ mutate: mocks.updateOrg, isPending: false }),
}));
vi.mock("@/hooks/useOrgs", () => ({
  useActiveOrg: () => ({ active: { id: "org-a", name: "Acme", slug: "acme", role: "admin" }, isLoading: false }),
}));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthUserId: () => "me" }));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));

import { MemorySettings } from "../MemorySettings";

function fact(over: MessageInitShape<typeof MemorySchema>): Memory {
  return create(MemorySchema, {
    id: "m",
    subject: "s",
    body: "b",
    status: MemoryStatus.ACTIVE,
    authorKind: MemoryAuthorKind.AGENT,
    confidence: 0.8,
    namespace: "general",
    ...over,
  });
}

describe("MemorySettings", () => {
  beforeEach(() => {
    mocks.canEdit = true;
    mocks.nextOffset = 0;
    mocks.laterFacts = [];
    mocks.review = [];
    for (const fn of [mocks.listReq, mocks.revise, mocks.del, mocks.forget, mocks.resolve, mocks.updateSettings, mocks.updateOrg]) fn.mockReset();
    mocks.facts = [
      fact({
        id: "u1",
        scope: MemoryScope.USER,
        subject: "Prefers terse replies",
        ownerUserId: "me",
        authorKind: MemoryAuthorKind.USER,
        confidence: 0.95,
        sources: [create(MemorySourceSchema, { kind: "chat", chatId: "chat-1" })],
      }),
      fact({
        id: "p1",
        scope: MemoryScope.PROJECT,
        subject: "Integration tests need tags",
        ownerUserId: "someone",
        expiresAt: timestampFromDate(new Date("2027-03-01T12:00:00Z")),
      }),
      fact({ id: "o1", scope: MemoryScope.ORG, subject: "Releases on Tuesday", status: MemoryStatus.CANDIDATE, ownerUserId: "someone" }),
    ];
  });

  it("groups the namespace's facts by scope, with provenance, status, expiry and confidence", () => {
    render(<MemorySettings />);
    expect(mocks.listReq).toHaveBeenCalledWith(expect.objectContaining({ namespaces: ["general"] }));
    expect(screen.getByRole("tab", { name: /General/ })).toBeInTheDocument();

    const personal = screen.getByTestId(`memory-scope-${MemoryScope.USER}`);
    expect(within(personal).getByText("About you")).toBeInTheDocument();
    expect(within(personal).getByText("Prefers terse replies")).toBeInTheDocument();
    expect(within(personal).getByText("Added by you")).toBeInTheDocument();
    expect(within(personal).getByText("95%")).toBeInTheDocument();
    expect(within(personal).getByText("never")).toBeInTheDocument();
    expect(within(personal).getByRole("link", { name: "Learned in a chat" })).toHaveAttribute("href", "/c/chat-1");

    const project = screen.getByTestId(`memory-scope-${MemoryScope.PROJECT}`);
    expect(within(project).getByText("Integration tests need tags")).toBeInTheDocument();
    expect(within(project).getByText("Active")).toBeInTheDocument();
    expect(within(project).getByText(/2027/)).toBeInTheDocument();
    expect(within(project).queryByRole("button", { name: "Delete" })).toBeNull();

    const org = screen.getByTestId(`memory-scope-${MemoryScope.ORG}`);
    expect(within(org).getByText("Awaiting approval")).toBeInTheDocument();
    expect(screen.queryByTestId(`memory-scope-${MemoryScope.REPO}`)).toBeNull();
  });

  it("switches namespace", () => {
    render(<MemorySettings />);
    fireEvent.click(screen.getByRole("tab", { name: /GTM/ }));
    expect(mocks.listReq).toHaveBeenLastCalledWith(expect.objectContaining({ namespaces: ["gtm"] }));
  });

  it("pages through the selected namespace and resets the page when switching namespaces", () => {
    mocks.nextOffset = 200;
    mocks.laterFacts = [fact({ id: "older", scope: MemoryScope.USER, ownerUserId: "me", subject: "An older fact" })];
    render(<MemorySettings />);
    fireEvent.click(screen.getByRole("tab", { name: /GTM/ }));
    fireEvent.click(screen.getByRole("button", { name: "Next facts" }));
    expect(mocks.listReq).toHaveBeenLastCalledWith({ namespaces: ["gtm"], limit: 200, offset: 200 });
    expect(screen.getByText("An older fact")).toBeInTheDocument();
    fireEvent.click(within(screen.getByTestId("memory-fact-older")).getByRole("button", { name: "Edit" }));
    expect(screen.getByLabelText("Fact")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next facts" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Previous facts" }));
    expect(mocks.listReq).toHaveBeenLastCalledWith({ namespaces: ["gtm"], limit: 200, offset: 0 });
    fireEvent.click(screen.getByRole("button", { name: "Next facts" }));
    fireEvent.click(screen.getByRole("tab", { name: /General/ }));
    expect(mocks.listReq).toHaveBeenLastCalledWith({ namespaces: ["general"], limit: 200, offset: 0 });
  });

  it("calls the right rpc for each action", () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    render(<MemorySettings />);
    const org = screen.getByTestId("memory-fact-o1");
    fireEvent.click(within(org).getByRole("button", { name: "Approve" }));
    expect(mocks.revise).toHaveBeenLastCalledWith({ id: "o1", action: ReviseMemoryAction.APPROVE });
    fireEvent.click(within(org).getByRole("button", { name: "Reject" }));
    expect(mocks.revise).toHaveBeenLastCalledWith({ id: "o1", action: ReviseMemoryAction.REJECT });

    const project = screen.getByTestId("memory-fact-p1");
    fireEvent.click(within(project).getByRole("button", { name: "Retire" }));
    expect(mocks.revise).toHaveBeenLastCalledWith({ id: "p1", action: ReviseMemoryAction.RETIRE });

    const mine = screen.getByTestId("memory-fact-u1");
    fireEvent.click(within(mine).getByRole("button", { name: "Delete" }));
    expect(mocks.del).toHaveBeenCalledWith({ id: "u1" });
    fireEvent.click(within(mine).getByRole("button", { name: "Forget everything from this chat" }));
    expect(mocks.forget).toHaveBeenCalledWith({ chatId: "chat-1" });

    fireEvent.click(within(mine).getByRole("button", { name: "Edit" }));
    fireEvent.change(within(mine).getByLabelText("Fact"), { target: { value: "Prefers very terse replies" } });
    fireEvent.click(within(mine).getByRole("button", { name: "Save" }));
    expect(mocks.revise).toHaveBeenLastCalledWith(
      { id: "u1", action: ReviseMemoryAction.SUPERSEDE, newSubject: "Prefers terse replies", newBody: "Prefers very terse replies" },
      expect.anything(),
    );
  });

  it("resolves review items through ResolveReview", () => {
    mocks.review = [
      {
        key: "memrev:proposal:o1",
        kind: MemoryReviewKind.PROPOSAL,
        facts: [fact({ id: "o1", subject: "Releases on Tuesday" })],
        detail: "",
        actions: [MemoryReviewAction.APPROVE, MemoryReviewAction.REJECT, MemoryReviewAction.EDIT],
      },
    ];
    render(<MemorySettings />);
    fireEvent.click(screen.getByRole("tab", { name: "Review queue" }));
    const row = screen.getByTestId("memory-review-memrev:proposal:o1");
    fireEvent.click(within(row).getByRole("button", { name: "Approve" }));
    expect(mocks.resolve).toHaveBeenCalledWith({ itemKey: "memrev:proposal:o1", action: MemoryReviewAction.APPROVE });
  });

  it("turns memory off and the org's sharing off", () => {
    render(<MemorySettings />);
    fireEvent.click(screen.getByRole("switch", { name: "Memory" }));
    expect(mocks.updateSettings).toHaveBeenCalledWith({ mode: MemoryMode.OFF });
    fireEvent.click(screen.getByRole("switch", { name: "Share learned project facts with the team" }));
    expect(mocks.updateOrg).toHaveBeenCalledWith({ orgId: "org-a", shareLearnedFacts: false });
  });

  it("shows a member the org switch but not the means to flip it", () => {
    mocks.canEdit = false;
    render(<MemorySettings />);
    expect(screen.getByRole("switch", { name: "Share learned project facts with the team" })).toBeDisabled();
    expect(screen.getByTestId("memory-org-share-note")).toHaveTextContent("Only an owner or admin of Acme can change this.");
  });
});
