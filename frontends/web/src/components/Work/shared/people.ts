// Copyright (c) 2026 Reliant Labs

/**
 * Who a task names: people from the org's roster, agents by their workflow's
 * name, and "You" for the person reading.
 */

import { useCallback, useEffect, useMemo } from "react";

import { useMembers } from "@/components/Settings/cloud/members/useMembers";
import { WorkActorKind, WorkAssigneeKind, type WorkAssignee, type WorkAuthor } from "@/gen/reliant/v1/work_pb";
import { useProjects } from "@/hooks/project-queries";
import { useWorkflowList } from "@/hooks/workflow-queries";
import { orgMembershipAvailable } from "@/services/controlPlane/members";
import { workflowDisplayName, stripWorkflowRefPrefix } from "@/lib/workflowDisplayName";
import { useAuthStore } from "@/store/authStore";
import { useProjectStore } from "@/store/projectStore";

export interface Person {
  id: string;
  name: string;
}

export interface Agent {
  /** The workflow reference an assignee holds. */
  ref: string;
  name: string;
}

export interface Who {
  selfId: string;
  people: Person[];
  agents: Agent[];
  /** "You", the member's name, or "A former member". */
  personName: (userId: string) => string;
  /** The member's own name, for an avatar's initial (never "You"). */
  personInitialName: (userId: string) => string;
  agentName: (ref: string) => string;
  /** Who did something: the person, the agent's workflow, or Reliant. */
  authorName: (author: WorkAuthor | undefined) => string;
  assigneeName: (assignee: WorkAssignee | undefined) => string;
}

/** The workflows of one project: the agents a task can be given to. */
function useAgents(): Agent[] {
  const currentId = useProjectStore((state) => state.currentProject?.id);
  const { projects } = useProjects();
  const projectId = projects.find((project) => project.id === currentId)?.id ?? projects[0]?.id;
  const q = useWorkflowList(projectId);
  return useMemo(
    () => (q.data?.workflows ?? []).map((w) => ({ ref: w.name, name: workflowDisplayName(w) })),
    [q.data],
  );
}

export function useWho(orgId: string): Who {
  const selfId = useAuthStore((state) => state.user?.id ?? "");
  // With no control plane there is no roster: ids are not names, so people stay unnamed.
  const roster = useMembers(orgMembershipAvailable ? orgId : "");
  const agents = useAgents();
  const { hasNextPage, isFetchingNextPage, isError, fetchNextPage } = roster;
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !isError) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isError, fetchNextPage]);

  const pages = roster.data?.pages;
  const people = useMemo<Person[]>(
    () =>
      (pages?.flatMap((page) => page.members) ?? [])
        .filter((member) => member.externalId)
        .map((member) => ({ id: member.externalId, name: member.name || member.email })),
    [pages],
  );
  const names = useMemo(() => new Map(people.map((person) => [person.id, person.name])), [people]);
  const loaded = roster.data !== undefined && !hasNextPage;

  const personInitialName = useCallback((userId: string) => names.get(userId) ?? "", [names]);
  const personName = useCallback(
    (userId: string) => {
      if (!userId) return "Someone";
      if (userId === selfId) return "You";
      // Not yet read is not the same as gone.
      return names.get(userId) ?? (loaded ? "A former member" : "A member");
    },
    [names, selfId, loaded],
  );
  const agentName = useCallback(
    (ref: string) => {
      if (!ref) return "An agent";
      const slug = stripWorkflowRefPrefix(ref);
      return agents.find((agent) => stripWorkflowRefPrefix(agent.ref) === slug)?.name ?? workflowDisplayName({ name: ref });
    },
    [agents],
  );
  const authorName = useCallback(
    (author: WorkAuthor | undefined) => {
      switch (author?.kind) {
        case WorkActorKind.AGENT:
          return agentName(author.workflowName);
        case WorkActorKind.PERSON:
          return personName(author.userId);
        case WorkActorKind.SYSTEM:
          return "Reliant";
        default:
          return "Someone";
      }
    },
    [agentName, personName],
  );
  const assigneeName = useCallback(
    (assignee: WorkAssignee | undefined) => {
      if (assignee?.kind === WorkAssigneeKind.PERSON) return personName(assignee.id);
      if (assignee?.kind === WorkAssigneeKind.AGENT) return agentName(assignee.id);
      return "";
    },
    [agentName, personName],
  );

  return { selfId, people, agents, personName, personInitialName, agentName, authorName, assigneeName };
}
