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
  triggersLoading: false,
  connections: [] as Connection[],
  integrations: [] as Integration[],
  workflowInputs: {} as Record<string, unknown>,
  create: vi.fn(),
  update: vi.fn(),
  setEnabled: vi.fn(),
}));

vi.mock("@/hooks/trigger-queries", () => ({
  useTriggers: () => ({ data: state.triggersLoading ? undefined : state.triggers, isLoading: state.triggersLoading }),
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
  useIntegrations: () => ({ data: state.integrations, isLoading: false }),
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

const integration = (id: string, displayName: string, kind = "oauth2") =>
  ({ id, displayName, methods: [{ kind, available: true }], params: [] }) as unknown as Integration;

const INTEGRATIONS = [
  integration("gmail", "Gmail"),
  integration("google_calendar", "Google Calendar"),
  integration("github", "GitHub"),
  integration("reliant_cloud", "Reliant Cloud", "api_key"),
  integration("slack", "Slack"),
];

beforeEach(() => {
  state.triggers = [];
  state.triggersLoading = false;
  state.connections = [];
  state.integrations = INTEGRATIONS;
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

  it("pauses every brief and stays on while an activation remains enabled", () => {
    const schedule = briefTrigger();
    const activation = briefTrigger({ id: "trg_activation", source: { kind: "activation", workflowTrigger: "daily" } });
    state.triggers = [schedule, activation, briefTrigger({ id: "unrelated", workflow: "other", name: "Other" })];
    const { rerender } = render(<DailyBriefSettings />);
    const toggle = screen.getByRole("switch", { name: "Send me a daily brief" });
    fireEvent.click(toggle);
    expect(state.setEnabled).toHaveBeenCalledTimes(2);
    expect(state.setEnabled).toHaveBeenCalledWith({ id: schedule.id, enabled: false }, expect.anything());
    expect(state.setEnabled).toHaveBeenCalledWith({ id: activation.id, enabled: false }, expect.anything());

    state.triggers = [{ ...schedule, enabled: false }, activation];
    rerender(<DailyBriefSettings />);
    expect(toggle).toHaveAttribute("aria-checked", "true");
    expect(screen.queryByText("Off: no brief is written and nothing is billed.")).toBeNull();
    fireEvent.click(toggle);
    expect(state.setEnabled).toHaveBeenLastCalledWith({ id: activation.id, enabled: false }, expect.anything());

    state.triggers = state.triggers.map((t) => ({ ...t, enabled: false }));
    rerender(<DailyBriefSettings />);
    expect(toggle).toHaveAttribute("aria-checked", "false");
    expect(screen.getByText("Off: no brief is written and nothing is billed.")).toBeInTheDocument();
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
    expect(input.params.sections).toEqual(["work", "cloud", "prs", "calendar"]);
  });

  it("keeps Reliant Cloud, and a section it does not know, when a source is saved", async () => {
    state.triggers = [briefTrigger({ params: { sections: ["cloud", "email", "later"] } })];
    render(<DailyBriefSettings />);

    expect(within(screen.getByTestId("brief-source-cloud")).getByRole("switch")).toHaveAttribute("aria-checked", "true");
    fireEvent.click(within(screen.getByTestId("brief-source-work")).getByRole("switch"));

    await waitFor(() => expect(state.update).toHaveBeenCalledTimes(1));
    const { input } = state.update.mock.calls[0][0] as { input: TriggerDefinitionInput };
    expect(input.params.sections).toEqual(["work", "cloud", "email", "later"]);
  });

  it("does not offer Connect for a source this deployment provides", () => {
    // Hosted GitHub (the Reliant GitHub App) and Reliant Cloud need no saved connection.
    state.integrations = INTEGRATIONS.map((i) =>
      i.id === "github" || i.id === "reliant_cloud" ? integration(i.id, i.displayName, "delegated") : i,
    );
    state.triggers = [briefTrigger()];
    render(<DailyBriefSettings />);

    for (const id of ["prs", "cloud"]) {
      const row = screen.getByTestId(`brief-source-${id}`);
      expect(within(row).getByText("Provided by Reliant")).toBeInTheDocument();
      expect(within(row).queryByRole("button")).toBeNull();
    }
    expect(within(screen.getByTestId("brief-source-email")).getByRole("button", { name: "Connect Gmail" })).toBeInTheDocument();
  });

  it("links to the workflow editor to edit or fork the brief", () => {
    render(<DailyBriefSettings />);
    expect(screen.getByRole("link", { name: "Edit or fork the workflow" }).getAttribute("href")).toContain(
      encodeURIComponent(BRIEF_WORKFLOW),
    );
  });

  it("loads the saved Slack recipient without erasing it on blur and preserves edits on refresh", () => {
    state.workflowInputs = { deliver_slack: { type: "boolean" }, slack_email: { type: "string" } };
    state.triggersLoading = true;
    const { rerender } = render(<DailyBriefSettings />);
    state.triggersLoading = false;
    state.triggers = [briefTrigger({ params: { deliver_slack: true, slack_email: "saved@example.com" } })];
    rerender(<DailyBriefSettings />);
    const email = screen.getByLabelText("Your email in Slack");
    expect(email).toHaveValue("saved@example.com");
    fireEvent.focus(email);
    fireEvent.blur(email);
    expect(state.update).not.toHaveBeenCalled();

    state.triggers = [briefTrigger({ params: { deliver_slack: true, slack_email: "refreshed@example.com" } })];
    rerender(<DailyBriefSettings />);
    expect(email).toHaveValue("refreshed@example.com");
    fireEvent.change(email, { target: { value: "draft@example.com" } });
    state.triggers = [briefTrigger({ params: { deliver_slack: true, slack_email: "external@example.com" } })];
    rerender(<DailyBriefSettings />);
    expect(email).toHaveValue("draft@example.com");
    fireEvent.blur(email);
    expect(state.update).toHaveBeenCalledWith(expect.objectContaining({
      input: expect.objectContaining({ params: { deliver_slack: true, slack_email: "draft@example.com" } }),
    }));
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
