/** Which chats a search shows, and in what order, for web and native. */

export interface ChatSearchPolicy {
  /**
   * The order of the chats shown before anything is typed: by last update, or
   * as the server listed them.
   */
  recentOrder: "updated" | "listed";
  /**
   * When the server search fails: match titles among the chats held, or show
   * nothing and let the client offer a retry.
   */
  failedSearch: "titles" | "error";
  recentLimit?: number;
  resultLimit?: number;
  /** What a title match reads for a chat with no title. */
  untitled: string;
  /** How a title match ignores case. */
  foldCase: (text: string) => string;
}

export const WEB_CHAT_SEARCH_POLICY: ChatSearchPolicy = {
  recentOrder: "updated",
  failedSearch: "titles",
  recentLimit: 10,
  resultLimit: 15,
  untitled: "",
  foldCase: (text) => text.toLowerCase(),
};

/** Native shows every chat it loaded, and matches the title it draws. */
export const MOBILE_CHAT_SEARCH_POLICY: ChatSearchPolicy = {
  recentOrder: "listed",
  failedSearch: "error",
  untitled: "Untitled chat",
  // A phone's locale decides what lower case is.
  foldCase: (text) => text.toLocaleLowerCase(),
};

export interface SearchableChat {
  title: string;
  updatedAt?: string;
  lastActive?: string;
}

export function titleMatches<C extends Pick<SearchableChat, "title">>(
  chats: readonly C[],
  term: string,
  { untitled, foldCase }: Pick<ChatSearchPolicy, "untitled" | "foldCase">,
): C[] {
  const needle = foldCase(term);
  return chats.filter((chat) => foldCase(chat.title || untitled).includes(needle));
}

/**
 * - No term: the recent chats.
 * - A term the server cannot be asked about (no access to search), or one it
 *   failed on under a "titles" policy: title matches over the chats held.
 * - Otherwise the server's hits, most recently active first, or nothing while
 *   they are on their way.
 */
export function chatSearchResults<C extends SearchableChat>({ term, chats, hits, serverSearch, failed = false, policy, listed }: {
  term: string;
  /** The chats of the scope the client holds, already filtered by `listed`. */
  chats: C[];
  hits: readonly C[] | undefined;
  /** This client asks the server about this term. */
  serverSearch: boolean;
  failed?: boolean;
  policy: ChatSearchPolicy;
  /** Whether the scope lists a hit; the server's search does not know. */
  listed?: (chat: C) => boolean;
}): C[] {
  const first = (list: C[], limit: number | undefined) => (limit === undefined ? list : list.slice(0, limit));
  if (!term) {
    const recent = policy.recentOrder === "updated"
      ? [...chats].sort((a, b) => Date.parse(b.updatedAt ?? "") - Date.parse(a.updatedAt ?? ""))
      : chats;
    return first(recent, policy.recentLimit);
  }
  if (!serverSearch || (failed && policy.failedSearch === "titles")) {
    return first(titleMatches(chats, term, policy), policy.resultLimit);
  }
  if (failed || !hits) return [];
  let ordered = [...hits].sort((a, b) => Date.parse(b.lastActive ?? "") - Date.parse(a.lastActive ?? ""));
  if (listed) ordered = ordered.filter(listed);
  return first(ordered, policy.resultLimit);
}
