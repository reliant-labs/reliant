// Copyright (c) 2025 Reliant Labs

/**
 * The join and the mode gate — the two pure decisions the screen rests on.
 *
 * These are unit tests over plain functions rather than render tests, because
 * what is being pinned is a POLICY, not a layout: which rows exist, and whether
 * the surface may write. A render test would couple those to markup that is
 * expected to keep changing.
 */

import { describe, expect, it } from "vitest";

import type { ForgeSecretsReport } from "@/services/forge/secrets";
import type { ManagedSecretSummary } from "@/services/forge/secretStore";
import {
  joinSecretRows,
  modeSupportsWrite,
  outsideStoreExplanation,
  rowStatusLabel,
  rowStatusVariant,
  surfaceMode,
  tallyRows,
} from "@/services/forge/secretSurface";

function report(provider: string, names: string[]): ForgeSecretsReport {
  return {
    env: "dev",
    provider,
    secrets: names.map((name) => ({
      name,
      present: false,
      declared_by: [{ workload: "admin-server", kind: "service" }],
    })),
  };
}

function summary(overrides: Partial<ManagedSecretSummary> & { name: string }): ManagedSecretSummary {
  return {
    currentVersion: 1,
    oldestVersion: 1,
    maxVersions: 10,
    currentVersionDeleted: false,
    currentVersionDestroyed: false,
    ...overrides,
  };
}

describe("surfaceMode", () => {
  it("treats an external provider as external even when a managed store is reachable", () => {
    // The precedence that matters. forge's declaration decides where the value
    // is read at deploy time, so a reachable managed store must not make an
    // external environment look writable — that would offer a write into a
    // store nothing reads.
    expect(surfaceMode(report("external", ["A"]), true)).toBe("external");
  });

  it("never offers a write for external, file, or unconfigured environments", () => {
    for (const mode of ["external", "file", "none"] as const) {
      expect(modeSupportsWrite(mode)).toBe(false);
    }
    expect(modeSupportsWrite("managed")).toBe(true);
  });

  it("resolves to managed only when forge has no provider AND the store answers", () => {
    expect(surfaceMode(report("none", []), true)).toBe("managed");
    expect(surfaceMode(report("none", []), false)).toBe("none");
  });

  it("keeps a file provider on the file surface, which is read-only from the browser", () => {
    expect(surfaceMode(report("file", ["A"]), true)).toBe("file");
  });
});

describe("joinSecretRows", () => {
  it("marks a declared secret the store has never held as declared-unset", () => {
    // The row the whole module exists to produce: visible from neither source
    // alone, and the one that actually breaks a deploy.
    const rows = joinSecretRows(report("none", ["DATABASE_URL"]), []);
    expect(rows).toHaveLength(1);
    expect(rows[0].origin).toBe("declared-unset");
    expect(rows[0].summary).toBeNull();
  });

  it("marks a stored secret nothing declares as an orphan", () => {
    const rows = joinSecretRows(report("none", []), [summary({ name: "OLD_KEY" })]);
    expect(rows[0].origin).toBe("orphan");
  });

  it("joins a declared secret to its stored record", () => {
    const rows = joinSecretRows(
      report("none", ["API_KEY"]),
      [summary({ name: "API_KEY", currentVersion: 4 })]
    );
    expect(rows[0].origin).toBe("declared");
    expect(rows[0].state).toBe("set");
    expect(rows[0].summary?.currentVersion).toBe(4);
    expect(rows[0].declaredBy[0].workload).toBe("admin-server");
  });

  it("is total over either side being absent", () => {
    // Each backend fails independently; one being down must degrade the
    // screen, not blank it.
    expect(joinSecretRows(null, [summary({ name: "A" })])).toHaveLength(1);
    expect(joinSecretRows(report("none", ["B"]), null)).toHaveLength(1);
    expect(joinSecretRows(null, null)).toEqual([]);
  });

  it("distinguishes a destroyed-to-zero secret from one that was never set", () => {
    // currentVersion 0 is a tombstone — a real row holding nothing — not the
    // same as a secret nobody has created.
    const rows = joinSecretRows(report("none", []), [
      summary({ name: "GONE", currentVersion: 0, currentVersionDestroyed: false }),
    ]);
    expect(rows[0].state).toBe("tombstoned");
  });
});

describe("joinSecretRows when this console could NOT read the store", () => {
  // An empty `managed` list from an unreadable store means "could not look",
  // not "holds nothing". Treating it as the latter painted every declared
  // secret on a hosted-but-never-deployed env as a red "Not set" blocker.
  function hosted(entries: Array<{ name: string; present?: boolean }>): ForgeSecretsReport {
    return {
      env: "prod",
      provider: "hosted",
      secrets: entries.map((e) => ({ ...e, declared_by: [{ workload: "api", kind: "service" }] })),
    };
  }

  it("never reports declared-unset when forge did not observe it either way", () => {
    const [row] = joinSecretRows(hosted([{ name: "DATABASE_URL" }]), [], false);
    expect(row.origin).toBe("declared-unread");
    expect(rowStatusLabel(row)).toBe("Not known");
    expect(rowStatusVariant(row)).not.toBe("danger");
    expect(tallyRows([row])).toMatchObject({ unset: 0, unknown: 1 });
  });

  it("uses forge's own observation: present is Set, missing is still a real Not set", () => {
    const rows = joinSecretRows(
      hosted([
        { name: "A", present: true },
        { name: "B", present: false },
      ]),
      [],
      false
    );
    const byName = Object.fromEntries(rows.map((r) => [r.name, r]));
    expect(byName.A.origin).toBe("declared-present");
    expect(rowStatusLabel(byName.A)).toBe("Set");
    // forge listed the hosted store and did not find B: that IS a blocker.
    expect(byName.B.origin).toBe("declared-unset");
    expect(tallyRows(rows)).toMatchObject({ set: 1, unset: 1, unknown: 0 });
  });

  it("does not trust `present` under an external provider — forge never looked", () => {
    const [row] = joinSecretRows(
      { env: "prod", provider: "external", secrets: [{ name: "X", present: false }] },
      [],
      false
    );
    // Not "Not set" and not "Not known": the declaration says where it lives.
    expect(row.origin).toBe("declared-elsewhere");
    expect(rowStatusLabel(row)).toBe("Provided in-cluster");
  });

  it("keeps the strict join when the store WAS read (the default)", () => {
    const [row] = joinSecretRows(hosted([{ name: "A", present: true }]), []);
    expect(row.origin).toBe("declared-unset");
  });
});

describe("joinSecretRows with a per-secret provider (the declared shape)", () => {
  // The control plane's declared shape carries a provider on every secret,
  // and the store IS readable there. A forge.ExternalSecret such as
  // cert-manager's `cloudflare-api-token` is a Kubernetes Secret provisioned
  // in the cluster: the store holding nothing for it is expected, and it was
  // being painted "Not set" beside a save the store refuses by name.
  const shape: ForgeSecretsReport = {
    env: "prod",
    provider: "hosted",
    secrets: [
      { name: "STRIPE_KEY", provider: "hosted" },
      { name: "cloudflare-api-token", provider: "external" },
      { name: "db-credentials", provider: "rendered" },
    ],
  };

  it("puts a non-store provider's secret outside the store, never declared-unset", () => {
    const rows = joinSecretRows(shape, [], true);
    const byName = Object.fromEntries(rows.map((r) => [r.name, r]));

    expect(byName.STRIPE_KEY.origin).toBe("declared-unset");

    const cf = byName["cloudflare-api-token"];
    expect(cf.origin).toBe("declared-elsewhere");
    expect(cf.provider).toBe("external");
    expect(rowStatusLabel(cf)).toBe("Provided in-cluster");
    expect(rowStatusVariant(cf)).toBe("neutral");

    expect(rowStatusLabel(byName["db-credentials"])).toBe("Local file store");

    expect(tallyRows(rows)).toMatchObject({ total: 3, unset: 1, elsewhere: 2 });
  });

  it("says how to provide an in-cluster secret instead of offering a write", () => {
    const text = outsideStoreExplanation("cloudflare-api-token", "prod", "external");
    expect(text).toMatch(/cannot be set here/);
    expect(text).toMatch(/kubectl create secret generic cloudflare-api-token/);
  });

  it("still shows a store record that shares the name as that record", () => {
    const [row] = joinSecretRows(
      { env: "prod", secrets: [{ name: "SHARED", provider: "external" }] },
      [summary({ name: "SHARED" })]
    );
    expect(row.origin).toBe("declared");
  });
});

describe("rowStatusVariant", () => {
  it("reserves the error variant for declared-unset, the only deploy-blocking state", () => {
    const [unset] = joinSecretRows(report("none", ["NEEDED"]), []);
    expect(rowStatusVariant(unset)).toBe("danger");

    // A soft delete is a deliberate act with an undo. Painting it the same red
    // as a genuine blocker would flatten the one distinction that matters.
    const [deleted] = joinSecretRows(report("none", []), [
      summary({ name: "X", currentVersionDeleted: true }),
    ]);
    expect(rowStatusVariant(deleted)).not.toBe("error");
  });
});

describe("tallyRows", () => {
  it("derives every count from the rows the reader can see", () => {
    const rows = joinSecretRows(report("none", ["SET", "UNSET"]), [
      summary({ name: "SET" }),
      summary({ name: "ORPHAN" }),
      summary({ name: "DELETED", currentVersionDeleted: true }),
    ]);
    const tally = tallyRows(rows);
    expect(tally.total).toBe(4);
    expect(tally.set).toBe(2); // SET and ORPHAN both hold a live version
    expect(tally.unset).toBe(1);
    expect(tally.inactive).toBe(1);
    // ORPHAN and DELETED are both stored-but-undeclared. `orphans` counts
    // origin, not liveness, so a soft-deleted orphan is still an orphan.
    expect(tally.orphans).toBe(2);
  });
});
