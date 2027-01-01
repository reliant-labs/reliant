// @vitest-environment node
// Copyright (c) 2025 Reliant Labs

import { describe, expect, it } from "vitest";

import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";
import { toCloudEnvStatus } from "@/services/forge/cloudEnvs";
import type { LiveEnv } from "@/services/forge/live";
import type { ForgeHostedWorkload } from "@/services/forge/topology";
import { DeploySuspendReason } from "@/gen/controlplane/controlplane/v1/deploy_pb";

import { envHeadline } from "../EnvPage/envHeadline";
import { databaseHoldFor, runStateOf, wakeBlockedReason } from "../runStateVocabulary";

const wl = (over: Partial<ForgeHostedWorkload>): ForgeHostedWorkload => ({
  name: "api",
  declared_run_state: "running",
  observed_state: "suspended",
  ...over,
});

describe("runStateOf with a reported suspend reason", () => {
  it("owner → Stopped by you, even with a stale last_error", () => {
    const v = runStateOf(wl({ declared_run_state: "suspended", suspend_reason: "owner", last_error: "x" }));
    expect(v).toMatchObject({ kind: "stopped", label: "Stopped by you" });
  });

  it("reports missing Reliant Cloud billing without requiring a machine purchase", () => {
    const v = runStateOf(wl({ suspend_reason: "no_compute_plan" }));
    expect(v.kind).toBe("billing");
    expect(v.label).toBe("Suspended — Reliant Cloud billing required");
    expect(v.detail).toContain("Set up Reliant Cloud billing to run it again");
  });

  it("billing_lapsed → billing label telling the user to settle the invoice, with no error needed", () => {
    const v = runStateOf(wl({ suspend_reason: "billing_lapsed", last_error: "" }));
    expect(v.kind).toBe("billing");
    expect(v.detail).toContain("Settle the invoice in Billing");
    expect(v.detail).not.toContain("Set up Reliant Cloud billing");
  });

  it("claimable_expired → expired (unclaimed), telling the user to claim it, not to press Start", () => {
    const v = runStateOf(wl({ declared_run_state: "suspended", suspend_reason: "claimable_expired" }));
    expect(v).toMatchObject({ kind: "expired", label: "Expired (unclaimed)" });
    expect(v.detail).toContain("Claim it");
    expect(v.label).not.toContain("Stopped by you");
  });

  it("claimable_expired stays expired even if declared running (a start cannot revive it)", () => {
    expect(runStateOf(wl({ declared_run_state: "running", suspend_reason: "claimable_expired" })).kind).toBe("expired");
  });

  for (const declared of ["running", "suspended"]) {
    it(`org_suspended → its organization's suspension, never the owner's stop or billing (declared ${declared})`, () => {
      const v = runStateOf(wl({ declared_run_state: declared, suspend_reason: "org_suspended", last_error: "x" }));
      expect(v).toMatchObject({ kind: "org-suspended", label: "Suspended — organization" });
      expect(v.detail).toContain("runs again when the suspension ends");
      expect(wakeBlockedReason([wl({ declared_run_state: "running", suspend_reason: "org_suspended" })])).toContain("organization is suspended");
    });
  }

  it("org_suspended holds a database, and names what ends it", () => {
    expect(databaseHoldFor("org_suspended")).toMatchObject({ kind: "held", status: "Held — organization" });
  });

  it("appends the platform's own words when it gave any", () => {
    const v = runStateOf(wl({ suspend_reason: "billing_lapsed", last_error: "grace ended" }));
    expect(v.detail).toContain("Platform says: grace ended");
  });

  it("billing outranks a declared stop (the owner cannot clear it by pressing Start)", () => {
    const v = runStateOf(wl({ declared_run_state: "suspended", suspend_reason: "billing_lapsed" }));
    expect(v.kind).toBe("billing");
  });

  it("an owner reason after the owner already started again reads as starting", () => {
    const v = runStateOf(wl({ declared_run_state: "running", suspend_reason: "owner" }));
    expect(v.kind).toBe("starting");
  });
});

describe("runStateOf: asleep (scale-to-zero) is its own state", () => {
  it("sleeping → Asleep, wakes on the next request, with the idle reason", () => {
    const v = runStateOf(wl({ suspend_reason: "sleeping" }));
    expect(v).toMatchObject({ kind: "asleep", label: "Asleep — wakes on the next request" });
    expect(v.detail).toContain("Nothing used it for its idle window");
    expect(v.detail).not.toContain("billing");
    expect(v.label).not.toContain("Stopped");
  });

  it("is never read as billing, even with a stale last_error", () => {
    expect(runStateOf(wl({ suspend_reason: "sleeping", last_error: "old error" })).kind).toBe("asleep");
  });

  it("an owner's stop of a sleeping workload reads as stopping until the platform reports it", () => {
    expect(runStateOf(wl({ declared_run_state: "suspended", suspend_reason: "sleeping" })).kind).toBe("stopping");
  });
});

describe("runStateOf falls back to inference when the reason is unspecified", () => {
  for (const reason of [undefined, "unspecified"]) {
    it(`reason=${reason}: declared suspended + observed suspended is the owner's stop`, () => {
      expect(runStateOf(wl({ declared_run_state: "suspended", suspend_reason: reason })).kind).toBe("stopped");
    });
    it(`reason=${reason}: declared running + suspended + error is billing (today's guess)`, () => {
      const v = runStateOf(wl({ suspend_reason: reason, last_error: "no plan" }));
      expect(v.kind).toBe("billing");
      expect(v.label).toBe("Suspended — billing");
    });
    it(`reason=${reason}: declared running + suspended, no error is a start in flight`, () => {
      expect(runStateOf(wl({ suspend_reason: reason })).kind).toBe("starting");
    });
  }
});

describe("envHeadline with a reported suspend reason", () => {
  const live = { observed: { state: "converged" }, holds: [] } as unknown as LiveEnv;
  const status = (w: ForgeHostedWorkload[]): CloudEnvStatus => ({ verdict: "converged", workloads: w, currentPromotion: null });

  it("shows the exact billing fix as a problem", () => {
    const line = envHeadline(live, status([wl({ suspend_reason: "no_compute_plan" })]));
    expect(line).toMatchObject({ tone: "problem", text: "Suspended — Reliant Cloud billing required" });
    expect(line.detail).toContain("Set up Reliant Cloud billing to run it again");
  });

  it("billing lapse beats a whole-environment owner stop", () => {
    const line = envHeadline(live, status([wl({ declared_run_state: "suspended", suspend_reason: "billing_lapsed" })]));
    expect(line).toMatchObject({ tone: "problem", text: "Suspended — billing" });
    expect(line.detail).toContain("Settle the invoice in Billing");
  });

  it("an expired unclaimed preview is a problem that names the claim, not 'Stopped by you'", () => {
    const line = envHeadline(live, status([wl({ declared_run_state: "suspended", suspend_reason: "claimable_expired" })]));
    expect(line).toMatchObject({ tone: "problem", text: "Expired (unclaimed)" });
    expect(line.detail).toContain("Claim it");
  });

  it("an environment whose compute is all asleep says it wakes on the next request, quietly", () => {
    const line = envHeadline(
      live,
      status([wl({ suspend_reason: "sleeping" }), wl({ name: "worker", suspend_reason: "sleeping" }), wl({ name: "web", tier: "static", observed_state: "ready" })]),
    );
    expect(line).toMatchObject({ tone: "quiet", text: "Asleep — wakes on the next request" });
    expect(line.detail).toContain("idle window");
  });

  it("one sleeping workload beside a running one does not call the environment asleep", () => {
    const released = { ...live, release: "v1.8.3", declared: true } as LiveEnv;
    const line = envHeadline(released, status([wl({ suspend_reason: "sleeping" }), wl({ name: "worker", observed_state: "ready" })]));
    expect(line.text).toMatch(/^Running/);
  });

  it("billing still outranks sleep", () => {
    const line = envHeadline(live, status([wl({ suspend_reason: "sleeping" }), wl({ name: "worker", suspend_reason: "billing_lapsed" })]));
    expect(line).toMatchObject({ tone: "problem", text: "Suspended — billing" });
  });

  it("owner reason is Stopped by you", () => {
    const line = envHeadline(live, status([wl({ declared_run_state: "suspended", suspend_reason: "owner" })]));
    expect(line).toMatchObject({ tone: "quiet", text: "Stopped by you" });
  });
});

describe("toCloudEnvStatus maps the wire enum", () => {
  const msg = (r: DeploySuspendReason | number) =>
    ({
      deployments: [{ deployment: { id: "d", name: "api", observed: { suspendReason: r } } }],
    }) as unknown as Parameters<typeof toCloudEnvStatus>[0];
  const cases: [DeploySuspendReason | number, string][] = [
    [DeploySuspendReason.CLAIMABLE_EXPIRED, "claimable_expired"],
    [DeploySuspendReason.SLEEPING, "sleeping"],
    [DeploySuspendReason.ORG_SUSPENDED, "org_suspended"],
    [99, "unspecified"],
    [DeploySuspendReason.OWNER, "owner"],
    [DeploySuspendReason.NO_COMPUTE_PLAN, "no_compute_plan"],
    [DeploySuspendReason.BILLING_LAPSED, "billing_lapsed"],
    [DeploySuspendReason.UNSPECIFIED, "unspecified"],
  ];
  for (const [wire, want] of cases) {
    it(`${DeploySuspendReason[wire] ?? wire} → ${want}`, () => {
      expect(toCloudEnvStatus(msg(wire)).workloads[0].suspend_reason).toBe(want);
    });
  }
});
