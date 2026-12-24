// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { Connection, Integration } from "@/hooks/connection-queries";
import type { Trigger } from "@/hooks/trigger-model";
import {
  BRIEF_WORKFLOW,
  briefCron,
  briefConnectionState,
  briefModelOf,
  briefSectionsOf,
  briefTimeOf,
  findBriefTrigger,
  withBriefModel,
  withBriefSections,
  withBriefTime,
  newBriefDefinition,
} from "../dailyBrief";

const schedule = (cron: string[], timezone = "UTC") => ({ cron, timezone, overlap: "skip" as const });

function trigger(id: string, overrides: Partial<Trigger>): Trigger {
  return {
    id,
    name: "x",
    workflow: BRIEF_WORKFLOW,
    enabled: true,
    params: {},
    source: { kind: "schedule", schedule: schedule(["0 8 * * 1-5"]) },
    ...overrides,
  } as Trigger;
}

describe("brief time ↔ cron", () => {
  it("round-trips weekdays and every day", () => {
    expect(briefCron({ time: "07:05", days: "weekdays" })).toBe("5 7 * * 1-5");
    expect(briefCron({ time: "18:30", days: "daily" })).toBe("30 18 * * *");
    expect(briefTimeOf(schedule(["5 7 * * 1-5"], "Asia/Kolkata"))).toEqual({ time: "07:05", days: "weekdays", timezone: "Asia/Kolkata" });
    expect(briefTimeOf(schedule(["30 18 * * *"]))).toEqual({ time: "18:30", days: "daily", timezone: "UTC" });
  });

  it("leaves a schedule it cannot say alone", () => {
    expect(briefTimeOf(schedule(["0 8 * * 1"]))).toBeUndefined();
    expect(briefTimeOf(schedule(["0 8 * * 1-5", "0 9 * * 6"]))).toBeUndefined();
    expect(briefTimeOf({ ...schedule([]), interval: "1h" })).toBeUndefined();
    expect(() => briefCron({ time: "25:00", days: "daily" })).toThrow();
  });

  it("keeps the rest of a stored schedule when the time changes", () => {
    const definition = newBriefDefinition({ projectId: "p", time: { time: "08:00", days: "weekdays", timezone: "UTC" } });
    const stored = { ...definition, source: { kind: "schedule" as const, schedule: { ...schedule(["0 8 * * 1-5"]), catchupWindow: "1h" } } };
    expect(withBriefTime(stored, { time: "06:45", days: "daily", timezone: "America/New_York" }).source).toEqual({
      kind: "schedule",
      schedule: { cron: ["45 6 * * *"], timezone: "America/New_York", overlap: "skip", catchupWindow: "1h", interval: undefined },
    });
  });
});

describe("findBriefTrigger", () => {
  it("prefers the person's own schedule over an activation, and an enabled one over a paused one", () => {
    const activation = trigger("act", { source: { kind: "activation", workflowTrigger: "daily" } });
    const paused = trigger("paused", { enabled: false });
    const mine = trigger("mine", {});
    expect(findBriefTrigger([activation, paused, mine])?.id).toBe("mine");
    expect(findBriefTrigger([activation, paused])?.id).toBe("paused");
    expect(findBriefTrigger([activation])?.id).toBe("act");
  });

  it("ignores other workflows' triggers but follows its own trigger onto a fork", () => {
    expect(findBriefTrigger([trigger("other", { workflow: "my-flow" })])).toBeUndefined();
    expect(findBriefTrigger([trigger("fork", { workflow: "my-brief", name: "Daily brief" })])?.id).toBe("fork");
  });
});

describe("params", () => {
  it("reads the workflow's defaults when the trigger sets none", () => {
    expect(briefModelOf({})).toEqual({ tags: ["flagship"] });
    expect(briefSectionsOf({})).toEqual(["work", "cloud", "prs", "email", "calendar"]);
    expect(briefSectionsOf({ sections: ["email", "bogus"] })).toEqual(["email"]);
  });

  it("stores sections in the workflow's order, keeping any it does not know", () => {
    expect(withBriefSections({}, ["calendar", "cloud", "work"])).toEqual({ sections: ["work", "cloud", "calendar"] });
    expect(withBriefSections({ sections: ["prs", "later", 3] }, ["prs", "cloud"])).toEqual({ sections: ["cloud", "prs", "later"] });
  });

  it("stores a chosen model and drops the param for the default tier", () => {
    expect(withBriefModel({ a: 1 }, { id: "m" })).toEqual({ a: 1, model: { id: "m" } });
    expect(withBriefModel({ model: { id: "m" } }, { tags: ["flagship"] })).toEqual({});
  });
});

describe("briefConnectionState", () => {
  const conn = (integrationId: string, status: Connection["status"], ownerKind = "user") =>
    ({ id: `c_${integrationId}_${status}`, integrationId, status, ownerKind }) as Connection;
  const delegated = { methods: [{ kind: "delegated", available: true }] } as Pick<Integration, "methods">;
  const offHere = { methods: [{ kind: "delegated", available: false }] } as Pick<Integration, "methods">;

  it("reads the person's own connections first", () => {
    expect(briefConnectionState([conn("github", "active")], "github", delegated)).toBe("connected");
    expect(briefConnectionState([conn("github", "needs_reauth")], "github")).toBe("reauth");
    expect(briefConnectionState([conn("github", "active", "org")], "github")).toBe("none");
    expect(briefConnectionState([], "github")).toBe("none");
  });

  it("is delegated when the deployment provides the integration with no connection", () => {
    expect(briefConnectionState([], "github", delegated)).toBe("delegated");
    expect(briefConnectionState([conn("github", "needs_reauth")], "github", delegated)).toBe("delegated");
    expect(briefConnectionState([], "github", offHere)).toBe("none");
  });
});
