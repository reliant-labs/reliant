// Copyright (c) 2026 Reliant Labs

/**
 * Work asked for on a call in an ordinary chat: the voice's `spawn` becomes
 * ONE message to the chat's own agent, on its own model and mode, in the
 * timeline like a typed one ("From a voice call: …"). That agent does the
 * work or starts sub-agents, as if it had been typed; the voice relays
 * nothing and hears when the run ends (voiceChat.ts, poll).
 *
 * A product choice, in this file and the note about it in the prompt
 * (frontAgentPrompt.ts): the other way is what a voice chat does, relaying
 * `spawn` through the chat's agent (workTools in voiceTools.ts picks).
 *
 * ONE REQUEST, ONE MESSAGE. What the person says between two of their turns
 * is one request. Its message has one client id, so a send repeated after a
 * lost answer is not a second message or a second run, and once the agent has
 * it a further `spawn` in the same turn is refused.
 */

import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { ChatActivity, MessageRole, type ChatService } from "../../gen/reliant/v1/chat_pb";
import { sendWithDaemonWait } from "../../lib/daemon-retry";
import type { ClientTool } from "./lightTools";
import { sendWhenHeard } from "./sendWhenHeard";
import { clip } from "./untrusted";

export const HAND_OFF_PREFIX = "From a voice call:";

/** What the voice's choice of preset asks of an agent that has none. */
const PRESET_ASKS: Record<string, string> = {
  researcher: "Investigate and report; change nothing.",
  code_reviewer: "This is a review: report what you find; change nothing.",
};

/** One attempt. The voice server gives up on a tool at 20 s; the voice is answered before that, sent or not. */
const SEND = { timeoutMs: 10_000 };
const ANSWER_WITHIN_MS = 14_000;
/** How long a run that is going may have no agent that reads: one just starting, or ending. */
const HEARD_WITHIN_MS = 15_000;

export interface HandOffDeps {
  chat: Pick<Client<typeof ChatService>, "sendMessage" | "getChat">;
  chatId: () => Promise<string>;
  /** Awaited first: what was said is saved before the message, and goes to the agent with it. */
  beforeSend?: () => Promise<void>;
  /** The message did not get there, after the voice was told it was on its way. */
  onUndelivered?: (message: string) => void;
  newId: () => string;
  now: () => number;
  sleep: (ms: number) => Promise<void>;
  answerWithinMs?: number;
}

type Sent = { queued: boolean };

/** The message the chat's agent is sent, and the person sees. */
export function handOffMessage(args: Record<string, unknown>): string {
  const prompt = typeof args.prompt === "string" ? args.prompt.trim() : "";
  const asks = typeof args.preset === "string" ? PRESET_ASKS[args.preset] : undefined;
  return prompt && `${HAND_OFF_PREFIX} ${prompt}${asks ? `\n\n${asks}` : ""}`;
}

const codeOf = (err: unknown) => (err instanceof ConnectError ? err.code : null);
/** The server may have it all the same. */
const isUnsure = (err: unknown) => [Code.DeadlineExceeded, Code.Unavailable, Code.Unknown].includes(codeOf(err) ?? Code.Unknown);

export function createHandOff(deps: HandOffDeps) {
  /** The person's request now: its message id, and its send once there is one. */
  let request: { id: string; sent: Promise<Sent> | null } = { id: deps.newId(), sent: null };

  async function deliver(message: string, clientMessageId: string): Promise<Sent> {
    const chatId = await deps.chatId();
    await deps.beforeSend?.();
    const deadline = deps.now() + HEARD_WITHIN_MS;
    const send = () => sendWhenHeard(deps.chat, { chatId, messages: [{ role: MessageRole.USER, content: message }], clientMessageId }, { deadline, now: deps.now, sleep: deps.sleep, call: SEND });
    try {
      return await sendWithDaemonWait({ action: () => send().catch((err: unknown) => (isUnsure(err) ? send() : Promise.reject(err))) });
    } catch (err) {
      // An attempt that failed here had got there, with other words: the agent has the request.
      if (codeOf(err) === Code.AlreadyExists) return { queued: false };
      throw err;
    }
  }

  /** What the voice is told of a message that waits. */
  async function whenRead(): Promise<string> {
    const activity = await deps.chatId().then((chatId) => deps.chat.getChat({ chatId }, { timeoutMs: 2_000 })).then((r) => r.chat?.activity, () => undefined);
    return activity === ChatActivity.AWAITING_INPUT
      ? "The chat's agent has the message, but it is waiting for the user's answer or approval in the app and reads it after that. Tell the user."
      : "The chat's agent is busy with earlier work and reads this at its next step.";
  }

  const spawn: ClientTool = async (args) => {
    const refused = (error: string) => ({ content: JSON.stringify({ error }), isError: true });
    const message = handOffMessage(args);
    if (!message) return refused("prompt is required.");
    const mine = request;
    if (mine.sent) {
      const has = await mine.sent.then(() => true, () => false);
      if (has) return refused("Not sent again: the chat's agent already has this request. If the user asked for something that was not in it, ask them to say that part again.");
    }
    const sent = deliver(message, mine.id);
    mine.sent = sent;

    let timer: ReturnType<typeof setTimeout> | undefined;
    const late = new Promise<null>((resolve) => {
      timer = setTimeout(() => resolve(null), deps.answerWithinMs ?? ANSWER_WITHIN_MS);
    });
    try {
      const done = await Promise.race([sent, late]);
      if (done) return { content: JSON.stringify({ ok: true, note: `${done.queued ? await whenRead() : "The chat's agent is on it."} You are told when it finishes.` }) };
    } catch (err) {
      return refused(`The chat's agent did not get it: ${clip(err instanceof ConnectError ? err.rawMessage : String(err), 200)}`);
    } finally {
      clearTimeout(timer);
    }
    // Still going: the chat's machine is starting, or the network is slow.
    sent.catch(() => deps.onUndelivered?.(message));
    return { content: JSON.stringify({ ok: true, pending: true, note: "On its way to the chat's agent, which has not confirmed it yet. Do not send it again; the user is told if it does not arrive." }) };
  };

  return {
    spawn,
    /** The person spoke or typed again: what they ask for now is another request. */
    newRequest(): void {
      request = { id: deps.newId(), sent: null };
    },
  };
}
