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
];

export const transcriptParityCursor = 9n;
export const transcriptParityExpected = [
  "message:human",
  "message:intro",
  "work:before:",
  "spawn:spawn",
  "work:after,run:mail-one,mail-two",
  "message:warning",
  "work::mail-three,mail-four",
  "message:finish",
];

// The overlap in replay exercises deduplication, not just concatenation.
export const transcriptParityDeliveries = [
  { snapshot: [0, 9], updates: [9, 9], snapshotCursor: 9n },
  { snapshot: [0, 3], updates: [3, 9], snapshotCursor: 3n },
  { snapshot: [0, 5], updates: [3, 9], snapshotCursor: 5n },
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
