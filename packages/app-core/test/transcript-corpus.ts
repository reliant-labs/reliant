// One transcript corpus, run by both frontends. Each scenario gives the events a
// chat receives and the rows each client must draw. Where `native` differs from
// `rows`, the difference is named by `policy`: a field of TranscriptPolicy (or
// of its `surfaced` table). There is no other reason for the two to differ.
//
// Rows read as: msg/notice/compaction:<message>, work[<calls>]+[<reports>],
// <surfaced kind>:<call> (joined by " & " when one row holds several), and
// web's inline divider/error/info/run rows.

export type CorpusBlock =
  | { text: string }
  | { think: string }
  | { call: string; tool?: string; input?: string; status?: number }
  | { result: string; content: string; error?: boolean };

export interface CorpusMessage {
  id: string;
  seq: number;
  blocks: CorpusBlock[];
  role?: "user" | "system" | "tool";
  style?: "info" | "warning" | "hidden";
  /** AgentMessageKind of mail another agent sent. */
  mail?: number;
  thread?: string;
}

/** Seconds after the scenario's start, which orders timestamped rows. */
const at = (seconds: number) => new Date(Date.UTC(2027, 0, 1, 0, 0, seconds)).toISOString();

/** The protobuf-es init of one message; enum fields are wire values. */
export function corpusMessage(m: CorpusMessage) {
  return {
    id: m.id,
    seq: BigInt(m.seq),
    chatId: "chat",
    thread: m.thread ?? "chat",
    createdAt: at(m.seq),
    role: { user: 1, system: 3, tool: 4, assistant: 2 }[m.role ?? "assistant"],
    displayStyle: m.style ? { info: 1, warning: 2, hidden: 4 }[m.style] : 0,
    sender: m.mail === undefined ? undefined : { threadId: "child", kind: m.mail },
    contentBlocks: m.blocks.map((block, index) => {
      if ("text" in block) return { id: `${m.id}-${index}`, index, type: 1, content: block.text };
      if ("think" in block) return { id: `${m.id}-${index}`, index, type: 5, content: block.think };
      if ("result" in block) {
        return { id: `result-${block.result}`, index, type: 3, toolCallId: block.result, content: block.content, isError: !!block.error };
      }
      return {
        id: `block-${block.call}`,
        index,
        type: 2,
        toolCallId: block.call,
        toolName: block.tool ?? "view",
        input: block.input ?? "{}",
        toolCallStatus: block.status,
      };
    }),
  };
}

export type CorpusStep =
  | { snapshot: CorpusMessage[] }
  | { updates: CorpusMessage[] }
  /** An older history page. */
  | { older: CorpusMessage[] }
  /** The in-flight reply `id`: its text so far, then the calls it has started. */
  | { streaming: { id: string; text?: string; calls?: string[] } }
  /** The stream of `id` ended; its saved message arrives with it. */
  | { finished: { id: string; message: CorpusMessage } }
  | { events: CorpusEvent[] };

export type CorpusEvent = { kind: "error" | "info" | "run_output"; id: string; after: number };

/** The SDK action that delivers one step. */
export function corpusAction(step: CorpusStep, message: (m: CorpusMessage) => unknown, cursor: number) {
  const saved = (m: CorpusMessage) => ({ update_type: "message", message: message(m) });
  const updates = (list: unknown[]) => ({ kind: "updates", updates: list, cursor: BigInt(cursor) });
  if ("snapshot" in step) return { kind: "snapshot", updates: step.snapshot.map(saved), cursor: BigInt(cursor) };
  if ("older" in step) return { kind: "olderPage", messages: step.older.map(message), errors: [], total: 99, hasMore: false };
  if ("updates" in step) return updates(step.updates.map(saved));
  if ("finished" in step) {
    return updates([saved(step.finished.message), { update_type: "stream_finalized", message_id: step.finished.id, reason: "completed" }]);
  }
  if ("events" in step) {
    return updates(step.events.map(({ kind, id, after }) => ({
      update_type: kind,
      id,
      chat_id: "chat",
      timestamp: at(after),
      // The fields each event kind requires; the rows only read id and time.
      activity_type: "CallLLM",
      activity_id: id,
      error_message: id,
      title: id,
      message: id,
      sequence_number: after,
    })));
  }
  const { id, text, calls = [] } = step.streaming;
  const delta = (delta_type: string, block_index: number, extra: object = {}) =>
    ({ update_type: "streaming_delta", delta_type, block_index, message_id: id, thread: "chat", ...extra });
  const offset = text === undefined ? 0 : 1;
  return updates([
    delta("message_start", 0),
    ...(text === undefined ? [] : [delta("content_block_start", 0), delta("content_block_delta", 0, { delta: text })]),
    ...calls.map((call, index) => delta("tool_use_start", offset + index, { tool_call: { id: call, name: "view" } })),
  ]);
}

export interface CorpusScenario {
  name: string;
  /** Threads besides the main one. An unlisted thread is one the client cannot classify. */
  threads?: Record<string, "spawn" | "node">;
  approvals?: { call: string; status: number }[];
  /** Ways the same history can arrive. Every one ends in the same rows. */
  deliveries: CorpusStep[][];
  /**
   * Every row drawn after one step is still there, under the same key, after
   * the next. "native": only native promises it (loneReportKeepsKey).
   */
  keepsRows?: boolean | "native";
  rows: string[];
  native?: string[];
  /** A shared chat read by someone who may not see tool arguments. */
  shared?: string[];
  policy?: string;
}

const user = (id: string, seq: number, text = id): CorpusMessage => ({ id, seq, role: "user", blocks: [{ text }] });
const say = (id: string, seq: number, text = id, thread?: string): CorpusMessage => ({ id, seq, thread, blocks: [{ text }] });
const work = (id: string, seq: number, calls: string[], thread?: string): CorpusMessage =>
  ({ id, seq, thread, blocks: calls.map((call) => ({ call })) });
const mail = (id: string, seq: number, kind = 1): CorpusMessage => ({ id, seq, role: "user", mail: kind, blocks: [{ text: id }] });
const result = (call: string, seq: number, content = "{}", error = false): CorpusMessage =>
  ({ id: `tool-${call}`, seq, role: "tool", blocks: [{ result: call, content, error }] });

const interleaved: CorpusMessage[] = [
  user("human", 1, "Please investigate"),
  { id: "intro", seq: 2, blocks: [{ text: "Looking" }, { call: "before" }, { call: "spawn", tool: "spawn" }, { call: "after" }, { call: "run", tool: "start_run" }] },
  mail("mail-one", 3),
  { id: "hidden", seq: 4, style: "hidden", blocks: [{ text: "private context" }] },
  mail("mail-two", 5),
  { id: "warning", seq: 6, role: "system", style: "warning", blocks: [{ text: "Warning" }] },
  mail("mail-three", 7),
  mail("mail-four", 8),
  say("finish", 9, "Done"),
  say("node-intro", 10, "Node ready", "node"),
  work("a-one", 11, ["a-one"], "node"),
  work("child-noise", 12, ["child-noise"], "child"),
  { id: "hidden-noise", seq: 13, style: "hidden", blocks: [{ text: "private" }] },
  work("a-two", 14, ["a-two"], "node"),
  work("b-one", 15, ["b-one"]),
  work("a-three", 16, ["a-three"], "node"),
];

const interleavedRows = [
  "msg:human", "msg:intro", "work[before]", "spawn:spawn", "work[after,run]+[mail-one,mail-two]",
  "notice:warning", "work[]+[mail-three,mail-four]", "msg:finish",
  "divider:node", "msg:node-intro", "work[a-one,a-two]", "work[b-one]", "work[a-three]",
];

/** Every call the person may have to see or act on, and one of each kind that is work. */
const surfaced: CorpusMessage[] = [
  user("ask", 1),
  {
    id: "acts",
    seq: 2,
    blocks: [
      { call: "read" },
      { call: "edit", tool: "edit" },
      { call: "question", tool: "ask_user" },
      { call: "wait", tool: "wait_for" },
      { call: "machine", tool: "request_machine" },
      { call: "image", tool: "generate_image" },
      { call: "deploy", tool: "shell", input: '{"command":"forge env deploy prod"}' },
      { call: "spawn", tool: "spawn" },
      { call: "check", tool: "spawn_status" },
    ],
  },
  result("deploy", 3, '{"exit_code":0}'),
];

export const transcriptCorpus: CorpusScenario[] = [
  {
    name: "interleaved sub-agents, replayed with overlap",
    threads: { child: "spawn", node: "node" },
    deliveries: [
      [{ snapshot: interleaved }],
      [{ snapshot: interleaved.slice(0, 11) }, { updates: interleaved.slice(11) }],
      [{ snapshot: interleaved.slice(0, 14) }, { updates: interleaved.slice(11) }],
    ],
    rows: interleavedRows,
    native: interleavedRows.filter((row) => row !== "divider:node"),
    policy: "inlineEvents",
  },
  {
    name: "a thread nothing describes",
    deliveries: [[{ snapshot: [user("u", 1), say("ghost", 2, "Inherited", "ghost"), say("reply", 3)] }]],
    rows: ["msg:u", "msg:reply"],
    native: ["msg:u", "msg:ghost", "msg:reply"],
    policy: "unclassifiedThreads",
  },
  {
    name: "thought-only and blank segments",
    threads: { node: "node" },
    deliveries: [[{
      snapshot: [
        user("u", 1),
        { id: "early-thought", seq: 2, blocks: [{ think: "plan" }] },
        work("a", 3, ["one"]),
        { id: "thought", seq: 4, blocks: [{ think: "next" }] },
        { id: "blank", seq: 5, blocks: [{ text: "  " }] },
        { id: "empty", seq: 6, blocks: [] },
        work("b", 7, ["two"]),
        { id: "other-thought", seq: 8, thread: "node", blocks: [{ think: "elsewhere" }] },
        work("c", 9, ["three"]),
        { id: "answer", seq: 10, blocks: [{ think: "sum up" }, { text: "Done" }] },
      ],
    }]],
    rows: ["msg:u", "msg:early-thought", "work[one,two]", "divider:node", "msg:other-thought", "work[three]", "msg:answer"],
    native: ["msg:u", "work[one,two,three]", "msg:answer"],
    policy: "thinking",
  },
  {
    name: "run outputs, errors, info and notices",
    deliveries: [[
      {
        snapshot: [
          user("u", 1),
          work("a", 2, ["one"]),
          work("b", 10, ["two"]),
          { id: "legacy", seq: 11, role: "system", style: "info", blocks: [{ text: 'spawn "research" completed' }] },
          { id: "limit", seq: 20, role: "system", style: "info", blocks: [{ text: "Max turns reached" }] },
          { id: "stopped", seq: 30, role: "system", blocks: [{ text: "The workflow has been terminated. Send a new message." }] },
          { id: "summary", seq: 40, role: "system", blocks: [{ text: "This session is being continued from a previous conversation" }] },
        ],
      },
      { events: [{ kind: "error", id: "failed", after: 5 }, { kind: "info", id: "note", after: 25 }, { kind: "run_output", id: "step", after: 35 }] },
    ]],
    rows: [
      "msg:u", "work[one]", "error:failed", "work[two]+[legacy]", "notice:limit", "info:note",
      "notice:stopped", "run:step", "compaction:summary",
    ],
    native: ["msg:u", "work[one,two]+[legacy]", "notice:limit", "notice:stopped", "compaction:summary"],
    policy: "inlineEvents",
  },
  {
    name: "agent mail that asks for attention",
    deliveries: [[{ snapshot: [work("a", 1, ["one"]), mail("done", 2, 2), mail("failed", 3, 4), mail("cancelled", 4, 3), mail("waited", 5, 7)] }]],
    rows: ["work[one]+[done]", "msg:failed", "msg:cancelled", "msg:waited"],
  },
  {
    name: "pending approvals, questions and the other calls to act on",
    threads: { child: "spawn" },
    approvals: [{ call: "edit", status: 1 }],
    deliveries: [[{ snapshot: surfaced }]],
    rows: [
      "msg:ask", "work[read]",
      // Web draws one message's adjacent surfaced calls in one row.
      "approval:edit & question:question & wait:wait & machine:machine & media:image & deploy:deploy & spawn:spawn",
      "work[check]",
    ],
    native: ["msg:ask", "work[read,edit]", "question:question", "wait:wait", "machine:machine", "work[image,deploy]", "spawn:spawn", "work[check]"],
    shared: ["msg:ask", "wait:wait", "spawn:spawn"],
    policy: "surfaced.approval, surfaced.media, surfaced.deploy, joinSurfacedCalls, folds",
  },
  {
    name: "settled approval and refused requests",
    approvals: [{ call: "edit", status: 2 }],
    deliveries: [[{
      snapshot: [
        { id: "acts", seq: 1, blocks: [{ call: "edit", tool: "edit" }, { call: "wait", tool: "wait_for" }, { call: "machine", tool: "request_machine" }] },
        result("wait", 2, "refused", true),
        result("machine", 3, "This chat already has a machine", true),
      ],
    }]],
    rows: ["work[edit,wait]", "machine:machine"],
    native: ["work[edit,wait,machine]"],
    policy: "surfaced.dropRefused",
  },
  {
    name: "a reply from live to finished",
    keepsRows: true,
    deliveries: [[
      { snapshot: [user("u", 1)] },
      { streaming: { id: "a", text: "Looking" } },
      { streaming: { id: "a", text: "Looking", calls: ["one"] } },
      { finished: { id: "a", message: { id: "a", seq: 2, blocks: [{ think: "look first" }, { text: "Looking" }, { call: "one" }] } } },
      { streaming: { id: "b", calls: ["two"] } },
      { finished: { id: "b", message: work("b", 3, ["two"]) } },
      { updates: [say("c", 4, "Done")] },
    ]],
    rows: ["msg:u", "msg:a", "work[one,two]", "msg:c"],
  },
  {
    name: "prose after work keeps its key when the reply is saved",
    keepsRows: true,
    deliveries: [[
      { snapshot: [user("u", 1)] },
      { streaming: { id: "a", text: "Looking", calls: ["one"] } },
      { finished: { id: "a", message: { id: "a", seq: 2, blocks: [{ text: "Looking" }, { call: "one" }, { text: "Found it" }] } } },
    ]],
    rows: ["msg:u", "msg:a", "work[one]", "msg:a"],
  },
  {
    name: "scroll-back paging brings the older half of a run",
    keepsRows: true,
    deliveries: [[
      { snapshot: [work("b", 4, ["two"]), say("answer", 5)] },
      { older: [user("u", 1), say("intro", 2), work("a", 3, ["one"])] },
    ]],
    rows: ["msg:u", "msg:intro", "work[one,two]", "msg:answer"],
  },
  {
    name: "a lone report grows into a fold",
    keepsRows: "native",
    policy: "loneReportKeepsKey",
    deliveries: [[{ snapshot: [user("u", 1), mail("m1", 2)] }, { updates: [mail("m2", 3)] }]],
    rows: ["msg:u", "work[]+[m1,m2]"],
  },
];

/** Both clients run these through chatSearchResults, each under its own policy. */
export const chatSearchCorpus = {
  chats: [
    { id: "old", title: "Release notes", updatedAt: at(1), lastActive: at(9) },
    { id: "new", title: "", updatedAt: at(3), lastActive: at(3) },
    { id: "mid", title: "release checks", updatedAt: at(2), lastActive: at(2) },
  ],
};
