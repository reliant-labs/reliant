// Copyright (c) 2026 Reliant Labs

/**
 * Whether the viewer may manage the active org's Engine apps: the nav's
 * Settings › Engine apps row (ShellNavBody → `NavCtx.features.engineApps`,
 * SettingsViewerTab) and the page itself ask this one hook. The forge
 * demo's bundle swaps it for useEngineAppsAccess.demo.ts (no sign-in there).
 *
 * Three things must hold, and it fails closed on each (loading, an error, no
 * org): this build has a client for ServiceAccountService (the API's
 * `available`), the viewer is an admin or owner of the org (their role in
 * ListMyOrganizations), and the org holds the `service_accounts` entitlement
 * (OrganizationService.GetMyOrgEntitlements, which any member may read). The
 * server enforces the last two on every rpc; this only decides what is shown.
 */

import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { useContext } from "react";

import { organizationServiceQueries } from "@/hooks/controlplane/organization-service-hooks_gen";
import { useAuthIdentity } from "@/lib/auth/use-auth";
import { useOrgScope } from "@/lib/orgScope";
import { queryClient as appQueryClient } from "@/lib/query-client";
import { hasControlPlane } from "@/services/controlPlane/config";
import { canAdministerMembers } from "@/services/controlPlane/members";
import { toMyOrgs } from "@/services/controlPlane/orgs";
import { ENGINE_APPS_FEATURE } from "@/services/controlPlane/serviceAccounts";

import { useServiceAccountsApi } from "@/components/Settings/cloud/engineApps/serviceAccountsApiContext";

export interface EngineAppsAccess {
  /** All three hold: show the page and its nav row. False while loading, on error and on no. */
  enabled: boolean;
  /** No answer yet. */
  loading: boolean;
  /** The org asked about; null when there is none (then nothing is enabled). */
  orgId: string | null;
  orgName: string | null;
  /** This build has a client for ServiceAccountService. */
  available: boolean;
  /** The viewer is an admin or owner of the org. */
  isAdmin: boolean;
  /** The org holds the service_accounts entitlement. */
  entitled: boolean;
}

const ACCESS_STALE_MS = 5 * 60_000;

/**
 * The gate for the tab's org. `ask: false` asks nothing and answers "not
 * enabled" (a nav off the Settings pages). Outside a QueryClientProvider (a
 * nav rendered on its own) it reads the app's one client, as useGtmAccess does.
 */
export function useEngineAppsAccess({ ask = true }: { ask?: boolean } = {}): EngineAppsAccess {
  const client = useContext(QueryClientContext) ?? appQueryClient;
  const api = useServiceAccountsApi();
  const identity = useAuthIdentity();
  const person = identity !== null && !identity.isApiKey;
  const scope = useOrgScope();
  const orgId = scope.ready ? scope.orgId : null;
  const asking = ask && hasControlPlane && api.available && person && orgId !== null;

  // The same query as useMyOrgs (one cache entry), asked only when it matters.
  const orgs = useQuery(
    organizationServiceQueries.listMyOrganizations({}, { enabled: asking, staleTime: 60_000, select: toMyOrgs }),
    client,
  );
  const org = orgs.data?.orgs.find((o) => o.id === orgId) ?? null;
  const isAdmin = orgs.isSuccess && canAdministerMembers(org?.role);

  const entitlements = useQuery(
    organizationServiceQueries.getMyOrgEntitlements(
      { orgId: orgId ?? "" },
      { enabled: asking && isAdmin, staleTime: ACCESS_STALE_MS, refetchOnWindowFocus: false },
    ),
    client,
  );
  const entitled = entitlements.isSuccess && (entitlements.data?.features.some((f) => f.feature === ENGINE_APPS_FEATURE && f.enabled) ?? false);

  if (!asking) {
    return { enabled: false, loading: false, orgId, orgName: org?.name ?? null, available: api.available, isAdmin: false, entitled: false };
  }
  return {
    enabled: isAdmin && entitled,
    loading: orgs.isPending || (isAdmin && entitlements.isPending),
    orgId,
    orgName: org?.name ?? null,
    available: true,
    isAdmin,
    entitled,
  };
}
