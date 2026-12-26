// Copyright (c) 2026 Reliant Labs

/**
 * A chat two people write in (control-plane docs/design/chat-collaboration.md),
 * opened by URL (`/c/shop-chat-collab`) and never listed, as each reader sees
 * it:
 *
 *   chat-collab-owner     Alex's own chat, in which Maya (a reply member) wrote
 *   chat-collab-manage    Jon's chat, Alex a manage member who wrote in it
 *   chat-collab-reply     the same, Alex at reply
 *   chat-collab-view      the same, Alex at view
 *   chat-collab-unset     the same, from a server that names no level
 *   chat-collab-question  Alex at reply, the agent parked on a question
 *   chat-collab-funded    Alex at reply, Jon's chat on Jon's own AI account:
 *                         a send is refused (chat_personally_funded)
 *   chat-collab-waiting   Alex at reply, Alex's message held for the org's
 *                         AI accounts: the member's wait line
 *   chat-collab-owner-waiting  Alex's own chat, Maya's message held for the
 *                         org's AI accounts: the owner's wait note
 *
 * Every human message carries its author (Message.author_user_id /
 * author_name), so each is labelled. Times are relative to the pack clock.
 */
import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { ChatAccessLevel, ChatActivity, ChatService, ListMessagesResponseSchema, UsageLimitWaitReason, WorkflowState, WorkflowStopReason, type Chat, type Message } from "@/gen/reliant/v1/chat_pb";
import { QuestionService } from "@/gen/reliant/v1/question_pb";
import { ChatStreamEventSchema, EntityType, StreamingService, UserUpdateType, type StreamChatUpdatesRequest } from "@/gen/reliant/v1/streaming_pb";

import { failing } from "../../overlay";
import { defineFixturePack, type FixturePack } from "../../transport";
import { chatHandlers, LATEST_SEQUENCE } from "../handlers/reliant/chats";
import { chatStreamEvents, untilAborted } from "../handlers/reliant/streaming";
import { serve } from "../handlers/serve";
import { decodeFixtureJson } from "../packJson";
import { DEMO_ORG, MINUTE, demoNow } from "../shopStory";
import { APP_USER, chat } from "../workspace";

/** The chat's id: open it at /c/shop-chat-collab. */
export const COLLAB_CHAT_ID = "shop-chat-collab";
const JON = "user-jon";
const MAYA = "user-maya";

type Reader = "owner" | "manage" | "reply" | "view" | "unset";

const iso = (ago: number) => new Date(demoNow() - ago).toISOString();

function message(seq: number, ago: number, role: "user" | "assistant", content: string, author?: { id?: string; name: string }) {
  const id = `sc-collab-m${seq}`;
  const assistant = role === "assistant";
  return {
    id, chatId: COLLAB_CHAT_ID, seq: String(seq), thread: COLLAB_CHAT_ID,
    role: assistant ? "MESSAGE_ROLE_ASSISTANT" : "MESSAGE_ROLE_USER", streamingState: "STREAMING_STATE_COMPLETE",
    ...(assistant ? { model: "claude-sonnet-5", agent: "agent" } : {}),
    contentBlocks: [{ id: `${id}-b0`, type: "CONTENT_BLOCK_TYPE_TEXT", content, index: 0 }],
    attachments: [], createdAt: iso(ago), updatedAt: iso(ago), sequenceNumber: String(seq),
    ...(author?.id ? { authorUserId: author.id } : {}),
    ...(author ? { authorName: author.name } : {}),
  };
}

/** Alex's own chat, Maya replying; or Jon's chat, Alex replying. */
function transcript(reader: Reader, waiting = false): Message[] {
  const owner = reader === "owner" ? { name: APP_USER.name } : { name: "Jon" };
  const member = reader === "owner" ? { id: MAYA, name: "Maya" } : { id: APP_USER.id, name: APP_USER.name };
  const messages = [
    message(1, 40 * MINUTE, "user", "The cart total is off by a cent when a coupon and tax apply together. Find where it rounds.", owner),
    message(2, 38 * MINUTE, "assistant", "It rounds twice: once in `applyCoupon` and again in `taxFor`. I'll move the rounding to the end of `cartTotal` and add a test for the coupon-plus-tax case."),
    message(3, 20 * MINUTE, "user", "Can you also check the invoice PDF? It calls `taxFor` on its own.", member),
    message(4, 18 * MINUTE, "assistant", "Good catch: the invoice rounds per line. I changed it to use `cartTotal` as well, and the PDF snapshot test passes."),
    // The member's message the run now waits to answer.
    ...(waiting ? [message(5, 2 * MINUTE, "user", "Please also round the shipping line the same way.", member)] : []),
  ];
  return decodeFixtureJson(ListMessagesResponseSchema, { messages }).messages;
}

/** The hold a member's turn waits in, as the server words it to the owner (handlers chatproto.CollaboratorHoldWhy). */
const COLLABORATOR_HOLD = "your organization's AI accounts (waiting for the organization's accounts; collaborators' messages never use a personal account)";

function collabChat(reader: Reader, waiting = false): Chat {
  const c = chat({
    id: COLLAB_CHAT_ID, title: "Fix the cent rounding in cart totals", activity: waiting ? ChatActivity.WAITING_FOR_USAGE_LIMIT : ChatActivity.IDLE,
    workflowState: waiting ? WorkflowState.ACTIVE : WorkflowState.STOPPED, workflowStopReason: waiting ? WorkflowStopReason.UNSPECIFIED : WorkflowStopReason.COMPLETED,
    ago: 18 * MINUTE,
  });
  // The org whose roster names Jon and Maya (handlers/account.ts).
  c.orgId = DEMO_ORG;
  if (waiting) {
    c.usageLimitWaitReason = UsageLimitWaitReason.COLLABORATOR_ORG_ACCOUNTS;
    // The owner reads who and when; a member at reply, the reason alone.
    if (reader === "owner") {
      c.usageLimitProvider = COLLABORATOR_HOLD;
      c.usageLimitProbing = true;
      c.usageLimitResumesAt = new Date(demoNow() + 4 * MINUTE).toISOString();
    }
  }
  if (reader === "owner") return c;
  c.userId = JON;
  c.viewerAccess = true;
  const levels: Partial<Record<Reader, ChatAccessLevel>> = {
    manage: ChatAccessLevel.MANAGE,
    reply: ChatAccessLevel.REPLY,
    view: ChatAccessLevel.VIEW,
  };
  if (levels[reader] !== undefined) c.accessLevel = levels[reader];
  return c;
}

const QUESTION = JSON.stringify({
  type: "ask_user",
  questions: [{ question: "Should the invoice show the rounding adjustment as its own line?", options: [{ label: "Yes, as its own line" }, { label: "No, fold it into the total" }] }],
});

const key = (name: string) => `${ChatService.typeName}/${name}`;

function handlers(reader: Reader, question: boolean, waiting: boolean): MockHandlers {
  const base = chatHandlers() as unknown as MockHandlers;
  const ours = (chatId: string | undefined) => chatId === COLLAB_CHAT_ID;
  return {
    ...serve(ChatService, {
      getChat: (req) => (ours(req.chatId) ? { chat: collabChat(reader, waiting) } : (base[key("GetChat")]!(req) as never)),
      listMessages: (req) => {
        if (!ours(req.chatId)) return base[key("ListMessages")]!(req) as never;
        const messages = req.threadId && req.threadId !== COLLAB_CHAT_ID ? [] : transcript(reader, waiting);
        return { messages, total: messages.length, count: messages.length, hasMore: false, oldestSeq: 1n };
      },
      getWorkflowExecutions: (req) => (ours(req.chatId) ? { allRootWorkflows: [] } : (base[key("GetWorkflowExecutions")]!(req) as never)),
    }),
    ...serve(QuestionService, {
      listPendingQuestions: (req) => ({
        questions:
          question && ours(req.chatId)
            ? [{ questionId: "sc-collab-q1", chatId: COLLAB_CHAT_ID, threadId: COLLAB_CHAT_ID, status: "pending", metadata: QUESTION, createdAt: iso(2 * MINUTE) }]
            : [],
      }),
      listAsyncQuestions: () => ({ questions: [] }),
    }),
  };
}

async function* stream(reader: Reader, waiting: boolean, req: StreamChatUpdatesRequest, ctx: { signal?: AbortSignal } | undefined) {
  if (req.chatId !== COLLAB_CHAT_ID) {
    yield* chatStreamEvents(req.chatId);
  } else {
    const messages = transcript(reader, waiting);
    yield create(ChatStreamEventSchema, {
      event: {
        case: "snapshot",
        value: {
          messages, otherUpdates: [], latestSequence: LATEST_SEQUENCE, total: messages.length, hasMore: false,
          oldestSeq: 1n, threadTokenCount: 9_200n, compactionThreshold: 120_000n, activeWorkflows: [],
        },
      },
    });
    yield create(ChatStreamEventSchema, { event: { case: "caughtUp", value: { latestSequence: LATEST_SEQUENCE } } });
    if (waiting) {
      // The chat's activity as the stream opens with it (handlers/streaming
      // member_activity.go): the chat named, nothing of the owner's.
      const activity = { chat_id: COLLAB_CHAT_ID, activity: ChatActivity.WAITING_FOR_USAGE_LIMIT, working_threads: 1 };
      yield create(ChatStreamEventSchema, {
        event: {
          case: "userUpdates",
          value: {
            updates: [{
              updateType: UserUpdateType.CHAT_ACTIVITY_CHANGED, entityType: EntityType.CHAT, entityId: COLLAB_CHAT_ID,
              chatId: COLLAB_CHAT_ID, dataJson: JSON.stringify(activity),
            }],
          },
        },
      });
    }
  }
  await untilAborted(ctx?.signal);
}

export function chatCollabOverlay(reader: Reader, { question = false, funded = false, waiting = false } = {}): FixturePack {
  const name = `chat-collab-${funded ? "funded" : question ? "question" : waiting ? (reader === "owner" ? "owner-waiting" : "waiting") : reader}`;
  return defineFixturePack({
    name,
    extends: funded
      ? [
          failing(
            "chat-collab-funded-send",
            ChatService.method.sendMessage,
            Code.FailedPrecondition,
            "this chat runs on Jon's own AI account, so only they can send to it until it is back on the organization's accounts",
            { "x-forge-error-reason": "chat_personally_funded" },
          ),
        ]
      : [],
    scenario: handlers(reader, question, waiting),
    routes: (router) => router.service(StreamingService, { streamChatUpdates: (req: StreamChatUpdatesRequest, ctx) => stream(reader, waiting, req, ctx) }),
  });
}
