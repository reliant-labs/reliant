// Copyright (c) 2025 Reliant Labs

import { describe, expect, it } from "vitest";

import { forgeConsoleVulnerabilitiesSearchSchema } from "@/routeSchemas";
import type { EnvVulnSummary, ScanState } from "@/services/controlPlane/vulnerabilities/types";

import type { ArtifactSbom } from "@/services/controlPlane/vulnerabilities/types";

import { activeFilterCount, allSiteScripts, filtersOf, fixLabel, formatEpss, noFindingsWords, pickVulnSearch, releaseTrust, sbomSourceLabel, scopeTrust, siteScripts, untrustedEnvs } from "../vulnModel";

const env = (name: string, scanState: ScanState, overrides: Partial<EnvVulnSummary> = {}): EnvVulnSummary => ({
  environmentId: `env-${name}`,
  environmentName: name,
  releaseId: scanState === "none" ? "" : `rel-${name}`,
  releaseVersion: scanState === "none" ? "" : "v1",
  counts: { critical: 0, high: 0, medium: 0, low: 0, negligible: 0, unknown: 0 },
  kev: 0,
  fixable: 0,
  blocking: 0,
  exempt: 0,
  coverage: scanState === "scanned" || scanState === "stale" ? { artifacts: 2, withSbom: 2, scanned: 2 } : { artifacts: 2, withSbom: 0, scanned: 0 },
  lastScannedMs: scanState === "scanned" || scanState === "stale" ? 1 : null,
  scanState,
  failingSinceMs: null,
  ...overrides,
});

describe("scope trust: unknown is never clean", () => {
  it("is not scanned yet with nothing deployed, nothing with an SBOM, or every scan pending", () => {
    expect(scopeTrust([])).toBe("not-scanned-yet");
    expect(scopeTrust([env("dev", "none")])).toBe("not-scanned-yet");
    expect(scopeTrust([env("prod", "no-sbom"), env("dev", "none")])).toBe("not-scanned-yet");
    expect(scopeTrust([env("prod", "pending")])).toBe("not-scanned-yet");
    // A failed scan with no successful one before it has nothing to show either.
    expect(scopeTrust([env("prod", "failed")])).toBe("not-scanned-yet");
  });

  it("is trusted only when every deployed environment is scanned", () => {
    expect(scopeTrust([env("prod", "scanned"), env("dev", "none")])).toBe("trusted");
    expect(scopeTrust([env("prod", "scanned"), env("staging", "stale")])).toBe("partial");
    expect(scopeTrust([env("prod", "scanned"), env("staging", "pending")])).toBe("partial");
    expect(scopeTrust([env("prod", "failed", { lastScannedMs: 5 })])).toBe("partial");
    expect(scopeTrust([env("prod", "no-sbom", { coverage: { artifacts: 3, withSbom: 2, scanned: 2 } })])).toBe("partial");
    // "scanned" with coverage short of every artifact, or over a stale database, is not a clean bill.
    expect(scopeTrust([env("prod", "scanned", { coverage: { artifacts: 3, withSbom: 3, scanned: 2 } })])).toBe("partial");
    expect(scopeTrust([env("prod", "scanned", { coverage: { artifacts: 0, withSbom: 0, scanned: 0 }, lastScannedMs: 1 })])).toBe("partial");
    expect(scopeTrust([env("prod", "scanned")], true)).toBe("partial");
    expect(untrustedEnvs([env("prod", "scanned"), env("staging", "stale"), env("dev", "none")]).map((e) => e.environmentName)).toEqual(["staging"]);
  });
});

describe("release trust: an empty release is clean only when its read vouches for it", () => {
  const artifact = (overrides: Partial<ArtifactSbom> = {}): ArtifactSbom => ({
    artifactName: "api",
    sbomDigest: "sha256:ab",
    format: "cyclonedx-json@1.6",
    generator: "syft",
    source: "image",
    referrer: "",
    componentCount: 3,
    scanState: "scanned",
    lastScannedMs: 1,
    scanError: "",
    ...overrides,
  });
  const current = { stale: false };

  it("waits for a missing read, and reports a failed one", () => {
    expect(releaseTrust(undefined)).toBe("loading");
    expect(releaseTrust({ isLoading: true })).toBe("loading");
    expect(releaseTrust({ isLoading: false, isError: true })).toBe("error");
    expect(releaseTrust({ isLoading: false, isError: false })).toBe("unknown");
  });

  it("is unknown for no artifacts, an unscanned one, one without an SBOM or a stale database", () => {
    expect(releaseTrust({ isLoading: false, data: { artifacts: [], database: current } })).toBe("unknown");
    expect(releaseTrust({ isLoading: false, data: { artifacts: [artifact(), artifact({ scanState: "pending" })], database: current } })).toBe("unknown");
    expect(releaseTrust({ isLoading: false, data: { artifacts: [artifact({ sbomDigest: "", scanState: "scanned" })], database: current } })).toBe("unknown");
    expect(releaseTrust({ isLoading: false, data: { artifacts: [artifact()], database: { stale: true } } })).toBe("unknown");
    expect(releaseTrust({ isLoading: false, data: { artifacts: [artifact(), artifact({ artifactName: "web" })], database: current } })).toBe("trusted");
  });
});

describe("the URL's filters", () => {
  it("map one to one onto the request's optional fields", () => {
    expect(filtersOf(undefined, {})).toEqual({});
    expect(filtersOf("env-prod", { release: "v1", severity: "high", fixable: "no", kev: "1", exempt: "1" })).toEqual({
      environmentId: "env-prod",
      releaseVersion: "v1",
      minSeverity: "high",
      fixable: false,
      kev: true,
      includeExempt: true,
    });
  });

  it("read a value that does not fit as absent, in the page and in the route", () => {
    expect(pickVulnSearch({ severity: "urgent", fixable: "maybe", kev: "0", release: "" })).toEqual({});
    expect(pickVulnSearch({ severity: "critical", kev: 1, exempt: "1" })).toEqual({ severity: "critical", kev: "1", exempt: "1" });
    expect(forgeConsoleVulnerabilitiesSearchSchema.parse({ severity: "urgent", fixable: "maybe", kev: 1, release: 2026 })).toEqual({ kev: "1", release: "2026" });
    expect(activeFilterCount({ release: "v1", kev: "1" })).toBe(2);
  });
});

describe("a site's scripts: what a published-site SBOM leaves out", () => {
  const read = (...sources: string[]) => ({ data: { artifacts: sources.map((source) => ({ source }) as ArtifactSbom) } });

  it("is unchecked when any artifact's SBOM was made from published files, and unknown until the read answers", () => {
    expect(siteScripts(read("image", "lockfile"))).toBe("none");
    expect(siteScripts(read("image", "published-site"))).toBe("unchecked");
    expect(siteScripts(undefined)).toBe("reading");
    expect(siteScripts({ error: null })).toBe("reading");
    expect(siteScripts({ error: new Error("down") })).toBe("unread");
    expect(allSiteScripts([])).toBe("none");
    expect(allSiteScripts(["none", "unchecked"])).toBe("unchecked");
    expect(allSiteScripts(["unchecked", "unread"])).toBe("unread");
    expect(allSiteScripts(["unread", "unchecked", "reading"])).toBe("reading");
  });

  it("is said beside no known vulnerabilities, which is not said while it is unknown", () => {
    const clean = env("prod", "scanned");
    expect(noFindingsWords(clean, false, "none")).toBe("no known vulnerabilities");
    expect(noFindingsWords(clean, false, "unchecked")).toBe("no known vulnerabilities · scripts copied into the site not checked");
    for (const scripts of ["reading", "unread", undefined] as const) expect(noFindingsWords(clean, false, scripts)).toBe("nothing found in what was scanned");
    expect(noFindingsWords(clean, true, "none")).toBe("nothing found in what was scanned");
  });
});

describe("words", () => {
  it("labels a lockfile SBOM, a fix and an EPSS", () => {
    expect(sbomSourceLabel("lockfile")).toBe("from lockfile");
    expect(sbomSourceLabel("image")).toBe("from image");
    expect(sbomSourceLabel("published-site")).toBe("from published files");
    expect(fixLabel("fixed", ["1.2.3", "2.0.1"])).toBe("fixed in 1.2.3, 2.0.1");
    expect(fixLabel("wont-fix", [])).toBe("won't be fixed");
    expect(formatEpss(0.004)).toBe("<1%");
    expect(formatEpss(0.94)).toBe("94%");
  });
});
