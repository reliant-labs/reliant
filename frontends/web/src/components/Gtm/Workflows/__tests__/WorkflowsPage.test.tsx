// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Workflows over a mock transport: what each row says (what it does,
 * who it works for, when it runs, its last run, whose it is), the owner's
 * actions and a teammate's row without them, changing days or time, and
 * setting a template up for a campaign and for the whole organization.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { GtmCampaignSchema, GtmCampaignStatus } from "@/gen/reliant/v1/gtm_pb";
import { GtmWorkflowPurpose, GtmWorkflowRunState, GtmWorkflowSchema, GtmWorkflowTemplateSchema, GtmWorkflowTriggerKind } from "@/gen/reliant/v1/gtm_workflows_pb";
import { TriggerSchema, type UpdateTriggerRequest } from "@/gen/reliant/v1/trigger_pb";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { WorkflowsView } from "../WorkflowsPage";

const ME = "user-me";
vi.mock("@/lib/auth/use-auth", async (original) => ({ ...(await original<object>()), useAuthUserId: () => ME }));
vi.mock("@/components/Settings/cloud/orgUsage/useMemberNames", () => ({ useMemberNames: () => ({ names: new Map([["user-sam", "Sam Lee"]]), state: "complete" }) }));
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn(async () => {}) }));
vi.mock("@/hooks/project-queries", async (original) => ({ ...(await original<object>()), fetchProjects: async () => [{ id: "p1", name: "Site", no_checkout: true }] }));

const { SCHEDULE, INTEGRATION } = GtmWorkflowTriggerKind;
const drafter = create(GtmWorkflowSchema, {
  workflowId: "wf-1", workflowName: "weekly-drafter", workflowSlug: "weekly-drafter-slug", workflowOwnerId: ME, description: "Drafts the week's posts.", complete: true, enabled: true, activationCount: 1,
  campaigns: [{ campaignId: "cmp-1", campaignName: "Launch", purpose: GtmWorkflowPurpose.DRAFTER }, { campaignId: "cmp-2", campaignName: "Spring", purpose: GtmWorkflowPurpose.DRAFTER }],
  triggers: [{ triggerId: "trg-1", kind: SCHEDULE, enabled: true, schedule: { cron: ["0 8 * * 1"], timezone: "UTC" } }],
  lastFiredAt: timestampFromDate(new Date(2026, 11, 28, 8)), lastRunState: GtmWorkflowRunState.SUCCEEDED, lastRunChatId: "run-9",
});
const watcher = create(GtmWorkflowSchema, {
  workflowId: "wf-2", workflowName: "reply-watcher", workflowSlug: "reply-watcher", workflowOwnerId: ME, complete: true,
  triggers: [{ kind: INTEGRATION, integration: "gmail", events: ["message.received"] }],
});
const theirs = create(GtmWorkflowSchema, {
  workflowId: "wf-3", workflowName: "event-finder", workflowSlug: "event-finder", workflowOwnerId: "user-sam", complete: true, activationCount: 1,
  triggers: [{ kind: SCHEDULE, schedule: { cron: ["30 7 * * 2"], timezone: "owner", own: true } }],
  lastFiredAt: timestampFromDate(new Date(2026, 11, 29, 7)), lastRunState: GtmWorkflowRunState.FAILED,
});
const templates = [
  create(GtmWorkflowTemplateSchema, { key: "drafter", name: "Weekly drafter", purpose: GtmWorkflowPurpose.DRAFTER, descriptionMd: "Drafts posts.", available: true }),
  create(GtmWorkflowTemplateSchema, { key: "signal-watch", name: "Signal watch", purpose: GtmWorkflowPurpose.SIGNAL_WATCH, available: true, orgWide: true }),
  create(GtmWorkflowTemplateSchema, { key: "crm-sync", name: "CRM sync", purpose: GtmWorkflowPurpose.CRM_SYNC, available: false, missingTools: ["ack_gtm_crm_sync"] }),
];
const campaigns = [
  create(GtmCampaignSchema, { id: "cmp-1", name: "Launch", status: GtmCampaignStatus.ACTIVE }),
  create(GtmCampaignSchema, { id: "cmp-2", name: "Spring", status: GtmCampaignStatus.DRAFT }),
  create(GtmCampaignSchema, { id: "cmp-3", name: "Last year", status: GtmCampaignStatus.DONE }),
];
const trigger = create(TriggerSchema, {
  id: "trg-1", name: "weekly", workflow: "weekly-drafter-slug", projectId: "p1", enabled: true, workflowTrigger: "weekly",
  source: { case: "schedule", value: { cron: ["0 8 * * 1"], timezone: "UTC" } },
});

const reads = (over: Record<string, unknown> = {}) => ({
  "GtmService.ListGtmWorkflows": { response: { workflows: [drafter, watcher, theirs] } },
  "GtmService.ListWorkflowTemplates": { response: { templates } },
  "GtmService.ListCampaigns": { response: { campaigns } },
  "SettingsService.ListSettings": { response: { settings: [] } },
  "CatalogService.SearchCatalog": { response: { entries: [] } },
  "DaemonRegistryService.ListDaemons": { response: { daemons: [{ daemonId: "d1", status: DaemonStatus.ACTIVE }] } },
  "DaemonRegistryService.ListMachinePools": { response: { pools: [] } },
  "TriggerService.GetTrigger": { response: { trigger } },
  ...over,
});
const row = (name: string) => screen.findByRole("listitem", { name });
const prompt = () => useComposerHandoffStore.getState().pending?.text ?? "";

beforeEach(() => useComposerHandoffStore.setState({ pending: null }));
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("GTM › Workflows", () => {
  it("says what each workflow does, who for, when, how its last run went and whose it is", async () => {
    renderGtm(<WorkflowsView />, reads());
    const mine = await row("weekly-drafter");
    for (const text of ["Enabled", "Drafter", "Drafts the week's posts.", "Every Monday at 8:00 AM UTC", "Succeeded", "You"]) expect(within(mine).getByText(text)).toBeInTheDocument();
    expect(within(mine).getByRole("link", { name: "Launch" })).toHaveAttribute("href", "/gtm/campaigns/cmp-1?tab=workflows");
    expect(within(mine).getByRole("link", { name: "Spring" })).toBeInTheDocument();
    expect(within(mine).getByRole("link", { name: /Open run/ })).toHaveAttribute("href", "/workflows/runs/run-9");
    expect(within(mine).getByRole("link", { name: "Open in builder: weekly-drafter" })).toHaveAttribute("href", "/workflow/weekly-drafter-slug");
    expect(within(mine).queryByRole("link", { name: /Turn on/ })).not.toBeInTheDocument();

    const off = await row("reply-watcher");
    for (const text of ["Not enabled", "Whole organization", "Never", "gmail: message.received, once it is on"]) expect(within(off).getByText(text)).toBeInTheDocument();
    expect(within(off).getByRole("link", { name: "Turn on: reply-watcher" })).toHaveAttribute("href", "/workflows/library/reply-watcher");
    expect(within(off).queryByRole("button", { name: /Change days or time/ })).not.toBeInTheDocument();
  });

  it("shows a teammate's workflow with its schedule in their time zone, and no actions", async () => {
    renderGtm(<WorkflowsView />, reads());
    const other = await row("event-finder");
    for (const text of ["Paused", "Failed", "Sam Lee", "Every Tuesday at 7:30 AM in the owner's time zone"]) expect(within(other).getByText(text)).toBeInTheDocument();
    expect(within(other).queryByRole("link")).not.toBeInTheDocument();
    expect(within(other).queryByRole("button")).not.toBeInTheDocument();
  });

  it("changes the days or time, then reads the list again", async () => {
    const list = vi.fn(() => ({ workflows: [drafter] }));
    const update = vi.fn((req: UpdateTriggerRequest) => ({ trigger: { ...trigger, ownSchedule: req.trigger?.ownSchedule } }));
    renderGtm(<WorkflowsView />, reads({ "GtmService.ListGtmWorkflows": list, "TriggerService.UpdateTrigger": update }));
    fireEvent.click(await screen.findByRole("button", { name: "Change days or time: weekly-drafter" }));
    const dialog = await screen.findByRole("dialog", { name: /Change days or time/ });
    fireEvent.change(await within(dialog).findByLabelText("At"), { target: { value: "10:30" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save schedule" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(update.mock.calls[0]![0].trigger?.ownSchedule?.cron).toEqual(["30 10 * * 1"]);
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
  });

  it("sets up a campaign's template after asking which campaign", async () => {
    renderGtm(<WorkflowsView />, reads());
    fireEvent.click(await screen.findByRole("button", { name: "Set up: Weekly drafter" }));
    const dialog = await screen.findByRole("dialog", { name: /Set up Weekly drafter/ });
    const select = await within(dialog).findByLabelText("Campaign");
    expect(within(dialog).queryByRole("option", { name: "Last year" })).not.toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Open the chat" })).toBeDisabled();
    fireEvent.change(select, { target: { value: "cmp-2" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Open the chat" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalled());
    for (const part of ["campaign_id cmp-2", "key drafter", "link_gtm_workflow", "Never enable it"]) expect(prompt()).toContain(part);
  });

  it("reads past finished campaigns and waits for later pages before offering setup", async () => {
    let finishPage!: (value: { campaigns: typeof campaigns }) => void;
    const secondPage = new Promise<{ campaigns: typeof campaigns }>((resolve) => { finishPage = resolve; });
    const list = vi.fn((req: { orgId: string; pageSize: number; pageToken: string }) => req.pageToken ? secondPage : {
      campaigns: Array.from({ length: 200 }, (_, i) => create(GtmCampaignSchema, {
        id: `finished-${i}`, name: `Finished ${i}`, status: i % 2 ? GtmCampaignStatus.DONE : GtmCampaignStatus.ARCHIVED,
      })),
      nextPageToken: "older-campaigns",
    });
    renderGtm(<WorkflowsView />, reads({ "GtmService.ListCampaigns": list }));
    fireEvent.click(await screen.findByRole("button", { name: "Set up: Weekly drafter" }));
    const dialog = await screen.findByRole("dialog", { name: /Set up Weekly drafter/ });
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
    expect(list.mock.calls[1]![0]).toMatchObject({ orgId: TEST_ORG, pageSize: 200, pageToken: "older-campaigns" });
    expect(within(dialog).queryByText(/There is no campaign in progress/)).not.toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Open the chat" })).toBeDisabled();

    finishPage({ campaigns: [campaigns[0]!] });
    expect(await within(dialog).findByRole("option", { name: "Launch" })).toBeInTheDocument();
    expect(within(dialog).queryByRole("option", { name: /Finished/ })).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Open the chat" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalled());
    expect(prompt()).toContain("campaign_id cmp-1");
  });

  it("says the campaigns could not be read, not that there are none, when a later page fails", async () => {
    const list = vi.fn((req: { pageToken: string }) => {
      if (req.pageToken === "p2") throw new Error("down");
      return { campaigns: [campaigns[2]], nextPageToken: "p2" };
    });
    renderGtm(<WorkflowsView />, reads({ "GtmService.ListCampaigns": list }));
    fireEvent.click(await screen.findByRole("button", { name: "Set up: Weekly drafter" }));
    const dialog = await screen.findByRole("dialog", { name: /Set up Weekly drafter/ });
    expect(await within(dialog).findByText("Your campaigns could not be read.")).toBeInTheDocument();
    expect(within(dialog).queryByText(/There is no campaign in progress/)).not.toBeInTheDocument();
  });

  it("sets up an org-wide template at once, with no campaign", async () => {
    renderGtm(<WorkflowsView />, reads());
    fireEvent.click(await screen.findByRole("button", { name: "Set up: Signal watch" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalled());
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    for (const part of ["key signal-watch", "whole organization", "give it no campaign_id", "Never enable it"]) expect(prompt()).toContain(part);
    expect(prompt()).not.toContain("link_gtm_workflow");
  });

  it("lists a template that is not here yet without a set-up action", async () => {
    renderGtm(<WorkflowsView />, reads());
    expect(within(await row("CRM sync")).getByText("Coming soon: needs CRM sync")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Set up: CRM sync" })).not.toBeInTheDocument();
  });

  it("says so when there are none, when the list was cut, and when it could not be read", async () => {
    renderGtm(<WorkflowsView />, reads({ "GtmService.ListGtmWorkflows": { response: { workflows: [] } } }));
    expect(await screen.findByText("No workflows yet")).toBeInTheDocument();
    cleanup();
    renderGtm(<WorkflowsView />, reads({ "GtmService.ListGtmWorkflows": vi.fn((req: { orgId: string }) => ({ workflows: req.orgId === TEST_ORG ? [drafter] : [], truncated: true })) }));
    expect(await screen.findByText(/There are more workflows than fit here/)).toBeInTheDocument();
    cleanup();
    renderGtm(<WorkflowsView />, reads({ "GtmService.ListGtmWorkflows": { error: new Error("down") } }));
    expect(await screen.findByText("Your workflows could not be read.")).toBeInTheDocument();
  });
});
