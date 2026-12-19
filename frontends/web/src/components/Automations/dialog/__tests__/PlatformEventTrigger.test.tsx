// Copyright (c) 2025 Reliant Labs

/**
 * An automation on Reliant Cloud's platform events, in the automation dialog:
 * its events are picked from every platform event type, grouped by family;
 * its filter is a CEL field typed by the selected events' payloads and
 * type-checked by the server; and "matches N of the last 50 events" previews
 * it, with the step that stopped each event that would not start a run. The
 * RPC transport is the only mock.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";

import { setTransport } from "@/lib/connect";
import { serviceHandlers } from "@/test/serviceTransport";
import { mockTransport } from "@/lib/test-utils";
import {
  CatalogEntryKind,
  CatalogEntrySchema,
  CatalogEntrySummarySchema,
  CatalogIntegrationSchema,
  GetCatalogEntryResponseSchema,
  SearchCatalogResponseSchema,
} from "@/gen/reliant/v1/catalog_pb";
import { ConnectionSchema, ConnectionStatus, ListConnectionsResponseSchema } from "@/gen/reliant/v1/connection_pb";
import {
  CreateTriggerResponseSchema,
  IntegrationSourceSchema,
  ListTriggersResponseSchema,
  PreviewTriggerMatchesResponseSchema,
  TriggerEventOutcome,
  TriggerMatchSchema,
  TriggerMatchStage,
  TriggerSchema,
  type CreateTriggerRequest,
  type PreviewTriggerMatchesRequest,
} from "@/gen/reliant/v1/trigger_pb";
import { DaemonInfoSchema, DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectDaemonSchema, ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { worktreesResponse } from "@/components/workflow/run/__tests__/runFormFixtures";
import { renderAtRoute } from "../../__tests__/automationTestUtils";

vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("@/lib/monacoManager", () => ({ useMonaco: () => null }));

const createTrigger = vi.fn();
const listTriggers = vi.fn();
const previewTriggerMatches = vi.fn();
const searchCatalog = vi.fn();
const getCatalogEntry = vi.fn();
const listConnections = vi.fn();
const listWorkflows = vi.fn(async () => ({ workflows: [], invalidWorkflows: [] }));
const listDaemons = vi.fn();
const listProjectDaemons = vi.fn();
const listWorktrees = vi.fn();
const listChats = vi.fn(async () => ({ chats: [] }));

vi.mock("@/lib/connect", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/connect")>()),
  reliantApiBaseUrl: () => "https://api.example.com",
}));

setTransport(
  mockTransport({
    ...serviceHandlers("ChatService", { listChats }),
    ...serviceHandlers("ConnectionService", { listConnections }),
    ...serviceHandlers("CatalogService", { searchCatalog, getCatalogEntry, getCELCompletions: vi.fn(async () => ({})) }),
    ...serviceHandlers("TriggerService", { createTrigger, listTriggers, previewTriggerMatches }),
    ...serviceHandlers("WorkflowService", { listWorkflows }),
    ...serviceHandlers("WorktreeService", { listWorktrees }),
    ...serviceHandlers("DaemonRegistryService", { listDaemons }),
    ...serviceHandlers("ProjectService", { listProjectDaemons }),
  }),
);

vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: [{ id: "proj-1", name: "Reliant" }], isLoading: false, error: null, refetch: () => undefined }),
}));

vi.mock("@/store/projectStore", () => {
  const snapshot = () => ({ currentProject: { id: "proj-1", name: "Reliant" } });
  const useProjectStore = Object.assign(
    (selector?: (s: ReturnType<typeof snapshot>) => unknown) => (selector ? selector(snapshot()) : snapshot()),
    { getState: snapshot },
  );
  return { useProjectStore };
});

import { InlineAutomationForm } from "../InlineAutomationForm";

const RELIANT_CLOUD = create(CatalogIntegrationSchema, { id: "reliant_cloud", displayName: "Reliant Cloud", icon: "reliant" });

/** The generated trigger types: one platform event each. */
const TYPES: Array<[string, string, Record<string, unknown>]> = [
  ["release.promoted", "Release: promoted", { from_env: { type: "string" } }],
  ["release.health_verdict", "Release: health verdict", { verdict: { type: "string" }, failing_count: { type: "integer" } }],
  ["issue.new", "Issue: new", { issue: { type: "object", properties: { title: { type: "string" } } } }],
];

function summary([event, displayName]: (typeof TYPES)[number]) {
  return create(CatalogEntrySummarySchema, {
    ref: `reliant_cloud/${event}@1`, kind: CatalogEntryKind.TRIGGER, id: event, displayName,
    summary: `${displayName}.`, integration: RELIANT_CLOUD, events: [event], connected: true,
  });
}

function entry(type: (typeof TYPES)[number]) {
  const [event, , data] = type;
  return create(GetCatalogEntryResponseSchema, {
    entry: create(CatalogEntrySchema, {
      summary: summary(type),
      payloadSchema: {
        type: "object",
        properties: {
          event: { type: "string", enum: [event] },
          attributes: { type: "object", properties: { environment: { type: "string", description: "The environment's name." } } },
          data: { type: "object", properties: { project: { type: "string" }, ...data } },
        },
      },
    }),
  });
}

const judged = (overrides: Partial<{ filterProblems: string[] }> = {}) =>
  create(PreviewTriggerMatchesResponseSchema, {
    matched: 1,
    complete: true,
    filterProblems: overrides.filterProblems ?? [],
    events: [
      create(TriggerMatchSchema, {
        deliveryId: "release.health_verdict:e2", event: "release.health_verdict", occurredAt: "2026-12-17T09:01:00Z",
        attributes: { project: "shop", environment: "staging" }, stage: TriggerMatchStage.MATCH,
        reason: 'environment is "staging", not "prod"',
      }),
      create(TriggerMatchSchema, {
        deliveryId: "release.health_verdict:e1", event: "release.health_verdict", occurredAt: "2026-12-17T09:00:00Z",
        attributes: { project: "shop", environment: "prod" }, outcome: TriggerEventOutcome.LAUNCHED,
        payload: { data: { subject: { label: "v1.7.44" }, verdict: "fail" } },
      }),
    ],
  });

beforeEach(() => {
  for (const mock of [createTrigger, listTriggers, previewTriggerMatches, searchCatalog, getCatalogEntry, listConnections, listDaemons, listProjectDaemons, listWorktrees]) {
    mock.mockReset();
  }
  listTriggers.mockResolvedValue(create(ListTriggersResponseSchema, { triggers: [] }));
  searchCatalog.mockResolvedValue(create(SearchCatalogResponseSchema, { entries: TYPES.map(summary) }));
  getCatalogEntry.mockImplementation(async (req: { ref: string }) => entry(TYPES.find(([event]) => req.ref === `reliant_cloud/${event}@1`)!));
  listConnections.mockResolvedValue(
    create(ListConnectionsResponseSchema, {
      connections: [create(ConnectionSchema, { id: "conn_rc", integrationId: "reliant_cloud", name: "acme", status: ConnectionStatus.ACTIVE })],
    }),
  );
  previewTriggerMatches.mockResolvedValue(judged());
  listDaemons.mockResolvedValue({ daemons: [create(DaemonInfoSchema, { daemonId: "daemon-1", hostname: "laptop", status: DaemonStatus.ACTIVE })] });
  listProjectDaemons.mockResolvedValue({
    projectDaemons: [create(ProjectDaemonSchema, { projectId: "proj-1", daemonId: "daemon-1", installState: ProjectInstallState.INSTALLED })],
  });
  listWorktrees.mockImplementation(async (request: { projectId: string }) => worktreesResponse(request.projectId));
});

function renderVerdictAutomation(filter = "") {
  return renderAtRoute(
    <InlineAutomationForm
      onClose={vi.fn()}
      prefill={{
        message: "Find out why the release failed its checks.",
        filter,
        source: {
          kind: "passthrough",
          arm: { case: "integration", value: create(IntegrationSourceSchema, { integration: "reliant_cloud", events: ["release.health_verdict"], match: { environment: "prod" } }) },
        },
      }}
    />,
  );
}

const lastPreview = () => previewTriggerMatches.mock.calls.at(-1)![0] as PreviewTriggerMatchesRequest;

describe("an automation on Reliant Cloud's platform events", () => {
  it("picks its events by family, and previews them against the recent events", async () => {
    const user = userEvent.setup();
    renderVerdictAutomation();

    const picker = await screen.findByTestId("platform-event-picker");
    const health = within(picker).getByRole("group", { name: "Health" });
    expect(within(health).getByRole("button", { name: "Release: health verdict" })).toHaveAttribute("aria-pressed", "true");
    expect(within(picker).getByRole("group", { name: "Releases" })).toBeInTheDocument();
    const issues = within(picker).getByRole("group", { name: "Issues & alerts" });

    await waitFor(() => expect(previewTriggerMatches).toHaveBeenCalled(), { timeout: 3000 });
    expect(lastPreview().source).toMatchObject({ integration: "reliant_cloud", events: ["release.health_verdict"], match: { environment: "prod" } });
    expect(lastPreview().projectId).toBe("proj-1");

    const preview = screen.getByTestId("trigger-match-preview");
    await waitFor(() => expect(within(preview).getByTestId("trigger-match-summary")).toHaveTextContent("Matches 1 of all 2 events kept"));
    const staging = within(preview).getByTestId("trigger-match-release.health_verdict:e2");
    expect(staging).toHaveTextContent("Not delivered");
    expect(staging).toHaveTextContent('Only when: environment is "staging", not "prod"');
    expect(within(preview).getByTestId("trigger-match-release.health_verdict:e1")).toHaveTextContent("Would start a run");
    expect(within(preview).getByTestId("trigger-match-release.health_verdict:e1")).toHaveTextContent("v1.7.44");

    await user.click(within(preview).getByRole("button", { name: /Would start a run 1/ }));
    expect(within(preview).queryByTestId("trigger-match-release.health_verdict:e2")).not.toBeInTheDocument();

    // A second family joins the trigger: the preview asks again, for both.
    await user.click(within(issues).getByRole("button", { name: "Issue: new" }));
    await waitFor(() => expect(lastPreview().source?.events).toEqual(["release.health_verdict", "issue.new"]), { timeout: 3000 });
  });

  it("shows the server's type-check of the filter under it, and creates what it previewed", async () => {
    const user = userEvent.setup();
    previewTriggerMatches.mockResolvedValue(judged({ filterProblems: ["trigger.payload.data.verdikt: release.health_verdict declares no field verdikt (did you mean verdict?)"] }));
    createTrigger.mockResolvedValue(create(CreateTriggerResponseSchema, { trigger: create(TriggerSchema, { id: "new-1", name: "verdicts", projectId: "proj-1" }) }));
    renderVerdictAutomation('trigger.payload.data.verdikt == "fail"');

    await waitFor(() => expect(lastPreview().filter).toBe('trigger.payload.data.verdikt == "fail"'), { timeout: 3000 });
    expect(await screen.findByTestId("when-filter-problems")).toHaveTextContent("did you mean verdict?");
    expect(screen.getByRole("button", { name: /Filter/ })).toHaveAttribute("aria-expanded", "true");

    await waitFor(() => expect(screen.getByLabelText("Runs on")).toHaveValue("daemon-1"));
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(createTrigger).toHaveBeenCalledTimes(1));
    const sent = (createTrigger.mock.calls[0]![0] as CreateTriggerRequest).trigger!;
    expect(sent.filter).toBe('trigger.payload.data.verdikt == "fail"');
    expect(sent.source.case).toBe("integration");
    expect(sent.source.value).toMatchObject({ integration: "reliant_cloud", events: ["release.health_verdict"] });
  }, 20_000);
});
