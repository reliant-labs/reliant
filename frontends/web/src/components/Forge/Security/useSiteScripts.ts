// Copyright (c) 2026 Reliant Labs

import { useMemo } from "react";

import { useReleaseSboms } from "@/hooks/vulnerability-queries";
import type { EnvVulnSummary } from "@/services/controlPlane/vulnerabilities/types";

import { deployedEnvs, envVouchedClean, siteScripts, totalFindings, type SiteScripts } from "./vulnModel";

const NO_ENVS: readonly EnvVulnSummary[] = [];

/**
 * By release version: whether a release about to be called clean leaves a
 * site's scripts unchecked. The summary has no SBOM sources, so each such
 * release is read (useReleaseSboms, shared with the pages that list SBOMs);
 * one with findings, or not fully scanned, is never called clean and is not
 * read. The map is the same object until an answer changes.
 */
export function useSiteScripts(project: string, envs: readonly EnvVulnSummary[] = NO_ENVS, databaseStale = false): ReadonlyMap<string, SiteScripts> {
  const releases = useMemo(() => {
    const deployed = deployedEnvs(envs);
    const clean = new Set(deployed.filter((env) => envVouchedClean(env, databaseStale) && totalFindings(env.counts) === 0).map((env) => env.releaseVersion));
    // Read through the first environment that runs it, as the other pages do, so the answer is shared.
    return [...clean].map((version) => ({ version, environmentId: deployed.find((env) => env.releaseVersion === version)?.environmentId }));
  }, [envs, databaseStale]);
  const states = useReleaseSboms(project, releases)
    .map((read) => siteScripts(read))
    .join("|");
  return useMemo(() => {
    const each = states.split("|") as SiteScripts[];
    return new Map(releases.map((release, index) => [release.version, each[index]!]));
  }, [releases, states]);
}
