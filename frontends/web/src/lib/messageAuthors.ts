// Copyright (c) 2025 Reliant Labs

/**
 * Who wrote each human message of a chat (control-plane
 * docs/design/chat-collaboration.md §6.5). A message a chat member sent
 * carries their id (`authorUserId`); unset means the chat's owner. Once a chat
 * has more than one human author, each human message is labelled with its
 * author's name; a chat only its owner wrote in looks exactly as before.
 *
 * Names are display names only, never an email: the org roster's name for
 * the person, else the name recorded when the message was sent (a member who
 * has since left keeps it), else words that still say who.
 */

import { DisplayStyle, MessageRole, type Message } from "@/gen/reliant/v1/chat_pb";

/** The owner's key among a chat's authors: their messages carry no author id. */
const OWNER = "";

type AuthoredMessage = Pick<Message, "role" | "sender" | "displayStyle" | "authorUserId">;

/** The author of a message a person wrote, or undefined for a model, tool, agent or hidden message. */
export function humanAuthorKey(message: AuthoredMessage): string | undefined {
  if (message.role !== MessageRole.USER || message.sender) return undefined;
  if (message.displayStyle === DisplayStyle.HIDDEN) return undefined;
  return message.authorUserId || OWNER;
}

const severalByList = new WeakMap<readonly AuthoredMessage[], boolean>();

/**
 * Whether more than one person wrote in these messages. Cached per list, so
 * every row asking about one version of the transcript costs one pass.
 */
export function hasSeveralHumanAuthors(messages: readonly AuthoredMessage[]): boolean {
  const cached = severalByList.get(messages);
  if (cached !== undefined) return cached;
  let first: string | undefined;
  let several = false;
  for (const message of messages) {
    const key = humanAuthorKey(message);
    if (key === undefined) continue;
    if (first === undefined) first = key;
    else if (key !== first) {
      several = true;
      break;
    }
  }
  severalByList.set(messages, several);
  return several;
}

/**
 * The label over a human message in a chat several people write in.
 * `names` is the org roster's display names by user id; `me` the signed-in
 * person, whose own messages read "You".
 */
export function messageAuthorLabel(args: {
  message: Pick<Message, "authorUserId" | "authorName">;
  ownerUserId: string | undefined;
  names: ReadonlyMap<string, string>;
  me: string | null | undefined;
}): string {
  const { message, ownerUserId, names, me } = args;
  const authorId = message.authorUserId || ownerUserId;
  if (me && authorId === me) return "You";
  const rosterName = authorId ? names.get(authorId) : undefined;
  if (rosterName) return rosterName;
  if (message.authorName) return message.authorName;
  return message.authorUserId ? "A member" : "The chat's owner";
}
