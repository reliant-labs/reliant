// Copyright (c) 2025 Reliant Labs

/**
 * What the signed-in person may do in a chat (control-plane
 * docs/design/chat-collaboration.md §2): read it as its owner, or as someone
 * else at a level the owner or a manager granted.
 *
 * `viewerAccess` is true for every non-owner, repliers included, so an app
 * that predates collaboration shows any shared chat read-only. The level is
 * `accessLevel`, which only a server with chat collaboration sets: unset (an
 * older server) or a value this app does not know reads as view, so nothing
 * here can open a write the server did not grant.
 */

import { ChatAccessLevel, type Chat } from "@/gen/reliant/v1/chat_pb";

export type ChatAccess = "owner" | "manage" | "reply" | "view";

export function chatAccessOf(chat: Pick<Chat, "viewerAccess" | "accessLevel"> | null | undefined): ChatAccess {
  if (!chat) return "view";
  if (!chat.viewerAccess) return "owner";
  switch (chat.accessLevel) {
    case ChatAccessLevel.MANAGE:
      return "manage";
    case ChatAccessLevel.REPLY:
      return "reply";
    default:
      return "view";
  }
}

/** A member at reply or manage: sends text and answers questions, as the owner's agent. */
export function isReplyingMember(chat: Pick<Chat, "viewerAccess" | "accessLevel"> | null | undefined): boolean {
  const access = chatAccessOf(chat);
  return access === "reply" || access === "manage";
}

/**
 * The header's access chip (§11 "the header shows the access level"): the
 * owner's "Shared" reminder, a member's level. View (and an older server's
 * unset level) keeps "Read only".
 */
export function chatAccessChipLabel(chat: Pick<Chat, "viewerAccess" | "accessLevel"> | null | undefined): string {
  switch (chatAccessOf(chat)) {
    case "owner":
      return "Shared";
    case "manage":
      return "Can manage";
    case "reply":
      return "Can reply";
    default:
      return "Read only";
  }
}

/** May send to the chat and answer its questions: its owner, or a member at reply or manage. */
export function canReplyIn(chat: Pick<Chat, "viewerAccess" | "accessLevel"> | null | undefined): boolean {
  return !!chat && chatAccessOf(chat) !== "view";
}
