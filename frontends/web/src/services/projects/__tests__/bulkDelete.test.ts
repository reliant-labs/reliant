// Copyright (c) 2026 Reliant Labs

/** Bulk delete's pure rules: who can delete which row, the confirmation, the bounded fan-out, and the results in words. */

import { describe, expect, it } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { SAMPLE_APP } from "@/components/Forge/Sample/sampleApp";
import { DELETE_APP_NEEDS_ADMIN } from "@/services/forge/appDeletion";
import { create } from "@bufbuild/protobuf";

import { HostedAppsState, ProjectSchema } from "@/gen/reliant/v1/project_pb";

import {
  SAMPLE_APP_NOT_DELETABLE,
  batchBeginReason,
  batchDeleteReason,
  batchesOf,
  SHARED_PROJECT_NOT_DELETABLE,
  bulkSelectionOf,
  bulkSummary,
  confirmationAccepted,
  deleteBlockOf,
  failureReason,
  forEachBounded,
  retryTargets,
  type BulkOutcome,
  type BulkTarget,
} from "../bulkDelete";
import { catalogFromResponse, listCatalog, type WireHostedApp } from "../catalog";

function hosted(name: string): WireHostedApp {
  return { name, createdAt: "2026-01-01T00:00:00Z", environments: [], hasStaticSite: false, sources: [], warning: "" };
}

function catalog() {
  const project = (id: string, viewerAccess = false) => ({
    project: create(ProjectSchema, { id, name: id, path: `/p/${id}`, viewerAccess }),
    repos: [],
    apps: [],
    checkouts: [],
  });
  return catalogFromResponse({
    orgId: "org-1",
    hostedAppsState: HostedAppsState.OK,
    projects: [project("mine"), project("theirs", true)],
    unlinkedApps: [hosted("ledger"), hosted(SAMPLE_APP)],
  });
}

const rowOf = (key: string) => catalog().rows.find((r) => r.key === key)!;

describe("deleteBlockOf", () => {
  it("lets you delete your own project, never one shared with you", () => {
    expect(deleteBlockOf(rowOf("mine"), "member")).toBeNull();
    expect(deleteBlockOf(rowOf("theirs"), "admin")).toBe(SHARED_PROJECT_NOT_DELETABLE);
  });

  it("leaves an app-only row to owners and admins, deferring to the server when the role is unknown", () => {
    expect(deleteBlockOf(rowOf("app:ledger"), "member")).toBe(DELETE_APP_NEEDS_ADMIN);
    expect(deleteBlockOf(rowOf("app:ledger"), "admin")).toBeNull();
    expect(deleteBlockOf(rowOf("app:ledger"), "unknown")).toBeNull();
  });

  it("never deletes the tour's sample app", () => {
    expect(deleteBlockOf(rowOf(`app:${SAMPLE_APP}`), "admin")).toBe(SAMPLE_APP_NOT_DELETABLE);
  });
});

describe("bulkSelectionOf", () => {
  it("puts projects before apps and names what it leaves out", () => {
    const listed = listCatalog(catalog(), { pinned: new Set(), hidden: new Set() });
    const { deletable, blocked } = bulkSelectionOf(listed, "member");
    expect(deletable.map((t) => [t.kind, t.id])).toEqual([["project", "mine"]]);
    expect(blocked.map((b) => b.entry.row.key).sort()).toEqual(["app:ledger", `app:${SAMPLE_APP}`, "theirs"]);
    const admin = bulkSelectionOf(listed, "admin");
    expect(admin.deletable.map((t) => t.key)).toEqual(["mine", "app:ledger"]);
    expect(admin.deletable[1]).toEqual({ key: "app:ledger", name: "ledger", kind: "app", id: "ledger" });
  });
});

describe("confirmationAccepted", () => {
  it("takes the count or the word delete, nothing else", () => {
    expect(confirmationAccepted("12", 12)).toBe(true);
    expect(confirmationAccepted(" Delete ", 12)).toBe(true);
    expect(confirmationAccepted("11", 12)).toBe(false);
    expect(confirmationAccepted("", 12)).toBe(false);
    expect(confirmationAccepted("delete", 0)).toBe(false);
  });
});

describe("forEachBounded", () => {
  it("never runs more than the limit at once, and runs every item even when some throw", async () => {
    let inFlight = 0;
    let peak = 0;
    const seen: number[] = [];
    const items = Array.from({ length: 11 }, (_, i) => i);
    await forEachBounded(items, 4, async (i) => {
      inFlight += 1;
      peak = Math.max(peak, inFlight);
      await new Promise((resolve) => setTimeout(resolve, 1));
      inFlight -= 1;
      seen.push(i);
      if (i % 3 === 0) throw new Error("boom");
    });
    expect(peak).toBe(4);
    expect(seen.sort((a, b) => a - b)).toEqual(items);
  });
});

describe("the results", () => {
  const targets: BulkTarget[] = Array.from({ length: 53 }, (_, i) => ({ key: `p${i}`, name: `p${i}`, kind: "project", id: `p${i}` }));

  it("reads 52 deleted, 1 failed with its reason", () => {
    const outcomes: Record<string, BulkOutcome> = Object.fromEntries(targets.map((t) => [t.key, { status: "deleted" }]));
    outcomes.p7 = { status: "failed", reason: "project not found" };
    expect(bulkSummary(targets, outcomes)).toBe("52 deleted, 1 failed: project not found");
    expect(retryTargets(targets, outcomes).map((t) => t.key)).toEqual(["p7"]);
  });

  it("counts several failures, skips and what is still running", () => {
    const outcomes: Record<string, BulkOutcome> = {
      p0: { status: "failed", reason: "a" },
      p1: { status: "failed", reason: "b" },
      p2: { status: "skipped", reason: "no code" },
      p3: { status: "deleted" },
      p4: { status: "running" },
    };
    expect(bulkSummary(targets.slice(0, 5), outcomes)).toBe("1 deleted, 2 failed, 1 skipped, 1 in progress");
    expect(retryTargets(targets.slice(0, 5), outcomes).map((t) => t.key)).toEqual(["p0", "p1", "p2"]);
  });

  it("puts a refusal in the server's words", () => {
    expect(failureReason(new ConnectError("project is not yours", Code.PermissionDenied))).toBe("project is not yours");
    expect(failureReason(new Error("offline"))).toBe("offline");
    expect(failureReason("?")).toBe("The request failed.");
  });
});

describe("the batch step-up", () => {
  const refusal = (reason: string) => new ConnectError("refused", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": reason }));

  it("tells a batch that no longer covers the app from a protected environment", () => {
    expect(batchDeleteReason(refusal("app_batch_step_up_required"))).toMatch(/no longer covers it/);
    expect(batchDeleteReason(refusal("step_up_required"))).toMatch(/protected environments/);
    expect(batchDeleteReason(new ConnectError("nope", Code.PermissionDenied))).toContain(DELETE_APP_NEEDS_ADMIN);
  });

  it("puts a whole-batch refusal in the server's words", () => {
    expect(batchBeginReason(new ConnectError("app theirs", Code.NotFound))).toBe("app theirs");
  });

  it("splits the apps into codes of at most 100", () => {
    const apps = Array.from({ length: 205 }, (_, i) => i);
    expect(batchesOf(apps).map((b) => b.length)).toEqual([100, 100, 5]);
    expect(batchesOf([])).toEqual([]);
  });
});
