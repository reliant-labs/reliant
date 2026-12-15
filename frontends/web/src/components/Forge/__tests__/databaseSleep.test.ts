// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

/**
 * A sleeping managed database (design-db-sleep, D5): how its card, its
 * environment's header, its apps and the data browser say it.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { DeploySuspendReason } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { ManagedDatabasePhase, ManagedDatabaseSchema } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { dataBrowserErrorKind, dataBrowserRetry, dataBrowserRetryDelay, WAKE_RETRIES } from "@/services/controlPlane/observability/errors";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";
import type { LiveEnv } from "@/services/forge/live";
import type { ForgeHostedWorkload } from "@/services/forge/topology";

import { databaseHold, databaseLiveStatus } from "../Data/databaseStatus-model";
import { DATABASE_STATUS_NOTE, mergeLiveState } from "../LiveState/liveStateModel";
import { envHeadline } from "../EnvPage/envHeadline";
import {
  ASLEEP_LABEL,
  asleepWorkloads,
  DATABASE_ASLEEP_LABEL,
  databaseHoldOf,
  databasesBeingWoken,
  runStateOf,
  WAITING_FOR_DATABASE_LABEL,
  waitingForDatabase,
  wakeActionTitle,
  wakeBlockedReason,
} from "../runStateVocabulary";
import { servicesRows } from "../Services/servicesModel";

const WAITING = 'WaitingForDatabase: database "shop" was asleep and is waking up; this workload starts once it accepts connections';

const db = (over: Partial<ForgeHostedWorkload> = {}): ForgeHostedWorkload => ({
  name: "shop",
  tier: "database",
  declared_run_state: "running",
  observed_state: "suspended",
  suspend_reason: "sleeping",
  ...over,
});
const app = (name: string, over: Partial<ForgeHostedWorkload> = {}): ForgeHostedWorkload => ({
  name,
  tier: "backend",
  declared_run_state: "running",
  observed_state: "ready",
  ...over,
});
const waiting = (name: string) => app(name, { observed_state: "progressing", last_error: WAITING });

const live = (): LiveEnv => ({
  id: "env-staging",
  name: "staging",
  project: "shop",
  kind: "persistent",
  declared: false,
  declaredBy: null,
  release: "v3",
  releaseProvenance: null,
  promotedByActor: "ci",
  promotedByUserId: "",
  phase: "unspecified",
  observed: { state: "converged", observedAt: "2026-12-09T11:59:00.000Z" },
  drift: { state: "not-reported" },
  driftDetail: "",
  provenance: "",
  holds: [],
});
const status = (workloads: ForgeHostedWorkload[]): CloudEnvStatus => ({ verdict: "converged", workloads, currentPromotion: null });
const NOW = Date.parse("2026-12-09T12:00:00.000Z");

describe("a sleeping database reads apart from an app's sleep and from a hold", () => {
  it("says it wakes when its app or a query needs it", () => {
    expect(runStateOf(db())).toMatchObject({ kind: "asleep", label: DATABASE_ASLEEP_LABEL });
    expect(DATABASE_ASLEEP_LABEL).toBe("Asleep — wakes when your app or a query needs it");
    expect(runStateOf(app("api", { observed_state: "suspended", suspend_reason: "sleeping" })).label).toBe(ASLEEP_LABEL);
  });

  it("is asleep, or held with what lifts it, never one for the other", () => {
    expect(databaseHoldOf(db())).toMatchObject({ kind: "asleep", status: "Asleep" });
    expect(databaseHoldOf(db({ suspend_reason: "owner", declared_run_state: "suspended" }))).toMatchObject({ kind: "held", status: "Held — stopped" });
    expect(databaseHoldOf(db({ suspend_reason: "billing_lapsed" }))?.line).toContain("Settle the invoice");
    expect(databaseHoldOf(db({ suspend_reason: "owner" }))?.detail).toContain("retrying does not help");
    expect(databaseHoldOf(db({ observed_state: "ready", suspend_reason: "unspecified" }))).toBeNull();
  });

  it("counts toward Wake now, whose hover says the database comes too", () => {
    expect(asleepWorkloads([app("api"), db()]).map((w) => w.name)).toEqual(["shop"]);
    expect(wakeBlockedReason([app("api"), db()])).toBeNull();
    expect(wakeActionTitle("staging", [app("api"), db()])).toContain("its database included (about a minute)");
    expect(wakeActionTitle("staging", [app("api", { observed_state: "suspended", suspend_reason: "sleeping" })])).toBe("Wake staging now instead of on its next request");
  });
});

describe("an app waiting for its database to wake", () => {
  it("reads Waking, in the platform's words", () => {
    expect(waitingForDatabase(waiting("api"))).toBe('Database "shop" was asleep and is waking up; this workload starts once it accepts connections.');
    expect(runStateOf(waiting("api"))).toMatchObject({ kind: "starting", label: WAITING_FOR_DATABASE_LABEL, waitingForDatabase: true });
  });

  it("ignores the reason once the workload is no longer coming up", () => {
    expect(waitingForDatabase(app("api", { last_error: WAITING }))).toBeNull();
    expect(runStateOf(app("api", { observed_state: "progressing" })).label).toBe("Starting…");
  });

  it("tells the database card which database is waking", () => {
    expect([...databasesBeingWoken([waiting("api"), waiting("worker"), db()])]).toEqual(["shop"]);
    expect(databasesBeingWoken([app("api"), db()]).size).toBe(0);
  });

  it("is the Services row's status, over telemetry's rollout", () => {
    const rows = servicesRows({
      workloads: [
        {
          envId: "env-staging",
          envName: "staging",
          workload: "api",
          namespace: "",
          serviceVersion: "",
          replicasObserved: 0,
          restartsInWindow: 0,
          containers: [],
          latestWarning: null,
          kind: "deployment",
          health: "pending",
          healthReason: "Rolling out a new version",
          healthCause: "none",
          healthDetail: "",
          readyReplicas: 0,
          desiredReplicas: 1,
          releaseVersion: "v3",
          releaseBasis: "none",
          pods: [],
          declared: null,
        },
      ],
      jobs: [],
      telemetry: [],
      hosted: new Map([["staging", new Map([["api", waiting("api")], ["shop", db()]])]]),
      envs: [{ name: "staging", release: "v3" }],
      env: "staging",
    });
    expect(rows.find((r) => r.name === "api")?.status).toBe(WAITING_FOR_DATABASE_LABEL);
    // The database is still reported asleep, but an app is waking it.
    expect(rows.find((r) => r.name === "shop")).toMatchObject({ type: "database", status: "Waking", hold: "waking", tone: "neutral" });
  });

  it("keeps a database row's asleep or held status in the live state, where an awake one is not read", () => {
    const input = (shop: ForgeHostedWorkload) => ({
      envs: [{ id: "env-staging", name: "staging", release: "v3", preview: false }],
      env: "staging",
      workloads: [],
      jobs: [],
      telemetry: [],
      hosted: new Map([["staging", new Map([["shop", shop]])]]),
    });
    expect(mergeLiveState(input(db())).rows[0]).toMatchObject({ status: "Asleep", hold: "asleep" });
    expect(mergeLiveState(input(db())).rows[0].statusNote).toBeUndefined();
    expect(mergeLiveState(input(db({ suspend_reason: "billing_lapsed" }))).rows[0]).toMatchObject({ status: "Held — billing", hold: "held" });
    expect(mergeLiveState(input(db({ observed_state: "ready", suspend_reason: "unspecified", verdict: "converged" }))).rows[0].statusNote).toBe(DATABASE_STATUS_NOTE);
  });
});

describe("the environment header", () => {
  it("says Waking while its apps wait for the database", () => {
    expect(envHeadline(live(), status([waiting("api"), db()]), NOW)).toMatchObject({ tone: "progress", text: WAITING_FOR_DATABASE_LABEL });
  });

  it("says a lone sleeping database, when the apps are awake", () => {
    const line = envHeadline(live(), status([app("api"), db()]), NOW);
    expect(line).toMatchObject({ tone: "quiet", text: "Database asleep — wakes when your app or a query needs it" });
    expect(line.detail).toContain("shop:");
  });

  it("adds the minute a sleeping database costs to a sleeping environment", () => {
    const line = envHeadline(live(), status([app("api", { observed_state: "suspended", suspend_reason: "sleeping" }), db()]), NOW);
    expect(line.text).toBe(ASLEEP_LABEL);
    expect(line.detail).toContain("Its database is asleep too");
  });
});

describe("the database card's Live status (GetManagedDatabase.suspend_reason)", () => {
  it("says Asleep over a phase that stays Ready", () => {
    const sleeping = create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.READY, suspendReason: DeploySuspendReason.SLEEPING });
    expect(databaseHold(sleeping)?.kind).toBe("asleep");
    expect(databaseLiveStatus(sleeping)).toMatchObject({ tone: "neutral", label: "Asleep", busy: false });
    expect(databaseLiveStatus(sleeping).detail).toContain("wakes when your app or a query needs it");
  });

  it("says Held for an owner's stop, and Ready from a server that sends no reason", () => {
    expect(databaseLiveStatus(create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.READY, suspendReason: DeploySuspendReason.OWNER })).label).toBe("Held — stopped");
    expect(databaseLiveStatus(create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.READY })).label).toBe("Ready");
  });
});

describe("the data browser's sleep answers", () => {
  const withReason = (code: Code, reason: string, extra: Record<string, string> = {}) =>
    new ConnectError("x", code, new Headers({ "x-forge-error-reason": reason, ...extra }));

  it("names waking, held and asleep by reason, whatever the code", () => {
    expect(dataBrowserErrorKind(withReason(Code.Unavailable, "database_waking"))).toBe("waking");
    expect(dataBrowserErrorKind(withReason(Code.FailedPrecondition, "database_held"))).toBe("held");
    expect(dataBrowserErrorKind(withReason(Code.FailedPrecondition, "database_asleep"))).toBe("asleep");
    expect(dataBrowserErrorKind(new ConnectError("the database is unreachable", Code.Unavailable))).toBe("unavailable");
  });

  it("keeps asking a waking database at the server's pace, and never a held one", () => {
    const waking = withReason(Code.Unavailable, "database_waking", { "retry-after": "10" });
    expect(dataBrowserRetry(0, waking)).toBe(true);
    expect(dataBrowserRetry(WAKE_RETRIES - 1, waking)).toBe(true);
    expect(dataBrowserRetry(WAKE_RETRIES, waking)).toBe(false);
    expect(dataBrowserRetryDelay(1, waking)).toBe(10_000);
    expect(dataBrowserRetry(0, withReason(Code.FailedPrecondition, "database_held"))).toBe(false);
  });
});
