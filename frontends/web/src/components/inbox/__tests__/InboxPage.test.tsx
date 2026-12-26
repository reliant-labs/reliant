// Copyright (c) 2025 Reliant Labs

/**
 * The Inbox (WORKFLOW_UI.md §8): every item kind renders its inline action and
 * the action calls the right RPC; items section by kind with the verb said
 * once; every row (and every section) can be dismissed, with Undo; the scope
 * follows the current project with an All projects switch; and the loading /
 * empty / error / truncated states.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  CleanupStorageOutcome,
  CleanupStorageResponseSchema,
  type HeldWorktreeSchema,
  InboxApprovalSchema,
  InboxCategory,
  InboxAutomationFailingSchema,
  InboxItemKind,
  InboxItemSchema,
  ListInboxResponseSchema,
  type InboxItem,
} from "@/gen/reliant/v1/inbox_pb";
import { TriggerHealthSchema, TriggerHealthStatus } from "@/gen/reliant/v1/trigger_pb";
import { ApprovalType } from "@/gen/reliant/v1/approval_pb";
import { useInboxScopeStore } from "@/hooks/inbox-queries";
import { publishShellScope, resetShellScopeForTests } from "@/lib/urlState/shellScopeStore";
import { useProjectStore } from "@/store/projectStore";
import { sectionInboxItems } from "../InboxPage";
import {
  approvalItem,
  failingItem,
  launchFailedItem,
  needsSetupItem,
  noOrgAccountItem,
  noticeItem,
  onPersonalAccountsItem,
  questionItem,
  renderInboxAt,
  runPausedItem,
  storageItem,
  taskItem,
  waitingItem,
} from "./inboxTestUtils";

it("places questions and alerts before automation failures and housekeeping", () => {
  const items = [
    { ...storageItem(), category: InboxCategory.HOUSEKEEPING },
    { ...failingItem(), category: InboxCategory.AUTOMATION },
    { ...needsSetupItem(), category: InboxCategory.ALERT },
    { ...questionItem(), category: InboxCategory.NEEDS_YOU },
  ];
  expect(sectionInboxItems(items).map(({ kind }) => kind)).toEqual([
    InboxItemKind.QUESTION,
    InboxItemKind.AUTOMATION_NEEDS_SETUP,
    InboxItemKind.AUTOMATION_FAILING,
    InboxItemKind.STORAGE,
  ]);
});

// What an approval would run is read from the server (Chat/__tests__/ApprovalCalls.test.tsx).
vi.mock("../../Chat/ApprovalCalls", () => ({
  WaitingCalls: ({ chatId, approvalId }: { chatId: string; approvalId: string }) => <p>{`calls of ${approvalId} in ${chatId}`}</p>,
}));

const mocks = vi.hoisted(() => ({
  listInbox: vi.fn(),
  cleanupStorage: vi.fn(),
  forgetStorageWorktree: vi.fn(),
  clearMachineCaches: vi.fn(),
  dismissInboxItem: vi.fn(),
  restoreInboxItem: vi.fn(),
  approve: vi.fn(),
  deny: vi.fn(),
  batchApprove: vi.fn(),
  batchDeny: vi.fn(),
  resolveQuestion: vi.fn(),
  resumeDaemon: vi.fn(),
  setEnabled: vi.fn(),
  deleteTrigger: vi.fn(),
  notify: vi.fn(),
}));

vi.mock("@/hooks/useOnboardingQueries", () => ({
  useDaemonList: () => ({ data: [], isPending: false, isError: false }),
  useResumeDaemon: (callbacks: { onError?: (error: unknown) => void } = {}) => ({
    mutate: (id: string) => {
      Promise.resolve(mocks.resumeDaemon(id)).catch((error) => callbacks.onError?.(error));
    },
    isPending: false,
    variables: undefined,
  }),
}));
vi.mock("@/hooks/trigger-queries", () => ({
  useSetTriggerEnabled: () => ({ mutate: mocks.setEnabled, isPending: false }),
  useDeleteTrigger: () => ({ mutate: mocks.deleteTrigger, isPending: false }),
  // A custom automation: its items link to its own page.
  useTriggerById: () => undefined,
}));
vi.mock("@/hooks/useGoToBilling", () => ({ useGoToBilling: () => vi.fn() }));
vi.mock("@/hooks/useTitleBarChrome", () => ({
  useTitleBarChrome: () => ({ isElectron: false, trafficLightPadding: "0", dragRegionStyle: {}, noDragRegionStyle: {} }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("@/lib/toast-manager", () => ({ toast: { notify: mocks.notify, error: vi.fn() } }));

import { InboxPage } from "../InboxPage";

function respond(
  items: InboxItem[],
  extra: { truncated?: boolean; otherProjectsCount?: number; otherProjectsBlockingCount?: number; housekeepingCount?: number; habitualCount?: number } = {},
) {
  mocks.listInbox.mockResolvedValue(
    create(ListInboxResponseSchema, {
      items,
      blockingCount: items.filter((i) => i.kind <= 3).length,
      hasInformational: items.some((i) => i.kind >= 4),
      truncated: extra.truncated ?? false,
      otherProjectsCount: extra.otherProjectsCount ?? 0,
      otherProjectsBlockingCount: extra.otherProjectsBlockingCount ?? 0,
      housekeepingCount: extra.housekeepingCount ?? 0,
      habitualCount: extra.habitualCount ?? 0,
    }),
  );
}

function selectProject(id: string | null, name = "reliant") {
  useProjectStore.setState({
    currentProject: id ? ({ id, name } as ReturnType<typeof useProjectStore.getState>["currentProject"]) : null,
  });
}

beforeEach(() => {
  for (const mock of Object.values(mocks)) mock.mockReset();
  mocks.approve.mockResolvedValue({ success: true, message: "" });
  mocks.deny.mockResolvedValue({ success: true, message: "" });
  mocks.batchApprove.mockResolvedValue({ success: true, message: "" });
  mocks.batchDeny.mockResolvedValue({ success: true, message: "" });
  mocks.resolveQuestion.mockResolvedValue({});
  setTransport(
    mockTransport({
      // The Inbox is on InboxService's generated hooks.
      "InboxService.ListInbox": (req) => mocks.listInbox(req),
      "InboxService.CleanupStorage": (req) => mocks.cleanupStorage(req),
      "InboxService.ForgetStorageWorktree": (req) => mocks.forgetStorageWorktree(req),
      "InboxService.DismissInboxItem": (req) => mocks.dismissInboxItem(req),
      "InboxService.RestoreInboxItem": (req) => mocks.restoreInboxItem(req),
      "ApprovalService.Approve": (req) => {
        const { requestId, actionTaken } = req as { requestId: string; actionTaken?: string };
        return mocks.approve(requestId, actionTaken);
      },
      "ApprovalService.Deny": (req) => {
        const { requestId, denialReason, actionTaken } = req as { requestId: string; denialReason?: string; actionTaken?: string };
        return mocks.deny(requestId, denialReason, actionTaken);
      },
      "ApprovalService.BatchApprove": (req) => mocks.batchApprove((req as { requestIds: string[] }).requestIds),
      "ApprovalService.BatchDeny": (req) => mocks.batchDeny((req as { requestIds: string[] }).requestIds),
      // Free-up-space goes through the generated DaemonRegistryService write.
      "DaemonRegistryService.ClearMachineCaches": (req) => mocks.clearMachineCaches(req),
      "QuestionService.ResolveQuestion": (req) => {
        const { questionId, action, responseData } = req as { questionId: string; action: string; responseData?: string };
        return mocks.resolveQuestion(questionId, action, responseData);
      },
    }),
  );
  mocks.dismissInboxItem.mockResolvedValue({});
  mocks.restoreInboxItem.mockResolvedValue({});
  mocks.resumeDaemon.mockResolvedValue({});
  useInboxScopeStore.setState({ scope: "all" });
  selectProject(null);
});

describe("InboxPage item kinds", () => {
  it("shows retained recovery actions and dismisses only the notice, without restoring or deleting refs", async () => {
    respond([create(InboxItemSchema, {
      itemId: "recovery:retained", kind: InboxItemKind.RECOVERY, projectId: "project-1",
      waitingSince: new Date().toISOString(),
      payload: { case: "recovery", value: {
        recoveryId: "retained", sourceWorktreeName: "Saved feature", phase: "held", checkoutCount: 2,
      } },
    })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-recovery:retained");
    expect(within(row).getByText("Saved feature")).toBeInTheDocument();
    await userEvent.click(within(row).getByRole("button", { name: "Recovery actions" }));
    expect(within(row).getByText(/Dismissing this notice does not delete/)).toBeInTheDocument();
    expect(within(row).getByText(/held, not confirmed complete/)).toBeInTheDocument();
    await userEvent.click(within(row).getByRole("button", { name: "Dismiss Saved feature" }));
    await waitFor(() => expect(mocks.dismissInboxItem).toHaveBeenCalled());
    expect(mocks.restoreInboxItem).not.toHaveBeenCalled();
  });

  it("an approval opens with its card, and Approve / Deny named after the run", async () => {
    respond([approvalItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:appr-1");
    expect(within(row).getByText("Deploy to production?")).toBeInTheDocument();
    expect(within(row).getByText("calls of appr-1 in chat-1")).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: /hide/i })).toHaveAttribute("aria-expanded", "true");

    await userEvent.click(within(row).getByRole("button", { name: "Approve Nightly triage" }));
    await waitFor(() => expect(mocks.approve).toHaveBeenCalledWith("appr-1", undefined));

    await userEvent.click(within(row).getByRole("button", { name: "Deny Nightly triage" }));
    await waitFor(() => expect(mocks.deny).toHaveBeenCalledWith("appr-1", undefined, undefined));
  });

  it("a question shows its prompt and opens the answer form on demand", async () => {
    respond([questionItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-question:q-1");
    expect(within(row).getByText("Which branch?")).toBeInTheDocument();
    expect(within(row).queryByRole("radio")).toBeNull();

    await userEvent.click(within(row).getByRole("button", { name: /Answer/ }));
    await userEvent.click(within(row).getByRole("radio", { name: /main/ }));
    await userEvent.click(within(row).getByRole("button", { name: /Submit/ }));
    await waitFor(() =>
      expect(mocks.resolveQuestion).toHaveBeenCalledWith(
        "q-1",
        "reply",
        JSON.stringify({ answers: [{ question: "Which branch?", selected: ["main"] }] }),
      ),
    );
  });

  it("a question's Markdown renders: one inline line in the row, block Markdown in the form, never raw HTML", async () => {
    const prompt = "Merge **PR 7**?\n\n- CI is `green`\n- one review\n\n<script>alert(1)</script>";
    const item = questionItem();
    if (item.payload.case !== "question") throw new Error("not a question");
    item.payload.value.prompt = prompt;
    item.payload.value.metadata = JSON.stringify({
      type: "ask_user",
      questions: [{ question: prompt, options: [{ label: "**main**", description: "" }] }],
    });
    respond([item]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-question:q-1");
    // The row's summary: bold and code, but one line with no list.
    expect(within(row).getByText("PR 7").tagName).toBe("STRONG");
    expect(within(row).getByText("green").tagName).toBe("CODE");
    expect(row.querySelector("ul, li")).toBeNull();
    // A tag is dropped, never an element; what it wrapped is plain text.
    expect(row.querySelector("script")).toBeNull();

    await userEvent.click(within(row).getByRole("button", { name: /Answer/ }));
    // The form's question text is block Markdown: the list is a list, and
    // the HTML block is dropped whole.
    const listItem = within(row).getByText("one review");
    expect(listItem.tagName).toBe("LI");
    const questionText = listItem.closest("div")!;
    expect(questionText).toHaveTextContent("Merge PR 7?");
    expect(questionText.textContent).not.toContain("alert(1)");
    expect(within(within(row).getByRole("radio", { name: /main/ })).getByText("main").tagName).toBe("STRONG");
    expect(row.querySelector("script")).toBeNull();
  });

  it("a to-do says so, and is marked done from its form", async () => {
    respond([taskItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-question:t-1");
    expect(within(row).getByLabelText("To-do")).toBeInTheDocument();
    expect(row).toHaveTextContent("To do, not blocking · Run gcloud auth login");

    await userEvent.click(within(row).getByRole("button", { name: /Update/ }));
    await userEvent.click(within(row).getByRole("button", { name: "Mark done" }));
    await waitFor(() =>
      expect(mocks.resolveQuestion).toHaveBeenCalledWith(
        "t-1",
        "reply",
        JSON.stringify({ answers: [{ question: "Run gcloud auth login", selected: ["Done"] }] }),
      ),
    );
  });

  it("a to-do is marked not done with a reason", async () => {
    respond([taskItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-question:t-1");

    await userEvent.click(within(row).getByRole("button", { name: /Update/ }));
    await userEvent.click(within(row).getByRole("button", { name: "Not done" }));
    await userEvent.type(within(row).getByLabelText("Why not? (optional)"), "No access");
    await userEvent.click(within(row).getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(mocks.resolveQuestion).toHaveBeenCalledWith(
        "t-1",
        "reply",
        JSON.stringify({ answers: [{ question: "Run gcloud auth login", selected: ["Not done"], freetext: "No access" }] }),
      ),
    );
  });

  it("waiting for machine offers Wake <machine>, which resumes that daemon", async () => {
    respond([waitingItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-waiting_for_machine:chat-1@1");
    await userEvent.click(within(row).getByRole("button", { name: "Wake MacBook" }));
    expect(mocks.resumeDaemon).toHaveBeenCalledWith("d-1");
  });

  it("a refused wake shows the shared resume copy", async () => {
    respond([waitingItem()]);
    mocks.resumeDaemon.mockRejectedValue(
      new ConnectError("compute budget exhausted", Code.ResourceExhausted, new Headers({ "x-forge-error-reason": "compute_budget_exhausted" })),
    );
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-waiting_for_machine:chat-1@1");
    await userEvent.click(within(row).getByRole("button", { name: "Wake MacBook" }));
    expect(await within(row).findByText(/used the compute included with your account/)).toBeInTheDocument();
  });

  it("a failing automation shows its streak and reason, and offers Open last run and Pause", async () => {
    respond([failingItem()]);
    const { router } = renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-automation_failing:evt-9");
    expect(within(row).getByText("3 in a row · tool error")).toBeInTheDocument();

    await userEvent.click(within(row).getByRole("button", { name: "Pause" }));
    expect(mocks.setEnabled).toHaveBeenCalledWith({ id: "trg-1", enabled: false }, expect.anything());

    await userEvent.click(within(row).getByRole("link", { name: "Open last run" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/workflows/runs/chat-last"));
  });

  it("a broken automation shows why and offers Remove and Pause, not a run to open", async () => {
    respond([
      failingItem({
        itemId: "automation_failing:broken:trg-1:abc",
        payload: {
          case: "automationFailing",
          value: create(InboxAutomationFailingSchema, {
            health: create(TriggerHealthSchema, {
              status: TriggerHealthStatus.BROKEN,
              lastFailureDetail: 'declared trigger "tick" of workflow "merge-steward": its workflow does not resolve',
            }),
            lastRunChatId: "chat-last",
          }),
        },
      }),
    ]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-automation_failing:broken:trg-1:abc");
    expect(within(row).getByText(/its workflow does not resolve/)).toBeInTheDocument();
    expect(within(row).queryByRole("link", { name: "Open last run" })).toBeNull();

    await userEvent.click(within(row).getByRole("button", { name: "Pause" }));
    expect(mocks.setEnabled).toHaveBeenCalledWith({ id: "trg-1", enabled: false }, expect.anything());

    await userEvent.click(within(row).getByRole("button", { name: "Remove" }));
    await userEvent.click(await screen.findByRole("button", { name: "Remove trigger" }));
    expect(mocks.deleteTrigger).toHaveBeenCalledWith({ id: "trg-1" }, expect.anything());
  });

  it("a failed launch shows the reason, a single failure no count, and opens the trigger", async () => {
    respond([launchFailedItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-automation_launch_failed:evt-5");
    expect(within(row).getByText("Machine was deleted")).toBeInTheDocument();
    expect(within(row).queryByText(/in a row/)).toBeNull();
    // Until the trigger is known, the link resolves through the automation redirect.
    expect(within(row).getByRole("link", { name: "Open trigger" })).toHaveAttribute("href", "/workflows/automations/trg-2");
  });

  it("an automation paused for want of an org account tells its owner to open it, and an admin to add an org account", async () => {
    respond([noOrgAccountItem(), noOrgAccountItem("u-mia", { itemId: "automation_no_org_account:trg-8@20261113T220000.000000", triggerId: "trg-8" })]);
    renderInboxAt(<InboxPage />);
    const mine = await screen.findByTestId("inbox-item-automation_no_org_account:trg-7@20261113T220000.000000");
    expect(within(mine).getByLabelText("Automation paused: no organization AI account")).toBeInTheDocument();
    expect(within(mine).getByText("Paused: no organization AI account can run your automation")).toBeInTheDocument();
    expect(within(mine).getByRole("link", { name: "Open trigger" })).toHaveAttribute("href", "/workflows/automations/trg-7");
    const theirs = screen.getByTestId("inbox-item-automation_no_org_account:trg-8@20261113T220000.000000");
    expect(within(theirs).getByRole("link", { name: "Add org account" })).toHaveAttribute("href", "/settings/org-ai-accounts");
    expect(screen.getByText("Automations paused: no organization AI account")).toBeInTheDocument();
  });

  it("automations still on personal accounts say how many and open the first to review", async () => {
    respond([onPersonalAccountsItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-automations_on_personal_accounts:acme@0011223344556677");
    expect(within(row).getAllByText("Automations on your own AI accounts").length).toBeGreaterThan(0);
    expect(within(row).getByText(/3 automations still run on your own AI accounts/)).toBeInTheDocument();
    expect(within(row).getByRole("link", { name: "Review" })).toHaveAttribute("href", "/workflows/automations/trg-1");
  });

  it("a notice names its sender, opens its Markdown body on Read, and drops raw HTML", async () => {
    respond([noticeItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-notice:n-1");
    expect(within(row).getByLabelText("Notice")).toBeInTheDocument();
    expect(within(row).getByRole("link", { name: "This week in GTM" })).toHaveAttribute("href", "/workflows/runs/chat-1");
    expect(within(row).getByText("from GTM founder reminders")).toBeInTheDocument();
    expect(screen.getByText("Notices")).toBeInTheDocument();
    expect(within(row).queryByTestId("inbox-notice-body")).not.toBeInTheDocument();

    await userEvent.click(within(row).getByRole("button", { name: "Read" }));
    const body = within(row).getByTestId("inbox-notice-body");
    expect(within(body).getByText("3").tagName).toBe("STRONG");
    expect(body.querySelector("script")).toBeNull();
    expect(body.textContent).not.toContain("alert(1)");
    const external = within(body).getByRole("link", { name: "Calendar" });
    expect(external).toHaveAttribute("target", "_blank");
    expect(external).toHaveAttribute("rel", expect.stringContaining("noopener"));
    expect(within(row).getByRole("link", { name: "Open" })).toHaveAttribute("href", "/gtm/calendar");
  });

  it("an automation that needs setup names what is missing and links to Finish setup on its workflow page", async () => {
    respond([needsSetupItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-automation_needs_setup:trg-4:repos");
    expect(within(row).getByLabelText("Automation needs setup")).toBeInTheDocument();
    expect(within(row).getByText("Repos is required")).toBeInTheDocument();
    expect(screen.getByText("Automations that need setup")).toBeInTheDocument();
    const link = within(row).getByRole("link", { name: "Finish setup" });
    expect(link).toHaveAttribute("href", "/workflows/library/builtin%3A%2F%2Fautopilot-pr-review?project=proj-1#automation-proj-1");
  });

  it("a paused automation run says what paused it and opens the run", async () => {
    respond([runPausedItem()]);
    const { router } = renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-automation_run_paused:chat-1@20261030T082500.000000");
    expect(within(row).getByLabelText("Automation run paused")).toBeInTheDocument();
    expect(within(row).getByText("Paused: machine e164d47d did not answer the gate command")).toBeInTheDocument();
    expect(screen.getByText(/Paused automation runs/)).toBeInTheDocument();
    await userEvent.click(within(row).getByRole("link", { name: "Open" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/workflows/runs/chat-1"));
  });

  // One turn's activation cards (activation_card.go's layout), raised together.
  const card = (what: string) =>
    [
      `Turn on ${what} for acme/shopfront: it will run on a schedule (0 3 * * *).`,
      "Approval needed: A new activation is new standing power.",
      `Repositories: acme/${what}`,
      "",
      "Technical details",
      "Operation: create_trigger_activation",
    ].join("\n");
  const batched = (id: string, title: string, batchId = "wf/call-1") =>
    approvalItem(
      {
        payload: {
          case: "approval",
          value: create(InboxApprovalSchema, { approvalId: id, approvalType: ApprovalType.TOOL_CALL, title, batchId }),
        },
      },
      id,
    );

  it("approvals a run asked for together are one row, decided at once or one by one", async () => {
    const solo = approvalItem({ chatId: "chat-2", chatTitle: "Other run" }, "solo");
    respond([batched("a-1", card("nightly")), solo, batched("a-2", card("weekly")), batched("a-3", card("hourly"))]);
    renderInboxAt(<InboxPage />);
    const batch = await screen.findByTestId("inbox-approval-batch-wf/call-1");
    expect(within(batch).getByText("3 approvals, asked together")).toBeInTheDocument();
    // Each keeps its own row, open on its card, named after it.
    const second = within(batch).getByTestId("inbox-item-approval:a-2");
    expect(within(second).getByText(/^Turn on weekly for acme\/shopfront/)).toBeInTheDocument();
    expect(within(second).getByText("acme/weekly")).toBeInTheDocument();
    expect(screen.getByTestId("inbox-item-approval:solo")).toBeInTheDocument();

    // One of them on its own.
    respond([batched("a-1", card("nightly")), solo, batched("a-3", card("hourly"))]);
    await userEvent.click(within(second).getByRole("button", { name: /^Deny Turn on weekly/ }));
    await waitFor(() => expect(mocks.deny).toHaveBeenCalledWith("a-2", undefined, undefined));
    await waitFor(() => expect(within(batch).queryByTestId("inbox-item-approval:a-2")).toBeNull());

    // The rest at once, after the confirmation shows what each grants.
    await userEvent.click(within(batch).getByRole("button", { name: "Approve all 2" }));
    expect(mocks.batchApprove).not.toHaveBeenCalled();
    const confirm = await screen.findByTestId("approval-batch-confirm");
    for (const what of ["nightly", "hourly"]) {
      const grant = within(within(confirm).getByTestId(`batch-grant-a-${what === "nightly" ? 1 : 3}`));
      expect(grant.getByText(new RegExp(`^Turn on ${what} for acme/shopfront`))).toBeInTheDocument();
      expect(grant.getByText(`acme/${what}`)).toBeInTheDocument();
    }
    respond([solo]);
    await userEvent.click(screen.getByRole("button", { name: "Approve 2" }));
    await waitFor(() => expect(mocks.batchApprove).toHaveBeenCalledWith(["a-1", "a-3"]));
    await waitFor(() => expect(screen.queryByTestId("inbox-approval-batch-wf/call-1")).toBeNull());
    expect(screen.getByTestId("inbox-item-approval:solo")).toBeInTheDocument();
  });

  it("an old-format activation approval in a batch is decided on its own, and says why", async () => {
    const legacy = "Approval: A new activation is new standing power.\nMachine: laptop (id d_1)\nOperation: enable_trigger";
    respond([batched("a-1", card("nightly")), batched("a-2", legacy), batched("a-3", "Run the migration?")]);
    renderInboxAt(<InboxPage />);
    const batch = await screen.findByTestId("inbox-approval-batch-wf/call-1");
    expect(within(batch).getByText(/3 approvals, asked together · 1 decided on its own/)).toBeInTheDocument();
    const old = within(batch).getByTestId("inbox-item-approval:a-2");
    expect(within(old).getByText(/^Not in Approve all: this request was raised before approval cards said/)).toBeInTheDocument();

    await userEvent.click(within(batch).getByRole("button", { name: "Approve all 2" }));
    const confirm = within(await screen.findByTestId("approval-batch-confirm"));
    expect(confirm.queryByTestId("batch-grant-a-2")).toBeNull();
    expect(confirm.getByText("Run the migration?")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Approve 2" }));
    await waitFor(() => expect(mocks.batchApprove).toHaveBeenCalledWith(["a-1", "a-3"]));
  });

  it("a routine batch is approved at once, without a confirmation", async () => {
    respond([batched("r-1", "Deploy?"), batched("r-2", "Migrate?")]);
    renderInboxAt(<InboxPage />);
    const batch = await screen.findByTestId("inbox-approval-batch-wf/call-1");
    await userEvent.click(within(batch).getByRole("button", { name: "Approve all 2" }));
    await waitFor(() => expect(mocks.batchApprove).toHaveBeenCalledWith(["r-1", "r-2"]));
    expect(screen.queryByTestId("approval-batch-confirm")).toBeNull();
  });

  it("a batch already decided elsewhere says so", async () => {
    respond([batched("x-1", "x-1", "b"), batched("x-2", "x-2", "b")]);
    mocks.batchDeny.mockRejectedValue(new ConnectError("approval already processed", Code.FailedPrecondition));
    renderInboxAt(<InboxPage />);
    const batch = await screen.findByTestId("inbox-approval-batch-b");
    await userEvent.click(within(batch).getByRole("button", { name: "Deny all 2" }));
    expect(await within(batch).findByText("Already handled")).toBeInTheDocument();
  });

  it("when the approvals it sent were already decided, an approval left out of the batch stays", async () => {
    const legacy = "Approval: A new activation is new standing power.\nOperation: enable_trigger";
    respond([batched("r-1", "Deploy?"), batched("r-2", "Migrate?"), batched("l-1", legacy)]);
    mocks.batchApprove.mockRejectedValue(new ConnectError("approval already processed", Code.FailedPrecondition));
    renderInboxAt(<InboxPage />);
    const batch = await screen.findByTestId("inbox-approval-batch-wf/call-1");
    await userEvent.click(within(batch).getByRole("button", { name: "Approve all 2" }));
    await waitFor(() => expect(mocks.batchApprove).toHaveBeenCalledWith(["r-1", "r-2"]));
    expect(await within(batch).findByText("Already handled")).toBeInTheDocument();
    // Only what was sent is handled: the old-format activation is still waiting.
    expect(within(batch).queryByTestId("inbox-item-approval:r-1")).toBeNull();
    expect(within(batch).getByTestId("inbox-item-approval:l-1")).toBeInTheDocument();
    respond([batched("l-1", legacy)]);
    await waitFor(() => expect(screen.getByTestId("inbox-item-approval:l-1")).toBeInTheDocument());
    await waitFor(() => expect(screen.queryByTestId("inbox-item-approval:r-1")).toBeNull(), { timeout: 4000 });
    expect(screen.getByTestId("inbox-item-approval:l-1")).toBeInTheDocument();
  });

  it("an approval already handled elsewhere says so instead of erroring", async () => {
    respond([approvalItem()]);
    mocks.approve.mockRejectedValue(new ConnectError("approval already processed", Code.FailedPrecondition));
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:appr-1");
    await userEvent.click(within(row).getByRole("button", { name: "Approve Nightly triage" }));
    expect(await within(row).findByText("Already handled")).toBeInTheDocument();
  });

  it("an approval that expired says what happened to it", async () => {
    respond([approvalItem()]);
    const message = "This request expired: No one answered before the request's time limit; nothing was approved.";
    mocks.approve.mockRejectedValue(
      new ConnectError(message, Code.FailedPrecondition, { "x-forge-error-reason": "approval_not_pending" }),
    );
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:appr-1");
    await userEvent.click(within(row).getByRole("button", { name: "Approve Nightly triage" }));
    expect(await within(row).findByText(message)).toBeInTheDocument();
  });
});

describe("InboxPage layout", () => {
  it("sections by kind in priority order and says the verb once, not per row", async () => {
    respond([
      approvalItem({}, "appr-1"),
      questionItem(),
      questionItem({ itemId: "question:q-2", chatId: "chat-2", runId: "wf-2", chatTitle: "Other run" }),
      launchFailedItem(),
    ]);
    renderInboxAt(<InboxPage />);
    const questions = await screen.findByTestId(`inbox-section-${InboxItemKind.QUESTION}`);
    expect(within(questions).getByRole("heading", { name: /Questions\s*2/ })).toBeInTheDocument();
    expect(within(questions).getAllByTestId(/^inbox-item-/)).toHaveLength(2);
    expect(screen.queryByText(/Answer a question in/)).toBeNull();

    const headings = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent);
    expect(headings).toEqual(["Approvals1", "Questions2", "Automations that could not start1"]);
  });

  it("heads the Questions section as to-dos when it holds them", async () => {
    respond([taskItem()]);
    renderInboxAt(<InboxPage />);
    const section = await screen.findByTestId(`inbox-section-${InboxItemKind.QUESTION}`);
    expect(within(section).getByRole("heading", { name: /^To-dos\s*1$/ })).toBeInTheDocument();
  });

  it("heads a section of questions and to-dos as both", async () => {
    respond([questionItem(), taskItem()]);
    renderInboxAt(<InboxPage />);
    const section = await screen.findByTestId(`inbox-section-${InboxItemKind.QUESTION}`);
    expect(within(section).getByRole("heading", { name: /^Questions and to-dos\s*2$/ })).toBeInTheDocument();
  });

  it("a row's name opens the run by its chat id", async () => {
    respond([waitingItem({ chatId: "chat-9", runId: "wf-root-9", itemId: "waiting_for_machine:chat-9@1" })]);
    const { router } = renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-waiting_for_machine:chat-9@1");
    await userEvent.click(within(row).getByRole("link", { name: "Nightly triage" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/workflows/runs/chat-9"));
  });

  it("a row is one dense line: compact age shown, the long form for assistive tech", async () => {
    respond([approvalItem({ waitingSince: new Date(Date.now() - 3 * 60 * 60_000).toISOString() })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:appr-1");
    const time = row.querySelector("time")!;
    expect(within(time).getByText("3h")).toHaveAttribute("aria-hidden", "true");
    expect(within(time).getByText("waiting for 3 hours")).toHaveClass("sr-only");
    // The answer form and other tall content are not rendered until asked for.
    expect(row.querySelectorAll("textarea, input")).toHaveLength(0);
  });

  it("shows and announces the same age: 41 hours is 1d and 1 day", async () => {
    respond([approvalItem({ waitingSince: new Date(Date.now() - 41 * 60 * 60_000).toISOString() })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:appr-1");
    const time = row.querySelector("time")!;
    expect(within(time).getByText("1d")).toHaveAttribute("aria-hidden", "true");
    expect(within(time).getByText("waiting for 1 day")).toHaveClass("sr-only");
  });

  it("an activation approval shows what it grants, Approve under it, and folds the technical lines", async () => {
    const title = [
      "Turn on PR review for acme/shopfront: it will run on each GitHub event it watches (pull_request.opened), and use GitHub as the Reliant GitHub app (a bot account).",
      "Approval needed: A new activation is new standing power.",
      "Repositories: acme/shopfront",
      "Acts as: the Reliant GitHub app (a bot account)",
      "",
      "Technical details",
      "Operation: create_trigger_activation",
    ].join("\n");
    respond([approvalItem({ payload: { case: "approval", value: create(InboxApprovalSchema, { approvalId: "appr-1", title }) } })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:appr-1");
    expect(within(row).getByText(/^Turn on PR review for acme\/shopfront/)).toBeInTheDocument();
    const repos = within(row).getByText("acme/shopfront");
    const approve = within(row).getByRole("button", { name: "Approve Nightly triage" });
    // Approve follows the details in reading order.
    expect(repos.compareDocumentPosition(approve) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(row).getByText("Technical details").closest("details")).not.toHaveAttribute("open");
    // Collapsing hides Approve with the card: it is never beside a cut-off line.
    await userEvent.click(within(row).getByRole("button", { name: /hide/i }));
    expect(within(row).queryByRole("button", { name: "Approve Nightly triage" })).toBeNull();
  });

  it("an automation item without a run links to the trigger", async () => {
    respond([launchFailedItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-automation_launch_failed:evt-5");
    expect(within(row).getByRole("link", { name: "Weekly report" })).toHaveAttribute(
      "href",
      "/workflows/automations/trg-2",
    );
  });
});

describe("InboxPage dismiss", () => {
  it("every kind can be dismissed; the row leaves at once and Undo restores it", async () => {
    respond([approvalItem(), launchFailedItem()]);
    renderInboxAt(<InboxPage />);
    const approval = await screen.findByTestId("inbox-item-approval:appr-1");
    expect(within(screen.getByTestId("inbox-item-automation_launch_failed:evt-5")).getByRole("button", { name: /Dismiss/ })).toBeInTheDocument();

    respond([launchFailedItem()]);
    await userEvent.click(within(approval).getByRole("button", { name: "Dismiss Nightly triage" }));
    expect(mocks.dismissInboxItem.mock.calls[0]![0]).toMatchObject({ itemIds: ["approval:appr-1"] });
    await waitFor(() => expect(screen.queryByTestId("inbox-item-approval:appr-1")).toBeNull());

    await waitFor(() => expect(mocks.notify).toHaveBeenCalled());
    const [message, options] = mocks.notify.mock.calls[0]!;
    expect(message).toBe("Dismissed “Nightly triage”");
    options.action.onClick();
    await waitFor(() =>
      expect(mocks.restoreInboxItem.mock.calls[0]![0]).toMatchObject({ itemIds: ["approval:appr-1"] }),
    );
  });

  it("Dismiss all hides a whole section in one call", async () => {
    respond([
      questionItem(),
      questionItem({ itemId: "question:q-2", chatId: "chat-2", runId: "wf-2", chatTitle: "Other run" }),
      approvalItem(),
    ]);
    renderInboxAt(<InboxPage />);
    const questions = await screen.findByTestId(`inbox-section-${InboxItemKind.QUESTION}`);
    respond([approvalItem()]);
    await userEvent.click(within(questions).getByRole("button", { name: "Dismiss all" }));
    expect(mocks.dismissInboxItem.mock.calls[0]![0]).toMatchObject({ itemIds: ["question:q-1", "question:q-2"] });
    await waitFor(() => expect(screen.queryByTestId(`inbox-section-${InboxItemKind.QUESTION}`)).toBeNull());
    // A section of one has nothing to "dismiss all" of.
    expect(
      within(screen.getByTestId(`inbox-section-${InboxItemKind.APPROVAL}`)).queryByRole("button", { name: "Dismiss all" }),
    ).toBeNull();
  });
});

describe("InboxPage scope", () => {
  afterEach(() => {
    resetShellScopeForTests();
    vi.unstubAllGlobals();
  });

  it("defaults to the current project, hides the project name, and switches to every project", async () => {
    useInboxScopeStore.setState({ scope: "project" });
    selectProject("proj-1", "reliant");
    respond([approvalItem()], { otherProjectsCount: 3 });
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:appr-1");
    expect(mocks.listInbox.mock.calls[0]![0]).toMatchObject({ projectId: "proj-1" });
    expect(within(row).queryByText("reliant")).toBeNull();
    expect(screen.getByRole("radio", { name: "reliant" })).toHaveAttribute("aria-checked", "true");

    respond([approvalItem()]);
    await userEvent.click(screen.getByRole("button", { name: "3 more in other projects" }));
    await waitFor(() => expect(mocks.listInbox.mock.calls.at(-1)![0].projectId).toBeUndefined());
    expect(screen.getByRole("radio", { name: "All projects" })).toHaveAttribute("aria-checked", "true");
    expect(await within(screen.getByTestId("inbox-item-approval:appr-1")).findByText("reliant")).toBeInTheDocument();
  });

  it("an empty project says what waits elsewhere", async () => {
    useInboxScopeStore.setState({ scope: "project" });
    selectProject("proj-1");
    respond([], { otherProjectsCount: 2 });
    renderInboxAt(<InboxPage />);
    expect(await screen.findByText("Nothing needs you in this project.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "2 waiting in other projects" })).toBeInTheDocument();
  });

  it("says why the badge counts more than the list, and links to every project", async () => {
    useInboxScopeStore.setState({ scope: "project" });
    selectProject("proj-1", "reliant");
    respond([approvalItem()], { otherProjectsCount: 3, otherProjectsBlockingCount: 2 });
    renderInboxAt(<InboxPage />);
    const note = await screen.findByTestId("inbox-blocking-elsewhere");
    expect(note).toHaveTextContent("3 waiting in other projects. 2 are holding up an agent, so the Inbox badge counts them too.");
    // One line about the other projects, not two.
    expect(screen.queryByRole("button", { name: "3 more in other projects" })).toBeNull();

    respond([approvalItem()]);
    await userEvent.click(within(note).getByRole("button", { name: "3 waiting in other projects" }));
    await waitFor(() => expect(mocks.listInbox.mock.calls.at(-1)![0].projectId).toBeUndefined());
    await waitFor(() => expect(screen.queryByTestId("inbox-blocking-elsewhere")).toBeNull());
  });

  it("an empty project still says an agent is held up elsewhere", async () => {
    useInboxScopeStore.setState({ scope: "project" });
    selectProject("proj-1");
    respond([], { otherProjectsCount: 1, otherProjectsBlockingCount: 1 });
    renderInboxAt(<InboxPage />);
    expect(await screen.findByText("Nothing needs you in this project.")).toBeInTheDocument();
    expect(screen.getByTestId("inbox-blocking-elsewhere")).toHaveTextContent(
      "1 waiting in other projects. 1 is holding up an agent, so the Inbox badge counts it too.",
    );
    expect(screen.getAllByRole("button", { name: "1 waiting in other projects" })).toHaveLength(1);
  });

  it("shows every project while the shell does, whatever was chosen last", async () => {
    useInboxScopeStore.setState({ scope: "project" });
    selectProject("proj-1", "reliant");
    publishShellScope({ scope: { mode: "all" }, focus: null });
    respond([approvalItem()]);
    renderInboxAt(<InboxPage />);
    await screen.findByTestId("inbox-item-approval:appr-1");
    expect(mocks.listInbox.mock.calls.every(([req]) => req.projectId === undefined)).toBe(true);
    expect(screen.getByRole("radio", { name: "All projects" })).toHaveAttribute("aria-checked", "true");
    // Following a link changes nothing the user chose.
    expect(useInboxScopeStore.getState().scope).toBe("project");
  });

  it("choosing the project while the shell shows every one moves the shell to it", async () => {
    selectProject("proj-1", "reliant");
    publishShellScope({ scope: { mode: "all" }, focus: null });
    const navigate = vi.fn();
    vi.stubGlobal("__RELIANT_ROUTER", { navigate, latestLocation: { pathname: "/inbox" } });
    respond([approvalItem()]);
    renderInboxAt(<InboxPage />);
    await userEvent.click(await screen.findByRole("radio", { name: "reliant" }));
    expect(navigate).toHaveBeenCalledTimes(1);
    expect(navigate.mock.calls[0]![0].search({ tour: "x" })).toMatchObject({ projects: "proj-1", tour: "x" });
    expect(useInboxScopeStore.getState().scope).toBe("project");
  });

  it("with no current project there is no toggle and every project is listed", async () => {
    useInboxScopeStore.setState({ scope: "project" });
    respond([approvalItem()]);
    renderInboxAt(<InboxPage />);
    await screen.findByTestId("inbox-item-approval:appr-1");
    expect(mocks.listInbox.mock.calls[0]![0].projectId).toBeUndefined();
    expect(screen.queryByRole("radiogroup")).toBeNull();
  });
});

describe("InboxPage states", () => {
  it("loading shows skeleton rows", async () => {
    mocks.listInbox.mockReturnValue(new Promise(() => {}));
    renderInboxAt(<InboxPage />);
    expect(await screen.findByLabelText("Loading inbox")).toBeInTheDocument();
  });

  it("empty is calm: no call to action", async () => {
    respond([]);
    renderInboxAt(<InboxPage />);
    expect(await screen.findByText("Nothing needs you.")).toBeInTheDocument();
    expect(screen.getByText("Approvals, questions and automation problems show up here.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Try again/ })).toBeNull();
  });

  it("error shows an alert with Try again", async () => {
    mocks.listInbox.mockRejectedValue(new Error("boom"));
    renderInboxAt(<InboxPage />);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("The inbox could not be loaded.")).toBeInTheDocument();
    expect(within(alert).getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });

  it("truncated says more are waiting", async () => {
    respond([approvalItem()], { truncated: true });
    renderInboxAt(<InboxPage />);
    expect(await screen.findByText(/more items are waiting/i)).toBeInTheDocument();
  });
});


describe("InboxPage storage item", () => {
  it("a machine near its process limit names the largest process trees by the agent that started each", async () => {
    respond([
      storageItem(
        { itemId: "storage:d-1:procs:1760000000000" },
        {
          diskLow: false,
          volumes: [],
          held: [],
          processes: {
            count: 5_400n,
            limit: 7_650n,
            refusingHeavy: true,
            top: [
              { chatId: "a32b6a3d-0000", chatTitle: "Release gate under 1h", command: "bash scripts/ci-gate.sh all", tasks: 4_950n, tracked: true },
              { chatId: "", command: "nohup /tmp/blitz/gate.sh 1631", tasks: 300n },
            ],
          },
        },
      ),
    ]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:procs:1760000000000");
    expect(within(row).getByText("MacBook processes")).toBeInTheDocument();
    expect(
      within(row).getByText(
        /5,400 of 7,650 processes \(71%\) · heavy background commands paused · Release gate under 1h: `bash scripts\/ci-gate\.sh all` 4,950 · untracked: `nohup \/tmp\/blitz\/gate\.sh 1631` 300/,
      ),
    ).toBeInTheDocument();
    // Nothing to free or clean up: the disk is fine.
    expect(within(row).queryByRole("button", { name: "Free up space" })).not.toBeInTheDocument();
  });

  it("names the volume that is full and what fills it, and what it kept, under its own heading", async () => {
    respond([storageItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    expect(screen.getByTestId(`inbox-section-${InboxItemKind.STORAGE}`)).toHaveTextContent(/^Storage1/);
    expect(within(row).getByText("MacBook storage")).toBeInTheDocument();
    // The full volume, not the home volume (124 GB free) the old item measured.
    expect(within(row).getByText(/build caches & docker: 38 GB of 40 GB used — Docker 21 GB · Build caches 15 GB/)).toBeInTheDocument();
    expect(within(row).queryByText(/124 GB/)).not.toBeInTheDocument();
    expect(within(row).getByText(/3 workspaces kept \(3\.3 GB\)/)).toBeInTheDocument();
    // None is held by the archive setting, so the setting is not named.
    expect(within(row).queryByText(/Keep everything/)).not.toBeInTheDocument();
  });

  it("names the Keep everything archive setting, what it holds and how to change it, when it is why workspaces are kept", async () => {
    respond([
      storageItem(
        {},
        {
          held: [
            { worktreeId: "wt-1", name: "fix", removable: true, reason: "dirty", sizeBytes: 1_000_000_000n },
            { worktreeId: "wt-2", name: "old-a", removable: true, reason: "kept", sizeBytes: 60_000_000_000n },
            { worktreeId: "wt-3", name: "old-b", removable: true, reason: "kept", sizeBytes: 44_000_000_000n },
          ],
        },
      ),
    ]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    expect(
      within(row).getByText(
        /3 workspaces kept \(105 GB\) · 2 only because your archive setting is "Keep everything" \(104 GB\): to free them, choose "Clean up automatically" in Settings → Workspaces → Cleanup settings/,
      ),
    ).toBeInTheDocument();
  });

  it("Free up space offers only the safe caches, explains what it leaves alone, and calls nothing until confirmed", async () => {
    respond([storageItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    await userEvent.click(within(row).getByRole("button", { name: "Free up space" }));

    const dialog = await screen.findByRole("dialog");
    const safe = within(dialog).getByRole("group", { name: "Safe to clear" });
    expect(within(safe).getByText("Go build cache")).toBeInTheDocument();
    expect(within(safe).getByText("Docker build cache")).toBeInTheDocument();
    expect(within(safe).getByText(/no build has used for 2 hours/)).toBeInTheDocument();
    const leftAlone = within(dialog).getByRole("list", { name: "Not cleared from here" });
    expect(within(leftAlone).getByText("Docker volumes")).toBeInTheDocument();
    expect(within(leftAlone).getByText(/can hold databases/)).toBeInTheDocument();
    expect(within(leftAlone).getByText("Go module cache")).toBeInTheDocument();
    expect(within(safe).queryByText("Docker volumes")).not.toBeInTheDocument();
    expect(mocks.clearMachineCaches).not.toHaveBeenCalled();

    // Untick the docker build cache: only what stays ticked is sent.
    await userEvent.click(within(safe).getAllByRole("checkbox")[1]);
    mocks.clearMachineCaches.mockResolvedValue({ started: ["go_build_cache"], skipped: [] });
    await userEvent.click(within(dialog).getByRole("button", { name: /Clear 1 cache \(about 6\.0 GB\)/ }));
    await waitFor(() => expect(mocks.clearMachineCaches).toHaveBeenCalledTimes(1));
    expect(mocks.clearMachineCaches.mock.calls[0][0]).toMatchObject({ daemonId: "d-1", kinds: ["go_build_cache"] });
  });

  it("sorts after the blocking kinds and does not count as blocking", async () => {
    respond([storageItem(), approvalItem()]);
    renderInboxAt(<InboxPage />);
    await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    const headings = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent ?? "");
    expect(headings.findIndex((t) => t.startsWith("Approvals"))).toBeGreaterThanOrEqual(0);
    expect(headings.findIndex((t) => t.startsWith("Approvals"))).toBeLessThan(
      headings.findIndex((t) => t.startsWith("Storage")),
    );
  });

  it("Clean up lists exactly what will be removed and calls nothing until confirmed", async () => {
    respond([storageItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    await userEvent.click(within(row).getByRole("button", { name: "Clean up" }));

    const dialog = await screen.findByRole("dialog");
    const list = within(dialog).getByRole("list", { name: "Workspaces to remove" });
    expect(within(list).getByText("fix-login")).toBeInTheDocument();
    expect(within(list).getByText("spike")).toBeInTheDocument();
    expect(within(list).getByText(/Uncommitted changes/)).toBeInTheDocument();
    expect(within(list).getByText(/Commits not pushed/)).toBeInTheDocument();
    expect(within(dialog).getByText(/frees about/i)).toHaveTextContent("3.2 GB");
    expect(within(dialog).getByText(/nothing is pushed and no branch is deleted/i)).toBeInTheDocument();
    // B2: a workspace holding data is listed, but under "remove manually", and
    // is not in the list of things that will be removed.
    expect(within(list).queryByText("taxes")).not.toBeInTheDocument();
    const manual = within(dialog).getByRole("list", { name: "Workspaces to remove manually" });
    expect(within(manual).getByText("taxes")).toBeInTheDocument();
    expect(within(manual).getByText(/Remove it manually/)).toBeInTheDocument();
    expect(within(dialog).getByText(/Ignored files that are only build output/i)).toBeInTheDocument();
    expect(mocks.cleanupStorage).not.toHaveBeenCalled();
  });

  it("Cancel makes no call", async () => {
    respond([storageItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    await userEvent.click(within(row).getByRole("button", { name: "Clean up" }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Cancel" }));
    expect(mocks.cleanupStorage).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("confirming starts the clean-up for exactly the removable workspaces, never the manual ones", async () => {
    mocks.cleanupStorage.mockResolvedValue(
      create(CleanupStorageResponseSchema, {
        results: [
          { worktreeId: "wt-1", outcome: CleanupStorageOutcome.ACCEPTED },
          { worktreeId: "wt-2", outcome: CleanupStorageOutcome.ACCEPTED },
        ],
      }),
    );
    respond([storageItem()]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    await userEvent.click(within(row).getByRole("button", { name: "Clean up" }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Remove 2 workspaces" }));

    await waitFor(() => expect(mocks.cleanupStorage).toHaveBeenCalledTimes(1));
    const request = mocks.cleanupStorage.mock.calls[0][0];
    expect(request.daemonId).toBe("d-1");
    expect(request.worktreeIds).toEqual(["wt-1", "wt-2"]);
    expect(request.worktreeIds).not.toContain("wt-3");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("while a clean-up runs, Clean up is disabled and says so", async () => {
    respond([storageItem({}, { held: [{ worktreeId: "wt-1", name: "fix", removable: true, cleaning: true, reason: "dirty", sizeBytes: 1n }] })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    expect(within(row).getByRole("button", { name: "Cleaning up…" })).toBeDisabled();
  });

  it("when nothing is removable, Clean up is disabled and explains why", async () => {
    respond([storageItem({}, { held: [{ worktreeId: "wt-3", name: "taxes", removable: false, reason: "data", sizeBytes: 1n }] })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    const button = within(row).getByRole("button", { name: "Clean up" });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("title", expect.stringMatching(/remove it manually/i));
  });

  it("an offline machine's Clean up is disabled", async () => {
    respond([storageItem({}, { online: false })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    expect(within(row).getByRole("button", { name: "Clean up" })).toBeDisabled();
    expect(within(row).getByText(/offline/)).toBeInTheDocument();
  });

  it("a disk-low item with nothing held has no Clean up action", async () => {
    respond([storageItem({}, { held: [] })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    expect(within(row).queryByRole("button", { name: "Clean up" })).not.toBeInTheDocument();
  });
});

// Archived workspaces whose machine was removed: no machine is on record, so
// nothing can clean them up, and once no connected machine has the folder
// they would sit here for good. Forget drops the record and deletes nothing.
describe("InboxPage workspaces with no machine", () => {
  const unowned = (held: MessageInitShape<typeof HeldWorktreeSchema>[], online = true) =>
    storageItem({ itemId: "storage::kept" }, { daemonId: "", daemonName: "", diskLow: false, volumes: [], online, held });
  const gone = {
    worktreeId: "wt-gone",
    name: "old-spike",
    projectName: "reliant",
    path: "/home/workspace/.reliant/worktrees/reliant/old-spike",
    reason: "no-machine-on-record",
    forgettable: true,
  };
  const unchecked = { ...gone, worktreeId: "wt-unchecked", name: "unchecked", forgettable: false };

  it("Forget lists what will be forgotten, says nothing is deleted, and forgets only those", async () => {
    mocks.forgetStorageWorktree.mockResolvedValue({});
    respond([unowned([gone, unchecked])]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage::kept");
    expect(within(row).getByText("Workspaces with no machine")).toBeInTheDocument();
    expect(within(row).queryByRole("button", { name: "Clean up" })).not.toBeInTheDocument();
    await userEvent.click(within(row).getByRole("button", { name: "Forget" }));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/Nothing is\s+deleted from any disk/)).toBeInTheDocument();
    const list = within(dialog).getByRole("list", { name: "Workspaces to forget" });
    expect(within(list).getByText("old-spike")).toBeInTheDocument();
    expect(within(list).queryByText("unchecked")).not.toBeInTheDocument();
    const notYet = within(dialog).getByRole("list", { name: "Workspaces that cannot be forgotten yet" });
    expect(within(notYet).getByText(/a connected machine has not been checked/)).toBeInTheDocument();
    expect(mocks.forgetStorageWorktree).not.toHaveBeenCalled();

    await userEvent.click(within(dialog).getByRole("button", { name: "Forget 1 workspace" }));
    await waitFor(() => expect(mocks.forgetStorageWorktree).toHaveBeenCalledTimes(1));
    expect(mocks.forgetStorageWorktree.mock.calls[0][0]).toMatchObject({ worktreeId: "wt-gone" });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("with no machine connected nothing can be checked, so Forget is disabled and says why", async () => {
    respond([unowned([unchecked], false)]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage::kept");
    const button = within(row).getByRole("button", { name: "Forget" });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("title", expect.stringMatching(/connect a machine/i));
    expect(within(row).getByText(/no machine connected to check/)).toBeInTheDocument();
    expect(within(row).queryByText(/offline/)).not.toBeInTheDocument();
  });
});

describe("InboxPage: what the filters kept out", () => {
  it("says quietly how many automations keep failing and how much housekeeping waits, with where each is", async () => {
    respond([approvalItem()], { habitualCount: 3, housekeepingCount: 2 });
    renderInboxAt(<InboxPage />);
    const habitual = await screen.findByTestId("inbox-habitual-note");
    expect(habitual).toHaveTextContent("3 automations keep failing — see Automations");
    expect(within(habitual).getByRole("link", { name: "Automations" })).toHaveAttribute("href", "/workflows/automations");
    const housekeeping = screen.getByTestId("inbox-housekeeping-note");
    expect(within(housekeeping).getByRole("link", { name: "2 housekeeping items on your sandboxes" })).toHaveAttribute(
      "href",
      "/settings/machines",
    );
    // Not an alert: nothing here is new.
    expect(screen.getByTestId("inbox-filtered-notes").closest("[role=alert]")).toBeNull();
  });

  it("speaks in the singular, and shows the notes on an empty Inbox too", async () => {
    respond([], { habitualCount: 1, housekeepingCount: 1 });
    renderInboxAt(<InboxPage />);
    expect(await screen.findByTestId("inbox-habitual-note")).toHaveTextContent("1 automation keeps failing");
    expect(screen.getByTestId("inbox-housekeeping-note")).toHaveTextContent("1 housekeeping item on your sandboxes");
    expect(screen.getByText(/Nothing needs you/)).toBeInTheDocument();
  });

  it("nothing kept out: no notes", async () => {
    respond([approvalItem()]);
    renderInboxAt(<InboxPage />);
    await screen.findByTestId("inbox-item-approval:appr-1");
    expect(screen.queryByTestId("inbox-filtered-notes")).toBeNull();
  });

  it("a housekeeping item the person chose to see renders as an Inbox row", async () => {
    respond([storageItem({ category: InboxCategory.HOUSEKEEPING })]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-storage:d-1:disk:1760000000000:critical");
    expect(within(row).getByRole("button", { name: /Clean up/ })).toBeInTheDocument();
  });
});
