// Copyright (c) 2026 Reliant Labs

/**
 * The one read of the trial's status.
 *
 * No retry: an older control plane answers Unimplemented, and any failure
 * means "show nothing about a trial", so there is nothing to wait out.
 */

import { useEffect, useState } from "react";

import { useGetSandboxTrialStatus } from "@/hooks/controlplane/billing-service-hooks_gen";
import { useActiveOrg } from "@/hooks/useOrgs";
import { capabilities } from "@/services/controlPlane/capabilities";

import { HIDDEN_TRIAL, trialViewOf, type TrialView } from "./trialView";

export interface SandboxTrial {
  view: TrialView;
  /** True until the first answer, success or failure. */
  loading: boolean;
  refetch: () => Promise<unknown>;
}

export function useSandboxTrial({ enabled = true }: { enabled?: boolean } = {}): SandboxTrial {
  const query = useGetSandboxTrialStatus(
    {},
    {
      enabled: enabled && Boolean(capabilities.billing),
      retry: false,
      staleTime: 60_000,
      refetchOnWindowFocus: false,
    },
  );
  return {
    view: query.isError ? HIDDEN_TRIAL : trialViewOf(query.data?.status),
    // The first answer only: a later refetch must not hold a screen again.
    loading: query.isLoading && !query.isFetched,
    refetch: query.refetch,
  };
}

/** A trial lands in the person's default org: another org's screens are not its. */
export function useViewingOtherOrg(): boolean {
  const { activeOrgId, defaultOrgId } = useActiveOrg();
  return Boolean(activeOrgId && defaultOrgId && activeOrgId !== defaultOrgId);
}

/** The credit a live trial put in the wallet being shown, or zero. */
export function useTrialCredit({ enabled = true }: { enabled?: boolean } = {}): {
  creditCents: number;
  loading: boolean;
} {
  const { view, loading } = useSandboxTrial({ enabled });
  const otherOrg = useViewingOtherOrg();
  const creditCents = view.kind === "active" && !otherOrg ? view.aiCreditCents : 0;
  return { creditCents, loading };
}

/**
 * Holds a screen for a read that would otherwise move it, but not for long:
 * `holding` while `waiting` and under `ms`, `expired` once it has run out.
 */
export function useBoundedWait(waiting: boolean, ms: number): { holding: boolean; expired: boolean } {
  const [expired, setExpired] = useState(false);
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setExpired(true), ms);
    return () => clearTimeout(timer);
  }, [waiting, ms]);
  return { holding: waiting && !expired, expired };
}
