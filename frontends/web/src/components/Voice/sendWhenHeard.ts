// Copyright (c) 2026 Reliant Labs

/**
 * Sends a message into a chat whose run may be between "going" and "has an
 * agent that reads": for about a second after StartChat, and again as a run
 * ends, the server refuses it (`run_no_listening_agent`) and writes nothing.
 * A person waits and presses send again; a call does it here, as the same
 * message (its client_message_id), for as long as the run is going and until
 * the deadline. Any other failure, and a refusal by a run that has stopped,
 * is the caller's at once.
 */

import type { CallOptions, Client } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { WorkflowState, type ChatService, type SendMessageRequestSchema, type SendMessageResponse } from "../../gen/reliant/v1/chat_pb";
import { hasErrorReason } from "../../lib/errorReasons";

const RETRY_MS = 400;

export interface SendWhenHeardOptions {
  /** On `now`'s clock: no attempt starts after it. */
  deadline: number;
  now: () => number;
  sleep: (ms: number) => Promise<void>;
  /** For each attempt. */
  call?: CallOptions;
}

export async function sendWhenHeard(
  chat: Pick<Client<typeof ChatService>, "sendMessage" | "getChat">,
  message: MessageInitShape<typeof SendMessageRequestSchema> & { chatId: string; clientMessageId: string },
  { deadline, now, sleep, call }: SendWhenHeardOptions,
): Promise<SendMessageResponse> {
  for (;;) {
    try {
      return await chat.sendMessage(message, call);
    } catch (err) {
      if (!hasErrorReason(err, "run_no_listening_agent")) throw err;
      // Not known is not "stopped": the deadline still bounds it.
      const state = await chat.getChat({ chatId: message.chatId }, { timeoutMs: 2_000 }).then((r) => r.chat?.workflowState, () => undefined);
      if (state !== undefined && state !== WorkflowState.ACTIVE) throw err;
      if (now() + RETRY_MS > deadline) throw err;
      await sleep(RETRY_MS);
    }
  }
}
