// Copyright (c) 2026 Reliant Labs

/**
 * Which pull requests were made with Reliant: the read behind the "Made by"
 * column (components/Forge/Releases/MadeBy.tsx), on
 * ChangeAttributionService's generated queries. The server decides who sees
 * what; nothing here widens it.
 */

import { useQueries } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { TeamContributions, type ChangeContribution } from "@/gen/reliant/v1/change_attribution_pb";
import { changeAttributionServiceQueries } from "@/hooks/change-attribution-service-hooks_gen";
import { orgQueryEnabled, orgRequest, useOrgScope, withOrgFailure } from "@/lib/orgScope";

import { forgeRetry } from "./forge-model";

/** The most pull requests one request may name. */
const BATCH = 100;

/**
 * How long an answer is shown. The server stops showing a team's work to
 * someone who lost access to the repository well within the hour, counting on
 * an open page to ask again after this long: raise neither alone
 * (storedAccessTrust, internal/handlers/change_attribution/access.go).
 */
const MAX_AGE_MS = 10 * 60_000;

/** What is known of one pull request. */
export type PullRequestContributions =
  | { state: "loading" }
  | { state: "failed" }
  /** `complete`: whatever is not in `contributions` was not recorded, or is not the reader's to see. */
  | { state: "known"; contributions: ChangeContribution[]; complete: boolean };

export interface ChangeContributions {
  of: (pullRequest: number) => PullRequestContributions;
  /** Whether other members' chats are shown, or why not; null while nothing has answered, and in no organization. */
  team: TeamContributions | null;
  /** The failure of a read, when one failed. */
  error: Error | null;
  /** This server has no such service (an older one). */
  unsupported: boolean;
  retry: () => void;
}

/** Who made `pullRequests` of the github.com repository `repository` (null: nothing is asked). */
export function useChangeContributions(repository: string | null, pullRequests: readonly number[]): ChangeContributions {
  const org = useOrgScope();
  const numbers = [...new Set(pullRequests)].sort((a, b) => a - b);
  const batches: number[][] = [];
  for (let i = 0; repository && i < numbers.length; i += BATCH) batches.push(numbers.slice(i, i + BATCH));
  const results = useQueries({
    queries: batches.map((pullRequestNumbers) =>
      withOrgFailure(
        changeAttributionServiceQueries.listChangeContributions(orgRequest({ repository: repository ?? "", pullRequestNumbers }, org.orgId), {
          enabled: orgQueryEnabled(org),
          retry: forgeRetry,
          staleTime: MAX_AGE_MS,
          gcTime: MAX_AGE_MS,
          refetchInterval: MAX_AGE_MS,
        }),
        org,
      ),
    ),
  });

  const batchOf = new Map(batches.flatMap((batch, i) => batch.map((number) => [number, results[i]] as const)));
  const failed = results.filter((result) => result.isError);
  // In no organization there is no team to ask for, so none whose chats could be missing.
  const noTeam = (team: TeamContributions) => !org.orgId && team === TeamContributions.NOT_REQUESTED;
  const teams = results.flatMap((result) => (result.isSuccess && !noTeam(result.data.team) ? [result.data.team] : []));
  return {
    of: (pullRequest) => {
      const result = batchOf.get(pullRequest);
      // After a failed refetch the last answer is still in the cache, and is
      // not shown: access may be what was lost.
      if (!result || result.isError) return { state: "failed" };
      if (!result.isSuccess) return { state: "loading" };
      return {
        state: "known",
        contributions: result.data.contributions.filter((contribution) => contribution.pullRequestNumber === pullRequest),
        complete: result.data.team === TeamContributions.INCLUDED || noTeam(result.data.team),
      };
    },
    team: teams.find((team) => team !== TeamContributions.INCLUDED) ?? teams[0] ?? null,
    error: failed[0]?.error ?? null,
    unsupported: failed.some((result) => result.error instanceof ConnectError && result.error.code === Code.Unimplemented),
    retry: () => failed.forEach((result) => void result.refetch()),
  };
}
