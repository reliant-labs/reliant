// Copyright (c) 2026 Reliant Labs

/**
 * A call that ends with nothing said leaves a chat nobody asked for. The
 * chat is put away when this call made it and it holds nothing of anyone's:
 * the server's rows say so at that moment, and whatever is unclear keeps it.
 *
 * ARCHIVED, NOT DELETED. The server deletes an archived chat without looking
 * at what is in it, and still saves spoken turns into an archived one, so a
 * row could arrive between the last look and a delete. In an archived chat it
 * is kept; and the chat is looked at again once archived, and restored if
 * anything came.
 */

import type { Client } from "@connectrpc/connect";
import { ChatActivity, ChatState, ContentBlockType, DisplayStyle, MessageRole, type ChatService, type Message } from "../../gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../../gen/reliant/v1/common_pb";
import type { ChatAudience } from "./chatAudience";
import { textOf } from "./chatView";
import { VOICE_CHAT_BOOTSTRAP, type VoiceChatClients } from "./voiceChat";

export interface EmptyChatDeps {
  clients: Pick<VoiceChatClients, "questions" | "approvals"> & { chat: Pick<Client<typeof ChatService>, "getChat" | "listMessages" | "listQueuedAgentMessages"> };
  audience(chatId: string): Promise<ChatAudience>;
  /** On this device: a draft or an attachment in its composer, another call in it, or the chat open in another tab. */
  inUse(chatId: string): Promise<boolean>;
  /** Takes a person who is looking at the chat back to where they were. Returns the way back to it. */
  leave(chatId: string): () => void;
  archive(chatId: string): Promise<unknown>;
  restore(chatId: string): Promise<unknown>;
  /** The chat holds something and could not be restored: the person is told where it is. */
  leftArchived(chatId: string): void;
  sleep?(ms: number): Promise<void>;
}

const RPC = { timeoutMs: 8_000 };
const ROWS = 50;
/** Waits before another try to restore a chat. */
const RESTORE_AGAIN_MS = [1_000, 3_000];
/** What a chat that only got its setup message can be doing. */
const SETTING_UP = [ChatActivity.IDLE, ChatActivity.RUNNING, ChatActivity.WAITING_FOR_DAEMON];

/**
 * The setup message, the agent's words to it, or a note Reliant hides because
 * it is for the model alone (a project without code): nobody's words are
 * hidden, and what a hidden note goes with has a row of its own.
 */
function isSetup(m: Message): boolean {
  if (m.displayStyle === DisplayStyle.HIDDEN) return true;
  if (m.displayStyle !== undefined && m.displayStyle !== DisplayStyle.UNSPECIFIED) return false;
  if (m.sender || m.attachments.length > 0 || !m.contentBlocks.every((b) => b.type === ContentBlockType.TEXT || b.type === ContentBlockType.THINKING || b.type === ContentBlockType.REDACTED_THINKING)) return false;
  return m.role === MessageRole.ASSISTANT || (m.role === MessageRole.USER && textOf(m) === VOICE_CHAT_BOOTSTRAP);
}

/** Whether the server holds nothing of `chatId` but its setup, and it is as the call made it. */
async function untouched(d: EmptyChatDeps, chatId: string, title: string, archived: boolean): Promise<boolean> {
  const [{ chat }, page, queued, questions, approvals, audience] = await Promise.all([
    d.clients.chat.getChat({ chatId }, RPC),
    d.clients.chat.listMessages({ chatId, recent: ROWS }, RPC), // every thread: a sub-agent's too
    d.clients.chat.listQueuedAgentMessages({ chatId, threadId: chatId }, RPC),
    d.clients.questions.listPendingQuestions({ chatId }, RPC),
    d.clients.approvals.listApprovalsByChat({ chatId }, RPC),
    d.audience(chatId),
  ]);
  return (
    !!chat &&
    chat.title === title &&
    // Archiving stops the setup turn, whatever that leaves as its activity.
    (archived || (chat.state !== ChatState.ARCHIVED && SETTING_UP.includes(chat.activity))) &&
    chat.workingThreads <= 1 &&
    chat.visibility !== ResourceVisibility.ORG &&
    audience === null &&
    !page.hasMore &&
    page.messages.some((m) => m.role === MessageRole.USER) &&
    page.messages.every(isSetup) &&
    queued.messages.length === 0 &&
    questions.questions.length === 0 &&
    approvals.approvals.length === 0
  );
}

/** Puts away the chat a call made, if it is empty. Whether it did. */
export async function putAwayIfEmpty(d: EmptyChatDeps, chatId: string, title: string): Promise<boolean> {
  const empty = async (archived: boolean) => {
    try {
      // Whether it is in use is asked last: the server's answers take long enough to start a call in it.
      return (await untouched(d, chatId, title, archived)) && !(await d.inUse(chatId));
    } catch {
      return false; // not known is not empty
    }
  };
  if (!(await empty(false))) return false;
  const comeBack = d.leave(chatId);
  try {
    await d.archive(chatId);
    if (await empty(true)) return true;
  } catch {
    // It may have been archived all the same.
  }
  // Something arrived in between, or nobody can say: the chat is theirs again.
  const sleep = d.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const restore = () => d.restore(chatId).then(() => true, () => false);
  let restored = await restore();
  for (const ms of RESTORE_AGAIN_MS) {
    if (restored) break;
    await sleep(ms);
    restored = await restore();
  }
  if (!restored) d.leftArchived(chatId);
  comeBack();
  return false;
}
