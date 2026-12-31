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
  const q = useListWorkTasksInfinite(
    { orgId, projectIds: scope.projectIds, ...filtered, ...where, pageSize },
    { ...LIVE, enabled: enabled && !!orgId && scope.ready },
  );
  return { q, tasks: q.data?.pages.flatMap((page) => page.tasks) ?? [], total: q.data?.pages[0]?.totalCount ?? 0 };
}
