// @vitest-environment node
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { chatSearchResults, WEB_CHAT_SEARCH_POLICY } from "@reliantlabs/app-core/chat-search";
import { surfacedKind } from "@reliantlabs/app-core/surfaced-tools";
import { createThreadVisibilityCheck, transcriptEntries, type TranscriptThread } from "@reliantlabs/app-core/transcript-entries";
import { CONTENT_BLOCK, DISPLAY_STYLE, mergeStreamingMessages, messageKind, MESSAGE_ROLE } from "@reliantlabs/app-core/transcript-message";
import { mobileTranscriptPolicy, WEB_TRANSCRIPT_POLICY } from "@reliantlabs/app-core/transcript-policy";
import { summarizeSteps } from "@reliantlabs/app-core/turn-work";
import { createChatState, reduceChat, type ChatAction, type ChatState } from "@reliantlabs/sdk/client";
import { describe, expect, it } from "vitest";
import {
  chatSearchCorpus,
  corpusAction,
  corpusMessage,
  transcriptCorpus,
  type CorpusMessage,
  type CorpusScenario,
} from "../../../../../../packages/app-core/test/transcript-corpus";
import { transcriptRules } from "../../../../../../packages/app-core/test/transcript-rules";
import { ApprovalSchema, ApprovalStatus } from "../../../gen/reliant/v1/approval_pb";
import { AgentMessageKind, ContentBlockType, DisplayStyle, MessageRole, MessageSchema, type Message } from "../../../gen/reliant/v1/chat_pb";
import { sortMessagesForDisplay } from "../../../lib/messageOrder";
import { buildSimplifiedTimeline, createFoldKeys, createSegmentReader, type FoldKeys } from "./simplifiedTurns";
import { createSurfacedPredicate } from "./surfacedExecutions";

const message = (m: CorpusMessage) =>
  create(MessageSchema, corpusMessage(m) as unknown as MessageInitShape<typeof MessageSchema>);

/** The rows InterleavedTimeline's simplified thread draws, from the same steps. */
function project(state: ChatState, scenario: CorpusScenario, foldKeys: FoldKeys) {
  const approvals = (scenario.approvals ?? []).map(({ call, status }) =>
    create(ApprovalSchema, { entityId: `block-${call}`, status: status as ApprovalStatus }));
  const isVisible = createThreadVisibilityCheck(state.chatId, null);
  type Item =
    | { type: "message"; message: Message; workflow: { thread: string }; key?: string }
    | { type: "thread-start" | "error" | "info" | "run_output"; id: string; at?: string };
  // The SDK types its messages structurally; web draws them as its generated ones.
  const live = mergeStreamingMessages(state.messages, Object.values(state.streaming)) as unknown as Message[];
  const items = transcriptEntries<Message, TranscriptThread, Item>(sortMessagesForDisplay(live, state.chatId), {
    chatId: state.chatId,
    policy: WEB_TRANSCRIPT_POLICY,
    isVisible,
    collapseSpawns: true,
    threadOf: (thread) => {
      if (thread === state.chatId) return { isMain: true, isSpawn: false };
      const origin = scenario.threads?.[thread];
      return origin ? { isMain: false, isSpawn: origin === "spawn" } : undefined;
    },
    message: (msg, thread) => ({ type: "message", message: msg, workflow: { thread } }),
    threadStart: (_info, thread) => ({ type: "thread-start", id: thread }),
    timeOf: (item) => (item.type === "message" ? item.message.createdAt : item.at),
    events: [
      ...state.errors.map((e) => ({ row: { type: "error" as const, id: e.id, at: e.timestamp }, waitsForHistory: true })),
      ...state.info.map((e) => ({ row: { type: "info" as const, id: e.id, at: e.timestamp } })),
      ...state.runOutputs.map((e) => ({ row: { type: "run_output" as const, id: e.id, at: e.timestamp } })),
    ],
  });
  const segmentsOf = createSegmentReader();
  const rows = buildSimplifiedTimeline(items, {
    segmentsOf,
    workflowOf: (item) => item.workflow,
    isSurfaced: createSurfacedPredicate(state.toolResults, approvals),
    foldKeys,
  });
  return rows.map((row): { key: string; labels: string[] } => {
    if (row.type === "work") {
      const calls = row.work.parts.flatMap((part) => part.callIds
        ?? part.segmentIndexes.flatMap((index) => {
          const segment = segmentsOf(part.message)[index];
          return segment.kind === "tools" ? segment.executions.map((execution) => execution.call.id) : [];
        }));
      const reports = (row.work.events ?? []).map((event) => event.message.id);
      return { key: row.work.key, labels: [`work[${calls.join(",")}]${reports.length ? `+[${reports.join(",")}]` : ""}`] };
    }
    if (row.type !== "message") {
      const name = { "thread-start": "divider", error: "error", info: "info", run_output: "run" }[row.type];
      return { key: `${row.type}-${row.id}`, labels: [`${name}:${row.id}`] };
    }
    const key = row.key ?? row.message.id;
    if (row.slice?.role === "surfaced") {
      const executions = segmentsOf(row.message).flatMap((s) => (s.kind === "tools" ? s.executions : []));
      // One row, one card per call.
      return { key, labels: [row.slice.callIds!.map((id) => {
        const { call } = executions.find((execution) => execution.call.id === id)!;
        const approval = approvals.find((a) => a.entityId === `block-${id}`);
        return `${surfacedKind({ call, result: state.toolResults[id], approval }, WEB_TRANSCRIPT_POLICY.surfaced)}:${id}`;
      }).join(" & ")] };
    }
    const kind = messageKind(row.message);
    return { key, labels: [`${kind === "message" ? "msg" : kind}:${row.message.id}`] };
  });
}

describe("shared transcript corpus", () => {
  it("reads the protobuf wire values it was written against", () => {
    expect([MessageRole.USER, MessageRole.ASSISTANT, MessageRole.SYSTEM, MessageRole.TOOL])
      .toEqual([MESSAGE_ROLE.USER, MESSAGE_ROLE.ASSISTANT, MESSAGE_ROLE.SYSTEM, MESSAGE_ROLE.TOOL]);
    expect([DisplayStyle.INFO, DisplayStyle.WARNING, DisplayStyle.SUCCESS, DisplayStyle.HIDDEN, DisplayStyle.TRANSCRIPT])
      .toEqual([DISPLAY_STYLE.INFO, DISPLAY_STYLE.WARNING, DISPLAY_STYLE.SUCCESS, DISPLAY_STYLE.HIDDEN, DISPLAY_STYLE.TRANSCRIPT]);
    expect([ContentBlockType.TEXT, ContentBlockType.TOOL_CALL, ContentBlockType.TOOL_RESULT, ContentBlockType.THINKING])
      .toEqual([CONTENT_BLOCK.TEXT, CONTENT_BLOCK.TOOL_CALL, CONTENT_BLOCK.TOOL_RESULT, CONTENT_BLOCK.THINKING]);
    expect([AgentMessageKind.COMPLETION, AgentMessageKind.CANCELLED, AgentMessageKind.FAILED, AgentMessageKind.WAIT_RESULT, ApprovalStatus.PENDING])
      .toEqual([2, 3, 4, 7, 1]);
  });

  it.each(transcriptCorpus)("$name", (scenario) => {
    for (const steps of scenario.deliveries) {
      let state = createChatState("chat");
      let rows: ReturnType<typeof project> = [];
      const foldKeys = createFoldKeys();
      steps.forEach((step, index) => {
        state = reduceChat(state, corpusAction(step, message, index + 1) as ChatAction);
        const next = project(state, scenario, foldKeys);
        const keys = next.map(({ key }) => key);
        expect(new Set(keys).size).toBe(keys.length);
        if (scenario.keepsRows === true) expect(keys).toEqual(expect.arrayContaining(rows.map(({ key }) => key)));
        rows = next;
      });
      expect(rows.flatMap(({ labels }) => labels)).toEqual(scenario.rows);
    }
  });

  it("names every intentional difference in a scenario", () => {
    const web = WEB_TRANSCRIPT_POLICY as unknown as Record<string, unknown>;
    const differing = new Set<string>();
    for (const viewer of [false, true]) {
      const native = mobileTranscriptPolicy({ ownerDetails: !viewer, viewer }) as unknown as Record<string, unknown>;
      // A shared reader's narrower `surfaced` is access control, not a platform difference.
      if (!viewer) {
        for (const [kind, drawn] of Object.entries(native.surfaced as object)) {
          if (drawn !== (web.surfaced as Record<string, boolean>)[kind]) differing.add(`surfaced.${kind}`);
        }
      }
      for (const field of Object.keys(web)) if (field !== "surfaced" && native[field] !== web[field]) differing.add(field);
    }
    const named = new Set(transcriptCorpus.flatMap((scenario) => scenario.policy?.split(", ") ?? []));
    // Not visible in rows: checked below.
    named.add("childRunsInHeadline");
    expect([...named].sort()).toEqual([...differing].sort());

    const steps = [{ name: "spawn", state: "running" as const }];
    const headline = (policy: typeof WEB_TRANSCRIPT_POLICY) => summarizeSteps(steps, { policy, childRunsRunning: 2 }).spawnsRunning;
    expect(headline(WEB_TRANSCRIPT_POLICY)).toBe(1);
    expect(headline(mobileTranscriptPolicy({ ownerDetails: true, viewer: false }))).toBe(2);
  });

  it("searches chats under web's policy", () => {
    const { chats } = chatSearchCorpus;
    const ids = (term: string, serverSearch: boolean, failed = false, hits?: typeof chats) =>
      chatSearchResults({ term, chats, hits, serverSearch, failed, policy: WEB_CHAT_SEARCH_POLICY }).map((c) => c.id);
    expect(ids("", false)).toEqual(["new", "mid", "old"]);
    expect(ids("release", false)).toEqual(["old", "mid"]);
    expect(ids("release", true)).toEqual([]);
    expect(ids("release", true, false, chats)).toEqual(["old", "new", "mid"]);
    // Web falls back to title matches when the server search fails.
    expect(ids("release", true, true)).toEqual(["old", "mid"]);
  });
});

describe("shared transcript rules", () => {
  it.each(transcriptRules)("$rule", ({ actual, expected }) => {
    expect(actual()).toEqual(expected);
  });
});
