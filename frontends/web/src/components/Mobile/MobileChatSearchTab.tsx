/**
 * Chats tab of `/m/search` — chat title search, tapping through to the chat.
 *
 * The desktop equivalent (`Layout/ChatSearch.tsx`, history mode) is a
 * keyboard-shortcut-only floating modal with a keyboard-nav footer ("↑↓
 * Navigate", "Tab Switch mode") that has no meaning on a touch device. This
 * reimplements only the query (useChatSearch: the same debounced server-side
 * FTS as desktop, with a client-side fallback when no project is selected)
 * and a tap-through `Link` instead of an `onClick` + imperative navigate —
 * desktop's `openChat` also does worktree-switching
 * side effects this list intentionally skips, since mobile has no worktree
 * picker to switch (`worktreeManage`/`projectSwitching` are both off here).
 */

import { Link } from "@tanstack/react-router";
import { Loader2, MessageSquare, SearchX } from "lucide-react";
import { useMemo } from "react";
import { useMobileView } from "./mobileScope";
import { useChatSearch } from "../../hooks/chat-pull-queries";
import { useProjectGroups } from "../../hooks/project-group-queries";
import { scopeListsGroupChat } from "../../lib/sidebarGroups";
import { chatScopeOf, groupSectionScopeOf, lensGroupOf } from "../../lib/urlState/shellScopeStore";
import type { Chat } from "../../types/chat";
import { ChatListFailed } from "../Layout/ChatListFailed";
import { relativeTime } from "./relativeTime";
import {
  MOBILE_PRIMARY_ACTION,
  MOBILE_ROW,
  MobileCardGroup,
  MobileEmptyState,
  MobileRowIcon,
  MobileScreenBody,
} from "./MobileChrome";
import { mobileChatPath, mobileNewChatPath } from "@/lib/paths";

export function MobileChatSearchTab({ query }: { query: string }) {
  // The chat list's scope and its rule for a project group's chats, as desktop's ChatSearch has them.
  const { scope, lens, ready, failure } = useMobileView();
  const { groups } = useProjectGroups();
  const within = useMemo(() => {
    const sections = groupSectionScopeOf(scope, lens);
    return { groupId: lensGroupOf(scope, lens), listed: (chat: Chat) => scopeListsGroupChat(chat, groups, sections) };
  }, [scope, lens, groups]);
  const { results, isLoading, titleOnly, listFailed, retry, retrying } = useChatSearch(chatScopeOf(scope), query, ready, within);
  // The server search failed or timed out: these are title matches alone.
  const titleOnlyNotice = titleOnly && (
    <p role="status" className="px-4 pt-3 text-meta text-muted-foreground">
      Showing title matches only; full search didn't respond.
    </p>
  );

  // A tag whose projects could not be read: there is nothing to search yet.
  if (failure) return <ChatListFailed className="m-4" onRetry={failure.retry} retrying={failure.retrying} />;

  if ((!ready || isLoading) && results.length === 0) {
    return (
      <div className="flex flex-1 items-center justify-center py-10">
        <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />
      </div>
    );
  }

  if (results.length === 0 && listFailed) return <ChatListFailed className="m-4" onRetry={retry} retrying={retrying} />;

  if (results.length === 0) {
    return query.trim() ? (
      <>
        {titleOnlyNotice}
        <MobileEmptyState
          icon={SearchX}
          title="No chats found"
          description={`Nothing matches "${query.trim()}". Try a shorter or different term.`}
        />
      </>
    ) : (
      <MobileEmptyState
        icon={MessageSquare}
        title="No recent chats"
        description="Chats you open will show up here for quick access."
        action={
          <Link to={mobileNewChatPath()} className={MOBILE_PRIMARY_ACTION}>
            Start a chat
          </Link>
        }
      />
    );
  }

  return (
    <MobileScreenBody>
      {titleOnlyNotice}
      {/* Labelled even in the search case: with the query box scrolled under
          the thumb, the label is what tells you whether you are looking at
          matches or at the recents fallback. */}
      <MobileCardGroup label={query.trim() ? "Results" : "Recent"}>
        {results.map((result) => (
          <Link
            key={result.chatId}
            to={mobileChatPath(result.chatId)}
            className={MOBILE_ROW}
          >
            <MobileRowIcon icon={MessageSquare} />
            <div className="min-w-0 flex-1">
              <p className="truncate text-ui font-medium text-foreground">
                {result.title || "Untitled chat"}
              </p>
              <p className="text-meta text-muted-foreground">
                {relativeTime(result.updatedAt)}
              </p>
            </div>
          </Link>
        ))}
      </MobileCardGroup>
    </MobileScreenBody>
  );
}
