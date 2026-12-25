// Copyright (c) 2026 Reliant Labs

/** What the composer's call bar and the call screen both say about a call, beside its state. */

import { useChat } from "../../hooks/chat-queries";
import { ResourceVisibility } from "../../gen/reliant/v1/common_pb";
import type { VoiceCallState } from "./voiceCallStore";

export const SHARED_TITLE = "Other people can read this chat and what is said on the call";

export function useCallFacts(s: Pick<VoiceCallState, "chatId" | "audience" | "chatError" | "saveError">) {
  // The app knows at once when the person shares it here; the call learns of the rest from the server.
  const shared = useChat(s.chatId ?? undefined).data?.visibility === ResourceVisibility.ORG || s.audience !== null;
  return { shared, notes: [s.chatError, s.saveError].filter((n): n is string => !!n) };
}
