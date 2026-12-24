import { useInfiniteQuery, useQuery, useMutation, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import type { Chat } from "../api/client";
import type { Chat as ProtoChat, ChatSelection, ListArchivedChatsResponse } from "../gen/reliant/v1/chat_pb";
import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";
import { currentSessionOwner, isCurrentSessionOwner, type SessionOwner } from "../lib/auth/sessionOwner";
import { getOrgScope, orgQueryEnabled, orgRequest, useOrgScope, withOrgFailure } from "../lib/orgScope";
import { chatListScope, EMPTY_CHAT_SCOPE, groupChatListScope, projectIdsOfScope, scopeListsProject } from "../lib/chatProjectFilter";
import { CHAT_LISTS_KEY, unavailableListInterval } from "../lib/chatListRecovery";
import { queryClient } from "../lib/query-client";
import { chatServiceKeys, chatServiceQueries } from "./chat-service-hooks_gen";
import type { StartChatRequest, UpdateChatRequest } from "../types/api";
import * as chatActions from "./chat-actions";

// ── Query key factory ───────────────────────────────────────────────────────

/**
 * The list scope of the all-projects chat list (ListChats with no project_id).
 * A real key segment rather than `undefined`, so a project-scoped key never
 * prefix-matches it and an invalidation of one list never reaches the other.
 */
export const ALL_PROJECTS_SCOPE = "*all-projects*";

/** The org segment of a list read that names no org (no control plane, no orgs). */
export const NO_ORG_SCOPE = "*no-org*";

export const chatKeys = {
  all: ["chats"] as const,
  lists: () => CHAT_LISTS_KEY,
  /**
   * One project's list, or every project's when `projectId` is null/undefined,
   * in `orgId` (by default the tab's org, lib/orgScope). The org is part of
   * the key: one org's list is never served as another's. Several projects'
   * list (the chat filter, lib/chatProjectFilter) is the scope string
   * chatListScope(ids) builds.
   */
  list: (projectId?: string | null, orgId: string | null = getOrgScope().orgId) =>
    [...chatKeys.lists(), projectId ?? ALL_PROJECTS_SCOPE, orgId ?? NO_ORG_SCOPE] as const,
  details: () => [...chatKeys.all, "detail"] as const,
  detail: (chatId?: string) => [...chatKeys.details(), chatId] as const,
  // The chat's server-side selection: a ChatSelection, or null when it has none.
  selection: (chatId?: string) => [...chatKeys.detail(chatId), "selection"] as const,
};

// ── Cache patch helpers ─────────────────────────────────────────────────────
// GOTCHA: the list cache stores the RAW envelope from chatActions.listChats
// ({ chats, lastUserUpdateSequence }) — the `select: (data) => data.chats`
// transform in useChatList runs on READ, not at cache time. Updaters here must
// patch `.chats` inside the envelope, not a bare array.

export type ChatListEnvelope = {
  chats: Chat[];
  total?: number;
  lastUserUpdateSequence: number;
  // The main workspace of each project in the list's scope, so the list can
  // show a project's main workspace with no chat in it.
  mainWorktrees: WorktreeSummary[];
};

/** The scope a list cache key was written for: a project id, or null for all. */
function scopeOfListKey(queryKey: readonly unknown[]): string | null {
  const scope = queryKey[2];
  return typeof scope === "string" && scope !== ALL_PROJECTS_SCOPE ? scope : null;
}

/** Whether a list of `scope` (null: every project; one; several) holds chats of `projectId`. */
function scopeHolds(scope: string | null, projectId: string | undefined): boolean {
  return scopeListsProject(scope, projectId);
}

/**
 * Re-read every list of `orgId` that lists `projectId`'s chats: its own, every
 * project's, and each several-project list it is one of.
 */
export function invalidateChatListsHolding(projectId: string, orgId: string | null): void {
  void queryClient.invalidateQueries({
    queryKey: chatKeys.lists(),
    predicate: (query) => {
      const key = query.queryKey;
      return key[3] === chatKeys.list(null, orgId)[3] && scopeHolds(scopeOfListKey(key), projectId);
    },
  });
}

/**
 * Surgically patch a chat's fields in every list cache holding it and in its
 * detail cache. Never creates cache entries — if a cache is empty or the chat
 * isn't present, that cache is left untouched. `projectId` is accepted for the
 * callers that know it; a chat is patched wherever it is listed either way.
 */
export function patchChatCaches(
  _projectId: string | undefined,
  chatId: string,
  patch: Partial<Chat>
): void {
  queryClient.setQueriesData<ChatListEnvelope>(
    { queryKey: chatKeys.lists() },
    (prev) => {
      if (!prev || !prev.chats.some((c) => c.id === chatId)) return prev;
      return {
        ...prev,
        chats: prev.chats.map((c) =>
          c.id === chatId ? { ...c, ...patch } : c
        ),
      };
    }
  );
  // Also patch the detail cache — ChatHeader reads the title from the detail
  // query, and patching beats invalidation (no refetch round-trip).
  queryClient.setQueryData(
    chatKeys.detail(chatId),
    (prev: Chat | undefined) => (prev ? { ...prev, ...patch } : prev)
  );
}

/**
 * Seed (create or replace) the detail cache for a chat.
 *
 * Unlike patchChatCaches — which is defensive and never creates an entry —
 * this installs the full Chat object as the detail-query data. Object-entering
 * paths (select / create / branch / status refresh) call this so the detail
 * cache is populated synchronously, before any component's useChat query would
 * otherwise fetch it. That keeps reads (e.g. ChatInterface's active-chat
 * existence check) from momentarily seeing `undefined` and flashing the
 * new-chat view.
 */
export function seedChatDetail(chat: Chat): void {
  queryClient.setQueryData(chatKeys.detail(chat.id), chat);
  // Only a chat the server answered for carries its selection (the project
  // list omits it), so its absence here says nothing about whether there is one.
  if (chat.selection) {
    setChatSelection(chat.id, chat.selection);
  }
}

/** Install the chat's server-side selection (null: it has none) in its query. */
export function setChatSelection(chatId: string, selection: ChatSelection | null): void {
  queryClient.setQueryData(chatKeys.selection(chatId), selection);
}

/** The chat's cached selection: null when it has none, undefined when not loaded. */
export function getChatSelection(chatId: string): ChatSelection | null | undefined {
  return queryClient.getQueryData<ChatSelection | null>(chatKeys.selection(chatId));
}

/** Re-read the chat's selection from the server, e.g. after a refused stale edit. */
export function refetchChatSelection(chatId: string): Promise<unknown> {
  return queryClient.refetchQueries({ queryKey: chatKeys.selection(chatId), exact: true });
}

function upsertInto(prev: ChatListEnvelope, chat: Chat): ChatListEnvelope {
  const existingIndex = prev.chats.findIndex((c) => c.id === chat.id);
  if (existingIndex >= 0) {
    return {
      ...prev,
      chats: prev.chats.map((c, index) =>
        index === existingIndex ? { ...c, ...chat } : c
      ),
    };
  }
  return {
    ...prev,
    chats: [chat, ...prev.chats],
    ...(prev.total !== undefined ? { total: prev.total + 1 } : {}),
  };
}

/**
 * Seed or upsert a full chat into the list caches that hold its project.
 *
 * Create-chat flows already have the authoritative Chat returned by the server,
 * so they can make subscribed list readers update synchronously instead of
 * waiting for the global CHAT_CREATED invalidation/refetch path. The chat's
 * project list gets a minimal envelope when it has not loaded yet; the
 * all-projects list is only upserted into once it has (a one-chat envelope
 * would stand in for every other project's chats until the refetch).
 *
 * `orgId` is the org the write began in, captured by the caller BEFORE it
 * awaited anything (`getOrgScope().orgId`), never the tab's org when the
 * answer lands: a StartChat begun in org A that resolves after a switch to B
 * writes A's lists, never B's. A chat that names another org is not written
 * at all (`chatInOrg`).
 */
export function upsertChatInListCache(
  projectId: string | undefined,
  chat: Chat,
  orgId: string | null,
): void {
  const resolvedProjectId = projectId ?? chat.projectId;
  if (!resolvedProjectId) return;
  if (!chatInOrg(chat, orgId)) return;
  if (chat.phoneChat) return; // no project's list has it: hooks/phone-queries

  queryClient.setQueryData(
    chatKeys.list(null, orgId),
    (prev: ChatListEnvelope | undefined) => (prev ? upsertInto(prev, chat) : prev),
  );
  // Each several-project list it is one of (lib/chatProjectFilter), where loaded.
  for (const [key, envelope] of queryClient.getQueriesData<ChatListEnvelope>({ queryKey: chatKeys.lists() })) {
    const scope = scopeOfListKey(key);
    if (!envelope || key[3] !== chatKeys.list(null, orgId)[3] || projectIdsOfScope(scope).length < 2) continue;
    if (scopeHolds(scope, resolvedProjectId)) queryClient.setQueryData(key, upsertInto(envelope, chat));
  }
  // A group chat's own group's list, where loaded (useGroupChatList).
  if (chat.projectGroupId) {
    queryClient.setQueryData(
      chatKeys.list(groupChatListScope(chat.projectGroupId), orgId),
      (prev: ChatListEnvelope | undefined) => (prev ? upsertInto(prev, chat) : prev),
    );
  }
  queryClient.setQueryData(
    chatKeys.list(resolvedProjectId, orgId),
    (prev: ChatListEnvelope | undefined): ChatListEnvelope => {
      if (!prev) {
        return {
          chats: [chat],
          total: 1,
          lastUserUpdateSequence: 0,
          mainWorktrees: [],
        };
      }
      return upsertInto(prev, chat);
    }
  );
}

/**
 * Whether `chat` may be listed in `orgId`'s lists: a chat names the org it
 * belongs to, and one of another org never goes in. An unstamped chat (from
 * before orgs) and a list that names no org take any.
 */
export function chatInOrg(chat: Pick<Chat, "orgId">, orgId: string | null): boolean {
  return !orgId || !chat.orgId || chat.orgId === orgId;
}

/**
 * Read a single Chat from the detail cache (imperative, non-reactive).
 * Returns undefined when the chat has not been loaded/seeded.
 */
export function getChatFromCache(chatId: string): Chat | undefined {
  return queryClient.getQueryData<Chat>(chatKeys.detail(chatId));
}

/**
 * Resolve a chat by id: the detail cache, or GetChat on a miss (seeding the
 * cache with the result). Resolves undefined when the chat does not exist.
 *
 * Use this — not getChatFromCache alone — anywhere a chat is reopened from a
 * stored id (workspace restore, project switch, a notification). The detail
 * cache is seeded from the project chat list, and that list deliberately omits
 * automation-launched chats (ListChats sidebar_only), so a cache miss
 * no longer means the chat is gone.
 */
export async function resolveChat(chatId: string): Promise<Chat | undefined> {
  const cached = getChatFromCache(chatId);
  if (cached) return cached;
  try {
    const chat = await chatActions.getChat(chatId);
    seedChatDetail(chat);
    return chat;
  } catch {
    return undefined;
  }
}

/**
 * Read the cached chat list of a scope (imperative, non-reactive): one
 * project's chats — from its own list, or the all-projects list when only that
 * one has loaded — or every project's when `projectId` is null. Returns []
 * when no list holding them has been loaded/seeded.
 */
export function getCachedChatList(projectId: string | null | undefined): Chat[] {
  if (projectId === undefined) return [];
  const own = queryClient.getQueryData<ChatListEnvelope>(chatKeys.list(projectId));
  if (own) return own.chats;
  if (projectId === null) return [];
  return (
    queryClient
      .getQueryData<ChatListEnvelope>(chatKeys.list(null))
      ?.chats.filter((c) => c.projectId === projectId) ?? []
  );
}

/**
 * The project's main workspace as a chat list holding it last reported it
 * (imperative, non-reactive). Undefined until such a list has loaded.
 */
export function getCachedMainWorktree(
  projectId: string | undefined
): WorktreeSummary | undefined {
  if (!projectId) return undefined;
  for (const [key, envelope] of queryClient.getQueriesData<ChatListEnvelope>({ queryKey: chatKeys.lists() })) {
    if (!envelope || !scopeHolds(scopeOfListKey(key), projectId)) continue;
    const main = envelope.mainWorktrees?.find((w) => w.projectId === projectId);
    if (main) return main;
  }
  return undefined;
}

/**
 * The main workspaces a scope's chat list carries (imperative, non-reactive):
 * [] until it has loaded.
 */
export function getCachedListMainWorktrees(scope: string | null): WorktreeSummary[] {
  return queryClient.getQueryData<ChatListEnvelope>(chatKeys.list(scope))?.mainWorktrees ?? [];
}

/**
 * The cached list of one project group's chats (imperative, non-reactive):
 * undefined until useGroupChatList has loaded it.
 */
export function getCachedGroupChatList(groupId: string): ChatListEnvelope | undefined {
  return queryClient.getQueryData<ChatListEnvelope>(chatKeys.list(groupChatListScope(groupId)));
}

/**
 * Remove a chat from every list cache envelope and drop its detail cache.
 */
export function removeChatFromListCache(
  _projectId: string | undefined,
  chatId: string
): void {
  queryClient.setQueriesData<ChatListEnvelope>(
    { queryKey: chatKeys.lists() },
    (prev) => {
      if (!prev) return prev;
      const chats = prev.chats.filter((c) => c.id !== chatId);
      if (chats.length === prev.chats.length) return prev;
      return {
        ...prev,
        chats,
        ...(prev.total !== undefined
          ? { total: Math.max(0, prev.total - 1) }
          : {}),
      };
    }
  );
  queryClient.removeQueries({ queryKey: chatKeys.detail(chatId) });
}

// ── The app's first chat list ───────────────────────────────────────────────

/** How long a list read may answer the app's first load (takeListRead). */
const FIRST_LOAD_READ_MAX_AGE_MS = 10_000;

let lastListRead: {
  projectId: string | undefined;
  orgId: string | null;
  owner: SessionOwner;
  startedAt: number;
  response: Promise<ChatListEnvelope>;
} | null = null;

/** listChats for a list query, kept for takeListRead. */
function readChatList(
  projectId: string | undefined,
  options: { signal: AbortSignal; orgId: string | null },
): Promise<ChatListEnvelope> {
  const response = chatActions.listChats(projectId, options);
  lastListRead = { projectId, orgId: options.orgId, owner: currentSessionOwner(), startedAt: Date.now(), response };
  return response;
}

/**
 * The list a mounted query has just read, or is reading, for the store's first
 * load (chatStore.loadChats), which needs the same answer moments later. Null
 * when there is none for this scope, org and account. Handed out once.
 *
 * Only for the first load: the update stream starts at the answer's own
 * sequence, so whatever happened since is replayed. A later load (a reconnect)
 * needs a read that starts after it was asked for.
 *
 * Rejects when that query's read failed or was cancelled.
 */
export function takeListRead(projectId: string | undefined, orgId: string | null): Promise<ChatListEnvelope> | null {
  const read = lastListRead;
  if (!read || read.projectId !== projectId || read.orgId !== orgId) return null;
  lastListRead = null;
  if (!isCurrentSessionOwner(read.owner) || Date.now() - read.startedAt > FIRST_LOAD_READ_MAX_AGE_MS) return null;
  return read.response;
}

// ── Query hooks ─────────────────────────────────────────────────────────────

export function useChatList(projectId?: string) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      {
        queryKey: chatKeys.list(projectId, org.orgId),
        queryFn: ({ signal }: { signal: AbortSignal }) => projectId === EMPTY_CHAT_SCOPE
          ? Promise.resolve({ chats: [], mainWorktrees: [], total: 0, lastUserUpdateSequence: 0 })
          : readChatList(projectId, { signal, orgId: org.orgId }),
        enabled: !!projectId && orgQueryEnabled(org),
        select: (data: ChatListEnvelope) => data.chats,
      },
      org,
    ),
  );
}

/**
 * The chat list of a scope — one project, several (the chat filter's ids,
 * lib/chatProjectFilter), or every project when `scope` is null — together
 * with each project's main workspace: everything the sidebar
 * and the mobile list need to group chats by project and workspace, from the
 * one ListChats response. The full worktree list is not involved.
 *
 * In the tab's org, and not before it is known (lib/orgScope): every
 * project's list naming no org is every org's chats.
 */
export function useChatListWithWorkspaces(
  scope: string | readonly string[] | null,
  options: { enabled?: boolean } = {},
) {
  const org = useOrgScope();
  // One key per set of projects, whatever order they were picked in.
  const empty = scope === EMPTY_CHAT_SCOPE || (Array.isArray(scope) && scope.length === 0);
  const listScope = empty ? EMPTY_CHAT_SCOPE : chatListScope(scope);
  const emptyEnvelope: ChatListEnvelope = { chats: [], mainWorktrees: [], total: 0, lastUserUpdateSequence: 0 };
  return useQuery(
    withOrgFailure(
      {
        queryKey: chatKeys.list(listScope, org.orgId),
        queryFn: ({ signal }: { signal: AbortSignal }): Promise<ChatListEnvelope> => {
          if (empty) return Promise.resolve(emptyEnvelope);
          const ids = projectIdsOfScope(listScope);
          return ids.length > 1
            ? chatActions.listChatsOfProjects(ids, { signal, orgId: org.orgId })
            : readChatList(ids[0], { signal, orgId: org.orgId });
        },
        initialData: empty ? emptyEnvelope : undefined,
        enabled: !empty && (options.enabled ?? true) && orgQueryEnabled(org),
      },
      org,
    ),
  );
}

/**
 * The chats started on one project group (ListChats' project_group_id), with
 * the main workspaces of their projects: the sidebar's section of the group a
 * lens shows. A group chat lives under its group whichever member is its
 * primary, so this is read beside the lens's project list rather than
 * derived from it. Its cache entry is a list like any other (chatKeys.list,
 * scope groupChatListScope), so every patch, removal and invalidation of the
 * chat lists reaches it. Null reads nothing.
 */
export function useGroupChatList(groupId: string | null, options: { enabled?: boolean } = {}) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      {
        queryKey: chatKeys.list(groupChatListScope(groupId ?? ""), org.orgId),
        queryFn: ({ signal }: { signal: AbortSignal }): Promise<ChatListEnvelope> =>
          chatActions.listChatsOfGroup(groupId!, { signal, orgId: org.orgId }),
        enabled: !!groupId && (options.enabled ?? true) && orgQueryEnabled(org),
      },
      org,
    ),
  );
}

/**
 * The chat's detail, kept current by the stream. The stream patches this cache
 * as the chat changes (title, state, activity, worktree, config), and every
 * path that reads a chat from the server seeds it (seedChatDetail, which
 * selectChat runs on open) -- so a mount re-reading GetChat is a round trip
 * for what the cache already holds. That duplicate was the extra GetChat on
 * every open and every switch back to a chat.
 *
 * Fresh for CHAT_DETAIL_STALE_MS rather than forever: a missed event heals on
 * the next mount past that, and a stream disruption invalidates every chat
 * query read before it (globalUpdatesStore.handleStatusChange).
 */
export const CHAT_DETAIL_STALE_MS = 5 * 60_000;

export function chatDetailQueryOptions(chatId: string | undefined) {
  return {
    queryKey: chatKeys.detail(chatId),
    queryFn: () => chatActions.getChat(chatId!),
    enabled: !!chatId,
    staleTime: CHAT_DETAIL_STALE_MS,
  };
}

export function useChat(chatId?: string) {
  return useQuery(chatDetailQueryOptions(chatId));
}

/**
 * The composer's server-side choice for a chat: model, mode, tools and every
 * other param, kept so any device, restart or branch starts from it. `null` is
 * a definite "this chat has none"; `undefined` data means not loaded yet.
 *
 * The fetch is only the cold-start seed (the project chat list omits the
 * selection, so a chat's first open reads it once). Freshness comes from this
 * device's own writes and from the update stream: every server-side change is
 * announced as a durable CHAT_CONFIG_CHANGED update, which the stream patches
 * live and replays on a cursor resume. What the stream cannot vouch for is
 * marked stale instead: a disruption invalidates what was read before it
 * (globalUpdatesStore.handleStatusChange), and closing the stream — a project
 * switch, which re-scopes it — marks every selection stale
 * (markChatSelectionsUnmaintained). Revalidating on every mount re-read
 * GetChat on each chat switch for an answer the stream already had.
 */
export function useChatSelection(chatId?: string) {
  return useQuery({
    queryKey: chatKeys.selection(chatId),
    queryFn: () => fetchChatSelection(chatId!),
    enabled: !!chatId,
    staleTime: Infinity,
  });
}

/**
 * The read of a chat's selection: the chat's own GetChat (the selection rides
 * on it), joined to the detail query's request when one is already in flight.
 * A chat opened with no detail cached would otherwise make that call twice,
 * once for the header and once for the composer.
 *
 * It never answers from a cached detail, however fresh: the project list seeds
 * details without a selection, so a cached detail says nothing about whether
 * the chat has one, and a selection read after the stream stopped maintaining
 * it must reach the server. staleTime 0 makes fetchQuery fetch (or join the
 * request in flight) instead of returning the cache.
 */
async function fetchChatSelection(chatId: string): Promise<ChatSelection | null> {
  const chat = await queryClient.fetchQuery({ ...chatDetailQueryOptions(chatId), staleTime: 0 });
  return chat.selection ?? null;
}

/**
 * The stream stopped maintaining every chat's selection (it was closed, e.g. to
 * re-scope it to another project, whose updates it filters out until then).
 * Marks them stale without refetching: each is re-read when a composer next
 * mounts it.
 */
export function markChatSelectionsUnmaintained(): void {
  void queryClient.invalidateQueries({
    queryKey: chatKeys.details(),
    predicate: (query) => query.queryKey[3] === "selection",
    refetchType: "none",
  });
}

/**
 * An archived row as the sidebar lists it: the chat, with its workspace's name
 * and deletion time flattened in.
 */
function toArchivedChats(data: InfiniteData<ListArchivedChatsResponse, string>): Chat[] {
  return data.pages.flatMap((page) =>
    page.chats.map(({ chat, worktreeName, worktreeDeletedAt }) => {
      const { $typeName: _, ...rest } = chat ?? ({} as Partial<ProtoChat>);
      return { ...rest, worktreeName, worktreeDeletedAt } as Chat;
    }),
  );
}

/** Archived chats per page: the sidebar shows the newest, and loads more on request. */
export const ARCHIVED_CHATS_PAGE_SIZE = 50;

/**
 * The archived list is a pull read on the generated key (entity scope
 * `chatServiceKeys.archivedChat`): the stream only says it changed, and every
 * archive, restore and delete — hand or streamed — invalidates that scope.
 * Unlike the live list it seeds no detail entry, so a refetch of it (a
 * generated ChatService mutation invalidates `chatServiceKeys.all`) never
 * writes over stream-maintained chat state.
 *
 * It is paged (newest updated first, `fetchNextPage` for more) and read only
 * while `enabled`: the sidebar enables it while its Archived tab is open. A
 * heavy account archives tens of thousands of chats (an automation archives
 * each successful run), and every invalidation above refetched the whole
 * list for each mounted reader. A disabled reader is not an active one, so
 * those invalidations only mark it stale, and it reads again when the tab
 * opens.
 */
export function useArchivedChats({ enabled = true }: { enabled?: boolean } = {}) {
  const org = useOrgScope();
  return useInfiniteQuery(
    withOrgFailure(
      chatServiceQueries.listArchivedChatsInfinite(orgRequest({ pageSize: ARCHIVED_CHATS_PAGE_SIZE }, org.orgId), {
        enabled: enabled && orgQueryEnabled(org),
        select: toArchivedChats,
        // Its key is a generated one, which the chat lists' defaults do not cover.
        refetchInterval: unavailableListInterval,
      }),
      org,
    ),
  );
}

// ── Mutation hooks ──────────────────────────────────────────────────────────

export function useStartChat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (request: StartChatRequest) => chatActions.startChat(request),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: chatKeys.lists() });
    },
  });
}

/**
 * Delete an ARCHIVED chat for good. The server refuses a chat that is not
 * archived, so this can never quietly archive instead; archiving is
 * useArchiveChat. Callers confirm first: there is no undo.
 */
export function usePermanentlyDeleteChat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (chatId: string) => chatActions.deleteChat(chatId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: chatKeys.all });
      // Deletes can come from the archived list too.
      queryClient.invalidateQueries({ queryKey: chatServiceKeys.archivedChat });
    },
  });
}

export function useRenameChat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ chatId, title }: { chatId: string; title: string }) =>
      chatActions.updateChat(chatId, { title } as UpdateChatRequest),
    onSuccess: (_data, { chatId }) => {
      queryClient.invalidateQueries({ queryKey: chatKeys.lists() });
      queryClient.invalidateQueries({ queryKey: chatKeys.detail(chatId) });
    },
  });
}

export function useArchiveChat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (chatId: string) => chatActions.archiveChat(chatId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: chatKeys.lists() });
      queryClient.invalidateQueries({ queryKey: chatServiceKeys.archivedChat });
    },
  });
}

/**
 * Move a chat to another project (MoveChatToProject). The answer is the moved
 * chat, so its detail is replaced outright; every list refetches, because the
 * chat leaves one project's list and joins another's.
 */
export function useMoveChatToProject() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      chatId,
      projectId,
      daemonId,
      leaveWorkspace,
    }: {
      chatId: string;
      projectId: string;
      daemonId?: string;
      leaveWorkspace?: boolean;
    }) => chatActions.moveChatToProject(chatId, projectId, { daemonId, leaveWorkspace }),
    onSuccess: (chat) => {
      seedChatDetail(chat);
      queryClient.invalidateQueries({ queryKey: chatKeys.lists() });
    },
  });
}

export function useUnarchiveChat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (chatId: string) => chatActions.unarchiveChat(chatId),
    onSuccess: () => {
      // The chat list carries each chat's workspace, so the restored chat shows
      // with the right group as soon as the list refetches.
      queryClient.invalidateQueries({ queryKey: chatKeys.lists() });
      queryClient.invalidateQueries({ queryKey: chatServiceKeys.archivedChat });
    },
  });
}