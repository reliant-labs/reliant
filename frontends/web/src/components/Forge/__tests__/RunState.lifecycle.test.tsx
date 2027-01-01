// Copyright (c) 2025 Reliant Labs

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

const setEnvironmentRunState = vi.fn();
const deleteEnvironment = vi.fn();

vi.mock("@/services/forge/cloudEnvs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/services/forge/cloudEnvs")>();
  return {
    ...actual,
    setEnvironmentRunState: (_transport: unknown, ...args: unknown[]) => setEnvironmentRunState(...args),
    deleteEnvironment: (_transport: unknown, ...args: unknown[]) => deleteEnvironment(...args),
  };
});

const org = vi.hoisted(() => ({ role: null as string | null }));
vi.mock("@/hooks/useOrgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/useOrgs")>()),
  useActiveOrg: () => ({ active: org.role && { role: org.role } }),
}));

import { useAuthStore } from "@/store/authStore";

import { EnvLifecycleControls } from "../EnvPage/EnvLifecycleControls";
import { runStateOf } from "../runStateVocabulary";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";

function wrap(ui: React.ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

function status(runState: "running" | "suspended", observed = "ready"): CloudEnvStatus {
  return {
    verdict: "converged",
    currentPromotion: null,
    workloads: [
      { name: "api", deployment_id: "dep_1", declared_run_state: runState, observed_state: observed, verdict: "converged" },
    ],
  };
}

beforeEach(() => {
  org.role = null;
  useAuthStore.setState({ user: null });
  setEnvironmentRunState.mockReset().mockResolvedValue(undefined);
  deleteEnvironment.mockReset().mockResolvedValue(undefined);
});

describe("state vocabulary", () => {
  const w = (declared: string, observed: string, last_error = "") => ({
    declared_run_state: declared,
    observed_state: observed,
    last_error,
  });
  it("maps each reason", () => {
    expect(runStateOf(w("suspended", "suspended")).label).toBe("Stopped by you");
    expect(runStateOf(w("suspended", "ready")).label).toBe("Stopping…");
    expect(runStateOf(w("running", "suspended")).label).toBe("Starting…");
    expect(runStateOf(w("running", "pending")).label).toBe("Starting…");
    expect(runStateOf(w("running", "ready")).label).toBe("Running");
    const billing = runStateOf(w("running", "suspended", "no active compute plan"));
    expect(billing.label).toBe("Suspended — billing");
    expect(billing.detail).toContain("Resolve Reliant Cloud billing in Settings → Billing");
    expect(billing.detail).toContain("A machine subscription does not enable Reliant Cloud billing");
    expect(billing.detail).not.toContain("Subscribe to a compute plan");
    expect(billing.detail).toContain("no active compute plan");
  });
});

describe("environment controls", () => {
  it("stop confirms, then calls SetEnvironmentRunState SUSPENDED", async () => {
    wrap(<EnvLifecycleControls environmentId="env_1" envName="prod" status={status("running")} />);
    await userEvent.click(screen.getByTestId("env-action-stop"));
    expect(setEnvironmentRunState).not.toHaveBeenCalled();
    expect(screen.getByTestId("stop-environment-dialog").textContent).toContain("Start brings it back.");
    expect(screen.getByTestId("stop-environment-storage-note").textContent).toContain("Storage keeps billing while it is stopped");
    await userEvent.click(screen.getByTestId("stop-environment-confirm"));
    await waitFor(() => expect(setEnvironmentRunState).toHaveBeenCalledWith("env_1", "suspended"));
  });

  it("tells an owner without an email, before the stop, that a start needs one", async () => {
    org.role = "owner";
    useAuthStore.setState({ user: { id: "u1", is_anonymous: true } as never });
    wrap(<EnvLifecycleControls environmentId="env_1" envName="prod" status={status("running")} />);
    await userEvent.click(screen.getByTestId("env-action-stop"));
    expect(screen.getByTestId("stop-needs-email")).toHaveTextContent("you need to add one before you can start it again");
    expect(screen.getByTestId("stop-environment-confirm")).toBeEnabled();
  });

  it("says nothing about an email to a member", async () => {
    org.role = "member";
    useAuthStore.setState({ user: { id: "u1", is_anonymous: true } as never });
    wrap(<EnvLifecycleControls environmentId="env_1" envName="prod" status={status("running")} />);
    await userEvent.click(screen.getByTestId("env-action-stop"));
    expect(screen.getByTestId("stop-environment-dialog")).toBeInTheDocument();
    expect(screen.queryByTestId("stop-needs-email")).toBeNull();
  });

  it("shows Start when every workload is stopped, and a billing refusal inline", async () => {
    setEnvironmentRunState.mockRejectedValue(
      new ConnectError("no active compute plan; to resume: subscribe", Code.FailedPrecondition)
    );
    wrap(<EnvLifecycleControls environmentId="env_1" envName="prod" status={status("suspended", "suspended")} />);
    expect(screen.queryByTestId("env-action-stop")).toBeNull();
    await userEvent.click(screen.getByTestId("env-action-start"));
    await waitFor(() => expect(setEnvironmentRunState).toHaveBeenCalledWith("env_1", "running"));
    const refusal = await screen.findByTestId("env-start-refused");
    expect(refusal.textContent).toContain("no active compute plan; to resume: subscribe");
  });

  it("says before a stop and before a start that older restore points go, only with a database", async () => {
    const withDatabase = (runState: "running" | "suspended", observed: string): CloudEnvStatus => {
      const s = status(runState, observed);
      s.workloads.push({ name: "shop", deployment_id: "dep_2", tier: "database", declared_run_state: runState, observed_state: observed, verdict: "converged" });
      return s;
    };
    const controls = (s: CloudEnvStatus) => <EnvLifecycleControls environmentId="env_1" envName="prod" status={s} />;

    let view = wrap(controls(withDatabase("running", "ready")));
    expect(screen.queryByTestId("env-start-restore-points")).toBeNull();
    await userEvent.click(screen.getByTestId("env-action-stop"));
    const note = screen.getByTestId("stop-environment-restore-points-note").textContent ?? "";
    expect(note).toContain("deleted when you start it again");
    expect(note).toContain("restore it before you stop");
    view.unmount();

    view = wrap(controls(withDatabase("suspended", "suspended")));
    expect(screen.getByTestId("env-start-restore-points").textContent).toContain("Starting prod deletes its database's restore points");
    view.unmount();

    view = wrap(controls(status("suspended", "suspended")));
    expect(screen.queryByTestId("env-start-restore-points")).toBeNull();
    view.unmount();

    wrap(controls(status("running")));
    await userEvent.click(screen.getByTestId("env-action-stop"));
    expect(screen.queryByTestId("stop-environment-restore-points-note")).toBeNull();
  });

  it.each(["running", "suspended"] as const)("offers neither Start nor Stop while the organization is suspended (declared %s)", (declared) => {
    const suspended = status(declared, "suspended");
    suspended.workloads[0].suspend_reason = "org_suspended";
    suspended.workloads.push({ ...suspended.workloads[0], name: "shop", deployment_id: "dep_2", tier: "database" });
    wrap(<EnvLifecycleControls environmentId="env_1" envName="prod" status={suspended} />);
    expect(screen.queryByTestId("env-action-start")).toBeNull();
    expect(screen.queryByTestId("env-start-restore-points")).toBeNull();
    expect(screen.queryByTestId("env-action-stop")).toBeNull();
  });

  it("delete requires the typed name and states the data caveat", async () => {
    wrap(<EnvLifecycleControls environmentId="env_1" envName="prod" status={status("running")} />);
    await userEvent.click(screen.getByTestId("env-danger-menu"));
    await userEvent.click(await screen.findByTestId("env-action-delete"));
    const note = screen.getByTestId("delete-environment-data-note").textContent ?? "";
    expect(note).toContain("deleted with it, data included");
    expect(note).toContain("cannot be undone");
    expect(note).toContain("Keep data");
    expect(screen.getByTestId("delete-environment-dialog").textContent).toContain("forge env deploy prod");

    const confirm = screen.getByTestId("delete-environment-confirm") as HTMLButtonElement;
    expect(confirm.disabled).toBe(true);
    // Destroying the data is an explicit choice: nothing is preselected.
    await userEvent.click(screen.getByTestId("delete-environment-data-delete"));
    expect(confirm.disabled).toBe(true);
    await userEvent.type(screen.getByTestId("delete-environment-confirm-input"), "pro");
    expect(confirm.disabled).toBe(true);
    await userEvent.type(screen.getByTestId("delete-environment-confirm-input"), "d");
    expect(confirm.disabled).toBe(false);
    await userEvent.click(confirm);
    await waitFor(() => expect(deleteEnvironment).toHaveBeenCalledWith("env_1", { keepData: false }));
  });
});

