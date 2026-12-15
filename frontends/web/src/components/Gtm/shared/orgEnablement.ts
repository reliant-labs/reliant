// Copyright (c) 2026 Reliant Labs

/**
 * GTM's self-serve switch for the tab's org: GtmService.GetGtmOrgEnablement.
 * Settings › Features (the switch, for an org's owners and admins) and its
 * nav row (`SettingsNavAccess.gtmSwitch`) ask this one hook.
 *
 * The server decides everything: whether this deployment offers the switch
 * (`selfServe`, GTM_ALL_ORGS), whether the org turned GTM on, and whether the
 * org has GTM regardless (`onByDeployment`, the deployment's allowlist). It
 * fails closed: while loading, on an error and with no org, the switch is
 * not offered.
 */

import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { useContext } from "react";

import type { GtmOrgEnablement } from "@/gen/reliant/v1/gtm_pb";
import { gtmServiceQueries } from "@/hooks/gtm-service-hooks_gen";
import { useOrgScope } from "@/lib/orgScope";
import { queryClient as appQueryClient } from "@/lib/query-client";

export interface GtmOrgSwitch {
  /** This deployment lets an org's owners and admins turn GTM on. False while loading and on an error. */
  selfServe: boolean;
  /** The server's answer, once there is one. */
  enablement: GtmOrgEnablement | null;
  loading: boolean;
  error: unknown;
  orgId: string | null;
}

const SWITCH_STALE_MS = 60_000;

/** The tab's org's GTM switch. `ask: false` asks nothing (a nav off the Settings pages). */
export function useGtmOrgSwitch({ ask = true }: { ask?: boolean } = {}): GtmOrgSwitch {
  const client = useContext(QueryClientContext) ?? appQueryClient;
  const org = useOrgScope();
  const orgId = org.ready ? org.orgId : null;
  const asking = ask && orgId !== null;
  const q = useQuery(
    gtmServiceQueries.getGtmOrgEnablement(
      { orgId: orgId ?? "" },
      { enabled: asking, staleTime: SWITCH_STALE_MS, refetchOnWindowFocus: false, retry: false },
    ),
    client,
  );
  const enablement = asking && q.isSuccess ? (q.data.enablement ?? null) : null;
  return {
    selfServe: enablement?.selfServe === true,
    enablement,
    loading: asking && q.isPending,
    error: asking ? q.error : null,
    orgId,
  };
}
