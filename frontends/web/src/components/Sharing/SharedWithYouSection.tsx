// Copyright (c) 2025 Reliant Labs

/**
 * "Shared with you": the chats of the active org the person was invited to
 * (control-plane docs/design/chat-collaboration.md §13), so they can find one
 * without its link. It sits above "Shared with <org>", and says for each whose
 * it is and whether the person can reply. The chat list's project filter does
 * not narrow it: an invited chat of a project the person cannot see names no
 * project. Nothing at all when there is none.
 */

import { UserRound } from "lucide-react";

import { useChatsGrantedToMe } from "@/hooks/chat-member-queries";
import { useOrgMemberNames } from "@/hooks/sharing-queries";
import { useActiveOrg } from "@/hooks/useOrgs";
import { canReplyIn } from "@/lib/chatAccess";

import { SharedChatRow, SharedChatSection } from "./SharedWithOrgSection";

interface SharedWithYouSectionProps {
  activeChatId: string | null;
}

export function SharedWithYouSection({ activeChatId }: SharedWithYouSectionProps) {
  const { activeOrgId } = useActiveOrg();
  const chats = useChatsGrantedToMe(activeOrgId);
  const names = useOrgMemberNames(activeOrgId);
  if (!activeOrgId || chats.length === 0) return null;

  return (
    <SharedChatSection title="Shared with you" icon={UserRound} testId="shared-with-you">
      {chats.map((chat) => (
        <SharedChatRow
          key={chat.id}
          chat={chat}
          ownerName={names.get(chat.userId)}
          active={chat.id === activeChatId}
          access={canReplyIn(chat) ? "Can reply" : "Read only"}
        />
      ))}
    </SharedChatSection>
  );
}
