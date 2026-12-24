// Copyright (c) 2025 Reliant Labs

/**
 * "Run investigation" on an issue and on a firing alert, against the real
 * views and the fixture telemetry: it opens Run… on the built-in
 * investigation, in the Reliant project that declares the console's forge
 * project, with the inputs filled from references only.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { useProjectStore, type Project } from "@/store/projectStore";

const projectList = vi.hoisted(() => ({ projects: [] as unknown[] }));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  fetchProjects: vi.fn(async () => projectList.projects),
}));
const runNowDialog = vi.hoisted(() => vi.fn());
vi.mock("@/components/workflow/run/RunNowDialog", () => ({
  RunNowDialog: (props: { open: boolean }) => {
    runNowDialog(props);
    return props.open ? <div data-testid="run-now-dialog" /> : null;
  },
}));
vi.mock("uplot", async () => (await import("../../__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@tanstack/react-virtual", async () => (await import("../../__tests__/obsMocks")).obsMocks.virtual());

import { FIXTURE_DECLARED } from "../../__fixtures__/fixtureAlerting";
import { createFixtureApi, FIXTURE_ENVS, FIXTURE_PROJECT } from "../../__fixtures__/fixtureApi";
import type { ObsPlace } from "../../obsPlace";
import { renderPanel } from "../../__tests__/obsTestUtils";
import { AskAgentModeProvider } from "../askAgentMode";
import { INVESTIGATE_WORKFLOW, investigationInputs, investigationMessage, RunInvestigation } from "../RunInvestigation";

const project: Project = {
  id: "reliant-project",
  name: "Shop",
  path: "/work/shop",
  is_git_repo: true,
  last_active: "",
  created_at: "",
  updated_at: "",
  is_forge: true,
  forge_project_name: FIXTURE_PROJECT,
};

const PROJECT: ObsPlace = { kind: "project", project: FIXTURE_PROJECT, environments: FIXTURE_ENVS.map((env) => ({ ...env, declared: FIXTURE_DECLARED[env.id] })) };

interface DialogProps {
  open: boolean;
  projectId: string;
  workflowRef: string;
  initialParams?: Record<string, unknown>;
  initialMessage?: string;
}

const openedWith = async (): Promise<DialogProps> => {
  await screen.findByTestId("run-now-dialog");
  const calls = runNowDialog.mock.calls.map((c) => c[0] as DialogProps).filter((p) => p.open);
  return calls[calls.length - 1]!;
};

describe("Run investigation", () => {
  beforeEach(() => {
    runNowDialog.mockReset();
    projectList.projects = [project];
    useProjectStore.setState({ currentProject: project });
  });

  it("on an issue: opens Run… on the built-in investigation, filled with the issue's references", async () => {
    const user = userEvent.setup();
    renderPanel(createFixtureApi(), { view: "errors" }, PROJECT);
    await user.click(await screen.findByTestId("obs-issue-open-iss-orders-deadline"));
    const detail = await screen.findByTestId("obs-issue");
    await waitFor(() => expect(detail).toHaveAttribute("data-state", "ready"));

    await user.click(within(detail).getByTestId("obs-issue-run-investigation"));
    const props = await openedWith();
    expect(props.projectId).toBe("reliant-project");
    expect(props.workflowRef).toBe(INVESTIGATE_WORKFLOW);
    expect(props.initialParams).toMatchObject({ event_project: FIXTURE_PROJECT, env: "prod", issue_id: "iss-orders-deadline" });
    expect(["issue.new", "issue.regressed"]).toContain(props.initialParams?.event);
    expect(props.initialMessage).toMatch(/^Investigate issue\.(new|regressed) iss-orders-deadline in prod of /);
    // References only: no telemetry the view shows is handed over.
    expect(JSON.stringify(props.initialParams)).not.toMatch(/context deadline exceeded|DeadlineExceeded|rpc_create_order/i);
  });

  it("on a firing alert: opens Run… with the alert's fingerprint as alert.firing", async () => {
    const user = userEvent.setup();
    renderPanel(createFixtureApi(), { view: "alerts" }, PROJECT);
    const checkout = await screen.findByTestId("obs-alert-CheckoutP95High", {}, { timeout: 10_000 });
    await user.click(within(checkout).getByTestId("obs-alert-investigate-CheckoutP95High"));
    const props = await openedWith();
    expect(props.workflowRef).toBe(INVESTIGATE_WORKFLOW);
    expect(props.initialParams).toMatchObject({ event: "alert.firing", event_project: FIXTURE_PROJECT });
    expect(typeof props.initialParams?.alert_id).toBe("string");
    expect(props.initialParams?.alert_id).not.toBe("");
    expect(props.initialMessage).toMatch(/^Investigate alert CheckoutP95High \(/);
  });

  it("is not offered where no run can start (handoff mode)", () => {
    render(
      <AskAgentModeProvider mode="handoff">
        <RunInvestigation target={{ kind: "issue", issueId: "iss-1", env: "prod", event: "issue.new" }} forgeProject="shop" />
      </AskAgentModeProvider>,
    );
    expect(screen.queryByText("Run investigation")).toBeNull();
  });

  it("is not offered without a forge project to investigate in", () => {
    render(<RunInvestigation target={{ kind: "issue", issueId: "iss-1", env: "prod", event: "issue.new" }} />);
    expect(screen.queryByText("Run investigation")).toBeNull();
  });
});

describe("investigation inputs", () => {
  it("carry ids and names only, in the workflow's input names", () => {
    expect(investigationInputs({ kind: "issue", issueId: "iss-1", env: "prod", event: "issue.regressed", release: "v1.2.0" }, "shop")).toEqual({
      event: "issue.regressed",
      event_project: "shop",
      env: "prod",
      issue_id: "iss-1",
      release: "v1.2.0",
    });
    expect(investigationInputs({ kind: "alert", alertId: "7d3c9a1b2e4f6a8c", rule: "HighErrorRate", env: null }, "shop")).toEqual({
      event: "alert.firing",
      event_project: "shop",
      env: "",
      alert_id: "7d3c9a1b2e4f6a8c",
    });
    expect(investigationMessage({ kind: "alert", alertId: "7d3c", rule: "HighErrorRate", env: "prod" }, "shop")).toBe(
      "Investigate alert HighErrorRate (7d3c) in prod of shop.",
    );
  });
});
