import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";

import type { ProjectGroup } from "../gen/reliant/v1/project_group_pb";
import { chats, projectGroups } from "./chats";

const NO_GROUPS: ProjectGroup[] = [];

/**
 * The project groups the person sees, by name; undefined while loading. As on
 * web, a server that cannot answer has none: the list keeps working on projects.
 */
export function useProjectGroups({ enabled, orgId }: { enabled: boolean; orgId?: string }) {
  const { data, isError } = useQuery({
    queryKey: ["project-groups", orgId ?? ""],
    enabled,
    queryFn: ({ signal }) => projectGroups.listProjectGroups({ orgId }, { signal }),
    staleTime: 30_000,
    refetchOnWindowFocus: true,
    retry: false,
  });
  return useMemo(() => {
    if (!data?.groups) return isError ? NO_GROUPS : undefined;
    return [...data.groups].sort((a, b) => a.name.localeCompare(b.name));
  }, [data, isError]);
}

/** One project, a project group, or, with neither, every project. */
export type ChatScope = {
  orgId?: string;
  projectId?: string;
  group?: Pick<ProjectGroup, "id" | "memberProjectIds">;
};

/** Changes with what a scope lists, for a query key. */
export const chatScopeKey = ({ projectId, group }: ChatScope) =>
  group ? `group:${[group.id, ...group.memberProjectIds].join(",")}` : (projectId ?? "");

/**
 * The chats of a scope. A group lists, as on web, the chats started on it and
 * those of its projects; the server reads the two separately.
 */
export async function listScopeChats(
  { orgId, projectId, group, limit }: ChatScope & { limit: number },
  options: { signal: AbortSignal },
) {
  if (!group) return chats.listChats({ orgId, projectId, limit }, options);
  const [started, members] = await Promise.all([
    chats.listChats({ orgId, projectGroupId: group.id, limit }, options),
    // No project ids would list every project.
    group.memberProjectIds.length
      ? chats.listChats({ orgId, projectIds: group.memberProjectIds, limit }, options)
      : undefined,
  ]);
  if (!members) return started;
  const ids = new Set(started.chats.map((chat) => chat.id));
  const mains = new Set(started.mainWorktrees.map((worktree) => worktree.id));
  return {
    ...started,
    chats: [...started.chats, ...members.chats.filter((chat) => !ids.has(chat.id))],
    mainWorktrees: [
      ...started.mainWorktrees,
      ...members.mainWorktrees.filter((worktree) => !mains.has(worktree.id)),
    ],
  };
}

/** The chats of a scope that match `query`, a group's own chats first. */
export async function searchScopeChats(
  { orgId, projectId, group, query, limit }: ChatScope & { query: string; limit: number },
  options: { signal: AbortSignal },
) {
  if (!group) return chats.searchChats({ orgId, projectId, query, limit }, options);
  const [started, members] = await Promise.all([
    chats.searchChats({ orgId, projectGroupId: group.id, query, limit }, options),
    group.memberProjectIds.length
      ? chats.searchChats({ orgId, projectIds: group.memberProjectIds, query, limit }, options)
      : undefined,
  ]);
  const ids = new Set(started.chats.map((chat) => chat.id));
  const rest = members?.chats.filter((chat) => !ids.has(chat.id)) ?? [];
  return { ...started, chats: [...started.chats, ...rest] };
}
