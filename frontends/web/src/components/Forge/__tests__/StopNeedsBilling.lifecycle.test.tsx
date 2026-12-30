// Copyright (c) 2025 Reliant Labs

/**
 * Stopping an app whose start would be refused for want of billing says so
 * before the stop. The answer is the control plane's, from the gate a start
 * goes through: an organization without a billing agreement can be allowed to
 * start, so the agreement itself is not the signal.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { DeployCapacityCode } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

const checkCapacity = vi.fn();

vi.mock("@/hooks/controlplane/deploy-service-hooks_gen", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/controlplane/deploy-service-hooks_gen")>()),
  useCheckDeployCapacity: (request: unknown, options: { enabled: boolean }) => (options.enabled ? { data: checkCapacity(request) } : {}),
}));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => ({ ready: true, orgId: "org_1", error: null, retry: () => {} }),
}));

import { EnvLifecycleControls } from "../EnvPage/EnvLifecycleControls";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";

const workload = (name: string, tier: string) => ({
  name,
  tier,
  deployment_id: `dep_${name}`,
  declared_run_state: "running" as const,
  observed_state: "ready",
  verdict: "converged" as const,
});

async function openStop(...workloads: CloudEnvStatus["workloads"]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <EnvLifecycleControls environmentId="env_1" envName="prod" status={{ verdict: "converged", currentPromotion: null, workloads }} />
    </QueryClientProvider>
  );
  expect(checkCapacity).not.toHaveBeenCalled();
  await userEvent.click(screen.getByTestId("env-action-stop"));
  return screen.findByTestId("stop-environment-dialog");
}

beforeEach(() => {
  checkCapacity.mockReset();
});

describe("stop, when starting again needs billing", () => {
  it("warns, and no longer promises that Start brings it back", async () => {
    checkCapacity.mockReturnValue({ code: DeployCapacityCode.NO_COMPUTE_PLAN });
    const dialog = await openStop(workload("api", "backend"), workload("web", "static"), workload("db", "database"));
    await waitFor(() => expect(screen.getByTestId("stop-environment-needs-billing")).toHaveTextContent("Once stopped, its servers and databases stay off until billing is set up."));
    expect(dialog).not.toHaveTextContent("Start brings it back.");
    expect(dialog).not.toHaveTextContent("Storage keeps billing");
    expect(checkCapacity).toHaveBeenCalledWith({ environmentId: "env_1", orgId: "org_1", demand: { workloads: 1, databases: 1 } });
  });

  it.each([
    ["a start is allowed", { code: DeployCapacityCode.UNSPECIFIED }],
    ["the answer is not known", undefined],
  ])("does not warn when %s", async (_name, answer) => {
    checkCapacity.mockReturnValue(answer);
    const dialog = await openStop(workload("api", "backend"));
    expect(checkCapacity).toHaveBeenCalled();
    expect(dialog).toHaveTextContent("Start brings it back.");
    expect(screen.queryByTestId("stop-environment-needs-billing")).not.toBeInTheDocument();
    expect(dialog).toHaveTextContent("Storage keeps billing");
  });

  it("does not ask for a static site, which runs without billing", async () => {
    const dialog = await openStop(workload("web", "static"));
    expect(checkCapacity).not.toHaveBeenCalled();
    expect(dialog).toHaveTextContent("Start brings it back.");
  });
});
