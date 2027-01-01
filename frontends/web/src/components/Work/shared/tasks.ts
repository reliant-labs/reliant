// Copyright (c) 2026 Reliant Labs

/**
 * The one way Now, List and Board read tasks: ListWorkTasks within the shell's
 * scope and the page's filter, so a count and its rows always agree.
 */

import type { MessageInitShape } from "@bufbuild/protobuf";

import type { ListWorkTasksRequestSchema, WorkTask } from "@/gen/reliant/v1/work_pb";
import { useListWorkTasksInfinite } from "@/hooks/work-service-hooks_gen";

import { filterRequest, useTaskFilter } from "./filter";
import { LIVE } from "./queries";
import { useWorkScope } from "./scope";

export type TaskWhere = Omit<MessageInitShape<typeof ListWorkTasksRequestSchema>, "orgId" | "projectIds" | "pageSize" | "pageToken" | "$typeName">;

export interface Tasks {
  q: ReturnType<typeof useListWorkTasksInfinite>;
  tasks: WorkTask[];
  total: number;
}

export function useTasks(
  orgId: string,
  where: TaskWhere,
  { pageSize, enabled = true, unfiltered = false }: { pageSize: number; enabled?: boolean; unfiltered?: boolean },
): Tasks {
  const scope = useWorkScope();
  const { filter } = useTaskFilter();
  const filtered = unfiltered ? {} : filterRequest(filter);
  const projectIds = filtered.projectIds
    ? filtered.projectIds.filter((id) => !scope.narrowed || scope.projectIds.includes(id))
    : scope.projectIds;
  // An empty RPC projectIds means all projects, not an empty intersection.
  const noMatches = scope.ready && !!filtered.projectIds && !projectIds.length;
  const read = useListWorkTasksInfinite(
    { orgId, ...filtered, ...where, projectIds, pageSize },
    { ...LIVE, enabled: enabled && !!orgId && scope.ready && !noMatches },
  );
  const q = noMatches
    ? {
        ...read,
        status: "success" as const,
        isSuccess: true as const,
        isPending: false as const,
        isError: false as const,
        isLoading: false as const,
        isLoadingError: false as const,
        isRefetchError: false as const,
        isFetchNextPageError: false as const,
        isFetchPreviousPageError: false as const,
        isPlaceholderData: false as const,
        error: null,
        data: { pages: [], pageParams: [] },
        hasNextPage: false,
      }
    : read;
  return { q, tasks: q.data?.pages.flatMap((page) => page.tasks) ?? [], total: q.data?.pages[0]?.totalCount ?? 0 };
}
