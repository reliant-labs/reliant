// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Daily brief: every control is a TriggerService write on the
 * person's own brief trigger (lib/dailyBrief.ts). Pinned here: the switch
 * pauses/resumes through SetTriggerEnabled and creates the trigger when there
 * is none; a model change is saved in the trigger's params; each source shows
 * whether its account is connected, with Connect opening the connect dialog.
 */

import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Connection, Integration } from "@/hooks/connection-queries";
import type { Trigger, TriggerDefinitionInput } from "@/hooks/trigger-model";
import { BRIEF_WORKFLOW } from "@/lib/dailyBrief";

const state = vi.hoisted(() => ({
  triggers: [] as Trigger[],
  connections: [] as Connection[],
  workflowInputs: {} as Record<string, unknown>,
  create: vi.fn(),
  update: vi.fn(),
  setEnabled: vi.fn(),
}));

vi.mock("@/hooks/trigger-queries", () => ({
  useTriggers: () => ({ data: state.triggers, isLoading: false }),
  useCreateTrigger: () => ({ isPending: false, mutateAsync: state.create }),
  useUpdateTrigger: () => ({ isPending: false, mutateAsync: state.update }),
  useSetTriggerEnabled: () => ({ isPending: false, mutate: state.setEnabled }),
}));

vi.mock("@/hooks/project-queries", () => ({
  useProjects: () => ({ projects: [{ id: "proj_1", name: "my-project" }], isLoading: false, error: null, refetch: () => {} }),
}));

vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: { currentProject: null }) => unknown) => select({ currentProject: null }),
}));

vi.mock("@/store/globalDataStore", () => ({
  useModels: () => ({
    models: [{ id: "claude-opus@anthropic", name: "Claude Opus", provider: "anthropic", driverId: "anthropic" }],
    loading: false,
    error: null,
  }),
}));

vi.mock("@/hooks/connection-queries", () => ({
  useAllConnections: () => ({ data: state.connections, isLoading: false }),
  useIntegrations: () => ({
    data: [
      { id: "gmail", displayName: "Gmail", methods: [{ kind: "oauth2", available: true }], params: [] },
      { id: "google_calendar", displayName: "Google Calendar", methods: [{ kind: "oauth2", available: true }], params: [] },
      { id: "github", displayName: "GitHub", methods: [{ kind: "oauth2", available: true }], params: [] },
      { id: "slack", displayName: "Slack", methods: [{ kind: "oauth2", available: true }], params: [] },
    ] as unknown as Integration[],
  }),
}));

vi.mock("../../workflow/useWorkflowDefinition", () => ({
  useWorkflowDefinition: () => ({ workflowDef: { inputs: state.workflowInputs }, loading: false, error: null, inputGroups: [] }),
}));

vi.mock("../../workflow/connections/ConnectIntegrationDialog", () => ({
  ConnectIntegrationDialog: ({ target }: { target: { integrationId: string; displayName: string } | null }) =>
    target ? <div data-testid="connect-dialog">{`${target.integrationId}:${target.displayName}`}</div> : null,
}));

import { DailyBriefSettings } from "../DailyBriefSettings";

function briefTrigger(overrides: Partial<Trigger> = {}): Trigger {
  return {
    id: "trg_brief",
    name: "Daily brief",
    projectId: "proj_1",
    enabled: true,
    workflow: BRIEF_WORKFLOW,
    presets: {},
    params: {},
    message: "Write my daily brief.",
    daemonId: "",
    noMachine: true,
    notifyOnComplete: false,
    actingIdentity: "owner",
    health: { status: "healthy", consecutiveFailures: 0, consecutiveSkips: 0, lastFailureDetail: "" },
    createdAt: "",
    updatedAt: "",
    source: { kind: "schedule", schedule: { cron: ["30 7 * * 1-5"], timezone: "Europe/Berlin", overlap: "skip" } },
    webhookManaged: false,
    unattendedFunding: "any",
    ...overrides,
  } as Trigger;
}

function connection(integrationId: string, status: Connection["status"] = "active"): Connection {
  return { id: `conn_${integrationId}`, integrationId, status, ownerKind: "user" } as Connection;
}

beforeEach(() => {
  state.triggers = [];
  state.connections = [];
  state.workflowInputs = {};
  state.create.mockReset().mockResolvedValue({});
  state.update.mockReset().mockResolvedValue({});
  state.setEnabled.mockReset();
});

describe("DailyBriefSettings", () => {
  it("pauses the brief's own trigger through SetTriggerEnabled", () => {
    state.triggers = [briefTrigger()];
    render(<DailyBriefSettings />);

    const toggle = screen.getByRole("switch", { name: "Send me a daily brief" });
    expect(toggle).toHaveAttribute("aria-checked", "true");
    fireEvent.click(toggle);

    expect(state.setEnabled).toHaveBeenCalledWith({ id: "trg_brief", enabled: false }, expect.anything());
    expect(state.create).not.toHaveBeenCalled();
  });

  it("resumes a paused brief rather than creating a second one", () => {
    state.triggers = [briefTrigger({ enabled: false })];
    render(<DailyBriefSettings />);
    fireEvent.click(screen.getByRole("switch", { name: "Send me a daily brief" }));
    expect(state.setEnabled).toHaveBeenCalledWith({ id: "trg_brief", enabled: true }, expect.anything());
    expect(state.create).not.toHaveBeenCalled();
  });

  it("creates the person's schedule trigger, with no machine, when there is none", async () => {
    render(<DailyBriefSettings />);
    fireEvent.click(screen.getByRole("switch", { name: "Send me a daily brief" }));

    await waitFor(() => expect(state.create).toHaveBeenCalledTimes(1));
    const input = state.create.mock.calls[0][0] as TriggerDefinitionInput;
    expect(input).toMatchObject({
      name: "Daily brief",
      projectId: "proj_1",
      workflow: BRIEF_WORKFLOW,
      noMachine: true,
      message: "Write my daily brief.",
    });
    expect(input.source).toMatchObject({ kind: "schedule", schedule: { cron: ["0 8 * * 1-5"] } });
    expect(state.setEnabled).not.toHaveBeenCalled();
  });

  it("shows the trigger's time and saves a new one as its schedule", async () => {
    state.triggers = [briefTrigger()];
    render(<DailyBriefSettings />);

    const time = screen.getByLabelText("Time");
    expect(time).toHaveValue("07:30");
    fireEvent.change(time, { target: { value: "09:15" } });
    expect(state.update).not.toHaveBeenCalled();
    fireEvent.blur(time);

    await waitFor(() => expect(state.update).toHaveBeenCalledTimes(1));
    const { id, input } = state.update.mock.calls[0][0] as { id: string; input: TriggerDefinitionInput };
    expect(id).toBe("trg_brief");
    expect(input.source).toMatchObject({ kind: "schedule", schedule: { cron: ["15 9 * * 1-5"], timezone: "Europe/Berlin" } });
  });

  it("persists a model change in the trigger's params", async () => {
    state.triggers = [briefTrigger({ params: { sections: ["work"] } })];
    render(<DailyBriefSettings />);

    const picker = screen.getByRole("button", { name: "Brief model" });
    expect(picker).toHaveTextContent("Flagship (default)");
    fireEvent.click(picker);
    fireEvent.click(screen.getByRole("option", { name: /Claude Opus/ }));

    await waitFor(() => expect(state.update).toHaveBeenCalledTimes(1));
    const { input } = state.update.mock.calls[0][0] as { input: TriggerDefinitionInput };
    expect(input.params).toEqual({ sections: ["work"], model: { id: "claude-opus@anthropic" } });
  });

  it("drops the model param when the default tier is picked again", async () => {
    state.triggers = [briefTrigger({ params: { model: { tags: ["cheap"] } } })];
    render(<DailyBriefSettings />);

    fireEvent.click(screen.getByRole("button", { name: "Brief model" }));
    fireEvent.click(screen.getByRole("option", { name: /Flagship/ }));

    await waitFor(() => expect(state.update).toHaveBeenCalledTimes(1));
    expect((state.update.mock.calls[0][0] as { input: TriggerDefinitionInput }).input.params).toEqual({});
  });

  it("says which sources are connected and opens Connect for the others", () => {
    state.triggers = [briefTrigger()];
    state.connections = [connection("github"), connection("google_calendar", "needs_reauth")];
    render(<DailyBriefSettings />);

    expect(within(screen.getByTestId("brief-source-prs")).getByText("Connected")).toBeInTheDocument();
    expect(within(screen.getByTestId("brief-source-work")).queryByRole("button")).toBeNull();
    expect(within(screen.getByTestId("brief-source-calendar")).getByRole("button", { name: "Connect Google Calendar" })).toHaveTextContent(
      "Reconnect",
    );

    fireEvent.click(within(screen.getByTestId("brief-source-email")).getByRole("button", { name: "Connect Gmail" }));
    expect(screen.getByTestId("connect-dialog")).toHaveTextContent("gmail:Gmail");
  });

  it("saves a source turned off as the trigger's sections", async () => {
    state.triggers = [briefTrigger()];
    render(<DailyBriefSettings />);

    fireEvent.click(within(screen.getByTestId("brief-source-email")).getByRole("switch"));

    await waitFor(() => expect(state.update).toHaveBeenCalledTimes(1));
    const { input } = state.update.mock.calls[0][0] as { input: TriggerDefinitionInput };
    expect(input.params.sections).toEqual(["work", "prs", "calendar"]);
  });

  it("links to the workflow editor to edit or fork the brief", () => {
    render(<DailyBriefSettings />);
    expect(screen.getByRole("link", { name: "Edit or fork the workflow" }).getAttribute("href")).toContain(
      encodeURIComponent(BRIEF_WORKFLOW),
    );
  });

  it("offers Slack delivery only when the workflow declares it", () => {
    state.triggers = [briefTrigger()];
    const { unmount } = render(<DailyBriefSettings />);
    expect(screen.queryByTestId("brief-delivery-slack")).toBeNull();
    unmount();

    state.workflowInputs = { deliver_slack: { type: "boolean" }, slack_email: { type: "string" } };
    render(<DailyBriefSettings />);
    const slack = screen.getByTestId("brief-delivery-slack");
    fireEvent.click(within(slack).getByRole("button", { name: "Connect Slack" }));
    expect(screen.getByTestId("connect-dialog")).toHaveTextContent("slack:Slack");
  });
});
