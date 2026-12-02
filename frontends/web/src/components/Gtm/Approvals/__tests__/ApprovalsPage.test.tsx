// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Approvals over GtmService (a mock transport): the kill switch, the
 * rules list with its "Send drafts without item review" toggle, a new email
 * rule (kind, scope, formats, recipients, caps, account, toggle) and an edit
 * on the revision read, the suppression list, and the last 7 days of
 * auto-approvals naming the rule and the person who set it.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  GtmAutoActionKind,
  GtmAutoActionOutcome,
  GtmAutoActionSchema,
  GtmAutoRuleKind,
  GtmAutoRuleSchema,
  GtmCampaignSchema,
  GtmItemFormat,
  GtmItemSchema,
  GtmItemStatus,
  GtmSendAsSchema,
  GtmSuppressionSchema,
  type AddSuppressionRequest,
  type SetAutoSendCapsRequest,
  type CreateAutoRuleRequest,
  type ListAutoActionsRequest,
  type SetAutoRulesPausedRequest,
  type UpdateAutoRuleRequest,
} from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { ApprovalsView } from "../ApprovalsPage";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));

// The roster: the rule's creator by sign-in subject.
vi.mock("../usePersonNames", () => ({
  usePersonNames: () => (id: string) => ({ "user-ada": "Ada Lovelace", "user-bob": "Bob" })[id] ?? id,
}));

// The caller's Gmail accounts.
vi.mock("@/hooks/connection-queries", () => ({
  useConnections: () => ({
    data: [{ id: "conn-1", name: "Work", accountLabel: "ada@acme.test", senderId: "ada@acme.test" }],
  }),
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const sendRule = create(GtmAutoRuleSchema, {
  id: "rule-1",
  orgId: TEST_ORG,
  name: "Launch list",
  kind: GtmAutoRuleKind.EMAIL_SEND,
  enabled: true,
  allCampaigns: true,
  formats: [GtmItemFormat.EMAIL],
  allowedDomains: ["example.com"],
  hourlyCap: 5,
  dailyCap: 20,
  connectionId: "conn-1",
  senderAddress: "ada@acme.test",
  sendFromReview: true,
  createdBy: "user-bob",
  updatedBy: "user-ada",
  revision: 2,
});
const approveRule = create(GtmAutoRuleSchema, {
  id: "rule-2",
  orgId: TEST_ORG,
  name: "Social posts",
  kind: GtmAutoRuleKind.ITEM_APPROVE,
  enabled: false,
  allCampaigns: false,
  campaignIds: ["cmp-1"],
  formats: [GtmItemFormat.SHORT_POST],
  createdBy: "user-ada",
  updatedBy: "user-ada",
  revision: 1,
});

const action = create(GtmAutoActionSchema, {
  id: "act-1",
  ruleId: "rule-1",
  ruleRevision: 2,
  ruleName: "Launch list",
  approver: "user-ada",
  itemId: "item-1",
  action: GtmAutoActionKind.SEND,
  outcome: GtmAutoActionOutcome.SENT,
  sendFromReview: true,
  fromStatus: GtmItemStatus.REVIEW,
  createdAt: timestampFromMs(Date.UTC(2026, 10, 28, 9)),
});

function reads(overrides: Record<string, unknown> = {}) {
  return {
    "GtmService.GetApprovalSettings": { response: { paused: false, hourlyCap: 5, dailyCap: 20, rules: [sendRule, approveRule] } },
    "GtmService.ListCampaigns": { response: { campaigns: [create(GtmCampaignSchema, { id: "cmp-1", orgId: TEST_ORG, name: "Spring launch" })] } },
    "GtmService.ListSuppressions": { response: { suppressions: [create(GtmSuppressionSchema, { entry: "optout@example.com" })] } },
    "GtmService.ListAutoActions": { response: { actions: [action] } },
    "GtmService.GetItem": {
      response: {
        item: create(GtmItemSchema, { id: "item-1", orgId: TEST_ORG, title: "Launch week email", format: GtmItemFormat.EMAIL, status: GtmItemStatus.SENT, revision: 4 }),
      },
    },
    "GtmService.ListChannels": { response: { channels: [] } },
    "GtmService.ListAssets": { response: { assets: [] } },
    ...overrides,
  };
}

const at = { path: "/gtm/settings/approvals" };

describe("the rules", () => {
  it("lists every rule with its kind, scope, account, who last set it and the send-from-review toggle", async () => {
    renderGtm(<ApprovalsView />, reads(), at);
    const rules = await screen.findByTestId("gtm-approvals-rules");
    const send = (await within(rules).findByText("Launch list")).closest("tr")!;
    expect(within(send).getByText("Send emails")).toBeInTheDocument();
    expect(within(send).getByText(/@example\.com · at most 5\/hour, 20\/day · from ada@acme\.test/)).toBeInTheDocument();
    // The approver of record is whoever set the current revision, not the creator.
    expect(within(send).getByText("Ada Lovelace · rev 2")).toBeInTheDocument();
    expect(within(send).queryByText(/Bob/)).not.toBeInTheDocument();
    expect(within(rules).getByRole("columnheader", { name: "Send drafts without item review" })).toBeInTheDocument();
    // On, for the send rule; no toggle for an approve rule.
    expect(within(send).getAllByText("On")).toHaveLength(2);

    const approve = within(rules).getByText("Social posts").closest("tr")!;
    expect(within(approve).getByText("Approve items")).toBeInTheDocument();
    expect(within(approve).getByText("Off")).toBeInTheDocument();
    expect(await within(approve).findByText(/Spring launch/)).toBeInTheDocument();
  });

  it("pauses every rule with the kill switch", async () => {
    const paused = vi.fn((req: SetAutoRulesPausedRequest) => ({ paused: req.paused }));
    renderGtm(<ApprovalsView />, reads({ "GtmService.SetAutoRulesPaused": paused }), at);
    const box = await screen.findByTestId("gtm-approvals-kill-switch");
    const sw = within(box).getByRole("switch", { name: "Pause every auto-approve rule" });
    await waitFor(() => expect(sw).not.toBeDisabled());
    fireEvent.click(sw);
    await waitFor(() => expect(paused).toHaveBeenCalledTimes(1));
    expect(paused.mock.calls[0]![0]).toMatchObject({ orgId: TEST_ORG, paused: true });
    expect(within(box).getByText("A send already claimed may still go out.")).toBeInTheDocument();
  });

  it("sets the org's caps, counted across every rule", async () => {
    const capped = vi.fn((req: SetAutoSendCapsRequest) => ({ hourlyCap: req.hourlyCap, dailyCap: req.dailyCap }));
    renderGtm(<ApprovalsView />, reads({ "GtmService.SetAutoSendCaps": capped }), at);
    const box = await screen.findByTestId("gtm-approvals-caps");
    const save = within(box).getByRole("button", { name: "Save caps" });
    expect(save).toBeDisabled();
    fireEvent.change(within(box).getByRole("spinbutton", { name: "Per hour" }), { target: { value: "30" } });
    expect(save).toBeDisabled();
    expect(within(box).getByText(/per hour at most per day/)).toBeInTheDocument();
    fireEvent.change(within(box).getByRole("spinbutton", { name: "Per hour" }), { target: { value: "3" } });
    fireEvent.change(within(box).getByRole("spinbutton", { name: "Per day" }), { target: { value: "12" } });
    fireEvent.click(save);
    await waitFor(() => expect(capped).toHaveBeenCalledTimes(1));
    expect(capped.mock.calls[0]![0]).toMatchObject({ orgId: TEST_ORG, hourlyCap: 3, dailyCap: 12 });
  });

  it("creates an email rule: scope, formats, recipients, caps, the account and the toggle, off by default", async () => {
    const created = vi.fn((req: CreateAutoRuleRequest) => ({ rule: create(GtmAutoRuleSchema, { id: "rule-3", name: req.settings?.name }) }));
    renderGtm(<ApprovalsView />, reads({ "GtmService.CreateAutoRule": created }), at);
    fireEvent.click(await screen.findByRole("button", { name: "New rule" }));
    const form = await screen.findByTestId("gtm-rule-form");
    const add = screen.getByRole("button", { name: "Add rule" });
    expect(add).toBeDisabled();

    fireEvent.change(within(form).getByRole("textbox", { name: "Name" }), { target: { value: "Partners" } });
    // Specific campaigns, none chosen, by default: the person must choose.
    expect(within(form).getByRole("checkbox", { name: "Every campaign, and items in none" })).not.toBeChecked();
    expect(screen.getByText(/Needs .*a campaign \(or every campaign\)/)).toBeInTheDocument();
    fireEvent.click(await within(form).findByRole("checkbox", { name: "Spring launch" }));
    expect(screen.queryByText(/a campaign \(or every campaign\)/)).not.toBeInTheDocument();
    fireEvent.change(within(form).getByRole("textbox", { name: "Allowed domains" }), { target: { value: "Partner.test" } });
    fireEvent.change(within(form).getByRole("combobox", { name: "Sends from" }), { target: { value: "conn-1" } });
    const toggle = within(form).getByRole("switch", { name: "Send drafts without item review" });
    expect(toggle).toHaveAttribute("aria-checked", "false");
    fireEvent.click(toggle);
    expect(within(form).getByRole("switch", { name: "On" })).toHaveAttribute("aria-checked", "false");

    await waitFor(() => expect(add).not.toBeDisabled());
    fireEvent.click(add);
    await waitFor(() => expect(created).toHaveBeenCalledTimes(1));
    const req = created.mock.calls[0]![0];
    expect(req.kind).toBe(GtmAutoRuleKind.EMAIL_SEND);
    expect(req.settings).toMatchObject({
      name: "Partners",
      enabled: false,
      allCampaigns: false,
      campaignIds: ["cmp-1"],
      formats: [GtmItemFormat.EMAIL],
      allowAnyRecipient: false,
      allowedDomains: ["partner.test"],
      hourlyCap: 0,
      dailyCap: 0,
      connectionId: "conn-1",
      senderAddress: "ada@acme.test",
      sendFromReview: true,
      fromAddress: "",
    });
  });

  it("binds an email rule to a send-as alias, the primary address only by default, and lists it", async () => {
    const listSendAs = vi.fn(() => ({
      aliasesEnabled: true,
      addresses: [
        create(GtmSendAsSchema, { email: "ada@acme.test", isPrimary: true, verificationStatus: "accepted", sendable: true }),
        create(GtmSendAsSchema, { email: "news@acme.test", verificationStatus: "accepted", sendable: true }),
        create(GtmSendAsSchema, { email: "press@acme.test", verificationStatus: "pending", sendable: false }),
      ],
    }));
    const updated = vi.fn((req: UpdateAutoRuleRequest) => ({ rule: create(GtmAutoRuleSchema, { ...sendRule, fromAddress: req.settings?.fromAddress ?? "" }) }));
    renderGtm(<ApprovalsView />, reads({ "GtmService.ListGmailSendAs": listSendAs, "GtmService.UpdateAutoRule": updated }), at);
    fireEvent.click(await screen.findByRole("button", { name: "Edit Launch list" }));
    const form = await screen.findByTestId("gtm-rule-form");
    const picker = await within(form).findByRole("combobox", { name: "Sends as" });
    expect(picker).toHaveValue("");
    expect(await within(picker).findByRole("option", { name: "Primary address only (ada@acme.test)" })).toBeInTheDocument();
    expect(within(picker).getByRole("option", { name: "press@acme.test (pending verification)" })).toBeDisabled();
    expect(listSendAs).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, connectionId: "conn-1" }));
    fireEvent.change(picker, { target: { value: "news@acme.test" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(updated).toHaveBeenCalledTimes(1));
    expect(updated.mock.calls[0]![0]).toMatchObject({ settings: { connectionId: "conn-1", senderAddress: "ada@acme.test", fromAddress: "news@acme.test" } });
    cleanup();

    const aliased = create(GtmAutoRuleSchema, { ...sendRule, fromAddress: "news@acme.test" });
    const audited = create(GtmAutoActionSchema, { ...action, fromAddress: "news@acme.test" });
    renderGtm(
      <ApprovalsView />,
      reads({
        "GtmService.GetApprovalSettings": { response: { paused: false, hourlyCap: 5, dailyCap: 20, rules: [aliased] } },
        "GtmService.ListAutoActions": { response: { actions: [audited] } },
      }),
      at,
    );
    const rules = await screen.findByTestId("gtm-approvals-rules");
    expect(await within(rules).findByText(/from news@acme\.test via ada@acme\.test/)).toBeInTheDocument();
    expect(within(rules).queryByTestId("gtm-rule-paused-reason")).not.toBeInTheDocument();
    expect(await screen.findByText("(as news@acme.test)")).toBeInTheDocument();
  });

  it("has no Sends as picker on a rule while the server has aliases off", async () => {
    renderGtm(<ApprovalsView />, reads({ "GtmService.ListGmailSendAs": { response: { addresses: [], aliasesEnabled: false } } }), at);
    fireEvent.click(await screen.findByRole("button", { name: "Edit Launch list" }));
    const form = await screen.findByTestId("gtm-rule-form");
    expect(within(form).getByRole("combobox", { name: "Sends from" })).toBeInTheDocument();
    await waitFor(() => expect(within(form).queryByRole("combobox", { name: "Sends as" })).not.toBeInTheDocument());
  });

  it("says when and why the system paused a rule", async () => {
    const pausedAt = Date.UTC(2026, 10, 30, 12);
    const paused = create(GtmAutoRuleSchema, {
      ...sendRule,
      enabled: false,
      fromAddress: "news@acme.test",
      pausedReason: "Gmail sent item item-7 from ada@acme.test instead of the alias news@acme.test",
      pausedItemId: "item-7",
      pausedAt: timestampFromMs(pausedAt),
    });
    renderGtm(<ApprovalsView />, reads({ "GtmService.GetApprovalSettings": { response: { paused: false, hourlyCap: 5, dailyCap: 20, rules: [paused] } } }), at);
    const note = await screen.findByTestId("gtm-rule-paused-reason");
    expect(note).toHaveTextContent(`Paused by the system on ${new Date(pausedAt).toLocaleDateString()}`);
    expect(note).toHaveTextContent("Gmail sent item item-7 from ada@acme.test instead of the alias news@acme.test");
  });

  it("shows no pause reason on a rule that is on, even one a server left behind", async () => {
    const stale = create(GtmAutoRuleSchema, {
      ...sendRule,
      enabled: true,
      fromAddress: "news@acme.test",
      pausedReason: "Gmail sent item item-7 from ada@acme.test instead of the alias news@acme.test",
      pausedItemId: "item-7",
      pausedAt: timestampFromMs(Date.UTC(2026, 10, 30, 12)),
    });
    renderGtm(<ApprovalsView />, reads({ "GtmService.GetApprovalSettings": { response: { paused: false, hourlyCap: 5, dailyCap: 20, rules: [stale] } } }), at);
    const rules = await screen.findByTestId("gtm-approvals-rules");
    await within(rules).findByText("Launch list");
    expect(within(rules).queryByTestId("gtm-rule-paused-reason")).not.toBeInTheDocument();
  });

  it("edits a rule on the revision it read, its kind fixed", async () => {
    const updated = vi.fn((req: UpdateAutoRuleRequest) => ({ rule: create(GtmAutoRuleSchema, { ...sendRule, sendFromReview: req.settings?.sendFromReview ?? false }) }));
    renderGtm(<ApprovalsView />, reads({ "GtmService.UpdateAutoRule": updated }), at);
    fireEvent.click(await screen.findByRole("button", { name: "Edit Launch list" }));
    const form = await screen.findByTestId("gtm-rule-form");
    expect(within(form).getByRole("combobox", { name: "What it does" })).toBeDisabled();
    fireEvent.click(within(form).getByRole("switch", { name: "Send drafts without item review" }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(updated).toHaveBeenCalledTimes(1));
    expect(updated.mock.calls[0]![0]).toMatchObject({ orgId: TEST_ORG, id: "rule-1", expectedRevision: 2, settings: { sendFromReview: false, connectionId: "conn-1" } });
  });
});

describe("the suppression list", () => {
  it("lists, adds (lower-cased) and removes entries", async () => {
    const added = vi.fn((req: AddSuppressionRequest) => ({ suppression: create(GtmSuppressionSchema, { entry: req.entry }) }));
    const removed = vi.fn(() => ({}));
    renderGtm(<ApprovalsView />, reads({ "GtmService.AddSuppression": added, "GtmService.RemoveSuppression": removed }), at);
    const box = await screen.findByTestId("gtm-approvals-suppressions");
    expect(await within(box).findByText("optout@example.com")).toBeInTheDocument();
    fireEvent.change(within(box).getByRole("textbox", { name: "Address or domain to suppress" }), { target: { value: " Spam.Example " } });
    fireEvent.click(within(box).getByRole("button", { name: "Add" }));
    await waitFor(() => expect(added).toHaveBeenCalledTimes(1));
    expect(added.mock.calls[0]![0]).toMatchObject({ orgId: TEST_ORG, entry: "spam.example" });
    fireEvent.click(within(box).getByRole("button", { name: "Remove optout@example.com" }));
    await waitFor(() => expect(removed).toHaveBeenCalledTimes(1));
  });
});

describe("what the rules did", () => {
  it("shows the last 7 days, naming the rule and the person who set it, and opens the item", async () => {
    const listed = vi.fn((_req: ListAutoActionsRequest) => ({ actions: [action] }));
    renderGtm(<ApprovalsView />, reads({ "GtmService.ListAutoActions": listed }), at);
    const box = await screen.findByTestId("gtm-approvals-actions");
    expect(within(box).getByText("Auto-approved in the last 7 days")).toBeInTheDocument();
    expect(await within(box).findByText(/auto-approved under Launch list \(rev 2\) set by Ada Lovelace/)).toBeInTheDocument();
    expect(within(box).getByText("(sent from review)", { exact: false })).toBeInTheDocument();
    expect(within(box).getByText("Sent")).toBeInTheDocument();
    expect(listed.mock.calls[0]![0]).toMatchObject({ orgId: TEST_ORG, days: 7 });

    fireEvent.click(within(box).getByRole("button", { name: "Open item item-1" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(await screen.findAllByText("Launch week email")).not.toHaveLength(0);
  });
});
