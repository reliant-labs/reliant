// Copyright (c) 2026 Reliant Labs

import { WorkActorKind, WorkLaneCategory } from "@/gen/reliant/v1/work_pb";
import { useListWorkTasksInfinite } from "@/hooks/work-service-hooks_gen";

import { LIVE } from "../shared/queries";

/** What agents proposed and nobody has accepted: triage, made by an agent. */
export function useProposals(orgId: string) {
  const q = useListWorkTasksInfinite(
    { orgId, categories: [WorkLaneCategory.TRIAGE], createdByKind: WorkActorKind.AGENT, pageSize: 25 },
    { ...LIVE, enabled: !!orgId },
  );
  return { q, tasks: q.data?.pages.flatMap((page) => page.tasks) ?? [], total: q.data?.pages[0]?.totalCount ?? 0 };
}

export type Proposals = ReturnType<typeof useProposals>;
