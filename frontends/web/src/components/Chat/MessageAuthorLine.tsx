// Copyright (c) 2025 Reliant Labs

/**
 * The author's name over a human message, once the chat has more than one
 * human author (control-plane docs/design/chat-collaboration.md §6.5). In a
 * chat only its owner writes in it renders nothing and reads no roster, so
 * such a chat looks exactly as it did.
 */

import type { Message } from "@/api/client";
import { useHasSeveralHumanAuthors } from "@/hooks/message-queries";
import { useOrgMemberDisplayNames } from "@/hooks/sharing-queries";
import { messageAuthorLabel } from "@/lib/messageAuthors";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useChat } from "@/store/chatStoreHooks";

export function MessageAuthorLine({ chatId, message }: { chatId: string | undefined; message: Message }) {
  const several = useHasSeveralHumanAuthors(chatId);
  if (!several || message.sender) return null;
  return <AuthorName chatId={chatId} message={message} />;
}

function AuthorName({ chatId, message }: { chatId: string | undefined; message: Message }) {
  const chat = useChat(chatId);
  const names = useOrgMemberDisplayNames(chat?.orgId ?? null);
  const me = useActiveOrgStore((state) => state.userId);
  return (
    <span className="px-1 text-meta text-muted-foreground" data-testid="message-author">
      {messageAuthorLabel({ message, ownerUserId: chat?.userId, names, me })}
    </span>
  );
}
