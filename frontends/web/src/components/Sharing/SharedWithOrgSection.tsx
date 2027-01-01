// Copyright (c) 2025 Reliant Labs

/**
 * "Shared with the org": the chats other members of the active org shared
 * (control-plane docs/design/org-sharing.md §5.2). They never appear in the
 * person's own list; this section is the one place they do, read-only.
 *
 * The list is ListSharedChats for the active org, kept current by the org
 * feed (useOrgFeed): a share, a rename, a run starting or ending, an unshare
 * and a deletion each re-read it. A chat the person was also invited to is
 * listed once, under "Shared with you" (SharedWithYouSection). A person with
 * no org, or none shared, sees nothing here at all.
 */

import { memo, useState, type ReactNode } from "react";
import { ChevronRight, Users, type LucideIcon } from "lucide-react";

import { ChatActivity, type Chat as ProtoChat } from "@/gen/reliant/v1/chat_pb";
import { convertProtoChat } from "@/hooks/chat-model";
import { useChatsGrantedToMe } from "@/hooks/chat-member-queries";
import { useActiveOrg } from "@/hooks/useOrgs";
import { useOrgFeed, useOrgMemberNames, useSharedChats } from "@/hooks/sharing-queries";
import { useChatProjectFilterIds } from "@/hooks/useChatProjectFilter";
import { cn } from "@/lib/utils";
import { openSharedChat } from "@/store/openChat";

interface SharedWithOrgSectionProps {
  activeChatId: string | null;
}

export function SharedWithOrgSection({ activeChatId }: SharedWithOrgSectionProps) {
  const { activeOrgId, active } = useActiveOrg();
  useOrgFeed(activeOrgId);
  // The chat list's project filter narrows this half of the list too.
  const filtered = useChatProjectFilterIds();
  const shared = useSharedChats(activeOrgId, filtered);
  const names = useOrgMemberNames(activeOrgId);
  const invited = useChatsGrantedToMe(activeOrgId);

  const listedAbove = new Set(invited.map((chat) => chat.id));
  const chats = (shared.data ?? []).filter((chat) => !listedAbove.has(chat.id));
  if (!activeOrgId || chats.length === 0) return null;

  return (
    <SharedChatSection
      title={`Shared with ${active?.name || "your organization"}`}
      icon={Users}
      testId="shared-with-org"
    >
      {chats.map((chat) => (
        <SharedChatRow key={chat.id} chat={chat} ownerName={names.get(chat.userId)} active={chat.id === activeChatId} />
      ))}
    </SharedChatSection>
  );
}

interface SharedChatSectionProps {
  title: string;
  icon: LucideIcon;
  testId: string;
  /** The rows. */
  children: ReactNode[];
}

/** One foldable list of other people's chats, with its count. */
export function SharedChatSection({ title, icon: Icon, testId, children }: SharedChatSectionProps) {
  const [open, setOpen] = useState(true);
  return (
    <section className="mt-3 border-t border-border/40 pt-2" aria-label={title} data-testid={testId}>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <ChevronRight className={cn("h-3 w-3 transition-transform", open && "rotate-90")} aria-hidden />
        <Icon className="h-3.5 w-3.5" aria-hidden />
        <span className="flex-1 truncate text-left">{title}</span>
        <span className="tabular-nums">{children.length}</span>
      </button>
      {open && <ul className="mt-1 space-y-0.5">{children}</ul>}
    </section>
  );
}

interface SharedChatRowProps {
  chat: ProtoChat;
  ownerName: string | undefined;
  active: boolean;
  /** What the person may do in it, said after whose it is. */
  access?: string;
}

/** One shared chat: its title, whose it is, and whether it is running. */
export const SharedChatRow = memo(function SharedChatRow({ chat, ownerName, active, access }: SharedChatRowProps) {
  const title = chat.title || "Untitled chat";
  const running = chat.activity === ChatActivity.RUNNING;
  return (
    <li>
      <button
        type="button"
        onClick={() => openSharedChat(convertProtoChat(chat))}
        aria-current={active ? "true" : undefined}
        data-testid={`shared-chat-${chat.id}`}
        className={cn(
          "flex w-full min-w-0 items-center gap-2 rounded-md border-l-2 px-2.5 py-1.5 text-left text-xs transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
          active
            ? "border-primary bg-foreground/5 font-semibold text-foreground"
            : "border-transparent text-foreground/80 hover:bg-foreground/5 hover:text-foreground",
        )}
      >
        <span className="min-w-0 flex-1">
          <span className="block truncate" title={title}>
            {title}
          </span>
          <span className="flex min-w-0 text-meta text-muted-foreground">
            <span className="truncate">{ownerName ? `Shared by ${ownerName}` : "Shared by a member"}</span>
            {access && <span className="flex-shrink-0 whitespace-pre"> · {access}</span>}
          </span>
        </span>
        {running && (
          <span
            role="img"
            aria-label="Running"
            className="h-1.5 w-1.5 flex-shrink-0 rounded-full bg-info motion-safe:animate-pulse"
          />
        )}
      </button>
    </li>
  );
});
