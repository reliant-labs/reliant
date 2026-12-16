// Copyright (c) 2026 Reliant Labs

/**
 * A chat the harness opens by URL, and that no list names: an agent that
 * waits instead of polling (wait_for). Three waits, one of each ending:
 *
 *   1. PR acme/shop#5180 to merge: met, and its result resumed the chat;
 *   2. checks to pass on #5190 AND an approving review on it (mode all): the
 *      checks passed, the review never came, and the wait timed out;
 *   3. PR acme/shop#5190 to merge, open, timing out in 23h: the transcript's
 *      card and the composer's band, with Cancel.
 *
 * An overlay (../overlays.ts `chat-waits`, and `chat-waits-degraded`, where
 * the open wait has lost its GitHub access): its GetChat, ListMessages,
 * GetWorkflowExecutions, ListWaits and StreamChatUpdates answers come first
 * for WAITS_CHAT_ID; every other chat goes to the pack's own handler. Every
 * time is relative to the pack clock.
 */
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { ChatActivity, ChatService, ListMessagesResponseSchema, WorkflowState, WorkflowStopReason, type Message } from "@/gen/reliant/v1/chat_pb";
import { ChatStreamEventSchema, type StreamChatUpdatesRequest } from "@/gen/reliant/v1/streaming_pb";
import {
  GitHubChecksCondition_Conclusion,
  GitHubPullRequestCondition_ReviewState,
  GitHubPullRequestCondition_Until,
  WaitConditionSchema,
  WaitMode,
  WaitOutcome,
  WaitSchema,
  WaitService,
  WaitState,
  type Wait,
} from "@/gen/reliant/v1/wait_pb";

import { chatHandlers, LATEST_SEQUENCE } from "../handlers/reliant/chats";
import { chatStreamEvents, untilAborted } from "../handlers/reliant/streaming";
import { serve } from "../handlers/serve";
import { decodeFixtureJson } from "../packJson";
import { HOUR, MINUTE, demoNow } from "../shopStory";
import { chat } from "../workspace";

/** The chat's id: e2e/visual and the screenshot script write it out. */
export const WAITS_CHAT_ID = "shop-chat-waits";
const REPO = "acme/shop";
/** The chat started two days ago. */
const DAY = 24 * HOUR;
const START = 2 * DAY + 3 * HOUR;

/** An instant `ago` ms before the pack clock. */
const ago = (ms: number) => demoNow() - ms;
const iso = (ms: number) => new Date(ago(ms)).toISOString();

type Block = Record<string, unknown>;

function message(seq: number, at: number, role: "user" | "assistant", blocks: Block[], extra: Record<string, unknown> = {}) {
  const id = `sc-wt-m${seq}`;
  const assistant = role === "assistant";
  return {
    id, chatId: WAITS_CHAT_ID, seq: String(seq), thread: WAITS_CHAT_ID,
    role: assistant ? "MESSAGE_ROLE_ASSISTANT" : "MESSAGE_ROLE_USER", streamingState: "STREAMING_STATE_COMPLETE",
    ...(assistant ? { model: "claude-sonnet-5", agent: "agent" } : {}),
    contentBlocks: blocks.map((b, j) => ({
      id: `${id}-b${j}`, ...b, index: j,
      ...(b.type === "CONTENT_BLOCK_TYPE_TOOL_CALL" ? { startedAt: iso(at - j * 1_000), completedAt: iso(at - j * 1_000 - 900) } : {}),
    })),
    attachments: [], createdAt: iso(at), updatedAt: iso(at), sequenceNumber: String(seq),
    ...extra,
  };
}

const text = (content: string): Block => ({ type: "CONTENT_BLOCK_TYPE_TEXT", content });

/** A wait_for call and its result, as the tool writes them. */
function waitFor(id: string, input: Record<string, unknown>, result: Record<string, unknown>): Block[] {
  return [
    { type: "CONTENT_BLOCK_TYPE_TOOL_CALL", toolCallId: id, toolName: "wait_for", input: JSON.stringify(input), toolCallStatus: "TOOL_CALL_STATUS_COMPLETED" },
    { type: "CONTENT_BLOCK_TYPE_TOOL_RESULT", toolCallId: id, toolName: "wait_for", content: JSON.stringify(result), isError: false },
  ];
}

/** A wait's result, delivered into the waiting thread's own mailbox. */
function waitResult(seq: number, at: number, subject: string, body: string) {
  return message(seq, at, "user", [text(body)], {
    sender: { threadId: WAITS_CHAT_ID, title: "", kind: "AGENT_MESSAGE_KIND_WAIT_RESULT", subject },
  });
}

// When each wait was registered and decided.
const W1_AT = START - 10 * MINUTE;
const W1_MET = 36 * HOUR;
const W2_AT = W1_MET - 20 * MINUTE;
const W2_DEADLINE = W2_AT - 12 * HOUR;
const W3_AT = 50 * MINUTE;
const W3_DEADLINE = -(23 * HOUR + 10 * MINUTE);

const W1_NOTE = "Rebase checkout-totals onto main and re-run the migration test.";
const W2_NOTE = "Merge #5190 once it is approved; otherwise ask Sam for a review.";
const W3_NOTE = "Tell Alex the checkout fix is live once #5190 is in.";

function transcript(): Message[] {
  const messages = [
    message(1, START, "user", [text("Once the tax-rates PR (#5180) merges, rebase checkout-totals onto main and re-run the migration test. No need to keep polling it.")]),
    message(2, W1_AT, "assistant", [
      text("I'll wait for #5180 to merge rather than poll it, and pick this up the moment it does."),
      ...waitFor(
        "wt1",
        { conditions: [{ kind: "github.pr", repo: REPO, number: 5180, until: "merged" }], timeout: "3d", resume_note: W1_NOTE, title: "PR #5180 merged" },
        { wait_id: "w_1", state: "open", deadline: iso(W1_AT - 3 * DAY) },
      ),
    ]),
    waitResult(3, W1_MET, "PR #5180 merged", [
      `Wait resolved: PR ${REPO}#5180 merged (merge commit 3f9c2ab) — waited 13h 50m.`,
      "Condition (any): github.pr #5180 merged",
      `Your note: ${W1_NOTE}`,
    ].join("\n")),
    message(4, W2_AT, "assistant", [
      text("Rebased checkout-totals onto main and the migration test passes. I opened #5190; now I'll wait for its checks and a review."),
      ...waitFor(
        "wt2",
        {
          conditions: [
            { kind: "github.checks", repo: REPO, pr: 5190, conclusion: "success" },
            { kind: "github.pr", repo: REPO, number: 5190, until: "review", review_state: "approved" },
          ],
          mode: "all", timeout: "12h", resume_note: W2_NOTE,
        },
        { wait_id: "w_2", state: "open", deadline: iso(W2_DEADLINE) },
      ),
    ]),
    waitResult(5, W2_DEADLINE, "Checks and review on #5190", [
      "Wait timed out after 12h: checks passed on #5190, no approving review yet (last checked 1 min ago).",
      "Condition (all): github.checks #5190 success · github.pr #5190 review approved",
      `Your note: ${W2_NOTE}`,
    ].join("\n")),
    message(6, W3_AT, "assistant", [
      text("Sam approved #5190. It is queued to merge; I'll wait for that and then tell Alex the fix is live."),
      ...waitFor(
        "wt3",
        { conditions: [{ kind: "github.pr", repo: REPO, number: 5190, until: "merged" }], timeout: "1d", resume_note: W3_NOTE },
        { wait_id: "w_3", state: "open", deadline: iso(W3_DEADLINE) },
      ),
      text("Waiting on #5190 to merge. This chat resumes here when it does."),
    ]),
  ];
  return decodeFixtureJson(ListMessagesResponseSchema, { messages }).messages;
}

const pr = (number: number, until: GitHubPullRequestCondition_Until, reviewState = GitHubPullRequestCondition_ReviewState.UNSPECIFIED) =>
  create(WaitConditionSchema, { kind: { case: "githubPullRequest", value: { repository: REPO, number, until, reviewState } } });

function waits(degraded: boolean): Wait[] {
  const ts = (ms: number) => timestampFromMs(ago(ms));
  const common = { chatId: WAITS_CHAT_ID, threadId: WAITS_CHAT_ID, mode: WaitMode.ANY };
  return [
    create(WaitSchema, {
      ...common, id: "w_3", toolCallId: "wt3", title: "PR #5190 merged",
      conditions: [pr(5190, GitHubPullRequestCondition_Until.MERGED)], leafStatus: [{ index: 0, met: false }],
      resumeNote: W3_NOTE, deadline: ts(W3_DEADLINE), state: WaitState.OPEN, createdAt: ts(W3_AT),
      nextCheckAt: ts(-12 * MINUTE), checkCount: 4, lastCheckedAt: ts(3 * MINUTE),
      degraded: degraded ? "github_reconnect_needed" : "",
    }),
    create(WaitSchema, {
      ...common, id: "w_2", toolCallId: "wt2", title: "Checks and review on #5190", mode: WaitMode.ALL,
      conditions: [
        create(WaitConditionSchema, {
          kind: { case: "githubChecks", value: { repository: REPO, target: { case: "pullNumber", value: 5190 }, conclusion: GitHubChecksCondition_Conclusion.SUCCESS } },
        }),
        pr(5190, GitHubPullRequestCondition_Until.REVIEW, GitHubPullRequestCondition_ReviewState.APPROVED),
      ],
      leafStatus: [{ index: 0, met: true }, { index: 1, met: false }],
      resumeNote: W2_NOTE, deadline: ts(W2_DEADLINE), state: WaitState.DELIVERED, outcome: WaitOutcome.TIMED_OUT,
      createdAt: ts(W2_AT), resolvedAt: ts(W2_DEADLINE), deliveredAt: ts(W2_DEADLINE), deliveredMessageId: "sc-wt-m5",
    }),
    create(WaitSchema, {
      ...common, id: "w_1", toolCallId: "wt1", title: "PR #5180 merged",
      conditions: [pr(5180, GitHubPullRequestCondition_Until.MERGED)], leafStatus: [{ index: 0, met: true }],
      resumeNote: W1_NOTE, deadline: ts(W1_AT - 3 * DAY), state: WaitState.DELIVERED, outcome: WaitOutcome.MET,
      createdAt: ts(W1_AT), resolvedAt: ts(W1_MET), deliveredAt: ts(W1_MET), deliveredMessageId: "sc-wt-m3",
    }),
  ];
}

const key = (name: string) => `${ChatService.typeName}/${name}`;

/** The pack's chat handlers, with the waits chat (and its waits) answered first. */
export function waitsChatHandlers({ degraded = false }: { degraded?: boolean } = {}): MockHandlers {
  const base = chatHandlers() as unknown as MockHandlers;
  return {
    ...serve(ChatService, {
      getChat: (req) =>
        req.chatId === WAITS_CHAT_ID
          ? { chat: chat({ id: WAITS_CHAT_ID, title: "Rebase checkout-totals once the tax-rates PR merges", activity: ChatActivity.IDLE, workflowState: WorkflowState.STOPPED, workflowStopReason: WorkflowStopReason.COMPLETED, ago: W3_AT - 2 * MINUTE }) }
          : (base[key("GetChat")]!(req) as never),
      listMessages: (req) => {
        if (req.chatId !== WAITS_CHAT_ID) return base[key("ListMessages")]!(req) as never;
        const messages = req.threadId && req.threadId !== WAITS_CHAT_ID ? [] : transcript();
        return { messages, total: messages.length, count: messages.length, hasMore: false, oldestSeq: 1n };
      },
      getWorkflowExecutions: (req) => (req.chatId === WAITS_CHAT_ID ? { allRootWorkflows: [] } : (base[key("GetWorkflowExecutions")]!(req) as never)),
    }),
    ...serve(WaitService, {
      listWaits: (req) => ({ waits: req.chatId === WAITS_CHAT_ID ? waits(degraded) : [] }),
    }),
  };
}

/** The chat stream: the waits chat's snapshot, or the pack's own; then open until aborted. */
export async function* waitsChatStream(req: StreamChatUpdatesRequest, ctx: { signal?: AbortSignal } | undefined) {
  if (req.chatId !== WAITS_CHAT_ID) {
    yield* chatStreamEvents(req.chatId);
  } else {
    const messages = transcript();
    yield create(ChatStreamEventSchema, {
      event: {
        case: "snapshot",
        value: {
          messages, otherUpdates: [], latestSequence: LATEST_SEQUENCE, total: messages.length, hasMore: false,
          oldestSeq: 1n, threadTokenCount: 18_400n, compactionThreshold: 120_000n, activeWorkflows: [],
        },
      },
    });
    yield create(ChatStreamEventSchema, { event: { case: "caughtUp", value: { latestSequence: LATEST_SEQUENCE } } });
  }
  await untilAborted(ctx?.signal);
}
