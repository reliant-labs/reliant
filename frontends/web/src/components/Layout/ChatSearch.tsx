// ChatSearch - Search chat history and within current chat (Cmd+Shift+C)
import { messageKind } from "@reliantlabs/app-core/transcript-message";
import { MessageRole, ContentBlockType } from "../../gen/reliant/v1/chat_pb";
import { useState, useRef, useEffect, forwardRef, useImperativeHandle, useCallback, useMemo } from "react";
import { createPortal } from "react-dom";
import { Search, MessageSquare, Loader2, Clock, ArrowRight } from "lucide-react";
import { cn } from "../../lib/utils";
import { useChatStore } from "../../store/chatStore";
import { resolveChat, useChat, useChatListWithWorkspaces } from "../../hooks/chat-queries";
import { ChatListFailed } from "./ChatListFailed";
import { useChatSearch } from "../../hooks/chat-pull-queries";
import { chatScopeOf, groupSectionScopeOf, lensGroupOf, useShellLens, useShellScope } from "../../lib/urlState/shellScopeStore";
import { useProjectGroups } from "../../hooks/project-group-queries";
import { scopeListsGroupChat } from "../../lib/sidebarGroups";
import { openChat as openChatInContext } from "../../store/openChat";
import { toast } from "../../lib/toast-manager";
import type { Chat, Message } from "../../api/client";
import { focusChatInput } from "../../hooks/useFocusManager";
import { requestScrollToMessage } from "../../lib/scrollToMessage";
import * as chatActions from "../../hooks/chat-actions";

const NO_CHATS: Chat[] = [];

type SearchMode = "history" | "current";

interface ChatSearchResult {
  chatId: string;
  title: string;
  updatedAt: string;
  snippet?: string;
  matchedMessageId?: string;
}

interface MessageSearchResult {
  messageId: string;
  role: MessageRole;
  content: string;
  createdAt: string;
  matchStart?: number;
  matchEnd?: number;
}

export interface ChatSearchRef {
  open: (mode?: SearchMode) => void;
  close: () => void;
  isOpen: () => boolean;
}

interface ChatSearchProps {
  isOpen?: boolean;
  onClose?: () => void;
  /**
   * Which tab to show when opened via the `isOpen` prop.
   *
   * "history" makes this a chat switcher (find a chat by name); "current"
   * searches inside the open conversation. The imperative `open()` handle takes
   * the same argument.
   */
  initialMode?: SearchMode;
  /**
   * A result was opened. Searching from outside the workspace — the keyboard
   * host opens this on every route — selecting a chat has to take the user
   * to it; this is the host's cue.
   */
  onChatOpened?: () => void;
}

export const ChatSearch = forwardRef<ChatSearchRef, ChatSearchProps>(({ isOpen: externalIsOpen, onClose, initialMode, onChatOpened }, ref) => {
  const [internalIsOpen, setInternalIsOpen] = useState(false);
  
  // Use external control if provided, otherwise use internal state
  const isOpen = externalIsOpen ?? internalIsOpen;
  const setIsOpen = useCallback((value: boolean) => {
    setInternalIsOpen(value);
    if (!value && onClose) {
      onClose();
    }
  }, [onClose]);
  const [mode, setMode] = useState<SearchMode>("history");
  const [query, setQuery] = useState("");
  const [messageResults, setMessageResults] = useState<MessageSearchResult[]>([]);
  const [highlightedIndex, setHighlightedIndex] = useState(0);
  const [isLoading, setIsLoading] = useState(false);
  // "current" mode could not read the open chat's messages: not the same as
  // reading them and finding no match.
  const [loadFailed, setLoadFailed] = useState(false);

  const inputRef = useRef<HTMLInputElement>(null);
  const dropdownRef = useRef<HTMLDivElement>(null);
  const searchTimeoutRef = useRef<NodeJS.Timeout | null>(null);

  // History searches what the sidebar lists: its projects (one, several or
  // every one), a group's lens's group chats with them, and by the sidebar's
  // group rule — a group chat lives under its group, never in its primary
  // project's scope (owner, 2026-12-16).
  const shellScope = useShellScope();
  const lens = useShellLens();
  const { groups } = useProjectGroups();
  const scope = chatScopeOf(shellScope);
  const within = useMemo(() => {
    const sections = groupSectionScopeOf(shellScope, lens);
    return { groupId: lensGroupOf(shellScope, lens), listed: (chat: Chat) => scopeListsGroupChat(chat, groups, sections) };
  }, [shellScope, lens, groups]);
  const { data: scopeList } = useChatListWithWorkspaces(scope);
  const chats = scopeList?.chats ?? NO_CHATS;
  // History mode: the most recent chats, or the matches for the query.
  const chatSearch = useChatSearch(scope, query, isOpen && mode === "history", within);
  const chatResults = useMemo<ChatSearchResult[]>(
    () => (mode === "history" ? chatSearch.results : []),
    [mode, chatSearch.results],
  );
  const activeChatId = useChatStore((state) => state.activeChatId);

  // Get current chat messages
  // From the detail cache, not the project list: the list omits automation-
  // launched chats, and searching inside one should still name it.
  const { data: currentChat } = useChat(activeChatId ?? undefined);

  // Close helper
  const closeAndFocus = useCallback(() => {
    setIsOpen(false);
    setQuery("");
    setMessageResults([]);
    setLoadFailed(false);
    focusChatInput();
  }, [setIsOpen]);

  // Expose methods via ref
  useImperativeHandle(ref, () => ({
    open: (initialMode: SearchMode = "history") => {
      setIsOpen(true);
      setMode(initialMode);
      setQuery("");
      setHighlightedIndex(0);
      setTimeout(() => inputRef.current?.focus(), 50);
    },
    close: closeAndFocus,
    isOpen: () => isOpen,
  }), [isOpen, closeAndFocus, setIsOpen]);
  
  // Sync with external isOpen state
  useEffect(() => {
    if (externalIsOpen) {
      const mode = initialMode ?? "current";
      setQuery("");
      setHighlightedIndex(0);
      setMessageResults([]);
      // The chat-switcher view lists the recent chats until there is a query;
      // "current" searches the open conversation and has nothing to show yet.
      setMode(mode);
      setTimeout(() => inputRef.current?.focus(), 50);
    }
  }, [externalIsOpen, initialMode]);

  // Search within current chat
  const searchCurrentChat = useCallback(async (searchQuery: string) => {
    if (!activeChatId || !searchQuery.trim()) {
      setMessageResults([]);
      setLoadFailed(false);
      return;
    }

    setIsLoading(true);
    setLoadFailed(false);
    try {
      // Fetch messages for current chat
      const result = await chatActions.listMessages(activeChatId);
      const messages = result.messages;
      const query = searchQuery.toLowerCase();
      
      const results: MessageSearchResult[] = [];
      
      for (const msg of messages) {
        // Only what the transcript shows: a hit must be somewhere to go.
        if (messageKind(msg) === "hidden") continue;
        // Search in text content
        const content = getMessageTextContent(msg);
        const lowerContent = content.toLowerCase();
        const matchIndex = lowerContent.indexOf(query);
        
        if (matchIndex !== -1) {
          results.push({
            messageId: msg.id,
            role: msg.role,
            content: content,
            createdAt: msg.createdAt || '',
            matchStart: matchIndex,
            matchEnd: matchIndex + query.length,
          });
        }
      }
      
      setMessageResults(results.slice(0, 20));
    } catch (error) {
      console.error("Message search failed:", error);
      setMessageResults([]);
      setLoadFailed(true);
    } finally {
      setIsLoading(false);
    }
  }, [activeChatId]);

  // Get text content from message
  const getMessageTextContent = (message: Message): string => {
    // Extract text from proto contentBlocks
    const blocks = message.contentBlocks || [];
    return blocks
      .filter((b) => b.type === ContentBlockType.TEXT)
      .map((b) => b.content || "")
      .join("");
  };

  // Debounced search
  useEffect(() => {
    if (searchTimeoutRef.current) {
      clearTimeout(searchTimeoutRef.current);
    }

    // History mode searches through useChatSearch, debounced there.
    if (mode !== "current") return;
    searchTimeoutRef.current = setTimeout(() => {
      searchCurrentChat(query);
    }, 300);

    return () => {
      if (searchTimeoutRef.current) {
        clearTimeout(searchTimeoutRef.current);
      }
    };
  }, [query, mode, searchCurrentChat]);

  // Reset results when mode changes
  useEffect(() => {
    setHighlightedIndex(0);
    if (mode === "history") {
      setMessageResults([]);
      setLoadFailed(false);
    }
  }, [mode]);

  // Close on click outside
  useEffect(() => {
    if (!isOpen) return;

    const handleClickOutside = (e: MouseEvent) => {
      if (dropdownRef.current && !dropdownRef.current.contains(e.target as Node)) {
        closeAndFocus();
      }
    };

    setTimeout(() => {
      document.addEventListener("mousedown", handleClickOutside);
    }, 100);

    return () => {
      document.removeEventListener("mousedown", handleClickOutside);
    };
  }, [isOpen, closeAndFocus]);

  // Get total results count for navigation
  const totalResults = mode === "history" ? chatResults.length : messageResults.length;

  // Handle keyboard navigation
  const handleKeyDown = (e: React.KeyboardEvent) => {
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        setHighlightedIndex((prev) => 
          prev < totalResults - 1 ? prev + 1 : 0
        );
        break;
      case "ArrowUp":
        e.preventDefault();
        setHighlightedIndex((prev) => 
          prev > 0 ? prev - 1 : totalResults - 1
        );
        break;
      case "Enter":
        e.preventDefault();
        if (mode === "history" && chatResults[highlightedIndex]) {
          openChat(chatResults[highlightedIndex]);
        } else if (mode === "current" && messageResults[highlightedIndex]) {
          scrollToMessage(messageResults[highlightedIndex]);
        }
        break;
      case "Tab":
        e.preventDefault();
        setMode(mode === "history" ? "current" : "history");
        break;
      case "Escape":
        e.preventDefault();
        closeAndFocus();
        break;
    }
  };

  // Open a chat from history
  const openChat = async (result: ChatSearchResult) => {
    // A server hit may be a chat the list does not hold (another project's,
    // an automation's): read it by id then.
    const chat = chats.find((c) => c.id === result.chatId) ?? (await resolveChat(result.chatId));
    if (chat) {
      // The chat may be in another project: openChatInContext moves the
      // context (project, workspace) to it, then selects it.
      try {
        await openChatInContext(chat);
      } catch (error) {
        void toast.error(error);
        closeAndFocus();
        return;
      }

      // When the hit was a specific message, land on it rather than dumping the
      // user at the bottom of the conversation. The timeline for the new chat
      // has not mounted yet, so the event has to wait for it — the listener
      // ignores ids it cannot find, which is the same no-op as before if the
      // message falls outside the loaded page.
      if (result.matchedMessageId) {
        requestScrollToMessage(result.matchedMessageId);
      }
      onChatOpened?.();
    }
    closeAndFocus();
  };

  // Scroll to message in current chat. Requested rather than fired once: when
  // the search was opened from another page, the timeline mounts only after
  // onChatOpened has taken the user back to it.
  const scrollToMessage = (result: MessageSearchResult) => {
    requestScrollToMessage(result.messageId);
    onChatOpened?.();
    closeAndFocus();
  };

  // Highlight match in content
  const highlightMatch = (content: string, start?: number, end?: number) => {
    if (start === undefined || end === undefined) {
      return <span className="text-muted-foreground">{truncateContent(content)}</span>;
    }
    
    // Get surrounding context
    const contextStart = Math.max(0, start - 30);
    const contextEnd = Math.min(content.length, end + 50);
    
    const before = content.slice(contextStart, start);
    const match = content.slice(start, end);
    const after = content.slice(end, contextEnd);
    
    return (
      <>
        {contextStart > 0 && "..."}
        <span className="text-muted-foreground">{before}</span>
        <span className="bg-yellow-500/30 text-foreground font-medium">{match}</span>
        <span className="text-muted-foreground">{after}</span>
        {contextEnd < content.length && "..."}
      </>
    );
  };

  // Truncate content for display
  const truncateContent = (content: string, maxLength = 100) => {
    if (content.length <= maxLength) return content;
    return content.slice(0, maxLength) + "...";
  };

  // Format relative time
  const formatRelativeTime = (dateStr: string) => {
    const date = new Date(dateStr);
    const now = new Date();
    const diffMs = now.getTime() - date.getTime();
    const diffMins = Math.floor(diffMs / 60000);
    const diffHours = Math.floor(diffMs / 3600000);
    const diffDays = Math.floor(diffMs / 86400000);
    
    if (diffMins < 1) return "just now";
    if (diffMins < 60) return `${diffMins}m ago`;
    if (diffHours < 24) return `${diffHours}h ago`;
    if (diffDays < 7) return `${diffDays}d ago`;
    return date.toLocaleDateString();
  };

  // Auto-scroll highlighted item into view
  useEffect(() => {
    if (highlightedIndex >= 0 && dropdownRef.current) {
      const element = dropdownRef.current.querySelector(`[data-index="${highlightedIndex}"]`);
      element?.scrollIntoView({ block: "nearest", behavior: "smooth" });
    }
  }, [highlightedIndex]);

  if (!isOpen) return null;

  return createPortal(
    <div 
      className="fixed inset-0 z-50 flex items-start justify-center pt-[10vh]"
      data-modal-open="true"
      onClick={(e) => {
        if (e.target === e.currentTarget) closeAndFocus();
      }}
    >
      {/* Backdrop */}
      <div className="absolute inset-0 bg-black/50" />
      
      {/* Modal */}
      <div 
        ref={dropdownRef}
        className="relative w-full max-w-2xl bg-background border border-border rounded-lg shadow-2xl overflow-hidden"
      >
        {/* Mode tabs */}
        <div className="flex border-b border-border">
          <button
            onClick={() => setMode("history")}
            className={cn(
              "flex-1 px-4 py-2 text-sm font-medium transition-colors",
              mode === "history" 
                ? "bg-muted text-foreground border-b-2 border-primary" 
                : "text-muted-foreground hover:text-foreground"
            )}
          >
            Chat History
          </button>
          <button
            onClick={() => setMode("current")}
            disabled={!activeChatId}
            className={cn(
              "flex-1 px-4 py-2 text-sm font-medium transition-colors",
              mode === "current" 
                ? "bg-muted text-foreground border-b-2 border-primary" 
                : "text-muted-foreground hover:text-foreground",
              !activeChatId && "opacity-50 cursor-not-allowed"
            )}
          >
            Current Chat {currentChat && `(${currentChat.title})`}
          </button>
        </div>

        {/* Search input */}
        <div className="flex items-center gap-2 px-4 py-3 border-b border-border">
          <Search className="w-4 h-4 text-muted-foreground flex-shrink-0" />
          <input
            ref={inputRef}
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder={mode === "history" ? "Search chat history..." : "Search in current chat..."}
            className="flex-1 bg-transparent text-sm font-mono outline-none placeholder:text-muted-foreground"
            autoFocus
          />
          {(mode === "history" ? chatSearch.isLoading : isLoading) && <Loader2 className="w-4 h-4 animate-spin text-muted-foreground" />}
        </div>

        {/* Results */}
        <div className="max-h-[60vh] overflow-y-auto">
          {mode === "history" && chatSearch.titleOnly && (
            <p role="status" className="px-4 pt-2 text-meta text-muted-foreground">
              Showing title matches only; full search didn't respond.
            </p>
          )}
          {mode === "history" ? (
            // Chat history results
            chatResults.length === 0 && chatSearch.listFailed ? (
              <ChatListFailed className="m-4" onRetry={chatSearch.retry} retrying={chatSearch.retrying} />
            ) : chatResults.length === 0 ? (
              <div className="px-4 py-8 text-center">
                <p className="text-sm text-muted-foreground font-mono">
                  {query ? "No chats found" : "No recent chats"}
                </p>
              </div>
            ) : (
              <div className="py-1">
                {chatResults.map((result, index) => (
                  <button
                    key={result.chatId}
                    data-index={index}
                    onClick={() => openChat(result)}
                    onMouseEnter={() => setHighlightedIndex(index)}
                    className={cn(
                      "w-full flex items-center gap-3 px-4 py-3 text-left transition-colors",
                      highlightedIndex === index 
                        ? "bg-primary/10 border-l-2 border-primary" 
                        : "hover:bg-muted/50 border-l-2 border-transparent"
                    )}
                  >
                    <MessageSquare className={cn(
                      "w-4 h-4 flex-shrink-0",
                      highlightedIndex === index ? "text-primary-ink" : "text-muted-foreground"
                    )} />
                    <div className="flex-1 min-w-0">
                      <div className="text-sm font-medium truncate">{result.title}</div>
                      <div className="flex items-center gap-1 text-xs text-muted-foreground">
                        <Clock className="w-3 h-3" />
                        {formatRelativeTime(result.updatedAt)}
                      </div>
                    </div>
                    <ArrowRight className="w-4 h-4 text-muted-foreground" />
                  </button>
                ))}
              </div>
            )
          ) : (
            // Current chat message results
            loadFailed ? (
              <div className="px-4 py-8 text-center" role="alert">
                <p className="text-sm text-muted-foreground font-mono">Couldn't load this chat's messages</p>
                <button
                  type="button"
                  onClick={() => {
                    void searchCurrentChat(query);
                    inputRef.current?.focus();
                  }}
                  className="mt-2 rounded-md px-2 py-1 text-sm text-primary-ink hover:bg-foreground/5"
                >
                  Retry
                </button>
              </div>
            ) : messageResults.length === 0 ? (
              <div className="px-4 py-8 text-center">
                <p className="text-sm text-muted-foreground font-mono">
                  {query ? "No messages found" : "Type to search messages..."}
                </p>
              </div>
            ) : (
              <div className="py-1">
                {messageResults.map((result, index) => (
                  <button
                    key={result.messageId}
                    data-index={index}
                    onClick={() => scrollToMessage(result)}
                    onMouseEnter={() => setHighlightedIndex(index)}
                    className={cn(
                      "w-full flex items-start gap-3 px-4 py-3 text-left transition-colors",
                      highlightedIndex === index 
                        ? "bg-primary/10 border-l-2 border-primary" 
                        : "hover:bg-muted/50 border-l-2 border-transparent"
                    )}
                  >
                    <div className={cn(
                      "w-6 h-6 rounded-full flex items-center justify-center text-xs font-medium flex-shrink-0 mt-0.5",
                      result.role === MessageRole.USER 
                        ? "bg-primary/20 text-primary-ink" 
                        : "bg-muted text-muted-foreground"
                    )}>
                      {result.role === MessageRole.USER ? "U" : "A"}
                    </div>
                    <div className="flex-1 min-w-0">
                      <div className="text-xs text-muted-foreground mb-1">
                        {result.role === MessageRole.USER ? "You" : "Assistant"} • {formatRelativeTime(result.createdAt)}
                      </div>
                      <div className="text-sm font-mono truncate">
                        {highlightMatch(result.content, result.matchStart, result.matchEnd)}
                      </div>
                    </div>
                  </button>
                ))}
              </div>
            )
          )}
        </div>

        {/* Footer */}
        <div className="px-4 py-2 border-t border-border bg-muted/30 flex items-center gap-3 text-xs text-muted-foreground">
          <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">Tab</kbd> Switch mode</span>
          <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">↑↓</kbd> Navigate</span>
          <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">Enter</kbd> Select</span>
          <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">Esc</kbd> Close</span>
        </div>
      </div>
    </div>,
    document.body
  );
});

ChatSearch.displayName = "ChatSearch";