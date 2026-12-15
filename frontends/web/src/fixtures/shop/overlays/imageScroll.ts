// Copyright (c) 2025 Reliant Labs

/**
 * A chat the measurement spec (e2e/visual/chat-image-scroll.measure.ts) opens
 * by URL, and that no list names: a long transcript (IMAGE_SCROLL_GROUPS
 * user/assistant pairs, so far more rows than the virtualizer keeps mounted)
 * in which most pairs carry an image, every kind the timeline draws:
 *
 *   i % 4 == 0  a generate_image call whose result carries a PNG attachment
 *               (MessageGeneratedImages, in the message flow)
 *   i % 4 == 1  a present_image call with a caption (the same component, captioned)
 *   i % 4 == 2  markdown prose with `![alt](https://img.visual.invalid/md-N.png)`
 *               (MarkdownRenderer's MarkdownImage; the spec serves those URLs)
 *   i % 4 == 3  plain prose, so the rows between the images differ in height
 *
 * GetAttachment answers with real PNG bytes after IMAGE_SCROLL_DELAY_MS, the
 * stand-in for the network: the bytes are 800x1000 (portrait) or 1000x400
 * (landscape), never the 16:9 the loading placeholder reserves, so a row whose
 * image has not decoded yet differs in height from the same row once it has.
 *
 * An overlay (../overlays.ts `chat-image-scroll`): its GetChat, ListMessages,
 * GetWorkflowExecutions, GetAttachment and StreamChatUpdates answers come
 * first for IMAGE_SCROLL_CHAT_ID; every other chat goes to the pack's own.
 */
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";
import { Code, ConnectError } from "@connectrpc/connect";

import { AttachmentService, GetAttachmentResponseSchema } from "@/gen/reliant/v1/attachment_pb";
import {
  ChatActivity,
  ChatService,
  ListMessagesResponseSchema,
  WorkflowState,
  WorkflowStopReason,
  type Message,
  type WorkflowExecutionSchema,
} from "@/gen/reliant/v1/chat_pb";
import { ChatStreamEventSchema, type StreamChatUpdatesRequest } from "@/gen/reliant/v1/streaming_pb";

import { chatHandlers, LATEST_SEQUENCE } from "../handlers/reliant/chats";
import { chatStreamEvents, untilAborted } from "../handlers/reliant/streaming";
import { decodeFixtureJson } from "../packJson";
import { MINUTE, demoNow } from "../shopStory";
import { serve } from "../handlers/serve";
import { chat, workflowIdOf } from "../workspace";

export const IMAGE_SCROLL_CHAT_ID = "shop-chat-image-scroll";
/** The same transcript with the images replaced by prose: the measurement's control. */
export const IMAGE_SCROLL_CONTROL_CHAT_ID = "shop-chat-image-scroll-text";
const isOurs = (chatId: string) => chatId === IMAGE_SCROLL_CHAT_ID || chatId === IMAGE_SCROLL_CONTROL_CHAT_ID;
/** How many user/assistant pairs the transcript has. */
export const IMAGE_SCROLL_GROUPS = 60;
/** The artificial network delay of every GetAttachment (ms). */
export const IMAGE_SCROLL_DELAY_MS = 80;
/** Where a markdown image points; the spec serves it (e2e/visual/chat-image-scroll.measure.ts). */
export const IMAGE_SCROLL_MARKDOWN_URL = "https://img.visual.invalid/md-";

// A 800x1000 and a 1000x400 palette PNG (a 50px checker of four colours).
const PORTRAIT_B64 = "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";
const LANDSCAPE_B64 = "iVBORw0KGgoAAAANSUhEUgAAA+gAAAGQCAMAAAAKk7pTAAAADFBMVEUzZszMZjNEqmbdzER+/FujAAAHVklEQVR42u3VyQkAMQwEQR/55+wMBAK/NLUZlEfNrtX+dvs77e+2Pw4Ojp8Og3BwCN0gHBxCNwgHh9ANwsEhdINwcAidg4ND6BwcHAbh4OAwCAeH0A3CwSF0g3BwCN0gHBxCNwgHh9AdFgeH0Dk4OITOwcFhEA4OoRuEg0PoBuHgELpBODiEbhAODqEbhIND6BwcHELn4OAwCAeH0A3CwSF0g3BwCN0gHBxCNwgHh9ANwsEhdA4ODqFzcHAYhIODwyAcHEI3CAeH0A3CwSF0g3BwCN0gHBxCd1gcHELn4OAQOgcHh0E4OIRuEA4OoRuEg0PoBuHgELpBODiEbhAODqFzcHAInYMjy+F5OTj8nw3CwSF0g3BwCN0gHBxCNwgHh9A5ODiEzsHBYRAODg6DcHAI3SAcHEI3CAeH0A3CwSF0g3BwCN1hcXAInYODQ+gcHBwG4eAQukE4OIRuEA4OoRuEg0PoBuHgELpBODiEzsHBIXQODg6DcHAI3SAcHEI3CAeH0A3CwSF0g3BwCN0gHBxC5+DgEDoHB4dBODg4DMLBIXSDcHAI3SAcHEI3CAeH0A3CwSF0h8XBIXQODg6DcHBwGISDQ+gG4eAQukE4OIRuEA4OoRuEg0PoBuHgEDoHB4fQOTg4DMLBkR665+XgmO8QOgeH0A3CwSF0g3BwCN0gHBxCNwgHh9AdFgeH0B0WB4fQOTg4hM7BIXSDcHAI3SAcHEI3CAeH0A3CwSF0h8XBIXSHxcEhdA4ODqFzcAjdIBwcQjcIB4fQDcLBIXSDcHAI3SAcHEJ3WBwcQndYHBxC5+AQukE4OIRuEA4OoRuEg0PoBuHgELpBODiE7rA4OITusDg4hM7BwSF0Dg6hG4SDQ+gG4eAQukE4OIRuEA4OoTssDg6hOywODqFzcHAInYND6Abh4BC6QTg4hG4QDg6hG4SDQ+gG4eAQusPi4BC6w+LgqEP3vBwc8x1C5+AQukE4OIRuEA4OoRuEg0PoBuHgELrD4uAQusPi4BA6BweH0Dk4hG4QDg6hG4SDQ+gG4eAQukE4OITusDg4hO6wODiEzsHBIXQODqEbhIND6Abh4BC6QTg4hG4QDg6hG4SDQ+gOi4ND6A6Lg0PoHBxCNwgHh9ANwsEhdINwcAjdIBwcQjcIB4fQHRYHh9AdFgeH0Dk4OITOwSF0g3BwCN0gHBxCNwgHh9ANwsEhdIfFwSF0h8XBIXQODg6hc3AI3SAcHEI3CAeH0A3CwSF0g3BwCN0gHBxCd1gcHEJ3WBwcdeiel4ODwyAcHEI3CAeH0A3CwSF0g3BwCN0gHBxCNwgHh9A5ODiEzsHBYRAODqEbhIND6Abh4BC6QTg4hG4QDg6hG4SDQ+gcHBxC5+DgMAgHB4dBODiEbhAODqEbhIND6Abh4BC6QTg4hO6wODiEzsHBYRAODg6DcHAI3SAcHEI3CAeH0A3CwSF0g3BwCN0gHBxC5+DgEDoHB4dBODiEbhAODqEbhIND6Abh4BC6QTg4hG4QDg6hc3BwCJ2Dg8MgHBwcBuHgELpBODiEbhAODqEbhIND6Abh4BC6w+LgEDoHR7rD83Jw+D8bhIND6Abh4BC6QTg4hG4QDg6hc3BwCJ2Dg8MgHBwcBuHgELpBODiEbhAODqEbhIND6Abh4BC6w+LgEDoHB4fQOTg4DMLBIXSDcHAI3SAcHEI3CAeH0A3CwSF0g3BwCJ2Dg0PoHBwcBuHgELpBODiEbhAODqEbhIND6Abh4BC6QTg4hM7BwSF0Dg4Og3BwcBiEg0PoBuHgELpBODiEbhAODqEbhIND6A6Lg0PoHBwcBuHg4DAIB4fQDcLBIXSDcHAI3SAcHEI3CAeH0A3CwSF0Dg4OoXNwcBiEgyM9dM/LwTHfIXQODqEbhIND6Abh4BC6QTg4hG4QDg6hOywODqE7LA4OoXNwcAidg0PoBuHgELpBODiEbhAODqEbhIND6A6Lg0PoDouDQ+gcHBxC5+AQukE4OIRuEA4OoRuEg0PoBuHgELpBODiE7rA4OITusDg4hM7BIXSDcHAI3SAcHEI3CAeH0A3CwSF0g3BwCN1hcXAI3WFxcAidg4ND6BwcQjcIB4fQDcLBIXSDcHAI3SAcHEJ3WBwcQndYHBxC5+DgEDoHh9ANwsEhdINwcAjdIBwcQjcIB4fQDcLBIXSHxcEhdIfFwVGH7nk5OOY7hM7BIXSDcHAI3SAcHEI3CAeH0A3CwSF0h8XBIXSHxcEhdA4ODqFzcAjdIBwcQjcIB4fQDcLBIXSDcHAI3WFxcAjdYXFwCJ2Dg0PoHBxCNwgHh9ANwsEhdINwcAjdIBwcQjcIB4fQHRYHh9AdFgeH0Dk4hG4QDg6hG4SDQ+gG4eAQukE4OIRuEA4OoTssDg6hOywODqFzcHAInYND6Abh4BC6QTg4hG4QDg6hG4SDQ+gOi4ND6A6Lg0PoHBwcQufgELpBODiEbhAODqEbhIND6Abh4BC6QTg4hO6wODiE7rA4OMrvAXahKEi233qiAAAAAElFTkSuQmCC";

const AGO = 90 * MINUTE;
const atSeq = (seq: number) => new Date(demoNow() - AGO + seq * 20_000).toISOString();

type Block = Record<string, unknown>;

function message(chatId: string, seq: number, role: "user" | "assistant" | "tool", blocks: Block[], attachments: Block[] = []): Record<string, unknown> {
  const id = `sc-is-m${seq}`;
  const assistant = role === "assistant";
  return {
    id, chatId, seq: String(seq), thread: chatId,
    role: role === "user" ? "MESSAGE_ROLE_USER" : role === "tool" ? "MESSAGE_ROLE_TOOL" : "MESSAGE_ROLE_ASSISTANT",
    streamingState: "STREAMING_STATE_COMPLETE",
    ...(assistant ? { model: "claude-sonnet-5", agent: "agent" } : {}),
    contentBlocks: blocks.map((b, j) => ({
      id: `${id}-b${j}`, ...b, index: j,
      ...(b.type === "CONTENT_BLOCK_TYPE_TOOL_CALL" ? { startedAt: atSeq(seq), completedAt: atSeq(seq) } : {}),
    })),
    attachments, createdAt: atSeq(seq), updatedAt: atSeq(seq), sequenceNumber: String(seq),
  };
}

const text = (content: string): Block => ({ type: "CONTENT_BLOCK_TYPE_TEXT", content });
const attachmentOf = (group: number) => ({
  id: `att-is-${group}`, filename: `render-${group}.png`, size: "5236", mimeType: "image/png", url: `/api/attachments/att-is-${group}`,
});
const isPortrait = (group: number) => group % 8 < 4;

const PROSE = [
  "Here is how the pieces fit together. The cart keeps its lines in a flat list, each line knows its own quantity,",
  "and the totals step walks the list once, applying bundle discounts first and flat codes second. That ordering is",
  "what keeps a code from applying once per unit. I checked the three edge cases you listed and they all hold.",
].join(" ");

function transcript(chatId: string): Message[] {
  const images = chatId === IMAGE_SCROLL_CHAT_ID;
  const messages: Record<string, unknown>[] = [];
  let seq = 0;
  for (let i = 0; i < IMAGE_SCROLL_GROUPS; i++) {
    messages.push(message(chatId, ++seq, "user", [text(`Request ${i + 1}: show me the checkout state for scenario ${i + 1}.`)]));
    const kind = images ? i % 4 : 3;
    const callId = `img${i}`;
    if (kind === 0 || kind === 1) {
      const present = kind === 1;
      const att = attachmentOf(i);
      messages.push(message(chatId, ++seq, "assistant", [
        text(`Scenario ${i + 1}: ${PROSE}`),
        {
          type: "CONTENT_BLOCK_TYPE_TOOL_CALL", toolCallId: callId, toolName: present ? "present_image" : "generate_image",
          input: JSON.stringify(present ? { path: `/tmp/render-${i}.png`, caption: `Checkout state ${i + 1}` } : { prompt: `checkout state ${i + 1}` }),
          toolCallStatus: "TOOL_CALL_STATUS_COMPLETED",
        },
      ]));
      messages.push(message(chatId, ++seq, "tool", [
        { type: "CONTENT_BLOCK_TYPE_TOOL_RESULT", toolCallId: callId, toolName: present ? "present_image" : "generate_image", content: "Image ready.", isError: false },
        { type: "CONTENT_BLOCK_TYPE_IMAGE", content: att.id },
      ], [att]));
      messages.push(message(chatId, ++seq, "assistant", [text("That is the state after the change.")]));
    } else if (kind === 2) {
      messages.push(message(chatId, ++seq, "assistant", [
        text(`Scenario ${i + 1}: ${PROSE}\n\n![checkout ${i + 1}](${IMAGE_SCROLL_MARKDOWN_URL}${i}.png)\n\nThe screenshot above is the rendered state.`),
      ]));
    } else {
      messages.push(message(chatId, ++seq, "assistant", [text(`Scenario ${i + 1}: ${PROSE}\n\n${PROSE}`)]));
    }
  }
  return decodeFixtureJson(ListMessagesResponseSchema, { messages }).messages;
}

function imageScrollChat(chatId: string) {
  return chat({
    id: chatId, title: "Image scroll measurement", activity: ChatActivity.IDLE,
    workflowState: WorkflowState.STOPPED, workflowStopReason: WorkflowStopReason.COMPLETED, ago: AGO,
  });
}

type ExecutionInit = MessageInitShape<typeof WorkflowExecutionSchema>;
const tree = (chatId: string): ExecutionInit[] => [{
  id: workflowIdOf(chatId), workflowName: "builtin://agent", thread: chatId, createdAt: atSeq(1), messageCount: 0, children: [], steps: [],
  origin: "main", state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.COMPLETED,
}];

const bytesOf = (b64: string) => Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
const key = (service: { typeName: string }, name: string) => `${service.typeName}/${name}`;

export function imageScrollHandlers(): MockHandlers {
  const base = chatHandlers() as unknown as MockHandlers;
  return {
    ...serve(ChatService, {
      getChat: (req) => (isOurs(req.chatId) ? { chat: imageScrollChat(req.chatId) } : (base[key(ChatService, "GetChat")]!(req) as never)),
      listMessages: (req) => {
        if (!isOurs(req.chatId)) return base[key(ChatService, "ListMessages")]!(req) as never;
        const messages = req.threadId && req.threadId !== req.chatId ? [] : transcript(req.chatId);
        return { messages, total: messages.length, count: messages.length, hasMore: false, oldestSeq: 1n };
      },
      getWorkflowExecutions: (req) =>
        isOurs(req.chatId) ? { allRootWorkflows: tree(req.chatId) } : (base[key(ChatService, "GetWorkflowExecutions")]!(req) as never),
    }),
    ...serve(AttachmentService, {
      getAttachment: async (req) => {
        const m = /^att-is-(\d+)$/.exec(req.id);
        if (!m) return base[key(AttachmentService, "GetAttachment")]!(req) as never;
        // The measurement spec installs this list in the page; each request is one GetAttachment.
        (globalThis as { __imageScrollFetches?: { id: string; t: number }[] }).__imageScrollFetches?.push({ id: req.id, t: performance.now() });
        await new Promise((resolve) => setTimeout(resolve, IMAGE_SCROLL_DELAY_MS));
        const group = Number(m[1]);
        if (group >= IMAGE_SCROLL_GROUPS) throw new ConnectError("attachment not found", Code.NotFound);
        return create(GetAttachmentResponseSchema, {
          attachment: { ...attachmentOf(group), size: 5236n, userId: "00000000-0000-4000-8000-00000000a1ec", attachmentType: "image" },
          content: bytesOf(isPortrait(group) ? PORTRAIT_B64 : LANDSCAPE_B64),
        });
      },
    }),
  };
}

/** The chat stream: this chat's snapshot, or the pack's own; then open until aborted. */
export async function* imageScrollChatStream(req: StreamChatUpdatesRequest, ctx: { signal?: AbortSignal } | undefined) {
  if (!isOurs(req.chatId)) {
    yield* chatStreamEvents(req.chatId);
  } else {
    const messages = transcript(req.chatId);
    yield create(ChatStreamEventSchema, {
      event: {
        case: "snapshot",
        value: {
          messages, otherUpdates: [], latestSequence: LATEST_SEQUENCE, total: messages.length, hasMore: false,
          oldestSeq: 1n, threadTokenCount: 41_200n, compactionThreshold: 120_000n, activeWorkflows: [],
        },
      },
    });
    yield create(ChatStreamEventSchema, { event: { case: "caughtUp", value: { latestSequence: LATEST_SEQUENCE } } });
  }
  await untilAborted(ctx?.signal);
}
