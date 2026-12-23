// Copyright (c) 2026 Reliant Labs

/**
 * Sends a message into a chat as one message, however often it takes: every
 * attempt carries the same client_message_id. It is tried again, until the
 * deadline,
 *   - while the run is going but no agent reads yet: for about a second after
 *     StartChat, and again as a run ends, the server refuses
 *     (`run_no_listening_agent`) and writes nothing;
 *   - when an attempt's answer was lost: the server may have the message.
 * Any other failure, and a refusal by a run that has stopped, is the caller's
 * at once. An error that isUnsure says nothing of whether the message arrived.
 */

import { Code, ConnectError, type CallOptions, type Client } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { WorkflowState, type ChatService, type SendMessageRequestSchema, type SendMessageResponse } from "../../gen/reliant/v1/chat_pb";
import { errorReason, hasErrorReason } from "../../lib/errorReasons";

const RETRY_MS = 400;

/** A failure of the way there or back, not the server's refusal (which names its reason): it may have the message. */
export function isUnsure(err: unknown): boolean {
  if (errorReason(err) !== null) return false;
  return !(err instanceof ConnectError) || [Code.DeadlineExceeded, Code.Unavailable, Code.Unknown, Code.Canceled].includes(err.code);
}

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
      if (hasErrorReason(err, "run_no_listening_agent")) {
        // Not known is not "stopped": the deadline still bounds it.
        const state = await chat.getChat({ chatId: message.chatId }, { timeoutMs: 2_000 }).then((r) => r.chat?.workflowState, () => undefined);
        if (state !== undefined && state !== WorkflowState.ACTIVE) throw err;
      } else if (!isUnsure(err)) throw err;
      if (now() + RETRY_MS > deadline) throw err;
      await sleep(RETRY_MS);
    }
  }
}
