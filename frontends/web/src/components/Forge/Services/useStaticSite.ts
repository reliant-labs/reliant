// Copyright (c) 2026 Reliant Labs

/**
 * The reads behind a static site's hosting sections (Site insights R3):
 *
 *   useStaticSite(target)              GetStaticSite: hostnames, release, usage
 *                                      against the free allowance, configuration
 *   useStaticSiteTraffic(target, range) GetStaticSiteTraffic: the CDN series and
 *                                      totals over 24h / 7d / 30d
 *   useTrafficRange()                  the range the traffic section reads, back
 *                                      to the default whenever the org changes
 *
 * Both reads act in the console's org (lib/orgScope, as GetStatus does: the
 * same authority) and go through the generated StaticSiteService hooks, so the
 * demo's and the sample tour's transport scope answers them like any other.
 *
 * Org isolation: a generated hook's key is its request, and every request here
 * names the org (`orgRequest`), so one org's answer is never cached under
 * another's key. The traffic read keeps its previous answer only within one org
 * (`keepPreviousInOrg`), so after an org switch the section shows its loading
 * state until the new org's answer arrives, never the previous org's data.
 */

import { useCallback, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";

import { useGetStaticSite, useGetStaticSiteTraffic } from "@/hooks/controlplane/static-site-service-hooks_gen";
import { keepPreviousInOrg, orgRequest, useOrgScope } from "@/lib/orgScope";

import { DEFAULT_TRAFFIC_RANGE, TRAFFIC_RANGE_WIRE, trafficView, type TrafficRange } from "./staticSiteModel";

/** One hosted static site: the environment serving it and the frontend's name. */
export interface StaticSiteTarget {
  envId: string;
  frontend: string;
}

/** Codes on which asking again cannot change the answer. */
const FINAL: ReadonlySet<Code> = new Set([Code.PermissionDenied, Code.Unauthenticated, Code.Unimplemented, Code.NotFound, Code.FailedPrecondition, Code.InvalidArgument]);

function retry(failureCount: number, error: unknown): boolean {
  if (error instanceof ConnectError && FINAL.has(error.code)) return false;
  return failureCount < 1;
}

/** GetStaticSite's request for `target` in `orgId`: its query key, so the key names the org. */
export function staticSiteRequest(target: StaticSiteTarget | null, orgId: string | null) {
  return orgRequest({ environmentId: target?.envId ?? "", frontend: target?.frontend ?? "" }, orgId);
}

/** GetStaticSiteTraffic's request for `target` over `range` in `orgId`: its query key, naming the org. */
export function staticSiteTrafficRequest(target: StaticSiteTarget | null, range: TrafficRange, orgId: string | null) {
  return orgRequest({ environmentId: target?.envId ?? "", frontend: target?.frontend ?? "", range: TRAFFIC_RANGE_WIRE[range] }, orgId);
}

/** GetStaticSite for `target` (null: nothing to read, e.g. an environment the console does not list). */
export function useStaticSite(target: StaticSiteTarget | null) {
  const org = useOrgScope();
  return useGetStaticSite(staticSiteRequest(target, org.orgId), {
    enabled: !!target?.envId && org.ready,
    staleTime: 30_000,
    retry,
  });
}

/** GetStaticSiteTraffic for `target` over `range`, as the charts read it (staticSiteModel.trafficView). */
export function useStaticSiteTraffic(target: StaticSiteTarget | null, range: TrafficRange) {
  const org = useOrgScope();
  return useGetStaticSiteTraffic(staticSiteTrafficRequest(target, range, org.orgId), {
    enabled: !!target?.envId && org.ready,
    placeholderData: keepPreviousInOrg(org.orgId),
    select: trafficView,
    staleTime: 60_000,
    retry,
  });
}

/**
 * The traffic section's range, chosen in the org it was chosen in: once the
 * org changes it reads as the default again, at the same render as the new
 * org's keys (derived, not reset in an effect, so no render pairs the new org
 * with the old choice).
 */
export function useTrafficRange(): [TrafficRange, (range: TrafficRange) => void] {
  const { orgId } = useOrgScope();
  const [chosen, setChosen] = useState<{ orgId: string | null; range: TrafficRange }>({ orgId, range: DEFAULT_TRAFFIC_RANGE });
  const setRange = useCallback((range: TrafficRange) => setChosen({ orgId, range }), [orgId]);
  return [chosen.orgId === orgId ? chosen.range : DEFAULT_TRAFFIC_RANGE, setRange];
}

/** Why a hosting read has no answer, in words the section shows; null when the error says nothing a person can act on. */
export function hostingReadProblem(error: unknown, what: "site" | "traffic"): string | null {
  if (!(error instanceof ConnectError)) return null;
  switch (error.code) {
    case Code.Unimplemented:
      return what === "traffic" ? "Traffic metrics arrive with the next control-plane release." : "Hosting details arrive with the next control-plane release.";
    case Code.PermissionDenied:
    case Code.Unauthenticated:
      return "Reading this needs deploy access in this organization.";
    case Code.FailedPrecondition:
      return "Claim this site to see its hosting details.";
    case Code.NotFound:
      return "The control plane does not know this site in this environment.";
    default:
      return null;
  }
}
