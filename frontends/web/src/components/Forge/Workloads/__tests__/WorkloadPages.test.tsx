// Copyright (c) 2025 Reliant Labs

/**
 * The console adapter (WorkloadPages.tsx), which holds the two facts a
 * mutation turns on: WHICH environment id a restart or stop names (resolved
 * from the path's env name through the roster), and WHETHER the environment
 * is one Reliant hosts. The roster has a hosted prod, a self-managed staging,
 * a local dev and a kind this build does not know.
 */

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useQuery } from "@tanstack/react-query";

import { appDatabaseServiceKeys } from "@/hooks/controlplane/app-database-service-hooks_gen";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";
import type { LiveEnv, LiveEnvKind } from "@/services/forge/live";
import { environmentStatusHandlers } from "@/test/deployReads";

import { FIXTURE_HOSTED, createWorkloadsFixtureApi } from "../__fixtures__/workloadFixtures";
import { WorkloadsProviders } from "./workloadsTestUtils";

const route = vi.hoisted(() => ({ params: { env: "prod", name: "admin-server" } as Record<string, string> }));
const cloud = vi.hoisted(() => ({
  restartWorkload: vi.fn(),
  setWorkloadRunState: vi.fn(),
  // GetStatus, as its handler sees it: the environment id and the org it was read in.
  getEnvironmentStatus: vi.fn<(environmentId: string, orgId: string | null) => Promise<CloudEnvStatus>>(),
}));

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
  useParams: () => route.params,
  useSearch: () => ({}),
}));
vi.mock("@/services/forge/cloudEnvs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/forge/cloudEnvs")>()),
  restartWorkload: (_transport: unknown, ...args: unknown[]) => cloud.restartWorkload(...args),
  setWorkloadRunState: (_transport: unknown, ...args: unknown[]) => cloud.setWorkloadRunState(...args),
}));

// The roster: env names resolve to the control plane's ids, which differ from
// the fixture telemetry's on purpose for prod, so a test can tell them apart.
const ROSTER: { name: string; id: string; kind: LiveEnvKind }[] = [
  { name: "prod", id: "env-prod", kind: "persistent" },
  { name: "staging", id: "env-staging", kind: "self_managed" },
  { name: "dev", id: "env-dev", kind: "local" },
  { name: "e2e", id: "env-e2e", kind: "unknown" },
];

function liveEnv(id: string, name: string, kind: LiveEnvKind): LiveEnv {
  return {
    id,
    name,
    project: "control-plane",
    kind,
    declared: false,
    declaredBy: null,
    release: "",
    releaseProvenance: null,
    promotedByActor: "",
    promotedByUserId: "",
    phase: "unspecified",
    provenance: "",
    holds: [],
  } as unknown as LiveEnv;
}

vi.mock("../../Console/consoleContext", () => ({
  useForgeConsole: () => ({
    forgeProject: "control-plane",
    projectId: "p1",
    page: { kind: "workload", env: route.params.env, name: route.params.name },
    env: route.params.env,
    setEnv: vi.fn(),
    href: (page: { kind: string }) => `/${page.kind}`,
    roster: {
      isLoading: false,
      resolvingName: false,
      live: { data: { availability: "available" } },
      envs: ROSTER.map((env) => ({ name: env.name, source: "backend", lifecycle: "deployed", forge: null, live: liveEnv(env.id, env.name, env.kind) })),
    },
  }),
}));

const { WorkloadPage, actionsUnavailableReason } = await import("../WorkloadPages");

/** The fixture telemetry, answering for any environment with prod's: every kind gets a workload to act on. */
function everywhere() {
  const base = createWorkloadsFixtureApi();
  return { ...base, getWorkload: (req: Parameters<typeof base.getWorkload>[0]) => base.getWorkload({ ...req, envIds: ["env-prod"] }) };
}

function open(env: string, name = "admin-server", obs = everywhere(), probe?: ReactNode) {
  route.params = { env, name };
  return render(
    <WorkloadsProviders obs={obs}>
      <>
        <WorkloadPage />
        {probe}
      </>
    </WorkloadsProviders>
  );
}

/** A mounted read on the panel editor's databases key (useDashboardDatabases), counting its fetches. */
function DatabasesProbe({ onFetch }: { onFetch: () => void }) {
  useQuery({ queryKey: appDatabaseServiceKeys.listDashboardDatabases({ environmentId: "env-prod" }), queryFn: async () => (onFetch(), null), staleTime: 60_000 });
  return null;
}

const ready = async () => waitFor(() => expect(screen.getByTestId("workload-detail")).toHaveAttribute("data-state", "ready"));

afterEach(() => setTransport(null));

beforeEach(() => {
  setTransport(mockTransport(environmentStatusHandlers((req) => cloud.getEnvironmentStatus(req.environmentId, req.orgId || null))));
  cloud.restartWorkload.mockReset().mockResolvedValue({ environmentId: "env-prod", environmentName: "prod", workload: "admin-server", requestedAt: null });
  cloud.setWorkloadRunState.mockReset().mockResolvedValue(undefined);
  cloud.getEnvironmentStatus.mockReset().mockResolvedValue({
    verdict: "converged",
    currentPromotion: null,
    workloads: [...FIXTURE_HOSTED.get("prod")!.values()],
  });
});

describe("the workload page in the console", () => {
  it("restarts the workload in the environment the path names, by that environment's id", async () => {
    open("prod");
    await ready();
    await userEvent.click(screen.getByTestId("workload-restart"));
    await userEvent.click(within(screen.getByRole("dialog", { name: "Restart admin-server in prod?" })).getByRole("button", { name: "Restart in prod" }));
    await waitFor(() => expect(cloud.restartWorkload).toHaveBeenCalledWith("env-prod", "admin-server"));
    expect(cloud.getEnvironmentStatus).toHaveBeenCalledWith("env-prod", null);
  });

  it("re-reads the panel editor's databases after a restart, as the observability reads", async () => {
    const onFetch = vi.fn();
    open("prod", "admin-server", everywhere(), <DatabasesProbe onFetch={onFetch} />);
    await ready();
    await waitFor(() => expect(onFetch).toHaveBeenCalledTimes(1), { timeout: 10_000 });
    await userEvent.click(screen.getByTestId("workload-restart"));
    await userEvent.click(within(screen.getByRole("dialog", { name: "Restart admin-server in prod?" })).getByRole("button", { name: "Restart in prod" }));
    await waitFor(() => expect(cloud.restartWorkload).toHaveBeenCalledWith("env-prod", "admin-server"));
    // The re-read follows the restart's answer: give it the time a loaded host takes, not the 1s default.
    await waitFor(() => expect(onFetch).toHaveBeenCalledTimes(2), { timeout: 10_000 });
  }, 30_000);

  it("re-reads the workload after a restart: its generated reads, not only the old observability keys", async () => {
    const obs = everywhere();
    const getWorkload = vi.spyOn(obs, "getWorkload");
    open("prod", "admin-server", obs);
    await ready();
    await waitFor(() => expect(getWorkload).toHaveBeenCalled());
    const before = getWorkload.mock.calls.length;
    await userEvent.click(screen.getByTestId("workload-restart"));
    await userEvent.click(within(screen.getByRole("dialog", { name: "Restart admin-server in prod?" })).getByRole("button", { name: "Restart in prod" }));
    await waitFor(() => expect(cloud.restartWorkload).toHaveBeenCalled());
    await waitFor(() => expect(getWorkload.mock.calls.length).toBeGreaterThan(before));
  });

  it("stops the workload's own deployment, found in that environment's status", async () => {
    open("prod");
    await ready();
    await waitFor(() => expect(screen.getByTestId("workload-stop")).toBeEnabled());
    await userEvent.click(screen.getByTestId("workload-stop"));
    await userEvent.click(within(screen.getByRole("dialog", { name: "Stop admin-server in prod?" })).getByRole("button", { name: "Stop in prod" }));
    await waitFor(() => expect(cloud.setWorkloadRunState).toHaveBeenCalledWith("dep-admin-server", "suspended"));
  });

  it("disables the actions on a self-managed environment, and never asks for a hosted status there", async () => {
    open("staging", "admin-server");
    await ready();
    expect(screen.getByTestId("workload-restart")).toBeDisabled();
    expect(cloud.getEnvironmentStatus).not.toHaveBeenCalled();
    expect(cloud.restartWorkload).not.toHaveBeenCalled();
  });

  it.each([
    ["staging", /runs on your own cluster.*kubectl rollout restart/],
    ["dev", /local environment: it runs on a developer's machine with forge env up/],
    ["e2e", /does not recognise how e2e is run/],
  ])("says what is true of %s when it cannot restart", async (env, reason) => {
    open(env, "admin-server");
    await waitFor(() => expect(screen.getByTestId("workload-detail")).toHaveAttribute("data-state", "ready"));
    expect(screen.getByTestId("workload-restart")).toBeDisabled();
    expect(screen.getByTestId("workload-restart-unavailable")).toHaveTextContent(reason);
    expect(screen.queryByTestId("workload-stop")).toBeNull();
  });
});

describe("actionsUnavailableReason", () => {
  it("allows hosted kinds and names the reason for each other kind", () => {
    expect(actionsUnavailableReason("persistent", "prod")).toBeNull();
    expect(actionsUnavailableReason("preview", "pr-9")).toBeNull();
    expect(actionsUnavailableReason("self_managed", "staging")).toMatch(/your own cluster/);
    expect(actionsUnavailableReason("local", "dev")).toMatch(/developer's machine/);
    expect(actionsUnavailableReason("unknown", "qa")).toMatch(/does not recognise/);
  });
});
