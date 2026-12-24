// Copyright (c) 2025 Reliant Labs

/**
 * ChatService reads that are plain request/response: the stream never writes
 * them (at most it says they changed), so they live on the generated keys
 * (`chatServiceKeys`) and are always some request's answer. The chat core —
 * list, detail, selection, messages — is stream-owned and stays on the hand
 * `chatKeys` / `messageKeys` (chat-queries.ts, message-queries.ts).
 *
 * The other pull reads have homes of their own: the archived list
 * (useArchivedChats, chat-queries.ts), a chat's execution tree
 * (useWorkflowExecutions.ts), a thread's mailbox (queued-agent-messages.ts)
 * and a run's step records (components/workflow/run/BuilderRunContext.tsx).
 */

import { useMemo } from "react";
import { useQueries, useQuery, type QueryClient } from "@tanstack/react-query";
import type { Chat } from "../types/chat";
import type { SearchChatsResponse } from "../gen/reliant/v1/chat_pb";
import { protoValueToJs } from "../api/proto-utils";
import { chatListFailed } from "../lib/chatListRecovery";
import { keepPreviousInOrg, orgQueryEnabled, orgRequest, useOrgScope, withOrgFailure } from "../lib/orgScope";
import { queryClient as appQueryClient } from "../lib/query-client";
import { chatServiceQueries } from "./chat-service-hooks_gen";
import { projectIdsOfScope } from "../lib/chatProjectFilter";
import { useChatListWithWorkspaces, useGroupChatList } from "./chat-queries";
import { useDebounce } from "./useDebounce";

// ── Thread workflow inputs ──────────────────────────────────────────────────

export interface ThreadWorkflowInputs {
  workflowName: string;
  inputs: Record<string, unknown>;
  isRunning: boolean;
  /** A sub-agent that stopped on an error: a message resumes it, with these params. */
  resumable: boolean;
}

/**
 * The workflow inputs a thread is running with, read fresh each time (the
 * composer asks on every thread switch). Through the generated entry, so two
 * asks for one thread at once share a request.
 */
export async function fetchThreadWorkflowInputs(
  chatId: string,
  threadId: string,
  qc: QueryClient = appQueryClient,
): Promise<ThreadWorkflowInputs> {
  const response = await qc.fetchQuery(
    chatServiceQueries.getThreadWorkflowInputs({ chatId, threadId }, { staleTime: 0 }),
  );
  const inputs: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(response.inputs)) {
    inputs[key] = protoValueToJs(value);
  }
  return {
    workflowName: response.workflowName,
    inputs,
    isRunning: response.isRunning,
    resumable: response.resumable,
  };
}

// ── Chat search ─────────────────────────────────────────────────────────────

/** How long typing must pause before a search is sent. */
export const CHAT_SEARCH_DEBOUNCE_MS = 300;
const RECENT_LIMIT = 10;
const RESULT_LIMIT = 15;

export interface ChatSearchHit {
  chatId: string;
  title: string;
  updatedAt: string;
}

const NO_CHATS: Chat[] = [];
const NO_HITS: SearchChatsResponse["chats"] = [];

function toHit(chat: { id: string; title: string; updatedAt: string }): ChatSearchHit {
  return { chatId: chat.id, title: chat.title, updatedAt: chat.updatedAt };
}

function chatsOf(response: SearchChatsResponse): SearchChatsResponse["chats"] {
  return response.chats;
}

function recentOf(chats: Chat[]): ChatSearchHit[] {
  return [...chats]
    .sort((a, b) => new Date(b.updatedAt).getTime() - new Date(a.updatedAt).getTime())
    .slice(0, RECENT_LIMIT)
    .map(toHit);
}

function titleMatches(chats: Chat[], term: string): ChatSearchHit[] {
  const needle = term.toLowerCase();
  return chats
    .filter((chat) => chat.title.toLowerCase().includes(needle))
    .slice(0, RESULT_LIMIT)
    .map(toHit);
}

/** `lists` and `also`, each chat once, the first's order kept. */
function unionById<T extends { id: string }>(lists: readonly T[], also: readonly T[]): T[] {
  if (also.length === 0) return [...lists];
  const ids = new Set(lists.map((chat) => chat.id));
  return [...lists, ...also.filter((chat) => !ids.has(chat.id) && ids.add(chat.id))];
}

/**
 * Use single-project requests even for several projects: older servers ignore
 * project_ids, letting unrelated chats consume the limit. Null searches every
 * project; a scope with no projects searches none.
 */
function projectSearchOf(scope: string | null): { projectId?: string }[] {
  if (scope === null) return [{}];
  return projectIdsOfScope(scope).map((projectId) => ({ projectId }));
}

/** What a search covers beyond its chat list scope: the sidebar's group rule. */
export interface ChatSearchWithin {
  /**
   * A group's lens: the group's chats are searched too (SearchChats'
   * project_group_id), whatever their primary project, beside the scope's
   * projects' — the lens's list (ChatShellNav) reads them the same way.
   */
  groupId?: string | null;
  /**
   * Whether the scope lists a chat, as far as its group decides
   * (lib/sidebarGroups scopeListsGroupChat): a hit the sidebar would not list
   * here — a group chat in its primary project's scope — is not shown. Unset
   * shows every hit.
   */
  listed?: (chat: Chat) => boolean;
}

export interface ChatSearch {
  /** The most recent chats for an empty query, otherwise the matches. */
  results: ChatSearchHit[];
  /** A server search is in flight. */
  isLoading: boolean;
  /**
   * The server search failed or timed out, so `results` are the title
   * matches over the scope's chat list alone: say so, rather than pass them
   * off as the full search.
   */
  titleOnly: boolean;
  /** Empty results say nothing: the chat list they come from could not be read. */
  listFailed: boolean;
  retry: () => void;
  retrying: boolean;
}

/**
 * Find a chat by title in a scope — a chat list scope (one project, several,
 * or every project when null: the sidebar's filter) and, `within`, a group's
 * chats and the sidebar's group rule: the server's full-text search
 * (SearchChats) on the debounced query, or — when the search fails — a title
 * match over the scope's chat list. An empty query lists the most recent
 * chats. While a new term is in flight the previous term's matches stay on
 * screen.
 */
export function useChatSearch(scope: string | null, query: string, enabled = true, within: ChatSearchWithin = {}): ChatSearch {
  const { groupId = null, listed } = within;
  const listRead = useChatListWithWorkspaces(scope, { enabled });
  const groupListRead = useGroupChatList(groupId, { enabled });
  const { data: list } = listRead;
  const { data: groupList } = groupListRead;
  const chats = useMemo(() => {
    const all = unionById(list?.chats ?? NO_CHATS, groupList?.chats ?? NO_CHATS);
    return listed ? all.filter(listed) : all;
  }, [list?.chats, groupList?.chats, listed]);
  const term = useDebounce(query.trim(), CHAT_SEARCH_DEBOUNCE_MS);
  const searchesServer = enabled && term !== "";
  const org = useOrgScope();
  const projects = projectSearchOf(scope);
  // Only RESULT_LIMIT are shown: ask for no more (the server's default is
  // 100), but for some to spare when the sidebar's rule drops some.
  const limit = listed ? RESULT_LIMIT * 2 : RESULT_LIMIT;
  // Each read, like any org-scoped one: not before the tab's org is known (a
  // search naming no org is every org's); a failure falls back to the title
  // match at once; the previous term's hits stay up while the next term
  // loads, but never another org's.
  const projectSearches = useQueries({
    queries: projects.map((project) =>
      withOrgFailure(
        chatServiceQueries.searchChats(orgRequest({ ...project, query: term, limit }, org.orgId), {
          enabled: searchesServer && orgQueryEnabled(org),
          select: chatsOf,
          retry: false,
          placeholderData: keepPreviousInOrg(org.orgId),
        }),
        org,
      ),
    ),
  });
  const groupSearch = useQuery(
    withOrgFailure(
      chatServiceQueries.searchChats(orgRequest({ projectGroupId: groupId ?? "", query: term, limit }, org.orgId), {
        enabled: searchesServer && !!groupId && orgQueryEnabled(org),
        select: chatsOf,
        retry: false,
        placeholderData: keepPreviousInOrg(org.orgId),
      }),
      org,
    ),
  );
  const projectHits = projectSearches.some((search) => !search.data)
    ? undefined
    : projectSearches.reduce<SearchChatsResponse["chats"]>((hits, search, index) => {
      const projectId = projects[index].projectId;
      // Validate the project independently of the sidebar's group predicate,
      // including placeholder results carried over from a different scope.
      const scoped = (search.data ?? NO_HITS).filter((chat) => !projectId || chat.projectId === projectId);
      return unionById(hits, scoped);
    }, []);
  const groupHits = groupId ? groupSearch.data : NO_HITS;
  const failed = projectSearches.some((search) => search.isError) || (!!groupId && groupSearch.isError);
  const results = useMemo(() => {
    if (!term) return recentOf(chats);
    if (searchesServer && !failed) {
      if (!projectHits || !groupHits) return [];
      // A server that ignores the group filter never shows another group's chats.
      const ofGroup = groupHits.filter((chat) => chat.projectGroupId === groupId);
      let hits = unionById(projectHits, ofGroup);
      // Several searches, one order: most recently active first.
      hits.sort((a, b) => Date.parse(b.lastActive) - Date.parse(a.lastActive));
      if (listed) hits = hits.filter(listed);
      return hits.slice(0, RESULT_LIMIT).map(toHit);
    }
    return titleMatches(chats, term);
  }, [term, chats, searchesServer, failed, projectHits, groupHits, groupId, listed]);
  const isLoading = searchesServer && (projectSearches.some((search) => search.isFetching) || (!!groupId && groupSearch.isFetching));
  const titleOnly = searchesServer && failed;
  const listFailed = (!term || titleOnly) && (chatListFailed(listRead) || chatListFailed(groupListRead));
  const retry = () => {
    void listRead.refetch();
    if (groupId) void groupListRead.refetch();
  };
  return { results, isLoading, titleOnly, listFailed, retry, retrying: listRead.isFetching || groupListRead.isFetching };
}
