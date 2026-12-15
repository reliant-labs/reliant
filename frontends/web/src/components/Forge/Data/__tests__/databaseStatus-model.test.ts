// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { ManagedDatabasePhase, ManagedDatabaseSchema } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import { databaseLiveStatus } from "../databaseStatus-model";

describe("databaseLiveStatus (a database card's Live status)", () => {
  it("says Ready, with since when and the engine on hover", () => {
    const status = databaseLiveStatus(
      create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.READY, readyAt: timestampFromMs(Date.parse("2026-11-01T10:00:00Z")), postgresVersion: "16", instances: 2, storageGibBound: 20 })
    );
    expect(status).toMatchObject({ tone: "success", label: "Ready", busy: false });
    expect(status.detail).toMatch(/^Ready since .+\. Postgres 16, 2 instances, 20 GiB each\.$/);
  });

  it("names a database that is not serving, with the operator's reason", () => {
    expect(databaseLiveStatus(create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.DEGRADED, message: "1 of 2 instances ready" }))).toEqual({
      tone: "warning",
      label: "Degraded",
      busy: false,
      detail: "1 of 2 instances ready",
    });
    expect(databaseLiveStatus(create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.FAILED })).tone).toBe("danger");
  });

  it("spins while the database is mid-change, and is Unknown from a server that does not say", () => {
    expect(databaseLiveStatus(create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.PROVISIONING }))).toMatchObject({ label: "Provisioning", busy: true });
    expect(databaseLiveStatus(create(ManagedDatabaseSchema, { phase: ManagedDatabasePhase.DELETING }))).toMatchObject({ label: "Deleting", busy: true });
    expect(databaseLiveStatus(create(ManagedDatabaseSchema, {}))).toMatchObject({ tone: "neutral", label: "Unknown", detail: "" });
  });
});
