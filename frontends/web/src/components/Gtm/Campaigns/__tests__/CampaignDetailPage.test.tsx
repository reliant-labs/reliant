// Copyright (c) 2026 Reliant Labs

/**
 * GTM › one campaign over GtmService (a mock transport): the header and a
 * person's moves; the Overview's goal, agent direction (who changed it, a
 * person's edit, the live note) and Steps (check, uncheck, skip, move, note,
 * add; a template only while there are no steps); the Workflows tab's list
 * (state, owner, last run, run and builder links for the owner only),
 * "Create a tailored workflow" (unavailable templates disabled, the prompt
 * sent to a new chat), the no-machine preflight, and unlink.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmCampaignSchema, GtmCampaignStatus, GtmStrategyCategory, GtmStrategySchema, GtmStrategyStatus, type UpdateCampaignRequest } from "@/gen/reliant/v1/gtm_pb";
import {
  GtmCampaignStepKind,
  GtmCampaignStepProgressSchema,
  GtmCampaignStepSchema,
  GtmCampaignStepStatus,
  GtmCampaignTemplateSchema,
  GtmCampaignTemplateStepSchema,
  type ReorderCampaignStepsRequest,
} from "@/gen/reliant/v1/gtm_steps_pb";
import { GtmCampaignWorkflowSchema, GtmWorkflowPurpose, GtmWorkflowRunState, GtmWorkflowTemplateSchema } from "@/gen/reliant/v1/gtm_workflows_pb";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { templateHint, WORKFLOW_CHAT_OPENED, workflowState } from "../../shared/workflows";
import { CampaignDetailView, campaignTabOf, directionChangedLabel } from "../CampaignDetailPage";
import { moveStep, progressLabel } from "../Steps";

const ME = "user-me";
const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn(), info: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));
vi.mock("@/lib/auth/use-auth", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/lib/auth/use-auth")>()), useAuthUserId: () => ME }));
const started = vi.hoisted(() => ({ calls: [] as unknown[] }));
vi.mock("../../../Forge/Observability/AskReliant/startAskReliantChat", () => ({
  startAskReliantChat: async (args: unknown) => {
    started.calls.push(args);
    return { worktreeId: "wt-1" };
  },
}));
vi.mock("@/store/projectStore", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/store/projectStore")>();
  return { ...actual, useProjectStore: Object.assign(() => null, { getState: () => ({ currentProject: { id: "p1", name: "site" } }) }) };
});
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn(async () => {}) }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  started.calls = [];
  useComposerHandoffStore.setState({ pending: null });
});

const day = (d: number) => timestampFromDate(new Date(2026, 10, 20 + d, 10));
const strategy = create(GtmStrategySchema, { id: "str-1", orgId: TEST_ORG, name: "Subscriber growth", status: GtmStrategyStatus.ACTIVE, category: GtmStrategyCategory.COMMUNITY_EVENTS, revision: 1 });
const live = create(GtmCampaignSchema, {
  id: "cmp-1", orgId: TEST_ORG, name: "Weekly Box launch", goal: "500 subscribers", status: GtmCampaignStatus.ACTIVE, strategyId: "str-1", revision: 3,
  directionMd: "Lead with the roast date.", directionUpdatedBy: "Ada", directionUpdatedByKind: GtmActorKind.PERSON, directionUpdatedAt: day(0),
});
const draft = create(GtmCampaignSchema, { ...live, status: GtmCampaignStatus.DRAFT, directionUpdatedBy: "Chat: planning", directionUpdatedByKind: GtmActorKind.AGENT });
const step = (i: number, status: GtmCampaignStepStatus, extra = {}) =>
  create(GtmCampaignStepSchema, { id: `s-${i}`, orgId: TEST_ORG, campaignId: "cmp-1", position: i, title: `Step ${i}`, kind: GtmCampaignStepKind.RESEARCH, status, revision: i + 1, ...extra });
const steps = [
  step(0, GtmCampaignStepStatus.DONE, { doneBy: "Ada", doneAt: day(-1) }),
  step(1, GtmCampaignStepStatus.DOING, { progress: create(GtmCampaignStepProgressSchema, { done: 12, total: 40, unit: "researched" }) }),
  step(2, GtmCampaignStepStatus.TODO),
];
const templates = [
  create(GtmCampaignTemplateSchema, { key: "blog-post", name: "Blog post", steps: [create(GtmCampaignTemplateStepSchema, { title: "Outline", kind: GtmCampaignStepKind.CUSTOM })] }),
  create(GtmCampaignTemplateSchema, { key: "outreach", name: "Outreach", steps: [create(GtmCampaignTemplateStepSchema, { title: "Find", kind: GtmCampaignStepKind.FIND })] }),
];
const mineWf = create(GtmCampaignWorkflowSchema, {
  id: "l-1", campaignId: "cmp-1", workflowId: "wf-1", workflowName: "prospect-finder", workflowSlug: "wb-prospect-finder", workflowOwnerId: ME, purpose: GtmWorkflowPurpose.PROSPECT_FINDER,
  complete: true, enabled: true, activationCount: 1, lastFiredAt: day(-1), lastRunState: GtmWorkflowRunState.SUCCEEDED, lastRunChatId: "run-9",
});
const teammateWf = create(GtmCampaignWorkflowSchema, {
  id: "l-2", campaignId: "cmp-1", workflowId: "wf-2", workflowName: "monday-drafter", workflowOwnerId: "user-sam", purpose: GtmWorkflowPurpose.DRAFTER,
  complete: true, enabled: false, activationCount: 1, lastFiredAt: day(-8), lastRunState: GtmWorkflowRunState.FAILED,
});
const wfTemplates = [
  create(GtmWorkflowTemplateSchema, { key: "prospect-finder", name: "Prospect finder", purpose: GtmWorkflowPurpose.PROSPECT_FINDER, available: true, needsMcp: true, needsMachine: true }),
  create(GtmWorkflowTemplateSchema, { key: "reply-watcher", name: "Reply watcher", purpose: GtmWorkflowPurpose.REPLY_WATCHER, available: false, missingTools: ["get_gtm_thread", "record_gtm_reply"] }),
  create(GtmWorkflowTemplateSchema, { key: "drafter", name: "Weekly drafter", purpose: GtmWorkflowPurpose.DRAFTER, available: true }),
];

const reads = (over: Record<string, unknown> = {}) => ({
  "GtmService.GetCampaign": { response: { campaign: live, coverage: [] } },
  "GtmService.ListStrategies": { response: { strategies: [strategy] } },
  "GtmService.ListChannels": { response: { channels: [] } },
  "GtmService.ListAngles": { response: { angles: [] } },
  "GtmService.GetCampaignDefaultAngle": { response: { campaignId: "cmp-1", revision: 0 } },
  "GtmService.ListCampaignSteps": { response: { steps } },
  "GtmService.ListCampaignTemplates": { response: { templates } },
  "GtmService.ListCampaignWorkflows": { response: { workflows: [mineWf, teammateWf] } },
  "GtmService.ListWorkflowTemplates": { response: { templates: wfTemplates } },
  "DaemonRegistryService.ListDaemons": { response: { daemons: [{ daemonId: "d1", status: DaemonStatus.ACTIVE }] } },
  "DaemonRegistryService.ListMachinePools": { response: { pools: [] } },
  ...over,
});
const at = (tab?: string) => ({ path: `/gtm/campaigns/cmp-1${tab ? `?tab=${tab}` : ""}`, routePath: "/gtm/campaigns/$campaignId" });

describe("the campaign page's model", () => {
  it("reads the tab, who last changed the direction, and a step's counter", () => {
    expect(campaignTabOf("workflows")).toBe("workflows");
    expect(campaignTabOf("prospects")).toBe("prospects");
    expect(campaignTabOf("nope")).toBe("overview");
    expect(directionChangedLabel(live)).toMatch(/^Last changed by Ada, /);
    expect(directionChangedLabel(draft)).toMatch(/^Last changed by an agent \(Chat: planning\), /);
    expect(directionChangedLabel(create(GtmCampaignSchema, {}))).toBe("");
    expect(progressLabel(steps[1]!)).toBe("12/40 researched");
    expect(progressLabel(steps[2]!)).toBe("");
    // total 0 is a running count with no denominator (a DRAFT step), shown even at none yet.
    expect(progressLabel({ progress: create(GtmCampaignStepProgressSchema, { done: 5, total: 0, unit: "drafted" }) })).toBe("5 drafted");
    expect(progressLabel({ progress: create(GtmCampaignStepProgressSchema, { done: 0, total: 0, unit: "drafted" }) })).toBe("0 drafted");
    expect(moveStep(["a", "b", "c"], 0, 1)).toEqual(["b", "a", "c"]);
    expect(moveStep(["a", "b"], 0, -1)).toEqual(["a", "b"]);
  });

  it("names a workflow's state and a template's hint", () => {
    expect(workflowState(mineWf).label).toBe("Enabled");
    expect(workflowState(teammateWf).label).toBe("Paused");
    expect(workflowState({ ...teammateWf, activationCount: 0, complete: false }).label).toBe("Draft");
    expect(workflowState({ ...teammateWf, workflowMissing: true }).label).toBe("Missing");
    // What the missing tools bring, in words, never their names.
    expect(templateHint(wfTemplates[1]!)).toBe("Coming soon: needs reply tracking");
    expect(templateHint({ ...wfTemplates[1]!, missingTools: ["list_gtm_follow_ups", "get_gtm_thread", "list_gtm_crm_outbox"] })).toBe("Coming soon: needs follow-ups and reply tracking and more");
    expect(templateHint({ ...wfTemplates[1]!, missingTools: ["some_future_tool"] })).toBe("Coming soon");
    expect(templateHint({ ...wfTemplates[1]!, missingTools: [] })).toBe("Coming soon");
    expect(templateHint(wfTemplates[0]!)).toBe("Machine, MCP");
    expect(templateHint(wfTemplates[2]!)).toBe("No machine");
  });
});

describe("CampaignDetailView: header and Overview", () => {
  it("shows the name, status, strategy, goal and direction, with the live note", async () => {
    renderGtm(<CampaignDetailView />, reads(), at());
    expect(await screen.findByRole("heading", { name: "Weekly Box launch" })).toBeInTheDocument();
    expect(await screen.findByTestId("gtm-campaign-strategy")).toHaveAttribute("href", "/gtm/strategy?strategy=str-1");
    expect(screen.getByTestId("gtm-campaign-goal")).toHaveTextContent("500 subscribers");
    expect(screen.getByTestId("gtm-campaign-direction")).toHaveTextContent("Lead with the roast date.");
    expect(screen.getByTestId("gtm-direction-changed")).toHaveTextContent(/^Last changed by Ada, /);
    expect(screen.getByTestId("gtm-direction-live-note")).toHaveTextContent("agents can only propose a change");
    expect(screen.queryByRole("button", { name: "Activate" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Mark done" })).toBeInTheDocument();
  });

  it("activates a draft on the revision on screen, with no live note", async () => {
    const update = vi.fn(() => ({ campaign: { ...draft, status: GtmCampaignStatus.ACTIVE } }));
    renderGtm(<CampaignDetailView />, reads({ "GtmService.GetCampaign": { response: { campaign: draft, coverage: [] } }, "GtmService.UpdateCampaign": update }), at());
    fireEvent.click(await screen.findByRole("button", { name: "Activate" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "cmp-1", expectedRevision: 3, status: GtmCampaignStatus.ACTIVE })));
    expect(screen.queryByTestId("gtm-direction-live-note")).not.toBeInTheDocument();
  });

  it("lets a person edit the direction, sending only it", async () => {
    const update = vi.fn(() => ({ campaign: live }));
    renderGtm(<CampaignDetailView />, reads({ "GtmService.UpdateCampaign": update }), at());
    const direction = (await screen.findByTestId("gtm-campaign-direction")).closest("div")!.parentElement!;
    fireEvent.click(within(direction).getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Agent direction"), { target: { value: "Offices first." } });
    fireEvent.click(screen.getByRole("button", { name: "Save direction" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    const req = (update.mock.calls[0] as unknown[])[0] as UpdateCampaignRequest;
    expect(req).toEqual(expect.objectContaining({ id: "cmp-1", expectedRevision: 3, directionMd: "Offices first." }));
    expect(req.status).toBeUndefined();
    expect(req.name).toBeUndefined();
  });

  it("keeps what the person typed when the campaign moves to a new revision, and clears it only on Cancel or a save", async () => {
    let current = live;
    const update = vi.fn((req: UpdateCampaignRequest) => {
      current = create(GtmCampaignSchema, { ...current, directionMd: req.directionMd ?? current.directionMd, revision: current.revision + 1 });
      return { campaign: current };
    });
    const { queryClient } = renderGtm(<CampaignDetailView />, reads({ "GtmService.GetCampaign": () => ({ campaign: current, coverage: [] }), "GtmService.UpdateCampaign": update }), at());
    const direction = (await screen.findByTestId("gtm-campaign-direction")).closest("div")!.parentElement!;
    fireEvent.click(within(direction).getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Agent direction"), { target: { value: "Offices first." } });

    // Someone marks it done meanwhile (a new revision, the direction untouched): the draft stays, with no warning.
    current = create(GtmCampaignSchema, { ...current, status: GtmCampaignStatus.DONE, revision: 4 });
    await queryClient.invalidateQueries();
    expect(await screen.findByText(/This campaign is done, so agents/)).toBeInTheDocument();
    expect(screen.getByLabelText("Agent direction")).toHaveValue("Offices first.");
    expect(screen.queryByTestId("gtm-direction-moved")).not.toBeInTheDocument();

    // The direction itself changes under the draft: still kept, and the card says what it reads now.
    current = create(GtmCampaignSchema, { ...current, directionMd: "Cafés first.", revision: 5 });
    await queryClient.invalidateQueries();
    expect(await screen.findByTestId("gtm-direction-moved")).toHaveTextContent("Cafés first.");
    expect(screen.getByLabelText("Agent direction")).toHaveValue("Offices first.");

    // Cancel drops the draft; the next edit starts from the current direction.
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(within(direction).getByRole("button", { name: "Edit" }));
    expect(screen.getByLabelText("Agent direction")).toHaveValue("Cafés first.");
    expect(screen.queryByTestId("gtm-direction-moved")).not.toBeInTheDocument();

    // A save goes on the revision now on screen, and closes the editor.
    fireEvent.change(screen.getByLabelText("Agent direction"), { target: { value: "Offices first." } });
    fireEvent.click(screen.getByRole("button", { name: "Save direction" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "cmp-1", expectedRevision: 5, directionMd: "Offices first." })));
    await waitFor(() => expect(screen.queryByLabelText("Agent direction")).not.toBeInTheDocument());
  });

  it.each([
    [GtmCampaignStatus.ACTIVE, "This campaign is live"],
    [GtmCampaignStatus.DONE, "This campaign is done"],
    [GtmCampaignStatus.ARCHIVED, "This campaign is archived"],
  ])("names the campaign's status in the direction note (%s)", async (status, words) => {
    renderGtm(<CampaignDetailView />, reads({ "GtmService.GetCampaign": { response: { campaign: create(GtmCampaignSchema, { ...live, status }), coverage: [] } } }), at());
    expect(await screen.findByTestId("gtm-direction-live-note")).toHaveTextContent(`${words}, so agents can only propose a change`);
  });

  it("says when the campaign is not there", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    renderGtm(<CampaignDetailView />, reads({ "GtmService.GetCampaign": { error: new ConnectError("no", Code.NotFound) } }), at());
    expect(await screen.findByText("Campaign not found")).toBeInTheDocument();
  });
});

describe("Steps", () => {
  it("lists the steps with their counters and who did them", async () => {
    renderGtm(<CampaignDetailView />, reads(), at());
    const panel = await screen.findByTestId("gtm-campaign-steps");
    expect(await within(panel).findAllByTestId("gtm-step")).toHaveLength(3);
    expect(within(panel).getByTestId("gtm-steps-count")).toHaveTextContent("1 of 3 done");
    expect(within(panel).getByTestId("gtm-step-progress")).toHaveTextContent("12/40 researched");
    expect(within(panel).getByTestId("gtm-step-done-by")).toHaveTextContent(/^Done by Ada/);
    // A list with steps offers no template: one never lands on top of a person's list.
    expect(within(panel).queryByTestId("gtm-steps-template")).not.toBeInTheDocument();
  });

  it("checks a step done, unchecks one, and skips one, each on its revision", async () => {
    const update = vi.fn(() => ({ step: steps[0] }));
    renderGtm(<CampaignDetailView />, reads({ "GtmService.UpdateCampaignStep": update }), at());
    const panel = await screen.findByTestId("gtm-campaign-steps");
    fireEvent.click(await within(panel).findByRole("checkbox", { name: "Done: Step 2" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "s-2", expectedRevision: 3, status: GtmCampaignStepStatus.DONE })));
    fireEvent.click(within(panel).getByRole("checkbox", { name: "Done: Step 0" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "s-0", expectedRevision: 1, status: GtmCampaignStepStatus.TODO })));
    fireEvent.click(within(panel).getByRole("button", { name: "Skip: Step 1" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "s-1", status: GtmCampaignStepStatus.SKIPPED })));
  });

  it("moves a step, sending every step in the new order with its revision", async () => {
    const reorder = vi.fn(() => ({ steps }));
    renderGtm(<CampaignDetailView />, reads({ "GtmService.ReorderCampaignSteps": reorder }), at());
    const panel = await screen.findByTestId("gtm-campaign-steps");
    expect(await within(panel).findByRole("button", { name: "Move up: Step 0" })).toBeDisabled();
    fireEvent.click(within(panel).getByRole("button", { name: "Move down: Step 0" }));
    await waitFor(() => expect(reorder).toHaveBeenCalled());
    const req = (reorder.mock.calls[0] as unknown[])[0] as ReorderCampaignStepsRequest;
    expect(req.campaignId).toBe("cmp-1");
    expect(req.steps.map((r) => [r.id, r.expectedRevision])).toEqual([["s-1", 2], ["s-0", 1], ["s-2", 3]]);
  });

  it("notes a step and adds one", async () => {
    const update = vi.fn(() => ({ step: steps[2] }));
    const add = vi.fn(() => ({ step: step(3, GtmCampaignStepStatus.TODO) }));
    renderGtm(<CampaignDetailView />, reads({ "GtmService.UpdateCampaignStep": update, "GtmService.AddCampaignStep": add }), at());
    const panel = await screen.findByTestId("gtm-campaign-steps");
    const toggle = await within(panel).findByRole("button", { name: "Note: Step 2" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    const note = within(panel).getByLabelText("Note for Step 2");
    expect(note).toHaveAttribute("maxLength", "2000");
    fireEvent.change(note, { target: { value: " Ten done by Friday. " } });
    fireEvent.click(within(panel).getByRole("button", { name: "Save note" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "s-2", expectedRevision: 3, note: "Ten done by Friday." })));
    fireEvent.change(within(panel).getByLabelText("New step"), { target: { value: "Call the roaster" } });
    fireEvent.click(within(panel).getByRole("button", { name: "Add step" }));
    await waitFor(() => expect(add).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, campaignId: "cmp-1", title: "Call the roaster" })));
  });

  it("offers a template only while there are no steps, and applies the picked one", async () => {
    const apply = vi.fn(() => ({ steps }));
    renderGtm(<CampaignDetailView />, reads({ "GtmService.ListCampaignSteps": { response: { steps: [] } }, "GtmService.ApplyCampaignTemplate": apply }), at());
    const picker = await screen.findByTestId("gtm-steps-template");
    const select = await within(picker).findByLabelText("Template");
    await waitFor(() => expect(within(picker).getByRole("option", { name: "Outreach (1 steps)" })).toBeInTheDocument());
    fireEvent.change(select, { target: { value: "outreach" } });
    fireEvent.click(within(picker).getByRole("button", { name: "Apply template" }));
    await waitFor(() => expect(apply).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, campaignId: "cmp-1", templateKey: "outreach" })));
  });
});

describe("Workflows", () => {
  it("lists each workflow's state, owner and last run, linking the run and builder for the owner only", async () => {
    renderGtm(<CampaignDetailView />, reads(), at("workflows"));
    const panel = await screen.findByTestId("gtm-campaign-workflows");
    const mine = await within(panel).findByRole("listitem", { name: "prospect-finder" });
    expect(within(mine).getByText("Enabled")).toBeInTheDocument();
    expect(within(mine).getByText("Prospect finder")).toBeInTheDocument();
    expect(within(mine).getByText("Yours")).toBeInTheDocument();
    expect(within(mine).getByText("Succeeded")).toBeInTheDocument();
    expect(within(mine).getByRole("link", { name: /Open run/ })).toHaveAttribute("href", "/workflows/runs/run-9");
    // The builder opens the workflow by its slug, not its display name.
    expect(within(mine).getByRole("link", { name: "prospect-finder" })).toHaveAttribute("href", "/workflow/wb-prospect-finder");
    const theirs = within(panel).getByRole("listitem", { name: "monday-drafter" });
    expect(within(theirs).getByText("Paused")).toBeInTheDocument();
    expect(within(theirs).getByText("A teammate's")).toBeInTheDocument();
    expect(within(theirs).getByText("Failed")).toBeInTheDocument();
    expect(within(theirs).queryByRole("link")).not.toBeInTheDocument();
  });

  it("disables a template that is not available yet, naming what it misses", async () => {
    renderGtm(<CampaignDetailView />, reads(), at("workflows"));
    const trigger = await screen.findByRole("button", { name: /Create a tailored workflow/ });
    await waitFor(() => expect(trigger).toBeEnabled());
    fireEvent.click(trigger);
    const unavailable = await screen.findByRole("menuitem", { name: /Reply watcher/ });
    expect(unavailable).toHaveAttribute("aria-disabled", "true");
    expect(unavailable).toHaveTextContent("Coming soon: needs reply tracking");
    expect(unavailable).not.toHaveTextContent("get_gtm_thread");
    expect(screen.getByText("Coming soon")).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /Weekly drafter/ })).not.toHaveAttribute("aria-disabled", "true");
  });

  it("opens a new chat with the tailored-workflow prompt, unsent, making no workspace", async () => {
    renderGtm(<CampaignDetailView />, reads(), at("workflows"));
    const trigger = await screen.findByRole("button", { name: /Create a tailored workflow/ });
    await waitFor(() => expect(trigger).toBeEnabled());
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Prospect finder/ }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(started.calls).toHaveLength(0);
    const text = useComposerHandoffStore.getState().pending?.text ?? "";
    for (const part of ["workflow-builder skill", "get_gtm_workflow_template (key prospect-finder)", "create_workflow", "inputs.campaign_id with the default cmp-1", "link_gtm_workflow", "purpose PROSPECT_FINDER", "Never enable it", "MCP tools"]) {
      expect(text).toContain(part);
    }
    expect(toasts.info).toHaveBeenCalledWith(WORKFLOW_CHAT_OPENED);
  });

  it("warns before a machine-bound template when the person has no machine or pool", async () => {
    renderGtm(<CampaignDetailView />, reads({ "DaemonRegistryService.ListDaemons": { response: { daemons: [] } } }), at("workflows"));
    expect(await screen.findByTestId("gtm-workflows-no-machine")).toHaveTextContent("Prospect finder runs only on a machine or a machine pool");
    expect(screen.getByTestId("gtm-workflows-funding")).toHaveTextContent("org's model keys granted to you");
    cleanup();
    renderGtm(<CampaignDetailView />, reads(), at("workflows"));
    await screen.findByRole("listitem", { name: "prospect-finder" });
    expect(screen.queryByTestId("gtm-workflows-no-machine")).not.toBeInTheDocument();
  });

  it("unlinks after a confirm, leaving the workflow as it is", async () => {
    const unlink = vi.fn(() => ({}));
    renderGtm(<CampaignDetailView />, reads({ "GtmService.UnlinkCampaignWorkflow": unlink }), at("workflows"));
    fireEvent.click(await screen.findByRole("button", { name: "Unlink: monday-drafter" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/The workflow itself, and whether it is enabled, stay as they are/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Unlink" }));
    await waitFor(() => expect(unlink).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, campaignId: "cmp-1", workflowId: "wf-2" })));
  });

  it("says when nothing is linked yet", async () => {
    renderGtm(<CampaignDetailView />, reads({ "GtmService.ListCampaignWorkflows": { response: { workflows: [] } } }), at("workflows"));
    expect(await screen.findByTestId("gtm-workflows-empty")).toBeInTheDocument();
  });
});
