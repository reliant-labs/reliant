// The same ordered inputs and golden rows drive both frontend projection tests.
// Numeric protobuf enum values are supplied by each platform's schema adapter.
export type ParityBlock = { text: string } | { call: string; tool?: string };
export type ParityMessage = {
  id: string;
  seq: number;
  blocks: ParityBlock[];
  role?: "user" | "system";
  style?: "hidden" | "warning";
  mail?: boolean;
  thread?: string;
};

export const transcriptParityMessages: ParityMessage[] = [
  {
    id: "human",
    seq: 1,
    role: "user",
    blocks: [{ text: "Please investigate" }],
  },
  {
    id: "intro",
    seq: 2,
    blocks: [
      { text: "Looking" },
      { call: "before" },
      { call: "spawn", tool: "spawn" },
      { call: "after" },
      { call: "run", tool: "start_run" },
    ],
  },
  {
    id: "mail-one",
    seq: 3,
    role: "user",
    mail: true,
    blocks: [{ text: "mail-one" }],
  },
  {
    id: "hidden",
    seq: 4,
    style: "hidden",
    blocks: [{ text: "private context" }],
  },
  {
    id: "mail-two",
    seq: 5,
    role: "user",
    mail: true,
    blocks: [{ text: "mail-two" }],
  },
  {
    id: "warning",
    seq: 6,
    role: "system",
    style: "warning",
    blocks: [{ text: "Warning" }],
  },
  {
    id: "mail-three",
    seq: 7,
    role: "user",
    mail: true,
    blocks: [{ text: "mail-three" }],
  },
  {
    id: "mail-four",
    seq: 8,
    role: "user",
    mail: true,
    blocks: [{ text: "mail-four" }],
  },
  { id: "finish", seq: 9, blocks: [{ text: "Done" }] },
  { id: "node-intro", seq: 10, thread: "node", blocks: [{ text: "Node ready" }] },
  { id: "a-one", seq: 11, thread: "node", blocks: [{ call: "a-one" }] },
  { id: "child-noise", seq: 12, thread: "child", blocks: [{ call: "child-noise" }] },
  { id: "hidden-noise", seq: 13, style: "hidden", blocks: [{ text: "private" }] },
  { id: "a-two", seq: 14, thread: "node", blocks: [{ call: "a-two" }] },
  { id: "b-one", seq: 15, blocks: [{ call: "b-one" }] },
  { id: "a-three", seq: 16, thread: "node", blocks: [{ call: "a-three" }] },
];

export const transcriptParityCursor = 16n;
export const transcriptParityExpected = [
  "message:human",
  "message:intro",
  "work:before:",
  "spawn:spawn",
  "work:after,run:mail-one,mail-two",
  "message:warning",
  "work::mail-three,mail-four",
  "message:finish",
  "message:node-intro",
  "work:a-one,a-two:",
  "work:b-one:",
  "work:a-three:",
];

// The overlap in replay exercises deduplication, not just concatenation.
export const transcriptParityDeliveries = [
  { snapshot: [0, 16], updates: [16, 16], snapshotCursor: 16n },
  { snapshot: [0, 11], updates: [11, 16], snapshotCursor: 11n },
  { snapshot: [0, 14], updates: [11, 16], snapshotCursor: 14n },
] as const;

/** Supply platform-local protobuf and SDK constructors; no frontend imports here. */
export function transcriptParityStates<M, S>(adapter: {
  message: (input: ParityMessage) => M;
  initial: () => S;
  snapshot: (state: S, messages: M[], cursor: bigint) => S;
  updates: (state: S, messages: M[], cursor: bigint) => S;
}): S[] {
  const messages = transcriptParityMessages.map(adapter.message);
  return transcriptParityDeliveries.map(
    ({ snapshot, updates, snapshotCursor }) => {
      const state = adapter.snapshot(
        adapter.initial(),
        messages.slice(...snapshot),
        snapshotCursor,
      );
      return updates[0] === updates[1]
        ? state
        : adapter.updates(
            state,
            messages.slice(...updates),
            transcriptParityCursor,
          );
    },
  );
}
