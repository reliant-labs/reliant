// Copyright (c) 2026 Reliant Labs

/**
 * A voice call to place in the browser (?fixtures=chat-voice with writes on):
 * the call's chat, which StartChat makes and every write lands in, streamed
 * back as a live server streams it. The voice session itself is a WebSocket
 * and no fixture's: the capture script plays the server's side of it.
 *
 * A call started from another chat of the shop's stays in that chat: what is
 * said, and the work it hands over, join its messages. "Move tax rates behind the pricing config" is
 * shared with the organization.
 *
 * The voice agent's `spawn` starts a sub-agent that keeps running; its
 * `spawn_send` makes that sub-agent ask for approval of a push, or, told to
 * ask, a question. Both can be answered.
 */
import { create, toJson, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { ApprovalService, ApprovalStatus, ApprovalType } from "@/gen/reliant/v1/approval_pb";
import {
  ChatActivity, ChatKindFilter, ChatService, ContentBlockType, DisplayStyle, MessageRole, MessageSchema, StreamingState, VoiceSpeaker, WorkflowState, WorkflowStopReason,
  type ContentBlockSchema, type GetChatResponse, type ListChatsRequest, type Message,
} from "@/gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { LightToolClass, LightToolRunner, LightToolService } from "@/gen/reliant/v1/light_tool_pb";
import { QuestionService } from "@/gen/reliant/v1/question_pb";
import { SharingService } from "@/gen/reliant/v1/sharing_pb";
import { ChatStreamEventSchema, ChatUpdateType, UserStreamEventSchema, UserUpdateType, type ChatStreamEvent, type StreamChatUpdatesRequest, type UserStreamEvent } from "@/gen/reliant/v1/streaming_pb";

import { chatHandlers } from "../handlers/reliant/chats";
import { chatStreamEvents, untilAborted, userStreamEvents } from "../handlers/reliant/streaming";
import { serve } from "../handlers/serve";
import { MINUTE, demoNow } from "../shopStory";
import { CHAT_IDS, chat, workflowIdOf } from "../workspace";

export const VOICE_CHAT_ID = "shop-chat-voice";
const WF = workflowIdOf(VOICE_CHAT_ID);
const AGENT = "th-voice-agent";
const AGENT_TITLE = "Discount codes test";

type Block = MessageInitShape<typeof ContentBlockSchema>;

export function voiceChatPack() {
  const messages: Message[] = [];
  const open = new Map<(e: ChatStreamEvent) => void, string>();
  let spawned = false;
  let startedWork = () => {};
  const working = new Promise<void>((resolve) => (startedWork = resolve));
  let approving = false;
  let asking = false;
  /** The call was made with no project. */
  let general = false;
  let sequence = 0;

  /** How many messages calls added to the shop's other chats. */
  let addedElsewhere = 0;

  const emit = (updateType: ChatUpdateType, entityId: string, data: unknown, chatId = VOICE_CHAT_ID) => {
    sequence++;
    const event = create(ChatStreamEventSchema, {
      event: {
        case: "updates",
        value: {
          latestSequence: BigInt(sequence),
          updates: [{ updateType, sequenceNumber: BigInt(sequence), entityId, chatId, dataJson: JSON.stringify(data), createdAt: new Date(demoNow()).toISOString() }],
        },
      },
    });
    for (const [push, id] of open) if (id === chatId) push(event);
  };

  const add = (role: MessageRole, blocks: Block[], extra: MessageInitShape<typeof MessageSchema> = {}) => {
    const at = new Date().toISOString();
    const id = extra.id ?? `sc-vo-m${messages.length + 1}`;
    const message = create(MessageSchema, {
      id, chatId: VOICE_CHAT_ID, seq: BigInt(messages.length + 1), sequenceNumber: BigInt(messages.length + 1), thread: VOICE_CHAT_ID, role,
      streamingState: StreamingState.COMPLETE, contentBlocks: blocks.map((b, index) => ({ id: `${id}-b${index}`, index, ...b })), createdAt: at, updatedAt: at, ...extra,
    });
    messages.push(message);
    emit(ChatUpdateType.MESSAGE, id, { message: toJson(MessageSchema, message) });
  };
  /** A message in one of the shop's other chats, streamed to it. */
  const addElsewhere = (chatId: string, id: string, role: MessageRole, content: string, displayStyle?: DisplayStyle) => {
    const seq = BigInt(100_000 + ++addedElsewhere);
    const at = new Date(demoNow()).toISOString();
    const message = create(MessageSchema, {
      id, chatId, seq, sequenceNumber: seq, thread: chatId, role, displayStyle, streamingState: StreamingState.COMPLETE, contentBlocks: [{ id: `${id}-b0`, index: 0, ...text(content) }], createdAt: at, updatedAt: at,
    });
    emit(ChatUpdateType.MESSAGE, id, { message: toJson(MessageSchema, message) }, chatId);
  };
  const text = (content: string): Block => ({ type: ContentBlockType.TEXT, content });

  const voiceChat = () =>
    chat({ id: VOICE_CHAT_ID, title: "Voice call · Nov 18, 3:30 PM", phoneChat: true, ...(general ? { generalChat: true, projectId: "" } : {}), activity: spawned ? ChatActivity.RUNNING : ChatActivity.IDLE, workflowState: spawned ? WorkflowState.ACTIVE : WorkflowState.STOPPED, ago: MINUTE });
  /** The calls before this one: ListChats' kind PHONE, and no other list. */
  const earlierCalls = () => [
    chat({ id: "shop-call-rate-limits", title: "Rate limits on checkout", phoneChat: true, activity: ChatActivity.RUNNING, workflowState: WorkflowState.ACTIVE, workingThreads: 1, ago: 4 * 60 * MINUTE }),
    chat({ id: "shop-call-expired-codes", title: "Test for expired discount codes", phoneChat: true, activity: ChatActivity.AWAITING_INPUT, workflowState: WorkflowState.ACTIVE, ago: 26 * 60 * MINUTE }),
    chat({ id: "shop-call-stripe-fees", title: "Questions about Stripe fees", phoneChat: true, generalChat: true, projectId: "", activity: ChatActivity.IDLE, workflowState: WorkflowState.STOPPED, ago: 3 * 24 * 60 * MINUTE }),
    // Shared with the organization.
    { ...chat({ id: "shop-call-old", title: "Voice call · Nov 2, 9:14 AM", phoneChat: true, activity: ChatActivity.IDLE, workflowState: WorkflowState.STOPPED, ago: 16 * 24 * 60 * MINUTE }), visibility: ResourceVisibility.ORG },
  ];
  const approval = () => ({
    // As the builtin agent's manual mode raises it: the command is in the sub-agent's thread, not here.
    id: "appr-voice", chatId: VOICE_CHAT_ID, approvalType: ApprovalType.WORKFLOW_STEP, entityId: "evt-voice", status: ApprovalStatus.PENDING, title: "Approve tool execution?",
    createdAt: new Date(demoNow()).toISOString(), workflowId: AGENT, threadId: AGENT,
  });
  let multipleQuestions = false;
  const questions = () => multipleQuestions ? Array.from({ length: 3 }, (_, i) => ({
    ...question(), questionId: `q-voice-${i}`, threadId: `${AGENT}-${i}`,
    metadata: JSON.stringify({ type: "ask_user", questions: [{ question: `Question ${i + 1}: which rule should the agent use?`, options: Array.from({ length: 12 }, (_, j) => ({ label: `Rule ${j + 1}`, description: "Check the date, the cart total, and the checkout result before continuing." })) }] }),
  })) : [question()];
  const question = () => ({
    questionId: "q-voice", chatId: VOICE_CHAT_ID, workflowId: AGENT, threadId: AGENT, stepId: "agent", status: "pending", createdAt: new Date(demoNow()).toISOString(), async: false, toolCallId: "vo-ask",
    metadata: JSON.stringify({ type: "ask_user", questions: [{ question: "When does a code stop working?", options: [{ label: "At the end of its last day" }, { label: "At the start of its last day" }] }] }),
  });
  /** The sub-agent's own thread: it stopped before a push. */
  const agentMessages = () => [
    create(MessageSchema, {
      id: "sc-vo-a1", chatId: VOICE_CHAT_ID, seq: 900n, sequenceNumber: 900n, thread: AGENT, role: MessageRole.ASSISTANT, streamingState: StreamingState.COMPLETE,
      contentBlocks: [{ id: "sc-vo-a1-b0", index: 0, type: ContentBlockType.TOOL_CALL, toolCallId: "vo-a1", toolName: "shell", input: JSON.stringify({ command: "git push origin test/expired-discount-codes" }) }],
      createdAt: new Date(demoNow()).toISOString(), updatedAt: new Date(demoNow()).toISOString(),
    }),
  ];
  const tree = () => ({
    id: WF, workflowName: "builtin://agent", thread: VOICE_CHAT_ID, origin: "main", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.COMPLETED, createdAt: new Date(demoNow() - MINUTE).toISOString(), steps: [],
    children: spawned
      ? [{ id: AGENT, workflowName: "builtin://agent", thread: AGENT, origin: "spawn", parentId: WF, parentThread: VOICE_CHAT_ID, threadTitle: AGENT_TITLE, state: WorkflowState.ACTIVE, createdAt: new Date(demoNow() - 20_000).toISOString(), children: [], steps: [] }]
      : [],
  });

  const base = chatHandlers() as unknown as MockHandlers;
  const other = (method: string, req: unknown) => base[method]!(req as never) as never;
  const chatRpc = (name: string) => `${ChatService.typeName}/${name}`;
  const mine = (req: { chatId: string }) => req.chatId === VOICE_CHAT_ID;

  const scenario: MockHandlers = {
    ...serve(ChatService, {
      listChats: (req: ListChatsRequest) => {
        if (req.kind !== ChatKindFilter.PHONE) return other(chatRpc("ListChats"), req);
        const calls = [...(messages.length > 0 ? [voiceChat()] : []), ...earlierCalls()];
        return { chats: calls, total: calls.length, lastUserUpdateSequence: 10n, mainWorktrees: [] };
      },
      startChat: (req) => {
        if (messages.length === 0) {
          general = req.generalChat;
          add(MessageRole.USER, [text(req.messages[0]?.content ?? "")]);
          // An empty project's note for the model: a live stream carries it.
          add(MessageRole.SYSTEM, [text("This project has no code yet.")], { displayStyle: DisplayStyle.HIDDEN });
          add(MessageRole.ASSISTANT, [text("Ready.")]);
        }
        return { chat: voiceChat() };
      },
      sendMessage: (req) => {
        const content = req.messages[0]?.content ?? "";
        if (!mine(req)) {
          addElsewhere(req.chatId, req.clientMessageId ?? `elsewhere-${addedElsewhere}`, MessageRole.USER, content);
          return { chatId: req.chatId };
        }
        add(MessageRole.USER, [text(content)]);
        if (content.includes("`spawn`")) {
          spawned = true;
          startedWork();
          add(MessageRole.ASSISTANT, [
            { type: ContentBlockType.TOOL_CALL, toolCallId: "vo1", toolName: "spawn", input: JSON.stringify({ title: AGENT_TITLE, preset: "general", prompt: "Write a test for expired discount codes." }), childWorkflowId: AGENT },
            { type: ContentBlockType.TOOL_RESULT, toolCallId: "vo1", toolName: "spawn", content: `Spawned "${AGENT_TITLE}" as agent_id: ${AGENT} (status: running)`, isError: false },
          ]);
        } else if (content.includes("`spawn_send`") && content.includes("Ask me")) {
          asking = true;
          add(MessageRole.ASSISTANT, [
            { type: ContentBlockType.TOOL_CALL, toolCallId: "vo3", toolName: "spawn_send", input: "{}" },
            { type: ContentBlockType.TOOL_RESULT, toolCallId: "vo3", toolName: "spawn_send", content: "Sent.", isError: false },
          ]);
          multipleQuestions = content.includes("multiple large questions");
          for (const q of questions()) {
            emit(ChatUpdateType.QUESTION, q.questionId, { question_id: q.questionId, chat_id: q.chatId, workflow_id: q.workflowId, thread_id: q.threadId, step_id: q.stepId, status: q.status, metadata: q.metadata, async: false, tool_call_id: q.toolCallId });
          }
        } else if (content.includes("`spawn_send`")) {
          approving = true;
          emit(ChatUpdateType.REFETCH, VOICE_CHAT_ID, {});
          add(MessageRole.ASSISTANT, [
            { type: ContentBlockType.TOOL_CALL, toolCallId: "vo2", toolName: "spawn_send", input: "{}" },
            { type: ContentBlockType.TOOL_RESULT, toolCallId: "vo2", toolName: "spawn_send", content: "Sent.", isError: false },
          ]);
          const a = approval();
          emit(ChatUpdateType.APPROVAL, a.id, { id: a.id, chat_id: a.chatId, approval_type: "workflow_step", entity_id: a.entityId, workflow_id: a.workflowId, thread_id: a.threadId, title: a.title, status: "pending", created_at: a.createdAt });
        }
        return { chatId: VOICE_CHAT_ID };
      },
      pauseChat: (req) => {
        const page = window as { __paused?: string[] };
        page.__paused = [...(page.__paused ?? []), req.chatId];
        return {};
      },
      appendVoiceTranscript: (req) => {
        // A page that sets this plays a server that cannot save.
        if ((window as { __saveDown?: boolean }).__saveDown) throw new ConnectError("the server is unreachable", Code.Unavailable);
        for (const t of req.turns) {
          const person = t.speaker === VoiceSpeaker.PERSON;
          if (!mine(req)) {
            addElsewhere(req.chatId, t.clientTurnId, person ? MessageRole.USER : MessageRole.ASSISTANT, t.text, DisplayStyle.TRANSCRIPT);
            continue;
          }
          add(person ? MessageRole.USER : MessageRole.ASSISTANT, [text(t.cut ? `${t.text} —` : t.text)], { id: t.clientTurnId, displayStyle: DisplayStyle.TRANSCRIPT });
        }
        return { messageIds: req.turns.map((t) => t.clientTurnId) };
      },
      getChat: async (req) => {
        if (mine(req)) {
          // A server slow to say what the call's chat is.
          if ((window as { __chatHeld?: boolean }).__chatHeld) await new Promise(() => undefined);
          return { chat: voiceChat() };
        }
        const earlier = earlierCalls().find((c) => c.id === req.chatId);
        if (earlier) return { chat: earlier };
        const res = (await other(chatRpc("GetChat"), req)) as GetChatResponse;
        return req.chatId === CHAT_IDS.taxRates && res.chat ? { chat: { ...res.chat, visibility: ResourceVisibility.ORG } } : res;
      },
      listMessages: (req) => {
        if (!mine(req)) return other(chatRpc("ListMessages"), req);
        const own = req.threadId === AGENT ? agentMessages() : req.threadId && req.threadId !== VOICE_CHAT_ID ? [] : messages;
        return { messages: own, total: own.length, count: own.length, hasMore: false, oldestSeq: 1n };
      },
      getWorkflowExecutions: (req) => (mine(req) ? { allRootWorkflows: [tree()] } : other(chatRpc("GetWorkflowExecutions"), req)),
    }),
    ...serve(SharingService, { listChatMembers: () => ({ memberCount: 0 }) }),
    ...serve(LightToolService, {
      listLightTools: () => ({
        instructions: "Look things up yourself.",
        tools: [
          { name: "call_status", displayName: "Check this conversation's work", class: LightToolClass.UNTRUSTED_READ, runner: LightToolRunner.CLIENT },
          { name: "web_search", displayName: "Search the web", class: LightToolClass.UNTRUSTED_READ, runner: LightToolRunner.SERVER, withheldAfterUntrusted: true },
          { name: "whats_waiting", displayName: "Check your Inbox", class: LightToolClass.UNTRUSTED_READ, runner: LightToolRunner.CLIENT },
          { name: "gmail_search", displayName: "Search Gmail", app: "gmail", class: LightToolClass.UNTRUSTED_READ, runner: LightToolRunner.SERVER },
          { name: "spawn", displayName: "Start a sub-agent", class: LightToolClass.ACTION, runner: LightToolRunner.CLIENT, withheldAfterUntrusted: true },
          { name: "spawn_send", displayName: "Message a sub-agent", class: LightToolClass.ACTION, runner: LightToolRunner.CLIENT, withheldAfterUntrusted: true },
        ],
      }),
      runLightTool: () => ({ content: "One message.", class: LightToolClass.UNTRUSTED_READ }),
    }),
    ...serve(QuestionService, {
      listPendingQuestions: (req) => (req.chatId === VOICE_CHAT_ID ? { questions: asking ? questions() : [] } : other(`${QuestionService.typeName}/ListPendingQuestions`, req)),
      resolveQuestion: () => {
        asking = false;
        return {};
      },
    }),
    ...serve(ApprovalService, {
      approve: () => {
        approving = false;
        return {};
      },
      deny: () => {
        approving = false;
        return {};
      },
      listApprovalsByChat: (req) =>
        mine(req) ? { approvals: approving ? [approval()] : [], total: approving ? 1 : 0 } : other(`${ApprovalService.typeName}/ListApprovalsByChat`, req),
    }),
  };

  async function* stream(req: StreamChatUpdatesRequest, ctx: { signal?: AbortSignal } | undefined): AsyncGenerator<ChatStreamEvent> {
    const queue: ChatStreamEvent[] = [];
    let wake: () => void = () => {};
    const push = (e: ChatStreamEvent) => {
      queue.push(e);
      wake();
    };
    open.set(push, req.chatId);
    if (mine(req)) {
      yield create(ChatStreamEventSchema, {
        event: { case: "snapshot", value: { messages: [...messages], otherUpdates: [], latestSequence: BigInt(sequence), total: messages.length, hasMore: false, oldestSeq: 1n, threadTokenCount: 2_100n, compactionThreshold: 120_000n, activeWorkflows: [] } },
      });
      yield create(ChatStreamEventSchema, { event: { case: "caughtUp", value: { latestSequence: BigInt(sequence) } } });
    } else yield* chatStreamEvents(req.chatId);
    try {
      while (!ctx?.signal?.aborted) {
        while (queue.length > 0) yield queue.shift()!;
        await new Promise<void>((resolve) => {
          wake = resolve;
          ctx?.signal?.addEventListener("abort", () => resolve(), { once: true });
        });
      }
    } finally {
      open.delete(push);
    }
  }

  /** The user's own stream: once the call starts a sub-agent, that its chat is at work. */
  async function* userStream(ctx: { signal?: AbortSignal } | undefined): AsyncGenerator<UserStreamEvent> {
    yield* userStreamEvents();
    await Promise.race([working, untilAborted(ctx?.signal)]);
    const update = { id: "sc-vo-u1", sequenceNumber: 11n, chatId: VOICE_CHAT_ID, updateType: UserUpdateType.CHAT_ACTIVITY_CHANGED, entityId: VOICE_CHAT_ID, dataJson: JSON.stringify({ chat_id: VOICE_CHAT_ID, activity: ChatActivity.RUNNING, working_threads: 1 }), createdAt: new Date(demoNow()).toISOString() };
    yield create(UserStreamEventSchema, { event: { case: "updates", value: { updates: [update], latestSequence: 11n } } });
    await untilAborted(ctx?.signal);
  }
  return { scenario, stream, userStream };
}
