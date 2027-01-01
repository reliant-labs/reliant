// One case per shared rule, run by both frontends' test suites beside the
// transcript corpus. The corpus draws whole chats; these pin the rules a
// corpus row cannot show, and the ones only one client's policy reaches, so a
// changed rule fails on web and on native.
import {
  chatSearchResults,
  MOBILE_CHAT_SEARCH_POLICY as NATIVE_SEARCH,
  WEB_CHAT_SEARCH_POLICY as WEB_SEARCH,
} from "../src/chat-search";
import { deployedEnvOf, deployOfShellCall } from "../src/deploy-command";
import { surfacedKind, type SurfacedCandidate } from "../src/surfaced-tools";
import {
  createThreadVisibilityCheck,
  isMainThread,
  transcriptEntries,
} from "../src/transcript-entries";
import {
  isBlankAssistantMessage,
  isFoldableActivityMessage,
  isPersonMessage,
  isRoutineActivityMessage,
  mergeStreamingMessages,
  type TranscriptSource,
} from "../src/transcript-message";
import {
  mobileTranscriptPolicy,
  WEB_TRANSCRIPT_POLICY as WEB,
  type TranscriptPolicy,
} from "../src/transcript-policy";
import { contentSegments } from "../src/transcript-segments";
import {
  buildTranscriptTimeline,
  liveFoldIndex,
  type TimelineSegment,
} from "../src/transcript-timeline";
import { summarizeSteps, toolCountKey, toolStepState } from "../src/turn-work";

const NATIVE = mobileTranscriptPolicy({ ownerDetails: true, viewer: false });
const SHARED = mobileTranscriptPolicy({ ownerDetails: false, viewer: true });
const at = (second: number) =>
  new Date(Date.UTC(2027, 0, 1, 0, 0, second)).toISOString();

// ── messages ────────────────────────────────────────────────────────────────

const report = (
  kind: number,
  extra: Partial<TranscriptSource> = {},
): TranscriptSource => ({
  id: "report",
  role: 1,
  sender: { threadId: "child", kind },
  ...extra,
});

// ── segments ────────────────────────────────────────────────────────────────

/** Segments as short strings: text, thought, or the calls. */
const segments = (blocks: Parameters<typeof contentSegments>[0]) =>
  contentSegments(blocks).map((s) =>
    s.kind === "tools"
      ? s.calls.map((c) => c.id).join(",")
      : `${s.kind}:${s.text}`,
  );
const text = (index: number, content: string) => ({ type: 1, index, content });
const call = (index: number, toolCallId: string, toolName = "view") => ({
  type: 2,
  index,
  toolCallId,
  toolName,
});
const answer = (index: number, toolCallId: string, toolName = "view") => ({
  type: 3,
  index,
  toolCallId,
  toolName,
});

// ── entries ─────────────────────────────────────────────────────────────────

type Row = { id: string; at?: string };
type Message = TranscriptSource & { workflowId?: string; second: number };

function entries(
  messages: Message[],
  options: {
    visible?: string;
    events?: Array<{ row: Row; waitsForHistory?: boolean }>;
    hasOlderMessages?: boolean;
  } = {},
) {
  return transcriptEntries<Message, { isMain: boolean; isSpawn: boolean }, Row>(
    messages,
    {
      chatId: "chat",
      policy: WEB,
      threadOf: (thread) => ({ isMain: thread === "chat", isSpawn: false }),
      collapseSpawns: true,
      isVisible: options.visible
        ? (thread) => thread === options.visible
        : undefined,
      message: (m) => ({ id: m.id, at: at(m.second) }),
      threadStart: (_info, thread) => ({ id: `start:${thread}` }),
      handoff: (_info, m) => ({ id: `handoff:${m.id}`, at: at(1) }),
      events: options.events,
      timeOf: (row) => row.at,
      hasOlderMessages: options.hasOlderMessages,
    },
  ).map((row) => row.id);
}
const saved = (
  id: string,
  second: number,
  extra: Partial<Message> = {},
): Message => ({
  id,
  second,
  role: 2,
  contentBlocks: [text(0, id)],
  ...extra,
});

// ── the fold pass ───────────────────────────────────────────────────────────

type Segment = TimelineSegment<{ call: { id: string } }>;
type Reply = TranscriptSource & { segments: Segment[] };
type Item =
  | { type: "message"; message: Reply; workflow: { thread: string } }
  | { type: "error" };

const prose = (value = "words"): Segment => ({ kind: "text", text: value });
const thought: Segment = { kind: "thinking" };
const tools = (...ids: string[]): Segment => ({
  kind: "tools",
  executions: ids.map((id) => ({ call: { id } })),
});
const reply = (
  id: string,
  segments: Segment[],
  thread = "chat",
  extra: Partial<Reply> = {},
): Item => ({
  type: "message",
  message: { id, role: 2, segments, ...extra },
  workflow: { thread },
});
const mail = (id: string, thread?: string): Item => ({
  type: "message",
  message: {
    id,
    thread,
    role: 1,
    sender: { threadId: "child", kind: 1 },
    segments: [],
  },
  workflow: { thread: "chat" },
});

/** Rows as short strings: which kind, its key, and what it holds. */
function timeline(items: Item[], policy: TranscriptPolicy) {
  return buildTranscriptTimeline<Reply, { call: { id: string } }, Item, string>(
    items,
    {
      policy,
      segmentsOf: (message) => message.segments,
      workflowOf: (item) => item.workflow.thread,
      isSurfaced: (execution) => execution.call.id.startsWith("ask"),
    },
  ).map((row) => {
    if (row.type === "work") {
      const { work } = row as Extract<
        typeof row,
        { type: "work"; work: unknown }
      >;
      const calls = work.parts.flatMap((part) =>
        part.segmentIndexes.flatMap((index) => {
          const segment = part.message.segments[index];
          return segment.kind === "tools"
            ? segment.executions.map((e) => e.call.id)
            : [];
        }),
      );
      const reports = (work.events ?? []).map((event) => event.message.id);
      return `work ${work.key} [${[...calls, ...reports].join(",")}]`;
    }
    const { type, message, slice, key } = row as Extract<
      Item,
      { type: "message" }
    > & {
      slice?: {
        role: string;
        segmentIndexes: readonly number[];
        callIds?: readonly string[];
        chrome?: boolean;
      };
      key?: string;
    };
    if (type !== "message") return type;
    if (!slice) return `whole ${message.id}`;
    const holds = slice.callIds ?? slice.segmentIndexes;
    return `${slice.role} ${key ?? message.id} [${holds.join(",")}]${slice.chrome ? " chrome" : ""}`;
  });
}

// ── surfaced calls, deploys, steps, search ──────────────────────────────────

const kindOf = (
  name: string,
  extra: Partial<SurfacedCandidate> = {},
  policy = WEB,
) => surfacedKind({ call: { name }, ...extra }, policy.surfaced);

const chats = [
  { id: "old", title: "Release notes", updatedAt: at(1), lastActive: at(9) },
  { id: "untitled", title: "", updatedAt: at(3), lastActive: at(3) },
  { id: "mid", title: "release checks", updatedAt: at(2), lastActive: at(2) },
];
const ids = (found: Array<{ id: string }>) => found.map((chat) => chat.id);
const search = (
  term: string,
  over: Partial<
    Parameters<typeof chatSearchResults<(typeof chats)[number]>>[0]
  > = {},
) =>
  ids(
    chatSearchResults({
      term,
      chats,
      hits: undefined,
      serverSearch: false,
      policy: WEB_SEARCH,
      ...over,
    }),
  );

export const transcriptRules: Array<{
  rule: string;
  actual: () => unknown;
  expected: unknown;
}> = [
  {
    rule: "an assistant row with nothing to draw is blank",
    actual: () => [
      isBlankAssistantMessage({
        id: "a",
        role: 2,
        contentBlocks: [text(0, "")],
      }),
      isBlankAssistantMessage({
        id: "a",
        role: 2,
        contentBlocks: [text(0, "hi")],
      }),
    ],
    expected: [true, false],
  },
  {
    rule: "another agent's mail is not the person's message",
    actual: () => [isPersonMessage(report(1)), isPersonMessage({ role: 1 })],
    expected: [false, true],
  },
  {
    rule: "a finished sub-agent's report is a routine completion",
    actual: () => [
      isRoutineActivityMessage(report(2)),
      isRoutineActivityMessage(report(1)),
    ],
    expected: [true, false],
  },
  {
    rule: "a warning or an attachment keeps mail out of a fold",
    actual: () => [
      isFoldableActivityMessage(report(2, { displayStyle: 2 })),
      isFoldableActivityMessage(report(1, { attachments: [{}] })),
    ],
    expected: [false, false],
  },
  {
    rule: "a streaming message replaces the saved row of its id in place",
    actual: () =>
      mergeStreamingMessages(
        [
          { id: "a", text: "old" },
          { id: "b", text: "b" },
        ],
        [
          { id: "a", text: "new" },
          { id: "c", text: "c" },
        ],
      ).map((m) => m.text),
    expected: ["new", "b", "c"],
  },
  {
    rule: "consecutive text is one segment",
    actual: () => segments([text(0, "one "), text(1, "two")]),
    expected: ["text:one two"],
  },
  {
    rule: "a call is listed once, however many blocks name it",
    actual: () => segments([call(0, "a"), call(1, "a"), answer(2, "a")]),
    expected: ["a"],
  },
  {
    rule: "a call waits for its name",
    actual: () => segments([call(0, "a", "")]),
    expected: [],
  },
  {
    rule: "a result whose call never arrived is a call",
    actual: () => segments([answer(0, "a")]),
    expected: ["a"],
  },
  {
    rule: "blank reasoning draws nothing",
    actual: () => segments([{ type: 5, index: 0, content: "  \n" }]),
    expected: [],
  },
  {
    rule: "the thread filter leaves other threads out",
    actual: () =>
      entries([saved("a", 1), saved("n", 2, { thread: "node" })], {
        visible: "chat",
      }),
    expected: ["a"],
  },
  {
    rule: "another thread's first message is marked",
    actual: () => entries([saved("n", 1, { thread: "node" })]),
    expected: ["start:node", "n"],
  },
  {
    rule: "a changed workflow on a thread is marked",
    actual: () =>
      entries([
        saved("a", 1, { workflowId: "one" }),
        saved("b", 2, { workflowId: "two" }),
      ]),
    expected: ["a", "handoff:b", "b"],
  },
  {
    rule: "rows between messages are placed by time",
    actual: () =>
      entries([saved("a", 1), saved("b", 5)], {
        events: [{ row: { id: "note", at: at(2) } }],
      }),
    expected: ["a", "note", "b"],
  },
  {
    rule: "an error older than the loaded history waits for its page",
    actual: () =>
      [true, false].map((hasOlderMessages) =>
        entries([saved("a", 5)], {
          events: [{ row: { id: "error", at: at(1) }, waitsForHistory: true }],
          hasOlderMessages,
        }),
      ),
    expected: [["a"], ["error", "a"]],
  },
  {
    rule: "the main thread is the chat id, zero or empty",
    actual: () =>
      ["chat", "0", "", undefined, "node"].map((thread) =>
        isMainThread(thread, "chat"),
      ),
    expected: [true, true, true, true, false],
  },
  {
    rule: "filtering to the main thread shows every spelling of it",
    actual: () =>
      ["chat", "0", "", "node"].map(
        createThreadVisibilityCheck("chat", new Set(["chat"])),
      ),
    expected: [true, true, true, false],
  },
  {
    rule: "a lone message with no tool work keeps its own row",
    actual: () => timeline([mail("m")], NATIVE),
    expected: ["whole m"],
  },
  {
    rule: "mail naming another thread than its workflow is not folded",
    actual: () => timeline([mail("m", "other"), mail("n", "other")], WEB),
    expected: ["whole m", "whole n"],
  },
  {
    rule: "a blank reply stays in the open run",
    actual: () =>
      timeline(
        [
          reply("a", [tools("one")]),
          reply("b", []),
          reply("c", [tools("two")]),
        ],
        WEB,
      ),
    expected: ["work work-a-0 [one,two]"],
  },
  {
    rule: "thinking that leads into calls is part of the work",
    actual: () => timeline([reply("a", [thought, tools("one")])], WEB),
    expected: ["work work-a-1 [one]"],
  },
  {
    rule: "a thought that is not drawn does not split a fold",
    actual: () =>
      timeline(
        [
          reply("a", [tools("one")]),
          reply("t", [thought], "node"),
          reply("c", [tools("two")]),
        ],
        NATIVE,
      ),
    expected: ["work work-a-0 [one,two]"],
  },
  {
    rule: "row keys do not count thoughts that are not drawn",
    actual: () =>
      timeline([reply("a", [thought, prose(), tools("one"), prose()])], NATIVE),
    expected: ["prose a [1]", "work work-a-1 [one]", "prose a:2 [3] chrome"],
  },
  {
    rule: "only a reply's last prose carries its chrome",
    actual: () => timeline([reply("a", [prose(), tools("one"), prose()])], WEB),
    expected: ["prose a [0]", "work work-a-1 [one]", "prose a:2 [2] chrome"],
  },
  {
    rule: "attachments on a reply that only worked keep a row",
    actual: () =>
      timeline(
        [reply("a", [tools("one")], "chat", { attachments: [{}] })],
        WEB,
      ),
    expected: ["work work-a-0 [one]", "prose a [] chrome"],
  },
  {
    rule: "a fold splits at a row that is drawn, and only there",
    actual: () =>
      [WEB, NATIVE].map((policy) =>
        timeline(
          [
            reply("a", [tools("one")]),
            { type: "error" },
            reply("c", [tools("two")]),
          ],
          policy,
        ),
      ),
    expected: [
      ["work work-a-0 [one]", "error", "work work-c-0 [two]"],
      ["work work-a-0 [one,two]"],
    ],
  },
  {
    rule: "adjacent surfaced calls share a row where the policy joins them",
    actual: () =>
      [WEB, NATIVE].map((policy) =>
        timeline([reply("a", [tools("ask1", "ask2")])], policy),
      ),
    expected: [
      ["surfaced a:0:ask1 [ask1,ask2]"],
      ["surfaced a:0:ask1 [ask1]", "surfaced a:0:ask2 [ask2]"],
    ],
  },
  {
    rule: "a shared viewer is drawn no folds",
    actual: () =>
      timeline(
        [reply("a", [tools("one")]), reply("c", [tools("two")])],
        SHARED,
      ),
    expected: [],
  },
  {
    rule: "a fold opening on a report is named by the policy",
    actual: () =>
      [WEB, NATIVE].map((policy) => timeline([mail("m"), mail("n")], policy)),
    expected: [["work work-m [m,n]"], ["work m [m,n]"]],
  },
  {
    rule: "the fold still being worked on is the last row of a running chat",
    actual: () => [
      liveFoldIndex([false, true], true, Boolean),
      liveFoldIndex([false, true], false, Boolean),
      liveFoldIndex([true, false], true, Boolean),
    ],
    expected: [1, -1, -1],
  },
  {
    rule: "a wait whose row could not say how it ended stays work",
    actual: () => [
      kindOf("wait_for", { ambiguous: true }, NATIVE),
      kindOf("wait_for", { ambiguous: true }),
    ],
    expected: [null, "wait"],
  },
  {
    rule: "a call waiting for approval is surfaced where approvals are rows",
    actual: () => [
      kindOf("edit", { approval: { status: 1 } }),
      kindOf("edit", { approval: { status: 2 } }),
    ],
    expected: ["approval", null],
  },
  {
    rule: "a picture shown on purpose is surfaced",
    actual: () => [
      kindOf("present_image"),
      kindOf("generate_image"),
      kindOf("screenshot"),
    ],
    expected: ["media", "media", null],
  },
  {
    rule: "a drafted automation is surfaced once its draft is back",
    actual: () => [
      kindOf("draft_automation"),
      kindOf("draft_automation", { result: { content: "{}" } }),
      kindOf("mcp__other__draft_automation", { result: { content: "{}" } }),
    ],
    expected: [null, "automation", null],
  },
  {
    rule: "forge env deploy and promote --to name the environment",
    actual: () => [
      deployedEnvOf("reliant forge env deploy prod"),
      deployedEnvOf("forge env promote --to staging"),
      deployedEnvOf("forge env status prod"),
    ],
    expected: ["prod", "staging", null],
  },
  {
    rule: "only a deploy that finished and succeeded, or was queued, counts",
    actual: () =>
      [
        { content: '{"exit_code":0}' },
        { content: '{"exit_code":7}' },
        { content: "boom", is_error: true },
        { content: '{"backgrounded":true}' },
      ].map((result) => deployOfShellCall("forge env deploy prod", result)),
    expected: [
      { env: "prod", queued: false },
      { env: "prod", queued: true },
      null,
      null,
    ],
  },
  {
    rule: "the environment is not a flag's value, and may arrive as JSON input",
    actual: () => [
      deployedEnvOf("forge env deploy --release v1 prod"),
      deployOfShellCall('{"command":"forge env deploy prod"}', { content: "" })
        ?.env,
    ],
    expected: ["prod", "prod"],
  },
  {
    rule: "a shared reader gets no row built from a call's arguments",
    actual: () => {
      const { question, machine, automation } = SHARED.surfaced;
      return { question, machine, automation };
    },
    expected: { question: false, machine: false, automation: false },
  },
  {
    rule: "each tool adds to its own count",
    actual: () =>
      [
        "view",
        "grep",
        "websearch",
        "shell",
        "edit",
        "update_plan",
        "spawn",
        "mystery",
      ].map(toolCountKey),
    expected: [
      "read",
      "searched",
      "web",
      "ran",
      "edited",
      "planned",
      "spawned",
      "other",
    ],
  },
  {
    rule: "a step is failed, waiting on its child run or stopped by its status",
    actual: () => [
      toolStepState({ name: "view", result: { is_error: true } }),
      toolStepState({
        name: "spawn",
        status: "executing",
        result: {},
        dispatched: true,
      }),
      toolStepState({ name: "view", status: "cancelled" }),
    ],
    expected: ["failed", "running", "stopped"],
  },
  {
    rule: "the live line names the latest running step",
    actual: () =>
      summarizeSteps(
        [
          { name: "view", state: "running" },
          { name: "grep", state: "running" },
          { name: "edit", state: "done" },
        ],
        { policy: WEB },
      ).current,
    expected: { index: 1, phase: "live" },
  },
  {
    rule: "the headline counts spawn calls or child runs, as the policy says",
    actual: () =>
      [WEB, NATIVE].map(
        (policy) =>
          summarizeSteps([{ name: "spawn", state: "running" }], {
            policy,
            childRunsRunning: 2,
          }).spawnsRunning,
      ),
    expected: [1, 2],
  },
  {
    rule: "chats shown before a search are ordered and capped by the policy",
    actual: () => [
      search(""),
      search("", { policy: NATIVE_SEARCH }),
      search("", {
        chats: Array.from({ length: 12 }, (_, n) => ({
          ...chats[0],
          id: `${n}`,
        })),
      }).length,
    ],
    expected: [["untitled", "mid", "old"], ["old", "untitled", "mid"], 10],
  },
  {
    rule: "server hits are most recently active first, and only what the scope lists",
    actual: () => [
      search("release", { serverSearch: true, hits: [...chats].reverse() }),
      search("release", {
        serverSearch: true,
        hits: chats,
        listed: (chat) => chat.id !== "old",
      }),
    ],
    expected: [
      ["old", "untitled", "mid"],
      ["untitled", "mid"],
    ],
  },
  {
    rule: "a search the server cannot answer follows the policy",
    actual: () => [
      search("release"),
      search("release", { serverSearch: true, failed: true }),
      search("release", {
        serverSearch: true,
        failed: true,
        policy: NATIVE_SEARCH,
      }),
    ],
    expected: [["old", "mid"], ["old", "mid"], []],
  },
  {
    rule: "a title match ignores case and reads the untitled name",
    actual: () => [
      search("RELEASE"),
      search("untitled", { policy: NATIVE_SEARCH }),
    ],
    expected: [["old", "mid"], ["untitled"]],
  },
];
