// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { ForgeHostedWorkload } from "@/services/forge/topology";

import { asleepWorkloads, environmentAsleep, wakeBlockedReason, wakeOutcomeText } from "../runStateVocabulary";
import { healthStatusOf, isAsleep } from "../Workloads/health";

const asleep = (name: string, over: Partial<ForgeHostedWorkload> = {}): ForgeHostedWorkload => ({
  name,
  tier: "backend",
  declared_run_state: "running",
  observed_state: "suspended",
  suspend_reason: "sleeping",
  ...over,
});
const running = (name: string, over: Partial<ForgeHostedWorkload> = {}): ForgeHostedWorkload => ({
  name,
  tier: "backend",
  declared_run_state: "running",
  observed_state: "ready",
  ...over,
});

describe("environmentAsleep", () => {
  it("is true when every compute workload is asleep, whatever the static site and database do", () => {
    expect(environmentAsleep([asleep("api"), asleep("worker"), running("web", { tier: "static" }), running("db", { tier: "database" })])).toBe(true);
  });

  it("is false when any compute workload is awake (a paid env that let only one sleep)", () => {
    expect(environmentAsleep([asleep("api"), running("worker")])).toBe(false);
  });

  it("is false with no compute at all: a site alone never sleeps", () => {
    expect(environmentAsleep([running("web", { tier: "static" })])).toBe(false);
    expect(environmentAsleep([])).toBe(false);
  });

  it("asleepWorkloads lists only the sleeping ones", () => {
    expect(asleepWorkloads([asleep("api"), running("worker")]).map((w) => w.name)).toEqual(["api"]);
  });
});

describe("wakeBlockedReason: a wake never lifts a higher hold", () => {
  it("is null when only sleep holds the environment", () => {
    expect(wakeBlockedReason([asleep("api"), asleep("worker"), running("web", { tier: "static" })])).toBeNull();
  });

  it("names the owner's stop and what lifts it", () => {
    const why = wakeBlockedReason([asleep("api"), asleep("worker", { declared_run_state: "suspended", suspend_reason: "owner" })]);
    expect(why).toContain("worker is stopped by you");
    expect(why).toContain("Start it");
  });

  it("counts a declared stop the platform has not confirmed yet (the control plane refuses on the declaration)", () => {
    expect(wakeBlockedReason([asleep("api"), running("worker", { declared_run_state: "suspended" })])).toContain("worker is stopped by you");
  });

  it("names a billing hold with its fix", () => {
    const why = wakeBlockedReason([asleep("api"), asleep("worker", { suspend_reason: "billing_lapsed" })]);
    expect(why).toContain("worker is suspended for billing");
    expect(why).toContain("Settle the invoice");
  });

  it("names an expired unclaimed preview and the claim", () => {
    const why = wakeBlockedReason([asleep("api", { suspend_reason: "claimable_expired" })]);
    expect(why).toContain("unclaimed preview that expired");
    expect(why).toContain("Claim it");
  });
});

describe("wakeOutcomeText", () => {
  it("says the wake is under way, in seconds", () => {
    expect(wakeOutcomeText("staging", { sleeping: true, woken: 3, alreadyWaking: 0, data: false })).toBe("Waking staging. It serves again in a few seconds.");
  });

  it("says about a minute when its databases slept too", () => {
    expect(wakeOutcomeText("staging", { sleeping: true, woken: 3, alreadyWaking: 0, data: true })).toContain("about a minute");
  });

  it("says it was already waking when something else got there first", () => {
    expect(wakeOutcomeText("staging", { sleeping: true, woken: 0, alreadyWaking: 2, data: false })).toMatch(/^staging is already waking\./);
  });

  it("says there was nothing to wake", () => {
    expect(wakeOutcomeText("staging", { sleeping: false, woken: 0, alreadyWaking: 0, data: false })).toBe("Nothing in staging was asleep, so there was nothing to wake.");
  });
});

describe("the observability verdict of a sleeping workload", () => {
  const SLEEPING = "Sleeping: nothing used it for a while, and it wakes on its next visit";

  it("reads Asleep, not Suspended, from control-plane's sleeping reason", () => {
    expect(isAsleep({ health: "suspended", healthReason: SLEEPING })).toBe(true);
    expect(healthStatusOf({ health: "suspended", healthReason: SLEEPING })).toEqual({ tone: "neutral", label: "Asleep" });
  });

  it("an owner's stop or an older control plane stays Suspended", () => {
    expect(healthStatusOf({ health: "suspended", healthReason: "Stopped by its owner" }).label).toBe("Suspended");
    expect(healthStatusOf({ health: "suspended", healthReason: "" }).label).toBe("Suspended");
  });

  it("prefers the structured suspend reason over the wording when the control plane sends one", () => {
    expect(isAsleep({ health: "suspended", healthReason: "", suspendReason: "sleeping" })).toBe(true);
    expect(healthStatusOf({ health: "suspended", healthReason: "Paused for a nap", suspendReason: "sleeping" }).label).toBe("Asleep");
    // The structured reason wins even when the prose would have matched.
    expect(isAsleep({ health: "suspended", healthReason: SLEEPING, suspendReason: "owner" })).toBe(false);
    expect(isAsleep({ health: "suspended", healthReason: SLEEPING, suspendReason: "billing_lapsed" })).toBe(false);
  });

  it("falls back to the wording only when the reason is unspecified (an older control plane)", () => {
    expect(isAsleep({ health: "suspended", healthReason: SLEEPING, suspendReason: "unspecified" })).toBe(true);
    expect(isAsleep({ health: "suspended", healthReason: "Stopped by its owner", suspendReason: "unspecified" })).toBe(false);
  });

  it("only a suspended verdict can be asleep", () => {
    expect(isAsleep({ health: "pending", healthReason: SLEEPING })).toBe(false);
    expect(healthStatusOf({ health: "healthy", healthReason: "" }).label).toBe("Healthy");
  });
});
