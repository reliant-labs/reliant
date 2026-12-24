// Copyright (c) 2026 Reliant Labs

/**
 * Before a call starts in a voice chat other people can read, or one where
 * that could not be checked: what is said on it is saved there, so the person
 * is told who reads it, and may call privately instead (a new voice chat).
 * Nothing has listened yet.
 */

import Button from "../forge-ui/button";
import Modal from "../forge-ui/modal";
import { useChat } from "../../hooks/chat-queries";
import { useActiveOrg } from "../../hooks/useOrgs";
import type { ChatAudience } from "./chatAudience";

/** Who reads the chat, or "unknown" when the server did not say. */
export type NoticeAudience = Exclude<ChatAudience, null> | "unknown";

interface SharedCallNoticeProps {
  chatId: string;
  audience: NoticeAudience;
  onStartHere: () => void;
  onStartPrivate: () => void;
  onCancel: () => void;
}

export function SharedCallNotice({ chatId, audience, onStartHere, onStartPrivate, onCancel }: SharedCallNoticeProps) {
  const orgId = useChat(chatId).data?.orgId;
  const orgName = useActiveOrg().orgs.find((o) => o.id === orgId)?.name ?? "your organization";
  const text: Record<NoticeAudience, string> = {
    org: `This chat is shared with ${orgName}. Members can read everything said in the call.`,
    people: "This chat is shared with other people. They can read everything said in the call.",
    unknown: "Reliant could not check who can read this chat. Anyone who can will be able to read everything said in the call.",
  };
  return (
    <Modal
      open
      onClose={onCancel}
      title="Start the call here?"
      size="md"
      footer={
        <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
          <Button variant="outline" onClick={onStartPrivate} data-testid="voice-start-private">
            Start a private call
          </Button>
          <Button variant="primary" onClick={onStartHere} data-testid="voice-start-shared">
            Start here
          </Button>
        </div>
      }
    >
      <p className="text-sm text-foreground">{text[audience]}</p>
    </Modal>
  );
}
