// Copyright (c) 2025 Reliant Labs

/**
 * What a chat member is told when a message or an answer they sent to
 * someone else's chat did not go through (control-plane
 * docs/design/chat-collaboration.md §5.2, §5.3, §7). Nothing was saved or
 * queued in any of these cases, so the composer keeps what they typed.
 *
 * Branches on the reason code and the Connect code (lib/errorReasons), never
 * on the server's words; the words are shown, since the server writes them
 * for this person (a personally funded chat names its owner).
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { errorReason, hasErrorReason } from "./errorReasons";

export interface MemberRefusal {
  /** One sentence to show beside the composer or the question. */
  text: string;
  /** The person no longer holds reply on the chat: re-read it so the UI follows. */
  accessLost: boolean;
  /** The question is no longer open: re-read the chat's questions. */
  questionTaken: boolean;
}

const ACCESS_LOST = "You can no longer send messages in this chat. Its owner may have changed your access.";
/** Another answer was first, or a new run closed the question to ask its own. */
export const QUESTION_CLOSED = "This question was already answered or closed. If an answer is still needed, it is asked again.";
const BUSY_MESSAGE = "The chat couldn't take your message just now. Nothing was sent; try sending it again.";
const BUSY_ANSWER = "The chat couldn't take your answer just now. Nothing was sent; try sending it again.";

function sentence(text: string): string {
  const trimmed = text.trim();
  if (!trimmed) return "";
  const capital = trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
  return /[.!?]$/.test(capital) ? capital : `${capital}.`;
}

/** The server's own words for an error, without Connect's "[code]" framing. */
function serverWords(error: unknown): string {
  if (error instanceof ConnectError) return error.rawMessage;
  return error instanceof Error ? error.message : String(error);
}

export function memberRefusal(error: unknown, about: "message" | "answer" = "message"): MemberRefusal {
  const code = error instanceof ConnectError ? error.code : undefined;
  // Grants are read even with collaboration off, so the chat can say reply
  // while the server answers a send as if the chat were not there: access
  // was lost (a revoke, or the feature switched off).
  if (code === Code.NotFound) return { text: ACCESS_LOST, accessLost: true, questionTaken: false };
  if (
    hasErrorReason(error, [
      "chat_personally_funded",
      "reply_queue_full",
      "member_attachments_unsupported",
      "needs_manage",
      "needs_owner",
    ])
  ) {
    return { text: sentence(serverWords(error)), accessLost: false, questionTaken: false };
  }
  // The chat could not take a member's send just now (its run-control lock
  // was held, §5.2): nothing was saved, and sending again is the remedy. Said
  // in our words, so the person reads that it is theirs to retry. A machine
  // that is waking carries a reason and was already waited for (daemon-retry).
  if (code === Code.Unavailable && !errorReason(error)) {
    return { text: about === "answer" ? BUSY_ANSWER : BUSY_MESSAGE, accessLost: false, questionTaken: false };
  }
  // The question is no longer open (FailedPrecondition): a concurrent answer
  // won, or a new run closed it.
  if (about === "answer" && code === Code.FailedPrecondition) {
    return { text: QUESTION_CLOSED, accessLost: false, questionTaken: true };
  }
  const words = sentence(serverWords(error));
  const fallback = about === "answer" ? "Your answer could not be sent." : "Your message could not be sent.";
  return { text: words || fallback, accessLost: false, questionTaken: false };
}
